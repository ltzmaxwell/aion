# Differences from Go

Aion looks like Go on purpose. Where it is spelled the same it should mean the same, or else be refused.
This page lists the exceptions. `TestDifferencesFromGo` runs every fenced Go/Aion code pair below; stdlib summary tables are checked by the Go/Aion stdlib tests (`TestStdlibAsGo`, `TestSlicesValueReturnDifference`, `TestBatch3CDifferences`, and `src/stdlib/*/*_test.ao`).

## Same spelling, other result, no message

These are the dangerous ones when you port Go code. Search your code for them.

### A slice or map is a value, not a window on shared memory (SPEC §5.3)

```go
a := []int64{1, 2}
var b = a
b[0] = 9
fmt.Print(a[0]) // prints 9
```
```aion
var a = []i64{1, 2}
var b = a
b[0] = 9
print_i64(a[0]) // prints 1
```

The same holds for a struct that has a slice in it, and for `append`:

```go
a := []int64{1, 2}
var b = append(a[0:1], 9)
fmt.Print(a[1], len(b)) // prints 9 2
```
```aion
var a = []i64{1, 2}
var b = append(a[0:1], 9)
print_str(i64_to_str(a[1]) + " " + i64_to_str(len(b))) // prints 2 2
```

For the same reason `cap(a[0:1])` is the room of that slice alone, not of all of `a`, and passing a struct holding a slice behind a `Ref[T]` to a `mut`-method interface copies the slice on entry:

```go
type Sorter interface { Swap(i, j int) }
type ByAge struct { xs []int64 }
func (b *ByAge) Swap(i, j int) { b.xs[i], b.xs[j] = b.xs[j], b.xs[i] }
func doSort(s Sorter) { s.Swap(0, 1) }
func main() {
    people := []int64{3, 1}
    doSort(&ByAge{xs: people})
    fmt.Print(people[0])
} // prints 1
```
```aion
type Sorter interface { Swap(i i64, j i64) }
type ByAge struct { xs []i64 }
func (b mut ByAge) Swap(i i64, j i64) { b.xs[i], b.xs[j] = b.xs[j], b.xs[i] }
func do_sort(s Sorter) { s.Swap(0, 1) }
func main() {
    var people = []i64{3, 1}
    do_sort(new(ByAge{xs: people}))
    print_i64(people[0])
} // prints 3
```

To keep the changes, give the `Ref` a name (`r := new(ByAge{xs: people})`), call `do_sort(r)`, and read the slice back: `people = r.xs`.

To share, put the slice in a struct behind a `Ref[T]`, or pass it as `mut`.
A function that writes to a slice parameter without `mut` is refused (`E103_IMMUTABLE_MUT`).

### A loop shows a list that a called function replaces (SPEC §4.4)

In `for _, x := range a { renew(mut a) }`, where `renew` gives its parameter a new list, the next `x`
comes from the new list, and the program stops if that is too short. Go's loop, with `renew(&a)` and
`*q = …`, stays with the old list. `a = …` in the loop itself does not change the loop, as in Go.

### `defer` reads its arguments at the end (SPEC §4.4)

```go
show := func(n int64) { fmt.Print(n) }
var i int64 = 1
defer show(i)
i = 2 // prints 1
```
```aion
show := func(n i64) { print_i64(n) }
var i i64 = 1
defer show(i)
i = 2 // prints 2
```

To keep the value of now, copy it: `now := i`, then `defer show(now)`.

### Cutting a slice or string out of range gives less, not a stop (SPEC §2.2)

```go
s := "abc"
hi := 9
defer func() { fmt.Print(recover() != nil) }()
fmt.Print(s[1:hi]) // prints true
```
```aion
s := "abc"
hi := 9
print_str(s[1:hi]) // prints bc
```

An index out of range (`s[9]`) stops the program, as in Go.

### A float without a type is an `f32` (SPEC §1.2)

