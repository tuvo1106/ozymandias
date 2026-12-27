package otlp

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/tuvo1106/ozymandias/internal/agent/aggregator"
	"github.com/tuvo1106/ozymandias/internal/protowire"
	"github.com/tuvo1106/ozymandias/internal/testutil"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

var cumulative = point{metric: "m", kind: counterPoint, temporality: cumulativeTemporality}

func nanos(t time.Time) uint64 { return uint64(t.UnixNano()) }

// at is p as reported at a time, by a process that started at start.
func (p point) at(start, t time.Time, v float64) point {
	p.start, p.time, p.value = nanos(start), nanos(t), v
	return p
}

func mapPoints(t testing.TB, s *streams, now time.Time, resource []attr, pts ...point) ([]aggregator.Sample, []string) {
	t.Helper()
	m := newMapper(t)
	return m.metrics(batch[point]{resource, pts}, s, now)
}

func TestMetrics_Kinds(t *testing.T) {
	hist := func(p point, bounds, counts []float64) point {
		p.bounds, p.counts, p.sum, p.hasSum = bounds, counts, 7, true
		return p
	}
	delta := func(k pointKind, v float64) point {
		return point{metric: "m", kind: k, temporality: deltaTemporality, value: v, time: nanos(now)}
	}
	for name, c := range map[string]struct {
		in      point
		want    string // "<kind> <value>", or "" for nothing
		refused string
	}{
		"gauge":                       {point{metric: "m", kind: gaugePoint, value: -2}, "2 -2", ""},
		"up-down counter":             {cumulativeOf(upDownPoint).at(now, now, 3), "2 3", ""},
		"delta counter":               {delta(counterPoint, 4), "1 4", ""},
		"a cumulative counter, whole": {cumulative.at(now, now, 4), "1 4", ""},
		"one from before the agent":   {cumulative.at(now.Add(-time.Minute), now, 4), "", ""},
		"one that does not say":       {point{metric: "m", kind: counterPoint, temporality: cumulativeTemporality, time: 1, value: 4}, "", ""},
		"histogram":                   {hist(delta(histogramPoint, 0), []float64{1, 2}, []float64{1, 2, 3}), "5 6 7", ""},
		"a histogram nothing fell in": {hist(delta(histogramPoint, 0), []float64{1}, []float64{0, 0}), "", ""},
		"no value":                    {point{metric: "m", kind: gaugePoint, noValue: true}, "", ""},
		"delta up-down counter":       {delta(upDownPoint, 1), "", "has to be cumulative"},
		"no temporality":              {point{metric: "m", kind: counterPoint}, "", "temporality"},
		"negative counter":            {delta(counterPoint, -1), "", "below zero"},
		"not a number":                {point{metric: "m", kind: gaugePoint, value: math.NaN()}, "", "finite"},
		"ahead of the clock":          {point{metric: "m", kind: gaugePoint, time: nanos(now.Add(time.Hour))}, "", "future"},
		"no usable name":              {point{metric: "1", kind: gaugePoint}, "", "name"},
		"exponential":                 {point{metric: "m", kind: unsupportedPoint}, "", "explicit buckets"},
		"no bounds":                   {hist(delta(histogramPoint, 0), nil, []float64{3}), "", "needs a bound"},
		"counts that do not match":    {hist(delta(histogramPoint, 0), []float64{1}, []float64{3}), "", "one more count"},
		"bounds that fall":            {hist(delta(histogramPoint, 0), []float64{2, 1}, []float64{1, 1, 1}), "", "rising"},
		"too many buckets":            {hist(delta(histogramPoint, 0), make([]float64, maxBuckets), make([]float64, maxBuckets+1)), "", "buckets"},
	} {
		samples, refused := mapPoints(t, newStreams(now), now, nil, c.in)
		got := ""
		if len(samples) == 1 {
			got = fmt.Sprintf("%d %v", samples[0].Kind, samples[0].Value)
			if sk := samples[0].Sketch; sk != nil {
				got = fmt.Sprintf("%d %v %v", samples[0].Kind, sk.Count(), sk.Sum())
			}
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if reason := strings.Join(refused, ""); (c.refused == "") != (reason == "") || !strings.Contains(reason, c.refused) {
			t.Errorf("%s: refused %q, want %q", name, reason, c.refused)
		}
	}
}

func cumulativeOf(k pointKind) point {
	return point{metric: "m", kind: k, temporality: cumulativeTemporality}
}

// Whatever a process does, the counts it is given equal what it counted: across
// restarts, resent and reordered reports, idle hours and forgotten streams. An agent
// that starts in the middle misses what came before it and nothing else.
func TestStreams_AddUpToWhatHappened(t *testing.T) {
	bounds := []float64{1, 2}
	rapid.Check(t, func(t *rapid.T) {
		clock := now
		s := newStreams(clock)
		start := clock
		if rapid.Bool().Draw(t, "older than the agent") {
			start = clock.Add(-time.Hour)
		}
		total, truth, got := 0.0, 0.0, 0.0
		histGot := make([]float64, 3)
		var sent []point
		baseline := start.Equal(clock) // whether reports are complete from here
		report := func(p point) {
			h := p
			h.kind, h.counts, h.bounds = histogramPoint, []float64{p.value, 0, 2 * p.value}, bounds
			for i, q := range []point{p, h} {
				ok, err := s.change(sha256.Sum256(fmt.Append(nil, i, p.start)), sha256.Sum256(fmt.Append(nil, p.start)), &q, clock)
				if err != nil {
					t.Fatal(err)
				}
				switch {
				case ok && i == 0:
					got += q.value
				case ok:
					for j, n := range q.counts {
						histGot[j] += n
					}
				}
			}
		}
		for range rapid.IntRange(1, 25).Draw(t, "steps") {
			clock = clock.Add(time.Duration(rapid.IntRange(1, 90).Draw(t, "seconds")) * time.Second)
			switch rapid.IntRange(0, 5).Draw(t, "step") {
			case 0:
				start, total = clock, 0
				baseline = true
			case 1:
				if len(sent) > 0 {
					report(rapid.SampledFrom(sent).Draw(t, "again"))
				}
			case 2:
				if baseline || len(sent) > 0 {
					// Forgotten while idle: the next report is only a new baseline, unless
					// the process is new too.
					clock = clock.Add(2 * streamExpiry)
					s.mu.Lock()
					s.sweep(clock)
					s.mu.Unlock()
					if len(s.last) != 0 {
						t.Fatal("not forgotten")
					}
					sent, start, total, baseline = nil, clock, 0, true
				}
			default:
				n := float64(rapid.IntRange(0, 9).Draw(t, "n"))
				total += n
				if baseline {
					truth += n
				}
				p := cumulative.at(start, clock, total)
				report(p)
				sent = append(sent, p)
				baseline = true
			}
		}
		if got != truth || !slices.Equal(histGot, []float64{truth, 0, 2 * truth}) {
			t.Fatalf("counted %v and %v, want %v", got, histGot, truth)
		}
	})
}

// A stream that was forgotten and comes back must not be counted from its beginning.
func TestStreams_AForgottenStreamIsNotCountedTwice(t *testing.T) {
	s, id := newStreams(now), streamID{1}
	for _, c := range []struct {
		after time.Duration
		total float64
		want  float64
	}{{0, 10, 10}, {time.Minute, 15, 5}, {3 * streamExpiry, 20, -1}, {3*streamExpiry + time.Minute, 22, 2}} {
		at := now.Add(c.after)
		p := cumulative.at(now, at, c.total)
		ok, err := s.change(id, streamID{9}, &p, at)
		if err != nil || ok != (c.want >= 0) || ok && p.value != c.want {
			t.Errorf("after %v: %v %v %v, want %v", c.after, p.value, ok, err, c.want)
		}
	}
}

func TestStreams_AreBounded(t *testing.T) {
	s := newStreams(now)
	for i := range maxStreams + 5 {
		p := cumulative.at(now, now, 1)
		_, err := s.change(streamID{byte(i), byte(i >> 8)}, streamID{9}, &p, now)
		if (err != nil) != (i >= maxStreams) {
			t.Fatalf("stream %d: %v", i, err)
		}
	}
	p := cumulative.at(now, now.Add(time.Second), 3)
	if ok, err := s.change(streamID{}, streamID{9}, &p, now); !ok || err != nil || p.value != 2 {
		t.Errorf("a stream already followed was refused: %v %v %v", p.value, ok, err)
	}
}

// Two processes of one service write one series, and neither's total is taken from
// the other's.
func TestMetrics_ProcessesAreFollowedApart(t *testing.T) {
	s := newStreams(now)
	sum := 0.0
	for i, v := range []float64{100, 3, 101, 5} {
		at := now.Add(time.Duration(i+1) * time.Second)
		samples, refused := mapPoints(t, s, at, []attr{{"service.instance.id", fmt.Sprint(i % 2)}}, cumulative.at(now, at, v))
		if len(samples) != 1 || len(refused) != 0 {
			t.Fatalf("%v %v", samples, refused)
		}
		sum += samples[0].Value
		if want := "[service:unknown_service]"; fmt.Sprint(samples[0].Tags) != want {
			t.Errorf("tags %v, want %s", samples[0].Tags, want)
		}
	}
	if sum != 106 {
		t.Errorf("counted %v, want 106", sum)
	}
}

func TestMetrics_Tags(t *testing.T) {
	p := point{metric: "m", kind: gaugePoint, attrs: []attr{
		{"http.route", "/a,b"}, {"status", int64(200)}, {"env", "evil"}, {"Host", "evil"}, {"service", "evil"}, {"version", "evil"}, {"env:x", "evil"},
		{"password", "hunter2"}, {"mail", "bob@example.com"}, {"long", strings.Repeat("é", 300)}, {"", "x"},
	}}
	resource := []attr{{"service.name", "shop"}, {"service.version", "1"}, {"deployment.environment", "prod"}, {"host.name", "laptop"}}
	samples, refused := mapPoints(t, newStreams(now), now, resource, p)
	if len(refused) != 0 {
		t.Fatal(refused)
	}
	for _, tag := range samples[0].Tags {
		if !wire.ValidTag(tag) || strings.Contains(tag, "hunter2") || strings.Contains(tag, "bob") {
			t.Errorf("tag %q", tag)
		}
		if k, v := wire.SplitTag(tag); strings.Contains(v, "evil") && !strings.HasPrefix(k, "attr.") {
			t.Errorf("an attribute set %s", k)
		}
	}
	for _, want := range []string{"service:shop", "env:prod", "version:1", "status:200", "http.route:/a_b"} {
		if !slices.Contains(samples[0].Tags, want) {
			t.Errorf("no %s in %v", want, samples[0].Tags)
		}
	}
	p.attrs = nil
	for i := range 80 {
		p.attrs = append(p.attrs, attr{fmt.Sprintf("a%02d", i), "v"})
	}
	samples, _ = mapPoints(t, newStreams(now), now, resource, p)
	if n := len(samples[0].Tags); n != maxPointTags+3 || !slices.Contains(samples[0].Tags, "service:shop") {
		t.Errorf("%d tags: %v", n, samples[0].Tags)
	}
}

type metricSink struct{ samples []aggregator.Sample }

func (s *metricSink) Add(x aggregator.Sample, _ time.Time) { s.samples = append(s.samples, x) }

func TestHandler_Metrics(t *testing.T) {
	body, err := os.ReadFile("testdata/golden/node-metrics.json")
	if err != nil {
		t.Fatal(err)
	}
	sink := &metricSink{}
	h, reg := newHandler(t, &sinks{}, Options{Metrics: sink, Clock: testutil.NewFakeClock(time.Unix(1_798_343_926, 254_000_000))})
	pb, err := os.ReadFile("testdata/golden/python-metrics.pb")
	if err != nil {
		t.Fatal(err)
	}
	if w := post(h, "/v1/metrics", typeJSON, body, ""); w.Code != 200 || w.Body.String() != "{}" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if n := len(sink.samples); n != 5 {
		t.Errorf("%d samples: %+v", n, sink.samples)
	}
	// The capture is from another time than the clock, so all of it is refused: the
	// answer is protobuf, and says how many.
	if w := post(h, "/v1/metrics", typeProto, pb, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "clock") {
		t.Errorf("protobuf: %d %q", w.Code, w.Body)
	}
	bad := `{"resourceMetrics":[{"scopeMetrics":[{"metrics":[{"name":"m","summary":{"dataPoints":[{},{}]}},{"name":7},{"name":"g","gauge":{"dataPoints":[{"asInt":"3"},{"asInt":"x"},{}]}}]}]}]}`
	if w := post(h, "/v1/metrics", typeJSON, []byte(bad), ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"rejectedDataPoints":"5"`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if in, out := reg.Counter("ozy.agent.otlp.points_received").Value(), reg.Counter("ozy.agent.otlp.points_rejected").Value(); in != 6 || out != 10 {
		t.Errorf("received %d, rejected %d", in, out)
	}
}

// goldenSample is a sample as the golden file shows it.
func goldenSamples(samples []aggregator.Sample) any {
	var out []map[string]any
	for _, s := range samples {
		m := map[string]any{"metric": s.Name, "kind": s.Kind, "tags": s.Tags}
		if s.Sketch != nil {
			p50, _ := s.Sketch.Quantile(0.5)
			m["count"], m["sum"], m["p50"] = s.Sketch.Count(), s.Sketch.Sum(), p50
		} else {
			m["value"] = s.Value
		}
		out = append(out, m)
	}
	return out
}

func TestJSONPoint_NumbersAsText(t *testing.T) {
	p, ok := point{kind: histogramPoint}.with(json.RawMessage(`{"bucketCounts":["1",2],"explicitBounds":[0.5],"sum":1.5,"timeUnixNano":"7","flags":1}`))
	if !ok || !slices.Equal(p.counts, []float64{1, 2}) || !slices.Equal(p.bounds, []float64{0.5}) || p.sum != 1.5 || p.time != 7 || !p.noValue {
		t.Errorf("%+v %v", p, ok)
	}
}

// counted is what a series of reports, each made of points, adds up to.
func counted(t *testing.T, s *streams, resource []attr, reports ...[]point) float64 {
	t.Helper()
	sum := 0.0
	for _, pts := range reports {
		samples, refused := mapPoints(t, s, time.Unix(0, int64(pts[0].time)), resource, pts...)
		if len(refused) != 0 {
			t.Fatal(refused)
		}
		for _, x := range samples {
			sum += x.Value
		}
	}
	return sum
}

func TestMetrics_StreamsThatLookAlike(t *testing.T) {
	min := func(n int) time.Time { return now.Add(time.Duration(n) * time.Minute) }
	in := func(scope string, p point) point { p.scope = scope; return p }
	errors := func(p point) point { p.attrs = []attr{{"status", int64(500)}}; return p }
	for name, c := range map[string]struct {
		reports [][]point
		want    float64
	}{
		"two meters with one metric name": {[][]point{
			{in("a", cumulative.at(now, min(1), 100)), in("b", cumulative.at(now, min(1), 5))},
			{in("a", cumulative.at(now, min(2), 101)), in("b", cumulative.at(now, min(2), 7))},
		}, 108},
		"replicas that describe themselves identically, both older than the agent": {[][]point{
			{cumulative.at(min(-60), min(1), 100)}, {cumulative.at(min(-30), min(1), 900)},
			{cumulative.at(min(-60), min(2), 101)}, {cumulative.at(min(-30), min(2), 902)},
		}, 3},
		"a new series of a process older than the agent": {[][]point{
			{cumulative.at(min(-60), min(1), 100)},
			{cumulative.at(min(-60), min(2), 100), errors(cumulative.at(min(-60), min(2), 7))},
		}, 7},
		"all of a process's series, split over two requests": {[][]point{
			{cumulative.at(min(-60), min(1), 100)}, {errors(cumulative.at(min(-60), min(1), 7))},
		}, 0},
		"and collected a moment apart": {[][]point{
			{cumulative.at(min(-60), min(1), 100), errors(cumulative.at(min(-60), min(1).Add(3*time.Millisecond), 7))},
		}, 0},
	} {
		if got := counted(t, newStreams(now), nil, c.reports...); got != c.want {
			t.Errorf("%s: counted %v, want %v", name, got, c.want)
		}
	}
}

// One sender going away must not cost another its next new series.
func TestStreams_ForgettingIsPerProcess(t *testing.T) {
	s := newStreams(now)
	at := func(h int) time.Time { return now.Add(time.Duration(h) * time.Hour) }
	old := func(h int, v float64) point { return cumulative.at(now.Add(-24*time.Hour), at(h), v) }
	counted(t, s, []attr{{"service.name", "job"}}, []point{cumulative.at(now, now, 1)})
	counted(t, s, nil, []point{old(0, 50)}, []point{old(1, 50)}, []point{old(2, 50)}, []point{old(3, 50)})
	if len(s.last) != 1 || !s.since.After(now) {
		t.Fatalf("the job was not forgotten: %d streams", len(s.last))
	}
	p := old(4, 7)
	p.attrs = []attr{{"status", int64(500)}}
	if got := counted(t, s, nil, []point{p}); got != 7 {
		t.Errorf("counted %v of the new series, want 7", got)
	}
}

func TestMetrics_AnOldLevelDoesNotReplaceTheCurrent(t *testing.T) {
	s := newStreams(now)
	for _, p := range []point{{metric: "g", kind: gaugePoint}, cumulativeOf(upDownPoint)} {
		if got := counted(t, s, nil, []point{p.at(now, now, 2)}, []point{p.at(now, now.Add(-5*time.Minute), 900)}, []point{p.at(now.Add(time.Second), now.Add(time.Minute), 3)}); got != 5 {
			t.Errorf("%d: took %v, want 2 and 3", p.kind, got)
		}
	}
}

// A series that goes quiet while its process reports on, and returns: its total was
// counted once already.
func TestStreams_AQuietSeriesReturns(t *testing.T) {
	s := newStreams(now)
	other := cumulativeOf(counterPoint)
	other.metric = "other"
	got := 0.0
	for h := range 4 {
		at := now.Add(time.Duration(h) * time.Hour)
		pts := []point{other.at(now, at, 0)}
		if h == 0 || h == 3 {
			pts = append(pts, cumulative.at(now, at, 10))
		}
		level := cumulativeOf(upDownPoint)
		level.metric = fmt.Sprint("level", h)
		pts = append(pts, level.at(now, at, 0))
		got += counted(t, s, nil, pts)
	}
	if len(s.last) != 2+2 {
		t.Errorf("%d streams, want both counters and the last two levels", len(s.last))
	}
	last := now.Add(3*time.Hour + time.Minute)
	if got += counted(t, s, nil, []point{cumulative.at(now, last, 12)}); got != 12 {
		t.Errorf("counted %v, want 12", got)
	}
}

// Over the limit a stream's total goes unrecorded; it must not look new later.
func TestStreams_AStreamRefusedAtTheLimitIsNotNewLater(t *testing.T) {
	s := newStreams(now)
	fill := func(n int) {
		for i := range n {
			p := point{kind: gaugePoint, time: nanos(now)}
			if _, err := s.newer(streamID{1, byte(i), byte(i >> 8)}, &p, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	fill(maxStreams - 1)
	old := now.Add(-time.Hour)
	try := func(id byte, at time.Time, total float64) (float64, bool, error) {
		p := cumulative.at(old, at, total)
		ok, err := s.change(streamID{2, id}, streamID{3}, &p, at)
		return p.value, ok, err
	}
	if _, ok, err := try(1, now, 10); ok || err != nil {
		t.Fatalf("the first: %v %v", ok, err)
	}
	if _, _, err := try(2, now.Add(time.Minute), 1e6); err == nil {
		t.Fatal("one past the limit was taken")
	}
	later := now.Add(2 * streamExpiry) // the gauges are forgotten
	s.processes[streamID{3}].seen = later
	if v, ok, err := try(2, later, 1e6); ok || err != nil {
		t.Errorf("an old total was counted: %v %v", v, err)
	}
	if v, ok, err := try(2, later.Add(time.Minute), 1e6+3); !ok || err != nil || v != 3 {
		t.Errorf("then %v %v %v, want 3", v, ok, err)
	}
}

func TestStreams_ASendersFastClockDoesNotMakeItNew(t *testing.T) {
	s, ahead := newStreams(now), 2*time.Minute
	started := now.Add(-time.Minute) // before the agent, but its clock says after
	at := now.Add(10 * time.Second)
	if got := func() float64 {
		m := newMapper(t)
		samples, _ := m.metrics(batch[point]{nil, []point{cumulative.at(started.Add(ahead), at.Add(ahead), 500)}}, s, at)
		if len(samples) == 0 {
			return 0
		}
		return samples[0].Value
	}(); got != 0 {
		t.Errorf("counted %v again", got)
	}
}

// What a request says once must not cost its size again for every record.
func TestMetrics_SharedTextIsPaidForOnce(t *testing.T) {
	u, b := protowire.AppendUint, protowire.AppendBytes[string]
	str := func(b []byte) string { return string(b) }
	big := str(b(b(nil, 1, "k"), 2, str(b(nil, 1, strings.Repeat("x", 4<<20)))))
	gauge := str(b(b(nil, 1, "m"), 5, str(b(nil, 1, str(u(append([]byte{4<<3 | 1}, make([]byte, 8)...), 8, 0))))))
	request := func(metric string, n int) []byte {
		scope := b(nil, 1, str(b(nil, 3, big)))
		for range n {
			scope = b(scope, 2, metric)
		}
		return b(nil, 1, str(b(b(nil, 1, str(b(nil, 1, big))), 2, str(scope))))
	}
	allocated := func(f func()) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		f()
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	m := newMapper(t)
	if n := allocated(func() {
		batches, err := protoMetrics(request(gauge, 200))
		if err != nil {
			t.Fatal(err)
		}
		if samples, refused := m.metrics(batches[0], newStreams(now), now); len(samples) != 1 || len(refused) != 0 {
			t.Fatalf("%d samples, %d refused", len(samples), len(refused))
		}
	}); n > 256<<20 {
		t.Fatalf("an 8 MB request made the agent allocate %d MB", n>>20)
	}
	if _, err := protoMetrics(request("", maxValues+1)); !errors.Is(err, errTooLarge) {
		t.Errorf("%d empty metrics: %v", maxValues+1, err)
	}
}

func TestLog_ALongLoggerIsNotScannedForEveryLog(t *testing.T) {
	logs := make([]logRecord, 2000)
	for i := range logs {
		logs[i] = logRecord{body: "x", logger: strings.Repeat("a@", 2<<20)}
		if i > 0 {
			logs[i].logger = logs[0].logger
		}
	}
	m, done := newMapper(t), make(chan struct{})
	go func() { m.logs(batch[logRecord]{nil, logs}, "h", nil, now); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("still scanning")
	}
}
