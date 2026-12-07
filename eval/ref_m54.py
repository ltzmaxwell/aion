#!/usr/bin/env python3
"""M54 Gates 167-168: Kernel-enforced Dir O_NOFOLLOW symlink sandbox & strict-caps gnovm/stdlib."""
import os
import subprocess
import sys
import tempfile

AIONC = "./bin/aionc"


def run_cmd(cmd, cwd=None):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, cwd=cwd)


def gate_167():
    """Gate 167: Dir rejects all 5 symlink-escape attacks via openat(O_NOFOLLOW) and passes valid ops (0 leaks)."""
    with tempfile.TemporaryDirectory(prefix="aion_m54_g167_") as td:
        sandbox = os.path.join(td, "sandbox")
        outside = os.path.join(td, "outside")
        os.makedirs(os.path.join(sandbox, "sub"), exist_ok=True)
        os.makedirs(outside, exist_ok=True)
        secret_file = os.path.join(outside, "secret.txt")
        with open(secret_file, "w") as f:
            f.write("TOP_SECRET")
        os.symlink(secret_file, os.path.join(sandbox, "evil_file"))
        os.symlink(outside, os.path.join(sandbox, "evil_dir"))

        # 1. Valid Dir operations (write_str, read_str, exists, sub, list, list_dir) -> 0 leaks
        ok_src = f"""
func main(os OS) i64 {{
    var d Dir = os.dir("{sandbox}")
    assert(d.exists("missing.txt") == 0)
    assert(d.write_str("sub/ok.txt", "safe-payload") == 0)
    assert(d.exists("sub/ok.txt") == 1)
    assert(d.read_str("sub/ok.txt") == "safe-payload")
    var entries []str = d.list_dir("sub")
    assert(len(entries) == 1)
    assert(entries[0] == "ok.txt")
    var missing []str = d.list_dir("does_not_exist")
    assert(len(missing) == 0)
    var sd Dir = d.sub("sub")
    assert(sd.read_str("ok.txt") == "safe-payload")
    return 0
}}
"""
        ok_ao = os.path.join(td, "dir_ok.ao")
        ok_bin = os.path.join(td, "dir_ok")
        with open(ok_ao, "w") as f:
            f.write(ok_src)
        rb = run_cmd([AIONC, "build", ok_ao, "-o", ok_bin])
        assert rb.returncode == 0, f"dir_ok build failed:\n{rb.stdout}\n{rb.stderr}"
        rr = run_cmd([ok_bin])
        assert rr.returncode == 0, f"dir_ok run failed (rc={rr.returncode}):\n{rr.stdout}\n{rr.stderr}"
        assert "leak detected" not in rr.stderr, rr.stderr

        # 2. All 5 symlink-escape operations MUST trap with "capability violation: symlink escapes Dir root"
        attacks = [
            ("read_file_symlink", 'var s str = d.read_str("evil_file")\n    return len(s)'),
            ("write_file_symlink", 'return d.write_str("evil_file", "pwn")'),
            ("read_dir_symlink", 'var s str = d.read_str("evil_dir/secret.txt")\n    return len(s)'),
            ("sub_dir_symlink", 'var sd Dir = d.sub("evil_dir")\n    return len(sd.list())'),
            ("list_dir_symlink", 'var xs []str = d.list_dir("evil_dir")\n    return len(xs)'),
        ]
        for name, body in attacks:
            src = f"""
func main(os OS) i64 {{
    var d Dir = os.dir("{sandbox}")
    {body}
}}
"""
            ao = os.path.join(td, f"{name}.ao")
            b = os.path.join(td, name)
            with open(ao, "w") as f:
                f.write(src)
            rb = run_cmd([AIONC, "build", ao, "-o", b])
            assert rb.returncode == 0, f"{name} build failed:\n{rb.stdout}\n{rb.stderr}"
            rr = run_cmd([b])
            assert rr.returncode != 0, f"{name}: symlink escape was NOT trapped!"
            combined = rr.stdout + rr.stderr
            assert "symlink escapes Dir root" in combined, f"{name}: unexpected output: {combined}"

        # Confirm secret file was NOT modified by write_file_symlink
        with open(secret_file) as f:
            assert f.read() == "TOP_SECRET", "outside secret file was overwritten!"

    print("GATE_167_OK")


def gate_168():
    """Gate 168: Strict-caps locked on packages/gnovm, apps/gnovm-runner, and all 13 pure stdlib packages."""
    # 1. Verify packages/gnovm/aion.mod enforces caps strict
    with open("packages/gnovm/aion.mod") as f:
        mod_txt = f.read()
    assert "caps strict" in mod_txt, "packages/gnovm/aion.mod missing `caps strict`"

    with tempfile.TemporaryDirectory(prefix="aion_m54_g168_") as td:
        avl_cert = os.path.join(td, "avl.cert.json")
        gnovm_cert = os.path.join(td, "gnovm.cert.json")
        r_avl = run_cmd([AIONC, "check", "--strict-caps", "--emit-cert", avl_cert, "src/stdlib/avl"])
        assert r_avl.returncode == 0, f"strict-caps avl failed:\n{r_avl.stdout}\n{r_avl.stderr}"

        r_gno = run_cmd([AIONC, "check", "--dep-cert", avl_cert, "--emit-cert", gnovm_cert, "packages/gnovm"])
        assert r_gno.returncode == 0, f"strict-caps packages/gnovm failed:\n{r_gno.stdout}\n{r_gno.stderr}"

        # 2. Verify apps/gnovm-runner builds with main(os OS) and runs a real Gno test cleanly
        runner_bin = os.path.join(td, "gnovm_strict")
        r_run = run_cmd([
            AIONC, "build",
            "--dep-cert", avl_cert,
            "--dep-cert", gnovm_cert,
            "apps/gnovm-runner/main.ao",
            "-o", runner_bin,
        ])
        assert r_run.returncode == 0, f"strict-caps gnovm-runner build failed:\n{r_run.stdout}\n{r_run.stderr}"
        r_exec = run_cmd([runner_bin, "run", "packages/gnovm/tests/files/a1.gno"])
        assert r_exec.returncode == 0, f"gnovm_strict run failed:\n{r_exec.stdout}\n{r_exec.stderr}"
        assert "leak detected" not in r_exec.stderr, r_exec.stderr

        # 3. Verify all 13 pure stdlib packages pass --strict-caps
        pure_stdlibs = [
            "strings", "strconv", "sort", "bigint", "hex", "base64",
            "time", "avl", "binary", "crypto", "encoding", "http", "ml",
        ]
        for pkg in pure_stdlibs:
            r_pkg = run_cmd([AIONC, "check", "--strict-caps", f"src/stdlib/{pkg}"])
            assert r_pkg.returncode == 0, f"strict-caps src/stdlib/{pkg} failed:\n{r_pkg.stdout}\n{r_pkg.stderr}"

    print("GATE_168_OK")


def main():
    if len(sys.argv) < 2:
        gate_167()
        gate_168()
        return
    if sys.argv[1] == "167":
        gate_167()
    elif sys.argv[1] == "168":
        gate_168()
    else:
        sys.exit(f"unknown gate: {sys.argv[1]}")


if __name__ == "__main__":
    main()
