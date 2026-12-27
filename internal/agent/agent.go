package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/aggregator"
	"github.com/tuvo1106/ozymandias/internal/agent/autodiscovery"
	"github.com/tuvo1106/ozymandias/internal/agent/collector"
	"github.com/tuvo1106/ozymandias/internal/agent/collector/docker"
	"github.com/tuvo1106/ozymandias/internal/agent/collector/dockerapi"
	hostcoll "github.com/tuvo1106/ozymandias/internal/agent/collector/host"
	"github.com/tuvo1106/ozymandias/internal/agent/concentrator"
	"github.com/tuvo1106/ozymandias/internal/agent/config"
	"github.com/tuvo1106/ozymandias/internal/agent/forwarder"
	"github.com/tuvo1106/ozymandias/internal/agent/otlp"
	"github.com/tuvo1106/ozymandias/internal/agent/sampler"
	"github.com/tuvo1106/ozymandias/internal/agent/statsd"
	"github.com/tuvo1106/ozymandias/internal/agent/tailer"
	"github.com/tuvo1106/ozymandias/internal/agent/tracerecv"
	"github.com/tuvo1106/ozymandias/internal/buildinfo"
	"github.com/tuvo1106/ozymandias/internal/clock"
	base "github.com/tuvo1106/ozymandias/internal/config"
	"github.com/tuvo1106/ozymandias/internal/httpserve"
	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

// Component is how the agent identifies itself in health output and on its
// self-metrics.
const Component = "agent"

