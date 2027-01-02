# Aion Versioning, Stability & Platform Compatibility Policy (`COMPATIBILITY.md`)

**Current Development Line:** `v0.1.x-dev` (Core Spec `v0.1-core`, [`SPEC.md`](SPEC.md))  
**The promise today:** Aion is early. Language rules, flags and APIs may still change; every breaking change gets a migration note ([`docs/MIGRATION.md`](docs/MIGRATION.md)).  
**`v1.0.0` Reserve Policy:** `v1.0.0` remains reserved until Aion completes external security audit of `aionc sandbox` and multi-release real-world soak (`aion.land` and external users).

---

## 1. Core vs. Experimental: What to Expect

| Surface | What to Expect (`v0.1.x`) | CI Verification |
| :--- | :--- | :--- |
| **Core Language** (`SPEC.md` `§1`–`§9`) | Rules may still change, never silently: every breaking change comes with a migration note and a conformance suite update. | 68-case [`eval/conformance/`](eval/conformance/) suite (`15` pass + `42` compile-fail + `11` runtime-trap) under default `--proof-opt`, `--no-proof-opt`, and `ASan`+`UBSan` on Linux & macOS. |
| **Core CLI** (`check`, `run`, `build`, `test`, `fmt`, `version`, `verify-cert`, `mod`, `emit-smt`, `emit-gno`, `lsp`, `clean`) | Flags and `--json` diagnostic schema (`error_code`, `file`, `span`, `message`, `counterexample`, `suggested_edit`) may still change; a breaking change gets a migration note. | `go test -C src -count=1 ./...` |
| **Core Stdlib** (`std/{errors,result,slices,maps,sort,collections,avl,bigint,rand,strings,bytes,utf8,unicode,strconv,fmt,regexp,template,mime,encoding/*,base64,hex,binary,toml,proto,os,fs,path,io,bufio,exec,flag,log,time,context,sync,compress,testing,net,http,ws,url,hash,math,math/bits}`) | Additive changes preferred; a breaking API change gets a migration note. All suites enforce `0` Perceus RC leaks. | `make test-stdlib` (normal + `ASan`+`UBSan`). |
| **Pre-Audit Hardened** (`aionc sandbox`, `aionc mcp-sandbox`) | Policy flags fail closed (unknown flags rejected); a breaking change to the JSON output gets a migration note. **Not yet externally security-audited** — see [`docs/SANDBOX.md`](docs/SANDBOX.md). | OS kernel red-team probes (`TestSandboxTask33OSConfinementAndRedTeam`) + `scripts/demo_sandbox.sh` on Linux & macOS. |
| **Experimental** (`std/tls`, `std/crypto`, `std/ml`, `packages/llm`, `packages/nn`, `packages/rl`, `aionc sim`, `port-eval`, `emit-mlir`/`emit-metal`/`emit-cuda`/`emit-ssa`, `--target=metal`, `@kernel`, `Tensor[...]`, `GPU`) | **No stability or security-audit guarantee.** May change or move out of the compiler repository at any time. | Tested on best-effort basis; never marketed as production-ready. |

---

## 2. Proof Certificate, Lockfile & Prover Compatibility

- `.cert.json` files bind `file_hash`, `deps`, `obligations`, `trust_summary`, `prover_info`, and `cert_hash` (`SHA-256`).
- `aion.lock` (`lock_version: 1`) pins every `require <module> <ref> [url]` dependency in `aion.mod` to its exact 40-char Git commit SHA, deterministic source tree hash (`tree_hash`), and per-package `source_hash` + `cert_hash`. Cache or lockfile tampering fails closed with `E309_LOCK_MISMATCH` across `aionc mod verify`, `check`, `build`, `run`, and `test`.
- Upgrading `aionc` may strengthen the prover (discharging previously `"unknown"` obligations), which changes `obligations` and requires regenerating cached `.aion/certs/` certificates via `aionc clean` + `aionc check`.
- **Moving from `v0.8.0-dev` or earlier:** [`docs/MIGRATION.md`](docs/MIGRATION.md) lists the changes that can break code, and what to do. All certificates must be made again, and signed ones signed again. What the certificate fields mean is in [`SPEC.md`](SPEC.md) §7.3.
- Upgrading `aionc` will **never** turn a sound runtime-checked `"unknown"` obligation into an unsound `"proven"` claim. Every release validates proof-guided check elision via differential testing (`src/prover_diff_test.go`).

---

## 3. Platform Support Tiers

| Tier | Platforms | Status & Guarantees |
| :--- | :--- | :--- |
| **Tier 1 (Full CI Verified)** | **Linux `x86_64`** (`ubuntu-latest`), **macOS `arm64`** (`macos-latest`) | Every commit runs full `go test` (with Z3), 68-case conformance suite, OS kernel sandbox red-team (`seccomp-bpf`+Landlock / Seatbelt), 52/52 stdlib suites, 41/41 examples, and `ASan`+`UBSan`. |
| **Tier 2 (Release Artifacts & Build-Checked)** | **Linux `arm64`**, **macOS `x86_64`**, **Windows `amd64`** | Prebuilt `aionc` release binaries published on versioned tags; Windows `aionc.exe` build & pure compiler unit tests verified in CI. *(Note: OS-level sandbox confinement on Windows is not yet implemented — `aionc sandbox` on Windows runs compile-time & runtime checks only.)* |

---

## 4. Release & Deprecation Process

- Releases use pre-`v1.0` tags (`v0.1.x`) published via `.github/workflows/release.yml` with `SHA256SUMS.txt`.
- The older pre-`v0.1` spellings (`fn`, `->`, `let`, `while`, `borrow`, `sink`, `@pure`) have been removed and now report position-sensitive `E001_PARSE_ERROR` migration diagnostics (see [`SPEC.md §1.5`](SPEC.md#15-canonical-go-style-syntax-removed-legacy-aliases) and [`docs/MIGRATION.md`](docs/MIGRATION.md)).
