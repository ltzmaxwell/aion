#!/usr/bin/env python3
"""M43 reference checks: Orthogonal Persistence + chain/ufmt Stdlibs + 1,111-File Ledger (>=630 Clean, >=370 proven obligations)."""
import json
import re
import subprocess
import sys


def check_cert(cert_path: str) -> None:
    cert = json.load(open(cert_path))
    assert cert.get("status") == "proven", f"expected proven cert, got {cert.get('status')}"
    obls = cert.get("obligations", [])
    proven = [o for o in obls if o.get("status") == "proven"]
    assert len(proven) >= 370, f"expected >= 370 proven obligations in packages/gnovm, got {len(proven)}"
    fns = {o.get("fn") for o in proven}
    required_fns = {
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
    }
    missing = required_fns - fns
    assert not missing, f"missing formally proven M43 functions in cert: {missing}"
    assert cert.get("package") == "gnovm", f"unexpected package: {cert.get('package')}"
    print(f"M43_CERT_OK proven={len(proven)}")


def print_expected_m43() -> None:
    print("m43_theorems=192,224,64,0,1,0,0,1,0,0,1,0,1,0,1,0,1,0,700,550")
    print("persist_guards=1,1,1,1")
    print("persist_deltas=1,1,1,1")
    print("banker_ok=1")
    print("banker_bals=600,400,100")
    print("stdlib_run_ok=1")
    print("stdlib_out=aionland-1:gno.land:1:40")
    print("event_stored=1:k=v")


def check_ledger(runner_bin: str) -> None:
    proc = subprocess.run(
        ["python3", "eval/ledger.py", "--self-test", "--verify", "--runner", runner_bin],
        capture_output=True,
        text=True,
        timeout=120,
    )
    if proc.returncode != 0:
        sys.stderr.write(proc.stdout + proc.stderr)
        raise SystemExit(f"ledger verification failed: rc={proc.returncode}")
    out = proc.stdout
    m = re.search(r"LEDGER_OK total=(\d+) clean=(\d+) known_issue=(\d+)", out)
    assert m, f"missing LEDGER_OK in output: {out!r}"
    total, clean, ki = int(m.group(1)), int(m.group(2)), int(m.group(3))
    assert total >= 1100 and clean >= 630, (
        f"expected total >= 1100 and clean >= 630, got total={total} clean={clean} ki={ki}"
    )
    print(f"M43_LEDGER_OK total={total} clean={clean} known_issue={ki}")


if __name__ == "__main__":
    cmd = sys.argv[1]
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "m43":
        print_expected_m43()
    elif cmd == "ledger":
        check_ledger(sys.argv[2])
    else:
        raise SystemExit(f"unknown cmd: {cmd}")
