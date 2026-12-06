# Active Milestone: M20 — Slices (`[]T`), `str` Ops, Exhaustive Tagged `enum`/`match` & Prover `len(s)`

**Status:** DONE (`72/72` green, `COMPILE_MS=23937`)
**Do not modify this file during an autoresearch run.**

## Goal
Build **Systems Foundation I** for Aion (powering `Map`, `apps/aion-http`, and `apps/aion-land`):
1. **Zero-GC RC-Owned Slices (`[]u8`, `[]i64`, `[]f32`, `[]str`):**
   - Type syntax `[]T`, construction via `make([]T, n)` and literals `slice_i64(...)`/`slice_u8(...)`/`slice_str(...)`.
   - `len(s)`, indexing `s[i]`, element store `s[i] = v` (`E103_IMMUTABLE_MUT` on read-only slice), sub-slicing `s[lo:hi]`, `push(mut s, v)` and Perceus COW `append(s, v)`.
   - Zero Perceus RC leaks (`aion_live_allocs == 0`) including nested `[]str`.
2. **Real RC-Owned `str` Operations (`AionStr`):**
   - `len(s)`, `s[lo:hi]` / `str_slice`, `str_concat` / `a + b`, `str_eq` / `a == b` / `a != b`, `str_find`, `str_byte`, `i64_to_str`, `str_to_i64`, `str_to_bytes`, `bytes_to_str` — zero leaks across copies, reassignments, returns, and `region` scopes.
3. **Exhaustive Tagged `enum` & `match`:**
   - `enum Name { Unit, Payload(Type) }` declarations, `Name.Unit` / `Name.Payload(val)` constructors, `match x { Variant(v) => { ... } _ => { ... } }`.
   - Compile-time exhaustiveness checking (`E208_NON_EXHAUSTIVE_MATCH`) and RC-safe payload cleanup (`0` leaks even with `str`/`[]T` payloads).
4. **Prover `len(s)` Tracking:**
   - `len(s)` linearized in `requires`/`ensures`/`invariant` (e.g. `for i < len(s) invariant i >= 0 && i <= len(s)` proves statically).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 69 M1–M19 gates remain green.
3. **M20 gates (`PASSED == TOTAL`, `TOTAL >= 72`):**
   - **Gate 70:** `eval/tests/pass_47_slices_str.ao` emits a `"proven"` cert (proving `len(s)` loop invariant & `ensures`), passes `verify-cert`, builds & executes matching `eval/ref_m20.py slices_str` with `0` RC leaks.
   - **Gate 71:** `eval/tests/pass_48_enum_match.ao` builds & executes matching `eval/ref_m20.py enum_match` with `0` RC leaks (covering unit variants, `i64`/`str`/`[]u8` payload variants, and wildcard `_`).
   - **Gate 72:** `eval/tests/fail_18_non_exhaustive_match.ao` fails `aionc check --json` with `E208_NON_EXHAUSTIVE_MATCH` at line 11.
4. Full evaluation completes in `<= 85000 ms` (`COMPILE_MS <= 85000`).
