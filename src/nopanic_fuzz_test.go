package main

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const stopHead = `package main
type Cell struct {
    v i64
    next Ref[Cell]
}
type Pos struct { x i64 } invariant (p) p.x > 0
type Two struct { a i64 b i32 }
func pos_of(x i64) i64 requires x > 0 nopanic { p := Pos{x: x} return p.x }
func read(r Ref[Cell]) i64 requires !is_nil(r) nopanic { return r.v }
func write(mut r Ref[Cell], v i64) requires !is_nil(r) nopanic { r.v = v }
func swap(mut p i64, mut q i64) nopanic { t := p p = q q = t }
func small(x i64) i64 ensures result >= 0 && result < 8 nopanic { if x < 0 || x > 7 { return 3 } return x }
func inv(x i64) i64 nopanic if x != 0 { return 100 / x }
func say(x i64) nopanic { if x > 0 && x < 9 { print_i64(9 / x) } }
func ints(n i64) []i64 { var xs = make([]i64, 0) var i = 0 for i < n { push(mut xs, i * 3 - 2) i = i + 1 } return xs }
func cell(k i64) Ref[Cell] {
    if k == 0 { return nil }
    if k == 1 { return new(Cell{v: 5, next: nil}) }
    return new(Cell{v: 0 - 9223372036854775807, next: new(Cell{v: 2, next: nil})})
}
`

// stopGen writes one `nopanic` function. Most guards fit the operation; some are a little off.
type stopGen struct {
	r     *rand.Rand
	sb    strings.Builder
	depth int
	n     int
	ints  []string // readable numbers
	vars  []string // writable numbers
	heavy int      // statements left
}

func (g *stopGen) line(f string, a ...any) {
	g.sb.WriteString(strings.Repeat("    ", g.depth+1))
	fmt.Fprintf(&g.sb, f, a...)
	g.sb.WriteByte('\n')
}

func (g *stopGen) of(xs ...string) string { return xs[g.r.Intn(len(xs))] }
func (g *stopGen) num() string            { return g.ints[g.r.Intn(len(g.ints))] }

func (g *stopGen) expr() string {
	x, y := g.num(), g.num()
	switch g.r.Intn(16) {
	case 0:
		return x + g.of(" + ", " - ") + g.of("1", "2", "7", y)
	case 1:
		return x + " * " + g.of("2", "3", y)
	case 2, 3:
		return x + g.of(" / ", " % ") + g.of("2", "10", "(0 - 1)", y)
	case 4:
		return g.of("1", x) + g.of(" << ", " >> ") + g.of("3", "small("+y+")", y)
	case 5:
		return "small(" + x + ")"
	case 6:
		return g.of("xs[0]", "xs["+x+"]", "xs[len(xs) - 1]")
	case 7:
		return g.of("r.v", "read(r)", "q.v", "len(s)")
	case 8:
		return "i64(str_byte(s, " + g.of("0", x) + "))"
	case 9:
		return g.of("inv(", "pos_of(") + x + ")"
	case 10:
		return "i64(i32(" + x + ") + i32(" + g.of("1", y) + "))"
	case 11:
		return "wrap_add(" + x + ", " + y + ")"
	case 12:
		return "-" + x
	case 13:
		return "len(make([]i64, " + g.of("4", "small("+x+")", x+" % 9") + "))"
	}
	return x
}

func (g *stopGen) cond() string {
	x, y := g.num(), g.num()
	c := []string{
		x + " != 0", x + " > 0", x + " >= 0", x + " == 0", x + " < " + y, x + " >= 0 && " + x + " < len(xs)",
		x + " > 0 && " + x + " < 1000", x + " >= 0 && " + x + " <= 63", "len(xs) > 0", "len(xs) > 2", "!is_nil(r)", "is_nil(q)",
		"!is_nil(r) && " + x + " > 3", x + " < 0 || " + x + " >= len(xs)", x + " > 0 - 1000 && " + x + " < 1000", "len(s) > 0",
		"!(" + x + " <= 0)", x + " >= 0 && " + x + " < len(s)", x + " > 0 && 10 / " + x + " > 2",
	}
	return c[g.r.Intn(len(c))]
}

func (g *stopGen) block(n int) {
	ints, vars := len(g.ints), len(g.vars)
	g.depth++
	for ; n > 0 && g.heavy > 0; n-- {
		g.stmt()
	}
	g.depth--
	g.ints, g.vars = g.ints[:ints], g.vars[:vars]
}

