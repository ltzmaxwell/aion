# Active Milestone: M26 — Generic RC Slices (`[]Struct`/`[]Enum`/`[]Ref[T]`), Multi-Return `(T, E)`, RC Heap Structs (`Ref[T]` / `nil`) & 30-Lesson "Aion by Example"

**Status:** DONE
**Do not modify this file during an autoresearch run.**

## Goal
Close the next core set of Go/Gno systems data-structure gaps required for `std/avl`, `packages/tm2`, and `packages/aionvm`, and expand **Aion by Example** from 24 → 30 live-verified lessons:
1. **RC-Managed Structs & Generic RC Slices (`[]Struct`, `[]Enum`, `[]Ref[T]`):**
   - Structs may contain managed RC fields (`str`, `[]T`, `Map[K, V]`, `enum`, `Ref[T]`, nested structs) with automatic `aion_struct_<S>_{inc,dec}` lifecycle (`0` leaks).
   - `make([]T, n)`, `push(mut s, v)`, `append(s, v)`, `s[i]`, `s[i] = v`, `s[lo:hi]`, `len(s)` work for ANY struct `T`, enum `T`, or `Ref[T]`.
2. **Go-Style Multi-Return `(T1, T2, ...)`:**
   - Function signatures `func f(...) (T1, T2)` / `return a, b`.
   - Destructuring bindings `x, err := f(...)`, discard `_` (`x, _ := f(...)`), and multi-assignment `x, err = f(...)` with exact Perceus RC ownership and `0` leaks (even for discarded RC values).
3. **Perceus-RC Heap Structs (`Ref[T]` / `nil` / `is_nil`):**
   - Recursive heap types (`type TreeNode struct { key str; left Ref[TreeNode]; right Ref[TreeNode] }`), `new(TreeNode{...})`, `nil`, `is_nil(n)`, `n == nil` / `n != nil`, `n.field`, `n.field = v` (guarded by `E103_IMMUTABLE_MUT` on immutable `Ref[T]`), and `[]Ref[T]`, with recursive `aion_ref_<T>_dec` freeing entire trees with `0` RC leaks.
4. **Expanded "Aion by Example" (`examples/` + `docs/`):** Grow from 24 → **30 live-verified lessons** (zero leaks).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 87 M1–M25 gates remain green.
3. **M26 gates (`PASSED == TOTAL`, `TOTAL >= 91`):**
   - **Gate 88:** `eval/tests/pass_54_generic_slices_multiret.ao` matches `eval/ref_m26.py generic_slices_multiret` with `0` RC leaks.
   - **Gate 89:** `eval/tests/pass_55_ref_tree.ao` matches `eval/ref_m26.py ref_tree` with `0` RC leaks.
   - **Gate 90:** `eval/tests/fail_22_ref_immut_mut.ao` fails `aionc check --json` with `E103_IMMUTABLE_MUT` at line 9.
   - **Gate 91:** `python3 scripts/build_by_example.py` verifies `>= 30` live lessons in `examples/` and generates `docs/index.html` + all lesson pages with `0` RC leaks.
4. Full evaluation completes in `<= 150000 ms` (`COMPILE_MS <= 150000`).
