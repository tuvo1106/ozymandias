#!/usr/bin/env bash
# What the SDK adds to app-python's (shikomi) request latency, with ozymandias healthy and in each failure
# state (docs/plan/M7-hardening.md §9). Runs three copies of the app's API from APP_BACKEND, two with the
# SDK off and one with it on, against one database, and an ozyd and agent of its own.
#
#   APP_BACKEND=/path/to/backend DATABASE_URL=... REDIS_URL=... scripts/demo/app-python-latency.sh
#
# LAT_* settings: scripts/demo/latency-lib.sh. The database must be migrated, seeded (`app.cli seed`, `seed-dev-user`) and a throwaway. Run `make build` first.
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"
source scripts/demo/latency-lib.sh
: "${APP_BACKEND:?}" "${DATABASE_URL:?}" "${REDIS_URL:?}"
export DATABASE_URL REDIS_URL JWT_ACCESS_TTL_SECONDS=7200

app() { # <port> [VAR=value ...]
  local port=$1; shift
  (cd "$APP_BACKEND" && exec env "$@" .venv/bin/uvicorn app.main:app --port "$port" --log-level warning --no-access-log) >>"$WORK/app-$port.log" 2>&1 &
  BG_PIDS="$BG_PIDS $!"
}
HEALTH_PATH=/api/v1/healthz
start_copies

# The problem pages need a login. The user is the app's own documented dev user; the copies share a signing key.
APP_TOKEN=$(printf '{"email":"%s","password":"%s"}' "${APP_USER:-dev@example.com}" "${APP_PASSWORD:-devpassword}" |
  command curl -fsS -X POST "http://127.0.0.1:$P/api/v1/auth/login" -H 'Content-Type: application/json' -d @- |
  python3 -c 'import json, sys; print(json.load(sys.stdin)["access_token"])') || fail "could not log in to the app"
export APP_TOKEN

APP_PATHS="/api/v1/problems /api/v1/problems/trim-price-band /api/v1/problems/facets"
run_states
