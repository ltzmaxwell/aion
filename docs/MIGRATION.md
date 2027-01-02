# Moving to `v0.1.0-dev`

For code written for Aion `v0.8.0-dev` or earlier. The numbering restarted, so `v0.1.0-dev` is the **newer** version.

Canonical Go-style syntax is the same; pre-`v0.1` legacy aliases (`fn`, `->`, `let`, `while`, `borrow`, `sink`, `@pure`) have been removed (`SPEC.md §1.5`). What else changed is what the compiler refuses, a few results, and the certificates.

## Steps

1. Run `aionc check` on each package or file. Each error names the place; find the fix in [Refused now](#refused-now).
2. Read [Runs differently](#runs-differently). These changes give **no error**, so search your code for them.
3. Run `aionc test`. A struct rule (`invariant`) that your program breaks now stops it.
4. Make all certificates again: `aionc clean`, then `aionc check`. Sign the signed ones again.

To compare old and new behaviour, keep the old compiler beside the new one and run both.

## Runs differently

| Code | Before | Now |
| :--- | :--- | :--- |
| `P{b: next(mut x), a: next(mut x)}` | fields ran in the order of the `type` | in the order written; everything runs left to right (SPEC §3.5) |
| `xs[next(mut i)] += 1` | `next` ran twice | once |
| `n += f()`, `f` changes `n` | the change was lost | `n` is read after `f`, as Go does; the same for `-=` and for a field that `f` changes |
| `defer f(i)` in a loop | ran once | once per pass, last first; all read `i` as it is at the end |
| `n == 9007199254740992.0`, `n` an `i64` | `n` was rounded first | exact |
| `switch x { case y: }`, `x` an `i8`, `y` an `i64` | `y` was cut to an `i8` first: 256 matched 0 | exact, as `x == y` |
| `P{lo: 9, hi: 2}` against `invariant (p) p.lo <= p.hi` | nothing happened | refused, or the program stops: `struct invariant of P failed` |
| `0 + 1 + b`, `b` an `i32` | the literals first became an `i64`, so `b` was never too large | stops at the `i32` limit, as `1 + b` does; write `i64(b) + 1` |
| `b & (1 << 7)`, `b + (1 << 3)`, `b & K` (`K i64 = 128`), `b` a `u8` | `(1 << 7)` stayed `i64`, while typed `const K i64` narrowed to `u8` beside `b` | untyped bit/shift literal ops fold into one literal and take `b`'s narrow type (`((b & (1 << 7)) << 1)` for `b = 200` gives `0` instead of `256`, and `b + (1 << 3)` stops with `integer overflow` at `b = 250`), while a typed `const K i64` meets `b` in `i64` (so `(b & K) << 1` gives `256`, matching compile-time constants); write `i64(b)` or untyped `const K = 128` as desired |
| `var x f64 = 2 * 0.1` / `const C f64 = K * 0.1` (`K` a typed integer constant) | untyped `2 * 0.1` computed in `f32` in bodies, while typed `const K i64 = 3; K * 0.1` computed in `f64` in constants and `f32` in bodies | untyped integer/float literal arithmetic (`2 * 0.1`) computes in `f64` everywhere, while a typed integer constant or cast beside an untyped float literal computes in `f32` in both constants and bodies (SPEC §3.4); write `f64(K) * 0.1` or untyped `const K = 3` for `f64` |
| `make(Chan[T])`, `make(Chan[T], 0)` | had room for one value | no room: `chan_send` waits until the value is taken, as in Go; write `make(Chan[T], 1)` for the old behaviour |
| waiting on a channel while no other thread runs | waited for ever | stops: `deadlock` |
| `chan_send` and `chan_try_send` on a closed channel | gave -1 | stops: `send on closed channel`, as in Go |
| a second `chan_close` | did nothing | stops: `close of closed channel`, as in Go |
| your own function named like a built-in | the built-in could run instead | calling it is refused |
| `x := a << 8`, `a \| b`, `a` and `b` of a small type such as `u8` | an `i64` with all bits | the type of `a`, as in Go; bits that do not fit are dropped: write `i64(a) << 8` |
| `aionc check`, `test`, `build` in a module | remembered results in `.aion/` of the module | in the user's cache folder or an absolute `AION_CACHE_DIR` outside the module; delete the old `.aion/store`, `.aion/build` and `.aion/pch` |
| `emit-gno` runtime stops (recursion depth, loop invariants, aliased `Ref`, nil `Ref`/interface, struct-rule exact math) | skipped or 64-bit/Go panics | enforced with the same shared check table and 128-bit struct-rule math as C |
| `emit-gno` `new(v)` on a non-literal struct variable/param/field | emitted `&v` (aliasing `v`, or `**T` for struct params) | allocates a fresh deep copy (`_aion_new_<T>`), matching C; `--gnoprove` refuses `new(v)` on non-literal structs holding a slice or map |
| `map_get(m, k)` missing key, `mutex_get` on `nil` `Mutex`, or reading `v` after `!ok` `chan_recv` on a payload-first enum (such as `Result[T, E]`) or struct holding one | returned zero-init (`Ok(0)`) | stops: `map key not found`, `nil Mutex[T] dereference`, or `use of uninitialized enum value`; check `map_has` / `ok` first |
| `slices.BinarySearchBy(xs, cmp)` with duplicate matching elements | returned whichever midpoint matched first | returns the first (lowest) matching index, as Go's `slices.BinarySearchFunc` does |
| `bufio.Scanner.Scan()` (`SCAN_LINES`) on a final line ending in `\r` with no `\n` | kept the trailing `\r` | strips the trailing `\r`, matching Go's `bufio.ScanLines` |
| `bufio.Scanner.Scan()` (`SCAN_WORDS`) on Unicode whitespace (such as U+0085, U+00A0) and token clearing on `false` | split only on ASCII whitespace; left previous token in `Text()`/`TokenBytes()` when returning `false` on `done` | splits on `unicode.IsSpace` and clears `Text()`/`TokenBytes()` to empty when `Scan()` returns `false`, matching Go's `bufio.Scanner` |
| `bytes.Buffer.Read(0)` on an empty buffer | returned `EOF` | returns `(0, OK)`, matching Go's `bytes.Buffer.Read` |
| `bufio.BufReader.fill()`, `bufio.BufWriter.Flush()`, `io.ReadAll`, `io.Copy`/`CopyN` on empty `(0, OK)` reads, errors, compaction, and partial writes | treated empty `(0, OK)` read as EOF; `BufReader` kept errors/EOF permanently and did not compact consumed bytes on `Peek`; `BufWriter.Flush` did not drop partial bytes on error | retries up to 100 empty `(0, OK)` reads before returning a no-progress error, clears `BufReader` errors and EOF after delivery (allowing reads on growing streams), compacts consumed bytes in `fill()`, and drops written `res.N` bytes on partial `BufWriter.Flush` failure |
| `io.TeeReader.Read` on writer error and `io.CopyN` on short/faulty writes | `TeeReader` returned all read bytes on write failure; `CopyN` returned `Ok(written)` on short input | `TeeReader` returns only the `wr.N` bytes written; `CopyN` returns `Err(errors.EOF())` on short input (use `io.Copy` + `NewLimitReader` if you need the count), succeeds with `Ok(n)` when `n` bytes arrive with a reader error, rejects `wr.N < 0` or `wr.N > len(data)`, and `LimitReader.Read` clamps oversized underlying reads |
| `url.PathEscape(s)` on `/`, `,`, or `;` | left `/`, `,`, and `;` unescaped | escapes them (`%2F`, `%2C`, `%3B`), matching Go's `net/url.PathEscape`; escape each path segment separately instead of passing a whole slash-separated path |
| `url.ParseQuery(raw)` containing a raw `;` | kept `;` inside a value | returns `Err(errors.Invalid(...))` (without returning partial good pairs; see `docs/DIFFERENCES_FROM_GO.md`) |
| `encoding/csv` `ParseAll`/`ParseAllDelim` on bare `\r` and quoted `\r\n`, and `WriteAll`/`WriteAllDelim` on leading whitespace or `\.` | split rows on bare `\r`, kept `\r\n` inside quotes, did not quote leading space or `\.` | drops one trailing `\r` at EOF, keeps embedded bare `\r` inside fields, normalizes `\r\n` to `\n` inside quotes, and quotes leading whitespace and `\.`, matching Go's `encoding/csv` |
| `encoding/pem` `DecodeBlock` on BEGIN newline, header whitespace/empty body, base64 whitespace, and `EncodeBlock` header order | accepted `"-----BEGIN A\nB-----"` and header-only blocks without a blank line, stripped only one space after `:`, rejected spaces/tabs inside base64, wrote headers in plain sorted order | rejects newlines in BEGIN line and header-only blocks without a blank line, trims ASCII whitespace around header keys/values, skips spaces/tabs inside base64, and writes `Proc-Type` first (matching Go `encoding/pem`) |
| `encoding/base32` new `DecodeStrict`, `DecodeNoPadStrict`, `HexDecode`, `HexDecodeNoPad` | did not exist | first `Result[[]u8, str]` functions in `std/encoding/base32` (strict RFC 4648 standard `A-Z2-7` and extended-hex `0-9A-V`); existing `Decode` keeps `([]u8, bool)`. Packages defining their own `Result` type that import `std/encoding/base32` now hit `E312_TYPE_NAME_CLASH` (SPEC §8.1) |
| `const K f32 = ...`, `const NK = -K`, or computed float constant `P` at an `f32` midpoint assigned to `f32` | untyped source literals in typed `f32` constants / negated constants double-rounded through `f64`, and computed constants rounded from shortened `f64` text | untyped source literals (and their negations) single-round directly to `f32`; computed `f64` constants round cleanly from their exact `f64` value (tie-to-even) |
| `pick(true, 0.1, 0.2)` / `add(200, u)` (generic call inferring a type parameter from numeric literals) | bare float literals inferred `f64`, and a leading integer literal fixed `i64` ahead of a narrow typed argument `u` (`u8`) | infers in three passes (SPEC §2.2): typed arguments first (`add(200, u)` infers `u8`, so `u = 100` now stops with `integer overflow` instead of giving `300`, and `add(300, u)` is refused; `slices.Fold(xs, 0.0, fn)` infers `f64`), then float-literal expressions (defaulting to `f32`), then untyped integer literals (`i64`); write `pick[f64](...)` or `add[i64](...)` to pick another type |
| `std/base64` new `DecodeNoPad`, `URLDecode`, `URLDecodeNoPad` | did not exist | first `Result[[]u8, str]` functions in `std/base64` (same rules as Go's default `RawStdEncoding`/`URLEncoding`/`RawURLEncoding` decoders: rejects non-alphabet chars and bad padding, skips CR/LF, does not reject unused trailing bits); existing `Decode` keeps `([]u8, bool)`. Packages defining their own `Result` type that import `std/base64` now hit `E312_TYPE_NAME_CLASH` (SPEC §8.1) |
| `type I interface { M(move i64) }` or `func(move i64) { ... }` (parameter literally named `move`) | parsed `move` as a by-value parameter name in interfaces and closures (unlike top-level `func`) | `move` is now a pass-mode keyword everywhere (`SPEC.md §2.2` & `§5.2`): in an interface `M(move i64)` is an unnamed `move`-mode `i64` parameter, and in a closure `func(move i64)` fails with `E001_PARSE_ERROR`; rename any parameter named `move` (e.g. `mv`) |
| Pre-`v0.1` legacy aliases `fn`, `->`, `let`, `while`, `borrow`, `sink`, `@pure` | accepted by the parser as compatibility aliases | removed (`E001_PARSE_ERROR` with exact migration hint, `SPEC.md §1.5`): use `func`, direct return type without `->`, `x := v` / `var x T = v`, `for`, default read-only borrow (omit `borrow`), `move`, and `pure` (ordinary local variables named `fn`/`let`/`while`/`borrow`/`sink` remain valid in expressions/statements, except in ambiguous parameter positions `func f(borrow T)` / `func f(sink T)`) |

A struct rule may be broken between two field writes. It is tested when the value is next used as a whole (SPEC §7.1).

## Refused now

| Message | What to do |
| :--- | :--- |
| `i64 may not fit in i32`, `f64 may lose digits of i64` | write the cast: `i32(a)`, `f64(n) + x` |
| `i64 may not fit in u8` / `u64 may not fit in i64` with `const K i64 = 1` | a typed `const K i64` now stays `i64` beside `u8` or `u64` (instead of narrowing like an untyped literal), so `var c u8 = b + K` (`b` a `u8`) and `u + K` (`u` a `u64`) are refused; use untyped `const K = 1` or an explicit cast |
| `cannot return f64 as f32` / `cannot assign f32 to i64` / `f32 may lose digits of i64` on `pow`, `sqrt`, `rsqrt`, `exp`, `log`, `cos`, `sin` | `pow` returns `f64` when either argument is `f64` (otherwise `f32`), and `sqrt`/`rsqrt`/`exp`/`log`/`cos`/`sin` return `f64` only for an `f64` argument (otherwise `f32`), matching C; arguments also follow the SPEC §3.4 no-silent-loss rule, so write `f64(n)` / `f32(n)` for `i64`/`i32` or large float literals |
| `1e+300 is too large for f32` | a float without a type is an `f32`: `var x f64 = 1e300` |
| `f64 cannot hold 9007199254740993 exactly` | round it yourself: `f64(9007199254740993)` |
| `f32 cannot hold 16777217 exactly` / `constant overflows f32` / `constant divisor underflows to zero in f32` | a typed integer constant beside an untyped float literal (`const K i64 = 16777217; const C f64 = K * 0.5`, `K * 1e300`, `K / 1e-50`) now computes in `f32` (matching function bodies, with `const` declarations also refusing division by a literal that underflows to `0` in `f32`; SPEC §3.4); write `f64(K) * 0.5` or untyped `const K = ...` |
| `missing return` | return on every path, or end with `assert(false)` |
| `... is also a built-in function` | rename your function |
| `map keys must be str, bool, an integer or a struct of those` | use one of these as the key |
| `float arithmetic / negation / negative zero / float literal comparison / mixed int/float comparison in contract is unsupported in Gno verification mode` | `--gnoprove` (`ForVerify`) refuses float negation, float arithmetic, literal-to-literal float comparisons, mixed int/float comparisons in contracts, and `-0.0`/f32-underflowing negative float literals so Go constant folding cannot prove false claims; a refusal stops `--gnoprove` lowering for that whole file/batch, so use `--viper` for float proofs |
| `unknown escape \q` | the escapes of Go are allowed (SPEC §1.2) |
| `expected ',' or ')'` | commas between parameters are no longer optional |
| `unknown type`, `duplicate function`, `expects 1 argument(s), got 2` | real mistakes that `check` used to miss |
| `main takes nothing or one OS value ...` | `func main()`, `func main(os OS)`, with no result or `i64` |
| `closure parameter "x" cannot be mut` | return the new value instead |
| `cannot assign func(func(…)) to func(scoped func(…))` | mark the parameter of the given function `scoped`, or do not keep the closure |
| `"xs" is moved in a loop` (`E101`) | move it once, or pass it without `move` |
| `cannot omit field ...: type has no zero value` / `cannot zero-initialize slice/Mutex of type ...` / `chan_recv on Chan[...] requires a fresh immutable v, ok := ...` | initialize the field or `Mutex`, use `make([]T, 0)` or a slice literal, and bind `v, ok := chan_recv(ch)` |
| `E109_SECRET_FLOW_LEAK` | a struct with a `@secret` field needs `declassify(...)` before C code gets it; a shared object cannot have both a public and a `@secret` name |
| `E301`: `struct invariant of P is always false` | fix the value; if `P{}` or `make([]P, n)` breaks the rule, build real values instead |
| `E308` or `E301` inside `func(y i64) ... { }` | inline functions are judged now, with nothing known about `y`: add a guard, or use `assert`, which is tested at run time |
| `E312_TYPE_NAME_CLASH` | a type has the name of a package you use, or is called `Option`, `Result` or `Unit` while an imported package or `@derive(Json)` uses the built-in one: rename the type |
| `E313_TEST_FAILED`: `must not have parameters` | test functions take and return nothing |
| `E314_NOPANIC_UNPROVEN` | `nopanic` used to be a note. Add the guard or `requires` that the message names, mark called functions `nopanic`, try `--viper`, or remove the word. Function values and interface methods cannot be called there |
| `E315_DECREASES_FALSE` | the measure must get smaller: `decreases n - i`, not `decreases i` |
| `E316_PRIVATE_NAME`, `undefined function "strings.to_upper"` | only names that start with a capital can be used outside their package. The library follows: `strings.ToUpper`, `err.Code`. The message names the new spelling when there is one. In your own packages, rename what others use |
| `E317_FOREIGN_METHOD` | a method on a type of another package or on a built-in type: write a function that takes the value, or wrap the value in a type of your own |
| `E318_TYPE_NEEDS_PACKAGE` | write the package before its types, as in Go: `errors.Error`, `http.Request{...}`, and in `match`: `netlib.Mode.Fast(n) =>`. The message names what to write |
| `E319_ERROR_DROPPED` | an error was ignored: `save(x)`, `defer f.Close()`, or `n, err := parse(s)` with `err` never read. Look at it, pass it on with `?`, or drop it on purpose: `_ = save(x)`, `defer _ = f.Close()`, `n, _ := parse(s)`. An ignored `Result` was `E200_TYPE_ERROR` before |
| `E320_CLOSURE_COPY_CHANGED` | a closure copied a variable that changes later: `g := func() i64 { return v }`, `v = 2`, `g()` gave the old `v`, where Go gives 2. Make the closure after the change, pass `v` to it, or keep the old value on purpose: `old := v` and use `old` in the closure. In a loop, `id := i` before the closure is enough. The same `old := v` is needed for a closure that copies a `mut` parameter and is returned or kept |
| `E200_TYPE_ERROR` on `@derive(Json)` | a field holds an `Option[f64]` or `Option[f32]`: `Some` of `Inf` or `NaN` was written as `null` and read back as `None`. Use a plain float and a `bool`, or an `Option` of a struct that holds the float |
| `E307_PKG_INVALID`: `"p" is already imported` | the same `import` twice in one file: remove it |
| `E200_TYPE_ERROR`: `"f" is not generic` | types in brackets after a name that takes none, as in `f[str](3)`, `P[str]{A: 1}` or `Some[i64](n) =>`: they were ignored. Remove the brackets |
| `E306`: "cannot leave a `ghost` block", "through its reference", "cannot mutate non-ghost variable" | `ghost` code does not run, so it must not end the function or a loop, or change real values. Such code gave proofs that the program broke: move it out of `ghost`, or change a `ghost var` copy |
| `must be a bool, not i64`, `operator ! does not apply to i64` | a number is no longer a condition: `if n != 0` |
| `f takes parameter "x" by value and cannot change the variable` | the call could not change `x`: remove `mut`, or make the parameter `mut` |
| `cannot assign bool to i64`, `cannot convert bool to i64` | a `bool` is no longer 0 or 1: choose the number with an `if` |
| `operator == does not apply to bool and i64` | `map_has`, `str_eq`, `file_exists`, `ed25519_verify`, `sig_shutdown_requested` and `crypto.VerifySig` give a `bool` now, not 1 or 0: `map_has(m, k)` for `map_has(m, k) == 1`, `!map_has(m, k)` for `== 0` |
| `nothing uses this value` | a statement such as `x == 1` or `append(a, 0)` did nothing: use the value, remove it, or write `_ = ...` |
| `declared and not used: x` | remove the variable, or name it `_`: `n, _ := f()`, `Ok(_) => ...` |
| `duplicate case 1` | the second case could never run: remove it |
| `a function cannot be named init` | rename it and call it from `main` |
| `has the name of a field`, `a method cannot be named _` | rename the method |
| "is a name the compiler keeps for copies of the generic" | `Pair__i64` and the like cannot be written: use `Pair[i64]`, or choose another name |
| `ambiguous precedence: Go reads ...` (`E001_PARSE_ERROR`) | an unparenthesized mix of `\|`, `^`, `&`, `<<`, `>>`, `+`, `-`, `*`, `/`, `%` where Go and older Aion grouped differently (such as `a + 1 << 2`, `a & 1 << 3`, `a \| b ^ c`): add parentheses for the grouping you want |
| `type "T" does not implement interface "I": method "m" has a mut / Ref[T] receiver (use Ref[T])` (`E209_MISSING_METHOD`) | declare the value itself as a `Ref` (`var x = new(T{...})`) at the owner (constructor returns: `func New() Stream { return new(RangeIter{...}) }`; note `new(existingVar)` copies the struct and any slice field inside `Ref[T]` is a CoW copy that must be read back from `r.xs`). Do not forward a `Ref[T]` parameter or receiver into a `mut`-method interface (a direct call holds the `Ref` lock per SPEC §5.5, so C stops with `exclusivity violation`); instead take the interface parameter directly, split concrete field work from the interface call at the owner, or (inside a `mut T` method/param) copy in/out **every** changed field **before any `?` or `return`** (incurs an O(n) slice copy per call, requires updating if fields are added later, and cannot copy private fields of foreign structs) |
| `type "X" cannot implement interface "I": only structs and Ref[Struct] satisfy interfaces` (`E209_MISSING_METHOD`) | enums, numbers, slices and other non-structs cannot satisfy any interface value (including empty `interface {}`; `emit-gno` previously emitted Go code for them, while C failed late): wrap the value in a struct (`Weak[T]` is a built-in struct and stays accepted; monomorphized `[T: I]` bounds remain direct calls with no boxing) |
| `interface "Small" cannot upcast to interface "Big": missing method "..."` (`E209_MISSING_METHOD`) | interface-to-interface upcasting (including to empty `Any`) is allowed whenever the source interface structurally satisfies the target's methods, `Send`/`pure`/`nopanic` markers, and Liskov contracts; missing methods fail with `E209_MISSING_METHOD` |
| `duplicate method "T.m": a type cannot define the same method on both T and Ref[T]`, `@derive(...) conflicts with existing method "Ref[T]...."` (`E200_TYPE_ERROR`) | keep only one receiver form (`T` or `Ref[T]`) for method `m` (applies to `@derive(Debug, Json)` on both concrete and unused generic types too) |
| `type name "Ref_..." cannot start with "Ref_"` (`E200_TYPE_ERROR`) | `Ref_` is reserved for `Ref[T]` method names: choose another type name |

## Proofs and certificates

- **All certificates must be made again**, and signed ones signed again: fields were added, and more is judged. Contracts containing parenthesized forms of those operator pairs (such as `(x + 1) >> 1`) now store the parentheses in their certificate `claim` text, and typed `i64` constants now print as `i64(N)` (rather than bare `N`), so re-checked verification (`verify-cert` without `--offline`) fails closed (`E304_CERT_INVALID`) on older certificates.
- **`status` means what it did:** every *listed* promise is proven. For "nothing at all is left open", use the new `fully_proven`.
- **A package that could be imported may now fail with `E305_CERT_UNPROVEN`**, because something that nobody checked is now listed:

| The package has | Do this |
| :--- | :--- |
| `preserves`, or a `proof_assert` in a `ghost` block | make its certificate with `--viper` |
| a struct rule that the built-in prover cannot show | add a guard or `requires`, or use `--viper` |
| a `requires` at the very edge of a type, such as `x < 9223372036854775807` | give the argument a limit, test it before the call, or use `--viper` |
| an open promise in an inline function | add a guard, or use a named function |

- **Lean:** a theorem counts only when Lean checked it. Certificates with a `lean` block must be made again.
- **`--viper`** refuses `defer` in a loop, and may refuse a library that mixes callbacks from outside with linked `Ref` types. Viper-made certificates also say which built-in proofs Viper confirmed.
- **Other new lists** in `trust_summary` (SPEC §7.3) need no action. A script that reads certificates must accept fields it does not know.

## Standard library

| Package | Change |
| :--- | :--- |
| `avl` | **root hashes differ**; stored roots and proofs must be made again. The Merkle case study too |
| `crypto` | the shared key of `X25519Dh` and the private keys of `X25519KeypairFromSeed` and `X25519GenerateKeypair` are always `@secret`; the public key and the `bool` are not |
| `crypto` (X.509) | host names match the SAN list only, not the CN; limits in CA certificates are enforced |
| `http` | bad or unclear messages are refused, a second `Host` gets a 400, other repeated headers are joined (`1, 2`), cookies are in `Response.set_cookies`, 201, 302, 403 and others are no longer sent as 500 |
| `url` | a wrong port or host is an error; `host_port()` gives `[::1]` with brackets; `URL` has a new field `raw_path` |
| `toml` | duplicate keys, `[[t]]` and text after a value are errors |
| `encoding/json`, `strconv` | `as_i64`, `parse_float`, `parse_hex` report a number that does not fit |
| `strconv` | `FormatInt` and `FormatUint` with a base that is not 2 to 36 stop the program, as in Go; they gave `""` |
| `encoding/pem` | text on the BEGIN line is refused |
| `regexp` | lazy repeats (`a+?`), flags, `\p` and unknown escapes are errors |
| `template` | a block without its end is an error |
| `exec` | `Command` has the new fields `LimitMs` and `Shown`, `CmdResult` has `TimedOut`: a literal without field names must list them. `RunIn` now passes on `Stdin` |
| `math` | `lcm` requires a result that fits (`lcm_or_neg` returns -1 instead); `mod` is exact |
| `binary` | `zigzag_encode` takes `-2^62` to `2^62 - 1`; field numbers have an upper limit |
| `proto` | `Reader` is now `ProtoReader` |
| `packages/nn` | `n_heads % n_kv_heads == 0` is required |

Some helper functions that were never documented are gone, mainly in `regexp`, `toml` and `sort`.

## Commands

- An unknown option or an extra file ends with exit code 2. Arguments for your program go after `--`: `aionc run a.ao -- foo`.
- `check` prints the errors of all function bodies, one per line, not only the first. `check --json` prints one JSON object per line in the same way. The text error now ends with the example values: `; for example a=0, b=1`.
- `check --report` now prints how many run-time checks were removed, with a new count: "proven but kept (not confirmed by the separate checker)". The line is left out when both are 0. Before, it needed `--report-elided`. In the JSON report the count is `proven_but_kept`.
- `emit-gno` refuses what Gno does not have. A `main` that uses such built-ins is left out, with a comment.
- `emit-gno` leaves `ghost` code out, as the C build does. A contract that names it becomes a comment: `// left out, it uses ghost code: ensures, line 6`.
- `emit-metal`, `emit-cuda`, `emit-mlir`: only loops whose passes are shown to be independent.
- `sim`: an old seed may give another schedule.
- `aion 0.8` in `aion.mod` decides nothing; you can leave it. New projects get `aion 0.1`.

## Checked how

Most rows under *Runs differently* and *Refused now* have a test in [`eval/conformance/`](../eval/conformance/). Of the 26 tests added with this note, 25 fail on the old compiler.
