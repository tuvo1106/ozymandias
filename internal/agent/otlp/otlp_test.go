package otlp

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/protowire"
	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
	"github.com/tuvo1106/ozymandias/internal/testutil"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

type sinks struct {
	mu       sync.Mutex
	spans    []wire.Span
	rejected int
	parts    [][]wire.Log
	err      error
	refuse   int
	hold     chan struct{} // Deliver waits for it when not nil
	entered  chan struct{}
}

func (s *sinks) AcceptUnsampled(chunks [][]wire.Span, rejected int, _ time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range chunks {
		s.spans = append(s.spans, c...)
	}
	s.rejected += rejected
	return len(s.spans)
}

func (s *sinks) Deliver(_ context.Context, logs []wire.Log) (int, error) {
	if s.hold != nil {
		s.entered <- struct{}{}
		<-s.hold
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, s.err
	}
	s.parts = append(s.parts, logs)
	return s.refuse, nil
}

func newHandler(t *testing.T, s *sinks, o Options) (*Handler, *selfmetrics.Registry) {
	t.Helper()
	o.Spans, o.Logs, o.Registry = s, s, selfmetrics.NewRegistry()
	if o.Clock == nil {
		o.Clock = testutil.NewFakeClock(now)
	}
	h, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return h, o.Registry
}

