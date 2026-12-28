#!/usr/bin/env bash
# M8's acceptance check for app-ruby, the app with no ozymandias SDK: one trace from a Rails request
# through Postgres and Redis into the Sidekiq job it enqueued, its logs on the same trace, and no
# customer phone number anywhere in ozymandias, database errors included.
#
#   APP_DIR=<checkout, bundle installed> scripts/demo/app-ruby-traces.sh
#
# Runs the app in production mode, web and worker, beside a private ozyd and agent. DATABASE and
# REDIS are throwaway servers of yours: it creates and seeds a database there, and drops it.
set -euo pipefail
: "${APP_DIR:?a checkout of app-ruby}" "${POSTGRES_HOST:?}" "${POSTGRES_PORT:?}" "${REDIS_URL:?}"
cd "$(dirname "$0")/../.."
source scripts/chaos/lib.sh
unset DATABASE_URL # Rails would take it over POSTGRES_*, and this script drops its database
OTLP_PORT=$((PORT_BASE + 3)) WEB_PORT=$((PORT_BASE + 4))
mkdir -p "$WORK/logs" "$WORK/conf.d"
cat >"$WORK/conf.d/logs.yaml" <<YAML
logs:
  enabled: true
  scan_interval: 1s
  sources:
    - {type: file, path: "$WORK/logs/web.log", source: rails, service: app-ruby-web, start_position: beginning}
    - {type: file, path: "$WORK/logs/worker.log", source: sidekiq, service: app-ruby-worker, start_position: beginning}
YAML
start_ozyd
wait_ready "$OZYD_URL/healthz" || fail "ozyd did not start"
start_agent OZY_AGENT_CONFD_PATH="$WORK/conf.d" OZY_AGENT_OTLP_ENABLED=true OZY_AGENT_OTLP_ADDR=127.0.0.1:$OTLP_PORT
wait_ready "$AGENT_URL/healthz" || fail "the agent did not start"

export RAILS_ENV=production SECRET_KEY_BASE=not-a-real-secret-throwaway-stack SEED_ADMIN_PASSWORD=throwaway-only
export POSTGRES_DB=ozy_demo_$$ OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:$OTLP_PORT OTEL_BSP_SCHEDULE_DELAY=500
app() { (cd "$APP_DIR" && exec "$@"); }
detach() { (cd "$APP_DIR" && DISABLE_DATABASE_ENVIRONMENT_CHECK=1 OTEL_EXPORTER_OTLP_ENDPOINT='' bin/rails runner \
  'c = ActiveRecord::Base.connection; exit!(1) unless c.current_database == ENV["POSTGRES_DB"] && c.current_database.start_with?("ozy_demo_")' >/dev/null 2>&1 &&
  cd "$APP_DIR" && DISABLE_DATABASE_ENVIRONMENT_CHECK=1 OTEL_EXPORTER_OTLP_ENDPOINT='' bin/rails db:drop >/dev/null 2>&1) || true; }
OTEL_EXPORTER_OTLP_ENDPOINT='' app bin/rails db:prepare >"$WORK/prepare.log" 2>&1 || { cat "$WORK/prepare.log"; fail "db:prepare"; }
# Refuses one customer name, so that Postgres quotes the row, phone number and all, in its error.
OTEL_EXPORTER_OTLP_ENDPOINT='' app bin/rails runner \
  'ActiveRecord::Base.connection.execute("ALTER TABLE orders ADD CONSTRAINT demo CHECK (customer_first_name <> $$Refused$$)")'
(cd "$APP_DIR" && PIDFILE=$WORK/puma.pid OTEL_SERVICE_NAME=app-ruby-web exec bundle exec puma -p $WEB_PORT) >>"$WORK/logs/web.log" 2>&1 & BG_PIDS="$BG_PIDS $!"
(cd "$APP_DIR" && OTEL_SERVICE_NAME=app-ruby-worker exec bundle exec sidekiq) >>"$WORK/logs/worker.log" 2>&1 & BG_PIDS="$BG_PIDS $!"
for ((i = 0; i < 60; i++)); do curl -fs -H 'X-Forwarded-Proto: https' "http://127.0.0.1:$WEB_PORT/readyz" >/dev/null && break; sleep 0.5; done

