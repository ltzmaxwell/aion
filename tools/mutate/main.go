// Command mutate plants one small bug at a time in a scratch copy of the repo
// and runs a test subset; a mutant that builds and passes is a survivor.
// See eval/mutation/README.md.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type mutant struct {
	File       string // relative to repo, e.g. src/cert.go
	Line, Col  int
	Func       string
	Kind       string
	Start, End int // byte range replaced
	Repl       string
}

func (m mutant) key() string {
	return fmt.Sprintf("%s:%d:%d %s %s", m.File, m.Line, m.Col, m.Func, m.Kind)
}

var swapOp = map[token.Token]token.Token{
	token.LSS: token.LEQ, token.LEQ: token.LSS, token.GTR: token.GEQ, token.GEQ: token.GTR,
	token.EQL: token.NEQ, token.NEQ: token.EQL, token.LAND: token.LOR, token.LOR: token.LAND,
}

// collect lists every mutant in file whose enclosing function matches funcs.
func collect(repo, file string, funcs *regexp.Regexp) ([]mutant, error) {
	src, err := os.ReadFile(filepath.Join(repo, file))
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, 0)
	if err != nil {
		return nil, err
	}
	var out []mutant
	off := func(p token.Pos) int { return fset.Position(p).Offset }
	add := func(fn string, p, e token.Pos, kind, repl string) {
		pos := fset.Position(p)
		out = append(out, mutant{File: file, Line: pos.Line, Col: pos.Column, Func: fn, Kind: kind, Start: off(p), End: off(e), Repl: repl})
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		name := fd.Name.Name
		if fd.Recv != nil && len(fd.Recv.List) == 1 {
			t := fd.Recv.List[0].Type
			if s, ok := t.(*ast.StarExpr); ok {
				t = s.X
			}
			if id, ok := t.(*ast.Ident); ok {
				name = id.Name + "." + name
			}
		}
		if funcs != nil && !funcs.MatchString(name) {
			continue
		}
		// Results of the innermost function: is the last one error or *Diagnostic?
		var stack []*ast.FuncType
		lastNilable := func() bool {
			ft := stack[len(stack)-1]
			if ft.Results == nil || len(ft.Results.List) == 0 {
				return false
			}
			t := ft.Results.List[len(ft.Results.List)-1].Type
			s := string(src[off(t.Pos()):off(t.End())])
			return s == "error" || s == "*Diagnostic" || s == "*diag.Diagnostic"
		}
		stack = append(stack, fd.Type)
		var walk func(n ast.Node) bool
		walk = func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncLit:
				stack = append(stack, x.Type)
				ast.Inspect(x.Body, walk)
				stack = stack[:len(stack)-1]
				return false
			case *ast.BinaryExpr:
				if to, ok := swapOp[x.Op]; ok {
					add(name, x.OpPos, x.OpPos+token.Pos(len(x.Op.String())), x.Op.String()+"->"+to.String(), to.String())
				}
			case *ast.IfStmt:
				c := string(src[off(x.Cond.Pos()):off(x.Cond.End())])
				add(name, x.Cond.Pos(), x.Cond.End(), "negate-if", "!("+c+")")
			case *ast.ReturnStmt:
				if len(x.Results) > 0 && lastNilable() {
					r := x.Results[len(x.Results)-1]
					if id, ok := r.(*ast.Ident); !ok || id.Name != "nil" {
						add(name, r.Pos(), r.End(), "return-nil", "nil")
					}
				}
				if len(x.Results) == 0 {
					add(name, x.Pos(), x.End(), "drop-return", "")
				}
			case *ast.BranchStmt:
				if x.Tok == token.CONTINUE || x.Tok == token.BREAK {
					add(name, x.Pos(), x.End(), "drop-"+x.Tok.String(), "")
				}
			case *ast.BasicLit:
				if x.Kind == token.INT && (x.Value == "0" || x.Value == "1") {
					add(name, x.Pos(), x.End(), "const-"+x.Value, map[string]string{"0": "1", "1": "0"}[x.Value])
				}
			}
			return true
		}
		ast.Inspect(fd.Body, walk)
	}
	return out, nil
}

// covered reads a go cover profile into file -> set of covered lines.
func covered(path string) (map[string]map[int]bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cov := map[string]map[int]bool{}
	for _, ln := range strings.Split(string(b), "\n") {
		// aionc/cert.go:12.3,14.5 2 1
		i := strings.LastIndex(ln, ":")
		fs := strings.Fields(ln)
		if i < 0 || len(fs) != 3 || fs[2] == "0" {
			continue
		}
		file := "src/" + strings.TrimPrefix(ln[:i], "aionc/")
		var l0, c0, l1, c1 int
		if _, err := fmt.Sscanf(fs[0][i+1:], "%d.%d,%d.%d", &l0, &c0, &l1, &c1); err != nil {
			continue
		}
		if cov[file] == nil {
			cov[file] = map[int]bool{}
		}
		for l := l0; l <= l1; l++ {
			cov[file][l] = true
		}
	}
	return cov, nil
}

