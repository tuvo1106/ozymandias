#!/usr/bin/env bash
# L12: statsd packet -> queryable, through the agent and ozyd, on this machine. Most of it is
# the agent's flush interval (10s unless BENCH_FLUSH says otherwise). Run `make build` first.
#
#   scripts/bench/statsd-latency.sh direct
#   BENCH_FLUSH=1s scripts/bench/statsd-latency.sh queued     # whole seconds, as Ns
#
# One mode per call, with its own ports and data, so two can run side by side: the load is a
# few packets a second.
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"

mode=${1:-queued}
case $mode in direct | queued) ;; *) echo "usage: $0 [direct|queued]" >&2; exit 2 ;; esac
FLUSH=${BENCH_FLUSH:-10s}
[[ $FLUSH =~ ^[1-9][0-9]*s$ ]] || { echo "BENCH_FLUSH must be whole seconds, like 10s (got $FLUSH)" >&2; exit 2; }
SECS=${FLUSH%s}

CHAOS_MODE=$mode start_ozyd
wait_ready "$OZYD_URL/readyz" 30 || fail "ozyd did not become ready in $mode mode"
start_agent OZY_AGENT_AGGREGATOR_FLUSH_INTERVAL="$FLUSH"
wait_ready "$AGENT_URL/healthz" 20 || fail "the agent did not start"
# A new agent counts what arrives before its first whole interval in the next one, up to an
# interval late. That is a restart's cost, not the path's, so let that interval begin first.
sleep $((SECS + 1))
echo "== pipeline.mode=$mode, flush every $FLUSH"
"$BIN/loadgen" -scenario statsd-latency -addr "127.0.0.1:$AGENT_UDP_PORT" -ozyd "$OZYD_URL" \
  -n "${BENCH_N:-200}" -duration "${BENCH_DURATION:-$((SECS * 3))s}" -settle $((SECS + 30))s || fail "statsd latency run failed ($mode)"
