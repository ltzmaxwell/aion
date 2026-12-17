# Aion Versioning, Stability & Platform Compatibility Policy (`COMPATIBILITY.md`)

**Current Development Line:** `v0.1.x-dev` (Core Spec `v0.1-core`, [`SPEC.md`](SPEC.md))  
**The promise today:** Aion is early. Language rules, flags and APIs may still change; every breaking change gets a migration note.  
**`v1.0.0` Reserve Policy:** `v1.0.0` remains reserved until Aion completes external security audit of `aionc sandbox` and multi-release real-world soak (`aion.land` and external users).

---

## 1. Core vs. Experimental: What to Expect

| Surface | What to Expect (`v0.1.x`) | CI Verification |
| :--- | :--- | :--- |
| **Core Language** (`SPEC.md` `§1`–`§9`) | Rules may still change, never silently: every breaking change comes with a migration note and a conformance suite update. | 42-case [`eval/conformance/`](eval/conformance/) suite (`11` pass + `22` compile-fail + `9` runtime-trap) under default `--proof-opt`, `--no-proof-opt`, and `ASan`+`UBSan` on Linux & macOS. |
| **Core CLI** (`check`, `run`, `build`, `test`, `fmt`, `version`, `verify-cert`, `mod`, `emit-smt`, `emit-gno`, `lsp`, `clean`) | Flags and `--json` diagnostic schema (`error_code`, `file`, `span`, `message`, `counterexample`, `suggested_edit`) may still change; a breaking change gets a migration note. | `go test -C src -count=1 ./...` |
| **Core Stdlib** (`std/{errors,result,slices,maps,sort,collections,avl,bigint,rand,strings,bytes,utf8,unicode,strconv,fmt,regexp,template,mime,encoding/*,base64,hex,binary,toml,proto,os,fs,path,io,bufio,exec,flag,log,time,context,sync,compress,testing,net,http,ws,url,hash,math,math/bits}`) | Additive changes preferred; a breaking API change gets a migration note. All suites enforce `0` Perceus RC leaks. | `make test-stdlib` (normal + `ASan`+`UBSan`). |
| **Pre-Audit Hardened** (`aionc sandbox`, `aionc mcp-sandbox`) | Policy flags fail closed (unknown flags rejected); a breaking change to the JSON output gets a migration note. **Not yet externally security-audited** — see [`docs/SANDBOX.md`](docs/SANDBOX.md). | OS kernel red-team probes (`TestSandboxTask33OSConfinementAndRedTeam`) + `scripts/demo_sandbox.sh` on Linux & macOS. |
| **Experimental** (`std/tls`, `std/crypto`, `std/ml`, `packages/llm`, `packages/nn`, `packages/rl`, `aionc sim`, `port-eval`, `emit-mlir`/`emit-metal`/`emit-cuda`/`emit-ssa`, `--target=metal`, `@kernel`, `Tensor[...]`, `GPU`) | **No stability or security-audit guarantee.** May change or move out of the compiler repository at any time. | Tested on best-effort basis; never marketed as production-ready. |

---

## 2. Proof Certificate, Lockfile & Prover Compatibility

