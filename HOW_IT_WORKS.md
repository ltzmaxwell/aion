# How Aion Works (Architecture & Code Walkthrough)

Aion (`aionc`) is a **zero-dependency Go compiler** (`~3,500` LOC in [`src/`](src/)) that compiles `.ao` source code through static borrow checking, symbolic tensor shape checking, and inline contract proving into **five working backends** — from native Clang/LLVM binaries and Apple Silicon Metal GPU kernels to MLIR, Huawei Ascend NPU (`BiShengIR` HIVM), and `gnoprove` `.gno`.

---

## 1. Compiler Pipeline Overview

```mermaid
flowchart LR
    SRC[".ao Source / Package Dir"] --> LEX["Lexer + Parser<br/>src/lexer.go · src/parser.go"]
    LEX --> PKG["Package Loader &<br/>Dep Cert Verifier<br/>src/pkg.go · src/cert.go"]
    PKG --> CHK["Borrow, Alias, Shape &<br/>DType Checker<br/>src/checker.go"]
    CHK --> PRV["Tier-1 Inline Prover<br/>(Box + Relational +<br/>Loop Invariants)<br/>src/prover.go"]

    PRV --> CERT["SHA-256 Proof Cert<br/>--emit-cert / verify-cert"]
    PRV --> B1["1. Native C11 + Clang -O2<br/>Perceus RC · AD Tape · BLAS<br/>src/codegen_c.go"]
    PRV --> B2["2. Apple Metal GPU<br/>MSL + ObjC GPU Runtime<br/>src/codegen_metal.go<br/>src/metal_runtime.go"]
    PRV --> B3["3. MLIR<br/>linalg.generic / scf<br/>src/codegen_mlir.go"]
    PRV --> B4["4. Huawei Ascend NPU<br/>BiShengIR HIVM gm/ub<br/>src/codegen_ascend.go"]
    PRV --> B5["5. Gno / gnoprove<br/>Tier-2 Viper + Z3<br/>src/codegen_gno.go"]
```

---

## 2. The 5 Backends Aion Has Today

| # | Backend | CLI Command | Output / Runtime | Source |
| :-: | :--- | :--- | :--- | :--- |
| **1** | **Native CPU (C11 → Clang `-O2`)** | `aionc build [-o bin] [--blas]` | Standalone native binary with Perceus RC (`0`-leak exit check), lexical `region` arenas, reverse-mode AD Wengert tape, `extern "C"` FFI (`~2.4 ns/call`), Accelerate BLAS, bf16 & `.safetensors` | [src/codegen_c.go](src/codegen_c.go) |
| **2** | **Apple Silicon Metal GPU** | `aionc emit-metal`<br>`aionc build --target=metal` | Emits Metal Shading Language (MSL) with `threadgroup` staging & tree-sum reductions; `--target=metal` embeds MSL + GPU SGEMM into an Objective-C Metal runtime that executes on real Apple Silicon GPU (with clean CPU fallback) | [src/codegen_metal.go](src/codegen_metal.go), [src/metal_runtime.go](src/metal_runtime.go) |
| **3** | **MLIR (`linalg.generic` + `scf`)** | `aionc emit-mlir` | Structured MLIR `linalg.generic` (parallel/reduction + `#gpu.address_space<workgroup>` tiles + strided contraction raising) + imperative `scf.while`/`memref` fallback for downstream `mlir-opt` → LLVM/NVVM/CUDA | [src/codegen_mlir.go](src/codegen_mlir.go), [src/codegen_mlir_contract.go](src/codegen_mlir_contract.go) |
| **4** | **Huawei Ascend NPU (`BiShengIR`)** | `aionc emit-mlir --target=ascend` | Lowers the exact same `kernel func` source to `HIVM` (`#hivm.address_space<gm>` ↔ `#hivm.address_space<ub>` vector `load`/`vmul`/`vexp`/`vreduce`/`store`) | [src/codegen_ascend.go](src/codegen_ascend.go) |
| **5** | **Gno / `gnoprove` Verification** | `aionc emit-gno` | Emits `gofmt`-canonical `.gno` with auto-synthesized `// @ preserves owns(...)` / `reads(...)`, `requires`, `ensures`, and `invariant` for Tier-2 Viper/Silicon + Z3 verification | [src/codegen_gno.go](src/codegen_gno.go) |

*(Aion also includes a lightweight integer AST interpreter in [src/eval.go](src/eval.go) for `aionc run` and a Python differential verification harness in [src/port_eval.go](src/port_eval.go) for `aionc port-eval`.)*

---

## 3. Code Walkthroughs (Real Inputs & Compiler Outputs)

### A. Zero-GC Memory Safety Without `'a` Lifetimes

