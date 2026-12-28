package main

import (
	"strings"
	"testing"
)

// A function type with several results, and a method or a function used as a value.
func TestFunctionValues(t *testing.T) {
	for name, c := range map[string][2]string{
		"several results": {"5007 1003 62 21bigtrue 2small 10two hey! 8914", `package main

type P struct { n i64 }
func (p P) Two(k i64) (i64, str) { return p.n + k, "two" }
func divmod(a i64, b i64) (i64, i64) { return a / b, a % b }
func apply(f func(i64, i64) (i64, i64), a i64) i64 {
    q, r := f(a, 10)
    return q * 1000 + r
}
func through(f func(i64, i64) (i64, i64)) (i64, i64) { return f(20, 3) }
func give(k i64) func(i64) (i64, str, bool) {
    return func(x i64) (i64, str, bool) {
        if x > 5 { return x * k, "big", true }
        return x, "small", false
    }
}
func gen[T](f func(T) (T, i64), v T) T { a, b := f(v) if b > 1 { return a } return v }
type H struct { f func(i64) (i64, i64) }
func plain(x i64) (i64) { return x }
func one(f func(i64) (i64)) i64 { return f(4) }

func main() i64 {
    print_i64(apply(divmod, 57)) print_str(" ")
    print_i64(apply(func(a i64, b i64) (i64, i64) { return divmod(b, a - 50) }, 57)) print_str(" ")
    a, b := through(divmod)
    print_i64(a) print_i64(b) print_str(" ")
    g := give(3)
    var x i64 = 0
    var s = ""
    var ok = false
    x, s, ok = g(7)
    print_i64(x) print_str(s)
    if ok { print_str("true") }
    print_str(" ")
    x, s, _ = g(2)
    print_i64(x) print_str(s) print_str(" ")
    p := P{n: 4}
    t := p.Two
    n, w := t(6)
    print_i64(n) print_str(w) print_str(" ")
    print_str(gen(func(v str) (str, i64) { return v + "!", 2 }, "hey")) print_str(" ")
    h := H{f: func(v i64) (i64, i64) { return v, v + 1 }}
    c, d := h.f(8)
    print_i64(c) print_i64(d)
    fs := []func(i64) (i64, i64){h.f}
    e, _ := fs[0](1)
    print_i64(e)
    print_i64(one(plain))
    g(1)
    return 0
}
`},
		"methods": {"8566s7|555ok42", `package main

type C struct { n i64 }
func (c C) add(k i64) i64 { return c.n + k }
func (c C) show() { print_i64(c.n) }
func (c mut C) inc() { c.n += 1 }

type R struct { v i64 }
func (r Ref[R]) get() i64 { return r.v }
func (r mut Ref[R]) add(k i64) i64 { r.v += k return r.v }

type G interface { get() i64 }
type Box[T] struct { x T }
func (b Box[T]) same(y T) bool { return b.x == y }

func apply(f func(i64) i64, v i64) i64 { return f(v) }
func run(f func()) { f() }
func start() C { print_str("s") return C{n: 7} }

func main() i64 {
    var c = C{n: 5}
    f := c.add
    s := c.show
    c.inc()
    print_i64(f(3))
    s()
    c.show()
    run(c.show)
    run(start().show)
    print_str("|")
    r := new(R{v: 1})
    g := r.get
    h := r.add
    print_i64(h(4))
    print_i64(g())
    var i0 G = r
    i := i0
    j := i.get
    print_i64(j())
    b := Box[str]{x: "a"}
    if b.same("a") && !apply_s(b.same, "b") { print_str("ok") }
    xs := []C{C{n: 1}, C{n: 2}}
    print_i64(apply(xs[1].add, 40))
    return 0
}
func apply_s(f func(str) bool, v str) bool { return f(v) }
`},
		"method keeps a copy": {"102 29425050", `package main
type C struct { n i64 }
func (c C) get() i64 { return c.n }
func (c Ref[C]) load() i64 { return c.n }
func inc(mut c C) i64 { c.n += 1 return c.n }
func both(f func() i64, k i64) i64 { return f() * 100 + k }
type H struct { f func() i64 }
func hold(c C) H { return H{f: c.get} }
func pick(b bool, c C, d C) func() i64 { if b { return c.get } return d.get }
func main() i64 {
    var c = C{n: 1}
    print_i64(both(c.get, inc(mut c)))
    print_str(" ")
    h := hold(c)
    print_i64(h.f())
    print_i64(pick(false, c, C{n: 9})())
    fs := []func() i64{c.get, h.f}
    print_i64(fs[0]() + fs[1]())
    var g = c.get
    c.n = 50
    print_i64(g())
    g = c.get
    print_i64(g())
    print_i64(thread(c.get))
    return 0
}
func thread(f func() i64) i64 { t := thread_spawn(f) return thread_join(t) }
`},
	} {
		t.Run(name, func(t *testing.T) { runsWith(t, c[1], c[0]) })
		if out, d := formatAionSource(name, c[1]); d != nil || strings.Contains(out, ")(i64") {
			t.Errorf("%s: fmt: %v\n%s", name, d, out)
		}
	}
}

