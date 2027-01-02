# Changelog

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **A visual architecture guide** in `docs/architecture/`: a map of the system and 12 sequence diagrams of its major flows. Open `index.html` from a clone.

### Changed

- **The Python SDK is version 0.3.0**, so that an app with a vendored 0.2.0 wheel takes the new one: `uv` keeps a wheel whose version did not change.

### Fixed

- **Python SDK: values from a failed SQL statement or Redis command could reach a trace** through the error on the request span. Traces already stored keep them until they expire.
- **Flame graph:** work that outlasts its web request, such as a background task, is drawn at its real time and not reported as clock skew. Rows no longer overlap beside a queue job.
- **Python SDK:** a request's time no longer includes its background tasks (Starlette, FastAPI), and a redirect to a host that is not allowed does not carry the trace headers.
- **SDKs:** a span with a `resource` that is not text no longer loses its trace, and a cancelled `httpx` or arq call has its span. The rest is in `sdk/python/CHANGELOG.md` and `sdk/node/CHANGELOG.md`.
- The flame graph repaints when the system theme changes. It kept the old colours until something else redrew it.
- An agent that fails to start, or is closed without running, closes its disk buffer.
- A start of ozyd that failed on an unreadable tag rule, in queued mode, left the queue open. It matters only to a program that embeds
  the server and tries again: the process otherwise exits.

## [0.8.0] - 2026-12-28

Milestone M8, "Open it up", and the UI remodel. **Upgrading:** `make up` now publishes port 4318 for OpenTelemetry; set `OZY_OTLP_PORT` if something else uses it.

### Added

- **OpenTelemetry apps can send traces and logs with no ozymandias SDK**: the agent serves OTLP over HTTP on `:4318`, protobuf and JSON, when
  `otlp.enabled` is on (it is in `make up` and `make dev`; compose now publishes port 4318, `OZY_OTLP_PORT` to change it). See docs/operations.md, "OpenTelemetry".
- **OpenTelemetry metrics** (`/v1/metrics`): gauges, sums and histograms with explicit buckets, which can be queried for percentiles (ADR-0071, ADR-0072).
- **Both SDKs send and read W3C `traceparent`**, so services on our SDKs and on OpenTelemetry appear in one trace. The trace is the caller's; the
  sampling decision is ours and travels in `tracestate` (ADR-0070).
- **`examples/otel-app`**, an app on stock OpenTelemetry, and **`make examples`**: CI runs all five examples and checks that each
  one's metric arrives and its log leads to its trace. The Express, Go and shell examples now send all three.
- **A dry run of publishing the SDKs** (`scripts/publish-sdk.sh`, and a workflow): build, install into a clean app, use it, and let the
  registry's own client check it. Nothing is uploaded ([docs/sdk/publishing.md](docs/sdk/publishing.md)).
