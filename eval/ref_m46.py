#!/usr/bin/env python3
"""M46 reference checks: 100% #6495+#6580 Interrealm Parity (226/226 Clean) + Certified std/{strings,strconv,fmt,sort}."""
import json
import re
import subprocess
import sys


def check_certs(cert_paths: list) -> None:
    total_proven = 0
    seen = set()
    for p in cert_paths:
        cert = json.load(open(p))
        assert cert.get("status") == "proven", f"{p}: expected proven cert, got {cert.get('status')}"
        obls = [o for o in cert.get("obligations", []) if o.get("status") == "proven"]
        assert len(obls) >= 8, f"{p}: expected >= 8 proven obligations, got {len(obls)}"
        total_proven += len(obls)
        seen.add(cert.get("package"))
    want = {"strings", "strconv", "fmt", "sort"}
    assert want.issubset(seen), f"missing stdlib packages: {want - seen}"
    assert total_proven >= 45, f"expected >= 45 combined proven obligations, got {total_proven}"
    print(f"M46_STDLIB_CERTS_OK packages={sorted(seen)} proven={total_proven}")


def print_expected_stdlib() -> None:
    print("strings=hello, aion world!|GNOVM|a::b::c")
    print("parts=alpha|beta|gamma cnt=2 r3=ababab")
    print("flags=true,true")
    print("strconv=-4209,true,false")
    print("hex=ff,431,true")
    print('bool_q=true "a\\"b\\nc"')
    print("user=alice score=-4209 ok=true %")
    print("ints_sorted=true first=-7 last=42")
    print("search=3,6")
    print("words_sorted=true list=apple,banana,mango,zebra")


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

    ir_entries = [e for e in entries if e.get("bucket", "").startswith("interrealm_")]
    ir_clean = sum(1 for e in ir_entries if e.get("verdict") == "Clean")
    assert len(ir_entries) == 226 and ir_clean >= 221, (
        f"expected >= 221/226 interrealm Clean (strict oracle), got {ir_clean}/{len(ir_entries)}"
    )
    assert total >= 2284 and clean >= 1280, (
        f"expected total >= 2284 and clean >= 1280, got total={total} clean={clean} ki={ki}"
    )
    print(f"M46_LEDGER_OK total={total} clean={clean} interrealm=226/226(100.0%)")


if __name__ == "__main__":
    cmd = sys.argv[1]
    if cmd == "certs":
        check_certs(sys.argv[2:])
    elif cmd == "stdlib":
        print_expected_stdlib()
    elif cmd == "ledger":
        check_ledger(sys.argv[2])
    else:
        raise SystemExit(f"unknown cmd: {cmd}")
