# Inventory of Runtime Stops and Non-Stop Semantics Across Aion Tools (ADR 0001)

- **Step 1 baseline commit:** `edac240` (`fix/prep-shared-meaning` on top of `origin/main` `e646a9a`)
- **Final status (Steps 1–6 complete):** Every core stop in §1 is defined once in `checkKindTable` (`src/meaning_checks.go`) and lowered post-`checkFile` via `checkAndLower` (`src/meaning_lower.go`) into `f.Meaning`. C, the built-in prover/`proof_opt`/`nopanic`, Gno, SMT-LIB2, Lean 4, and Viper all consume `f.Meaning` (and reject unlowered trees). Every previously untested reachable language stop has a row in `eval/rules/*.rules` and `docs/RULE_TABLE.md`, with **0 `differs`** across all 7 tools.
- **Tools inventoried:**
  - **C (`run`)**: `src/codegen_c.go`, `src/codegen_rules.go`, `src/codegen_closures.go`, `src/runtime_*.go`, `src/caps.go`, `src/sandbox_os_c.go`
  - **Constant evaluator (`constant`)**: `src/consts.go`
  - **Built-in prover / check removal / `nopanic` (`prover`)**: `src/prover.go`, `src/prover_eval.go`, `src/prover_walk.go`, `src/prover_rules.go`, `src/proof_opt.go`, `src/nopanic.go`
  - **Viper (`viper`)**: `src/viper_emit.go`, `src/viper_builtins.go`, `src/viper_rules.go`, `src/viper_runner.go` (`viperLeavesOut`)
  - **Gno (`gno`)**: `src/codegen_gno.go`, `src/codegen_gno_builtins.go`, `src/codegen_gno_rules.go`
  - **SMT-LIB2 & Lean 4 (`smt`, `lean`)**: `src/smt.go`, `src/viper_export.go` (`leanLeavesOut`)

---

## 1. Core Language Stops (Shared Check-Kind Table Scope)

Every stop below is part of the core Aion language semantics (SPEC.md §2–§7) and belongs in the single check-kind table in Step 2.

### 1.1 Integer Arithmetic Overflow & Division by Zero

