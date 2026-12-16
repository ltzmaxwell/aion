# Aion Capability Sandbox & MCP Server (`aionc sandbox` / `aionc mcp-sandbox`)

> **Security Status (Pre-Audit):** `aionc sandbox` and `aionc mcp-sandbox` enforce three layers of defense-in-depth — compile-time capability policies with a fail-closed pure-builtin allowlist, hardened runtime handles (`openat(O_NOFOLLOW)`, pinned `root_fd`, generational `Dir`/`Net` fd tables, Perceus memory caps), and OS-level kernel confinement (default-deny Seatbelt on macOS; `PR_SET_NO_NEW_PRIVS` + Landlock LSM + `seccomp-bpf` on Linux; POSIX `setrlimit` + process-group `SIGKILL` tree kill on both). However, the sandbox has **not yet undergone an external third-party security audit** — do not rely on it as the sole isolation boundary for hostile multi-tenant workloads without an additional VM/container perimeter.

Aion enforces capability tickets (`OS`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `IO`, `GPU`, `Exec`) at **compile time** and pairs them with pinned `openat(O_NOFOLLOW)` directory sandboxing, generational `Dir`/`Net` fd tables, Perceus memory caps, OS-level kernel confinement, wall-clock process-group supervision, and concrete SMT counterexamples — inside one zero-dependency native binary (`./bin/aionc`).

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

## 60-Second Quick Start (Showcase B)

```bash
# Build ./bin/aionc and drive the live stdio MCP JSON-RPC sandbox across 7 adversarial attacks (< 3s)
make build && make showcase-sandbox

# Or run the standalone CLI 6-scenario demo:
bash scripts/demo_sandbox.sh
```

See [`docs/SECURITY_THREAT_MODEL.md`](SECURITY_THREAT_MODEL.md) for the full 3-layer threat model, kernel confinement matrix (macOS Seatbelt vs. Linux `seccomp-bpf` + Landlock LSM), and explicit out-of-scope boundaries.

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

`aionc mcp-sandbox` speaks standard stdio **Model Context Protocol (JSON-RPC 2.0)** with **zero Python/Node dependencies** and exposes five tools:
- `aion_sandbox_run`: compiles (supports `--dev` for fast `-O0` interactive loops), proves, and runs `.ao` code under the host-configured capability policy (the calling LLM cannot escalate privileges).
- `aion_check_proof`: runs typecheck + capability check + SMT proof in ~5 ms without executing, returning concrete counterexamples so the agent can self-heal.
- `aion_sandbox_policy`: read-only policy introspection returning the active host capability allowlist, directory confinement, memory/timeout caps, and build mode.
- `aion_viper_verify` & `aion_viper_assist`: Tier-2 native Viper Silicon/Carbon verification, AST mutation testing, and Houdini loop-invariant synthesis (see below).

### Generate a Ready-to-Paste `.mcp.json` (Claude Code / Cursor / Antigravity)

```bash
./bin/aionc mcp-sandbox --dir-ro ./workspace --max-mem-mb 64 --timeout-ms 5000 --dev --print-config
```

Or configure manually:

