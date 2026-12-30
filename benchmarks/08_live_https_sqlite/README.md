# Benchmark 08: Live HTTPS (TLS 1.3) + On-Disk SQLite3 Server (Aion vs Go)

An apples-to-apples live server benchmark comparing Aion's `case-studies/verified-ledger-service/server/main.ao` (`std/https` OpenSSL 3 + `std/sqlite` `OpenInDir`) against a parity Go server (`go_server/main.go`, `net/http` `crypto/tls` + cgo `libsqlite3`).

## Parity Checklist

Both servers run the **exact same**:
- Endpoints & JSON schemas (`GET /accounts/:name`, `POST /transfer` with idempotency-key conflict detection, `GET /audit`, Bearer auth)
- System `libsqlite3` shared library with identical schema and pragmas (`PRAGMA temp_store=MEMORY`, `PRAGMA foreign_keys=ON`, `PRAGMA synchronous=FULL`, `PRAGMA journal_mode=DELETE`)
- Single `Mutex`-serialized SQLite connection (fair concurrency serialization across 4 HTTP keep-alive client workers)
- TLS 1.3 with identical freshly generated ECDSA P-256 certificate + CA verification and HTTP/1.1 keep-alive pooling
- Compiled Go TLS 1.3 load generator (`bench_client.go`) verifying exact supply conservation (`total_supply == 11000000`) and `PRAGMA integrity_check == ok` at the end of every run

> **Note on Rust:** Rust (`hyper` + `rustls`/`openssl` + `rusqlite`) is omitted from this self-contained benchmark harness to avoid network crate downloads during offline or CI execution.

## Measured Results (Darwin arm64, Apple Silicon, Go 1.26.5)

Command: `python3 benchmarks/08_live_https_sqlite/run_bench.py --reads 1200 --writes 200 --concurrency 4`

| Metric | Aion (`std/https` + `std/sqlite` `OpenInDir`) | Go (`net/http` + cgo `libsqlite3`) | Notes |
| :--- | ---: | ---: | :--- |
| **Read-heavy QPS** (`GET /accounts/alice`) | **10,943 req/s** | 25,383 req/s | Go is 2.3× faster (see root-cause analysis below) |
| **Read latency** (p50 / p95 / p99) | **0.31 / 0.50 / 2.39 ms** | 0.13 / 0.25 / 0.62 ms | Zero-GC steady latency; 0 errors |
| **Write-heavy QPS** (`POST /transfer`, ACID) | **61.5 req/s** | 444.7 req/s | macOS `F_FULLFSYNC` (~4.8 ms/flush) vs Apple `libsqlite3` `F_BARRIERFSYNC` (~0.46 ms/flush) |
| **Write latency** (p50 / p95 / p99) | **64.04 / 69.89 / 80.98 ms** | 7.40 / 16.83 / 19.04 ms | 4 concurrent writers queued behind 3–4 `F_FULLFSYNC` barriers/tx |
| **Peak RSS** | **8.89 MiB** | 19.75 MiB | **Aion uses 2.2× less RAM** |
| **Binary size** | **482.9 KB** | 8,905.4 KB | **Aion binary is 18.4× smaller** |
| **Dev cold / warm build** (`--dev`) | **12.25 s / 6.45 s** | 3.95 s (`go build`) | Go builds 1.6× faster than Aion warm `--dev` |
| **Release build** | **5.68 s** | 3.95 s | Go builds 1.4× faster |
| **Audit** (`total_supply`, `integrity`) | `11000000, ok` | `11000000, ok` | Exact supply conservation + integrity verified |

## Honest Root-Cause Analysis (Wins & Losses)

- **Where Aion wins:**
  1. **Memory footprint (`8.89 MiB` vs `19.75 MiB`):** Deterministic Perceus RC with zero GC heap overhead and 0 leaks verified at `SIGTERM` exit.
  2. **Binary size (`482.9 KB` vs `8.9 MiB`):** Thin C11 binary linking system OpenSSL 3 and `libsqlite3` without a bundled Go runtime.
  3. **Formally proven domain core:** `case-studies/verified-ledger-service/core/` is statically proven by Viper Silicon (total supply conservation, bounds, overflow freedom, `nopanic` C ABI exports) — a guarantee neither Go nor standard SQLite services provide at compile time.
- **Where Aion currently loses (and why):**
  1. **macOS ACID write throughput (`61.5` vs `444.7 req/s`):** Aion's `aion_dir` VFS calls macOS `fcntl(fd, F_FULLFSYNC)` unconditionally on every file and directory sync (~4.77 ms/op on Apple Silicon APFS × 3–4 barriers per rollback-journal commit ≈ 16 ms/tx). Apple's system `libsqlite3` defaults to `F_BARRIERFSYNC` (~0.46 ms/op — 10× faster, weaker power-loss guarantee). On Linux, both use standard `fsync(2)`.
  2. **Read-heavy HTTPS QPS (`10.9k` vs `25.4k req/s`):** `std/https` (`ServeConcurrentTLS`) currently copies bytes through OpenSSL `BIO_s_mem`, dispatches requests across a worker channel, allocates fresh header maps per request, and `server/main.ao` prepares/finalizes a fresh `sqlite3_stmt` per query rather than caching prepared statements.
  3. **Warm `--dev` rebuild latency (`6.45 s` vs `3.95 s`):** Separate-build caching currently re-emits and links C units across multi-package stdlib graphs (`std/https`, `std/http`, `std/sqlite`, `std/encoding/json`), leaving room for finer-grained object caching.

## Reproduce

```bash
# Quick smoke parity check (~5s)
python3 benchmarks/08_live_https_sqlite/run_bench.py --smoke

# Full benchmark run
python3 benchmarks/08_live_https_sqlite/run_bench.py --reads 1200 --writes 200 --concurrency 4
```
