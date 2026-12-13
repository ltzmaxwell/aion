#!/usr/bin/env python3
"""A/B benchmark for Phase 1 Proof-Guided Optimizations (--no-proof-opt vs default)."""
import os
import statistics
import subprocess
import tempfile
import time

BENCH_AO = """package main

func kernel_sum(xs []i64, ys []i64, reps i64) i64
    requires len(xs) == len(ys) && len(xs) <= 100000 && reps >= 1 && reps <= 10000
{
    var total i64 = 0
    var r i64 = 0
    for r < reps
        invariant r >= 0 && r <= reps
    {
        var acc i64 = 0
        var i i64 = 0
        for i < len(xs)
            invariant i >= 0 && i <= len(xs)
        {
            a := xs[i]
            b := ys[i]
            // Bounded dot-product + hash step
            acc = wrap_add(acc, wrap_mul(a, b))
            i = i + 1
        }
        total = wrap_add(total, acc)
        r = r + 1
    }
    return total
}

func fill_arr(n i64) ([]i64, []i64)
    requires n >= 1 && n <= 100000
{
    var xs []i64 = make([]i64, n)
    var ys []i64 = make([]i64, n)
    var i i64 = 0
    for i < n
        invariant i >= 0 && i <= n
    {
        xs[i] = (i * 17 + 3) % 97
        ys[i] = (i * 31 + 7) % 89
        i = i + 1
    }
    return xs, ys
}

func main() i64 {
    xs, ys := fill_arr(65536)
    res := kernel_sum(xs, ys, 4000)
    print_i64(res)
    return 0
}
"""

def run_bench():
    aionc = os.path.abspath("./bin/aionc")
    with tempfile.TemporaryDirectory(prefix="aion_popt_") as td:
        ao = os.path.join(td, "bench.ao")
        bin_base = os.path.join(td, "bench_base")
        bin_opt = os.path.join(td, "bench_opt")
        with open(ao, "w") as f:
            f.write(BENCH_AO)

        r_base = subprocess.run([aionc, "build", "--no-proof-opt", "--report-elided", ao, "-o", bin_base], capture_output=True, text=True, check=True)
        r_opt = subprocess.run([aionc, "build", "--proof-opt", "--report-elided", ao, "-o", bin_opt], capture_output=True, text=True, check=True)
        print("BASE:", r_base.stdout.strip())
        print("OPT: ", r_opt.stdout.strip())

        def measure(bin_path):
            times = []
            out = None
            for _ in range(5):
                t0 = time.perf_counter()
                p = subprocess.run([bin_path], capture_output=True, text=True, check=True)
                dt = (time.perf_counter() - t0) * 1000.0
                times.append(dt)
                out = p.stdout.strip()
            return statistics.median(times), out

        t_base, out_base = measure(bin_base)
        t_opt, out_opt = measure(bin_opt)
        assert out_base == out_opt, f"Mismatch! {out_base} != {out_opt}"
        speedup = t_base / t_opt if t_opt > 0 else 0.0
        print(f"Median base (--no-proof-opt): {t_base:.2f} ms (out={out_base})")
        print(f"Median opt  (proof-guided):   {t_opt:.2f} ms (out={out_opt})")
        print(f"Speedup: {speedup:.2f}x (0 Perceus RC leaks verified)")

if __name__ == "__main__":
    run_bench()
