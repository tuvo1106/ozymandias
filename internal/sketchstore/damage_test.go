package sketchstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/pebbledir"
)

// A compaction that meets damage stops every kind of write, instead of leaving them to block for ever, and the next
// start serves new sketches. What the database does is internal/pebbledir's to test; this is that the store asks it.
func TestStore_DamageStopsEveryWriteUntilARestart(t *testing.T) {
	ctx, dir := context.Background(), filepath.Join(t.TempDir(), "sketches")
	opts := Options{Dir: dir, Retention: time.Hour}
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	write := func(s *Store, n int) error {
		entries := make([]Entry, 200)
		for i := range entries {
			entries[i] = Entry{Series: ref("latency", fmt.Sprintf("n:%d", i)), Points: []Point{{TimeMs: int64(n) * 1000, Sketch: sketchOf(t, float64(i+1), float64(n))}}}
		}
		_, err := s.Append(ctx, entries)
		return errors.Join(err, s.db.Flush())
	}
	if err := write(s, 1); err != nil {
		t.Fatal(err)
	}
	tables, _ := filepath.Glob(filepath.Join(dir, "*.sst"))
	b, err := os.ReadFile(tables[0])
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 0xff
	if err := os.WriteFile(tables[0], b, 0o600); err != nil {
		t.Fatal(err)
	}
	var readErr error
	for i := range 200 {
		_, err := s.Read(ctx, ref("latency", fmt.Sprintf("n:%d", i)), 0, 10_000)
		readErr = errors.Join(readErr, err)
	}
	if readErr == nil || s.db.CorruptReads() == 0 {
		t.Errorf("reads over the damage: %v, %d counted", readErr, s.db.CorruptReads())
	}
	deadline := time.Now().Add(20 * time.Second)
	for i := 2; s.Broken() == nil; i++ {
		if time.Now().After(deadline) {
			t.Fatal("no compaction met the damage")
		}
		if err := write(s, i); err != nil && !errors.Is(err, pebbledir.ErrBroken) {
			t.Fatal(err)
		}
	}
	_, sweepErr := s.Truncate(ctx, 5000)
	for name, err := range map[string]error{"Append": write(s, 99), "Sync": s.Sync(), "Truncate": sweepErr} {
		if !errors.Is(err, pebbledir.ErrBroken) {
			t.Errorf("%s = %v, want ErrBroken", name, err)
		}
	}
	// The backup of the whole ozyd would fail with it otherwise.
	if err := s.Backup(filepath.Join(t.TempDir(), "copy")); err != nil {
		t.Errorf("Backup of a store that damage stopped = %v, want a copy", err)
	}
	_ = s.Close()

	s = open(t, opts)
	if s.Broken() != nil || s.db.Quarantined() != 1 {
		t.Fatalf("after a restart: broken %v, %d set aside", s.Broken(), s.db.Quarantined())
	}
	if err := write(s, 100); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Read(ctx, ref("latency", "n:3"), 0, 200_000); err != nil || len(got) != 1 {
		t.Errorf("the new store returned %d points, err %v; want 1", len(got), err)
	}
}
