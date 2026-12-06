#!/usr/bin/env python3
"""Immutable ground-truth numerical reference for Aion M6 (64x64x64 GEMM)."""
import sys


def det_mat(n, seed):
    out = []
    s = seed
    for _ in range(n):
        s = (1103515245 * s + 12345) & 0x7FFFFFFF
        out.append(((s % 1000) / 1000.0 - 0.5) * 0.5)
    return out


def matmul_64_summary():
    M, K, N = 64, 64, 64
    A = det_mat(M * K, 101)
    B = det_mat(K * N, 202)
    C = [0.0] * (M * N)
    for i in range(M):
        ai = i * K
        ci = i * N
        for k in range(K):
            aik = A[ai + k]
            bk = k * N
            for j in range(N):
                C[ci + j] += aik * B[bk + j]
    # Return first 4 elements + last element + total sum as compact fingerprint
    return [C[0], C[1], C[2], C[3], C[-1], sum(C)]


if __name__ == "__main__":
    mode = sys.argv[1]
    if mode == "matmul64":
        exp = matmul_64_summary()
        got = [float(x) for x in sys.stdin.read().strip().split()]
        if len(got) != len(exp):
            sys.exit(1)
        for a, b in zip(got, exp):
            if abs(a - b) > 1e-3:
                sys.exit(1)
        sys.exit(0)
    sys.exit(2)
