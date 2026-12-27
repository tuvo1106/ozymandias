# ADR-0071: OTLP metrics are turned into increases and join the aggregator

- **Status:** Accepted
- **Date:** 2026-12-26

## Context

An OpenTelemetry SDK reports totals since its process started; ozymandias stores what happened in each interval. PLAN.md limits OTLP metrics to JSON.

## Decision

- The agent keeps the last report of each cumulative stream, keyed by the resource, meter, attributes and start time, and hands the increase to the aggregator as a sample.
- A stream's first report counts whole only if the stream started after the agent, or its process has reported before without it. Streams are forgotten only with their process, so one that goes quiet and returns is not counted twice.
- Histograms go through the scraped histograms' bucket-to-sketch conversion, then get their exact sum back.
- A sample can say that its own tags replace the agent's, since the sender knows its `env`.

## Alternatives considered

| Option | Why not |
|---|---|
| Ask senders for delta temporality | Not every SDK can, and a resent delta counts twice, while a resent total is harmless |
| Always drop the first report | A short job's only report would be lost, and a new series would start a minute late |
| Send series straight to the forwarder, as checks do | Two processes that share a series would write two points for one time, and the store keeps one |
| Store the totals and take rates when querying, as Prometheus does | Every query and monitor here expects increases |
| Protobuf too | PLAN.md leaves it out until something needs it. It would open this to the Python, Ruby and Go SDKs |

## Consequences

- The state is per agent: a process has to keep reporting to the same one.
- An agent restart loses up to one export interval of each counter.
- Replicas' counts add up, but their gauges and up-down counters are one series, which keeps the last value. `service.instance.id` is not made a tag, because many
  SDKs pick a random one at each start and every restart would add a series. A point that needs telling apart needs an attribute that says how.
- Percentiles are only as fine as the sender's bucket bounds.
