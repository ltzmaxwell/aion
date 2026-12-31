# Inventory of Runtime Stops and Non-Stop Semantics Across Aion Tools (ADR 0001)

- **Step 1 baseline commit:** `edac240` (`fix/prep-shared-meaning` on top of `origin/main` `e646a9a`)
- **Final status (Steps 1–6 complete):** Every core stop in §1 is defined once in `checkKindTable` (`src/internal/ir/meaning.go`) and lowered post-`checkFile` via `checkAndLower` (`src/internal/checker/meaning_lower.go`) into `f.Meaning`. C, the built-in prover/`proof_opt`/`nopanic`, Gno, SMT-LIB2, Lean 4, and Viper all consume `f.Meaning` (and reject unlowered trees). Every previously untested reachable language stop has a row in `eval/rules/*.rules` and `docs/RULE_TABLE.md`, with **0 `differs`** across all 7 tools.
- **Note on source references:** File paths below (and any cited line numbers) are verified against `src/` by `src/doc_drift_test.go`. Symbol names are cited instead of brittle line numbers so references stay valid across refactors.
- **Tools inventoried:**
  - **C (`run`)**: `internal/codegen/cgen/codegen_c.go`, `internal/codegen/cgen/codegen_c_stmt.go`, `internal/codegen/cgen/codegen_c_expr.go`, `internal/codegen/cgen/codegen_rules.go`, `internal/codegen/cgen/codegen_closures.go`, `internal/cruntime/header.go`, `internal/cruntime/sys.go`, `internal/cruntime/threads.go`, `internal/cruntime/simd.go`, `internal/cruntime/caps.go`, `internal/cruntime/sandbox_os.go`, `internal/ir/caps.go`
  - **Constant evaluator (`constant`)**: `internal/ir/consts.go`
  - **Built-in prover / check removal / `nopanic` (`prover`)**: `internal/prover/prover.go`, `internal/prover/prover_eval.go`, `internal/prover/prover_walk.go`, `internal/prover/prover_rules.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go`
  - **Viper (`viper`)**: `internal/viperemit/viper_emit.go`, `internal/viperemit/viper_emit_stmt.go`, `internal/viperemit/viper_emit_expr.go`, `internal/viperemit/viper_builtins.go`, `internal/viperemit/viper_rules.go`, `viper_runner.go` (`viperLeavesOut`)
  - **Gno (`gno`)**: `internal/codegen/gnogen/codegen_gno.go`, `internal/codegen/gnogen/codegen_gno_expr.go`, `internal/codegen/gnogen/codegen_gno_builtins.go`, `internal/codegen/gnogen/codegen_gno_rules.go`
  - **SMT-LIB2 & Lean 4 (`smt`, `lean`)**: `internal/prover/smt.go`, `internal/viperemit/viper_export.go` (`leanLeavesOut`)

---

## 1. Core Language Stops (Shared Check-Kind Table Scope)

Every stop below is part of the core Aion language semantics (`SPEC.md` §2–§7) and is defined in `checkKindTable` (`internal/ir/meaning.go`).

### 1.1 Integer Arithmetic Overflow & Division by Zero

