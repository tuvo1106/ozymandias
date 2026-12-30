package eval

import (
	"fmt"

	"github.com/tuvo1106/ozymandias/internal/query/metricql"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// maxTime is the newest accepted timestamp, 9999-12-31T23:59:59Z. Unix seconds
// are unbounded but the bucket arithmetic is not — it multiplies back out to
// milliseconds — so the window is checked before anything computes with it.
const maxTime = 253402300799

// DefaultInterval aims for about 300 points across the range, in whole
// multiples of the agent's ten-second flush: a bucket narrower than the data's
// own resolution is just a bucket that is mostly empty.
func DefaultInterval(from, to int64) int64 {
	iv := (to - from + 299) / 300
	iv = (iv + 9) / 10 * 10
	return max(iv, 10)
}

// ValidateWindow checks what can be known about a window before an expression is
// looked at: that it runs forwards, that it is within the representable range,
// and that the interval is not negative.
//
// Exported because a batch needs to refuse a bad window *once*, at the request
// level, rather than once per query. Without it, a time picker sending
// `to <= from` produced a 200 carrying fifty identical copies of the same
// message — which is how a client learns to stop reading them. The planner still
// calls it, so the rules cannot be enforced in one place and skipped in the
// other.
//
// It deliberately does not check the bucket count: that depends on the interval
// the planner settles on, which a `.rollup()` inside the expression can change.
func ValidateWindow(from, to, interval int64) error {
	if to <= from {
		return badf("to (%d) must be after from (%d)", to, from)
	}
	if from < 0 || to > maxTime {
		return badf("from (%d) and to (%d) must be unix seconds within [0, %d]", from, to, maxTime)
	}
	if interval < 0 {
		return badf("interval %d must be positive", interval)
	}
	return nil
}

// plan validates the request and chooses the one grid that every node shares: the explicit
// Interval, a `.rollup(_, seconds)`, or DefaultInterval. Two that disagree are an error
// (ADR-0016).
func (e *Evaluator) plan(req Request) (grid, error) {
	if req.Expr == nil {
		return grid{}, badf("no query to evaluate")
	}
	if err := ValidateWindow(req.From, req.To, req.Interval); err != nil {
		return grid{}, err
	}

	interval := req.Interval
	source := "the interval parameter"
	var err error
	metricql.Walk(req.Expr, func(n metricql.Node) {
		q, ok := n.(*metricql.Query)
		if !ok || err != nil {
			return
		}
		for _, m := range q.Modifiers {
			if m.Kind != metricql.ModRollup || m.Seconds == 0 {
				continue
			}
			switch {
			case interval == 0:
				interval, source = m.Seconds, fmt.Sprintf("the rollup on %s", q)
			case interval != m.Seconds:
				err = badf(
					"%s asks for %ds buckets but %s asks for %ds: one query answers on one set of buckets, so these cannot be combined",
					source, interval, fmt.Sprintf("the rollup on %s", q), m.Seconds)
			}
		}
	})
	if err != nil {
		return grid{}, err
	}
	if interval == 0 {
		interval = DefaultInterval(req.From, req.To)
	}

	first := floorTo(req.From, interval)
	n := (req.To-first)/interval + 1
	if n > MaxBuckets {
		return grid{}, badf(
			"%d buckets at %ds; the limit is %d — use a coarser interval or a shorter range",
			n, interval, MaxBuckets)
	}
	return grid{first: first, interval: interval, n: int(n)}, nil
}

// rollup is how a bucket's samples reduce to one value.
type rollup string

// The rollup methods, matching the grammar's.
const (
	rollupAvg   rollup = "avg"
	rollupSum   rollup = "sum"
	rollupMin   rollup = "min"
	rollupMax   rollup = "max"
	rollupCount rollup = "count"
	rollupLast  rollup = "last"
)

// defaultRollup is how samples reduce over time when the query does not say: counts and rates
// sum, gauges average.
func defaultRollup(kind wire.Kind) rollup {
	switch kind {
	case wire.KindCount, wire.KindRate:
		return rollupSum
	default:
		return rollupAvg
	}
}

// metricKind looks up a metric's type. An unknown metric is no error: its query returns
// nothing.
func (e *Evaluator) metricKind(name string) wire.Kind {
	if e.Types == nil {
		return ""
	}
	if md, ok := e.Types.Metric(name); ok {
		return md.Type
	}
	return ""
}

func floorTo(t, width int64) int64 {
	q := t / width
	if t%width != 0 && t < 0 {
		q--
	}
	return q * width
}
