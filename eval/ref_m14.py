#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M14 (KV-cache decode, grad accum, BPE corpus train/val). Stdlib only.

Modes:
  prep                                  write /tmp/aion_m14_train.bin & /tmp/aion_m14_val.bin
  kv_accum                              print 25 floats for pass_32 (kv max_diff + last row + accum grads)
  corpus_e2e                            print 22 values for pass_33 (bpe ids + val_before + 6 train losses + val_after + 8 kv gen toks)
  kv_bench                              verify pass_34 stdin (first 8 + last 8 logits of 64-token 2-layer KV decode)
  m14cert <main.cert> <ml.cert> <nn.cert>
                                        verify pass_33 cert pins ml and nn with proven status
"""
import json
import math
import struct
import sys

# Reuse exact M13 math primitives from ref_m13 (same directory)
sys.path.insert(0, "eval")
import ref_m13 as r13


def bpe_encode(raw, merges_a, merges_b, merges_out):
    seq = list(raw)
    for a, b, out_id in zip(merges_a, merges_b, merges_out):
        nxt = []
        i = 0
        while i < len(seq):
            if i + 1 < len(seq) and seq[i] == a and seq[i + 1] == b:
                nxt.append(out_id)
                i += 2
            else:
                nxt.append(seq[i])
                i += 1
        seq = nxt
    return seq


def rmsnorm_1d(x, g, eps=1e-5):
    D = len(x)
    ss = sum(v * v for v in x)
    r = 1.0 / math.sqrt(ss / D + eps)
    return [x[d] * r * g[d] for d in range(D)]


def matvec(x, W, D_in, D_out):
    out = [0.0] * D_out
    for i in range(D_in):
        xv = x[i]
        row = i * D_out
        for j in range(D_out):
            out[j] += xv * W[row + j]
    return out


def kv_step(x_t, ln1_g, wq, wk, wv, wo, ln2_g, w_gate, w_up, w_down, k_cache, v_cache, pos, D, KV, FF, n_q, n_kv):
    inv_s2 = 0.7071067811865476
    dh = D // n_q
    grp = n_q // n_kv
    half = dh // 2
    eps = 1e-5
    scale = 1.0 / math.sqrt(dh)
    freqs = [1.0 / (10000.0 ** ((2.0 * i) / dh)) for i in range(half)]

    x1 = rmsnorm_1d(x_t, ln1_g, eps)
    ql = matvec(x1, wq, D, D)
    kl = matvec(x1, wk, D, KV)
    vl = matvec(x1, wv, D, KV)

    # QK-Norm + RoPE on q_t
    q_rot = [0.0] * D
    for h in range(n_q):
        bo = h * dh
        r = 1.0 / math.sqrt(sum(ql[bo + d] ** 2 for d in range(dh)) / dh + eps)
        qn = [ql[bo + d] * r for d in range(dh)]
        for i in range(half):
            c, s = math.cos(pos * freqs[i]), math.sin(pos * freqs[i])
            q_rot[bo + i] = qn[i] * c - qn[i + half] * s
            q_rot[bo + i + half] = qn[i] * s + qn[i + half] * c

    # QK-Norm + RoPE on k_t, store k_rot and vl into caches at [pos]
    for h in range(n_kv):
        bo = h * dh
        r = 1.0 / math.sqrt(sum(kl[bo + d] ** 2 for d in range(dh)) / dh + eps)
        kn = [kl[bo + d] * r for d in range(dh)]
        for i in range(half):
            c, s = math.cos(pos * freqs[i]), math.sin(pos * freqs[i])
            k_cache[pos * KV + bo + i] = kn[i] * c - kn[i + half] * s
            k_cache[pos * KV + bo + i + half] = kn[i] * s + kn[i + half] * c
    for d in range(KV):
        v_cache[pos * KV + d] = vl[d]

    # Attend over 0..pos
    attn_cat = [0.0] * D
    for h in range(n_q):
        kvh = h // grp
        scs = []
        for j in range(pos + 1):
            dot = sum(q_rot[h * dh + d] * k_cache[j * KV + kvh * dh + d] for d in range(dh))
            scs.append(dot * scale)
        ms = max(scs)
        ws = [math.exp(v - ms) for v in scs]
        sw = sum(ws)
        for d in range(dh):
            attn_cat[h * dh + d] = sum((ws[j] / sw) * v_cache[j * KV + kvh * dh + d] for j in range(pos + 1))

    ao = matvec(attn_cat, wo, D, D)
    h1 = [(x_t[d] + ao[d]) * inv_s2 for d in range(D)]
    x2 = rmsnorm_1d(h1, ln2_g, eps)
    g1 = matvec(x2, w_gate, D, FF)
    u1 = matvec(x2, w_up, D, FF)
    hid = [(g1[i] / (1.0 + math.exp(-g1[i]))) * u1[i] for i in range(FF)]
    mo = matvec(hid, w_down, FF, D)
    return [(h1[d] + mo[d]) * inv_s2 for d in range(D)]


def corpus_shards():
    # Structured language-like token stream over V=32 (shifted BPE-style tokens)
    # Train has 48 tokens, val has 16 tokens from the same grammar.
    pat = [2, 5, 9, 14, 19, 23, 27, 30, 2, 5, 9, 15, 20, 24, 28, 31]
    train = [pat[i % len(pat)] for i in range(48)]
    val = [pat[(i + 4) % len(pat)] for i in range(16)]
    return train, val


def run_prep():
    train, val = corpus_shards()
    with open("/tmp/aion_m14_train.bin", "wb") as f:
        for t in train:
            f.write(struct.pack("<H", t))
    with open("/tmp/aion_m14_val.bin", "wb") as f:
        for t in val:
            f.write(struct.pack("<H", t))


def run_kv_accum():
    T, D, KV, FF, n_q, n_kv = 8, 8, 4, 12, 2, 1
    wq = r13.init_mat(D, D, 101, 0.30)
    wk = r13.init_mat(D, KV, 202, 0.30)
    wv = r13.init_mat(D, KV, 303, 0.30)
    wo = r13.init_mat(D, D, 404, 0.30)
    wg = r13.init_mat(D, FF, 505, 0.30)
    wu = r13.init_mat(D, FF, 606, 0.30)
    wd = r13.init_mat(FF, D, 707, 0.30)
    ln1 = [1.0 + 0.05 * d for d in range(D)]
    ln2 = [1.0 - 0.04 * d for d in range(D)]
    x = [(t * D + d) * 0.06 - 0.7 for t in range(T) for d in range(D)]

    # Part A: KV-cache incremental step vs full block
    k_cache = [0.0] * (T * KV)
    v_cache = [0.0] * (T * KV)
    last_out = None
    for pos in range(T):
        xt = x[pos * D : (pos + 1) * D]
        last_out = kv_step(xt, ln1, wq, wk, wv, wo, ln2, wg, wu, wd, k_cache, v_cache, pos, D, KV, FF, n_q, n_kv)

    # Part B: 4 micro-batch gradient accumulation on lm_loss (V=16, T=4)
    V, Tm = 16, 4
    ps = [
        r13.init_mat(V, D, 11, 0.25),
        ln1,
        wq,
        wk,
        wv,
        wo,
        ln2,
        wg,
        wu,
        wd,
        [1.0] * D,
        r13.init_mat(D, V, 99, 0.25),
    ]
    acc_wq = [0.0] * (D * D)
    acc_wd = [0.0] * (FF * D)
    for mb in range(4):
        x_tok = [(mb * 3 + i * 2 + 1) % V for i in range(Tm)]
        y_tok = [(mb * 3 + (i + 1) * 2 + 1) % V for i in range(Tm)]
        tp = r13.Tape()
        tps = [[tp.var(val) for val in p] for p in ps]
        logits = r13.lm_forward_tape(tp, tps, x_tok, Tm, V, D, KV, FF, n_q, n_kv)
        loss = r13.t_cross_entropy(tp, logits, y_tok, Tm, V)
        tp.backward(loss)
        for i in range(D * D):
            acc_wq[i] += 0.25 * tp.ops[tps[2][i]][1]
        for i in range(FF * D):
            acc_wd[i] += 0.25 * tp.ops[tps[9][i]][1]

    vals = [0.0] + last_out + acc_wq[:8] + acc_wd[:8]
    print(" ".join(f"{v:.17g}" for v in vals))


def run_corpus_e2e():
    # BPE check: encode [1, 2, 3, 1, 2, 4, 1, 2, 3] with merges (1,2)->10, (10,3)->11 => [11, 10, 4, 11] (len 4)
    raw = [1, 2, 3, 1, 2, 4, 1, 2, 3, 2, 4, 1]
    enc = bpe_encode(raw, [1, 10, 2], [2, 3, 4], [10, 11, 12])
    # enc = [11, 10, 4, 11, 12, 1] (6 ints)

    train, val = corpus_shards()
    V, T, D, KV, FF, n_q, n_kv = 32, 8, 8, 4, 12, 2, 1
    ps = [
        r13.init_mat(V, D, 11, 0.25),
        [1.0] * D,
        r13.init_mat(D, D, 22, 0.25),
        r13.init_mat(D, KV, 33, 0.25),
        r13.init_mat(D, KV, 44, 0.25),
        r13.init_mat(D, D, 55, 0.25),
        [1.0] * D,
        r13.init_mat(D, FF, 66, 0.25),
        r13.init_mat(D, FF, 77, 0.25),
        r13.init_mat(FF, D, 88, 0.25),
        [1.0] * D,
        r13.init_mat(D, V, 99, 0.25),
    ]
    ms = [[0.0] * len(p) for p in ps]
    vs = [[0.0] * len(p) for p in ps]
    lrs = r13.cosine_lr_schedule(1, 6, 0.10, 0.02, 6)

    def eval_loss(params, x_tok, y_tok):
        tp = r13.Tape()
        tps = [[tp.var(val) for val in p] for p in params]
        logits = r13.lm_forward_tape(tp, tps, x_tok, T, V, D, KV, FF, n_q, n_kv)
        return tp.ops[r13.t_cross_entropy(tp, logits, y_tok, T, V)][0]

    val_x, val_y = val[0:T], val[1 : T + 1]
    val_before = eval_loss(ps, val_x, val_y)

    train_losses = []
    for step in range(6):
        acc = [[0.0] * len(p) for p in ps]
        step_loss = 0.0
        for mb in range(2):
            off = (step * 2 + mb) * 2
            bx = train[off : off + T]
            by = train[off + 1 : off + T + 1]
            tp = r13.Tape()
            tps = [[tp.var(val) for val in p] for p in ps]
            logits = r13.lm_forward_tape(tp, tps, bx, T, V, D, KV, FF, n_q, n_kv)
            loss = r13.t_cross_entropy(tp, logits, by, T, V)
            tp.backward(loss)
            step_loss += 0.5 * tp.ops[loss][0]
            for k in range(len(ps)):
                for i in range(len(ps[k])):
                    acc[k][i] += 0.5 * tp.ops[tps[k][i]][1]
        train_losses.append(step_loss)
        gnorm = math.sqrt(sum(v * v for g in acc for v in g))
        if gnorm > 1.0:
            sc = 1.0 / gnorm
            acc = [[v * sc for v in g] for g in acc]
        for k in range(len(ps)):
            r13.adamw_step(ps[k], acc[k], ms[k], vs[k], lrs[step], 0.9, 0.999, 1e-8, 0.01, step + 1)

    # bf16 safetensors roundtrip for linear weight matrices
    bf16_idx = {2, 3, 4, 5, 7, 8, 9}
    ps_rel = [[r13.bf16_round(v) for v in p] if idx in bf16_idx else list(p) for idx, p in enumerate(ps)]
    val_after = eval_loss(ps_rel, val_x, val_y)

    # O(T) KV-cache autoregressive generation: prefill 4 prompt tokens, then generate 8 tokens greedily
    wte, ln1, wq, wk, wv, wo, ln2, wg, wu, wd, lnf, head = ps_rel
    prompt = [2, 5, 9, 14]
    max_t = 12
    kc = [0.0] * (max_t * KV)
    vc = [0.0] * (max_t * KV)
    cur_tok = prompt[0]
    gen = []
    for pos in range(12):
        if pos < 4:
            cur_tok = prompt[pos]
        xt = wte[cur_tok * D : (cur_tok + 1) * D]
        h = kv_step(xt, ln1, wq, wk, wv, wo, ln2, wg, wu, wd, kc, vc, pos, D, KV, FF, n_q, n_kv)
        if pos >= 3 and len(gen) < 8:
            hn = rmsnorm_1d(h, lnf)
            lg = matvec(hn, head, D, V)
            nxt = max(range(V), key=lambda v: (lg[v], -v))
            gen.append(nxt)
            cur_tok = nxt

    print(" ".join(str(x) for x in enc))
    print(f"{val_before:.17g}")
    print(" ".join(f"{v:.17g}" for v in train_losses))
    print(f"{val_after:.17g}")
    print(" ".join(str(x) for x in gen))


def check_kv_bench():
    got = [float(v) for v in sys.stdin.read().split()]
    assert len(got) == 16, len(got)
    V, D, KV, FF, n_q, n_kv, steps = 32, 32, 16, 64, 4, 2, 64
    wte = r13.init_mat(V, D, 11, 0.20)
    ln1a, wqa, wka, wva, woa = [1.0] * D, r13.init_mat(D, D, 21, 0.20), r13.init_mat(D, KV, 31, 0.20), r13.init_mat(D, KV, 41, 0.20), r13.init_mat(D, D, 51, 0.20)
    ln2a, wga, wua, wda = [1.0] * D, r13.init_mat(D, FF, 61, 0.20), r13.init_mat(D, FF, 71, 0.20), r13.init_mat(FF, D, 81, 0.20)
    ln1b, wqb, wkb, wvb, wob = [1.0] * D, r13.init_mat(D, D, 22, 0.20), r13.init_mat(D, KV, 32, 0.20), r13.init_mat(D, KV, 42, 0.20), r13.init_mat(D, D, 52, 0.20)
    ln2b, wgb, wub, wdb = [1.0] * D, r13.init_mat(D, FF, 62, 0.20), r13.init_mat(D, FF, 72, 0.20), r13.init_mat(FF, D, 82, 0.20)
    lnf, head = [1.0] * D, r13.init_mat(D, V, 91, 0.20)

    kca, vca = [0.0] * (steps * KV), [0.0] * (steps * KV)
    kcb, vcb = [0.0] * (steps * KV), [0.0] * (steps * KV)
    tok = 3
    first_lg = None
    last_lg = None
    for pos in range(steps):
        xt = wte[tok * D : (tok + 1) * D]
        h1 = kv_step(xt, ln1a, wqa, wka, wva, woa, ln2a, wga, wua, wda, kca, vca, pos, D, KV, FF, n_q, n_kv)
        h2 = kv_step(h1, ln1b, wqb, wkb, wvb, wob, ln2b, wgb, wub, wdb, kcb, vcb, pos, D, KV, FF, n_q, n_kv)
        hn = rmsnorm_1d(h2, lnf)
        lg = matvec(hn, head, D, V)
        if pos == 0:
            first_lg = lg[:8]
        if pos == steps - 1:
            last_lg = lg[:8]
        tok = max(range(V), key=lambda v: (lg[v], -v))
    want = first_lg + last_lg
    max_diff = max(abs(a - b) for a, b in zip(got, want))
    assert max_diff <= 1e-4, (max_diff, got, want)


def load(path):
    with open(path) as f:
        return json.load(f)


def check_m14cert(main_path, ml_path, nn_path):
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
    elif mode == "kv_accum":
        run_kv_accum()
    elif mode == "corpus_e2e":
        run_corpus_e2e()
    elif mode == "kv_bench":
        check_kv_bench()
    elif mode == "m14cert":
        check_m14cert(sys.argv[2], sys.argv[3], sys.argv[4])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
