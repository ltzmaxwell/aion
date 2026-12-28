package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const ruleHead = `package main

type A struct { x i64 } invariant (a) a.x >= 0
type P struct {
    lo i64
    hi i64
} invariant (p) p.lo <= p.hi
type B struct {
    a A
    k i64
    xs []i64
} invariant (b) b.k <= b.a.x + 10 && len(b.xs) <= 2
type Pos struct { x i64 } invariant (p) p.x > 0
type H struct {
    p Pos
    n i64
}
type Cell struct { p P }
type Box[T] struct {
    v T
    n i64
} invariant (b) b.n >= 0
func neg() i64 { return str_to_i64("-5") }
func two() []i64 {
    var v []i64 = make([]i64, 2)
    return v
}
func take(a A) i64 { return a.x }
func takep(p P) i64 { return p.hi - p.lo }
func spoil(mut v i64) { v = neg() }
`

// ruleCases: want "" is a clean run printing out; otherwise the program must stop with (or be refused for) that rule.
var ruleCases = []struct{ name, body, out, want string }{
	{"literal", `func main() i64 {
    a := A{x: neg()}
    return a.x * 0
}`, "", "A"},
	{"literal positional", `func main() i64 { return take(A{neg()}) * 0 }`, "", "A"},
	{"literal definite", `func main() i64 { return take(A{x: 0 - 3}) * 0 }`, "", "A"},
	{"zero value", `func main() i64 {
    var p Pos = Pos{}
    return p.x
}`, "", "Pos"},
	{"omitted field", `func main() i64 {
    var h H = H{n: 1}
    return h.n
}`, "", "Pos"},
	{"make zero", `func main() i64 {
    var xs []Pos = make([]Pos, str_to_i64("2"))
    return len(xs)
}`, "", "Pos"},
	{"make none", `func main() i64 {
    var xs []Pos = make([]Pos, 0)
    push(mut xs, Pos{x: 3})
    print_i64(xs[0].x)
    return 0
}`, "3", ""},
	{"make ok", `func main() i64 {
    var xs []A = make([]A, 3)
    print_i64(take(xs[1]))
    return 0
}`, "0", ""},
	{"map miss read", `func main() i64 {
    var m Map[str, Pos] = make(Map[str, Pos])
    v := map_get(m, "a")
    print_i64(v.x)
    return 0
}`, "0", ""},
	{"map miss used", `func tp(p Pos) i64 { return p.x }
func main() i64 {
    var m Map[str, Pos] = make(Map[str, Pos])
    v := map_get(m, "a")
    return tp(v)
}`, "", "Pos"},
	{"map miss passed", `func tp(p Pos) i64 { return p.x }
func main() i64 {
    var m Map[str, Pos] = make(Map[str, Pos])
    return tp(map_get(m, "a"))
}`, "", "Pos"},
	{"closed channel loop", `func main() i64 {
    c := make(Chan[Pos], 2)
    _ = chan_send(c, Pos{x: 4})
    _ = chan_close(c)
    var s i64 = 0
    for true {
        v, ok := chan_recv(c)
        if !ok { break }
        s = s + v.x
    }
    print_i64(s)
    return 0
}`, "4", ""},
	{"closed channel nested use", `func tp(p Pos) i64 { return p.x }
func main() i64 {
    c := make(Chan[H], 2)
    _ = chan_close(c)
    v, ok := chan_recv(c)
    if ok { return 1 }
    return tp(v.p)
}`, "", "Pos"},
	{"mutex zero", `func main() i64 {
    var m Mutex[Pos] = make(Mutex[Pos])
    with r := m { return r.x }
    return 0
}`, "", "Pos"},
	{"broken for a moment", `func main() i64 {
    var p P = P{lo: 1, hi: 2}
    var i i64 = 0
    for i < 3 {
        i = i + 1
        p.lo = p.lo + 10
        p.hi = p.hi + 10
    }
    print_i64(p.lo + takep(p))
    return 0
}`, "32", ""},
	{"passed", `func main() i64 {
    var a A = A{x: 1}
    a.x = neg()
    return take(a) * 0
}`, "", "A"},
	{"returned", `func f() A {
    var a A = A{x: 1}
    a.x = neg()
    return a
}
func main() i64 { return f().x * 0 }`, "", "A"},
	{"returned in a pair", `func f() (A, i64) {
    var a A = A{x: 1}
    a.x = neg()
    return a, 3
}
func main() i64 {
    a, k := f()
    return a.x * 0 + k * 0
}`, "", "A"},
	{"copied", `func main() i64 {
    var a A = A{x: 1}
    a.x = neg()
    var c A = a
    return c.x * 0
}`, "", "A"},
	{"stored in a struct", `func main() i64 {
    var a A = A{x: 1}
    a.x = neg()
    b := B{a: a, k: 0 - 100}
    return b.k * 0
}`, "", "A"},
	{"pushed", `func main() i64 {
    var xs []A = make([]A, 0)
    var a A = A{x: 1}
    a.x = neg()
    push(mut xs, a)
    return 0
}`, "", "A"},
	{"stored in an element", `func main() i64 {
    var xs []A = make([]A, 2)
    var a A = A{x: 1}
    a.x = neg()
    xs[0] = a
    return 0
}`, "", "A"},
	{"captured", `func main() i64 {
    var a A = A{x: 1}
    a.x = neg()
    h := thread_spawn(func() i64 { return a.x })
    _ = thread_join(h)
    return 0
}`, "", "A"},
	{"changed in a closure", `func main() i64 {
    var a A = A{x: 1}
    var f scoped func() i64 = func() i64 {
        a.x = neg()
        return 0
    }
    _ = f()
    return take(a) * 0
}`, "", "A"},
	{"mut argument", `func add(mut a A) { a.x = a.x + 1 }
func main() i64 {
    var a A = A{x: 1}
    a.x = neg()
    add(mut a)
    return 0
}`, "", "A"},
	{"mut parameter at exit", `func bad(mut a A) { a.x = neg() }
func main() i64 {
    var a A = A{x: 1}
    bad(mut a)
    return 0
}`, "", "A"},
	{"mut parameter fixed by a defer", `func fix(mut a A) i64 {
    defer a.x = 7
    a.x = neg()
    return 1
}
func main() i64 {
    var a A = A{x: 1}
    _ = fix(mut a)
    print_i64(take(a))
    return 0
}`, "7", ""},
	{"mut parameter broken by a defer", `func brk(mut a A) i64 {
    defer a.x = neg()
    return 1
}
func main() i64 {
    var a A = A{x: 1}
    return brk(mut a) * 0
}`, "", "A"},
	{"mut receiver", `func (mut a A) set(v i64) { a.x = v }
func main() i64 {
    var a A = A{x: 1}
    a.set(neg())
    return 0
}`, "", "A"},
	{"mut receiver through a Ref", `func (mut a A) set(v i64) { a.x = v }
func main() i64 {
    var r Ref[A] = new(A{x: 1})
    r.set(neg())
    return 0
}`, "", "A"},
	{"with element", `func main() i64 {
    var xs []A = make([]A, 2)
    with mut e := xs[0] { e.x = neg() }
    return 0
}`, "", "A"},
	{"with element, left by return", `func f(mut xs []A) i64 {
    with mut e := xs[0] {
        e.x = neg()
        return 1
    }
    return 0
}
func main() i64 {
    var xs []A = make([]A, 2)
    return f(mut xs) * 0
}`, "", "A"},
	{"with repaired", `func main() i64 {
    var xs []P = make([]P, 2)
    with mut e := xs[0] {
        e.lo = 5
        e.hi = 9
    }
    print_i64(takep(xs[0]))
    return 0
}`, "4", ""},
	{"with nested field", `func main() i64 {
    var b B = B{k: 1}
    with mut e := b.a { e.x = neg() }
    return 0
}`, "", "A"},
	{"with around element", `func main() i64 {
    var bs []B = make([]B, 0)
    push(mut bs, B{a: A{x: 50}, k: 55})
    with mut e := bs[0].a { e.x = str_to_i64("2") }
    return 0
}`, "", "B"},
	{"with mutex", `func main() i64 {
    m := make(Mutex[A], A{x: 1})
    with mut r := m { r.x = neg() }
    return 0
}`, "", "A"},
	{"mut scalar in an element", `func main() i64 {
    var xs []A = make([]A, 2)
    spoil(mut xs[0].x)
    return 0
}`, "", "A"},
	{"mut scalar in a local", `func main() i64 {
    var a A = A{x: 1}
    spoil(mut a.x)
    return take(a) * 0
}`, "", "A"},
	{"mut scalar repaired", `func main() i64 {
    var a A = A{x: 1}
    spoil(mut a.x)
    a.x = 6
    print_i64(take(a))
    return 0
}`, "6", ""},
	{"mut scalar in a nested field", `func main() i64 {
    var b B = B{k: 1}
    spoil(mut b.a.x)
    return 0
}`, "", "A"},
	{"mut scalar in a Ref", `func main() i64 {
    var r Ref[A] = new(A{x: 1})
    spoil(mut r.x)
    return 0
}`, "", "A"},
	{"push into a field", `func count(b B) i64 { return len(b.xs) }
func main() i64 {
    var b B = B{k: 1, xs: two()}
    push(mut b.xs, 3)
    return count(b) * 0
}`, "", "B"},
	{"push into a Ref field", `func main() i64 {
    var r Ref[B] = new(B{k: 1, xs: two()})
    push(mut r.xs, 3)
    return 0
}`, "", "B"},
	{"Ref write", `func main() i64 {
    var r Ref[A] = new(A{x: 1})
    r.x = neg()
    return 0
}`, "", "A"},
	{"Ref run", `func main() i64 {
    var r Ref[P] = new(P{lo: 1, hi: 2})
    r.lo = 10
    r.hi = r.lo + 5
    print_i64(r.hi)
    return 0
}`, "15", ""},
	{"Ref run ended by a call", `func gap(r Ref[P]) i64 { return r.hi - r.lo }
func main() i64 {
    var r Ref[P] = new(P{lo: 1, hi: 2})
    r.lo = str_to_i64("10")
    r.hi = gap(r)
    return 0
}`, "", "P"},
	{"boxed", `type I interface { get() i64 }
func (a A) get() i64 { return a.x }
func main() i64 {
    var a A = A{x: 1}
    a.x = neg()
    var i I = a
    return i.get() * 0
}`, "", "A"},
	{"generic", `func main() i64 {
    b := Box[str]{v: "q", n: neg()}
    return b.n * 0
}`, "", "Box"},
	{"call without arguments in a generic", `func fresh[T](x T) Map[str, T] {
    var m Map[str, T] = make(Map[str, T])
    map_set(mut m, "a", x)
    return m
}
func main() i64 {
    print_i64(len(fresh(3)))
    return 0
}`, "1", ""},
	{"short circuit", `func main() i64 {
    var a A = A{x: 1}
    a.x = neg()
    if a.x > 0 && take(a) > 0 { return 1 }
    print_i64(a.x)
    return 0
}`, "-5", ""},
	{"exact arithmetic", `type S struct {
    a i64
    b i64
} invariant (s) s.a + s.b >= 0
func main() i64 {
    var s S = S{a: str_to_i64("9223372036854775807"), b: str_to_i64("9223372036854775807")}
    print_i64(s.a - s.b)
    return 0
}`, "0", ""},
	{"rule calls a function", `type S struct { a i64 } invariant (s) fits(s.a, 3)
pure func fits(v i64, n i64) bool { return v <= n }
func main() i64 {
    var s S = S{a: 2}
    s.a = str_to_i64("9")
    var c S = s
    return c.a * 0
}`, "", "S"},
	{"rule takes the value", `type S struct { a i64 } invariant (s) okay(s)
pure func okay(s S) bool { return s.a <= 3 }
func main() i64 {
    var s S = S{a: str_to_i64("2")}
    s.a = 3
    print_i64(s.a)
    s = S{a: str_to_i64("4")}
    return 0
}`, "3", "S"},
	{"strings in a rule", `type S struct { a str } invariant (s) len(s.a) <= 3
func main() i64 {
    var s S = S{a: str_concat("ab", "c")}
    print_i64(len(s.a))
    s.a = str_concat(s.a, "d")
    var c S = s
    return len(c.a) * 0
}`, "3", "S"},
}

