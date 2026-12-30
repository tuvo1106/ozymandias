package agent

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/aggregator"
	"github.com/tuvo1106/ozymandias/internal/agent/autodiscovery"
	"github.com/tuvo1106/ozymandias/internal/agent/collector"
	"github.com/tuvo1106/ozymandias/internal/agent/collector/docker"
	"github.com/tuvo1106/ozymandias/internal/agent/collector/dockerapi"
	"github.com/tuvo1106/ozymandias/internal/agent/config"
	"github.com/tuvo1106/ozymandias/internal/agent/forwarder"
	"github.com/tuvo1106/ozymandias/internal/agent/statsd"
	"github.com/tuvo1106/ozymandias/internal/agent/tailer"
	"github.com/tuvo1106/ozymandias/internal/buildinfo"
	"github.com/tuvo1106/ozymandias/internal/clock"
	base "github.com/tuvo1106/ozymandias/internal/config"
	"github.com/tuvo1106/ozymandias/internal/httpserve"
	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// Component is how the agent identifies itself in health output and on its self-metrics.
const Component = "agent"

// Options carries the agent's dependencies. Zero values get production defaults.
type Options struct {
	Logger   *slog.Logger          // default: slog.Default()
	Registry *selfmetrics.Registry // default: a new registry
	Clock    clock.Clock           // default: clock.Real()
	// Hostname resolves the OS hostname when the config leaves it empty. Default: os.Hostname.
	Hostname func() (string, error)
	// Collectors run alongside the configured ones — for tests, and for an
	// embedder with a source the config has no section for.
	Collectors []collector.Collector
	// DockerAPI replaces the Docker socket client, for tests. Nil means a
	// client on collectors.docker.socket.
	DockerAPI docker.API
	// LogDockerAPI replaces the Docker client the container log tailer uses, for tests.
	LogDockerAPI tailer.DockerAPI
	// Checks is the check registry. Nil means DefaultChecks().
	Checks collector.Registry
}

// Agent is a configured agent, ready to Run.
type Agent struct {
	cfg      config.Agent
	log      *slog.Logger
	reg      *selfmetrics.Registry
	clock    clock.Clock
	hostname string
	started  time.Time
	handler  http.Handler

	statsd *statsd.Server // nil when statsd is disabled
	// otlp is the OpenTelemetry receiver's listener, nil when it is off.
	otlp        net.Listener
	otlpHandler http.Handler
	sched       *collector.Scheduler
	// watcher follows Docker's event stream; nil when the docker collector
	// is off. dockerClient is closed on shutdown when the agent made it.
	watcher *docker.Watcher
	// discovery starts checks for labelled containers; nil when the docker
	// collector or autodiscovery is off.
	discovery    *autodiscovery.Discovery
	dockerClient *dockerapi.Client
	agg          *aggregator.Aggregator
	fwd          *forwarder.Forwarder
	self         *selfmetrics.Reporter
	logs         *logsRuntime // nil when logs.enabled is false
}

// New resolves the hostname, binds the statsd socket (and the OTLP port) and builds the pipeline
// and HTTP routes. Binding here rather than in Run means a port conflict fails startup with a clear
// error. Call Run to start, or Close to release the socket without running.
func New(cfg config.Agent, opts Options) (*Agent, error) {
	opts.setDefaults()
	host, hostTag, err := base.ResolveHostname(cfg.Hostname, opts.Hostname)
	if err != nil {
		return nil, err
	}
	a := &Agent{cfg: cfg, log: opts.Logger, reg: opts.Registry, clock: opts.Clock, hostname: host, started: opts.Clock.Now()}
	if err := a.build(opts, hostTag); err != nil {
		return nil, errors.Join(err, a.Close())
	}
	return a, nil
}

func (o *Options) setDefaults() {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Registry == nil {
		o.Registry = selfmetrics.NewRegistry()
	}
	if o.Clock == nil {
		o.Clock = clock.Real()
	}
	if o.Hostname == nil {
		o.Hostname = os.Hostname
	}
	if o.Checks == nil {
		o.Checks = DefaultChecks()
	}
}

// statsdKinds maps statsd types to aggregation kinds. Timing is a histogram of milliseconds.
var statsdKinds = [...]aggregator.Kind{
	statsd.Counter:      aggregator.Counter,
	statsd.Gauge:        aggregator.Gauge,
	statsd.Set:          aggregator.Set,
	statsd.Histogram:    aggregator.Histogram,
	statsd.Timing:       aggregator.Histogram,
	statsd.Distribution: aggregator.Distribution,
}

// fromStatsd copies a parsed line out of the statsd server's pooled buffer
// into an aggregator sample. This is where the zero-copy parse ends: the
// strings allocated here are what the aggregator may keep.
func (a *Agent) fromStatsd(m *statsd.Message, now time.Time) {
	s := aggregator.Sample{
		Name:       string(m.Name),
		Kind:       statsdKinds[m.Type],
		Value:      m.Value,
		SampleRate: m.SampleRate,
		Timestamp:  m.Timestamp,
	}
	if m.Type == statsd.Set {
		s.SetMember = string(m.SetMember)
	}
	if len(m.Tags) > 0 {
		s.Tags = make([]string, 0, 8)
		m.EachTag(func(t []byte) { s.Tags = append(s.Tags, string(t)) })
	}
	a.agg.Add(s, now)
}

