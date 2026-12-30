---
name: aion
description: Write, check, test, build, and debug Aion (.ao) code with zero-GC Perceus reference counting, mutable value semantics (mut/CoW), explicit capability tickets, prelude Result/Option/?/??/@derive, and the aionc CLI & zero-Docker MCP sandbox.
---

# Aion Programming Skill

Use this skill whenever writing, porting, reviewing, testing, or debugging Aion (`.ao`) code. For formal specifications (`requires`/`ensures`/`invariant`/`decreases`/`nopanic`), Tier-2 Viper verification, `ghost`/`lemma` proofs, `.cert.json` certificates, or `--viper-mutate`, also load `skills/aion-verify/SKILL.md`.

---

## 1. Fast Agent Feedback Loop

Always keep the edit-check-test loop tight and machine-readable:

```bash
# 1. Type-check, borrow-check, capability-check, and Tier-1 prove (JSON diagnostics + SMT counterexamples)
aionc check --json --strict-caps --report <file.ao|pkgdir>

# 2. Run *_test.ao suites in parallel (automatically enforces 0 Perceus RC leaks at exit)
aionc test --strict-caps <pkgdir...>

# 3. Fast compile & run (--dev uses -O0 + PCH; omit --dev for -O2 native binary)
aionc run --dev --strict-caps <file.ao> [-- args...]

# 4. Canonical format & inspect @derive / ? / ?? lowering
aionc fmt -w <file.ao|pkgdir>
aionc expand <file.ao>

# 5. Execute untrusted or agent-generated snippets in the zero-Docker 3-layer sandbox
aionc sandbox --allow-caps=io --dir-ro . <file.ao>
aionc mcp-sandbox --dir-ro . --dev --print-config
```

Prefer `aionc check --json` before `aionc run`: `check` runs in ~4–30 ms per package and returns exact `error_code`, `span`, `counterexample`, and `suggested_edit` fields.

---

## 2. Rules That Trip Up Go & Rust Agents

Aion looks Go/Gno-like on the surface, but enforces Rust-class memory/alias safety without `'a` lifetime annotations. Memorize these rules before editing `.ao` files:

1. **Bindings (`:=` vs `var`)**
   - `x := expr` is **immutable** (`E103_IMMUTABLE_MUT` if mutated).
   - `var x T = expr` (or `var x = expr`) is **mutable**.
   - Re-declaring a name in the same block is rejected (`E200_TYPE_ERROR`).

2. **Exclusive Mutation (`mut`), Zero `'a` Lifetimes**
   - Parameters default to read-only borrows.
   - To mutate in place, mark `mut` at **both** the function signature and every call site:
     ```aion
     func deposit(mut v Vault, amt i64) i64 { ... }
     _ = deposit(mut my_vault, 50)
     ```
   - Passing overlapping mutable targets in the same call is rejected statically (`E102_MUT_ALIAS`).
   - `move` transfers ownership (`E101_USE_AFTER_MOVE` if used afterward).

3. **Value Semantics, CoW, `with mut`, and `Ref[T]`**
   - `struct`, `[]T`, and `Map[K, V]` have **value semantics** (Copy-on-Write Perceus RC). Assigning `var snap []T = xs` never aliases `xs`.
   - `Map[K, V]` iteration is deterministically sorted.
   - To mutate a slice element or nested place in place without copying, use a scoped projection:
     ```aion
     with mut item := items[i] {
         item.count = item.count + 1
     }
     ```
   - `Ref[T]` (`new(T{...})`, `nil`, `is_nil(r)`) is a Perceus-RC heap reference with runtime borrow exclusivity and is **`!Send`** (cannot cross `thread_spawn`, `Chan[T]`, or `Mutex[T]`; `E112_THREAD_UNSAFE_CAPTURE`).
   - Use `region arena { ... }` for escape-safe bump-allocated slabs in hot tree/request paths.

4. **Checked Trapping Arithmetic**
   - Signed/unsigned fixed-width integers (`i8`..`i64`, `u8`..`u64`) trap on overflow, divide-by-zero, and out-of-range shifts (`[0, 64)`).
   - Use `wrap_add`, `wrap_sub`, `wrap_mul` only when modular wrap-around is explicitly intended.

5. **Packages, Capitalized Exports, and Qualified Types**
   - Only **Capitalized** identifiers (functions, methods, fields, types, constants, interface methods) are visible outside their package (`E316_PRIVATE_NAME`).
   - Every symbol from an imported package — **including types and enum variants** — MUST be package-qualified (`http.Request`, `[]http.Request`, `http.Request{...}`, `pkg.Mode.Fast(2)`), otherwise `E318_TYPE_NEEDS_PACKAGE`.
   - Methods must be declared in the same package as their receiver type (`E317_FOREIGN_METHOD`).
   - No mutable package globals and no macros.

