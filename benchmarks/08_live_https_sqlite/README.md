# Benchmark 08: Live HTTPS (TLS 1.3) + On-Disk SQLite3 Server (Aion vs Go)

An apples-to-apples live network + storage benchmark comparing Aion's `case-studies/verified-ledger-service/server/main.ao` (`std/https` OpenSSL + `std/sqlite` `OpenInDir`) against a parity Go server (`go_server/main.go`, `net/http` `crypto/tls` + cgo `libsqlite3`).

## Methodology & Parity Disclosures

- **Alternating repeated runs:** Median and `(min–max)` spread across **5 alternating runs** (`aion, go`, `go, aion`, ...), with fresh temp directories per run and parallel TLS 1.3 keep-alive warmup across all 4 client workers before timed reads begin.
- **SQLite parity & sync disclosure:**
  - Both servers link the system `libsqlite3` (`3.51.0` on the reference machine below), use a single `Mutex`-serialized connection, prepare statements per query, run `BEGIN IMMEDIATE` + idempotency-key conflict checks + `COMMIT`, and enforce matching `PRAGMA temp_store=MEMORY; PRAGMA foreign_keys=ON; PRAGMA journal_mode=<DELETE|WAL>; PRAGMA synchronous=<FULL|NORMAL>;`.
  - Aion's Dir-confined `"aion_dir"` VFS calls macOS `fcntl(fd, F_FULLFSYNC)` on every file and parent-directory sync (`device_chars == 0`, i.e., `psow=0`), and syncs the parent directory on journal/WAL creation and `xDelete`.
  - The current `--sqlite-mode` harness opens Go via `SQLITE_OPEN_URI` with `?psow=0` and `PRAGMA fullfsync=ON; PRAGMA synchronous=FULL` (or `NORMAL` in `wal-normal`), verifying identical live PRAGMAs on every run. *(The earlier 5-run `delete-full` baseline table below was collected when Go set `PRAGMA synchronous=EXTRA; PRAGMA fullfsync=ON;`.)* Even with `PRAGMA fullfsync=ON`, Go completes synced commits ~4× faster than Aion on macOS APFS, likely because Apple's system `libsqlite3` `unix` VFS issues fewer or lighter disk flush barriers per sync than Aion's explicit `F_FULLFSYNC` calls (not syscall-traced; therefore write numbers reflect differing macOS VFS flush behavior rather than identical hardware barriers).
- **Keep-alive parity:** Aion sets `MaxKeepaliveReq = 100000` (profiling showed the default 100-req limit caused TLS reconnect handshakes every 100 requests during 10k-req reads); Go has no per-connection request cap.
- **Memory & build measurements:**
  - Peak RSS is measured via OS kernel `os.wait4` (`ru_maxrss`), not polling `ps`.
  - Build times use isolated fresh caches (`AION_CACHE_DIR` for Aion, `GOCACHE` for Go) measuring cold, warm unchanged, and warm 1-line-edit rebuilds on temp copies of each server.
  - Binary size excludes dynamically linked shared libraries (both link system `libsqlite3`; Aion also links system OpenSSL, whereas Go statically bundles `crypto/tls` and the Go runtime).
- **Note on Rust:** Rust (`hyper` + `rustls`/`openssl` + `rusqlite`) is omitted to keep this benchmark harness 100% self-contained without network crate downloads.

## Measured Results (Darwin arm64, Apple Silicon, Go 1.26.5)

Environment: `go1.26.5 darwin/arm64` · `fs=apfs`
Loaded libraries (via `otool -L` + symbol query):
- **Aion:** `sqlite 3.51.0` (`/usr/lib/libsqlite3.dylib`) · `OpenSSL 3.6.3` (`/opt/homebrew/opt/openssl@3/lib/libcrypto.3.dylib`)
- **Go:** `sqlite 3.51.0` (`/usr/lib/libsqlite3.dylib`) · Go stdlib `crypto/tls`

Command: `python3 benchmarks/08_live_https_sqlite/run_bench.py --runs 5 --reads 10000 --writes 200 --concurrency 4`

