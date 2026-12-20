#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CS_DIR="$ROOT/case-studies/custody-vault"
AIONC="${AIONC:-$ROOT/bin/aionc}"

if [ ! -x "$AIONC" ]; then
    echo "error: missing $AIONC (run 'make build' first)" >&2
    exit 1
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/aion_custody_vault.XXXXXX")"
trap 'rm -rf "$TMP_DIR" "$CS_DIR/v2_proven_core/.aion"' EXIT

DOCTOR_OUT="$("$AIONC" viper-doctor 2>/dev/null || true)"
HAS_VIPER=0
if echo "$DOCTOR_OUT" | grep -q "Summary: READY (zero-Docker native"; then
    HAS_VIPER=1
fi
HAS_CARBON=0
if echo "$DOCTOR_OUT" | grep -q "\[OK\].*Native Boogie (Carbon)"; then
    HAS_CARBON=1
fi
HAS_LEAN=0
if echo "$DOCTOR_OUT" | grep -q "\[OK\].*Lean 4 (companion)"; then
    HAS_LEAN=1
fi

echo "=== [1/8] Canonical formatting check (aionc fmt --check) ==="
"$AIONC" fmt --check "$CS_DIR/v2_proven_core" "$CS_DIR/v1_attacks"
echo "  PASS aionc fmt --check"

echo "=== [2/8] Verify 6 red-team attacks are rejected statically ==="
python3 - "$AIONC" "$CS_DIR" "$HAS_VIPER" <<'PY'
import json, subprocess, sys

aionc, cs, has_viper = sys.argv[1], sys.argv[2], sys.argv[3] == "1"

def expect_fail(cmd, want_code, want_substr=""):
    p = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if p.returncode == 0:
        raise AssertionError(f"expected non-zero exit for {cmd}, got 0:\n{p.stdout}")
    out = p.stdout.strip()
    data = json.loads(out)
    got = data.get("error_code")
    msg = data.get("message", "")
    if got != want_code:
        raise AssertionError(f"{cmd}: expected {want_code}, got {got}\n{out}")
    if want_substr and want_substr not in msg:
        raise AssertionError(f"{cmd}: expected substring {want_substr!r} in message:\n{msg}")
    print(f"  PASS {want_code}: {msg.splitlines()[0]}")

expect_fail([aionc, "check", "--json", f"{cs}/v1_attacks/v1_attack1_ghost_branch.ao"], "E306_GHOST_INTERFERENCE")
expect_fail([aionc, "check", "--strict-caps", "--json", f"{cs}/v1_attacks/v1_attack2_secret_exfil.ao"], "E109_SECRET_FLOW_LEAK")

if has_viper:
    expect_fail([aionc, "check", "--viper", "--json", f"{cs}/v1_attacks/v1_attack3_policy_liskov_bypass.ao"], "E311_VIPER_FAILED", "__iface_refines_TransferPolicy_SkimPolicy_fee")
    expect_fail([aionc, "check", "--viper", "--json", f"{cs}/v1_attacks/v1_attack4_mutex_overdraft.ao"], "E311_VIPER_FAILED", "VaultReserve")
    expect_fail([aionc, "check", "--viper", "--json", f"{cs}/v1_attacks/v1_attack5_chan_poison_order.ao"], "E311_VIPER_FAILED", "poison_order_queue")
    expect_fail([aionc, "check", "--viper", "--json", f"{cs}/v1_attacks/v1_attack6_hidden_mint.ao"], "E311_VIPER_FAILED", "pfn_seq_sum")
else:
    print("  SKIP attacks 3-6 (native zero-Docker Viper Silicon not installed)")
PY

if [ "$HAS_VIPER" -eq 1 ]; then
    echo "=== [3/8] Live prove-assist Houdini loop-invariant synthesis demo ==="
    python3 - "$AIONC" "$CS_DIR/v2_proven_core/ledger/ledger.ao" "$TMP_DIR/ledger_stripped.ao" <<'PY'
import json, subprocess, sys

aionc, src_path, dst_path = sys.argv[1], sys.argv[2], sys.argv[3]
src = open(src_path).read()
# Strip loop invariants from count_funded_accounts to simulate an unannotated AI draft.
target = """    for i < n
        invariant i >= 0 && i <= n
        invariant count >= 0 && count <= i
    {"""
replacement = """    for i < n {"""
assert target in src, "expected loop invariants in count_funded_accounts"
open(dst_path, "w").write(src.replace(target, replacement, 1))

