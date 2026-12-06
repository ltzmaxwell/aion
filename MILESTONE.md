# Active Milestone: M32 — Certified `packages/gnovm` Frontend in Pure Aion (#6344 Metered Accumulate-Mode Preprocessor + #6580 Static `mut`/`scoped` Checker)

**Status:** DONE (106/106, 0 leaks, 78105 ms)
**Do not modify this file during an autoresearch run.**

## Goal
Build the production Go/Gno compiler frontend of `gnovm` in pure zero-GC Aion (`packages/gnovm/`), directly implementing the architecture of `gnolang/gno` Issue #6344 and PR #6580:
1. **Full Go/Gno Lexer (`packages/gnovm/lexer.ao`):**
   - All Go/Gno tokens, auto-semicolon insertion (matching `go/scanner`), raw & interpreted strings, rune literals, comments, `// PKGPATH:` & `// GNO:` directives, and `0.10` `mut`/`scoped` keywords.
2. **Full Go/Gno AST & Parser (`packages/gnovm/ast.ao`, `packages/gnovm/parser.ao`):**
   - `package`, single/grouped `import`, `const`/`var`/`type` (`struct`, `interface`, `*T`, `[]T`, `[N]T`, `map[K]V`, `func`, `mut`, `scoped`), `func` with receivers & `cur realm`, `if` (with init), `for` (C-style/while/range), `switch`/`case`/`default`, `defer`, `return` (multi-value), composite literals, closures, `cross(cur)`, type assertions `v.(T)` & `v.(mut *T)`.
3. **Metered Accumulate-Mode Preprocessor & #6580 Interrealm v3 Static Checker (`packages/gnovm/preprocess.ao`):**
   - Accumulates ALL diagnostics in a single pass with `OpCPUSlopeCheckNode` gas metering.
   - Detects init cycles (#6347), duplicate decls & undefined names (#6348), and arg count mismatches (#6362).
   - Enforces PR #6580 static checks on `// GNO: 0.10` packages: Boundary Laws **B1/B2**, deep read-only vs `mut` writes, `scoped` escape (**R2/R4**), `v.(mut *T)` on read-only `any` / in `RO` mode, and **R3** foreign realm value prohibition — matching upstream refusal texts.
4. **Upstream Stress-Test:** Parses real upstream `.upstream_gno/gnovm/tests/files/` fixtures (including `#6495` and `#6580` tests) cleanly with `0` Perceus RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 104 M1–M31 gates remain green.
3. **M32 gates (`PASSED == TOTAL`, `TOTAL >= 106`):**
   - **Gate 105:** `packages/gnovm` emits a `"proven"` certificate and passes `verify-cert`.
   - **Gate 106:** `eval/tests/pass_62_gnovm_frontend.ao` builds and passes `eval/ref_m32.py frontend` (verifying full Go/Gno parsing, #6344 accumulate-mode multi-error reporting + init-cycle detection + gas metering, #6580 B1/B2/RO-write/scoped-escape/v.(mut *T)/R3 checks, AND parsing real upstream `.gno` files with `0` Perceus RC leaks).
4. Full evaluation completes in `<= 300000 ms` (`COMPILE_MS <= 300000`).
