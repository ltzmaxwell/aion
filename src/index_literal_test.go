package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// literalForms is a program that uses values right after literals. «…» stands around each literal:
// nothing, or parentheses.
const literalForms = `package main

type P struct {
    X i64
    L []i64
}
type Pair[T] struct {
    A T
    B T
}

func (p P) Get() i64 { return p.X }

func Text() str {
    return «"abcdef"»[1:4][1:] + «"abc"»[:1] + «"abc"»[2:] + «"xyz"»[:]
}

func Values() []i64 {
    return []i64{
        i64(«"abc"»[1]),
        -i64(«"a"»[0]),
        «[]i64{1, 2}»[1],
        len(«[]i64{1, 2, 3}»[1:]),
        «[][]i64{{1, 2}, {3}}»[0][1],
        «[]P{{X: 4}}»[0].X,
        «P{X: 5}».X,
        «P{X: 6}».Get(),
        «P{L: []i64{6, 7}}».L[1],
        «Pair[i64]{A: 1, B: 8}».B,
        «[]Pair[i64]{{A: 9, B: 1}}»[0].A,
        «make([]i64, 3)»[1],
        len(«make([]i64, 3)»[1:]),
        «new(P{X: 11})».X,
    }
}

func Headers() i64 {
    var n = 0
    if «"abc"»[1:2] == "b" && "c" == «"abc"»[2:] && «[]i64{1}»[0] == 1 { n = 1 }
    for _, v := range «[]i64{1, 13}»[1:] { n = n * 100 + v }
    for n < «[]i64{0, 200}»[1] { n++ }
    switch «"abc"»[0:1] {
    case "a": n = n * 10 + 4
    default: n = 0
    }
    if (P{X: 1}).X == 1 && (Pair[i64]{A: 1, B: 2}).B == 2 { n++ }
    for (P{X: n}).X < 2010 { n++ }
    switch (P{X: n}).X { case 2010: n = n + 5 }
    return n
}

func Pick(i i64) i64
    requires i >= 0 && i < 3
{
    return []i64{10, 20, 30}[i] + i64(«"abc"»[i])
}
`

const literalFormsMain = `
func main() i64 {
    print_str(Text())
    for _, v := range Values() { print_str(" " + i64_to_str(v)) }
    print_str(" " + i64_to_str(Headers()) + " " + i64_to_str(Pick(1)))
    return 0
}
`

func TestValueRightAfterALiteral(t *testing.T) {
	plain := strings.NewReplacer("«", "", "»", "").Replace(literalForms)
	paren := strings.NewReplacer("«", "(", "»", ")").Replace(literalForms)
	want := "cdacxyz 98 -97 2 2 2 4 5 6 7 8 9 0 2 11 2015 118"
	runsWith(t, plain+literalFormsMain, want)
	runsWith(t, paren+literalFormsMain, want)
	dir := t.TempDir()
	var gno [2]string
	for i, src := range []string{plain, paren} {
		if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, errOut, code := runAionc(t, dir, "check", "p.ao"); code != 0 {
			t.Fatalf("check: exit %d %s%s", code, out, errOut)
		}
		out, errOut, code := runAionc(t, dir, "emit-gno", "p.ao")
		if code != 0 {
			t.Fatalf("emit-gno: exit %d %s", code, errOut)
		}
		gno[i] = out
	}
	if gno[0] != gno[1] {
		t.Errorf("emit-gno differs:\n%s\nwith parentheses:\n%s", gno[0], gno[1])
	}
	if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte(plain), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := runAionc(t, dir, "fmt", "p.ao"); code != 0 || out != plain {
		t.Errorf("fmt: exit %d %s\n%s", code, errOut, out)
	}
}

