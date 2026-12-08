# Active Milestone: M63 — Real `MAXALLOC` Deep Accounting + Virtual Byte Buffers + Interrealm Security & Go/Gno Runtime Parity (`3,206 / 4,480` Strict Clean, `0` Regressions)

**Status:** DONE (`131/131`, `METRIC=1.0000`, `0` leaks, `status: "proven"`, `caps strict`, `3,206 / 4,480 = 71.6%` strict Clean [`+121` net promotions, `0` regressions vs M62], `226 / 226 = 100.0%` PR `#6495`/`#6580` strict interrealm, `363 / 363 = 100.0%` `gocorpus_6344_compile`, `402 / 427 = 94.1%` `gocorpus_6344_run`, `394 / 609 = 64.7%` `zrealm_general`, `284 / 483 = 58.8%` `gnovm_types`, `1,167 / 1,751 = 66.6%` `gnovm_top_general`)
**Do not modify this file during an autoresearch run.**

## Goal
Close the next major batch of real runtime, memory-accounting, interrealm-security, and Go/Gno execution capability gaps on `GnoBC`:
1. **Unified `MAXALLOC` Deep Memory Accounting & O(1) Virtual Large Byte Buffers (`values.ao`, `machine.ao`, `bc_vm.ao`, `bc_persist.ao`):**
   - Unified `m.max_alloc` / `m.alloc_bytes` + `m_charge_alloc` / `val_alloc_bytes` / `bc_type_alloc_bytes` directly on `GnoMachine` before `deploy_package` and across `zero_val_for_type`, `val_copy`, `make`, `BC_MAKE_SLICE`/`ARRAY`/`STRUCT`/`MAP`, `BC_DEFER`, `BC_CALL` frame stacks, `string([]byte)`, and string `+`/`+=`.
   - O(1) zero-host-RAM virtual zero-filled byte arrays/slices/strings (`arr_cell == -2` for `N > 65536`), eliminating all `23+` 5-second `alloc_*` timeouts (`alloc_15*`–`alloc_32`, `alloc_2`, `alloc_8`, `alloc_11*`, `alloc_12`, `compute_map_key_exceed_alloc`, `zrealm_funcpkgpath_iface_big`) and cutting full 4,480-file audit time nearly in half (`45s -> 25s`).
2. **Interrealm Security Guards & `chain/runtime.FuncPkgPath` (`callstart.ao`, `machine.ao`, `bc_vm.ao`, `types.ao`):**
   - `refuse_lib_write` when `/p/` library code writes a realm object under by-value RO mode (`frame_ro_mode == 2`), `alloc_owner_pkg` preserving `frame_ro_pkg` ownership during uncrossed RO calls (`zrealm_entry_fresh_object`).
   - Ephemeral `realm` value non-persistability (`cannot persist realm value`, including closure upvalue traversal via `check_no_realm_in_val` without over-marking locals as globals).
   - Foreign-realm allocation refusal (`cannot allocate <r>.<T> in realm`), external-realm type conversion refusal (`illegal conversion to external realm type`), and source-side launder type-punning refusal (`illegal conversion of readonly or externally stored value`).
   - Full `runtime.FuncPkgPath` support (top-level funcs, closures, bound methods, typed nil funcs, non-funcs, and lazy interface method values) plus `const address(...)` support (`tc_is_type_name`).
3. **Go/Gno Runtime & Static Parity (`values.ao`, `machine.ao`, `bc_vm.ao`, `ast.ao`, `parser.ao`, `types.ao`):**
   - Identity-based pointer map keys (`val_map_key` `ptr:<cell>` + `<nil>` for `map37.gno`), recursive `val_is_hashable` + `"func()"` closure types, `bytes.{Compare,Contains,HasPrefix,HasSuffix,Index,IndexByte}`, qualified `%T` formatting, `runtime error: division by zero`, and `errors.New` `InterfaceKind` preservation across `val_copy`.
   - Iterative `GnoBC` call-frame depth raised to `16,384` (`issue16760`, `issue27278`, `issue4316`), recovered unnamed return zero values (`issue43835`), exact Go-spec per-`const`-block `GnoVarDecl.const_iota` (`issue52438`), and static `BigdecKind` bitwise/mod + multi-value `=` assignability checks in `types.ao`.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc` and `packages/gnovm` certifies `"status": "proven"` under `caps strict` (`0` unsafe functions).
2. **Zero regressions:** all M1–M62 gates remain green (`0` Perceus RC leaks, `0` drift across all 4,480 files).
3. **M63 gate (`PASSED == TOTAL`, `TOTAL >= 131`):**
   - **Gate 177 (`eval/ref_m63.py`):** Verifies `packages/gnovm` certificate (`status: "proven"`, `0` unsafe fns), fast deep `MAXALLOC` traps (`alloc_2`, `alloc_8`, `alloc_15a`, `alloc_26`, `alloc_29c`), `ptrmap` identity keys + `map37` + recursive `val_is_hashable`, `bytes.*` + `%T` + `div0` + `errors.New` `InterfaceKind`, `zrealm` security guards (`FuncPkgPath`, ephemeral `realm` persistence, launder type-pun, foreign-realm alloc/conv), deep iterative recursion (`depth=2500`), recovered unnamed zero returns, per-`const` `iota` reset, `>= 3,206 / 4,480` strict Clean, `226 / 226` strict interrealm, `363 / 363` compile, `>= 402 / 427` gocorpus run, and `0` Perceus RC leaks.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
