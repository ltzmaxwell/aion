# Active Milestone: M56 — GnoVM 1:1 Runtime & `#6344` Parity Lift (`1,704 / 2,284` Clean, `100%` Compile, `100%` Interrealm)

**Status:** DONE (`170/170`, `0` leaks, `1,704/2,284` Clean `+202`, `363/363 = 100.0%` compile, `339/423 = 80.1%` gocorpus run, `226/226 = 100.0%` interrealm, `0` drift)
**Do not modify this file during an autoresearch run.**

## Goal
Drive pure-Aion, strict-caps `packages/gnovm` (`packages/gnovm/aion.mod` `caps strict`) systematically toward a true 1:1 mirror of upstream `gnolang/gno` (`master` + `#6344` + `#6495` + `#6580`), verified honestly against all 2,284 SHA-256-pinned upstream files with zero regressions and zero Perceus RC leaks:
1. **Wave 1 — Closures, Loopvar, Goto, Const Groups & `gocorpus_6344_compile` `100%` (`363/363`):**
   - `env_snapshot` shallow-captured closures, Go 1.22 per-iteration `loopvar` cell cloning before `post_stmt`, backward-`goto` fresh-cell clearing (unwrapping labeled statements), `exec_stmt_list` in `if`/`for`/`range` with `goto` unwinding, `const_group`/`decl_group` local `iota` & repeated-RHS propagation, multi-pass package `const` forward-ref convergence, `[const_expr]T` array lengths, deferred builtins & `bytes.NewBuffer`/`stdlib_method:` bound methods (`defer buf.Reset()`), and type-switch / range-lhs / local-const use tracking in `preprocess.ao`/`types.ao`.
2. **Wave 2 — Runtime Semantics (`gnovm_upstream_general` + `gocorpus_6344_run` `80.1%`):**
   - UTF-8 string rune ranging (`for i, r := range s`), integer ranging, nil/non-nil `*[N]T` ranging & auto-deref indexing (`p[i]`), UTF-8 rune literal & full string escape decoding (`\xHH`, `\uHHHH`, `\UHHHHHHHH`, `\NNN`, `\a\b\f\v`), UTF-8 `string(rune)` encoding, `fallthrough`, labeled `break L` / `continue L`, `assign_into_cell` preserving `&s.X` and `a[:]` across `return` + `defer`, nil-func (`runtime error: call of nil function`) & nil-interface (`runtime error: method selector on nil interface`) panics, typed nil pointers (`(*T)(nil)`) vs typed nil interfaces (`error(nil)`), unsigned `uint`/`uint64` `^` clamping & decimal formatting, multi-value tuple arg unpacking & stdlib `...` spread, static call-free `len`/`cap` on array/pointer-to-array, local `type` declarations (`case 15:`), R3 copy realm-only scope (`str_find(def_pkg, "/r/") >= 0`), field-name equality check in `val_eq`, and dependency-ordered package `var` initialization.
3. **Wave 3 — `#6344` Typechecker Completeness (`+36` exact-line-matched `errorcheck`):**
   - Forward-declared type/struct/iface pre-registration + exact line-numbered recursive type & embedded-interface cycle DFS, interface embedded non-interface rejection, duplicate interface method param/result checks, `package main` `main`/`init` signature & decl rules, non-local qualified method receivers, `for` post-stmt `:=` rejection, `switch (i.(type))` / `switch nil` / shadowed type-switch var / case type mismatch checks, `len`/`cap`/`pkg_funcs` type inference, `append`/`make`/call-arity/non-indexable/bare-type/bare-pkg/compound-assign checks, and exact AST `key_exprs` for map/struct composite literals.
4. **Wave 4 — GnoVM Pre-Run & Runtime Guards (`+54` `gnovm_upstream_general` error tests):**
   - `validate_gno_run_file` (`preprocess.ao`) enforcing Gno spec rules: no channels (`channels are not permitted`), no dot imports, `internal/` import boundary, no shadowing `iota`, no `iota` outside `const`, no `_` as value/type, no assigning to package `func` (even before same-block shadow), branch label target & undefined label checks, and negative constant literal index / `make` bounds checks.
   - Runtime `makeslice` len/cap range guards, readonly tainted slice `append` guard, fixed array literal & indexing out-of-range formatting, and unaddressable pointer-method call guard.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 169 M1–M55 gates remain green (`0` Perceus RC leaks).
3. **M56 gate (`PASSED == TOTAL`, `TOTAL >= 170`):**
   - **Gate 170 (`eval/ref_m56.py`):** Verifies M56 runtime/checker invariants (`0` leaks) + GnoVM achieves `>= 1,700 / 2,284` Clean (`1,704 / 2,284 = 74.6%`), `363 / 363` (`100.0%`) `gocorpus_6344_compile`, `>= 339 / 423` (`80.1%`) `gocorpus_6344_run`, `226 / 226` (`100.0%`) interrealm, `0` drift.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
