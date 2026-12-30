#!/usr/bin/env python3
"""Reproducible live HTTPS (TLS 1.3) + on-disk SQLite3 benchmark: Aion vs Go.

Methodology:
  - Runs `--runs` (default 5) alternating iterations (`aion,go` / `go,aion`) on
    fresh data directories with parallel TLS 1.3 keep-alive warmup across all
    client workers before timing begins.
  - Reports median and (min–max) spread for read-heavy (`GET /accounts/alice`)
    and write-heavy (`POST /transfer`, ACID fsync) QPS and p50/p95/p99 latency.
  - Measures true OS kernel Peak RSS via `os.wait4` (`ru_maxrss`), avoiding
    polling bias.
  - Measures fair isolated-cache cold, warm-unchanged, and warm-1-line-edit
    build times for both Aion (`--dev` and release) and Go (`GOCACHE`).
"""
import argparse
import json
import os
import platform
import shutil
import signal
import statistics
import subprocess
import sys
import tempfile
import time

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
BENCH_DIR = os.path.dirname(os.path.abspath(__file__))
AIONC = os.path.join(ROOT, "bin", "aionc")
AION_CASE_DIR = os.path.join(ROOT, "case-studies", "verified-ledger-service")
AION_SRV_SRC = os.path.join(AION_CASE_DIR, "server", "main.ao")
GO_SRV_DIR = os.path.join(BENCH_DIR, "go_server")
CLIENT_SRC = os.path.join(BENCH_DIR, "bench_client.go")


def run_timed(cmd, cwd=None, env=None):
    t0 = time.perf_counter()
    res = subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True)
    dt_ms = (time.perf_counter() - t0) * 1000.0
    if res.returncode != 0:
        raise RuntimeError(f"command failed ({res.returncode}): {' '.join(cmd)}\n{res.stdout}\n{res.stderr}")
    return dt_ms, res.stdout


def ru_maxrss_mib(rusage):
    # On macOS (Darwin), ru_maxrss is in bytes; on Linux, it is in KiB.
    if platform.system() == "Darwin":
        return rusage.ru_maxrss / (1024.0 * 1024.0)
    return rusage.ru_maxrss / 1024.0


def fs_type_for(path):
    try:
        if platform.system() == "Darwin":
            # On macOS, `df -T` filters by type rather than printing it; inspect `mount`.
            dev = subprocess.check_output(["df", path], text=True).splitlines()[1].split()[0]
            for line in subprocess.check_output(["mount"], text=True).splitlines():
                if line.startswith(dev + " on ") and "(" in line:
                    return line.split("(", 1)[1].split(",", 1)[0].strip()
            return dev
        out = subprocess.check_output(["df", "-T", path], text=True).splitlines()
        if len(out) >= 2:
            cols = out[1].split()
            return cols[1] if len(cols) >= 2 else "unknown"
    except Exception:
        pass
    return "unknown"


def linked_lib_path(binary, needle):
    try:
        if platform.system() == "Darwin":
            out = subprocess.check_output(["otool", "-L", binary], text=True)
            for line in out.splitlines()[1:]:
                p = line.strip().split(" ", 1)[0]
                if needle in p:
                    return p
        else:
            out = subprocess.check_output(["ldd", binary], text=True)
            for line in out.splitlines():
                if needle in line and "=>" in line:
                    rhs = line.split("=>", 1)[1].strip().split(" ", 1)[0]
                    if rhs and rhs != "not":
                        return rhs
    except Exception:
        pass
    return ""


def detect_loaded_versions(aion_bin, go_bin):
    import ctypes
    go_ver = subprocess.check_output(["go", "version"], text=True).strip()

    def query_sqlite(bin_path):
        lib_path = linked_lib_path(bin_path, "sqlite3")
        if not lib_path:
            return "unknown"
        try:
            lib = ctypes.CDLL(lib_path)
            lib.sqlite3_libversion.restype = ctypes.c_char_p
            return f"{lib.sqlite3_libversion().decode()} ({lib_path})"
        except Exception:
            return lib_path

    def query_openssl(bin_path):
        lib_path = linked_lib_path(bin_path, "libcrypto") or linked_lib_path(bin_path, "libssl")
        if not lib_path:
            return "unknown"
        try:
            lib = ctypes.CDLL(lib_path)
            lib.OpenSSL_version.argtypes = [ctypes.c_int]
            lib.OpenSSL_version.restype = ctypes.c_char_p
            return f"{lib.OpenSSL_version(0).decode()} ({lib_path})"
        except Exception:
            return lib_path

    return go_ver, query_sqlite(aion_bin), query_sqlite(go_bin), query_openssl(aion_bin)


