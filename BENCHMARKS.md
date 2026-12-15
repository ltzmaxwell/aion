# Aion Benchmarks (`v0.8-core`)

> **Policy:** Every number below was measured live from reproducible sources in [`benchmarks/`](benchmarks/) via [`scripts/bench_compare.py`](scripts/bench_compare.py). Every target is verified to emit the **exact same deterministic `CHECKSUM`** on every run, and every Aion binary passes both Perceus exit leak detection (`aion_live_allocs == 0`) and `clang -fsanitize=address,undefined` (`--smoke`).

## 1. Environment & Reproduction

| Component | Version / Spec |
| :--- | :--- |
| **Host Hardware** | Apple M5 (10 cores, 24 GB unified memory) |
| **OS / Arch** | `Darwin 25.6.0 (arm64)` |
| **Aion Compiler** | `aionc` clean `HEAD` (`spec v0.8-core`, C11 backend `Apple clang 21.0.0 -O2 -std=c11 -ffp-contract=off`) |
| **Go** | `go1.26.5 darwin/arm64` (`go build`) |
| **Rust** | `rustc 1.100.1 (20ddd0171 2026-11-25)` (`-C opt-level=3`, safe Rust, zero `unsafe`) |
| **C11** | `Apple clang 21.0.0` (`-O2 -std=c11 -ffp-contract=off`) |
| **Methodology** | 1 unmeasured warmup run + **5 timed runs** (median reported); cold `--no-cache` compile time; `os.wait4` `ru_maxrss` for Peak RSS. |

Reproduce locally:

```bash
make build
python3 scripts/bench_compare.py --runs 5          # Full 4-language comparison
python3 scripts/bench_compare.py --smoke           # Fast CI parity check (~15s)
```

---

## 2. Four-Way Cross-Language Comparison (`Aion` vs `Go` vs `Rust` vs `C11`)

### 2.1 `01_clearing_p99` — Financial Clearing (5M txs + batch receipts)
*Checksum verified identical across all 5 targets: `8390645670691618`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | 47.53 | 8,960 | 545.5 | **50.2** | `P50=0ms P99=1ms`; **33 checks elided** (`bounds=7/17 overflow=11/23 divmod=3/3 inv=12/12`) |
| Aion (`--no-proof-opt`) | 47.94 | 8,960 | 547.2 | 50.2 | `P50=0ms P99=1ms` |
| Go (`go1.26.5`) | 26.01 | 10,336 | 110.2 | 2,452.6 | `P50=0ms P99=0ms` |
| Rust (`-O3`, safe) | 13.41 | 1,648 | 209.7 | 445.6 | `P50=0ms P99=0ms` |
| C11 (`-O2`) | 10.34 | 1,424 | 71.4 | 32.9 | `P50=0ms P99=1ms` |

### 2.2 `02_tree_arena` — Binary Tree Heap Alloc/Drop (1.23M nodes)
*Checksum verified identical across all 5 targets: `-61834650`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | 60.68 | **6,016** | 503.5 | **50.3** | **42% lower Peak RSS than Go**; 4 checks elided (`overflow=4/4`), 0 leaks |
| Aion (`--no-proof-opt`) | 58.53 | 6,000 | 524.9 | 50.3 | 0 leaks |
| Go (`go1.26.5`) | 24.07 | 10,368 | 116.2 | 2,434.3 | Tracing GC heap spike |
| Rust (`-O3`, safe) | 28.22 | 1,728 | 119.3 | 445.0 | Deterministic `Drop` |
| C11 (`-O2`) | 26.54 | 1,488 | 59.8 | 32.9 | Manual `malloc`/`free` |

### 2.3 `03_http_parse` — HTTP/1.1 Header & Length Parser (500k requests)
*Checksum verified identical across all 5 targets: `634081000000`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | **50.19** | 5,664 | 510.0 | **49.9** | **1.20× faster than `--no-proof-opt`**; **32 checks elided** (`bounds=6/7 overflow=12/18 inv=14/14`) |
| Aion (`--no-proof-opt`) | 60.26 | 5,680 | 529.1 | 49.9 | Full runtime bounds/overflow checks |
| Go (`go1.26.5`) | 46.94 | 4,016 | 107.3 | 2,434.3 | Within 7% of Aion |
| Rust (`-O3`, safe) | 38.21 | 1,568 | 120.6 | 444.6 | — |
| C11 (`-O2`) | 38.75 | 1,360 | 62.4 | 32.7 | — |

### 2.4 `04_compute_checked` — Checked Bounds/Math Hot Loop (163.84M iterations)
*Checksum verified identical across all 5 targets: `62674158384`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | **69.72** | 5,680 | 625.3 | **49.9** | **1.71× faster than `--no-proof-opt`**; **19 checks elided** (`bounds=4/4 overflow=7/8 inv=8/8`) |
| Aion (`--no-proof-opt`) | 119.53 | 5,712 | 501.3 | 49.9 | Runtime bounds + checked overflow in hot loop |
| Go (`go1.26.5`) | 67.31 | 4,032 | 120.9 | 2,434.2 | Scalar loop (~tied with Aion `--proof-opt`) |
| Rust (`-O3`, safe) | 13.24 | 1,552 | 127.0 | 444.7 | LLVM NEON SIMD auto-vectorized |
| C11 (`-O2`) | 12.34 | 1,328 | 59.3 | 32.8 | Clang NEON SIMD auto-vectorized |