```json
{
  "mcpServers": {
    "aion-sandbox": {
      "command": "/ABSOLUTE/PATH/TO/aion/bin/aionc",
      "args": [
        "mcp-sandbox",
        "--dir-ro", "/ABSOLUTE/PATH/TO/SAFE_WORKSPACE",
        "--max-mem-mb", "64",
        "--timeout-ms", "5000",
        "--dev"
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
  "os_confinement": "macos-seatbelt+rlimit+pgid",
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

### MCP Tools: `aion_viper_verify` & `aion_viper_assist` (AI Formal Verification, Mutation & Houdini Synthesis Loop)
`aionc mcp-sandbox` exposes `aion_viper_verify` and `aion_viper_assist` alongside `aion_sandbox_run` and `aion_check_proof` so AI coding agents can run an automated **generate → synthesize loop invariants (Houdini) → prove → inspect Z3 counterexample → mutation-guided spec strengthening** loop without Docker or shell access:
* **`aion_viper_verify` Arguments:** `{ "code": "<aion source>", "fn": "optional,csv", "backend": "silicon|carbon|both", "mutate": false, "mutate_limit": 10 }` (`code` capped at `1 MiB`, `mutate_limit` capped at `30`, backend strictly allowlisted).
* **`aion_viper_verify` Response:** Structured JSON `{ "ok", "stage": "viper", "verdict", "backend", "verified_fns", "not_checked_fns", "diagnostics": [{ "file", "line", "col", "category", "message", "counterexample", "hint" }], "mutation": { "total", "evaluated", "killed", "survived", "kill_rate", "outcomes" } }`.
* **`aion_viper_assist` Arguments:** `{ "code": "<aion source>", "fn": "optional,csv", "mutate_suggest": false, "mutate_limit": 12 }`. Runs Houdini fixed-point invariant synthesis over Silicon and optional mutation-guided `ensures` strengthening (only emitting solver-verified clauses), returning `{ "ok", "verified_before", "verified_after", "loop_invariants", "ensures_suggested", "baseline_kill_rate", "improved_kill_rate", "patched_source", "unified_diff", "elapsed_ms" }`.
* **Static `@secret` Non-Interference (`E109_SECRET_FLOW_LEAK`):** Parameters, locals, and struct fields annotated `@secret` cannot flow directly, via struct/slice smuggling, or via implicit branch control flow into capability sinks (`Net`, `Dir`, `IO`, `Exec`, `OS`), ambient `print_*`, or public returns without passing through `sha256_hex`, `ed25519_sign`, `ed25519_pubkey`, or an explicit audited `declassify(...)`.
* **Solver Isolation (`src/viper_sandbox_unix.go`):** On macOS, local native ViperServer/Silicon/Carbon runs inside Seatbelt (`sandbox-exec`: zero external network, zero workspace writes, writes limited to scratch + `/tmp` for JVM `hsperfdata`, plus `Setpgid` process-group cleanup). On Linux, native Viper currently runs under a sanitized environment (`HOME`/`TMPDIR` pinned to scratch) + `Setpgid` process-group cleanup only (no Landlock/seccomp kernel confinement on the JVM yet — pair with a container/VM if kernel isolation of the solver JVM is required on Linux).

---

## Defense-in-Depth Security Matrix

| Attack Vector | Layer 1 (Compile-Time) | Layer 2 (Aion Runtime) | Layer 3 (OS Kernel Confinement) |
| :--- | :--- | :--- | :--- |
| Unauthorized network (`os.net()`, `import "std/net"`, UDP/DNS exfil) | `E108_SANDBOX_CAP_DENIED` (0 ms) | `AION_SANDBOX_NET_ALLOW` on TCP, UDP, and `lookup_host`; Unix sockets denied | Default-deny Seatbelt `network*` (macOS) / `seccomp-bpf` denies socket syscalls (Linux) |
| Host file read (`os.dir("/etc")`, `../../.ssh`) | `E108_SANDBOX_CAP_DENIED` if `dir` denied | Pinned `O_DIRECTORY\|O_NOFOLLOW\|O_CLOEXEC` `root_fd`; `..` and `/` trapped | Seatbelt allows `file-read*` only inside `--dir` (macOS) / Landlock LSM + `seccomp-bpf` (Linux) |
| Symlink escape inside `--dir` | — | Kernel `openat(..., O_NOFOLLOW)` traps `ELOOP` | OS kernel blocks reads/writes outside canonical `--dir` |
| Forged / foreign / closed fd (`d.fd_read(0, ...)`, `n.read(1, ...)`) | — | Generational `Dir`-bound and `Net` handle tables trap on forgery, cross-`Dir`, or UAF | `RLIMIT_NOFILE=128` + `O_CLOEXEC`/`FD_CLOEXEC` |
| Write on `--dir-ro` | `E108_SANDBOX_CAP_DENIED` on `write_*`/`fd_write` | `AionCapDir.readonly == 1` & read-only fd flag trap | Seatbelt omits `file-write*` (macOS) / Landlock RO + `seccomp-bpf` + `RLIMIT_FSIZE=0` |
| Unlisted ambient builtin (`flush_stdout`, raw `chan_close(i64)`) | Fail-closed explicit pure/object-cap allowlist (`E107`) | Runtime C `#ifdef AION_SANDBOX_MODE` guards | Kernel syscall confinement |
| Local / traversal imports (`import "../../..."`, `AION_STDLIB`) | Fixed-root `std/*`-only import resolver (`E108`), ignores `AION_STDLIB`/`aion.mod` | Build cache disabled; private `0700` C build dir | — |
| Host secrets via env (`os.env("AWS_SECRET")`) | `E108_SANDBOX_CAP_DENIED` | Child spawned with empty `Env: []string{}` + C guard | — |
| C FFI / subprocess / signal escape (`extern "C"`, `os.exec()`, `os.trap_shutdown()`) | `E107` / `E108` rejected at compile time | `Exec` and `sig_trap_shutdown` C guards trap | Seatbelt denies `process-fork` (macOS) / `seccomp-bpf` denies `execve`/`fork`/`clone` (Linux) |
| OOM / `mmap_bytes` bomb | — | Perceus `aion_live_bytes > AION_MAX_MEM_BYTES` (`exit 98`), including `mmap_bytes` & net buffers | Linux `RLIMIT_AS`; `RLIMIT_CORE=0` on both |
| Infinite loop / orphaned grandchild | — | Wall-clock supervisor (`exit 124`) | `Setpgid` process-group `SIGKILL(-pid)` tree kill + `RLIMIT_CPU` |
| MCP server DoS (oversized JSON/source/flags) | Strict policy-flag parser rejects unknown flags | Bounded 2 MiB JSON-RPC line, 1 MiB source, 128 args caps | — |

> **Platform verification note:** On macOS, Seatbelt (`sandbox-exec` with `dyld-support.sb` only — never `system.sb`), `setrlimit`, and `Setpgid` grandchild kill are verified by automated tests including raw C kernel escape probes (`src/sandbox_os_unix_test.go`). On Linux, `PR_SET_NO_NEW_PRIVS`, Landlock LSM (gracefully skipped on kernels without Landlock), `seccomp-bpf` (`x86_64`/`aarch64`), `setrlimit`, and `Setpgid` are implemented in `src/sandbox_os_c.go` / `src/sandbox_os_unix.go` and verified on Linux CI hosts.
