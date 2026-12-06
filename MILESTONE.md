# Active Milestone: M42 — Phase 9: Bytecode Stack/Op Machine (`opmachine.ao`) & Exact `GasConfig` CPU + Storage Metering

**Status:** DONE (135/135, 0 leaks, 130297 ms, 332 gnovm proven obligations)
**Do not modify this file during an autoresearch run.**

## Goal
Implement an explicit compiled bytecode stack/frame virtual machine (`packages/gnovm/opmachine.ao`) with upstream GnoVM's calibrated `OpCPU*` gas table (1 gas = 1 ns on Xeon 8168 reference HW) and exact storage byte-delta conservation, backed by built-in formal proofs (`packages/gnovm --min-obligations 300`):
1. **Certified `packages/gnovm/opmachine.ao` (`332` total proven obligations in `packages/gnovm`):**
   - 18 new formally verified theorems proving stack depth conservation (`op_stack_push_depth`, `op_stack_pop_depth`, `op_stack_binop_net`, `op_stack_underflow_blocked`, `op_stack_overflow_blocked`), call-frame & base-pointer discipline (`op_frame_enter_depth`, `op_frame_leave_depth`, `op_frame_bp_restored`, `op_local_slot_in_bounds`), calibrated `OpCPU*` gas positivity & call-param linearity (`op_cpu_cost_exact`, `op_gas_consume_exact`, `op_gas_oog_sound`, `op_call_gas_linear`), and storage byte-delta telescoping conservation & zero-shrink-charge (`op_storage_byte_delta`, `op_storage_charge_nonneg`, `op_storage_shrink_zero_charge`, `op_storage_delta_additive`, `op_total_gas_conservation`).
2. **AST -> Bytecode Compiler & Differential Parity:**
   - `compile_gno_to_bytecode(GnoFile)` lowers package vars, functions, params, locals, `if`/`else`, `for` loops, arithmetic/comparisons, recursion, `return`, and `println` into flat `[]GnoInstr` bytecode with backpatched jumps.
   - `run_bytecode` executes with exact `OpCPU*` + storage byte-delta metering, matching `machine.ao` stdout bit-for-bit (`parity_exact=1`), enforcing deterministic OOG (`bc_oog=1`), with `0` Perceus RC leaks.

## Machine-Checkable Exit Criteria (`eval/verify.sh --milestone`)
1. `aionc` builds cleanly into `./bin/aionc`.
2. **Zero regressions:** all 133 M1–M41 gates remain green.
3. **M42 gates (`PASSED == TOTAL`, `TOTAL >= 135`):**
   - **Gate 134:** `packages/gnovm` passes `verify-cert --min-obligations 300` + `eval/ref_m42.py cert`.
   - **Gate 135:** `eval/tests/pass_72_gnovm_m42_opmachine.ao` executes cleanly with `0` leaks and matches `eval/ref_m42.py m42`.
4. Full evaluation completes in `<= 420000 ms` (`COMPILE_MS <= 420000`).
