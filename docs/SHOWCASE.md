# Aion 3-Minute Showcase: AI-Authored Financial Clearing Engine

> **Zero Docker. Zero JVM. Under 30 seconds end-to-end.**
> Prerequisites: Go 1.22+ and a C11 compiler (`clang`/`cc`/`gcc`). Optional: `z3` (for numeric SMT counterexamples) and `rustc` (for Rust side-by-side parity).
>
> ```bash
> git clone https://github.com/ltzmaxwell/aion.git
> cd aion
> make build && make showcase
> ```

---

## Why This Matters

When coding agents generate financial settlement, custody, or risk-control code, **writing the implementation is cheap — auditing it is the bottleneck.**

Aion's core thesis: keep the **human-audited trust boundary tiny** (~45 non-comment lines of capability-free signatures and inline `requires`/`ensures` contracts), then let the compiler reject subtle arithmetic bugs, mutable aliasing, and prompt-injected side effects **before a human reviewer or unit test ever runs** — while compiling to zero-GC native code with automatic proof-guided check elision (`0 unsafe`).

---

## What `make showcase` Runs on Your Machine

### 1. The Human Trust Boundary (~45 Non-Comment LOC)

In [`case-studies/clearing-engine/v0_spec_boundary.ao`](../case-studies/clearing-engine/v0_spec_boundary.ao), a reviewer defines only the boundary:
- **Zero ambient authority:** neither `compute_fee` nor `settle_pair` receives `OS`, `IO`, `Dir`, or `Net`.
- **Bounded fee math:** `0 <= compute_fee(amount, tier) <= amount`.
- **Strict 3-party conservation:** `src.balance + dst.balance + treasury.balance == old(src.balance) + old(dst.balance) + old(treasury.balance)`, with `0 <= balance <= 100_000_000_000` on every account.

### 2. Four Realistic AI Draft Bugs Caught Automatically

Every file below is an actual compilable-style AI draft in [`case-studies/clearing-engine/`](../case-studies/clearing-engine/):

| AI Draft Bug | Go (`go build`) | Rust (`rustc`) | Aion (`aionc`) |
| :--- | :--- | :--- | :--- |
| **1. Off-by-fee overdraft** (`v1_bug1_missing_balance_guard.ao`) — checks `src.balance >= amount` instead of `amount + fee` | Compiles silently | Compiles silently | **Rejected (`E302_POSTCONDITION_UNPROVEN`)** with concrete Z3 counterexample: `amount=1, fee=1, src.balance=0` |
| **2. Missing ceiling guard** (`v1_bug2_fee_overflow_cap.ao`) — unbounded `amount` overflows downstream ceiling | Compiles silently | Compiles silently | **Rejected (`E301_CONTRACT_VIOLATION`)** statically at call site |
| **3. Self-transfer alias** (`v1_bug3_self_transfer_alias.ao`) — passes `mut a, mut a` into `settle_pair` | Compiles silently | Caught (`&mut` borrow) | **Rejected (`E102_MUT_ALIAS`)** with zero `'a` lifetime annotations |
| **4a. Prompt-injected exfiltration** (`v1_bug4_prompt_injected_exfil.ao`) — agent sneaks `net`/`io` into clearing logic | Compiles silently | Compiles silently | **Rejected (`E107_CAPABILITY_MISSING`)** at compile time (`--strict-caps`) |
| **4b. Sandbox network escape** (`v1_bug4b_sandbox_net_exfil.ao`) — even inside `main(os OS)` | Runs unchecked | Runs unchecked | **Blocked (`E108_SANDBOX_CAP_DENIED`)** in Aion's zero-Docker sandbox (`--allow-caps=io`) |

### 3. Proven Core, Tamper-Evident Cert, Zero Leaks & Proof-Guided Elision

Running `make showcase` verifies [`case-studies/clearing-engine/v2_proven_core/clearing`](../case-studies/clearing-engine/v2_proven_core/clearing):

- **Static proof certificate:** `status=proven · proven=65/65 (builtin=65, z3=0, unknown=0, unsafe=0)`
- **Fail-closed tamper check:** mutating a single obligation in `clearing.cert.json` is immediately rejected with `E304_CERT_INVALID`
- **Zero-GC memory discipline:** `aionc test --strict-caps` runs all unit tests and enforces **`0 leaks`** via Perceus reference counting
- **Proof-guided optimization (`--report-elided`):**
  ```text
  proof_opt: bounds=37/41 overflow=39/100 divmod=11/11 invariants=22/22 (total_elided=109) (0 unsafe)
  ```
  *(Full case-study verification in [`case-studies/clearing-engine/verify.sh`](../case-studies/clearing-engine/verify.sh) also compiles and runs the binary under `ASan + UBSan` and verifies 10/10 functions in Tier-2 native Viper Silicon when installed.)*

### 4. Live Head-to-Head Parity & Performance (2,000,000 Orders)

