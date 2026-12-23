#!/usr/bin/env python3
"""Reproducible cross-language benchmark suite: Aion vs Go vs Rust vs C11.

Measures wall time (median), P50/P99 latency (when reported), Peak RSS (KB),
compile time (ms), binary size (KB), and proof-guided check elision stats,
enforcing identical CHECKSUM output across every language.
"""
import argparse
import json
import os
import platform
import re
import shutil
import statistics
import subprocess
import sys
import tempfile
import time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BENCH_DIR = os.path.join(ROOT, "benchmarks")
WORKLOADS = [
    ("01_clearing_p99", "Financial Clearing (5M txs + batch receipts)"),
    ("02_tree_arena", "Binary Tree Heap Alloc/Drop (1.23M nodes)"),
    ("03_http_parse", "HTTP/1.1 Header & Length Parser (500k reqs)"),
    ("04_compute_checked", "Checked Bounds/Math Hot Loop (163.8M iters)"),
    ("05_json_map", "Deterministic Sorted-Map JSON (12k rounds)"),
    ("06_simd_scan", "Proof-Verified Safe SIMD JSON/Escape Scan (786 MB)"),
    ("07_json_derive_try", "Typed RFC 8259 JSON @derive + Invariant + ? (100k rounds)"),
]


def tool_version(cmd):
    try:
        out = subprocess.check_output(cmd, stderr=subprocess.STDOUT, text=True).strip()
        return out.splitlines()[0] if out else "unknown"
    except Exception:
        return None


def find_cc():
    for cand in ("clang", "cc", "gcc"):
        p = shutil.which(cand)
        if p:
            return p
    return None


