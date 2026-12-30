package eval

import (
	"context"
	"fmt"
	"strings"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
	"github.com/tuvo1106/ozymandias/internal/tsdb"
)

// MaxQueriesPerBatch bounds one [Evaluator.Batch] call: a dense dashboard has about thirty.
const MaxQueriesPerBatch = 50

// SelectionCacheBytes is how much one request may hold on to so that later queries can reuse
// selections: a little over the largest one, [MaxSeriesPerNode] x [MaxBuckets] x 8 = 12 MB. In
// bytes, because selections vary by orders of magnitude. Once spent, the request stops caching and
// keeps answering.
const SelectionCacheBytes = 16 << 20

// Outcome is one query's answer within a batch: a result, or the error that query failed with.
//
// Both rather than `([]Result, error)`, because a dashboard is a set of independent questions and
// one bad widget must not blank the other eleven. The caller decides what a failure is worth — the
// HTTP layer reports it per query, where it can be rendered in the widget that asked.
type Outcome struct {
	Result Result
	Err    error
}

// Batch evaluates several queries against one window. Queries that select the same series on the
// same grid share the select-and-reduce half, whatever their grouping, which is why the window and
// interval are the batch's (ADR-0016, ADR-0018).
//
// [DefaultTimeout] bounds the whole call. When it runs out, the queries that finished are returned
// and the rest fail with the deadline. Sequential, because the queries that would run side by side
// are the ones that share.
func (e *Evaluator) Batch(ctx context.Context, reqs []Request) ([]Outcome, error) {
	if len(reqs) == 0 {
		return nil, badf("a batch needs at least one query")
	}
	if len(reqs) > MaxQueriesPerBatch {
		return nil, badf("a batch carries %d queries; the limit is %d", len(reqs), MaxQueriesPerBatch)
	}
	timeout := e.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	shared := &selections{budget: SelectionCacheBytes}
	out := make([]Outcome, len(reqs))
	for i, req := range reqs {
		res, err := e.evalWith(ctx, req, shared)
		out[i] = Outcome{Result: res, Err: err}
	}
	return out, nil
}

// evalWith is [Evaluator.Eval] without the timeout, against a given selection
// cache. Eval passes a cache of its own so that a single query behaves exactly
// as a batch of one — one code path, not two that can drift.
func (e *Evaluator) evalWith(ctx context.Context, req Request, shared *selections) (Result, error) {
	g, err := e.plan(req)
	if err != nil {
		return Result{}, err
	}
	st := newState(req, shared, g)
	f, err := e.node(ctx, req.Expr, g, st)
	if err != nil {
		return Result{}, err
	}
	res := Result{
		From:     req.From,
		To:       req.To,
		Interval: g.interval,
		Series:   f.lines(req.Expr, g),
		Warnings: st.warnings,
	}
	if res.Warnings == nil {
		res.Warnings = []string{}
	}
	return res, nil
}

// bucketed is one selected series reduced onto the grid: the work that two queries can share.
// Grouping, which needs ref, is not shared.
type bucketed struct {
	ref    tsdb.SeriesRef
	values []float64
}

// selections memoizes select-and-reduce within one request. Not safe for concurrent use. Once
// the budget is gone it stops taking entries.
type selections struct {
	entries map[string][]bucketed
	budget  int
	// hits and stores are for the benchmark and the milestone notes: a sharing
	// claim nobody measured is a sharing claim.
	hits, stores int
}

// get returns a cached selection. A nil cache is a miss, which is what makes
// the cache optional at every call site.
func (s *selections) get(key string) ([]bucketed, bool) {
	if s == nil {
		return nil, false
	}
	series, ok := s.entries[key]
	if ok {
		s.hits++
	}
	return series, ok
}

// put remembers a selection if the budget allows.
func (s *selections) put(key string, series []bucketed) {
	if s == nil {
		return
	}
	size := 0
	for _, b := range series {
		size += len(b.values) * 8
	}
	if size > s.budget {
		return
	}
	if s.entries == nil {
		s.entries = make(map[string][]bucketed)
	}
	s.budget -= size
	s.entries[key] = series
	s.stores++
}

// selectionKey identifies what a shared selection depends on. Every string is written with %q,
// so that no two keys collide and serve one query's data to another.
func selectionKey(sel tsdb.Selector, post postFilter, g grid, method rollup, st *state) string {
	var b strings.Builder
	fmt.Fprintf(&b, "m=%q", sel.Metric)
	for _, m := range sel.Matchers {
		fmt.Fprintf(&b, " s=%q/%d/%q", m.Key, m.Type, m.Value)
	}
	for _, m := range post {
		fmt.Fprintf(&b, " p=%q/%t/%t", m.Key, m.Neg, m.In)
		for _, v := range m.Values {
			fmt.Fprintf(&b, ",%q", v)
		}
	}
	fmt.Fprintf(&b, " g=%d/%d/%d r=%q", g.first, g.interval, g.n, method)
	if st != nil && st.clamp != nil {
		// A clamped read holds different samples.
		from, to := st.readRange(g)
		fmt.Fprintf(&b, " w=%d/%d", from, to)
	}
	return b.String()
}

// selectBucketed is the shared half of a query node: everything up to the grouping. Only a
// complete selection is cached, so a hit can never be one that was refused as too large.
func (e *Evaluator) selectBucketed(
	ctx context.Context, q *metricql.Query, sel tsdb.Selector, post postFilter,
	g grid, method rollup, st *state,
) ([]bucketed, error) {
	key := selectionKey(sel, post, g, method, st)
	if series, ok := st.shared.get(key); ok {
		return series, nil
	}

	from, to := st.readRange(g)
	set, err := e.Store.Select(ctx, sel, from, to)
	if err != nil {
		return nil, err
	}
	defer set.Close()

	var series []bucketed
	selected := 0
	for set.Next() {
		ref := set.Series()
		if !post.matches(ref) {
			continue
		}
		if selected++; selected > MaxSeriesPerNode {
			return nil, tooManySeries(q)
		}
		values := bucketize(set.Iterator(), g, method)
		if values == nil {
			continue
		}
		// The store may reuse the tag slice.
		series = append(series, bucketed{ref: cloneRef(ref), values: values})
	}
	if err := set.Err(); err != nil {
		return nil, err
	}
	st.shared.put(key, series)
	return series, nil
}

// cloneRef copies a ref's tags so it can outlive the iterator that produced it.
func cloneRef(ref tsdb.SeriesRef) tsdb.SeriesRef {
	tags := make([]tsdb.Tag, len(ref.Tags))
	copy(tags, ref.Tags)
	return tsdb.SeriesRef{Metric: ref.Metric, Tags: tags}
}
