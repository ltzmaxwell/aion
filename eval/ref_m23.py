#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M23 (aion.land verified realms, replay determinism, emit-gno). Stdlib only."""
import hashlib
import json
import sys


def check_realm_cert(path, pkg):
    d = json.load(open(path))
    assert d.get("status") == "proven", d
    assert d.get("package") == pkg, d


def check_gno_realms(vault_gno, bank_gno, boards_gno):
    vs = open(vault_gno).read()
    bs = open(bank_gno).read()
    bds = open(boards_gno).read()
    assert "package vault" in vs and ("// @ preserves owns(v.balance)" in vs or "// @ preserves v != nil && owns(v.balance)" in vs) and ("// @ preserves reads(v.balance)" in vs or "// @ preserves v != nil && reads(v.balance)" in vs), vs
    assert "package bank" in bs and "map[string]int64" in bs and "// @ requires amt >= 0" in bs, bs
    assert "package boards" in bds and "map[string]string" in bds and "bank.transfer" in bds, bds


def check_engine_replay(txlog_path):
    txt = sys.stdin.read()
    kv = {}
    for ln in txt.splitlines():
        if "=" in ln:
            k, v = ln.split("=", 1)
            kv[k.strip()] = v.strip()
    assert kv["live_root"] == kv["replay_root"], kv
    assert len(kv["live_root"]) == 64, kv
    # Expected final bank balances:
    # mint alice 1000, mint bob 200, transfer alice->bob 150 (alice=850, bob=350),
    # board post #1 by alice fee 25 -> treasury (alice=825, treasury=25),
    # board post #2 by bob fee 25 -> treasury (bob=325, treasury=50).
    want_bank = '{"alice":825,"bob":325,"treasury":50}'
    want_posts = '{"p1":"alice: welcome to aion.land","p2":"bob: zero-gc verified realms"}'
    want_root = hashlib.sha256((want_bank + "|" + want_posts).encode()).hexdigest()
    assert kv["live_root"] == want_root, (kv["live_root"], want_root)
    assert kv["vault_balance"] == "170", kv
    assert kv["gas_used"] == "500", kv
    assert "# r/bank" in txt and "alice: 825" in txt, txt
    assert "# r/boards" in txt and "welcome to aion.land" in txt, txt
    # Verify append-only tx log was persisted on disk
    log_lines = [l for l in open(txlog_path).read().splitlines() if l.strip()]
    assert len(log_lines) == 5, log_lines


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "realm_cert":
        check_realm_cert(sys.argv[2], sys.argv[3])
    elif mode == "gno_realms":
        check_gno_realms(sys.argv[2], sys.argv[3], sys.argv[4])
    elif mode == "engine_replay":
        check_engine_replay(sys.argv[2])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
