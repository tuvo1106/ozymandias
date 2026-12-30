package eval

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
)

// call evaluates a function. The parser has checked its name and arguments against the same
// table, so the default arm is a bug.
func (e *Evaluator) call(ctx context.Context, c *metricql.Call, g grid, st *state) (frame, error) {
	// timeshift changes what its argument is evaluated over, so it runs first.
	if c.Func == "timeshift" {
		return e.timeshift(ctx, c, g, st)
	}
	// A mode name, not a value.
	args := make([]frame, len(c.Args))
	for i, a := range c.Args {
		if _, isString := a.(*metricql.String); isString {
			continue
		}
		f, err := e.node(ctx, a, g, st)
		if err != nil {
			return frame{}, err
		}
		args[i] = f
	}
	label := c.String()
	switch c.Func {
	case "abs":
		return pointwise(args[0], label, math.Abs), nil
	case "log2":
		return pointwise(args[0], label, positiveLog(math.Log2)), nil
	case "log10":
		return pointwise(args[0], label, positiveLog(math.Log10)), nil
	case "clamp_min":
		lo := literal(c.Args[1])
		return pointwise(args[0], label, func(v float64) float64 { return max(v, lo) }), nil
	case "clamp_max":
		hi := literal(c.Args[1])
		return pointwise(args[0], label, func(v float64) float64 { return min(v, hi) }), nil
	case "diff":
		return perLine(args[0], label, diff), nil
	case "moving_avg":
		n := int(literal(c.Args[1]))
		if n < 1 {
			return frame{}, badf("moving_avg needs a window of at least one bucket, not %v", literal(c.Args[1]))
		}
		return perLine(args[0], label, func(v []float64) []float64 { return movingAvg(v, n) }), nil
	case "top":
		return top(args[0], label, c)
	case "histogram_quantile":
		return histogramQuantile(args[1], label, literal(c.Args[0]), g)
	}
	return frame{}, badf("%s parses but is not implemented", c.Func)
}

// literal reads a number-shaped argument. The parser guarantees the shape, so
// this cannot fail; a zero here would mean the signature table and the switch
// above disagree about which argument is which.
func literal(n metricql.Node) float64 {
	switch v := n.(type) {
	case *metricql.Number:
		return v.Value
	case *metricql.Unary:
		if inner, ok := v.X.(*metricql.Number); ok {
			return -inner.Value
		}
	}
	return 0
}

// pointwise applies fn to every bucket of every line.
func pointwise(f frame, label string, fn func(float64) float64) frame {
	if f.isScalar {
		return frame{scalar: fn(f.scalar), isScalar: true, metric: label}
	}
	out := frame{metric: label, groups: make([]*group, 0, len(f.groups))}
	for _, grp := range f.groups {
		out.groups = append(out.groups, mapValues(grp, fn))
	}
	return out
}

// perLine applies fn to a whole line at once, for the functions whose answer
// at one bucket depends on its neighbours.
func perLine(f frame, label string, fn func([]float64) []float64) frame {
	if f.isScalar {
		flat := fn([]float64{f.scalar, f.scalar})
		return frame{scalar: flat[len(flat)-1], isScalar: true, metric: label}
	}
	out := frame{metric: label, groups: make([]*group, 0, len(f.groups))}
	for _, grp := range f.groups {
		out.groups = append(out.groups, &group{tags: grp.tags, values: fn(grp.values)})
	}
	return out
}

// positiveLog guards a logarithm's domain. log of zero or a negative is not a
// number, and a null is the honest way to draw "there is no answer here"
// rather than -Inf, which would rescale the chart to nothing.
func positiveLog(fn func(float64) float64) func(float64) float64 {
	return func(v float64) float64 {
		if v <= 0 {
			return math.NaN()
		}
		return fn(v)
	}
}

// diff is the change from the previous bucket. Null if either is, and in the first.
func diff(v []float64) []float64 {
	out := make([]float64, len(v))
	for i := range v {
		if i == 0 || math.IsNaN(v[i]) || math.IsNaN(v[i-1]) {
			out[i] = math.NaN()
			continue
		}
		out[i] = v[i] - v[i-1]
	}
	return out
}

