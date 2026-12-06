#!/usr/bin/env python3
"""Immutable ground-truth oracle for Aion M11 (packages, dependency certs, proof composition). Stdlib only.

Modes:
  imports                        check pass_25 stdout (values computed through package mathx)
  pkgcert  <mathx.cert.json>     check the package certificate of eval/tests/pkg/mathx
  maincert <main.cert.json> <mathx.cert.json>
                                 check the importer's certificate: pinned dep hash, no re-listed
                                 dependency obligations, composed `ensures` of step2 proven
"""
import json
import sys

MATHX_FNS = {"inc_pos", "add_margin", "bump"}


def inc_pos(x):
    assert x >= 1
    return x + 1


def add_margin(x, m):
    assert m >= 0
    return x + m


def bump(acc, by):
    assert by >= 1
    return acc + by


def expected_imports():
    total = bump(10, 5)
    a = inc_pos(4) + 1
    b = add_margin(a, 2)
    return [float(total), float(a), float(b)]


def short(name):
    return (name or "").split(".")[-1]


def check_imports():
    got = [float(v) for v in sys.stdin.read().split()]
    want = expected_imports()
    assert got == want, (got, want)


def load(path):
    with open(path) as f:
        return json.load(f)


def check_pkgcert(path):
    d = load(path)
    assert d.get("package") == "mathx", d.get("package")
    assert d.get("status") == "proven"
    assert str(d.get("file_hash", "")).startswith("sha256:")
    assert str(d.get("cert_hash", "")).startswith("sha256:")
    obs = d.get("obligations", [])
    ens = {short(o["fn"]) for o in obs if o.get("kind") == "ensures" and o.get("status") == "proven"}
    assert ens == MATHX_FNS, ens
    assert all(short(o.get("fn")) in MATHX_FNS for o in obs)


def check_maincert(main_path, pkg_path):
    m, p = load(main_path), load(pkg_path)
    assert m.get("status") == "proven", m.get("status")
    deps = m.get("deps", [])
    assert [(x.get("package"), x.get("cert_hash")) for x in deps] == [("mathx", p["cert_hash"])], deps
    obs = m.get("obligations", [])
    # Dependency obligations are trusted from its certificate, never re-proved here.
    assert not any(short(o.get("fn")) in MATHX_FNS for o in obs)
    assert any(o.get("fn") == "step2" and o.get("kind") == "ensures" and o.get("status") == "proven" for o in obs)
    calls = {short(o.get("callee")) for o in obs if o.get("kind") == "requires"}
    assert MATHX_FNS <= calls, calls
    assert all(o.get("status") == "proven" for o in obs)


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode == "imports":
        check_imports()
    elif mode == "pkgcert":
        check_pkgcert(sys.argv[2])
    elif mode == "maincert":
        check_maincert(sys.argv[2], sys.argv[3])
    else:
        print("unknown mode", mode, file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
