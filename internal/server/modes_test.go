package server

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"net/http"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/tuvo1106/ozymandias/internal/config"
	"github.com/tuvo1106/ozymandias/internal/intake"
	"github.com/tuvo1106/ozymandias/internal/logstore"
	"github.com/tuvo1106/ozymandias/internal/query/logql"
	"github.com/tuvo1106/ozymandias/internal/testutil"
	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// recordBase is the time the drawn data starts at; the servers' clocks run 1000 s after it.
const recordBase = int64(1790000000)

// record is one intake request: the body as a client sends it, and the same items as the queue holds them.
type record struct {
	topic   string
	body    []byte
	payload []byte
}

// drawRecords draws a workload over all four signals. Within a series time moves forward, as an agent's
// does, with an occasional late point that the store refuses. Log lines are distinct, because dropping an
// identical (time, line) is what queued mode's redelivery dedupe does by design. A span may be sent
// again with another duration, which overwrites it.
func drawRecords(rt *rapid.T) []record {
	mk := func(topic string, body, payload any) record {
		b, err := json.Marshal(body)
		if err != nil {
			rt.Fatal(err)
		}
		p, err := json.Marshal(payload)
		if err != nil {
			rt.Fatal(err)
		}
		return record{topic, b, p}
	}
	next := map[string]int64{} // per metric, how far its points have got
	step := func(name string) int64 {
		if next[name] >= 20 && rapid.IntRange(0, 5).Draw(rt, "late") == 0 {
			return recordBase + next[name] - 10
		}
		next[name] += 10
		return recordBase + next[name]
	}
	var out []record
	for i := range rapid.IntRange(1, 16).Draw(rt, "records") {
		switch topic := rapid.SampledFrom(intake.Topics[:]).Draw(rt, "topic"); topic {
		case intake.TopicSeries:
			name := rapid.SampledFrom([]string{"m.a", "m.b"}).Draw(rt, "metric")
			var pts []wire.Point
			for range rapid.IntRange(1, 3).Draw(rt, "points") {
				pts = append(pts, wire.Point{Timestamp: step(name), Value: float64(rapid.IntRange(0, 9).Draw(rt, "v"))})
			}
			v := []wire.Series{{Metric: name, Type: wire.KindCount, Interval: 10, Tags: []string{"env:t"}, Points: pts}}
			out = append(out, mk(topic, wire.SeriesPayload{Series: v}, v))
		case intake.TopicSketches:
			n := float64(rapid.IntRange(1, 9).Draw(rt, "n"))
			v := []wire.SketchSeries{{Metric: "m.d", Tags: []string{"env:t"}, Interval: 10, Points: []wire.SketchPoint{{
				Timestamp: step("m.d"),
				Sketch: wire.Sketch{Gamma: 1.02, Count: n, Sum: n, Min: 1, Max: 1,
					Bins: []wire.SketchBin{{Index: 0, Count: n}}, NegBins: []wire.SketchBin{}},
			}}}}
			out = append(out, mk(topic, wire.SketchesPayload{Sketches: v}, v))
		case intake.TopicLogs:
			var v []wire.Log
			for j := range rapid.IntRange(1, 4).Draw(rt, "logs") {
				v = append(v, wire.Log{Ts: (recordBase + int64(i)) * 1000, Status: "info", Service: "svc",
					Message: fmt.Sprintf("record %d line %d", i, j)})
			}
			out = append(out, mk(topic, wire.LogsPayload{Logs: v}, v))
		case intake.TopicTraces:
			// A client span in web and the server span it caused in api, so the edge between the
			// services is written too: a counter, the one thing here an overwrite does not cover.
			id := fmt.Sprintf("%032x", rapid.IntRange(1, 3).Draw(rt, "trace"))
			start := recordBase * 1_000_000
			web := wire.Span{TraceID: id, SpanID: fmt.Sprintf("%016x", 1), Service: "web", Name: "web.request", Resource: "GET /",
				Type: "web", Start: start, Duration: int64(rapid.IntRange(100, 200).Draw(rt, "dur")), Metrics: map[string]float64{wire.MetricTopLevel: 1}}
			api := wire.Span{TraceID: id, SpanID: fmt.Sprintf("%016x", 2), ParentID: web.SpanID, Service: "api", Name: "api.request", Resource: "GET /x",
				Type: "web", Start: start + 10, Duration: 50, Error: rapid.IntRange(0, 1).Draw(rt, "error"), Metrics: map[string]float64{wire.MetricTopLevel: 1}}
			v := rapid.SampledFrom([][]wire.Span{{web}, {api}, {web, api}, {api, web}}).Draw(rt, "spans")
			out = append(out, mk(topic, wire.SpansPayload{Env: "t", Spans: v}, v))
		}
	}
	return out
}

