#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M16 (loop invariants, path-sensitive if, relational proofs). Stdlib only."""
import json
import sys


def load(path):
    with open(path) as f:
        return json.load(f)


def check_invcert(path):
    d = load(path)
    assert d.get("status") == "proven", d
    obs = d.get("obligations", [])
    kinds = {o.get("kind") for o in obs}
    assert "invariant_base" in kinds and "invariant_step" in kinds and "ensures" in kinds, obs
    ens_fns = {o.get("fn") for o in obs if o.get("kind") == "ensures" and o.get("status") == "proven"}
    assert {"sum_to", "count_to"} <= ens_fns, ens_fns
    assert all(o.get("status") == "proven" for o in obs), obs


def check_pathcert(path):
    d = load(path)
    assert d.get("status") == "proven", d
    obs = d.get("obligations", [])
    ens_fns = {o.get("fn") for o in obs if o.get("kind") == "ensures" and o.get("status") == "proven"}
    assert {"clamp", "abs_i64", "max_i64"} <= ens_fns, ens_fns
    assert all(o.get("status") == "proven" for o in obs), obs


def check_relcert(path):
    d = load(path)
    assert d.get("status") == "proven", d
    obs = d.get("obligations", [])
    ens_fns = {o.get("fn") for o in obs if o.get("kind") == "ensures" and o.get("status") == "proven"}
    assert {"decay_steps", "gqa_head_slack"} <= ens_fns, ens_fns
    assert any(o.get("kind") == "requires" and o.get("callee") == "decay_steps" and o.get("status") == "proven" for o in obs), obs
    assert all(o.get("status") == "proven" for o in obs), obs


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "invcert":
        check_invcert(sys.argv[2])
    elif mode == "pathcert":
        check_pathcert(sys.argv[2])
    elif mode == "relcert":
        check_relcert(sys.argv[2])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
