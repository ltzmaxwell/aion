# Case Study 3: Formally Verified Protocol Cores (BFT Consensus, Constant-Product AMM DEX & Persistent Merkle AVL)

> **Reproduce every claim in one command:**
> ```bash
> make build
> bash case-studies/protocol-core/verify.sh
> ```
> All verified packages, 6 red-team protocol exploits, unit tests, and the 8-stage verification harness live in [`case-studies/protocol-core/`](../case-studies/protocol-core/).

---

## 1. Beyond Memory Safety: Proving Deep Functional Correctness of Real Protocols

In [Case Study 1 (`clearing-engine`)](CASE_STUDY_AI_CLEARING.md) and [Case Study 2 (`custody-vault`)](CASE_STUDY_CUSTODY_VAULT.md), Aion proved linear clearing arithmetic, multi-account supply conservation, recursive audit chains, Liskov subtyping, concurrency invariants, and `@secret` non-interference.

Case Study 3 pushes Aion Prove onto **three real-world protocol cores** where memory safety alone is nowhere near enough — bugs like a 1-wei rounding error, a weakened quorum threshold, or a swapped tree-rotation pointer pass typechecking and sanitizers yet cause catastrophic consensus forks or total fund drain:

1. **Tendermint2 / HotStuff BFT Consensus Safety (`bft/`):**
   - Inductive **Accountable Safety Quorum Intersection** (`lemma_quorum_intersection`): if two supermajority vote sets (`3 * qa > 2 * N`, `3 * qb > 2 * N`) commit conflicting blocks over validator weights `powers`, their overlap strictly exceeds `N/3`, guaranteeing at least one honest validator in `va ∩ vb` under `3 * byz < N`.
   - **Equivocation Freedom & Polka Locking (`ConsensusState`):** monotonic `(last_signed_height, last_signed_round, last_signed_step)` watermark (`sign_vote`), supermajority lock/commit guards (`lock_on_polka`, `commit_block`), and strict height monotonicity.
   - **8/8 pure state-machine theorems independently verified ZERO-`sorry` in the real Lean 4 kernel** (`--export-lean --verify-lean`), plus **4/4** standalone stock `z3` `unsat` SMT-LIB2 VCs.
2. **Uniswap v2 Constant-Product AMM DEX Engine (`dex/`):**
   - **Nonlinear Constant-Product Monotonicity (`k' >= k`):** `swap_x_for_y`, `swap_y_for_x`, and multi-swap `execute_swap_batch` statically prove `pool.reserve_x * pool.reserve_y >= old(pool.reserve_x) * old(pool.reserve_y)` and **zero-drain** (`0 <= out < old(reserve)`).
   - **LP Mint/Burn Non-Dilution & Global Share Conservation:** `add_liquidity` and `remove_liquidity` prove exact proportionality bounds, minimum-liquidity protection (`total_shares >= 1000`), and global supply conservation `pool.total_shares == seq_sum(shares, len(shares))` via inductive `lemma_sum_update`.
   - **3/3** standalone stock `z3` `unsat` VCs (`quote_swap_x_for_y`, `swap_x_for_y`, `swap_y_for_x`) + **1/1** Lean 4 zero-`sorry` theorem (`new_pool`).
3. **Functionally-Verified Persistent Merkle AVL Tree (`merkle/`):**
   - Mirrors Tendermint2 IAVL / `gno.land/p/nt/avl` on immutable persistent `Ref[AvlNode]` trees with **0-byte erased `@pure ghost func` specs and inductive lemmas** proving ALL FOUR invariants across **all 4 AVL rotations (LL, LR, RR, RL)** and recursive insertion (`avl_set`):
     - **True AVL Balance:** `|avl_height(left) - avl_height(right)| <= 1` and exact stored `n.height == avl_height(n)` / `n.size == avl_size(n)` at every node.
     - **True Strict BST Ordering:** `avl_bst(n)` under total lexicographic string order (`str_cmp`), proved via inductive transitivity lemmas (`lemma_all_lt_trans`, `lemma_all_gt_trans`).
     - **True Cryptographic Merkle Root Integrity:** `avl_merkle_ok(n)` ensuring every node's `hash == sha256_hex("avl|" + sha256_hex(k) + "|" + sha256_hex(v) + "|" + avl_hash(left) + "|" + avl_hash(right))`.
     - **Exact Dictionary Semantics & Termination:** `avl_set` guarantees `avl_has_key(res, k) && avl_val_of(res, k) == v`, `avl_get` proves `result.found == avl_has_key(n, k)` and `result.val == avl_val_of(n, k)`, and every recursive operation proves termination (`decreases avl_height(n)`).

