# ADR 0003: Enum Zero-Value Safety

## 1. Problem

Aion emits `((AionEnum_X){0})` for enum zero values (`src/codegen_closures.go:185`), setting
`tag = 0` and zeroing the payload union. For `Result[T, E]` (`Ok` is tag 0, `src/try_lower.go:210`)
and any enum whose variant 0 carries a payload, zero-init silently forges `Ok(0)` — accepted by `?`
and `match`. Live runs on `1ab0890` confirm all 9 paths print `Ok(0)` with `rc=0`: `make([]Result, 1)[0]`,
omitted field `Job{Id: 1}.Res`, `map_get` miss, `make(Mutex[Result])`, `mutex_get` on `nil` `Mutex`,
closed `chan_recv`, open-empty `chan_try_recv`, timed-out `chan_recv_timeout`, and `nil` channel
receive. An enum whose first variant has no payload keeps that variant as its zero value, so put
the "empty/none" case first (like `Option[T]`). Porting Go `(T, error)` to `Result[T, E]` and
adding `zero[T]()` require closing every payload-forging zero-value path.

## 2. Measured Impact

- `Option[T]` (tag 0 = `None`): 3 `make([]Option[i64], n>0)` (`src/try_packages_test.go:20,50,70`)
  and 8 structs — stays `hasZero` (**0** breaks).
- `Result[T, E]`: **0** `make(>0)`/`Map` uses; 1 `make([]Result, 0)` (`src/must_use_test.go:29`);
  4 `Chan[Result]` uses in `src/stdlib/sync/structured.ao:169,181,220,231`, all via fresh immutable
  `v, ok := chan_recv(...)` (`structured.ao:53,257`).
- Payload-first user enums (`std/fmt` `FmtArg`, 2 examples `19_enums_match.ao:6`,
  `25_generic_slices.ao:14`, 3 eval tests): **0** zero-inits, **0** 1-result or reassigning receives.

## 3. Options

1. **Do not add it.** Rejected: zero-init silently forges `Ok(0)` and bypasses error handling.
2. **Ban `Chan[!hasZero]` and `Map[K, !hasZero]`.** Rejected: breaks `std/sync` `ErrGroup` and `Map[K, Result]`.
3. **Allow mutable/reassigning `chan_recv` on `!hasZero` with sentinel tracking.** Rejected: opens
   escape paths through `with mut`, `mut` params, loops, and by-ref closures for zero real demand.
4. **Unified `hasZero(T)` + compile-time refusal of all non-fresh `!hasZero` receives (chosen).**
   Only `v, ok := chan_recv(...)` (or `_, ... = chan_recv(...)`) is allowed; C and Viper share one `_v_ok` rule.

## 4. Exact Rule & Implementation

**`hasZero(T)`:** `false` iff `T` is an enum with 0 variants or `Variants[0].HasType == true`
(e.g. `Result[T, E]`, `FmtArg`), or a struct with any field `f` where `!hasZero(f.Type)`
(recursively). `true` for primitives, SIMD, `Option[T]` (even `Option[Result[T, E]]`), unit-first
enums (`enum Color { Red, Green }`), and handles/containers (`[]T`, `Map`, `IdMap`, `Chan`,
`Mutex`, `Ref`, `Weak`, `Func`, interfaces — their zeros hold no `T`).

**Compile-time refusals (`E200_TYPE_ERROR`, `src/checker.go`, post-const-fold & monomorphization):**
1. `StructLitExpr`: omitting any field `f` with `!hasZero(f.Type)` (`S{}` refused; `S{res: Ok(1)}` ok).
2. `make([]T, n)` with `!hasZero(T)`: refused unless `n` is statically `0` (`make([]T, 0)` and `[]T{...}` ok).
3. `make(Mutex[T])` (0 args) with `!hasZero(T)`: refused (`make(Mutex[T], init)` ok).
4. `chan_recv`/`chan_try_recv`/`chan_recv_timeout` on `Chan[!hasZero(T)]`: allowed **only** as the
   RHS of a fresh immutable 2-var decl (`MultiVarDeclStmt` with `!s.Mutable && !s.OneUse`, e.g.
   `v, ok := chan_recv(ch)`) or a `MultiAssignStmt` whose first target is `_` (`_, _ = chan_recv(ch)`,
   `_, ok = chan_recv(ch)`). Mark synthetic decls in `packResults` (`src/results_value.go:64-84`)
   with `OneUse: true` so closure `return chan_recv(ch)` is refused. All other forms fail at compile time.

**Runtime checks (rows in `checkKindTable`, `src/meaning.go` & `docs/adr/stops.md`):**
5. `map_get(m, k)` on `!hasZero(V)`: traps immediately on miss or `nil` map (`CheckMapGetMissing`:
   `"map key not found"`). Immediate (no `ok` flag); callers guard with `map_has(m, k)` first.
