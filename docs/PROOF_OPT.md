# Proof-Guided Speedups (`--report-elided`)

> **In One Sentence:** When Aion's built-in prover proves an array index is in bounds or math cannot overflow, the compiler **automatically deletes the runtime safety checks** — making your code faster *because* you proved it safe, with zero `unsafe` code.

---

## 1. The Problem

In almost every language, you face an ugly trade-off:
* **C / C++:** Fast, because there are no bounds or overflow checks — one off-by-one bug causes silent corruption or crashes.
* **Go / Rust / Java:** Safe, because the runtime checks array bounds (and in Aion, integer overflow and divide-by-zero too) — but those checks cost CPU cycles and block compiler optimizations like SIMD auto-vectorization.
* **Traditional formal verification (Dafny / Lean / Verus):** Writing proofs feels like extra paperwork with no runtime speedup.

## 2. How Aion Solves It

Aion's compiler already runs a fast math prover ([`src/internal/prover/prover.go`](../src/internal/prover/prover.go) + [`src/internal/prover/prover_nia.go`](../src/internal/prover/prover_nia.go)) before generating C11 code. Now those proven facts flow straight into codegen ([`src/internal/prover/proof_opt.go`](../src/internal/prover/proof_opt.go) → [`src/internal/codegen/cgen/codegen_c.go`](../src/internal/codegen/cgen/codegen_c.go)):

```mermaid
flowchart LR
    A["Aion Code (.ao)<br/>for i &lt; len(xs) { acc += xs[i] }"] --> B["Prover (QF_LIA + QF_NIA + BigInt)<br/>Proves 0 &lt;= i &lt; len(xs) &amp; i+1 safe"]
    B -->|Proven on ALL paths| K["Separate checker<br/>adds up the reasons again"]
    K -->|Agrees| C["Delete runtime check<br/>xs->data[i], raw i + 1"]
    B -->|Unproven on ANY path| D["Keep runtime trap<br/>bounds / overflow / div-by-0"]
    K -->|Does not agree| D
```

**Five categories of checks automatically eliminated when proven:**
1. **Slice & string bounds checks** (`xs[i]`, `xs[i] = v`) — still preserves Copy-on-Write and Perceus RC.
2. **Integer overflow traps** (`+`, `-`, `*`, unary `-`) — checked with exact arbitrary-precision `math/big.Int` intervals across `i8..u64`.
3. **Division & modulo traps** (`/`, `%`) — eliminated when divisor `!= 0` and `!(MIN / -1)` is proven.
4. **Loop invariant assertions** — once `invariant` is statically proven at entry and step, no runtime check is emitted.
5. **Struct rules** (`invariant (x) ...` on a `struct`) — tested where a whole value is built, passed, returned, stored or copied ([SPEC §7.1](../SPEC.md)); reported as `struct_rules=removed/total` when the program has any. Because the rule is tested, the prover may also use it to remove other checks: in `protocol-core/dex`, `overflow` went from 10/39 to 34/39 and `divmod` from 2/7 to 7/7. Function literals are not analysed, so checks inside them stay.

**A second program checks every proof.** For each check, the prover hands over its reasons, and a small separate checker ([`src/proofcheck`](../src/proofcheck), about 450 lines, no code shared with the prover) adds them up again. For `xs[i]` after `if i < n` with `n <= len(xs)`:

```text
wanted:   len(xs) - i - 1 >= 0
reasons:  1 x (n - i - 1 >= 0)      from the `if`
          1 x (len(xs) - n >= 0)    from the `requires`
sum:      len(xs) - i - 1           the same, so the check may go
```

If the sum is not right, the check stays, and `check --report` counts it as "proven but kept". This confirms the arithmetic, not that the prover read the program correctly (that this `if` was passed at this point, or that a loop counter only moves one way): the rule table, random programs and Viper cover that part. Checks that `--viper-opt` removes rest on Viper instead.

**Strict Soundness Rule:** If a check is safe in one branch (`if`) but unproven in another (`else`), the compiler **keeps the check**. Real bugs (`oob_read`, `MaxInt64 + 1`, `u8(200) + u8(100)`, `INT_MIN / -1`, `x / 0`) still trap cleanly every time.

---

## 3. Run It & Read the Output

### A/B Speedup Benchmark (~5 seconds)
```bash
python3 scripts/bench_proof_opt.py
```

**What the output means:**
```text
BASE: proof_opt: bounds=0/4 overflow=0/7 divmod=0/2 invariants=0/6 (total_elided=0)
OPT:  proof_opt: bounds=4/4 overflow=7/7 divmod=2/2 invariants=6/6 (total_elided=19)
Median base (--no-proof-opt): 79.62 ms (out=553679764000)
Median opt  (proof-guided):   68.50 ms (out=553679764000)
Speedup: 1.16x (0 Perceus RC leaks verified)
```
* **`BASE` (`--no-proof-opt`):** Runs the exact same program with proof-guided check removal turned off — all 19 runtime checks stay in place.
* **`OPT` (default):** The prover proves all 19 checks (`4` bounds + `7` overflow + `2` div/mod + `6` loop invariants) and deletes them automatically.
* **Result:** Exact same numeric answer (`553679764000`), **about 1.1-1.25x faster** (three runs on an M-series laptop), **0 `unsafe`**, **0 memory leaks**.

