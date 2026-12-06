# Active Milestone: M31 — #6344 Conformance Ledger + `aionc` Upgrade 1 (`switch`, Generic `Map[K, V]`, `scoped func` & Closures)

**Status:** DONE
**Do not modify this file during an autoresearch run.**

## Goal
Establish the Phase 8 production `gnovm` + `tm2` verification infrastructure (modeled on `gnolang/gno` Issue #6344, PR #6495, and PR #6580) and land the first wave of Aion language primitives needed to write production `gnovm` & `tm2` in pure Aion:
1. **#6344 Two-Sided Conformance Ledger (`eval/ledger.py` + `eval/ledger_manifest.json`):**
   - Tracks curated upstream `gnolang/gno` `gnovm/tests/files/` (including `#6495` `zrealm_ctw_*`/`zrealm_lend_*`/`recover_fv_*` and `#6580` `0.10` `mut`/`scoped` tests) plus 6 self-test canaries.
   - Enforces two-sided verdicts (`Clean`, `Unsupported`, `KnownIssue`, `KnownDivergence`): fails if any `Clean` test regresses OR if any `KnownIssue` silently passes without updating its verdict.
2. **`switch` / `case` / `default` Statements:**
   - Value `switch expr { case a, b: ... default: ... }` (on `i64`, `str`, `bool`) and tagless `switch { case cond: ... default: ... }` with RC-safe per-case scopes and `break` (`0` leaks).
3. **Generic `Map[K, V]` (`K ∈ {str, i64}`, ANY `V`):**
   - Deterministic sorted Perceus-RC maps for ANY value type `V` (`i64`, `str`, `Struct`, `Enum`, `Ref[T]`, `Interface`, `[]T`) with `make(Map[K, V])`, `map_set`, `map_get`, `map_has`, `map_del`, `map_keys`, `len` (`0` leaks).
4. **First-Class Closures & PR #6580-Style `scoped func` (`E105_SCOPED_ESCAPE`):**
   - Escaping Perceus-RC closures (`func(T) R`, capturing outer values including RC strings/refs cleanly with `0` leaks) and top-level function values.
   - Stack-allocated non-escaping `scoped func(T) R` callbacks (capturing outer `var` mutably with zero heap allocation), statically prevented from escaping via `E105_SCOPED_ESCAPE`.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 100 M1–M30 gates remain green.
3. **M31 gates (`PASSED == TOTAL`, `TOTAL >= 104`):**
   - **Gate 101:** `eval/tests/pass_60_switch_generic_map.ao` matches `eval/ref_m31.py switch_generic_map` with `0` RC leaks.
   - **Gate 102:** `eval/tests/pass_61_closures_scoped.ao` matches `eval/ref_m31.py closures_scoped` with `0` RC leaks.
   - **Gate 103 (negative):** `eval/tests/fail_24_scoped_escape.ao` fails `aionc check --json` with `E105_SCOPED_ESCAPE` at line 5.
   - **Gate 104:** `python3 eval/ledger.py --self-test --verify` passes all 6 two-sided drift canaries and verifies the conformance ledger manifest cleanly.
4. Full evaluation completes in `<= 280000 ms` (`COMPILE_MS <= 280000`).
