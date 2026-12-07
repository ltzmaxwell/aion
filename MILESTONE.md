# Active Milestone: M59 — Step 3 GnoVM Strict Parity Lift (`2,945 / 4,480` Clean, `+237`, `226/226` Strict Interrealm)

**Status:** DONE (`127/127`, `METRIC=1.0000`, `0` leaks, `2,945 / 4,480 = 65.7%` strict Clean `+237`, `226/226 = 100.0%` strict interrealm, `363/363 = 100.0%` compile, `391/427 = 91.6%` gocorpus run, `0` drift)
**Do not modify this file during an autoresearch run.**

## Goal
Drive pure-Aion, strict-caps `packages/gnovm` aggressively upward on the honest **4,480-file strict-oracle conformance ledger** (enforcing all 6 upstream oracles: `// Output:`, multiline `// Error:`, `// TypeCheckError:`, `// Realm:`, `// Gas:`, `// Stacktrace:`):
1. **Restore `226 / 226` (`100.0%`) Interrealm under Strict `// TypeCheckError:` (`+5` `v3_*`):**
   - Added deploy-gate checker `check_v3_deploy_gate` in `packages/gnovm/preprocess.ao` (`--check-only` in `apps/gnovm-runner/main.ao`) covering `gno 0.10` `scoped` qualifier name prohibition and R3 foreign-realm value-hold / value-receiver method-value / range-copy checks.
2. **Full `realm` Value Model, Exact Bech32 Derivation, `cross(rlm)` `IsCurrent-strict`, `chain/banker` & `chain/runtime/unsafe` (`zrealm_general`: `254 -> 331 / 609`, `+77`):**
   - Implemented exact upstream `DerivePkgBech32Addr` (`bech32("g", sha256("pkgPath:" + pkg)[:20])`) in `packages/gnovm/persist.ao`.
   - Implemented full `realm` methods (`PkgPath`, `Address`, `IsUser`, `IsUserRun`, `IsEphemeral`, `IsCurrent`, `Previous`, `Origin`, `Sub`, `Subpath`, `String`, `CoinTable`), `cross(rlm)` `IsCurrent-strict` validation, `chain.SplitPkgSubPath`, `chain/runtime/unsafe` (`CurrentRealm`/`PreviousRealm`), `testing.SetRealm`/`NewUserRealm`/`NewCodeRealm`, `chain/banker` (`NewReadonlyBanker`/`NewBanker`/`GetCoin`/`TotalCoin`/`IssueCoin`/`RemoveCoin` with strict denom validation), and realm-finalization non-persistability guards for ephemeral `realm` and pinned `BankerTypeOriginSend` values.
3. **Gno-Native `println` (`gno_val_sprint`) & Declared/Unnamed Assignability (`gnovm_assign_unnamed`: `13 -> 71 / 94 = 75.5%`, `+58`):**
   - Ported upstream `values_string_stream.go` Gno `println`/`print` formatting (`String()`/`Error()` invocation, declared-type wrappers `(v pkg.Type)`, `slice[...]`, `array[...]`, `struct{...}`, `map{...}`, `typed-nil`, `(nil []T)`), type-alias (`type T = U`) unwrapping, and declared-type stamping across `AssignStmt`, `VarDecl`, `eval_comp_lit` (struct/slice/array/map), function parameters, and return values.
4. **Strict Binary / Shift / Compound-Assign / Assignability Guards & Call-Frame `// Stacktrace:` (`gnovm_types`: `170 -> 214`, `+44`; `gnovm_top_general`: `1,010 -> 1,060`, `+50`; `// Stacktrace:`: `0 -> 7 / 30`):**
   - Enforced mismatched concrete types on binary ops & compound assignments, non-integer shifts (`Float64Kind`/`Float32Kind`/`StringKind`/`BoolKind`), `string + non-string`, multi-expr compound assignments (`a, b += 1, 1`), `cannot use X as Y` on typed assignments, typed `map[int]T` ranging, untyped `math.Max*` constants, uniform `runtime error: nil pointer dereference`, and real call-frame stack tracking on uncaught panics.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all M1–M58 gates remain green (`0` Perceus RC leaks, `0` drift across all 4,480 files).
3. **M59 gate (`PASSED == TOTAL`, `TOTAL >= 127`):**
   - **Gate 173 (`eval/ref_m59.py`):** Verifies exact bech32 address derivation, `realm` methods + `Sub`/`IsCurrent`/`cross(rlm)`, `chain/banker` denom checks, Gno-native `println` + `assign_unnamed_type` preservation, strict binary/assign guards + panic stacktrace, and strict 4,480-file ledger thresholds (`>= 2,945 / 4,480` Clean, `226/226` strict interrealm, `363/363` compile, `>= 331` `zrealm_general`, `>= 71` `gnovm_assign_unnamed`, `>= 214` `gnovm_types`, `>= 7` stacktrace).
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
