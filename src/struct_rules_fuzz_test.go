package main

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Random programs over structs with rules, next to a model that follows SPEC.md §7.1 directly.
// Built with and without removed checks, each program must print and stop exactly like the model.

const rulesFuzzHead = `package main
type A struct { x i64 } invariant (a) a.x >= 0
type P struct {
    lo i64
    hi i64
} invariant (p) p.lo <= p.hi
type N struct {
    a A
    p P
    n i64
} invariant (v) v.n <= 20 || v.n == 33
func less(a A, k i64) A {
    var c A = a
    c.x = c.x - k
    return c
}
func move(mut p P, k i64) {
    p.lo = p.lo + k
    if k > 3 { p.hi = p.hi + k }
}
func put(mut v i64, k i64) { v = k }
func size(p P) i64 { return p.hi - p.lo }
func sum(v N) i64 { return v.a.x + v.p.lo + v.p.hi + v.n }
`

type ruleStop struct{ name string }
type earlyRet struct{ v int64 }

type rulesModel struct {
	i      [2]int64
	a      int64
	p, r   [2]int64
	na, nn int64
	np     [2]int64
	xs     [2]int64
	ps     [2][2]int64
	m, t   int64
	out    strings.Builder
	passed map[int]bool // lines that finished without a stop
}

func (s *rulesModel) okA(x int64) {
	if x < 0 {
		panic(ruleStop{"A"})
	}
}
func (s *rulesModel) okP(p [2]int64) {
	if p[0] > p[1] {
		panic(ruleStop{"P"})
	}
}
func (s *rulesModel) okN() {
	if s.nn > 20 && s.nn != 33 {
		panic(ruleStop{"N"})
	}
}

type rulesGen struct {
	r     *rand.Rand
	sb    strings.Builder
	line  int
	seq   int
	depth int
	gno   bool // leave out what emit-gno refuses: `mut` scalars, `with mut`, closures, Mutex
}

type rexec func(*rulesModel)

func (g *rulesGen) emit(ind, f string, a ...any) int {
	g.line++
	fmt.Fprintf(&g.sb, "%s%s\n", ind, fmt.Sprintf(f, a...))
	return g.line
}

func (g *rulesGen) num() (string, func(*rulesModel) int64) {
	c := int64(g.r.Intn(14) - 2)
	k := g.r.Intn(2)
	switch g.r.Intn(6) {
	case 0:
		return fmt.Sprintf("i%d", k), func(s *rulesModel) int64 { return s.i[k] }
	case 1:
		return fmt.Sprintf("i%d + %d", k, c+2), func(s *rulesModel) int64 { return s.i[k] + c + 2 }
	case 2:
		return "a.x", func(s *rulesModel) int64 { return s.a }
	case 3:
		return "p.hi - 1", func(s *rulesModel) int64 { return s.p[1] - 1 }
	}
	if c < 0 {
		return fmt.Sprintf("0 - %d", -c), func(*rulesModel) int64 { return c }
	}
	return fmt.Sprint(c), func(*rulesModel) int64 { return c }
}

func (g *rulesGen) block(ind string, n int) rexec {
	var fs []rexec
	for ; n > 0; n-- {
		g.seq++
		id := int64(g.seq)
		g.emit(ind, "print_i64(%d)", id)
		f := g.stmt(ind)
		fs = append(fs, func(s *rulesModel) { fmt.Fprintf(&s.out, "%d\n", id); f(s) })
	}
	return func(s *rulesModel) {
		for _, f := range fs {
			f(s)
		}
	}
}

// at records that the statement on line l finished.
func at(l int, f rexec) rexec {
	return func(s *rulesModel) { f(s); s.passed[l] = true }
}