### Inspect Any Real Package
```bash
./bin/aionc check --report-elided src/stdlib/crypto
# -> proof_opt: bounds=152/306 overflow=228/467 divmod=27/28 invariants=0/0 (total_elided=407)

./bin/aionc check --report-elided packages/nn
# -> proof_opt: bounds=126/212 overflow=81/342 divmod=8/24 invariants=20/20 (total_elided=235)
```
Without editing a single line of `std/crypto`, Aion automatically proves and removes **407 runtime checks** (and **235 checks** inside `packages/nn`).

### Differential Soundness Verification
Proof-guided check elision is verified by an automated differential tester ([`src/prover_diff_test.go`](../src/prover_diff_test.go)) that synthesizes random Aion programs (covering slices, structs, `Ref[T]`, `mut` calls, `with mut`, `region` scoping, counting loops with `invariant`, `i8`/`u8`/`u64`/`i64` arithmetic, casts, and contracts), compiles each with `-O2 -fno-inline` both with and without check elision, and asserts identical outputs and traps:
* **1,000,000 / 1,000,000** random programs matched identically (`0` skipped [0.0000%], `595,884` traps matched, `2,113,282` checks elided [`bounds=394,611`, `overflow=1,162,807`, `divmod=185,734`, `invariants=370,130`], `0` mismatches).
* That run did not generate every language feature: hand-written programs later found checks that were wrongly removed (now fixed, tests in `src/r3_*_test.go`). A clean run is evidence, not a proof.
* Pass `--no-proof-opt` to force all runtime checks to stay emitted.

### Opt-In Tier-2 Viper Check Elision (`--viper-opt`)
Passing `--viper-opt` alongside `--viper` to `aionc check`, `aionc build`, or `aionc run` feeds safety assertions proven by Aion's standalone Viper IVL Tier-2 frontend (`bounds`, `overflow`, `unary_neg`, `div0`, `invariant`, `nil_ref`, and proven `ensures` postconditions + redundant `old(...)` snapshots) into `ProofElisions` via `mergeViperElisions`:
* **Strict Entry-Precondition & Non-Vacuity Soundness Guard:** Only functions verified with `-check-overflow`, `Vacuity == true` (0 vacuous functions), `0` dropped functions, **zero** specification-only (`isSpecOnlyExpr`: `forall`/`exists`/ghost) preconditions, and **zero** unchecked implicit entry assumptions (struct rules that never run or sit behind a `Ref` or container, contracted `func`/interface parameters, or `Mutex`/`Chan` resource invariants) may elide body checks, guaranteeing every precondition Viper relied on is enforced at runtime on function entry. It never removes `struct_rules` checks; only the built-in prover does.
* **Trace-Line Linkage (`src/internal/codegen/cgen/codegen_opt.go`):** When Tier-2 proves a function's runtime `ensures` and body checks safe, redundant per-line TLS trace writes (`aion_trace_set_line`) are also elided.
* **Measured Elision Gain on `case-studies/clearing-engine/v2_proven_core/clearing`:**
  * Tier-1 default (`--proof-opt`): `bounds=32/32 overflow=33/36 divmod=8/8 invariants=7/7 (total_elided=80)`
  * Tier-2 (`--viper --viper-opt`): `bounds=32/32 overflow=36/36 (100%) divmod=8/8 (100%) invariants=7/7 (100%) postcond=7 (total_elided=90, +10 checks eliminated)`
* Differential equivalence (including boundary-input traps under `ASan + UBSan` with 0 Perceus RC leaks and non-vacuity/spec-precondition negative tests) is continuously verified in [`src/viper_opt_diff_test.go`](../src/viper_opt_diff_test.go).

---

## 4. Key Files
* [`src/internal/prover/proof_opt.go`](../src/internal/prover/proof_opt.go) — Monotone safety lattice, `math/big.Int` interval engine, counting-loop invariant inference, and `mergeViperElisions` (`--viper-opt`).
* [`src/internal/prover/reasons.go`](../src/internal/prover/reasons.go) — What the prover hands over; [`src/proofcheck/`](../src/proofcheck) — the separate checker; [`src/prover_lies_test.go`](../src/prover_lies_test.go) — compilers with a bug planted in the prover, which must still stop where they should.
* [`src/proof_opt_test.go`](../src/proof_opt_test.go) & [`src/proof_opt_soundness_test.go`](../src/proof_opt_soundness_test.go) & [`src/viper_opt_diff_test.go`](../src/viper_opt_diff_test.go) — Positive elision tests, boundary trap tests, and ASan+UBSan `--viper-opt` differential tests.
* [`src/prover_diff_test.go`](../src/prover_diff_test.go) — Scalable differential soundness tester (`AION_DIFF_BATCHES=N AION_DIFF_PER_BATCH=M`).
* [`scripts/bench_proof_opt.py`](../scripts/bench_proof_opt.py) — A/B benchmark harness (`--no-proof-opt` vs default).
