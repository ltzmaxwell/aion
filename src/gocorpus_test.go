package main

import (
	"aionc/go2ao"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// The run and compile files of Go's own test folder, translated by go2ao and compared with real Go.
// eval/gocorpus/verdicts.txt has one line for each: README.md there says what they mean.

const goCorpusDir = "../eval/gocorpus"

// decidedStops are the ways in which Aion stops and Go goes on, with the place that decides it.
var decidedStops = map[string]string{
	"integer overflow":                               "§3.1",
	"shift count out of range":                       "§3.3",
	"stack overflow: recursion depth limit exceeded": "§4.4",
}

// decidedResults are files whose two programs print different things, with the place that decides it.
var decidedResults = map[string]string{
	"complit.go":              "§5.1: objects that refer to each other in a ring are never freed",
	"fixedbugs/issue18906.go": "§5.3: a slice of an array is a copy",
	"ken/slicearray.go":       "§2.2: a slice has the capacity of its own storage",
	"ken/sliceslice.go":       "§2.2: a slice has the capacity of its own storage",
}

// onlyCompiled marks a program that Go's tests compile and never run.
const onlyCompiled = "// Go only compiles this file.\n"

type goVerdict struct{ file, verdict string }

func (v goVerdict) base() string {
	return strings.ReplaceAll(strings.TrimSuffix(v.file, ".go"), "/", "_")
}

// goCorpusVerdict runs Aion text and judges it against what Go printed.
func goCorpusVerdict(t *testing.T, file, path, wantOut string) string {
	u, d, err := loadUnit(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d == nil {
		d = checkFile(u.File)
	}
	if d == nil {
		_, d = proveFile(u.File)
	}
	if d != nil {
		return "refused " + d.ErrorCode + ": " + d.Message
	}
	bin := filepath.Join(t.TempDir(), "prog")
	if err := buildNative(u.File, bin, nil); err != nil {
		return "BUG: C compiler: " + firstLine(err.Error())
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(text, []byte(onlyCompiled)) {
		return "compiles"
	}
	out, code := runForCorpus(t, 60*time.Second, bin)
	if code == 0 && out == wantOut {
		if wantOut == "" && !regexp.MustCompile(`print_str\(|assert\(false, "(panic|os)`).Match(text) {
			return "same, nothing checked"
		}
		return "same"
	}
	for msg, where := range decidedStops {
		// what was printed before the stop must be the start of what Go printed
		if i := strings.Index(out, msg+"\n  at "); code == 1 && i >= 0 {
			rest := regexp.MustCompile(`(?m)^  (at .*|\.\.\. \(\d+ more frames\))\n`).ReplaceAllString(out[i+len(msg)+1:], "")
			if strings.HasPrefix(wantOut, out[:i]+rest) {
				return "stops, SPEC " + where + ": " + msg
			}
		}
	}
	if where := decidedResults[file]; where != "" {
		return "differs, SPEC " + where
	}
	return fmt.Sprintf("BUG: exit %d, printed %.200q, Go printed %.80q", code, out, wantOut)
}

func firstLine(s string) string { return strings.SplitN(s, "\n", 2)[0] }

func runForCorpus(t *testing.T, limit time.Duration, name string, args ...string) (string, int) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return b.String(), -9
	case errors.As(err, &exit):
		return b.String(), exit.ExitCode()
	case err != nil:
		t.Errorf("%s: %v", name, err)
		return "", -1
	}
	return b.String(), 0
}

func readVerdicts(t *testing.T) (head string, out []goVerdict) {
	raw, err := os.ReadFile(filepath.Join(goCorpusDir, "verdicts.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.HasPrefix(l, "#") {
			head += l + "\n"
			continue
		}
		f, v, ok := strings.Cut(l, "\t")
		if !ok {
			t.Fatalf("verdicts.txt: %q has no verdict", l)
		}
		out = append(out, goVerdict{f, v})
	}
	return head, out
}

// TestGoCorpus runs the saved translations. A verdict that moves fails, for better or worse.
func TestGoCorpus(t *testing.T) {
	_, all := readVerdicts(t)
	saved := map[string]bool{}
	for _, v := range all {
		if strings.HasPrefix(v.verdict, "not translated") {
			continue
		}
		v := v
		saved[v.base()+".ao"] = true
		t.Run(v.base(), func(t *testing.T) {
			t.Parallel()
			want, _ := os.ReadFile(filepath.Join(goCorpusDir, "out", v.base()+".txt")) // absent: Go prints nothing
			if got := goCorpusVerdict(t, v.file, filepath.Join(goCorpusDir, "ao", v.base()+".ao"), string(want)); got != v.verdict {
				t.Errorf("%s\n got: %s\nwant: %s\nIf this is meant, run TestGoCorpusWrite (see eval/gocorpus/README.md).", v.file, got, v.verdict)
			}
			if strings.HasPrefix(v.verdict, "BUG") {
				t.Errorf("%s: a difference from Go that nobody decided", v.file)
			}
		})
	}
	files, _ := filepath.Glob(filepath.Join(goCorpusDir, "ao", "*.ao"))
	for _, f := range files {
		if !saved[filepath.Base(f)] {
			t.Errorf("%s has no verdict", f)
		}
	}
}

// TestGoCorpusWrite makes everything again from the test folder of the installed Go.
func TestGoCorpusWrite(t *testing.T) {
	if os.Getenv("AION_GOCORPUS_WRITE") == "" {
		t.Skip("set AION_GOCORPUS_WRITE=1 to translate Go's test folder again")
	}
	root := filepath.Join(runtime.GOROOT(), "test")
	var files []string
	toRun := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".go" {
			return err
		}
		if src, err := os.ReadFile(p); err != nil {
			return err
		} else if a := goTestAction(string(src)); a == "// run" || a == "// compile" || a == "// build" {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
			toRun[filepath.ToSlash(rel)] = a == "// run"
		}
		return nil
	})
	if err != nil || len(files) < 1000 {
		t.Fatalf("%d run and compile files in %s: %v", len(files), root, err)
	}
	sort.Strings(files)
	for _, dir := range []string{"ao", "out"} {
		old, _ := filepath.Glob(filepath.Join(goCorpusDir, dir, "*"))
		for _, f := range old {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	out := make([]goVerdict, len(files))
	var wg sync.WaitGroup
	slots := make(chan bool, testWorkers())
	for i := range files {
		i := i
		wg.Add(1)
		slots <- true
		go func() {
			defer func() { <-slots; wg.Done() }()
			out[i] = goVerdict{files[i], translateGoTest(t, root, files[i], toRun[files[i]])}
		}()
	}
	wg.Wait()
	text := "# Go's test folder, " + runtime.Version() + ". Written by TestGoCorpusWrite; do not edit.\n"
	for _, v := range out {
		text += v.file + "\t" + v.verdict + "\n"
		if strings.HasPrefix(v.verdict, "BUG") {
			t.Errorf("%s: %s", v.file, v.verdict)
		}
	}
	if err := os.WriteFile(filepath.Join(goCorpusDir, "verdicts.txt"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// goTestAction is the first comment that is not a build line; it tells Go's test runner what to do.
func goTestAction(src string) string {
	for _, l := range strings.Split(src, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "//") && l != "//" && !strings.HasPrefix(l, "//go:build") && !strings.HasPrefix(l, "// +build") {
			return l
		}
	}
	return ""
}

func translateGoTest(t *testing.T, root, file string, run bool) string {
	path := filepath.Join(root, filepath.FromSlash(file))
	src, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
		return "BUG"
	}
	text, err := go2ao.Translate(path, src)
	var no *go2ao.Unsupported
	if errors.As(err, &no) {
		return "not translated: " + no.Feature
	} else if err != nil {
		return "not translated: Go does not accept the file by itself"
	}
	v := goVerdict{file: file}
	var want string
	if run {
		var code int
		if want, code = runForCorpus(t, 2*time.Minute, "go", "run", path); code != 0 {
			return fmt.Sprintf("BUG: Go itself fails: %.80q", want)
		}
	}
	ao := filepath.Join(goCorpusDir, "ao", v.base()+".ao")
	head := "// Translated by src/go2ao from Go's test/" + file + ".\n// Copyright The Go Authors; BSD licence in ../LICENSE.\n"
	if !run {
		head += onlyCompiled
	}
	if err := os.WriteFile(ao, []byte(head+text), 0o644); err != nil {
		t.Error(err)
	}
	if want != "" {
		if err := os.WriteFile(filepath.Join(goCorpusDir, "out", v.base()+".txt"), []byte(want), 0o644); err != nil {
			t.Error(err)
		}
	}
	verdict := goCorpusVerdict(t, file, ao, want)
	if !strings.HasPrefix(verdict, "BUG") {
		return verdict
	}
	// go2ao left out the text of a value, and the program printed it
	if m := regexp.MustCompile(`<go2ao: ([^>]*)>`).FindStringSubmatch(verdict); m != nil {
		for _, f := range []string{ao, filepath.Join(goCorpusDir, "out", v.base()+".txt")} {
			if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Error(err)
			}
		}
		return "not translated: printing " + m[1]
	}
	return verdict
}

// TestDifferencesFromGo runs each pair of examples in docs/DIFFERENCES_FROM_GO.md on Go and on Aion.
func TestDifferencesFromGo(t *testing.T) {
	raw, err := os.ReadFile("../docs/DIFFERENCES_FROM_GO.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile("(?s)```(go|aion)\n(.*?) // prints ([^\n]*)\n```").FindAllStringSubmatch(string(raw), -1)
	if len(blocks) != 14 || strings.Count(string(raw), "```") != 2*len(blocks) {
		t.Fatalf("found %d examples that end in `// prints …`, want 14", len(blocks))
	}
	for i, b := range blocks {
		lang, body, want := b[1], b[2], b[3]
		if lang != []string{"go", "aion"}[i%2] {
			t.Fatalf("example %d is %s: each Go example is followed by one in Aion", i, lang)
		}
		if i%2 == 1 && want == blocks[i-1][3] {
			t.Errorf("example %d: both print %q, so there is no difference", i, want)
		}
		t.Run(fmt.Sprintf("%d_%s", i/2, lang), func(t *testing.T) {
			t.Parallel()
			var got string
			if lang == "go" {
				path := filepath.Join(t.TempDir(), "main.go")
				src := "package main\n\nimport \"fmt\"\n\nfunc main() {\n" + body + "\n}\n"
				if strings.Contains(body, "func main()") {
					src = "package main\n\nimport \"fmt\"\n\n" + body + "\n"
				}
				if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
				got, _ = runForCorpus(t, 2*time.Minute, "go", "run", path)
			} else {
				path := filepath.Join(t.TempDir(), "main.ao")
				src := "func main() {\n" + body + "\n}\n"
				if strings.Contains(body, "func main()") {
					src = body + "\n"
				}
				if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
				if v := goCorpusVerdict(t, "", path, want); !strings.HasPrefix(v, "same") {
					t.Error(v)
				}
				return
			}
			if got != want {
				t.Errorf("printed %q, want %q", got, want)
			}
		})
	}
}
