package head

import (
	"cmp"
	"errors"
	"fmt"
	"hash/maphash"
	"math"
	"slices"
	"sort"
	"sync"

	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/internal/tsdb/chunkenc"
	"github.com/tuvo1106/ozymandias/internal/tsdb/index"
	"github.com/tuvo1106/ozymandias/internal/tsdb/wal"
)

// Rejections. Each is a policy decision about data that cannot be stored as given, and each is
// counted rather than hidden: a silent drop is how a monitoring system lies.
var (
	// ErrOutOfOrder: the sample is older than the newest one in its series. Chunks are append-only,
	// so accepting it is not possible without rewriting history.
	ErrOutOfOrder = errors.New("head: sample is out of order")
	// ErrOutOfBounds: the sample belongs to a time range already written to a
	// block. The head cannot take it and the block cannot be edited.
	ErrOutOfBounds = errors.New("head: sample is before the head's valid range")
	// ErrSeriesLimit: this metric already has max_series_per_metric series.
	// Cardinality protection — the alternative is an unbounded index.
	ErrSeriesLimit = errors.New("head: series limit for this metric reached")
)

const (
	// stripes shard the series map. Sharding is what keeps concurrent
	// appenders from serializing on one lock; 256 is enough that contention
	// is rare and small enough that the locks themselves are cheap.
	stripes = 256
	// DefaultMaxSeriesPerMetric bounds cardinality per metric name.
	DefaultMaxSeriesPerMetric = 10_000
	// DefaultBlockRange is how much time one block covers.
	DefaultBlockRange = int64(2 * 60 * 60 * 1000) // 2h in ms
)

// Sample is one point for one series, identified by the id the head assigned.
type Sample struct {
	ID uint64
	T  int64
	V  float64
}

// Logger is the write-ahead log the head records to; tests can run without one. Sync is called
// outside the commit lock (ADR-0065), so it must be safe beside other Logs and Syncs, and make
// everything logged before the call durable.
type Logger interface {
	Log(recs ...wal.Record) error
	Sync() error
}

// Options configure a head.
type Options struct {
	// WAL receives series and sample records before they are visible. Nil
	// means no durability: acceptable only in tests.
	WAL Logger
	// BlockRange is the width of a block in ms; chunks are cut at its
	// boundaries so a block cut never has to split one.
	BlockRange int64
	// MaxSeriesPerMetric bounds cardinality. 0 uses the default; negative means unlimited.
	MaxSeriesPerMetric int
	// SyncOnAppend fsyncs the WAL before Append returns. The default (false)
	// is group commit: durable within the sync interval, much faster.
	SyncOnAppend bool
}

// Head is the in-memory window of recent samples: everything not yet written to a block. It owns
// series identity — ids are assigned here — and the inverted index over live series.
type Head struct {
	opts       Options
	seed       maphash.Seed
	shards     [stripes]shard
	logBuf     []byte
	mu         sync.RWMutex // guards index, ids, counters and minValidTime
	postings   *index.MemPostings
	byID       map[uint64]*memSeries
	perMetric  map[string]int
	nextID     uint64
	minValid   int64 // samples before this belong to a block already written
	logMu      sync.Mutex
	oooDropped int64
	limitHits  int64
}

type shard struct {
	mu     sync.RWMutex
	series map[string]*memSeries
}

// memSeries is one series' live chunks.
type memSeries struct {
	mu     sync.RWMutex
	id     uint64
	ref    tsdb.SeriesRef
	chunks []*memChunk
	app    *chunkenc.Appender
	lastT  int64
	lastV  float64
	// logged records whether this series' definition is in the log. It is
	// guarded by Head.logMu, not by mu, because the question it answers is
	// about the log's contents and only the goroutine holding logMu may
	// change them. Creating the series and logging it are deliberately
	// separate: see Append.
	logged bool
}

type memChunk struct {
	minT, maxT int64
	chunk      *chunkenc.Chunk
}

