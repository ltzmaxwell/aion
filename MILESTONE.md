# Active Milestone: M36 — Production `tm2` BFT2 Consensus, Mempool Gossip, P2P & JSON-RPC + Live 4-Validator Fault-Tolerant Cluster

**Status:** DONE (117/117, 0 leaks, 83979 ms)
**Do not modify this file during an autoresearch run.**

## Goal
Build the production multi-validator Tendermint2 BFT2 Consensus, Mempool Gossip, P2P wire protocol, and Tendermint JSON-RPC layer in pure certified Aion (`packages/tm2/{bft_consensus.ao,rpc_p2p.ao}`), and verify a **live 4-validator multi-threaded BFT2 cluster** that commits blocks, survives a validator kill (`f = 1` fault tolerance with `+2/3` Ed25519 quorum), restarts from disk WAL, catches up via verified block-sync to a bit-identical Merkle `app_hash`, and serves Tendermint JSON-RPC (`status`, `abci_query`, `block`) with `0` Perceus RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 115 M1–M35 gates remain green.
3. **M36 gates (`PASSED == TOTAL`, `TOTAL >= 117`):**
   - **Gate 116:** Certified `packages/tm2` (including `bft_consensus.ao` & `rpc_p2p.ao`) emits a `"proven"` certificate pinned to `$CRYPTO_CERT`, `$BINARY_CERT`, `$AVL_CERT` and passes `verify-cert`.
   - **Gate 117:** `eval/tests/pass_67_tm2_bft2_cluster.ao` builds and passes `eval/ref_m36.py bft_cluster` (4-validator multi-threaded BFT2 Propose/Prevote/Precommit +2/3 Ed25519 consensus, mempool gossip, validator kill at height 2, 3/4 quorum commits for heights 3–4, validator restart from disk WAL + verified block-sync catch-up to bit-identical Merkle `app_hash`, Tendermint JSON-RPC `status`/`abci_query`/`block`, `0` Perceus RC leaks).
4. Full evaluation completes in `<= 380000 ms` (`COMPILE_MS <= 380000`).
