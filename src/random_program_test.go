package main

import (
	"context"
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// A randomCase is one random program with the answers that it must give.
type randomCase struct {
	seed   int64
	n      int // makes its names different from those of the others
	p      *mprog
	rule   langRule
	inputs [][]mval        // of the wants
	worked map[*mexpr]bool // divisions and calls that gave a result for some input
}

func randomInputs(r *rand.Rand, t *mtype) mval {
	if t.kind == "bool" {
		return r.Intn(2) == 0
	}
	all := []*big.Int{t.min(), t.max()}
	for _, n := range []int64{0, 1, 2, 3, 5, 7, 100, -1, -2, -9} {
		if v := big.NewInt(n); t.fits(v) {
			all = append(all, v, v)
		}
	}
	return all[r.Intn(len(all))]
}

func (p *mprog) inputs(seed int64) (out [][]mval) {
	r := rand.New(rand.NewSource(seed))
	for i := 0; i < 24; i++ {
		var in []mval
		for _, q := range p.fns[len(p.fns)-1].ps {
			in = append(in, randomInputs(r, q.t))
		}
		out = append(out, in)
	}
	return out
}

// repair takes out what stops p, until most inputs give a result.
func (p *mprog) repair(seed int64) {
	for i := 0; i < 60; i++ {
		var at *mstmt
		stops := 0
		for _, in := range p.inputs(seed) {
			m := &machine{keep: true, broken: map[*mexpr]bool{}}
			if _, stop, ok := p.run(m, in); stop != nil || !ok {
				if stops++; at == nil {
					at = m.at
				}
			}
		}
		if stops < 8 || at == nil || !p.takeOut(at) {
			return
		}
	}
}

// takeOut removes s, or makes it do something simple when others need it.
func (p *mprog) takeOut(s *mstmt) bool {
	switch s.op {
	case "multi", "break", "continue":
		return false
	case "var", "let":
		v := plainValue(s.e[0].t)
		if v == nil {
			return false
		}
		s.op, s.t, s.e = "var", v.t, []*mexpr{v}
	case "return":
		for i, e := range s.e {
			if s.e[i] = plainValue(e.t); s.e[i] == nil {
				s.e[i] = e
				return false
			}
		}
	case "if", "for":
		s.e[0] = &mexpr{op: "lit", t: tBool, v: s.op == "if"}
	default:
		var clean func(b []*mstmt) []*mstmt
		clean = func(b []*mstmt) (out []*mstmt) {
			for _, x := range b {
				for i := range x.b {
					x.b[i] = clean(x.b[i])
				}
				for _, e := range x.e {
					eachExpr(e, func(e *mexpr) { e.body = clean(e.body) })
				}
				if x != s && (x.op != "defer" || len(x.b[0]) > 0) {
					out = append(out, x)
				}
			}
			return out
		}
		for _, f := range p.fns {
			f.body = clean(f.body)
		}
	}
	return true
}

// plainValue is a value of type t that nothing can stop, or nil.
func plainValue(t *mtype) *mexpr {
	switch t.kind {
	case "int":
		return lit(t, 1)
	case "bool":
		return &mexpr{op: "lit", t: t, v: true}
	case "str":
		return &mexpr{op: "lit", t: t, v: "ab"}
	case "float":
		return &mexpr{op: "lit", t: t, v: 1.5}
	case "slice":
		n := int64(3)
		if !t.elem.hasZero() {
			n = 0
		}
		return &mexpr{op: "make", t: t, a: []*mexpr{lit(tI64, n)}}
	case "map":
		return &mexpr{op: "makemap", t: t}
	case "struct":
		if t.hasZero() {
			return &mexpr{op: "struct", t: t}
		}
		e := &mexpr{op: "struct", t: t}
		for i, f := range t.fields {
			v := plainValue(f.t)
			if v == nil {
				return nil
			}
			e.n = append(e.n, i)
			e.a = append(e.a, v)
		}
		return e
	case "ref":
		el := plainValue(t.elem)
		if el == nil {
			return nil
		}
		return &mexpr{op: "new", t: t, a: []*mexpr{el}}
	case "enum":
		for i, f := range t.fields {
			if f.t == nil {
				return &mexpr{op: "variant", t: t, n: []int{i}}
			} else if v := plainValue(f.t); v != nil {
				return &mexpr{op: "variant", t: t, n: []int{i}, a: []*mexpr{v}}
			}
		}
	}
	return nil
}

// answer runs p here for a few inputs. It is nil if no input gives a short run.
func (p *mprog) answer(seed int64, n int) *randomCase {
	f, inputs := p.fns[len(p.fns)-1], p.inputs(seed)
	m := &machine{keep: true, broken: map[*mexpr]bool{}}
	for _, in := range inputs {
		p.run(m, in)
	}
	p.dropPromises(func(c *mexpr) bool { return m.broken[c] && c.n == nil })
	c := &randomCase{seed: seed, n: n, p: p, worked: map[*mexpr]bool{}}
	c.rule = langRule{at: "random", name: fmt.Sprint("seed-", seed), known: map[string]string{}, gnoHolds: true, code: useEverything(p.text())}
	stops, seen := 0, map[string]bool{}
	for _, in := range inputs {
		m := &machine{}
		res, stop, ok := p.run(m, in)
		for e := range m.worked {
			c.worked[e] = true
		}
		c.rule.rings = c.rule.rings || m.ring()
		var w ruleWant
		for i, v := range in {
			w.args = append(w.args, mlit(f.ps[i].t, v))
		}
		if key := strings.Join(w.args, ","); !ok || seen[key] {
			continue
		} else {
			seen[key] = true
		}
		if stop != nil {
			if stops++; stops > 1 {
				continue
			}
			w.stops = true
		} else {
			w.value = mlit(f.res[0], res)
		}
		if len(c.rule.wants) < 4 {
			c.rule.wants, c.inputs = append(c.rule.wants, w), append(c.inputs, in)
		}
	}
	if len(c.rule.wants) == 0 {
		return nil
	}
	c.rule.rename(n)
	return c
}

func (p *mprog) dropPromises(bad func(*mexpr) bool) (dropped bool) {
	keep := func(cs []*mexpr) (out []*mexpr) {
		for _, c := range cs {
			if !bad(c) {
				out = append(out, c)
			}
		}
		dropped = dropped || len(out) < len(cs)
		return out
	}
	for _, fn := range p.fns {
		fn.requires, fn.ensures = keep(fn.requires), keep(fn.ensures)
		eachStmt(fn.body, func(s *mstmt) {
			if s.op == "for" || s.op == "range" {
				s.e = append(s.e[:1:1], keep(s.e[1:])...)
			}
		})
	}
	return dropped
}

func eachStmt(b []*mstmt, f func(*mstmt)) {
	for _, s := range b {
		f(s)
		for _, in := range s.b {
			eachStmt(in, f)
		}
		for _, e := range s.e {
			eachExpr(e, func(e *mexpr) { eachStmt(e.body, f) })
		}
	}
}

func eachExpr(e *mexpr, f func(*mexpr)) {
	if e == nil {
		return
	}
	f(e)
	for _, a := range e.a {
		eachExpr(a, f)
	}
}

// allowed says whether the prover accepts the program. A promise that it finds false is dropped, as a
// promise only has to hold for the inputs tried so far; a stop that it foresees must be a real one.
func (c *randomCase) allowed(dir string) (ok bool, wrong string) {
	for i := 0; i < 12; i++ {
		b := &ruleBench{r: &c.rule, says: map[string]string{}, dir: dir}
		_, _, d, stage := b.prove("plain", c.rule.plainProgram()+ruleMain)
		if d == nil {
			return true, ""
		}
		text := fmt.Sprintf("%s: %s %s (line %d)", stage, d.ErrorCode, d.Message, d.Span.Line)
		if stage != "prove" {
			return false, text
		}
		if c.p.dropPromises(func(e *mexpr) bool { return e.line == d.Span.Line }) {
			next := c.p.answer(c.seed, c.n)
			if next == nil {
				return false, ""
			}
			*c = *next
			continue
		}
		if works(c.p, d, c.worked) {
			return false, text + ": but it gives a result"
		}
		return false, ""
	}
	return false, ""
}

// works says whether the division or call that the prover refuses always gives a result when it runs,
// and does run. It is unsure, and says no, if the line has several.
func works(p *mprog, d *Diagnostic, worked map[*mexpr]bool) bool {
	var found []*mexpr
	look := func(e *mexpr) {
		div := e.op == "bin" && (e.s == "/" || e.s == "%")
		if div && strings.HasPrefix(d.Message, "division") || e.op == "call" && strings.HasPrefix(d.Message, "call to") {
			found = append(found, e)
		}
	}
	for _, fn := range p.fns {
		eachStmt(fn.body, func(s *mstmt) {
			if s.line == d.Span.Line {
				for _, e := range s.e {
					eachExpr(e, look)
				}
			}
		})
	}
	return len(found) == 1 && worked[found[0]]
}

// known asks for each input whether the prover, when it knows the input, still accepts the program.
func (c *randomCase) known(b *ruleBench) {
	b.skip = map[int]bool{}
	for i, w := range c.rule.wants {
		only := func(k int) string {
			if k == i {
				return c.rule.id("known", k)
			}
			return ""
		}
		_, _, d, _ := b.prove("known", c.rule.code+c.rule.withCopies(only, func(int) string { return "" })+ruleMain)
		if d == nil {
			continue
		}
		b.skip[i] = true
		// The copy has two more lines at its head, and stands below the program.
		e := *d
		head := strings.Count(ruleHeadLine+c.rule.code[:strings.Index(c.rule.code, "func "+c.rule.fn+"(")], "\n")
		e.Span.Line -= strings.Count(ruleHeadLine+c.rule.code, "\n") + 2 - head
		m := &machine{}
		if c.p.run(m, c.inputs[i]); !w.stops && works(c.p, &e, m.worked) {
			b.bad("prover", "%s is %s, but it is refused: %s %s", b.call(i), w, d.ErrorCode, d.Message)
		}
	}
}

// A randomFault is a tool that is wrong about one program.
type randomFault struct {
	c          *randomCase
	tool, text string
}

// kind is the fault without its numbers, so that the same fault in two programs looks the same.
func (f randomFault) kind() string {
	s := regexp.MustCompile(`"[^"]*"|-?\d+|f\([^)]*\)`).ReplaceAllString(f.text, "#")
	return f.tool + ": " + s[:min(len(s), 90)]
}

type faultLog struct {
	mu  sync.Mutex
	all []string
}

func (l *faultLog) Errorf(f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.all = append(l.all, fmt.Sprintf(f, a...))
}

// A randomBench runs programs through the tools in use.
type randomBench struct {
	t     *testing.T
	cc    string
	z3    string
	lean  string
	viper bool
	gno   bool
	rules bool // the structs have rules, so the program with all checks says what is right
	mu    sync.Mutex
	tally map[string]int
}

const saysCopied = "refused: a closure copied a variable that changes"

func (rb *randomBench) count(what string) {
	rb.mu.Lock()
	rb.tally[what]++
	rb.mu.Unlock()
}

// ask gives every fault that the tools show. only, if set, leaves out the others.
func (rb *randomBench) ask(cases []*randomCase, only string) (faults []randomFault) {
	use := func(tool string) bool { return only == "" || only == tool }
	dir, err := os.MkdirTemp(rb.t.TempDir(), "r")
	if err != nil {
		rb.t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	all := make([]*ruleBench, len(cases))
	sideBySide(len(cases), func(i int) {
		b := &ruleBench{r: &cases[i].rule, says: map[string]string{}, dir: filepath.Join(dir, fmt.Sprint("c", i))}
		all[i] = b
		_ = os.MkdirAll(b.dir, 0o755)
		ok, wrong := cases[i].allowed(b.dir)
		if rb.rules && !ok {
			wrong = "" // a rule that is always broken is refused
		}
		if strings.Contains(wrong, "E320_CLOSURE_COPY_CHANGED") { // the language refuses these on purpose
			rb.count(saysCopied)
			return
		}
		if strings.Contains(wrong, "E102_MUT_ALIAS the loop body changes") { // and a closure replaces the list
			rb.count("refused: a loop changes and replaces its list")
			return
		}
		if wrong != "" {
			b.bad("check", "%s", wrong)
		}
		if !ok {
			rb.count("refused by the checker or the prover")
			return
		}
		if b.ok = true; !rb.rules && (use("run") || use("prover")) {
			cases[i].known(b)
		}
		if b.ok && !rb.rules && use("prover") {
			b.says["prover"] = b.prover()
		}
		if b.ok && (use("smt") || use("lean")) {
			f, d := b.check("claims", b.r.claims()+ruleMain)
			if d != nil {
				b.bad("run", "claims: %s %s (line %d)", d.ErrorCode, d.Message, d.Span.Line)
				return
			}
			if rb.z3 != "" && use("smt") {
				b.says["smt"] = b.smt(f, rb.z3)
			}
			if rb.lean != "" && use("lean") {
				b.says["lean"] = b.askLean(f, rb.lean)
			}
		}
	})
	// The other tools take many programs at once. If one of those breaks the whole batch, halve it.
	var group func(tool string, some []*ruleBench, f func(*ruleHall))
	seq := 0
	group = func(tool string, some []*ruleBench, f func(*ruleHall)) {
		log := &faultLog{}
		seq++
		h := &ruleHall{t: log, dir: filepath.Join(dir, fmt.Sprint(tool, seq)), all: some}
		_ = os.MkdirAll(h.dir, 0o755)
		f(h)
		switch {
		case len(log.all) == 0:
		case len(some) == 1:
			some[0].bad(tool, "%s", log.all[0])
		default:
			group(tool, some[:len(some)/2], f)
			group(tool, some[len(some)/2:], f)
		}
	}
	var good []*ruleBench
	for _, b := range all {
		if b.ok {
			good = append(good, b)
		}
	}
	if len(good) > 0 {
		if use("run") {
			group("run", good, func(h *ruleHall) {
				h.learn = rb.rules
				h.runAll(rb.cc)
				for ; h.learned > 0; h.learned-- {
					rb.count("stops at a struct rule")
				}
			})
		}
		if rb.gno && use("gno") {
			group("gno", good, func(h *ruleHall) { h.askGno() })
		}
		if rb.viper && use("viper") {
			group("viper", good, func(h *ruleHall) {
				h.slow = func(b *ruleBench) { b.says["viper"] = saysSlow }
				h.askViper()
			})
		}
	}
	for i, b := range all {
		seen := map[string]bool{}
		for _, w := range b.wrong {
			if !seen[w[0]] {
				faults = append(faults, randomFault{cases[i], w[0], w[1]})
			}
			seen[w[0]] = true
		}
		for tool, s := range b.says {
			if b.ok {
				rb.count(tool + " " + s)
			}
		}
		if b.says["viper"] == saysSlow {
			rb.t.Logf("seed %d: Viper gave no answer in time", cases[i].seed)
		}
	}
	return faults
}

// TestRandomPrograms compares every tool with the interpreter of random_model_test.go.
// AION_RANDOM_N programs from AION_RANDOM_SEED on; AION_RANDOM_TOOL picks one tool.
func TestRandomPrograms(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	number := func(name string, def int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return n
		}
		return def
	}
	n, first := number("AION_RANDOM_N", 60), number("AION_RANDOM_SEED", 1)
	long := os.Getenv("AION_RANDOM_N") != "" && !testing.Short()
	rb := &randomBench{t: t, cc: cc, z3: findZ3Binary(), gno: true, tally: map[string]int{}}
	if long {
		rb.lean, _ = findLeanBinary("")
		rb.viper = noLiveSilicon() == ""
	}
	only := os.Getenv("AION_RANDOM_TOOL") // run, prover, gno, smt, lean or viper
	byKind := map[string][]randomFault{}
	const batch = 60
	for at := 0; at < n; at += batch {
		var cases []*randomCase
		for i := at; i < min(n, at+batch); i++ {
			seed := int64(first + i)
			if c := randomProg(seed).answer(seed, i-at); c != nil {
				cases = append(cases, c)
			} else {
				rb.count("too long")
			}
		}
		for _, f := range rb.ask(cases, only) {
			byKind[f.kind()] = append(byKind[f.kind()], f)
		}
	}
	t.Logf("%v", rb.tally)
	// A few slow programs are normal. Many mean that Viper is stuck, and then this test shows nothing.
	if slow := rb.tally["viper "+saysSlow]; slow > max(2, n/20) {
		t.Errorf("Viper gave no answer in time on %d of %d programs", slow, n)
	}
	if copied := rb.tally[saysCopied]; copied > max(4, n/20) {
		t.Errorf("%d of %d programs change a variable that a closure copied: too few are left to compare", copied, n)
	}
	for k, fs := range byKind { // before the shrinking, which may run out of time
		t.Logf("%d times %s, first seed %d", len(fs), k, fs[0].c.seed)
	}
	shown := 0
	for k, fs := range byKind {
		f, seeds := fs[0], ""
		for _, g := range fs[:min(len(fs), 8)] {
			seeds += fmt.Sprint(" ", g.c.seed)
			if len(g.c.rule.code) < len(f.c.rule.code) {
				f = g
			}
		}
		if shown++; shown <= 12 {
			f = rb.shrink(f, number("AION_RANDOM_SHRINK", 600))
		}
		t.Errorf("%d times %s (seeds%s)\n%s\n%swants %v", len(fs), k, seeds, f.text, f.c.rule.code, f.c.rule.wants)
	}
}

// A program without an answer in time is asked again alone and counted, and hides no wrong answer.
func TestRandomProgramsCountSlowViper(t *testing.T) {
	t.Setenv("AION_CACHE_DIR", t.TempDir())
	real := viperExecFn
	defer func() { viperExecFn = real }()
	var cases []*randomCase
	for seed := int64(9200034); len(cases) < 4; seed++ {
		c := randomProg(seed).answer(seed, len(cases))
		if c == nil {
			continue
		}
		if ok, _ := c.allowed(t.TempDir()); ok {
			cases = append(cases, c)
		}
	}
	slow := map[string]bool{cases[1].rule.fn: true}
	viperExecFn = func(path, backend string, _ ViperConfig) (string, string, int, error) {
		src, err := os.ReadFile(path)
		if err != nil {
			return "", "", 1, err
		}
		for fn := range slow {
			if regexp.MustCompile(`\bfn_` + fn + `\b`).Match(src) {
				return "Silicon 1.1\n", "", 1, fmt.Errorf("viper %s timed out after 3m0s: %w", backend, context.DeadlineExceeded)
			}
		}
		return "Silicon finished verification successfully in 1s.\n", "", 0, nil // also for false claims
	}
	ask := func() (map[string]int, []randomFault) {
		rb := &randomBench{t: t, viper: true, tally: map[string]int{}}
		return rb.tally, rb.ask(cases, "viper")
	}
	tally, faults := ask()
	if tally["viper "+saysSlow] != 1 || len(faults) != 3 {
		t.Errorf("one slow program among three wrong answers: %v, %d faults", tally, len(faults))
	}
	for _, f := range faults {
		if f.c == cases[1] {
			t.Errorf("the slow program counts as wrong: %s", f.text)
		}
	}
	for _, c := range cases {
		slow[c.rule.fn] = true
	}
	if tally, faults = ask(); tally["viper "+saysSlow] != 4 || len(faults) != 0 {
		t.Errorf("four slow programs: %v, %d faults", tally, len(faults))
	}
}
