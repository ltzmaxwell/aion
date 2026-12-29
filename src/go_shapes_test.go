package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The parts of Go's syntax that make a ported program read the same: assignment below the first
// field, slice literals and `range` loops.

// runsWith runs src with the sanitizers, where they exist, and compares what it prints.
func runsWith(t *testing.T, src, want string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		cc, err := filepath.Abs(filepath.Join("..", "scripts", "cc_san.sh"))
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("CC", cc)
		t.Setenv("ASAN_OPTIONS", "detect_leaks=0")
		t.Setenv("UBSAN_OPTIONS", "halt_on_error=1")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runAionc(t, dir, "run", "p.ao")
	if got := strings.Join(strings.Fields(out), " "); code != 0 || got != want {
		t.Fatalf("exit %d %s\ngot  %s\nwant %s", code, errOut, got, want)
	}
}

// refusals checks each `code => part of the error` pair; an empty right side means accepted.
func refusals(t *testing.T, before, after string, cases [][2]string) {
	t.Helper()
	for _, c := range cases {
		out, code := checkText(t, before+c[0]+after)
		if c[1] == "" && code != 0 || c[1] != "" && (code == 0 || !strings.Contains(out, c[1])) {
			t.Errorf("%s\n got exit %d: %swant %q", c[0], code, out, c[1])
		}
	}
}

func TestAssignBelowTheFirstField(t *testing.T) {
	runsWith(t, `package main

func show(v i64) { print_str(" " + i64_to_str(v) + " ") }

type P struct { X i64  Q []i64 }
type N struct { V i64  P P  Next Ref[N]  Kids []Ref[N] }

func bump(mut n N) i64 { n.P.X += 1
    return n.P.X }

func at(k i64) i64 { print_str("i")
    return k }

func val(k i64) i64 { print_str("v")
    return k }

func set(mut n N, v i64)
    ensures n.P.X == v
{
    n.P.X = v
}

func main() i64 {
    var n N = N{V: 1}
    n.P.X = 5
    n.P.X += 2
    n.P.X++
    n.P.X = n.P.X * 2
    n.P.X = bump(mut n) + n.P.X
    show(n.P.X)
    var ns = make([]N, 3)
    ns[at(1)].P.X = val(4)
    ns[at(1)].P.X += val(4)
    ns[ns[1].P.X - 6].P.X = ns[1].P.X
    show(ns[2].P.X)
    n.Next = new(N{V: 2})
    n.Next.V = 7
    n.Next.P.X = n.Next.V + 1
    n.Kids = make([]Ref[N], 1)
    n.Kids[0] = n.Next
    n.Kids[0].P.X += 1
    show(n.Next.P.X)
    var c = n
    c.P.X = 1
    show(n.P.X)
    n.P.Q = make([]i64, 2)
    var q = n.P.Q
    n.P.Q[1] = 3
    show(q[1])
    set(mut n, 3)
    return 0
}
`, "34 iviv 8 9 34 0")
	runsWith(t, `package main

type P struct {
    X i64
}
type H struct {
    R Ref[P]
}

func main() i64 {
    var refs = make([]Ref[P], 0)
    push(mut refs, new(P{X: 3}))
    r := refs[0]
    refs[0].X = refs[0].X + 1
    refs[0].X = r.X + 1
    refs[0].X += r.X
    var h = H{R: r}
    h.R.X = r.X + 1
    h.R.X = h.R.X + 1
    print_i64(r.X)
    return 0
}
`, "12")
	refusals(t, `package main

type P struct {
    X i64
}
type N struct {
    V i64
    P P
}
func mk() N { return N{V: 1} }
func main() i64 {
    var m = make(Map[str, N]) _ = m
    x := N{V: 1} _ = x
    var y = N{V: 1}
    `, "\n    return 0\n}\n", [][2]string{
		{"y.P.X = 3", ""},
		{`m["a"].V = 3`, `cannot index "m" of type Map`},
		{"x.P.X = 3", `cannot assign to a part of immutable binding "x"`},
		{"with p := y.P { y.P.X = 3 }", `cannot assign to a part of "y" while projected`},
		{"mk().P.X = 3", "only a variable, or a field or element of one, can be assigned to"},
		{"y.P.Z = 3", `Z`},
		{`y.P.X = "a"`, "str"},
	})
}

