# Aion Language Syntax Reference

This page documents the **Aion surface syntax** implemented by `aionc` ([src/lexer.go](src/lexer.go), [src/parser.go](src/parser.go), [src/checker.go](src/checker.go), [src/prover.go](src/prover.go), [src/codegen_c.go](src/codegen_c.go), [src/codegen_gno.go](src/codegen_gno.go)).

Aion uses a **Go/Gno-evolved surface syntax** with zero-GC scoped borrows, capability tickets, inline proofs, and `emit-gno` lowering. Legacy v0.1 forms (`fn`, `->`, `let`, `while`, `borrow`, `sink`, `@pure`, `@kernel`, `[D: dim]`) remain accepted for backward compatibility.

---

## 1. Quick Taste (v0.2)

```aion
package main

type Vault struct {
    balance i64
    limit   i64
}

func deposit(mut v Vault, amt i64) i64
    requires v.balance >= 0 && amt >= 0 && v.balance + amt <= v.limit
    ensures  result >= 0 && result <= v.limit
{
    v.balance = v.balance + amt
    return v.balance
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

pure func quad_loss[D dim](x Tensor[f32, D]) f32 {
    var acc f32 = 0.0
    var i i64 = 0
    for i < D {
        acc += 0.5 * x[i] * x[i]
        i++
    }
    return acc
}
```

---

## 2. File Structure, Packages & Imports

Every `.ao` file starts with a `package` declaration, optional `import` declarations, and top-level `type ... struct` and `func` declarations (no globals, no macros, no classes).

```aion
package main

import "std/ml"             // resolves to src/stdlib/ml (or $AION_STDLIB/ml)
import "../../packages/nn"  // resolves relative to the importing file; qualifier = last segment ("nn")
```

- A multi-file package is every `*.ao` file in a directory, all declaring `package <dir_name>`.
- Calls into an imported package are qualified: `ml.cosine_lr_schedule(...)`, `nn.lm4_loss(...)`.
- Imported packages are pinned via `--dep-cert <pkg.cert.json>` (Truss model: callers verify the SHA-256 package certificate instead of re-proving dependency bodies).

---

## 3. Grammar Overview (EBNF)

```ebnf
File        := "package" Ident Import* Decl*
Import      := "import" StringLit

Decl        := StructDecl | ExternFn | FnDecl
StructDecl  := "type" Ident "struct" "{" StructField* "}"
StructField := Ident ":"? Type

ExternFn    := "extern" StringLit ("func" | "fn") Ident "(" ParamList? ")" RetType?
FnDecl      := FnAttr? ("func" | "fn") Ident DimParams? "(" ParamList? ")" RetType?
               Contract* Block
FnAttr      := "pure" | "kernel" | "@" Ident
RetType     := "->"? Type

DimParams   := "[" DimGroup ("," DimGroup)* ","? "]"
DimGroup    := Ident ("," Ident)* ":"? "dim"

ParamList   := ParamGroup ("," ParamGroup)* ","?
ParamGroup  := ("@" Ident)? PassMode? Ident ("," Ident)* ":"? Type
PassMode    := "mut" | "move" | "borrow" | "sink"

Type        := ("@" Ident)? ("Tensor" "[" Ident ("," Ident)* "]" | Ident)

Contract    := ("requires" | "ensures") Expr

Block       := "{" Stmt* "}"
Stmt        := Ident ":=" Expr
             | ("var" | "let") Ident (":"? Type)? "=" Expr
             | LValue ("=" | "+=" | "-=") Expr
             | LValue ("++" | "--")
             | "return" Expr
             | "if" Expr Block ("else" (IfStmt | Block))?
             | ("for" | "while") Expr ("invariant" Expr)* Block
             | "region" Ident Block
             | Expr

LValue      := Ident | Ident "." Ident | Ident "[" Expr ("," Expr)* "]"
StructLit   := Ident "{" (StructInit ("," StructInit)* ","?)? "}"
StructInit  := (Ident ":")? Expr
CallArg     := ("mut" | "move" | "borrow" | "sink")? Expr
CallExpr    := Ident "(" (CallArg ("," CallArg)* ","?)? ")"
FieldExpr   := Expr "." Ident
IndexExpr   := Ident "[" Expr ("," Expr)* "]"
```

