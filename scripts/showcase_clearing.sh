#!/usr/bin/env bash
# Aion 3-Minute Reproducible Showcase (Flagship A: AI-Authored Financial Clearing Engine)
# Zero Docker, zero JVM required. Runs end-to-end in < 30s:
#   1. Verifies the ~45-LOC human trust boundary (--strict-caps)
#   2. Catches 4 realistic AI draft bugs statically / in the zero-Docker sandbox
#   3. Verifies the proven core certificate (65/65, 0 unknown, 0 unsafe) + tamper rejection + 0 RC leaks
#   4. Runs a live, bit-identical 2,000,000-order head-to-head benchmark (Aion vs Go vs Rust)
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CS_DIR="$ROOT/case-studies/clearing-engine"
AIONC="${AIONC:-$ROOT/bin/aionc}"

SMOKE=0
RUNS=3
for arg in "$@"; do
    case "$arg" in
        --smoke) SMOKE=1; RUNS=1 ;;
        --runs=*) RUNS="${arg#--runs=}" ;;
        -h|--help)
            echo "usage: bash scripts/showcase_clearing.sh [--smoke] [--runs=N]"
            exit 0
            ;;
        *)
            echo "unknown flag: $arg" >&2
            exit 2
            ;;
    esac
done

if [ ! -x "$AIONC" ]; then
    echo "[setup] building ./bin/aionc..."
    make -C "$ROOT" build >/dev/null
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/aion_showcase.XXXXXX")"
trap 'rm -rf "$TMP_DIR" "$CS_DIR/v2_proven_core/.aion"' EXIT

python3 - "$ROOT" "$CS_DIR" "$AIONC" "$TMP_DIR" "$SMOKE" "$RUNS" <<'PY'
import json
import os
import platform
import re
import shutil
import statistics
import subprocess
import sys
import time

root, cs_dir, aionc, tmp_dir, smoke_s, runs_s = sys.argv[1:7]
smoke = smoke_s == "1"
runs = max(1, int(runs_s))
orders = 20_000 if smoke else 2_000_000
mode_label = "smoke (20,000 orders)" if smoke else f"full (2,000,000 orders, median of {runs} runs)"

def banner(title):
    print(f"\n{'=' * 74}")
    print(f"  {title}")
    print(f"{'=' * 74}")

def run_cmd(cmd, env=None, cwd=None):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, env=env, cwd=cwd)

ver = run_cmd([aionc, "version"]).stdout.strip().splitlines()[0]
print(f"Aion 3-Minute Showcase — AI-Authored Financial Clearing Engine")
print(f"Host: {platform.system()} {platform.machine()} · {ver}")
print(f"Mode: {mode_label} · Docker: NOT required · JVM: NOT required")

# ---------------------------------------------------------------------------
# Stage 1: Human Trust Boundary
# ---------------------------------------------------------------------------
banner("1/4  Human Trust Boundary (~45 Non-Comment LOC, Zero Ambient Authority)")
p = run_cmd([aionc, "check", "--strict-caps", "--report", f"{cs_dir}/v0_spec_boundary.ao"])
if p.returncode != 0:
    print(p.stdout)
    sys.exit(1)
print(f"  File:   case-studies/clearing-engine/v0_spec_boundary.ao")
print(f"  Result: {p.stdout.strip()}")

# ---------------------------------------------------------------------------
# Stage 2: 4 Realistic AI Draft Bugs Caught Before Code Review
# ---------------------------------------------------------------------------
banner("2/4  4 AI Draft Bugs Rejected Statically / in Zero-Docker Sandbox")
cases = [
    ("Bug 1: Off-by-fee overdraft",
     [aionc, "check", "--json", f"{cs_dir}/v1_bug1_missing_balance_guard.ao"],
     "E302_POSTCONDITION_UNPROVEN", False, True, "Go: compiles · Rust: compiles"),
    ("Bug 2: Missing ceiling guard",
     [aionc, "check", "--json", f"{cs_dir}/v1_bug2_fee_overflow_cap.ao"],
     "E301_CONTRACT_VIOLATION", False, False, "Go: compiles · Rust: compiles"),
    ("Bug 3: Self-transfer alias (&a,&a)",
     [aionc, "check", "--json", f"{cs_dir}/v1_bug3_self_transfer_alias.ao"],
     "E102_MUT_ALIAS", False, False, "Go: compiles · Rust: caught"),
    ("Bug 4a: Prompt-injected net/io",
     [aionc, "check", "--strict-caps", "--json", f"{cs_dir}/v1_bug4_prompt_injected_exfil.ao"],
     "E107_CAPABILITY_MISSING", False, False, "Go: compiles · Rust: compiles"),
    ("Bug 4b: Sandbox net exfiltration",
     [aionc, "sandbox", "--allow-caps=io", "--json", f"{cs_dir}/v1_bug4b_sandbox_net_exfil.ao"],
     "E108_SANDBOX_CAP_DENIED", True, False, "Zero-Docker OS sandbox"),
]

