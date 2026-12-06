# Aion Roadmap — Milestones to the North Star

**North Star:** Train a decoder-only Transformer end-to-end in Aion with zero GC, inline verified contracts, compile-time tensor shape proofs, and single-source MLIR lowering (CPU, CUDA, Metal, Ascend NPU).

**Execution Policy:** Run `scripts/overnight.sh` for unattended multi-milestone progress. Only pause for human input when a genuine architectural pivot is required (`PAUSE_NEEDED:` in `LEARNINGS.md`).

## Phase 1 & 2 (Completed — 28/28 Green)
- **M1 (`milestone/m1`):** Core frontend, second-class borrows (`borrow`/`mut`/`sink`), lexical `region`, symbolic `matmul` shape check, JSON diagnostics (`6/6`).
- **M2 (`milestone/m2`):** Native LLVM/Clang `-O2` backend, zero-GC Perceus RC leak check, `extern "C"` FFI (`~3 ns/call`), textual MLIR emission (`10/10`).
- **M3 (`milestone/20261205_220419`):** `f32`/`Tensor` codegen, `@kernel` -> `linalg.generic` + `@local` workgroup memrefs, tape reverse-mode `grad_x`, `RMSNorm`/`AdamW` parity (`14/14`).
- **M4 (`milestone/20261206_000617`):** End-to-end 10-step Mini-LLM training loop (`QK-Norm`, `1/√2` residual, `RMSNorm`, `cross_entropy`, `grad_x`, `AdamW` in `region step_arena`), loss `2.6336 → 0.1624`, zero leaks (`17/17`).
- **M5 (`milestone/20261206_001720`):** Compile-time interval/linear prover (`E301`/`E302` + counterexamples) and SHA-256 Truss-style proof certificates (`--emit-cert`/`verify-cert`) (`21/21`).
- **M6 (`milestone/20261206_003127`):** Real `linalg.generic` contraction raising for QKV, `aionc emit-metal` (MSL + `threadgroup`), `aionc emit-mlir --target=ascend` (BiShengIR HIVM), Accelerate `cblas_sgemm` (`25/25`).
- **M7 (`391cdc5`):** Byte-level BPE tokenizer, raw `f32` checkpoint IO (`tensor_save_f32`/`load_f32`), 2-layer Transformer training + reload parity at `10,518 tok/s` (`28/28`).

## Phase 3 (Overnight Autopilot Queue: M8–M12)
- **M8 (`7460eb7`, 32/32 green) — Modular Autodiff & Real `bf16` + Rank-N Tensors:** Support `grad_x` across nested `@pure` function calls (so Transformer layers can be written as clean reusable functions, not one giant function), add `bf16` storage/autocast with `fp32` master weights (exact Transformer precision recipe), and add rank-2/rank-3 tensor indexing (`x[t, d]`).
- **M9 (`cd40069`, 36/36 green) — Real Text-to-Transformer Pipeline (`safetensors` + Shard Data Loader + Greedy/Top-K Generation):** Implement `.safetensors` binary read/write, streaming token-shard batching, and autoregressive text generation (`generate`) from trained weights with deterministic sampling.
- **M10 (`b02f253`, 39/39 green) — Real Hardware GPU Execution (`--target=metal` Runtime Dispatch) & `tok/s` Ratchet:** Wire `aionc build --target=metal` using Objective-C Metal runtime (`newLibraryWithSource:` with clean CPU fallback if headless), and optimize 2-layer/4-layer Transformer throughput (`tok/s`) using BLAS/fused kernels. Gates: Metal dispatch parity + forced fallback, `grad_x` through `matmul_f32`, 4-layer Transformer `>= 1000 tok/s`.
- **M11 (`65097e4`, 43/43 green) — Cross-Package Proof Composition & Gno `#6495`/`#6580` Explicit State Boundaries:** Multi-file `import`, package certs (`file_hash` over relative paths), `--dep-cert` hash-pinned trust (`E306`/`E303`), certified `ensures` composition, `E104_MUT_BOUNDARY`.
- **M12 (`09028f3`, 47/47 green) — Automated Python-to-Aion Library Porting Harness (`aionc port-eval`) & Certified `std/ml`:** `aionc port-eval` differential harness, `import "std/<pkg>"`, `cos`/`sin`/`pow` (+ differentiable `cos`/`sin`/`pow`), and certified `src/stdlib/ml` (`cosine_lr_schedule`, `rope_apply`, `bucket_batch_order`, `topk_sample`).

