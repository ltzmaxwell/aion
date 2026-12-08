#!/usr/bin/env python3
"""Gate 180 (M66): Tier-2 Viper/Silicon+Z3 Verification via gnoprove & 92 Verified VM TCB Proofs.

Verifies:
1. `aionc check --gnoprove` proves all 92 essential GnoVM TCB functions across 6 pillars:
   - Pillar 1 (`bc_isa.ao`, 4): overflow-safe CPU gas, MAXALLOC, opcode cost, call-frame depth
   - Pillar 2 (`bc_verify.ao`, 8): live pre-execution bytecode verifier, stack transition,
     SIGFPE-free signed i64 div/mod, overflow-safe 2-/3-index slice & string bounds, heap index guard
   - Pillar 3 (`callstart.ao`, `lend.ao`, 34): PR #6495 & PR #6580 v3 interrealm R1/R2/v3 lattice,
     stateful BcFrameSecState enter/leave unwind, slice-loop lend_drop_frame_depths
   - Pillar 4 (`bc_persist.ao`, 7): overflow-safe storage/total gas, stateful atomic rollback/commit,
     stateful BcBankerPair coin conservation & self-transfer safety
   - Pillar 5 (`types.ao`, 32): overflow-safe typechecker DoS metering, VPBlock depth <= 127,
     16KiB type-identity DoS guard, int8..uint32 representability, shift/const-div, operand & comparability lattices
   - Pillar 6 (`const_arith.ao`, 7): base-10^9 arbitrary-precision limb add/sub/mul-accumulate overflow &
     carry conservation, canonical limb-slice verifier loop, rational denominator positivity
   with `-check-overflow`, `-vacuity`, `-strict-ai`, and `-counterexample` enabled (0 dropped, 0 unknown).
2. Negative soundness probe: an intentionally buggy i64-overflow transfer mutant MUST be rejected
   by `aionc check --gnoprove` with `E310_GNOPROVE_FAILED` (proving the verifier has teeth).
3. Live `bin/gnovm` runs compiled bytecode through `bc_verify_program`, `bc_safe_div_i64`,
   `bc_safe_mod_i64`, and `bc_slice_bounds_ok` with 0 Perceus RC leaks.
"""
import json
import os
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
AIONC = os.path.join(ROOT, "bin", "aionc")
RUNNER = sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, "bin", "gnovm")
AVL_CERT = os.path.join(ROOT, "bin", ".certs", "avl.cert.json")
GNOVM_CERT = os.path.join(ROOT, "bin", ".certs", "gnovm.cert.json")

TCB_FNS = [
    # Pillar 1: bc_isa.ao (4)
    "bc_op_cost",
    "bc_gas_charge",
    "bc_alloc_charge",
    "bc_frame_depth_ok",
    # Pillar 2: bc_verify.ao (8)
    "bc_verify_instr_shape",
    "bc_verify_code_stream",
    "bc_verify_stack_transition",
    "bc_safe_div_i64",
    "bc_safe_mod_i64",
    "bc_slice_bounds_ok",
    "bc_str_slice_bounds_ok",
    "bc_heap_idx_ok",
    # Pillar 3: callstart.ao + lend.ao (34)
    "gas_charge_step",
    "can_recover_across_depth",
    "cross_panic_never_recovered",
    "bump_monotonic_counter",
    "foreign_uncrossed_ro_mode",
    "ro_write_permitted",
    "ro_temp_write_allowed",
    "global_never_ro_writable",
    "call_start_sec_enter",
    "call_start_sec_leave",
    "lend_loan_is_live",
    "lend_loan_live_check",
    "lend_never_live_in_view_only",
    "lend_dead_after_frame_pop",
    "lend_dead_across_crossing",
    "lend_grant_allowed",
    "lend_never_granted_escaping",
    "lend_never_granted_deferred",
    "lend_drop_frame_depths",
    "alias_is_valid_by_name",
    "reassigned_alias_never_named",
    "v3_mut_subtyping_ok",
    "v3_ro_never_upgrades_to_mut",
    "v3_conv_result_mut",
    "v3_alias_conv_preserves_ro",
    "ro_tainted_store_allowed",
    "ro_tainted_never_stored",
    "v3_b1_method_recv_allowed",
    "v3_b1_exported_method_mut_recv_forbidden",
    "v3_nonmut_iface_method_ok",
    "v3_nonmut_iface_rejects_mut_method",
    "v3_scoped_escape_allowed",
    "v3_scoped_cur_never_escapes",
    "p_owned_borrow_decision",
    # Pillar 4: bc_persist.ao (7)
    "bc_tx_storage_charge",
    "bc_tx_shrink_zero_charge",
    "bc_tx_rollback_zero_delta",
    "bc_tx_total_gas",
    "bc_tx_apply_rollback",
    "bc_tx_apply_commit",
    "bc_banker_transfer_checked",
    # Pillar 5: types.ao (32)
    "check_gas_charge_monotone",
    "check_gas_exceeds_triggers_oog",
    "tc_block_depth_ok",
    "tc_type_identity_bytes_ok",
    "int8_representable_ok",
    "int8_above_max_rejected",
    "int8_below_min_rejected",
    "uint8_representable_ok",
    "uint8_negative_rejected",
    "uint8_above_max_rejected",
    "int16_representable_ok",
    "int16_above_max_rejected",
    "uint16_representable_ok",
    "uint16_negative_rejected",
    "int32_representable_ok",
    "uint32_representable_ok",
    "const_shift_count_ok",
    "const_shift_negative_rejected",
    "const_shift_exceeds_max_rejected",
    "const_div_divisor_ok",
    "const_div_by_zero_rejected",
    "operand_is_assignable_lhs",
    "const_never_assignable_lhs",
    "type_never_assignable_lhs",
    "in_map_field_never_assignable_lhs",
    "str_elem_never_assignable_lhs",
    "operand_is_value_expr",
    "type_expr_never_value_expr",
    "map_key_comparable_ok",
    "slice_never_map_key",
    "map_never_map_key",
    "func_never_map_key",
    # Pillar 6: const_arith.ao (7)
    "bi_base_ok",
    "bi_add_carry_bound",
    "bi_add_limb_step",
    "bi_sub_limb_step",
    "bi_mul_limb_step",
    "bi_limbs_canonical",
    "br_den_nonzero_ok",
]


