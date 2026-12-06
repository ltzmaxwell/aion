# Active Milestone: M34 — `gnovm` Interrealm Engine (#6495 R1–R4 + #6580 `0.10` Interrealm v3) & Upstream Conformance Flip

**Status:** DONE (112/112, 0 leaks, 57995 ms)
**Do not modify this file during an autoresearch run.**

## Goal
Implement the complete PR #6495 (`cross to write` R1–R4, `callstart`, `refusals`, crossing panic/recover boundaries) and PR #6580 (`0.10` static `mut`/`scoped`, B1/B2, R3 One Copy Rule, Bucket B `v.(mut *T)` owner check, Crossing Stamp, D1 RO mark) Interrealm Engine in pure zero-GC Aion (`packages/gnovm/{refusals.ao,callstart.ao,interrealm.ao}`), upgrade `apps/gnovm-runner/main.ao` to load real multi-package `gno.land/r/*` & `gno.land/p/*` imports, and flip **>= 20 real upstream `#6495` & `#6580` tests** (bringing total `Clean` to **>= 40/64**) in `eval/ledger_manifest.json`:
1. **Canonical Refusals (`packages/gnovm/refusals.ao`):** Exact PR #6495 (`refusals.go`) & PR #6580 refusal strings.
2. **Single Decision Point (`packages/gnovm/callstart.ao`, `packages/gnovm/interrealm.ao`):**
   - R1 Cross to write (`frame_realm`, `frame_ro_mode`, `frame_alloc_gen` for RO local temporaries vs stored/returned objects).
   - R2 Callbacks & crossing closures (plain callback RO, crossing closure RW with `cross(cur)`, library-bound setter stays RO).
   - R3 Types stay home (refuses copying foreign realm types / hidden-field anonymous structs outside defining realm).
   - R4 `cur` / `cross_depth` boundaries: panics across `cross(cur)` cannot be recovered by outer callers; panics in RO calls CAN be recovered by callers.
   - PR #6580 Bucket B `v.(mut *T)` runtime owner check + Crossing Stamp tracking + `0.10` static checker integration.
3. **Multi-Package Upstream Runner (`apps/gnovm-runner/main.ao`):** Recursively resolves `gno.land/*` imports from `.upstream_gno/examples/` and passes `eval/ledger.py --self-test --verify --runner` with `clean >= 40` and `0` Perceus RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 109 M1–M33 gates remain green.
3. **M34 gates (`PASSED == TOTAL`, `TOTAL >= 112`):**
   - **Gate 110:** `packages/gnovm` emits a `"proven"` certificate pinned to `$AVL_CERT` and passes `verify-cert`.
   - **Gate 111:** `eval/tests/pass_64_gnovm_interrealm.ao` builds and passes `eval/ref_m34.py interrealm` (R1–R4, #6495 crossing/RO/callback/panic-recover boundaries, #6580 R3/Bucket-B/Crossing-Stamp, `0` Perceus RC leaks).
   - **Gate 112:** `apps/gnovm-runner/main.ao` builds and passes `eval/ref_m34.py ledger` with **>= 40 real upstream `gnolang/gno` filetests `Clean`** (including `#6495` & `#6580` tests) and `0` Perceus RC leaks.
4. Full evaluation completes in `<= 340000 ms` (`COMPILE_MS <= 340000`).
