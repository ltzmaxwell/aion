# Active Milestone: M65 — Elided Map Literals, Real Map Key Cells & `sort.Strings`, Method/Closure Init-Order, Interrealm S3u Round-2 & Import-Tree, `time` Stdlib, Dynamic Comparability & Static Parity (`3,456 / 4,480` Strict Clean, `0` Regressions)

**Status:** DONE (`133/133`, `METRIC=1.0000`, `0` leaks, `status: "proven"`, `caps strict`, `3,456 / 4,480 = 77.1%` strict Clean [`+136` net promotions, `0` regressions vs M64], `226 / 226 = 100.0%` PR `#6495`/`#6580` strict interrealm, `363 / 363 = 100.0%` `gocorpus_6344_compile`, `404 / 427 = 94.6%` `gocorpus_6344_run`, `287 / 439 = 65.4%` `gocorpus_6344_errorcheck`, `443 / 609 = 72.7%` `zrealm_general`, `338 / 483 = 70.0%` `gnovm_types`, `1,293 / 1,751 = 73.8%` `gnovm_top_general`, `75 / 94 = 79.8%` `gnovm_assign_unnamed`)
**Do not modify this file during an autoresearch run.**

## Goal
Close the next 130+ strict conformance gaps across `GnoBC` runtime semantics, interrealm security, stdlib parity, and Go/Gno static type checking with zero regressions:
1. **Elided Composite Literals, Named-Type Stamping, Real Map Keys & Nil-Receiver Methods (`packages/gnovm/bc_compiler.ao`, `bc_vm.ao`, `values.ao`, `machine.ao`):**
   - Propagate omitted nested composite literal types into map keys/values (`for3`, `map10`, `map11`, `map12`) and follow chained named composite types in `BC_MAKE_SLICE`/`BC_MAKE_ARRAY`/`BC_MAKE_MAP` (`const49`).
   - Store original `GnoVal` key cells in `GnoVal.map_key_cells` with distinct `NaN#N` keys (`map40`, `map40b`) and return real `GnoVal` keys during `BC_RANGE_NEXT` (`alloc_31..37_range_convert_map*`).
   - Stamp named element/func types on `append` (`declaredType3c`) and `func`-type zero/assign (`declaredType5`), and preserve `def_pkg` on nil pointers (`zavltree*`, `zrealm4..7`).
2. **Transitive Package-Level `var` Init-Order & Type-Alias Method Expressions (`packages/gnovm/machine.ao`, `bc_vm.ao`):**
   - Walk method bodies, closures (`e.body`), `init_stmt`/`post_stmt`/`else_stmt`/`cases`, and `key_exprs` with a `visited` set (`var_initorder10..30`, `bug446.go`), plus resolve type aliases on `U.Method` / `(*U).Method` (`var_initorder29`).
3. **Interrealm Security Parity (`packages/gnovm/parser.ao`, `callstart.ao`, `preprocess.ao`, `machine.ao`, `bc_vm.ao`):**
   - Fixed `parse_param_list` for unnamed qualified parameter types (`func(realm, io.ReaderAt)`), unblocking `impvictim`; added `bytes.NewReader` `Read`/`ReadAt` with realm import-tree & `ro_tainted` enforcement (`zrealm_import_*`).
   - Implemented S3u round-2 RO-tainted write tracking (`ro_tainted` on fresh unattached scratch objects in `zrealm_s3u_rv2_6..8`, `refuse_ro_tainted_store` when attached to stored state or global maps in `zrealm_s3u_rv2_1..5,9`).
   - Added `realm` classification methods (`IsCode`, `IsUser`, `IsUserCall`, `IsUserRun`, `IsEphemeral`), `cur` function-literal result escape checks (`zrealm_cur_escape_lit*`), and shadowed `cur` cross-call rejection (`zrealm_cur_shadow_*`).
4. **Runtime Comparability, `time`/`regexp` Stdlib, Slice Bounds & Cyclic Interface Guard (`packages/gnovm/values.ao`, `machine.ao`, `bc_vm.ao`, `apps/gnovm-runner/main.ao`):**
   - Type-level dynamic comparability checks (`val_type_comparable`) for boxed interface comparisons (`cmp_uncomp_iface_*`, `interface/noeq.go`) preserving short-circuiting on concrete structs with interface fields (`issue8606.go`), blank `_` struct field skip (`cmp_struct_h`), dynamic pointer type equality (`pointer_eq`), typed-nil slice returns (`fun19b`), exact GnoVM `invalid slice index` / `slice bounds out of range` wording (`recover13/22/23`), fatal unrecoverable cycle detection in embedded-interface method-value BFS (`method_iface_cyclic*`).
   - Fixed `iota.is_const = 1` + stdlib `internal/` import scoping unblocking `regexp/syntax` (`zregexp.gno`, `alloc_10*`), and added `time.Time`/`time.Duration`/`time.Date`/`UnmarshalText` (`time1..16`).
5. **Static Type-Checker & Go Corpus Errorcheck Sweep (`packages/gnovm/types.ao`, `ast.ao`):**
   - Float32 constant overflow (`float11/12/13/16/17`), duplicate constant map keys (`maplit`, `map42`), `if` non-bool (`if2`), scoped `break`/`continue` labels (`invalid_labels0..3`), `defer` discard (`defer_len`), `fallthrough` final case (`switch44`), `assign`/`var`/`const` static errors (`assign26/27/29/31/37b`, `var24/27/31/34c`, `const33/35/37`), `types/assign_type_assertion`, `types/assign_range_l`, `types/shift_f2*`/`f3a`/`e0`, `types/rem_a2`, `range9`, `persist_native`, non-overwriting redeclarations (`redeclaration3..5`), `cross` arity, `make6`/`make14`, and 10 Go corpus `errorcheck` promotions (`bug170/189/340`, `issue15055/17588/18231/20185/21934/22389/26616`).

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc` and `packages/gnovm` certifies `"status": "proven"` under `caps strict` (`0` unsafe functions).
2. **Zero regressions:** all M1–M64 gates remain green (`0` Perceus RC leaks, `0` drift across all 4,480 files).
3. **M65 gate (`PASSED == TOTAL`, `TOTAL >= 133`):**
   - **Gate 179 (`eval/ref_m65.py`):** Verifies `packages/gnovm` cert (`status: "proven"`, `0` unsafe fns), elided map literals + `sort.Strings`, unnamed->named stamping, nil-ptr methods, transitive init-order, S3u round-2, `cur` escape/shadow, `bytes.Reader` import-tree guard, cyclic embedded interface fatal panic, `val_type_comparable`, blank `_` struct eq, `time1..16`, slice-bounds wording, static/errorcheck promotions, `>= 3,456 / 4,480` strict Clean, `226 / 226` strict interrealm, `363 / 363` compile, `>= 404 / 427` gocorpus run, `>= 338 / 483` `gnovm_types`, `>= 443 / 609` `zrealm_general`, and `0` Perceus RC leaks.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
