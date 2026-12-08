#!/usr/bin/env python3
"""M65 Gate 179: Full Elided-Literal/Map-Key/Init-Order/Interrealm-S3u/Time/Comparability & Static Parity (>= 3,456/4,480 strict Clean, 0 leaks)."""
import json
import os
import subprocess
import sys


def run_cmd(cmd, timeout=5):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=timeout)


def gate_179():
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"
    cert_path = sys.argv[3] if len(sys.argv) > 3 else "bin/.certs/gnovm.cert.json"

    # 1. Verify packages/gnovm cert stays 100% proven under caps strict with 0 unsafe fns
    assert os.path.exists(cert_path), f"Missing {cert_path}"
    cert = json.load(open(cert_path))
    assert cert["status"] == "proven", f"gnovm cert not proven: {cert['status']}"
    assert cert["trust_summary"]["unsafe_fns"] == [], f"unsafe fns: {cert['trust_summary']['unsafe_fns']}"

    # 2. Runtime parity: elided map literals, unnamed->named stamping, nil-ptr methods, NaN map keys,
    #    method/closure/alias init-order, blank struct fields, pointer_eq, zregexp, time, recover slice bounds, fun19b
    for rel, want_out in (
        ("for3.gno", "[hellobar hellofoo worldmachin worldtruc]"),
        ("map10.gno", "[hellobar hellofoo worldmachin worldtruc]"),
        ("map11.gno", "[hellobar hellofoo worldmachin worldtruc]"),
        ("map12.gno", "[hellobar worldmachin]"),
        ("assign_unnamed_type/method/declaredType3c_filetest.gno", "true"),
        ("assign_unnamed_type/method/declaredType5_filetest.gno", "5"),
        ("zavltree.gno", "false 1"),
        ("var_initorder10.gno", "42"),
        ("var_initorder11.gno", "42"),
        ("var_initorder14.gno", "42"),
        ("zrealm_s3u_rv2_6.gno", "owner: stamped\nowner: stamped"),
        ("zrealm_s3u_rv2_7.gno", "owner: stamped"),
        ("zrealm_s3u_rv2_8.gno", "owner: stamped"),
        ("types/cmp_struct_h.gno", "true\nfalse\ntrue"),
        ("types/cmp_uncomp_iface_array_map.gno", "recover: runtime error: comparing uncomparable type [1]map[int]int"),
        ("types/cmp_uncomp_iface_zerolen_array.gno", "recover: runtime error: comparing uncomparable type [0]map[int]int"),
        ("recover13.gno", "recover: runtime error: invalid slice index -1 (index must be non-negative)"),
        ("recover23.gno", "recover: runtime error: invalid slice index 5 > 3"),
        ("fun19b.gno", "[] bar"),
        ("time1.gno", "2009-11-10 23:04:05 +0000 UTC 4"),
        ("time2.gno", "23 4 5"),
        ("time3.gno", "23 4 5"),
        ("time6.gno", "1985-04-12 23:20:50.52 +0000 UTC"),
        ("time9.gno", "300"),
        ("time12.gno", "24"),
        ("time13.gno", "23 4 5"),
        ("time16.gno", "false"),
    ):
        fp = os.path.join("packages/gnovm/tests/files", rel)
        p = run_cmd([runner, fp], timeout=5)
        assert "leak detected" not in p.stderr, f"Leak on {rel}: {p.stderr}"
        assert p.returncode == 0 and p.stdout.strip() == want_out, (rel, p.returncode, p.stdout, p.stderr)

    # 3. Interrealm security (S3u round-2, cur escape/shadow, bytes.Reader import-tree), cyclic iface fatal panic, static checks
    for rel, mode, want in (
        ("zrealm_s3u_rv2_1.gno", "run", "an object written by read-only code would be stored"),
        ("zrealm_s3u_rv2_3.gno", "run", "an object written by read-only code would be stored"),
        ("zrealm_s3u_rv2_4.gno", "run", "an object written by read-only code would be stored"),
        ("zrealm_s3u_rv2_9.gno", "run", "an object written by read-only code would be stored"),
        ("zrealm_cur_escape_lit.gno", "run", "a function literal's result cannot hold a realm value"),
        ("zrealm_cur_shadow_call.gno", "run", "only the `cur` argument of a containing crossing function maybe passed by cross-call"),
        ("zrealm_import_mv.gno", "run", "cannot copy to readonly tainted slice"),
        ("zrealm_import_closure_root.gno", "run", "cannot copy to readonly tainted slice"),
        ("alloc_31_range_convert_map.gno", "run", "allocation limit exceeded"),
        ("method_iface_cyclic.gno", "run", "cyclic embedded interface in method-value dispatch"),
        ("method_iface_cyclic_3.gno", "run", "cyclic embedded interface in method-value dispatch"),
        ("float11.gno", "--check-only", "to type float32"),
        ("float12.gno", "--check-only", "cannot convert big to type float32"),
        ("float16.gno", "--check-only", "to type float32"),
        ("if2.gno", "--check-only", "non-boolean condition in if statement"),
        ("invalid_labels0.gno", "--check-only", "invalid break label FirstLoop"),
        ("invalid_labels2.gno", "--check-only", "invalid continue label FirstLoop"),
        ("defer_len.gno", "run", "defer discards result of len"),
        ("switch44.gno", "run", "cannot fallthrough final case in switch"),
        ("maplit.gno", "run", "duplicate key"),
        ("blankidentifier6.gno", "--check-only", "cannot use _ as value or type"),
        ("persist_native.gno", "run", "println (built-in) must be called"),
        ("redeclaration3.gno", "run", "foo redeclared in this block"),
        ("types/shift_f2.gno", "run", "operator << not defined on: Float64Kind"),
        ("types/shift_f3a.gno", "run", "operator << not defined on: Float64Kind"),
        ("range9.gno", "run", "range iteration requires"),
        ("typeassert1.gno", "run", "interface conversion: interface is nil, not main.A"),
        ("types/rem_a2.gno", "run", "invalid operation: division by zero"),
    ):
        fp = os.path.join("packages/gnovm/tests/files", rel)
        cmd = [runner, "--check-only", fp] if mode == "--check-only" else [runner, fp]
        p = run_cmd(cmd, timeout=5)
        assert "leak detected" not in p.stderr, f"Leak on {rel}: {p.stderr}"
        assert p.returncode != 0 and want in p.stdout, (rel, mode, p.returncode, p.stdout)

    # 4. Go corpus runtime & errorcheck parity
    for rel in ("fixedbugs/issue51913.go", "interface/noeq.go"):
        fp = os.path.join("packages/gnovm/tests/gocorpus", rel)
        p = run_cmd([runner, fp], timeout=5)
        assert "leak detected" not in p.stderr, f"Leak on {rel}: {p.stderr}"
        assert p.returncode == 0 and p.stdout.strip() == "", (rel, p.returncode, p.stdout)

    for rel, want in (
        ("fixedbugs/bug170.go", "use of untyped nil"),
        ("fixedbugs/issue15055.go", "missing argument to conversion to *int"),
        ("fixedbugs/issue18231.go", "missing type in composite literal"),
        ("fixedbugs/issue20185.go", "cannot type switch on non-interface value"),
        ("fixedbugs/issue21934.go", "has no field or method f"),
        ("fixedbugs/issue22389.go", "f is not a type"),
        ("fixedbugs/issue26616.go", "assignment mismatch: 1 variable"),
    ):
        fp = os.path.join("packages/gnovm/tests/gocorpus", rel)
        p = run_cmd([runner, "--check-only", fp], timeout=5)
        assert "leak detected" not in p.stderr
        assert p.returncode != 0 and want in p.stdout, (rel, p.returncode, p.stdout)

    # 5. Verify strict 4,480-file ledger manifest reflects M65 gains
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

    assert clean_cnt >= 3456, f"M65 strict Clean count regressed below 3456: {clean_cnt}/4480"
    assert len(inter_ents) == 226 and inter_clean == 226, f"Interrealm must stay 226/226: {inter_clean}/{len(inter_ents)}"
    assert len(comp_ents) == 363 and comp_clean == 363, f"Compile must stay 363/363: {comp_clean}/{len(comp_ents)}"
    assert run_clean >= 404, f"gocorpus_6344_run must stay >= 404/427: {run_clean}/{len(run_ents)}"
    assert types_clean >= 338, f"gnovm_types must stay >= 338/483: {types_clean}"
    assert zr_clean >= 443, f"zrealm_general must stay >= 443/609: {zr_clean}"

    print(
        f"PASS: Gate 179 (M65 Runtime/Security/Time/Comparability & Static Parity: "
        f"{clean_cnt}/4480 strict Clean, {inter_clean}/226 interrealm, "
        f"{comp_clean}/363 compile, {run_clean}/427 run, {types_clean}/483 types, {zr_clean}/609 zrealm, 0 leaks)"
    )


if __name__ == "__main__":
    gate_179()
