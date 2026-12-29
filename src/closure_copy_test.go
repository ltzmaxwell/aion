package main

import (
	"strings"
	"testing"
)

const copyHelpers = `package main

type S struct { F func() i64  N i64 }
type C struct { N i64 }
type I interface { Get() i64  Up() }
type E enum { No, Yes(func() i64) }

func (s mut S) up(q scoped func() i64) i64 { s.N = 9 return q() }
func (s mut S) set(q func() i64) { s.F = q }
func (s S) run() i64 { return s.F() }
func (c C) Get() i64 { return c.N }
func (c mut C) Up() { c.N = c.N + 1 }
func ap(q scoped func() i64) i64 { return q() }
func ap2(q scoped func() i64, r scoped func() i64) i64 { x := q() return x + r() }
func plain(q func() i64) i64 { return q() }
func same(q func() i64) func() i64 { return q }
func made(q scoped func() func() i64) func() i64 { return q() }
func bump(mut a i64) { a = a + 1 }
func bump_run(mut a i64, q scoped func() i64) i64 { a = a + 1 return q() }
func old_of(mut a i64) func() i64 { old := a return func() i64 { return old } }
func each(q scoped func() i64) i64 { q() return q() }
func put(q func() i64, p func(func() i64) i64) i64 { return p(q) }
type K struct { Put func(func() i64) i64 }
type A struct { B Ref[B]  N i64 }
type B struct { A Ref[A]  F func() i64 }
type T struct { F func() i64  M Mutex[func() i64] }
func (t T) Flush() i64 { mutex_set(t.M, t.F) return 0 }
type P struct { Put func(func() i64) i64  Mk func() func() i64 }
func pass(x P) i64 { return x.Put(x.Mk()) }
func put2(q func() i64, mk func() func(func() i64) i64) i64 { p := mk() return p(q) }
func wrap(q func() i64) A { return A{B: new(B{A: nil, F: q}), N: 1} }
func add(mut fs []func() i64, q func() i64) { push(mut fs, q) }
func later(q func() i64) i64 { return thread_spawn(q) }
func two() (i64, i64) { return 3, 4 }
func opt(b bool) Option[i64] { if b { return Option[i64].Some(1) } return Option[i64].None }
func twice[T any](x T) T { var y = x  g := func() T { return y } y = x return g() }
`

const copyChanged = "E320_CLOSURE_COPY_CHANGED"

