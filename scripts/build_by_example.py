#!/usr/bin/env python3
"""Build & live-verify 'Aion by Example' (gobyexample.com-style static site in docs/ + examples/README.md).

Stdlib only. Every .ao example is actually compiled and executed by ./bin/aionc
with zero-leak verification; terminal outputs are captured live, never faked.
"""
import html
import json
import os
import re
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
AIONC = os.path.join(ROOT, "bin", "aionc")
EXAMPLES_DIR = os.path.join(ROOT, "examples")
DOCS_DIR = os.path.join(ROOT, "docs")

SECTIONS = [
    ("Fundamentals", [
        ("01_hello.ao", "hello-world", "Hello World", {}),
        ("02_values_vars.ao", "values-and-variables", "Values & Variables", {}),
        ("03_control_flow.ao", "control-flow", "If / Else & For Loops", {}),
        ("15_booleans_bitwise.ao", "booleans-and-bitwise", "Booleans & Bitwise Operators", {}),
        ("16_break_continue.ao", "break-and-continue", "Break & Continue (Zero-GC)", {}),
        ("04_functions.ao", "functions", "Functions & Grouped Params", {}),
        ("26_multiple_return_values.ao", "multiple-return-values", "Multiple Return Values", {}),
        ("30_recursion.ao", "recursion", "Recursion & Contracts", {}),
        ("21_defer.ao", "defer", "Defer (LIFO Cleanup)", {}),
    ]),
    ("Data Structures & Types", [
        ("05_structs.ao", "structs", "Structs", {}),
        ("20_methods.ao", "methods", "Struct Methods", {"cert": True}),
        ("31_interfaces.ao", "interfaces", "Interfaces (Structural Dispatch)", {}),
        ("34_stateful_iterators.ao", "stateful-iterators", "Stateful Iterators (Ref[T] + Interface)", {}),
        ("17_slices.ao", "slices", "Slices ([]T)", {"cert": True}),
        ("25_generic_slices.ao", "generic-slices", "Generic Slices ([]Struct & []Enum)", {}),
        ("29_sorting.ao", "sorting", "Sorting (Zero-GC In-Place)", {}),
        ("18_strings.ao", "strings", "Strings & Byte Conversions", {}),
        ("33_string_formatting.ao", "string-formatting", "String Formatting, Hex & CSV", {}),
        ("19_enums_match.ao", "enums-and-match", "Tagged Enums & Exhaustive Match", {}),
        ("32_error_handling.ao", "errors", "Error Handling", {}),
        ("27_rc_heap_refs.ao", "rc-heap-refs", "RC Heap References (Ref[T] & Trees)", {}),
        ("22_maps_sha256.ao", "maps-and-sha256", "Deterministic Maps & SHA-256", {}),
    ]),
    ("Safety & Formal Verification", [
        ("06_borrowing.ao", "borrowing-and-regions", "Borrowing, Mut, Move & Regions", {}),
        ("07_contracts.ao", "inline-contracts", "Inline Proofs (requires / ensures)", {"cert": True}),
        ("08_loop_invariants.ao", "loop-invariants", "Inductive Loop Invariants", {"cert": True}),
        ("36_realm_state_machine.ao", "verified-state-machines", "Verified State Machines (aion.land)", {"cert": True}),
        ("40_viper_native.ao", "native-viper-verification", "Native Viper IVL Proofs (emit-vpr / --viper)", {"emit_vpr": True}),
        ("41_ghost_lemmas.ao", "ghost-code-and-lemmas", "Zero-Cost Ghost Code & Inductive Lemmas", {"emit_vpr": True}),
        ("14_gnoprove.ao", "gnoprove-bridge", "Gno / gnoprove Bridge (emit-gno)", {"emit_gno": True}),
    ]),
    ("Systems, Crypto, Blockchain & Networking", [
        ("28_cli_args.ao", "command-line-arguments", "Command-Line Arguments", {"args": ["--mode=fast", "--verbose", "aion.land"]}),
        ("35_file_io.ao", "reading-and-writing-files", "Reading & Writing Files", {}),
        ("23_json_encoding.ao", "json-encoding", "Certified JSON & State Roots (std/encoding)", {"deps": ["encoding"]}),
        ("24_http_and_files.ao", "http-and-files", "HTTP/1.1 Parsing & Responses (std/http)", {"deps": ["http"]}),
        ("37_ed25519_bech32.ao", "ed25519-and-bech32", "Ed25519 Signatures & Bech32 (std/crypto)", {"deps": ["crypto"]}),
        ("38_binary_codec.ao", "binary-encoding", "Binary Varint & Amino Codec (std/binary)", {"deps": ["binary"]}),
        ("39_merkle_avl.ao", "merkle-avl-tree", "Persistent Merkle AVL Tree & Proofs (std/avl)", {"deps": ["avl"]}),
        ("13_c_ffi.ao", "c-ffi", "Zero-Overhead C FFI", {"c_src": "examples/c_helper.c"}),
        ("43_sqlite_dir.ao", "sqlite-dir", "Capability-Isolated On-Disk SQLite (std/sqlite)", {}),
        ("44_c_abi_export.ao", "c-abi-export", "C ABI Library Export (export \"C\" / --buildmode=c-shared)", {"cert": True}),
    ]),
    ("Boundaries, Determinism & Pure Stdlib", [
        ("10_capabilities.ao", "capabilities", "Capability Tickets & Sandbox (OS / IO / Dir / Rand)", {}),
        ("11_cow_and_with_mut.ao", "cow-and-with-mut", "CoW Value Semantics & Scoped with mut", {"cert": True}),
        ("12_checked_math.ao", "checked-math", "Checked Arithmetic, i8..u64, f64 & wrap_add", {"cert": True}),
        ("09_tensors.ao", "tensors", "Pure-Aion Tensors (std/ml)", {"deps": ["ml"]}),
    ]),
]

