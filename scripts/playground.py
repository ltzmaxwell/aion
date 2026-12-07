#!/usr/bin/env python3
"""Interactive Local Web Playground for Aion (`examples/*.ao`) & Pure-Aion GnoVM (`packages/gnovm/tests/`).

Zero external dependencies (Python 3 stdlib only).
Usage:
  python3 scripts/playground.py                 # Serve on http://127.0.0.1:8080
  python3 scripts/playground.py --port 9000     # Custom port
  python3 scripts/playground.py --self-test     # Smoke-test all Aion & GnoVM API handlers in-process
"""
import argparse
import http.server
import json
import os
import subprocess
import sys
import tempfile
import time
import urllib.parse

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(ROOT, "scripts"))
sys.path.insert(0, os.path.join(ROOT, "eval"))
import build_by_example as BBE  # noqa: E402
import ledger as L  # noqa: E402

AIONC = os.path.join(ROOT, "bin", "aionc")
GNOVM = os.path.join(ROOT, "bin", "gnovm")
EXAMPLES_DIR = os.path.join(ROOT, "examples")
GNOVM_TESTS_DIR = os.path.join(ROOT, "packages", "gnovm", "tests")

GNOVM_CURATED = [
    ("gnoprove: Verified Vault (// @requires + // @ensures)", "gnoprove/verified_vault.gno"),
    ("gnoprove: Buggy Vault (rejected by prover)", "gnoprove/buggy_vault.gno"),
    ("#6495 CTW: Cross-realm Write & Callbacks", "files/zrealm_ctw_cross.gno"),
    ("#6495 Lend: Local Helper & Loan Scoping", "files/zrealm_lend_helper.gno"),
    ("#6495 Recover: Crossing Panic Boundary", "files/recover_fv_0.gno"),
    ("#6580 v3: Embedded mut *Base Interface Assert", "files/v3_mut_iface_assert_pass.gno"),
    ("#6580 v3: mut *p Refusal", "files/v3_mut_deref_refused.gno"),
    ("Go 1.22 Loopvar & Closures (heap_alloc_forloop1.gno)", "files/heap_alloc_forloop1.gno"),
    ("Defer + Named Result Ptr (defer_named_result_ptr.gno)", "files/defer_named_result_ptr.gno"),
    ("UTF-8 Rune Ranging (for17.gno)", "files/for17.gno"),
    ("#6344 Errorcheck: Recursive Type & Interface (bug224.go)", "gocorpus/fixedbugs/bug224.go"),
    ("Core GnoVM: Basic Arithmetic & Loops (a1.gno)", "files/a1.gno"),
]

