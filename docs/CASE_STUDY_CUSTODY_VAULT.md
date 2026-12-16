# Case Study 2: Multi-Tenant Zero-Leak Custody Vault & AI Treasury Gateway

> **Reproduce every claim in one command:**
> ```bash
> make build
> bash case-studies/custody-vault/verify.sh
> ```
> All verified packages, red-team attacks, unit tests, and automated assertions live in [`case-studies/custody-vault/`](../case-studies/custody-vault/).

---

## 1. Beyond Scalar Contracts: Full-Stack Verification in One Real System

In [Case Study 1 (`clearing-engine`)](CASE_STUDY_AI_CLEARING.md), Aion's fast Tier-1 linear SMT prover caught off-by-fee overdrafts, ceiling violations, mutable aliasing, and capability exfiltration in a single-package clearing loop.

Real-world AI-assisted custody & treasury systems demand **six deeper verification guarantees** that scalar linear arithmetic alone cannot express:

1. **Global multi-account supply conservation** across arbitrary-length slices (`seq_sum` + inductive `lemma_sum_update`) with **0-byte runtime erasure**.
2. **Recursive heap integrity** for linked audit logs (`Ref[AuditEntry]` Merkle chains with `RefInv_AuditEntry` separation-logic predicates, `unfold`/`fold`, and `sink` ownership transfer).
3. **Behavioral subtyping (Liskov refinement) & higher-order fee hooks** (`TransferPolicy` interface + contracted closures `func(amt i64) i64 requires ... ensures ...`).
4. **Concurrency resource invariants** guarding shared reserves (`Mutex[VaultReserve]`) and order queues (`Chan[i64] invariant (amt) amt > 0 && amt <= 10000000`).
5. **Compile-time information-flow non-interference** (`@secret` signing seeds & webhook secrets barred from `IO`/`Net`/`Dir`, public returns, and secret-dependent branches).
6. **Auditable, solver-independent proof supply chain**: transitive `aionc mod verify --viper`, Ed25519-signed `.cert.json` with offline verification (zero JVM/Z3), standalone stock `z3` `unsat` via `--export-smt2`, Lean 4 theorem export via `--export-lean`, Houdini loop-invariant synthesis via `aionc prove-assist`, and `--viper-opt` check elision.

---

## 2. Multi-Package Architecture (`case-studies/custody-vault/v2_proven_core/`)

Governed by [`aion.mod`](../case-studies/custody-vault/v2_proven_core/aion.mod) (`caps strict`, `certs auto`), the system splits cleanly into **4 verified domain packages** orchestrated by a `--strict-caps` CLI gateway:

| Package | Verification Frontier Demonstrated | Functions | Viper Lines | Zero-Docker Dual-Backend Verdict (`silicon+carbon`) | Offline Cert Verify (CLI Wall) |
| :--- | :--- | :---: | :---: | :--- | :---: |
| [`ledger/`](../case-studies/custody-vault/v2_proven_core/ledger/ledger.ao) | `@pure ghost func seq_sum`, inductive `lemma_sum_update`, `apply_transfer` + `settle_batch` global supply conservation, `prove-assist` target | 6 | 308 | `status=proven` (`builtin=19`, `viper=26`, `unknown=0`) | `13.84ms` |
| [`audit/`](../case-studies/custody-vault/v2_proven_core/audit/audit.ao) | Recursive `Ref[AuditEntry]` Merkle chain, `RefInv_AuditEntry` predicate, `chain_len` ghost spec, explicit `unfold`/`fold`, `sink` transfer | 5 | 185 | `status=proven` (`builtin=5`, `viper=14`, `unknown=0`) | `18.10ms` |
| [`policy/`](../case-studies/custody-vault/v2_proven_core/policy/policy.ao) | `TransferPolicy` Liskov behavioral subtyping (`RetailPolicy`, `InstitutionalPolicy`), contracted closure `apply_fee_rule`, pure risk kernels (`--export-smt2` / `--export-lean --verify-lean`) | 8 | 254 | `status=proven` (`builtin=11`, `viper=18`, `unknown=0`) | `5.51ms` |
| [`vault/`](../case-studies/custody-vault/v2_proven_core/vault/vault.ao) | `Mutex[VaultReserve]` floor/ceiling lock invariant, `Chan[i64]` positive-order invariant, `@secret` `TenantSecrets` (`ed25519_sign`, `sha256_hex`, `declassify`) | 9 | 298 | `status=proven` (`builtin=5`, `viper=20`, `unknown=0`) | `17.28ms` |
| [`gateway/main.ao`](../case-studies/custody-vault/v2_proven_core/gateway/main.ao) | `--strict-caps` (`OS` → `IO`) orchestrator compiled with `--viper --viper-opt` | — | — | `total_elided=63` (`bounds=26/34`, `overflow=17/23`, `divmod=2/3`, `invariants=12/12`, `struct_rules=6/6`) | — |