- **Rails and Sidekiq logs link to their traces** when the app adds `trace_id=…` to its log tags or job context ([operations](docs/operations.md#opentelemetry)).
- **API keys page** (`/keys`, when auth is on): what each key sent, what was refused, and how near it is to its limits. New metrics
  `ozy.intake.key.*`; `GET /api/v1/keys` gains `effective_limits` and `position` **[api]**.
- **`deploy/docker-compose.override.yml`**, if you make one, is applied by `make up` and the other compose targets.
- **Two guides:** [onboarding](docs/onboarding.md) (connect an app, and what works with what) and [extending](docs/extending.md).
- **`make e2e` opens every shipped dashboard in a browser** and fails on a widget with an error, no data or an empty chart. `scripts/seed-dashboards.py` posts the
  synthetic hour of metrics and logs it needs, and is useful for looking at the UI without an app.
- **A comment policy and its check** (ADR-0068): `scripts/check-comments.py`, in pre-commit, `make comments-check` and CI, rejects history wording, TODOs without a link and
  comments over five lines inside a function, on the comment blocks a change touches.
- **A damaged store that was set aside is now watched**: two tiles on the self dashboard and the monitors `ozy-database-set-aside` and
  `ozy-blocks-set-aside`.

### Changed

- **One colour scheme for the whole UI** (docs/plan/ui-remodel.md): every colour is a role with a light and a dark value, a status
  has the same colour on every page, and red is no longer a chart colour. A dark sidebar with icons replaces the old one,
  and Infrastructure, which was never built, leaves it.
- **Dashboards are denser and easier to read**: legends show only what tells lines apart, with avg, max and last; axes use the
  widget's unit and its `yaxis` limits, which were ignored; a tag value keeps its colour across charts; the header is one row; a selector set to
  "All" no longer prints a warning on every widget. The shipped dashboards lose their notes (the text is behind the header's **i** button).
- **Metrics, logs, APM and monitors follow the same design**: the explorer has one legend with avg, min, max and last, the log histogram has a time axis, log and trace
  lists fill the window, and a pressed toggle looks pressed.
- **Passwords in URLs are redacted from logs** (`postgres://user:pw@localhost/db`), a new default rule, `url-password`. Until now they were only hidden
  when the host looked like an email domain.

### Fixed

- **A row Postgres refused was stored with its values.** `DETAIL: Failing row contains (…)` and `Key (…)=(…)` quote the row, and frameworks log
  them whole; the agent now redacts them, for new data only.
- **Sidekiq 8's log lines were not parsed**: its level comes first, in colour. `source: sidekiq` reads both layouts.
- **Container log lines could be lost** when an app wrote to stdout and stderr at almost the same moment. Docker can deliver the two out of
  order, and the agent took the older line for one it had already read.

## [0.7.0] - 2026-12-26

The first tagged release. It covers milestones M0 to M7; the earlier ones were not tagged on their own.

### Added

- **A damaged trace or sketch database no longer stops ozyd or hangs its writes** (M7, ADR-0067): it is set aside whole at startup and an empty one takes over. Damage met by a
  compaction stops that store alone, `/readyz` names it, and a restart heals it. **Fixed with it:** when the disk refused a write, the trace store could acknowledge spans it had not kept, and the sketch store ended ozyd; both now refuse the write and stop. New metrics `ozy.store.quarantined`, `ozy.store.corrupt_reads` and `ozy.store.wal_damaged`, and the drill `scripts/chaos/corrupt-pebble.sh`.
- **`scripts/bench/app-latency.py`** (M7): what the SDK adds to an app's request latency, against a control copy; `scripts/demo/app-python-latency.sh`, `app-python-auth.sh`,
  `app-node-latency.sh` and `app-node-auth.sh` run those two apps through each failure state and with auth on.
- **`scripts/bench/hung-scraper.py`** (M7): whether scrapers that hang slow down the app they scrape.
- **M7 acceptance check**: `scripts/chaos/agent-crash.sh` (an agent killed during an outage delivers what reached its disk buffer), a test that direct and queued
  mode store the same data, redelivery tests for sketches and traces, a fuzz test for the key header, `scripts/bench/footprint.sh`, and a
  capacity planning section in `docs/operations.md`.
- **`scripts/chaos/corrupt-block.sh`** (M7): the damaged-block drill. A real ozyd starts without a damaged block, says so, serves the rest, and serves everything
  again after the runbook's repair; a damaged chunk fails the query. In `make chaos` and the nightly. Also a golden test for the agent's disk buffer format.
- **Benchmarks for spans and the statsd path** (M7 L12): `loadgen -signal spans`, `loadgen -scenario statsd-latency`, `scripts/bench/statsd-latency.sh`, and
  `BENCH_REPEAT` for the run-to-run spread. Results for both pipeline modes on macOS and Linux in `docs/benchmarks.md`. Measurement only.
- **Direct-mode appenders share the WAL fsync** (M7, ADR-0065). `WAL.Sync` is a group commit: concurrent callers share one fsync, and the head and the log store
  now fsync outside their commit locks. One-sample appends went from 4.5 ms at any concurrency to 0.28-0.88 ms (5-16x); large batches gain 1.3-2.2x. An `Append` still
  returns only once its data is durable, but **a sample is now readable for a few milliseconds before it is**: a crash in that window loses a sample a query may have
  shown and nobody was told was stored. A failed fsync fails every caller in its group and stops the log (no fsync of it runs again, including from a rollover, `Cut` or
  `Close`).
- **`make smoke-auth`** (M7): the whole smoke test against a stack with auth on, in a compose project and volumes of its own, plus checks that strangers, wrong
  keys and revoked keys are refused.
- **A damaged TSDB block is quarantined at startup instead of stopping ozyd** (M7, ADR-0064; reverses the old refusal, on the owner's decision). A block whose
  `meta.json`, `index.dat` or `chunks.dat` is damaged (bad checksum or structure, missing or short file, a `chunks.dat` shorter than the index needs, a lost
  `meta.json`) is renamed to `<ulid>.corrupt-<unix>`, never deleted, and ozyd starts and serves the rest. A block of another version and an I/O error still stop
  the start: they say nothing about the block. Loud: an `ERROR` log line with the time range lost, `ozy.tsdb.blocks_quarantined` (counts the directories on disk, so
  it survives a restart), `ozy.tsdb.corrupt_reads` for a chunk that fails its checksum when read. `/readyz` stays 200. Queries over the missing range return less,
  with no marker in the API: alert on the gauge. `CleanTmp` no longer deletes a block that lost its `meta.json`.
- **`scripts/chaos/slow-disk.sh`** (M7): the slow-disk drill, with a fault hook in the `wal` package compiled only under `-tags faultinject` (the shipped ozyd
  has none). It shows that an ack waits for the queue's fsync, that slow stores build a backlog while the queue keeps acknowledging, that ozyd stays ready,
  that the backlog drains by itself, and that a kill during it loses nothing acknowledged. In `all.sh` and so in the nightly run.
- **Power-cut tests for the TSDB and log WALs** (M7): `testutil.SyncTracker` records each WAL file's length at its last fsync and builds the directory a
  power cut would leave, which the stores are then opened on. Shows that `Sync` makes what was appended durable, that appends after it are lost, that a
  partly kept tail never costs what was synced, and that rolled-past segments are covered (the log store also: `NoSync` loses all). Tests only; no change to ozyd.
- **`scripts/bench/wal-sync.sh`** (M7 L12): the series throughput with `storage.wal_sync_on_append` on and off, in both pipeline modes, which
  shows the stores' ceiling is one fsync per `Append` (docs/benchmarks.md). Measurement only; no behaviour change.
- **Intake benchmarks** (M7 L12). `loadgen -scenario intake-latency|intake-throughput` and `scripts/bench/` (`make bench-intake`) compare
  `pipeline.mode` direct and queued, and sweep the queue's group-commit window; results in `docs/benchmarks.md`.
- **Per-key series limits and per-metric tag rules** (M7). A key's `max_series_per_metric` and `max_active_series`
  (and `auth.defaults`) bound the distinct series it has sent in the last hour; a series past the limit is a
  rejection in the `202`, counted in `ozy.intake.rejected{reason:series_per_metric|series_total}`. `PUT
  /api/v1/metrics/tag-config` saves an allow/deny rule that drops tags from a metric at intake
  (`ozy.intake.tags_dropped`). Both act before the queue, so queued mode tells the sender. ADR-0062.
- **Chaos drills** (M7). `scripts/chaos/` holds seven scripted drills that break ozyd, the agent or the
  disk on purpose and assert the outcome: `kill9`, `ozyd-down`, `agent-down`, `udp-flood`, `clock-jump`,
  `cardinality-bomb`, `disk-full`. `make chaos` runs them quickly, `make chaos-long` at acceptance size;
  three run in CI on every push and all nightly. `loadgen` gained `ack-ingest` and `verify`, which check the
  stores against a file of what ozyd acknowledged. Failure runbook in docs/operations.md; ADR-0061.

- **Operability** (M7). `GET /readyz` (public) answers 503 while a store has stopped, the queue
  consumers are not running, or shutdown has begun; `/healthz` is unchanged. The TSDB and the log
  store now stop for good after a failed fsync of their write-ahead log, as the queue does, and say
  so in `/readyz` and `ozy.store.broken{store}`. `http.drain_delay` keeps serving after SIGTERM with
  `/readyz` already 503. With `backup.root` set, `ozyd backup` makes an online, manifest-checked
  backup of every store and `ozyd restore` verifies and restores it into an empty `data_dir`
  (`ozy.backup.*`). A new `ozymandias self` dashboard. ADR-0060; docs/formats/backup.md.
- **API keys and an admin login** (M7). With `auth.enabled: true`, `/v1/*` needs an `X-Ozy-Key`
  and `/api/*`, `/debug/*` need a login (`POST /api/v1/auth/login`, a session cookie, or the
  password as a bearer token); the UI shows a password form. Keys are created, listed and revoked
  at `/api/v1/keys` and are shown once, stored hashed. Per-key limits (requests/s, bytes/s, spans/s,
  log bytes/day) answer `429` with `Retry-After`, counted in `ozy.intake.rejected{reason}`. The agent
  sends `OZYMANDIAS_API_KEY` (`intake.key_env`) and keeps data a `401` refused. Off by default.
  ADR-0059.
- **Queued intake** (M7). `pipeline.mode: queued`, the default, makes `/v1/series`, `/v1/sketches`, `/v1/logs`
  and `/v1/traces` answer `202` once the request is durable in a per-signal queue; one consumer per
  store applies it and commits afterwards, so a crash redelivers rather than loses.
  In queued mode `202` means *durable*, not *queryable*, and what a store later refuses is
  counted (`ozy.consumer.*`) rather than answered. A full topic answers `429` with `Retry-After: 5`.
  New self-metrics: `ozy.queue.{lag_records,lag_seconds,bytes,broken}` per topic and
  `ozy.consumer.*`. ADR-0056; DESIGN.md §17.
- **Agent disk buffer** (M7). With `forwarder.buffer_path` set, payloads that do not fit the agent's
  memory queue while ozyd is unreachable, and those still queued at shutdown, are kept on disk (one
  spool per endpoint, CRC'd, `max_disk_bytes` each, default 512 MiB) and sent oldest first, series
  before sketches before spans, after an outage or a restart. Past the cap the oldest segment is
  dropped and counted. Off by default; on in the compose stack. Log lines never use it (the file is
  their buffer). `ozy.agent.forwarder.{spooled,spool_errors,spool_enabled,spool_bytes,spool_payloads}`.
  ADR-0058, docs/formats/agent-buffer.md.
- **Load shedding and a query limit** (M7). In queued mode a topic at 80% of its cap refuses logs and
  traces with `429` (`Retry-After: 5`); series and sketches follow at 95% (ADR-0057). read requests under `/api/` (GETs and the query/backtest POSTs)
  run at most `query.max_concurrent` (8) at a time, queues `query.max_queue` (32; negative for none) for
  `query.queue_wait` (2 s) and answers `503` beyond that; the live tail is exempt. New: `ozy.intake.shed{topic}`,
  `ozy.query.{in_flight,queued,rejected}`.
- **Log store drops a redelivered batch** (queued mode only, `DedupeHead`). `Append` skips an entry the stream's head already
  holds (same timestamp and encoded log), so a queue redelivery does not show a line twice.
  Identical lines inside one batch are kept.

- **Monitor and service widgets, and a Home that shows them** (M6). Three dashboard
  widget types that draw from their own API rather than metric queries:
  `monitor_summary` (the monitors a tag, status set and name select, worst first),
  `alert_value` (one monitor's status and value, named by uid) and `service_summary`
  (a card per service with req/s, error %, p95, a sparkline and the worst status of
  the monitors tagged `service:<name>`). Home (`/`) now shows the provisioned `home`
  dashboard under ozyd's status: service cards, triggered monitors and ingest health.
  The shipped app-python monitors carry `service:` tags.
- **`GET /api/v1/monitors?states=1`** (M6) adds each running monitor's groups
  (`group`, `tags`, `status`, `value`, worst first), so a page can read every
  monitor's group tags in one request.
- **app-python monitors and demos** (M6). `deploy/monitors/` ships six monitors for the
  Python app: judge queue backlog (with no-data), trace p95 latency by resource, 5xx rate,
  worker error logs, judge sandbox OOM kills and a worker heartbeat no-data (ADR-0053; no
  app-node or app-ruby monitors yet). `scripts/demo/flood-app-python.py` backs the judge
  queue up; `scripts/demo/hysteresis.py` shows a recovery threshold stopping a flapping
  monitor.

- **Monitors UI** (M6). A list sorted worst first with group counts, filters in the URL and
  one-click mute; an editor that validates as you type and backtests the last day, drawing
  the evaluated line, threshold bands, the evaluation window and every transition; a detail
  page with group states, a status timeline, the replayed line under the recorded
  transitions, the notification log, history, test notification and mute; a nav badge for
  triggered monitors and a banner on every page when evaluation stops; and a **Monitor
  events** toggle that marks transitions on dashboard timeseries. The backtest now returns
  the evaluated `series`, totals (`transitions`, `notifications`) and at most 5,000
  `events` (the rest counted in `events_omitted`); validate returns the `window`.
- **Monitors** (M6, backend). Metric and log monitors (`avg(last_5m):<metricql> > 20`,
  `logs("…").rollup("count").last("5m") > 5`) with warning and critical levels,
  recovery thresholds (hysteresis), multi-alert groups, no-data detection,
  min-consecutive-failures, renotify and muting; evaluated behind now (ADR-0047) on a
  jittered, bounded scheduler; state, events and an at-least-once notification outbox in
  `meta.db` (ADR-0048); messages in Go templates proved at save (ADR-0049), each sent to every notifier its template mentions (ADR-0052; a mention inside `{{if}}`, or `@handle` directly after `}}`, is refused at save, with `{{"@"}}` for a literal `@`); webhook,
  Discord, email and log notifiers with secrets only from the environment. API:
  `/api/v1/monitors` (CRUD, mute, states, validate with a dry run, backtest, test
  notification, status; a `problem` field on a monitor whose stored definition no longer compiles), `/api/v1/events`, `/api/v1/notifiers`. Provisioning from
  `provisioning.monitor_paths` (ADR-0050); three ozymandias self-monitors ship in
  `deploy/monitors/`. `ozy.monitor.*` self-metrics including the
  `last_eval_age_seconds` watchdog. Smoke v6 drives a webhook through ALERT and recovery.

- `examples/flask-app` and `examples/express-app`, runnable against the agent, and `examples/README.md`; a WSGI/Flask integration for the Python SDK and a `traceRequests` middleware for Express and `node:http` in the Node SDK.
- Python SDK 0.2.0: the first version with tracing (0.1.0 is metrics and logs only), so an app that vendors the wheel gets a new hash and `uv lock` takes it.
- CI runs the Python SDK's real-arq trace test against a Redis service container.
- `make e2e`: a Playwright test of the APM pages against a seeded native stack (`scripts/seed-traces.py`); opt-in, not in CI (ADR-0046). Fixed a trace list that showed a re-posted trace twice and waterfall bars that did not line up.
- **Tracing** (M5). Span payloads and head-sampling vectors (`pkg/wire`); the agent's trace intake
  (`POST :8126/v1/traces`) computes request/error/latency statistics from every span *before*
  sampling (`trace.<name>.hits|errors|duration`) and keeps traces through priority, error and
  first-seen-resource samplers; ozyd stores them in Pebble (`internal/tracestore`, format in
  docs/formats/tracestore-keys.md) with a service map and retention. API: `/api/v1/traces`,
  `/traces/{id}`, `/service-map`, `/services`, `/services/{service}/resources`. New config
  `traces:` in agent.yaml and ozyd.yaml. ADR-0041 to 0045. `examples/go-app` posts spans with no SDK.
- **Logs** (M4). The agent tails files and container output (label `ozy.logs.enabled=true`), parses
  (json, winston, python, rails with request grouping, grok), redacts secrets, and sends at-least-once;
  ozyd stores them in an index-light store with per-block bloom filters (chunk format v2, ADR-0039/0040),
  and serves `/api/v1/logs`, `/aggregate`, `/facets` and an SSE `/tail`. The **Log Explorer** (`/logs`) has
  search with completion, a status histogram, facets, a virtual list, a detail panel, live tail and saved views.
  `ozy.logstore.*` self-metrics. Python SDK `JSONFormatter`. See docs/operations.md, "Logs".
- **A cap on distinct container names** (`collectors.docker.max_container_names`, default 200).
  Docker mints a generated name per unnamed `docker run`, and each is a series on `container.*`,
  `container.exits` and `container.lifetime`; past the cap the agent reports `container_name:other`
  and counts the folds in `ozy.agent.docker.container_names_folded`. Names a
  `container_name_rewrite` rule groups do not count. ADR-0036.
- **An `app-python` dashboard** for a FastAPI + arq service (M3 §4): requests, errors and
  latency by route, queue depth and age, jobs per minute, judge run durations and verdicts,
  and container CPU, memory and exits. It names no app: service, Compose project and
  environment are template variables. The app's metrics are in `docs/metrics-catalog.md`.
- **Python SDK: ASGI metrics middleware** (M3 §4). `ozy.integrations.asgi.MetricsMiddleware`
  gives any FastAPI or Starlette app request rate, errors and latency by route pattern
  (`http.request.count`, `http.request.duration`) in one line. See docs/sdk/python.md.
- **Host metrics from the agent** (M3 §3, part 1). A collector framework
  runs pull-based sources on a timer, each on its own goroutine with jitter,
  a timeout and its own self-metrics (`ozy.agent.collector.*`), and sends
  their output straight to ozyd. The first collector is `host`: CPU, load,
  memory, swap, disk space, disk I/O, network and uptime as `system.*`
  (docs/metrics-catalog.md), every 15s, configured under `collectors:` in
  `deploy/agent.yaml`. In compose these describe the Docker VM; `make dev`
  reports the Mac.
- **Container metrics from the agent** (M3 §3, part 2). A `docker`
  collector reports each running container's CPU, throttling, memory,
  network, block I/O, pids and uptime (`container.*`) and the running count
  per image, tagged by name, image and compose service; an event watcher
  turns every container exit into `container.exits` (with `exit_code` and
  `oom_killed`) and `container.lifetime`, so containers too short-lived for
  any poll are still counted. `container_name_rewrite` folds many
  short-lived containers into one name. In compose the agent reads the
  Docker VM's socket through the socket's group (ADR-0028: that access is
  root-equivalent).
- **Checks and autodiscovery** (M3 §3, part 3). Configurable collectors
  under `collectors.checks.<check>.instances`, each instance with a `name`
  (which also tags its metrics `instance:<name>`), `interval` and `tags`, and settings a misspelling of which fails startup:
  `openmetrics` (scrape any Prometheus `/metrics` page: counters as rates,
  histograms as bucket counts or as distributions for `p90:`, gauge
  histograms as the spec writes them: `_bucket`, `_gsum`, `_gcount`), `http_check`
  (`network.http.*`: status, latency, TLS days left), `redis` (INFO over
  RESP), `postgres` (via pgx, ADR-0031) and `process` (`system.processes.*`).
  A container can ask for a check with labels (`ozy.check.redis.port=6379`,
  `%%host%%` / `%%port%%` resolved from the container); the check starts and
  stops with it and is tagged like its container.
  `collectors.docker.autodiscovery_network` names the network `%%host%%`
  resolves on. A check's errors, which are logged, name its URL with the
  password and query redacted.
- **Go runtime metrics for the agent**: `ozy.runtime.goroutines`,
  `ozy.runtime.heap_bytes`, `ozy.runtime.gc_runs`.
- **The Metric Summary page** (`/metrics/summary`): every metric by series
  count, highest first, and for one metric the tag keys that make its series,
  most values first. Backed by `GET /api/v1/metrics/cardinality` and
  `GET /api/v1/tags/cardinality`, and by two new `MetricStore` methods,
  `SeriesCounts` and `TagCardinality`, which count distinct series from the
  index — once however many places the TSDB keeps a series in. See
  ADR-0023, docs/api.md and docs/ui.md §2.
- **The Metrics Explorer takes a query.** A metricql box with the dashboard
  editor's completion and inline parse errors replaces M1's pickers; Run (or
  Ctrl/⌘+Enter) charts it, and the URL holds the query that was run
  (`?q=`). A legend table gives each line's last, avg, min and max. M1 links
  (`?metric=&filter=&by=&agg=`) still open: ozyd translates them, and the
  query it ran replaces them in the URL.
  See docs/ui.md §2, ADR-0022.
- **Save to dashboard** from the Metrics Explorer: opens a stored or new
  dashboard in the editor with a timeseries widget for the charted query
  added and unsaved (`?add=` on `/dashboards/{id}/edit` and
  `/dashboards/new`).
- **The dashboard editor** (`/dashboards/{id}/edit`, `/dashboards/new`): a
  12-column grid with drag and keyboard move/resize, a widget panel offering
  exactly the fields each type uses, a live preview drawn by the real widgets,
  JSON import/export, and *Save a copy* for provisioned dashboards and service
  template instances. Fields a type does not use, keys this build does not
  read and values it does not know are shown, never silently dropped or
  replaced; save failures are reported by kind. See docs/ui.md §4.
- **A query editor with completion and inline parse errors**: aggregators,
  functions and modifiers from the parser's own vocabulary (generated from
  `internal/query/metricql`, ADR-0021), metrics and tag keys/values from the
  store, `$variables` from the dashboard; the character
  `POST /api/v1/query/validate` names is underlined.
- A warning every widget on a dashboard carries is said once above the grid.
- A `table` colours its cells by its `conditional_formats`.

- **Dashboards are on screen.** `/dashboards` lists what is stored and every
  service a template covers; `/dashboards/{id}` and
  `/dashboards/service/{name}` draw one on the twelve-column grid the definition
  describes, with all six widget types — `timeseries`, `query_value`,
  `toplist`, `table`, `note` and `heatmap`. One selector per template variable,
  one time picker and one auto-refresh toggle for the whole page, all of it in
  the URL so a link shows the other person what you were looking at. Charts
  share a crosshair, the heatmap included. A page is **one** batch request for
  its line charts plus one per heatmap, and a refused query draws inside its own
  widget — beside whatever else that widget had to show — rather than blanking
  the page (ADR-0017). A widget type this build does not know says so in its own
  frame instead of taking the application down, which is what an older UI and a
  newer `ozyd` look like; so does a `reducer` it does not know, rather than
  dropping the row and leaving a short ranking that reads as a complete one. A
  `note`'s markdown is rendered as text, not HTML: anybody who can POST a
  dashboard can write one. Read the pages in `docs/ui.md`.
- **The heatmap widget draws the sketch itself**, not a percentile taken from
  it: a column per bucket, a band per bin, brightness logarithmic in how many
  observations fell there, and a real gap where nothing was recorded. Set
  `"yaxis": {"scale": "log"}` on one — a sketch's bins are geometric, so on a
  linear axis a latency distribution from 4 ms to 2 s lands in the bottom
  fraction of a percent of the chart. A log axis has no position for the zero
  bin or for a negative observation, so those are counted out and named in
  words instead of quietly turning the axis linear. The widget also says how
  accurate the bands are (α = (γ-1)/(γ+1), worst bucket) and how many groups a
  `by` matched that it is not the place to draw.
- **A dashboard per service, without anybody writing JSON for it.** A definition
  with `"template": true` is served instantiated rather than as itself:
  `GET /api/v1/dashboards/service/{name}` binds its `service` variable to one
  service and answers every template, and `GET /api/v1/dashboards/services` lists
  the names to offer. `deploy/dashboards/service.json` is the shipped template —
  throughput, 5xx rate, p95 latency and a latency heatmap from the
  `http.request.*` metrics every SDK sends. Its 5xx rate is a chart rather than
  a number, because an empty selection produces no series rather than a series
  of zeros: as a number a healthy service renders an empty square, which reads
  as "broken". `docs/dashboards.md` says so where somebody writing a template
  will read it.
  Instantiation **binds** the variable rather than rewriting `$service` in the
  query text, so the definition a reader sees and the query the server runs stay
  the same string. The services are the tag values of the metrics the templates
  themselves query — *not* "seen in the last day" as the plan asked for, which
  nothing in ozymandias can answer: the tag index takes no time range and the
  metadata database tracks metrics rather than services (ADR-0020, and the M3
  spec is amended). So a service that stopped reporting is listed until its
  series fall out of retention, and a service that reports none of a template's
  metrics is not listed at all — its instance would be a grid of empty charts.
  An unknown name is a `404` rather than that grid, because a typo in a runbook's
  URL reads as "the service is down". Discovery is capped at 500 *distinct*
  tag-index lookups and 1000 services per request, and says `"truncated": true`
  when it hits either — uncapped, one `GET` could ask the store about every
  metric of every template, and nothing bounds how many templates exist.
  Lookups are memoized across templates, which are expected to overlap, and a
  request for one service stops as soon as that service turns up.
- **The distribution behind a metric, not just a number from it.**
  `GET|POST /api/v1/query/sketch` answers a new `dist:` aggregator —
  `dist:http.request.latency{service:api} by {route}` — with the merged sketch
  per bucket, as bins, which is what a heatmap draws. Each bin is
  `[lower, upper, count]`: resolved value bounds rather than the sketch's bucket
  index, in value order, with zero in a bin of its own and negatives reversed so
  the axis is not mirrored. `count`, `sum`, `min` and `max` come along exactly,
  beside the approximate shape, and each bucket reports its own `gamma` — the
  error bar on its bins — because two groups can legitimately carry different
  relative accuracies and one number for the response would describe the first
  and be applied to the rest.
  A bucket nothing landed in is absent, so a quiet metric does not spend its
  response on 1500 ways of saying nothing happened; a response is refused past
  200000 bins, because a sketch's bin count grows with the ratio between its
  largest and smallest value and nothing about the query shows that.
  `dist:` is an aggregator because merging *is* how a distribution's series
  combine, but its answer is not a number: it has no value on `/api/v1/query`
  and cannot take part in arithmetic, and both refusals name the endpoint that
  does answer it (ADR-0019).
  A **heatmap widget's query must now be `dist:`**, and no other widget's may be:
  `docs/dashboards.md` previously showed a percentile there, which cannot be
  drawn — the endpoint refuses it, and `/api/v1/query` returns one number per
  bucket rather than bins. The validator catches both mismatches when the
  dashboard is saved rather than on every draw. No shipped dashboard used a
  heatmap, so nothing stored changes meaning.

- **A whole dashboard in one request.** `POST /api/v1/query/batch` takes a list
  of queries and one window, interval and set of template variables, and answers
  with one result per query — each with its own `status`, `interval`, `series`,
  `warnings` and, on a failure, a `code` and `error`. The interval is per result
  because `.rollup(method, seconds)` sets the grid of the query it is written on,
  so one batch can hold results on different bucket widths. One broken widget no longer blanks the
  other eleven: the HTTP status describes the request, and whether each *query*
  worked is that query's own business (ADR-0017). The batch shares one
  30-second deadline rather than one per query, because fifty queries of thirty
  seconds each is not a timeout.
  Queries that select the same series are **selected and bucketized once** for
  the whole batch: a query node splits into select-and-reduce, which is cached
  per request, and group-and-aggregate, which is not. Six dashboard-shaped
  queries over a thousand series take 4.9 ms instead of 10.8 ms and ask the
  store once instead of six times. The cache is capped at 16 MiB per request,
  after which the batch keeps answering without sharing (ADR-0018).

- **Dashboards are stored, validated and provisioned.** `GET/POST
  /api/v1/dashboards` and `GET/PUT/DELETE /api/v1/dashboards/{id}`, with the
  definition's JSON specified in [docs/dashboards.md](docs/dashboards.md):
  twelve-column layout, six widget types (`timeseries`, `query_value`,
  `toplist`, `table`, `heatmap`, `note`), template variables, y-axis bounds and
  conditional formats.
  A definition is **validated on the way in and stored verbatim** — byte for
  byte, formatting included — and served back from those bytes rather than from
  a re-encoding, so its key order, every number as written, and any field this
  build does not know about all survive an export from one ozyd and an import
  into another. Whitespace and `<`/`>`/`&` escaping do not: a response is
  compacted and escaped by Go's JSON encoder whatever the stored row looks like.
  The list response carries `count` (the number of rows it could encode, not the
  number in the database) and an always-present `unreadable` array naming any
  row whose stored definition could not be spliced. A definition containing
  `id`, `provisioned`, `created_at` or `updated_at` is refused rather than
  served, because those are the database's and a response cannot carry a key
  twice and still mean one thing to every parser.
  Validation refuses what is certain to fail later: a query that does not parse,
  an unknown widget type, a layout off the grid, a field belonging to another
  type, and — the one that cannot be checked one widget at a time — a `$var` no
  `template_vars` entry declares. It deliberately does *not* run the queries: a
  dashboard for a service that has not shipped yet is a legitimate dashboard,
  and saving one should not depend on the data being there.
- **Dashboards-as-code.** Directories in `provisioning.paths` are read at
  startup and upserted by the definition's `uid`, so an app repo keeps its own
  dashboards in git and mounts the directory. Such a dashboard is read-only over
  HTTP (`409`, saying to edit the file) because provisioning runs again at every
  restart and would otherwise silently undo the edit.
  **One bad file does not stop the others, or startup** — the directories come
  from config and an app mounts its own, so one team's typo must not be an
  outage for everybody's monitoring at the moment monitoring is most wanted.
  Failures are logged with the path and counted. An unchanged file is not a
  write, so `updated_at` keeps meaning what it says across restarts.
- **A first `Home` dashboard** (`deploy/dashboards/home.json`), baked into the
  image: ingest rate, refusals, store and head size, per-agent throughput.
- **A template variable's name is now case-insensitive end to end.** The lexer
  lower-cases a `$name` as it reads one, exactly as it does a tag key, and the
  query API lower-cases both the `var.<name>` parameters and a JSON `vars`
  object's keys. Previously the lexer kept the case while the dashboard
  validator folded it, so a dashboard declaring `env` and querying `$Env`
  validated and *then* failed to render on every widget with "$Env is not
  bound" — and nothing between the two was positioned to notice.
- **`metricql.Walk` and `metricql.Variables`** are exported, so more than one
  caller can ask a question of a whole expression. The evaluator's private
  traversal is gone in favour of the shared one; `Variables` is what lets a
  dashboard's `$vars` be checked against its declarations.

- **`/api/v1/query` speaks the query language.** `?q=` takes any metricql
  expression, so a rate, a ratio of two queries, a `top(…)` or a percentile is
  now one request where M1 could only select-group-aggregate one metric.
  `POST /api/v1/query` takes the same request as JSON, because a generated
  dashboard query outgrows a URL. `var.<name>=` (repeated, for a multi-select)
  binds the query's template variables.
  Responses carry three new fields: `query`, the canonical spelling of what was
  actually evaluated; `scope` on each series, so every client names a line the
  same way instead of each inventing its own join of the tags; and `warnings`,
  always present, for what the caller should know but that did not stop the
  query.
- **`POST /api/v1/query/validate`** answers "does this parse, and if not,
  where" with a 1-based column, and `200` either way — it is for an editor
  calling on each keystroke, which wants something to underline rather than an
  exception.
- **A `499` when the caller hangs up.** An editor that re-queries on every
  keystroke abandons requests constantly; each one used to be a `500` and an
  `ERROR query failed` line, which is how a log stops being worth reading.
  Only the *request's* context counts — work that cancelled itself while the
  caller was still waiting has failed, and is still a `500`.
- **A `503`, not a `400`, when a metric's sketches disagree about accuracy.**
  Two writers using different relative accuracies is a property of what is
  stored, and no rewrite of the query fixes it, so telling the caller their
  query was bad sent them looking in the one place the problem was not. The
  message names the metric, because that is what an operator goes looking
  with.

- **The metricql evaluator** (`internal/query/metricql/eval`): an AST now runs
  against the stores. Select, time-aggregate, group, space-aggregate, then fill,
  functions and arithmetic — in that order, because a fleet-wide rate is the sum
  of each host's rate and a fleet-wide p95 is the quantile of a merge, and only
  this order gives both. Every aggregator, every rollup method, every fill mode,
  `.as_rate()`/`.as_count()` with the type rules that make them mean something,
  `IN` lists, template variables, and all ten functions including `top`,
  `timeshift` and `histogram_quantile`. Percentiles are answered by merging
  sketches per output bucket, as in M2.
  Every node of one request is evaluated onto one bucket grid, so two
  `.rollup()`s asking for different widths is an error rather than a resample
  ([ADR-0016](docs/adr/0016-one-grid-per-query.md)) — resampling would have to
  either divide or repeat, and both invent data that then looks measured.
  A template variable bound to several values of one key is a *choice*, like
  the `IN` list it stands in for — a dashboard's multi-select means either
  host, not both at once.

- **metricql, the query language** (`internal/query/metricql`, specified in
  [docs/query-language.md](docs/query-language.md)): a lexer, a
  recursive-descent parser, and a printer that turns an AST back into one
  canonical spelling.
  The language is not lexically uniform — `route:/api/items` and `a / b` use
  the same byte for different jobs, and a tag key may contain `-` and `/` —
  so the lexer is pull-based and takes its mode from the parser rather than
  running as a separate pass. AST nodes carry no source positions, which
  makes `parse(print(ast)) == ast` an exact property rather than a comparison
  modulo fields nobody reads; it is checked by `pgregory.net/rapid` and by
  `FuzzParse`. A tag value deliberately cannot contain a brace — in a plain
  `k:v` or inside an `IN` list — so that a missing `}` is an error at the right
  column instead of a query that parses wrongly and silently.

- **Percentiles are real: `p50`, `p75`, `p90`, `p95` and `p99`** on any
  `distribution` metric, and statsd type `d` now means one. Until now `d` was
  a synonym for `h`: the agent computed a p95 locally from a reservoir of at
  most 10,000 samples per bucket and shipped it as a gauge. That number
  describes one host and cannot be combined with another's, so a fleet-wide
  p95 was never available — only the mean of several hosts' p95s, which is a
  different number with no error bound at all. The agent now builds a DDSketch
  per context per bucket and ships it whole on `POST /v1/sketches`
  (wire-protocol §D); a query merges every sketch of every selected series in
  each output bucket and takes the quantile of the result. Merge first,
  quantile second. **Breaking for anyone reading `<metric>.avg`, `.median` or
  `.95percentile` off a `d` metric:** those series are no longer produced —
  `<metric>.count`, `.sum`, `.min` and `.max` are, and they are exact rather
  than estimated. Type `h` is unchanged.
- **`internal/sketchstore`**, a Pebble-backed store for those sketches under
  `data_dir/sketches/`, independent of `storage.metric_store` so percentiles
  work on either engine. Keyed by a hash of the series rather than by an
  assigned id ([ADR-0015](docs/adr/0015-sketch-storage-and-identity.md)):
  the TSDB's ids are not stable identity, since the head forgets a series when
  it truncates and gives it a new one when it reappears. Retention uses the
  existing `storage.retention` window, sweeps hourly, and runs one
  `storage.block_range` behind the TSDB's — which expires whole blocks, so a
  `.count` outlives the cutoff and a sketch must outlive it too, or `p95`
  goes null under a line the count chart still draws. The value layout is
  specified byte for byte in `docs/formats/sketch.md` and pinned by a golden
  file.

- **DDSketch (`internal/sketch`)** — the quantile sketch M2 part two is built
  on. Percentiles do not average, so a p95 cannot be computed from per-host
  p95s; a sketch can be merged, which is what makes `p95 by {route}` across a
  fleet answerable at all. Buckets are geometric (`k = ceil(log_gamma v)`), so
  the error is *relative*: every estimate is within 1% of the true value
  whether it lands at 3ms or 30s, on a store that is 2048 buckets wide
  regardless of how many observations it has seen. Merging is bucket-wise
  addition and therefore exact and order-independent; count, sum, min and max
  are carried alongside and are not approximations. Values beyond what the
  store can index collapse into the lowest bucket — the end nobody queries —
  and the package is not concurrency-safe, by design: one owner per sketch.
  The decoder entry points (`AddBin`, `SetAggregates`) validate and return an
  error rather than absorbing what they are handed: they will be fed bytes
  from another process, where a NaN count or an out-of-range bucket index is
  the difference between a rejected payload and a sketch that answers every
  percentile confidently and wrongly.

- **Boundary tests for the chunk encoder's delta-of-delta buckets**, found by a
  one-off mutation-testing run over `internal/tsdb/chunkenc`. A delta-of-delta
  filed one bucket too wide still decodes to the right number — it only spends
  more bits — so no round-trip test could see it. The new tests assert the
  *cost in bits* of every bucket edge, which is what the bucket is, plus the
  duplicate-timestamp case on the delta-of-delta path, which the existing table
  covered for the first two samples but not the third.
- **A boundary test for the chunk encoder's leading-zero clamp.** The count is
  stored in five bits, so 32 or more is clamped to 31; at exactly 32 an
  unclamped write keeps only the low five bits and stores it as 0, and the
  decoder then rebuilds the value against a window 32 bits too wide. It turns
  a value just above 1.0 into exactly -1.0. It needs the XOR of two consecutive
  values to land in [2^31, 2^32), which neither the property test nor the
  fuzzer had hit.
- `SECURITY.md` and `CODE_OF_CONDUCT.md`.

- **Samples are append-only** (ADR-0011). A sample at or before a series' newest timestamp is
  rejected and reported in `AppendResult.Rejected` instead of overwriting it; an exact repeat
  of the newest sample stays a no-op, so at-least-once agent retries are still safe. The naive
  SQLite store previously did last-write-wins and now matches, because the M2 TSDB stores
  samples in append-only Gorilla chunks and physically cannot overwrite one.
- **The real TSDB (M2).** Gorilla-compressed chunks, a segmented write-ahead log, an
  inverted index, an in-memory head, immutable on-disk blocks and leveled compaction, tied
  together by `internal/tsdb/db` behind the existing `MetricStore` interface. It is now the
  default metric store; `storage.metric_store: naive` selects the M1 SQLite store, which is
  kept as the differential-test oracle and as an escape hatch.
- `storage.*` configuration: block range, retention, disk cap, cardinality limit and WAL
  sync policy, each with a `OZY_STORAGE_*` override (see `docs/operations.md`).
- `ozy.tsdb.*` self-metrics: rejected samples, head size, block count and disk usage.
- `ozy.tsdb.wal_syncs`: write-ahead log flushes since startup. Monotonic, so its
  *rate* is the signal — a flat stretch means acknowledged samples are staying in
  the page cache longer than `wal_sync_interval`.
- A 50-iteration crash loop (real `SIGKILL`s of a child process), a 72-hour fake-clock
  lifecycle test, a concurrency stress test, format goldens and fuzz targets for the chunk
  and WAL decoders. Between those and three rounds of code review they found nine ways an
  acknowledged sample could be lost, two ways disk could leak, one way a metadata query
  could kill the process and one way shutdown could panic; all are fixed, and none ever
  shipped. See `docs/notes/M2.md`.
- `wal.Repair`, run before the log is opened for writing: a torn tail is now removed rather
  than left for the next append to queue up behind.

- **Metrics, end to end (M1).** An extended StatsD counter sent from an app is aggregated by the
  agent, forwarded to `ozyd`, stored, and queried back through the UI.
- `pkg/wire`: the shared name/tag rules and the `/v1/series` payload, with goldens both SDKs
  and the Go code load, so the three implementations cannot drift.
- Agent statsd server: a zero-allocation extended StatsD parser (45 ns/line), multiple UDP readers
  feeding workers through a bounded queue that drops and counts rather than growing.
- Agent aggregator: sharded contexts, 10s buckets, sample-rate scaling, counter zero-fill with
  expiry, gauge last-write-wins, histogram reservoir with `.avg`/`.min`/`.max`/`.median`/
  `.95percentile`/`.count`, and late samples folded into the oldest open bucket.
- Agent forwarder: payloads split at 5000 series / 2 MiB, gzipped, retried with full-jitter
  backoff honouring `Retry-After`, buffered in a 16 MiB drop-oldest queue, with a final
  delivery attempt on SIGTERM.
- `ozyd` intake `POST /v1/series` with per-series rejection, a metadata DB that pins a
  metric's first-seen type, and the `MetricStore` interface with a naive SQLite implementation.
- Query API `GET /api/v1/query` plus `/metrics`, `/tags` and `/tags/values`, with bucketing,
  grouping and cross-series aggregation; empty buckets serialize as `null`.
- Metrics Explorer UI at `/metrics/explorer`: autocomplete, filter chips, group-by, aggregator,
  time range, auto-refresh and a uPlot chart, with the query state in the URL.
- Zero-dependency SDKs: `sdk/python` (Python ≥ 3.12) and `sdk/node` (Node ≥ 22, ESM + CJS),
  identical in shape, each wrapped so they cannot throw into the host app.
- Both binaries report their own `ozy.*` metrics through the pipeline, tagged `host:`.
- `cmd/loadgen` (`statsd-flood`) and `examples/cron-script.sh` — a metric from a shell script
  with `nc`, no SDK.
- extended StatsD compatibility goldens captured from datadogpy and hot-shots, with
  `scripts/capture-statsd-compat.sh` to refresh them.
- Docs: DESIGN.md §9 metric write path (with diagram) and §10 aggregation model,
  `docs/benchmarks.md`, the agent config reference and a metric-not-arriving checklist in
  `docs/operations.md`, and M1 learning notes.

- Go module `github.com/tuvo1106/ozymandias`, Makefile entry points, golangci-lint v2 config,
  pre-commit hooks for Go formatting and lint, and CI with the coverage, docs-drift,
  no-app-coupling and fuzz gates from `docs/plan/testing.md` and `documentation.md`.
- `ozyd` and `agent` binaries: `/healthz`, `/debug/vars` self-metrics, graceful shutdown
  on SIGTERM, and a `healthcheck` subcommand for distroless images.
- Layered config (defaults < file < `conf.d` fragments < env) with strict unknown-key
  checking; commented reference files `deploy/ozyd.yaml` and `deploy/agent.yaml`
  (ADR-0009).
- Test support: fake clock, `Eventually`, goroutine-leak checker.
- Web UI shell (Vite, React, TypeScript, Tailwind) embedded in `ozyd`: sidebar with every
  planned section and its milestone, server status on the home page, SPA routing with
  immutable asset caching.
- Docker image (distroless, non-root, ~28 MB, UI embedded) and compose stack; `make up` waits
  until both services are healthy.
- `make smoke`: 14 end-to-end checks against the running stack, including clean exit on SIGTERM.
- `make dev`: both binaries natively plus the Vite dev server, stopped together.
- Docs: DESIGN.md (as built), docs/operations.md, ADRs 0002–0008 and 0010, M0 learning notes.

### Changed

- **The Python SDK queues finished traces as bytes, not as objects.** Queued spans made the host app's garbage collector run full collections more often, which added 1-2 ms to its
  p99 under concurrent load; now 0.2-0.8 ms (`docs/notes/M7.md`). An app gets this with its next SDK update.
- **CI runs as parallel jobs** (ADR-0066), with the same checks as before. `ci` is still the one required check and passes only if every job did.
  `make fuzz FUZZ_SHARD=1/2` runs half of the fuzz targets.
- **Queued mode syncs each store once per consumer batch, before the offset commit** (ADR-0063). The metric, log, trace and sketch
  stores no longer fsync inside every `Append` there; the consumer applies its batch (up to 64 records), syncs, then commits.
  Sustained stored ingest in queued mode rises from about 19k to about 81k points/s and from 18k to 80k log lines/s on the machine
  in docs/benchmarks.md, and the post-burst backlog goes from 42-50 s to 0-6 s. Nothing leaves the queue before it is on disk, as
  before; direct mode is unchanged. `storage.wal_sync_on_append` keeps its meaning (off is still a bounded window). New metrics
  `ozy.consumer.syncs` and `ozy.consumer.sync_errors`.
- **`pipeline.mode` now defaults to `queued`.** A `202` from intake means the data is durable in the queue,
  not that it is queryable yet. Set `pipeline.mode: direct` (or `OZY_PIPELINE_MODE=direct`) for the old behaviour.
  `make smoke`, `make e2e` and the server's end-to-end suite all pass queued (ADR-0061).
- The queue's default group-commit window is 1 ms, not 5 ms: measured on Linux it was faster at
  every concurrency above one producer (ADR-0056).
- **The dashboards API answers `created_at` and `updated_at` in UTC.** They were rendered in the
  server's local zone, so the same row read differently on a server in another zone. No change on a
  server already running in UTC, which a container is.
- **A restarted agent no longer has points refused** (ADR-0029). The new
  agent wrote the bucket its predecessor's final flush had just written,
  and ozyd refused the second point; with short-lived containers exiting,
  that happened on every restart. An agent now stamps nothing before the
  first whole bucket after it started (earlier samples are counted there,
  up to one interval late), and its final flush leaves out buckets that
  have not begun. Those hold what an agent stopped within its first
  interval received, and samples from a client clock running fast: both
  are now lost at shutdown.
- **One machine is one `host` value** (ADR-0025). ozyd has a `hostname`
  setting (`OZY_HOSTNAME`) for the tag on its own metrics, and `make up`,
  `make dev` and `make smoke` give ozyd and the agent the same name from
  `scripts/hostname.sh`: an exported `OZY_HOSTNAME`, else on macOS the
  LocalHostName. It used to be the OS hostname: in compose, a container id
  that changed on every `make up` (24 values after a day, found by the Metric
  Summary page); natively on macOS, `name.local` where the agent said `name`;
  and `hostname -s` itself changes with the network (`Tus-MacBook-Pro` on one,
  `Mac` on another). A configured hostname that cannot be a tag now fails
  startup; it used to become an empty tag that got every self-metric refused.
  So does one with surrounding whitespace or a trailing `:`, which made a tag
  that was not the name (`mac ` beside the agent's `mac`).
  Values recorded before this change stay until retention drops them.

- **`git push` no longer runs `make ci`; GitHub Actions is the full gate**
  (ADR-0024). The pre-push hook ran the whole gate on every push, a duplicate
  of the required `ci` check every merge already waits for, and held all ten
  cores for about 140 s. pre-commit is unchanged. Run `make ci` by hand before
  opening a PR: on macOS it now runs at background priority (`taskpolicy -c
  background`, the efficiency cores), about 207 s and cool;
  `CI_PRIORITY=full make ci` is the old fast, hot run.
- **`conditional_formats` is refused outside `query_value` and `table`.** A
  timeseries, toplist or heatmap accepted them and drew nothing; the rule in
  docs/dashboards.md ("a field that belongs to another type is an error") now
  holds for them too. What that does to a definition that already has one:
  an ordinary stored dashboard still loads (a stored row is served without
  being re-validated), but saving it again needs the field removed — the
  editor lists it for removal. A **template**, though, is re-validated every
  time it is instantiated, so a stored template carrying one stops producing
  service dashboards (it is listed in `unreadable` and logged), and a
  provisioning file carrying one fails to provision. Remove the field from the
  file or the row.
- **The M1 query parameters are translated, not reimplemented.**
  `metric`/`filter`/`by`/`agg` are now written out as a metricql query and run
  through the one evaluator; `internal/query/simple` is gone. The response's
  `query` field shows the translation, which is how somebody migrating finds
  out what to type. Three behaviours moved with it. A bare `k` filter term
  ("has the tag `k` with no value") has no spelling in the query language, so
  it is widened to `k:*` and a warning says so. A query's time range has no cap of its own; the
  evaluator's 30-second wall-clock budget bounds the work without guessing how much data a day holds. The bucket cap is
  1500, down from 10,000 — already more points than a chart draws. And one
  limit is new: a query node selects at most 1000 series, where M1 would
  happily aggregate a hundred thousand into one line. A bare query on a
  high-cardinality metric that used to draw a chart now asks for a narrower
  filter or a `by`.
  Every piece of a structured request is now validated against the parser's own
  rules before it is interpolated, because that path builds a program out of
  strings the caller sent: an `agg` of `x{*}} + sum:other{*`, or a tag value
  containing a brace, is refused rather than run.
- **The project is now `ozymandias`, and the repo is public** (ADR-0012). The
  working name it carried while the repo was private was a pun on a commercial
  product — not a name to publish under. Everything typed uses the short token
  `ozy`: binaries
  `ozyd` and `agent`, env prefixes `OZY_` and `OZY_AGENT_`, self-metrics `ozy.*`,
  wire headers `X-Ozy-*`, SDK packages `ozy`, config at `/etc/ozy`, data at
  `./data/ozyd`. **Breaking for every existing deployment:** re-create the config
  from `deploy/ozyd.yaml` and `deploy/agent.yaml`.
- **Block magic is now `OZCH`/`OZIX`.** Blocks written by earlier builds cannot
  be read; there is no migration, by choice.
- **The wire dialect is described as "extended StatsD"** rather than by the
  vendor name for the same grammar. The protocol is unchanged and the
  compatibility captures from `datadogpy` and `hot-shots` still pass.
- **The workflows' actions are current again, and stay that way.** Five had
  fallen far enough behind that GitHub was force-running them on a newer Node
  than they declared: checkout v4→v7, setup-go v5→v7, setup-node v4→v7,
  setup-uv v5→v10, golangci-lint-action v8→v9. A grouped monthly Dependabot
  config now watches them, so the next drift arrives as one pull request
  rather than as a warning nobody is reading. `ubuntu-latest` is kept on
  purpose through the Ubuntu 26 migration; the reasoning is in the workflow.
- **CI no longer lets the runner image choose a toolchain.** Go and Node were
  already pinned by `go.mod` and `web/.nvmrc`; uv, the Python interpreter and
  golangci-lint were not, so the SDK's 90% coverage gate could move to a
  different interpreter with no commit to this repo and surface as a red
  required check on an unrelated pull request. They are now
  `sdk/python/.tool-versions`, `sdk/python/.python-version` and
  `.golangci-lint-version`. `make lint` and `make sdk-check` warn — they do not
  fail — when the local binary differs from the one CI uses, so the pre-push
  gate and CI can no longer disagree silently.
- **GitHub Actions runs `make ci` on every pull request** (ADR-0013, supersedes
  ADR-0010) now that public-repo minutes are free — including `make sdk-check`,
  which the metered workflow used to skip, so both SDKs' 90% gates are enforced
  remotely too. The git hooks remain the fast gate.
- **The SDKs stay vendored** (ADR-0014, supersedes ADR-0007) — now because they
  are pre-1.0, not because the repo is private. Git install is documented for
  Python; a first publish would use PyPI `ozy` and npm `@tuvo1106/ozy`.
- The git hooks are the CI (ADR-0010). pre-commit runs lint, race tests with coverage gates,
  docs and coupling checks, and the web typecheck, lint and related tests for whatever is
  staged; pre-push runs the full `make ci`. The GitHub Actions workflow is manual-only.

### Fixed

- **Auth could not be turned on in the compose stack** (M7): `deploy/docker-compose.yml` did not pass `OZY_AUTH_ENABLED` or `OZYMANDIAS_ADMIN_PASSWORD` to
  ozyd. It does now, only when they are set, so a value in `ozyd.yaml` still counts.
- **A discovered check keeps its container's image tags** (#37). If an image tag had been moved to a new build while the container kept running, a check the agent
  then built (after an agent restart, or a rename) was tagged with the image id, so a dashboard filtering on `image_name` lost it. Autodiscovery now inspects the
  container when it builds a check, as the Docker collector does.
- **A service row's p50, p95 and p99 could describe different data.** They are three queries; a sketch bucket
  landing between them gave a p95 with no p50 (the flake behind #68). A request now reads each series'
  sketches once and answers all three from that read.

- **A crash while deleting a block could stop ozyd from starting.** Deletion wrote a
  tombstone and then unlinked the block's files in whatever order the filesystem
  listed them; where the tombstone came before `meta.json`, a crash between the two
  left a block with no `chunks.dat` and no mark, which startup tried to open and
  failed on. `meta.json` (what makes a directory a block) is now unlinked first and
  the directory fsynced before the rest goes, so an interrupted deletion always
  leaves either a marked block or remains startup removes. The crash loop began
  failing this way when CI's runner image changed.

- **APM latency percentiles covered all of history, not the window.** The service
  table's one window-wide bucket started at the epoch, so p50/p95/p99 merged every
  sketch ever stored, and an idle service showed its old p95. A row's numbers
  (requests, errors, percentiles) are now read over exactly the window, so they
  describe the same span; its sparkline still draws whole buckets, as charts do.
  A service with no requests in the window no longer gets a row at all.
- **Rails grouping evicted and flushed tied requests in map order.** Lines that
  share a received time opened groups with equal start times, so the "oldest"
  request evicted at the 1000-group cap, and the order timed-out requests came
  out in, were picked at random. Ties now go by arrival order. This also made
  `TestRails_MemoryIsBounded` fail about once in 300 runs.
- **The APM service table failed for "every environment".** With no `env`, the
  query it built had no selector before `by`, a parse error, so `/api/v1/services`
  answered 500 and the APM landing page showed an error until an env was picked.
- `docs/operations.md` said no-data fires `no_data_timeframe_m` after the newest point; it
  fires after the longer of that and the query window, plus the evaluation delay, since a
  group is absent only once its window is empty.
- **A rotated log file's last lines could be delivered after the new file's.** The agent's
  tailer read each poll's files in inode order, and a filesystem may give the new file the
  lower inode. It now reads oldest first (the file's mtime when first opened, then open order),
  which also holds after a restart mid-rotation or two rotations between scans.
- **Timeseries charts with many series drew a sliver.** The legend wrapped onto many
  lines and took the whole widget; it now takes at most 40% of the chart and scrolls.
- **A rejected append no longer leaves an empty series behind.** The head
  created and indexed a series before applying its samples, so an append that
  stored nothing — every sample out of bounds (a backfill behind a block cut),
  or the WAL write refused (a full disk) — left empty series until the next
  truncation: listed by autocomplete and counted against the per-metric series
  limit, which could then refuse real series. Out-of-bounds samples are now
  rejected before a series is created and are no longer written to the WAL,
  and a series an append created and stored nothing in is forgotten.
- **One unusable dashboard row no longer sinks the whole list.** `GET
  /api/v1/dashboards` encoded every row in one call, so a single definition that
  could not be spliced made the endpoint a `500` — and the list is what a
  dashboard picker is built on, so the blast radius of one hand-edited row was
  "nobody can open anything". Rows are encoded one at a time now; a row that
  cannot be rendered is named in a new always-present `unreadable` array and the
  reason is logged with its id, rather than vanishing or taking the others with
  it.

- **A dashboard's stored definition could have overridden its own metadata.**
  The response splices the definition's fields beside the database's `id`,
  `provisioned` and timestamps, and wrote the metadata *first* — with a comment
  claiming that this stopped a definition containing an `id` from overwriting the
  database's. It is the opposite: in JSON the last of two duplicate keys wins, so
  metadata-first meant the definition won. The metadata is written last now, and
  a definition that claims one of those four keys is refused outright — ordering
  alone only works for parsers that keep the last duplicate, which is what the
  ones we have do and not something JSON promises (`encoding/json/v2` rejects
  duplicate object names), and a response whose meaning depends on the reader's
  parser is not an answer. Nothing could reach it — those are not fields of a
  definition and unknown fields are refused on both write paths — so this was an
  imaginary defence rather than a live bug, which is its own kind of problem.
  The row's id and the reason now reach an operator once per row rather than
  once per request: `GET /api/v1/dashboards` is what a dashboard picker polls,
  and an `Error` record per poll for a row that stays broken until somebody
  edits the database buries the rest of the log.

- **A JSON response could be an empty `200`.** `writeJSON` encoded straight to
  the `ResponseWriter`, so the status line was already sent when the encoder
  failed — and the error was discarded. A success the client cannot parse and
  the server never mentions. It now marshals into a buffer first, which makes
  that a `500` with a body, in JSON like every other response. Every endpoint in
  `internal/api` had the failure mode; a provisioned dashboard is what surfaced
  it, because a definition read from a file ends in a newline and the response
  builder assumed its last byte was `}`.
- **A duplicate dashboard `uid` was a `500`.** It is now a `409` naming the uid,
  classified by SQLite's constraint *code* rather than by matching on an error
  message. It is reachable on the import path the docs advertise — export from
  one ozyd, import into another — so it had to be the caller's error.
- **Provisioning could silently take over an API-created dashboard** that
  happened to share a `uid`: it overwrote the definition, flipped `provisioned`
  to 1, and left the API answering `409` to every attempt to restore it. It now
  refuses that file and says which dashboard is in the way — the same reasoning
  that makes a provisioned dashboard read-only, pointed the other way.

- **Eight storage defects from a whole-tree review** (issues #4–#11), all in the
  M2 engine:
  - `block`: a chunk record's length prefix was validated with `used+length+4
    == recLen`, which overflows — a ten-byte uvarint can wrap the sum back onto
    `recLen`, and the slice taken next wrapped too, panicking on data that came
    from `index.dat`. An offset near the top of the range wrapped the same way.
    `chunks.dat` was also the only on-disk decoder in the TSDB with no fuzz
    target, which is why this survived three review rounds; it has one now.
  - `head`: a series record's tag count was bounded by the record length but a
    tag costs two bytes and `tsdb.Tag` is 32, so a record could make the
    decoder reserve 32× its own size — half a gigabyte at the 16 MiB WAL
    ceiling — before parsing a byte. The head's record decoders gained a fuzz
    target too.
  - `head`: an `Append` batch above ~600k samples was encoded as a single WAL
    record and rejected for exceeding `MaxRecordSize`, so a dense intake
    request could never succeed and every retry failed identically. Batches are
    now split across records in one `wal.Log` call, which keeps log order.
  - `db`: `CutBlock` could freeze the head *above* wall-clock time. The cut
    threshold bounds `cutAt` by the head's MaxT, and `wire.MaxFutureSkew`
    accepts samples ten minutes ahead, so with a short `block_range` one
    fast-clocked client made the store reject every real-time sample with
    `ErrOutOfBounds` until the clock caught up.
  - `db`: a failed `block.Open` after a successful `block.Write` left the block
    on disk untracked, and the next tick wrote a second copy of the same
    samples. The cut is now all-or-nothing.
  - `block`: `Delete` fsynced the tombstone but not its directory, so a crash
    mid-unlink could leave a block with missing files and no tombstone — which
    is the one state that stops ozyd starting.
  - `compact`: the run scan stopped at the first block of another level or
    resolution. Once rollups land they interleave with their sources, every run
    would end at length one, and compaction would stop permanently for both
    resolutions. It now skips rather than stops.
  - `config`: `storage.retention: 0` read as "off" (as `max_bytes: 0` does) but
    reached the store as unset and came back as the 15-day default, quietly
    deleting data. It is now rejected, with the negative form named in the
    error.
- **A query landing on a block cut could return a hole** (issue #3). `DB.Select`
  snapshotted the block list, read every block, and only then read the head. A
  cut inside that window publishes its block *after* the snapshot and truncates
  the head *before* the head read, so the block range it moved was in neither
  half of the answer — a successful query, missing a contiguous range, with
  nothing logged. The head is now read first, which is the order the cut's own
  publish-then-truncate sequence was written to be safe against; the samples are
  briefly in both places instead of neither, and the merge deduplicates them.
  Not a durability bug: nothing was ever missing from disk.
- **`FakeClock.Advance` no longer costs one iteration per ticker period.** A
  ticker left behind by a big `Advance` delivers its first missed deadline and
  drops the rest — which the clock already did, one period at a time, re-sorting
  its waiters on each. `TestDB_RetentionCanBeDisabled` advances 10,000 hours
  against a 6s maintenance ticker and spent 249s of the `internal/tsdb/db`
  package's 299s doing it. The package now runs in 42s, with no test removed and
  no assertion changed.
- `make test` now passes `-timeout 25m`. `internal/tsdb/db` costs ~5 minutes
  under `-race` locally and ran 600.06s on a CI runner, which Go's 10-minute
  default killed mid-test.
- **`GET /api/v1/query` no longer panics on an out-of-range `from`/`to`.** The
  bucket count is computed from the raw parameters, and
  `?from=-9223372036854775808&to=1790000000&interval=10` wrapped it negative,
  slipping past the 10,000-bucket cap and reaching a `make([]float64, n)` that
  panicked outright. `from` and `to` are now required to be unix seconds in
  `[0, 253402300799]`, which is what the bucket arithmetic actually assumes.
- **One StatsD line can no longer poison an agent's whole flush.** A sample
  rate is used as its reciprocal, so `x:1|c|@1e-320` passed the `(0,1]` check
  and scaled a single increment to `+Inf` — which never leaves the bucket, and
  which `wire.Point` then refuses to marshal. The parser rejects a rate that
  small, and the aggregator drops any sample whose scaled value is not finite.
- **The forwarder skips a series it cannot encode instead of dropping the
  batch.** One unencodable series used to fail the whole payload, discarding
  every other series in that flush — including the agent's own self-metrics —
  once per interval for as long as the bad input kept arriving.
- **`scripts/check-docs.sh` checks self-metrics again.** Its pattern still
  looked for `ozymandias.*` names, so after the rename it matched none of the
  33 registered metrics and passed whether or not they were documented — in
  the pre-commit hook and in `make ci` alike. It now matches `ozy.*` and fails
  if it ever matches nothing at all.
- **`make sdk-release` no longer aborts on the Python wheel.** The filename
  was hard-coded as `ozymandias-*.whl` while the package is `ozy`, so the
  script announced a file `uv build` had never produced and would have failed
  at the copy the first time app-python was a target. The name now comes from
  `pyproject.toml`, and a mismatch fails at the build step.
- **A re-run of an interrupted WAL truncation no longer loses records.** A
  `Truncate(n)` that published `checkpoint.n` and then died partway through
  deleting the segments it was built from left the next pass — which computes
  the same `n` — rebuilding the checkpoint from the segments that survived and
  renaming over the one that held the rest. Anything that lived only in the
  already-deleted segments was in no block and no log. The rebuild now reads
  the checkpoint at `n` as one of its sources.
- **A chunk that fails to decode fails the read instead of shortening it.**
  `head.Select` stopped at the bad chunk and returned the samples it had,
  which a caller cannot tell from a series that is genuinely that short — and
  its caller is the block cut, which writes a block from that snapshot and
  then truncates the head and the log to match. One decode error dropped that
  chunk and every later chunk of the series from all three. `Head.Select` now
  returns an error, as `block.Block` already did, and a cut that cannot read
  the head is abandoned with everything still in place.
- **The canonical number form on the wire is now one form, not three.**
  wire-protocol.md §A said "the shortest string that round-trips a float64",
  which every implementation satisfied while writing different bytes: Go's
  `strconv` `'g'` turns a byte count of `1048576` into `1.048576e+06`,
  JavaScript's `String` stays positional to `1e21`, and Python's `repr`
  switches at `1e16`. §A now specifies the window (positional in `[1e-4,
  1e16)`, exponent form outside it, exponent padded to two digits), the Go
  writer and the Node SDK implement it, and seven golden cases pin it. Every
  form parsed back to the same float64, so nothing was ever corrupted — but
  the SDKs' promise of identical bytes was not true, and the goldens could
  not catch it because no case fell in the divergent windows.
- **The Node SDK drops a non-numeric value instead of coercing it.** From the
  CJS build, `gauge("queue.depth", null)` recorded a real `0` — as did `[]`,
  while `"5"` recorded `5` — where the Python SDK refuses all three.
- **CI runs the fuzz targets.** The workflow claimed parity with `make ci`
  minus smoke, the crash loop and `fuzz-long`, but `make ci` also runs
  `make fuzz FUZZTIME=10s` and no step did — leaving the guard on the
  corrupt-input decoders enforced only by the local pre-push hook.
- **CI runs on every pull request**, with no `paths-ignore`. `ci` is a required
  status check on `main` now, and a required check that is never *reported* is
  not a check that passed: a skipped workflow leaves the pull request waiting
  on a status that will never arrive, so a docs-only change could never be
  merged. Running it is not a no-op either — `make ci` includes
  `make docs-check`.
- **Compaction deletes its source blocks only once the merged block is
  serving.** `compact.Run` unlinked them before the database had opened the
  merged block or swapped it in, so a failure in either step left blocks gone
  from disk and still in `db.Blocks()` — and the next tick planned the
  identical run and wrote another full copy of the merged block, every tick,
  all of it charged against `MaxBytes`. Deleting is now `compact.DeleteSources`,
  called after the swap, and a source that will not delete is logged and left
  for `dropSuperseded` rather than failing a compaction that has happened.
- **Damage in the last WAL segment is only a torn tail if it reaches the end of
  the file.** Being in the last segment was the whole test, so a bad checksum
  at offset 0 of a 32 MiB segment discarded every record after it with no
  error, no log line and no counter — and `Repair`'s `TruncateTail` then made
  it permanent. A crash can only tear the record being appended, so damage
  with whole records written after it is corruption and is now reported as
  `ErrCorrupt`. Where the damaged record's extent is known (a checksum
  mismatch means every promised byte was there), the bound is exact.
- **Two blocks covering the same time range no longer hide each other.** The
  cross-source merge in `Select` deduplicated only against the last sample it
  had appended, which is correct only if the sources are prefix-ordered in
  time. They are not after a crash between writing a merged block and deleting
  its sources, and will not be once rollup blocks land: every sample the second
  source held for an instant the first had nothing for was dropped. Samples are
  now merged, sorted and deduplicated by timestamp when any source arrives out
  of order, with the oldest source still winning an instant they both claim.
- **Group-commit has its own goroutine.** It shared one select with the
  maintenance pass, so no WAL fsync happened for the whole of a block cut, a
  compaction rewriting three blocks and a retention sweep. With
  `wal_sync_on_append: false` the window an acknowledged sample spends in the
  page cache was therefore not `wal_sync_interval` — as `Options.SyncInterval`
  and `deploy/ozyd.yaml` both say — but the length of the longest pass.
- Config: a YAML file holding only comments loads as empty instead of failing with `EOF`.
- Config: a null value (e.g. `tags:` with every item commented out) merges as absent, so a
  later fragment's list still appends.
- `testutil.FakeClock`: `Stop` and `Reset` discard an unread fire, matching Go 1.23+ timers.

[Unreleased]: https://github.com/tuvo1106/ozymandias/compare/v0.8.0...HEAD
[0.8.0]: https://github.com/tuvo1106/ozymandias/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/tuvo1106/ozymandias/releases/tag/v0.7.0
