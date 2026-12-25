# Aion Specification Conformance Suite (`eval/conformance/`)

This directory contains executable conformance tests mapped 1-to-1 to [`SPEC.md`](../../SPEC.md) sections `§1`–`§8` and executed automatically by [`src/conformance_test.go`](../../src/conformance_test.go) as part of `go test -C src -count=1 ./...` (and CI on Linux and macOS).

## Coverage Map

| Spec Section | Positive Tests (`pass`) | Compile-Time Rejections (`fail`) | Runtime Traps (`fail_trap`) |
| :--- | :--- | :--- | :--- |
| **§1 Lexical & Precedence** | `s01_pass_lexical_precedence.ao` | `s01_fail_int_overflow_lit.ao` (`E001`), `s01_fail_nesting_depth.ao` (`E001`), `s01_fail_unknown_escape.ao` (`E001`) | — |
| **§2 Types, Generics, ADT, Interfaces, `Ref[T]`** | `s02_pass_types_generics_adt_iface.ao` | `s02_fail_non_exhaustive_match.ao` (`E208`), `s02_fail_missing_iface_method.ao` (`E209`), `s02_fail_recursive_value_struct.ao` (`E200`), `s02_fail_map_key_type.ao` (`E200`) | — |
| **§3 Arithmetic, Shifts, Casts, Determinism** | `s03_pass_arith_casts_wrap.ao`, `s03_pass_exact_numbers.ao`, `s03_pass_evaluation_order.ao` | `s03_fail_lossy_conversion.ao` (`E200`), `s03_fail_lossy_mixed_float.ao` (`E200`), `s03_fail_inexact_constant.ao` (`E200`), `s03_fail_f32_literal_range.ao` (`E200`) | `s03_fail_trap_i64_overflow.ao`, `s03_fail_trap_u8_underflow.ao`, `s03_fail_trap_div_zero.ao`, `s03_fail_trap_min_div_neg1.ao`, `s03_fail_trap_shift_oob.ao` |
| **§4 Declarations, Scoping, Control Flow, `defer`** | `s04_pass_scoping_control_defer.ao`, `s04_pass_defer_loop_switch_break.ao`, `s04_pass_go_shapes.ao` | `s04_fail_dup_var_same_block.ao` (`E200`), `s04_fail_error_dropped.ao` (`E319`), `s04_fail_immutable_assign.ao` (`E103`), `s04_fail_nested_assign_immutable.ao` (`E103`), `s04_fail_missing_return.ao` (`E200`), `s04_fail_main_signature.ao` (`E200`), `s04_fail_builtin_name_call.ao` (`E200`) | `s04_fail_trap_recursion_limit.ao` |
| **§5 Memory Model, MVS, CoW, `with`, `region`, `!Send`** | `s05_pass_mvs_cow_with_region.ao` | `s05_fail_use_after_move.ao` (`E101`), `s05_fail_mut_alias.ao` (`E102`), `s05_fail_scoped_escape.ao` (`E105`), `s05_fail_ref_non_send.ao` (`E112`), `s05_fail_move_in_loop.ao` (`E101`), `s05_fail_closure_mut_param.ao` (`E200`), `s05_fail_closure_copy_changed.ao` (`E320`) | `s05_fail_trap_nil_ref.ao`, `s05_fail_trap_ref_exclusivity.ao` |
| **§6 Capabilities, `--strict-caps`, `pure func`** | `s06_pass_caps_pure.ao` | `s06_fail_cap_forge.ao` (`E107`), `s06_fail_strict_caps_ambient.ao` (`E107`), `s06_fail_pure_impure.ao` (`E106`), `s06_fail_secret_shared_object.ao` (`E109`), `s06_fail_secret_to_c.ao` (`E109`) | — |
| **§7 Contracts, Prover, Certs, Proof-Opt** | `s07_pass_contracts_cert_opt.ao`, `s07_pass_rules_nopanic_decreases.ao` | `s07_fail_precondition_static.ao` (`E301`), `s07_fail_postcondition_static.ao` (`E302` + counterexample), `s07_fail_invariant_static.ao` (`E308`), `s07_fail_struct_rule_static.ao` (`E301`), `s07_fail_nopanic_unproven.ao` (`E314`), `s07_fail_nopanic_calls_plain.ao` (`E314`), `s07_fail_nopanic_function_value.ao` (`E314`), `s07_fail_decreases_false.ao` (`E315`), `s07_fail_inline_proof_assert.ao` (`E301`), `s07_fail_inline_invariant.ao` (`E308`) | `s07_fail_trap_runtime_contract.ao`, `s07_fail_trap_struct_rule.ao`, `s07_fail_trap_struct_rule_mut.ao` |
| **§8 Packages, `mut` Boundary, Dep Certs** | `s08_pass_pkg_import_and_cert.ao` (+ `E306` missing-cert check) | `s08_fail_mut_boundary.ao` (`E104`), `s08_fail_type_without_package.ao` (`E318`) | — |
| **§9 Ghost/Lemmas, `@secret` Non-Interference, Contracts & Resource Invariants** | `s09_pass_ghost_lemmas.ao`, `s09_pass_secret_boundaries.ao`, `s09_pass_iface_closure_resource_inv.ao` | `s09_fail_ghost_interference.ao` (`E306`), `s09_fail_secret_direct_leak.ao` (`E109`), `s09_fail_secret_branch_leak.ao` (`E109`) | — |

## Running

```bash
go test -C src -count=1 -v -run TestSpec .
```

Every `pass` and `fail_trap` program is compiled and executed under **three** configurations:
1. Default (`--proof-opt` enabled)
2. `--no-proof-opt` (all runtime checks retained; output must match identically)
3. AddressSanitizer + UndefinedBehaviorSanitizer (`ASan` + `UBSan`; zero sanitizer errors and `0` Perceus RC leaks enforced)
