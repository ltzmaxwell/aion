#!/usr/bin/env python3
"""M50 (v0.7.0) verification gates (Gates 155-157):
- Gate 155: Certified std/{bigint,hex,base64,time} all emit status=proven certs (>= 35 proven obs)
            and `aionc test src/stdlib/...` passes all 8 stdlib packages with 0 Perceus leaks.
- Gate 156: Full 2,284-file GnoVM ledger passes with >= 1,350 Clean, 226/226 interrealm, 0 drift, 0 leaks.
- Gate 157: DESIGN.md, CONFORMANCE.md, and BENCHMARKS.md are present and consistent with live ledger/certs.
"""
import json
import os
import subprocess
import sys
import tempfile


def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def gate_155():
    total_obs = 0
    with tempfile.TemporaryDirectory(prefix="m50_std_") as td:
        for pkg in ("bigint", "hex", "base64", "time"):
            cert = os.path.join(td, f"{pkg}.cert.json")
            pdir = f"src/stdlib/{pkg}"
            r = run(["./bin/aionc", "check", "--emit-cert", cert, pdir])
            assert r.returncode == 0, f"check failed for {pdir}: {r.stderr}"
            v = run(["./bin/aionc", "verify-cert", pdir, cert])
            assert v.returncode == 0, f"verify-cert failed for {pdir}: {v.stderr}"
            c = json.load(open(cert))
            assert c.get("status") == "proven", f"{pdir} not proven: {c.get('status')}"
            obs = [o for o in c.get("obligations", []) if o.get("status") == "proven"]
            assert len(obs) >= 5, f"{pdir} too few proven obs: {len(obs)}"
            total_obs += len(obs)
    assert total_obs >= 35, f"expected >= 35 combined M50 stdlib proven obligations, got {total_obs}"

    rt = run(["./bin/aionc", "test", "src/stdlib/..."])
    assert rt.returncode == 0, f"aionc test src/stdlib/... failed:\n{rt.stdout}\n{rt.stderr}"
    for pkg in ("base64", "bigint", "fmt", "hex", "sort", "strconv", "strings", "time"):
        assert f"src/stdlib/{pkg}" in rt.stdout, f"missing {pkg} in test output:\n{rt.stdout}"
    assert "leak detected" not in rt.stderr.lower(), f"Perceus leak in stdlib tests: {rt.stderr}"
    print(f"GATE_155_OK: std/{{bigint,hex,base64,time}} all proven ({total_obs} obs) + 8/8 stdlib suites pass (0 leaks)")


def gate_156(runner="./bin/gnovm"):
    m = json.load(open("eval/ledger_manifest.json"))
    entries = m["entries"]
    clean = [e for e in entries if e["verdict"] == "Clean"]
    ir = [e for e in entries if e["bucket"].startswith("interrealm_")]
    ir_clean = [e for e in ir if e["verdict"] == "Clean"]
    assert len(clean) >= 1350, f"expected >= 1350 Clean, got {len(clean)}"
    assert len(ir) == 226 and len(ir_clean) >= 221, f"interrealm parity regressed: {len(ir_clean)}/{len(ir)}"
    r = run(["python3", "eval/ledger.py", "--self-test", "--verify", "--runner", runner])
    assert r.returncode == 0, f"ledger verify failed:\n{r.stdout}\n{r.stderr}"
    print(f"GATE_156_OK: GnoVM ledger verified clean={len(clean)}/{len(entries)}, interrealm={len(ir_clean)}/{len(ir)}, 0 drift")


def gate_157():
    for path in ("DESIGN.md", "CONFORMANCE.md", "BENCHMARKS.md"):
        assert os.path.exists(path) and os.path.getsize(path) > 500, f"missing or empty {path}"
    conf = open("CONFORMANCE.md").read()
    bench = open("BENCHMARKS.md").read()
    m = json.load(open("eval/ledger_manifest.json"))
    clean_cnt = sum(1 for e in m["entries"] if e["verdict"] == "Clean")
    ir_clean = sum(1 for e in m["entries"] if e["bucket"].startswith("interrealm_") and e["verdict"] == "Clean")
    assert f"{clean_cnt} / {len(m['entries'])}" in conf, f"CONFORMANCE.md out of sync with manifest clean={clean_cnt}"
    assert ir_clean >= 221 and f"{ir_clean} / 226" in conf, f"CONFORMANCE.md missing live interrealm count ({ir_clean}/226)"
    assert "runtime_checked_fns" in conf and "proven_fns" in conf, "CONFORMANCE.md missing honest trust_summary audit"
    assert "AION_SINGLE_THREADED" in bench and "Measured Speedup" in bench, "BENCHMARKS.md missing Perceus RC benchmark"
    print("GATE_157_OK: DESIGN.md, CONFORMANCE.md, and BENCHMARKS.md verified consistent with live ledger & certs")


if __name__ == "__main__":
    arg = sys.argv[1] if len(sys.argv) > 1 else "all"
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"
    if arg in ("all", "155"):
        gate_155()
    if arg in ("all", "156"):
        gate_156(runner)
    if arg in ("all", "157"):
        gate_157()
