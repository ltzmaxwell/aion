# Active Milestone: M17 — North Star Finale: Full End-to-End 4-Layer Transformer Language Model in Pure Aion

**Status:** COMPLETED (63/63 Green — North Star Reached)
**Do not modify this file during an autoresearch run.**

## Goal
Fulfill the Aion North Star end-to-end: train a 4-layer Transformer-class decoder-only Transformer in pure Aion with zero GC, inline verified contracts (including relational contracts & loop invariants), pinned package proof certificates (`std/ml` + `packages/nn`), single-pass 39-parameter reverse-mode AD, bf16 `.safetensors` checkpointing, `O(T)` KV-cached autoregressive decoding, and single-source lowering across CPU/BLAS, Apple Metal GPU, MLIR `linalg`, and Huawei Ascend BiShengIR HIVM.

## New Surface
- `src/stdlib/ml/sched.ao`: add relational `decay_steps(warmup_steps: i64, total_steps: i64) -> i64 requires warmup_steps >= 0 && total_steps >= warmup_steps + 1 ensures result >= 1`.
- `packages/nn/arch.ao`: add relational `gqa_head_slack(n_q: i64, n_kv: i64) -> i64 requires n_q >= n_kv && n_kv >= 1 ensures result >= 0`.
- `packages/nn/model.ao`: add `@pure fn lm4_loss` — reusable 4-layer Transformer-class decoder-only Transformer (39 trainable tensors: `wte`, 4× GQA+QK-Norm+RoPE+SwiGLU+`1/√2` residual blocks, `lnf`, `lm_head`) with `requires n_q >= n_kv && n_kv >= 1`.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 60 M1–M16 gates remain green.
3. **M17 North Star gates (`PASSED == TOTAL`, `TOTAL >= 63`):**
   - **Gate 61:** `pass_41_north_star_llm4_e2e.ao` emits a `"proven"` cert pinning both `ml` and `nn` with verified loop `invariant` (`eval/ref_m17.py nscert`), trains the 4-layer Transformer LM for 12 steps on `/tmp/aion_m17_train.bin` using 39-param `value_and_grads` + AdamW in `region step_arena`, drops both train & held-out val loss by >45%, saves/reloads bf16 `.safetensors`, generates 12 tokens via 4-layer `O(T)` KV cache (`eval/ref_m17.py northstar`), has 0 RC leaks, and achieves `LLM_NS_TOK_PER_SEC >= 2000.0`.
   - **Gate 62:** `pass_42_nn_all_targets.ao` lowers single-source to MLIR (`linalg.generic` + `math.rsqrt` + `math.exp`), Metal MSL (parallel tree-sum reduction + SwiGLU), and Ascend HIVM (`hivm.hir.load`/`vreduce`/`vexp`/`store`), and executes both `@kernel`s and `packages/nn` GEMMs under `--target=metal` (GPU + CPU fallback) matching `eval/ref_m17.py alltargets` with 0 RC leaks.
   - **Gate 63:** Upgraded `src/stdlib/ml` and `packages/nn` emit `"proven"` certs with relational `ensures` (`eval/ref_m17.py stdlibcerts`), and `pass_43_stdlib_audit.ao` passes `aionc port-eval --json --blas --tol 1e-4` against `eval/ref_m17.py audit` (`count==27`, `rc_leaks==0`).
4. Full evaluation completes in `<= 55000 ms` (`COMPILE_MS <= 55000`).
