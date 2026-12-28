# Aion Benchmarks (`v0.1-core`)

> **Policy:** Every number below was measured live from reproducible sources in [`benchmarks/`](benchmarks/) via [`scripts/bench_compare.py`](scripts/bench_compare.py). Every target is verified to emit the **exact same deterministic `CHECKSUM`** on every run, and every Aion binary passes both Perceus exit leak detection (`aion_live_allocs == 0`) and `clang -fsanitize=address,undefined` (`--smoke`).

## 1. Environment & Reproduction

| Component | Version / Spec |
| :--- | :--- |
| **Host Hardware** | Apple M5 (10 cores, 24 GB unified memory) |
| **OS / Arch** | `Darwin 25.6.0 (arm64)` |
| **Aion Compiler** | `aionc` (`v0.1.0-dev`, commit `8113a34`, all 6 benchmarks re-measured live on the same binary; C11 backend `Apple clang 21.0.0 -O2 -std=c11 -ffp-contract=off`) |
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
| **Aion (default, `--proof-opt`)** | **17.87** | **3,072** | 200.2 | **51.2** | **1.58× faster than `--no-proof-opt`**, **20% faster than Go**, **3.3× lower Peak RSS than Go**; **45 checks + 7/7 CoW elided** |
| Aion (`--no-proof-opt`) | 28.26 | 3,072 | 207.6 | 52.3 | `P50=0ms P99=1ms` |
| Go (`go1.26.5`) | 22.42 | 10,208 | 115.4 | 2,452.6 | `P50=0ms P99=0ms` |
| Rust (`-O3`, safe) | 10.12 | 1,632 | 452.7 | 445.6 | `P50=0ms P99=0ms` |
| C11 (`-O2`) | **10.01** | 1,424 | 66.4 | 32.9 | `P50=0ms P99=1ms` |

### 2.2 `02_tree_arena` — Binary Tree Heap Alloc/Drop (1.23M nodes)
*Checksum verified identical across all 5 targets: `-61834650`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | **37.62** | **2,080** | 116.9 | **51.9** | **1.37× faster than `--no-proof-opt`**, **15% faster than Go**, **5.1× lower Peak RSS than Go**; pure `Ref[T]` read-only traversal fast path + escape-safe `region` slabs; 0 leaks |
| Aion (`--no-proof-opt`) | 51.40 | 2,096 | 120.7 | 51.9 | Full per-node RC & borrow-lock writes; 0 leaks |
| Go (`go1.26.5`) | 44.18 | 10,576 | 206.8 | 2,434.3 | Tracing GC heap spike (`10.6 MB`) |
| Rust (`-O3`, safe) | 27.59 | 1,712 | 183.1 | 445.0 | Deterministic `Drop` |
| C11 (`-O2`) | **23.46** | 1,472 | 67.6 | 32.9 | Manual `malloc`/`free` |

### 2.3 `03_http_parse` — HTTP/1.1 Header & Length Parser (500k requests)
*Checksum verified identical across all 5 targets: `634081000000`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | **38.13** | **1,360** | 229.4 | **50.8** | **1.63× faster than `--no-proof-opt`**, **13% faster than Go**; **lower RSS than Rust**; **33 checks elided** |
| Aion (`--no-proof-opt`) | 62.05 | 1,376 | 238.8 | 50.8 | Full runtime bounds/overflow checks |
| Go (`go1.26.5`) | 43.83 | 4,000 | 150.2 | 2,434.3 | — |
| Rust (`-O3`, safe) | 34.00 | 1,568 | 118.4 | 444.6 | — |
| C11 (`-O2`) | **28.47** | 1,344 | 55.7 | 32.7 | — |