```go
x := 0.1
fmt.Print(float64(x) * 3) // prints 0.30000000000000004
```
```aion
x := 0.1
print_f64(f64(x) * 3.0) // prints 0.30000000447034836
```

Write the type: `var x f64 = 0.1`. The same default applies when a generic call infers a type parameter from numeric literals containing a float literal without a typed argument (`pick(true, 0.1, 0.2)`, `clamp(0.5, 0, 1)`, `pick(true, 1, 0.5)`, `pick(true, 2 * 0.1, 0.3)` infer `T = f32` in Aion vs `float64` in Go; write `pick[f64](...)`, or supply a typed `f64` argument as in `pick(true, 0.0, y)` or `slices.Fold(xs, 0.0, fn)`).

### Float constants and float-literal arithmetic round in `f64` at each step (SPEC §3.4)

Go computes untyped float constants with arbitrary precision and rounds once at conversion. Aion evaluates float constants and float-literal arithmetic in IEEE-754 `f64`, rounding each literal and step.

```go
const s = 0.1 + 0.2
fmt.Print(s == 0.3, " ", 3.14159265358979323846 == 3.141592653589793) // prints true false
```
```aion
const s = 0.1 + 0.2
if s == 0.3 { print_str("true ") } else { print_str("false ") }
if 3.14159265358979323846 == 3.141592653589793 { print_str("true") } else { print_str("false") } // prints false true
```

### A typed integer beside a whole-number float literal computes in `f32` (SPEC §3.4)

In Go, an untyped float constant with no fractional part (such as `2.0`) converts to the type of the integer beside it, so `K / 2.0` is integer division. In Aion, a typed integer (a variable, typed constant, or integer cast) beside an untyped float literal computes in `f32` when the integer fits; write `K / 2` for integer division or `f64(K) / 2.0` for `f64`.

```go
const K int64 = 7
var n int16 = 7
fmt.Print(float64(K / 2.0), " ", float64(n / 2.0)) // prints 3 3
```
```aion
const K i64 = 7
var n i16 = 7
print_f64(f64(K / 2.0))
print_str(" ")
print_f64(f64(n / 2.0)) // prints 3.5 3.5
```

### `1 << 63` wraps in `i64` (SPEC §3.3)

Go computes `1 << 63` as the untyped positive constant `9223372036854775808`. When a 64-bit left shift on an untyped constant overflows `i64` (such as `1 << 63`; `-1 << 63` fits and stays untyped), Aion wraps it in `i64`, yielding typed `i64` `-9223372036854775808`. This changes both float and `u64` comparisons; write `u64(1) << 63` or `9223372036854775808.0` for positive $2^{63}$.

```go
var f float64 = 1.0
var u uint64 = 0
fmt.Print(f >= (1 << 63), " ", u >= (1 << 63)) // prints false false
```
```aion
var f f64 = 1.0
var u u64 = 0
if f >= (1 << 63) { print_str("true ") } else { print_str("false ") }
if u >= (1 << 63) { print_str("true") } else { print_str("false") } // prints true true
```

### A map is read in the order of its keys (SPEC §2.2)

Go picks a new order each time, so a correct Go program does not notice.

### Everything is computed from left to right, also a variable before a call (SPEC §3.5)

Go's rules leave open whether `n` is read before or after a call that changes it; its compiler reads it after.
Aion always reads it first. (`n += f()` reads `n` last in both.)

```go
n := 10
n = n + func() int { n = 15; return 1 }()
fmt.Print(n) // prints 16
```
```aion
var n = 10
n = n + func() i64 { n = 15
    return 1 }()
print_i64(n) // prints 11
```

The same holds for an index: in `xs[i] += f()`, Aion reads `i` before the call, Go's compiler after it.

### `std/regexp` takes the longest match, and works on bytes

