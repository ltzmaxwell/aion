# Aion Capability Sandbox & MCP Server (`aionc sandbox` / `aionc mcp-sandbox`) — Experimental

> **Warning (Experimental — Not for Untrusted Code):** `aionc sandbox` currently enforces compile-time capability policies, `openat(O_NOFOLLOW)` directory scoping, Perceus memory caps, and process timeouts, but does **not** yet apply OS-level confinement (seccomp on Linux, Seatbelt on macOS) and has not undergone an external security audit. Do **not** use it to run untrusted or adversarial code in production.

Aion enforces capability tickets (`OS`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `IO`, `GPU`) at **compile time** and pairs them with kernel-enforced `openat(O_NOFOLLOW)` directory sandboxing, Perceus memory caps, wall-clock supervision, and concrete SMT counterexamples — inside one zero-dependency native binary (`./bin/aionc`).

---

## Why Zero-Docker Capability Sandboxing?

| Property | Docker / Container | Python / Node `exec` | Aion Sandbox (`aionc sandbox`) |
| :--- | :--- | :--- | :--- |
| Startup overhead | 500 ms – 5 s + daemon | ~20 ms | **0 ms rejection** on denied caps; native binary speed |
| Network exfiltration | Runtime firewall needed | Ambient sockets | **Refused at compile time** (`E108_SANDBOX_CAP_DENIED`) |
| Secret file exfiltration | Bind-mount misconfig risk | Ambient `open()` | **Pinned `Dir` + `openat(O_NOFOLLOW)`** blocks `..` & symlinks |
| FFI / shell escape | Possible inside container | `os.system` / `ctypes` | **`extern "C"` refused at compile time** (`E107`) |
| Memory / CPU DoS | Cgroups required | OOM-kills host | **Deterministic Perceus cap** (`exit 98`) + timeout (`exit 124`) |
| Logic bugs before run | Not checked | Not checked | **SMT prover returns concrete JSON counterexamples** |
| Stdlib access | Full image | Full stdlib | **Auto-certified `std/*`** (`std/strings`, `std/encoding/json`, `std/math`, etc.) |

---

## 30-Second Quick Start

```bash
# Build ./bin/aionc
make aionc

# Run the 6-scenario interactive security & proof demo (~3 seconds)
bash scripts/demo_sandbox.sh
```

**What you’ll see in the 6 scenarios (plain English):**
1. **Safe compute + `std/encoding/json` + `std/strings`:** Compiles and runs natively with `RESULT=AION` and `"leaks": 0`.
2. **Prompt-injected `os.net()` exfiltration:** Rejected at **compile time in `0 ms`** (`E108_SANDBOX_CAP_DENIED`) — the binary is never even built.
3. **Write attempt under `--dir-ro`:** Rejected at **compile time in `0 ms`** (`Dir is read-only under current sandbox policy`).
4. **Symlink escape (`evil_symlink -> /etc/hosts`) inside `--dir-ro`:** Trapped at runtime by kernel `openat(..., O_NOFOLLOW)` (`symlink escapes Dir root`).
5. **Memory bomb (`append` loop) under `--max-mem-mb 4`:** Trapped cleanly by Perceus memory tracking (`exit_code: 98`) without touching host RAM.
6. **Buggy `withdraw` contract:** Caught **before execution** (`stage: "prove"`) with a concrete SMT counterexample (`{"amt": 1, "bal": 0}`) so an AI agent can fix its own bug automatically.

### CLI Usage

```bash
# Default policy: IO only (NO Dir, NO Net, NO Env, NO Spawn, NO extern "C", 64 MB RAM, 5s timeout)
printf 'package main
import "std/strings"
func main(os OS) i64 {
    io := os.io()
    io.println(strings.to_upper("hello from zero-docker sandbox"))
    return 0
}
' | ./bin/aionc sandbox --json -

# Grant read-only access to ONE directory (writes & symlink escapes rejected!)
./bin/aionc sandbox --allow-caps=io,dir-ro --dir ./data --json analyze.ao

# Grant outbound access to ONE exact host:port allowlist
./bin/aionc sandbox --allow-caps=io,net --allow-net=127.0.0.1:8080 --json client.ao

# Require all contracts (`requires`/`ensures`/`invariant`) to be statically proven before running
./bin/aionc sandbox --require-proven --max-mem-mb 32 --timeout-ms 2000 --json task.ao
```

---

## Plug Into Any AI Coding Agent (Built-In MCP Server)

`aionc mcp-sandbox` speaks standard stdio **Model Context Protocol (JSON-RPC 2.0)** with **zero Python/Node dependencies** and exposes two tools:
- `aion_sandbox_run`: compiles, proves, and runs `.ao` code under the host-configured capability policy (the calling LLM cannot escalate privileges).
- `aion_check_proof`: runs typecheck + capability check + SMT proof in ~5 ms without executing, returning concrete counterexamples so the agent can self-heal.

### Claude Code / Cursor / Antigravity (`.mcp.json`)

```json
{
  "mcpServers": {
    "aion-sandbox": {
      "command": "/ABSOLUTE/PATH/TO/aion/bin/aionc",
      "args": [
        "mcp-sandbox",
        "--allow-caps=io,dir-ro",
        "--dir", "/ABSOLUTE/PATH/TO/SAFE_WORKSPACE",
        "--max-mem-mb", "64",
        "--timeout-ms", "5000"
      ]
    }
  }
}
```

---

## JSON Output Contract (`--json`)

Every `aionc sandbox --json` invocation returns a single machine-readable object:

```json
{
  "ok": true,
  "stage": "run",
  "exit_code": 0,
  "stdout": "HELLO FROM ZERO-DOCKER SANDBOX\n",
  "stderr": "",
  "leaks": 0,
  "duration_ms": 420,
  "elided_checks": {
    "bounds_elided": 4,
    "bounds_kept": 0,
    "overflow_elided": 6,
    "overflow_kept": 0,
    "divmod_elided": 0,
    "divmod_kept": 0,
    "invariants_elided": 2,
    "invariants_kept": 0
  }
}
```

When a policy violation or proof failure occurs (`ok: false`), `stage` is `"check"` or `"prove"`, the binary is **never built or executed**, and `diagnostic` includes `error_code`, `span`, `counterexample`, and `suggested_edit`.

---

## Defense-in-Depth Security Matrix

| Attack Vector | Layer 1 (Compile-Time) | Layer 2 (Runtime) |
| :--- | :--- | :--- |
| Unauthorized network (`os.net()`, `import "std/net"`) | `E108_SANDBOX_CAP_DENIED` (0 ms) | `AION_SANDBOX_NET_ALLOW` destination check |
| Host file read (`os.dir("/etc")`, `../../.ssh`) | `E108_SANDBOX_CAP_DENIED` if `dir` denied | Root pinned to `--dir`; `..` and `/` trapped |
| Symlink escape inside `--dir` | — | Kernel `openat(..., O_NOFOLLOW)` traps `ELOOP` |
| Write on `--dir-ro` | `E108_SANDBOX_CAP_DENIED` on `write_*` | `AionCapDir.readonly == 1` traps |
| Host secrets via env (`os.env("AWS_SECRET")`) | `E108_SANDBOX_CAP_DENIED` | Child spawned with empty `Env: []string{}` |
| C FFI / shell escape (`extern "C"`) | `E107_CAPABILITY_MISSING` | Never emitted to C |
| OOM / allocation bomb | — | Perceus `aion_live_bytes > AION_MAX_MEM_BYTES` (`exit 98`) |
| Infinite loop / hang | — | Supervisor kills process at `--timeout-ms` (`exit 124`) |
