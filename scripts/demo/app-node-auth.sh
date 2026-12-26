#!/usr/bin/env bash
# app-node sending while ozyd has auth on, with a wrong key and then a real one: scripts/demo/auth-lib.sh.
#
#   APP_DIR=... APP_DATA=... APP_DB=... APP_EMAIL=... APP_PASSWORD=... APP_PATH=/api/... scripts/demo/app-node-auth.sh   (scripts/demo/app-node-lib.sh)
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"
source scripts/demo/auth-lib.sh
source scripts/demo/app-node-lib.sh
: "${APP_PATH:?}"

start_with_wrong_key
app "$PORT" "${SDK_ON[@]}"
wait_ready "http://127.0.0.1:$PORT$HEALTH_PATH" 30 || fail "the app never became healthy"
APP_HEADER=(-H "Cookie: $APP_COOKIE")
check_keys 0 # the sign-in went to a copy with the SDK off
