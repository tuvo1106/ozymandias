#!/usr/bin/env bash
# Runs every program in examples/ against an ozyd and agent of its own (loopback ports, a
# temp directory) and checks that each one's metrics, logs and traces arrived, and that one
# trace can cross from an OpenTelemetry service to an ozymandias SDK service and back
# (docs/plan/extensibility.md §6, §7).
#
# Usage: make examples. Needs uv, node and go.
# shellcheck source=scripts/chaos/lib.sh
. "$(dirname "$0")/chaos/lib.sh"

OTLP_PORT=$((PORT_BASE + 3)); OTEL_APP=$((PORT_BASE + 4)); FLASK_APP=$((PORT_BASE + 5))
mkdir -p "$WORK/conf.d" "$WORK/logs"
cat >"$WORK/conf.d/logs.yaml" <<YAML
logs:
  enabled: true
  scan_interval: 1s
  sources:
    - {type: file, path: "$WORK/logs/flask-example.log", service: flask-example, source: json, start_position: beginning}
    - {type: file, path: "$WORK/logs/express-example.log", service: express-example, source: json, start_position: beginning}
    - {type: file, path: "$WORK/logs/go-example.log", service: go-example, source: json, start_position: beginning}
    - {type: file, path: "$WORK/logs/cron.log", service: cron, source: json, start_position: beginning}
YAML

start_ozyd
wait_ready "$OZYD_URL/healthz" || fail "ozyd did not start"
start_agent OZY_AGENT_CONFD_PATH="$WORK/conf.d" OZY_AGENT_OTLP_ENABLED=true OZY_AGENT_OTLP_ADDR=127.0.0.1:$OTLP_PORT
wait_ready "$AGENT_URL/healthz" || fail "the agent did not start"

export OZY_AGENT_HOST=127.0.0.1 OZY_STATSD_PORT=$AGENT_UDP_PORT OZY_TRACE_PORT=$AGENT_HTTP_PORT

# --- install (npm's preinstall builds the Node SDK) --------------------------------
(cd examples/flask-app && uv sync -q --locked) || fail "flask-app: uv sync"
(cd examples/otel-app && uv sync -q --locked) || fail "otel-app: uv sync"
(cd examples/express-app && npm ci --silent --no-audit --no-fund) || fail "express-app: npm ci"

# --- run ---------------------------------------------------------------------------
# exec, so that the pid the cleanup knows is the server's and not a subshell's.
serve_otel() {
  cd examples/otel-app && . ./otel.env
  export PORT=$OTEL_APP STOCK_URL=http://127.0.0.1:$FLASK_APP OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:$OTLP_PORT
  export OTEL_METRIC_EXPORT_INTERVAL=2000
  exec .venv/bin/opentelemetry-instrument .venv/bin/python app.py >>"$WORK/otel.log" 2>&1
}
serve_flask() {
  cd examples/flask-app
  export PORT=$FLASK_APP PRICE_URL=http://127.0.0.1:$OTEL_APP
  exec .venv/bin/python app.py >>"$WORK/logs/flask-example.log" 2>&1
}
in_background serve_otel
in_background serve_flask
wait_ready "http://127.0.0.1:$OTEL_APP/price/1" 30 || { cat "$WORK/otel.log" >&2; fail "otel-app did not start"; }
wait_ready "http://127.0.0.1:$FLASK_APP/healthz" 30 || fail "flask-app did not start"

order=$(curl -fsS --max-time 10 "http://127.0.0.1:$OTEL_APP/orders/1") || { cat "$WORK/otel.log" >&2; fail "GET /orders/1"; }
[[ $order = *anvil* && $order = *199* ]] || fail "the order did not pass through both services: $order"
(cd examples/express-app && node server.mjs --drive) >"$WORK/logs/express-example.log" || fail "express-app"
(cd examples/go-app && go run .) >"$WORK/logs/go-example.log" || fail "go-app"
JOB=examples sh examples/cron-script.sh >"$WORK/logs/cron.log" || fail "cron-script.sh"

# --- what arrived ------------------------------------------------------------------
# signals <service> <metric> [<metric tag>]: the metric has a value for that tag, and a log
# of the service leads, by its trace_id, to a stored trace with a span of the service.
signals() {
  python3 - "$OZYD_URL" "$@" <<'PY'
import json, sys, time, urllib.parse, urllib.request
base, service, metric = sys.argv[1:4]
tag = sys.argv[4] if len(sys.argv) > 4 else f"service:{service}"
now = int(time.time())
def get(path, **q):
    with urllib.request.urlopen(f"{base}{path}?{urllib.parse.urlencode(q)}", timeout=5) as r:
        return json.load(r)
key, value = tag.split(":")
series = get("/api/v1/query", metric=metric, agg="sum", filter=tag, by=key, **{"from": now - 600, "to": now + 60})
total = sum(p[1] for s in series.get("series", []) for p in s["points"] if p[1])
assert total > 0, f"{metric} {tag}: no data in {json.dumps(series)[:300]}"
logs = get("/api/v1/logs", q=f"service:{service}", **{"from": (now - 600) * 1000, "to": (now + 60) * 1000})["logs"]
ids = {l["trace_id"] for l in logs if l.get("trace_id")}
assert ids, f"{len(logs)} logs of {service}, none with a trace_id"
trace = get(f"/api/v1/traces/{ids.pop()}")
assert service in json.dumps(trace), f"the trace has no span of {service}"
PY
}

# crossing: the order's trace, service by service from the root down.
crossing() {
  python3 - "$OZYD_URL" <<'PY'
import json, sys, time, urllib.request
base, now = sys.argv[1], int(time.time())
def get(path):
    with urllib.request.urlopen(base + path, timeout=5) as r:
        return json.load(r)
logs = get(f"/api/v1/logs?q=service:otel-example&from={(now - 600) * 1000}&to={(now + 60) * 1000}")["logs"]
trace = get("/api/v1/traces/" + next(l["trace_id"] for l in logs if l["message"] == "order placed"))
spans = {s["span_id"]: s for s in trace["spans"]}
def path(s):
    up = spans.get(s.get("parent_id"))
    return (path(up) if up else []) + [s["service"]]
longest = max((path(s) for s in spans.values()), key=len)
hops = [s for i, s in enumerate(longest) if i == 0 or s != longest[i - 1]]
assert hops == ["otel-example", "flask-example", "otel-example"], f"{hops} from {len(spans)} spans"
PY
}

# arrives <what> <command...>: the command succeeds within 40s; if not, say what it said last.
arrives() {
  local what=$1 i; shift
  for ((i = 0; i < 40; i++)); do
    "$@" >/dev/null 2>"$WORK/why" && { ok "$what"; return 0; }
    sleep 1
  done
  fail "$what: $(tail -1 "$WORK/why")"
}

checks=(
  "otel-example orders.placed" "flask-example http.request.count" "express-example http.request.count"
  "go-example example.greetings" "cron cron.job.runs job:examples"
)
for c in "${checks[@]}"; do
  # shellcheck disable=SC2086 # the words are the arguments
  arrives "${c%% *}: its metric, its log and, from the log, its trace" signals $c
done
arrives "one trace: OpenTelemetry → ozymandias SDK → OpenTelemetry" crossing
echo "examples: $pass checks passed"