python3 - "http://127.0.0.1:$WEB_PORT" "$OZYD_URL" "$WORK" <<'PY' || fail "app-ruby"
import json, re, sys, time, urllib.error, urllib.parse, urllib.request
web, ozy, work = sys.argv[1:]
PHONE, DIGITS = "+1 (555) 555-0123", re.compile(r"555\D{0,3}555\D{0,3}0123")

def call(url, body=None, token=None, method=None):
    h = {"X-Forwarded-Proto": "https", "Content-Type": "application/json"}
    if token: h["Authorization"] = "Bearer " + token
    r = urllib.request.Request(url, json.dumps(body).encode() if body is not None else None, h, method=method)
    try:
        with urllib.request.urlopen(r, timeout=10) as f: return f.status, json.loads(f.read() or b"null")
    except urllib.error.HTTPError as e: return e.code, None

def ok(cond, what, detail=""):
    print(("✓ " if cond else "✗ ") + what, "" if cond else detail)
    if not cond: sys.exit(1)

drink = call(web + "/api/v1/menu")[1]["items"][0]
options = [g["options"][0]["id"] for g in drink["option_groups"] if g["min_select"]]
order = lambda name: {"order": {"source": "web", "customer_first_name": name, "customer_phone": PHONE,
                                "items": [{"menu_item_id": drink["id"], "option_ids": options}]}}
ok(call(web + "/api/v1/orders", order("Pat"))[0] == 201, "an order is placed, with a phone number")
ok(call(web + "/api/v1/orders", order("Refused"))[0] == 500, "a second one is refused by Postgres")
station = next(s for s in range(1, 9) if call(web + "/api/v1/kds/session", {"station_id": s, "barista_pin": "1234"})[0] == 201)
token = call(web + "/api/v1/kds/session", {"station_id": station, "barista_pin": "1234"})[1]["token"]
item = call(web + "/api/v1/kds/items/start", {}, token)[1]
ok(call(f"{web}/api/v1/kds/items/{item['id']}/finish", {}, token)[0] == 200, "the drink is made: the ready message is a job")

now = lambda: int(time.time() * 1000)
start = now() - 600_000
def get(path, **q): return call(f"{ozy}{path}?{urllib.parse.urlencode(q)}")[1]
def traces(): return get("/api/v1/traces", **{"from": start, "to": now() + 60_000, "limit": 100})["traces"]
def whole(t): return get(f"/api/v1/traces/{t['trace_id']}")
finish = None
for _ in range(40):
    time.sleep(1)
    for t in traces():
        full = json.dumps(whole(t))
        if "items/:id/finish" in full and "SendReadySmsJob" in full: finish = whole(t)
    if finish: break
ok(finish, "one trace holds the request and its job", json.dumps(traces())[:1500])
spans = finish["spans"]
services = {s["service"] for s in spans}
ok({"app-ruby-web", "app-ruby-worker"} <= services, f"from both processes, {len(spans)} spans", str(services))
names = {s["name"] for s in spans}
ok(any("postgres" in n for n in names) and any("redis" in n for n in names), "with Postgres and Redis spans", str(names))

trace = spans[0]["trace_id"]
time.sleep(12)
logs = get("/api/v1/logs", q="", **{"from": start, "to": now() + 60_000, "limit": 1000})["logs"]
mine = [l for l in logs if l.get("trace_id") == trace]
ok({"app-ruby-web", "app-ruby-worker"} <= {l["service"] for l in mine}, f"its request and job log lines are on it ({len(mine)})",
   json.dumps([l for l in logs if "finish" in l["message"] or "done" in l["message"]])[:1500])

everything = {t["trace_id"]: json.dumps(whole(t)) for t in traces()}
failed = [t for t in everything.values() if "CheckViolation" in t]
ok(failed, "the refused order's trace shows the database error's class")
print(f"scanning {len(everything)} traces and {len(logs)} logs")
leaks = [f"trace {t}: {DIGITS.search(s).group()}" for t, s in everything.items() if DIGITS.search(s)]
leaks += [f"log {l['service']}: {l['message'][:300]}" for l in logs if DIGITS.search(json.dumps(l))]
raw = [f for f in ("web", "worker") if DIGITS.search(open(f"{work}/logs/{f}.log").read())]
print("the app's own log files that hold the number:", raw or "none")
ok(not leaks, "no phone number anywhere in ozymandias", "\n".join(leaks))
PY
echo "app-ruby: all checks passed"