All 4 domain packages cross-verify on **both** zero-Docker native Silicon and native Carbon/Boogie (`viper_backend=silicon+carbon`) with **`overflow=true vacuity=true strict_ai=true unknown=0`** (28 functions, 1,045 lines of Viper IVL, zero `--viper-fn` filtering).

---

## 3. Six Red-Team Attacks Rejected Statically Before Execution

[`verify.sh`](../case-studies/custody-vault/verify.sh) feeds six realistic AI bugs and prompt-injection attacks in [`v1_attacks/`](../case-studies/custody-vault/v1_attacks/) into `aionc`:

| # | Attack Scenario | File | Static Rejection |
| :---: | :--- | :--- | :--- |
| 1 | Runtime payout branches on a `ghost` audit flag | [`v1_attack1_ghost_branch.ao`](../case-studies/custody-vault/v1_attacks/v1_attack1_ghost_branch.ao) | `E306_GHOST_INTERFERENCE`: ghost variable `"audit_flag"` cannot be used in non-ghost `if` condition |
| 2 | Prompt-injected telemetry prints `@secret signing_seed` via `IO.println` | [`v1_attack2_secret_exfil.ao`](../case-studies/custody-vault/v1_attacks/v1_attack2_secret_exfil.ao) | `E109_SECRET_FLOW_LEAK`: `@secret` value cannot flow into capability sink `IO.println` |
| 3 | Rogue `SkimPolicy` implements `TransferPolicy.fee` by charging `amount + 1` | [`v1_attack3_policy_liskov_bypass.ao`](../case-studies/custody-vault/v1_attacks/v1_attack3_policy_liskov_bypass.ao) | `E311_VIPER_FAILED`: `__iface_refines_TransferPolicy_SkimPolicy_fee` (`res0 <= _p0 might not hold`) |
| 4 | Unchecked withdrawal inside `with mut r := m` drops `VaultReserve.liquid` below `floor` | [`v1_attack4_mutex_overdraft.ao`](../case-studies/custody-vault/v1_attacks/v1_attack4_mutex_overdraft.ao) | `E311_VIPER_FAILED`: `overdraft_reserve` (`Assertion __aion_inv_VaultReserve(r) might not hold`) |
| 5 | Negative order `-50` injected into invariant-guarded `Chan[i64]` queue | [`v1_attack5_chan_poison_order.ao`](../case-studies/custody-vault/v1_attacks/v1_attack5_chan_poison_order.ao) | `E311_VIPER_FAILED`: `poison_order_queue` (`Assertion -50 > 0 might not hold`) |
| 6 | Hidden mint bug credits `balances[to]` without debiting `balances[from]` | [`v1_attack6_hidden_mint.ao`](../case-studies/custody-vault/v1_attacks/v1_attack6_hidden_mint.ao) | `E311_VIPER_FAILED`: `hidden_mint_transfer` (`pfn_seq_sum(balances_out, |balances_out|) == pfn_seq_sum(balances_in, |balances_in|)`) |

