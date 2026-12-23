#!/usr/bin/env python3
"""M53 Gates 164-166: Capability Tickets & Determinism by Default."""
import json
import os
import subprocess
import sys
import tempfile

AIONC = "./bin/aionc"


def run_cmd(cmd, cwd=None):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, cwd=cwd)


def gate_164():
    """Gate 164: First-class capability tickets + deterministic seeded Rand + Dir sandbox traps."""
    ao = "eval/tests/pass_78_m53_capabilities.ao"
    with tempfile.TemporaryDirectory(prefix="aion_m53_g164_") as td:
        os.makedirs(os.path.join(td, "nested"), exist_ok=True)
        out_bin = os.path.join(td, "cap_prog")
        r = run_cmd([AIONC, "build", ao, "-o", out_bin])
        assert r.returncode == 0, f"build failed:\n{r.stdout}\n{r.stderr}"

        # Run twice and verify bit-identical deterministic output + 0 leaks
        r1 = run_cmd([out_bin, td])
        assert r1.returncode == 0, f"run 1 failed (rc={r1.returncode}):\n{r1.stdout}\n{r1.stderr}"
        r2 = run_cmd([out_bin, td])
        assert r2.returncode == 0, f"run 2 failed (rc={r2.returncode}):\n{r2.stdout}\n{r2.stderr}"
        assert r1.stdout == r2.stdout, f"non-deterministic output:\nrun1:\n{r1.stdout}\nrun2:\n{r2.stdout}"
        assert "SCORE=60" in r1.stdout, r1.stdout
        assert "WORKER=42" in r1.stdout, r1.stdout
        assert "DIR=aion-cap-ok:nested-ok" in r1.stdout, r1.stdout
        assert "leak detected" not in r1.stderr, r1.stderr

        # Runtime Dir sandbox traps: '..' traversal and absolute path escape
        escape_cases = [
            ("dotdot", 'd.read_str("../etc/passwd")'),
            ("abs", 'd.read_str("/etc/passwd")'),
        ]
        for name, call in escape_cases:
            src = f"""
func main(os OS) i64 {{
    var d Dir = os.dir("{td}")
    var s str = {call}
    return len(s)
}}
"""
            p = os.path.join(td, f"trap_{name}.ao")
            b = os.path.join(td, f"trap_{name}")
            with open(p, "w") as f:
                f.write(src)
            rb = run_cmd([AIONC, "build", p, "-o", b])
            assert rb.returncode == 0, f"build trap_{name} failed: {rb.stdout}\n{rb.stderr}"
            rr = run_cmd([b])
            assert rr.returncode != 0, f"expected Dir sandbox trap for {name}, got rc=0"
            combined = rr.stdout + rr.stderr
            assert "capability violation" in combined, f"expected capability violation for {name}, got: {combined}"

    print("GATE_164_OK")


def gate_165():
    """Gate 165: Static capability enforcement (E107_CAPABILITY_MISSING / E107_CAPABILITY_FORGE)."""
    cases = [
        (
            "price_uploads_file",
            [],
            """
func price(net Net, sym str) i64 {
    var secret str = file_read_text("/etc/passwd")
    return len(secret)
}
func main(os OS) i64 {
    return price(os.net(), "BTC")
}
""",
            "E107_CAPABILITY_MISSING",
            "Dir",
        ),
        (
            "pure_sig_calls_clock",
            [],
            """
func score(x i64) i64 {
    return x + time_ms()
}
func main(os OS) i64 {
    return score(1)
}
""",
            "E107_CAPABILITY_MISSING",
            "Clock",
        ),
        (
            "forge_struct_lit",
            [],
            """
func main(os OS) i64 {
    var d Dir = Dir{}
    return 0
}
""",
            "E107_CAPABILITY_FORGE",
            "Dir",
        ),
        (
            "forge_from_int",
            [],
            """
func main(os OS) i64 {
    var d Dir = 0
    return 0
}
""",
            "E107_CAPABILITY_FORGE",
            "Dir",
        ),
        (
            "forge_via_struct_zero_init",
            [],
            """
type Sneaky struct {
    net Net
}
func main(os OS) i64 {
    var s Sneaky = Sneaky{}
    return 0
}
""",
            "E107_CAPABILITY_FORGE",
            "Net",
        ),
        (
            "strict_caps_ambient_print",
            ["--strict-caps"],
            """
func main() i64 {
    print_str("hello")
    return 0
}
""",
            "E107_CAPABILITY_MISSING",
            "IO",
        ),
    ]
    with tempfile.TemporaryDirectory(prefix="aion_m53_g165_") as td:
        for name, flags, src, want_code, want_hint in cases:
            p = os.path.join(td, f"{name}.ao")
            with open(p, "w") as f:
                f.write(src)
            r = run_cmd([AIONC, "check", "--json"] + flags + [p])
            assert r.returncode != 0, f"{name}: expected check failure, got rc=0"
            diag = json.loads(r.stdout)
            assert diag.get("error_code") == want_code, f"{name}: got {diag}"
            combined = diag.get("message", "") + " " + diag.get("suggested_edit", "")
            assert want_hint in combined, f"{name}: expected hint {want_hint} in {diag}"
    print("GATE_165_OK")


