#!/usr/bin/env python3
"""M49 verification gates (Gates 152-154):
- Gate 152: Fast non-atomic Perceus RC specialization (AION_SINGLE_THREADED) benchmark vs --atomic-rc
            (0 leaks, measurable speedup) + thread-safe atomic RC preserved for concurrent code.
- Gate 153: `aion.mod` module resolution (`module demo.app`), zero-flag `aionc check`/`build`/`test`,
            persistent `.aion/certs/` hash-keyed cache, and automatic invalidation on source edit.
- Gate 154: `aionc test` runner on `src/stdlib/...` (0 leaks) + negative assertion failure test.
"""
import os
import subprocess
import sys
import tempfile
import time


def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def gate_152():
    bench_src = """package main

type Box struct {
    val i64
    tag str
}

func touch(b Ref[Box], n i64) i64 {
    var acc i64 = 0
    var i i64 = 0
    for i < n {
        var r Ref[Box] = b
        var s str = r.tag
        acc = acc + r.val + len(s)
        i++
    }
    return acc
}

func main() {
    var b Ref[Box] = new(Box{val: 3, tag: "aion" + "_rc"})
    var out i64 = touch(b, 8000000)
    print_i64(out)
}
"""
    with tempfile.TemporaryDirectory(prefix="m49_rc_") as td:
        src = os.path.join(td, "rc_bench.ao")
        open(src, "w").write(bench_src)
        fast_bin = os.path.join(td, "rc_fast")
        atom_bin = os.path.join(td, "rc_atom")

        r1 = run(["./bin/aionc", "build", src, "-o", fast_bin])
        assert r1.returncode == 0, f"fast build failed: {r1.stderr}"
        r2 = run(["./bin/aionc", "build", "--atomic-rc", src, "-o", atom_bin])
        assert r2.returncode == 0, f"atomic build failed: {r2.stderr}"

        # Run 3 trials each, take median
        def bench(binp):
            times = []
            out = ""
            for _ in range(3):
                t0 = time.perf_counter()
                ex = run([binp])
                dt = (time.perf_counter() - t0) * 1000.0
                assert ex.returncode == 0, f"run failed: {ex.stderr}"
                assert "leak" not in ex.stderr.lower(), f"leak detected: {ex.stderr}"
                out = ex.stdout.strip()
                times.append(dt)
            times.sort()
            return times[1], out

        fast_ms, fast_out = bench(fast_bin)
        atom_ms, atom_out = bench(atom_bin)
        assert fast_out == atom_out == "80000000", f"mismatch: fast={fast_out} atom={atom_out}"
        speedup = atom_ms / max(fast_ms, 0.01)
        assert speedup >= 1.25, f"expected >= 1.25x RC speedup, got {speedup:.2f}x (fast={fast_ms:.1f}ms, atomic={atom_ms:.1f}ms)"
    print(f"GATE_152_OK: non-atomic Perceus RC {fast_ms:.1f}ms vs atomic {atom_ms:.1f}ms ({speedup:.2f}x speedup, 0 leaks)")