func TestStructRulesRun(t *testing.T) {
	for _, tc := range ruleCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"m.ao": ruleHead + tc.body + "\n"})
			for _, mode := range [][]string{{"run"}, {"run", "--no-proof-opt"}} {
				out, errOut, code := runAionc(t, dir, append(mode, "m.ao")...)
				if tc.want == "" {
					if code != 0 || strings.TrimSpace(out) != tc.out {
						t.Fatalf("%v: rc=%d out=%q want %q\n%s", mode, code, out, tc.out, errOut)
					}
					continue
				}
				refused := strings.Contains(errOut, "E301_CONTRACT_VIOLATION") && strings.Contains(errOut, "struct invariant of "+tc.want)
				stopped := strings.Contains(errOut, "struct invariant of "+tc.want) && strings.Contains(errOut, "failed in")
				if code == 0 || !refused && !stopped {
					t.Fatalf("%v: want the rule of %s to stop it, got rc=%d\n%s%s", mode, tc.want, code, out, errOut)
				}
			}
		})
	}
}

func TestStructRulesUnderSanitizer(t *testing.T) {
	useSanitizerCC(t) // set once for all cases: they run side by side
	sideBySide(len(ruleCases), func(i int) {
		tc := ruleCases[i]
		p := filepath.Join(t.TempDir(), "m.ao")
		if err := os.WriteFile(p, []byte(ruleHead+tc.body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if d := checkAndProve(t, p); d != nil {
			return
		}
		if out, _ := runSanitizedHere(t, p); hasSanitizerViolation(out) {
			t.Errorf("%s: %s", tc.name, out)
		}
	})
}

func checkAndProve(t *testing.T, path string) *Diagnostic {
	t.Helper()
	u, d, err := loadUnit(path, nil)
	if err != nil || d != nil {
		t.Fatalf("load %s: %v %v", path, err, d)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatalf("check %s: %v", path, d)
	}
	_, d = proveFile(u.File)
	return d
}

func TestStructRulesExternC(t *testing.T) {
	t.Parallel()
	const c = `#include <stdint.h>
typedef struct { int64_t v_x; } S;
S mk_a(int64_t v) { return (S){v}; }
void set_a(S* a, int64_t v) { a->v_x = v; }
`
	const head = ruleHead + `extern "C" func mk_a(v i64) A
extern "C" func set_a(mut a A, v i64)
`
	for _, tc := range []struct{ name, body, want string }{
		{"result", "    return mk_a(neg()).x * 0\n", "A"},
		{"good result", "    return take(mk_a(3)) - 3\n", ""},
		{"mut argument", "    var a A = A{x: 1}\n    set_a(mut a, neg())\n    return 0\n", "A"},
		{"good mut argument", "    var a A = A{x: 1}\n    set_a(mut a, 5)\n    return take(a) - 5\n", ""},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"q.c": c, "m.ao": head + "func main() i64 {\n" + tc.body + "}\n"})
			_, errOut, code := runAionc(t, dir, "run", "--c-src", "q.c", "m.ao")
			if tc.want == "" && code != 0 {
				t.Fatalf("rc=%d\n%s", code, errOut)
			}
			if tc.want != "" && (code == 0 || !strings.Contains(errOut, "struct invariant of "+tc.want+" failed in")) {
				t.Fatalf("rc=%d\n%s", code, errOut)
			}
		})
	}
}