6. **Capabilities & Purity (No Ambient Authority)**
   - Root entry point: `func main(os OS) i64` (or `func main() i64` when no OS capabilities are needed).
   - Acquire explicit non-forgeable tickets from `os`: `os.io()`, `os.dir("path")` (`openat(O_NOFOLLOW)` sandboxed), `os.net()`, `os.clock()`, `os.rand_seeded(42)`, `os.spawn()`, `os.exec()`.
   - **Design rule:** Keep business/protocol logic **capability-free** (do not pass `OS`/`IO`/`Net`/`Dir` into core domain packages). Under `--strict-caps` / `caps strict`, ambient I/O builtins (`print_str`, etc.) and `extern "C"` are rejected (`E107_CAPABILITY_MISSING`).
   - Mark pure helpers `pure func` when enforcing zero side effects transitively (`E106_IMPURE_EFFECT`).

7. **Prelude `Result[T, E]`, `Option[T]`, `Unit`, `?`, `??`, and `@derive`**
   - Built into the prelude (no import required):
     - `Result[T, E].Ok(v)` / `Result[T, E].Err(e)`
     - `Option[T].Some(v)` / `Option[T].None`
     - `Unit{}`
   - `?` propagates `Err` (or `None`) early while running active `defer`s cleanly.
   - `opt ?? fallback` evaluates `fallback` lazily when `opt` is `None`.
   - Neither may stand in a loop condition, a contract, a `defer`, or to the right of `&&` / `||`: compute the value in a statement before (`SPEC.md` §4.5; `@derive` is §2.3).
   - `@derive(Json, Debug)` generates `TypeName_from_json(raw)` (validating struct `invariant`s and returning `Result[TypeName, str]` without trapping), `.to_json()`, and `.debug()`. Use `aionc expand <file.ao>` to inspect the exact generated Aion code.

8. **Zero-Leak Testing Rules (`*_test.ao`)**
   - Test functions must have zero parameters and no return type: `func test_something() { ... }` (`E313_TEST_FAILED` otherwise).
   - `aionc test` fails if any Perceus RC allocation leaks at exit (`aion_live_allocs != 0`).

---

## 3. Minimal Idiomatic Example

```aion
package main

@derive(Json, Debug)
type Transfer struct {
    amount i64
    memo   Option[str]
} invariant (t) t.amount > 0

func apply_credit(mut balance i64, amt i64) i64
    requires balance >= 0 && amt > 0 && balance <= 1000000000 - amt
    ensures  result == old(balance) + amt
{
    balance = balance + amt
    return balance
}

func parse_and_credit(mut balance i64, raw str) Result[str, str]
    requires balance >= 0 && balance <= 500000000
{
    tx := Transfer_from_json(raw)?
    if tx.amount <= 0 || tx.amount > 500000000 {
        return Result[str, str].Err("amount out of range")
    }
    next := apply_credit(mut balance, tx.amount)
    note := tx.memo ?? "none"
    return Result[str, str].Ok("bal=" + i64_to_str(next) + " memo=" + note)
}

func main(os OS) i64 {
    io := os.io()
    var bal i64 = 100
    raw := "{\"amount\":50}"
    match parse_and_credit(mut bal, raw) {
        Ok(msg) => { _ = io.println(msg) }
        Err(e) => {
            _ = io.println("err: " + e)
            return 1
        }
    }
    return 0
}
```

---

## 4. Common Diagnostics & Immediate Fixes

| Code | Cause | Fix |
| :--- | :--- | :--- |
| `E001_PARSE_ERROR` | Syntax error or nested field assign | Check `SYNTAX.md`; use `with mut` for nested mutations |
| `E101_USE_AFTER_MOVE` | Used binding after `move` | Borrow by default, pass `mut`, or clone intentionally |
| `E102_MUT_ALIAS` | Two `mut` args overlap, or mutated during active `with` | Split arguments, read values before `mut` call, or close `with` block |
| `E103_IMMUTABLE_MUT` | Assigned to `:=` binding or non-`mut` param | Declare with `var` or mark param/call site `mut` |
| `E104_MUT_BOUNDARY` | Cross-package `mut` param missing `mut` at call | Add explicit `mut` on a mutable binding at the call site |
| `E105_SCOPED_ESCAPE` | `scoped func` escapes its call | Use an escaping `func(...)` or keep callback non-escaping |
| `E106_IMPURE_EFFECT` | `pure func` calls impure code | Remove side effect or drop `pure` |
| `E107_CAPABILITY_MISSING` | Ambient builtin / `extern "C"` under `--strict-caps` | Thread explicit `IO`/`Dir`/`Net`/`Rand`/`Clock` ticket from `main(os OS)` |
| `E109_SECRET_FLOW_LEAK` | `@secret` value flows to public sink or branch | Keep `@secret` isolated from public returns, I/O, and branch conditions |
| `E112_THREAD_UNSAFE_CAPTURE` | Non-`Send` value (`Ref[T]`, interface) sent across threads | Send value types (`struct`, `[]T`, `Map[K,V]`) instead of `Ref[T]` |
| `E208_NON_EXHAUSTIVE_MATCH` | `match` missing enum variant(s) | Handle every variant explicitly or add `_ => { ... }` |
| `E313_TEST_FAILED` | Test failed, panicked, leaked, or bad signature | Fix assertion/leak; ensure `func test_*()` has no args/return |
| `E316_PRIVATE_NAME` | Imported lowercase identifier | Capitalize exported symbol in defining package |
| `E317_FOREIGN_METHOD` | Method defined on imported type | Move method into the type's package or use a free function |
| `E318_TYPE_NEEDS_PACKAGE` | Imported type used without package prefix | Qualify as `pkg.TypeName` |

