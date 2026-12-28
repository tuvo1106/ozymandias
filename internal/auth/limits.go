package auth

import (
	"sync"
	"time"

	"github.com/tuvo1106/ozymandias/internal/clock"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// Limits are per-key ceilings. In a key's own limits zero means "take the
// server's default" and a negative value means unlimited, so a key can opt out of
// a default; in the defaults themselves zero is unlimited.
type Limits struct {
	RequestsPerSec float64 `json:"requests_per_sec"`
	BytesPerSec    float64 `json:"bytes_per_sec"`
	SpansPerSec    float64 `json:"spans_per_sec"`
	LogBytesPerDay int64   `json:"log_bytes_per_day"`
	// MaxSeriesPerMetric and MaxActiveSeries bound the distinct series a key has sent
	// within the last hour, per metric name and in all (ADR-0062).
	MaxSeriesPerMetric int `json:"max_series_per_metric"`
	MaxActiveSeries    int `json:"max_active_series"`
}

// withDefaults fills l's zero fields from d, and turns a negative field into
// "unlimited" (zero), which the buckets read as no limit.
func (l Limits) withDefaults(d Limits) Limits {
	if l.RequestsPerSec == 0 {
		l.RequestsPerSec = d.RequestsPerSec
	}
	if l.BytesPerSec == 0 {
		l.BytesPerSec = d.BytesPerSec
	}
	if l.SpansPerSec == 0 {
		l.SpansPerSec = d.SpansPerSec
	}
	if l.LogBytesPerDay == 0 {
		l.LogBytesPerDay = d.LogBytesPerDay
	}
	if l.MaxSeriesPerMetric == 0 {
		l.MaxSeriesPerMetric = d.MaxSeriesPerMetric
	}
	if l.MaxActiveSeries == 0 {
		l.MaxActiveSeries = d.MaxActiveSeries
	}
	l.MaxSeriesPerMetric = max(l.MaxSeriesPerMetric, 0)
	l.MaxActiveSeries = max(l.MaxActiveSeries, 0)
	l.RequestsPerSec = max(l.RequestsPerSec, 0)
	l.BytesPerSec = max(l.BytesPerSec, 0)
	l.SpansPerSec = max(l.SpansPerSec, 0)
	l.LogBytesPerDay = max(l.LogBytesPerDay, 0)
	return l
}

// bucket is a token bucket: capacity tokens, refilled at rate per second.
type bucket struct {
	mu       sync.Mutex
	rate     float64
	capacity float64
	tokens   float64
	at       time.Time
}

// newBucket returns a full bucket, or nil for rate 0 (unlimited). capacity is
// at least minCap: a bucket smaller than the largest single request could never
// admit it, however long it waited.
func newBucket(rate, minCap float64, now time.Time) *bucket {
	if rate <= 0 {
		return nil
	}
	c := max(rate, minCap)
	return &bucket{rate: rate, capacity: c, tokens: c, at: now}
}

// take removes n tokens if they are there. If not it removes none and says how
// long until they would be. A nil bucket always admits. n beyond capacity is
// clamped to it, so a request bigger than the burst waits for a full bucket
// instead of for ever.
func (b *bucket) take(n float64, now time.Time) (bool, time.Duration) {
	if b == nil {
		return true, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if el := now.Sub(b.at).Seconds(); el > 0 {
		b.tokens = min(b.capacity, b.tokens+el*b.rate)
		b.at = now
	}
	n = min(n, b.capacity)
	if b.tokens >= n {
		b.tokens -= n
		return true, 0
	}
	return false, time.Duration((n - b.tokens) / b.rate * float64(time.Second))
}

// give returns tokens a refused request did not use.
func (b *bucket) give(n float64) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.tokens = min(b.capacity, b.tokens+n)
	b.mu.Unlock()
}

// sub takes back n units counted today (none if the day has turned over).
func (c *dayCounter) sub(n int64, now time.Time) {
	if c == nil || n <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.day == now.UTC().Format("2006-01-02") {
		c.used = max(0, c.used-n)
	}
}

// dayCounter admits up to limit units per UTC day.
type dayCounter struct {
	mu    sync.Mutex
	limit int64
	day   string
	used  int64
}

func newDayCounter(limit int64) *dayCounter {
	if limit <= 0 {
		return nil
	}
	return &dayCounter{limit: limit}
}

// today is what has been counted since midnight UTC.
func (c *dayCounter) today(now time.Time) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.day != now.UTC().Format("2006-01-02") {
		return 0
	}
	return c.used
}

