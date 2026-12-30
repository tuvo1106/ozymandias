package wal

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// FuzzReader replays arbitrary bytes as a log segment.
func FuzzReader(f *testing.F) {
	dir := f.TempDir()
	w, err := Open(Options{Dir: dir})
	if err != nil {
		f.Fatal(err)
	}
	if err := w.Log(Record{Type: 1, Data: []byte("hello")}, Record{Type: 2, Data: nil}); err != nil {
		f.Fatal(err)
	}
	if err := w.Close(); err != nil {
		f.Fatal(err)
	}
	good, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("%08d%s", 0, segmentExt)))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(good)
	f.Add(good[:len(good)/2]) // a torn tail
	f.Add([]byte{})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0x01, 0, 0, 0, 0}) // a 4 GiB record
	f.Add(make([]byte, headerSize))

	f.Fuzz(func(t *testing.T, seg []byte) {
		dir := t.TempDir()
		path := filepath.Join(dir, fmt.Sprintf("%08d%s", 0, segmentExt))
		if err := os.WriteFile(path, seg, 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := NewReader(dir)
		if err != nil {
			return
		}
		defer func() { _ = r.Close() }()
		for r.Next() {
			rec := r.Record()
			if len(rec.Data) > len(seg) {
				t.Fatalf("a %d byte segment yielded a %d byte record", len(seg), len(rec.Data))
			}
		}
		_ = r.Err()
		_ = r.End()
	})
}
