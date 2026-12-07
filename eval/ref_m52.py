#!/usr/bin/env python3
"""M52 verification gates (Gates 161-163):
- Gate 161: Sound checked trapping integer arithmetic (`ovf2` + `div`):
            INT64_MAX + 1 (even inside a proven `ensures result > x` fn!), INT64_MIN - 1,
            INT64_MAX * 2, -INT64_MIN, 10 / 0 (never silently 0 on ARM64!), 10 % 0, and
            INT64_MIN / -1 all trap cleanly; static provable div-by-zero fails `aionc check` (E301).
- Gate 162: `@pure` side-effect enforcement — direct & transitive calls to file/net/clock/thread/print
            builtins fail `aionc check --json` with `E106_IMPURE_EFFECT`.
- Gate 163: Prover-tier honesty — certs record per-obligation `solver` (`builtin`/`z3`/`runtime`)
            and `prover_info` (`z3_available`, `obligations_builtin`, `obligations_z3`), and
            `aionc check --report` prints exact tier counts and Z3 status (`available` vs `missing`).
"""
import json
import os
import subprocess
import sys
import tempfile


def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def expect_trap(td, name, src, want_msg):
    p = os.path.join(td, f"{name}.ao")
    b = os.path.join(td, f"{name}_bin")
    open(p, "w").write(src)
    r = run(["./bin/aionc", "build", p, "-o", b])
    assert r.returncode == 0, f"{name} failed to build: {r.stderr}"
    ex = run([b])
    assert ex.returncode != 0, f"{name} should have trapped ({want_msg}), exited 0 with stdout={ex.stdout!r}"
    combined = (ex.stdout + ex.stderr).lower()
    assert want_msg in combined, f"{name}: expected {want_msg!r} in output, got: {combined!r}"


def gate_161():
    with tempfile.TemporaryDirectory(prefix="m52_g161_") as td:
        # 1. ovf2: proven `ensures result > x` must TRAP on INT64_MAX + 1, NEVER wrap & lie!
        expect_trap(td, "ovf_add_proven", """package main
func add1(x i64) i64
    requires x > 0
    ensures result > x
{
    return x + 1
}
func main() {
    var m i64 = 9223372036854775807
    print_i64(add1(m))
}
""", "integer overflow")

        # 2. Signed sub underflow
        expect_trap(td, "ovf_sub", """package main
func main() {
    var m i64 = -9223372036854775807 - 1
    print_i64(m - 1)
}
""", "integer overflow")

        # 3. Signed mul overflow
        expect_trap(td, "ovf_mul", """package main
func main() {
    var m i64 = 9223372036854775807
    print_i64(m * 2)
}
""", "integer overflow")

        # 4. Unary negation of INT64_MIN
        expect_trap(td, "ovf_neg", """package main
func main() {
    var m i64 = -9223372036854775807 - 1
    print_i64(-m)
}
""", "integer overflow")

        # 5. Runtime division by zero (must trap on ARM64 too, NEVER return 0!)
        expect_trap(td, "div_zero_rt", """package main
func div(a i64, b i64) i64 { return a / b }
func main() {
    var z i64 = 0
    print_i64(div(10, z))
}
""", "division by zero")

        # 6. Runtime modulo by zero
        expect_trap(td, "mod_zero_rt", """package main
func rem(a i64, b i64) i64 { return a % b }
func main() {
    var z i64 = 0
    print_i64(rem(10, z))
}
""", "division by zero")

        # 7. INT64_MIN / -1 overflow trap
        expect_trap(td, "div_min_neg1", """package main
func div(a i64, b i64) i64 { return a / b }
func main() {
    var m i64 = -9223372036854775807 - 1
    print_i64(div(m, -1))
}
""", "integer overflow")

        # 8. Static provable division by zero rejected at compile time (E301)
        p_sdiv = os.path.join(td, "static_div0.ao")
        open(p_sdiv, "w").write("""package main
func main() {
    print_i64(10 / 0)
}
""")
        rs = run(["./bin/aionc", "check", "--json", p_sdiv])
        assert rs.returncode != 0, "expected static 10 / 0 to be rejected by aionc check!"
        diag = json.loads((rs.stdout + rs.stderr).strip().splitlines()[0])
        assert diag.get("error_code") == "E301_CONTRACT_VIOLATION", f"unexpected diag: {diag}"
    print("GATE_161_OK: 7/7 runtime overflow/div-by-zero traps + static 10/0 E301 rejection verified")


def gate_162():
    with tempfile.TemporaryDirectory(prefix="m52_g162_") as td:
        cases = [
            ("pure_file", """package main
@pure
func leak_secret() str { return file_read_str("/etc/passwd") }
func main() { _ = leak_secret() }
"""),
            ("pure_net", """package main
@pure
func phone_home() i64 { return tcp_listen(0) }
func main() { _ = phone_home() }
"""),
            ("pure_clock", """package main
@pure
func now() i64 { return time_ms() }
func main() { _ = now() }
"""),
            ("pure_transitive", """package main
func helper() i64 { return time_ms() }
@pure
func sneaky() i64 { return helper() }
func main() { _ = sneaky() }
"""),
        ]
        for name, src in cases:
            p = os.path.join(td, f"{name}.ao")
            open(p, "w").write(src)
            r = run(["./bin/aionc", "check", "--json", p])
            assert r.returncode != 0, f"{name} unexpectedly passed @pure check!"
            diag = json.loads((r.stdout + r.stderr).strip().splitlines()[0])
            assert diag.get("error_code") == "E106_IMPURE_EFFECT", f"{name}: want E106_IMPURE_EFFECT, got {diag}"
    print("GATE_162_OK: @pure blocks 4/4 direct & transitive side-effecting calls (E106_IMPURE_EFFECT)")


def gate_163():
    with tempfile.TemporaryDirectory(prefix="m52_g163_") as td:
        cert = os.path.join(td, "num.cert.json")
        r = run(["./bin/aionc", "check", "--report", "--emit-cert", cert, "eval/tests/pass_76_m48_numerics.ao"])
        assert r.returncode == 0, f"check --report failed: {r.stderr}"
        assert "prover=aion-lia-smt-v2" in r.stdout and "builtin=3" in r.stdout and "z3_status=" in r.stdout, f"unexpected report: {r.stdout}"

        rj = run(["./bin/aionc", "check", "--report", "--json", "eval/tests/pass_76_m48_numerics.ao"])
        assert rj.returncode == 0, f"check --report --json failed: {rj.stderr}"
        j = json.loads(rj.stdout)
        pi = j["prover_info"]
        assert pi["builtin"] == "aion-lia-smt-v2" and pi["obligations_builtin"] == 3 and "z3_available" in pi, f"bad prover_info: {pi}"

        c = json.load(open(cert))
        assert c["prover_info"]["obligations_builtin"] == 3, f"cert missing prover_info: {c}"
        for o in c["obligations"]:
            assert o.get("solver") in ("builtin", "z3", "runtime"), f"obligation missing solver tier: {o}"
    print("GATE_163_OK: certs & `aionc check --report` expose per-obligation solver tier & explicit Z3 status")


if __name__ == "__main__":
    arg = sys.argv[1] if len(sys.argv) > 1 else "all"
    if arg in ("all", "161"):
        gate_161()
    if arg in ("all", "162"):
        gate_162()
    if arg in ("all", "163"):
        gate_163()
