// Package tsdb defines the MetricStore interface — append samples, select
// series by tag matchers, list names and tags — that every metric store
// implements, together with the reference semantics of its matchers.
//
// Everything above storage (intake, query, monitors) knows only this interface.
// Two engines sit behind it: the real one (package db: WAL, Gorilla chunks,
// inverted index, blocks, compaction), and a simple SQLite store (package
// naive) whose answers differential tests hold the real one to.
//
// Identity is the metric name plus a sorted, de-duplicated tag set
// (SeriesRef.Key). Samples are (unix milliseconds, float64); a series is
// append-only ([MetricStore]).
package tsdb
