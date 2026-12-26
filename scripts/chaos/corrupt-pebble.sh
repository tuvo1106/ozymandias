#!/usr/bin/env bash
# Drill: the trace store, a Pebble database, is damaged on disk. The sketch store opens through the same code.
# Expected (M7 §6, ADR-0067): found at startup, set aside whole and never deleted, the other stores served, and loud. Found by
# a compaction while running, it stops the store and not ozyd, nothing accepted meanwhile is lost, and a restart heals it.
source "$(dirname "$0")/lib.sh"

TRACES=$WORK/data/traces
start() {
  start_ozyd
  wait_ready "$OZYD_URL/healthz" 30 || fail "ozyd did not start ($1)"
}
ready() { wait_ready "$OZYD_URL/readyz" 30 || fail "ozyd did not become ready ($1)"; }
post_trace() { # <n>: trace n, 400 spans
  python3 -c 'import json, sys, time
n, now = int(sys.argv[1]), int(time.time() * 1e6)
print(json.dumps({"env": "drill", "spans": [{"trace_id": "%032x" % n, "span_id": "%016x" % (n * 1000 + i), "service": "drill", "name": "op", "resource": "r%d" % (i * 7919 % 9973),
  "type": "web", "start": now + i, "duration": 1000 + i, "error": 0, "metrics": {"_top_level": 1}} for i in range(400)]}))' "$1" |
    curl -fsS --max-time 5 -X POST "$OZYD_URL/v1/traces" -d @- >/dev/null
}
spans() { # <n>: how many spans of trace n are served
  curl -sS --max-time 5 "$OZYD_URL/api/v1/traces/$(printf '%032x' "$1")" | python3 -c 'import json, sys
try: print(json.load(sys.stdin).get("span_count", 0))
except Exception: print("error")'
}
quarantined() { metric "$OZYD_URL" ozy.store.quarantined; }

start first; ready first
post_trace 1 || fail "the trace was not accepted"
curl -fsS -X POST "$OZYD_URL/v1/series" -d "{\"series\":[{\"metric\":\"drill.other\",\"type\":\"gauge\",\"interval\":0,\"tags\":[],\"points\":[[$(date +%s),1]]}]}" >/dev/null
eventually 20 "the trace was not stored" '[[ $(spans 1) = 400 ]]'
eventually 20 "the point was not stored" '[[ $(stored_sum drill.other) = 1 ]]'
kill9_ozyd
start "to write a table"; ready "to write a table" # opening writes what the log held into a table
table() { ls "$TRACES"/*.sst 2>/dev/null | head -1; }
eventually 20 "no table was written" '[[ -n $(table) ]]'
[[ $(spans 1) = 400 ]] || fail "the trace did not survive a kill"
ok "ozyd up, a trace of 400 spans in a table on disk"

# --- a table cut short: found at startup ---
kill9_ozyd
T=$(table)
cp "$T" "$WORK/good.sst"
python3 -c 'import os, sys; os.truncate(sys.argv[1], os.path.getsize(sys.argv[1]) // 2)' "$T"
start "with a damaged table"; ready "with a damaged table"
ASIDE=$(ls -d "$TRACES".corrupt-* 2>/dev/null) || fail "the damaged database was not set aside"
[[ -e $ASIDE/$(basename "$T") ]] || fail "the damaged table is not in $ASIDE"
[[ $(quarantined) = 1 ]] || fail "ozy.store.quarantined is $(quarantined), not 1"
grep 'database quarantined' "$WORK/ozyd.log" | grep ERROR | grep -q "data/$(basename "$ASIDE") " || fail "no ERROR line names $ASIDE"
ok "ozyd started and is ready; the database was set aside whole, with an ERROR line and ozy.store.quarantined = 1"
[[ $(stored_sum drill.other) = 1 ]] || fail "the metric store lost its point"
post_trace 2 || fail "a new trace was refused"
eventually 20 "a new trace was accepted and not stored" '[[ $(spans 2) = 400 ]]'
ok "the other stores are served, and new traces are stored"

# --- repaired, as the runbook says ---
kill9_ozyd
rm -r "$TRACES"
cp "$WORK/good.sst" "$ASIDE/$(basename "$T")"
mv "$ASIDE" "$TRACES"
start "after the repair"; ready "after the repair"
[[ $(spans 1) = 400 && $(quarantined) = 0 ]] || fail "after the repair: $(spans 1) spans, $(quarantined) set aside"
ok "repaired and renamed back, the trace is there again"

# --- a flipped bit: opening does not read it, a compaction does ---
kill9_ozyd
python3 -c 'import os, sys
with open(sys.argv[1], "r+b") as f:
    at = os.path.getsize(sys.argv[1]) // 2
    f.seek(at); b = f.read(1); f.seek(at); f.write(bytes([b[0] ^ 0xFF]))' "$(table)"
stopped() { [[ $(metric "$OZYD_URL" ozy.store.broken) = 1 ]]; }
N=10
until start "with a flipped bit"; [[ $(quarantined) = 0 ]] || fail "a flipped bit was found at startup: the runbook says it is not"; sleep 1; stopped; do
  (( N < 20 )) || fail "no compaction met the flipped bit"
  post_trace $N || fail "trace $N was refused"
  eventually 20 "trace $N was not stored" '[[ $(spans $N) = 400 ]]'
  N=$((N + 1))
  kill9_ozyd # each start turns the log into one more table, and four of them are compacted
done
curl -s "$OZYD_URL/readyz" | python3 -c 'import json, sys
c = json.load(sys.stdin)["checks"]
sys.exit(0 if c["tracestore"] != "ok" and all(v == "ok" for k, v in c.items() if k != "tracestore") else 1)' || fail "/readyz does not name the trace store alone: $(curl -s "$OZYD_URL/readyz")"
[[ $(stored_sum drill.other) = 1 ]] || fail "metrics are not served while the trace store is stopped"
if [[ ${CHAOS_MODE:-queued} = queued ]]; then
  post_trace 99 || fail "intake refused a trace the queue can hold"
else # nothing holds it but the sender, which must be told
  ! post_trace 99 2>/dev/null || fail "intake accepted a trace that no store took"
fi
ok "a compaction met it: the trace store stopped, /readyz names it alone, and the rest is served"

kill9_ozyd
start "after the damage was marked"; ready "after the damage was marked"
[[ $(quarantined) = 1 ]] || fail "the marked database was not set aside"
[[ ${CHAOS_MODE:-queued} = queued ]] || post_trace 99 || fail "a resent trace was refused after the restart"
eventually 30 "the trace sent while the store was stopped is lost: $(spans 99)" '[[ $(spans 99) = 400 ]]'
ok "a restart set it aside, and the trace sent meanwhile is stored"
