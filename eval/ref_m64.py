#!/usr/bin/env python3
"""M64 Gate 178: Static/Deploy-Gate Parity, Go-Spec Shift/Const/Alias/Ambiguity Checks & GnoBC Runtime Parity (>= 3,320/4,480 strict Clean, 0 leaks)."""
import json
import os
import subprocess
import sys
import tempfile


def run_cmd(cmd, timeout=5):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=timeout)


def gate_178():
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"
    cert_path = sys.argv[3] if len(sys.argv) > 3 else "bin/.certs/gnovm.cert.json"

    # 1. Verify packages/gnovm cert stays 100% proven under caps strict with 0 unsafe fns
    assert os.path.exists(cert_path), f"Missing {cert_path}"
    cert = json.load(open(cert_path))
    assert cert["status"] == "proven", f"gnovm cert not proven: {cert['status']}"
    assert cert["trust_summary"]["unsafe_fns"] == [], f"unsafe fns: {cert['trust_summary']['unsafe_fns']}"

    # 2. Constant conversion overflows, typed shift overflow, untyped shift contexts (reject bad, accept valid!)
    for rel, mode, want in (
        ("convert6.gno", "--check-only", "constant -1 overflows uint"),
        ("convert6.gno", "run", "constant -1 overflows UintKind"),
        ("convert9.gno", "--check-only", "constant 18446744073709551615 overflows int"),
        ("convert9.gno", "run", "constant 18446744073709551615 overflows IntKind"),
        ("convert7a.gno", "--check-only", "cannot convert a"),
        ("overflow10.gno", "run", "constant overflows"),
        ("types/shift_deep2.gno", "run", "operator << not defined on: Float64Kind"),
        ("types/shift_d40.gno", "run", "operator << not defined on: Float32Kind"),
        ("types/shift_f3.gno", "run", "operator << not defined on: BigdecKind"),
        ("types/eql_0a2.gno", "run", "invalid operation: (mismatched types main.Error1 and main.Error2)"),
        ("types/cmp_iface_5.gno", "run", "invalid operation: (mismatched types int64 and .uverse.error)"),
        ("types/bigdec2.gno", "run", "cannot convert untyped bigdec to integer -- 1.2 not an exact integer"),
        ("types/assign_index_b.gno", "run", "want bool type got int"),
    ):
        fp = os.path.join("packages/gnovm/tests/files", rel)
        cmd = [runner, "--check-only", fp] if mode == "--check-only" else [runner, fp]
        p = run_cmd(cmd, timeout=3)
        assert "leak detected" not in p.stderr, f"Leak on {rel}: {p.stderr}"
        assert p.returncode != 0 and want in p.stdout, (rel, mode, p.returncode, p.stdout)

    p_f4 = run_cmd([runner, "packages/gnovm/tests/files/types/shift_f4.gno"], timeout=3)
    assert "leak detected" not in p_f4.stderr
    assert p_f4.returncode == 0 and p_f4.stdout.strip() == "8589934593", (p_f4.returncode, p_f4.stdout)

    # 3. Function-type / interface `cur` & builtin shadowing, blank `_` type, range LHS, alias cycles, ambiguity, map-elem ptr method
    for rel, mode, want in (
        ("zrealm_cur_decl_functype.gno", "--check-only", "contextual keyword"),
        ("shadow_builtin_functype.gno", "--check-only", "builtin identifiers cannot be shadowed: len"),
        ("blankidentifier2.gno", "--check-only", "cannot use _ as value or type"),
        ("assign43.gno", "--check-only", "cannot assign to f"),
        ("const42.gno", "--check-only", "missing init expr for t"),
        ("addressable_13a_err.gno", "run", "cannot call pointer method Inc on main.T"),
        ("recursive9a.gno", "run", "invalid recursive type: Int -> Int"),
        ("method41.gno", "run", "ambiguous selector Foo in main.C"),
        ("zrealm_fv_new_anon.gno", "--check-only", "cannot hold a value of gno.land/r/tests/vm/fvx.T outside its realm"),
        ("zrealm_fv_conv.gno", "--check-only", "cannot hold a value of gno.land/r/tests/vm/fvx.T outside its realm"),
        ("zrealm_fv_res_arr.gno", "--check-only", "cannot hold a value of gno.land/r/tests/vm/fvx.T outside its realm"),
        ("zrealm_fv_forge_ro.gno", "run", "illegal conversion to external realm type"),
    ):
        fp = os.path.join("packages/gnovm/tests/files", rel)
        cmd = [runner, "--check-only", fp] if mode == "--check-only" else [runner, fp]
        p = run_cmd(cmd, timeout=3)
        assert "leak detected" not in p.stderr, f"Leak on {rel}: {p.stderr}"
        assert p.returncode != 0 and want in p.stdout, (rel, mode, p.returncode, p.stdout)

    # 4. Go corpus static parity: bug117 (defined ptr method), issue24755 (non-const iface), issue31412b (typed consts), issue33308 ([]byte(int)), issue11790 (field on defined ptr allowed!)
    for rel, want in (
        ("fixedbugs/bug117.go", "undefined"),
        ("fixedbugs/issue24755.go", "is not constant"),
        ("fixedbugs/issue31412b.go", "mismatched types"),
        ("fixedbugs/issue33308.go", "cannot convert"),
    ):
        fp = os.path.join("packages/gnovm/tests/gocorpus", rel)
        p = run_cmd([runner, "--check-only", fp], timeout=3)
        assert "leak detected" not in p.stderr
        assert p.returncode != 0 and want in p.stdout, (rel, p.returncode, p.stdout)

    p_11790 = run_cmd([runner, "--check-only", "packages/gnovm/tests/gocorpus/fixedbugs/issue11790.go"], timeout=3)
    assert "leak detected" not in p_11790.stderr
    assert p_11790.returncode == 0, (p_11790.returncode, p_11790.stdout)

    # 5. GnoBC runtime parity: (*[3]int)(nil) & nil *NamedArray len, defer f(g()), named stdlib func conversion
    for rel, want_out in (
        ("conv_nil_ptr_array.gno", "true true\n32 3"),
        ("defer_multivalue_call.gno", "main\nff: 7\nclosure\nf3: 1 2 3"),
        ("convert1.gno", "7"),
    ):
        fp = os.path.join("packages/gnovm/tests/files", rel)
        p = run_cmd([runner, fp], timeout=3)
        assert "leak detected" not in p.stderr, f"Leak on {rel}: {p.stderr}"
        assert p.returncode == 0 and p.stdout.strip() == want_out, (rel, p.returncode, p.stdout)

    # 6. Verify strict 4,480-file ledger manifest reflects M64 gains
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
    run_ents = [e for e in entries if e["bucket"] == "gocorpus_6344_run"]
    run_clean = sum(1 for e in run_ents if e["verdict"] == "Clean")
    types_clean = sum(1 for e in entries if e["bucket"] == "gnovm_types" and e["verdict"] == "Clean")
    zr_clean = sum(1 for e in entries if e["bucket"] == "zrealm_general" and e["verdict"] == "Clean")

    assert clean_cnt >= 3320, f"M64 strict Clean count regressed below 3320: {clean_cnt}/4480"
    assert len(inter_ents) == 226 and inter_clean == 226, f"Interrealm must stay 226/226: {inter_clean}/{len(inter_ents)}"
    assert len(comp_ents) == 363 and comp_clean == 363, f"Compile must stay 363/363: {comp_clean}/{len(comp_ents)}"
    assert run_clean >= 402, f"gocorpus_6344_run must stay >= 402/427: {run_clean}/{len(run_ents)}"
    assert types_clean >= 318, f"gnovm_types must stay >= 318/483: {types_clean}"
    assert zr_clean >= 413, f"zrealm_general must stay >= 413/609: {zr_clean}"

    print(
        f"PASS: Gate 178 (M64 Static/Deploy-Gate & Runtime Parity: "
        f"{clean_cnt}/4480 strict Clean, 226/226 interrealm, 363/363 compile, "
        f"{run_clean}/{len(run_ents)} run, {types_clean}/483 types, {zr_clean}/609 zrealm, 0 leaks)"
    )


if __name__ == "__main__":
    gate_178()
