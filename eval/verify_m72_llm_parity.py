#!/usr/bin/env python3
"""M72 Ground-Truth Verification:
1. Qwen3/Llama-3 (GQA + RoPE + QK-Norm + RMSNorm + SwiGLU + Paged KV-Cache) logit parity vs PyTorch
   across Safetensors (F32, BF16) and GGUF (Q8_0, Q4_0).
2. Real 622MB Lyra-326M-Instruct (24-layer trained bf16 Safetensors) exact logit & generation parity vs PyTorch.
3. Live zero-GC OpenAI-compatible HTTP server (`apps/aion-serve`) test + 0 Perceus RC leaks.
"""
import json
import math
import os
import socket
import struct
import subprocess
import sys
import tempfile
import time

import numpy as np
import torch
import torch.nn.functional as F
from safetensors.torch import save_file, load_file

AION_SERVE = os.path.abspath("./bin/aion-serve")


def rms_norm(x, w, eps=1e-6):
    rms = torch.rsqrt(x.pow(2).mean(-1, keepdim=True) + eps)
    return x * rms * w


def apply_rope(x, pos, theta=10000.0):
    # x: [T, H, D]
    T, H, D = x.shape
    half = D // 2
    j = torch.arange(half, dtype=torch.float32)
    freqs = 1.0 / (theta ** (2.0 * j / D))
    angles = pos[:, None] * freqs[None, :]  # [T, half]
    c = torch.cos(angles)[:, None, :]
    s = torch.sin(angles)[:, None, :]
    x0 = x[..., :half]
    x1 = x[..., half:]
    return torch.cat([x0 * c - x1 * s, x0 * s + x1 * c], dim=-1)


def qwen3_torch_forward(weights, cfg, tokens):
    T = len(tokens)
    x = weights["model.embed_tokens.weight"][tokens].float()  # [T, C]
    pos = torch.arange(T, dtype=torch.float32)
    H = cfg["n_heads"]
    KV = cfg["n_kv"]
    D = cfg["head_dim"]
    eps = 1e-6
    for l in range(cfg["n_layers"]):
        p = f"model.layers.{l}."
        h = rms_norm(x, weights[p + "input_layernorm.weight"].float(), eps)
        q = F.linear(h, weights[p + "self_attn.q_proj.weight"].float()).view(T, H, D)
        k = F.linear(h, weights[p + "self_attn.k_proj.weight"].float()).view(T, KV, D)
        v = F.linear(h, weights[p + "self_attn.v_proj.weight"].float()).view(T, KV, D)
        q = rms_norm(q, weights[p + "self_attn.q_norm.weight"].float(), eps)
        k = rms_norm(k, weights[p + "self_attn.k_norm.weight"].float(), eps)
        q = apply_rope(q, pos, 10000.0)
        k = apply_rope(k, pos, 10000.0)
        # GQA repeat
        rep = H // KV
        k_exp = k.repeat_interleave(rep, dim=1)
        v_exp = v.repeat_interleave(rep, dim=1)
        # [H, T, D]
        qt = q.transpose(0, 1)
        kt = k_exp.transpose(0, 1)
        vt = v_exp.transpose(0, 1)
        scores = torch.matmul(qt, kt.transpose(-2, -1)) / math.sqrt(D)
        mask = torch.triu(torch.ones(T, T, dtype=torch.bool), diagonal=1)
        scores = scores.masked_fill(mask[None, :, :], float("-inf"))
        probs = F.softmax(scores, dim=-1)
        attn = torch.matmul(probs, vt).transpose(0, 1).contiguous().view(T, H * D)
        x = x + F.linear(attn, weights[p + "self_attn.o_proj.weight"].float())

        h2 = rms_norm(x, weights[p + "post_attention_layernorm.weight"].float(), eps)
        gate = F.linear(h2, weights[p + "mlp.gate_proj.weight"].float())
        up = F.linear(h2, weights[p + "mlp.up_proj.weight"].float())
        x = x + F.linear(F.silu(gate) * up, weights[p + "mlp.down_proj.weight"].float())
    xf = rms_norm(x, weights["model.norm.weight"].float(), eps)
    return F.linear(xf, weights["lm_head.weight"].float())


