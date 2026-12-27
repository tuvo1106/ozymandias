#!/usr/bin/env bash
# `make e2e`: start the dev stack (scripts/dev.sh), seed synthetic data, run the Playwright
# tests, stop the stack. The stack always stops, pass or fail (dev.sh's trap stops ozyd, agent and Vite).
# Data lands in ./data like make dev; each run seeds under a fresh label so runs do not collide.
set -euo pipefail
cd "$(dirname "$0")/.."
# Vite and the seeders would follow these to another ozyd or agent than the ones started here.
unset OZY_URL OZY_AGENT

for port in 9400 9401 8126 4318; do
  if lsof -nP -iTCP:$port -sTCP:LISTEN >/dev/null 2>&1; then
    echo "port $port is busy; stop whatever uses it (make down, or the dev stack) first" >&2
    exit 1
  fi
done

(cd web && npx playwright install chromium >/dev/null)
log=$(mktemp -t ozy-e2e-stack)
scripts/dev.sh >"$log" 2>&1 &
stack=$!
trap 'kill -TERM $stack 2>/dev/null || true; wait $stack 2>/dev/null || true' EXIT

for _ in $(seq 1 60); do
  curl -fsS localhost:9400/healthz >/dev/null 2>&1 && curl -fsS localhost:9401/ >/dev/null 2>&1 && break
  sleep 1
done
curl -fsS localhost:9400/healthz >/dev/null || { echo "ozyd did not start; see $log" >&2; exit 1; }

for _ in $(seq 1 30); do lsof -nP -iTCP:8126 -sTCP:LISTEN >/dev/null 2>&1 && break; sleep 1; done
python3 scripts/seed-dashboards.py --ozyd http://localhost:9400 --service "e2e-$(date +%s)"
python3 scripts/seed-traces.py --agent http://localhost:8126 --label "e2e-$(date +%s)" --count 40
(cd web && npx playwright test)
