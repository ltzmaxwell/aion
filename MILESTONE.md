# Active Milestone: M61 — `GnoBC` Default Engine + Certified `std/avl` Orthogonal Persistence & Atomic Multi-Tx Rollback (`2,993 / 4,480` Strict Clean, `0` Regressions)

**Status:** DONE (`129/129`, `METRIC=1.0000`, `0` leaks, `status: "proven"`, `caps strict`, `GnoBC` promoted to default execution engine, `2,993 / 4,480 = 66.8%` strict Clean [`+48` net promotions, `0` regressions vs M59], `226 / 226 = 100.0%` PR `#6495`/`#6580` strict interrealm, `100.0%` differential parity against `--engine=ast`, live `std/avl` Merkle persistence + storage-byte gas + atomic panic/`MAXALLOC`/OOG rollback)
**Do not modify this file during an autoresearch run.**

## Goal
Promote `GnoBC` to the default execution engine in `apps/gnovm-runner/main.ao` with certified `std/avl` orthogonal persistence, atomic multi-transaction rollback, and zero regressions across the full 4,480-file strict upstream ledger:
1. **Certified `std/avl` Orthogonal Persistence & Atomic Rollback (`packages/gnovm/bc_persist.ao`):**
   - 4 new SMT-proven invariants (`bc_tx_storage_charge`, `bc_tx_shrink_zero_charge`, `bc_tx_rollback_zero_delta`, `bc_tx_total_gas` — all `status: "proven"` in `gnovm.cert.json`, `0` unsafe functions).
   - Canonical deterministic value serializer (`bc_encode_val` with sorted map keys), `bc_tx_begin` / `bc_tx_commit` / `bc_tx_rollback` wrapping `std/avl` O(1) persistent tree snapshots + realm globals + `bank_coins`, 10 gas/byte positive storage-delta billing, atomic rollback on panic / `MAXALLOC` / CPU OOG / storage OOG / realm-finalization refusal, deterministic 64-hex SHA-256 Merkle `state_root`, canonical `AION_GNOVM_REALM_BEGIN` diffs, and multi-tx API `bc_exec_tx`.
2. **100.0% Differential Parity + Default Engine Flip (`packages/gnovm/bc_compiler.ao`, `bc_vm.ao`, `apps/gnovm-runner/main.ao`):**
   - Closed all remaining AST-vs-BC runtime gaps (local named array/slice composite literals, stdlib embedded BFS receivers, `len(T(*p))` static conversion, tuple-assign deferred LHS index panics, nil array-pointer range deref order, Go 1.22 method-value loop capture, non-granted captured lend dropping, recursive LHS target names, `delete` nil-map guard, `BC_JMP_FALSE/TRUE` non-bool guard, negative keyed index traps, bitwise op error formatting).
   - Flipped default engine in `apps/gnovm-runner/main.ao` from `--engine=ast` to `--engine=bc` (`GnoBC`), achieving **`2,993 / 4,480` (`66.8%`)** strict Clean (`+48` promotions, **`0` regressions**) and **`226 / 226` (`100.0%`)** strict interrealm.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc` and `packages/gnovm` certifies `"status": "proven"` under `caps strict` with all 4 M61 persistence theorems proven.
2. **Zero regressions:** all M1–M60 gates remain green (`0` Perceus RC leaks, `0` drift across all 4,480 files).
3. **M61 gate (`PASSED == TOTAL`, `TOTAL >= 129`):**
   - **Gate 175 (`eval/ref_m61.py` + `eval/tests/pass_79_gnovm_bc_persist.ao`):** Verifies `packages/gnovm` certificate (`bc_tx_storage_charge`, `bc_tx_shrink_zero_charge`, `bc_tx_rollback_zero_delta`, `bc_tx_total_gas` all `proven`), 5-tx multi-tx commit + panic/MAXALLOC/OOG atomic rollback preserving bit-identical Merkle `state_root` and zero state leakage (`0` Perceus RC leaks), default `./bin/gnovm` (no `--engine` flag) running `GnoBC` with deterministic `state_root` & storage gas, `>= 2,990 / 4,480` strict Clean, and `226 / 226` strict interrealm.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