| Pattern and text | Go | Aion |
| :--- | :--- | :--- |
| `a\|ab` finds in `"abc"` | `"a"`: the first choice that fits | `"ab"`: the longest |
| `^.$` on `"é"` | matches: `.` is one character | no match: `.` is one byte, and `é` has two |
| `ReplaceAll("ab", "$2$1")` with `(a)(b)` | `"ba"`: `$1` is the text of the first group | `"$2$1"`: `$` means nothing, groups only group |

### Standard library differences

| Package and call | Go | Aion |
| :--- | :--- | :--- |
| `strings.Repeat("ab", -1)`, `bytes.Repeat(b, -1)` | panics (and huge counts panic immediately on overflow) | clamps negative count to `0` and returns `""` / empty `[]u8` (huge counts loop without pre-check) |
| `url.Parse("http://[::1]:8080/a")` `Host` / `Port` | `u.Host == "[::1]:8080"` (includes port and IPv6 brackets) | `u.Host == "::1"` and `u.Port == "8080"` (split, no brackets; use `u.HostPort()`) |
| `url.Parse("http://a%40b@h/")` `User` | `u.User.Username() == "a@b"` (percent-decoded) | `u.User == "a%40b"` (kept percent-encoded) |
| `url.Parse("mailto:x@y")` | `u.Opaque == "x@y"`, `u.Path == ""` | `u.Path == "x@y"` (no `Opaque` field) |
| `url.Parse("http://host:99999/")` | accepts any all-digit port (`u.Port() == "99999"`) | rejects ports above `65535` |
| `url.Parse("http://[fe80::1%25eth0]:80/")` | `u.Hostname() == "fe80::1%eth0"` (`u.Host == "[fe80::1%eth0]:80"`) | `u.Host == "fe80::1%25eth0"` (keeps `%25`) |
| `url.Parse("///evil.com/")` formatted back | `u.String() == "///evil.com/"` | `u.ToStr() == "/%2F/evil.com/"` (escapes second `/` so a path cannot become a host) |
| `url.Parse("file:///home/adg/rabbits")` and `url.Parse("http://www.google.com/?")` formatted back | preserves empty host (`file:///...`) and bare `?` (`.../?`) | omits empty host (`file:/home/adg/rabbits`) and bare `?` (`http://www.google.com/`) |
| `url.ParseQuery("a=1&a=2")` and `"a=1&b=2;c=3"` | keeps all values (`Get("a") == "1"`); on error returns partial good pairs (`a=1`) plus error | returns `Map[str, str]` with last value (`"2"`); on bad pair returns only `Err` without partial pairs |
| `strconv.Atoi` / `ParseInt` / `ParseFloat` overflow | returns clamped `MaxInt64`/`MinInt64`/`+Inf` with `ErrRange` | returns `(0, false)` / `(0.0, false)` |
| `encoding/json` nesting limit and invalid UTF-8 | max depth `10000`; invalid UTF-8 replaced by U+FFFD | max depth `128`; invalid UTF-8 bytes preserved in strings |
| `io.ReadAll`, `io.Copy`, `io.CopyN`, `io.WriteString` on error (e.g. `CopyN(dst, src, 10)` on 3-byte `src`) | returns partial bytes/count together with the error (`(3, io.EOF)`) | returns `Err(...)` without partial bytes or partial byte count |
| `io.ReadAll` / `io.Copy` / `io.CopyN` on repeated `(0, OK)` reads | retries indefinitely with no count limit | returns `Err(ERR_INVALID)` after 100 consecutive empty reads without data or error |
| `bufio.Reader.ReadString` / `ReadBytes` at EOF or non-EOF error | returns `(partial, err)` together (both at EOF and on non-EOF error) | at EOF returns `Ok(partial)` then `Err(EOF)`; on non-EOF error restores partial bytes to buffer and returns only `Err(err)` |
| `bufio.Reader.Read` on a single `(0, OK)` read or large read (`max_bytes >= buf_size`) | returns `(0, nil)` on a single empty read; large `Read(10000)` bypasses buffer and returns 10000 bytes | retries empty reads inside `fill()` (up to 100); large `Read(10000)` fills buffer and returns `buf_size` (4096) bytes per call |
| `bufio.Scanner` / `bufio.Reader.ReadString` on an oversized inner `Read` (`len(Data) > len(p)`) | `Scanner` stops with `bufio.ErrBadReadCount`; `Reader.ReadString` panics on slice bounds | both accept oversized chunks from inner `Reader.Read` |
| `bufio.NewReader(br)` / `bufio.NewWriter(bw)` on an already-buffered value | returns `br`/`bw` unchanged if its buffer is large enough | always allocates a new wrapper buffer (no interface type assertion in Aion) |
| `bufio.Reader.Peek` edge cases | on EOF or non-EOF error: `(partial, err)`; `Peek(-1)`: `ErrNegativeCount`; `n > buf`: `ErrBufferFull` | on EOF or non-EOF error: `Err(err)` without partial bytes; `Peek(-1)`: `Ok([])`; `n > buf`: grows buffer |
| `bufio.NewReaderSize` / `NewWriterSize` small buffer, exact fill & large `Write` | reader size `< 16` becomes `16`; writer keeps `8`; 16-byte write into 16-byte writer stays buffered (error deferred to `Flush`); 10000-byte write into empty 4096 writer writes directly (`Buffered() == 0`, returns `(0, err)` on failure) | both normalize size `< 16` to `4096`; writer flushes at exact fill (reporting error immediately, `Buffered() == 0`) and chunks a 10000-byte write into 4096-byte flushes (leaving `Buffered() == 1808`, or returning `N == 4096` + error with `Buffered() == 4096` on failure) |
| `bufio.Scanner` very long lines (> 64 KB) | stops with `bufio.ErrTooLong` at 64 KB by default | no 64 KB token cap |
| `base32.Decode` (legacy) & `DecodeStrict`/`HexDecode` | `StdEncoding`/`HexEncoding` require uppercase, reject spaces, and ignore extra trailing `=` beyond required padding (`"MY======="` -> `"f"`) | legacy `Decode` accepts optional padding, lowercase, and spaces; `DecodeStrict`/`DecodeNoPadStrict` (standard `A-Z2-7`) and `HexDecode`/`HexDecodeNoPad` (extended-hex `0-9A-V`) also reject extra trailing `=` padding |
| `csv.ParseAll` variable field counts | `Reader` defaults to `FieldsPerRecord = 0` (`ErrFieldCount` on mismatch) | accepts variable field counts per row (like Go `FieldsPerRecord = -1`) |
| `pem.DecodeBlock` / `pem.DecodeAll` on a broken block before a valid block | skips broken blocks and searches forward for the next valid block | returns `Err` at the first malformed block |
| `pem.DecodeBlock` marker position & text after `-----END X-----` | requires `-----BEGIN`/`-----END` at start of a line and rejects non-whitespace trailing text on END line | matches markers mid-line and preserves trailing text after END marker in `DecodedBlock.Rest` |
| `pem.EncodeBlock` header key with `:` | `pem.Encode` returns an error | returns `str` without error (check header names before calling) |

