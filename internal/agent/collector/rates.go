package collector

import (
	"math"
	"time"
)

// Rates turns readings of cumulative counters into per-second rates. Not safe for concurrent use.
//
// A first reading gives no rate, since 0 would draw a false dip. Nor does one that fell: the
// counter was reset, and what happened since is unknowable. [Rates.Prune] forgets keys that are
// gone.
type Rates struct {
	last  map[string]reading
	swept time.Time // the previous Sweep
}

type reading struct {
	value float64
	at    time.Time
}

// NewRates returns an empty tracker.
func NewRates() *Rates { return &Rates{last: map[string]reading{}} }

// Observe records value for key at the time it was read, and returns the per-second rate since the
// previous reading of key. ok is false when there is no usable previous reading: the first time a
// key is seen, after a reset, when no time has passed, or when either value is not finite.
func (r *Rates) Observe(key string, value float64, at time.Time) (rate float64, ok bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		// A stored NaN would lose the next interval too.
		delete(r.last, key)
		return 0, false
	}
	prev, seen := r.last[key]
	r.last[key] = reading{value: value, at: at}
	if !seen {
		return 0, false
	}
	dt := at.Sub(prev.at).Seconds()
	if dt <= 0 || value < prev.value {
		return 0, false
	}
	return (value - prev.value) / dt, true
}

// Change returns the signed difference from the previous reading, for a value sent as "this
// interval's change". It applies no reset rule: a sum of negative observations may simply fall, so
// the caller decides. ok is false for a first or non-finite reading. Use a key with Observe or
// Change, not both.
func (r *Rates) Change(key string, value float64, at time.Time) (diff float64, ok bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		delete(r.last, key)
		return 0, false
	}
	prev, seen := r.last[key]
	r.last[key] = reading{value: value, at: at}
	if !seen {
		return 0, false
	}
	return value - prev.value, true
}

// Prune forgets every key last observed before cutoff. Collectors call it after each run with a
// cutoff of a few intervals ago, so a key that misses one run (a slow read) keeps its history but
// one that is gone for good does not accumulate.
func (r *Rates) Prune(cutoff time.Time) {
	for k, v := range r.last {
		if v.at.Before(cutoff) {
			delete(r.last, k)
		}
	}
}

// Forget drops every key for which drop returns true: for a collector that knows exactly which keys
// are gone (a container that left the list, one restarted in place whose counters began again)
// rather than inferring it from time, which [Rates.Prune] does on the readings' own clock.
func (r *Rates) Forget(drop func(key string) bool) {
	for k := range r.last {
		if drop(k) {
			delete(r.last, k)
		}
	}
}

// ForgetAfter is how long [Rates.Sweep] keeps a key that stopped appearing, at the least. Long
// enough to survive a few failed runs, short enough that a laptop's churn of tunnels and USB disks,
// or a host's churn of containers, does not accumulate.
const ForgetAfter = 5 * time.Minute

// Sweep is [Rates.Prune], called once per run at its start time. It forgets keys unseen for
// ForgetAfter, or for three gaps between runs if that is longer, and returns the cutoff, for a
// collector with per-series state of its own.
func (r *Rates) Sweep(now time.Time) (cutoff time.Time) {
	keep := ForgetAfter
	if !r.swept.IsZero() {
		keep = max(keep, 3*now.Sub(r.swept))
	}
	r.swept = now
	cutoff = now.Add(-keep)
	r.Prune(cutoff)
	return cutoff
}

// Len returns the number of keys being tracked.
func (r *Rates) Len() int { return len(r.last) }

// Has reports whether key has a reading: whether the next Observe of it
// updates state rather than adding it.
func (r *Rates) Has(key string) bool {
	_, ok := r.last[key]
	return ok
}