| Metric | Aion (`std/https` + `std/sqlite` `OpenInDir`) | Go (`net/http` + cgo `libsqlite3`) | Comparison |
| :--- | ---: | ---: | :--- |
| Read-heavy QPS (median, min–max) | **6,167.2** (4,598–6,718) req/s | 6,087.7 (4,726–7,544) req/s | ~Tied (1.01×; overlapping spread) |
| Read latency p50 / p95 / p99 (median) | 0.33 / **2.19** / 5.17 ms | **0.25** / 2.74 / **5.05** ms | Go 1.3× lower p50; similar p95/p99 |
| Write-heavy QPS (median, min–max) | 61.4 (60.9–61.9) req/s | **323.3** (280.4–388.8) req/s | **Go is 5.27× faster** |
| Write latency p50 / p95 / p99 (median) | 64.04 / 71.01 / 72.70 ms | **11.78 / 19.05 / 23.73** ms | **Go is 5.4× lower p50** |
| Peak RSS (`wait4 ru_maxrss`, median) | **9.05** (9.00–9.14) MiB | 21.38 (20.86–21.75) MiB | **Aion uses 2.36× less RAM** (0 leaks on `SIGTERM`) |
| Binary size (excl. shared libs) | **482.9 KB** | 8,905.4 KB | **Aion executable is 18.4× smaller** (links system OpenSSL + `libsqlite3`) |
| Build (single-sample): cold cache | 8,530 ms (`--dev`) / 10,260 ms (rel) | **8,000 ms** (`go build`) | Comparable cold build (`--dev` 1.07× slower; release 1.28× slower) |
| Build (single-sample): warm unchanged | **60 ms** (`--dev`) | 131 ms (`go build`) | **Aion is ~2× faster** (fail-closed loader-manifest binary cache; range `60–125 ms` vs `131–275 ms`) |
| Build (single-sample): warm 1-line edit | 3,860 ms (`--dev`) | **1,700 ms** (`go build`) | **Go is ~2.3× faster** |
| Audit (`total_supply`, `integrity`) | `11000000, ok` | `11000000, ok` | Exact supply conservation + integrity verified (0 errors) |

## Honest Analysis (Wins & Losses)

- **Where Aion wins:**
  1. **Memory footprint (`9.05 MiB` vs `21.38 MiB`):** 2.36× lower kernel Peak RSS with tight 0.14 MiB spread across all 5 runs and 0 Perceus RC leaks at `SIGTERM` exit.
  2. **Executable size (`482.9 KB` vs `8.7 MiB`):** 18.4× smaller binary (linking Homebrew `openssl@3` and system `libsqlite3` instead of bundling a GC runtime + TLS stack).
  3. **Formally proven domain core:** `case-studies/verified-ledger-service/core/` is statically proven by Viper Silicon (supply conservation, bounds, overflow freedom, `nopanic` C ABI exports).
- **Where Aion matches Go:**
  1. **Sustained TLS 1.3 + SQLite read QPS (`6,167` vs `6,088 req/s`):** Effectively tied across 5 alternating 10,000-request runs once `MaxKeepaliveReq` is raised from 100 to 100,000 so keep-alive TLS connections are not torn down every 100 requests.
