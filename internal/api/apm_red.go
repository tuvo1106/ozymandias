package api

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
	"github.com/tuvo1106/ozymandias/internal/query/metricql/eval"
	"github.com/tuvo1106/ozymandias/internal/sketchstore"
	"github.com/tuvo1106/ozymandias/internal/tsdb"
)

// red is one row of a requests/errors/latency table.
type red struct {
	Service string `json:"service"`
	Env     string `json:"env,omitempty"`
	// Name is the entry span's name (http.request, arq.job): a service with two
	// kinds of entry has a row for each, because latency percentiles of different
	// operations cannot honestly be merged.
	Name      string    `json:"name"`
	Resource  string    `json:"resource,omitempty"`
	Requests  float64   `json:"requests"`
	PerSecond float64   `json:"requests_per_second"`
	Errors    float64   `json:"errors"`
	ErrorPct  float64   `json:"error_pct"`
	P50Ms     *float64  `json:"p50_ms"`
	P95Ms     *float64  `json:"p95_ms"`
	P99Ms     *float64  `json:"p99_ms"`
	Spark     []float64 `json:"sparkline"`
}

// matcher renders key:value for a metricql filter. Values are raw text there, with
// no quoting, so one holding a character the grammar reserves cannot be asked
// for; that is reported rather than silently queried as something else.
func matcher(key, value string) (string, error) {
	if strings.ContainsAny(value, ",{}\n\r") {
		return "", fmt.Errorf("%s %q contains a comma, brace or newline, which a metric query cannot express", key, value)
	}
	return key + ":" + value, nil
}

func redSelector(env, service string) (string, error) {
	var matchers []string
	for _, kv := range [][2]string{{"env", env}, {"service", service}} {
		if kv[1] == "" {
			continue
		}
		m, err := matcher(kv[0], kv[1])
		if err != nil {
			return "", &badInput{err}
		}
		matchers = append(matchers, m)
	}
	if len(matchers) == 0 {
		return "{*}", nil
	}
	return "{" + strings.Join(matchers, ",") + "}", nil
}

// entryNames lists the entry span names that have statistics (http.request, arq.job).
func (a *APM) entryNames(ctx context.Context) (names []string, truncated bool, err error) {
	metrics, err := a.Store.MetricNames(ctx, "trace.", 1000)
	if err != nil {
		return nil, false, err
	}
	for _, n := range metrics {
		if base, ok := strings.CutSuffix(n, ".hits"); ok {
			names = append(names, strings.TrimPrefix(base, "trace."))
		}
	}
	if len(names) > maxEntryNames {
		return names[:maxEntryNames], true, nil
	}
	return names, false, nil
}

func (a *APM) red(ctx context.Context, env, service string, by []string, from, to int64) ([]red, bool, error) {
	if to <= from {
		to = from + 1
	}
	sel, err := redSelector(env, service)
	if err != nil {
		return nil, false, err
	}
	names, truncated, err := a.entryNames(ctx)
	if err != nil {
		return nil, false, err
	}
	// One evaluator over one snapshot: a bucket landing between reads would give a row a p95 and no p50.
	ev := &eval.Evaluator{Store: a.Store, Types: a.Types}
	if a.Sketches != nil {
		ev.Sketches = &snapshotSketches{inner: a.Sketches}
	}
	t := &redTable{ev: ev, scope: sel + " by {" + strings.Join(by, ",") + "}", from: from, to: to, rows: map[redKey]*red{}}
	for _, name := range names {
		if err := t.addCounts(ctx, name); err != nil {
			return nil, false, err
		}
		if a.Sketches == nil {
			continue
		}
		if err := t.addPercentiles(ctx, name); err != nil {
			return nil, false, err
		}
	}
	return t.sorted(), truncated, nil
}

type redKey struct{ name, service, env, resource string }

type redTable struct {
	ev       *eval.Evaluator
	scope    string // every query's filter and grouping
	from, to int64
	rows     map[redKey]*red
}

func keyOf(name string, s eval.Series) redKey {
	return redKey{name, s.Tags["service"], s.Tags["env"], s.Tags["resource"]}
}

// overWindow reads one value for the whole window. It is clamped: a bucket this wide would
// otherwise read everything ever stored.
func (t *redTable) overWindow(ctx context.Context, q string) ([]eval.Series, error) {
	return t.run(ctx, q, wholeWindow, true)
}