| Stop / C message | SPEC | C (`file:line`) | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"integer overflow"` (`+`, `-`, `*` on `i64`, `i8/i16/i32`) | §3.1 | `codegen_c.go:479-481` | `consts.go:118-121` | `prover_eval.go:993`, `proof_opt.go:113`, `nopanic.go:411` | `viper_emit.go:2124, 4811` | `codegen_gno.go:3338-3365, 3718` | `viper_export.go:316-318, 1254-1256` | `add`, `sub-mul`, `narrow-add`, `narrow-signed`, `compound-assign`, `field-assign-overflow` |
| `"integer overflow"` (`+`, `-`, `*` on `u64`, `u8/u16/u32`) | §3.1 | `codegen_c.go:487-489` | `consts.go:121` | `prover_eval.go:993`, `proof_opt.go:113`, `nopanic.go:411` | `viper_emit.go:2124, 4811` | `codegen_gno.go:3413-3437, 3729-3733` | `viper_export.go:316-318, 1254-1256` | `unsigned-sub`, `unsigned-add-mul` *(new)*, `narrow-add`, `narrow-mul-div` *(new)* |
| `"integer overflow"` (unary `-` on signed `i64`, `i8/i16/i32`) | §3.1 | `codegen_c.go:482` | `consts.go:118-121` | `prover_eval.go:809`, `proof_opt.go:143`, `nopanic.go:411` | `viper_emit.go:2071, 4356` | `codegen_gno.go:3401, 3724` | `viper_export.go:263-265, 1207-1209` | `negate-signed`, `negate-narrow` |
| `"integer overflow"` (unary `-` on unsigned `u64`, `u8/u16/u32`) | §3.1 | `codegen_c.go:490` | `consts.go:121` | `prover_eval.go:809`, `proof_opt.go:143`, `nopanic.go:411` | `viper_emit.go:4358` | `codegen_gno.go:3467, 3739` | `viper_export.go:263-265, 1207-1209` | `negate-unsigned` |
| `"division by zero"` (`/` and `%` on signed & unsigned ints) | §3.1 | `codegen_c.go:483-484, 491-492` | `consts.go:401` | `prover_eval.go:989`, `proof_opt.go:128`, `nopanic.go:409` | `viper_emit.go:2128, 4818, 4829` | `codegen_gno.go:3375, 3388, 3447, 3457, 3720-3722, 3735-3737` | `viper_export.go:325, 1262` | `divide`, `remainder`, `unsigned-divide` *(new)*, `narrow-mul-div` *(new)*, `nopanic-if`, `inline-function-own-requires` |
| `"integer overflow"` (`MIN / -1` on signed ints) | §3.1 | `codegen_c.go:483` | `consts.go:118-121` | `prover_eval.go:989`, `proof_opt.go:128`, `nopanic.go:409` | `viper_emit.go:2130, 4821` | `codegen_gno.go:3378, 3720` | `viper_export.go:327, 1267-1269` | `divide`, `divide-narrow` |
| `"number too large in a struct invariant"` (`__int128` overflow in `aion_wide_{add,sub,mul}`) | §7.1 | `codegen_rules.go:490, 495, 500` | — | `prover_rules.go:137` (`nopanic` refuses unproved) | **left out** (`viperLeavesOut`, `viper_runner.go:179`) | **differs** (64-bit `"integer overflow"`) | Lean: **left out** (`leanLeavesOut`, `viper_export.go:2228`); SMT: refused | `rule-invariant-too-large` *(new)*, `rule-exact-arithmetic` |
| `"division by zero"` (in a struct invariant, `aion_wide_{div,mod}`) | §7.1 | `codegen_rules.go:504, 508` | — | `prover_rules.go:137` | `viper_rules.go:31`, `viper_emit.go:4818, 4829` | `codegen_gno.go:3375, 3388` | Lean: `viper_export.go:1262`; SMT: refused | `rule-invariant-div0` *(new)* |
| `"integer overflow in a struct invariant"` (narrowing cast in `aion_wide_fit`) | §7.1 | `codegen_rules.go:512` | — | `prover_rules.go:137` | `viper_emit.go` (bounds check) | **differs** (wraps narrow cast) | Lean: `viper_export.go:1207-1269`; SMT: refused | `rule-invariant-narrow` *(new)* |

### 1.2 Bitwise Shifts

| Stop / C message | SPEC | C (`file:line`) | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"shift count out of range"` (`i64 << b`, `i64 >> b`, `b < 0 \|\| b >= 64`) | §3.3 | `codegen_c.go:505, 509, 522, 526` | `consts.go:422` | `nopanic.go:415-424` (no elision in `proof_opt.go`) | `viper_emit.go:4845, 4857` | `codegen_gno.go:3478, 3488, 3518, 3528` | refused | `shift-left`, `shift-right`, `shift-right-negative` *(new)* |
| `"shift count out of range"` (`u64 << b`, `u64 >> b`, `b >= 64`) | §3.3 | `codegen_c.go:514, 518` | `consts.go:422` | `nopanic.go:415-424` | `viper_emit.go:4845, 4857` | `codegen_gno.go:3498, 3508` | refused | `shift-unsigned` *(new)* |

### 1.3 Indexing, Slice Creation & SIMD Bounds

