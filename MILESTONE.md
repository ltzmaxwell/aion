# Active Milestone: M43 — Phase 9: Orthogonal Persistence (`persist.ao`), `chain`/`ufmt` Stdlibs & 1,111-File Dual-Corpus Ledger

**Status:** DONE (138/138, 0 leaks, 134423 ms, 640/1,111 upstream Clean, 407 gnovm proven obligations)
**Do not modify this file during an autoresearch run.**

## Goal
Implement GnoVM's Orthogonal Persistence (`ObjectInfo`/`DidUpdate`/`FinalizeRealmTransaction`/`StorageDiffs`/`PkgID` flags/HIV non-persistability) and complete `chain`, `chain/runtime`, `chain/banker`, and `ufmt` stdlibs in pure zero-GC Aion (`packages/gnovm/persist.ao` + `machine.ao`) with built-in formal proofs (`packages/gnovm --min-obligations 370`), and expand the dual-corpus upstream conformance ledger to **1,111 real upstream files**:
1. **Certified `packages/gnovm/persist.ao` (`407` total proven obligations in `packages/gnovm`):**
   - 19 new formally verified theorems covering `PkgID` immutability flags (`realm.go:88-119`), HIV (`cur realm`, `BankerTypeOriginSend`) & RO-tainted non-persistability, `DidUpdate` owner/immutability isolation, persistent object ref-count lifecycle, and `chain/banker` write permissions, `OriginSend` envelope bounds, & coin conservation.
   - Live `persist_did_update` / `persist_release_object` / `persist_finalize_realm_tx` flushing dirty realm objects to persistent Merkle `std/avl` with exact telescoping `StorageDiffs` byte deltas.
2. **Complete `chain`, `chain/runtime`, `chain/banker` & `ufmt` Stdlibs:**
   - Wired directly into `packages/gnovm/machine.ao` (`eval_pkg_stdlib_call`) and `apps/gnovm-runner/main.ao`.
3. **1,111-File Dual-Corpus Conformance Ledger (`eval/ledger_manifest.json`):**
   - **566** files from `.upstream_gno/gnovm/tests/files/` (`master` + `#6495` + `#6580`: `20` `core_run`, ALL `226` `#6495`+`#6580`, `320` broader existing GnoVM) + **545** files from `.upstream_gno_6344/gnovm/tests/files/gocorpus/testdata/` (`refs/pull/6416/head`: `errorcheck`, `compile`, `run`, `goconst`, `ken`, `interface`, `gotypes`, root, `350` `fixedbugs`) = **1,111 total real upstream files** (**640 `Clean`**, `471` two-sided tracked `KnownIssue`, `0` Perceus RC leaks).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 135 M1–M42 gates remain green.
3. **M43 gates (`PASSED == TOTAL`, `TOTAL >= 138`):**
   - **Gate 136:** `packages/gnovm` passes `verify-cert --min-obligations 370` + `eval/ref_m43.py cert`.
   - **Gate 137:** `eval/tests/pass_73_gnovm_m43_persist.ao` executes cleanly with `0` leaks and matches `eval/ref_m43.py m43`.
   - **Gate 138:** `eval/ref_m43.py ledger` passes `eval/ledger.py --self-test --verify --runner` with `total >= 1100` and `clean >= 630` (`0` leaks).
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
