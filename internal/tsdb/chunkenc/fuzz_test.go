package chunkenc

import (
	"math"
	"testing"
)

// FuzzChunk decodes arbitrary bytes as a chunk.
func FuzzChunk(f *testing.F) {
	c := NewChunk()
	a, err := c.Appender()
	if err != nil {
		f.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		if err := a.Append(int64(i)*10_000, float64(i)*1.5); err != nil {
			f.Fatal(err)
		}
	}
	f.Add(c.Bytes())
	f.Add([]byte{})
	f.Add([]byte{0, 0})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff})
	f.Add([]byte{0, 1, 0x80})       // claims a sample, no room for it
	f.Add([]byte{0x7f, 0xff, 0x01}) // claims 32767 samples

	f.Fuzz(func(t *testing.T, b []byte) {
		c, err := FromBytes(b)
		if err != nil {
			return
		}
		n := c.NumSamples()
		it := c.Iterator()
		read := 0
		for it.Next() {
			ts, v := it.At()
			_, _ = ts, math.Float64bits(v)
			read++
			if read > n {
				t.Fatalf("iterator produced %d samples, header claims %d", read, n)
			}
		}
		_ = it.Err()
		if a, err := c.Appender(); err == nil {
			_ = a.Append(math.MaxInt64, math.NaN())
		}
	})
}
