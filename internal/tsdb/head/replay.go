package head

import (
	"fmt"

	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/internal/tsdb/wal"
)

// Replay rebuilds a head from a log directory. Series keep the ids in the log, so that sample
// records still point at them. Samples that the head would now refuse are counted and skipped.
func Replay(h *Head, dir string) (Stats, error) {
	r, err := wal.NewReader(dir)
	if err != nil {
		return Stats{}, err
	}
	defer func() { _ = r.Close() }()

	// The log's ids, not the head's: a series that was forgotten and came back has two.
	byLogID := map[uint64]*memSeries{}
	var samples []Sample
	var applied, skipped int64
	minValid := h.MinValidTime()

	for r.Next() {
		rec := r.Record()
		switch rec.Type {
		case RecordSeries:
			id, ref, err := decodeSeries(rec.Data)
			if err != nil {
				return Stats{}, fmt.Errorf("head: replaying series record: %w", err)
			}
			byLogID[id] = h.restoreSeries(id, ref)
		case RecordSamples:
			samples = samples[:0]
			samples, err = decodeSamples(rec.Data, samples)
			if err != nil {
				return Stats{}, fmt.Errorf("head: replaying samples record: %w", err)
			}
			for _, s := range samples {
				ms := byLogID[s.ID]
				if ms == nil {
					skipped++
					continue
				}
				stored, err := h.appendTo(ms, s.T, s.V, minValid)
				if err != nil {
					skipped++
					continue
				}
				if stored {
					applied++
				}
			}
		default:
			// From a newer version.
			continue
		}
	}
	if err := r.Err(); err != nil {
		return Stats{}, err
	}
	st := h.Stats()
	st.Samples = applied
	st.OOORejected = skipped
	return st, nil
}

// restoreSeries returns the head's series for ref, creating it with the log's id if needed. One key
// can appear under several ids, and each must resolve to the same series, or its samples are lost.
func (h *Head) restoreSeries(id uint64, ref tsdb.SeriesRef) *memSeries {
	key := ref.Key()
	sh := h.shardFor(key)

	sh.mu.Lock()
	defer sh.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()

	if id > h.nextID {
		// Or a new series would collide with a restored one.
		h.nextID = id
	}
	if existing, ok := sh.series[key]; ok {
		return existing // a repeated record, or the same key under a new id
	}
	if _, taken := h.byID[id]; taken {
		// Two keys under one id: corrupt, and neither may overwrite the other.
		h.nextID++
		id = h.nextID
	}
	ms := &memSeries{id: id, ref: ref, logged: true} // its record is in the log
	h.byID[id] = ms
	h.perMetric[ref.Metric]++
	h.postings.Add(id, ref)
	sh.series[key] = ms
	return ms
}
