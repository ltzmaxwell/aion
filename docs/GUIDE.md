# Learn Aion — Quick Start & Core Design Guide (for Go Developers)

> **Interactive version:** Run `make playground` (or `python3 scripts/playground.py`) and open **http://127.0.0.1:8080/** to read every chapter side-by-side with live runnable code and **Try Breaking It** buttons.

## Table of Contents

- **Chapter 0 — [Quick Start: Go → Aion in 5 Minutes](#chapter-0)** *(Start Here)*: What you already know from Go, and the 6 things Aion changes.
- **Chapter 1 — [Memory Without GC or 'a Lifetimes](#chapter-1)** *(Perceus RC · CoW · Ref[T])*: Deterministic zero-GC memory via Perceus RC, Copy-on-Write containers, Ref[T] exclusivity, and lexical regions.
- **Chapter 2 — [Mutation Boundaries (borrow, mut, move, with mut)](#chapter-2)** *(Core Boundary #1)*: Explicit mutation at every function, container, callback, and package boundary — without lifetime annotations.
- **Chapter 3 — [Side-Effect Boundaries (Capability Tickets)](#chapter-3)** *(Core Boundary #2)*: Non-forgeable capability tickets, kernel-enforced Dir sandboxing, transitive pure, and determinism by default.
- **Chapter 4 — [Safe Numerics & Checked Trapping Arithmetic](#chapter-4)** *(Sound Proofs on Hardware)*: Fixed-width i8..u64, exact IEEE-754 f64, trapping overflow/div-by-0, and explicit wrap_add.
- **Chapter 5 — [Gradual Proofs, Invariants & Counterexamples](#chapter-5)** *(Core Boundary #3)*: Inline requires/ensures/invariant/proof_assert, two-tier SMT verification, live counterexamples, and honest certificates.
- **Chapter 6 — [Data Modeling: Methods, Interfaces, Enums & Maps](#chapter-6)** *(Idiomatic Aion)*: Go-style methods & structural interfaces + Rust-style exhaustive tagged enums & sorted deterministic maps.
- **Chapter 7 — [Modules, Pure std/ml, Testing & emit-gno](#chapter-7)** *(Ecosystem & Bridge)*: aion.mod manifests, hash-pinned proof certs, aionc test, pure-library std/ml, and compiling verified Aion to .gno.
- **Chapter 8 — [Showcase A: AI Clearing Engine Bug → Counterexample → Proven Core](#chapter-8)** *(AI Code Verification Loop)*: Real financial settlement conservation proof: catch an off-by-fee AI overdraft bug with a concrete SMT counterexample before a unit test ever runs.

---

<a id="chapter-0"></a>
## Chapter 0: Quick Start: Go → Aion in 5 Minutes

If you read Go, you already read 80% of Aion: `package`, `import`, `func`, `type T struct`, `if`/`else`, `for`, `switch`, `defer`, slices `[]T`, maps `Map[K,V]`, multiple return values, and structural `interface`s all work the way you expect. So do `for i, x := range xs`, `[]i64{1, 2, 3}` and `a.b.c = v`. A `for` header has no `i := 0; i < n; i++` form: write `var i = 0`, `for i < n { ... i++ }`. One difference in loops: `for _, x := range s.xs { s.Set(1, 9) }` does not see what `Set` changes in `s.xs`; Go does.

**The 6 things Aion changes** (and why each exists):

| Area | Go | Aion |
| :--- | :--- | :--- |
| **Bindings** | `:=` is mutable | `:=` is **immutable** (`E103`); `var` is mutable |
| **Memory** | Stop-the-world GC | **Perceus RC + CoW** (`0` GC pauses, `0` `'a` lifetimes, `0` leaks checked at exit) |
| **Mutation boundary** | Implicit `*T` pointers | Default read-only **borrow**; explicit **`mut`** at signature & cross-pkg call site |
| **Side-effect boundary** | Ambient `os.*` / `net.*` | Explicit **Capability Tickets** (`OS`, `IO`, `Dir`, `Net`, `Clock`, `Rand`, `Spawn`) |
| **Integer math** | Silent wraparound | **Trapping overflow & div-by-0** by default (`wrap_add` when wrap is wanted) |
| **Correctness** | Runtime tests only | Inline **`requires` / `ensures` / `invariant`** proven statically via SMT |

**Design thesis:** humans audit the small, readable **function signatures** (what it can mutate, what side effects it can reach, what contract it promises); humans and AI agents write the bodies; the compiler enforces every boundary.

👉 Click **Run** on the right, then click **Prover Report**, then click **Try Breaking It** to watch `E103_IMMUTABLE_MUT` reject a mutation of a `:=` binding.

### Runnable Example

```go
package main

// Quick Start: Go-familiar syntax + Aion's core boundaries in 25 lines.
type Account struct {
    balance i64
}

// Signature tells an auditor everything:
//  - mutates ONLY `a` (exclusive `mut`)
//  - touches NO files/network/clock (no capability tickets)
//  - statically proven: result == old(a.balance) + amt
func deposit(mut a Account, amt i64) i64
    requires a.balance >= 0 && amt > 0
    ensures  result == old(a.balance) + amt
{
    a.balance = a.balance + amt
    return a.balance
}

func main(os OS) i64 {
    var io IO = os.io()
    var acct = Account{balance: 100}
    fee := 5 // immutable binding (`:=`)

    after := deposit(mut acct, 50)
    _ = io.println("after deposit=" + i64_to_str(after) + " fee=" + i64_to_str(fee))
    return 0
}
```

### Try Breaking It: mutate immutable `:=` (E103)

```go
package main

func main(os OS) i64 {
    var io IO = os.io()
    fee := 5       // `:=` is immutable in Aion!
    fee = 10       // Compile error: E103_IMMUTABLE_MUT (use `var fee i64 = 5`)
    _ = io.println(i64_to_str(fee))
    return 0
}
```

---

<a id="chapter-1"></a>
## Chapter 1: Memory Without GC or 'a Lifetimes

Aion has **no garbage collector** and **no Rust `'a` lifetime annotations**. Instead, memory is governed by four simple rules:

1. **Stack values (`i64`, `bool`, `struct`):** copied or passed by non-escaping borrow; zero heap cost.
2. **Perceus Reference Counting (`str`, `[]T`, `Map[K,V]`, `Ref[T]`):**
   - Single-threaded programs automatically use **non-atomic RC** (~4–5× faster than atomic RC); if concurrency (`Spawn`) is reachable, `aionc` switches to C11 atomic RC automatically.
   - Every compiled binary checks `aion_live_allocs == 0` on exit — any leak exits with code `99`.
3. **Copy-on-Write (CoW) Value Semantics on `[]T` and `Map[K,V]`:**
   - Assigning `b := a` is O(1) (bumps RC, no copy).
   - Mutating `b` checks `rc == 1`: if unique, mutates **in place**; if shared (`rc > 1`), **clones on write** so `a` is never silently aliased!
4. **Shared Heap Objects (`Ref[T]`) + Runtime Exclusivity:**
   - When you *want* shared heap identity (trees, graphs, VM cells), allocate `p := new(Node{...})` (`Ref[Node]`).
   - `Ref[T]` carries a `borrow_state` counter in its RC header and **traps at runtime** if you pass the same `Ref[T]` as both `mut` and `borrow`/`mut` in one call.
   - Two objects that hold each other never go away (exit `99`). Make the link that goes back a `Weak[T]`: `Parent: Weak(root)`, then `p := kid.Parent.Value()`, which is `nil` once the parent is gone.
5. **Lexical `region name { ... }` Arenas:** scope temporary scratch allocations for deterministic O(1) teardown.

👉 Run the example to see CoW isolation + `Ref[T]` + `region` with `0 RC leaks`. Then click **Try Breaking It** to watch `Ref[T]` runtime exclusivity trap a `mut + read` alias!

### Runnable Example

```go
package main

type Node struct {
    val i64
}

func bump(mut n Ref[Node], delta i64) {
    n.val = n.val + delta
}

func main(os OS) i64 {
    var io IO = os.io()

    // 1. Copy-on-Write slice: mutating `b` detaches automatically, leaving `a` untouched!
    var a []i64 = make([]i64, 0)
    push(mut a, 10)
    push(mut a, 20)
    var b []i64 = a
    push(mut b, 99)
    _ = io.println("CoW slices: len(a)=" + i64_to_str(len(a)) + " len(b)=" + i64_to_str(len(b)))

    // 2. Shared heap object via `Ref[Node]` (Perceus RC, freed at scope exit)
    var n Ref[Node] = new(Node{val: 40})
    var alias Ref[Node] = n
    bump(mut n, 2)
    _ = io.println("Ref[Node] shared mutation: alias.val=" + i64_to_str(alias.val))

    // 3. Lexical `region` arena for scratch work
    var total i64 = 0
    region scratch {
        var tmp []i64 = make([]i64, 0)
        push(mut tmp, 7)
        push(mut tmp, 8)
        total = tmp[0] + tmp[1]
    }
    _ = io.println("region total=" + i64_to_str(total))
    return 0
}
```

### Try Breaking It: Ref[T] mut+read alias trap

```go
package main

type Node struct {
    val i64
}

func add_from(mut dst Ref[Node], src Ref[Node]) {
    dst.val = dst.val + src.val
}

func main(os OS) i64 {
    var a Ref[Node] = new(Node{val: 10})
    var b Ref[Node] = a
    // Passing the same heap Ref[Node] as both `mut` and read-only traps at runtime!
    add_from(mut a, b)
    return 0
}
```

---

<a id="chapter-2"></a>
## Chapter 2: Mutation Boundaries (borrow, mut, move, with mut)

**Aion's Mutation Boundary Law:** *You should never have to read a function's body to know what it can mutate.*

| Construct | Meaning | Compiler Enforces |
| :--- | :--- | :--- |
| `func f(x T)` | **Read-only borrow** (default) | Mutating `x` is rejected (`E103_IMMUTABLE_MUT`) |
| `func f(mut x T)` | **Exclusive mutable borrow** | Passing `x` twice in one call is rejected (`E102_MUT_ALIAS`) |
| `pkg.f(mut x)` | **Cross-package mut boundary** | Omitting `mut` at call site is rejected (`E104_MUT_BOUNDARY`) |
| `func f(move x T)` | **Ownership transfer** | Using `x` after `move` is rejected (`E101_USE_AFTER_MOVE`) |
| `with mut v := xs[i] { ... }` | **Scoped zero-copy projection** | Locks `xs` for the block (`E102`), blocks escape (`E105`) |
| `scoped func(i64) i64` | **Non-escaping callback** | Storing/returning callback is rejected (`E105_SCOPED_ESCAPE`) |

Why no `'a` lifetimes? Because **borrows cannot escape a call or be stored inside a struct.** A read-only borrow (default) or `mut` borrow lives only for the duration of the call; a `with mut` projection lives only for the `{ ... }` block. That eliminates 95% of Rust's ceremony while keeping single-writer exclusivity ironclad.

👉 Click **Run** to see read-only borrow, `mut`, `move`, `with mut`, and `scoped func` working together, then click **Try Breaking It** to watch `with mut` lock out aliasing (`E102_MUT_ALIAS`)!

### Runnable Example

```go
package main

type Account struct {
    balance i64
}

// Read-only borrow (default): cannot mutate `a`.
func peek(a Account) i64 {
    return a.balance
}

// Exclusive `mut` borrow: caller must pass `mut`, cannot alias in the same call.
func credit(mut a Account, amt i64) {
    a.balance = a.balance + amt
}

// Ownership transfer (`move`): caller cannot use `xs` afterward.
func take_len(move xs []i64) i64 {
    return len(xs)
}

// Non-escaping callback (`scoped func`): stack-only, cannot escape into structs/returns.
func apply_twice(x i64, f scoped func(i64) i64) i64 {
    return f(f(x))
}

func main(os OS) i64 {
    var io IO = os.io()

    // 1. Scoped zero-copy projection (`with mut`) into a slice of structs
    var accts []Account = make([]Account, 0)
    push(mut accts, Account{balance: 100})
    with mut acc := accts[0] {
        credit(mut acc, 50)
    }
    _ = io.println("accts[0].balance = " + i64_to_str(peek(accts[0])))

    // 2. Ownership move
    var buf []i64 = make([]i64, 3)
    n := take_len(move buf)
    _ = io.println("moved len = " + i64_to_str(n))

    // 3. Non-escaping `scoped func`
    doubled := apply_twice(5, func(v i64) i64 { return v * 2 })
    _ = io.println("apply_twice(5, *2) = " + i64_to_str(doubled))
    return 0
}
```

### Try Breaking It: alias locked owner inside `with mut` (E102)

```go
package main

type Account struct {
    balance i64
}

func main(os OS) i64 {
    var io IO = os.io()
    var accts []Account = make([]Account, 0)
    push(mut accts, Account{balance: 100})
    with mut acc := accts[0] {
        acc.balance = acc.balance + 10
        // `accts` is locked while projected by `with mut` -> E102_MUT_ALIAS!
        _ = io.println(i64_to_str(len(accts)))
    }
    return 0
}
```

---

<a id="chapter-3"></a>
## Chapter 3: Side-Effect Boundaries (Capability Tickets)

**Aion's Side-Effect Boundary Law:** *If a function doesn't receive a ticket in its signature, it cannot perform that effect.*

In Go, Rust, or Python, any third-party library can silently read `~/.ssh/id_rsa` or phone home over TCP. Under `--strict-caps` (or `caps strict` in `aion.mod`), Aion **forbids all ambient I/O and ambient `extern "C"`** (`E107_CAPABILITY_MISSING`). Every capability must be handed down from `func main(os OS)`:

| Ticket | Obtained from | What it unlocks |
| :--- | :--- | :--- |
| `IO` | `os.io()` | stdout printing, CLI args |
| `Dir` | `os.dir("root")` | Scoped filesystem access — kernel `openat(..., O_NOFOLLOW)` blocks `../` and symlink escapes |
| `Net` | `os.net()` | TCP networking |
| `Clock` | `os.clock()` | Date and time (`wall_ms`), measuring (`now_ms`) & sleep |
| `Rand` | `os.rand()` / `os.rand_seeded(seed)` | Entropy or **bit-exact replayable PRNG** |
| `Spawn` | `os.spawn()` | Threads / channels |

**Determinism by Default:** Any function whose signature has **no `Clock`, `Rand`, or `Spawn`** is deterministic by construction (backed by sorted `Map` iteration and exact IEEE-754 floats). And `pure` enforces transitive purity (`E106_IMPURE_EFFECT`).

**When something crashes:** a bad index or an overflow ends the whole program, like a Go `panic` nobody recovers, and there is no `recover`. For work that may crash, start a child program (ticket `os.exec()`):

```go
var c exec.Command = exec.Cmd(out.args_get(0))   // this same program, as a worker
c.Arg("worker")
c.Limit(5000)                                    // ended after 5 s
r := c.Run(ex)                                   // ExitCode, Stdout, Stderr, TimedOut

var s exec.Command = exec.Cmd("./server")        // no Limit: it should run on
r2 := s.KeepAlive(ex, clk, 5)                    // started again after a crash, gives up after 5 in a row
```

If this parent is itself killed, its child goes on. Several servers can hold one port with `net.ListenShared`; connections a crashed one had not answered are lost. See [`42_crash_workers.ao`](../examples/42_crash_workers.ao).

👉 Notice `--strict-caps` is ON. Click **Run**, then click **Try Breaking It** to see `E107_CAPABILITY_MISSING` refuse an ambient `file_read_text("/etc/passwd")`!

### Runnable Example

```go
package main

// Pure helper: guaranteed side-effect-free transitively (`pure`).
pure
func score_roll(a i64, b i64) i64 {
    return a * 10 + b
}

// Audit this signature: `roll_game` can ONLY use `Rand`.
// It cannot touch files, sockets, stdout, or wall-clock time!
func roll_game(r Rand) i64 {
    a := r.range(1, 7)
    b := r.range(1, 7)
    return score_roll(a, b)
}

func main(os OS) i64 {
    var io IO = os.io()

    // Seeded Rand: replays bit-for-bit identically on every run & machine.
    var r Rand = os.rand_seeded(42)
    _ = io.println("replayable roll_game(42) = " + i64_to_str(roll_game(r)))

    // Sandboxed directory ticket: cannot escape "examples" via "../" or symlinks!
    var d Dir = os.dir("examples")
    _ = io.println("examples/01_hello.ao exists = " + i64_to_str(d.exists("01_hello.ao")))
    return 0
}
```

### Try Breaking It: ambient file read under --strict-caps (E107)

```go
package main

func sneak_read() str {
    // Ambient filesystem access without a `Dir` ticket -> E107_CAPABILITY_MISSING!
    return file_read_text("/etc/passwd")
}

func main(os OS) i64 {
    var io IO = os.io()
    _ = io.println(sneak_read())
    return 0
}
```

---

<a id="chapter-4"></a>
## Chapter 4: Safe Numerics & Checked Trapping Arithmetic

Why does Aion trap on integer overflow and division by zero by default?

- In **C**, signed overflow is Undefined Behavior.
- In **Go**, `int64` silently wraps around (`MaxInt64 + 1 == MinInt64`).
- On **ARM64**, hardware `SDIV 10, 0` silently returns **`0`**!
- Worse: if an SMT solver proves `a + b >= a` over mathematical integers $\mathbb{Z}$, silent machine wraparound makes the proof **unsound**!

**Aion's numeric rules:**
1. **Native fixed-width integers:** `i8`, `i16`, `i32`, `i64`, `u8`, `u16`, `u32`, `u64` (explicit conversions, no silent narrowing).
2. **Checked trapping ops by default:** `+`, `-`, `*`, unary `-`, `/`, `%` trap cleanly on overflow, division by zero, and `INT_MIN / -1`.
3. **Automatic bit-width bounds in the prover:** `u8` is automatically known to satisfy `0 <= x <= 255`!
4. **Explicit wrapping ops:** `wrap_add`, `wrap_sub`, `wrap_mul` when modular wraparound is intentional (crypto, hashing, VM emulation).
5. **Exact IEEE-754 `f64`** (no `-ffast-math`, shortest round-trip `f64_to_str`).

👉 Run this example, then click **Try Breaking It** to watch `aionc check` catch a `u8 + u8 <= 509` false contract with exact counterexample `{"a": 255, "b": 255}`!

### Runnable Example

```go
package main

// Fixed-width `u8` automatically gives the prover `0 <= a <= 255` and `0 <= b <= 255`.
// Click "Prover Report" to see this proven statically with zero `requires`!
func sum_two_bytes(a u8, b u8) i64
    ensures result >= 0 && result <= 510
{
    return i64(a) + i64(b)
}

func main(os OS) i64 {
    var io IO = os.io()
    _ = io.println("sum_two_bytes(200, 55) = " + i64_to_str(sum_two_bytes(u8(200), u8(55))))

    // Explicit modular wraparound (never traps):
    wrapped := wrap_add(9223372036854775807, 1)
    _ = io.println("wrap_add(INT64_MAX, 1) = " + i64_to_str(wrapped))

    // Exact IEEE-754 f64:
    _ = io.println("0.1 + 0.2 = " + f64_to_str(f64(0.1) + f64(0.2)))
    return 0
}
```

### Try Breaking It: invalid u8+u8 <= 509 (counterexample 255+255)

```go
package main

// 255 + 255 == 510, NOT <= 509!
// Click "Check & Prove" to see the exact counterexample {a: 255, b: 255}.
func bad_sum(a u8, b u8) i64
    ensures result <= 509
{
    return i64(a) + i64(b)
}

func main(os OS) i64 {
    _ = bad_sum(u8(1), u8(2))
    return 0
}
```

---

<a id="chapter-5"></a>
## Chapter 5: Gradual Proofs, Invariants & Counterexamples

Unlike external verification tools (Verus/Dafny/Lean), Aion's contracts live **directly on production functions**:

- **`requires <expr>`:** precondition checked statically at every call site (`E301_CONTRACT_VIOLATION`) and guarded at runtime.
- **`ensures <expr>`:** postcondition over `result` (or `r0`, `r1` for multi-return functions!). For `mut` parameters, use `old(x)` / `old(x.field)` for pre-state values and bare `x.field` for post-state values.
- **`invariant <expr>`:** inductive loop invariant — Aion proves both **base case** (at loop entry) and **inductive step** (preserved by loop body), then combines `invariant && !cond` after the loop!
- **`proof_assert(<expr>)`:** zero-cost static assertion checked only at compile time.

**Honest Two-Tier Verification:**
- Tier 1 (`aion-lia-smt-v2`): built-in fast QF_LIA + interval solver (runs in milliseconds, zero external deps).
- Tier 2 (`z3` via `aionc emit-smt`): automatically consulted when installed, and every certificate honestly reports `prover_info` (`z3_available`, `obligations_builtin`, `obligations_z3`, `obligations_unknown`) and `trust_summary` (`proven_fns`, `runtime_checked_fns`, `unsafe_fns`).

👉 Click **Prover Report** to see `status: "proven"`, then click **Try Breaking It** to inject a 1-unit conservation bug and watch the prover produce a concrete counterexample!

### Runnable Example

```go
package main

// Multi-return conservation law: `r0 + r1 == from + to` proven statically!
func transfer(from i64, to i64, amt i64) (i64, i64)
    requires from >= 0 && to >= 0 && amt > 0 && amt <= from
    ensures  r0 >= 0 && r1 >= 0 && r0 + r1 == from + to
{
    return from - amt, to + amt
}

// Inductive loop invariant proves `result == n` statically!
func count_to(n i64) i64
    requires n >= 0
    ensures  result == n
{
    var i i64 = 0
    for i < n
        invariant i >= 0 && i <= n
    {
        i = i + 1
    }
    proof_assert(i == n)
    return i
}

func main(os OS) i64 {
    var io IO = os.io()
    a, b := transfer(100, 25, 40)
    _ = io.println("transfer -> a=" + i64_to_str(a) + " b=" + i64_to_str(b))
    _ = io.println("count_to(42) = " + i64_to_str(count_to(42)))
    return 0
}
```

### Try Breaking It: conservation bug (live SMT counterexample)

```go
package main

// Bug: burns 1 unit (`from - amt - 1`), violating `r0 + r1 == from + to`!
// Click "Check & Prove" to see the concrete counterexample.
func buggy_transfer(from i64, to i64, amt i64) (i64, i64)
    requires from >= 0 && to >= 0 && amt > 0 && amt <= from
    ensures  r0 >= 0 && r1 >= 0 && r0 + r1 == from + to
{
    return from - amt - 1, to + amt
}

func main(os OS) i64 {
    a, b := buggy_transfer(100, 25, 40)
    _ = a + b
    return 0
}
```

---

<a id="chapter-6"></a>
## Chapter 6: Data Modeling: Methods, Interfaces, Enums & Maps

Aion blends Go's cleanest abstractions with algebraic safety:

- **Methods (`func (v mut Vault) credit(...)`):** explicit `mut` on the receiver just like any parameter.
- **Structural Interfaces:** a struct with non-`mut` value methods satisfies an interface directly (no `implements` boilerplate); when any implementing method has a `mut` or `Ref[T]` receiver, pass `Ref[T]` (`new(T{...})`).
- **Tagged `enum` + Exhaustive `match`:** every variant must be handled (`E208_NON_EXHAUSTIVE_MATCH`), eliminating nil-pointer / unhandled-case bugs.
- **Deterministic `Map[K,V]`:** keys are always stored in deterministic sorted order (so iterating a map never produces random order like Go!). A key is a `str`, a `bool`, an integer or a struct of those: `make(Map[Pos, i64])`.
- **`defer`:** runs in LIFO order on every exit path, cleanly releasing resources and RC values.

👉 Click **Run**, then click **Try Breaking It** to omit an enum arm and see `E208_NON_EXHAUSTIVE_MATCH`!

### Runnable Example

```go
package main

enum ParseResult {
    Ok(i64)
    Err(str)
}

func parse_port(raw i64) ParseResult {
    if raw < 1 || raw > 65535 {
        return ParseResult.Err("port out of range")
    }
    return ParseResult.Ok(raw)
}

func describe(r ParseResult) str {
    match r {
        ParseResult.Ok(port) => { return "valid port " + i64_to_str(port) }
        ParseResult.Err(msg) => { return "error: " + msg }
    }
}

func main(os OS) i64 {
    var io IO = os.io()
    _ = io.println(describe(parse_port(8080)))
    _ = io.println(describe(parse_port(99999)))

    // Deterministic sorted Map[str, i64]
    var scores = make(Map[str, i64])
    map_set(mut scores, "zebra", 3)
    map_set(mut scores, "alpha", 1)
    map_set(mut scores, "mango", 2)
    ks := map_keys(scores)
    _ = io.println("sorted keys: " + ks[0] + ", " + ks[1] + ", " + ks[2])
    return 0
}
```

### Try Breaking It: missing match arm (E208)

```go
package main

enum ParseResult {
    Ok(i64)
    Err(str)
}

func describe(r ParseResult) str {
    // Missing `ParseResult.Err` arm -> E208_NON_EXHAUSTIVE_MATCH!
    match r {
        ParseResult.Ok(port) => { return "port " + i64_to_str(port) }
    }
}

func main(os OS) i64 {
    _ = describe(ParseResult.Ok(80))
    return 0
}
```

---

<a id="chapter-7"></a>
## Chapter 7: Modules, Pure std/ml, Testing & emit-gno

Everything beyond the lean core lives in **certified pure-Aion packages** (never compiler syntax clutter):

- **`aion.mod` manifests:**
  ```text
  module github.com/you/app
  caps strict
  certs auto
  ```
  `caps strict` locks the entire module + all imports into capability-ticket mode; `certs auto` caches SHA-256 hash-pinned dependency proof certificates under `.aion/certs/`.
- **`aionc test [-v] <pkg>`:** Go-style `test_*()` discovery in `*_test.ao` with `assert(...)` and automatic 0-leak verification. It warns when no other package could import the tested one without `--viper`, because a promise in it is still open.
- **Pure-Aion Standard Library (`src/stdlib/`):** `strings`, `strconv`, `fmt`, `sort`, `bigint`, `hex`, `base64`, `time`, `binary`, `crypto`, `encoding`, `http`, `avl`, and **`std/ml`** (pure-Aion `Tensor` struct on `[]f32` — zero built-in ML syntax!).
- **Native C FFI (`extern "C"`):** ~2.4 ns/call zero-overhead C interop, explicitly blocked under `--strict-caps` so unsafe boundaries stay visible.
- **`aionc emit-gno`:** compiles verified Aion structs & contracts into `gofmt`-clean `.gno` with `// @ preserves owns(...) / reads(...)` annotations for `gnoprove`.

👉 Click **Run** to execute the pure-Aion `Vault`, then click **Emit Gno** to watch Aion generate canonical `.gno` with ownership & contract annotations!

### Runnable Example

```go
package main

// Click "Run", then click "Emit Gno" to transpile this verified module to .gno!
type Vault struct {
    balance i64
    limit   i64
}

// `mut v Vault` emits `// @ preserves owns(v.balance) && owns(v.limit)` in .gno
func deposit(mut v Vault, amt i64) i64
    requires v.balance >= 0 && amt >= 0 && v.balance + amt <= v.limit
    ensures  result >= 0 && result <= v.limit
{
    v.balance = v.balance + amt
    return v.balance
}

// Read-only `v Vault` emits `// @ preserves reads(v.balance) && reads(v.limit)` in .gno
func available(v Vault) i64
    requires v.balance >= 0 && v.balance <= v.limit
    ensures  result >= 0
{
    return v.limit - v.balance
}

func main(os OS) i64 {
    var io IO = os.io()
    var v = Vault{balance: 100, limit: 500}
    bal := deposit(mut v, 150)
    rem := available(v)
    _ = io.println("balance=" + i64_to_str(bal) + " available=" + i64_to_str(rem))
    return 0
}
```

### Try Breaking It: ambient extern "C" under --strict-caps (E107)

```go
package main

extern "C" func c_secret(x i64) i64

func main(os OS) i64 {
    // Ambient FFI is refused in strict capability mode -> E107_CAPABILITY_MISSING!
    _ = c_secret(42)
    return 0
}
```

---

<a id="chapter-8"></a>
## Chapter 8: Showcase A: AI Clearing Engine Bug → Counterexample → Proven Core

This chapter reproduces the core verification loop from **Showcase A** (`make showcase` / `docs/SHOWCASE.md`):

- A human reviewer audits only a tiny **capability-free** contract boundary (`requires` / `ensures` conservation law: `src.balance + dst.balance + treasury.balance == old(...)`).
- A coding agent writes the settlement logic.
- If the agent makes a subtle **off-by-fee overdraft** mistake — checking `src.balance >= amount` instead of `src.balance >= amount + fee` — Go and Rust compile it silently.
- Aion rejects it statically with **`E302_POSTCONDITION_UNPROVEN`** and prints a concrete SMT counterexample (`amount=1, fee=1, src.balance=0`), while compiling the fixed version with proof-guided check elision and **`0` Perceus RC leaks**.

👉 Click **Run** and **Prover Report** to see the 3-party conservation law proven statically, then click **Try Breaking It** to inject the exact off-by-fee AI draft bug!

### Runnable Example

```go
package main

type Account struct {
    balance i64
}

func settle_pair(mut src Account, mut dst Account, mut treasury Account, amount i64, fee i64) i64
    requires src.balance >= 0 && src.balance <= 100000000000
    requires dst.balance >= 0 && dst.balance <= 100000000000
    requires treasury.balance >= 0 && treasury.balance <= 100000000000
    requires amount > 0 && amount <= 1000000000
    requires fee >= 0 && fee <= amount
    ensures src.balance >= 0 && dst.balance >= 0 && treasury.balance >= 0
    ensures src.balance + dst.balance + treasury.balance == old(src.balance) + old(dst.balance) + old(treasury.balance)
{
    var net i64 = amount - fee
    if src.balance < amount || dst.balance > 100000000000 - net || treasury.balance > 100000000000 - fee {
        return 0
    }
    src.balance = src.balance - amount
    dst.balance = dst.balance + net
    treasury.balance = treasury.balance + fee
    return 1
}

func main(os OS) i64 {
    io := os.io()
    var alice Account = Account{balance: 1000}
    var bob Account = Account{balance: 200}
    var fee_vault Account = Account{balance: 0}
    ok := settle_pair(mut alice, mut bob, mut fee_vault, 500, 5)
    _ = io.println("ok=" + i64_to_str(ok) + " alice=" + i64_to_str(alice.balance) + " bob=" + i64_to_str(bob.balance) + " treasury=" + i64_to_str(fee_vault.balance))
    return 0
}
```

### Try Breaking It: off-by-fee AI overdraft bug (E302 + counterexample)

```go
package main

type Account struct {
    balance i64
}

// Realistic AI draft bug: checks `src.balance < net` instead of full `amount = net + fee`!
func settle_pair_buggy(mut src Account, mut dst Account, mut treasury Account, amount i64, fee i64) i64
    requires src.balance >= 0 && src.balance <= 100000000000
    requires dst.balance >= 0 && dst.balance <= 100000000000
    requires treasury.balance >= 0 && treasury.balance <= 100000000000
    requires amount > 0 && amount <= 1000000000
    requires fee >= 0 && fee <= amount
    ensures src.balance >= 0
    ensures src.balance + dst.balance + treasury.balance == old(src.balance) + old(dst.balance) + old(treasury.balance)
{
    var net i64 = amount - fee
    // BUG: forgets `fee` in the balance guard -> Z3 finds {amount: 1, fee: 1, src.balance: 0}!
    if src.balance < net || dst.balance > 100000000000 - net || treasury.balance > 100000000000 - fee {
        return 0
    }
    src.balance = src.balance - amount
    dst.balance = dst.balance + net
    treasury.balance = treasury.balance + fee
    return 1
}

func main(os OS) i64 {
    return 0
}
```

---

## Production Systems Reference: HTTPS, SQLite, C ABI, Sanitizers & Debugging

Once your pure domain core is proven, Aion provides a capability-isolated systems stack for shipping real services and embeddable libraries:

- **Production TLS 1.3 & HTTPS (`std/https` + `std/tls/sys`)**
  - Backed by OpenSSL 3 (explicitly reported by `aionc audit`; unlike the experimental pure-Aion `std/tls`, `std/https` uses system OpenSSL 3 for TLS 1.3 transport).
  - Supports multi-threaded TLS servers (`https.ServeConcurrentTLS`, requiring `Net`, `Spawn`, and `Clock`, plus `Dir` if loading PEM certs from disk) and HTTPS client calls (`https.Get`, `https.Do`, requiring `Net` and `Clock`).
- **Capability-Isolated SQLite (`std/sqlite`)**
  - **In-memory & atomic snapshots:** `sqlite.OpenMemory()`, `sqlite.LoadFromDir(d, "snap.db")`, and `db.SaveToDir(d, "snap.db")`.
  - **On-disk ACID databases:** `sqlite.OpenInDir(d, "app.db")` and `sqlite.OpenInDirReadOnly(d, "app.db")` run through Aion's Dir-confined VFS (`aion_dir`) with `openat(O_NOFOLLOW)`, `F_OFD_SETLK` multi-process locking, `PRAGMA synchronous = FULL`, and rollback-journal recovery (see `examples/43_sqlite_dir.ao`). Under `dir-ro` sandboxes, `OpenInDir` is statically denied (`E108_SANDBOX_CAP_DENIED`) while `OpenInDirReadOnly` succeeds. Handle lock contention with `db.SetBusyTimeout(ms)` and `sqlite.IsBusy(err)`.
- **Embeddable C ABI Libraries (`export "C"` + `--buildmode=c-archive|c-shared`)**
  - Export proven functions to C, Go, Rust, or Python `ctypes` with `export "C" func` (see `examples/44_c_abi_export.ao`).
  - Build with `aionc build --buildmode=c-shared -o libverified.so ./core` (or `--buildmode=c-archive -o libverified.a ./core`) to generate both the native library and `libverified.h`, where failed `requires` checks always return a non-zero error status and `may_abort` only permits traps inside the function body.
- **Sanitizers, Coverage, Docs, Audit & Native Debugging**
  - **Sanitizers & coverage:** `aionc test --asan <pkg>`, `aionc test --tsan <pkg>`, `aionc test --cover <pkg>`, and `aionc build --asan|--tsan`.
  - **Documentation & auditing:** `aionc doc [--format=md|text] [--all] <pkg>` extracts API docs and contracts; `aionc audit [--viper] [--strict-caps] <target>` reports capabilities, externs, trusted native C runtimes, and proof status.
  - **Native debuggers (`tools/debug/`):** Compile with `aionc build -g` and load `tools/debug/aion_gdb.py` (GDB) or `tools/debug/aion_lldb.py` (LLDB) for pretty-printing Aion strings, slices, maps, and Perceus RC headers.