func TestSliceLiterals(t *testing.T) {
	runsWith(t, `package main

func show(v i64) { print_str(" " + i64_to_str(v) + " ") }

type P struct {
    X i64
    N str
}

type Box[T any] struct {
    V T
    L []T
}

type Shape interface {
    Area() i64
}

func (p P) Area() i64 { return p.X }

type Pos struct {
    V i64
} invariant (p) p.V > 0

func say(k i64) i64 {
    show(k)
    return k
}

func sum(borrow xs []i64) i64
    requires len(xs) == 3
{
    return xs[0] + xs[1] + xs[2]
}

func wrap[T any](a T, b T) []T { return []T{a, b} }

func three() i64
    ensures result == 3
{
    a := []str{"a", "b", "c"}
    return len(a)
}

func main() i64 {
    a := []i64{1, 2, 3}
    show(sum(a))
    show(sum([]i64{4, 5, 6}))
    e := []str{}
    show(len(e))
    ps := []P{{X: 1, N: "x"}, P{X: 2, N: "y" + "z"}, {3, "w"}}
    print_str(ps[1].N + ps[2].N)
    g := [][]i64{{1, 2}, {}, {say(3)}}
    show(g[2][0] + len(g[1]))
    b := []u8{1, 255}
    show(b[1])
    f := []f64{1.5, 2}
    print_f64(f[0] + f[1])
    f3 := []f32{0.5,
        0.25,
    }
    print_f32(f3[1])
    w := wrap("p", "q")
    print_str(w[1])
    s := []Shape{P{X: 7, N: ""}, P{X: 8, N: ""}}
    show(s[1].Area())
    r := []Ref[P]{new(P{X: 9, N: ""}), nil}
    show(r[0].X)
    fs := []func(i64) i64{func(x i64) i64 { return x + 1 }, say}
    h := fs[0]
    show(h(4))
    bx := []Box[i64]{{V: 1, L: []i64{2}}}
    show(bx[0].V)
    ok := []bool{true, 1 < 0}
    if ok[0] && !ok[1] { print_str("ok") }
    if len([]i64{1}) == 1 { print_str("yes") }
    q := []Pos{{V: 1}}
    show(q[0].V)
    var m = []i64{1}
    var n = m
    push(mut n, 5)
    m[0] = 9
    show(n[0] + len(m))
    show(three())
    return 0
}

type G struct { P P } 

func table() []P {
    var out = []P{
        {X: 1, N: "a"},
        {X: 2, N: "b"},
        P{X: 3, N: "c"},
    }
    for len(out) < len([]i64{1, 2, 3, 4}) {
        push(mut out, P{X: 4, N: ""})
    }
    if len(out) == 0 { return []P{} }
    f := func(x i64) []i64 { return []i64{x} }
    push(mut out, P{X: f(1)[0], N: ""})
    return out
}

func t2(a i64) ([]i64, str) { return []i64{a}, "x" }
`, "6 15 0 yzw 3 3 255 3.50.250000q 8 9 5 1 okyes 1 2 3")
	refusals(t, "package main\n\ntype P struct {\n    X i64\n}\nfunc f(v i64) {\n    ", "\n}\nfunc main() i64 { return 0 }\n", [][2]string{
		{"x := []P{{X: 1}, P{X: 2}, {3}}\n    _ = x", ""},
		{`x := []i64{1, "a"}`, "element 1 of the slice"},
		{"x := []u8{1, 256}", "256"},
		{"x := []u8{v}", "element 0 of the slice"},
		{"x := []Ref[P]{P{X: 1}}", "element 0 of the slice"},
		{"x := []Ref[P]{{X: 1}}", "write the element out"},
		{"x := []P{{Y: 1}}", "Y"},
		{"x := []Nope{}", "Nope"},
		{"x := [1, 2]", "[]"},
		{"x := [3]i64{1, 2}", "expects either 0 or 3"},
		{"x := []i64{0: 1}", "E001"},
	})
}

