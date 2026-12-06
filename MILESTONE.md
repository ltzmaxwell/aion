# Active Milestone: M44 — Phase 9 Finale: Native Proof-Carrying Gno Smart Contracts (`gnoprove.ao`) & Full `aion.land` BFT2 Integration

**Status:** DONE (140/140, `v0.6.0`, 0 leaks, 141612 ms, 640/1,111 upstream Clean, 449 gnovm proven obligations, 557 chain-stack proven obligations)
**Do not modify this file during an autoresearch run.**

## Goal
Embed a meta-verified Linear + Interval Theorem Prover (`packages/gnovm/gnoprove.ao`) directly inside Aion's pure zero-GC GnoVM so proof-carrying Gno smart contracts (`// @requires`, `// @ensures`, plus `aionc emit-gno`'s `// @ requires` / `// @ ensures`) are verified at `MsgAddPackage` deploy time on `aion.land` with SHA-256 certificates pinned into the Merkle `IavlStore` and committed by a 4-validator `packages/tm2` BFT2 quorum:
1. **Certified `packages/gnovm/gnoprove.ao` (`449` total proven obligations in `packages/gnovm`):**
   - 12 meta-verified soundness theorems proving interval addition/subtraction/join, relational `>=`/`>`/`<=` decision soundness, and deploy-gate rejection of unproven contracts and tampered certificates (`--min-obligations 430`).
   - Full `GnoLin` + `GnoBox` path-sensitive static verifier (`prove_gno_contract`) emitting SHA-256 `GnoProofCert` certificates with 1-byte tamper detection (`verify_gno_proof_cert`).
2. **Deploy-Time Proof Gate in `packages/aionland/sdk.ao` (`MsgAddPackage` & `aionweb`):**
   - Rejects contracts with failing `// @ensures` before deployment (`gnoprove failed`), pins proven certificates at `vm/cert/<pkgpath>` in Merkle `IavlStore`, and renders `<footer data-gnoprove-cert="...">` badges in `aionweb`.
3. **End-to-End 4-Validator BFT2 Verification (`eval/tests/pass_74_gnovm_m44_gnoprove.ao`):**
   - Deploys verified `gno.land/r/demo/pvault`, rejects buggy `gno.land/r/demo/badvault`, runs live `MsgCall Withdraw(30) -> 70`, commits with 4-validator Ed25519 BFT2 quorum, verifies cryptographic Merkle inclusion proof of `vm/cert/gno.land/r/demo/pvault`, with `0` Perceus RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 138 M1–M43 gates remain green.
3. **M44 gates (`PASSED == TOTAL`, `TOTAL >= 140`):**
   - **Gate 139:** `packages/gnovm` passes `verify-cert --min-obligations 430` + `eval/ref_m44.py cert`.
   - **Gate 140:** `eval/tests/pass_74_gnovm_m44_gnoprove.ao` executes cleanly with `0` leaks and matches `eval/ref_m44.py m44`.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
