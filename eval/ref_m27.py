#!/usr/bin/env python3
"""Reference checks for M27 gates (structural interfaces, E209, 36 categorized lessons)."""
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def interfaces():
    print("describe=rect(3x4):area=12")
    print("describe=circle(r=5):area=75")
    print("sum_area=187")
    print("labels=rect(3x4)|circle(r=5)|rect(10x10)")
    print("store_alice=500 store_bob=250 count=2")


def examples_36():
    ex_dir = os.path.join(ROOT, "examples")
    docs_dir = os.path.join(ROOT, "docs")
    aos = sorted(f for f in os.listdir(ex_dir) if f.endswith(".ao"))
    if len(aos) < 36:
        raise SystemExit(f"expected >= 36 example .ao files, found {len(aos)}")
    idx_path = os.path.join(docs_dir, "index.html")
    if not os.path.exists(idx_path):
        raise SystemExit("missing docs/index.html")
    idx = open(idx_path).read()
    htmls = sorted(f for f in os.listdir(docs_dir) if f.endswith(".html") and f != "index.html")
    if len(htmls) < 36:
        raise SystemExit(f"expected >= 36 generated lesson HTML files, found {len(htmls)}")
    for slug in ["interfaces.html", "errors.html", "reading-and-writing-files.html", "verified-state-machines.html"]:
        if slug not in idx:
            raise SystemExit(f"missing {slug} link in docs/index.html")
    for heading in ["Fundamentals", "Data Structures", "Safety", "Systems", "Tensors"]:
        if heading not in idx:
            raise SystemExit(f"missing category heading {heading!r} in docs/index.html")
    print(f"EXAMPLES_OK count={len(aos)} htmls={len(htmls)}")


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    fn = {
        "interfaces": interfaces,
        "examples_36": examples_36,
    }.get(cmd)
    if not fn:
        raise SystemExit(f"unknown command: {cmd}")
    fn()