### `std/html.UnescapeString` on >32-bit numeric character references

`html.UnescapeString("&#4294967361;")` (`2^32 + 65`): Go wraps the 32-bit `rune` accumulator and returns `"A"`; Aion saturates above `0x10FFFF` and returns `U+FFFD` (matching WHATWG HTML5).

### Value-slice mutators, `maps.Keys`/`Values`, signed zero, and math precision

| Call or expression | Go | Aion |
| :--- | :--- | :--- |
| `slices.Delete(xs, 0, 1)` (also `Compact`, `Replace`, and `Insert` when spare capacity exists) as a bare statement | mutates `xs`'s backing array in place (`Delete`/`Compact`/`Replace` shift/truncate in place; `Insert` shifts tail up when `cap > len`) | slices are CoW values; returns a new slice and leaves `xs` unchanged (assign `xs = slices.Delete[T](xs, 0, 1)`) |
| `slices.Min([]float64{0.0, math.Copysign(0, -1)})` and `slices.Max([]float64{math.Copysign(0, -1), 0.0})` | built-in `min`/`max` order `-0.0` below `0.0` | generic `<`/`>` treat `-0.0` and `0.0` as equal so the first wins (use `math.Min`/`math.Max` for signed-zero ordering); unstable `sort.Float64s` / `slices.Sort` also leave the relative bit order of `-0.0` and `0.0` unspecified in both languages |
| `-0.0` float literal | untyped constant `-0.0` evaluates to `+0.0` (`math.Signbit(-0.0)` is `false`) | preserves IEEE-754 negative zero (SPEC §1.2; `math.Signbit(-0.0)` is `true` in C; `emit-gno` preserves the sign via `1.0 / -0.0 < 0.0`, while `f64_to_bits` / `math.Signbit` are refused in `emit-gno`) |
| `for k := range maps.Keys(m)` and `for v := range maps.Values(m)` | iterates keys/values (`iter.Seq` yields elements) | `maps.Keys(m)` / `maps.Values(m)` return slices, so single-var `range` yields indices `0, 1, ...` (write `for _, k := range maps.Keys(m)` / `for _, v := range maps.Values(m)`) |
| `math.Exp`, `Log`, `Sin`, `Cos`, `Pow`, `Expm1`, `Log1p` | pure-Go algorithms (e.g. `Pow` uses repeated squaring on integer exponents, differing by ~`2e-8` from host C `libm` on `Pow(1.000000001, 1e9)`, and amd64 `Log` loses accuracy on subnormals like `5e-324`) | calls platform C `libm`; results may differ from Go beyond 1 ULP rather than matching bit-for-bit or within a fixed global bound |

