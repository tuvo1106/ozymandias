package eval

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
	"github.com/tuvo1106/ozymandias/internal/sketch"
	"github.com/tuvo1106/ozymandias/internal/sketchstore"
	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// percentile merges every sketch in a group's bucket, then takes the quantile. Never the other
// way round: the mean of two p95s is not a p95. Series are selected through `<metric>.count`
// (ADR-0015).
func (e *Evaluator) percentile(ctx context.Context, q *metricql.Query, g grid, st *state, kind wire.Kind) (frame, error) {
	quantile, _ := q.Agg.Quantile()
	groups, err := e.sketchGroups(ctx, q, g, st, kind)
	if err != nil {
		return frame{}, err
	}
	f := frame{metric: q.Metric, groups: make([]*group, 0, len(groups))}
	for _, sg := range groups {
		grp := &group{tags: sg.tags, values: make([]float64, g.n)}
		for i := range grp.values {
			grp.values[i] = sg.quantile(i, quantile)
		}
		f.groups = append(f.groups, grp)
	}
	return applyModifiers(f, q, g, kind, st)
}

// sketchGroups selects the series a query names and merges their sketches per group and
// bucket, for [Evaluator.percentile] and [Evaluator.Distribution].
func (e *Evaluator) sketchGroups(ctx context.Context, q *metricql.Query, g grid, st *state, kind wire.Kind) ([]*sketchGroup, error) {
	if kind != "" && kind != wire.KindDistribution {
		return nil, badf("%s is a %s, not a distribution, so it has no %s", q.Metric, kind, q.Agg)
	}
	if e.Sketches == nil {
		return nil, fmt.Errorf("%s: %w", q.Agg, ErrNoSketchStore)
	}
	sel, post, err := e.selector(q, st)
	if err != nil {
		return nil, err
	}
	sel.Metric = q.Metric + wire.SuffixCount

	from, to := st.readRange(g)
	set, err := e.Store.Select(ctx, sel, from, to)
	if err != nil {
		return nil, err
	}
	defer set.Close()

	groups := map[string]*sketchGroup{}
	var order []string
	selected := 0
	for set.Next() {
		counted := set.Series()
		if !post.matches(counted) {
			continue
		}
		if selected++; selected > MaxSeriesPerNode {
			return nil, tooManySeries(q)
		}
		// Sketches are filed under the metric, their series under <metric>.count.
		ref := tsdb.SeriesRef{Metric: q.Metric, Tags: counted.Tags}
		key, tags := groupOf(counted, q.By)
		sg := groups[key]
		if sg == nil {
			sg = &sketchGroup{tags: tags, buckets: make([]*sketch.Sketch, g.n)}
		}
		seen := false
		err := e.Sketches.ReadEach(ctx, ref, from, to, func(p sketchstore.Point) error {
			landed, err := sg.add(p, g)
			if err != nil {
				return err
			}
			// Or a group of nothing but nulls would appear in the legend.
			seen = seen || landed
			return nil
		})
		if errors.Is(err, sketch.ErrIncompatible) {
			// Not a badf: the caller cannot rewrite their way out of it.
			return nil, fmt.Errorf("%w: %s: %w", ErrSketchesDisagree, q.Metric, err)
		}
		if err != nil {
			return nil, err
		}
		if seen && groups[key] == nil {
			groups[key] = sg
			order = append(order, key)
		}
	}
	if err := set.Err(); err != nil {
		return nil, err
	}
	out := make([]*sketchGroup, 0, len(order))
	for _, key := range order {
		out = append(out, groups[key])
	}
	return out, nil
}

// sketchGroup holds one group's merged sketch per output bucket.
type sketchGroup struct {
	tags    map[string]string
	buckets []*sketch.Sketch
}

// add folds one stored sketch into its bucket, and reports whether it landed on the grid. The
// first is cloned: it belongs to the store.
func (s *sketchGroup) add(p sketchstore.Point, g grid) (bool, error) {
	i, ok := g.index(p.TimeMs / 1000)
	if !ok {
		return false, nil
	}
	if s.buckets[i] == nil {
		s.buckets[i] = p.Sketch.Clone()
		return true, nil
	}
	// Answering from the sketches that agree would be confidently wrong.
	return true, s.buckets[i].Merge(p.Sketch)
}

func (s *sketchGroup) quantile(i int, q float64) float64 {
	if s.buckets[i] == nil {
		return math.NaN()
	}
	v, err := s.buckets[i].Quantile(q)
	if err != nil {
		return math.NaN()
	}
	return v
}
