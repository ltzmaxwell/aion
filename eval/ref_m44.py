#!/usr/bin/env python3
"""M44 reference checks: Native Proof-Carrying Gno Smart Contracts (gnoprove) + aion.land + 4-validator BFT2 (>=430 proven obligations)."""
import json
import sys


def check_cert(cert_path: str) -> None:
    cert = json.load(open(cert_path))
    assert cert.get("status") == "proven", f"expected proven cert, got {cert.get('status')}"
    obls = cert.get("obligations", [])
    proven = [o for o in obls if o.get("status") == "proven"]
    assert len(proven) >= 430, f"expected >= 430 proven obligations in packages/gnovm, got {len(proven)}"
    fns = {o.get("fn") for o in proven}
    required_fns = {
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
    }
    missing = required_fns - fns
    assert not missing, f"missing formally proven M44 functions in cert: {missing}"
    assert cert.get("package") == "gnovm", f"unexpected package: {cert.get('package')}"
    print(f"M44_CERT_OK proven={len(proven)}")


def print_expected_m44() -> None:
    print("m44_theorems=40,40,80,60,5,12,1,1,1,1,0,0")
    print("cert_status=proven proven=4 verify=1 tamper_rej=1")
    print("deploy_good=1 reject_bad=1 call_out=70 bft_ok=1 merkle_cert_ok=1 web_badge_ok=1")


if __name__ == "__main__":
    cmd = sys.argv[1]
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "m44":
        print_expected_m44()
    else:
        raise SystemExit(f"unknown cmd: {cmd}")
