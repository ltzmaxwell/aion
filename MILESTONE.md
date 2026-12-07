# Active Milestone: M58 — Additive `aionc` Upgrades (`const`/`iota`/char/zero-struct) & Honest 4,480-File Strict Conformance Ledger

**Status:** DONE (`126/126`, `METRIC=1.0000`, `0` leaks, `2,708 / 4,480` strict Clean across all 6 upstream oracles, `13/13` anti-cheating canaries, `0` drift)
**Do not modify this file during an autoresearch run.**

## Goal
1. **Step 1 (M58A — 100% Backwards-Compatible `aionc` Ergonomics for Large Systems Codebases):**
   - Top-level and local `const` declarations (including grouped `const ( ... iota ... )`, repeated RHS, forward references, compile-time int/float/str/bool constant folding, SMT contract inlining, local shadowing, and certified cross-package `pkg.Const` exports).
   - Character/byte literals (`'a'`, `'\n'`, `'\r'`, `'\t'`, `'\\'`, `'\''`, `'"'`, `'\0'`, `'\xHH'`, `'\uHHHH'`, UTF-8 runes) and `0x`/`0X` hex integer literals.
   - Zero-defaulted omitted fields in struct literals (`str`, `[]T`, `Map[K, V]`, nested `struct`, `Ref[T]` — with `0` Perceus RC leaks; capability fields remain strictly forbidden to omit under `E107`).
2. **Step 2 (M58B — Honest Full-Denominator Strict Conformance Ledger Overhaul):**
   - Expand `eval/ledger_manifest.json` from the partial 2,284-file subset to ALL **`4,480`** upstream SHA-256-pinned files:
     - All `3,251` non-extern upstream `.gno` filetests (`gnovm/tests/files/`, including all `609` `zrealm_*` general realm tests, `483` `types/`, `94` `assign_unnamed/`, `48` `gas/`, `12` `storage/`, `9` `recover/`).
     - All `1,229` upstream-Clean `#6344` Go corpus `.go` files (out of `2,500` upstream total; the remaining `1,271` are upstream-marked `Unsupported`/`KnownIssue`/`KnownDivergence`).
   - Upgrade `eval/ledger.py` to strictly grade ALL 6 upstream inline oracle sections with `13/13` anti-cheating canaries:
     - `// Output:` (exact trimmed match)
     - `// Error:` (full multi-line match, not first-line substring)
     - `// TypeCheckError:` (static `--check-only` exact line + message check)
     - `// Realm:` (exact Amino storage diff via `--print-realm`)
     - `// Gas:` (exact OpCode gas match via `--print-gas`)
     - `// Stacktrace:` (panic stacktrace frames match)
   - Honest baseline on the full 4,480-file strict ledger: **`2,708 / 4,480` (`60.4%`) Clean**, `0` drift, `0` leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all M1–M57 gates remain green (`0` Perceus RC leaks).
3. **M58 gate (`PASSED == TOTAL`, `TOTAL >= 126`):**
   - **Gate 172 (`eval/ref_m58.py`):** Verifies `pass_58_const_char_zero_struct.ao` under `--strict-caps` (`0` leaks), negative `E107` capability omission rejection, certified cross-package `const`/`iota` import, `13/13` ledger anti-cheating canaries, full `4,480`-entry `aion-conformance-ledger-v2-strict` manifest (`>= 2,708` Clean across all 6 strict oracles), and `--print-gas` / `--print-realm` runner flags.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
