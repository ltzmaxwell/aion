#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M25 (bitwise, !, true/false, break/continue, struct methods, defer, 24 examples). Stdlib only."""
import glob
import json
import sys


def check_bitwise_ctrl():
    got = sys.stdin.read().strip()
    # i = 0,1,(skip 2),3,(skip 4),5,6,(break 7) -> sum = 0+1+3+5+6 = 15
    want = "bits=36,4,43,21 inv=1 sum=15 log=v0,v1,v3,v5,v6"
    assert got == want, (got, want)


def check_methods_cert(path):
    d = json.load(open(path))
    assert d.get("status") == "proven", d
    obs = d.get("obligations", [])
    assert len(obs) >= 3, obs
    assert all(o.get("status") == "proven" for o in obs), obs


def check_methods_defer():
    got = sys.stdin.read().strip()
    want = "EARLY D2 D1 NORMAL D2 D1 bal=250 a=250 ok=10 r=79"
    assert got == want, (got, want)


def check_examples_count():
    ao_files = sorted(glob.glob("examples/[0-9][0-9]_*.ao"))
    html_files = sorted(glob.glob("docs/*.html"))
    assert len(ao_files) >= 24, (len(ao_files), ao_files)
    assert len(html_files) >= 25, len(html_files)  # index.html + >=24 lessons


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "bitwise_ctrl":
        check_bitwise_ctrl()
    elif mode == "methods_cert":
        check_methods_cert(sys.argv[2])
    elif mode == "methods_defer":
        check_methods_defer()
    elif mode == "examples_24":
        check_examples_count()
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