func (g *rulesGen) stmt(ind string) rexec {
	e, ev := g.num()
	e2, ev2 := g.num()
	i, side := g.r.Intn(2), g.r.Intn(2)
	fld := []string{"lo", "hi"}[side]
	uid := g.seq
	k := g.r.Intn(34)
	for g.gno && k >= 16 && k <= 26 && k != 23 {
		k = g.r.Intn(34)
	}
	switch k {
	case 0, 1:
		return at(g.emit(ind, "a.x = %s", e), func(s *rulesModel) { s.a = ev(s) })
	case 2, 3:
		return at(g.emit(ind, "p.%s = %s", fld, e), func(s *rulesModel) { s.p[side] = ev(s) })
	case 4:
		return at(g.emit(ind, "v.n = %s + 15", e), func(s *rulesModel) { s.nn = ev(s) + 15 })
	case 5:
		return at(g.emit(ind, "a = A{x: %s}", e), func(s *rulesModel) { x := ev(s); s.okA(x); s.a = x })
	case 6:
		return at(g.emit(ind, "p = P{lo: %s, hi: %s}", e, e2), func(s *rulesModel) { q := [2]int64{ev(s), ev2(s)}; s.okP(q); s.p = q })
	case 7:
		return at(g.emit(ind, "v = N{a: a, p: p, n: %s}", e), func(s *rulesModel) {
			s.okA(s.a)
			s.okP(s.p)
			n := ev(s)
			old := s.nn
			s.nn = n
			defer func() {
				if r := recover(); r != nil {
					s.nn = old
					panic(r)
				}
			}()
			s.okN()
			s.na, s.np = s.a, s.p
		})
	case 8:
		return at(g.emit(ind, "var c%d A = a", uid), func(s *rulesModel) { s.okA(s.a) })
	case 9:
		return at(g.emit(ind, "v.a = a"), func(s *rulesModel) { s.okA(s.a); s.na = s.a })
	case 10:
		return at(g.emit(ind, "a = xs[%d]", i), func(s *rulesModel) { s.a = s.xs[i] })
	case 11:
		return at(g.emit(ind, "xs[%d] = a", i), func(s *rulesModel) { s.okA(s.a); s.xs[i] = s.a })
	case 12:
		return at(g.emit(ind, "a = less(a, %s)", e), func(s *rulesModel) { s.okA(s.a); x := s.a - ev(s); s.okA(x); s.a = x })
	case 13, 14, 15:
		place := []string{"p", "v.p", fmt.Sprintf("ps[%d]", i)}[k-13]
		return at(g.emit(ind, "move(mut %s, i%d)", place, side), func(s *rulesModel) {
			q := []*[2]int64{&s.p, &s.np, &s.ps[i]}[k-13]
			s.okP(*q)
			d := s.i[side]
			q[0] += d
			if d > 3 {
				q[1] += d
			}
			s.okP(*q)
		})
	case 16:
		return at(g.emit(ind, "put(mut a.x, %s)", g.plain(e)), func(s *rulesModel) { s.a = g.plainVal(e, ev)(s) })
	case 17:
		return at(g.emit(ind, "put(mut v.p.%s, %s)", fld, e), func(s *rulesModel) { s.np[side] = ev(s); s.okP(s.np) })
	case 18:
		return at(g.emit(ind, "put(mut xs[%d].x, %s)", i, e), func(s *rulesModel) { s.xs[i] = ev(s); s.okA(s.xs[i]) })
	case 19:
		return at(g.emit(ind, "put(mut r.%s, %s)", fld, e), func(s *rulesModel) { s.r[side] = ev(s); s.okP(s.r) })
	case 20, 21, 22, 23:
		target := []string{fmt.Sprintf("ps[%d]", i), "v.p", "p", "r"}[k-20]
		if k == 23 { // a run of writes through a Ref
			g.emit(ind, "r.lo = %s", e)
			return at(g.emit(ind, "r.hi = %s", e2), func(s *rulesModel) { s.r[0] = ev(s); s.r[1] = ev2(s); s.okP(s.r) })
		}
		l := g.emit(ind, "with mut e%d := %s {", uid, target)
		g.emit(ind, "    e%d.%s = %s", uid, fld, g.plain(e))
		leave := g.depth == 0 && g.r.Intn(4) == 0
		out := 0
		if leave {
			out = g.emit(ind, "    if i0 > 4 { return %d }", uid)
		}
		both := g.r.Intn(2) == 0
		if both {
			g.emit(ind, "    e%d.%s = 9", uid, []string{"hi", "lo"}[side])
		}
		g.emit(ind, "}")
		return at(l, func(s *rulesModel) {
			q := []*[2]int64{&s.ps[i], &s.np, &s.p}[k-20]
			s.okP(*q)
			q[side] = g.plainVal(e, ev)(s)
			if leave && s.i[0] > 4 {
				s.okP(*q)
				s.passed[out] = true
				panic(earlyRet{int64(uid)})
			}
			if both {
				q[1-side] = 9
			}
			s.okP(*q)
		})
	case 24:
		l := g.emit(ind, "with mut e%d := m {", uid)
		g.emit(ind, "    e%d.x = e%d.x - i%d", uid, uid, side)
		g.emit(ind, "}")
		return at(l, func(s *rulesModel) { s.m -= s.i[side]; s.okA(s.m) })
	case 25:
		l := g.emit(ind, "var f%d scoped func() i64 = func() i64 {", uid)
		g.emit(ind, "    a.x = a.x - i%d", side)
		g.emit(ind, "    return 0")
		g.emit(ind, "}")
		g.emit(ind, "_ = f%d()", uid)
		return at(l, func(s *rulesModel) { s.a -= s.i[side] })
	case 26:
		l := g.emit(ind, "var h%d func() i64 = func() i64 { return a.x }", uid)
		return at(l, func(s *rulesModel) { s.okA(s.a) })
	case 27:
		return at(g.emit(ind, "if a.x > 2 && size(p) > 1 { t = t + size(p) }"), func(s *rulesModel) {
			if s.a > 2 {
				s.okP(s.p)
				if d := s.p[1] - s.p[0]; d > 1 {
					s.t += d
				}
			}
		})
	case 28:
		return at(g.emit(ind, "t = t + sum(v)"), func(s *rulesModel) { s.okN(); s.t += s.na + s.np[0] + s.np[1] + s.nn })
	case 29:
		return at(g.emit(ind, "t = t + a.x * 3 + p.lo + r.hi + v.p.hi + xs[%d].x", i), func(s *rulesModel) {
			s.t += s.a*3 + s.p[0] + s.r[1] + s.np[1] + s.xs[i]
		})
	}
	if g.depth > 1 {
		return at(g.emit(ind, "print_i64(a.x)"), func(s *rulesModel) { fmt.Fprintf(&s.out, "%d\n", s.a) })
	}
	g.depth++
	defer func() { g.depth-- }()
	if g.r.Intn(3) == 0 {
		g.emit(ind, "var j%d i64 = 0", uid)
		l := g.emit(ind, "for j%d < 2 {", uid)
		g.emit(ind, "    j%d = j%d + 1", uid, uid)
		body := g.block(ind+"    ", 2)
		g.emit(ind, "}")
		return at(l, func(s *rulesModel) { body(s); body(s) })
	}
	l := g.emit(ind, "if %s > %d {", []string{"i0", "a.x", "p.hi"}[g.r.Intn(3)]+"", 3)
	cond := strings.Fields(strings.Split(strings.TrimRight(g.sb.String(), "\n"), "\n")[g.line-1])[1]
	then := g.block(ind+"    ", 2)
	g.emit(ind, "} else {")
	els := g.block(ind+"    ", 1)
	g.emit(ind, "}")
	return at(l, func(s *rulesModel) {
		if map[string]int64{"i0": s.i[0], "a.x": s.a, "p.hi": s.p[1]}[cond] > 3 {
			then(s)
		} else {
			els(s)
		}
	})
}