| Stop / C message | SPEC | C | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"integer overflow"` (`+`, `-`, `*` on `i64`, `i8/i16/i32`) | §3.1 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | `internal/ir/consts.go` | `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | `internal/viperemit/viper_export.go` | `add`, `sub-mul`, `narrow-add`, `narrow-signed`, `compound-assign`, `field-assign-overflow` |
| `"integer overflow"` (`+`, `-`, `*` on `u64`, `u8/u16/u32`) | §3.1 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | `internal/ir/consts.go` | `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | `internal/viperemit/viper_export.go` | `unsigned-sub`, `unsigned-add-mul`, `narrow-add`, `narrow-mul-div` |
| `"integer overflow"` (unary `-` on signed `i64`, `i8/i16/i32`) | §3.1 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | `internal/ir/consts.go` | `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | `internal/viperemit/viper_export.go` | `negate-signed`, `negate-narrow` |
| `"integer overflow"` (unary `-` on unsigned `u64`, `u8/u16/u32`) | §3.1 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | `internal/ir/consts.go` | `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | `internal/viperemit/viper_export.go` | `negate-unsigned` |
| `"division by zero"` (`/` and `%` on signed & unsigned ints) | §3.1 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | `internal/ir/consts.go` | `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | `internal/viperemit/viper_export.go` | `divide`, `remainder`, `unsigned-divide`, `narrow-mul-div`, `nopanic-if`, `inline-function-own-requires` |
| `"integer overflow"` (`MIN / -1` on signed ints) | §3.1 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | `internal/ir/consts.go` | `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | `internal/viperemit/viper_export.go` | `divide`, `divide-narrow` |
| `"number too large in a struct invariant"` (`__int128` overflow in `aion_wide_{add,sub,mul}`) | §7.1 | `internal/codegen/cgen/codegen_rules.go`, `internal/cruntime/wide.go` | — | `internal/prover/prover_rules.go` (`nopanic` refuses unproved) | **left out** (`viperLeavesOut`, `viper_runner.go`) | `internal/codegen/gnogen/codegen_gno_rules.go` (`_aion_i128`) | Lean: **left out** (`leanLeavesOut`, `internal/viperemit/viper_export.go`); SMT: refused | `rule-invariant-too-large`, `rule-exact-arithmetic` |
| `"division by zero"` (in a struct invariant, `aion_wide_{div,mod}`) | §7.1 | `internal/codegen/cgen/codegen_rules.go`, `internal/cruntime/wide.go` | — | `internal/prover/prover_rules.go` | `internal/viperemit/viper_rules.go`, `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_rules.go` | Lean: `internal/viperemit/viper_export.go`; SMT: refused | `rule-invariant-div0` |
| `"integer overflow in a struct invariant"` (narrowing cast in `aion_wide_fit`) | §7.1 | `internal/codegen/cgen/codegen_rules.go`, `internal/cruntime/wide.go` | — | `internal/prover/prover_rules.go` | `internal/viperemit/viper_emit_expr.go` (bounds check) | `internal/codegen/gnogen/codegen_gno_rules.go` (`_aion_i128`) | Lean: `internal/viperemit/viper_export.go`; SMT: refused | `rule-invariant-narrow` |

### 1.2 Bitwise Shifts

| Stop / C message | SPEC | C | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"shift count out of range"` (`i64 << b`, `i64 >> b`, `b < 0 \|\| b >= 64`) | §3.3 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | `internal/ir/consts.go` | `internal/prover/nopanic.go` (no elision in `internal/prover/proof_opt.go`) | `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | refused | `shift-left`, `shift-right`, `shift-right-negative` |
| `"shift count out of range"` (`u64 << b`, `u64 >> b`, `b >= 64`) | §3.3 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | `internal/ir/consts.go` | `internal/prover/nopanic.go` | `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | refused | `shift-unsigned` |

### 1.3 Indexing, Slice Creation & SIMD Bounds

| Stop / C message | SPEC | C | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"slice index %lld out of bounds (len %lld)"` (read, write, `with mut xs[i]`) | §2.2, §5 | `internal/cruntime/sys.go`, `internal/codegen/cgen/codegen_c_expr.go`, `internal/codegen/cgen/codegen_c_stmt.go` | — | `internal/prover/prover_eval.go`, `internal/prover/prover_walk.go`, `internal/prover/proof_opt.go` | `internal/viperemit/viper_emit_stmt.go`, `internal/viperemit/viper_emit_expr.go` | Go runtime panic (`internal/codegen/gnogen/codegen_gno_expr.go`) | refused | `index-checked`, `index-write-checked`, `index-below-zero`, `mut-element`, `write-forgets-length`, `inline-function-check-kept` |
| `"str index %lld out of bounds (len %lld)"` (`str_byte(s, i)`) | §2.2 | `internal/cruntime/sys.go`, `internal/codegen/cgen/codegen_c_expr.go` | — | `internal/prover/nopanic.go`, `internal/prover/prover_eval.go` | `internal/viperemit/viper_builtins.go` | `internal/codegen/gnogen/codegen_gno_builtins.go` (`_aion_str_byte`) | refused | `string-index-checked`, `string-index-negative` |
| `"slice length must be >= 0"` (`make([]T, n)`) | §2.2 | `internal/cruntime/sys.go` | — | `internal/prover/nopanic.go` | `internal/viperemit/viper_builtins.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | refused | `make-zero` |
| `"simd_load_u8x16 bounds check failed"` (and `u8x32`, `f32x4`, `i32x4`) | M82 | `internal/cruntime/simd.go`, `internal/ir/simd.go` | — | `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_builtins.go` | refused (`no Gno equivalent`) | refused | `simd-load-bounds` |
| `"simd_load_str_u8x16 bounds check failed"` (and `u8x32`) | M82 | `internal/cruntime/simd.go`, `internal/ir/simd.go` | — | `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_builtins.go` | refused | refused | `simd-load-str-bounds` |
| `"simd_store_u8x16 bounds check failed"` (and `u8x32`, `f32x4`, `i32x4`) | M82 | `internal/cruntime/simd.go`, `internal/ir/simd.go` | — | `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_builtins.go` | refused | refused | `simd-store-bounds` |