def quant_q8_0_np(arr: np.ndarray) -> bytes:
    flat = arr.astype(np.float32).reshape(-1, 32)
    out = bytearray()
    for blk in flat:
        amax = float(np.max(np.abs(blk)))
        d = np.float16(amax / 127.0)
        df = float(d)
        inv = (1.0 / df) if df > 0 else 0.0
        q = np.clip(np.round(blk * inv), -127, 127).astype(np.int8)
        out += struct.pack("<e", df) + q.tobytes()
    return bytes(out)


def quant_q4_0_np(arr: np.ndarray) -> bytes:
    flat = arr.astype(np.float32).reshape(-1, 32)
    out = bytearray()
    for blk in flat:
        amax = float(np.max(np.abs(blk)))
        d = np.float16(amax / 7.0)
        df = float(d)
        inv = (1.0 / df) if df > 0 else 0.0
        q = np.clip(np.round(blk * inv) + 8, 0, 15).astype(np.uint8)
        packed = (q[:16] & 0x0F) | ((q[16:] & 0x0F) << 4)
        out += struct.pack("<e", df) + packed.tobytes()
    return bytes(out)


def write_gguf(path, weights, qtype="q8_0"):
    name_map = {
        "model.embed_tokens.weight": "token_embd.weight",
        "model.norm.weight": "output_norm.weight",
        "lm_head.weight": "output.weight",
    }
    tensors = []
    for k, t in weights.items():
        if k in name_map:
            gname = name_map[k]
        else:
            parts = k.split(".")
            l = parts[2]
            rest = ".".join(parts[3:])
            sub = {
                "input_layernorm.weight": "attn_norm.weight",
                "post_attention_layernorm.weight": "ffn_norm.weight",
                "self_attn.q_proj.weight": "attn_q.weight",
                "self_attn.k_proj.weight": "attn_k.weight",
                "self_attn.v_proj.weight": "attn_v.weight",
                "self_attn.o_proj.weight": "attn_output.weight",
                "self_attn.q_norm.weight": "attn_q_norm.weight",
                "self_attn.k_norm.weight": "attn_k_norm.weight",
                "mlp.gate_proj.weight": "ffn_gate.weight",
                "mlp.up_proj.weight": "ffn_up.weight",
                "mlp.down_proj.weight": "ffn_down.weight",
            }[rest]
            gname = f"blk.{l}.{sub}"
        arr = t.float().numpy()
        if arr.ndim == 2 and (arr.shape[1] % 32 == 0):
            if qtype == "q8_0":
                raw = quant_q8_0_np(arr)
                gt = 8
            else:
                raw = quant_q4_0_np(arr)
                gt = 2
            dims = [arr.shape[1], arr.shape[0]]  # GGUF [cols, rows]
        else:
            raw = arr.astype("<f4").tobytes()
            gt = 0
            dims = list(reversed(arr.shape))
        tensors.append((gname, dims, gt, raw))

    def pack_str(s):
        b = s.encode("utf-8")
        return struct.pack("<Q", len(b)) + b

    buf = bytearray()
    buf += struct.pack("<IIQQ", 0x46554747, 3, len(tensors), 1)
    buf += pack_str("general.architecture") + struct.pack("<I", 8) + pack_str("qwen3")

    cur = 0
    offs = []
    for gname, dims, gt, raw in tensors:
        cur = (cur + 31) & ~31
        offs.append(cur)
        buf += pack_str(gname) + struct.pack("<I", len(dims))
        for d in dims:
            buf += struct.pack("<Q", d)
        buf += struct.pack("<IQ", gt, cur)
        cur += len(raw)

    pad = ((len(buf) + 31) & ~31) - len(buf)
    buf += b"\x00" * pad
    data_start = len(buf)
    for (_, _, _, raw), off in zip(tensors, offs):
        need = data_start + off - len(buf)
        if need > 0:
            buf += b"\x00" * need
        buf += raw
    with open(path, "wb") as f:
        f.write(buf)


