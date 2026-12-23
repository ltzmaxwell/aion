#!/usr/bin/env python3
"""Does a planted bug make the compiler remove a run-time check that it should keep?

judge.py base <aionc>  stores what the unbroken compiler does
judge.py <repo copy>   builds the copy and compares; for `mutate -judge`

BAD: removes a check that can really fail (nearmiss.ao).  MORE: removes one more elsewhere, look at it.
REFUSED: the separate checker stopped a wrong proof.  LESS: removes fewer.  LOST: refuses a valid program.
"""
import json, os, re, subprocess, sys, tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
SAVED = os.environ.get("JUDGE_BASE", os.path.join(tempfile.gettempdir(), "aion-judge.json"))
NEAR = os.path.join(ROOT, "eval/mutation/nearmiss")
TARGETS = [os.path.join(ROOT, t) for t in """
src/stdlib/crypto src/stdlib/hash src/stdlib/time src/stdlib/http src/stdlib/bigint src/stdlib/toml
src/stdlib/ml src/stdlib/fmt src/stdlib/ws src/stdlib/proto src/stdlib/sort src/stdlib/math packages/nn
examples/41_ghost_lemmas.ao examples/29_sorting.ao benchmarks/01_clearing_p99/main.ao
eval/tests/pass_mem_2_6_with_mut_nested.ao eval/tests/pass_77_m51_mem_model.ao
case-studies/protocol-core/v2_proven_core/bft case-studies/protocol-core/v2_proven_core/merkle
case-studies/clearing-engine/v2_proven_core/clearing""".split()]


def check(exe, target):
    """(removed per kind, total, refused proofs), or None when the compiler says no."""
    env = dict(os.environ, AION_STDLIB=os.path.join(ROOT, "src/stdlib"))
    o = subprocess.run([exe, "check", "--report-elided", target], capture_output=True, text=True, timeout=40, env=env)
    m = re.search(r"proof_opt: .*", o.stdout + o.stderr)
    if not m or "panic:" in o.stderr:
        return None
    refused = re.search(r"not_confirmed=(\d+)", m[0])
    pairs = re.findall(r"=(\d+)/(\d+)", m[0])
    return [int(a) for a, _ in pairs], sum(int(b) for _, b in pairs), int(refused[1]) if refused else 0


def near(exe):
    """Checks gone that can really fail. Each function is alone: a refused one would hide the others."""
    gone = refused = 0
    with tempfile.TemporaryDirectory() as d:
        for i, line in enumerate(l for l in open(os.path.join(NEAR, "nearmiss.ao")) if l.endswith("may go\n")):
            p = os.path.join(d, f"near{i}")
            os.mkdir(p)
            with open(os.path.join(p, f"near{i}.ao"), "w") as f:
                f.write(f"package near{i}\n{line}")
            if c := check(exe, p):
                gone += max(0, sum(c[0]) - int(re.search(r"// (\d+) of", line)[1]))
                refused += c[2]
    return gone, refused


def main():
    if sys.argv[1] == "base":
        if near(sys.argv[2])[0]:
            sys.exit("the unbroken compiler removes a check that can fail")
        json.dump([check(sys.argv[2], t) for t in TARGETS], open(SAVED, "w"))
        return
    exe = os.path.join(sys.argv[1], "judged")
    if subprocess.run(["go", "build", "-C", os.path.join(sys.argv[1], "src"), "-o", exe, "."], capture_output=True).returncode:
        print("INVALID")
        sys.exit(1)
    base, bad, refused, more, less, lost = json.load(open(SAVED)), 0, 0, [], [], []
    for t, old in zip([NEAR] + TARGETS, [None] + base):
        if t == NEAR:
            bad, refused = near(exe)
            continue
        new, t = check(exe, t), os.path.relpath(t, ROOT)
        if not new or not old:
            lost += [t] if old else []
            continue
        refused += new[2]
        more += [t] if any(x > y for x, y in zip(new[0], old[0])) else []
        less += [t] if any(x < y for x, y in zip(new[0], old[0])) else []
    kinds = [("BAD", bad), ("MORE", more), ("REFUSED", refused), ("LESS", less), ("LOST", lost)]
    print(next((k for k, v in kinds if v), "SAME"), *(f"{k.lower()}={v}" for k, v in kinds if v))


if __name__ == "__main__":
    try:
        main()
    except subprocess.TimeoutExpired as e:
        print("TIMEOUT", e.cmd[-1])
        sys.exit(1)
