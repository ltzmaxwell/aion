#!/usr/bin/env bash
# Whole-package native Viper verification of every concrete function across 59 core stdlib packages.
# ZERO `--viper-fn` filtering: every concrete function in every listed package is verified
# with overflow=true, vacuity=true, strict_ai=true, status=proven, unknown=0, dropped=0,
# zero unsafe/trusted_nopanic/unproven_calls/hidden_promises/unlisted-assumed functions,
# and every transitive `std/*` dependency is linked via its verified `--dep-cert`.
# Uninstantiated generic templates (verified at concrete call-site monomorphization) are reported explicitly.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
AIONC="${AIONC:-$ROOT/bin/aionc}"
EXTRA_FLAGS=("$@")

EXPECTED_BACKEND="silicon"
for ((idx=0; idx<${#EXTRA_FLAGS[@]}; idx++)); do
    arg="${EXTRA_FLAGS[$idx]}"
    case "$arg" in
        --viper-backend=*)
            EXPECTED_BACKEND="${arg#--viper-backend=}"
            ;;
        --viper-backend)
            if (( idx + 1 < ${#EXTRA_FLAGS[@]} )); then
                EXPECTED_BACKEND="${EXTRA_FLAGS[$((idx + 1))]}"
            fi
            ;;
    esac
done
[ "$EXPECTED_BACKEND" = both ] && EXPECTED_BACKEND="silicon+carbon"

if [ ! -x "$AIONC" ]; then
    echo "error: $AIONC not found (run \`make build\` first)" >&2
    exit 2
fi

if command -v z3 >/dev/null 2>&1; then
    echo "Z3: $(z3 --version)"
fi

TMP_CERTS="$(mktemp -d)"
trap 'rm -rf "$TMP_CERTS"' EXIT

# Topological order across 59 whole stdlib packages (Tier 0 -> Tier 1 -> Tier 2 -> Tier 3 -> Tier 4).
# Each package emits its Viper-verified certificate into $TMP_CERTS so downstream
# packages consume genuine Silicon-certified `--dep-cert` contracts.
PKGS=(
    # Tier 0: zero stdlib dependencies (31 packages)
    "slices"
    "result"
    "errors"
    "maps"
    "math/bits"
    "hex"
    "base64"
    "utf8"
    "utf16"
    "unicode"
    "cmp"
    "strings"
    "strconv"
    "binary"
    "sort"
    "os"
    "encoding"
    "avl"
    "math"
    "encoding/base32"
    "log"
    "proto"
    "simd"
    "time"
    "fmt"
    "ws"
    "hash"
    "bigint"
    "http/wire"
    "ml"
    "crypto"
    # Tier 1: imports Tier 0 packages (17 packages)
    "collections"
    "rand"
    "context"
    "exec"
    "mime"
    "io"
    "encoding/csv"
    "encoding/pem"
    "encoding/json"
    "regexp"
    "flag"
    "path"
    "url"
    "template"
    "toml"
    "compress"
    "html"
    # Tier 2: imports Tier 0 + Tier 1 packages (5 packages)
    "fs"
    "sync"
    "bytes"
    "bufio"
    "net"
    # Tier 3: imports Tier 0 + Tier 1 + Tier 2 packages (5 packages)
    "cap"
    "sqlite"
    "http"
    "tls/sys"
    "tls"
    # Tier 4: imports Tier 0..3 packages (1 package)
    "https"
)

cert_path_for() {
    local pkg="$1"
    local safe="${pkg//\//__}"
    echo "$TMP_CERTS/${safe}.cert.json"
}

verify_cert_zero_gap() {
    local pkg="$1"
    local pkg_dir="$2"
    local cert_file="$3"
    local expected_backend="$4"
    local certs_dir="$5"
    shift 5
    python3 - "$pkg" "$pkg_dir" "$cert_file" "$expected_backend" "$certs_dir" "$@" <<'PY'
import glob, json, os, re, sys

pkg = sys.argv[1]
pkg_dir = sys.argv[2]
cert_path = sys.argv[3]
expected_backend = sys.argv[4]
certs_dir = sys.argv[5]
dep_pkgs = sys.argv[6:]

# Collect the exact set of verified functions exported by the declared `--dep-cert` dependencies.
allowed_dep_fns = set()
for dep in dep_pkgs:
    safe = dep.replace("/", "__")
    dpath = os.path.join(certs_dir, f"{safe}.cert.json")
    with open(dpath, "r", encoding="utf-8") as dfh:
        dc = json.load(dfh)
    short = dep.split("/")[-1]
    dts = dc.get("trust_summary") or {}
    for fn in (dts.get("proven_fns") or []):
        allowed_dep_fns.add(f"{short}.{fn}")

# Discover generic template function/method names declared in non-test .ao files of this package.
# Uninstantiated generic templates are verified at concrete call-site monomorphization, so Aion
# lists them in `runtime_checked_fns` rather than `proven_fns`. Every concrete function MUST be proven.
generic_templates = set()
fn_re = re.compile(r'^\s*(?:@[^\s]+\s+)?func\s+(?:\([^)]*\s+([A-Za-z_][A-Za-z0-9_]*)(?:\[[^\]]*\])?\)\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\[')
method_on_gen_re = re.compile(r'^\s*(?:@[^\s]+\s+)?func\s+\([^)]*\s+([A-Za-z_][A-Za-z0-9_]*)\[[^\]]+\]\)\s+([A-Za-z_][A-Za-z0-9_]*)')
for ao in sorted(glob.glob(os.path.join(pkg_dir, "*.ao"))):
    if ao.endswith("_test.ao"):
        continue
    with open(ao, "r", encoding="utf-8") as fh:
        for line in fh:
            m = fn_re.match(line)
            if m:
                recv, name = m.group(1), m.group(2)
                generic_templates.add(f"{recv}.{name}" if recv else name)
            m2 = method_on_gen_re.match(line)
            if m2:
                generic_templates.add(f"{m2.group(1)}.{m2.group(2)}")

with open(cert_path, "r", encoding="utf-8") as fh:
    c = json.load(fh)

errs = []
if c.get("status") != "proven":
    errs.append(f"status={c.get('status')!r} (expected 'proven')")

pi = c.get("prover_info") or {}
if pi.get("obligations_unknown", -1) != 0:
    errs.append(f"obligations_unknown={pi.get('obligations_unknown')!r}")

vp = pi.get("viper") or {}
if vp.get("backend") != expected_backend:
    errs.append(f"viper.backend={vp.get('backend')!r} (expected {expected_backend!r})")
if vp.get("verdict") != "verified":
    errs.append(f"viper.verdict={vp.get('verdict')!r}")
if vp.get("check_overflow") is not True:
    errs.append(f"viper.check_overflow={vp.get('check_overflow')!r}")
if vp.get("vacuity") is not True:
    errs.append(f"viper.vacuity={vp.get('vacuity')!r}")
if vp.get("strict_ai") is not True:
    errs.append(f"viper.strict_ai={vp.get('strict_ai')!r}")
if (vp.get("dropped") or 0) != 0:
    errs.append(f"viper.dropped={vp.get('dropped')!r} (expected 0)")

ts = c.get("trust_summary") or {}
for field in ("unsafe_fns", "trusted_nopanic", "unproven_calls", "hidden_promises"):
    vals = ts.get(field) or []
    if len(vals) != 0:
        errs.append(f"trust_summary.{field}={vals!r} (expected empty)")

rc_fns = ts.get("runtime_checked_fns") or []
non_generic_rc = [fn for fn in rc_fns if fn not in generic_templates]
if non_generic_rc:
    errs.append(f"non-generic concrete function(s) in runtime_checked_fns: {non_generic_rc!r}")
if len(rc_fns) == 0 and c.get("fully_proven") is not True:
    errs.append(f"fully_proven={c.get('fully_proven')!r} (expected True for concrete package)")

proven_fns = ts.get("proven_fns") or []
verified_fns = vp.get("verified_fns") or []
if len(proven_fns) == 0:
    errs.append("package has zero proven concrete functions")
if set(proven_fns) != set(verified_fns):
    missing = sorted(set(proven_fns) - set(verified_fns))
    extra = sorted(set(verified_fns) - set(proven_fns))
    errs.append(f"verified_fns mismatch: missing={missing} extra={extra}")

assumed_fns = ts.get("assumed_fns") or []
for af in assumed_fns:
    if af not in allowed_dep_fns:
        errs.append(f"assumed function {af!r} is not in any imported dep-cert proven_fns")

if errs:
    sys.stderr.write(f"CERT GATE FAILED for std/{pkg}:\n")
    for e in errs:
        sys.stderr.write(f"  - {e}\n")
    sys.exit(1)

if rc_fns:
    print(f"uninstantiated_generics={len(rc_fns)}({','.join(sorted(rc_fns))})")
PY
}

total=0
passed=0
total_ensures=0

echo "=== Whole-Package Native Viper (${EXPECTED_BACKEND}) Verification (${#PKGS[@]} stdlib packages, ZERO --viper-fn filtering, every concrete fn verified) ==="
for pkg in "${PKGS[@]}"; do
    total=$((total + 1))
    pkg_dir="$ROOT/src/stdlib/$pkg"

    # Discover all `import "std/..."` dependencies declared in non-test .ao files.
    dep_flags=()
    dep_pkgs=()
    non_test_ao=()
    for f in "$pkg_dir"/*.ao; do
        [ -f "$f" ] || continue
        case "$f" in *_test.ao) continue ;; esac
        non_test_ao+=("$f")
    done
    pkg_ensures=0
    if [ "${#non_test_ao[@]}" -gt 0 ]; then
        pkg_ensures="$({ grep -hE '^[[:space:]]*ensures[[:space:]]+' "${non_test_ao[@]}" 2>/dev/null || true; } | wc -l | tr -d '[:space:]')"
        pkg_ensures="${pkg_ensures:-0}"
    fi
    total_ensures=$((total_ensures + pkg_ensures))
    while IFS= read -r imp; do
        [ -z "$imp" ] && continue
        cpath="$(cert_path_for "$imp")"
        if [ ! -f "$cpath" ]; then
            echo "error: topological order violated: std/$pkg imports std/$imp before its cert was emitted" >&2
            exit 2
        fi
        dep_flags+=(--dep-cert "$cpath")
        dep_pkgs+=("$imp")
    done < <(grep -hE '^[[:space:]]*import[[:space:]]+"std/[^"]+"' "${non_test_ao[@]}" 2>/dev/null \
        | sed -E 's/.*"std\/([^"]+)".*/\1/' | sort -u)

    out_cert="$(cert_path_for "$pkg")"
    out="$("$AIONC" check \
        ${dep_flags[@]+"${dep_flags[@]}"} \
        --viper ${EXTRA_FLAGS[@]+"${EXTRA_FLAGS[@]}"} \
        --emit-cert "$out_cert" \
        --report "$pkg_dir")"
    gen_note="$(verify_cert_zero_gap "$pkg" "$pkg_dir" "$out_cert" "$EXPECTED_BACKEND" "$TMP_CERTS" ${dep_pkgs[@]+"${dep_pkgs[@]}"})"
    first_line="$(printf '%s\n' "$out" | head -n 1)"
    if [ -n "$gen_note" ]; then
        printf "  [PASS %02d/%02d] std/%-16s ensures=%-3s %s %s\n" "$total" "${#PKGS[@]}" "$pkg" "$pkg_ensures" "$first_line" "$gen_note"
    else
        printf "  [PASS %02d/%02d] std/%-16s ensures=%-3s %s\n" "$total" "${#PKGS[@]}" "$pkg" "$pkg_ensures" "$first_line"
    fi
    passed=$((passed + 1))
done

echo "=== ALL $passed/$total CORE STDLIB PACKAGES CONCRETE-FUNCTION (${EXPECTED_BACKEND}) VERIFIED (CERT GATE PASS; informational ensures=$total_ensures) ==="

# Also verify every non-aborting function in `std/testing/testing_v2.ao` (+ `u64_text`).
# `std/testing/testing.ao` assertion helpers (`Fail`, `Eq*`, `OK`, etc.) abort by design and are excluded.
# Note: `Bench` and `ForAll` assume caller-supplied callbacks do not abort.
TESTING_V2_INFO="$(python3 - "$ROOT/src/stdlib/testing/testing_v2.ao" <<'PY'
import re, sys
fns = ["u64_text"]
fn_re = re.compile(r'^\s*(?:@[^\s]+\s+)?func\s+(?:\([^)]*\s+([A-Za-z_][A-Za-z0-9_]*)\)\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\(')
with open(sys.argv[1], "r", encoding="utf-8") as fh:
    for line in fh:
        m = fn_re.match(line)
        if m:
            recv, name = m.group(1), m.group(2)
            fns.append(f"{recv}.{name}" if recv else name)
if len(fns) < 14:
    sys.stderr.write(f"error: expected at least 14 non-aborting functions in std/testing/testing_v2.ao (+ u64_text), discovered {len(fns)}: {fns}\n")
    sys.exit(1)
print(f"{len(fns)} {','.join(fns)}")
PY
)"
TESTING_V2_COUNT="${TESTING_V2_INFO%% *}"
TESTING_V2_FNS="${TESTING_V2_INFO#* }"
testing_out="$("$AIONC" check \
    --viper ${EXTRA_FLAGS[@]+"${EXTRA_FLAGS[@]}"} \
    --viper-fn "$TESTING_V2_FNS" \
    --report "$ROOT/src/stdlib/testing")"
testing_hdr="$(printf '%s\n' "$testing_out" | head -n 1)"
if ! printf '%s\n' "$testing_hdr" | grep -q "status=proven" \
    || ! printf '%s\n' "$testing_hdr" | grep -q "unknown=0" \
    || ! printf '%s\n' "$testing_hdr" | grep -q "viper=${TESTING_V2_COUNT} "; then
    echo "error: std/testing non-aborting verification did not verify all ${TESTING_V2_COUNT} functions: $testing_hdr" >&2
    exit 1
fi
echo "  [PASS testing_v2] std/testing (non-aborting subset ${TESTING_V2_COUNT}/${TESTING_V2_COUNT}: $TESTING_V2_FNS) $testing_hdr"
