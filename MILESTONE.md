# Active Milestone: M18 — Aion v0.2 Go/Gno-Evolved Syntax, `struct` Types & `gnoprove` Bridge (`aionc emit-gno`)

**Status:** DONE (`66/66` green, `COMPILE_MS=24234`)
**Do not modify this file during an autoresearch run.**

## Goal
Evolve Aion toward a concise, Go/Gno-inspired systems & ML syntax with composite `struct` types and direct lowering to `ltzmaxwell/gnoprove` (Viper/Silicon + Z3):
1. **Go/Gno-evolved surface syntax (additive alongside v0.1):**
   - `func` (plus `pure func`, `kernel func`, `extern "C" func`), grouped params `x, lo, hi i64`, Go-style return type without `->`, `[T, D dim]` dim params.
   - `x := expr` (immutable short declaration), `var x i64 = 0` (mutable declaration without `:`).
   - `for cond [invariant ...] { ... }`, `i++`, `i--`, `x += e`, `x -= e`.
   - Default read-only borrow on parameters & call args (no noisy `borrow` needed), explicit `mut` only when mutating, `move` as clear alias for `sink`.
2. **`type T struct { ... }` composite types:**
   - Struct declarations, named/positional struct literals `Vault{balance: 100, limit: 500}`, field reads `v.balance`, field writes `v.balance = ...`.
   - Scoped borrow & aliasing checks on struct fields (`E103_IMMUTABLE_MUT` on read-only struct field write, `E102_MUT_ALIAS` on aliased `mut` struct args, pointer passing in C so `mut` mutations persist in caller).
   - Inline prover tracks `i64` struct fields (`v.balance`, `v.limit`) in `requires`/`ensures`/`invariant`.
3. **`aionc emit-gno` (`gnoprove` Tier-2 bridge):**
   - Lowers Aion packages to valid `gofmt`-clean `.gno` with auto-generated `// @ preserves owns(v.f)` from `mut` params, `// @ preserves reads(v.f)` from default read-only params, `// @ pure`, `// @ requires`, `// @ ensures`, and loop `// @ invariant` clauses directly compatible with `ltzmaxwell/gnoprove`.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 63 M1–M17 gates remain green.
3. **M18 gates (`PASSED == TOTAL`, `TOTAL >= 66`):**
   - **Gate 64:** `pass_44_v2_gno_syntax.ao` emits a `"proven"` cert (`eval/ref_m18.py v2cert`), passes `verify-cert`, builds & executes matching `eval/ref_m18.py v2syntax` with 0 RC leaks.
   - **Gate 65:** `pass_45_struct_vault.ao` emits a `"proven"` cert (`eval/ref_m18.py vaultcert`), passes `verify-cert`, builds & executes matching `eval/ref_m18.py vault` with 0 RC leaks; `fail_16_struct_immut_field.ao` reports `E103_IMMUTABLE_MUT` at line 10; `fail_17_struct_mut_alias.ao` reports `E102_MUT_ALIAS` at line 17.
   - **Gate 66:** `aionc emit-gno` on both `pass_45_struct_vault.ao` and `pass_44_v2_gno_syntax.ao` passes `gofmt` cleanly AND passes `eval/ref_m18.py emitgno_vault` and `eval/ref_m18.py emitgno_v2`.
4. Full evaluation completes in `<= 60000 ms` (`COMPILE_MS <= 60000`).