// plain avoids reading a variable that the same statement lends.
func (g *rulesGen) plain(e string) string {
	if strings.Contains(e, ".") {
		return "7"
	}
	return e
}

func (g *rulesGen) plainVal(e string, ev func(*rulesModel) int64) func(*rulesModel) int64 {
	if strings.Contains(e, ".") {
		return func(*rulesModel) int64 { return 7 }
	}
	return ev
}

func rulesProgram(seed int64, gno bool) (string, rexec) {
	g := &rulesGen{r: rand.New(rand.NewSource(seed)), gno: gno}
	head, mutex := rulesFuzzHead, "\n    m := make(Mutex[A], A{x: 4})"
	if gno {
		head, mutex = strings.Replace(head, "func put(mut v i64, k i64) { v = k }\n", "", 1), ""
	}
	g.sb.WriteString(head)
	g.line = strings.Count(head, "\n")
	for _, l := range strings.Split(`func body(i0 i64, i1 i64) i64 {
    var t i64 = 0
    var a A = A{x: 1}
    var p P = P{lo: 2, hi: 6}
    var v N = N{a: a, p: p, n: 3}
    var r Ref[P] = new(P{lo: 1, hi: 8})
    var xs []A = make([]A, 2)
    var ps []P = make([]P, 2)`+mutex, "\n") {
		g.emit("", "%s", l)
	}
	body := g.block("    ", 9)
	tail := `    print_i64(t + a.x + p.lo * 2 + p.hi * 3 + v.n * 5 + r.lo * 7 + r.hi)
    return 0
}`
	if !gno {
		tail += `
func main() i64 {
    print_i64(body(str_to_i64(args_get(1)), str_to_i64(args_get(2))))
    return 0
}`
	}
	for _, l := range strings.Split(tail, "\n") {
		g.emit("", "%s", l)
	}
	return useEverything(g.sb.String()), func(s *rulesModel) {
		body(s)
		fmt.Fprintf(&s.out, "%d\n0\n", s.t+s.a+s.p[0]*2+s.p[1]*3+s.nn*5+s.r[0]*7+s.r[1])
	}
}

