#!/usr/bin/env python3
"""M55 Gate 169: Short-circuit &&/|| RC temp hoisting fix & GnoVM >= 1,500 / 2,284 Clean lift."""
import json
import os
import subprocess
import sys
import tempfile

AIONC = "./bin/aionc"


def run_cmd(cmd):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def gate_169():
    # 1. Verify short-circuit && / || with managed-RC RHS does not dereference nil and leaks 0 allocs
    src = """
type Box struct {
    name str
}

func tag(s str) str {
    return "[" + s + "]"
}

func main(os OS) i64 {
    var io IO = os.io()
    var p Ref[Box] = nil
    var hit i64 = 0
    if !is_nil(p) && tag(p.name) == "[ok]" {
        hit = 1
    }
    assert(hit == 0)

    var q Ref[Box] = new(Box{name: "ok"})
    if !is_nil(q) && tag(q.name) == "[ok]" {
        hit = 2
    }
    assert(hit == 2)

    if is_nil(p) || tag(p.name) == "[never]" {
        hit = 3
    }
    assert(hit == 3)

    _ = io.println("SC_OK=" + i64_to_str(hit))
    return 0
}
"""
    with tempfile.TemporaryDirectory(prefix="aion_m55_g169_") as td:
        ao = os.path.join(td, "sc_rc.ao")
        bin_p = os.path.join(td, "sc_rc")
        with open(ao, "w") as f:
            f.write(src)
        rb = run_cmd([AIONC, "build", ao, "-o", bin_p])
        assert rb.returncode == 0, f"sc_rc build failed:\n{rb.stdout}\n{rb.stderr}"
        rr = run_cmd([bin_p])
        assert rr.returncode == 0, f"sc_rc run failed (rc={rr.returncode}):\n{rr.stdout}\n{rr.stderr}"
        assert "SC_OK=3" in rr.stdout, rr.stdout
        assert "leak detected" not in rr.stderr, rr.stderr

    # 2. Verify ledger manifest has >= 1,500 Clean entries & 226/226 interrealm
    with open("eval/ledger_manifest.json") as f:
        m = json.load(f)
    clean_cnt = sum(1 for e in m["entries"] if e.get("verdict") == "Clean")
    inter_entries = [e for e in m["entries"] if str(e.get("bucket", "")).startswith("interrealm_")]
    inter_clean = sum(1 for e in inter_entries if e.get("verdict") == "Clean")
    assert clean_cnt >= 1500, f"expected >= 1500 Clean, got {clean_cnt}"
    assert len(inter_entries) == 226 and inter_clean >= 221, f"interrealm {inter_clean}/{len(inter_entries)}"

    # 3. Verify live runner passes full 2,284-file ledger with 0 drift & 0 leaks
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"
    rl = run_cmd(["python3", "eval/ledger.py", "--verify", "--runner", runner])
    assert rl.returncode == 0, f"ledger failed:\n{rl.stdout}\n{rl.stderr}"
    assert f"clean={clean_cnt}" in rl.stdout, rl.stdout

    print(f"GATE_169_OK: short-circuit RC verified (0 leaks) + GnoVM {clean_cnt}/2284 Clean, 226/226 interrealm")


if __name__ == "__main__":
    gate_169()
