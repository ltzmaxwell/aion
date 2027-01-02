# Aion Language Specification (`SPEC.md`)

**Status:** Core Specification (`v0.1-core`). Rules may still change; every breaking change gets a migration note.  
**Authoritative Reference Implementation:** `aionc` (`src/internal/syntax/`, `src/internal/checker/`, `src/internal/ir/`, `src/internal/prover/`, `src/internal/codegen/cgen/`, `src/internal/codegen/gnogen/`, `src/internal/viperemit/`, `src/internal/cert/`, `src/internal/sandbox/`, `src/pkg.go`, `src/mod_lock.go`)  
**Go Alignment Matrix:** [`docs/GO_ALIGNMENT.md`](docs/GO_ALIGNMENT.md) · **Executable Go Diffs:** [`docs/DIFFERENCES_FROM_GO.md`](docs/DIFFERENCES_FROM_GO.md)  
**Executable Conformance Suite:** [`eval/conformance/`](eval/conformance/) driven by [`src/conformance_test.go`](src/conformance_test.go) (`go test -C src -count=1 ./...`)

This document is the **single authoritative specification** of the Aion core language. Every rule in sections `§1`–`§8` is verified against the compiler by the automated conformance suite under normal builds, `--no-proof-opt`, and AddressSanitizer + UndefinedBehaviorSanitizer (`ASan` + `UBSan`), and cross-checked across all seven tools in [`docs/RULE_TABLE.md`](docs/RULE_TABLE.md).

### Notation (EBNF)

Grammar productions in this specification use Extended Backus-Naur Form (EBNF), following the Go Language Specification conventions:

```text
Production  = production_name "=" [ Expression ] "." .
Expression  = Term { "|" Term } .
Term        = Factor { Factor } .
Factor      = production_name | token [ "…" token ] | Group | Option | Repetition .
Group       = "(" Expression ")" .
Option      = "[" Expression "]" .
Repetition  = "{" Expression "}" .
```

Productions are expressions constructed from terms and operators in increasing precedence: `|` alternation, `()` grouping, `[]` option (0 or 1 times), `{}` repetition (0 to *n* times). Lexical tokens are enclosed in double quotes `""`; `a … b` denotes the set of characters from `a` through `b` inclusive; `/* … */` notes prose constraints.

---

## §1 Lexical Structure, Precedence & Parser Limits

### §1.1 Source Encoding, Comments, Identifiers & Tokens
- Source files use UTF-8 encoding with the `.ao` extension; a leading UTF-8 byte order mark (`U+FEFF`) is ignored.
- Whitespace (`' '`, `'\t'`, `'\r'`, `'\n'`) separates tokens. Statements are terminated by grammar boundaries and newlines (semicolons are optional inside `const (...)`, `struct`, `enum`, and `interface` bodies, and are not statement separators in blocks); there are no preprocessor macros.
- As in Go, a value ends with its line. A line that starts with `[` does not index the value above: it is refused (`E001_PARSE_ERROR`), unless it starts a slice literal `[]T{...}`. A line that starts with `(` starts a new statement.
- Line comments begin with `//` and extend to the end of the line. General (block) comments begin with `/*` and end at the first `*/` (non-nesting); an unclosed `/*` is rejected (`E001_PARSE_ERROR`). As in Go, a block comment containing a newline acts as a line break, and one without a newline acts as whitespace.
- Identifiers are ASCII (`_` or `A`–`Z` or `a`–`z`, followed by zero or more `_`, `A`–`Z`, `a`–`z`, `0`–`9`); `_` is the blank identifier. Keywords (`package`, `import`, `const`, `type`, `struct`, `enum`, `interface`, `func`, `pure`, `extern`, `export`, `ghost`, `lemma`, `var`, `return`, `if`, `else`, `for`, `range`, `switch`, `case`, `default`, `match`, `break`, `continue`, `defer`, `with`, `region`, `mut`, `move`, `scoped`, `requires`, `ensures`, `preserves`, `invariant`, `decreases`, `nopanic`, `may_abort`, `forall`, `exists`, `in`, `where`, `true`, `false`, `nil`) are recognized in their syntactic positions.

```ebnf
ascii_letter = "A" … "Z" | "a" … "z" .
decimal_digit = "0" … "9" .
binary_digit = "0" | "1" .
octal_digit = "0" … "7" .
hex_digit = "0" … "9" | "A" … "F" | "a" … "f" .
ident = ( ascii_letter | "_" ) { ascii_letter | decimal_digit | "_" } .
```

### §1.2 Literals
- **Integer literals:** Decimal (`0`, `42`), hexadecimal (`0xFF`, `0X10`), binary (`0b1010`, `0B11`), or explicit octal (`0o755`, `0O10`), with optional Go-style `_` digit separators (`1_000_000`, `0x_FF_00`, `0b_1010`, `0o_755`). Leading zeros on decimal integers (`0755`, `0_7`) and misplaced `_` separators (`1__0`, `1_`, `0x_`, `0b12`, `0o8`) are rejected (`E001_PARSE_ERROR`).
  - Values fitting in signed `i64` (`0 .. 9223372036854775807`, plus `-9223372036854775808` via unary `-`) default to `i64`.
  - Values in `2^63 .. 2^64 - 1` are marked unsigned and may only initialize or assign `u64` targets (`E200_TYPE_ERROR` for narrower/signed types).
  - Literals exceeding `2^64 - 1` (or `-x` below `INT64_MIN`) are rejected at parse time with `E001_PARSE_ERROR`.
- **Floating-point literals:** Decimal with fractional part and/or exponent (`1.0`, `1e-6`, `2.5e3`), with optional `_` separators between digits (`3.14_15`, `1_0.2_5e+1_0`); `_` adjacent to `.`, `e`/`E`, or sign (`1_.5`, `1._5`, `1e_2`) is rejected (`E001_PARSE_ERROR`).
  - A float literal without a declared type is an `f32`.
  - A negated zero float literal (`-0.0`) yields IEEE-754 negative zero; write `0.0` for positive zero.
- **String literals:** Double-quoted (`"..."`), single-line, supporting escapes as in Go: `\n`, `\r`, `\t`, `\a`, `\b`, `\f`, `\v`, `\"`, `\\`, one byte as `\xNN` or `\NNN` (octal), and one character as `\uNNNN` or `\UNNNNNNNN`; any other escape is rejected (`E001_PARSE_ERROR`).
- **Text in back quotes** (`` `...` ``) stands for itself: it has no escapes and may go over several lines. As in Go, a `\r` in it is dropped.
- **Character / byte literals:** Single-quoted (`'A'`, `'\n'`, `'\''`, `'\0'`, `'\377'`, `'\xHH'`, `'\uHHHH'`, `'\UHHHHHHHH'`, or a single valid UTF-8 rune) evaluate to integer code-point values; UTF-16 surrogates (`0xD800`..`0xDFFF`), values above `0x10FFFF`, `\"`, and invalid UTF-8 bytes are rejected (`E001_PARSE_ERROR`).
- **Boolean literals:** `true`, `false`.
- **After a literal:** an index, a cut or a field may follow a literal directly, as it follows a name: `"abc"[1:2]`, `[]i64{1, 2}[0]`, `P{X: 1}.X`, `Pair[i64]{A: 1, B: 2}.B`, `make([]i64, 3)[1]`, `new(P{X: 1}).X`. Parentheses around the literal change nothing.
- **Struct literals before a body:** where a `{` starts a body (after `if`, `for`, `switch`, `match`, `with`, and in contracts), a struct literal needs parentheses, as in Go: `if (P{X: 1}).X == 1 { ... }`. Without them it is refused (`E001_PARSE_ERROR`). A slice literal needs none.

```ebnf
int_lit = decimal_lit | binary_lit | octal_lit | hex_lit .
decimal_lit = "0" | ( "1" … "9" ) [ [ "_" ] decimal_digits ] .
binary_lit = "0" ( "b" | "B" ) [ "_" ] binary_digits .
octal_lit = "0" ( "o" | "O" ) [ "_" ] octal_digits .
hex_lit = "0" ( "x" | "X" ) [ "_" ] hex_digits .
decimal_digits = decimal_digit { [ "_" ] decimal_digit } .
binary_digits = binary_digit { [ "_" ] binary_digit } .
octal_digits = octal_digit { [ "_" ] octal_digit } .
hex_digits = hex_digit { [ "_" ] hex_digit } .

float_lit = decimal_digits "." decimal_digits [ decimal_exponent ]
          | decimal_digits decimal_exponent .
decimal_exponent = ( "e" | "E" ) [ "+" | "-" ] decimal_digits .

string_lit = interpreted_string_lit | raw_string_lit .
interpreted_string_lit = "\"" { /* single-line UTF-8 char or Go escape */ } "\"" .
raw_string_lit = "`" { /* any UTF-8 char except backtick; '\r' dropped */ } "`" .
char_lit = "'" ( /* single valid UTF-8 rune, '\0', or Go rune escape */ ) "'" .
bool_lit = "true" | "false" .
```

### §1.3 Operator Precedence & Associativity
From **lowest** (`1`) to **highest** (`12`) precedence, matching `src/internal/syntax/parser.go` and `src/internal/syntax/precedence.go`:

| Level | Operators | Associativity | Notes |
| :---: | :--- | :--- | :--- |
| 1 | `==>` | Right | Short-circuiting logical implication (`!(a) \|\| b`) |
| 2 | `??` | Right | The value in an `Option`, or else the right side (§4.5) |
| 3 | `\|\|` | Left | Short-circuiting logical OR |
| 4 | `&&` | Left | Short-circuiting logical AND |
| 5 | `==`, `!=`, `<`, `<=`, `>`, `>=` | Left | Comparisons (bind looser than bitwise ops) |
| 6 | `\|` | Left | Bitwise OR |
| 7 | `^` | Left | Bitwise XOR |
| 8 | `&` | Left | Bitwise AND |
| 9 | `<<`, `>>` | Left | Checked bit shifts |
| 10 | `+`, `-` | Left | Checked additive operators |
| 11 | `*`, `/`, `%` | Left | Checked multiplicative operators |
| 12 | unary `-`, `!`; postfix `.f`, `(...)`, `[...]`, `[lo:hi]`, `T{...}`, `?` | Prefix / Postfix | Highest precedence |

> **Precedence note:** Unlike C, bitwise and shift operators (`|`, `^`, `&`, `<<`, `>>`) bind **tighter** than comparisons (`==`, `!=`, `<`, ...), so `x & 3 == 0` parses as `(x & 3) == 0`. Among levels 6–11, any unparenthesized expression whose parse tree differs from Go's two left-associative levels (`+`, `-`, `|`, `^` below `*`, `/`, `%`, `<<`, `>>`, `&`) is refused with `E001_PARSE_ERROR`: specifically, left child `+`/`-` under `&`/`<<`/`>>`, or right child `^`/`+`/`-` under `|`, `+`/`-` under `^`/`&`/`<<`/`>>`, `<<`/`>>`/`*`/`/`/`%` under `&`, or `*`/`/`/`%` under `<<`/`>>`. Pairs that cross levels 6–11 where Go differs now distinguish themselves only by refusal; write parentheses (for example `(a + 1) << 2` or `a + (1 << 2)`). Compound assignments such as `x <<= a + b` group the whole right-hand side as in Go.

### §1.4 Parser Nesting Limit
- Expression and block nesting depth is bounded at `maxParseDepth = 256`. Exceeding this limit fails cleanly with `E001_PARSE_ERROR` (never crashing the compiler).

### §1.5 Canonical Go-Style Syntax (Removed Legacy Aliases)
Canonical syntax uses `func`, `:=` / `var`, `for`, `move`, and `pure func` (with no `->` return arrow and default read-only borrow). Removed pre-`v0.1` prototype spellings (`fn`, `->`, `let`, `while`, `borrow`, `sink`, `@pure`) are rejected by the parser with `E001_PARSE_ERROR` migration diagnostics pointing to their canonical replacements. Ordinary local variables named `fn`, `let`, `while`, `borrow`, or `sink` remain valid identifiers in expressions and statements (such as `fn(x)`, `let := 1`, `while++`, `f(borrow - 1)`, `f(sink[0])`), except in the ambiguous parameter position `func f(borrow T)` / `func f(sink T)` (and `f(borrow x)` / `f(sink x)` where followed by an argument-starting token), which is rejected with a migration diagnostic rather than silently re-parsed.

---

## §2 Types & Values

```ebnf
Type          = SliceType | ArrayType | FuncType | NamedType .
SliceType     = "[" "]" Type .
ArrayType     = "[" ( int_lit | ident ) "]" Type .
FuncType      = [ "scoped" ] "func" "(" [ FuncTypeParam { "," FuncTypeParam } [ "," ] ] ")" [ FuncTypeRet ] [ FuncTypeSpecs ] .
FuncTypeSpecs = { ( "requires" | "ensures" ) Expr } . /* only in named function parameter types */
FuncTypeParam = [ ident [ ":" ] ] Type . /* named fixed-array param requires ":" (a: [4]i64) */
FuncTypeRet   = "(" [ Type { "," Type } [ "," ] ] ")" | Type .
NamedType     = ( "Chan" | "Mutex" ) "[" Type "]" [ ResourceInv ]
              | [ ident "." ] ident [ TypeArgs ] .
TypeArgs      = "[" TypeArg { "," TypeArg } [ "," ] "]" .
TypeArg       = int_lit | Type .
ResourceInv   = "invariant" "(" ident ")" Expr .
TypeParams    = "[" TypeParam { "," TypeParam } [ "," ] "]" .
TypeParam     = "const" ident [ int_type ]
              | ident [ ":" TypeBound { "+" TypeBound } | "any" | "comparable" ] .
int_type      = "i8" | "i16" | "i32" | "i64" | "u8" | "u16" | "u32" | "u64" .
TypeBound     = [ ident "." ] ident .
```

### §2.1 Primitive Types & Type Identity
| Type | Representation | Notes |
| :--- | :--- | :--- |
| `i8`, `i16`, `i32`, `i64` | Two's-complement signed integers (8/16/32/64-bit) | Checked trapping arithmetic by default |
| `u8`, `u16`, `u32`, `u64` | Unsigned integers (8/16/32/64-bit) | Checked trapping arithmetic by default |
| `f32`, `f64` | IEEE-754 binary32 / binary64 | Compiled with `-ffp-contract=off` |
| `bool` | Boolean (`true` / `false`) | Logical operators and conditions. Not a number: conditions, `!`, `&&`, `\|\|`, `==>` and `assert` take only a `bool`, and no number type converts to or from it (`E200_TYPE_ERROR`) |
| `str` | Perceus-RC UTF-8 byte sequence (`AionStr`) | Immutable value; `len(s)` is byte length; `str_cmp(a, b)` compares the bytes and gives `-1`, `0` or `1`; `a < b`, `<=`, `>` and `>=` compare the same way |
| `u8x16`, `u8x32`, `f32x4`, `i32x4` | Fixed-width SIMD vectors (16/32-byte aligned) | Value-semantic `Send` vectors operated on by `simd_*` built-ins |

- **Type identity:** Declared `struct`, `enum`, and `interface` types have nominal identity scoped to their defining package (two packages declaring a type of the same name define distinct types; there are no user-defined type aliases in core). Built-in composite types (`[]T`, `[N]T`, `Map[K, V]`, `Ref[T]`, `Weak[T]`, `Chan[T]`, `Mutex[T]`, `func(...)`) have structural identity over their element/parameter/return types and normalized constant array lengths `N`.

### §2.2 Composite, Generic & Reference Types
- **Slices (`[]T`):** Copy-on-Write Perceus-RC dynamic arrays created with `make([]T, n)`, or with the elements written out: `[]T{a, b, c}`, and `[]T{}` for none. Negative length or `cap * sizeof(T)` overflow traps at runtime. Indexing `s[i]` is bounds-checked (`0 <= i < len(s)`). Sub-slicing `s[lo:hi]` clamps bounds and produces a fresh slice. `cap(s)` is the number of elements the storage has room for, at least `len(s)` and equal to it for a mapped file (`mmap_bytes`). It needs no ticket and may be used in `pure` functions, but not in `@kernel` ones. Two slices with equal elements may have different capacities.
  - **Slice literals:** the elements are computed from left to right, and each must fit `T` as in a store (§4.3). Where `T` is a struct or a slice, its name may be left out: `[]P{{X: 1}, {X: 2}}`, `[][]i64{{1, 2}, {}}`. There are no element positions (`{0: a}`).