func TestStructRulesInImportedPackage(t *testing.T) {
	const head = "package q\ntype T struct { N i64 } invariant (t) t.N >= 0\n"
	const proven = head + `func Half(t T) T {
    var r T = t
    r.N = r.N / 2
    return r
}
`
	const unproven = head + `func Sub(t T, k i64) T {
    var r T = t
    r.N = r.N - k
    return r
}
`
	for _, tc := range []struct{ name, pkg, expr, want string }{
		{"proven body", proven, "q.Half(q.T{N: 6}).N - 3", ""},
		{"broken in the importer", proven, "q.Half(q.T{N: str_to_i64(\"-5\")}).N * 0", "struct invariant of"},
		{"unproven body", unproven, "q.Sub(q.T{N: 3}, 5).N * 0", "E305_CERT_UNPROVEN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"aion.mod": "module m\n", "q/q.ao": tc.pkg,
				"main.ao": "package main\nimport \"m/q\"\nfunc main() i64 { return " + tc.expr + " }\n"})
			_, errOut, code := runAionc(t, dir, "run", "main.ao")
			if (code == 0) != (tc.want == "") || !strings.Contains(errOut, tc.want) {
				t.Fatalf("rc=%d\n%s", code, errOut)
			}
		})
	}
}

func TestStructRulesCheckNamesWhatCannotRun(t *testing.T) {
	dir := writeTree(t, map[string]string{"m.ao": `package main
type S struct {
    xs []i64
    n i64
} invariant (s) s.n >= 0 && forall i in s.xs: i >= 0
func main() i64 {
    s := S{n: 1}
    return s.n - 1
}
`})
	_, errOut, code := runAionc(t, dir, "check", "m.ao")
	if code != 0 || !strings.Contains(errOut, "m.ao:5:") || !strings.Contains(errOut, "cannot run") {
		t.Fatalf("rc=%d\n%s", code, errOut)
	}
}