- **Where Go wins clearly today:**
  1. **macOS synced write throughput (`323.3` vs `61.4 req/s` in `delete-full` baseline, `1,004.5` vs `248.1 req/s` in `wal-full`):** Aion's `aion_dir` VFS calls explicit `fcntl(fd, F_FULLFSYNC)` on every file sync and parent-directory sync, whereas Go's cgo `libsqlite3` completes synced commits ~4–5× faster even with `PRAGMA fullfsync=ON` (likely lighter disk-flush barriers in Apple's default `unix` VFS; not syscall-traced).
  2. **1-line edit incremental builds (`1.7–2.5 s` vs `3.9–5.1 s`):** Aion's fail-closed loader-manifest `--dev` cache makes unchanged rebuilds **~2× faster than `go build`** (`60–125 ms` vs `131–275 ms`), while Go remains ~2.3× faster on 1-line edits because `aionc --dev` re-checks the multi-package frontend before reusing cached `std/*.o` archives.

## Exclusive WAL Modes (`wal-normal` & `wal-full`, Verified Identical PRAGMAs)

Both servers accept `--sqlite-mode delete-full|wal-full|wal-normal` and print their live SQLite PRAGMAs (`SQLITE_PRAGMAS journal_mode=... locking_mode=... synchronous=... wal_autocheckpoint=...`) on startup; `run_bench.py` verifies exact parity on every run and confirms Go reports live `fullfsync=1 psow=0` (queried via `PRAGMA fullfsync` and `sqlite3_file_control(SQLITE_FCNTL_POWERSAFE_OVERWRITE)`).

**Durability note:** `wal-normal` (`synchronous=NORMAL`) is atomic and survives process crashes (`SIGKILL`), but unlike `delete-full` and `wal-full` (`synchronous=FULL`) it can lose the most recent commits on sudden OS crash or power loss.

Measured median of 3 alternating runs on Apple Silicon (`apfs`, `concurrency=4`, `wal_autocheckpoint=1000`, crossing multiple auto-checkpoints + timed final `TRUNCATE` checkpoint + separate batched `50` transfers/tx workload):

| Mode & Metric | Aion (`std/https` + `std/sqlite`) | Go (`net/http` + cgo `libsqlite3`) | Comparison |
| :--- | ---: | ---: | :--- |
| **`wal-normal`** (5,000 writes) Write QPS | **4,766.5** (4,223–4,947) req/s | **6,464.9** (5,195–6,750) req/s | **Aion 77.6× faster than `delete-full`** (trading per-commit power-loss durability for process-crash-safe WAL); Go 1.36× faster overall |
| **`wal-normal`** Write p50 / p95 / p99 | **0.49 / 0.97** / 12.98 ms | 0.52 / 0.98 / **2.83** ms | ~Tied on p50/p95; Aion p99 reflects `F_FULLFSYNC` on auto-checkpoints |
| **`wal-normal`** Final `TRUNCATE` checkpoint | 8.06 ms | **1.94 ms** | Explicit `F_FULLFSYNC` (Aion) vs Apple system `libsqlite3` `unix` VFS |
| **`wal-normal`** Batched writes (`100×50`) | 131,593.5 transfers/s (p50 1.35 ms) | 128,979.7 transfers/s (p50 1.53 ms) | **~Tied** (1.02× over ~38 ms of work) at **2.13× lower Peak RSS** (`10.72` vs `22.84 MiB`) |
| **`wal-full`** (1,000 writes) Write QPS | **248.1** (246.0–248.5) req/s | **1,004.5** (943.3–1,027.0) req/s | **Aion 4.0× faster than `delete-full`** (same `synchronous=FULL` durability); Go 4.05× faster |
| **`wal-full`** Write p50 / p95 / p99 | 15.99 / 19.06 / 28.12 ms | **3.49 / 8.29 / 10.81** ms | 1 `F_FULLFSYNC`/commit on Aion |
| **`wal-full`** Batched writes (`40×50`) | 12,087.0 transfers/s (p50 15.97 ms) | **64,220.8 transfers/s** (p50 **3.02 ms**) | **Go is 5.31× faster**; Aion uses **2.29× lower Peak RSS** (`9.30` vs `21.27 MiB`) |

## Reproduce

```bash
# Quick smoke parity check (~6s)
python3 benchmarks/08_live_https_sqlite/run_bench.py --smoke --sqlite-mode wal-normal

# Full 5-run alternating rollback-journal benchmark
python3 benchmarks/08_live_https_sqlite/run_bench.py --sqlite-mode delete-full --runs 5 --reads 10000 --writes 200 --concurrency 4

# Exclusive WAL benchmarks (5,000 writes + timed TRUNCATE checkpoint + batched transactions)
python3 benchmarks/08_live_https_sqlite/run_bench.py --sqlite-mode wal-normal --runs 3 --reads 5000 --writes 5000 --concurrency 4 --batches 100 --batch-size 50
python3 benchmarks/08_live_https_sqlite/run_bench.py --sqlite-mode wal-full --runs 3 --reads 5000 --writes 1000 --concurrency 4 --batches 40 --batch-size 50
```
