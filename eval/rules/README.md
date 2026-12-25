# One small program for each rule of the language

`TestRuleTable` (`src/rule_table_test.go`) asks every tool about every rule in these files,
and fails when a tool gives a wrong answer. [`docs/RULE_TABLE.md`](../../docs/RULE_TABLE.md)
shows the answers.

```
== divide                                   name of the rule
: traps with `"division by zero"`           words of SPEC.md that it tests
func f(a i64, b i64) i64 { return a / b }   the program; the tested function is `f`
~ gno: why the answer differs               a known difference, with the reason
> f(7, 2) = 3                               what must happen
> f(7, 0) stops "division by zero"
```

A rule about a whole program has a `main` and one of these instead:

```
> prints "4"
> refused E103_IMMUTABLE_MUT "words of the message"
```

| Tool | What it is asked |
| :--- | :--- |
| run | The compiled C program, with every check, with the proven checks removed, and with known inputs |
| constant | The same expression computed by the compiler |
| prover, viper, smt, lean | To prove the right result, and a false one: proving the false one is an error. For a stop: that the function never stops (Viper: unless it says it leaves that stop out) |
| gno | The Go program that `emit-gno` writes |

- `TestRulesCoverSpec`: every entry of SPEC.md §1-§8 is quoted by a rule, or listed in `elsewhere.txt` with the reason.
- Only some rules: `AION_RULES_ONLY='s03|shift' go test -C src -v -run 'TestRuleTable$'`.
- Random programs instead of these files: `AION_RANDOM_N=500 AION_RANDOM_SEED=1 AION_RANDOM_TOOL=run go test -C src -v -run 'TestRandomPrograms$'`
  (`AION_RANDOM_TOOL` is one of run, prover, gno, smt, lean, viper; empty asks them all).
  When a random program finds a fault, add its shrunk form here as a rule.
  `viper slow` counts programs without an answer in time. A few are normal; more than 5% fail the test.
- A new rule, or a tool that knows more: write the table again with `AION_RULES_WRITE=1`.
- `-short` leaves out Lean and Viper, which take most of the time.
