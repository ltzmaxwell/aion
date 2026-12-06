# Active Milestone: M41 — Phase 9: Full `#6344` Metered Go/Gno Type Checker & Dual-Corpus Conformance Ledger (561 Files)

**Status:** DONE (133/133, 0 leaks, 79398 ms, 338/561 upstream Clean incl. 87/195 `#6344` gocorpus, 271 gnovm proven obligations)
**Do not modify this file during an autoresearch run.**

## Goal
Implement the `#6344` metered Go/Gno type checker chapters + PR `#6371` operand model in pure Aion (`packages/gnovm/types.ao`) with built-in non-vacuous formal proofs (`--min-obligations 200`), and expand `eval/ledger.py` + `eval/ledger_manifest.json` to a dual-corpus **561-file** upstream ledger spanning BOTH `.upstream_gno/gnovm/tests/files/` (`master` + `#6495` + `#6580`) AND `.upstream_gno_6344/gnovm/tests/files/gocorpus/testdata/` (`refs/pull/6416/head`):
1. **Certified `packages/gnovm/types.ao` (`271` total proven obligations in `packages/gnovm`):**
   - Mirrors `#6344` `check_consts.go`, `check_decls.go`, `check_types.go`, `check_assign.go`, `check_exprs.go`, `check_unused.go` + PR `#6371` `GnoOperand` model + `OpCPUSlopeCheckNode (100)` / `OpCPUSlopeInitCycleVisit (200)` gas metering.
   - Built-in formal theorems proving gas monotonicity/OOG, `int8`/`uint8`/`int16`/`uint16`/`int32`/`uint32` representability, `maxConstShift = 1074` & div-by-zero rejection, PR `#6371` LHS addressability (`OP_VAR`/`OP_MAPINDEX` only; never constants, types, in-map fields, or string elements), type-as-expression rejection, and map-key comparability (`slice`/`map`/`func` forbidden).
2. **Accumulate-Mode `--check-only` Runner & Dual-Corpus Ledger (`eval/ledger.py`):**
   - `apps/gnovm-runner/main.ao` adds `--check-only` running `check_file` + `check_file_6344` in accumulate mode.
   - `eval/ledger.py` supports `corpus: "gnovm"` + `corpus: "gocorpus"` (`run`, `compile`, and `errorcheck` with inline `// ERROR` & `/* ERROR */` line-marker verification).
   - **561 real upstream files** (`338 Clean`, `223` tracked `KnownIssue`, `0` leaks): `errorcheck/` **4/4 (100%)**, `compile/` **4/4 (100%)**, `run/` **2/2 (100%)**, `ken/` **20/29**, `interface/` **5/11**, `gotypes/` **16/53**, `.` **36/89**, `core_run` **20/20**, `ctw` **14/14**, `recover_fv` **31/31**, `lend` **110/135**, `v3` **37/46**, `gnovm_existing_m41` **39/120**.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 130 M1–M40 gates remain green.
3. **M41 gates (`PASSED == TOTAL`, `TOTAL >= 133`):**
   - **Gate 131:** `packages/gnovm` passes `verify-cert --min-obligations 200` + `eval/ref_m41.py cert`.
   - **Gate 132:** `eval/tests/pass_71_gnovm_m41_6344.ao` executes cleanly with `0` leaks and matches `eval/ref_m41.py m41`.
   - **Gate 133:** `eval/ref_m41.py ledger` passes `eval/ledger.py --self-test --verify --runner` with `total >= 550`, `clean >= 330`, `gocorpus >= 190`, `gocorpus_clean >= 85` (`0` leaks).
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
