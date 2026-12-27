# Differences from Go

Aion looks like Go on purpose. Where it is spelled the same it should mean the same, or else be refused.
This page lists the exceptions. `TestDifferencesFromGo` runs every example below on Go and on Aion.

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

To share, put the slice in a struct behind a `Ref[T]`, or pass it as `mut`.
A function that writes to a slice parameter without `mut` is refused (`E103_IMMUTABLE_MUT`).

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

Write the type: `var x f64 = 0.1`.

### A map is read in the order of its keys (SPEC §2.2)

Go picks a new order each time, so a correct Go program does not notice.

## Same spelling, but the program stops

The message says why. A stop ends the whole program: no `defer` runs, and there is no `recover` (SPEC §4.4).

| Code | Go | Aion |
| :--- | :--- | :--- |
| `x + 1`, `x` the largest `i64` | wraps around | stops: `integer overflow` (§3.1); write `wrap_add(x, 1)` |
| `-x`, `x / -1`, `x` the smallest `i64` | gives `x` | stops: `integer overflow` (§3.1) |
| `x << n`, `n` 64 or more | gives 0 | stops: `shift count out of range` (§3.3) |
| more than 2048 calls inside each other | goes on | stops: `stack overflow` (§4.4) |

## A mistake in Go, but Aion says nothing yet

Go refuses these. Aion compiles them, and nobody has decided that it should.
Do not count on them: a later version may refuse them.

| Mistake | Example | What Aion does |
| :--- | :--- | :--- |
| `func init()` | `func init() { load() }` | it is an ordinary function, so nothing calls it (Go does) |
| a number and a bool stand for each other | `if n { … }`, `f(true)` for an `i64` | not 0 is true; true is 1 |
| the same case twice | `case 1: … case 1: …` | the first one counts |
| a value that nobody uses | `x == 1`, `append(a, 0)`, `defer 0` | it is thrown away |
| a variable that nobody uses | `x := 1` | nothing |
| _ = f(), where f does not give one value | `_ = f()` | it calls `f` |
| a field and a method with the same name | `s.B`, `s.B()` | both work |
| a method for a built-in type | `func (n i64) Twice() i64` | it works |
| a method named _ | `type I interface { _() }` | nothing |
| a nil without a type | `nil == nil` | true |

## Refused by the compiler

You cannot miss these, so this is only a list of what to write.

| Go | Aion |
| :--- | :--- |
| `int`, `string`, `byte`, `float64`, `map[K]V`, `*T` | `i64`, `str`, `u8`, `f64`, `Map[K, V]`, `Ref[T]` |
| `var x int` | `var x i64 = 0` |
| `var a, b = 1, 2`; `a, b = b, a` | one variable at a time |
| `for i := 0; i < n; i++ { … }`; `for range n` | `var i = 0`, then `for i < n { …; i += 1 }` |
| `if x := f(); x > 0 { … }` | `x := f()` on the line before |
| `m[k]`, `v, ok := m[k]`, `m[k] = v`, `delete(m, k)` | `map_get(m, k)`, `map_has(m, k)`, `map_set(mut m, k, v)`, `map_del(mut m, k)` |
| `[]byte(s)`, `string(b)`, `s < t` | `str_to_bytes(s)`, `bytes_to_str(b)`, `str_cmp(s, t) < 0` |
| `a \| b` of two `uint8` | `u8(a \| b)`: `&`, `\|`, `^`, `<<` and `>>` of small integers give an `i64` |
| `x &^ y`, `^x` | `x & (-1 - y)`, `-1 - x` for signed integers |
| `func f() (n int, err error)` | `func f() Result[i64, str]`: results have no names |
| a function type with several results | return a struct |
| variables of a package | pass a value, or keep them in a struct |
| arrays, `struct` embedding, `goto`, labels, `fallthrough`, `recover`, variadic functions | none |

## How we look for more

`src/go2ao` translates the programs of Go's own test folder and compares both languages, and it asks Aion
about the mistakes that Go must refuse there:
[`eval/gocorpus/README.md`](../eval/gocorpus/README.md).