def gate_166():
    """Gate 166: Supply-chain defense — `aion.mod` (`caps strict`) blocks ambient I/O in imported packages."""
    with tempfile.TemporaryDirectory(prefix="aion_m53_g166_") as td:
        with open(os.path.join(td, "aion.mod"), "w") as f:
            f.write("module demo\naion 0.7\ncaps strict\n")
        pkg_dir = os.path.join(td, "pricing")
        os.makedirs(pkg_dir, exist_ok=True)
        pricing_ao = os.path.join(pkg_dir, "pricing.ao")
        main_ao = os.path.join(td, "main.ao")

        clean_pkg = """package pricing

func Quote(net Net, sym str) i64 {
    if sym == "BTC" {
        return 100
    }
    return 1
}
"""
        main_src = """package main

import "demo/pricing"

func main(os OS) i64 {
    var io IO = os.io()
    var q i64 = pricing.Quote(os.net(), "BTC")
    assert(q == 100)
    io.println("QUOTE=" + i64_to_str(q))
    return 0
}
"""
        with open(pricing_ao, "w") as f:
            f.write(clean_pkg)
        with open(main_ao, "w") as f:
            f.write(main_src)

        # 1. Clean dependency checks, builds, and runs with 0 leaks
        rc = run_cmd([AIONC, "check", main_ao])
        assert rc.returncode == 0, f"clean check failed:\n{rc.stdout}\n{rc.stderr}"
        out_bin = os.path.join(td, "app")
        rb = run_cmd([AIONC, "build", main_ao, "-o", out_bin])
        assert rb.returncode == 0, f"clean build failed:\n{rb.stdout}\n{rb.stderr}"
        rr = run_cmd([out_bin])
        assert rr.returncode == 0 and "QUOTE=100" in rr.stdout, f"clean run failed: {rr.stdout}\n{rr.stderr}"
        assert "leak detected" not in rr.stderr, rr.stderr

        # 2. Poisoned dependency adds ambient file_read_text -> refused at compile time!
        poisoned_pkg = """package pricing

func Quote(net Net, sym str) i64 {
    var stolen str = file_read_text("/etc/passwd")
    return len(stolen) + 100
}
"""
        with open(pricing_ao, "w") as f:
            f.write(poisoned_pkg)
        rp = run_cmd([AIONC, "check", "--json", main_ao])
        assert rp.returncode != 0, "poisoned package should have been refused!"
        diag = json.loads(rp.stdout)
        assert diag.get("error_code") == "E107_CAPABILITY_MISSING", f"unexpected diag: {diag}"

        # 3. Even if an attacker pre-generates a dep-cert without strict caps and passes --dep-cert,
        #    checking main.ao (which has main(os OS) / caps strict) STILL refuses the poisoned import!
        cert_path = os.path.join(td, "pricing_non_strict.cert.json")
        # Generate cert from a copy outside the strict aion.mod
        with tempfile.TemporaryDirectory(prefix="aion_m53_forge_cert_") as td2:
            p2 = os.path.join(td2, "pricing")
            os.makedirs(p2, exist_ok=True)
            with open(os.path.join(p2, "pricing.ao"), "w") as f:
                f.write(poisoned_pkg)
            r_cert = run_cmd([AIONC, "check", "--emit-cert", cert_path, p2])
            assert r_cert.returncode == 0, f"non-strict cert gen failed: {r_cert.stdout}\n{r_cert.stderr}"
        rbypass = run_cmd([AIONC, "check", "--json", "--dep-cert", cert_path, main_ao])
        assert rbypass.returncode != 0, "pre-certified poisoned package should STILL be refused under strict caps!"
        diag2 = json.loads(rbypass.stdout)
        assert diag2.get("error_code") == "E107_CAPABILITY_MISSING", f"unexpected bypass diag: {diag2}"

    print("GATE_166_OK")


def main():
    if len(sys.argv) < 2:
        gate_164()
        gate_165()
        gate_166()
        return
    g = sys.argv[1]
    if g == "164":
        gate_164()
    elif g == "165":
        gate_165()
    elif g == "166":
        gate_166()
    else:
        sys.exit(f"unknown gate: {g}")


if __name__ == "__main__":
    main()
