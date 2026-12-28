# Examples

Small, runnable programs that use ozymandias without being one of the owner's apps. Each sends
metrics, logs and traces through a public surface: an SDK, OpenTelemetry, or the wire protocol.

| Example | What it proves | Run it (with the agent up, e.g. `make dev`) |
|---|---|---|
| [`otel-app`](otel-app) | An app on stock OpenTelemetry, with no ozymandias code: Flask and requests instrumented by `opentelemetry-instrument`, sending protobuf | `cd examples/otel-app && . ./otel.env && uv run opentelemetry-instrument python app.py` (the agent needs `otlp.enabled`) |
| [`go-app`](go-app) | A program with no SDK at all: a UDP datagram, a JSON line and an HTTP POST | `go run ./examples/go-app` |
| [`cron-script.sh`](cron-script.sh) | The same from a shell script, with `nc` and `curl` or `wget` | `sh examples/cron-script.sh [command]` |
| [`flask-app`](flask-app) | The Python SDK on WSGI: the `flask` integration, manual spans, JSON logs carrying `trace_id` | `cd examples/flask-app && OZY_AGENT_HOST=localhost uv run app.py --drive` |
| [`express-app`](express-app) | The Node SDK on Express: `traceRequests`, `instrumentFetch` to a second service, `traceErrors`, JSON logs carrying `trace_id` | `cd examples/express-app && npm install && OZY_AGENT_HOST=localhost node server.mjs --drive` |

`--drive` serves on a free port, sends six requests (200, 200, 200, 404 from a handler, 404 with no
route, 500) inside one trace, and prints that trace's id: open `/apm/traces/<id>` in the UI.

Logs go to stdout or stderr. In a container the agent reads them with the label
`ozy.logs.enabled=true`; otherwise send them to a file it follows (docs/operations.md, "Logs").

**`make examples` runs all five** against an ozyd and agent of its own, and checks that each one's
metric arrived and that its log leads to its trace. It also sends one request from `otel-app` through
`flask-app` and back to `otel-app`, which must be one trace. CI runs it on every PR.
