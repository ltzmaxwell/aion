# Aion

An AI-native, zero-GC, proof-carrying programming language for systems and ML training, built with an autonomous, non-stopping research harness.

- **Extension:** `.ao`
- **Compiler CLI:** `aionc`
- **North Star:** Train a decoder-only Transformer LLM end-to-end in pure Aion—zero GC, compile-time tensor shape & inline contract proofs, single-source MLIR lowering across CPU, CUDA, Metal, and Ascend NPU (`BiShengIR`).

## Files

- `apps/aion-llm/` — Pure-Aion v0.2 Transformer LLM CLI (trains on real text, exports BF16 `.safetensors`, generates text via `O(T)` KV cache).
- `apps/aion-http/` — Pure-Aion v0.2 zero-GC HTTP/1.1 webserver (`std/http` + `region req_arena`, `0` Perceus RC leaks).
- `apps/aion-land/` — Pure-Aion v0.2 `aion.land` vertical slice (`aionweb` + verified realms `r/bank`, `r/boards`, `r/vault`, `r/ai` + deterministic SHA-256 state root replay + `gnoprove` export).
- `docs/index.html` + `examples/` — **Aion by Example** (14 runnable, live-verified `.ao` lessons modeled after Go by Example; GitHub Pages ready).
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
