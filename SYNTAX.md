# Aion Language Syntax Quick Reference (`SYNTAX.md`)

> **Authoritative Specification:** [`SPEC.md`](SPEC.md) is the single authoritative specification of Aion's core language, semantics, diagnostics, and conformance suite (`eval/conformance/`). This page is a concise syntax cheat sheet matching `SPEC.md`.

Aion uses a **Go/Gno-familiar flat surface syntax** with zero-GC Perceus RC, explicit `mut` / capability boundaries, inline SMT-backed contracts, and native C11 codegen. Older aliases (`fn`, `->`, `let`, `while`, `borrow`, `sink`, `@pure`) remain accepted for backward compatibility.

---

## 1. Quick Taste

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

func main(os OS) i64 {
    out := os.io()
    var v Vault = Vault{balance: 100, limit: 500}
    _ = out.println("bal=" + i64_to_str(deposit(mut v, 50)) + " sum=" + i64_to_str(sum_to(10)))
    return 0
}
```

---

## 2. File Structure, Packages & Imports

- Every `.ao` file declares `package <name>`, optional `import "<path>"` statements, and top-level `const`, `type ... struct`, `enum` / `type ... enum`, `type ... interface`, `func` / methods, and `extern "C" func` declarations (no mutable globals, no macros).
- A multi-file package is all non-test `*.ao` files in a directory sharing `package <dir_name>`.
- Everything from an imported package is written with the package name: `pkg.Fn(...)`, `pkg.Const`, and types too: `http.Request`, `[]http.Request`, `http.Request{...}`, `pkg.Mode.Fast(2)`.
- Project modules use `aion.mod` (`module`, `aion`, `certs auto|manual`, `caps strict`, `replace <prefix> => <path>`).

---

## 3. Core Grammar Overview (EBNF)

```ebnf
File        := ("package" Ident)? Import* Decl*
Import      := "import" StringLit

Decl        := ConstDecl | StructDecl | EnumDecl | IfaceDecl | ExternFn | FnDecl
ConstDecl   := "const" (ConstSpec | "(" ConstSpec* ")")
StructDecl  := "type" Ident TypeParams? "struct" "{" StructField* "}" StructInv*
EnumDecl    := ("enum" Ident TypeParams? | "type" Ident TypeParams? "enum") "{" Variant* "}"
IfaceDecl   := "type" Ident "interface" "{" IfaceMethod* "}"
ExternFn    := "extern" StringLit "func" Ident "(" ParamList? ")" RetSpec?
FnDecl      := ("pure")? "func" Recv? Ident TypeParams? "(" ParamList? ")" RetSpec?
               Contract* Block

Recv        := "(" Ident "mut"? Type ")"
TypeParams  := "[" TypeParam ("," TypeParam)* ","? "]"
ParamList   := ParamGroup ("," ParamGroup)* ","?
ParamGroup  := PassMode? Ident ("," Ident)* Type
PassMode    := "mut" | "move" | "borrow" | "sink"
RetSpec     := Type | "(" Type ("," Type)+ ")"
Contract    := ("requires" | "ensures" | "decreases") Expr
             | "nopanic" ("if" Expr)?
             ; "decreases" also stands on a loop; see SPEC.md §7.1 for what it proves

Block       := "{" Stmt* "}"
Stmt        := Ident ":=" Expr
             | Ident ("," Ident)+ (":=" | "=") CallExpr
             | "var" Ident Type? "=" Expr
             | ConstDecl
             | LValue ("=" | "+=" | "-=") Expr
             | LValue ("++" | "--")
             | "return" Expr ("," Expr)*
             | "if" Expr Block ("else" (IfStmt | Block))?
             | "for" Expr ("invariant" Expr | "decreases" Expr)* Block
             | "for" (Ident ("," Ident)? ":=")? "range" Expr ("invariant" Expr | "decreases" Expr)* Block
             | "switch" Expr? "{" ("case" Expr ("," Expr)* ":" Stmt* | "default" ":" Stmt*)* "}"
             | "match" Expr "{" MatchArm* "}"
             | "with" "mut"? Ident ":=" Expr Block
             | "region" Ident Block
             | "defer" Stmt
             | "break" | "continue"
             | Expr

