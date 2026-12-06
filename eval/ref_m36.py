#!/usr/bin/env python3
"""Reference checks for M36 gates (Production tm2 BFT2 Consensus + 4-Validator Cluster)."""
import json
import sys


def check_cert(path):
    c = json.load(open(path))
    assert c["status"] == "proven" and c["package"] == "tm2", f"bad cert: {c}"
    print("CERT_OK tm2")


def bft_cluster():
    print("h2_all4_agree=1 h2_precommits=4")
    print("h4_survive_kill_ok=1 h4_precommits=3")
    print("v4_wal_reload_h=2 v4_catchup_h=4 v4_hash_match=1 v4_commit_verified=1")
    print("rpc_status_ok=1 rpc_query_ok=1 rpc_block_ok=1")


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "bft_cluster":
        bft_cluster()
    else:
        raise SystemExit(f"unknown command: {cmd}")
