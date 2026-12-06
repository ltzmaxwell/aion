# Active Milestone: M23 — `aion.land` Core Engine (Verified Realms `r/bank`, `r/boards`, `r/vault` + Deterministic Replay + `gnoprove`)

**Status:** DONE (`80/80` green, `COMPILE_MS=41100`)
**Do not modify this file during an autoresearch run.**

## Goal
Ship **Track 1a** of Phase 6 — the deterministic verified realm engine for `aion.land`:
1. **Compiler / Runtime support (`src/`):**
   - `file_exists(path str) i64`, `file_read_text(path str) str`, `file_append_line(path, line str) i64` for append-only tx logs (0 Perceus RC leaks).
   - `aionc emit-gno` (`src/codegen_gno.go`) extended for `Map[K, V]` and `[]T` slices so every `aion.land` realm emits `gofmt`-clean `.gno` with `gnoprove` annotations.
2. **Verified `aion.land` Realms (`apps/aion-land/realms/`):**
   - `vault` (`Vault` struct, `deposit`/`withdraw`/`can_withdraw`, `requires`/`ensures`, `owns`/`reads` in `emit-gno`).
   - `bank` (`Map[str, i64]` deterministic balances, `mint`, `balance_of`, `transfer`, Markdown `render`).
   - `boards` (imports `../bank`, `create_post` paying fee across realm boundary via explicit `mut balances`, Markdown `render`).
3. **Deterministic Engine CLI (`apps/aion-land/engine_cli.ao`):**
   - Executes a tx sequence across `bank`, `boards`, and `vault`, writes an append-only tx log, replays the tx log from scratch to prove bit-identical SHA-256 state root, and exits with `0` RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 77 M1–M22 gates remain green.
3. **M23 gates (`PASSED == TOTAL`, `TOTAL >= 80`):**
   - **Gate 78:** `vault`, `bank`, and `boards` (pinned to `bank` cert) all emit `"proven"` certs, pass `verify-cert`, AND `aionc emit-gno` passes `gofmt` + `eval/ref_m23.py gno_realms` on all three realms.
   - **Gate 79:** `apps/aion-land/engine_cli.ao` builds with pinned dep certs (`encoding`, `vault`, `bank`, `boards`), runs tx execution + replay from append-only tx log, passes `eval/ref_m23.py engine_replay` (bit-identical SHA-256 state root on replay, exact balances/posts/Markdown render), with `0` RC leaks.
   - **Gate 80:** `eval/tests/fail_20_cross_realm_mut.ao` (calling `bank.transfer` without explicit `mut`) fails `aionc check --json` with `E104_MUT_BOUNDARY` at line 9.
4. Full evaluation completes in `<= 100000 ms` (`COMPILE_MS <= 100000`).
