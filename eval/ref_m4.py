#!/usr/bin/env python3
"""Immutable ground-truth numerical reference for Aion M4 (Mini-LLM)."""
import math
import sys

# Deterministic tiny Transformer geometry: Vocab=8, Seq T=4, D=8, Heads H=2, Dh=4
V, T, D, H, DH = 8, 4, 8, 2, 4
EPS = 1e-6


def det_weights(n, seed):
    # Deterministic small pseudo-random weights in [-0.25, 0.25]
    out = []
    s = seed
    for _ in range(n):
        s = (1103515245 * s + 12345) & 0x7FFFFFFF
        val = ((s % 1000) / 1000.0 - 0.5) * 0.5
        out.append(val)
    return out


def rmsnorm_vec(x, w, eps=EPS):
    msq = sum(v * v for v in x) / len(x)
    inv = 1.0 / math.sqrt(msq + eps)
    return [v * inv * wi for v, wi in zip(x, w)]


def matvec(x, w, rows, cols):
    # x: [cols], w: [rows * cols] row-major -> [rows]
    out = []
    for r in range(rows):
        base = r * cols
        out.append(sum(x[c] * w[base + c] for c in range(cols)))
    return out


def qknorm_causal_attn(x_flat, wq, wk, wv, q_g, k_g):
    # x_flat: [T*D], wq/wk/wv: [D*D], q_g/k_g: [DH]
    Q = [matvec(x_flat[t * D:(t + 1) * D], wq, D, D) for t in range(T)]
    K = [matvec(x_flat[t * D:(t + 1) * D], wk, D, D) for t in range(T)]
    V_mat = [matvec(x_flat[t * D:(t + 1) * D], wv, D, D) for t in range(T)]

    # Per-head QK-Norm
    for t in range(T):
        for h in range(H):
            s = h * DH
            Q[t][s:s + DH] = rmsnorm_vec(Q[t][s:s + DH], q_g)
            K[t][s:s + DH] = rmsnorm_vec(K[t][s:s + DH], k_g)

    out = [0.0] * (T * D)
    inv_sqrt_dh = 1.0 / math.sqrt(float(DH))
    for h in range(H):
        s = h * DH
        for t in range(T):
            scores = []
            for j in range(t + 1):
                dot = sum(Q[t][s + k] * K[j][s + k] for k in range(DH))
                scores.append(dot * inv_sqrt_dh)
            m = max(scores)
            exps = [math.exp(sc - m) for sc in scores]
            denom = sum(exps)
            probs = [e / denom for e in exps]
            for k in range(DH):
                out[t * D + s + k] = sum(probs[j] * V_mat[j][s + k] for j in range(t + 1))
    return out


def nn_forward_loss(params, tokens, targets):
    # Parameter layout (flat vector):
    # emb: V*D (64), wq: D*D (64), wk: D*D (64), wv: D*D (64), wo: D*D (64),
    # q_g: DH (4), k_g: DH (4), ln_w: D (8), lm_head: V*D (64) -> total 396 floats
    off = 0
    emb = params[off:off + V * D]; off += V * D
    wq = params[off:off + D * D]; off += D * D
    wk = params[off:off + D * D]; off += D * D
    wv = params[off:off + D * D]; off += D * D
    wo = params[off:off + D * D]; off += D * D
    q_g = params[off:off + DH]; off += DH
    k_g = params[off:off + DH]; off += DH
    ln_w = params[off:off + D]; off += D
    lm_head = params[off:off + V * D]; off += V * D

    x = []
    for tok in tokens:
        x.extend(emb[tok * D:(tok + 1) * D])

    attn = qknorm_causal_attn(x, wq, wk, wv, q_g, k_g)
    # Residual projection scaled by 1/sqrt(2) (Transformer style)
    res_scale = 1.0 / math.sqrt(2.0)
    h = []
    for t in range(T):
        proj = matvec(attn[t * D:(t + 1) * D], wo, D, D)
        for d in range(D):
            h.append(x[t * D + d] + res_scale * proj[d])

    # Final RMSNorm + LM Head + Mean Cross-Entropy
    total_loss = 0.0
    for t in range(T):
        hn = rmsnorm_vec(h[t * D:(t + 1) * D], ln_w)
        logits = matvec(hn, lm_head, V, D)
        m = max(logits)
        lse = m + math.log(sum(math.exp(z - m) for z in logits))
        total_loss += (lse - logits[targets[t]])
    return total_loss / float(T)


def llm_train_10_steps():
    # Initialize deterministic weights (ones for norm scales)
    emb = det_weights(V * D, 11)
    wq = det_weights(D * D, 22)
    wk = det_weights(D * D, 33)
    wv = det_weights(D * D, 44)
    wo = det_weights(D * D, 55)
    q_g = [1.0] * DH
    k_g = [1.0] * DH
    ln_w = [1.0] * D
    lm_head = det_weights(V * D, 66)
    params = emb + wq + wk + wv + wo + q_g + k_g + ln_w + lm_head

    tokens = [0, 1, 2, 3]
    targets = [1, 2, 3, 0]

    n = len(params)
    m = [0.0] * n
    v = [0.0] * n
    lr, beta1, beta2, wd, eps = 0.05, 0.9, 0.95, 0.1, 1e-8
    fd_eps = 1e-5

    losses = []
    for step in range(1, 11):
        loss = nn_forward_loss(params, tokens, targets)
        losses.append(loss)
        # Central-difference ground-truth gradient (exact to ~1e-10 in f64)
        grads = [0.0] * n
        for i in range(n):
            orig = params[i]
            params[i] = orig + fd_eps
            lp = nn_forward_loss(params, tokens, targets)
            params[i] = orig - fd_eps
            lm = nn_forward_loss(params, tokens, targets)
            params[i] = orig
            grads[i] = (lp - lm) / (2.0 * fd_eps)
        b1_corr = 1.0 - (beta1 ** step)
        b2_corr = 1.0 - (beta2 ** step)
        for i in range(n):
            g = grads[i]
            m[i] = beta1 * m[i] + (1.0 - beta1) * g
            v[i] = beta2 * v[i] + (1.0 - beta2) * (g * g)
            m_hat = m[i] / b1_corr
            v_hat = v[i] / b2_corr
            params[i] = params[i] - lr * wd * params[i] - lr * m_hat / (math.sqrt(v_hat) + eps)
    return losses


def check_close(got_str, expected, tol):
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
    if mode == "--self-test":
        losses = llm_train_10_steps()
        print("losses:", " ".join(f"{x:.6f}" for x in losses))
        assert losses[-1] < losses[0] * 0.5, f"did not converge: {losses[0]} -> {losses[-1]}"
        sys.exit(0)
    got_text = sys.stdin.read()
    if mode == "qknorm_attn":
        x = det_weights(T * D, 11)
        wq = det_weights(D * D, 22)
        wk = det_weights(D * D, 33)
        wv = det_weights(D * D, 44)
        exp = qknorm_causal_attn(x, wq, wk, wv, [1.0] * DH, [1.0] * DH)
        sys.exit(0 if check_close(got_text, exp, 1e-5) else 1)
    elif mode == "llm_train":
        exp = llm_train_10_steps()
        ok = check_close(got_text, exp, 1e-4)
        got = [float(tok) for tok in got_text.strip().split()] if ok else []
        if ok and got[-1] < got[0] * 0.5:
            sys.exit(0)
        sys.exit(1)
    sys.exit(2)