- **Fixed-Size Stack Arrays (`[N]T`):** Value-semantic fixed-length stack arrays where `N` is a non-negative integer literal or top-level `const` (`0 <= N <= 65536` and total estimated byte size `<= 65536`, overflow-checked; structs/enums embedding arrays are also capped at `65536` bytes and total stack-array frame budget per function is capped at `131072` bytes; larger sizes fail with `E200_TYPE_ERROR`). Constructed with `[N]T{e0, ..., e_{N-1}}` (exact count `N`) or zero-initialized `[N]T{}` (only when `T` is zero-initializable). Copying retains Perceus-RC elements; dropping releases them. `len(a)` is compile-time constant `N`; indexing `a[i]` is bounds-checked (`0 <= i < N`, elidable when proven); sub-slicing `a[lo:hi]` clamps bounds and returns a fresh heap-owned `[]T` slice copy (never borrows stack memory); `for i, x := range a` iterates `0..N-1`; `==`/`!=` compares element-wise when `T` supports `==`. Arrays of capability tickets fail with `E107_CAPABILITY_FORGE`; arrays of `IdMap` fail with `E200_TYPE_ERROR`; `[N]T` is `!Send` iff `T` is `!Send` (`E112_THREAD_UNSAFE_CAPTURE`). Viper, SMT-LIB2, and Lean 4 explicitly refuse functions using `[N]T`.
- **Maps (`Map[K, V]`):** Copy-on-Write Perceus-RC ordered maps (`make(Map[K, V])`). Keys are maintained in **canonical deterministic sorted order** (`map_keys` always returns sorted keys). `K` is `str`, `bool`, any integer type, or a struct whose fields are all of these (`E200_TYPE_ERROR` otherwise); a `@secret` field is refused too, since looking up a key would reveal it. Strings are ordered by their bytes, `false` comes before `true`, and structs are ordered by the first field that differs.
- **Structs (`type Name struct { field Type ... }`):** Product value types with positional or named construction (`T{a: 1, b: 2}`, `T{1, 2}`, or `T{}` when every field has a zero value). Structs may declare type-level invariants (`invariant (x) <expr>`).
- **Tagged Enums (`enum Name { Unit, Tagged(T) }` or `type Name enum { ... }`):** Disjoint sum types with zero or one payload per variant, constructed via `Name.Variant` or `Name.Variant(val)`. Inspected with exhaustive `match` (`E208_NON_EXHAUSTIVE_MATCH`).
  - **Zero-value safety:** An enum whose first variant has no payload (such as `Option[T]`, whose first variant is `None`) keeps that variant as its zero value. An enum whose first variant carries a payload (such as `Result[T, E]`), and any struct holding one by value, has no zero value: omitting such a field in a struct literal, `make([]T, n)` with `n != 0`, and `make(Mutex[T])` without an initial value are refused (`E200_TYPE_ERROR`). For such a type `V`, `map_get(m, k)` on a missing key stops (`"map key not found"`), `mutex_get` on a `nil` `Mutex[V]` stops (`"nil Mutex[T] dereference"`), and `chan_recv`/`chan_try_recv`/`chan_recv_timeout` on `Chan[V]` must bind a fresh immutable pair `v, ok := ...` or discard the value with `_, ... = ...` (`E200_TYPE_ERROR` otherwise); reading `v` when `ok` is `false` stops (`"use of uninitialized enum value"`). An invalid enum tag returned or written through a `mut` or `Ref` argument by `extern "C"` (or reaching `match`/`?`) stops (`"invalid enum tag"`).
- **Structural Interfaces (`type Name interface { method(...) Ret }`):** Fat pointers `{self, vtable}` managed by Perceus RC. Only structs and `Ref[Struct]` satisfy an interface (not enums, numbers, slices, or other non-structs: `E209_MISSING_METHOD`; `Weak[T]` is a built-in struct). A plain struct `T` satisfies an interface only when every required method resolves to a non-`mut` value-receiver method `func (x T) ...`; if any required method has a `mut` or `Ref[T]` receiver, `Ref[T]` is required (`E209_MISSING_METHOD`), matching Go's `*T` method-set rule. A type cannot declare the same method on both `T` and `Ref[T]`, user type names cannot start with `Ref_`, and interface names cannot be the reserved constraint names `any`, `comparable`, or `Send` (`E200_TYPE_ERROR`). Interface method parameters accept the same pass modes (`mut`, `move`, default read-only) as regular functions; a method may have several results, taken with `a, b := v.Get(k)` and named `r0`, `r1` in its `ensures`; missing methods fail statically with `E209_MISSING_METHOD` and incompatible method signatures fail with `E200_TYPE_ERROR`. Interface methods may declare `pure` (`E106_IMPURE_EFFECT` if violated), `nopanic` (`E314_NOPANIC_UNPROVEN` if violated), and `requires`/`ensures`/`preserves` contracts. A capability-bearing concrete type cannot satisfy an interface whose method returns a function value without taking a capability parameter (`E107_CAPABILITY_VIOLATION`), preventing hidden capability capture behind interface erasure.
  - **Interface-to-Interface Upcasting:** A value of interface `B` may convert to interface `A` (`var a A = b`, call arguments, returns, container stores) whenever `B` structurally provides every method of `A` with matching signatures, `pure`/`nopanic` guarantees, `Send` compatibility (a non-`Send` interface cannot upcast to a `Send` interface, `E112_THREAD_UNSAFE_CAPTURE`; a `Send` interface may upcast to a non-`Send` interface), and Liskov behavioral contract refinement (`requires` contravariance and `ensures` covariance, `E301_CONTRACT_VIOLATION`); missing methods fail with `E209_MISSING_METHOD`. Upcasting uses zero-allocation static vtable projection with exact Perceus RC on `self` and preserves `nil` (`nil` `B` becomes `nil` `A`; a non-`nil` `B` holding a `nil` `Ref[S]` remains non-`nil` as `A`).
  - **`Send` Interfaces (`type Name interface { Send; ... }`):** An interface declaring the `Send` marker is thread-safe (`Send`) and may cross `Spawn.run`, `thread_spawn`, `Chan[T]`, `Mutex[T]`, and `[T: Send]` bounds. A concrete type `C` satisfies a `Send` interface only if `C` itself is `Send` (never `Ref[T]`, `Weak[T]`, `IdMap`, `Rand`, non-`Send` interfaces, or structs/containers holding them) and none of the interface's methods on `C` take a `mut` or `Ref[C]` receiver (`E112_THREAD_UNSAFE_CAPTURE`); interior mutability must use `Mutex[State]` with a value receiver. Its boxed `self` is immutable after construction and uses atomic Perceus RC whenever concurrency is reachable (`§5.1`).
  - An interface value may be compared with `nil`, not with another interface value. One that holds a `nil` `Ref` is not `nil`, as in Go.
  - A `Ref` that is `nil` may stand behind an interface, as in Go: a method with a `Ref[T]` receiver runs, and one with a `T` receiver stops with `"nil Ref[T] dereference"`. For the second kind the prover asks that the `Ref` is not `nil` where it becomes an interface.
- **Heap References (`Ref[T]`):** Perceus-RC heap-allocated struct pointers created with `new(T{...})` (`T` must be a struct: `E200_TYPE_ERROR`), nullable with `nil`, tested via `is_nil(r)` or `r == nil`. Dereferencing `nil` traps at runtime (`"nil Ref[T] dereference"`). Protected by the runtime Law of Exclusivity (`§5.5`) and marked `!Send` (`§5.8`). A `Ref[T]` supports only `==` / `!=` against another `Ref[T]` or `nil` (identity, `bool` result). Ordering, arithmetic, numeric or string conversion (`i64(r)`, `i64_to_str(r)`), and passing a `Ref[T]` to any builtin slot that is not a heap reference fail with `E200_TYPE_ERROR`: a heap address differs per run and must never reach consensus. Likewise, number conversions (`i8`..`u64`, `f32`, `f64`) accept only numbers and `bool`, never a slice, map, `IdMap`, `Ref`, closure, interface or `str`.
- **Weak References (`Weak[T]`):** A built-in struct that points to a heap object without keeping it alive, for links that go back: child to parent, entry to cache. `Weak(r)` makes one from a `Ref[T]`; `w.Value()` returns the `Ref[T]`, or `nil` once the object is gone. `Weak[T]{}`, an unset field and `Weak(nil)` with a known type (`Weak[T](nil)`) point to nothing, so `Value()` gives `nil`.
  - **When the object is gone:** at the moment its last `Ref[T]` is dropped: a variable at the end of its block or when another value is assigned to it. An object that only an expression holds goes away between its last use there and the end of the block; name it in a variable when the moment matters. Every build mode agrees. While the `Ref[T]` that `Value()` returned is held, the object stays, so keep it in a variable: `p := w.Value()`, `if p != nil { ... }`.
  - `Value()` may answer differently from one call to the next, so a contract, `proof_assert` or `pure` function cannot call it (`E106_IMPURE_EFFECT`), and the prover never takes two answers to be equal. Both calls are `nopanic`.
  - A `Weak[T]` can be held wherever a struct can: fields, slices, map values, enums, closures. It is `!Send`, and has no `==`: compare the two `Value()`s. Its insides are private and it takes no further methods. `emit-gno` and `--viper` refuse a function that uses it, naming `Weak[T]`.
- **Identity Maps (`IdMap`):** Copy-on-Write Perceus-RC maps from heap objects to `i64` by **object identity**: `var m IdMap = idmap_new()`, `idmap_put(mut m, r, v)` (inserts or overwrites, returns the entry count), `v, ok := idmap_get(m, r)` (`(i64, bool)`; `(0, false)` if absent or `nil`), `idmap_len(m)`. Two distinct `Ref[T]` with equal field values are distinct keys; the same object reached through any path is one key. Keys MUST be heap references (`Ref[T]`, otherwise `E200_TYPE_ERROR`); a `nil` key in `idmap_put` traps. Each entry holds an RC reference to its key, so a key's address is never freed or reused while it is in the map; dropping the map releases its keys in insertion order. `IdMap` is `!Send`.
  - **Determinism rule:** an `IdMap` exposes no iteration and no way to read or derive an address; every observable result (`idmap_get`, `idmap_len`, release order) depends only on which objects were inserted and in what order, never on memory layout.
  - An `IdMap` value accepts no conversion, comparison, ordering, arithmetic or use as a condition, cannot be passed to builtins other than `idmap_*`, and cannot be a slice/map/channel element (all `E200_TYPE_ERROR`); `idmap_put` requires a variable or field, not a call result. `emit-gno` rejects programs using `IdMap`.
- **Concurrency Primitives (`Chan[T]`, `Mutex[T]`):** Typed object-capability handles backed by checked generational runtime tables. Their element type `T` MUST be `Send` (`E112_THREAD_UNSAFE_CAPTURE`).
  - `chan_send(ch, v)` waits for room and gives 0. `chan_try_send(ch, v)` does not wait: 1 is sent, 0 full.
  - Sending on a closed channel stops the program (`"send on closed channel"`), also when the send was already waiting, and so does a second `chan_close` (`"close of closed channel"`), as in Go. A `nil` channel stops nothing: a send gives -1, and a receive ends at once.
  - `make(Chan[T], n)` has room for `n` values. Without `n`, or with 0, a `chan_send` ends only when its value is taken, as in Go; `chan_try_send` then needs a thread that waits in `chan_recv` or `chan_recv_timeout`, not in `chan_select`. A negative `n` stops the program, and so does waiting on a channel, with no time limit, once every other thread has ended. Threads that wait for each other wait for ever; Go would stop.
- **Function Values (`func(P...) R` and `scoped func(P...) R`):** First-class closures. Escaping `func(...)` closures are Perceus-RC heap-allocated; `scoped func(...)` closures are stack-allocated and statically barred from escaping (`E105_SCOPED_ESCAPE`). Both may be `nil`, also the zero value, and may be compared with `nil` only; calling `nil` traps (`"nil function value call"`).
  - A function type and a closure may have several results, `func(i64) (i64, str)`. They are taken with `a, b := f(1)`, `a, b = f(1)` or `return f(1)`; using them as one value, or for a type parameter, is refused (`E200_TYPE_ERROR`). In an `ensures` they are `r0`, `r1`, and so on.
- **Compile-Time Generics & Constrained Bounds:** Functions, structs, and enums support type parameters (`[T, U]`, Go-style `[T any, K comparable]`, or colon-bounded `[T: Bound]` and composite `[T: A + B]`) and integer const parameters (`[const N i64]`). Generics are monomorphized at compile time with zero boxing overhead. Type arguments after a name that is not generic are refused (`E200_TYPE_ERROR`): `f[str](3)`, `P[str]{A: 1}`, `len[str](s)`.
  - **Bounds:** Each bound is either a built-in constraint (`any`, `comparable` matching `==`/`!=`, or `Send` enforcing thread safety with `E112_THREAD_UNSAFE_CAPTURE`) or a visible declared interface (`Reader`, `io.Reader`). Unknown or non-interface bounds are rejected statically even on uninstantiated templates (`E200_TYPE_ERROR`; private cross-package interfaces fail with `E316_PRIVATE_NAME`).
  - **Behavioral Refinement:** Instantiating `[T: I]` with concrete type `C` checks method presence (`E209_MISSING_METHOD`), exact parameter/return signatures (`E200_TYPE_ERROR`), `pure` (`E106_IMPURE_EFFECT`), `nopanic` (`E314_NOPANIC_UNPROVEN`), and Liskov contract refinement (`requires` contravariance and `ensures` covariance, `E301_CONTRACT_VIOLATION`; also verified by Viper `--viper`). The prover does **not** inject total-order mathematical axioms for user-defined ordering interfaces or IEEE-754 floats (`NaN`).
  - **Monomorphization Termination:** Recursive or nested generic instantiation depth is capped at `64` (`E200_TYPE_ERROR`), rejecting infinite expansion such as `f[T] -> f[Box[T]]`.
  - A method of a generic type names the type's parameters in its receiver, by position and with names of its own, as in Go: `func (p Pair[X, Y]) First() X`; `_` for one it does not use. A type there (`Pair[i64, Y]`), another count, and type parameters of the method itself are refused (`E200_TYPE_ERROR`).
  - When a generic function call omits type arguments, type parameters are inferred in three passes: typed arguments first, then float-literal expressions (defaulting to `f32`), then untyped integer-literal expressions (defaulting to `i64`); the first binding for each parameter wins.
- **Safe Generic Zero Value (`zero[T]()`):** Built-in pure, `nopanic` polymorphic zero constructor returning the canonical zero value of concrete or monomorphized type `T` (`0`, `0.0`, `false`, `""`, empty owned `[]T` / `Map[K, V]` / `IdMap`, `nil` `Ref[T]` / `Weak[T]` / `Chan[T]` / `Mutex[T]` / interface / `func`, recursively zero-initialized structs, `[N]T` arrays, and tag-0 enums). `zero[T]()` shares the canonical zero-initializability predicate with `[N]T{}` and **statically rejects**:
  - Any type `T` containing a capability ticket at any nesting depth (`E107_CAPABILITY_FORGE`).
  - Any type `T` whose zero value constructs a struct (directly, nested, inside a non-empty `[N]T`, or in variant 0 of an enum) carrying a struct invariant, an empty enum with no variants, or any type without a zero value (such as an enum whose first variant carries a payload like `Result[T, E]`, or a struct / non-empty `[N]T` holding one) (`E200_TYPE_ERROR`).
  - `@secret` fields inside `zero[T]()` retain their secret taint (`E109_SECRET_FLOW_LEAK` if leaked without `declassify`).
  - A user-declared `func zero(...)` without type arguments or generic `func zero[T](...)` shadows the built-in cleanly.
- **Recursive Value Cycle Rejection:** Direct infinite-size value cycles across structs and enums (e.g., `type A struct { next A }`) are rejected statically with `E200_TYPE_ERROR`. Recursive structures MUST use heap indirection (`Ref[T]` or `[]T`).

### §2.3 `@derive(Json, Debug)`
Written directly before a `type`, with one name or both, it adds methods to that type. `aionc expand <file.ao>` shows their code.
- **`x.debug()`** (`Debug`, for structs and enums) gives a `str` for people to read: `P{X: 1, Name: "a"}`, `Color.Mix(4)`, `[1, 2]`, `Some(1)`, `None`. Types are named without their package and type arguments.
- **`x.to_json()`** (`Json`, for structs) gives one JSON object without spaces: every field in the order it is declared, under its own name. `[]T` is an array, `Unit` is `{}`, and an `Option` is its value or `null`. JSON has no `Inf` or `NaN`: they become `null`, which `P_from_json` refuses.
- **`P_from_json(raw)`** (`Json`) gives a `Result[P, str]`: `Err` with a message when `raw` is not exactly a `P`, never a stop.
  - The fields may come in any order. An unknown field, a field given twice and a missing field are errors; only an `Option` may be missing, and is then `None`. `null` is accepted for an `Option` only.
  - An integer is written without `.` or exponent and must fit its type; a float must be finite in its type.
  - Text after the object is an error, and so are more than 1048576 bytes and more than 64 arrays and objects inside each other.
  - The `invariant`s of the struct are checked before the value is made. They may use only fields, literals, comparisons, `&&`, `||`, `!` and `len`: any other is refused (`E200_TYPE_ERROR`).
- **Fields:** a field of a struct or enum type needs the same `@derive` on that type; for `Debug` a method `debug() str` of its own will do. Refused are a `@secret` field (`E109_SECRET_FLOW_LEAK`), a capability ticket (`E107_CAPABILITY_FORGE`), and `Map`, `IdMap`, `Ref`, `Weak`, `Chan`, `Mutex`, function and interface fields (`E200_TYPE_ERROR`). `Json` also refuses enums, `Result`, `Option[Option[T]]`, `Option[f64]` and `Option[f32]` (one `null` would stand for two values), and more than 128 fields that hold a struct.
- A type that already has a method of that name is refused (`E200_TYPE_ERROR`).
- **Generic types:** each use has its own copy, so the types are named to read one: `G_from_json[i64](raw)` gives a `Result[G[i64], str]`. Without them the call is refused (`E200_TYPE_ERROR`). A function of the program named `G_from_json` is called instead.

---

## §3 Expressions, Arithmetic, Shifts, Casts & Determinism

