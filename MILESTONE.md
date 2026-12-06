# Active Milestone: M49 — Fast Non-Atomic Perceus RC + `aion.mod` Auto-Certified Modules + `aionc test`

**Status:** DONE (`154/154`, `0` leaks, `153070 ms`, `3.74x` single-threaded RC speedup, `8` stdlib unit tests passing via `aionc test`)
**Do not modify this file during an autoresearch run.**

## Goal
Make Aion fast and genuinely ergonomic as a daily-driver native systems language:
1. **Compile-Time Non-Atomic Perceus RC Specialization (`src/codegen_c.go`, `src/runtime_sys.go`):**
   - Whole-program static reachability check `usesConcurrency(f, reach)` emits `#define AION_SINGLE_THREADED 1` when `thread_spawn`/`chan_new`/`mutex_new`/`waitgroup_new` are unused, replacing `__atomic_add_fetch`/`__atomic_sub_fetch` with plain `h->rc++` / `--h->rc == 0` while preserving full C11 atomic RC for all concurrent programs (`--atomic-rc` available for A/B benchmarking).
   - Zero-alloc string fast paths (`aion_str_concat` empty sides, `aion_str_slice` empty/full slice, `aion_str_eq_s` pointer equality).
   - Measured **`3.74x` speedup** (`10.2 ms` vs `38.0 ms` on 8M RC copy/drop cycles) with `0` leaks.
2. **`aion.mod` Module Manifest & Persistent `.aion/certs/` Hash Cache (`src/pkg.go`, `src/main.go`):**
   - `aion.mod` (`module <name>`, `aion 0.7`, `certs auto|manual`) enables module-rooted imports (`import "demo.app/mathlib"`) and zero-flag `aionc check` / `build` / `run` / `test` with hash-keyed `.aion/certs/<pkg>_<hash16>.cert.json` caching and automatic re-verification/invalidation on source edits.
   - Preserves strict explicit `--dep-cert` / `E306_DEP_CERT_MISSING` / `E303_CERT_STALE` enforcement outside `aion.mod` workspaces.
3. **Native `aionc test` Runner (`src/test_runner.go`, `src/main.go`, `src/codegen_c.go`):**
   - Added `assert(cond)` / `assert(cond, msg)` builtin.
   - `aionc test [-v] <file|dir|dir/...>` discovers `*_test.ao` files and `test_*`/`Test*` functions, supports white-box package testing (`loadPackage` skips `*_test.ao`), verifies `0` Perceus RC leaks on every binary, and prints Go-style `ok` / `FAIL` summaries.
   - Added `*_test.ao` unit test suites for `src/stdlib/{strings,strconv,fmt,sort}` (`8` tests, `0` leaks).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 151 M1–M48 gates remain green.
3. **M49 gates (`PASSED == TOTAL`, `TOTAL >= 154`):**
   - **Gate 152:** Non-atomic Perceus RC achieves `>= 1.25x` speedup over `--atomic-rc` (measured `3.74x`) with `0` leaks.
   - **Gate 153:** `aion.mod` module imports + zero-flag `check`/`build`/`test` + `.aion/certs/` cache + automatic invalidation on contract breakage.
   - **Gate 154:** `aionc test -v src/stdlib/...` passes all 4 stdlib suites (`0` leaks) and fails non-zero on broken assertions.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
