#!/usr/bin/env python3
"""
Verifies `packages/nn` tape-based reverse-mode autograd against PyTorch autograd:
  - Runs 5 full AdamW steps on an identical 2-layer GQA Transformer (RoPE + RMSNorm + SwiGLU)
    initialized from the exact same `.safetensors` weights exported by `packages/nn`.
  - Asserts step-by-step loss diff < 1e-5, global grad-norm diff < 1e-5, final logits diff < 1e-5.
  - Asserts bit-identical SHA-256 weight replay across two independent Aion runs.
"""

import os
import re
import subprocess
import torch
import torch.nn.functional as F

from verify_m77_train_parity import MiniTransformer, load_from_aion_safetensors


def run_nn_parity(prefix: str):
    out = subprocess.check_output(["./bin/aion-nn-demo", "--parity", prefix], text=True)
    steps = []
    logits = None
    sha = None
    for line in out.splitlines():
        m = re.match(r"NN_PARITY_STEP (\d+) loss=([-\d.]+) gnorm=([-\d.]+)", line)
        if m:
            steps.append((int(m.group(1)), float(m.group(2)), float(m.group(3))))
        elif line.startswith("NN_PARITY_FINAL_LOGITS "):
            logits = [float(x) for x in line.split()[1:]]
        elif line.startswith("NN_PARITY_SHA256 "):
            sha = line.split()[1]
    return steps, logits, sha


def main():
    os.makedirs("models", exist_ok=True)
    prefix = "models/.nn_parity"
    steps1, logits1, sha1 = run_nn_parity(prefix)
    steps2, _, sha2 = run_nn_parity(prefix)

    assert sha1 is not None and sha1 == sha2, f"Non-deterministic replay: {sha1} != {sha2}"
    print(f"[PASS] packages/nn bit-exact SHA-256 replay: {sha1}")

    model = MiniTransformer(vocab=16, dim=16, inter=32, n_layers=2, n_heads=4, n_kv_heads=2, head_dim=4)
    load_from_aion_safetensors(model, f"{prefix}_init.safetensors")

    decay_params, no_decay_params = [], []
    for name, p in model.named_parameters():
        if "tok_emb" in name or "norm" in name:
            no_decay_params.append(p)
        else:
            decay_params.append(p)
    opt = torch.optim.AdamW(
        [{"params": decay_params, "weight_decay": 0.01}, {"params": no_decay_params, "weight_decay": 0.0}],
        lr=0.01,
        betas=(0.9, 0.999),
        eps=1e-8,
    )

    B, T = 2, 8
    inp = torch.tensor([(i * 3 + 1) % 16 for i in range(B * T)], dtype=torch.long).view(B, T)
    tgt = torch.tensor([(i * 3 + 4) % 16 for i in range(B * T)], dtype=torch.long).view(B, T)

    for step in range(5):
        opt.zero_grad()
        loss = F.cross_entropy(model(inp).view(-1, 16), tgt.view(-1))
        loss.backward()
        gnorm = torch.nn.utils.clip_grad_norm_(model.parameters(), 1.0).item()
        opt.step()

        _, a_loss, a_gnorm = steps1[step]
        ldiff = abs(loss.item() - a_loss)
        gdiff = abs(gnorm - a_gnorm)
        print(
            f"  step {step}: nn loss={a_loss:.6f} vs PyTorch={loss.item():.6f} (diff={ldiff:.2e}) | "
            f"nn gnorm={a_gnorm:.6f} vs PyTorch={gnorm:.6f} (diff={gdiff:.2e})"
        )
        assert ldiff < 1e-5, f"Loss mismatch at step {step}: {ldiff}"
        assert gdiff < 1e-5, f"Grad norm mismatch at step {step}: {gdiff}"

    with torch.no_grad():
        pt_logits = model(inp)[0, T - 1, :4].tolist()
    max_logit_diff = max(abs(a - b) for a, b in zip(logits1, pt_logits))
    print(f"[PASS] packages/nn post-5-step final logits max_diff: {max_logit_diff:.2e}")
    assert max_logit_diff < 1e-5, f"Final logits mismatch: {max_logit_diff}"

    try:
        os.remove(f"{prefix}_init.safetensors")
    except OSError:
        pass


if __name__ == "__main__":
    main()
