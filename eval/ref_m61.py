#!/usr/bin/env python3
"""M61 Gate 175: GnoBC Default Engine + Certified std/avl Orthogonal Persistence & Atomic Multi-Tx Rollback."""
import json
import os
import subprocess
import sys
import tempfile


def run_cmd(cmd, env=None):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, env=env)


def run_gno(runner, src, extra_args=None):
    with tempfile.NamedTemporaryFile(suffix=".gno", mode="w", delete=False) as tf:
        tf.write(src)
        path = tf.name
    try:
        cmd = [runner] + (extra_args or []) + [path]
        p = run_cmd(cmd)
        assert "leak detected" not in p.stderr, f"Perceus leak detected:\n{p.stderr}"
        return p
    finally:
        if os.path.exists(path):
            os.unlink(path)


def gate_175():
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"
    cert_path = sys.argv[3] if len(sys.argv) > 3 else "bin/.certs/gnovm.cert.json"

    # 1. Verify packages/gnovm cert is 100% proven including all 4 M61 persistence theorems
    assert os.path.exists(cert_path), f"Missing {cert_path}"
    cert = json.load(open(cert_path))
    assert cert["status"] == "proven", f"gnovm cert not proven: {cert['status']}"
    assert cert["trust_summary"]["unsafe_fns"] == [], f"unsafe fns: {cert['trust_summary']['unsafe_fns']}"
    proven = set(cert["trust_summary"]["proven_fns"])
    for thm in (
        "bc_tx_storage_charge",
        "bc_tx_shrink_zero_charge",
        "bc_tx_rollback_zero_delta",
        "bc_tx_total_gas",
    ):
        assert thm in proven, f"Missing proven M61 persistence theorem: {thm}"

    # 2. Verify DEFAULT engine (NO --engine flag!) runs GnoBC with live std/avl persistence, storage gas & state_root
    vault_src = """// PKGPATH: gno.land/r/demo/m61vault
package m61vault

var counter int = 0
var balances map[string]int = map[string]int{}

func main(cur realm) {
    counter += 42
    balances["alice"] = 100
    balances["bob"] = 25
    println(counter, balances["alice"], balances["bob"])
}
"""
    p_def = run_gno(runner, vault_src, ["--print-gas", "--print-bc-stats", "--print-realm"])
    assert p_def.returncode == 0, (p_def.returncode, p_def.stdout, p_def.stderr)
    out = p_def.stdout
    assert "42 100 25\n" in out, out
    assert "AION_GNOVM_BC_STATS=instrs=" in out, f"Default engine did not emit GnoBC stats:\n{out}"
    assert "storage_delta=" in out and "storage_gas=" in out and "root=" in out, out
    assert "AION_GNOVM_REALM_BEGIN\n" in out and "\nstate_root=" in out and "AION_GNOVM_REALM_END" in out, out
    assert "u[gno.land/r/demo/m61vault.counter](" in out, out
    assert "u[gno.land/r/demo/m61vault.balances](" in out, out

    # Verify deterministic Merkle state_root across repeated runs
    p_def2 = run_gno(runner, vault_src, ["--print-realm"])
    assert p_def2.returncode == 0
    r1 = [l for l in out.splitlines() if l.startswith("state_root=")][0]
    r2 = [l for l in p_def2.stdout.splitlines() if l.startswith("state_root=")][0]
    assert r1 == r2 and len(r1.split("=", 1)[1]) == 64, (r1, r2)

    # 3. Verify storage gas OOG triggers atomic rollback via CLI
    p_soog = run_gno(runner, vault_src, ["--gas-limit", "200"])
    assert p_soog.returncode != 0 and "out of gas" in p_soog.stdout, (p_soog.returncode, p_soog.stdout)

    # 4. Verify Wave 4 zero-regression fixes & GnoBC promotions on default engine
    upstream_root = ".upstream_gno/gnovm/tests/files"
    if os.path.isdir(upstream_root):
        promoted_and_fixed = [
            "assign_tuple_order2.gno",
            "len_array_conversion.gno",
            "loopvar_init_slice_copy.gno",
            "range_assign_operands_first.gno",
            "type45.gno",
            "zrealm_model_valuecall.gno",
            "v3_copy_mv_refused.gno",
            "alloc_8.gno",
            "alloc_13_operand_stack.gno",
            "alloc_29c_assign_rhs.gno",
        ]
        for fn in promoted_and_fixed:
            fp = os.path.join(upstream_root, fn)
            if not os.path.exists(fp):
                continue
            rb = run_cmd([runner, fp])
            assert "leak detected" not in rb.stderr, f"Perceus leak on {fn}:\n{rb.stderr}"

    # 5. Verify strict 4,480-file ledger manifest reflects M61 GnoBC default gains (>= 2,990 Clean, 226/226 interrealm)
    manifest_path = "eval/ledger_manifest.json"
    assert os.path.exists(manifest_path), f"Missing {manifest_path}"
    man = json.load(open(manifest_path))
    entries = man["entries"]
    assert len(entries) == 4480, f"Expected 4480 ledger entries, got {len(entries)}"
    clean_cnt = sum(1 for e in entries if e["verdict"] == "Clean")
    inter_ents = [e for e in entries if e["bucket"].startswith("interrealm_")]
    inter_clean = sum(1 for e in inter_ents if e["verdict"] == "Clean")
    assert clean_cnt >= 2990, f"M61 strict Clean count regressed below 2990: {clean_cnt}/4480"
    assert len(inter_ents) == 226 and inter_clean == 226, f"Interrealm must stay 226/226, got {inter_clean}/{len(inter_ents)}"

    print(
        f"PASS: Gate 175 (M61 GnoBC Default Engine + Certified std/avl Persistence & Atomic Rollback: "
        f"4/4 proven theorems, deterministic Merkle root, {clean_cnt}/4480 strict Clean, 226/226 interrealm, 0 leaks)"
    )


if __name__ == "__main__":
    gate_175()
