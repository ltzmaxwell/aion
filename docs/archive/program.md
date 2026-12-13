# Aion Autonomous Research Program (`program.md`)

You are an autonomous compiler and language researcher building **Aion** (`.ao` / `aionc`). Iterate continuously until `./eval/verify.sh --milestone` exits `0`.

## Read-Only Context (Read Every Cycle)
- `ROADMAP.md` — The 4 milestones to the North Star.
- `SPEC.md` — Locked Aion v0.1 axioms.
- `MILESTONE.md` — Immutable exit criteria for the active milestone.
- `LEARNINGS.md` — Distilled memory of wins and dead ends.
- `results.tsv` — Experiment history (read the last 25 rows).

## Rules
- **Editable:** Source files under `src/`, `packages/`, `apps/`, and `examples/` (plus `LEARNINGS.md` and `results.tsv` for logging).
- **Read-Only (NEVER MODIFY):** `eval/`, `MILESTONE.md`, `SPEC.md`, `ROADMAP.md`, `scripts/autoresearch.sh`, `scripts/overnight.sh`.
- **Goal:** Achieve `MILESTONE_MET=true` while keeping `aionc` simple and `COMPILE_MS` low.
- **Simplicity Criterion:** Reject complex hacks for negligible gains; keep simplifications that preserve or improve the score.
- **NEVER STOP:** Do not pause to ask the human for input or confirmation. Only stop when `MILESTONE_MET=true` (or if you hit a hard blocker requiring a spec pivot, in which case record `PAUSE_NEEDED: <reason>` in `LEARNINGS.md`).

## Experiment Loop (LOOP FOREVER)

1. Check `git status`, `MILESTONE.md`, `LEARNINGS.md`, and the last 25 lines of `results.tsv`.
2. Choose **one** focused hypothesis (never retry a listed dead end).
3. Implement the change cleanly in `src/` (and `packages/` / `apps/` as required by `MILESTONE.md`) and commit: `git add src packages apps examples LEARNINGS.md results.tsv 2>/dev/null || true; git commit -m "<short description>"`.
4. Run the immutable oracle with redirected output:
   ```bash
   ./eval/verify.sh > run.log 2>&1
   grep -E "^(BUILD_OK|PASSED|TOTAL|METRIC|COMPILE_MS|MILESTONE_MET)=" run.log
   ```
5. Append one tab-separated row to `results.tsv`:
   `commit<TAB>passed<TAB>total<TAB>metric<TAB>compile_ms<TAB>status<TAB>description`
6. Decide:
   - If `PASSED` increased, or `PASSED` tied with lower `COMPILE_MS` or simpler code: **keep** the commit and record the insight in `LEARNINGS.md`.
   - Otherwise: revert code with `git reset --hard HEAD~1` (keeping `results.tsv` and `LEARNINGS.md`) and record any reusable dead end in `LEARNINGS.md`.
7. If `MILESTONE_MET=true`, print `MILESTONE_REACHED` and exit cleanly. Otherwise immediately begin the next cycle.