func post(h http.Handler, path, contentType string, body []byte, encoding string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, bytes.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	if encoding != "" {
		r.Header.Set("Content-Encoding", encoding)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func gz(b []byte) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

func golden(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/golden/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// captured is a time just after the captures were made, whose spans would
// otherwise be too old.
var captured = testutil.NewFakeClock(time.Unix(1_798_326_100, 0))

func TestHandler_TakesRealExports(t *testing.T) {
	for _, c := range []struct {
		file, path, kind, encoding, body string
		spans, logs                      int
	}{
		{"ruby-traces.pb", "/v1/traces", typeProto, "gzip", "", 4, 0},
		{"python-traces.pb", "/v1/traces", typeProto, "", "", 5, 0},
		{"node-traces.json", "/v1/traces", typeJSON + "; charset=utf-8", "", "{}", 4, 0},
		{"python-logs.pb", "/v1/logs", typeProto, "identity", "", 0, 2},
		{"node-logs.json", "/v1/logs", typeJSON, "gzip", "{}", 0, 1},
	} {
		s := &sinks{}
		h, _ := newHandler(t, s, Options{Clock: captured})
		body := golden(t, c.file)
		if c.encoding == "gzip" {
			body = gz(body)
		}
		w := post(h, c.path, c.kind, body, c.encoding)
		logs := 0
		for _, p := range s.parts {
			logs += len(p)
		}
		if w.Code != 200 || w.Body.String() != c.body || len(s.spans) != c.spans || logs != c.logs {
			t.Errorf("%s: %d %q, %d spans, %d logs", c.file, w.Code, w.Body, len(s.spans), logs)
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(c.kind, ct) || ct == "" {
			t.Errorf("%s: answered in %q", c.file, ct)
		}
	}
}

func TestHandler_SaysWhatItRefused(t *testing.T) {
	s := &sinks{}
	h, reg := newHandler(t, s, Options{})
	w := post(h, "/v1/traces", typeJSON, []byte(`{"resourceSpans":[{"scopeSpans":[{"spans":[{"name":"no ids"},{"kind":"x"}]}]}]}`), "")
	var got struct {
		PartialSuccess struct{ RejectedSpans, ErrorMessage string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || got.PartialSuccess.RejectedSpans != "2" || got.PartialSuccess.ErrorMessage == "" || s.rejected != 2 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	w = post(h, "/v1/logs", typeProto, encoder{t, schema(t)}.logs([]batch[logRecord]{{records: []logRecord{{traceID: "ab"}}}}), "")
	n := uint64(0)
	for f := range protowire.Fields(w.Body.Bytes()) {
		for f := range protowire.Fields(f.Bytes) {
			if f.Key == 1<<3|protowire.Varint {
				n = f.Uint
			}
		}
	}
	if w.Code != 200 || n != 1 || reg.Counter("ozy.agent.otlp.logs_rejected").Value() != 1 {
		t.Errorf("%d % x", w.Code, w.Body)
	}
}

func TestHandler_Errors(t *testing.T) {
	s := &sinks{}
	h, reg := newHandler(t, s, Options{MaxBody: 1000})
	big := bytes.Repeat([]byte(" "), 1001)
	for _, c := range []struct {
		name, kind, encoding string
		body                 []byte
		status               int
	}{
		{"no content type", "", "", nil, 415},
		{"wrong content type", "text/plain", "", nil, 415},
		{"unknown encoding", typeProto, "zstd", nil, 415},
		{"malformed protobuf", typeProto, "", []byte("\x0a\x05"), 400},
		{"malformed JSON", typeJSON, "", []byte("{"), 400},
		{"not gzip", typeProto, "gzip", []byte("abc"), 400},
		{"cut gzip", typeProto, "gzip", gz([]byte("abc"))[:12], 400},
		{"large", typeProto, "", big, 413},
		{"large once inflated", typeJSON, "gzip", gz(big), 413},
	} {
		for _, path := range []string{"/v1/traces", "/v1/logs"} {
			if w := post(h, path, c.kind, c.body, c.encoding); w.Code != c.status || w.Body.Len() == 0 || w.Header().Get("Retry-After") != "" {
				t.Errorf("%s %s: %d %q", path, c.name, w.Code, w.Body)
			}
		}
	}
	if got := reg.Counter("ozy.agent.otlp.requests_invalid").Value(); got != 18 {
		t.Errorf("requests_invalid = %d, want 18", got)
	}
	if len(s.spans) != 0 || len(s.parts) != 0 {
		t.Error("something was taken")
	}
	if w := post(h, "/v1/profiles", typeJSON, nil, ""); w.Code != 404 {
		t.Errorf("profiles: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "/v1/traces", nil)
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, r); w.Code != 405 {
		t.Errorf("GET: %d", w.Code)
	}
}

// 503 and not 200: the sender's queue is the only copy.
func TestHandler_LogsOzydDidNotTakeAreTheSendersToRetry(t *testing.T) {
	s := &sinks{err: errors.New("down")}
	h, reg := newHandler(t, s, Options{Clock: captured})
	w := post(h, "/v1/logs", typeProto, golden(t, "python-logs.pb"), "")
	if w.Code != 503 || w.Header().Get("Retry-After") == "" || reg.Counter("ozy.agent.otlp.logs_received").Value() != 0 || reg.Counter("ozy.agent.otlp.requests_invalid").Value() != 0 {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	// The body is a google.rpc.Status: code UNAVAILABLE (14) and a message.
	if b := w.Body.Bytes(); len(b) < 4 || b[0] != 0x08 || b[1] != 14 || b[2] != 0x12 {
		t.Errorf("% x", b)
	}
	w = post(h, "/v1/logs", typeJSON, golden(t, "node-logs.json"), "")
	if w.Code != 503 || !strings.Contains(w.Body.String(), `"code":14`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestHandler_LogsOzydRefusedAreReported(t *testing.T) {
	h, reg := newHandler(t, &sinks{refuse: 1}, Options{Clock: captured})
	w := post(h, "/v1/logs", typeJSON, golden(t, "node-logs.json"), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"rejectedLogRecords":"1"`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if in, out := reg.Counter("ozy.agent.otlp.logs_received").Value(), reg.Counter("ozy.agent.otlp.logs_rejected").Value(); in != 0 || out != 1 {
		t.Errorf("received %d, rejected %d", in, out)
	}
}

func TestHandler_AStuckOzydDoesNotHoldUpTraces(t *testing.T) {
	s := &sinks{hold: make(chan struct{}), entered: make(chan struct{})}
	h, reg := newHandler(t, s, Options{Clock: captured, MaxConcurrent: 1})
	done := make(chan int)
	go func() { done <- post(h, "/v1/logs", typeProto, golden(t, "python-logs.pb"), "").Code }()
	<-s.entered
	if w := post(h, "/v1/logs", typeProto, golden(t, "python-logs.pb"), ""); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Errorf("a second log request: %d", w.Code)
	}
	if w := post(h, "/v1/traces", typeProto, golden(t, "ruby-traces.pb"), ""); w.Code != 200 {
		t.Errorf("traces: %d", w.Code)
	}
	close(s.hold)
	if code := <-done; code != 200 || reg.Counter("ozy.agent.otlp.requests_busy").Value() != 1 {
		t.Errorf("the first request: %d", code)
	}
}

func TestNextPart(t *testing.T) {
	small, large := wire.Log{Message: "m"}, wire.Log{Message: strings.Repeat("x", maxPartBytes/4), Attrs: map[string]any{"a": strings.Repeat("y", maxPartBytes/4)}}
	sizes := func(logs []wire.Log) (out []int) {
		for len(logs) > 0 {
			var p []wire.Log
			p, logs = nextPart(logs)
			out = append(out, len(p))
		}
		return out
	}
	many := make([]wire.Log, 2*wire.MaxLogsPerRequest+1)
	for i := range many {
		many[i] = small
	}
	if got := sizes(many); len(got) != 3 || got[0] != wire.MaxLogsPerRequest || got[1] != wire.MaxLogsPerRequest || got[2] != 1 {
		t.Errorf("by count: %v", got)
	}
	if got := sizes([]wire.Log{large, large, large}); len(got) != 3 {
		t.Errorf("by size: %v", got)
	}
}

func BenchmarkTraces(b *testing.B) {
	body, err := os.ReadFile("testdata/golden/python-traces.pb")
	if err != nil {
		b.Fatal(err)
	}
	// Repeated top-level messages concatenate into one valid request.
	body = bytes.Repeat(body, 100)
	h, err := New(Options{Spans: &discard{}, Clock: captured})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		r := httptest.NewRequest("POST", "/v1/traces", io.NopCloser(bytes.NewReader(body)))
		r.Header.Set("Content-Type", typeProto)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	b.ReportMetric(float64(b.N)*500/b.Elapsed().Seconds(), "spans/s")
}

type discard struct{}

func (*discard) AcceptUnsampled([][]wire.Span, int, time.Time) int { return 0 }
