#!/usr/bin/env bash
# Immutable Multi-Gate Evaluation Oracle for Aion M38 (DO NOT MODIFY INSIDE EXPERIMENT LOOP)
# Usage:
#   ./eval/verify.sh              # Run full evaluation and print key=value summary
#   ./eval/verify.sh --milestone  # Exit 0 ONLY if all milestone gates pass

set -u

MILESTONE_ONLY=0
if [[ "${1:-}" == "--milestone" ]]; then
  MILESTONE_ONLY=1
fi

MAX_COMPILE_MS=420000
START_MS=$(python3 -c 'import time; print(int(time.time()*1000))')

PASSED=0
TOTAL=0
BUILD_OK=0
FFI_NS_PER_CALL="999.0"
TOK_PER_SEC="0.0"
LLM4_TOK_PER_SEC="0.0"
LLM_FULL_TOK_PER_SEC="0.0"
KV_DECODE_TOK_PER_SEC="0.0"
LLM_NS_TOK_PER_SEC="0.0"

# --- Gate 1: Build aionc ---
if [[ -f "./src/Makefile" ]]; then
  if make -C src build >/dev/null 2>&1 && [[ -x "./bin/aionc" ]]; then
    BUILD_OK=1
  fi
elif [[ -x "./bin/aionc" ]]; then
  BUILD_OK=1
fi

TMP_BIN_DIR="/tmp/aion_m7_bins"
mkdir -p "$TMP_BIN_DIR"

# --- Gate 2: M1+M2 Positive tests (pass_01..pass_05) ---
shopt -s nullglob
for t in eval/tests/pass_0[1-5]_*.ao; do
  TOTAL=$((TOTAL + 1))
  base=$(basename "$t" .ao)
  out_bin="$TMP_BIN_DIR/$base"
  if [[ "$BUILD_OK" -eq 1 ]]; then
    if [[ "$base" == *"extern_c_ffi"* ]]; then
      if ./bin/aionc build "$t" --c-src eval/tests/ffi_helper.c -o "$out_bin" >/dev/null 2>&1; then
        "$out_bin" >/dev/null 2>&1 || true
        FFI_NS_PER_CALL=$(python3 -c "import subprocess, time; t0=time.perf_counter_ns(); subprocess.run(['$out_bin'], check=True); t1=time.perf_counter_ns(); print(f'{(t1-t0)/1e6:.2f}')" 2>/dev/null || echo "999.0")
        if [[ "$FFI_NS_PER_CALL" != "999.0" ]]; then
          PASSED=$((PASSED + 1))
        fi
      fi
    else
      if ./bin/aionc run "$t" >/dev/null 2>&1 && ./bin/aionc build "$t" -o "$out_bin" >/dev/null 2>&1 && "$out_bin" >/dev/null 2>&1; then
        PASSED=$((PASSED + 1))
      fi
    fi
  fi
done

# --- Gate 3: M1 Negative tests (fail_01..fail_03) ---
for t in eval/tests/fail_0[1-3]_*.ao; do
  TOTAL=$((TOTAL + 1))
  if [[ "$BUILD_OK" -eq 1 ]]; then
    OUT=$(./bin/aionc check --json "$t" 2>&1 || true)
    if echo "$OUT" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert "error_code" in d and "span" in d and "message" in d' >/dev/null 2>&1; then
      PASSED=$((PASSED + 1))
    fi
  fi
done
shopt -u nullglob

# --- Gate 4: M2 MLIR emission + C FFI < 10 ns/call ---
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  MLIR_OUT=$(./bin/aionc emit-mlir eval/tests/pass_01_borrow_mut.ao 2>&1 || true)
  if echo "$MLIR_OUT" | grep -q "module {" && echo "$MLIR_OUT" | grep -q "func.func @main"; then
    PASSED=$((PASSED + 1))
  fi
fi

TOTAL=$((TOTAL + 1))
if python3 -c "import sys; sys.exit(0 if float('$FFI_NS_PER_CALL') < 10.0 else 1)" 2>/dev/null; then
  PASSED=$((PASSED + 1))
fi

# --- Parity helper ---
run_parity() {
  local ao_file="$1"
  local ref_script="$2"
  local ref_mode="$3"
  local extra_flag="${4:-}"
  local out_bin="$TMP_BIN_DIR/$(basename "$ao_file" .ao)"
  TOTAL=$((TOTAL + 1))
  if [[ "$BUILD_OK" -eq 1 ]] && ./bin/aionc build $extra_flag "$ao_file" -o "$out_bin" >/dev/null 2>&1; then
    local out_vals
    out_vals=$("$out_bin" 2>/dev/null || true)
    if [[ -n "$out_vals" ]] && echo "$out_vals" | python3 "$ref_script" "$ref_mode" >/dev/null 2>&1; then
      PASSED=$((PASSED + 1))
    fi
  fi
}

# --- Gates 5..9: M3 + M4 ---
run_parity eval/tests/pass_06_rmsnorm_kernel.ao eval/ref_m3.py rmsnorm
run_parity eval/tests/pass_07_autograd_rmsnorm.ao eval/ref_m3.py grad_rmsnorm
run_parity eval/tests/pass_08_adamw_step.ao eval/ref_m3.py adamw

TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  K_MLIR=$(./bin/aionc emit-mlir eval/tests/pass_06_rmsnorm_kernel.ao 2>&1 || true)
  if echo "$K_MLIR" | grep -q "func.func @rms_norm" && echo "$K_MLIR" | grep -Eq "(linalg\.|gpu\.)" && ! echo "$K_MLIR" | grep -q "warp_"; then
    PASSED=$((PASSED + 1))
  fi
fi

run_parity eval/tests/pass_09_qknorm_attn.ao eval/ref_m4.py qknorm_attn
run_parity eval/tests/pass_10_llm_train.ao eval/ref_m4.py llm_train

TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  A_MLIR=$(./bin/aionc emit-mlir eval/tests/pass_09_qknorm_attn.ao 2>&1 || true)
  if echo "$A_MLIR" | grep -q "func.func @qk_norm_attn" && echo "$A_MLIR" | grep -q "linalg\."; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 10..13: M5 Static Prover & Proof Certificates ---
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT=$(./bin/aionc check --json eval/tests/fail_04_contract_violation.ao 2>&1 || true)
  if echo "$OUT" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E301_CONTRACT_VIOLATION" and "span" in d' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT=$(./bin/aionc check --json eval/tests/fail_05_postcondition_false.ao 2>&1 || true)
  if echo "$OUT" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E302_POSTCONDITION_UNPROVEN" and d.get("counterexample", {}).get("x") == 0' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

CERT_FILE="$TMP_BIN_DIR/pass_11.cert.json"
rm -f "$CERT_FILE"
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] && ./bin/aionc check --emit-cert "$CERT_FILE" eval/tests/pass_11_static_proof_cert.ao >/dev/null 2>&1; then
  if python3 -c "import json; d=json.load(open('$CERT_FILE')); assert d.get('status') == 'proven' and 'file_hash' in d and len(d.get('obligations', [])) >= 1" >/dev/null 2>&1 \
     && ./bin/aionc verify-cert eval/tests/pass_11_static_proof_cert.ao "$CERT_FILE" >/dev/null 2>&1 \
     && ./bin/aionc build eval/tests/pass_11_static_proof_cert.ao -o "$TMP_BIN_DIR/pass_11" >/dev/null 2>&1 \
     && "$TMP_BIN_DIR/pass_11" >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$CERT_FILE" ]]; then
  TAMPERED="$TMP_BIN_DIR/pass_11_tampered.ao"
  sed 's/return x + 1/return x + 0/' eval/tests/pass_11_static_proof_cert.ao > "$TAMPERED"
  if ! ./bin/aionc verify-cert "$TAMPERED" "$CERT_FILE" >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 14..17: M6 Multi-Target Accelerators ---
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  A_MLIR=$(./bin/aionc emit-mlir eval/tests/pass_09_qknorm_attn.ao 2>&1 || true)
  if echo "$A_MLIR" | grep -q "func.func @qk_norm_attn" && echo "$A_MLIR" | grep -Eq "(linalg\.matmul|linalg\.generic)"; then
    PASSED=$((PASSED + 1))
  fi
fi

TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  MSL_OUT=$(./bin/aionc emit-metal eval/tests/pass_06_rmsnorm_kernel.ao 2>&1 || true)
  if echo "$MSL_OUT" | grep -q "#include <metal_stdlib>" && echo "$MSL_OUT" | grep -q "kernel void rms_norm" && echo "$MSL_OUT" | grep -q "threadgroup"; then
    PASSED=$((PASSED + 1))
  fi
fi

TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  ASC_OUT=$(./bin/aionc emit-mlir --target=ascend eval/tests/pass_06_rmsnorm_kernel.ao 2>&1 || true)
  if echo "$ASC_OUT" | grep -q "func.func @rms_norm" && echo "$ASC_OUT" | grep -q "hivm\.hir\." && ! echo "$ASC_OUT" | grep -q "warp_"; then
    PASSED=$((PASSED + 1))
  fi
fi

run_parity eval/tests/pass_12_matmul_blas.ao eval/ref_m6.py matmul64 --blas

# --- Gates 18..20: M7 BPE Tokenizer, Checkpoint IO, 2-Layer Transformer + tok/s ---
run_parity eval/tests/pass_13_bpe_tokenizer.ao eval/ref_m7.py bpe
run_parity eval/tests/pass_14_checkpoint_io.ao eval/ref_m7.py ckpt

TOTAL=$((TOTAL + 1))
LLM2_BIN="$TMP_BIN_DIR/pass_15_llm_2layer_ckpt_toks"
if [[ "$BUILD_OK" -eq 1 ]] && ./bin/aionc build --blas eval/tests/pass_15_llm_2layer_ckpt_toks.ao -o "$LLM2_BIN" >/dev/null 2>&1; then
  # Warm up Mach-O once, then time 5 steps * 8 tokens = 40 tokens
  OUT_L2=$("$LLM2_BIN" 2>/dev/null || true)
  TOK_PER_SEC=$(python3 -c "import subprocess, time; t0=time.perf_counter(); subprocess.run(['$LLM2_BIN'], stdout=subprocess.DEVNULL, check=True); dt=max(time.perf_counter()-t0, 1e-6); print(f'{40.0/dt:.1f}')" 2>/dev/null || echo "0.0")
  if [[ -n "$OUT_L2" ]] && echo "$OUT_L2" | python3 eval/ref_m7.py llm2 >/dev/null 2>&1 \
     && python3 -c "import sys; sys.exit(0 if float('$TOK_PER_SEC') >= 100.0 else 1)" 2>/dev/null; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 29..32: M8 Modular AD, bf16 Autocast, Rank-N Tensors ---
run_parity eval/tests/pass_16_grad_nested_pure.ao eval/ref_m8.py grad_nested
rm -f /tmp/aion_m8_bf16.bin
run_parity eval/tests/pass_17_bf16_autocast.ao eval/ref_m8.py bf16
run_parity eval/tests/pass_18_rank_n_indexing.ao eval/ref_m8.py rank_n

TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT=$(./bin/aionc check --json eval/tests/fail_06_rank_index_mismatch.ao 2>&1 || true)
  if echo "$OUT" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E206_RANK_MISMATCH" and d.get("span", {}).get("line") == 8' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 33..36: M9 safetensors IO, Token-Shard Loader, Generation, Token dtype check ---
# Leak-checked parity: stdout must match the oracle and stderr must report no RC leak.
run_parity_noleak() {
  local ao_file="$1"
  local ref_script="$2"
  local ref_mode="$3"
  local out_bin="$TMP_BIN_DIR/$(basename "$ao_file" .ao)"
  TOTAL=$((TOTAL + 1))
  if [[ "$BUILD_OK" -eq 1 ]] && ./bin/aionc build "$ao_file" -o "$out_bin" >/dev/null 2>&1; then
    local out_vals err_file="$TMP_BIN_DIR/$(basename "$ao_file" .ao).stderr"
    out_vals=$("$out_bin" 2>"$err_file" || true)
    if [[ -n "$out_vals" ]] && ! grep -q "leak" "$err_file" \
       && echo "$out_vals" | python3 "$ref_script" "$ref_mode" >/dev/null 2>&1; then
      PASSED=$((PASSED + 1))
    fi
  fi
}

rm -f /tmp/aion_m9_*.safetensors /tmp/aion_m9_shard_*.bin
python3 eval/ref_m9.py prep >/dev/null 2>&1 || true
run_parity_noleak eval/tests/pass_19_safetensors_io.ao eval/ref_m9.py st
run_parity_noleak eval/tests/pass_20_shard_loader.ao eval/ref_m9.py shard
run_parity_noleak eval/tests/pass_21_generate_topk.ao eval/ref_m9.py gen

TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT=$(./bin/aionc check --json eval/tests/fail_07_token_dtype_mismatch.ao 2>&1 || true)
  if echo "$OUT" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E207_DTYPE_MISMATCH" and d.get("span", {}).get("line") == 18' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 37..39: M10 Metal runtime dispatch, differentiable matmul_f32, 4-layer Transformer tok/s ratchet ---
# Probe for a Metal device once: GPU hosts must dispatch on the GPU, headless hosts must fall back cleanly.
METAL_DEV=0
PROBE_M="$TMP_BIN_DIR/metal_probe.m"
cat > "$PROBE_M" <<'PROBE'
#import <Metal/Metal.h>
#include <stdio.h>
int main(void) { @autoreleasepool { printf("%d\n", MTLCreateSystemDefaultDevice() != nil); } return 0; }
PROBE
if /usr/bin/clang -fobjc-arc "$PROBE_M" -framework Metal -framework Foundation -o "$TMP_BIN_DIR/metal_probe" >/dev/null 2>&1 \
   && [[ "$("$TMP_BIN_DIR/metal_probe" 2>/dev/null)" == "1" ]]; then
  METAL_DEV=1
fi

