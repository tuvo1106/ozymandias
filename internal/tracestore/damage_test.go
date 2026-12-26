package tracestore

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/pebbledir"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// A compaction that meets damage stops every kind of write, instead of leaving them to block for ever, and the next
// start serves new traces. What the database does is internal/pebbledir's to test; this is that the store asks it.
func TestStore_DamageStopsEveryWriteUntilARestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "traces")
	s, clk := open(t, func(o *Options) { o.Dir = dir })
	write := func(trace int) error {
		spans := make([]wire.Span, 200)
		for i := range spans {
			spans[i] = sp(trace, trace*1000+i, "web", time.Duration(trace)*time.Second, time.Second)
		}
		return errors.Join(s.Append(ctx, spans), s.db.Flush())
	}
	if err := write(1); err != nil {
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
	deadline := time.Now().Add(20 * time.Second)
	for i := 2; s.Broken() == nil; i++ {
		if time.Now().After(deadline) {
			t.Fatal("no compaction met the damage")
		}
		if err := write(i); err != nil && !errors.Is(err, pebbledir.ErrBroken) {
			t.Fatal(err)
		}
	}
	s.noSync = false                             // or Sync has nothing to do
	clk.Advance(DefaultRetention + 48*time.Hour) // every trace is due: a sweep that did not ask first would touch them
	_, sweepErr := s.Sweep(ctx)
	for name, err := range map[string]error{"Append": s.Append(ctx, []wire.Span{sp(9, 9, "web", 0, time.Second)}), "Sync": s.Sync(), "Sweep": sweepErr} {
		if !errors.Is(err, pebbledir.ErrBroken) {
			t.Errorf("%s = %v, want ErrBroken", name, err)
		}
	}
	// The backup of the whole ozyd would fail with it otherwise.
	if err := s.Backup(filepath.Join(t.TempDir(), "copy")); err != nil {
		t.Errorf("Backup of a store that damage stopped = %v, want a copy", err)
	}
	_ = s.Close()

	s, _ = open(t, func(o *Options) { o.Dir = dir })
	if s.Broken() != nil || s.db.Quarantined() != 1 {
		t.Fatalf("after a restart: broken %v, %d set aside", s.Broken(), s.db.Quarantined())
	}
	if err := s.Append(ctx, []wire.Span{sp(9, 9, "web", 0, time.Second)}); err != nil {
		t.Fatal(err)
	}
	if got := must(s.Trace(ctx, tid(9))); len(got) != 1 {
		t.Errorf("the new store returned %d spans, want 1", len(got))
	}
}

// Every read that can meet damage says so, and is counted.
func TestStore_ReadsThatMeetDamageFailAndAreCounted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "traces")
	s, _ := open(t, func(o *Options) { o.Dir = dir })
	if err := s.Append(ctx, []wire.Span{sp(1, 1, "web", 0, time.Second), sp(1, 2, "db", 0, time.Second, child(1))}); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Flush(); err != nil {
		t.Fatal(err)
	}
	tables, _ := filepath.Glob(filepath.Join(dir, "*.sst"))
	b, err := os.ReadFile(tables[0])
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		b[i] ^= 0xff // the one data block; the index at the end stays whole
	}
	if err := os.WriteFile(tables[0], b, 0o600); err != nil {
		t.Fatal(err)
	}
	from, to := t0.Add(-time.Hour).UnixMicro(), t0.Add(time.Hour).UnixMicro()
	for name, read := range map[string]func() error{
		"Trace":        func() error { _, err := s.Trace(ctx, tid(1)); return err },
		"ServiceEdges": func() error { _, err := s.ServiceEdges(ctx, "", from, to); return err },
	} {
		before := s.db.CorruptReads()
		if err := read(); err == nil || s.db.CorruptReads() == before {
			t.Errorf("%s = %v, with %d more counted; want an error that is counted", name, err, s.db.CorruptReads()-before)
		}
	}
}
