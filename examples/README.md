# Aion by Example

Hands-on runnable examples of Aion v0.2 — modeled after [Go by Example](https://gobyexample.com/).
Open [docs/index.html](../docs/index.html) in a browser for the side-by-side annotated site, or browse the `.ao` files directly below.

| # | Topic | Source | Live Verified Output |
| :-: | :--- | :--- | :--- |
| 1 | [Hello World](../docs/hello-world.html) | [01_hello.ao](01_hello.ao) | `hello world · 1 2 3` |
| 2 | [Values & Variables](../docs/values-and-variables.html) | [02_values_vars.ao](02_values_vars.ao) | `50 1.5707950592041016 3` |
| 3 | [If / Else & For Loops](../docs/control-flow.html) | [03_control_flow.ao](03_control_flow.ao) | `-1 0 1 55 2` |
| 4 | [Booleans & Bitwise Operators](../docs/booleans-and-bitwise.html) | [15_booleans_bitwise.ao](15_booleans_bitwise.ao) | `flags=36 masked=4 flipped=43 shifted=21 ok=1` |
| 5 | [Break & Continue (Zero-GC)](../docs/break-and-continue.html) | [16_break_continue.ao](16_break_continue.ao) | `odd_sum=25 kept=#1 #3 #5 #7 #9` |
| 6 | [Functions & Grouped Params](../docs/functions.html) | [04_functions.ao](04_functions.ao) | `0 4 10 12.5` |
| 7 | [Multiple Return Values](../docs/multiple-return-values.html) | [26_multiple_return_values.ao](26_multiple_return_values.ao) | `ok:   port=8080 err_len=0 · fail: port=0 err=invalid port: 99999 · discard: port=443 · pair: host=aion.land path=/r/bank ok=1` |
| 8 | [Recursion & Contracts](../docs/recursion.html) | [30_recursion.ao](30_recursion.ao) | `fact(7)=5040 fib(10)=55 · bsearch(14)=3 bsearch(10)=-1` |
| 9 | [Structs](../docs/structs.html) | [05_structs.ao](05_structs.ao) | `7 10 6 16` |
| 10 | [Struct Methods](../docs/methods.html) | [20_methods.ao](20_methods.ao) | `balance=275 available=225` |
| 11 | [Defer (LIFO Cleanup)](../docs/defer.html) | [21_defer.ao](21_defer.ao) | `abort -> [unlock] [close-db] commit -> [unlock] [close-db]` |
| 12 | [Slices ([]T)](../docs/slices.html) | [17_slices.ao](17_slices.ao) | `total=105 mid=55 tags=zero-gc,verified` |
| 13 | [Generic Slices ([]Struct & []Enum)](../docs/generic-slices.html) | [25_generic_slices.ao](25_generic_slices.ao) | `ledger: alice=500, bob=250, carol=100 · tail:   bob=250, carol=100 · event: mint 500 · event: transfer alice->bob` |
| 14 | [Sorting (Zero-GC In-Place)](../docs/sorting.html) | [29_sorting.ao](29_sorting.ao) | `nums=3,7,19,25,42 · words=aion,avl,gno,zebra` |
| 15 | [Strings & Byte Conversions](../docs/strings.html) | [18_strings.ao](18_strings.ao) | `greeting=hello, aion! pos=7 lang=aion next_year=2027 fixed=Http` |
| 16 | [Tagged Enums & Exhaustive Match](../docs/enums-and-match.html) | [19_enums_match.ao](19_enums_match.ao) | `ok:8888 err:invalid port: -1 empty` |
| 17 | [RC Heap References (Ref[T] & Trees)](../docs/rc-heap-refs.html) | [27_rc_heap_refs.ao](27_rc_heap_refs.ao) | `v1_count=3 v2_count=4 · v1_dave=-1 v2_dave=40 · sorted_v2=alice:10,bob:20,charlie:30,dave:40` |
| 18 | [Deterministic Maps & SHA-256](../docs/maps-and-sha256.html) | [22_maps_sha256.ao](22_maps_sha256.ao) | `summary=alice=125,bob=50,charlie=30 · sha256=aba8576f22a33705510c5845b3ffd6c3787fde28c34bf605fb479ce293fb1072` |
| 19 | [Borrowing, Mut, Move & Regions](../docs/borrowing-and-regions.html) | [06_borrowing.ao](06_borrowing.ao) | `15 42` |
| 20 | [Inline Proofs (requires / ensures)](../docs/inline-contracts.html) | [07_contracts.ao](07_contracts.ao) | `0 90` |
| 21 | [Inductive Loop Invariants](../docs/loop-invariants.html) | [08_loop_invariants.ao](08_loop_invariants.ao) | `45 7` |
| 22 | [Command-Line Arguments](../docs/command-line-arguments.html) | [28_cli_args.ao](28_cli_args.ao) | `argc=4 · flag: mode = fast · flag: verbose = true · pos:  aion.land` |
| 23 | [Certified JSON & State Roots (std/encoding)](../docs/json-encoding.html) | [23_json_encoding.ao](23_json_encoding.ao) | `json={"alice":825,"bob":325,"treasury":50} · root=a14ce2aa04c474d58a59e3b2aea6a5fe8b432aeef8b7611dcf16498d05120a9f` |
| 24 | [HTTP/1.1 Parsing & Responses (std/http)](../docs/http-and-files.html) | [24_http_and_files.ao](24_http_and_files.ao) | `GET /r/bank host=aion.land · HTTP/1.1 200 OK · Content-Type: application/json · Content-Length: 30 · Connection: close ·  · {"addr":"alice","balance":825}` |
| 25 | [Tensors, Shapes & bf16](../docs/tensors.html) | [09_tensors.ao](09_tensors.ao) | `32 8 · 4 4 10 8` |
| 26 | [Reverse-Mode Autodiff](../docs/autodiff.html) | [10_autodiff.ao](10_autodiff.ao) | `1 -2 3 4 · 1 · -1 3 · -1 1` |
| 27 | [Single-Source GPU & NPU Kernels](../docs/gpu-npu-kernels.html) | [11_kernels.ao](11_kernels.ao) | `2.5 4.5 6.5 8.5` |
| 28 | [Checkpoints (.safetensors)](../docs/safetensors.html) | [12_safetensors.ao](12_safetensors.ao) | `1 -2.5 3.25 0.5 · 1 -2.5 3.25 0.5` |
| 29 | [Zero-Overhead C FFI](../docs/c-ffi.html) | [13_c_ffi.ao](13_c_ffi.ao) | `42 123` |
| 30 | [Gno / gnoprove Bridge (emit-gno)](../docs/gnoprove-bridge.html) | [14_gnoprove.ao](14_gnoprove.ao) | `250 1 250` |

## Rebuild & Verify All Examples

```bash
make -C src build && python3 scripts/build_by_example.py
```
