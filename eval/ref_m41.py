#!/usr/bin/env python3
"""M41 reference checks: #6344 Metered Go/Gno Type Checker + Dual-Corpus Ledger (561 files, >=330 Clean, >=200 proven obligations)."""
import json
import re
import subprocess
import sys


def check_cert(cert_path: str) -> None:
    cert = json.load(open(cert_path))
    assert cert.get("status") == "proven", f"expected proven cert, got {cert.get('status')}"
    obls = cert.get("obligations", [])
    proven = [o for o in obls if o.get("status") == "proven"]
    assert len(proven) >= 200, f"expected >= 200 proven obligations in packages/gnovm, got {len(proven)}"
    fns = {o.get("fn") for o in proven}
    required_fns = {
        "check_gas_charge_monotone",
        "check_gas_exceeds_triggers_oog",
        "int8_representable_ok",
        "int8_above_max_rejected",
        "uint8_negative_rejected",
        "const_shift_count_ok",
        "const_shift_exceeds_max_rejected",
        "const_div_by_zero_rejected",
        "operand_is_assignable_lhs",
        "const_never_assignable_lhs",
        "in_map_field_never_assignable_lhs",
        "str_elem_never_assignable_lhs",
        "type_expr_never_value_expr",
        "slice_never_map_key",
        "map_never_map_key",
        "func_never_map_key",
    }
    missing = required_fns - fns
    assert not missing, f"missing formally proven M41 functions in cert: {missing}"
    assert cert.get("package") == "gnovm", f"unexpected package: {cert.get('package')}"
    print(f"M41_CERT_OK proven={len(proven)}")


def print_expected_m41() -> None:
    print("m41_theorems=200,1,1,0,0,1,0,0,1,0,0,0,1,0,0,0,0,0,0,0")
    print("parse_ok=1")
    print("accum_err_count_ge_8=1")
    print("gas_metered=1")
    print("preprocess_oog=1")
    print("good_check_ok=1")


def check_ledger(runner_bin: str) -> None:
    proc = subprocess.run(
        ["python3", "eval/ledger.py", "--self-test", "--verify", "--runner", runner_bin],
        capture_output=True,
        text=True,
        timeout=90,
    )
    if proc.returncode != 0:
        sys.stderr.write(proc.stdout + proc.stderr)
        raise SystemExit(f"ledger verification failed: rc={proc.returncode}")
    out = proc.stdout
    m = re.search(r"LEDGER_OK total=(\d+) clean=(\d+) known_issue=(\d+)", out)
    assert m, f"missing LEDGER_OK in output: {out!r}"
    total, clean, ki = int(m.group(1)), int(m.group(2)), int(m.group(3))
    manifest = json.load(open("eval/ledger_manifest.json"))
    gc_entries = [e for e in manifest.get("entries", []) if e.get("corpus") == "gocorpus"]
    gc_clean = sum(1 for e in gc_entries if e.get("verdict") == "Clean")
    assert total >= 550 and clean >= 330 and len(gc_entries) >= 190 and gc_clean >= 85, (
        f"expected total>=550 clean>=330 gc>=190 gc_clean>=85, got total={total} clean={clean} gc={len(gc_entries)} gc_clean={gc_clean}"
    )
    print(f"M41_LEDGER_OK total={total} clean={clean} known_issue={ki} gocorpus_clean={gc_clean}/{len(gc_entries)}")


if __name__ == "__main__":
    cmd = sys.argv[1]
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "m41":
        print_expected_m41()
    elif cmd == "ledger":
        check_ledger(sys.argv[2])
    else:
        raise SystemExit(f"unknown cmd: {cmd}")