// New returns an empty head.
func New(opts Options) *Head {
	if opts.BlockRange <= 0 {
		opts.BlockRange = DefaultBlockRange
	}
	if opts.MaxSeriesPerMetric == 0 {
		opts.MaxSeriesPerMetric = DefaultMaxSeriesPerMetric
	}
	h := &Head{
		opts:      opts,
		seed:      maphash.MakeSeed(),
		postings:  index.NewMemPostings(),
		byID:      map[uint64]*memSeries{},
		perMetric: map[string]int{},
		minValid:  math.MinInt64,
	}
	for i := range h.shards {
		h.shards[i].series = map[string]*memSeries{}
	}
	return h
}

// Rejection is one sample the head refused, identified by its position in the
// batch. Callers need the position, not a parsed error message, to attribute a
// refusal back to whatever they built the batch from.
type Rejection struct {
	Index int
	Err   error
}

// Append adds samples for the given series. stored[i] is false for a sample the head already held,
// which is accepted. Per-sample rejections are returned beside it and do not fail the batch.
//
// The log is written before the samples become visible. With SyncOnAppend the fsync follows,
// outside the commit lock and shared with concurrent appenders (ADR-0065), so a sample can be read
// a few milliseconds before it is durable, but is never reported stored before.
//
// Index -1, with stored nil, means the batch is not acknowledged and is to be retried: the log
// write failed and nothing was applied, or the fsync failed and the samples are visible but not
// known durable.
func (h *Head) Append(refs []tsdb.SeriesRef, samples []Sample) (stored []bool, rejected []Rejection) {
	stored, rejected, logged := h.commit(refs, samples)
	if !logged || !h.opts.SyncOnAppend {
		return stored, rejected
	}
	// Outside the commit lock, so that appends share fsyncs (ADR-0065).
	if err := h.opts.WAL.Sync(); err != nil {
		return nil, append(rejected, Rejection{Index: -1, Err: fmt.Errorf("head: syncing: %w", err)})
	}
	return stored, rejected
}

// commit is the critical section of [Head.Append]: resolve, log, apply. logged is true once the batch
// is in the log, which is when it is owed a sync.
func (h *Head) commit(refs []tsdb.SeriesRef, samples []Sample) (stored []bool, rejected []Rejection, logged bool) {
	if len(refs) != len(samples) {
		return nil, []Rejection{{Index: -1,
			Err: fmt.Errorf("head: %d refs for %d samples", len(refs), len(samples))}}, false
	}
	// One critical section: appends racing on a series must replay in the order they applied, and
	// Truncate must not remove it in between.
	h.logMu.Lock()
	defer h.logMu.Unlock()

	// A refused log write must not leave empty series counted against the metric's limit. Under
	// logMu: see Truncate.
	var created []*memSeries
	defer func() { h.forgetEmpty(created) }()

	// Before resolving, so that stale backfill creates no series. minValid only moves under logMu.
	minValid := h.MinValidTime()
	var dropped int64
	defer func() {
		// Callers report the first rejection of each series, and a batch-wide one (-1) last.
		if !slices.IsSortedFunc(rejected, byRejectionIndex) {
			slices.SortStableFunc(rejected, byRejectionIndex)
		}
		if dropped > 0 {
			h.mu.Lock()
			h.oooDropped += dropped
			h.mu.Unlock()
		}
	}()
	resolved := make([]*memSeries, len(samples))
	ok := make([]bool, len(samples))
	for i := range samples {
		if samples[i].T < minValid {
			dropped++
			rejected = append(rejected, Rejection{Index: i, Err: ErrOutOfBounds})
			continue
		}
		ms, isNew, err := h.getOrCreate(refs[i])
		if err != nil {
			rejected = append(rejected, Rejection{Index: i, Err: err})
			continue
		}
		if isNew {
			created = append(created, ms)
		}
		samples[i].ID = ms.id
		resolved[i] = ms
		ok[i] = true
	}
	valid := samples[:0:0]
	for i, s := range samples {
		if ok[i] {
			valid = append(valid, s)
		}
	}
	if len(valid) == 0 {
		return make([]bool, len(samples)), rejected, false
	}
	if h.opts.WAL != nil {
		// Decided here, not at creation: another appender may log the series first, and samples
		// must never precede its definition.
		var pending []*memSeries
		for i, ms := range resolved {
			if !ok[i] || ms.logged {
				continue
			}
			ms.logged = true // also dedupes a batch mentioning it twice
			pending = append(pending, ms)
		}
		newSeries := make([]seriesRecord, 0, len(pending))
		for _, ms := range pending {
			newSeries = append(newSeries, seriesRecord{id: ms.id, ref: ms.ref})
		}
		if err := h.logLocked(newSeries, valid); err != nil {
			for _, ms := range pending {
				ms.logged = false
			}
			return nil, append(rejected, Rejection{Index: -1, Err: err}), false
		}
		logged = true
	}
	// Visible only once the log has them.
	stored = make([]bool, len(samples))
	for i, s := range samples {
		if !ok[i] {
			continue
		}
		wrote, err := h.appendTo(resolved[i], s.T, s.V, minValid)
		if err != nil {
			if errors.Is(err, ErrOutOfOrder) {
				dropped++
			}
			rejected = append(rejected, Rejection{Index: i, Err: err})
			continue
		}
		stored[i] = wrote
	}
	return stored, rejected, logged
}

