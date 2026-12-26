#!/usr/bin/env bash
# What the SDK adds to app-node's request latency, with ozymandias healthy and in each failure state
# (docs/plan/M7-hardening.md §9). Runs three copies of the production build in APP_DIR, two with the SDK off and one with
# it on. Each has a copy of the data directory to itself, because the app is SQLite.
#
#   APP_DIR=/path/to/app APP_DATA=/path/to/data APP_DB=app.db APP_EMAIL=... APP_PASSWORD=... APP_PATHS="/api/..." scripts/demo/app-node-latency.sh
#
# LAT_* settings: scripts/demo/latency-lib.sh. APP_DIR must be built and APP_DATA migrated and seeded with that login. Use
# throwaway data: nothing is written to APP_DATA itself, but the copies are deleted at the end. Run `make build` first.
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"
source scripts/demo/latency-lib.sh
: "${APP_DIR:?}" "${APP_DATA:?}" "${APP_DB:?}" "${APP_EMAIL:?}" "${APP_PASSWORD:?}" "${APP_PATHS:?}"
export BETTER_AUTH_URL=http://localhost:3941 NEXT_TELEMETRY_DISABLED=1
BETTER_AUTH_SECRET=$(python3 -c 'import secrets; print(secrets.token_urlsafe(32))')
export BETTER_AUTH_SECRET

SEED=$APP_DATA
app() { # <port> [VAR=value ...]
  local port=$1; shift
  cp -R "$SEED" "$WORK/data-$port"
  (cd "$APP_DIR" && exec env DATA_DIR="$WORK/data-$port" DATABASE_PATH="$WORK/data-$port/$APP_DB" "$@" \
    node node_modules/next/dist/bin/next start -p "$port") >>"$WORK/app-$port.log" 2>&1 &
  BG_PIDS="$BG_PIDS $!"
}
HEALTH_PATH=/login

# Sign in once and give every copy the database that holds the session: they share the signing secret.
app $((P + 9)); FIRST=${BG_PIDS##* }
wait_ready "http://127.0.0.1:$((P + 9))$HEALTH_PATH" 30 || { tail -5 "$WORK/app-$((P + 9)).log"; fail "the app never became healthy"; }
curl -fsS -c "$WORK/jar" -o /dev/null -X POST "http://127.0.0.1:$((P + 9))/api/auth/sign-in/email" -H "Origin: $BETTER_AUTH_URL" \
  -H 'Content-Type: application/json' -d "{\"email\":\"$APP_EMAIL\",\"password\":\"$APP_PASSWORD\"}" || fail "could not log in to the app"
APP_COOKIE=$(awk 'NF >= 7 { sub(/^#HttpOnly_/, ""); printf "%s%s=%s", sep, $6, $7; sep = "; " }' "$WORK/jar")
export APP_COOKIE
kill -TERM "$FIRST"; wait "$FIRST" 2>/dev/null || true
SEED=$WORK/data-$((P + 9))

start_copies
run_states