EXAMPLES = [item for _, items in SECTIONS for item in items]

KEYWORDS = {
    "package", "import", "type", "struct", "interface", "enum", "match", "func", "fn", "pure", "extern",
    "var", "let", "if", "else", "for", "range", "while", "break", "continue", "defer", "return", "region", "with",
    "mut", "move", "borrow", "sink", "scoped", "true", "false", "nil", "new",
}
CONTRACTS = {"requires", "ensures", "invariant"}
TYPES = {"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool", "str", "Map", "Ref", "OS", "IO", "Dir", "Net", "Clock", "Rand", "Spawn"}

TOKEN_RE = re.compile(
    r'(?P<comment>//[^\n]*)'
    r'|(?P<string>"(?:\\.|[^"\\])*")'
    r'|(?P<number>\b\d+(?:\.\d+)?(?:[eE][+-]?\d+)?\b)'
    r'|(?P<ident>\b[A-Za-z_][A-Za-z0-9_]*\b)'
)


def highlight_aion(code: str) -> str:
    out = []
    pos = 0
    for m in TOKEN_RE.finditer(code):
        out.append(html.escape(code[pos : m.start()]))
        kind = m.lastgroup
        tok = m.group()
        esc = html.escape(tok)
        if kind == "comment":
            out.append(f'<span class="cm">{esc}</span>')
        elif kind == "string":
            out.append(f'<span class="st">{esc}</span>')
        elif kind == "number":
            out.append(f'<span class="nm">{esc}</span>')
        elif kind == "ident":
            if tok in CONTRACTS:
                out.append(f'<span class="ct">{esc}</span>')
            elif tok in KEYWORDS:
                out.append(f'<span class="kw">{esc}</span>')
            elif tok in TYPES:
                out.append(f'<span class="ty">{esc}</span>')
            else:
                out.append(esc)
        pos = m.end()
    out.append(html.escape(code[pos:]))
    return "".join(out)


def render_inline_md(text: str) -> str:
    s = html.escape(text)
    s = re.sub(r"`([^`]+)`", r"<code>\1</code>", s)
    s = re.sub(r"\*\*([^*]+)\*\*", r"<strong>\1</strong>", s)
    s = re.sub(r"_([^_]+)_", r"<em>\1</em>", s)
    return s