func TestRangeLoops(t *testing.T) {
	runsWith(t, `package main

type S struct {
    Items []i64
    G [][]i64
}
type P struct { X i64  L []i64 }

func (mut s S) Add(v i64) { push(mut s.Items, v) }

func p(v i64) { print_str(i64_to_str(v) + " ") }

func sum(xs []i64) i64 {
    var t = 0
    for _, x := range xs { t += x }
    return t
}

func idx(xs []i64, want i64) i64
    ensures result >= -1 && result < len(xs)
{
    for i, x := range xs {
        if x == want { return i }
    }
    return -1
}

func double(mut xs []i64)
    ensures len(xs) == old(len(xs))
{
    for i, x := range xs
        invariant len(xs) == old(len(xs))
    {
        xs[i] = wrap_mul(x, 2)
    }
}

func fill(n i64) []i64 {
    print_str("once ")
    var out = []i64{}
    var i = 0
    for i < n { push(mut out, i)
        i++ }
    return out
}

func pre(xs []i64) []i64
    ensures len(result) == len(xs)
{
    var out = make([]i64, len(xs))
    var s = 0
    for i, x := range xs
        invariant i >= 0 && len(out) == len(xs)
        decreases len(xs) - i
    {
        s = wrap_add(s, x)
        out[i] = s
    }
    return out
}

func main() i64 {
    p(sum([]i64{1, 2, 3}))
    p(idx([]i64{4, 5, 6}, 6))
    var a = []i64{1, 2, 3}
    double(mut a)
    for i := range a { p(a[i]) }
    print_str("| ")
    for i, x := range fill(4) {
        if i == 1 { continue }
        if i == 3 { break }
        p(x)
    }
    var n = 0
    for range a { n++ }
    p(n)
    print_str("| live ")
    for i, x := range a {
        if i + 1 < len(a) { a[i + 1] = 100 + i }
        p(x)
    }
    print_str("| push ")
    for _, x := range a { push(mut a, x) }
    p(len(a))
    print_str("| replace ")
    for _, x := range a { a = []i64{}
        p(x) }
    var s = S{Items: []i64{1, 2}, G: [][]i64{{1, 2}, {3, 4}}}
    print_str("| field ")
    for _, x := range s.Items { s.Add(x) }
    p(len(s.Items))
    for i, x := range s.Items { s.Items[i] = x * 10 }
    p(sum(s.Items))
    for i, row := range s.G {
        for j, v := range s.G[i] { s.G[i][j] = v + row[j] }
    }
    for _, row := range s.G { for _, v := range row { p(v) } }
    var ps = []P{{X: 1, L: []i64{1}}, {X: 2}}
    for i, q := range ps { ps[i].X = q.X + 1
        ps[i].L = []i64{9, 9} }
    p(ps[1].X + len(ps[0].L))
    var b = []i64{1, 2}
    grow := func() { b = []i64{} }
    for _, x := range b { grow()
        p(x) }
    var range = 3
    for range > 0 { range -= 1 }
    p(range)
    for _, w := range []str{"x", "y"} { print_str(w) }
    fs := []func() i64{}
    for i := range fs { p(i) }
    return 0
}
`, "6 2 2 4 6 | once 0 2 3 | live 2 100 101 | push 6 | replace 2 100 101 2 100 101 | field 4 60 2 4 6 8 5 1 2 0 xy")
	runsWith(t, `package main

func p(v i64) { print_str(i64_to_str(v) + " ") }

type P struct {
    X i64
}

func each(xs []i64, f func(i64)) {
    for _, x := range xs { f(x) }
}

func gsum[T](xs []T, f func(T) i64) i64 {
    var t = 0
    for _, x := range xs { t = wrap_add(t, f(x)) }
    return t
}

func first(xs []str) str {
    for _, x := range xs { return x }
    return ""
}

func main() i64 {
    var t = 0 _ = t
    each([]i64{1, 2}, func(x i64) { p(x) })
    p(gsum([]P{{X: 1}, {X: 5}}, func(p P) i64 { return p.X }))
    var fs = []func() i64{}
    for i, w := range []str{"a", "bc"} {
        push(mut fs, func() i64 { return i + len(w) })
    }
    for _, f := range fs { p(f()) }
    run := func(xs []i64) i64 {
        var s = 0
        for i, x := range xs { s = s + x * i }
        return s
    }
    closureReplaces()
    p(run([]i64{5, 6, 7}))
    var refs = []Ref[P]{}
    push(mut refs, new(P{X: 3}))
    for i, r := range refs { refs[i].X = r.X + 1 }
    for _, r := range refs { p(r.X) }
    print_str(first([]str{"hi", "yo"}))
    m := map_keys(make(Map[str, i64]))
    for _, k := range m { print_str(k) }
    for i := range []i64{1, 2, 3} {
        for j := range []i64{1, 2} { if j == 1 { continue }
            p(i * 10 + j) }
    }
    for _, b := range str_to_bytes("az") { p(i64(b)) }
    return 0
}

func closureReplaces() {
    var xs = []i64{1, 2}
    g := func() { xs = []i64{} }
    var n = 0
    for _, x := range xs { g()
        n = wrap_add(n, x) }
    p(n)
}
`, "1 2 6 1 3 3 20 4 hi0 10 20 97 122")
	refusals(t, "package main\nfunc main() i64 {\n    var a = []i64{1}\n    var m = make(Map[str, i64])\n    var i i64 = 0\n    s := \"ab\"\n    _ = m\n    _ = i\n    _ = s\n    ", "\n    return 0\n}\n", [][2]string{
		{"for range a { }", ""},
		{"for _, x := range a { a = []i64{x} }", ""},
		{"for i, c := range s { }", "`range str_to_bytes(s)`"},
		{"for i := range 10 { }", "for i < n"},
		{"for k := range m { }", "`range map_keys(m)`"},
		{"for i = range a { }", "write `:=`"},
		{"for i := 0; i < 3; i++ { }", "a `for` header has only a condition"},
		{"for x in a { }", "for i, x := range xs"},
		{"for i, x := range a { x = 2 }", `immutable binding "x"`},
		{"for i, i := range a { }", `duplicate variable declaration "i"`},
		{"for i, x := range a { a[0] = 1\n a = []i64{} }", "run over a copy"},
		{"for i, x := range a\n invariant x > 0 { }", "`x` has no value in the loop's `invariant`"},
		{"for i, x := range a { }\n    print_i64(x)", `undefined variable "x"`},
	})
}

