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
    "message": "ambient side-effect builtin \"read_file\" is forbidden in strict capability mode (requires OS ticket)",
    "suggested_edit": "accept a OS capability parameter in settle_pure instead of calling ambient \"read_file\""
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
  prover=aion-lia-smt-v2 status=proven builtin=48 z3=0 unknown=0
  ```
  All **48/48 obligations** (`clamp_fee`, `compute_fee`, `check_risk_admissible`, `settle_pair`, `apply_rebate`, `reset_daily_window`, `ledger_total`, `init_ledger`, `settle_batch`) are discharged by the built-in solver with **0 unknown** and **0 unsafe functions**.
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
| **Wall Time (2M orders)** | 48.12 ms | 46.56 ms | 36.78 ms | **17.21 ms** |
| **Throughput** | 41.57 M ops/s | 42.95 M ops/s | 54.38 M ops/s | **116.23 M ops/s** |
| **Batch P50 / P99** | `0 ms / 1 ms` | `0 ms / 1 ms` | `0 ms / 0 ms` | `0 ms / 0 ms` |
| **Peak RSS** | 5,712 KB | 5,712 KB | 4,208 KB | **1,568 KB** |
| **Cold Compile Time** | 518.0 ms | 516.6 ms | **89.2 ms** | 260.9 ms |
| **Native Binary Size** | **66.3 KB** | **66.3 KB** | 2,484.8 KB | 445.6 KB |
| **Total Source LOC** | 541 LOC (`clearing` + `main`) | 541 LOC | 261 LOC | 325 LOC |
| **Human Audit Surface** | **~45 non-comment LOC** | ~45 LOC | 261 LOC (100%) | 325 LOC (100%) |
| **Statically Proven Contracts** | **48 / 48 (`unknown=0`)** | 48 / 48 | 0 | 0 |
| **Capability-Isolated Core** | **Yes (`--strict-caps`)** | Yes | No | No |
| **Perceus / ASan Leaks** | **0** | 0 | GC-managed | 0 |

---

## 6. Honest Takeaways

1. **Where Aion clearly wins:**
   - **Audit surface & bug interception:** A human reviews ~45 lines of contracts instead of hundreds of lines of implementation; 4/4 critical AI bug classes (overdraft, cap bypass, self-transfer aliasing, prompt-injected exfiltration) are blocked at compile time with machine-readable JSON + counterexamples.
   - **Deployment footprint:** **66.3 KB** zero-GC binary (**37.5× smaller than Go**, **6.7× smaller than Rust**) with a tamper-evident `.cert.json` artifact for CI/CD gates.
2. **Where Rust and Go clearly win today:**
   - **Raw peak throughput & memory floor:** Rust `-O3` (`116.2M ops/s`, `1.57 MB` RSS) is **2.8× faster** than Aion (`41.6M ops/s`, `5.71 MB` RSS), and Go (`54.4M ops/s`) is **1.3× faster** with a `5.8×` faster cold compile (`89 ms` vs `518 ms`).
   - **When `--proof-opt` helps vs. doesn't:** In this branchy clearing loop, `aionc` elides 25 checks (`bounds=4/41 overflow=10/78 divmod=3/11 invariants=8/16`), yielding ~parity (`48.12 ms` vs `46.56 ms`) because LCG-indexed dynamic slice reads still retain runtime bounds checks; by contrast, in linear bounds-proven loops like [`04_compute_checked`](../BENCHMARKS.md#24-04_compute_checked--checked-boundsmath-hot-loop-16384m-iterations), `--proof-opt` delivers a **1.71× speedup**.
   - **Verbosity:** Aion's SoA clearing core (`410 LOC`) is ~1.6× longer than Go (`261 LOC`) because explicit contracts and precondition bridge guards add lines — a deliberate trade-off that moves human review effort from reading imperative bodies to verifying small, declarative contracts.
