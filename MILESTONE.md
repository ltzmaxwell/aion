# Active Milestone: M37 — Phase 8 North Star Finale: Full Production `aion.land` (`auth`/`bank`/`vm` SDK + `aionkey` CLI + `gnovm` + `tm2` + `aionweb`)

**Status:** DONE (120/120, 0 leaks, 92573 ms, v0.5.0)
**Do not modify this file during an autoresearch run.**

## Goal
Unify our pure-Aion `packages/gnovm` (#6344 + #6495 + #6580) and `packages/tm2` (Amino + PR #6504 Ed25519 + crash-safe WAL + Merkle IAVL + 4-validator BFT2 Consensus + JSON-RPC) into the complete production **`aion.land`** blockchain & smart-contract platform (`packages/aionland/` + `apps/aionkey/`):
1. **Certified `packages/aionland/sdk.ao`:**
   - **Auth Keeper:** Strict Ed25519 verification, Bech32 `aion1...` addresses, sequential replay protection, `uaion` gas fee collection.
   - **Bank Keeper:** Persistent Merkle `IavlStore` `uaion` balances, atomic `MsgSend`.
   - **VM Keeper:** Full `MsgAddPackage`, `MsgCall`, `MsgRun` executing real `p/*` & `r/*` Gno packages inside `packages/gnovm` with `#6580` `0.10` static checks, gas metering, atomic rollback, and on-chain source storage.
   - **Amino Wire + 4-Validator BFT2 Block Commit + `aionweb`:** Binary Amino tx codec, `+2/3` Ed25519 BFT2 commits, live `Render()` Markdown & `$source` viewer, Merkle inclusion proofs.
2. **Pure-Aion `apps/aionkey/main.ao` CLI Wallet:** Key derivation (`aion1...` + TM2 20B address + Amino prefix `1624de64`) and Amino transaction signing/verification (`0` leaks).
3. **End-to-End Production `aion.land` Test (`eval/tests/pass_68_aionland_prod.ao`):** Deploys & calls `p/nt/counter`, `r/sys/users`, `r/demo/boards`, rejects malicious `#6580` Law B1 realm, runs `MsgRun`, verifies live `aionweb` Markdown & `$source`, commits 4-validator BFT2 block, and verifies Merkle proof (`0` leaks).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 117 M1–M36 gates remain green.
3. **M37 gates (`PASSED == TOTAL`, `TOTAL >= 120`):**
   - **Gate 118:** Certified `packages/aionland` emits `"proven"` cert pinned to `crypto`/`binary`/`avl`/`tm2`/`gnovm` and passes `verify-cert`.
   - **Gate 119:** `apps/aionkey/main.ao` builds and passes `eval/ref_m37.py aionkey` (`0` Perceus RC leaks).
   - **Gate 120:** `eval/tests/pass_68_aionland_prod.ao` builds and passes `eval/ref_m37.py aionland_prod` (`0` Perceus RC leaks).
4. Full evaluation completes in `<= 400000 ms` (`COMPILE_MS <= 400000`).
