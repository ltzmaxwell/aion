# ADR 0002: Refuse Unparenthesized Precedence Conflicts with Go

## 1. Problem

Aion parses `| < ^ < & < <<,>> < +,- < *,/,%` (`SPEC.md §1.3`). Go puts `+,-,|,^` at
level 4 and `*,/,%,<<,>>,&` at level 5. Identical expressions silently compute different
values in Aion and Go — breaking "same spelling means same meaning, or refused"
(`docs/DIFFERENCES_FROM_GO.md:3`). Real Go 1.26.5 stdlib code relies on Go's grouping:

- `math/bits/bits.go:160-167`: `1<<64 - 1`, `x>>1&(m0&m) + x&(m0&m)`, `(x>>4 + x) & (m2 & m)`, `int(x) & (1<<7 - 1)`
- `math/bits/bits.go:471,477,481`: `1<<32 - 1`, `x1*y0 + w0>>32`, `x1*y1 + w2 + w1>>32`

Live runs on `1ab0890` (`aionc` vs Go): `1 + 1 << 3` gives `16` (Go `9`); `3 & 3 + 1` gives `0`
(Go `4`); `7 & 1 << 3` gives `0` (Go `8`); `3 | 3 ^ 1` gives `3` (Go `2`); `2 | 1 + 1` gives `2` (Go `4`).

## 2. Measured Impact

- **Aion repo** (all 13 top-level dirs + inline `.ao` in `src/*.go`, re-verified by parsing
  every `.ao` file with the new parser): **0** hits in user/library code; **4** spec-test lines:
  `eval/conformance/s01_pass_lexical_precedence.ao:20` (`1 + 2 << 2`),
  `eval/rules/s01.rules:293,302,308` (`a | b ^ c & 6`, `a + 1 << 2 | 1`, `a & 1 << 3`).
- **Go 1.26.5 stdlib** (`go/parser` AST count, non-test files): `math/bits` 21/918 (22.9/k),
  `unicode/utf8` 3/578 (5.2/k), `internal/strconv` 19/4,127 (4.6/k), `math` 33/9,811 (3.4/k),
  `image/*` 30/10,647 (2.8/k), `compress/*` 15/5,571 (2.7/k), `hash/*` 3/2,416 (1.2/k),
  `math/big` 14/13,156 (1.1/k), `bytes` 2/2,211 (0.9/k), `strconv` 1/1,880 (0.5/k),
  `crypto/*` 38/85,038 (0.45/k), `strings` 1/2,435 (0.4/k), `encoding/*` 1/36,239 (0.03/k) —
  **181 / 175,027 lines (1.03/k)**.

## 3. Options

1. **Do not add it.** Rejected: ported Go code (`math/bits`, `utf8`, `internal/strconv`,
   `math`, `compress/*`, `crypto/*`) silently computes wrong answers with no error.
2. **Switch Aion to Go's 5 levels.** Rejected for now: external Aion code outside this repo
   cannot be counted, so switching would silently change its meaning without an error.
3. **Refuse differing unparenthesized trees in the parser (chosen).** Every accepted expression
   has the exact same tree under both tables, so external code never changes meaning silently
   and Go ports cannot hit silent precedence bugs. Extra-parenthesis cost is low on average
   (~1/k lines) and higher in bit-handling code; a later move to Go's 5 levels stays open
   without changing any accepted program.

## 4. Exact Rule & Implementation

Define `goPrec(op)`: `||`:1, `&&`:2, `== != < <= > >=`:3, `+ - | ^`:4, `* / % << >> &`:5
(0 for Aion-only `==>` and `??`). All shared binary ops are left-associative in both
languages; unary (`-`, `!`) and postfix bind tighter than all binary ops; `==>` and `??`
bind looser than all Go ops and never conflict. By uniqueness of left-associative precedence
trees, Aion's tree equals Go's tree **iff** every unparenthesized binary child satisfies
`goPrec(left) >= goPrec(parent)` and `goPrec(right) > goPrec(parent)`.

**Parser (`src/parser.go`, AST untouched):**
- Keep `paren map[*BinaryExpr]bool` on `Parser` (`src/ast.go`, `src/canon_test.go`, and
  `writeCanonExpr` at `src/inc_store.go:1382` stay untouched; parens do not alter meaning or
  saved-proof keys). Set `p.paren[b] = true` in `parsePrimary` case `TokLParen` for `*BinaryExpr`.
