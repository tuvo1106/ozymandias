#!/usr/bin/env bash
# Drill: the agent is killed (kill -9) in the middle of an outage, with data in its disk buffer.
# Expected (M7 §3, "survives agent restart"): what had reached the disk is delivered after the
# restart, once. What was only in memory is lost, and that is the documented limit: the open
# bucket and the memory queue.
source "$(dirname "$0")/lib.sh"

start_crash_agent() {
  start_agent OZY_AGENT_FORWARDER_BUFFER_PATH="$WORK/buffer" OZY_AGENT_FORWARDER_MAX_QUEUE_BYTES=4096 \
    OZY_AGENT_AGGREGATOR_FLUSH_INTERVAL=1s
  wait_ready "$AGENT_URL/healthz" || fail "the agent never became healthy"
}
send() { # <metric> <count> <contexts>: counters of 1, slowly enough that the socket drops none
  python3 - "$AGENT_UDP_PORT" "$@" <<'PY'
import socket, sys, time
port, name, n, contexts = int(sys.argv[1]), sys.argv[2], int(sys.argv[3]), int(sys.argv[4])
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
for i in range(n):
    s.sendto(b"%s:1|c|#ctx:%d" % (name.encode(), i % contexts), ("127.0.0.1", port))
    if i % 50 == 49: time.sleep(0.005)
PY
}
spooled() { metric "$AGENT_URL" ozy.agent.forwarder.spool_payloads; }

start_ozyd
wait_ready "$OZYD_URL/readyz" || fail "ozyd never became ready"
start_crash_agent
sleep 2 # past the first, partial interval, which a new agent holds back
kill9_ozyd
ok "ozyd and agent up, then ozyd killed"

# The marker goes first and the filler after it pushes it out of the 4 KB memory queue, oldest first.
send crash.marker 1000 10
sleep 2
# A round is more than the memory queue holds, so each pushes the one before it to disk: at the
# kill, rounds 1 to 3 must be there. The 4th usually is too, but nothing guarantees it. 2.2 s: a 1 s bucket, and the
# up to 1 s the agent takes to notice that it has ended.
for i in 1 2 3 4; do send "crash.round$i" 2000 400; sleep 2.2; done
eventually 20 "nothing was spooled: the disk buffer was never exercised" '[[ $(spooled) -ge 3 ]]'
BEFORE=$(spooled)
kill -KILL "$AGENT_PID"; wait "$AGENT_PID" 2>/dev/null || true; AGENT_PID=""
ok "the agent was killed with $BEFORE payloads in its disk buffer"

start_crash_agent
AFTER=$(spooled)
[[ $AFTER -ge $BEFORE ]] || fail "the restarted agent found $AFTER payloads, not the $BEFORE there were"
ok "the restarted agent found them ($AFTER)"

start_ozyd
wait_ready "$OZYD_URL/readyz" 30 || fail "ozyd did not come back"
eventually 90 "the buffer never drained" '[[ $(spooled) = 0 ]]'
eventually 30 "the spooled data was not all stored: $(stored_sum crash.marker) of 1000" '[[ $(stored_sum crash.marker) -ge 1000 ]]'
eventually 30 "ozyd's queues never drained" queues_drained
MARKER=$(stored_sum crash.marker)
[[ $MARKER -eq 1000 ]] || fail "1000 markers were sent and $MARKER are stored: duplicates"
for i in 1 2 3; do
  N=$(stored_sum "crash.round$i")
  [[ $N -eq 2000 ]] || fail "round $i was on disk at the kill: 2000 were sent and $N are stored"
done
LAST=$(stored_sum crash.round4)
[[ $LAST -le 2000 ]] || fail "2000 were sent in round 4 and $LAST are stored: duplicates"
ok "everything that had reached the disk is stored, none twice (the marker and rounds 1 to 3)"
echo "  round 4, which may still have been in memory: $LAST of 2000"
