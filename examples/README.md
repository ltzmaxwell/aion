# Aion by Example

Hands-on runnable examples of Aion — modeled after [Go by Example](https://gobyexample.com/).
Open [docs/index.html](../docs/index.html) in a browser for the side-by-side annotated site, or browse the `.ao` files directly below.

| # | Topic | Source | Live Verified Output |
| :-: | :--- | :--- | :--- |
| 1 | [Hello World](../docs/hello-world.html) | [01_hello.ao](01_hello.ao) | `hello world · len=3 sum=6` |
| 2 | [Values & Variables](../docs/values-and-variables.html) | [02_values_vars.ao](02_values_vars.ao) | `total=50 half=1.570795 trunc=3` |
| 3 | [If / Else & For Loops](../docs/control-flow.html) | [03_control_flow.ao](03_control_flow.ao) | `-1 0 1 sum=55 rem=2` |
| 4 | [Booleans & Bitwise Operators](../docs/booleans-and-bitwise.html) | [15_booleans_bitwise.ao](15_booleans_bitwise.ao) | `flags=36 masked=4 flipped=43 shifted=21 ok=1` |
| 5 | [Break & Continue (Zero-GC)](../docs/break-and-continue.html) | [16_break_continue.ao](16_break_continue.ao) | `odd_sum=25 kept=#1 #3 #5 #7 #9` |
| 6 | [Functions & Grouped Params](../docs/functions.html) | [04_functions.ao](04_functions.ao) | `0 4 10 mid=12.5` |
| 7 | [Multiple Return Values](../docs/multiple-return-values.html) | [26_multiple_return_values.ao](26_multiple_return_values.ao) | `ok:   port=8080 err_len=0 · fail: port=0 err=invalid port: 99999 · discard: port=443 · pair: host=aion.land path=/r/bank ok=1` |
| 8 | [Recursion & Contracts](../docs/recursion.html) | [30_recursion.ao](30_recursion.ao) | `fact(7)=5040 fib(10)=55 · bsearch(14)=3 bsearch(10)=-1` |
| 9 | [Defer (LIFO Cleanup)](../docs/defer.html) | [21_defer.ao](21_defer.ao) | `abort -> [unlock] [close-db] commit -> [unlock] [close-db]` |
| 10 | [Structs](../docs/structs.html) | [05_structs.ao](05_structs.ao) | `d1=7 p=(10,6) d2=16` |
| 11 | [Struct Methods](../docs/methods.html) | [20_methods.ao](20_methods.ao) | `balance=275 available=225` |
| 12 | [Interfaces (Structural Dispatch)](../docs/interfaces.html) | [31_interfaces.ao](31_interfaces.ao) | `rect area=12.000000 perim=14.000000 · circle area=78.539749 perim=31.415899` |
| 13 | [Stateful Iterators (Ref[T] + Interface)](../docs/stateful-iterators.html) | [34_stateful_iterators.ao](34_stateful_iterators.ao) | `range_sum=20 fib_sum=33` |
| 14 | [Slices ([]T)](../docs/slices.html) | [17_slices.ao](17_slices.ao) | `total=105 mid=55 tags=zero-gc,verified` |
| 15 | [Generic Slices ([]Struct & []Enum)](../docs/generic-slices.html) | [25_generic_slices.ao](25_generic_slices.ao) | `ledger: alice=500, bob=250, carol=100 · tail:   bob=250, carol=100 · event: mint 500 · event: transfer alice->bob` |
| 16 | [Sorting (Zero-GC In-Place)](../docs/sorting.html) | [29_sorting.ao](29_sorting.ao) | `nums=3,7,19,25,42 · words=aion,avl,gno,zebra` |
| 17 | [Strings & Byte Conversions](../docs/strings.html) | [18_strings.ao](18_strings.ao) | `greeting=hello, aion! pos=7 lang=aion next_year=2027 fixed=Http` |
| 18 | [String Formatting, Hex & CSV](../docs/string-formatting.html) | [33_string_formatting.ao](33_string_formatting.ao) | `hex(Aion)=41696f6e · padded=000042 · csv_count=3 joined=tm2|aionvm|aion.land` |
| 19 | [Tagged Enums & Exhaustive Match](../docs/enums-and-match.html) | [19_enums_match.ao](19_enums_match.ao) | `ok:8888 err:invalid port: -1 empty` |
| 20 | [Error Handling](../docs/errors.html) | [32_error_handling.ao](32_error_handling.ao) | `100/4=25 · 100/0 err=division by zero · fee(250)=ok · fee(-5)=negative bps: -5 · fee(12000)=exceeds 10000 bps: 12000` |
| 21 | [RC Heap References (Ref[T] & Trees)](../docs/rc-heap-refs.html) | [27_rc_heap_refs.ao](27_rc_heap_refs.ao) | `v1_count=3 v2_count=4 · v1_dave=-1 v2_dave=40 · sorted_v2=alice:10,bob:20,charlie:30,dave:40` |
| 22 | [Deterministic Maps & SHA-256](../docs/maps-and-sha256.html) | [22_maps_sha256.ao](22_maps_sha256.ao) | `summary=alice=125,bob=50,charlie=30 · sha256=aba8576f22a33705510c5845b3ffd6c3787fde28c34bf605fb479ce293fb1072` |
| 23 | [Borrowing, Mut, Move & Regions](../docs/borrowing-and-regions.html) | [06_borrowing.ao](06_borrowing.ao) | `counter=15 captured=42` |
| 24 | [Inline Proofs (requires / ensures)](../docs/inline-contracts.html) | [07_contracts.ao](07_contracts.ao) | `clamp=0 steps=90` |
| 25 | [Inductive Loop Invariants](../docs/loop-invariants.html) | [08_loop_invariants.ao](08_loop_invariants.ao) | `sum_to(10)=45 count_to(7)=7` |
| 26 | [Verified State Machines (aion.land)](../docs/verified-state-machines.html) | [36_realm_state_machine.ao](36_realm_state_machine.ao) | `height=3 supply=1650 · alice=1250 bob=400 · root=6892c76449f30137a05fd711ad8ad6e8d0c5b0627ef0952fda49bd608dee6ab6` |
| 27 | [Native Viper IVL Proofs (emit-vpr / --viper)](../docs/native-viper-verification.html) | [40_viper_native.ao](40_viper_native.ao) | `scalar=15 vault0=125 ref=42` |
| 28 | [Zero-Cost Ghost Code & Inductive Lemmas](../docs/ghost-code-and-lemmas.html) | [41_ghost_lemmas.ao](41_ghost_lemmas.ao) | `ledger=375,300,325 sorted=3,7,7,19,42` |
| 29 | [Gno / gnoprove Bridge (emit-gno)](../docs/gnoprove-bridge.html) | [14_gnoprove.ao](14_gnoprove.ao) | `250 1 250` |
| 30 | [Command-Line Arguments](../docs/command-line-arguments.html) | [28_cli_args.ao](28_cli_args.ao) | `argc=4 · flag: mode = fast · flag: verbose = true · pos:  aion.land` |
| 31 | [Reading & Writing Files](../docs/reading-and-writing-files.html) | [35_file_io.ao](35_file_io.ao) | `exists=yes bytes=44 lines=2 · first=tx:1:mint:alice:500` |
| 32 | [Certified JSON & State Roots (std/encoding)](../docs/json-encoding.html) | [23_json_encoding.ao](23_json_encoding.ao) | `json={"alice":825,"bob":325,"treasury":50} · root=a14ce2aa04c474d58a59e3b2aea6a5fe8b432aeef8b7611dcf16498d05120a9f` |
| 33 | [HTTP/1.1 Parsing & Responses (std/http)](../docs/http-and-files.html) | [24_http_and_files.ao](24_http_and_files.ao) | `GET /r/bank host=aion.land · HTTP/1.1 200 OK · Content-Type: application/json · Content-Length: 30 · Connection: close ·  · {"addr":"alice","balance":825}` |
| 34 | [Ed25519 Signatures & Bech32 (std/crypto)](../docs/ed25519-and-bech32.html) | [37_ed25519_bech32.ao](37_ed25519_bech32.ao) | `addr=aion1y8lrrhap2j3xzcntlp2qgm7jyudhhm2t80lxzx hrp=aion bytes=20 · valid=yes tampered=no` |
| 35 | [Binary Varint & Amino Codec (std/binary)](../docs/binary-encoding.html) | [38_binary_codec.ao](38_binary_codec.ao) | `wire_bytes=19 u=300 s=-42 · field1=r/demo/bank field2=1000` |
| 36 | [Persistent Merkle AVL Tree & Proofs (std/avl)](../docs/merkle-avl-tree.html) | [39_merkle_avl.ao](39_merkle_avl.ao) | `v1=1000 v2=1250 size=4 · proof_ok=1 forged=0 steps=2` |
| 37 | [Zero-Overhead C FFI](../docs/c-ffi.html) | [13_c_ffi.ao](13_c_ffi.ao) | `42 123` |
| 38 | [Capability-Isolated On-Disk SQLite (std/sqlite)](../docs/sqlite-dir.html) | [43_sqlite_dir.ao](43_sqlite_dir.ao) | `sqlite_dir total=800 integrity=ok` |
| 39 | [C ABI Library Export (export "C" / --buildmode=c-shared)](../docs/c-abi-export.html) | [44_c_abi_export.ao](44_c_abi_export.ao) | `c_abi net=99750 can_debit=1` |
| 40 | [Capability Tickets & Sandbox (OS / IO / Dir / Rand)](../docs/capabilities.html) | [10_capabilities.ao](10_capabilities.ao) | `seeded roll_sum(42) = 8 · 01_hello.ao exists = 1` |
| 41 | [CoW Value Semantics & Scoped with mut](../docs/cow-and-with-mut.html) | [11_cow_and_with_mut.ao](11_cow_and_with_mut.ao) | `len(a)=2 len(b)=3 · accts[0].balance=150` |
| 42 | [Checked Arithmetic, i8..u64, f64 & wrap_add](../docs/checked-math.html) | [12_checked_math.ao](12_checked_math.ao) | `widen_sum(200, 55) = 255 · wrap_add(INT64_MAX, 1) = -9223372036854775808 · f64(0.1+0.2) = 0.30000000000000004` |
| 43 | [Pure-Aion Tensors (std/ml)](../docs/tensors.html) | [09_tensors.ao](09_tensors.ao) | `c[0,0]=4 c[1,1]=8 argmax_row1=0` |

## Rebuild & Verify All Examples

```bash
make -C src build && python3 scripts/build_by_example.py
```