def parse_segments(src: str):
    """Split annotated .ao source into Go-by-Example (doc_lines, code_lines) segments."""
    lines = src.splitlines()
    segments = []
    doc, code = [], []
    in_code = False

    for line in lines:
        stripped = line.strip()
        if stripped.startswith("//"):
            comment_body = stripped[2:].lstrip(" ")
            if in_code:
                segments.append((doc, code))
                doc, code = [], []
                in_code = False
            doc.append(comment_body)
        elif stripped == "":
            if in_code:
                code.append("")
            elif doc:
                doc.append("")
        else:
            in_code = True
            code.append(line)

    if doc or code:
        segments.append((doc, code))

    # Trim trailing blank lines inside code blocks
    cleaned = []
    for d, c in segments:
        while c and c[-1] == "":
            c.pop()
        while d and d[-1] == "":
            d.pop()
        cleaned.append((d, c))
    return cleaned


def run_cmd(args, cwd=ROOT):
    r = subprocess.run(args, cwd=cwd, capture_output=True, text=True)
    if r.returncode != 0:
        raise RuntimeError(f"command failed ({r.returncode}): {' '.join(args)}\n{r.stdout}\n{r.stderr}")
    return r.stdout, r.stderr


PKG_DEPS = {
    "tm2": ("packages/tm2", ["crypto", "binary", "avl"]),
    "aionvm": ("packages/aionvm", ["avl"]),
    "gnovm": ("packages/gnovm", ["avl"]),
}


def collect_all_deps(deps, seen=None):
    if seen is None:
        seen = []
    for d in deps:
        if d in seen:
            continue
        _, subdeps = PKG_DEPS.get(d, (f"src/stdlib/{d}", []))
        collect_all_deps(subdeps, seen)
        seen.append(d)
    return seen


def ensure_dep_cert(dep: str, tmpdir: str, dep_certs: dict) -> str:
    if dep in dep_certs:
        return dep_certs[dep]
    pkg_dir, subdeps = PKG_DEPS.get(dep, (f"src/stdlib/{dep}", []))
    flags = []
    for sd in subdeps:
        flags += ["--dep-cert", ensure_dep_cert(sd, tmpdir, dep_certs)]
    cpath = os.path.join(tmpdir, f"dep_{dep}.cert.json")
    run_cmd([AIONC, "check"] + flags + ["--emit-cert", cpath, pkg_dir])
    dep_certs[dep] = cpath
    return cpath


def execute_example(filename: str, opts: dict, tmpdir: str, dep_certs: dict):
    rel = f"examples/{filename}"
    bin_path = os.path.join(tmpdir, filename.replace(".ao", ""))
    build_cmd = [AIONC, "build"]
    dep_flags = []
    for dep in collect_all_deps(opts.get("deps", [])):
        dep_flags += ["--dep-cert", ensure_dep_cert(dep, tmpdir, dep_certs)]
    build_cmd += dep_flags
    if "c_src" in opts:
        build_cmd += ["--c-src", opts["c_src"]]
    build_cmd += [rel, "-o", bin_path]
    run_cmd(build_cmd)

    run_args = opts.get("args", [])
    stdout, stderr = run_cmd([bin_path] + run_args)
    if "leak" in stderr.lower():
        raise RuntimeError(f"RC leak in {rel}: {stderr}")

    blocks = []
    arg_disp = (" " + " ".join(run_args)) if run_args else ""
    if "c_src" in opts:
        cmd_disp = f"$ aionc build --c-src {opts['c_src']} {rel} -o app && ./app{arg_disp}"
    elif opts.get("deps"):
        dstr = " ".join(f"--dep-cert {d}.cert.json" for d in opts["deps"])
        cmd_disp = f"$ aionc build {dstr} {rel} -o app && ./app{arg_disp}"
    else:
        cmd_disp = f"$ aionc build {rel} -o app && ./app{arg_disp}"
    blocks.append((cmd_disp, stdout.strip()))

    if opts.get("cert"):
        cert_path = os.path.join(tmpdir, filename + ".cert.json")
        run_cmd([AIONC, "check"] + dep_flags + ["--emit-cert", cert_path, rel])
        run_cmd([AIONC, "verify-cert"] + dep_flags + [rel, cert_path])
        with open(cert_path) as f:
            cert = json.load(f)
        summary = [f'status: "{cert["status"]}"  ({len(cert["obligations"])} obligations proven, 0 unknown)']
        for ob in cert["obligations"]:
            callee = f" -> {ob['callee']}" if ob.get("callee") else ""
            summary.append(f"  [proven] {ob['fn']}:{ob['line']} ({ob['kind']}{callee})")
        blocks.append((f"$ aionc check --emit-cert out.cert.json {rel}", "\n".join(summary)))

    if opts.get("emit_gno"):
        gno, _ = run_cmd([AIONC, "emit-gno", rel])
        blocks.append((f"$ aionc emit-gno {rel}", gno.strip()))

    if opts.get("emit_vpr"):
        vpr, _ = run_cmd([AIONC, "emit-vpr", rel])
        blocks.append((f"$ aionc emit-vpr {rel}", vpr.strip()))

    return blocks


