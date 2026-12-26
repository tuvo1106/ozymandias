#!/usr/bin/env bash
# app-python (shikomi) sending while ozyd has auth on, with a wrong key and then a real one: scripts/demo/auth-lib.sh.
#
#   APP_BACKEND=/path/to/backend DATABASE_URL=... REDIS_URL=... scripts/demo/app-python-auth.sh
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"
source scripts/demo/auth-lib.sh
: "${APP_BACKEND:?}" "${DATABASE_URL:?}" "${REDIS_URL:?}"
export DATABASE_URL REDIS_URL

start_with_wrong_key
(cd "$APP_BACKEND" && exec env "${SDK_ON[@]}" \
  .venv/bin/uvicorn app.main:app --port "$PORT" --log-level warning --no-access-log) >"$WORK/app.log" 2>&1 &
BG_PIDS="$BG_PIDS $!"
wait_ready "http://127.0.0.1:$PORT/api/v1/healthz" 30 || fail "the app never became healthy"

# The app's own documented dev user. The SDK counts this request too.
APP_TOKEN=$(printf '{"email":"%s","password":"%s"}' "${APP_USER:-dev@example.com}" "${APP_PASSWORD:-devpassword}" |
  command curl -fsS -X POST "http://127.0.0.1:$PORT/api/v1/auth/login" -H 'Content-Type: application/json' -d @- |
  python3 -c 'import json, sys; print(json.load(sys.stdin)["access_token"])') || fail "could not log in to the app"
APP_HEADER=(-H "Authorization: Bearer $APP_TOKEN")
APP_PATH=/api/v1/problems
check_keys 1
