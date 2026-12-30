// Package meta is ozyd's metadata database (SQLite): everything that isn't
// telemetry: each metric's type and tag rules, dashboards, monitors with their
// state and events, notifications waiting to be sent, and API keys.
//
// A metric's type is fixed when it is first seen, because the query layer
// can only aggregate a series over time correctly if it knows what the
// values mean: counts sum, gauges average. Reads are served from memory,
// since every intake request asks about every metric it carries.
package meta
