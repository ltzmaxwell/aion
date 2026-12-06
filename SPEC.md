# Aion Language Spec v0.1 (Working Draft)

- **File extension:** `.ao`
- **Compiler binary:** `aionc`

Aion is an AI-native, zero-GC systems and ML programming language combining:
- Go / MoonBit flat, unambiguous syntax and mandatory top-level signatures
- Gno PR #6495 / #6580 explicit mutation and state-boundary rules
- Deterministic memory safety without Rust `'a` lifetime annotations (second-class scoped borrows + lexical arenas + Perceus static RC)
- Truss / `gnoprove` first-class inline proofs (`requires` / `ensures` / `invariant`)
- Single-source MLIR lowering to CPU (LLVM), NVIDIA GPU (NVVM), Apple Metal, and Huawei Ascend NPU (`AscendNPU-IR` / `BiShengIR`)

## 1. Core Axioms

| Pillar | Mechanism | Compile-Time Guarantee |
| :--- | :--- | :--- |
| Flat Syntax | Mandatory top-level types, no macros or hidden globals | Local reasoning in 1 file for AI agents |
| Memory (Zero GC) | `borrow`, `mut`, `sink` params + lexical `region` arenas + Perceus RC | No `'a` lifetimes; O(1) step teardown; in-place reuse when `rc == 1` |
| Inline Proofs | First-class `requires` / `ensures` / `invariant` clauses | Decidable core checked per build; SMT proofs cached as package certificates |
| Tensor Shapes | Symbolic dimensions `Tensor[dtype, B, T, D]` | Zero runtime shape, broadcast, or alignment mismatches |
| Hardware-Agnostic Kernels | `@kernel` with tile loops and `@local` on-chip memory | Same kernel lowers via MLIR to CPU, CUDA, Metal, or Ascend BiShengIR |
| Effects & FFI | `@pure` for compiler AD; explicit `extern "C"` FFI | Deterministic AD + zero-overhead C/cuBLAS/CANN escape hatch |

## 2. Diagnostic Contract (AI-First)

All compiler and prover failures emit machine-readable JSON when `--json` is passed:
```json
{
  "error_code": "E204_SHAPE_MISMATCH",
  "file": "nn.ao",
  "span": { "line": 42, "col": 12, "end_col": 28 },
  "message": "expected Tensor[bf16, B, T, D], got Tensor[bf16, B, T, 3*D]",
  "counterexample": { "B": 1, "T": 16, "D": 64 },
  "suggested_edit": "split3(qkv, axis: -1)"
}
```
