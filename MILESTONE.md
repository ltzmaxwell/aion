# Active Milestone: M50 (`v0.7.0`) — Certified `std/{bigint,hex,base64,time}`, `#6344` Lift & Live-Measured `CONFORMANCE.md` / `BENCHMARKS.md`

**Status:** DONE (`157/157`, `0` leaks, `150266 ms`, tagged `v0.7.0`, `1,354/2,284` Clean (`59.3%`), `226/226 = 100.0%` interrealm, `644` proven obligations across `14` certified packages, `5.18x` Perceus RC speedup)
**Do not modify this file during an autoresearch run.**

## Goal
Ship Aion **`v0.7.0`** (explicitly reserving `v1.0.0` for future stabilization) adhering strictly to [`DESIGN.md`](DESIGN.md):
1. **Certified Stdlib Expansion (`src/stdlib/{bigint,hex,base64,time}` + `*_test.ao`):**
   - `std/bigint` (`11/11` proven, arbitrary-precision base-`10^9` signed arithmetic with live limb carry/borrow & sign contracts), `std/hex` (`5/5` proven), `std/base64` (`12/12` proven, official RFC 4648 Section 10 vectors), `std/time` (`8/8` proven).
   - Upgraded `src/prover.go` with sound constant bitmask bounds (`0 <= (x & K) <= K` for `K >= 0`) so `std/hex` and `std/base64` discharge all call-site bounds automatically without redundant guards.
   - All 8 stdlib test suites (`base64`, `bigint`, `fmt`, `hex`, `sort`, `strconv`, `strings`, `time`) pass `./bin/aionc test src/stdlib/...` with `0` Perceus RC leaks.
2. **GnoVM `#6344` Checker & Stdlib Lift (`packages/gnovm/{types,machine,lend}.ao`):**
   - Added package-level `var` initialization cycle DFS (`CodeInitCycle`), negative constant index/slice checks, and 3-index slice static rules in `packages/gnovm/types.ao`, plus `bytes` (`Buffer`, `NewBufferString`, `NewReader`, `Equal`), `bufio` (`NewScanner`, `Scan`, `Bytes`, `Text`), and `time` duration constants in `packages/gnovm/machine.ao`.
   - Verified at **`1,354 / 2,284` Clean** (`+71` net Clean since M46), **`226 / 226` (`100.0%`)** `#6495`+`#6580` interrealm parity, `0` drift, `0` leaks.
3. **Brutally Honest, Live-Measured Reports (`scripts/gen_reports.py` -> `CONFORMANCE.md`, `BENCHMARKS.md`):**
   - `CONFORMANCE.md`: per-bucket ledger breakdown, full `trust_summary` audit (`208 proven_fns` vs `384 runtime_checked_fns` vs `0 unsafe_fns`, `434` SMT-LIB2 queries), 5/5 anti-fraud mutation kills, and explicit current limitations.
   - `BENCHMARKS.md`: measured `5.18x` Perceus RC speedup (`6.94 ms` single-threaded vs `35.96 ms` atomic, `0` leaks), `2,284`-file ledger in `3.62 s` (`631 files/s`), and per-package proof latencies.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 154 M1–M49 gates remain green.
3. **M50 gates (`PASSED == TOTAL`, `TOTAL >= 157`):**
   - **Gate 155:** `std/{bigint,hex,base64,time}` all emit `"status": "proven"` certs (`36` proven obligations) and all 8 stdlib suites pass `aionc test src/stdlib/...` with `0` leaks.
   - **Gate 156:** Full 2,284-file GnoVM ledger passes `--self-test --verify` with `>= 1,350` Clean (`1,354/2,284`), `226/226` interrealm, `0` drift, `0` leaks.
   - **Gate 157:** `DESIGN.md`, `CONFORMANCE.md`, and `BENCHMARKS.md` exist and match live ledger & certificate counts.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