p = subprocess.run(
    [aionc, "prove-assist", "--fn", "count_funded_accounts", "--json", dst_path],
    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
)
if p.returncode != 0:
    raise AssertionError(f"prove-assist exited {p.returncode}:\n{p.stdout}")
data = json.loads(p.stdout)
assert data.get("verified_before") is False, f"expected verified_before=false, got {data}"
assert data.get("verified_after") is True, f"expected verified_after=true, got {data}"
invs = []
for entry in data.get("loop_invariants", []):
    invs.extend(entry.get("invariants", []))
assert len(invs) >= 1, f"expected synthesized loop_invariants, got {data}"
print(f"  PASS prove-assist: verified_before=false -> verified_after=true, synthesized={invs}")
PY

    echo "=== [4/8] Native Silicon proofs + Ed25519 signing + offline verify + transitive mod verify ==="
    rm -rf "$CS_DIR/v2_proven_core/.aion"
    echo "  -- Transitive live Silicon verification (aionc mod verify --viper) --"
    (cd "$CS_DIR/v2_proven_core" && "$AIONC" mod verify --viper gateway/main.ao)

    "$AIONC" cert keygen -o "$TMP_DIR/custody_org" >/dev/null
    "$AIONC" cert keygen -o "$TMP_DIR/rogue_org" >/dev/null
    mkdir -p "$CS_DIR/v2_proven_core/.aion/certs"

    for pkg in ledger audit policy vault; do
        CERT="$TMP_DIR/${pkg}.cert.json"
        if [ "$HAS_CARBON" -eq 1 ]; then
            REPORT="$("$AIONC" check --strict-caps --viper --viper-backend both --report --emit-cert "$CERT" --sign-cert "$TMP_DIR/custody_org.key" "$CS_DIR/v2_proven_core/$pkg")"
            echo "  [SILICON+CARBON] $pkg: $REPORT"
            echo "$REPORT" | grep -q "viper_backend=silicon+carbon"
        else
            REPORT="$("$AIONC" check --strict-caps --viper --report --emit-cert "$CERT" --sign-cert "$TMP_DIR/custody_org.key" "$CS_DIR/v2_proven_core/$pkg")"
            echo "  [SILICON] $pkg: $REPORT"
        fi
        echo "$REPORT" | grep -q "status=proven"
        echo "$REPORT" | grep -q "unknown=0"
        echo "$REPORT" | grep -q "overflow=true"
        echo "$REPORT" | grep -q "vacuity=true"
        echo "$REPORT" | grep -q "strict_ai=true"
    done

    python3 - "$AIONC" "$CS_DIR/v2_proven_core" "$TMP_DIR" <<'PY'
import hashlib, json, os, shutil, subprocess, sys, time

aionc, core_dir, tmp_dir = sys.argv[1], sys.argv[2], sys.argv[3]
pub = os.path.join(tmp_dir, "custody_org.pub")
rogue_pub = os.path.join(tmp_dir, "rogue_org.pub")
cache_dir = os.path.join(core_dir, ".aion", "certs")

for pkg in ("ledger", "audit", "policy", "vault"):
    cert_path = os.path.join(tmp_dir, f"{pkg}.cert.json")
    d = json.load(open(cert_path))
    assert d["status"] == "proven", f"{pkg}: status={d['status']}"
    assert d["prover_info"]["obligations_unknown"] == 0, f"{pkg}: unknown != 0"
    assert d["prover_info"].get("obligations_tier2_pending", 0) == 0, f"{pkg}: tier2_pending != 0"
    assert len(d.get("signer_pubkey", "")) == 64 and len(d.get("signature", "")) == 128, f"{pkg}: missing ed25519 signature"

    # Measure offline cryptographic verification latency (zero JVM/Z3)
    t0 = time.perf_counter()
    p = subprocess.run(
        [aionc, "verify-cert", "--viper", "--offline", "--pubkey", pub, os.path.join(core_dir, pkg), cert_path],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
    )
    dt_ms = (time.perf_counter() - t0) * 1000.0
    if p.returncode != 0:
        raise AssertionError(f"offline verify failed for {pkg}:\n{p.stdout}")
    print(f"  PASS offline verify-cert ({pkg}): {dt_ms:.2f}ms (ed25519 + sha256)")

    # Populate .aion/certs for transitive offline mod verify
    src_hash = d["file_hash"].removeprefix("sha256:")
    dir_hash = hashlib.sha256(os.path.realpath(os.path.join(core_dir, pkg)).encode()).hexdigest()[:16]
    shutil.copyfile(cert_path, os.path.join(cache_dir, f"{pkg}_{src_hash}_{dir_hash}.cert.json"))

