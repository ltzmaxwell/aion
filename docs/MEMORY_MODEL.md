# Memory Models: From Basics to Go, Rust, and Aion

A language's **memory model** answers three questions:
1. **Where** does data live in RAM?
2. **Who** is allowed to read or mutate it at the same time (aliasing)?
3. **When** and **how** is its memory reclaimed?

---

## 1. The Basics: Process Memory Layout

When your program runs, the OS gives it a virtual address space divided into four main regions:

```text
High Address
┌─────────────────────────────────────────┐
│  Stack  (grows ↓)                       │  Fixed-size local vars, function call frames
│  • O(1) alloc/free (move stack pointer) │  Auto-freed when a function returns
│  • Hot in L1/L2 CPU cache               │
├─────────────────────────────────────────┤
│                  ...                    │  (free virtual address space)
├─────────────────────────────────────────┤
│  Heap   (grows ↑)                       │  Dynamic-size or long-lived data
│  • Explicit allocator (malloc/GC/RC)    │  Survives past the function that created it
│  • Pointer chasing → cache misses       │
├─────────────────────────────────────────┤
│  Static / Global Data (.data / .bss)    │  Globals, string literals, constants
├─────────────────────────────────────────┤
│  Code / Text (.text)                    │  Compiled machine instructions (read-only)
└─────────────────────────────────────────┘
Low Address
```

### Why Stack vs. Heap Matters (Hardware Reality)
Modern CPUs are bottlenecked by **memory latency**, not math:
- **CPU Register:** ~0.3 ns
- **L1 / L2 Cache:** ~1–4 ns (contiguous stack data lives here)
- **Main RAM:** ~60–100 ns (random heap pointer dereferences often pay this)

| Property | Stack | Heap |
| :--- | :--- | :--- |
| **Size known at compile time?** | Yes (fixed size) | No (dynamic: strings, slices, maps, trees) |
| **Lifetime** | Strictly tied to function scope (LIFO) | Arbitrary (can outlive creator function) |
| **Allocation cost** | ~1 CPU instruction (`sp -= size`) | Allocator search + metadata + eventual free |
| **Cache locality** | Contiguous & cache-friendly | Potentially scattered across RAM |

---

## 2. The Core Hazards of Memory Management

Every memory model is designed to prevent four classic bugs without destroying performance:

1. **Use-After-Free (Dangling Pointer):** Memory is freed while another pointer still reads/writes it.
2. **Double Free:** Two owners both try to free the same heap block, corrupting the allocator.
3. **Memory Leak:** Heap memory is no longer needed, but is never freed (RAM grows until OOM).
4. **Aliasing + Mutation (Data Races / Broken Invariants):** Two pointers refer to the same memory and at least one mutates it unexpectedly (e.g., mutating a slice while iterating, or two threads writing concurrently).

---

## 3. Value Semantics vs. Passing Pointers

A common misconception is *"passing pointers is always faster than copying."* On modern CPUs, the opposite is often true for small-to-medium data:

- **Copying small values** (`i64`, `bool`, small `struct` ≤ 32–64 bytes) keeps everything in registers or L1 cache, avoids heap allocation, and eliminates pointer aliasing so the compiler can aggressively optimize.
- **Passing pointers everywhere** forces heap allocation ("escaping"), causes cache misses on dereference, and creates aliasing hazards (caller and callee might mutate the same object).
- **Best of both worlds (Borrows + CoW):**
  - **Borrowing** passes a pointer *temporarily* without heap allocation or copying large structs.
  - **Copy-on-Write (CoW)** shares a heap buffer cheaply on copy (just `rc++`) and only clones the buffer if someone mutates it while shared (`rc > 1`).

---

## 4. How Go, Rust, and Aion Manage Memory