### 2.4 `04_compute_checked` — Checked Bounds/Math Hot Loop (163.84M iterations)
*Checksum verified identical across all 5 targets: `62674158384`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | **10.58** | **1,392** | 99.7 | **50.7** | **5.95× faster than `--no-proof-opt`**, **5.24× faster than Go**, matches Rust (`10.52 ms`) and C11 (`10.41 ms`) via Clang NEON SIMD auto-vectorization (**20 checks elided**, zero `unsafe`) |
| Aion (`--no-proof-opt`) | 62.92 | 1,392 | 102.9 | 50.8 | Runtime bounds + checked overflow in hot loop |
| Go (`go1.26.5`) | 55.48 | 4,000 | 107.7 | 2,434.2 | Scalar loop |
| Rust (`-O3`, safe) | 10.52 | 1,568 | 114.0 | 444.7 | LLVM NEON SIMD auto-vectorized |
| C11 (`-O2`) | **10.41** | 1,344 | 58.5 | 32.8 | Clang NEON SIMD auto-vectorized |

### 2.5 `05_json_map` — Deterministic Sorted-Map JSON Serialization (12k rounds)
*Checksum verified identical across all 5 targets: `-5079963676947930789`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | 5.14 | **1,472** | 184.3 | **52.0** | **Lower RSS than Rust** & 3.2× lower than Go; **33 checks elided** |
| Aion (`--no-proof-opt`) | **4.14** | 1,488 | 172.9 | 69.0 | — |
| Go (`go1.26.5`) | 4.17 | 4,656 | 115.0 | 2,452.2 | — |
| Rust (`-O3`, safe) | 4.29 | 1,584 | 163.0 | 445.8 | — |
| C11 (`-O2`) | 4.50 | 1,344 | 54.8 | 32.9 | — |

### 2.6 `06_simd_scan` — Proof-Verified Safe SIMD JSON/Escape Scanner & Telemetry Kernel (786 MB)
*Checksum verified identical across all 5 targets: `-4391965697253935182`. Passes Perceus 0-leak exit check & `clang -fsanitize=address,undefined` (`--smoke`).*

