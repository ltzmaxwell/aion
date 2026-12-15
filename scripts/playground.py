#!/usr/bin/env python3
"""Interactive Local Web Playground for Aion (`examples/*.ao`) & Pure-Aion GnoVM (`packages/gnovm/tests/`).

Zero external dependencies (Python 3 stdlib only).
Usage:
  python3 scripts/playground.py                 # Serve on http://127.0.0.1:8080
  python3 scripts/playground.py --port 9000     # Custom port
  python3 scripts/playground.py --self-test     # Smoke-test all Aion & GnoVM API handlers in-process
"""
import argparse
import html as html_lib
import http.server
import json
import os
import re
import subprocess
import sys
import tempfile
import time
import urllib.parse

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(ROOT, "scripts"))
sys.path.insert(0, os.path.join(ROOT, "eval"))
import aion_guide as AG  # noqa: E402
import build_by_example as BBE  # noqa: E402
try:
    import ledger as L  # noqa: E402
except ImportError:
    L = None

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

def _inline_md(s: str) -> str:
    s = html_lib.escape(s)
    s = re.sub(r"`([^`]+)`", r"<code>\1</code>", s)
    s = re.sub(r"\*\*([^*]+)\*\*", r"<strong>\1</strong>", s)
    s = re.sub(r"\*([^*]+)\*", r"<em>\1</em>", s)
    return s


def md_to_html(md: str) -> str:
    lines = md.strip().splitlines()
    out = []
    i = 0
    while i < len(lines):
        ln = lines[i]
        if ln.strip().startswith("```"):
            i += 1
            code_lines = []
            while i < len(lines) and not lines[i].strip().startswith("```"):
                code_lines.append(html_lib.escape(lines[i]))
                i += 1
            out.append("<pre class='guide-code'><code>" + "\n".join(code_lines) + "</code></pre>")
            i += 1
            continue
        if "|" in ln and i + 1 < len(lines) and re.match(r"^\s*\|[\s:\-|]+\|\s*$", lines[i + 1]):
            hdr = [c.strip() for c in ln.strip().strip("|").split("|")]
            out.append("<table><thead><tr>" + "".join(f"<th>{_inline_md(c)}</th>" for c in hdr) + "</tr></thead><tbody>")
            i += 2
            while i < len(lines) and "|" in lines[i] and lines[i].strip().startswith("|"):
                cells = [c.strip() for c in lines[i].strip().strip("|").split("|")]
                out.append("<tr>" + "".join(f"<td>{_inline_md(c)}</td>" for c in cells) + "</tr>")
                i += 1
            out.append("</tbody></table>")
            continue
        if re.match(r"^\s*[-*]\s+", ln):
            out.append("<ul>")
            while i < len(lines) and re.match(r"^\s*[-*]\s+", lines[i]):
                item = re.sub(r"^\s*[-*]\s+", "", lines[i])
                out.append(f"<li>{_inline_md(item)}</li>")
                i += 1
            out.append("</ul>")
            continue
        if re.match(r"^\s*\d+\.\s+", ln):
            out.append("<ol>")
            while i < len(lines) and re.match(r"^\s*\d+\.\s+", lines[i]):
                item = re.sub(r"^\s*\d+\.\s+", "", lines[i])
                out.append(f"<li>{_inline_md(item)}</li>")
                i += 1
            out.append("</ol>")
            continue
        if not ln.strip():
            i += 1
            continue
        para = [ln.strip()]
        i += 1
        while i < len(lines) and lines[i].strip() and not lines[i].strip().startswith(("```", "|", "- ", "* ")) and not re.match(r"^\s*\d+\.\s+", lines[i]):
            para.append(lines[i].strip())
            i += 1
        out.append(f"<p>{_inline_md(' '.join(para))}</p>")
    return "\n".join(out)


GUIDE_CHAPTERS = [
    {
        "id": ch["id"],
        "num": ch["num"],
        "title": ch["title"],
        "focus": ch["focus"],
        "strict_caps": bool(ch.get("strict_caps", True)),
        "summary": ch["summary"],
        "prose_html": md_to_html(ch["prose_md"]),
        "code": ch["code"],
        "break_label": ch["break_label"],
        "break_action": ch["break_action"],
        "break_code": ch["break_code"],
    }
    for ch in AG.CHAPTERS
]