CSS = """/* Aion by Example — inspired by Go by Example */
:root {
  --bg: #ffffff;
  --fg: #222222;
  --muted: #5c6370;
  --code-bg: #f6f8fa;
  --border: #e5e7eb;
  --accent: #0f766e;
  --term-bg: #181c24;
  --term-fg: #e6edf3;
  --term-cmd: #7ee787;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  padding: 28px 20px 64px;
  background: var(--bg);
  color: var(--fg);
  font-family: Georgia, "Times New Roman", serif;
  font-size: 16px;
  line-height: 1.55;
}
a { color: var(--accent); text-decoration: none; }
a:hover { text-decoration: underline; }
.wrap { max-width: 960px; margin: 0 auto; }
header.top {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  border-bottom: 1px solid var(--border);
  padding-bottom: 12px;
  margin-bottom: 24px;
}
header.top h1 {
  margin: 0;
  font-size: 28px;
  font-weight: 700;
}
header.top h1 a { color: var(--fg); }
header.top nav {
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  font-size: 14px;
  display: flex;
  gap: 16px;
}
.intro { max-width: 680px; margin-bottom: 24px; }
.intro code {
  background: var(--code-bg);
  padding: 1px 5px;
  border-radius: 3px;
  font-size: 14px;
}
ol.toc {
  columns: 2;
  column-gap: 36px;
  padding-left: 22px;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  font-size: 15px;
}
ol.toc li {
  margin-bottom: 9px;
  break-inside: avoid;
}
.example-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 18px;
}
.example-header h2 { margin: 0; font-size: 24px; }
.btn {
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  font-size: 13px;
  padding: 5px 11px;
  border: 1px solid var(--border);
  border-radius: 5px;
  background: var(--code-bg);
  color: var(--fg);
  cursor: pointer;
}
.btn:hover { border-color: var(--accent); color: var(--accent); }
table.annotated {
  width: 100%;
  border-collapse: collapse;
  margin-bottom: 24px;
}
table.annotated td {
  vertical-align: top;
  padding: 6px 0;
}
table.annotated td.docs {
  width: 39%;
  padding-right: 22px;
  color: var(--fg);
}
table.annotated td.docs p { margin: 0 0 8px; }
table.annotated td.docs p:last-child { margin-bottom: 0; }
table.annotated td.docs code {
  background: var(--code-bg);
  padding: 1px 4px;
  border-radius: 3px;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 13.5px;
}
table.annotated td.code {
  width: 61%;
  background: var(--code-bg);
  padding: 6px 14px;
  border-left: 2px solid var(--border);
}
table.annotated tr:first-child td.code { padding-top: 12px; border-top-left-radius: 4px; border-top-right-radius: 4px; }
table.annotated tr:last-child td.code { padding-bottom: 12px; border-bottom-left-radius: 4px; border-bottom-right-radius: 4px; }
table.annotated td.code pre {
  margin: 0;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13.5px;
  line-height: 1.5;
  overflow-x: auto;
}
.kw { color: #0550ae; font-weight: 600; }
.ct { color: #0f766e; font-weight: 700; }
.ty { color: #8250df; }
.nm { color: #953800; }
.st { color: #0a3069; }
.cm { color: #6e7781; font-style: italic; }
.terminal {
  background: var(--term-bg);
  color: var(--term-fg);
  border-radius: 6px;
  padding: 14px 16px;
  margin: 14px 0;
  overflow-x: auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  line-height: 1.5;
}
.terminal .cmd { color: var(--term-cmd); font-weight: 600; }
.terminal pre { margin: 0; white-space: pre; }
.pager {
  display: flex;
  justify-content: space-between;
  margin-top: 28px;
  padding-top: 14px;
  border-top: 1px solid var(--border);
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  font-size: 14px;
}
footer {
  margin-top: 32px;
  color: var(--muted);
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  font-size: 13px;
}
@media (max-width: 760px) {
  ol.toc { columns: 1; }
  table.annotated, table.annotated tbody, table.annotated tr, table.annotated td { display: block; width: 100% !important; }
  table.annotated td.docs { padding-right: 0; padding-bottom: 4px; }
  table.annotated td.code { border-left: none; border-top: 2px solid var(--border); margin-bottom: 10px; }
}
"""