def run_measured(bin_path, run_args):
    """Run bin_path and return (wall_ms, peak_rss_kb, stdout)."""
    t0 = time.perf_counter()
    p = subprocess.Popen(
        [bin_path] + run_args,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    _, status, rusage = os.wait4(p.pid, 0)
    wall_ms = (time.perf_counter() - t0) * 1000.0
    stdout = p.stdout.read().decode("utf-8", errors="replace")
    stderr = p.stderr.read().decode("utf-8", errors="replace")
    p.stdout.close()
    p.stderr.close()
    if not os.WIFEXITED(status) or os.WEXITSTATUS(status) != 0:
        raise RuntimeError(f"{bin_path} failed (status={status}):\n{stderr}\n{stdout}")
    # macOS ru_maxrss is in bytes; Linux ru_maxrss is in KiB.
    rss_kb = rusage.ru_maxrss / 1024.0 if sys.platform == "darwin" else float(rusage.ru_maxrss)
    return wall_ms, rss_kb, stdout.strip()


def parse_metrics(out_line):
    m_ck = re.search(r"CHECKSUM=(-?\d+)", out_line)
    if not m_ck:
        raise RuntimeError(f"missing CHECKSUM in output: {out_line!r}")
    res = {"checksum": m_ck.group(1)}
    for k in ("P50_MS", "P99_MS"):
        m = re.search(rf"{k}=(-?\d+)", out_line)
        if m:
            res[k.lower()] = int(m.group(1))
    return res


def _run_cmd(cmd, env=None):
    try:
        return subprocess.check_output(cmd, stderr=subprocess.STDOUT, text=True, env=env)
    except subprocess.CalledProcessError as e:
        raise RuntimeError(f"command failed ({e.returncode}): {' '.join(cmd)}\n{e.output}") from None


def build_target(lang, wdir, out_bin, aionc, go_bin, rustc_bin, cc_bin):
    t0 = time.perf_counter()
    elided_note = ""
    if lang == "aion":
        cmd = [aionc, "build", "--no-cache", "--report-elided", "-o", out_bin, os.path.join(wdir, "main.ao")]
        out = _run_cmd(cmd)
        elided_note = out.strip()
    elif lang == "aion_noopt":
        cmd = [aionc, "build", "--no-cache", "--no-proof-opt", "-o", out_bin, os.path.join(wdir, "main.ao")]
        _run_cmd(cmd)
    elif lang == "go":
        env = os.environ.copy()
        env.setdefault("GOCACHE", "/tmp/aion-bench-gocache")
        cmd = [go_bin, "build", "-o", out_bin, os.path.join(wdir, "main.go")]
        _run_cmd(cmd, env=env)
    elif lang == "rust":
        cmd = [rustc_bin, "-C", "opt-level=3", "-o", out_bin, os.path.join(wdir, "main.rs")]
        _run_cmd(cmd)
    elif lang == "c11":
        cmd = [cc_bin, "-O2", "-std=c11", "-ffp-contract=off", "-o", out_bin, os.path.join(wdir, "main.c")]
        _run_cmd(cmd)
    else:
        raise ValueError(lang)
    compile_ms = (time.perf_counter() - t0) * 1000.0
    size_kb = os.path.getsize(out_bin) / 1024.0
    return compile_ms, size_kb, elided_note


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--smoke", action="store_true", help="fast correctness parity check across all languages")
    ap.add_argument("--runs", type=int, default=5, help="timed runs per target (median reported)")
    ap.add_argument("--json", dest="json_out", default="", help="write JSON results to path")
    ap.add_argument("--only", default="", help="comma-separated workload names to run")
    ap.add_argument("--aionc", default="", help="path to aionc binary (default: <repo>/bin/aionc)")
    args = ap.parse_args()

    aionc = args.aionc or os.path.join(ROOT, "bin", "aionc")
    if not os.path.exists(aionc):
        raise SystemExit(f"missing {aionc}; run `make build` first")
    go_bin = shutil.which("go")
    rustc_bin = shutil.which("rustc")
    cc_bin = find_cc()

    langs = [("aion", "Aion (default)"), ("aion_noopt", "Aion (--no-proof-opt)")]
    if go_bin:
        langs.append(("go", "Go"))
    if rustc_bin:
        langs.append(("rust", "Rust (-O3, safe)"))
    if cc_bin:
        langs.append(("c11", "C11 (-O2)"))

    env_info = {
        "os": f"{platform.system()} {platform.release()} ({platform.machine()})",
        "cpu": platform.processor() or platform.machine(),
        "aionc": tool_version([aionc, "version"]),
        "go": tool_version([go_bin, "version"]) if go_bin else None,
        "rustc": tool_version([rustc_bin, "--version"]) if rustc_bin else None,
        "cc": tool_version([cc_bin, "--version"]) if cc_bin else None,
    }

    only_set = {x.strip() for x in args.only.split(",") if x.strip()}
    run_args = ["--smoke"] if args.smoke else []
    n_runs = 1 if args.smoke else max(1, args.runs)

    results = {"env": env_info, "smoke": args.smoke, "runs": n_runs, "workloads": []}
    print(f"# Environment: {env_info['os']} | {env_info['aionc']}")
    print(f"# Compilers: Go={env_info['go']} | Rust={env_info['rustc']} | C={env_info['cc']}\n")

    with tempfile.TemporaryDirectory(prefix="aion_bench_") as tmp:
        for wname, wdesc in WORKLOADS:
            if only_set and wname not in only_set:
                continue
            wdir = os.path.join(BENCH_DIR, wname)
            wres = {"name": wname, "description": wdesc, "targets": {}}
            expected_ck = None
            print(f"## {wname}: {wdesc}")
            print("| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Extra |")
            print("| :--- | ---: | ---: | ---: | ---: | :--- |")

            for lid, label in langs:
                out_bin = os.path.join(tmp, f"{wname}_{lid}")
                compile_ms, size_kb, elided_note = build_target(lid, wdir, out_bin, aionc, go_bin, rustc_bin, cc_bin)
                # 1 warmup run (also verifies checksum)
                _, _, warm_out = run_measured(out_bin, run_args)
                warm_m = parse_metrics(warm_out)
                if expected_ck is None:
                    expected_ck = warm_m["checksum"]
                elif warm_m["checksum"] != expected_ck:
                    raise RuntimeError(
                        f"CHECKSUM MISMATCH on {wname} ({lid}): got {warm_m['checksum']}, expected {expected_ck}"
                    )

                walls, rsses, p50s, p99s = [], [], [], []
                for _ in range(n_runs):
                    w_ms, rss_kb, out_s = run_measured(out_bin, run_args)
                    m = parse_metrics(out_s)
                    if m["checksum"] != expected_ck:
                        raise RuntimeError(f"non-deterministic checksum on {wname} ({lid})")
                    walls.append(w_ms)
                    rsses.append(rss_kb)
                    if "p50_ms" in m:
                        p50s.append(m["p50_ms"])
                    if "p99_ms" in m:
                        p99s.append(m["p99_ms"])

                med_wall = statistics.median(walls)
                med_rss = statistics.median(rsses)
                extra_parts = []
                entry = {
                    "label": label,
                    "wall_ms": round(med_wall, 2),
                    "peak_rss_kb": round(med_rss, 1),
                    "compile_ms": round(compile_ms, 1),
                    "binary_kb": round(size_kb, 1),
                    "checksum": expected_ck,
                }
                if p50s:
                    entry["p50_ms"] = int(statistics.median(p50s))
                    entry["p99_ms"] = int(statistics.median(p99s))
                    extra_parts.append(f"P50={entry['p50_ms']}ms P99={entry['p99_ms']}ms")
                if elided_note:
                    entry["elided"] = elided_note
                    m_el = re.search(r"elided=(\d+)", elided_note)
                    if m_el:
                        extra_parts.append(f"elided={m_el.group(1)} checks")
                wres["targets"][lid] = entry
                print(
                    f"| {label} | {entry['wall_ms']:.2f} | {entry['peak_rss_kb']:.0f} | "
                    f"{entry['compile_ms']:.1f} | {entry['binary_kb']:.1f} | {'; '.join(extra_parts) or '—'} |"
                )

            wres["checksum"] = expected_ck
            results["workloads"].append(wres)
            print(f"*(Checksum verified identical across all {len(langs)} targets: `{expected_ck}`)*\n")

    if args.json_out:
        with open(args.json_out, "w") as f:
            json.dump(results, f, indent=2)
        print(f"Wrote JSON report to {args.json_out}")


if __name__ == "__main__":
    main()
