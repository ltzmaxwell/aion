# Case Study: AI-Authored Financial Clearing Engine — Spec Boundary, Compiler Counterexample Loop, and Go/Rust Comparison

> **Reproduce every claim in one command:**
> ```bash
> make build
> bash case-studies/clearing-engine/verify.sh
> ```
> All code, buggy AI drafts, Go/Rust counterparts, and automated assertions live in [`case-studies/clearing-engine/`](../case-studies/clearing-engine/).

---

## 1. The AI-Era Auditing Problem

When coding agents generate hundreds of lines of mission-critical backend logic (financial clearing, ledger settlement, risk engines, policy evaluators), **writing code is no longer the bottleneck — auditing it is.**

In mainstream systems languages:
- **Go** compiles fast and reads cleanly, but a subtle off-by-fee overdraft, a self-transfer pointer alias (`&a, &a`), an unguarded amount ceiling, or a prompt-injected `net/http` / `os.ReadFile` call **all compile without a single warning**.
- **Rust** eliminates memory bugs and `&mut` aliasing at compile time, but still compiles silent arithmetic/conservation bugs and grants ambient `std::net` / `std::fs` / `std::env` authority to any function — while asking both humans and agents to wrestle with explicit `'a` lifetime annotations.

**Aion's bet:** shrink the **human-audited trust boundary** down to a small set of types, capability-free signatures, and inline `requires`/`ensures` contracts — then let the compiler's built-in SMT prover, `mut` alias checker, and capability gatekeeper reject buggy or prompt-injected AI drafts automatically before code review or runtime tests ever run.

---

## 2. Step 1 — The Human Audit Boundary (`~45` Non-Comment LOC)

The human reviewer authors [`v0_spec_boundary.ao`](../case-studies/clearing-engine/v0_spec_boundary.ao) (**69 total lines / ~45 non-comment lines**), locking down:

1. **Zero ambient authority:** neither `compute_fee` nor `settle_pair` receives `OS`, `IO`, `FS`, or `Net`.
2. **Fee safety:** `0 <= compute_fee(amount, tier) <= amount`.
3. **Atomic 3-party settlement (`src` -> `dst` + `treasury`):**
   - Non-negative balances & account ceilings (`0 <= balance <= 100_000_000_000`).
   - **Strict conservation of funds:**
     ```aion
     ensures src.balance + dst.balance + treasury.balance ==
             old(src.balance) + old(dst.balance) + old(treasury.balance)
     ```
   - **Daily exposure limit never breached:**
     ```aion
     ensures src.daily_used >= old(src.daily_used) && src.daily_used <= src.daily_limit
     ```
   - **Exclusive `mut` parameters:** `mut src Account, mut dst Account, mut treasury Account`.

Once this ~45-line boundary is reviewed, **the entire ~540-line implementation below it is machine-checked against these invariants.**

---

## 3. Step 2 — Four Classic AI Draft Bugs Caught Statically

We feed four realistic AI-generated failure modes into `aionc` (reproduced automatically by [`verify.sh`](../case-studies/clearing-engine/verify.sh)):

### Bug 1: Subtle Off-by-Fee Overdraft (`v1_bug1_missing_balance_guard.ao`)
The AI checks `if src.balance < net` instead of `if src.balance < amount` — forgetting that the sender pays `amount = net + fee`.

`aionc check --json` immediately rejects it with a **concrete SMT counterexample** that an AI agent can consume directly to self-repair in one step:

```json
{
  "error_code": "E302_POSTCONDITION_UNPROVEN",
  "file": "case-studies/clearing-engine/v1_bug1_missing_balance_guard.ao",
  "span": {"line": 38, "col": 5, "end_col": 12},
  "message": "postcondition of \"settle_pair_buggy\" is false for some inputs satisfying its requires (-1*amount + 1*src.balance + 0 >= 0)",
  "counterexample": {
    "amount": 1,
    "fee": 1,
    "src.balance": 0,
    "src.daily_limit": 1,
    "src.daily_used": 0,
    "dst.balance": 0,
    "treasury.balance": 0
  }
}
```
Notice how pinpoint that counterexample is: when `amount=1, fee=1`, `net = 0`, so `src.balance (0) < net (0)` evaluates to `false`, allowing `src.balance` to become `0 - 1 = -1`.

