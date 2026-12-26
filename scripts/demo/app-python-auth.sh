#!/usr/bin/env bash
# app-python (shikomi) sending through an agent while ozyd has auth on (docs/plan/M7-hardening.md §9): with a wrong
# key nothing is stored and the app does not notice; with a real one its metrics and traces arrive, the
# spooled ones included. The app itself holds no key: only the agent talks to ozyd.
#
#   APP_BACKEND=/path/to/backend DATABASE_URL=... REDIS_URL=... scripts/demo/app-python-auth.sh
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"
: "${APP_BACKEND:?}" "${DATABASE_URL:?}" "${REDIS_URL:?}"
export DATABASE_URL REDIS_URL

PASSWORD=$(python3 -c 'import secrets; print(secrets.token_urlsafe(24))')
curl() { command curl --config <(printf 'header = "Authorization: Bearer %s"\n' "$PASSWORD") "$@"; } # not in the process list
stored() { metric "$OZYD_URL" "$1"; }
PORT=$((PORT_BASE + 5))
agent_with() { start_agent OZYMANDIAS_API_KEY="$1" OZY_AGENT_FORWARDER_BUFFER_PATH="$WORK/buffer" OZY_AGENT_AGGREGATOR_FLUSH_INTERVAL=1s; wait_ready "$AGENT_URL/healthz" || fail "the agent never became healthy"; }
requests() {
  local i code
  for ((i = 0; i < 40; i++)); do
    code=$(command curl -s -o /dev/null -w '%{http_code}' --max-time 5 -H "Authorization: Bearer $APP_TOKEN" "http://127.0.0.1:$PORT/api/v1/problems") || true
    [[ $code = 200 ]] || fail "the app answered $code"
  done
}

start_ozyd OZY_AUTH_ENABLED=true OZYMANDIAS_ADMIN_PASSWORD="$PASSWORD"
wait_ready "$OZYD_URL/readyz" || fail "ozyd never became ready"
[[ $(command curl -s -o /dev/null -w '%{http_code}' "$OZYD_URL/api/v1/dashboards") = 401 ]] || fail "auth is not on"
agent_with ozy_wrong
(cd "$APP_BACKEND" && exec env OZY_AGENT_HOST=127.0.0.1 OZY_STATSD_PORT="$AGENT_UDP_PORT" OZY_TRACE_PORT="$AGENT_HTTP_PORT" \
  .venv/bin/uvicorn app.main:app --port "$PORT" --log-level warning --no-access-log) >"$WORK/app.log" 2>&1 &
BG_PIDS="$BG_PIDS $!"
wait_ready "http://127.0.0.1:$PORT/api/v1/healthz" 30 || fail "the app never became healthy"

# One login (the app's own documented dev user), then 40 requests: 41 for the metrics to count.
APP_TOKEN=$(command curl -fsS -X POST "http://127.0.0.1:$PORT/api/v1/auth/login" -H 'Content-Type: application/json' \
  -d "{\"email\":\"${APP_USER:-dev@example.com}\",\"password\":\"${APP_PASSWORD:-devpassword}\"}" |
  python3 -c 'import json, sys; print(json.load(sys.stdin)["access_token"])') || fail "could not log in to the app"
requests
# The agent's own metrics are refused from the start, so a refusal proves nothing until the agent holds the
# app's metrics (a count and a duration per request) and traces. Two more refusals after that offered them.
eventually 20 "the agent never got the app's metrics" '[[ $(metric "$AGENT_URL" ozy.agent.statsd.messages_received) -ge 82 ]]'
eventually 20 "the agent never got the app's traces" '[[ $(metric "$AGENT_URL" ozy.agent.traces.chunks_received) -ge 41 ]]'
sleep 2 # the 1 s bucket those metrics are in, and the look for finished ones
BEFORE=$(metric "$AGENT_URL" ozy.agent.forwarder.unauthorized)
eventually 60 "the agent stopped trying to send" '[[ $(metric "$AGENT_URL" ozy.agent.forwarder.unauthorized) -ge $((BEFORE + 2)) ]]'
# The agent sends series before traces, so ask about each endpoint directly too.
for e in series sketches logs traces; do
  [[ $(command curl -s -o /dev/null -w '%{http_code}' -X POST "$OZYD_URL/v1/$e" -H 'X-Ozy-Key: ozy_wrong' -d '{}') = 401 ]] || fail "/v1/$e does not refuse a wrong key"
done
[[ $(stored_sum http.request.count) = 0 ]] || fail "data arrived with a wrong key"
[[ $(stored ozy.consumer.spans_stored) = 0 ]] || fail "spans arrived with a wrong key"
ok "wrong key: ozyd refused the agent, stored nothing from the app, and every request answered 200"

KEY=$(curl -fsS -X POST "$OZYD_URL/api/v1/keys" -d '{"name":"app-demo"}' | python3 -c 'import json, sys; print(json.load(sys.stdin)["key"])') || fail "could not make a key"
kill -TERM "$AGENT_PID"; wait "$AGENT_PID" 2>/dev/null || true; AGENT_PID=""
agent_with "$KEY"
requests
eventually 60 "not every request was counted: $(stored_sum http.request.count) of 81" '[[ $(stored_sum http.request.count) -ge 81 ]]'
[[ $(stored_sum http.request.count) = 81 ]] || fail "81 requests were made and $(stored_sum http.request.count) are stored"
eventually 30 "no spans arrived with a real key" '[[ $(stored ozy.consumer.spans_stored) -gt 0 ]]'
ok "real key: all 81 requests are counted once, the 41 sent under the wrong key included, and $(stored ozy.consumer.spans_stored) spans are stored"