Aion keeps Go/Gno's readability (`func`, `:=`, `var`, `type ... struct`) while enforcing **scoped second-class borrows**:
- Parameters are **read-only borrows by default**.
- Mutation requires explicit **`mut`** (which passes a C pointer for structs and forbids aliasing within a call).
- Ownership transfer uses **`move`** (v0.1 alias: `sink`).
- Heap allocations (like tensors) are freed deterministically via **Perceus static reference counting** (`aion_rc_dec` at scope exit) and **lexical `region` arenas** — and every compiled binary asserts `aion_live_allocs == 0` on exit.

```aion
package main

type Vault struct {
    balance i64
    limit   i64
}

// `mut v` passes a mutable reference; mutations persist in the caller.
func deposit(mut v Vault, amt i64) i64
    requires v.balance >= 0 && amt >= 0 && v.balance + amt <= v.limit
    ensures  result >= 0 && result <= v.limit
{
    v.balance = v.balance + amt
    return v.balance
}

// Default `v Vault` is a read-only borrow; writing `v.balance = 0` is rejected!
func can_withdraw(v Vault, amt i64) i64
    requires v.balance >= 0 && amt >= 0
{
    if v.balance >= amt {
        return 1
    }
    return 0
}
```

When a program violates mutability or aliasing, `aionc check --json` returns structured, AI-repairable diagnostics:

```json
// Mutating a read-only struct param (`eval/tests/fail_16_struct_immut_field.ao`):
{
  "error_code": "E103_IMMUTABLE_MUT",
  "file": "eval/tests/fail_16_struct_immut_field.ao",
  "span": {"line": 10, "col": 5, "end_col": 6},
  "message": "cannot assign field \"balance\" on immutable binding \"v\"",
  "suggested_edit": "pass `mut v` or declare it with `var`"
}

// Passing the same mutable struct twice (`eval/tests/fail_17_struct_mut_alias.ao`):
{
  "error_code": "E102_MUT_ALIAS",
  "file": "eval/tests/fail_17_struct_mut_alias.ao",
  "span": {"line": 17, "col": 28, "end_col": 31},
  "message": "cannot pass `mut a` twice in the same call (first mutable borrow at col 21)",
  "suggested_edit": "pass distinct variables or use `borrow a`"
}
```

---

### B. Inline Proofs, Loop Invariants, Counterexamples & SHA-256 Proof Certificates

Aion's built-in Tier-1 prover ([src/prover.go](src/prover.go)) verifies `requires`, `ensures`, and `for ... invariant` **at compile time in milliseconds** using interval bounds, relational linear inequalities, path-sensitive `if` branches, inductive loop verification (base case + step), and modular struct-field summaries:

```aion
func clamp(x, lo, hi i64) i64
    requires lo <= hi
    ensures  result >= lo && result <= hi
{
    if x < lo {
        return lo
    }
    if x > hi {
        return hi
    }
    return x
}

func sum_to(n i64) i64
    requires n >= 0
    ensures  result >= 0
{
    var i i64 = 0
    var acc i64 = 0
    for i < n
        invariant i >= 0 && i <= n
        invariant acc >= 0
    {
        acc += i
        i++
    }
    return acc
}
```

- **When a contract is false**, the prover synthesizes a **concrete counterexample**:
  ```json
  {
    "error_code": "E302_POSTCONDITION_UNPROVEN",
    "file": "eval/tests/fail_05_postcondition_false.ao",
    "span": {"line": 6, "col": 5, "end_col": 12},
    "message": "postcondition of \"strictly_pos\" is false for some inputs satisfying its requires (1*x + -1 >= 0)",
    "counterexample": {"x": 0}
  }
  ```
- **When all obligations prove**, `aionc check --emit-cert vault.cert.json` writes a **SHA-256 proof certificate** that downstream packages can trust via `--dep-cert` without re-proving dependency bodies:
  ```json
  {
    "prover": "aion-lia-interval-v1",
    "file_hash": "sha256:6b79ce643a05e1e624b5a752aee59676f6d81900d9dcfa9b26c0e85b226f4d00",
    "status": "proven",
    "obligations": [
      {"fn": "deposit",  "kind": "ensures",  "line": 12, "status": "proven"},
      {"fn": "transfer", "kind": "ensures",  "line": 29, "status": "proven"},
      {"fn": "main",     "kind": "requires", "callee": "deposit",      "line": 40, "status": "proven"},
      {"fn": "main",     "kind": "requires", "callee": "can_withdraw", "line": 41, "status": "proven"},
      {"fn": "main",     "kind": "requires", "callee": "transfer",     "line": 43, "status": "proven"}
    ],
    "cert_hash": "sha256:eaa2d58f867b866fa6c0876643ab34e9f5abd767346daca515cabc67552b2454"
  }
  ```

