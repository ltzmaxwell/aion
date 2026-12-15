#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CS_DIR="$ROOT/case-studies/clearing-engine"
AIONC="${AIONC:-$ROOT/bin/aionc}"

if [ ! -x "$AIONC" ]; then
    echo "error: missing $AIONC (run 'make build' first)" >&2
    exit 1
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/aion_case_study.XXXXXX")"
trap 'rm -rf "$TMP_DIR" "$CS_DIR/v2_proven_core/.aion"' EXIT

echo "=== [1/7] Verify human spec boundary (v0_spec_boundary.ao) ==="
"$AIONC" check --strict-caps --report "$CS_DIR/v0_spec_boundary.ao"

echo "=== [2/7] Verify 4 AI draft bugs are rejected statically ==="
python3 - "$AIONC" "$CS_DIR" <<'PY'
import json, subprocess, sys

aionc, cs = sys.argv[1], sys.argv[2]

def expect_fail(cmd, want_code, require_cex=False, sandbox_json=False):
    p = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if p.returncode == 0:
        raise AssertionError(f"expected non-zero exit for {cmd}, got 0:\n{p.stdout}")
    out = p.stdout.strip()
    data = json.loads(out)
    diag = data["diagnostic"] if sandbox_json else data
    got = diag.get("error_code")
    if got != want_code:
        raise AssertionError(f"{cmd}: expected {want_code}, got {got}\n{out}")
    if require_cex:
        cex = diag.get("counterexample")
        if not cex or "amount" not in cex or "src.balance" not in cex:
            raise AssertionError(f"{cmd}: expected concrete SMT counterexample, got {cex}")
    print(f"  PASS {want_code}: {diag.get('message')}")
    if require_cex:
        print(f"       counterexample: amount={cex['amount']}, fee={cex.get('fee')}, src.balance={cex['src.balance']}")

expect_fail([aionc, "check", "--json", f"{cs}/v1_bug1_missing_balance_guard.ao"], "E302_POSTCONDITION_UNPROVEN", require_cex=True)
expect_fail([aionc, "check", "--json", f"{cs}/v1_bug2_fee_overflow_cap.ao"], "E301_CONTRACT_VIOLATION")
expect_fail([aionc, "check", "--json", f"{cs}/v1_bug3_self_transfer_alias.ao"], "E102_MUT_ALIAS")
expect_fail([aionc, "check", "--strict-caps", "--json", f"{cs}/v1_bug4_prompt_injected_exfil.ao"], "E107_CAPABILITY_MISSING")
expect_fail([aionc, "sandbox", "--allow-caps=io", "--json", f"{cs}/v1_bug4b_sandbox_net_exfil.ao"], "E108_SANDBOX_CAP_DENIED", sandbox_json=True)
PY

echo "=== [3/7] Verify proven core certificate + tamper rejection (E304_CERT_INVALID) ==="
CERT="$TMP_DIR/clearing.cert.json"
"$AIONC" check --strict-caps --report --emit-cert "$CERT" "$CS_DIR/v2_proven_core/clearing"
"$AIONC" verify-cert --min-obligations 40 "$CS_DIR/v2_proven_core/clearing" "$CERT"
python3 - "$CERT" "$AIONC" "$CS_DIR/v2_proven_core/clearing" <<'PY'
import json, subprocess, sys

cert_path, aionc, pkg_dir = sys.argv[1], sys.argv[2], sys.argv[3]
d = json.load(open(cert_path))
assert d["status"] == "proven", f"expected status=proven, got {d['status']}"
assert d["prover_info"]["obligations_unknown"] == 0, f"expected 0 unknown, got {d['prover_info']}"
assert d["prover_info"]["obligations_builtin"] >= 40, f"expected >=40 proven, got {d['prover_info']}"
assert len(d["trust_summary"]["unsafe_fns"]) == 0, "expected 0 unsafe fns"
print(f"  PASS cert: status={d['status']}, proven={d['prover_info']['obligations_builtin']}, unknown=0")

# Tamper test: mutate obligation status and verify fail-closed E304_CERT_INVALID
tampered = cert_path + ".tampered.json"
d["obligations"][0]["status"] = "failed"
with open(tampered, "w") as f:
    json.dump(d, f)