func copyTree(from, to string) error {
	return filepath.Walk(from, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		if info.IsDir() && (rel == ".git" || rel == "bin") {
			return filepath.SkipDir
		}
		dst := filepath.Join(to, rel)
		if info.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, info.Mode().Perm())
	})
}

type runner struct {
	dir      string // scratch copy of the repo
	pkg      string // package of the tests, seen from src
	judge    string // run instead of the tests
	run      string
	run2     string // survivors of run are tried again with run2
	timeout1 time.Duration
	short    bool
	timeout  time.Duration
}

// try returns killed, survived or invalid (does not build).
func (r runner) try(m *mutant, orig []byte) (string, string) {
	if m != nil {
		path := filepath.Join(r.dir, m.File)
		var b bytes.Buffer
		b.Write(orig[:m.Start])
		b.WriteString(m.Repl)
		b.Write(orig[m.End:])
		if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
			return "error", err.Error()
		}
		defer os.WriteFile(path, orig, 0o644)
	}
	if r.judge != "" {
		out, err := exec.Command(r.judge, r.dir).CombinedOutput()
		if err != nil {
			return "killed", firstLine(string(out))
		}
		return "survived", firstLine(string(out))
	}
	src := filepath.Join(r.dir, "src")
	bin := filepath.Join(r.dir, "aion.test")
	if out, err := exec.Command("go", "test", "-C", src, "-c", "-o", bin, r.pkg).CombinedOutput(); err != nil {
		return "invalid", firstLine(string(out))
	}
	for i, run := range []string{r.run, r.run2} {
		if run == "" {
			continue
		}
		limit := r.timeout
		if i == 0 && r.timeout1 > 0 {
			limit = r.timeout1
		}
		cmd := exec.Command(bin, "-test.short="+strconv.FormatBool(r.short), "-test.count=1", "-test.failfast", "-test.run", run, "-test.timeout", limit.String())
		cmd.Dir = filepath.Join(src, r.pkg)
		cmd.Env = append(os.Environ(), "AION_PKG_CACHE="+filepath.Join(r.dir, ".pkgcache"))
		if out, err := cmd.CombinedOutput(); err != nil {
			return "killed", failedTest(string(out))
		}
	}
	return "survived", ""
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, ".go:") {
			return strings.TrimSpace(l)
		}
	}
	return strings.TrimSpace(s)
}

var failRE = regexp.MustCompile(`--- FAIL: (\S+)`)

func failedTest(out string) string {
	if m := failRE.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	if strings.Contains(out, "panic: test timed out") {
		return "timeout"
	}
	return "fail"
}

// filterKeys keeps the mutants listed in path (keep) or those not listed (!keep).
// A listed key may leave out the column.
func filterKeys(all []mutant, path string, keep bool) []mutant {
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	want := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		want[strings.TrimSpace(l)] = true
	}
	var out []mutant
	for _, m := range all {
		noCol := fmt.Sprintf("%s:%d %s %s", m.File, m.Line, m.Func, m.Kind)
		if (want[m.key()] || want[noCol]) == keep {
			out = append(out, m)
		}
	}
	return out
}

