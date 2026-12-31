# How Aion Works (Architecture & Code Walkthrough)

Aion (`aionc`) is a Go program without third-party dependencies ([`src/`](src/)). It checks borrows, types and contracts in `.ao` source, then writes C11 and calls the local C compiler. It can also write the same program as Gno or Viper text for a second, stronger proof step, and, as an **experiment**, write small loops as GPU text.

---

## 1. Compiler Pipeline Overview

```mermaid
flowchart LR
    SRC[".ao Source / Package Dir"] --> LEX["Lexer + Parser<br/>src/internal/syntax/"]
    LEX --> PKG["Package Loader &<br/>Dep Cert Verifier<br/>src/pkg.go · src/cert.go"]
    PKG --> CHK["Type, Borrow, Alias &<br/>Capability Checker<br/>src/internal/checker/"]
    CHK --> PRV["Tier-1 Inline Prover<br/>(Box + Relational +<br/>Loop Invariants)<br/>src/internal/prover/"]

    PRV --> CERT["SHA-256 Proof Cert<br/>--emit-cert / verify-cert"]
    PRV --> B1["Native C11 + C compiler -O2<br/>Perceus RC<br/>src/internal/codegen/cgen/"]
    PRV --> B2["Second proof step<br/>Viper text / gnoprove<br/>src/internal/viperemit/<br/>src/internal/codegen/gnogen/"]
    PRV --> B3["Experimental: @kernel text<br/>Metal, CUDA, MLIR<br/>src/internal/gpu/"]
```

---

## 2. What the Compiler Can Write

| Output | Command | What you get | Source |
| :--- | :--- | :--- | :--- |
| **Native program** | `aionc build`, `run`, `test` | C11 compiled with the local C compiler. Reference counts free memory, and a leak at exit is an error | [src/internal/codegen/cgen/codegen_c.go](src/internal/codegen/cgen/codegen_c.go) |
| **Gno** | `aionc emit-gno` | `.gno` text with `// @` contract lines for `gnoprove` | [src/internal/codegen/gnogen/codegen_gno.go](src/internal/codegen/gnogen/codegen_gno.go) |
| **Viper** | `aionc emit-vpr`, `check --viper` | Viper text for the second proof step | [src/internal/viperemit/viper_emit.go](src/internal/viperemit/viper_emit.go) |
| **GPU text** *(experimental)* | `aionc emit-metal`, `emit-cuda`, `emit-mlir` | Text of the `@kernel` functions only. `aionc` does not build or start them | [src/internal/gpu/kernel_ir.go](src/internal/gpu/kernel_ir.go) |
| **Metal build** *(experimental, macOS)* | `aionc build --target=metal` | The native program, plus hand-written Metal routines for large `GPU` ticket operations such as `gpu.sgemm`. Small ones stay on the CPU. Your own `@kernel` functions still run on the CPU | [src/internal/gpu/codegen_metal.go](src/internal/gpu/codegen_metal.go), [src/internal/cruntime/runtime_gpu.go](src/internal/cruntime/runtime_gpu.go) |

`aionc emit-ssa` prints the intermediate form that the GPU text is made from, with a line for each loop that says whether it can run in parallel.

---

## 3. Code Walkthroughs (Real Inputs & Compiler Outputs)

### A. Zero-GC Memory Safety Without `'a` Lifetimes

Aion keeps Go/Gno's readability (`func`, `:=`, `var`, `type ... struct`) while enforcing **scoped second-class borrows**:
- Parameters are **read-only borrows by default**.
- Mutation requires explicit **`mut`** (which passes a C pointer for structs and forbids aliasing within a call).
- Ownership transfer uses **`move`** (older alias: `sink`).
- Heap allocations (slices, strings, maps, `Ref`) are freed deterministically via **Perceus static reference counting** (`aion_rc_dec` at scope exit) and **lexical `region` arenas** — and every compiled binary asserts `aion_live_allocs == 0` on exit.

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
  "message": "cannot pass overlapping mutable/move borrow `mut a` in the same call (first borrow at col 21)",
  "suggested_edit": "pass distinct variables or non-overlapping fields instead of a"
}
```

---

### B. Inline Proofs, Loop Invariants, Counterexamples & SHA-256 Proof Certificates

Aion's built-in Tier-1 prover ([src/internal/prover/prover.go](src/internal/prover/prover.go)) verifies `requires`, `ensures`, and `for ... invariant` **at compile time in milliseconds** using interval bounds, relational linear inequalities, path-sensitive `if` branches, inductive loop verification (base case + step), and modular struct-field summaries:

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
    "prover": "aion-lia-smt-v2",
    "file_hash": "sha256:3dd78d13...",
    "status": "proven",
    "obligations": [
      {"fn": "deposit", "kind": "ensures", "line": 12, "col": 5, "formula": "...", "status": "proven", "solver": "builtin"},
      ...
    ],
    ...
  }
  ```
  A step that could not be proven makes the status `partial`; the program then checks that contract while it runs.