### 1.4 Nil Dereferences & Nil Calls

| Stop / C message | SPEC | C | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"nil Ref[T] dereference"` (field read/write, `with`, `mut` & by-value methods, interface trampoline) | §2.3 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c.go`, `internal/codegen/cgen/codegen_c_stmt.go`, `internal/codegen/cgen/codegen_c_expr.go` | — | `internal/prover/nopanic.go`, `internal/prover/prover_eval.go`, `internal/prover/proof_opt.go` | `internal/viperemit/viper_emit_stmt.go`, `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno.go`, `internal/codegen/gnogen/codegen_gno_expr.go` (`_aion_ref_*`) | refused | `ref-nil`, `ref-write-nil`, `ref-val-method-nil`, `ref-mut-method-nil` |
| `"nil interface method call"` | §2.3 | `internal/codegen/cgen/codegen_c_expr.go` | — | `internal/prover/nopanic.go` (refuses unknown interface dispatch) | **left out** (`viperLeavesOut`, `viper_runner.go`) | `internal/codegen/gnogen/codegen_gno_expr.go` (`_aion_iface_*`) | refused | `nil-interface-call` |
| `"nil function value call"` | §2.3 | `internal/codegen/cgen/codegen_c_expr.go` | — | `internal/prover/nopanic.go`, `internal/prover/prover_eval.go` | **left out** (`ViperLeftOut` in `internal/ir/meaning.go`, `viperLeavesOut` in `viper_runner.go`) | refused (`function/closure type is unsupported`) | refused | `nil-func-call` |
| `"nil Mutex[T] dereference"` | §2.3, §5 | `internal/codegen/cgen/codegen_c_stmt.go`, `internal/codegen/cgen/codegen_closures.go` | — | `internal/prover/prover_walk.go` (`nopanic` refuses) | **left out** (`ViperLeftOut` in `internal/ir/meaning.go`, `viperLeavesOut` in `viper_runner.go`) | refused (`concurrency handle type unsupported`) | refused | `mutex-nil` |
| `"map key not found"` (`map_get` miss on `!hasZero(V)`) | §2.2 | `internal/cruntime/sys.go`, `internal/codegen/cgen/codegen_closures.go` | — | `internal/prover/nopanic.go` (`--viper` discharges `map_has`) | `internal/viperemit/viper_builtins.go`, `internal/viperemit/viper_emit.go` | `internal/codegen/gnogen/codegen_gno.go`, `internal/codegen/gnogen/codegen_gno_expr.go` (`_aion_map_get_*`) | refused | `enum-map-get-miss` |
| `"use of uninitialized enum value"` (`chan_recv*` `!ok` read on `!hasZero(T)`) | §2.2 | `internal/codegen/cgen/codegen_c_stmt.go`, `internal/codegen/cgen/codegen_c_expr.go`, `internal/codegen/cgen/codegen_rules.go` | — | `nopanic` refuses `chan_recv*` | `internal/viperemit/viper_emit_stmt.go`, `internal/viperemit/viper_emit_expr.go`, `internal/viperemit/viper_rules.go` | refused (`concurrency handle type unsupported`) | refused | `enum-chan-recv-uninit` |
| `"invalid enum tag"` (`extern "C"` boundary & `match`/`?` defense-in-depth) | §2.2 | `internal/ir/enum_zero.go`, `internal/codegen/cgen/codegen_c_expr.go`, `internal/codegen/cgen/codegen_closures.go`, `internal/codegen/cgen/codegen_rules.go` | — | `extern "C" ... nopanic` trusted (`SPEC.md`) | **left out** (`ViperLeftOut` in `internal/ir/meaning.go`, `viperLeavesOut` in `viper_runner.go`) | refused (`extern "C"` unsupported) | refused | `TestEnumZeroSafetyExternCInvalidTag` |