```ebnf
Expr        = ImpliesExpr .
ImpliesExpr = CoalesceExpr [ "==>" ImpliesExpr ] .
CoalesceExpr = OrExpr [ "??" CoalesceExpr ] .
OrExpr      = AndExpr { "||" AndExpr } .
AndExpr     = CmpExpr { "&&" CmpExpr } .
CmpExpr     = BitOrExpr { ( "==" | "!=" | "<" | "<=" | ">" | ">=" ) BitOrExpr } .
BitOrExpr   = BitXorExpr { "|" BitXorExpr } .
BitXorExpr  = BitAndExpr { "^" BitAndExpr } .
BitAndExpr  = ShiftExpr { "&" ShiftExpr } .
ShiftExpr   = AddExpr { ( "<<" | ">>" ) AddExpr } .
AddExpr     = MulExpr { ( "+" | "-" ) MulExpr } .
MulExpr     = UnaryExpr { ( "*" | "/" | "%" ) UnaryExpr } .
UnaryExpr   = ( "-" | "!" ) UnaryExpr | PostfixExpr .

PostfixExpr = PrimaryExpr { PostfixOp } .
PostfixOp   = "." ident
            | TypeArgs
            | "(" [ CallArgList ] ")"
            | "[" [ Expr ] ":" [ Expr ] "]"
            | "[" Expr { "," Expr } "]"
            | "?"
            | "{" [ StructFieldInit { [ "," ] StructFieldInit } [ "," ] ] "}" . /* comma or newline separates items */

PrimaryExpr = int_lit | float_lit | string_lit | char_lit | bool_lit | "nil"
            | ident
            | "(" Expr ")"
            | SliceOrArrayLit
            | FuncLit
            | QuantExpr .

CallArgList = CallArg { "," CallArg } [ "," ] .
CallArg     = [ PassMode ] Expr | Type .
StructFieldInit = [ ident ":" ] Expr .
SliceOrArrayLit = "[" [ int_lit | ident ] "]" Type "{" [ LitElem { [ "," ] LitElem } [ "," ] ] "}" . /* comma or newline separates items */
LitElem     = Expr | LitBody .
LitBody     = "{" [ StructFieldInit { [ "," ] StructFieldInit } [ "," ] ] "}"
            | "{" [ LitElem { [ "," ] LitElem } [ "," ] ] "}" .
FuncLit       = "func" "(" [ FuncLitParam { "," FuncLitParam } [ "," ] ] ")"
                [ FuncLitRet ] { FuncLitSpec } Block .
FuncLitParam  = [ PassMode ] ident [ ":" ] Type .
FuncLitRet    = "(" [ Type { "," Type } [ "," ] ] ")" | Type .
FuncLitSpec   = ( "requires" | "ensures" ) Expr .
QuantExpr     = ( "forall" | "exists" ) ident ( ":" Type | [ "," ident ] "in" Expr ) [ "where" Expr ] ":" Expr .
```

### §3.1 Checked Trapping Integer Arithmetic
For all eight integer types (`i8`, `i16`, `i32`, `i64`, `u8`, `u16`, `u32`, `u64`), the operators `+`, `-`, `*`, unary `-`, `/`, and `%` are **checked at runtime** (unless proven safe and elided per `§7.4`):
- `+`, `-`, `*` trap with `"integer overflow"` on signed overflow/underflow or unsigned wraparound/underflow.
- Unary `-x` traps with `"integer overflow"` when `x == MIN` (for signed types) or when `x != 0` (for unsigned types).
- `a / b` traps with `"division by zero"` when `b == 0`, and `"integer overflow"` when signed `a == MIN && b == -1`.
- `a % b` traps with `"division by zero"` when `b == 0`; for signed types `MIN % -1` evaluates to `0` (no trap), in a constant too.
- An integer literal takes the type of the integer beside it when it fits, and arithmetic on literals is one literal: for an `i32` `b`, `b + 1` and `0 + 1 + b` both stop at the `i32` limit. Two different integer types meet in `i64`.
- Because checked integer arithmetic never silently wraps, integer verification over mathematical integers $\mathbb{Z}$ is **sound** with respect to runtime execution.

### §3.2 Explicit Wrapping Arithmetic
When modular two's-complement arithmetic is desired (e.g., hashing or sequence counters), programs MUST call the explicit builtins `wrap_add(a, b)`, `wrap_sub(a, b)`, and `wrap_mul(a, b)`, which perform 64-bit two's-complement wrapping (`i64` result; narrow integer arguments widen to 64-bit before wrapping — cast explicitly if narrower modular truncation is desired).

### §3.3 Checked Bit Shifts
- For `<<` and `>>`, the shift count `b` MUST satisfy `0 <= b < 64`; otherwise execution traps with `"shift count out of range"`.
- Signed right shift `>>` is arithmetic (sign-extending) and free of C undefined behavior.
- The result has the type of `a`, as in Go: for a `u8` `a` of 200, `a << 1` is 144, because the bits that do not fit are dropped. Write `i64(a) << 1` to keep them. Between constants of a type smaller than 64 bits it is a compile error: `u8(200) << 1`. When a 64-bit left shift on an untyped constant overflows `i64` (such as `1 << 63`, unlike `-1 << 63` which fits and stays untyped), bits shifted out wrap in `i64` and the result becomes a typed `i64` (`-9223372036854775808`), unlike Go's untyped arbitrary-precision constants.
- `a & b`, `a | b` and `a ^ b` of two values of one integer type have that type, too. An integer literal takes the type of the other side when it fits. Two different types meet in `i64`, or in `u64` with a `u64` on the left.

### §3.4 Numeric Conversions (Casts)
Explicit cast builtins `i8(x)`, `i16(x)`, `i32(x)`, `i64(x)`, `u8(x)`, `u16(x)`, `u32(x)`, `u64(x)`, `f32(x)`, `f64(x)`:
- A cast is required wherever a value could be lost; widening needs none.
- **Widening integer casts** (every value of the source type fits in the target type, e.g., `u8 -> i64`, `i32 -> i64`) preserve the exact mathematical value.
- **Narrowing or sign-changing integer casts** (e.g., `i64 -> u8`, `i64 -> i8`, `i64 -> u64`) wrap/truncate bit patterns to the target width (and the prover conservatively treats them as unknown).
- **Float-to-integer casts (`f64`/`f32` -> integer):** Deterministic, UB-free softfloat conversion truncating toward zero; `NaN`, `±Inf`, and out-of-range values yield `0`.

**Integers and floats in one expression:**
- An integer becomes a float without a cast only when its value is surely kept: its type or its known value fits (`f64` holds every integer up to 2^53). `n + f` with an `i64` variable `n` needs `f64(n)`.
- A comparison (`==`, `!=`, `<`, `<=`, `>`, `>=`) never rounds an integer: `9007199254740993 == 9007199254740992.0` is false, for `i64` and `u64` variables too. A GPU kernel that cannot compare exactly is refused.
- A float literal takes the type of the float beside it, so `g == 0.1` is true for an `f32` holding `0.1`. A literal too large for `f32` is refused where an `f32` is needed; write `f32(1e300)` to get `+Inf`. A nonzero literal too small for `f32` rounds to `0` (`0.0f` / `-0.0f`) where an `f32` is needed, and dividing by it in a `const` declaration is refused.
- The built-in math functions `sqrt`, `rsqrt`, `exp`, `log`, `cos`, `sin`, and `pow` compute and return `f64` when an argument is `f64` (either argument for `pow`), and `f32` otherwise; arguments follow the same cast and range rules above.

**Constants** follow the same rules: integer constants are computed with exact arithmetic at compile time, while float-literal arithmetic (untyped float literals, optionally combined with untyped integer literals) is computed in IEEE-754 `f64` (rounding each literal and step; untyped source float literals and their negations round once directly to `f32` when typed as `f32`). A typed integer (variable, typed integer constant, or integer cast) beside an untyped float literal computes in `f32`, both in constants and in function bodies:
- Two different integer types meet in `i64`, or in `u64` for `&`, `|`, `^` with a `u64` on the left. Both operands and the result must fit: with `u64` `U = 5` and `i64` `N = -3`, `U + N` is `2` and `U & N` is refused.
- `const F f64 = 9007199254740993` is refused because `f64` cannot hold that number; `f64(9007199254740993)` rounds it.
- A constant is never `Inf` or `NaN`.
- Compile-time string constants are bounded at `1 MiB` (`1048576` bytes) per concatenated string and `16 MiB` total per file (`E200_TYPE_ERROR`); cyclic constant definitions are rejected (`E200_TYPE_ERROR`).

### §3.5 Evaluation Order, Determinism & Short-Circuit Evaluation
- The parts of an expression are evaluated strictly left to right in source order: operands, call arguments, struct literal fields (as written, not as declared), an index before the value stored there, and multiple return values. Each part sees the changes made by the parts before it, and none made by the parts after it.
- A value read by an earlier part is kept: in `f(x, inc(mut x))`, `f` receives the old `x`. An indexed variable, a `mut` argument and an assignment target are located last, after their index and all sibling values are known: `xs[f(mut xs)]` reads the new `xs`.
- `x op= v` computes `v` first and reads `x` after it: `n += f()` keeps what `f` did to `n`. An index in `x` is computed before `v`, once.
- `&&`, `||`, and `==>` evaluate left-to-right and short-circuit; the right-hand operand (including any runtime checks or calls inside it) is not evaluated when the left-hand operand determines the result.
- If two parts of one statement would both trap, which trap is reported is unspecified.
- C11 code is compiled with `-ffp-contract=off` (no silent FMA contraction, no `-ffast-math`).
- `Map[K, V]` keeps its keys in ascending order (§2.2).
- Any function without `Clock`, `Rand`, `Spawn`, `Net`, `Dir`, `IO`, `Exec`, or `OS` capability tickets is deterministic.

---

## §4 Declarations, Scoping, Control Flow & Built-in Functions

```ebnf
SourceFile    = [ PackageClause ] { ImportDecl } { TopDecl } .
PackageClause = "package" ident .
ImportDecl    = "import" ( string_lit | "(" { string_lit } ")" ) .

TopDecl       = ConstDecl
              | [ DeriveAttr ] ( StructDecl | EnumDecl )
              | InterfaceDecl
              | FnDecl .
DeriveAttr    = "@" "derive" "(" ident { "," ident } [ "," ] ")" .

ConstDecl     = "const" ( ConstSpec | "(" { ConstSpec } ")" ) .
ConstSpec     = ident [ Type ] [ "=" Expr ] [ ";" ] .

StructDecl    = "type" ident [ TypeParams ] "struct" "{" { StructField } "}" { StructInv } .
StructField   = [ "@" "secret" ] ident [ ":" ] Type [ "," | ";" ] .
StructInv     = "invariant" "(" ident ")" Expr .

EnumDecl      = ( "enum" ident [ TypeParams ] | "type" ident [ TypeParams ] "enum" )
                "{" { EnumVariant } "}" .
EnumVariant   = ident [ "(" Type ")" ] [ "," | ";" ] .

InterfaceDecl = "type" ident "interface" "{" { IfaceItem } "}" .
IfaceItem     = "Send" [ ";" ] | IfaceMethod [ ";" ] .
IfaceMethod   = [ "pure" ] ident "(" [ IfaceParam { "," IfaceParam } [ "," ] ] ")"
                [ IfaceRet ] { IfaceContract } .
IfaceParam    = [ PassMode ] [ ident [ ":" ] ] Type . /* named fixed-array param requires ":" (a: [4]i64) */
IfaceRet      = "(" [ Type { "," Type } [ "," ] ] ")" | Type .
IfaceContract = ( "requires" | "ensures" | "preserves" ) Expr | "nopanic" .

FnDecl        = ExternFnDecl | DefFnDecl .
ExternFnDecl  = [ "ghost" ] [ "@" ident | "pure" ] [ "ghost" ] /* "@pure" is rejected */
                "extern" string_lit "func" ident
                "(" [ ParamList ] ")" [ RetSpec ] { Contract } .
DefFnDecl     = [ "ghost" ] [ "@" ident | "pure" ] [ "ghost" ] /* "@pure" is rejected */
                [ "export" string_lit [ "may_abort" ] ]
                ( "func" | "lemma" ) [ Receiver ] ident [ TypeParams ]
                "(" [ ParamList ] ")" [ RetSpec ] { Contract } Block .
Receiver      = "(" [ "mut" ] ident [ "mut" ] [ ":" ] Type ")" .
ParamList     = ParamGroup { "," ParamGroup } [ "," ] .
ParamGroup    = [ "@" "secret" ] [ "ghost" ] [ PassMode ] [ "@" "secret" ]
                ident ( ":" | { "," ident } ) Type .
PassMode      = "mut" | "move" .
RetSpec       = "(" [ ResultItem { "," ResultItem } [ "," ] ] ")" | ResultItem .
ResultItem    = [ "@" "secret" ] Type .
Contract      = ( "requires" | "ensures" | "preserves" | "decreases" ) Expr
              | "nopanic" [ "if" Expr ]
              | "may_abort" .

Block         = "{" { Stmt } "}" .
Stmt          = ShortVarDecl | VarDecl | ConstDecl | MultiAssignStmt | AssignStmt
              | OpAssignStmt | IncDecStmt | ReturnStmt | IfStmt | ForStmt | ForRangeStmt
              | SwitchStmt | MatchStmt | WithStmt | RegionStmt | GhostStmt
              | DeferStmt | BreakStmt | ContinueStmt | Expr .

ShortVarDecl  = [ "@" "secret" | "ghost" ] ident ":=" Expr
              | ident { "," ident } ":=" Expr { "," Expr } .
VarDecl       = [ "@" "secret" | "ghost" ] "var" ident [ [ ":" ] Type ] "=" Expr .
AssignStmt    = Expr "=" Expr .
MultiAssignStmt = Expr { "," Expr } "=" Expr { "," Expr } .
OpAssignStmt  = Expr ( "+=" | "-=" | "*=" | "/=" | "%=" | "&=" | "|=" | "^=" | "<<=" | ">>=" ) Expr .
IncDecStmt    = Expr ( "++" | "--" ) .
ReturnStmt    = "return" [ Expr { "," Expr } ] .
IfStmt        = "if" Expr Block [ "else" ( IfStmt | Block ) ] .
ForStmt       = "for" Expr { LoopContract } Block .
ForRangeStmt  = "for" [ ident [ "," ident ] ":=" ] "range" Expr { LoopContract } Block .
LoopContract  = ( "invariant" | "decreases" ) Expr .
SwitchStmt    = "switch" [ Expr ] "{" { SwitchCase } "}" .
SwitchCase    = ( "case" Expr { "," Expr } | "default" ) ":" { Stmt } .
MatchStmt     = "match" Expr "{" { MatchArm } "}" .
MatchArm      = ( "_" | [ [ ident "." ] ident [ TypeArgs ] "." ] ident [ "(" ident ")" ] )
                "=>" ( Block | Stmt ) [ "," ] .
WithStmt      = "with" [ "mut" ] ident ":=" Expr Block .
RegionStmt    = "region" ident Block .
GhostStmt     = "ghost" Block .
DeferStmt     = "defer" Stmt .
BreakStmt     = "break" .
ContinueStmt  = "continue" .
```

### §4.1 Top-Level Declarations
A `.ao` file contains:
1. Optional `package <ident>` declaration (mandatory for multi-file packages, where it MUST match the directory name).
2. Zero or more `import "<path>"` declarations, or `import ( … )` with one path on each line.
3. Top-level `const`, `type ... struct`, `enum` / `type ... enum`, `type ... interface`, `func` (and methods `func (recv [mut] T) name(...)`), and `extern "C" func` declarations.
   The compiler cannot compare an `extern "C"` signature with the C one, so a wrong one is undefined behaviour: `i64` is `int64_t`, `f64` is `double`, and `str`, slices and structs are C structs of Aion's own, never a `char*`.
- There are **no mutable package-level global variables**.
- An executable program MUST define `func main() i64` or `func main(os OS) i64`. Missing `main` is rejected with `E200_TYPE_ERROR`.
- No function can be named `init` (`E200_TYPE_ERROR`): Go would run it before `main`, and aion runs nothing by itself. A method can.
- Every path through a function with a result MUST end in a `return`, `assert(false)` or a `for true` without `break`.
- A call whose name is both a package function and a built-in is refused (`E200_TYPE_ERROR`); a local function value of that name hides the built-in.
- Calling a user function or closure that has the name of a built-in is rejected (`E200_TYPE_ERROR`).

### §4.2 Constants, Bindings & Scoping
- `const` supports single declarations and parenthesized blocks with Go-style `iota` (`0, 1, 2, ...`) and implicit repetition of the previous expression.
- Local bindings:
  - `x := expr` (immutable; cannot be reassigned or passed as `mut` -> `E103_IMMUTABLE_MUT`).
  - `var x [Type] = expr` (mutable).
  - Multi-return destructuring `a, b := call(...)` and reassignment `a, b = call(...)` (exact arity checked -> `E200_TYPE_ERROR`); `_` discards a result and immediately releases any RC value.
  - `a, b := x, y` declares one name for each value (another count: `E200_TYPE_ERROR`). The values are computed from left to right before a name is declared, so `y` may mention an outer `a`. To give values to variables that exist, write `a, b = b, a` (§4.3).
- **Errors are not dropped silently (`E319_ERROR_DROPPED`):** An error is a built-in `Result`, or a value of a type with the method `Error() str`, such as `errors.Error`. A `Ref` to such a type is an error too, for it has the methods of its type.
  - A statement, `defer` included, may not ignore a value that is an error or has one inside: in a field, an enum case, a slice, a map or one of several results.
  - A variable that holds such a value, declared with `:=` or `var`, must be read somewhere. Parameters need not be, and for names from a `match` case or `with` the next rule holds. Giving it a new value is not reading it; a second value that is never read is not reported.
  - `_ = save(x)`, `defer _ = f.Close()` and `n, _ := parse(s)` drop an error on purpose. So does a `match` with an empty case for it.
  - A `Result`, or a value with an error inside, does not count behind a `Ref`, `Chan` or `Mutex`: others may still look at it.
  - A generic function is judged with the types it is used with in its own package, not by a program that imports it.
