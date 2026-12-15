# Deterministic & Verifiable AI Inference (Zero-ZK Fraud Proofs) *(Experimental)*

> **Status: Experimental.** `packages/llm`, `packages/nn`, and `aionc sim` are experimental components outside Aion's frozen core specification (`SPEC.md`); APIs and numerical/wire formats may evolve. Cross-architecture bit-identity currently relies on C `libm` transcendentals (`exp`) and is CI-tested on x86_64 Linux and arm64 macOS independently.

> **In One Sentence:** Aion runs Transformer inference **bit-for-bit identically** whether on 1 machine or split across multiple nodes over a network — and catches a cheating worker by re-running **only 1 layer** instead of slow ZKML.

---

## 1. The Problem

Today's AI inference engines (PyTorch, vLLM, llama.cpp) have two major trust problems:
1. **Silent Drift:** Splitting a model across nodes or changing execution details alters floating-point rounding — the same model + prompt + seed produces different logits and tokens.
2. **You Can't Verify Remote Workers:** If you pay a remote node or AI oracle to run an open-weight model (Qwen, Llama, DeepSeek), it could secretly swap in a tiny cheap model to save GPU cost. Proving honest execution with **ZKML** is ~10,000x too slow for real LLMs.

## 2. How Aion Solves It

Because Aion is deterministic by default (exact IEEE-754 arithmetic, no `-ffast-math`, deterministic memory & sampling), two honest runs of the same model produce **identical raw floating-point bits at every single layer**:

```mermaid
flowchart LR
    H0["Token Embedding<br/>(SHA-256 of f32 bits)"] --> L0["Layer 0..1 (Node 0)<br/>Hash each layer output"]
    L0 -->|Lossless IEEE-754 hex over Net| L2["Layer 2..3 (Node 1)<br/>Hash each layer output"]
    L2 --> R["Merkle Trace Root +<br/>Ed25519 Signed Receipt"]
    R -->|Dispute between A &amp; B| B["Binary Search O(log2 L)<br/>Pinpoint first divergent layer k"]
    B --> V["Re-run ONLY Layer k<br/>Mathematically catch cheater"]
```

1. **Per-Layer Bit Hashing (`hash_f32_bits`):** After each Transformer layer, Aion hashes the exact IEEE-754 `u32` bits of every `f32` activation (normalizing `-0.0` → `+0.0`) with SHA-256, builds a **Merkle Trace Root**, and signs an Ed25519 **`InferenceReceipt`**.
2. **Bit-Exact Distributed Pipeline:** Splitting layers across Node 0 (`layers 0..1`) and Node 1 (`layers 2..3`) streams lossless IEEE-754 bits over `Net` and produces the **exact same `trace_root` and token** as running all layers locally.
3. **Zero-ZK 1-Layer Fraud Proof (`bisect_dispute_layer` + `verify_single_layer_fraud`):** If Worker A and Worker B return different receipts, a formally proven binary search finds the exact first layer `k` where their hashes diverge in $\log_2(L)$ steps (e.g., 5 steps for a 32-layer LLM!). A verifier re-executes **only layer `k`** to prove mathematically who cheated.

---

## 3. Run It & Read the Output

### Run the 3-in-1 Verifiable Inference Demo (~8 seconds)
```bash
./bin/aionc sim --seed 42 --drop-bps 1500 --delay-ms 5..30 apps/llm-verify-sim/main.ao
```

**What the output means:**
```text
aionc sim PASS: 1/1 seeds passed in 8794 ms (0 Perceus RC leaks)
VERIFIABLE_LLM_OK token=46 trace_root=0ca6a805ce526024 pipeline_parity=EXACT fraud_layer=2 bisect_steps=2 verdict=WORKER_B_SLASHED
```
Every field in that line proves a real property on a 4-layer GQA + RoPE + QK-Norm + SwiGLU Transformer:
* **`token=46` & `trace_root=0ca6a805ce526024`:** Local inference ran twice and produced bit-identical logits, token, Merkle root, and valid Ed25519 signature.
* **`pipeline_parity=EXACT`:** Node 0 ran layers `0..1` and streamed hidden states over `Net` (through **15% simulated packet drops**!) to Node 1 running layers `2..3`. The distributed 2-node run matched the 1-node local `trace_root` and every layer hash **bit-for-bit**.
* **`fraud_layer=2 bisect_steps=2 verdict=WORKER_B_SLASHED`:** Worker B secretly nudged 1 weight in layer 2 by `+0.05`. The formally proven bisector isolated layer `2` in **2 steps** ($\log_2 4 = 2$), re-executed **only layer 2**, and mathematically proved Worker B cheated.
* **`0 Perceus RC leaks`:** Zero garbage collector and zero leaked allocations.

### Stress-Test Across 50 Chaos Seeds
```bash
./bin/aionc sim --seeds 1..50 --drop-bps 1500 --delay-ms 5..30 apps/llm-verify-sim/main.ao
# -> aionc sim PASS: 50/50 seeds passed (0 Perceus RC leaks)
```

---

## 4. Key Files
* [`packages/llm/verifiable.ao`](../packages/llm/verifiable.ao) — Bit-exact codec, Merkle trace root, Ed25519 `InferenceReceipt`, formally proven $\log_2(L)$ bisection (`bisect_mid`, `bisect_step`, `bisect_dispute_layer` — verified live in native Viper Silicon alongside 12 KV-cache/GQA/FSM/dataset core functions in `packages/llm`: 16/16 verified, `overflow=true vacuity=true strict_ai=true`), and 1-layer adjudicator (`status: "proven"` under `--strict-caps`).
* [`packages/llm/verifiable_test.ao`](../packages/llm/verifiable_test.ao) — Unit tests (`./bin/aionc test packages/llm`).
* [`apps/llm-verify-sim/main.ao`](../apps/llm-verify-sim/main.ao) — End-to-end 2-node pipeline + fraud proof demo.
* **AI-Authored Code Verification & Proof-Synthesis Loop:** For verifying AI-generated Aion services end-to-end with native Tier-2 Viper Silicon/Carbon proofs, Z3 counterexamples, Houdini loop-invariant synthesis (`aionc prove-assist`, `aion_viper_assist`), AST spec mutation testing (`aionc check --viper --viper-mutate`, `aion_viper_verify`), and Ed25519-signed offline-verifiable certificates (`aionc cert keygen`, `aionc verify-cert --pubkey --offline`), see [`docs/CASE_STUDY_AI_CLEARING.md`](CASE_STUDY_AI_CLEARING.md) and [`docs/SANDBOX.md`](SANDBOX.md).
