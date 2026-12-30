package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tuvo1106/ozymandias/internal/config"
	"github.com/tuvo1106/ozymandias/internal/intake"
	"github.com/tuvo1106/ozymandias/internal/loghub"
	"github.com/tuvo1106/ozymandias/internal/logstore"
	"github.com/tuvo1106/ozymandias/internal/meta"
	"github.com/tuvo1106/ozymandias/internal/sketchstore"
	"github.com/tuvo1106/ozymandias/internal/tagcfg"
	"github.com/tuvo1106/ozymandias/internal/tracestore"
	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/internal/tsdb/db"
	"github.com/tuvo1106/ozymandias/internal/tsdb/naive"
)

// Files under data_dir.
const (
	metaFile = "meta.db"
	// naiveFile is the naive SQLite store, selectable with storage.metric_store: naive.
	naiveFile = "metrics-naive.db"
	// tsdbDir holds the real store's wal/ and blocks/.
	tsdbDir = "tsdb"
	// sketchDir holds the Pebble database of DDSketches.
	sketchDir = "sketches"
	// logDir holds the log store: its WAL, catalog and per-day chunks.
	logDir   = "logs"
	traceDir = "traces"
)

// openStores opens everything under data_dir and the intake that feeds it. Each store registers its
// own Close as soon as it is open, so a failure part of the way through leaks nothing.
func (s *Server) openStores() (err error) {
	if err := os.MkdirAll(s.cfg.DataDir, 0o755); err != nil {
		return fmt.Errorf("data_dir: %w", err)
	}
	plan := planSync(s.cfg)

	if s.meta, err = meta.Open(filepath.Join(s.cfg.DataDir, metaFile)); err != nil {
		return fmt.Errorf("data_dir: %w", err)
	}
	s.onClose(s.meta.Close)
	if s.sketches, err = sketchstore.Open(sketchstore.Options{
		Dir:       filepath.Join(s.cfg.DataDir, sketchDir),
		Retention: s.cfg.Storage.Retention,
		// The TSDB drops blocks, so a count can outlive the cutoff by a block range.
		Grace:     s.cfg.Storage.BlockRange,
		DeferSync: plan.sketches,
		Clock:     s.clock,
		Logger:    s.log.With("component", "sketchstore"),
		Registry:  s.reg,
	}); err != nil {
		return fmt.Errorf("data_dir: %w", err)
	}
	s.onClose(s.sketches.Close)
	if s.store, s.engine, err = s.openMetricStore(plan); err != nil {
		return fmt.Errorf("data_dir: %w", err)
	}
	s.onClose(s.store.Close)
	if s.logs, err = logstore.Open(logstore.Options{
		Dir:        filepath.Join(s.cfg.DataDir, logDir),
		Clock:      s.clock,
		Retention:  s.cfg.Logs.Retention,
		NoSync:     s.cfg.Logs.NoSync,
		DeferSync:  plan.logs,
		DedupeHead: s.cfg.Pipeline.Mode == config.PipelineQueued,
		MaxStreams: s.cfg.Logs.MaxStreams,
		Logger:     s.log.With("component", "logstore"),
	}); err != nil {
		return fmt.Errorf("data_dir: %w", err)
	}
	s.onClose(s.logs.Close)
	s.logHub = loghub.New(0)
	if s.traces, err = tracestore.Open(tracestore.Options{
		Dir:       filepath.Join(s.cfg.DataDir, traceDir),
		Clock:     s.clock,
		Retention: s.cfg.Traces.Retention,
		NoSync:    s.cfg.Traces.NoSync,
		DeferSync: plan.traces,
		Logger:    s.log.With("component", "tracestore"),
		Registry:  s.reg,
	}); err != nil {
		return fmt.Errorf("data_dir: %w", err)
	}
	s.onClose(s.traces.Close)

	commitSync, err := plan.syncers(s.store, s.sketches, s.logs, s.traces)
	if err != nil {
		return fmt.Errorf("pipeline: %w", err)
	}
	var producers map[string]intake.Producer
	if s.cfg.Pipeline.Mode == config.PipelineQueued {
		if s.pipe, err = s.openPipeline(); err != nil {
			return fmt.Errorf("data_dir: %w", err)
		}
		// After the stores: a consumer mid-apply must not find its store closed.
		s.onClose(s.pipe.close)
		producers = s.pipe.producers()
	}
	if s.tags, err = tagcfg.Open(context.Background(), s.meta); err != nil {
		return fmt.Errorf("tag config: %w", err)
	}
	s.intake = intake.New(intake.Options{
		Tags:  s.tags,
		Store: s.store, Sketches: s.sketches, Registry: s.meta, Logs: s.logs, LogHub: s.logHub, Traces: s.traces,
		Queue: producers, CommitSync: commitSync,
		Clock: s.clock, Metrics: s.reg, Logger: s.log,
	})
	return nil
}

// openMetricStore builds the metric store that the config asks for. The naive one is the reference
// that the differential tests hold the TSDB to.
func (s *Server) openMetricStore(plan syncPlan) (tsdb.MetricStore, string, error) {
	cfg := s.cfg
	switch cfg.Storage.MetricStore {
	case "naive":
		store, err := naive.Open(filepath.Join(cfg.DataDir, naiveFile))
		return store, "naive", err
	default:
		store, err := db.Open(db.Options{
			Dir:                filepath.Join(cfg.DataDir, tsdbDir),
			BlockRange:         cfg.Storage.BlockRange,
			Retention:          cfg.Storage.Retention,
			MaxBytes:           cfg.Storage.MaxBytes,
			MaxBlockRange:      cfg.Storage.MaxBlockRange,
			MaxSeriesPerMetric: cfg.Storage.MaxSeriesPerMetric,
			// The queue's consumer syncs before it commits.
			SyncOnAppend: cfg.Storage.WALSyncOnAppend && !plan.tsdb,
			SyncInterval: cfg.Storage.WALSyncInterval,
			Clock:        s.clock,
			Logger:       s.log.With("component", "tsdb"),
		})
		return store, "tsdb", err
	}
}