TOUR_EXAMPLES = {
    "tour_01_caps.ao": (
        "1. Capability Tickets (OS / IO / Dir / Seeded Rand)",
        """// Pillar 1 & 3: Explicit Capability Tickets + Replayable Determinism
// Try enabling `--strict-caps` above and uncommenting the ambient file read!

func roll_twice(r Rand) i64 {
    a := r.range(0, 100)
    b := r.range(0, 100)
    return a + b
}

func main(os OS) i64 {
    var io IO = os.io()
    var r Rand = os.rand_seeded(42)
    total := roll_twice(r)
    _ = io.println("deterministic seeded roll_twice(42) = " + i64_to_str(total))

    // Sandboxed directory capability (symlinks escaping root are trapped via openat O_NOFOLLOW)
    var d Dir = os.dir("examples")
    _ = io.println("examples/01_hello.ao exists = " + i64_to_str(d.exists("01_hello.ao")))

    // Uncomment under --strict-caps to see E107_CAPABILITY_MISSING refuse ambient I/O:
    // _ = file_read_text("/etc/passwd")
    return 0
}
""",
    ),
    "tour_02_proofs.ao": (
        "2. Gradual Proofs & Live Counterexamples (requires / ensures)",
        """// Pillar 2 & 5: Contracts proven statically by aion-lia-smt-v2 (or Z3 when installed).
// Click "Check & Prove" or "Prover Report" to see obligations & trust_summary.
// Try changing `from - amt` to `from - amt - 1` to watch the prover emit a concrete counterexample!

func transfer(from i64, to i64, amt i64) (i64, i64)
    requires from >= 0 && to >= 0 && amt > 0 && amt <= from
    ensures  r0 >= 0 && r1 >= 0 && r0 + r1 == from + to
{
    return from - amt, to + amt
}

func clamp(x i64, lo i64, hi i64) i64
    requires lo <= hi
    ensures  result >= lo && result <= hi
{
    if x < lo {
        return lo
    }
    if x > hi {
        return hi
    }
    return x
}

func main(os OS) i64 {
    var io IO = os.io()
    a, b := transfer(100, 25, 40)
    _ = io.println("after transfer(100, 25, 40): a=" + i64_to_str(a) + " b=" + i64_to_str(b))
    _ = io.println("clamp(150, 0, 100) = " + i64_to_str(clamp(150, 0, 100)))
    return 0
}
""",
    ),
    "tour_03_invariants.ao": (
        "3. Inductive Loop Invariants (sum_to)",
        """// Pillar 2: Inductive loop invariant verification (base + inductive step).
// Click "Check & Prove" to verify both invariant_base and invariant_step statically!

func count_to(n i64) i64
    requires n >= 0
    ensures  result == n
{
    var i i64 = 0
    while i < n
        invariant i >= 0 && i <= n
    {
        i = i + 1
    }
    return i
}

func main(os OS) i64 {
    var io IO = os.io()
    _ = io.println("count_to(42) = " + i64_to_str(count_to(42)))
    return 0
}
""",
    ),
    "tour_04_checked_math.ao": (
        "4. Trapping Overflow & Explicit wrap_add",
        """// Pillar 4: Integer arithmetic traps on overflow & div-by-zero by default.
// Use wrap_add / wrap_sub / wrap_mul whenever wraparound is intentional.

func main(os OS) i64 {
    var io IO = os.io()
    var max_u8 u8 = u8(255)
    _ = io.println("u8 max = " + i64_to_str(i64(max_u8)))
    _ = io.println("wrap_add(9223372036854775807, 1) = " + i64_to_str(wrap_add(9223372036854775807, 1)))

    // Uncomment to watch checked arithmetic trap (or click Check to see E301 on 10 / 0):
    // var boom u8 = max_u8 + u8(1)
    // var z i64 = 10 / 0
    return 0
}
""",
    ),
    "tour_05_borrows_cow.ao": (
        "5. Value Semantics (CoW Slices), mut & Scoped with mut",
        """// Pillar 4: No lifetimes, no GC — Perceus RC + CoW value semantics + explicit mut boundaries.

type Account struct {
    balance i64
}

func deposit(mut a Account, amt i64)
    requires a.balance >= 0 && amt > 0
    ensures  a.balance == old(a.balance) + amt
{
    a.balance = a.balance + amt
}

func main(os OS) i64 {
    var io IO = os.io()

    // Copy-on-Write slice value semantics: mutating b never mutates a!
    var a []i64 = make([]i64, 0)
    push(mut a, 10)
    push(mut a, 20)
    var b []i64 = a
    push(mut b, 99)
    _ = io.println("len(a)=" + i64_to_str(len(a)) + " len(b)=" + i64_to_str(len(b)))

    // Scoped `with mut` zero-copy projection inside a slice of structs
    var accts []Account = make([]Account, 0)
    push(mut accts, Account{balance: 100})
    with mut acc := accts[0] {
        deposit(mut acc, 50)
    }
    _ = io.println("accts[0].balance = " + i64_to_str(accts[0].balance))
    return 0
}
""",
    ),
    "tour_06_emit_gno.ao": (
        "6. Emit Gno (Aion -> Canonical .gno Realm)",
        """// Click "Emit Gno" to transpile this verified Aion module into gofmt-clean .gno!

type Vault struct {
    balance i64
}

func (v mut Vault) credit(amt i64)
    requires v.balance >= 0 && amt > 0
    ensures  v.balance == old(v.balance) + amt
{
    v.balance = v.balance + amt
}

func (v Vault) read_balance() i64 {
    return v.balance
}

func main(os OS) i64 {
    var io IO = os.io()
    var v Vault = Vault{balance: 10}
    v.credit(32)
    _ = io.println("vault balance = " + i64_to_str(v.read_balance()))
    return 0
}
""",
    ),
}


def load_manifest_index():
    manifest = json.load(open(L.MANIFEST_PATH))
    entries = manifest.get("entries", [])
    out = []
    for e in entries:
        corpus = e.get("corpus", "gnovm")
        prefix = "gocorpus/" if corpus == "gocorpus" else "files/"
        out.append({
            "path": prefix + e["file"],
            "file": e["file"],
            "corpus": corpus,
            "bucket": e.get("bucket", ""),
            "verdict": e.get("verdict", ""),
        })
    return out


MANIFEST_INDEX = load_manifest_index()

