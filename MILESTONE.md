# Active Milestone: M27 — Structural Interfaces (`type Name interface { ... }`), Dynamic Dispatch & 36-Lesson Categorized "Aion by Example"

**Status:** DONE
**Do not modify this file during an autoresearch run.**

## Goal
Add Go/Gno-style structural interfaces with zero-GC Perceus RC fat-pointer dynamic dispatch (enabling `aionvm` `Expr`/`Value`/`Store` and `tm2` `App`/`DB` abstractions), and expand **Aion by Example** to **36 categorized, live-verified lessons** matching Go by Example's breadth:
1. **Structural Interfaces (`type Name interface { ... }`):**
   - Go/Gno structural satisfaction (no `implements` keyword): any `struct T` or `Ref[T]` that defines all required methods satisfies `Name`.
   - Fat-pointer representation `{ void* self; const AionVTable_<I>* vt; }` with `inc`/`dec` in the vtable (`0` Perceus RC leaks across value structs, `Ref[T]`, `[]Iface`, struct fields, function params, and returns).
   - Static verification emitting `E209_MISSING_METHOD` when a concrete type is missing any required interface method.
   - `aionc emit-gno` emits Go `type Name interface { ... }` cleanly.
2. **Categorized 36-Lesson "Aion by Example" (`examples/` + `docs/`):**
   - Grow from 30 → **36 live-verified lessons** organized into 5 clear sections in `docs/index.html` and `examples/README.md`, every single one compiled and executed with `0` RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 91 M1–M26 gates remain green.
3. **M27 gates (`PASSED == TOTAL`, `TOTAL >= 94`):**
   - **Gate 92:** `eval/tests/pass_56_interfaces.ao` builds and executes matching `eval/ref_m27.py interfaces` with `0` RC leaks (covering value structs, `Ref[T]` mutable state via interface, heterogeneous `[]Shape`, and interface return values).
   - **Gate 93:** `eval/tests/fail_23_missing_iface_method.ao` fails `aionc check --json` with `E209_MISSING_METHOD` at line 22.
   - **Gate 94:** `python3 scripts/build_by_example.py` verifies `>= 36` live lessons in `examples/` and generates categorized `docs/index.html` + all 36 lesson pages with `0` RC leaks.
4. Full evaluation completes in `<= 180000 ms` (`COMPILE_MS <= 180000`).
