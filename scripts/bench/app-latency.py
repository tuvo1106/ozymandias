#!/usr/bin/env python3
"""How much latency the SDK adds to an app's requests (docs/plan/M7-hardening.md §9).

Sends the same request to several copies of one app in turn and compares them. Two copies must have the SDK
off: "off", the baseline, and "control". The difference between those two is what this method reports when there
is nothing to find, so a difference for "on" means something only if it is larger.

    scripts/bench/app-latency.py --seconds 60 --path /api/v1/problems \
        off=http://127.0.0.1:8101 control=http://127.0.0.1:8102 on=http://127.0.0.1:8103

The copies take turns request by request, in a new random order each round, so whatever else the machine is doing falls on all of
them alike. Each worker waits for its answer before it sends the next. The intervals are 95%, from a
bootstrap over blocks of consecutive rounds, because slow requests come in bursts and are not independent.
Any failed request fails the run. Set APP_TOKEN to send a bearer token, or APP_COOKIE a cookie.
Standard library only.
"""

import argparse
import http.client
import os
import random
import threading
import time
from urllib.parse import urlsplit

BLOCKS = 40


def worker(targets, paths, headers, warm_until, stop_at, out, errors, seed):
    rng = random.Random(seed)
    conns = {}
    for name, url in targets:
        u = urlsplit(url)
        conns[name] = http.client.HTTPConnection(u.hostname, u.port, timeout=10)
    names = [n for n, _ in targets]
    while (now := time.monotonic()) < stop_at and len(errors) < 100:
        path = rng.choice(paths)
        rng.shuffle(names)
        row = {}
        for name in names:
            t = time.perf_counter()
            try:
                conns[name].request("GET", path, headers=headers)
                r = conns[name].getresponse()
                r.read()
                if r.status != 200:
                    raise OSError(f"{path}: HTTP {r.status}")
            except (OSError, http.client.HTTPException) as e:
                errors.append((name, repr(e)))
                conns[name].close()
                break
            row[name] = (time.perf_counter() - t) * 1000
        # A round counts only if every copy answered, so that all have the same requests.
        if len(row) == len(targets) and now >= warm_until:
            out.append((now, row))


def quantile(sorted_values, q):
    return sorted_values[min(int(q * len(sorted_values)), len(sorted_values) - 1)]


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("targets", nargs="+", metavar="name=url")
    ap.add_argument("--path", action="append", required=True)
    ap.add_argument("--seconds", type=float, default=60)
    ap.add_argument("--warmup", type=float, default=3)
    ap.add_argument("--workers", type=int, default=1)
    ap.add_argument("--label", default="")
    a = ap.parse_args()
    targets = [tuple(t.split("=", 1)) for t in a.targets]
    if targets[0][0] != "off" or "control" not in dict(targets):
        ap.error("the first target must be off=URL, and there must be a control=URL")

    headers = {}
    if token := os.environ.get("APP_TOKEN"):  # from the environment, so that it is not in the process list
        headers["Authorization"] = f"Bearer {token}"
    if cookie := os.environ.get("APP_COOKIE"):
        headers["Cookie"] = cookie
    rounds, errors = [], []
    start = time.monotonic()
    threads = [threading.Thread(target=worker, args=(
        targets, a.path, headers, start + a.warmup, start + a.warmup + a.seconds, rounds, errors, i)) for i in range(a.workers)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    if errors:
        # A failed request has no latency to compare, and leaving it out would hide the worst stalls (a
        # timeout is the slowest answer there is), so any failure fails the run.
        counts = ", ".join(f"{n} {sum(e[0] == n for e in errors)}" for n, _ in targets)
        raise SystemExit(f"{a.label or 'run'}: requests failed ({counts}), for example {errors[0][0]}: {errors[0][1]}")
    if len(rounds) < 1000:
        raise SystemExit(f"only {len(rounds)} complete rounds: too few for a p99")
    rounds.sort(key=lambda r: r[0])
    size = len(rounds) // BLOCKS
    blocks = [[row for _, row in rounds[i * size:(i + 1) * size]] for i in range(BLOCKS)]

    def stats(chosen):
        out = {}
        for name, _ in targets:
            v = sorted(row[name] for b in chosen for row in b)
            out[name] = (sum(v) / len(v), quantile(v, 0.5), quantile(v, 0.99))
        return out

    point = stats(blocks)
    rng = random.Random(1)
    boot = [stats(rng.choices(blocks, k=BLOCKS)) for _ in range(400)]
    print(f"{a.label or 'run'}: {size * BLOCKS} requests per copy, {a.workers} at a time")
    print(f"  {'':8} {'mean':>7} {'p50':>7} {'p99':>7}   difference from off, ms (95% interval)")
    for name, _ in targets:
        line = f"  {name:8} " + " ".join(f"{x:7.2f}" for x in point[name])
        if name != "off":
            for i, label in ((1, "p50"), (2, "p99")):
                d = sorted(b[name][i] - b["off"][i] for b in boot)
                line += f"   {label} {point[name][i] - point['off'][i]:+.2f} ({quantile(d, .025):+.2f} to {quantile(d, .975):+.2f})"
        print(line)


if __name__ == "__main__":
    main()