EXAMPLE_META = {}
EXAMPLE_SECTIONS = [
    {
        "section": "Start Here — Aion v0.7+ 5-Pillar Tour",
        "items": [{"file": k, "slug": k, "title": v[0], "opts": {}} for k, v in TOUR_EXAMPLES.items()],
    }
]
for sec_name, items in BBE.SECTIONS:
    sec_items = []
    for fname, slug, title, opts in items:
        EXAMPLE_META[fname] = opts
        sec_items.append({"file": fname, "slug": slug, "title": title, "opts": opts})
    EXAMPLE_SECTIONS.append({"section": sec_name, "items": sec_items})


def handle_aion_action(action: str, code: str, filename: str = "playground.ao", strict_caps: bool = False) -> dict:
    if not os.path.exists(AIONC):
        return {"ok": False, "exit_code": 2, "stdout": "", "stderr": "./bin/aionc not found — run `make build`", "ms": 0, "leaks": False}

    opts = EXAMPLE_META.get(os.path.basename(filename), {})
    t0 = time.perf_counter()
    # Write temp file inside examples/ so relative imports like `../packages/tm2` resolve identically!
    fd, tmp_path = tempfile.mkstemp(prefix=".pg_", suffix=".ao", dir=EXAMPLES_DIR)
    cert_path = tmp_path + ".cert.json"
    bin_path = tmp_path + ".bin"
    try:
        with os.fdopen(fd, "w") as fp:
            fp.write(code)

        if action == "run":
            if strict_caps:
                bcmd = [AIONC, "build", "--strict-caps"]
                if opts.get("c_src"):
                    bcmd += ["--c-src", os.path.join(ROOT, opts["c_src"])]
                bcmd += [tmp_path, "-o", bin_path]
                bp = subprocess.run(bcmd, cwd=ROOT, capture_output=True, text=True, timeout=30)
                if bp.returncode != 0:
                    ms = round((time.perf_counter() - t0) * 1000.0, 1)
                    return {"ok": False, "exit_code": bp.returncode, "stdout": bp.stdout, "stderr": bp.stderr, "ms": ms, "leaks": False}
                rcmd = [bin_path] + list(opts.get("args", []))
                proc = subprocess.run(rcmd, cwd=ROOT, capture_output=True, text=True, timeout=30)
            else:
                cmd = [AIONC, "run"]
                if opts.get("c_src"):
                    cmd += ["--c-src", os.path.join(ROOT, opts["c_src"])]
                cmd.append(tmp_path)
                if opts.get("args"):
                    cmd.append("--")
                    cmd += list(opts["args"])
                proc = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, timeout=30)
            ms = round((time.perf_counter() - t0) * 1000.0, 1)
            leaked = "leak" in proc.stderr.lower()
            return {
                "ok": proc.returncode == 0 and not leaked,
                "exit_code": proc.returncode,
                "stdout": proc.stdout,
                "stderr": proc.stderr,
                "ms": ms,
                "leaks": leaked,
            }

        if action == "report":
            cmd = [AIONC, "check", "--report", "--json"]
            if strict_caps:
                cmd.append("--strict-caps")
            cmd.append(tmp_path)
            proc = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, timeout=30)
            ms = round((time.perf_counter() - t0) * 1000.0, 1)
            return {
                "ok": proc.returncode == 0,
                "exit_code": proc.returncode,
                "stdout": proc.stdout,
                "stderr": proc.stderr,
                "ms": ms,
                "leaks": False,
            }

        if action == "prove":
            # Auto-prove any imported packages into a temp dir first
            dep_certs = []
            tmp_cert_dir = tempfile.mkdtemp(prefix="aion_pg_deps_")
            try:
                dep_map = {
                    "encoding": "src/stdlib/encoding",
                    "http": "src/stdlib/http",
                    "crypto": "src/stdlib/crypto",
                    "binary": "src/stdlib/binary",
                    "avl": "src/stdlib/avl",
                    "ml": "src/stdlib/ml",
                    "tm2": "packages/tm2",
                    "aionvm": "packages/aionvm",
                    "gnovm": "packages/gnovm",
                }
                for dep in opts.get("deps", []):
                    if dep in dep_map:
                        out_c = os.path.join(tmp_cert_dir, f"{dep}.cert.json")
                        c_cmd = [AIONC, "check"]
                        for prev in dep_certs:
                            c_cmd += ["--dep-cert", prev]
                        c_cmd += ["--emit-cert", out_c, os.path.join(ROOT, dep_map[dep])]
                        subprocess.run(c_cmd, cwd=ROOT, capture_output=True, text=True, timeout=30)
                        if os.path.exists(out_c):
                            dep_certs.append(out_c)

                cmd = [AIONC, "check"]
                if strict_caps:
                    cmd.append("--strict-caps")
                for dc in dep_certs:
                    cmd += ["--dep-cert", dc]
                cmd += ["--emit-cert", cert_path, tmp_path]
                proc = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, timeout=30)
                ms = round((time.perf_counter() - t0) * 1000.0, 1)
                cert_json = ""
                if os.path.exists(cert_path):
                    cert_json = open(cert_path).read()
                return {
                    "ok": proc.returncode == 0,
                    "exit_code": proc.returncode,
                    "stdout": cert_json or proc.stdout,
                    "stderr": proc.stderr,
                    "ms": ms,
                    "leaks": False,
                }
            finally:
                for p in dep_certs:
                    try:
                        os.remove(p)
                    except OSError:
                        pass
                try:
                    os.rmdir(tmp_cert_dir)
                except OSError:
                    pass

        if action == "emit-gno":
            cmd = [AIONC, "emit-gno", tmp_path]
            proc = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, timeout=30)
            ms = round((time.perf_counter() - t0) * 1000.0, 1)
            return {
                "ok": proc.returncode == 0,
                "exit_code": proc.returncode,
                "stdout": proc.stdout,
                "stderr": proc.stderr,
                "ms": ms,
                "leaks": False,
            }

        return {"ok": False, "exit_code": 2, "stdout": "", "stderr": f"unknown action {action!r}", "ms": 0, "leaks": False}
    except subprocess.TimeoutExpired:
        return {"ok": False, "exit_code": 124, "stdout": "", "stderr": "Execution timed out (30s)", "ms": 30000.0, "leaks": False}
    finally:
        for p in (tmp_path, cert_path, bin_path):
            try:
                os.remove(p)
            except OSError:
                pass


