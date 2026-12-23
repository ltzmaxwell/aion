---
name: aion-verify
description: Author and repair Aion formal specifications (requires, ensures, invariant, decreases, nopanic, preserves, ghost/lemma), interpret JSON SMT and Viper counterexamples, run dual-backend Tier-2 Viper and Lean 4 export, emit Ed25519 .cert.json certificates, and audit spec strength with --viper-mutate and prove-assist.
---

# Aion Formal Verification & Proof-Repair Skill

Use this skill alongside `skills/aion/SKILL.md` whenever writing contracts, fixing proof failures (`E301`–`E315`), discharging Tier-2 Viper/Lean obligations, emitting or auditing `.cert.json` certificates, or verifying that an AI-authored specification is non-vacuous.

---

## 1. Two-Tier Verification Architecture

Know which backend discharges what before spending turns debugging:

| Tier | Command | What It Proves | Speed |
| :--- | :--- | :--- | :--- |
| **Tier 1 (Built-in + optional Z3)** | `aionc check --json --strict-caps --report <target>` | `QF_LIA` arithmetic, relational/bit-width bounds, bitmasks, scaled constant division, loop invariants, `nopanic`, `decreases`, `.cert.json`, default proof-guided check elision | ~4–30 ms/pkg |
| **Tier 2 (Native Viper IVL)** | `aionc check --viper --viper-incremental <target>` (`--viper-backend silicon\|carbon\|both`) | `forall`/`exists` quantifiers, `preserves`, recursive `Ref[T]` separation-logic predicates (`unfold`/`fold`), `ghost`/`lemma` structural induction, `Mutex`/`Chan` invariants, interface Liskov refinement, `@secret` non-interference, and second-opinion confirmation of Tier-1 proofs | ~140 ms warm (`--viper-incremental`), seconds cold |
| **Independent Export** | `aionc check --export-smt2 <f.smt2>` / `--export-lean <f.lean> --verify-lean` | Standalone `z3` SMT-LIB2 queries and zero-`sorry` Lean 4 kernel proofs for the supported pure linear fragment (zero Mathlib) | Fast |

Check local solver readiness anytime with `aionc viper-doctor` (install zero-Docker native Silicon + Carbon/Boogie + Lean 4 into `~/.aion/solver/` via `aionc viper-setup --all`).

---

## 2. Core Specification Clauses & Critical Rules