---

## 2. Multi-Package Architecture (`case-studies/protocol-core/v2_proven_core/`)

Governed by [`aion.mod`](../case-studies/protocol-core/v2_proven_core/aion.mod) (`caps strict`, `certs auto`), all three protocol cores cross-verify on **both** zero-Docker native Silicon and native Carbon/Boogie (`viper_backend=silicon+carbon`) with **`overflow=true vacuity=true strict_ai=true unknown=0`** (70 functions, 344 Viper obligations, 3,022 lines of Viper IVL, zero `--viper-fn` filtering):

| Package | Deep Functional Properties Proved | Functions | Viper Lines | Dual-Backend Verdict (`silicon+carbon`) | Independent Solvers (`z3` / Lean 4) |
| :--- | :--- | :---: | :---: | :--- | :--- |
| [`bft/`](../case-studies/protocol-core/v2_proven_core/bft/bft.ao) | Accountable Safety quorum intersection (`3*overlap > N`), Polka lock & commit safety, monotonic signing watermark | 15 | 626 | `status=proven` (`builtin=27`, `z3=3`, `viper=63`, `unknown=0`) | `4/4` stock `z3 unsat` + **`8/8` Lean 4 (`0 sorry`)** |
| [`dex/`](../case-studies/protocol-core/v2_proven_core/dex/dex.ao) | Nonlinear `k' >= k`, zero-drain swaps, batch monotonicity, LP non-dilution & global `total_shares == seq_sum(shares)` | 14 | 800 | `status=proven` (`builtin=39`, `z3=9`, `viper=63`, `unknown=0`) | `3/3` stock `z3 unsat` + **`1/1` Lean 4 (`0 sorry`)** |
| [`merkle/`](../case-studies/protocol-core/v2_proven_core/merkle/merkle.ao) | Persistent `Ref[AvlNode]` LL/LR/RR/RL balance, strict BST, recursive SHA-256 Merkle root, exact dictionary semantics, inclusion proofs | 41 | 1,596 | `status=proven` (`builtin=2`, `z3=0`, `viper=218`, `unknown=0`) | Dual-backend `silicon+carbon` + 0-byte ghost C11 erasure |
| [`node/main.ao`](../case-studies/protocol-core/v2_proven_core/node/main.ao) | `--strict-caps` (`OS` → `IO`) deterministic block node executing BFT commit → AMM swaps/LP → persistent Merkle AVL snapshots & proofs | — | — | `total_elided=104` (`bounds=40/60`, `overflow=38/129`, `divmod=6/6`, `invariants=10/18`, `struct_rules=10/21`) | ASan + UBSan exact parity, 0 Perceus leaks |

---

## 3. Six Realistic Protocol Exploits Rejected Statically

[`verify.sh`](../case-studies/protocol-core/verify.sh) feeds six real-world DeFi/consensus/data-structure exploits in [`v1_attacks/`](../case-studies/protocol-core/v1_attacks/) into `aionc check --strict-caps` (attacks 3, 5 and 6 with `--viper`):