// byRejectionIndex orders rejections by sample index, batch-wide ones last.
func byRejectionIndex(a, b Rejection) int {
	key := func(r Rejection) int {
		if r.Index < 0 {
			return math.MaxInt
		}
		return r.Index
	}
	return cmp.Compare(key(a), key(b))
}

type seriesRecord struct {
	id  uint64
	ref tsdb.SeriesRef
}

// maxSampleBytes is the most one encoded sample can occupy: a uvarint id and a varint timestamp are
// at most ten bytes each, and the value is a fixed eight.
const maxSampleBytes = 10 + 10 + 8

// maxSamplesPerRecord is how many samples certainly fit in one WAL record. A request can carry
// more, and wal.Log refuses an oversized record, on every retry.
const maxSamplesPerRecord = (wal.MaxRecordSize - 10) / maxSampleBytes

// logLocked writes one batch's records. The caller holds logMu until the samples are applied.
// All go in one wal.Log call: split up, another appender could get in between.
func (h *Head) logLocked(series []seriesRecord, samples []Sample) error {
	recs := make([]wal.Record, 0, len(series)+1+len(samples)/maxSamplesPerRecord)
	for _, s := range series {
		h.logBuf = encodeSeries(h.logBuf[:0], s.id, s.ref)
		recs = append(recs, wal.Record{Type: RecordSeries, Data: append([]byte(nil), h.logBuf...)})
	}
	for rest := samples; ; {
		chunk := rest
		if len(chunk) > maxSamplesPerRecord {
			chunk = chunk[:maxSamplesPerRecord]
		}
		h.logBuf = encodeSamples(h.logBuf[:0], chunk)
		recs = append(recs, wal.Record{Type: RecordSamples, Data: append([]byte(nil), h.logBuf...)})
		if rest = rest[len(chunk):]; len(rest) == 0 {
			break
		}
	}
	if err := h.opts.WAL.Log(recs...); err != nil {
		return fmt.Errorf("head: logging: %w", err)
	}
	return nil
}

