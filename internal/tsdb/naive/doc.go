// Package naive is the deliberately simple SQLite MetricStore: one row per
// sample, selection by scanning a metric's series and applying the reference
// matcher semantics in Go. It is the oracle the real TSDB is differentially
// tested against — so obviously-correct beats fast everywhere in it.
//
// It is also the baseline for the TSDB's numbers: its size on disk per sample
// and query time over a day are in docs/notes/M1.md.
package naive
