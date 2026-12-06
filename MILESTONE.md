# Active Milestone: M35 — Aion Runtime Upgrade 2 (Threads/Channels/Mutexes/Timers, Atomic RC, `tcp_connect`, Binary Disk IO) + Production `tm2` Storage & Wire

**Status:** DONE (115/115, 0 leaks, 91941 ms)
**Do not modify this file during an autoresearch run.**

## Goal
Upgrade Aion's native zero-GC runtime for production multi-node networking & durable disk persistence, and build the production `tm2` Storage & Wire layer (`amino_wire`, `crypto_tm2`, `wal_db`, `iavl_store`) in pure certified Aion verified against upstream Go `tm2` golden vectors:
1. **Aion Runtime Upgrade 2 (`src/`):**
   - **Thread-safe Atomic Perceus RC:** C11 `<stdatomic.h>` `_Atomic int64_t` refcounts & `aion_live_allocs` for race-free cross-thread sharing with `0` leaks.
   - **POSIX Concurrency & Timers (`src/runtime_threads.go`):** `thread_spawn(fn func() i64) i64`, `thread_join(tid i64) i64`, `mutex_new`/`mutex_lock`/`mutex_unlock`/`mutex_free`, bounded RC-safe string channels (`chan_new`/`chan_send_str`/`chan_recv_str`/`chan_close`/`chan_free`), monotonic `time_ms()` & `sleep_ms(ms)`.
   - **Outbound TCP (`src/runtime_net.go`):** `tcp_connect(host str, port i64) i64` & `tcp_set_timeout(fd i64, ms i64) i64`.
   - **Binary Random-Access Disk IO (`src/runtime_sys.go`):** `file_open`/`file_pread`/`file_pwrite`/`file_fsync`/`file_size`/`file_close`.
2. **Production `packages/tm2` Storage & Wire (Certified `"proven"`):**
   - `packages/tm2/amino_wire.ao`: Exact Tendermint2 Amino disfix prefix (`NameToDisfix` -> `1624de64` for `tendermint/PubKeyEd25519`) + canonical binary wire encoding/decoding.
   - `packages/tm2/crypto_tm2.ao`: `tmhash.SumTruncated` 20-byte addresses, PR #6504 small-order Ed25519 pubkey rejection, strict RFC 8032 verification.
   - `packages/tm2/wal_db.ao`: Checksummed binary Write-Ahead Log (`WalDB`) with `pwrite`/`pread`/`fsync` + crash-safe truncated-tail recovery.
   - `packages/tm2/iavl_store.ao`: Multi-version persistent Merkle `IavlStore` backed by certified `std/avl` + `WalDB`, historical `LoadVersion`, Merkle inclusion proofs, and cold restart recovery recovering bit-identical root hashes.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 112 M1–M34 gates remain green.
3. **M35 gates (`PASSED == TOTAL`, `TOTAL >= 115`):**
   - **Gate 113:** `eval/tests/pass_65_runtime_threads_io.ao` builds and passes `eval/ref_m35.py runtime` (4 POSIX threads + mutex + channel + live TCP client/server loopback + binary `pread`/`pwrite`/`fsync`, `0` Perceus RC leaks).
   - **Gate 114:** Certified `packages/tm2` (pinned to `$CRYPTO_CERT`, `$BINARY_CERT`, `$AVL_CERT`) emits `"proven"` cert and passes `verify-cert`.
   - **Gate 115:** `eval/tests/pass_66_tm2_storage_wire.ao` builds and passes `eval/ref_m35.py tm2_wire` (upstream Go `tm2` Amino `1624de64` golden vector, `tmhash` 20B address, PR #6504 small-order key rejection, WAL `fsync` + crash-tail recovery, multi-version `IavlStore` cold restart recovering bit-identical Merkle root + inclusion proof, `0` Perceus RC leaks).
4. Full evaluation completes in `<= 360000 ms` (`COMPILE_MS <= 360000`).
