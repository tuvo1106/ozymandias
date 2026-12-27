# ADR-0072: OTLP metrics are read in protobuf too

- **Status:** Accepted
- **Date:** 2026-12-26

## Context

PLAN.md kept OTLP metrics to JSON "until something needs them", because the messages are many. ADR-0071 followed it. The Python, Ruby and Go SDKs send only
protobuf, so in practice that meant Node alone, and M8's Go example has to show metrics with no ozymandias SDK.

## Decision

The owner decided to add protobuf. The messages are decoded by hand on `internal/protowire`, as traces and logs are (ADR-0069), into the model the JSON decoder already
fills. Exponential histograms and summaries are recognised and refused, not decoded, which leaves few messages.

## Alternatives considered

| Option | Why not |
|---|---|
| JSON only, as planned | Most SDKs could send traces and logs but not metrics, with a workaround to document for each |
| Metrics through an OpenTelemetry Collector that converts them | One more process to run, for a format the agent can nearly read already |

## Consequences

- PLAN.md is amended.
- The test schema (`otlp.binpb`) now holds the metrics messages, and the Python SDK's export is a golden.
