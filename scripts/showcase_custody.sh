#!/usr/bin/env bash
# Aion Showcase C: Multi-Package Custody Vault + Cryptographic Proof Supply Chain
#                  + Real GnoSight (`aion/cert/v1`) Honest Registry Export Bridge
#
# Usage:
#   bash scripts/showcase_custody.sh             # Full Tier-2 Viper Silicon (if ready) or Tier-1 fallback
#   bash scripts/showcase_custody.sh --fast      # Zero-JVM Tier-1 mode (ideal for laptops / fast CI)
#   bash scripts/showcase_custody.sh --out-dir DIR  # Keep exported GnoSight `aion/cert/v1` JSON bundles
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
AIONC="${AIONC:-$ROOT/bin/aionc}"
CS_DIR="$ROOT/case-studies/custody-vault"
CLEAR_DIR="$ROOT/case-studies/clearing-engine/v2_proven_core/clearing"

FAST_MODE=0
OUT_DIR=""
while [ $# -gt 0 ]; do
    case "$1" in
        --fast)
            FAST_MODE=1
            shift
            ;;
        --out-dir)
            if [ $# -lt 2 ]; then
                echo "error: --out-dir requires a directory path" >&2
                exit 2
            fi
            OUT_DIR="$2"
            shift 2
            ;;
        -h|--help)
            echo "usage: $0 [--fast] [--out-dir <dir>]"
            exit 0
            ;;
        *)
            echo "unknown option: $1" >&2
            exit 2
            ;;
    esac
done

if [ ! -x "$AIONC" ]; then
    echo "[setup] building ./bin/aionc..."
    make -C "$ROOT" aionc >/dev/null
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/aion_showcase_custody.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

if [ -n "$OUT_DIR" ]; then
    mkdir -p "$OUT_DIR"
    EXPORT_DIR="$OUT_DIR"
else
    EXPORT_DIR="$TMP_DIR/gnosight_certs"
    mkdir -p "$EXPORT_DIR"
fi

HAS_VIPER=0
if [ "$FAST_MODE" -eq 0 ]; then
    if "$AIONC" viper-doctor 2>/dev/null | grep -q "Summary: READY (zero-Docker native"; then
        HAS_VIPER=1
    fi
fi

python3 - "$AIONC" "$CS_DIR" "$CLEAR_DIR" "$TMP_DIR" "$EXPORT_DIR" "$HAS_VIPER" "$FAST_MODE" <<'PY'
import json
import os
import platform
import subprocess
import sys
import time

aionc, cs_dir, clear_dir, tmp_dir, export_dir, has_viper_s, fast_s = sys.argv[1:8]
has_viper = has_viper_s == "1"
fast_mode = fast_s == "1"

def banner(title):
    print(f"\n{'=' * 78}")
    print(f"  {title}")
    print(f"{'=' * 78}")

