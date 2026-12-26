#!/usr/bin/env bash
# What a day of data costs on disk, and how long a backup takes: fills one ozyd with each signal in
# turn, and measures each store's directory and one `ozyd backup`. docs/operations.md (Capacity
# planning) uses the results. The load generator's data is synthetic, so real logs and spans differ.
# Run `make build` first. About a minute.
#
#   BENCH_DURATION=20s scripts/bench/footprint.sh
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

mb() { du -sk "$1" 2>/dev/null | awk '{ printf "%.1f", $1 / 1024 }'; }

mkdir -p "$WORK/backups"
export OZY_BACKUP_ROOT=$WORK/backups
start_ozyd
wait_ready "$OZYD_URL/readyz" 30 || fail "ozyd did not become ready"
for signal in series logs spans; do
  throughput_run -signal "$signal" -workers 8 -batch 100 -duration "${BENCH_DURATION:-15s}"
done
eventually 60 "the queues never drained" queues_drained
echo "stored: $(metric "$OZYD_URL" ozy.consumer.points_stored) points, $(metric "$OZYD_URL" ozy.consumer.logs_stored) logs, $(metric "$OZYD_URL" ozy.consumer.spans_stored) spans"
echo "ozyd RSS: $(rss_mb "$OZYD_PID") MB"
for d in "$WORK"/data/*; do echo "disk: $(basename "$d") $(mb "$d") MB"; done
T0=$(python3 -c 'import time; print(time.time())')
OZY_HTTP_ADDR=127.0.0.1:$OZYD_PORT OZY_DATA_DIR="$WORK/data" "$BIN/ozyd" backup -name footprint
python3 -c "import time; print('backup took %.2f s' % (time.time() - $T0))"