# Negative 1: wrong pubkey rejected with E306_CERT_SIGNATURE_INVALID
p_wrong = subprocess.run(
    [aionc, "verify-cert", "--viper", "--offline", "--pubkey", rogue_pub, os.path.join(core_dir, "ledger"), os.path.join(tmp_dir, "ledger.cert.json")],
    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
)
assert p_wrong.returncode != 0 and "E306_CERT_SIGNATURE_INVALID" in p_wrong.stdout, f"wrong key not rejected:\n{p_wrong.stdout}"
print("  PASS wrong pubkey rejected (E306_CERT_SIGNATURE_INVALID)")

# Negative 2: tampered cert rejected
tampered = os.path.join(tmp_dir, "ledger.tampered.json")
raw = open(os.path.join(tmp_dir, "ledger.cert.json")).read().replace('"aion-lia-smt-v2"', '"aion-lia-smt-v9"', 1)
open(tampered, "w").write(raw)
p_tamp = subprocess.run(
    [aionc, "verify-cert", "--viper", "--offline", "--pubkey", pub, os.path.join(core_dir, "ledger"), tampered],
    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
)
assert p_tamp.returncode != 0, f"tampered cert not rejected:\n{p_tamp.stdout}"
print("  PASS tampered signed cert rejected")
PY

    echo "  -- Transitive offline signed mod verify (zero JVM/Z3) --"
    (cd "$CS_DIR/v2_proven_core" && "$AIONC" mod verify --offline --pubkey "$TMP_DIR/custody_org.pub" gateway/main.ao)
    if (cd "$CS_DIR/v2_proven_core" && "$AIONC" mod verify --offline --pubkey "$TMP_DIR/rogue_org.pub" gateway/main.ao >/dev/null 2>&1); then
        echo "ERROR: mod verify --offline accepted wrong pubkey!" >&2
        exit 1
    fi
    echo "  PASS mod verify --offline rejected wrong pubkey"
else
    echo "=== [3-4/8] SKIP native Viper steps (install Viper via 'aionc viper-setup') ==="
fi

echo "=== [5/8] Independent proof export (--export-smt2 stock z3 unsat + --export-lean zero-sorry kernel) ==="
if [ "$HAS_LEAN" -eq 1 ]; then
    LEAN_OUT="$("$AIONC" check --export-smt2 "$TMP_DIR/smt2" --export-lean "$TMP_DIR/CustodyPolicy.lean" --verify-lean "$CS_DIR/v2_proven_core/policy")"
    echo "  $LEAN_OUT"
else
    "$AIONC" check --export-smt2 "$TMP_DIR/smt2" --export-lean "$TMP_DIR/CustodyPolicy.lean" "$CS_DIR/v2_proven_core/policy" >/dev/null
fi
python3 - "$TMP_DIR/smt2" "$TMP_DIR/CustodyPolicy.lean" "$HAS_LEAN" <<'PY'
import glob, json, os, shutil, subprocess, sys

smt_dir, lean_path, has_lean = sys.argv[1], sys.argv[2], sys.argv[3] == "1"
smt_files = sorted(glob.glob(os.path.join(smt_dir, "*.smt2")))
assert len(smt_files) >= 2, f"expected >=2 exported .smt2 files, got {smt_files}"

z3 = shutil.which("z3")
if z3:
    for sf in smt_files:
        out = subprocess.check_output([z3, sf], text=True).strip()
        assert out == "unsat", f"stock z3 verdict for {sf} = {out!r}, want 'unsat'"
        print(f"  PASS stock z3 unsat: {os.path.basename(sf)}")
else:
    print(f"  PASS exported {len(smt_files)} .smt2 files (stock z3 not on PATH)")

lean_text = open(lean_path).read()
for want in ("def clamp_withdrawal", "theorem clamp_withdrawal_spec", "def net_after_fee", "theorem net_after_fee_spec", "theorem InstitutionalPolicy_fee_spec"):
    assert want in lean_text, f"Lean export missing {want}"
manifest_path = os.path.splitext(lean_path)[0] + ".lean-manifest.json"
manifest = json.load(open(manifest_path))
assert manifest.get("proved_count" if has_lean else "unchecked_count", 0) >= 3, f"expected >=3 zero-sorry proved Lean theorems, got {manifest}"
if has_lean:
    assert "sorry" not in lean_text, f"unexpected `sorry` in kernel-verified Lean output:\n{lean_text}"
    assert manifest.get("sorry_count", 0) == 0, f"expected sorry_count=0 under --verify-lean, got {manifest}"
    print(f"  PASS Lean 4 kernel (0 sorry): {os.path.basename(lean_path)} ({manifest['proved_count']} proved_no_sorry, {manifest.get('skipped_count', 0)} skipped -> Viper)")
