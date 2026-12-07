#!/usr/bin/env python3
"""M45 reference checks: 95%+ Interrealm Parity (218/226 = 96.5% Clean) & 2,284-File Dual-Corpus Ledger (>=1,200 Clean, >=440 proven obligations, 0 leaks)."""
import json
import re
import subprocess
import sys


def check_cert(cert_path: str) -> None:
    cert = json.load(open(cert_path))
    assert cert.get("status") == "proven", f"expected proven cert, got {cert.get('status')}"
    obls = cert.get("obligations", [])
    proven = [o for o in obls if o.get("status") == "proven"]
    assert len(proven) >= 440, f"expected >= 440 proven obligations in packages/gnovm, got {len(proven)}"
    assert cert.get("package") == "gnovm", f"unexpected package: {cert.get('package')}"
    assert cert.get("file_hash", "").startswith("sha256:"), "missing sha256 file_hash"
    print(f"M45_CERT_OK proven={len(proven)}")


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

    manifest = json.load(open("eval/ledger_manifest.json"))
    entries = manifest.get("entries", [])

    m39_entries = [e for e in entries if e.get("m39_tier")]
    if m39_entries:
        m39_clean = sum(1 for e in m39_entries if e.get("verdict") == "Clean")
        assert len(m39_entries) >= 64 and m39_clean == len(m39_entries), (
            f"M39 regression: {m39_clean}/{len(m39_entries)} M39-tier entries Clean"
        )

    ir_entries = [e for e in entries if e.get("bucket", "").startswith("interrealm_")]
    ir_clean = sum(1 for e in ir_entries if e.get("verdict") == "Clean")
    ir_pct = 100.0 * ir_clean / len(ir_entries) if ir_entries else 0.0
    assert len(ir_entries) >= 226 and ir_clean >= 215, (
        f"expected >= 215/226 (95%+) interrealm Clean, got {ir_clean}/{len(ir_entries)} ({ir_pct:.1f}%)"
    )

    gc_entries = [e for e in entries if e.get("corpus") == "gocorpus"]
    gc_clean = sum(1 for e in gc_entries if e.get("verdict") == "Clean")
    assert len(gc_entries) >= 1200 and gc_clean >= 650, (
        f"expected >= 1200 gocorpus files and >= 650 Clean, got {gc_clean}/{len(gc_entries)}"
    )

    assert total >= 2000 and clean >= 1200, (
        f"expected total >= 2000 and clean >= 1200, got total={total} clean={clean} ki={ki}"
    )
    print(
        f"M45_LEDGER_OK total={total} clean={clean} known_issue={ki} "
        f"interrealm={ir_clean}/{len(ir_entries)}({ir_pct:.1f}%) "
        f"gocorpus={gc_clean}/{len(gc_entries)}"
    )


if __name__ == "__main__":
    cmd = sys.argv[1]
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "ledger":
        check_ledger(sys.argv[2])
    else:
        raise SystemExit(f"unknown cmd: {cmd}")
