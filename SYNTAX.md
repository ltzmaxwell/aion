# Aion Language Syntax Quick Reference (`SYNTAX.md`)

> **Authoritative Specification:** [`SPEC.md`](SPEC.md) is the single authoritative specification of Aion's core language, semantics, collected EBNF grammar (`Appendix A`), diagnostics, and conformance suite (`eval/conformance/`). For a Go Spec / Memory Model alignment matrix, see [`docs/GO_ALIGNMENT.md`](docs/GO_ALIGNMENT.md); for runnable Go-vs-Aion snippets, see [`docs/DIFFERENCES_FROM_GO.md`](docs/DIFFERENCES_FROM_GO.md).

Aion uses a **Go/Gno-familiar flat surface syntax** with zero-GC Perceus RC, explicit `mut` / `move` / capability boundaries, inline SMT- and Viper-backed contracts, and native C11 codegen. Pre-`v0.1` legacy aliases (`fn`, `->`, `let`, `while`, `borrow`, `sink`, `@pure`) have been removed (`SPEC.md §1.5`).

---

## 1. Quick Taste

```aion
package main

/* Non-nesting block comments and // line comments are both supported. */
const MaxLimit i64 = 1_000_000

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

## 2. Lexical Elements, Packages & Imports

- **Comments:** Line comments `// ...` and non-nesting block comments `/* ... */` (`SPEC.md §1.1`).
- **Literals:** Decimal, `0x`/`0X` hex, `0b`/`0B` binary, and `0o`/`0O` octal integers with Go 1.13+ `_` digit separators; `f32`/`f64` floats with optional `_` separators and exponent; UTF-8 char literals (`'a'`, `'\n'`, `'\0'`, `'\xHH'`, `'\uXXXX'`, `'\UHHHHHHHH'`) yielding `i64`; double-quoted and raw backtick `` `...` `` strings.
- **File layout:** Optional `package <name>` (mandatory in multi-file packages, matching directory basename), `import "<path>"` or `import ( ... )`, and top-level `const`, `[@derive(...)] type ... struct`, `[@derive(...)] enum` / `type ... enum`, `type ... interface`, `func` / methods / `lemma`, `export "C" [may_abort] func`, and `extern "C" func` declarations (no mutable globals, no `init()`, no macros).
- **Package qualification:** Everything from an imported package is qualified with its package name: `pkg.Fn(...)`, `pkg.Const`, `http.Request`, `[]http.Request`, `http.Request{...}`, `pkg.Mode.Fast(2)`. Uppercase `A`–`Z` is public; lowercase is package-private (`E316_PRIVATE_NAME`).
- **Modules (`aion.mod` / `aion.lock`):** `module`, `aion`, `certs auto|manual`, `caps strict`, `replace <prefix> => <path>`, `require <module> <ref> [git_url]`.

---

## 3. Core Grammar Overview (EBNF)