// Options carries the agent's dependencies. Zero values get production
// defaults.
type Options struct {
	Logger   *slog.Logger          // default: slog.Default()
	Registry *selfmetrics.Registry // default: a new registry
	Clock    clock.Clock           // default: clock.Real()
	// Hostname resolves the OS hostname when the config leaves it empty.
	// Default: os.Hostname.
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

// New resolves the hostname, binds the statsd socket (and the OTLP port) and builds the
// pipeline and HTTP routes. Binding here rather than in Run means a port
// conflict fails startup with a clear error. Call Run to start, or Close to
// release the socket without running.
func New(cfg config.Agent, opts Options) (*Agent, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Registry == nil {
		opts.Registry = selfmetrics.NewRegistry()
	}
	if opts.Clock == nil {
		opts.Clock = clock.Real()
	}
	if opts.Hostname == nil {
		opts.Hostname = os.Hostname
	}
	host, hostTag, err := base.ResolveHostname(cfg.Hostname, opts.Hostname)
	if err != nil {
		return nil, err
	}
	a := &Agent{cfg: cfg, log: opts.Logger, reg: opts.Registry, clock: opts.Clock, hostname: host, started: opts.Clock.Now()}

	a.reg.Gauge("ozy.build.info", "component:"+Component, "version:"+buildinfo.Version).Set(1)
	a.reg.GaugeFunc("ozy.process.uptime_seconds", func() float64 {
		return a.clock.Now().Sub(a.started).Seconds()
	}, "component:"+Component)

	a.agg = aggregator.New(aggregator.Options{
		Started:             a.started,
		Clock:               a.clock,
		Registry:            a.reg,
		HostTag:             hostTag,
		Tags:                cfg.Tags,
		FlushInterval:       cfg.Aggregator.FlushInterval,
		ContextExpiry:       cfg.Aggregator.ContextExpiry,
		HistogramMaxSamples: cfg.Aggregator.HistogramMaxSamples,
	})
	a.fwd = forwarder.New(forwarder.Options{
		URL:           strings.TrimSuffix(cfg.Intake.URL, "/"),
		Timeout:       cfg.Forwarder.Timeout,
		MaxQueueBytes: cfg.Forwarder.MaxQueueBytes,
		BufferDir:     cfg.Forwarder.BufferPath,
		MaxDiskBytes:  cfg.Forwarder.MaxDiskBytes,
		Hostname:      host,
		Version:       buildinfo.Version,
		Key:           a.intakeKey(),
		Clock:         a.clock,
		Registry:      a.reg,
		Logger:        a.log,
	})
	a.self = selfmetrics.NewReporter(a.reg, cfg.Aggregator.FlushInterval, hostTag)
	a.self.NotBefore(a.started)
	selfmetrics.RegisterRuntime(a.reg, "component:"+Component)

	collectors := slices.Clone(opts.Collectors)
	if h := cfg.Collectors.Host; h.Enabled {
		// New does not require that Validate ran, so a bad pattern is an
		// error here too, not a panic.
		exclude, err := h.Excludes()
		if err != nil {
			return nil, err
		}
		collectors = append(collectors, hostcoll.New(hostcoll.Options{Interval: h.Interval, ExcludeInterfaces: exclude, Clock: a.clock}))
	}
	var (
		dockerAPI      docker.API
		dockerRewrites []docker.Rewrite
		nameCap        *docker.NameCap
	)
	if d := cfg.Collectors.Docker; d.Enabled {
		rewrites, err := d.Rewrites()
		if err != nil {
			return nil, err
		}
		api := opts.DockerAPI
		if api == nil {
			a.dockerClient = dockerapi.New(dockerapi.Options{Socket: d.Socket, MaxIdleConns: d.MaxConcurrency})
			api = a.dockerClient
		}
		folded := a.reg.Counter("ozy.agent.docker.container_names_folded")
		nameCap = docker.NewNameCap(d.MaxContainerNames, folded.Inc)
		dc := docker.New(docker.Options{
			API: api, Interval: d.Interval, MaxConcurrency: d.MaxConcurrency, Rewrites: rewrites, NameCap: nameCap,
		})
		collectors = append(collectors, dc)
		a.watcher = docker.NewWatcher(docker.WatcherOptions{
			API: api, Sink: a.fromDockerEvent, Rewrites: rewrites, NameCap: nameCap, OnStart: dc.ContainerStarted,
			Clock: a.clock, Registry: a.reg, Logger: a.log,
		})
		dockerAPI, dockerRewrites = api, rewrites
	}
	if err := a.setupLogs(opts); err != nil {
		return nil, err
	}
	checks := opts.Checks
	if checks == nil {
		checks = DefaultChecks()
	}
	configured, err := checks.Configured(cfg.Collectors.Instances(), a.clock, a.log)
	if err != nil {
		return nil, fmt.Errorf("collectors.checks: %w", err)
	}
	collectors = append(collectors, configured...)
	// Straight to the forwarder: collector output is one value per series
	// per run already, which is what the aggregator would have produced.
	a.sched = collector.New(collector.Options{
		Collectors: collectors,
		Interval:   cfg.Collectors.Interval,
		Timeout:    cfg.Collectors.Timeout,
		Sink:       a.fwd.Submit,
		SketchSink: a.fwd.SubmitSketches,
		HostTag:    hostTag,
		Tags:       cfg.Tags,
		Clock:      a.clock,
		Registry:   a.reg,
		Logger:     a.log,
	})
	if dockerAPI != nil && cfg.Collectors.Docker.Autodiscovery {
		var reserved []string
		for _, c := range collectors {
			reserved = append(reserved, c.Name())
		}
		a.discovery = autodiscovery.New(autodiscovery.Options{
			Reserved: reserved,
			API:      dockerAPI, Checks: checks, Scheduler: a.sched, Rewrites: dockerRewrites, NameCap: nameCap,
			Network: cfg.Collectors.Docker.AutodiscoveryNetwork,
			Clock:   a.clock, Logger: a.log, Registry: a.reg,
		})
	}

	if cfg.Statsd.Enabled {
		s, err := statsd.Listen(statsd.Options{
			Addr:       cfg.Statsd.Addr,
			ReadBuffer: cfg.Statsd.ReadBuffer,
			Readers:    cfg.Statsd.Readers,
			Workers:    cfg.Statsd.Workers,
			QueueSize:  cfg.Statsd.QueueSize,
			Sink:       a.fromStatsd,
			Clock:      a.clock,
			Registry:   a.reg,
			Logger:     a.log,
		})
		if err != nil {
			return nil, err
		}
		a.statsd = s
	}

	mux := http.NewServeMux()
	mux.Handle("GET /healthz", httpserve.Health(Component, a.started, a.clock.Now, func() map[string]any {
		extra := map[string]any{"hostname": a.hostname, "intake_url": a.cfg.Intake.URL}
		if a.statsd != nil {
			extra["statsd_addr"] = a.statsd.Addr().String()
		}
		if a.otlp != nil {
			extra["otlp_addr"] = a.otlp.Addr().String()
		}
		return extra
	}))
	mux.Handle("GET /debug/vars", a.reg.Handler())
	if cfg.Traces.Enabled {
		env := ""
		for _, t := range cfg.Tags {
			if k, v := wire.SplitTag(t); k == "env" {
				env = v
			}
		}
		// Statistics first, samplers second: see package concentrator.
		receiver := tracerecv.New(tracerecv.Options{
			Observer: concentrator.New(concentrator.Options{Sink: a.agg, Env: env, MaxResources: cfg.Traces.MaxResourcesPerService, Registry: a.reg, Clock: a.clock}),
			Decider: sampler.New(sampler.Options{TargetTPS: cfg.Traces.MaxTracesPerSecond, ErrorTPS: cfg.Traces.ErrorTracesPerSecond,
				RareTPS: cfg.Traces.RareTracesPerSecond, Env: env, Registry: a.reg}),
			Sink: a.fwd, Env: env, Host: host, MaxBody: cfg.Traces.MaxBodyBytes, Clock: a.clock, Registry: a.reg, Logger: a.log,
		})
		mux.Handle("POST /v1/traces", receiver)
		if err := a.setupOTLP(receiver); err != nil {
			_ = a.Close()
			return nil, err
		}
	}
	a.handler = httpserve.Instrument(a.reg, Component, mux)
	return a, nil
}

// setupOTLP binds the OpenTelemetry receiver, when it is on. Its spans go through
// the native trace receiver's pipeline.
func (a *Agent) setupOTLP(spans *tracerecv.Handler) error {
	if !a.cfg.OTLP.Enabled {
		return nil
	}
	h, err := otlp.New(otlp.Options{
		Spans: spans, Logs: a.newLogSink(), Metrics: a.agg, Host: a.hostname, Tags: a.cfg.Tags,
		MaxBody: a.cfg.Traces.MaxBodyBytes, Clock: a.clock, Registry: a.reg, Logger: a.log,
	})
	if err != nil {
		return fmt.Errorf("otlp: %w", err)
	}
	if a.otlp, err = httpserve.Listen(a.cfg.OTLP.Addr); err != nil {
		return fmt.Errorf("otlp: %w", err)
	}
	a.otlpHandler = httpserve.Instrument(a.reg, Component, h)
	return nil
}

// statsdKinds maps statsd types to aggregation kinds. Timing is a histogram
// of milliseconds.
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

// flush hands one aggregator flush, plus the agent's own metrics, to the
// forwarder.
//
// The self-metrics ride with the series rather than being reported
// separately, so an agent whose only traffic is distributions still says it
// is alive on the same cadence as one whose traffic is counters.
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

// Close releases the sockets of an agent that will not Run.
func (a *Agent) Close() error {
	var errs []error
	if a.statsd != nil {
		errs = append(errs, a.statsd.Close())
	}
	if a.otlp != nil {
		errs = append(errs, a.otlp.Close())
	}
	return errors.Join(errs...)
}

// Run serves until ctx is cancelled, then shuts down in pipeline order so
// nothing received is lost on the way out:
//
//  1. stop accepting: collectors stop at once (a run in progress is
//     cancelled and what it had read is still sent; one stuck in a syscall
//     is abandoned after 2s), HTTP drains within http.shutdown_timeout, and
//     the statsd socket closes after its queue is parsed;
//  2. the aggregator does a final flush of every open bucket that has
//     begun (ADR-0029);
//  3. the forwarder makes one last delivery attempt within
//     forwarder.shutdown_timeout.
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
	// Collectors stop at SIGTERM itself, in parallel with the HTTP drain,
	// not after it: they are reads, nothing is waiting on them, and their
	// bounded wait for a stuck one (collector.DefaultShutdownTimeout) then
	// overlaps the drain instead of adding to the stop grace period. Their
	// context is also cancelled when Serve returns for any other reason (the
	// listener failed), or the agent would wait for them forever. The event
	// watcher feeds the aggregator, so it runs until the inputs stop and a
	// container that dies during the drain is still in the final flush.
	collectors, stopCollectors := context.WithCancel(ctx)
	defer stopCollectors()
	wg.Go(func() { a.sched.Run(collectors) })
	if a.discovery != nil {
		wg.Go(func() { a.discovery.Run(collectors) })
	}
	if a.watcher != nil {
		wg.Go(func() { a.watcher.Run(inputs) })
	}
	// Log tailers stop with the collectors: they read, and on the way out deliver
	// what is pending. They send to ozyd themselves, not through the forwarder.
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
		// Logged, not returned: data lost because ozyd is down at
		// shutdown is worth a warning, but the agent itself did its job and
		// should exit 0.
		a.log.Warn("forwarder: undelivered data at shutdown", "err", ferr)
	}
	if statsdErr != nil && !errors.Is(statsdErr, net.ErrClosed) {
		a.log.Warn("statsd: closing", "err", statsdErr)
	}
	a.log.Info("stopped", "component", Component, "err", err)
	return err
}
