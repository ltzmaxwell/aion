#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

PY="/Users/maxwell/miniconda3/envs/dl_env/bin/python3"
if [ ! -x "$PY" ]; then
    PY="$(command -v python3)"
fi

echo "================================================================"
echo " AION EVOLUTIONARY LLM SUITE (M71 - M76) FULL VERIFICATION GATE"
echo "================================================================"

echo "[1/7] Building aionc & running Go compiler/prover/SSA/backend unit tests..."
make aionc
GOCACHE=/tmp/aion-gocache /usr/local/go/bin/go test -C src ./...

echo "[2/7] Certifying packages/nn, packages/llm, and packages/rl under --strict-caps (100% proven)..."
mkdir -p bin/.certs
./bin/aionc check --strict-caps --emit-cert bin/.certs/avl.cert.json src/stdlib/avl
./bin/aionc check --strict-caps --emit-cert bin/.certs/errors.cert.json src/stdlib/errors
./bin/aionc check --strict-caps --emit-cert bin/.certs/utf8.cert.json src/stdlib/utf8
./bin/aionc check --strict-caps --dep-cert bin/.certs/errors.cert.json --dep-cert bin/.certs/utf8.cert.json --emit-cert bin/.certs/json.cert.json src/stdlib/encoding/json

NN_REP=$(./bin/aionc check --strict-caps --report --emit-cert bin/.certs/nn.cert.json packages/nn)
echo "  packages/nn:  $NN_REP"
echo "$NN_REP" | grep -q "status=proven"
echo "$NN_REP" | grep -q "unknown=0"
./bin/aionc verify-cert --min-obligations 90 packages/nn bin/.certs/nn.cert.json

LLM_REP=$(./bin/aionc check --strict-caps \
    --dep-cert bin/.certs/nn.cert.json \
    --dep-cert bin/.certs/errors.cert.json \
    --dep-cert bin/.certs/utf8.cert.json \
    --dep-cert bin/.certs/json.cert.json \
    --report --emit-cert bin/.certs/llm.cert.json packages/llm)
echo "  packages/llm: $LLM_REP"
echo "$LLM_REP" | grep -q "status=proven"
echo "$LLM_REP" | grep -q "unknown=0"
./bin/aionc verify-cert --min-obligations 80 \
    --dep-cert bin/.certs/nn.cert.json \
    --dep-cert bin/.certs/errors.cert.json \
    --dep-cert bin/.certs/utf8.cert.json \
    --dep-cert bin/.certs/json.cert.json \
    packages/llm bin/.certs/llm.cert.json

RL_REP=$(./bin/aionc check --strict-caps \
    --dep-cert bin/.certs/avl.cert.json \
    --dep-cert bin/.certs/errors.cert.json \
    --dep-cert bin/.certs/utf8.cert.json \
    --dep-cert bin/.certs/json.cert.json \
    --report --emit-cert bin/.certs/rl.cert.json packages/rl)
echo "  packages/rl:  $RL_REP"
echo "$RL_REP" | grep -q "status=proven"
echo "$RL_REP" | grep -q "unknown=0"
./bin/aionc verify-cert --min-obligations 14 \
    --dep-cert bin/.certs/avl.cert.json \
    --dep-cert bin/.certs/errors.cert.json \
    --dep-cert bin/.certs/utf8.cert.json \
    --dep-cert bin/.certs/json.cert.json \
    packages/rl bin/.certs/rl.cert.json

./bin/aionc test --strict-caps packages/nn
./bin/aionc test packages/llm
./bin/aionc test packages/rl

echo "[3/7] Building strict-caps aion-serve (CPU/Accelerate + Metal) & running M72 PyTorch parity..."
./bin/aionc build --strict-caps \
    --dep-cert bin/.certs/nn.cert.json \
    --dep-cert bin/.certs/errors.cert.json \
    --dep-cert bin/.certs/utf8.cert.json \
    --dep-cert bin/.certs/json.cert.json \
    --dep-cert bin/.certs/llm.cert.json \
    apps/aion-serve/main.ao -o ./bin/aion-serve
./bin/aionc build --target=metal --strict-caps \
    --dep-cert bin/.certs/nn.cert.json \
    --dep-cert bin/.certs/errors.cert.json \
    --dep-cert bin/.certs/utf8.cert.json \
    --dep-cert bin/.certs/json.cert.json \
    --dep-cert bin/.certs/llm.cert.json \
    apps/aion-serve/main.ao -o ./bin/aion-serve-metal
"$PY" eval/verify_m72_llm_parity.py

echo "[4/7] Building & running M73 ultra-dense deterministic RLVR sandbox benchmark..."
./bin/aionc build --strict-caps \
    --dep-cert bin/.certs/avl.cert.json \
    --dep-cert bin/.certs/errors.cert.json \
    --dep-cert bin/.certs/utf8.cert.json \
    --dep-cert bin/.certs/json.cert.json \
    --dep-cert bin/.certs/rl.cert.json \
    apps/aion-rl-bench/main.ao -o ./bin/aion-rl-bench