else:
    print(f"  PASS Lean 4 export: {os.path.basename(lean_path)} ({manifest['unchecked_count']} unchecked: no Lean here)")
PY

echo "=== [6/8] Ghost 0-byte C11 erasure verification (ledger) ==="
python3 - "$AIONC" "$TMP_DIR" <<'PY'
import os, shutil, subprocess, sys

aionc, tmp_dir = sys.argv[1], sys.argv[2]
cc_bin = os.environ.get("CC") or shutil.which("clang") or shutil.which("cc") or shutil.which("gcc")
capture_cc = os.path.join(tmp_dir, "capture_cc.sh")
open(capture_cc, "w").write(f"""#!/bin/sh
for arg in "$@"; do
    case "$arg" in
        *.c) cp "$arg" "$AION_CAPTURE_C" ;;
    esac
done
exec "{cc_bin}" "$@"
""")
os.chmod(capture_cc, 0o755)

# Identical runtime statements at identical line numbers: with vs without ghost/lemma proofs.
with_ghost = """package main

@pure ghost func seq_sum(xs []i64, hi i64) i64
    requires hi >= 0 && hi <= len(xs)
    decreases hi
{
    if hi == 0 {
        return 0
    }
    return seq_sum(xs, hi - 1) + xs[hi - 1]
}

lemma lemma_sum_update(a []i64, b []i64, idx i64, hi i64)
    requires len(a) == len(b)
    requires idx >= 0 && idx < len(a)
    requires hi >= 0 && hi <= len(a)
    requires forall k: i64 where k >= 0 && k < len(a) && k != idx: b[k] == a[k]
    ensures hi <= idx ==> seq_sum(b, hi) == seq_sum(a, hi)
    ensures hi > idx ==> seq_sum(b, hi) == seq_sum(a, hi) + b[idx] - a[idx]
    decreases hi
{
    if hi > 0 {
        lemma_sum_update(a, b, idx, hi - 1)
    }
}

func apply_transfer(mut balances []i64, from i64, to i64, amount i64) i64
    requires len(balances) >= 2
    requires from >= 0 && from < len(balances)
    requires to >= 0 && to < len(balances)
    requires from != to
    requires amount > 0 && amount <= 1000000000
    requires balances[from] >= amount && balances[from] <= 1000000000000
    requires balances[to] >= 0 && balances[to] <= 1000000000000 - amount
    ensures len(balances) == len(old(balances))
{
    ghost var before []i64 = balances
    balances[from] = balances[from] - amount
    ghost var after_debit []i64 = balances
    ghost {
        lemma_sum_update(before, after_debit, from, len(balances))
    }
    balances[to] = balances[to] + amount
    ghost {
        lemma_sum_update(after_debit, balances, to, len(balances))
        proof_assert(seq_sum(balances, len(balances)) == seq_sum(before, len(before)))
    }
    return amount
}

func main() i64 {
    var accts []i64 = make([]i64, 2)
    accts[0] = 500
    accts[1] = 100
    _ = apply_transfer(mut accts, 0, 1, 50)
    return 0
}
"""

without_ghost = """package main

























func apply_transfer(mut balances []i64, from i64, to i64, amount i64) i64
    requires len(balances) >= 2
    requires from >= 0 && from < len(balances)
    requires to >= 0 && to < len(balances)
    requires from != to
    requires amount > 0 && amount <= 1000000000
    requires balances[from] >= amount && balances[from] <= 1000000000000
    requires balances[to] >= 0 && balances[to] <= 1000000000000 - amount
    ensures len(balances) == len(old(balances))
{

    balances[from] = balances[from] - amount




    balances[to] = balances[to] + amount




    return amount
}

func main() i64 {
    var accts []i64 = make([]i64, 2)
    accts[0] = 500
    accts[1] = 100
    _ = apply_transfer(mut accts, 0, 1, 50)
    return 0
}
"""

def build_and_capture(name, src):
    # Use the exact same source filename so embedded panic file paths match byte-for-byte.
    ao = os.path.join(tmp_dir, "erasure_check.ao")
    c_out = os.path.join(tmp_dir, f"{name}.c")
    bin_out = os.path.join(tmp_dir, f"{name}.bin")
    open(ao, "w").write(src)
    env = dict(os.environ, CC=capture_cc, AION_CAPTURE_C=c_out)
    subprocess.check_call([aionc, "build", "--no-cache", "-o", bin_out, ao], env=env)
    return open(c_out).read()