LValue      := Ident (("." Ident) | "[" Expr "]")*
SliceLit    := "[" "]" Type "{" (Element ("," Element)* ","?)? "}"
Element     := Expr | "{" ... "}"   ; the inner type name may be left out for a struct or slice
```

- **Operators (precedence, low → high, see `SPEC.md §1.3`):**
  1. `==>` *(right-associative logical implication)*
  2. `??` *(right-associative Option coalesce)*
  3. `||` *(short-circuit OR)*
  4. `&&` *(short-circuit AND)*
  5. `==`, `!=`, `<`, `<=`, `>`, `>=`
  6. `|`
  7. `^`
  8. `&`
  9. `<<`, `>>` *(checked shifts in `[0, 64)`)*
  10. `+`, `-` *(checked trapping)*
  11. `*`, `/`, `%` *(checked trapping)*
  12. unary `-`, `!`; postfix `.field`, `(...)`, `[i]`, `[lo:hi]`, `T{...}`, `[]T{...}`, `?`
  Unparenthesized mixes of levels 6–11 whose grouping differs from Go (`+ - | ^` below `* / % << >> &`) are refused with `E001_PARSE_ERROR` (e.g. `a + 1 << 2`, `a & 1 << 3`, `a | b ^ c`); add parentheses.
- A postfix may follow a literal directly: `"abc"[1:2]`, `[]i64{1}[0]`, `P{X: 1}.X`. It starts on the line where the value ends; only `.field` may start the next line.
- In a header (`if`, `for`, `switch`, `match`, `with`) and in contracts, a struct literal needs parentheses: `if (P{X: 1}).X == 1 { ... }`.

---

## 4. Types

| Type | Meaning |
| :--- | :--- |
| `i8`, `i16`, `i32`, `i64` | Checked signed fixed-width integers (trapping overflow/div-by-0) |
| `u8`, `u16`, `u32`, `u64` | Checked unsigned fixed-width integers (`wrap_add`/`wrap_sub`/`wrap_mul` for modular math) |
| `f32`, `f64` | IEEE-754 floats (`-ffp-contract=off`) |
| `bool` | `true` / `false` |
| `str` | Perceus-RC UTF-8 string |
| `[]T` | Copy-on-Write Perceus-RC slice: `make([]T, n)`, `[]T{a, b}` |
| `Map[K, V]` | Deterministically sorted Copy-on-Write Perceus-RC map |
| `Ref[T]` | Perceus-RC heap reference (`new(T{...})`, `nil`, `is_nil(r)`), runtime exclusivity, `!Send` |
| `Chan[T]`, `Mutex[T]` | Typed concurrency handles (`T` must be `Send`) |
| `struct`, `enum`, `interface` | Value records, tagged sum types (exhaustive `match`), structural fat-pointer interfaces |
| `func(...)`, `scoped func(...)` | Escaping RC closures and stack-allocated non-escaping callbacks |
| `OS`, `IO`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `Exec` | Non-forgeable capability tickets rooted in `func main(os OS) i64` |
| `Tensor[...]`, `GPU` *(experimental)* | Experimental accelerator/ML types outside the core |

---

## 5. Memory, Capabilities & Contracts Summary

- **Bindings:** `:=` is immutable (`E103_IMMUTABLE_MUT` on write); `var` is mutable; duplicate names in the same block are rejected (`E200_TYPE_ERROR`).
- **Pass modes:** default read-only borrow; `mut` for exclusive in-place mutation (`E102_MUT_ALIAS` on overlap, `E104_MUT_BOUNDARY` across packages); `move` for ownership transfer (`E101_USE_AFTER_MOVE`).
- **Scoped views & arenas:** `with [mut] v := target { ... }` locks the owner statically (and acquires `Ref[T]` borrow locks at runtime); `region name { ... }` allocates small RC objects in escape-safe bump slabs.
- **Capabilities & purity:** `--strict-caps` / `caps strict` enforces a fail-closed allowlist (`E107_CAPABILITY_MISSING`); `pure func` forbids impure effects transitively (`E106_IMPURE_EFFECT`).
- **Contracts & check elision:** `requires`, `ensures` (`result`, `r0`/`r1`, `old(...)`), `invariant`, `proof_assert` discharge via `aion-lia-smt-v2` + optional Z3 into `.cert.json`. Proven bounds/overflow/div-by-0/invariant checks are elided by default (`--no-proof-opt` to disable).
- **`nopanic`:** the function never stops the program; proven, or refused with `E314_NOPANIC_UNPROVEN` (`SPEC.md` §7.1).

---

## 6. CLI Quick Reference (`aionc`)

Run `aionc --help` for full help.

```sh
# Core commands (SPEC.md)
aionc check [--json] [--report] [--strict-caps] [--emit-cert out.json] [--dep-cert dep.json]... <target>
aionc verify-cert [--min-obligations N] [--dep-cert dep.json]... <target> <cert.json>
aionc run [--strict-caps] [--no-proof-opt] [--report-elided] <file.ao> [-- args...]
aionc build [--strict-caps] [--no-proof-opt] [--atomic-rc] [--c-src f.c] -o <bin> <file.ao>
aionc test [-v] [--json] <pkgdir...>
aionc sandbox [--allow-caps=...] [--dir|--dir-ro ...] [--allow-net ...] <file.ao>
aionc mcp-sandbox [--allow-caps=...] [--dir|--dir-ro ...]
aionc emit-smt <file.ao>
aionc emit-gno <file.ao>
aionc lsp
aionc mod graph <target>
aionc clean [dir]

# Experimental commands & flags (unaudited)
aionc sim [--seeds 1..N] [--drop-bps N] [--shrink] <file.ao>
aionc emit-mlir <file.ao>
aionc emit-metal <file.ao>
aionc emit-cuda <file.ao>
aionc emit-ssa <file.ao>
aionc build --target=metal -o <bin> <file.ao>
```

For the complete diagnostic code table and normative semantics, see [`SPEC.md`](SPEC.md).