def bench_once(name, server_bin, client_bin, reads, writes, conc, data_root, run_idx, sqlite_mode, batches=0, batch_size=50):
    data_dir = os.path.join(data_root, f"run{run_idx}_{name}")
    os.makedirs(data_dir, exist_ok=True)
    run_timed([client_bin, "-gen-pki", data_dir])

    token = "bench-secret-token-2026"
    env = os.environ.copy()
    env["LEDGER_DATA_DIR"] = data_dir
    env["LEDGER_API_TOKEN"] = token
    env["LEDGER_SQLITE_MODE"] = sqlite_mode

    log_path = os.path.join(data_dir, "server.log")
    log_f = open(log_path, "w+")
    proc = subprocess.Popen(
        [server_bin, "--sqlite-mode", sqlite_mode],
        cwd=data_dir,
        env=env,
        stdout=log_f,
        stderr=subprocess.STDOUT,
    )

    data = None
    primary_err = None
    peak_rss = 0.0
    pragmas_line = ""
    try:
        port_file = os.path.join(data_dir, "port.txt")
        port = 0
        deadline = time.time() + 15.0
        while time.time() < deadline:
            if os.path.exists(port_file):
                raw = open(port_file).read().strip()
                if raw.isdigit() and int(raw) > 0:
                    port = int(raw)
                    break
            time.sleep(0.015)
        if port == 0:
            raise RuntimeError(f"{name} server never wrote port.txt")

        client_cmd = [
            client_bin,
            "-port", str(port),
            "-ca", os.path.join(data_dir, "ca.pem"),
            "-token", token,
            "-reads", str(reads),
            "-writes", str(writes),
            "-concurrency", str(conc),
        ]
        if sqlite_mode.startswith("wal-"):
            client_cmd.append("-checkpoint")
        if batches > 0:
            client_cmd.extend(["-batches", str(batches), "-batch-size", str(batch_size)])
        _, client_out = run_timed(client_cmd)
        data = json.loads(client_out)
    except Exception as exc:
        primary_err = exc
    finally:
        # Use os.kill directly (never proc.send_signal, which calls proc.poll() and
        # reaps a crashed process before os.wait4 can collect exit status + ru_maxrss).
        try:
            os.kill(proc.pid, signal.SIGTERM)
        except ProcessLookupError:
            pass
        deadline = time.time() + 15.0
        exited = False
        exit_status = 0
        while time.time() < deadline:
            try:
                wpid, st, rusage = os.wait4(proc.pid, os.WNOHANG)
            except ChildProcessError:
                break
            if wpid == proc.pid:
                exited = True
                exit_status = st
                peak_rss = ru_maxrss_mib(rusage)
                break
            time.sleep(0.01)
        if not exited:
            try:
                os.kill(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            try:
                _, exit_status, rusage = os.wait4(proc.pid, 0)
                peak_rss = ru_maxrss_mib(rusage)
            except ChildProcessError:
                pass
        log_f.flush()
        log_f.seek(0)
        srv_out = log_f.read()
        log_f.close()
        for line in srv_out.splitlines():
            if line.startswith("SQLITE_PRAGMAS "):
                pragmas_line = line[len("SQLITE_PRAGMAS "):].strip()
                break
        shutil.rmtree(data_dir, ignore_errors=True)

        if primary_err is not None:
            raise RuntimeError(f"{name} failed: {primary_err}\nserver log:\n{srv_out}") from primary_err
        if not exited or not os.WIFEXITED(exit_status) or os.WEXITSTATUS(exit_status) != 0 or "SHUTDOWN_OK" not in srv_out:
            raise RuntimeError(f"{name} unclean SIGTERM exit (exited={exited} status={exit_status}):\n{srv_out}")
        if not pragmas_line:
            raise RuntimeError(f"{name} did not emit SQLITE_PRAGMAS line:\n{srv_out}")
        if name == "go" and "GO_SQLITE_VFS fullfsync=1 psow=0" not in srv_out:
            raise RuntimeError(f"go server did not confirm fullfsync=1 psow=0:\n{srv_out}")

    data["peak_rss_mib"] = peak_rss
    data["sqlite_pragmas"] = pragmas_line
    return data


def measure_builds(tmp):
    # Copy both servers into tmp so 1-line-edit tests never touch the workspace.
    aion_copy = os.path.join(tmp, "aion_proj")
    shutil.copytree(AION_CASE_DIR, aion_copy)
    aion_srv = os.path.join(aion_copy, "server", "main.ao")
    aion_dev_out = os.path.join(tmp, "aion_dev_bin")
    aion_rel_out = os.path.join(tmp, "aion_rel_bin")

    aion_env = os.environ.copy()
    aion_env["AION_CACHE_DIR"] = os.path.join(tmp, "aion_cache_dev")
    aion_dev_cold, _ = run_timed([AIONC, "build", "--strict-caps", "--dev", "-o", aion_dev_out, aion_srv], cwd=ROOT, env=aion_env)
    aion_dev_warm, _ = run_timed([AIONC, "build", "--strict-caps", "--dev", "-o", aion_dev_out, aion_srv], cwd=ROOT, env=aion_env)
    with open(aion_srv, "a") as f:
        f.write("\n// bench 1-line edit\n")
    aion_dev_edit, _ = run_timed([AIONC, "build", "--strict-caps", "--dev", "-o", aion_dev_out, aion_srv], cwd=ROOT, env=aion_env)

    aion_rel_env = os.environ.copy()
    aion_rel_env["AION_CACHE_DIR"] = os.path.join(tmp, "aion_cache_rel")
    aion_rel_cold, _ = run_timed([AIONC, "build", "--strict-caps", "-o", aion_rel_out, aion_srv], cwd=ROOT, env=aion_rel_env)

    go_copy = os.path.join(tmp, "go_proj")
    shutil.copytree(GO_SRV_DIR, go_copy)
    go_out = os.path.join(tmp, "go_srv_bin")
    go_env = os.environ.copy()
    go_env["GOCACHE"] = os.path.join(tmp, "go_cache")
    go_cold, _ = run_timed(["go", "build", "-o", go_out, "."], cwd=go_copy, env=go_env)
    go_warm, _ = run_timed(["go", "build", "-o", go_out, "."], cwd=go_copy, env=go_env)
    with open(os.path.join(go_copy, "main.go"), "a") as f:
        f.write("\n// bench 1-line edit\n")
    go_edit, _ = run_timed(["go", "build", "-o", go_out, "."], cwd=go_copy, env=go_env)

    return {
        "aion_rel_bin": aion_rel_out,
        "go_bin": go_out,
        "aion_binary_kb": round(os.path.getsize(aion_rel_out) / 1024.0, 1),
        "go_binary_kb": round(os.path.getsize(go_out) / 1024.0, 1),
        "aion_dev_cold_ms": round(aion_dev_cold, 1),
        "aion_dev_warm_ms": round(aion_dev_warm, 1),
        "aion_dev_edit_ms": round(aion_dev_edit, 1),
        "aion_rel_cold_ms": round(aion_rel_cold, 1),
        "go_cold_ms": round(go_cold, 1),
        "go_warm_ms": round(go_warm, 1),
        "go_edit_ms": round(go_edit, 1),
    }


def summarize_runs(runs):
    def med_spread(vals):
        return {
            "median": round(statistics.median(vals), 2),
            "min": round(min(vals), 2),
            "max": round(max(vals), 2),
        }

    out = {
        "read_qps": med_spread([r["read"]["qps"] for r in runs]),
        "read_p50_ms": med_spread([r["read"]["p50_ms"] for r in runs]),
        "read_p95_ms": med_spread([r["read"]["p95_ms"] for r in runs]),
        "read_p99_ms": med_spread([r["read"]["p99_ms"] for r in runs]),
        "write_qps": med_spread([r["write"]["qps"] for r in runs]),
        "write_p50_ms": med_spread([r["write"]["p50_ms"] for r in runs]),
        "write_p95_ms": med_spread([r["write"]["p95_ms"] for r in runs]),
        "write_p99_ms": med_spread([r["write"]["p99_ms"] for r in runs]),
        "peak_rss_mib": med_spread([r["peak_rss_mib"] for r in runs]),
        "sqlite_pragmas": runs[-1]["sqlite_pragmas"],
        "total_errors": sum(r["read"]["errors"] + r["write"]["errors"] + (r["batch"]["errors"] if r.get("batch") else 0) for r in runs),
        "audit": runs[-1]["audit"],
    }
    if any(r.get("checkpoint_ms") for r in runs):
        out["checkpoint_ms"] = med_spread([r.get("checkpoint_ms", 0.0) for r in runs])
    if runs[-1].get("batch"):
        bs = runs[-1].get("batch_size", 1)
        out["batch_qps"] = med_spread([r["batch"]["qps"] for r in runs])
        out["batch_rows_per_sec"] = med_spread([r["batch"]["qps"] * bs for r in runs])
        out["batch_p50_ms"] = med_spread([r["batch"]["p50_ms"] for r in runs])
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--smoke", action="store_true", help="fast parity smoke run")
    ap.add_argument("--sqlite-mode", choices=["delete-full", "wal-full", "wal-normal"], default="delete-full")
    ap.add_argument("--runs", type=int, default=5)
    ap.add_argument("--reads", type=int, default=10000)
    ap.add_argument("--writes", type=int, default=0, help="defaults to 200 (delete-full) or 5000 (wal-*)")
    ap.add_argument("--concurrency", type=int, default=4)
    ap.add_argument("--batches", type=int, default=0, help="optional batched-transaction requests")
    ap.add_argument("--batch-size", type=int, default=50, help="transfers per batched transaction")
    ap.add_argument("--data-dir", default="", help="override temp directory for SQLite files (avoid tmpfs on Linux)")
    ap.add_argument("--json-out", default="")
    args = ap.parse_args()

    if args.writes <= 0:
        args.writes = 5000 if args.sqlite_mode.startswith("wal-") else 200

    if args.smoke:
        args.runs = 1
        args.reads = 200
        args.writes = 24
        args.concurrency = 4

    if not os.path.exists(AIONC):
        raise SystemExit(f"missing {AIONC}; run `make aionc` first")

    base_tmp_parent = args.data_dir if args.data_dir else None
    if base_tmp_parent:
        os.makedirs(base_tmp_parent, exist_ok=True)

    with tempfile.TemporaryDirectory(prefix="aion_bench08_", dir=base_tmp_parent) as tmp:
        fs_type = fs_type_for(tmp)
        client_bin = os.path.join(tmp, "bench_client")
        run_timed(["go", "build", "-o", client_bin, CLIENT_SRC], cwd=BENCH_DIR)

        builds = measure_builds(tmp)
        go_ver, aion_sqlite_ver, go_sqlite_ver, aion_openssl_ver = detect_loaded_versions(builds["aion_rel_bin"], builds["go_bin"])
        aion_runs = []
        go_runs = []

        for idx in range(args.runs):
            order = [("aion", builds["aion_rel_bin"]), ("go", builds["go_bin"])]
            if idx % 2 == 1:
                order.reverse()
            for name, bin_path in order:
                res = bench_once(
                    name, bin_path, client_bin, args.reads, args.writes, args.concurrency,
                    tmp, idx, args.sqlite_mode, args.batches, args.batch_size,
                )
                if name == "aion":
                    aion_runs.append(res)
                else:
                    go_runs.append(res)
            if aion_runs[-1]["sqlite_pragmas"] != go_runs[-1]["sqlite_pragmas"]:
                raise SystemExit(
                    f"SQLITE_PRAGMAS mismatch on run {idx}!\n"
                    f"  Aion: {aion_runs[-1]['sqlite_pragmas']}\n"
                    f"  Go:   {go_runs[-1]['sqlite_pragmas']}"
                )

        a_sum = summarize_runs(aion_runs)
        g_sum = summarize_runs(go_runs)

        summary = {
            "platform": f"{platform.system()} {platform.machine()}",
            "sqlite_mode": args.sqlite_mode,
            "sqlite_pragmas": a_sum["sqlite_pragmas"],
            "go_version": go_ver,
            "aion_sqlite_version": aion_sqlite_ver,
            "go_sqlite_version": go_sqlite_ver,
            "aion_openssl_version": aion_openssl_ver,
            "fs_type": fs_type,
            "runs": args.runs,
            "reads": args.reads,
            "writes": args.writes,
            "concurrency": args.concurrency,
            "batches": args.batches,
            "batch_size": args.batch_size if args.batches > 0 else 0,
            "builds": {k: v for k, v in builds.items() if not k.endswith("_bin")},
            "aion": a_sum,
            "go": g_sum,
        }

        if args.json_out:
            with open(args.json_out, "w") as f:
                json.dump(summary, f, indent=2)

        print(f"=== Live HTTPS (TLS 1.3) + On-Disk SQLite3 Benchmark ({summary['platform']}, mode={args.sqlite_mode}) ===")
        print(f"Env: {go_ver} | fs={fs_type}")
        print(f"PRAGMAs (verified identical): {a_sum['sqlite_pragmas']}")
        print(f"Aion libs: sqlite={aion_sqlite_ver} | openssl={aion_openssl_ver}")
        print(f"Go libs:   sqlite={go_sqlite_ver} | tls=Go stdlib crypto/tls")
        print(f"Config: median of {args.runs} alternating runs, reads={args.reads}, writes={args.writes}, concurrency={args.concurrency}")
        print()
        print("| Metric | Aion (`std/https` + `std/sqlite`) | Go (`net/http` + cgo `libsqlite3`) |")
        print("| :--- | ---: | ---: |")
        print(f"| Read-heavy QPS (median, min–max) | {a_sum['read_qps']['median']:.1f} ({a_sum['read_qps']['min']:.0f}–{a_sum['read_qps']['max']:.0f}) req/s | {g_sum['read_qps']['median']:.1f} ({g_sum['read_qps']['min']:.0f}–{g_sum['read_qps']['max']:.0f}) req/s |")
        print(f"| Read p50 / p95 / p99 (median) | {a_sum['read_p50_ms']['median']:.2f} / {a_sum['read_p95_ms']['median']:.2f} / {a_sum['read_p99_ms']['median']:.2f} ms | {g_sum['read_p50_ms']['median']:.2f} / {g_sum['read_p95_ms']['median']:.2f} / {g_sum['read_p99_ms']['median']:.2f} ms |")
        print(f"| Write-heavy QPS (median, min–max) | {a_sum['write_qps']['median']:.1f} ({a_sum['write_qps']['min']:.1f}–{a_sum['write_qps']['max']:.1f}) req/s | {g_sum['write_qps']['median']:.1f} ({g_sum['write_qps']['min']:.1f}–{g_sum['write_qps']['max']:.1f}) req/s |")
        print(f"| Write p50 / p95 / p99 (median) | {a_sum['write_p50_ms']['median']:.2f} / {a_sum['write_p95_ms']['median']:.2f} / {a_sum['write_p99_ms']['median']:.2f} ms | {g_sum['write_p50_ms']['median']:.2f} / {g_sum['write_p95_ms']['median']:.2f} / {g_sum['write_p99_ms']['median']:.2f} ms |")
        if "checkpoint_ms" in a_sum:
            print(f"| Final `TRUNCATE` checkpoint (median) | {a_sum['checkpoint_ms']['median']:.2f} ms | {g_sum['checkpoint_ms']['median']:.2f} ms |")
        if "batch_rows_per_sec" in a_sum:
            print(f"| Batched writes ({args.batches}×{args.batch_size}, median) | {a_sum['batch_rows_per_sec']['median']:.1f} ({a_sum['batch_rows_per_sec']['min']:.0f}–{a_sum['batch_rows_per_sec']['max']:.0f}) transfers/s (p50 {a_sum['batch_p50_ms']['median']:.2f} ms) | {g_sum['batch_rows_per_sec']['median']:.1f} ({g_sum['batch_rows_per_sec']['min']:.0f}–{g_sum['batch_rows_per_sec']['max']:.0f}) transfers/s (p50 {g_sum['batch_p50_ms']['median']:.2f} ms) |")
        print(f"| Peak RSS (`wait4 ru_maxrss`, median) | {a_sum['peak_rss_mib']['median']:.2f} ({a_sum['peak_rss_mib']['min']:.2f}–{a_sum['peak_rss_mib']['max']:.2f}) MiB | {g_sum['peak_rss_mib']['median']:.2f} ({g_sum['peak_rss_mib']['min']:.2f}–{g_sum['peak_rss_mib']['max']:.2f}) MiB |")
        print(f"| Binary size (excl. shared libs) | {builds['aion_binary_kb']:.1f} KB | {builds['go_binary_kb']:.1f} KB |")
        print(f"| Build: cold / warm / 1-line edit | {builds['aion_dev_cold_ms']:.0f} / {builds['aion_dev_warm_ms']:.0f} / {builds['aion_dev_edit_ms']:.0f} ms (`--dev`) | {builds['go_cold_ms']:.0f} / {builds['go_warm_ms']:.0f} / {builds['go_edit_ms']:.0f} ms (`go build`) |")
        print(f"| Release build (cold cache) | {builds['aion_rel_cold_ms']:.0f} ms | {builds['go_cold_ms']:.0f} ms |")
        print(f"| Audit (`total_supply`, `integrity`) | {a_sum['audit']['total_supply']}, {a_sum['audit']['integrity']} | {g_sum['audit']['total_supply']}, {g_sum['audit']['integrity']} |")

        if a_sum["total_errors"] != 0 or g_sum["total_errors"] != 0:
            raise SystemExit(f"benchmark encountered errors: aion={a_sum['total_errors']} go={g_sum['total_errors']}")


if __name__ == "__main__":
    main()