---

### C. Tier-2 Verification: `aionc emit-gno` (`gnoprove` Bridge)

For proofs beyond linear arithmetic (heap framing, nonlinear properties), `aionc emit-gno` compiles Aion into `gofmt`-clean `.gno` for [`ltzmaxwell/gnoprove`](https://github.com/ltzmaxwell/gnoprove) (Viper/Silicon + Z3). Because Aion already knows which params are `mut` vs read-only, it **auto-generates** the separation-logic `owns(...)` and `reads(...)` clauses:

```go
// Generated by: aionc emit-gno eval/tests/pass_45_struct_vault.ao
package main

type Vault struct {
	balance int64
	limit   int64
}

// @ preserves owns(v.balance) && owns(v.limit)
// @ requires v.balance >= 0 && amt >= 0 && v.balance + amt <= v.limit
// @ ensures result >= 0 && result <= v.limit
func deposit(v *Vault, amt int64) int64 {
	v.balance = v.balance + amt
	return v.balance
}

// @ preserves reads(v.balance) && reads(v.limit)
// @ requires v.balance >= 0 && amt >= 0
func can_withdraw(v *Vault, amt int64) int64 {
	if v.balance >= amt {
		return 1
	}
	return 0
}
```

---

### D. Single-Source GPU / NPU / MLIR Lowering

Write **one** hardware-agnostic `kernel func` in Aion:

```aion
kernel func scale2[D dim](x Tensor[f32, D], mut y Tensor[f32, D]) {
    var i i64 = 0
    for i < D {
        y[i] = x[i] * 2.0
        i++
    }
}
```

The compiler lowers that exact function to **three different accelerator IRs/targets**:

**1. MLIR (`aionc emit-mlir`) — ready for LLVM / CUDA / NVVM:**
```mlir
func.func @scale2(%x: memref<?xf32>, %y: memref<?xf32>) attributes {aion.kernel} {
  %0 = arith.constant 0 : index
  %1 = memref.dim %x, %0 : memref<?xf32>
  %2 = arith.index_cast %1 : index to i64
  %3 = arith.constant 0 : i64
  linalg.generic {
    indexing_maps = [affine_map<(d0) -> (d0)>, affine_map<(d0) -> (d0)>],
    iterator_types = ["parallel"]
  } ins(%x : memref<?xf32>) outs(%y : memref<?xf32>) {
  ^bb0(%x_e4: f32, %y_e4: f32):
    %4 = arith.constant 2.0e+00 : f32
    %5 = arith.mulf %x_e4, %4 : f32
    linalg.yield %5 : f32
  }
  return
}
```

**2. Apple Silicon Metal (`aionc emit-metal` / `aionc build --target=metal`):**
```metal
#include <metal_stdlib>
using namespace metal;

kernel void scale2(
    device const float* x [[buffer(0)]],
    device float* y [[buffer(1)]],
    constant long& D [[buffer(2)]],
    uint tid [[thread_index_in_threadgroup]],
    uint ntid [[threads_per_threadgroup]])
{
    long i = 0;
    for (i = long(tid); i < D; i += long(ntid)) {
        y[i] = (x[i] * 2.0f);
    }
    threadgroup_barrier(mem_flags::mem_threadgroup | mem_flags::mem_device);
    i = D;
}
```

**3. Huawei Ascend NPU BiShengIR HIVM (`aionc emit-mlir --target=ascend`):**
```mlir
func.func @scale2(
    %x: memref<?xf32, #hivm.address_space<gm>>,
    %y: memref<?xf32, #hivm.address_space<gm>>
) attributes {aion.kernel, hacc.entry, hacc.function_kind = #hacc.function_kind<DEVICE>} {
  %0 = arith.constant 0 : index
  %1 = memref.dim %x, %0 : memref<?xf32, #hivm.address_space<gm>>
  %2 = arith.index_cast %1 : index to i64
  %4 = arith.index_cast %2 : i64 to index
  %5 = memref.alloc(%4) : memref<?xf32, #hivm.address_space<ub>>
  hivm.hir.load ins(%x : memref<?xf32, #hivm.address_space<gm>>) outs(%5 : memref<?xf32, #hivm.address_space<ub>>)
  %6 = arith.constant 2.0e+00 : f32
  %7 = memref.alloc(%4) : memref<?xf32, #hivm.address_space<ub>>
  hivm.hir.vmul ins(%5, %6 : memref<?xf32, #hivm.address_space<ub>>, f32) outs(%7 : memref<?xf32, #hivm.address_space<ub>>)
  hivm.hir.store ins(%7 : memref<?xf32, #hivm.address_space<ub>>) outs(%y : memref<?xf32, #hivm.address_space<gm>>)
  return
}
```

---

### E. Reverse-Mode Autodiff & End-to-End Transformer Training

Any `pure func` can be differentiated automatically through loops, branches, nested `pure func` calls, and `matmul_f32` (whose backward pass uses two GEMMs):

```aion
// Symbolic shape safety checked at compile time (`E204_SHAPE_MISMATCH` if inner dims disagree)
pure func quad_loss[D dim](x Tensor[f32, D]) f32 {
    var acc f32 = 0.0
    var i i64 = 0
    for i < D {
        acc += 0.5 * x[i] * x[i]
        i++
    }
    return acc
}

func main() i64 {
    x := tensor_f32(1.0, -2.0, 3.0, 4.0)
    dx := grad_x(quad_loss, x)       // single-input reverse-mode AD -> [1, -2, 3, 4]
    print_tensor(dx)
    return 0
}
```

For multi-parameter models (like the 4-layer Transformer in [`packages/nn/`](packages/nn/) with 39 trainable tensors), `value_and_grads` runs **one forward tape replay + one backward sweep** and writes all parameter gradients directly into caller-owned `mut` tensors with zero extra allocations:

```aion
// Real 4-layer Transformer training step (`eval/tests/pass_41_llm_north_star.ao`)
loss := value_and_grads(nn.lm4_loss, 39,
    wte, w0_q, ..., ln_f, lm_head, x_ids, y_ids, T, D, H_q, H_kv, FF, V,
    mut g_wte, mut g0_q, ..., mut g_ln_f, mut g_lm_head)
```

- **Symbolic shape checking** catches matrix mismatches *before* running a single step:
  ```json
  {
    "error_code": "E204_SHAPE_MISMATCH",
    "message": "matmul inner dimension mismatch: Tensor[bf16, B, T, D] x Tensor[bf16, B, T, D] (D != T)",
    "counterexample": {"D": 64, "T": 16},
    "suggested_edit": "transpose(b, -2, -1)"
  }
  ```
- **Differential testing (`aionc port-eval`)** runs compiled Aion alongside Python 3 and verifies numeric parity (`max_abs_diff = 9.5e-8` across the full `std/ml` + `packages/nn` audit) and `0` RC leaks.

---

### F. Zero-Overhead C FFI

```aion
extern "C" func c_add(a, b i64) i64

func main() i64 {
    var acc i64 = 0
    var i i64 = 0
    for i < 1000000 {
        acc = c_add(acc, 1)
        i++
    }
    return 0
}
```
Compiled via `aionc build --c-src helper.c -o bench main.ao`, `extern "C"` maps directly to a plain C symbol call (`~2.35 ns/call` over 1M calls including process launch).

---

## 4. Source Map (`src/`)

| File | Role |
| :--- | :--- |
| [src/lexer.go](src/lexer.go) · [src/ast.go](src/ast.go) · [src/parser.go](src/parser.go) | Tokenizer, AST, Go/Gno v0.2 + v0.1 parser |
| [src/pkg.go](src/pkg.go) · [src/cert.go](src/cert.go) | Multi-file package loader, `std/*` resolution, SHA-256 proof certificates |
| [src/checker.go](src/checker.go) · [src/diag.go](src/diag.go) | Borrow/move/alias checker (`E101`–`E104`), symbolic shape/rank/dtype checks (`E200`–`E207`), JSON diagnostics |
| [src/prover.go](src/prover.go) | Tier-1 linear/interval/relational prover, path-sensitive `if`, inductive loop invariants, struct-field summaries |
| [src/codegen_c.go](src/codegen_c.go) | Native C11 → Clang `-O2` backend, Perceus RC runtime, Wengert AD tape, BLAS, bf16 & `.safetensors` IO |
| [src/codegen_metal.go](src/codegen_metal.go) · [src/metal_runtime.go](src/metal_runtime.go) | Apple Metal MSL codegen (tree-sum reductions + `threadgroup`) & Objective-C GPU runtime + GPU SGEMM |
| [src/codegen_mlir.go](src/codegen_mlir.go) · [src/codegen_mlir_contract.go](src/codegen_mlir_contract.go) | MLIR `linalg.generic` + contraction raising + `scf` fallback |
| [src/codegen_ascend.go](src/codegen_ascend.go) | Huawei Ascend NPU `BiShengIR` HIVM (`gm`/`ub`) backend |
| [src/codegen_gno.go](src/codegen_gno.go) | `aionc emit-gno` (`gofmt`-clean `gnoprove` lowering) |
| [src/eval.go](src/eval.go) · [src/port_eval.go](src/port_eval.go) · [src/main.go](src/main.go) | Int interpreter, Python differential test harness, CLI entry point |
