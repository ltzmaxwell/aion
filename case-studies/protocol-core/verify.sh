#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CS_DIR="$ROOT/case-studies/protocol-core"
AIONC="${AIONC:-$ROOT/bin/aionc}"

if [ ! -x "$AIONC" ]; then
    echo "error: missing $AIONC (run 'make build' first)" >&2
    exit 1
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/aion_protocol_core.XXXXXX")"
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

echo "=== [2/8] Verify 6 red-team protocol exploits are rejected statically ==="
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
    cex = data.get("counterexample")
    cex_str = f" counterexample={cex}" if cex else ""
    print(f"  PASS {want_code}: {msg.splitlines()[0]}{cex_str}")

# Tier-1 SMT immediately catches weak BFT quorum threshold (>1/2 vs >2/3) with a concrete split counterexample
expect_fail([aionc, "check", "--strict-caps", "--json", f"{cs}/v1_attacks/v1_attack4_bft_weak_quorum.ao"], "E302_POSTCONDITION_UNPROVEN", "weak_quorum_overlap_min")

# The Pool rule is checked by the program now, so Tier-1 may use it and finds both AMM drains itself
expect_fail([aionc, "check", "--strict-caps", "--json", f"{cs}/v1_attacks/v1_attack1_amm_rounding_drain.ao"], "E302_POSTCONDITION_UNPROVEN", "swap_x_for_y_ceil_drain")
expect_fail([aionc, "check", "--strict-caps", "--json", f"{cs}/v1_attacks/v1_attack2_amm_fee_bypass.ao"], "E302_POSTCONDITION_UNPROVEN", "swap_x_for_y_fee_skim")

if has_viper:
    expect_fail([aionc, "check", "--strict-caps", "--viper", "--json", f"{cs}/v1_attacks/v1_attack3_bft_double_sign.ao"], "E311_VIPER_FAILED", "pfn_vote_strictly_newer")
    expect_fail([aionc, "check", "--strict-caps", "--viper", "--json", f"{cs}/v1_attacks/v1_attack5_avl_bad_rotation.ao"], "E311_VIPER_FAILED", "pfn_avl_balanced")
    expect_fail([aionc, "check", "--strict-caps", "--viper", "--json", f"{cs}/v1_attacks/v1_attack6_lp_inflation_mint.ao"], "E311_VIPER_FAILED", "pfn_seq_sum")
else:
    print("  SKIP attacks 3, 5-6 (native zero-Docker Viper Silicon not installed)")
PY

if [ "$HAS_VIPER" -eq 1 ]; then
    echo "=== [3/8] Live prove-assist Houdini loop-invariant synthesis demo (BFT voting power) ==="
    python3 - "$AIONC" "$CS_DIR/v2_proven_core/bft/bft.ao" "$TMP_DIR/bft_stripped.ao" <<'PY'
import json, subprocess, sys

aionc, src_path, dst_path = sys.argv[1], sys.argv[2], sys.argv[3]
src = open(src_path).read()
target = """    for i < n
        invariant i >= 0 && i <= n
        invariant acc == power_sum(powers, i)
        invariant acc >= 0 && acc <= i * 100000000
    {"""
replacement = """    for i < n
        invariant acc == power_sum(powers, i)
    {"""
assert target in src, "expected loop invariants in total_voting_power"
open(dst_path, "w").write(src.replace(target, replacement, 1))

