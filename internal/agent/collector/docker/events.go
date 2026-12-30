package docker

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/collector/dockerapi"
	"github.com/tuvo1106/ozymandias/internal/clock"
	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
)

// SampleKind says how the aggregator is to treat an event-driven sample.
type SampleKind int

const (
	// CountSample adds Value to a count for the interval.
	CountSample SampleKind = iota
	// DistributionSample adds Value to a distribution (a sketch), so
	// percentiles come out at query time.
	DistributionSample
)

// Sample is one event-driven measurement. Events arrive one at a time and
// at any moment, which is what the statsd aggregator is built for — many
// samples per interval, bucketed — so the watcher hands samples to it
// rather than to the scheduler, whose collectors produce one value per
// series per run.
type Sample struct {
	Name  string
	Kind  SampleKind
	Value float64
	Tags  []string
}

// WatcherOptions configures a [Watcher].
type WatcherOptions struct {
	API      API
	Sink     func(Sample)
	Rewrites []Rewrite
	NameCap  *NameCap // shared with the Collector, so both halves agree on a name
	// OnStart, if set, is called with each started container's id: the
	// collector forgets its cached start time (Collector.ContainerStarted).
	OnStart  func(id string)
	Clock    clock.Clock           // default clock.Real()
	Registry *selfmetrics.Registry // default: a new registry
	Logger   *slog.Logger          // default slog.Default()
}

// Watcher follows the daemon's event stream for what polling misses: a
// container that lives for two seconds starts and dies between two 15s
// polls and is never listed, but its start and die are in the stream. On
// each die it reports
//
//   - container.exits, a count tagged exit_code and oom_killed, and
//   - container.lifetime, a distribution of seconds from start to die,
//     when the start was seen (or can be inspected).
type Watcher struct {
	api   API
	sink  func(Sample)
	tag   tagger
	clock clock.Clock
	log   *slog.Logger

	onStart                     func(id string)
	reconnects, events, skipped *selfmetrics.Counter

	// started and oom are keyed by container id and emptied on die; a
	// container whose die was missed (the agent was down) is forgotten
	// after maxTracked.
	started map[string]time.Time
	oom     map[string]bool
	last    dockerapi.Event // the newest event seen, by time: where a resume starts
	// atLast holds every event seen at last's time (action and container):
	// since is inclusive, so a resume delivers them all again, and several
	// can share a time — a daemon that sends only whole seconds, or a burst.
	atLast map[string]bool
	// began is when the first connection was attempted: the resume point
	// until an event has been seen, so a disconnect before the first event
	// still replays what happened meanwhile.
	began time.Time
}

// maxTracked bounds the started map against dies that never arrive.
const maxTracked = 10_000

// evictOldest forgets the older half of the tracked starts: the entries a
// missed die left behind are old, and the containers still running that
// lose their entry are the long-lived ones, whose die falls back to
// inspect. Clearing everything instead would also forget the churn of
// short-lived containers running now, whose --rm dies inspect cannot
// answer.
//
// The cut is by count, not by time, so it frees half even when many starts
// share one timestamp (a daemon that sends whole seconds, a burst).
func (w *Watcher) evictOldest() {
	ids := slices.Collect(maps.Keys(w.started))
	slices.SortFunc(ids, func(a, b string) int { return w.started[a].Compare(w.started[b]) })
	for _, id := range ids[:len(ids)/2] {
		delete(w.started, id)
		delete(w.oom, id)
	}
}

