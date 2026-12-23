# Aion Agent Skills

This directory ships native, model-agnostic **Agent Skills** (`SKILL.md` files) so coding agents can write, test, and formally verify Aion (`.ao`) code out of the box — without vendor lock-in or manual syntax coaching.

| Skill | File | When to Load |
| :--- | :--- | :--- |
| **`aion`** | [`aion/SKILL.md`](aion/SKILL.md) | Writing, building, testing, and debugging `.ao` code (`mut`/CoW, capabilities, prelude `Result`/`Option`/`?`/`??`/`@derive`, capitalized exports, Perceus 0-leak tests, `aionc` CLI & MCP sandbox) |
| **`aion-verify`** | [`aion-verify/SKILL.md`](aion-verify/SKILL.md) | Authoring/repairing formal specs (`requires`/`ensures`/`invariant`/`decreases`/`nopanic`/`ghost`/`lemma`), reading JSON SMT/Viper counterexamples, running Tier-2 dual-backend Viper & Lean 4 export, Ed25519 `.cert.json` certificates, `prove-assist`, and `--viper-mutate` |

## How to Use with Your Coding Agent

- **Skill-aware agents (Antigravity, Claude Code, Codex, etc.):** Point your agent at this `skills/` directory (or copy `skills/aion/` and `skills/aion-verify/` into your project's or global skills folder).
- **Generic agents / system prompts:** Include [`aion/SKILL.md`](aion/SKILL.md) (and [`aion-verify/SKILL.md`](aion-verify/SKILL.md) for verification tasks) in context alongside [`SYNTAX.md`](../SYNTAX.md) or [`SPEC.md`](../SPEC.md).
- **Live execution & verification loop:** Pair these skills with Aion's zero-Docker stdio MCP sandbox:
  ```bash
  aionc mcp-sandbox --dir-ro . --dev --print-config
  ```
  See [`docs/SANDBOX.md`](../docs/SANDBOX.md) for the ready-to-paste `.mcp.json` configuration.
