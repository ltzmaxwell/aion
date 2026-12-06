# Active Milestone: M21 — Deterministic `Map[K, V]` & Certified `std/encoding` (JSON + SHA-256)

**Status:** DONE (`75/75` green, `COMPILE_MS=40455`)
**Do not modify this file during an autoresearch run.**

## Goal
Build **Systems Foundation II** for Aion (powering HTTP headers in `apps/aion-http` and deterministic state roots in `apps/aion-land`):
1. **Deterministic Ordered Zero-GC `Map[str, i64]` & `Map[str, str]`:**
   - Type syntax `Map[str, i64]`, `Map[str, str]`, construction via `make(Map[str, i64])` / `make(Map[str, str])`.
   - Lexicographically sorted key storage so `map_keys(m)` is 100% deterministic regardless of insertion order.
   - Operations: `map_set(mut m, k, v)`, `map_get(m, k)`, `map_has(m, k)`, `map_del(mut m, k)`, `len(m)`, `map_keys(m)`.
   - Scoped borrow safety (`E103_IMMUTABLE_MUT` on `map_set`/`map_del` of read-only map) and Perceus RC cleanup (`0` leaks).
2. **Built-in SHA-256 (`sha256_hex`) & Certified `src/stdlib/encoding/` (`import "std/encoding"`):**
   - Zero-dependency FIPS 180-4 `sha256_hex(s str) str` matching Python `hashlib.sha256`.
   - Certified `src/stdlib/encoding/` (`json_escape`, `json_map_i64`, `json_map_str`, `state_root_i64`, `state_root_str`).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 72 M1–M20 gates remain green.
3. **M21 gates (`PASSED == TOTAL`, `TOTAL >= 75`):**
   - **Gate 73:** `eval/tests/pass_49_deterministic_map.ao` verifies deterministic `Map[str, i64]` / `Map[str, str]` + `sha256_hex` against `eval/ref_m21.py map_sha` with `0` RC leaks.
   - **Gate 74:** `src/stdlib/encoding` emits a `"proven"` cert, and `eval/tests/pass_50_encoding_json.ao` (importing `"std/encoding"` via `--dep-cert`) matches `eval/ref_m21.py encoding` with `0` RC leaks.
   - **Gate 75:** `eval/tests/fail_19_map_immut_set.ao` fails `aionc check --json` with `E103_IMMUTABLE_MUT` at line 6.
4. Full evaluation completes in `<= 90000 ms` (`COMPILE_MS <= 90000`).