| # | Real-World Exploit Class | File | Static Rejection & Measured Counterexample |
| :---: | :--- | :--- | :--- |
| 1 | **AMM Ceil-Division Rounding Drain** (`(num + den - 1) / den`) | [`v1_attack1_amm_rounding_drain.ao`](../case-studies/protocol-core/v1_attacks/v1_attack1_amm_rounding_drain.ao) | `E302_POSTCONDITION_UNPROVEN` without `--viper` (`reserve_x * reserve_y >= old(reserve_x) * old(reserve_y)`) — counterexample: `reserve_x=2, reserve_y=13, fee_bps=1000, dx=1`; running it pays out 5 and the product falls from 26 to 24 |
| 2 | **AMM Fee / Reserve Skim Bypass** (skimming 10% of `dx` while paying full-`dx` quote) | [`v1_attack2_amm_fee_bypass.ao`](../case-studies/protocol-core/v1_attacks/v1_attack2_amm_fee_bypass.ao) | `E302_POSTCONDITION_UNPROVEN` without `--viper` (same promise) — counterexample: `reserve_x=9999900, reserve_y=10000000, fee_bps=0, dx=100`; running it pays out 100 and the product falls from 99999000000000 to 99998900001000 |
| 3 | **BFT Equivocation / Double-Signing** (`s >= last_signed_step` instead of `>`) | [`v1_attack3_bft_double_sign.ao`](../case-studies/protocol-core/v1_attacks/v1_attack3_bft_double_sign.ao) | `E311_VIPER_FAILED` (`pfn_vote_strictly_newer`) — counterexample: `h=19266, r=999999, s=2` |
| 4 | **Weak BFT Quorum Threshold** (`> 1/2` majority instead of `> 2/3` supermajority) | [`v1_attack4_bft_weak_quorum.ao`](../case-studies/protocol-core/v1_attacks/v1_attack4_bft_weak_quorum.ao) | `E302_POSTCONDITION_UNPROVEN` — synthesized split: `total=7, byz_bound=2, qa=5, qb=4` (overlap `2 <= byz`) |
| 5 | **Miswired Persistent AVL Rotation** (swapping `t1` and `t2` in LL rotation) | [`v1_attack5_avl_bad_rotation.ao`](../case-studies/protocol-core/v1_attacks/v1_attack5_avl_bad_rotation.ao) | `E311_VIPER_FAILED` — `Postcondition of broken_rotate_ll might not hold: avl_balanced(result)` |
| 6 | **Hidden LP Share Inflation** (`shares[lp_idx] += minted + 100`) | [`v1_attack6_lp_inflation_mint.ao`](../case-studies/protocol-core/v1_attacks/v1_attack6_lp_inflation_mint.ao) | `E311_VIPER_FAILED` (`pfn_seq_sum`) — counterexample: `dx=2, dy=2, lp_idx=8456, minted=2` |

---

## 4. Eight-Stage Automated Verification Evidence (`verify.sh`)

Measured end-to-end on macOS ARM64 (zero Docker, native Silicon + native ARM64 Boogie/Carbon + stock Z3 + Lean 4.37.0):

| Stage | Verification Gate | Measured Outcome |
| :---: | :--- | :--- |
| **1/8** | `aionc fmt --check` | PASS (all `v2_proven_core/` and `v1_attacks/` canonically formatted) |
| **2/8** | 6 Red-Team Protocol Exploits | **6/6 statically rejected** (1 Tier-1 SMT + 5 Tier-2 Viper Silicon with concrete counterexamples) |
| **3/8** | Live `aionc prove-assist` Houdini Synthesis (`bft/bft.ao` `total_voting_power`) | `verified_before=false → verified_after=true`, synthesized `['i <= n', 'acc >= 0', 'acc <= i * 100000000']` |
| **4/8** | Dual-Backend `silicon+carbon` + Ed25519 Signed Offline Certs + `mod verify` | `bft` (15 fns), `dex` (14 fns), `merkle` (41 fns) ALL `status=proven`, `unknown=0`, `overflow=true`, `vacuity=true`, `strict_ai=true`; offline verify PASS (`10.04ms`–`258.07ms`); wrong-key (`E306_CERT_SIGNATURE_INVALID`) & tampered-cert rejected |
| **5/8** | Independent Proof Export (`--export-smt2` + `--export-lean --verify-lean`) | **7/7** stock `z3 unsat` (`4` BFT + `3` DEX); **9/9** real Lean 4 kernel proofs (`0 sorry`: `8` BFT + `1` DEX) |
| **6/8** | Ghost & Lemma 0-Byte C11 Erasure (`merkle` persistent `Ref[AvlNode]` + `ghost` param) | **Byte-identical C11** (`125,449` bytes), `0` ghost symbols/params/lemmas in generated C |
| **7/8** | `--viper --viper-opt` vs `--no-proof-opt` + ASan/UBSan Parity (`node/main.ao`) | `total_elided=104` (`bounds=40/60`, `overflow=38/129`, `divmod=6/6`, `invariants=10/18`, `struct_rules=10/21`), exact stdout parity (`PROTOCOL_CORE_OK bft_ok=1 height=2 overlap=60 swaps=3 k_monotone=1 minted=9633 burn_x=5190 lp_conserved=1 merkle_ok=1 tree_sz=8 tree_h=4 proof_steps=3`), 0 Perceus leaks |
| **8/8** | Unit Tests (`aionc test --strict-caps`) | `bft` (`0.633s`), `dex` (`0.981s`), `merkle` (`0.564s`) — **3/3 packages PASS, 0 leaks** |

---

## 5. Reverse-Polished Compiler & Prover UX: 16 Real Frictions Discovered & Fixed

Building these three protocol cores intentionally stress-tested `aionc`'s prover pipeline end-to-end. Every friction encountered while writing real protocol proofs was fixed directly in the compiler rather than worked around:

