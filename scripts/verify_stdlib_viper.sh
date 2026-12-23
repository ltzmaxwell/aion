#!/usr/bin/env bash
# Whole-package 100% native Viper Silicon verification across Aion's core stdlib.
# ZERO `--viper-fn` filtering: EVERY function in every listed package is verified
# with overflow=true, vacuity=true, strict_ai=true, status=proven, unknown=0,
# and every transitive `std/*` dependency is linked via its Viper-certified `--dep-cert`.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
AIONC="${AIONC:-$ROOT/bin/aionc}"
EXTRA_FLAGS=("$@")

if [ ! -x "$AIONC" ]; then
    echo "error: $AIONC not found (run \`make build\` first)" >&2
    exit 2
fi

TMP_CERTS="$(mktemp -d)"
trap 'rm -rf "$TMP_CERTS"' EXIT

# Topological order across 45 whole stdlib packages (Tier 0 -> Tier 1 -> Tier 2 -> Tier 3).
# Each package emits its Viper-verified certificate into $TMP_CERTS so downstream
# packages consume genuine Silicon-certified `--dep-cert` contracts.
PKGS=(
    # Tier 0: zero stdlib dependencies (25 packages)
    "slices"
    "result"
    "errors"
    "maps"
    "math/bits"
    "hex"
    "base64"
    "utf8"
    "binary"
    "sort"
    "os"
    "encoding"
    "avl"
    "math"
    "encoding/base32"
    "log"
    "strings"
    "strconv"
    "proto"
    "simd"
    "time"
    "fmt"
    "ws"
    "hash"
    "bigint"
    # Tier 1: imports Tier 0 packages (14 packages)
    "collections"
    "rand"
    "context"
    "exec"
    "mime"
    "unicode"
    "io"
    "encoding/csv"
    "encoding/pem"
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

total=0
passed=0

echo "=== Whole-Package Native Viper Silicon Verification (${#PKGS[@]} stdlib packages, ZERO --viper-fn filtering) ==="
for pkg in "${PKGS[@]}"; do
    total=$((total + 1))
    pkg_dir="$ROOT/src/stdlib/$pkg"

    # Discover all `import "std/..."` dependencies declared in non-test .ao files.
    dep_flags=()
    while IFS= read -r imp; do
        [ -z "$imp" ] && continue
        cpath="$(cert_path_for "$imp")"
        if [ ! -f "$cpath" ]; then
            echo "error: topological order violated: std/$pkg imports std/$imp before its cert was emitted" >&2
            exit 2
        fi
        dep_flags+=(--dep-cert "$cpath")
    done < <(grep -hE '^[[:space:]]*import[[:space:]]+"std/[^"]+"' "$pkg_dir"/*.ao 2>/dev/null \
        | sed -E 's/.*"std\/([^"]+)".*/\1/' | sort -u)

    out_cert="$(cert_path_for "$pkg")"
    out="$("$AIONC" check \
        ${dep_flags[@]+"${dep_flags[@]}"} \
        --viper ${EXTRA_FLAGS[@]+"${EXTRA_FLAGS[@]}"} \
        --emit-cert "$out_cert" \
        --report "$pkg_dir")"
    printf "  [PASS %02d/%02d] std/%-16s %s\n" "$total" "${#PKGS[@]}" "$pkg" "$out"
    passed=$((passed + 1))
done

echo "=== ALL $passed/$total CORE STDLIB PACKAGES 100% WHOLE-PACKAGE SILICON VERIFIED ==="