---

## 4. Measured End-to-End Verification Highlights

Every claim below is directly asserted on every run of `bash case-studies/custody-vault/verify.sh` (Apple Silicon `darwin/arm64`, zero-Docker native Silicon + Carbon/Boogie + Lean 4):

### 4.1 Live Houdini Loop-Invariant Synthesis (`aionc prove-assist`)
Stripping all loop invariants from `ledger.count_funded_accounts` and running `aionc prove-assist --fn count_funded_accounts --json`:
- **Before:** `verified_before = false`
- **Synthesized invariants:** `['i <= n', 'count <= i']`
- **After:** `verified_after = true`

### 4.2 Transitive Supply-Chain Proofs & Ed25519 Offline Verification
- `aionc mod verify --viper gateway/main.ao` transitively proves all 4 imported packages live in Silicon (`audit`, `ledger`, `policy`, `vault` — 28 functions total).
- Each package is then independently cross-verified on **both** Silicon and Carbon/Boogie (`--viper-backend both`, zero Docker) and signed with `aionc cert keygen` + `--sign-cert`:
  - Offline verification (`aionc verify-cert --viper --offline --pubkey`) runs in **5.51ms–18.10ms** end-to-end CLI wall time (zero JVM or Z3 invocation).
  - `aionc mod verify --offline --pubkey` verifies all 4 transitive dependencies offline.
  - Both wrong public keys (`E306_CERT_SIGNATURE_INVALID`) and tampered certificate fields are rejected fail-closed.

### 4.3 Solver-Independent Proof Export (`--export-smt2` + `--export-lean --verify-lean`)
Exporting [`policy/`](../case-studies/custody-vault/v2_proven_core/policy/policy.ao) produces:
- **4 self-contained SMT-LIB2 files** (`InstitutionalPolicy.fee.smt2`, `RetailPolicy.fee.smt2`, `clamp_withdrawal.smt2`, `net_after_fee.smt2`), all verified **`unsat`** directly by standalone stock `z3` (zero JVM, zero Viper).
- **Real zero-`sorry` Lean 4 proofs** (`CustodyPolicy.lean`, zero Mathlib) with executable `def`s (`InstitutionalPolicy_fee`, `clamp_withdrawal`, `net_after_fee`), `omega`/`decide` proofs, `#print axioms` audit (`[propext, Classical.choice, Quot.sound]`, zero `sorryAx`), and companion manifest (`CustodyPolicy.lean-manifest.json`: **3 `proved_no_sorry`**, 5 interface/closure/nonlinear functions transparently marked `skipped` and verified by Viper Silicon+Carbon), independently accepted by the live Lean 4 kernel via `--verify-lean`.

### 4.4 Zero-Byte Ghost C11 Erasure
Compiling `ledger.apply_transfer` **with** `seq_sum`, `lemma_sum_update`, `ghost var before/after_debit`, and `ghost { ... }` blocks vs. **without** them produces **byte-for-byte identical C11 output (`122,370 bytes == 122,370 bytes`)** with **0 ghost identifiers** in the generated C.

### 4.5 `--viper-opt` Check Elision, ASan/UBSan Parity & Zero Perceus Leaks
Building `gateway/main.ao` with `--strict-caps --viper --viper-opt --report-elided`:
- **Elided checks:** `bounds=26/34 overflow=17/23 divmod=2/3 invariants=12/12 struct_rules=6/6 (total_elided=63)`
- **Deterministic output** (identical across `--viper-opt`, `--no-proof-opt`, and `ASan+UBSan`):
  ```text
  CUSTODY_VAULT_OK settled=3 conserved=1 supply=220000 funded=4 reserve=499140 head_seq=3 head_amt=4950 fees=140 sig_len=128 fp_len=64 tag=421
  ```
- **Unit tests (`aionc test --strict-caps`):** all 4 packages (`ledger`, `audit`, `policy`, `vault`) pass with **`0 leaks`** enforced at process exit.
