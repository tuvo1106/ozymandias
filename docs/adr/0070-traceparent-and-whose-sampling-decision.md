# ADR-0070: `traceparent` carries the trace, `tracestate` carries our sampling decision

- **Status:** Accepted
- **Date:** 2026-12-26

## Context

ADR-0041 left W3C `traceparent` for M8. Its ids are ours already. Its sampled flag is not our sampling priority: we record, send and count every trace and
use the priority only to decide what to store, while an OpenTelemetry SDK that sees the flag unset records nothing at all.

## Decision

- Both header sets are written. When reading, `x-ozy-*` decides if it is there, and `traceparent` is the fallback.
- The incoming sampled flag is ignored. Without a decision from one of our SDKs, the receiver samples by trace id as it does for its own traces.
- The outgoing flag is always set, and the priority travels in `tracestate` as `ozy=p:<n>`. OpenTelemetry services forward that and export it with their
  spans, so the agent applies the first service's decision to them and the next ozymandias service inherits it.

## Alternatives considered

| Option | Why not |
|---|---|
| Follow the incoming flag | A load balancer that sends it unset would make a whole app's traces disappear, with nothing in any log. One that always sets it would switch our rate off |
| Send the flag as our priority | OpenTelemetry services would record nothing for dropped traces, so their request counts would be too low by the sample rate |
| `traceparent` first, `x-ozy-*` second | A proxy that rewrites `traceparent` for spans nobody sends us would leave a parent that is never found, in deployments that work today |

## Consequences

- A trace that starts in one of our services has one decision everywhere. One that starts in an OpenTelemetry service is decided per service, by trace id
  (ADR-0069).
- **Any caller can pick the trace id and the priority**, as it could with `x-ozy-*`, and now for OpenTelemetry services too: `p:2` keeps its traces
  above the rate, `p:0` leaves them to the error and rare samplers. `-1` would skip those, so it does not travel in `tracestate`. A public service
  should have these headers removed at its edge (docs/operations.md).
- Other vendors' `tracestate` entries end at our services.
- Job queues keep the `_ozymandias` dict.
