#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M9 (safetensors IO, token-shard loader, generation). Stdlib only.

Modes:
  prep    write the input files the M9 gates read (/tmp/aion_m9_*)
  st      check pass_19 stdout + the .safetensors file it wrote
  shard   check pass_20 stdout (streaming B x T batches over two u16 shards)
  gen     check pass_21 stdout (greedy + top-k generation from safetensors weights)
"""
import json
import math
import struct
import sys

ST_IN = "/tmp/aion_m9_in.safetensors"
ST_OUT = "/tmp/aion_m9_out.safetensors"
SHARDS = ["/tmp/aion_m9_shard_000.bin", "/tmp/aion_m9_shard_001.bin"]
SHARD_LENS = [37, 29]
GEN_ST = "/tmp/aion_m9_gen.safetensors"

EMBED = [0.5, -1.25, 2.0, 3.75, -0.125, 8.0]  # F32, shape [3, 2]
NORM = [1.0, 0.5, -2.25, 1.5]  # BF16-exact, shape [4]


def f32(v):
    return struct.unpack("<f", struct.pack("<f", v))[0]


def bf16_bits(v):
    u = struct.unpack("<I", struct.pack("<f", v))[0]
    return ((u + 0x7FFF + ((u >> 16) & 1)) >> 16) & 0xFFFF


def bf16(v):
    return struct.unpack("<f", struct.pack("<I", bf16_bits(v) << 16))[0]


def enc(dtype, vals):
    if dtype == "F32":
        return b"".join(struct.pack("<f", v) for v in vals)
    return b"".join(struct.pack("<H", bf16_bits(v)) for v in vals)


def write_st(path, entries, data_order):
    """entries: name -> (dtype, shape, vals); data laid out in data_order (not key order)."""
    header, buf = {"__metadata__": {"format": "pt"}}, b""
    for name in data_order:
        dtype, shape, vals = entries[name]
        raw = enc(dtype, vals)
        header[name] = {"dtype": dtype, "shape": shape, "data_offsets": [len(buf), len(buf) + len(raw)]}
        buf += raw
    hj = json.dumps(header, sort_keys=True, separators=(",", ":")).encode()
    hj += b" " * (-len(hj) % 8)
    with open(path, "wb") as f:
        f.write(struct.pack("<Q", len(hj)) + hj + buf)


def read_st(path):
    raw = open(path, "rb").read()
    n = struct.unpack("<Q", raw[:8])[0]
    assert n % 8 == 0 and 8 + n <= len(raw), "header length must be 8-aligned and in bounds"
    hdr_bytes = raw[8:8 + n]
    assert hdr_bytes[:1] == b"{", "header must start with '{'"
    hdr = json.loads(hdr_bytes.decode("utf-8"))
    buf = raw[8 + n:]
    spans, out = [], {}
    for name, e in hdr.items():
        if name == "__metadata__":
            continue
        dtype, shape, (b, en) = e["dtype"], e["shape"], e["data_offsets"]
        size = {"F32": 4, "BF16": 2}[dtype]
        assert en - b == size * math.prod(shape), f"{name}: offsets do not match shape"
        spans.append((b, en))
        out[name] = (dtype, shape, buf[b:en])
    spans.sort()
    pos = 0
    for b, en in spans:
        assert b == pos, "tensor data must tile the buffer with no gaps or overlap"
        pos = en
    assert pos == len(buf), "buffer has trailing bytes"
    return out


# --- shard loader ---
def shard_tokens():
    toks = [(i * 7919 + 13) % 50257 for i in range(sum(SHARD_LENS))]
    assert any(t >= 32768 for t in toks)  # u16 must be read unsigned
    return toks[:SHARD_LENS[0]], toks[SHARD_LENS[0]:]


def exp_shard():
    shards = shard_tokens()
    B, T = 2, 4
    out = list(SHARD_LENS)
    shard, pos = 0, 0
    for _ in range(10):
        if pos + B * T + 1 > len(shards[shard]):
            shard, pos = (shard + 1) % 2, 0
        buf = shards[shard][pos:pos + B * T + 1]
        out += buf[:B * T] + buf[1:B * T + 1]
        pos += B * T
    return out


# --- generation ---
V, D, W = 16, 8, 4
PROMPT = [1, 5, 9]
STEPS, K, TEMP = 8, 4, 0.7
WEIGHT_SEED, SAMPLE_SEED = 1, 1234
M31 = 2147483648


def lcg(s):
    return (s * 1103515245 + 12345) % M31


def gen_weights():
    s, vals = WEIGHT_SEED, []
    for _ in range(V * D + D * V + D):
        s = lcg(s)
        vals.append(s / M31 * 2.0 - 1.0)
    wte = [f32(v) for v in vals[:V * D]]
    head = [f32(1.5 * v) for v in vals[V * D:2 * V * D]]
    g = [bf16(1.0 + 0.25 * v) for v in vals[2 * V * D:]]
    return wte, head, g


def logits_for(ctx, wte, head, g):
    win = ctx[-W:]
    h = [sum(wte[t * D + d] for t in win) / len(win) for d in range(D)]
    r = 1.0 / math.sqrt(sum(v * v for v in h) / D + 1e-5)
    hn = [h[d] * r * g[d] for d in range(D)]
    return [sum(hn[d] * head[d * V + v] for d in range(D)) for v in range(V)]


def ranked(lg):
    return sorted(range(V), key=lambda v: (-lg[v], v))


def exp_gen():
    wte, head, g = gen_weights()
    first = logits_for(PROMPT, wte, head, g)
    ctx, greedy = list(PROMPT), []
    for _ in range(STEPS):
        lg = logits_for(ctx, wte, head, g)
        r = ranked(lg)
        assert lg[r[0]] - lg[r[1]] > 1e-3, "greedy margin too small for f32"
        greedy.append(r[0])
        ctx.append(r[0])
    ctx, sampled, s = list(PROMPT), [], SAMPLE_SEED
    for _ in range(STEPS):
        lg = logits_for(ctx, wte, head, g)
        r = ranked(lg)
        assert all(lg[r[i]] - lg[r[i + 1]] > 1e-3 for i in range(K)), "top-k set ambiguous in f32"
        w = [math.exp((lg[r[i]] - lg[r[0]]) / TEMP) for i in range(K)]
        total = sum(w)
        s = lcg(s)
        u = f32(s) / M31
        target, cum, pick = u * total, 0.0, r[K - 1]
        for i in range(K):
            cum += w[i]
            assert abs(target - cum) > 1e-3 * total, "sample lands on a CDF boundary"
            if target < cum:
                pick = r[i]
                break
        sampled.append(pick)
        ctx.append(pick)
    assert len(set(sampled)) > 1 and sampled != greedy  # sampling must actually differ
    return greedy, sampled, first


def prep():
    write_st(ST_IN, {"b.embed": ("F32", [3, 2], EMBED), "a.norm": ("BF16", [4], NORM)}, ["b.embed", "a.norm"])
    for path, toks in zip(SHARDS, shard_tokens()):
        with open(path, "wb") as f:
            f.write(b"".join(struct.pack("<H", t) for t in toks))
    wte, head, g = gen_weights()
    write_st(GEN_ST, {"wte": ("F32", [V, D], wte), "lm_head": ("F32", [D, V], head), "ln_g": ("BF16", [D], g)},
             ["ln_g", "lm_head", "wte"])
    exp_gen()  # test-design sanity: margins hold


def check_st(got):
    exp = EMBED + NORM + [32.0] + [2.0 * v for v in EMBED]
    if got != exp:
        print(f"stdout got {got} expected {exp}", file=sys.stderr)
        return False
    try:
        t = read_st(ST_OUT)
    except (OSError, AssertionError, ValueError, KeyError, TypeError) as e:
        print(f"bad safetensors file: {e}", file=sys.stderr)
        return False
    want = {"embed2": ("F32", [3, 2], enc("F32", [2.0 * v for v in EMBED])),
            "norm_bf16": ("BF16", [4], enc("BF16", NORM))}
    if t != want:
        print(f"file tensors {t} expected {want}", file=sys.stderr)
        return False
    return True


def check_gen(got):
    greedy, sampled, first = exp_gen()
    if len(got) != 2 * STEPS + V:
        print(f"len got {len(got)} expected {2 * STEPS + V}", file=sys.stderr)
        return False
    if got[:STEPS] != greedy or got[STEPS:2 * STEPS] != sampled:
        print(f"ids got {got[:2 * STEPS]} expected {greedy + sampled}", file=sys.stderr)
        return False
    for i, (a, b) in enumerate(zip(got[2 * STEPS:], first)):
        if not abs(a - b) <= 1e-4 * max(1.0, abs(b)):
            print(f"logit {i}: got {a} expected {b}", file=sys.stderr)
            return False
    return True


if __name__ == "__main__":
    mode = sys.argv[1]
    if mode == "prep":
        prep()
        sys.exit(0)
    if mode == "expect":  # debugging aid: print expected stdout for a gate
        which = sys.argv[2]
        if which == "shard":
            print(" ".join(map(str, exp_shard())))
        elif which == "gen":
            gr, sa, fi = exp_gen()
            print(" ".join(map(str, gr + sa + fi)))
        sys.exit(0)
    got = [float(t) for t in sys.stdin.read().split()]
    if mode == "st":
        sys.exit(0 if check_st(got) else 1)
    if mode == "shard":
        sys.exit(0 if got == [float(v) for v in exp_shard()] else 1)
    if mode == "gen":
        sys.exit(0 if check_gen(got) else 1)
    sys.exit(2)