func main() {
	repo := flag.String("repo", ".", "repo root")
	scratch := flag.String("scratch", "", "dir for scratch copies (required)")
	files := flag.String("files", "", "comma list of files relative to repo, each optionally file@funcregexp")
	funcs := flag.String("funcs", "", "regexp of enclosing func names (Type.Name for methods)")
	run := flag.String("run", "", "test regexp")
	judge := flag.String("judge", "", "program run with the scratch copy as its argument, instead of the tests; exit code 0 means survived")
	pkg := flag.String("pkg", ".", "package of the tests, seen from src")
	run2 := flag.String("run2", "", "slower test regexp, run only on survivors of -run")
	n := flag.Int("n", 0, "sample size (0 = all)")
	seed := flag.Int64("seed", 1, "sample seed")
	jobs := flag.Int("jobs", 3, "parallel scratch copies")
	cover := flag.String("cover", "", "cover profile: mutants on uncovered lines are reported, not run")
	timeout := flag.Duration("timeout", 5*time.Minute, "per-mutant test timeout")
	timeout1 := flag.Duration("timeout1", 0, "timeout of the -run stage when -run2 is set (default -timeout)")
	list := flag.Bool("list", false, "only list mutants")
	nobase := flag.Bool("nobase", false, "skip the check that the unmutated tests pass")
	short := flag.Bool("short", true, "run tests with -test.short (leaves out real Viper and Lean)")
	only := flag.String("only", "", "run only mutants whose key contains this")
	keys := flag.String("keys", "", "file of mutant keys (file:line[:col] func kind), one per line; run only those")
	skip := flag.String("skip", "", "file of mutant keys to leave out")
	lines := flag.String("lines", "", "comma list file:from-to; mutants in a listed file must fall in one of its ranges")
	flag.Parse()
	var re *regexp.Regexp
	if *funcs != "" {
		re = regexp.MustCompile(*funcs)
	}
	var all []mutant
	for _, f := range strings.Split(*files, ",") {
		fre := re // file@regexp narrows that file to matching funcs
		if i := strings.Index(f, "@"); i >= 0 {
			f, fre = f[:i], regexp.MustCompile(f[i+1:])
		}
		ms, err := collect(*repo, strings.TrimSpace(f), fre)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		all = append(all, ms...)
	}
	if *lines != "" {
		ranges := map[string][][2]int{}
		for _, r := range strings.Split(*lines, ",") {
			var a, b int
			i := strings.LastIndex(r, ":")
			fmt.Sscanf(r[i+1:], "%d-%d", &a, &b)
			ranges[r[:i]] = append(ranges[r[:i]], [2]int{a, b})
		}
		var keep []mutant
		for _, m := range all {
			rs, ok := ranges[m.File]
			in := !ok
			for _, r := range rs {
				in = in || r[0] <= m.Line && m.Line <= r[1]
			}
			if in {
				keep = append(keep, m)
			}
		}
		all = keep
	}
	if *keys != "" {
		all = filterKeys(all, *keys, true)
	}
	if *only != "" {
		var keep []mutant
		for _, m := range all {
			if strings.Contains(m.key(), *only) {
				keep = append(keep, m)
			}
		}
		all = keep
	}
	total := len(all)
	if *n > 0 && *n < len(all) {
		rand.New(rand.NewSource(*seed)).Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		all = all[:*n]
		sort.SliceStable(all, func(i, j int) bool {
			return all[i].File < all[j].File || all[i].File == all[j].File && all[i].Line < all[j].Line
		})
	}
	if *skip != "" { // after sampling, so a rerun keeps the same sample
		all = filterKeys(all, *skip, false)
	}
	fmt.Printf("# %d mutants, %d picked\n", total, len(all))
	if *list {
		for _, m := range all {
			fmt.Println(m.key())
		}
		return
	}
	var cov map[string]map[int]bool
	if *cover != "" {
		var err error
		if cov, err = covered(*cover); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	orig := map[string][]byte{}
	for _, m := range all {
		if orig[m.File] == nil {
			orig[m.File], _ = os.ReadFile(filepath.Join(*repo, m.File))
		}
	}
	work := make(chan *mutant)
	var mu sync.Mutex
	tally := map[string]int{}
	w := bufio.NewWriter(os.Stdout)
	emit := func(status, why string, m *mutant) {
		mu.Lock()
		defer mu.Unlock()
		tally[status]++
		fmt.Fprintf(w, "%s\t%s\t%s\n", status, m.key(), why)
		w.Flush()
	}
	var wg sync.WaitGroup
	for j := 0; j < *jobs; j++ {
		dir := filepath.Join(*scratch, "w"+strconv.Itoa(j))
		os.RemoveAll(dir)
		if err := copyTree(*repo, dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		r := runner{dir: dir, pkg: *pkg, judge: *judge, run: *run, run2: *run2, timeout: *timeout, timeout1: *timeout1, short: *short}
		if j == 0 && !*nobase {
			if st, why := r.try(nil, nil); st != "survived" {
				fmt.Fprintf(os.Stderr, "baseline does not pass: %s %s\n", st, why)
				os.Exit(2)
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for m := range work {
				st, why := r.try(m, orig[m.File])
				emit(st, why, m)
			}
		}()
	}
	for i := range all {
		m := &all[i]
		if cov != nil && !cov[m.File][m.Line] {
			emit("uncovered", "", m)
			continue
		}
		work <- m
	}
	close(work)
	wg.Wait()
	fmt.Fprintf(w, "# killed %d survived %d uncovered %d invalid %d\n", tally["killed"], tally["survived"], tally["uncovered"], tally["invalid"])
	w.Flush()
}
