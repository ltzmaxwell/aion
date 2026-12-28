package main

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Random programs built from the patterns the prover once got wrong. Each runs twice, with and
// without removed checks: both runs must agree, and no contract called "proven" may fail.

const fuzzInputs = 10

// aliasGen writes one function `c<id>` plus the helpers it needs.
type aliasGen struct {
	r      *rand.Rand
	id     int
	sb     strings.Builder
	scopes [][]fuzzVar
	n      int
	depth  int
	inLoop bool
	used   map[string]bool // pattern names, for reporting
	only   string          // when set, no other pattern is generated
}

// favor returns a number below n, or often one of the choices when only this pattern is wanted.
func (g *aliasGen) favor(n int, choices map[string][]int) int {
	if c := choices[g.only]; len(c) > 0 && g.r.Intn(2) == 0 {
		return c[g.r.Intn(len(c))]
	}
	return g.r.Intn(n)
}

var favoredStmts = map[string][]int{
	"storeorder": {18}, "shadow": {2, 3, 8}, "float": {14}, "selfassign": {6}, "refalias": {4, 5, 8},
	"byvalue": {17}, "closure": {15}, "sibling": {0, 21}, "pack": {19}, "jump": {10}, "push": {10, 13},
	"shortcircuit": {8}, "interface": {16}, "contractarith": {10}, "old": {0},
}

// on reports whether a pattern may be generated, and notes its use.
func (g *aliasGen) on(pattern string) bool {
	if g.only != "" && g.only != pattern {
		return false
	}
	g.used[pattern] = true
	return true
}

type fuzzVar struct{ name, kind string }

func (g *aliasGen) line(f string, a ...any) {
	g.sb.WriteString(strings.Repeat("    ", g.depth+1))
	fmt.Fprintf(&g.sb, f, a...)
	g.sb.WriteByte('\n')
}

func (g *aliasGen) add(name, kind string) {
	top := len(g.scopes) - 1
	g.scopes[top] = append(g.scopes[top], fuzzVar{name, kind})
}

// pick returns a visible variable of the kind, resolving shadowed names to their latest meaning.
func (g *aliasGen) pick(kind string) string {
	seen := map[string]bool{}
	var out []string
	for i := len(g.scopes) - 1; i >= 0; i-- {
		for j := len(g.scopes[i]) - 1; j >= 0; j-- {
			v := g.scopes[i][j]
			if !seen[v.name] {
				seen[v.name] = true
				if v.kind == kind {
					out = append(out, v.name)
				}
			}
		}
	}
	if len(out) == 0 {
		return ""
	}
	return out[g.r.Intn(len(out))]
}

func (g *aliasGen) fresh(p string) string { g.n++; return fmt.Sprintf("%s%d", p, g.n) }

func (g *aliasGen) konst() string {
	if g.r.Intn(30) == 0 {
		return []string{"9223372036854775807", "(0 - 9223372036854775807 - 1)"}[g.r.Intn(2)]
	}
	return []string{"0", "1", "2", "3", "5", "0 - 1", "4"}[g.r.Intn(7)]
}

// atom is an integer expression without side effects.
func (g *aliasGen) atom() string {
	switch g.r.Intn(9) {
	case 0, 1:
		return g.konst()
	case 2:
		return []string{"a", "b"}[g.r.Intn(2)]
	case 3:
		return g.pick("P") + []string{".x", ".y"}[g.r.Intn(2)]
	case 4, 5:
		return g.pick("R") + ".x"
	case 6:
		return "len(" + g.pick("S") + ")"
	}
	return g.pick("I")
}

func (g *aliasGen) expr() string {
	switch g.favor(8, map[string][]int{"sibling": {2, 3}, "old": {4}}) {
	case 0:
		return g.atom() + " + " + g.konst()
	case 1:
		return g.atom() + " - " + g.atom()
	case 2:
		v := g.pick("I")
		if !g.on("sibling") {
			return v
		}
		return fmt.Sprintf("%s + bump%d(mut %s)", v, g.id, v)
	case 3:
		v := g.pick("I")
		if !g.on("sibling") {
			return v
		}
		return fmt.Sprintf("two%d(%s, bump%d(mut %s))", g.id, v, g.id, v)
	case 4:
		if !g.on("old") {
			break
		}
		return fmt.Sprintf("id%d(%s)", g.id, g.konst())
	}
	return g.atom()
}

