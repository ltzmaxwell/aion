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
   - `@pure` functions statically reject all ambient side effects (`E106_IMPURE_EFFECT`).

2. **Mutable Value Semantics & Explicit State Boundaries (No `'a` Lifetimes)**
   - Parameters default to **read-only `borrow`**; mutation requires explicit `mut`; ownership transfer requires explicit `move`; callbacks that must not escape use stack-allocated `scoped func`.
   - Borrows **cannot escape a call or be stored in structs**, eliminating `'a` lifetime annotations and keeping values directly tractable for the SMT prover.
   - **Scoped projections (`with [mut] v := target { ... }`):** lend a direct non-escaping view into a container element or field for the lexical scope of a block, locking the owner statically (`E102_MUT_ALIAS`) and refusing closure escape (`E105_SCOPED_ESCAPE`).
   - **Exclusivity everywhere:** plain values enforce single-writer exclusivity statically (`E102_MUT_ALIAS`); heap-shared `Ref[T]` values enforce single-writer / multi-reader exclusivity at runtime (`borrow_state` in `AionRcHeader`).
   - Cross-package mutation must be explicit at the call site (`mut` boundary law). Reading a function's signature must tell you everything it can mutate.

3. **Deterministic Zero-GC Native Memory Model & Checked Arithmetic**
   - **Perceus Reference Counting + Copy-on-Write (`[]T`, `Map[K, V]`):** deterministic teardown, zero stop-the-world GC pauses, non-atomic RC for single-threaded programs (atomic automatically when concurrency primitives are reachable), and Copy-on-Write detach on shared containers (`rc == 1` mutates in place; `rc > 1` clones on write so slices and maps preserve value semantics).
   - **Checked trapping integer arithmetic (`+`, `-`, `*`, unary `-`, `/`, `%`):** signed/unsigned overflow, division/modulo by zero, and `INT_MIN / -1` trap cleanly at runtime (never silent wraparound or C UB, and never silent `10 / 0 == 0` on ARM64). Every `QF_LIA` proof over $\mathbb{Z}$ is therefore **sound** with respect to machine execution. Explicit wrapping ops (`wrap_add`, `wrap_sub`, `wrap_mul`) exist for hashing/crypto.
   - **Lexical `region` Arenas** and **Direct Native C ABI (`extern "C"`)** with an explicit `unsafe` trust boundary. MLIR/Metal/Ascend remain compiler backends alongside C11 and `emit-gno`, not core syntax clutter.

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

4. **Gradual Real Verification (No False `"proven"`, Ever)**
   - Specifications (`requires`, `ensures`, `invariant`, `proof_assert`) start runtime-checked and strengthen step-by-step to statically proven, living directly on **actual production functions** — never decoupled `i64`-flag wrapper "theorems."
   - Type system and verifier share the **exact same semantic model** (`bool`, `struct` fields, fixed-width bit-width bounds, constant bitmask bounds, div-by-zero checks).
   - **Two-tier verifier with explicit tier reporting:** every obligation and certificate records whether it was discharged by `builtin` (`aion-lia-smt-v2`) or `z3`, and reports `"z3_available": false` explicitly when Z3 is missing.
   - **Hash-pinned Proof-Carrying Modules:** `aion.mod` + `.aion/certs/` bind source hashes, dependency hashes, and discharged obligations across package boundaries.

5. **Radical Honesty & Tool-First Diagnostics**
   - Every error emits structured `--json` diagnostics (`error_code`, `span`, sound `counterexample`, `suggested_edit`) designed for both humans and AI coding agents.
   - Every certificate reports `trust_summary` (`proven_fns`, `runtime_checked_fns`, `unsafe_fns`) and `prover_info` (`z3_available`, per-tier counts). Documentation and version numbers stay grounded in live measurements (`v1.0.0` remains reserved until stabilized).

---

## 3. Target Compiler Pipeline

```text
Aion Source (.ao) + aion.mod
  ├── 1. Parser & Typed HIR        (fixed-width ints, f32/f64, bool, generics, ADTs, interfaces)
  ├── 2. Ownership & Boundaries    (default borrow, explicit mut/move, scoped non-escape, cross-pkg mut)
  ├── 3. Two-Tier Verifier         (fast built-in LIA/interval + SMT-LIB2 -> Z3/CVC5 + SHA-256 dep-certs)
  └── 4. Typed SSA Mid-Level IR
         ├── C11 Backend           (portable native codegen via clang -O2, fast bootstrap, direct C ABI)
         ├── MLIR / LLVM Backend   (native LLVM optimization + optional GPU/NPU lowering)
         └── emit-gno Backend      (Gno / gnoprove bridge)
```

---

## 4. Validation Benchmark: Pure-Aion `gnovm` + `tm2` + `aion.land`

Building real, complex deterministic systems in Aion — starting with 1:1 `packages/gnovm` (`master` + `#6344` + `#6495` + `#6580`), `packages/tm2` (BFT2 consensus + WAL + Merkle IAVL), and `packages/aionland` — is Aion's **reality test**:
- Every missing language feature, prover weakness, or performance bottleneck exposed by real GnoVM/TM2 workloads is fixed in Aion itself rather than worked around.
- **Current honest stage (`v0.7.x`):** Native zero-GC Go → C11 compiler (`aionc`) with `aion-lia-smt-v2` + SMT-LIB2/Z3 backend, fixed-width `i8..u64` & IEEE-754 `f64`, single-threaded non-atomic Perceus RC (`5.18x` speedup), `aion.mod` + `aionc test`, `Ref[T]` runtime exclusivity, CoW slices/maps, scoped `with` projections, `226/226` `#6495`+`#6580` GnoVM interrealm parity, and `1,354/2,284` (`59.3%`) vendored upstream corpus Clean (see [CONFORMANCE.md](CONFORMANCE.md) and [BENCHMARKS.md](BENCHMARKS.md)).
- **Immediate engineering priorities to fulfill this charter:**
  1. Upgrade the verifier to real **SMT-LIB2/Z3** over native `bool`/`struct`/bitvector/state semantics and move proofs onto real runtime functions (retiring toy `i64` wrappers).
  2. Complete the core native type system (`i8..u64`, `f64`, overflow checks, true generics) and non-atomic-by-default Perceus RC with borrow elision.
  3. Complete `aion.mod` + `aionc test`, core `std/*` packages, and drive `packages/gnovm` to full upstream parity (`v0.7.0` → `v0.8.0`).