- **Every variable must be used (`E200_TYPE_ERROR`):** a name from `:=`, `var`, `for ... range`, `with` or a `match` case that nothing uses is refused; write `_` for one you do not need. `_` names nothing: it may stand for several parameters, and reading it is refused (`E100_UNBOUND_VAR`).
  - `x = v` and `a, x = f()` are not uses of `x`, also inside a closure. Everything else is: `x += 1`, `x++`, `x.n = v`, `x[i] = v`, `mut x`, `_ = x`, and a mention in a contract, an `assert` or ghost code.
  - `with mut p := s.f { p = v }` changes `s.f`, so it needs no other use of `p`.
  - Parameters, results and constants may stay unused. A generic function is judged even when nothing calls it. Other mistakes are reported first.
- **Lexical block scoping:** Declaring two variables with the same name in the **same lexical block** (including shadowing a function parameter at function top level) is rejected statically with `E200_TYPE_ERROR`. Inner blocks (`if`, `else`, `for`, `switch`, `match`, `region`, `with`) MAY shadow outer bindings without mutating them.

### §4.3 Assignments
Every value flowing into a typed slot MUST be assignable to the slot's type (`E200_TYPE_ERROR`): declarations, assignments, slice element stores, struct literal fields (named, positional, generic instances), enum payloads, returns, and arguments of every call form (direct, method, closure, function value, interface method, and builtin element/key/value slots, including `chan_send`, `mutex_set` and `make(Mutex[T], v)`). Every builtin number argument (e.g. `wrap_add`, `i64_to_str`, the `str_byte` / `str_slice` offsets) accepts number types only, and slice lengths, channel capacities and indices MUST be integers. Arithmetic, bitwise and ordering operators (and compound assignment) accept number operands only, but `+` also concatenates two `str`, and `<`, `<=`, `>`, `>=` order them. `==` / `!=` (including a `switch` case against its scrutinee, and `requires` / `ensures` clauses) accept two numbers, two `str`, two `bool`, two same-type `Ref`/`Chan`/`Mutex`/capability handles, two values of one struct type (below), or a nullable handle compared with `nil`; otherwise `E200_TYPE_ERROR`. `requires` / `ensures` clauses are type-checked by the same expression rules as function bodies; unresolved callees are refused. No heap value (slice, map, channel, mutex, `Ref`, closure, interface) ever becomes a number. Two `nil` cannot be compared: neither has a type.

- **Structs:** two structs are equal when all their fields are, as in Go. A field that has no `==` (a slice, map, function, interface, enum, `Weak`, or a struct with one of these) or that is `@secret` refuses the comparison, naming the field (`E200_TYPE_ERROR`).
- `_ = v` takes one value that has a type: not a call without a result, not a call with several (`_, _ = f()`), not `nil` (`E200_TYPE_ERROR`).
- **A statement must do something:** an expression alone is a statement only when it is a call, `defer` included. Conversions, `len`, `cap`, `append`, `make`, `new`, `[]T{…}`, and the built-ins that read a map or work on a `str` (`map_get`, `map_has`, `str_eq`, `str_cmp`, `str_concat`, `str_slice`, `str_byte`, `bytes_to_str`, `str_to_bytes`) do not count (`E200_TYPE_ERROR`): use the value, or write `_ = v`.

Supported assignment targets (binding MUST be mutable `var` or `mut` param, otherwise `E103_IMMUTABLE_MUT`):
- Identifier: `x = v`, `x op= v`, `x++`, `x--`. `op=` is one of `+=`, `-=`, `*=`, `/=`, `%=`, `&=`, `|=`, `^=`, `<<=`, `>>=`, and the operator follows its own rules (§3).
- Struct / `Ref[T]` field: `s.f = v`, `s.f += v`, `s.f++`, `s.f--`.
- Slice element: `xs[i] = v`, `xs[i] += v`, `xs[i]++`, `xs[i]--` (triggers CoW detachment on shared slices).
- A field or element at any depth, starting at a variable: `a.b.c = v`, `xs[i].f += v`, `a.xs[i]++`. It means `with mut p := a.b { p.c = v }` with indices and `v` computed first, each once and from left to right. A value inside a map cannot be changed in place: store the whole value again. `emit-gno` refuses the deeper forms.
- Several at once: `a, b = b, a`, `xs[i], xs[j] = xs[j], xs[i]`, `x.f, n = g()`. There are as many values as targets, or one call with that many results (`E200_TYPE_ERROR`). First all indexes and values are computed, from left to right; then they are stored, from left to right.
  - A target may not go through a place that an earlier target changes (`E200_TYPE_ERROR`): `p, p.next = p.next, nil` is refused, because Go would use the old `p`. `p.next, p = nil, p.next` is fine. Places are compared by name: a variable, `.field`, or the elements of one of these.

### §4.4 Control Flow, `defer` & Recursion Guard
- `if cond { ... } else if cond2 { ... } else { ... }`
- `for cond [invariant <expr>]* [decreases <expr>]* { ... }` with RC-safe `break` and `continue`. `decreases` is explained in §7.1.
- `for i, x := range xs [invariant <expr>]* [decreases <expr>]* { ... }`, also `for i := range xs` and `for range xs`: one pass for each element of a **slice**, in order (and of a fixed-size array `[N]T`, `§2.2`). For the bytes of a `str` use `str_to_bytes(s)`, for a map `map_keys(m)`.
  - `xs` is computed once, and its length is read once, before the first pass. `i` (`i64`) and `x` are new immutable bindings in each pass; `_` leaves one out.
  - The body is a block of its own: `x := x` in it is allowed.
  - When the body changes elements of `xs` by its name (`xs[j] = v`, `mut xs`), a later `x` shows the change, also when the called function gives its `mut` parameter a new value. When the body itself gives `xs` a new value (`xs = ys`), the loop still runs over the old one. A body that does both is refused (`E102_MUT_ALIAS`).
  - A call that gets a value which holds `xs` does not change the loop: with `range s.xs`, neither the elements nor the length that `s.Add(v)` changes are seen (Go shows changed elements).
  - When `xs` gets shorter through a `mut` argument or a closure while the loop reads it, reading a missing element stops the program.
  - The prover knows that `0 <= i < len(xs)` in the body. In an `invariant` or `decreases`, `i` is the number of passes done, `0` to `len(xs)`, and `x` cannot be used (`E100_UNBOUND_VAR`).
- `switch [expr] { case v1, v2: ... default: ... }` (value switch or tagless boolean switch; **no implicit fallthrough**). The values are computed from left to right, and none after the first match. A case value matches when `==` says so, also between two number types. `break` leaves the innermost loop or switch; a `match` does not count.
  - Two cases of one value switch cannot have the same constant number or string (`E200_TYPE_ERROR`): the second could never run.
- `match expr { Variant(b) => ..., _ => ... }` (exhaustive over all variants of the scrutinee `enum`; missing variants fail with `E208_NON_EXHAUSTIVE_MATCH`).
- `defer <stmt>`: schedules `<stmt>` for execution in **LIFO** order when the enclosing function returns (including early `return`), cleaning up RC locals safely. The whole statement, arguments included, is evaluated at that point and reads variables as they are then. Inside a loop it registers once per pass; `--viper` refuses `defer` in a loop.
- **A stop ends the whole program:** a check that fails at run time prints its message and the calls that led to it, then ends every thread, with exit code 1. No `defer` runs and nothing in the program can catch it (there is no `recover`), so nobody ever sees a half-done change. Work that may stop goes in a child program: `std/exec` starts it, limits its time (`Limit`) and starts it again (`KeepAlive`).
- **Recursion depth guard:** Every potentially recursive function entry checks a thread-local call depth counter bounded by `AION_MAX_CALL_DEPTH = 2048` in the C backend; exceeding it traps cleanly with `"stack overflow: recursion depth limit exceeded"`. Standalone `emit-gno` (`!ForVerify`) guards recursive functions with `_aionCallDepth >= 4096` (omitted under `--for-verify` / Gno realm verification, where Go stack / gas bounds recursion).

### §4.5 `?` and `??`
- **`x?`** takes the value out of a `Result[T, E]` or an `Option[T]`: `v` for `Ok(v)` and `Some(v)`. For `Err(e)` or `None` the function returns that at once, and its `defer`s run as for any `return`.
  - The function around it must have exactly one result, of the same kind: `Result[U, E]` with the same `E`, or `Option[U]`. Nothing is converted (`E200_TYPE_ERROR`). In a closure, `?` returns from the closure.
- **`o ?? d`** is `v` when the `Option[T]` `o` is `Some(v)`, and `d` when it is `None`; `d` is computed only then, and must fit `T` (§4.3). A `Result` on the left is refused, since its error would be lost.
  - `a ?? b ?? 0` is `a ?? (b ?? 0)`. Every other operator but `==>` binds tighter: `a ?? 1 + 2` is `a ?? (1 + 2)`, and `a ?? 1 == 2` is `a ?? (1 == 2)`.
- Both keep the order of §3.5: what stands to the left is computed before, what stands to the right after, or not at all when `?` returns.
- **Not allowed** (`E200_TYPE_ERROR`): in a contract, `invariant`, `decreases`, `proof_assert` or ghost code, in a loop condition, a `case` value, a `defer` or a `with` target, to the right of `&&`, `||` or `==>`, and a `?` to the right of `??`. Compute the value in a statement before. The body of a closure in such a place is not part of it, except in contracts and ghost code.

### §4.6 Authoritative Built-in Function Reference
Core built-in functions are resolved by the compiler without imports (pure built-ins are permitted under `--strict-caps` and `pure func`; object-capability built-ins are permitted under `--strict-caps` but rejected in `pure func`; legacy ambient OS built-ins are rejected under `--strict-caps`, `§6.2`):

| Category | Built-ins | Effect / Notes |
| :--- | :--- | :--- |
| **Memory & Containers** | `make([]T, n)`, `make(Map[K, V])`, `make_slice_*`, `make_map_*`, `new(T{...})`, `Weak(r)`, `zero[T]()`, `is_nil(x)`, `len(x)`, `cap(xs)`, `append(xs, v)`, `push(mut xs, v)`, `map_get`, `map_has`, `map_keys`, `map_set`, `map_del`, `idmap_new`, `idmap_put`, `idmap_get`, `idmap_len` | Pure (or mutates first place argument for `push`, `map_set`, `map_del`, `idmap_put`); `cap` follows strict left-to-right operand order and observes pending `Ref` field writes |
| **Numeric, Casts & Math** | `i8`, `i16`, `i32`, `i64`, `u8`, `u16`, `u32`, `u64`, `f32`, `f64`, `wrap_add`, `wrap_sub`, `wrap_mul`, `sqrt`, `rsqrt`, `exp`, `log`, `cos`, `sin`, `pow`, `f32_to_bits`, `f32_from_bits`, `f64_to_bits`, `f64_from_bits`, `f64_to_str`, `str_to_f64`, `f64_is_nan`, `f64_is_inf`, `f64_nan`, `f64_inf` | Pure (`§3.2`, `§3.4`) |
| **Strings & Crypto** | `str_cmp`, `str_eq`, `str_concat`, `str_slice`, `str_find`, `str_byte`, `i64_to_str`, `str_to_i64`, `str_to_bytes`, `bytes_to_str`, `sha256_hex`, `ed25519_pubkey`, `ed25519_sign`, `ed25519_verify` | Pure (`sha256_hex`, `ed25519_sign`, `ed25519_pubkey` declassify `@secret`, `§6.4`) |
| **SIMD (`u8x16`/`u8x32`/`f32x4`/`i32x4`)** | `simd_load_*`, `simd_store_*`, `simd_splat_*`, `simd_add_*`, `simd_sub_*`, `simd_mul_*`, `simd_fma_*`, `simd_min_*`, `simd_max_*`, `simd_hsum_*`, `simd_eq_*`, `simd_lt_*`, `simd_gt_*`, `simd_and_*`, `simd_or_*`, `simd_xor_*`, `simd_movemask_*`, `simd_any_*`, `simd_sum_*`, `simd_dot_*`, `simd_ctz_u32`, `simd_popcount_u32` | Pure (or mutates first buffer for `simd_store_*`); bounds-checked and proof-elidable |
| **Concurrency Handles (Object-Cap)** | `make(Chan[T], n)`, `make(Mutex[T], init)`, `chan_send`, `chan_try_send`, `chan_recv`, `chan_try_recv`, `chan_recv_timeout`, `chan_len`, `chan_close`, `chan_select`, `mutex_get`, `mutex_set` | Allowed under `--strict-caps`; rejected in `pure func` (`§6.2`–`§6.3`) |
| **Embedded SQLite (Object-Cap)** | `sqlite_*` (backing `std/sqlite`; file-backed opens require a `Dir` capability ticket) | Allowed under `--strict-caps` (in-memory or `Dir`-anchored); rejected in `pure func` (`§6.2`–`§6.3`) |
| **Assertions, Contracts & Spec-Only** | `assert`, `proof_assert`, `old`, `declassify`, `unfold`, `fold`, `ite`, `unchanged`, `has`, `owns`, `reads`, `ownsAll`, `readsAll` | Pure / spec-only (`§7.1`) |
| **Legacy Ambient I/O (Non-Strict Only)** | `print_*`, `flush_stdout`, `args_*`, `env_*`, `file_*`, `dir_*`, `tcp_*`, `time_ms`, `sleep_ms`, `csprng_bytes`, `sig_*`, `thread_spawn`, `thread_join`, `mutex_new`, `mutex_lock`, `mutex_unlock`, `mutex_free`, `chan_new`, `chan_send_str`, `chan_recv_str`, `chan_free` | Rejected under `--strict-caps` / sandbox (`E107_CAPABILITY_MISSING`); prefer capability tickets (`§6.1`) |

---

## §5 Memory Model, Mutation Boundaries & Thread Safety

### §5.1 Zero-GC Perceus Reference Counting
- Heap allocations (`str`, `[]T`, `Map[K, V]`, `Ref[T]`, closures, interfaces, `Dir`/`Rand` caps) are managed deterministically by **Perceus reference counting** with zero stop-the-world garbage collection. Within a lexical block, owned RC locals are dropped in **LIFO** (reverse declaration) order on scope exit (and after `defer` statements execute on function return).
- **Single-threaded fast path:** When the compiler's reachability analysis determines no concurrency primitives (`Spawn`, `thread_*`, `Chan`, `Mutex`, `Clock.timer_schedule`/`timer_cancel`) are reachable from `main`, RC operations use non-atomic increments/decrements (`AION_SINGLE_THREADED`). Otherwise — or under `--atomic-rc`, `--tsan`, `--sim`, or C-library exports (`export "C"`) — C11 atomics are used automatically (`§5.9`).
- **Iterative drop worklist:** Dropping arbitrarily deep recursive `Ref[T]` graphs uses a thread-local iterative worklist (`aion_drop_run`), preventing C call-stack overflow on teardown.
- **Zero-leak exit invariant:** On normal return from `main`, the runtime first joins the shared timer thread and releases unfired timers (`aion_timer_shutdown`), then checks `aion_live_allocs` when no spawned threads remain running (`aion_threads_running == 0`); if `aion_live_allocs != 0`, the process prints `"aion leak detected"` and exits with code `99`. Objects that hold a `Ref[T]` to each other in a ring are never dropped; make one of the links a `Weak[T]` (`§2.2`). `aionc test` enforces `0 leaks` on every test suite, and calls a suite ok only when every `test_*`/`Test*` function reported that it finished. Such functions take no parameters and return nothing; each has a time limit (`--timeout`, default `5m`).

### §5.2 Parameter Pass Modes & Static Aliasing
- **Default (read-only borrow):** Arguments are borrowed read-only for the duration of the call and cannot be mutated (`E103_IMMUTABLE_MUT`). Borrows cannot escape a call or be stored in structs (eliminating `'a` lifetime annotations).
- **Exclusive `mut`:** `mut x` passes a mutable reference with write-back semantics for scalars, structs, slices, and maps.
  - Passing an immutable binding to a `mut` parameter fails with `E103_IMMUTABLE_MUT`.
  - `mut x` for a parameter that is not `mut` fails with `E200_TYPE_ERROR`: the call cannot change `x`.
  - Overlapping place paths in the same call (e.g., `f(mut a, mut a)`, `f(mut b.xs, b.xs[0])`, `f(mut xs[i], xs[j])`) fail statically with `E102_MUT_ALIAS`. Disjoint struct fields (`b.x` and `b.y`) do not overlap.
  - Across package boundaries, the call site MUST explicitly write `mut` on a mutable binding (`E104_MUT_BOUNDARY`).
  - Builtins that mutate their first argument in place (`push`, `map_set`, `map_del`) require a place (variable, field or element, or a field reached through a `Ref[T]`, even one returned by a call; `idmap_put` needs a variable or field); a temporary such as a call result fails with `E200_TYPE_ERROR`, since it may share its buffer with a live binding. A user function's `mut` parameter given a temporary fails with `E103_IMMUTABLE_MUT`.
- **`move`:** Transfers ownership into the callee; any subsequent read, mutation, or move of the binding fails with `E101_USE_AFTER_MOVE`.

