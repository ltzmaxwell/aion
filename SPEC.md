# Aion Language Spec v0.7 (Working Draft)

- **File extension:** `.ao`
- **Compiler binary:** `aionc`
- **Quick Start & Interactive Guide:** [docs/GUIDE.md](docs/GUIDE.md) (or `make playground` -> `http://127.0.0.1:8080/`)

Aion is a native, zero-GC, capability-isolated, gradually-verified systems language combining:
- Go-familiar flat syntax with mandatory top-level signatures (`:=` immutable, `var` mutable)
- Explicit mutation boundaries (`borrow` default, exclusive `mut`, `move`, cross-package `mut`, zero-copy `with [mut]` projections, non-escaping `scoped func`)
- Explicit side-effect boundaries via non-forgeable capability tickets (`OS`, `IO`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`) and determinism by default
- Zero-GC memory safety without `'a` lifetime annotations (Perceus RC + CoW `[]T`/`Map[K,V]` + `Ref[T]` runtime exclusivity + lexical `region` arenas)
- Checked trapping integer arithmetic (`i8..u64`, `wrap_add`/`wrap_sub`/`wrap_mul`) and exact IEEE-754 `f64`
- First-class inline contracts (`requires` / `ensures` / `invariant` / `proof_assert`) backed by `aion-lia-smt-v2` + SMT-LIB2/Z3 and hash-pinned `.cert.json` certificates
- Pure-library stdlib (`std/{strings,strconv,fmt,sort,bigint,hex,base64,time,binary,crypto,encoding,http,avl,ml}`) — zero ML-DSL syntax in the core compiler

## 1. Core Axioms

| Pillar | Mechanism | Compile-Time / Runtime Guarantee |
| :--- | :--- | :--- |
| Flat Syntax | Go-like types (`i8..u64`, `f32`, `f64`, `bool`, `str`, `[]T`, `Map[K,V]`, `struct`, `enum`, `interface`, `Ref[T]`), no macros | Local reasoning in 1 file for humans & AI agents |
| Memory (Zero GC) | Perceus RC (non-atomic when single-threaded) + CoW `[]T`/`Map` + `Ref[T]` exclusivity + `region` arenas | No `'a` lifetimes, no GC pauses, `aion_live_allocs == 0` verified on exit |
| Mutation Boundaries | Default read-only `borrow`, exclusive `mut` (`E102`), `move` (`E101`), cross-pkg `mut` (`E104`), `with [mut]`, `scoped func` (`E105`) | Reading a signature tells you everything a function can mutate |
| Side-Effect Boundaries | Capability tickets rooted in `main(os OS)` + `--strict-caps` / `aion.mod` `caps strict` (`E107`), kernel `openat(O_NOFOLLOW)` `Dir`, `@pure` (`E106`) | No ambient I/O or FFI exfiltration; deterministic & replayable by default |
| Safe Numerics | Trapping overflow & div/mod-by-0 (`+`, `-`, `*`, `/`, `%`, unary `-`), explicit `wrap_*`, exact IEEE-754 `f64` | Every `QF_LIA` proof over Z is sound on real hardware |
| Gradual Proofs | Inline `requires`, `ensures`, `invariant`, `proof_assert` -> `aion-lia-smt-v2` + `emit-smt`/Z3 + `.cert.json` | Sound counterexamples (`E301`/`E302`/`E308`) + honest `trust_summary` & `prover_info` |
| Backends & Interop | C11 (`clang -O2`), `emit-gno` (`gnoprove` bridge), `emit-smt` (SMT-LIB2), `extern "C"` (refused under `--strict-caps`) | Direct native speed (~2.5 ns/C FFI call) and Gno verification export |

## 2. Diagnostic Contract (Tool-First)

All compiler and prover failures emit machine-readable JSON when `--json` is passed:
```json
{
  "error_code": "E302_POSTCONDITION_UNPROVEN",
  "file": "vault.ao",
  "span": { "line": 7, "col": 5, "end_col": 44 },
  "message": "postcondition unproven in \"buggy_transfer\"",
  "counterexample": { "from": 1, "to": 0, "amt": 1 },
  "suggested_edit": "strengthen requires or fix the return expression"
}
```