| Stop / C message | SPEC | C (`file:line`) | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"slice index %lld out of bounds (len %lld)"` (read, write, `with mut xs[i]`) | §2.2, §5 | `runtime_sys.go:251, 259`, `codegen_c.go:720, 5372` | — | `prover_eval.go:731-733`, `prover_walk.go:137-141`, `proof_opt.go:98` | `viper_emit.go:3076, 4064, 4465, 5204` | Go runtime panic (`index out of range`; table rows do not pin message) | refused | `index-checked`, `index-write-checked`, `index-below-zero`, `mut-element`, `write-forgets-length`, `inline-function-check-kept` |
| `"str index %lld out of bounds (len %lld)"` (`str_byte(s, i)`) | §2.2 | `runtime_sys.go:115`, `codegen_c.go:720` | — | `nopanic.go:351`, `prover_eval.go:744` | `viper_builtins.go:616` | Go runtime panic (`codegen_gno_builtins.go:61`; **differs** on `string-index-negative` which pins `"str index"`) | refused | `string-index-checked`, `string-index-negative` *(new)* |
| `"slice length must be >= 0"` (`make([]T, n)`) | §2.2 | `runtime_sys.go:151` | — | `nopanic.go:355` | `viper_builtins.go:367` | Go runtime panic (`codegen_gno.go:2210`; table row does not pin message) | refused | `make-zero` |
| `"simd_load_u8x16 bounds check failed"` (and `u8x32`, `f32x4`, `i32x4`) | M82 | `runtime_simd.go:227, 253, 279, 715` | — | `prover_eval.go:766, 1132`, `proof_opt.go:189`, `nopanic.go:358` | `viper_builtins.go:1072` | refused (`no Gno equivalent`) | refused | `simd-load-bounds` *(new)* |
| `"simd_load_str_u8x16 bounds check failed"` (and `u8x32`) | M82 | `runtime_simd.go:234, 260` | — | `prover_eval.go:766, 1132`, `proof_opt.go:189`, `nopanic.go:358` | `viper_builtins.go:1072` | refused | refused | `simd-load-str-bounds` *(new)* |
| `"simd_store_u8x16 bounds check failed"` (and `u8x32`, `f32x4`, `i32x4`) | M82 | `runtime_simd.go:242, 268, 287, 723` | — | `prover_eval.go:766, 1132`, `proof_opt.go:189`, `nopanic.go:358` | `viper_builtins.go:1102` | refused | refused | `simd-store-bounds` *(new)* |

### 1.4 Nil Dereferences & Nil Calls

| Stop / C message | SPEC | C (`file:line`) | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"nil Ref[T] dereference"` (field read/write, `with`, `mut` & by-value methods, interface trampoline) | §2.3 | `codegen_c.go:340, 350, 366, 371, 1975, 2843, 4991, 5082, 5230, 5389` | — | `nopanic.go:428-447`, `prover_eval.go:415`, `proof_opt.go:272, 555` | `viper_emit.go:3037, 4396-4428, 5217` | `codegen_gno.go:1339, 3223` (fields); **differs** on `mut`/value methods (Go nil-ptr panic) | refused | `ref-nil`, `ref-write-nil`, `ref-val-method-nil` *(new)*, `ref-mut-method-nil` *(new)* |
| `"nil interface method call"` | §2.3 | `codegen_c.go:4839` | — | `nopanic.go:509` (refuses unknown interface dispatch) | **left out** (`viperLeavesOut`, `viper_runner.go:178`; Aion contracts lack `is_nil(iface)` so interface-returning callees cannot promise non-nil) | **differs** (Go nil-pointer panic) | refused | `nil-interface-call` *(new)* |
| `"nil function value call"` | §2.3 | `codegen_c.go:4857` | — | `nopanic.go:506`, `prover_eval.go:1085` | `viper_emit.go:4970` / call check | refused (`function/closure type is unsupported`) | refused | `nil-func-call` *(new)* |
| `"nil Mutex[T] dereference"` | §2.3, §5 | `codegen_c.go:3039, 3083`, `codegen_closures.go:796` | — | `prover_walk.go:225` (`nopanic` refuses) | **left out** (`viperLeavesOut`, `meaning.go:210`) | refused (`concurrency handle type unsupported`) | refused | `mutex-nil` *(new)* |
| `"map key not found"` (`map_get` miss on `!hasZero(V)`) | §2.2 | `runtime_sys.go:433`, `codegen_closures.go:885` | — | `nopanic.go:355, 635, 817` (`--viper` discharges `map_has`) | `viper_builtins.go:591`, `viper_emit.go:2212` | `codegen_gno.go:414, 2772` (`_aion_map_get_*`) | refused | `enum-map-get-miss` *(new)* |
| `"use of uninitialized enum value"` (`chan_recv*` `!ok` read on `!hasZero(T)`) | §2.2 | `codegen_c.go:2934, 3987, 5938`, `codegen_rules.go:431` | — | `nopanic` refuses `chan_recv*` | `viper_emit.go:2125, 3114, 4543`, `viper_rules.go:158` | refused (`concurrency handle type unsupported`) | refused | `enum-chan-recv-uninit` *(new)* |
| `"invalid enum tag"` (`extern "C"` boundary & `match`/`?` defense-in-depth) | §2.2 | `enum_zero.go:147`, `codegen_c.go:3552, 3595, 6093`, `codegen_closures.go:997`, `codegen_rules.go:453, 478` | — | `extern "C" ... nopanic` trusted (`SPEC.md:367`) | **left out** (`viperLeavesOut`, `meaning.go:213`) | refused (`extern "C"` unsupported) | refused | `TestEnumZeroSafetyExternCInvalidTag` |

