# ADR-0069: The OTLP receiver reads protobuf by hand and samples for its senders

- **Status:** Accepted
- **Date:** 2026-12-26

## Context

M8 lets applications with a stock OpenTelemetry SDK send data to ozymandias. Most SDKs default to protobuf and Ruby's has nothing else, so JSON alone is not enough. The plan left
open whether to write a protobuf decoder or add the official library. Two more questions came up in building it: those SDKs neither take a sampling rate from the agent nor mark
entry spans, and logs have no queue in the agent.

## Decision

- **Protobuf is decoded by hand**: `internal/protowire` reads the wire format, `internal/agent/otlp` knows the field numbers. `google.golang.org/protobuf` is a test-only oracle, with
  the official schema and exports captured from the Python, Node and Ruby SDKs.
- **The agent does the head sampling** for these senders, by trace id, at the rate it would have told an ozymandias SDK.
- **Span names come from a fixed set in the code**, since a name becomes a metric's.
- **A log request is answered after ozyd has the logs**, with 503 otherwise.
- **The receiver has its own port and is off by default** in the binary. The compose stack turns it on.
- **OTLP metrics come separately**, JSON only as PLAN.md says.

## Alternatives considered

| Option | Why not |
|---|---|
| The official library and generated types in the agent | Decoding is about 300 lines, and seeing how the format works is what this project is for. The library also accepts any number of records, which must be bounded while decoding. |
| Run an OpenTelemetry Collector in front | Another process to operate, and it would still need an exporter for our protocol. |
| Keep every trace an OpenTelemetry SDK sends | One busy app would fill the trace store. |
| Queue logs in the agent and answer at once | A second queue that can lose what the sender believes was delivered. |
| OTLP on the existing port 8126 | Both protocols use the path `/v1/traces`, with different bodies. |

## Consequences

- Rates differ by service, and these senders do not pass on a decision, so a sampled trace through a quiet and a busy service can lack the busy one's spans. One rate for all would make a quiet service lose traces because of a busy one it never calls.
- An SDK's batches split a trace. The head decision agrees across them, but the error and rare samplers see one batch at a time, so a trace they rescue can be missing the spans sent in another batch.
- Until ozyd returns, undelivered logs live in the sender's memory, bounded by its own settings.
- A new OTLP field we want needs its number added by hand; the schema test fails if it is wrong.
- Span links and events other than exceptions are dropped.
