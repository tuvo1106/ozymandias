#!/usr/bin/env bash
# What the SDK adds to app-python's (shikomi) request latency, with ozymandias healthy and in each failure
# state (docs/plan/M7-hardening.md §9). Runs three copies of the app's API from APP_BACKEND, two with the
# SDK off and one with it on, against one database, and an ozyd and agent of its own.
#
#   APP_BACKEND=/path/to/backend DATABASE_URL=... REDIS_URL=... scripts/demo/app-python-latency.sh
#   LAT_SECONDS=60 LAT_WORKERS=1 LAT_STATES="healthy agent-stopped agent-frozen ozyd-down slow-disk"
#   LAT_VARIANTS="notrace:OZY_TRACE_ENABLED=false"   more copies with the SDK on, each with settings of its own
#
# The database must be migrated, seeded (`app.cli seed`, `seed-dev-user`) and a throwaway. Run `make build` first.
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"
: "${APP_BACKEND:?}" "${DATABASE_URL:?}" "${REDIS_URL:?}"
export DATABASE_URL REDIS_URL JWT_ACCESS_TTL_SECONDS=7200
# SDK settings from the caller's shell would turn it on in the "off" copies, and hide its cost.
for v in $(compgen -v OZY_); do unset "$v"; done

go build -tags faultinject -o "$WORK/ozyd-fault" ./cmd/ozyd || fail "could not build ozyd with the fault hook"
OZYD_BIN=$WORK/ozyd-fault
FAULTS=$WORK/faults
P=$((PORT_BASE + 5))

app() { # <port> [VAR=value ...]
  local port=$1; shift
  (cd "$APP_BACKEND" && exec env "$@" .venv/bin/uvicorn app.main:app --port "$port" --log-level warning --no-access-log) >>"$WORK/app-$port.log" 2>&1 &
  BG_PIDS="$BG_PIDS $!"
}
start_all() {
  start_ozyd OZY_FAULT_FSYNC_FILE="$FAULTS"
  wait_ready "$OZYD_URL/readyz" || fail "ozyd never became ready"
  start_agent OZY_AGENT_FORWARDER_BUFFER_PATH="$WORK/buffer"
  wait_ready "$AGENT_URL/healthz" || fail "the agent never became healthy"
}
measure() {
  scripts/bench/app-latency.py --label "$1" --seconds "${LAT_SECONDS:-60}" --workers "${LAT_WORKERS:-1}" \
    --path /api/v1/problems --path /api/v1/problems/trim-price-band --path /api/v1/problems/facets \
    off=http://127.0.0.1:$P control=http://127.0.0.1:$((P + 1)) on=http://127.0.0.1:$((P + 2)) $EXTRA || fail "the measurement failed"
}

start_all
# Empty, not only unset: the app may also read the setting from a .env file.
app "$P" OZY_AGENT_HOST=
app $((P + 1)) OZY_AGENT_HOST=
app $((P + 2)) OZY_AGENT_HOST=127.0.0.1 OZY_STATSD_PORT="$AGENT_UDP_PORT" OZY_TRACE_PORT="$AGENT_HTTP_PORT"
n=3 EXTRA=""
for v in ${LAT_VARIANTS:-}; do
  app $((P + n)) OZY_AGENT_HOST=127.0.0.1 OZY_STATSD_PORT="$AGENT_UDP_PORT" OZY_TRACE_PORT="$AGENT_HTTP_PORT" "${v#*:}"
  EXTRA="$EXTRA ${v%%:*}=http://127.0.0.1:$((P + n))"; n=$((n + 1))
done
for ((i = 0; i < n; i++)); do wait_ready "http://127.0.0.1:$((P + i))/api/v1/healthz" 30 || { tail -5 "$WORK/app-$((P + i)).log"; fail "app copy $i never became healthy"; }; done

# The problem pages need a login. The user is the app's own documented dev user; the copies share a signing key.
APP_TOKEN=$(curl -fsS -X POST "http://127.0.0.1:$P/api/v1/auth/login" -H 'Content-Type: application/json' \
  -d "{\"email\":\"${APP_USER:-dev@example.com}\",\"password\":\"${APP_PASSWORD:-devpassword}\"}" |
  python3 -c 'import json, sys; print(json.load(sys.stdin)["access_token"])') || fail "could not log in to the app"
export APP_TOKEN

for state in ${LAT_STATES:-healthy agent-stopped agent-frozen ozyd-down slow-disk}; do
  case $state in
    healthy)
      measure healthy
      # "On" must mean on: the agent has to have received this app's metrics and traces.
      [[ $(metric "$AGENT_URL" ozy.agent.statsd.messages_received) -gt 0 ]] || fail "the agent got no metrics from the app"
      eventually 30 "ozyd stored no spans from the app" '[[ $(metric "$OZYD_URL" ozy.consumer.spans_stored) -gt 0 ]]'
      echo "  (the agent received $(metric "$AGENT_URL" ozy.agent.statsd.messages_received) messages, ozyd stored $(metric "$OZYD_URL" ozy.consumer.spans_stored) spans)" ;;
    agent-stopped)
      kill -KILL "$AGENT_PID"; wait "$AGENT_PID" 2>/dev/null || true; AGENT_PID=""
      measure agent-stopped
      start_agent OZY_AGENT_FORWARDER_BUFFER_PATH="$WORK/buffer"; wait_ready "$AGENT_URL/healthz" || fail "the agent did not restart" ;;
    agent-frozen) # the kernel still accepts connections and datagrams for it; nothing answers
      kill -STOP "$AGENT_PID"; measure agent-frozen; kill -CONT "$AGENT_PID" ;;
    ozyd-down)
      kill9_ozyd; measure ozyd-down
      start_ozyd OZY_FAULT_FSYNC_FILE="$FAULTS"; wait_ready "$OZYD_URL/readyz" 30 || fail "ozyd did not come back" ;;
    slow-disk)
      echo "/ 2000ms" >"$FAULTS"; measure slow-disk; rm -f "$FAULTS" ;;
    *) fail "unknown state $state" ;;
  esac
done