TOTAL=$((TOTAL + 1))
MTL_BIN="$TMP_BIN_DIR/pass_22_metal_dispatch"
rm -f "$MTL_BIN"
if [[ "$BUILD_OK" -eq 1 ]] && ./bin/aionc build --target=metal eval/tests/pass_22_metal_dispatch.ao -o "$MTL_BIN" >/dev/null 2>&1 \
   && otool -L "$MTL_BIN" 2>/dev/null | grep -q "Metal.framework"; then
  GPU_OUT=$("$MTL_BIN" 2>"$MTL_BIN.gpu.stderr" || true)
  CPU_OUT=$(AION_METAL_DISABLE=1 "$MTL_BIN" 2>"$MTL_BIN.cpu.stderr" || true)
  if [[ "$METAL_DEV" -eq 1 ]]; then
    WANT_LINE='^aion-metal: gpu dispatches=16$'
  else
    WANT_LINE='^aion-metal: cpu-fallback$'
  fi
  if [[ -n "$GPU_OUT" && -n "$CPU_OUT" ]] \
     && echo "$GPU_OUT" | python3 eval/ref_m10.py metal >/dev/null 2>&1 \
     && echo "$CPU_OUT" | python3 eval/ref_m10.py metal >/dev/null 2>&1 \
     && grep -Eq "$WANT_LINE" "$MTL_BIN.gpu.stderr" \
     && grep -Eq '^aion-metal: cpu-fallback$' "$MTL_BIN.cpu.stderr" \
     && ! grep -q "leak" "$MTL_BIN.gpu.stderr" && ! grep -q "leak" "$MTL_BIN.cpu.stderr"; then
    PASSED=$((PASSED + 1))
  fi
fi

# Leak-checked parity with an extra build flag.
run_parity_noleak_flag() {
  local ao_file="$1"
  local ref_script="$2"
  local ref_mode="$3"
  local extra_flag="$4"
  local out_bin="$TMP_BIN_DIR/$(basename "$ao_file" .ao)"
  TOTAL=$((TOTAL + 1))
  if [[ "$BUILD_OK" -eq 1 ]] && ./bin/aionc build $extra_flag "$ao_file" -o "$out_bin" >/dev/null 2>&1; then
    local out_vals err_file="$TMP_BIN_DIR/$(basename "$ao_file" .ao).stderr"
    out_vals=$("$out_bin" 2>"$err_file" || true)
    if [[ -n "$out_vals" ]] && ! grep -q "leak" "$err_file" \
       && echo "$out_vals" | python3 "$ref_script" "$ref_mode" >/dev/null 2>&1; then
      PASSED=$((PASSED + 1))
    fi
  fi
}

run_parity_noleak_flag eval/tests/pass_23_grad_matmul.ao eval/ref_m10.py gradmm --blas

# 4-layer Transformer: 6 forward losses + 5 grad_x steps of T=32 tokens; tok/s = 6*32 / wall time (2nd run).
TOTAL=$((TOTAL + 1))
LLM4_BIN="$TMP_BIN_DIR/pass_24_llm4_toks"
rm -f "$LLM4_BIN"
if [[ "$BUILD_OK" -eq 1 ]] && ./bin/aionc build --blas eval/tests/pass_24_llm4_toks.ao -o "$LLM4_BIN" >/dev/null 2>&1; then
  OUT_L4=$("$LLM4_BIN" 2>"$LLM4_BIN.stderr" || true)
  LLM4_TOK_PER_SEC=$(python3 -c "import subprocess, time; t0=time.perf_counter(); subprocess.run(['$LLM4_BIN'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True); dt=max(time.perf_counter()-t0, 1e-6); print(f'{192.0/dt:.1f}')" 2>/dev/null || echo "0.0")
  if [[ -n "$OUT_L4" ]] && ! grep -q "leak" "$LLM4_BIN.stderr" \
     && echo "$OUT_L4" | python3 eval/ref_m10.py llm4 >/dev/null 2>&1 \
     && python3 -c "import sys; sys.exit(0 if float('$LLM4_TOK_PER_SEC') >= 1000.0 else 1)" 2>/dev/null; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 40..43: M11 packages, dependency proof certificates, cross-package mut boundaries ---
# `import "pkg/mathx"` resolves relative to the importing file; a package is every .ao file in its dir.
# Callers trust a dependency's `--dep-cert` (hash-pinned) instead of re-proving it.
M11_DIR="$TMP_BIN_DIR/m11"
rm -rf "$M11_DIR"
mkdir -p "$M11_DIR"
PKG_CERT="$M11_DIR/mathx.cert.json"
MAIN_CERT="$M11_DIR/pass_25.cert.json"
M11_BIN="$M11_DIR/pass_25_import_cert"

TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc check --emit-cert "$PKG_CERT" eval/tests/pkg/mathx >/dev/null 2>&1 \
   && python3 eval/ref_m11.py pkgcert "$PKG_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert eval/tests/pkg/mathx "$PKG_CERT" >/dev/null 2>&1 \
   && ./bin/aionc check --dep-cert "$PKG_CERT" --emit-cert "$MAIN_CERT" eval/tests/pass_25_import_cert.ao >/dev/null 2>&1 \
   && python3 eval/ref_m11.py maincert "$MAIN_CERT" "$PKG_CERT" >/dev/null 2>&1 \
   && ./bin/aionc build --dep-cert "$PKG_CERT" eval/tests/pass_25_import_cert.ao -o "$M11_BIN" >/dev/null 2>&1; then
  M11_OUT=$("$M11_BIN" 2>"$M11_BIN.stderr")
  M11_RC=$?
  if [[ "$M11_RC" -eq 0 && -n "$M11_OUT" ]] && ! grep -q "leak" "$M11_BIN.stderr" \
     && echo "$M11_OUT" | python3 eval/ref_m11.py imports >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Missing dep cert -> E306 at the import line; relocated copy still verifies; edited dependency -> E303.
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$PKG_CERT" ]]; then
  OUT_MISS=$(./bin/aionc check --json eval/tests/pass_25_import_cert.ao 2>&1 || true)
  mkdir -p "$M11_DIR/copy" "$M11_DIR/stale"
  cp eval/tests/pass_25_import_cert.ao "$M11_DIR/copy/" && cp -R eval/tests/pkg "$M11_DIR/copy/"
  cp eval/tests/pass_25_import_cert.ao "$M11_DIR/stale/" && cp -R eval/tests/pkg "$M11_DIR/stale/"
  sed 's/return x + 1/return x + 2/' eval/tests/pkg/mathx/bounds.ao > "$M11_DIR/stale/pkg/mathx/bounds.ao"
  OUT_STALE=$(./bin/aionc check --json --dep-cert "$PKG_CERT" "$M11_DIR/stale/pass_25_import_cert.ao" 2>&1 || true)
  if echo "$OUT_MISS" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E306_DEP_CERT_MISSING" and d.get("span", {}).get("line") == 3' >/dev/null 2>&1 \
     && ! ./bin/aionc build eval/tests/pass_25_import_cert.ao -o "$M11_DIR/nocert" >/dev/null 2>&1 \
     && ./bin/aionc check --dep-cert "$PKG_CERT" "$M11_DIR/copy/pass_25_import_cert.ao" >/dev/null 2>&1 \
     && ./bin/aionc verify-cert "$M11_DIR/copy/pkg/mathx" "$PKG_CERT" >/dev/null 2>&1 \
     && echo "$OUT_STALE" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E303_CERT_STALE"' >/dev/null 2>&1 \
     && ! ./bin/aionc verify-cert "$M11_DIR/stale/pkg/mathx" "$PKG_CERT" >/dev/null 2>&1 \
     && ! ./bin/aionc build --dep-cert "$PKG_CERT" "$M11_DIR/stale/pass_25_import_cert.ao" -o "$M11_DIR/stalebin" >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Caller-side proof against the imported (certified) `requires`.
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$PKG_CERT" ]]; then
  OUT=$(./bin/aionc check --json --dep-cert "$PKG_CERT" eval/tests/fail_08_cross_pkg_contract.ao 2>&1 || true)
  if echo "$OUT" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E301_CONTRACT_VIOLATION" and d.get("span", {}).get("line") == 7' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gno #6495/#6580 explicit state boundary: cross-package `mut` must be explicit and backed by a mutable binding.
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$PKG_CERT" ]]; then
  OUT9=$(./bin/aionc check --json --dep-cert "$PKG_CERT" eval/tests/fail_09_mut_boundary.ao 2>&1 || true)
  OUT10=$(./bin/aionc check --json --dep-cert "$PKG_CERT" eval/tests/fail_10_mut_escalation.ao 2>&1 || true)
  if echo "$OUT9" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E104_MUT_BOUNDARY" and d.get("span", {}).get("line") == 9' >/dev/null 2>&1 \
     && echo "$OUT10" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E104_MUT_BOUNDARY" and d.get("span", {}).get("line") == 8' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 44..47: M12 Python-to-Aion Porting Harness (`aionc port-eval`) & Certified `std/ml` ---
M12_DIR="$TMP_BIN_DIR/m12"
rm -rf "$M12_DIR"
mkdir -p "$M12_DIR"
ML_CERT="$M12_DIR/ml.cert.json"
E2E_CERT="$M12_DIR/pass_28.cert.json"

# Gate 44: certify src/stdlib/ml + port-eval cosine LR warmup & RoPE (tol=1e-5, 80 floats, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -d "src/stdlib/ml" ]] \
   && ./bin/aionc check --emit-cert "$ML_CERT" src/stdlib/ml >/dev/null 2>&1 \
   && python3 eval/ref_m12.py mlcert "$ML_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert src/stdlib/ml "$ML_CERT" >/dev/null 2>&1; then
  PORT44=$(./bin/aionc port-eval --json --tol 1e-5 --dep-cert "$ML_CERT" eval/tests/pass_26_port_sched_rope.ao eval/ref_m12.py --py-arg sched_rope 2>/dev/null)
  PORT44_RC=$?
  if [[ "$PORT44_RC" -eq 0 ]] && echo "$PORT44" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("status")=="pass" and d.get("count")==80 and d.get("rc_leaks")==0 and float(d.get("max_abs_diff", 1.0)) <= 1e-5' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 45: port-eval length-bucketed batching & top-k sampling (exact tol=0, 28 ints, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$ML_CERT" ]]; then
  PORT45=$(./bin/aionc port-eval --json --tol 0 --dep-cert "$ML_CERT" eval/tests/pass_27_port_batch_sample.ao eval/ref_m12.py --py-arg batch_sample 2>/dev/null)
  PORT45_RC=$?
  if [[ "$PORT45_RC" -eq 0 ]] && echo "$PORT45" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("status")=="pass" and d.get("count")==28 and d.get("rc_leaks")==0 and float(d.get("max_abs_diff", 1.0)) == 0.0' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 46: negative differential gate — port-eval must detect E401_PORT_MISMATCH at index 2
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  PORT46=$(./bin/aionc port-eval --json --tol 1e-5 eval/tests/fail_11_port_mismatch.ao eval/ref_m12.py --py-arg mismatch_ref 2>&1)
  PORT46_RC=$?
  if [[ "$PORT46_RC" -ne 0 ]] && echo "$PORT46" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("status")=="fail" and d.get("error_code")=="E401_PORT_MISMATCH" and d.get("mismatch_index")==2 and float(d.get("max_abs_diff", 0.0)) > 0.05' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 47: E2E Transformer loop using certified std/ml + differentiable cos/sin grad_x + port-eval
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$ML_CERT" ]] \
   && ./bin/aionc check --dep-cert "$ML_CERT" --emit-cert "$E2E_CERT" eval/tests/pass_28_ml_stdlib_e2e.ao >/dev/null 2>&1 \
   && python3 eval/ref_m12.py e2ecert "$E2E_CERT" "$ML_CERT" >/dev/null 2>&1; then
  PORT47=$(./bin/aionc port-eval --json --tol 1e-4 --dep-cert "$ML_CERT" eval/tests/pass_28_ml_stdlib_e2e.ao eval/ref_m12.py --py-arg ml_e2e 2>/dev/null)
  PORT47_RC=$?
  if [[ "$PORT47_RC" -eq 0 ]] && echo "$PORT47" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("status")=="pass" and d.get("count")==26 and d.get("rc_leaks")==0 and float(d.get("max_abs_diff", 1.0)) <= 1e-4' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 48..51: M13 Full Transformer-Class Transformer Stack (`packages/nn`) & Single-Pass `value_and_grads` ---
M13_DIR="$TMP_BIN_DIR/m13"
rm -rf "$M13_DIR" /tmp/aion_m13_shard.bin /tmp/aion_m13_ckpt.safetensors
mkdir -p "$M13_DIR"
NN_CERT="$M13_DIR/nn.cert.json"
TRAIN_CERT="$M13_DIR/pass_30.cert.json"

# Gate 48: certify packages/nn + 7-weight single-pass value_and_grads parity on causal GQA + SwiGLU
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -d "packages/nn" ]] \
   && ./bin/aionc check --emit-cert "$NN_CERT" packages/nn >/dev/null 2>&1 \
   && python3 eval/ref_m13.py nncert "$NN_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert packages/nn "$NN_CERT" >/dev/null 2>&1; then
  PORT48=$(./bin/aionc port-eval --json --blas --tol 1e-4 --dep-cert "$NN_CERT" eval/tests/pass_29_nn_gqa_swiglu_vjp.ao eval/ref_m13.py --py-arg gqa_swiglu_vjp 2>/dev/null)
  PORT48_RC=$?
  if [[ "$PORT48_RC" -eq 0 ]] && echo "$PORT48" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("status")=="pass" and d.get("count")==481 and d.get("rc_leaks")==0 and float(d.get("max_abs_diff", 1.0)) <= 1e-4' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 49: negative AD safety gates on value_and_grads (E300_AD_TARGET + E102_MUT_ALIAS)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT12=$(./bin/aionc check --json eval/tests/fail_12_vjp_bad_target.ao 2>&1 || true)
  OUT13=$(./bin/aionc check --json eval/tests/fail_13_vjp_alias_grad.ao 2>&1 || true)
  if echo "$OUT12" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E300_AD_TARGET" and d.get("span", {}).get("line") == 11' >/dev/null 2>&1 \
     && echo "$OUT13" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E102_MUT_ALIAS" and d.get("span", {}).get("line") == 14' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 50: full Transformer E2E training (u16 shard + std/ml cosine LR + packages/nn GQA/SwiGLU + value_and_grads + clip + AdamW + bf16 safetensors + top-k gen)
