# Aion Benchmarks (`v0.7.0`)

All numbers below were measured live on this host with **0 Perceus RC leaks** verified at process exit.

## Environment

- **OS / Arch:** `Darwin 25.6.0 (arm64)`
- **C11 Backend:** `Apple clang version 21.0.0 (clang-2100.1.1.101)` (`-O2 -std=c11`)
- **Compiler Host:** `go version go1.26.5 darwin/arm64`

## 1. Perceus RC Specialization (M49): Non-Atomic Single-Threaded vs Atomic

Workload: `8,000,000` iterations copying and dropping a heap-allocated `Ref[Box]` and an owned `str` field (median of 5 runs, `aion_live_allocs == 0` verified):

| Mode | Median Runtime | Throughput | Perceus Leaks |
| :--- | ---: | ---: | ---: |
| **Default (`AION_SINGLE_THREADED`)** | **13.01 ms** | **615.1M RC pairs/s** | `0` |
| `--atomic-rc` (forced C11 atomics) | 35.28 ms | 226.8M RC pairs/s | `0` |
| **Measured Speedup** | **2.71x** | — | `0` |

*(Concurrent programs calling `thread_spawn`/`chan_new`/`mutex_new`/`waitgroup_new` automatically retain full C11 `__atomic_*` RC.)*

## 2. End-to-End Compiler, Stdlib & GnoVM Throughput

| Benchmark | Measured | Notes |
| :--- | ---: | :--- |
| Rebuild `aionc` from Go source (`make aionc`) | `193 ms` | Zero external Go dependencies |
| `aionc test src/stdlib/...` (8 certified packages) | `4.37 s` | Compiles, proves, runs & verifies `0` leaks |
| Full 2,284-file GnoVM upstream ledger (`./bin/gnovm`, 8 workers) | `4.08 s` | `560 files/s`, SHA-256 verified, `0` leaks |

## 3. Per-Package Proof & Check Latency (`aionc check --emit-cert`)

| Package | Check + Prove Time | Obligations | SMT-LIB2 Queries |
| :--- | ---: | ---: | ---: |
| `std/strings` | 3.3 ms | 10/10 | 8 |
| `std/strconv` | 3.0 ms | 17/17 | 11 |
| `std/fmt` | 2.9 ms | 11/11 | 8 |
| `std/sort` | 2.8 ms | 11/11 | 8 |
| `std/bigint` | 2.9 ms | 11/11 | 12 |
| `std/hex` | 2.7 ms | 5/5 | 7 |
| `std/base64` | 2.8 ms | 12/12 | 12 |
| `std/time` | 2.6 ms | 8/8 | 9 |
| `std/binary` | 3.0 ms | 12/12 | 2 |
| `std/crypto` | 2.9 ms | 4/4 | 0 |
| `std/avl` | 2.9 ms | 2/2 | 4 |
| `packages/gnovm` | 41.1 ms | 447/447 | 319 |
| `packages/tm2` | 6.9 ms | 49/49 | 19 |
| `packages/aionland` | 17.0 ms | 45/45 | 15 |
