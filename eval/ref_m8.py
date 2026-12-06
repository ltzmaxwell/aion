#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M8 (modular AD, bf16 autocast, rank-N tensors). Stdlib only."""
import math
import struct
import sys

BF16_FILE = "/tmp/aion_m8_bf16.bin"


def f32(v):
    return struct.unpack("<f", struct.pack("<f", v))[0]


def bf16_bits(v):
    # Round-to-nearest-even from f32 to the top 16 bits.
    u = struct.unpack("<I", struct.pack("<f", v))[0]
    return ((u + 0x7FFF + ((u >> 16) & 1)) >> 16) & 0xFFFF


def bf16(v):
    return struct.unpack("<f", struct.pack("<I", bf16_bits(v) << 16))[0]


def rmsnorm_grad_x(x, w, dout, eps):
    n = len(x)
    inv = 1.0 / math.sqrt(sum(v * v for v in x) / n + eps)
    dot = sum(dy * wi * xi for dy, wi, xi in zip(dout, w, x))
    s = inv * inv / n
    return [inv * (dy * wi - xi * s * dot) for xi, wi, dy in zip(x, w, dout)]


def exp_grad_nested():
    x = [0.5, -1.0, 2.0, 0.25]
    w = [1.0, 1.5, 0.5, 2.0]
    c = [1.0, -2.0, 0.5, 3.0]
    eps = 1e-6
    inv = 1.0 / math.sqrt(sum(v * v for v in x) / 4 + eps)
    loss = sum(ci * xi * inv * wi for xi, wi, ci in zip(x, w, c))
    return [loss] + rmsnorm_grad_x(x, w, c, eps)


BF16_W = [1.00390625, 1.01171875, 3.14159265, -0.1, 300.5, 0.001]


def exp_bf16():
    # Returns (exact values, f32 values with tol) in output order.
    exact = [bf16(f32(v)) for v in BF16_W]
    p = [f32(v) for v in (1.0, -0.5, 0.25, 2.0)]
    x = [f32(v) for v in (0.3, -0.7, 1.1, 0.9)]
    target, lr = f32(0.5), f32(0.001)
    losses = []
    for _ in range(4):
        pb = [bf16(v) for v in p]
        acc = 0.0
        for a, b in zip(pb, x):
            acc = f32(acc + f32(a * b))
        err = f32(acc - target)
        losses.append(f32(f32(0.5 * err) * err))
        p = [f32(pi - f32(f32(lr * err) * xi)) for pi, xi in zip(p, x)]
    pback = [bf16(v) for v in p]
    # Test-design sanity: the f32 master keeps updates that bf16 storage would round away.
    assert any(a != b for a, b in zip(p, pback))
    return exact, losses + p, pback


def exp_rank_n():
    B, T, D, N = 2, 3, 4, 2
    x = [[[f32(f32(b * 12 + t * 4 + d) * f32(0.1)) - 1.0 for d in range(D)] for t in range(T)] for b in range(B)]
    w = [[f32(d * 2 + n) * 0.25 - 0.5 for n in range(N)] for d in range(D)]
    y = [[[sum(x[b][t][d] * w[d][n] for d in range(D)) for n in range(N)] for t in range(T)] for b in range(B)]
    dw = [[sum(x[b][t][d] * y[b][t][n] for b in range(B) for t in range(T)) for n in range(N)] for d in range(D)]
    flat_y = [y[b][t][n] for b in range(B) for t in range(T) for n in range(N)]
    flat_dw = [dw[d][n] for d in range(D) for n in range(N)]
    return flat_y + flat_dw


def close(got, exp, tol):
    if len(got) != len(exp):
        print(f"len mismatch: got {len(got)} expected {len(exp)}", file=sys.stderr)
        return False
    for i, (a, b) in enumerate(zip(got, exp)):
        if not (abs(a - b) <= tol * max(1.0, abs(b))):
            print(f"idx {i}: got {a} expected {b}", file=sys.stderr)
            return False
    return True


if __name__ == "__main__":
    mode = sys.argv[1]
    got = [float(t) for t in sys.stdin.read().split()]
    if mode == "grad_nested":
        sys.exit(0 if close(got, exp_grad_nested(), 1e-5) else 1)
    elif mode == "bf16":
        exact, approx, pback = exp_bf16()
        if len(got) != len(exact) + len(approx) + len(pback):
            sys.exit(1)
        g_exact, g_approx, g_pback = got[:6], got[6:14], got[14:]
        if g_exact != exact or g_pback != pback or not close(g_approx, approx, 1e-6):
            print(f"exact got {g_exact} exp {exact}; pback got {g_pback} exp {pback}", file=sys.stderr)
            sys.exit(1)
        # Storage: 2 bytes per element, little-endian RNE bf16 bits.
        try:
            raw = open(BF16_FILE, "rb").read()
        except OSError:
            sys.exit(1)
        want = b"".join(struct.pack("<H", bf16_bits(f32(v))) for v in BF16_W)
        sys.exit(0 if raw == want else 1)
    elif mode == "rank_n":
        sys.exit(0 if close(got, exp_rank_n(), 1e-5) else 1)
    sys.exit(2)
