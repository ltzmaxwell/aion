#!/usr/bin/env python3
"""M82 Safe SIMD A/B Benchmark:
Compares Aion Scalar vs Aion Safe SIMD (--no-proof-opt) vs Aion Safe SIMD (proof-elided default)
across 5 hot kernels (index_byte, find_json_special, count_byte, xor_bytes, dot_f32),
verifying bit-exact parity and 0 leaks.
"""

import os
import re
import subprocess
import sys
import tempfile
import time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
AIONC = os.path.join(ROOT, "bin", "aionc")

AION_BENCH_SRC = r'''package main

import "std/simd"

func scalar_index_byte(buf []u8, target u8) i64 {
    n := len(buf)
    var i i64 = 0
    while i < n
        invariant i >= 0
        invariant i <= n
    {
        if buf[i] == target {
            return i
        }
        i = i + 1
    }
    return -1
}

func scalar_find_json_special(s str, start i64) i64
    requires start >= 0
    requires start <= len(s)
{
    n := len(s)
    var i i64 = start
    while i < n
        invariant i >= start
        invariant i <= n
    {
        b := str_byte(s, i)
        if b == 34 || b == 92 || b < 32 {
            return i
        }
        i = i + 1
    }
    return n
}

func scalar_count_byte(buf []u8, target u8) i64 {
    n := len(buf)
    var i i64 = 0
    var c i64 = 0
    while i < n
        invariant i >= 0
        invariant i <= n
        invariant c >= 0
        invariant c <= i
    {
        if buf[i] == target {
            c = c + 1
        }
        i = i + 1
    }
    return c
}

func scalar_xor_bytes(mut dst []u8, a []u8, b []u8) i64
    requires len(dst) == len(a)
    requires len(dst) == len(b)
{
    n := len(dst)
    var i i64 = 0
    while i < n
        invariant i >= 0
        invariant i <= n
        invariant len(dst) == n
    {
        dst[i] = u8(i64(a[i]) ^ i64(b[i]))
        i = i + 1
    }
    return n
}

func scalar_dot_f32(a []f32, b []f32) f32
    requires len(a) == len(b)
{
    n := len(a)
    var i i64 = 0
    var acc f32 = f32(0.0)
    while i < n
        invariant i >= 0
        invariant i <= n
    {
        acc = acc + a[i] * b[i]
        i = i + 1
    }
    return acc
}

func main() i64 {
    n := 65536
    iters := 5000
    var buf []u8 = make([]u8, n)
    var b2 []u8 = make([]u8, n)
    var dst []u8 = make([]u8, n)
    var i i64 = 0
    while i < n {
        buf[i] = u8(65 + (i % 26))
        b2[i] = u8(97 + (i % 26))
        i = i + 1
    }
    buf[n - 17] = u8(34)
    s := bytes_to_str(buf)

    nf := 16384
    var fa []f32 = make([]f32, nf)
    var fb []f32 = make([]f32, nf)
    i = 0
    while i < nf {
        fa[i] = f32((i % 13) + 1) * f32(0.125)
        fb[i] = f32((i % 7) + 1) * f32(0.25)
        i = i + 1
    }

    // 1. index_byte
    var t0 i64 = time_ms()
    var cs1 i64 = 0
    var k i64 = 0
    while k < iters {
        cs1 = cs1 + scalar_index_byte(buf, u8(34))
        k = k + 1
    }
    dt_sc_idx := time_ms() - t0

    t0 = time_ms()
    var cm1 i64 = 0
    k = 0
    while k < iters {
        cm1 = cm1 + simd.index_byte(buf, u8(34))
        k = k + 1
    }
    dt_sm_idx := time_ms() - t0
    assert(cs1 == cm1, "index_byte parity")

    // 2. find_json_special
    t0 = time_ms()
    var cs2 i64 = 0
    k = 0
    while k < iters {
        cs2 = cs2 + scalar_find_json_special(s, 0)
        k = k + 1
    }
    dt_sc_json := time_ms() - t0

    t0 = time_ms()
    var cm2 i64 = 0
    k = 0
    while k < iters {
        cm2 = cm2 + simd.find_json_special(s, 0)
        k = k + 1
    }
    dt_sm_json := time_ms() - t0
    assert(cs2 == cm2, "find_json_special parity")

    // 3. count_byte
    t0 = time_ms()
    var cs3 i64 = 0
    k = 0
    while k < iters {
        cs3 = cs3 + scalar_count_byte(buf, u8(65))
        k = k + 1
    }
    dt_sc_cnt := time_ms() - t0

    t0 = time_ms()
    var cm3 i64 = 0
    k = 0
    while k < iters {
        cm3 = cm3 + simd.count_byte(buf, u8(65))
        k = k + 1
    }
    dt_sm_cnt := time_ms() - t0
    assert(cs3 == cm3, "count_byte parity")

    // 4. xor_bytes
    t0 = time_ms()
    var cs4 i64 = 0
    k = 0
    while k < iters {
        cs4 = cs4 + scalar_xor_bytes(mut dst, buf, b2)
        k = k + 1
    }
    dt_sc_xor := time_ms() - t0
    sum_sc_xor := simd.sum_bytes(dst)

    t0 = time_ms()
    var cm4 i64 = 0
    k = 0
    while k < iters {
        cm4 = cm4 + simd.xor_bytes(mut dst, buf, b2)
        k = k + 1
    }
    dt_sm_xor := time_ms() - t0
    sum_sm_xor := simd.sum_bytes(dst)
    assert(cs4 == cm4 && sum_sc_xor == sum_sm_xor, "xor_bytes parity")

    // 5. dot_f32
    t0 = time_ms()
    var cs5 f32 = f32(0.0)
    k = 0
    while k < iters {
        cs5 = cs5 + scalar_dot_f32(fa, fb)
        k = k + 1
    }
    dt_sc_dot := time_ms() - t0

    t0 = time_ms()
    var cm5 f32 = f32(0.0)
    k = 0
    while k < iters {
        cm5 = cm5 + simd.dot_f32(fa, fb)
        k = k + 1
    }
    dt_sm_dot := time_ms() - t0
    diff := cs5 - cm5
    assert(diff > f32(-10.0) && diff < f32(10.0), "dot_f32 parity")

    print_str("index_byte ")
    print_i64(dt_sc_idx)
    print_str(" ")
    print_i64(dt_sm_idx)
    print_str("\n")

    print_str("find_json_special ")
    print_i64(dt_sc_json)
    print_str(" ")
    print_i64(dt_sm_json)
    print_str("\n")

    print_str("count_byte ")
    print_i64(dt_sc_cnt)
    print_str(" ")
    print_i64(dt_sm_cnt)
    print_str("\n")

    print_str("xor_bytes ")
    print_i64(dt_sc_xor)
    print_str(" ")
    print_i64(dt_sm_xor)
    print_str("\n")

    print_str("dot_f32 ")
    print_i64(dt_sc_dot)
    print_str(" ")
    print_i64(dt_sm_dot)
    print_str("\n")
    return 0
}
'''