### 1.5 Borrow / Exclusivity Locks (`Ref[T]` & `mut`)

| Stop / C message | SPEC | C (`file:line`) | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"exclusivity violation: cannot mutate borrowed Ref[T]"` | §5 | `codegen_c.go:343, 345` | — | `nopanic.go:451`, `prover_walk.go:241` | **left out** (`viperLeavesOut`, `viper_runner.go:175`) | refused (`with mut projection unsupported`) | refused | `with-ref-lock` |
| `"exclusivity violation: cannot read Ref[T] while mutably borrowed"` | §5 | `codegen_c.go:289, 294, 353, 355, 5389` | — | `nopanic.go:453`, `prover_walk.go:241` | **left out** (`viperLeavesOut`, `viper_runner.go:174`) | refused | refused | `with-ref-read-lock` |
| `"exclusivity violation: Ref[T] is already borrowed"` | §5 | `codegen_c.go:265, 270, 374, 376` | — | `nopanic.go:487`, `prover_walk.go:241` | **left out** (`viperLeavesOut`, `viper_runner.go:173`) | refused | refused | `with-ref-double-lock` *(new)* |
| `"exclusivity violation: aliased Ref[T] in call to %s"` | §5 | `codegen_c.go:5125` | — | `nopanic.go:663` | modeled via `acc(...)` perms | **differs** (no runtime check; returns `2`) | refused | `call-aliased-ref` *(new)*, `call-aliased-ref-field` *(new)* |
| `"exclusivity violation: aliased mut arguments in call to %s"` | §5 | `codegen_c.go:5132` | — | `nopanic.go:666` | modeled via `acc(...)` perms | refused (`mut scalar/value writeback unsupported`) | refused | *(guarded statically by `E102_MUT_ALIAS` for non-Ref places and by line 5125 first for `Ref` places)* |

### 1.6 Call Depth & Stack Exhaustion

| Stop / C message | SPEC | C (`file:line`) | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"stack overflow: recursion depth limit exceeded"` | §4 | `codegen_c.go:468` (depth cap `2048`) | — | `ends.go` (recursion depth not bounded by `nopanic`) | **left out** (`viperLeavesOut`, `viper_runner.go:176`) | `_aionCallDepth >= 4096` (standalone `emit-gno`; Go stack / gas in `--for-verify`) | refused | `recursion-limit` |
| `"stack overflow: thread stack exhausted"` | §4 | `codegen_c.go:460` | — | — | **left out** (`viperLeavesOut`, `viper_runner.go:177`) | Go stack limit | refused | *(OS stack-size dependent; covered with `recursion-limit` and `TestViperSaysWhatItLeavesOut`)* |

### 1.7 Contracts, Loop Invariants, Struct Rules & Assertions

