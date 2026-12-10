#!/usr/bin/env python3
"""M47 reference checks: Native bool/implication + SMT-LIB2 verifier, TrustSummary & Anti-Fraud Mutation Testing."""
import json
import os
import shutil
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
AIONC = os.path.join(ROOT, "bin", "aionc")


def check_certs(gnovm_cert: str, tm2_cert: str, aionland_cert: str) -> None:
    specs = [
        ("gnovm", gnovm_cert, {"lend_loan_is_live", "ro_write_permitted"}),
        ("tm2", tm2_cert, {"bft_has_quorum_bool", "bft_quorum_intersection_theorem"}),
        ("aionland", aionland_cert, {"bank_can_debit", "bank_transfer_calc"}),
    ]
    for name, path, must_have in specs:
        c = json.load(open(path))
        assert c.get("prover") == "aion-lia-smt-v2", f"{name}: unexpected prover {c.get('prover')}"
        assert c.get("status") == "proven", f"{name}: expected proven, got {c.get('status')}"
        ts = c.get("trust_summary")
        assert isinstance(ts, dict), f"{name}: missing trust_summary"
        for k in ("proven_fns", "runtime_checked_fns", "unsafe_fns"):
            assert isinstance(ts.get(k), list), f"{name}: missing trust_summary.{k}"
        pf = set(ts["proven_fns"])
        missing = must_have - pf
        assert not missing, f"{name}: missing real proven fns in trust_summary.proven_fns: {missing}"
    print("M47_CERTS_OK")


def check_smt(avl_cert: str, crypto_cert: str, binary_cert: str, tm2_cert: str, gnovm_cert: str) -> None:
    targets = [
        (["--dep-cert", avl_cert], "packages/gnovm"),
        (["--dep-cert", crypto_cert, "--dep-cert", binary_cert, "--dep-cert", avl_cert], "packages/tm2"),
        (["--dep-cert", crypto_cert, "--dep-cert", binary_cert, "--dep-cert", avl_cert, "--dep-cert", tm2_cert, "--dep-cert", gnovm_cert], "packages/aionland"),
    ]
    total_queries = 0
    for flags, pkg in targets:
        p = subprocess.run([AIONC, "emit-smt"] + flags + [pkg], cwd=ROOT, capture_output=True, text=True, timeout=30)
        assert p.returncode == 0, f"emit-smt failed for {pkg}: {p.stderr}"
        smt = p.stdout
        assert "(set-logic QF_LIA)" in smt or "(set-logic QF_NIA)" in smt, f"{pkg}: missing QF_LIA/QF_NIA header"
        assert "(check-sat)" in smt and "(assert (not " in smt, f"{pkg}: missing SMT obligations"
        assert smt.count("(") == smt.count(")"), f"{pkg}: unbalanced parentheses in SMT-LIB2 output"
        total_queries += smt.count("(check-sat)")
    assert total_queries >= 50, f"expected >= 50 SMT queries across chain stack, got {total_queries}"
    print(f"M47_SMT_OK queries={total_queries}")