// add counts n units, or refuses and says how long until the day turns over.
// A refused request counts nothing: the sender will resend it.
func (c *dayCounter) add(n int64, now time.Time) (bool, time.Duration) {
	if c == nil {
		return true, 0
	}
	now = now.UTC()
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := now.Format("2006-01-02"); d != c.day {
		c.day, c.used = d, 0
	}
	if c.used+n > c.limit && c.used > 0 {
		// A single request bigger than the whole day's allowance is let through
		// once, on an empty day: refusing it for ever would wedge the sender.
		next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
		return false, next.Sub(now)
	}
	c.used += n
	return true, 0
}

// Reason values for ozy.intake.rejected. A fixed set, in code: nothing a client
// sends becomes a tag.
const (
	ReasonUnauthorized    = "unauthorized"
	ReasonRequests        = "requests"
	ReasonBytes           = "bytes"
	ReasonSpans           = "spans"
	ReasonLogBytesDay     = "log_bytes_day"
	ReasonSeriesPerMetric = "series_per_metric"
	ReasonSeriesTotal     = "series_total"
)

// Reasons lists them, for registering the counters up front.
var Reasons = [...]string{ReasonUnauthorized, ReasonRequests, ReasonBytes, ReasonSpans, ReasonLogBytesDay, ReasonSeriesPerMetric, ReasonSeriesTotal}

// Principal is an authenticated key and its live limiters. The methods that
// charge (Allow, AllowSpans, AllowLogBytes) are safe on a nil Principal, which
// is what a request has when auth is off, and admit everything.
type Principal struct {
	ID   int64
	Name string

	clk      clock.Clock
	requests *bucket
	bytes    *bucket
	spans    *bucket
	logBytes *dayCounter
	series   *seriesTracker
	limits   Limits      // with the defaults applied
	rej      *Rejections // set by the keyring; nil counts nothing
	use      *usage      // likewise
}

// NewPrincipal builds a principal with live limiters, for tests of code that charges one.
func NewPrincipal(id int64, name string, l Limits, clk clock.Clock) *Principal {
	return newPrincipal(id, name, l, clk)
}

func newPrincipal(id int64, name string, l Limits, clk clock.Clock) *Principal {
	now := clk.Now()
	return &Principal{
		ID: id, Name: name, clk: clk, limits: l,
		requests: newBucket(l.RequestsPerSec, 1, now),
		bytes:    newBucket(l.BytesPerSec, wire.MaxBodyBytes, now),
		spans:    newBucket(l.SpansPerSec, wire.MaxSpansPerRequest, now),
		logBytes: newDayCounter(l.LogBytesPerDay),
		series:   newSeriesTracker(l.MaxSeriesPerMetric, l.MaxActiveSeries),
	}
}

// Allow charges one request of size bytes. reason names the limit that refused it.
func (p *Principal) Allow(size int64) (ok bool, reason string, retry time.Duration) {
	if p == nil {
		return true, "", 0
	}
	now := p.clk.Now()
	if ok, w := p.requests.take(1, now); !ok {
		return false, ReasonRequests, w
	}
	if ok, w := p.bytes.take(float64(size), now); !ok {
		p.requests.give(1) // refused: the sender's retry should not pay twice
		return false, ReasonBytes, w
	}
	return true, "", 0
}

// AllowSpans charges n spans.
func (p *Principal) AllowSpans(n int) (bool, time.Duration) {
	if p == nil {
		return true, 0
	}
	ok, w := p.spans.take(float64(n), p.clk.Now())
	if !ok {
		p.refuse(ReasonSpans)
	}
	return ok, w
}

// AllowLogBytes charges n bytes of logs against today's allowance.
func (p *Principal) AllowLogBytes(n int) (bool, time.Duration) {
	if p == nil {
		return true, 0
	}
	ok, w := p.logBytes.add(int64(n), p.clk.Now())
	if !ok {
		p.refuse(ReasonLogBytesDay)
	}
	return ok, w
}
