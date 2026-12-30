package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
	"github.com/tuvo1106/ozymandias/internal/sketch"
)

// MaxBinsPerRequest bounds the bins of one distribution answer, about 4 MB of JSON. A sketch's bins
// grow with the ratio of its largest to its smallest value: a millisecond to ten seconds is some
// 460 per bucket and group.
const MaxBinsPerRequest = 200_000

// Bin is one bar of a distribution: the range (Lower, Upper] and how many observations fell in it.
// Bounds, not the sketch's index, which means nothing without γ and the sign rule. Zero is its own
// bin, (0, 0].
type Bin struct {
	Lower, Upper float64
	Count        float64
}

// MarshalJSON writes [lower, upper, count], the same shape [Point] uses for a sample: an object per
// bin would triple the size of the field that dominates this response.
func (b Bin) MarshalJSON() ([]byte, error) {
	out := []byte{'['}
	for _, v := range []float64{b.Lower, b.Upper, b.Count} {
		if len(out) > 1 {
			out = append(out, ',')
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			// γ^k overflows a float64 above index 35490.
			out = append(out, "null"...)
			continue
		}
		out = strconv.AppendFloat(out, v, 'g', -1, 64)
	}
	return append(out, ']'), nil
}

// UnmarshalJSON reads [lower, upper, count]. A null bound is unbounded on that side, as
// [Bin.MarshalJSON] writes it; a null count is an error.
func (b *Bin) UnmarshalJSON(data []byte) error {
	var triple [3]*float64
	if err := json.Unmarshal(data, &triple); err != nil {
		return fmt.Errorf("bin: want [lower, upper, count]: %s", data)
	}
	if triple[2] == nil {
		return fmt.Errorf("bin: the count is null: %s", data)
	}
	b.Lower, b.Upper = math.Inf(-1), math.Inf(1)
	if triple[0] != nil {
		b.Lower = *triple[0]
	}
	if triple[1] != nil {
		b.Upper = *triple[1]
	}
	b.Count = *triple[2]
	return nil
}

// DistBucket is one output bucket's merged distribution. Count, Sum, Min and Max are exact, while
// the bins are accurate to the store's relative accuracy.
type DistBucket struct {
	T int64 `json:"t"`
	// Gamma is the ratio between this bucket's bin bounds, which is what the
	// relative accuracy of the sketches that merged into it comes to:
	// α = (γ-1)/(γ+1).
	//
	// Per bucket, not per response. Every sketch merging into *one* bucket agrees on γ —
	// sketchGroups refuses a group whose sketches do not — but two buckets need not, and neither
	// need two groups: reconfigure one host's accuracy and `dist:lat{*} by {host}` legitimately
	// returns several. A single top-level γ was therefore a number that described the first bucket
	// and was quietly applied to the rest. A client wanting one error bar for the axis can take the
	// largest.
	Gamma float64   `json:"gamma"`
	Count jsonFloat `json:"count"`
	Sum   jsonFloat `json:"sum"`
	Min   jsonFloat `json:"min"`
	Max   jsonFloat `json:"max"`
	Bins  []Bin     `json:"bins"`
}

// jsonFloat is a float64 that leaves as null when it is not finite: one such value would fail
// the whole response.
type jsonFloat float64

// MarshalJSON writes the number, or null when it is not finite.
func (f jsonFloat) MarshalJSON() ([]byte, error) {
	v := float64(f)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return []byte("null"), nil
	}
	return strconv.AppendFloat(nil, v, 'g', -1, 64), nil
}

// UnmarshalJSON reads a number, or null as NaN — so a value that left as null
// comes back as something a client can test rather than as a silent zero.
func (f *jsonFloat) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*f = jsonFloat(math.NaN())
		return nil
	}
	var v float64
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*f = jsonFloat(v)
	return nil
}

// DistSeries is one group's distribution over time.
type DistSeries struct {
	Metric string            `json:"metric"`
	Tags   map[string]string `json:"tags"`
	Scope  string            `json:"scope"`
	// Buckets carries only the buckets something landed in. A heatmap wants a gap where there was
	// no traffic, and every bucket carries its own timestamp, so an absent one is unambiguous — and
	// 1500 empty objects to say "nothing happened" is most of the response on a quiet metric.
	Buckets []DistBucket `json:"buckets"`
}