def handle_gnovm_action(action: str, code: str, gas_limit: int = 50000000) -> dict:
    if not os.path.exists(GNOVM):
        return {"ok": False, "exit_code": 2, "stdout": "", "stderr": "./bin/gnovm not found — run `make gnovm`", "ms": 0, "leaks": False}

    t0 = time.perf_counter()
    fd, tmp_path = tempfile.mkstemp(prefix="pg_gno_", suffix=".gno")
    try:
        with os.fdopen(fd, "w") as fp:
            fp.write(code)

        if action == "run":
            cmd = [GNOVM, "--gas-limit", str(gas_limit), "run", tmp_path]
        elif action == "check":
            cmd = [GNOVM, "check", tmp_path]
        elif action == "prove":
            cmd = [GNOVM, "prove", tmp_path]
        else:
            return {"ok": False, "exit_code": 2, "stdout": "", "stderr": f"unknown action {action!r}", "ms": 0, "leaks": False}

        proc = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, timeout=15)
        ms = round((time.perf_counter() - t0) * 1000.0, 1)
        leaked = "leak" in proc.stderr.lower()
        comb = proc.stdout + "\n" + proc.stderr
        has_oog = "out of gas" in comb.lower()

        expected_match = None
        if action == "run":
            meta = L.parse_filetest(code)
            if meta["expected_error"] is not None:
                want = L.normalize_go_ast_debug(meta["expected_error"].splitlines()[0])
                bad_oog = has_oog and ("out of gas" not in want.lower())
                expected_match = (proc.returncode != 0) and (not leaked) and (not bad_oog) and (want in comb)
            elif meta["expected_output"] is not None:
                want_lines = L.normalize_output_block(meta["expected_output"])
                got_lines = L.normalize_output_block(proc.stdout)
                expected_match = (proc.returncode == 0) and (not leaked) and (not has_oog) and (got_lines == want_lines)
            elif "// GoOutput:" in code or "// GnoOutput:" in code:
                gmeta = L.parse_gocorpus_file(code)
                want_out = gmeta["expected_output"] or ""
                got_out = "\n".join(l.rstrip() for l in proc.stdout.strip().splitlines())
                want_norm = "\n".join(l.rstrip() for l in want_out.strip().splitlines())
                expected_match = (proc.returncode == 0) and (not leaked) and (not has_oog) and (got_out == want_norm)
        elif action == "check":
            gmeta = L.parse_gocorpus_file(code)
            if gmeta["error_lines"]:
                import re
                by_line = {}
                for m in re.finditer(r"line (\d+):\s*(.*)", comb):
                    by_line.setdefault(int(m.group(1)), []).append(m.group(2))
                expected_match = (proc.returncode != 0) and (not leaked) and (not has_oog) and all(
                    L.errorcheck_line_matches(gmeta["line_texts"].get(ln, ""), gmeta["gno_errors_by_line"].get(ln, []), by_line.get(ln, []))
                    for ln in gmeta["error_lines"]
                )

        ok = (expected_match if expected_match is not None else (proc.returncode == 0 and not has_oog)) and (not leaked)
        return {
            "ok": ok,
            "exit_code": proc.returncode,
            "stdout": proc.stdout,
            "stderr": proc.stderr,
            "ms": ms,
            "leaks": leaked,
            "expected_match": expected_match,
        }
    except subprocess.TimeoutExpired:
        return {"ok": False, "exit_code": 124, "stdout": "", "stderr": "Execution timed out (15s)", "ms": 15000.0, "leaks": False}
    finally:
        try:
            os.remove(tmp_path)
        except OSError:
            pass