## Same spelling, but the program stops

The message says why. A stop ends the whole program: no `defer` runs, and there is no `recover` (SPEC §4.4).

| Code | Go | Aion |
| :--- | :--- | :--- |
| `x + 1`, `x` the largest `i64` | wraps around | stops: `integer overflow` (§3.1); write `wrap_add(x, 1)` |
| `-x`, `x / -1`, `x` the smallest `i64` | gives `x` | stops: `integer overflow` (§3.1) |
| `x << n`, `n` 64 or more | gives 0 | stops: `shift count out of range` (§3.3) |
| `s := r`, `s.v = 3` in a call that has the `Ref` `r` | changes `r.v` | stops: `exclusivity violation` (§5.5); make `r` a `mut` parameter and write `r.v = 3`. The same call lock applies when any function or method holding a `Ref[T]` parameter or receiver (`h Ref[H]` or `mut h Ref[H]`) passes `h` to an interface whose `mut` method is called (even with `mut`, because the outer call holds the lock): take the interface parameter directly (`func process(s Swapper)`), split concrete field work from the interface call at the owner holding the local `Ref`, or inside a `mut H` method copy in/out every changed field before any `?` or `return` |
| `map_get(m, k)` on a missing key where `V` has no zero value (e.g. `Result[T, E]`) | Go `m[k]` gives zero value | stops: `map key not found` (§2.2); check `map_has(m, k)` first |
| more than 2048 calls inside each other | goes on | stops: `stack overflow` (§4.4) |

## Refused by the compiler

You cannot miss these, so this is only a list of what to write.

