# Active Milestone: M40 — Phase 9: Full 226-Test `#6495` + `#6580` Upstream Corpus & Multi-File Package Engine

**Status:** DONE (130/130, 0 leaks, 124282 ms, 212/246 upstream Clean, 182 gnovm proven obligations)
**Do not modify this file during an autoresearch run.**

## Goal
Expand `packages/gnovm` to cover ALL **226** `#6495` + `#6580` real upstream `gnolang/gno` interrealm filetests (`14` `zrealm_ctw_*`, `135` `zrealm_lend_*`, `31` `recover_fv_*`, `46` `v3_*`) plus `20` `core_run` (`246` total) with built-in non-vacuous formal proofs (`--min-obligations 120`):
1. **Multi-File Package Deployment & Live `gno.land/p/nt/avl/v0`:**
   - `deploy_package_files(mut m, pkgpath, srcs)` loads multi-file `/p/` packages (including `gno.land/p/nt/avl/v0` and `filetests/extern/`), preserving typed nil pointers (`&Tree{node: nil}`), embedded struct/pointer field & method promotion, and variadic spread slice aliasing.
2. **Complete `#6495` RO-Taint + `/p/`-Owned Receiver Borrow + `#6580` Static/Runtime Checks:**
   - `ro_tainted` object tainting (`attach_to_global_storage`), `/p/`-owned direct receiver borrow (`callstart.go:157`) with post-init immutability refusal, Law B1 on exported non-crossing realm methods with `mut` receiver / variadic `mut ...T`, `interface { ... }` method parsing + non-mut interface satisfaction checks, contravariant `scoped func(...)`, `cur realm` scoped non-escape, and comma-ok / type-switch `mut *T` assertions.
3. **Built-In Formal Proofs (`packages/gnovm --min-obligations 120`):**
   - 5 new formally proven theorem families in `packages/gnovm/lend.ao` (`ro_tainted_store_allowed`, `ro_tainted_never_stored`, `v3_b1_method_recv_allowed`, `v3_b1_exported_method_mut_recv_forbidden`, `v3_nonmut_iface_method_ok`, `v3_nonmut_iface_rejects_mut_method`, `v3_scoped_escape_allowed`, `v3_scoped_cur_never_escapes`, `p_owned_borrow_decision`), bringing `packages/gnovm` to `182` proven obligations.
4. **246-File Conformance Ledger (`eval/ledger_manifest.json`):**
   - `20/20 core_run`, `14/14 zrealm_ctw_*` (100%), `31/31 recover_fv_*` (100%), `110/135 zrealm_lend_*`, `37/46 v3_*` = **212 / 246 `Clean`** + `34` tracked `KnownIssue` (`0` Perceus RC leaks, `64/64` M39 tier preserved).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 127 M1–M39 gates remain green (including all 64 M39-tier ledger entries `Clean`).
3. **M40 gates (`PASSED == TOTAL`, `TOTAL >= 130`):**
   - **Gate 128:** `packages/gnovm` passes `verify-cert --min-obligations 120` + `eval/ref_m40.py cert`.
   - **Gate 129:** `eval/tests/pass_70_gnovm_m40.ao` executes cleanly with `0` leaks and matches `eval/ref_m40.py m40`.
   - **Gate 130:** `eval/ref_m40.py ledger` passes `eval/ledger.py --self-test --verify --runner` with `total >= 246` and `clean >= 210` (`0` leaks).
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
