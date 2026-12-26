# Shared by scripts/demo/app-*-latency.sh. Source it after scripts/chaos/lib.sh; do not run it.
#
# The driver defines `app <port> [VAR=value ...]`, which starts one copy of its app in the background and adds its pid to
# BG_PIDS, and HEALTH_PATH. Then start_copies, set APP_PATHS (and APP_TOKEN or APP_COOKIE), and run_states.
#
#   LAT_SECONDS=60 LAT_WORKERS=1 LAT_STATES="healthy agent-stopped agent-frozen ozyd-down slow-disk"
#   LAT_VARIANTS="notrace:OZY_TRACE_ENABLED=false"   more copies with the SDK on, each with settings of its own

# SDK settings from the caller's shell would turn it on in the "off" copies, and hide its cost.
for v in $(compgen -v OZY_); do unset "$v"; done

go build -tags faultinject -o "$WORK/ozyd-fault" ./cmd/ozyd || fail "could not build ozyd with the fault hook"
OZYD_BIN=$WORK/ozyd-fault
FAULTS=$WORK/faults
P=$((PORT_BASE + 5))

start_all() {
  start_ozyd OZY_FAULT_FSYNC_FILE="$FAULTS"
  wait_ready "$OZYD_URL/readyz" || fail "ozyd never became ready"
  start_agent OZY_AGENT_FORWARDER_BUFFER_PATH="$WORK/buffer"
  wait_ready "$AGENT_URL/healthz" || fail "the agent never became healthy"
}
measure() {
  scripts/bench/app-latency.py --label "$1" --seconds "${LAT_SECONDS:-60}" --workers "${LAT_WORKERS:-1}" \
    $(printf -- '--path %s ' $APP_PATHS) \
    off=http://127.0.0.1:$P control=http://127.0.0.1:$((P + 1)) on=http://127.0.0.1:$((P + 2)) $EXTRA || fail "the measurement failed"
}

# start_copies: ozyd, the agent, and the app three times: SDK off, off again (the control), on.
start_copies() {
  start_all
  # Empty, not only unset: an app may also read the setting from a .env file.
  app "$P" OZY_AGENT_HOST=
  app $((P + 1)) OZY_AGENT_HOST=
  app $((P + 2)) OZY_AGENT_HOST=127.0.0.1 OZY_STATSD_PORT="$AGENT_UDP_PORT" OZY_TRACE_PORT="$AGENT_HTTP_PORT"
  n=3 EXTRA=""
  for v in ${LAT_VARIANTS:-}; do
    app $((P + n)) OZY_AGENT_HOST=127.0.0.1 OZY_STATSD_PORT="$AGENT_UDP_PORT" OZY_TRACE_PORT="$AGENT_HTTP_PORT" "${v#*:}"
    EXTRA="$EXTRA ${v%%:*}=http://127.0.0.1:$((P + n))"; n=$((n + 1))
  done
  for ((i = 0; i < n; i++)); do wait_ready "http://127.0.0.1:$((P + i))$HEALTH_PATH" 30 || { tail -5 "$WORK/app-$((P + i)).log"; fail "app copy $i never became healthy"; }; done
}

run_states() {
  local state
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
}