| Stop / C message | SPEC | C (`file:line`) | Constant | Prover / ProofOpt / `nopanic` | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `"precondition failed in %s (line %d)"` (`requires`) | §7.1 | `codegen_c.go:2332` | — | `prover_eval.go:1551`, `nopanic.go:520` | `viper_emit.go:5081` (`requires`) | `codegen_gno.go:980` | `viper_export.go:776, 1374-1385` | `requires-at-entry`, `nopanic-own-requires` |
| `"postcondition failed in %s (line %d)"` (`ensures`) | §7.1 | `codegen_c.go:2632, 3309` | — | `prover.go:1624`, `proof_opt.go:276, 511`, `nopanic.go:713` | `viper_emit.go` (`ensures`) | `codegen_gno.go:1116` | `smt.go:322-402`, `viper_export.go:795-836` | `ensures-at-return` |
| `"loop invariant failed at entry (line %d)"` | §7.1 | `codegen_c.go:2930` | — | `prover_walk.go:910-926, 1002, 1053`, `proof_opt.go:158`, `nopanic.go:719-735` | `viper_emit.go` (`invariant`) | **differs** (comments only, no runtime check) | refused | `loop-invariant-entry-stops` *(new)*, `loop-invariant-broken` |
| `"loop invariant failed in body (line %d)"` | §7.1 | `codegen_c.go:2971` | — | `prover_walk.go:910-935, 1053`, `proof_opt.go:158`, `nopanic.go:719-735` | `viper_emit.go` (`invariant`) | **differs** (comments only, no runtime check) | refused | `loop-invariant-body-stops` *(new)*, `loop-invariant-at-break` |
| `"struct invariant of %s failed"` (build, whole use, field write, `mut` param, `with mut`, `Ref` field, fn-value wrapper) | §7.1 | `codegen_rules.go:134`, `codegen_closures.go:928` | — | `prover_rules.go:137-466`, `proof_opt.go:174` | `viper_emit.go:4722`, `viper_rules.go:31` | `codegen_gno_rules.go:298` | `viper_export.go:743, 812, 1282, 1368` | `rule-built`, `rule-fields-written`, `rule-mut-parameter`, `rule-with-mut`, `rule-mut-field`, `rule-ref-field`, `rule-assumed-for-parameters` |
| `"assertion failed at line %d"` (`assert(cond)`) | §7.1 | `codegen_c.go:4728` | — | `nopanic.go:349` | `viper_builtins.go:862` | `codegen_gno.go:1237, 1598, 1604`, `codegen_gno_builtins.go:16` | refused | `assert-stops`, `path-ends-in-assert` |
| `<user msg>` (`assert(cond, msg)`) | §7.1 | `codegen_c.go:4733` | — | `nopanic.go:349` | `viper_builtins.go:862` | `codegen_gno_builtins.go:23` | refused | `assert-message` |

*Decision on `preserves`:* `preserves` is Viper-only (no runtime check node; remains `tier2_pending` in the built-in prover). Documented in SPEC §7.1 alongside `requires` and `ensures`.

*Note on Viper-only static proof assertions (no C trap):* `viper_emit.go:1344, 1454, 1535, 1575, 1969, 1980, 2015, 2811-2847, 3208, 3249, 3393-3401, 4902-5157, 5280`, `viper_builtins.go:871, 949`, and `viper_runner.go:532` emit `assert` for `proof_assert`, `decreases` termination measures, ghost-purity guards, `Mutex`/`Chan` resource invariants, and vacuity probes.

---

## 2. Defensive & System Runtime Stops in Core C Runtime

These stops live in `codegen_c.go`, `runtime_sys.go`, and `runtime_threads.go` to protect against resource exhaustion, internal invariants, or ambient I/O failures.