for label, cmd, want_code, is_sandbox, want_cex, vs_note in cases:
    r = run_cmd(cmd)
    if r.returncode == 0:
        raise SystemExit(f"FAIL: {label} unexpectedly succeeded:\n{r.stdout}")
    data = json.loads(r.stdout.strip())
    diag = data["diagnostic"] if is_sandbox else data
    got = diag.get("error_code")
    if got != want_code:
        raise SystemExit(f"FAIL: {label} expected {want_code}, got {got}\n{r.stdout}")
    print(f"  [CAUGHT] {label:<35} -> {got}  ({vs_note})")
    if want_cex:
        cex = diag.get("counterexample") or {}
        if "amount" in cex and "src.balance" in cex:
            print(f"           Z3 counterexample: amount={cex['amount']}, fee={cex.get('fee')}, src.balance={cex['src.balance']}")
        else:
            print(f"           (install `z3` in PATH to see concrete numeric SMT counterexample)")

# ---------------------------------------------------------------------------
# Stage 3: Proven Core, Cert Integrity, Zero Perceus Leaks, Proof-Opt Elisions
# ---------------------------------------------------------------------------
banner("3/4  Proven Core Cert, Tamper Rejection, Zero Leaks & Proof-Opt Elisions")
cert_path = os.path.join(tmp_dir, "clearing.cert.json")
r = run_cmd([aionc, "check", "--strict-caps", "--report", "--emit-cert", cert_path, f"{cs_dir}/v2_proven_core/clearing"])
if r.returncode != 0:
    print(r.stdout)
    sys.exit(1)
cert = json.load(open(cert_path))
pi = cert["prover_info"]
total_ob = len(cert.get("obligations", []))
assert cert["status"] == "proven" and pi["obligations_unknown"] == 0 and len(cert["trust_summary"]["unsafe_fns"]) == 0
print(f"  Cert:       status={cert['status']} · proven={pi['obligations_builtin'] + pi['obligations_z3']}/{total_ob} (builtin={pi['obligations_builtin']}, z3={pi['obligations_z3']}, unknown=0, unsafe=0)")

# Tamper check
tampered = cert_path + ".tampered.json"
cert["obligations"][0]["status"] = "failed"
with open(tampered, "w") as f:
    json.dump(cert, f)
rt = run_cmd([aionc, "verify-cert", f"{cs_dir}/v2_proven_core/clearing", tampered])
assert rt.returncode != 0 and "E304_CERT_INVALID" in rt.stdout, rt.stdout
print(f"  Tamper:     forged cert rejected fail-closed (E304_CERT_INVALID)")

# Zero-leak unit test suite
ru = run_cmd([aionc, "test", "--strict-caps", "case-studies/clearing-engine/v2_proven_core/clearing"], cwd=root)
if ru.returncode != 0:
    print(ru.stdout)
    sys.exit(1)
test_line = [ln.strip() for ln in ru.stdout.splitlines() if "PASS" in ln or "leaks" in ln][-1]
print(f"  Unit tests: {test_line}")

# Build Aion (--proof-opt and --no-proof-opt)
aion_opt_bin = os.path.join(tmp_dir, "aion_clearing_opt")
aion_noopt_bin = os.path.join(tmp_dir, "aion_clearing_noopt")
re_opt = run_cmd([aionc, "build", "--no-cache", "--strict-caps", "--report-elided", "-o", aion_opt_bin, f"{cs_dir}/v2_proven_core/main.ao"])
if re_opt.returncode != 0:
    print(re_opt.stdout)
    sys.exit(1)
elide_line = [ln.strip() for ln in re_opt.stdout.splitlines() if "proof_opt:" in ln][-1]
print(f"  Proof-Opt:  {elide_line} (0 unsafe)")

re_noopt = run_cmd([aionc, "build", "--no-cache", "--strict-caps", "--no-proof-opt", "-o", aion_noopt_bin, f"{cs_dir}/v2_proven_core/main.ao"])
if re_noopt.returncode != 0:
    print(re_noopt.stdout)
    sys.exit(1)

