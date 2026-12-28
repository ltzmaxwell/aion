package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const assignTypes = `package main

type N struct { v i64  next Ref[N] }
type P struct { x i64  y str }
type T struct { rows [][]str  p P }
enum E { A(i64)  C }

func itoa(n i64) str {
    if n < 10 { return "0123456789"[n:n + 1] }
    return itoa(n / 10) + itoa(n % 10)
}
func two(a i64) (i64, str) { return a + 1, "t" + itoa(a) }
func may(a i64) Option[i64] { return Option[i64].Some(a) }
`

// `x op= v` computes v first and reads x after it, as Go's compiler does (SPEC §3.5).
func TestAssignOperators(t *testing.T) {
	runsWith(t, assignTypes+`
func try() Option[i64] {
    var n = 10
    f := func() Option[i64] { n = 15
        return may(1) }
    n += f()?
    n = n + (f() ?? 0)
    return Option[i64].Some(n)
}

func main() {
    var n = 10
    f := func() i64 { n = 15
        return 1 }
    n += f()
    print_i64(n)
    n = 10
    n = n + f()
    print_i64(n)
    print_i64(try() ?? 0)
    n = 10
    n *= 3
    n /= 4
    n %= 5
    n <<= 4
    n |= 3
    n &= 18
    n ^= 5
    n >>= 1
    n -= 1
    print_i64(n)

    var x = new(N{v: 1, next: nil})
    y := new(N{v: 2, next: nil})
    x0 := x
    h := func() i64 { x = y
        return 100 }
    x.v += h()
    print_i64(x0.v)
    print_i64(y.v)

    var xs = []i64{10, 20}
    var i = 0
    g := func() i64 { xs[0] = 50
        i = 1
        return 1 }
    xs[i] += g()
    print_i64(xs[0])
    print_i64(xs[1])
    var s = "a"
    e := func() str { s = "b"
        return "c" }
    s += e()
    print_str(s)
    var u u8 = 200
    u |= 7
    print_i64(u)
}
`, "161117"+"2"+"1102"+"5120bc207")
}

// Everything is computed first; then the values are stored from left to right (SPEC §4.3).
func TestAssignSeveral(t *testing.T) {
	const src = assignTypes + `
func arm(e E) i64 {
    var a = 1
    var b = 2
    match e {
        A(i) => a, b = b, i,
        C => a, b = b, a,
    }
    match e { E.A(i) => a, b = a, b + i, _ => { } }
    return a * 10 + b
}

func try() Option[i64] {
    var n = 10
    var m = 1
    n, m = m + may(5)?, n
    return Option[i64].Some(n * 100 + m)
}

func late(mut xs []str) i64 {
    var a = 1
    var b = 2
    defer print_str(xs[0] + itoa(a) + itoa(b))
    defer a, b = b, a
    defer xs[a - 1], xs[a] = xs[a], xs[a - 1]
    return 0
}

func main() {
    var a = 1
    var b = 2
    a, b = b, a + b
    print_i64(a * 10 + b)
    _, a = b, 7
    print_i64(a)

    var i = 0
    var xs = []str{"x" + itoa(a), "y" + itoa(a), "z"}
    xs[0], xs[2] = xs[2], xs[0]
    i, xs[i] = 1, "i" + itoa(b)
    print_str(xs[0] + xs[1] + xs[2])
    a, xs[i] = two(40)
    print_str(itoa(a) + xs[1])

    var t = T{rows: [][]str{[]str{"1", "2"}, []str{"3", "4"}}, p: P{x: 5, y: "p"}}
    t.rows[0], t.rows[1] = t.rows[1], t.rows[0]
    t.rows[0][1], t.rows[1][0] = t.rows[1][0], t.rows[0][1]
    print_str(t.rows[0][0] + t.rows[0][1] + t.rows[1][0] + t.rows[1][1])
    t.p.x, t.p.y = len(t.p.y), t.p.y + itoa(t.p.x)
    print_str(itoa(t.p.x) + t.p.y)
    var q = P{x: 1, y: "q"}
    q, t.p = t.p, q
    print_str(q.y + t.p.y)

    var cur = new(N{v: 1, next: new(N{v: 2, next: new(N{v: 3, next: nil})})})
    var prev Ref[N] = nil
    for cur != nil { cur.next, prev, cur = prev, cur, cur.next }
    print_i64(prev.v * 100 + prev.next.v * 10 + prev.next.next.v)

    var u u8 = 1
    var f f64 = 0.5
    var r = Option[i64].None
    u, f, prev, r = 200, 0.25, nil, Option[i64].Some(3)
    if f == 0.25 { print_i64(u) }
    print_i64(r ?? 0)
    print_i64(arm(E.A(3)) * 100 + arm(E.C))
    print_i64(try() ?? 0)
    late(mut xs)
    print_str(xs[0])
}
`
	const want = "237i3y7x741t4031421p5" + "p5q" + "321" + "2003" + "2621" + "610" + "t4021" + "t40"
	runsWith(t, src, want)
	if out, rc := buildAndRunA2(t, "several", src); rc != 0 || strings.Contains(out, "leak") {
		t.Errorf("exit %d\n%s", rc, out)
	}
}

func TestAssignSeveralRefused(t *testing.T) {
	refusals(t, assignTypes+"func k() i64 { return 0 }\nfunc main() {\n var a = 1\n var b = 2\n var s = \"\"\n var xs = []i64{1, 2}\n var c = new(N{v: 1, next: nil})\n var p Ref[N] = nil\n var q = P{x: 1, y: \"\"}\n ", "\n print_str(s + itoa(a) + itoa(b) + q.y)\n if p == nil { print_i64(len(xs) + c.v) }\n}\n", [][2]string{
		{`a, b = 1, 2, 3`, "2 variables but 3 values"},
		{`a, b, xs[0] = 1, 2`, "3 variables but 2 values"},
		{`a, s = s, a`, "cannot assign str to i64"},
		{`p, c, c.next = c, c.next, p`, "`c` may change which place `c.next` is"},
		{`c.next, c.next.v = nil, 5`, "`c.next` may change which place `c.next.v` is"},
		{`q, q.x = P{x: 1, y: ""}, 2`, "`q` may change which place `q.x` is"},
		{`c.next, p, c = p, c, c.next`, ""},
		{`may(1).x, a = 1, 2`, "can be assigned to"},
		{`defer xs[k()] += 1`, "cannot call a function in its target"},
		{`defer a, xs[k()] = 1, 2`, "cannot call a function in its target"},
		{`defer a, b := 1, 2`, "a deferred"},
		{`a &&= 1`, "unexpected token"},
		{`a /= 0`, "division/modulo by zero"},
	})
}

// A swap copies no list, also deep inside a struct.
func TestSwapCopiesNothing(t *testing.T) {
	dir := t.TempDir()
	const src = `type G struct { a [][]i64 }

func main() {
    var g = G{a: [][]i64{make([]i64, 4000000), make([]i64, 4000000)}}
    var i = 0
    for i < 20000 {
        g.a[0], g.a[1] = g.a[1], g.a[0]
        g.a[0][i] += 1
        i++
    }
    print_i64(g.a[0][3])
}
`
	if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// A copy in each round would move 640 GB.
	if out, errOut, code := runAionc(t, dir, "run", "p.ao"); code != 0 || strings.TrimSpace(out) != "1" {
		t.Errorf("exit %d %s %s", code, out, errOut)
	}
}