3 passes per 64 KB JSON-like payload × 4,000 mutated rounds (`786 MB` processed): multi-predicate JSON escape/control scan (`"`, `\`, `< 32`), delimiter count (`"`), and stream XOR + checksum.

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`, zero `unsafe`)** | **50.52** | **1,600** | 206.5 | **51.2** | **5.59× faster than Go**, **3.99× faster than safe Rust `-O3`**, within **1.05×** of unsafe hand-written C11 NEON; **82/82 checks + 7/9 CoW elided** (guarded CoW LICM), `status=proven` (`5/5` fns, `unknown=0`), 0 leaks |
| Aion (`--no-proof-opt`) | 60.25 | 1,584 | 241.8 | 52.1 | Runtime SIMD, bounds, and per-store CoW checks enabled; 0 leaks |
| Go (`go1.26.5`) | 282.17 | 4,256 | 121.8 | 2,450.8 | `bytes.Count` (asm SIMD) + safe Go scan/XOR loops; 2.7× higher RSS, 48× larger binary |
| Rust (`-O3`, safe, zero `unsafe`) | 201.34 | 1,696 | 128.5 | 444.6 | Safe Rust cannot use `std::arch` NEON intrinsics without `unsafe` (`std::simd` is nightly-only); higher Peak RSS than Aion |
| C11 (`-O2`, hand-written NEON) | **48.09** | 1,488 | 105.4 | 32.8 | Unsafe manual `<arm_neon.h>` intrinsics hardware ceiling |

*Note on Aion vs C11 gap (`50.52 ms` vs `48.09 ms`, 1.05×): guarded loop-invariant CoW hoisting (`src/cow_opt.go`) eliminates per-store `AionSliceU8_cow` checks inside `xor_and_sum`'s SIMD loop, closing the gap to 2.4 ms over 786 MB processed.*

---

## 3. Honest Analysis: Where Aion Wins vs. Where Rust / C11 / Go Still Win

### Where Aion Wins Today
1. **Proof-Verified Safe SIMD with zero `unsafe` (`06_simd_scan` & `std/simd`):** On branchy multi-predicate byte scanning where compilers cannot auto-vectorize scalar loops and safe Rust cannot touch `std::arch` intrinsics without `unsafe`, Aion proves `0 <= pos && pos + W <= len(buf)` statically (`82/82 = 100%` checks elided, guarded CoW LICM on `xor_and_sum`, `5/5` functions proven) and emits raw NEON/SSE2 loads & stores — hitting **`50.52 ms`**, **5.59× faster than Go (`282.17 ms`)**, **3.99× faster than safe Rust `-O3` (`201.34 ms`)**, and within **1.05×** of unsafe hand-written C11 NEON (`48.09 ms`), with lower Peak RSS than Rust (`1,600 KB` vs `1,696 KB`) and a `51.2 KB` binary.
2. **Proof-guided SIMD auto-vectorization with zero `unsafe` (`04_compute_checked`):** When Aion's prover discharges every bounds/overflow/invariant check in a hot loop and omits non-trapping trace updates, Clang automatically emits 256-bit unrolled ARM NEON SIMD — achieving **`10.58 ms`**, **5.95× faster than `--no-proof-opt`**, **5.24× faster than Go (`55.48 ms`)**, and matching safe Rust `-O3` (`10.52 ms`) and raw C11 `-O2` (`10.41 ms`).
3. **Ultra-low memory footprint & tiny zero-GC binaries:**
   - Process baseline Peak RSS is **`1,360–1,600 KB`** — **lower than Rust (`1,568–1,696 KB`)**, **~3× lower than Go (`4.0–4.7 MB`)**, and within ~16–112 KB of C11 (`1,344–1,488 KB`).
   - On heap-heavy workloads (`02_tree_arena`, `01_clearing_p99`), Aion beats Go in both wall time (**15%–20% faster**) and memory (**5.1× less** and **3.3× less** Peak RSS than Go), with `0` Perceus leaks verified at exit.
   - Native binaries are **50.7–52.0 KB** (~47× smaller than Go, ~8.6× smaller than Rust; ~25 KB on Linux x86_64 CI).
4. **Competitive HTTP/parsing & compile latency:** On `03_http_parse`, Aion (`38.13 ms`) beats Go (`43.83 ms`) by **13%** and `--no-proof-opt` (`62.05 ms`) by **1.63×**. Cold `--no-cache` compile times (`99–229 ms` on single-file benchmarks) are competitive with `go build` (`107–207 ms`) and `rustc` (`114–453 ms`), and warm M81 PCH / incremental builds cut real recompiles further.
5. **Compile-time guarantees none of Go/Rust/C11 provide natively:** Static arithmetic contract proofs (`requires`/`ensures`/`invariant`, **217 safety checks + 14 CoW sites elided** across the 6 workloads), content-addressed `.cert.json` certificates, and capability-isolated signatures (`OS`/`IO`/`Net`/`FS` with zero ambient authority).

### Where Rust, C11, and Go Still Win Today (Known Bottlenecks)
1. **Branchy integer-overflow-checked clearing loops (`01_clearing_p99`):** Unique-slice CoW elision (`7/7` CoW sites elided) cut Aion from `28.26 ms` (`--no-proof-opt`) to **`17.87 ms`** (beating Go `22.42 ms` by 20%), while Rust (`10.12 ms`, release wrapping arithmetic) and C11 (`10.01 ms`) remain **~1.77× faster** because Aion keeps trapping overflow checks on unproven account balances (`a_src.balance + amt`, `a_src.nonce + 1`, `total_fees + fee`).
2. **Per-node recursive `Ref[T]` allocation & RC (`02_tree_arena`):** Pure read-only `Ref[T]` traversal fast paths (`src/ref_opt.go`) cut Aion from `51.40 ms` (`--no-proof-opt`) to **`37.62 ms`** (beating Go `44.18 ms` by 15% with 5.1× lower RSS), while Rust (`27.59 ms`) and C11 (`23.46 ms`) remain **~1.36–1.60× faster** due to Perceus RC updates during `make_tree` node construction and drop.
3. **Sorted-map / string micro-workloads (`05_json_map`):** On this short (~5–7 ms total process runtime) workload, 25-sample re-measurement shows `--proof-opt` (`median 6.76 ms, mean 6.73 ms, stdev 0.68 ms`) is slightly faster than `--no-proof-opt` (`median 7.11 ms, mean 7.05 ms, stdev 0.55 ms`) with a 25% smaller binary (`52.0 KB` vs `69.0 KB`); the 5-run `5.14 ms` vs `4.14 ms` gap in the table above lies within macOS process-spawn jitter (`~0.6 ms` stdev). Go (`4.17 ms`), Rust (`4.29 ms`), and C11 (`4.50 ms`) remain slightly ahead, while Aion keeps lower Peak RSS than Rust and 3.2× lower RSS than Go.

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
Measured warm on standalone `src/stdlib/*` packages (`aion-lia-smt-v2` built-in solver; `std/crypto` also discharges 2 non-linear obligations via Z3):

| Package | Check + Prove Time | Proven Obligations |
| :--- | ---: | ---: |
| `std/strings` | 4.2 ms | 20/20 |
| `std/strconv` | 10.6 ms | 25/25 |
| `std/fmt` | 7.7 ms | 16/16 |
| `std/sort` | 5.2 ms | 43/43 |
| `std/bigint` | 8.5 ms | 16/16 |
| `std/hex` | 4.0 ms | 9/9 |
| `std/base64` | 4.8 ms | 16/16 |
| `std/time` | 6.1 ms | 21/21 |
| `std/binary` | 3.9 ms | 19/19 |
| `std/crypto` | 19.3 ms | 23/23 *(builtin=21, z3=2)* |
| `std/avl` | 4.4 ms | 4/4 |
| `std/simd` | 28.4 ms *(warm)* / 98.9 ms *(cold)* | 145/145 *(11/11 fns, Viper Silicon verified)* |

### 4.3 M82 Safe SIMD Kernel Micro-Benchmarks (`scripts/bench_simd.py`)
320 MB per kernel, median of 3 runs (`-O2`, Apple Silicon NEON), bit-exact parity verified, `0` leaks, `simd=13/13` & `bounds=20/20` elided:

| Kernel | Aion Scalar (ms) | Aion SIMD Checked (`--no-proof-opt`) | Aion SIMD Elided (default) | Speedup vs Scalar | Throughput |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `index_byte` | 142 | 20 | **19** | **7.47×** | 17.25 GB/s |
| `find_json_special` | 604 | 28 | **28** | **21.57×** | 11.70 GB/s |
| `count_byte` | 88 | 25 | **23** | **3.83×** | 14.25 GB/s |
| `xor_bytes` | 609 | 41 | **44** | **13.84×** | 7.45 GB/s |
| `dot_f32` | 89 | 19 | **16** | **5.56×** | 20.48 GB/s |

### 4.4 M81 Incremental Store, Clang PCH & Affected-Only Verification/Testing
Live measurements on the same Apple M5 host (`aionc test --stats`, `aionc check --viper --viper-incremental`, and forced source-edit Clang PCH recompiles on `06_simd_scan`):

| Workload | Cold / `--no-cache` | Warm (M81 Incremental / PCH) | Speedup |
| :--- | ---: | ---: | ---: |
| `aionc test` — 5 core stdlib pkgs (`strings`, `crypto`, `encoding/json`, `sort`, `math`; 35 tests) | 4.860 s | **0.068 s** | **71.5×** |
| `aionc test` — all **52** stdlib pkgs (`172` tests, `0` leaks) | 41.094 s | **2.377 s** | **17.3×** |
| `aionc check --viper --viper-incremental --viper-opt` (`std/simd`, 11 fns, 1,081 `.vpr` lines) | 8.659 s | **0.142 s** | **61.0×** |
| `aionc build` (`06_simd_scan`, forced source edit → real Clang `-O2` recompile w/ PCH) | 472.2 ms | **313.9 ms** | **1.50×** |
| `aionc build --dev` (`06_simd_scan`, forced source edit → real Clang `-O0` recompile w/ PCH) | 472.2 ms | **152.0 ms** | **3.11×** |