func (g *aliasGen) cond() string {
	v := g.pick("I")
	base := []string{
		fmt.Sprintf("%s %s %s", g.atom(), []string{"<", ">", "==", "!=", ">=", "<="}[g.r.Intn(6)], g.konst()),
		"c", "!c",
		fmt.Sprintf("a > %s", g.konst()),
	}[g.r.Intn(4)]
	k := g.favor(7, map[string][]int{"shortcircuit": {0, 1, 2, 3}})
	if k <= 3 && !g.on("shortcircuit") {
		return base
	}
	switch k {
	case 0:
		return fmt.Sprintf("%s && grow%d(mut %s)", base, g.id, v)
	case 1:
		return fmt.Sprintf("%s || grow%d(mut %s)", base, g.id, v)
	case 2:
		return fmt.Sprintf("%s >= 1 && need%d(%s) > 3", v, g.id, v)
	case 3:
		return fmt.Sprintf("%s || 10 / %s > 2", base, v)
	case 4:
		return base + " || " + g.atom() + " < " + g.konst()
	}
	return base
}

func (g *aliasGen) block(n int) {
	g.scopes = append(g.scopes, nil)
	g.depth++
	for i := 0; i < n; i++ {
		g.stmt()
	}
	g.depth--
	g.scopes = g.scopes[:len(g.scopes)-1]
}

// observe uses a value in a way that needs a run-time check.
func (g *aliasGen) observe() {
	switch g.r.Intn(5) {
	case 0, 1:
		g.line("acc = acc + 10 / (%s)", g.atom())
	case 2:
		v := g.pick("I")
		g.line("if %s < 3 { acc = acc + %s[%s] }", v, g.pick("S"), v)
	case 3:
		g.line("acc = acc + %s.xs[%d]", g.pick("R"), g.r.Intn(3))
	case 4:
		v := g.pick("I")
		if !g.on("sibling") {
			break
		}
		g.line("acc = (acc + two%d(%s[%s], len(mk%d(mut %s)))) %% 1000", g.id, g.pick("S"), v, g.id, v)
	}
}

