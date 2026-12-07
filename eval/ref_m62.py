#!/usr/bin/env python3
"""M62 Gate 176: Go/Gno Static Type Checker (#6344 + go/types + Gno deploy gate) + Pre-Execution Gate (>= 3,085/4,480 strict Clean, 0 leaks)."""
import json
import os
import subprocess
import sys
import tempfile


def run_cmd(cmd):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def run_gno(runner, src, suffix=".gno", extra_args=None):
    with tempfile.NamedTemporaryFile(suffix=suffix, mode="w", delete=False) as tf:
        tf.write(src)
        path = tf.name
    try:
        cmd = [runner] + (extra_args or []) + [path]
        p = run_cmd(cmd)
        assert "leak detected" not in p.stderr, f"Perceus leak detected:\n{p.stderr}"
        return p
    finally:
        if os.path.exists(path):
            os.unlink(path)


def gate_176():
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"
    cert_path = sys.argv[3] if len(sys.argv) > 3 else "bin/.certs/gnovm.cert.json"

    # 1. Verify packages/gnovm cert stays 100% proven under caps strict
    assert os.path.exists(cert_path), f"Missing {cert_path}"
    cert = json.load(open(cert_path))
    assert cert["status"] == "proven", f"gnovm cert not proven: {cert['status']}"
    assert cert["trust_summary"]["unsafe_fns"] == [], f"unsafe fns: {cert['trust_summary']['unsafe_fns']}"

    # 2. Gno `cur` contextual keyword, `cur` rebind, `&cur`, and builtin shadowing (`.gno` only)
    p_cur_var = run_gno(runner, "package main\nfunc main() { cur := 1; println(cur) }\n", ".gno", ["--check-only"])
    assert p_cur_var.returncode != 0 and "contextual keyword" in p_cur_var.stdout, p_cur_var.stdout

    p_cur_rebind = run_gno(
        runner,
        "// PKGPATH: gno.land/r/demo/t\npackage t\nfunc main(cur realm) { cur = cur.Previous() }\n",
        ".gno",
    )
    assert p_cur_rebind.returncode != 0 and "cannot reassign the crossing `cur` parameter" in p_cur_rebind.stdout, p_cur_rebind.stdout

    p_cur_addr = run_gno(
        runner,
        "// PKGPATH: gno.land/r/demo/t\npackage t\nfunc main(cur realm) { _ = &cur }\n",
        ".gno",
    )
    assert p_cur_addr.returncode != 0 and "cannot take the address of a realm-typed `cur`" in p_cur_addr.stdout, p_cur_addr.stdout

    p_shad = run_gno(runner, "package main\nfunc main() { len := 1; println(len) }\n", ".gno", ["--check-only"])
    assert p_shad.returncode != 0 and "builtin identifiers cannot be shadowed: len" in p_shad.stdout, p_shad.stdout

    # Go `.go` files may still use `cur` / `len` as normal locals
    p_go_ok = run_gno(runner, "package main\nfunc main() { cur := 1; println(cur) }\n", ".go", ["--check-only"])
    assert p_go_ok.returncode == 0, p_go_ok.stdout

    # 3. Go-spec untyped shift context: float32(1<<x+2) & 1.0<<x rejected; float32(1<<x+int(1)) & var m int = 1.0<<s accepted!
    p_sh_bad1 = run_gno(runner, "package main\nfunc main() { x := 2; r := float32(1<<x + 2); println(r) }\n")
    assert p_sh_bad1.returncode != 0 and "shifted operand" in p_sh_bad1.stdout, p_sh_bad1.stdout

    p_sh_bad2 = run_gno(runner, "package main\nfunc main() { x := 2; y := 1.0 << x; println(y) }\n")
    assert p_sh_bad2.returncode != 0 and "shifted operand" in p_sh_bad2.stdout, p_sh_bad2.stdout

    p_sh_ok1 = run_gno(runner, "package main\nfunc main() { x := 2; r := float32(1<<x + int(1)); println(int(r)) }\n")
    assert p_sh_ok1.returncode == 0 and p_sh_ok1.stdout.strip() == "5", (p_sh_ok1.returncode, p_sh_ok1.stdout)

    p_sh_ok2 = run_gno(runner, "package main\nfunc main() { var s uint = 3; var m int = 1.0 << s; println(m) }\n")
    assert p_sh_ok2.returncode == 0 and p_sh_ok2.stdout.strip() == "8", (p_sh_ok2.returncode, p_sh_ok2.stdout)

    # 4. Interface operator rejection, pointer-receiver on unaddressable value, u64 overflow, local recursive type
    p_if_op = run_gno(runner, "package main\nfunc main() { var a, b any = 1, 2; println(a > b) }\n")
    assert p_if_op.returncode != 0 and "InterfaceKind" in p_if_op.stdout, p_if_op.stdout

    p_pm = run_gno(runner, "package main\ntype T struct{ n int }\nfunc (t *T) Inc() { t.n++ }\nfunc main() { T{}.Inc() }\n")
    assert p_pm.returncode != 0 and "cannot call pointer method Inc on T" in p_pm.stdout, p_pm.stdout

    p_u64_ok = run_gno(runner, "package main\nfunc main() { var u uint64 = (1<<64) - 1; println(u == 18446744073709551615) }\n")
    assert p_u64_ok.returncode == 0 and p_u64_ok.stdout.strip() == "true", (p_u64_ok.returncode, p_u64_ok.stdout)

    p_u64_bad = run_gno(runner, "package main\nfunc main() { var i int64; if i == (1<<64)-1 { println(i) } }\n", ".go", ["--check-only"])
    assert p_u64_bad.returncode != 0 and "overflows int64" in p_u64_bad.stdout, p_u64_bad.stdout

    p_rec = run_gno(runner, "package main\nfunc main() { type S struct { S }; var s S; _ = s }\n")
    assert p_rec.returncode != 0 and "invalid recursive type" in p_rec.stdout, p_rec.stdout

    # 5. Verify strict 4,480-file ledger manifest reflects M62 gains (>= 3,085 Clean, 226/226 interrealm, 363/363 compile)
    manifest_path = "eval/ledger_manifest.json"
    assert os.path.exists(manifest_path), f"Missing {manifest_path}"
    man = json.load(open(manifest_path))
    entries = man["entries"]
    assert len(entries) == 4480, f"Expected 4480 entries, got {len(entries)}"
    clean_cnt = sum(1 for e in entries if e["verdict"] == "Clean")
    inter_ents = [e for e in entries if e["bucket"].startswith("interrealm_")]
    inter_clean = sum(1 for e in inter_ents if e["verdict"] == "Clean")
    comp_ents = [e for e in entries if e["bucket"] == "gocorpus_6344_compile"]
    comp_clean = sum(1 for e in comp_ents if e["verdict"] == "Clean")
    assert clean_cnt >= 3085, f"M62 strict Clean count regressed below 3085: {clean_cnt}/4480"
    assert len(inter_ents) == 226 and inter_clean == 226, f"Interrealm must stay 226/226: {inter_clean}/{len(inter_ents)}"
    assert len(comp_ents) == 363 and comp_clean == 363, f"Compile must stay 363/363: {comp_clean}/{len(comp_ents)}"

    print(
        f"PASS: Gate 176 (M62 Go/Gno Static Type Checker + Pre-Execution Gate: "
        f"{clean_cnt}/4480 strict Clean, 226/226 interrealm, 363/363 compile, 0 leaks)"
    )


if __name__ == "__main__":
    gate_176()
