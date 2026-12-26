#!/usr/bin/env bash
# What the SDK adds to app-node's request latency, with ozymandias healthy and in each failure state
# (docs/plan/M7-hardening.md §9). Runs three copies of the production build in APP_DIR, two with the SDK off and one with
# it on. Each has a copy of the data directory to itself, because the app is SQLite.
#
#   APP_DIR=/path/to/app APP_DATA=/path/to/data APP_DB=app.db APP_EMAIL=... APP_PASSWORD=... APP_PATHS="/api/..." scripts/demo/app-node-latency.sh
#
# LAT_* settings: scripts/demo/latency-lib.sh. APP_*: scripts/demo/app-node-lib.sh. Run `make build` first.
source "$(dirname "${BASH_SOURCE[0]}")/../chaos/lib.sh"
source scripts/demo/latency-lib.sh
source scripts/demo/app-node-lib.sh
: "${APP_PATHS:?}"

start_copies
run_states