func (g *aliasGen) stmt() {
	k := g.favor(24, favoredStmts)
	if g.depth > 3 && k >= 8 && k <= 12 {
		k = 0
	}
	switch k {
	case 0, 1:
		g.line("%s = %s", g.pick("I"), g.expr())
	case 2:
		if g.depth > 0 && g.on("shadow") {
			v := g.pick("I")
			if g.r.Intn(2) == 0 {
				g.line("%s = %s", v, g.konst())
			}
			g.line("var %s i64 = %s", v, g.konst())
			g.add(v, "I")
		} else {
			v := g.fresh("v")
			g.line("var %s i64 = %s", v, g.atom())
			g.add(v, "I")
		}
	case 3:
		if g.depth > 0 && g.on("shadow") {
			v := g.pick("I")
			g.line("acc = acc %% 1000 + %s %% 7", v)
			g.line("var %s u8 = %d", v, g.r.Intn(4))
			g.line("%s = %s + 1", v, v)
			g.add(v, "U")
		}
	case 4:
		if !g.on("refalias") {
			break
		}
		q := g.fresh("q")
		g.line("var %s = %s", q, g.pick("R"))
		g.add(q, "R")
		g.line("%s.x = %s", q, g.atom())
	case 5:
		if !g.on("refalias") {
			break
		}
		g.line("%s.x = %s", g.pick("R"), g.expr())
		if g.r.Intn(3) == 0 {
			g.line("%s.xs = make([]i64, %d)", g.pick("R"), g.r.Intn(4))
		}
	case 6:
		if !g.on("selfassign") {
			break
		}
		p := g.pick("P")
		if g.r.Intn(2) == 0 {
			g.line("%s = P{x: %s, y: %s.x}", p, g.atom(), p)
		} else {
			g.line("%s = P{x: %s.y, y: %s.x}", p, p, p)
		}
	case 7:
		g.line("%s.%s = %s", g.pick("P"), []string{"x", "y"}[g.r.Intn(2)], g.expr())
	case 8, 9:
		g.line("if %s {", g.cond())
		g.block(1 + g.r.Intn(3))
		if g.r.Intn(2) == 0 {
			g.line("} else {")
			g.block(1 + g.r.Intn(2))
		}
		g.line("}")
	case 10, 11:
		g.loop()
	case 12:
		g.line("switch %s {", g.atom())
		for i := 0; i < 1+g.r.Intn(2); i++ {
			g.line("case %d:", i)
			g.block(1 + g.r.Intn(2))
			if g.r.Intn(4) == 0 {
				g.line("    break")
			}
		}
		if g.r.Intn(2) == 0 {
			g.line("default:")
			g.block(1)
		}
		g.line("}")
	case 13:
		if !g.on("push") {
			break
		}
		g.line("push(%s%s, %s)", []string{"", "mut "}[g.r.Intn(2)], g.pick("S"), g.konst())
	case 14:
		if !g.on("float") {
			break
		}
		f := g.pick("F")
		switch g.r.Intn(4) {
		case 0:
			g.line("if %s > 0 && %s < 2 { acc = acc + 10 / i64(%s) }", f, f, f)
		case 1:
			g.line("e = %s + 0.25", f)
		case 2:
			g.line("if %s > 0 { if %s < 1 { %s = %s } }", f, f, g.pick("I"), g.konst())
		case 3:
			g.line("if !(%s > 1) { if !(%s <= 1) { %s = %s } }", f, f, g.pick("I"), g.konst())
		}
	case 15:
		if !g.on("closure") {
			break
		}
		fn := g.fresh("g")
		if g.r.Intn(2) == 0 {
			g.line("%s := func() i64 { %s = %s", fn, g.pick("I"), g.konst())
		} else {
			q := g.fresh("q")
			g.line("%s := func() i64 { var %s = %s", fn, q, g.pick("R"))
			g.line("    %s.x = %s", q, g.konst())
		}
		g.line("    return 0 }")
		g.line("_ = %s()", fn)
	case 16:
		if !g.on("interface") {
			break
		}
		z := g.fresh("z")
		g.line("var %s Z = %s", z, g.pick("R"))
		g.line("_ = %s.zero()", z)
	case 17:
		if !g.on("byvalue") {
			break
		}
		if g.r.Intn(2) == 0 {
			g.line("zap%d(%s)", g.id, g.pick("R"))
		} else {
			g.line("zaph%d(H{r: %s})", g.id, g.pick("R"))
		}
	case 18:
		if !g.on("storeorder") {
			break
		}
		s := g.pick("S")
		g.line("%s[%d] = cut%d(mut %s)", s, g.r.Intn(3), g.id, s)
	case 19:
		if !g.on("pack") {
			break
		}
		v := g.pick("I")
		g.line("%s = P{x: %s, y: bump%d(mut %s)}", g.pick("P"), v, g.id, v)
	case 20:
		if g.inLoop || g.depth == 0 {
			break
		}
		g.line("if %s { return %s }", g.cond(), g.atom())
	default:
		g.observe()
	}
}

func (g *aliasGen) loop() {
	k := g.fresh("k")
	v := g.pick("I")
	g.line("var %s i64 = 0", k)
	g.add(k, "K")
	g.line("for %s < %d", k, 2+g.r.Intn(3))
	g.depth++
	if g.r.Intn(2) == 0 {
		g.line("invariant %s >= 0", k)
	}
	if g.r.Intn(2) == 0 {
		g.line("invariant %s >= %s", v, []string{"0", "1", "0 - 1"}[g.r.Intn(3)])
	}
	if g.r.Intn(6) == 0 && g.on("contractarith") {
		g.line("invariant %s + b >= b", k)
	}
	g.depth--
	g.line("{")
	saved := g.inLoop
	g.inLoop = true
	g.line("    %s = %s + 1", k, k)
	if g.r.Intn(2) == 0 && g.on("jump") {
		jump := []string{"break", "continue"}[g.r.Intn(2)]
		g.line("    if a > %s || b < %s { %s = %s", g.konst(), g.konst(), v, g.konst())
		g.line("        %s }", jump)
	}
	g.block(1 + g.r.Intn(3))
	g.inLoop = saved
	g.line("}")
}

const fuzzPreamble = `package main

type P struct { x i64
 y i64 }
type N struct { x i64
 xs []i64 }
type H struct { r Ref[N] }
type Z interface { zero() i64 }
func (n mut N) zero() i64 {
    n.x = 0
    return 0
}
`

