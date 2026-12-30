package agent

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/tuvo1106/ozymandias/internal/agent/aggregator"
	"github.com/tuvo1106/ozymandias/internal/agent/autodiscovery"
	"github.com/tuvo1106/ozymandias/internal/agent/collector"
	"github.com/tuvo1106/ozymandias/internal/agent/collector/docker"
	"github.com/tuvo1106/ozymandias/internal/agent/collector/dockerapi"
	hostcoll "github.com/tuvo1106/ozymandias/internal/agent/collector/host"
	"github.com/tuvo1106/ozymandias/internal/agent/concentrator"
	"github.com/tuvo1106/ozymandias/internal/agent/forwarder"
	"github.com/tuvo1106/ozymandias/internal/agent/otlp"
	"github.com/tuvo1106/ozymandias/internal/agent/sampler"
	"github.com/tuvo1106/ozymandias/internal/agent/statsd"
	"github.com/tuvo1106/ozymandias/internal/agent/tracerecv"
	"github.com/tuvo1106/ozymandias/internal/buildinfo"
	"github.com/tuvo1106/ozymandias/internal/httpserve"
	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

func (a *Agent) build(opts Options, hostTag string) error {
	a.setupPipeline(hostTag)
	if err := a.setupCollectors(opts, hostTag); err != nil {
		return err
	}
	if err := a.setupStatsd(); err != nil {
		return err
	}
	return a.setupHTTP()
}

// setupPipeline builds what every input feeds: the aggregator, the forwarder and the self-metrics.
func (a *Agent) setupPipeline(hostTag string) {
	a.reg.Gauge("ozy.build.info", "component:"+Component, "version:"+buildinfo.Version).Set(1)
	a.reg.GaugeFunc("ozy.process.uptime_seconds", func() float64 {
		return a.clock.Now().Sub(a.started).Seconds()
	}, "component:"+Component)
	selfmetrics.RegisterRuntime(a.reg, "component:"+Component)

	a.agg = aggregator.New(aggregator.Options{
		Started:             a.started,
		Clock:               a.clock,
		Registry:            a.reg,
		HostTag:             hostTag,
		Tags:                a.cfg.Tags,
		FlushInterval:       a.cfg.Aggregator.FlushInterval,
		ContextExpiry:       a.cfg.Aggregator.ContextExpiry,
		HistogramMaxSamples: a.cfg.Aggregator.HistogramMaxSamples,
	})
	a.fwd = forwarder.New(forwarder.Options{
		URL:           strings.TrimSuffix(a.cfg.Intake.URL, "/"),
		Timeout:       a.cfg.Forwarder.Timeout,
		MaxQueueBytes: a.cfg.Forwarder.MaxQueueBytes,
		BufferDir:     a.cfg.Forwarder.BufferPath,
		MaxDiskBytes:  a.cfg.Forwarder.MaxDiskBytes,
		Hostname:      a.hostname,
		Version:       buildinfo.Version,
		Key:           a.intakeKey(),
		Clock:         a.clock,
		Registry:      a.reg,
		Logger:        a.log,
	})
	a.self = selfmetrics.NewReporter(a.reg, a.cfg.Aggregator.FlushInterval, hostTag)
	a.self.NotBefore(a.started)
}

// dockerParts is what autodiscovery shares with the Docker collector, so that both name a container
// alike. A nil api means the collector is off.
type dockerParts struct {
	api      docker.API
	rewrites []docker.Rewrite
	nameCap  *docker.NameCap
}

