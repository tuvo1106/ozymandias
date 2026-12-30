package server

import (
	"errors"
	"fmt"

	"github.com/tuvo1106/ozymandias/internal/config"
	"github.com/tuvo1106/ozymandias/internal/intake"
	"github.com/tuvo1106/ozymandias/internal/logstore"
	"github.com/tuvo1106/ozymandias/internal/sketchstore"
	"github.com/tuvo1106/ozymandias/internal/tracestore"
	"github.com/tuvo1106/ozymandias/internal/tsdb"
)

// syncPlan says which stores leave their fsync to a queue consumer, which syncs them before it
// commits (ADR-0063). Opening a store and syncing it both read this: deferred but not on the
// consumers' list, a store would never be durable.
type syncPlan struct{ tsdb, sketches, logs, traces bool }

// planSync is all false in direct mode, where a 202 waits for Append's fsync, and for a store
// whose operator turned durability off (wal_sync_on_append, no_sync).
func planSync(cfg config.Ozyd) syncPlan {
	if cfg.Pipeline.Mode != config.PipelineQueued {
		return syncPlan{}
	}
	return syncPlan{
		tsdb:     cfg.Storage.MetricStore != "naive" && cfg.Storage.WALSyncOnAppend,
		sketches: true,
		logs:     !cfg.Logs.NoSync,
		traces:   !cfg.Traces.NoSync,
	}
}

// syncers builds what each topic's consumer syncs after a batch: the stores the plan deferred
// that the topic writes. Sketches write the sketch store and, for their exact aggregates, the
// metric store, so that topic syncs both.
func (p syncPlan) syncers(metrics tsdb.MetricStore, sk *sketchstore.Store, ls *logstore.Store, ts *tracestore.Store) (map[string][]intake.Syncer, error) {
	var metric []intake.Syncer
	if p.tsdb {
		m, ok := metrics.(intake.Syncer)
		if !ok {
			return nil, errors.New("the metric store was opened to defer its fsync but cannot Sync")
		}
		metric = []intake.Syncer{m}
	}
	out := map[string][]intake.Syncer{}
	add := func(topic string, s ...intake.Syncer) {
		if len(s) > 0 {
			out[topic] = append(out[topic], s...)
		}
	}
	add(intake.TopicSeries, metric...)
	if p.sketches {
		add(intake.TopicSketches, sk)
	}
	add(intake.TopicSketches, metric...)
	if p.logs {
		add(intake.TopicLogs, ls)
	}
	if p.traces {
		add(intake.TopicTraces, ts)
	}
	for topic, s := range out {
		if len(s) == 0 {
			return nil, fmt.Errorf("topic %s has an empty sync list", topic)
		}
	}
	return out, nil
}
