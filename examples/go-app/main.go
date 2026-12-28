// Command go-app reports a metric, a log line and a two-span trace to a running agent
// with no SDK at all: only the wire protocol (docs/wire-protocol.md). It exists to show
// that the SDKs are conveniences, not a requirement; anything that can send a UDP
// datagram, write a line and make an HTTP POST can be observed.
//
//	go run ./examples/go-app            # agent on localhost
//	OZY_AGENT_HOST=agent go run ./examples/go-app
//
// Ports other than 8125 and 8126: OZY_STATSD_PORT and OZY_TRACE_PORT.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"
)

type span map[string]any

func id(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	b[0] |= 1 // never all zero
	return hex.EncodeToString(b)
}

func env(name, otherwise string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return otherwise
}

// sendMetrics is a whole statsd client. A datagram nobody reads is not an error: metrics
// must never be able to fail the work they describe.
func sendMetrics(addr string, took time.Duration) {
	conn, err := net.Dial("udp", addr)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	const tags = "service:go-example,env:dev"
	_, _ = fmt.Fprintf(conn, "example.greetings:1|c|#%s\nexample.greeting.duration:%d|d|#%s", tags, took.Milliseconds(), tags)
}

func main() {
	host := env("OZY_AGENT_HOST", "localhost")
	trace, root, db := id(16), id(8), id(8)
	// The root span is "the request"; a database child is inside it. Times are unix
	// microseconds, and the duration is measured, not computed from two wall times.
	start := time.Now()
	time.Sleep(12 * time.Millisecond)
	dbDur := time.Since(start)
	time.Sleep(3 * time.Millisecond)
	total := time.Since(start)
	t0 := start.UnixMicro()

	sendMetrics(net.JoinHostPort(host, env("OZY_STATSD_PORT", "8125")), total)
	// JSON on stdout is a log the agent reads as it is; trace_id leads to the trace.
	slog.New(slog.NewJSONHandler(os.Stdout, nil)).Info("said hello", "trace_id", trace, "span_id", root, "service", "go-example")

	body, _ := json.Marshal(map[string]any{
		"tracer": map[string]string{"lang": "go", "version": "example"},
		"traces": [][]span{{
			{"trace_id": trace, "span_id": root, "parent_id": nil, "service": "go-example", "name": "http.request", "resource": "GET /hello",
				"type": "web", "start": t0, "duration": total.Microseconds(), "error": 0,
				"meta": map[string]string{"env": "dev", "http.status_code": "200"}, "metrics": map[string]float64{"_top_level": 1, "_sampling_priority": 1}},
			{"trace_id": trace, "span_id": db, "parent_id": root, "service": "go-example", "name": "db.query", "resource": "select 1",
				"type": "db", "start": t0, "duration": dbDur.Microseconds(), "error": 0},
		}},
	})
	resp, err := http.Post("http://"+net.JoinHostPort(host, env("OZY_TRACE_PORT", "8126"))+"/v1/traces", "application/json", bytes.NewReader(body))
	if err != nil {
		fmt.Fprintln(os.Stderr, "is the agent running?", err)
		os.Exit(1)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	fmt.Fprintf(os.Stderr, "trace %s -> %s %s\n", trace, resp.Status, out)
	if resp.StatusCode >= 300 {
		os.Exit(1)
	}
}