func TestStructRulesRemovedOnlyWhenProven(t *testing.T) {
	dir := writeTree(t, map[string]string{"m.ao": ruleHead + `func up(a A) A {
    var r A = a
    r.x = r.x / 2
    return r
}
func down(a A, k i64) A {
    var r A = a
    r.x = r.x - k
    return r
}
func main() i64 {
    print_i64(up(A{x: 9}).x + down(A{x: 9}, str_to_i64("2")).x)
    return 0
}
`})
	out, errOut, code := runAionc(t, dir, "run", "--report-elided", "m.ao")
	if all := out + errOut; code != 0 || !strings.Contains(all, "struct_rules=3/4") || !strings.Contains(out, "11") {
		t.Fatalf("rc=%d\n%s", code, all)
	}
	out, errOut, code = runAionc(t, dir, "run", "--report-elided", "--no-proof-opt", "m.ao")
	if all := out + errOut; code != 0 || strings.Contains(all, "struct_rules=1") || strings.Contains(all, "struct_rules=3") {
		t.Fatalf("rc=%d\n%s", code, all)
	}
}

// A rule that looks proven keeps its check when something else can still stop the program.
func TestStructRulesKeptForTheRest(t *testing.T) {
	for src, want := range map[string]string{
		// the rule of Out is proven, but not that of the omitted field
		`type In struct { f f64 } invariant (x) x.f > 0.5
type Out struct { n i64 in In } invariant (x) x.n >= 0
func main() { print_i64(Out{n: 3}.n) }`: "struct invariant of In failed",
		// never false, but it divides by a field
		`type A struct { a i64 b i64 } invariant (x) x.a % x.b < 100 || true
func main() { print_i64(A{a: 3, b: 0}.a) }`: "division by zero",
	} {
		dir := writeTree(t, map[string]string{"m.ao": "package main\n" + src + "\n"})
		if out, errOut, code := runAionc(t, dir, "run", "m.ao"); code == 0 || !strings.Contains(out+errOut, want) {
			t.Errorf("rc=%d, want %q\n%s%s\n%s", code, want, out, errOut, src)
		}
	}
}

