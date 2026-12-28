package main

import (
	"aionc/go2ao"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
)

// The files of Go's test folder that Go must refuse. eval/gocorpus/mistakes.txt has every line
// that is marked there as wrong, as a small Aion program where go2ao can write one.

// acceptedMistakes says why Aion takes what Go refuses: the section of SPEC.md that decides it, or
// "open: " when nobody has decided. The first pattern that fits Go's message and the program counts.
var acceptedMistakes = []struct{ fits, why string }{
	{`is not used\n|^defer (discards|requires)`, "open: a value that nobody uses"},
	{`^declared and not used`, "open: a variable that nobody uses"},
	{`^duplicate case`, "open: the same case twice"},
	{`^non-boolean condition|^cannot (convert|use) .*bool.* (to type|value)`, "open: a number and a bool stand for each other"},
	{`untyped nil`, "open: a nil without a type"},
	{`^field and method with the same name`, "open: a field and a method with the same name"},
	{`unique non-blank name`, "open: a method named _"},
	{`used as value\n|^assignment mismatch: 1 variable`, "open: _ = f(), where f does not give one value"},
	{`^cannot define new methods`, "open: a method for a built-in type"},
	{`must not be negative|out of bounds|^invalid slice indices`, "SPEC §2.2: a bad index or length stops the program, a slice is cut to fit"},
	{`negative shift count`, "SPEC §3.3: a bad shift stops the program"},
	{`shifted operand`, "SPEC §3.4: 1 << s is an i64, and an i64 can be cast or compared"},
	{`(?s)(truncated to int|overflows int64)\n.* [=!]= `, "SPEC §3.4: a comparison never rounds"},
	{`^constant -?\d+ overflows|^cannot convert .* to type`, "SPEC §3.4: a cast cuts"},
	{`overflows float|^invalid operation: division by zero`, "SPEC §2.1: a float becomes +Inf"},
	{`overflows (u?int\d*|byte)\n`, "SPEC §3.1: two integer types meet in i64, and a result that does not fit stops the program"},
	{`mismatched types u?int\d* and u?int|^cannot use .* as (u?int\d*|float\d+) value`, "SPEC §3.4: a value that fits needs no cast"},
	{`^func main must have no arguments`, "SPEC §4.1: main gives the exit code"},
	{`^cannot declare init`, "SPEC §4.1: only main has a special name"},
}

type goMistake struct{ at, says, verdict, aion, right string }

const mistakesTwin = "-- the same without it\n"

func (m goMistake) String() string {
	if m.aion == "" {
		return m.at + "\t" + m.verdict + "\n"
	}
	s := "\n== " + m.at + "\nGo: " + m.says + "\nAion: " + m.verdict + "\n" + m.aion
	if m.right != "" {
		s += mistakesTwin + m.right
	}
	return s
}

func readMistakes(t *testing.T) (out []goMistake) {
	raw, err := os.ReadFile(filepath.Join(goCorpusDir, "mistakes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range strings.Split(string(raw), "\n== ")[1:] {
		p := strings.SplitN(b, "\n", 4)
		if len(p) != 4 || !strings.HasPrefix(p[1], "Go: ") || !strings.HasPrefix(p[2], "Aion: ") {
			t.Fatalf("mistakes.txt: cannot read %.80q", b)
		}
		m := goMistake{at: p[0], says: p[1][4:], verdict: p[2][6:]}
		m.aion, m.right, _ = strings.Cut(p[3], mistakesTwin)
		out = append(out, m)
	}
	return out
}

// mistakeVerdict asks the Aion compiler about both programs.
func mistakeVerdict(t *testing.T, dir string, m goMistake) string {
	says := func(text string) string {
		path := filepath.Join(dir, "m.ao")
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return "BUG: " + err.Error()
		}
		u, d, err := loadUnit(path, nil)
		if err != nil {
			return "BUG: " + err.Error()
		}
		if d == nil {
			d = checkFile(u.File)
		}
		if d == nil {
			_, d = proveFile(u.File)
		}
		if d == nil {
			return ""
		}
		return d.ErrorCode + ": " + firstLine(d.Message)
	}
	if m.right != "" {
		if d := says(m.right); d != "" {
			return "nothing learned, as the program is refused without the mistake too: " + d
		}
	}
	if d := says(m.aion); d != "" {
		return "refused " + d
	}
	for _, a := range acceptedMistakes {
		if regexp.MustCompile(a.fits).MatchString(m.says + "\n" + m.aion) {
			return "accepted, " + a.why
		}
	}
	return "BUG: accepted, and acceptedMistakes does not say why"
}

