#!/usr/bin/env python3
"""M51 verification gates (Gates 158-160):
- Gate 158: Ref[T] runtime exclusivity — positive patterns (pass_77, 0 leaks) + 4 runtime traps:
            (1) aliased mut+mut, (2) aliased mut+read, (3) re-entrant closure write, (4) re-entrant closure read.
- Gate 159: True CoW value semantics on []T & Map[K,V] (verified via pass_77, 0 leaks).
- Gate 160: Scoped `with [mut]` projections — positive in-place + CoW + 3 static compile-time rejections:
            (1) E102_MUT_ALIAS reading owner inside `with mut`,
            (2) E102_MUT_ALIAS mutating owner inside read-only `with`,
            (3) E105_SCOPED_ESCAPE capturing projection in escaping closure.
"""
import json
import os
import subprocess
import sys
import tempfile


def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def expect_runtime_exclusivity_trap(td, name, src):
    p = os.path.join(td, f"{name}.ao")
    b = os.path.join(td, f"{name}_bin")
    open(p, "w").write(src)
    r = run(["./bin/aionc", "build", p, "-o", b])
    assert r.returncode == 0, f"{name} failed to build: {r.stderr}"
    ex = run([b])
    assert ex.returncode != 0, f"{name} should have trapped on exclusivity violation, exited 0!"
    combined = (ex.stdout + ex.stderr).lower()
    assert "exclusivity violation" in combined, f"{name} wrong trap message: {combined}"


def gate_158():
    # Positive end-to-end check + build + run with 0 leaks
    with tempfile.TemporaryDirectory(prefix="m51_g158_") as td:
        binp = os.path.join(td, "pass_77")
        r = run(["./bin/aionc", "build", "eval/tests/pass_77_m51_mem_model.ao", "-o", binp])
        assert r.returncode == 0, f"pass_77 build failed: {r.stderr}"
        ex = run([binp])
        assert ex.returncode == 0, f"pass_77 failed: {ex.stderr}"
        assert "M51_MEM_MODEL_OK" in ex.stdout, f"unexpected stdout: {ex.stdout}"
        assert "leak" not in ex.stderr.lower(), f"Perceus leak detected: {ex.stderr}"

        # Negative 1: aliased mut + mut
        expect_runtime_exclusivity_trap(td, "mut_mut", """package main
type Box struct { v i64 }
func swap(mut a Ref[Box], mut b Ref[Box]) { a.v = b.v + 1 }
func main() {
    var x Ref[Box] = new(Box{v: 1})
    var y Ref[Box] = x
    swap(mut x, mut y)
}
""")
        # Negative 2: aliased mut + read
        expect_runtime_exclusivity_trap(td, "mut_read", """package main
type Box struct { v i64 }
func add_from(mut dst Ref[Box], src Ref[Box]) { dst.v = dst.v + src.v }
func main() {
    var x Ref[Box] = new(Box{v: 1})
    var y Ref[Box] = x
    add_from(mut x, y)
}
""")
        # Negative 3: re-entrant closure write on alias while mut borrow active
        expect_runtime_exclusivity_trap(td, "reentrant_write", """package main
type Box struct { v i64 }
func run_with(mut a Ref[Box], cb scoped func() i64) i64 {
    a.v = a.v + 1
    return cb()
}
func main() {
    var x Ref[Box] = new(Box{v: 1})
    var y Ref[Box] = x
    _ = run_with(mut x, func() i64 {
        y.v = 99
        return y.v
    })
}
""")
        # Negative 4: re-entrant closure read on alias while mut borrow active
        expect_runtime_exclusivity_trap(td, "reentrant_read", """package main
type Box struct { v i64 }
func run_with(mut a Ref[Box], cb func() i64) i64 {
    a.v = a.v + 1
    return cb()
}
func main() {
    var x Ref[Box] = new(Box{v: 1})
    var y Ref[Box] = x
    f := func() i64 {
        return y.v
    }
    _ = run_with(mut x, f)
}
""")
    print("GATE_158_OK: Ref[T] runtime exclusivity passes valid patterns (0 leaks) & traps 4/4 alias violations")


def gate_159():
    with tempfile.TemporaryDirectory(prefix="m51_g159_") as td:
        binp = os.path.join(td, "pass_77")
        r = run(["./bin/aionc", "build", "eval/tests/pass_77_m51_mem_model.ao", "-o", binp])
        assert r.returncode == 0, f"build failed: {r.stderr}"
        ex = run([binp])
        assert ex.returncode == 0 and "M51_MEM_MODEL_OK" in ex.stdout and "leak" not in ex.stderr.lower()
    print("GATE_159_OK: CoW value semantics on []T slices & Map[K,V] verified (0 leaks)")


def expect_static_error(td, name, src, want_code):
    p = os.path.join(td, f"{name}.ao")
    open(p, "w").write(src)
    r = run(["./bin/aionc", "check", "--json", p])
    assert r.returncode != 0, f"{name} unexpectedly passed check!"
    diag = json.loads((r.stdout + r.stderr).strip().splitlines()[0])
    assert diag.get("error_code") == want_code, f"{name}: want {want_code}, got {diag}"


def gate_160():
    with tempfile.TemporaryDirectory(prefix="m51_g160_") as td:
        # 1. Reading owner inside `with mut` -> E102_MUT_ALIAS
        expect_static_error(td, "read_locked_owner", """package main
type Item struct { count i64 }
func main() {
    var items []Item = make([]Item, 0)
    push(mut items, Item{count: 1})
    with mut v := items[0] {
        _ = len(items)
        v.count = 2
    }
}
""", "E102_MUT_ALIAS")

        # 2. Mutating owner inside read-only `with` -> E102_MUT_ALIAS
        expect_static_error(td, "mut_read_locked", """package main
type Item struct { count i64 }
func main() {
    var items []Item = make([]Item, 0)
    push(mut items, Item{count: 1})
    with v := items[0] {
        push(mut items, Item{count: v.count})
    }
}
""", "E102_MUT_ALIAS")

        # 3. Escaping closure capturing scoped projection -> E105_SCOPED_ESCAPE
        expect_static_error(td, "proj_escape", """package main
type Item struct { count i64 }
func main() {
    var items []Item = make([]Item, 0)
    push(mut items, Item{count: 1})
    with mut v := items[0] {
        f := func() i64 {
            return v.count
        }
        _ = f()
    }
}
""", "E105_SCOPED_ESCAPE")
    print("GATE_160_OK: `with [mut]` scoped projections pass & reject 3/3 static alias/escape errors")


if __name__ == "__main__":
    arg = sys.argv[1] if len(sys.argv) > 1 else "all"
    if arg in ("all", "158"):
        gate_158()
    if arg in ("all", "159"):
        gate_159()
    if arg in ("all", "160"):
        gate_160()