HTML_PAGE = r"""<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Aion &amp; GnoVM Playground</title>
<style>
  :root {
    --bg: #0d1117; --panel: #161b22; --border: #30363d; --text: #e6edf3;
    --muted: #8b949e; --accent: #58a6ff; --green: #3fb950; --red: #f85149; --amber: #d29922;
  }
  * { box-sizing: border-box; }
  body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; background: var(--bg); color: var(--text); height: 100vh; display: flex; flex-direction: column; }
  header { display: flex; align-items: center; gap: 12px; padding: 10px 16px; background: var(--panel); border-bottom: 1px solid var(--border); flex-wrap: wrap; }
  header h1 { font-size: 16px; margin: 0; font-weight: 600; letter-spacing: 0.2px; }
  .tabs { display: flex; gap: 6px; margin-left: 8px; }
  .tab { background: transparent; color: var(--muted); border: 1px solid var(--border); padding: 6px 12px; border-radius: 6px; cursor: pointer; font-size: 13px; font-weight: 500; }
  .tab.active { background: #1f6feb22; color: var(--accent); border-color: var(--accent); }
  .toolbar { display: flex; align-items: center; gap: 8px; padding: 10px 16px; background: var(--panel); border-bottom: 1px solid var(--border); flex-wrap: wrap; }
  select, input[type="text"] { background: var(--bg); color: var(--text); border: 1px solid var(--border); padding: 6px 10px; border-radius: 6px; font-size: 13px; }
  select { min-width: 280px; max-width: 440px; }
  input[type="text"] { width: 210px; }
  .btn { background: #238636; color: #fff; border: 1px solid #2ea043; padding: 6px 14px; border-radius: 6px; cursor: pointer; font-size: 13px; font-weight: 600; }
  .btn:hover { filter: brightness(1.1); }
  .btn.secondary { background: #21262d; border-color: var(--border); color: var(--text); }
  .btn:disabled { opacity: 0.5; cursor: wait; }
  .hint { margin-left: auto; color: var(--muted); font-size: 12px; }
  main { flex: 1; display: grid; grid-template-columns: 1.15fr 0.85fr; min-height: 0; }
  .pane { display: flex; flex-direction: column; min-height: 0; }
  .pane.left { border-right: 1px solid var(--border); }
  .pane-head { padding: 8px 14px; font-size: 12px; color: var(--muted); border-bottom: 1px solid var(--border); display: flex; align-items: center; gap: 10px; background: #10151c; }
  textarea { flex: 1; width: 100%; background: var(--bg); color: var(--text); border: 0; padding: 14px 16px; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 13px; line-height: 1.5; resize: none; outline: none; tab-size: 4; }
  pre { flex: 1; margin: 0; padding: 14px 16px; overflow: auto; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 13px; line-height: 1.5; white-space: pre-wrap; word-break: break-word; }
  .badge { font-size: 11px; padding: 2px 8px; border-radius: 999px; font-weight: 600; }
  .badge.ok { background: #23863633; color: var(--green); border: 1px solid #238636; }
  .badge.err { background: #f8514922; color: var(--red); border: 1px solid #f85149; }
  .badge.info { background: #58a6ff22; color: var(--accent); border: 1px solid #58a6ff55; }
  .err-text { color: #ffa198; }
</style>
</head>
<body>
<header>
  <h1>Aion &amp; GnoVM Playground</h1>
  <div class="tabs">
    <button class="tab active" id="tab-aion" onclick="switchTab('aion')">Aion (.ao) &mdash; 5-Pillar Tour + 40 Examples</button>
    <button class="tab" id="tab-gnovm" onclick="switchTab('gnovm')">GnoVM (.gno) &mdash; 2,284 Corpus Tests</button>
  </div>
  <span class="hint">Zero-GC Perceus RC &bull; Cmd/Ctrl+Enter to Run</span>
</header>

<div class="toolbar" id="bar-aion">
  <select id="aion-select" onchange="loadAionExample(this.value)"></select>
  <button class="btn" id="btn-aion-run" onclick="runAion('run')">&#9654; Run</button>
  <button class="btn secondary" id="btn-aion-report" onclick="runAion('report')">Prover Report</button>
  <button class="btn secondary" id="btn-aion-prove" onclick="runAion('prove')">Cert JSON</button>
  <button class="btn secondary" id="btn-aion-gno" onclick="runAion('emit-gno')">Emit Gno</button>
  <label style="display:flex;align-items:center;gap:5px;font-size:12px;color:var(--muted);cursor:pointer;">
    <input type="checkbox" id="strict-caps" /> --strict-caps
  </label>
</div>

<div class="toolbar" id="bar-gnovm" style="display:none;">
  <input type="text" id="gno-filter" placeholder="Search 2,284 tests (e.g. lend, v3)..." oninput="filterGnoList()" />
  <select id="gno-select" onchange="loadGnoFile(this.value)"></select>
  <button class="btn" id="btn-gno-run" onclick="runGno('run')">&#9654; Run on GnoVM</button>
  <button class="btn secondary" id="btn-gno-check" onclick="runGno('check')">Typecheck (#6344)</button>
  <button class="btn secondary" id="btn-gno-prove" onclick="runGno('prove')">Prove (gnoprove)</button>
  <label style="display:flex;align-items:center;gap:5px;font-size:12px;color:var(--muted);">
    gas: <input type="text" id="gas-limit" value="50000000" style="width:92px;" title="Gas limit (0 = unmetered)" />
  </label>
</div>

<main>
  <section class="pane left">
    <div class="pane-head"><span id="editor-label">examples/01_hello.ao</span></div>
    <textarea id="editor" spellcheck="false"></textarea>
  </section>
  <section class="pane">
    <div class="pane-head">
      <span>Output</span>
      <span id="status-badges" style="display:flex; gap:6px; align-items:center;"></span>
    </div>
    <pre id="output">Click "Run" (or press Cmd/Ctrl+Enter) to execute live on your machine.</pre>
  </section>
</main>

<script>
let mode = 'aion';
let aionCode = '';
let aionFile = '01_hello.ao';
let gnoCode = '';
let gnoFile = 'gnoprove/verified_vault.gno';
let allGnoTests = [];
let curatedGno = [];

const editor = document.getElementById('editor');
const output = document.getElementById('output');
const badges = document.getElementById('status-badges');
const edLabel = document.getElementById('editor-label');

editor.addEventListener('keydown', (e) => {
  if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
    e.preventDefault();
    if (mode === 'aion') runAion('run'); else runGno('run');
  }
  if (e.key === 'Tab') {
    e.preventDefault();
    const s = editor.selectionStart, end = editor.selectionEnd;
    editor.value = editor.value.substring(0, s) + '    ' + editor.value.substring(end);
    editor.selectionStart = editor.selectionEnd = s + 4;
  }
});

function switchTab(next) {
  if (mode === 'aion') aionCode = editor.value; else gnoCode = editor.value;
  mode = next;
  document.getElementById('tab-aion').classList.toggle('active', mode === 'aion');
  document.getElementById('tab-gnovm').classList.toggle('active', mode === 'gnovm');
  document.getElementById('bar-aion').style.display = mode === 'aion' ? 'flex' : 'none';
  document.getElementById('bar-gnovm').style.display = mode === 'gnovm' ? 'flex' : 'none';
  if (mode === 'aion') {
    editor.value = aionCode;
    edLabel.textContent = 'examples/' + aionFile;
  } else {
    editor.value = gnoCode;
    edLabel.textContent = 'packages/gnovm/tests/' + gnoFile;
  }
}

function setResult(res) {
  badges.innerHTML = '';
  const st = document.createElement('span');
  st.className = 'badge ' + (res.ok ? 'ok' : 'err');
  st.textContent = res.ok ? 'OK (exit ' + res.exit_code + ')' : 'EXIT ' + res.exit_code;
  badges.appendChild(st);

  const tm = document.createElement('span');
  tm.className = 'badge info';
  tm.textContent = res.ms + ' ms';
  badges.appendChild(tm);

  const lk = document.createElement('span');
  lk.className = 'badge ' + (res.leaks ? 'err' : 'ok');
  lk.textContent = res.leaks ? 'RC LEAK' : '0 RC leaks';
  badges.appendChild(lk);

  if (res.expected_match === true || res.expected_match === false) {
    const em = document.createElement('span');
    em.className = 'badge ' + (res.expected_match ? 'ok' : 'err');
    em.textContent = res.expected_match ? 'Matches // Output' : 'Output Differs';
    badges.appendChild(em);
  }

  output.textContent = '';
  if (res.stdout) output.appendChild(document.createTextNode(res.stdout));
  if (res.stderr) {
    const sp = document.createElement('span');
    sp.className = 'err-text';
    sp.textContent = (res.stdout ? '\n--- stderr ---\n' : '') + res.stderr;
    output.appendChild(sp);
  }
  if (!res.stdout && !res.stderr) {
    output.textContent = '(no output)';
  }
}

async function loadAionExample(fname) {
  aionFile = fname;
  const r = await fetch('/api/aion/source?file=' + encodeURIComponent(fname));
  const j = await r.json();
  aionCode = j.code || '';
  if (mode === 'aion') {
    editor.value = aionCode;
    edLabel.textContent = 'examples/' + fname;
  }
}

async function loadGnoFile(path) {
  gnoFile = path;
  const r = await fetch('/api/gnovm/source?path=' + encodeURIComponent(path));
  const j = await r.json();
  gnoCode = j.code || '';
  if (mode === 'gnovm') {
    editor.value = gnoCode;
    edLabel.textContent = 'packages/gnovm/tests/' + path;
  }
}

function filterGnoList() {
  const q = document.getElementById('gno-filter').value.trim().toLowerCase();
  const sel = document.getElementById('gno-select');
  sel.innerHTML = '';
  if (!q) {
    const g1 = document.createElement('optgroup');
    g1.label = 'Curated Showcase';
    for (const [label, path] of curatedGno) {
      const o = document.createElement('option');
      o.value = path; o.textContent = label;
      g1.appendChild(o);
    }
    sel.appendChild(g1);
  }
  const matches = allGnoTests.filter(t => !q || t.file.toLowerCase().includes(q) || t.bucket.toLowerCase().includes(q)).slice(0, 200);
  const g2 = document.createElement('optgroup');
  g2.label = q ? ('Matches (' + matches.length + ' shown)') : 'Vendored Corpus (top 200 — type to search all 2,284)';
  for (const t of matches) {
    const o = document.createElement('option');
    o.value = t.path;
    o.textContent = (t.verdict === 'Clean' ? '✓ ' : '· ') + t.file + ' [' + t.bucket + ']';
    g2.appendChild(o);
  }
  sel.appendChild(g2);
}

async function runAion(action) {
  aionCode = editor.value;
  const sc = document.getElementById('strict-caps').checked;
  output.textContent = 'Running aionc ' + action + (sc ? ' --strict-caps' : '') + '...';
  badges.innerHTML = '';
  const r = await fetch('/api/aion/' + action, {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({code: aionCode, file: aionFile, strict_caps: sc}),
  });
  setResult(await r.json());
}

async function runGno(action) {
  gnoCode = editor.value;
  const gl = parseInt(document.getElementById('gas-limit').value || '50000000', 10) || 0;
  output.textContent = 'Running gnovm ' + action + '...';
  badges.innerHTML = '';
  const r = await fetch('/api/gnovm/' + action, {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({code: gnoCode, gas_limit: gl}),
  });
  setResult(await r.json());
}

async function init() {
  const r1 = await fetch('/api/examples');
  const secs = await r1.json();
  const sel = document.getElementById('aion-select');
  for (const s of secs) {
    const og = document.createElement('optgroup');
    og.label = s.section;
    for (const it of s.items) {
      const o = document.createElement('option');
      o.value = it.file;
      o.textContent = it.file.startsWith('tour_') ? it.title : (it.file + ' — ' + it.title);
      og.appendChild(o);
    }
    sel.appendChild(og);
  }
  await loadAionExample('tour_01_caps.ao');
  document.getElementById('strict-caps').checked = true;

  const r2 = await fetch('/api/gnovm/list');
  const gl = await r2.json();
  curatedGno = gl.curated;
  allGnoTests = gl.entries;
  filterGnoList();
  await loadGnoFile('gnoprove/verified_vault.gno');
}

init();
</script>
</body>
</html>
"""


class PlaygroundHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass

    def _send_json(self, obj, code=200):
        body = json.dumps(obj).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        parsed = urllib.parse.urlparse(self.path)
        qs = urllib.parse.parse_qs(parsed.query)
        if parsed.path == "/" or parsed.path == "/index.html":
            body = HTML_PAGE.encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        if parsed.path == "/api/examples":
            self._send_json(EXAMPLE_SECTIONS)
            return
        if parsed.path == "/api/aion/source":
            fname = os.path.basename(qs.get("file", ["tour_01_caps.ao"])[0])
            if fname in TOUR_EXAMPLES:
                self._send_json({"file": fname, "code": TOUR_EXAMPLES[fname][1]})
                return
            full = os.path.join(EXAMPLES_DIR, fname)
            if not os.path.isfile(full):
                self._send_json({"error": "not found"}, 404)
                return
            self._send_json({"file": fname, "code": open(full, "r", errors="replace").read()})
            return
        if parsed.path == "/api/gnovm/list":
            self._send_json({"curated": GNOVM_CURATED, "entries": MANIFEST_INDEX})
            return
        if parsed.path == "/api/gnovm/source":
            rel = qs.get("path", ["gnoprove/verified_vault.gno"])[0]
            candidates = [
                (GNOVM_TESTS_DIR, rel),
                (L.UPSTREAM_FILES, rel[len("files/"):] if rel.startswith("files/") else rel),
                (L.UPSTREAM_GOCORPUS, rel[len("gocorpus/"):] if rel.startswith("gocorpus/") else rel),
            ]
            for base_d, sub in candidates:
                full = os.path.normpath(os.path.join(base_d, sub))
                if full.startswith(os.path.normpath(base_d)) and os.path.isfile(full):
                    self._send_json({"path": rel, "code": open(full, "r", errors="replace").read()})
                    return
            self._send_json({"error": "not found"}, 404)
            return
        self._send_json({"error": "not found"}, 404)

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length) if length > 0 else b"{}"
        try:
            payload = json.loads(raw.decode("utf-8"))
        except Exception:
            self._send_json({"ok": False, "stderr": "invalid JSON body"}, 400)
            return
        parsed = urllib.parse.urlparse(self.path)
        if parsed.path.startswith("/api/aion/"):
            action = parsed.path[len("/api/aion/"):]
            res = handle_aion_action(action, payload.get("code", ""), payload.get("file", "playground.ao"), bool(payload.get("strict_caps", False)))
            self._send_json(res)
            return
        if parsed.path.startswith("/api/gnovm/"):
            action = parsed.path[len("/api/gnovm/"):]
            res = handle_gnovm_action(action, payload.get("code", ""), int(payload.get("gas_limit", 50000000)))
            self._send_json(res)
            return
        self._send_json({"error": "not found"}, 404)