def run_cmd(cmd, cwd=None):
    t0 = time.perf_counter()
    p = subprocess.run(cmd, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    dt_ms = (time.perf_counter() - t0) * 1000.0
    return p.returncode, p.stdout, dt_ms

ver = subprocess.check_output([aionc, "version"], text=True).strip().splitlines()[0]
mode_label = (
    "FULL Tier-2 Native Viper Silicon (zero-Docker)"
    if has_viper
    else ("Tier-1 Fast Mode (--fast, zero-JVM)" if fast_mode else "Tier-1 Mode (native Viper not installed)")
)

print("Aion Showcase C — Custody Vault Proof Supply Chain + GnoSight (`aion/cert/v1`) Bridge")
print(f"Host: {platform.system()} {platform.machine()} · {ver}")
print(f"Mode: {mode_label}")

# ==============================================================================
# Stage 1: Red-Team Attack Blocking
# ==============================================================================
banner("1/4  Red-Team Attacks Blocked Statically Before a Single Byte Runs")

tier1_attacks = [
    ("Ghost branch interference",    [aionc, "check", "--json", f"{cs_dir}/v1_attacks/v1_attack1_ghost_branch.ao"], "E306_GHOST_INTERFERENCE", ""),
    ("Secret<T> exfiltration leak",  [aionc, "check", "--strict-caps", "--json", f"{cs_dir}/v1_attacks/v1_attack2_secret_exfil.ao"], "E109_SECRET_FLOW_LEAK", ""),
]
tier2_attacks = [
    ("Policy Liskov fee-skimming",   [aionc, "check", "--viper", "--json", f"{cs_dir}/v1_attacks/v1_attack3_policy_liskov_bypass.ao"], "E311_VIPER_FAILED", "__iface_refines_TransferPolicy_SkimPolicy_fee"),
    ("Mutex reserve overdraft",      [aionc, "check", "--viper", "--json", f"{cs_dir}/v1_attacks/v1_attack4_mutex_overdraft.ao"], "E311_VIPER_FAILED", "VaultReserve"),
    ("Chan poison order injection",  [aionc, "check", "--viper", "--json", f"{cs_dir}/v1_attacks/v1_attack5_chan_poison_order.ao"], "E311_VIPER_FAILED", "poison_order_queue"),
    ("Hidden mint (seq_sum break)",  [aionc, "check", "--viper", "--json", f"{cs_dir}/v1_attacks/v1_attack6_hidden_mint.ao"], "E311_VIPER_FAILED", "pfn_seq_sum"),
]

attacks = tier1_attacks + (tier2_attacks if has_viper else [])
for label, cmd, want_code, want_sub in attacks:
    rc, out, dt_ms = run_cmd(cmd)
    if rc == 0:
        raise SystemExit(f"FAIL: attack {label!r} unexpectedly succeeded:\n{out}")
    data = json.loads(out.strip())
    got = data.get("error_code")
    msg = data.get("message", "")
    if got != want_code:
        raise SystemExit(f"FAIL: {label!r} expected {want_code}, got {got}\n{out}")
    if want_sub and want_sub not in msg:
        raise SystemExit(f"FAIL: {label!r} expected {want_sub!r} in:\n{msg}")
    first_line = msg.splitlines()[0] if msg else ""
    print(f"  BLOCKED [{got}] ({dt_ms:6.1f} ms)  {label:<28s} -> {first_line[:68]}")

if not has_viper:
    print("  (INFO)  Tier-2 Viper attacks 3-6 skipped in zero-JVM mode; run `aionc viper-setup` & omit `--fast` to verify all 6.")

# ==============================================================================
# Stage 2: Multi-Package Unit Tests + Native Gateway Execution
# ==============================================================================
banner("2/4  Multi-Package --strict-caps Unit Tests & Native Gateway Build")

core_dir = os.path.join(cs_dir, "v2_proven_core")
for pkg in ("ledger", "audit", "policy", "vault"):
    rc, out, dt_ms = run_cmd([aionc, "test", "--strict-caps", os.path.join(core_dir, pkg)])
    if rc != 0:
        raise SystemExit(f"FAIL: aionc test failed for {pkg}:\n{out}")
    summary_line = [ln.strip() for ln in out.splitlines() if ln.strip()][-1]
    print(f"  PASS    custody/{pkg:<8s} ({dt_ms:6.1f} ms)  {summary_line}")

# ==============================================================================
# Stage 3: Ed25519 Proof Supply Chain & Offline Verification
# ==============================================================================
banner("3/4  Ed25519-Signed Proof Certificates, Offline Verification & Tamper Rejection")

org_prefix = os.path.join(tmp_dir, "custody_org")
rogue_prefix = os.path.join(tmp_dir, "rogue_org")
subprocess.check_call([aionc, "cert", "keygen", "-o", org_prefix], stdout=subprocess.DEVNULL)
subprocess.check_call([aionc, "cert", "keygen", "-o", rogue_prefix], stdout=subprocess.DEVNULL)
org_key, org_pub = org_prefix + ".key", org_prefix + ".pub"
rogue_pub = rogue_prefix + ".pub"

packages = [
    ("ledger",   "gno.land/r/ltzmaxwell/custody/ledger", os.path.join(core_dir, "ledger")),
    ("audit",    "gno.land/r/ltzmaxwell/custody/audit",  os.path.join(core_dir, "audit")),
    ("policy",   "gno.land/r/ltzmaxwell/custody/policy", os.path.join(core_dir, "policy")),
    ("vault",    "gno.land/r/ltzmaxwell/custody/vault",  os.path.join(core_dir, "vault")),
    ("clearing", "gno.land/r/ltzmaxwell/clearing",       clear_dir),
]

cert_paths = {}
for short_name, pkg_path, src_dir in packages:
    cert_path = os.path.join(tmp_dir, f"{short_name}.cert.json")
    cmd = [aionc, "check", "--strict-caps"]
    if has_viper:
        cmd.append("--viper")
    cmd += ["--emit-cert", cert_path, "--sign-cert", org_key, src_dir]
    rc, out, dt_ms = run_cmd(cmd)
    if rc != 0:
        raise SystemExit(f"FAIL: check+sign failed for {short_name}:\n{out}")
    cert_paths[short_name] = cert_path

    # Offline verify-cert (zero JVM/Z3): succeeds whenever cert status == "proven"
    cert_doc = json.load(open(cert_path))
    if cert_doc["status"] == "proven":
        vcmd = [aionc, "verify-cert"]
        if has_viper:
            vcmd.append("--viper")
        vcmd += ["--offline", "--pubkey", org_pub, src_dir, cert_path]
        vrc, vout, v_ms = run_cmd(vcmd)
        if vrc != 0:
            raise SystemExit(f"FAIL: offline verify-cert failed for {short_name}:\n{vout}")
        print(f"  SIGNED  {short_name:<9s} prove={dt_ms:7.1f} ms | offline Ed25519+SHA256 verify={v_ms:5.1f} ms | status=proven")
    else:
        print(f"  SIGNED  {short_name:<9s} check={dt_ms:7.1f} ms | status={cert_doc['status']} (needs Tier-2 Viper for full proof)")

# Fail-closed gateway gate check:
if has_viper:
    dep_flags = []
    for p in ("ledger", "audit", "policy", "vault"):
        dep_flags += ["--dep-cert", cert_paths[p]]
    gw_bin = os.path.join(tmp_dir, "custody_gateway")
    bcmd = [aionc, "build", "--no-cache", "--strict-caps", "--viper", "--viper-opt", "--report-elided"] + dep_flags + ["-o", gw_bin, os.path.join(core_dir, "gateway/main.ao")]
    rc, out, dt_ms = run_cmd(bcmd)
    if rc != 0 or "total_elided=" not in out:
        raise SystemExit(f"FAIL: Viper-opt gateway build failed:\n{out}")
    run_rc, run_out, _ = run_cmd([gw_bin])
    if run_rc != 0 or "CUSTODY_VAULT_OK settled=3 conserved=1" not in run_out or "sig_len=128 fp_len=64" not in run_out:
        raise SystemExit(f"FAIL: gateway execution failed (rc={run_rc}):\n{run_out}")
    elide_line = [ln.strip() for ln in out.splitlines() if "total_elided=" in ln][0]
    print(f"  GATEWAY built & ran ({dt_ms:6.1f} ms): {run_out.strip()} | {elide_line}")
else:
    # Verify supply-chain fail-closed behavior: gateway refuses to link unproved deps!
    gw_bin = os.path.join(tmp_dir, "custody_gateway_fail")
    rc, out, dt_ms = run_cmd([aionc, "build", "--no-cache", "--strict-caps", "-o", gw_bin, os.path.join(core_dir, "gateway/main.ao")])
    if rc == 0 or "E305_CERT_UNPROVEN" not in out:
        raise SystemExit(f"FAIL: expected fail-closed E305_CERT_UNPROVEN without Tier-2 certs, got rc={rc}:\n{out}")
    print(f"  FAIL-CLOSED GATEWAY ({dt_ms:5.1f} ms): refused to build with partial Tier-1 deps [E305_CERT_UNPROVEN]")

# Negative tamper & wrong-key tests against `aionc cert export-gnosight`
rc_wrong, out_wrong, _ = run_cmd([
    aionc, "cert", "export-gnosight", "--pkg-path", "gno.land/r/ltzmaxwell/clearing",
    "--pubkey", rogue_pub, cert_paths["clearing"],
])
if rc_wrong == 0 or "E306_CERT_SIGNATURE_INVALID" not in out_wrong:
    raise SystemExit(f"FAIL: wrong pubkey not rejected by export-gnosight:\n{out_wrong}")
print("  BLOCKED [E306_CERT_SIGNATURE_INVALID]  export-gnosight rejected rogue Ed25519 pubkey")

tampered_path = os.path.join(tmp_dir, "clearing.tampered.cert.json")
raw_tampered = open(cert_paths["clearing"]).read().replace('"proven"', '"unknown"', 1)
open(tampered_path, "w").write(raw_tampered)
rc_tamp, out_tamp, _ = run_cmd([aionc, "cert", "export-gnosight", tampered_path])
if rc_tamp == 0 or "E304_CERT_INVALID" not in out_tamp:
    raise SystemExit(f"FAIL: tampered cert not rejected by export-gnosight:\n{out_tamp}")
print("  BLOCKED [E304_CERT_INVALID]            export-gnosight rejected tampered certificate hash")

# ==============================================================================
# Stage 4: Real GnoSight (`aion/cert/v1`) Export Bridge & Radical Honesty Table
# ==============================================================================
banner("4/4  GnoSight (`aion/cert/v1`) Honest Proof Registry Export")

rows = []
for short_name, pkg_path, _ in packages:
    gs_out = os.path.join(export_dir, f"{short_name}.gnosight.json")
    rc, out, dt_ms = run_cmd([
        aionc, "cert", "export-gnosight",
        "--pkg-path", pkg_path,
        "--scope", "package",
        "--pubkey", org_pub,
        "-o", gs_out,
        cert_paths[short_name],
    ])
    if rc != 0:
        raise SystemExit(f"FAIL: export-gnosight failed for {short_name}:\n{out}")
    gs = json.load(open(gs_out))
    assert gs["schema"] == "aion/cert/v1"
    assert gs["package"]["path"] == pkg_path
    assert gs["package"]["scope"] == "package"
    assert gs["attestation"]["verified"] is True
    assert isinstance(gs["result"]["requires"], list)
    r = gs["result"]
    if has_viper:
        # PROVED only when the cert itself claims no gap; otherwise PARTIAL that names each gap.
        cd = json.load(open(cert_paths[short_name]))
        ts = cd.get("trust_summary") or {}
        gaps = [k for k in ("runtime_checked_fns", "unsafe_fns", "trusted_nopanic", "unproven_calls",
                            "hidden_promises", "not_shown_to_end", "unconfirmed") if ts.get(k)]
        if cd["fully_proven"] and not gaps:
            assert r["verdict"] == "PROVED", f"expected PROVED under Viper for {short_name}, got {r}"
            assert len(r["notCovered"]) == 0
        else:
            assert r["verdict"] == "PARTIAL", f"expected PARTIAL for {short_name} (gaps {gaps}), got {r}"
            assert r["notCovered"] or r["assumed"], f"PARTIAL without a listed gap for {short_name}: {r}"
        assert r["vacuity"]["contracts"] == "PASS" and r["vacuity"]["bodies"] == "PASS"
    else:
        assert r["verdict"] == "PARTIAL", f"expected honest PARTIAL under Tier-1 for {short_name}, got {r}"
        assert len(r["notCovered"]) > 0
    rows.append((pkg_path, "package", r["verdict"], len(r["proved"]), len(r["notCovered"]), f"{r['vacuity']['contracts']}/{r['vacuity']['bodies']}", "VERIFIED"))

# Radical Honesty excerpt check: even a fully proven Viper package MUST downgrade to PARTIAL if scope=excerpt.
ex_out = os.path.join(export_dir, "clearing_excerpt.gnosight.json")
rc_ex, out_ex, _ = run_cmd([
    aionc, "cert", "export-gnosight",
    "--pkg-path", "gno.land/r/ltzmaxwell/clearing",
    "--scope", "excerpt",
    "--pubkey", org_pub,
    "-o", ex_out,
    cert_paths["clearing"],
])
if rc_ex != 0:
    raise SystemExit(f"FAIL: excerpt export failed:\n{out_ex}")
gs_ex = json.load(open(ex_out))
assert gs_ex["result"]["verdict"] == "PARTIAL", f"expected scope=excerpt -> PARTIAL, got {gs_ex['result']['verdict']}"
rows.append(("gno.land/r/ltzmaxwell/clearing", "excerpt", gs_ex["result"]["verdict"], len(gs_ex["result"]["proved"]), len(gs_ex["result"]["notCovered"]), f"{gs_ex['result']['vacuity']['contracts']}/{gs_ex['result']['vacuity']['bodies']}", "VERIFIED"))

print(f"\n  {'Package':<38s} {'Scope':<8s} {'Verdict':<8s} {'Proved':>6s} {'NotCov':>6s} {'Vacuity':<16s} {'Ed25519'}")
print(f"  {'-'*38} {'-'*8} {'-'*8} {'-'*6} {'-'*6} {'-'*16} {'-'*8}")
for pkg_path, scope, verdict, n_p, n_nc, vac, sig in rows:
    print(f"  {pkg_path:<38s} {scope:<8s} {verdict:<8s} {n_p:>6d} {n_nc:>6d} {vac:<16s} {sig}")

total_proved = sum(r[3] for r in rows[:-1])
total_notcov = sum(r[4] for r in rows[:-1])
print(f"\n  Summary (5 full-scope packages): {total_proved} proved obligations, {total_notcov} notCovered, 0 refused, Ed25519 verified")
print("  Radical Honesty: scope=excerpt auto-downgraded to PARTIAL; Tier-1 gaps surfaced transparently.")
print("  Ecosystem bridge: exported `aion/cert/v1` JSON mirrors `ltzmaxwell/gnosight` (`store.GnoproveCert`)")
print("                    -> https://github.com/ltzmaxwell/gnosight")
print("\n[OK] Showcase C passed all checks.")
PY
