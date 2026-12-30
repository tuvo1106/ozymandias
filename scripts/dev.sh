#!/usr/bin/env bash
# `make dev`: ozyd + agent as native processes (from ./bin) plus the Vite
# dev server with hot reload on :9401. Ctrl-C stops all three.
#
# Running natively (rather than in compose) is also how a process on the Mac
# reaches the agent's statsd UDP port under Colima — see docs/operations.md.
set -euo pipefail
cd "$(dirname "$0")/.."

mkdir -p data
pids=()
# Job control puts each child in its own process group. Otherwise Ctrl-C reaches all three at once,
# and ozyd drains while the agent still has its final flush to send.
set -m

# Stop in reverse pipeline order: the agent's final flush needs ozyd. The `:-` defaults are for `set
# -u`, as the trap is armed before the processes exist.
cleanup() {
  trap - INT TERM EXIT
  kill -TERM "${pids[1]:-}" "${pids[2]:-}" 2>/dev/null || true
  wait "${pids[1]:-}" "${pids[2]:-}" 2>/dev/null || true
  kill -TERM "${pids[0]:-}" 2>/dev/null || true
  wait "${pids[0]:-}" 2>/dev/null || true
}
trap cleanup INT TERM EXIT

# One name for both, so that their self-metrics share a host tag.
host=$(scripts/hostname.sh)
OZY_HOSTNAME=$host ./bin/ozyd -config deploy/ozyd.yaml & pids+=($!)
# The Docker socket the CLI uses; Colima's is not in /var/run.
sock=${OZY_AGENT_COLLECTORS_DOCKER_SOCKET:-$(docker context inspect --format '{{.Endpoints.docker.Host}}' 2>/dev/null | sed -n 's|^unix://||p')}
# env, because an assignment that comes out of an expansion is not an
# assignment to the shell; env execs the agent, so $! is still its pid.
env OZY_AGENT_HOSTNAME="$host" OZY_AGENT_OTLP_ENABLED="${OZY_AGENT_OTLP_ENABLED:-true}" ${sock:+OZY_AGENT_COLLECTORS_DOCKER_SOCKET="$sock"} \
  ./bin/agent -config deploy/agent.yaml & pids+=($!)
# exec: the tracked pid is vite itself, not an npm wrapper that would
# swallow the signal and leave vite running.
(cd web && exec node_modules/.bin/vite) & pids+=($!)

echo "ozyd http://localhost:9400 · agent http://localhost:8126 · UI (hot reload) http://localhost:9401"
# Stop everything as soon as any one process exits. A polling loop rather
# than `wait -n`, which macOS's bash 3.2 doesn't have.
while :; do
  for pid in "${pids[@]}"; do
    kill -0 "$pid" 2>/dev/null || exit 1
  done
  sleep 1
done