// appendTo applies the ordering rules and reports whether anything was stored: a sample
// already held is accepted and not stored. minValid is read once by the caller.
func (h *Head) appendTo(ms *memSeries, t int64, v float64, minValid int64) (stored bool, err error) {
	blockRange := h.opts.BlockRange

	ms.mu.Lock()
	defer ms.mu.Unlock()

	if t < minValid {
		return false, ErrOutOfBounds
	}
	if len(ms.chunks) > 0 && t <= ms.lastT {
		// A retried batch. An agent resends all of it, so checking only the newest sample is not
		// enough.
		if ms.holds(t, v) {
			return false, nil
		}
		return false, ErrOutOfOrder
	}
	cur := ms.head()
	// Also at a block boundary, so that a cut never splits a chunk.
	if cur == nil || cur.chunk.Full() ||
		tsdb.BlockOf(t, blockRange) != tsdb.BlockOf(cur.minT, blockRange) {
		c := chunkenc.NewChunk()
		app, err := c.Appender()
		if err != nil {
			return false, err
		}
		cur = &memChunk{minT: t, maxT: t, chunk: c}
		ms.chunks = append(ms.chunks, cur)
		ms.app = app
	}
	if err := ms.app.Append(t, v); err != nil {
		return false, err
	}
	cur.maxT = t
	ms.lastT, ms.lastV = t, v
	return true, nil
}

// holds reports whether the series already stores exactly (t, v). The caller holds ms.mu.
func (ms *memSeries) holds(t int64, v float64) bool {
	for _, c := range ms.chunks {
		if t < c.minT || t > c.maxT {
			continue
		}
		it := c.chunk.Iterator()
		for it.Next() {
			ct, cv := it.At()
			if ct > t {
				break
			}
			if ct == t {
				return cv == v
			}
		}
		// Never accept what could not be verified.
		return false
	}
	return false
}

func (ms *memSeries) head() *memChunk {
	if len(ms.chunks) == 0 {
		return nil
	}
	return ms.chunks[len(ms.chunks)-1]
}

func (h *Head) shardFor(key string) *shard {
	var hash maphash.Hash
	hash.SetSeed(h.seed)
	_, _ = hash.WriteString(key)
	return &h.shards[hash.Sum64()%stripes]
}

// getOrCreate finds a series by identity, creating and indexing it if new.
func (h *Head) getOrCreate(ref tsdb.SeriesRef) (*memSeries, bool, error) {
	key := ref.Key()
	sh := h.shardFor(key)

	sh.mu.RLock()
	ms, ok := sh.series[key]
	sh.mu.RUnlock()
	if ok {
		return ms, false, nil
	}

	sh.mu.Lock()
	if ms, ok = sh.series[key]; ok { // lost the race; fine
		sh.mu.Unlock()
		return ms, false, nil
	}
	h.mu.Lock()
	if h.opts.MaxSeriesPerMetric > 0 && h.perMetric[ref.Metric] >= h.opts.MaxSeriesPerMetric {
		h.limitHits++
		h.mu.Unlock()
		sh.mu.Unlock()
		return nil, false, ErrSeriesLimit
	}
	h.nextID++
	id := h.nextID
	ms = &memSeries{id: id, ref: ref}
	h.byID[id] = ms
	h.perMetric[ref.Metric]++
	h.postings.Add(id, ref)
	h.mu.Unlock()

	sh.series[key] = ms
	sh.mu.Unlock()
	return ms, true, nil
}

func (h *Head) series(id uint64) *memSeries {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.byID[id]
}

// MinValidTime is the oldest timestamp the head will accept.
func (h *Head) MinValidTime() int64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.minValid
}

// Stats describes the head's size and what it has refused.
type Stats struct {
	Series       int64
	Chunks       int64
	Samples      int64
	TagPairs     int64
	OOORejected  int64
	LimitRejects int64
	MinT, MaxT   int64
}

// Stats snapshots the head. Stats are a snapshot, and a slightly blurred one: the series are listed
// under the lock and then walked without it, so a series created during the walk is not counted and
// contributes nothing to MinT or MaxT. That is the right trade for a counter read on every
// self-metrics tick, but it makes these numbers unsafe to derive a boundary from: the block cut in
// the db package uses MinT to decide *whether* to cut, never to decide what the cut covers.
func (h *Head) Stats() Stats {
	h.mu.RLock()
	ids := make([]uint64, 0, len(h.byID))
	for id := range h.byID {
		ids = append(ids, id)
	}
	series, pairs := h.postings.Size()
	st := Stats{
		Series: int64(series), TagPairs: int64(pairs),
		OOORejected: h.oooDropped, LimitRejects: h.limitHits,
		MinT: math.MinInt64, MaxT: math.MinInt64,
	}
	h.mu.RUnlock()

	first := true
	for _, id := range ids {
		ms := h.series(id)
		if ms == nil {
			continue
		}
		ms.mu.RLock()
		st.Chunks += int64(len(ms.chunks))
		for _, c := range ms.chunks {
			st.Samples += int64(c.chunk.NumSamples())
			if first || c.minT < st.MinT {
				st.MinT = c.minT
			}
			if first || c.maxT > st.MaxT {
				st.MaxT = c.maxT
			}
			first = false
		}
		ms.mu.RUnlock()
	}
	return st
}