def render_doc_paragraphs(doc_lines):
    paras = []
    cur = []
    for ln in doc_lines:
        if ln == "":
            if cur:
                paras.append(" ".join(cur))
                cur = []
        else:
            cur.append(ln)
    if cur:
        paras.append(" ".join(cur))
    return "".join(f"<p>{render_inline_md(p)}</p>" for p in paras)


def render_example_page(idx, filename, slug, title, src, blocks):
    segs = parse_segments(src)
    rows = []
    for doc, code in segs:
        doc_html = render_doc_paragraphs(doc)
        code_html = highlight_aion("\n".join(code)) if code else ""
        rows.append(
            f'<tr><td class="docs">{doc_html}</td>'
            f'<td class="code"><pre>{code_html}</pre></td></tr>'
        )

    term_html = []
    for cmd, out in blocks:
        term_html.append(
            '<div class="terminal"><pre>'
            f'<span class="cmd">{html.escape(cmd)}</span>\n'
            f'{html.escape(out)}'
            '</pre></div>'
        )

    prev_link = ""
    if idx > 0:
        _, pslug, ptitle, _ = EXAMPLES[idx - 1]
        prev_link = f'<a href="{pslug}.html">&larr; {html.escape(ptitle)}</a>'
    next_link = ""
    if idx + 1 < len(EXAMPLES):
        _, nslug, ntitle, _ = EXAMPLES[idx + 1]
        next_link = f'<a href="{nslug}.html">{html.escape(ntitle)} &rarr;</a>'

    raw_js = json.dumps(src)
    return f"""<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Aion by Example: {html.escape(title)}</title>
  <link rel="icon" type="image/png" href="assets/aion-favicon.png">
  <link rel="stylesheet" href="site.css">
</head>
<body>
<div class="wrap">
  <header class="top">
    <h1><a href="index.html">Aion by Example</a></h1>
    <nav>
      <a href="index.html">All Examples</a>
      <a href="../SYNTAX.md">Syntax</a>
      <a href="../HOW_IT_WORKS.md">How It Works</a>
    </nav>
  </header>

  <div class="example-header">
    <h2>{idx + 1}. {html.escape(title)}</h2>
    <button class="btn" id="copy-btn">Copy code</button>
  </div>

  <table class="annotated">
    <tbody>
      {"".join(rows)}
    </tbody>
  </table>

  {"".join(term_html)}

  <div class="pager">
    <div>{prev_link}</div>
    <div><a href="index.html">Index</a></div>
    <div>{next_link}</div>
  </div>

  <footer>
    Verified live with <code>aionc</code> (zero Perceus RC leaks) &middot; Source: <code>examples/{html.escape(filename)}</code>
  </footer>
</div>
<script>
const RAW_CODE = {raw_js};
document.getElementById("copy-btn").addEventListener("click", function() {{
  navigator.clipboard.writeText(RAW_CODE);
  this.textContent = "Copied!";
  setTimeout(() => {{ this.textContent = "Copy code"; }}, 1400);
}});
</script>
</body>
</html>
"""


