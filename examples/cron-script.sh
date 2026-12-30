#!/bin/sh
# Send a metric, a log line and a span to ozymandias from a shell script — no SDK,
# no library: a UDP datagram, a line on stdout and an HTTP POST. This is the whole
# point of a text protocol: anything that can open a socket is an instrumented app.
#
# A cron job that reports how long it took and whether it worked:
#
#   */5 * * * * /path/to/cron-script.sh /path/to/the-job
#
# Usage:
#   OZY_AGENT_HOST=agent ./cron-script.sh [command [args]]
#
#   OZY_AGENT_HOST  agent hostname (default: localhost). Unset is not an
#                        error — see "inert" below.
#   OZY_STATSD_PORT  statsd port (default: 8125)
#   OZY_TRACE_PORT  port for spans (default: 8126)
#   JOB                  job name for the `job:` tag (default: example)
#
# Inert by default: with OZY_AGENT_HOST unset this still runs the work and still exits with the
# work's status. Monitoring that can break the thing it monitors is worse than no monitoring, so
# every send is best-effort and every failure to send is ignored (`|| true`). UDP gives us that for
# free — there is no connection to fail and no reply to wait for.
#
# POSIX sh, not bash: this is meant to be copied into a busybox container.
set -u

HOST=${OZY_AGENT_HOST:-localhost}
PORT=${OZY_STATSD_PORT:-8125}
TRACE_PORT=${OZY_TRACE_PORT:-8126}
JOB=${JOB:-example}

# send <metric-line>...: one datagram, newline-separated, never fatal.
# -w1 and not -w0, which busybox nc reads as "wait forever": the cron job would hang.
send() {
  printf '%s\n' "$@" | nc -u -w1 "$HOST" "$PORT" 2>/dev/null || true
}

# post <url> <json>: curl, or wget where there is none (busybox). Never fatal, and
# never slower than two seconds.
post() {
  if command -v curl >/dev/null 2>&1; then
    curl -s -m 2 -o /dev/null -H 'Content-Type: application/json' -d "$2" "$1" || true
  else
    wget -q -t 1 -T 2 -O /dev/null --header 'Content-Type: application/json' --post-data "$2" "$1" 2>/dev/null || true
  fi
}

# hex <bytes>: a random id. The leading 1 is there because an id may not be all zeros.
hex() { printf 1; od -An -N"$1" -tx1 /dev/urandom | tr -d ' \n' | cut -c2-; }

# --- the actual work -----------------------------------------------------------
start=$(date +%s)
# The job is the command given, or a stand-in. Its exit status decides the `status:` tag.
if [ $# -gt 0 ]; then "$@"; else sleep 1; fi
status=$?
elapsed=$(( $(date +%s) - start ))

# --- report --------------------------------------------------------------------
# A counter per outcome, so that a missing success shows, and a timer for the duration.
if [ "$status" -eq 0 ]; then
  outcome=ok error=0 level=info
else
  outcome=error error=1 level=error
fi
send "cron.job.runs:1|c|#job:$JOB,status:$outcome" \
     "cron.job.duration:$((elapsed * 1000))|ms|#job:$JOB"

trace=$(hex 16) span=$(hex 8)
# Cron mails this line or a log file keeps it; the agent reads it as it is, and
# trace_id leads from it to the span.
echo "{\"level\":\"$level\",\"message\":\"job finished\",\"service\":\"cron\",\"job\":\"$JOB\",\"trace_id\":\"$trace\",\"span_id\":\"$span\"}"
# Microseconds, made from whole seconds: that is all POSIX date has.
post "http://$HOST:$TRACE_PORT/v1/traces" "{\"tracer\":{\"lang\":\"sh\",\"version\":\"example\"},\"traces\":[[{\"trace_id\":\"$trace\",\"span_id\":\"$span\",\"parent_id\":null,\"service\":\"cron\",\"name\":\"cron.job\",\"resource\":\"$JOB\",\"type\":\"worker\",\"start\":${start}000000,\"duration\":$((elapsed * 1000000)),\"error\":$error,\"metrics\":{\"_top_level\":1,\"_sampling_priority\":1}}]]}"

exit "$status"