| C message | C (`file:line`) | Reachability / Existing coverage |
| :--- | :--- | :--- |
| `"%s ended without returning a value"` | `codegen_c.go:2525` | Statically prevented by `checkExits` (`E200_TYPE_ERROR`); Gno equivalent: `panic("unreachable")` at `codegen_gno.go:1080`. |
| `"push on nil slice"` | `runtime_sys.go:200` | Unreachable in pure Aion (zero-initialized slices allocate an empty header). |
| `"map_set on nil map"` | `runtime_sys.go:374, 492` | Unreachable in pure Aion (zero-initialized maps allocate an empty header). |
| `"idmap_put on nil IdMap"` / `"idmap_put: nil Ref key"` / `"idmap allocation size overflow"` / `"idmap growth overflow"` | `runtime_sys.go:597-624` | Tested by `idmap_test.go`; refused in `nopanic`, Viper, SMT, Lean, and `emit-gno`. |
| `"negative allocation size"` / `"allocation size overflow"` / `"slice allocation size overflow"` / `"slice growth overflow"` / `"map growth overflow"` / `"out of memory"` | `codegen_c.go:67, 96, 108, 134, 137, 144, 150, 188, 208`, `runtime_sys.go:153, 202, 214, 385, 503` | Host OOM / size-overflow guards (`mem_safety_test.go`). |
| `"sandbox violation: memory limit exceeded (%lld > %lld bytes)"` (`exit(98)`) | `codegen_c.go:76-77, 101-102` | Sandbox memory cap (`sandbox_test.go`, `mcp_sandbox_redteam_test.go`). |
| `"aion leak detected: %lld live allocs"` | `codegen_c.go:1322` | Test-runner exit invariant (every `TestRuleTable` and `aionc test` run enforces 0 leaks). |
| `"invalid or already-joined thread handle"` | `runtime_threads.go:546` | Tested by `s05.rules:520` (`thread-joined-twice`). |
| `"thread_spawn failed"` / `"sandbox violation: more than %d threads at once"` (`exit(98)`) | `runtime_threads.go:528-529, 538` | OS thread creation failure / sandbox thread limit (`sandbox_test.go`). |
| `Mutex` / `Chan` invalid handle (`aion_fail(kind)`) | `runtime_threads.go:282, 287, 314, 319` | Generational handle table guards (`runtime_threads.go`). |
| `"negative channel capacity"` | `codegen_closures.go` | Checked by Viper; refused in `nopanic`; `s02.rules` (`channel-negative-room`). |
| `"deadlock: a channel waits and no other thread runs"` | `runtime_threads.go` | **left out** by Viper; refused in `nopanic`; `s02.rules` (`channel-waits-alone`). |
| `"args_get: index out of bounds"` | `codegen_c.go:732` | Ambient CLI builtin (`eval/tests/`). |
| `"file_len: open failed"` / `"file_read_bytes: open/seek failed"` / `"file_read_bytes: short read"` / `"file_append_line: open failed"` | `codegen_c.go:743`, `runtime_sys.go:291, 294, 637` | Ambient file I/O builtins (forbidden in `--strict-caps` / sandbox). |
| `"sandbox violation: signal trapping denied"` / `"sandbox violation: env capability denied"` | `runtime_sys.go:683, 697, 711` | Sandbox runtime defense-in-depth (`sandbox_test.go`). |

---

## 3. Capability, Sandbox, Crypto, GPU & Simulator Stops

All remaining `aion_fail` / `exit` calls live in domain-specific runtime modules outside SPEC §1–§5/§7 and are tested by their dedicated Go suites (`sandbox_test.go`, `mcp_sandbox_redteam_test.go`, `blind_r2_*_test.go`, `sim_test.go`, `gpu_*_test.go`):

- **`src/caps.go`** (L614, 635, 686, 700, 708, 738, 765, 775, 786–797, 825–855, 918–934, 997–1045, 1069–1112, 1176–1334, 1364–1467, 1539, 1584–1590, 1647, 1668): uninitialized capability tokens, `Rand.range requires hi > lo`, `Dir` path validation / symlink / RO / handle-table / exec-buffer violations, sandbox capability denials.
- **`src/runtime_net.go`** (L134, 140, 223–284, 344, 351, 571, 653–656, 688): invalid/closed socket handle, sandbox net destination/lookup/private-IP/listen/unix-socket denials, thread cwd restoration failure.
- **`src/sandbox_os_c.go`** (L86, 90, 100, 114, 132, 170, 174, 186, 443, 446, 532, 543, 549): fail-closed Linux Landlock, `seccomp-bpf`, `RLIMIT_NPROC`, `PR_SET_PDEATHSIG`, and `PR_SET_NO_NEW_PRIVS` setup errors.
- **`src/runtime_crypto.go`** (L262, 273, 347, 353, 356): `ed25519_pubkey`/`ed25519_sign` invalid 64-hex seed, `csprng_bytes` > 16 MiB limit or `/dev/urandom` read error.
- **`src/runtime_gpu.go`** (L109, 122, 142, 152, 173–174, 252–253, 340–343, 402–405, 464–467, 585, 604, 728, 754–756): experimental GPU tensor dimension, nil-slice, and bounds checks.
- **`src/runtime_sim.go`** (L138–139, 148, 284–286, 375, 618, 724, 876, 882, 897): `aion sim` fault-list read error (`exit(2)`), deadlock detector (`exit(97)`), `SIM_MAX_FIBERS`, OOM, read-only VFS `Dir`.

