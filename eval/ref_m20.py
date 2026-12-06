#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M20 (Slices, str ops, tagged enum/match). Stdlib only."""
import json
import sys


def check_slices_cert(path):
    d = json.load(open(path))
    assert d.get("status") == "proven", d
    obs = d.get("obligations", [])
    kinds = {o.get("kind") for o in obs}
    assert {"invariant_base", "invariant_step", "ensures"} <= kinds, obs
    assert all(o.get("status") == "proven" for o in obs), obs


def check_slices_str():
    got = sys.stdin.read().strip()
    want = "total=105 sub=55 pos=7 eq=1 parsed=1234 g=hello, aion! back=HTTS nwords=3"
    assert got == want, (got, want)


def check_enum_match():
    got = sys.stdin.read().strip()
    want = "err=non-positive: -5 r1=42 r2=-1 r3=0 m=129"
    assert got == want, (got, want)


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "slices_cert":
        check_slices_cert(sys.argv[2])
    elif mode == "slices_str":
        check_slices_str()
    elif mode == "enum_match":
        check_enum_match()
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
