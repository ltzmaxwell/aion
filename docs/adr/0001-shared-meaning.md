# ADR 0001: One shared description of what each operation means

- **Status:** proposed, 2026-12-19. Parked until the start conditions below hold.
- **Scope:** the compiler (`src/`); the language itself does not change.

## Problem

After checking, `lowerUnit` resolves constants, expands generics and fixes evaluation
order (`orderEffects`). Each tool then reads that tree on its own and decides for itself
what every operation means, including when it stops the program:

| Tool | Where | Size |
|---|---|---|
| C (the real run) | `codegen_c*.go`, `codegen_order.go` | ~7.4k lines |
| Built-in prover, check removal | `prover*.go`, `proof_opt.go` | ~9k |
| Viper | `viper_*.go` | ~20k |
| Gno | `codegen_gno*.go` | ~6k |
| SMT, Lean | `viper_export.go`, `smt.go` | part of Viper's |

Shifts alone are defined four times (`codegen_c.go`, `prover_eval.go`, `viper_emit.go`,
`codegen_gno.go`). Most bugs found so far — by the blind reviews, the PR #1 audit and the
rule table — were two tools reading one rule differently. The rule table
(`docs/RULE_TABLE.md`) and the nightly random programs catch such a mismatch after it is
written. They cannot stop the next one.

## Decision

Add one more lowering step that writes every hidden behaviour into the tree, so tools
translate it instead of re-deciding it:

1. **Every stop is a node:** `check(cond, kind)` for overflow, division by zero, shift
   range, index and slice bounds, nil `Ref`, the `with` lock, call depth, struct rules and
   `requires` at run time. `kind` names a row of one table (Go) holding the message and the
   SPEC section. The rule tests and `viperLeavesOut` read that same table.
2. **Arithmetic says its width:** each `+ - * / % << >>` node is marked wrapping, checked
   or exact, so no tool infers it from the types again.
3. **Copies and writes are explicit:** copy-on-write copies and writes through a `Ref`
   become nodes, which Viper and the prover now reconstruct on their own.

Each tool then only says how to write a node: a C trap, a Viper `assert`, a Gno `panic`,
an SMT obligation, a Lean premise. A tool that cannot write a node must refuse the function
or list the kind as not covered. It never drops one silently. The built-in prover removes
a run-time check only by marking that exact `check` node proven, so "proven" and "removed
from C" become the same fact.

## Alternatives

- **Keep separate translators, test harder** (today). Cheap, and it finds mismatches, but
  it does not prevent them. It stays as the guard during and after this work.
- **One formal semantics (Lean or K) that generates the translators.** The strongest
  answer, but far too large for a 0.x language whose rules still move. Revisit after 1.0.

## Order of work

One PR per step. Each must leave the rule table the same or better, the nightly random
programs clean, and the full suite passing.

1. **Inventory**, with no behaviour change: list every stop each tool writes today, with
   its message and the rule-table row that tests it. Every gap becomes a rule first.
2. The table of check kinds, the new lowering, and C reading it. C is the reference ("run"
   column), so its generated code for `examples/` must stay the same or differ only in names.
3. Built-in prover and check removal: the largest soundness gain.
4. Gno.
5. SMT and Lean.
6. Viper, last: it is the largest and has its own heap model.

## Costs and risks

- About 45k lines are touched over several months. Each step must stand alone.
- C speed and size: check nodes must compile to the same C. Compare binary size and
  `make examples` timings at step 2.
- Viper's heap model may resist explicit copy nodes. If so, step 6 keeps its own copy
  handling but still reads every `check` node.

## Start conditions

- SPEC.md §1–§8 unchanged in meaning for about 4 weeks.
- No new "differs" or wrong answer in the rule table, and nightly random programs clean,
  for 2 weeks.
- PRs #16 (planted bugs) and #17 (the 7 "differs") merged.

Step 1 changes no behaviour and can start earlier if wanted.

## Done when

No translator decides on its own when the program stops. Adding a new stop takes one row
in the table plus one line per tool.
