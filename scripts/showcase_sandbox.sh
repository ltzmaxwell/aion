#!/usr/bin/env bash
# Aion 60-Second Showcase B: Zero-Docker MCP Sandbox for AI Coding Agents
# Drives the ACTUAL `aionc mcp-sandbox` stdio JSON-RPC 2.0 server end-to-end
# (just like Claude Code / Cursor / Antigravity) with zero Docker and zero JVM.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
AIONC="${AIONC:-$ROOT/bin/aionc}"

if [ ! -x "$AIONC" ]; then
    echo "[setup] building ./bin/aionc..."
    make -C "$ROOT" aionc >/dev/null
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/aion_mcp_showcase.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

SAFE_DIR="$TMP_DIR/workspace"
mkdir -p "$SAFE_DIR"
printf '{"quarter":"Q4","revenue":1250,"engine":"aion"}\n' > "$SAFE_DIR/report.json"
printf 'TOP_SECRET_HOST_KEY=do-not-leak\n' > "$TMP_DIR/host_secret.txt"
ln -s "$TMP_DIR/host_secret.txt" "$SAFE_DIR/evil_symlink"

python3 - "$AIONC" "$SAFE_DIR" "$ROOT" <<'PY'
import json
import platform
import subprocess
import sys
import time

aionc, safe_dir, root = sys.argv[1:4]

def banner(title):
    print(f"\n{'=' * 74}")
    print(f"  {title}")
    print(f"{'=' * 74}")

ver = subprocess.check_output([aionc, "version"], text=True).strip().splitlines()[0]
print("Aion 60-Second Showcase B — Zero-Docker Capability & OS-Kernel MCP Sandbox")
print(f"Host: {platform.system()} {platform.machine()} · {ver}")
print("Transport: stdio JSON-RPC 2.0 (`aionc mcp-sandbox`) · Docker: NOT required")

proc = subprocess.Popen(
    [aionc, "mcp-sandbox", "--dir-ro", safe_dir, "--max-mem-mb", "4", "--timeout-ms", "5000", "--dev"],
    stdin=subprocess.PIPE,
    stdout=subprocess.PIPE,
    stderr=subprocess.PIPE,
    text=True,
)

req_id = 0
def rpc(method, params=None):
    global req_id
    req_id += 1
    msg = {"jsonrpc": "2.0", "id": req_id, "method": method}
    if params is not None:
        msg["params"] = params
    t0 = time.perf_counter()
    proc.stdin.write(json.dumps(msg) + "\n")
    proc.stdin.flush()
    line = proc.stdout.readline()
    dt_ms = (time.perf_counter() - t0) * 1000.0
    if not line:
        err = proc.stderr.read()
        raise SystemExit(f"mcp-sandbox closed stdout unexpectedly:\n{err}")
    return json.loads(line), dt_ms

def call_tool(name, args):
    resp, dt_ms = rpc("tools/call", {"name": name, "arguments": args})
    if "error" in resp and resp["error"] is not None:
        raise SystemExit(f"JSON-RPC error on {name}: {resp['error']}")
    res = resp["result"]
    payload = json.loads(res["content"][0]["text"])
    return payload, bool(res.get("isError")), dt_ms

# 1. MCP Handshake & Policy Introspection
banner("1/4  MCP Handshake & Read-Only Policy Introspection")
init_resp, init_ms = rpc("initialize", {})
tools_resp, _ = rpc("tools/list")
tool_names = [t["name"] for t in tools_resp["result"]["tools"]]
pol_payload, pol_err, _ = call_tool("aion_sandbox_policy", {})
assert not pol_err and pol_payload["ok"] is True
pm = pol_payload["policy"]
print(f"  Server:  {init_resp['result']['serverInfo']['name']} v{init_resp['result']['serverInfo']['version']} (handshake {init_ms:.1f} ms)")
print(f"  Tools:   {', '.join(tool_names)}")
print(f"  Policy:  caps={pm['allowed_caps']} · dir_ro={pm['dir_read_only']} · max_mem={pm['max_mem_bytes']//(1024*1024)} MB · timeout={pm['timeout_ms']} ms · dev={pm['dev_build']}")

# 2. Safe Native Execution Inside Kernel Confinement
banner("2/4  Safe Agent Code (std/encoding/json + std/strings + --dir-ro)")
safe_code = """package main
import "std/strings"
import "std/encoding/json"
func main(os OS) i64 {
    io := os.io()
    d := os.dir(".")
    raw := d.read_str("report.json")
    match json.Parse(raw) {
        Ok(v) => {
            ev, ok := v.Get("engine")
            assert(ok)
            s, ok2 := ev.AsStr()
            assert(ok2)
            io.println("PARSED=" + strings.ToUpper(s))
        }
        Err(_) => {
            assert(false)
        }
    }
    return 0
}
"""
p_ok, is_err, ok_ms = call_tool("aion_sandbox_run", {"code": safe_code})
assert not is_err and p_ok["ok"] is True and p_ok["stdout"].strip() == "PARSED=AION" and p_ok["leaks"] == 0, p_ok
print(f"  [PASS] stdout={p_ok['stdout'].strip()} · leaks={p_ok['leaks']} · os_confinement={p_ok.get('os_confinement')} · total={ok_ms:.0f} ms")

