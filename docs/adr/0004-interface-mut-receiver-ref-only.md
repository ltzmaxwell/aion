# ADR 0004: Require `Ref[T]` for Interfaces with `mut` or `Ref[T]` Receivers

## 1. Problem, Rule Change & Approved Scope

`SPEC.md:79` allows `"Any struct (or Ref[Struct])"` to satisfy an interface `I`, even when an
implementing method takes a `mut` or `Ref[T]` receiver. Boxing plain `T`
(`codegen_c.go:2150,3856-3858`; `codegen_gno.go:3418`) copies `v` into a hidden heap object, so
mutations through `I` never reach the caller's `T` (`ByAge{xs: people}` prints `3`, Go `1`),
contradicting `SPEC.md:249`.

This is an intentional **language rule change** narrowing `SPEC.md:79` to Go's `*T` method-set
rule. Alongside `docs/GO_PORT.md:346` (`mut` receivers on plain `T`), the user explicitly approved
(2026-12-29; updated in `docs/GO_PORT.md:263,321,346` in this PR) **three related refusals**
(**0** breaks across the repo):
- **(a) Plain `T` for read-only `Ref[T]` receivers:** Go refuses converting plain `T` to `I` for
  `*T` receivers (though Go allows direct `t.M()` on an addressable variable); Aion already refuses
  direct `t.M()` (`checker.go:5946-5954`) and now refuses the interface conversion too.