TOTAL=$((TOTAL + 1))
python3 eval/ref_m13.py prep >/dev/null 2>&1 || true
if [[ "$BUILD_OK" -eq 1 && -f "$ML_CERT" && -f "$NN_CERT" ]] \
   && ./bin/aionc check --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" --emit-cert "$TRAIN_CERT" eval/tests/pass_30_nn_full_train_gen.ao >/dev/null 2>&1 \
   && python3 eval/ref_m13.py traincert "$TRAIN_CERT" "$ML_CERT" "$NN_CERT" >/dev/null 2>&1; then
  PORT50=$(./bin/aionc port-eval --json --blas --tol 1e-3 --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" eval/tests/pass_30_nn_full_train_gen.ao eval/ref_m13.py --py-arg train_gen 2>/dev/null)
  PORT50_RC=$?
  if [[ "$PORT50_RC" -eq 0 ]] && echo "$PORT50" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("status")=="pass" and d.get("count")==13 and d.get("rc_leaks")==0 and float(d.get("max_abs_diff", 1.0)) <= 1e-3' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 51: 2-layer full Transformer throughput ratchet (T=32, D=32, H_q=4, H_kv=2, FF=64, 5 steps = 160 tokens, >= 1500 tok/s)
TOTAL=$((TOTAL + 1))
LLM_FULL_BIN="$M13_DIR/pass_31_nn_full_bench"
if [[ "$BUILD_OK" -eq 1 && -f "$ML_CERT" && -f "$NN_CERT" ]] \
   && ./bin/aionc build --blas --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" eval/tests/pass_31_nn_full_bench.ao -o "$LLM_FULL_BIN" >/dev/null 2>&1; then
  OUT_LF=$("$LLM_FULL_BIN" 2>"$LLM_FULL_BIN.stderr" || true)
  LLM_FULL_TOK_PER_SEC=$(python3 -c "import subprocess, time; t0=time.perf_counter(); subprocess.run(['$LLM_FULL_BIN'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True); dt=max(time.perf_counter()-t0, 1e-6); print(f'{160.0/dt:.1f}')" 2>/dev/null || echo "0.0")
  if [[ -n "$OUT_LF" ]] && ! grep -q "leak" "$LLM_FULL_BIN.stderr" \
     && echo "$OUT_LF" | python3 eval/ref_m13.py bench >/dev/null 2>&1 \
     && python3 -c "import sys; sys.exit(0 if float('$LLM_FULL_TOK_PER_SEC') >= 1500.0 else 1)" 2>/dev/null; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 52..54: M14 O(T) KV-Cache Decode, Micro-Batch Grad Accumulation & Corpus Train/Val ---
M14_DIR="$TMP_BIN_DIR/m14"
rm -rf "$M14_DIR" /tmp/aion_m14_train.bin /tmp/aion_m14_val.bin /tmp/aion_m14_ckpt.safetensors
mkdir -p "$M14_DIR"
M14_CERT="$M14_DIR/pass_33.cert.json"

# Gate 52: KV-cache incremental step parity + 4 micro-batch grad_accum parity (tol=1e-4, 25 floats)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$NN_CERT" ]]; then
  PORT52=$(./bin/aionc port-eval --json --blas --tol 1e-4 --dep-cert "$NN_CERT" eval/tests/pass_32_kv_and_accum.ao eval/ref_m14.py --py-arg kv_accum 2>/dev/null)
  PORT52_RC=$?
  if [[ "$PORT52_RC" -eq 0 ]] && echo "$PORT52" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("status")=="pass" and d.get("count")==25 and d.get("rc_leaks")==0 and float(d.get("max_abs_diff", 1.0)) <= 1e-4' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 53: certified std/ml BPE + multi-batch train/val drop + bf16 reload + KV-cached generation
TOTAL=$((TOTAL + 1))
python3 eval/ref_m14.py prep >/dev/null 2>&1 || true
if [[ "$BUILD_OK" -eq 1 && -f "$ML_CERT" && -f "$NN_CERT" ]] \
   && ./bin/aionc check --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" --emit-cert "$M14_CERT" eval/tests/pass_33_corpus_train_val_kvgen.ao >/dev/null 2>&1 \
   && python3 eval/ref_m14.py m14cert "$M14_CERT" "$ML_CERT" "$NN_CERT" >/dev/null 2>&1; then
  PORT53=$(./bin/aionc port-eval --json --blas --tol 1e-3 --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" eval/tests/pass_33_corpus_train_val_kvgen.ao eval/ref_m14.py --py-arg corpus_e2e 2>/dev/null)
  PORT53_RC=$?
  if [[ "$PORT53_RC" -eq 0 ]] && echo "$PORT53" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("status")=="pass" and d.get("count")==22 and d.get("rc_leaks")==0 and float(d.get("max_abs_diff", 1.0)) <= 1e-3' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 54: 2-layer Transformer O(T) KV-cache decode benchmark (64 tokens, >= 4000 tok/s, exact parity)
TOTAL=$((TOTAL + 1))
KV_BIN="$M14_DIR/pass_34_kv_decode_bench"
if [[ "$BUILD_OK" -eq 1 && -f "$NN_CERT" ]] \
   && ./bin/aionc build --blas --dep-cert "$NN_CERT" eval/tests/pass_34_kv_decode_bench.ao -o "$KV_BIN" >/dev/null 2>&1; then
  OUT_KV=$("$KV_BIN" 2>"$KV_BIN.stderr" || true)
  KV_DECODE_TOK_PER_SEC=$(python3 -c "import subprocess, time; t0=time.perf_counter(); subprocess.run(['$KV_BIN'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True); dt=max(time.perf_counter()-t0, 1e-6); print(f'{64.0/dt:.1f}')" 2>/dev/null || echo "0.0")
  if [[ -n "$OUT_KV" ]] && ! grep -q "leak" "$KV_BIN.stderr" \
     && echo "$OUT_KV" | python3 eval/ref_m14.py kv_bench >/dev/null 2>&1 \
     && python3 -c "import sys; sys.exit(0 if float('$KV_DECODE_TOK_PER_SEC') >= 4000.0 else 1)" 2>/dev/null; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 55..57: M15 Metal GPU GEMM, Tree-Sum Reductions & Multi-Target SwiGLU @kernel ---
M15_DIR="$TMP_BIN_DIR/m15"
rm -rf "$M15_DIR"
mkdir -p "$M15_DIR"

# Gate 55: Metal tree-sum reduction MSL codegen + real GPU execution parity
TOTAL=$((TOTAL + 1))
M15_TREE_BIN="$M15_DIR/pass_35_metal_tree_reduce"
if [[ "$BUILD_OK" -eq 1 ]]; then
  TREE_MSL=$(./bin/aionc emit-metal eval/tests/pass_06_rmsnorm_kernel.ao 2>&1 || true)
  if echo "$TREE_MSL" | grep -q "threadgroup float _aion_red" \
     && echo "$TREE_MSL" | grep -q "_s >>= 1" \
     && ./bin/aionc build --target=metal eval/tests/pass_35_metal_tree_reduce.ao -o "$M15_TREE_BIN" >/dev/null 2>&1; then
    T_GPU=$("$M15_TREE_BIN" 2>"$M15_TREE_BIN.gpu.stderr" || true)
    T_CPU=$(AION_METAL_DISABLE=1 "$M15_TREE_BIN" 2>"$M15_TREE_BIN.cpu.stderr" || true)
    if [[ "$METAL_DEV" -eq 1 ]]; then
      WANT_T='^aion-metal: gpu dispatches=4$'
    else
      WANT_T='^aion-metal: cpu-fallback$'
    fi
    if [[ -n "$T_GPU" && -n "$T_CPU" ]] \
       && echo "$T_GPU" | python3 eval/ref_m15.py tree_rmsnorm >/dev/null 2>&1 \
       && echo "$T_CPU" | python3 eval/ref_m15.py tree_rmsnorm >/dev/null 2>&1 \
       && grep -Eq "$WANT_T" "$M15_TREE_BIN.gpu.stderr" \
       && grep -Eq '^aion-metal: cpu-fallback$' "$M15_TREE_BIN.cpu.stderr" \
       && ! grep -q "leak" "$M15_TREE_BIN.gpu.stderr" && ! grep -q "leak" "$M15_TREE_BIN.cpu.stderr"; then
      PASSED=$((PASSED + 1))
    fi
  fi
fi

# Gate 56: Metal GPU GEMM forward+backward for full packages/nn block training (value_and_grads)
TOTAL=$((TOTAL + 1))
M15_NN_BIN="$M15_DIR/pass_36_metal_gemm_nn"
if [[ "$BUILD_OK" -eq 1 && -f "$NN_CERT" ]] \
   && ./bin/aionc build --target=metal --dep-cert "$NN_CERT" eval/tests/pass_36_metal_gemm_nn.ao -o "$M15_NN_BIN" >/dev/null 2>&1; then
  L_GPU=$("$M15_NN_BIN" 2>"$M15_NN_BIN.gpu.stderr" || true)
  L_CPU=$(AION_METAL_DISABLE=1 "$M15_NN_BIN" 2>"$M15_NN_BIN.cpu.stderr" || true)
  GEMM_OK=0
  if [[ "$METAL_DEV" -eq 1 ]]; then
    if python3 -c "import re; s=open('$M15_NN_BIN.gpu.stderr').read(); m=re.search(r'aion-metal: gpu dispatches=\d+ gemms=(\d+)', s); assert m and int(m.group(1)) >= 60" >/dev/null 2>&1; then
      GEMM_OK=1
    fi
  else
    if grep -Eq '^aion-metal: cpu-fallback$' "$M15_NN_BIN.gpu.stderr"; then
      GEMM_OK=1
    fi
  fi
  if [[ "$GEMM_OK" -eq 1 && -n "$L_GPU" && -n "$L_CPU" ]] \
     && echo "$L_GPU" | python3 eval/ref_m15.py metal_nn >/dev/null 2>&1 \
     && echo "$L_CPU" | python3 eval/ref_m15.py metal_nn >/dev/null 2>&1 \
     && grep -Eq '^aion-metal: cpu-fallback$' "$M15_NN_BIN.cpu.stderr" \
     && ! grep -q "leak" "$M15_NN_BIN.gpu.stderr" && ! grep -q "leak" "$M15_NN_BIN.cpu.stderr"; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 57: Single-source @kernel SwiGLU -> MLIR linalg.generic + Metal MSL + Ascend HIVM + GPU exec
TOTAL=$((TOTAL + 1))
M15_SWIGLU_BIN="$M15_DIR/pass_37_swiglu_multitarget"
if [[ "$BUILD_OK" -eq 1 ]]; then
  SW_MLIR=$(./bin/aionc emit-mlir eval/tests/pass_37_swiglu_multitarget.ao 2>&1 || true)
  SW_MSL=$(./bin/aionc emit-metal eval/tests/pass_37_swiglu_multitarget.ao 2>&1 || true)
  SW_ASC=$(./bin/aionc emit-mlir --target=ascend eval/tests/pass_37_swiglu_multitarget.ao 2>&1 || true)
  if echo "$SW_MLIR" | grep -q "func.func @swiglu_kernel" && echo "$SW_MLIR" | grep -q "linalg\.generic" && echo "$SW_MLIR" | grep -q "math\.exp" \
     && echo "$SW_MSL" | grep -q "kernel void swiglu_kernel" && echo "$SW_MSL" | grep -q "threadgroup" \
     && echo "$SW_ASC" | grep -q "func.func @swiglu_kernel" && echo "$SW_ASC" | grep -q "hivm\.hir\.vexp" && echo "$SW_ASC" | grep -q "hivm\.hir\.vdiv" && echo "$SW_ASC" | grep -q "hivm\.hir\.vmul" && echo "$SW_ASC" | grep -q "hivm\.hir\.store" \
     && ./bin/aionc build --target=metal eval/tests/pass_37_swiglu_multitarget.ao -o "$M15_SWIGLU_BIN" >/dev/null 2>&1; then
    S_GPU=$("$M15_SWIGLU_BIN" 2>"$M15_SWIGLU_BIN.gpu.stderr" || true)
    S_CPU=$(AION_METAL_DISABLE=1 "$M15_SWIGLU_BIN" 2>"$M15_SWIGLU_BIN.cpu.stderr" || true)
    if [[ -n "$S_GPU" && -n "$S_CPU" ]] \
       && echo "$S_GPU" | python3 eval/ref_m15.py swiglu >/dev/null 2>&1 \
       && echo "$S_CPU" | python3 eval/ref_m15.py swiglu >/dev/null 2>&1 \
       && ! grep -q "leak" "$M15_SWIGLU_BIN.gpu.stderr" && ! grep -q "leak" "$M15_SWIGLU_BIN.cpu.stderr"; then
      PASSED=$((PASSED + 1))
    fi
  fi
fi

# --- Gates 58..60: M16 Deeper Inline Proofs (Loop Invariants, Path-Sensitive If, Relational Contracts) ---
M16_DIR="$TMP_BIN_DIR/m16"
rm -rf "$M16_DIR"
mkdir -p "$M16_DIR"

# Gate 58: loop invariant inductive proof + cert + E308 negative gate
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc check --emit-cert "$M16_DIR/inv.cert.json" eval/tests/pass_38_loop_invariant_proof.ao >/dev/null 2>&1 \
   && python3 eval/ref_m16.py invcert "$M16_DIR/inv.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert eval/tests/pass_38_loop_invariant_proof.ao "$M16_DIR/inv.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build eval/tests/pass_38_loop_invariant_proof.ao -o "$M16_DIR/pass_38" >/dev/null 2>&1 \
   && "$M16_DIR/pass_38" 2>"$M16_DIR/pass_38.stderr" && ! grep -q "leak" "$M16_DIR/pass_38.stderr"; then
  OUT14=$(./bin/aionc check --json eval/tests/fail_14_invariant_broken.ao 2>&1 || true)
  if echo "$OUT14" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E308_INVARIANT_UNPROVEN" and d.get("span", {}).get("line") == 11' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 59: path-sensitive `if` proof (clamp, abs_i64, max_i64) + cert + native exec
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc check --emit-cert "$M16_DIR/path.cert.json" eval/tests/pass_39_path_sensitive_proofs.ao >/dev/null 2>&1 \
   && python3 eval/ref_m16.py pathcert "$M16_DIR/path.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert eval/tests/pass_39_path_sensitive_proofs.ao "$M16_DIR/path.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build eval/tests/pass_39_path_sensitive_proofs.ao -o "$M16_DIR/pass_39" >/dev/null 2>&1 \
   && "$M16_DIR/pass_39" 2>"$M16_DIR/pass_39.stderr" && ! grep -q "leak" "$M16_DIR/pass_39.stderr"; then
  PASSED=$((PASSED + 1))
fi

# Gate 60: relational linear contracts + cert + E301 negative gate
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc check --emit-cert "$M16_DIR/rel.cert.json" eval/tests/pass_40_relational_contracts.ao >/dev/null 2>&1 \
   && python3 eval/ref_m16.py relcert "$M16_DIR/rel.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert eval/tests/pass_40_relational_contracts.ao "$M16_DIR/rel.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build eval/tests/pass_40_relational_contracts.ao -o "$M16_DIR/pass_40" >/dev/null 2>&1 \
   && "$M16_DIR/pass_40" 2>"$M16_DIR/pass_40.stderr" && ! grep -q "leak" "$M16_DIR/pass_40.stderr"; then
  OUT15=$(./bin/aionc check --json eval/tests/fail_15_relational_violation.ao 2>&1 || true)
  if echo "$OUT15" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E301_CONTRACT_VIOLATION" and d.get("span", {}).get("line") == 12' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 61..63: M17 North Star Finale (4-Layer Transformer E2E, All-Targets, Certified Stdlib Audit) ---
M17_DIR="$TMP_BIN_DIR/m17"
rm -rf "$M17_DIR" /tmp/aion_m17_train.bin /tmp/aion_m17_val.bin /tmp/aion_m17_llm4.safetensors
mkdir -p "$M17_DIR"
NS_CERT="$M17_DIR/pass_41.cert.json"

# Gate 61: Full 4-layer Transformer LM E2E (39-param value_and_grads + train/val drop + bf16 safetensors + 4-layer KV gen + cert + tok/s)
TOTAL=$((TOTAL + 1))
python3 eval/ref_m17.py prep >/dev/null 2>&1 || true
NS_BIN="$M17_DIR/pass_41_north_star_llm4_e2e"
if [[ "$BUILD_OK" -eq 1 && -f "$ML_CERT" && -f "$NN_CERT" ]] \
   && ./bin/aionc check --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" --emit-cert "$NS_CERT" eval/tests/pass_41_north_star_llm4_e2e.ao >/dev/null 2>&1 \
   && python3 eval/ref_m17.py nscert "$NS_CERT" "$ML_CERT" "$NN_CERT" >/dev/null 2>&1 \
   && ./bin/aionc build --blas --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" eval/tests/pass_41_north_star_llm4_e2e.ao -o "$NS_BIN" >/dev/null 2>&1; then
  NS_OUT=$("$NS_BIN" 2>"$NS_BIN.stderr" || true)
  LLM_NS_TOK_PER_SEC=$(python3 -c "import subprocess, time; t0=time.perf_counter(); subprocess.run(['$NS_BIN'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=True); dt=max(time.perf_counter()-t0, 1e-6); print(f'{240.0/dt:.1f}')" 2>/dev/null || echo "0.0")
  if [[ -n "$NS_OUT" ]] && ! grep -q "leak" "$NS_BIN.stderr" \
     && echo "$NS_OUT" | python3 eval/ref_m17.py northstar >/dev/null 2>&1 \
     && python3 -c "import sys; sys.exit(0 if float('$LLM_NS_TOK_PER_SEC') >= 2000.0 else 1)" 2>/dev/null; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 62: Single-source multi-target Transformer kernels (MLIR + Metal tree-sum + Ascend HIVM + Metal GPU GEMM)
TOTAL=$((TOTAL + 1))
AT_BIN="$M17_DIR/pass_42_nn_all_targets"
if [[ "$BUILD_OK" -eq 1 && -f "$NN_CERT" ]]; then
  AT_MLIR=$(./bin/aionc emit-mlir --dep-cert "$NN_CERT" eval/tests/pass_42_nn_all_targets.ao 2>&1 || true)
  AT_MSL=$(./bin/aionc emit-metal --dep-cert "$NN_CERT" eval/tests/pass_42_nn_all_targets.ao 2>&1 || true)
  AT_ASC=$(./bin/aionc emit-mlir --target=ascend --dep-cert "$NN_CERT" eval/tests/pass_42_nn_all_targets.ao 2>&1 || true)
  if echo "$AT_MLIR" | grep -q "linalg\.generic" && echo "$AT_MLIR" | grep -q "math\.rsqrt" && echo "$AT_MLIR" | grep -q "math\.exp" \
     && echo "$AT_MSL" | grep -q "kernel void rms_norm_k" && echo "$AT_MSL" | grep -q "_s >>= 1" && echo "$AT_MSL" | grep -q "kernel void swiglu_k" \
     && echo "$AT_ASC" | grep -q "hivm\.hir\.vreduce" && echo "$AT_ASC" | grep -q "hivm\.hir\.vexp" && echo "$AT_ASC" | grep -q "hivm\.hir\.store" \
     && ./bin/aionc build --target=metal --dep-cert "$NN_CERT" eval/tests/pass_42_nn_all_targets.ao -o "$AT_BIN" >/dev/null 2>&1; then
    AT_GPU=$("$AT_BIN" 2>"$AT_BIN.gpu.stderr" || true)
    AT_CPU=$(AION_METAL_DISABLE=1 "$AT_BIN" 2>"$AT_BIN.cpu.stderr" || true)
    if [[ -n "$AT_GPU" && -n "$AT_CPU" ]] \
       && echo "$AT_GPU" | python3 eval/ref_m17.py alltargets >/dev/null 2>&1 \
       && echo "$AT_CPU" | python3 eval/ref_m17.py alltargets >/dev/null 2>&1 \
       && ! grep -q "leak" "$AT_BIN.gpu.stderr" && ! grep -q "leak" "$AT_BIN.cpu.stderr"; then
      PASSED=$((PASSED + 1))
    fi
  fi
fi

# Gate 63: Certified std/ml + packages/nn relational certs + full port-eval differential audit
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$ML_CERT" && -f "$NN_CERT" ]] \
   && python3 eval/ref_m17.py stdlibcerts "$ML_CERT" "$NN_CERT" >/dev/null 2>&1; then
  PORT63=$(./bin/aionc port-eval --json --blas --tol 1e-4 --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" eval/tests/pass_43_stdlib_audit.ao eval/ref_m17.py --py-arg audit 2>/dev/null)
  PORT63_RC=$?
  if [[ "$PORT63_RC" -eq 0 ]] && echo "$PORT63" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("status")=="pass" and d.get("count")==27 and d.get("rc_leaks")==0 and float(d.get("max_abs_diff", 1.0)) <= 1e-4' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 64..66: M18 Aion v0.2 Go/Gno-Evolved Syntax, `struct` Types & `aionc emit-gno` (`gnoprove`) ---
M18_DIR="$TMP_BIN_DIR/m18"
rm -rf "$M18_DIR"
mkdir -p "$M18_DIR"

# Gate 64: v0.2 Go/Gno-evolved syntax + cert + native exec (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc check --emit-cert "$M18_DIR/v2.cert.json" eval/tests/pass_44_v2_gno_syntax.ao >/dev/null 2>&1 \
   && python3 eval/ref_m18.py v2cert "$M18_DIR/v2.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert eval/tests/pass_44_v2_gno_syntax.ao "$M18_DIR/v2.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build eval/tests/pass_44_v2_gno_syntax.ao -o "$M18_DIR/pass_44" >/dev/null 2>&1; then
  V2_OUT=$("$M18_DIR/pass_44" 2>"$M18_DIR/pass_44.stderr" || true)
  if [[ -n "$V2_OUT" ]] && ! grep -q "leak" "$M18_DIR/pass_44.stderr" \
     && echo "$V2_OUT" | python3 eval/ref_m18.py v2syntax >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 65: struct types, mut field persistence, struct field proofs + E103/E102 negative gates
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc check --emit-cert "$M18_DIR/vault.cert.json" eval/tests/pass_45_struct_vault.ao >/dev/null 2>&1 \
   && python3 eval/ref_m18.py vaultcert "$M18_DIR/vault.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert eval/tests/pass_45_struct_vault.ao "$M18_DIR/vault.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build eval/tests/pass_45_struct_vault.ao -o "$M18_DIR/pass_45" >/dev/null 2>&1; then
  VAULT_OUT=$("$M18_DIR/pass_45" 2>"$M18_DIR/pass_45.stderr" || true)
  OUT16=$(./bin/aionc check --json eval/tests/fail_16_struct_immut_field.ao 2>&1 || true)
  OUT17=$(./bin/aionc check --json eval/tests/fail_17_struct_mut_alias.ao 2>&1 || true)
  if [[ -n "$VAULT_OUT" ]] && ! grep -q "leak" "$M18_DIR/pass_45.stderr" \
     && echo "$VAULT_OUT" | python3 eval/ref_m18.py vault >/dev/null 2>&1 \
     && echo "$OUT16" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E103_IMMUTABLE_MUT" and d.get("span", {}).get("line") == 10' >/dev/null 2>&1 \
     && echo "$OUT17" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E102_MUT_ALIAS" and d.get("span", {}).get("line") == 17' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 66: `aionc emit-gno` produces gofmt-valid Go/Gno with gnoprove owns/reads/requires/ensures/invariant
TOTAL=$((TOTAL + 1))
GOFMT=$(command -v gofmt 2>/dev/null || echo /usr/local/go/bin/gofmt)
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc emit-gno eval/tests/pass_45_struct_vault.ao > "$M18_DIR/vault.gno" 2>/dev/null \
   && ./bin/aionc emit-gno eval/tests/pass_44_v2_gno_syntax.ao > "$M18_DIR/v2.gno" 2>/dev/null \
   && "$GOFMT" "$M18_DIR/vault.gno" >/dev/null 2>&1 \
   && "$GOFMT" "$M18_DIR/v2.gno" >/dev/null 2>&1 \
   && python3 eval/ref_m18.py emitgno_vault "$M18_DIR/vault.gno" >/dev/null 2>&1 \
   && python3 eval/ref_m18.py emitgno_v2 "$M18_DIR/v2.gno" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 67..69: M19 CLI Args, Byte/Text IO & Real Pure-Aion LLM App (`apps/aion-llm`) ---
M19_DIR="$TMP_BIN_DIR/m19"
rm -rf "$M19_DIR"
mkdir -p "$M19_DIR"

# Gate 67: CLI args (`args_len`/`args_get`), `str_eq`, byte file IO & print builtins (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_46_cli_io.ao -o "$M19_DIR/pass_46" >/dev/null 2>&1; then
  CLI_OUT=$("$M19_DIR/pass_46" train apps/aion-llm/data/tiny.txt 2>"$M19_DIR/pass_46.stderr" || true)
  if [[ -n "$CLI_OUT" ]] && ! grep -q "leak" "$M19_DIR/pass_46.stderr" \
     && echo "$CLI_OUT" | python3 eval/ref_m19.py cli_io apps/aion-llm/data/tiny.txt >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 68: `apps/aion-llm` proven cert + train on real English text + BF16 safetensors (0 leaks)
TOTAL=$((TOTAL + 1))
M19_TRAIN_OK=0
if [[ "$BUILD_OK" -eq 1 && -f "$ML_CERT" && -f "$NN_CERT" && -f apps/aion-llm/main.ao ]] \
   && ./bin/aionc check --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" --emit-cert "$M19_DIR/llm.cert.json" apps/aion-llm/main.ao >/dev/null 2>&1 \
   && python3 eval/ref_m19.py llm_cert "$M19_DIR/llm.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" apps/aion-llm/main.ao "$M19_DIR/llm.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build --blas --dep-cert "$ML_CERT" --dep-cert "$NN_CERT" apps/aion-llm/main.ao -o "$M19_DIR/aion_llm" >/dev/null 2>&1; then
  "$M19_DIR/aion_llm" train apps/aion-llm/data/tiny.txt "$M19_DIR/model.safetensors" > "$M19_DIR/train.stdout" 2> "$M19_DIR/train.stderr" || true
  if [[ -s "$M19_DIR/train.stdout" ]] && ! grep -q "leak" "$M19_DIR/train.stderr" \
     && python3 eval/ref_m19.py llm_train "$M19_DIR/model.safetensors" < "$M19_DIR/train.stdout" >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
    M19_TRAIN_OK=1
  fi
fi

# Gate 69: `apps/aion-llm` generate reloads BF16 safetensors in fresh process + readable ASCII KV-cache output (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M19_TRAIN_OK" -eq 1 ]]; then
  "$M19_DIR/aion_llm" generate "$M19_DIR/model.safetensors" apps/aion-llm/data/tiny.txt > "$M19_DIR/gen.stdout" 2> "$M19_DIR/gen.stderr" || true
  if [[ -s "$M19_DIR/gen.stdout" ]] && ! grep -q "leak" "$M19_DIR/gen.stderr" \
     && python3 eval/ref_m19.py llm_gen "$M19_DIR/train.stdout" < "$M19_DIR/gen.stdout" >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 70..72: M20 Slices (`[]T`), `str` Ops, Exhaustive Tagged `enum`/`match` & Prover `len(s)` ---
M20_DIR="$TMP_BIN_DIR/m20"
rm -rf "$M20_DIR"
mkdir -p "$M20_DIR"

# Gate 70: RC-owned slices ([]i64/[]u8/[]str), str ops, len(s) prover loop invariants (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc check --emit-cert "$M20_DIR/slices.cert.json" eval/tests/pass_47_slices_str.ao >/dev/null 2>&1 \
   && python3 eval/ref_m20.py slices_cert "$M20_DIR/slices.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert eval/tests/pass_47_slices_str.ao "$M20_DIR/slices.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build eval/tests/pass_47_slices_str.ao -o "$M20_DIR/pass_47" >/dev/null 2>&1; then
  SLICE_OUT=$("$M20_DIR/pass_47" 2>"$M20_DIR/pass_47.stderr" || true)
  if [[ -n "$SLICE_OUT" ]] && ! grep -q "leak" "$M20_DIR/pass_47.stderr" \
     && echo "$SLICE_OUT" | python3 eval/ref_m20.py slices_str >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 71: Tagged enum + exhaustive match with i64/str payloads (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_48_enum_match.ao -o "$M20_DIR/pass_48" >/dev/null 2>&1; then
  ENUM_OUT=$("$M20_DIR/pass_48" 2>"$M20_DIR/pass_48.stderr" || true)
  if [[ -n "$ENUM_OUT" ]] && ! grep -q "leak" "$M20_DIR/pass_48.stderr" \
     && echo "$ENUM_OUT" | python3 eval/ref_m20.py enum_match >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 72 (negative): Non-exhaustive match -> E208_NON_EXHAUSTIVE_MATCH at line 11
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT18=$(./bin/aionc check --json eval/tests/fail_18_non_exhaustive_match.ao 2>&1 || true)
  if echo "$OUT18" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E208_NON_EXHAUSTIVE_MATCH" and d.get("span", {}).get("line") == 11' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 73..75: M21 Deterministic `Map[K, V]` & Certified `std/encoding` (JSON + SHA-256) ---
M21_DIR="$TMP_BIN_DIR/m21"
rm -rf "$M21_DIR"
mkdir -p "$M21_DIR"

# Gate 73: Deterministic ordered Map[str, i64] & Map[str, str] + sha256_hex (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_49_deterministic_map.ao -o "$M21_DIR/pass_49" >/dev/null 2>&1; then
  MAP_OUT=$("$M21_DIR/pass_49" 2>"$M21_DIR/pass_49.stderr" || true)
  if [[ -n "$MAP_OUT" ]] && ! grep -q "leak" "$M21_DIR/pass_49.stderr" \
     && echo "$MAP_OUT" | python3 eval/ref_m21.py map_sha >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 74: Certified `src/stdlib/encoding` (JSON escaping + deterministic state roots, 0 leaks)
TOTAL=$((TOTAL + 1))
ENC_CERT="$M21_DIR/encoding.cert.json"
if [[ "$BUILD_OK" -eq 1 && -d src/stdlib/encoding ]] \
   && ./bin/aionc check --emit-cert "$ENC_CERT" src/stdlib/encoding >/dev/null 2>&1 \
   && python3 eval/ref_m21.py enc_cert "$ENC_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert src/stdlib/encoding "$ENC_CERT" >/dev/null 2>&1 \
   && ./bin/aionc build --dep-cert "$ENC_CERT" eval/tests/pass_50_encoding_json.ao -o "$M21_DIR/pass_50" >/dev/null 2>&1; then
  ENC_OUT=$("$M21_DIR/pass_50" 2>"$M21_DIR/pass_50.stderr" || true)
  if [[ -n "$ENC_OUT" ]] && ! grep -q "leak" "$M21_DIR/pass_50.stderr" \
     && echo "$ENC_OUT" | python3 eval/ref_m21.py encoding >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 75 (negative): map_set on read-only Map param -> E103_IMMUTABLE_MUT at line 6
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT19=$(./bin/aionc check --json eval/tests/fail_19_map_immut_set.ao 2>&1 || true)
  if echo "$OUT19" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E103_IMMUTABLE_MUT" and d.get("span", {}).get("line") == 6' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 76..77: M22 POSIX TCP Sockets, Certified `std/http` & Zero-GC HTTP/1.1 Server (`apps/aion-http`) ---
M22_DIR="$TMP_BIN_DIR/m22"
rm -rf "$M22_DIR"
mkdir -p "$M22_DIR"

# Gate 76: Certified `src/stdlib/http` parser + HTTP/1.1 wire response (0 leaks)
TOTAL=$((TOTAL + 1))
HTTP_CERT="$M22_DIR/http.cert.json"
if [[ "$BUILD_OK" -eq 1 && -d src/stdlib/http ]] \
   && ./bin/aionc check --emit-cert "$HTTP_CERT" src/stdlib/http >/dev/null 2>&1 \
   && python3 eval/ref_m22.py http_cert "$HTTP_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert src/stdlib/http "$HTTP_CERT" >/dev/null 2>&1 \
   && ./bin/aionc build --dep-cert "$HTTP_CERT" eval/tests/pass_51_http_parse.ao -o "$M22_DIR/pass_51" >/dev/null 2>&1; then
  HP_OUT=$("$M22_DIR/pass_51" 2>"$M22_DIR/pass_51.stderr" || true)
  if [[ -n "$HP_OUT" ]] && ! grep -q "leak" "$M22_DIR/pass_51.stderr" \
     && echo "$HP_OUT" | python3 eval/ref_m22.py http_parse >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 77: Live `apps/aion-http` TCP HTTP/1.1 server (105+ real requests, 0 Perceus RC leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$HTTP_CERT" && -f "$ENC_CERT" && -f apps/aion-http/main.ao ]] \
   && ./bin/aionc check --dep-cert "$HTTP_CERT" --dep-cert "$ENC_CERT" --emit-cert "$M22_DIR/aion_http.cert.json" apps/aion-http/main.ao >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$HTTP_CERT" --dep-cert "$ENC_CERT" apps/aion-http/main.ao "$M22_DIR/aion_http.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build --dep-cert "$HTTP_CERT" --dep-cert "$ENC_CERT" apps/aion-http/main.ao -o "$M22_DIR/aion_http" >/dev/null 2>&1 \
   && python3 eval/ref_m22.py live_http "$M22_DIR/aion_http" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 78..80: M23 `aion.land` Core Engine (Verified Realms, Deterministic Replay & `emit-gno`) ---
M23_DIR="$TMP_BIN_DIR/m23"
rm -rf "$M23_DIR"
mkdir -p "$M23_DIR"
VAULT_CERT="$M23_DIR/vault.cert.json"
BANK_CERT="$M23_DIR/bank.cert.json"
BOARDS_CERT="$M23_DIR/boards.cert.json"

# Gate 78: Verified realms (vault, bank, boards) certs + gofmt-clean `aionc emit-gno`
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -d apps/aion-land/realms/vault && -d apps/aion-land/realms/bank && -d apps/aion-land/realms/boards ]] \
   && ./bin/aionc check --emit-cert "$VAULT_CERT" apps/aion-land/realms/vault >/dev/null 2>&1 \
   && ./bin/aionc check --emit-cert "$BANK_CERT" apps/aion-land/realms/bank >/dev/null 2>&1 \
   && ./bin/aionc check --dep-cert "$BANK_CERT" --emit-cert "$BOARDS_CERT" apps/aion-land/realms/boards >/dev/null 2>&1 \
   && python3 eval/ref_m23.py realm_cert "$VAULT_CERT" vault >/dev/null 2>&1 \
   && python3 eval/ref_m23.py realm_cert "$BANK_CERT" bank >/dev/null 2>&1 \
   && python3 eval/ref_m23.py realm_cert "$BOARDS_CERT" boards >/dev/null 2>&1 \
   && ./bin/aionc verify-cert apps/aion-land/realms/vault "$VAULT_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert apps/aion-land/realms/bank "$BANK_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$BANK_CERT" apps/aion-land/realms/boards "$BOARDS_CERT" >/dev/null 2>&1 \
   && ./bin/aionc emit-gno apps/aion-land/realms/vault/vault.ao > "$M23_DIR/vault.gno" 2>/dev/null \
   && ./bin/aionc emit-gno apps/aion-land/realms/bank/bank.ao > "$M23_DIR/bank.gno" 2>/dev/null \
   && ./bin/aionc emit-gno --dep-cert "$BANK_CERT" apps/aion-land/realms/boards/boards.ao > "$M23_DIR/boards.gno" 2>/dev/null \
   && "$GOFMT" "$M23_DIR/vault.gno" >/dev/null 2>&1 \
   && "$GOFMT" "$M23_DIR/bank.gno" >/dev/null 2>&1 \
   && "$GOFMT" "$M23_DIR/boards.gno" >/dev/null 2>&1 \
   && python3 eval/ref_m23.py gno_realms "$M23_DIR/vault.gno" "$M23_DIR/bank.gno" "$M23_DIR/boards.gno" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 79: Deterministic realm engine execution + append-only tx log replay -> identical SHA-256 state root (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$ENC_CERT" && -f "$VAULT_CERT" && -f "$BANK_CERT" && -f "$BOARDS_CERT" && -f apps/aion-land/engine_cli.ao ]] \
   && ./bin/aionc build --dep-cert "$ENC_CERT" --dep-cert "$VAULT_CERT" --dep-cert "$BANK_CERT" --dep-cert "$BOARDS_CERT" apps/aion-land/engine_cli.ao -o "$M23_DIR/engine_cli" >/dev/null 2>&1; then
  ENG_OUT=$("$M23_DIR/engine_cli" "$M23_DIR/txlog.txt" 2>"$M23_DIR/engine_cli.stderr" || true)
  if [[ -n "$ENG_OUT" ]] && ! grep -q "leak" "$M23_DIR/engine_cli.stderr" \
     && echo "$ENG_OUT" | python3 eval/ref_m23.py engine_replay "$M23_DIR/txlog.txt" >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 80 (negative): Cross-realm mutation without explicit `mut` -> E104_MUT_BOUNDARY at line 8
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -f "$BANK_CERT" ]]; then
  OUT20=$(./bin/aionc check --json --dep-cert "$BANK_CERT" eval/tests/fail_20_cross_realm_mut.ao 2>&1 || true)
  if echo "$OUT20" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E104_MUT_BOUNDARY" and d.get("span", {}).get("line") == 8' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 81..83: M24 `aion.land` Full Vertical Slice (`aionweb` + Realms + `/r/ai` + Aion by Example) ---
