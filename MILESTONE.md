# Active Milestone: M33 — `gnovm` Core Machine, Orthogonal Persistent Object Store (`std/avl`) & Upstream `gnovm/tests/files/` Execution

**Status:** DONE (109/109, 0 leaks, 57406 ms)
**Do not modify this file during an autoresearch run.**

## Goal
Build the production core execution engine and orthogonal persistent object store of `gnovm` in pure zero-GC Aion (`packages/gnovm/{store.ao,values.ao,machine.ao}` + `apps/gnovm-runner/main.ao`), and flip ALL 20 real upstream `core_run` `gnolang/gno` filetests (`a1.gno`–`a27.gno`) in `eval/ledger_manifest.json` from `KnownIssue` -> `Clean`:
1. **Orthogonal Persistent Object Store (`packages/gnovm/store.ao`):**
   - Backed by certified persistent Merkle `std/avl`.
   - `ObjectID` (`PkgID` + `ObjectSeq`), `OwnerID`, `IsReadonly`, `IsDirty`, `CrossingStamp` (ready for M34 #6495 & #6580).
   - `O(1)` persistent AVL snapshot & atomic rollback on unhandled `panic` or Out-Of-Gas (`gas_limit` exceeded), plus deterministic cryptographic `MerkleRoot()`.
2. **Full Go/Gno Runtime Values & Core Machine (`packages/gnovm/values.ao`, `packages/gnovm/machine.ao`):**
   - Full `TypedValue` (`int`/`int64`/`uint8`/`byte`/`rune`/`string`/`bool`/`nil`/array/slice with `len`+`cap`/map/struct/pointer/closure/interface/type-val/multi-val).
   - Pointer & value receivers (including addressable auto-addressing `a.Add(4)` on `func (h *IntArray) Add`), structs (named & positional), fixed arrays (`[N]T`, `[const]T`, `[...]T`, `==`), slices (`make([]T, len, cap)`, `append`, slicing `a[lo:hi]`, `[]byte(str)`), maps (`v, ok := m[k]`, `delete`, `range`), lexical closures with mutable reference cells, LIFO `defer` (executing on both normal return and `panic`), `panic`/`recover`/`revive`, `switch`/`case`/`default`, opcode gas metering.
   - Core VM stdlib (`println`, `print`, `len`, `cap`, `append`, `copy`, `delete`, `make`, `new`, `panic`, `recover`, `revive`, `fmt.Println`/`Printf`/`Sprintf`, `strings`, `strconv`, `errors`).
3. **Pure-Aion Filetest Runner & Upstream Ledger Flip (`apps/gnovm-runner/main.ao`):**
   - Runs real upstream `.gno` files directly and passes `eval/ledger.py --self-test --verify --runner` with **20/20 `core_run` entries `Clean`** and `0` Perceus RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 106 M1–M32 gates remain green.
3. **M33 gates (`PASSED == TOTAL`, `TOTAL >= 109`):**
   - **Gate 107:** `packages/gnovm` (pinned to `$AVL_CERT`) emits a `"proven"` certificate and passes `verify-cert`.
   - **Gate 108:** `eval/tests/pass_63_gnovm_core.ao` builds and passes `eval/ref_m33.py core` (structs, pointers, slices, maps, closures, `defer`, `panic`/`recover`/`revive`, persistent Merkle AVL store, and `O(1)` rollback on OOG & panic, `0` Perceus RC leaks).
   - **Gate 109:** `apps/gnovm-runner/main.ao` builds and passes `python3 eval/ledger.py --self-test --verify --runner` with `clean >= 20` real upstream `gnolang/gno` `core_run` tests passing with `0` Perceus RC leaks.
4. Full evaluation completes in `<= 320000 ms` (`COMPILE_MS <= 320000`).
