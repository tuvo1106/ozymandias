#!/usr/bin/env bash
# The smoke test (scripts/smoke.sh) against a stack with auth on: its own compose
# project and volumes, a password made up for the run, and a key made for the agent.
# Everything it created is removed at the end, pass or fail.
#
# The ports and the `ozymandias` network are the normal stack's, so that one must be down
# (`make down`, which keeps its data). This script never touches it: every compose
# command here names the project, and refuses to start if the ports are taken.
#
# Usage: make smoke-auth
set -euo pipefail
cd "$(dirname "$0")/.."

PROJECT=ozysmoke-auth
C=(docker compose -p "$PROJECT" -f deploy/docker-compose.yml)
OZY_URL=http://localhost:9400

for port in 9400 8126 "${OZY_OTLP_PORT:-4318}"; do
  if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
    echo "smoke-auth: port $port is in use; stop the running stack first (make down keeps its data)" >&2
    exit 2
  fi
done

export OZY_HOSTNAME=${OZY_HOSTNAME:-$(scripts/hostname.sh)}
export OZY_DOCKER_GID=${OZY_DOCKER_GID:-$(scripts/docker-gid.sh)}
export OZY_AUTH_ENABLED=true
OZYMANDIAS_ADMIN_PASSWORD=$(python3 -c 'import secrets; print(secrets.token_urlsafe(24))')
export OZYMANDIAS_ADMIN_PASSWORD
export OZYMANDIAS_API_KEY=""

cleanup() {
  trap - EXIT INT TERM
  docker compose -p "$PROJECT" -f deploy/docker-compose.yml down -v --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

docker network inspect ozymandias >/dev/null 2>&1 || docker network create ozymandias >/dev/null
# ozyd first: the agent's key can only be made by a running ozyd.
"${C[@]}" up -d --build --wait ozyd
OZYMANDIAS_API_KEY=$(curl -fsS --max-time 10 -X POST "$OZY_URL/api/v1/keys" \
  -H "Authorization: Bearer $OZYMANDIAS_ADMIN_PASSWORD" -d '{"name":"smoke-agent"}' |
  python3 -c 'import json,sys; print(json.load(sys.stdin)["key"])')
export OZYMANDIAS_API_KEY
"${C[@]}" up -d --wait agent

SMOKE_PROJECT=$PROJECT scripts/smoke.sh
