#!/usr/bin/env bash
# Drill: a block of the metric store is damaged on disk.
# Expected (M7 §6, ADR-0064): detected, set aside and never deleted, the rest served, and loud
# (an ERROR line and a self-metric); repaired, it comes back whole. A flipped bit inside a chunk,
# which opening does not read, fails the query that meets it instead of giving a wrong answer.
#
# Blocks normally take hours to cut. Here block_range is 10 s, and the points are sent all at once
# with timestamps up to 90 s ahead (ozyd takes up to 10 minutes), so the blocks are cut in seconds.
source "$(dirname "$0")/lib.sh"

BLOCKS=$WORK/data/tsdb/blocks
start() {
  start_ozyd OZY_STORAGE_BLOCK_RANGE=10s OZY_STORAGE_MAX_BLOCK_RANGE=10s # equal: no compaction, so a block stays put
  wait_ready "$OZYD_URL/readyz" 30 || fail "ozyd did not become ready ($1)"
}
post() { # <metric> <first> <count>: one point a second, each of value 1
  python3 -c 'import json, sys
m, t, n = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
print(json.dumps({"series": [{"metric": m, "type": "gauge", "interval": 0, "tags": [], "points": [[t + i, 1] for i in range(n)]}]}))' "$@" |
    curl -fsS --max-time 5 -X POST "$OZYD_URL/v1/series" -d @- | grep -q '"rejected":0'
}
# seconds <metric>: which of the N seconds from BASE have a point, as offsets; "error" if the query fails.
seconds() {
  curl -sS --max-time 10 "$OZYD_URL/api/v1/query?metric=$1&agg=sum&interval=1&from=$BASE&to=$((BASE + N - 1))" |
    BASE=$BASE python3 -c 'import json, os, sys
d = json.load(sys.stdin)
if d.get("status") != "ok": print("error"); sys.exit()
bad = [p for s in d["series"] for p in s["points"] if p[1] not in (None, 1)]
if bad: print("wrong", bad[:3]); sys.exit()
print(*[int(p[0] / 1000) - int(os.environ["BASE"]) for s in d["series"] for p in s["points"] if p[1] is not None])'
}
flip() { # <file> <offset>: invert one byte; twice puts it back
  python3 -c 'import sys
with open(sys.argv[1], "r+b") as f:
    f.seek(int(sys.argv[2])); b = f.read(1); f.seek(int(sys.argv[2])); f.write(bytes([b[0] ^ 0xFF]))' "$@"
}

N=90
start "first start"
BASE=$(($(date +%s) / 10 * 10 + 10))
ALL=$(seq 0 $((N - 1)) | xargs)
post drill.block "$BASE" "$N" || fail "the points were not all accepted"
eventually 20 "the points were not all stored: $(seconds drill.block)" '[[ $(seconds drill.block) = "$ALL" ]]'

# victim: the first block that lies wholly inside the points.
victim() {
  python3 - "$BLOCKS" "$BASE" "$N" <<'PY'
import glob, json, os, sys
root, base, n = sys.argv[1], int(sys.argv[2]) * 1000, int(sys.argv[3])
metas = [(json.load(open(p)), os.path.dirname(p)) for p in glob.glob(root + "/*/meta.json")]
metas.sort(key=lambda m: m[0]["minTime"])
inside = [(m, d) for m, d in metas if m["minTime"] >= base and m["maxTime"] <= base + n * 1000]
if len(inside) < 3: sys.exit(1)  # the head must have moved past it, and there must be others to serve
m, d = inside[0]
print(os.path.basename(d), m["minTime"] - base, m["maxTime"] - base)
PY
}
eventually 60 "no blocks were cut" victim
read -r ID MIN MAX <<<"$(victim)"
ok "ozyd up, $(ls "$BLOCKS" | grep -vc '\.tmp$') blocks cut; the victim holds +$((MIN / 1000)) s to +$((MAX / 1000)) s"

# --- a flipped byte in the index: found at startup ---
kill9_ozyd
SIZE=$(cat "$BLOCKS/$ID"/* | wc -c)
flip "$BLOCKS/$ID/index.dat" 40
start "with a damaged block"
ok "ozyd started and is ready with a damaged block"

ASIDE=$(cd "$BLOCKS" && ls -d "$ID".corrupt-* 2>/dev/null) || fail "the damaged block was not set aside"
[[ ! -e $BLOCKS/$ID && $(cat "$BLOCKS/$ASIDE"/* | wc -c) = "$SIZE" ]] || fail "the damaged block was not moved whole"
ok "it was set aside whole, not deleted ($ASIDE)"

[[ $(metric "$OZYD_URL" ozy.tsdb.blocks_quarantined) = 1 ]] || fail "ozy.tsdb.blocks_quarantined is not 1"
grep 'block quarantined' "$WORK/ozyd.log" | grep "$ID" | grep -q ERROR || fail "no ERROR line names the block"
ok "it is loud: an ERROR line names the block, and ozy.tsdb.blocks_quarantined is 1"

GOT=$(seconds drill.block)
GOT=$GOT MIN=$MIN MAX=$MAX N=$N python3 - <<'PY' || fail "served: $GOT"
import os, sys
e = os.environ
lo, hi, n = int(e["MIN"]), int(e["MAX"]), int(e["N"])
got = {int(x) for x in e["GOT"].split()}
missing = set(range(n)) - got
# Exactly the block's range is gone. Its last instant may belong to the next block.
sys.exit(0 if missing and all(lo <= s * 1000 <= hi for s in missing) and not any(lo <= s * 1000 < hi for s in got) else 1)
PY
ok "everything outside the damaged block is served, and nothing inside it"

post drill.after "$((BASE + N))" 5 || fail "new points were refused"
# Read back, not only accepted: in queued mode a 202 says the queue has them, not the store.
AFTER=$(seq "$N" $((N + 4)) | xargs)
eventually 20 "new points were accepted and not stored: $(N=$((N + 5)) seconds drill.after)" '[[ $(N=$((N + 5)) seconds drill.after) = "$AFTER" ]]'
ok "new points are still accepted and stored"

# --- repaired, as the runbook says ---
kill9_ozyd
flip "$BLOCKS/$ASIDE/index.dat" 40
mv "$BLOCKS/$ASIDE" "$BLOCKS/$ID"
start "after the repair"
[[ $(seconds drill.block) = "$ALL" ]] || fail "after the repair: $(seconds drill.block)"
[[ $(metric "$OZYD_URL" ozy.tsdb.blocks_quarantined) = 0 ]] || fail "ozy.tsdb.blocks_quarantined did not return to 0"
ok "repaired and renamed back, every point is there again"

# --- a flipped byte in a chunk: not read at startup, so found by the query ---
kill9_ozyd
python3 - "$BLOCKS/$ID/chunks.dat" <<'PY'
import sys
# Every byte past the header, since which chunk is the drill's own is the index's business.
b = bytearray(open(sys.argv[1], "rb").read())
b[16:] = bytes(x ^ 0xFF for x in b[16:])
open(sys.argv[1], "wb").write(b)
PY
start "with damaged chunks"
[[ $(metric "$OZYD_URL" ozy.tsdb.blocks_quarantined) = 0 ]] || fail "a damaged chunk was found at startup: the runbook says it is not"
[[ $(seconds drill.block) = error ]] || fail "a query over a damaged chunk answered: $(seconds drill.block)"
[[ $(metric "$OZYD_URL" ozy.tsdb.corrupt_reads) -ge 1 ]] || fail "ozy.tsdb.corrupt_reads did not count it"
ok "a damaged chunk fails the query and is counted; it never gives a wrong value"