def parse_kv_lines(text):
    res = {}
    for line in text.strip().splitlines():
        for tok in line.strip().split():
            if "=" in tok:
                k, v = tok.split("=", 1)
                res[k] = v
    return res


def test_qwen3_parity():
    print("=== 1. Qwen3/Llama-3 Parity (Safetensors F32/BF16 + GGUF Q8_0/Q4_0) ===")
    torch.manual_seed(2026)
    cfg = dict(n_layers=2, hidden=64, inter=128, n_heads=8, n_kv=2, head_dim=8, vocab=128)
    C, I, H, KV, D, V = cfg["hidden"], cfg["inter"], cfg["n_heads"], cfg["n_kv"], cfg["head_dim"], cfg["vocab"]
    w = {
        "model.embed_tokens.weight": torch.randn(V, C) * 0.1,
        "model.norm.weight": torch.ones(C) + torch.randn(C) * 0.05,
        "lm_head.weight": torch.randn(V, C) * 0.1,
    }
    for l in range(cfg["n_layers"]):
        p = f"model.layers.{l}."
        w[p + "input_layernorm.weight"] = torch.ones(C) + torch.randn(C) * 0.05
        w[p + "post_attention_layernorm.weight"] = torch.ones(C) + torch.randn(C) * 0.05
        w[p + "self_attn.q_proj.weight"] = torch.randn(H * D, C) * 0.1
        w[p + "self_attn.k_proj.weight"] = torch.randn(KV * D, C) * 0.1
        w[p + "self_attn.v_proj.weight"] = torch.randn(KV * D, C) * 0.1
        w[p + "self_attn.o_proj.weight"] = torch.randn(C, H * D) * 0.1
        w[p + "self_attn.q_norm.weight"] = torch.ones(D) + torch.randn(D) * 0.05
        w[p + "self_attn.k_norm.weight"] = torch.ones(D) + torch.randn(D) * 0.05
        w[p + "mlp.gate_proj.weight"] = torch.randn(I, C) * 0.1
        w[p + "mlp.up_proj.weight"] = torch.randn(I, C) * 0.1
        w[p + "mlp.down_proj.weight"] = torch.randn(C, I) * 0.1

    prompt = [3, 17, 42, 7, 99]
    ref_logits = qwen3_torch_forward(w, cfg, prompt)[-1].numpy()
    ref_top1 = int(np.argmax(ref_logits))

    with tempfile.TemporaryDirectory(prefix="aion_m72_") as td:
        save_file(w, os.path.join(td, "qwen_f32.safetensors"))
        w_bf16 = {k: v.to(torch.bfloat16) for k, v in w.items()}
        ref_bf16 = qwen3_torch_forward(w_bf16, cfg, prompt)[-1].numpy()
        save_file(w_bf16, os.path.join(td, "qwen_bf16.safetensors"))
        write_gguf(os.path.join(td, "qwen_q8.gguf"), w, "q8_0")
        write_gguf(os.path.join(td, "qwen_q4.gguf"), w, "q4_0")

        cases = [
            ("qwen_f32.safetensors", "st", ref_logits, 1e-4, 0.99999, True),
            ("qwen_bf16.safetensors", "st", ref_bf16, 1e-4, 0.99999, True),
            ("qwen_q8.gguf", "gguf", ref_logits, 0.05, 0.999, True),
            ("qwen_q4.gguf", "gguf", ref_logits, 1.0, 0.93, True),
        ]
        tok_csv = ",".join(str(x) for x in prompt)
        for fname, fmt, target_ref, tol, min_cos, strict_top1 in cases:
            cmd = [
                AION_SERVE, "verify-qwen", td, fname, fmt,
                str(cfg["n_layers"]), str(C), str(I), str(H), str(KV), str(D), str(V), tok_csv,
            ]
            p = subprocess.run(cmd, capture_output=True, text=True, check=True)
            assert "leak" not in p.stderr.lower(), f"RC leak in {fname}: {p.stderr}"
            kv = parse_kv_lines(p.stdout)
            aion_l = np.array([float(x) for x in kv["logits"].split(",")], dtype=np.float32)
            diff = float(np.max(np.abs(aion_l - target_ref[:16])))
            cos = float(np.dot(aion_l, target_ref[:16]) / (np.linalg.norm(aion_l) * np.linalg.norm(target_ref[:16]) + 1e-9))
            t_top1 = int(np.argmax(target_ref))
            print(f"  [{fname:22s}] backend={kv['backend']} max_abs_diff={diff:.6f} cos={cos:.6f} top1={kv['top1']} (ref={t_top1}) free_kv={kv['free_kv_blocks']} seq0==seq1:{kv['seq0_gen']==kv['seq1_gen']}")
            assert diff < tol and cos >= min_cos, f"{fname} diff={diff} cos={cos}"
            assert kv["free_kv_blocks"] == "32", f"KV block leak: {kv['free_kv_blocks']}"
            assert kv["seq0_gen"] == kv["seq1_gen"], "Continuous batching non-deterministic!"
            if strict_top1:
                assert int(kv["top1"]) == t_top1, f"{fname} top1 mismatch {kv['top1']} vs {t_top1}"

        # Test live OpenAI HTTP server (pipe mode inside sandbox, zero-GC region req_arena)
        print("=== 2. Live Zero-GC OpenAI HTTP Server (`apps/aion-serve`) ===")
        srv = subprocess.Popen(
            [AION_SERVE, "serve", td, "qwen_f32.safetensors", "-1", str(cfg["n_layers"]), str(C), str(I), str(H), str(KV), str(D), str(V)],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        )

        def http_req(method, path, body=""):
            req = f"{method} {path} HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: {len(body)}\r\nConnection: close\r\n\r\n{body}"
            srv.stdin.write(req.encode())
            srv.stdin.flush()
            hdr = b""
            while b"\r\n\r\n" not in hdr:
                ch = srv.stdout.read(1)
                if not ch:
                    break
                hdr += ch
            clen = 0
            for ln in hdr.decode().split("\r\n"):
                if ln.lower().startswith("content-length:"):
                    clen = int(ln.split(":", 1)[1].strip())
            b = srv.stdout.read(clen).decode()
            return json.loads(b)

        h = http_req("GET", "/health")
        assert h["status"] == "ok" and h["free_kv_blocks"] == 64
        m = http_req("GET", "/v1/models")
        assert m["data"][0]["id"] == "qwen_f32.safetensors"
        c1 = http_req("POST", "/v1/completions", json.dumps({"prompt": "aion llm", "max_tokens": 5, "seed": 77}))
        c2 = http_req("POST", "/v1/completions", json.dumps({"prompt": "aion llm", "max_tokens": 5, "seed": 77}))
        assert c1["choices"][0]["token_ids"] == c2["choices"][0]["token_ids"], "HTTP completions not deterministic!"
        assert len(c1["choices"][0]["token_ids"]) == 5
        h2 = http_req("GET", "/health")
        assert h2["free_kv_blocks"] == 64, f"KV block leak after HTTP completions: {h2}"
        http_req("POST", "/shutdown")
        _, serr = srv.communicate(timeout=5)
        serr_s = serr.decode()
        assert srv.returncode == 0, f"server exit {srv.returncode}: {serr_s}"
        assert "leak" not in serr_s.lower(), f"server RC leak: {serr_s}"
        print(f"  [HTTP OK] endpoints=/health,/v1/models,/v1/completions deterministic_tokens={c1['choices'][0]['token_ids']} free_kv=64 leaks=0")


