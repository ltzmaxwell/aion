#!/usr/bin/env python3
"""M58 Gate 172: Additive `aionc` Upgrades (`const`/`iota`/char/zero-struct) + Honest 4,480-File Strict Ledger."""
import json
import os
import subprocess
import sys
import tempfile


def run_cmd(cmd):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def gate_172():
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"

    # 1. Step 1A: `const`, `iota`, hex/char literals, zero-defaulted struct fields under `--strict-caps` (0 leaks)
    with tempfile.TemporaryDirectory() as td:
        bin_path = os.path.join(td, "pass_58")
        p_chk = run_cmd(["./bin/aionc", "check", "--strict-caps", "eval/tests/pass_58_const_char_zero_struct.ao"])
        assert p_chk.returncode == 0, f"pass_58 check failed:\n{p_chk.stdout}\n{p_chk.stderr}"
        p_bld = run_cmd(["./bin/aionc", "build", "--strict-caps", "eval/tests/pass_58_const_char_zero_struct.ao", "-o", bin_path])
        assert p_bld.returncode == 0, f"pass_58 build failed:\n{p_bld.stdout}\n{p_bld.stderr}"
        p_run = run_cmd([bin_path])
        assert p_run.returncode == 0, f"pass_58 run failed:\n{p_run.stdout}\n{p_run.stderr}"
        assert "leak detected" not in p_run.stderr, f"Perceus leak in pass_58:\n{p_run.stderr}"
        assert p_run.stdout.strip() == "v0.10\n300 42 7\n0 77 2 3\n1 2 4\n65 10 1 0 2\n3 0 2 99 1 0", (
            f"unexpected pass_58 output: {p_run.stdout!r}"
        )

        # 2. Step 1B: Negative test — omitting a capability field in a struct literal MUST still fail E107!
        bad_cap_path = os.path.join(td, "bad_cap_struct.ao")
        with open(bad_cap_path, "w", encoding="utf-8") as f:
            f.write("""package main

type Holder struct {
    name str
    io IO
}

func main(os OS) i64 {
    h := Holder{name: "oops"}
    _ = h.io.println(h.name)
    return 0
}
""")
        p_bad = run_cmd(["./bin/aionc", "check", "--strict-caps", "--json", bad_cap_path])
        assert p_bad.returncode != 0, f"omitted capability struct field should fail!\n{p_bad.stdout}\n{p_bad.stderr}"
        assert "E107" in (p_bad.stdout + p_bad.stderr) or "capability" in (p_bad.stdout + p_bad.stderr).lower(), (
            f"expected capability error for omitted IO field:\n{p_bad.stdout}\n{p_bad.stderr}"
        )

        # 3. Step 1C: Cross-package exported `const` + `iota` import check
        pkg_dir = os.path.join(td, "opdefs")
        os.makedirs(pkg_dir)
        with open(os.path.join(pkg_dir, "ops.ao"), "w", encoding="utf-8") as f:
            f.write("""package opdefs

const (
    OpNop = iota
    OpAdd
    OpSub
    OpMask = 0xFF
)
""")
        caller_path = os.path.join(td, "use_ops.ao")
        with open(caller_path, "w", encoding="utf-8") as f:
            f.write(f"""package main

import "{pkg_dir}"

func main(os OS) i64 {{
    io := os.io()
    _ = io.println(i64_to_str(opdefs.OpNop) + " " + i64_to_str(opdefs.OpAdd) + " " + i64_to_str(opdefs.OpSub) + " " + i64_to_str(opdefs.OpMask))
    return 0
}}
""")
        caller_bin = os.path.join(td, "use_ops")
        dep_cert = os.path.join(td, "opdefs.cert.json")
        p_dc = run_cmd(["./bin/aionc", "check", "--strict-caps", "--emit-cert", dep_cert, pkg_dir])
        assert p_dc.returncode == 0, f"opdefs cert failed:\n{p_dc.stdout}\n{p_dc.stderr}"
        p_cb = run_cmd(["./bin/aionc", "build", "--strict-caps", "--dep-cert", dep_cert, caller_path, "-o", caller_bin])
        assert p_cb.returncode == 0, f"cross-pkg const build failed:\n{p_cb.stdout}\n{p_cb.stderr}"
        p_cr = run_cmd([caller_bin])
        assert p_cr.returncode == 0 and "leak detected" not in p_cr.stderr and p_cr.stdout.strip() == "0 1 2 255", (
            p_cr.returncode, p_cr.stdout, p_cr.stderr
        )

    # 4. Step 2: Honest 4,480-file strict-oracle ledger & 13/13 anti-cheating canaries
    p_st = run_cmd(["python3", "eval/ledger.py", "--self-test"])
    assert p_st.returncode == 0 and "CANARIES_OK count=13" in p_st.stdout, (p_st.returncode, p_st.stdout, p_st.stderr)

    manifest = json.load(open("eval/ledger_manifest.json"))
    assert manifest.get("schema") == "aion-conformance-ledger-v2-strict", manifest.get("schema")
    oracles = set(manifest.get("strict_oracles", []))
    for req in ["Output", "Error(multiline)", "TypeCheckError", "Realm", "Gas", "Stacktrace"]:
        assert req in oracles, f"missing strict oracle {req}: {oracles}"

    entries = manifest["entries"]
    assert len(entries) >= 4480, f"expected >= 4480 full-denominator entries, got {len(entries)}"
    clean_tot = sum(1 for e in entries if e["verdict"].startswith("Clean"))
    assert clean_tot >= 2708, f"expected >= 2708 strict Clean, got {clean_tot}"
    zrealm_tot = sum(1 for e in entries if e.get("bucket") == "zrealm_general")
    gas_tot = sum(1 for e in entries if e.get("bucket") == "gnovm_gas")
    storage_tot = sum(1 for e in entries if e.get("bucket") == "gnovm_storage")
    assert zrealm_tot >= 609, f"expected >= 609 zrealm_general entries, got {zrealm_tot}"
    assert gas_tot >= 48, f"expected >= 48 gnovm_gas entries, got {gas_tot}"
    assert storage_tot >= 12, f"expected >= 12 gnovm_storage entries, got {storage_tot}"

    # Verify runner flags `--print-gas` and `--print-realm` work cleanly with 0 leaks
    with tempfile.NamedTemporaryFile(suffix=".gno", mode="w", delete=False) as tf:
        tf.write('package main\nfunc main() { println("hi") }\n')
        gno_path = tf.name
    try:
        p_g = run_cmd([runner, "--print-gas", "--print-realm", gno_path])
        assert p_g.returncode == 0 and "leak detected" not in p_g.stderr, (p_g.returncode, p_g.stdout, p_g.stderr)
        assert "AION_GNOVM_GAS=" in p_g.stdout and "AION_GNOVM_REALM_BEGIN" in p_g.stdout, p_g.stdout
    finally:
        if os.path.exists(gno_path):
            os.unlink(gno_path)

    print(f"GATE_172_OK total={len(entries)} clean={clean_tot} zrealm={zrealm_tot} gas={gas_tot} storage={storage_tot}")


if __name__ == "__main__":
    gate_172()
