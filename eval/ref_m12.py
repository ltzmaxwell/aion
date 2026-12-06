#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M12 (Python-to-Aion porting harness & std/ml). Stdlib only.

Modes:
  sched_rope                   print 16 cosine warmup LRs + 64 RoPE-rotated floats (80 values)
  batch_sample                 print 12 bucket-sorted indices + 16 top-k sampled ids (28 values)
  mismatch_ref                 print 4 reference floats [1, 2, 3, 4] for fail_11_port_mismatch
  ml_e2e                     print 26 values from E2E std/ml + differentiable cos/sin loop
  mlcert  <ml.cert.json>       verify package certificate of src/stdlib/ml
  e2ecert <main.cert.json> <ml.cert.json>
                               verify importer cert of pass_28_ml_stdlib_e2e pins ml
"""
import json
import math
import sys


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


def rope_apply(x, T, D, base):
    half = D // 2
    out = [0.0] * (T * D)
    for t in range(T):
        for i in range(half):
            freq = 1.0 / (base ** ((2.0 * i) / D))
            angle = t * freq
            c = math.cos(angle)
            s = math.sin(angle)
            x0 = x[t * D + i]
            x1 = x[t * D + i + half]
            out[t * D + i] = x0 * c - x1 * s
            out[t * D + i + half] = x0 * s + x1 * c
    return out


def bucket_batch_order(lengths, bucket_width):
    return sorted(range(len(lengths)), key=lambda i: (lengths[i] // bucket_width, lengths[i], i))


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


def fmt_floats(vals):
    return " ".join(f"{v:.17g}" for v in vals)


def fmt_ints(vals):
    return " ".join(str(int(v)) for v in vals)


def run_sched_rope():
    lrs = cosine_lr_schedule(4, 14, 0.003, 0.0003, 16)
    T, D = 8, 8
    x = [((t * D + d) * 0.125 - 1.5) for t in range(T) for d in range(D)]
    y = rope_apply(x, T, D, 10000.0)
    print(fmt_floats(lrs))
    print(fmt_floats(y))


def run_batch_sample():
    lengths = [17, 5, 12, 3, 19, 8, 5, 15, 1, 12, 9, 4]
    order = bucket_batch_order(lengths, 4)
    logits = [0.4, -1.2, 2.3, 0.8, 1.9, -0.5, 2.3, 0.1, -0.9, 1.4]
    draws = topk_sample(logits, 4, 0.7, 1337, 16)
    print(fmt_ints(order))
    print(fmt_ints(draws))


def run_mismatch_ref():
    print(fmt_floats([1.0, 2.0, 3.0, 4.0]))


def rot_loss(w, x, T, D):
    half = D // 2
    acc = 0.0
    for t in range(T):
        for i in range(half):
            ang = (t + 1) * 0.25 * w[i]
            c = math.cos(ang)
            s = math.sin(ang)
            x0 = x[t * D + i]
            x1 = x[t * D + i + half]
            y0 = x0 * c - x1 * s
            y1 = x0 * s + x1 * c
            acc += (y0 * w[i] + y1 * w[i + half]) ** 2 * 0.5
    return acc


def grad_rot_loss(w, x, T, D):
    eps = 1e-6
    g = []
    for k in range(len(w)):
        wp = list(w)
        wm = list(w)
        wp[k] += eps
        wm[k] -= eps
        g.append((rot_loss(wp, x, T, D) - rot_loss(wm, x, T, D)) / (2.0 * eps))
    return g


def run_ml_e2e():
    lrs = cosine_lr_schedule(2, 6, 0.1, 0.01, 6)
    lens = [9, 3, 7, 1]
    order = bucket_batch_order(lens, 4)

    T, D = 4, 4
    q = [(t * D + d) * 0.15 - 0.5 for t in range(T) for d in range(D)]
    q_rot = rope_apply(q, T, D, 10000.0)

    w = [0.4, -0.3, 0.5, 0.2]
    dw0 = None
    for step in range(2):
        dw = grad_rot_loss(w, q_rot, T, D)
        if step == 0:
            dw0 = list(dw)
        lr = lrs[step]
        w = [w[i] - lr * dw[i] for i in range(D)]

    logits = [
        w[0] * 2.0 + q_rot[0],
        w[1] * 2.0 + q_rot[1],
        w[2] * 2.0 + q_rot[2],
        w[3] * 2.0 + q_rot[3],
        (w[0] - w[1]) * 1.5,
        (w[2] + w[3]) * 1.5,
    ]
    toks = topk_sample(logits, 3, 0.8, 42, 4)

    print(fmt_ints(order))
    print(fmt_floats(lrs))
    print(fmt_floats(q_rot[:4]))
    print(fmt_floats(dw0))
    print(fmt_floats(w))
    print(fmt_ints(toks))


def load(path):
    with open(path) as f:
        return json.load(f)


def check_mlcert(path):
    d = load(path)
    assert d.get("package") == "ml", d.get("package")
    assert d.get("status") == "proven", d.get("status")
    assert str(d.get("file_hash", "")).startswith("sha256:")
    assert str(d.get("cert_hash", "")).startswith("sha256:")
    obs = d.get("obligations", [])
    assert any(o.get("kind") == "ensures" and o.get("status") == "proven" for o in obs), obs
    assert all(o.get("status") == "proven" for o in obs), obs


def check_e2ecert(main_path, ml_path):
    m, p = load(main_path), load(ml_path)
    assert m.get("status") == "proven", m.get("status")
    deps = m.get("deps", [])
    assert [(x.get("package"), x.get("cert_hash")) for x in deps] == [("ml", p["cert_hash"])], deps
    obs = m.get("obligations", [])
    assert len(obs) >= 3, obs
    assert all(o.get("status") == "proven" for o in obs), obs


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "sched_rope":
        run_sched_rope()
    elif mode == "batch_sample":
        run_batch_sample()
    elif mode == "mismatch_ref":
        run_mismatch_ref()
    elif mode == "ml_e2e":
        run_ml_e2e()
    elif mode == "mlcert":
        check_mlcert(sys.argv[2])
    elif mode == "e2ecert":
        check_e2ecert(sys.argv[2], sys.argv[3])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
