package agent

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/testutil"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// An OpenTelemetry sender with no ozymandias code: a trace and its log arrive at
// ozyd, tied together, and the request is counted.
func TestRun_OTLPToIntake(t *testing.T) {
	var mu sync.Mutex
	var spans []wire.Span
	var logs []wire.Log
	ozyd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Spans []wire.Span
			Logs  []wire.Log
		}
		if zr, err := gzip.NewReader(r.Body); err == nil {
			_ = json.NewDecoder(zr).Decode(&p)
		}
		mu.Lock()
		defer mu.Unlock()
		spans, logs = append(spans, p.Spans...), append(logs, p.Logs...)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer ozyd.Close()

	cfg := testConfig()
	cfg.Intake.URL = ozyd.URL
	cfg.OTLP.Enabled, cfg.OTLP.Addr = true, "127.0.0.1:0"
	a, err := newAgent(t, cfg, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, ln) }()

	const tid, sid = "0123456789abcdef0123456789abcdef", "0123456789abcdef"
	at := time.Now().Add(-time.Second).UnixNano()
	resource := `"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"shop"}}]}`
	for path, body := range map[string]string{
		"/v1/traces": fmt.Sprintf(`{"resourceSpans":[{%s,"scopeSpans":[{"spans":[{"traceId":"%s","spanId":"%s","name":"GET /","kind":2,"startTimeUnixNano":"%d","endTimeUnixNano":"%d","attributes":[{"key":"http.method","value":{"stringValue":"GET"}}]}]}]}]}`, resource, tid, sid, at, at+1e6),
		"/v1/logs":   fmt.Sprintf(`{"resourceLogs":[{%s,"scopeLogs":[{"logRecords":[{"timeUnixNano":"%d","body":{"stringValue":"hello"},"traceId":"%s","spanId":"%s"}]}]}]}`, resource, at, tid, sid),
	} {
		resp, err := http.Post("http://"+a.OTLPAddr().String()+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
	testutil.Eventually(t, 10*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return len(spans) == 1 && len(logs) == 1 }, "the span and the log")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if spans[0].Service != "shop" || spans[0].Name != "http.request" || logs[0].TraceID != spans[0].TraceID || logs[0].Host != a.Hostname() {
		t.Errorf("%+v\n%+v", spans[0], logs[0])
	}
	if n := a.reg.Counter("ozy.agent.traces.stats_spans").Value(); n != 1 {
		t.Errorf("%d requests counted, want 1", n)
	}
	if _, err := net.DialTimeout("tcp", a.OTLPAddr().String(), time.Second); err == nil {
		t.Error("the port is still open after Run returned")
	}
}

func TestNew_OTLP(t *testing.T) {
	cfg := testConfig()
	a, err := newAgent(t, cfg, Options{})
	if err != nil || a.OTLPAddr() != nil {
		t.Fatalf("off by default: %v %v", a.OTLPAddr(), err)
	}
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	cfg.Statsd.Enabled, cfg.Statsd.Addr = true, "127.0.0.1:0"
	cfg.OTLP.Enabled, cfg.OTLP.Addr = true, busy.Addr().String()
	if _, err := newAgent(t, cfg, Options{}); err == nil || !strings.Contains(err.Error(), "otlp") {
		t.Errorf("a taken port: %v", err)
	}
}
