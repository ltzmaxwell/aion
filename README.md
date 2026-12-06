# Aion

An AI-native, zero-GC, proof-carrying programming language for systems and ML training, built with an autonomous, non-stopping research harness.

- **Extension:** `.ao`
- **Compiler CLI:** `aionc`
- **North Star:** Train a decoder-only Transformer LLM end-to-end in pure Aion—zero GC, compile-time tensor shape & inline contract proofs, single-source MLIR lowering across CPU, CUDA, Metal, and Ascend NPU (`BiShengIR`).

## Quick Start

```bash
# Build ./bin/aionc and ./bin/gnovm (certified pure-Aion GnoVM)
make build

# Run any Aion example directly (auto-proves imported std/* and packages/*)
./bin/aionc run examples/01_hello.ao
./bin/aionc run examples/39_merkle_avl.ao
./bin/aionc run examples/40_tm2_aionvm.ao

# Run, typecheck (#6344), or formally prove (gnoprove) any Gno file on pure-Aion GnoVM
./bin/gnovm run   packages/gnovm/tests/gnoprove/verified_vault.gno
./bin/gnovm prove packages/gnovm/tests/gnoprove/verified_vault.gno
./bin/gnovm prove packages/gnovm/tests/gnoprove/buggy_vault.gno
./bin/gnovm run   packages/gnovm/tests/files/zrealm_lend_helper.gno

# Run the vendored 2,284-file GnoVM + #6344 gocorpus test suite (or filter by name)
make gnovm-test
make gnovm-test FILTER=zrealm_ctw_
make gnovm-test FILTER=v3_ VERBOSE=1

# Launch the interactive local web playground (Aion examples + GnoVM corpus)
make playground
# -> open http://127.0.0.1:8080/
```

## Files

- `DESIGN.md` — Aion Design Charter: why Aion exists, the 5 non-negotiable design laws, target compiler pipeline (C11 + MLIR/LLVM + `emit-gno`), and honest maturity boundaries.
- `packages/gnovm/` + `packages/gnovm/tests/` — Pure zero-GC Aion GnoVM (`master` + `#6344` + `#6495` + `#6580` + embedded `gnoprove` prover, `449` proven obligations) with all **2,284 vendored corpus tests** (`files/`, `examples/`, `gocorpus/`, `gnoprove/`).
- `packages/tm2/` + `packages/aionland/` — Pure-Aion Tendermint2 BFT2 consensus, Amino/Ed25519/WAL/Merkle IAVL, and `aion.land` chain SDK.
- `apps/gnovm-runner/` — Standalone `./bin/gnovm` CLI (`run`, `check`, `prove`).
- `apps/aion-llm/` — Pure-Aion v0.2 Transformer LLM CLI (trains on real text, exports BF16 `.safetensors`, generates text via `O(T)` KV cache).
- `apps/aion-http/` — Pure-Aion v0.2 zero-GC HTTP/1.1 webserver (`std/http` + `region req_arena`, `0` Perceus RC leaks).
- `apps/aion-land/` — Pure-Aion v0.2 `aion.land` vertical slice (`aionweb` + verified realms + deterministic SHA-256 state root replay + `gnoprove` export).
- `docs/index.html` + `examples/` — **Aion by Example** (40 runnable, live-verified `.ao` lessons modeled after Go by Example; GitHub Pages ready).
- `scripts/playground.py` + `scripts/gnovm_test.py` — Local interactive web playground and Go-style GnoVM filetest runner.
- `HOW_IT_WORKS.md` — Architecture walkthrough, all 5 backends, and real code snippets + compiler outputs.
- `SYNTAX.md` — Complete one-page Aion v0.2 syntax (Go/Gno-evolved), `struct` types, proofs, `emit-gno` (`gnoprove`), builtins & CLI reference.
- `ROADMAP.md` — Milestones leading to the North Star.
- `SPEC.md` — Locked v0.1 language axioms.
- `MILESTONE.md` — Immutable exit criteria for the currently active milestone.
- `LEARNINGS.md` — Persistent distilled memory (`What Worked`, `Dead Ends`, `Next Hypotheses`).
- `program.md` — Non-stopping `LOOP FOREVER` protocol for the coding agent.
- `eval/verify.sh` + `eval/tests/*.ao` — Read-only multi-gate oracle.
- `scripts/autoresearch.sh` — Outer watchdog runner with configurable `AGENT_CMD`.

## Launch the Non-Stopping Loop

```bash
# Claude Code
AGENT_CMD='claude -p --dangerously-skip-permissions' ./scripts/autoresearch.sh

# Codex CLI
AGENT_CMD='codex exec --full-auto' ./scripts/autoresearch.sh

# Gemini CLI
AGENT_CMD='gemini -p --yolo' ./scripts/autoresearch.sh
```