1. **Function Contracts**
   - `requires <expr>` — Precondition checked statically at call sites (`E301_CONTRACT_VIOLATION`) and enforced at runtime on entry.
   - `ensures <expr>` — Postcondition over `result` (or `r0`, `r1`, ... for multi-return) and entry-state `old(...)` expressions. Refuted postconditions return `E302_POSTCONDITION_UNPROVEN` with a concrete `counterexample`.
   - `preserves <expr>` — Static preservation clause checked by `--viper` (no runtime check; stays `tier2_pending` in Tier 1).
   - `decreases <expr>` — Non-negative integer termination measure on loops or recursive functions (`E315_DECREASES_FALSE` if provably non-decreasing or negative).
   - `nopanic` / `nopanic if <expr>` — Strict proof that **every** operation in the body (index, overflow, div/mod, shift, `nil`, `assert`, struct invariants, callees' `requires`) cannot trap; refused with `E314_NOPANIC_UNPROVEN` if any check remains unproven (no runtime fallback).

2. **Loop & Struct Invariants**
   - Loop `invariant <expr>` must hold on entry, on every iteration, and at every `break`/`continue` (`E308_INVARIANT_UNPROVEN`).
   - Struct `invariant (x) <expr>` is checked on construction, after field writes before whole-value use, on `mut` return, and on `with mut` exit.

3. **`proof_assert` vs. Plain `assert` (Common Trap)**
   - **Plain `assert(cond, "msg")`** is a **runtime test**, NOT a proof obligation (except inside `nopanic` or `--viper`). A function whose `assert` can fail can still report `status: "proven"`.
   - Use **`proof_assert(<expr>)`** when a fact must be statically proved (unproven `proof_assert` fails verification).

4. **Framing & Mutation Havoc**
   - Every write to a variable, field, slice element, `with mut` target, loop-modified variable, or `mut` call argument havocs stale facts mentioning that target.
   - In Tier-2 `--viper`, Viper only sees a called function through its `ensures` and a loop through its `invariant`. Always state preserved slice lengths (`invariant len(xs) == n`) and unchanged bounds explicitly in loop invariants.

5. **Radical Honesty / Anti-Cheating Rules for Agents**
   - **NEVER** delete or weaken a user-defined `ensures` or `nopanic` clause just to make `aionc check` pass.
   - **NEVER** add a contradictory `requires` (e.g., `requires x < 0 && x > 0`) — `--viper` rejects vacuous specs (`E311_VIPER_VACUOUS`) and bans `assume`/`inhale` injection (`E311_VIPER_STRICT_AI`).
   - Unproven obligations are **never silently assumed** — they remain runtime-checked and appear openly in `aionc check --report`.

---

## 3. Agent Proof Self-Repair Loop

Follow this exact loop whenever a proof fails:

```bash
# Step 1: Run machine-readable check
aionc check --json --strict-caps --report <target>
```

Inspect the JSON diagnostic:
```json
{
  "error_code": "E302_POSTCONDITION_UNPROVEN",
  "file": "vault.ao",
  "span": { "line": 7, "col": 5, "end_col": 44 },
  "message": "postcondition unproven in \"settle\"",
  "counterexample": { "amount": 1, "fee": 1, "balance": 0 },
  "suggested_edit": "strengthen requires or fix the return expression"
}
```

1. **Plug the `counterexample` values mentally into the code.**
   - If the counterexample exposes a **real bug** (e.g., checking `balance >= amount` instead of `balance >= amount + fee`, or missing overflow headroom), **fix the implementation**.
   - If the input is genuinely outside the function's domain (e.g., caller must ensure `lo <= hi`), **strengthen `requires`** (and verify all call sites still satisfy it).
   - If a loop loses facts across iterations, **add the missing loop `invariant`** (bounds on index, accumulator range, preserved `len(xs)`).
2. **Synthesize missing loop invariants or find weak postconditions automatically:**
   ```bash
   # Houdini loop-invariant synthesis (preview, or --apply to write)
   aionc prove-assist --fn <func_name> <file.ao>

   # Mutation-guided postcondition suggestions (finds under-specified ensures)
   aionc prove-assist --mutate-suggest <file.ao>
   ```
3. **Audit spec strength against realistic implementation bugs (Tier-2 Viper):**
   ```bash
   # Bounded AST mutation sweep (~30-60s); fails if a mutated buggy body still passes the spec
   aionc check --strict-caps --viper --viper-mutate --viper-mutate-limit 8 <pkgdir>
   ```
4. **Cross-verify critical packages on dual backends:**
   ```bash
   aionc check --strict-caps --viper --viper-backend both --report <pkgdir>
   ```

---

## 4. Ghost Code, Inductive Lemmas & Quantifiers (Tier-2 Viper)

`ghost` variables, `ghost { ... }` blocks, `@pure ghost func`, and `lemma` declarations are checked by `--viper`, verified for non-interference (`E306_GHOST_INTERFERENCE`), and erased to **0 bytes** in compiled C:

```aion
package main

@pure ghost func seq_sum(xs []i64, hi i64) i64
    requires hi >= 0 && hi <= len(xs)
    decreases hi
{
    if hi == 0 { return 0 }
    return seq_sum(xs, hi - 1) + xs[hi - 1]
}

lemma lemma_sum_update(a []i64, b []i64, idx i64, hi i64)
    requires len(a) == len(b) && idx >= 0 && idx < len(a) && hi >= 0 && hi <= len(a)
    requires forall k: i64 where k >= 0 && k < len(a) && k != idx: b[k] == a[k]
    ensures  hi <= idx ==> seq_sum(b, hi) == seq_sum(a, hi)
    ensures  hi > idx  ==> seq_sum(b, hi) == seq_sum(a, hi) + b[idx] - a[idx]
    decreases hi
{
    if hi > 0 {
        lemma_sum_update(a, b, idx, hi - 1)
    }
}
```

Use `forall i, v in xs: <expr>` for concise slice-element quantifiers, and `forall k: i64 where <guard>: <expr>` for index-range quantifiers.

---

## 5. Certificates, Proof-Guided Elision & Honest Boundaries

### Content-Addressed & Signed Certificates
```bash
# Generate Ed25519 keypair (org.key 0600, org.pub 0644)
aionc cert keygen -o org

# Emit & sign certificate
aionc check --strict-caps --emit-cert core.cert.json --sign-cert org.key ./core

# Verify offline cryptographically (sub-millisecond, no JVM/Z3)
aionc verify-cert --pubkey org.pub --offline ./core core.cert.json

# Verify transitive dependency graph + lockfile + certs
aionc mod verify --viper ./main.ao
```

### Proof-Guided Check Elision
- Enabled by default (`aionc check --report-elided <target>` to inspect counts; `--no-proof-opt` to keep every runtime check; opt-in `--viper-opt` to feed Viper-proven safety checks).
- Never trust elision blindly when debugging: if you suspect a prover/elision issue, compare `aionc run <file.ao>` against `aionc run --no-proof-opt <file.ao>`.

### Honest Meaning of "Proven" (Always Report Accurately)
- `status: "proven"` means all *written* obligations discharged; `fully_proven: true` additionally requires zero runtime-only or trusted functions.
- An `ensures` holds *whenever the function returns* (termination is reported separately via `always_ends_fns`; panic freedom requires `nopanic`).
- `nopanic` excludes OOM, stack overflow, OS signals, and non-termination; `extern "C"` functions are trusted (`trust_summary.trusted_nopanic`).
- **TCB boundary:** Aion verifies at source/HIR level and compiles through C11 + system `clang`/`gcc` (not verified machine code).

---

## 6. Verification Diagnostics Quick Table

| Code | Meaning & Action |
| :--- | :--- |
| `E301_CONTRACT_VIOLATION` | Call provably breaks callee's `requires` (or struct invariant / div-by-0). Guard the call or strengthen caller's `requires`. |
| `E302_POSTCONDITION_UNPROVEN` | `ensures` refuted with concrete `counterexample`. Fix the bug or strengthen missing `requires`/`invariant`. |
| `E303_CERT_STALE` / `E304_CERT_INVALID` | Source changed since cert generation, or cert tampered/malformed. Re-emit `.cert.json`. |
| `E305_CERT_UNPROVEN` | Cert is `partial` or `tier2_pending` where `proven` is required. Discharge remaining obligations (or run `--viper`). |
| `E306_DEP_CERT_MISSING` / `E306_CERT_SIGNATURE_INVALID` | Missing `--dep-cert` for contracted dependency or invalid Ed25519 signature. |
| `E306_GHOST_INTERFERENCE` | `ghost` state/block/lemma leaks into runtime values, control flow, or effects. Keep ghost strictly proof-only. |
| `E308_INVARIANT_UNPROVEN` | Loop `invariant` fails entry or inductive step (or at `break`/`continue`). Fix initialization, loop step, or invariant. |
| `E311_VIPER_*` | Tier-2 Viper/Lean failure (`FAILED`, `VACUOUS`, `STRICT_AI`, `DROPPED`, `CRASHED`, `UNAVAILABLE`). Run `aionc viper-doctor` if `UNAVAILABLE`; run the check again if `CRASHED`; if *"the two provers disagree"*, add missing callee `ensures` or loop `invariant`. |
| `E314_NOPANIC_UNPROVEN` | Operation inside `nopanic` function is not proven safe. Add bounds/overflow `requires`, loop `invariant`, or `nopanic` on callees. |
| `E315_DECREASES_FALSE` | `decreases` does not strictly shrink or drops below `0`. Fix loop step or termination expression. |
