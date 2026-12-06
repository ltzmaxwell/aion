# Active Milestone: M28 — `std/crypto` (RFC 8032 Ed25519 + Bech32 `aion1...`), `std/binary` (Varint/Amino Codec) & `std/avl` (Persistent Merkle AVL Tree)

**Status:** DONE
**Do not modify this file during an autoresearch run.**

## Goal
Build the three cryptographic, serialization, and authenticated-storage pillars required by `packages/tm2`, `packages/aionvm`, and full `aion.land`:
1. **`src/runtime_crypto.go` + Certified `src/stdlib/crypto/` (`std/crypto`):**
   - Zero-dependency RFC 8032 Ed25519 (`ed25519_pubkey`, `ed25519_sign`, `ed25519_verify`) matching official IETF RFC 8032 test vectors bit-for-bit.
   - Pure-Aion BIP-173 Bech32 codec (`bech32_encode`, `bech32_decode`) and TM2/Gno-style `aion1...` address derivation (`pubkey_to_addr`).
   - Emits a `"proven"` certificate.
2. **Certified `src/stdlib/binary/` (`std/binary`):**
   - Pure-Aion LEB128 Uvarint, ZigZag Varint, hex codec, and Amino-style length-prefixed field encoding/decoding with round-trip verification and `"proven"` certificate.
3. **Certified `src/stdlib/avl/` (`std/avl`):**
   - Pure-Aion persistent self-balancing Merkle AVL tree built on `Ref[AvlNode]` (LL/RR/LR/RL rotations, `|balance| <= 1`, SHA-256 node hashes, multi-version structural sharing, `set`/`get`/`remove`/`keys_inorder`, cryptographic inclusion proof generation `prove` + standalone `verify_proof` rejecting tampered proofs).
   - Emits a `"proven"` certificate and executes with `0` Perceus RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 94 M1–M27 gates remain green.
3. **M28 gates (`PASSED == TOTAL`, `TOTAL >= 96`):**
   - **Gate 95:** `src/stdlib/crypto` and `src/stdlib/binary` both emit `"proven"` certs, pass `verify-cert`, and `eval/tests/pass_57_crypto_binary.ao` verifies RFC 8032 Ed25519 test vectors, tamper rejection, Bech32 `aion1...` round-trip, and Varint/Amino binary round-trip matching `eval/ref_m28.py crypto_binary` with `0` RC leaks.
   - **Gate 96:** `src/stdlib/avl` emits a `"proven"` cert, passes `verify-cert`, and `eval/tests/pass_58_merkle_avl.ao` inserts 25 keys (triggering all 4 rotation types), verifies balanced height `<= 6`, sorted traversal, multi-version structural sharing, deletion, valid Merkle inclusion proofs, and tampered-proof rejection matching `eval/ref_m28.py merkle_avl` with `0` RC leaks.
4. Full evaluation completes in `<= 200000 ms` (`COMPILE_MS <= 200000`).
