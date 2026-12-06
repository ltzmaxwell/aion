# Active Milestone: M45 — 95%+ Interrealm Parity (`218/226 = 96.5%`) & 2,284-File Dual-Corpus Conformance Ledger

**Status:** DONE (`142/142`, `0` leaks, `177300 ms`, `1,273/2,284` upstream `Clean`, `218/226 = 96.5%` `#6495`+`#6580` `Clean`, `64/64` M39-tier `Clean`, `449` `packages/gnovm` proven obligations, `557` chain-stack proven obligations)
**Do not modify this file during an autoresearch run.**

## Goal
Drive Aion's pure zero-GC `packages/gnovm` to **>= 95.0% `Clean`** across all 226 upstream `#6495` + `#6580` interrealm filetests and expand the two-sided `#6344` dual-corpus conformance ledger (`eval/ledger_manifest.json`) past **2,000 real upstream `gnolang/gno` + `#6344` `gocorpus` files** with **0 Perceus RC leaks** and **0 regressions**:
1. **`#6495` + `#6580` Interrealm Parity (`218 / 226 = 96.5%` `Clean`):**
   - `interrealm_6495_ctw`: `14 / 14` (`100.0%`)
   - `interrealm_6495_recover`: `31 / 31` (`100.0%`)
   - `interrealm_6495_lend`: `130 / 135` (`96.3%`)
   - `interrealm_6580_v3`: `43 / 46` (`93.5%`)
   - `64 / 64` M39-tier entries remain `Clean` (`0` regressions).
   - Fixed block-depth parameter shadowing (`NonEscCtx.cur_depth`), `"any"` builtin recognition, `:=` var reuse & `range` `=` reassignment in `lend.ao`; crossing function-value same-realm `startKeep`, `frame_ro_mode != 2` `startView` guard, post-init stored `/p/` immutability, transitive `pkg_imports_transitive` (`foreignLib`), `cur_pkg` prefix in `check_v3_mut_assert`, and `#6580` Rule D1 `m.v3_ro` in `callstart.ao`/`values.ao`; `mut *p` refusal & embedded `mut *Base` struct fields in `parser.ao`; escaping closure `mut`-capture RO downgrade in `preprocess.ao`; compound-assign `ro_tainted` preservation, imported named type conversion `pkg.Type(x)` (`def_pkg`), `iota` in `deploy_package_files`, `testing`/`runtime` stdlibs, and interface call non-named dispatch in `machine.ao`.
2. **2,284-File Parallel Two-Sided Dual-Corpus Ledger (`eval/ledger.py` + `eval/ledger_manifest.json`):**
   - Parallelized `verify_manifest` with `ThreadPoolExecutor(max_workers=8)` + runner warm-up (`~2.6s` per 2,284-file run).
   - **2,284 real upstream files** verified with SHA-256 hashes (`1,273 Clean`, `0` Perceus RC leaks): `20/20` `core_run`, `218/226` `#6495`+`#6580`, `346/814` broader upstream GnoVM, and `689/1,224` `#6344` `gocorpus` (`316/363` compile, `278/423` run, `95/438` errorcheck).
3. **Formal Verification Preserved (`packages/gnovm`):**
   - `449` non-vacuous proven obligations (`status == "proven"`, enforced at `--min-obligations 440`).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 140 M1–M44 gates remain green.
3. **M45 gates (`PASSED == TOTAL`, `TOTAL >= 142`):**
   - **Gate 141:** `packages/gnovm` passes `verify-cert --min-obligations 440` + `eval/ref_m45.py cert`.
   - **Gate 142:** `eval/ref_m45.py ledger` passes with `total >= 2000`, `clean >= 1200`, `interrealm >= 215/226 (95%+)`, `gocorpus >= 1200 (>= 650 Clean)`, `64/64` M39-tier `Clean`, and `0` Perceus RC leaks.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
