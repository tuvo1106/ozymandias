package chunkenc

import (
	"math"
	"math/bits"
	"testing"
)

// TestChunk_ValueWindowLeadingZeroClamp exercises the boundary of the leading-zero clamp in
// writeValue.
func TestChunk_ValueWindowLeadingZeroClamp(t *testing.T) {
	const base = 0x3FF0000000000000 // 1.0

	for _, tc := range []struct {
		name    string
		xor     uint64
		leading int
	}{
		{"just below the clamp", 1 << 32, 31},
		{"exactly at the clamp", 1 << 31, 32},
		{"one past the clamp", 1 << 30, 33},
		{"far past the clamp", 1, 63},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := bits.LeadingZeros64(tc.xor); got != tc.leading {
				t.Fatalf("the case is mis-specified: xor %#x has %d leading zeros, not %d",
					tc.xor, got, tc.leading)
			}
			first := math.Float64frombits(base)
			second := math.Float64frombits(base ^ tc.xor)

			c := NewChunk()
			a, err := c.Appender()
			if err != nil {
				t.Fatal(err)
			}
			if err := a.Append(0, first); err != nil {
				t.Fatal(err)
			}
			if err := a.Append(1000, second); err != nil {
				t.Fatal(err)
			}

			var got []float64
			it := c.Iterator()
			for it.Next() {
				_, v := it.At()
				got = append(got, v)
			}
			if err := it.Err(); err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 {
				t.Fatalf("decoded %d samples, want 2", len(got))
			}
			if math.Float64bits(got[0]) != base || math.Float64bits(got[1]) != base^tc.xor {
				t.Errorf("round-tripped %#x, %#x; want %#x, %#x",
					math.Float64bits(got[0]), math.Float64bits(got[1]), base, base^tc.xor)
			}
		})
	}
}
