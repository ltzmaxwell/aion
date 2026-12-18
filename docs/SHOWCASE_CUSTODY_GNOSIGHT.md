# Showcase C: Multi-Package Custody Vault + Ed25519 Proof Supply Chain + GnoSight Bridge

This showcase demonstrates Aion's end-to-end **verified supply chain**: taking a financial custody system (4 verified domain packages `ledger`, `audit`, `policy`, `vault` orchestrated by a `--strict-caps` `gateway`) plus the `clearing` engine from Showcase A, blocking 6 static/formal red-team attacks before execution, proving 157 obligations across those 5 domain packages (`39 + 12 + 19 + 12 + 75`) with zero-Docker native Viper Silicon, signing cryptographic Ed25519 proof certificates, eliding proven runtime checks (`--viper-opt`), and exporting **Radical-Honesty** `aion/cert/v1` proof bundles wire-compatible with [**GnoSight**](https://github.com/ltzmaxwell/gnosight).

---

## Run It Yourself

```bash
# Full run (auto-detects native zero-Docker Viper Silicon if installed via `aionc viper-setup`):
make showcase-custody

# Zero-JVM fast run (~7s, Tier-1 LIA SMT + fail-closed supply chain + GnoSight export):
bash scripts/showcase_custody.sh --fast

# Keep the exported GnoSight `aion/cert/v1` JSON bundles in a directory:
bash scripts/showcase_custody.sh --out-dir /tmp/aion-gnosight-bundles
```

> To enable full Tier-2 Viper Silicon verification (zero Docker required, only JDK 11+):
> ```bash
> ./bin/aionc viper-setup --download
> ./bin/aionc viper-doctor
> ```

---

## Stage 1 — 6 Red-Team Attacks Blocked Statically

Every attack in `case-studies/custody-vault/v1_attacks/` is rejected at compile/verification time — before any native code is generated or executed (measured on Apple Silicon `Darwin arm64`):

| # | Attack | Layer | Diagnostic Code | Measured Time |
|---|---|---|---|---:|
| 1 | Ghost variable branching runtime control flow | Tier-1 Static | `E306_GHOST_INTERFERENCE` | ~4 ms |
| 2 | Exfiltrating `@secret` / `Secret<T>` into `IO.println` | Tier-1 Static (`--strict-caps`) | `E109_SECRET_FLOW_LEAK` | ~4 ms |
| 3 | `SkimPolicy` secretly violating `TransferPolicy` fee cap | Tier-2 Viper (Liskov) | `E311_VIPER_FAILED` | ~1.0 s |
| 4 | Concurrent reserve overdraft breaking `Mutex` lock invariant | Tier-2 Viper (Concurrency) | `E311_VIPER_FAILED` | ~1.0 s |
| 5 | Injecting poisoned order breaking `Chan` protocol invariant | Tier-2 Viper (Concurrency) | `E311_VIPER_FAILED` | ~0.9 s |
| 6 | Hidden mint breaking `seq_sum` global conservation ghost lemma | Tier-2 Viper (Ghost/Lemma) | `E311_VIPER_FAILED` | ~1.2 s |

---

## Stage 2 & 3 — Cryptographic Proof Supply Chain & Proof-Guided Elision

1. **Zero-Leak Multi-Package Tests:** `aionc test --strict-caps` runs all four `custody-vault` packages (`ledger`, `audit`, `policy`, `vault`) with deterministic Perceus reference counting (`0 leaks`).
2. **Prove Once, Verify Offline Everywhere:**
   - CI / maintainers prove each package with `aionc check --strict-caps --viper --emit-cert <pkg>.cert.json --sign-cert org.key <pkg>`.
   - Downstream consumers verify SHA-256 source integrity + Ed25519 signatures **completely offline (zero JVM, zero Z3)** in **6–35 ms** via `aionc verify-cert --viper --offline --pubkey org.pub`.
3. **Fail-Closed Linking:**
   - Without Tier-2 `proven` certificates (e.g., under `--fast` Tier-1 only), building `gateway/main.ao` **fails closed** with `E305_CERT_UNPROVEN: certificate of "audit" has status "partial"`.
   - With verified dependency certificates, `aionc build --strict-caps --viper --viper-opt --report-elided` safely elides **63 proven runtime checks** (`bounds=26/34 overflow=17/23 divmod=2/3 invariants=12/12 struct_rules=6/6`) and executes:
     ```text
     CUSTODY_VAULT_OK settled=3 conserved=1 supply=220000 funded=4 reserve=499140 head_seq=3 head_amt=4950 fees=140 sig_len=128 fp_len=64 tag=421
     ```
4. **Tamper & Rogue-Key Rejection:** Mutating a single certificate field triggers `E304_CERT_INVALID`; passing an untrusted Ed25519 public key triggers `E306_CERT_SIGNATURE_INVALID`.

---

## Stage 4 — GnoSight (`aion/cert/v1`) Export & Radical Honesty

