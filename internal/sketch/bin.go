package sketch

import (
	"fmt"
	"math"
)

// Bin is one bucket of a sketch: the index and how many observations landed in it. It is the unit
// the wire format and the on-disk encoding both carry, so it is exported and deliberately dull.
type Bin struct {
	Index int
	Count float64
}

// PositiveBins returns the non-empty positive buckets, ascending by index.
func (s *Sketch) PositiveBins() []Bin { return s.pos.bins() }

// NegativeBins returns the non-empty negative buckets, ascending by index. The index is of the
// absolute value, so ascending index is *descending* value — the encoding keeps them in index order
// and the decoder does the same, so the two never have to agree on which direction is natural.
func (s *Sketch) NegativeBins() []Bin { return s.neg.bins() }

// AddBin restores a bucket, for a decoder. It leaves count, sum, min and max to
// [Sketch.SetAggregates], which has them exactly. An empty bucket is skipped.
//
// A bad value is an error, since the bytes come from another process: a NaN count would make every
// quantile the maximum, and an index outside ±2^31 would panic later.
func (s *Sketch) AddBin(b Bin, negative bool) error {
	if !finite(b.Count) {
		return fmt.Errorf("%w: count %v", ErrBadBin, b.Count)
	}
	if b.Count <= 0 {
		return nil
	}
	if b.Index < math.MinInt32 || b.Index > math.MaxInt32 {
		return fmt.Errorf("%w: index %d is outside the range Add can produce", ErrBadBin, b.Index)
	}
	if negative {
		s.neg.add(b.Index, b.Count)
		return nil
	}
	s.pos.add(b.Index, b.Count)
	return nil
}

// SetAggregates restores the exact aggregates that a decoder read. They are validated, because
// Quantile trusts them: a NaN count or a min above max would quietly ruin every answer. An empty
// sketch's ±Inf sentinels are allowed.
func (s *Sketch) SetAggregates(count, sum, min, max, zeros float64) error {
	if !finite(count) || count < 0 {
		return fmt.Errorf("%w: count %v", ErrBadBin, count)
	}
	if !finite(zeros) || zeros < 0 {
		return fmt.Errorf("%w: zero count %v", ErrBadBin, zeros)
	}
	if !finite(sum) {
		return fmt.Errorf("%w: sum %v", ErrBadBin, sum)
	}
	if count > 0 {
		if !finite(min) || !finite(max) {
			return fmt.Errorf("%w: min %v and max %v must be finite for a non-empty sketch", ErrBadBin, min, max)
		}
		if min > max {
			return fmt.Errorf("%w: min %v is above max %v", ErrBadBin, min, max)
		}
	}
	s.count, s.sum, s.min, s.max, s.zeros = count, sum, min, max, zeros
	return nil
}
