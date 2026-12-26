#!/usr/bin/env bash
# L12 (docs/plan/testing.md): how long a point takes to become queryable, and how much one
# ozyd takes in, with pipeline.mode direct and then queued, on this machine, in a temp
# directory, on loopback. The numbers are for comparing the two modes with each other, run
# back to back; they are not a capacity claim. Run `make build` first.
#
#   scripts/bench/intake.sh
#   BENCH_DURATION=30s BENCH_N=500 BENCH_WORKERS=16 scripts/bench/intake.sh
#   BENCH_REPEAT=3 scripts/bench/intake.sh     # both modes, three times over, for the run-to-run spread
#
# Reuses the chaos drills' setup (own ports, own data dir, cleanup on exit).
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

N=${BENCH_N:-300}
DURATION=${BENCH_DURATION:-15s}
WORKERS=${BENCH_WORKERS:-8}
BATCH=${BENCH_BATCH:-100}
REPEAT=${BENCH_REPEAT:-1}

echo "# $(uname -sm), $(sysctl -n hw.ncpu 2>/dev/null || nproc) cpus, $(date -u +%FT%TZ)"
for ((rep = 1; rep <= REPEAT; rep++)); do
# Every other round runs queued first: a machine that warms up or gets busier during the
# whole run must not be counted as a difference between the modes.
modes="direct queued"; ((rep % 2)) || modes="queued direct"
for mode in $modes; do
  echo
  echo "== pipeline.mode=$mode (round $rep of $REPEAT)"
  rm -rf "$WORK/data"
  CHAOS_MODE=$mode start_ozyd
  wait_ready "$OZYD_URL/readyz" 30 || fail "ozyd did not become ready in $mode mode"
  "$BIN/loadgen" -scenario intake-latency -ozyd "$OZYD_URL" -n "$N" || fail "latency run failed ($mode)"
  for signal in series logs spans; do
    throughput_run -signal "$signal" -workers "$WORKERS" -batch "$BATCH" -duration "$DURATION"
  done
  kill -TERM "$OZYD_PID" 2>/dev/null || true
  wait "$OZYD_PID" 2>/dev/null || true
  OZYD_PID=""
done
done
