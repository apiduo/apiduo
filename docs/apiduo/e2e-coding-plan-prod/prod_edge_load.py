#!/usr/bin/env python3
"""Bounded public-edge load probe (HTTPS, HTTP/1.1 keep-alive) for apiduo.cn."""
import http.client
import random
import ssl
import statistics
import sys
import threading
import time

HOST = "apiduo.cn"
WORKERS = int(sys.argv[1]) if len(sys.argv) > 1 else 8
DURATION = float(sys.argv[2]) if len(sys.argv) > 2 else 5.0
ENDPOINTS = [
    ("/api/status", 35),
    ("/api/apiduo/coding-plans/public", 30),
    ("/", 15),
    ("/pricing", 10),
    ("/api/announcements/rss", 10),
]
CTX = ssl.create_default_context()


def pct(vals, p):
    if not vals:
        return 0.0
    vals = sorted(vals)
    return vals[min(len(vals) - 1, int(round(p / 100 * (len(vals) - 1))))]


def main():
    results, errors, lock = [], [], threading.Lock()
    stop = threading.Event()

    def worker():
        conn = None
        local, lerr = [], []
        while not stop.is_set():
            path = random.choices([e[0] for e in ENDPOINTS], weights=[e[1] for e in ENDPOINTS], k=1)[0]
            t0 = time.perf_counter()
            try:
                if conn is None:
                    conn = http.client.HTTPSConnection(HOST, 443, timeout=15, context=CTX)
                conn.request("GET", path, headers={"Host": HOST, "Accept-Encoding": "gzip", "User-Agent": "prod-edge-load/1.0"})
                r = conn.getresponse()
                data = r.read()
                dur = (time.perf_counter() - t0) * 1000
                local.append((path, r.status, dur, len(data)))
                if r.will_close:
                    conn.close()
                    conn = None
            except Exception as exc:  # noqa: BLE001
                lerr.append(f"{path}: {type(exc).__name__}: {exc}")
                try:
                    if conn:
                        conn.close()
                except Exception:
                    pass
                conn = None
                time.sleep(0.05)
        if conn:
            conn.close()
        with lock:
            results.extend(local)
            errors.extend(lerr)

    ts = [threading.Thread(target=worker, daemon=True) for _ in range(WORKERS)]
    t0 = time.perf_counter()
    for t in ts:
        t.start()
    time.sleep(DURATION)
    stop.set()
    for t in ts:
        t.join(timeout=10)
    elapsed = time.perf_counter() - t0
    lat = [r[2] for r in results]
    statuses = {}
    for r in results:
        statuses[r[1]] = statuses.get(r[1], 0) + 1
    print(f"workers={WORKERS} dur={elapsed:.1f}s total={len(results)} qps={len(results)/elapsed:.1f} errors={len(errors)} statuses={statuses}")
    print(f"latency_ms p50={pct(lat,50):.1f} p90={pct(lat,90):.1f} p95={pct(lat,95):.1f} p99={pct(lat,99):.1f} max={max(lat) if lat else 0:.1f} mean={statistics.mean(lat) if lat else 0:.1f}")
    bp = {}
    for path, st, dur, size in results:
        bp.setdefault(path, []).append(dur)
    for path, vals in sorted(bp.items()):
        print(f"  {path:38s} n={len(vals):4d} p50={pct(vals,50):6.1f} p95={pct(vals,95):6.1f}")
    if errors:
        print("errors sample:", errors[:5])


if __name__ == "__main__":
    main()