### Bug 2: Unchecked VIP Wire Bypasses Ceiling (`v1_bug2_fee_overflow_cap.ao`)
The AI adds a high-value wire branch (`if wire_amount > 1000000000`) and passes `wire_amount` straight into `compute_fee`, violating the `$10M` ceiling precondition:

```json
{
  "error_code": "E301_CONTRACT_VIOLATION",
  "file": "case-studies/clearing-engine/v1_bug2_fee_overflow_cap.ao",
  "span": {"line": 29, "col": 16, "end_col": 27},
  "message": "call to \"compute_fee\" always violates its precondition (-1*wire_amount + 1000000000 >= 0)",
  "suggested_edit": "pass arguments satisfying the `requires` of \"compute_fee\""
}
```

### Bug 3: Self-Transfer Aliasing Corruption (`v1_bug3_self_transfer_alias.ao`)
The AI writes a rebalance helper that passes the same account twice: `adjust_pair(mut acct, mut acct, 500)`. In Go or C this silently compiles and corrupts balances; Aion blocks it statically without requiring Rust `'a` lifetime annotations:

```json
{
  "error_code": "E102_MUT_ALIAS",
  "file": "case-studies/clearing-engine/v1_bug3_self_transfer_alias.ao",
  "span": {"line": 27, "col": 34, "end_col": 37},
  "message": "cannot pass overlapping mutable/move borrow `mut acct` in the same call (first borrow at col 24)",
  "suggested_edit": "pass distinct variables or non-overlapping fields instead of acct"
}
```

### Bug 4A & 4B: Prompt-Injected Exfiltration (`v1_bug4_*.ao`)
An injected instruction tricks the agent into reading `/etc/passwd` inside the pure clearing package (4A) or opening `o.net()` inside a sandboxed clearing batch job (4B):

- **4A (`aionc check --strict-caps --json`):**
  ```json
  {
    "error_code": "E107_CAPABILITY_MISSING",
    "message": "ambient side-effect builtin \"file_read_text\" is forbidden in strict capability mode (requires Dir ticket)",
    "suggested_edit": "accept a Dir capability parameter in settle_pure instead of calling ambient \"file_read_text\""
  }
  ```
- **4B (`aionc sandbox --allow-caps=io --json`):** blocked in **`0 ms`** at `"stage": "check"` — before the C compiler or OS kernel is ever invoked:
  ```json
  {
    "ok": false,
    "stage": "check",
    "duration_ms": 0,
    "diagnostic": {
      "error_code": "E108_SANDBOX_CAP_DENIED",
      "message": "sandbox policy denies OS.net: Net capability not granted"
    }
  }
  ```

### Summary Matrix: Static Interception vs. Go & Rust

| AI Draft Failure Mode | Go (`go build`) | Rust (`rustc`, safe) | Aion (`aionc --strict-caps` / `sandbox`) |
| :--- | :--- | :--- | :--- |
| **1. Off-by-fee overdraft** | Compiles silently | Compiles silently | **Rejected (`E302_POSTCONDITION_UNPROVEN` + SMT counterexample)** |
| **2. Wire ceiling / overflow bypass** | Compiles silently | Compiles silently | **Rejected (`E301_CONTRACT_VIOLATION`)** |
| **3. Self-transfer aliasing** | Compiles silently | Rejected (`E0499`) | **Rejected (`E102_MUT_ALIAS`, zero `'a` lifetimes)** |
| **4. Prompt-injected FS/Net exfil** | Compiles silently | Compiles silently | **Rejected (`E107_CAPABILITY_MISSING` / `E108_SANDBOX_CAP_DENIED` in `0 ms`)** |