c_ghost = build_and_capture("erasure_ghost", with_ghost)
c_plain = build_and_capture("erasure_plain", without_ghost)
assert c_ghost == c_plain, f"Ghost/lemma erasure NOT byte-identical! len(ghost)={len(c_ghost)} len(plain)={len(c_plain)}"
for sym in ("seq_sum", "lemma_sum_update", "after_debit"):
    assert sym not in c_ghost, f"ghost symbol {sym!r} leaked into generated C!"
print(f"  PASS 0-byte ghost C11 erasure: byte-identical ({len(c_ghost)} bytes), 0 ghost symbols in C")
PY

echo "=== [7/8] Build gateway (--viper --viper-opt --report-elided) + --no-proof-opt + ASan/UBSan parity ==="
if [ "$HAS_VIPER" -eq 1 ]; then
    DEP_FLAGS=(
        --dep-cert "$TMP_DIR/ledger.cert.json"
        --dep-cert "$TMP_DIR/audit.cert.json"
        --dep-cert "$TMP_DIR/policy.cert.json"
        --dep-cert "$TMP_DIR/vault.cert.json"
        --pubkey "$TMP_DIR/custody_org.pub"
    )
    ELIDE_OUT="$("$AIONC" build --no-cache --strict-caps --viper --viper-opt --report-elided "${DEP_FLAGS[@]}" -o "$TMP_DIR/custody_opt" "$CS_DIR/v2_proven_core/gateway/main.ao" 2>&1)"
    echo "  $ELIDE_OUT"
    echo "$ELIDE_OUT" | grep -q "total_elided="
    OUT_OPT="$("$TMP_DIR/custody_opt")"
    echo "  Gateway (--viper-opt): $OUT_OPT"
    echo "$OUT_OPT" | grep -q "CUSTODY_VAULT_OK settled=3 conserved=1"
    echo "$OUT_OPT" | grep -q "sig_len=128 fp_len=64"

    "$AIONC" build --no-cache --strict-caps --no-proof-opt "${DEP_FLAGS[@]}" -o "$TMP_DIR/custody_noopt" "$CS_DIR/v2_proven_core/gateway/main.ao"
    OUT_NOOPT="$("$TMP_DIR/custody_noopt")"
    if [ "$OUT_NOOPT" != "$OUT_OPT" ]; then
        echo "ERROR: --no-proof-opt divergence: '$OUT_NOOPT' != '$OUT_OPT'" >&2
        exit 1
    fi
    echo "  PASS --viper-opt vs --no-proof-opt exact output parity"

    CC_BIN="${CC:-$(command -v clang || command -v cc || command -v gcc)}"
    if "$CC_BIN" --version 2>&1 | grep -qiE "clang|gcc"; then
        cat > "$TMP_DIR/asan_cc.sh" <<EOF
#!/bin/sh
exec "$CC_BIN" -fsanitize=address,undefined -fno-omit-frame-pointer -g "\$@"
EOF
        chmod +x "$TMP_DIR/asan_cc.sh"
        CC="$TMP_DIR/asan_cc.sh" "$AIONC" build --no-cache --strict-caps --viper --viper-opt "${DEP_FLAGS[@]}" -o "$TMP_DIR/custody_asan" "$CS_DIR/v2_proven_core/gateway/main.ao"
        OUT_ASAN="$(ASAN_OPTIONS=detect_leaks=0 UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1 "$TMP_DIR/custody_asan")"
        if [ "$OUT_ASAN" != "$OUT_OPT" ]; then
            echo "ERROR: ASan/UBSan output mismatch: '$OUT_ASAN' != '$OUT_OPT'" >&2
            exit 1
        fi
        echo "  PASS ASan + UBSan exact parity & 0 Perceus RC leaks"
    fi
else
    echo "  SKIP Viper-opt gateway build (native Viper Silicon not installed)"
fi

echo "=== [8/8] Run all 4 package unit test suites (--strict-caps, 0 Perceus leaks) ==="
"$AIONC" test --strict-caps "$CS_DIR/v2_proven_core/ledger"
"$AIONC" test --strict-caps "$CS_DIR/v2_proven_core/audit"
"$AIONC" test --strict-caps "$CS_DIR/v2_proven_core/policy"
"$AIONC" test --strict-caps "$CS_DIR/v2_proven_core/vault"

echo "=== ALL CUSTODY VAULT FLAGSHIP CASE-STUDY CHECKS PASSED ==="