`aionc cert export-gnosight` validates an Aion `.cert.json` (fail-closed on hash mismatch or invalid Ed25519 signature) and converts it to the `aion/cert/v1` schema mirroring `ltzmaxwell/gnosight`'s `store.GnoproveCert` structure (`package`, `prover`, `backend`, `backends`, `result.{verdict,proved,assumed,notCovered,premises,invariants,requires,refused,vacuity}`, and `attestation`).

### CLI Usage

```bash
./bin/aionc cert export-gnosight \
  --pkg-path gno.land/r/ltzmaxwell/custody/ledger \
  --scope package \
  --pubkey org.pub \
  -o ledger.gnosight.json \
  ledger.cert.json
```

### Radical Honesty Verdict Rule

An exported bundle receives `PROVED` **if and only if**:
- `scope == "package"` (excerpts are **always** downgraded to `PARTIAL`),
- `cert.Status == "proven"`, `cert.FullyProven` is true and the cert has a `trust_summary`,
- `notCovered` is empty: no `runtime_checked` function (`main` included), unproven call, hidden promise,
  `unconfirmed` claim, function `not_shown_to_end`, Viper `not_checked` or unverified function, Lean
  manifest not checked by Lean, dropped function, or Tier-2 run without overflow/vacuity/strict-AI checks,
- `assumed` is empty (no `extern "C"` FFI function, no `trusted_nopanic` extern),
- `refused` is empty and no Tier-2 prover failed.

An unsigned cert is refused unless `--allow-unsigned` is given; the bundle is then marked `"unsigned": true`.
`prover.args` never claims `--strict-caps`, which the cert does not record.

Measured comparison across all 5 packages (`Darwin arm64`):

| Package | Mode | Scope | Verdict | Proved | NotCovered | Vacuity | Ed25519 |
|---|---|---|---:|---:|---:|---|---|
| `gno.land/r/ltzmaxwell/custody/ledger` | Tier-2 Viper | `package` | **`PROVED`** | 39 | 0 | `PASS/PASS` | VERIFIED |
| `gno.land/r/ltzmaxwell/custody/audit` | Tier-2 Viper | `package` | **`PARTIAL`** | 12 | 1 | `PASS/PASS` | VERIFIED |
| `gno.land/r/ltzmaxwell/custody/policy` | Tier-2 Viper | `package` | **`PARTIAL`** | 19 | 4 | `PASS/PASS` | VERIFIED |
| `gno.land/r/ltzmaxwell/custody/vault` | Tier-2 Viper | `package` | **`PARTIAL`** | 12 | 4 | `PASS/PASS` | VERIFIED |
| `gno.land/r/ltzmaxwell/clearing` | Tier-2 Viper | `package` | **`PROVED`** | 75 | 0 | `PASS/PASS` | VERIFIED |
| `gno.land/r/ltzmaxwell/clearing` | Tier-2 Viper | **`excerpt`** | **`PARTIAL`** | 75 | 0 | `PASS/PASS` | VERIFIED |
| *All 5 packages combined* | Tier-1 (`--fast`) | `package` | **`PARTIAL`** | 91 | 43 | `not-run/not-run` | VERIFIED |

Under Viper, `audit` stays `PARTIAL` for one struct invariant only the built-in prover confirmed
(`unconfirmed`), and `policy`/`vault` for functions not shown to end (calls through function values,
mutex waits and channel operations): what is proven about them holds when they return.

Notice how Tier-1 mode refuses to inflate verdicts: `clearing` stays `PARTIAL` because helper `lcg_next` is contractless (`runtime_checked:lcg_next`), and `ledger`/`audit`/`policy`/`vault` stay `PARTIAL` until Tier-2 Viper Silicon discharges their ghost lemmas, interface refinement, and concurrency invariants.

---

## Honest Scope & Boundaries

- **What this proves:** Absence of integer overflow, out-of-bounds access, secret information flow into capability sinks, ghost-to-runtime interference, Liskov subtyping violations, `Mutex`/`Chan` invariant breaks, and supply-conservation violations within the verified packages — bound to exact SHA-256 source hashes and Ed25519 signatures.
- **What this does *not* prove:** Soundness of the underlying Viper/Z3 solver, C compiler backend, or host OS kernel; business-logic bugs outside written `requires`/`ensures`/invariants; or unverified packages linked via `extern "C"` (which are always surfaced in `result.assumed` and force `PARTIAL`).
- **Companion repositories:**
  - Proof registry & visual auditor: [`ltzmaxwell/gnosight`](https://github.com/ltzmaxwell/gnosight)
  - Full custody vault deep dive: [docs/CASE_STUDY_CUSTODY_VAULT.md](CASE_STUDY_CUSTODY_VAULT.md)
  - Showcase A (Clearing Engine + Go/Rust benchmark): [docs/SHOWCASE.md](SHOWCASE.md)
  - Showcase B (Zero-Docker MCP Sandbox + Threat Model): [docs/SANDBOX.md](SANDBOX.md) · [docs/SECURITY_THREAT_MODEL.md](SECURITY_THREAT_MODEL.md)
