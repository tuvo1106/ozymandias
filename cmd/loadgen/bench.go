package main

import (
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The bench scenarios are the L12 numbers of docs/plan/testing.md: how long a point takes to
// become queryable, and how much one ozyd takes in. They exist to compare pipeline.mode
// direct with queued on the same machine (scripts/bench/intake.sh), so what they print is
// meant to be read side by side, not as an absolute capacity.
//
// Both scenarios send timestamps three days back, strictly increasing per series: far enough
// that a run can send a hundred thousand distinct timestamps per series without reaching "now"
// (a point in the future is refused), near enough to be inside the logs' retention (168h from
// the end of the day), which would otherwise delete what the run just wrote.

const (
	benchMetric = "bench.intake"
	benchAge    = 72 * time.Hour
)

// checkIntakeFlags is the usage check of the intake scenarios: a zero here would start no
// senders, divide by zero seconds, or send empty bodies, and report that as a result.
func checkIntakeFlags(workers, batch, n int, d time.Duration) error {
	if workers < 1 || batch < 1 || n < 1 || d <= 0 {
		return fmt.Errorf("-workers, -batch and -n must be at least 1 and -duration positive (got %d, %d, %d, %s)", workers, batch, n, d)
	}
	return nil
}

// percentiles reports p50, p95, p99 and the maximum of d, in milliseconds.
func percentiles(d []time.Duration) (p50, p95, p99, maxMs float64) {
	if len(d) == 0 {
		return
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	// Nearest rank: the smallest value with at least q of the samples at or below it. For q in
	// (0, 1) and at least one sample, ceil(q*n) is in 1..n, so the index is in range.
	at := func(q float64) float64 {
		return float64(d[int(math.Ceil(q*float64(len(d))))-1]) / float64(time.Millisecond)
	}
	return at(0.50), at(0.95), at(0.99), float64(d[len(d)-1]) / float64(time.Millisecond)
}

// intakeLatency sends n single points one at a time and, for each, measures how long ozyd
// takes to answer 202 (ack) and how long until a query returns that point (visible). In
// direct mode the two are the same moment; in queued mode the gap is the queue and a consumer.
func intakeLatency(out io.Writer, ozyd string, n int) error {
	client := &http.Client{Timeout: 10 * time.Second}
	base := time.Now().Add(-benchAge).Unix()
	run := time.Now().UnixNano() // a series of its own, so a second run cannot send points older than the first's
	var acks, visible []time.Duration
	for i := 0; i < n; i++ {
		ts := base + int64(i)
		body := fmt.Sprintf(`{"series":[{"metric":%q,"type":"gauge","interval":0,"tags":["probe:latency","run:%d"],"points":[[%d,%d]]}]}`, benchMetric, run, ts, i+1)
		start := time.Now()
		if err := postWhy(client, ozyd+"/v1/series", body); err != nil {
			return fmt.Errorf("point %d was not acknowledged: %w", i, err)
		}
		acks = append(acks, time.Since(start))
		q := url.Values{"metric": {benchMetric}, "agg": {"sum"}, "filter": {"run:" + fmt.Sprint(run)}, "from": {fmt.Sprint(ts)}, "to": {fmt.Sprint(ts + 1)}, "interval": {"1"}}
		deadline := start.Add(30 * time.Second)
		for {
			var res struct {
				Series []struct {
					Points [][]*float64 `json:"points"`
				} `json:"series"`
			}
			if err := getJSON(ozyd+"/api/v1/query?"+q.Encode(), &res); err != nil {
				return err
			}
			seen := false
			for _, s := range res.Series {
				for _, p := range s.Points {
					seen = seen || (len(p) == 2 && p[1] != nil && *p[1] == float64(i+1))
				}
			}
			if seen {
				visible = append(visible, time.Since(start))
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("point %d was acknowledged and still not queryable after 30s", i)
			}
			time.Sleep(time.Millisecond)
		}
	}
	a50, a95, a99, amax := percentiles(acks)
	v50, v95, v99, vmax := percentiles(visible)
	fmt.Fprintf(out, "latency over %d single-point requests, in ms\n", n)
	fmt.Fprintf(out, "  %-22s p50 %7.2f  p95 %7.2f  p99 %7.2f  max %7.2f\n", "acknowledged (202)", a50, a95, a99, amax)
	fmt.Fprintf(out, "  %-22s p50 %7.2f  p95 %7.2f  p99 %7.2f  max %7.2f\n", "queryable", v50, v95, v99, vmax)
	return nil
}

// intakeThroughput sends as fast as `workers` concurrent senders can for the duration and
// reports what ozyd acknowledged per second. signal is "series" (each request carries
// `batch` series of one point), "logs" (a request carries `batch` log lines) or "spans"
// (`batch` spans, in traces of ten).
func intakeThroughput(out io.Writer, ozyd, signal string, workers, batch int, d time.Duration) error {
	unit, ok := map[string]string{"series": "points", "logs": "logs", "spans": "spans"}[signal]
	if !ok {
		return fmt.Errorf("signal %q: want series, logs or spans", signal)
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: workers}}
	base := time.Now().Add(-benchAge).Unix()
	run := time.Now().UnixNano() // a series of its own per invocation: a second run must not send points older than the first's
	var requests, items, failed atomic.Int64
	var firstErr atomic.Value
	var wg sync.WaitGroup
	var latMu sync.Mutex
	var lat []time.Duration
	began := time.Now()
	end := began.Add(d)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var mine []time.Duration
			for round := int64(0); time.Now().Before(end); round++ {
				var sb strings.Builder
				path := "/v1/series"
				switch signal {
				case "series":
					sb.WriteString(`{"series":[`)
					for i := 0; i < batch; i++ {
						if i > 0 {
							sb.WriteByte(',')
						}
						fmt.Fprintf(&sb, `{"metric":"bench.tp","type":"gauge","interval":0,"tags":["w:%d","s:%d","run:%d"],"points":[[%d,1]]}`, w, i, run, base+round)
					}
				case "spans":
					path = "/v1/traces"
					// Not three days back like the others: spans need no increasing timestamps, and
					// a minute old is what a tracer sends.
					start := time.Now().Add(-time.Minute).UnixMicro()
					sb.WriteString(`{"env":"bench","host":"bench","spans":[`)
					for i := 0; i < batch; i++ {
						if i > 0 {
							sb.WriteByte(',')
						}
						// The trace id is the run, the sender and a count, so no span is ever a resend.
						parent := "null"
						if i%10 > 0 {
							parent = fmt.Sprintf(`"%016x"`, i-i%10+1)
						}
						fmt.Fprintf(&sb, `{"trace_id":"%016x%04x%012x","span_id":"%016x","parent_id":%s,"service":"bench-%d","name":"bench.op","resource":"op %d","type":"custom","start":%d,"duration":1000,"error":0}`,
							run, w, round*int64(batch)+int64(i/10), i+1, parent, w, i%10, start+int64(i))
					}
				default:
					path = "/v1/logs"
					sb.WriteString(`{"logs":[`)
					for i := 0; i < batch; i++ {
						if i > 0 {
							sb.WriteByte(',')
						}
						fmt.Fprintf(&sb, `{"ts":%d,"message":"bench line %d of round %d","status":"info","service":"bench-%d"}`, (base+round)*1000+int64(i), i, round, w)
					}
				}
				sb.WriteString(`]}`)
				start := time.Now()
				if err := postWhy(client, ozyd+path, sb.String()); err != nil {
					failed.Add(1)
					firstErr.CompareAndSwap(nil, err.Error())
					time.Sleep(10 * time.Millisecond) // a shedding server is not a reason to hammer it
					continue
				}
				mine = append(mine, time.Since(start))
				requests.Add(1)
				items.Add(int64(batch))
			}
			latMu.Lock()
			lat = append(lat, mine...)
			latMu.Unlock()
		}()
	}
	wg.Wait()
	p50, p95, p99, mx := percentiles(lat)
	// Over what the run took, not what it was asked to take: requests started before the deadline
	// finish after it, and their items are counted.
	secs := time.Since(began).Seconds()
	fmt.Fprintf(out, "throughput, %s, %d workers, %d per request, %.2fs\n", signal, workers, batch, secs)
	fmt.Fprintf(out, "  %.0f requests/s, %.0f %s/s acknowledged (%d requests refused or failed)\n",
		float64(requests.Load())/secs, float64(items.Load())/secs, unit, failed.Load())
	fmt.Fprintf(out, "  request latency in ms: p50 %.2f  p95 %.2f  p99 %.2f  max %.2f\n", p50, p95, p99, mx)
	if e, ok := firstErr.Load().(string); ok {
		fmt.Fprintf(out, "  first failure: %s\n", e)
	}
	return nil
}