### §5.3 Copy-on-Write (`[]T` and `Map[K, V]`)
- Slices and maps expose **mutable value semantics**: assigning `b := a` increments the RC header (`O(1)`). Mutating `b` checks `aion_rc_is_unique`:
  - If `rc == 1`, mutation occurs in place (`O(1)`).
  - If `rc > 1`, `b` detaches into a fresh copy before mutating, leaving `a` completely unmodified.

### §5.4 Scoped Projections (`with [mut]`)
`with v := target { ... }` and `with mut v := target { ... }` bind a non-escaping scoped view to a field or nested container element:
- While the `with` block is active, the root owner variable is statically locked against conflicting reads/mutations (`E102_MUT_ALIAS`), including through closures capturing that variable.
- `with mut` writes mutations back into the target place (triggering CoW along slice hops as needed).
- When the projection traverses any `Ref[T]`, the runtime retains the `Ref[T]` and acquires its borrow lock for the duration of the block (`§5.5`).

### §5.5 `Ref[T]` Runtime Law of Exclusivity
Each `Ref[T]` header stores `borrow_state` (`0` = unlocked, `-1` = exclusive mutable borrow, `> 0` = active shared read borrows):
- Mutable borrows (`mut` method receiver, `mut` field call, `with mut`, interface mutable trampoline, direct field write) require `borrow_state == 0` and trap with `"exclusivity violation"` if already borrowed.
- Shared reads require `borrow_state >= 0` and trap with `"exclusivity violation"` while an exclusive mutable borrow is active.
- A call holds each `Ref[T]` argument as long as it runs: for reading, or exclusively for a `mut` parameter. So with `s := r`, a write to `s` during a call that has `r` stops the program, and during one that has `mut r` a read does too. A call of a function value holds none itself.
  - `emit-gno` output keeps no such state: Gno would store it with the object. There only two arguments of one call that are the same object stop (`"aliased Ref[T] in call to"`); otherwise the program goes on as Go does.

### §5.6 Lexical Arenas (`region`)
`region name { ... }` pushes a thread-local bump-allocated slab (`AionArenaChunk`) onto `aion_cur_arena`. Small RC allocations whose 16-byte-aligned total size (`sizeof(AionRcHeader) + bytes`) is `<= 4096` bytes (payload `<= 4064` bytes with the 32-byte header) bump-allocate inside the slab and increment `chunk->live_refs`; larger allocations fall back to `malloc`. Exiting the region (normally, or via `break`, `continue`, or `return`) releases the scope's reference to the slab; if any object escaped the region, the slab stays alive until the last escaping RC object is freed, then frees cleanly with zero leaks.

### §5.7 Closures & `scoped func`
- Regular `func(...)` closures capture outer bindings by value (or shared cell when needed) and are Perceus-RC managed.
- A captured variable that the closure only reads is copied when the closure is created (for a `Ref` or an interface the copy points to the same object, so a change to the object is seen). One that the closure changes is shared with the code around it.
- **A copied variable may not change while the closure can still run (`E320_CLOSURE_COPY_CHANGED`):** Go would show the closure the new value, Aion the old one, so the program must say which it means: make the closure after the change, pass the value as a parameter, or let the closure use a copy (`old := v`).
  - A change is any write to the variable or a part of it: an assignment, a `mut` argument or receiver, or a run of another closure that writes it. A write into the object behind a `Ref`, an interface or a `Mutex` is not one.
  - A closure can still run while something that holds it is used later. One that is given to a thread or a channel, or stored behind a `Ref`, can always still run; one given to a `scoped` parameter only during that call.
  - The parts of a variable are not told apart: a closure put into a field or an element counts until the whole variable gets a new value, and a change of one part is a change of the variable.
  - A `mut` parameter belongs to the caller, so a closure that copies it may not outlive the call.
  - A variable declared inside a loop is a new one in each pass.
- A closure may change a part of an outer `var` (`s.a.b = v`, `m[0][j] = v`, `with mut w := s.f`); the whole variable is then shared.
- A closure's own parameters cannot be `mut` or `move`: a function value takes its arguments by value.
- A method without a call, `x.m`, is a function value. It keeps a copy of `x` from that moment, as in Go (for a `Ref`, the same object). Refused (`E200_TYPE_ERROR`): a method that changes a receiver that is not a `Ref`, one with a `mut` or `move` parameter, and, when `x` has a `Ref` or an interface inside, an `x` that is not the name of a variable. Such a variable may not change while the function value can still run (`E320_CLOSURE_COPY_CHANGED`).
- `scoped func(...)` parameters accept stack-allocated callbacks that may capture mutable local variables by reference without heap allocation. A `scoped func` value CANNOT escape via `return`, assignment to a non-scoped variable/field, slice/map/enum/struct construction, or non-scoped call (`E105_SCOPED_ESCAPE`). The result of a call to a closure may leave the block when its type cannot hold a function.
- Where a function type marks a parameter `scoped`, only a function that marks it too fits; one that may keep the closure is refused (`E200_TYPE_ERROR`). The other way round is fine. This also holds for functions inside slices, maps, channels and locks.

### §5.8 Thread Safety (`!Send`) & Checked Concurrency Handles
- `Ref[T]`, `Weak[T]`, `IdMap`, `Rand`, non-`Send` interfaces (which may wrap `Ref[T]`), `scoped func`, closures capturing mutable locals by reference or capturing `!Send` bindings, and any `struct`/`enum`/`[]T`/`[N]T`/`Map` transitively containing them are **`!Send`**. Interfaces marked `Send` (`§2.2`) are `Send`.
- Passing a `!Send` value across `Spawn.run`, `thread_spawn`, `Chan[T]`, or `Mutex[T]` fails statically with `E112_THREAD_UNSAFE_CAPTURE`.
- Runtime thread, channel, and mutex handles use kind-tagged generational tables; forged handles, cross-kind handles, double-join, or use-after-close trap cleanly at runtime.

### §5.9 Formal Happens-Before Concurrency Model
This section defines the conditions under which a memory effect performed by one OS thread is guaranteed to be observed by another, analogous to the Go Memory Model (`go.dev/ref/mem`), anchored directly to the C11 runtime primitives in `src/internal/cruntime/header.go`, `src/internal/cruntime/sys.go`, `src/internal/cruntime/threads.go`, and `src/internal/codegen/cgen/codegen_closures.go`.

- **Data-race freedom by construction:** Because Aion has no mutable package globals (`§4.1`), copies value containers lazily with atomic CoW (`§5.3`), and statically forbids `!Send` shared-mutable types (`Ref[T]`, `Weak[T]`, `IdMap`, non-`Send` interfaces, `scoped func`, by-reference closures) from crossing thread, channel, mutex, or timer boundaries (`E112_THREAD_UNSAFE_CAPTURE`), every well-typed Aion program without `extern "C"` is **data-race-free** on user data.
- **Happens-before partial order:** Within a single thread, evaluation order (`§3.5`), statement order, LIFO `defer` execution (`§4.4`), and LIFO local RC teardown (`§5.1`) establish program order. Across threads, the transitive *happens-before* relation is established exclusively by the following synchronization edges:
  1. **Thread creation (`Spawn.run` / `thread_spawn`):** Everything before `sp.run(fn)` (or `thread_spawn(fn)`), including retaining the closure's captured `Send` environment, happens before execution of `fn` begins on the new thread (`pthread_create` in `src/internal/cruntime/threads.go`).
  2. **Thread join (`Spawn.join` / `thread_join`):** The completion of `fn`, storage of its return value, and release of its captured environment happen before `sp.join(id)` (or `thread_join(id)`) returns (`pthread_join` in `src/internal/cruntime/threads.go`).
  3. **Channels (`Chan[T]`):** All operations on a channel serialize on its internal `pthread_mutex_t` (`AionChanHeader.mu` in `src/internal/cruntime/threads.go` and `emitChanDef` in `src/internal/codegen/cgen/codegen_closures.go`):
     - The `k`-th send (`chan_send` or successful `chan_try_send`) on channel `c` happens before the corresponding `k`-th receive (`chan_recv`, successful `chan_try_recv`, or successful `chan_recv_timeout`) from `c` completes.
     - **Unbuffered handover (`make(Chan[T])` / `make(Chan[T], 0)`):** A receive from an unbuffered channel happens before the corresponding send on that channel completes (`aion_chan_handover` waits until `aion_chan_took_locked` records the take).
     - **Buffered capacity bound (`make(Chan[T], cap)` with `cap > 0`):** The `k`-th receive from `c` happens before the `(k + cap)`-th send onto `c` completes.
     - **Channel close:** `chan_close(c)` happens before any receive that returns the zero value with `ok == false` because `c` is closed and drained, and before `chan_select` observes `c` as ready due to closure.
     - **Deadlock trap:** When `main` itself blocks on `chan_send`, `chan_recv`, or infinite `chan_select(-1, ...)` and no spawned thread or pending timer remains running (`aion_threads_running == 0`), execution traps cleanly with `"deadlock: a channel waits and no other thread runs"` (`aion_wait_wake`). Deadlocks involving one or more still-running spawned threads or timer callbacks (e.g., `main` waiting in `sp.join(w)` while `w` blocks on an empty channel, or two workers waiting on each other) are not detected and may hang.
  4. **Mutexes (`Mutex[T]` and legacy `mutex_*`):** Every unlock of a mutex `m` (completion of `mutex_set`, `mutex_get`, `with [mut]` on `m`, or `mutex_unlock`) happens before any subsequent lock of `m` (start of a later `mutex_set`, `mutex_get`, `with [mut]` on `m`, or `mutex_lock`) in `m`'s total acquisition order (`pthread_mutex_lock`/`pthread_mutex_unlock`).
  5. **Monotonic timers (`Clock.timer_schedule` / `Clock.timer_cancel`):**
     - Everything preceding `clk.timer_schedule(delay_ms, fn)` happens before `fn` starts on the shared monotonic timer thread (`aion_timer_mu` handoff in `src/internal/cruntime/threads.go`).
     - When `clk.timer_cancel(id)` is called from any thread other than the timer thread: returning `1` guarantees `fn` was removed before firing and will never run (its environment is released before return); returning `0` while `fn` was in flight waits on `aion_timer_done_cv` so completion of `fn` and release of its environment happen before `timer_cancel(id)` returns.
  6. **Atomic Perceus RC & CoW synchronization:** When atomic RC is active (`§5.1`), `aion_rc_inc` uses `memory_order_relaxed`, `aion_rc_dec` / `aion_rc_dec_check` and `aion_arena_chunk_release` use `memory_order_acq_rel`, and `aion_rc_is_unique` uses `memory_order_acquire` (`src/internal/cruntime/header.go`, `src/internal/cruntime/sys.go`). Consequently, every access to a shared RC object before a thread drops its handle happens before final destruction (`rc == 0`) on the last-dropping thread and before any subsequent in-place CoW mutation that observes `rc == 1`.
- **Explicit non-promises:**
  - **Timer cancel-vs-fire race:** When `clk.timer_cancel(id)` races concurrently with deadline expiration, Aion does **not** promise that `timer_cancel` wins and returns `1`; it promises only that returning `1` removed the timer before it started, and returning `0` means this call canceled nothing (id was unknown, already canceled, or already fired/in-flight) and that `fn` is not running and will not start after `timer_cancel` returns. Calling `timer_cancel(id)` from inside `fn` itself returns `0` immediately without blocking (avoiding self-deadlock).
  - **`Weak[T]` non-retention:** Holding a `Weak[T]` does **not** keep its target `Ref[T]` alive; once the last strong `Ref[T]` is dropped, `w.Value()` returns `nil` (`Weak[T]` is `!Send` and cannot cross thread boundaries).
  - **Runtime trap / abort teardown:** On any runtime trap (`aion_fail`, exit `1`) or sandbox memory-limit abort (`exit 98`), the entire process terminates immediately: **no `defer` statements, no RC destructors, and no exit leak checks run** (`§4.4`).
  - **Unjoined threads & `extern "C"`:** An unjoined spawned thread has no happens-before edge to `main` returning (process exit terminates remaining threads without emitting a false leak error while `aion_threads_running > 0`). Foreign C code called via `extern "C"` is outside Aion's `!Send` and data-race-freedom guarantees.

---

## §6 Capability Tickets, Purity & Sandbox Model

### §6.1 Non-Forgeable Capability Tickets
All side effects are gated by explicit capability ticket types rooted in `func main(os OS) i64`:

| Ticket | Authority | How Obtained |
| :--- | :--- | :--- |
| `OS` | Root capability, env/args/temp_dir/csprng, derives sub-tickets | `func main(os OS) i64` parameter only |
| `IO` | Standard output printing and CLI args | `os.io()` |
| `Dir` | Kernel `openat(O_NOFOLLOW)` directory tree + `Dir`-bound file handles | `os.dir(path)`, `d.sub(rel)` |
| `Net` | TCP, UDP, Unix sockets, DNS lookup, opt-in non-blocking socket ops (`set_nonblocking`, `try_accept`, `try_read`, `try_write_bytes`), and OS Event Poller (`kqueue` on macOS / `epoll` on Linux via `poller_*`, generational handle revalidation on event delivery, sandbox-gated under `allow_net`). A port has one holder, unless every holder asks with `listen_shared` | `os.net()` |
| `Clock` | Date and time (`wall_ms`, milliseconds since 1970), monotonic clock (`now_ms`), sleep (`sleep_ms`), and shared monotonic timer scheduler (`timer_schedule(delay_ms, fn)`, `timer_cancel(id)` — single lazily-started monotonic timer thread, `Send`-checked non-blocking callbacks, synchronized cancel-vs-fire barrier without holding callback locks, joined before exit leak check) | `os.clock()` |
| `Rand` | Randomness (`os.rand()` or deterministic `os.rand_seeded(seed)`) | `os.rand()` / `os.rand_seeded(seed)` |
| `Spawn` | OS threads (`sp.run(fn)`, `sp.join(id)`) | `os.spawn()` |
| `Exec` | Subprocess execution (`run_capture*`, `run_opts`, `run_dir_opts`: input, shown output, time limit) | `os.exec()` |
| `GPU` *(experimental)* | Accelerator dispatch | `os.gpu()` |

Attempting to construct or convert any capability ticket from a non-matching value is statically rejected with `E107_CAPABILITY_FORGE`.

### §6.2 `--strict-caps` & `caps strict`
When `--strict-caps` is passed (or `aion.mod` specifies `caps strict`, or `func main(os OS)` is declared, or inside `aionc sandbox` / `aionc mcp-sandbox`):
- Builtin calls are governed by an explicit **fail-closed allowlist**: only pure builtins (`isPureBuiltin`) and typed object-capability builtins (`isObjectCapBuiltin`: `Chan[T]`/`Mutex[T]` operations, `Weak[T].Value()`, and `sqlite_*` backing `std/sqlite`) are permitted without a capability ticket.
- Any ambient I/O builtin (`print_*`, `file_*`, `tcp_*`, `time_*`, `flush_stdout`, etc.) — and any call or function-value use of `extern "C"` under `--strict-caps`, or any `extern "C"` declaration in sandbox mode — is statically rejected with `E107_CAPABILITY_MISSING`.

### §6.3 Pure Functions (`pure func`)
Functions marked `pure func` are checked transitively (`checkPureTransitive`) and MUST NOT accept capability types (directly or inside structs), call any non-pure builtin (including `Chan`/`Mutex` builtins), call `extern "C"`, invoke capability or interface methods, or call indirect function values (`E106_IMPURE_EFFECT`).

### §6.4 `@secret` values
A value that depends on `@secret` data must not reach output, a public variable or field, a result, or a branch that others can observe (`E109_SECRET_FLOW_LEAK`). Only `declassify(...)`, `sha256_hex`, `ed25519_sign` and `ed25519_pubkey` end this, and only the built-ins themselves. The length of a secret slice is secret too, and so is the index of a `range` loop over it.
- **Calls:** a secret argument needs a `@secret` parameter, and all results of that call are secret in the caller, so a key made from a key stays one. `std/crypto` takes its keys this way.
- **Marked results:** `func F(@secret k str) (@secret str, bool)` says it for each result: a marked one is always secret in the caller, an unmarked one never is, and the body is checked for that. Methods of an interface cannot be marked.
- **Shared objects:** a public `Ref`, `Mutex` or `Chan` gets no `@secret` name, also not through a container, a literal or a call that takes it and returns its kind of object.
- **C functions:** a value with a `@secret` field anywhere inside goes to `extern "C"` only through a `@secret` parameter or `declassify(...)`.

### §6.5 Sandbox & MCP Runner (`aionc sandbox`, `aionc mcp-sandbox`)
*(Pre-audit hardened — see [`docs/SANDBOX.md`](docs/SANDBOX.md).)* Enforces three layers:
1. Compile-time fail-closed allowlist, capability policy (`E108_SANDBOX_CAP_DENIED`), fixed-root `std/*`-only imports, disabled build cache.
2. Runtime pinned `O_DIRECTORY|O_NOFOLLOW` `Dir` with generational fd tables, generational `Net` sockets + host:port allowlists (incl. UDP/DNS), Perceus memory limit (`exit(98)`), Unix sockets & signal trapping denied.
3. OS kernel confinement (macOS default-deny Seatbelt; Linux `PR_SET_NO_NEW_PRIVS` + Landlock LSM + `seccomp-bpf`; POSIX `setrlimit`; process-group `SIGKILL` tree kill).

---

## §7 Contracts, Verification, Certificates & Check Elision