func genFuzzCase(seed int64, id int, only string) (string, map[string]bool) {
	g := &aliasGen{r: rand.New(rand.NewSource(seed)), id: id, used: map[string]bool{}, only: only}
	fmt.Fprintf(&g.sb, `func bump%[1]d(mut x i64) i64
    requires x < 1000000
    ensures x == old(x) + 1 && result == x
{ x = x + 1
  return x }
func grow%[1]d(mut x i64) bool
    requires x < 1000000
    ensures x == old(x) + 1
{ x = x + 1
  return x > 2 }
func two%[1]d(a i64, b i64) i64
    ensures result == a
{ return a }
func id%[1]d(a i64) i64
    ensures result == old(a)
{ return a }
func need%[1]d(n i64) i64
    requires n >= 1
    ensures result >= 1
{ return n }
func mk%[1]d(mut i i64) []i64 {
    i = 70000
    return make([]i64, 2) }
func cut%[1]d(mut xs []i64) i64 {
    xs = make([]i64, 1)
    return 9 }
func zap%[1]d(r Ref[N]) {
    var q = r
    q.x = 0
    q.xs = make([]i64, 1) }
func zaph%[1]d(h H) {
    var q = h.r
    q.x = 0 }
func c%[1]d(a i64, b i64, c bool, f f64) i64
`, id)
	for _, i := range g.r.Perm(len(fuzzClauses))[:8] {
		fmt.Fprintf(&g.sb, "    ensures %s\n", fuzzClauses[i])
	}
	g.sb.WriteString("{\n")
	g.scopes = [][]fuzzVar{nil}
	ret := []string{"v", "w", "r1.x", "p1.x", "p1.y", "r2.x", "len(s)"}[g.favor(7, map[string][]int{"push": {6}, "old": {0}, "jump": {0}, "shadow": {0}, "shortcircuit": {0}})]
	second := "new(N{x: 5, xs: make([]i64, 2)})"
	if g.r.Intn(2) == 0 && g.on("refalias") {
		second = "r1"
	}
	g.line("var acc i64 = 0")
	g.line("var v i64 = %s", g.konst())
	g.line("var w i64 = %s", []string{"a", "1", "b"}[g.r.Intn(3)])
	g.line("var p1 = P{x: %s, y: %s}", g.konst(), []string{"a", "1", "5"}[g.r.Intn(3)])
	g.line("var s = make([]i64, 3)")
	g.line("var r1 = new(N{x: %s, xs: make([]i64, 3)})", g.konst())
	g.line("var r2 = %s", second)
	g.line("var e f64 = f")
	for _, v := range []fuzzVar{{"v", "I"}, {"w", "I"}, {"p1", "P"}, {"s", "S"}, {"r1", "R"}, {"r2", "R"}, {"e", "F"}, {"f", "F"}} {
		g.add(v.name, v.kind)
	}
	for i := 0; i < 3+g.r.Intn(5); i++ {
		g.stmt()
	}
	g.line("if acc == 123456789 { return 5 }")
	g.line("return %s", ret)
	g.sb.WriteString("}\n")
	return g.sb.String(), g.used
}

var fuzzClauses = func() []string {
	out := []string{"result == a", "result == b", "result >= a", "result <= b"}
	for k := -1; k <= 5; k++ {
		out = append(out, fmt.Sprintf("result == %d", k), fmt.Sprintf("result >= %d", k), fmt.Sprintf("result <= %d", k), fmt.Sprintf("result != %d", k))
	}
	return out
}()

// proveSource checks and proves src; stage says how far it got.
func proveSource(path, src string) (u *Unit, obs []Obligation, d *Diagnostic, stage string) {
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		return nil, nil, &Diagnostic{Message: err.Error()}, "io"
	}
	u, d, err := loadUnit(path, nil)
	if err != nil || d != nil {
		return nil, nil, d, "load"
	}
	if d := checkFile(u.File); d != nil {
		return nil, nil, d, "check"
	}
	obs, d = proveFile(u.File)
	return u, obs, d, "prove"
}