// statsdLatency measures the whole path of a metric: a counter leaves an application as a
// statsd packet, waits in the agent for the flush, is posted, stored, and shows up in a query.
// It sends n packets, gap apart, each a series of its own, and times each from its send to the
// first query that returns it.
//
// Most of what it reports is the agent's flush interval: a packet waits for the end of the
// bucket it fell in, anywhere from nothing to the whole interval, and then up to a second more
// for the agent's once-a-second check. So the packets must span several intervals, or the result
// is where in one interval the run happened to start; and limit, the wait after the last one,
// must be longer than an interval, or a healthy agent's packets are reported lost.
func statsdLatency(out io.Writer, addr, ozyd string, n int, gap, limit time.Duration) error {
	conn, err := net.Dial("udp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	run := time.Now().UnixNano()
	// A counter is stamped with the start of its bucket, up to a flush interval before the packet
	// was sent, and limit is longer than that.
	from := time.Now().Add(-limit - time.Minute).Unix()
	var mu sync.Mutex
	sent := map[string]time.Time{}
	sendErr := make(chan error, 1)
	go func() {
		for i := 0; i < n; i++ {
			id := strconv.Itoa(i)
			mu.Lock()
			sent[id] = time.Now()
			mu.Unlock()
			if _, err := fmt.Fprintf(conn, "bench.statsd:1|c|#run:%d,probe:%s", run, id); err != nil {
				sendErr <- fmt.Errorf("packet %d: %w", i, err)
				return
			}
			time.Sleep(gap)
		}
	}()
	took := map[string]time.Duration{}
	deadline := time.Now().Add(time.Duration(n)*gap + limit)
	for len(took) < n {
		select {
		case err := <-sendErr:
			return err
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%d of %d packets were not queryable %s after the last was sent", n-len(took), n, limit)
		}
		var res struct {
			Series []struct {
				Tags   map[string]string `json:"tags"`
				Points [][]*float64      `json:"points"`
			} `json:"series"`
		}
		q := url.Values{"metric": {"bench.statsd"}, "agg": {"sum"}, "by": {"probe"}, "filter": {"run:" + fmt.Sprint(run)},
			"from": {fmt.Sprint(from)}, "to": {fmt.Sprint(time.Now().Add(time.Minute).Unix())}, "interval": {"10"}}
		if err := getJSON(ozyd+"/api/v1/query?"+q.Encode(), &res); err != nil {
			return err
		}
		now := time.Now()
		mu.Lock()
		for _, s := range res.Series {
			id := s.Tags["probe"]
			at, ok := sent[id]
			if _, done := took[id]; !ok || done {
				continue
			}
			for _, p := range s.Points {
				if len(p) == 2 && p[1] != nil && *p[1] > 0 {
					took[id] = now.Sub(at)
					break
				}
			}
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	all := make([]time.Duration, 0, n)
	for _, d := range took {
		all = append(all, d)
	}
	p50, p95, p99, mx := percentiles(all)
	fmt.Fprintf(out, "statsd packet to queryable over %d packets %s apart, in ms\n", n, gap)
	fmt.Fprintf(out, "  %-22s p50 %7.0f  p95 %7.0f  p99 %7.0f  max %7.0f\n", "queryable", p50, p95, p99, mx)
	return nil
}