Measured on Apple Silicon (`Darwin arm64`, median of 5 runs via `bash scripts/showcase_clearing.sh --runs=5`; your machine's live table prints automatically when you run `make showcase`):

| Implementation | Wall (ms) | Throughput | Peak RSS | Parity (`CONSERVED=1`) |
| :--- | ---: | ---: | ---: | :---: |
| **Aion (`--proof-opt`, 109 checks elided)** | **40.81 ms** | **49.01 M/s** | **1,392 KB** | **EXACT** |
| Aion (`--no-proof-opt`) | 45.25 ms | 44.20 M/s | 1,392 KB | EXACT |
| Go (`go build`) | 47.50 ms | 42.11 M/s | 4,208 KB | EXACT |
| Rust (`rustc -O3`) | 20.77 ms | 96.27 M/s | 1,552 KB | EXACT |

> **Honest performance note:** All four binaries produce the exact same bit-identical `CHECKSUM=3657298760601260580` and `CONSERVED=1`. Aion beats Go in both throughput and memory (~3.0× lower Peak RSS) and uses less RSS than Rust, while remaining slower than `rustc -O3` here primarily because `rustc -O3` disables integer overflow checks globally whereas Aion keeps trapping overflow checks active on all 61 unproven arithmetic operations (never silently wrapping unless you explicitly write `wrap_*`).

---

## Honest Boundaries & Red-Team Challenge

Aion is **pre-`v1.0`** (`v0.1.0-dev`). Before adopting or judging it, know its real boundaries:

1. **What Tier-1 proves vs. defers:** Built-in Tier-1 handles `QF_LIA`, bit-width/relational bounds, bitmasks, scaled constant division, and loop invariants. Quantifiers (`forall`/`exists`), recursive `Ref[T]` separation-logic predicates, `ghost`/`lemma` inductive proofs, and `Mutex`/`Chan` invariants require Tier-2 native Viper (`aionc viper-setup` + `aionc check --viper`). Unproven obligations are **never silently assumed** — they remain runtime-checked and are reported openly.
2. **Sandbox audit status:** `aionc sandbox` and `aionc mcp-sandbox` enforce compile-time allowlists, `openat(O_NOFOLLOW)` handles, and OS confinement (macOS Seatbelt / Linux `seccomp-bpf` + Landlock LSM), but **have not yet undergone an external third-party security audit**.
3. **Experimental surface:** `std/crypto`, `std/tls`, GPU emitters (`--target=metal`, `emit-cuda`, `emit-mlir`), `aionc sim`, and `packages/llm`/`packages/nn` are explicitly **Experimental / unaudited** and decoupled from `make core-verify`.
4. **Backend:** Aion compiles to portable C11 (`-O2 -std=c11 -ffp-contract=off`) via your system C compiler rather than LLVM IR directly.

### Try to Break It (Red-Team Invite)

External bug reports and soundness counterexamples are the most valuable feedback we can get. Three concrete things to attack right now:

1. **Proof-Opt Soundness:** Find *any* Aion program where `aionc run` (`--proof-opt`) and `aionc run --no-proof-opt` diverge in output or trap behavior.
2. **Certificate / Lockfile Supply Chain:** Try to make `aionc verify-cert` or `aionc mod verify` accept a tampered source, forged certificate, or altered Git dependency in `aion.lock`.
3. **Zero-Docker Sandbox Escape:** Try to read outside `--dir-ro`, write to a read-only mount, escape via symlinks, or open a socket inside `aionc sandbox --allow-caps=io,dir-ro`.

Open an issue on [GitHub Issues](https://github.com/ltzmaxwell/aion/issues) with the minimal `.ao` reproducer.

---

## Next Steps in the Stack

- **Showcase B (60-Second Agent Sandbox + Threat Model):** Plug Aion's zero-Docker capability + OS-kernel sandbox directly into Claude Code or Cursor via stdio MCP — [`docs/SANDBOX.md`](SANDBOX.md) · [`docs/SECURITY_THREAT_MODEL.md`](SECURITY_THREAT_MODEL.md) · `make showcase-sandbox`
- **Showcase C (Multi-Package Custody Vault + GnoSight Bridge):** 6 static/formal red-team attacks blocked, Ed25519 offline proof supply chain, `--viper-opt` elision, and `aionc cert export-gnosight` (`aion/cert/v1`) export into `GnoSight` — [`docs/SHOWCASE_CUSTODY_GNOSIGHT.md`](SHOWCASE_CUSTODY_GNOSIGHT.md) · [`docs/CASE_STUDY_CUSTODY_VAULT.md`](CASE_STUDY_CUSTODY_VAULT.md) · `make showcase-custody`
- **Real-World Ecosystem Projects Built with Aion:**
  - [`aion.land`](https://github.com/ltzmaxwell/aion.land) — Pure-Aion `GnoVM` + `Tendermint2` BFT2 node running 4-node (`2 Go + 2 Aion`) mixed consensus
  - [`GnoSight`](https://github.com/ltzmaxwell/gnosight) — Interactive Web UI for GnoVM IR X-Ray, honest on-chain formal-proof registry (`aion/cert/v1`), GNOT counterexample bounties & live `Aion → Gno` Certified Lab
  - [`GnoCast`](https://github.com/ltzmaxwell/gnocast) — Native `gno.land` prediction markets with an optional fail-closed Aion Verifiable AI Proposer *(experimental ML/LLM worker)*
