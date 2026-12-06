#!/usr/bin/env python3
"""M42 reference checks: Bytecode Stack/Op Machine & Exact GasConfig CPU + Storage Metering (>=300 proven obligations)."""
import json
import sys


def check_cert(cert_path: str) -> None:
    cert = json.load(open(cert_path))
    assert cert.get("status") == "proven", f"expected proven cert, got {cert.get('status')}"
    obls = cert.get("obligations", [])
    proven = [o for o in obls if o.get("status") == "proven"]
    assert len(proven) >= 300, f"expected >= 300 proven obligations in packages/gnovm, got {len(proven)}"
    fns = {o.get("fn") for o in proven}
    required_fns = {
        "op_stack_push_depth",
        "op_stack_pop_depth",
        "op_stack_binop_net",
        "op_stack_underflow_blocked",
        "op_stack_overflow_blocked",
        "op_frame_enter_depth",
        "op_frame_leave_depth",
        "op_frame_bp_restored",
        "op_local_slot_in_bounds",
        "op_cpu_cost_exact",
        "op_gas_consume_exact",
        "op_gas_oog_sound",
        "op_call_gas_linear",
        "op_storage_byte_delta",
        "op_storage_charge_nonneg",
        "op_storage_shrink_zero_charge",
        "op_storage_delta_additive",
        "op_total_gas_conservation",
    }
    missing = required_fns - fns
    assert not missing, f"missing formally proven M42 functions in cert: {missing}"
    assert cert.get("package") == "gnovm", f"unexpected package: {cert.get('package')}"
    print(f"M42_CERT_OK proven={len(proven)}")


def print_expected_m42() -> None:
    print("m42_theorems=4,3,4,0,0,3,2,4,6,81,181,1,324,5,500,0,8,1500")
    print("ast_ok=1")
    print("bc_ok=1")
    print("parity_exact=1")
    print("bc_out=55 55 55055")
    print("7")
    print("gas_conserved=1")
    print("storage_delta=20")
    print("bc_oog=1")


if __name__ == "__main__":
    cmd = sys.argv[1]
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "m42":
        print_expected_m42()
    else:
        raise SystemExit(f"unknown cmd: {cmd}")
