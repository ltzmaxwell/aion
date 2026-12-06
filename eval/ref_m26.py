#!/usr/bin/env python3
"""Reference checks for M26 gates (generic RC slices, multi-return, Ref[T] trees, 30 lessons)."""
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def generic_slices_multiret():
    print("accts=alice:150,bob:80,carol:220")
    print("sub=bob:80,carol:220")
    print("events=mint:50|burn:20|note:genesis")
    print("parse_ok=420 err=none")
    print("parse_bad=0 err=negative amount: -15")
    print("discard_ok=99")
    print("kv=host=aion.land ok=1")


def ref_tree():
    print("inorder=alpha:10,beta:20,delta:40,gamma:30")
    print("lookup_gamma=30 lookup_missing=-1")
    print("updated_beta=250")
    print("refs_len=3 first=alpha tags=2")


def examples_30():
    ex_dir = os.path.join(ROOT, "examples")
    docs_dir = os.path.join(ROOT, "docs")
    aos = sorted(f for f in os.listdir(ex_dir) if f.endswith(".ao"))
    if len(aos) < 30:
        raise SystemExit(f"expected >= 30 example .ao files, found {len(aos)}")
    idx_path = os.path.join(docs_dir, "index.html")
    if not os.path.exists(idx_path):
        raise SystemExit("missing docs/index.html")
    idx = open(idx_path).read()
    htmls = sorted(f for f in os.listdir(docs_dir) if f.endswith(".html") and f != "index.html")
    if len(htmls) < 30:
        raise SystemExit(f"expected >= 30 generated lesson HTML files, found {len(htmls)}")
    for slug in ["generic-slices.html", "multiple-return-values.html", "rc-heap-refs.html"]:
        if slug not in idx:
            raise SystemExit(f"missing {slug} link in docs/index.html")
    print(f"EXAMPLES_OK count={len(aos)} htmls={len(htmls)}")


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    fn = {
        "generic_slices_multiret": generic_slices_multiret,
        "ref_tree": ref_tree,
        "examples_30": examples_30,
    }.get(cmd)
    if not fn:
        raise SystemExit(f"unknown command: {cmd}")
    fn()