*(Condensed cheat sheet — see [`SPEC.md Appendix A`](SPEC.md#appendix-a-complete-collected-ebnf-grammar) for the complete machine-verified EBNF grammar.)*

```ebnf
SourceFile  = [ "package" ident ] { ImportDecl } { TopDecl } .
ImportDecl  = "import" ( string_lit | "(" { string_lit } ")" ) .

TopDecl     = ConstDecl
            | [ "@" "derive" "(" ident { "," ident } [ "," ] ")" ] ( StructDecl | EnumDecl )
            | InterfaceDecl
            | ExternFnDecl
            | DefFnDecl .
ConstDecl   = "const" ( ConstSpec | "(" { ConstSpec } ")" ) .
StructDecl  = "type" ident [ TypeParams ] "struct" "{" { StructField } "}" { "invariant" "(" ident ")" Expr } .
EnumDecl    = ( "enum" ident [ TypeParams ] | "type" ident [ TypeParams ] "enum" ) "{" { EnumVariant } "}" .
InterfaceDecl = "type" ident "interface" "{" { "Send" [ ";" ] | IfaceMethod [ ";" ] } "}" .
ExternFnDecl  = [ "ghost" ] [ "@" ident | "pure" ] [ "ghost" ] "extern" string_lit "func" ident "(" [ ParamList ] ")" [ RetSpec ] { Contract } .
DefFnDecl     = [ "ghost" ] [ "@" ident | "pure" ] [ "ghost" ] [ "export" string_lit [ "may_abort" ] ]
                ( "func" | "lemma" ) [ Receiver ] ident [ TypeParams ]
                "(" [ ParamList ] ")" [ RetSpec ] { Contract } Block .

Receiver    = "(" [ "mut" ] ident [ "mut" ] [ ":" ] Type ")" .
TypeParams  = "[" TypeParam { "," TypeParam } [ "," ] "]" .
ParamList   = ParamGroup { "," ParamGroup } [ "," ] .
ParamGroup  = [ "@" "secret" ] [ "ghost" ] [ PassMode ] ident ( ":" | { "," ident } ) Type .
PassMode    = "mut" | "move" .
RetSpec     = Type | "(" ResultItem { "," ResultItem } [ "," ] ")" .
Contract    = ( "requires" | "ensures" | "preserves" | "decreases" ) Expr
            | "nopanic" [ "if" Expr ] | "may_abort" .

Block       = "{" { Stmt } "}" .
Stmt        = [ "@" "secret" | "ghost" ] ident ":=" Expr
            | ident { "," ident } ( ":=" | "=" ) Expr { "," Expr }
            | [ "@" "secret" | "ghost" ] "var" ident [ Type ] "=" Expr
            | ConstDecl
            | Expr ( "=" | "+=" | "-=" | "*=" | "/=" | "%=" | "&=" | "|=" | "^=" | "<<=" | ">>=" ) Expr
            | Expr ( "++" | "--" )
            | "return" [ Expr { "," Expr } ]
            | "if" Expr Block [ "else" ( IfStmt | Block ) ]
            | "for" Expr { ( "invariant" | "decreases" ) Expr } Block
            | "for" [ ident [ "," ident ] ":=" ] "range" Expr { ( "invariant" | "decreases" ) Expr } Block
            | "switch" [ Expr ] "{" { ( "case" Expr { "," Expr } | "default" ) ":" { Stmt } } "}"
            | "match" Expr "{" { MatchArm } "}"
            | "with" [ "mut" ] ident ":=" Expr Block
            | "region" ident Block
            | "ghost" Block
            | "defer" Stmt
            | "break" | "continue"
            | Expr .
```

- **Operators (precedence, low → high, see `SPEC.md §1.3`):**
  1. `==>` *(right-associative logical implication)*
  2. `??` *(right-associative lazy `Option[T]` coalesce)*
  3. `||` *(short-circuit OR)*
  4. `&&` *(short-circuit AND)*
  5. `==`, `!=`, `<`, `<=`, `>`, `>=`
  6. `|`
  7. `^`
  8. `&`
  9. `<<`, `>>` *(checked shifts in `[0, 64)`)*
  10. `+`, `-` *(checked trapping)*
  11. `*`, `/`, `%` *(checked trapping)*
  12. unary `-`, `!`; postfix `.field`, `(...)`, `[i]`, `[lo:hi]`, `T{...}`, `[]T{...}`, `?` *(error/Option propagation)*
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
| `[N]T` | Fixed-size value array (`N >= 0`, bounded at `65,536`B per array / `131,072`B per function) |
| `[]T` | Copy-on-Write Perceus-RC slice: `make([]T, n)`, `[]T{a, b}` |
| `Map[K, V]` | Deterministically sorted Copy-on-Write Perceus-RC map |
| `Ref[T]`, `Weak[T]`, `IdMap` | Perceus-RC heap reference (`new(T{...})`, runtime exclusivity, `!Send`), cycle-breaking `Weak(r)` / `w.Value()`, and deterministic identity map (`!Send`) |
| `Option[T]`, `Result[T, E]`, `Unit` | Prelude sum/unit types with `?` propagation, `??` coalesce, and `zero[T]()` generic zero helper |
| `Chan[T]`, `Mutex[T]` | Typed concurrency handles (`T` must be `Send`; formal happens-before in `SPEC.md §5.9`) |
| `struct`, `enum`, `interface` | Value records (`@derive(Json, Debug)`, `invariant (x)`), tagged sum types (exhaustive `match`), structural interfaces (`Send`, method contracts) |
| `func(...)`, `scoped func(...)` | Escaping RC closures (`E320_CLOSURE_COPY_CHANGED` guard) and stack-allocated non-escaping callbacks (`E105_SCOPED_ESCAPE`) |
| `u8x16`, `u8x32`, `f32x4`, `i32x4` | Fixed-width portable SIMD vector types (`simd_*` built-ins) |
| `OS`, `IO`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, `Exec` | Non-forgeable capability tickets rooted in `func main(os OS) i64` |
| `Tensor[...]`, `GPU` *(experimental)* | Experimental accelerator/ML types outside the core |

---

## 5. Memory, Capabilities, Concurrency & Verification Summary

- **Bindings:** `:=` is immutable (`E103_IMMUTABLE_MUT` on write); `var` is mutable; duplicate names in the same block are rejected (`E200_TYPE_ERROR`); unused variables (`E200_TYPE_ERROR`) and ignored errors (`E319_ERROR_DROPPED`) are refused.
- **Pass modes:** default read-only borrow; `mut` for exclusive in-place mutation (`E102_MUT_ALIAS` on overlap, `E104_MUT_BOUNDARY` across packages); `move` for ownership transfer (`E101_USE_AFTER_MOVE`).
- **Scoped views & arenas:** `with [mut] v := target { ... }` locks the owner statically (and acquires `Ref[T]` borrow locks at runtime); `region name { ... }` allocates small RC objects (`<= 4096`B aligned / `4064`B payload) in escape-safe bump slabs.
- **Concurrency & happens-before (`SPEC.md §5.8`–`§5.9`):** `!Send` (`E112_THREAD_UNSAFE_CAPTURE`) prevents unsynchronized shared mutable state across threads; `Spawn`, `Chan[T]` (buffered & unbuffered handover), `Mutex[T]`, `Clock.timer_schedule`/`timer_cancel`, and atomic Perceus RC establish exact happens-before edges.
- **Capabilities, purity & secrets (`SPEC.md §6`):** `--strict-caps` / `caps strict` / `func main(os OS)` enforce a fail-closed allowlist (`E107_CAPABILITY_MISSING`); `pure func` forbids impure effects transitively (`E106_IMPURE_EFFECT`); `@secret` enforces static non-interference (`E109_SECRET_FLOW_LEAK`).
- **Contracts, Viper Tier-2 & check elision (`SPEC.md §7`):** `requires`, `ensures` (`result`, `r0`/`r1`, `old(...)`), `preserves`, `invariant`, `decreases`, `proof_assert`, `ghost`, `lemma`, and `nopanic` (`E314_NOPANIC_UNPROVEN`) discharge via `aion-lia-smt-v2` + Z3 + native Viper IVL (`--viper`) into Ed25519-signable `.cert.json` certificates. Proven bounds/overflow/div-by-0/invariant/struct-rule checks are elided by default (`--no-proof-opt` to disable; `--viper-opt` for Tier-2 elision).
- **C ABI (`SPEC.md §8.5`):** `export "C" [may_abort] func ...` builds C-callable static/shared libraries (`--buildmode=c-archive|c-shared`) with fail-closed ABI typing (`E215_C_EXPORT_TYPE`), allocation-free ingress contract validation (`E216_C_EXPORT_CONTRACT`), and default `nopanic`.

---

## 6. CLI Quick Reference (`aionc`)

Run `aionc --help` for full help.

```sh
# Core commands (SPEC.md)
aionc check [--json] [--report] [--strict-caps] [--viper] [--viper-opt] [--emit-cert out.json] [--sign-cert k.key] [--dep-cert dep.json]... <target>
aionc verify-cert [--viper] [--pubkey k.pub] [--offline] [--min-obligations N] [--dep-cert dep.json]... <target> <cert.json>
aionc cert keygen [-o <prefix>] | export-gnosight <cert.json>
aionc run [--strict-caps] [--no-proof-opt] [--report-elided] <file.ao> [-- args...]
aionc build [--strict-caps] [--no-proof-opt] [--atomic-rc] [--asan|--tsan] [--buildmode=c-archive|c-shared] [--c-src f.c] -o <out> <target>
aionc test [-v] [--json] [--cover] [--timeout 5m] <pkgdir...>
aionc init [dir]
aionc version
aionc fmt [--check] <path...>
aionc expand <file.ao>
aionc doc <pkgdir>
aionc audit <target>
aionc sandbox [--allow-caps=...] [--dir|--dir-ro ...] [--allow-net ...] <file.ao>
aionc mcp-sandbox [--allow-caps=...] [--dir|--dir-ro ...]
aionc emit-c <file.ao>
aionc emit-smt <file.ao>
aionc emit-vpr <file.ao>
aionc emit-gno <file.ao>
aionc viper-doctor | viper-setup | viper-daemon start|status|stop
aionc prove-assist <file.ao>
aionc lsp
aionc mod init <module> | get <module>@<ref> | tidy | graph <target> | verify <target>
aionc store clean
aionc clean [dir]

# Experimental commands & flags (unaudited)
aionc sim [--seeds 1..N] [--drop-bps N] [--shrink] <file.ao>
aionc port-eval <spec>
aionc emit-mlir | emit-metal | emit-cuda | emit-ssa <file.ao>
aionc build --target=metal -o <bin> <file.ao>
```

For the complete diagnostic code table, collected EBNF grammar, and normative semantics, see [`SPEC.md`](SPEC.md).
