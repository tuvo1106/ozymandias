package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/tuvo1106/ozymandias/internal/api"
	"github.com/tuvo1106/ozymandias/internal/auth"
	"github.com/tuvo1106/ozymandias/internal/buildinfo"
	"github.com/tuvo1106/ozymandias/internal/clock"
	"github.com/tuvo1106/ozymandias/internal/config"
	"github.com/tuvo1106/ozymandias/internal/dashboard"
	"github.com/tuvo1106/ozymandias/internal/httpserve"
	"github.com/tuvo1106/ozymandias/internal/intake"
	"github.com/tuvo1106/ozymandias/internal/loghub"
	"github.com/tuvo1106/ozymandias/internal/logstore"
	"github.com/tuvo1106/ozymandias/internal/meta"
	"github.com/tuvo1106/ozymandias/internal/monitor"
	monitoreval "github.com/tuvo1106/ozymandias/internal/monitor/eval"
	"github.com/tuvo1106/ozymandias/internal/monitor/notify"
	qeval "github.com/tuvo1106/ozymandias/internal/query/metricql/eval"
	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
	"github.com/tuvo1106/ozymandias/internal/sketchstore"
	"github.com/tuvo1106/ozymandias/internal/tagcfg"
	"github.com/tuvo1106/ozymandias/internal/tracestore"
	"github.com/tuvo1106/ozymandias/internal/tsdb"
)

// Component is how ozyd identifies itself in health output and on its self-metrics.
const Component = "ozyd"

// selfReportInterval is how often ozyd stores its own metrics. It
// matches the agent's flush interval so both sides' self-metrics line up.
const selfReportInterval = 10 * time.Second

// sketchSweepInterval is how often retention runs over the sketch store. More often would cost
// tombstones and free nothing sooner.
const sketchSweepInterval = time.Hour

// traceSweepInterval is how often the trace store applies retention and gives up on
// orphaned service-map edges. Retention is by hour, so more often buys nothing.
const traceSweepInterval = 10 * time.Minute

// Options carries the server's dependencies. Zero values get sensible
// production defaults, so tests set only what they care about.
type Options struct {
	Logger   *slog.Logger          // default: slog.Default()
	Registry *selfmetrics.Registry // default: a new registry
	Clock    clock.Clock           // default: clock.Real()
	// UI serves the web UI at /. Nil means no UI (API-only).
	UI http.Handler
	// Hostname tags ozyd's own metrics when the config's hostname is
	// empty. Default: os.Hostname, falling back to "ozyd".
	Hostname func() (string, error)
	// Getenv resolves notifier secrets (the *_env config fields). Default os.Getenv.
	Getenv func(string) string
}

// Server is a configured ozyd, ready to Run.
type Server struct {
	cfg     config.Ozyd
	log     *slog.Logger
	reg     *selfmetrics.Registry
	clock   clock.Clock
	started time.Time
	handler http.Handler
	auth    *auth.Auth
	ready   *readiness
	bk      backupState
	closers []func() error

	store    tsdb.MetricStore
	engine   string // which metric store it is, for the store: tag
	tags     *tagcfg.Config
	sketches *sketchstore.Store
	logs     *logstore.Store
	traces   *tracestore.Store
	logHub   *loghub.Hub
	meta     *meta.DB
	intake   *intake.Intake
	// pipe is nil in direct mode.
	pipe *pipeline
	self *selfmetrics.Reporter
	// monitors and dispatch are nil when monitors.enabled is off.
	monitors *monitor.Scheduler
	dispatch *notify.Dispatcher
}

