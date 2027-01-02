# Aion Design Charter (`DESIGN.md`)

> **One-Sentence Thesis:**
> Aion is a native, zero-GC systems language where a function's signature — and the compiler — enforce what it can touch (capability tickets + `mut` boundaries), what it promises (gradual SMT-backed contracts), and deterministic execution by default, built so humans can audit signatures while humans and AI agents write the bodies.

---

## 1. Why Aion Exists (The Design Gap)

| Language | Strength | Unresolved Trade-Off |
| :--- | :--- | :--- |
| **Go / Gno** | Simple syntax, fast compile, readable | GC pauses, weak mutation/state boundaries, no compile-time proofs |
| **Rust** | Zero-GC, memory & data-race safe | High `'a` lifetime friction on graphs/VMs/callbacks; verification is bolted on externally |
| **Zig / C** | Zero-GC, direct native & C ABI control | No memory safety, no ownership/state-boundary enforcement, no built-in proofs |
| **Verus / Dafny / Lean** | Strong formal verification | Heavy proof workflow separated from everyday systems engineering |

**Aion's target niche:** sit cleanly in the middle — **native zero-GC systems performance + Go-like simplicity + explicit mutation/trust boundaries + built-in modular verification** — so that when humans or AI agents write large systems (VMs, consensus engines, ledgers, servers), the compiler enforces memory, mutation, and specification invariants while humans audit the small, readable specs and boundaries.

---

## 2. Five Non-Negotiable Design Pillars

1. **Capability Tickets for Side Effects & Determinism by Default**
   - A function can reach files (`Dir`), network (`Net`), wall clock (`Clock`), randomness (`Rand`), threads (`Spawn`), or console I/O (`IO`) **only through an explicit non-forgeable capability ticket passed in its signature** (rooted in `main(os OS)`).
   - No ticket = statically refused (`E107_CAPABILITY_MISSING`). This extends Aion's explicit state boundaries from `mut` to all side effects, prevents supply-chain exfiltration, and lets reviewers audit signatures instead of reading every line.
   - **Determinism by default:** any function without `Clock`, `Rand`, or `Spawn` tickets produces the exact same output for the exact same input (backed by sorted deterministic `Map` order and exact IEEE-754 floats without `-ffast-math`). Seeded randomness (`os.rand_seeded(seed)`) makes runs replayable bit-for-bit.
   - `pure` functions statically reject all ambient side effects (`E106_IMPURE_EFFECT`).

2. **Mutable Value Semantics & Explicit State Boundaries (No `'a` Lifetimes)**
   - Parameters default to **read-only borrow** (no keyword needed); mutation requires explicit `mut`; ownership transfer requires explicit `move`; callbacks that must not escape use stack-allocated `scoped func`.
   - Borrows **cannot escape a call or be stored in structs**, eliminating `'a` lifetime annotations and keeping values directly tractable for the SMT prover.
   - **Scoped projections (`with [mut] v := target { ... }`):** lend a direct non-escaping view into a container element or field for the lexical scope of a block, locking the owner statically (`E102_MUT_ALIAS`) and refusing closure escape (`E105_SCOPED_ESCAPE`).
   - **Exclusivity everywhere:** plain values enforce single-writer exclusivity statically (`E102_MUT_ALIAS`); heap-shared `Ref[T]` values enforce single-writer / multi-reader exclusivity at runtime (`borrow_state` in `AionRcHeader`).
   - Cross-package mutation must be explicit at the call site (`mut` boundary law). Reading a function's signature must tell you everything it can mutate.

3. **Deterministic Zero-GC Native Memory Model & Checked Arithmetic**
   - **Perceus Reference Counting + Copy-on-Write (`[]T`, `Map[K, V]`):** deterministic teardown, zero stop-the-world GC pauses, non-atomic RC for single-threaded programs (atomic automatically when concurrency primitives are reachable), and Copy-on-Write detach on shared containers (`rc == 1` mutates in place; `rc > 1` clones on write so slices and maps preserve value semantics).
   - **Checked trapping integer arithmetic (`+`, `-`, `*`, unary `-`, `/`, `%`):** signed/unsigned overflow, division/modulo by zero, and `INT_MIN / -1` trap cleanly at runtime (never silent wraparound or C UB, and never silent `10 / 0 == 0` on ARM64). Every `QF_LIA` proof over $\mathbb{Z}$ is therefore **sound** with respect to machine execution. Explicit wrapping ops (`wrap_add`, `wrap_sub`, `wrap_mul`) exist for hashing/crypto.
   - **Lexical `region` Arenas** and **Direct Native C ABI (`extern "C"`)** with an explicit `unsafe` trust boundary. C11 is the core native backend; MLIR/Metal/CUDA/Ascend lowering remains **experimental** rather than core language surface.

### Design Comparison

| Property | Rust | Swift | Go | Aion |
| :--- | :--- | :--- | :--- | :--- |
| Side effects / supply-chain | ambient | ambient | ambient | explicit capability tickets (`Dir`, `Net`, `Clock`, `Rand`, `Spawn`) |
| Determinism by default | no | no | no (random map) | yes (sorted `Map`, exact floats, `Clock`/`Rand`/`Spawn` gated) |
| Value mutation in place | `&mut T` | `inout` | `*T` pointer | `mut` (non-escaping) |
| Lifetime annotations | `'a` (borrows can escape) | none | none (GC) | none (borrows die at call/block end) |
| Shared heap object | `Rc<RefCell<T>>` (runtime check) | `class` (ARC + exclusivity) | GC pointer | `Ref[T]` (Perceus RC + runtime exclusivity) |
| Large containers (`[]T`, `Map`) | owned `Vec`/`HashMap` | CoW value semantics | aliased reference | CoW value semantics (`aion_rc_is_unique`) |
| Scoped in-place view | `&'a mut` / iterators | `_read`/`_modify` | pointer/index | `with [mut] v := target { ... }` |
| Integer overflow / div-by-0 | trap (debug) / wrap (release) | trap | wrap / panic | trap by default (sound for $\mathbb{Z}$ proofs) |
| Built-in modular proofs | external (Verus/Kani) | none | none | `requires`/`ensures`/`invariant` + SMT-LIB2 |