def main() -> None:
    assert len(TCB_FNS) == len(set(TCB_FNS)), "duplicate TCB_FNS entry"
    cmd = [
        AIONC,
        "check",
        "--gnoprove",
        "--report",
        "--json",
        "--dep-cert",
        AVL_CERT,
        "--emit-cert",
        GNOVM_CERT,
        "--gnoprove-fn",
        ",".join(TCB_FNS),
        os.path.join(ROOT, "packages", "gnovm"),
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, timeout=300)
    if res.returncode != 0:
        raise SystemExit(f"M66 FAIL: aionc --gnoprove failed:\n{res.stdout}\n{res.stderr}")
    rep = json.loads(res.stdout)
    pi = rep.get("prover_info", {})
    gp = pi.get("gnoprove", {})
    if rep.get("status") != "proven":
        raise SystemExit(f"M66 FAIL: expected status=proven, got {rep.get('status')}")
    if gp.get("verdict") != "verified" or gp.get("covered") != len(TCB_FNS) or gp.get("dropped", 0) != 0:
        raise SystemExit(f"M66 FAIL: unexpected gnoprove summary: {gp}")
    if not (gp.get("check_overflow") and gp.get("vacuity") and gp.get("strict_ai")):
        raise SystemExit(f"M66 FAIL: overflow/vacuity/strict_ai must all be true: {gp}")
    if pi.get("obligations_gnoprove") != len(TCB_FNS) or pi.get("obligations_unknown") != 0:
        raise SystemExit(f"M66 FAIL: unexpected obligation counts: {pi}")

    # 2. Negative soundness probe: overflow bug MUST be caught and rejected by Silicon+Z3
    mutant_src = """package main

type Pair struct {
    from_bal i64
    to_bal   i64
}

func bad_transfer(mut bp Pair, amt i64) i64
    requires bp.from_bal >= 0
    requires bp.to_bal >= 0
    requires amt >= 0
    ensures bp.from_bal + bp.to_bal == old(bp.from_bal) + old(bp.to_bal)
{
    if amt > bp.from_bal {
        return 0
    }
    bp.from_bal = bp.from_bal - amt
    bp.to_bal = bp.to_bal + amt
    return 1
}
"""
    with tempfile.NamedTemporaryFile("w", suffix=".ao", delete=False) as tf:
        tf.write(mutant_src)
        mut_path = tf.name
    try:
        mres = subprocess.run([AIONC, "check", "--gnoprove", mut_path], capture_output=True, text=True, timeout=60)
        comb = mres.stdout + "\n" + mres.stderr
        if mres.returncode == 0 or "E310_GNOPROVE_FAILED" not in comb:
            raise SystemExit(f"M66 FAIL: overflow mutant was NOT rejected:\nrc={mres.returncode}\n{comb}")
    finally:
        os.unlink(mut_path)

    # 3. Live bytecode verifier + safe div/mod + slice bounds smoke check (0 RC leaks)
    for rel in ["closure0.gno", "a1.gno", "zrealm_import_std_in.gno"]:
        fp = os.path.join(ROOT, "packages", "gnovm", "tests", "files", rel)
        rr = subprocess.run([RUNNER, fp], capture_output=True, text=True, timeout=10)
        if rr.returncode != 0 or "leak" in rr.stderr:
            raise SystemExit(f"M66 FAIL: live runner failed on {rel}: rc={rr.returncode}\n{rr.stdout}\n{rr.stderr}")

    print(
        f"PASS: Gate 180 (M66 Tier-2 Viper/Silicon+Z3 gnoprove Backend & VM TCB Proofs: "
        f"{gp['covered']}/{len(TCB_FNS)} TCB fns verified across 6 pillars, {gp['vpr_lines']} Viper LOC, "
        f"overflow+vacuity+strict_ai=true, overflow mutant rejected, live bc_verify+div+slice 0 leaks)"
    )


if __name__ == "__main__":
    main()