// settleCase drops contract lines until the program is accepted and every ensures left is "proven".
func settleCase(path, body string) (string, string) {
	lines := strings.Split(body, "\n")
	off := strings.Count(fuzzPreamble, "\n")
	for try := 0; try < 40; try++ {
		_, obs, d, stage := proveSource(path, fuzzPreamble+strings.Join(lines, "\n")+"func main() i64 { return 0 }\n")
		drop := map[int]bool{}
		if d != nil {
			at := d.Span.Line - off - 1
			if stage != "prove" || at < 0 || at >= len(lines) || !isClauseLine(lines[at]) {
				return "", fmt.Sprintf("%s %s %s", stage, d.ErrorCode, d.Message)
			}
			drop[at] = true
		}
		for _, o := range obs {
			if at := o.Line - off - 1; o.Kind == "ensures" && o.Status != "proven" && strings.HasPrefix(o.Fn, "c") && !strings.HasPrefix(o.Fn, "cut") {
				drop[at] = true
			}
		}
		if len(drop) == 0 {
			return strings.Join(lines, "\n"), ""
		}
		var kept []string
		for i, l := range lines {
			if !drop[i] {
				kept = append(kept, l)
			}
		}
		lines = kept
	}
	return "", "no fixpoint"
}

func isClauseLine(l string) bool {
	l = strings.TrimSpace(l)
	return strings.HasPrefix(l, "ensures result") || strings.HasPrefix(l, "invariant ")
}

const fuzzDriver = `
static volatile int64_t aion_case_allocs = 0;

int main(int argc, char** argv) {
    int from = atoi(argv[1]), n = atoi(argv[2]);
    struct sigaction sa;
    memset(&sa, 0, sizeof(sa));
    sa.sa_handler = aion_diff_sig_handler;
    sigaction(SIGSEGV, &sa, NULL); sigaction(SIGBUS, &sa, NULL);
    sigaction(SIGFPE, &sa, NULL); sigaction(SIGILL, &sa, NULL); sigaction(SIGABRT, &sa, NULL);
    for (int i = from; i < n; i++) {
        aion_trace_depth = 0; aion_call_depth = 0; aion_cur_arena = NULL;
        aion_drop_active = 0; aion_drop_len = 0;
        aion_diff_active = 1;
        int trapped = sigsetjmp(aion_diff_jmp, 1);
        if (trapped == 0) {
            aion_case_allocs = aion_live_allocs;
            int64_t v = aion_fn_run_case((int64_t)i);
            if (aion_live_allocs != aion_case_allocs) {
                printf("%d:%lld LEAK %lld\n", i, (long long)v, (long long)(aion_live_allocs - aion_case_allocs));
            } else {
                printf("%d:%lld\n", i, (long long)v);
            }
        } else if (trapped == 1) {
            printf("%d:TRAP %s\n", i, aion_fuzz_msg);
        } else {
            printf("%d:SIGNAL %d\n", i, trapped);
        }
        aion_diff_active = 0;
    }
    fflush(stdout);
    return 0;
}
`

func buildFuzzC(cc, dir, name, csrc string) (string, error) {
	const failSig = "static void aion_fail(const char* msg) {"
	const mainSig = "int main(int argc, char** argv) {"
	if !strings.Contains(csrc, failSig) || !strings.Contains(csrc, mainSig) {
		return "", fmt.Errorf("the C preamble changed: cannot install the test driver")
	}
	csrc = diffFastDriverHdr + "static char aion_fuzz_msg[256];\n" + csrc
	csrc = strings.Replace(csrc, failSig, failSig+"\n    if (aion_diff_active) { snprintf(aion_fuzz_msg, sizeof aion_fuzz_msg, \"%s\", msg); siglongjmp(aion_diff_jmp, 1); }", 1)
	csrc = strings.Replace(csrc, mainSig, "static int aion_diff_inner_main(int argc, char** argv) {", 1) + fuzzDriver
	cPath, bin := filepath.Join(dir, name+".c"), filepath.Join(dir, name)
	if err := os.WriteFile(cPath, []byte(csrc), 0o644); err != nil {
		return "", err
	}
	args := []string{"-O1", "-w", "-fno-inline", "-std=gnu11", "-ffp-contract=off", cPath, "-o", bin, "-lm"}
	if os.Getenv("AION_FUZZ_SANITIZE") != "" { // also finds memory used after it is free
		args = append(args, "-fsanitize=address,undefined", "-fno-sanitize-recover=undefined", "-g")
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("cc: %v\n%.2000s", err, out)
	}
	return bin, nil
}

