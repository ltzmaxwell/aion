#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M18 (v0.2 Go/Gno syntax, structs, emit-gno gnoprove bridge). Stdlib only.

Modes:
  v2syntax                        verify pass_44 stdout (clamp, sum_to, pure grad_x, kernel rms_scale)
  v2cert <cert.json>              verify pass_44 cert is proven with loop invariant + ensures
  vault                           verify pass_45 stdout (deposit/withdraw/transfer final balances)
  vaultcert <cert.json>           verify pass_45 cert is proven with struct field ensures
  emitgno_vault <file.gno>        verify aionc emit-gno output for pass_45 has gnoprove owns/reads/requires/ensures
  emitgno_v2 <file.gno>           verify aionc emit-gno output for pass_44 has gnoprove pure/invariant/requires/ensures
"""
import json
import math
import re
import sys


def load(path):
    with open(path) as f:
        return json.load(f)


def check_v2syntax():
    got = [float(v) for v in sys.stdin.read().split()]
    # clamp(-3,0,10)=0, clamp(7,0,10)=7, sum_to(10)=45, grad of 0.5*sum(x^2) at [1,-2,3,4]=[1,-2,3,4], kernel scaled [2,-4,6,8]
    want = [0.0, 7.0, 45.0, 1.0, -2.0, 3.0, 4.0, 2.0, -4.0, 6.0, 8.0]
    assert len(got) == len(want), (len(got), got)
    md = max(abs(a - b) for a, b in zip(got, want))
    assert md <= 1e-5, (md, got, want)


def check_v2cert(path):
    d = load(path)
    assert d.get("status") == "proven", d
    obs = d.get("obligations", [])
    kinds = {o.get("kind") for o in obs}
    assert {"invariant_base", "invariant_step", "ensures"} <= kinds, obs
    ens_fns = {o.get("fn") for o in obs if o.get("kind") == "ensures" and o.get("status") == "proven"}
    assert {"clamp", "sum_to"} <= ens_fns, ens_fns
    assert all(o.get("status") == "proven" for o in obs), obs


def check_vault():
    got = [float(v) for v in sys.stdin.read().split()]
    # a starts 100 (limit 500), deposit 150 -> 250; b starts 50 (limit 500);
    # can_withdraw(a, 200) -> 1, can_withdraw(a, 300) -> 0;
    # transfer(mut a, mut b, 80) -> a=170, b=130
    want = [250.0, 1.0, 0.0, 170.0, 130.0]
    assert got == want, (got, want)


def check_vaultcert(path):
    d = load(path)
    assert d.get("status") == "proven", d
    obs = d.get("obligations", [])
    ens_fns = {o.get("fn") for o in obs if o.get("kind") == "ensures" and o.get("status") == "proven"}
    assert {"deposit", "transfer"} <= ens_fns, ens_fns
    assert all(o.get("status") == "proven" for o in obs), obs


def check_emitgno_vault(path):
    s = open(path).read()
    assert "package main" in s, s
    assert "type Vault struct" in s, s
    assert re.search(r"\bbalance\s+int64\b", s) and re.search(r"\blimit\s+int64\b", s), s
    assert ("// @ preserves owns(v.balance)" in s or "// @ preserves v != nil && owns(v.balance)" in s) and "owns(v.limit)" in s, s
    assert ("// @ preserves reads(v.balance)" in s or "// @ preserves v != nil && reads(v.balance)" in s) and "reads(v.limit)" in s, s
    assert "// @ requires " in s and "// @ ensures " in s, s
    assert "func deposit(v *Vault, amt int64) int64" in s, s
    assert "func can_withdraw(v *Vault, amt int64) int64" in s, s
    assert "func transfer(from *Vault, to *Vault, amt int64) int64" in s, s
    # No Rust/Aion-only syntax leaked
    assert "fn " not in s and "->" not in s and "mut " not in s and "borrow " not in s, s


def check_emitgno_v2(path):
    s = open(path).read()
    assert "package main" in s, s
    assert "func clamp(x int64, lo int64, hi int64) int64" in s, s
    assert "// @ requires " in s and "// @ ensures " in s, s
    assert "// @ invariant " in s, s
    assert "for i < n" in s, s
    assert "fn " not in s and "->" not in s and "while " not in s, s


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "v2syntax":
        check_v2syntax()
    elif mode == "v2cert":
        check_v2cert(sys.argv[2])
    elif mode == "vault":
        check_vault()
    elif mode == "vaultcert":
        check_vaultcert(sys.argv[2])
    elif mode == "emitgno_vault":
        check_emitgno_vault(sys.argv[2])
    elif mode == "emitgno_v2":
        check_emitgno_v2(sys.argv[2])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