- **Comments:** `// line comment`
- **Literals:** integers (`42`), floats (`1.0`, `1e-6`, `2.5e3`), strings (`"/tmp/ckpt.safetensors"`), struct literals (`Vault{balance: 100, limit: 500}` or positional `Vault{100, 500}`).
- **Operators (precedence low → high):**
  1. `||`
  2. `&&`
  3. `==`, `!=`, `<`, `<=`, `>`, `>=`
  4. `+`, `-`
  5. `*`, `/`, `%`
  6. unary `-`
  7. postfix `.field`, calls `f(...)`, indexing `t[i, j]`, struct literals `T{...}`

---

## 4. Types

| Type | Meaning |
| :--- | :--- |
| `i8`, `i16`, `i32`, `i64` | Signed fixed-width integers (checked trapping arithmetic by default) |
| `u8`, `u16`, `u32`, `u64` | Unsigned fixed-width integers (explicit `wrap_add`/`wrap_sub`/`wrap_mul` available) |
| `f32` / `f64` | 32-bit / 64-bit IEEE-754 floats (compiled with `-ffp-contract=off`) |
| `bool` | Boolean (`true`, `false`, comparisons, `&&`, `\|\|`, `!`) |
| `str` | UTF-8 RC-managed string |
| `[]T` | Copy-on-Write RC slice (`[]u8`, `[]i64`, `[]MyStruct`, `[]Ref[Node]`, etc.) |
| `Map[K, V]` | Deterministically sorted Copy-on-Write RC map |
| `Ref[T]` | Perceus-RC heap reference (`new(T{...})`, `nil`, `is_nil(r)`) |
| `type T struct { ... }` | Composite value type (passed by pointer in C/Gno when `mut`) |
| `type E enum { ... }` | Tagged sum type checked with exhaustive `match` |
| `type I interface { ... }` | Structural interface lowered to Perceus-RC fat pointers |
| `OS`, `IO`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `Exec`, `GPU` | Non-forgeable capability tickets rooted in `func main(os OS)` |
| `Tensor[f32, D1, ...]` | Rank 1–4 RC-owned float32 tensor with symbolic dims (experimental) |
| `Tensor[bf16, D1, ...]` / `Tensor[i32, D1, ...]` | Rank 1–4 bfloat16 / int32 tensors (experimental) |

---

## 5. Memory Model (Zero GC, No `'a` Lifetimes)

- **Bindings:**
  - `x := expr` (or `let x = expr`) — immutable binding.
  - `var x i64 = expr` (or `var x = expr`) — mutable binding.
- **Parameter & call-site pass modes:**
  - *(default / omitted)* — scoped read-only borrow (cannot mutate fields or tensor elements → `E103_IMMUTABLE_MUT`).
  - `mut x` — scoped exclusive mutable borrow (aliasing forbidden within a call → `E102_MUT_ALIAS`; immutable bindings rejected → `E103_IMMUTABLE_MUT`; cross-package mutation must be explicit `mut` on a mutable binding → `E104_MUT_BOUNDARY`). For `struct` parameters, `mut` passes a pointer so field writes persist in the caller.
  - `move x` *(v0.1 alias: `sink x`)* — moves ownership into the callee (subsequent use → `E101_USE_AFTER_MOVE`).
- **Lexical arenas:** `region name { ... }` scopes step allocations with O(1) teardown and Perceus static RC (`aion_live_allocs == 0` checked at process exit).

---

## 6. Function Modifiers, Inline Proofs & `gnoprove` Bridge

### Function Modifiers
- `pure func` *(v0.1: `@pure fn`)* — side-effect-free function eligible for reverse-mode autodiff (`grad_x`, `value_and_grads`) and emitted as `// @ pure` in `emit-gno`.
- `kernel func` *(v0.1: `@kernel fn`)* — hardware-agnostic compute kernel lowered to C, MLIR `linalg.generic`, Apple Metal MSL (with parallel threadgroup tree-sum reductions), and Huawei Ascend BiShengIR HIVM.
- `extern "C" func` *(v0.1: `extern "C" fn`)* — zero-overhead C FFI declaration (`~2.6 ns/call`).