func fuzzHarness(cases []string, ids []int) string {
	var sb strings.Builder
	sb.WriteString(fuzzPreamble)
	for _, c := range cases {
		sb.WriteString(c)
	}
	sb.WriteString(`func ina(k i64) i64 {
    switch k {
    case 0: return 0
    case 1: return 1
    case 2: return 5
    case 3: return 0 - 1
    case 4: return 9223372036854775807
    case 5: return 2
    case 6: return 0 - 40
    case 7: return 0 - 9223372036854775807 - 1
    }
    return k - 5
}
func inf(k i64) f64 {
    var z f64 = 0.0
    switch k {
    case 0: return 0.5
    case 1: return z / z
    case 2: return 1.0
    case 3: return 0.25
    }
    return 3.5
}
`)
	for at, id := range ids {
		if at%32 == 0 {
			if at > 0 {
				sb.WriteString("    }\n    return 0\n}\n")
			}
			fmt.Fprintf(&sb, "func grp%d(j i64, a i64, b i64, c bool, f f64) i64 {\n    switch j {\n", at/32)
		}
		fmt.Fprintf(&sb, "    case %d: return c%d(a, b, c, f)\n", at, id)
	}
	sb.WriteString("    }\n    return 0\n}\nfunc run_case(idx i64) i64 {\n")
	fmt.Fprintf(&sb, "    k := idx %% %d\n    j := idx / %d\n    switch j / 32 {\n", fuzzInputs, fuzzInputs)
	for g := 0; g <= (len(ids)-1)/32; g++ {
		fmt.Fprintf(&sb, "    case %d: return grp%d(j, ina(k), ina((k * 3 + j) %% 10), k %% 2 == 0, inf(k %% 5))\n", g, g)
	}
	sb.WriteString("    }\n    return 0\n}\nfunc main() i64 { return run_case(args_len()) }\n")
	return sb.String()
}

var fuzzFailRe = regexp.MustCompile(`^TRAP (postcondition|precondition|loop invariant) failed (?:in (\w+) |at entry |in body )\(line (\d+)\)`)

// falseClaim returns the obligation that says a failed contract was proven, if there is one.
func falseClaim(result string, obs []Obligation) string {
	m := fuzzFailRe.FindStringSubmatch(result)
	if m == nil {
		return ""
	}
	line, _ := strconv.Atoi(m[3])
	claimed, n := true, 0
	for _, o := range obs {
		switch {
		case m[1] == "postcondition" && o.Kind == "ensures" && o.Fn == m[2] && o.Line == line:
		case m[1] == "precondition" && o.Kind == "requires" && o.Callee == m[2]:
		case m[1] == "loop invariant" && strings.HasPrefix(o.Kind, "invariant") && o.Line == line:
			if strings.Contains(result, "at entry") != (o.Kind == "invariant_base") {
				continue
			}
		default:
			continue
		}
		n++
		claimed = claimed && o.Status == "proven"
	}
	if n > 0 && claimed {
		return fmt.Sprintf("a contract called proven failed: %s", result)
	}
	return ""
}

type fuzzReport struct {
	accepted, traps, claims, elided int
	skips                           map[string]int
	bad                             []string // one line per bad case
	badSrc                          []string
	used                            map[string]int
}

