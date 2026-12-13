# Aion

A native, zero-GC, capability-isolated, gradually-verified programming language — built so a function's signature tells you (and the compiler enforces) **what it can touch**, **how it mutates memory**, and **what it proves**.

- **Extension:** `.ao`
- **Compiler CLI:** `aionc`
- **License:** [GNO Network General Public License (GNGL v6)](LICENSE.md) (see [NOTICE](NOTICE))
- **Core Design ([`DESIGN.md`](DESIGN.md)):**
  1. **Capability tickets for side effects** (`OS`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `IO` rooted in `func main(os OS)` / `caps strict` in `aion.mod`, kernel-enforced `openat(O_NOFOLLOW)` `Dir` sandboxing, supply-chain defense across imported packages).
  2. **Determinism by default** (no ticket = pure & replayable; sorted `Map[K, V]`; deterministic `os.rand_seeded(seed)`).
  3. **Mutable value semantics without `'a` lifetimes** (second-class non-escaping borrows, CoW `[]T`/`Map[K, V]`, `with [mut]` zero-copy scoped projections, `Ref[T]` runtime exclusivity, zero-GC Perceus RC).
  4. **Gradual, honest verification** (`requires`/`ensures` → runtime checks → built-in `QF_LIA` → Z3 → content-addressed SHA-256 `.cert.json` verifiable via `aionc verify-cert`, checked trapping integer arithmetic, explicit prover-tier reporting via `aionc check --report`).
  5. **Tool-first diagnostics** (`--json` error codes, spans, concrete SMT counterexamples, and suggested fixes), built-in LSP (`aionc lsp`) + VS Code extension (`editors/vscode/`), deterministic chaos simulator (`aionc sim`), and zero-Docker MCP sandbox (`aionc mcp-sandbox`).

## Quick Start

Requires Go 1.22+ and a C11 compiler (`clang`, `cc`, or `gcc`).

```bash
# Build ./bin/aionc
make build

# Run the Go compiler/runtime test suite and Aion stdlib tests (0 Perceus RC leaks enforced)
make test

# 1. Zero-Docker AI Agent Sandbox + built-in MCP Server (docs/SANDBOX.md)
bash scripts/demo_sandbox.sh
./bin/aionc mcp-sandbox --dir . --allow-caps=io,dir-ro

# 2. Proof-Guided Optimizations (write proofs -> compiler deletes redundant checks, 1.6x–2.2x faster)
./bin/aionc check --report-elided src/stdlib/crypto
python3 scripts/bench_proof_opt.py

# 3. Deterministic & Verifiable AI Inference (bit-exact 2-node pipeline + zero-ZK 1-layer fraud proof)
./bin/aionc sim --seeds 1..50 --drop-bps 1500 --delay-ms 5..30 apps/llm-verify-sim/main.ao

# Run any Aion example directly (auto-proves imported std/* and packages/*)
./bin/aionc run examples/01_hello.ao
./bin/aionc run examples/39_merkle_avl.ao

# Verify all 39 Aion-by-Example lessons
make examples

# Launch the interactive local web playground (Learn Aion guide + live compiler/prover)
make playground
# -> open http://127.0.0.1:8080/
```

## Standard Library (`src/stdlib/`)

Batteries-included pure-Aion standard library with zero-GC Perceus RC and `0 leaks` enforced by `aionc test src/stdlib/...`:

- **Core & Data:** `errors`, `result`, `slices`, `maps`, `sort`, `collections` (Heap, Deque, Set, LRU), `avl` (persistent Merkle AVL), `bigint`, `rand`
- **Text & Formats:** `strings`, `bytes`, `utf8`, `unicode`, `strconv`, `fmt`, `regexp`, `template`, `mime`, `encoding/json`, `encoding/csv`, `encoding/base32`, `encoding/pem`, `base64`, `hex`, `binary`, `toml`, `proto`
- **Systems & I/O:** `os`, `fs`, `path`, `io`, `bufio`, `exec`, `flag`, `log`, `time`, `context`, `sync`, `compress`, `testing`
- **Networking & Crypto:** `net` (TCP, UDP, Unix sockets, IP), `http`, `ws`, `url`, `tls` (TLS 1.3), `crypto` (Ed25519, AES-GCM, X.509, Bech32), `hash` (SHA-256/512, BLAKE3)
- **Math & ML:** `math`, `math/bits`, `ml` (pure-Aion tensors)

## Ecosystem Projects

- **`aion.land`** *(standalone repository, GNGL + TM2 Apache-2.0)* — Pure-Aion implementation of the `gno.land` blockchain stack (`packages/gnovm` + `packages/tm2` + `packages/aionland` + `gnoland` / `gnoweb` / `gnokey`), maintained separately to preserve upstream `gnolang/gno` licensing.

## Documentation & Layout

- `docs/SANDBOX.md` + `scripts/demo_sandbox.sh` — **Zero-Docker AI Agent Sandbox & MCP Server** (`aionc sandbox`, `aionc mcp-sandbox`).
- `docs/PROOF_OPT.md` + `scripts/bench_proof_opt.py` — **Proof-Guided Speedups** (`--report-elided`, 1.6x–2.2x speedup, 0 `unsafe`).
- `docs/CHAOS_SIM.md` — **Deterministic Chaos Simulator** (`aionc sim` with virtual clock, fault injection, and auto-shrinker).
- `docs/VERIFIABLE_AI.md` + `apps/llm-verify-sim/` — **Deterministic & Verifiable AI Inference** (bit-exact 2-node pipeline + zero-ZK 1-layer fraud proof).
- `docs/GUIDE.md` — **Learn Aion (8-Chapter Quick Start for Go Developers)** — read offline or interactively via `make playground`.
- `docs/MEMORY_MODEL.md` — **Memory Models (Basics → Go, Rust, and Aion)**.
- `DESIGN.md`, `SPEC.md`, `SYNTAX.md`, `HOW_IT_WORKS.md`, `BENCHMARKS.md`, `ROADMAP.md` — Language specification, architecture, benchmarks, and roadmap.
- `packages/nn/` + `packages/llm/` — Pure-Aion neural network & verifiable transformer inference/training engine (`apps/aion-train`, `apps/aion-serve`, `apps/llm-verify-sim`).
- `apps/aion-http/` — Pure-Aion zero-GC HTTP/1.1 webserver (`std/http` + `region req_arena`, `0` Perceus RC leaks).
- `editors/vscode/` — First-class Aion VS Code extension powered by `aionc lsp`.
- `docs/index.html` + `examples/` — **Aion by Example** (39 runnable, live-verified `.ao` lessons).

## License

Aion is licensed under the [GNO Network General Public License (GNGL v6)](LICENSE.md), including the gno.land Strong Attribution terms. Built on [gno.land](https://gno.land). See [NOTICE](NOTICE) for third-party attributions.