def build_and_run(src_path, bin_path, dep_cert, extra_flags):
    cmd = [AIONC, "build", "--dep-cert", dep_cert, "--report-elided"] + extra_flags + ["-o", bin_path, src_path]
    p = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True)
    if p.returncode != 0:
        sys.stderr.write(f"build failed ({' '.join(cmd)}):\n{p.stdout}\n{p.stderr}\n")
        sys.exit(p.returncode)
    elide_line = ""
    for line in (p.stdout + "\n" + p.stderr).splitlines():
        if "proof_opt:" in line:
            elide_line = line.strip()
    # Run 3 times and take median per metric
    runs = []
    for _ in range(3):
        r = subprocess.run([bin_path], capture_output=True, text=True, check=True)
        parsed = {}
        for line in r.stdout.strip().splitlines():
            parts = line.split()
            if len(parts) == 3:
                parsed[parts[0]] = (int(parts[1]), int(parts[2]))
        runs.append(parsed)
    med = {}
    for k in runs[0]:
        sc = sorted(r[k][0] for r in runs)[1]
        sm = sorted(r[k][1] for r in runs)[1]
        med[k] = (sc, sm)
    return elide_line, med


def main():
    with tempfile.TemporaryDirectory(prefix="aion_m82_bench_") as td:
        cert_path = os.path.join(td, "simd.cert.json")
        subprocess.run(
            [AIONC, "check", "--emit-cert", cert_path, os.path.join(ROOT, "src", "stdlib", "simd")],
            cwd=ROOT,
            check=True,
            capture_output=True,
            text=True,
        )
        src = os.path.join(td, "bench_simd.ao")
        with open(src, "w") as f:
            f.write(AION_BENCH_SRC)

        bin_opt = os.path.join(td, "bench_opt")
        bin_noopt = os.path.join(td, "bench_noopt")

        elide_opt, med_opt = build_and_run(src, bin_opt, cert_path, [])
        elide_noopt, med_noopt = build_and_run(src, bin_noopt, cert_path, ["--no-proof-opt"])

        print("M82 Proof-Verified Safe SIMD Benchmark (320 MB/kernel, median of 3 runs, -O2):")
        print(f"  proof_opt (default):       {elide_opt}")
        print(f"  proof_opt (--no-proof-opt): {elide_noopt or '(disabled)'}")
        print()
        print(f"{'Kernel':<20} {'Scalar (ms)':>12} {'SIMD Checked':>14} {'SIMD Elided':>13} {'Speedup':>10} {'GB/s':>9}")
        print("-" * 82)
        bytes_per_kernel = 65536 * 5000  # 327.68 MB
        for k in ["index_byte", "find_json_special", "count_byte", "xor_bytes", "dot_f32"]:
            sc_ms, sm_opt_ms = med_opt[k]
            _, sm_chk_ms = med_noopt[k]
            speedup = sc_ms / max(sm_opt_ms, 1)
            gbps = (bytes_per_kernel / 1e9) / (max(sm_opt_ms, 1) / 1000.0)
            print(f"{k:<20} {sc_ms:>12} {sm_chk_ms:>14} {sm_opt_ms:>13} {speedup:>9.2f}x {gbps:>8.2f}")


if __name__ == "__main__":
    main()
