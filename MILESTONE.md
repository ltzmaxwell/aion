# Active Milestone: M39 — Phase 9: Complete `#6495` R2 Lend & Single-Binding Alias Engine + `#6580` v3 Parity (64/64 Clean)

**Status:** DONE (127/127, 0 leaks, 117787 ms, 64/64 upstream Clean, 107 gnovm proven obligations)
**Do not modify this file during an autoresearch run.**

## Goal
Drive `packages/gnovm` to full 1:1 parity on the entire 64-file upstream `gnolang/gno` conformance ledger (core_run + PR `#6495` ctw/lend/recover + PR `#6580` 0.10 Interrealm v3) with built-in non-vacuous formal proofs (`--min-obligations 50`):
1. **Certified `packages/gnovm/lend.ao`:**
   - Mirrors upstream `lend.go` (`markNonEscParams`, `lendArgs`, `dropFrameLends`, `dropLend`, `lendLiveAs`), `birthrule.go` (`markLocalHelpers`, `declFunc`, single-binding aliases & local helpers), and `crossingfn.go` (`calledByValue`).
   - Built-in formal theorems (`>= 50` proven obligations across `packages/gnovm`) proving loan liveness soundness, frame-pop & crossing-boundary termination, non-escaping loan grant discipline, single-binding alias soundness, and `#6580` `mut -> ro` subtyping/conversion invariants.
2. **Parser, Static `#6580` Checker & Machine Upgrades:**
   - Labels & `goto`, full `switch g := x.(type)` type switches with type-list cases, `[]T{...}` in `for`/`if`/`switch` headers, embedded struct field promotion, interface satisfaction, method expressions (`(*pkg.T).M`, `pkg.T.M`), method-value R3 checks, defined-type slice/rune aliasing conversions (`[]byte(b)`, `[]rune(s)`, `Bytes("abc")`), `#6580` inner `mut` qualifier conversion checks, `sort.Ints`, and `/p/` post-init receiver immutability.
3. **64 / 64 Upstream Conformance Ledger (`eval/ledger_manifest.json`):**
   - Flip ALL 18 remaining `KnownIssue` entries to `Clean` (`20/20 core_run`, `14/14 ctw`, `10/10 lend`, `5/5 recover`, `15/15 v3`, `0` Perceus RC leaks).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 124 M1–M38 gates remain green.
3. **M39 gates (`PASSED == TOTAL`, `TOTAL >= 127`):**
   - **Gate 125:** `packages/gnovm` passes `verify-cert --min-obligations 50` + `eval/ref_m39.py cert`.
   - **Gate 126:** `eval/tests/pass_69_gnovm_lend_v3.ao` executes cleanly with `0` leaks and matches `eval/ref_m39.py lend_v3`.
   - **Gate 127:** `eval/ref_m39.py ledger` passes `eval/ledger.py --self-test --verify --runner` with `64/64 Clean` (`0 KnownIssue`, `0` leaks).
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