// runFuzzBin returns one line per run, or nil when the process did not finish.
func runFuzzBin(bin string, from, to int, limit time.Duration) []string {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, strconv.Itoa(from), strconv.Itoa(to)).Output()
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func runFuzzBatch(t *testing.T, cc string, seed int64, n int, only string) fuzzReport {
	t.Helper()
	dir := t.TempDir()
	rep := fuzzReport{skips: map[string]int{}, used: map[string]int{}}
	var cases []string
	var ids []int
	type settled struct {
		kept, why string
		used      map[string]bool
	}
	all := make([]settled, n)
	sideBySide(n, func(i int) {
		body, used := genFuzzCase(seed*100003+int64(i), i, only)
		kept, why := settleCase(filepath.Join(dir, fmt.Sprintf("case%d.ao", i)), useEverything(body))
		all[i] = settled{kept, why, used}
	})
	for i, s := range all {
		if s.why != "" {
			rep.skips[s.why]++
			continue
		}
		cases, ids = append(cases, s.kept), append(ids, i)
		for k := range s.used {
			rep.used[k]++
		}
	}
	rep.accepted = len(cases)
	if len(cases) == 0 {
		return rep
	}
	u, obs, d, stage := proveSource(filepath.Join(dir, "batch.ao"), fuzzHarness(cases, ids))
	if d != nil {
		t.Fatalf("batch %d: %s: %s line %d: %s", seed, stage, d.ErrorCode, d.Span.Line, d.Message)
	}
	for _, o := range obs {
		if o.Status == "proven" {
			rep.claims++
		}
	}
	opt, err := genC(u.File)
	if err != nil {
		t.Fatal(err)
	}
	rep.elided = u.File.Elisions.Stats.TotalElided()
	noOpt, err := genCAllChecks(u.File, opt)
	if err != nil {
		t.Fatal(err)
	}
	var outs [2][]string
	for i, csrc := range []string{opt, noOpt} {
		bin, err := buildFuzzC(cc, dir, fmt.Sprintf("b%d", i), csrc)
		if err != nil {
			t.Fatal(err)
		}
		outs[i] = runFuzzBin(bin, 0, len(ids)*fuzzInputs, time.Minute)
		if outs[i] == nil { // find the program that broke the process
			for c := range ids {
				got := runFuzzBin(bin, c*fuzzInputs, (c+1)*fuzzInputs, 10*time.Second)
				for k := len(got); k < fuzzInputs; k++ {
					got = append(got, fmt.Sprintf("%d:CRASH", c*fuzzInputs+k))
				}
				outs[i] = append(outs[i], got...)
			}
		}
	}
	if len(outs[0]) != len(outs[1]) {
		t.Fatalf("batch %d: %d results against %d", seed, len(outs[0]), len(outs[1]))
	}
	last := -1
	for i := range outs[0] {
		_, a, _ := strings.Cut(outs[0][i], ":")
		_, b, _ := strings.Cut(outs[1][i], ":")
		if strings.HasPrefix(b, "TRAP") {
			rep.traps++
		}
		why := falseClaim(b, obs)
		if why == "" {
			why = falseClaim(a, obs)
		}
		if why == "" && a != b {
			why = fmt.Sprintf("removed checks matter: %q with them, %q without", b, a)
		}
		if at := i / fuzzInputs; why != "" && at != last {
			last = at
			rep.bad = append(rep.bad, fmt.Sprintf("seed %d case %d input %d: %s", seed, ids[at], i%fuzzInputs, why))
			rep.badSrc = append(rep.badSrc, cases[at])
		}
	}
	return rep
}

func TestR3ProverFuzz(t *testing.T) {
	cc, err := findCCompiler()
	if err != nil {
		t.Skip(err)
	}
	batches, per, first := 3, 120, 1
	if testing.Short() {
		batches, per = 1, 12
	}
	for env, v := range map[string]*int{"AION_R3_BATCHES": &batches, "AION_R3_PER_BATCH": &per, "AION_R3_SEED": &first} {
		if n, err := strconv.Atoi(os.Getenv(env)); err == nil && n > 0 {
			*v = n
		}
	}
	total := fuzzReport{skips: map[string]int{}, used: map[string]int{}}
	for b := 0; b < batches; b++ {
		r := runFuzzBatch(t, cc, int64(first+b), per, os.Getenv("AION_R3_ONLY"))
		total.accepted += r.accepted
		total.traps += r.traps
		total.claims += r.claims
		total.elided += r.elided
		for k, n := range r.skips {
			total.skips[k] += n
		}
		for k, n := range r.used {
			total.used[k] += n
		}
		for i, why := range r.bad {
			t.Errorf("%s\n%s", why, r.badSrc[i])
		}
		total.bad = append(total.bad, r.bad...)
	}
	t.Logf("%d of %d programs ran, %d runs trapped, %d proven claims, %d checks removed, %d bad; patterns %v",
		total.accepted, batches*per, total.traps, total.claims, total.elided, len(total.bad), total.used)
	if os.Getenv("AION_R3_VERBOSE") != "" {
		for k, n := range total.skips {
			t.Logf("skipped %d: %s", n, k)
		}
	}
	if total.accepted*2 < batches*per {
		t.Errorf("only %d of %d programs were usable", total.accepted, batches*per)
	}
}
