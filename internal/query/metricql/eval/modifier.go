package eval

import (
	"math"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// applyModifiers runs a query's modifiers in the order written. rollup was consumed when the
// grid was chosen.
func applyModifiers(f frame, q *metricql.Query, g grid, kind wire.Kind, st *state) (frame, error) {
	_, isPercentile := q.Agg.Quantile()
	for _, m := range q.Modifiers {
		switch m.Kind {
		case metricql.ModRollup:
			// Merging is the only reduction that keeps a percentile's error bound.
			if isPercentile && m.Method != "" {
				st.warnf(
					"%s merges sketches, so the rollup method %q is not used; the bucket width still is",
					q.Agg, m.Method)
			}
		case metricql.ModAsRate, metricql.ModAsCount:
			if err := rateApplies(q, m.Kind, kind); err != nil {
				return frame{}, err
			}
			scale := 1 / float64(g.interval)
			if m.Kind == metricql.ModAsCount {
				// A count is already the count over its bucket.
				if kind != wire.KindRate {
					continue
				}
				scale = float64(g.interval)
			}
			for _, grp := range f.groups {
				for i, v := range grp.values {
					grp.values[i] = v * scale
				}
			}
		case metricql.ModFill:
			fill(f, fillMode(m.Method), m.Seconds, g)
		default:
			return frame{}, badf("unknown modifier %q", m.Kind)
		}
	}
	return f, nil
}

// rateApplies refuses as_rate and as_count on a metric where the answer would
// be a number with no meaning. Dividing a temperature by sixty is arithmetic,
// not a rate.
func rateApplies(q *metricql.Query, mod metricql.ModKind, kind wire.Kind) error {
	switch kind {
	case wire.KindCount, wire.KindRate:
		return nil
	case "":
		return nil
	default:
		return badf("%s is a %s, so .%s() does not apply to it — only a count or a rate has one",
			q.Metric, kind, mod)
	}
}

// fillMode is how empty buckets are replaced.
type fillMode string

// The fill modes, matching the grammar's.
const (
	fillNull   fillMode = "null"
	fillZero   fillMode = "zero"
	fillLast   fillMode = "last"
	fillLinear fillMode = "linear"
)

// fill replaces null buckets in place. limit, in seconds, is a distance from real data and not
// a gap length: `fill(last, 300)` fills five minutes of any gap. Zero is no bound.
//
// `last` and `linear` leave a leading run alone, and `linear` a trailing one: there is no
// value to go from.
func fill(f frame, mode fillMode, limit int64, g grid) {
	if mode == fillNull || mode == "" {
		return
	}
	reach := g.n
	if limit > 0 {
		reach = int(limit / g.interval)
	}
	for _, grp := range f.groups {
		v := grp.values
		for i := 0; i < len(v); i++ {
			if !math.IsNaN(v[i]) {
				continue
			}
			j := i
			for j < len(v) && math.IsNaN(v[j]) {
				j++
			}
			switch {
			case i == 0:
				// Zero needs no value behind it, but a limit has nothing to measure from.
				if mode == fillZero && limit == 0 {
					for k := range j {
						v[k] = 0
					}
				}
			case mode == fillZero:
				for k := i; k < j && k-i < reach; k++ {
					v[k] = 0
				}
			case mode == fillLast:
				for k := i; k < j && k-i < reach; k++ {
					v[k] = v[i-1]
				}
			case mode == fillLinear && j < len(v):
				// linear needs a point ahead.
				lo, step := v[i-1], (v[j]-v[i-1])/float64(j-i+1)
				for k := i; k < j && k-i < reach; k++ {
					v[k] = lo + step*float64(k-i+1)
				}
			}
			i = j - 1
		}
	}
}
