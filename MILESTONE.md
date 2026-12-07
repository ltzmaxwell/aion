# Active Milestone: M57 — GnoVM 1:1 Runtime, Static Guards & `#6344` Parity Lift (`1,853 / 2,284` Clean, `92.0%` Go Run)

**Status:** DONE (`125/125`, `0` leaks, `1,853/2,284` Clean `+146`, `363/363 = 100.0%` compile, `389/423 = 92.0%` gocorpus run, `837/1060 = 79.0%` gnovm, `264/438 = 60.3%` errorcheck, `226/226 = 100.0%` interrealm, `0` drift)
**Do not modify this file during an autoresearch run.**

## Goal
Advance pure-Aion, strict-caps `packages/gnovm` (`caps strict`, `0` Perceus RC leaks) aggressively toward 1:1 parity with upstream `gnolang/gno` (`master` + `#6344` + `#6495` + `#6580`), verified honestly against all 2,284 SHA-256-pinned upstream files under the hardened `eval/ledger.py` grader:
1. **Wave 1A + 1B — Core Runtime & Aion `u64` Codegen (`gocorpus_6344_run`: `339 -> 389 / 423 = 92.0%`, `+50`):**
   - Fixed Aion `src/codegen_c.go` bitwise/shift (`<<`, `>>`, `&`, `|`, `^`) on `u64` to stay in `uint64_t` rather than casting to signed `int64_t`.
   - Implemented full Go `fmt` flags/widths/verbs (`%08x`, `%#x`, `%+d`, `%q`, `%T`, `%p`, `%c`, `%b`, `%o`), `fmt.Sprint`/`Print` non-string spacing, `fmt.Fprintf`/`Fprint`/`Fprintln`, `io.WriteString`, `bytes.NewBufferString`, IEEE-754 exact `math.Float32bits`/`Float32frombits`, `math.Pow`/`Sqrt`/`Exp`/`Log`/`Sin`/`Cos`/`Mod`, and `|x| >= 2^52` exact guards in `math.Trunc`/`Floor`/`Ceil`.
   - Fixed Go-spec integer/unsigned arithmetic (`binary_int_type`, `&^`, unsigned 64-bit `/` `%` `>>` `<` `<=` `>` `>=`, `INT64_MIN / -1`, shifts `>= 64`), float compound assignments (`+=`, `-=`, `*=`, `/=`) & bitwise/shift compound assignments (`&=`, `|=`, `^=`, `&^=`, `<<=`, `>>=`), constant `-0.0` -> `+0.0` vs runtime `-0.0` (`is_const`), and lexer leading/trailing-dot float literals (`0.`, `.0`, `1.e-10`).
   - Fixed Go-spec `AssignStmt` LHS-before-write with deferred write-step panic preservation (`i, m[i] = 1, 2`, `arr, arr[len(arr)-1] = ...`, `s[0], s[9] = 1, 2`, `m[2], *p = 42, 2`), named returns with `_` slots, multi-var package declarations (`var a, b = foo()`), transitive func/method init dependency ordering, interface `iface_slot` & typed-nil != `nil`, interface method expressions (`error.Error`, `I.m`), BFS shallowest-depth embedded method/field promotion, nil-`*T` value-receiver panics at execution time (respecting `defer`), uncomparable `==`/`!=` & unhashable non-nil map key panics, nil-map `delete` no-op, and arbitrary LHS lvalues in `for ... = range`.
2. **Wave 2 — GnoVM Pre-Run & Runtime Guards (`gnovm_upstream_general`: `515 -> 591 / 814 = 72.6%`, `+76`):**
   - Added `validate_file_static` (`break`/`continue`/`fallthrough` out-of-place, return arity mismatch, `defer` discarding `len`/`cap`/`make`/`new`/`append`), constant conversion overflow & typed/untyped float-to-int / float64-to-float32 / bigint-to-float32 guards, `make` constant arg validation, ellipsis-array negative/`MaxInt64`/overflow key guards, duplicate string keys in map literals, `copy` readonly-tainted slice guard (`n > 0`), `if`/`for` typed-bool condition guard, `len`/`cap` invalid type formatting (`struct{A int; B int}`), builtin-as-value rejection, import cycle detection (`import6.gno`), pure-package-cannot-import-realm (`import11.gno`), and `internal/` boundary (`import12.gno`).
3. **Wave 3 — `#6344` Typechecker & Lexer Parity (`gocorpus_6344_errorcheck`: `244 -> 264 / 438 = 60.3%`, `+20`):**
   - Undefined/non-type checking on function receivers, params & returns (`tc_check_type_ref`), multi-value calls in multi-RHS assignments, single-call return arity & return assignability, `FuncLit` & `*A` array-pointer index type inference, local/package typed constant tracking (`const_types`), type-switch unused variable check, composite literal basic-type & duplicate slice index checks, calling package/constant rejection, invalid import path check, and `"\'"` / `'''` escape/rune literal checks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all M1–M56 gates remain green (`0` Perceus RC leaks).
3. **M57 gate (`PASSED == TOTAL`, `TOTAL >= 125`):**
   - **Gate 171 (`eval/ref_m57.py`):** Verifies M57 runtime/static/checker invariants (`0` leaks, `0` OOG) + GnoVM achieves `>= 1,853 / 2,284` Clean (`81.1%`), `363 / 363` (`100.0%`) compile, `>= 389 / 423` (`92.0%`) gocorpus run, `>= 837 / 1,060` (`79.0%`) gnovm, `>= 264 / 438` (`60.3%`) errorcheck, `0` drift.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
