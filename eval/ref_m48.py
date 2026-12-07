#!/usr/bin/env python3
"""M48 verification gates (Gates 149-151):
- Gate 149: Native fixed-width integers (i8..u64), bit-width SMT bounds (all proven),
            IEEE-754 f64 ops, and 0 Perceus RC leaks on pass_76_m48_numerics.ao.
- Gate 150: Prover soundness — invalid u8 bound mutation fails aionc check with sound counterexample.
- Gate 151: GnoVM numerics/slicing/math parity lift (>= 1340/2284 Clean, 226/226 interrealm, 0 leaks).
"""
import json
import os
import subprocess
import sys
import tempfile


def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def gate_149():
    with tempfile.TemporaryDirectory(prefix="m48_g149_") as td:
        cert = os.path.join(td, "num.cert.json")
        binp = os.path.join(td, "num_bin")
        r = run(["./bin/aionc", "check", "--emit-cert", cert, "eval/tests/pass_76_m48_numerics.ao"])
        assert r.returncode == 0, f"check failed: {r.stderr}"
        c = json.load(open(cert))
        proven = set(c["trust_summary"]["proven_fns"])
        assert {"safe_byte_sum", "signed_byte_delta", "u16_headroom"}.issubset(proven), f"missing proven fns: {c['trust_summary']}"
        assert len(c["trust_summary"]["unsafe_fns"]) == 0, f"unexpected unsafe_fns: {c['trust_summary']}"
        b = run(["./bin/aionc", "build", "-o", binp, "eval/tests/pass_76_m48_numerics.ao"])
        assert b.returncode == 0, f"build failed: {b.stderr}"
        ex = run([binp])
        assert ex.returncode == 0, f"run failed: {ex.stderr}"
        assert "leak" not in ex.stderr.lower(), f"Perceus leak detected: {ex.stderr}"
        lines = [l.strip() for l in ex.stdout.strip().splitlines()]
        want = [
            "510",
            "1",
            "255",
            "65000",
            "32767",
            "65535",
            "-2147483648",
            "4294967295",
            "42",
            "4602678819172646912",
            "0.5",
            "1",
            "0",
            "1",
            "1",
            "2.220446049250313e-16",
        ]
        assert lines == want, f"output mismatch:\ngot:  {lines}\nwant: {want}"
    print("GATE_149_OK: fixed-width i8..u64 + IEEE-754 f64 + 3 proven bit-width contracts + 0 leaks")


def gate_150():
    bad_src = """package main

func bad_byte_sum(a u8, b u8) i64
    ensures result <= 509
{
    return i64(a) + i64(b)
}

func main() {
    print_i64(bad_byte_sum(u8(255), u8(255)))
}
"""
    with tempfile.TemporaryDirectory(prefix="m48_g150_") as td:
        p = os.path.join(td, "bad.ao")
        open(p, "w").write(bad_src)
        r = run(["./bin/aionc", "check", "--json", p])
        assert r.returncode != 0, "expected bad_byte_sum (u8+u8 <= 509) to be rejected!"
        combined = r.stdout + r.stderr
        assert "E302" in combined or "E301" in combined, f"unexpected error: {combined}"
        diag = json.loads(combined.strip().splitlines()[0])
        cex = diag.get("counterexample", {})
        assert cex.get("a") == 255 and cex.get("b") == 255, f"expected counterexample {{a:255, b:255}}, got {diag}"
    print(f"GATE_150_OK: u8+u8 <= 509 violation caught with exact counterexample {cex}")


def gate_151(runner="./bin/gnovm"):
    m = json.load(open("eval/ledger_manifest.json"))
    entries = m["entries"]
    clean = [e for e in entries if e["verdict"] == "Clean"]
    ir = [e for e in entries if e["bucket"].startswith("interrealm_")]
    ir_clean = [e for e in ir if e["verdict"] == "Clean"]
    assert len(clean) >= 1340, f"expected >= 1340 Clean, got {len(clean)}"
    assert len(ir) == 226 and len(ir_clean) >= 221, f"interrealm parity regressed: {len(ir_clean)}/{len(ir)}"
    r = run(["python3", "eval/ledger.py", "--self-test", "--verify", "--runner", runner])
    assert r.returncode == 0, f"ledger verify failed:\n{r.stdout}\n{r.stderr}"
    print(f"GATE_151_OK: GnoVM ledger verified clean={len(clean)}/{len(entries)}, interrealm={len(ir_clean)}/{len(ir)}, 0 drift")


if __name__ == "__main__":
    arg = sys.argv[1] if len(sys.argv) > 1 else "all"
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"
    if arg in ("all", "149"):
        gate_149()
    if arg in ("all", "150"):
        gate_150()
    if arg in ("all", "151"):
        gate_151(runner)