func (t *redTable) run(ctx context.Context, q string, interval int64, clamp bool) ([]eval.Series, error) {
	node, err := metricql.Parse(q)
	if err != nil {
		return nil, err
	}
	res, err := t.ev.Eval(ctx, eval.Request{Expr: node, From: t.from, To: t.to, Interval: interval, ClampToWindow: clamp})
	return res.Series, err
}

// addCounts fills requests, errors and the sparkline. Only requests make a row.
func (t *redTable) addCounts(ctx context.Context, name string) error {
	count := func(what string) string { return "sum:trace." + name + "." + what + t.scope + ".as_count()" }
	hits, err := t.overWindow(ctx, count("hits"))
	if err != nil {
		return err
	}
	for _, s := range hits {
		if n := sumPoints(s); n > 0 {
			k := keyOf(name, s)
			t.rows[k] = &red{Service: k.service, Env: k.env, Name: name, Resource: k.resource, Requests: n}
		}
	}
	errs, err := t.overWindow(ctx, count("errors"))
	if err != nil {
		return err
	}
	for _, s := range errs {
		if row := t.rows[keyOf(name, s)]; row != nil {
			row.Errors = sumPoints(s)
		}
	}
	// Whole buckets, not clamped, or every service would dip at the window's start.
	spark, err := t.run(ctx, count("hits"), max((t.to-t.from)/sparkPoints, 1), false)
	if err != nil {
		return err
	}
	for _, s := range spark {
		if row := t.rows[keyOf(name, s)]; row != nil {
			for _, p := range s.Points {
				row.Spark = append(row.Spark, nanToZero(p.V))
			}
		}
	}
	return nil
}

// addPercentiles reads each over the whole window: averaging per-bucket percentiles would be wrong.
func (t *redTable) addPercentiles(ctx context.Context, name string) error {
	for _, q := range []struct {
		fn  string
		set func(*red, *float64)
	}{
		{"p50", func(r *red, ms *float64) { r.P50Ms = ms }},
		{"p95", func(r *red, ms *float64) { r.P95Ms = ms }},
		{"p99", func(r *red, ms *float64) { r.P99Ms = ms }},
	} {
		series, err := t.overWindow(ctx, q.fn+":trace."+name+".duration"+t.scope)
		if err != nil {
			return err
		}
		for _, s := range series {
			row := t.rows[keyOf(name, s)]
			if row == nil {
				continue
			}
			if seconds, ok := lastValue(s); ok {
				ms := seconds * 1000
				q.set(row, &ms)
			}
		}
	}
	return nil
}

func (t *redTable) sorted() []red {
	out := make([]red, 0, len(t.rows))
	for _, row := range t.rows {
		row.PerSecond = row.Requests / float64(t.to-t.from)
		if row.Requests > 0 {
			row.ErrorPct = row.Errors / row.Requests * 100
		}
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Requests != out[j].Requests {
			return out[i].Requests > out[j].Requests
		}
		return out[i].Service+out[i].Name+out[i].Resource < out[j].Service+out[j].Name+out[j].Resource
	})
	return out
}

func sumPoints(s eval.Series) (n float64) {
	for _, p := range s.Points {
		if !math.IsNaN(p.V) {
			n += p.V
		}
	}
	return n
}

func lastValue(s eval.Series) (v float64, ok bool) {
	for _, p := range slices.Backward(s.Points) {
		if !math.IsNaN(p.V) {
			return p.V, true
		}
	}
	return 0, false
}

func nanToZero(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// snapshotSketches serves a request's repeated reads of one series from the
// first read. The points are handed out as stored; the evaluator clones before
// it merges (percentile.go), so replaying them is safe.
type snapshotSketches struct {
	inner eval.SketchReader
	mu    sync.Mutex
	got   map[snapKey][]sketchstore.Point
}

type snapKey struct {
	series   string
	from, to int64
}

func (s *snapshotSketches) ReadEach(ctx context.Context, ref tsdb.SeriesRef, from, to int64, fn func(sketchstore.Point) error) error {
	k := snapKey{ref.Key(), from, to}
	s.mu.Lock()
	pts, ok := s.got[k]
	s.mu.Unlock()
	if !ok {
		err := s.inner.ReadEach(ctx, ref, from, to, func(p sketchstore.Point) error {
			pts = append(pts, p)
			return nil
		})
		if err != nil {
			return err
		}
		s.mu.Lock()
		if s.got == nil {
			s.got = map[snapKey][]sketchstore.Point{}
		}
		s.got[k] = pts
		s.mu.Unlock()
	}
	for _, p := range pts {
		if err := fn(p); err != nil {
			return err
		}
	}
	return nil
}
