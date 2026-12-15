# Aion Versioning, Stability & Platform Compatibility Policy (`COMPATIBILITY.md`)

**Current Development Line:** `v0.8.x-dev` (Core Spec `v0.8-core`, [`SPEC.md`](SPEC.md))  
**`v1.0.0` Reserve Policy:** `v1.0.0` remains reserved until Aion completes external security audit of `aionc sandbox` and multi-release real-world soak (`aion.land` and external users).

---

## 1. Frozen Core vs. Experimental Stability Promise

| Surface | Stability Guarantee (`v0.8.x` → `v1.0`) | CI Verification |
| :--- | :--- | :--- |
| **Frozen Core Language** (`SPEC.md` `§1`–`§9`) | No silent breaking syntax or semantic changes. Any unavoidable pre-`v1.0` change requires a documented migration note and conformance suite update. | 42-case [`eval/conformance/`](eval/conformance/) suite (`11` pass + `22` compile-fail + `9` runtime-trap) under default `--proof-opt`, `--no-proof-opt`, and `ASan`+`UBSan` on Linux & macOS. |
| **Core CLI** (`check`, `run`, `build`, `test`, `fmt`, `version`, `verify-cert`, `mod`, `emit-smt`, `emit-gno`, `lsp`, `clean`) | Flags and `--json` diagnostic schema (`error_code`, `file`, `span`, `message`, `counterexample`, `suggested_edit`) remain backward-compatible across `v0.8.x`. | `go test -C src -count=1 ./...` |
| **Core Stdlib** (`std/{errors,result,slices,maps,sort,collections,avl,bigint,rand,strings,bytes,utf8,unicode,strconv,fmt,regexp,template,mime,encoding/*,base64,hex,binary,toml,proto,os,fs,path,io,bufio,exec,flag,log,time,context,sync,compress,testing,net,http,ws,url,hash,math,math/bits}`) | Additive changes preferred; breaking API signatures carry a deprecation release notice. All suites enforce `0` Perceus RC leaks. | `make test-stdlib` (normal + `ASan`+`UBSan`). |
| **Pre-Audit Hardened** (`aionc sandbox`, `aionc mcp-sandbox`) | Policy flags fail closed (unknown flags rejected); JSON output contract stays stable. **Not yet externally security-audited** — see [`docs/SANDBOX.md`](docs/SANDBOX.md). | OS kernel red-team probes (`TestSandboxTask33OSConfinementAndRedTeam`) + `scripts/demo_sandbox.sh` on Linux & macOS. |
| **Experimental** (`std/tls`, `std/crypto`, `std/ml`, `packages/llm`, `packages/nn`, `packages/rl`, `aionc sim`, `port-eval`, `emit-mlir`/`emit-metal`/`emit-cuda`/`emit-ssa`, `--target=metal`, `@kernel`, `Tensor[...]`, `GPU`) | **No stability or security-audit guarantee.** May change or move out of the compiler repository at any time. | Tested on best-effort basis; never marketed as production-ready. |

---

## 2. Proof Certificate, Lockfile & Prover Compatibility

- `.cert.json` files bind `file_hash`, `deps`, `obligations`, `trust_summary`, `prover_info`, and `cert_hash` (`SHA-256`).
- `aion.lock` (`lock_version: 1`) pins every `require <module> <ref> [url]` dependency in `aion.mod` to its exact 40-char Git commit SHA, deterministic source tree hash (`tree_hash`), and per-package `source_hash` + `cert_hash`. Cache or lockfile tampering fails closed with `E309_LOCK_MISMATCH` across `aionc mod verify`, `check`, `build`, `run`, and `test`.
- Upgrading `aionc` may strengthen the prover (discharging previously `"unknown"` obligations), which changes `obligations` and requires regenerating cached `.aion/certs/` certificates via `aionc clean` + `aionc check`.
- Upgrading `aionc` will **never** turn a sound runtime-checked `"unknown"` obligation into an unsound `"proven"` claim. Every release validates proof-guided check elision via differential testing (`src/prover_diff_test.go`).

---

## 3. Platform Support Tiers

| Tier | Platforms | Status & Guarantees |
| :--- | :--- | :--- |
| **Tier 1 (Full CI Verified)** | **Linux `x86_64`** (`ubuntu-latest`), **macOS `arm64`** (`macos-latest`) | Every commit runs full `go test` (with Z3), 42-case conformance suite, OS kernel sandbox red-team (`seccomp-bpf`+Landlock / Seatbelt), 48/48 stdlib suites, 41/41 examples, and `ASan`+`UBSan`. |
| **Tier 2 (Release Artifacts & Build-Checked)** | **Linux `arm64`**, **macOS `x86_64`**, **Windows `amd64`** | Prebuilt `aionc` release binaries published on versioned tags; Windows `aionc.exe` build & pure compiler unit tests verified in CI. *(Note: OS-level sandbox confinement on Windows is not yet implemented — `aionc sandbox` on Windows runs compile-time & runtime checks only.)* |

---

## 4. Release & Deprecation Process

- Releases follow conservative pre-`v1.0` semantic tags (`v0.8.x`) published via `.github/workflows/release.yml` with `SHA256SUMS.txt`.
- Legacy v0.1 syntax aliases (`fn`, `->`, `let`, `while`, `borrow`, `sink`, `@pure`) remain accepted throughout `v0.8.x` and will be revisited prior to `v1.0.0`.
