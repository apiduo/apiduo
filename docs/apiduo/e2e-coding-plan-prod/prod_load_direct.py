#!/usr/bin/env python3
"""Direct app-loopback load test against production apiduo-cn (127.0.0.1:39047).

Read-only endpoints only; samples container stats before/during/after.
"""
import http.client
import random
import re
import statistics
import subprocess
import threading
import time

HOST = "127.0.0.1"
PORT = 39047
HOST_HEADER = "apiduo.cn"


def fetch_static_asset():
    c = http.client.HTTPConnection(HOST, PORT, timeout=10)
    c.request("GET", "/", headers={"Host": HOST_HEADER})
    r = c.getresponse()
    body = r.read().decode("utf-8", "replace")
    c.close()
    m = re.search(r"/static/js/[A-Za-z0-9._/-]+\.js", body)
    return m.group(0) if m else "/static/js/index.js"


def sample_stats(label):
    out = subprocess.run(
        ["docker", "stats", "--no-stream", "--format", "{{.Name}} {{.CPUPerc}} {{.MemUsage}} {{.MemPerc}}",
         "apiduo-cn", "apiduo-cn-mysql", "apiduo-cn-redis", "apiduo-cn-clickhouse"],
        capture_output=True, text=True, timeout=20)
    print(f"[stats {label}] " + " | ".join(line.strip() for line in out.stdout.strip().splitlines()))


def pct(values, p):
    if not values:
        return 0.0
    values = sorted(values)
    idx = min(len(values) - 1, int(round((p / 100.0) * (len(values) - 1))))
    return values[idx]


def run_stage(workers, duration, endpoints):
    results = []
    errors = []
    lock = threading.Lock()
    stop = threading.Event()

    def worker(wid):
        conn = None
        local = []
        local_err = []
        try:
            while not stop.is_set():
                path = random.choices([e[0] for e in endpoints], weights=[e[1] for e in endpoints], k=1)[0]
                start = time.perf_counter()
                try:
                    if conn is None:
                        conn = http.client.HTTPConnection(HOST, PORT, timeout=15)
                    conn.request("GET", path, headers={"Host": HOST_HEADER, "Accept-Encoding": "gzip", "User-Agent": "prod-load-e2e/1.0"})
                    resp = conn.getresponse()
                    data = resp.read()
                    dur = (time.perf_counter() - start) * 1000.0
                    local.append((path, resp.status, dur, len(data)))
                    if resp.will_close:
                        conn.close()
                        conn = None
                except Exception as exc:  # noqa: BLE001
                    local_err.append(f"{path}: {type(exc).__name__}: {exc}")
                    try:
                        if conn:
                            conn.close()
                    except Exception:
                        pass
                    conn = None
                    time.sleep(0.05)
        finally:
            if conn:
                try:
                    conn.close()
                except Exception:
                    pass
            with lock:
                results.extend(local)
                errors.extend(local_err)

    # sample stats in background
    stop_sample = threading.Event()

    def sampler():
        while not stop_sample.is_set():
            time.sleep(3)
            try:
                sample_stats("during")
            except Exception as exc:  # noqa: BLE001
                print("[stats error]", exc)

    threads = [threading.Thread(target=worker, args=(i,), daemon=True) for i in range(workers)]
    t0 = time.perf_counter()
    for t in threads:
        t.start()
    st = threading.Thread(target=sampler, daemon=True)
    st.start()
    time.sleep(duration)
    stop.set()
    for t in threads:
        t.join(timeout=10)
    elapsed = time.perf_counter() - t0
    stop_sample.set()
    st.join(timeout=5)

    lat = [r[2] for r in results]
    statuses = {}
    for r in results:
        statuses[r[1]] = statuses.get(r[1], 0) + 1
    total = len(results)
    total_bytes = sum(r[3] for r in results)
    print(f"\n== stage workers={workers} duration={elapsed:.1f}s total={total} qps={total/elapsed:.1f} errors={len(errors)} bytes={total_bytes}")
    print(f"   statuses={statuses}")
    print(f"   latency_ms p50={pct(lat,50):.1f} p90={pct(lat,90):.1f} p95={pct(lat,95):.1f} p99={pct(lat,99):.1f} max={max(lat) if lat else 0:.1f} mean={statistics.mean(lat) if lat else 0:.1f}")
    by_path = {}
    for path, status, dur, size in results:
        by_path.setdefault(path, []).append(dur)
    for path, vals in sorted(by_path.items()):
        print(f"   {path:42s} n={len(vals):5d} p50={pct(vals,50):6.1f} p95={pct(vals,95):6.1f} p99={pct(vals,99):6.1f}")
    if errors:
        print("   sample errors:", errors[:5])
    return total, errors, statuses


if __name__ == "__main__":
    asset = fetch_static_asset()
    print("static asset:", asset)
    endpoints = [
        ("/api/status", 30),
        ("/api/apiduo/coding-plans/public", 20),
        ("/", 15),
        ("/pricing", 10),
        ("/api/pricing", 10),
        (asset, 15),
    ]
    sample_stats("baseline")
    run_stage(20, 8, endpoints)
    sample_stats("after-stage1")
    run_stage(60, 10, endpoints)
    sample_stats("after-stage2")
