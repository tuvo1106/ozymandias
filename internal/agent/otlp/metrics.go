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
	// maxStreams bounds the running totals remembered, and with maxBuckets their
	// memory: about 40 MB at worst.
	maxStreams = 10_000
	maxBuckets = 256
	// streamExpiry is how long a stream that stopped is remembered. SDKs send every
	// minute by default.
	streamExpiry = time.Hour
	// maxPointTags leaves room for the resource's and the agent's.
	maxPointTags = wire.MaxTagsPerPoint - 10
)

// point is one data point with what its metric says about it.
type point struct {
	metric      string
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
// An OpenTelemetry SDK reports totals since its process started, so a report means
// nothing without the one before. A stream is one series of one process: its key
// holds the whole resource, because two processes that share a series here must
// not have their totals subtracted from each other.
//
// The first report of a stream is used whole if the stream started after this
// memory did. Otherwise an agent that restarts would count everything again, so
// that report is only the starting point for the next.
type streams struct {
	mu    sync.Mutex
	since time.Time // no stream that started after this was ever forgotten
	swept time.Time
	last  map[streamID]reading
}

// streamID is a hash, so that long attributes do not stay in memory.
type streamID [sha256.Size]byte

type reading struct {
	start, time uint64
	seen        time.Time
	value, sum  float64
	counts      []float64
	bounds      []float64
}

func newStreams(now time.Time) *streams {
	return &streams{since: now, swept: now, last: map[streamID]reading{}}
}

// sweep forgets streams that stopped. A stream seen last before the cutoff also
// started before it, which is what lets since be the cutoff.
func (s *streams) sweep(now time.Time) {
	if now.Sub(s.swept) < streamExpiry/10 {
		return
	}
	s.swept = now
	cutoff := now.Add(-streamExpiry)
	for k, r := range s.last {
		if r.seen.Before(cutoff) {
			delete(s.last, k)
			if cutoff.After(s.since) {
				s.since = cutoff
			}
		}
	}
}

// change replaces p's totals with the change since the stream's last report.
// ok is false when there is none to tell yet, or p is older than that report.
func (s *streams) change(id streamID, p *point, now time.Time) (ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(now)
	prev, seen := s.last[id]
	if !seen && len(s.last) >= maxStreams {
		return false, fmt.Errorf("the agent follows at most %d cumulative streams; use fewer attribute values, or delta temporality", maxStreams)
	}
	if seen && (p.time <= prev.time || p.start < prev.start) {
		return false, nil
	}
	s.last[id] = reading{start: p.start, time: p.time, seen: now, value: p.value, sum: p.sum, counts: p.counts, bounds: p.bounds}
	switch {
	case !seen:
		return p.start != 0 && !time.Unix(0, int64(p.start)).Before(s.since), nil
	case restarted(prev, p):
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

// restarted reports whether p's totals began again from zero after prev. A sum may
// fall by itself, if there are negative observations, so it is not asked.
func restarted(prev reading, p *point) bool {
	if p.start != prev.start || p.value < prev.value || !slices.Equal(p.bounds, prev.bounds) || len(p.counts) != len(prev.counts) {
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
	resource := streamKey(b.resource)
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
func (m *mapper) sample(p *point, resource string, s *streams, now time.Time) (out aggregator.Sample, ok bool, err error) {
	if _, valid := wire.NormalizeMetricName(p.metric); !valid {
		return out, false, fmt.Errorf("not a usable metric name")
	}
	if p.noValue {
		return out, false, nil
	}
	if err := usable(p); err != nil {
		return out, false, err
	}
	if p.time == 0 {
		p.time = uint64(now.UnixNano())
	}
	out = aggregator.Sample{Name: p.metric, Timestamp: int64(p.time / 1e9), OverrideAgentTags: true}
	if p.kind == gaugePoint || p.kind == upDownPoint {
		out.Kind, out.Value = aggregator.Gauge, p.value
		return out, true, nil
	}
	if p.temporality == cumulativeTemporality {
		id := sha256.Sum256(fmt.Appendf(nil, "%d %q %q %q", p.kind, resource, p.metric, streamKey(p.attrs)))
		if ok, err := s.change(id, p, now); !ok || err != nil {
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
		switch k {
		case "env", "host", "service", "version":
			k = "attr." + k
		}
		value := tagText(asText(v))
		if room := wire.MaxTagLen - len(k) - 1; len(value) > room {
			value = strings.ToValidUTF8(value[:max(room, 0)], "")
		}
		if tag, ok := wire.NormalizeTag(wire.JoinTag(k, value)); ok {
			tags = append(tags, tag)
		}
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
