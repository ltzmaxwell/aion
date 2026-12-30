#!/usr/bin/env python3
"""Reproducible live HTTPS (TLS 1.3) + on-disk SQLite3 benchmark: Aion vs Go.

Measures apples-to-apples performance on identical endpoints, identical system
`libsqlite3` (PRAGMA synchronous=FULL, journal_mode=DELETE, foreign_keys=ON,
temp_store=MEMORY, 1 Mutex-serialized connection), identical TLS 1.3 ECDSA P-256
keep-alive connections, and identical JSON + idempotency semantics.

Separately reports:
  1. Read-heavy (`GET /accounts/alice`): QPS, p50 / p95 / p99 latency
  2. Write-heavy (`POST /transfer`, ACID fsync): QPS, p50 / p95 / p99 latency
  3. Peak RSS (MiB) & binary size (KB)
  4. Developer build times: cold & warm `--dev` rebuilds vs release vs `go build`
"""
import argparse
import json
import os
import platform
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
BENCH_DIR = os.path.dirname(os.path.abspath(__file__))
AIONC = os.path.join(ROOT, "bin", "aionc")
AION_SRV_SRC = os.path.join(ROOT, "case-studies", "verified-ledger-service", "server", "main.ao")
GO_SRV_DIR = os.path.join(BENCH_DIR, "go_server")
CLIENT_SRC = os.path.join(BENCH_DIR, "bench_client.go")


def run_timed(cmd, cwd=None, env=None):
    t0 = time.perf_counter()
    res = subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True)
    dt_ms = (time.perf_counter() - t0) * 1000.0
    if res.returncode != 0:
        raise RuntimeError(f"command failed ({res.returncode}): {' '.join(cmd)}\n{res.stdout}\n{res.stderr}")
    return dt_ms, res.stdout


def sample_rss_kb(pid):
    try:
        out = subprocess.check_output(["ps", "-o", "rss=", "-p", str(pid)], text=True).strip()
        return int(out) if out else 0
    except Exception:
        return 0


