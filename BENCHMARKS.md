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
| **Default (`AION_SINGLE_THREADED`)** | **14.19 ms** | **563.9M RC pairs/s** | `0` |
| `--atomic-rc` (forced C11 atomics) | 45.64 ms | 175.3M RC pairs/s | `0` |
| **Measured Speedup** | **3.22x** | — | `0` |

*(Concurrent programs calling `thread_spawn`/`chan_new`/`mutex_new`/`waitgroup_new` automatically retain full C11 `__atomic_*` RC.)*

## 2. End-to-End Compiler, Stdlib & GnoVM Throughput

| Benchmark | Measured | Notes |
| :--- | ---: | :--- |
| Rebuild `aionc` from Go source (`make aionc`) | `448 ms` | Zero external Go dependencies |
| `aionc test src/stdlib/...` (8 certified packages) | `27.25 s` | Compiles, proves, runs & verifies `0` leaks |
| Full 4,480-file GnoVM upstream ledger (`./bin/gnovm`, 8 workers) | `35.61 s` | `126 files/s`, SHA-256 verified, `0` leaks |

## 3. Per-Package Proof & Check Latency (`aionc check --emit-cert`)

| Package | Check + Prove Time | Obligations | SMT-LIB2 Queries |
| :--- | ---: | ---: | ---: |
| `std/strings` | 6.3 ms | 18/18 | 18 |
| `std/strconv` | 6.2 ms | 19/19 | 19 |
| `std/fmt` | 6.6 ms | 13/13 | 10 |
| `std/sort` | 6.4 ms | 11/11 | 8 |
| `std/bigint` | 7.5 ms | 11/11 | 12 |
| `std/hex` | 5.9 ms | 5/5 | 7 |
| `std/base64` | 5.7 ms | 12/12 | 12 |
| `std/time` | 8.4 ms | 18/18 | 27 |
| `std/binary` | 5.9 ms | 12/12 | 2 |
| `std/crypto` | 7.8 ms | 6/6 | 2 |
| `std/avl` | 6.7 ms | 2/2 | 4 |
| `packages/gnovm` | 362.2 ms | 504/504 | 382 |
| `packages/tm2` | 15.9 ms | 49/49 | 19 |
| `packages/aionland` | 149.0 ms | 45/45 | 15 |
