// Package otlp lets applications that use a stock OpenTelemetry SDK send traces,
// logs and metrics to the agent: the OTLP/HTTP receiver, on its own port (:4318, where
// those SDKs look by default).
//
// # From their model to ours
//
// OTLP says what happened in many attributes, whose names are a separate,
// changing standard (the semantic conventions). An ozymandias span says it in a
// few fixed fields: a name (the kind of operation), a resource (which one) and a
// type. Three steps get from one to the other, and only the last knows about
// the conventions:
//
//  1. proto.go and json.go decode the two encodings into the same small structs
//     (model.go). Protobuf is read by hand with package protowire.
//  2. mapspans.go and maplogs.go turn those into [wire.Span] and [wire.Log]. The
//     operation name comes from a fixed set in the code, never from the sender,
//     because it becomes part of a metric's name.
//  3. The result takes the same path as a native span: statistics first, then
//     sampling, then the forwarder (package tracerecv).
//
// docs/wire-protocol.md §G has the mapping tables.
//
// Metrics are JSON only and have a step of their own: metrics.go turns running
// totals into increases, which join the aggregator as statsd samples do.
//
// # What a sender cannot be asked to do
//
// The ozymandias SDKs sample at the rate the agent gives them and mark the spans
// that enter a service. An OpenTelemetry SDK does neither, so the agent works
// out both: it applies the head-sampling rate itself, to the trace id, so that
// every batch of a trace gets the same answer, and it infers entry spans from
// the parent (see entrySpan).
//
// # What a request may cost
//
// Two bytes of protobuf can be an empty span, and an empty span is hundreds of
// bytes in memory. The size of the body therefore bounds nothing: a request is
// also limited in records and in values, counted while decoding.
//
// # When ozyd is down
//
// Spans go into the forwarder's queue, like native ones. Logs do not: a log
// request is answered only when ozyd has the logs, and with 503 if it does not,
// so the sender's own retry queue holds them (forwarder.LogSink explains why the
// agent keeps no second queue of logs).
package otlp