M24_DIR="$TMP_BIN_DIR/m24"
rm -rf "$M24_DIR"
mkdir -p "$M24_DIR"
AI_CERT="$M24_DIR/ai.cert.json"

# Gate 81: Certified `/r/ai` realm + `apps/aion-land/main.ao` cert (6 pinned deps) + native build
TOTAL=$((TOTAL + 1))
M24_BIN_OK=0
if [[ "$BUILD_OK" -eq 1 && -f "$NN_CERT" && -f "$HTTP_CERT" && -f "$ENC_CERT" && -f "$VAULT_CERT" && -f "$BANK_CERT" && -f "$BOARDS_CERT" && -d apps/aion-land/realms/ai && -f apps/aion-land/main.ao ]] \
   && ./bin/aionc check --dep-cert "$NN_CERT" --emit-cert "$AI_CERT" apps/aion-land/realms/ai >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$NN_CERT" apps/aion-land/realms/ai "$AI_CERT" >/dev/null 2>&1 \
   && ./bin/aionc check --dep-cert "$HTTP_CERT" --dep-cert "$ENC_CERT" --dep-cert "$VAULT_CERT" --dep-cert "$BANK_CERT" --dep-cert "$BOARDS_CERT" --dep-cert "$AI_CERT" --dep-cert "$NN_CERT" --emit-cert "$M24_DIR/aion_land.cert.json" apps/aion-land/main.ao >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$HTTP_CERT" --dep-cert "$ENC_CERT" --dep-cert "$VAULT_CERT" --dep-cert "$BANK_CERT" --dep-cert "$BOARDS_CERT" --dep-cert "$AI_CERT" --dep-cert "$NN_CERT" apps/aion-land/main.ao "$M24_DIR/aion_land.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build --blas --dep-cert "$HTTP_CERT" --dep-cert "$ENC_CERT" --dep-cert "$VAULT_CERT" --dep-cert "$BANK_CERT" --dep-cert "$BOARDS_CERT" --dep-cert "$AI_CERT" --dep-cert "$NN_CERT" apps/aion-land/main.ao -o "$M24_DIR/aion_land" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
  M24_BIN_OK=1
