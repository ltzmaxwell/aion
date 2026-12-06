#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M21 (Deterministic Map + std/encoding JSON & SHA-256). Stdlib only."""
import hashlib
import json
import sys


def sha(s: str) -> str:
    return hashlib.sha256(s.encode("utf-8")).hexdigest()


def check_map_sha():
    lines = [ln.strip() for ln in sys.stdin.read().strip().splitlines()]
    want_s1 = "alice=120,bob=50,charlie=30"
    want_h1 = sha(want_s1)
    assert lines == [
        f"s1={want_s1}",
        f"h1={want_h1}",
        "same=1 del=1 len=3 has=10 host=aion.land ct=application/json",
    ], lines


def check_encoding_cert(path):
    d = json.load(open(path))
    assert d.get("status") == "proven", d
    assert d.get("package") == "encoding", d


def check_encoding():
    lines = [ln.strip() for ln in sys.stdin.read().strip().splitlines()]
    j1 = '{"a":1,"m":2,"z":3}'
    jmeta = '{"app":"aion.land","quote":"hi \\"aion\\"\\nline2"}'
    assert lines == [
        f"j1={j1}",
        f"r1={sha(j1)}",
        "same=1",
        f"jmeta={jmeta}",
        f"rmeta={sha(jmeta)}",
    ], lines


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "map_sha":
        check_map_sha()
    elif mode == "enc_cert":
        check_encoding_cert(sys.argv[2])
    elif mode == "encoding":
        check_encoding()
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