// Distribution is the answer to a `dist:` query.
type Distribution struct {
	From     int64        `json:"from"`
	To       int64        `json:"to"`
	Interval int64        `json:"interval"`
	Series   []DistSeries `json:"series"`
	// Bins is the total across every series, so a caller can see how close it
	// came to [MaxBinsPerRequest] before being refused.
	Bins     int      `json:"bins"`
	Warnings []string `json:"warnings"`
}

// Distribution answers `dist:metric{filter} by {keys}`: the merged sketch of every selected series,
// per bucket, as bins. The expression must be exactly one `dist:` query, because merging is the
// only operation a distribution has.
func (e *Evaluator) Distribution(ctx context.Context, req Request) (Distribution, error) {
	q, err := distQuery(req.Expr)
	if err != nil {
		return Distribution{}, err
	}
	g, err := e.plan(req)
	if err != nil {
		return Distribution{}, err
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

	st := newState(req, nil, g)
	groups, err := e.sketchGroups(ctx, q, g, st, e.metricKind(q.Metric))
	if err != nil {
		return Distribution{}, err
	}

	out := Distribution{
		From:     req.From,
		To:       req.To,
		Interval: g.interval,
		Series:   make([]DistSeries, 0, len(groups)),
		Warnings: st.warnings,
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	for _, sg := range groups {
		s := DistSeries{
			Metric:  q.Metric,
			Tags:    sg.tags,
			Scope:   scopeOf(sg.tags),
			Buckets: make([]DistBucket, 0, g.n),
		}
		for i, sk := range sg.buckets {
			// The store keeps count-0 sketches, whose +Inf min does not encode.
			if sk == nil || sk.Count() == 0 {
				continue
			}
			bins := binsOf(sk)
			out.Bins += len(bins)
			if out.Bins > MaxBinsPerRequest {
				return Distribution{}, badf(
					"this distribution needs more than %d bins; ask for a coarser interval, a narrower filter, or fewer groups",
					MaxBinsPerRequest)
			}
			s.Buckets = append(s.Buckets, DistBucket{
				T:     g.at(i),
				Gamma: sk.Gamma(),
				Count: jsonFloat(sk.Count()),
				Sum:   jsonFloat(sk.Sum()),
				Min:   jsonFloat(sk.Min()),
				Max:   jsonFloat(sk.Max()),
				Bins:  bins,
			})
		}
		out.Series = append(out.Series, s)
	}
	return out, nil
}

// distQuery checks that the expression is one `dist:` query and returns it.
func distQuery(n metricql.Node) (*metricql.Query, error) {
	q, ok := n.(*metricql.Query)
	if !ok {
		return nil, badf("this endpoint answers one `dist:` query; %s is an expression, and two distributions cannot be added or divided", n)
	}
	if q.Agg != metricql.Dist {
		return nil, badf("%s asks for a number, not a distribution: write `dist:%s{…}` here, or send this query to /api/v1/query", q, q.Metric)
	}
	// Refused rather than ignored: a distribution has no line to modify.
	if len(q.Modifiers) > 0 {
		return nil, badf(
			"%s: a distribution has no line to modify, so `.%s` would be ignored — merging is its only reduction, and the bucket width is the `interval` parameter",
			q, q.Modifiers[0].Kind)
	}
	return q, nil
}

// binsOf renders a merged sketch as value ranges, ascending. A negative bucket's index is of
// the absolute value, so those are walked backwards; the wrong way round gives a plausible,
// mirrored histogram.
func binsOf(s *sketch.Sketch) []Bin {
	gamma := s.Gamma()
	neg := s.NegativeBins()
	pos := s.PositiveBins()
	out := make([]Bin, 0, len(neg)+len(pos)+1)

	for i := len(neg) - 1; i >= 0; i-- {
		b := neg[i]
		out = append(out, Bin{
			Lower: -math.Pow(gamma, float64(b.Index)),
			Upper: -math.Pow(gamma, float64(b.Index-1)),
			Count: b.Count,
		})
	}
	if z := s.ZeroCount(); z > 0 {
		out = append(out, Bin{Lower: 0, Upper: 0, Count: z})
	}
	for _, b := range pos {
		out = append(out, Bin{
			Lower: math.Pow(gamma, float64(b.Index-1)),
			Upper: math.Pow(gamma, float64(b.Index)),
			Count: b.Count,
		})
	}
	return out
}