def run_self_test() -> int:
    for tk, (tlabel, tcode) in TOUR_EXAMPLES.items():
        rt = handle_aion_action("run", tcode, tk, strict_caps=True)
        assert rt["ok"] and not rt["leaks"], f"tour {tk} run failed: {rt}"
        rp = handle_aion_action("report", tcode, tk, strict_caps=True)
        assert rp["ok"] and '"prover_info"' in rp["stdout"], f"tour {tk} report failed: {rp}"

    c1 = open(os.path.join(EXAMPLES_DIR, "01_hello.ao")).read()
    r1 = handle_aion_action("run", c1, "01_hello.ao")
    assert r1["ok"] and "hello world" in r1["stdout"] and not r1["leaks"], f"aion run failed: {r1}"

    c2 = open(os.path.join(EXAMPLES_DIR, "07_contracts.ao")).read()
    r2 = handle_aion_action("prove", c2, "07_contracts.ao")
    assert r2["ok"] and '"status": "proven"' in r2["stdout"], f"aion prove failed: {r2}"

    c3 = open(os.path.join(GNOVM_TESTS_DIR, "gnoprove", "verified_vault.gno")).read()
    r3 = handle_gnovm_action("run", c3)
    assert r3["ok"] and r3["expected_match"] is True and not r3["leaks"], f"gnovm run failed: {r3}"
    r4 = handle_gnovm_action("prove", c3)
    assert r4["ok"] and "status:      proven" in r4["stdout"] and not r4["leaks"], f"gnovm prove failed: {r4}"

    c4 = open(os.path.join(GNOVM_TESTS_DIR, "files", "zrealm_lend_helper.gno")).read()
    r5 = handle_gnovm_action("run", c4)
    assert r5["ok"] and r5["expected_match"] is True and not r5["leaks"], f"gnovm lend failed: {r5}"

    print(
        f"PLAYGROUND_SELFTEST_OK examples={sum(len(s['items']) for s in EXAMPLE_SECTIONS)} "
        f"gnovm_corpus={len(MANIFEST_INDEX)} aion_run={r1['ms']}ms gnovm_run={r5['ms']}ms"
    )
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description="Local interactive web playground for Aion & GnoVM")
    ap.add_argument("--host", default="127.0.0.1")
    ap.add_argument("--port", type=int, default=8080)
    ap.add_argument("--self-test", action="store_true")
    args = ap.parse_args()
    if args.self_test:
        return run_self_test()
    srv = http.server.ThreadingHTTPServer((args.host, args.port), PlaygroundHandler)
    print(f"Aion & GnoVM Playground listening at http://{args.host}:{args.port}/")
    print("Press Ctrl+C to stop.")
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        print("\nStopped.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
