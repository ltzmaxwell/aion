# Active Milestone: M29 — Certified `packages/tm2` (Ed25519 Txs, BFT2 Blocks, ABCI Interface) & `packages/aionvm` (Gas-Metered Deterministic VM in Pure Aion)

**Status:** DONE
**Do not modify this file during an autoresearch run.**

## Goal
Build the core `tm2` consensus/blockchain engine and `aionvm` deterministic GnoVM-class smart-contract VM in pure Aion, pinned to certified `std/crypto` and `std/avl`:
1. **Certified `packages/tm2` (`package tm2`):**
   - Ed25519-signed transactions (`sign_tx`, `verify_tx` returning verified `aion1...` caller), nonce replay protection, mempool (`submit_tx`), structural `ABCIApp` interface (`deliver_tx`, `app_hash`), chained `BlockHeader` (`height`, `prev_hash`, `tx_root`, `app_hash`), validator Ed25519 `CommitSig`, and full chain verification (`verify_chain`).
   - Emits a `"proven"` certificate pinned to `std/crypto`.
2. **Certified `packages/aionvm` (`package aionvm`):**
   - Deterministic gas-metered lexer/parser/AST evaluator written in pure Aion.
   - Dynamically deploys realm source code (`deploy_realm`), initializes persistent `state` variables in `std/avl`, executes realm functions (`call_realm`) with `caller()`, `sget`/`sset`, `if`/`else`/`for`, arithmetic & string ops, read-only `Render(path)` (`query_render`), **atomic `O(1)` persistent AVL rollback on Out-Of-Gas**, and cryptographic Merkle AVL proofs (`prove_key` + `avl.verify_proof`).
   - Emits a `"proven"` certificate pinned to `std/avl`.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 96 M1–M28 gates remain green.
3. **M29 gates (`PASSED == TOTAL`, `TOTAL >= 98`):**
   - **Gate 97:** `packages/tm2` and `packages/aionvm` both emit `"proven"` certs (hash-pinned to `std/crypto` / `std/avl`) and pass `verify-cert`.
   - **Gate 98:** `eval/tests/pass_59_tm2_aionvm.ao` runs a full end-to-end TM2 + AionVM lifecycle: deploys a dynamic realm via Ed25519-signed tx, executes signed calls across 3 BFT2-committed blocks, rejects tampered signature & replay nonce, triggers Out-Of-Gas rollback preserving exact AVL `app_hash`, verifies `Render(path)`, verifies Merkle AVL inclusion proof, and passes `tm2.verify_chain`, matching `eval/ref_m29.py tm2_aionvm` with `0` Perceus RC leaks.
4. Full evaluation completes in `<= 220000 ms` (`COMPILE_MS <= 220000`).
