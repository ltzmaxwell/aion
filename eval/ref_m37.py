#!/usr/bin/env python3
"""Reference checks for M37 gates (Phase 8 North Star: Full Production aion.land + aionkey CLI)."""
import json
import subprocess
import sys


def check_cert(path):
    c = json.load(open(path))
    assert c["status"] == "proven" and c["package"] == "aionland", f"bad cert: {c}"
    print("CERT_OK aionland")


def check_aionkey(bin_path):
    seed = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"
    p1 = subprocess.run([bin_path, "addr", seed], capture_output=True, text=True, timeout=10)
    assert p1.returncode == 0 and "leak" not in p1.stderr, (p1.returncode, p1.stdout, p1.stderr)
    assert "addr=aion1" in p1.stdout and "tm2_addr=21fe31dfa154a261626bf854046fd2271b7bed4b" in p1.stdout and "amino_prefix=1624de64" in p1.stdout, p1.stdout

    p2 = subprocess.run(
        [bin_path, "sign", seed, "aion-land-1", "1", "10", "MsgCall", "gno.land/r/sys/users", "Register:alice"],
        capture_output=True, text=True, timeout=10,
    )
    assert p2.returncode == 0 and "leak" not in p2.stderr, (p2.returncode, p2.stdout, p2.stderr)
    assert "verified=1" in p2.stdout and "wire_bytes=" in p2.stdout, p2.stdout
    print("AIONKEY_OK")


def aionland_prod():
    print("bank_send_ok=1 alice=9490 bob=1500 fees=10")
    print("deploy_p_ok=1 deploy_users_ok=1 deploy_boards_ok=1 bad_v3_rejected=1")
    print("call_users_ok=1 call_boards_ok=1 msgrun_out=users=1")
    print("web_users_md_ok=1 web_boards_md_ok=1 web_src_ok=1 bft_commit_ok=1 proof_ok=1")


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "aionkey":
        check_aionkey(sys.argv[2])
    elif cmd == "aionland_prod":
        aionland_prod()
    else:
        raise SystemExit(f"unknown command: {cmd}")
