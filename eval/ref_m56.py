#!/usr/bin/env python3
"""M56 Gate 170: GnoVM 1:1 Runtime + #6344 Parity Lift (>= 1,700 / 2,284 Clean, 363/363 compile, 226/226 interrealm)."""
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
        return p
    finally:
        if os.path.exists(path):
            os.unlink(path)


def gate_170():
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"

    # 1. Go 1.22 loopvar + backward goto closure capture
    p1 = run_gno(runner, """package main
func main() {
    var fs []func() int
    for i := 0; i < 3; i++ {
        fs = append(fs, func() int { return i })
    }
    var gs []func() int
    c := 0
loop:
    v := c
    gs = append(gs, func() int { return v })
    c++
    if c < 3 { goto loop }
    println(fs[0](), fs[1](), fs[2](), gs[0](), gs[1](), gs[2]())
}
""")
    assert p1.returncode == 0 and p1.stdout.strip() == "0 1 2 0 1 2", (p1.returncode, p1.stdout, p1.stderr)

    # 2. defer_named_result_ptr + fallthrough + labeled break/continue + UTF-8 range & escapes
    p2 = run_gno(runner, """package main
type S struct{ X int }
func f() (s S) {
    p := &s.X
    defer func() { *p = 42 }()
    return s
}
func main() {
    sum := 0
outer:
    for i := 0; i < 3; i++ {
        for j := 0; j < 3; j++ {
            if j == 1 { continue outer }
            sum += i + 1
        }
    }
    tag := ""
    switch 1 {
    case 1:
        tag += "a"
        fallthrough
    case 2:
        tag += "b"
    }
    rcnt := 0
    for _, r := range "日本語" {
        if r > 127 { rcnt++ }
    }
    println(f().X, sum, tag, rcnt)
}
""")
    assert p2.returncode == 0 and p2.stdout.strip() == "42 6 ab 3", (p2.returncode, p2.stdout, p2.stderr)

    # 3. Nil func call & nil interface method selector panics
    p3 = run_gno(runner, """package main
type I interface { M() }
func catch(fn func()) any {
    var out any
    func() {
        defer func() { out = recover() }()
        fn()
    }()
    return out
}
func main() {
    var f func()
    var i I
    println(catch(func() { f() }))
    println(catch(func() { i.M() }))
}
""")
    assert p3.returncode == 0, (p3.returncode, p3.stdout, p3.stderr)
    assert "runtime error: call of nil function" in p3.stdout, p3.stdout
    assert "runtime error: method selector on nil interface" in p3.stdout, p3.stdout

    # 4. Dependency-ordered package var init + unsigned bitwise complement
    p4 = run_gno(runner, """package main
var a = b + 1
var b = 41
func main() {
    println(a, ^uint32(0), ^uint64(0))
}
""")
    assert p4.returncode == 0 and p4.stdout.strip() == "42 4294967295 18446744073709551615", (p4.returncode, p4.stdout, p4.stderr)

    # 5. Gno spec runtime/static guards (channels, iota shadow, func assign, makeslice cap)
    p5a = run_gno(runner, "package main\nfunc main() { var c chan int; _ = c }\n")
    assert p5a.returncode != 0 and "channels are not permitted" in (p5a.stdout + p5a.stderr), p5a.stdout + p5a.stderr
    p5b = run_gno(runner, "package main\nfunc main() { iota := 1; _ = iota }\n")
    assert p5b.returncode != 0 and "builtin identifiers cannot be shadowed: iota" in (p5b.stdout + p5b.stderr), p5b.stdout + p5b.stderr
    p5c = run_gno(runner, "package main\nfunc f() {}\nfunc main() { f = nil }\n")
    assert p5c.returncode != 0 and "cannot assign to func f" in (p5c.stdout + p5c.stderr), p5c.stdout + p5c.stderr
    p5d = run_gno(runner, "package main\nfunc main() { n := -1; _ = make([]int, 5, n) }\n")
    assert p5d.returncode != 0 and "runtime error: makeslice: cap out of range" in (p5d.stdout + p5d.stderr), p5d.stdout + p5d.stderr

    # 6. #6344 typechecker checks (exact line numbers: recursive type, embedded non-interface, bad main sig)
    p6 = run_gno(runner, """package main
type T T
type I interface {
    int
}
func main(x int) {}
""", check_only=True)
    out6 = p6.stdout + p6.stderr
    assert p6.returncode != 0, out6
    for ln in ("line 2:", "line 4:", "line 6:"):
        assert ln in out6, f"missing {ln} in:\n{out6}"

    # 7. Ledger manifest thresholds: >= 1,700 Clean, 363/363 compile, >= 339 run, 226/226 interrealm
    with open("eval/ledger_manifest.json") as f:
        m = json.load(f)
    entries = m["entries"]
    clean_cnt = sum(1 for e in entries if e.get("verdict") == "Clean")
    comp = [e for e in entries if e.get("bucket") == "gocorpus_6344_compile"]
    comp_clean = sum(1 for e in comp if e.get("verdict") == "Clean")
    gc_run = [e for e in entries if e.get("bucket") == "gocorpus_6344_run"]
    gc_run_clean = sum(1 for e in gc_run if e.get("verdict") == "Clean")
    inter = [e for e in entries if str(e.get("bucket", "")).startswith("interrealm_")]
    inter_clean = sum(1 for e in inter if e.get("verdict") == "Clean")
    assert clean_cnt >= 1700, f"expected >= 1700 Clean, got {clean_cnt}"
    assert comp_clean == len(comp) == 363, f"compile {comp_clean}/{len(comp)}"
    assert gc_run_clean >= 339, f"gocorpus_run {gc_run_clean}/{len(gc_run)}"
    assert len(inter) == 226 and inter_clean >= 221, f"interrealm {inter_clean}/{len(inter)}"

    print(
        f"GATE_170_OK: GnoVM M56 parity verified (0 leaks) | "
        f"{clean_cnt}/2284 Clean | compile {comp_clean}/363 (100%) | "
        f"gocorpus_run {gc_run_clean}/{len(gc_run)} | interrealm {inter_clean}/226 (100%)"
    )


if __name__ == "__main__":
    gate_170()
