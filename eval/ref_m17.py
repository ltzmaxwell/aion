#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M17 (North Star Finale: 4-Layer Transformer E2E, All-Targets, Stdlib Audit). Stdlib only.

Modes:
  prep                                       write /tmp/aion_m17_train.bin & /tmp/aion_m17_val.bin
  northstar                                  verify pass_41 stdin (val_before, 6 train losses, val_after, reload_val, 12 gen toks)
  nscert <main.cert> <ml.cert> <nn.cert>   verify pass_41 cert pins ml & nn + loop invariant + proven
  alltargets                                 verify pass_42 stdin (rmsnorm 4 + swiglu 4 + nn loss 1 = 9 floats)
  audit                                      print 29 reference values for pass_43 (aionc port-eval)
  stdlibcerts <ml.cert> <nn.cert>          verify upgraded relational ensures in ml & nn package certs
"""
import json
import math
import struct
import sys

sys.path.insert(0, "eval")
import ref_m13 as r13
import ref_m14 as r14


def m17_shards():
    # Repeating 8-token structured corpus over V=32 so every bigram repeats within T=16 context
    pat = [3, 7, 12, 18, 25, 4, 9, 15]
    train = [pat[i % len(pat)] for i in range(64)]
    val = [pat[(i + 3) % len(pat)] for i in range(32)]
    return train, val


def run_prep():
    train, val = m17_shards()
    with open("/tmp/aion_m17_train.bin", "wb") as f:
        for t in train:
            f.write(struct.pack("<H", t))
    with open("/tmp/aion_m17_val.bin", "wb") as f:
        for t in val:
            f.write(struct.pack("<H", t))


def mm_plain(a, b, M, K, N):
    out = [0.0] * (M * N)
    for m in range(M):
        for k in range(K):
            av = a[m * K + k]
            bk = k * N
            om = m * N
            for n in range(N):
                out[om + n] += av * b[bk + n]
    return out


def rms_plain(x, g, T, D):
    out = [0.0] * (T * D)
    for t in range(T):
        o = t * D
        ss = sum(x[o + d] * x[o + d] for d in range(D))
        r = 1.0 / math.sqrt(ss / D + 1e-5)
        for d in range(D):
            out[o + d] = x[o + d] * r * g[d]
    return out


def blk_plain(x, l1, wq, wk, wv, wo, l2, wg, wu, wd, T, D, KV, FF, n_q, n_kv):
    inv_s2 = 0.7071067811865476
    x1 = rms_plain(x, l1, T, D)
    ql = mm_plain(x1, wq, T, D, D)
    kl = mm_plain(x1, wk, T, D, KV)
    vl = mm_plain(x1, wv, T, D, KV)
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
    ao = mm_plain(ac, wo, T, D, D)
    h1 = [(x[i] + ao[i]) * inv_s2 for i in range(T * D)]
    x2 = rms_plain(h1, l2, T, D)
    g1 = mm_plain(x2, wg, T, D, FF)
    u1 = mm_plain(x2, wu, T, D, FF)
    hid = [(g1[i] / (1.0 + math.exp(-g1[i]))) * u1[i] for i in range(T * FF)]
    mo = mm_plain(hid, wd, T, FF, D)
    return [(h1[i] + mo[i]) * inv_s2 for i in range(T * D)]


def lm4_forward_loss(x_tok, y_tok, V, T, D, KV, FF, n_q, n_kv):
    wte = r13.init_mat(V, D, 11, 0.22)
    h = [wte[x_tok[t] * D + d] for t in range(T) for d in range(D)]
    for l in range(4):
        s = (l + 1) * 10
        h = blk_plain(
            h, [1.0] * D,
            r13.init_mat(D, D, 20 + s, 0.22), r13.init_mat(D, KV, 30 + s, 0.22),
            r13.init_mat(D, KV, 40 + s, 0.22), r13.init_mat(D, D, 50 + s, 0.22),
            [1.0] * D,
            r13.init_mat(D, FF, 60 + s, 0.22), r13.init_mat(D, FF, 70 + s, 0.22),
            r13.init_mat(FF, D, 80 + s, 0.22),
            T, D, KV, FF, n_q, n_kv,
        )
    hn = rms_plain(h, [1.0] * D, T, D)
    head = r13.init_mat(D, V, 99, 0.22)
    logits = mm_plain(hn, head, T, D, V)
    loss = 0.0
    for t in range(T):
        row = logits[t * V : (t + 1) * V]
        mv = max(row)
        loss += mv + math.log(sum(math.exp(v - mv) for v in row)) - row[y_tok[t]]
    return loss / T


def check_northstar():
    got = [float(v) for v in sys.stdin.read().split()]
    # Expected: val_before (1) + 12 train losses + val_after (1) + reload_val (1) + 12 gen toks = 27 values
    assert len(got) == 27, (len(got), got)
    val_before = got[0]
    train_losses = got[1:13]
    val_after = got[13]
    reload_val = got[14]
    gen = [int(round(v)) for v in got[15:27]]

    train, val = m17_shards()
    want_val0 = lm4_forward_loss(val[0:16], val[1:17], 32, 16, 16, 8, 24, 4, 2)
    want_tr0 = lm4_forward_loss(train[0:16], train[1:17], 32, 16, 16, 8, 24, 4, 2)
    assert abs(val_before - want_val0) <= 1e-3, (val_before, want_val0)
    assert abs(train_losses[0] - want_tr0) <= 1e-3, (train_losses[0], want_tr0)
    assert train_losses[-1] < train_losses[0] * 0.55, train_losses
    assert val_after < val_before * 0.55, (val_before, val_after)
    assert abs(reload_val - val_after) <= 0.05, (reload_val, val_after)
    assert all(0 <= t < 32 for t in gen), gen


def check_alltargets():
    got = [float(v) for v in sys.stdin.read().split()]
    assert len(got) == 9, len(got)
    # 4 RMSNorm outputs (D=64) + 4 SwiGLU outputs (D=16) + 1 nn block loss
    D = 64
    x = [math.sin((i + 1) * 0.17) for i in range(D)]
    w = [1.0 + 0.25 * (i % 4) for i in range(D)]
    r = 1.0 / math.sqrt(sum(v * v for v in x) / D + 1e-5)
    rn = [x[i] * r * w[i] for i in range(4)]

    gate = [(i - 7) * 0.3 for i in range(16)]
    up = [0.6 + (i % 4) * 0.2 for i in range(16)]
    sw = [(gate[i] / (1.0 + math.exp(-gate[i]))) * up[i] for i in range(4)]

    # Transformer block MSE loss (same seed as pass_29)
    T, Dl, KV, FF, n_q, n_kv = 4, 8, 4, 12, 2, 1
    y = blk_plain(
        [(t * Dl + d) * 0.07 - 0.8 for t in range(T) for d in range(Dl)],
        [1.0 + 0.05 * d for d in range(Dl)],
        r13.init_mat(Dl, Dl, 101, 0.35), r13.init_mat(Dl, KV, 202, 0.35),
        r13.init_mat(Dl, KV, 303, 0.35), r13.init_mat(Dl, Dl, 404, 0.35),
        [1.0 - 0.04 * d for d in range(Dl)],
        r13.init_mat(Dl, FF, 505, 0.35), r13.init_mat(Dl, FF, 606, 0.35),
        r13.init_mat(FF, Dl, 707, 0.35),
        T, Dl, KV, FF, n_q, n_kv,
    )
    tgt = [((t * Dl + d) % 5) * 0.2 - 0.4 for t in range(T) for d in range(Dl)]
    loss = 0.5 * sum((a - b) ** 2 for a, b in zip(y, tgt)) / (T * Dl)

    want = rn + sw + [loss]
    md = max(abs(a - b) for a, b in zip(got, want))
    assert md <= 1e-4, (md, got, want)


def run_audit():
    # Relational helpers: decay_steps(4, 16) = 12, gqa_head_slack(8, 2) = 6
    vals = [12.0, 6.0]
    # Cosine LR (4 floats)
    vals.extend(r13.cosine_lr_schedule(1, 4, 0.05, 0.005, 4))
    # RoPE (4 floats: T=2, D=4 -> row 1)
    T, D = 2, 4
    xr = [(t * D + d) * 0.2 - 0.3 for t in range(T) for d in range(D)]
    half = D // 2
    yr = [0.0] * (T * D)
    for t in range(T):
        for i in range(half):
            ang = t * (1.0 / (10000.0 ** ((2.0 * i) / D)))
            c, s = math.cos(ang), math.sin(ang)
            yr[t * D + i] = xr[t * D + i] * c - xr[t * D + i + half] * s
            yr[t * D + i + half] = xr[t * D + i] * s + xr[t * D + i + half] * c
    vals.extend(yr[4:8])
    # Bucket batch order (4 ints)
    lens = [11, 3, 9, 2]
    vals.extend(float(i) for i in sorted(range(4), key=lambda i: (lens[i] // 4, lens[i], i)))
    # Top-k sample (4 ints)
    vals.extend(float(i) for i in r13.topk_sample([0.2, 1.5, -0.4, 2.1, 0.9, 1.8], 3, 0.7, 777, 4))
    # BPE encode (4 ints: [1,2,3,1,2,4] with (1,2)->9 => [9,3,9,4])
    vals.extend(float(x) for x in r14.bpe_encode([1, 2, 3, 1, 2, 4], [1], [2], [9]))
    # 4-layer Transformer loss (1 float, small V=8, T=4, D=8, KV=4, FF=12, n_q=2, n_kv=1)
    x_tok = [1, 3, 5, 7]
    y_tok = [3, 5, 7, 1]
    vals.append(lm4_forward_loss(x_tok, y_tok, 8, 4, 8, 4, 12, 2, 1))
    # KV step (4 floats)
    kc = [0.0] * 16
    vc = [0.0] * 16
    kv_out = r14.kv_step(
        [0.1, -0.2, 0.3, -0.4, 0.5, -0.1, 0.2, 0.4],
        [1.0] * 8,
        r13.init_mat(8, 8, 21, 0.2), r13.init_mat(8, 4, 31, 0.2),
        r13.init_mat(8, 4, 41, 0.2), r13.init_mat(8, 8, 51, 0.2),
        [1.0] * 8,
        r13.init_mat(8, 12, 61, 0.2), r13.init_mat(8, 12, 71, 0.2),
        r13.init_mat(12, 8, 81, 0.2),
        kc, vc, 0, 8, 4, 12, 2, 1,
    )
    vals.extend(kv_out[:4])
    print(" ".join(f"{v:.17g}" for v in vals))


def load(path):
    with open(path) as f:
        return json.load(f)


def check_nscert(main_path, ml_path, nn_path):
    m, p_ml, p_nn = load(main_path), load(ml_path), load(nn_path)
    assert m.get("status") == "proven", m.get("status")
    deps = {(x.get("package"), x.get("cert_hash")) for x in m.get("deps", [])}
    assert ("ml", p_ml["cert_hash"]) in deps, deps
    assert ("nn", p_nn["cert_hash"]) in deps, deps
    obs = m.get("obligations", [])
    kinds = {o.get("kind") for o in obs}
    assert "invariant_base" in kinds and "invariant_step" in kinds and "ensures" in kinds, obs
    assert all(o.get("status") == "proven" for o in obs), obs


def check_stdlibcerts(ml_path, nn_path):
    ml, nn = load(ml_path), load(nn_path)
    assert ml.get("package") == "ml" and ml.get("status") == "proven", ml
    assert nn.get("package") == "nn" and nn.get("status") == "proven", nn
    ml_ens = {o.get("fn") for o in ml.get("obligations", []) if o.get("kind") == "ensures" and o.get("status") == "proven"}
    nn_ens = {o.get("fn") for o in nn.get("obligations", []) if o.get("kind") == "ensures" and o.get("status") == "proven"}
    assert "decay_steps" in ml_ens, ml_ens
    assert "gqa_head_slack" in nn_ens, nn_ens


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "prep":
        run_prep()
    elif mode == "northstar":
        check_northstar()
    elif mode == "nscert":
        check_nscert(sys.argv[2], sys.argv[3], sys.argv[4])
    elif mode == "alltargets":
        check_alltargets()
    elif mode == "audit":
        run_audit()
    elif mode == "stdlibcerts":
        check_stdlibcerts(sys.argv[2], sys.argv[3])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