| # | Layer | Real Friction Discovered While Proving Protocol Cores | Root-Cause Fix in `aionc` | Measured Impact |
| :---: | :--- | :--- | :--- | :--- |
| 1 | Tier-1 (`src/prover.go`) | False `E308` on `bft.ao` (`tally_votes`) when functions relied on quantified/Tier-2 `requires` | Added `fnHasTier2Pre()` so Tier-1 defers unproven invariants/postconditions to `tier2_pending` instead of hard-failing before `--viper` | Zero false Tier-1 rejections on quantified protocols |
| 2 | Tier-1 (`src/prover.go`) | False `E302` on `bft.ao` (`sign_vote`) after un-linearizable negated compound branch guard `!(A \|\| B \|\| C)` | Added `pathIncomplete` / `retPath.incomplete` tracking so Tier-1 never fabricates spurious counterexamples when a branch guard was dropped | Preserves full Tier-1 proving power while eliminating bogus `E302` |
| 3 | Tier-1 (`src/prover.go`) | False `E302` on `dex.ao` (`quote_swap_x_for_y`) because Tier-1 ignored parameter struct invariants (`Pool`), while blindly assuming them in `requiresState` would break `--proof-opt` soundness | Validated Tier-1 counterexamples against struct parameter invariants via `structParamInvEnv()` in `requiresHold()` and deferred unproven obligations via `fnHasTier2Pre()`, keeping `requiresState()` strictly runtime-checked. Struct rules are now tested at run time ([SPEC §7.1](../SPEC.md)), so `requiresState()` assumes the parts that run | Zero false Tier-1 `E302` on `Pool`/`ConsensusState` AND `TestBlindW3_ViperOptImplicitPreconditionsAndPostcondOverflow` 100% sound |
| 4 | Viper Emitter (`src/viper_emit.go`) | `undeclared field` error on `ensures result.height == 1` for returned value structs (`bft.ao`) | Extended `inferSpecExprType` for `result`, `r0..rN`, `old(...)`, call return types, `*StrLitExpr`, and `str + str` | Struct-return postconditions work naturally without workarounds |
| 5 | Viper Emitter (`src/viper_emit.go`) | `found incompatible type Seq[Int], expected Perm` on `ensures result == sha256_hex("avl\|" + k + ...)` | Skipped `inI64(a + b)` overflow check on `str + str` in `emitSpecOverflowChecks` and lowered spec `str + str` cleanly | Cryptographic preimage specs (`sha256_hex("a\|" + b)`) verify directly |
| 6 | Viper Emitter (`src/viper_emit.go`) | `insufficient.permission` on nested persistent `Ref[T]` spec reads like `avl_height(left.left)` | Added `specPersistentRefChain` + `wrapPersistentUnfolding` for nested persistent field chains in specs | Natural `left.left` / `right.right` rotation preconditions |
| 7 | Viper Emitter (`src/viper_emit.go`) | Spurious `requires inI64(\|s\|)` failures on `node_hash` string helpers | Refined `fnParamNeedsLenBoundVisited` to exclude `sha256_hex`/`str_eq`/`str_cmp`/`str_concat` and non-`len` contracts | Eliminates boilerplate `len(s)` preconditions on hash/string specs |
| 8 | Viper Termination (`src/viper_emit.go`, `viper_types.go`, `viper_builtins.go`) | `Method/Function might not terminate` on recursive persistent AVL functions & prelude helpers | Added `import <decreases/predicate_instance.vpr>`, `decreases RefInv_T(n)` on persistent `pfn_*`, empty `decreases` on non-recursive helpers/builtins/string literals, and fixed `buildViperVacuityProbe` for empty `decreases` | Full termination + vacuity verification on Silicon & Carbon |
| 9 | Viper Heap (`src/viper_heap.go`, `viper_emit.go`) | Exponential Silicon path-forking on `n != null ==> acc(RefInv_AvlNode(n), wildcard)` | Switched to null-safe persistent predicates (`predicate RefInv_T(r) { r != null ==> (...) }`) + unfold-once wildcard + `fold RefInv_T(null)` | `make_balanced_node`: **`8.97s → 0.56s`** (**16× speedup**) |
| 10 | Viper Arithmetic (`src/viper_types.go`, `viper_runner.go`, `viper_daemon.go`) | Z3 hung >60s on nonlinear AMM `k' >= k` due to eager 4-branch `ite` `aionDiv` body and Silicon's legacy `smt.arith.solver=2` | Replaced `aionDiv` with categorical sign-guarded single-product `domain AionArith` axioms and passed `smt.arith.solver=6` to Silicon & Carbon | Entire 14-fn AMM DEX: **`>60s hang → 1.51s`** (**40×+ speedup**) |
| 11 | Viper String Order (`src/viper_types.go`) | `strLtTrans` failed to fire in `lemma_all_lt_trans` because `strLt` was a heap function (`$Snap`/`%limited` trigger mismatch) | Moved `strLt` into pure `domain AionStrOrder` with clean single/pair E-matching triggers | BST transitivity lemmas verify in **`0.12s–0.16s`** |
| 12 | Viper String Concat (`src/viper_types.go`, `viper_emit.go`, `viper_builtins.go`) | 11 nested `Seq_append` (`++`) calls in `avl_merkle_ok` caused 38,000+ Z3 `Seq_append_index1/2` instantiations per heap check | Added `domain AionStrCat` (`strCat` with forward-only `{ strCat(a,b)[i] }` trigger) and interned `len >= 2` string literals into `__aion_str_%d()` | Broke infinite Z3 hang on `balance_left` / `rotate_lr` |
| 13 | Viper Runner (`src/viper_runner.go`, `viper_daemon.go`) | `--exhaleMode 1` caused 3.8× backtracking overhead on wildcard trees; Carbon `maxBatch=4` re-verified transitive callees 6–10× single-threaded | Switched Silicon to `--exhaleMode 2` (on-demand) + 4 parallel workers; Carbon to `/vcsCores:4 /proverOpt:O:smt.arith.solver=6` + `maxBatch=48` for native Boogie + deduplicated vacuity in `both` mode | `merkle/` dual-backend `silicon+carbon`: **`>150s timeout → 51.0s`** |
| 14 | Lean 4 Exporter (`src/viper_export.go`) | Lean 4 failed or timed out on composed BFT state-machine transitions (`sign_vote`, `commit_block`) | Unfolded prior pure helper `def`s in `dsimp only [...] at *`, replaced greedy `constructor` with `apply And.intro`, ran `split` before `And.intro`, added atomic `(simp_all <;> omega)` | BFT Lean 4 kernel proofs: **8/8 theorems verified `0 sorry`** |
| 15 | Diagnostics & Auto-Certs (`src/viper_sourcemap.go`, `src/pkg.go`, `src/main.go`) | Raw Viper identifiers in error hints; `aionc build --viper` in `certs auto` modules failed with stale Tier-1 `"partial"` dep certs | Added `prettifyViperExpr` (`res0 → result`, `get_T_Pool_... → pool.field`, `pfn_... → ...`), auto-discharged Tier-2 deps via `autoProveDepsWithCacheEx`, and added `--no-viper-daemon` to `aionc mod verify` | Readable Aion-level diagnostics + one-command `aionc build --viper` |
| 16 | `prove-assist` (`src/viper_synth.go`) | Houdini loop-invariant synthesis stalled when user loops already carried a ghost invariant (`acc == power_sum(powers, i)`) before candidate index bounds | Prepended candidate bounds ahead of existing user invariants in both Houdini evaluation and `applyProveAssistToSource` patching | `prove-assist` on `bft/bft.ao`: `verified_before=false → verified_after=true` |

