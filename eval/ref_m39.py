#!/usr/bin/env python3
"""M39 reference checks: Complete #6495 R2 Lend/Alias + #6580 v3 Parity (64/64 Clean, >=50 proven obligations)."""
import json
import re
import subprocess
import sys


def check_cert(cert_path: str) -> None:
    cert = json.load(open(cert_path))
    assert cert.get("status") == "proven", f"expected proven cert, got {cert.get('status')}"
    obls = cert.get("obligations", [])
    proven = [o for o in obls if o.get("status") == "proven"]
    assert len(proven) >= 50, f"expected >= 50 proven obligations in packages/gnovm, got {len(proven)}"
    fns = {o.get("fn") for o in proven}
    required_fns = {
        "lend_loan_live_check",
        "lend_never_live_in_view_only",
        "lend_dead_after_frame_pop",
        "lend_dead_across_crossing",
        "lend_grant_allowed",
        "lend_never_granted_escaping",
        "lend_never_granted_deferred",
        "alias_is_valid_by_name",
        "reassigned_alias_never_named",
        "v3_mut_subtyping_ok",
        "v3_ro_never_upgrades_to_mut",
        "v3_conv_result_mut",
        "v3_alias_conv_preserves_ro",
    }
    missing = required_fns - fns
    assert not missing, f"missing formally proven M39 functions in cert: {missing}"
    assert cert.get("package") == "gnovm", f"unexpected package: {cert.get('package')}"
    assert cert.get("file_hash", "").startswith("sha256:"), "missing sha256 file_hash"
    print(f"M39_CERT_OK proven={len(proven)}")


def print_expected_lend_v3() -> None:
    print("theorems=1,0,0,0,1,0,0,1,0,1,0,1,0")
    print("lib_deploy_ok=1")
    print("realm_run_ok=1")
    print("realm_out=13 true true true true")
    print("v3_alias_ro_blocked=1")
    print("v3_inner_mut_blocked=1")


def check_ledger(runner_bin: str) -> None:
    proc = subprocess.run(
        ["python3", "eval/ledger.py", "--self-test", "--verify", "--runner", runner_bin],
        capture_output=True,
        text=True,
        timeout=60,
    )
    if proc.returncode != 0:
        sys.stderr.write(proc.stdout + proc.stderr)
        raise SystemExit(f"ledger verification failed: rc={proc.returncode}")
    out = proc.stdout
    m = re.search(r"LEDGER_OK total=(\d+) clean=(\d+) known_issue=(\d+)", out)
    assert m, f"missing LEDGER_OK in output: {out!r}"
    total, clean, ki = int(m.group(1)), int(m.group(2)), int(m.group(3))
    manifest = json.load(open("eval/ledger_manifest.json"))
    m39_entries = [e for e in manifest.get("entries", []) if e.get("m39_tier")]
    if m39_entries:
        m39_clean = sum(1 for e in m39_entries if e.get("verdict") == "Clean")
        assert len(m39_entries) >= 64 and m39_clean == len(m39_entries), (
            f"M39 regression: {m39_clean}/{len(m39_entries)} M39-tier entries Clean"
        )
    assert total >= 64 and clean >= 64, f"expected >= 64 Clean, got total={total} clean={clean} ki={ki}"
    print(f"M39_LEDGER_OK total={total} clean={clean} known_issue={ki}")


if __name__ == "__main__":
    cmd = sys.argv[1]
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "lend_v3":
        print_expected_lend_v3()
    elif cmd == "ledger":
        check_ledger(sys.argv[2])
    else:
        raise SystemExit(f"unknown cmd: {cmd}")