func TestFunctionValuesRefused(t *testing.T) {
	const head = "package main\ntype P struct { n i64 }\nfunc (mut p P) inc() { p.n += 1 }\nfunc dm(a i64, b i64) (i64, i64) { return a / b, a % b }\nfunc app[T](f func(i64, i64) T) T { return f(7, 2) }\nfunc take(f func(i64, i64) (i64, str)) { }\n" +
		"type E struct { }\nfunc (e E) Error() str { return \"\" }\nfunc fails(a i64) (i64, E) { return a, E{} }\n"
	for body, want := range map[string]string{
		"g := dm\n x := g(1, 2)":                    "g returns 2 values; take them with `a, b := g(...)`",
		"g := dm\n a, b, c := g(1, 2)":              "3 variables for \"g\"",
		"x := app(dm)":                              "a type parameter of app cannot stand for the several results (i64, i64)",
		"take(dm)":                                  "cannot assign func(i64, i64) (i64, i64) to func(i64, i64) (i64, str)",
		"g := func() (i64, i64) { return 1 }":       "closure returns 2 value(s), got 1",
		"g := func() (i64, i64) { return 1, 2, 3 }": "closure returns 2 value(s), got 3",
		"var p = P{n: 1}\n g := p.inc":              "method inc changes its receiver",
		"g := fails\n g(1)":                         "the error in this value ((i64, E)) is dropped",
		"p := P{n: 1}\n g := p.nope":                "struct \"P\" has no field \"nope\"",
	} {
		if d := r3Diag(head + "func main() i64 {\n" + body + "\n return 0\n}\n"); d == nil || !strings.Contains(messageText(d.Message), want) {
			t.Errorf("%s:\ngot  %v\nwant %s", body, d, want)
		}
	}
}

func TestFunctionValuesAcrossPackages(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{"aion.mod": "module demo\n", "lib/lib.ao": `package lib

type P struct { N i64 }

func (p P) Get() i64 { return p.N }
func (p P) low(k i64) (i64, str) { return p.N - k, "low" }
func (p P) Low() func(i64) (i64, str) { return p.low }

func Split(s str) (str, i64) { return s + "/", len(s) }
func Each(xs []str, f func(str) (str, i64)) str {
    var out = ""
    for _, x := range xs {
        a, n := f(x)
        out = out + a + i64_to_str(n)
    }
    return out
}
`, "main_test.ao": `package main

import "lib"
import "std/testing"

func test_all() {
    assert(lib.Each([]str{"a", "bcd"}, lib.Split) == "a/1bcd/3", "each")
    k := 4
    assert(lib.Each([]str{"a"}, func(s str) (str, i64) { return s + s, k }) == "aa4", "closure")
    g := lib.P{N: 7}.Low()
    n, s := g(2)
    assert(n == 5 && s == "low", "low")
    p := lib.P{N: 7}
    h := p.Get
    assert(h() == 7, "get")
}
`})
	out, errs, code := runAionc(t, dir, "test", "main_test.ao")
	if code != 0 || !strings.Contains(out+errs, "0 leaks") {
		t.Errorf("exit %d\n%s%s", code, out, errs)
	}
}