## Phase 4 (Toward Full-Scale Transformer Training: M13+)
- **M13 (`535176e`, 51/51 green) — Full Decoder-Only Transformer Stack in Pure Aion (`packages/nn`) & Single-Pass `value_and_grads`:** Multi-head causal GQA with RoPE + QK-Norm + SwiGLU MLP + `1/√2` residual scaling + bf16 `.safetensors` checkpointing + cosine warmup AdamW + global grad clipping + single-pass multi-param `value_and_grads` (`13,540 tok/s` on 2-layer full Transformer).
- **M14 (`d445bf0`, 54/54 green) — Real Corpus Training, Micro-Batch Gradient Accumulation & `O(T)` KV-Cached Decoding:** Certified `ml.bpe_encode`, `nn.kv_step` (`O(T)` incremental KV cache), `nn.grad_accum_{1d,2d}`, multi-batch train/val perplexity drop (`3.396 -> 1.439`) + bf16 reload + 2-layer KV decode at `17,744 tok/s`.
- **M15 (`4dba1c3`, 57/57 green) — Real Hardware Metal GPU Acceleration (`--target=metal` GPU GEMM, Tree-Sum Reductions & Multi-Target SwiGLU `@kernel`):** Parallel threadgroup tree-sum reductions in MSL, `aion_metal_sgemm` dispatching 63 forward+backward GEMMs on Apple Silicon GPU, single-source SwiGLU lowering to MLIR/Metal/Ascend HIVM.
- **M16 (`082e55b`, 60/60 green) — Deeper Inline Proofs (`SPEC.md` Completion: Loop `invariant`, Path-Sensitive `if`, Relational Contracts):** Inductive loop `invariant` verification (`E308_INVARIANT_UNPROVEN` + runtime C assertions), path-sensitive `if` proving (`clamp`/`abs_i64`/`max_i64`), and relational linear facts with transitive propagation (`total >= warmup + 1`, `n_q >= n_kv`).
- **M17 (`main`, 63/63 green — NORTH STAR REACHED) — North Star Finale:** Full 4-layer decoder-only Transformer (`lm4_loss`, 39 trainable tensors, single-pass `value_and_grads`, GQA+QK-Norm+RoPE+SwiGLU+`1/√2` residual, relational & loop `invariant` proofs, pinned `std/ml` + `packages/nn` certs, train loss `3.54 -> 1.50`, held-out val `3.29 -> 1.54`, bf16 `.safetensors` reload, 4-layer `O(T)` KV-cache generation at `24,593 tok/s`, zero GC/RC leaks, single-source MLIR/Metal GPU `dispatches=2 gemms=21`/Ascend HIVM).

## Phase 5 (Aion v0.2 — Go/Gno-Evolved Systems Language & `gnoprove` Integration)
- **M18 (`main`, 66/66 green — v0.2) — Go/Gno-Evolved Syntax, `struct` Types & `aionc emit-gno` (`gnoprove` Bridge):** `func`, grouped params, `:=` / `var`, `for`, `++`/`+=`, default read-only borrow + explicit `mut`/`move`, `type T struct { ... }` with field-level proofs & borrow safety, and `aionc emit-gno` generating `gofmt`-clean `ltzmaxwell/gnoprove` contracts (`owns`/`reads`/`requires`/`ensures`/`invariant`).
- **M19 — Tagged `enum`/`match`, Slices (`[]T`) & Deterministic `Map[K, V]`** (foundation for GnoVM-class deterministic VMs and structured ML configs).