// The bounds of a range loop need no invariant from the user, in either prover.
func TestRangeLoopIsProven(t *testing.T) {
	src := `package main

type S struct {
    Items []i64
}
func maxOf(xs []i64) i64
    requires len(xs) > 0
    ensures forall i: i64 where i >= 0 && i < len(xs): xs[i] <= result
{
    var m = xs[0]
    for i, x := range xs
        invariant 0 <= i && i <= len(xs)
        invariant forall k: i64 where k >= 0 && k < i: xs[k] <= m
    {
        if x > m { m = x }
    }
    return m
}
func double(mut xs []i64)
    ensures len(xs) == old(len(xs))
{
    for i, x := range xs { xs[i] = wrap_mul(x, 2) }
}
func f(mut s S) i64 {
    var t = 0
    for _, x := range s.Items { if x == 3 { continue }
        t = wrap_add(t, x) }
    for i, _ := range s.Items { s.Items[i] = 0 }
    s.Items = []i64{1, 2}
    return t
}
func lit() i64
    ensures result == 3
{
    var n = 0
    for range []i64{1, 2, 3}
    { n = wrap_add(n, 1) }
    return len([]i64{1, 2, 3})
}
func main() i64 { return 0 }
`
	out, code := checkText(t, src, "--report")
	if code != 0 || !strings.Contains(out, "always ends: maxOf, double, f, lit, main") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !hasLiveNativeSilicon(t) {
		t.Skip("no live Viper")
	}
	out, code = checkText(t, src, "--viper", "--report")
	if code != 0 || !strings.Contains(out, "proven, for every call that returns: maxOf, double, f, lit") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestRangeMessagesUseTheNamesInTheSource(t *testing.T) {
	refusals(t, "package main\nfunc main() i64 { return 0 }\nfunc f(xs []i64) {\n    ", "\n}\n", [][2]string{
		{"for i, _ := range xs invariant i > 0 { }", "[E308_INVARIANT_UNPROVEN] loop invariant cannot be proved"},
	})
	out, _ := checkText(t, "package main\nfunc f(xs []i64) {\n    for i, _ := range xs invariant i > 0 { }\n}\nfunc main() i64 { return 0 }\n", "--json")
	if strings.Contains(out, "__s") || strings.Contains(out, "tmp__") {
		t.Errorf("an internal name shows: %s", out)
	}
	if !hasLiveNativeSilicon(t) {
		t.Skip("no live Viper")
	}
	out, _ = checkText(t, "package main\nfunc f(xs []i64) i64 {\n    var t = 0\n    for _, x := range xs { t = t + x }\n    return t\n}\nfunc main() i64 { return 0 }\n", "--viper")
	if !strings.Contains(out, "E311") || strings.Contains(out, "__s") || strings.Contains(out, "tmp__") {
		t.Errorf("want E311 without internal names: %s", out)
	}
}

func TestGoShapesInGno(t *testing.T) {
	dir := t.TempDir()
	src := `package main

type P struct {
    X i64
    L []i64
}

func Pick(i i64) i64
    requires i >= 0 && i < 3
{
    t := []i64{10, 20, 30}
    ps := []P{{X: 1, L: []i64{1, 2}}, {X: 2}}
    var s = t[i] + ps[0].L[1]
    for i, x := range t { s = s + x * i }
    return s
}
`
	if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runAionc(t, dir, "emit-gno", "p.ao")
	if code != 0 || !strings.Contains(out, "[]int64{10, 20, 30}") {
		t.Fatalf("exit %d %s\n%s", code, errOut, out)
	}
}

func TestFmtKeepsGoShapes(t *testing.T) {
	src := `package main

type P struct {
    X i64
}

func main() i64 {
    var g = [][]i64{{1, 2}, {}}
    ps := []P{{X: 1}, P{X: 2}}
    g[0][1] = 3
    for i, row := range g {
        for range row {
            print_i64(i + ps[0].X)
        }
    }
    return 0
}
`
	dir := t.TempDir()
	file := filepath.Join(dir, "p.ao")
	if err := os.WriteFile(file, []byte(strings.NewReplacer("{1, 2}", "{ 1,2 }", "P{{", "P{ {", "    ", "  ").Replace(src)), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := runAionc(t, dir, "fmt", "p.ao"); code != 0 || out != src {
		t.Fatalf("exit %d %s\n%s", code, errOut, out)
	}
}

func TestEditorSeesGoShapes(t *testing.T) {
	code := `package main

type P struct {
    X i64
}

func main() i64 {
    var ps = []P{{X: 1}, {X: 2}}
    for at, item := range ps
        invariant at >= 0
    {
        ps[at].X = item.X + at
    }
    return ps[0].X
}
`
	dir := t.TempDir()
	path := filepath.Join(dir, "p.ao")
	if err := os.WriteFile(path, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := pathToURI(path)
	h := startTestLSP(t, dir)
	h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": uri, "languageId": "aion", "version": 1, "text": code},
	})
	for _, c := range []struct {
		at    string
		edits int
	}{{"at, item", 4}, {"item :=", 2}, {"ps = ", 4}, {"X i64", 6}} {
		var edit *LSPWorkspaceEdit
		_ = json.Unmarshal(h.call("textDocument/rename", map[string]any{
			"textDocument": map[string]any{"uri": uri}, "position": findPosInText(t, code, c.at), "newName": "fresh",
		}), &edit)
		if edit == nil || len(edit.Changes[uri]) != c.edits {
			t.Errorf("rename of %q: want %d edits, got %+v", c.at, c.edits, edit)
		}
	}
	hover := string(h.call("textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": uri}, "position": findPosInText(t, code, "item.X"),
	}))
	if !strings.Contains(hover, "item") || !strings.Contains(hover, "P") || strings.Contains(hover, "tmp__") {
		t.Errorf("hover: %s", hover)
	}
}