6. `mutex_get(m)` on `nil` `Mutex[!hasZero(T)]`: traps with `CheckNilMutex` (`"nil Mutex[T] dereference"`).
7. Fresh `v, ok := chan_recv(...)` on `!hasZero(T)`: when `!ok`, C returns `sentinelZero(T)` (`.tag = -1`
   on `!hasZero` enum leaves, `aion_str_lit("")`, `NULL` -> safe RC no-ops, 0 leaks) and saves `_mr.r1`
   in per-scope `_v_ok` (even if `ok` is `_`). Every read of `v` checks `_v_ok` **before** any struct
   invariant (`CheckUninitializedEnum`: `"use of uninitialized enum value"`), covering `checkedValue`,
   `pathBase` (`codegen_c.go:3895-3917`, `v.f`), `lvalueAddrWithRefHook` (`:5916-5923`), closure capture,
   `with x := v`, `defer`, `match`/`?`, and disabling `canMoveReturnLocal` (`codegen_opt.go:291-318`)
   when `v.okVar != ""` (independent of `fnRules`, covering `return v` and `return Option.Some(v)`).
   Mark checked `v`/`v.f` and `!hasZero` `map_get` as may-stop in `ruleMayStop`, `codegen_order.go`,
   and `exprCanTrapOrCall` (`codegen_opt.go:30-90`) for left-to-right order and exact trace lines.
8. `extern "C"` & defense-in-depth `match`/`?`: `extern "C"` direct returns (calls & `aion_fnwrap_*`
   at `codegen_closures.go:986`) and `mut` out-params/Refs check `0 <= tag < N` through value fields
   (`CheckInvalidEnumTag`: `"invalid enum tag"`); C-filled containers (`[]E`, `Map`) remain trusted
   (`SPEC.md:357`). Every `match` (incl. `_ =>` and `?` at `:3540`) checks `(uint32_t)tag >= N`.

**Invariant:** In pure Aion code (and direct `extern "C"` values), no sentinel `tag = -1` crosses a
call/return, enters a container/heap/closure/interface, or enters a `match`/`?` arm.

## 5. Interactions

- **`Ref`, `mut`, closures, generics, `defer`, `?`, threads, `Weak`, `cap`:** Immutable `v` cannot be
  mutated, aliased via `with mut`, passed `mut`, or captured by-ref; by-value capture checks `_v_ok`
  at closure creation (`defer` checks at exit). Generics check post-monomorphization (`std/maps` ok).
- **`nopanic` (`src/nopanic.go`):** `map_get` on `!hasZero(V)` is not calm in `stopBuiltin` (`:334`)
  and `clauseStops` (`:597-644`); add `CheckMapGetMissing` to `dischargeNopanic` (`:798-806`) so
  `--viper` discharges `map_has`-guarded calls. `extern "C" ... nopanic` also trusts valid enum tags
  on its results/`mut` args (listed in `trusted_nopanic`, `SPEC.md:367`); `match` on params stays `nopanic`.
- **Viper (`viper_builtins.go`, `viper_emit.go`, `viper_rules.go`):** Drop `ensures !_ok ==> _res == Ok(0)`
  (`:1227`) and `map_get` default fallback (`:595`) for `!hasZero`; assert `kv in domain(mv)` on `map_get`
  and `_v_ok` on every read of `v` (before struct rules). Make `exprNeedsStmts` (`:4367-4376`) return `true`
  for `!hasZero` `map_get` and checked `v`/`v.f`. Add guarded `_v_ok` and `map_get` checks to
  `emitSpecRuntimeSafety` (`:2122-2221`). Mark `CheckNilMutex` & `CheckInvalidEnumTag` `ViperLeftOut: true`.
- **`emit-gno`:** In-place helper `_aion_map_get_<dt>(m, k)` (`v, ok := m[k]; if !ok { panic(...) }`)
  so `map_has(m, k) && good(map_get(m, k))` short-circuits; `Chan`/`Mutex`/`extern "C"` already refused.
- **Random programs (`random_gen_test.go`):** Add `Map[K, Result/Enum]` and initialized `Result`/`Option` structs.

## 6. Breaking Changes & Updates

- Breaks: zero-init of `!hasZero` (`S{}`, `make([]Result, n>0)`, `make(Mutex[Result])`), non-fresh
  `Chan[!hasZero]` receives (1-result, `r, ok = ...`, `with mut`, `s.f, ok = ...`, `xs[0], ok = ...`,
  `return chan_recv(ch)` incl. closures), missing-key `map_get` on `Map[K, !hasZero]`, `nopanic`
  `map_get` on `Map[K, !hasZero]` without `--viper` (0 in repo), `mutex_get` on `nil` `Mutex[!hasZero]`,
  reading `v` after `!ok`, and capturing `v` before `if ok` (`g := func() { if ok { use(v) } }`).
- Update `SPEC.md` (`§2.2`, `§7.1`, `§7.2`, `§8`), `docs/DIFFERENCES_FROM_GO.md:126-165`, `src/go2ao/stmt.go:349-350`,
  `src/lsp_index.go:212`, `docs/MIGRATION.md`, `docs/adr/stops.md`, `eval/rules/s02.rules`, `docs/RULE_TABLE.md`.