### 1.5 Borrow / Exclusivity Locks (`Ref[T]` & `mut`)

| Stop / C message | SPEC | C | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"exclusivity violation: cannot mutate borrowed Ref[T]"` | §5 | `internal/cruntime/header.go` | — | `internal/prover/nopanic.go`, `internal/prover/prover_walk.go` | **left out** (`viperLeavesOut`, `viper_runner.go`) | refused (`with mut projection unsupported`) | refused | `with-ref-lock` |
| `"exclusivity violation: cannot read Ref[T] while mutably borrowed"` | §5 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | — | `internal/prover/nopanic.go`, `internal/prover/prover_walk.go` | **left out** (`viperLeavesOut`, `viper_runner.go`) | refused | refused | `with-ref-read-lock` |
| `"exclusivity violation: Ref[T] is already borrowed"` | §5 | `internal/cruntime/header.go` | — | `internal/prover/nopanic.go`, `internal/prover/prover_walk.go` | **left out** (`viperLeavesOut`, `viper_runner.go`) | refused | refused | `with-ref-double-lock` |
| `"exclusivity violation: aliased Ref[T] in call to %s"` | §5 | `internal/codegen/cgen/codegen_c_expr.go` (inline call check) | — | `internal/prover/nopanic.go` | modeled via `acc(...)` perms | `internal/codegen/gnogen/codegen_gno_expr.go` (pairwise aliased `Ref` guard) | refused | `call-aliased-ref`, `call-aliased-ref-field` |
| `"exclusivity violation: aliased mut arguments in call to %s"` | §5 | `internal/codegen/cgen/codegen_c_expr.go` (inline call check) | — | `internal/prover/nopanic.go` | modeled via `acc(...)` perms | refused (`mut scalar/value writeback unsupported`) | refused | *(guarded statically by `E102_MUT_ALIAS` for non-Ref places and by aliased `Ref` check first for `Ref` places)* |

### 1.6 Call Depth & Stack Exhaustion

| Stop / C message | SPEC | C | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"stack overflow: recursion depth limit exceeded"` | §4 | `internal/cruntime/header.go` (depth cap `2048`) | — | `internal/prover/ends.go` (recursion depth not bounded by `nopanic`) | **left out** (`viperLeavesOut`, `viper_runner.go`) | `_aionCallDepth >= 4096` (`internal/codegen/gnogen/codegen_gno_expr.go`) | refused | `recursion-limit` |
| `"stack overflow: thread stack exhausted"` | §4 | `internal/cruntime/header.go` | — | — | **left out** (`viperLeavesOut`, `viper_runner.go`) | Go stack limit | refused | *(OS stack-size dependent; covered with `recursion-limit` and `TestViperSaysWhatItLeavesOut`)* |

### 1.7 Contracts, Loop Invariants, Struct Rules & Assertions