// New opens the stores under data_dir and builds the HTTP routes. It does not listen; see Run. Call
// Close to release the stores of a server that will not Run.
func New(cfg config.Ozyd, opts Options) (*Server, error) {
	opts.setDefaults()
	// A configured name that is unusable is a typo to report, not to fall back from.
	_, hostTag, err := config.ResolveHostname(cfg.Hostname, opts.Hostname)
	if err != nil {
		if cfg.Hostname != "" {
			return nil, err
		}
		opts.Logger.Warn("no usable OS hostname; tagging self-metrics host:"+Component, "error", err)
		hostTag = "host:" + Component
	}
	s := &Server{cfg: cfg, log: opts.Logger, reg: opts.Registry, clock: opts.Clock, started: opts.Clock.Now()}
	if err := s.build(opts, hostTag); err != nil {
		// A retry must not find the data directory still held.
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// build may fail with some stores open. They are in s.closers, for Close.
func (s *Server) build(opts Options, hostTag string) error {
	if err := s.openStores(); err != nil {
		return err
	}
	s.registerMetrics(hostTag)
	return s.buildHandler(opts)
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
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
}

// buildHandler mounts every route on the open stores, and wraps them in the gates.
func (s *Server) buildHandler(opts Options) error {
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", httpserve.Health(Component, s.started, s.clock.Now, nil))
	mux.Handle("GET /readyz", s.ready)
	mux.Handle("GET /debug/vars", s.reg.Handler())
	s.intake.Register(mux)
	(&api.Metrics{
		Store: s.store, Types: s.meta, Sketches: s.sketches, Clock: s.clock,
		Logger: s.log.With("component", "query"),
	}).Register(mux)
	(&api.TagConfig{Store: s.tags, Clock: s.clock, Logger: s.log.With("component", "tag-config")}).Register(mux)
	(&api.Logs{
		Store: s.logs, Hub: s.logHub, Clock: s.clock, ScanBudget: s.cfg.Logs.ScanBudget,
		Logger: s.log.With("component", "logs-api"),
	}).Register(mux)
	(&api.APM{
		Traces: s.traces, Store: s.store, Sketches: s.sketches, Types: s.meta, Clock: s.clock,
		Logger: s.log.With("component", "apm"),
	}).Register(mux)
	(&api.Dashboards{
		Store: s.meta, Values: s.store, Types: s.meta, Clock: s.clock,
		Logger: s.log.With("component", "dashboards"),
	}).Register(mux)
	// Before serving. A typo in a mounted file must not stop ozyd.
	dashboard.Provision(context.Background(), api.ProvisionStore{DB: s.meta},
		s.cfg.Provisioning.Paths, s.clock.Now(), s.log.With("component", "dashboards"))
	s.registerBackup(mux)
	s.registerMonitors(mux, opts)
	if opts.UI != nil {
		mux.Handle("GET /", opts.UI)
	}
	gate := s.limitQueries(mux)
	if s.cfg.Auth.Enabled {
		a, err := s.newAuth(s.meta, opts.Getenv)
		if err != nil {
			return err
		}
		s.auth = a
		s.onClose(func() error { a.Close(); return nil })
		a.Register(mux)
		gate = a.Wrap(gate)
	}
	s.handler = httpserve.Instrument(s.reg, Component, gate)
	return nil
}

// registerMonitors provisions monitors and, when they are enabled, builds the scheduler and
// its dispatcher. The API is mounted either way.
func (s *Server) registerMonitors(mux *http.ServeMux, opts Options) {
	log := s.log.With("component", "monitors")
	notifiers, infos := notify.Build(s.cfg.Notifiers, opts.Getenv, log)
	names := make([]string, len(infos))
	for i, n := range infos {
		names[i] = n.Name
	}
	monitor.Provision(context.Background(), api.MonitorProvisionStore{DB: s.meta},
		s.cfg.Provisioning.MonitorPaths, names, s.clock.Now(), log)
	handler := &api.Monitors{Store: s.meta, Notifiers: infos, Clock: s.clock, Logger: log}
	if s.cfg.Monitors.Enabled {
		s.dispatch = &notify.Dispatcher{Notifiers: notifiers, Store: s.meta, Clock: s.clock,
			Logger: log.With("part", "notify")}
		s.monitors = monitor.New(monitor.Options{
			Store: s.meta,
			Evaluator: &monitoreval.Evaluator{
				Metrics: &qeval.Evaluator{Store: s.store, Sketches: s.sketches, Types: s.meta},
				Logs:    s.logs, LogScanBudget: s.cfg.Logs.ScanBudget,
			},
			Outbox: s.dispatch, Notifiers: notifiers, Clock: s.clock, Logger: log, Registry: s.reg,
			Workers: s.cfg.Monitors.Workers, BaseURL: s.cfg.Monitors.BaseURL,
			EventRetention: s.cfg.Monitors.EventRetention,
		})
		handler.Engine = s.monitors
	}
	handler.Register(mux)
}

// Handler returns the server's full HTTP handler, for in-process tests.
func (s *Server) Handler() http.Handler { return s.handler }

// onClose adds a step to Close. Steps run last-added first, so add one as soon as what it closes
// is open: anything opened later may depend on it.
func (s *Server) onClose(f func() error) { s.closers = append(s.closers, f) }

// Close releases the stores. Run calls it on the way out.
func (s *Server) Close() error {
	// Closing a store during a backup panics in Pebble.
	s.bk.mu.Lock()
	defer s.bk.mu.Unlock()
	s.bk.closed = true
	var errs []error
	for _, f := range slices.Backward(s.closers) {
		errs = append(errs, f())
	}
	s.closers = nil
	return errors.Join(errs...)
}

// Run serves on ln (or on the configured address if ln is nil) until ctx is
// cancelled, then shuts down gracefully within http.shutdown_timeout and
// closes the stores — after the last in-flight intake request has finished.
func (s *Server) Run(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		var err error
		if ln, err = httpserve.Listen(s.cfg.HTTP.Addr); err != nil {
			return errors.Join(err, s.Close())
		}
	}
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
	s.log.Info("listening", "component", Component, "addr", ln.Addr().String(),
		"version", buildinfo.Version, "data_dir", s.cfg.DataDir)

	// Not ctx: requests in flight still need the stores.
	bgCtx, stopBG := context.WithCancel(context.Background())
	bgDone := make(chan struct{}, 5+len(intake.Topics))
	loops := 3
	go func() { s.reportSelf(bgCtx); bgDone <- struct{}{} }()
	go func() { s.sweepSketches(bgCtx); bgDone <- struct{}{} }()
	go func() { s.traces.Run(bgCtx, traceSweepInterval); bgDone <- struct{}{} }()
	if s.pipe != nil {
		loops += s.runConsumers(bgCtx, bgDone)
	}
	if s.monitors != nil {
		loops += 2
		go func() { s.dispatch.Run(bgCtx); bgDone <- struct{}{} }()
		go func() {
			if err := s.monitors.Run(bgCtx); err != nil {
				s.log.Error("monitors: the scheduler could not start; monitors are not being evaluated", "err", err)
			}
			bgDone <- struct{}{}
		}()
	}

	// /readyz goes 503 before the listener stops, so that a balancer can drain this instance.
	serveCtx, stopServe := context.WithCancel(context.Background())
	defer stopServe()
	go func() {
		select {
		case <-ctx.Done():
		case <-serveCtx.Done():
			return
		}
		s.ready.draining.Store(true)
		if d := s.cfg.HTTP.DrainDelay; d > 0 {
			s.log.Info("draining: /readyz is 503, still serving", "component", Component, "delay", d)
			tm := s.clock.NewTimer(d)
			select {
			case <-tm.C():
			case <-serveCtx.Done():
			}
			tm.Stop()
		}
		stopServe()
	}()
	err := httpserve.Serve(serveCtx, srv, ln, s.cfg.HTTP.ShutdownTimeout)
	stopBG()
	for range loops {
		<-bgDone
	}
	err = errors.Join(err, s.Close())
	s.log.Info("stopped", "component", Component, "err", err)
	return err
}

// reportSelf stores ozyd's own metrics through the ingest path. Not through the local agent,
// on which ozyd's health would then depend.
func (s *Server) reportSelf(ctx context.Context) {
	t := s.clock.NewTicker(selfReportInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			resp, err := s.intake.Ingest(ctx, s.self.Collect(s.clock.Now()))
			if err != nil {
				s.log.Warn("self-metrics: storing", "err", err)
			} else if resp.Rejected > 0 {
				s.log.Warn("self-metrics: rejected series", "rejected", resp.Rejected, "errors", resp.Errors)
			}
		}
	}
}

// sweepSketches applies retention to the sketch store, at startup too: a process that keeps
// restarting would otherwise never sweep.
func (s *Server) sweepSketches(ctx context.Context) {
	sweep := func() {
		dropped, err := s.sketches.Sweep(ctx)
		switch {
		case ctx.Err() != nil:
		case err != nil:
			s.log.Warn("sketchstore: retention sweep", "err", err)
		case dropped > 0:
			s.log.Info("sketchstore: retention sweep", "series_dropped", dropped)
		}
	}
	sweep()
	t := s.clock.NewTicker(sketchSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			sweep()
		}
	}
}