// fromDockerEvent records a container exit or lifetime in the aggregator,
// which adds the host and global tags as it does for statsd samples.
func (a *Agent) fromDockerEvent(s docker.Sample) {
	kind := aggregator.Counter
	if s.Kind == docker.DistributionSample {
		kind = aggregator.Distribution
	}
	a.agg.Add(aggregator.Sample{Name: s.Name, Kind: kind, Value: s.Value, Tags: s.Tags}, a.clock.Now())
}

// flush hands one aggregator flush and the agent's own metrics to the forwarder.
func (a *Agent) flush(series []wire.Series, sketches []wire.SketchSeries) {
	a.fwd.Submit(append(series, a.self.Collect(a.clock.Now())...))
	if len(sketches) > 0 {
		a.fwd.SubmitSketches(sketches)
	}
}

// Hostname returns the value of the host tag this agent applies.
func (a *Agent) Hostname() string { return a.hostname }

// Handler returns the agent's HTTP handler, for in-process tests.
func (a *Agent) Handler() http.Handler { return a.handler }

// StatsdAddr returns the bound statsd address, or nil when disabled.
func (a *Agent) StatsdAddr() net.Addr {
	if a.statsd == nil {
		return nil
	}
	return a.statsd.Addr()
}

// OTLPAddr returns the OpenTelemetry receiver's bound address, or nil when it is off.
func (a *Agent) OTLPAddr() net.Addr {
	if a.otlp == nil {
		return nil
	}
	return a.otlp.Addr()
}

// Close releases the sockets and the disk buffer of an agent that will not Run.
func (a *Agent) Close() error {
	var errs []error
	if a.statsd != nil {
		errs = append(errs, a.statsd.Close())
	}
	if a.otlp != nil {
		errs = append(errs, a.otlp.Close())
	}
	errs = append(errs, a.fwd.Close())
	return errors.Join(errs...)
}

// Run serves until ctx is cancelled, then shuts down in pipeline order: stop accepting, flush every
// open bucket that has begun (ADR-0029), and make one last delivery attempt. A collector stuck in a
// syscall is abandoned after 2s.
func (a *Agent) Run(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		var err error
		if ln, err = httpserve.Listen(a.cfg.HTTP.Addr); err != nil {
			_ = a.Close()
			return err
		}
	}
	srv := &http.Server{
		Handler:           a.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(a.log.Handler(), slog.LevelWarn),
	}
	a.log.Info("listening", "component", Component, "addr", ln.Addr().String(),
		"version", buildinfo.Version, "hostname", a.hostname, "intake_url", a.cfg.Intake.URL)

	a.fwd.Start()
	aggCtx, stopAgg := context.WithCancel(context.Background())
	aggDone := make(chan struct{})
	go func() { a.agg.Run(aggCtx, a.flush); close(aggDone) }()

	var wg sync.WaitGroup
	var statsdErr error
	inputs, stopInputs := context.WithCancel(context.Background())
	if a.statsd != nil {
		wg.Go(func() { statsdErr = a.statsd.Run(inputs) })
	}
	// With the HTTP drain, not after it, so that a stuck collector does not extend the stop grace
	// period.
	collectors, stopCollectors := context.WithCancel(ctx)
	defer stopCollectors()
	wg.Go(func() { a.sched.Run(collectors) })
	if a.discovery != nil {
		wg.Go(func() { a.discovery.Run(collectors) })
	}
	if a.watcher != nil {
		wg.Go(func() { a.watcher.Run(inputs) })
	}
	a.logs.run(collectors, func(f func()) { wg.Go(f) })

	if a.otlp != nil {
		otlpSrv := &http.Server{Handler: a.otlpHandler, ReadHeaderTimeout: 10 * time.Second, ErrorLog: srv.ErrorLog}
		wg.Go(func() {
			if err := httpserve.Serve(collectors, otlpSrv, a.otlp, a.cfg.HTTP.ShutdownTimeout); err != nil {
				a.log.Error("otlp: the OpenTelemetry receiver stopped", "err", err)
			}
		})
	}

	err := httpserve.Serve(ctx, srv, ln, a.cfg.HTTP.ShutdownTimeout)

	stopCollectors()
	stopInputs()
	wg.Wait()
	stopAgg()
	<-aggDone
	if n := a.agg.HeldBack(); n > 0 {
		a.log.Info("final flush held back buckets that had not begun (ADR-0029): their samples are lost",
			"buckets", n)
	}
	if a.dockerClient != nil {
		a.dockerClient.Close()
	}
	fctx, cancel := context.WithTimeout(context.Background(), a.cfg.Forwarder.ShutdownTimeout)
	defer cancel()
	if ferr := a.fwd.Shutdown(fctx); ferr != nil {
		a.log.Warn("forwarder: undelivered data at shutdown", "err", ferr)
	}
	if statsdErr != nil && !errors.Is(statsdErr, net.ErrClosed) {
		a.log.Warn("statsd: closing", "err", statsdErr)
	}
	a.log.Info("stopped", "component", Component, "err", err)
	return err
}
