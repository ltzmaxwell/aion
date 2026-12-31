# Aion Benchmarks (`v0.1-core`)

> **Policy:** Every number below was measured live from reproducible sources in [`benchmarks/`](benchmarks/) via [`scripts/bench_compare.py`](scripts/bench_compare.py). Every target is verified to emit the **exact same deterministic `CHECKSUM`** on every run, and every Aion binary passes both Perceus exit leak detection (`aion_live_allocs == 0`) and `clang -fsanitize=address,undefined` (`--smoke`).

## 1. Environment & Reproduction

| Component | Version / Spec |
| :--- | :--- |
| **Host Hardware** | Apple M5 (10 cores, 24 GB unified memory) |
| **OS / Arch** | `Darwin 25.6.0 (arm64)` |
| **Aion Compiler** | `aionc` (`v0.1.0-dev`; `01_clearing_p99` re-run at Phase 5B with `--proof-opt` trace-line & `total_fees` bounds, `02`–`05` at `88f0479`, `06_simd_scan` at M81/M82, `07_json_derive_try` at M88; C11 backend `Apple clang 21.0.0 -O2 -std=c11 -ffp-contract=off`) |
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
| **Aion (default, `--proof-opt`)** | 26.57 | **4,672** | 378.6 | **51.2** | **1.70× faster than `--no-proof-opt`**, **1.76× faster & 2.16× lower Peak RSS than Go**; **55 checks elided** (`bounds=16/17 overflow=20/23 divmod=3/3 inv=16/16 cow=7/7`) + non-trapping field/index trace-line elision |
| Aion (`--no-proof-opt`) | 45.14 | 4,656 | 416.0 | 52.4 | `P50=0ms P99=1ms` |
| Go (`go1.26.5`) | 46.85 | 10,096 | 295.2 | 2,452.6 | `P50=0ms P99=0ms` |
| Rust (`-O3`, safe) | **15.17** | 1,632 | 639.2 | 445.6 | `P50=0ms P99=0ms` |
| C11 (`-O2`) | 20.51 | 1,440 | 98.2 | 32.9 | `P50=0ms P99=1ms` |

### 2.2 `02_tree_arena` — Binary Tree Heap Alloc/Drop (1.23M nodes)
*Checksum verified identical across all 5 targets: `-61834650`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | 36.55 | **2,064** | 118.5 | **51.1** | **5.1× lower Peak RSS than Go**; growing escape-safe `region` slabs + 0-malloc drop fast buffer; 0 leaks |
| Aion (`--no-proof-opt`) | 35.86 | 2,080 | 116.9 | 51.1 | 0 leaks |
| Go (`go1.26.5`) | **22.46** | 10,432 | 110.3 | 2,434.3 | Tracing GC heap spike (`10.4 MB`) |
| Rust (`-O3`, safe) | 25.66 | 1,728 | 108.3 | 445.0 | Deterministic `Drop` |
| C11 (`-O2`) | 25.69 | 1,504 | 54.7 | 32.9 | Manual `malloc`/`free` |

### 2.3 `03_http_parse` — HTTP/1.1 Header & Length Parser (500k requests)
*Checksum verified identical across all 5 targets: `634081000000`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | **38.57** | **1,392** | 134.6 | **50.2** | **22% faster than Go** & within 4% of Rust; **lower RSS than Rust**; **32 checks elided** (`bounds=6/7 overflow=12/18 inv=14/14`) |
| Aion (`--no-proof-opt`) | 40.86 | 1,376 | 122.8 | 50.2 | Full runtime bounds/overflow checks |
| Go (`go1.26.5`) | 46.89 | 4,176 | 105.0 | 2,434.3 | — |
| Rust (`-O3`, safe) | 37.07 | 1,584 | 136.2 | 444.6 | — |
| C11 (`-O2`) | **35.35** | 1,360 | 54.5 | 32.7 | — |