### §7.1 Inline Specification Clauses
- `requires <expr>`: Function precondition. Checked statically at call sites (`E301_CONTRACT_VIOLATION` when provably violated) and enforced at runtime on function entry (`"precondition failed"`).
- `ensures <expr>`: Function postcondition over return value (`result`, or `r0`/`r1`... for multi-return) and entry-state expressions (`old(x)`, `old(len(xs))`). Provably false postconditions fail with `E302_POSTCONDITION_UNPROVEN` and a concrete `counterexample`. Enforced at runtime if not proven.
- `preserves <expr>`: Static preservation clause checked by `--viper` (remains `tier2_pending` in the built-in prover). Not evaluated at runtime and emits no runtime check for normal Aion calls (except on `export "C"` C-ingress wrappers, `§8.5`).
- `invariant <expr>` (on `for` loops): Checked inductively (entry + preservation -> `E308_INVARIANT_UNPROVEN` if violated) and enforced at runtime unless proven.
  It must also hold at every `break` and `continue`.
- `invariant (x) <expr>` (on `struct` declarations): A rule every whole value of the struct keeps. No function receives, returns, stores or copies a value that breaks it: the check is proven, or the program stops (`"struct invariant of S failed"`); a rule that is always broken at a check is refused (`E301_CONTRACT_VIOLATION`). `--viper` and runnable `emit-gno` output use the same points:
  1. **Built:** a literal, a zero value (`T{}`, an omitted field, `make`, for types that have a zero value), a result or `mut` argument of `extern "C"`. A `map_get` miss or an empty receive bound directly to a new variable (for types with a zero value) is checked at that variable's next whole use.
  2. **Local or `mut` parameter whose fields are written:** its next use as a whole (passed, returned, stored, copied, captured); a `mut` parameter also at every return, after `defer`s and before `ensures`. Between two field writes the rule may be broken.
  3. **`with mut e := place`:** when the block ends, on every exit and before a lock is released: `e`, then each struct around `place`.
  4. **`mut` argument inside an element, a nested field or a `Ref`:** each struct around it, right after the call.
  5. **`Ref` field writes:** after the last write of a run; a call, branch, loop, jump or the end of the block ends a run.

  Parameters are assumed to keep the rule. Arithmetic in a rule is exact in C, Gno, the prover and Viper (no wrap-around, no overflow stop below 2^127). Parts that use quantifiers or `ghost` code never run: `check` names them, and only `--viper` checks them. A check that is not proven counts in the certificate like an unproven `ensures`. A rule that reads through a `Ref` is not re-checked when the shared object changes elsewhere; elements that `extern "C"` puts inside a container are trusted.

  `--viper` is stricter in two places: the rule of every struct variable in scope must also hold at the start of each loop pass, and a rule may not pass the value itself to a function. `emit-gno` refuses what it cannot express (closures, `with mut`, `mut` scalars, channels, mutexes) and a `mut` place or `push` target inside a struct with a rule when its index has a call.
- `proof_assert(<expr>)`: Inline verification assertion checked statically against the current path facts.
- `nopanic` / `nopanic if <expr>`: The function never stops the program (when `<expr>` is true on entry). It is proven, or the program is refused (`E314_NOPANIC_UNPROVEN`); there is no run-time fallback.
  - **What must be proven:** every check in the body: index, overflow, division, shift, `nil`, object in use elsewhere, `assert`, invariants, its own `ensures`, struct rules, negative `make` size. Every function it calls must be `nopanic` too, with its `requires` (and the condition of its `nopanic if`) proven at the call. Built-ins that can stop (files, network, threads, locks, channels, arguments, random keys) are refused.
  - **Known without a promise:** a length is never negative; a byte read by `str_byte` is 0 to 255; `str_find` gives `-1` or a place inside the text (the empty text is found at 0, even in an empty text).
  - **The caller's part:** its own `requires` are assumed. A call that breaks one still stops with `"precondition failed"`; that is the caller's fault, and a `nopanic` caller must prove it.
  - **Who decides:** the built-in prover; with `--viper` also Viper, for the operations it modelled. `--gnoprove` does not count, because it proves the Gno translation. `sim`, `sandbox` and `mcp-sandbox` use the built-in prover only. `emit-gno`, `emit-vpr` and `emit-smt` only warn.
  - **Function values and interface methods:** Function values cannot carry `nopanic`, so a `nopanic` function cannot call them; interface methods may declare `nopanic` (enforced with `E314_NOPANIC_UNPROVEN` on concrete implementations and interface upcasts, `§2.2`), but calling a method through an interface inside a `nopanic` function is still refused (a `nil` interface traps at dispatch) — use a named function or a type parameter. A generic function is judged for each use. In a `defer`, nothing proven earlier is used.
  - **`extern "C"`:** `nopanic` there is trusted, not proven (including valid enum tags on its results and `mut` arguments). The certificate lists these functions in `trust_summary.trusted_nopanic`.
  - **Imports:** the certificate of the package must hold the proof (or the trust entry), else `E304_CERT_INVALID`.
  - **Not promised:** running out of memory (including a `make` larger than the machine), running out of stack (the depth limit of §4.4 included), being killed by the system, and a loop or recursion that never ends.
- `decreases <expr>` (on a loop or a function): a whole number that gets smaller each time round the loop, or at each call that comes back to the function, and is not below zero when that happens. It is not tested at run time.
  - **Proven:** it helps to show that the function always ends (below). **Not proven:** `check` warns, and the program is accepted. **Certainly false,** each time round or at each such call: the program is refused (`E315_DECREASES_FALSE`).
  - With several `decreases` on one loop, one proven clause is enough for the built-in prover. Viper accepts only one.
- **Meaning of *proven*:** an `ensures` reported proven is true whenever the function returns. It does not promise that the function returns, or that it never stops the program. `nopanic` promises the second; the first is reported separately, as follows.
- **A plain `assert` is not a promise to prove.** It tests the running program, and stops it when false. No prover has to show it (except in a `nopanic` function and with `--viper`), no certificate lists it, and a function whose `assert` can fail may still be proven, and `fully_proven` true. Use `proof_assert` for what must be proven: one that is not is refused.
- **Inline functions** (`func(y i64) i64 { … }`) are judged where they are written, as part of the named function around them.
  - **Known in the body:** what was true of the variables it copied. **Not known:** anything about its parameters (except struct rules), about objects behind a `Ref`, and about variables it shares because it changes them.
  - Its own `ensures` is proven when it speaks only of its parameters and result. Its own `requires` is not assumed, and the running program tests neither.
  - No run-time check in the body is ever removed.
- **Functions used as values:** callers of a function value or interface method see only the promises in its type. What the code asks beyond those, what the type promises beyond the code, and a `requires` in the type that a call does not meet are listed as `hidden_promises` (§7.3), unless the prover settles them.
- **Always ends:** no call of the function runs forever: it returns, or it stops the program with an error. With `nopanic` as well, it always returns. This is information, never a reason to refuse a program.
  - **What must be shown:** each loop, and each call that may come back to the function, has a proven `decreases`, or a measure the prover finds itself (from the loop condition, or from the inputs when a function calls only itself); and every function it calls always ends, also those in its promises and in struct rules.
  - **Never shown:** function values, interface methods, `extern`, and built-ins that may wait (files, network, sleep, threads, locks, sending and receiving on a channel).
  - **Who decides:** the built-in prover; with `--viper` also Viper, for a `decreases` it checked. An imported function counts if the certificate of its package says so. A generic function is judged for each type that it is used with, and not at all when nothing uses it.
  - **Not covered:** running out of memory or stack, and output that nobody reads.

### §7.2 Two-Tier Solver & Soundness Rules
- **Tier 1 (`aion-lia-smt-v2`):** Built-in interval + linear relational arithmetic (`QF_LIA`) + `QF_NIA` Euclidean/stride reasoning + bit-width bounds + constant bitmask bounds + path-sensitive branching + `bool`/implication (`==>`) + struct field summaries.
- **Tier 2a (`z3` via SMT-LIB2):** Automatically invoked when `z3` is available in `PATH` (`aionc emit-smt` prints queries). Certificate `prover_info` reports exact `z3_available`, `obligations_builtin`, `obligations_z3`, and `obligations_unknown`.
- **Tier 2b (Standalone Native Viper IVL Frontend — `--viper`):** Directly lowers the full Aion core (`§1`–`§8` — MVS + CoW `[]T`/`Map[K,V]`/`struct`/`enum`, `mut` scalars, `with [mut]` writebacks, recursive `Ref[T]` separation-logic predicates with auto/explicit `unfold`/`fold`, zero-cost `ghost` code & `lemma` structural induction with 0-byte C erasure and `E306_GHOST_INTERFERENCE` non-interference, interface behavioral subtyping `__iface_refines_*`, closure/`Func` contracts, `Mutex[T]`/`Chan[T]` resource invariants, `@secret` static non-interference `E109_SECRET_FLOW_LEAK`, `defer`, `match`, quantifiers, monomorphized generics, `scoped func`, capability tickets, and cross-package certified stubs) to Viper IVL (`aionc emit-vpr`) and verifies it with pinned Silicon / Carbon (`--viper-backend silicon|carbon|both`), Z3 counterexample extraction, exact `.ao` line/column source maps, vacuity probing, Strict-AI (`assume`/`inhale` ban), per-method incremental caching (`--viper-incremental`), isolation/profiling (`--viper-isolate`, `--viper-profile`), Lean 4 premise manifests (`--lean-manifest`), independent proof export (`--export-smt2`, `--export-lean`), SARIF 2.1.0 (`--viper-sarif`), native AST spec mutation testing (`--viper-mutate`), and Houdini loop-invariant synthesis / mutation-guided spec strengthening (`aionc prove-assist`). Check local readiness via `aionc viper-doctor` (zero-Docker OS-confined host JVM/ViperServer via `aionc viper-setup` or Docker Silicon/Carbon). Legacy Gno interop remains available via `emit-gno` / `--gnoprove`.
  - *What it assumes about other code:* a library may be handed closures and interface values from outside, so after such a call every object behind a `Ref` may have changed.
  - *What it leaves out:* it has no check for the lock that `with` or a call (§5.5) takes on a `Ref` object, for the call depth of §4.4, for a method call on a nil interface value or a call of a nil function value, for a `nil` `Mutex[T]`, for invalid enum tags from `extern "C"`, for struct-rule arithmetic beyond 2^127 (§7.1), for a send on or a second close of a closed channel, nor for a thread that waits on a channel for ever, so a function it verifies may still stop with an `"exclusivity violation"` on a borrowed object, a `"stack overflow"`, `"nil interface method call"`, `"nil function value call"`, `"nil Mutex[T] dereference"`, `"invalid enum tag"`, `"number too large in a struct invariant"`, `"send on closed channel"`, `"close of closed channel"` or `"deadlock"`; `emit-vpr` lists these messages at its top. A `main` without promises may be skipped. The report then prints `not_checked=main`, the certificate lists `main` as checked at run time, and a `forall` or `preserves` it owes to a function stays `tier2_pending` or `unknown`.
- **A second opinion on "proven":** `--viper` also judges the promises that the built-in prover already proved, from its own translation of the source.
  - *What counts:* Viper verified the whole function with overflow checks, the precondition test and Strict-AI on and nothing dropped, and its input holds a check for that very promise. Everything else is "not confirmed", with the reason (§7.3). "Confirmed" does not change `status`, `fully_proven`, or which checks are removed.
  - *What is never confirmed:* a whole `nopanic` claim (Viper looks at the single operations only), "always ends", code in inline functions, and a `main` that Viper leaves out.
  - *When they disagree:* Viper failing at a place that the built-in prover proved is an error (`E311_VIPER_FAILED`), as any failure under `--viper`; the message says `the two provers disagree`. One of them is wrong, or Viper knows less: it sees a called function only through its `ensures` and a loop only through its `invariant`, while the built-in prover also knows what a simple body did to a `mut` parameter, which fields a loop leaves alone, and that a counter only grows. State the missing fact there. A time-out or an unsupported construct is an error too, but not called a disagreement. A solver that crashes or runs out of memory is started anew and asked once more; if that fails too, the error is `E311_VIPER_CRASHED`: no verdict, neither proven nor a failed proof. Without `--viper` nothing is refused for it.
  - *What both share:* the parser, the type checker, the list of places where struct rules are tested, and Z3 as a helper. A mistake there can fool both.
  - *What is not a second opinion:* the `z3` fallback and `emit-smt` start from the built-in prover's own formulas, so they repeat a mistake in its reading of the source. `--export-smt2` and `--export-lean` have their own translations, of a small part of the language; they are not recorded in `confirmed_by`.
- **Honest unknown handling:** Any expression outside the decidable core (or involving opaque values, narrowing/sign-changing casts, or unresolved calls) stays `unknown` (or `tier2_pending` for specification-only clauses awaiting Tier-2 discharge) — **never silently assumed `proven`** — and retains its runtime assertion.
- **Mutation havoc rule:** Any write to a variable, field, slice element, `with mut` target, loop-modified variable, or `mut` call argument invalidates stale facts and lengths mentioning that target before subsequent obligations are judged.
- **Exported Lean theorems** are *unchecked* until Lean accepts them. Lean reads struct-rule arithmetic as unbounded, so a function whose theorem it accepts may still stop with `"number too large in a struct invariant"`; the export lists this at its top. Functions outside the Lean subset are listed as skipped; the export fails if a promise or struct invariant of a supported function cannot be stated.

