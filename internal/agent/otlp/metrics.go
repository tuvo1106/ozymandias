package otlp

import (
	"crypto/sha256"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/aggregator"
	"github.com/tuvo1106/ozymandias/internal/agent/collector/openmetrics"
	"github.com/tuvo1106/ozymandias/internal/sketch"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// OTLP's AggregationTemporality.
const (
	deltaTemporality      = 1
	cumulativeTemporality = 2
)

const (
	// maxStreams bounds the reports remembered, and with maxBuckets their memory:
	// about 80 MB at worst.
	maxStreams = 20_000
	maxBuckets = 256
	// streamExpiry is how long a stream that stopped is remembered. SDKs send every
	// minute by default.
	streamExpiry = time.Hour
	// maxPointTags leaves room for the resource's and the agent's.
	maxPointTags = wire.MaxTagsPerPoint - 10
	// maxAhead is how far ahead of the agent's clock a point may be, as for spans. A
	// stream's later reports are ignored until their time passes it.
	maxAhead = 10 * time.Minute
	// sameReport is less than the shortest useful export interval: points closer
	// than this were collected together.
	sameReport = uint64(500 * time.Millisecond)
)

// point is one data point with what its metric says about it.
type point struct {
	metric      string
	scope       string // which meter: two may use one name
	kind        pointKind
	temporality int
	start, time uint64 // unix nanoseconds
	attrs       []attr
	value       float64 // gauge, sum
	noValue     bool    // the stream ended or had a gap; there is no number

	// Histograms: counts[i] observations in (bounds[i-1], bounds[i]].
	sum            float64
	hasSum         bool
	counts, bounds []float64
}

type pointKind uint8

const (
	gaugePoint pointKind = iota + 1
	counterPoint
	upDownPoint // a sum that may fall: a level, once it is cumulative
	histogramPoint
	unsupportedPoint // exponential histograms and summaries
)

// streams turns running totals into what happened since the last report.
//
// An OpenTelemetry SDK reports totals since some start, so a report means nothing
// without the one before. A stream is one series of one meter of one process, from
// one start: the start is part of its identity, so a restarted process is a new
// stream, and so are two processes that describe themselves identically.
//
// Is a stream's first report all new? It is if the stream started after this memory
// did, or if its process has reported before without it, because an SDK repeats every
// total each time. Otherwise the agent may be the one that restarted, and counting
// the total would count it twice: the report is only the starting point for the next.
type streams struct {
	mu        sync.Mutex
	since     time.Time // no process that started after this was ever forgotten
	swept     time.Time
	last      map[streamID]reading
	processes map[streamID]*sender
}

// streamID is a hash, so that long attributes do not stay in memory.
type streamID [sha256.Size]byte

type reading struct {
	process    streamID // zero for a level
	time       uint64
	seen       time.Time
	value, sum float64
	counts     []float64
	bounds     []float64
}

// sender is a resource with a start time. A stream of it whose first report comes
// after unknownUntil is new; one from before may have been counted already.
type sender struct {
	unknownUntil uint64
	seen         time.Time
}

func newStreams(now time.Time) *streams {
	return &streams{since: now, swept: now, last: map[streamID]reading{}, processes: map[streamID]*sender{}}
}

// sweep forgets processes that stopped reporting, with their streams, and levels
// that did. A stream is kept as long as its process: SDKs repeat every total each
// time, so one that is missing is rare, and if it returned after being forgotten it
// would look new. A process seen last before the cutoff also started before it, which
// is what lets since be the cutoff.
func (s *streams) sweep(now time.Time) {
	if now.Sub(s.swept) < streamExpiry/10 {
		return
	}
	s.swept = now
	cutoff := now.Add(-streamExpiry)
	for id, p := range s.processes {
		if p.seen.Before(cutoff) {
			delete(s.processes, id)
			if cutoff.After(s.since) {
				s.since = cutoff
			}
		}
	}
	for id, r := range s.last {
		gone := r.seen.Before(cutoff)
		if r.process != (streamID{}) {
			gone = s.processes[r.process] == nil
		}
		if gone {
			delete(s.last, id)
		}
	}
}

// swap stores p as the stream's last report and returns the one before. ok is false
// if p is not newer than that one.
func (s *streams) swap(id, process streamID, p *point, now time.Time) (prev reading, seen, ok bool, err error) {
	prev, seen = s.last[id]
	if !seen && len(s.last) >= maxStreams {
		return prev, seen, false, fmt.Errorf("the agent follows at most %d OpenTelemetry streams; use fewer attribute values", maxStreams)
	}
	if seen && p.time <= prev.time {
		return prev, seen, false, nil
	}
	s.last[id] = reading{process: process, time: p.time, seen: now, value: p.value, sum: p.sum, counts: p.counts, bounds: p.bounds}
	return prev, seen, true, nil
}

// newer reports whether p is the latest of its stream, for values that are not
// totals: a resent old level must not replace the current one.
func (s *streams) newer(id streamID, p *point, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(now)
	_, _, ok, err := s.swap(id, streamID{}, p, now)
	return ok, err
}

// change replaces p's totals with the change since the stream's last report. ok is
// false when there is none to tell yet, or p is older than that report.
func (s *streams) change(id, process streamID, p *point, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(now)
	prev, seen, ok, err := s.swap(id, process, p, now)
	if err != nil {
		s.refused(process, now)
		return false, err
	}
	if !ok {
		return false, nil
	}
	proc := s.processes[process]
	if proc == nil {
		proc = &sender{}
		if started(p, now).Before(s.since) {
			proc.unknownUntil = p.time
		}
		s.processes[process] = proc
	}
	proc.seen = now
	if !seen {
		return proc.unknownUntil == 0 || p.time > proc.unknownUntil && p.time-proc.unknownUntil > sameReport, nil
	}
	if reset(prev, p) {
		return true, nil
	}
	p.value -= prev.value
	p.sum -= prev.sum
	counts := make([]float64, len(p.counts))
	for i := range counts {
		counts[i] = p.counts[i] - prev.counts[i]
	}
	p.counts = counts
	return true, nil
}

// refused notes that a stream of this process went unrecorded. Which one is not kept,
// so from here on none of the process's first reports can be taken for new.
func (s *streams) refused(process streamID, now time.Time) {
	proc := s.processes[process]
	if proc == nil {
		if len(s.processes) >= maxStreams {
			s.since = now
			return
		}
		proc = &sender{}
		s.processes[process] = proc
	}
	proc.unknownUntil, proc.seen = math.MaxUint64, now
}

// started is when p's stream began by the agent's clock. A point's time is when it was
// collected, so one ahead of now shows how far the sender's clock is ahead.
func started(p *point, now time.Time) time.Time {
	start := time.Unix(0, int64(p.start))
	if ahead := time.Unix(0, int64(p.time)).Sub(now); ahead > 0 {
		return start.Add(-ahead)
	}
	return start
}

// reset reports whether p's totals began again after prev without a new start time.
// A sum may fall by itself, if there are negative observations, so it is not asked.
func reset(prev reading, p *point) bool {
	if p.value < prev.value || !slices.Equal(p.bounds, prev.bounds) || len(p.counts) != len(prev.counts) {
		return true
	}
	for i := range p.counts {
		if p.counts[i] < prev.counts[i] {
			return true
		}
	}
	return false
}

// metrics maps one resource's points to samples for the aggregator, which stamps,
// merges and sends them with everything else the agent counts.
func (m *mapper) metrics(b batch[point], s *streams, now time.Time) (samples []aggregator.Sample, refused []string) {
	p := m.readResource(b.resource)
	resource := sha256.Sum256([]byte(streamKey(b.resource))) // once: it can be megabytes
	for i := range b.records {
		pt := &b.records[i]
		sample, ok, err := m.sample(pt, resource, s, now)
		if err != nil {
			refused = append(refused, fmt.Sprintf("%.100s: %v", pt.metric, err))
			continue
		}
		if ok {
			sample.Tags = append(m.pointTags(pt.attrs), p.tags()...)
			samples = append(samples, sample)
		}
	}
	return samples, refused
}

func (p process) tags() []string {
	tags := []string{wire.JoinTag("service", tagText(p.service))}
	for _, t := range [][2]string{{"env", p.env}, {"version", p.version}} {
		if t[1] != "" {
			tags = append(tags, wire.JoinTag(t[0], t[1]))
		}
	}
	return tags
}

// sample maps one point. ok is false for one that says nothing new, which is not an
// error.
func (m *mapper) sample(p *point, resource [sha256.Size]byte, s *streams, now time.Time) (out aggregator.Sample, ok bool, err error) {
	if _, valid := wire.NormalizeMetricName(p.metric); !valid {
		return out, false, fmt.Errorf("not a usable metric name")
	}
	if p.noValue {
		return out, false, nil
	}
	if p.time > uint64(now.Add(maxAhead).UnixNano()) {
		return out, false, fmt.Errorf("its time is in the future; check the sender's clock")
	}
	if err := usable(p); err != nil {
		return out, false, err
	}
	if p.time == 0 {
		p.time = uint64(now.UnixNano())
	}
	out = aggregator.Sample{Name: p.metric, Timestamp: int64(p.time / 1e9), OverrideAgentTags: true}
	id := func(start uint64) streamID {
		return sha256.Sum256(fmt.Appendf(nil, "%d %d %x %q %q %q", p.kind, start, resource, p.scope, p.metric, streamKey(p.attrs)))
	}
	if p.kind == gaugePoint || p.kind == upDownPoint {
		out.Kind, out.Value = aggregator.Gauge, p.value
		ok, err := s.newer(id(0), p, now)
		return out, ok, err
	}
	if p.temporality == cumulativeTemporality {
		process := sha256.Sum256(fmt.Appendf(nil, "%d %x", p.start, resource))
		if ok, err := s.change(id(p.start), process, p, now); !ok || err != nil {
			return out, false, err
		}
	}
	if p.kind == counterPoint {
		out.Kind, out.Value = aggregator.Counter, p.value
		return out, true, nil
	}
	sk, err := toSketch(p)
	if err != nil || sk.Count() == 0 {
		return out, false, err
	}
	out.Kind, out.Sketch = aggregator.Distribution, sk
	return out, true, nil
}

func usable(p *point) error {
	switch {
	case p.kind == unsupportedPoint:
		return fmt.Errorf("exponential histograms and summaries are not supported; use explicit buckets")
	case math.IsNaN(p.value) || math.IsInf(p.value, 0) || math.IsNaN(p.sum) || math.IsInf(p.sum, 0):
		return fmt.Errorf("not a finite number")
	case p.kind == gaugePoint:
		return nil
	case p.temporality != deltaTemporality && p.temporality != cumulativeTemporality:
		return fmt.Errorf("no aggregation temporality")
	case p.kind == upDownPoint && p.temporality == deltaTemporality:
		return fmt.Errorf("an up-down counter has to be cumulative")
	case p.kind == counterPoint && p.value < 0:
		return fmt.Errorf("a counter below zero")
	case p.kind != histogramPoint:
		return nil
	case len(p.counts) > maxBuckets:
		return fmt.Errorf("more than %d buckets", maxBuckets)
	case len(p.bounds) == 0 || len(p.counts) != len(p.bounds)+1:
		return fmt.Errorf("%d bounds and %d counts; a histogram needs a bound, and one more count than bounds", len(p.bounds), len(p.counts))
	}
	for i, b := range p.bounds {
		if math.IsNaN(b) || math.IsInf(b, 0) || i > 0 && b <= p.bounds[i-1] {
			return fmt.Errorf("bucket bounds are not finite and rising")
		}
	}
	return nil
}

// toSketch spreads each bucket's count over its width, as for a scraped histogram,
// and then puts back the sum, which the sender knows exactly.
func toSketch(p *point) (*sketch.Sketch, error) {
	buckets := make([]openmetrics.Bucket, len(p.counts))
	for i, n := range p.counts {
		buckets[i] = openmetrics.Bucket{UpperBound: math.Inf(1), Count: n}
		if i < len(p.bounds) {
			buckets[i].UpperBound = p.bounds[i]
		}
	}
	sk := sketch.NewDefault()
	if err := openmetrics.ToSketch(buckets, sk); err != nil {
		return nil, err
	}
	if p.hasSum {
		if err := sk.SetAggregates(sk.Count(), p.sum, sk.Min(), sk.Max(), sk.ZeroCount()); err != nil {
			return nil, err
		}
	}
	return sk, nil
}

// pointTags makes tags of a point's attributes. As on a span, one named env, host,
// service or version cannot stand for the resource's.
func (m *mapper) pointTags(in []attr) []string {
	a := newAttributes(in)
	m.cleanAll(a)
	var tags []string
	for k, v := range a {
		value := tagText(asText(v))
		if room := wire.MaxTagLen - len("attr.") - len(k) - 1; len(value) > room {
			value = strings.ToValidUTF8(value[:max(room, 0)], "")
		}
		tag, ok := wire.NormalizeTag(wire.JoinTag(k, value))
		if !ok {
			continue
		}
		// Normalized first: Host, or "env:x", becomes one of these there.
		switch key, _ := wire.SplitTag(tag); key {
		case "env", "host", "service", "version":
			tag = "attr." + tag
		}
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	return tags[:min(len(tags), maxPointTags)]
}

// streamKey is the same for the same attributes in any order.
func streamKey(in []attr) string {
	parts := make([]string, len(in))
	for i, a := range in {
		parts[i] = fmt.Sprintf("%q=%T%q", a.key, a.value, asText(a.value))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}