### 2.4 `04_compute_checked` — Checked Bounds/Math Hot Loop (163.84M iterations)
*Checksum verified identical across all 5 targets: `62674158384`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | **11.31** | **1,392** | 135.2 | **50.2** | **5.86× faster than `--no-proof-opt`**, **5.25× faster than Go**, matches Rust/C11 via Clang NEON SIMD auto-vectorization (`bounds=4/4 overflow=7/8 inv=8/8`, 19 checks elided, zero `unsafe`) |
| Aion (`--no-proof-opt`) | 66.30 | 1,392 | 100.6 | 50.3 | Runtime bounds + checked overflow in hot loop |
| Go (`go1.26.5`) | 59.41 | 4,032 | 102.4 | 2,434.2 | Scalar loop |
| Rust (`-O3`, safe) | 11.80 | 1,568 | 116.2 | 444.7 | LLVM NEON SIMD auto-vectorized |
| C11 (`-O2`) | **11.25** | 1,344 | 56.5 | 32.8 | Clang NEON SIMD auto-vectorized |

### 2.5 `05_json_map` — Deterministic Sorted-Map JSON Serialization (12k rounds)
*Checksum verified identical across all 5 targets: `-5079963676947930789`.*

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | 4.20 | **1,472** | 165.5 | **51.2** | **Lower RSS than Rust** & 3.2× lower than Go; **32 checks elided** (`bounds=19/19 overflow=5/8 inv=8/8`) |
| Aion (`--no-proof-opt`) | 4.22 | 1,472 | 175.7 | 51.9 | — |
| Go (`go1.26.5`) | 4.07 | 4,656 | 109.7 | 2,452.2 | — |
| Rust (`-O3`, safe) | **2.84** | 1,600 | 161.9 | 445.8 | — |
| C11 (`-O2`) | 3.31 | 1,360 | 63.3 | 32.9 | — |

### 2.6 `06_simd_scan` — Proof-Verified Safe SIMD JSON/Escape Scanner & Telemetry Kernel (786 MB)
*Checksum verified identical across all 5 targets: `-4391965697253935182`. Passes Perceus 0-leak exit check & `clang -fsanitize=address,undefined` (`--smoke`).*

