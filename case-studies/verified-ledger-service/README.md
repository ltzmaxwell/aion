# Case Study: Verified Ledger Service (HTTPS + On-Disk SQLite + Viper-Proven Core)

This case study demonstrates Aion's end-to-end production architecture: a **formally verified, capability-free domain core** embedded in both a **multi-threaded TLS 1.3 HTTPS + on-disk ACID SQLite service** and an **embeddable C ABI shared library** callable from Python (`ctypes`) or C.

## Architecture & Honest Verification Boundary

| Layer | Directory | Verification & Security Guarantees |
| :--- | :--- | :--- |
| **Proven Core** | `core/` | Pure Aion (`0` capabilities, `0` `extern "C"`). **Formally proven by built-in prover + Viper Silicon** (`aionc audit --viper --strict-caps core/`): total-supply conservation (`NewSrc + NewDst + NewTreasury == src + dst + treasury`), non-negative & upper-bound safety, overflow freedom, termination (`always_ends`), and `nopanic` on all 6 `export "C"` entrypoints. Includes a Bearer token check written without content-dependent early exit (bounds/overflow proven; timing is not formally proven and length mismatch returns early). |
| **Service Shell** | `server/` | `--strict-caps` (`caps strict` in `aion.mod`). Multi-threaded TLS 1.3 server (`std/https` via OpenSSL 3) + capability-isolated on-disk ACID SQLite (`std/sqlite` `OpenInDir` via `aion_dir` VFS with `F_OFD_SETLK` + `PRAGMA synchronous=FULL`). Multi-statement transactions serialized with `Mutex[sqlite.DB]`. Idempotency keys prevent double-spend on retries. Clean `SIGTERM` shutdown with 0 Perceus RC leaks. |

> **Honest boundary:** Viper formally proves **`core/` only**. OpenSSL 3 (`std/tls/sys` / `std/https`), SQLite3 (`std/sqlite`), and the `server/` HTTP/JSON glue are trusted native/runtime components verified by integration, `SIGKILL` crash-durability, soak, and ASan/TSan tests (`src/verified_ledger_service_test.go`), not by Viper. `aionc audit` reports both native runtimes transparently.

## Endpoints

- `GET /health` — unauthenticated health probe (`{"status":"ok"}`)
- `POST /accounts` — create account (`Authorization: Bearer <token>`, `{"name":"alice","balance":1000}`)
- `GET /accounts/:name` — fetch account balance
- `POST /transfer` — atomic idempotent transfer (`{"idempotency_key":"tx-1","from":"alice","to":"bob","amount":250,"fee_bps":100}`)
- `GET /audit` — total supply, transfer count, and `PRAGMA integrity_check`

## Quick Verification

```bash
# 1. Formally verify & audit the capability-free core (built-in + Viper Silicon)
aionc audit --viper --strict-caps case-studies/verified-ledger-service/core
aionc test --asan case-studies/verified-ledger-service/core
aionc test --tsan case-studies/verified-ledger-service/core

# 2. Export core as a C shared library callable from Python/C/Go/Rust
aionc build --buildmode=c-shared -o /tmp/libledger_core.so case-studies/verified-ledger-service/core

# 3. Build the strict-caps HTTPS + SQLite server
aionc build --strict-caps -o /tmp/ledger-server case-studies/verified-ledger-service/server/main.ao

# 4. Run full end-to-end integration, SIGKILL durability, SIGTERM shutdown, soak, ASan/TSan & ctypes tests
go test -C src -v -run TestVerifiedLedgerService .
```
