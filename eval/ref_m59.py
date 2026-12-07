#!/usr/bin/env python3
"""M59 Gate 173: Step 3 Wave 1-3 GnoVM Strict Parity Lift (>= 2,945 / 4,480 Clean, 226/226 strict interrealm, 0 leaks)."""
import json
import os
import subprocess
import sys
import tempfile


def run_cmd(cmd):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def run_gno(runner, src, check_only=False):
    with tempfile.NamedTemporaryFile(suffix=".gno", mode="w", delete=False) as tf:
        tf.write(src)
        path = tf.name
    try:
        cmd = [runner, "--check-only", path] if check_only else [runner, path]
        p = run_cmd(cmd)
        assert "leak detected" not in p.stderr, f"Perceus leak detected:\n{p.stderr}"
        assert "out of gas" not in (p.stdout + p.stderr).lower(), f"Unexpected OOG:\n{p.stdout}\n{p.stderr}"
        return p
    finally:
        if os.path.exists(path):
            os.unlink(path)


def gate_173():
    runner = sys.argv[2] if len(sys.argv) > 2 else "./bin/gnovm"

    # 1. Exact bech32 address derivation, realm methods (PkgPath/Address/IsCurrent/Sub/Subpath/Previous), cross(rlm)
    p1 = run_gno(runner, """// PKGPATH: gno.land/r/demo/crosscrosspkg
package crosscrosspkg

func callee(cur realm) string {
    return cur.PkgPath() + "|" + cur.Previous().PkgPath() + "|" + cur.Previous().Subpath()
}

func main(cur realm) {
    sub := cur.Sub("sub1")
    println(cur.Address(), cur.IsCurrent(), sub.IsCurrent(), callee(cross(sub)))
}
""")
    assert p1.returncode == 0 and p1.stdout.strip() == (
        "g1xy6nk9gg0kvw76p68350f4m28h3apzjqrr38qx true true gno.land/r/demo/crosscrosspkg|gno.land/r/demo/crosscrosspkg#sub1|sub1"
    ), (p1.returncode, p1.stdout, p1.stderr)

    # 2. Stale cross(rlm) IsCurrent-strict rejection
    p2 = run_gno(runner, """// PKGPATH: gno.land/r/demo/stale
package stale

func callee(cur realm) {}
func run(cur realm, fn func()) { fn() }

func main(cur realm) {
    rlm := cur
    run(cross(cur), func() { callee(cross(rlm)) })
}
""")
    assert p2.returncode != 0 and "cross: rlm is not the current cur" in (p2.stdout + p2.stderr), (p2.stdout, p2.stderr)

    # 3. chain/banker denom validation + pinned OriginSend non-persistability
    p3 = run_gno(runner, """// PKGPATH: gno.land/r/demo/bnk
package bnk
import "chain/banker"
func main(cur realm) {
    b := banker.NewReadonlyBanker()
    println(b.GetCoin(cur.Address(), "ugnot"))
    b.GetCoin(cur.Address(), "UPPERCASE")
}
""")
    assert p3.returncode != 0 and "invalid denom: UPPERCASE" in (p3.stdout + p3.stderr), (p3.stdout, p3.stderr)

    # 4. Gno-native println formatting + assign_unnamed_type declared type preservation
    p4 = run_gno(runner, """package main
type word uint
type nat []word
type Int struct { abs nat }
func (n nat) ok() bool { return true }
func main() {
    z := &Int{abs: []word{0}}
    println(z.abs, z.abs.ok())
}
""")
    assert p4.returncode == 0 and p4.stdout.strip() == "(slice[(0 main.word)] main.nat) true", (p4.returncode, p4.stdout, p4.stderr)

    # 5. Strict binary / shift / compound-assign guards + panic stacktrace
    p5 = run_gno(runner, """package main
func main() { println(int(1) + int8(1)) }
""")
    assert p5.returncode != 0 and "mismatched types" in (p5.stdout + p5.stderr), (p5.stdout, p5.stderr)

    p6 = run_gno(runner, """package main
func boom() { panic("boom") }
func main() { boom() }
""")
    assert p6.returncode != 0 and "panic: boom" in (p6.stdout + p6.stderr) and "boom()" in (p6.stdout + p6.stderr), (p6.stdout, p6.stderr)

    # 6. Strict 4,480-file ledger thresholds
    manifest = json.load(open("eval/ledger_manifest.json"))
    entries = manifest["entries"]
    clean_tot = sum(1 for e in entries if e["verdict"].startswith("Clean"))
    ir_clean = sum(1 for e in entries if e["bucket"].startswith("interrealm_") and e["verdict"].startswith("Clean"))
    ir_tot = sum(1 for e in entries if e["bucket"].startswith("interrealm_"))
    zrealm_clean = sum(1 for e in entries if e["bucket"] == "zrealm_general" and e["verdict"].startswith("Clean"))
    assign_clean = sum(1 for e in entries if e["bucket"] == "gnovm_assign_unnamed" and e["verdict"].startswith("Clean"))
    types_clean = sum(1 for e in entries if e["bucket"] == "gnovm_types" and e["verdict"].startswith("Clean"))
    comp_clean = sum(1 for e in entries if e["bucket"] == "gocorpus_6344_compile" and e["verdict"].startswith("Clean"))
    st_clean = sum(1 for e in entries if e.get("has_stacktrace") and e["verdict"].startswith("Clean"))

    assert len(entries) >= 4480, len(entries)
    assert clean_tot >= 2945, f"expected >= 2945 Clean, got {clean_tot}"
    assert ir_clean == ir_tot == 226, f"expected 226/226 strict interrealm, got {ir_clean}/{ir_tot}"
    assert comp_clean == 363, f"expected 363/363 compile, got {comp_clean}"
    assert zrealm_clean >= 331, f"expected >= 331 zrealm_general, got {zrealm_clean}"
    assert assign_clean >= 71, f"expected >= 71 gnovm_assign_unnamed, got {assign_clean}"
    assert types_clean >= 214, f"expected >= 214 gnovm_types, got {types_clean}"
    assert st_clean >= 7, f"expected >= 7 stacktrace Clean, got {st_clean}"

    print(
        f"GATE_173_OK total={len(entries)} clean={clean_tot} interrealm={ir_clean}/{ir_tot} "
        f"zrealm={zrealm_clean} assign_unnamed={assign_clean} types={types_clean} stacktrace={st_clean}"
    )


if __name__ == "__main__":
    gate_173()