func (a *Agent) setupCollectors(opts Options, hostTag string) error {
	collectors := slices.Clone(opts.Collectors)
	if h := a.cfg.Collectors.Host; h.Enabled {
		exclude, err := h.Excludes()
		if err != nil {
			return err
		}
		collectors = append(collectors, hostcoll.New(hostcoll.Options{Interval: h.Interval, ExcludeInterfaces: exclude, Clock: a.clock}))
	}
	var parts dockerParts
	if a.cfg.Collectors.Docker.Enabled {
		dc, p, err := a.setupDocker(opts)
		if err != nil {
			return err
		}
		collectors, parts = append(collectors, dc), p
	}
	if err := a.setupLogs(opts); err != nil {
		return err
	}
	configured, err := opts.Checks.Configured(a.cfg.Collectors.Instances(), a.clock, a.log)
	if err != nil {
		return fmt.Errorf("collectors.checks: %w", err)
	}
	collectors = append(collectors, configured...)
	a.sched = collector.New(collector.Options{
		Collectors: collectors,
		Interval:   a.cfg.Collectors.Interval,
		Timeout:    a.cfg.Collectors.Timeout,
		Sink:       a.fwd.Submit,
		SketchSink: a.fwd.SubmitSketches,
		HostTag:    hostTag,
		Tags:       a.cfg.Tags,
		Clock:      a.clock,
		Registry:   a.reg,
		Logger:     a.log,
	})
	if parts.api != nil && a.cfg.Collectors.Docker.Autodiscovery {
		var reserved []string
		for _, c := range collectors {
			reserved = append(reserved, c.Name())
		}
		a.discovery = autodiscovery.New(autodiscovery.Options{
			Reserved: reserved,
			API:      parts.api, Checks: opts.Checks, Scheduler: a.sched, Rewrites: parts.rewrites, NameCap: parts.nameCap,
			Network: a.cfg.Collectors.Docker.AutodiscoveryNetwork,
			Clock:   a.clock, Logger: a.log, Registry: a.reg,
		})
	}
	return nil
}

func (a *Agent) setupDocker(opts Options) (*docker.Collector, dockerParts, error) {
	d := a.cfg.Collectors.Docker
	rewrites, err := d.Rewrites()
	if err != nil {
		return nil, dockerParts{}, err
	}
	api := opts.DockerAPI
	if api == nil {
		a.dockerClient = dockerapi.New(dockerapi.Options{Socket: d.Socket, MaxIdleConns: d.MaxConcurrency})
		api = a.dockerClient
	}
	folded := a.reg.Counter("ozy.agent.docker.container_names_folded")
	nameCap := docker.NewNameCap(d.MaxContainerNames, folded.Inc)
	dc := docker.New(docker.Options{
		API: api, Interval: d.Interval, MaxConcurrency: d.MaxConcurrency, Rewrites: rewrites, NameCap: nameCap,
	})
	a.watcher = docker.NewWatcher(docker.WatcherOptions{
		API: api, Sink: a.fromDockerEvent, Rewrites: rewrites, NameCap: nameCap, OnStart: dc.ContainerStarted,
		Clock: a.clock, Registry: a.reg, Logger: a.log,
	})
	return dc, dockerParts{api, rewrites, nameCap}, nil
}

func (a *Agent) setupStatsd() (err error) {
	if !a.cfg.Statsd.Enabled {
		return nil
	}
	a.statsd, err = statsd.Listen(statsd.Options{
		Addr:       a.cfg.Statsd.Addr,
		ReadBuffer: a.cfg.Statsd.ReadBuffer,
		Readers:    a.cfg.Statsd.Readers,
		Workers:    a.cfg.Statsd.Workers,
		QueueSize:  a.cfg.Statsd.QueueSize,
		Sink:       a.fromStatsd,
		Clock:      a.clock,
		Registry:   a.reg,
		Logger:     a.log,
	})
	return err
}

func (a *Agent) setupHTTP() error {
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
	if a.cfg.Traces.Enabled {
		receiver := a.newTraceReceiver()
		mux.Handle("POST /v1/traces", receiver)
		if err := a.setupOTLP(receiver); err != nil {
			return err
		}
	}
	a.handler = httpserve.Instrument(a.reg, Component, mux)
	return nil
}

func (a *Agent) newTraceReceiver() *tracerecv.Handler {
	t := a.cfg.Traces
	env := ""
	for _, tag := range a.cfg.Tags {
		if k, v := wire.SplitTag(tag); k == "env" {
			env = v
		}
	}
	// Statistics before sampling: see package concentrator.
	return tracerecv.New(tracerecv.Options{
		Observer: concentrator.New(concentrator.Options{Sink: a.agg, Env: env, MaxResources: t.MaxResourcesPerService, Registry: a.reg, Clock: a.clock}),
		Decider: sampler.New(sampler.Options{TargetTPS: t.MaxTracesPerSecond, ErrorTPS: t.ErrorTracesPerSecond,
			RareTPS: t.RareTracesPerSecond, Env: env, Registry: a.reg}),
		Sink: a.fwd, Env: env, Host: a.hostname, MaxBody: t.MaxBodyBytes, Clock: a.clock, Registry: a.reg, Logger: a.log,
	})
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