3 passes per 64 KB JSON-like payload × 4,000 mutated rounds (`786 MB` processed): multi-predicate JSON escape/control scan (`"`, `\`, `< 32`), delimiter count (`"`), and stream XOR + checksum.

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`, zero `unsafe`)** | **96.20** | **1,600** | 428.5 | **51.0** | **5.68× faster than Go**, **3.56× faster than safe Rust `-O3`**, within **1.13×** of unsafe hand-written C11 NEON; **82/82 (100%) checks elided** (`bounds=13/13 overflow=25/25 divmod=1/1 inv=38/38 simd=5/5`), `status=proven` (`5/5` fns, `unknown=0`), 0 leaks |
| Aion (`--no-proof-opt`) | 102.64 | 1,600 | 575.2 | 51.9 | Runtime SIMD & bounds checks enabled; 0 leaks |
| Go (`go1.26.5`) | 545.98 | 4,368 | 309.3 | 2,450.8 | `bytes.Count` (asm SIMD) + safe Go scan/XOR loops; 2.7× higher RSS, 48× larger binary |
| Rust (`-O3`, safe, zero `unsafe`) | 342.12 | 1,680 | 714.9 | 444.6 | Safe Rust cannot use `std::arch` NEON intrinsics without `unsafe` (`std::simd` is nightly-only); higher Peak RSS than Aion |
| C11 (`-O2`, hand-written NEON) | **84.76** | 1,504 | 255.4 | 32.8 | Unsafe manual `<arm_neon.h>` intrinsics hardware ceiling |

*Note on Aion vs C11 gap (`96.20 ms` vs `84.76 ms`): both execute identical NEON instructions on all 3 passes; the remaining ~11 ms comes from Aion's safe `AionSliceU8_cow` uniqueness guard on `simd_store_u8x32` inside `xor_and_sum`.*

### 2.7 `07_json_derive_try` — Typed RFC 8259 JSON `@derive(Json)` + Struct `invariant` + `?` Propagation (100k rounds)
*Checksum verified identical across all 5 targets: `36235666406`. Passes Perceus 0-leak exit check & `clang -fsanitize=address,undefined` (`--smoke`).*

100,000 rounds each exercising 3 typed JSON paths: valid `Order` struct decode (`Order_from_json`) → encode (`to_json`) → re-decode via `?`, malformed JSON syntax rejection via `?`, and struct `invariant` violation rejection (`amount <= 0`) via `?`. Every target uses zero-reflection type-specific parsing (Aion generates the entire RFC 8259 parser/encoder from `@derive(Json)` in **84 LOC** total; Go/Rust/C11 implement equivalent hand-written zero-reflection parsers in **213–305 LOC**).

| Target | Wall (ms) | Peak RSS (KB) | Compile (ms) | Binary (KB) | LOC | Notes |
| :--- | ---: | ---: | ---: | ---: | ---: | :--- |
| **Aion (default, `--proof-opt`)** | 55.28 | **1,696** | 595.5 | **102.0** | **84** | **5.45× lower Peak RSS than Go** & lower than Rust; **24× smaller binary than Go**; **0 hand-written JSON parser LOC** (`@derive(Json)` + `aionc expand`-auditable); **109 checks elided**, `0` leaks |
| Aion (`--no-proof-opt`) | 56.75 | 1,712 | 457.6 | 102.6 | **84** | Runtime bounds/overflow checks enabled; `0` leaks |
| Go (`go1.26.5`) | **14.79** | 9,248 | 144.0 | 2,451.1 | 305 | Hand-written zero-reflection scanner (3.6× more LOC, 5.45× higher RSS) |
| Rust (`-O3`, safe) | 21.39 | 1,712 | 374.5 | 445.6 | 255 | Hand-written zero-reflection scanner (3.0× more LOC, zero `unsafe`) |
| C11 (`-O2`) | 37.83 | **1,552** | 59.0 | **33.3** | 213 | Hand-written zero-reflection scanner (2.5× more LOC) |

*Honest note on wall time (`55.28 ms` vs `14.79–37.83 ms`): Aion's `@derive(Json)` prioritizes zero-boilerplate RFC 8259 safety (duplicate/unknown/missing key rejection, overflow-checked integers, runtime `invariant` validation before struct construction) and allocates owned Perceus-managed `str` fields & `[]u8` encode buffers per round-trip, whereas the hand-written Go/Rust/C11 baselines borrow slices directly from the input buffer. Reducing per-field owned-string copies in `@derive(Json)` decoding is a straightforward future optimization.*

### 2.8 `08_live_https_sqlite` — Live HTTPS (TLS 1.3) + On-Disk SQLite3 Server (`Aion` vs `Go`)
*Live network + storage benchmark in [`benchmarks/08_live_https_sqlite/`](benchmarks/08_live_https_sqlite/README.md) comparing Aion (`std/https` OpenSSL + `std/sqlite`) against a parity Go server (`net/http` `crypto/tls` + cgo `libsqlite3`, `fullfsync=ON` and `psow=0` via `SQLITE_OPEN_URI`). Both servers print their live SQLite PRAGMAs on startup and the harness verifies exact parity on every run. Exact conservation (`total_supply == 11000000`), `PRAGMA integrity_check == ok`, and 0 errors verified on every run.*

#### Default Rollback Journal (`delete-full`: `journal_mode=delete`, `synchronous=FULL`)
*Median (min–max) of 5 alternating runs (`10,000` reads + `200` ACID writes, `4` TLS 1.3 keep-alive workers, `apfs`; baseline run taken before `--sqlite-mode` unified Go from `synchronous=EXTRA` to `synchronous=FULL` — see `benchmarks/08_live_https_sqlite/README.md`):*

| Metric | Aion (`std/https` + `std/sqlite` `OpenInDir`) | Go (`net/http` + cgo `libsqlite3`) | Notes |
| :--- | ---: | ---: | :--- |
| Read-heavy QPS (median, min–max) | **6,167.2** (4,598–6,718) req/s | 6,087.7 (4,726–7,544) req/s | ~Tied (1.01×; overlapping spread) |
| Read latency p50 / p95 / p99 | 0.33 / **2.19** / 5.17 ms | **0.25** / 2.74 / **5.05** ms | Go 1.3× lower p50; similar p95/p99 |
| Write-heavy QPS (median, min–max) | 61.4 (60.9–61.9) req/s | **323.3** (280.4–388.8) req/s | **Go is 5.27× faster** (Aion calls macOS `F_FULLFSYNC` on every file & dir sync) |
| Write latency p50 / p95 / p99 | 64.04 / 71.01 / 72.70 ms | **11.78 / 19.05 / 23.73** ms | **Go is 5.4× lower p50** |
| Peak RSS (`wait4 ru_maxrss`) | **9.05** (9.00–9.14) MiB | 21.38 (20.86–21.75) MiB | **Aion uses 2.36× less RAM** (0 Perceus leaks on `SIGTERM`) |
| Binary size (excl. shared libs) | **482.9 KB** | 8,905.4 KB | **Aion binary is 18.4× smaller** (dynamically links OpenSSL + `libsqlite3`) |
| Build (single-sample): cold / warm / 1-line edit | **8.53** / **0.06** / 3.86 s (`--dev`) | 8.00 / 0.13 / **1.70** s (`go build`) | **Aion is ~2× faster unchanged** (fail-closed loader-manifest binary cache); **Go is ~2.3× faster on 1-line edit** (Aion release cold: 10.26 s) |

#### Exclusive WAL Modes (`wal-normal` & `wal-full`, `OpenInDirWithOptions`, zero `-shm`)
*Median (min–max) of 3 alternating runs on Apple Silicon (`apfs`), verified identical PRAGMAs (`journal_mode=wal locking_mode=exclusive wal_autocheckpoint=1000`, plus `fullfsync=1` & `psow=0` verified via `sqlite3_file_control` on Go) on every run, crossing multiple auto-checkpoints + timed final `TRUNCATE` checkpoint + separate batched transaction (`50` transfers/tx). Durability note: `wal-normal` (`synchronous=NORMAL`) is atomic and survives process crashes (`SIGKILL`), but unlike `delete-full` and `wal-full` (`synchronous=FULL`) it can lose the most recent commits on sudden OS crash or power loss.*

| Mode & Metric | Aion (`std/https` + `std/sqlite`) | Go (`net/http` + cgo `libsqlite3`) | Notes |
| :--- | ---: | ---: | :--- |
| **`wal-normal`** (`synchronous=1`, 5,000 writes) Write QPS | **4,766.5** (4,223–4,947) req/s | **6,464.9** (5,195–6,750) req/s | **Aion 77.6× faster than `delete-full`** (trading per-commit power-loss durability for process-crash-safe WAL); Go 1.36× faster overall due to checkpoint flush latency |
| **`wal-normal`** Write p50 / p95 / p99 | **0.49 / 0.97** / 12.98 ms | 0.52 / 0.98 / **2.83** ms | ~Tied on p50/p95; Aion p99 reflects `F_FULLFSYNC` every 1,000-frame auto-checkpoint |
| **`wal-normal`** Final `TRUNCATE` checkpoint | 8.06 ms | **1.94 ms** | Aion runs explicit `F_FULLFSYNC`; Apple system `libsqlite3` `unix` VFS likely uses lighter flush barriers (not syscall-traced) |
| **`wal-normal`** Batched writes (`100×50` = 5,000 transfers) | 131,593.5 transfers/s (p50 1.35 ms) | 128,979.7 transfers/s (p50 1.53 ms) | **~Tied** (1.02× over ~38 ms of work) at **2.13× lower Peak RSS** (`10.72` vs `22.84 MiB`) |
| **`wal-full`** (`synchronous=2`, 1,000 writes) Write QPS | **248.1** (246.0–248.5) req/s | **1,004.5** (943.3–1,027.0) req/s | **Aion 4.0× faster than `delete-full`** (same `synchronous=FULL` power-loss durability); Go 4.05× faster (likely lighter macOS disk-flush barriers in system `libsqlite3`, not syscall-traced) |
| **`wal-full`** Write p50 / p95 / p99 | 15.99 / 19.06 / 28.12 ms | **3.49 / 8.29 / 10.81** ms | 1 `F_FULLFSYNC`/commit on Aion vs 4–5 in `delete-full` |
| **`wal-full`** Batched writes (`40×50` = 2,000 transfers) | 12,087.0 transfers/s (p50 15.97 ms) | **64,220.8 transfers/s** (p50 **3.02 ms**) | **Go is 5.31× faster**; Aion is **197× higher transfer throughput than unbatched `delete-full`** at **2.29× lower Peak RSS** (`9.30` vs `21.27 MiB`) |

*Reproduce:* `python3 benchmarks/08_live_https_sqlite/run_bench.py --sqlite-mode wal-normal --runs 3 --reads 5000 --writes 5000 --concurrency 4 --batches 100 --batch-size 50` (or `--sqlite-mode delete-full|wal-full`).

---

## 3. Honest Analysis: Where Aion Wins vs. Where Rust / C11 / Go Still Win

### Where Aion Wins Today
1. **Proof-Verified Safe SIMD with zero `unsafe` (`06_simd_scan` & `std/simd`):** On branchy multi-predicate byte scanning where compilers cannot auto-vectorize scalar loops and safe Rust cannot touch `std::arch` intrinsics without `unsafe`, Aion proves `0 <= pos && pos + W <= len(buf)` statically (`82/82 = 100%` checks elided, `5/5` functions proven) and emits raw NEON/SSE2 loads & stores — hitting **`96.20 ms`**, **5.68× faster than Go (`545.98 ms`)**, **3.56× faster than safe Rust `-O3` (`342.12 ms`)**, and within **1.13×** of unsafe hand-written C11 NEON (`84.76 ms`), with lower Peak RSS than Rust (`1,600 KB` vs `1,680 KB`) and a `51.0 KB` binary.
2. **Proof-guided SIMD auto-vectorization with zero `unsafe` (`04_compute_checked`):** When Aion's prover discharges every bounds/overflow/invariant check in a hot loop and omits non-trapping trace updates, Clang automatically emits 256-bit unrolled ARM NEON SIMD — achieving **`11.31 ms`**, **5.86× faster than `--no-proof-opt`**, **5.25× faster than Go (`59.41 ms`)**, and matching safe Rust `-O3` (`11.80 ms`) and raw C11 `-O2` (`11.25 ms`).
3. **Ultra-low memory footprint & tiny zero-GC binaries:**
   - Process baseline Peak RSS is **`1,392–1,696 KB`** — **lower than Rust (`1,568–1,712 KB`)**, **~3–5.45× lower than Go (`4.0–9.2 MB`)**, and within ~50–150 KB of C11 (`1,344–1,552 KB`).
   - On heap-heavy workloads (`02_tree_arena`, `01_clearing_p99`, `07_json_derive_try`), Aion uses **5.1× less** (`2,064 KB` vs `10,432 KB`), **2.16× less** (`4,672 KB` vs `10,096 KB`), and **5.45× less** (`1,696 KB` vs `9,248 KB`) Peak RSS than Go, with `0` Perceus leaks verified at exit.
   - Native binaries are **50.2–102.0 KB** (~24–48× smaller than Go, ~4.4–9× smaller than Rust; ~25 KB on Linux x86_64 CI).
4. **Competitive HTTP/parsing & zero-boilerplate auditable `@derive(Json)`:** On `03_http_parse`, Aion (`38.57 ms`) beats Go (`46.89 ms`) by **22%** and stays within 4% of Rust (`37.07 ms`). On `07_json_derive_try`, `@derive(Json)` + `invariant` + `?` achieves full RFC 8259 round-trip & validation in **84 LOC** (vs 213–305 LOC hand-written in C11/Rust/Go) with **109 checks elided**. Cold `--no-cache` compile times on `02`–`05` (`118–165 ms`) are in the same ballpark as `go build` (`102–110 ms`) and `rustc` (`108–162 ms`), and warm M81 PCH / incremental builds cut real recompiles further (`152 ms` `--dev`, `68 ms` warm 5-pkg test run).
5. **Compile-time guarantees none of Go/Rust/C11 provide natively:** Static arithmetic contract proofs (`requires`/`ensures`/`invariant`, **329 runtime checks elided** across the 7 workloads), content-addressed `.cert.json` certificates, capability-isolated signatures (`OS`/`IO`/`Net`/`FS` with zero ambient authority), and CI-enforced security gates (`aionc audit --strict-caps --require-proven --forbid-extern --forbid-caps`).

### Where Rust, C11, and Go Still Win Today (Known Bottlenecks)
1. **Branchy integer-overflow-checked clearing loops (`01_clearing_p99`):** Aion (`26.57 ms`, **1.70× faster than `--no-proof-opt` `45.14 ms`** and **1.76× faster than Go `46.85 ms`**) elides `a_src.balance - debit`, `total_fees`, all `7/7` CoW uniqueness checks, and non-trapping field/index trace-line writes (`55` checks elided total), narrowing the gap to C11 `-O2` (`20.51 ms`, 1.30×) and Rust `-O3` (`15.17 ms`, 1.75×). Two hot-loop overflow checks remain (`a_src.nonce + 1` and `a_dst.balance + amt`) because aggregate conservation across slice elements cannot be expressed as a per-element local invariant.
2. **Per-node recursive `Ref[T]` RC & exclusivity checks (`02_tree_arena`):** Growing escape-safe `region` slabs cut Aion from `60.68 ms` to `36.55 ms`, but Go (`22.46 ms`, trading 5.1× higher Peak RSS) and Rust/C11 (`25.66–25.69 ms`) remain **~1.4–1.6× faster** because `Ref[T]` performs runtime borrow-exclusivity checks (`aion_ref_rd`) and RC updates on every tree traversal/drop step.
3. **Owned-string allocation in `@derive(Json)` decoding (`07_json_derive_try`) & sorted-map micro-workloads (`05_json_map`):** Hand-written borrowed-slice parsers in Go (`14.79 ms`), Rust (`21.39 ms`), and C11 (`37.83 ms`) beat Aion's zero-boilerplate derived decoder (`55.28 ms`) by 1.5–3.7× due to per-field owned `str`/`[]u8` allocation; on `05_json_map`, Rust (`2.84 ms`) and C11 (`3.31 ms`) remain ~1.3–1.5× faster than Aion (`4.20 ms`) and Go (`4.07 ms`).
4. **macOS `F_FULLFSYNC` per-commit sync & 1-line edit incremental builds (`08_live_https_sqlite`):** Opting into Exclusive WAL (`OpenInDirWithOptions`) boosts Aion write throughput **4.0×** in `wal-full` (`248.1 req/s`) and **77.6×** in `wal-normal` (`4,766.5 req/s`, p50 `0.49 ms` vs Go `0.52 ms`, and `~131,594` vs `128,980 transfers/s` ~tied on 50-transfer batches), while keeping explicit macOS `F_FULLFSYNC` on checkpoints (making Aion's `wal-full` and `wal-normal` p99 slower than Go's system `libsqlite3`, likely due to lighter disk-flush barriers in Apple's default `unix` VFS, not syscall-traced). On multi-package builds of the HTTPS+SQLite server, Aion's fail-closed loader-manifest `--dev` cache makes unchanged rebuilds **~2× faster than `go build`** (`60–125 ms` vs `131–275 ms`), while `go build` (`1.7–2.5 s`) remains **~2.3× faster** than `aionc --dev` (`3.9–5.1 s`) on 1-line edits.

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
