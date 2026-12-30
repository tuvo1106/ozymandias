package chunkenc

import (
	"bytes"
	"flag"
	"math"
	"os"
	"path/filepath"
	"testing"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite the committed golden files")

// goldenSamples is the fixture behind testdata/golden/chunk.bin.
var goldenSamples = []struct {
	t int64
	v float64
}{
	{1600000000000, 1},
	{1600000010000, 1},
	{1600000020000, 1},
	{1600000030001, 1.5},
	{1600000040001, -1.5},
	{1600000900000, 0},
	{1600000910000, math.Copysign(0, -1)},
	{1600000920000, math.SmallestNonzeroFloat64},
	{1600000930000, math.Float64frombits(0x7FF8000000000001)},
	{1600000940000, math.MaxFloat64},
}

// TestChunk_Golden is the promise that a chunk written by any past version still decodes, and
// that the encoder still writes the same bytes. If you regenerate with -update-golden, say in
// the commit message why the format changed.
func TestChunk_Golden(t *testing.T) {
	path := filepath.Join("testdata", "golden", "chunk.bin")

	fresh := NewChunk()
	a, err := fresh.Appender()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range goldenSamples {
		if err := a.Append(s.t, s.v); err != nil {
			t.Fatalf("encoding (%d, %g): %v", s.t, s.v, err)
		}
	}
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, fresh.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%d bytes)", path, len(fresh.Bytes()))
	}

	committed, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v — regenerate with: go test ./internal/tsdb/chunkenc -run Golden -update-golden", err)
	}
	c, err := FromBytes(committed)
	if err != nil {
		t.Fatalf("the committed chunk no longer opens: %v", err)
	}
	if got := c.NumSamples(); got != len(goldenSamples) {
		t.Fatalf("the committed chunk holds %d samples, want %d", got, len(goldenSamples))
	}
	it, i := c.Iterator(), 0
	for it.Next() {
		gotT, gotV := it.At()
		want := goldenSamples[i]
		// As bits: NaN != NaN, and -0 == 0.
		if gotT != want.t || math.Float64bits(gotV) != math.Float64bits(want.v) {
			t.Errorf("sample %d decoded as (%d, %x), want (%d, %x)",
				i, gotT, math.Float64bits(gotV), want.t, math.Float64bits(want.v))
		}
		i++
	}
	if err := it.Err(); err != nil {
		t.Fatalf("decoding the committed chunk: %v", err)
	}
	if i != len(goldenSamples) {
		t.Errorf("decoded %d samples, want %d", i, len(goldenSamples))
	}
	if !bytes.Equal(fresh.Bytes(), committed) {
		t.Errorf("the encoder no longer produces the committed bytes (%d now, %d committed).\n"+
			"If that is intended, regenerate with -update-golden and explain the format change.",
			len(fresh.Bytes()), len(committed))
	}
}