func (g *stopGen) stmt() {
	g.heavy--
	g.n++
	v := fmt.Sprintf("t%d", g.n)
	switch g.r.Intn(17) {
	case 0, 1, 2:
		g.line("var %s = %s", v, g.expr())
		g.ints, g.vars = append(g.ints, v), append(g.vars, v)
	case 3:
		g.line("%s = %s", g.vars[g.r.Intn(len(g.vars))], g.expr())
	case 4, 5, 6:
		g.line("if %s {", g.cond())
		g.block(1 + g.r.Intn(3))
		if g.r.Intn(3) == 0 {
			g.line("} else {")
			g.block(1 + g.r.Intn(2))
		}
		g.line("}")
	case 7:
		g.line("if %s { return %s }", g.cond(), g.num())
	case 8:
		top := g.of("5", "len(xs)", "small("+g.num()+")")
		g.line("%s_n := %s", v, top)
		g.line("var %s = 0", v)
		g.line("for %s < %s_n invariant %s >= 0 {", v, v, v)
		g.ints = append(g.ints, v)
		g.block(1 + g.r.Intn(2))
		if g.r.Intn(3) == 0 {
			g.line("    if %s { break }", g.cond())
		}
		g.line("    %s = %s + 1", v, v)
		g.line("}")
	case 9:
		g.line("xs[%s] = %s", g.of("0", g.num()), g.num())
	case 10:
		g.line("%s", g.of("q.v = "+g.num(), "write(mut q, "+g.num()+")", "push(mut xs, "+g.num()+")", "swap(mut m, mut p.a)", "xs = make([]i64, 2)"))
	case 11:
		g.line("assert(%s)", g.cond())
	case 12:
		g.line("defer say(%s)", g.of("a", "m", "p.a")) // names of inner blocks are not allowed here
	case 13:
		g.line("var %s = new(Cell{v: %s, next: r})", v, g.num())
		g.line("%s.v = %s", v, g.num())
		g.ints = append(g.ints, v+".v")
	case 14:
		g.line("switch %s {", g.num())
		g.line("case 0:")
		g.block(1)
		g.line("case 3:")
		g.block(1)
		g.line("default:")
		g.block(1)
		g.line("}")
	case 15:
		g.line("with mut %s := p.a {", v)
		g.depth++
		g.line("%s = %s", v, g.num())
		g.depth--
		g.line("}")
	default:
		g.line("%s := r", v)
		g.line("if !is_nil(%s) { p.a = %s.v }", v, v)
	}
}

// fn returns the text of np<id> and the condition under which main may call it.
func (g *stopGen) fn(id int) (text, pre string) {
	var req []string
	for _, c := range []string{"a >= 0", "a < 1000", "b > 0", "b != 0", "b < 100", "a < len(xs)", "len(xs) > 0", "!is_nil(r)", "!is_nil(q)", "len(s) > 2", "m > 0 - 50 && m < 50"} {
		if g.r.Intn(3) == 0 {
			req = append(req, c)
		}
	}
	g.sb.Reset()
	g.ints, g.vars = []string{"a", "b", "m", "p.a", "3", "0"}, []string{"m", "p.a"}
	g.heavy = 7
	fmt.Fprintf(&g.sb, "func np%d(a i64, b i64, mut xs []i64, s str, r Ref[Cell], mut q Ref[Cell], mut m i64, mut p Two) i64", id)
	word := "nopanic"
	if n := len(req); n > 0 && g.r.Intn(4) == 0 {
		word, req = "nopanic if "+req[n-1], req[:n-1]
		pre = strings.TrimPrefix(word, "nopanic if ")
	}
	for _, c := range req {
		fmt.Fprintf(&g.sb, "\n    requires %s", c)
		if pre != "" {
			pre += " && "
		}
		pre += c
	}
	if g.r.Intn(5) == 0 {
		g.sb.WriteString("\n    ensures result >= 0")
	}
	fmt.Fprintf(&g.sb, "\n    %s\n{\n", word)
	for g.heavy > 0 {
		g.stmt()
	}
	g.line("return %s", g.num())
	g.sb.WriteString("}\n")
	if pre == "" {
		pre = "true"
	}
	return g.sb.String(), pre
}

// stopMain calls each function with many inputs that keep its promise to the function.
func stopMain(ids []int, pre map[int]string) string {
	var sb strings.Builder
	sb.WriteString(`
func pickn(k i64) i64 {
    if k == 0 { return 0 } if k == 1 { return 1 } if k == 2 { return 2 } if k == 3 { return 0 - 1 } if k == 4 { return 64 }
    if k == 5 { return 999 } if k == 6 { return 9223372036854775807 } if k == 7 { return 0 - 9223372036854775807 - 1 } if k == 8 { return 49 }
    return 4
}
`)
	for _, id := range ids {
		fmt.Fprintf(&sb, `func try%d(i i64, j i64) i64 {
    a := pickn(i) b := pickn(j)
    var xs = ints((i + j * 3) %% 5)
    s := str_slice("hello", 0, (i * 2 + j) %% 6)
    r := cell((i + j) %% 3)
    var q = cell((i * 3 + j / 2) %% 3)
    var m = pickn((i * 7 + j) %% 10)
    var p = Two{a: pickn((i + j * 7) %% 10), b: 1}
    if %s { _ = np%d(a, b, mut xs, s, r, mut q, mut m, mut p) return 1 }
    return 0
}
`, id, pre[id], id)
	}
	sb.WriteString("func main() i64 {\n    var n = 0 var i = 0\n    for i < 10 {\n        var j = 0\n        for j < 10 {\n")
	for _, id := range ids {
		fmt.Fprintf(&sb, "            n = n + try%d(i, j)\n", id)
	}
	sb.WriteString("            j = j + 1\n        }\n        i = i + 1\n    }\n    print_str(\"calls \") print_i64(n)\n    return 0\n}\n")
	return sb.String()
}