// Series returns the ref for an id, for tests and for block writing.
func (h *Head) Series(id uint64) (tsdb.SeriesRef, bool) {
	ms := h.series(id)
	if ms == nil {
		return tsdb.SeriesRef{}, false
	}
	return ms.ref, true
}

// SeriesOf returns the identity of every series of one metric that holds a sample in the head. Not
// every series in the index: replay restores those whose samples a block took long ago, which no
// query can see. The lock is held only to copy the ids, so that a walk does not stall appends.
func (h *Head) SeriesOf(metric string) []tsdb.SeriesRef {
	h.mu.RLock()
	ids := h.postings.Postings(index.MetricName, metric)
	h.mu.RUnlock()
	out := make([]tsdb.SeriesRef, 0, len(ids))
	for _, id := range ids {
		ms := h.series(id)
		if ms == nil {
			continue
		}
		ms.mu.RLock()
		empty := len(ms.chunks) == 0
		ms.mu.RUnlock()
		if !empty {
			out = append(out, ms.ref)
		}
	}
	return out
}

// Lookup returns a view of the head's index that takes the head's lock on every call, for callers
// outside the head. [Head.Postings] is the live index, and reading it beside an append is a
// concurrent map access, which kills the process.
func (h *Head) Lookup() index.Lookup { return headLookup{h} }

// headLookup is [Head.Lookup]'s implementation. It takes the head's read lock per call.
type headLookup struct{ h *Head }

func (l headLookup) Postings(key, value string) []uint64 {
	l.h.mu.RLock()
	defer l.h.mu.RUnlock()
	return l.h.postings.Postings(key, value)
}

func (l headLookup) TagValues(key string) []string {
	l.h.mu.RLock()
	defer l.h.mu.RUnlock()
	return l.h.postings.TagValues(key)
}

func (l headLookup) TagKeys() []string {
	l.h.mu.RLock()
	defer l.h.mu.RUnlock()
	return l.h.postings.TagKeys()
}

func (l headLookup) AllSeries() []uint64 {
	l.h.mu.RLock()
	defer l.h.mu.RUnlock()
	return l.h.postings.AllSeries()
}

// Postings exposes the live index. It is **not** safe to call from another goroutine while the head
// is being appended to: the caller is responsible for the head's lock, which it has no way to take.
// Anything outside this package wants [Head.Lookup] instead; this remains for tests, which are
// single-threaded, and for the head's own use.
func (h *Head) Postings() *index.MemPostings {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.postings
}

// Select returns the series matching sel with samples in [from, to], sorted by key. A chunk that
// fails to decode is an error and never a short answer: a block cut writes what this returns and
// then drops it from the head and the log.
func (h *Head) Select(sel tsdb.Selector, from, to int64) ([]tsdb.SeriesSamples, error) {
	h.mu.RLock()
	ids := h.postings.Select(sel)
	h.mu.RUnlock()

	out := make([]tsdb.SeriesSamples, 0, len(ids))
	for _, id := range ids {
		ms := h.series(id)
		if ms == nil {
			continue
		}
		samples, err := ms.samplesIn(from, to)
		if err != nil {
			return nil, fmt.Errorf("head: reading series %s: %w", ms.ref.Key(), err)
		}
		if len(samples) == 0 {
			continue
		}
		out = append(out, tsdb.SeriesSamples{Series: ms.ref, Samples: samples})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Series.Key() < out[j].Series.Key() })
	return out, nil
}