### 2.5 `05_json_map` — Deterministic Sorted-Map JSON Serialization (12k rounds)
*Checksum verified identical across all 5 targets: `-5079963676947930789`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | 6.74 | 5,792 | 577.4 | **50.2** | **31 checks elided** (`bounds=18/19 overflow=5/8 inv=8/8`); 24% smaller binary than `--no-proof-opt` |
| Aion (`--no-proof-opt`) | 6.59 | 5,808 | 562.1 | 66.4 | — |
| Go (`go1.26.5`) | 4.24 | 4,752 | 121.3 | 2,452.2 | — |
| Rust (`-O3`, safe) | 3.63 | 1,584 | 161.9 | 445.8 | — |
| C11 (`-O2`) | 3.40 | 1,344 | 62.0 | 32.9 | — |

---

## 3. Honest Analysis: Where Go / Rust / C11 Win vs. Where Aion Wins

### Where Aion Wins Today
1. **Tiny, zero-GC native binaries:** Every Aion benchmark compiles to **49.9–50.3 KB** — **~49× smaller than Go (`~2.45 MB`)** and **~9× smaller than Rust (`~445 KB`)**, with no GC runtime embedded.
2. **Deterministic memory ceiling on allocation-heavy workloads:** On `02_tree_arena` (1.23M heap nodes) and `01_clearing_p99` (5M txs + batch allocations), Aion uses **42% less** and **13% less** Peak RSS than Go respectively, with deterministic Perceus reclamation (`0` live allocations on exit) and zero stop-the-world GC pauses.
3. **Measurable, zero-`unsafe` Proof-Guided Check Elision:** Across the 5 workloads, `aionc`'s prover elides **119 runtime checks** automatically, delivering **1.71×** speedup on `04_compute_checked` (`69.72 ms` vs `119.53 ms`, matching Go's `67.31 ms`) and **1.20×** speedup on `03_http_parse` (`50.19 ms` vs `60.26 ms`).
4. **Compile-time guarantees none of Go/Rust/C11 provide natively:** Static arithmetic contract verification (`requires`/`ensures`/`invariant`), machine-checkable `.cert.json` certificates, and capability-isolated signatures (`OS`/`IO`/`Net`/`FS` with zero ambient authority).

### Where Rust, C11, and Go Win Today (Known Bottlenecks)
1. **SIMD auto-vectorization (`04_compute_checked`):** Rust (`13.24 ms`) and C11 (`12.34 ms`) are **~5.3× faster** than Aion (`69.72 ms`) and Go (`67.31 ms`) because LLVM auto-vectorizes contiguous raw slices into ARM NEON SIMD, while Aion's emitted C slice wrapper currently lowers to scalar `ldrb` loads (verified via `otool -tV` — zero overflow traps remain, only scalar load aliasing). Adding `restrict`-qualified contiguous slice lowering is a concrete future optimization target.
2. **Per-node `malloc`/`free` + Perceus RC throughput (`02_tree_arena`, `01_clearing_p99`):** Go's bump allocator (`24.07 ms`) and Rust/C11 (`26.5–28.2 ms`) are **~2.2–2.5× faster** than Aion (`60.68 ms`) on high-churn recursive tree allocation because Aion currently hits system `malloc`/`free` per node without a slab/arena allocator. On `01_clearing_p99`, Rust (`13.41 ms`) and C11 (`10.34 ms`) are **3.5–4.6× faster** than Aion (`47.53 ms`) and Go (`26.01 ms`) is **1.8× faster**.
3. **Baseline process RSS (~5.6 MB):** Rust (`~1.6 MB`) and C11 (`~1.4 MB`) maintain a ~3.5× smaller baseline footprint than Aion (`~5.6 MB`) on small workloads.
4. **Cold compile latency:** Cold `--no-cache` `aionc build` (`503–625 ms`, including SMT verification and invoking `clang -O2`) is **~4–5× slower** than `go build` (`107–121 ms`) and `rustc` (`119–210 ms`). Default builds use `aionc`'s content-addressed build cache to skip recompilation when inputs are unchanged.

---

## 4. Perceus RC Specialization & Compiler Internals

### 4.1 Non-Atomic Single-Threaded vs Atomic RC
Workload: `8,000,000` iterations copying and dropping a heap-allocated `Ref[Box]` and an owned `str` field (median of 5 runs, `aion_live_allocs == 0` verified):

| Mode | Median Runtime | Throughput | Perceus Leaks |
| :--- | ---: | ---: | ---: |
| **Default (`AION_SINGLE_THREADED`)** | **12.45 ms** | **642.5M RC pairs/s** | `0` |
| `--atomic-rc` (forced C11 atomics) | 50.51 ms | 158.4M RC pairs/s | `0` |
| **Measured Speedup** | **4.06×** | — | `0` |

*(Concurrent programs calling `thread_spawn`/`chan_new`/`mutex_new`/`waitgroup_new` automatically retain full C11 `__atomic_*` RC.)*

### 4.2 Per-Package Proof Latency (`aionc check --report --emit-cert`)
Measured warm on standalone `src/stdlib/*` packages (`aion-lia-smt-v2` built-in solver only):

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