// A function that may break a rule is never reported as proven.
func TestStructRulesInReport(t *testing.T) {
	const s = "type S struct { v i64 } invariant (x) x.v <= 100\ntype W struct { s S n i64 }\ntype In struct { v i64 }\n" +
		"type Out struct { in In } invariant (x) x.in.v <= 100\nfunc set(mut p i64, n i64) { p = n }\nfunc main() { }\n"
	for src, bad := range map[string]bool{
		"func f(mut o []Out, n i64)\n    requires len(o) == 1\n{ set(mut o[0].in.v, n) }":                   true,
		"func f(mut o []Out, n i64)\n    requires len(o) == 1\n{\n    with mut p := o[0].in { p.v = n }\n}": true,
		"func f(mut a S, n i64) { a.v = n }":                                                                true,
		"func f(mut a S, n i64)\n    requires n <= 100\n{ a.v = n }":                                        false,
		"func f(mut a Ref[S], n i64) { a.v = n }":                                                           true,
		"func f(mut a Ref[S], n i64)\n    requires n <= 100\n{ a.v = n }":                                   false,
	} {
		dir := writeTree(t, map[string]string{"m.ao": "package main\n" + s + src + "\n"})
		out, errOut, _ := runAionc(t, dir, "check", "--report", "m.ao")
		if named := regexp.MustCompile(`(?m)^\s*not proven, .*\bf\b`).MatchString(out); named != bad || !strings.Contains(out, "status=") {
			t.Errorf("f named as not proven: %v, want %v\n%s%s\n%s", named, bad, out, errOut, src)
		}
	}
}
