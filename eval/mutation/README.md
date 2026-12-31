# Mutation testing

Plant one small bug at a time in the trust-critical code, run the tests, and
see whether any test notices. A planted bug that no test notices ("survivor")
points at a blind spot.

## How to run

```sh
go build -C tools/mutate -o /tmp/mutate .
. eval/mutation/areas.sh
unset AION_CACHE_DIR
/tmp/mutate -repo . -scratch /tmp/mut -files "$LF" -run "$L" -n 100 -seed 1 -jobs 2 > lock.tsv
/tmp/mutate -repo . -scratch /tmp/mut -files "$CF" -lines "$CL" -run "$C" -short=false -n 110 -seed 1 > cert.tsv
/tmp/mutate -repo . -scratch /tmp/mut -files "$SF" -lines "$SL" -run "$S" -n 120 -seed 1 > sandbox.tsv
/tmp/mutate -repo . -scratch /tmp/mut -files "$PF" -run "$P1" -run2 "$P2" -cover cov.out -n 60 -seed 1 > prover.tsv
# Rerun prover survivors against white-box unit tests inside internal/prover:
/tmp/mutate -repo . -scratch /tmp/mut -files "$PF" -keys survivors.txt -pkg ./internal/prover -run . > prover_unit.tsv
/tmp/mutate -repo . -scratch /tmp/mut -files "$KF" -pkg ./proofcheck -run . > checker.tsv
```

Each output line is `killed|survived|uncovered|invalid <file:line:col func kind> <test>`.
Recheck a list of survivors with `-keys file`. When generating `cov.out`, pass
`-coverpkg=./...` (e.g., `go test -C src -coverpkg=./... -coverprofile=../cov.out ./...`)
so mutants in `src/internal/...` are covered instead of skipped as `uncovered`. `-cover` skips lines no test
reaches in-process; many tests run a freshly built `aionc` as a subprocess, so
recheck "uncovered" with `-keys` before trusting it. `-short=false` runs the
live Viper tests (cert Tier-2 checks need them).

**Prover bugs, quickly.** The tests take minutes for each prover bug; a judge takes seconds. It
asks one thing: does the broken compiler remove a check that can really fail?
`nearmiss/nearmiss.ao` holds functions that are wrong by one step.

```sh
eval/mutation/judge.py base bin/aionc
/tmp/mutate -repo . -scratch /tmp/mut -files "$PF" -n 520 -seed 7 -jobs 5 -judge "$PWD/eval/mutation/judge.py" > judged.tsv
```

The third column starts with `BAD`, `MORE`, `REFUSED`, `LESS`, `LOST` or `SAME` (see `judge.py`).
Recheck `BAD` and `MORE` with `-keys` and the tests: a bug in reading the program is for them to notice.

Kinds: flip `<`/`<=`, `>`/`>=`, `==`/`!=`, `&&`/`||`; negate an `if`; return
nil for the error; drop `return`/`continue`/`break`; swap integer 0 and 1.

## Results (2026-12, after the new `*Mut*` tests)

| area | sampled | killed | survived |
|---|---|---|---|
| lock file (`mod_lock.go`) | 100 (2 invalid) | 86 | 15 |
| certs (`cert.go`, `loadUnitTrusted`, GnoSight export) | 110 (1 invalid) | 100 | 24 |
| sandbox policy (`sandbox.go`, `caps.go`, checker cap rules) | 120 | 115 | 5 |
| prover + check removal (`prover*.go`, `proof_opt.go`) | 43 (1 invalid) | 28 | 14 |
| separate checker (`proofcheck/`) | 174, all (1 invalid) | 165 | 8 |

The prover again with the judge, 979 different bugs in two samples:

| what the broken compiler does | bugs |
|---|---|
| no check less in the programs tried | 581 |
| a wrong proof is refused by the separate checker | 144 |
| removes fewer checks, refuses a valid program, or is far too slow | 210 |
| removes a check that the good compiler keeps | 44 |

Of the 44, two are now refused by the checker (shifts), two find more limits that are true
(`tightenToType`), and the tests notice the other 40.

Rechecks expand a key without a column to every mutant of that kind on the
line, so the lock and cert rows count a few more mutants than were sampled.
No product bug was found; every gap was a missing test. The sandbox row
counts kills by tests outside the regex (`TestRandRangeWide`,
`TestR3CapPrintKeepsZeroBytes`), and the cert row one by `TestPromisesHiddenByValues`.

## Survivors that cannot be told apart from the real code (b)

- `mod_lock.go:118` `filepath.Abs` cannot fail on an absolute path.
- `mod_lock.go:284,287` only reachable by a race between walking and reading.
- `mod_lock.go:339` a tie in `lockOwner` cannot happen after `checkLockShape`.
- `mod_lock.go:388` a package outside its module is caught by `lockOwner`.
- `mod_lock.go:443` `samePath` symlink branch: the mutant only refuses more.
- `mod_lock.go:514` duplicate roots are already refused by `checkModRequires`.
- `mod_lock.go:616` the mutant only loses imports of a module root (refuses).
- `mod_lock.go:1150,1166-1168` the live re-prove and the final cert-hash check catch the same.
- `cert.go:121` needs a disk write failure.
- `cert.go:189` a wrong-length signature fails `ed25519.Verify` anyway.
- `cert.go:244` the prover id is part of the cert hash.
- `cert.go:367,368` `importedUses` lists more assumed functions: only more cautious.
- `cert.go:387` both sides count the same way.
- `cert.go:605` the backend already defaults to silicon.
- `pkg.go:552` `loadCerts` already refuses two different certs; `pkg.go:607` the stale-pin check still fails.
- `gnosight_export.go:357,358,360` implied by `notCovered`/`assumed`, since `certSelfCheck` fixes status and fully_proven.
- `gnosight_export.go:237` an unavailable backend is already in `notCovered`.
- `checker.go:1626` a callee name never starts with `.`; `checker.go:5155` message text only.
- `prover.go:401` drops one side of `!(A || B)`: weaker facts, still sound.
- `prover.go:740` dropping `break` only repeats a duplicate check.
- `proof_opt.go:743` linear forms carry no zero coefficients.
- `prover_eval.go:470` keeps more (constant) facts: speed only.
- `prover_nia.go:240` adds `A*B >= 0` in place of `A*B >= 2B`: weaker but true.
- `prover_effects.go:876` records more callee needs: only more cautious.
- `proof_opt.go:401` a Map type string never starts with `:`.
- `proof_opt.go:1115` `collectUnsafeMutVarsWithClosures` has no callers (dead code).

- `proofcheck/num.go:62,67,93` size limits off by one; `num.go:168,181` only refuse more; `num.go:39,102` speed only.

## Gaps left open (c)

- `cert.go:646` online `--gnoprove` re-run: needs a live gnoprove, not in tests.
- `gnosight_export.go:141,253,257,260` package-path default and backend labels (metadata).
- `caps.go:519,537` GPU argument order: GPU tests skip without a device.
- `checker.go:1796` closures in imported functions skip a capture check.
- `proof_opt.go:812` `0 * x` fast path with an unbounded side: precision only.
- `prover.go:1968` `intLitFitsType` boundary: refuses a valid literal (fails closed).
- `prover_effects.go:403` element writes through a nested base; elements are not tracked, so likely harmless.
- `proof_opt.go:516` Viper nil-check elisions lost: fewer checks removed, never more.
- `prover_eval.go:817` a compared value with no number: not reachable in six tries.
- `prover_eval.go:1240` a one-element return list: not checked whether the parser can make one.
- The judge sees only its 21 programs and the near misses; `SAME` does not prove a planted bug harmless.
