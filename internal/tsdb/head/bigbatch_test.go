package head

import (
	"math"
	"testing"

	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/internal/tsdb/wal"
)

// bigBatch builds n samples of one series, ascending, for the split cases.
func bigBatch(n int) ([]tsdb.SeriesRef, []Sample) {
	r := ref("m", "host:a")
	refs := make([]tsdb.SeriesRef, n)
	samples := make([]Sample, n)
	for i := range samples {
		refs[i] = r
		samples[i] = Sample{T: int64(i), V: float64(i)}
	}
	return refs, samples
}

func TestHead_ALargeBatchIsSplitAcrossWALRecords(t *testing.T) {
	dir := t.TempDir()
	w, err := wal.Open(wal.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{WAL: w, BlockRange: math.MaxInt64 / 4})

	n := maxSamplesPerRecord + 1
	refs, samples := bigBatch(n)
	stored, rejected := h.Append(refs, samples)
	if len(rejected) != 0 {
		t.Fatalf("a %d-sample batch was rejected: %+v", n, rejected[0])
	}
	if got := countTrue(stored); got != n {
		t.Errorf("stored %d of %d samples", got, n)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	sampleRecs, biggest := 0, 0
	r, err := wal.NewReader(dir)
	if err != nil {
		t.Fatal(err)
	}
	for r.Next() {
		rec := r.Record()
		if len(rec.Data) > biggest {
			biggest = len(rec.Data)
		}
		if rec.Type == RecordSamples {
			sampleRecs++
		}
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if sampleRecs < 2 {
		t.Errorf("a batch of %d samples (%d over the split point) produced %d sample record(s); "+
			"it must be split", n, n-maxSamplesPerRecord, sampleRecs)
	}
	if biggest > wal.MaxRecordSize {
		t.Errorf("wrote a %d-byte record, over the %d limit", biggest, wal.MaxRecordSize)
	}
}

func TestHead_ASplitBatchReplaysAsOneBatch(t *testing.T) {
	dir := t.TempDir()
	w, err := wal.Open(wal.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{WAL: w, BlockRange: math.MaxInt64 / 4, SyncOnAppend: true})

	n := maxSamplesPerRecord + 5
	refs, samples := bigBatch(n)
	if _, rejected := h.Append(refs, samples); len(rejected) != 0 {
		t.Fatalf("rejected: %+v", rejected[0])
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	restored := New(Options{BlockRange: math.MaxInt64 / 4})
	st, err := Replay(restored, dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Samples != int64(n) {
		t.Fatalf("replay applied %d samples, want %d (%d skipped)", st.Samples, n, st.OOORejected)
	}
	got := mustSelect(t, restored, tsdb.Selector{Metric: "m"}, 0, math.MaxInt64)
	if len(got) != 1 {
		t.Fatalf("replay produced %d series, want 1", len(got))
	}
	last := got[0].Samples[len(got[0].Samples)-1]
	if last.T != int64(n-1) || last.V != float64(n-1) {
		t.Errorf("the last sample replayed as %+v, want T=%d V=%d", last, n-1, n-1)
	}
}
