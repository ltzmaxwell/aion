# Active Milestone: M60 — Production `GnoBC` Bytecode ISA, Compiler & Virtual Machine (`226/226` Interrealm, `97.7%` Differential Parity, `1.49x` Speedup)

**Status:** DONE (`128/128`, `METRIC=1.0000`, `0` leaks, `status: "proven"`, `caps strict`, `226/226 = 100.0%` PR `#6495`/`#6580` interrealm on `--engine=bc`, `2,197 / 2,249 = 97.69%` differential parity against `--engine=ast`, `1.49x` compute speedup over AST walker, real `MAXALLOC` + linear CPU gas metering)
**Do not modify this file during an autoresearch run.**

## Goal
Build a genuinely cleaner, faster, formally verified pure-Aion bytecode VM (`GnoBC`) alongside `--engine=ast` (selectable via `--engine=bc` and inspectable via `--disasm`) rather than copying upstream's Go AST-walker internals:
1. **Typed 58-Opcode `GnoBC` ISA & SMT-Proven Metering (`packages/gnovm/bc_isa.ao`):**
   - Clean stack/frame bytecode ISA (`BC_HALT` .. `BC_SWITCH_TYPE_MATCH`) with 4 SMT-proven invariants (`bc_op_cost`, `bc_gas_charge`, `bc_alloc_charge`, `bc_frame_depth_ok` — all `status: "proven"` in `gnovm.cert.json`, `0` unsafe functions).
2. **Multi-Package AST -> `GnoBC` Compiler & Disassembler (`packages/gnovm/bc_compiler.ao`):**
   - Compiles all loaded packages (functions, methods, nested closures/upvalues, labeled `break`/`continue`/`goto`, `switch`/`fallthrough`/`type switch`, `for`/`for range` with escape-aware Go 1.22 per-iteration loop variable re-boxing, multi-assign, short-circuit `&&`/`||`, composite literals, `defer`, `cross(rlm)`, and PR `#6495`/`#6580` call/lend metadata) into a flat `BcProgram`, plus human-readable `--disasm` output.
3. **Iterative Stack/Frame Bytecode VM (`packages/gnovm/bc_vm.ao`, `apps/gnovm-runner/main.ao`):**
   - Executes `BcProgram` directly on `GnoMachine`'s cycle-free Perceus-RC heap arena with O(1) lexical local/upvalue slots, linear CPU gas (`bc_charge_step`), real `MAXALLOC` allocator budgeting (`bc_charge_alloc` + `// MAXALLOC:` header & `--max-alloc`), full PR `#6495`/`#6580` `call_start_enter`/`bc_lend_args`/`check_write_guard` (with `container_cell` propagation), LIFO defers + named-return mutation + cross-boundary `recover()`, re-entrant stdlib callbacks (`m.bc_prog`), in-place pure-local integer hot paths, and line-accurate panic stacktraces.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc` and `packages/gnovm` certifies `"status": "proven"` under `caps strict`.
2. **Zero regressions:** all M1–M59 gates remain green (`0` Perceus RC leaks, `0` drift across all 4,480 files).
3. **M60 gate (`PASSED == TOTAL`, `TOTAL >= 128`):**
   - **Gate 174 (`eval/ref_m60.py`):** Verifies `packages/gnovm` certificate (`bc_op_cost`, `bc_gas_charge`, `bc_alloc_charge`, `bc_frame_depth_ok` all `proven`), `--disasm`, `--engine=bc` execution across closures/upvalues/Go 1.22 loop capture/named-return defers/recover/realm/bech32/banker/cross, real `MAXALLOC` trap (`allocation limit exceeded`) and OOG trap (`out of gas`), `--print-bc-stats`, differential parity on 29 representative upstream core + zrealm + PR `#6495`/`#6580` tests, and `0` Perceus RC leaks.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