var nopanicLine = regexp.MustCompile(`(?m)^    nopanic.*\n`)

func runStops(t *testing.T, src string) (string, error) {
	t.Helper()
	return runStopsCfg(t, src, CompilerConfig{})
}

func runStopsCfg(t *testing.T, src string, cfg CompilerConfig) (string, error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "p.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(path, nil)
	if err == nil && d == nil {
		u.File.SetCfg(cfg)
		d = checkFile(u.File)
	}
	if err == nil && d == nil {
		_, d = proveFile(u.File)
	}
	if err != nil || d != nil {
		t.Fatalf("%v %+v\n%s", err, d, src)
	}
	bin := filepath.Join(dir, "p")
	if err := buildNative(u.File, bin, nil); err != nil {
		t.Fatalf("%s\n%s", clip(err.Error(), 900), src)
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "ASAN_OPTIONS=detect_leaks=0", "UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestNopanicFuzz runs every accepted random function: as built, with all checks kept, and under
// ASan. Refused functions run too, to show that the generator does reach real stops.
func TestNopanicFuzz(t *testing.T) {
	want, seed := 60, int64(20261217)
	if testing.Short() {
		want = 15
	}
	if s := os.Getenv("AION_NOPANIC_FUZZ"); s != "" { // "<functions> <seed>"
		if _, err := fmt.Sscan(s, &want, &seed); err != nil {
			t.Fatal(err)
		}
	}
	g := &stopGen{r: rand.New(rand.NewSource(seed))}
	texts, pre := map[int]string{}, map[int]string{}
	var kept, refused []int
	other := map[string]int{}
	for id := 0; len(kept) < want; id++ {
		if id > 400*want {
			t.Fatalf("only %d of %d functions were accepted: %v", len(kept), id, other)
		}
		text, p := g.fn(id)
		text = useEverything(text)
		f, d := parseFile("p.ao", stopHead+text+"func main() i64 { return 0 }\n")
		if d == nil {
			d = lowerUnit(f)
		}
		if d == nil {
			d = checkFile(f)
		}
		if d == nil {
			_, d = proveFile(f)
		}
		if d != nil {
			other[d.ErrorCode]++
			if d.ErrorCode == "E001_PARSE_ERROR" || d.ErrorCode == "E200_TYPE_ERROR" {
				t.Fatalf("the generator wrote a bad program: %+v\n%s", d, text)
			}
			continue
		}
		pre[id], texts[id] = p, text
		if refuseNopanic(f) == nil {
			kept = append(kept, id)
		} else if len(refused) < want {
			refused = append(refused, id)
		}
	}
	var src strings.Builder
	src.WriteString(stopHead)
	for _, id := range kept {
		src.WriteString(texts[id])
	}
	src.WriteString(stopMain(kept, pre))
	run := func(how string, cfg CompilerConfig) {
		out, err := runStopsCfg(t, src.String(), cfg)
		if err != nil || !strings.Contains(out, "calls ") {
			keep := filepath.Join(os.TempDir(), "aion_nopanic_fuzz.ao")
			_ = os.WriteFile(keep, []byte(src.String()), 0o644)
			t.Fatalf("%s: a `nopanic` function stopped (%s): %v\n%s", how, keep, err, clip(out[max(0, len(out)-900):], 900))
		}
		t.Logf("%s: %s", how, out[strings.LastIndex(out, "calls "):])
	}
	run("as built", CompilerConfig{})
	run("all checks kept", CompilerConfig{NoProofOpt: true})
	useSanitizerCC(t)
	run("under ASan", CompilerConfig{NoCache: true})

	stopped := 0
	for _, id := range refused[:min(len(refused), 12)] {
		out, err := runStops(t, stopHead+nopanicLine.ReplaceAllString(texts[id], "")+stopMain([]int{id}, pre))
		if err != nil && !strings.Contains(out, "calls ") {
			stopped++
		}
	}
	t.Logf("%d accepted, %d refused of which %d of 12 stop, others %v", len(kept), len(refused), stopped, other)
	if stopped == 0 {
		t.Error("no refused function stops, so the test shows nothing")
	}
}