- **(b) Non-structs for interfaces:** `var a Any = 5` and `var i I = E.A(7)` pass `aionc check`
  (`exit=0`) and fail late in C at `1:1` (`[E210_BUILD_FAILED] type mismatch: cannot cast "i64" to
  "iface:Any"` / `"enum:E" to "iface:I"`), while `emit-gno` emits Go code for both (`MIGRATION.md`).
  Interface-to-interface conversions (including to empty `Any`) are governed by structural interface
  upcasting (PR #95 / Track 6D), which checks method/contract refinement and preserves `Ref[T]` identity.
  For non-empty interfaces, missing methods report first (keeping `mistakes.txt:8792` unchanged);
  empty interfaces and non-structs with matching methods report the non-struct error. `Weak[T]` is
  a built-in struct (`SPEC.md:83`) and stays accepted. Monomorphized generic bounds `[T: I]` invoke
  methods directly without interface boxing and therefore remain exempt from dynamic-boxing refusals.
- **(c) Duplicate `T.M`/`Ref[T].M` and `Ref_*` type names:** declaring both `T.m` and `Ref[T].m`
  dispatches `r.m()` and `b.m()` differently (prints `2`); `Ref_*` types collide with internal
  `Ref_<T>` method/C-symbol names (`0` in repo).

**CoW limit:** `do_sort(new(ByAge{xs: people}))` leaves `people[0] == 3` (`SPEC.md:258-261`); name
the `Ref` (`r := new(ByAge{xs: people})`) and read `people = r.xs` back.

## 2. Measured Impact

Python glob over all **15** top-level dirs (`apps`..`tools`), **1,127** `.ao` files + `eval/rules/*.rules`:
**39** `.ao` files declare an `interface` (**22** files / **24** decls in `eval/gocorpus/ao/`, **17**
outside). **0** breaks across all `.ao` and `.rules` files; **0** `Ref_*` types; **0** duplicate
`T.M`/`Ref[T].M` pairs (incl. `@derive`). **3** inline tests in `src/*_test.go` update to `new(...)`
with identical outputs (`r3_runtime_test.go:435-441`, `closure_copy_test.go:123`,
`comfort_more_test.go:226-283`). `eval/gocorpus/mistakes.txt` stays unchanged.

## 3. Exact Rules & Implementation

1. **Reserve `Ref_*` type names & ban duplicate `T`/`Ref[T]` methods (`generics.go:78-125`,
   `derive.go:752,783,1073,1106,1518`):** Refuse any `struct`, `enum`, or `interface` whose local
   name starts with `"Ref_"` (`E200_TYPE_ERROR`). Track `methods` by `methodBaseKey(fn)` (stripping
   `Ref[...]`, incl. generics) and refuse duplicate `T.m`/`Ref[T].m`. In `derive.go`, check both
   `<T>.<m>` and `Ref_<T>.<m>` in concrete expanders and eager generic template loops (`:752,:783`).
2. **Interface satisfaction (`checker.go:2929`, `checkIfaceSatisfied`):**
   - Return `nil` early when `concrete.Name == ""`, `concrete.Name == ifaceName`, or `"nil"`.
   - Interface-to-interface (`c.ifaces[sn] != nil`): handled by Track 6D structural upcasting
     (sub-interface -> super-interface / `Any`; incompatible upcasts fail with `E209_MISSING_METHOD`).
   - Empty interface + `c.structs[sn] == nil` -> `E209_MISSING_METHOD`: `"only structs and Ref[Struct] satisfy interfaces"`.
   - Method loop: check missing method first; once `mfn` matches, refuse `c.structs[sn] == nil`,
     then refuse plain `T` (`concrete.Name != "Ref"`) when `mfn.Params[0]` has `ModeMut` or `Ref`.
   - **Context-aware hint:** Follow source `Expr` via `rootIdent` + `scopedProj` -> `projRoot`. For
     a `mut` param/receiver, put "take the interface or hold `Ref[T]` at the owner" FIRST, and
     copy-back of every changed field **before `?` or `return`** LAST (noting per-call slice copy
     cost and foreign private fields). Otherwise advise `var x = new(T{...})` at the owner.
3. **Shared `ifaceNeedsRef`, required backend guards & Gno `new(e)` copy fix:**
   Add one shared `ifaceNeedsRef(funcs, sn, id)` helper used by C and Gno. Because `ensureDep`
   (`pkg.go:933`) skips checking signed deps, both backends guard plain-struct boxing **when
   `ifaceNeedsRef` holds**: C omits `aion_iface_<I>_from_<S>` (`codegen_c.go:2150`, keeping vtable
   and `..._from_Ref_<S>`) and `coerce` (`:3856-3861`) calls `g.fail` with new `g.curStmtSpan`
   (tracked in `block`) and `g.fn.File`; Gno refuses in `coerceExpr` (`codegen_gno.go:3418`).
   Fix Gno's `new(e)` (`codegen_gno.go:2710,3260`, `codegen_gno_rules.go:111-118`): for non-literal
   struct `e`, under `ForVerify` refuse if `structNeedsClone(T)` (preventing false proofs);
   otherwise emit `_aion_new_<T>(g.coerceExpr(e, stTy))` (with `ensures res != nil && *res == v`
   under `ForVerify`, plain `return &v` otherwise) and return `Ref[T]` in `exprType`.

## 4. Interactions & Known Limit (`SPEC.md:273` `Ref` Call Locks)

- **`mut T` / `Ref[T]` param or receiver -> `mut`-method interface (confirmed live):**
  `func (h mut H) Sort() { run(h) }` is refused (`E209`). `Ref[H]`/`mut Ref[H]` receivers and
  free-func params stop in C (`exclusivity violation: Ref[T] is already borrowed`), succeed in
  `emit-gno` (`SPEC.md:274`), and pass `check --viper` (`exit=0`; add `Ref` call locks to
  `SPEC.md:392`). Workarounds: take the interface; split `prep(mut r)` and `run(r)` at the owner;
  or in `mut T`, copy in/out all changed fields before `?`/`return` (O(n) slice copy per call).
- Align `ifaceReadsStruct` (`viper_frontier.go:364`) with `findMethod`. `random_stmt_test.go:720`
  skips `mut` interfaces; `go2ao` can emit `func (h mut Ref[H]) Sort() { run(h) }` (tested as known
  C stop).

## 5. Docs, Rules & Tests

- **`SPEC.md:79,392,502`, `docs/GUIDE.md:504`, `docs/GO_PORT.md:263,321,346`:** Document all four
  rules + approval of (a)-(c), add `Ref` call locks (`§5.5`) to `:392`, broaden `E209` (`:502`).
- **`docs/MIGRATION.md`, `docs/DIFFERENCES_FROM_GO.md`, `src/gocorpus_test.go:296,312,318`:**
  Add `ByAge` slice-copy pair (`12` -> `14`, updating Go `:312` & Aion `:318` wrappers); update
  `:135` & `MIGRATION.md` (constructor returns `func New() Stream { return new(RangeIter{...}) }`,
  copy-back before `?`/`return` + later-added fields, interface->empty-iface, `emit-gno`
  enum/scalar refusal, `Ref_*`, private fields, CoW cost).
- **`eval/rules/s02.rules`, `s05.rules`, `docs/RULE_TABLE.md`:** `s02` (`mut`/`Ref[T]` plain `T`,
  non-struct/enum, duplicate `T`/`Ref[T]`, `Ref[T]` & unrelated-`mut`) and `s05` (`Ref[H]` method &
  free-func stops with `~ gno`, 2-field copy-in/out in C & Gno, early-exit `?` error path).
- **Tests:** All coercion sites (incl. constructor `return`, `append`, `push`, func-val call,
  generics); `Weak[T]` & `I`->`Any`; unresolved-call->`Any`; field/elem/`with mut` hint; enum
  missing vs matching & scalar `Any`; `Ref_*`; dup `T`/`Ref[T]` & generic `@derive`; signed dep
  (`run` + `emit-gno`, file/line); Gno vs C `new(e)` without copy-back (local, `mut`/read-only
  param, field, elem, slice-struct) + `ForVerify`; `go2ao` test; Viper; 3 updated tests.