RL_OUT=$(./bin/aion-rl-bench 5000 2>&1)
echo "$RL_OUT"
echo "$RL_OUT" | grep -qi "leak" && { echo "ERROR: Perceus leak in aion-rl-bench"; exit 1; }
RPS=$(echo "$RL_OUT" | grep -o 'rollouts_per_sec=[0-9]*' | cut -d= -f2)
if [ "$RPS" -lt 1000 ]; then
    echo "ERROR: rollouts_per_sec=$RPS < 1000"
    exit 1
fi

echo "[5/7] Verifying M74/M75 single-source Typed SSA -> Metal MSL / MLIR / CUDA lowering..."
SSA_OUT=$(./bin/aionc emit-ssa packages/llm/kernels.ao)
MSL_OUT=$(./bin/aionc emit-metal packages/llm/kernels.ao)
MLIR_OUT=$(./bin/aionc emit-mlir packages/llm/kernels.ao)
CUDA_OUT=$(./bin/aionc emit-cuda packages/llm/kernels.ao)
echo "$SSA_OUT"  | grep -q "noalias @reuse_inplace"
echo "$SSA_OUT"  | grep -q "kind=parallel"
echo "$MSL_OUT"  | grep -q "kernel void swiglu_kernel"
echo "$MLIR_OUT" | grep -q "scf.parallel"
echo "$MLIR_OUT" | grep -q "math.exp"
echo "$CUDA_OUT" | grep -q "__global__ void swiglu_kernel"
echo "$CUDA_OUT" | grep -q "__restrict__"
echo "  Single-source @kernel lowering verified across SSA, Metal MSL, MLIR, and CUDA!"

echo "[6/7] Building & running M76 closed-loop verified LoRA + GRPO post-training..."
./bin/aionc build --strict-caps \
    --dep-cert bin/.certs/nn.cert.json \
    --dep-cert bin/.certs/avl.cert.json \
    --dep-cert bin/.certs/errors.cert.json \
    --dep-cert bin/.certs/utf8.cert.json \
    --dep-cert bin/.certs/json.cert.json \
    --dep-cert bin/.certs/llm.cert.json \
    --dep-cert bin/.certs/rl.cert.json \
    apps/aion-rlvr-train/main.ao -o ./bin/aion-rlvr-train

TMP_GRPO=$(mktemp -d /tmp/aion_m76_XXXXXX)
trap 'rm -rf "$TMP_GRPO"' EXIT
"$PY" - "$TMP_GRPO" <<'PYEOF'
import os, sys, torch
from safetensors.torch import save_file
td = sys.argv[1]
torch.manual_seed(2026)
C, I, H, KV, D, V = 64, 128, 8, 2, 8, 128
w = {
    "model.embed_tokens.weight": torch.randn(V, C) * 0.1,
    "model.norm.weight": torch.ones(C),
    "lm_head.weight": torch.randn(V, C) * 0.1,
}
for l in range(2):
    p = f"model.layers.{l}."
    w[p + "input_layernorm.weight"] = torch.ones(C)
    w[p + "post_attention_layernorm.weight"] = torch.ones(C)
    w[p + "self_attn.q_proj.weight"] = torch.randn(H * D, C) * 0.1
    w[p + "self_attn.k_proj.weight"] = torch.randn(KV * D, C) * 0.1
    w[p + "self_attn.v_proj.weight"] = torch.randn(KV * D, C) * 0.1
    w[p + "self_attn.o_proj.weight"] = torch.randn(C, H * D) * 0.1
    w[p + "self_attn.q_norm.weight"] = torch.ones(D)
    w[p + "self_attn.k_norm.weight"] = torch.ones(D)
    w[p + "mlp.gate_proj.weight"] = torch.randn(I, C) * 0.1
    w[p + "mlp.up_proj.weight"] = torch.randn(I, C) * 0.1
    w[p + "mlp.down_proj.weight"] = torch.randn(C, I) * 0.1
save_file(w, os.path.join(td, "qwen_f32.safetensors"))
PYEOF

GRPO_OUT=$(./bin/aion-rlvr-train "$TMP_GRPO" qwen_f32.safetensors 20 2>&1)
echo "$GRPO_OUT"
echo "$GRPO_OUT" | grep -qi "leak" && { echo "ERROR: Perceus leak in aion-rlvr-train"; exit 1; }
echo "$GRPO_OUT" | grep -q "top1_final=42"

echo "[7/7] Regression check on existing certified stdlibs & packages/gnovm..."
./bin/aionc test src/stdlib/ml src/stdlib/avl src/stdlib/encoding/json src/stdlib/slices src/stdlib/maps src/stdlib/result
make gnovm

echo "================================================================"
echo " ALL M71-M76 EVOLUTIONARY LLM GATES PASSED WITH 0 REGRESSIONS!"
echo "================================================================"