func TestClosureCopyChanged(t *testing.T) {
	var cases [][2]string
	for _, body := range []string{
		"g := func() i64 { return v }\nv = 2\nprint_i64(g())",
		"g := func() i64 { return v }\nv++\nh := g\nprint_i64(h())",
		"g := func() i64 { return v }\nbump(mut v)\nprint_i64(g())",
		"g := func() i64 { return xs[0] }\nxs[0] = 2\nprint_i64(g())",
		"g := func() i64 { return len(xs) }\npush(mut xs, 2)\nprint_i64(g())",
		"g := func() i64 { return s.N }\ns.N = 2\nprint_i64(g())",
		"g := func() i64 { return s.N }\nwith mut w := s { w.N = 5 }\nprint_i64(g())",
		"var o i64 = 0\ng := func() i64 { return v }\nv, o = two()\nprint_i64(g())",
		"var r = new(C{N: 1})\ng := func() i64 { return r.N }\nr = new(C{N: 2})\nprint_i64(g())",
		// a loop
		"var fs = []func() i64{}\nfor v < 4 { push(mut fs, func() i64 { return v }) v++ }\nfor _, f := range fs { print_i64(f()) }",
		"var g = func() i64 { return 0 }\nfor v < 4 { print_i64(g()) g = func() i64 { return v } v++ }",
		"for v < 4 { _ = later(func() i64 { return v }) v++ }",
		// another closure writes it
		"g := func() i64 { return v }\nw := func() i64 { v = v + 1 return v }\nprint_i64(w() + g())",
		"print_i64(ap2(func() i64 { v = v + 1 return v }, func() i64 { return v }))",
		"print_i64(bump_run(mut v, func() i64 { return v }))",
		"print_i64(s.up(func() i64 { return s.N }))",
		"g := func() i64 { return v }\nh := func() i64 { return g() }\nv = 2\nprint_i64(h())",
		// it sits in something else
		"s.F = func() i64 { return v }\nv = 2\nprint_i64(s.run())",
		"s.set(func() i64 { return v })\nv = 2\nprint_i64(s.F())",
		"var fs = []func() i64{}\nadd(mut fs, func() i64 { return v })\nv = 2\nprint_i64(fs[0]())",
		"e := E.Yes(func() i64 { return v })\nv = 2\nmatch e { No => {} Yes(f) => { print_i64(f()) } }",
		"g := same(func() i64 { return v })\nv = 2\nprint_i64(g())",
		"g := made(func() func() i64 { return func() i64 { return v } })\nv = 2\nprint_i64(g())",
		"var g = func() i64 { return 0 }\n_ = ap(func() i64 { g = func() i64 { return v } return 1 })\nv = 2\nprint_i64(g())",
		"r := new(S{F: func() i64 { return v }, N: 1})\nv = 2\nprint_i64(r.F())",
		"a := wrap(func() i64 { return v })\nv = 2\nprint_i64(a.B.F())",
		"for v < 3 { with mut w := s { w.F = func() i64 { return v }\nbreak } }\nv = 2\nprint_i64(s.F())",
		"for v < 3 { v++\nwith mut w := s { w.F = func() i64 { return v }\ncontinue } }\nprint_i64(s.F())",
		// a closure puts it there
		"r := new(S{F: func() i64 { return 0 }, N: 1})\nfill := func() i64 { var k = r\nk.F = func() i64 { return v }\nreturn 0 }\n_ = fill()\nv = 2\nprint_i64(r.F())",
		"r := new(S{F: func() i64 { return 0 }, N: 1})\n_ = ap(func() i64 { var k = r\nk.F = func() i64 { return v }\nreturn 0 })\nv = 2\nprint_i64(r.F())",
		"m := make(Mutex[func() i64], func() i64 { return 0 })\n_ = put(func() i64 { return v }, func(q func() i64) i64 { mutex_set(m, q) return 0 })\nv = 2\nprint_i64(mutex_get(m)())",
		"m := make(Mutex[func() i64], func() i64 { return 0 })\nx := K{Put: func(q func() i64) i64 { mutex_set(m, q) return 0 }}\n_ = x.Put(func() i64 { return v })\nv = 2\nprint_i64(mutex_get(m)())",
		"k := func(q func() i64) i64 { return thread_spawn(q) }\n_ = k(func() i64 { return v })\nv = 2",
		"var fs = []func() i64{}\n_ = each(func() i64 { v++\npush(mut fs, func() i64 { return v })\nreturn 0 })\nprint_i64(fs[0]())",
		"var fs = []func() i64{}\nw := func() i64 { v++\npush(mut fs, func() i64 { return v })\nreturn 0 }\n_ = w()\n_ = w()\nprint_i64(fs[0]())",
		"mk := func() func() i64 { return func() i64 { return v } }\nh := func() func() i64 { return mk() }\ng := h()\nv = 2\nprint_i64(g())",
		"m := make(Mutex[func() i64], func() i64 { return 0 })\nt := T{F: func() i64 { return v }, M: m}\n_ = t.Flush()\nv = 2\nprint_i64(mutex_get(m)())",
		"m := make(Mutex[func() i64], func() i64 { return 0 })\nx := P{Put: func(q func() i64) i64 { mutex_set(m, q) return 0 }, Mk: func() func() i64 { return func() i64 { return v } }}\n_ = pass(x)\nv = 2\nprint_i64(mutex_get(m)())",
		"m := make(Mutex[func() i64], func() i64 { return 0 })\nmk := func() func() i64 { inner := func() i64 { return v }\nreturn func() i64 { mutex_set(m, inner) return 0 } }\nk := mk()\n_ = k()\nv = 2\nprint_i64(mutex_get(m)())",
		"m := make(Mutex[func() i64], func() i64 { return 0 })\n_ = put2(func() i64 { return v }, func() func(func() i64) i64 { return func(q func() i64) i64 { mutex_set(m, q) return 0 } })\nv = 2\nprint_i64(mutex_get(m)())",
		// an unknown closure may write what this one writes
		"set := func() i64 { v = 5 return 0 }\nl := func() i64 { h := func() i64 { return v }\nv = v + 0\n_ = set()\nreturn h() }\nprint_i64(l())",
		"l := func(set scoped func() i64) i64 { h := func() i64 { return v }\nv = v + 0\n_ = set()\nreturn h() }\nprint_i64(l(func() i64 { v = 5 return 0 }))",
		// it runs at the return
		"g := func() i64 { return v }\ndefer print_i64(g())\nv = 2",
		"_ = later(func() i64 { return v })\nv = 2",
		// a branch, `?`-like values and generics
		"var g = func() i64 { return 0 }\nif v > 0 { g = func() i64 { return v } }\nv = 2\nprint_i64(g())",
		"g := func() i64 { return v }\nif v > 5 { v = 2 }\nprint_i64(g())",
		"g := func() i64 { return v }\nv = opt(true) ?? 4\nprint_i64(opt(false) ?? g())",
		"print_i64(twice(4))",
		"var g = func() i64 { return 1 }\ng = func() i64 { return g() + 1 }\nprint_i64(g())",
	} {
		cases = append(cases, [2]string{body, copyChanged})
	}
	for _, body := range []string{
		"g := func() i64 { return v }\nprint_i64(g())\nv = 2",
		"v = 2\ng := func() i64 { return v }\nprint_i64(g())",
		"print_i64(ap(func() i64 { return v }))\nv = 2",
		"print_i64(plain(func() i64 { return v }))\nv = 2",
		"for v < 4 { g := func() i64 { return v }\nprint_i64(g())\nv++ }",
		"for v < 4 { old := v\n_ = later(func() i64 { return old })\nv++ }",
		"var fs = []func() i64{}\nfor i, x := range xs { push(mut fs, func() i64 { return i + x }) }\nfor _, f := range fs { print_i64(f()) }",
		"var fs = []func() i64{}\nfor v < 4 { var i = v\ni++\npush(mut fs, func() i64 { return i })\nv++ }\nfor _, f := range fs { print_i64(f()) }",
		"var g = func() i64 { return v }\nprint_i64(g())\nv = 2\ng = func() i64 { return v }\nprint_i64(g())",
		"g := func() i64 { return v }\nif v > 5 { v = 2 } else { print_i64(g()) }",
		"w := func() i64 { v = v + 1 return v }\nprint_i64(w())\nv = 5\nprint_i64(w())",
		"var r = new(C{N: 1})\ng := func() i64 { return r.N }\nr.N = 2\nprint_i64(g())",
		"var x I = new(C{N: 1})\ng := func() i64 { return x.Get() }\nx.Up()\nprint_i64(g())",
		"defer print_i64(ap(func() i64 { return v }))\nv = 2",
		"g := old_of(mut v)\nv = 2\nprint_i64(g())",
		"mk := func() func() i64 { old := v\nreturn func() i64 { return old } }\ng := mk()\nv = 2\nprint_i64(g())",
		"var g1 = func() i64 { return 0 }\nvar g2 = func() i64 { return 0 }\nl := func() i64 { g1 = g2\ng2 = func() i64 { return v }\nreturn 0 }\n_ = l()\nv = 2\nprint_i64(g1())",
		"f := plain\nprint_i64(f(func() i64 { return v }))\nv = 2",
		"t := T{F: func() i64 { return v }, M: make(Mutex[func() i64], func() i64 { return 0 })}\nprint_i64(t.F())\nv = 2",
		"h := func(q func() i64) i64 { return q() }\nprint_i64(h(func() i64 { return v }))\nv = 2",
		"g := func() i64 { return v }\nif v > 5 { defer print_i64(g())\nreturn }\nv = 2",
		"var fs = []func() i64{}\nw := func() i64 { v++\npush(mut fs, func() i64 { return v })\nreturn 0 }\n_ = w()\nprint_i64(fs[0]())",
		"g := func() i64 { v := 3 return v }\nv = 2\nprint_i64(g())",
		"g := func(v i64) i64 { return v }\nv = 2\nprint_i64(g(v))",
		"s.F = func() i64 { return v }\nprint_i64(s.F())\ns.N = v\nv = 2\nprint_i64(s.N)",
	} {
		cases = append(cases, [2]string{body, ""})
	}
	for _, c := range cases {
		c := c
		t.Run("", func(t *testing.T) {
			t.Parallel()
			refusals(t, copyHelpers+"\nfunc main() {\nvar v i64 = 1\nvar xs = []i64{1}\nvar s = S{F: func() i64 { return 0 }, N: 1}\n_ = v\n_ = xs\n_ = s\n", "\n}\n", [][2]string{c})
		})
	}
}

