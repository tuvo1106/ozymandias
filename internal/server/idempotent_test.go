package server

import (
	"context"
	"flag"
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/tuvo1106/ozymandias/internal/config"
	"github.com/tuvo1106/ozymandias/internal/testutil"
)

// The key property of M7 (spec L2): applying any record sequence with
// arbitrary redelivery leaves each store exactly as applying it once.
//
// Redelivery is modelled as the queue does it. A consumer that crashes before
// committing resumes at its committed offset, so it replays a *suffix of what
// it had applied, in order* — never a record out of the blue and never a
// record before the committed one. After a replay it carries on from where it
// was; so the model applies records in order and, at random points, re-applies
// the last k.
func TestIdempotent_RedeliveryLeavesStoresAsApplyingOnce(t *testing.T) {
	// Each iteration opens two whole servers, so the default 100 would be most
	// of this package's run time; 20 find the log mutant on the first seeds.
	// An explicit -rapid.checks still wins.
	if f := flag.Lookup("rapid.checks"); f != nil && f.Value.String() == f.DefValue {
		_ = f.Value.Set("20")
	}
	rapid.Check(t, func(rt *rapid.T) {
		records := drawRecords(rt)
		run := func(redeliver bool) map[string][]string {
			cfg := testConfig(t)
			cfg.Storage.MetricStore = "tsdb"
			cfg.Pipeline.Mode = config.PipelineQueued // enables the log store's redelivery dedupe
			cfg.Pipeline.Queue.SyncInterval = -1
			srv, err := New(cfg, Options{Logger: quiet, Clock: testutil.NewFakeClock(time.Unix(recordBase+1000, 0))})
			if err != nil {
				rt.Fatal(err)
			}
			defer func() { _ = srv.Close() }()
			ctx := context.Background()
			applied := 0
			for i, r := range records {
				if err := srv.intake.Apply(ctx, r.topic, r.payload); err != nil {
					rt.Fatal(err)
				}
				applied++
				if redeliver && rapid.Bool().Draw(rt, fmt.Sprintf("replay%d", i)) {
					k := rapid.IntRange(1, min(applied, 5)).Draw(rt, fmt.Sprintf("k%d", i))
					for _, r := range records[i+1-k : i+1] {
						if err := srv.intake.Apply(ctx, r.topic, r.payload); err != nil {
							rt.Fatal(err)
						}
					}
				}
			}
			return dumpStores(rt, srv)
		}

		diffStores(rt, "applied once", run(false), "after redelivery", run(true))
	})
}
