#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M13 (Full Transformer Transformer stack + value_and_grads). Stdlib only.

Modes:
  prep                                  create /tmp/aion_m13_shard.bin (64 u16 tokens)
  gqa_swiglu_vjp                        print loss + all 480 grads for pass_29 (481 floats)
  train_gen                             print 8 step losses + reload_loss + 4 gen tokens (13 values)
  bench                                 verify pass_31 stdin (6 losses: decreasing + exact step-0 parity)
  nncert <nn.cert.json>             verify package certificate of packages/nn
  traincert <main.cert> <ml.cert> <nn.cert>
                                        verify pass_30 cert pins both ml and nn
"""
import json
import math
import os
import struct
import sys


# ---- Tiny pure-Python reverse-mode autodiff engine (f64) ----
class Tape:
    def __init__(self):
        self.ops = []  # (val, adj, op, a, b, aux)

    def var(self, v):
        idx = len(self.ops)
        self.ops.append([float(v), 0.0, 0, -1, -1, 0.0])
        return idx

    def add(self, a, b):
        idx = len(self.ops)
        self.ops.append([self.ops[a][0] + self.ops[b][0], 0.0, 1, a, b, 0.0])
        return idx

    def sub(self, a, b):
        idx = len(self.ops)
        self.ops.append([self.ops[a][0] - self.ops[b][0], 0.0, 2, a, b, 0.0])
        return idx

    def mul(self, a, b):
        idx = len(self.ops)
        self.ops.append([self.ops[a][0] * self.ops[b][0], 0.0, 3, a, b, 0.0])
        return idx

    def div(self, a, b):
        idx = len(self.ops)
        self.ops.append([self.ops[a][0] / self.ops[b][0], 0.0, 4, a, b, 0.0])
        return idx

    def scale(self, a, c):
        idx = len(self.ops)
        self.ops.append([self.ops[a][0] * c, 0.0, 5, a, -1, float(c)])
        return idx

    def addc(self, a, c):
        idx = len(self.ops)
        self.ops.append([self.ops[a][0] + c, 0.0, 6, a, -1, float(c)])
        return idx

    def rsqrt(self, a):
        v = 1.0 / math.sqrt(self.ops[a][0])
        idx = len(self.ops)
        self.ops.append([v, 0.0, 7, a, -1, 0.0])
        return idx

    def exp(self, a):
        v = math.exp(self.ops[a][0])
        idx = len(self.ops)
        self.ops.append([v, 0.0, 8, a, -1, 0.0])
        return idx

    def log(self, a):
        v = math.log(self.ops[a][0])
        idx = len(self.ops)
        self.ops.append([v, 0.0, 9, a, -1, 0.0])
        return idx

    def neg(self, a):
        idx = len(self.ops)
        self.ops.append([-self.ops[a][0], 0.0, 10, a, -1, 0.0])
        return idx

    def backward(self, root):
        ops = self.ops
        ops[root][1] = 1.0
        for i in range(root, -1, -1):
            val, g, op, a, b, aux = ops[i]
            if g == 0.0 or op == 0:
                continue
            if op == 1:
                ops[a][1] += g
                ops[b][1] += g
            elif op == 2:
                ops[a][1] += g
                ops[b][1] -= g
            elif op == 3:
                ops[a][1] += g * ops[b][0]
                ops[b][1] += g * ops[a][0]
            elif op == 4:
                bv = ops[b][0]
                ops[a][1] += g / bv
                ops[b][1] -= g * val / bv
            elif op == 5:
                ops[a][1] += g * aux
            elif op == 6:
                ops[a][1] += g
            elif op == 7:
                ops[a][1] += g * (-0.5 * val * val * val)
            elif op == 8:
                ops[a][1] += g * val
            elif op == 9:
                ops[a][1] += g / ops[a][0]
            elif op == 10:
                ops[a][1] -= g


def t_matmul(tp, a, b, M, K, N):
    out = [0] * (M * N)
    for m in range(M):
        for n in range(N):
            acc = tp.var(0.0)
            for k in range(K):
                acc = tp.add(acc, tp.mul(a[m * K + k], b[k * N + n]))
            out[m * N + n] = acc
    return out


def t_rmsnorm_2d(tp, x, g, T, D, eps=1e-5):
    out = [0] * (T * D)
    inv_d = 1.0 / D
    for t in range(T):
        ss = tp.var(0.0)
        for d in range(D):
            v = x[t * D + d]
            ss = tp.add(ss, tp.mul(v, v))
        r = tp.rsqrt(tp.addc(tp.scale(ss, inv_d), eps))
        for d in range(D):
            out[t * D + d] = tp.mul(tp.mul(x[t * D + d], r), g[d])
    return out


def t_causal_gqa_attn(tp, x, wq, wk, wv, wo, T, D, KV, n_q, n_kv):
    dh = D // n_q
    group = n_q // n_kv
    half = dh // 2
    eps = 1e-5
    inv_dh = 1.0 / dh
    scale = 1.0 / math.sqrt(dh)

    q_lin = t_matmul(tp, x, wq, T, D, D)
    k_lin = t_matmul(tp, x, wk, T, D, KV)
    v_lin = t_matmul(tp, x, wv, T, D, KV)

    # Precompute RoPE cos/sin for dh
    freqs = [1.0 / (10000.0 ** ((2.0 * i) / dh)) for i in range(half)]

    # QK-Norm + RoPE on Q
    q_rot = [0] * (T * D)
    for t in range(T):
        for h in range(n_q):
            base_off = t * D + h * dh
            ss = tp.var(0.0)
            for d in range(dh):
                v = q_lin[base_off + d]
                ss = tp.add(ss, tp.mul(v, v))
            r = tp.rsqrt(tp.addc(tp.scale(ss, inv_dh), eps))
            qn = [tp.mul(q_lin[base_off + d], r) for d in range(dh)]
            for i in range(half):
                ang = t * freqs[i]
                c = math.cos(ang)
                s = math.sin(ang)
                q_rot[base_off + i] = tp.sub(tp.scale(qn[i], c), tp.scale(qn[i + half], s))
                q_rot[base_off + i + half] = tp.add(tp.scale(qn[i], s), tp.scale(qn[i + half], c))

    # QK-Norm + RoPE on K
    k_rot = [0] * (T * KV)
    for t in range(T):
        for h in range(n_kv):
            base_off = t * KV + h * dh
            ss = tp.var(0.0)
            for d in range(dh):
                v = k_lin[base_off + d]
                ss = tp.add(ss, tp.mul(v, v))
            r = tp.rsqrt(tp.addc(tp.scale(ss, inv_dh), eps))
            kn = [tp.mul(k_lin[base_off + d], r) for d in range(dh)]
            for i in range(half):
                ang = t * freqs[i]
                c = math.cos(ang)
                s = math.sin(ang)
                k_rot[base_off + i] = tp.sub(tp.scale(kn[i], c), tp.scale(kn[i + half], s))
                k_rot[base_off + i + half] = tp.add(tp.scale(kn[i], s), tp.scale(kn[i + half], c))

    # Causal GQA attention
    attn_cat = [0] * (T * D)
    for h in range(n_q):
        kvh = h // group
        for i in range(T):
            scores = []
            max_s = -1e30
            for j in range(i + 1):
                dot = tp.var(0.0)
                for d in range(dh):
                    dot = tp.add(dot, tp.mul(q_rot[i * D + h * dh + d], k_rot[j * KV + kvh * dh + d]))
                sc = tp.scale(dot, scale)
                scores.append(sc)
                if tp.ops[sc][0] > max_s:
                    max_s = tp.ops[sc][0]
            ws = []
            wsum = tp.var(0.0)
            for sc in scores:
                w = tp.exp(tp.addc(sc, -max_s))
                ws.append(w)
                wsum = tp.add(wsum, w)
            for d in range(dh):
                acc = tp.var(0.0)
                for j in range(i + 1):
                    p = tp.div(ws[j], wsum)
                    acc = tp.add(acc, tp.mul(p, v_lin[j * KV + kvh * dh + d]))
                attn_cat[i * D + h * dh + d] = acc

    return t_matmul(tp, attn_cat, wo, T, D, D)


def t_swiglu_mlp(tp, x, w_gate, w_up, w_down, T, D, FF):
    gate = t_matmul(tp, x, w_gate, T, D, FF)
    up = t_matmul(tp, x, w_up, T, D, FF)
    hid = [0] * (T * FF)
    one = tp.var(1.0)
    for i in range(T * FF):
        g = gate[i]
        silu = tp.div(g, tp.add(one, tp.exp(tp.neg(g))))
        hid[i] = tp.mul(silu, up[i])
    return t_matmul(tp, hid, w_down, T, FF, D)


def t_transformer_block(tp, x, ln1_g, wq, wk, wv, wo, ln2_g, w_gate, w_up, w_down, T, D, KV, FF, n_q, n_kv):
    inv_sqrt2 = 0.7071067811865476
    x1 = t_rmsnorm_2d(tp, x, ln1_g, T, D)
    a = t_causal_gqa_attn(tp, x1, wq, wk, wv, wo, T, D, KV, n_q, n_kv)
    h = [tp.scale(tp.add(x[i], a[i]), inv_sqrt2) for i in range(T * D)]
    x2 = t_rmsnorm_2d(tp, h, ln2_g, T, D)
    m = t_swiglu_mlp(tp, x2, w_gate, w_up, w_down, T, D, FF)
    return [tp.scale(tp.add(h[i], m[i]), inv_sqrt2) for i in range(T * D)]


def t_cross_entropy(tp, logits, y_tok, T, V):
    total = tp.var(0.0)
    for t in range(T):
        base = t * V
        max_v = max(tp.ops[logits[base + v]][0] for v in range(V))
        se = tp.var(0.0)
        for v in range(V):
            se = tp.add(se, tp.exp(tp.addc(logits[base + v], -max_v)))
        lse = tp.addc(tp.log(se), max_v)
        total = tp.add(total, tp.sub(lse, logits[base + y_tok[t]]))
    return tp.scale(total, 1.0 / T)


def init_mat(rows, cols, seed, scale):
    s = seed
    out = []
    for _ in range(rows * cols):
        s = (s * 1103515245 + 12345) % 2147483648
        u = (s / 2147483648.0) * 2.0 - 1.0
        out.append(u * scale)
    return out


def bf16_round(x):
    u = struct.unpack("<I", struct.pack("<f", x))[0]
    lsb = (u >> 16) & 1
    b = ((u + 0x7FFF + lsb) >> 16) & 0xFFFF
    return struct.unpack("<f", struct.pack("<I", b << 16))[0]


def cosine_lr_schedule(warmup_steps, total_steps, max_lr, min_lr, n_steps):
    out = []
    for step in range(n_steps):
        if warmup_steps > 0 and step < warmup_steps:
            lr = max_lr * (step + 1) / warmup_steps
        elif step >= total_steps:
            lr = min_lr
        else:
            denom = total_steps - warmup_steps
            progress = 1.0 if denom <= 0 else (step - warmup_steps) / denom
            lr = min_lr + 0.5 * (max_lr - min_lr) * (1.0 + math.cos(math.pi * progress))
        out.append(lr)
    return out


def topk_sample(logits, k, temp, seed, n_draws):
    V = len(logits)
    taken = [False] * V
    idx = []
    for _ in range(k):
        best = -1
        for v in range(V):
            if not taken[v] and (best < 0 or logits[v] > logits[best]):
                best = v
        idx.append(best)
        taken[best] = True
    m = logits[idx[0]]
    w = [math.exp((logits[j] - m) / temp) for j in idx]
    total = sum(w)
    s = seed
    out = []
    for _ in range(n_draws):
        s = (s * 1103515245 + 12345) % 2147483648
        u = s / 2147483648.0
        target = u * total
        pick = idx[k - 1]
        cum = 0.0
        for i in range(k):
            cum += w[i]
            if target < cum:
                pick = idx[i]
                break
        out.append(pick)
    return out


def shard_tokens():
    # Repeating structured sequence over V=16 so 8 steps clearly learn next-token structure.
    pat = [1, 4, 7, 11, 2, 5, 9, 13, 3, 6, 10, 14, 0, 8, 12, 15]
    return [pat[i % len(pat)] for i in range(64)]


def run_prep():
    toks = shard_tokens()
    with open("/tmp/aion_m13_shard.bin", "wb") as f:
        for t in toks:
            f.write(struct.pack("<H", t))


def run_gqa_swiglu_vjp():
    T, D, KV, FF, n_q, n_kv = 4, 8, 4, 12, 2, 1
    wq = init_mat(D, D, 101, 0.35)
    wk = init_mat(D, KV, 202, 0.35)
    wv = init_mat(D, KV, 303, 0.35)
    wo = init_mat(D, D, 404, 0.35)
    w_gate = init_mat(D, FF, 505, 0.35)
    w_up = init_mat(D, FF, 606, 0.35)
    w_down = init_mat(FF, D, 707, 0.35)
    ln1_g = [1.0 + 0.05 * d for d in range(D)]
    ln2_g = [1.0 - 0.04 * d for d in range(D)]
    x = [(t * D + d) * 0.07 - 0.8 for t in range(T) for d in range(D)]
    target = [((t * D + d) % 5) * 0.2 - 0.4 for t in range(T) for d in range(D)]

    tp = Tape()
    twq = [tp.var(v) for v in wq]
    twk = [tp.var(v) for v in wk]
    twv = [tp.var(v) for v in wv]
    two = [tp.var(v) for v in wo]
    twg = [tp.var(v) for v in w_gate]
    twu = [tp.var(v) for v in w_up]
    twd = [tp.var(v) for v in w_down]
    tln1 = [tp.var(v) for v in ln1_g]
    tln2 = [tp.var(v) for v in ln2_g]
    tx = [tp.var(v) for v in x]
    ttgt = [tp.var(v) for v in target]

    y = t_transformer_block(tp, tx, tln1, twq, twk, twv, two, tln2, twg, twu, twd, T, D, KV, FF, n_q, n_kv)
    loss = tp.var(0.0)
    for i in range(T * D):
        diff = tp.sub(y[i], ttgt[i])
        loss = tp.add(loss, tp.mul(diff, diff))
    loss = tp.scale(loss, 0.5 / (T * D))
    tp.backward(loss)

    vals = [tp.ops[loss][0]]
    for arr in (twq, twk, twv, two, twg, twu, twd):
        vals.extend(tp.ops[idx][1] for idx in arr)
    print(" ".join(f"{v:.17g}" for v in vals))


def lm_forward_tape(tp, params, x_tok, T, V, D, KV, FF, n_q, n_kv):
    wte, ln1_g, wq, wk, wv, wo, ln2_g, w_gate, w_up, w_down, lnf_g, lm_head = params
    x = [0] * (T * D)
    for t in range(T):
        tok = x_tok[t]
        for d in range(D):
            x[t * D + d] = wte[tok * D + d]
    h = t_transformer_block(tp, x, ln1_g, wq, wk, wv, wo, ln2_g, w_gate, w_up, w_down, T, D, KV, FF, n_q, n_kv)
    hn = t_rmsnorm_2d(tp, h, lnf_g, T, D)
    return t_matmul(tp, hn, lm_head, T, D, V)


def adamw_step(p, g, m, v, lr, b1, b2, eps, wd, step):
    bc1 = 1.0 - (b1 ** step)
    bc2 = 1.0 - (b2 ** step)
    for i in range(len(p)):
        m[i] = b1 * m[i] + (1.0 - b1) * g[i]
        v[i] = b2 * v[i] + (1.0 - b2) * g[i] * g[i]
        mh = m[i] / bc1
        vh = v[i] / bc2
        p[i] = p[i] * (1.0 - lr * wd) - lr * mh / (math.sqrt(vh) + eps)


def run_train_gen():
    V, T, D, KV, FF, n_q, n_kv = 16, 8, 8, 4, 12, 2, 1
    toks = shard_tokens()
    x_tok = toks[0:T]
    y_tok = toks[1 : T + 1]

    ps = [
        init_mat(V, D, 11, 0.30),
        [1.0] * D,
        init_mat(D, D, 22, 0.30),
        init_mat(D, KV, 33, 0.30),
        init_mat(D, KV, 44, 0.30),
        init_mat(D, D, 55, 0.30),
        [1.0] * D,
        init_mat(D, FF, 66, 0.30),
        init_mat(D, FF, 77, 0.30),
        init_mat(FF, D, 88, 0.30),
        [1.0] * D,
        init_mat(D, V, 99, 0.30),
    ]
    ms = [[0.0] * len(p) for p in ps]
    vs = [[0.0] * len(p) for p in ps]
    lrs = cosine_lr_schedule(2, 8, 0.08, 0.01, 8)

    losses = []
    for step in range(8):
        tp = Tape()
        tps = [[tp.var(val) for val in p] for p in ps]
        logits = lm_forward_tape(tp, tps, x_tok, T, V, D, KV, FF, n_q, n_kv)
        loss = t_cross_entropy(tp, logits, y_tok, T, V)
        tp.backward(loss)
        losses.append(tp.ops[loss][0])

        grads = [[tp.ops[idx][1] for idx in arr] for arr in tps]
        g_norm_sq = sum(val * val for g in grads for val in g)
        g_norm = math.sqrt(g_norm_sq)
        if g_norm > 1.0:
            sc = 1.0 / g_norm
            grads = [[val * sc for val in g] for g in grads]

        for k in range(len(ps)):
            adamw_step(ps[k], grads[k], ms[k], vs[k], lrs[step], 0.9, 0.999, 1e-8, 0.01, step + 1)

    # Simulate bf16 autocast checkpoint roundtrip for linear weight matrices (indices 2,3,4,5,7,8,9)
    bf16_idx = {2, 3, 4, 5, 7, 8, 9}
    ps_reloaded = [
        [bf16_round(v) for v in p] if idx in bf16_idx else list(p)
        for idx, p in enumerate(ps)
    ]
    tp2 = Tape()
    tps2 = [[tp2.var(val) for val in p] for p in ps_reloaded]
    logits2 = lm_forward_tape(tp2, tps2, x_tok, T, V, D, KV, FF, n_q, n_kv)
    reload_loss = tp2.ops[t_cross_entropy(tp2, logits2, y_tok, T, V)][0]
    last_logits = [tp2.ops[logits2[(T - 1) * V + v]][0] for v in range(V)]
    gen_toks = topk_sample(last_logits, 4, 0.7, 2026, 4)

    print(" ".join(f"{v:.17g}" for v in losses))
    print(f"{reload_loss:.17g}")
    print(" ".join(str(t) for t in gen_toks))


def bench_step0_loss():
    V, T, D, KV, FF, n_q, n_kv = 32, 32, 32, 16, 64, 4, 2
    x_tok = [(i * 5 + 3) % V for i in range(T)]
    y_tok = [((i + 1) * 5 + 3) % V for i in range(T)]
    wte = init_mat(V, D, 11, 0.20)
    ln1a, wqa, wka, wva, woa = [1.0] * D, init_mat(D, D, 21, 0.20), init_mat(D, KV, 31, 0.20), init_mat(D, KV, 41, 0.20), init_mat(D, D, 51, 0.20)
    ln2a, wga, wua, wda = [1.0] * D, init_mat(D, FF, 61, 0.20), init_mat(D, FF, 71, 0.20), init_mat(FF, D, 81, 0.20)
    ln1b, wqb, wkb, wvb, wob = [1.0] * D, init_mat(D, D, 22, 0.20), init_mat(D, KV, 32, 0.20), init_mat(D, KV, 42, 0.20), init_mat(D, D, 52, 0.20)
    ln2b, wgb, wub, wdb = [1.0] * D, init_mat(D, FF, 62, 0.20), init_mat(D, FF, 72, 0.20), init_mat(FF, D, 82, 0.20)
    lnf, lm_head = [1.0] * D, init_mat(D, V, 91, 0.20)

    # Plain forward (no tape) for fast exact step-0 loss check
    def mm(a, b, M, K, N):
        out = [0.0] * (M * N)
        for m in range(M):
            for k in range(K):
                av = a[m * K + k]
                bk = k * N
                om = m * N
                for n in range(N):
                    out[om + n] += av * b[bk + n]
        return out

    def rms(x, g):
        out = [0.0] * (T * D)
        for t in range(T):
            o = t * D
            ss = sum(x[o + d] * x[o + d] for d in range(D))
            r = 1.0 / math.sqrt(ss / D + 1e-5)
            for d in range(D):
                out[o + d] = x[o + d] * r * g[d]
        return out

    def blk(x, l1, wq, wk, wv, wo, l2, wg, wu, wd):
        inv_s2 = 0.7071067811865476
        x1 = rms(x, l1)
        ql = mm(x1, wq, T, D, D)
        kl = mm(x1, wk, T, D, KV)
        vl = mm(x1, wv, T, D, KV)
        dh = D // n_q
        grp = n_q // n_kv
        half = dh // 2
        freqs = [1.0 / (10000.0 ** ((2.0 * i) / dh)) for i in range(half)]
        qr = [0.0] * (T * D)
        for t in range(T):
            for h in range(n_q):
                bo = t * D + h * dh
                r = 1.0 / math.sqrt(sum(ql[bo + d] ** 2 for d in range(dh)) / dh + 1e-5)
                qn = [ql[bo + d] * r for d in range(dh)]
                for i in range(half):
                    c, s = math.cos(t * freqs[i]), math.sin(t * freqs[i])
                    qr[bo + i] = qn[i] * c - qn[i + half] * s
                    qr[bo + i + half] = qn[i] * s + qn[i + half] * c
        kr = [0.0] * (T * KV)
        for t in range(T):
            for h in range(n_kv):
                bo = t * KV + h * dh
                r = 1.0 / math.sqrt(sum(kl[bo + d] ** 2 for d in range(dh)) / dh + 1e-5)
                kn = [kl[bo + d] * r for d in range(dh)]
                for i in range(half):
                    c, s = math.cos(t * freqs[i]), math.sin(t * freqs[i])
                    kr[bo + i] = kn[i] * c - kn[i + half] * s
                    kr[bo + i + half] = kn[i] * s + kn[i + half] * c
        ac = [0.0] * (T * D)
        sc = 1.0 / math.sqrt(dh)
        for h in range(n_q):
            kvh = h // grp
            for i in range(T):
                scs = [sum(qr[i * D + h * dh + d] * kr[j * KV + kvh * dh + d] for d in range(dh)) * sc for j in range(i + 1)]
                ms = max(scs)
                ws = [math.exp(v - ms) for v in scs]
                sw = sum(ws)
                for d in range(dh):
                    ac[i * D + h * dh + d] = sum((ws[j] / sw) * vl[j * KV + kvh * dh + d] for j in range(i + 1))
        ao = mm(ac, wo, T, D, D)
        h1 = [(x[i] + ao[i]) * inv_s2 for i in range(T * D)]
        x2 = rms(h1, l2)
        g1 = mm(x2, wg, T, D, FF)
        u1 = mm(x2, wu, T, D, FF)
        hid = [(g1[i] / (1.0 + math.exp(-g1[i]))) * u1[i] for i in range(T * FF)]
        mo = mm(hid, wd, T, FF, D)
        return [(h1[i] + mo[i]) * inv_s2 for i in range(T * D)]

    x0 = [wte[x_tok[t] * D + d] for t in range(T) for d in range(D)]
    h = blk(x0, ln1a, wqa, wka, wva, woa, ln2a, wga, wua, wda)
    h = blk(h, ln1b, wqb, wkb, wvb, wob, ln2b, wgb, wub, wdb)
    hn = rms(h, lnf)
    logits = mm(hn, lm_head, T, D, V)
    loss = 0.0
    for t in range(T):
        row = logits[t * V : (t + 1) * V]
        mv = max(row)
        lse = mv + math.log(sum(math.exp(v - mv) for v in row))
        loss += lse - row[y_tok[t]]
    return loss / T


def check_bench():
    got = [float(v) for v in sys.stdin.read().split()]
    assert len(got) == 6, got
    assert all(math.isfinite(v) for v in got), got
    want0 = bench_step0_loss()
    assert abs(got[0] - want0) <= 1e-3, (got[0], want0)
    assert got[-1] < got[0] * 0.7, (got[0], got[-1], got)


def load(path):
    with open(path) as f:
        return json.load(f)


def check_nncert(path):
    d = load(path)
    assert d.get("package") == "nn", d.get("package")
    assert d.get("status") == "proven", d.get("status")
    assert str(d.get("file_hash", "")).startswith("sha256:")
    assert str(d.get("cert_hash", "")).startswith("sha256:")
    obs = d.get("obligations", [])
    assert any(o.get("kind") == "ensures" and o.get("status") == "proven" for o in obs), obs
    assert all(o.get("status") == "proven" for o in obs), obs


def check_traincert(main_path, ml_path, nn_path):
    m, p_ml, p_nn = load(main_path), load(ml_path), load(nn_path)
    assert m.get("status") == "proven", m.get("status")
    deps = {(x.get("package"), x.get("cert_hash")) for x in m.get("deps", [])}
    assert ("ml", p_ml["cert_hash"]) in deps, deps
    assert ("nn", p_nn["cert_hash"]) in deps, deps
    obs = m.get("obligations", [])
    assert len(obs) >= 3, obs
    assert all(o.get("status") == "proven" for o in obs), obs


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "prep":
        run_prep()
    elif mode == "gqa_swiglu_vjp":
        run_gqa_swiglu_vjp()
    elif mode == "train_gen":
        run_train_gen()
    elif mode == "bench":
        check_bench()
    elif mode == "nncert":
        check_nncert(sys.argv[2])
    elif mode == "traincert":
        check_traincert(sys.argv[2], sys.argv[3], sys.argv[4])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