// The caller sees what a `mut` parameter holds, and a defer runs after the result is made.
func TestClosureCopyLeavesTheFunction(t *testing.T) {
	refusals(t, "package main\n", "\nfunc main() {}\n", [][2]string{
		{"func f(mut fs []func() i64) { var v = 1\npush(mut fs, func() i64 { return v })\nv = 2 }", copyChanged},
		{"func f(mut fs []func() i64) { var v = 1\nv = 2\npush(mut fs, func() i64 { return v }) }", ""},
		{"func f(mut a i64) func() i64 { return func() i64 { return a } }", `this closure copies "a", which the caller can change after the call`},
		{"func f(mut a i64) func() i64 { a = 2\nold := a\nreturn func() i64 { return old } }", ""},
		{"func f(mut a i64) i64 { g := func() i64 { return a }\nreturn g() }", ""},
		{"func f(mut a i64) func() i64 { mk := func() func() i64 { old := a\nreturn func() i64 { return old } }\nreturn mk() }", ""},
		{"func f(mut fs []func() i64, mut a i64) { push(mut fs, func() i64 { return a }) }", copyChanged},
		{"type D struct { n i64 }\nfunc (d mut D) f() func() i64 { return func() i64 { return d.n } }", copyChanged},
		{"type D struct { n i64 }\nfunc (d D) f() func() i64 { return func() i64 { return d.n } }", ""},
		{"func f(mut a i64) { _ = thread_spawn(func() i64 { return a }) }", copyChanged},
		{"func f() func() i64 { var v = 1\ndefer v = 2\nreturn func() i64 { return v } }", copyChanged},
		{"func f() func() i64 { var v = 1\nif v > 1 { return func() i64 { return v } }\nv = 2\nreturn func() i64 { return v } }", ""},
	})
}