- Because `parseBitXor..parseMul` are called only from the level above (`parser.go:2255-2349`),
  `parseBitOr` returns the complete maximal unparenthesized run of `{|, ^, &, <<, >>, +, -, *, /, %}`
  (excluding compound assignment `TokOpAssign` at `:2138`, where `x <<= a + b` matches Go).
- `precConflict(parent, child, isRight)` applies **only when both ops have `goPrec >= 4`**
  (levels 4–5): `!isRight && goPrec(child) < goPrec(parent)` or `isRight && goPrec(child) <= goPrec(parent)`.
- At the end of `parseBitOr`, walk the maximal unparenthesized level-4/5 subtree (stopping at
  `p.paren` or other nodes). On any `precConflict`, flatten the **whole run** into its atoms
  (rendered with `formatExprShort`, parenthesized if binary, shortened to `(...)` if > 16 chars)
  and ops `[op1..opk]`, and print both Go's and older Aion's full groupings (for `k <= 8` ops;
  for `k > 8`, report the op count): e.g. for `7 & 1 << 3 + 4`,
  `ambiguous precedence: Go reads '((7 & 1) << 3) + 4', older Aion read '7 & (1 << (3 + 4))'; add parentheses`.

**Refused edges:** Left `{+, -}` under `{&, <<, >>}`. Right `{^, +, -}` under `|`; `{+, -}`
under `^`; `{+, -}` under `{&, <<, >>}`; `{<<, >>, *, /, %}` under `&`; `{*, /, %}` under `{<<, >>}`.
**Accepted:** `a + b | c`, `a ^ b | c`, `a & b | c`, `a | b & c`, `a | b << c`, `x >> 8 & 0xff`,
`a * b << c`, `x & 3 == 0`, `a + b * c`, `x <<= a + b`, `(a + b) << c`, `-(a + b) << c`, `-a << 2`.

## 5. Interactions

- **`Ref`, `mut`, closures, generics, `defer`, `?`, threads, `Weak`, `cap`, contracts/ghost:**
  Every expression parses via `parseExpr`; accepted ASTs are identical; runtime/proof safety unchanged.
- **`aionc fmt` (`src/fmt.go`):** Token-based; keeps user parentheses verbatim.
- **`formatExprShort` (`src/lsp_index.go:2786`) & `mprinter.expr` (`src/random_model_test.go:280`):**
  Parenthesize child binary exprs when `precConflict(parent.Op, child.Op, isRight)` holds
  (levels 4–5 only, so `a ==> b ==> c` and `a ?? b ?? c` stay unchanged) **in addition to**
  their existing `opLevel`/`mlevel` check.
- **Certificates (`src/prover.go:1122`, `src/cert.go:668-695`):** `claimOf` stores
  `formatExprShort(e)` in `Obligation.Claim`, `UnprovenCall`, and `HiddenPromise`. Accepted
  contracts like `ensures result == (x + 1) >> 1` change stored claim text from `x + 1 >> 1`
  to `(x + 1) >> 1`; re-checked verification (`verify-cert` without `--offline`) fails closed
  (`E304_CERT_INVALID`) on old certificates (0 stored claims in this repo; no soundness impact).
- **`emit-gno` (`src/codegen_gno.go:2235`) & `go2ao` (`src/go2ao/expr.go`):** Already parenthesize.

## 6. Breaking Changes & Updates

- **`SPEC.md §1.3` & `SYNTAX.md:111-122`:** Rewrite `SPEC.md:51` (keeping "bind **tighter** than
  comparisons" for `eval/rules/s01.rules:280`): state Go's two levels (`+ - | ^` below `* / % << >> &`,
  left-associative), list the refused pairs, and note that crossing pairs now show only via refusals.
- **Docs & tests:** Update `docs/DIFFERENCES_FROM_GO.md`, `docs/MIGRATION.md` ("Refused now" +
  "Proofs and certificates"), `eval/conformance/s01_pass_lexical_precedence.ao:20`, and
  `eval/rules/s01.rules:288-311` (add `refused E001_PARSE_ERROR` rules; regenerate `docs/RULE_TABLE.md`).
- **New tests:** Exhaustive 2-, 3-, and 4-op chains (11,100 cases) vs `go/parser` for acceptance,
  refusal, and exact `"Go reads '...'"` text; `a ==> b ==> c` printer preservation; old-claim cert
  rejection (`E304_CERT_INVALID`) + new cert pass; `TestPrintedFormulaKeepsItsMeaning`; parse all `.ao`.