### §7.3 Proof Certificates (`.cert.json`)
`aionc check [--viper | --gnoprove] --emit-cert out.cert.json <target>` produces a content-addressed JSON certificate recording:
- `prover`, `package`, `file_hash` (SHA-256 of canonical relative filenames + raw bytes), `deps` (pinned dependency `cert_hash` list), `status` (`"proven"` if all obligations discharged, `"tier2_pending"` if spec-only obligations await Tier-2 discharge, else `"partial"`), `fully_proven`, `obligations` (each with `claim`, the promise as written, and `formula`, the prover's own form of it, and `confirmed_by` when a second prover proved it too), `trust_summary`, `prover_info` (including `obligations_viper` and `viper` metadata when `--viper` ran), `cert_hash`, and optional Ed25519 attestation fields (`signer_pubkey`, `signature`).
- **`status` speaks of the listed obligations only, not of every function.** A file with a proven `f` and a plain `main` has `status: "proven"`. `fully_proven` is true only if `status` is `"proven"`, every promise was judged, and no function of the file is tested at run time only, or trusted. A plain `assert` does not count (§7.1). Imports, `mod verify` and `verify-cert` need `status: "proven"`.
- `trust_summary` puts each function in one of `proven_fns` (true whenever it returns), `runtime_checked_fns` and `unsafe_fns` (`extern`, trusted). It also lists, when there are any: `nothing_stated_fns` (those of `runtime_checked_fns` with no promise to prove), `unproven_calls` and `hidden_promises` (next points), `trusted_nopanic`, `assumed_fns` (imported functions used here, which their own certificate answers for), `always_ends_fns`, and `not_shown_to_end` (`fn`, `line`, `why`). `check --report` prints the same lists.
- **Confirmed by whom:** after `--viper`, each obligation with `solver` `builtin` or `z3` either has `confirmed_by` (such as `"viper-silicon"`) or is in `trust_summary.unconfirmed` (`fn`, `line`, `kind`, `claim`, `why`). An obligation with `solver` `viper-…` was proven by Viper alone. Without `--viper` neither field is there, and `check --report` says that 0 were confirmed. `verify-cert` runs Viper again and compares both.
- A `preserves` is `tier2_pending` in the function that states it: only `--viper` checks that it still holds at the end. A `requires` the built-in prover cannot read at a call (such as one on floats) is in `unproven_calls` (`fn`, `line`, `callee`, `claim`), unless `--viper` verified the caller. It is tested at run time, is not an obligation, and does not change `status`, but its caller is not in `proven_fns`.
- `hidden_promises` are those that a function type or an interface hides from callers. Each has `fn`, `line`, `use` (`"call"`: `fn` calls `callee`; `"value"`: `fn` makes `callee` a value, or stores it under another type), `callee`, `kind` (`requires` or `ensures`), `claim`, and `tested` (at run time). They are no obligations and do not change `status`, but `fn` is not in `proven_fns`, unless `--viper` verified it.
- What a `ghost` block states, and the `requires` of what it calls, are `tier2_pending`: only `--viper` reads such code.
- `aionc cert keygen [-o <prefix>]` generates an Ed25519 signing keypair (`<prefix>.key` mode `0600`, `<prefix>.pub` mode `0644`); `aionc check --emit-cert <c> --sign-cert <privkey>` signs the certificate.
- `aionc verify-cert [--viper | --gnoprove] [--pubkey <pub>] [--offline] [--min-obligations N] [--dep-cert ...] <target> <cert.json>` re-checks source, signature, and obligations (`--offline --pubkey` completes cryptographic attestation in sub-millisecond time without JVM/Z3) and rejects stale sources (`E303_CERT_STALE`), tampered/mismatched certificates (`E304_CERT_INVALID`), partial/pending certificates (`E305_CERT_UNPROVEN`), invalid/missing Ed25519 signatures (`E306_CERT_SIGNATURE_INVALID`), missing dep certs (`E306_DEP_CERT_MISSING`), or vacuous certificates (`E308_CERT_VACUOUS`). `aionc mod verify [--viper] [--pubkey <pub>] [--offline] <target>` verifies the full transitive `aion.mod` dependency graph.

### §7.4 Proof-Guided Check Elision (`--proof-opt` / `--no-proof-opt` / `--viper-opt`)
- **Enabled by default** (tested by comparing random programs with and without removed checks, see `docs/PROOF_OPT.md`; testing is not a proof; pass `--no-proof-opt` to retain every runtime check, and `--report-elided` to inspect counts).
- Elides a runtime check (slice/string bounds, checked `+`/`-`/`*`/unary `-`, checked `/`/`%`, or proven loop `invariant`) **only** when every execution path reaching that AST node proves the check cannot fail (`elisionUnsafe` is sticky).
- **Two programs must agree:** the built-in prover hands over the reasons for each proof (which facts it adds up, and how many times), and a small separate checker (`src/proofcheck`, no shared code) does the sums again. It also repeats each `+ - * / %`, shift and comparison that the prover worked out. A check that the prover proves but the checker does not confirm stays in the program. `check --report` counts the checks removed and those kept for this reason, and with `--viper` how many Viper confirmed and which functions hold the others. The counts are not in the certificate, because they depend on the build flags.
- **What the checker does not see:** it confirms the arithmetic, not that the prover read the program correctly: which conditions hold at a point, which value a variable has there, its type, which paths meet after an `if`, and that a loop counter only grows. The rule table (`eval/rules`), random programs and Viper test that part. What the prover takes as true without a proof (`requires`, `ensures`, invariants, struct rules) is tested at run time. Where the program does not test it, as an invariant at a `break`, the checker must confirm its proof; if it does not, all later checks in the function stay. To depend on no proof at all, use `--no-proof-opt`.
- Opt-in `--viper-opt` feeds Viper-proven safety checks into `ProofElisions` strictly for functions verified with overflow checking enabled, `0` dropped functions, **zero** specification-only (`forall`/`exists`/ghost) preconditions, and **zero** unchecked implicit entry assumptions (struct `invariant` parameters, contracted `func`/interface parameters, or `Mutex`/`Chan` resource invariants), guaranteeing every precondition Viper relied upon is enforced at runtime on function entry.
- Semantics with default elision, `--viper-opt`, and `--no-proof-opt` MUST be observably identical (same stdout, exit code, and trap behavior) for all valid programs.

---

## §8 Packages, Modules (`aion.mod`) & Imports

- **Package layout:** A directory of `*.ao` files (excluding `*_test.ao`) forms one package whose `package <name>` declaration MUST equal the directory basename (`E307_PKG_INVALID`).
- **Import resolution:**
  - `"std/<pkg>"` resolves to the Aion standard library (`$AION_STDLIB` or compiler-adjacent `src/stdlib`, except in sandbox mode where only the fixed verified stdlib root is permitted).
  - Relative paths (`"./sub"`, `"../pkg"`) resolve relative to the importing file/directory.
  - Module-prefixed paths resolve via `aion.mod` `replace <prefix> => <path>`; the part below a `std/`, `replace` or module prefix may not contain `.` or `..` segments (`E307_PKG_INVALID`).
  - Code of a fetched module (in the package cache) resolves imports only inside its own snapshot or to locked packages: absolute imports, paths leaving the snapshot (also via symlinks) and its own `replace` directives are refused or ignored.
  - Cyclic imports are rejected with `E307_PKG_CYCLE`.
  - One file may write the same import path only once (`E307_PKG_INVALID`), as in Go.
- **Names of another package:** Functions, constants and types of an imported package are written with the package name: `pkg.Fn(...)`, `pkg.Const`, `pkg.Type`, `pkg.Type{...}`, `pkg.Enum.Case`. The last word of the import path is the package name. A type of another package without it is rejected (`E318_TYPE_NEEDS_PACKAGE`).
  - Two packages in one program may define types with the same name; they are different types. A package cannot give its own type the name of a package it uses (`E312_TYPE_NAME_CLASH`).
  - `Option[T]`, `Result[T, E]`, `Unit` and `Weak[T]` are built in and need no import. `result.Option` and `result.Result` of `std/result` are the same types. A package may define its own type with one of these names; there the bare name means its own type, and the program is rejected (`E312_TYPE_NAME_CLASH`) when a package it imports uses the built-in one. The same holds for its own function named `Weak`.
  - Messages and certificates call a type of another package `pkg.Type`. In generated C, Viper, Lean and Gno text it is `Type_in_pkg`, with a number added when that name is taken.
  - Two different package directories with the same name in one program, imported directly or not, are rejected (`E307_PKG_INVALID`).
- **Public and private names:** A name that starts with a capital letter `A`-`Z` is public; any other name is private to its package (`E316_PRIVATE_NAME`). The rule covers functions, methods, fields, types, constants and interface methods.
  - Another package cannot read, write, borrow (`with`) or set a private field in `T{...}`. A literal without field names sets every field, so it is refused when one is private.
  - `T{}` and `make([]T, n)` work from any package when every field of `T` has a zero value; private fields are then zero. Types holding a capability ticket (`E107_CAPABILITY_FORGE`) or a payload-first enum (`E200_TYPE_ERROR`, §2.2) have no zero value, so adding such a private field to a public struct prevents other packages from constructing it with `T{}`.
  - The cases of an enum are as public as the enum.
  - The rule also holds in contracts, invariants, rules written inside a type and `ghost` code. The promises of a package's own functions may name its private fields.
  - Generic code belongs to the package that wrote it, whichever package uses it.
  - A private method satisfies only an interface of its own package.
  - What `@derive` writes for a type is as public as the type: `p.debug()`, `p.to_json()`, `pkg.P_from_json(...)`.
  - The methods of a type are declared in the package of the type (`E317_FOREIGN_METHOD`), so `i64`, `str`, `[]T` and the other built-in types take none. A method and a field of one type cannot share a name, and `_` is no name for a method (`E200_TYPE_ERROR`).
  - A local, a parameter or the name in a rule hides the package or type of the same name: `box.x` is then a field or method of the local. A type parameter hides the type of its name, and `T{...}` and `T.case` of a type parameter are refused (`E200_TYPE_ERROR`).
  - The name of a generic followed by `__` is kept for the compiler (`Pair__i64`), and refused in a program (`E200_TYPE_ERROR`).
  - A generic function is checked where it is used, so a private name in one that nobody uses is not reported.
  - Built-in functions and the methods of capability tickets are not declared in a package and stay lower case (`len`, `d.write_str(...)`).
- **`aion.mod` directives:**
  - `module <name>` — module identifier
  - `aion <ver>` — language version marker
  - `certs auto|manual` — automatic `.aion/certs/` dependency proof caching (default `auto`); a certificate found there is never taken without proving its package again
  - Other remembered results (proofs, passed tests, built programs) are in `AION_CACHE_DIR`, or else in the user's own cache folder. They are never read from the project, which may come from somebody else: a relative `AION_CACHE_DIR`, or one inside the module, turns them off. `aionc store clean` removes them
  - `caps strict` — enables `--strict-caps` for all commands in the module
  - `replace <prefix> => <path>` (or `replace <prefix> <path>`) — local path mapping
  - `require <module> <ref> [git_url]` — pinned Git dependency; `mod get`/`mod tidy` fetch over https only unless `--allow-git-protocol file,ssh,http` is given, and run git without the user's git config, hooks or credential helpers
- **`aion.lock`:** written by `mod get`/`mod tidy`; one entry per `require` with its full commit, plus `indirect` entries for the requires of fetched modules (the root lock pins them all; a dependency's own lock is ignored). Two requirers asking for different refs or URLs of one module, duplicate `require` lines, or a lock that does not match the requires exactly fail with `E309_LOCK_MISMATCH`. The root may import only modules it requires directly.
- **Cross-package verification:** Importing a package with contracted functions requires a verified matching certificate (`--dep-cert`, or auto-proved when `certs auto` is active); missing or stale dependency certificates fail with `E306_DEP_CERT_MISSING` / `E303_CERT_STALE`.

### §8.5 Foreign Function & C ABI (`extern "C"` & `export "C"`)
- **Importing C symbols (`extern "C"`):** An `extern "C" func` declaration declares a foreign C symbol without a body (`§4.1`). The compiler does not inspect the C header, so signature mismatches are undefined behavior (`i64` maps to `int64_t`, `f64` to `double`, and `str`/slices/structs use Aion's own C struct layouts, never `char*`). Calling or taking a value of `extern "C"` is rejected under `--strict-caps` (and declaring `extern "C"` is rejected outright in sandbox mode) with `E107_CAPABILITY_MISSING`; a `nopanic` clause on `extern "C"` is trusted rather than proven (`trust_summary.trusted_nopanic`, `§7.1`).
- **Exporting C-callable libraries (`export "C"`):** Top-level `export "C" [may_abort] func ...` declarations expose Aion functions across a stable C11 ABI when built as a static or shared C library (`aionc build --buildmode=c-archive|c-shared ...`, emitting a `.h` header, `<prefix>_bytes_free`, and atomic-once `<prefix>_shutdown` calling `aion_timer_shutdown()`; C-library builds force atomic RC, `§5.1`). Requesting `--buildmode=c-archive` or `--buildmode=c-shared` on a target with no `export "C"` functions fails with `E217_C_EXPORT_NONE`.
- **C ABI type boundary (`E215_C_EXPORT_TYPE`):**
  - Only the `"C"` ABI is supported (other ABI strings fail with `E001_PARSE_ERROR`); exported function and POD struct field names MUST not conflict with reserved C/libc identifiers, and exported symbol names MUST be unique (`E215_C_EXPORT_TYPE`).
  - Exported functions MUST be top-level, non-generic, non-method, non-`ghost`, non-`lemma` functions (violating those syntactic restrictions fails at parse time with `E001_PARSE_ERROR`), returning at most one value (no multi-return; return a POD struct instead) with no `mut`, `ghost`, or `@secret` parameters and no `@secret` return value (`E215_C_EXPORT_TYPE`).
  - **Permitted parameter types:** primitive scalars (`i8`..`u64`, `f32`, `f64`, `bool`), `str`, read-only primitive slice views (`[]i8`..`[]u64`, `[]f32`, `[]f64`, `[]bool`), non-generic fieldless enums, and non-generic POD structs (containing only primitive fields, `[N]prim` fixed arrays, fieldless enums, and nested POD structs, with no `@secret` fields). Raw `[N]T` parameters are rejected (wrap in a POD struct).
  - **Permitted return types:** void, primitive scalars, `str`, `[]u8`, non-generic fieldless enums, and non-generic POD structs.
  - **Forbidden across the C ABI boundary (`E215_C_EXPORT_TYPE`):** capability tickets (`OS`/`IO`/…), `Ref[T]`, `Weak[T]`, `Chan[T]`, `Mutex[T]`, `Map[K, V]`, `Option[T]`, `Result[T, E]`, closures (`func(...)`), interfaces, generic structs/enums, and tagged enums with payloads.
- **Default `nopanic` & `may_abort`:** Every `export "C"` function implicitly requires a proven unconditional `nopanic` contract (`E314_NOPANIC_UNPROVEN`) unless `may_abort` is explicitly written on the export declaration.
- **Ingress-checked contracts (`E216_C_EXPORT_CONTRACT`):** Every `requires`, `preserves`, and POD struct `invariant` checked on C ingress MUST be executable and allocation-free (no `ghost`/`forall`/`exists`, no string `+`, and no calls other than `len` and `str_byte`) so the generated C wrapper evaluates the contract clauses themselves without allocating or trapping (returning `<prefix>_ERR_REQUIRES` when a `requires`/`preserves` clause is violated, or `<prefix>_ERR_INVARIANT` when a struct `invariant` is).

---

## §9 Diagnostics & CLI Contract

### §9.1 JSON Diagnostic Format (`--json`)
```json
{
  "error_code": "E302_POSTCONDITION_UNPROVEN",
  "file": "vault.ao",
  "span": { "line": 7, "col": 5, "end_col": 44 },
  "message": "postcondition unproven in \"buggy_transfer\"",
  "counterexample": { "from": 1, "to": 0, "amt": 1 },
  "suggested_edit": "strengthen requires or fix the return expression"
}
```

`check` reports the errors of all function bodies, not only the first: one JSON object per line, or one line of text each. An error that only follows from another one is left out. The steps run in order (parsing, declarations, imported packages, bodies, promises, `nopanic`), and an error in one step hides those of the later ones; before the bodies, and with `--viper`, only one error is reported.

### §9.2 Authoritative Error Code Registry
| Code | Phase | Meaning |
| :--- | :--- | :--- |
| `E000_IO_ERROR` | CLI / Driver | File I/O failure reading or writing source, artifact, or output files |
| `E001_PARSE_ERROR` | Lexer / Parser | Syntax error, literal overflow, or nesting depth `> 256` |
| `E100_UNBOUND_VAR` | Checker | Reference to undefined identifier |
| `E101_USE_AFTER_MOVE` | Checker | Use or assignment of a binding after `move` |
| `E102_MUT_ALIAS` | Checker | Overlapping mutable borrow in a call or mutation/closure conflict with active `with` |
| `E103_IMMUTABLE_MUT` | Checker | Mutation of an immutable (`:=`) binding or read-only parameter/receiver |
| `E104_MUT_BOUNDARY` | Checker | Cross-package `mut` parameter called without explicit `mut` on a mutable binding |
| `E105_SCOPED_ESCAPE` | Checker | `scoped func` escaping via return, store, struct/enum/slice/map, or non-scoped call |
| `E106_IMPURE_EFFECT` | Checker | `pure func` (or `@kernel`) directly or transitively invoking an impure effect |
| `E107_CAPABILITY_FORGE` | Checker | Attempting to forge a capability ticket from an incompatible value |
| `E107_CAPABILITY_MISSING` | Checker | Ambient side-effect builtin or `extern "C"` used under `--strict-caps` / sandbox |
| `E107_CAPABILITY_VIOLATION` | Checker | Type holding a capability ticket used as an interface whose method returns a function value without taking a capability parameter (`§2.2`) |
| `E108_SANDBOX_CAP_DENIED` | Sandbox | Program requests a capability denied by sandbox policy |
| `E108_SANDBOX_TIMEOUT` | Sandbox / Prover | Sandbox execution or prover time budget exceeded |
| `E108_KERNEL_UNSUPPORTED` | Checker *(exp)* | Unsupported construct inside `@kernel` |
| `E109_SECRET_FLOW_LEAK` | Checker | `@secret` value flows into a public sink (`IO`/`Net`/`Dir`/return/field) or implicit branch condition |
| `E112_THREAD_UNSAFE_CAPTURE` | Checker | Non-`Send` type (`Ref[T]`, `Weak[T]`, interface, by-ref closure) crossing thread/channel/mutex boundary |
| `E200_TYPE_ERROR` | Checker | Type mismatch, duplicate var in same block, recursive value cycle, missing `main`, unknown field/type |
| `E205_NOT_A_TENSOR` | Checker | Indexing a non-indexable value |
| `E208_NON_EXHAUSTIVE_MATCH` | Checker | `match` omits one or more `enum` variants without a `_` wildcard arm |
| `E209_MISSING_METHOD` | Checker | Type cannot satisfy an `interface` (missing method, incompatible interface upcast, non-struct type, or plain struct needing `Ref[T]` for a `mut`/`Ref[T]` receiver) |
| `E210_BUILD_FAILED` | Driver / Codegen | C11 code generation, compilation, or linking failure |
| `E215_C_EXPORT_TYPE` | Checker / C ABI | Invalid `export "C"` signature, reserved/duplicate symbol, or non-C-ABI type (`§8.5`) |
| `E216_C_EXPORT_CONTRACT` | Checker / C ABI | Non-executable or allocating `requires`/`preserves`/struct `invariant` on an `export "C"` boundary (`§8.5`) |
| `E217_C_EXPORT_NONE` | C ABI Build | `--buildmode=c-archive` or `--buildmode=c-shared` requested on a target containing no `export "C"` functions (`§8.5`) |
| `E300_INTERNAL` | Prover | Internal prover invariant failure |
| `E301_CONTRACT_VIOLATION` | Prover | Call provably violates callee's `requires` (or constant divide-by-zero) |
| `E302_POSTCONDITION_UNPROVEN` | Prover | `ensures` refuted with concrete counterexample |
| `E303_CERT_STALE` | Certs | Source hash does not match certificate `file_hash` |
| `E304_CERT_INVALID` | Certs | Malformed JSON or tampered obligations/hash in `.cert.json` |
| `E305_CERT_UNPROVEN` | Certs | Certificate status is not `"proven"` where a proven cert is required |
| `E306_DEP_CERT_MISSING` | Certs | Imported package has contracted functions but no `--dep-cert` was supplied *(shared `E306_*` prefix)* |
| `E306_CERT_SIGNATURE_INVALID` | Certs | Certificate Ed25519 signature missing, malformed, or fails `--pubkey` verification *(shared `E306_*` prefix)* |
| `E306_GHOST_INTERFERENCE` | Checker | `ghost` variable, `ghost` block, or `lemma` interferes with runtime values, control flow, or effects: also a `return`/`break`/`continue` that leaves a `ghost` block, a change through a ghost `Ref`, and a function that is ghost or has a `ghost` parameter behind an interface or a function value *(shared `E306_*` prefix)* |
| `E307_PKG_CYCLE` / `E307_PKG_INVALID` | Packages | Import cycle or invalid package directory/name |
| `E308_INVARIANT_UNPROVEN` | Prover | Loop `invariant` fails entry or inductive step *(shared `E308_*` prefix)* |
| `E308_CERT_VACUOUS` | Certs | Certificate has fewer proven obligations than `--min-obligations` *(shared `E308_*` prefix)* |
| `E309_LOCK_MISMATCH` | Modules | `aion.lock` commit/tree/source/cert hash mismatch, symlink escape, or invalid module/git reference |
| `E312_TYPE_NAME_CLASH` | Packages | A type has the name of a package its own package uses |
| `E310_GNOPROVE_*` | Bridge | External `gnoprove` invocation/verification failure |
| `E311_EXPORT_UNTRANSLATABLE` | Proof Export | `--export-smt2` or `--export-lean` encountered a supported function whose contract or struct invariant cannot be translated (`§7.2`) |
| `E311_VIPER_*` | Viper Tier-2 | Native Viper IVL & Lean 4 verification error (`UNAVAILABLE`, `LOWER_FAILED`, `DROPPED`, `STRICT_AI`, `VACUOUS`, `FAILED`, `CRASHED`, `LEAN_MANIFEST`, `LEAN_FAILED`, `IO`) |
| `E314_NOPANIC_UNPROVEN` | Prover | A `nopanic` function holds an operation that is not proven safe; the message names it and what to add |
| `E315_DECREASES_FALSE` | Prover | A `decreases` certainly does not get smaller, or is below zero, each time round the loop or at each call that comes back |
| `E313_TEST_FAILED` | Test runner | A test failed, did not finish, or has parameters or a return value |
| `E316_PRIVATE_NAME` | Packages | A name that does not start with a capital letter is used outside its package |
| `E317_FOREIGN_METHOD` | Packages | A method is declared on a type of another package, or on a built-in type |
| `E318_TYPE_NEEDS_PACKAGE` | Packages | A type of another package is written without its package: `Config` instead of `netlib.Config` |
| `E319_ERROR_DROPPED` | Checker | A value that is or holds an error is ignored by a statement, or kept in a variable that is never read |
| `E320_CLOSURE_COPY_CHANGED` | Checker | A variable changes although a closure that copied it can still run |
| `E400`–`E406_PORT_*` | Tooling *(exp)* | `port-eval` mismatch, leak, or a tolerance that is not a finite number >= 0 |
| `E900_INTERNAL_ERROR` | Compiler | Internal compiler lowering or invariant failure |

---

## §10 Core vs. Experimental Surface & Conformance Suite

### §10.1 Core vs. Experimental Boundary
- **Core (covered by `§1`–`§9`):** Core syntax, types, checked arithmetic, Perceus RC, `mut`/CoW/`with`/`Ref[T]`/`region`, `!Send` & formal happens-before concurrency (`§5.9`), capability tickets (`OS`/`IO`/`Dir`/`Net`/`Clock`/`Rand`/`Spawn`/`Exec`), prelude `Option[T]`/`Result[T, E]`/`Unit`/`Weak[T]` with `?` propagation, lazy `Option[T]` `??` fallback, built-in `@derive(Json, Debug)`, `export "C"` C ABI (`§8.5`), inline contracts + `.cert.json` + default proof-guided check elision, native Viper IVL Tier-2 frontend (`emit-vpr`, `viper-doctor`, `viper-daemon`, `--viper*`, `--viper-opt`), C11 backend, core CLI (`check`, `run`, `build`, `test`, `expand`, `verify-cert`, `emit-smt`, `emit-vpr`, `emit-gno`, `lsp`, `mod`, `clean`), and core pure-Aion stdlib packages (`59` whole-package Viper Silicon-verified core stdlib packages in `scripts/verify_stdlib_viper.sh`).
- **Pre-Audit Hardened:** `aionc sandbox` and `aionc mcp-sandbox` (see [`docs/SANDBOX.md`](docs/SANDBOX.md)).
- **Explicitly Experimental (unaudited; no stability promise):**
  - `std/tls` (fail-closed pinned trust anchor & X.509 chain verification enforced, unaudited)
  - `std/crypto` (RFC/NIST vectors verified, unaudited, no side-channel audit)
  - GPU / accelerator & alternate lowering backends (`--target=metal`, `emit-mlir`, `emit-metal`, `emit-cuda`, `emit-ssa`, `@kernel`, `Tensor[...]`, `GPU` ticket)
  - `packages/llm`, `packages/nn`, `packages/rl`, `std/ml`
  - `aionc sim` (deterministic chaos simulator) and `aionc port-eval`

### §10.2 Automated Conformance Suite
Every section `§1`–`§9` is backed by executable positive (`s0X_pass_*`), compile-time negative (`s0X_fail_*`), and runtime trap (`s0X_fail_trap_*`) tests in [`eval/conformance/`](eval/conformance/), executed automatically by [`src/conformance_test.go`](src/conformance_test.go) as part of `go test -C src -count=1 ./...` on both Linux and macOS CI:
- All `pass` tests MUST produce identical stdout and exit `0` (`0` Perceus RC leaks) under default `--proof-opt`, `--no-proof-opt`, and `ASan`+`UBSan`.
- All compile-time `fail` tests MUST fail with their exact specified `E***` error code.
- All runtime `fail_trap` tests MUST trap cleanly with their expected message under default `--proof-opt`, `--no-proof-opt`, and `ASan`+`UBSan` with zero sanitizer violations.

**Rule table.** Each rule of §1–§8 also has a small program in [`eval/rules/`](eval/rules/README.md), and every tool is asked about it: the compiled C, constants, the built-in prover, Viper, Gno, SMT and Lean. [`docs/RULE_TABLE.md`](docs/RULE_TABLE.md) shows the answers. A wrong answer fails the test, and so does an entry of §1–§8 that has neither a rule nor a reason in `eval/rules/elsewhere.txt`.

**Go's test programs.** `TestGoCorpus` runs those programs of Go's own test folder that `src/go2ao` can translate ([`eval/gocorpus/`](eval/gocorpus/README.md)). An answer that differs from Go's fails, unless a section above decides it. `TestGoMistakes` does the same for the lines that Go must refuse. [`docs/DIFFERENCES_FROM_GO.md`](docs/DIFFERENCES_FROM_GO.md) lists those.

**Random programs.** `TestRandomPrograms` (`src/random_*_test.go`) writes random programs that use the whole language, runs them in a separate interpreter written from this document, and asks every tool the same questions as for the rule table. A disagreement fails the test with the seed and a shrunk program. The default run is short; [`random-programs.yml`](.github/workflows/random-programs.yml) runs thousands each night.

---

## Appendix A: Complete Collected EBNF Grammar

This appendix is the exact concatenation of every inline `ebnf` grammar block in `§1`–`§8`, automatically verified for zero drift and zero undefined nonterminals by `TestSpecEBNFIntegrity` (`src/rule_spec_test.go`).

```ebnf
ascii_letter = "A" … "Z" | "a" … "z" .
decimal_digit = "0" … "9" .
binary_digit = "0" | "1" .
octal_digit = "0" … "7" .
hex_digit = "0" … "9" | "A" … "F" | "a" … "f" .
ident = ( ascii_letter | "_" ) { ascii_letter | decimal_digit | "_" } .

int_lit = decimal_lit | binary_lit | octal_lit | hex_lit .
decimal_lit = "0" | ( "1" … "9" ) [ [ "_" ] decimal_digits ] .
binary_lit = "0" ( "b" | "B" ) [ "_" ] binary_digits .
octal_lit = "0" ( "o" | "O" ) [ "_" ] octal_digits .
hex_lit = "0" ( "x" | "X" ) [ "_" ] hex_digits .
decimal_digits = decimal_digit { [ "_" ] decimal_digit } .
binary_digits = binary_digit { [ "_" ] binary_digit } .
octal_digits = octal_digit { [ "_" ] octal_digit } .
hex_digits = hex_digit { [ "_" ] hex_digit } .

float_lit = decimal_digits "." decimal_digits [ decimal_exponent ]
          | decimal_digits decimal_exponent .
decimal_exponent = ( "e" | "E" ) [ "+" | "-" ] decimal_digits .

string_lit = interpreted_string_lit | raw_string_lit .
interpreted_string_lit = "\"" { /* single-line UTF-8 char or Go escape */ } "\"" .
raw_string_lit = "`" { /* any UTF-8 char except backtick; '\r' dropped */ } "`" .
char_lit = "'" ( /* single valid UTF-8 rune, '\0', or Go rune escape */ ) "'" .
bool_lit = "true" | "false" .

Type          = SliceType | ArrayType | FuncType | NamedType .
SliceType     = "[" "]" Type .
ArrayType     = "[" ( int_lit | ident ) "]" Type .
FuncType      = [ "scoped" ] "func" "(" [ FuncTypeParam { "," FuncTypeParam } [ "," ] ] ")" [ FuncTypeRet ] [ FuncTypeSpecs ] .
FuncTypeSpecs = { ( "requires" | "ensures" ) Expr } . /* only in named function parameter types */
FuncTypeParam = [ ident [ ":" ] ] Type . /* named fixed-array param requires ":" (a: [4]i64) */
FuncTypeRet   = "(" [ Type { "," Type } [ "," ] ] ")" | Type .
NamedType     = ( "Chan" | "Mutex" ) "[" Type "]" [ ResourceInv ]
              | [ ident "." ] ident [ TypeArgs ] .
TypeArgs      = "[" TypeArg { "," TypeArg } [ "," ] "]" .
TypeArg       = int_lit | Type .
ResourceInv   = "invariant" "(" ident ")" Expr .
TypeParams    = "[" TypeParam { "," TypeParam } [ "," ] "]" .
TypeParam     = "const" ident [ int_type ]
              | ident [ ":" TypeBound { "+" TypeBound } | "any" | "comparable" ] .
int_type      = "i8" | "i16" | "i32" | "i64" | "u8" | "u16" | "u32" | "u64" .
TypeBound     = [ ident "." ] ident .

Expr        = ImpliesExpr .
ImpliesExpr = CoalesceExpr [ "==>" ImpliesExpr ] .
CoalesceExpr = OrExpr [ "??" CoalesceExpr ] .
OrExpr      = AndExpr { "||" AndExpr } .
AndExpr     = CmpExpr { "&&" CmpExpr } .
CmpExpr     = BitOrExpr { ( "==" | "!=" | "<" | "<=" | ">" | ">=" ) BitOrExpr } .
BitOrExpr   = BitXorExpr { "|" BitXorExpr } .
BitXorExpr  = BitAndExpr { "^" BitAndExpr } .
BitAndExpr  = ShiftExpr { "&" ShiftExpr } .
ShiftExpr   = AddExpr { ( "<<" | ">>" ) AddExpr } .
AddExpr     = MulExpr { ( "+" | "-" ) MulExpr } .
MulExpr     = UnaryExpr { ( "*" | "/" | "%" ) UnaryExpr } .
UnaryExpr   = ( "-" | "!" ) UnaryExpr | PostfixExpr .

PostfixExpr = PrimaryExpr { PostfixOp } .
PostfixOp   = "." ident
            | TypeArgs
            | "(" [ CallArgList ] ")"
            | "[" [ Expr ] ":" [ Expr ] "]"
            | "[" Expr { "," Expr } "]"
            | "?"
            | "{" [ StructFieldInit { [ "," ] StructFieldInit } [ "," ] ] "}" . /* comma or newline separates items */

PrimaryExpr = int_lit | float_lit | string_lit | char_lit | bool_lit | "nil"
            | ident
            | "(" Expr ")"
            | SliceOrArrayLit
            | FuncLit
            | QuantExpr .

CallArgList = CallArg { "," CallArg } [ "," ] .
CallArg     = [ PassMode ] Expr | Type .
StructFieldInit = [ ident ":" ] Expr .
SliceOrArrayLit = "[" [ int_lit | ident ] "]" Type "{" [ LitElem { [ "," ] LitElem } [ "," ] ] "}" . /* comma or newline separates items */
LitElem     = Expr | LitBody .
LitBody     = "{" [ StructFieldInit { [ "," ] StructFieldInit } [ "," ] ] "}"
            | "{" [ LitElem { [ "," ] LitElem } [ "," ] ] "}" .
FuncLit       = "func" "(" [ FuncLitParam { "," FuncLitParam } [ "," ] ] ")"
                [ FuncLitRet ] { FuncLitSpec } Block .
FuncLitParam  = [ PassMode ] ident [ ":" ] Type .
FuncLitRet    = "(" [ Type { "," Type } [ "," ] ] ")" | Type .
FuncLitSpec   = ( "requires" | "ensures" ) Expr .
QuantExpr     = ( "forall" | "exists" ) ident ( ":" Type | [ "," ident ] "in" Expr ) [ "where" Expr ] ":" Expr .

SourceFile    = [ PackageClause ] { ImportDecl } { TopDecl } .
PackageClause = "package" ident .
ImportDecl    = "import" ( string_lit | "(" { string_lit } ")" ) .

TopDecl       = ConstDecl
              | [ DeriveAttr ] ( StructDecl | EnumDecl )
              | InterfaceDecl
              | FnDecl .
DeriveAttr    = "@" "derive" "(" ident { "," ident } [ "," ] ")" .

ConstDecl     = "const" ( ConstSpec | "(" { ConstSpec } ")" ) .
ConstSpec     = ident [ Type ] [ "=" Expr ] [ ";" ] .

StructDecl    = "type" ident [ TypeParams ] "struct" "{" { StructField } "}" { StructInv } .
StructField   = [ "@" "secret" ] ident [ ":" ] Type [ "," | ";" ] .
StructInv     = "invariant" "(" ident ")" Expr .

EnumDecl      = ( "enum" ident [ TypeParams ] | "type" ident [ TypeParams ] "enum" )
                "{" { EnumVariant } "}" .
EnumVariant   = ident [ "(" Type ")" ] [ "," | ";" ] .

InterfaceDecl = "type" ident "interface" "{" { IfaceItem } "}" .
IfaceItem     = "Send" [ ";" ] | IfaceMethod [ ";" ] .
IfaceMethod   = [ "pure" ] ident "(" [ IfaceParam { "," IfaceParam } [ "," ] ] ")"
                [ IfaceRet ] { IfaceContract } .
IfaceParam    = [ PassMode ] [ ident [ ":" ] ] Type . /* named fixed-array param requires ":" (a: [4]i64) */
IfaceRet      = "(" [ Type { "," Type } [ "," ] ] ")" | Type .
IfaceContract = ( "requires" | "ensures" | "preserves" ) Expr | "nopanic" .

FnDecl        = ExternFnDecl | DefFnDecl .
ExternFnDecl  = [ "ghost" ] [ "@" ident | "pure" ] [ "ghost" ] /* "@pure" is rejected */
                "extern" string_lit "func" ident
                "(" [ ParamList ] ")" [ RetSpec ] { Contract } .
DefFnDecl     = [ "ghost" ] [ "@" ident | "pure" ] [ "ghost" ] /* "@pure" is rejected */
                [ "export" string_lit [ "may_abort" ] ]
                ( "func" | "lemma" ) [ Receiver ] ident [ TypeParams ]
                "(" [ ParamList ] ")" [ RetSpec ] { Contract } Block .
Receiver      = "(" [ "mut" ] ident [ "mut" ] [ ":" ] Type ")" .
ParamList     = ParamGroup { "," ParamGroup } [ "," ] .
ParamGroup    = [ "@" "secret" ] [ "ghost" ] [ PassMode ] [ "@" "secret" ]
                ident ( ":" | { "," ident } ) Type .
PassMode      = "mut" | "move" .
RetSpec       = "(" [ ResultItem { "," ResultItem } [ "," ] ] ")" | ResultItem .
ResultItem    = [ "@" "secret" ] Type .
Contract      = ( "requires" | "ensures" | "preserves" | "decreases" ) Expr
              | "nopanic" [ "if" Expr ]
              | "may_abort" .

Block         = "{" { Stmt } "}" .
Stmt          = ShortVarDecl | VarDecl | ConstDecl | MultiAssignStmt | AssignStmt
              | OpAssignStmt | IncDecStmt | ReturnStmt | IfStmt | ForStmt | ForRangeStmt
              | SwitchStmt | MatchStmt | WithStmt | RegionStmt | GhostStmt
              | DeferStmt | BreakStmt | ContinueStmt | Expr .

ShortVarDecl  = [ "@" "secret" | "ghost" ] ident ":=" Expr
              | ident { "," ident } ":=" Expr { "," Expr } .
VarDecl       = [ "@" "secret" | "ghost" ] "var" ident [ [ ":" ] Type ] "=" Expr .
AssignStmt    = Expr "=" Expr .
MultiAssignStmt = Expr { "," Expr } "=" Expr { "," Expr } .
OpAssignStmt  = Expr ( "+=" | "-=" | "*=" | "/=" | "%=" | "&=" | "|=" | "^=" | "<<=" | ">>=" ) Expr .
IncDecStmt    = Expr ( "++" | "--" ) .
ReturnStmt    = "return" [ Expr { "," Expr } ] .
IfStmt        = "if" Expr Block [ "else" ( IfStmt | Block ) ] .
ForStmt       = "for" Expr { LoopContract } Block .
ForRangeStmt  = "for" [ ident [ "," ident ] ":=" ] "range" Expr { LoopContract } Block .
LoopContract  = ( "invariant" | "decreases" ) Expr .
SwitchStmt    = "switch" [ Expr ] "{" { SwitchCase } "}" .
SwitchCase    = ( "case" Expr { "," Expr } | "default" ) ":" { Stmt } .
MatchStmt     = "match" Expr "{" { MatchArm } "}" .
MatchArm      = ( "_" | [ [ ident "." ] ident [ TypeArgs ] "." ] ident [ "(" ident ")" ] )
                "=>" ( Block | Stmt ) [ "," ] .
WithStmt      = "with" [ "mut" ] ident ":=" Expr Block .
RegionStmt    = "region" ident Block .
GhostStmt     = "ghost" Block .
DeferStmt     = "defer" Stmt .
BreakStmt     = "break" .
ContinueStmt  = "continue" .
```
