# Aion Security & Sandbox Threat Model (Pre-Audit)

> **Audit Status:** This threat model documents the exact defense-in-depth boundaries implemented in `aionc` (`v0.1.0-dev`). Aion's sandbox (`aionc sandbox` / `aionc mcp-sandbox`), certificate supply chain (`aion.lock`, `.cert.json`), and experimental crypto/TLS packages (`std/crypto`, `std/tls`) have **not yet undergone an external third-party security audit**. For hostile multi-tenant workloads, pair `aionc sandbox` with a VM or container outer perimeter.

---

## 1. Security Objectives & Assets Protected

When an AI coding agent or untrusted script runs under `aionc sandbox` or `aionc mcp-sandbox`, Aion aims to protect four host assets:

1. **Host filesystem confidentiality & integrity** — preventing reads outside an explicit `--dir` / `--dir-ro` root and preventing writes/renames/deletes under `--dir-ro`.
2. **Network isolation** — blocking ambient outbound sockets, Unix domain sockets, and listening sockets unless explicitly allowlisted (`--allow-caps=net --allow-net=host:port`).
3. **Host process, environment & FFI boundaries** — preventing `extern "C"` FFI escapes, subprocess execution (`os.exec()`), ambient environment secret reads (`os.env()`), and orphan background process leaks.
4. **Host availability (CPU / RAM / stdout DoS)** — bounding memory growth via Perceus allocation tracking + POSIX `setrlimit`, capping stdout/stderr, and killing runaway process groups on wall-clock timeout.

---

## 2. Three-Layer Defense-in-Depth Architecture

### Layer 1 — Compile-Time Policy & Pure-Builtin Allowlist (`src/sandbox.go`, `src/checker.go`, `src/mcp_sandbox.go`)

