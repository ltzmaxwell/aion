# Active Milestone: M52 + M53 — Sound Checked Arithmetic, Prover-Tier Honesty, Capability Tickets & Determinism by Default

**Status:** DONE (`166/166`, `0` leaks, `192423 ms`, `1,354/2,284` GnoVM Clean, `226/226 = 100.0%` interrealm, `0` drift)
**Do not modify this file during an autoresearch run.**

## Goal
Complete the 5-pillar language design checkpoint documented in [`DESIGN.md`](DESIGN.md) before resuming VM/stdlib expansion:
1. **M52 — Soundness & Prover-Tier Honesty (`src/{codegen_c,checker,prover,cert,main}.go`, `packages/gnovm/{lexer,machine,types}.ao`):**
   - **Checked trapping integer arithmetic (`i8..u64`):** `+`, `-`, `*`, unary `-`, `/`, and `%` trap cleanly on overflow, division/modulo by zero (closing ARM64 `sdiv` silent `0`), and `MIN / -1`, so `QF_LIA` proofs over $\mathbb{Z}$ can never be invalidated by silent wraparound or UB.
   - **Explicit wrapping ops:** Added `wrap_add`, `wrap_sub`, `wrap_mul` for intentional Go wraparound inside `packages/gnovm`.
   - **Static div/mod-by-zero + overflow-safe prover:** `prover.go` rejects statically provable `x / 0` and `x % 0` (`E301_CONTRACT_VIOLATION`) and uses `safeAdd64`/`safeMul64` internally so near-`INT64_MAX` scaling can never overflow inside the prover itself.
   - **Transitive `@pure` enforcement:** Direct or transitive calls to ambient side-effecting builtins, `extern "C"`, or capability tickets inside `@pure` functions fail compile-time checking (`E106_IMPURE_EFFECT`).
   - **Prover-tier honesty:** Every cert obligation records `"solver": "builtin" | "z3" | "runtime"`, certs include `prover_info` (`z3_available`, `obligations_builtin`, `obligations_z3`, `obligations_unknown`), and `aionc check --report [--json]` explicitly reports whether Z3 is installed or missing.
2. **M53 — Capability Tickets & Determinism by Default (`src/{caps,checker,codegen_c,pkg,main}.go`):**
   - **First-class non-forgeable capability tickets:** `OS`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, and `IO` rooted in `func main(os OS)` (automatically activating strict capability mode, also selectable via `--strict-caps` or `caps strict` in `aion.mod`).
   - **Anti-forging enforcement (`E107_CAPABILITY_FORGE`):** Forbids struct-literal forging (`Dir{}`), wrong-type initialization (`var d Dir = 0`), omitted capability fields in structs (`Sneaky{}`), and runtime uninitialized tokens.
   - **Static ambient-effect & supply-chain defense (`E107_CAPABILITY_MISSING`):** Refuses ambient side-effect builtins (`file_*`, `dir_*`, `tcp_*`, `time_*`, `sleep_*`, `thread_*`, `mutex_*`, `chan_*`, `print_*`, `args_*`) and `extern "C"` both in the main unit and across imported packages (even when a dependency cert was pre-generated outside strict mode).
   - **Runtime `Dir` sandbox & replayable determinism:** `Dir` rejects absolute paths, `..` traversal, and NUL bytes (`capability violation`); `os.rand_seeded(seed)` provides a deterministic SplitMix64 PRNG; `Spawn` automatically keeps atomic C11 Perceus RC.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 160 M1–M51 gates remain green (`0` Perceus RC leaks).
3. **M52 + M53 gates (`PASSED == TOTAL`, `TOTAL >= 166`):**
   - **Gate 161:** Checked integer arithmetic traps 7/7 runtime overflow & div/mod-by-zero cases + static `10 / 0` (`E301_CONTRACT_VIOLATION`).
   - **Gate 162:** `@pure` blocks 4/4 direct & transitive side-effecting calls (`E106_IMPURE_EFFECT`).
   - **Gate 163:** Certs & `aionc check --report [--json]` expose per-obligation solver tier & explicit Z3 status.
   - **Gate 164:** First-class capability tickets (`pass_78_m53_capabilities.ao`), replayable `os.rand_seeded(42)`, `Spawn` thread join, `0` RC leaks, and `Dir` sandbox traps (`..` and `/etc/passwd`).
   - **Gate 165:** Static capability enforcement rejects 6/6 ambient effect & forging patterns (`E107_CAPABILITY_MISSING` / `E107_CAPABILITY_FORGE`).
   - **Gate 166:** `aion.mod` (`caps strict`) blocks ambient I/O in imported packages — including bypass attempts via pre-built non-strict `--dep-cert`.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
