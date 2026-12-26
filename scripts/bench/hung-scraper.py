#!/usr/bin/env python3
"""Does a scraper that hangs slow down the app it scrapes? (docs/plan/M7-hardening.md §6, for an app that is only scraped.)

    scripts/bench/hung-scraper.py --hung 20 http://127.0.0.1:3000/metrics http://127.0.0.1:3000/up

Times each URL with no hung clients and then with them, several times over, alternating so that a machine that gets busier
does not look like an effect. The hung clients connect to the first URL and then either send half a request, or send a whole one and never
read the answer. Run it on the app's own network: a port forwarder in between would read the
answers for the hung clients. Any failed request fails the run. Standard library only.
"""

import argparse
import http.client
import socket
import time
from urllib.parse import urlsplit


def hang(u, n):
    socks = []
    for i in range(n):
        s = socket.socket()
        s.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 1024)  # so that an unread answer backs up at the server
        s.settimeout(5)
        s.connect((u.hostname, u.port))
        head = f"GET {u.path} HTTP/1.1\r\nHost: {u.netloc}\r\n"
        s.sendall((head if i % 2 == 0 else head + "\r\n").encode())
        socks.append(s)
    return socks


def check_held(socks):
    """Fails unless every half-sent request is still open and unanswered: a server that dropped them was not tested."""
    for s in socks[::2]:
        s.setblocking(False)
        try:
            got = s.recv(1)
        except BlockingIOError:
            continue
        except OSError as e:
            got = repr(e)
        raise SystemExit(f"the server gave up on a hung client during the timing ({got!r}), so this shows nothing; try fewer --requests")


def timed(u, n):
    out = []
    for _ in range(n):
        c = http.client.HTTPConnection(u.hostname, u.port, timeout=10)
        t = time.perf_counter()
        c.request("GET", u.path)
        r = c.getresponse()
        r.read()
        out.append((time.perf_counter() - t) * 1000)
        c.close()
        if r.status != 200:
            raise SystemExit(f"{u.geturl()}: HTTP {r.status}")
    return out


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("urls", nargs="+")
    ap.add_argument("--hung", type=int, default=20)
    ap.add_argument("--requests", type=int, default=100, help="per URL and phase")
    ap.add_argument("--rounds", type=int, default=4)
    a = ap.parse_args()
    urls = [urlsplit(u) for u in a.urls]
    for u in urls:
        timed(u, 30)  # warm up
    got = {(u, h): [] for u in urls for h in (False, True)}
    for _ in range(a.rounds):
        for hung in (False, True):
            socks = hang(urls[0], a.hung) if hung else []
            time.sleep(1)  # the app first answers the requests that were sent whole; that is load, not hanging
            for u in urls:
                got[u, hung] += timed(u, a.requests)
            check_held(socks)
            for s in socks:
                s.close()
    for u in urls:
        row = []
        for hung in (False, True):
            v = sorted(got[u, hung])
            row.append("p50 %.2f p99 %.2f max %.2f" % (v[len(v) // 2], v[int(len(v) * 0.99)], v[-1]))
        print(f"{u.path}: {len(v)} requests each, ms\n  no hung clients:  {row[0]}\n  {a.hung} hung clients:  {row[1]}")


if __name__ == "__main__":
    main()
