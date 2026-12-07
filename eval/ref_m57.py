#!/usr/bin/env python3
"""M57 Gate 171: GnoVM 1:1 Runtime + Static/Checker Parity Lift (>= 1,850 / 2,284 Clean, 91.5% gocorpus run, 0 leaks)."""
import json
import os
import subprocess
import sys
import tempfile


def run_cmd(cmd):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def run_gno(runner, src, check_only=False):
    with tempfile.NamedTemporaryFile(suffix=".gno", mode="w", delete=False) as tf:
        tf.write(src)
        path = tf.name
    try:
        cmd = [runner, "--check-only", path] if check_only else [runner, path]
        p = run_cmd(cmd)
        assert "leak detected" not in p.stderr, f"Perceus leak detected:\n{p.stderr}"
        assert "out of gas" not in (p.stdout + p.stderr).lower(), f"Unexpected OOG:\n{p.stdout}\n{p.stderr}"
        return p
    finally:
        if os.path.exists(path):
            os.unlink(path)


def gate_171():
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"

    # 1. Unsigned 64-bit right shift & bitclear + IEEE-754 Float32bits + big-float Trunc + fmt flags
    p1 = run_gno(runner, """package main
import (
    "fmt"
    "math"
)
func f(x uint64) uint64 { return (x >> 48) &^ uint64(0x4000) }
func main() {
    a := f(^uint64(0))
    b := math.Float32bits(2.0)
    c := math.Float32bits(0.8e-45)
    big := 18446744073709549568.0
    fmt.Printf("%x 0x%08x 0x%08x %v\\n", a, b, c, math.Trunc(big) == big)
}
""")
    assert p1.returncode == 0 and p1.stdout.strip() == "bfff 0x40000000 0x00000001 true", (
        p1.returncode, p1.stdout, p1.stderr
    )

    # 2. Go-spec multi-assign LHS-before-write + deferred panic preservation + named returns with `_`
    p2 = run_gno(runner, """package main
func g() (_ string, x int, y int) {
    return "ignored", 7, 9
}
func main() {
    m := map[int]int{0: 1}
    i := 0
    i, m[i] = 1, 2
    s := []int{0, 0}
    func() {
        defer func() { recover() }()
        s[0], s[9] = 42, 99
    }()
    _, x, y := g()
    println(i, m[0], s[0], x, y)
}
""")
    assert p2.returncode == 0 and p2.stdout.strip() == "1 2 42 7 9", (
        p2.returncode, p2.stdout, p2.stderr
    )

    # 3. Interface method expressions (`error.Error`, `I.m`), BFS shallowest embedded methods,
    #    interface typed-nil != nil, and nil-*T value-receiver panic at defer execution time
    p3 = run_gno(runner, """package main
import "errors"
type I interface { M() int }
type T struct{}
func (T) M() int { return 3 }
type E string
func (e E) Val() string { return string(e) }
type A struct { E }
type B struct { A; E }
func deferNilValRecv() (r int) {
    defer func() { recover() }()
    var pt *T
    var i I = pt
    defer i.M()
    r = 1
    return
}
func main() {
    var t T
    b := &B{A: A{E: "a"}, E: "b"}
    var pt *T = nil
    var e any = pt
    println(error.Error(errors.New("ok")), I.M(t), b.Val(), e == nil, deferNilValRecv())
}
""")
    assert p3.returncode == 0 and p3.stdout.strip() == "ok 3 b false 1", (
        p3.returncode, p3.stdout, p3.stderr
    )

    # 4. Static & runtime guards: const overflow, out-of-place break, return arity, typecheck checks
    p4 = run_gno(runner, """package main
func main() {
    const a int = -1
    println(uint(a))
}
""")
    assert p4.returncode != 0 and "constant -1 overflows UintKind" in (p4.stdout + p4.stderr), (p4.stdout, p4.stderr)

    p5 = run_gno(runner, """package main
func main() {
    for i := 0; i < 3; i++ {
        _ = func() { break }
    }
}
""")
    assert p5.returncode != 0 and "break statement out of place" in (p5.stdout + p5.stderr), (p5.stdout, p5.stderr)

    p6 = run_gno(runner, """package main
func G() (int, int, int) { return 0, 0, 0 }
func H() (int, int) { return G() }
""", check_only=True)
    assert p6.returncode != 0 and "too many return values" in (p6.stdout + p6.stderr), (p6.stdout, p6.stderr)

    # 5. Ledger manifest counts & parity thresholds
    manifest = json.load(open("eval/ledger_manifest.json"))
    entries = manifest["entries"]
    clean_total = sum(1 for e in entries if e["verdict"].startswith("Clean"))
    run_clean = sum(1 for e in entries if e.get("corpus") == "gocorpus" and e.get("mode") == "run" and e["verdict"].startswith("Clean"))
    comp_clean = sum(1 for e in entries if e.get("corpus") == "gocorpus" and e.get("mode") == "compile" and e["verdict"].startswith("Clean"))
    err_clean = sum(1 for e in entries if e.get("corpus") == "gocorpus" and e.get("mode") == "errorcheck" and e["verdict"].startswith("Clean"))
    gno_clean = sum(1 for e in entries if e.get("corpus", "gnovm") == "gnovm" and e["verdict"].startswith("Clean"))

    assert len(entries) >= 2284, f"expected >= 2284 ledger entries, got {len(entries)}"
    assert clean_total >= 1853, f"expected >= 1853 Clean, got {clean_total}"
    assert comp_clean == 363, f"expected 363/363 compile Clean, got {comp_clean}"
    assert run_clean >= 389, f"expected >= 389 gocorpus_run Clean, got {run_clean}"
    assert err_clean >= 264, f"expected >= 264 gocorpus_errorcheck Clean, got {err_clean}"
    assert gno_clean >= 837, f"expected >= 837 gnovm Clean, got {gno_clean}"

    print(f"GATE_171_OK total={len(entries)} clean={clean_total} gnovm={gno_clean} run={run_clean} compile={comp_clean} errorcheck={err_clean}")


if __name__ == "__main__":
    if len(sys.argv) >= 2 and sys.argv[1] == "171":
        gate_171()
    else:
        gate_171()