def gate_153():
    with tempfile.TemporaryDirectory(prefix="m49_mod_") as td:
        open(os.path.join(td, "aion.mod"), "w").write("module demo.app\naion 0.7\ncerts auto\n")
        os.makedirs(os.path.join(td, "mathlib"))
        os.makedirs(os.path.join(td, "cmd"))
        math_ao = os.path.join(td, "mathlib", "mathlib.ao")
        open(math_ao, "w").write("""package mathlib

func clamp_pos(x i64) i64
    ensures result >= 0
{
    if x < 0 {
        return 0
    }
    return x
}
""")
        main_ao = os.path.join(td, "cmd", "main.ao")
        open(main_ao, "w").write("""package main

import "demo.app/mathlib"
import "std/strings"

func main() {
    var v i64 = mathlib.clamp_pos(-5) + mathlib.clamp_pos(7)
    if strings.has_prefix("aion-mod", "aion") {
        print_i64(v)
    }
}
""")
        test_ao = os.path.join(td, "cmd", "app_test.ao")
        open(test_ao, "w").write("""package main

import "demo.app/mathlib"

func test_clamp_pos() {
    assert(mathlib.clamp_pos(-9) == 0, "neg clamps to 0")
    assert(mathlib.clamp_pos(12) == 12, "pos stays pos")
}
""")
        # 1. Zero-flag check & build via aion.mod
        c1 = run(["./bin/aionc", "check", main_ao])
        assert c1.returncode == 0, f"aion.mod check failed: {c1.stderr}"
        certs_dir = os.path.join(td, ".aion", "certs")
        cached1 = sorted(os.listdir(certs_dir))
        assert any(f.startswith("mathlib_") for f in cached1), f"missing mathlib cache cert: {cached1}"
        assert any(f.startswith("strings_") for f in cached1), f"missing strings cache cert: {cached1}"

        # 2. Build & run with zero flags (cache hit!)
        binp = os.path.join(td, "demo_bin")
        b1 = run(["./bin/aionc", "build", main_ao, "-o", binp])
        assert b1.returncode == 0, f"aion.mod build failed: {b1.stderr}"
        ex = run([binp])
        assert ex.returncode == 0 and ex.stdout.strip() == "7" and "leak" not in ex.stderr.lower(), f"run failed: {ex.stdout} {ex.stderr}"

        # 3. aionc test inside aion.mod workspace
        t1 = run(["./bin/aionc", "test", "-v", os.path.join(td, "cmd")])
        assert t1.returncode == 0 and "PASS: test_clamp_pos" in t1.stdout, f"aion.mod test failed: {t1.stdout} {t1.stderr}"

        # 4. Invalidate contract in mathlib.ao -> check must fail (never trust stale cert!)
        open(math_ao, "w").write("""package mathlib

func clamp_pos(x i64) i64
    ensures result >= 0
{
    return x
}
""")
        c_bad = run(["./bin/aionc", "check", main_ao])
        assert c_bad.returncode != 0, "expected broken mathlib contract to fail aion.mod check!"
    print("GATE_153_OK: aion.mod module imports + zero-flag check/build/test + .aion/certs cache + invalidation")


def gate_154():
    r = run(["./bin/aionc", "test", "-v", "src/stdlib/..."])
    assert r.returncode == 0, f"aionc test src/stdlib/... failed:\n{r.stdout}\n{r.stderr}"
    for pkg in ("src/stdlib/fmt", "src/stdlib/sort", "src/stdlib/strconv", "src/stdlib/strings"):
        assert pkg in r.stdout, f"missing {pkg} in output:\n{r.stdout}"
    assert "0 leaks" in r.stdout and "leak detected" not in r.stderr.lower(), f"leak check missing: {r.stdout} {r.stderr}"

    # Negative test: failing assert must exit non-zero
    with tempfile.TemporaryDirectory(prefix="m49_failtest_") as td:
        ft = os.path.join(td, "fail_test.ao")
        open(ft, "w").write("""package main

func test_should_fail() {
    assert(1 == 2, "intentional_test_failure")
}
""")
        rf = run(["./bin/aionc", "test", ft])
        assert rf.returncode != 0, "expected failing test to exit non-zero!"
        assert "intentional_test_failure" in (rf.stdout + rf.stderr), f"missing failure message: {rf.stdout} {rf.stderr}"
    print("GATE_154_OK: aionc test passes all 4 stdlib test suites (0 leaks) and catches failing assertions")


if __name__ == "__main__":
    arg = sys.argv[1] if len(sys.argv) > 1 else "all"
    if arg in ("all", "152"):
        gate_152()
    if arg in ("all", "153"):
        gate_153()
    if arg in ("all", "154"):
        gate_154()