```mermaid
flowchart LR
    Data["New Value Created"] --> Go["Go: Escape Analysis"]
    Data --> Rust["Rust: Ownership"]
    Data --> Aion["Aion: Value + Perceus RC"]

    Go --> GoS["Does not escape -> Stack"]
    Go --> GoH["Escapes -> Heap (Tracing GC)"]

    Rust --> RustS["Fixed/Owned -> Stack (RAII Drop)"]
    Rust --> RustH["Box/Vec/Rc -> Heap (Drop / RefCount)"]

    Aion --> AionS["Primitive/Struct -> Stack (Copy or Borrow)"]
    Aion --> AionH["str/Slice/Map/Ref -> Heap (Perceus RC + CoW)"]
    Aion --> AionA["region block -> Lexical Arena (Bulk Free)"]
```

### Go: Escape Analysis + Concurrent Tracing GC
- **Placement:** You write code without specifying stack vs. heap. The compiler runs **escape analysis**: if a pointer might outlive its stack frame (e.g., returned from a function, captured by a closure, stored in an interface), Go automatically moves it to the **heap**.
- **Reclamation:** A background **concurrent tri-color mark-and-sweep Garbage Collector** periodically walks all live pointers from roots (stacks, globals), marks reachable objects, and sweeps unreachable ones.
- **Aliasing:** Unrestricted shared pointers (`*T`, slices, maps are reference headers). Safe against use-after-free, *not* immune to aliasing bugs or concurrent data races (detected at runtime with `-race`).
- **Trade-off:** Very simple to write and handles cyclic graphs effortlessly, at the cost of extra RAM overhead (typically ~2× live heap), background CPU cycles for marking, and non-deterministic GC latency/pauses.

### Rust: Static Ownership + Borrow Checker (`'a` Lifetimes)
- **Placement:** Values live on the **stack** by default; heap allocation is explicit (`Box<T>`, `Vec<T>`, `String`, `Rc<T>`, `Arc<T>`).
- **Reclamation:** **Deterministic RAII (`Drop`)**. Every value has exactly one owner; when the owner goes out of scope, the compiler emits `drop()` at compile time. Zero GC, zero reference counting overhead by default.
- **Aliasing:** Enforced **at compile time** by the Borrow Checker: *many readers (`&T`) OR one writer (`&mut T`), never both*. Because references can be returned or stored inside structs, you annotate relationships with **lifetimes (`'a`)**.
- **Shared/Cyclic Heap Objects:** When single ownership isn't enough (graphs, VMs, shared caches), you opt into runtime checks: `Rc<RefCell<T>>` (single-threaded RC + runtime borrow check) or `Arc<Mutex<T>>` (atomic RC + lock).
- **Trade-off:** Maximum runtime speed and compile-time safety, at the cost of steeper learning curve and lifetime/borrow-checker friction on graph-heavy structures.

### Aion: Mutable Value Semantics + Perceus RC + Non-Escaping Borrows
Aion aims for **zero-GC native performance without Rust's `'a` lifetimes**:
- **Stack Values (`i64`, `bool`, `struct`):** Live on the stack with zero heap cost. Passed by copy or by **non-escaping borrow** (default read-only borrow, explicit `mut` for in-place mutation, `with [mut]` for scoped container views). Because borrows cannot escape a call or be stored in structs, **no `'a` lifetime annotations are needed**.
- **Heap Values (`str`, `[]T`, `Map[K,V]`, `Ref[T]`):** Managed by **Perceus Reference Counting**:
  - Every heap block carries an `AionRcHeader` (`rc`, `size`, `borrow_state`). When `rc` drops to `0`, it is freed immediately and deterministically.
  - **Copy-on-Write (CoW):** Slices and maps preserve value semantics. Mutating when `rc == 1` modifies in place (zero copy); mutating when `rc > 1` clones first so other holders are unaffected.
  - **Automatic Single-Threaded vs. Atomic RC:** If no concurrency (`Spawn` / threads / channels) is reachable from `main`, `aionc` defines `AION_SINGLE_THREADED` and compiles with non-atomic `rc++` / `--rc` (~4–5× faster). If concurrency is reachable, it switches automatically to C11 atomic RC.
  - **Shared Identity (`Ref[T]`):** Enforces single-writer / multi-reader exclusivity at runtime via `borrow_state` (similar to `Rc<RefCell<T>>` / Swift ARC exclusivity).
