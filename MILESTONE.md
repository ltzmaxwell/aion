# Active Milestone: M25 — Bitwise Ops, `true`/`false`, `!`, `break`/`continue`, Struct Methods, `defer` & 24-Lesson "Aion by Example"

**Status:** DONE
**Do not modify this file during an autoresearch run.**

## Goal
Close the first major set of Go/Gno language ergonomics gaps needed for `tm2` / `aionvm` / `aion.land` and expand **Aion by Example** toward Go-by-Example's depth:
1. **Bitwise & Boolean Operators:** `&`, `|`, `^`, `<<`, `>>`, unary `!`, `true`/`false` literals.
2. **RC-Safe `break` & `continue`:** Exit or continue `for`/`while` loops cleanly while releasing all Perceus RC-owned locals (`str`, `[]T`, `Map`, `enum`, `Tensor`) declared inside the loop body (`0` leaks).
3. **Go/Gno-Style Struct Methods:**
   - Receiver syntax: `func (v mut Vault) deposit(amt i64) i64` (mutable receiver) and `func (v Vault) can_withdraw(amt i64) i64` (read-only receiver).
   - Method calls `a.deposit(150)` / `a.can_withdraw(200)` with borrow/mutability enforcement (`E103_IMMUTABLE_MUT` when calling a `mut` method on an immutable receiver) and inline proof checking (`requires`/`ensures`).
4. **Go-Style `defer`:** LIFO execution of deferred statements at function exit AND every early `return` (after return value is evaluated, before RC locals are freed).
5. **Expanded "Aion by Example" (`examples/` + `docs/`):** Grow from 14 → **24 live-verified, categorized lessons** covering all v0.3 + M25 features (zero leaks).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 83 M1–M24 gates remain green.
3. **M25 gates (`PASSED == TOTAL`, `TOTAL >= 87`):**
   - **Gate 84:** `eval/tests/pass_52_bitwise_ctrl.ao` matches `eval/ref_m25.py bitwise_ctrl` with `0` RC leaks.
   - **Gate 85:** `eval/tests/pass_53_methods_defer.ao` emits a `"proven"` cert, passes `verify-cert`, builds & executes matching `eval/ref_m25.py methods_defer` with `0` RC leaks.
   - **Gate 86:** `eval/tests/fail_21_method_immut_recv.ao` fails `aionc check --json` with `E103_IMMUTABLE_MUT` at line 16.
   - **Gate 87:** `python3 scripts/build_by_example.py` verifies `>= 24` live lessons in `examples/` and generates `docs/index.html` + all lesson pages with `0` RC leaks.
4. Full evaluation completes in `<= 120000 ms` (`COMPILE_MS <= 120000`).
