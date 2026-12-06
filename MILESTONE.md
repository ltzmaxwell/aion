# Active Milestone: M38 — Formal Verification Hardening (Prover Upgrade + Non-Vacuous Certified Invariants for `gnovm`, `tm2` & `aionland`)

**Status:** DONE (124/124, 0 leaks, 90718 ms, v0.5.1)
**Do not modify this file during an autoresearch run.**

## Goal
Upgrade Aion's static prover (`aion-lia-interval-v1`) and eliminate vacuous certificates across our production blockchain & VM stack (`packages/gnovm`, `packages/tm2`, `packages/aionland`):
1. **Prover & Certifier Upgrades (`src/prover.go`, `src/checker.go`, `src/codegen_c.go`, `src/main.go`):**
   - **Multi-return `ensures` (`r0`, `r1`, `r2`)** for proving relational conservation laws on multi-value returns (e.g., `ensures r0 >= 0 && r1 >= 0 && r0 + r1 == from_bal + to_bal`).
   - **`Ref[T]` struct field tracking & `old(x.f)`** in `requires`/`ensures` for stateful VM/consensus objects.
   - **Zero-cost inline `proof_assert(cond)`** statically discharged by the prover into the SHA-256 certificate (`E301_CONTRACT_VIOLATION` if unprovable).
   - **Non-vacuous certificate audit (`aionc verify-cert --min-obligations N`)** failing with `E308_CERT_VACUOUS` if fewer than `N` real obligations are proven.
2. **Non-Vacuous Formally Verified Critical Core:**
   - **`packages/gnovm` (`>= 12` proven obligations):** Gas charging monotonicity & OOG soundness, `#6495` crossing panic-recover boundary (`panic_cross_depth > frame_cross_depth => cannot recover`), R1 uncrossed foreign realm RO policy, monotonic `next_alloc_gen` & `CrossingStamp`, heap bounds.
   - **`packages/tm2` (`>= 25` proven obligations):** BFT2 Byzantine Quorum Intersection Theorem (`3*p1 > 2*total && 3*p2 > 2*total => 3*(p1 + p2 - total) > total`), proposer index bounds, WAL frame bounds (`13 + klen + vlen + 8 <= buf_len`), IAVL version monotonicity, Amino wire bounds.
   - **`packages/aionland` (`>= 20` proven obligations):** Bank coin conservation law (`r0 + r1 == from_bal + to_bal`, `r0 >= 0`, `r1 >= 0`), fee conservation, strict sequence increment (`result == seq + 1`), Amino wire bounds.
3. **Negative Proof Gates (`fail_25`, `fail_26`, `fail_27`):** Prove the compiler statically rejects bugs that break coin conservation, quorum intersection, or crossing panic recovery boundaries!

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 120 M1–M37 gates remain green.
3. **M38 gates (`PASSED == TOTAL`, `TOTAL >= 124`):**
   - **Gate 121 (negative):** `fail_25_coin_conservation.ao` (`E302_POSTCONDITION_UNPROVEN`), `fail_26_quorum_violation.ao` (`E301_CONTRACT_VIOLATION`), `fail_27_cross_recover_violation.ao` (`E302_POSTCONDITION_UNPROVEN`).
   - **Gate 122:** `packages/gnovm` passes `verify-cert --min-obligations 12`.
   - **Gate 123:** `packages/tm2` passes `verify-cert --min-obligations 25`.
   - **Gate 124:** `packages/aionland` passes `verify-cert --min-obligations 20` AND rejects `--min-obligations 999` with `E308_CERT_VACUOUS`.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