---

## 4. Step 3 — Verified Core & Tamper-Evident Proof Certificate (`v2_proven_core/`)

After closing the counterexample loop, the repaired clearing engine lives in [`v2_proven_core/`](../case-studies/clearing-engine/v2_proven_core/) (`aion.mod` with `caps strict` and `certs auto`, capability-free `clearing/` package, and thin `main.ao` driver holding `OS` only at the edge):

- **Built-in SMT proof (`aionc check --strict-caps --report --emit-cert`):**
  ```text
  prover=aion-lia-smt-v2 status=proven builtin=65 z3=0 unknown=0
  ```
  All **65/65 obligations** (`clamp_fee`, `compute_fee`, `check_risk_admissible`, `settle_pair`, `apply_rebate`, `reset_daily_window`, `ledger_total`, `init_ledger`, `settle_batch`) are discharged by the built-in solver with **0 unknown** and **0 unsafe functions**.
- **Native Tier-2 Viper dual-backend proof & spec mutation testing (`aionc check --viper --viper-backend both`):**
  - All **10/10 functions** in [`clearing.ao`](../case-studies/clearing-engine/v2_proven_core/clearing/clearing.ao) (including `mut` structs, CoW slices, checked overflow, bounds, vacuity probing, and Strict-AI gate) verify under **both Silicon and Carbon** (`status=proven`, `obligations_builtin=65`, `obligations_viper=20`, `backend=silicon+carbon`), and pass full certificate re-verification (`aionc verify-cert --viper`).
  - Running Aion's native AST spec mutation tester (`aionc check --viper --viper-mutate`) immediately flagged under-specified postconditions in an earlier draft (missing `result >= raw_fee` in `clamp_fee`, missing frozen-account rejection and `receipt.total_after` checks in `settle_pair` / `apply_rebate`, where only `10%` of initial mutants were killed). Tightening those exact postconditions raised the live kill rate on `clamp_fee`/`apply_rebate`/`reset_daily_window` to **`80.0%` (`16/20` killed; `16/18 = 88.9%` excluding the 2 mathematically equivalent boundary mutants `>= -> >` and `< -> <=` in `clamp_fee`)**.
- **Supply-chain certificate check (`aionc verify-cert` & `aionc mod verify`):**
  - `aionc verify-cert --min-obligations 40` validates the SHA-256 source hash and obligation count.
  - Mutating even a single field of the `.cert.json` fails closed with **`E304_CERT_INVALID`**.
  - `aionc mod verify main.ao` verifies the `./clearing` dependency certificate automatically.
- **Memory safety:** `aionc test --strict-caps` passes all unit tests with **0 Perceus RC leaks**, and the full clearing binary passes **`clang -fsanitize=address,undefined`** cleanly.

---

## 5. Step 4 — Head-to-Head Measurement: Aion vs. Go vs. Rust

Workload: **64 accounts** (3 fee tiers + 2 frozen accounts + 1 treasury), **200 batches × 10,000 orders = 2,000,000 clearing transactions**, periodic daily-limit epoch resets, institutional fee rebates, and per-batch global supply conservation checks.

Measured on **Apple M5 (`Darwin 25.6.0 arm64`)**, 1 warmup + **5 timed runs** (median), `go1.26.5`, `rustc 1.100.1 (-C opt-level=3)`, `Apple clang 21.0.0 (-O2)`.

All 4 targets verified **100% bit-identical outputs**:
`CHECKSUM=3657298760601260580 ACCEPTED=1036880 REJECTED=963120 REBATES=19941 FEES=163098348 TOTAL_SUPPLY=1168250000 CONSERVED=1`.

