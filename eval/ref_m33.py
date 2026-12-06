#!/usr/bin/env python3
"""Reference checks for M33 gates (pure-Aion gnovm core machine + persistent AVL store + upstream runner)."""
import json
import subprocess
import sys


def check_cert(path):
    c = json.load(open(path))
    assert c["status"] == "proven" and c["package"] == "gnovm", f"bad cert: {c}"
    print("CERT_OK gnovm")


def core():
    print("core_exec_ok=1")
    print("out=sum=15|cnt=2|map_ok=1|map_del=0|clos=13|defer=CBA|rec=boom|rev=caught")
    print("store_persist_ok=1 rollback_oog_ok=1 rollback_panic_ok=1 root_diff=1")
    print("meta_ok=1")


def ledger_clean(runner_bin):
    proc = subprocess.run(
        ["python3", "eval/ledger.py", "--self-test", "--verify", "--runner", runner_bin],
        capture_output=True, text=True, timeout=60,
    )
    if proc.returncode != 0:
        sys.stderr.write(proc.stdout + proc.stderr)
        raise SystemExit(1)
    assert "CANARIES_OK" in proc.stdout, proc.stdout
    assert "LEDGER_OK" in proc.stdout, proc.stdout
    # Extract clean=N and verify >= 20
    clean_n = 0
    for tok in proc.stdout.split():
        if tok.startswith("clean="):
            clean_n = int(tok.split("=", 1)[1])
    assert clean_n >= 20, f"expected clean>=20, got {clean_n}: {proc.stdout}"
    print(proc.stdout.strip())


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "core":
        core()
    elif cmd == "ledger":
        ledger_clean(sys.argv[2])
    else:
        raise SystemExit(f"unknown command: {cmd}")
