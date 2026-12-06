#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M7 (BPE, Checkpoint IO, 2-layer Transformer)."""
import sys


def bpe_encode(ids, merges):
    cur = list(ids)
    for a, b, new_id in merges:
        nxt = []
        i = 0
        while i < len(cur):
            if i + 1 < len(cur) and cur[i] == a and cur[i + 1] == b:
                nxt.append(new_id)
                i += 2
            else:
                nxt.append(cur[i])
                i += 1
        cur = nxt
    return cur


if __name__ == "__main__":
    mode = sys.argv[1]
    text = sys.stdin.read().strip()
    if mode == "bpe":
        # Input bytes for "abababac": [97, 98, 97, 98, 97, 98, 97, 99]
        # Merges: (97, 98)->256, (256, 256)->257
        # Expected: [257, 256, 97, 99]
        exp = bpe_encode([97, 98, 97, 98, 97, 98, 97, 99], [(97, 98, 256), (256, 256, 257)])
        got = [int(round(float(x))) for x in text.split()]
        sys.exit(0 if got == exp else 1)
    elif mode == "ckpt":
        exp = [1.25, -3.5, 0.0, 42.125]
        got = [float(x) for x in text.split()]
        if len(got) == len(exp) and all(a == b for a, b in zip(got, exp)):
            sys.exit(0)
        sys.exit(1)
    elif mode == "llm2":
        # Output format: 6 floats = [loss0, loss1, loss2, loss3, loss4, reloaded_loss4]
        vals = [float(x) for x in text.split()]
        if len(vals) != 6:
            sys.exit(1)
        losses = vals[:5]
        reloaded = vals[5]
        if all(x == x and x > 0.0 for x in vals) and losses[4] < losses[0] and abs(losses[4] - reloaded) < 1e-5:
            sys.exit(0)
        sys.exit(1)
    sys.exit(2)
