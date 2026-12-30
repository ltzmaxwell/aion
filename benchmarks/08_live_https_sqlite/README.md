# Benchmark 08: Live HTTPS (TLS 1.3) + On-Disk SQLite3 Server (Aion vs Go)

An apples-to-apples live network + storage benchmark comparing Aion's `case-studies/verified-ledger-service/server/main.ao` (`std/https` OpenSSL + `std/sqlite` `OpenInDir`) against a parity Go server (`go_server/main.go`, `net/http` `crypto/tls` + cgo `libsqlite3`).

## Methodology & Parity Disclosures

- **Alternating repeated runs:** Median and `(min–max)` spread across **5 alternating runs** (`aion, go`, `go, aion`, ...), with fresh temp directories per run and parallel TLS 1.3 keep-alive warmup across all 4 client workers before timed reads begin.
- **SQLite parity & sync disclosure:**
  - Both servers link the system `libsqlite3` (`3.51.0` on the reference machine below), use a single `Mutex`-serialized connection, prepare statements per query, run `BEGIN IMMEDIATE` + idempotency-key conflict checks + `COMMIT`, and enforce `PRAGMA temp_store=MEMORY; PRAGMA foreign_keys=ON; PRAGMA journal_mode=DELETE;`.
  - Aion's Dir-confined `"aion_dir"` VFS uses `PRAGMA synchronous=FULL`, calls macOS `fcntl(fd, F_FULLFSYNC)` on every file and parent-directory sync, and syncs the parent directory on journal creation and `xDelete`.
  - Go sets `PRAGMA synchronous=EXTRA; PRAGMA fullfsync=ON;` (which requests parent-dir sync after journal delete and full fsync). Despite `PRAGMA fullfsync=ON`, Go completes durable commits in ~3.1 ms/tx vs Aion's ~16.3 ms/tx on macOS APFS, indicating Apple's system `libsqlite3` issues fewer or lighter disk flush barriers per commit than Aion's explicit `F_FULLFSYNC` calls on every file + directory sync.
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
| Build: cold cache | **10,861 ms** (`--dev`) / 13,919 ms (rel) | 12,888 ms (`go build`) | Aion `--dev` cold 1.19× faster; release 1.08× slower |
| Build: warm unchanged | 4,900 ms (`--dev`) | **275 ms** (`go build`) | **Go is 17.8× faster** |
| Build: warm 1-line edit | 5,124 ms (`--dev`) | **2,486 ms** (`go build`) | **Go is 2.06× faster** |
| Audit (`total_supply`, `integrity`) | `11000000, ok` | `11000000, ok` | Exact supply conservation + integrity verified (0 errors) |

## Honest Analysis (Wins & Losses)

- **Where Aion wins:**
  1. **Memory footprint (`9.05 MiB` vs `21.38 MiB`):** 2.36× lower kernel Peak RSS with tight 0.14 MiB spread across all 5 runs and 0 Perceus RC leaks at `SIGTERM` exit.
  2. **Executable size (`482.9 KB` vs `8.7 MiB`):** 18.4× smaller binary (linking Homebrew `openssl@3` and system `libsqlite3` instead of bundling a GC runtime + TLS stack).
  3. **Formally proven domain core:** `case-studies/verified-ledger-service/core/` is statically proven by Viper Silicon (supply conservation, bounds, overflow freedom, `nopanic` C ABI exports).
- **Where Aion matches Go:**
  1. **Sustained TLS 1.3 + SQLite read QPS (`6,167` vs `6,088 req/s`):** Effectively tied across 5 alternating 10,000-request runs once `MaxKeepaliveReq` is raised from 100 to 100,000 so keep-alive TLS connections are not torn down every 100 requests.
- **Where Go wins clearly today:**
  1. **macOS ACID write throughput (`323.3` vs `61.4 req/s`, 5.27× faster):** Aion's `aion_dir` VFS calls `fcntl(fd, F_FULLFSYNC)` on every file sync and parent-directory sync (~5 syncs per rollback-journal commit ≈ 16.3 ms/tx), whereas Go's cgo `libsqlite3` finishes in ~3.1 ms/tx even with `PRAGMA synchronous=EXTRA; PRAGMA fullfsync=ON;`.
  2. **Warm & incremental builds (`275 ms` unchanged / `2.49 s` 1-line edit vs `4.90 s` / `5.12 s`):** Go caches compiled package archives and skips unchanged builds in 275 ms, whereas `aionc --dev` currently re-emits and links multi-package stdlib graphs on every invocation (17.8× slower unchanged, 2.06× slower on a 1-line edit).

## Reproduce

```bash
# Quick smoke parity check (~6s)
python3 benchmarks/08_live_https_sqlite/run_bench.py --smoke

# Full 5-run alternating benchmark (pass --data-dir /path/on/real/disk on Linux to avoid tmpfs)
python3 benchmarks/08_live_https_sqlite/run_bench.py --runs 5 --reads 10000 --writes 200 --concurrency 4
```
