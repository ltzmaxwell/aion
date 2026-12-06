#!/usr/bin/env python3
"""Immutable ground-truth numerical reference for Aion M3 differential tests."""
import math
import sys

X = [1.0, -2.0, 3.0, -4.0]
W = [1.0, 1.5, 0.5, 2.0]
EPS = 1e-6


def rmsnorm_fwd(x, w, eps=EPS):
    mean_sq = sum(v * v for v in x) / len(x)
    inv_rms = 1.0 / math.sqrt(mean_sq + eps)
    return [v * inv_rms * wi for v, wi in zip(x, w)]


def rmsnorm_grad_x(x, w, dout, eps=EPS):
    n = len(x)
    mean_sq = sum(v * v for v in x) / n
    inv_rms = 1.0 / math.sqrt(mean_sq + eps)
    # y_i = x_i * inv_rms * w_i
    # dL/dx_i = inv_rms * (dout_i * w_i - x_i * (inv_rms^2 / n) * sum_j(dout_j * w_j * x_j))
    dot = sum(dy * wi * xi for dy, wi, xi in zip(dout, w, x))
    scale = (inv_rms * inv_rms) / n
    return [inv_rms * (dy * wi - xi * scale * dot) for xi, wi, dy in zip(x, w, dout)]


def adamw_step(p, g, m, v, step=1, lr=6e-4, beta1=0.9, beta2=0.95, wd=0.1, eps=1e-8):
    out_p = []
    for pi, gi, mi, vi in zip(p, g, m, v):
        m1 = beta1 * mi + (1.0 - beta1) * gi
        v1 = beta2 * vi + (1.0 - beta2) * (gi * gi)
        m_hat = m1 / (1.0 - beta1 ** step)
        v_hat = v1 / (1.0 - beta2 ** step)
        pi_new = pi - lr * wd * pi - lr * m_hat / (math.sqrt(v_hat) + eps)
        out_p.append(pi_new)
    return out_p


def check_close(got_str, expected, tol=1e-5):
    got = [float(tok) for tok in got_str.strip().split()]
    if len(got) != len(expected):
        print(f"len mismatch: got {len(got)} expected {len(expected)}", file=sys.stderr)
        return False
    for i, (a, b) in enumerate(zip(got, expected)):
        if abs(a - b) > tol:
            print(f"idx {i}: got {a} expected {b} diff {abs(a - b)}", file=sys.stderr)
            return False
    return True


if __name__ == "__main__":
    mode = sys.argv[1]
    got_text = sys.stdin.read()
    if mode == "rmsnorm":
        exp = rmsnorm_fwd(X, W)
    elif mode == "grad_rmsnorm":
        # Loss L = sum(y_i) => dout = [1, 1, 1, 1]
        exp = rmsnorm_grad_x(X, W, [1.0, 1.0, 1.0, 1.0])
    elif mode == "adamw":
        exp = adamw_step([1.0, -0.5, 0.25, 2.0], [0.1, -0.2, 0.05, -0.4], [0.0]*4, [0.0]*4, step=1)
    else:
        sys.exit(2)
    sys.exit(0 if check_close(got_text, exp) else 1)