| Go | Aion |
| :--- | :--- |
| `int`, `string`, `byte`, `float64`, `map[K]V`, `*T` | `i64`, `str`, `u8`, `f64`, `Map[K, V]`, `Ref[T]` |
| `var x int` | `var x i64 = 0` |
| `var a, b = 1, 2` | one variable at a time; `a, b := 1, 2` and `a, b = b, a` are accepted |
| `p, p.next = p.next, nil`: the first target changes where the second is | two assignments, one below the other |
| `for i := 0; i < n; i++ { … }`; `for range n` | `var i = 0`, then `for i < n { …; i += 1 }` |
| `if x := f(); x > 0 { … }` | `x := f()` on the line before |
| `m[k]`, `v, ok := m[k]`, `m[k] = v`, `delete(m, k)` | `map_get(m, k)`, `map_has(m, k)`, `map_set(mut m, k, v)`, `map_del(mut m, k)` |
| `[]byte(s)`, `string(b)` | `str_to_bytes(s)`, `bytes_to_str(b)` |
| `x &^ y`, `^x` | `x & (-1 - y)`, `-1 - x` for signed integers |
| `1<<n - 1`, `a & 1 << 3`, `a \| b ^ c` (unparenthesized mixes where Go and Aion levels differ) | add parentheses: `(1 << n) - 1`, `(a & 1) << 3`, `(a \| b) ^ c` (refused with `E001_PARSE_ERROR`) |
| `func f() (n int, err error)` | `func f() Result[i64, str]`: results have no names |
| `f := x.m`, where `m` changes `x` | `f := func(n i64) i64 { return x.m(n) }` |
| `x.(T)`, `x.(I)` (type assertions / downcasts) | none; interface-to-interface upcasting (`var a A = b` when `B` provides every method of `A`) is supported (SPEC §2.2), while runtime downcasting is refused: use an `enum` or a method |
| `var s I = x` where `I`'s method on `T` has a `mut` or `Ref[T]` receiver (or `x` is a non-struct) | declare `var x = new(T{...})` and pass `Ref[T]` (Go also refuses plain `T` for `*T` interface methods, though Go allows direct `t.M()`); wrap non-structs in a struct |
| `chan int`, `c <- v`, `<-c`, `v, ok := <-c`, `close(c)`, `len(c)` | `Chan[i64]`, `chan_send(c, v)`, `chan_recv(c)`, `v, ok := chan_recv(c)`, `chan_close(c)`, `chan_len(c)` |
| `T{}`, `make([]T, n)`, `make(Mutex[T])`, `r, ok = <-c` for a type without a zero value (e.g. `Result[T, E]`) | refused (`E200_TYPE_ERROR`): initialize every such field, use `make([]T, 0)` or a slice literal, `make(Mutex[T], init)`, and fresh `v, ok := chan_recv(c)` |
| `go f(x)` | `_ = thread_spawn(func() i64 { … })` with `f(x)` and `return 0` in it; the closure may not use a variable that changes |
| `http.Serve(l, h)` | `http.Serve(os.net(), os.spawn(), l, router, stop)`: also a thread for each visitor, at most 100 at once; closing the channel `stop` ends it |
| `select` with receives; with one send and `default` | `switch chan_select(-1, a, b) { case 0: … }`, 0 instead of -1 with `default`; `chan_try_send(c, v)` |
| variables of a package | pass a value, or keep them in a struct |
| `struct` embedding, `goto`, labels, `fallthrough`, variadic functions, `[...]T` inferred array length | none (fixed-size `[N]T` stack arrays are supported with a 64 KiB per-array/struct limit and 128 KiB per-function stack budget, SPEC §2.2) |
| `any` and `interface{}` as the type of a value | none, on purpose: use a type parameter, an `enum` or an interface with methods |
| `recover` | none, on purpose: a stop means a bug, and what was proven no longer holds. For an error that may happen return a `Result`; for work that may stop start a child program (`std/exec`) |

A `nil` channel does not wait for ever: sending gives -1, receiving ends at once, and closing it does nothing.

## How we look for more

`src/go2ao` translates the programs of Go's own test folder and compares both languages, and it asks Aion
about the mistakes that Go must refuse there:
[`eval/gocorpus/README.md`](../eval/gocorpus/README.md).