# ---------------------------------------------------------------------------
# Stage 4: Live Head-to-Head Benchmark (Aion vs Go vs Rust)
# ---------------------------------------------------------------------------
banner(f"4/4  Live Head-to-Head Parity & Performance ({orders:,} Orders)")

def measure_binary(bin_path):
    args = [bin_path] + (["--smoke"] if smoke else [])
    times_ms = []
    rss_kbs = []
    last_out = ""
    sys_name = platform.system()
    time_bin = "/usr/bin/time" if os.path.exists("/usr/bin/time") else None
    for _ in range(runs):
        t0 = time.perf_counter()
        if time_bin and sys_name == "Darwin":
            p = subprocess.run([time_bin, "-l"] + args, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            m = re.search(r"(\d+)\s+maximum resident set size", p.stderr)
            rss_kb = int(m.group(1)) // 1024 if m else 0
        elif time_bin and sys_name == "Linux":
            p = subprocess.run([time_bin, "-v"] + args, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            m = re.search(r"Maximum resident set size \(kbytes\):\s*(\d+)", p.stderr)
            rss_kb = int(m.group(1)) if m else 0
        else:
            p = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            rss_kb = 0
        dt_ms = (time.perf_counter() - t0) * 1000.0
        if p.returncode != 0:
            raise SystemExit(f"binary {bin_path} failed:\n{p.stdout}\n{p.stderr}")
        last_out = p.stdout.strip()
        times_ms.append(dt_ms)
        if rss_kb > 0:
            rss_kbs.append(rss_kb)
    core = re.sub(r"\s+P50_MS=.*$", "", last_out)
    med_ms = statistics.median(times_ms)
    med_rss = int(statistics.median(rss_kbs)) if rss_kbs else 0
    return med_ms, med_rss, core

results = []
opt_ms, opt_rss, ref_core = measure_binary(aion_opt_bin)
assert "CONSERVED=1" in ref_core, ref_core
results.append(("Aion (--proof-opt)", opt_ms, opt_rss, ref_core))

noopt_ms, noopt_rss, noopt_core = measure_binary(aion_noopt_bin)
assert noopt_core == ref_core, f"proof-opt parity mismatch:\n  opt:   {ref_core}\n  noopt: {noopt_core}"
results.append(("Aion (--no-proof-opt)", noopt_ms, noopt_rss, noopt_core))

go_bin_tool = shutil.which("go")
if go_bin_tool:
    go_out_bin = os.path.join(tmp_dir, "go_clearing")
    env = dict(os.environ)
    env.setdefault("GOCACHE", "/tmp/aion-gocache")
    bg = run_cmd([go_bin_tool, "build", "-o", go_out_bin, f"{cs_dir}/go/main.go"], env=env)
    if bg.returncode == 0:
        g_ms, g_rss, g_core = measure_binary(go_out_bin)
        assert g_core == ref_core, f"Go parity mismatch:\n  aion: {ref_core}\n  go:   {g_core}"
        results.append(("Go (go build)", g_ms, g_rss, g_core))

rustc_tool = shutil.which("rustc")
if rustc_tool:
    rust_out_bin = os.path.join(tmp_dir, "rust_clearing")
    br = run_cmd([rustc_tool, "-C", "opt-level=3", "-o", rust_out_bin, f"{cs_dir}/rust/main.rs"])
    if br.returncode == 0:
        r_ms, r_rss, r_core = measure_binary(rust_out_bin)
        assert r_core == ref_core, f"Rust parity mismatch:\n  aion: {ref_core}\n  rust: {r_core}"
        results.append(("Rust (rustc -O3)", r_ms, r_rss, r_core))

print(f"  {'Implementation':<24} {'Wall (ms)':>10} {'Throughput':>14} {'Peak RSS':>11} {'Parity':>10}")
print(f"  {'-' * 24} {'-' * 10} {'-' * 14} {'-' * 11} {'-' * 10}")
for name, ms, rss_kb, _ in results:
    mops = (orders / (ms / 1000.0)) / 1e6 if ms > 0 else 0.0
    rss_s = f"{rss_kb:,} KB" if rss_kb > 0 else "n/a"
    print(f"  {name:<24} {ms:>10.2f} {mops:>10.2f} M/s {rss_s:>11} {'EXACT':>10}")

m_chk = re.search(r"CHECKSUM=(-?\d+)", ref_core)
chk = m_chk.group(1) if m_chk else "?"
print(f"\n  Bit-identical across all {len(results)} builds · CHECKSUM={chk} · CONSERVED=1")
print(f"  Next: docs/SHOWCASE.md · docs/SANDBOX.md · docs/CASE_STUDY_CUSTODY_VAULT.md\n")
PY
