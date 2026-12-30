package api

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/tuvo1106/ozymandias/internal/meta"
	"github.com/tuvo1106/ozymandias/internal/testutil"
	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/internal/tsdb/naive"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// countsAPI serves the APM API over the given counts, all of them inside the last hour.
func countsAPI(t *testing.T, counts map[string]float64) *http.ServeMux {
	t.Helper()
	dir := t.TempDir()
	store, err := naive.Open(filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	md, err := meta.Open(filepath.Join(dir, "meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = md.Close() })
	for name, v := range counts {
		if err := md.Observe(context.Background(), name, wire.KindCount, 10, now); err != nil {
			t.Fatal(err)
		}
		s := tsdb.SeriesSamples{
			Series:  tsdb.NewSeriesRef(name, []string{"service:shop", "env:e2e"}),
			Samples: []tsdb.Sample{{T: now.Unix()/10*10_000 - 600_000, V: v}},
		}
		if _, err := store.Append(context.Background(), []tsdb.SeriesSamples{s}); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	(&APM{Store: store, Types: md, Clock: testutil.NewFakeClock(now)}).Register(mux)
	return mux
}

func TestServices_ErrorsAreCountedButMakeNoRow(t *testing.T) {
	_, body := call(countsAPI(t, map[string]float64{
		"trace.http.request.hits": 40, "trace.http.request.errors": 10,
		"trace.arq.job.hits": 0, "trace.arq.job.errors": 3,
	}), "/api/v1/services")
	rows, _ := body["services"].([]any)
	if len(rows) != 1 {
		t.Fatalf("services: %v, want only the one with requests", body)
	}
	if r := rows[0].(map[string]any); r["errors"] != 10.0 || r["error_pct"] != 25.0 {
		t.Errorf("errors = %v (%v%%), want 10 (25%%)", r["errors"], r["error_pct"])
	}
}

func TestServices_SaysWhenItLeftNamesOut(t *testing.T) {
	counts := map[string]float64{}
	for i := range maxEntryNames {
		counts[fmt.Sprintf("trace.job%02d.hits", i)] = 1
	}
	if _, body := call(countsAPI(t, counts), "/api/v1/services"); body["truncated"] != false {
		t.Errorf("truncated = %v at the limit", body["truncated"])
	}
	counts["trace.one.more.hits"] = 1
	_, body := call(countsAPI(t, counts), "/api/v1/services")
	if rows, _ := body["services"].([]any); body["truncated"] != true || len(rows) != maxEntryNames {
		t.Errorf("%d rows, truncated = %v; want %d and true", len(rows), body["truncated"], maxEntryNames)
	}
}
