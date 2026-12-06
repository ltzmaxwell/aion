#!/usr/bin/env python3
"""M40 reference checks: Full 226 #6495+#6580 Upstream Corpus (246 total, >=210 Clean, >=120 proven obligations)."""
import json
import re
import subprocess
import sys


def check_cert(cert_path: str) -> None:
    cert = json.load(open(cert_path))
    assert cert.get("status") == "proven", f"expected proven cert, got {cert.get('status')}"
    obls = cert.get("obligations", [])
    proven = [o for o in obls if o.get("status") == "proven"]
    assert len(proven) >= 120, f"expected >= 120 proven obligations in packages/gnovm, got {len(proven)}"
    fns = {o.get("fn") for o in proven}
    required_fns = {
        "ro_tainted_store_allowed",
        "ro_tainted_never_stored",
        "v3_b1_method_recv_allowed",
        "v3_b1_exported_method_mut_recv_forbidden",
        "v3_nonmut_iface_method_ok",
        "v3_nonmut_iface_rejects_mut_method",
        "v3_scoped_escape_allowed",
        "v3_scoped_cur_never_escapes",
        "p_owned_borrow_decision",
    }
    missing = required_fns - fns
    assert not missing, f"missing formally proven M40 functions in cert: {missing}"
    assert cert.get("package") == "gnovm", f"unexpected package: {cert.get('package')}"
    print(f"M40_CERT_OK proven={len(proven)}")


def print_expected_m40() -> None:
    print("m40_theorems=0,0,0,0,0,0,0,0,1")
    print("multifile_deploy_ok=1")
    print("multifile_run_ok=1")
    print("multifile_out=42 7")
    print("p_immutable_blocked=1")
    print("b1_method_blocked=1")
    print("nonmut_iface_blocked=1")
    print("scoped_cur_blocked=1")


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
    assert total >= 246 and clean >= 210, (
        f"expected total >= 246 and clean >= 210, got total={total} clean={clean} ki={ki}"
    )
    print(f"M40_LEDGER_OK total={total} clean={clean} known_issue={ki}")


if __name__ == "__main__":
    cmd = sys.argv[1]
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "m40":
        print_expected_m40()
    elif cmd == "ledger":
        check_ledger(sys.argv[2])
    else:
        raise SystemExit(f"unknown cmd: {cmd}")
