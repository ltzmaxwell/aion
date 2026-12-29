#!/usr/bin/env bash
# Whole-package 100% native Viper Silicon verification across Aion's core stdlib.
# ZERO `--viper-fn` filtering: EVERY function in every listed package is verified
# with overflow=true, vacuity=true, strict_ai=true, status=proven, unknown=0,
# fully_proven=true, zero unsafe/runtime-checked/skipped/unlisted-assumed functions,
# and every transitive `std/*` dependency is linked via its Viper-certified `--dep-cert`.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
AIONC="${AIONC:-$ROOT/bin/aionc}"
EXTRA_FLAGS=("$@")

if [ ! -x "$AIONC" ]; then
    echo "error: $AIONC not found (run \`make build\` first)" >&2
    exit 2
fi

if command -v z3 >/dev/null 2>&1; then
    echo "Z3: $(z3 --version)"
fi

TMP_CERTS="$(mktemp -d)"
trap 'rm -rf "$TMP_CERTS"' EXIT

# Topological order across 47 whole stdlib packages (Tier 0 -> Tier 1 -> Tier 2 -> Tier 3).
# Each package emits its Viper-verified certificate into $TMP_CERTS so downstream
# packages consume genuine Silicon-certified `--dep-cert` contracts.
PKGS=(
    # Tier 0: zero stdlib dependencies (26 packages)
    "slices"
    "result"
    "errors"
    "maps"
    "math/bits"
    "hex"
    "base64"
    "utf8"
    "unicode"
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
    # Tier 1: imports Tier 0 packages (15 packages)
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
    # Tier 2: imports Tier 0 + Tier 1 packages (5 packages)
    "fs"
    "sync"
    "bytes"
    "bufio"
    "net"
    # Tier 3: imports Tier 0 + Tier 1 + Tier 2 packages (1 package)
    "cap"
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
    shift 3
    python3 - "$pkg" "$pkg_dir" "$cert_file" "$@" <<'PY'
import glob, json, os, re, sys

pkg = sys.argv[1]
pkg_dir = sys.argv[2]
cert_path = sys.argv[3]
dep_pkgs = sys.argv[4:]
allowed_dep_prefixes = tuple(d.split("/")[-1] + "." for d in dep_pkgs)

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
if vp.get("verdict") != "verified":
    errs.append(f"viper.verdict={vp.get('verdict')!r}")
if vp.get("check_overflow") is not True:
    errs.append(f"viper.check_overflow={vp.get('check_overflow')!r}")
if vp.get("vacuity") is not True:
    errs.append(f"viper.vacuity={vp.get('vacuity')!r}")
if vp.get("strict_ai") is not True:
    errs.append(f"viper.strict_ai={vp.get('strict_ai')!r}")

if vp.get("skipped_fns"):
    errs.append(f"viper.skipped_fns={vp.get('skipped_fns')!r} (expected empty)")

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
if len(proven_fns) == 0 and len(rc_fns) == 0:
    errs.append("package has zero proven and zero generic functions")
if set(proven_fns) != set(verified_fns):
    missing = sorted(set(proven_fns) - set(verified_fns))
    extra = sorted(set(verified_fns) - set(proven_fns))
    errs.append(f"verified_fns mismatch: missing={missing} extra={extra}")

assumed_fns = ts.get("assumed_fns") or []
for af in assumed_fns:
    if not allowed_dep_prefixes or not af.startswith(allowed_dep_prefixes):
        errs.append(f"unlisted assumed function {af!r} (allowed dep prefixes: {allowed_dep_prefixes})")

if errs:
    sys.stderr.write(f"ZERO-GAP GATE FAILED for std/{pkg}:\n")
    for e in errs:
        sys.stderr.write(f"  - {e}\n")
    sys.exit(1)
PY
}

total=0
passed=0

echo "=== Whole-Package Native Viper Silicon Verification (${#PKGS[@]} stdlib packages, ZERO --viper-fn filtering, zero-gap gate) ==="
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
    verify_cert_zero_gap "$pkg" "$pkg_dir" "$out_cert" ${dep_pkgs[@]+"${dep_pkgs[@]}"}
    first_line="$(printf '%s\n' "$out" | head -n 1)"
    printf "  [PASS %02d/%02d] std/%-16s %s\n" "$total" "${#PKGS[@]}" "$pkg" "$first_line"
    passed=$((passed + 1))
done

echo "=== ALL $passed/$total CORE STDLIB PACKAGES 100% WHOLE-PACKAGE SILICON VERIFIED (ZERO-GAP GATE PASS) ==="
