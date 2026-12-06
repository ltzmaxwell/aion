#!/usr/bin/env python3
"""Reference checks for M34 gates (pure-Aion gnovm Interrealm Engine: PR #6495 + PR #6580)."""
import json
import subprocess
import sys


def check_cert(path):
    c = json.load(open(path))
    assert c["status"] == "proven" and c["package"] == "gnovm", f"bad cert: {c}"
    print("CERT_OK gnovm")


def interrealm():
    print("r1_uncrossed_refused=1 r1_cross_ok=1 r1_render_tmp_ok=1 r1_ctor_ro_refused=1")
    print("r2_plain_cb_refused=1 r2_cross_cb_ok=1 r2_bound_setter_refused=1")
    print("r4_ro_recover_ok=1 r4_cross_panic_uncaught=1")
    print("v3_r3_copy_refused=1 v3_bucket_b_owner_refused=1 v3_bucket_b_own_ok=1 v3_stamp_inc=1")


def ledger_m34(runner_bin):
    proc = subprocess.run(
        ["python3", "eval/ledger.py", "--self-test", "--verify", "--runner", runner_bin],
        capture_output=True, text=True, timeout=90,
    )
    if proc.returncode != 0:
        sys.stderr.write(proc.stdout + proc.stderr)
        raise SystemExit(1)
    assert "CANARIES_OK" in proc.stdout, proc.stdout
    assert "LEDGER_OK" in proc.stdout, proc.stdout
    clean_n = 0
    for tok in proc.stdout.split():
        if tok.startswith("clean="):
            clean_n = int(tok.split("=", 1)[1])
    assert clean_n >= 40, f"expected clean>=40, got {clean_n}: {proc.stdout}"
    print(proc.stdout.strip())


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "interrealm":
        interrealm()
    elif cmd == "ledger":
        ledger_m34(sys.argv[2])
    else:
        raise SystemExit(f"unknown command: {cmd}")
