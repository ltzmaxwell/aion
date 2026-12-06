# Active Milestone: M19 — CLI Args, Byte/Text IO & Real Pure-Aion LLM App (`apps/aion-llm`)

**Status:** DONE (`69/69` green, `COMPILE_MS=40635`)
**Do not modify this file during an autoresearch run.**

## Goal
Ship **Track 3** of Phase 6 — a real standalone pure-Aion v0.2 LLM training & text generation CLI (`apps/aion-llm`):
1. **CLI args, clean stdout printing, string escapes & byte file IO (`src/`):**
   - String escape sequences (`\n`, `\r`, `\t`, `\"`, `\\`) in `src/lexer.go`.
   - Builtins in `checker.go` & `codegen_c.go`: `args_len() i64`, `args_get(i i64) str`, `str_eq(a, b str) i64`, `file_len(path str) i64`, `file_read_bytes(path str, off, count i64) Tensor[i32]`, `print_str(s str) i64`, `print_i64(x i64) i64`, `print_f32(x f32) i64`, `print_byte(b i64) i64`.
   - Zero Perceus RC leaks (`aion_live_allocs == 0`) on all programs.
2. **Real Pure-Aion LLM App (`apps/aion-llm/`):**
   - Written in clean Aion v0.2 importing certified `std/ml` and `packages/nn`.
   - `aion_llm train <corpus.txt> <out.safetensors>`: reads real English text (`apps/aion-llm/data/tiny.txt`), encodes ASCII tokens, trains a Transformer with `value_and_grads` + cosine warmup + AdamW, drops both train and held-out validation loss cleanly, and saves `bf16` `.safetensors`.
   - `aion_llm generate <ckpt.safetensors> <corpus.txt>`: reloads `bf16` `.safetensors` in a fresh process, reports reloaded val loss matching training within `1e-3`, and generates readable printable ASCII text autoregressively via `O(T)` KV cache (`nn.kv_step`).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 66 M1–M18 gates remain green.
3. **M19 gates (`PASSED == TOTAL`, `TOTAL >= 69`):**
   - **Gate 67:** `eval/tests/pass_46_cli_io.ao` builds and executes with CLI args (`train`, `apps/aion-llm/data/tiny.txt`), matching `eval/ref_m19.py cli_io` with `0` RC leaks.
   - **Gate 68:** `apps/aion-llm/main.ao` emits a `"proven"` cert pinned to `std/ml` + `packages/nn`, passes `verify-cert`, builds with `--blas`, runs `train` on `apps/aion-llm/data/tiny.txt`, passes `eval/ref_m19.py llm_train` (`final_train < init_train * 0.55`, `final_val < init_val * 0.70`, valid BF16 `.safetensors`), and has `0` RC leaks.
   - **Gate 69:** `aion_llm generate` reloads the saved `.safetensors` in a separate process, passes `eval/ref_m19.py llm_gen` (reloaded val loss matches saved BF16 val loss within `1e-3` + valid printable ASCII generated text `>= 32` chars), and has `0` RC leaks.
4. Full evaluation completes in `<= 75000 ms` (`COMPILE_MS <= 75000`).
