# Aion

A native, zero-GC, capability-isolated, gradually-verified programming language — built so a function's signature tells you (and the compiler enforces) **what it can touch**, **how it mutates memory**, and **what it proves**.

- **Extension:** `.ao`
- **Compiler CLI:** `aionc`
- **Core Design ([`DESIGN.md`](DESIGN.md)):**
  1. **Capability tickets for side effects** (`OS`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `IO` rooted in `func main(os OS)` / `caps strict` in `aion.mod`, kernel-enforced `openat(O_NOFOLLOW)` `Dir` sandboxing, supply-chain defense across imported packages).
  2. **Determinism by default** (no ticket = pure & replayable; sorted `Map[K, V]`; deterministic `os.rand_seeded(seed)`).
  3. **Mutable value semantics without `'a` lifetimes** (second-class non-escaping borrows, CoW `[]T`/`Map[K, V]`, `with [mut]` zero-copy scoped projections, `Ref[T]` runtime exclusivity, zero-GC Perceus RC).
  4. **Gradual, honest verification** (`requires`/`ensures` -> runtime checks -> built-in `QF_LIA` -> Z3 -> content-addressed SHA-256 `.cert.json` verifiable via `aionc verify-cert`, checked trapping integer arithmetic, explicit prover-tier reporting via `aionc check --report`).
  5. **Tool-first diagnostics** (`--json` error codes, spans, concrete SMT counterexamples, and suggested fixes) with a lean zero-ML-DSL core (`std/ml` lives as a pure-Aion library on `[]f32`).

## Quick Start

```bash
# Build ./bin/aionc and ./bin/gnovm (strict-caps certified pure-Aion GnoVM)
make build

# 1. Zero-Docker AI Agent Sandbox + built-in MCP Server (docs/SANDBOX.md)
bash scripts/demo_sandbox.sh
./bin/aionc mcp-sandbox --dir . --allow-caps=io,dir-ro

# 2. Proof-Guided Optimizations (write proofs -> compiler deletes redundant checks, 1.6x–2.2x faster)
./bin/aionc check --report-elided src/stdlib/crypto
python3 scripts/bench_proof_opt.py

# 3. Built-In Deterministic Chaos Simulator (aionc sim) — 200-seed 4-validator BFT2 + auto-shrinker
./bin/aionc sim --seeds 1..200 --drop-bps 1500 --delay-ms 5..40 --partition --crash-wal apps/tm2-sim/main.ao
./bin/aionc sim --seeds 1..100 --drop-bps 1500 --delay-ms 5..40 --partition --shrink apps/tm2-sim/main.ao -- --inject-bug=skip-quorum

# 4. Deterministic & Verifiable AI Inference (bit-exact 2-node pipeline + zero-ZK 1-layer fraud proof)
./bin/aionc sim --seeds 1..50 --drop-bps 1500 --delay-ms 5..30 apps/llm-verify-sim/main.ao

# Run any Aion example directly (auto-proves imported std/* and packages/*)
./bin/aionc run examples/01_hello.ao
./bin/aionc run examples/39_merkle_avl.ao
./bin/aionc run examples/40_tm2_aionvm.ao

# Inspect verification status & solver tiers (builtin vs Z3 vs runtime)
./bin/aionc check --report packages/gnovm --dep-cert bin/.certs/avl.cert.json

# Run stdlib unit tests (0 Perceus RC leaks enforced)
./bin/aionc test src/stdlib/...

# Run, typecheck (#6344), or formally prove (gnoprove) any Gno file on pure-Aion GnoVM
./bin/gnovm run   packages/gnovm/tests/gnoprove/verified_vault.gno
./bin/gnovm prove packages/gnovm/tests/gnoprove/verified_vault.gno
./bin/gnovm prove packages/gnovm/tests/gnoprove/buggy_vault.gno
./bin/gnovm run   packages/gnovm/tests/files/zrealm_lend_helper.gno

# Run the full 4,480-test GnoVM + #6344 gocorpus conformance ledger (or filter by name)
make gnovm-test
make gnovm-test FILTER=zrealm_ctw_
make gnovm-test FILTER=v3_ VERBOSE=1

# Launch the interactive local web playground (Aion examples + GnoVM corpus)
make playground
# -> open http://127.0.0.1:8080/
```

## Files

- `docs/SANDBOX.md` + `scripts/demo_sandbox.sh` — **One-Page Guide: Zero-Docker AI Agent Sandbox & MCP Server** (`aionc sandbox`, `aionc mcp-sandbox`).
- `docs/PROOF_OPT.md` + `scripts/bench_proof_opt.py` — **One-Page Guide: Proof-Guided Speedups** (`--report-elided`, 1.6x–2.2x speedup, 0 `unsafe`).
- `docs/CHAOS_SIM.md` + `apps/tm2-sim/` — **One-Page Guide: Deterministic Chaos Simulator** (`aionc sim`, 200-seed 4-validator BFT2 + auto-shrinker).
- `docs/VERIFIABLE_AI.md` + `apps/llm-verify-sim/` — **One-Page Guide: Deterministic & Verifiable AI Inference** (bit-exact 2-node pipeline + zero-ZK 1-layer fraud proof).
- `docs/GUIDE.md` — **Learn Aion (8-Chapter Quick Start for Go Developers)** — read offline or interactively side-by-side with live code & "Try Breaking It" experiments via `make playground`.
- `docs/MEMORY_MODEL.md` — **Memory Models (Basics → Go, Rust, and Aion)** — one-page guide covering stack/heap layout, memory hazards, value vs. pointer semantics, and Go vs. Rust vs. Aion memory management.
- `DESIGN.md` — Aion Design Charter: why Aion exists, the 5 non-negotiable design laws, target compiler pipeline, and honest maturity boundaries.
- `CONFORMANCE.md` & `BENCHMARKS.md` — Live-generated conformance & performance reports (`scripts/gen_reports.py`).
- `packages/gnovm/` + `packages/gnovm/tests/` — Pure zero-GC, `caps strict` Aion GnoVM (`master` + `#6344` + `#6495` + `#6580` + embedded `gnoprove` prover) tracked by the **4,480-test conformance ledger** (`files/`, `examples/`, `gocorpus/`, `gnoprove/`).
- `packages/tm2/` + `packages/aionland/` — Pure-Aion Tendermint2 BFT2 consensus, Amino/Ed25519/WAL/Merkle IAVL, and `aion.land` chain SDK.
- `apps/gnovm-runner/` — Standalone capability-isolated `./bin/gnovm` CLI (`func main(os OS)`, `run`, `check`, `prove`).
- `apps/aion-http/` — Pure-Aion zero-GC HTTP/1.1 webserver (`std/http` + `region req_arena`, `0` Perceus RC leaks).
- `apps/aion-land/` — Pure-Aion `aion.land` vertical slice (`aionweb` + verified realms + pure `std/ml` `/r/ai` + deterministic SHA-256 state root replay + `gnoprove` export).
- `docs/index.html` + `examples/` — **Aion by Example** (40 runnable, live-verified `.ao` lessons).
- `eval/verify.sh` + `eval/tests/*.ao` — Multi-gate verification oracle.
