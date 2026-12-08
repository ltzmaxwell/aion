#!/usr/bin/env python3
"""Gate 180 (M66): Full gnoprove v0.6.x Capabilities in Aion & 146 Verified VM/Consensus/SDK Proofs.

Verifies:
1. `aionc check --gnoprove` proves all 136 essential GnoVM TCB functions across 9 pillars:
   - Pillar 1 (`bc_isa.ao`, 4): overflow-safe CPU gas, MAXALLOC, opcode cost, call-frame depth
   - Pillar 2 (`bc_verify.ao`, 14): live pre-execution bytecode verifier (with `decreases` + `forall` opcode validity),
     stack transition, SIGFPE-free signed i64 div/mod, 2-/3-index slice & string bounds, heap index,
     shift-count UB guard, overflow-safe array/string alloc, jump-patch guard, defer-depth & int-width bounds
   - Pillar 3 (`callstart.ao`, `lend.ao`, 34): PR #6495 & PR #6580 v3 interrealm R1/R2/v3 lattice,
     stateful BcFrameSecState enter/leave unwind, terminating slice-loop lend_drop_frame_depths (`decreases`)
   - Pillar 4 (`bc_persist.ao`, 7): overflow-safe storage/total gas, stateful atomic rollback/commit,
     stateful BcBankerPair coin conservation & self-transfer safety
   - Pillar 5 (`types.ao`, 32): overflow-safe typechecker DoS metering, VPBlock depth <= 127,
     16KiB type-identity DoS guard, int8..uint32 representability, shift/const-div, operand & comparability lattices
   - Pillar 6 (`const_arith.ao`, 7): base-10^9 arbitrary-precision limb add/sub/mul-accumulate overflow &
     carry conservation, terminating universal canonical limb verifier (`decreases` + `forall`), rational denominator
   - Pillar 7 (`persist.ao`, 19): `nopanic` PkgID immutability, HIV/RO-tainted non-persistability,
     DidUpdate owner isolation, overflow-safe refcount lifecycle, banker capability/envelope/conservation
   - Pillar 8 (`gnoprove.ao`, 12): `nopanic` self-verified interval abstract interpreter soundness & deploy-gate theorems
   - Pillar 9 (`preprocess.ao`, `store.ao`, 7): `nopanic` overflow-safe AST-node gas metering, ASCII/depth guards,
     overflow-safe monotonic crossing stamp, verified `Map[str, i64]` cross-package sequence non-interference (`forall`)
2. Pillar 10 (`packages/tm2` + `packages/aionland`, 10): `nopanic` overflow-safe Tendermint BFT2 quorum intersection,
   height/IAVL-version monotonicity, WAL frame length, Bank Keeper coin conservation/mint, Auth sequence monotonicity.
3. Spec mutation-strength testing (`--gnoprove-mutate`) kills injected single-site bugs on verified kernels.
4. Negative soundness probe: an intentionally buggy i64-overflow transfer mutant MUST be rejected
   by `aionc check --gnoprove` with `E310_GNOPROVE_FAILED`.
5. Live `bin/gnovm` runs compiled bytecode through live verified guards with 0 Perceus RC leaks.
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
BINARY_CERT = os.path.join(ROOT, "bin", ".certs", "binary.cert.json")
CRYPTO_CERT = os.path.join(ROOT, "bin", ".certs", "crypto.cert.json")
GNOVM_CERT = os.path.join(ROOT, "bin", ".certs", "gnovm.cert.json")
TM2_CERT = os.path.join(ROOT, "bin", ".certs", "tm2.cert.json")
AIONLAND_CERT = os.path.join(ROOT, "bin", ".certs", "aionland.cert.json")

TCB_FNS = [
    # Pillar 1: bc_isa.ao (4)
    "bc_op_cost",
    "bc_gas_charge",
    "bc_alloc_charge",
    "bc_frame_depth_ok",
    # Pillar 2: bc_verify.ao (14)
    "bc_verify_instr_shape",
    "bc_verify_code_stream",
    "bc_verify_stack_transition",
    "bc_safe_div_i64",
    "bc_safe_mod_i64",
    "bc_slice_bounds_ok",
    "bc_str_slice_bounds_ok",
    "bc_heap_idx_ok",
    "bc_shift_amount_ok",
    "bc_array_alloc_bytes_ok",
    "bc_str_concat_len_ok",
    "bc_jump_patch_ok",
    "bc_defer_depth_ok",
    "bc_int_width_bounds_ok",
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
    # Pillar 7: persist.ao (19)
    "pkgid_flags_encode",
    "stdlib_always_immutable",
    "p_pkg_always_immutable",
    "realm_pkg_mutable",
    "persist_object_allowed",
    "hiv_never_persisted",
    "ro_tainted_never_persisted",
    "did_update_owner_allowed",
    "immutable_pkg_update_rejected",
    "cross_owner_update_rejected",
    "obj_refcount_inc",
    "obj_refcount_dec",
    "obj_can_delete",
    "nonzero_refcount_never_deleted",
    "banker_write_allowed",
    "readonly_banker_never_writes",
    "origin_send_within_envelope",
    "origin_send_over_envelope_rejected",
    "banker_send_conservation",
    # Pillar 8: gnoprove.ao (12)
    "iv_add_lo_sound",
    "iv_add_hi_sound",
    "iv_sub_lo_sound",
    "iv_sub_hi_sound",
    "iv_join_lo_sound",
    "iv_join_hi_sound",
    "iv_ge_check_sound",
    "iv_gt_check_sound",
    "iv_le_check_sound",
    "cert_deploy_gate_allowed",
    "unproven_contract_never_deployed",
    "tampered_cert_never_accepted",
    # Pillar 9: preprocess.ao + store.ao (7)
    "pp_charge_node_gas",
    "pp_is_exported_byte",
    "pp_is_digit_byte",
    "pp_recursion_depth_ok",
    "store_next_stamp_safe",
    "store_pkg_seq_bump",
    "store_readonly_write_allowed",
]

TM2_FNS = [
    "bft_quorum_intersection_theorem",
    "valset_quorum_check",
    "bft_next_height",
    "bft_has_quorum_bool",
    "iavl_next_version",
    "wal_frame_total_len",
]

AIONLAND_FNS = [
    "bank_transfer_calc",
    "bank_mint_calc",
    "auth_next_seq_calc",
    "bank_can_debit",
]


def run_pkg_verify(pkg_rel: str, dep_certs: list[str], emit_cert: str, fns: list[str]) -> dict:
    cmd = [AIONC, "check", "--gnoprove", "--report", "--json"]
    for dc in dep_certs:
        cmd.extend(["--dep-cert", dc])
    cmd.extend(["--emit-cert", emit_cert, "--gnoprove-fn", ",".join(fns), os.path.join(ROOT, pkg_rel)])
    res = subprocess.run(cmd, capture_output=True, text=True, timeout=420)
    if res.returncode != 0:
        raise SystemExit(f"M66 FAIL ({pkg_rel}): aionc --gnoprove failed:\n{res.stdout}\n{res.stderr}")
    rep = json.loads(res.stdout)
    pi = rep.get("prover_info", {})
    gp = pi.get("gnoprove", {})
    if rep.get("status") != "proven":
        raise SystemExit(f"M66 FAIL ({pkg_rel}): expected status=proven, got {rep.get('status')}")
    if gp.get("verdict") != "verified" or gp.get("covered", 0) < len(fns) or gp.get("dropped", 0) != 0:
        raise SystemExit(f"M66 FAIL ({pkg_rel}): unexpected gnoprove summary: {gp}")
    if not (gp.get("check_overflow") and gp.get("vacuity") and gp.get("strict_ai")):
        raise SystemExit(f"M66 FAIL ({pkg_rel}): overflow/vacuity/strict_ai must all be true: {gp}")
    if pi.get("obligations_unknown", 0) != 0 or pi.get("obligations_tier2_pending", 0) != 0:
        raise SystemExit(f"M66 FAIL ({pkg_rel}): unresolved obligations remain: {pi}")
    return rep


def main() -> None:
    assert len(TCB_FNS) == len(set(TCB_FNS)), "duplicate TCB_FNS entry"
    assert len(TM2_FNS) == len(set(TM2_FNS)), "duplicate TM2_FNS entry"
    assert len(AIONLAND_FNS) == len(set(AIONLAND_FNS)), "duplicate AIONLAND_FNS entry"

    # Ensure stdlib dep certs exist
    for std_pkg, cert_p in [("src/stdlib/avl", AVL_CERT), ("src/stdlib/binary", BINARY_CERT), ("src/stdlib/crypto", CRYPTO_CERT)]:
        if not os.path.exists(cert_p):
            r = subprocess.run([AIONC, "check", "--emit-cert", cert_p, os.path.join(ROOT, std_pkg)], capture_output=True, text=True)
            if r.returncode != 0:
                raise SystemExit(f"M66 FAIL: failed to emit {cert_p}:\n{r.stdout}\n{r.stderr}")

    rep_gnovm = run_pkg_verify("packages/gnovm", [AVL_CERT], GNOVM_CERT, TCB_FNS)
    rep_tm2 = run_pkg_verify("packages/tm2", [AVL_CERT, BINARY_CERT, CRYPTO_CERT], TM2_CERT, TM2_FNS)
    rep_sdk = run_pkg_verify(
        "packages/aionland",
        [AVL_CERT, BINARY_CERT, CRYPTO_CERT, TM2_CERT, GNOVM_CERT],
        AIONLAND_CERT,
        AIONLAND_FNS,
    )

    gp_gnovm = rep_gnovm["prover_info"]["gnoprove"]
    gp_tm2 = rep_tm2["prover_info"]["gnoprove"]
    gp_sdk = rep_sdk["prover_info"]["gnoprove"]
    total_vpr = gp_gnovm["vpr_lines"] + gp_tm2["vpr_lines"] + gp_sdk["vpr_lines"]
    total_target_fns = len(TCB_FNS) + len(TM2_FNS) + len(AIONLAND_FNS)

    # 2. Multi-pillar spec mutation-strength suite (`--gnoprove-mutate`) across 4 core live TCB pillars
    mut_suites = [
        ("vm_bounds_stack", "packages/gnovm", [AVL_CERT], "bc_verify_stack_transition,bc_str_slice_bounds_ok,bc_heap_idx_ok,bc_shift_amount_ok", 8, 80.0),
        ("banker_persist", "packages/gnovm", [AVL_CERT], "bc_banker_transfer_checked,bc_tx_apply_rollback,bc_tx_storage_charge", 8, 80.0),
        ("interrealm_tc", "packages/gnovm", [AVL_CERT], "call_start_sec_enter,ro_write_permitted,tc_block_depth_ok", 8, 80.0),
        ("tm2_bft_quorum", "packages/tm2", [AVL_CERT, BINARY_CERT, CRYPTO_CERT], "bft_has_quorum_bool,bft_quorum_intersection_theorem", 6, 80.0),
    ]
    mut_killed_tot = 0
    mut_eval_tot = 0
    for label, pkg_rel, dep_certs, fn_csv, limit, min_rate in mut_suites:
        mut_cmd = [
            AIONC, "check", "--gnoprove", "--report", "--json",
            "--gnoprove-mutate", "--gnoprove-mutate-limit", str(limit),
        ]
        for dc in dep_certs:
            mut_cmd.extend(["--dep-cert", dc])
        mut_cmd.extend(["--gnoprove-fn", fn_csv, os.path.join(ROOT, pkg_rel)])
        mres_s = subprocess.run(mut_cmd, capture_output=True, text=True, timeout=240)
        if mres_s.returncode != 0:
            raise SystemExit(f"M66 FAIL ({label} mutate): {mres_s.stdout}\n{mres_s.stderr}")
        mrep = json.loads(mres_s.stdout)
        mi = mrep.get("prover_info", {}).get("gnoprove", {}).get("mutation", {})
        ev = mi.get("evaluated", 0)
        kl = mi.get("killed", 0)
        kr = mi.get("kill_rate", 0.0)
        if ev < 2 or kr < min_rate:
            raise SystemExit(f"M66 FAIL ({label} mutate): expected >= {min_rate}% kill rate, got {mi}")
        mut_killed_tot += kl
        mut_eval_tot += ev

    # 3. Anti-shadow-model live-wiring audit: every core runtime TCB kernel MUST have a live caller in packages/gnovm
    live_wiring_checks = [
        ("bc_verify_program(", "packages/gnovm/bc_vm.ao"),
        ("bc_gas_charge(", "packages/gnovm/bc_vm.ao"),
        ("bc_alloc_charge(", "packages/gnovm/values.ao"),
        ("bc_frame_depth_ok(", "packages/gnovm/bc_vm.ao"),
        ("bc_safe_div_i64(", "packages/gnovm/bc_vm.ao"),
        ("bc_safe_mod_i64(", "packages/gnovm/bc_vm.ao"),
        ("bc_slice_bounds_ok(", "packages/gnovm/bc_vm.ao"),
        ("bc_str_slice_bounds_ok(", "packages/gnovm/bc_vm.ao"),
        ("bc_heap_idx_ok(", "packages/gnovm/values.ao"),
        ("bc_shift_amount_ok(", "packages/gnovm/bc_vm.ao"),
        ("bc_array_alloc_bytes_ok(", "packages/gnovm/bc_vm.ao"),
        ("bc_str_concat_len_ok(", "packages/gnovm/bc_vm.ao"),
        ("bc_jump_patch_ok(", "packages/gnovm/bc_compiler.ao"),
        ("bc_defer_depth_ok(", "packages/gnovm/bc_vm.ao"),
        ("bc_verify_stack_transition(", "packages/gnovm/bc_vm.ao"),
        ("bc_tx_apply_rollback(", "packages/gnovm/bc_persist.ao"),
        ("bc_tx_apply_commit(", "packages/gnovm/bc_persist.ao"),
        ("bc_banker_transfer_checked(", "packages/gnovm/persist.ao"),
        ("call_start_sec_leave(", "packages/gnovm/callstart.ao"),
        ("pp_charge_node_gas(", "packages/gnovm/preprocess.ao"),
        ("store_next_stamp_safe(", "packages/gnovm/store.ao"),
        ("store_pkg_seq_bump(", "packages/gnovm/store.ao"),
    ]
    for call_tok, rel_file in live_wiring_checks:
        txt = open(os.path.join(ROOT, rel_file)).read()
        # Must appear outside its own `func <name>(` definition
        cnt = txt.count(call_tok) - txt.count("func " + call_tok)
        if cnt < 1:
            raise SystemExit(f"M66 FAIL: verified kernel {call_tok} is NOT wired live in {rel_file}")

    # 4. Negative soundness probe: overflow bug MUST be caught and rejected by Silicon+Z3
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

    # 4. Live bytecode verifier + safe div/mod + slice bounds + store/preprocess smoke check (0 RC leaks)
    for rel in ["closure0.gno", "a1.gno", "zrealm_import_std_in.gno"]:
        fp = os.path.join(ROOT, "packages", "gnovm", "tests", "files", rel)
        rr = subprocess.run([RUNNER, fp], capture_output=True, text=True, timeout=10)
        if rr.returncode != 0 or "leak" in rr.stderr:
            raise SystemExit(f"M66 FAIL: live runner failed on {rel}: rc={rr.returncode}\n{rr.stdout}\n{rr.stderr}")

    mut_pct = (100.0 * mut_killed_tot / mut_eval_tot) if mut_eval_tot else 0.0
    print(
        f"PASS: Gate 180 (M66 Full gnoprove v0.6.x & Live-Wired VM/Consensus/SDK TCB Proofs: "
        f"{total_target_fns}/{total_target_fns} fns verified across 10 pillars "
        f"[gnovm={len(TCB_FNS)}, tm2={len(TM2_FNS)}, aionland={len(AIONLAND_FNS)}], "
        f"{total_vpr} Viper LOC, {len(live_wiring_checks)}/{len(live_wiring_checks)} live-wired kernels, "
        f"overflow+vacuity+strict_ai=true, "
        f"4-pillar mutate={mut_killed_tot}/{mut_eval_tot}({mut_pct:.1f}%), "
        f"overflow mutant rejected, live runner 0 leaks)"
    )


if __name__ == "__main__":
    main()