- `.cert.json` files bind `file_hash`, `deps`, `obligations`, `trust_summary`, `prover_info`, and `cert_hash` (`SHA-256`).
- `aion.lock` (`lock_version: 1`) pins every `require <module> <ref> [url]` dependency in `aion.mod` to its exact 40-char Git commit SHA, deterministic source tree hash (`tree_hash`), and per-package `source_hash` + `cert_hash`. Cache or lockfile tampering fails closed with `E309_LOCK_MISMATCH` across `aionc mod verify`, `check`, `build`, `run`, and `test`.
- Upgrading `aionc` may strengthen the prover (discharging previously `"unknown"` obligations), which changes `obligations` and requires regenerating cached `.aion/certs/` certificates via `aionc clean` + `aionc check`.
- `nopanic` used to be a note that only `--viper` looked at. It is now proven or refused (`E314_NOPANIC_UNPROVEN`). To migrate, add the guard or `requires` that the message names, mark the functions it calls `nopanic`, use `--viper`, or remove the word. Certificates of packages that use `nopanic` must be made again.
- `decreases` used to be ignored without `--viper`. One that is certainly false is now refused (`E315_DECREASES_FALSE`): correct or remove it. One that is not proven gives a warning.
- Certificates now have `fully_proven`, the `claim` of each obligation, and more lists in `trust_summary`. All certificates must be made again (`aionc clean`, then `aionc check`), and signed ones signed again. `status` means what it did.
- A `preserves` was tested by nothing without `--viper`, and the certificate did not say so. The function that states it is now `tier2_pending`, so importing its package fails (`E305_CERT_UNPROVEN`) until `--viper` proves it.
- A `requires` that the built-in prover cannot read at a call, such as one on floats, is now listed in `unproven_calls`, and the caller is no longer in `proven_fns`. Imports still accept it, because it is tested at run time.
- A `requires` about whole numbers at the very edge of the type was left out of the certificate when the built-in prover could not settle it. Example: `x < 9223372036854775807`, called with `n - 1` after `if n > 0`. It is now listed as `unknown`, so the package is `partial` and its import fails (`E305_CERT_UNPROVEN`). To migrate, give `n` an upper limit, test the argument itself (`if k < 9223372036854775807`), or use `--viper`.
- The body of an inline function (`func(y i64) i64 { … }`) used to be skipped. It is now judged like a named function, with nothing known about its parameters.
  - An unproven `proof_assert` (`E301_CONTRACT_VIOLATION`) or loop `invariant` (`E308_INVARIANT_UNPROVEN`) and a false `decreases` (`E315_DECREASES_FALSE`) in it are refused. To migrate, add a guard, or write `assert` to test it at run time.
  - Any other promise that is not proven counts against the named function around it, so a package can become `partial`.
  - `--viper` also asks for the `requires` of an inline function where it is called by name.
- `trust_summary` has a new list, `hidden_promises`: promises of functions used as values, and of interface methods, that nobody proved. `status` does not count them, so imports still accept the package, but `fully_proven` is false and the function is no longer in `proven_fns`.
- A `proof_assert` in a `ghost` block, and the `requires` of what such a block calls, are now listed as `tier2_pending`. Nothing looked at them without `--viper`, and the certificate did not say so.
- A generic function that is used is listed only once for each type it is used with. One that is not used is never judged, and is in `runtime_checked_fns`.
- `check --viper` now records which built-in proofs Viper confirmed (`confirmed_by` in an obligation) and which it did not (`trust_summary.unconfirmed`). Certificates made with `--viper` must be made again, and signed ones signed again. Nothing is accepted or refused that was not before; a failure under `--viper` at a promise the built-in prover proved now says that the two provers disagree.
- Upgrading `aionc` will **never** turn a sound runtime-checked `"unknown"` obligation into an unsound `"proven"` claim. Every release validates proof-guided check elision via differential testing (`src/prover_diff_test.go`).

---

## 3. Platform Support Tiers

| Tier | Platforms | Status & Guarantees |
| :--- | :--- | :--- |
| **Tier 1 (Full CI Verified)** | **Linux `x86_64`** (`ubuntu-latest`), **macOS `arm64`** (`macos-latest`) | Every commit runs full `go test` (with Z3), 42-case conformance suite, OS kernel sandbox red-team (`seccomp-bpf`+Landlock / Seatbelt), 48/48 stdlib suites, 41/41 examples, and `ASan`+`UBSan`. |
| **Tier 2 (Release Artifacts & Build-Checked)** | **Linux `arm64`**, **macOS `x86_64`**, **Windows `amd64`** | Prebuilt `aionc` release binaries published on versioned tags; Windows `aionc.exe` build & pure compiler unit tests verified in CI. *(Note: OS-level sandbox confinement on Windows is not yet implemented — `aionc sandbox` on Windows runs compile-time & runtime checks only.)* |

---

## 4. Release & Deprecation Process

- Releases use pre-`v1.0` tags (`v0.1.x`) published via `.github/workflows/release.yml` with `SHA256SUMS.txt`.
- The older spellings (`fn`, `->`, `let`, `while`, `borrow`, `sink`, `@pure`) are accepted today. They may be removed, with a migration note.
