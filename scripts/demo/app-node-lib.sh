# Shared by scripts/demo/app-node-*.sh: starts copies of app-node and signs in. Source it after the chaos lib and the check's own lib.
#
# APP_DIR is a production build, APP_DATA a migrated and seeded data directory holding the database APP_DB with the login APP_EMAIL and
# APP_PASSWORD. Use throwaway data. Nothing is written to APP_DATA itself: each copy gets its own, deleted at the end.
: "${APP_DIR:?}" "${APP_DATA:?}" "${APP_DB:?}" "${APP_EMAIL:?}" "${APP_PASSWORD:?}"
export BETTER_AUTH_URL=http://localhost:3941 NEXT_TELEMETRY_DISABLED=1
BETTER_AUTH_SECRET=$(python3 -c 'import secrets; print(secrets.token_urlsafe(32))')
export BETTER_AUTH_SECRET

SEED=$APP_DATA
SIGNIN_PORT=$((PORT_BASE + 9))
app() { # <port> [VAR=value ...]
  local port=$1; shift
  cp -R "$SEED" "$WORK/data-$port"
  (cd "$APP_DIR" && exec env DATA_DIR="$WORK/data-$port" DATABASE_PATH="$WORK/data-$port/$APP_DB" "$@" \
    node node_modules/next/dist/bin/next start -p "$port") >>"$WORK/app-$port.log" 2>&1 &
  BG_PIDS="$BG_PIDS $!"
}
HEALTH_PATH=/login

# Sign in once and give every copy the database that holds the session: they share the signing secret.
app "$SIGNIN_PORT" OZY_AGENT_HOST=; FIRST=${BG_PIDS##* }
wait_ready "http://127.0.0.1:$SIGNIN_PORT$HEALTH_PATH" 30 || { tail -5 "$WORK/app-$SIGNIN_PORT.log"; fail "the app never became healthy"; }
curl -fsS -c "$WORK/jar" -o /dev/null -X POST "http://127.0.0.1:$SIGNIN_PORT/api/auth/sign-in/email" -H "Origin: $BETTER_AUTH_URL" \
  -H 'Content-Type: application/json' -d "{\"email\":\"$APP_EMAIL\",\"password\":\"$APP_PASSWORD\"}" || fail "could not log in to the app"
APP_COOKIE=$(awk 'NF >= 7 { sub(/^#HttpOnly_/, ""); printf "%s%s=%s", sep, $6, $7; sep = "; " }' "$WORK/jar")
export APP_COOKIE
kill -TERM "$FIRST"; wait "$FIRST" 2>/dev/null || true
SEED=$WORK/data-$SIGNIN_PORT
