#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M19 (CLI args, byte IO, apps/aion-llm). Stdlib only.

Modes:
  cli_io <corpus_path>                    verify pass_46 stdout against corpus
  llm_cert <cert.json>                    verify apps/aion-llm cert is proven with deps
  llm_train <ckpt.safetensors>            verify train stdout metrics & valid BF16 safetensors
  llm_gen <train_stdout_file>             verify generate stdout reload parity & readable ASCII text
"""
import json
import os
import struct
import sys


def check_cli_io(corpus_path):
    raw = open(corpus_path, "rb").read()
    got = sys.stdin.read().strip()
    want_head = raw[:12].decode("ascii")
    want = f"argc=3 is_train=1 len={len(raw)} pi=3.250000 head={want_head}"
    assert got == want, (got, want)


def check_llm_cert(cert_path):
    d = json.load(open(cert_path))
    assert d.get("status") == "proven", d
    deps = {dep.get("package") for dep in d.get("deps", [])}
    assert {"ml", "nn"} <= deps, deps
    obs = d.get("obligations", [])
    assert len(obs) >= 4, obs
    assert all(o.get("status") == "proven" for o in obs), obs


def parse_kv(text):
    kv = {}
    for line in text.splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            kv[k.strip()] = v.strip()
    return kv


def check_safetensors_bf16(path):
    assert os.path.isfile(path), f"missing {path}"
    raw = open(path, "rb").read()
    assert len(raw) > 16, len(raw)
    hlen = struct.unpack("<Q", raw[:8])[0]
    hdr = json.loads(raw[8 : 8 + hlen].decode("utf-8"))
    for req in ("wte", "ln1_g", "wq", "wk", "wv", "wo", "ln2_g", "w_gate", "w_up", "w_down", "lnf_g", "lm_head"):
        assert req in hdr, f"missing tensor {req} in {list(hdr.keys())}"
        assert hdr[req]["dtype"] == "BF16", (req, hdr[req])
        lo, hi = hdr[req]["data_offsets"]
        assert 8 + hlen + hi <= len(raw), (req, lo, hi, len(raw))


def check_llm_train(ckpt_path):
    txt = sys.stdin.read()
    kv = parse_kv(txt)
    init_train = float(kv["init_train_loss"])
    final_train = float(kv["final_train_loss"])
    init_val = float(kv["init_val_loss"])
    final_val = float(kv["final_val_loss"])
    bf16_val = float(kv["bf16_val_loss"])
    assert init_train > 2.5, kv
    assert final_train < init_train * 0.55, (init_train, final_train)
    assert final_val < init_val * 0.70, (init_val, final_val)
    assert abs(bf16_val - final_val) < 0.05, (bf16_val, final_val)
    check_safetensors_bf16(ckpt_path)


def check_llm_gen(train_out_path):
    tkv = parse_kv(open(train_out_path).read())
    gkv = parse_kv(sys.stdin.read())
    want_val = float(tkv["bf16_val_loss"])
    got_val = float(gkv["reload_val_loss"])
    assert abs(got_val - want_val) <= 1e-3, (got_val, want_val)
    gen = gkv.get("generated", "")
    assert len(gen) >= 32, (len(gen), gen)
    # Every emitted character must be printable ASCII (space..~)
    assert all(32 <= ord(ch) <= 126 for ch in gen), repr(gen)
    # Must contain real spaces and alphabetic words (not degenerate single-char spam)
    assert " " in gen and len(set(gen)) >= 6, repr(gen)


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "cli_io":
        check_cli_io(sys.argv[2])
    elif mode == "llm_cert":
        check_llm_cert(sys.argv[2])
    elif mode == "llm_train":
        check_llm_train(sys.argv[2])
    elif mode == "llm_gen":
        check_llm_gen(sys.argv[2])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
