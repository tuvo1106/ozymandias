#!/usr/bin/env python3
"""Post an hour of synthetic metrics and logs to ozyd, so that every widget of the shipped dashboards has data.

For looking at the dashboards and for the UI e2e test. Two services (a web api and a worker behind a queue)
and their containers, with a daily-looking wave, noise, and one incident fifteen minutes ago: errors, slow
requests and a backlog. Everything is invented: no app, no real data. ozymandias's own metrics are not
seeded; a running ozyd and agent send them.

    python3 scripts/seed-dashboards.py                    # ozyd on localhost:9400, service "shop-api"
    python3 scripts/seed-dashboards.py --minutes 5 --service e2e-1    # a new name per run on a store you keep
"""
import argparse
import json
import math
import os
import random
import time
import urllib.request

STEP = 10
GAMMA = (1 + 0.01) / (1 - 0.01)  # exactly the agent's: ozyd refuses to merge sketches whose gammas differ
ROUTES = {"/api/items": (22, 18), "/api/items/{id}": (35, 9), "/api/orders": (8, 60), "/api/search": (12, 120)}  # req/s, ms
QUEUES = ("default", "judge")
CONTAINERS = {"api": (35, 210), "worker": (60, 340), "postgres": (18, 420), "redis": (4, 48)}  # CPU %, MB
LOGS = [
    ("info", "request completed"), ("info", "cache refreshed"), ("info", "job finished"),
    ("warn", "slow query: 412 ms"), ("error", "upstream timed out after 3 attempts"),
]


def sketch(values):
    bins = {}
    for v in values:
        k = math.ceil(math.log(v) / math.log(GAMMA))
        bins[k] = bins.get(k, 0) + 1
    return {"gamma": GAMMA, "count": len(values), "sum": sum(values), "min": min(values), "max": max(values),
            "zero_count": 0, "bins": sorted(map(list, bins.items())), "neg_bins": []}


def build(service: str, start: int, end: int, rng: random.Random):
    """Returns (series, sketches) keyed by (metric, type, tags)."""
    series, sketches = {}, {}
    incident = end - 15 * 60

    # The host keeps two runs apart: a store refuses points older than a series' newest.
    common = ("env:dev", f"host:{service}")

    def put(metric, typ, ts, value, *tags):
        series.setdefault((metric, typ, tuple(sorted((*tags, *common)))), []).append([ts, round(value, 3)])

    def dist(metric, ts, values, *tags):
        sketches.setdefault((metric, tuple(sorted((*tags, *common)))), []).append({"ts": ts, "sketch": sketch(values)})

    for ts in range(start, end, STEP):
        wave = 1 + 0.35 * math.sin(ts / 700) + 0.1 * math.sin(ts / 130)
        bad = max(0.0, 1 - abs(ts - incident) / 240)
        for route, (rate, ms) in ROUTES.items():
            n = max(1, round(rate * STEP * wave * rng.uniform(0.9, 1.1)))
            failed = round(n * 0.18 * bad)
            tags = (f"service:{service}", f"route:{route}", "method:GET")
            put("http.request.count", "count", ts, n - failed, *tags, "status:200")
            if failed:
                put("http.request.count", "count", ts, failed, *tags, "status:503")
            dist("http.request.duration", ts, [ms * (1 + 4 * bad) * rng.lognormvariate(0, 0.45) for _ in range(min(n, 60))], *tags)
        for q in QUEUES:
            depth = (3 if q == "default" else 7) * wave + 90 * bad * (q == "judge") + rng.uniform(0, 2)
            put("arq.queue.depth", "gauge", ts, round(depth), f"queue:{q}")
            put("arq.queue.oldest_age_seconds", "gauge", ts, depth * 0.7, f"queue:{q}")
        for fn, rate in (("judge_submission", 9), ("send_email", 4), ("sweep", 1)):
            put("arq.job.count", "count", ts, round(rate * wave * rng.uniform(0.7, 1.3)), f"function:{fn}")
        for lang, ms in (("python", 420), ("go", 260), ("rust", 610)):
            dist("judge.run.duration", ts, [ms * rng.lognormvariate(0, 0.3) for _ in range(5)], f"language:{lang}")
        for status, rate in (("accepted", 6), ("wrong_answer", 3), ("timeout", 0.7), ("runtime_error", 0.4)):
            put("submission.verdict", "count", ts, round(rate * wave * rng.uniform(0.6, 1.4)), f"status:{status}")
        for code, rate in ((0, 8), (1, 2), (137, 0.6)):
            put("container.exits", "count", ts, round(rate * wave * rng.uniform(0.5, 1.5)), f"exit_code:{code}", "container_name:judge")
        for name, (cpu, mb) in CONTAINERS.items():
            tags = ("compose_project:shop", f"compose_service:{name}", f"container_name:shop-{name}")
            put("container.cpu.usage", "gauge", ts, cpu * wave * (1 + bad) * rng.uniform(0.9, 1.1), *tags)
            put("container.memory.usage", "gauge", ts, mb * 1e6 * (1 + 0.1 * (ts - start) / (end - start)), *tags)
    return series, sketches


def logs(service, start, end, rng):
    out = []
    incident = end - 15 * 60
    for ts in range(start, end, 4):
        near = abs(ts - incident) < 240
        status, message = rng.choices(LOGS, (40, 20, 20, 6, 45 if near else 1))[0]
        out.append({"ts": ts * 1000 + rng.randint(0, 999), "message": message, "status": status, "service": service, "source": "seed",
                    "host": service, "tags": ["env:dev"], "attrs": {"route": rng.choice(list(ROUTES)), "ms": rng.randint(4, 900)}})
    return out


def post(base, path, key, items, size):
    rejected = 0
    for i in range(0, len(items), size):
        body = json.dumps({key: items[i : i + size]}).encode()
        req = urllib.request.Request(base + path, body, {"Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=20) as r:
                answer = json.load(r)
        except OSError as e:
            raise SystemExit(f"seed-dashboards: posting to {base}{path} failed: {e}")
        if answer.get("rejected"):
            rejected += len(answer["rejected"]) if isinstance(answer["rejected"], list) else answer["rejected"]
            print(f"{path}: {json.dumps(answer)[:300]}")
    return rejected


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--service", default="shop-api")
    ap.add_argument("--minutes", type=int, default=55, help="how far back to start; ozyd refuses points over an hour old")
    ap.add_argument("--ozyd", default=os.environ.get("OZY_URL", "http://localhost:9400"))
    a = ap.parse_args()
    rng = random.Random(a.service)
    end = int(time.time()) // STEP * STEP
    start = end - a.minutes * 60
    series, sketches = build(a.service, start, end, rng)
    lines = logs(a.service, start, end, rng)
    rejected = post(a.ozyd, "/v1/series", "series",
                    [{"metric": m, "type": t, "interval": 0 if t == "gauge" else STEP, "tags": list(tags), "points": p} for (m, t, tags), p in series.items()], 200)
    rejected += post(a.ozyd, "/v1/sketches", "sketches",
                     [{"metric": m, "tags": list(tags), "interval": STEP, "points": p} for (m, tags), p in sketches.items()], 5)
    rejected += post(a.ozyd, "/v1/logs", "logs", lines, 500)
    print(f"posted {len(series)} series, {len(sketches)} sketch series and {len(lines)} logs over {a.minutes} min to {a.ozyd}; {rejected} rejected")
    if rejected:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