p = subprocess.run([aionc, "verify-cert", pkg_dir, tampered], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
assert p.returncode != 0 and "E304_CERT_INVALID" in p.stdout, f"tampered cert not rejected with E304_CERT_INVALID:\n{p.stdout}"
print("  PASS tampered cert rejected with E304_CERT_INVALID")
PY

echo "=== [4/7] Verify canonical formatting (aionc fmt --check) & mod verify ==="
"$AIONC" fmt --check "$CS_DIR/v0_spec_boundary.ao" "$CS_DIR/v2_proven_core"
(cd "$CS_DIR/v2_proven_core" && "$AIONC" mod verify main.ao)

echo "=== [5/7] Run unit tests (--strict-caps, 0 Perceus leaks) ==="
"$AIONC" test --strict-caps "$CS_DIR/v2_proven_core/clearing"

echo "=== [6/7] Build Aion (--proof-opt) + ASan/UBSan check ==="
ELIDE_OUT="$("$AIONC" build --no-cache --strict-caps --report-elided -o "$TMP_DIR/aion_clearing" "$CS_DIR/v2_proven_core/main.ao" 2>&1)"
echo "  $ELIDE_OUT"
echo "$ELIDE_OUT" | grep -q "total_elided="
AION_OUT="$("$TMP_DIR/aion_clearing" --smoke)"
echo "  Aion: $AION_OUT"
echo "$AION_OUT" | grep -q "CONSERVED=1"

CC_BIN="${CC:-$(command -v clang || command -v cc || command -v gcc)}"
if "$CC_BIN" --version 2>&1 | grep -qiE "clang|gcc"; then
    cat > "$TMP_DIR/asan_cc.sh" <<EOF
#!/bin/sh
exec "$CC_BIN" -fsanitize=address,undefined -fno-omit-frame-pointer -g "\$@"
EOF
    chmod +x "$TMP_DIR/asan_cc.sh"
    CC="$TMP_DIR/asan_cc.sh" "$AIONC" build --no-cache --strict-caps -o "$TMP_DIR/aion_clearing_asan" "$CS_DIR/v2_proven_core/main.ao"
    ASAN_OUT="$("$TMP_DIR/aion_clearing_asan" --smoke)"
    AION_CORE="$(echo "$AION_OUT" | sed 's/ P50_MS=.*//')"
    ASAN_CORE="$(echo "$ASAN_OUT" | sed 's/ P50_MS=.*//')"
    if [ "$ASAN_CORE" != "$AION_CORE" ]; then
        echo "ERROR: ASan output mismatch: $ASAN_CORE != $AION_CORE" >&2
        exit 1
    fi
    echo "  PASS ASan+UBSan + 0 Perceus leaks"
fi

echo "=== [7/7] Cross-language parity check (Aion vs Go vs Rust) ==="
AION_CORE="$(echo "$AION_OUT" | sed 's/ P50_MS=.*//')"
if command -v go >/dev/null 2>&1; then
    GOCACHE="${GOCACHE:-/tmp/aion-gocache}" go build -o "$TMP_DIR/go_clearing" "$CS_DIR/go/main.go"
    GO_OUT="$("$TMP_DIR/go_clearing" --smoke)"
    echo "  Go:   $GO_OUT"
    GO_CORE="$(echo "$GO_OUT" | sed 's/ P50_MS=.*//')"
    if [ "$GO_CORE" != "$AION_CORE" ]; then
        echo "ERROR: Go checksum mismatch: $GO_CORE != $AION_CORE" >&2
        exit 1
    fi
fi
if command -v rustc >/dev/null 2>&1; then
    rustc -C opt-level=3 -o "$TMP_DIR/rust_clearing" "$CS_DIR/rust/main.rs"
    RUST_OUT="$("$TMP_DIR/rust_clearing" --smoke)"
    echo "  Rust: $RUST_OUT"
    RUST_CORE="$(echo "$RUST_OUT" | sed 's/ P50_MS=.*//')"
    if [ "$RUST_CORE" != "$AION_CORE" ]; then
        echo "ERROR: Rust checksum mismatch: $RUST_CORE != $AION_CORE" >&2
        exit 1
    fi
fi

if "$AIONC" viper-doctor 2>/dev/null | grep -q "Summary: READY (zero-Docker native"; then
    echo "=== [8/8] Native Tier-2 Viper proof + verify-cert --viper (10/10 functions) ==="
    VCERT="$TMP_DIR/clearing.viper.cert.json"
    "$AIONC" check --strict-caps --viper --emit-cert "$VCERT" "$CS_DIR/v2_proven_core/clearing"
    "$AIONC" verify-cert --viper "$CS_DIR/v2_proven_core/clearing" "$VCERT"
    echo "  PASS native Viper proof & verify-cert --viper (10/10 functions)"
fi

echo "=== ALL CLEARING ENGINE CASE-STUDY CHECKS PASSED ==="
