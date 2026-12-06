#!/usr/bin/env python3
"""Reference checks for M38 gates (non-vacuous formal verification of gnovm, tm2, aionland)."""
import json
import sys


def check_cert_min(path, pkg, min_obs):
    c = json.load(open(path))
    assert c["status"] == "proven" and c["package"] == pkg, f"bad cert: {c}"
    obs = c.get("obligations", [])
    proven = [o for o in obs if o.get("status") == "proven"]
    assert len(proven) >= min_obs, f"{pkg}: expected >= {min_obs} proven obligations, got {len(proven)}"
    print(f"CERT_NONVACUOUS_OK {pkg} proven={len(proven)}")


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    if cmd == "cert_min":
        check_cert_min(sys.argv[2], sys.argv[3], int(sys.argv[4]))
    else:
        raise SystemExit(f"unknown command: {cmd}")
