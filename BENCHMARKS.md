# Aion Benchmarks (`v0.8.0-dev`)

All numbers below were measured live on this host with **0 Perceus RC leaks** verified at process exit.

## Environment

- **OS / Arch:** `Darwin 25.6.0 (arm64)`
- **C11 Backend:** `Apple clang version 21.0.0 (clang-2100.1.1.101)` (`-O2 -std=c11`)
- **Compiler Host:** `go version go1.26.5 darwin/arm64`

## 1. Perceus RC Specialization (M49): Non-Atomic Single-Threaded vs Atomic

Workload: `8,000,000` iterations copying and dropping a heap-allocated `Ref[Box]` and an owned `str` field (median of 5 runs, `aion_live_allocs == 0` verified):

| Mode | Median Runtime | Throughput | Perceus Leaks |
| :--- | ---: | ---: | ---: |
| **Default (`AION_SINGLE_THREADED`)** | **12.45 ms** | **642.5M RC pairs/s** | `0` |
| `--atomic-rc` (forced C11 atomics) | 50.51 ms | 158.4M RC pairs/s | `0` |
| **Measured Speedup** | **4.06x** | — | `0` |

*(Concurrent programs calling `thread_spawn`/`chan_new`/`mutex_new`/`waitgroup_new` automatically retain full C11 `__atomic_*` RC.)*

## 2. End-to-End Compiler, Stdlib & GnoVM Throughput

| Benchmark | Measured | Notes |
| :--- | ---: | :--- |
| Rebuild `aionc` from Go source (`make aionc`) | `1240 ms` | Zero external Go dependencies |
| `aionc test src/stdlib/...` (8 certified packages) | `31.56 s` | Compiles, proves, runs & verifies `0` leaks |
| Full 4,480-file GnoVM upstream ledger (`./bin/gnovm`, 8 workers) | `28.24 s` | `159 files/s`, SHA-256 verified, `0` leaks |

## 3. Per-Package Proof & Check Latency (`aionc check --emit-cert`)

| Package | Check + Prove Time | Obligations | SMT-LIB2 Queries |
| :--- | ---: | ---: | ---: |
| `std/strings` | 5.6 ms | 18/18 | 18 |
| `std/strconv` | 5.2 ms | 19/19 | 19 |
| `std/fmt` | 5.4 ms | 16/16 | 10 |
| `std/sort` | 4.6 ms | 11/11 | 8 |
| `std/bigint` | 5.5 ms | 11/11 | 12 |
| `std/hex` | 6.3 ms | 5/5 | 7 |
| `std/base64` | 7.7 ms | 12/12 | 12 |
| `std/time` | 6.0 ms | 18/18 | 27 |
| `std/binary` | 5.2 ms | 12/12 | 2 |
| `std/crypto` | 8.4 ms | 20/20 | 16 |
| `std/avl` | 5.3 ms | 2/2 | 4 |
| `packages/gnovm` | 351.5 ms | 758/758 | 1259 |
| `packages/tm2` | 12.1 ms | 49/49 | 19 |
| `packages/aionland` | 145.8 ms | 47/47 | 15 |