func TestValueAfterALiteralIsChecked(t *testing.T) {
	refusals(t, "type P struct { X i64 }\nfunc main() i64 {\n    x := ", "\n    _ = x\n    return 0\n}\n", [][2]string{
		{`1[0]`, "cannot index value of type i64"},
		{`1.5[0]`, "cannot index value of type f32"},
		{`true[0]`, "cannot index value of type bool"},
		{`nil.X`, "cannot access field"},
		{`"a"(2)`, "cannot call a value of type str"},
		{`"a".X`, "cannot access field"},
		{`"a"?`, `unexpected token "?"`},
		{`P{X: 1}.Y`, "Y"},
		{`P{X: 1}[0]`, "cannot index value of type P"},
	})
}

// The next line never changes the value above it.
func TestNextLineAfterAValue(t *testing.T) {
	const br = "a line that starts with `[` does not continue the line above"
	refusals(t, "func g() []i64 { return []i64{1} }\nfunc main() i64 {\n    y := \"abc\"\n    x := ", "\n    _ = x\n    _ = y\n    return 0\n}\n", [][2]string{
		{"\"abc\"\n    [1:2]", br},
		{"\"abc\" // c\n\n    [1]", br},
		{"y\n    [1]", br},
		{"(y)\n    [1]", br},
		{"g()\n    [0]", br},
		{"[]i64{1}\n    [0]", br},
		{"len(y\n    [1:])", br},
		{"\"abc\"[\n    1:\n    2]", ""},
		{"[]i64{\n    1,\n    2,\n    }[1]", ""},
	})
	runsWith(t, `type P struct {
    A str
    B []i64
}

func say(s str) str {
    print_str(s)
    return s
}

func (p P) hi() {
    print_str(p.A)
}

func main() i64 {
    x := "a"
    (say("b"))
    y := x
    (say("c"))
    z := []i64{1}
    []P{P{A: "h"}}[0].hi()
    p := P{
        "d"
        []i64{4}
    }
    print_str(x + y + p.A + i64_to_str(len(z) + p.B[0]))
    return 0
}
`, "bchaad5")
}

func TestStructLiteralBeforeABody(t *testing.T) {
	const paren = "{…}` needs parentheses here"
	refusals(t, `type P struct { X i64  L []i64 }
type Q struct { X i64 }
type Two[A, B] struct { F A  S B }
func g(p Q) bool { return p.X == 1 }
func main() i64 {
    var q = Q{X: 1}
    var on = true
`, "\n    q.X = 2\n    on = false\n    _ = q\n    _ = on\n    return 0\n}\n", [][2]string{
		{`if P{X: 1}.X == 1 { return 1 }`, "`P" + paren},
		{`if Q{7}.X == 7 { return 1 }`, "`Q" + paren},
		{`if q == Q{X: 1} { return 1 }`, "`Q" + paren},
		{`if q == Q{} { return 1 }`, "`Q" + paren},
		{`if Q{} == q { return 1 }`, "`Q" + paren},
		{"if q == Q{\n    X: 1} { return 1 }", "`Q" + paren},
		{`if Two[i64, str]{F: 1, S: "a"}.F == 1 { return 1 }`, "`Two[i64, str]" + paren},
		{`if Two[[]i64, i64]{F: []i64{1}, S: 1}.S == 1 { return 1 }`, "`Two[[]i64, i64]" + paren},
		{`for P{X: 1}.X == 2 { return 1 }`, "`P" + paren},
		{`for i := range P{L: []i64{4}}.L { return i }`, "`P" + paren},
		{`switch P{X: 1}.X { case 1: return 1 }`, "`P" + paren},
		{`match Q{X: 1} { _ => { return 1 } }`, "`Q" + paren},
		{`with v := Q{X: 1} { return v.X }`, "`Q" + paren},
		{`if (P{X: 1}).X == 1 { return 1 }`, ""},
		{`if g(Q{X: 1}) && []Q{{X: 1}}[0].X == 1 { return 1 }`, ""},
		{`for i := range (P{L: []i64{4}}).L { return i }`, ""},
		{`switch (P{X: 1}).X { case 1: return 1 }`, ""},
		{`if on {}`, ""},
		{`if on {} else { return 1 }`, ""},
		{`switch q.X { default: return 1 }`, ""},
		{"var n = 3\n    switch n { default: return 1 }", ""},
	})
}