// NewWatcher returns a Watcher. Call Run to start it.
func NewWatcher(opts WatcherOptions) *Watcher {
	if opts.Clock == nil {
		opts.Clock = clock.Real()
	}
	if opts.Registry == nil {
		opts.Registry = selfmetrics.NewRegistry()
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Watcher{
		api: opts.API, sink: opts.Sink, tag: tagger{rewrites: opts.Rewrites, cap: opts.NameCap},
		clock: opts.Clock, log: opts.Logger.With("component", "collector", "collector", "docker-events"),
		reconnects: opts.Registry.Counter("ozy.agent.docker.events_reconnects"),
		events:     opts.Registry.Counter("ozy.agent.docker.events"),
		skipped:    opts.Registry.Counter("ozy.agent.docker.events_skipped"),
		onStart:    opts.OnStart,
		started:    map[string]time.Time{}, oom: map[string]bool{}, atLast: map[string]bool{},
	}
}

// Backoff bounds for reconnecting to the event stream.
const (
	minBackoff = time.Second
	maxBackoff = 30 * time.Second
)

// Run follows the stream until ctx is cancelled, reconnecting with backoff
// when it ends. A reconnect asks for events since the last one seen, so a
// dropped connection loses nothing the daemon still remembers; the events
// the resume replays are recognised and skipped.
//
// The daemon being unreachable (not running, socket not mounted) is logged
// once, not on every retry, like a failing collector.
func (w *Watcher) Run(ctx context.Context) {
	backoff := minBackoff
	var lastErr string
	for {
		connected := w.clock.Now()
		// On the daemon's clock: the agent's may be skewed, and would replay or skip events.
		var since time.Time
		switch {
		case w.last.Action != "":
			since = w.last.At()
		case !w.began.IsZero():
			since = w.began
		default:
			if t, err := w.api.Now(ctx); err == nil {
				// Date is truncated to the second; resuming from it could replay a die already
				// counted.
				w.began = t.Add(time.Second)
			}
		}
		err := w.api.Events(ctx, since, func(ev dockerapi.Event) error { return w.handle(ctx, ev) }, w.skip)
		if ctx.Err() != nil {
			return
		}
		w.reconnects.Inc()
		if err != nil && err.Error() != lastErr && !errors.Is(err, dockerapi.ErrStreamClosed) {
			w.log.Warn("docker event stream failed; retrying", "error", err)
			lastErr = err.Error()
		}
		if w.clock.Now().Sub(connected) > maxBackoff {
			backoff = minBackoff
			lastErr = ""
		}
		t := w.clock.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C():
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// replayOf reports whether ev is one a resume delivers again (since is
// inclusive, so everything at the resume time comes back), and otherwise
// records it as seen.
//
// The resume point is the newest event by time, not the last delivered:
// the daemon stamps an event before it publishes it, so concurrent events
// (compose stopping several containers) can arrive out of order. An older
// event is counted and leaves the resume point alone — a resume from the
// newest time cannot deliver it again.
func (w *Watcher) replayOf(ev dockerapi.Event) bool {
	k := ev.Action + "\x00" + ev.Actor.ID
	switch {
	case w.last.Action != "" && ev.At().Before(w.last.At()):
		return false
	case w.last.Action != "" && ev.At().Equal(w.last.At()):
		if w.atLast[k] {
			return true
		}
	default:
		clear(w.atLast)
		w.last = ev
	}
	w.atLast[k] = true
	return false
}

// skip counts an event line the client could not decode and skipped.
func (w *Watcher) skip(err error) {
	w.skipped.Inc()
	w.log.Debug("skipped an undecodable docker event", "error", err)
}

func (w *Watcher) handle(ctx context.Context, ev dockerapi.Event) error {
	if w.replayOf(ev) {
		return nil
	}
	w.events.Inc()
	id := ev.Actor.ID
	switch ev.Action {
	case "start":
		if len(w.started) >= maxTracked {
			w.evictOldest()
		}
		w.started[id] = ev.At()
		if w.onStart != nil {
			w.onStart(id)
		}
	case "oom":
		// Bounded: an oom's die may never arrive.
		if len(w.oom) >= maxTracked {
			clear(w.oom)
		}
		w.oom[id] = true
	case "die":
		w.died(ctx, ev)
	}
	return nil
}

// died reports one container's exit. Its tags come from the event, which
// carries the container's name, image and labels as attributes — the
// container itself may already be gone (--rm).
func (w *Watcher) died(ctx context.Context, ev dockerapi.Event) {
	id := ev.Actor.ID
	attrs := ev.Actor.Attributes
	tags := w.tag.tags(attrs["name"], id, attrs["image"], attrs)
	code := "unknown"
	if n, ok := ev.ExitCode(); ok {
		code = strconv.Itoa(n)
	}
	// An inspect holds the stream, so the daemon is asked only when the start was not seen on it.
	oom := w.oom[id]
	start, seen := w.started[id]
	if !seen {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		j, err := w.api.Inspect(ctx, id)
		cancel()
		if err == nil {
			oom = oom || j.State.OOMKilled
			if !j.State.StartedAt.IsZero() {
				start, seen = j.State.StartedAt, true
			}
		}
	}
	delete(w.started, id)
	delete(w.oom, id)

	w.sink(Sample{
		Name: "container.exits", Kind: CountSample, Value: 1,
		Tags: append(tags, "exit_code:"+code, "oom_killed:"+strconv.FormatBool(oom)),
	})
	if seen {
		if d := ev.At().Sub(start); d >= 0 {
			w.sink(Sample{Name: "container.lifetime", Kind: DistributionSample, Value: d.Seconds(), Tags: tags})
		}
	}
}
