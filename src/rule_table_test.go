package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A langRule is one entry of eval/rules/*.rules (format: eval/rules/README.md).
type langRule struct {
	at, name string
	fn       string            // what f is called: every name is made unique, so rules can share a program
	known    map[string]string // by tool: why it differs, from `~ tool: reason`
	quotes   []string          // words of SPEC.md that this rule tests
	code     string
	wants    []ruleWant
	refused  string // the program is refused with this code ...
	message  string // ... and these words
	prints   *string
	rings    bool // it leaves Refs that hold each other
	gnoHolds bool // skip a stop for a held Ref: Gno output has none (SPEC §5.5)
}

// A ruleWant is one `> f(args) = value` or `> f(args) stops ["message"]`.
type ruleWant struct {
	args        []string
	value, stop string
	stops       bool // with the message stop, or with any if that is empty
}

// What a tool says about a rule. Only "WRONG" is an error by itself.
const (
	saysYes     = "yes"     // it agrees, or proves the result
	saysPart    = "part"    // for some of the inputs
	saysNothing = "silent"  // it proves neither the result nor a false one
	saysRefused = "refused" // it says that it does not cover this
	saysWrong   = "WRONG"
	saysSlow    = "slow" // no answer within its time limit (random programs only)
	saysNoTool  = ""     // not installed here, or the question makes no sense
)

var ruleTools = []string{"run", "constant", "prover", "viper", "gno", "smt", "lean"}

func readRules(t *testing.T) []langRule {
	t.Helper()
	files, err := filepath.Glob("../eval/rules/*.rules")
	if err != nil || len(files) == 0 {
		t.Fatalf("no rule files: %v", err)
	}
	var all []langRule
	seen := map[string]bool{}
	for _, p := range files {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for n, line := range strings.Split(string(raw), "\n") {
			at := fmt.Sprintf("%s:%d", filepath.Base(p), n+1)
			if name, ok := strings.CutPrefix(line, "== "); ok {
				if seen[name] {
					t.Fatalf("%s: second rule called %s", at, name)
				}
				seen[name] = true
				all = append(all, langRule{at: at, name: name, known: map[string]string{}})
				continue
			}
			if strings.HasPrefix(line, "#") || len(all) == 0 {
				continue
			}
			r := &all[len(all)-1]
			switch {
			case strings.HasPrefix(line, ": "):
				r.quotes = append(r.quotes, line[2:])
			case strings.HasPrefix(line, "~ "):
				tool, why, _ := strings.Cut(line[2:], ": ")
				r.known[tool] = why
			case strings.HasPrefix(line, "> "):
				if err := r.want(line[2:]); err != nil {
					t.Fatalf("%s: %v", at, err)
				}
			default:
				r.code += line + "\n"
			}
		}
	}
	for i := range all {
		all[i].rename(i)
	}
	return all
}

var topNameRe = regexp.MustCompile(`(?m)^(?:pure |@pure |ghost )*(?:func|type|enum|const|lemma|extern "C" func) (\w+)|^    ([A-Z]\w*)(?: = iota.*)?$`)

// rename makes the names of the rule's own functions, types and constants unique.
func (r *langRule) rename(i int) {
	r.fn = fmt.Sprintf("f_%d", i)
	if len(r.wants) == 0 {
		return
	}
	for _, m := range topNameRe.FindAllStringSubmatch(r.code, -1) {
		name := m[1] + m[2]
		if m[2] == "Send" {
			continue
		}
		r.code = regexp.MustCompile(`\b`+name+`\b`).ReplaceAllString(r.code, fmt.Sprintf("%s_%d", name, i))
	}
}

// id names the copy of f for one want.
func (r *langRule) id(kind string, i int) string {
	return kind + strings.TrimPrefix(r.fn, "f") + "_" + strconv.Itoa(i)
}

var (
	wantCallRe = regexp.MustCompile(`^f\((.*)\) (= (\S+)|stops(?: ("[^"]+"))?)$`)
	wantHeadRe = regexp.MustCompile(`(?m)^func f_\d+\((.*?)\) (i64|bool) \{`)
)

func (r *langRule) want(s string) error {
	if code, ok := strings.CutPrefix(s, "refused "); ok {
		code, msg, _ := strings.Cut(code, " ")
		r.refused = code
		if msg != "" {
			var err error
			r.message, err = strconv.Unquote(msg)
			return err
		}
		return nil
	}
	if text, ok := strings.CutPrefix(s, "prints "); ok {
		out, err := strconv.Unquote(text)
		r.prints = &out
		return err
	}
	m := wantCallRe.FindStringSubmatch(s)
	if m == nil {
		return fmt.Errorf("cannot read %q", s)
	}
	w := ruleWant{value: m[3], stops: m[3] == ""}
	if m[1] != "" {
		w.args = strings.Split(m[1], ", ")
	}
	if m[4] != "" {
		w.stop, _ = strconv.Unquote(m[4])
	}
	r.wants = append(r.wants, w)
	return nil
}

// withCopies adds a copy of f for each want: name(i) tells its name, and clauses(i) what it promises.
// The copy has the inputs as a `requires`. An empty name leaves the want out.
func (r *langRule) withCopies(name, clauses func(i int) string) string {
	params, kind, body := r.parts()
	out := ""
	for i, w := range r.wants {
		if name(i) == "" {
			continue
		}
		var given []string
		for k, p := range splitParams(params) {
			given = append(given, p[0]+" == "+w.args[k])
		}
		out += fmt.Sprintf("func %s(%s) %s\n", name(i), params, kind)
		if len(given) > 0 {
			out += "    requires " + strings.Join(given, " && ") + "\n"
		}
		if c := clauses(i); c != "" {
			out += "    " + c + "\n"
		}
		out += "{" + body + "\n}\n"
	}
	return out
}

// parts takes f apart: its parameters, the type of its result, and its body.
func (r *langRule) parts() (params, kind, body string) {
	m := wantHeadRe.FindStringSubmatchIndex(r.code)
	end := m[0] + strings.Index(r.code[m[0]:], "\n}")
	return r.code[m[2]:m[3]], r.code[m[4]:m[5]], r.code[m[1]:end]
}

// splitParams gives the name and the type of each parameter.
func splitParams(params string) (out [][2]string) {
	for _, p := range strings.Split(params, ", ") {
		if name, typ, ok := strings.Cut(p, " "); ok {
			out = append(out, [2]string{name, typ})
		}
	}
	return out
}

const (
	ruleHeadLine = "package main\n"
	ruleMain     = "func main() i64 { return 0 }\n"
)

// callAll returns a function that calls fn(i) with the arguments of want i.
func (r *langRule) callAll(fn func(i int) string) string {
	_, kind, _ := r.parts()
	out := fmt.Sprintf("func case%s(i i64) i64 {\n    switch i {\n", strings.TrimPrefix(r.fn, "f"))
	for i, w := range r.wants {
		call := fmt.Sprintf("%s(%s)", fn(i), strings.Join(w.args, ", "))
		switch {
		case fn(i) == "":
		case kind == "bool":
			out += fmt.Sprintf("    case %d:\n        if %s { return 1 }\n        return 0\n", i, call)
		default:
			out += fmt.Sprintf("    case %d: return %s\n", i, call)
		}
	}
	return out + "    }\n    return 0\n}\n"
}

func (w ruleWant) matches(out string) bool {
	if w.stops {
		return strings.HasPrefix(out, "TRAP "+w.stop)
	}
	return out == map[string]string{"true": "1", "false": "0"}[w.value] || out == w.value
}

func (w ruleWant) String() string {
	if w.stops {
		return "stop " + w.stop
	}
	return w.value
}

// merge puts the answers for the single inputs together.
func merge(says []string) string {
	n := map[string]int{}
	for _, s := range says {
		n[s]++
	}
	switch {
	case n[saysWrong] > 0:
		return saysWrong
	case n[saysYes] == len(says):
		return saysYes
	case n[saysYes] > 0:
		return saysPart
	case n[saysRefused] > 0:
		return saysRefused
	}
	return saysNothing
}

// A ruleBench holds what the tools say about one rule, and why.
type ruleBench struct {
	r     *langRule
	dir   string
	wrong [][2]string // tool, reason
	notes []string    // why an answer is not a plain yes
	says  map[string]string
	skip  map[int]bool // with the inputs known, the prover refuses these wants before they run
	ok    bool         // the rule's program is accepted
}

func (b *ruleBench) bad(tool, format string, a ...any) string {
	b.wrong = append(b.wrong, [2]string{tool, fmt.Sprintf(format, a...)})
	return saysWrong
}

func (b *ruleBench) note(tool, format string, a ...any) {
	b.notes = append(b.notes, tool+": "+fmt.Sprintf(format, a...))
}

func (b *ruleBench) call(i int) string {
	return "f(" + strings.Join(b.r.wants[i].args, ", ") + ")"
}

// prove checks and proves a program as `aionc check` does.
func (b *ruleBench) prove(name, src string) (*Unit, []Obligation, *Diagnostic, string) {
	u, obs, d, stage := proveSource(filepath.Join(b.dir, name+".ao"), ruleHeadLine+src)
	if d == nil {
		if d = refuseNopanic(u.File); d != nil {
			stage = "nopanic"
		}
	}
	return u, obs, d, stage
}

// check reads and checks a program, and proves nothing.
func (b *ruleBench) check(name, src string) (*File, *Diagnostic) {
	path := filepath.Join(b.dir, name+".ao")
	if err := os.WriteFile(path, []byte(ruleHeadLine+src), 0o644); err != nil {
		return nil, &Diagnostic{Message: err.Error()}
	}
	u, d, err := loadUnit(path, nil)
	if err != nil {
		return nil, &Diagnostic{Message: err.Error()}
	}
	if d == nil {
		d = checkFile(u.File)
	}
	if d != nil {
		return nil, d
	}
	return u.File, nil
}

func (r *langRule) plainProgram() string {
	return r.code + r.callAll(func(int) string { return r.fn })
}

// knownProgram calls copies that know their inputs, so that the prover removes more checks.
func (b *ruleBench) knownProgram() string {
	pick := func(i int) string {
		if b.skip[i] {
			return ""
		}
		return b.r.id("known", i)
	}
	return b.r.code + b.r.withCopies(pick, func(int) string { return "" }) + b.r.callAll(pick)
}

// accept says whether the rule's programs are accepted, and fills skip.
func (b *ruleBench) accept() {
	if _, _, d, stage := b.prove("plain", b.r.plainProgram()+ruleMain); d != nil {
		b.says["run"] = b.bad("run", "refused (%s): %s %s (line %d)", stage, d.ErrorCode, d.Message, d.Span.Line)
		return
	}
	b.ok, b.skip = true, map[int]bool{}
	for i, w := range b.r.wants {
		one := func(k int) string {
			if k == i {
				return b.r.id("known", k)
			}
			return ""
		}
		src := b.r.code + b.r.withCopies(one, func(int) string { return "" }) + ruleMain
		if _, _, d, _ := b.prove("known", src); d != nil {
			b.skip[i] = true
			if !w.stops {
				b.bad("prover", "%s is %s, but it is refused: %s %s", b.call(i), w, d.ErrorCode, d.Message)
			}
		}
	}
}

// constant works the result out at compile time, when f is one expression without names of its own.
func (b *ruleBench) constant() string {
	params, kind, body := b.r.parts()
	body = strings.TrimSpace(body)
	expr, one := strings.CutPrefix(body, "return ")
	if !one || strings.ContainsAny(body, "\n[") || strings.Contains(expr, "str_") || !strings.HasPrefix(b.r.code, "func f_") {
		return saysNoTool
	}
	var says []string
	for i, w := range b.r.wants {
		src := ""
		for k, p := range splitParams(params) {
			src += fmt.Sprintf("const %s %s = %s\n", p[0], p[1], w.args[k])
		}
		u, _, d, stage := b.prove("const", src+fmt.Sprintf("const r %s = %s\n", kind, expr)+ruleMain)
		switch {
		case d != nil && stage != "prove" && w.stops:
			says = append(says, saysYes)
		case d != nil && strings.Contains(d.Message, "non-constant call"):
			b.note("constant", "%s", d.Message)
			says = append(says, saysRefused)
		case d != nil:
			says = append(says, b.bad("constant", "%s is %s, but it is refused: %s", b.call(i), w, d.Message))
		case w.stops:
			says = append(says, b.bad("constant", "%s must be refused (%s)", b.call(i), w))
		default:
			vals := map[string]constVal{}
			for _, cd := range u.File.Consts {
				if v, ok, _ := evalConstExpr(cd.Init, vals, cd.Iota, true); ok {
					vals[cd.Name] = v
				}
			}
			if got := constText(vals["r"]); got != w.value {
				says = append(says, b.bad("constant", "%s: want %s, got %s", b.call(i), w, got))
				continue
			}
			says = append(says, saysYes)
		}
	}
	return merge(says)
}

func constText(v constVal) string {
	switch v.kind {
	case ckInt:
		return v.num.String()
	case ckBool:
		return strconv.FormatBool(v.bval)
	}
	return fmt.Sprintf("a constant of kind %d", v.kind)
}

func (w ruleWant) falseClaim() string { return "ensures result != " + w.value }
func (w ruleWant) trueClaim() string  { return "ensures result == " + w.value }

func (b *ruleBench) prover() string {
	var says []string
	for i, w := range b.r.wants {
		claim := b.r.id("claim", i)
		only := func(k int) string {
			if k == i {
				return claim
			}
			return ""
		}
		ask := func(clause string) (proven bool, d *Diagnostic) {
			src := b.r.code + b.r.withCopies(only, func(int) string { return clause }) + ruleMain
			_, obs, d, _ := b.prove("claim", src)
			for _, o := range obs {
				proven = proven || o.Fn == claim && o.Kind == "ensures" && o.Status == "proven" && "ensures "+o.Claim == clause
			}
			return proven && d == nil, d
		}
		if w.stops {
			if _, d := ask("nopanic"); d == nil {
				says = append(says, b.bad("prover", "%s stops (%s), but `nopanic` is accepted", b.call(i), w))
			} else {
				says = append(says, saysYes)
			}
			continue
		}
		if b.skip[i] {
			says = append(says, saysNothing)
			continue
		}
		if ok, _ := ask(w.falseClaim()); ok {
			says = append(says, b.bad("prover", "%s is %s, but %s is proven", b.call(i), w, w.falseClaim()))
			continue
		}
		ok, d := ask(w.trueClaim())
		switch {
		case ok:
			says = append(says, saysYes)
		case d != nil:
			says = append(says, b.bad("prover", "%s is %s, but the promise is refused: %s %s", b.call(i), w, d.ErrorCode, d.Message))
		default:
			b.note("prover", "does not prove %s is %s", b.call(i), w)
			says = append(says, saysNothing)
		}
	}
	return merge(says)
}

// claims returns a true and a false promise for each want that has a value, and the plain function
// for each that stops. A second prover must accept neither of the last two.
func (r *langRule) claims() string {
	truth := r.withCopies(func(i int) string { return r.id("truth", i) }, func(i int) string {
		if r.wants[i].stops {
			return "ensures true"
		}
		return r.wants[i].trueClaim()
	})
	lies := r.withCopies(func(i int) string {
		if r.wants[i].stops {
			return ""
		}
		return r.id("lie", i)
	}, func(i int) string { return r.wants[i].falseClaim() })
	return r.code + truth + lies
}

// judge turns what a second prover accepted into an answer.
func (b *ruleBench) judge(tool string, accepts func(fn string) (yes, covered bool)) string {
	var says []string
	for i, w := range b.r.wants {
		yes, covered := accepts(b.r.id("truth", i))
		switch {
		case !covered:
			says = append(says, saysRefused)
		case w.stops && yes:
			says = append(says, b.bad(tool, "%s stops (%s), but it is verified", b.call(i), w))
		case w.stops:
			says = append(says, saysYes)
		default:
			if wrong, _ := accepts(b.r.id("lie", i)); wrong {
				says = append(says, b.bad(tool, "%s is %s, but %s is verified", b.call(i), w, w.falseClaim()))
			} else if yes {
				says = append(says, saysYes)
			} else {
				b.note(tool, "does not prove %s is %s", b.call(i), w)
				says = append(says, saysNothing)
			}
		}
	}
	return merge(says)
}

func (b *ruleBench) smt(f *File, z3 string) string {
	dir := filepath.Join(b.dir, "smt")
	if _, err := exportSMT2Dir(f, dir); err != nil { // what it cannot say is left out
		b.note("smt", "%v", err)
	}
	return b.judge("smt", func(fn string) (bool, bool) {
		p := filepath.Join(dir, fn+".smt2")
		if _, err := os.Stat(p); err != nil {
			return false, false
		}
		out, _ := exec.Command(z3, "-T:20", p).CombinedOutput()
		if strings.Contains(string(out), "error") {
			b.bad("smt", "%s: %s", fn, out)
		}
		return strings.TrimSpace(string(out)) == "unsat", true
	})
}

var (
	leanErrRe = regexp.MustCompile(`(?m)^[^\n]*?\.lean:(\d+):\d+: error`)
	leanTopRe = regexp.MustCompile(`^(?:private )?(?:theorem|def|noncomputable def) (\w+)`)
)

func (b *ruleBench) askLean(f *File, lean string) string {
	path := filepath.Join(b.dir, "Claims.lean")
	if sum, err := exportLeanFileWithOptions(f, path, true); sum == nil {
		return b.bad("lean", "%v", err)
	}
	raw, _ := os.ReadFile(path)
	lines := strings.Split(string(raw), "\n")
	top, stated := make([]string, len(lines)+1), map[string]bool{}
	for i, l := range lines {
		top[i+1] = top[i]
		if m := leanTopRe.FindStringSubmatch(l); m != nil {
			top[i+1] = m[1]
			for _, fn := range f.Funcs {
				if m[1] == fn.Name || strings.HasPrefix(m[1], fn.Name+"_") {
					top[i+1] = fn.Name
				}
			}
			stated[top[i+1]] = stated[top[i+1]] || strings.Contains(l, "theorem")
		}
	}
	failed := map[string]bool{}
	if len(stated) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		out, _ := exec.CommandContext(ctx, lean, path).CombinedOutput()
		if ctx.Err() != nil {
			return saysNothing
		}
		for _, m := range leanErrRe.FindAllStringSubmatch(string(out), -1) {
			n, _ := strconv.Atoi(m[1])
			failed[top[n]] = true
		}
	}
	stop := map[string]string{}
	for i, w := range b.r.wants {
		stop[b.r.id("truth", i)] = w.stop
	}
	return b.judge("lean", func(fn string) (bool, bool) {
		yes := !failed[fn]
		return yes, stated[fn] && (!yes || leanModelsStop(stop[fn]))
	})
}

// whole judges a rule about a whole program: it is refused, or prints something.
func (b *ruleBench) whole() string {
	u, _, d, stage := b.prove("whole", b.r.code)
	if b.r.refused != "" {
		switch {
		case d == nil:
			return b.bad("run", "accepted, want %s", b.r.refused)
		case d.ErrorCode != b.r.refused || !strings.Contains(d.Message, b.r.message):
			return b.bad("run", "want %s %q, got %s %q", b.r.refused, b.r.message, d.ErrorCode, d.Message)
		}
		return saysYes
	}
	if b.r.prints == nil {
		return b.bad("run", "the rule wants nothing")
	}
	if d != nil {
		return b.bad("run", "refused (%s): %s %s (line %d)", stage, d.ErrorCode, d.Message, d.Span.Line)
	}
	for _, removed := range []bool{false, true} {
		undo := func() {}
		if !removed {
			undo = keepAllChecks(u.File)
		}
		bin := filepath.Join(b.dir, fmt.Sprintf("whole%v", removed))
		err := buildNative(u.File, bin, nil)
		if undo(); err != nil {
			return b.bad("run", "%v", err)
		}
		run := func() ([]byte, error) {
			cmd := exec.Command(bin)
			cmd.Dir = b.dir
			return cmd.CombinedOutput()
		}
		out, err := run()
		// Linux refuses a file that a process another rule just started still holds open.
		for i := 0; i < 50 && err != nil && strings.Contains(err.Error(), "text file busy"); i++ {
			time.Sleep(20 * time.Millisecond)
			out, err = run()
		}
		if !strings.HasPrefix(string(out), *b.r.prints) {
			return b.bad("run", "checks removed: %v: want %q, got %q (%v)", removed, *b.r.prints, out, err)
		}
	}
	return saysYes
}

// ruleHall runs the tools that take long on programs that hold many rules.
type ruleHall struct {
	t   interface{ Errorf(string, ...any) }
	dir string
	all []*ruleBench
	// slow, if set, takes a rule on which Viper reached its time limit. Else that is a failure.
	slow func(*ruleBench)
	// learn: what the program with all checks says about struct rules is right.
	learn   bool
	learned int
}

func (h *ruleHall) accepted() (out []*ruleBench) {
	for _, b := range h.all {
		if b.ok {
			out = append(out, b)
		}
	}
	return out
}

// runAll runs the rules with all checks, with the proven ones removed, and with the inputs known too.
func (h *ruleHall) runAll(cc string) {
	rules := h.accepted()
	build := func(name string, removed bool, program func(*ruleBench) string) {
		src, pick, n := ruleHeadLine, "func run_case(i i64) i64 {\n", 0
		for _, b := range rules {
			src += program(b)
			pick += fmt.Sprintf("    if i < %d { return case%s(i - %d) }\n", n+len(b.r.wants), strings.TrimPrefix(b.r.fn, "f"), n)
			n += len(b.r.wants)
		}
		u, _, d, stage := proveSource(filepath.Join(h.dir, name+".ao"), src+pick+"    return 0\n}\nfunc main() i64 { return run_case(args_len()) }\n")
		if d != nil {
			h.t.Errorf("%s: %s: %s %s (line %d)", name, stage, d.ErrorCode, d.Message, d.Span.Line)
			return
		}
		if !removed {
			keepAllChecks(u.File)
		}
		csrc, err := genC(u.File)
		if err != nil {
			h.t.Errorf("%s: %v", name, err)
			return
		}
		bin, err := buildFuzzC(cc, h.dir, name, csrc)
		if err != nil {
			h.t.Errorf("%s: %v", name, err)
			return
		}
		n = 0
		for _, b := range rules {
			out := runFuzzBin(bin, n, n+len(b.r.wants), time.Minute)
			for i, w := range b.r.wants {
				got := "no result"
				if i < len(out) {
					_, got, _ = strings.Cut(out[i], ":")
				}
				if b.r.rings { // it frees less than it takes, as SPEC §5.1 says
					got, _, _ = strings.Cut(got, " LEAK ")
				}
				if h.learn && !removed && strings.HasPrefix(got, "TRAP struct invariant") {
					b.r.wants[i] = ruleWant{args: w.args, stops: true} // SPEC §3.5: if two parts stop, either may be named
					h.learned++
					continue
				}
				if !w.matches(got) && !(name == "known" && b.skip[i]) {
					b.bad("run", "%s: %s: want %s, got %s", name, b.call(i), w, got)
				}
			}
			n += len(b.r.wants)
		}
	}
	plain := func(b *ruleBench) string { return b.r.plainProgram() }
	if h.learn {
		build("all", false, plain)
		build("removed", true, plain)
		for _, b := range rules {
			b.says["run"] = saysYes
		}
		return
	}
	sideBySide(3, func(i int) {
		switch i {
		case 0:
			build("all", false, plain)
		case 1:
			build("removed", true, plain)
		case 2:
			build("known", true, (*ruleBench).knownProgram)
		}
	})
	for _, b := range rules {
		b.says["run"] = saysYes
	}
}

// askGno translates each rule to Gno and runs them all as one Go program, or singly if that fails.
func (h *ruleHall) askGno() {
	text := map[*ruleBench]string{}
	var rules []*ruleBench
	for _, b := range h.accepted() {
		f, d := b.check("gno", b.r.code+strings.Replace(ruleMain, "main", "prog"+b.r.fn, 1))
		if d != nil {
			f, d = b.check("gno", b.r.code+ruleMain)
		}
		if d != nil {
			b.says["gno"] = b.bad("gno", "%s %s", d.ErrorCode, d.Message)
			continue
		}
		src, err := emitGnoWithOptions(f, GnoEmitOptions{})
		if err != nil {
			b.note("gno", "%v", err)
			b.says["gno"] = saysRefused
			continue
		}
		text[b] = src
		rules = append(rules, b)
	}
	// Each rule is a package, because every translation brings its own helpers.
	write := func(dir string, some []*ruleBench) {
		main, calls := "package main\n\nimport (\n", ""
		for _, b := range some {
			pkg := "r" + strings.TrimPrefix(b.r.fn, "f")
			body := ""
			for _, w := range b.r.wants {
				body += fmt.Sprintf("\ttry(func() { fmt.Print(%s(%s)) })\n", b.r.fn, strings.Join(w.args, ", "))
			}
			h := strings.Replace(fmt.Sprintf(gnoRulesHarness, body), "func main()", "func Run()", 1)
			_ = os.MkdirAll(filepath.Join(dir, pkg), 0o755)
			for name, s := range map[string]string{"u.go": text[b], "h.go": h} {
				s = strings.Replace(s, "package main", "package "+pkg, 1)
				_ = os.WriteFile(filepath.Join(dir, pkg, name), []byte(s), 0o644)
			}
			main += fmt.Sprintf("\t%q\n", "rules/"+pkg)
			calls += fmt.Sprintf("\tprintln(%q)\n\t%s.Run()\n", pkg, pkg)
		}
		_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module rules\n\ngo 1.21\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte(main+")\n\nfunc main() {\n"+calls+"}\n"), 0o644)
	}
	run := func(dir string) (string, error) {
		cmd := exec.Command("go", "run", ".")
		cmd.Dir = dir
		out, err := cmd.Output()
		if x, ok := err.(*exec.ExitError); ok {
			err = fmt.Errorf("%v\n%.1500s", err, x.Stderr)
		}
		return string(out), err
	}
	// A translation that Go refuses must not stop the others.
	dir := filepath.Join(h.dir, "gno")
	write(dir, rules)
	cmd := exec.Command("go", "build", "./...")
	cmd.Dir = dir
	raw, _ := cmd.CombinedOutput()
	var good []*ruleBench
	for _, b := range rules {
		pkg := "r" + strings.TrimPrefix(b.r.fn, "f")
		if m := regexp.MustCompile(`(?m)^` + pkg + `/u\.go:.*$`).FindString(string(raw)); m != "" {
			b.says["gno"] = b.bad("gno", "Go refuses the output: %s", m)
			continue
		}
		good = append(good, b)
	}
	dir = filepath.Join(h.dir, "gno_good")
	write(dir, good)
	out, err := run(dir)
	if err != nil {
		h.t.Errorf("gno: %v", err)
		return
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	n := 0
	for _, b := range good {
		b.says["gno"] = saysYes
		for i, w := range b.r.wants {
			if n >= len(lines) {
				h.t.Errorf("gno: the program ended early")
				return
			}
			got, stop, _ := strings.Cut(lines[n], " => ")
			n++
			if b.r.gnoHolds && w.stops && strings.Contains(w.stop, "exclusivity") {
				continue
			}
			same := !w.stops && got == w.value && stop == "<nil>" || w.stops && stop != "<nil>" && strings.Contains(stop, w.stop)
			if !same {
				b.says["gno"] = b.bad("gno", "%s: want %s, got %s => %s", b.call(i), w, got, stop)
			}
		}
	}
}

var claimRe = regexp.MustCompile(`^(truth|lie)_\d+_\d+$`)

// askViper puts the claims of many rules into one Viper program, as each call takes seconds.
func (h *ruleHall) askViper() {
	const most = 44 // runViperVerify splits larger programs, and stops at the first part that fails
	cfg := defaultViperConfig()
	cfg.Enabled = true
	var batches [][]*ruleBench
	size := most
	for _, b := range h.accepted() {
		f, d := b.check("viper", b.r.claims()+ruleMain)
		if d != nil {
			b.says["viper"] = b.bad("viper", "%s %s (line %d)", d.ErrorCode, d.Message, d.Span.Line)
			continue
		}
		em, err := emitViperWithSourceMap(f, ViperEmitOptions{ForVerify: true, CheckOverflow: true, AutoFold: cfg.AutoFold})
		if err != nil || len(em.SkippedFns) > 0 {
			if err == nil {
				err = fmt.Errorf("%s: %s", em.SkippedFns[0].Func, em.SkippedFns[0].Reason)
			}
			b.note("viper", "%v", err)
			b.says["viper"] = saysRefused
			continue
		}
		n := len(f.Funcs) // a generic function counts once for each type
		if n > most {
			b.says["viper"] = saysRefused
			continue
		}
		if size+n > most {
			batches, size = append(batches, nil), 0
		}
		batches[len(batches)-1] = append(batches[len(batches)-1], b)
		size += n
	}
	var late []*ruleBench // in a batch that ran out of time
	var mu sync.Mutex
	judge := func(batch []*ruleBench) {
		src := ""
		for _, b := range batch {
			src += b.r.claims()
		}
		f, d := batch[0].check("batch", src+ruleMain)
		if d != nil {
			h.t.Errorf("viper: %s %s", d.ErrorCode, d.Message)
			return
		}
		_, info, _, d := runViperVerify(f, cfg)
		if h.slow != nil && viperRanOutOfTime(info, d) {
			if len(batch) == 1 {
				h.slow(batch[0])
				return
			}
			mu.Lock()
			late = append(late, batch...)
			mu.Unlock()
			return
		}
		if d != nil && (d.ErrorCode != "E311_VIPER_FAILED" || info == nil || len(info.Diagnostics) == 0) {
			names := ""
			for _, b := range batch {
				names += " " + b.r.name
			}
			h.t.Errorf("viper: %s %.600s (rules:%s)", d.ErrorCode, d.Message, names)
			return
		}
		failed := map[string]bool{}
		if d != nil {
			for _, x := range info.Diagnostics {
				at, line := "", 0
				for _, fn := range f.Funcs {
					if fn.File == x.File && fn.Span.Line <= x.Line && fn.Span.Line > line { // the prelude has lines too
						at, line = fn.Name, fn.Span.Line
					}
				}
				if at == "" { // a crash or out-of-memory error belongs to no function: judge nothing
					h.t.Errorf("viper: error at no function: %.300s", x.Message)
					return
				}
				failed[at] = true
			}
		}
		for _, b := range batch {
			helper := false // a function that is not one of the claims, and fails
			for _, fn := range f.Funcs {
				own := strings.HasSuffix(fn.Name, strings.TrimPrefix(b.r.fn, "f")) && !claimRe.MatchString(fn.Name)
				helper = helper || own && fn.Name != b.r.fn && failed[fn.Name]
			}
			stop := map[string]string{} // a verified stop that Viper says it leaves out is not covered
			for i, w := range b.r.wants {
				stop[b.r.id("truth", i)] = w.stop
			}
			b.says["viper"] = b.judge("viper", func(fn string) (bool, bool) {
				yes := !failed[fn] && !helper
				return yes, !yes || viperModelsStop(stop[fn])
			})
		}
	}
	sideBySide(len(batches), func(k int) { judge(batches[k]) })
	sideBySide(len(late), func(i int) { judge(late[i : i+1]) })
}

// viperRanOutOfTime tells "no answer in time" from an answer: Viper then lists no error at all.
func viperRanOutOfTime(info *ViperInfo, d *Diagnostic) bool {
	return d != nil && info != nil && len(info.Diagnostics) == 0 && strings.Contains(d.Message, " timed out after ")
}

// TestRuleTable asks every tool about every rule. AION_RULES_ONLY picks rules by file and name.
func TestRuleTable(t *testing.T) {
	rules := readRules(t)
	if only := os.Getenv("AION_RULES_ONLY"); only != "" {
		var some []langRule
		for _, r := range rules {
			if regexp.MustCompile(only).MatchString(r.at + " " + r.name) {
				some = append(some, r)
			}
		}
		rules = some
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	z3 := findZ3Binary()
	lean, _ := findLeanBinary("")
	h := &ruleHall{t: t, dir: t.TempDir(), all: make([]*ruleBench, len(rules))}
	clock := time.Now()
	took := func(what string) {
		t.Logf("%s: %.1f s", what, time.Since(clock).Seconds())
		clock = time.Now()
	}
	sideBySide(len(rules), func(i int) {
		r := &rules[i]
		b := &ruleBench{r: r, says: map[string]string{}, dir: filepath.Join(h.dir, r.name)}
		h.all[i] = b
		if err := os.MkdirAll(b.dir, 0o755); err != nil {
			b.bad("run", "%v", err)
			return
		}
		if len(r.wants) == 0 {
			b.says["run"] = b.whole()
			return
		}
		if b.accept(); b.ok {
			b.says["constant"], b.says["prover"] = b.constant(), b.prover()
		}
	})
	took("built-in prover")
	h.runAll(cc)
	took("run")
	h.askGno()
	took("gno")
	sideBySide(len(h.all), func(i int) {
		b := h.all[i]
		if !b.ok {
			return
		}
		f, d := b.check("claims", b.r.claims()+ruleMain)
		if d != nil {
			b.bad("run", "claims: %s %s (line %d)", d.ErrorCode, d.Message, d.Span.Line)
			return
		}
		if z3 != "" {
			b.says["smt"] = b.smt(f, z3)
		}
		if lean != "" && !testing.Short() {
			b.says["lean"] = b.askLean(f, lean)
		}
	})
	took("smt and lean")
	if noLiveSilicon() == "" && !testing.Short() {
		h.askViper()
		took("viper")
	}
	count := map[string]map[string]int{}
	for _, b := range h.all {
		differs := map[string]bool{}
		for _, w := range b.wrong {
			if b.r.known[w[0]] == "" {
				t.Errorf("%s %s: %s: %s", b.r.at, b.r.name, w[0], w[1])
			}
			b.says[w[0]], differs[w[0]] = saysWrong, true
		}
		for tool, why := range b.r.known {
			if b.says[tool] != "" && !differs[tool] {
				t.Errorf("%s %s: %s no longer differs; remove the line %q", b.r.at, b.r.name, tool, why)
			}
		}
		row := ""
		for _, tool := range ruleTools {
			row += fmt.Sprintf(" %s=%s", tool, b.says[tool])
			if count[tool] == nil {
				count[tool] = map[string]int{}
			}
			count[tool][b.says[tool]]++
		}
		t.Logf("%-28s%s", b.r.name, row)
		for _, n := range b.notes {
			t.Logf("      %.300s", n)
		}
	}
	for _, tool := range ruleTools {
		t.Logf("%s: %v", tool, count[tool])
	}
	if os.Getenv("AION_RULES_WRITE") != "" && !t.Failed() {
		if z3 == "" || lean == "" || noLiveSilicon() != "" || len(h.all) < len(readRules(t)) {
			t.Fatal("the document needs every rule and every tool: Z3, Lean and Viper, without -short")
		}
		if err := os.WriteFile(ruleTableFile, []byte(ruleTableText(h.all)), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	compareRuleTable(t, h.all)
}

const ruleTableFile = "../docs/RULE_TABLE.md"

const ruleTableHead = `# Rule table

Generated by %sAION_RULES_WRITE=1 go test -C src -run 'TestRuleTable$'%s; do not edit.
One row for each small program of [%seval/rules/%s](../eval/rules/README.md), one column for each tool.

- **yes**: agrees with the rule; a prover proves the right result and refuses a false one.
- **part**: so for some of the inputs.
- **silent**: proves neither the right result nor a false one.
- **refused**: says that it does not cover this.
- **differs**: gives another answer; the reason is below the table.
- **-**: not asked: the rule is about what the checker refuses, or no constant can express it.

`

// ruleTableText is the table as a document.
func ruleTableText(all []*ruleBench) string {
	out := strings.NewReplacer("%s", "`").Replace(ruleTableHead)
	file, notes := "", ""
	row := func(cells []string) { out += "| " + strings.Join(cells, " | ") + " |\n" }
	for _, b := range all {
		f, _, _ := strings.Cut(b.r.at, ":")
		if f != file {
			out += notes + "\n## §" + strings.TrimPrefix(strings.TrimSuffix(f, ".rules"), "s0") + "\n\n"
			row(append([]string{"rule"}, ruleTools...))
			row(append([]string{":---"}, strings.Split(strings.Repeat("--- ", len(ruleTools)-1)+"---", " ")...))
			file, notes = f, "\n"
		}
		cells := []string{b.r.name}
		for _, tool := range ruleTools {
			say := b.says[tool]
			switch {
			case say == saysNoTool:
				say = "-"
			case say == saysWrong:
				say = "differs"
				notes += fmt.Sprintf("- %s, %s: %s\n", b.r.name, tool, b.r.known[tool])
			}
			cells = append(cells, say)
		}
		row(cells)
	}
	return out + strings.TrimSuffix(notes, "\n") + "\n"
}

// compareRuleTable fails when a tool knows less than the document says. Z3, Lean and Viper
// may run out of time on a slow machine, so their columns are only logged.
func compareRuleTable(t *testing.T, all []*ruleBench) {
	raw, err := os.ReadFile(ruleTableFile)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string][]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if cells := strings.Split(strings.Trim(line, "| "), " | "); len(cells) == len(ruleTools)+1 {
			old[cells[0]] = cells[1:]
		}
	}
	solid := map[string]bool{"run": true, "constant": true, "gno": true, "prover": findZ3Binary() != ""}
	rank := map[string]int{saysRefused: 1, saysNothing: 1, saysPart: 2, saysYes: 3}
	for _, b := range all {
		was := old[b.r.name]
		if was == nil {
			t.Errorf("%s: no row in docs/RULE_TABLE.md; run the test with AION_RULES_WRITE=1", b.r.name)
			continue
		}
		for i, tool := range ruleTools {
			now := b.says[tool]
			if rank[now] == 0 || rank[now] >= rank[was[i]] {
				continue
			}
			if msg := fmt.Sprintf("%s: %s said %q, now %q", b.r.name, tool, was[i], now); solid[tool] {
				t.Error(msg)
			} else {
				t.Log(msg)
			}
		}
	}
}
