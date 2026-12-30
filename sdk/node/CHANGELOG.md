# Changelog

All notable changes to the `ozy` Node.js SDK are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this package adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **W3C `traceparent`** is sent next to the `x-ozy-*` headers and read when they are absent, so OpenTelemetry services join the trace.
  Its sampled flag is ignored; our decision travels in `tracestate`.
- **Express and `node:http` servers.** `traceRequests()` is Connect-style middleware that records
  an `http.request` span per request (active for the handlers, so their spans are children) and the
  `http.request.count` / `http.request.duration` metrics with the Python middlewares' names and tags.
  The route is Express's matched pattern behind its routers' base, with a per-middleware cap
  (`maxRoutes`, default 200) that keeps the `route` tag bounded when a mount path holds a parameter.
  A client gone before any header is `499`. `traceErrors()` hands Express's swallowed handler error
  to the span. New `http` integration name; `expressRoute()` is exported for reuse.
- **Tracing (M5).** `tracer.trace / wrap / startSpan / scope / inject / extract / stats / flush`
  on an `AsyncLocalStorage` context; head sampling with the shared BigInt algorithm; a bounded
  (1000 chunks, drop-oldest) writer to `POST /v1/traces` that reads `rate_by_service`, never
  keeps the process alive and flushes on `beforeExit` within 1 s. New config: `OZY_TRACE_ENABLED`,
  `OZY_TRACE_PORT`, `OZY_TRACE_SAMPLE_RATE` (`traceEnabled`, `tracePort`, `traceSampleRate`,
  `integrations` in `init()`).
- **Integrations** behind a public `Integration` interface and `registerIntegration()`:
  `withTelemetry` / `traceRoute` for Next.js App Router handlers, `instrumentSqlite(db)` for
  better-sqlite3, `instrumentFetch({ propagateTo })` (header injection only for allow-listed
  hosts) and `traceFormat()` for winston. There is deliberately no require-hook auto-patcher.
- `normalizePath()` and `sampleKeep()` exports, checked against the shared Go vectors.

### Fixed

- A span whose `resource`, `service` or `name` is not text is sent as text. On the first span of a trace it used to lose the whole trace.
- The inert span of a second copy of the package is not a parent, and no header carries its all-zero trace id.
- An `undefined` or `null` tag is skipped, not sent as the text `undefined`.
- `_top_level`, `_measured` and `_sampling_priority` survive the limit of 50 metrics a span.
- `OZY_*` variables are trimmed: a blank `OZY_AGENT_HOST` leaves the SDK off, as in Python.
- A sample rate below 1e-4 is written in the canonical number form.
- **Numbers outside `[1e-4, 1e16)` now match the Python SDK byte for byte.**
  `formatNumber` was `String(value)`, whose thresholds are JavaScript's own:
  `1e16` came out as `10000000000000000` against Python's `1e+16`, `0.00001`
  as `0.00001` against `1e-05`, and `1e-7` as `1e-7` against `1e-07`. All of
  them parse back to the same float64, so nothing was corrupted — but the two
  SDKs promise each other identical bytes, the shared goldens compare bytes,
  and no golden case fell in those windows to catch it. The canonical form is
  now specified in wire-protocol.md §A and pinned by seven new golden cases.
- **A value that is not a number is dropped and counted, not coerced.**
  `metric()` called `Number(value)` first, so from the CJS build an untyped
  caller's `gauge("queue.depth", null)` recorded a real `0`, as did `[]`, and
  `"5"` recorded `5`. The Python SDK refuses all three. Non-numbers now take
  the same path as NaN and ±Infinity: no datagram, `stats().dropped` goes up.

### Added

- extended StatsD metrics client: `init()` and `statsd.increment`, `decrement`, `gauge`,
  `histogram`, `distribution`, `timing`, `set`, `timed`, `flush`, `close`, `stats`.
- Configuration from `OZY_*` environment variables, overridden by `init()` options.
  Without `OZY_AGENT_HOST` the SDK is a no-op and allocates nothing.
- Client-side sampling, buffering (1432-byte datagrams, 100 ms unref'd flush timer), lazy
  connected UDP socket with a 60 s DNS cache, exit-time flush.
- Process-wide state on `globalThis[Symbol.for("ozy")]`, so duplicate module instances
  (Next.js, ESM + CJS) share one client.
- ESM and CommonJS builds with TypeScript declarations; zero runtime dependencies.
