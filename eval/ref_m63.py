#!/usr/bin/env python3
"""M63 Gate 177: Real MAXALLOC Deep Accounting + Virtual Byte Buffers + Interrealm Security & Go/Gno Runtime Parity (>= 3,206/4,480 strict Clean, 0 leaks)."""
import json
import os
import subprocess
import sys
import tempfile
import time


def run_cmd(cmd, timeout=5):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=timeout)


def run_gno(runner, src, suffix=".gno", extra_args=None, timeout=5):
    with tempfile.NamedTemporaryFile(suffix=suffix, mode="w", delete=False) as tf:
        tf.write(src)
        path = tf.name
    try:
        cmd = [runner] + (extra_args or []) + [path]
        t0 = time.perf_counter()
        p = run_cmd(cmd, timeout=timeout)
        dt_ms = (time.perf_counter() - t0) * 1000.0
        assert "leak detected" not in p.stderr, f"Perceus leak detected:\n{p.stderr}"
        return p, dt_ms
    finally:
        if os.path.exists(path):
            os.unlink(path)


def gate_177():
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"
    cert_path = sys.argv[3] if len(sys.argv) > 3 else "bin/.certs/gnovm.cert.json"

    # 1. Verify packages/gnovm cert stays 100% proven under caps strict with 0 unsafe fns
    assert os.path.exists(cert_path), f"Missing {cert_path}"
    cert = json.load(open(cert_path))
    assert cert["status"] == "proven", f"gnovm cert not proven: {cert['status']}"
    assert cert["trust_summary"]["unsafe_fns"] == [], f"unsafe fns: {cert['trust_summary']['unsafe_fns']}"

    # 2. Deep MAXALLOC accounting + virtual zero byte buffers (fast trap, zero OOM/timeout)
    for rel in (
        "alloc_2.gno",
        "alloc_8.gno",
        "alloc_15a_slicelit_keyed_alias.gno",
        "alloc_26_make_len.gno",
        "alloc_29c_assign_rhs.gno",
    ):
        fp = os.path.join("packages/gnovm/tests/files", rel)
        t0 = time.perf_counter()
        p = run_cmd([runner, fp], timeout=3)
        dt_ms = (time.perf_counter() - t0) * 1000.0
        assert "leak detected" not in p.stderr, f"Leak on {rel}: {p.stderr}"
        assert p.returncode != 0 and "allocation limit exceeded" in p.stdout, (rel, p.returncode, p.stdout)
        assert dt_ms < 1000.0, f"{rel} took too long: {dt_ms:.1f}ms"

    # 3. Pointer-key map identity (`ptrmap`), nil pointer map formatting (`map37`), recursive hashability
    p_ptr, _ = run_gno(
        runner,
        """package main
func main() {
    a, b := 1, 1
    m := map[*int]string{&a: "first", &b: "second"}
    println(len(m), m[&a], m[&b])
}
""",
    )
    assert p_ptr.returncode == 0 and p_ptr.stdout.strip() == "2 first second", (p_ptr.returncode, p_ptr.stdout)

    p_m37 = run_cmd([runner, "packages/gnovm/tests/files/map37.gno"], timeout=3)
    assert p_m37.returncode == 0 and p_m37.stdout.strip() == "{<nil>}: 1", (p_m37.returncode, p_m37.stdout)

    p_unh, _ = run_gno(
        runner,
        """package main
func main() {
    var k any = [1]map[int]int{}
    m := map[any]int{}
    m[k] = 1
}
""",
    )
    assert p_unh.returncode != 0 and "hash of unhashable type" in p_unh.stdout, p_unh.stdout

    # 4. bytes.* stdlib, %T qualified type names, runtime error: division by zero, errors.New InterfaceKind
    p_bytes, _ = run_gno(
        runner,
        """package main
import (
    "bytes"
    "fmt"
)
type MyErr int
func main() {
    a := []byte("hello world")
    println(bytes.Compare(a, []byte("hello world")), bytes.Contains(a, []byte("world")), bytes.HasPrefix(a, []byte("hel")), bytes.IndexByte(a, 'w'))
    fmt.Printf("%T\\n", MyErr(0))
}
""",
    )
    assert p_bytes.returncode == 0 and p_bytes.stdout.strip() == "0 true true 6\nmain.MyErr", (p_bytes.returncode, p_bytes.stdout)

    p_div0, _ = run_gno(runner, "package main\nfunc main() { x := 0; println(1 / x) }\n")
    assert p_div0.returncode != 0 and "runtime error: division by zero" in p_div0.stdout, p_div0.stdout

    p_err_if, _ = run_gno(runner, 'package main\nimport "errors"\nvar e = errors.New("x")\nfunc main() { println(1 + e) }\n')
    assert p_err_if.returncode != 0 and "operator + not defined on: InterfaceKind" in p_err_if.stdout, p_err_if.stdout

    # 5. Interrealm security guards: FuncPkgPath, ephemeral realm persistence, launder type-pun, foreign-realm alloc/conv
    for rel, want in (
        ("zrealm_funcpkgpath_iface.gno", "runtime.FuncPkgPath: method value of an interface has no fixed declaration"),
        ("zrealm_funcpkgpath_iface_big.gno", "runtime.FuncPkgPath: method value of an interface has no fixed declaration"),
        ("zrealm_cur_escape_r_closure_save.gno", "cannot persist realm value: realm values are ephemeral and tied to a call frame"),
        ("zrealm_launder_g_typepun.gno", "illegal conversion of readonly or externally stored value"),
        ("zrealm_crossrealm0.gno", "cannot allocate gno.land/r/tests/vm.TestRealmObject in realm gno.land/r/crossrealm"),
        ("zrealm_fv_conv.gno", "illegal conversion to external realm type"),
    ):
        fp = os.path.join("packages/gnovm/tests/files", rel)
        p = run_cmd([runner, fp], timeout=3)
        assert "leak detected" not in p.stderr, f"Leak on {rel}: {p.stderr}"
        assert p.returncode != 0 and want in p.stdout, (rel, p.returncode, p.stdout)

    # 6. Iterative GnoBC deep recursion (>2000 frames), recovered unnamed return zero values, per-const iota reset
    p_go, _ = run_gno(
        runner,
        """package main
const c1 = iota
const c2 = iota
func deep(n int) int {
    if n == 0 { return 0 }
    return deep(n - 1) + 1
}
func recZero() (bool, int) {
    defer func() { recover() }()
    var p *int
    return true, *p
}
func main() {
    b, v := recZero()
    println(c1, c2, deep(2500), b, v)
}
""",
        ".go",
    )
    assert p_go.returncode == 0 and p_go.stdout.strip() == "0 0 2500 false 0", (p_go.returncode, p_go.stdout)

    # 7. Verify strict 4,480-file ledger manifest reflects M63 gains (>= 3,206 Clean, 226/226 interrealm, 363/363 compile, >= 402/427 run)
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
    assert clean_cnt >= 3206, f"M63 strict Clean count regressed below 3206: {clean_cnt}/4480"
    assert len(inter_ents) == 226 and inter_clean == 226, f"Interrealm must stay 226/226: {inter_clean}/{len(inter_ents)}"
    assert len(comp_ents) == 363 and comp_clean == 363, f"Compile must stay 363/363: {comp_clean}/{len(comp_ents)}"
    assert run_clean >= 402, f"gocorpus_6344_run must stay >= 402/427: {run_clean}/{len(run_ents)}"

    print(
        f"PASS: Gate 177 (M63 MAXALLOC + Interrealm Security + Runtime Parity: "
        f"{clean_cnt}/4480 strict Clean, 226/226 interrealm, 363/363 compile, {run_clean}/{len(run_ents)} run, 0 leaks)"
    )


if __name__ == "__main__":
    gate_177()
