# Instrument a new app in 15 minutes

ozymandias needs to know nothing about your app. Pick a way in, set a few variables, and check that
the data arrived. Every path here is run in CI by a program in [`examples/`](../examples/README.md).

You need the stack running (`make up`), and its UI at <http://localhost:9400>.

## 1. Pick a way in

| Your app | Use | Gets you |
|---|---|---|
| Python or Node | [our SDK](#a-our-sdk) | Metrics, traces, logs linked to traces, the service dashboard |
| Any language with OpenTelemetry, or already instrumented with it | [OpenTelemetry](#b-opentelemetry) | Metrics, traces and logs, no ozymandias code |
| Anything else that can open a socket | [the wire protocol](#c-no-sdk) | Whatever you send |
| A program you cannot change | [its container, its log, its `/metrics`](#d-from-the-outside) | Container metrics, logs, checks |

They mix: a trace that passes from an OpenTelemetry service to one on our SDK and back is one trace.

**Where is the agent?** It listens on `:8125/udp` (statsd), `:8126` (traces) and `:4318` (OpenTelemetry).

| Your app runs | Agent host |
|---|---|
| In a container | `agent`, once the container is on the `ozymandias` network (below) |
| On the same machine | `localhost`. Under Colima, UDP does not reach the container: [run the agent natively](operations.md#colima-udp-from-the-mac-doesnt-reach-containers) |

```yaml
# your app's compose file
services:
  web:
    networks: [default, ozymandias]
networks:
  ozymandias:
    external: true
```

## 2. Send something

### A. Our SDK

Install it ([Python](sdk/python.md#install), [Node](sdk/node.md#1-install); neither is on a registry yet), then set four
variables:

```sh
OZY_AGENT_HOST=agent     # unset, the SDK does nothing at all
OZY_SERVICE=shop
OZY_ENV=dev
OZY_VERSION=1.4.0
```

```python
import ozy
ozy.init(integrations=["flask", "logging"])   # before the app is created
```

```js
import { init, traceRequests, traceErrors } from "ozy";
init();
app.use(traceRequests());    // first
app.use(traceErrors());      // after the routes
```

Integrations: [Python](sdk/python.md#integrations), [Node](sdk/node.md#105-integrations).
Complete programs: [`flask-app`](../examples/flask-app/app.py), [`express-app`](../examples/express-app/server.mjs).

### B. OpenTelemetry

```sh
OTEL_SERVICE_NAME=shop
OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=dev,service.version=1.4.0
OTEL_EXPORTER_OTLP_ENDPOINT=http://agent:4318
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf      # gRPC is not served
OTEL_METRIC_EXPORT_INTERVAL=10000
```

Leave sampling at "always on": the agent samples, after counting every request. Details and limits:
[operations.md](operations.md#opentelemetry). Complete program: [`otel-app`](../examples/otel-app/app.py).

### C. No SDK

```sh
# a metric: name:value|type|#tags
printf 'orders.placed:1|c|#service:shop,env:dev' | nc -u -w1 agent 8125
```

A log is a line of JSON on stdout. A trace is a `POST` to `:8126/v1/traces`.
Complete programs: [`cron-script.sh`](../examples/cron-script.sh), [`go-app`](../examples/go-app/main.go).
Every field: [wire-protocol.md](wire-protocol.md). Any extended StatsD client works too.

### D. From the outside

Container CPU, memory and network arrive without any setup. The rest is labels:

```yaml
    labels:
      ozy.logs.enabled: "true"
      ozy.logs.source: json          # or python, postgres, redis, ...
      ozy.logs.service: shop
      # scrape a Prometheus endpoint; the container must be on the ozymandias network
      ozy.check.openmetrics.url: "http://%%host%%:%%port%%/metrics"
```

Other checks (redis, postgres, http, process): [operations.md](operations.md#checks-and-autodiscovery).
A log that is a file, not a container: put it in `deploy/app-logs/`, or set `OZY_APP_LOGS` to its directory
([operations.md](operations.md#logs)).

## 3. Check that it arrived

Send your app a few requests and wait 20 seconds.

| Look at | You should see |
|---|---|
| `/metrics/explorer` | Your metric's name, and `service:shop` among its tags |
| `/apm` | `shop`, with its request rate, errors and latency |
| `/logs` | `service:shop` lines. Open one: its trace link works if the line had a `trace_id` |
| `/dashboards/service/shop` | A dashboard nobody wrote. It needs the `http.request.*` metrics our SDKs send; for an OpenTelemetry app use `/apm` |

**Nothing there?**

1. `curl -s http://localhost:8126/debug/vars` shows what the agent received and refused: look for
   `ozy.agent.statsd.*`, `ozy.agent.traces.*`, `ozy.agent.otlp.*` and `ozy.agent.logs.*`.
2. Nothing received: the address is wrong, or the container is not on the network.
3. Received but not in the UI: `ozy.agent.forwarder.*`, then
   [Troubleshooting](operations.md#troubleshooting).
4. Logs without a trace link: the id has to be a field, not a word in the message. Write JSON.

**One rule about tags: never a value with no limit** (a user id, a URL, an email). Each new value is a new
series, stored and queried for as long as it is kept.

## 4. Make it useful

- **A monitor:** `/monitors/new`. A first one worth having is the rate of `status:5*` requests.
- **Your own dashboard:** build it in the UI, or keep its JSON in your repo and mount the directory
  ([extending.md](extending.md#dashboards-and-monitors-as-code)).
- **A key of its own,** when auth is on. The agent holds one key for everything it forwards. A program that posts to
  ozyd itself should have its own, so that it can be limited and revoked alone
  ([operations.md](operations.md#securing-ozyd)).

## What works with what

| Sender | Metrics | Traces | Logs |
|---|---|---|---|
| Python SDK (3.12+) | ✓ | ✓ | ✓ JSON lines, through the agent |
| Node SDK (22+) | ✓ | ✓ | ✓ your logger's JSON lines, through the agent |
| OpenTelemetry, OTLP/HTTP protobuf or JSON | ✓ gauges, sums, explicit-bucket histograms | ✓ | ✓ |
| OpenTelemetry, OTLP/gRPC | – | – | – |
| Any extended StatsD client | ✓ | – | – |
| Prometheus / OpenMetrics endpoint | ✓ scraped by the agent | – | – |
| Files, container output | – | – | ✓ |

| Trace headers | Read | Sent |
|---|---|---|
| `x-ozy-*` (ours) | ✓ | ✓ |
| W3C `traceparent`, `tracestate` | ✓ | ✓ |
| B3, Jaeger | – | – |

**Versions.** Any SDK 0.x works with any agent that serves `/v1`: within `v1` only additions are made, and a receiver
ignores fields it does not know. The SDKs have version numbers of their own
([extensibility.md](plan/extensibility.md#4-stability-and-versioning)).
