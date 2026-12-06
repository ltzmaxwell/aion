#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M10 (Metal dispatch, differentiable matmul, 4-layer Transformer). Stdlib only.

Modes (program stdout on stdin; exit 0 = pass):
  metal    pass_22: 24 floats [sum(act_r), act_r[0], act_r[255]] for 8 rows of RMSNorm -> SiLU-gate
  gradmm   pass_23: line 1 = loss, line 2 = 4096 grads of a SiLU MLP built from two matmul_f32 calls
  llm4    pass_24: 6 losses of a 4-layer Transformer (matmul_f32 projections) trained 5 AdamW steps
"""
import math
import struct
import sys


def f32(v):
    return struct.unpack("<f", struct.pack("<f", v))[0]


def fill_det(n, seed, scale, bias=0.0):
    # Mirrors the .ao helpers: every op rounded to f32 like the C backend.
    out, s = [], seed
    for _ in range(n):
        s = (1103515245 * s + 12345) % 2147483648
        frac = f32(f32(s % 1000) / f32(1000.0))
        out.append(f32(f32(f32(frac - 0.5) * f32(scale)) + f32(bias)))
    return out


def close(got, want, rel, abs_tol):
    return abs(got - want) <= abs_tol + rel * abs(want)


def silu(v):
    return v / (1.0 + math.exp(-v))


# ---------------------------------------------------------------- metal
def exp_metal():
    R, D = 8, 256
    xs = fill_det(R * D, 11, 4.0)
    w = fill_det(D, 22, 1.0, 1.0)
    gate = fill_det(D, 33, 2.0)
    out = []
    for r in range(R):
        row = xs[r * D:(r + 1) * D]
        inv = 1.0 / math.sqrt(sum(v * v for v in row) / D + 1e-6)
        act = [silu(row[i] * inv * w[i]) * gate[i] for i in range(D)]
        out += [sum(act), act[0], act[D - 1]]
    return out


def check_metal(vals):
    want = exp_metal()
    assert len(vals) == len(want), "expected 24 floats"
    for g, w in zip(vals, want):
        assert close(g, w, 1e-4, 1e-4), (g, w)


# ---------------------------------------------------------------- gradmm
GM, GD, GF = 16, 32, 64  # x[M,D] @ w1[D,F] -> silu -> @ w2[F,D]


def matmul(a, b, m, k, n):
    out = [0.0] * (m * n)
    for i in range(m):
        arow = a[i * k:(i + 1) * k]
        for j in range(n):
            out[i * n + j] = sum(arow[p] * b[p * n + j] for p in range(k))
    return out


def exp_gradmm():
    M, D, F = GM, GD, GF
    params = fill_det(2 * D * F, 99, 0.4)
    x = [((i * 37) % 17 - 8) * 0.0625 for i in range(M * D)]
    w1, w2 = params[:D * F], params[D * F:]
    h = matmul(x, w1, M, D, F)
    a = [silu(v) for v in h]
    y = matmul(a, w2, M, F, D)
    n = M * D
    loss = sum((y[i] - x[i]) ** 2 for i in range(n)) / n
    dy = [2.0 * (y[i] - x[i]) / n for i in range(n)]
    dw2 = [sum(a[m * F + f] * dy[m * D + d] for m in range(M)) for f in range(F) for d in range(D)]
    da = [sum(dy[m * D + d] * w2[f * D + d] for d in range(D)) for m in range(M) for f in range(F)]
    dh = []
    for i, v in enumerate(h):
        s = 1.0 / (1.0 + math.exp(-v))
        dh.append(da[i] * (s + v * s * (1.0 - s)))
    dw1 = [sum(x[m * D + d] * dh[m * F + f] for m in range(M)) for d in range(D) for f in range(F)]
    return loss, dw1 + dw2


def check_gradmm(text):
    lines = [l for l in text.strip().splitlines() if l.strip()]
    assert len(lines) == 2, "expected 2 lines"
    loss = [float(v) for v in lines[0].split()]
    grads = [float(v) for v in lines[1].split()]
    want_loss, want_g = exp_gradmm()
    assert len(loss) == 1 and close(loss[0], want_loss, 1e-4, 1e-6), (loss, want_loss)
    assert len(grads) == len(want_g), "expected 4096 grads"
    for i, (g, w) in enumerate(zip(grads, want_g)):
        assert close(g, w, 1e-3, 2e-6), (i, g, w)


# ---------------------------------------------------------------- llm4
V, T, D, H, DH, F, L = 64, 32, 64, 4, 16, 128, 4
LSZ = 4 * D * D + 2 * DH + D * F + F * D  # 32800
FINAL_G = V * D + L * LSZ  # 135296
LM_HEAD = FINAL_G + D  # 135360
P = LM_HEAD + D * V  # 139456
STEPS = 6
# Same model with every matmul_f32 written as scalar loops, differentiated by the M8 tape grad_x (f32).
# loss0 is also pinned independently by the f64 forward below.
LLM4_TRAJ = [4.6187987327575684, 3.1046388149261475, 1.997504711151123,
              1.4037001132965088, 0.96743690967559814, 0.64959841966629028]


def llm4_tokens():
    return [(t * t * 5 + t * 3 + 1) % V for t in range(T + 1)]


def llm4_params():
    p = fill_det(P, 77, 0.4)
    for l in range(L):
        base = V * D + l * LSZ + 4 * D * D
        for i in range(2 * DH):
            p[base + i] = 1.0
    for i in range(D):
        p[FINAL_G + i] = 1.0
    return p


def rmsnorm_rows(x, n, d, gain=None, eps=1e-6):
    out = []
    for t in range(n):
        row = x[t * d:(t + 1) * d]
        inv = 1.0 / math.sqrt(sum(v * v for v in row) / d + eps)
        out += [row[i] * inv * (gain[i] if gain else 1.0) for i in range(d)]
    return out


def llm4_loss(p):
    tok = llm4_tokens()
    rs = 1.0 / math.sqrt(2.0 * L)
    isd = 1.0 / math.sqrt(DH)
    x = []
    for t in range(T):
        x += p[tok[t] * D:(tok[t] + 1) * D]
    for l in range(L):
        b = V * D + l * LSZ
        wq, wk, wv, wo = (p[b + i * D * D:b + (i + 1) * D * D] for i in range(4))
        qg = p[b + 4 * D * D:b + 4 * D * D + DH]
        kg = p[b + 4 * D * D + DH:b + 4 * D * D + 2 * DH]
        w1 = p[b + 4 * D * D + 2 * DH:b + 4 * D * D + 2 * DH + D * F]
        w2 = p[b + 4 * D * D + 2 * DH + D * F:b + LSZ]
        xn = rmsnorm_rows(x, T, D)
        q, k, v = matmul(xn, wq, T, D, D), matmul(xn, wk, T, D, D), matmul(xn, wv, T, D, D)
        q = rmsnorm_rows(q, T * H, DH, qg)
        k = rmsnorm_rows(k, T * H, DH, kg)
        attn = [0.0] * (T * D)
        for h in range(H):
            s = h * DH
            for t in range(T):
                sc = [sum(q[t * D + s + d] * k[j * D + s + d] for d in range(DH)) * isd for j in range(t + 1)]
                mx = max(sc)
                e = [math.exp(c - mx) for c in sc]
                den = sum(e)
                for d in range(DH):
                    attn[t * D + s + d] = sum(e[j] / den * v[j * D + s + d] for j in range(t + 1))
        o = matmul(attn, wo, T, D, D)
        x = [x[i] + rs * o[i] for i in range(T * D)]
        xn2 = rmsnorm_rows(x, T, D)
        act = [silu(u) for u in matmul(xn2, w1, T, D, F)]
        m = matmul(act, w2, T, F, D)
        x = [x[i] + rs * m[i] for i in range(T * D)]
    hn = rmsnorm_rows(x, T, D, p[FINAL_G:FINAL_G + D])
    logits = matmul(hn, p[LM_HEAD:LM_HEAD + D * V], T, D, V)
    total = 0.0
    for t in range(T):
        row = logits[t * V:(t + 1) * V]
        mx = max(row)
        total += mx + math.log(sum(math.exp(c - mx) for c in row)) - row[tok[t + 1]]
    return total / T


def check_llm4(vals):
    assert len(vals) == STEPS, "expected 6 losses"
    assert all(v == v and v > 0.0 for v in vals), "non-finite loss"
    assert close(vals[0], llm4_loss(llm4_params()), 0.0, 2e-4), (vals[0], "f64 forward mismatch")
    for a, b in zip(vals, vals[1:]):
        assert b < a, "loss must strictly decrease"
    for g, w in zip(vals, LLM4_TRAJ):
        assert close(g, w, 1e-2, 0.0), (g, w, "off the reference trajectory")


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    text = sys.stdin.read()
    try:
        if mode == "metal":
            check_metal([float(v) for v in text.split()])
        elif mode == "gradmm":
            check_gradmm(text)
        elif mode == "llm4":
            check_llm4([float(v) for v in text.split()])
        elif mode == "llm4-loss0":
            print(f"{llm4_loss(llm4_params()):.9f}")
        else:
            sys.exit(2)
    except (AssertionError, ValueError) as e:
        print(f"FAIL {mode}: {e}", file=sys.stderr)
        sys.exit(1)
    sys.exit(0)


if __name__ == "__main__":
    main()
