# Aion Benchmarks (`v0.8.x-dev`)

All numbers below were measured live on this host with **0 Perceus RC leaks** verified at process exit.

## Environment

- **OS / Arch:** `Darwin 25.6.0 (arm64)`
- **C11 Backend:** `Apple clang` (`-O2 -std=c11 -ffp-contract=off`)
- **Compiler Host:** `go` (`darwin/arm64`)

## 1. Perceus RC Specialization: Non-Atomic Single-Threaded vs Atomic

Workload: `8,000,000` iterations copying and dropping a heap-allocated `Ref[Box]` and an owned `str` field (median of 5 runs, `aion_live_allocs == 0` verified):

| Mode | Median Runtime | Throughput | Perceus Leaks |
| :--- | ---: | ---: | ---: |
| **Default (`AION_SINGLE_THREADED`)** | **12.45 ms** | **642.5M RC pairs/s** | `0` |
| `--atomic-rc` (forced C11 atomics) | 50.51 ms | 158.4M RC pairs/s | `0` |
| **Measured Speedup** | **4.06x** | — | `0` |

*(Concurrent programs calling `thread_spawn`/`chan_new`/`mutex_new`/`waitgroup_new` automatically retain full C11 `__atomic_*` RC.)*

## 2. Compiler & Stdlib Build/Test Latency

| Benchmark | Measured | Notes |
| :--- | ---: | :--- |
| Rebuild `aionc` from Go source (`make -C src build`) | `~220 ms` (warm) | Zero external Go dependencies |
| `aionc test src/stdlib/...` (48 stdlib test suites) | `~55 s` | Compiles, proves, runs & verifies `0` leaks |

## 3. Per-Package Proof & Check Latency (`aionc check --report --emit-cert`)

Measured warm on standalone `src/stdlib/*` packages (`z3_status=missing`, built-in `aion-lia-smt-v2` prover only):

| Package | Check + Prove Time | Proven Obligations |
| :--- | ---: | ---: |
| `std/strings` | 4.2 ms | 18/18 |
| `std/strconv` | 10.6 ms | 19/19 |
| `std/fmt` | 7.7 ms | 16/16 |
| `std/sort` | 5.2 ms | 11/11 |
| `std/bigint` | 8.5 ms | 16/16 |
| `std/hex` | 4.0 ms | 5/5 |
| `std/base64` | 4.8 ms | 12/12 |
| `std/time` | 6.1 ms | 21/21 |
| `std/binary` | 3.9 ms | 12/12 |
| `std/crypto` | 19.3 ms | 23/23 |
| `std/avl` | 4.4 ms | 2/2 |
