# Active Milestone: M24 — `aion.land` Full Vertical Slice (`aionweb` + Verified Realms + `/r/ai` + Persistence — Phase 6 North Star)

**Status:** DONE (`83/83` green, `COMPILE_MS=31399`)
**Do not modify this file during an autoresearch run.**

## Goal
Unite all three Phase 6 projects (`#3 LLM`, `#2 HTTP/1.1 Webserver`, `#1 aion.land`) into one live, zero-GC, proof-carrying **`apps/aion-land/main.ao`** node:
1. **Verified `/r/ai` Inference Realm (`apps/aion-land/realms/ai/ai.ao`):**
   - Imports certified `packages/nn` and executes deterministic `O(T)` KV-cache Transformer inference from `apps/aion-llm`'s BF16 `.safetensors` checkpoint.
2. **Live `aion.land` Node & `aionweb` (`apps/aion-land/main.ao`):**
   - Imports certified `std/http`, `std/encoding`, `realms/vault`, `realms/bank`, `realms/boards`, and `realms/ai` (all pinned via `--dep-cert`).
   - Serves `GET /` (HTML + live SHA-256 state root + proof-cert status), `GET /r/bank`, `GET /r/boards`, `GET /r/vault`, `GET /r/ai?prompt=...`, `GET /state`, `POST /tx`, and `POST /shutdown` — every request inside `region req_arena { ... }`.
   - Persists every tx to an append-only `txlog.txt` and replays it on restart to recover the exact bit-identical SHA-256 state root with **`0` Perceus RC leaks**.
3. **Full Ecosystem Parity:**
   - All 14 `Aion by Example` programs pass `python3 scripts/build_by_example.py` with `0` RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 80 M1–M23 gates remain green.
3. **M24 gates (`PASSED == TOTAL`, `TOTAL >= 83`):**
   - **Gate 81:** `apps/aion-land/realms/ai` emits a `"proven"` cert pinned to `nn`; `apps/aion-land/main.ao` emits a `"proven"` cert pinned to all 6 dependencies (`http`, `encoding`, `vault`, `bank`, `boards`, `ai`) and builds cleanly with `--blas`.
   - **Gate 82:** `eval/ref_m24.py live_aionland` runs two full server lifecycles (live txs across `r/bank`, `r/boards`, `r/vault` + `/r/ai` BF16 Transformer inference + shutdown → fresh restart replay verifying bit-identical SHA-256 `state_root` + shutdown) with **`0` Perceus RC leaks** on both sessions.
   - **Gate 83:** `python3 scripts/build_by_example.py` compiles & verifies all 14 `Aion by Example` programs cleanly (`0` RC leaks).
4. Full evaluation completes in `<= 120000 ms` (`COMPILE_MS <= 120000`).