- **Lexical Arenas (`region`):** Temporary bulk allocations can live in a scoped arena and be freed all at once on block exit.
- **Self-Auditing Leak Check:** A global counter (`aion_live_allocs`) tracks every live heap allocation; on process exit, any non-zero count prints the leak count and exits with code **99**.
- **Trade-off:** Predictable latency, no GC pauses, no `'a` lifetimes, and value-semantic safety — with the classic RC caveat that **reference cycles** in `Ref[T]` won't hit `rc == 0` on their own (caught loudly by exit code `99`); make the link that goes back a `Weak[T]`, which does not count.

---

## 5. Side-by-Side Comparison

| Dimension | Go | Rust | Aion |
| :--- | :--- | :--- | :--- |
| **Memory Reclamation** | Tracing GC (mark & sweep) | Compile-time ownership (`Drop`) | Perceus RC + Lexical `region` arenas |
| **GC Pauses** | Yes (short, concurrent, non-deterministic) | None | None (deterministic teardown) |
| **Lifetime Annotations** | None | `'a` lifetimes (borrows can escape) | None (borrows cannot escape) |
| **In-Place Mutation** | `*T` pointer (unrestricted aliasing) | `&mut T` (exclusive, static) | `mut` / `with mut` (exclusive, non-escaping) |
| **Containers (`[]T`, `Map`)** | Aliased reference types | Owned (`Vec`/`HashMap`), explicit `.clone()` | CoW value semantics (`rc == 1` mutates in place) |
| **Shared Heap Object** | Any GC pointer | `Rc<RefCell<T>>` / `Arc<Mutex<T>>` | `Ref[T]` (RC + runtime exclusivity) |
| **Single- vs Multi-Thread RC** | N/A (always GC) | Manual choice (`Rc` vs `Arc`) | Automatic (`Spawn` reachability → non-atomic vs C11 atomic) |
| **Reference Cycles** | Collected automatically by GC | Leaks under `Rc`/`Arc` (use `Weak`) | Leaks under `Ref[T]` (use `Weak`; flagged on exit with code `99`) |
| **Memory Leak Behavior** | Logical leaks (retained roots) stay silent | `Rc` cycles or `mem::forget` stay silent | Runtime exit check fails loudly (`aion_live_allocs != 0` → exit `99`) |
| **Best Mental Model** | *"Let the runtime clean up reachable graphs"* | *"Prove single ownership & lifetimes statically"* | *"Values on stack, non-escaping borrows, CoW/RC on heap"* |

---

## Further Reading in This Repo

- [`SPEC.md §5`](../SPEC.md#5-memory-model-mutation-boundaries--thread-safety) — Normative memory model, Perceus RC, `with [mut]`, `Ref[T]` exclusivity, `region` arenas, `!Send`, and the formal happens-before concurrency model (`§5.9`).
- [`docs/GUIDE.md`](GUIDE.md) — 8-chapter quick start covering `mut`, `with [mut]`, CoW, `Ref[T]`, and `region` arenas.
- [`DESIGN.md`](../DESIGN.md) — Aion's five design pillars and design comparison table.
- [`src/internal/codegen/cgen/codegen_c.go`](../src/internal/codegen/cgen/codegen_c.go), [`src/internal/cruntime/header.go`](../src/internal/cruntime/header.go), and [`src/internal/cruntime/threads.go`](../src/internal/cruntime/threads.go) — `AionRcHeader`, `AION_SINGLE_THREADED` reachability switch (`usesConcurrency`), atomic RC orderings, channels/mutexes/timers, and the exit-code-`99` `aion_live_allocs` check.
