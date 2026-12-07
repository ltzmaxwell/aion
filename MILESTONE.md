# Active Milestone: M54 + M55 — Kernel-Enforced `Dir` Sandbox, Strict-Caps `gnovm`/`stdlib` & `#6344` Conformance Lift (`1,502 / 2,284` Clean)

**Status:** DONE (`169/169`, `0` leaks, `1,502/2,284` GnoVM Clean `+148`, `226/226 = 100.0%` interrealm, `0` drift)
**Do not modify this file during an autoresearch run.**

## Goal
1. **M54 — Capability Hardening & Strict-Caps Lock-In (`src/caps.go`, `packages/gnovm/aion.mod`, `apps/gnovm-runner/main.ao`, `src/stdlib/fmt/fmt.ao`, `README.md`):**
   - Upgraded `Dir` (`read_str`, `write_str`, `exists`, `sub`, `list`, `list_dir`) to walk every relative path component via kernel-enforced POSIX `openat(..., O_NOFOLLOW)` / `fstatat(..., AT_SYMLINK_NOFOLLOW)` / `fdopendir`, trapping 5/5 symlink-escape attacks (`"capability violation: symlink escapes Dir root"`).
   - Locked `packages/gnovm` permanently under `caps strict` (`packages/gnovm/aion.mod`), migrated `apps/gnovm-runner/main.ao` (`./bin/gnovm`) to `func main(os OS)` + `Dir` + `IO`, added capability-native `fmt.fprintln`/`fmt.fprintf`, verified all 13 pure `src/stdlib/*` packages under `--strict-caps`, and updated `README.md` to reflect the 5-pillar `DESIGN.md`.
2. **M55 — Compiler Short-Circuit RC Fix & GnoVM `#6344` Conformance Lift (`src/codegen_c.go`, `packages/gnovm/{ast,lexer,parser,preprocess,types,machine}.ao`, `eval/ledger_manifest.json`):**
   - Fixed a real short-circuit `&&`/`||` compiler bug in `src/codegen_c.go`: RHS managed-RC temporary hoisting is now scoped inside a statement expression `({ ... })` so `!is_nil(p) && fn(p.field)` never dereferences `NULL` before the `&&` check and never leaks RC temporaries.
   - Fixed `switch` (`cc.lhs`/`st.cond`), labeled statements (`st.init_stmt` + explicit `L: ;` empty statements), lexical block scoping for `:=`, multi-return call forwarding (`swap(swap(a, b))`), `[...]T` / negative / constant-expr / non-integer array bounds, rune escape decoding (`\xHH`, `\uHHHH`, `\UHHHHHHHH`, `\OOO`), octal/Unicode/underscore literal validation, canonical type-switch & typed-const duplicate detection (including method-order-independent interfaces), method-aware var init-cycle DFS, package-level `var` initializer checks, `fallthrough` & `break`/`continue` label target validation, `ReturnStmt` arity, concrete `var`/`assign` type compatibility, evaluated-but-not-used expr statements, duplicate package/method/field-method/composite-key checks, and `time`/`bufio` runner routing.
   - Promoted **`+148` strict exact-line-matched upstream files** to `Clean` (`+102` `gocorpus_6344_errorcheck`, `+41` `gocorpus_6344_compile`, `+5` `gnovm_upstream_general`), lifting the dual-corpus ledger from `1,354` -> **`1,502 / 2,284` Clean** (`226/226 = 100.0%` interrealm, `0` regressions, `0` drift, `0` leaks).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 166 M1–M53 gates remain green (`0` Perceus RC leaks).
3. **M54 + M55 gates (`PASSED == TOTAL`, `TOTAL >= 169`):**
   - **Gate 167:** `Dir` rejects 5/5 symlink-escape attacks via `openat(O_NOFOLLOW)` and passes valid ops (`0` leaks).
   - **Gate 168:** Strict-caps locked on `packages/gnovm`, `apps/gnovm-runner` (`main(os OS)`), and all 13 pure stdlib packages.
   - **Gate 169:** Short-circuit `&&`/`||` RC temp hoisting verified (`0` leaks) + GnoVM achieves `>= 1,500 / 2,284` Clean (`1,502 / 2,284`, `226 / 226` interrealm, `0` drift, `0` leaks).
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