---

## 4. Cross-Tool Mismatches Resolved by Steps 2–6

At Step 1 (`edac240`), the rule table recorded **11 Gno `differs` rows** plus 3 conservative `part` rows in Viper/SMT/Lean (`remainder` on `MIN % -1 == 0`, `rule-exact-arithmetic` on Lean). All of them are now resolved (**0 `differs` across all 7 tools**):

- **Step 2 (`8503467`, `f3b698c`):** Added `checkKindTable` (`src/meaning_checks.go`), `checkAndLower` (`src/meaning_lower.go`), and switched C (`codegen_c.go`, `codegen_rules.go`, `codegen_closures.go`, `runtime_sys.go`, `runtime_simd.go`) to read `f.Meaning` and emit `AION_MSG_*` macros from the table.
- **Step 3 (`11262b2`):** Switched the built-in prover, `proof_opt.go`, and `nopanic.go` to read lowered `CheckNode`s and `ArithMeaning`/`IndexMeaning`/`CastMeaning`, deleting `SyncFromElisions` and all 9 legacy `Safe*` maps.
- **Step 4 (`2248415`):** Switched Gno codegen to `f.Meaning` and `gnoPanicMsg` (`checkKindTable`), eliminating all 11 Gno `differs`:
  - `string-index-negative`, `ref-val-method-nil`, `ref-mut-method-nil`, `nil-interface-call` (`_aion_str_byte`, `_aion_ref_*`, `_aion_iface_*`);
  - `recursion-limit` (`_aionCallDepth` 4096 guard);
  - `call-aliased-ref` (pairwise aliased `Ref` guard);
  - `loop-invariant-entry-stops`, `loop-invariant-body-stops` (runtime loop invariant checks on entry, iteration, and `continue`);
  - `rule-exact-arithmetic`, `rule-invariant-too-large`, `rule-invariant-narrow` (pure-Go 128-bit `_aion_i128` helpers for `ArithExact` / `CastExactFit`).
