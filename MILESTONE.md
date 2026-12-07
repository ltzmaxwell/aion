# Active Milestone: M51 — `Ref[T]` Runtime Exclusivity + CoW Value Semantics (`[]T`, `Map[K, V]`) + Scoped Projections (`with [mut]`)

**Status:** DONE (`160/160`, `0` leaks, `152770 ms`, `1,354/2,284` GnoVM Clean, `226/226 = 100.0%` interrealm, `0` drift)
**Do not modify this file during an autoresearch run.**

## Goal
Close the remaining memory-model soundness and ergonomics gaps in Aion's mutable value semantics (no `'a` lifetimes) and document the memory-model comparison cleanly in [`DESIGN.md`](DESIGN.md):
1. **Runtime Exclusivity on `Ref[T]` (`src/codegen_c.go`, `src/codegen_closures.go`):**
   - Added `borrow_state` (`0` = unlocked, `-1` = active `mut`, `>0` = downgrade read) to `AionRcHeader` (non-atomic in single-threaded mode, atomic CAS in concurrent mode).
   - Enforces single-writer / multi-reader exclusivity across aliased `Ref[T]` handles: allows sequential reborrows, read-downgrade reborrows, and multi-reader aliases while trapping all 4 alias violations (`mut+mut`, `mut+read`, re-entrant closure write, re-entrant closure read) with `"exclusivity violation"`.
2. **True Copy-on-Write (CoW) Value Semantics for `[]T` Slices & `Map[K, V]` (`src/runtime_sys.go`, `src/codegen_c.go`):**
   - Added `NAME##_cow(NAME*)` to `AION_DEFINE_SLICE`, `AION_DEFINE_MAP`, and `AION_DEFINE_MAP_I64` (`aion_rc_is_unique` -> zero-copy in-place mutation when `rc == 1`; automatic clone-on-write when `rc > 1`).
   - Passed `mut []T` and `mut Map[K, V]` parameters by handle pointer (`T*`) so CoW detaches inside callees write back to the caller, and updated `push`, `s[i] = v`, `map_set`, and `map_del` to call `_cow`.
   - Updated `eval/tests/pass_65_runtime_threads_io.ao` to use `Ref[SharedCounter]` for cross-thread shared mutable state (since `[]i64` now has true value semantics).
3. **Scoped Projections (`with [mut] name := target { body }`) (`src/{ast,parser,checker,prover,codegen_c,codegen_closures,codegen_gno}.go`):**
   - Contextual `with [mut] v := target { ... }` binds a direct zero-copy slot pointer (`T*`) for the lexical scope of the block (detaching CoW once on `with mut v := items[i]`).
   - Statically locks the projected owner (`E102_MUT_ALIAS` on accessing a `with mut`-locked owner or mutating a read-`with`-locked owner), rejects `with mut` on immutable bindings (`E103_IMMUTABLE_MUT`), and rejects escaping closure capture of a scoped projection (`E105_SCOPED_ESCAPE`).
   - Adopted directly in `packages/gnovm/values.ao` (`heap_set`) and `packages/gnovm/opmachine.ao` (`bc_patch`).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 157 M1–M50 gates remain green.
3. **M51 gates (`PASSED == TOTAL`, `TOTAL >= 160`):**
   - **Gate 158:** `Ref[T]` runtime exclusivity passes valid reborrow/downgrade/multi-reader patterns (`0` leaks) and traps 4/4 alias violations (`mut+mut`, `mut+read`, re-entrant closure write/read).
   - **Gate 159:** CoW value semantics on `[]T` and `Map[K, V]` verified (`push`, `s[i]=`, `map_set`, `map_del`, `mut` params, `0` leaks).
   - **Gate 160:** `with [mut]` scoped projections pass in-place + CoW tests (`0` leaks) and statically reject 3/3 alias/escape errors (`E102_MUT_ALIAS`, `E105_SCOPED_ESCAPE`).
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