// dumpStores reads back everything drawRecords can have stored, one sorted list per store.
func dumpStores(rt *rapid.T, srv *Server) map[string][]string {
	ctx := context.Background()
	must := func(err error) {
		if err != nil {
			rt.Fatal(err)
		}
	}
	out := map[string][]string{}
	add := func(store, format string, args ...any) { out[store] = append(out[store], fmt.Sprintf(format, args...)) }

	for _, m := range []string{"m.a", "m.b", "m.d.count", "m.d.sum", "m.d.min", "m.d.max", "m.d.avg"} {
		set, err := srv.store.Select(ctx, tsdb.Selector{Metric: m}, 0, math.MaxInt64/2)
		must(err)
		for set.Next() {
			it := set.Iterator()
			for it.Next() {
				add("series", "%s %d %v", set.Series().Key(), it.At().T, it.At().V)
			}
			must(it.Err())
		}
		must(set.Err())
		must(set.Close())
	}
	points, err := srv.sketches.Read(ctx, tsdb.NewSeriesRef("m.d", []string{"env:t"}), 0, math.MaxInt64/2)
	must(err)
	for _, p := range points {
		add("sketches", "%d %+v", p.TimeMs, p.Sketch.ToWire())
	}
	q, err := logql.Parse("service:svc")
	must(err)
	res, err := srv.logs.Search(ctx, q, 0, math.MaxInt64/2, logstore.SearchOpts{Limit: 1000})
	must(err)
	for _, l := range res.Logs {
		add("logs", "%d %s", l.Ts, l.Message)
	}
	for id := 1; id <= 3; id++ {
		spans, err := srv.traces.Trace(ctx, fmt.Sprintf("%032x", id))
		must(err)
		for _, s := range spans {
			add("spans", "%+v", s)
		}
	}
	edges, err := srv.traces.ServiceEdges(ctx, "", recordBase*1_000_000, (recordBase+3600)*1_000_000)
	must(err)
	for _, e := range edges {
		add("edges", "%+v", e)
	}
	for _, v := range out {
		slices.Sort(v)
	}
	return out
}

func diffStores(rt *rapid.T, aName string, a map[string][]string, bName string, b map[string][]string) {
	for _, store := range []string{"series", "sketches", "logs", "spans", "edges"} {
		if !slices.Equal(a[store], b[store]) {
			rt.Errorf("%s differ:\n%s:\n%q\n%s:\n%q", store, aName, a[store], bName, b[store])
		}
	}
}

// The two pipeline modes are one behaviour with a queue in between (spec L3): the same requests, sent to
// the real endpoints, must be answered with the same status and leave the same data in every store.
func TestModes_DirectAndQueuedStoreTheSame(t *testing.T) {
	// Two servers per iteration, as in TestIdempotent_RedeliveryLeavesStoresAsApplyingOnce.
	if f := flag.Lookup("rapid.checks"); f != nil && f.Value.String() == f.DefValue {
		_ = f.Value.Set("20")
	}
	seen := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		records := drawRecords(rt)
		run := func(mode string) map[string][]string {
			cfg := testConfig(t)
			cfg.Pipeline.Mode = mode
			cfg.Pipeline.Queue.SyncInterval = -1
			srv, err := New(cfg, Options{Logger: quiet, Clock: testutil.NewFakeClock(time.Unix(recordBase+1000, 0))})
			if err != nil {
				rt.Fatal(err)
			}
			defer func() { _ = srv.Close() }()
			if srv.pipe != nil {
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{}, len(intake.Topics))
				n := srv.runConsumers(ctx, done)
				defer func() {
					cancel()
					for range n {
						<-done
					}
				}()
			}
			for _, r := range records {
				if rec := post(t, srv.Handler(), "/v1/"+r.topic, string(r.body)); rec.Code != http.StatusAccepted {
					rt.Fatalf("%s mode, %s: %d %s", mode, r.topic, rec.Code, rec.Body)
				}
			}
			if srv.pipe != nil {
				testutil.Eventually(t, 10*time.Second, func() bool {
					for _, tp := range srv.pipe.topics {
						for _, lag := range tp.Stats().Lag {
							if lag != 0 {
								return false
							}
						}
					}
					return true
				}, "the consumers never caught up")
			}
			return dumpStores(rt, srv)
		}
		direct := run(config.PipelineDirect)
		diffStores(rt, "direct", direct, "queued", run(config.PipelineQueued))
		for store, v := range direct {
			seen[store] += len(v)
		}
	})
	// Two empty stores are equal: the comparison means something only if data got there.
	for _, store := range []string{"series", "sketches", "logs", "spans", "edges"} {
		if seen[store] == 0 {
			t.Errorf("no iteration stored any %s, so nothing was compared", store)
		}
	}
}
