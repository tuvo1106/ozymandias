package server

import (
	"sync"
	"time"

	"github.com/tuvo1106/ozymandias/internal/buildinfo"
	"github.com/tuvo1106/ozymandias/internal/clock"
	"github.com/tuvo1106/ozymandias/internal/logstore"
	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
	"github.com/tuvo1106/ozymandias/internal/tsdb/db"
)

// registerMetrics publishes ozyd's own metrics about itself and its open stores.
func (s *Server) registerMetrics(hostTag string) {
	s.self = selfmetrics.NewReporter(s.reg, selfReportInterval, hostTag)
	s.reg.Gauge("ozy.build.info", "component:"+Component, "version:"+buildinfo.Version).Set(1)
	s.reg.GaugeFunc("ozy.process.uptime_seconds", func() float64 {
		return s.clock.Now().Sub(s.started).Seconds()
	}, "component:"+Component)
	if s.pipe != nil {
		s.registerQueueMetrics()
	}

	s.ready = &readiness{s: s, stores: []namedStore{{"logstore", s.logs}, {"sketchstore", s.sketches}, {"tracestore", s.traces}}}
	if b, ok := s.store.(brokenStore); ok {
		s.ready.stores = append([]namedStore{{"tsdb", b}}, s.ready.stores...)
	}
	s.registerBrokenGauges()
	store := s.store
	s.reg.GaugeFunc("ozy.store.series", func() float64 { return float64(store.Stats().Series) }, "store:"+s.engine)
	s.reg.GaugeFunc("ozy.store.samples", func() float64 { return float64(store.Stats().Samples) }, "store:"+s.engine)
	s.registerStoreMetrics(s.engine)
	s.registerLogMetrics()
}

func (s *Server) registerLogMetrics() {
	// One walk of the log index serves every gauge.
	usage := cachedFor(time.Second, s.clock, s.logs.Usage)
	for name, f := range map[string]func(logstore.Usage) float64{
		"ozy.logstore.streams":          func(x logstore.Usage) float64 { return float64(x.Streams) },
		"ozy.logstore.chunks":           func(x logstore.Usage) float64 { return float64(x.Chunks) },
		"ozy.logstore.entries":          func(x logstore.Usage) float64 { return float64(x.Entries) },
		"ozy.logstore.head_entries":     func(x logstore.Usage) float64 { return float64(x.HeadEntries) },
		"ozy.logstore.head_bytes":       func(x logstore.Usage) float64 { return float64(x.HeadBytes) },
		"ozy.logstore.raw_bytes":        func(x logstore.Usage) float64 { return float64(x.RawBytes) },
		"ozy.logstore.compressed_bytes": func(x logstore.Usage) float64 { return float64(x.CompressedBytes) },
		"ozy.logstore.bloom_bytes":      func(x logstore.Usage) float64 { return float64(x.BloomBytes) },
		"ozy.logstore.streams_folded":   func(x logstore.Usage) float64 { return float64(x.Folded) },
	} {
		s.reg.GaugeFunc(name, func() float64 { return f(usage()) })
	}
	s.reg.GaugeFunc("ozy.loghub.subscribers", func() float64 { return float64(s.logHub.Stats().Subscribers) })
	s.reg.CounterFunc("ozy.loghub.dropped", func() float64 { return float64(s.logHub.Stats().Dropped) })
}

// registerStoreMetrics publishes the counters only the real TSDB has: what it
// refused, and what it is costing on disk. A rejection that is not visible is
// indistinguishable from data that never arrived.
func (s *Server) registerStoreMetrics(engine string) {
	real, ok := s.store.(*db.DB)
	if !ok {
		return
	}
	tag := "store:" + engine
	// One walk of the head serves every gauge.
	head := cachedFor(headStatsTTL, s.clock, real.HeadStats)
	s.reg.GaugeFunc("ozy.tsdb.head.series", func() float64 {
		return float64(head().Series)
	}, tag)
	s.reg.GaugeFunc("ozy.tsdb.head.chunks", func() float64 {
		return float64(head().Chunks)
	}, tag)
	s.reg.GaugeFunc("ozy.tsdb.ooo_rejected", func() float64 {
		return float64(head().OOORejected)
	}, tag)
	s.reg.GaugeFunc("ozy.tsdb.series_limit_rejected", func() float64 {
		return float64(head().LimitRejects)
	}, tag)
	s.reg.GaugeFunc("ozy.tsdb.blocks", func() float64 {
		return float64(len(real.Blocks()))
	}, tag)
	s.reg.GaugeFunc("ozy.tsdb.wal_syncs", func() float64 {
		return float64(real.Syncs())
	}, tag)
	s.reg.GaugeFunc("ozy.tsdb.blocks_quarantined", func() float64 {
		return float64(real.QuarantinedBlocks())
	}, tag)
	s.reg.GaugeFunc("ozy.tsdb.corrupt_reads", func() float64 {
		return float64(real.CorruptReads())
	}, tag)
	s.reg.GaugeFunc("ozy.tsdb.disk_bytes", func() float64 {
		n, err := real.DiskUsage()
		if err != nil {
			return 0
		}
		return float64(n)
	}, tag)
}

// headStatsTTL is short enough that a scrape never sees a previous scrape's
// numbers, and long enough that one scrape's gauges share a walk.
const headStatsTTL = 250 * time.Millisecond

// cachedFor returns a function that calls read at most once per ttl, for all the gauges built on
// one costly read. A clock that steps back reads again.
func cachedFor[T any](ttl time.Duration, c clock.Clock, read func() T) func() T {
	var (
		mu   sync.Mutex
		at   time.Time
		last T
	)
	return func() T {
		mu.Lock()
		defer mu.Unlock()
		if now := c.Now(); now.Sub(at) > ttl || at.After(now) {
			last, at = read(), now
		}
		return last
	}
}
