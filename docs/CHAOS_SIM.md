# Deterministic Chaos Simulator (`aionc sim`) *(Experimental)*

> **Status: Experimental.** `aionc sim` is an experimental testing tool outside Aion's frozen core specification (`SPEC.md`); its flags, fault-injection model, and JSON output schema may evolve before `v1.0`.

> **In One Sentence:** `aionc sim` runs an entire multi-node distributed system (like a 4-validator blockchain) inside **one fast, repeatable in-memory process** — injecting packet drops, network partitions, and disk crashes, and automatically shrinking any bug down to the smallest replayable trace.

---

## 1. The Problem

Distributed systems bugs (consensus deadlocks, split-brain commits, corrupted crash recovery) are the hardest bugs in software:
* They only happen under rare timing combinations (e.g., "packet #2 drops right before a validator restarts").
* Running real clusters across real sockets takes minutes, fails randomly ("flaky tests"), and can't be replayed.
* Tools like FoundationDB's simulator or Antithesis take years (or \$100k+/year) because Go, Rust, and C++ allow ambient `time.Now()`, `rand`, sockets, and OS threads anywhere.

## 2. How Aion Solves It

In Aion, **no function can touch the outside world without an explicit capability ticket** (`Net`, `Dir`, `Clock`, `Rand`, `Spawn`). When you run `aionc sim`, the compiler swaps those real OS tickets for a deterministic in-memory simulator (`SimOS`) — **with zero changes to your application code**:

```mermaid
flowchart TD
    App["Your Aion App (e.g. 4-Validator tm2 BFT2)<br/>Uses standard Net, Dir, Clock, Rand, Spawn"]
    App -->|Normal: aionc run| Real["Real OS<br/>POSIX TCP, Disk, Wall Clock, OS Threads"]
    App -->|Chaos: aionc sim --seed 42| Sim["SimOS (100% Deterministic In-Memory)<br/>Virtual Clock (instant jump) + SimNet (drop/partition)<br/>+ SimDir (torn WAL writes) + Lockstep Fibers"]
    Sim -->|Bug found + --shrink| Min["Auto Delta-Debugging Shrinker<br/>Finds exact minimal faults + 1-line replay command"]
```

* **Instant Virtual Time:** A 60-second simulated network timeout completes in **< 1 millisecond** of real wall time.
* **Bit-Identical Replay:** Same `--seed` always produces the exact same packet order, thread interleaving, random numbers, and crash points.
* **Automatic Shrinker (`--shrink`):** When a bug triggers after dozens of random faults, `aionc sim` automatically tests smaller subsets until it finds the **minimal set of faults** that still breaks your system.

---

## 3. Run It & Read the Output

### Run the Built-In Simulator Tests in This Repo (~7 seconds)
```bash
go test -C src -count=1 -v -run TestSim .
```
This runs the deterministic chaos suite in [`src/sim_test.go`](../src/sim_test.go) — including virtual-clock jumps, packet drops/partitions, delta-debugging fault shrinking, exact replay verification, and 10-seed deterministic chaos on [`apps/llm-verify-sim/main.ao`](../apps/llm-verify-sim/main.ao).

### 4-Validator BFT2 Blockchain Target (in [`ltzmaxwell/aion.land`](https://github.com/ltzmaxwell/aion.land))
The 4-validator Ed25519 + Merkle AVL + WAL Tendermint2 BFT2 target (`apps/tm2-sim/main.ao`) moved to the standalone [`aion.land`](https://github.com/ltzmaxwell/aion.land) repository when the blockchain stack split from the `aion` compiler repo. From an `aion.land` checkout:

```bash
# Stress-test 200 chaos worlds (~4 seconds)
aionc sim --seeds 1..200 --drop-bps 1500 --delay-ms 5..40 --partition --crash-wal apps/tm2-sim/main.ao

# Inject a quorum bug and auto-shrink to the minimal failing fault trace (~3 seconds)
aionc sim --seeds 1..100 --drop-bps 1500 --delay-ms 5..40 --partition --shrink apps/tm2-sim/main.ao -- --inject-bug=skip-quorum
```
*(The `--inject-bug=skip-quorum` flag simulates committing a block without verifying the `+2/3` Byzantine quorum. With 4 validators, dropping 1 vote still leaves 3/4, so the shrinker automatically discovers the exact 2 dropped packets needed to trigger the consensus failure and emits a 1-line `--fault-file` replay command.)*

### What Is Simulated, and What Is Not
* **Connections stay in order.** Like TCP, a connection delivers every byte in the order it was written, and a short `read` leaves the rest for the next one. `--delay-ms` moves the arrival time; only `--drop-bps` and `--partition` lose data.
* **Not simulated:** open file handles (`dir.open`), UDP, Unix sockets and starting other programs. Folders are not entries of their own: `mkdir_all` succeeds, but `exists` answers false for a folder.
* **`--fault-file`** takes a JSON file with a `seqs` list, the numbers of the faults to inject, as written by `--shrink`. A missing or malformed file stops the run with exit code 2.
* **Unknown options**, an option without its value and a second program file also stop with exit code 2. Put arguments for your program after `--`.

---

## 4. Key Files
* [`src/runtime_sim.go`](../src/runtime_sim.go) — C11 `SimOS` (lockstep fibers, virtual clock, `SimNet`, `SimDir` VFS, fault tracer).
* [`src/sim.go`](../src/sim.go) — Parallel seed sweep orchestrator and delta-debugging fault shrinker.
* [`apps/llm-verify-sim/main.ao`](../apps/llm-verify-sim/main.ao) — In-repo multi-node deterministic chaos target exercised by `TestSimVerifiableLLMPipelineAndFraudProof`.
* [`src/sim_test.go`](../src/sim_test.go) — Determinism, virtual-clock, shrinker, and replay tests.