def bench_server(name, server_bin, client_bin, reads, writes, conc, base_dir):
    data_dir = os.path.join(base_dir, f"data_{name}")
    os.makedirs(data_dir, exist_ok=True)
    run_timed([client_bin, "-gen-pki", data_dir])

    token = "bench-secret-token-2026"
    env = os.environ.copy()
    env["LEDGER_DATA_DIR"] = data_dir
    env["LEDGER_API_TOKEN"] = token

    proc = subprocess.Popen(
        [server_bin],
        cwd=data_dir,
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )

    port_file = os.path.join(data_dir, "port.txt")
    port = 0
    deadline = time.time() + 15.0
    while time.time() < deadline:
        if os.path.exists(port_file):
            raw = open(port_file).read().strip()
            if raw.isdigit() and int(raw) > 0:
                port = int(raw)
                break
        time.sleep(0.02)
    if port == 0:
        proc.kill()
        out, _ = proc.communicate(timeout=5)
        raise RuntimeError(f"{name} server never wrote port.txt:\n{out}")

    peak_rss_kb = [sample_rss_kb(proc.pid)]
    stop_sampler = threading.Event()

    def rss_loop():
        while not stop_sampler.is_set():
            v = sample_rss_kb(proc.pid)
            if v > peak_rss_kb[0]:
                peak_rss_kb[0] = v
            time.sleep(0.03)

    sampler = threading.Thread(target=rss_loop, daemon=True)
    sampler.start()

    try:
        _, client_out = run_timed([
            client_bin,
            "-port", str(port),
            "-ca", os.path.join(data_dir, "ca.pem"),
            "-token", token,
            "-reads", str(reads),
            "-writes", str(writes),
            "-concurrency", str(conc),
        ])
        data = json.loads(client_out)
    finally:
        stop_sampler.set()
        sampler.join(timeout=2)
        proc.send_signal(signal.SIGTERM)
        out, _ = proc.communicate(timeout=15)
        if proc.returncode != 0 or "SHUTDOWN_OK" not in out:
            raise RuntimeError(f"{name} unclean SIGTERM exit rc={proc.returncode}:\n{out}")

    data["peak_rss_mib"] = round(peak_rss_kb[0] / 1024.0, 2)
    data["binary_kb"] = round(os.path.getsize(server_bin) / 1024.0, 1)
    return data


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--smoke", action="store_true", help="fast parity smoke run")
    ap.add_argument("--reads", type=int, default=1200)
    ap.add_argument("--writes", type=int, default=200)
    ap.add_argument("--concurrency", type=int, default=4)
    ap.add_argument("--json-out", default="")
    args = ap.parse_args()

    if args.smoke:
        args.reads = 120
        args.writes = 24
        args.concurrency = 4

    if not os.path.exists(AIONC):
        raise SystemExit(f"missing {AIONC}; run `make aionc` first")

    with tempfile.TemporaryDirectory(prefix="aion_bench08_") as tmp:
        client_bin = os.path.join(tmp, "bench_client")
        run_timed(["go", "build", "-o", client_bin, CLIENT_SRC], cwd=BENCH_DIR)

        # Build times: Aion --dev cold (populate cache) & warm (2nd build), Aion release, Go build
        aion_dev_bin = os.path.join(tmp, "aion_dev")
        aion_rel_bin = os.path.join(tmp, "aion_rel")
        go_bin = os.path.join(tmp, "go_srv")

        # Use an isolated cache dir for Aion cold -> warm --dev measurement.
        aion_cache_env = os.environ.copy()
        aion_cache_env["AION_CACHE_DIR"] = os.path.join(tmp, "aion_cache")
        aion_dev_cold_ms, _ = run_timed([AIONC, "build", "--strict-caps", "--dev", "-o", aion_dev_bin, AION_SRV_SRC], cwd=ROOT, env=aion_cache_env)
        aion_dev_warm_ms, _ = run_timed([AIONC, "build", "--strict-caps", "--dev", "-o", aion_dev_bin, AION_SRV_SRC], cwd=ROOT, env=aion_cache_env)
        aion_rel_ms, _ = run_timed([AIONC, "build", "--strict-caps", "-o", aion_rel_bin, AION_SRV_SRC], cwd=ROOT)
        go_build_ms, _ = run_timed(["go", "build", "-o", go_bin, "."], cwd=GO_SRV_DIR)

        aion_res = bench_server("aion", aion_rel_bin, client_bin, args.reads, args.writes, args.concurrency, tmp)
        go_res = bench_server("go", go_bin, client_bin, args.reads, args.writes, args.concurrency, tmp)

        aion_res["build_dev_cold_ms"] = round(aion_dev_cold_ms, 1)
        aion_res["build_dev_warm_ms"] = round(aion_dev_warm_ms, 1)
        aion_res["build_rel_ms"] = round(aion_rel_ms, 1)
        go_res["build_ms"] = round(go_build_ms, 1)

        summary = {
            "platform": f"{platform.system()} {platform.machine()}",
            "go_version": subprocess.check_output(["go", "version"], text=True).strip(),
            "reads": args.reads,
            "writes": args.writes,
            "concurrency": args.concurrency,
            "aion": aion_res,
            "go": go_res,
        }

        if args.json_out:
            with open(args.json_out, "w") as f:
                json.dump(summary, f, indent=2)

        print(f"=== Live HTTPS (TLS 1.3) + On-Disk SQLite3 Benchmark ({summary['platform']}) ===")
        print(f"Config: reads={args.reads}, writes={args.writes}, concurrency={args.concurrency}, PRAGMA synchronous=FULL, journal_mode=DELETE")
        print()
        print("| Metric | Aion (`std/https` + `std/sqlite` `OpenInDir`) | Go (`net/http` + cgo `libsqlite3`) |")
        print("| :--- | ---: | ---: |")
        print(f"| Read-heavy QPS (`GET /accounts/alice`) | {aion_res['read']['qps']:.1f} req/s | {go_res['read']['qps']:.1f} req/s |")
        print(f"| Read latency p50 / p95 / p99 | {aion_res['read']['p50_ms']:.2f} / {aion_res['read']['p95_ms']:.2f} / {aion_res['read']['p99_ms']:.2f} ms | {go_res['read']['p50_ms']:.2f} / {go_res['read']['p95_ms']:.2f} / {go_res['read']['p99_ms']:.2f} ms |")
        print(f"| Write-heavy QPS (`POST /transfer`, fsync) | {aion_res['write']['qps']:.1f} req/s | {go_res['write']['qps']:.1f} req/s |")
        print(f"| Write latency p50 / p95 / p99 | {aion_res['write']['p50_ms']:.2f} / {aion_res['write']['p95_ms']:.2f} / {aion_res['write']['p99_ms']:.2f} ms | {go_res['write']['p50_ms']:.2f} / {go_res['write']['p95_ms']:.2f} / {go_res['write']['p99_ms']:.2f} ms |")
        print(f"| Peak RSS | {aion_res['peak_rss_mib']:.2f} MiB | {go_res['peak_rss_mib']:.2f} MiB |")
        print(f"| Binary size | {aion_res['binary_kb']:.1f} KB | {go_res['binary_kb']:.1f} KB |")
        print(f"| Dev cold / warm build | {aion_res['build_dev_cold_ms']:.0f} / {aion_res['build_dev_warm_ms']:.0f} ms | {go_res['build_ms']:.0f} ms (`go build`) |")
        print(f"| Release build | {aion_res['build_rel_ms']:.0f} ms | {go_res['build_ms']:.0f} ms |")
        print(f"| Audit (`total_supply`, `integrity`) | {aion_res['audit']['total_supply']}, {aion_res['audit']['integrity']} | {go_res['audit']['total_supply']}, {go_res['audit']['integrity']} |")

        if aion_res["read"]["errors"] != 0 or aion_res["write"]["errors"] != 0 or go_res["read"]["errors"] != 0 or go_res["write"]["errors"] != 0:
            raise SystemExit("benchmark encountered request errors!")


if __name__ == "__main__":
    main()