4. **Gradual Real Verification (Goal: Sound `"proven"` Certificates)**
   - Specifications (`requires`, `ensures`, `invariant`, `proof_assert`) start runtime-checked and strengthen step-by-step to statically proven, living directly on **actual production functions** — never decoupled `i64`-flag wrapper "theorems." Prover soundness is actively hardened with regression and differential testing; until verified at scale, unproven or unhardened obligations remain guarded at runtime.
   - Type system and verifier share the **exact same semantic model** (`bool`, `struct` fields, fixed-width bit-width bounds, constant bitmask bounds, div-by-zero checks).
   - **Two-tier verifier with explicit tier reporting:** every obligation and certificate records whether it was discharged by `builtin` (`aion-lia-smt-v2`) or `z3`, and reports `"z3_available": false` explicitly when Z3 is missing.
   - **Hash-pinned Proof-Carrying Modules:** `aion.mod` + `.aion/certs/` bind source hashes, dependency hashes, and discharged obligations across package boundaries.

5. **Radical Honesty & Tool-First Diagnostics**
   - Every error emits structured `--json` diagnostics (`error_code`, `span`, sound `counterexample`, `suggested_edit`) designed for both humans and AI coding agents.
   - Every certificate reports `trust_summary` (`proven_fns`, `runtime_checked_fns`, `unsafe_fns`, and which functions always end), `fully_proven`, and `prover_info` (`z3_available`, per-tier counts). Documentation and version numbers stay grounded in live measurements (`v1.0.0` remains reserved until stabilized).

---

## 3. Compiler Pipeline

```text
Aion Source (.ao) + aion.mod
  ├── 1. Parser & Typed HIR        (fixed-width ints, f32/f64, bool, generics, ADTs, interfaces)
  ├── 2. Ownership & Boundaries    (default borrow, explicit mut/move, scoped non-escape, cross-pkg mut)
  ├── 3. Two-Tier Verifier         (fast built-in LIA/interval + SMT-LIB2 -> Z3 + SHA-256 dep-certs)
  └── 4. Backends
         ├── C11 Backend [Core]    (portable native codegen via cc -O2 -std=c11, direct C ABI, proof-opt)
         ├── emit-gno [Core]       (Gno / gnoprove bridge)
         └── SSA -> MLIR / Metal / CUDA [Experimental]  (accelerator research lowering)
```

---

## 4. Core Surface & Validation

Aion enforces a strict separation between its **Core** ([`SPEC.md`](SPEC.md)) and **Experimental** components:

- **Core:** Language syntax & semantics (`SPEC.md` §1–§8), Perceus RC + `mut`/CoW/`with [mut]`/`Ref[T]`/`region`, checked trapping arithmetic + `wrap_*`, capability tickets (`OS`/`IO`/`Dir`/`Net`/`Clock`/`Rand`/`Spawn`/`Exec`), inline contracts + `.cert.json` + default proof-guided check elision (tested by comparing random programs, see `docs/PROOF_OPT.md`), C11 backend, `aionc sandbox`/`mcp-sandbox` *(pre-audit)*, and core pure-Aion stdlib packages.
- **Explicitly Experimental (unaudited):** `std/tls`, `std/crypto`, GPU/MLIR/CUDA/Metal backends (`--target=metal`, `emit-mlir`, `emit-metal`, `emit-cuda`, `emit-ssa`, `@kernel`, `Tensor[...]`, `GPU` ticket), `packages/llm` / `packages/nn` / `packages/rl` / `std/ml`, and `aionc sim`.

Building real, complex deterministic systems in Aion — including the standalone [`aion.land`](https://github.com/ltzmaxwell/aion.land) blockchain stack (`GnoVM` + `Tendermint2` BFT2 + `gnoland`/`gnoweb`, maintained in its own GNGL/Apache-2.0 repository), the pure-Aion HTTP server (`apps/aion-http`), and the experimental ML/LLM packages (`packages/nn`, `packages/llm`) — keeps the core honest:
- Every missing core guarantee, prover soundness bug, or memory-safety issue exposed by real workloads is fixed in the compiler rather than worked around.
- **Current honest stage (`v0.1.x-dev`):** Native zero-GC Go → C11 compiler (`aionc`) with `aion-lia-smt-v2` + SMT-LIB2/Z3 backend, proof-guided check elision on by default (`--no-proof-opt` to disable), OS-confined `aionc sandbox`/`mcp-sandbox` (macOS Seatbelt; Linux Landlock + `seccomp-bpf`; pre-audit), `SPEC.md` conformance suite, and 60 stdlib packages (all 60 with `*_test.ao` suites verified for `0` Perceus RC leaks under normal and ASan+UBSan CI on Linux and macOS; 59 of 60 whole-package Viper Silicon verified — every non-aborting stdlib package, with `std/testing`'s 14 non-aborting `TestCtx`/`Bench`/`ForAll` functions verified separately; see [BENCHMARKS.md](BENCHMARKS.md)).