def load_manifest_index():
    if L is None or not os.path.isfile(L.MANIFEST_PATH):
        return []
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
EXAMPLE_SECTIONS = []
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
        if L is not None and action == "run":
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
        elif L is not None and action == "check":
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
<title>Learn Aion &amp; GnoVM Playground</title>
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
  select { min-width: 260px; max-width: 440px; }
  input[type="text"] { width: 210px; }
  .btn { background: #238636; color: #fff; border: 1px solid #2ea043; padding: 6px 14px; border-radius: 6px; cursor: pointer; font-size: 13px; font-weight: 600; }
  .btn:hover { filter: brightness(1.1); }
  .btn.secondary { background: #21262d; border-color: var(--border); color: var(--text); }
  .btn.warn { background: #9e6a0328; border-color: var(--amber); color: #f2cc60; }
  .btn:disabled { opacity: 0.5; cursor: wait; }
  .hint { margin-left: auto; color: var(--muted); font-size: 12px; }

  /* Standard 2-pane mode (Examples / GnoVM) */
  main { flex: 1; display: grid; grid-template-columns: 1.15fr 0.85fr; min-height: 0; }
  /* Side-by-side Guide mode (Prose left | Stacked Editor+Output right) */
  main.guide-mode { grid-template-columns: 0.95fr 1.05fr; }
  .pane { display: flex; flex-direction: column; min-height: 0; }
  .pane.left { border-right: 1px solid var(--border); }
  .pane-head { padding: 8px 14px; font-size: 12px; color: var(--muted); border-bottom: 1px solid var(--border); display: flex; align-items: center; gap: 10px; background: #10151c; }
  textarea { flex: 1; width: 100%; background: var(--bg); color: var(--text); border: 0; padding: 14px 16px; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 13px; line-height: 1.5; resize: none; outline: none; tab-size: 4; }
  pre { flex: 1; margin: 0; padding: 14px 16px; overflow: auto; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 13px; line-height: 1.5; white-space: pre-wrap; word-break: break-word; }

  /* Guide prose typography */
  #guide-pane { overflow-y: auto; padding: 20px 24px 32px; background: #0f141b; line-height: 1.65; font-size: 14px; }
  #guide-pane .ch-pill { display: inline-block; font-size: 11px; font-weight: 600; color: var(--accent); background: #1f6feb22; border: 1px solid #1f6feb66; padding: 2px 9px; border-radius: 999px; margin-bottom: 8px; }
  #guide-pane h2 { margin: 4px 0 6px; font-size: 20px; color: #f0f6fc; }
  #guide-pane .ch-sub { margin: 0 0 16px; color: var(--muted); font-size: 13px; }
  #guide-pane p { margin: 0 0 12px; }
  #guide-pane ul, #guide-pane ol { margin: 0 0 14px; padding-left: 20px; }
  #guide-pane li { margin-bottom: 6px; }
  #guide-pane code { background: #1c222b; color: #79c0ff; padding: 1px 5px; border-radius: 4px; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12.5px; }
  #guide-pane pre.guide-code { background: #0d1117; border: 1px solid var(--border); border-radius: 6px; padding: 10px 12px; margin: 0 0 14px; font-size: 12.5px; }
  #guide-pane pre.guide-code code { background: transparent; padding: 0; color: var(--text); }
  #guide-pane table { width: 100%; border-collapse: collapse; margin: 10px 0 16px; font-size: 13px; }
  #guide-pane th, #guide-pane td { border: 1px solid var(--border); padding: 7px 10px; text-align: left; vertical-align: top; }
  #guide-pane th { background: #161b22; color: #f0f6fc; font-weight: 600; }
  #guide-pane .break-box { margin-top: 18px; padding: 12px 14px; border: 1px solid #d2992266; background: #9e6a0318; border-radius: 8px; display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap; }
  #guide-pane .nav-row { margin-top: 20px; padding-top: 14px; border-top: 1px solid var(--border); display: flex; justify-content: space-between; }

  .right-stack { display: flex; flex-direction: column; min-height: 0; }
  .right-stack .ed-box { flex: 1.35; display: flex; flex-direction: column; min-height: 0; border-bottom: 1px solid var(--border); }
  .right-stack .out-box { flex: 0.85; display: flex; flex-direction: column; min-height: 0; }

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
    <button class="tab active" id="tab-guide" onclick="switchTab('guide')">Learn Aion (9-Chapter Guide)</button>
    <button class="tab" id="tab-aion" onclick="switchTab('aion')">Aion Examples (40)</button>
    <button class="tab" id="tab-gnovm" onclick="switchTab('gnovm')">GnoVM Corpus (2,284)</button>
  </div>
  <span class="hint">Pure Zero-GC Core &bull; Cmd/Ctrl+Enter to Run</span>
</header>

<div class="toolbar" id="bar-guide">
  <button class="btn secondary" onclick="stepGuide(-1)">&larr; Prev</button>
  <select id="guide-select" onchange="loadGuideChapter(parseInt(this.value, 10))"></select>
  <button class="btn secondary" onclick="stepGuide(1)">Next &rarr;</button>
  <button class="btn" onclick="runCurrentAion('run')">&#9654; Run</button>
  <button class="btn secondary" onclick="runCurrentAion('prove')">Check &amp; Prove</button>
  <button class="btn secondary" onclick="runCurrentAion('report')">Prover Report</button>
  <button class="btn secondary" onclick="runCurrentAion('emit-gno')">Emit Gno</button>
  <button class="btn warn" id="btn-break-top" onclick="triggerBreakIt()">&#9889; Try Breaking It</button>
  <button class="btn secondary" onclick="resetGuideChapter()">Reset</button>
  <label style="display:flex;align-items:center;gap:5px;font-size:12px;color:var(--muted);cursor:pointer;">
    <input type="checkbox" id="strict-caps-guide" checked /> --strict-caps
  </label>
</div>

<div class="toolbar" id="bar-aion" style="display:none;">
  <select id="aion-select" onchange="loadAionExample(this.value)"></select>
  <button class="btn" onclick="runCurrentAion('run')">&#9654; Run</button>
  <button class="btn secondary" onclick="runCurrentAion('report')">Prover Report</button>
  <button class="btn secondary" onclick="runCurrentAion('prove')">Cert JSON</button>
  <button class="btn secondary" onclick="runCurrentAion('emit-gno')">Emit Gno</button>
  <label style="display:flex;align-items:center;gap:5px;font-size:12px;color:var(--muted);cursor:pointer;">
    <input type="checkbox" id="strict-caps" /> --strict-caps
  </label>
</div>

<div class="toolbar" id="bar-gnovm" style="display:none;">
  <input type="text" id="gno-filter" placeholder="Search 2,284 tests (e.g. lend, v3)..." oninput="filterGnoList()" />
  <select id="gno-select" onchange="loadGnoFile(this.value)"></select>
  <button class="btn" onclick="runGno('run')">&#9654; Run on GnoVM</button>
  <button class="btn secondary" onclick="runGno('check')">Typecheck (#6344)</button>
  <button class="btn secondary" onclick="runGno('prove')">Prove (gnoprove)</button>
  <label style="display:flex;align-items:center;gap:5px;font-size:12px;color:var(--muted);">
    gas: <input type="text" id="gas-limit" value="50000000" style="width:92px;" title="Gas limit (0 = unmetered)" />
  </label>
</div>

<!-- Guide layout: Prose on left, Editor + Output stacked on right -->
<main id="view-guide" class="guide-mode">
  <section class="pane left" id="guide-pane"></section>
  <section class="right-stack">
    <div class="ed-box">
      <div class="pane-head"><span id="guide-ed-label">chapter-0.ao</span></div>
      <textarea id="guide-editor" spellcheck="false"></textarea>
    </div>
    <div class="out-box">
      <div class="pane-head">
        <span>Live Output</span>
        <span id="guide-badges" style="display:flex; gap:6px; align-items:center;"></span>
      </div>
      <pre id="guide-output">Click "Run" (or press Cmd/Ctrl+Enter) to execute this chapter live.</pre>
    </div>
  </section>
</main>

<!-- Examples / GnoVM layout: Editor on left, Output on right -->
<main id="view-std" style="display:none;">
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
let mode = 'guide';
let chapters = [];
let chIdx = 0;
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

const gEditor = document.getElementById('guide-editor');
const gOutput = document.getElementById('guide-output');
const gBadges = document.getElementById('guide-badges');
const gEdLabel = document.getElementById('guide-ed-label');
const gPane = document.getElementById('guide-pane');

function wireEditorKeys(el, isGuide) {
  el.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
      e.preventDefault();
      if (isGuide || mode === 'aion') runCurrentAion('run'); else runGno('run');
    }
    if (e.key === 'Tab') {
      e.preventDefault();
      const s = el.selectionStart, end = el.selectionEnd;
      el.value = el.value.substring(0, s) + '    ' + el.value.substring(end);
      el.selectionStart = el.selectionEnd = s + 4;
    }
  });
}
wireEditorKeys(editor, false);
wireEditorKeys(gEditor, true);

function switchTab(next) {
  if (mode === 'aion') aionCode = editor.value;
  if (mode === 'gnovm') gnoCode = editor.value;
  mode = next;
  document.getElementById('tab-guide').classList.toggle('active', mode === 'guide');
  document.getElementById('tab-aion').classList.toggle('active', mode === 'aion');
  document.getElementById('tab-gnovm').classList.toggle('active', mode === 'gnovm');
  document.getElementById('bar-guide').style.display = mode === 'guide' ? 'flex' : 'none';
  document.getElementById('bar-aion').style.display = mode === 'aion' ? 'flex' : 'none';
  document.getElementById('bar-gnovm').style.display = mode === 'gnovm' ? 'flex' : 'none';
  document.getElementById('view-guide').style.display = mode === 'guide' ? 'grid' : 'none';
  document.getElementById('view-std').style.display = mode === 'guide' ? 'none' : 'grid';
  if (mode === 'aion') {
    editor.value = aionCode;
    edLabel.textContent = 'examples/' + aionFile;
  } else if (mode === 'gnovm') {
    editor.value = gnoCode;
    edLabel.textContent = 'packages/gnovm/tests/' + gnoFile;
  }
}

function renderResult(res, outEl, badgeEl) {
  badgeEl.innerHTML = '';
  const st = document.createElement('span');
  st.className = 'badge ' + (res.ok ? 'ok' : 'err');
  st.textContent = res.ok ? 'OK (exit ' + res.exit_code + ')' : 'EXIT ' + res.exit_code;
  badgeEl.appendChild(st);

  const tm = document.createElement('span');
  tm.className = 'badge info';
  tm.textContent = res.ms + ' ms';
  badgeEl.appendChild(tm);

  const lk = document.createElement('span');
  lk.className = 'badge ' + (res.leaks ? 'err' : 'ok');
  lk.textContent = res.leaks ? 'RC LEAK' : '0 RC leaks';
  badgeEl.appendChild(lk);

  if (res.expected_match === true || res.expected_match === false) {
    const em = document.createElement('span');
    em.className = 'badge ' + (res.expected_match ? 'ok' : 'err');
    em.textContent = res.expected_match ? 'Matches Oracle' : 'Oracle Differs';
    badgeEl.appendChild(em);
  }

  outEl.textContent = '';
  if (res.stdout) outEl.appendChild(document.createTextNode(res.stdout));
  if (res.stderr) {
    const sp = document.createElement('span');
    sp.className = 'err-text';
    sp.textContent = (res.stdout ? '\n--- stderr ---\n' : '') + res.stderr;
    outEl.appendChild(sp);
  }
  if (!res.stdout && !res.stderr) {
    outEl.textContent = '(no output)';
  }
}

function loadGuideChapter(idx) {
  if (!chapters.length) return;
  chIdx = Math.max(0, Math.min(chapters.length - 1, idx));
  const ch = chapters[chIdx];
  document.getElementById('guide-select').value = String(chIdx);
  document.getElementById('strict-caps-guide').checked = !!ch.strict_caps;
  gEditor.value = ch.code;
  gEdLabel.textContent = 'guide/' + ch.id + '.ao';
  gBadges.innerHTML = '';
  gOutput.textContent = 'Click "Run", "Check & Prove", "Prover Report", or "Try Breaking It" to test Chapter ' + ch.num + ' live.';

  gPane.innerHTML =
    '<span class="ch-pill">Chapter ' + ch.num + ' &bull; ' + ch.focus + '</span>' +
    '<h2>' + ch.title + '</h2>' +
    '<p class="ch-sub">' + ch.summary + '</p>' +
    ch.prose_html +
    '<div class="break-box"><div><strong>Experiment:</strong> ' + ch.break_label + '</div>' +
    '<button class="btn warn" onclick="triggerBreakIt()">&#9889; Load &amp; Run Broken Code</button></div>' +
    '<div class="nav-row">' +
      '<button class="btn secondary" ' + (chIdx === 0 ? 'disabled' : '') + ' onclick="stepGuide(-1)">&larr; Previous Chapter</button>' +
      '<button class="btn secondary" ' + (chIdx === chapters.length - 1 ? 'disabled' : '') + ' onclick="stepGuide(1)">Next Chapter &rarr;</button>' +
    '</div>';
  gPane.scrollTop = 0;
}

function stepGuide(delta) {
  loadGuideChapter(chIdx + delta);
}

function resetGuideChapter() {
  loadGuideChapter(chIdx);
}

async function triggerBreakIt() {
  const ch = chapters[chIdx];
  if (!ch) return;
  gEditor.value = ch.break_code;
  gEdLabel.textContent = 'guide/' + ch.id + '_broken.ao (experiment)';
  document.getElementById('strict-caps-guide').checked = !!ch.strict_caps;
  const act = ch.break_action === 'check' ? 'prove' : ch.break_action;
  await runCurrentAion(act);
}

async function loadAionExample(fname) {
  aionFile = fname;
  const r = await fetch('/api/aion/source?file=' + encodeURIComponent(fname));
  const j = await r.json();
  aionCode = j.code || '';
  document.getElementById('strict-caps').checked = !!j.strict_caps;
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

async function runCurrentAion(action) {
  const isGuide = (mode === 'guide');
  const code = isGuide ? gEditor.value : editor.value;
  if (!isGuide) aionCode = code;
  const fname = isGuide ? (chapters[chIdx].id + '.ao') : aionFile;
  const sc = document.getElementById(isGuide ? 'strict-caps-guide' : 'strict-caps').checked;
  const outEl = isGuide ? gOutput : output;
  const badgeEl = isGuide ? gBadges : badges;
  outEl.textContent = 'Running aionc ' + action + (sc ? ' --strict-caps' : '') + '...';
  badgeEl.innerHTML = '';
  const r = await fetch('/api/aion/' + action, {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({code: code, file: fname, strict_caps: sc}),
  });
  renderResult(await r.json(), outEl, badgeEl);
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
  renderResult(await r.json(), output, badges);
}

async function init() {
  const rg = await fetch('/api/guide');
  chapters = await rg.json();
  const gsel = document.getElementById('guide-select');
  chapters.forEach((ch, idx) => {
    const o = document.createElement('option');
    o.value = String(idx);
    o.textContent = ch.num + '. ' + ch.title;
    gsel.appendChild(o);
  });
  loadGuideChapter(0);

  const r1 = await fetch('/api/examples');
  const secs = await r1.json();
  const sel = document.getElementById('aion-select');
  for (const s of secs) {
    const og = document.createElement('optgroup');
    og.label = s.section;
    for (const it of s.items) {
      const o = document.createElement('option');
      o.value = it.file;
      o.textContent = it.file + ' — ' + it.title;
      og.appendChild(o);
    }
    sel.appendChild(og);
  }
  await loadAionExample('01_hello.ao');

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
        if parsed.path == "/api/guide":
            self._send_json(GUIDE_CHAPTERS)
            return
        if parsed.path == "/api/examples":
            self._send_json(EXAMPLE_SECTIONS)
            return
        if parsed.path == "/api/aion/source":
            fname = os.path.basename(qs.get("file", ["01_hello.ao"])[0])
            full = os.path.join(EXAMPLES_DIR, fname)
            if not os.path.isfile(full):
                self._send_json({"error": "not found"}, 404)
                return
            code_txt = open(full, "r", errors="replace").read()
            self._send_json({"file": fname, "code": code_txt, "strict_caps": ("func main(os OS)" in code_txt)})
            return
        if parsed.path == "/api/gnovm/list":
            self._send_json({"curated": GNOVM_CURATED, "entries": MANIFEST_INDEX})
            return
        if parsed.path == "/api/gnovm/source":
            rel = qs.get("path", ["gnoprove/verified_vault.gno"])[0]
            candidates = [(GNOVM_TESTS_DIR, rel)]
            if L is not None:
                candidates.extend([
                    (L.UPSTREAM_FILES, rel[len("files/"):] if rel.startswith("files/") else rel),
                    (L.UPSTREAM_GOCORPUS, rel[len("gocorpus/"):] if rel.startswith("gocorpus/") else rel),
                ])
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
    for ch in AG.CHAPTERS:
        sc = bool(ch.get("strict_caps", True))
        rt = handle_aion_action("run", ch["code"], ch["id"] + ".ao", strict_caps=sc)
        assert rt["ok"] and not rt["leaks"], f"guide {ch['id']} run failed: {rt}"
        rp = handle_aion_action("report", ch["code"], ch["id"] + ".ao", strict_caps=sc)
        assert rp["ok"] and '"prover_info"' in rp["stdout"], f"guide {ch['id']} report failed: {rp}"
        act = "prove" if ch["break_action"] == "check" else ch["break_action"]
        rb = handle_aion_action(act, ch["break_code"], ch["id"] + "_break.ao", strict_caps=sc)
        comb = (rb.get("stdout", "") + "\n" + rb.get("stderr", "")).lower()
        assert (not rb["ok"]) and (ch["break_expect"].lower() in comb), f"guide {ch['id']} break failed: {rb}"

    c1 = open(os.path.join(EXAMPLES_DIR, "01_hello.ao")).read()
    r1 = handle_aion_action("run", c1, "01_hello.ao", strict_caps=True)
    assert r1["ok"] and "hello world" in r1["stdout"] and not r1["leaks"], f"aion run failed: {r1}"

    c2 = open(os.path.join(EXAMPLES_DIR, "07_contracts.ao")).read()
    r2 = handle_aion_action("prove", c2, "07_contracts.ao", strict_caps=True)
    assert r2["ok"] and '"status": "proven"' in r2["stdout"], f"aion prove failed: {r2}"

    gnovm_ms = 0
    if os.path.isdir(GNOVM_TESTS_DIR) and os.path.isfile(GNOVM):
        c3 = open(os.path.join(GNOVM_TESTS_DIR, "gnoprove", "verified_vault.gno")).read()
        r3 = handle_gnovm_action("run", c3)
        assert r3["ok"] and r3["expected_match"] is True and not r3["leaks"], f"gnovm run failed: {r3}"
        r4 = handle_gnovm_action("prove", c3)
        assert r4["ok"] and "status:      proven" in r4["stdout"] and not r4["leaks"], f"gnovm prove failed: {r4}"

        c4 = open(os.path.join(GNOVM_TESTS_DIR, "files", "zrealm_lend_helper.gno")).read()
        r5 = handle_gnovm_action("run", c4)
        assert r5["ok"] and r5["expected_match"] is True and not r5["leaks"], f"gnovm lend failed: {r5}"
        gnovm_ms = r5["ms"]

    print(
        f"PLAYGROUND_SELFTEST_OK guide_chapters={len(GUIDE_CHAPTERS)} examples={sum(len(s['items']) for s in EXAMPLE_SECTIONS)} "
        f"gnovm_corpus={len(MANIFEST_INDEX)} aion_run={r1['ms']}ms gnovm_run={gnovm_ms}ms"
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
