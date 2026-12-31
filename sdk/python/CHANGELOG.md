# Changelog

All notable changes to the `ozy` Python SDK are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
package adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed

- **A failed SQLAlchemy statement or Redis command no longer sends the values in it.** The message and stack
  on the spans the error passed through, such as the request, quoted them. Those spans have the
  type and a stack without messages.
- An `httpx` redirect to a host that is not in `inject_hosts` does not carry the trace headers.
- A span whose `resource`, `service` or `name` is a number is sent as text, and any other object as its type's name. On the first span of a trace it used to lose the whole trace.
- An `httpx` request or an arq enqueue that is cancelled, by a timeout for example, has its span.
- A bad `inject_hosts` no longer fails the request. A bare string there is one host.
- A number or boolean in `tags` is sent as text; it used to drop the metric.
- A tag key is limited to 100 bytes, as the agent counts it, not 100 characters.

### Changed

- **The ASGI middlewares time a request until the last of its response is sent.** It used to run until the background tasks were done.
  Their spans stay in the trace. A latency chart drops for the routes that have such tasks.
- A finished trace is encoded at once and queued as bytes. Queued span dicts were tracked by the garbage collector and made the host app
  run full collections more often, which showed in its p99 latency. A chunk that cannot be encoded is now counted in `chunks_dropped`
  when it finishes, not at the next flush.
- No code change: `format_number` already emitted wire-protocol §A's canonical
  number form, and §A now states that rule in its terms. The Node SDK and the
  Go writer were the two that disagreed outside `[1e-4, 1e16)`, and both were
  changed to match this one.

### Added

- **W3C `traceparent`** is sent next to the `x-ozy-*` headers and read when they are absent, so OpenTelemetry services join the trace.
  Its sampled flag is ignored; our decision travels in `tracestate`.
- **WSGI and Flask.** `ozy.integrations.wsgi.MetricsMiddleware` / `TraceMiddleware` record the same
  `http.request.*` metrics and `http.request` span as the ASGI middleware for any WSGI app, timing a
  request until the server closes its body (so streamed responses are timed to the end). The route comes
  from `environ["ozy.route"]`, set by a framework adapter; the new `flask` integration
  (`init(integrations=["flask"])`) is one: it wraps `Flask.wsgi_app`, stamps the matched `url_rule`, and
  names the exception behind a 500 page. A request is counted once even when wrapped twice.
- **Tracing (M5).** `from ozy import tracer`: `trace()` (a `with` / `async with` context manager),
  `wrap()` (sync and async decorator), `start_span()`, `current_span()`, `current_trace_context()`,
  `inject()` / `extract()` for the `x-ozy-*` propagation headers, `wrap_executor()` and `stats()`.
  The active span lives in a `ContextVar` (survives `await`, copied into tasks, not into threads).
  Spans buffer per local root and flush as one chunk (partial past 500 spans, late chunks for spans
  that outlive their root); head sampling is the shared function of the trace id, with the rate from
  `OZY_TRACE_SAMPLE_RATE` and the agent's `rate_by_service`; unsampled traces are still sent. The writer
  is a bounded (1000 chunks, drop-oldest), fork-safe daemon thread posting `POST :8126/v1/traces` with a
  2 s timeout and no retries, draining on exit within 1 s. New config: `OZY_TRACE_ENABLED`,
  `OZY_TRACE_PORT`, `OZY_TRACE_SAMPLE_RATE` and `init(trace_enabled=, trace_port=, trace_sample_rate=,
  integrations=)`. Inert without an agent host.
- `ozy.normalize_path()`, identical to Go's `wire.NormalizePath`, and `Context`, `Span`, `Tracer`,
  `TracerStats` exported from `ozy`.
- Integrations behind a public `Integration` protocol, `register_integration()` and `patch_all()`:
  `ozy.integrations.asgi.TraceMiddleware` (the metrics middleware plus an `http.request` span, one
  middleware for both) and an `asgi` patch for Starlette/FastAPI apps; `sqlalchemy` (statement text,
  never parameters), `redis` (command name, never keys), `httpx` (header injection), `arq`
  (`inject_job_kwargs`, `traced` / `traced_job`, and an `enqueue_job` patch: one trace across the
  queue), and `logging` (`TraceLogFilter` and a record factory stamping `trace_id` / `span_id`).
- `benchmarks/trace_overhead.py`: tracer time and allocations per span, disabled / unsampled / sampled.
- Dev dependencies for the integration tests: `fastapi`, `httpx`, `httpx2`, `sqlalchemy`, `redis`, `arq`.
  The SDK itself still has no runtime dependencies.
- `ozy.integrations.logging.JSONFormatter`: a `logging` formatter that writes one JSON object per
  line (timestamp, level, message, logger, exception, `error.kind`, `trace_id`, `span_id`, service/env/version
  and every `extra=` field), so the agent reads fields rather than parsing text and a traceback is one event.
  It never raises. See docs/sdk/python.md.
- `ozy.integrations.asgi.MetricsMiddleware`: a pure ASGI middleware that records
  `http.request.count` and `http.request.duration` tagged by route pattern, method and
  status. It never raises into a request and is inert until `ozy.init()` enables the client.
- `ozy.init()`, which layers its arguments over the `OZY_*` environment variables.
  With no agent host configured, the SDK is disabled and inert.
- The `ozy.statsd` client: `increment`, `decrement`, `gauge`, `histogram`,
  `distribution`, `timing`, `set`, and `timed` (a context manager and a decorator for sync
  and async functions), plus `flush`, `close` and `stats`.
- Byte-exact extended StatsD formatting per `docs/wire-protocol.md` §A, checked against the shared
  `sdk-cases.json` goldens.
- Newline-coalesced buffering up to 1432 bytes per datagram. A lazily started daemon thread
  flushes every 100 ms, and it restarts in the child after `fork()`. `close()` runs at exit.
- A non-blocking UDP socket, with DNS cached for 60 s. Every error is swallowed and counted,
  and memory stays bounded when the agent is unreachable.