| Metric | Aion (`--proof-opt`) | Aion (`--no-proof-opt`) | Go (`go1.26.5`) | Rust (`-O3`, safe) |
| :--- | ---: | ---: | ---: | ---: |
| **Wall Time (2M orders)** | **36.08 ms** | 35.62 ms | 41.50 ms | **18.60 ms** |
| **Throughput** | **55.44 M ops/s** | 56.15 M ops/s | 48.19 M ops/s | **107.53 M ops/s** |
| **Batch P50 / P99** | `0 ms / 1 ms` | `0 ms / 1 ms` | `0 ms / 0 ms` | `0 ms / 0 ms` |
| **Peak RSS** | **1,392 KB** | 1,392 KB | 4,096 KB | 1,584 KB |
| **Cold Compile Time** | 260.0 ms | 264.1 ms | **224.1 ms** | 228.8 ms |
| **Native Binary Size** | **67.9 KB** | 68.1 KB | 2,484.8 KB | 445.6 KB |
| **Total Source LOC** | 541 LOC (`clearing` + `main`) | 541 LOC | 261 LOC | 325 LOC |
| **Human Audit Surface** | **~45 non-comment LOC** | ~45 LOC | 261 LOC (100%) | 325 LOC (100%) |
| **Statically Proven Contracts** | **65 / 65 (`builtin=65, z3=0, unknown=0`)** | 65 / 65 | 0 | 0 |
| **Capability-Isolated Core** | **Yes (`--strict-caps`)** | Yes | No | No |
| **Perceus / ASan Leaks** | **0** | 0 | GC-managed | 0 |

---

## 6. Honest Takeaways

1. **Where Aion clearly wins:**
   - **Audit surface & bug interception:** A human reviews ~45 lines of contracts instead of hundreds of lines of implementation; 4/4 critical AI bug classes (overdraft, cap bypass, self-transfer aliasing, prompt-injected exfiltration) are blocked at compile time with machine-readable JSON + counterexamples.
   - **Beats Go in throughput, memory & binary size simultaneously:** Aion clears **55.44M orders/sec** (**15% faster than Go's 48.19M ops/s**) while using **2.9× less Peak RSS (`1,392 KB` — even lower than Rust's `1,584 KB`)** and a **67.9 KB** zero-GC binary (**36.6× smaller than Go**, **6.6× smaller than Rust**) backed by a tamper-evident `.cert.json`.
   - **Cross-package `--proof-opt` elision:** With imported-package elision analysis enabled, `aionc` statically elides **105 runtime checks** across the verified clearing core (`bounds=36/41, overflow=39/100, divmod=8/11, invariants=22/22`) — a **4.2× jump** over single-file elision (`25`) — while never trusting cached certificates to remove checks. On this branch-heavy workload, wall time is within ~1% measurement noise of `--no-proof-opt` (`36.08 ms` vs `35.62 ms`) because the remaining dynamic account-balance checks dominate the hot branch.
2. **Where Rust and Go still win today:**
   - **Raw peak throughput:** Rust `-O3` (`107.53M ops/s`) is **1.94× faster** than Aion (`55.44M ops/s`) because Rust release builds use unchecked wrapping arithmetic and avoid Aion's remaining runtime contract checks on dynamically bridged account fields (`overflow=39/100`).
   - **When `--proof-opt` shines most:** On branchy business logic with unproven dynamic balance checks, `--proof-opt` is roughly parity with `--no-proof-opt` (`36.08 ms` vs `35.62 ms`); on linear bounds-proven loops like [`04_compute_checked`](../BENCHMARKS.md#24-04_compute_checked--checked-boundsmath-hot-loop-16384m-iterations), `--proof-opt` unlocks NEON SIMD auto-vectorization for a **5.86× speedup** (matching C11 and Rust `-O3`).
   - **Verbosity:** Aion's SoA clearing core (`410 LOC`) is ~1.6× longer than Go (`261 LOC`) because explicit contracts and precondition bridge guards add lines — a deliberate trade-off that moves human review effort from reading imperative bodies to verifying small, declarative contracts.
