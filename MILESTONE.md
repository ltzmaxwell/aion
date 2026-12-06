# Active Milestone: M30 — Full `aion.land` Mirror (`tm2` + `aionvm` + `aionweb`), 40-Lesson "Aion by Example" & Phase 7 Release (`v0.4.0`)

**Status:** DONE
**Do not modify this file during an autoresearch run.**

## Goal
Deliver the complete Phase 7 North Star:
1. **Full `aion.land` Mirror (`apps/aion-land/node.ao`):**
   - Unifies certified `std/http`, `std/encoding`, `std/crypto`, `std/avl`, `packages/tm2`, and `packages/aionvm`.
   - Pre-deploys genesis realms (`r/demo/bank`, `r/demo/boards`) in `aionvm` on Block 1.
   - Serves `GET /`, `GET /r/<pkg>` (live `aionvm` `Render(path)`), `POST /tx/deploy` (Ed25519-signed dynamic realm deployment), `POST /tx/call` (Ed25519-signed gas-metered realm execution), `GET /proof?key=...` (cryptographic Merkle AVL inclusion proof), and `GET /blocks` (full BFT2 chain verification).
   - Persists signed transactions to an append-only log and replays across restarts to recover the bit-identical Merkle AVL `app_hash` and BFT2 `block_hash` with `0` Perceus RC leaks.
2. **40-Lesson Categorized "Aion by Example" (`examples/` + `docs/`):**
   - Expand from 36 → **40 live-verified lessons** by adding `std/crypto` (Ed25519 + Bech32), `std/binary` (Varint/Amino), `std/avl` (Merkle AVL proofs), and `packages/tm2` + `packages/aionvm` (signed BFT2 + dynamic realm VM).
3. **Updated Documentation (`SYNTAX.md`, `HOW_IT_WORKS.md`) & `NORTH_STAR_REACHED`.**

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 98 M1–M29 gates remain green.
3. **M30 gates (`PASSED == TOTAL`, `TOTAL >= 100`):**
   - **Gate 99:** `apps/aion-land/node.ao` builds against all 6 certified deps (`http`, `encoding`, `crypto`, `avl`, `tm2`, `aionvm`), deploys a brand-new dynamic realm `/r/user/vault` via Ed25519-signed `POST /tx/deploy`, executes signed `POST /tx/call` transactions, rejects tampered signatures, serves live `/r/user/vault` `Render`, verifies a cryptographic Merkle AVL inclusion proof via `GET /proof`, restarts in a fresh process replaying the tx log to the bit-identical `app_hash` & `block_hash` (`chain_valid == 1`), with `0` Perceus RC leaks (`eval/ref_m30.py full_node`).
   - **Gate 100:** `python3 scripts/build_by_example.py` builds and live-verifies `>= 40` lessons in `examples/` + categorized `docs/index.html` with `0` RC leaks (`eval/ref_m30.py examples_40`).
4. Full evaluation completes in `<= 260000 ms` (`COMPILE_MS <= 260000`).
