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
| **Default (`AION_SINGLE_THREADED`)** | **10.55 ms** | **758.3M RC pairs/s** | `0` |
| `--atomic-rc` (forced C11 atomics) | 35.44 ms | 225.7M RC pairs/s | `0` |
| **Measured Speedup** | **3.36x** | — | `0` |

*(Concurrent programs calling `thread_spawn`/`chan_new`/`mutex_new`/`waitgroup_new` automatically retain full C11 `__atomic_*` RC.)*

## 2. End-to-End Compiler, Stdlib & GnoVM Throughput

| Benchmark | Measured | Notes |
| :--- | ---: | :--- |
| Rebuild `aionc` from Go source (`make aionc`) | `213 ms` | Zero external Go dependencies |
| `aionc test src/stdlib/...` (8 certified packages) | `5.82 s` | Compiles, proves, runs & verifies `0` leaks |
| Full 4,480-file GnoVM upstream ledger (`./bin/gnovm`, 8 workers) | `24.06 s` | `186 files/s`, SHA-256 verified, `0` leaks |

## 3. Per-Package Proof & Check Latency (`aionc check --emit-cert`)

| Package | Check + Prove Time | Obligations | SMT-LIB2 Queries |
| :--- | ---: | ---: | ---: |
| `std/strings` | 12.7 ms | 10/10 | 8 |
| `std/strconv` | 3.6 ms | 17/17 | 11 |
| `std/fmt` | 3.4 ms | 13/13 | 10 |
| `std/sort` | 3.6 ms | 11/11 | 8 |
| `std/bigint` | 3.9 ms | 11/11 | 12 |
| `std/hex` | 3.3 ms | 5/5 | 7 |
| `std/base64` | 3.4 ms | 12/12 | 12 |
| `std/time` | 3.2 ms | 8/8 | 9 |
| `std/binary` | 3.2 ms | 12/12 | 2 |
| `std/crypto` | 3.4 ms | 4/4 | 0 |
| `std/avl` | 3.3 ms | 2/2 | 4 |
| `packages/gnovm` | 231.7 ms | 500/500 | 379 |
| `packages/tm2` | 19.6 ms | 49/49 | 19 |
| `packages/aionland` | 81.9 ms | 45/45 | 15 |
