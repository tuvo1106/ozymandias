package compact

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/internal/tsdb/block"
)

// DefaultMinBlocks is how many adjacent same-level blocks make a compaction
// worth doing. Three is Prometheus's number and the reasoning is the same:
// merging two blocks halves the file count for one full rewrite of the data, which is a poor trade,
// while waiting for more means a query in the meantime touches more files than it should.
const DefaultMinBlocks = 3

// DefaultMaxBlockRange caps how much time one block may cover. Past some size a block stops
// helping: a query for five minutes still has to open its index, and retention can only drop data a
// whole block at a time, so a very wide block pins old data long past its window.
const DefaultMaxBlockRange = 54 * time.Hour

// Options tune the planner.
type Options struct {
	// MinBlocks is how many adjacent blocks of one level trigger a merge.
	MinBlocks int
	// MaxBlockRange is the widest time span a merged block may cover.
	MaxBlockRange time.Duration
}

func (o *Options) setDefaults() {
	if o.MinBlocks <= 0 {
		o.MinBlocks = DefaultMinBlocks
	}
	if o.MaxBlockRange <= 0 {
		o.MaxBlockRange = DefaultMaxBlockRange
	}
}

// Plan is one compaction: the blocks to merge and the level the result gets.
type Plan struct {
	Sources []*block.Block
	Level   int
}

// Span is the time the plan's output will cover.
func (p *Plan) Span() (minT, maxT int64) {
	minT, maxT = p.Sources[0].Meta().MinTime, p.Sources[0].Meta().MaxTime
	for _, b := range p.Sources[1:] {
		m := b.Meta()
		minT = min(minT, m.MinTime)
		maxT = max(maxT, m.MaxTime)
	}
	return minT, maxT
}

// Next returns the compaction to run now, or nil. Blocks are merged within a level, because merging
// across levels would rewrite the large block each time a small one arrives. Only the oldest run,
// and one at a time, since compaction competes with queries for the disk.
func Next(blocks []*block.Block, opts Options) *Plan {
	opts.setDefaults()
	maxRange := opts.MaxBlockRange.Milliseconds()

	sorted := append([]*block.Block(nil), blocks...)
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i].Meta(), sorted[j].Meta()
		if a.MinTime != b.MinTime {
			return a.MinTime < b.MinTime
		}
		return a.ULID.Compare(b.ULID) < 0
	})

	for start := 0; start < len(sorted); start++ {
		m := sorted[start].Meta()
		// A rollup block must only merge with its own resolution.
		level, resolution := m.Compaction.Level, m.ResolutionS
		run := []*block.Block{sorted[start]}
		minT, maxT := m.MinTime, m.MaxTime

		for i := start + 1; i < len(sorted); i++ {
			next := sorted[i].Meta()
			if next.Compaction.Level != level || next.ResolutionS != resolution {
				// Skip, do not stop: raw and rollup blocks interleave, so stopping would end every
				// run at one.
				continue
			}
			if max(maxT, next.MaxTime)-minT > maxRange {
				break // merging this one would make the result too wide
			}
			run = append(run, sorted[i])
			maxT = max(maxT, next.MaxTime)
			if len(run) >= opts.MinBlocks {
				return &Plan{Sources: run, Level: level + 1}
			}
		}
	}
	return nil
}

// Run writes a plan's merged block and returns its meta. It leaves the sources alone: the caller
// must open the merged block and swap it in before [DeleteSources], or a failure in between would
// leave queries on deleted files.
//
// A crash before that leaves the data twice, without a tombstone; dropSuperseded in the db package
// resolves it at startup.
func Run(parent string, p *Plan, now time.Time) (block.Meta, error) {
	if p == nil || len(p.Sources) < 2 {
		return block.Meta{}, errors.New("compact: a plan needs at least two blocks")
	}
	sources := make([]string, len(p.Sources))
	for i, b := range p.Sources {
		sources[i] = b.Meta().ULID.String()
	}
	return merge(parent, p, sources, now)
}

// DeleteSources removes a plan's inputs. Call it once the merged block is serving: until then they
// are the only copy anyone can read. It tries every source and joins the failures. Each is
// tombstoned first, so [block.CleanCondemned] finishes at startup.
func DeleteSources(p *Plan) error {
	var errs []error
	for _, b := range p.Sources {
		if err := block.Delete(b.Dir()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func merge(parent string, p *Plan, sources []string, now time.Time) (block.Meta, error) {
	w, err := block.NewWriter(parent, block.WriterOptions{
		Now:         now,
		Level:       p.Level,
		Sources:     sources,
		ResolutionS: p.Sources[0].Meta().ResolutionS,
	})
	if err != nil {
		return block.Meta{}, err
	}
	for _, ref := range mergedSeries(p.Sources) {
		samples, err := gather(p.Sources, ref.Key())
		if err != nil {
			return block.Meta{}, errors.Join(err, w.Abort())
		}
		if len(samples) == 0 {
			continue
		}
		if err := w.AddSeries(ref, samples); err != nil {
			return block.Meta{}, errors.Join(err, w.Abort())
		}
	}
	m, err := w.Close()
	if err != nil {
		return block.Meta{}, fmt.Errorf("compact: writing the merged block: %w", err)
	}
	return m, nil
}

// mergedSeries is the union of the sources' series, in key order. Each block's
// own list is already sorted, so this is a k-way merge rather than a sort, and
// a series present in several sources is yielded once.
func mergedSeries(sources []*block.Block) []tsdb.SeriesRef {
	lists := make([][]tsdb.SeriesRef, len(sources))
	total := 0
	for i, b := range sources {
		lists[i] = b.Series()
		total += len(lists[i])
	}
	at := make([]int, len(lists))
	out := make([]tsdb.SeriesRef, 0, total)
	for {
		var smallest tsdb.SeriesRef
		key, found := "", false
		for i, l := range lists {
			if at[i] >= len(l) {
				continue
			}
			if k := l[at[i]].Key(); !found || k < key {
				smallest, key, found = l[at[i]], k, true
			}
		}
		if !found {
			return out
		}
		for i, l := range lists {
			if at[i] < len(l) && l[at[i]].Key() == key {
				at[i]++
			}
		}
		out = append(out, smallest)
	}
}

// gather concatenates one series' samples across adjacent sources. The duplicate guard is for
// a crash that left a merged block beside its sources.
func gather(sources []*block.Block, key string) ([]tsdb.Sample, error) {
	var out []tsdb.Sample
	for _, b := range sources {
		samples, err := b.SamplesFor(key)
		if err != nil {
			return nil, fmt.Errorf("compact: reading %s from %s: %w", key, b.Meta().ULID, err)
		}
		for _, s := range samples {
			if n := len(out); n > 0 && s.T <= out[n-1].T {
				continue
			}
			out = append(out, s)
		}
	}
	return out, nil
}
