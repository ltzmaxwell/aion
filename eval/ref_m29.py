#!/usr/bin/env python3
"""Reference checks for M29 gates (certified packages/tm2 + packages/aionvm E2E)."""
import json
import sys


def check_cert(path, expected_pkg):
    c = json.load(open(path))
    assert c["status"] == "proven", f"expected proven cert for {expected_pkg}, got {c}"
    assert c["package"] == expected_pkg, f"expected package {expected_pkg}, got {c['package']}"
    print("CERT_OK", expected_pkg)


def tm2_aionvm():
    print("block1_ok=1 deploy_gas_gt0=1")
    print("block2_res=15|40|count=40")
    print("replay_rejected=1 badsig_rejected=1")
    print("oog_ok=0 oog_rolled_back=1")
    print("render=count=40;kv=hello-aion;by=aion1")
    print("avl_proof=1 chain_valid=1 height=3")


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    if cmd == "cert":
        check_cert(sys.argv[2], sys.argv[3])
    elif cmd == "tm2_aionvm":
        tm2_aionvm()
    else:
        raise SystemExit(f"unknown command: {cmd}")
