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

### Test 1: Stress-Test a Healthy 4-Validator BFT2 Blockchain (~4 seconds)
```bash
./bin/aionc sim --seeds 1..200 --drop-bps 1500 --delay-ms 5..40 --partition --crash-wal apps/tm2-sim/main.ao
```
**What just happened:**
* Spun up **4 concurrent Ed25519 validators** talking over simulated TCP with Merkle AVL state roots and checksummed WAL files.
* Ran **200 independent chaos worlds** in ~4 seconds with **15% packet drops**, **5–40 ms latency jitter**, **network partitions**, and **torn-tail WAL disk crashes**.
* **Output:** `aionc sim PASS: 200/200 seeds passed in 4201 ms (0 Perceus RC leaks)` — every validator survived every fault, recovered every torn WAL, and agreed on identical state hashes.

### Test 2: Catch a Real Consensus Bug & Auto-Shrink It (~3 seconds)
```bash
./bin/aionc sim --seeds 1..100 --drop-bps 1500 --delay-ms 5..40 --partition --shrink apps/tm2-sim/main.ao -- --inject-bug=skip-quorum
```
*(The `--inject-bug=skip-quorum` flag simulates a classic consensus bug: committing a block without verifying the `+2/3` Byzantine quorum. Under normal clean networks all 4 votes arrive, so normal tests miss this bug!)*

**What the output means:**
```text
aionc sim FAIL: 97/100 seeds failed in 2854 ms (first failing seed=1, exit=1)
shrunk faults: 5 -> 2 (saved to /tmp/aion_sim_seed1_min_faults.json)
replay: aionc sim --seed 1 --drop-bps 1500 --delay-ms 5..40 --partition --fault-file /tmp/aion_sim_seed1_min_faults.json apps/tm2-sim/main.ao -- --inject-bug=skip-quorum
```
* **Why `5 -> 2` is magic:** With 4 validators, dropping **1** vote still leaves 3/4 (valid `+2/3` quorum, bug stays hidden). Dropping **2** votes leaves only 2/4 (breaks quorum!). The shrinker automatically discovered the **exact 2 dropped packets** needed to trigger the consensus failure.
* **1-Line Replay:** Copy-paste the printed `replay:` command on any machine to reproduce the exact same failure 100% of the time.

---

## 4. Key Files
* [`src/runtime_sim.go`](../src/runtime_sim.go) — C11 `SimOS` (lockstep fibers, virtual clock, `SimNet`, `SimDir` VFS, fault tracer).
* [`src/sim.go`](../src/sim.go) — Parallel seed sweep orchestrator and delta-debugging fault shrinker.
* [`apps/tm2-sim/main.ao`](../apps/tm2-sim/main.ao) — 4-validator Ed25519 + Merkle AVL + WAL BFT2 chaos target.
* [`src/sim_test.go`](../src/sim_test.go) — Determinism, virtual-clock, shrinker, and replay tests.