| Stop / C message | SPEC | C | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"precondition failed in %s (line %d)"` (`requires`) | §7.1 | `internal/codegen/cgen/codegen_c_stmt.go` | — | `internal/prover/prover_eval.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit.go`, `internal/viperemit/viper_emit_expr.go` (`requires`) | `internal/codegen/gnogen/codegen_gno.go` | `internal/viperemit/viper_export.go` | `requires-at-entry`, `nopanic-own-requires` |
| `"postcondition failed in %s (line %d)"` (`ensures`) | §7.1 | `internal/codegen/cgen/codegen_c_stmt.go` | — | `internal/prover/prover.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit.go` (`ensures`) | `internal/codegen/gnogen/codegen_gno.go` | `internal/prover/smt.go`, `internal/viperemit/viper_export.go` | `ensures-at-return` |
| `"loop invariant failed at entry (line %d)"` | §7.1 | `internal/codegen/cgen/codegen_c_stmt.go` | — | `internal/prover/prover_walk.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit_stmt.go` (`invariant`) | `internal/codegen/gnogen/codegen_gno.go` | refused | `loop-invariant-entry-stops`, `loop-invariant-broken` |
| `"loop invariant failed in body (line %d)"` | §7.1 | `internal/codegen/cgen/codegen_c_stmt.go` | — | `internal/prover/prover_walk.go`, `internal/prover/proof_opt.go`, `internal/prover/nopanic.go` | `internal/viperemit/viper_emit_stmt.go` (`invariant`) | `internal/codegen/gnogen/codegen_gno.go` | refused | `loop-invariant-body-stops`, `loop-invariant-at-break` |
| `"struct invariant of %s failed"` (build, whole use, field write, `mut` param, `with mut`, `Ref` field, fn-value wrapper) | §7.1 | `internal/codegen/cgen/codegen_rules.go`, `internal/codegen/cgen/codegen_closures.go` | — | `internal/prover/prover_rules.go`, `internal/prover/proof_opt.go` | `internal/viperemit/viper_emit_expr.go`, `internal/viperemit/viper_rules.go` | `internal/codegen/gnogen/codegen_gno_rules.go` | `internal/viperemit/viper_export.go` | `rule-built`, `rule-fields-written`, `rule-mut-parameter`, `rule-with-mut`, `rule-mut-field`, `rule-ref-field`, `rule-assumed-for-parameters` |
| `"assertion failed at line %d"` (`assert(cond)`) | §7.1 | `internal/codegen/cgen/codegen_c_expr.go` | — | `internal/prover/nopanic.go` | `internal/viperemit/viper_builtins.go` | `internal/codegen/gnogen/codegen_gno.go`, `internal/codegen/gnogen/codegen_gno_builtins.go` | refused | `assert-stops`, `path-ends-in-assert` |
| `<user msg>` (`assert(cond, msg)`) | §7.1 | `internal/codegen/cgen/codegen_c_expr.go` | — | `internal/prover/nopanic.go` | `internal/viperemit/viper_builtins.go` | `internal/codegen/gnogen/codegen_gno_builtins.go` | refused | `assert-message` |

*Decision on `preserves`:* `preserves` is Viper-only (no runtime check node; remains `tier2_pending` in the built-in prover). Documented in `SPEC.md` §7.1 alongside `requires` and `ensures`.

*Note on Viper-only static proof assertions (no C trap):* `internal/viperemit/viper_emit.go`, `internal/viperemit/viper_emit_stmt.go`, `internal/viperemit/viper_emit_expr.go`, `internal/viperemit/viper_builtins.go`, and `viper_runner.go` emit `assert` for `proof_assert`, `decreases` termination measures, ghost-purity guards, `Mutex`/`Chan` resource invariants, and vacuity probes.

---

## 2. Defensive & System Runtime Stops in Core C Runtime

These stops live in `internal/codegen/cgen/codegen_c.go`, `internal/cruntime/header.go`, `internal/cruntime/sys.go`, and `internal/cruntime/threads.go` to protect against resource exhaustion, internal invariants, or ambient I/O failures.

| C message | C file | Reachability / Existing coverage |
| :--- | :--- | :--- |
| `"%s ended without returning a value"` | `internal/codegen/cgen/codegen_c_stmt.go` | Statically prevented by `checkExits` (`E200_TYPE_ERROR`); Gno equivalent: `panic("unreachable")` in `internal/codegen/gnogen/codegen_gno.go`. |
| `"push on nil slice"` | `internal/cruntime/sys.go` | Unreachable in pure Aion (zero-initialized slices allocate an empty header). |
| `"map_set on nil map"` | `internal/cruntime/sys.go` | Unreachable in pure Aion (zero-initialized maps allocate an empty header). |
| `"idmap_put on nil IdMap"` / `"idmap_put: nil Ref key"` / `"idmap allocation size overflow"` / `"idmap growth overflow"` | `internal/cruntime/sys.go` | Tested by `idmap_test.go`; refused in `nopanic`, Viper, SMT, Lean, and `emit-gno`. |
| `"negative allocation size"` / `"allocation size overflow"` / `"slice allocation size overflow"` / `"slice growth overflow"` / `"map growth overflow"` / `"out of memory"` | `internal/cruntime/header.go`, `internal/cruntime/sys.go` | Host OOM / size-overflow guards (`mem_safety_test.go`). |
| `"sandbox violation: memory limit exceeded (%lld > %lld bytes)"` (`exit(98)`) | `internal/cruntime/header.go` | Sandbox memory cap (`sandbox_test.go`, `mcp_sandbox_redteam_test.go`). |
| `"aion leak detected: %lld live allocs"` | `internal/codegen/cgen/codegen_c.go` | Test-runner exit invariant (every `TestRuleTable` and `aionc test` run enforces 0 leaks). |
| `"invalid or already-joined thread handle"` | `internal/cruntime/threads.go` | Tested by `eval/rules/s05.rules` (`thread-joined-twice`). |
| `"thread_spawn failed"` / `"sandbox violation: more than %d threads at once"` (`exit(98)`) | `internal/cruntime/threads.go` | OS thread creation failure / sandbox thread limit (`sandbox_test.go`). |
| `Mutex` / `Chan` invalid handle (`aion_fail(kind)`) | `internal/cruntime/threads.go` | Generational handle table guards (`internal/cruntime/threads.go`). |
| `"negative channel capacity"` | `internal/codegen/cgen/codegen_closures.go` | Checked by Viper; refused in `nopanic`; `eval/rules/s02.rules` (`channel-negative-room`). |
| `"deadlock: a channel waits and no other thread runs"` | `internal/cruntime/threads.go` | **left out** by Viper; refused in `nopanic`; `eval/rules/s02.rules` (`channel-waits-alone`). |
| `"args_get: index out of bounds"` | `internal/cruntime/header.go` | Ambient CLI builtin (`eval/tests/`). |
| `"file_len: open failed"` / `"file_read_bytes: open/seek failed"` / `"file_read_bytes: short read"` / `"file_append_line: open failed"` | `internal/cruntime/header.go`, `internal/cruntime/sys.go` | Ambient file I/O builtins (forbidden in `--strict-caps` / sandbox). |
| `"sandbox violation: signal trapping denied"` / `"sandbox violation: env capability denied"` | `internal/cruntime/sys.go` | Sandbox runtime defense-in-depth (`sandbox_test.go`). |

---

## 3. Capability, Sandbox, Crypto, GPU & Simulator Stops

All remaining `aion_fail` / `exit` calls live in domain-specific runtime modules outside SPEC §1–§5/§7 and are tested by their dedicated Go suites (`sandbox_test.go`, `mcp_sandbox_redteam_test.go`, `blind_r2_*_test.go`, `sim_test.go`, `gpu_*_test.go`, `sqlite_test.go`, `sqlite_dir_test.go`):

- **`internal/cruntime/caps.go`** (and `internal/ir/caps.go`): uninitialized capability tokens, `Rand.range requires hi > lo`, `Dir` path validation / symlink / RO / handle-table / exec-buffer violations, sandbox capability denials.
- **`internal/cruntime/net.go`**: invalid/closed socket handle, sandbox net destination/lookup/private-IP/listen/unix-socket denials, thread cwd restoration failure.
- **`internal/cruntime/sandbox_os.go`**: fail-closed Linux Landlock, `seccomp-bpf`, `RLIMIT_NPROC`, `PR_SET_PDEATHSIG`, and `PR_SET_NO_NEW_PRIVS` setup errors.
- **`internal/cruntime/crypto.go`**: `ed25519_pubkey`/`ed25519_sign` invalid 64-hex seed, `csprng_bytes` > 16 MiB limit or `/dev/urandom` read error.
- **`internal/cruntime/gpu.go`**: experimental GPU tensor dimension, nil-slice, and bounds checks.
- **`internal/cruntime/sim.go`**: `aion sim` fault-list read error (`exit(2)`), deadlock detector (`exit(97)`), `SIM_MAX_FIBERS`, OOM, read-only VFS `Dir`.
- **`internal/cruntime/sqlite.go`** & **`internal/cruntime/tls_openssl.go`**: capability-isolated SQLite3 (`aion_dir` VFS) and OpenSSL 3 TLS 1.3 runtime error handling (returns structured `Result.Err` rather than trapping).

---

## 4. Cross-Tool Mismatches Resolved by Steps 2–6

At Step 1 (`edac240`), the rule table recorded **11 Gno `differs` rows** plus 3 conservative `part` rows in Viper/SMT/Lean (`remainder` on `MIN % -1 == 0`, `rule-exact-arithmetic` on Lean). All of them are now resolved (**0 `differs` across all 7 tools**):

- **Step 2 (`8503467`, `f3b698c`):** Added `checkKindTable` (`internal/ir/meaning.go`), `checkAndLower` (`internal/checker/meaning_lower.go`), and switched C (`internal/codegen/cgen/codegen_c.go`, `internal/codegen/cgen/codegen_c_stmt.go`, `internal/codegen/cgen/codegen_c_expr.go`, `internal/codegen/cgen/codegen_rules.go`, `internal/codegen/cgen/codegen_closures.go`, `internal/cruntime/sys.go`, `internal/cruntime/simd.go`) to read `f.Meaning` and emit `AION_MSG_*` macros from the table.
- **Step 3 (`11262b2`):** Switched the built-in prover, `internal/prover/proof_opt.go`, and `internal/prover/nopanic.go` to read lowered `CheckNode`s and `ArithMeaning`/`IndexMeaning`/`CastMeaning`, deleting `SyncFromElisions` and all 9 legacy `Safe*` maps.
- **Step 4 (`2248415`):** Switched Gno codegen to `f.Meaning` and `gnoPanicMsg` (`checkKindTable`), eliminating all 11 Gno `differs`:
  - `string-index-negative`, `ref-val-method-nil`, `ref-mut-method-nil`, `nil-interface-call` (`_aion_str_byte`, `_aion_ref_*`, `_aion_iface_*`);
  - `recursion-limit` (`_aionCallDepth` 4096 guard);
  - `call-aliased-ref` (pairwise aliased `Ref` guard);
  - `loop-invariant-entry-stops`, `loop-invariant-body-stops` (runtime loop invariant checks on entry, iteration, and `continue`);
  - `rule-exact-arithmetic`, `rule-invariant-too-large`, `rule-invariant-narrow` (pure-Go 128-bit `_aion_i128` helpers for `ArithExact` / `CastExactFit`).
- **Step 5 (`6761ca2`):** Switched SMT-LIB2 and Lean 4 (`internal/prover/smt.go`, `internal/viperemit/viper_export.go`) to `f.Meaning`, upgrading `remainder` (SMT `part` → `yes`) and `rule-exact-arithmetic` (Lean `part` → `yes`).
- **Step 6 (`65701bb`):** Switched Viper (`internal/viperemit/viper_emit.go`, `internal/viperemit/viper_emit_stmt.go`, `internal/viperemit/viper_emit_expr.go`, `internal/viperemit/viper_builtins.go`) to `f.Meaning` (keeping Viper's own heap/copy model), upgrading `remainder` (Viper `part` → `yes`).

---

## 5. Design Notes for Step 2 (Check-Kind Table & Post-`checkFile` Lowering)

- **Single `checkAndLower` entry point after `checkFile`:** `lowerUnit` runs before `checkFile` (`pkg.go`), before `f.ExprTypes` exists. Shared-meaning lowering runs **after `checkFile`** behind `checkAndLower` covering every `checkFile` caller (`main.go`, `sandbox.go`, `mcp_sandbox.go`, `sim.go`, `pkg.go`, `lsp_check.go`, `test_runner.go`), and every switched tool fails loudly if handed an unlowered tree.
- **Explicit node linking:** Lowered check nodes map explicitly from AST nodes so check removal can never drop the wrong check, and no stop decision reads the unlowered tree.
- **Keep C stop messages verbatim** in `checkKindTable` and cover M82 `SafeSimd` (`simd_{load,store}_*`) checks alongside core language checks.

---

## 6. Non-Stop Semantic Behaviors Decided Per Tool (ADR Design Items 2 & 3)

These behaviors do not stop the program; all tools agree on them via `f.Meaning`:

| Behavior | SPEC | C | Constant | Prover | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Narrowing integer casts wrap modulo $2^W$ (`i8(x)`, `u8(x)`, ..., `u64(x)`) | §3.4 | `internal/codegen/cgen/codegen_c_expr.go` (C cast) | `internal/ir/consts.go` | `internal/prover/prover_eval.go` (`toInt`/`convert`, fresh on narrow/sign-change) | `internal/viperemit/viper_builtins.go`, `internal/viperemit/viper_types.go` (`wrapI*`/`wrapU*`) | `internal/codegen/gnogen/codegen_gno_expr.go` (Go cast) | `internal/viperemit/viper_export.go` (`smtCoerceNarrowInt`, `leanCoerceNarrowInt`) | `cast-narrow`, `cast-sign` |
| `float` → `int` gives `0` for `NaN` and out-of-range values | §3.4 | `internal/cruntime/header.go` (`aion_f64_to_*`, `aion_f32_to_*`) | `internal/ir/consts.go` (float const folding) | opaque (`fresh`) | `internal/viperemit/viper_types.go` (`fToI8`..`fToU64`) | `internal/codegen/gnogen/codegen_gno_expr.go` (`_aion_f64_to_*`) | refused | `cast-float-to-int`, `cast-nan` |
| `MIN % -1 == 0` (no trap) | §3.1 | `internal/cruntime/header.go` | `internal/ir/consts.go` (exact math) | `internal/prover/prover_eval.go` | `internal/viperemit/viper_emit_expr.go` | `internal/codegen/gnogen/codegen_gno_expr.go` | `internal/viperemit/viper_export.go` (exact `Int.tmod`) | `remainder` |
| `wrap_add`, `wrap_sub`, `wrap_mul` (64-bit two's-complement wrapping) | §3.1 | `internal/cruntime/header.go`, `internal/codegen/cgen/codegen_c_expr.go` | `internal/ir/consts.go` | opaque (`fresh`) | `internal/viperemit/viper_builtins.go` (`wrapI64`) | `internal/codegen/gnogen/codegen_gno_expr.go` (Go `+`/`-`/`*`) | refused | `wrapping`, `wrapping-sub-mul`, `wrap-constants` |
| Sub-slices clamp (`xs[lo:hi]`, `str_slice(s, lo, hi)`) | §2.2 | `internal/cruntime/sys.go`, `internal/codegen/cgen/codegen_c_expr.go` | — | `internal/prover/prover_eval.go` | `internal/viperemit/viper_emit_expr.go` (clamped `Seq` slice) | `internal/codegen/gnogen/codegen_gno_expr.go` (clamping helper) | refused | `subslice-clamps`, `subslice-ends-below-zero` |
| Map miss returns zero value (`map_get(m, k)`) | §2.2 | `internal/cruntime/sys.go`, `internal/codegen/cgen/codegen_c_expr.go` | — | opaque (`fresh`) | `internal/viperemit/viper_builtins.go` (`k in m ? m[k] : default`) | `internal/codegen/gnogen/codegen_gno_expr.go` (Go map zero value) | refused | `map-miss-zero` |
| Copy-on-write copies (`[]T`, `Map[K, V]` on mutation when RC > 1) | §2.2, §5 | `internal/cruntime/sys.go`, `internal/codegen/cgen/codegen_c_stmt.go`, `internal/codegen/cgen/codegen_c_expr.go` | — | value semantics (`internal/prover/prover_walk.go`, `internal/prover/prover_effects.go`) | value semantics (`Seq`/`Map` values in `internal/viperemit/viper_emit.go`) | Go slice/map copy helpers (`internal/codegen/gnogen/codegen_gno.go`) | refused | `slice-copy-separate`, `map-copy-separate` |