Before a C file is even emitted or compiled (`0 ms` rejection):
- **Non-forgeable capability tickets (`--strict-caps` forced on):** every side effect requires an explicit capability value rooted in `func main(os OS)` and checked against `SandboxPolicy.checkCapMethod`. This holds in imported code too (a local named like a built-in cannot hide an ambient call); a closure that captures a ticket may only flow where the destination type shows a capability (parameter, field, enum payload), never through containers, `new`, plain variables or capability-free calls; a struct literal may not leave out a field holding a ticket; `Map`/`Chan` of capability types are refused; `extern "C"` functions are refused as values as well as calls. `caps strict` in `aion.mod` also applies to `aionc test`, `mod verify`, `mod get` and `mod tidy`.
- **Fail-closed capability defaults:** `defaultSandboxPolicy()` grants `IO` only (NO `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `GPU`, `Env`, `Exec`, `trap_shutdown`).
- **Flag-order safety:** `--dir-ro <path>` sets `ForceDirRO = true`, keeping the directory read-only even if `--allow-caps=io,dir` appears later on the command line.
- **No FFI or arbitrary local imports:** `extern "C"` declarations and non-`std/*` package imports (`import "../..."` or locked Git deps) are rejected statically with `E107`/`E108_SANDBOX_CAP_DENIED`. `std/*` is read only from the stdlib beside the `aionc` executable (never `AION_STDLIB`, `aion.mod` or the working folder).
- **Policy validation:** each `--allow-net` entry must be `host:port` (port 1–65535, IPv6 bracketed, no zones); `--allow-net`/`--dir` given without the `net`/`dir` capability are dropped; a `--dir` that cannot be resolved fails before the build. Policy strings put into C `#define`s escape `?` (no trigraphs).
- **Bounded build:** one deadline, `max(60s, 6 × --timeout-ms)`, covers loading, checking, proving (each z3 query included) and the C compile, for `aion_sandbox_run`, `aion_check_proof` and the Viper tools' loading. A compile-time const string is at most 1 MiB, and at most 16 MiB per file. `aionc sandbox -` reads at most 1 MiB of stdin.
- **MCP JSON-RPC input hardening (`src/mcp_sandbox.go`):**
  - Bounded request lines (`2 MiB`; a longer line is skipped, and past `64 MiB` the session ends), bounded source payloads (`1 MiB`), bounded arg count (`128`) and total arg bytes (`64 KiB`), and NUL-byte rejection (`-32602`) on both `code` and `args`.
  - Ephemeral temp directories per tool call (cleaned immediately) and read-only policy introspection (`aion_sandbox_policy`) — the MCP client can never escalate host-configured capabilities. Each call carries its own policy (no shared global), and host temp paths appear as `$TMPDIR` in tool output.

### Layer 2 — Hardened C11 Runtime Handles (`src/runtime_sys.go`, `src/codegen_c.go`)

Even if a program is granted `Dir` or `Net`:
- **Pinned `Dir` handle (`root_fd` + `openat(O_NOFOLLOW)`):** `os.dir(...)` resolves relative to the sandbox root, rejects `..` traversal components, and uses kernel `O_NOFOLLOW` so symlinks pointing outside `--dir` (e.g. `evil_link -> /etc/hosts`) trap at runtime.
- **Generational fd tables:** `Dir`/`Net` descriptors are never exposed as raw forgeable integers to user code. Each slot counts the calls using it, so a handle closed by another thread is closed for real only when they finish, and its number cannot be reused under them; dropping a `Dir` closes its open handles.
- **`Dir` stays pinned:** a `Dir` made with `d.sub()` before the folder exists keeps its parent's fd and walks each part with `openat(O_DIRECTORY|O_NOFOLLOW)`; `run_capture_dir` uses `fchdir` on that fd. Only an `os.dir()` root is opened by path. `write_atomic` temp files are unique (`O_EXCL`).
- **Exec and sockets:** pipes and sockets are close-on-exec from creation on Linux (`pipe2`, `SOCK_CLOEXEC`, `accept4`) and right after it on macOS, and the Exec child closes every fd above stderr before `exec`; a NUL byte in the program or an argument is refused. The child keeps the program's environment (already empty in the sandbox unless `env` is granted).
- **Unix sockets (outside the sandbox only):** `Net.unix_listen`/`unix_connect` need a writable `Dir`; the path stays inside it without following links, and only an existing socket file is ever replaced. Ports outside 0–65535 are refused.
- **Shared ports:** `Net.listen` never shares. `Net.listen_shared` lets any program of the same user that also asks for it take part of the traffic (all of it on macOS), so use it only where you trust those programs.
- **Deterministic Perceus memory cap (`AION_MAX_MEM_BYTES`):** every heap allocation, including runtime scratch buffers (exec argv, select waiters, GPU, file reads) and thread stacks, updates live-byte accounting (a negative size is an error) and exits deterministically with `exit_code = 98` upon hitting `--max-mem-mb`. Network reads ask for at most 1 GiB per call.
- **Wall-clock supervision & output caps:** stdout/stderr are capped (`--max-output`, default `64 KiB`), and expired runs receive process-group `SIGKILL` (`exit_code = 124`, `timed_out = true`).

### Layer 3 — OS Kernel Confinement (`src/sandbox_os_unix.go`, `src/sandbox_os_c.go`)

Defense-in-depth inside the OS kernel so even a hypothetical compiler/codegen bug cannot access host resources:

| Platform | Kernel Mechanism | Enforced Restrictions |
| :--- | :--- | :--- |
| **Linux (`x86_64` / `arm64`)** | `PR_SET_NO_NEW_PRIVS` + **Landlock LSM** + **`seccomp-bpf`** + `setrlimit` + `PR_SET_PDEATHSIG` + process-group kill | Restricts filesystem access to runtime libs + `/dev/{null,zero,urandom,random}` + explicit `--dir` (RO or RW, refused if it is a symbolic link), using every Landlock right the kernel knows (ABI 1–5). Without `exec`, seccomp is an allowlist: unlisted calls fail with `ENOSYS`, and `socket`/`ioctl`/`kill`/`clone`/`open` are checked by argument (no namespaces, threads only with `spawn`, writes only in a RW `--dir`). With `exec`, a denylist refuses namespaces, `setsid`/`setpgid`, `memfd_create`, SysV/POSIX IPC, `mknod`, mount and key calls, `TIOCSTI`, and signals to pid 1, to every process (`-1`) or to another group; with Landlock ABI 6 (Linux 6.12+) signals and abstract unix sockets are also kept inside the sandbox, on older kernels a program allowed `exec` can still signal other processes of the same user. A call from another ABI (x32, i386) kills the process. Limits: `RLIMIT_CORE=0`, `RLIMIT_CPU`, `RLIMIT_NOFILE`, `RLIMIT_FSIZE`, `RLIMIT_AS`, and `RLIMIT_NPROC` with `spawn`/`exec`; at most 64 threads with 4 MiB stacks counted in the memory limit. |
| **macOS (`arm64` / `x86_64`)** | **Seatbelt** (`sandbox-exec` default-deny `.sb`, minimal `dyld-support.sb` only — never `system.sb`/`bsd.sb`) + `setrlimit` + process-group kill | `(deny default)` denies all network, exec, fork, and filesystem access outside minimal dyld libs, the compiled binary, and the canonicalized `--dir` root (RO or RW). If `/usr/bin/sandbox-exec` is missing the program is not run. A non-loopback `--allow-net=host:port` becomes `*:port` (Seatbelt cannot name hosts, so this also reaches services on this machine on that port; only the runtime check below refuses them); names resolve only through the mDNSResponder socket, never raw UDP 53; exact hosts are checked by Layer 2 `AION_SANDBOX_NET_ALLOW`, which also refuses a name resolving to a loopback, private, link-local or multicast address unless that `ip:port` is itself allowlisted. `exec` runs only the program itself and `/bin`, `/usr/bin`; `gpu` opens only the `AGXDeviceUserClient` and `IOSurfaceRootUserClient` IOKit clients. |
| **Windows** | Tier-2 build hygiene (`windows-build`) | **No OS kernel sandbox confinement yet.** Do not use `aionc sandbox` as a security boundary on Windows. |

> **Fails closed on Linux:** if the kernel has no Landlock, or any Landlock or seccomp step fails, the program stops before `main` with `sandbox OS confinement error: …` (exit 1). Other CPUs than `x86_64`/`arm64` are refused the same way. Building the C with `-DAION_SANDBOX_UNSAFE_NO_LANDLOCK` skips only the Landlock check; `aionc` never sets it.

---

## 3. Verification, Certificate & Supply-Chain Threat Model

| Surface | Guarantee Enforced | Failure Mode |
| :--- | :--- | :--- |
| **Proof-Guided Elision (`--proof-opt`)** | Checks are elided **only** from fresh in-memory AST proofs (never trusted from loaded `.cert.json` files — H2 forged-cert defense). Tested by comparing random programs with and without removed checks; testing is not a proof, so `--no-proof-opt` keeps every check. | Fail-closed: unproven checks remain runtime-checked. |
| **Content-Addressed Certs (`.cert.json`)** | `aionc verify-cert` recomputes source SHA-256 and `cert_hash`, and checks that `status` and `fully_proven` match the cert's own obligations (one self-check, also run by `loadUnit`, `aion.lock` verification and GnoSight export). Ed25519 signatures (`--sign-cert` / `--pubkey`) cover the whole cert except the signature, under the `aion-cert-sig-v2` domain, so no field can be changed without breaking it; a cert or `aion.lock` with unknown or repeated JSON fields is refused. `--min-obligations` counts the cert that was verified. | Fail-closed: `E304_CERT_INVALID` / `E306_CERT_SIGNATURE_INVALID`. |
| **Dependency certs (`--dep-cert`)** | A dep cert is taken as given only when signed with the `--pubkey` key (passed to `check`/`build`/`run`/`test`); any other dep cert only pins its package, which is proved again. It must name the same package, hold every `ensures`/`preserves` (spec-only, ghost and lemma included) and struct-invariant check, and any Tier-2 block must be a complete, verified, full-strength run. | Fail-closed: `E303_CERT_STALE` to `E306_CERT_SIGNATURE_INVALID`; under `--no-auto-certs` an unsigned dep cert is refused. |
| **Offline & Tier-2 verification** | `verify-cert --offline` demands what an online run would: same package, every Viper/gnoprove block verified with nothing dropped, overflow/vacuity/strict-AI on, the requested backend, and every function of the package covered. Online, every Tier-2 block present is re-run; an explicit `--gnoprove-backend` is never replaced by the cert's. | Fail-closed: `E304` / `E305`. |
| **GnoSight export (`cert export-gnosight`)** | `PROVED` only when the cert is fully proven and lists no gap (unproven calls, hidden promises, unconfirmed items, trusted externs, functions not shown to end, Viper not-checked, unverified Lean, weak gnoprove); otherwise `PARTIAL` with the reasons. Unsigned certs need `--allow-unsigned` and are marked unsigned. | Fail-closed: export refused or downgraded. |
| **Keys & Lean results** | `cert keygen` never overwrites or follows a symlink (private key 0600); a 64-byte key must match its seed. `checked_by_lean` is set only when Lean accepts the regenerated premises in the same run, never from a manifest on disk. `--emit-cert` is written atomically. | Fail-closed: keygen error; `checked_by_lean: false`. |
| **Git Dependency Lockfile (`aion.lock` v1)** | Pins full 40-char lowercase Git commit SHAs, sorted non-symlink `tree_hash`, and per-package `source_hash` + `cert_hash`. Holds exactly one entry per `require` (same ref and URL, no extras or duplicates), plus the requires of fetched modules (`indirect`); a `require` reached through `replace` needs its own valid lock. An import resolves through the longest matching entry, and only after the whole lock checks out. Checked on every non-sandbox load (`check`, `build`, `run`, `test`, `verify-cert`, `--no-auto-certs`, `certs manual`). Rejects Git flag injection (`-`/`--` refs). | Fail-closed: `E309_LOCK_MISMATCH`. |
| **Fetching modules (`mod get` / `mod tidy`)** | Git runs with a fresh `HOME`, no user or system config, no credential helper, hooks or templates, and only `https` unless `--allow-git-protocol file,ssh,http`. Cache entries are `<module>@<full commit>` (upper case escaped), replaced under a file lock on Unix (readers take none). Code in a fetched module imports only inside its own snapshot: its `replace` lines are ignored, absolute imports and paths leaving the snapshot are refused, and symlinked `.ao` files are refused at load. | Fail-closed: `E307_PKG_INVALID` / `E309`. |
| **Package names** | One short package name maps to one directory per program, imported directly or not; cached certs are named by full source hash and package directory. | Fail-closed: `E307_PKG_INVALID`. |
| **Viper Solver Isolation (`src/viper_sandbox_unix.go`)** | On macOS, native `ViperServer` JVM + Z3/Boogie runs under `/usr/bin/sandbox-exec` (no external network; loopback only on the daemon's own port; writes only to the job's scratch dir and `/dev/null`; 5 listed mach services) + sanitized env + process-group SIGKILL on cancel. Under `mcp-sandbox` the solver must run under Seatbelt or in hardened Docker (`--network=none --read-only --cap-drop=ALL`, `no-new-privileges`, pids/memory limits), else the call fails (E311); results are not cached. Outside MCP on Linux, native Viper still has only sanitized env + `Setpgid`. The ViperServer daemon has no authentication: any local user who reaches its loopback port can submit jobs; its state dir is 0700. | Bounded `-Xmx2g` + `memory_max_size=2000`. |

---

## 4. Explicitly Out of Scope (Honest Limits)

Aion's sandbox does **NOT** claim to defend against:

1. **Microarchitectural / CPU side channels** (Spectre, Meltdown, cache timing across sibling hardware threads).
2. **Host OS kernel vulnerabilities** (Seatbelt / Landlock / `seccomp-bpf` kernel 0-days).
3. **Host C11 compiler toolchain bugs** (malicious `.ao` triggering a bug in `clang`/`gcc` during the host compilation step — compilation happens outside the target binary's Seatbelt/seccomp sandbox, though guarded by a build timeout and bounded source size).
4. **Unaudited cryptography & TLS:** `std/crypto` and `std/tls` are explicitly **Experimental** and not constant-time / side-channel audited.
5. **Windows sandboxing:** Windows is currently Tier-2 compiler hygiene only; OS kernel sandboxing requires Linux or macOS.

---

## 5. Reproducible Red-Team Verification

Run the automated red-team suites directly on your own machine:

```bash
# 1. Interactive 60-second MCP JSON-RPC + OS sandbox showcase
make build && make showcase-sandbox

# 2. Full Go red-team suites (compile-time, O_NOFOLLOW, memory cap, timeout, OS kernel confinement, MCP JSON-RPC)
go test -C src -race -count=1 -v -run 'TestMCPSandbox|TestSandbox' .

# 3. Certificate tamper & supply-chain lockfile tests
go test -C src -count=1 -v -run 'TestCert|TestModLock|TestB4' .
```

Found a sandbox escape, proof-opt divergence, or certificate bypass? Please open a minimal `.ao` reproducer on [GitHub Issues](https://github.com/ltzmaxwell/aion/issues).
