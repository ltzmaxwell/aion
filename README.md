<p align="center">
  <img src="docs/assets/aion-mascot.png" alt="Aion Mascot" width="168" />
</p>

<h1 align="center">Aion</h1>

<p align="center">
  <a href="https://github.com/ltzmaxwell/aion/actions/workflows/ci.yml"><img src="https://github.com/ltzmaxwell/aion/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="LICENSE.md"><img src="https://img.shields.io/badge/License-GNGL%20v6-blue.svg" alt="License: GNGL v6" /></a>
</p>

<p align="center">
  <strong>An AI-era native, zero-GC, capability-isolated, gradually-verified systems language.</strong>
</p>

> **Attribution & License:** Built on [**gno.land**](https://gno.land) · Licensed under the **GNO Network General Public License (GNGL v6)**, including the **gno.land Strong Attribution** terms — see [`LICENSE.md`](LICENSE.md) and [`NOTICE`](NOTICE).

Aion is built so a function's signature tells both humans and coding agents — and the compiler enforces — **what it can touch**, **how it mutates memory**, and **what mathematical invariants it proves**, bridging Go-like readability and Rust-class memory/alias discipline with zero `'a` lifetime annotations.

```go
package main

// Verified at compile time: every return path satisfies `ensures` under `requires`.
// Proven bounds also let the compiler elide redundant runtime checks (0 `unsafe`).
func clamp(x, lo, hi i64) i64
    requires lo <= hi
    ensures  result >= lo && result <= hi
{
    if x < lo { return lo }
    if x > hi { return hi }
    return x
}

// Capability signature: `roll_pair` can ONLY touch `Rand` — never files, network, or wall clock.
func roll_pair(r Rand) i64 {
    return r.range(1, 7) + r.range(1, 7)
}

func main(os OS) i64 {
    io := os.io()
    r  := os.rand_seeded(42)       // deterministic replay by default
    d  := os.dir("examples")       // kernel openat(O_NOFOLLOW) sandboxed directory

    _ = io.println("clamp=" + i64_to_str(clamp(-3, 0, 10)) +
        " roll=" + i64_to_str(roll_pair(r)) +
        " exists=" + i64_to_str(d.exists("01_hello.ao")))
    return 0
}
```

---

## Why Aion?

| Pillar | What Aion Enforces |
| :--- | :--- |
| **Capability Isolation** | No ambient authority. Side effects require non-forgeable tickets (`OS`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `IO`) rooted in `func main(os OS)` and enforced across imported packages (`caps strict` in `aion.mod`). `Dir` uses kernel `openat(O_NOFOLLOW)` to block `../` and symlink escapes. |
| **Zero-GC Memory Without `'a`** | Mutable value semantics (`mut`, CoW `[]T` and `Map[K, V]`, scoped `with [mut]` projections, `Ref[T]` runtime exclusivity) backed by **Perceus reference counting** — single-threaded non-atomic RC by default (~4× faster) and automatic C11 atomics when concurrency is used. `aionc test` enforces `0 leaks` at exit. |
| **Gradual, Honest Verification** | Inline `requires`, `ensures`, `invariant`, `forall`/`exists`, zero-cost `ghost`/`lemma` inductive proofs, recursive `Ref[T]` separation-logic predicates (`unfold`/`fold` + O(1) persistent `wildcard` trees), interface Liskov refinement, closure contracts, `Mutex[T]`/`Chan[T]` resource invariants, and `@secret` non-interference (`E109_SECRET_FLOW_LEAK`) discharge through a fast Tier-1 `QF_LIA`/Z3 prover and a **standalone native Viper IVL Tier-2 frontend** (`aionc emit-vpr`, `aionc check --viper`, `aionc prove-assist`) supporting zero-Docker native Silicon **and** native Carbon/Boogie dual-backend cross-verification (`aionc viper-setup --all`, `--viper-backend both`, `aionc viper-daemon`; macOS Seatbelt OS-confined, Linux clean-env + `Setpgid`), Z3 counterexamples, vacuity & Strict-AI gates, SARIF 2.1.0, native AST spec mutation testing (`--viper-mutate`), independent proof export (`--export-smt2`, zero-`sorry` `--export-lean --verify-lean` for the pure linear fragment checked by the Lean 4 kernel with zero Mathlib), and Ed25519-signed content-addressed `.cert.json` verification (`aionc cert keygen`, `aionc verify-cert --pubkey --offline`, `aionc mod verify --viper`). Unproven obligations stay runtime-checked and are reported openly (`aionc check --report`). Proof-guided check elision removes proven bounds, overflow, div-by-zero, non-null, postcondition, and loop-invariant checks (`--no-proof-opt` to disable, opt-in `--viper-opt`; tested by comparing random programs with and without removed checks, see [`docs/PROOF_OPT.md`](docs/PROOF_OPT.md)). |
| **Determinism & Chaos Sim** | Pure functions have no hidden I/O; `Map[K, V]` is canonically sorted; seeded randomness replays bit-for-bit. Built-in `aionc sim` *(experimental)* runs seeded multi-node fault injection (packet drops, delays, partitions, WAL crashes) with automatic minimal-reproducer shrinking. |
| **Zero-Docker Sandbox & MCP Server** | Capability-isolated runner (`aionc sandbox`) and stdio MCP server (`aionc mcp-sandbox`) with 3-layer defense: fail-closed compile-time allowlist & fixed-root `std/*` imports, generational `Dir`/`Net` fd tables + pinned `openat(O_NOFOLLOW)` + Perceus memory caps, and OS kernel confinement (macOS Seatbelt / Linux `seccomp-bpf` + Landlock LSM + `setrlimit` + process-group kill). *(Not yet externally security-audited.)* Ships as a single zero-dependency Go binary (`aionc`) with `--json` SMT counterexamples, built-in LSP (`aionc lsp`), and a VS Code extension (`editors/vscode/`). |

---

## 3 Reproducible Showcases (Zero Docker)

See what Aion actually enforces and measures on your own machine — each showcase runs end-to-end with a single `make` target:

| Showcase | Command | What It Proves Live | Guide |
| :--- | :--- | :--- | :--- |
| **A — Verified Financial Clearing Core** *(~30s, zero JVM)* | `make build && make showcase` | 4 realistic AI draft bugs caught with Z3 counterexamples / alias / cap errors, 65/65 proven cert + tamper rejection, 105 proof-opt elisions (`0 unsafe`), 2M-order live parity benchmark vs. Go & Rust | [`docs/SHOWCASE.md`](docs/SHOWCASE.md) |
| **B — 60s Zero-Docker MCP Agent Sandbox** *(~10s, zero JVM)* | `make showcase-sandbox` | Real stdio JSON-RPC 2.0 `aionc mcp-sandbox` server blocking 7 red-team attacks across compile-time allowlists, `openat(O_NOFOLLOW)`, 4 MB Perceus caps, OS kernel confinement (Seatbelt / Linux Landlock+`seccomp-bpf`), and Z3 proof gating + copy-paste `.mcp.json` | [`docs/SANDBOX.md`](docs/SANDBOX.md) · [`docs/SECURITY_THREAT_MODEL.md`](docs/SECURITY_THREAT_MODEL.md) |
| **C — Multi-Package Custody Vault + GnoSight Bridge** | `make showcase-custody` *(or `--fast`)* | 6 static/formal attacks blocked (`@secret`, ghost, Liskov, `Mutex`, `Chan`, `seq_sum` conservation), Ed25519 offline proof supply chain (6–35 ms verify), `--viper-opt` elision, and Radical-Honesty `aion/cert/v1` export into [`GnoSight`](https://github.com/ltzmaxwell/gnosight) | [`docs/SHOWCASE_CUSTODY_GNOSIGHT.md`](docs/SHOWCASE_CUSTODY_GNOSIGHT.md) |

---

## Quick Start

**Option A — Prebuilt Nightly Binary (macOS & Linux, verifies `SHA256SUMS.txt`, requires a system C11 compiler `clang`/`cc`/`gcc`):**

```bash
curl -fsSL https://raw.githubusercontent.com/ltzmaxwell/aion/main/scripts/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"

# Scaffold a verified project (aion.mod, proven core/vault.ao, 0-leak tests, CI, MCP hint)
aionc init my-verified-app && cd my-verified-app
aionc check --strict-caps --report ./core && aionc test --strict-caps ./core && aionc run --dev main.ao
```

**Option B — Build From Source** *(Go 1.22+ and a C11 compiler; optional `z3` in `PATH` for Tier-2 SMT)*:

```bash
# 1. Build the compiler (./bin/aionc, zero external Go dependencies)
make build

# 2. Run the compiler/runtime test suite + all 60 stdlib test suites in parallel (0 RC leaks enforced)
make test

# 3. Run an example (fast dev compile via --dev, or default -O2)
./bin/aionc run --dev examples/07_contracts.ao
./bin/aionc run examples/39_merkle_avl.ao

# 4. Run anti-red-team Go coverage-guided fuzzers (4 targets, ~700k execs in ~25s)
make fuzz

# 5. Start a new verified project with reproducible `aion.lock` dependencies
./bin/aionc init ./myservice --module example.com/myservice
./bin/aionc mod get example.com/lib@v0.1.0 --url <git-repo-url> ./myservice
./bin/aionc mod verify ./myservice/main.ao
```

**Using Aion with Coding Agents (`skills/` + MCP):**

Point any coding agent (Antigravity, Claude Code, Codex, Cursor, etc.) at [`skills/`](skills/README.md) — shipping [`skills/aion/SKILL.md`](skills/aion/SKILL.md) (language, `mut`/CoW, capabilities, `aionc` workflow) and [`skills/aion-verify/SKILL.md`](skills/aion-verify/SKILL.md) (contracts, JSON counterexample self-repair, Tier-2 Viper, `ghost`/`lemma`, `.cert.json`, `--viper-mutate`) — and pair it with `aionc mcp-sandbox --dir-ro . --dev --print-config` for live zero-Docker verification.

### Try the Standout Features

```bash
# Flagship Case Study 1: AI-Authored Financial Clearing Engine vs. Go & Rust (docs/CASE_STUDY_AI_CLEARING.md)
# Verifies 4 static AI bug rejections (E302+counterexample, E301, E102, E107/E108),
# 65/65 proven core cert + tamper check, 105 proof-opt elisions, ASan+UBSan, and Aion/Go/Rust parity:
bash case-studies/clearing-engine/verify.sh

# Flagship Case Study 2: Multi-Tenant Zero-Leak Custody Vault & AI Treasury Gateway (docs/CASE_STUDY_CUSTODY_VAULT.md)
# Unifies ghost/lemma supply conservation, recursive Ref[AuditEntry] predicates, Liskov interfaces,
# closure contracts, Mutex/Chan invariants, @secret non-interference, Ed25519 offline certs,
# stock z3 --export-smt2 unsat, --export-lean, prove-assist synthesis, and --viper-opt elisions:
bash case-studies/custody-vault/verify.sh

# Whole-package Tier-2 Silicon verification across 59 of 60 stdlib packages (ZERO --viper-fn filtering — every non-aborting stdlib package incl. std/tls, std/crypto, std/https, std/tls/sys, std/http, std/html, std/sqlite, std/ml, std/avl, std/hash, std/bigint, std/compress, std/http/wire, std/net, std/time, std/bytes, std/ws, std/cap, std/utf16, std/cmp; std/testing excluded only for intentional-abort Fail/Eq* helpers, with its 14 non-aborting TestCtx/Bench/ForAll functions verified separately):
bash scripts/verify_stdlib_viper.sh

# Quick Go tests while you work (no real Viper runs, fewer random programs); run `make test-go` before a pull request
make test-quick

# Full Core Verification Gate (zero experimental/ML/Docker dependencies)
make core-verify

# Reproducible 4-Way Cross-Language Benchmarks: Aion vs Go vs Rust vs C11 (BENCHMARKS.md)
python3 scripts/bench_compare.py --smoke
python3 scripts/bench_compare.py --runs 5

# Canonical formatting, version metadata, lockfile tidy & dependency cert verification
./bin/aionc version
./bin/aionc fmt --check eval/conformance/pkg_demo/ benchmarks/
./bin/aionc mod tidy ./myservice
./bin/aionc mod verify case-studies/clearing-engine/v2_proven_core/main.ao

# Zero-Docker AI Agent Sandbox & MCP Server (docs/SANDBOX.md · docs/SECURITY_THREAT_MODEL.md)
make showcase-sandbox
./bin/aionc mcp-sandbox --dir-ro . --dev --print-config

# Export Ed25519-verified `.cert.json` to GnoSight `aion/cert/v1` (docs/SHOWCASE_CUSTODY_GNOSIGHT.md)
make showcase-custody
./bin/aionc cert export-gnosight --pkg-path gno.land/r/ltzmaxwell/clearing --pubkey org.pub -o clearing.gnosight.json clearing.cert.json

# Proof-Guided Optimization report & benchmark (docs/PROOF_OPT.md)
./bin/aionc check --report-elided src/stdlib/crypto
python3 scripts/bench_proof_opt.py

# Native Tier-2 Viper Verification (Zero-Docker Silicon + Carbon/Boogie + Lean 4 pure-linear kernel; macOS Seatbelt / Linux clean-env+pgid)
./bin/aionc viper-setup --all      # installs isolated JRE + viperserver.jar + self-contained Boogie + Lean 4 into ~/.aion/solver/
./bin/aionc viper-doctor
./bin/aionc check --viper --viper-backend both examples/40_viper_native.ao
./bin/aionc check --viper --viper-backend both examples/41_ghost_lemmas.ao
./bin/aionc check --export-lean /tmp/CustodyPolicy.lean --verify-lean case-studies/custody-vault/v2_proven_core/policy
./bin/aionc check --strict-caps --viper --viper-mutate --viper-mutate-limit 8 case-studies/clearing-engine/v2_proven_core/clearing  # bounded (~30-60s; omit limit for full exhaustive sweep)
./bin/aionc prove-assist --mutate-suggest path/to/file.ao

# Verify all 43 Aion-by-Example lessons
make examples

# Launch the interactive local web playground (9-chapter Learn Aion guide incl. Showcase A live counterexample + prover)
make playground
# -> http://127.0.0.1:8080/
```

---

## Standard Library (`src/stdlib/`)

60 stdlib packages (all 60 with `*_test.ao` suites verified for `0 leaks` by `aionc test src/stdlib/...`; 59 of 60 whole-package Viper Silicon verified via `scripts/verify_stdlib_viper.sh`, with `std/testing` excluded solely for its intentional-abort `Fail`/`Eq*` assertion helpers and its 14 non-aborting `TestCtx`/`Bench`/`ForAll` functions verified separately):

| Category | Packages |
| :--- | :--- |
| **Core & Data** | `errors`, `result`, `slices`, `maps`, `sort`, `collections` (Heap, Deque, Set), `avl` (persistent Merkle AVL), `bigint`, `rand`, `simd` (proof-verified safe NEON/SSE2 SIMD), `cap` (capability wrappers) |
| **Text & Formats** | `strings`, `bytes`, `utf8`, `unicode`, `strconv`, `fmt`, `regexp`, `template`, `mime`, `encoding`, `encoding/json`, `encoding/csv`, `encoding/base32`, `encoding/pem`, `base64`, `hex`, `binary`, `toml`, `proto` |
| **Systems, I/O & Storage** | `os`, `fs`, `path`, `io`, `bufio`, `exec`, `flag`, `log`, `time`, `context`, `sync`, `compress`, `testing`, `sqlite` (capability-isolated in-memory/snapshot & Dir-confined on-disk ACID SQLite3) |
| **Networking & Crypto** | `net` (TCP, UDP, Unix sockets, IP), `http`, `http/wire` (pure Viper-verified RFC 9112 parser/framer), `https` (production TLS 1.3 via OpenSSL 3), `tls/sys` (OpenSSL 3 bindings), `ws`, `url`, `tls` (experimental pure-Aion TLS 1.3), `crypto` (experimental: Ed25519, AES-GCM, X.509, Bech32), `hash` (SHA-256/512, BLAKE3) |
| **Math & ML** | `math`, `math/bits`, `ml` (pure-Aion tensors) |

---

## Built with Aion

- **[`gnoland-aion`](https://github.com/ltzmaxwell/gnoland-aion)** *(standalone repo, GNGL v6 + TM2 Apache-2.0)* — **The Reth to `gno.land`'s Geth** (not a separate chain or token): a pure-Aion, zero-GC second client & differential testbed for [`gno.land`](https://gno.land) (`GnoVM` + `Tendermint2` BFT2 + `gnoland` / `gnoweb` / `gnokey`), running live 4-node (`2 Go + 2 Aion`) mixed BFT2 consensus.
- **[`GnoSight`](https://github.com/ltzmaxwell/gnosight)** *(standalone repo)* — GnoVM static IR X-Ray, on-chain honest formal-proof registry (`aion/cert/v1` & `gnoprove/cert/v2`, auto-downgrading unchecked premises to `PARTIAL`), native `GNOT` commit-reveal counterexample bounties, and an interactive **Aion → Gno Certified Lab** web workbench.
- **[`GnoCast`](https://github.com/ltzmaxwell/gnocast)** *(standalone repo)* — Native `gno.land` prediction market protocol (128-bit FPMM, UMA-style optimistic bond oracle, React + Adena UI) integrating an optional fail-closed **Aion Verifiable AI Proposer** *(uses Aion's experimental deterministic ML/LLM worker with 28-layer Merkle trace receipts)*.
- **`apps/aion-http/`** *(in this repo)* — Zero-GC HTTP/1.1 webserver built on `std/http` and request-scoped `region` arenas.
- **`packages/nn/` & `packages/llm/`** *(experimental, in this repo)* — Pure-Aion neural network & verifiable transformer training/inference engine (`apps/aion-train`, `apps/aion-serve`, `apps/llm-verify-sim`).

---

## Documentation

| Guide | Description |
| :--- | :--- |
| [`docs/SHOWCASE.md`](docs/SHOWCASE.md) | **3-Minute Reproducible Showcase:** one-command walkthrough (`make showcase`), exact AI bug rejections vs. Go/Rust, live 2M-order comparison, honest boundaries & Red-Team Challenge |
| [`docs/CASE_STUDY_AI_CLEARING.md`](docs/CASE_STUDY_AI_CLEARING.md) | **Flagship Case Study 1:** AI-authored financial clearing engine — spec boundary, 4 compiler counterexample catches, verified `.cert.json`, and head-to-head Go/Rust comparison |
| [`docs/CASE_STUDY_CUSTODY_VAULT.md`](docs/CASE_STUDY_CUSTODY_VAULT.md) | **Flagship Case Study 2:** Multi-tenant zero-leak custody vault & AI treasury gateway — unifying ghost/lemma conservation, recursive `Ref[T]` predicates, Liskov interfaces, closures, `Mutex`/`Chan` invariants, `@secret`, Ed25519 offline certs, `--export-smt2` (`z3 unsat`), `--export-lean`, `prove-assist`, and `--viper-opt` |
| [`docs/CASE_STUDY_PROTOCOL_CORE.md`](docs/CASE_STUDY_PROTOCOL_CORE.md) | **Flagship Case Study 3:** Formally verified protocol cores (Tendermint2/HotStuff BFT safety + quorum intersection, Uniswap v2 nonlinear AMM DEX `k' >= k` & LP conservation, persistent Merkle AVL tree with LL/LR/RR/RL balance, BST & SHA-256 root proofs) — dual-backend `silicon+carbon` (70 fns, 348 Viper VCs), 9 Lean 4 zero-`sorry` kernel proofs, 7 stock `z3 unsat` VCs, 6 red-team exploits rejected, and 16 compiler/prover UX improvements |
| [`BENCHMARKS.md`](BENCHMARKS.md) | Honest, reproducible 4-way cross-language benchmarks (`Aion` vs `Go` vs `Rust` vs `C11`) |
| [`COMPATIBILITY.md`](COMPATIBILITY.md) | Versioning policy, platform support tiers, and pre-`v1.0` compatibility contract |
| [`docs/GO_ALIGNMENT.md`](docs/GO_ALIGNMENT.md) | Section-by-section alignment matrix mapping Go's Spec (`go.dev/ref/spec`) and Memory Model (`go.dev/ref/mem`) onto `SPEC.md` |
| [`docs/DIFFERENCES_FROM_GO.md`](docs/DIFFERENCES_FROM_GO.md) | Porting from Go: what looks the same and acts differently, each example run on both |
| [`docs/MIGRATION.md`](docs/MIGRATION.md) | Moving code from `v0.8.0-dev` or earlier to `v0.1.0-dev` |
| [`DESIGN.md`](DESIGN.md) | Core design charter, the 5 language laws, and compiler pipeline |
| [`docs/GUIDE.md`](docs/GUIDE.md) | **Learn Aion** — 9-chapter quick start (`Chapters 0–8`) for Go developers (also interactive via `make playground`) |
| [`docs/MEMORY_MODEL.md`](docs/MEMORY_MODEL.md) | Stack/heap layout and Go vs. Rust vs. Aion memory management |
| [`docs/SANDBOX.md`](docs/SANDBOX.md) · [`docs/SECURITY_THREAT_MODEL.md`](docs/SECURITY_THREAT_MODEL.md) | **Showcase B:** Zero-Docker AI Agent Sandbox, stdio MCP Server (`--print-config`), 3-layer security threat model, and red-team matrix (`make showcase-sandbox`) |
| [`skills/`](skills/README.md) | **Native Agent Skills:** model-agnostic [`skills/aion/SKILL.md`](skills/aion/SKILL.md) and [`skills/aion-verify/SKILL.md`](skills/aion-verify/SKILL.md) so coding agents write, test, and prove Aion code out of the box |
| [`docs/SHOWCASE_CUSTODY_GNOSIGHT.md`](docs/SHOWCASE_CUSTODY_GNOSIGHT.md) | **Showcase C:** Multi-package Custody Vault proof supply chain, Ed25519 offline verification, and `aionc cert export-gnosight` Radical-Honesty `aion/cert/v1` bridge into [`GnoSight`](https://github.com/ltzmaxwell/gnosight) (`make showcase-custody`) |
| [`docs/RULE_TABLE.md`](docs/RULE_TABLE.md) | What each tool (compiled C, constants, built-in prover, Viper, Gno, SMT, Lean) answers for each rule of `SPEC.md` |
| [`docs/PROOF_OPT.md`](docs/PROOF_OPT.md) | Proof-guided check elision (`--report-elided`) |
| [`docs/CHAOS_SIM.md`](docs/CHAOS_SIM.md) | Built-in deterministic chaos simulator & fault shrinker (`aionc sim`) |
| [`docs/VERIFIABLE_AI.md`](docs/VERIFIABLE_AI.md) | Deterministic 2-node LLM inference + zero-ZK 1-layer fraud proof |
| [`SPEC.md`](SPEC.md) · [`SYNTAX.md`](SYNTAX.md) · [`HOW_IT_WORKS.md`](HOW_IT_WORKS.md) | Language specification, syntax reference, and compiler internals |
| [`ROADMAP.md`](ROADMAP.md) · [`examples/`](examples/README.md) · `editors/vscode/` | Roadmap, 43 live-verified `.ao` lessons, and VS Code extension with Viper CodeLens & Houdini Quick-Fix (`make vscode-install`) |

---

## Core Surface vs. Experimental

Aion keeps a small, verifiable **Core Surface** specified in [`SPEC.md`](SPEC.md) (backed by an automated conformance suite in `eval/conformance/`), while keeping research/unaudited components explicitly marked **Experimental**:

| Status | Components |
| :--- | :--- |
| **Core** | Core language syntax (`SPEC.md` §1–§8), Perceus RC + `mut`/CoW/`with [mut]`/`Ref[T]`/`region`, checked trapping arithmetic + `wrap_*`, capability tickets (`OS`, `IO`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `Exec`), `requires`/`ensures`/`invariant`/`proof_assert` + `.cert.json` + default proof-guided check elision, standalone native Viper IVL Tier-2 frontend (`emit-vpr`, `viper-setup`, `viper-daemon`, `viper-doctor`, `check --viper`, `verify-cert --viper`, `--viper-mutate`, `--viper-opt`), native C11 backend (`-g` DWARF source-line debugging, `--asan`/`--tsan`/`--cover`, `export "C"` + `--buildmode=c-archive\|c-shared`, `tools/debug/` GDB/LLDB pretty-printers), core CLI (`check`, `run`, `build`, `test`, `doc`, `audit`, `store`, `fmt`, `version`, `verify-cert`, `cert`, `emit-smt`, `emit-vpr`, `emit-gno`, `prove-assist`, `lsp`, `mod init\|get\|tidy\|graph\|verify`, `clean`), core stdlib (`std/{errors,result,slices,maps,sort,collections,avl,bigint,rand,simd,cap,strings,bytes,utf8,unicode,strconv,fmt,regexp,template,mime,encoding/*,base64,hex,binary,toml,proto,os,fs,path,io,bufio,exec,flag,log,time,context,sync,compress,testing,net,http,https,tls/sys,sqlite,ws,url,hash,math,math/bits}`). |
| **Pre-Audit Hardened** | `aionc sandbox` & `aionc mcp-sandbox` — 3-layer defense (fail-closed compile-time allowlist, hardened runtime handles, OS kernel confinement via Seatbelt / Linux Landlock+`seccomp-bpf`), **not yet externally security-audited** (see [`docs/SANDBOX.md`](docs/SANDBOX.md)). |
| **Experimental** | `std/tls` (fail-closed pinned trust anchor & X.509 chain verification enforced, **unaudited**), `std/crypto` (**unaudited**, not side-channel audited), GPU/accelerator & alternate lowering backends (`--target=metal`, `emit-metal`, `emit-mlir`, `emit-cuda`, `emit-ssa`, `@kernel`, `Tensor[...]`, `GPU` capability), `packages/llm` / `packages/nn` / `packages/rl` / `std/ml`, and `aionc sim` (deterministic chaos simulator). |

---

## Current Maturity

Aion is under active development. A few honest boundaries to know up front:

- **Backend:** `aionc` compiles `.ao` to portable C11 (`-O2 -std=c11 -ffp-contract=off`) via your system C compiler rather than LLVM directly. MLIR, Metal, and CUDA emitters are **experimental**.
- **Verification scope:** Static proofs cover linear integer arithmetic (`QF_LIA`), relational/bit-width bounds, and loop invariants (plus Z3 when installed). What is not proven is never silently assumed: it is tested at run time or listed as open by `aionc check --report`.
- **What "proven" means:** a proven `ensures` is true *whenever the function returns*.
  - It does not say that the function returns (the report lists separately which functions always end), nor that it never stops the program (`nopanic` says that).
  - It is as good as the prover. The built-in one is tested, not itself proven correct. `--viper` asks a second, separate prover, and the report names what it confirmed and what it did not.
  - `status: "proven"` covers the promises that are written down, not functions without any. `fully_proven` is true only when nothing in the file is left open.
  - `extern "C"` functions are taken at their word.
- **`nopanic` scope:** A `nopanic` function is proven never to stop the program, or the program is refused. Not covered: running out of memory or stack, being killed, and loops that never end. `extern "C"` functions are taken at their word, and the certificate says so (`SPEC.md` §7.1).
- **Security & crypto status:** `aionc sandbox` / `aionc mcp-sandbox` enforce compile-time policies, hardened runtime handles, and OS-level confinement (macOS Seatbelt; Linux `seccomp-bpf` + Landlock LSM; `setrlimit` + process-group kill), but have **not yet undergone an external security audit** (see [`docs/SANDBOX.md`](docs/SANDBOX.md)). `std/tls` (fail-closed certificate & chain verification) and `std/crypto` remain **experimental** and unaudited — do not use them as production TLS/cryptography.
- **Stability:** Aion is early (`v0.1.0-dev`). Core rules are written down in [`SPEC.md`](SPEC.md) and tested by CI, but they may still change; every breaking change gets a migration note (see [`COMPATIBILITY.md`](COMPATIBILITY.md)).

## Acknowledgments

Aion builds on foundational programming-language, memory-management, and formal-verification research and open-source tooling:

- **Perceus Reference Counting:** Alex Reinking, Ningning Xie, Leonardo de Moura, and Daan Leijen (*Perceus: Garbage Free Reference Counting with Reuse*, PLDI 2021, Microsoft Research / [Koka](https://koka-lang.github.io)).
- **Mutable Value Semantics:** Dave Abrahams, Dimitri Racordon, et al. (*Implementation Strategies for Mutable Value Semantics*, JOT 2022; [Hylo](https://www.hylo-lang.org) / Val) and [Swift](https://www.swift.org)'s Copy-on-Write value & exclusivity model.
- **Viper Verification Infrastructure:** Peter Müller, Malte Schwerhoff, Alexander J. Summers, and the Programming Methodology Group at ETH Zurich ([Viper](https://viper.ethz.ch): Silicon & Carbon/Boogie).
- **SMT & Proof Checkers:** [Z3](https://github.com/Z3Prover/z3) (Leonardo de Moura & Nikolaj Bjørner, Microsoft Research) and [Lean 4](https://lean-lang.org) (Leonardo de Moura, Sebastian Ullrich, et al.).
- **Languages & Capability Security:** [Go](https://go.dev), [Gno](https://gno.land) (`gnolang/gno`), and the object-capability security literature (Mark S. Miller et al.).
- **Embedded Primitives:** Go standard library `softfloat64` (BSD-3-Clause) and TweetNaCl (Daniel J. Bernstein et al., Public Domain) — see [`NOTICE`](NOTICE).

## License

Licensed under the [GNO Network General Public License (GNGL v6)](LICENSE.md), including the gno.land Strong Attribution terms. Built on [gno.land](https://gno.land). See [NOTICE](NOTICE) for third-party attributions.