---

## 5. Project Layout & Module Commands

- `aionc init my-app --module example.com/my-app` — scaffolds `aion.mod`, verified `core/` package, 0-leak tests, CI, and MCP config hint.
- `aionc mod get example.com/lib@v0.1.0 --url <https-git-url>` / `aionc mod tidy` / `aionc mod verify [--viper] <target>` — reproducible `aion.lock` dependency and certificate verification.
- Keep experimental/unaudited packages (`std/tls`, `std/crypto`, `packages/llm`, `packages/nn`, `aionc sim`, GPU emitters) clearly separated from production/core trust boundaries.
- For contract authoring, Z3/Viper counterexample repair, `ghost`/`lemma` proofs, `.cert.json` signing, and `--viper-mutate`, load **`skills/aion-verify/SKILL.md`**.

---

## 6. Production Services, Storage, C ABI & Tooling

- **Production HTTPS (`std/https` + `std/tls/sys`)**: Built on OpenSSL 3. Use `https.ServeConcurrentTLS` (requires `Net`, `Spawn`, and `Clock`, plus `Dir` if loading PEM certs from disk) and client calls `https.Get` / `https.Do` (requires `Net` and `Clock`). Note that `std/tls` is the experimental pure-Aion TLS implementation; use `std/https` / `std/tls/sys` for real TLS 1.3 services.
- **Capability-Isolated SQLite (`std/sqlite`)**:
  - In-memory & snapshots: `sqlite.OpenMemory()`, `sqlite.OpenBytes(raw)`, `sqlite.LoadFromDir(d, "snap.db")`, `db.SaveToDir(d, "snap.db")`.
  - On-disk ACID persistence: `sqlite.OpenInDir(d, "app.db")` and `sqlite.OpenInDirReadOnly(d, "app.db")` via Aion's Dir-confined VFS (`aion_dir`, `openat(O_NOFOLLOW)`, `F_OFD_SETLK` locking, `PRAGMA synchronous=FULL`, rollback `journal_mode=DELETE`). Use `db.SetBusyTimeout(ms)` and check lock contention with `sqlite.IsBusy(err)`. Never share one bare `DB` handle across concurrent multi-statement transactions—open one `OpenInDir` handle per worker or guard transactions with a `Mutex`.
  - `aionc audit` transparently reports trusted native C engines (`libsqlite3`, `OpenSSL 3`).
- **C ABI Export (`export "C"` + `--buildmode`)**:
  - Annotate pure or verified functions with `export "C" func name(...) ...`. Failed `requires` checks always return a non-zero C status code; `may_abort` only permits traps inside the function body (OOM/stack exhaustion can still terminate the process).
  - Build embeddable static or shared libraries with auto-generated C headers (`-o libcore.so` emits `libcore.h`): `aionc build --buildmode=c-archive -o libcore.a ./core` or `aionc build --buildmode=c-shared -o libcore.so ./core` (callable directly from C, Go cgo, Rust FFI, or Python `ctypes`).
- **Sanitizers, Coverage, Docs, Audit & Debuggers**:
  - `aionc test --asan <pkg>` / `aionc test --tsan <pkg>` / `aionc test --cover <pkg>` (also `--asan`/`--tsan` on `aionc build`).
  - `aionc doc [--format=md|text] [--all] <pkg>` generates API docs directly from `.ao` comments and contracts.
  - `aionc audit [--viper] [--strict-caps] [--forbid-extern=non-std|all] [--forbid-caps=...] <target>` audits capabilities, externs, trusted C runtimes, and proof coverage.
  - `tools/debug/` ships GDB (`aion_gdb.py`) and LLDB (`aion_lldb.py`) pretty-printers for `AionStr`, slices, maps, and RC headers when debugging `-g` binaries.