func (ms *memSeries) samplesIn(from, to int64) ([]tsdb.Sample, error) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	var out []tsdb.Sample
	for _, c := range ms.chunks {
		if c.maxT < from || c.minT > to {
			continue
		}
		it := c.chunk.Iterator()
		for it.Next() {
			t, v := it.At()
			if t < from || t > to {
				continue
			}
			out = append(out, tsdb.Sample{T: t, V: v})
		}
		if err := it.Err(); err != nil {
			// Refuse: after a short read, the block cut would truncate the rest from the log too.
			return nil, fmt.Errorf("decoding chunk [%d, %d]: %w", c.minT, c.maxT, err)
		}
	}
	return out, nil
}

// Freeze refuses everything before mint from now on, and drops nothing. It is the first half of a
// block cut: a sample accepted below the boundary while the block is written would be in neither
// the block nor the head after [Head.Truncate]. It takes logMu, so that it cannot land inside a
// batch.
func (h *Head) Freeze(mint int64) {
	h.logMu.Lock()
	defer h.logMu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	if mint > h.minValid {
		h.minValid = mint
	}
}

// Truncate drops chunks that end before mint, and series left with none, once a block covers that
// range.
//
// It holds logMu throughout: an appender that had already resolved a series would otherwise append
// to one nothing can find, and the samples would be acknowledged and lost.
func (h *Head) Truncate(mint int64) (droppedSeries, droppedChunks int) {
	h.logMu.Lock()
	defer h.logMu.Unlock()

	h.mu.Lock()
	h.minValid = mint
	ids := make([]uint64, 0, len(h.byID))
	for id := range h.byID {
		ids = append(ids, id)
	}
	h.mu.Unlock()

	for _, id := range ids {
		ms := h.series(id)
		if ms == nil {
			continue
		}
		ms.mu.Lock()
		kept := ms.chunks[:0]
		for _, c := range ms.chunks {
			if c.maxT >= mint {
				kept = append(kept, c)
				continue
			}
			droppedChunks++
		}
		// The appender points into a chunk that is gone.
		if len(kept) != len(ms.chunks) && len(kept) == 0 {
			ms.app = nil
		}
		ms.chunks = kept
		empty := len(ms.chunks) == 0
		ref := ms.ref
		ms.mu.Unlock()

		if !empty {
			continue
		}
		h.forget(id, ref)
		droppedSeries++
	}
	return droppedSeries, droppedChunks
}

// forget removes a series from every index. The caller holds logMu (see Truncate). A second
// call must not decrement the metric's count again.
func (h *Head) forget(id uint64, ref tsdb.SeriesRef) {
	// Shard lock, then head lock, as in getOrCreate.
	sh := h.shardFor(ref.Key())
	sh.mu.Lock()
	defer sh.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.byID[id]; !ok {
		return
	}
	delete(sh.series, ref.Key())
	delete(h.byID, id)
	h.postings.Delete(id, ref)
	if n := h.perMetric[ref.Metric] - 1; n <= 0 {
		delete(h.perMetric, ref.Metric)
	} else {
		h.perMetric[ref.Metric] = n
	}
}

// forgetEmpty forgets each of these series that holds no sample, and reports
// how many it forgot. Same locking rule as forget.
func (h *Head) forgetEmpty(series []*memSeries) int {
	n := 0
	for _, ms := range series {
		ms.mu.RLock()
		empty := len(ms.chunks) == 0
		ms.mu.RUnlock()
		if empty {
			h.forget(ms.id, ms.ref)
			n++
		}
	}
	return n
}

// KeepForCheckpoint returns the log truncation policy for a head that refuses samples before
// minValid, normally [Head.MinValidTime] right after a cut. Too high a value silently deletes
// acknowledged data: from minValid on, the log is the only durable copy.
func KeepForCheckpoint(minValid int64) func(wal.Record) bool {
	return keepForCheckpoint(minValid)
}
