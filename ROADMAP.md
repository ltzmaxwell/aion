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
- **M18 (`v0.2.0`, 66/66 green) — Go/Gno-Evolved Syntax, `struct` Types & `aionc emit-gno` (`gnoprove` Bridge):** `func`, grouped params, `:=` / `var`, `for`, `++`/`+=`, default read-only borrow + explicit `mut`/`move`, `type T struct { ... }` with field-level proofs & borrow safety, and `aionc emit-gno` generating `gofmt`-clean `ltzmaxwell/gnoprove` contracts (`owns`/`reads`/`requires`/`ensures`/`invariant`).

## Phase 6 (Real-World Validation — Order: 3 → 2 → 1 Vertical Slice, Unattended M19–M24)
**Phase 6 North Star:** Prove Aion on three real applications built in pure Aion — (3) a real text-trained LLM (`apps/aion-llm`), (2) a zero-GC HTTP/1.1 webserver (`apps/aion-http`), and (1) an `aion.land` vertical slice mirroring `gno.land` (`apps/aion-land`) with verified realms, deterministic state, proof certs, and `gnoprove` export. Stop and write `NORTH_STAR_REACHED` on its own line in `LEARNINGS.md` only after **M24** passes.

- **M19 (`main`, 69/69 green — Track 3: Real LLM App) — CLI Args, Text/Byte IO & `apps/aion-llm` End-to-End Training + Text Generation:**
  - Add `args_len()`, `args_get(i)`, `file_read_bytes(path)` / `file_len(path)`, `print_i64`, `print_f32`, `print_str`, `print_byte` to `aionc` (`checker.go` + `codegen_c.go`).
  - Build `apps/aion-llm/` (pure Aion v0.2 + certified `std/ml` + `packages/nn`) with a bundled real English excerpt (`apps/aion-llm/data/tiny.txt`): supports `train` (trains multi-layer Transformer on real text, drops train & held-out val loss significantly, exports `bf16` `.safetensors`) and `generate` (reloads `.safetensors` and decodes readable ASCII text via `O(T)` KV cache), `0` Perceus RC leaks, proven cert.
- **M20 (`main`, 72/72 green — Systems Foundation I) — Slices (`[]T`), `string` Ops & Exhaustive Tagged `enum`/`match`:**
  - First-class RC-owned slices `[]u8`, `[]i64`, `[]f32`, `[]str` (`slice_new`, `len`, `append`, slicing `s[lo:hi]`, indexing `s[i]`, Perceus RC cleanup with `0` leaks, bounds checking + prover `len(s)` tracking).
  - Real `str` operations (`len`, `str_slice`, `str_concat`, `str_eq`, `str_find`, `i64_to_str`, `str_to_i64`, `str_to_bytes`, `bytes_to_str`).
  - Tagged `enum Name { Variant(T), ... }` + exhaustive `match` (`E208_NON_EXHAUSTIVE_MATCH`).
- **M21 (`main`, 75/75 green — Systems Foundation II) — Deterministic `Map[K, V]` & `std/encoding` (JSON + SHA-256):**
  - Deterministic insertion/key-ordered `Map[str, i64]` and `Map[str, str]` (zero GC via Perceus RC, `0` leaks, `map_new`, `map_set`, `map_get`, `map_has`, `map_del`, `map_len`, deterministic `map_keys`).
  - Certified `src/stdlib/encoding/` with deterministic JSON serialization/escaping and pure-Aion (or zero-dep C runtime) SHA-256 hashing (`sha256_hex`) for content-addressed state roots.
- **M22 (`main`, 77/77 green — Track 2: Zero-GC Webserver) — `std/net` POSIX TCP Sockets & `apps/aion-http` HTTP/1.1 Server:**
  - Thin `extern "C"` POSIX TCP runtime (`tcp_listen`, `tcp_accept`, `tcp_read`, `tcp_write`, `tcp_close`, `tcp_port`) wrapped in `src/stdlib/net/`.
  - Pure-Aion HTTP/1.1 server (`apps/aion-http/`): request line & header parsing into deterministic `Map[str, str]`, routing (`GET /health`, `GET /echo`, `POST /kv`, `404`), each request scoped in `region req_arena { ... }`.
  - Gate spins up `aion-http` on ephemeral `127.0.0.1` port, serves 100+ HTTP/1.1 requests, shuts down cleanly, and verifies exact HTTP responses + **`0` Perceus RC leaks**.
