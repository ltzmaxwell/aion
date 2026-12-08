#!/usr/bin/env python3
"""Gate 180 (M66): Tier-2 Viper/Silicon+Z3 Verification via gnoprove & Essential VM TCB Proofs.

Verifies:
1. `aionc check --gnoprove` proves all 31 essential GnoVM TCB functions across 4 pillars:
   - Pillar 1 (`bc_isa.ao`): overflow-safe CPU gas, MAXALLOC, opcode cost, call-frame depth
   - Pillar 2 (`bc_verify.ao`): live pre-execution bytecode verifier (opcode/jump/local/upval bounds + stack transition)
   - Pillar 3 (`callstart.ao`, `lend.ao`): PR #6495/#6580 interrealm R1/R2 security, stateful frame enter/leave unwind, slice lend-drop cleanup
   - Pillar 4 (`bc_persist.ao`): overflow-safe storage gas, stateful atomic rollback/commit, banker coin conservation
   with `-check-overflow`, `-vacuity`, `-strict-ai`, and `-counterexample` enabled (0 dropped, 0 unknown).
2. Negative soundness probe: an intentionally buggy i64-overflow transfer mutant MUST be rejected
   by `aionc check --gnoprove` with `E310_GNOPROVE_FAILED` (proving the verifier has teeth).
3. Live `bin/gnovm` runs compiled bytecode through `bc_verify_program` with 0 Perceus RC leaks.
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
    # Pillar 1: bc_isa.ao (overflow-safe metering)
    "bc_op_cost",
    "bc_gas_charge",
    "bc_alloc_charge",
    "bc_frame_depth_ok",
    # Pillar 2: bc_verify.ao (live pre-execution bytecode verifier)
    "bc_verify_instr_shape",
    "bc_verify_code_stream",
    "bc_verify_stack_transition",
    # Pillar 3: callstart.ao + lend.ao (interrealm isolation, unwind & lend lifecycle)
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
    "lend_drop_frame_depths",
    # Pillar 4: bc_persist.ao (overflow-safe storage gas, stateful rollback/commit, banker conservation)
    "bc_tx_storage_charge",
    "bc_tx_shrink_zero_charge",
    "bc_tx_rollback_zero_delta",
    "bc_tx_total_gas",
    "bc_tx_apply_rollback",
    "bc_tx_apply_commit",
    "bc_banker_transfer_checked",
]


def main() -> None:
    # 1. Verify all 31 essential VM TCB functions via aionc --gnoprove (Viper/Silicon + Z3)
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
    res = subprocess.run(cmd, capture_output=True, text=True, timeout=180)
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

    # 3. Live bytecode verifier execution smoke check (closures + loops + 0 RC leaks)
    for rel in ["closure0.gno", "a1.gno", "zrealm_import_std_in.gno"]:
        fp = os.path.join(ROOT, "packages", "gnovm", "tests", "files", rel)
        rr = subprocess.run([RUNNER, fp], capture_output=True, text=True, timeout=10)
        if rr.returncode != 0 or "leak" in rr.stderr:
            raise SystemExit(f"M66 FAIL: live runner failed on {rel}: rc={rr.returncode}\n{rr.stdout}\n{rr.stderr}")

    print(
        f"PASS: Gate 180 (M66 Tier-2 Viper/Silicon+Z3 gnoprove Backend & VM TCB Proofs: "
        f"{gp['covered']}/{len(TCB_FNS)} TCB fns verified, {gp['vpr_lines']} Viper LOC, "
        f"overflow+vacuity+strict_ai=true, overflow mutant rejected, live bc_verify_program 0 leaks)"
    )


if __name__ == "__main__":
    main()
