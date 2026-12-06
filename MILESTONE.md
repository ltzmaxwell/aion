# Active Milestone: M48 — Native Fixed-Width Integers (`i8..u64`), IEEE-754 `f64` & GnoVM Numerics/Slicing/Math Parity

**Status:** DONE (`151/151`, `0` leaks, `142771 ms`, `226/226 = 100.0%` `#6495`+`#6580` `Clean`, `1,345/2,284` upstream `Clean` (`+62` net since M46), `0` drift)
**Do not modify this file during an autoresearch run.**

## Goal
Implement full native fixed-width signed/unsigned integers (`i8`, `i16`, `i32`, `i64`, `u8`, `u16`, `u32`, `u64`) with prover bit-width bounds, native IEEE-754 `f64` operations with shortest-round-trip formatting, and lift GnoVM numeric/slicing/math conformance on the real 2,284-file upstream ledger:
1. **Native Compiler & Prover (`src/{checker,codegen_c,prover,runtime_sys}.go`):**
   - Full `<stdint.h>` fixed-width integer types (`i8..u64`) and explicit conversion casts (`u8(x)`, `i8(x)`, ..., `f64(x)`).
   - Bit-width SMT interval bounds in `src/prover.go` (`u8: [0,255]`, `i8: [-128,127]`, `u16`, `i16`, `u32`, `i32`, `u64 >= 0`) with exact sound counterexamples (`{a: 255, b: 255}` for `bad_byte_sum <= 509`).
   - IEEE-754 `f64` runtime (`f64_to_bits`, `f64_from_bits`, `f64_nan`, `f64_inf`, `f64_is_nan`, `f64_is_inf`, shortest round-trip `f64_to_str`, `str_to_f64` including hex floats `0x1p-52`) with `0` Perceus RC leaks.
2. **GnoVM Parity Lift (`packages/gnovm/{lexer,values,machine}.ao`):**
   - Native fixed-width clamping (`apply_int_clamp`), real `f64` values & `math` stdlib (`Abs`, `Copysign`, `Floor`, `Ceil`, `Trunc`, `NaN`, `Inf`, `IsNaN`, `IsInf`, `Signbit`, `Min`, `Max`, `Float64bits`, `Float64frombits`, `math.Max*`/`Pi`/`E`), 3-index slicing `x[lo:hi:max]`, pointer-to-array `len`/`cap`/slicing, `copy([]byte, string)`, keyed sparse array/slice literals with address-space bounds, implicit `iota` repetition, and `make([]T, len, cap)` bounds checks.
   - Ledger verified at **`1,345 / 2,284` Clean** (`+62` net Clean; `gc1.go` honestly re-classified as `KnownIssue M48-gc-stress-1e5-alloc` once `1e5` properly evaluated to `100000.0` instead of `0`), **`226 / 226` (`100.0%`)** interrealm parity, `0` drift, `0` leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 148 M1–M47 gates remain green.
3. **M48 gates (`PASSED == TOTAL`, `TOTAL >= 151`):**
   - **Gate 149:** `eval/tests/pass_76_m48_numerics.ao` proves 3 fixed-width bit-width contracts (`trust_summary.proven_fns`), executes fixed-width wraparound + IEEE-754 `f64` ops accurately with `0` Perceus RC leaks.
   - **Gate 150:** Invalid `u8+u8 <= 509` contract fails `aionc check --json` with exact sound counterexample `{"a": 255, "b": 255}`.
   - **Gate 151:** Full 2,284-file GnoVM ledger passes `--self-test --verify` with `>= 1,340` Clean (`1,345/2,284`), `226/226` interrealm, `0` drift, `0` leaks.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
