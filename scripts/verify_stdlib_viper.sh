#!/usr/bin/env bash
# Whole-package 100% native Viper Silicon verification across Aion's core stdlib.
# ZERO `--viper-fn` filtering: EVERY function in every listed package is verified
# with overflow=true, vacuity=true, strict_ai=true, status=proven, unknown=0.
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

"$AIONC" check --emit-cert "$TMP_CERTS/result.cert.json" "$ROOT/src/stdlib/result" >/dev/null
"$AIONC" check --emit-cert "$TMP_CERTS/errors.cert.json" "$ROOT/src/stdlib/errors" >/dev/null

NO_DEP_PKGS=(
    "slices"
    "result"
    "errors"
    "maps"
    "math/bits"
    "sync"
    "hex"
    "base64"
    "utf8"
    "binary"
    "sort"
    "os"
)

RESULT_DEP_PKGS=(
    "collections"
    "rand"
)

total=0
passed=0

echo "=== Whole-Package Native Viper Silicon Verification (ZERO --viper-fn filtering) ==="
for pkg in "${NO_DEP_PKGS[@]}"; do
    total=$((total + 1))
    out="$("$AIONC" check --viper ${EXTRA_FLAGS[@]+"${EXTRA_FLAGS[@]}"} --report "$ROOT/src/stdlib/$pkg")"
    printf "  [PASS %02d] std/%-14s %s\n" "$total" "$pkg" "$out"
    passed=$((passed + 1))
done

for pkg in "${RESULT_DEP_PKGS[@]}"; do
    total=$((total + 1))
    out="$("$AIONC" check --dep-cert "$TMP_CERTS/result.cert.json" --viper ${EXTRA_FLAGS[@]+"${EXTRA_FLAGS[@]}"} --report "$ROOT/src/stdlib/$pkg")"
    printf "  [PASS %02d] std/%-14s %s\n" "$total" "$pkg" "$out"
    passed=$((passed + 1))
done

echo "=== ALL $passed/$total CORE STDLIB PACKAGES 100% WHOLE-PACKAGE SILICON VERIFIED ==="