func runRulesModel(f rexec, i0, i1 int64, passed map[int]bool) (out, stop string) {
	s := &rulesModel{i: [2]int64{i0, i1}, a: 1, p: [2]int64{2, 6}, na: 1, np: [2]int64{2, 6}, nn: 3, r: [2]int64{1, 8}, m: 4, passed: passed}
	defer func() {
		out = s.out.String()
		switch r := recover().(type) {
		case nil:
		case ruleStop:
			stop = r.name
		case earlyRet:
			out += fmt.Sprintf("%d\n", r.v)
		default:
			panic(r)
		}
	}()
	f(s)
	return
}

func TestStructRulesMatchTheModel(t *testing.T) {
	t.Parallel()
	first, count := int64(1), 12
	if testing.Short() {
		count = 4
	}
	if v := os.Getenv("AION_RULES_FUZZ"); v != "" { // "first-seed,count"
		_, _ = fmt.Sscanf(v, "%d,%d", &first, &count)
	}
	lineOf := regexp.MustCompile(`m\.ao:(\d+):`)
	ran, stops, removed := 0, 0, 0
	for seed := first; seed < first+int64(count); seed++ {
		src, model := rulesProgram(seed, false)
		dir := writeTree(t, map[string]string{"m.ao": src})
		passed := map[int]bool{}
		type want struct{ out, stop string }
		var wants []want
		inputs := [][2]int64{{0, 0}, {5, 1}, {-3, 2}, {2, 7}, {9, -4}}
		for _, in := range inputs {
			o, s := runRulesModel(model, in[0], in[1], passed)
			wants = append(wants, want{strings.ReplaceAll(o, "\n", ""), s}) // print_i64 adds no line end
		}
		refused := false
		for _, mode := range []string{"--proof-opt", "--no-proof-opt"} {
			bin := filepath.Join(dir, "m"+mode)
			report, errOut, code := runAionc(t, dir, "build", mode, "--report-elided", "-o", bin, "m.ao")
			if code != 0 {
				m := lineOf.FindStringSubmatch(errOut)
				if !strings.Contains(errOut, "always false") || m == nil {
					t.Fatalf("seed %d: %s\n%s", seed, errOut, src)
				}
				if l, _ := strconv.Atoi(m[1]); passed[l] {
					t.Fatalf("seed %d: refused a check that can hold: %s\n%s", seed, errOut, src)
				}
				refused = true
				break
			}
			if m := regexp.MustCompile(`struct_rules=(\d+)/`).FindStringSubmatch(report + errOut); m != nil && mode == "--proof-opt" {
				n, _ := strconv.Atoi(m[1])
				removed += n
			}
			for k, in := range inputs {
				cmd := exec.Command(bin, fmt.Sprint(in[0]), fmt.Sprint(in[1]))
				var o, e strings.Builder
				cmd.Stdout, cmd.Stderr = &o, &e
				err := cmd.Run()
				stop := ""
				if m := regexp.MustCompile(`struct invariant of (\w+) failed`).FindStringSubmatch(e.String()); m != nil {
					stop = m[1]
				}
				if o.String() != wants[k].out || stop != wants[k].stop || (err != nil) != (stop != "") {
					t.Fatalf("seed %d %s input %v: got stop %q want %q\n--- got\n%s\n--- want\n%s\n%s\n%s", seed, mode, in, stop, wants[k].stop, o.String(), wants[k].out, e.String(), src)
				}
				if stop != "" {
					stops++
				} else if strings.Contains(e.String(), "LeakSanitizer") { // a stop frees nothing, a clean end must
					t.Fatalf("seed %d %s input %v: %s\n%s", seed, mode, in, e.String(), src)
				}
			}
		}
		if !refused {
			ran++
		}
	}
	t.Logf("ran %d of %d programs, %d stops, %d checks removed", ran, count, stops, removed)
	if ran == 0 || stops == 0 || removed == 0 {
		t.Fatal("the generator no longer reaches all three outcomes")
	}
}