func TestClosureCopyMessage(t *testing.T) {
	out, code := checkText(t, "package main\nfunc main() {\n    var v = 1\n    if v > 0 {\n        var v = 2\n        g := func() i64 { return v }\n        v = 3\n        print_i64(g())\n    }\n}\n")
	want := `p.ao:7:9: [E320_CLOSURE_COPY_CHANGED] "v" changes here, but the closure made on line 6 copied it before and can still run with the old value`
	if code == 0 || !strings.Contains(out, want) {
		t.Errorf("exit %d, got\n%s\nwant\n%s", code, out, want)
	}
}

// A package is judged on its own, not in each program that uses it.
func TestClosureCopyInAPackage(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"aion.mod":    "module demo\n",
		"lib/lib.ao":  "package lib\n\nfunc Twice[T any](x T) T {\n    var y = x\n    g := func() T { return y }\n    y = x\n    return g()\n}\n",
		"app/main.ao": "package main\n\nimport \"demo/lib\"\n\nfunc main() { print_i64(lib.Twice(2)) }\n",
		"lib/use.ao":  "package lib\n\nfunc Use() i64 { return Twice(3) }\n",
	})
	if out, errs, code := runAionc(t, dir, "check", "lib"); code == 0 || !strings.Contains(out+errs, copyChanged) {
		t.Errorf("exit %d, want E320 for the package itself\n%s%s", code, out, errs)
	}
}
