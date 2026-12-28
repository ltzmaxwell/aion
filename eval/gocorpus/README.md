# Go's own test programs, run as Aion

Go's `test/` folder has about a thousand programs that are run to test Go (`// run`).
`src/go2ao` changes their spelling to Aion, and nothing else. What it cannot spell it leaves out, with the reason.
Then both programs run and must print the same.
About 500 more files are only compiled there (`// compile`, `// build`): Aion must accept and build those too.

`verdicts.txt` has one line for each file:

| Verdict | Meaning |
| :--- | :--- |
| `same` | Same text and same end as Go |
| `same, nothing checked` | It ran, but the program prints and tests nothing; it once broke a Go compiler |
| `compiles` | Go only compiles this file, and Aion compiles it too |
| `differs, SPEC §…` | It prints something else than Go, as that section of SPEC.md decides |
| `stops, SPEC §…` | Aion stops where Go goes on, as that section of SPEC.md decides |
| `refused E…` | The Aion compiler refuses it, with that message |
| `not translated: …` | The first thing in the file that go2ao has no spelling for, or a text that it cannot make |
| `BUG …` | Another answer that nobody decided. The tests fail |

Pointers: Go's `*T` is `Ref[T]` when `T` is a struct, and `Ref[go_Box[T]]` otherwise, where `go_Box` is a struct with the
one field `V`. A variable whose address is taken is such a `Ref` from the start. A parameter that is written through becomes
`mut p Ref[T]`. The address of a field, an element, a receiver or a result is not translated: Aion has nothing for it.
A call holds its `Ref` arguments while it runs (`SPEC.md` §5.5), so a Go function that writes to one of them under another
name (`q := p; q.x++`) stops with "exclusivity violation". It never gives another result.

- `TestGoCorpus` runs the saved translations in `ao/`, against the text that Go printed (`out/`, no file when it printed nothing).
  It needs no Go sources. It fails when a verdict changes, also for the better.
- `AION_GOCORPUS_WRITE=1 go test -C src -run 'TestGoCorpusWrite$'` makes all of it again from the installed Go.
- A new kind of `stops` must be added to `decidedStops`, and a file that `differs` to `decidedResults`, in `src/gocorpus_test.go`, with the place that decides it,
  and to [`docs/DIFFERENCES_FROM_GO.md`](../../docs/DIFFERENCES_FROM_GO.md).

## What Go must refuse

Other files there have lines that are wrong, each marked `// ERROR` (`// errorcheck`). go2ao cuts each file down to the
smallest program in which Go still says the same about that line, and writes it in Aion with the mistake left in.
`mistakes.txt` has these programs, each with the same program without the mistake, which Aion must accept.

| Verdict | Meaning |
| :--- | :--- |
| `refused E…` | Aion refuses it too, with that message |
| `accepted, SPEC §…` | It is no mistake in Aion, as that section of SPEC.md decides |
| `accepted, open: …` | Aion says nothing, and nobody has decided that. Listed in the page about differences. None today |
| `nothing learned, …` | Aion refuses the program without the mistake too |
| `not translated: …` | Why go2ao cannot write it |
| `not tried, …` | A file with options, for example notes from Go's optimiser, or one with several packages |
| `BUG …` | Aion says nothing, and `acceptedMistakes` in `src/gomistakes_test.go` has no reason. The tests fail |

- `TestGoMistakes` asks about the saved programs and fails when a verdict changes.
- `AION_GOCORPUS_WRITE=1 go test -C src -run 'TestGoMistakesWrite$'` makes the file again from the installed Go.

go2ao writes `<go2ao: …>` for text it cannot make, such as a printed float.
Go never prints that, so a program that gets there cannot count as the same.

The programs are copyright The Go Authors, under the licence in [`LICENSE`](LICENSE).
