# Active Milestone: M62 — Go/Gno Static Type Checker (`#6344` + `go/types` + Gno Deploy Gate) & Pre-Execution Gate (`3,085 / 4,480` Strict Clean, `0` Regressions)

**Status:** DONE (`130/130`, `METRIC=1.0000`, `0` leaks, `status: "proven"`, `caps strict`, `3,085 / 4,480 = 68.9%` strict Clean [`+92` net promotions, `0` regressions vs M61], `0 / 2,366` non-unused static false positives on valid Clean Go/Gno programs, `226 / 226 = 100.0%` PR `#6495`/`#6580` strict interrealm, `363 / 363 = 100.0%` `gocorpus_6344_compile`, `269 / 439 = 61.3%` `gocorpus_6344_errorcheck`, `264 / 483 = 54.7%` `gnovm_types`, `361 / 609 = 59.3%` `zrealm_general`)
**Do not modify this file during an autoresearch run.**

## Goal
Eliminate static type-checker false positives (`81 -> 0 / 2,366`), implement core `go/types` + `#6344` + Gno `gotypecheck.go` static checking rules in pure Aion (`packages/gnovm/types.ao`, `packages/gnovm/preprocess.ao`), and wire a sound pre-execution static gate (`tc_check_run_gate`) before `GnoBC` execution (`apps/gnovm-runner/main.ao`):
1. **100% Soundness Sweep (`0 / 2,366` FPs):**
   - Accurate `FuncLit` & package-func signatures in `tc_expr_type`, saved/restored `cur_fn_rets` & cloned `local_consts` in nested closures/blocks, `LabelStmt`/local `const`/`type`/named-return handling in `preprocess.ao`, `func init(cur realm)` legality, cross-package `/p/` & `/r/` interface resolution (`ext_pkgs`), `iota` const-group inheritance, `is_u64` unsigned 64-bit constant representation (`(1<<64) - k` valid for `uint64`, overflows `int64`), comma-ok `var a, ok = m[k]` typing, and named-string slicing type preservation.
2. **Go/Gno Static Type-Checking Rules (`packages/gnovm/types.ao`, `preprocess.ao`):**
   - Gno `cur` contextual keyword (`curReservedMsg`), `cur` reassignment & `&cur` refusal, and deploy-gate builtin shadowing (`builtin identifiers cannot be shadowed: <name>` — `.gno` only, preserving Go `.go` compatibility).
   - Recursive foreign-realm value-hold deploy gate across structs, arrays, and package-level `var`/struct fields (allowing foreign slices/maps/interfaces/pointers).
   - Go-spec untyped shift context typing (`float32(1<<x+2)` & `1.0<<x` refused; `float32(1<<x+int(1))` & `var m int = 1.0<<s` accepted), typed constant shift overflow, interface/float/struct/slice/map/func operator applicability, comparability (`can only be compared to nil`, `is not comparable`), slice-string conversion checks, 3-index slice bounds, pointer-receiver calls on unaddressable values, `range` target & key/value typing, non-interface type assertions, and local recursive types.
3. **Pre-Execution Static Gate (`tc_check_run_gate` in `apps/gnovm-runner/main.ao`):**
   - Rejects unambiguous compile-time type errors BEFORE any `GnoBC` bytecode executes while preserving zero regressions across all `3,085` strict Clean tests.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc` and `packages/gnovm` certifies `"status": "proven"` under `caps strict`.
2. **Zero regressions:** all M1–M61 gates remain green (`0` Perceus RC leaks, `0` drift across all 4,480 files).
3. **M62 gate (`PASSED == TOTAL`, `TOTAL >= 130`):**
   - **Gate 176 (`eval/ref_m62.py`):** Verifies `packages/gnovm` certificate (`status: "proven"`, `0` unsafe fns), Gno `cur` keyword / rebind / `&cur` / builtin shadowing (`.gno` vs `.go`), Go-spec untyped shift context rules, interface operator refusal, unaddressable pointer-receiver refusal, `u64` constant overflow, local recursive type refusal, `>= 3,085 / 4,480` strict Clean, `226 / 226` strict interrealm, `363 / 363` compile, and `0` Perceus RC leaks.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