// movingAvg is the mean of the last n buckets, nulls skipped. A bucket with no
// real value in its window stays null: smoothing should not invent data where
// there was none, only smooth what is there.
func movingAvg(v []float64, n int) []float64 {
	out := make([]float64, len(v))
	for i := range v {
		var sum float64
		var count int
		for j := max(0, i-n+1); j <= i; j++ {
			if math.IsNaN(v[j]) {
				continue
			}
			sum += v[j]
			count++
		}
		if count == 0 {
			out[i] = math.NaN()
			continue
		}
		out[i] = sum / float64(count)
	}
	return out
}

// top keeps the n highest (or lowest) lines, ranked by reducing each to one number, after
// everything else.
func top(f frame, label string, c *metricql.Call) (frame, error) {
	if f.isScalar {
		return frame{scalar: f.scalar, isScalar: true, metric: label}, nil
	}
	n := int(literal(c.Args[1]))
	if n < 1 {
		return frame{}, badf("top needs a count of at least one, not %v", literal(c.Args[1]))
	}
	reducer, order := "mean", "desc"
	if len(c.Args) > 2 {
		reducer = c.Args[2].(*metricql.String).Value
	}
	if len(c.Args) > 3 {
		order = c.Args[3].(*metricql.String).Value
	}
	type ranked struct {
		g     *group
		score float64
	}
	scored := make([]ranked, 0, len(f.groups))
	for _, grp := range f.groups {
		scored = append(scored, ranked{g: grp, score: reduce(grp.values, reducer)})
	}
	// A line of nulls sorts last in both directions.
	slices.SortStableFunc(scored, func(a, b ranked) int {
		switch {
		case math.IsNaN(a.score) && math.IsNaN(b.score):
			return strings.Compare(describe(a.g), describe(b.g))
		case math.IsNaN(a.score):
			return 1
		case math.IsNaN(b.score):
			return -1
		case a.score == b.score:
			return strings.Compare(describe(a.g), describe(b.g))
		case (a.score > b.score) == (order == "desc"):
			return -1
		default:
			return 1
		}
	})
	out := frame{metric: label}
	for i, r := range scored {
		if i == n {
			break
		}
		out.groups = append(out.groups, r.g)
	}
	return out, nil
}

// reduce collapses a line to the one number a ranking compares. Nulls are
// skipped; a line of nothing but nulls reduces to NaN, which top sorts last.
func reduce(v []float64, how string) float64 {
	var sum, best float64
	count := 0
	last := math.NaN()
	for _, x := range v {
		if math.IsNaN(x) {
			continue
		}
		if count == 0 {
			best = x
		}
		switch how {
		case "min":
			best = min(best, x)
		case "max":
			best = max(best, x)
		}
		sum += x
		last = x
		count++
	}
	if count == 0 {
		return math.NaN()
	}
	switch how {
	case "sum":
		return sum
	case "min", "max":
		return best
	case "last":
		return last
	default:
		return sum / float64(count)
	}
}

// timeshift evaluates its argument over a moved window and reports it against the original
// timestamps. The grid is shifted, not the result, because the data has to be read from there.
func (e *Evaluator) timeshift(ctx context.Context, c *metricql.Call, g grid, st *state) (frame, error) {
	offset := int64(literal(c.Args[1]))
	// Off the grid it would compare windows of different shapes.
	if offset%g.interval != 0 {
		return frame{}, badf(
			"timeshift by %ds is not a whole number of %ds buckets; use a multiple of the interval so the two windows line up",
			offset, g.interval)
	}
	shifted := grid{first: g.first + offset, interval: g.interval, n: g.n}
	// Unbounded, a large shift overflows and inverts the range.
	end := shifted.first + int64(shifted.n)*shifted.interval
	if shifted.first < 0 || end > maxTime || end < shifted.first {
		return frame{}, badf(
			"timeshift by %ds moves the window outside the representable range of [0, %d]", offset, maxTime)
	}
	f, err := e.node(ctx, c.Args[0], shifted, st)
	if err != nil {
		return frame{}, err
	}
	f.metric = c.String()
	return f, nil
}