---

### C. Tier-2 Verification: `aionc emit-gno` (`gnoprove` Bridge)

For proofs beyond linear arithmetic (heap framing, nonlinear properties), `aionc emit-gno` compiles Aion into `gofmt`-clean `.gno` for [`ltzmaxwell/gnoprove`](https://github.com/ltzmaxwell/gnoprove) (Viper/Silicon + Z3). Because Aion already knows which params are `mut` vs read-only, it writes the `owns(...)` (may change) and `reads(...)` (may only read) lines for you. Each contract is also checked at run time:

```go
// From: aionc emit-gno eval/tests/pass_45_struct_vault.ao (one function shown)
// @ preserves v != nil && owns(v.balance) && owns(v.limit)
// @ requires v.balance >= 0 && amt >= 0 && v.balance + amt <= v.limit
// @ ensures result >= 0 && result <= v.limit
func deposit(v *Vault, amt int64) int64 {
	if !(v.balance >= 0 && amt >= 0 && _aion_add_i64(v.balance, amt) <= v.limit) {
		panic("precondition failed")
	}
	v.balance = _aion_add_i64(v.balance, amt)
	var _res_1 int64 = v.balance
	if !(_res_1 >= 0 && _res_1 <= v.limit) {
		panic("postcondition failed")
	}
	return _res_1
}
```

---

### D. GPU Text From One Function *(experimental)*

Mark a loop function with `@kernel`:

```aion
@kernel
func scale2(x []f32, mut y []f32)
	requires len(x) == len(y)
{
	var i i64 = 0
	for i < len(x) {
		y[i] = x[i] * 2.0
		i++
	}
}
```

`aionc emit-metal` writes:

```metal
kernel void scale2(
    device const float* x [[buffer(0)]],
    device float* y [[buffer(1)]],
    constant long& x_len [[buffer(2)]],
    uint tid [[thread_position_in_grid]],
    uint gsize [[threads_per_grid]])
{
    long i = 0L;
    // each thread takes every gsize-th turn of the loop
    for (i = i + (long)tid * 1L; i < x_len; i += (long)gsize * 1L) {
        y[i] = (x[i] * 2.0f);
    }
}
```

`aionc emit-cuda` writes:

```cuda
extern "C" __global__ void scale2(const float* __restrict__ x, float* __restrict__ y, long long x_len) {
    long long tid = (long long)blockIdx.x * (long long)blockDim.x + (long long)threadIdx.x;
    long long gsize = (long long)gridDim.x * (long long)blockDim.x;
    long long i = 0LL;
    // each thread takes every gsize-th turn of the loop
    for (i = i + (long long)tid * 1LL; i < x_len; i += (long long)gsize * 1LL) {
        y[i] = (x[i] * 2.0f);
    }
}
```

`aionc emit-mlir` writes the same loop as `scf.parallel`.

A GPU runs the turns of a loop in any order, so a kernel is written only when no turn can depend on another:

- the loop is a plain counting loop (`i < n`, fixed positive step) without `break`, `continue` or `return`;
- no value is carried from one turn to the next, so a running sum is refused;
- a slice that is written is written only at `[i]`, and is not read at any other place.

A kernel that breaks a rule is replaced by an error with the line and the reason, so the text does not build. Metal has no `f64`, so such kernels are refused there, and the MLIR writer also refuses a loop inside a loop.

**The caller has work to do.** A kernel cannot stop the program, so overflow, division by zero and a bad index are not caught on the GPU. Call it only with arguments that meet its `requires`. `len(x)` becomes an extra last argument, `x_len`.

---

### E. Training With `packages/nn` *(experimental)*

The compiler has no built-in derivatives. [`packages/nn`](packages/nn/) is an ordinary Aion package: it records each operation of the forward pass on a list (the *tape*), then walks the list backwards to get the gradient of every parameter. One training step from [`apps/aion-nn-demo/main.ao`](apps/aion-nn-demo/main.ao):

```aion
var tape nn.Tape = nn.NewTape()
x := nn.ConstTensor(mut tape, 4, 2, xs)
h := nn.Silu(mut tape, nn.LinearFwd(mut tape, gpu, ps, fc1, x))
pred := nn.LinearFwd(mut tape, gpu, ps, fc2, h)
loss := nn.MseLoss(mut tape, pred, ys)

grads := nn.Backward(gpu, tape, ps, loss)
_ = nn.AdamWStep(gpu, mut opt, mut ps, grads, 0.05)
```

Run it with `./bin/aionc run apps/aion-nn-demo/main.ao`; it trains a small network and then a 4-layer Transformer.

- **Shapes are checked while the program runs**, not by the compiler. A mismatch stops the program and names both shapes: `add: shape mismatch: a is [2, 3], b is [3, 2]`.
- **Gradients are tested** against finite differences (change one input a little, see how the loss moves) by `TestNNGradients` in [src/](src/).
- **A row without a label** (a target outside the vocabulary, such as `-100`) adds nothing to `cross_entropy` and gets a zero gradient.

**Comparing with Python.** `aionc port-eval prog.ao ref.py` runs both programs and compares the numbers they print, in order. Whole numbers are compared exactly, others within `--tol`. It fails when the counts differ, when neither prints a number, or when the Aion program leaks memory.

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
Built with `aionc build --c-src helper.c -o bench main.ao`. An `extern "C"` call is a plain C function call.

---

## 4. Source Map (`src/`)

| File | Role |
| :--- | :--- |
| [src/internal/syntax/lexer.go](src/internal/syntax/lexer.go) · [src/internal/ast/ast.go](src/internal/ast/ast.go) · [src/internal/syntax/parser.go](src/internal/syntax/parser.go) | Tokenizer, AST, Go/Gno-style parser, older spellings included |
| [src/pkg.go](src/pkg.go) · [src/cert.go](src/cert.go) | Multi-file package loader, `std/*` resolution, SHA-256 proof certificates |
| [src/internal/checker/checker.go](src/internal/checker/checker.go) · [src/internal/diag/diag.go](src/internal/diag/diag.go) | Types, borrows, moves, aliases and capabilities (`E100`–`E109`, `E200`–`E209`), JSON diagnostics |
| [src/internal/prover/prover.go](src/internal/prover/prover.go) | Tier-1 linear/interval/relational prover, path-sensitive `if`, inductive loop invariants, struct-field summaries |
| [src/internal/codegen/cgen/codegen_c.go](src/internal/codegen/cgen/codegen_c.go) · [src/internal/cruntime/runtime_gpu.go](src/internal/cruntime/runtime_gpu.go) | Native C11 output, reference counting, the `GPU` ticket on the CPU |
| [src/internal/gpu/ssa.go](src/internal/gpu/ssa.go) · [src/internal/gpu/ssa_loops.go](src/internal/gpu/ssa_loops.go) · [src/internal/gpu/kernel_ir.go](src/internal/gpu/kernel_ir.go) | Intermediate form, the test for independent loops, and the checked form of a `@kernel` |
| [src/internal/gpu/codegen_metal.go](src/internal/gpu/codegen_metal.go) · [src/internal/gpu/codegen_cuda.go](src/internal/gpu/codegen_cuda.go) · [src/internal/gpu/codegen_mlir.go](src/internal/gpu/codegen_mlir.go) | Text of `@kernel` functions; Metal routines for `--target=metal` |
| [src/internal/codegen/gnogen/codegen_gno.go](src/internal/codegen/gnogen/codegen_gno.go) | `aionc emit-gno` (`gofmt`-clean `gnoprove` lowering) |
| [src/port_eval.go](src/port_eval.go) · [src/main.go](src/main.go) | Python differential test harness, CLI entry point |