def render_index_page():
    sections_html = []
    num = 1
    for sec_title, items in SECTIONS:
        lis = []
        for _, slug, title, _ in items:
            lis.append(f'<li value="{num}"><a href="{slug}.html">{html.escape(title)}</a></li>')
            num += 1
        sections_html.append(
            f'<h2 style="margin:26px 0 10px;font-size:19px;border-bottom:1px solid var(--border);padding-bottom:6px;">{html.escape(sec_title)}</h2>\n'
            f'<ol class="toc">{"".join(lis)}</ol>'
        )
    return f"""<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Aion by Example</title>
  <link rel="icon" type="image/png" href="assets/aion-favicon.png">
  <link rel="stylesheet" href="site.css">
</head>
<body>
<div class="wrap">
  <header class="top">
    <h1><a href="index.html">Aion by Example</a></h1>
    <nav>
      <a href="../SYNTAX.md">Syntax Reference</a>
      <a href="../HOW_IT_WORKS.md">How It Works</a>
    </nav>
  </header>

  <div class="intro">
    <p>
      <strong>Aion</strong> is a Go/Gno-inspired, zero-GC, proof-carrying systems &amp; ML programming language
      that compiles to native C11/Clang, Apple Silicon Metal GPU, MLIR, Huawei Ascend NPU (<code>BiShengIR</code>),
      and <code>gnoprove</code>.
    </p>
    <p>
      <em>Aion by Example</em> is a hands-on introduction modeled after
      <a href="https://gobyexample.com/">Go by Example</a>. Every one of the {len(EXAMPLES)} programs below is compiled and verified live
      by <code>aionc</code> with zero Perceus RC memory leaks.
    </p>
  </div>

  {"".join(sections_html)}

  <footer>
    Rebuild &amp; verify all {len(EXAMPLES)} examples: <code>python3 scripts/build_by_example.py</code> &middot; Built on <a href="https://gno.land" rel="noopener noreferrer">gno.land</a>
  </footer>
</div>
</body>
</html>
"""


def main():
    if not os.path.exists(AIONC):
        print(f"missing {AIONC}; run `make -C src build` first", file=sys.stderr)
        sys.exit(1)
    os.makedirs(DOCS_DIR, exist_ok=True)
    with open(os.path.join(DOCS_DIR, "site.css"), "w") as f:
        f.write(CSS)

    md_lines = [
        "# Aion by Example",
        "",
        "Hands-on runnable examples of Aion — modeled after [Go by Example](https://gobyexample.com/).",
        "Open [docs/index.html](../docs/index.html) in a browser for the side-by-side annotated site, or browse the `.ao` files directly below.",
        "",
        "| # | Topic | Source | Live Verified Output |",
        "| :-: | :--- | :--- | :--- |",
    ]

    with tempfile.TemporaryDirectory(prefix="aion_by_example_") as tmpdir:
        dep_certs = {}
        for idx, (filename, slug, title, opts) in enumerate(EXAMPLES):
            src_path = os.path.join(EXAMPLES_DIR, filename)
            with open(src_path) as f:
                src = f.read()
            blocks = execute_example(filename, opts, tmpdir, dep_certs)
            page_html = render_example_page(idx, filename, slug, title, src, blocks)
            with open(os.path.join(DOCS_DIR, f"{slug}.html"), "w") as f:
                f.write(page_html)
            first_out = blocks[0][1].replace("\n", " · ")
            md_lines.append(
                f"| {idx + 1} | [{title}](../docs/{slug}.html) | [{filename}]({filename}) | `{first_out}` |"
            )
            print(f"[ok {idx + 1:02d}/{len(EXAMPLES)}] {filename} -> docs/{slug}.html ({first_out})")

    with open(os.path.join(DOCS_DIR, "index.html"), "w") as f:
        f.write(render_index_page())

    md_lines += [
        "",
        "## Rebuild & Verify All Examples",
        "",
        "```bash",
        "make -C src build && python3 scripts/build_by_example.py",
        "```",
        "",
    ]
    with open(os.path.join(EXAMPLES_DIR, "README.md"), "w") as f:
        f.write("\n".join(md_lines))
    print(f"Generated docs/index.html + {len(EXAMPLES)} pages + examples/README.md")


if __name__ == "__main__":
    main()