// histogramQuantile interpolates a quantile from Prometheus-style cumulative buckets, linearly
// within one, as Prometheus does. It is wrong by up to the bucket's width; pXX on a sketch is
// not.
func histogramQuantile(f frame, label string, q float64, g grid) (frame, error) {
	if q < 0 || q > 1 {
		return frame{}, badf("histogram_quantile needs a quantile in [0,1], not %v", q)
	}
	if f.isScalar {
		return frame{}, badf("histogram_quantile needs a query grouped by %q, not a number", upperBound)
	}
	type hist struct {
		tags   map[string]string
		bounds []float64
		lines  []*group
	}
	hists := map[string]*hist{}
	var order []string
	for _, grp := range f.groups {
		raw, ok := grp.tags[upperBound]
		if !ok {
			return frame{}, badf(
				"histogram_quantile needs the bucket boundary in the grouping: add `by {%s}` to the query it is given",
				upperBound)
		}
		bound, err := parseBound(raw)
		if err != nil {
			return frame{}, err
		}
		rest := make(map[string]string, len(grp.tags)-1)
		for k, v := range grp.tags {
			if k != upperBound {
				rest[k] = v
			}
		}
		// Not Scope, which joins tags without escaping: two histograms could be pooled.
		key := (&group{tags: rest}).key()
		h := hists[key]
		if h == nil {
			h = &hist{tags: rest}
			hists[key] = h
			order = append(order, key)
		}
		h.bounds = append(h.bounds, bound)
		h.lines = append(h.lines, grp)
	}

	out := frame{metric: label}
	for _, key := range order {
		h := hists[key]
		idx := make([]int, len(h.bounds))
		for i := range idx {
			idx[i] = i
		}
		slices.SortFunc(idx, func(a, b int) int {
			switch {
			case h.bounds[a] < h.bounds[b]:
				return -1
			case h.bounds[a] > h.bounds[b]:
				return 1
			default:
				return 0
			}
		})
		grp := &group{tags: h.tags, values: make([]float64, g.n)}
		counts := make([]float64, len(idx))
		bounds := make([]float64, len(idx))
		for i, j := range idx {
			bounds[i] = h.bounds[j]
		}
		for b := range g.n {
			for i, j := range idx {
				counts[i] = h.lines[j].values[b]
			}
			grp.values[b] = interpolate(bounds, counts, q)
		}
		out.groups = append(out.groups, grp)
	}
	return out, nil
}

// upperBound is the tag an OpenMetrics histogram's bucket boundary is carried
// in, matching what the openmetrics check emits.
const upperBound = "upper_bound"

// parseBound reads a bucket boundary, "+Inf" and negatives included. ParseFloat, not a scan,
// which would read "10abc" as 10. NaN is refused, because a bucket has to sort.
func parseBound(s string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) {
		return 0, badf("%s=%q is not a bucket boundary", upperBound, s)
	}
	return v, nil
}

// interpolate finds the quantile in cumulative counts: counts[i] observations at or below
// bounds[i], ascending. The lowest bucket's floor is assumed to be zero, as in Prometheus.
func interpolate(bounds, counts []float64, q float64) float64 {
	total := math.NaN()
	for i := len(counts) - 1; i >= 0; i-- {
		if !math.IsNaN(counts[i]) {
			total = counts[i]
			break
		}
	}
	if math.IsNaN(total) || total <= 0 {
		return math.NaN()
	}
	rank := q * total
	lowerBound, lowerCount := 0.0, 0.0
	first := true
	for i, c := range counts {
		if math.IsNaN(c) {
			continue
		}
		if c < rank {
			lowerBound, lowerCount = bounds[i], c
			first = false
			continue
		}
		switch {
		case math.IsInf(bounds[i], 1):
			// There is no upper bound to interpolate towards.
			return lowerBound
		case first && bounds[i] <= 0:
			// Interpolating from 0 would run backwards.
			return bounds[i]
		case c == lowerCount:
			return bounds[i]
		}
		return lowerBound + (bounds[i]-lowerBound)*(rank-lowerCount)/(c-lowerCount)
	}
	return lowerBound
}