- **Step 5 (`6761ca2`):** Switched SMT-LIB2 and Lean 4 (`src/smt.go`, `src/viper_export.go`) to `f.Meaning`, upgrading `remainder` (SMT `part` → `yes`) and `rule-exact-arithmetic` (Lean `part` → `yes`).
- **Step 6 (`65701bb`):** Switched Viper (`src/viper_emit.go`, `src/viper_builtins.go`) to `f.Meaning` (keeping Viper's own heap/copy model), upgrading `remainder` (Viper `part` → `yes`).

---

## 5. Design Notes for Step 2 (Check-Kind Table & Post-`checkFile` Lowering)

- **Single `checkAndLower` entry point after `checkFile`:** `lowerUnit` runs before `checkFile` (`pkg.go:481, 649`), before `f.ExprTypes` exists. Place the shared-meaning lowering **after `checkFile`** behind one shared entry point covering every `checkFile` caller (`main.go`, `sandbox.go`, `mcp_sandbox.go` ×2, `sim.go`, `pkg.go`, `lsp_check.go`, `test_runner.go`), and make every switched tool fail loudly if handed an unlowered tree.
- **Explicit node linking during Steps 2–5:** While a separate lowered tree copy scaffolds unswitched tools, maintain an explicit, unit-tested map linking original AST nodes to lowered check nodes so check removal can never drop the wrong check. At the end (Step 6), no stop decision may read the unlowered tree.
- **Keep C stop messages verbatim** in the check-kind table and cover M82 `SafeSimd` (`simd_{load,store}_*`) checks alongside core language checks.

---

## 6. Non-Stop Semantic Behaviors Decided Per Tool (ADR Design Items 2 & 3)

These behaviors do not stop the program, yet each tool currently encodes them independently. Step 2's arithmetic mode flags (`wrapping` / `checked` / `exact`) and explicit copy/write nodes must cover them:

| Behavior | SPEC | C (`file:line`) | Constant | Prover | Viper | Gno | SMT / Lean | Rule-table row(s) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Narrowing integer casts wrap modulo $2^W$ (`i8(x)`, `u8(x)`, ..., `u64(x)`) | §3.4 | `codegen_c.go:3446, 3531, 3633, 3864` (C cast) | `consts.go:91-92, 123, 209` | `prover_eval.go:397-405` (`toInt`/`convert`, fresh on narrow/sign-change) | `viper_builtins.go:348`, `viper_types.go:557-565` (`wrapI*`/`wrapU*`) | `codegen_gno.go:2695, 3023` (Go cast) | `viper_export.go:118, 942` (`smtCoerceNarrowInt`, `leanCoerceNarrowInt`) | `cast-narrow`, `cast-sign` |
| `float` → `int` gives `0` for `NaN` and out-of-range values | §3.4 | `codegen_c.go:537-620` (`aion_f64_to_*`, `aion_f32_to_*`) | `consts.go:126-168` (float const folding) | opaque (`fresh`) | `viper_types.go:763-780` (`fToI8`..`fToU64`) | `codegen_gno.go:3014-3017, 3590-3640` (`_aion_f64_to_*`) | refused | `cast-float-to-int`, `cast-nan` |
| `MIN % -1 == 0` (no trap) | §3.1 | `codegen_c.go:484` | `consts.go:401` (exact math) | `prover_eval.go:989` | `viper_emit.go:4832` *(stricter: asserts `!(MIN && -1)`, Step 2 arithmetic work)* | `codegen_gno.go:3391, 3722` | `viper_export.go:327` *(stricter: asserts `!(MIN && -1)`)*; Lean: exact `Int.tmod` | `remainder` |
| `wrap_add`, `wrap_sub`, `wrap_mul` (64-bit two's-complement wrapping) | §3.1 | `codegen_c.go:530-532, 4717` | `consts.go` (non-const refused or folded via `wrap_*`) | opaque (`fresh`) | `viper_builtins.go:338-348` (`wrapI64`) | `codegen_gno.go:2247-2249, 2736` (Go `+`/`-`/`*`) | refused | `wrapping`, `wrapping-sub-mul`, `wrap-constants` |
| Sub-slices clamp (`xs[lo:hi]`, `str_slice(s, lo, hi)`) | §2.2 | `runtime_sys.go:90-103, 236-248`, `codegen_c.go:3686-3715` | — | `prover_eval.go:623-629` | `viper_emit.go:4473` (clamped `Seq` slice) | `codegen_gno.go:2304, 2799` (clamping helper) | refused | `subslice-clamps`, `subslice-ends-below-zero` |
| Map miss returns zero value (`map_get(m, k)`) | §2.2 | `runtime_sys.go:406, 523`, `codegen_c.go:4341-4349` | — | opaque (`fresh`) | `viper_builtins.go:542` (`k in m ? m[k] : default`) | `codegen_gno.go:2335, 2724` (Go map zero value) | refused | `map-miss-zero` |
| Copy-on-write copies (`[]T`, `Map[K, V]` on mutation when RC > 1) | §2.2, §5 | `runtime_sys.go:178-198, 339, 458`, `codegen_c.go:2786, 2881-2886, 4319, 4388, 4670, 5364` | — | value semantics (`prover_walk.go`, `prover_effects.go`) | value semantics (`Seq`/`Map` values in `viper_emit.go`) | Go slice/map copy helpers (`codegen_gno.go`) | refused | `slice-copy-separate`, `map-copy-separate` |
