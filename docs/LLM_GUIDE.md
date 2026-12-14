# Aion AI / LLM Stack Guide (Plain-English Walkthrough) *(Experimental)*

> **Status: Experimental.** `packages/nn`, `packages/llm`, `std/ml`, and GPU/MLIR/CUDA/Metal lowering backends are experimental and outside Aion's frozen core surface (`SPEC.md`).

This guide maps Aion's pure-Aion neural network & LLM packages (`packages/nn` and `packages/llm`) onto simple visual diagrams and plain-English definitions.

---

## 1. Big Picture: How a Transformer Flows (Left → Right)

Every Decoder-Only LLM is a conveyor belt running **left to right**: a token ID enters on the left, becomes a dense vector (`hidden_size` floats), passes through `L` identical hidden layers, and produces next-token scores (`logits`) on the right.

```mermaid
flowchart LR
    IN["Input\nCurrent Token ID"] --> EMB["Token Embedding\ntok_emb"]
    subgraph HIDDEN["Hidden Layers (layers[0 .. L-1])"]
        direction LR
        L0["Layer 0"] --> L1["Layer 1"] --> L2["Layer 2"] --> L3["Layer 3"]
    end
    EMB --> L0
    L3 --> NORM["Final RMSNorm\nfinal_norm"]
    NORM --> HEAD["LM Head\nlm_head"]
    HEAD --> OUT["Output\nNext-Token Logits"]
    OUT -. "Autoregressive Loop: feed predicted token back in" .-> IN
```

* **Inference (generation):** flows **Left → Right** one token at a time (caching past `K/V` vectors in `PagedKVCache`).
* **Training (backpropagation):** runs **Left → Right** to compute loss, then walks **Right → Left** via the chain rule (`nn.backward`) to update every layer's weights (`nn.adamw_step`).

### Inside ONE Hidden Layer (`TransformerBlock` / `LayerWeights`)

```mermaid
flowchart LR
    X_IN["Input Vector x"] --> ATTN["1. Self-Attention\nRMSNorm -> Q/K/V + RoPE -> Causal Attn -> Wo"]
    ATTN --> PLUS1["(+) Residual Add"]
    X_IN -. "Skip Highway" .-> PLUS1
    PLUS1 --> MLP["2. SwiGLU MLP\nRMSNorm -> SiLU(Gate) * Up -> Down"]
    MLP --> PLUS2["(+) Residual Add"]
    PLUS1 -. "Skip Highway" .-> PLUS2
    PLUS2 --> X_OUT["Output Vector x"]
```

---

## 2. PyTorch-Style Neural Networks with `packages/nn`

Instead of hand-writing backward calculus, `packages/nn` provides a standalone, zero-dependency, SMT-proven reverse-mode autograd engine (`ParamStore` + `Tape` + composable layers + `AdamW`):

* [packages/nn/autograd.ao](../packages/nn/autograd.ao) — `ParamStore`, `Tape`, `backward`, and 15 differentiable ops accelerated by `GPU` (`sgemm`, `sgemm_nt`, `sgemm_tn`, multi-core `causal_attn_fwd`/`bwd`).
* [packages/nn/layers.ao](../packages/nn/layers.ao) — `Linear`, `Embedding`, `RMSNorm`, `SwiGLU`, `CausalSelfAttention`, `TransformerBlock`, and `LoRALinear`.
* [packages/nn/optim.ao](../packages/nn/optim.ao) — `AdamW`, `SGD`, `grad_norm`, `cosine_lr`, `params_sha256`, and standard `.safetensors` export.
* [apps/aion-nn-demo/main.ao](../apps/aion-nn-demo/main.ao) — Runnable showcase (2-layer XOR MLP + ~45-line 4-layer Transformer LLM).

```bash
# Build, prove, test (0 leaks), and run XOR MLP + 4-layer Transformer demo
make nn-demo

# Train a 1.8M-parameter Shakespeare model from scratch (2,500 steps, ~2.8 min on Apple Silicon)
make train-shakespeare

# Verify exact (< 1e-6) numerical parity against PyTorch autograd
python3 eval/verify_nn_parity.py
```

---

## 3. Plain-English Glossary

* **Token / Vocab (`vocab_size`)**: Integer ID representing a character or subword; the vocab is the full table of allowed IDs.
* **Embedding (`tok_emb`)**: Lookup table mapping each token ID to a dense vector (`hidden_size` floats).
* **RMSNorm (`attn_norm`, `ffn_norm`, `final_norm`)**: Rescales a vector by its root-mean-square magnitude so activations stay numerically stable across deep layers.
* **Q / K / V & Self-Attention**: Query ("what am I looking for?"), Key ("what label does each past token have?"), Value ("what info does it carry?"). Mixes relevant context from past tokens.
* **GQA (`n_kv_heads < n_heads`)**: Multiple Query heads share fewer Key/Value heads to save KV-cache memory.
* **RoPE (`use_rope`)**: Rotates Q/K vectors by position-dependent angles so Attention knows token distances.
* **Causal Mask**: Prevents token `t` from attending to future tokens `> t`.
* **Paged KV-Cache (`packages/llm/kv_cache.ao`)**: Caches past K/V vectors in fixed-size physical memory pages with O(1) Copy-on-Write prefix sharing.
* **Residual Connection (`x = x + delta`)**: Adds each sub-layer's update onto the input vector so gradients flow cleanly through deep networks.
* **SwiGLU MLP (`w_gate`, `w_up`, `w_down`)**: Per-token nonlinear processing: `down(SiLU(gate(x)) * up(x))`.
* **Logits & Softmax**: Raw per-token scores converted into probabilities summing to 1.
* **Cross-Entropy Loss**: `-log(probability assigned to the true next token)`. Lower = better predictions.
* **Backpropagation (`nn.backward`)**: Chain-rule reverse pass computing how each weight should move to reduce loss.
* **AdamW & Grad Clipping**: Adaptive momentum optimizer with weight decay and global L2 norm safety cap.
* **LoRA (`LoRALinear`)**: Freezes base weights and trains tiny low-rank matrices `A` and `B` for fast adaptation.