def run_mutation(pkg_src: str, rel_file: str, old: str, new: str, dep_flags: list, want_fn: str, check_cex) -> None:
    tmp = tempfile.mkdtemp(prefix="aion_m47_mut_")
    try:
        pkg_name = os.path.basename(pkg_src)
        dst = os.path.join(tmp, pkg_name)
        os.makedirs(dst, exist_ok=True)
        for sib in ("tm2", "gnovm"):
            if sib != pkg_name:
                os.symlink(os.path.join(ROOT, "packages", sib), os.path.join(tmp, sib))
        for fn in os.listdir(pkg_src):
            if fn.endswith(".ao"):
                shutil.copy2(os.path.join(pkg_src, fn), os.path.join(dst, fn))
        target = os.path.join(dst, rel_file)
        text = open(target).read()
        assert old in text, f"mutation target not found in {rel_file}: {old!r}"
        mutated = text.replace(old, new, 1)
        open(target, "w").write(mutated)
        p = subprocess.run([AIONC, "check", "--json"] + dep_flags + [dst], cwd=ROOT, capture_output=True, text=True, timeout=30)
        assert p.returncode != 0, f"MUTATION ESCAPED! {rel_file} bug was NOT rejected by prover!"
        diag = json.loads(p.stdout + p.stderr)
        ec = diag.get("error_code")
        assert ec in ("E302_POSTCONDITION_UNPROVEN", "E301_CONTRACT_VIOLATION"), f"unexpected diag for {rel_file}: {diag}"
        assert want_fn in diag.get("message", ""), f"expected {want_fn} in diag message: {diag}"
        if check_cex is not None:
            assert ec == "E302_POSTCONDITION_UNPROVEN", f"expected E302 with counterexample for {rel_file}: {diag}"
            cex = diag.get("counterexample")
            assert isinstance(cex, dict) and check_cex(cex), f"invalid counterexample for {rel_file}: {cex}"
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def check_mutations(avl_cert: str, crypto_cert: str, binary_cert: str, tm2_cert: str, gnovm_cert: str) -> None:
    # 1. Mutate packages/gnovm/lend.ao: drop !view_only in live lend_loan_is_live
    run_mutation(
        os.path.join(ROOT, "packages", "gnovm"),
        "lend.ao",
        "if has_loan && !view_only && same_realm && same_cross && loan_depth < frames_len {",
        "if has_loan && same_realm && same_cross && loan_depth < frames_len {",
        ["--dep-cert", avl_cert],
        "lend_loan_is_live",
        lambda cex: cex.get("view_only") is True and cex.get("has_loan") is True,
    )
    # 2. Mutate packages/gnovm/callstart.ao: drop !is_global in live ro_write_permitted
    run_mutation(
        os.path.join(ROOT, "packages", "gnovm"),
        "callstart.ao",
        "    if is_global {\n        return false\n    }",
        "    if false {\n        return false\n    }",
        ["--dep-cert", avl_cert],
        "ro_write_permitted",
        lambda cex: cex.get("is_global") is True,
    )
    # 3. Mutate packages/tm2/bft_consensus.ao: weaken Byzantine quorum >2/3 to >1/2 in bft_has_quorum_bool
    run_mutation(
        os.path.join(ROOT, "packages", "tm2"),
        "bft_consensus.ao",
        "return power_sum * 3 > total * 2",
        "return power_sum * 2 > total",
        ["--dep-cert", crypto_cert, "--dep-cert", binary_cert, "--dep-cert", avl_cert],
        "bft_has_quorum_bool",
        lambda cex: cex["power_sum"] * 2 > cex["total"] and cex["power_sum"] * 3 <= cex["total"] * 2,
    )
    # 4. Mutate packages/aionland/sdk.ao: break coin conservation in live bank_transfer_calc
    run_mutation(
        os.path.join(ROOT, "packages", "aionland"),
        "sdk.ao",
        "nt := to_bal + amount",
        "nt := to_bal + amount + 1",
        ["--dep-cert", crypto_cert, "--dep-cert", binary_cert, "--dep-cert", avl_cert, "--dep-cert", tm2_cert, "--dep-cert", gnovm_cert],
        "bank_transfer_calc",
        None,
    )
    # 5. Mutate packages/aionland/sdk.ao: drop overdraft check in live bank_can_debit
    run_mutation(
        os.path.join(ROOT, "packages", "aionland"),
        "sdk.ao",
        "if amount > 0 && from_bal >= amount {",
        "if amount > 0 {",
        ["--dep-cert", crypto_cert, "--dep-cert", binary_cert, "--dep-cert", avl_cert, "--dep-cert", tm2_cert, "--dep-cert", gnovm_cert],
        "bank_can_debit",
        lambda cex: cex["amount"] > 0 and cex["from_bal"] < cex["amount"],
    )
    print("M47_MUTATIONS_OK killed=5/5")


if __name__ == "__main__":
    cmd = sys.argv[1]
    if cmd == "certs":
        check_certs(sys.argv[2], sys.argv[3], sys.argv[4])
    elif cmd == "smt":
        check_smt(sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5], sys.argv[6])
    elif cmd == "mutations":
        check_mutations(sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5], sys.argv[6])
    else:
        raise SystemExit(f"unknown cmd: {cmd}")
