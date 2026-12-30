package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent"
	agentconfig "github.com/tuvo1106/ozymandias/internal/agent/config"
	"github.com/tuvo1106/ozymandias/internal/httpserve"
	"github.com/tuvo1106/ozymandias/internal/testutil"
)

// The trace path in one process, every layer production code: spans posted to a real agent,
// statistics computed from all of them, a sample forwarded to a real ozyd, stored, and read
// back through the APM API.
func TestEndToEnd_TracesStatsBeforeSamplingAndOneTraceAcrossServices(t *testing.T) {
	clk := testutil.NewFakeClock(time.Unix(1790000000, 0))
	srv, err := New(testConfig(t), Options{Logger: quiet, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	feedStores(t, srv)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer func() { _ = srv.Close() }()

	acfg := agentconfig.Default()
	acfg.Hostname = "box"
	acfg.Tags = []string{"env:e2e"}
	acfg.Intake.URL = ts.URL
	acfg.Statsd.Enabled = false
	acfg.Collectors.Docker.Enabled = false
	acfg.Collectors.Host.Enabled = false
	acfg.HTTP.ShutdownTimeout = time.Second
	a, err := agent.New(acfg, agent.Options{Logger: quiet, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	ln, _ := httpserve.Listen("127.0.0.1:0")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, ln) }()
	defer func() { cancel(); <-done }()
	testutil.Eventually(t, 2*time.Second, func() bool { return clk.Waiters() >= 1 }, "agent not started")

	startUs := clk.Now().UnixMicro()
	span := func(trace, spanID int, service, resource string, dur time.Duration, extra map[string]any) map[string]any {
		s := map[string]any{
			"trace_id": fmt.Sprintf("%032x", trace), "span_id": fmt.Sprintf("%016x", spanID), "service": service,
			"name": "http.request", "resource": resource, "type": "web", "start": startUs, "duration": dur.Microseconds(), "error": 0,
			"meta": map[string]string{"http.status_code": "200"}, "metrics": map[string]float64{"_top_level": 1, "_sampling_priority": 0},
		}
		for k, v := range extra {
			s[k] = v
		}
		return s
	}
	post := func(chunks ...[]map[string]any) {
		body, _ := json.Marshal(map[string]any{"tracer": map[string]string{"lang": "test"}, "traces": chunks})
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/traces", strings.NewReader(string(body))))
		if rec.Code != 200 {
			t.Fatalf("agent answered %d: %s", rec.Code, rec.Body)
		}
	}

	const total, failing = 200, 20
	for i := 1; i <= total; i++ {
		extra := map[string]any{}
		if i%10 == 0 {
			extra["metrics"] = map[string]float64{"_top_level": 1, "_sampling_priority": 1}
		}
		if i <= failing {
			extra["error"] = 1
			extra["meta"] = map[string]string{"http.status_code": "503"}
		}
		post([]map[string]any{span(i, i, "shop", "GET /items/:id", time.Duration(10+i%40)*time.Millisecond, extra)})
	}
	post([]map[string]any{span(9001, 1, "gateway", "POST /checkout", 80*time.Millisecond,
		map[string]any{"metrics": map[string]float64{"_top_level": 1, "_sampling_priority": 1}})})
	post([]map[string]any{span(9001, 2, "billing", "charge", 30*time.Millisecond,
		map[string]any{"parent_id": fmt.Sprintf("%016x", 1), "name": "arq.job", "type": "worker",
			"metrics": map[string]float64{"_top_level": 1, "_sampling_priority": 1}})})

	get := func(path string) map[string]any {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		out["_code"] = float64(rec.Code)
		return out
	}
	arr := func(m map[string]any, key string) []any {
		t.Helper()
		v, ok := m[key].([]any)
		if !ok {
			t.Fatalf("%q is not a list in %v", key, m)
		}
		return v
	}
	obj := func(v any) map[string]any {
		t.Helper()
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("not an object: %v", v)
		}
		return m
	}
	window := fmt.Sprintf("from=%d&to=%d", clk.Now().Add(-time.Minute).UnixMilli(), clk.Now().Add(5*time.Minute).UnixMilli())

	// Latencies travel apart from the counts, and one series at a time.
	latencyQuery := fmt.Sprintf("/api/v1/query/sketch?q=%s&from=%d&to=%d",
		url.QueryEscape("dist:trace.http.request.duration{service:shop,env:e2e}"),
		clk.Now().Add(-time.Minute).Unix(), clk.Now().Add(5*time.Minute).Unix())
	latencies := func() (n float64) {
		dist := get(latencyQuery)
		series, _ := dist["series"].([]any)
		for _, x := range series {
			for _, b := range arr(obj(x), "buckets") {
				n += obj(b)["count"].(float64)
			}
		}
		return n
	}
	var shop map[string]any
	deadline := time.Now().Add(10 * time.Second)
	for shop == nil && time.Now().Before(deadline) {
		clk.Advance(time.Second)
		stored := latencies()
		for _, r := range arr(get("/api/v1/services?env=e2e&"+window), "services") {
			if row := obj(r); row["service"] == "shop" && row["requests"] == float64(total) && stored == total {
				shop = row
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if shop == nil {
		t.Fatalf("the service table never reached the full request count, or its %v latencies: %v / metrics %v", latencies(), get("/api/v1/services?env=e2e&"+window), get("/api/v1/metrics?prefix=trace."))
	}

	all := get("/api/v1/services?" + window)
	if all["_code"] != 200.0 {
		t.Fatalf("services with no env: %v", all)
	}
	var everyEnv map[string]any
	for _, r := range arr(all, "services") {
		if row := obj(r); row["service"] == "shop" {
			everyEnv = row
		}
	}
	if everyEnv == nil || everyEnv["requests"] != float64(total) {
		t.Errorf("services with no env: shop = %v, want %d requests", everyEnv, total)
	}

	later := fmt.Sprintf("from=%d&to=%d", clk.Now().Add(2*time.Hour).UnixMilli(), clk.Now().Add(3*time.Hour).UnixMilli())
	// The window starts just after the traffic, inside the same sparkline bucket.
	from := time.Unix(1790000000+500, 0)
	justAfter := fmt.Sprintf("from=%d&to=%d", from.UnixMilli(), from.Add(30000*time.Second).UnixMilli())
	for _, r := range arr(get("/api/v1/services?env=e2e&"+justAfter), "services") {
		if row := obj(r); row["service"] == "shop" {
			t.Errorf("shop counts requests from before the window: %v", row)
		}
	}
	idle := get("/api/v1/services?env=e2e&" + later)
	if idle["_code"] != 200.0 {
		t.Fatalf("a later window: %v", idle)
	}
	for _, r := range arr(idle, "services") {
		if row := obj(r); row["service"] == "shop" {
			t.Errorf("shop has a row in a window with no requests: %v", row)
		}
	}

	if shop["errors"] != float64(failing) || shop["error_pct"] != 10.0 {
		t.Errorf("errors = %v (%v%%), want exactly %d: statistics must not be sampled", shop["errors"], shop["error_pct"], failing)
	}
	p50, p95, p99 := shop["p50_ms"].(float64), shop["p95_ms"].(float64), shop["p99_ms"].(float64)
	if p99 < p95 || p99 > 52 {
		t.Errorf("p99 = %v ms: want at least p95 (%v) and at most the slowest request", p99, p95)
	}
	if p50 < 25 || p50 > 34 || p95 < 44 || p95 > 52 {
		t.Errorf("p50 = %v, p95 = %v ms: want about 29 and 48 over the whole window", p50, p95)
	}

	list := arr(get("/api/v1/traces?service=shop&env=e2e&"+window), "traces")
	if len(list) == 0 || len(list) >= total/2 {
		t.Errorf("%d shop traces stored of %d sent: want a sample", len(list), total)
	}
	errList := arr(get("/api/v1/traces?service=shop&env=e2e&error=true&"+window), "traces")
	if len(errList) == 0 {
		t.Error("no error trace kept although 20 requests failed")
	}

	// Both spans: the two services flush separately.
	var tr map[string]any
	testutil.Eventually(t, 5*time.Second, func() bool {
		tr = get("/api/v1/traces/" + fmt.Sprintf("%032x", 9001))
		return tr["_code"] == float64(200) && tr["span_count"] == float64(2)
	}, "the cross-service trace never had both its spans: %v", tr)
	if tr["_code"] != float64(200) || tr["span_count"] != float64(2) || len(arr(tr, "orphans")) != 0 {
		t.Fatalf("trace = %v", tr)
	}
	if fmt.Sprint(tr["services"]) != "[billing gateway]" {
		t.Errorf("services = %v", tr["services"])
	}
	sm := get("/api/v1/service-map?env=e2e&" + window)
	edges := arr(sm, "edges")
	if len(edges) != 1 || obj(edges[0])["parent"] != "gateway" || obj(edges[0])["child"] != "billing" {
		t.Errorf("edges = %v", edges)
	}
	if code := get("/api/v1/traces/" + fmt.Sprintf("%032x", 5))["_code"]; code != float64(404) && code != float64(200) {
		t.Errorf("unexpected %v", code)
	}
	if code := get("/api/v1/traces/nothex")["_code"]; code != float64(400) {
		t.Errorf("a malformed id: %v", code)
	}

	res := arr(get("/api/v1/services/shop/resources?env=e2e&"+window), "services")
	if len(res) != 1 || obj(res[0])["resource"] != "get /items/:id" || obj(res[0])["requests"] != float64(total) {
		t.Errorf("resources = %v", res)
	}
}