func eachMistake(all []goMistake, do func(dir string, i int), t *testing.T) {
	var wg sync.WaitGroup
	n := testWorkers()
	for w := 0; w < n; w++ {
		w, dir := w, t.TempDir()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < len(all); i += n {
				do(dir, i)
			}
		}()
	}
	wg.Wait()
}

// TestGoMistakes asks about the saved programs. A verdict that moves fails, for better or worse.
func TestGoMistakes(t *testing.T) {
	all := readMistakes(t)
	if len(all) < 700 {
		t.Fatalf("mistakes.txt has only %d programs", len(all))
	}
	page, err := os.ReadFile("../docs/DIFFERENCES_FROM_GO.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range acceptedMistakes {
		if what, open := strings.CutPrefix(a.why, "open: "); open && !strings.Contains(string(page), "| "+what+" |") {
			t.Errorf("docs/DIFFERENCES_FROM_GO.md does not list %q", what)
		}
	}
	eachMistake(all, func(dir string, i int) {
		m := all[i]
		if got := mistakeVerdict(t, dir, m); got != m.verdict || strings.HasPrefix(got, "BUG") {
			t.Errorf("%s: %s\n got: %s\nwant: %s\nIf this is meant, run TestGoMistakesWrite (see eval/gocorpus/README.md).\n%s", m.at, m.says, got, m.verdict, m.aion)
		}
	}, t)
}

// TestGoMistakesWrite makes mistakes.txt again from the test folder of the installed Go.
func TestGoMistakesWrite(t *testing.T) {
	if os.Getenv("AION_GOCORPUS_WRITE") == "" {
		t.Skip("set AION_GOCORPUS_WRITE=1 to translate Go's test folder again")
	}
	root := filepath.Join(runtime.GOROOT(), "test")
	var all []goMistake
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".go" {
			return err
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		action := strings.TrimPrefix(goTestAction(string(src)), "// ")
		switch {
		case !strings.HasPrefix(action, "errorcheck"):
		case action != "errorcheck":
			all = append(all, goMistake{at: rel, verdict: "not tried, its first line is: " + action})
		default:
			for _, m := range go2ao.Mistakes(p, src) {
				g := goMistake{at: fmt.Sprintf("%s:%d", rel, m.Line), says: strings.ReplaceAll(m.Go, root+string(filepath.Separator), ""), aion: m.Aion, right: m.Right}
				if m.No != "" {
					g.verdict = "not translated: " + m.No
				}
				all = append(all, g)
			}
		}
		return nil
	})
	if err != nil || len(all) < 2000 {
		t.Fatalf("%d mistakes in %s: %v", len(all), root, err)
	}
	eachMistake(all, func(dir string, i int) {
		if all[i].aion != "" {
			all[i].verdict = mistakeVerdict(t, dir, all[i])
		}
	}, t)
	sort.SliceStable(all, func(i, j int) bool { return all[i].aion == "" && all[j].aion != "" })
	count := map[string]int{}
	var text strings.Builder
	for _, m := range all {
		text.WriteString(m.String())
		kind, _, _ := strings.Cut(m.verdict, ":")
		if strings.HasPrefix(kind, "refused") {
			kind = "refused"
		}
		count[kind]++
		if strings.HasPrefix(m.verdict, "BUG") {
			t.Errorf("%s: %s\n%s\n%s", m.at, m.verdict, m.says, m.aion)
		}
	}
	head := "# What Go refuses in its own test folder, " + runtime.Version() + ". Written by TestGoMistakesWrite; do not edit.\n" +
		"# The programs are translated by src/go2ao. Copyright The Go Authors; BSD licence in LICENSE.\n"
	if err := os.WriteFile(filepath.Join(goCorpusDir, "mistakes.txt"), []byte(head+text.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Log(count)
}