- **M23 (`main`, 80/80 green — Track 1a: `aion.land` Core Engine) — Deterministic Verified Realms (`r/bank`, `r/boards`, `r/vault`) + Replayable State Root + `gnoprove`:**
  - Build `apps/aion-land/realms/` (`bank`, `boards`, `vault`) in Aion v0.2 with deterministic `Map` state, explicit `E104_MUT_BOUNDARY` cross-realm transfers (`boards` -> `bank`), gas/step metering, append-only tx log, and SHA-256 state root commitment.
  - Gate verifies: (a) deterministic replay produces bit-identical SHA-256 state roots, (b) every realm emits a `"proven"` `--emit-cert` and passes `--dep-cert` cross-realm verification, (c) `aionc emit-gno` passes `gofmt` with `owns`/`reads`/`requires`/`ensures` on every realm, (d) `0` RC leaks.
- **M24 (`v0.3.0`, 83/83 green — PHASE 6 NORTH STAR REACHED) — `aionweb` Live Server + Verified Realms + AI Realm:**
  - Wire `apps/aion-http` (`aionweb`) + `apps/aion-land` deterministic realm engine + `apps/aion-llm` inference realm (`/r/ai`) into one runnable `aion.land` binary.
  - Serves HTML/Markdown pages for `/r/bank`, `/r/boards`, `/r/vault`, `/r/ai` with live SHA-256 proof-cert badges & `gnoprove` source view, executes `POST /tx` state transitions with append-only persistence, restarts and verifies identical state root, `0` RC leaks, and all `examples/` (`Aion by Example`) pass `python3 scripts/build_by_example.py`.
  - Upon M24 passing all gates, write `NORTH_STAR_REACHED` on its own line in `LEARNINGS.md`.

## Phase 7 (Full Go/Gno-Class Systems Language + `tm2` / `aionvm` / `aion.land` Mirror + Full "Aion by Example": M25–M30)
- **M25 — Core Language Ergonomics & Expanded "Aion by Example" (DONE — 87/87, 24 lessons):** Bitwise ops (`&`, `|`, `^`, `<<`, `>>`), unary `!`, `true`/`false` literals, `break`/`continue` (RC-safe), Go-style struct methods (`func (v mut Vault) deposit(...)` / `v.deposit(...)` with `E103` + inline proofs + `emit-gno` method emission), and Go `defer` (LIFO on scope exit & early `return`), plus expanding `Aion by Example` (`examples/` + `docs/`) from 14 → 24 live-verified lessons (`0` leaks).
- **M26 — Generic RC Slices (`[]Struct`/`[]Enum`), Multi-Return `(T, E)` & RC Heap Pointers (`Ref[T]` / `nil`):** Generic slices of any user struct/enum, Go-style multiple return values (`v, err := ...`), and Perceus-RC heap structs `Ref[T]` (`new(T{...})`, `nil`, `is_nil`) for AVL trees & VM ASTs (`0` leaks), plus 30 `Aion by Example` lessons.
- **M27 — Structural Interfaces (`type Name interface { ... }`) & Dynamic Dispatch:** Fat-pointer `{self, vtable}` with Perceus RC lifecycle (`0` leaks), enabling GnoVM `Value`/`Expr`/`Store` and TM2 `App`/`DB` interfaces, plus expanding `Aion by Example` to 36 Go-by-Example-grade lessons.
- **M28 — `std/crypto` (Ed25519 + Bech32 + SHA-256), `std/binary` (Varint/Amino Codec) & `std/avl` (Merkle AVL Tree):** Pure-Aion certified Merkle AVL tree with cryptographic root hashes & inclusion proofs, Ed25519 signing/verification, Bech32 `aion1...` addresses, and canonical binary codec.
- **M29 — `packages/tm2` (Signed Blocks, Mempool, BFT2 Commit, AVL Store) & `packages/aionvm` (Deterministic GnoVM-Class VM in Aion):** Ed25519-signed tx verification, gas metering, block chain with AVL `app_hash`, and a deterministic AST/bytecode VM written in pure Aion for dynamic realm execution.
- **M30 — Full `aion.land` Mirror (`tm2` + `aionvm` + `aionweb` + 40-lesson `Aion by Example`):** Deploy and execute dynamic realms via Ed25519-signed txs with Merkle AVL proofs, live `aionweb` explorer, `gnoprove` export, and `0` Perceus RC leaks.
