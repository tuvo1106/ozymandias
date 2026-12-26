package spool

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/tuvo1106/ozymandias/internal/tsdb/wal"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite the committed golden files")

// goldenPayloads cover an ordinary body, an empty one, and every byte value. The spool does not look
// inside a body, so these are not gzip.
func goldenPayloads() []Item {
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	return []Item{{Series: 1, Body: []byte("first")}, {Series: 0, Body: nil}, {Series: 70_000, Body: all}}
}

// TestSpool_Golden is the promise that a buffer written by any past agent is still delivered by this
// one, from the same place. An upgrade during an outage is exactly when the buffer is full, and a
// changed format would read as damage and be skipped (docs/formats/agent-buffer.md). Regenerate with
// -update-golden, and treat needing to as news.
func TestSpool_Golden(t *testing.T) {
	dir := filepath.Join("testdata", "golden")
	files := []string{wal.SegmentName(0), headFile}

	// This build writes the committed bytes exactly.
	out := dir
	if !*updateGolden {
		out = t.TempDir()
	}
	writeGolden(t, out)
	work := t.TempDir() // opening a spool may write, so it is read from a copy
	for _, name := range files {
		want, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("golden file missing (run with -update-golden): %v", err)
		}
		got, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: this build writes different bytes than the committed golden file", name)
		}
		if err := os.WriteFile(filepath.Join(work, name), want, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// And reads them back: the first payload was delivered, the others are waiting.
	s, err := Open(Options{Dir: work})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if st := s.Stats(); st.Payloads != 2 || st.Series != 70_000 {
		t.Fatalf("stats = %+v, want 2 payloads of 70000 series", st)
	}
	for i, want := range goldenPayloads()[1:] {
		it, ok, skipped, err := s.Peek()
		if err != nil || !ok || skipped != 0 {
			t.Fatalf("payload %d: ok %v, skipped %d, err %v", i+1, ok, skipped, err)
		}
		if it.Series != want.Series || !bytes.Equal(it.Body, want.Body) {
			t.Errorf("payload %d = (%d, %x), want (%d, %x)", i+1, it.Series, it.Body, want.Series, want.Body)
		}
		s.Ack(it)
	}
	if _, ok, _, _ := s.Peek(); ok {
		t.Error("the golden spool holds more than was written")
	}
}

func writeGolden(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	s, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range goldenPayloads() {
		if _, err := s.Put(p.Series, p.Body); err != nil {
			t.Fatal(err)
		}
	}
	it, ok, _, err := s.Peek()
	if err != nil || !ok {
		t.Fatalf("Peek: %v %v", ok, err)
	}
	s.Ack(it)
	if err := s.Close(); err != nil { // writes the cursor
		t.Fatal(err)
	}
}
