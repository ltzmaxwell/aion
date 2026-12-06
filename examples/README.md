# Aion by Example

Hands-on runnable examples of Aion v0.2 — modeled after [Go by Example](https://gobyexample.com/).
Open [docs/index.html](../docs/index.html) in a browser for the side-by-side annotated site, or browse the `.ao` files directly below.

| # | Topic | Source | Live Verified Output |
| :-: | :--- | :--- | :--- |
| 1 | [Hello World](../docs/hello-world.html) | [01_hello.ao](01_hello.ao) | `1 2 3` |
| 2 | [Values & Variables](../docs/values-and-variables.html) | [02_values_vars.ao](02_values_vars.ao) | `50 1.5707950592041016 3` |
| 3 | [If / Else & For Loops](../docs/control-flow.html) | [03_control_flow.ao](03_control_flow.ao) | `-1 0 1 55 2` |
| 4 | [Functions & Grouped Params](../docs/functions.html) | [04_functions.ao](04_functions.ao) | `0 4 10 12.5` |
| 5 | [Structs](../docs/structs.html) | [05_structs.ao](05_structs.ao) | `7 10 6 16` |
| 6 | [Borrowing, Mut, Move & Regions](../docs/borrowing-and-regions.html) | [06_borrowing.ao](06_borrowing.ao) | `15 42` |
| 7 | [Inline Proofs (requires / ensures)](../docs/inline-contracts.html) | [07_contracts.ao](07_contracts.ao) | `0 90` |
| 8 | [Inductive Loop Invariants](../docs/loop-invariants.html) | [08_loop_invariants.ao](08_loop_invariants.ao) | `45 7` |
| 9 | [Tensors, Shapes & bf16](../docs/tensors.html) | [09_tensors.ao](09_tensors.ao) | `32 8 · 4 4 10 8` |
| 10 | [Reverse-Mode Autodiff](../docs/autodiff.html) | [10_autodiff.ao](10_autodiff.ao) | `1 -2 3 4 · 1 · -1 3 · -1 1` |
| 11 | [Single-Source GPU & NPU Kernels](../docs/gpu-npu-kernels.html) | [11_kernels.ao](11_kernels.ao) | `2.5 4.5 6.5 8.5` |
| 12 | [Checkpoints (.safetensors)](../docs/safetensors.html) | [12_safetensors.ao](12_safetensors.ao) | `1 -2.5 3.25 0.5 · 1 -2.5 3.25 0.5` |
| 13 | [Zero-Overhead C FFI](../docs/c-ffi.html) | [13_c_ffi.ao](13_c_ffi.ao) | `42 123` |
| 14 | [Gno / gnoprove Bridge (emit-gno)](../docs/gnoprove-bridge.html) | [14_gnoprove.ao](14_gnoprove.ao) | `250 1 250` |

## Rebuild & Verify All Examples

```bash
make -C src build && python3 scripts/build_by_example.py
```