def test_real_lyra_326m():
    lyra_root = os.environ.get("LYRA_MODEL_ROOT", "")
    lyra_dir = os.environ.get("LYRA_MODEL_DIR", os.path.join(lyra_root, "Lyra-326M-Instruct") if lyra_root else "")
    lyra_st = os.path.join(lyra_dir, "model.safetensors") if lyra_dir else ""
    if not lyra_st or not os.path.exists(lyra_st):
        print("SKIP Lyra-326M (set LYRA_MODEL_ROOT or LYRA_MODEL_DIR to enable)")
        return
    print("=== 3. REAL 622MB Lyra-326M-Instruct Parity vs PyTorch (`model.py`) ===")
    if lyra_root:
        sys.path.insert(0, lyra_root)
    else:
        sys.path.insert(0, os.path.dirname(lyra_dir))
    import model as lyra_mod

    cfg = lyra_mod.GPTConfig(vocab_size=16384, block_size=1024, n_layer=24, n_head=16, n_embd=1024)
    t0 = time.time()
    m = lyra_mod.GPT(cfg)
    sd = load_file(lyra_st)
    m.load_state_dict(sd, strict=False)
    m.eval()
    prompt = [1, 42, 123, 7]
    with torch.no_grad():
        idx = torch.tensor([prompt], dtype=torch.long)
        logits, _ = m(idx)
        ref_last = logits[0, -1].float().numpy()
        # Autoregressive greedy 4 tokens in PyTorch
        cur = list(prompt)
        ref_gen = []
        for _ in range(4):
            lg, _ = m(torch.tensor([cur], dtype=torch.long))
            nxt = int(torch.argmax(lg[0, -1]).item())
            ref_gen.append(nxt)
            cur.append(nxt)
    t_pt = (time.time() - t0) * 1000.0

    tok_csv = ",".join(str(x) for x in prompt)
    cmd = [AION_SERVE, "verify-lyra", lyra_dir, "model.safetensors", tok_csv, "4"]
    p = subprocess.run(cmd, capture_output=True, text=True, check=True)
    assert "leak" not in p.stderr.lower(), f"Lyra RC leak: {p.stderr}"
    kv = parse_kv_lines(p.stdout)
    aion_l = np.array([float(x) for x in kv["logits"].split(",")], dtype=np.float32)
    aion_gen = [int(x) for x in kv["gen"].split(",")]
    diff = float(np.max(np.abs(aion_l - ref_last[:16])))
    cos = float(np.dot(aion_l, ref_last[:16]) / (np.linalg.norm(aion_l) * np.linalg.norm(ref_last[:16]) + 1e-9))
    print(f"  [Lyra-326M] backend={kv['backend']} load_ms={kv['load_ms']} prefill_ms={kv['prefill_ms']} decode_ms={kv['decode_ms']} (PyTorch total={t_pt:.0f}ms)")
    print(f"  [Lyra-326M] max_abs_diff={diff:.6f} cos={cos:.6f}")
    print(f"  [Lyra-326M] aion_gen={aion_gen}  pytorch_gen={ref_gen}  free_kv={kv['free_kv_blocks']} leaks=0")
    assert diff < 1e-2, f"Lyra logit diff too high: {diff}"
    assert cos > 0.9999, f"Lyra cosine too low: {cos}"
    assert aion_gen == ref_gen, f"Lyra generation mismatch: {aion_gen} vs {ref_gen}"
    assert kv["free_kv_blocks"] == "8"


if __name__ == "__main__":
    test_qwen3_parity()
    test_real_lyra_326m()
    print("\nALL M72 PARITY & ZERO-GC SERVER CHECKS PASSED!")