### Tier-1 Built-in Prover (`aionc check`)
- `requires <expr>` — precondition checked statically at call sites (`E301_CONTRACT_VIOLATION`) and guarded at runtime.
- `ensures <expr>` — postcondition checked against pre-state parameter values + `result` (`E302_POSTCONDITION_UNPROVEN` with concrete counterexample).
- `invariant <expr>` — loop invariant on `for`/`while` checked by induction (base case + inductive step → `E308_INVARIANT_UNPROVEN`) and retained with `!cond` after the loop.

The built-in prover ([src/prover.go](src/prover.go)) supports interval bounds, relational linear inequalities (`total >= warmup + 1`, `n_q >= n_kv`), path-sensitive `if` branches (including early-return `!cond` fallthrough), inductive loop invariants, `i64` struct fields (`v.balance`, `v.limit`) with modular post-state field summaries, and certified `ensures` composition across packages.

### Tier-2 `gnoprove` Bridge (`aionc emit-gno`)
`aionc emit-gno <file.ao>` lowers Aion code to `gofmt`-clean `.gno` ready for [`ltzmaxwell/gnoprove`](https://github.com/ltzmaxwell/gnoprove) (Viper/Silicon + Z3):
- `mut v Vault` → `v *Vault` + `// @ preserves owns(v.balance) && owns(v.limit)`
- `v Vault` (default read-only) → `v *Vault` + `// @ preserves reads(v.balance) && reads(v.limit)`
- `pure func` → `// @ pure`
- `requires` / `ensures` / `for ... invariant` → `// @ requires`, `// @ ensures`, `// @ invariant`

---

## 7. Built-In Functions

| Category | Builtins |
| :--- | :--- |
| **Math & casts** | `sqrt(x)`, `rsqrt(x)`, `exp(x)`, `log(x)`, `cos(x)`, `sin(x)`, `pow(a, b)`, `f32(x)`, `f64(x)`, `i64(x)` |
| **Strings & slices** | `len(x)`, `make([]T, n)`, `push(mut s, v)`, `append(s, v)`, `str_eq`, `str_cmp`, `str_concat`, `str_slice`, `str_find`, `str_byte`, `i64_to_str`, `str_to_i64`, `str_to_bytes`, `bytes_to_str` |
| **Maps & RC refs** | `make(Map[str, i64])`, `make(Map[str, str])`, `map_set`, `map_get`, `map_has`, `map_del`, `map_keys`, `new(T{...})`, `nil`, `is_nil(r)` |
| **Crypto, IO & TCP** | `sha256_hex(s)`, `ed25519_pubkey(seed_hex)`, `ed25519_sign(seed_hex, msg)`, `ed25519_verify(pub, msg, sig)`, `args_len()`, `args_get(i)`, `file_exists`, `file_read_text`, `file_append_line`, `file_len`, `file_read_bytes`, `tcp_listen`, `tcp_port`, `tcp_accept`, `tcp_read`, `tcp_write`, `tcp_close`, `print_str`, `print_i64`, `print_f32`, `print_byte` |
| **Tensors** | `tensor_f32(v0, ...)`, `tensor_zeros_f32(d0, ...)`, `tensor_zeros_i32(d0, ...)`, `tensor_to_bf16(t)`, `tensor_to_f32(t)`, `print_tensor(t)` |
| **Linear algebra** | `matmul(a, b)` *(compile-time symbolic shape check `E204`)*, `matmul_f32(a, b, M, K, N)` *(Accelerate BLAS / Metal GPU / differentiable)* |
| **Autodiff** | `grad_x(fn, args...) Tensor[f32, ...]`, `value_and_grads(fn, n_wrt, args..., mut g0, ..., mut g_{n_wrt-1}) f32` |
| **Checkpoints & data** | `tensor_save_f32(path, t)`, `tensor_load_f32(path, n)`, `tensor_save_bf16(path, t)`, `safetensors_save(path, k0, t0, ...)`, `safetensors_load_f32(path, key)`, `shard_len_u16(path)`, `shard_load_u16(path, off, count)` |

---

## 7b. Go/Gno Systems Extensions (v0.4 — M25–M30)

- **Bitwise & booleans:** `&`, `|`, `^`, `<<`, `>>`, unary `!`, `true`, `false`, RC-safe `break` and `continue`.
- **Struct methods & `defer`:** `func (v mut Vault) deposit(amt i64) i64` / `a.deposit(150)` (borrow-checked with `E103_IMMUTABLE_MUT` + inline contracts + `emit-gno` method emission) and dynamic LIFO `defer`.
- **Generic RC slices & multi-return:** `[]MyStruct`, `[]MyEnum`, `[]Ref[Node]` with automatic `aion_struct_<S>_{inc,dec}`; multi-return `func parse(s str) (i64, str)`, destructuring `v, err := ...`, blank discard `_` (releasing discarded RC values).
- **Perceus-RC heap structs:** `Ref[T]` with `new(T{...})`, `nil`, `is_nil(x)`, `x == nil`, recursive tree deallocation (`0` leaks), and `E103_IMMUTABLE_MUT` on immutable `Ref[T]` field mutation.
- **Structural interfaces:** `type Store interface { get(k str) i64; put(k str, v i64) i64 }` lowered to Perceus-RC fat pointers `{void* self, const AionVTable* vt}` with static `E209_MISSING_METHOD` verification and `0` leaks.
- **Standard library (`src/stdlib/`):** 51 pure-Aion packages including `std/strings`, `std/bytes`, `std/collections`, `std/encoding`, `std/encoding/json`, `std/http`, `std/net`, `std/fs`, `std/exec`, `std/sync`, `std/crypto`, `std/hash`, `std/binary`, `std/avl`, `std/tls` (experimental), and `std/ml`.
- **Scoped projections:** `with [mut] v := target { ... }` lends a non-escaping scoped view into a field or container element.

---

## 8. Compiler Diagnostics (`--json`)

| Code | Meaning |
| :--- | :--- |
| `E001_PARSE_ERROR` | Syntax error |
| `E100_UNBOUND_VAR` | Undefined identifier |
| `E101_USE_AFTER_MOVE` | Use of variable moved by `move` / `sink` |
| `E102_MUT_ALIAS` | Mutable aliasing in the same call |
| `E103_IMMUTABLE_MUT` | Mutation of immutable binding, read-only struct field, or read-only tensor |
| `E104_MUT_BOUNDARY` | Implicit or escalated `mut` across a package boundary |
| `E200_TYPE_ERROR` | Unknown struct or struct field |
| `E204_SHAPE_MISMATCH` | Symbolic tensor inner-dim mismatch in `matmul` |
| `E205_NOT_A_TENSOR` | Indexing a non-tensor value |
| `E206_RANK_MISMATCH` | Index count disagrees with declared tensor rank |
| `E207_DTYPE_MISMATCH` | Tensor dtype mismatch (e.g. `i32` vs `f32`) |
| `E208_NON_EXHAUSTIVE_MATCH` | `match` omits one or more `enum` variants without `_` wildcard |
| `E209_MISSING_METHOD` | Concrete type does not structurally implement an `interface` method |
| `E300_AD_TARGET` | Invalid `grad_x` / `value_and_grads` target or args |
| `E301_CONTRACT_VIOLATION` | Call always violates callee's `requires` |
| `E302_POSTCONDITION_UNPROVEN` | `ensures` refuted with concrete counterexample |
| `E303_CERT_STALE` / `E304` / `E305` / `E306` | Dependency/file certificate stale, invalid, unproven, or missing |
| `E308_INVARIANT_UNPROVEN` | Loop `invariant` fails base case or inductive step |
| `E401` / `E402` / `E403` | `port-eval` numeric mismatch, count mismatch, or RC leak |

---

## 9. CLI Reference (`aionc`)

```sh
aionc check [--json] [--emit-cert out.cert.json] [--dep-cert dep.cert.json]... <file.ao | pkg_dir>
aionc verify-cert [--dep-cert dep.cert.json]... <file.ao | pkg_dir> <cert.json>
aionc run <file.ao>
aionc build [--blas] [--target=metal] [--c-src f.c] [--dep-cert dep.cert.json]... -o <bin> <file.ao>
aionc emit-mlir [--target=ascend] [--dep-cert dep.cert.json]... <file.ao>
aionc emit-metal [--dep-cert dep.cert.json]... <file.ao>
aionc emit-gno [--dep-cert dep.cert.json]... <file.ao>
aionc port-eval [--tol 1e-5] [--blas] [--json] [--dep-cert c.json]... [--py-arg a]... <file.ao> <ref.py>
```
