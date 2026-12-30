package auth

import (
	"fmt"
	"hash/fnv"
	"sync"
	"time"
)

// activeWindow is how long a series counts against a key after it was last sent, so that a
// rotated tag does not hold the key to its old series.
const activeWindow = time.Hour

// hardSeriesCap bounds the tracker's memory when a key has a per-metric limit and no total: a
// sender could name any number of metrics.
const hardSeriesCap = 1_000_000

// seriesTracker is the set of series one key has sent within activeWindow, enforced at intake
// so that the sender hears of it in both modes (ADR-0062).
//
// It is process memory: after a restart a key at its limit can be admitted one more set.
type seriesTracker struct {
	perMetric int // 0: no per-metric limit
	total     int // never 0: the key's limit or hardSeriesCap

	mu        sync.Mutex
	seen      map[uint64]seriesEntry
	count     map[string]int // active series per metric
	lastSweep time.Time
}

type seriesEntry struct {
	metric string
	at     time.Time
}

func newSeriesTracker(perMetric, total int) *seriesTracker {
	if perMetric <= 0 && total <= 0 {
		return nil
	}
	if total <= 0 {
		total = hardSeriesCap
	}
	return &seriesTracker{perMetric: max(perMetric, 0), total: total, seen: map[uint64]seriesEntry{}, count: map[string]int{}}
}

func seriesHash(metric string, tags []string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(metric))
	for _, t := range tags {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(t))
	}
	return h.Sum64()
}

// admit says whether the key may send this series now, and refreshes it if it may. A
// series already active is always admitted: the limit is on how many there are, and a
// series that is already counted does not make there be more.
func (t *seriesTracker) admit(metric string, tags []string, now time.Time) (ok bool, reason, why string) {
	if t == nil {
		return true, "", ""
	}
	id := seriesHash(metric, tags)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweepLocked(now, activeWindow/4)
	if e, hit := t.seen[id]; hit {
		e.at = now
		t.seen[id] = e
		return true, "", ""
	}
	if t.perMetric > 0 && t.count[metric] >= t.perMetric || len(t.seen) >= t.total {
		// Expired series must not cause a refusal. At most once a minute, or a flood sweeps the set
		// each time.
		t.sweepLocked(now, time.Minute)
	}
	if t.perMetric > 0 && t.count[metric] >= t.perMetric {
		return false, ReasonSeriesPerMetric,
			fmt.Sprintf("this key already has %d active series for this metric, its limit; a tag is probably unbounded", t.perMetric)
	}
	if len(t.seen) >= t.total {
		return false, ReasonSeriesTotal, fmt.Sprintf("this key already has %d active series, its limit", t.total)
	}
	t.seen[id] = seriesEntry{metric: metric, at: now}
	t.count[metric]++
	return true, "", ""
}

// sweepLocked forgets series not sent within activeWindow, if the last pass was at least
// `every` ago. A pass costs one walk over at most `total` entries, under the lock.
func (t *seriesTracker) sweepLocked(now time.Time, every time.Duration) {
	if now.Sub(t.lastSweep) < every {
		return
	}
	t.lastSweep = now
	for id, e := range t.seen {
		if now.Sub(e.at) >= activeWindow {
			delete(t.seen, id)
			if t.count[e.metric]--; t.count[e.metric] <= 0 {
				delete(t.count, e.metric)
			}
		}
	}
}

// active is how many series the key has sent within the window. The sweep that makes it
// exact runs at most once a minute, so asking often costs nothing.
func (t *seriesTracker) active(now time.Time) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweepLocked(now, time.Minute)
	return len(t.seen)
}

// AdmitSeries decides whether this key may send a series, counting a refusal under
// ozy.intake.rejected{reason}. why is the message for the sender. Safe on a nil
// Principal (auth off), which admits everything.
func (p *Principal) AdmitSeries(metric string, tags []string) (ok bool, why string) {
	if p == nil {
		return true, ""
	}
	ok, reason, why := p.series.admit(metric, tags, p.clk.Now())
	if !ok {
		p.refuse(reason)
	}
	return ok, why
}

// forget gives back the slot of a series that was admitted and then turned out not to be
// stored (a type conflict found after the limit check).
func (t *seriesTracker) forget(metric string, tags []string) {
	if t == nil {
		return
	}
	id := seriesHash(metric, tags)
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.seen[id]; ok {
		delete(t.seen, id)
		if t.count[e.metric]--; t.count[e.metric] <= 0 {
			delete(t.count, e.metric)
		}
	}
}

// ForgetSeries undoes an AdmitSeries for a series that was then refused for another reason.
// Safe on a nil Principal.
func (p *Principal) ForgetSeries(metric string, tags []string) {
	if p != nil {
		p.series.forget(metric, tags)
	}
}
