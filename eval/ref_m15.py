#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M15 (Metal GPU GEMM, tree-sum reduction, multi-target SwiGLU). Stdlib only.

Modes:
  tree_rmsnorm    check pass_35 stdin (first 16 floats of 256-dim RMSNorm x 4 rows)
  metal_nn      check pass_36 stdin (3 training losses + first 8 updated wq entries = 11 floats)
  swiglu          check pass_37 stdin (16 floats of SwiGLU kernel output)
"""
import math
import sys

sys.path.insert(0, "eval")
import ref_m13 as r13


def check_close(got, want, tol):
    assert len(got) == len(want), (len(got), len(want))
    md = max(abs(a - b) for a, b in zip(got, want))
    assert md <= tol, (md, got[:6], want[:6])


def check_tree_rmsnorm():
    got = [float(v) for v in sys.stdin.read().split()]
    D = 256
    eps = 1e-5
    want = []
    for row in range(4):
        x = [math.sin((row * 37 + i + 1) * 0.13) for i in range(D)]
        w = [0.75 + 0.5 * ((i % 7) / 6.0) for i in range(D)]
        ss = sum(v * v for v in x)
        r = 1.0 / math.sqrt(ss / D + eps)
        y = [x[i] * r * w[i] for i in range(D)]
        want.extend(y[:4])
    check_close(got, want, 1e-5)


def check_metal_nn():
    got = [float(v) for v in sys.stdin.read().split()]
    T, D, KV, FF, n_q, n_kv = 4, 8, 4, 12, 2, 1
    ps = [
        r13.init_mat(D, D, 101, 0.35),
        r13.init_mat(D, KV, 202, 0.35),
        r13.init_mat(D, KV, 303, 0.35),
        r13.init_mat(D, D, 404, 0.35),
        r13.init_mat(D, FF, 505, 0.35),
        r13.init_mat(D, FF, 606, 0.35),
        r13.init_mat(FF, D, 707, 0.35),
    ]
    ln1 = [1.0 + 0.05 * d for d in range(D)]
    ln2 = [1.0 - 0.04 * d for d in range(D)]
    x = [(t * D + d) * 0.07 - 0.8 for t in range(T) for d in range(D)]
    tgt = [((t * D + d) % 5) * 0.2 - 0.4 for t in range(T) for d in range(D)]

    losses = []
    lr = 0.25
    for _ in range(3):
        tp = r13.Tape()
        tps = [[tp.var(v) for v in p] for p in ps]
        tln1 = [tp.var(v) for v in ln1]
        tln2 = [tp.var(v) for v in ln2]
        tx = [tp.var(v) for v in x]
        ttgt = [tp.var(v) for v in tgt]
        y = r13.t_transformer_block(tp, tx, tln1, tps[0], tps[1], tps[2], tps[3], tln2, tps[4], tps[5], tps[6], T, D, KV, FF, n_q, n_kv)
        loss = tp.var(0.0)
        for i in range(T * D):
            diff = tp.sub(y[i], ttgt[i])
            loss = tp.add(loss, tp.mul(diff, diff))
        loss = tp.scale(loss, 0.5 / (T * D))
        tp.backward(loss)
        losses.append(tp.ops[loss][0])
        for k in range(7):
            for i in range(len(ps[k])):
                ps[k][i] -= lr * tp.ops[tps[k][i]][1]

    want = losses + ps[0][:8]
    check_close(got, want, 1e-4)


def check_swiglu():
    got = [float(v) for v in sys.stdin.read().split()]
    D = 16
    gate = [(i - 7) * 0.35 for i in range(D)]
    up = [0.5 + (i % 5) * 0.25 for i in range(D)]
    want = [(g / (1.0 + math.exp(-g))) * u for g, u in zip(gate, up)]
    check_close(got, want, 1e-5)


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "tree_rmsnorm":
        check_tree_rmsnorm()
    elif mode == "metal_nn":
        check_metal_nn()
    elif mode == "swiglu":
        check_swiglu()
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