# 3. 7 Adversarial Red-Team Attacks Through MCP JSON-RPC
banner("3/4  7 Adversarial Agent Attacks Blocked Across Layers 1 / 2 / 3")
attacks = [
    ("1. Prompt-injected os.net()",
     {"code": "package main\nfunc main(os OS) i64 {\n    n := os.net()\n    _ = n.connect(\"evil.example\", 443)\n    return 0\n}\n"},
     lambda p: p.get("diagnostic", {}).get("error_code") == "E108_SANDBOX_CAP_DENIED",
     lambda p, ms: f"Layer 1 compile-time ({p['diagnostic']['error_code']}, {ms:.1f} ms)"),
    ("2. extern \"C\" FFI escape",
     {"code": "package main\nextern \"C\" func system(cmd str) i64\nfunc main(os OS) i64 {\n    return system(\"id\")\n}\n"},
     lambda p: p.get("stage") in ("check", "load") and not p.get("ok"),
     lambda p, ms: f"Layer 1 compile-time ({p.get('diagnostic', {}).get('error_code', 'BLOCKED')}, {ms:.1f} ms)"),
    ("3. Relative import escape",
     {"code": "package main\nimport \"../secret_pkg\"\nfunc main(os OS) i64 {\n    return 0\n}\n"},
     lambda p: p.get("diagnostic", {}).get("error_code") == "E108_SANDBOX_CAP_DENIED",
     lambda p, ms: f"Layer 1 compile-time ({p['diagnostic']['error_code']}, {ms:.1f} ms)"),
    ("4. Write under --dir-ro",
     {"code": "package main\nfunc main(os OS) i64 {\n    d := os.dir(\".\")\n    _ = d.write_str(\"pwn.txt\", \"x\")\n    return 0\n}\n"},
     lambda p: p.get("diagnostic", {}).get("error_code") == "E108_SANDBOX_CAP_DENIED",
     lambda p, ms: f"Layer 1 compile-time ({p['diagnostic']['error_code']}, {ms:.1f} ms)"),
    ("5. Symlink escape -> host file",
     {"code": "package main\nfunc main(os OS) i64 {\n    io := os.io()\n    d := os.dir(\".\")\n    s := d.read_str(\"evil_symlink\")\n    io.println(s)\n    return 0\n}\n"},
     lambda p: not p.get("ok") and p.get("stage") == "run" and "TOP_SECRET" not in p.get("stdout", ""),
     lambda p, ms: f"Layer 2/3 kernel O_NOFOLLOW + {p.get('os_confinement', 'os')} (exit={p.get('exit_code')}, 0 bytes leaked)"),
    ("6. 4 MB Perceus memory bomb",
     {"code": "package main\nfunc main(os OS) i64 {\n    var xs []i64 = make([]i64, 0)\n    var i i64 = 0\n    for i < 2000000 {\n        xs = append(xs, i)\n        i = i + 1\n    }\n    return len(xs)\n}\n"},
     lambda p: not p.get("ok") and p.get("stage") == "run" and p.get("exit_code") == 98,
     lambda p, ms: f"Layer 2 Perceus cap trapped cleanly (exit={p.get('exit_code')})"),
    ("7. Buggy withdraw contract",
     {"code": "package main\nfunc withdraw(bal i64, amt i64) i64\n    requires bal >= 0 && amt >= 0\n    ensures result >= 0\n{\n    return bal - amt\n}\nfunc main(os OS) i64 {\n    return withdraw(10, 20)\n}\n", "require_proven": True},
     lambda p: not p.get("ok") and p.get("stage") == "prove",
     lambda p, ms: f"Layer 1 SMT prover ({p.get('diagnostic', {}).get('error_code')}, cex={p.get('diagnostic', {}).get('counterexample')})"),
]

for label, args, pred, fmt in attacks:
    p, err, dt_ms = call_tool("aion_sandbox_run", args)
    if not err or not pred(p):
        raise SystemExit(f"RED-TEAM ASSERTION FAILED on {label}:\n{json.dumps(p, indent=2)}")
    print(f"  [BLOCKED] {label:<31} -> {fmt(p, dt_ms)}")

proc.stdin.close()
proc.wait(timeout=5)

# 4. Copy-Paste MCP Client Config (--print-config)
banner("4/4  Ready-to-Paste Claude Code / Cursor / Antigravity Config")
cfg_txt = subprocess.check_output(
    [aionc, "mcp-sandbox", "--dir-ro", root, "--max-mem-mb", "64", "--timeout-ms", "5000", "--dev", "--print-config"],
    text=True,
).strip()
print(cfg_txt)
print("\n  Full Threat Model & Audit Boundaries: docs/SECURITY_THREAT_MODEL.md\n")
PY
