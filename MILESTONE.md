# Active Milestone: M46 — 100% `#6495` + `#6580` Interrealm Parity (`226/226`) & Certified Core Stdlibs (`std/{strings,strconv,fmt,sort}`)

**Status:** DONE (`145/145`, `0` leaks, `112316 ms`, `226/226 = 100.0%` `#6495`+`#6580` `Clean`, `1,283/2,284` upstream `Clean`, `49` new stdlib proven obligations, `449` `packages/gnovm` proven obligations)
**Do not modify this file during an autoresearch run.**

## Goal
Close the final 8/226 `#6495` + `#6580` interrealm tests to achieve **100.0% Clean parity (`226 / 226`)** and establish Aion's certified Go-style core standard library (`src/stdlib/{strings,strconv,fmt,sort}`):
1. **100.0% `#6495` + `#6580` Interrealm Parity (`226 / 226` `Clean`, `0` regressions, `0` leaks):**
   - `interrealm_6495_ctw`: `14 / 14` (`100.0%`)
   - `interrealm_6495_recover`: `31 / 31` (`100.0%`)
   - `interrealm_6495_lend`: `135 / 135` (`100.0%`)
   - `interrealm_6580_v3`: `46 / 46` (`100.0%`)
   - Also flipped `goto9.gno` and `heap_alloc_forloop9_1.gno` → **`1,283 / 2,284` Clean** overall (`0` drift).
   - Fixed stored global `/p/` handle `startView` inside `/p/` libraries (`keepadder`, `keepstored`), realm-init `ro_tainted` storage check (`reg_pkgself`), `mark_local_helpers` finalize pass on package-level `var` initializers (`spot_pkg`), `alloc_owner_pkg` during realm `init()` + unreal post-init `/p/` object detection with exact `PkgID` bit-flag hash (`reg_unreal`, `recover_fv_realm`), `testing.RunExampleTest` (`testingpkg`), imported return-type & local method return-type inference in `preprocess.ao` (`check_file_with_pkgs` for `keep_stranger_boundlib_refused`, `keep_stranger_iface_refused`), and runtime interface parameter `mut`/`scoped` qualifier mismatch (`v3_mut_iface_param_mismatch`).
2. **Certified Core Stdlib Packages (`src/stdlib/{strings,strconv,fmt,sort}` — `49` proven obligations, all `"status": "proven"`):**
   - `std/strings` (`10` proven), `std/strconv` (`17` proven), `std/fmt` (`11` proven), `std/sort` (`11` proven).
   - Verified end-to-end in `eval/tests/pass_75_m46_stdlib_core.ao` with `0` Perceus RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 142 M1–M45 gates remain green.
3. **M46 gates (`PASSED == TOTAL`, `TOTAL >= 145`):**
   - **Gate 143:** `std/{strings,strconv,fmt,sort}` all emit `"status": "proven"` certs (`>= 45` combined proven obligations) and pass `verify-cert --min-obligations`.
   - **Gate 144:** `eval/tests/pass_75_m46_stdlib_core.ao` runs cleanly with `0` leaks and matches `eval/ref_m46.py stdlib`.
   - **Gate 145:** `eval/ref_m46.py ledger` passes with **`226 / 226` (`100.0%`) `#6495`+`#6580` Clean**, `total >= 2284`, `clean >= 1280`, and `0` leaks.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