fi

# Gate 82: Live `aion.land` 2-session test (live txs + /r/ai BF16 inference + restart replay identical root, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M24_BIN_OK" -eq 1 && -f "$M19_DIR/model.safetensors" ]] \
   && python3 eval/ref_m24.py live_aionland "$M24_DIR/aion_land" "$M24_DIR/txlog.txt" "$M19_DIR/model.safetensors" "$M23_DIR" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 83: All 14 `Aion by Example` programs compile, run, and pass with 0 RC leaks
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] && python3 scripts/build_by_example.py >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 84..87: M25 Bitwise Ops, !, true/false, break/continue, Struct Methods, defer & 24 Examples ---
M25_DIR="$TMP_BIN_DIR/m25"
rm -rf "$M25_DIR"
mkdir -p "$M25_DIR"

# Gate 84: Bitwise ops (&, |, ^, <<, >>), !, true/false, RC-safe break/continue (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_52_bitwise_ctrl.ao -o "$M25_DIR/pass_52" >/dev/null 2>&1; then
  BWC_OUT=$("$M25_DIR/pass_52" 2>"$M25_DIR/pass_52.stderr" || true)
  if [[ -n "$BWC_OUT" ]] && ! grep -q "leak" "$M25_DIR/pass_52.stderr" \
     && echo "$BWC_OUT" | python3 eval/ref_m25.py bitwise_ctrl >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 85: Struct methods + inline proofs + LIFO defer (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc check --emit-cert "$M25_DIR/methods.cert.json" eval/tests/pass_53_methods_defer.ao >/dev/null 2>&1 \
   && python3 eval/ref_m25.py methods_cert "$M25_DIR/methods.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert eval/tests/pass_53_methods_defer.ao "$M25_DIR/methods.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build eval/tests/pass_53_methods_defer.ao -o "$M25_DIR/pass_53" >/dev/null 2>&1; then
  MD_OUT=$("$M25_DIR/pass_53" 2>"$M25_DIR/pass_53.stderr" || true)
  if [[ -n "$MD_OUT" ]] && ! grep -q "leak" "$M25_DIR/pass_53.stderr" \
     && echo "$MD_OUT" | python3 eval/ref_m25.py methods_defer >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 86 (negative): Calling mut receiver method on immutable struct -> E103_IMMUTABLE_MUT at line 16
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT21=$(./bin/aionc check --json eval/tests/fail_21_method_immut_recv.ao 2>&1 || true)
  if echo "$OUT21" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E103_IMMUTABLE_MUT" and d.get("span", {}).get("line") == 16' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 87: Expanded Aion by Example (>= 24 live-verified lessons + HTML site)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] && python3 eval/ref_m25.py examples_24 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 88..91: M26 Generic RC Slices, Multi-Return (T, E), RC Heap Structs Ref[T]/nil & 30 Examples ---
M26_DIR="$TMP_BIN_DIR/m26"
rm -rf "$M26_DIR"
mkdir -p "$M26_DIR"

# Gate 88: Generic RC slices ([]Struct, []Enum) + Go multi-return (T, E) + discard `_` (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_54_generic_slices_multiret.ao -o "$M26_DIR/pass_54" >/dev/null 2>&1; then
  G88_OUT=$("$M26_DIR/pass_54" 2>"$M26_DIR/pass_54.stderr" || true)
  if [[ -n "$G88_OUT" ]] && ! grep -q "leak" "$M26_DIR/pass_54.stderr" \
     && diff -u <(echo "$G88_OUT") <(python3 eval/ref_m26.py generic_slices_multiret) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 89: Perceus-RC heap structs Ref[T], new(...), nil, is_nil, recursive tree & []Ref[T] (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_55_ref_tree.ao -o "$M26_DIR/pass_55" >/dev/null 2>&1; then
  G89_OUT=$("$M26_DIR/pass_55" 2>"$M26_DIR/pass_55.stderr" || true)
  if [[ -n "$G89_OUT" ]] && ! grep -q "leak" "$M26_DIR/pass_55.stderr" \
     && diff -u <(echo "$G89_OUT") <(python3 eval/ref_m26.py ref_tree) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 90 (negative): Mutating field through immutable Ref[T] -> E103_IMMUTABLE_MUT at line 9
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT22=$(./bin/aionc check --json eval/tests/fail_22_ref_immut_mut.ao 2>&1 || true)
  if echo "$OUT22" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E103_IMMUTABLE_MUT" and d.get("span", {}).get("line") == 9' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 91: Expanded Aion by Example (>= 30 live-verified lessons + HTML site)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] && python3 eval/ref_m26.py examples_30 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 92..94: M27 Structural Interfaces (`type Name interface`), Dynamic Dispatch & 36 Examples ---
M27_DIR="$TMP_BIN_DIR/m27"
rm -rf "$M27_DIR"
mkdir -p "$M27_DIR"

# Gate 92: Structural interfaces (value structs, Ref[T] mutable store, []Shape, interface returns, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_56_interfaces.ao -o "$M27_DIR/pass_56" >/dev/null 2>&1; then
  G92_OUT=$("$M27_DIR/pass_56" 2>"$M27_DIR/pass_56.stderr" || true)
  if [[ -n "$G92_OUT" ]] && ! grep -q "leak" "$M27_DIR/pass_56.stderr" \
     && diff -u <(echo "$G92_OUT") <(python3 eval/ref_m27.py interfaces) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 93 (negative): Concrete struct missing interface method -> E209_MISSING_METHOD at line 22
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT23=$(./bin/aionc check --json eval/tests/fail_23_missing_iface_method.ao 2>&1 || true)
  if echo "$OUT23" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E209_MISSING_METHOD" and d.get("span", {}).get("line") == 22' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 94: Categorized 36-lesson Aion by Example (>= 36 live-verified lessons + categorized HTML index)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] && python3 eval/ref_m27.py examples_36 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 95..96: M28 Certified std/crypto (RFC 8032 Ed25519 + Bech32), std/binary & std/avl (Merkle AVL) ---
M28_DIR="$TMP_BIN_DIR/m28"
rm -rf "$M28_DIR"
mkdir -p "$M28_DIR"
CRYPTO_CERT="$M28_DIR/crypto.cert.json"
BINARY_CERT="$M28_DIR/binary.cert.json"
AVL_CERT="$M28_DIR/avl.cert.json"

# Gate 95: Certified std/crypto (RFC 8032 Ed25519 + Bech32 aion1...) & std/binary (Varint/Amino) (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -d src/stdlib/crypto && -d src/stdlib/binary ]] \
   && ./bin/aionc check --emit-cert "$CRYPTO_CERT" src/stdlib/crypto >/dev/null 2>&1 \
   && python3 eval/ref_m28.py cert "$CRYPTO_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert src/stdlib/crypto "$CRYPTO_CERT" >/dev/null 2>&1 \
   && ./bin/aionc check --emit-cert "$BINARY_CERT" src/stdlib/binary >/dev/null 2>&1 \
   && python3 eval/ref_m28.py cert "$BINARY_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert src/stdlib/binary "$BINARY_CERT" >/dev/null 2>&1 \
   && ./bin/aionc build --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" eval/tests/pass_57_crypto_binary.ao -o "$M28_DIR/pass_57" >/dev/null 2>&1; then
  G95_OUT=$("$M28_DIR/pass_57" 2>"$M28_DIR/pass_57.stderr" || true)
  if [[ -n "$G95_OUT" ]] && ! grep -q "leak" "$M28_DIR/pass_57.stderr" \
     && diff -u <(echo "$G95_OUT") <(python3 eval/ref_m28.py crypto_binary) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 96: Certified std/avl persistent self-balancing Merkle AVL tree + inclusion proofs (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 && -d src/stdlib/avl ]] \
   && ./bin/aionc check --emit-cert "$AVL_CERT" src/stdlib/avl >/dev/null 2>&1 \
   && python3 eval/ref_m28.py cert "$AVL_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert src/stdlib/avl "$AVL_CERT" >/dev/null 2>&1 \
   && ./bin/aionc build --dep-cert "$AVL_CERT" eval/tests/pass_58_merkle_avl.ao -o "$M28_DIR/pass_58" >/dev/null 2>&1; then
  G96_OUT=$("$M28_DIR/pass_58" 2>"$M28_DIR/pass_58.stderr" || true)
  if [[ -n "$G96_OUT" ]] && ! grep -q "leak" "$M28_DIR/pass_58.stderr" \
     && diff -u <(echo "$G96_OUT") <(python3 eval/ref_m28.py merkle_avl) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 97..98: M29 Certified packages/tm2 (BFT2 + Ed25519 + ABCI) & packages/aionvm (Deterministic VM) ---
M29_DIR="$TMP_BIN_DIR/m29"
rm -rf "$M29_DIR"
mkdir -p "$M29_DIR"
TM2_CERT="$M29_DIR/tm2.cert.json"
AIONVM_CERT="$M29_DIR/aionvm.cert.json"

# Gate 97: Certified packages/tm2 & packages/aionvm emit proven certs pinned to std/crypto, std/binary & std/avl
TOTAL=$((TOTAL + 1))
M29_CERTS_OK=0
if [[ "$BUILD_OK" -eq 1 && -f "$CRYPTO_CERT" && -f "$BINARY_CERT" && -f "$AVL_CERT" && -d packages/tm2 && -d packages/aionvm ]] \
   && ./bin/aionc check --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --emit-cert "$TM2_CERT" packages/tm2 >/dev/null 2>&1 \
   && python3 eval/ref_m29.py cert "$TM2_CERT" tm2 >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" packages/tm2 "$TM2_CERT" >/dev/null 2>&1 \
   && ./bin/aionc check --dep-cert "$AVL_CERT" --emit-cert "$AIONVM_CERT" packages/aionvm >/dev/null 2>&1 \
   && python3 eval/ref_m29.py cert "$AIONVM_CERT" aionvm >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$AVL_CERT" packages/aionvm "$AIONVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
  M29_CERTS_OK=1
fi

# Gate 98: End-to-end TM2 + AionVM dynamic realm deploy, signed blocks, OOG rollback, AVL proof & chain verify (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M29_CERTS_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$AIONVM_CERT" eval/tests/pass_59_tm2_aionvm.ao -o "$M29_DIR/pass_59" >/dev/null 2>&1; then
  G98_OUT=$("$M29_DIR/pass_59" 2>"$M29_DIR/pass_59.stderr" || true)
  if [[ -n "$G98_OUT" ]] && ! grep -q "leak" "$M29_DIR/pass_59.stderr" \
     && diff -u <(echo "$G98_OUT") <(python3 eval/ref_m29.py tm2_aionvm) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 99..100: M30 Full `aion.land` Mirror (`tm2` + `aionvm` + `aionweb`) & 40-Lesson `Aion by Example` ---
M30_DIR="$TMP_BIN_DIR/m30"
rm -rf "$M30_DIR"
mkdir -p "$M30_DIR"

# Gate 99: Full `apps/aion-land/node.ao` (tm2 + aionvm + aionweb + dynamic realm deploy + AVL proof + restart replay, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M29_CERTS_OK" -eq 1 && -f "$HTTP_CERT" && -f "$ENC_CERT" && -f apps/aion-land/node.ao ]] \
   && ./bin/aionc check --dep-cert "$HTTP_CERT" --dep-cert "$ENC_CERT" --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$AIONVM_CERT" --emit-cert "$M30_DIR/node.cert.json" apps/aion-land/node.ao >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$HTTP_CERT" --dep-cert "$ENC_CERT" --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$AIONVM_CERT" apps/aion-land/node.ao "$M30_DIR/node.cert.json" >/dev/null 2>&1 \
   && ./bin/aionc build --dep-cert "$HTTP_CERT" --dep-cert "$ENC_CERT" --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$AIONVM_CERT" apps/aion-land/node.ao -o "$M30_DIR/aion_land_node" >/dev/null 2>&1 \
   && python3 eval/ref_m30.py full_node "$M30_DIR/aion_land_node" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 100: 40-lesson categorized `Aion by Example` (all 40 live-verified with 0 RC leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] && python3 eval/ref_m30.py examples_40 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 101..104: M31 #6344 Conformance Ledger + switch + Generic Map[K,V] + Closures & scoped func ---
M31_DIR="$TMP_BIN_DIR/m31"
rm -rf "$M31_DIR"
mkdir -p "$M31_DIR"

# Gate 101: switch/case (int, str, tagless) + Generic Map[str, Ref[T]], Map[i64, str], Map[str, Struct] (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_60_switch_generic_map.ao -o "$M31_DIR/pass_60" >/dev/null 2>&1; then
  G101_OUT=$("$M31_DIR/pass_60" 2>"$M31_DIR/pass_60.stderr" || true)
  if [[ -n "$G101_OUT" ]] && ! grep -q "leak" "$M31_DIR/pass_60.stderr" \
     && diff -u <(echo "$G101_OUT") <(python3 eval/ref_m31.py switch_generic_map) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 102: Perceus-RC escaping closures + top-level fn refs + zero-alloc stack scoped func callbacks (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_61_closures_scoped.ao -o "$M31_DIR/pass_61" >/dev/null 2>&1; then
  G102_OUT=$("$M31_DIR/pass_61" 2>"$M31_DIR/pass_61.stderr" || true)
  if [[ -n "$G102_OUT" ]] && ! grep -q "leak" "$M31_DIR/pass_61.stderr" \
     && diff -u <(echo "$G102_OUT") <(python3 eval/ref_m31.py closures_scoped) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 103 (negative): Escaping a `scoped func` via return -> E105_SCOPED_ESCAPE at line 5
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT24=$(./bin/aionc check --json eval/tests/fail_24_scoped_escape.ao 2>&1 || true)
  if echo "$OUT24" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E105_SCOPED_ESCAPE" and d.get("span", {}).get("line") == 5' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 104: #6344 two-sided conformance ledger canaries + upstream manifest verification
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] && python3 eval/ledger.py --self-test --verify >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 105..106: M32 Certified `packages/gnovm` Frontend in Pure Aion (#6344 + #6580) ---
M32_DIR="$TMP_BIN_DIR/m32"
rm -rf "$M32_DIR"
mkdir -p "$M32_DIR"
GNOVM_CERT="$M32_DIR/gnovm.cert.json"

# Gate 105: Certified `packages/gnovm` emits proven cert and passes verify-cert
TOTAL=$((TOTAL + 1))
M32_CERT_OK=0
if [[ "$BUILD_OK" -eq 1 && -f "$AVL_CERT" && -d packages/gnovm ]] \
   && ./bin/aionc check --dep-cert "$AVL_CERT" --emit-cert "$GNOVM_CERT" packages/gnovm >/dev/null 2>&1 \
   && python3 eval/ref_m32.py cert "$GNOVM_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$AVL_CERT" packages/gnovm "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
  M32_CERT_OK=1
fi

# Gate 106: Pure-Aion gnovm lexer/parser/#6344 accumulate-mode preprocessor/#6580 static checker + upstream .gno parse (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$AVL_CERT" --dep-cert "$GNOVM_CERT" eval/tests/pass_62_gnovm_frontend.ao -o "$M32_DIR/pass_62" >/dev/null 2>&1; then
  G106_OUT=$("$M32_DIR/pass_62" 2>"$M32_DIR/pass_62.stderr" || true)
  if [[ -n "$G106_OUT" ]] && ! grep -q "leak" "$M32_DIR/pass_62.stderr" \
     && diff -u <(echo "$G106_OUT") <(python3 eval/ref_m32.py frontend) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 107..109: M33 Pure-Aion `gnovm` Core Machine, Persistent Merkle AVL Store & Upstream Runner ---
M33_DIR="$TMP_BIN_DIR/m33"
rm -rf "$M33_DIR"
mkdir -p "$M33_DIR"

# Gate 107: Certified `packages/gnovm` (frontend + persistent AVL store + core machine) proven cert pinned to std/avl
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && python3 eval/ref_m33.py cert "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 108: Pure-Aion gnovm core execution (structs/ptrs/slices/maps/closures/defer/panic/recover/revive) + AVL rollback (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$AVL_CERT" --dep-cert "$GNOVM_CERT" eval/tests/pass_63_gnovm_core.ao -o "$M33_DIR/pass_63" >/dev/null 2>&1; then
  G108_OUT=$("$M33_DIR/pass_63" 2>"$M33_DIR/pass_63.stderr" || true)
  if [[ -n "$G108_OUT" ]] && ! grep -q "leak" "$M33_DIR/pass_63.stderr" \
     && diff -u <(echo "$G108_OUT") <(python3 eval/ref_m33.py core) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 109: Pure-Aion `apps/gnovm-runner/main.ao` flips >= 20 real upstream gnolang/gno core_run tests to Clean in ledger (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -f apps/gnovm-runner/main.ao ]] \
   && ./bin/aionc build --dep-cert "$AVL_CERT" --dep-cert "$GNOVM_CERT" apps/gnovm-runner/main.ao -o "$M33_DIR/gnovm_runner" >/dev/null 2>&1 \
   && python3 eval/ref_m33.py ledger "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 110..112: M34 Pure-Aion `gnovm` Interrealm Engine (#6495 R1–R4 + #6580 0.10 Interrealm v3) ---
M34_DIR="$TMP_BIN_DIR/m34"
rm -rf "$M34_DIR"
mkdir -p "$M34_DIR"

# Gate 110: Certified `packages/gnovm` (with refusals/callstart/interrealm engine) proven cert pinned to std/avl
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && python3 eval/ref_m34.py cert "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 111: Pure-Aion gnovm Interrealm Engine (PR #6495 R1-R4 + PR #6580 R3/Bucket-B/Crossing-Stamp, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$AVL_CERT" --dep-cert "$GNOVM_CERT" eval/tests/pass_64_gnovm_interrealm.ao -o "$M34_DIR/pass_64" >/dev/null 2>&1; then
  G111_OUT=$("$M34_DIR/pass_64" 2>"$M34_DIR/pass_64.stderr" || true)
  if [[ -n "$G111_OUT" ]] && ! grep -q "leak" "$M34_DIR/pass_64.stderr" \
     && diff -u <(echo "$G111_OUT") <(python3 eval/ref_m34.py interrealm) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 112: Multi-package `apps/gnovm-runner/main.ao` flips >= 40 real upstream gnolang/gno tests (core + #6495 + #6580) to Clean (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m34.py ledger "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 113..115: M35 Runtime Upgrade 2 (Threads/Channels/Mutexes/Timers/TCP-Client/Binary-IO) + Production TM2 Storage & Wire ---
M35_DIR="$TMP_BIN_DIR/m35"
rm -rf "$M35_DIR"
mkdir -p "$M35_DIR"

# Gate 113: Runtime Upgrade 2 (4 POSIX threads + mutex + channel + live loopback tcp_connect + pread/pwrite/fsync, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc build eval/tests/pass_65_runtime_threads_io.ao -o "$M35_DIR/pass_65" >/dev/null 2>&1; then
  G113_OUT=$("$M35_DIR/pass_65" 2>"$M35_DIR/pass_65.stderr" || true)
  if [[ -n "$G113_OUT" ]] && ! grep -q "leak" "$M35_DIR/pass_65.stderr" \
     && diff -u <(echo "$G113_OUT") <(python3 eval/ref_m35.py runtime) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 114: Certified production `packages/tm2` (amino_wire, crypto_tm2, wal_db, iavl_store) proven cert pinned to crypto/binary/avl
TOTAL=$((TOTAL + 1))
if [[ "$M29_CERTS_OK" -eq 1 ]] \
   && python3 eval/ref_m35.py cert "$TM2_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 115: Production TM2 Storage & Wire (Go tm2 Amino 1624de64 + tmhash + PR #6504 small-order + WAL crash recovery + IavlStore cold restart, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M29_CERTS_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" eval/tests/pass_66_tm2_storage_wire.ao -o "$M35_DIR/pass_66" >/dev/null 2>&1; then
  G115_OUT=$("$M35_DIR/pass_66" 2>"$M35_DIR/pass_66.stderr" || true)
  if [[ -n "$G115_OUT" ]] && ! grep -q "leak" "$M35_DIR/pass_66.stderr" \
     && diff -u <(echo "$G115_OUT") <(python3 eval/ref_m35.py tm2_wire) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 116..117: M36 Production `tm2` BFT2 Consensus, P2P, JSON-RPC & Live 4-Validator Cluster ---
M36_DIR="$TMP_BIN_DIR/m36"
rm -rf "$M36_DIR"
mkdir -p "$M36_DIR"

# Gate 116: Certified `packages/tm2` (with bft_consensus & rpc_p2p) proven cert pinned to crypto/binary/avl
TOTAL=$((TOTAL + 1))
if [[ "$M29_CERTS_OK" -eq 1 ]] \
   && python3 eval/ref_m36.py cert "$TM2_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 117: Live 4-validator multi-threaded BFT2 cluster (Propose/Prevote/Precommit +2/3 Ed25519, validator kill, WAL reload + block-sync catch-up, JSON-RPC, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M29_CERTS_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" eval/tests/pass_67_tm2_bft2_cluster.ao -o "$M36_DIR/pass_67" >/dev/null 2>&1; then
  G117_OUT=$("$M36_DIR/pass_67" 2>"$M36_DIR/pass_67.stderr" || true)
  if [[ -n "$G117_OUT" ]] && ! grep -q "leak" "$M36_DIR/pass_67.stderr" \
     && diff -u <(echo "$G117_OUT") <(python3 eval/ref_m36.py bft_cluster) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 118..120: M37 Phase 8 North Star — Full Production `aion.land` (`auth`/`bank`/`vm` SDK + `aionkey` CLI + `gnovm` + `tm2` + `aionweb`) ---
M37_DIR="$TMP_BIN_DIR/m37"
rm -rf "$M37_DIR"
mkdir -p "$M37_DIR"
AIONLAND_CERT="$M37_DIR/aionland.cert.json"

# Gate 118: Certified `packages/aionland` emits proven cert pinned to crypto/binary/avl/tm2/gnovm and passes verify-cert
TOTAL=$((TOTAL + 1))
M37_CERT_OK=0
if [[ "$M29_CERTS_OK" -eq 1 && "$M32_CERT_OK" -eq 1 && -d packages/aionland ]] \
   && ./bin/aionc check --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$GNOVM_CERT" --emit-cert "$AIONLAND_CERT" packages/aionland >/dev/null 2>&1 \
   && python3 eval/ref_m37.py cert "$AIONLAND_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$GNOVM_CERT" packages/aionland "$AIONLAND_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
  M37_CERT_OK=1
fi

# Gate 119: Pure-Aion `apps/aionkey/main.ao` CLI wallet & Amino tx signer (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M37_CERT_OK" -eq 1 && -f apps/aionkey/main.ao ]] \
   && ./bin/aionc build --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$GNOVM_CERT" --dep-cert "$AIONLAND_CERT" apps/aionkey/main.ao -o "$M37_DIR/aionkey" >/dev/null 2>&1 \
   && python3 eval/ref_m37.py aionkey "$M37_DIR/aionkey" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 120: End-to-end Production `aion.land` (auth/bank/vm SDK, Amino MsgSend/MsgAddPackage/MsgCall/MsgRun, real p/* & r/* realms in gnovm, #6580 Law B1 rejection, 4-val BFT2 commit, Markdown aionweb & $source, Merkle proof, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M37_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$GNOVM_CERT" --dep-cert "$AIONLAND_CERT" eval/tests/pass_68_aionland_prod.ao -o "$M37_DIR/pass_68" >/dev/null 2>&1; then
  G120_OUT=$("$M37_DIR/pass_68" 2>"$M37_DIR/pass_68.stderr" || true)
  if [[ -n "$G120_OUT" ]] && ! grep -q "leak" "$M37_DIR/pass_68.stderr" \
     && diff -u <(echo "$G120_OUT") <(python3 eval/ref_m37.py aionland_prod) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 121..124: M38 Formal Verification Hardening (Multi-Return ensures, proof_assert, Non-Vacuous Certs) ---

# Gate 121 (negative): Prover rejects coin inflation (E302), bad quorum overlap (E301), and broken cross-panic recovery (E302)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]]; then
  OUT25=$(./bin/aionc check --json eval/tests/fail_25_coin_conservation.ao 2>&1 || true)
  OUT26=$(./bin/aionc check --json eval/tests/fail_26_quorum_violation.ao 2>&1 || true)
  OUT27=$(./bin/aionc check --json eval/tests/fail_27_cross_recover_violation.ao 2>&1 || true)
  if echo "$OUT25" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E302_POSTCONDITION_UNPROVEN"' >/dev/null 2>&1 \
     && echo "$OUT26" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E301_CONTRACT_VIOLATION"' >/dev/null 2>&1 \
     && echo "$OUT27" | python3 -c 'import sys, json; d=json.load(sys.stdin); assert d.get("error_code") == "E302_POSTCONDITION_UNPROVEN"' >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 122: Non-vacuous formal verification of `packages/gnovm` (>= 12 proven obligations)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 12 --dep-cert "$AVL_CERT" packages/gnovm "$GNOVM_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m38.py cert_min "$GNOVM_CERT" gnovm 12 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 123: Non-vacuous formal verification of `packages/tm2` (>= 25 proven obligations incl. BFT2 Quorum Intersection Theorem)
TOTAL=$((TOTAL + 1))
if [[ "$M29_CERTS_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 25 --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" packages/tm2 "$TM2_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m38.py cert_min "$TM2_CERT" tm2 25 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 124: Non-vacuous formal verification of `packages/aionland` (>= 20 proven obligations incl. Bank Coin Conservation) + E308_CERT_VACUOUS negative check
TOTAL=$((TOTAL + 1))
if [[ "$M37_CERT_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 20 --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$GNOVM_CERT" packages/aionland "$AIONLAND_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m38.py cert_min "$AIONLAND_CERT" aionland 20 >/dev/null 2>&1; then
  VAC_OUT=$(./bin/aionc verify-cert --min-obligations 999 --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$GNOVM_CERT" packages/aionland "$AIONLAND_CERT" 2>&1 || true)
  if echo "$VAC_OUT" | grep -q "E308_CERT_VACUOUS"; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 125..127: M39 Phase 9 — Complete #6495 R2 Lend & Single-Binding Alias Engine + #6580 v3 Parity (64/64 Clean) ---
M39_DIR="$TMP_BIN_DIR/m39"
rm -rf "$M39_DIR"
mkdir -p "$M39_DIR"

# Gate 125: Non-vacuous formal verification of `packages/gnovm` (>= 50 proven obligations incl. lend.ao theorems)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 50 --dep-cert "$AVL_CERT" packages/gnovm "$GNOVM_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m39.py cert "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 126: Pure-Aion gnovm #6495 R2 Lend/Alias + Type-Switch/Goto + #6580 v3 Mut/Conversion unit & theorem suite (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$AVL_CERT" --dep-cert "$GNOVM_CERT" eval/tests/pass_69_gnovm_lend_v3.ao -o "$M39_DIR/pass_69" >/dev/null 2>&1; then
  G126_OUT=$("$M39_DIR/pass_69" 2>"$M39_DIR/pass_69.stderr" || true)
  if [[ -n "$G126_OUT" ]] && ! grep -q "leak" "$M39_DIR/pass_69.stderr" \
     && diff -u <(echo "$G126_OUT") <(python3 eval/ref_m39.py lend_v3) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 127: Upstream gnolang/gno conformance ledger reaches 64/64 Clean (0 KnownIssue, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m39.py ledger "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 128..130: M40 Phase 9 — Full 226-Test #6495 + #6580 Upstream Corpus & Multi-File Package Engine ---
M40_DIR="$TMP_BIN_DIR/m40"
rm -rf "$M40_DIR"
mkdir -p "$M40_DIR"

# Gate 128: Non-vacuous formal verification of `packages/gnovm` (>= 120 proven obligations incl. M40 RO-taint/Law B1/non-mut-iface/scoped/p-borrow theorems)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 120 --dep-cert "$AVL_CERT" packages/gnovm "$GNOVM_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m40.py cert "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 129: Pure-Aion gnovm M40 multi-file deployment + RO-taint + /p/-borrow immutability + #6580 Law B1/non-mut-iface/scoped suite (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$AVL_CERT" --dep-cert "$GNOVM_CERT" eval/tests/pass_70_gnovm_m40.ao -o "$M40_DIR/pass_70" >/dev/null 2>&1; then
  G129_OUT=$("$M40_DIR/pass_70" 2>"$M40_DIR/pass_70.stderr" || true)
  if [[ -n "$G129_OUT" ]] && ! grep -q "leak" "$M40_DIR/pass_70.stderr" \
     && diff -u <(echo "$G129_OUT") <(python3 eval/ref_m40.py m40) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 130: Full 246-file upstream conformance ledger (20 core_run + ALL 226 #6495 + #6580 files, >= 210 Clean, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m40.py ledger "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 131..133: M41 Phase 9 — Full #6344 Metered Type Checker & Dual-Corpus Conformance Ledger (561 Files) ---
M41_DIR="$TMP_BIN_DIR/m41"
rm -rf "$M41_DIR"
mkdir -p "$M41_DIR"

# Gate 131: Non-vacuous formal verification of `packages/gnovm` (>= 200 proven obligations incl. #6344 types.ao & PR #6371 operand theorems)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 200 --dep-cert "$AVL_CERT" packages/gnovm "$GNOVM_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m41.py cert "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 132: Pure-Aion gnovm #6344 metered accumulate-mode chapter checker & PR #6371 operand theorem suite (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$AVL_CERT" --dep-cert "$GNOVM_CERT" eval/tests/pass_71_gnovm_m41_6344.ao -o "$M41_DIR/pass_71" >/dev/null 2>&1; then
  G132_OUT=$("$M41_DIR/pass_71" 2>"$M41_DIR/pass_71.stderr" || true)
  if [[ -n "$G132_OUT" ]] && ! grep -q "leak" "$M41_DIR/pass_71.stderr" \
     && diff -u <(echo "$G132_OUT") <(python3 eval/ref_m41.py m41) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 133: Dual-corpus conformance ledger (561 real upstream files: existing GnoVM + #6495 + #6580 + #6344 gocorpus, >= 330 Clean, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m41.py ledger "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 134..135: M42 Phase 9 — Bytecode Stack/Op Machine & Exact GasConfig CPU + Storage Metering ---
M42_DIR="$TMP_BIN_DIR/m42"
rm -rf "$M42_DIR"
mkdir -p "$M42_DIR"

# Gate 134: Non-vacuous formal verification of `packages/gnovm` (>= 300 proven obligations incl. opmachine.ao stack/frame/gas/storage theorems)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 300 --dep-cert "$AVL_CERT" packages/gnovm "$GNOVM_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m42.py cert "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 135: Bytecode Stack/Op Machine differential parity vs AST machine + exact GasConfig CPU/storage conservation + OOG (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$AVL_CERT" --dep-cert "$GNOVM_CERT" eval/tests/pass_72_gnovm_m42_opmachine.ao -o "$M42_DIR/pass_72" >/dev/null 2>&1; then
  G135_OUT=$("$M42_DIR/pass_72" 2>"$M42_DIR/pass_72.stderr" || true)
  if [[ -n "$G135_OUT" ]] && ! grep -q "leak" "$M42_DIR/pass_72.stderr" \
     && diff -u <(echo "$G135_OUT") <(python3 eval/ref_m42.py m42) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 136..138: M43 Phase 9 — Orthogonal Persistence, chain/ufmt Stdlibs & 1,111-File Dual-Corpus Ledger ---
M43_DIR="$TMP_BIN_DIR/m43"
rm -rf "$M43_DIR"
mkdir -p "$M43_DIR"

# Gate 136: Non-vacuous formal verification of `packages/gnovm` (>= 370 proven obligations incl. persist.ao PkgID/HIV/DidUpdate/Banker theorems)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 370 --dep-cert "$AVL_CERT" packages/gnovm "$GNOVM_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m43.py cert "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 137: Orthogonal Persistence (DidUpdate/FinalizeRealmTransaction/StorageDiffs) + chain/runtime/banker/ufmt stdlibs suite (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$AVL_CERT" --dep-cert "$GNOVM_CERT" eval/tests/pass_73_gnovm_m43_persist.ao -o "$M43_DIR/pass_73" >/dev/null 2>&1; then
  G137_OUT=$("$M43_DIR/pass_73" 2>"$M43_DIR/pass_73.stderr" || true)
  if [[ -n "$G137_OUT" ]] && ! grep -q "leak" "$M43_DIR/pass_73.stderr" \
     && diff -u <(echo "$G137_OUT") <(python3 eval/ref_m43.py m43) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 138: Expanded 1,111-file dual-corpus upstream conformance ledger (>= 630 Clean, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m43.py ledger "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 139..140: M44 Phase 9 Finale — Native Proof-Carrying Gno Smart Contracts (`gnoprove`) & Full aion.land BFT2 Integration ---
M44_DIR="$TMP_BIN_DIR/m44"
rm -rf "$M44_DIR"
mkdir -p "$M44_DIR"

# Gate 139: Non-vacuous formal verification of `packages/gnovm` (>= 430 proven obligations incl. meta-verified gnoprove.ao interval-prover theorems)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 430 --dep-cert "$AVL_CERT" packages/gnovm "$GNOVM_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m44.py cert "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 140: End-to-end proof-carrying Gno realm deployment, buggy contract rejection, 4-validator BFT2 finality, Merkle cert proof & aionweb badge (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M37_CERT_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$CRYPTO_CERT" --dep-cert "$BINARY_CERT" --dep-cert "$AVL_CERT" --dep-cert "$TM2_CERT" --dep-cert "$GNOVM_CERT" --dep-cert "$AIONLAND_CERT" eval/tests/pass_74_gnovm_m44_gnoprove.ao -o "$M44_DIR/pass_74" >/dev/null 2>&1; then
  G140_OUT=$("$M44_DIR/pass_74" 2>"$M44_DIR/pass_74.stderr" || true)
  if [[ -n "$G140_OUT" ]] && ! grep -q "leak" "$M44_DIR/pass_74.stderr" \
     && diff -u <(echo "$G140_OUT") <(python3 eval/ref_m44.py m44) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# --- Gates 141..142: M45 — 95%+ Interrealm Parity (218/226 = 96.5% Clean) & 2,284-File Dual-Corpus Ledger ---
# Gate 141: Non-vacuous formal verification of `packages/gnovm` (>= 440 proven obligations)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 ]] \
   && ./bin/aionc verify-cert --min-obligations 440 --dep-cert "$AVL_CERT" packages/gnovm "$GNOVM_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m45.py cert "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 142: 2,284-file dual-corpus upstream conformance ledger (>= 2,000 files, >= 1,200 Clean, >= 215/226 [95%+] #6495+#6580 Clean, 64/64 M39-tier, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m45.py ledger "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 143..145: M46 — 100% #6495+#6580 Interrealm Parity (226/226 Clean) & Certified Core Stdlibs (std/{strings,strconv,fmt,sort}) ---
M46_DIR="$TMP_BIN_DIR/m46"
rm -rf "$M46_DIR"
mkdir -p "$M46_DIR"
STRINGS_CERT="$M46_DIR/strings.cert.json"
STRCONV_CERT="$M46_DIR/strconv.cert.json"
FMT_CERT="$M46_DIR/fmt.cert.json"
SORT_CERT="$M46_DIR/sort.cert.json"
M46_CERTS_OK=0

# Gate 143: Certified std/{strings,strconv,fmt,sort} (>= 45 combined proven obligations, all status=proven)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && ./bin/aionc check --emit-cert "$STRINGS_CERT" src/stdlib/strings >/dev/null 2>&1 \
   && ./bin/aionc check --emit-cert "$STRCONV_CERT" src/stdlib/strconv >/dev/null 2>&1 \
   && ./bin/aionc check --emit-cert "$FMT_CERT" src/stdlib/fmt >/dev/null 2>&1 \
   && ./bin/aionc check --emit-cert "$SORT_CERT" src/stdlib/sort >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --min-obligations 8 src/stdlib/strings "$STRINGS_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --min-obligations 15 src/stdlib/strconv "$STRCONV_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --min-obligations 10 src/stdlib/fmt "$FMT_CERT" >/dev/null 2>&1 \
   && ./bin/aionc verify-cert --min-obligations 10 src/stdlib/sort "$SORT_CERT" >/dev/null 2>&1 \
   && python3 eval/ref_m46.py certs "$STRINGS_CERT" "$STRCONV_CERT" "$FMT_CERT" "$SORT_CERT" >/dev/null 2>&1; then
  M46_CERTS_OK=1
  PASSED=$((PASSED + 1))
fi

# Gate 144: End-to-end std/{strings,strconv,fmt,sort} execution suite (0 Perceus RC leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M46_CERTS_OK" -eq 1 ]] \
   && ./bin/aionc build --dep-cert "$STRINGS_CERT" --dep-cert "$STRCONV_CERT" --dep-cert "$FMT_CERT" --dep-cert "$SORT_CERT" eval/tests/pass_75_m46_stdlib_core.ao -o "$M46_DIR/pass_75" >/dev/null 2>&1; then
  G144_OUT=$("$M46_DIR/pass_75" 2>"$M46_DIR/pass_75.stderr" || true)
  if [[ -n "$G144_OUT" ]] && ! grep -q "leak" "$M46_DIR/pass_75.stderr" \
     && diff -u <(echo "$G144_OUT") <(python3 eval/ref_m46.py stdlib) >/dev/null 2>&1; then
    PASSED=$((PASSED + 1))
  fi
fi

# Gate 145: 100.0% #6495+#6580 Interrealm Parity (226/226 Clean) across 2,284-file vendored dual-corpus ledger (>= 1,280 Clean, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m46.py ledger "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 146..148: M47 — Native bool/implication + SMT-LIB2/Z3 Verifier, TrustSummary & 5/5 Anti-Fraud Mutation Testing ---
# Gate 146: Certs carry `aion-lia-smt-v2` + transparent `trust_summary` with real native-bool production guards proven
TOTAL=$((TOTAL + 1))
if [[ "$M37_CERT_OK" -eq 1 ]] \
   && python3 eval/ref_m47.py certs "$GNOVM_CERT" "$TM2_CERT" "$AIONLAND_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 147: `aionc emit-smt` emits valid balanced SMT-LIB2 (QF_LIA) queries across gnovm + tm2 + aionland
TOTAL=$((TOTAL + 1))
if [[ "$M37_CERT_OK" -eq 1 ]] \
   && python3 eval/ref_m47.py smt "$AVL_CERT" "$CRYPTO_CERT" "$BINARY_CERT" "$TM2_CERT" "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 148: Anti-fraud mutation testing kills 5/5 real security bugs injected into live gnovm/tm2/aionland code with sound counterexamples
TOTAL=$((TOTAL + 1))
if [[ "$M37_CERT_OK" -eq 1 ]] \
   && python3 eval/ref_m47.py mutations "$AVL_CERT" "$CRYPTO_CERT" "$BINARY_CERT" "$TM2_CERT" "$GNOVM_CERT" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 149..151: M48 — Native Fixed-Width Integers (i8..u64), IEEE-754 f64 & GnoVM Numerics/Slicing/Math Parity ---
# Gate 149: Native fixed-width integers (i8..u64), proven bit-width contracts, IEEE-754 f64 ops, 0 Perceus leaks
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m48.py 149 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 150: Prover catches invalid fixed-width u8+u8 <= 509 contract with exact counterexample {a:255, b:255}
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m48.py 150 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 151: Full 2,284-file GnoVM ledger verified with >= 1,340 Clean (+62 net since M46), 226/226 interrealm, 0 drift
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m48.py 151 "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 152..154: M49 — Fast Non-Atomic Perceus RC + `aion.mod` Cert Cache + `aionc test` ---
# Gate 152: Single-threaded non-atomic Perceus RC achieves >= 1.25x speedup over --atomic-rc (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m49.py 152 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 153: `aion.mod` module imports + zero-flag check/build/test + `.aion/certs/` hash cache & invalidation
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m49.py 153 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 154: `aionc test` passes all stdlib `*_test.ao` suites (0 leaks) and fails on broken assertions
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m49.py 154 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 155..157: M50 (`v0.7.0`) — Certified `std/{bigint,hex,base64,time}`, #6344 Lift & Honest Reports ---
# Gate 155: `std/{bigint,hex,base64,time}` all emit status=proven certs (>= 35 obs) and 8/8 stdlib test suites pass (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m50.py 155 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 156: Full 2,284-file GnoVM ledger passes with >= 1,350 Clean (1,354/2,284), 226/226 interrealm, 0 drift, 0 leaks
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m50.py 156 "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 157: DESIGN.md, CONFORMANCE.md, and BENCHMARKS.md verified consistent with live ledger & certs
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m50.py 157 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 158..160: M51 — Ref[T] Runtime Exclusivity, CoW Slices/Maps & `with [mut]` Scoped Projections ---
# Gate 158: Ref[T] runtime exclusivity passes valid reborrow/downgrade/multi-reader patterns (0 leaks) & traps 4/4 alias violations
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m51.py 158 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 159: True CoW value semantics on []T slices & Map[K,V] (push, index-assign, map_set, map_del, mut params, 0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m51.py 159 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 160: Scoped projections (`with [mut] v := target { ... }`) pass in-place + CoW & reject 3/3 static alias/escape errors
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m51.py 160 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 161..163: M52 — Checked Trapping Arithmetic, Transitive @pure & Prover-Tier Honesty ---
# Gate 161: Checked integer arithmetic traps overflow & div/mod-by-zero (7/7 runtime traps + static 10/0 E301)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m52.py 161 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 162: @pure transitive side-effect enforcement (4/4 direct & transitive E106_IMPURE_EFFECT rejections)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m52.py 162 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 163: Prover-tier honesty — per-obligation solver field, prover_info in certs & `aionc check --report`
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m52.py 163 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 164..166: M53 — Capability Tickets & Determinism by Default ---
# Gate 164: First-class capability tickets (OS, Dir, Net, Clock, Rand, Spawn, IO), replayable Rand & Dir sandbox traps (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m53.py 164 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 165: Static capability enforcement (6/6 ambient effect & forge rejections with E107_CAPABILITY_MISSING/FORGE)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m53.py 165 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 166: Supply-chain defense — `aion.mod` (`caps strict`) blocks ambient I/O in imported packages (even with pre-built certs)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m53.py 166 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gates 167..168: M54 — Kernel-Enforced Dir O_NOFOLLOW Symlink Sandbox & Strict-Caps gnovm/stdlib ---
# Gate 167: Dir rejects 5/5 symlink-escape attacks via openat(O_NOFOLLOW) and passes valid ops (0 leaks)
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m54.py 167 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# Gate 168: Strict-caps locked on packages/gnovm, apps/gnovm-runner (main(os OS)), and all 13 pure stdlib packages
TOTAL=$((TOTAL + 1))
if [[ "$BUILD_OK" -eq 1 ]] \
   && python3 eval/ref_m54.py 168 >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gate 169: M55 — Short-Circuit &&/|| RC Fix & GnoVM #6344 Lift (>= 1,500 / 2,284 Clean) ---
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m55.py 169 "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

# --- Gate 170: M56 — GnoVM 1:1 Runtime + #6344 Parity Lift (>= 1,700 / 2,284 Clean, 363/363 compile) ---
TOTAL=$((TOTAL + 1))
if [[ "$M32_CERT_OK" -eq 1 && -x "$M33_DIR/gnovm_runner" ]] \
   && python3 eval/ref_m56.py 170 "$M33_DIR/gnovm_runner" >/dev/null 2>&1; then
  PASSED=$((PASSED + 1))
fi

END_MS=$(python3 -c 'import time; print(int(time.time()*1000))')
COMPILE_MS=$((END_MS - START_MS))

if [[ "$TOTAL" -gt 0 ]]; then
  METRIC=$(python3 -c "print(f'{$PASSED / $TOTAL:.4f}')")
else
  METRIC="0.0000"
fi

MILESTONE_MET="false"
if [[ "$BUILD_OK" -eq 1 && "$TOTAL" -ge 170 && "$PASSED" -eq "$TOTAL" && "$COMPILE_MS" -le "$MAX_COMPILE_MS" ]]; then
  MILESTONE_MET="true"
fi

if [[ "$MILESTONE_ONLY" -eq 1 ]]; then
  [[ "$MILESTONE_MET" == "true" ]] && exit 0 || exit 1
fi

echo "BUILD_OK=$BUILD_OK"
echo "PASSED=$PASSED"
echo "TOTAL=$TOTAL"
echo "METRIC=$METRIC"
echo "FFI_NS_PER_CALL=$FFI_NS_PER_CALL"
echo "TOK_PER_SEC=$TOK_PER_SEC"
echo "LLM4_TOK_PER_SEC=$LLM4_TOK_PER_SEC"
echo "LLM_FULL_TOK_PER_SEC=$LLM_FULL_TOK_PER_SEC"
echo "KV_DECODE_TOK_PER_SEC=$KV_DECODE_TOK_PER_SEC"
echo "LLM_NS_TOK_PER_SEC=$LLM_NS_TOK_PER_SEC"
echo "COMPILE_MS=$COMPILE_MS"
echo "MILESTONE_MET=$MILESTONE_MET"