---

## 6. Honest Proof Boundaries

In keeping with Aion's Radical Honesty charter:
- **Cryptographic primitives (`sha256_hex`)** are modeled as deterministic, pure, length-64-preserving uninterpreted functions in Viper (`__aion_sha256_hex`); collision resistance and preimage hardness are cryptographic assumptions, not proved inside SMT.
- **Liveness & Network Asynchrony** (e.g., GST eventual delivery in Tendermint2/HotStuff) are outside single-transition safety proofs; `bft/` proves **Accountable Safety** (no conflicting commits without >1/3 Byzantine equivocation) and **equivocation-free local signing**.
- **Bounded integer domains** (`reserve <= 10^7`, `voting_power <= 10^8`, `avl_height <= 10^5`, `avl_size <= 10^8`) are explicit, enforced `requires`/struct invariants ensuring 100% static overflow freedom on 64-bit `i64` arithmetic.
- **Lean 4 coverage** intentionally targets the pure linear/integer-arithmetic fragment (`8/8` pure BFT kernels + `1/1` pure DEX constructor with `0 sorry`); nonlinear division, heap separation logic (`Ref[AvlNode]`), and quantified slice loops are cross-verified by **two independent Viper verifiers (Silicon + Carbon/Boogie)** with `overflow=true vacuity=true strict_ai=true`.