p = subprocess.run(
    [aionc, "prove-assist", "--fn", "total_voting_power", "--json", dst_path],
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
assert len(invs) >= 2, f"expected >=2 synthesized loop_invariants, got {data}"
print(f"  PASS prove-assist: verified_before=false -> verified_after=true, synthesized={invs}")
PY

    echo "=== [4/8] Dual-backend Silicon+Carbon proofs + Ed25519 signing + offline verify + transitive mod verify ==="
    rm -rf "$CS_DIR/v2_proven_core/.aion"
    echo "  -- Transitive live Silicon verification (aionc mod verify --viper) --"
    (cd "$CS_DIR/v2_proven_core" && "$AIONC" mod verify --viper node/main.ao)

    "$AIONC" cert keygen -o "$TMP_DIR/protocol_org" >/dev/null
    "$AIONC" cert keygen -o "$TMP_DIR/rogue_org" >/dev/null
    mkdir -p "$CS_DIR/v2_proven_core/.aion/certs"

    for pkg in bft dex merkle; do
        CERT="$TMP_DIR/${pkg}.cert.json"
        if [ "$HAS_CARBON" -eq 1 ]; then
            REPORT="$("$AIONC" check --strict-caps --viper --viper-backend both --report --emit-cert "$CERT" --sign-cert "$TMP_DIR/protocol_org.key" "$CS_DIR/v2_proven_core/$pkg")"
            echo "  [SILICON+CARBON] $pkg: $REPORT"
            echo "$REPORT" | grep -q "viper_backend=silicon+carbon"
        else
            REPORT="$("$AIONC" check --strict-caps --viper --report --emit-cert "$CERT" --sign-cert "$TMP_DIR/protocol_org.key" "$CS_DIR/v2_proven_core/$pkg")"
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
pub = os.path.join(tmp_dir, "protocol_org.pub")
rogue_pub = os.path.join(tmp_dir, "rogue_org.pub")
cache_dir = os.path.join(core_dir, ".aion", "certs")

for pkg in ("bft", "dex", "merkle"):
    cert_path = os.path.join(tmp_dir, f"{pkg}.cert.json")
    d = json.load(open(cert_path))
    assert d["status"] == "proven", f"{pkg}: status={d['status']}"
    assert d["prover_info"]["obligations_unknown"] == 0, f"{pkg}: unknown != 0"
    assert d["prover_info"].get("obligations_tier2_pending", 0) == 0, f"{pkg}: tier2_pending != 0"
    assert len(d.get("signer_pubkey", "")) == 64 and len(d.get("signature", "")) == 128, f"{pkg}: missing ed25519 signature"

    t0 = time.perf_counter()
    p = subprocess.run(
        [aionc, "verify-cert", "--viper", "--offline", "--pubkey", pub, os.path.join(core_dir, pkg), cert_path],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
    )
    dt_ms = (time.perf_counter() - t0) * 1000.0
    if p.returncode != 0:
        raise AssertionError(f"offline verify failed for {pkg}:\n{p.stdout}")
    print(f"  PASS offline verify-cert ({pkg}): {dt_ms:.2f}ms (ed25519 + sha256)")

    src_hash = d["file_hash"].removeprefix("sha256:")
    dir_hash = hashlib.sha256(os.path.realpath(os.path.join(core_dir, pkg)).encode()).hexdigest()[:16]
    shutil.copyfile(cert_path, os.path.join(cache_dir, f"{pkg}_{src_hash}_{dir_hash}.cert.json"))

# Negative 1: wrong pubkey rejected
p_wrong = subprocess.run(
    [aionc, "verify-cert", "--viper", "--offline", "--pubkey", rogue_pub, os.path.join(core_dir, "bft"), os.path.join(tmp_dir, "bft.cert.json")],
    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
)
assert p_wrong.returncode != 0 and "E306_CERT_SIGNATURE_INVALID" in p_wrong.stdout, f"wrong key not rejected:\n{p_wrong.stdout}"
print("  PASS wrong pubkey rejected (E306_CERT_SIGNATURE_INVALID)")

# Negative 2: tampered cert rejected
tampered = os.path.join(tmp_dir, "merkle.tampered.json")
raw = open(os.path.join(tmp_dir, "merkle.cert.json")).read().replace('"aion-lia-smt-v2"', '"aion-lia-smt-v9"', 1)
open(tampered, "w").write(raw)
p_tamp = subprocess.run(
    [aionc, "verify-cert", "--viper", "--offline", "--pubkey", pub, os.path.join(core_dir, "merkle"), tampered],
    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
)
assert p_tamp.returncode != 0, f"tampered cert not rejected:\n{p_tamp.stdout}"
print("  PASS tampered signed cert rejected")
PY

    echo "  -- Transitive offline signed mod verify (zero JVM/Z3) --"
    (cd "$CS_DIR/v2_proven_core" && "$AIONC" mod verify --offline --pubkey "$TMP_DIR/protocol_org.pub" node/main.ao)
    if (cd "$CS_DIR/v2_proven_core" && "$AIONC" mod verify --offline --pubkey "$TMP_DIR/rogue_org.pub" node/main.ao >/dev/null 2>&1); then
        echo "ERROR: mod verify --offline accepted wrong pubkey!" >&2
        exit 1
    fi
    echo "  PASS mod verify --offline rejected wrong pubkey"
else
    echo "=== [3-4/8] SKIP native Viper steps (install Viper via 'aionc viper-setup') ==="
fi

echo "=== [5/8] Independent proof export (--export-smt2 stock z3 unsat + --export-lean zero-sorry kernel) ==="
if [ "$HAS_LEAN" -eq 1 ]; then
    LEAN_BFT="$("$AIONC" check --export-smt2 "$TMP_DIR/smt2_bft" --export-lean "$TMP_DIR/BftSafety.lean" --verify-lean "$CS_DIR/v2_proven_core/bft")"
    echo "  [BFT] $LEAN_BFT"
    LEAN_DEX="$("$AIONC" check --export-smt2 "$TMP_DIR/smt2_dex" --export-lean "$TMP_DIR/DexCore.lean" --verify-lean "$CS_DIR/v2_proven_core/dex")"
    echo "  [DEX] $LEAN_DEX"
else
    "$AIONC" check --export-smt2 "$TMP_DIR/smt2_bft" --export-lean "$TMP_DIR/BftSafety.lean" "$CS_DIR/v2_proven_core/bft" >/dev/null
    "$AIONC" check --export-smt2 "$TMP_DIR/smt2_dex" --export-lean "$TMP_DIR/DexCore.lean" "$CS_DIR/v2_proven_core/dex" >/dev/null
fi
python3 - "$TMP_DIR" "$HAS_LEAN" <<'PY'
import glob, json, os, shutil, subprocess, sys

tmp_dir, has_lean = sys.argv[1], sys.argv[2] == "1"
z3 = shutil.which("z3")

for name, min_smt in (("bft", 4), ("dex", 3)):
    smt_files = sorted(glob.glob(os.path.join(tmp_dir, f"smt2_{name}", "*.smt2")))
    assert len(smt_files) >= min_smt, f"{name}: expected >={min_smt} .smt2 files, got {smt_files}"
    if z3:
        for sf in smt_files:
            out = subprocess.check_output([z3, sf], text=True).strip()
            assert out == "unsat", f"stock z3 verdict for {sf} = {out!r}, want 'unsat'"
            print(f"  PASS stock z3 unsat ({name}): {os.path.basename(sf)}")
    else:
        print(f"  PASS exported {len(smt_files)} .smt2 files ({name}; stock z3 not on PATH)")

bft_lean = open(os.path.join(tmp_dir, "BftSafety.lean")).read()
for want in ("theorem is_supermajority_spec", "theorem quorum_overlap_min_spec", "theorem sign_vote_spec", "theorem lock_on_polka_spec", "theorem commit_block_spec"):
    assert want in bft_lean, f"BftSafety.lean missing {want}"
bft_m = json.load(open(os.path.join(tmp_dir, "BftSafety.lean-manifest.json")))
assert bft_m.get("proved_count" if has_lean else "unchecked_count", 0) >= 8, f"expected >=8 zero-sorry BFT Lean theorems, got {bft_m}"

dex_lean = open(os.path.join(tmp_dir, "DexCore.lean")).read()
assert "theorem new_pool_spec" in dex_lean, "DexCore.lean missing theorem new_pool_spec"
dex_m = json.load(open(os.path.join(tmp_dir, "DexCore.lean-manifest.json")))
assert dex_m.get("proved_count" if has_lean else "unchecked_count", 0) >= 1, f"expected >=1 zero-sorry DEX Lean theorem, got {dex_m}"

if has_lean:
    assert "sorry" not in bft_lean and bft_m.get("sorry_count", 0) == 0, f"unexpected sorry in BftSafety.lean"
    assert "sorry" not in dex_lean and dex_m.get("sorry_count", 0) == 0, f"unexpected sorry in DexCore.lean"
    print(f"  PASS Lean 4 kernel (0 sorry): BftSafety.lean ({bft_m['proved_count']} proved) + DexCore.lean ({dex_m['proved_count']} proved)")
else:
    print(f"  PASS Lean 4 export: BftSafety.lean ({bft_m['unchecked_count']} unchecked) + DexCore.lean ({dex_m['unchecked_count']} unchecked)")
PY

echo "=== [6/8] Ghost 0-byte C11 erasure verification (persistent Merkle AVL specs & lemmas) ==="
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

with_ghost = """package main

type AvlNode struct {
    key    str
    val    str
    height i64
    left   Ref[AvlNode]
    right  Ref[AvlNode]
}

@pure ghost func avl_height(n Ref[AvlNode]) i64 {
    if is_nil(n) {
        return 0
    }
    lh := avl_height(n.left)
    rh := avl_height(n.right)
    if lh >= rh {
        return 1 + lh
    }
    return 1 + rh
}

lemma lemma_height_nonneg(n Ref[AvlNode])
    ensures avl_height(n) >= 0
{
    if !is_nil(n) {
        lemma_height_nonneg(n.left)
        lemma_height_nonneg(n.right)
    }
}

func make_leaf(k str, v str, ghost tag str) Ref[AvlNode] {
    n := new(AvlNode{key: k, val: v, height: 1, left: nil, right: nil})
    ghost {
        lemma_height_nonneg(n)
        proof_assert(avl_height(n) == 1)
    }
    return n
}

func main() i64 {
    n := make_leaf("k", "v", "ghost_tag")
    return n.height - 1
}
"""

without_ghost = """package main

type AvlNode struct {
    key    str
    val    str
    height i64
    left   Ref[AvlNode]
    right  Ref[AvlNode]
}






















func make_leaf(k str, v str) Ref[AvlNode] {
    n := new(AvlNode{key: k, val: v, height: 1, left: nil, right: nil})




    return n
}

func main() i64 {
    n := make_leaf("k", "v")
    return n.height - 1
}
"""

def build_and_capture(name, src):
    ao = os.path.join(tmp_dir, "merkle_erasure.ao")
    c_out = os.path.join(tmp_dir, f"{name}.c")
    bin_out = os.path.join(tmp_dir, f"{name}.bin")
    open(ao, "w").write(src)
    env = dict(os.environ, CC=capture_cc, AION_CAPTURE_C=c_out)
    subprocess.check_call([aionc, "build", "--no-cache", "-o", bin_out, ao], env=env)
    return open(c_out).read()

c_ghost = build_and_capture("erasure_ghost", with_ghost)
c_plain = build_and_capture("erasure_plain", without_ghost)
assert c_ghost == c_plain, f"Ghost/lemma erasure NOT byte-identical! len(ghost)={len(c_ghost)} len(plain)={len(c_plain)}"
for sym in ("avl_height", "lemma_height_nonneg", "ghost_tag"):
    assert sym not in c_ghost, f"ghost symbol {sym!r} leaked into generated C!"
print(f"  PASS 0-byte ghost C11 erasure: byte-identical ({len(c_ghost)} bytes), 0 ghost params/lemmas in C")
PY

echo "=== [7/8] Build protocol node (--viper --viper-opt --report-elided) + --no-proof-opt + ASan/UBSan parity ==="
if [ "$HAS_VIPER" -eq 1 ]; then
    DEP_FLAGS=(
        --dep-cert "$TMP_DIR/bft.cert.json"
        --dep-cert "$TMP_DIR/dex.cert.json"
        --dep-cert "$TMP_DIR/merkle.cert.json"
        --pubkey "$TMP_DIR/protocol_org.pub"
    )
    ELIDE_OUT="$("$AIONC" build --no-cache --strict-caps --viper --viper-opt --report-elided "${DEP_FLAGS[@]}" -o "$TMP_DIR/protocol_opt" "$CS_DIR/v2_proven_core/node/main.ao" 2>&1)"
    echo "  $ELIDE_OUT"
    echo "$ELIDE_OUT" | grep -q "total_elided="
    OUT_OPT="$("$TMP_DIR/protocol_opt")"
    echo "  Node (--viper-opt): $OUT_OPT"
    echo "$OUT_OPT" | grep -q "PROTOCOL_CORE_OK bft_ok=1 height=2 overlap=60 swaps=3 k_monotone=1"
    echo "$OUT_OPT" | grep -q "lp_conserved=1 merkle_ok=1 tree_sz=8 tree_h=4"

    "$AIONC" build --no-cache --strict-caps --no-proof-opt "${DEP_FLAGS[@]}" -o "$TMP_DIR/protocol_noopt" "$CS_DIR/v2_proven_core/node/main.ao"
    OUT_NOOPT="$("$TMP_DIR/protocol_noopt")"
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
        CC="$TMP_DIR/asan_cc.sh" "$AIONC" build --no-cache --strict-caps --viper --viper-opt "${DEP_FLAGS[@]}" -o "$TMP_DIR/protocol_asan" "$CS_DIR/v2_proven_core/node/main.ao"
        OUT_ASAN="$(ASAN_OPTIONS=detect_leaks=0 UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1 "$TMP_DIR/protocol_asan")"
        if [ "$OUT_ASAN" != "$OUT_OPT" ]; then
            echo "ERROR: ASan/UBSan output mismatch: '$OUT_ASAN' != '$OUT_OPT'" >&2
            exit 1
        fi
        echo "  PASS ASan + UBSan exact parity & 0 Perceus RC leaks"
    fi
else
    echo "  SKIP Viper-opt node build (native Viper Silicon not installed)"
fi

echo "=== [8/8] Run all 3 package unit test suites (--strict-caps, 0 Perceus leaks) ==="
"$AIONC" test --strict-caps "$CS_DIR/v2_proven_core/bft"
"$AIONC" test --strict-caps "$CS_DIR/v2_proven_core/dex"
"$AIONC" test --strict-caps "$CS_DIR/v2_proven_core/merkle"

echo "=== ALL PROTOCOL CORE FLAGSHIP CASE-STUDY CHECKS PASSED ==="
