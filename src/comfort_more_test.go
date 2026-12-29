package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A closure may change a part of an outer `var` at any depth, also as its only change.
func TestClosureChangesPartOfVariable(t *testing.T) {
	runsWith(t, `package main

type S struct { f i64  g []i64 }

func main() i64 {
    var s = S{f: 1, g: []i64{1, 2}}
    var m = [][]i64{{1, 2}, {3}}
    a := func() { with mut w := s.g { w[0] = 9 } }
    b := func(j i64) { m[0][j] = 7 }
    c := func() { s.f = 4 }
    a()
    b(1)
    c()
    print_i64(s.g[0] + m[0][1] + s.f)
    return 0
}
`, "20")
	runsWith(t, `package main

type S struct { f i64  g []i64 }

func main() i64 {
    var s = S{f: 1, g: []i64{1, 2}}
    var m = [][]i64{{1, 2}, {3}}
    var k = 1
    before := s
    a := func() { with mut w := s.g { w[0] = 9 } }
    old := k
    b := func(v i64) { m[0][old] = v }
    a()
    assert(s.g[0] == 9, "s changed")
    b(5)
    k = 0
    b(6)
    assert(m[0][1] == 6, "m changed")
    assert(before.g[0] == 1, "copy kept")
    var x = 1
    c := func(on bool) {
        if on {
            var x = 50
            x = x + 1
        }
        x = x + 10
    }
    c(true)
    assert(x == 11, "outer x")
    m2 := make(Mutex[i64], 5)
    lock := func() { with mut v := m2 { v = v + 1 } }
    lock()
    with v := m2 { print_i64(v) }
    print_i64(x)
    return 0
}
`, "611")
	runsWith(t, `package main

type S struct { g []i64 }
type R struct { items []i64 }
func (mut s S) Fill() { f := func(i i64) { with mut w := s.g { w[i] = 8 } }
    f(0) }
func main() i64 {
    var s = S{g: []i64{1, 2}}
    s.Fill()
    var r = new(R{items: []i64{1, 2}})
    h := func() { with mut w := r.items { w[1] = 7 } }
    h()
    print_i64(s.g[0] * 10 + r.items[1])
    return 0
}
`, "87")
	runsWith(t, `package main

type P struct { X i64 }
type R struct { items []i64  P P }
func main() i64 {
    var r = new(R{items: []i64{1, 2}, P: P{X: 1}})
    r.items = []i64{3, 4}
    r.P.X = 5
    with mut w := r.items { w[0] = 9 }
    print_i64(r.items[0] + r.P.X)
    return 0
}
`, "14")
	refusals(t, "package main\ntype S struct { p P; g []i64 }\ntype P struct { X i64 }\nfunc f(s S) {\n    var v = s\n    ", "\n    c()\n}\nfunc main() i64 { return 0 }\n", [][2]string{
		{"c := func() { v.p.X = 4 }", ""},
		{"c := func() { v.g[0] = 4 }", ""},
		{"c := func() { s.p.X = 4 }", "immutable outer binding \"s\""},
		{"c := func() { with mut w := s.g { w[0] = 9 } }", "immutable outer binding \"s\""},
	})
}

// A lent closure may read a `with` name however the call is made, but nothing may keep that name.
func TestLentClosureThroughAnyCall(t *testing.T) {
	runsWith(t, `package main

type S struct { g []i64 }
type H struct { Run func(scoped func(i64)) }
type Eacher interface { Each(f scoped func(i64)) }
type L struct { xs []i64 }
func (l L) Each(f scoped func(i64)) { for _, x := range l.xs { f(x) } }
func each(f scoped func(i64)) { f(1)
    f(2) }
func via(h func(scoped func(i64)), s S) i64 {
    var t = 0
    with w := s.g { h(func(x i64) { t = t + w[0] * x }) }
    return t
}
func viaE(e Eacher, s S) i64 {
    var t = 0
    with w := s.g { e.Each(func(x i64) { t = t + w[0] * x }) }
    return t
}
func viaM(mut s S) i64 {
    e := L{xs: []i64{1, 2}}
    with mut w := s.g { e.Each(func(x i64) { w[0] = w[0] + x }) }
    return s.g[0]
}
func main() i64 {
    var s = S{g: []i64{1, 2}}
    h := H{Run: each}
    var t = 0
    with w := s.g { h.Run(func(x i64) { t = t + w[0] * x }) }
    fs := []func(scoped func(i64)){each}
    with w := s.g { fs[0](func(x i64) { t = t + w[0] * x }) }
    print_i64(t * 1000 + via(each, s) * 100 + viaE(L{xs: []i64{1, 2}}, s) * 10 + viaM(mut s))
    return 0
}
`, "6334")
	runsWith(t, `package main

type S struct { n i64 }
type Q interface { Ap(q scoped func(i64) i64, n i64) i64 }
type K struct { z i64 }
func (k K) Ap(q scoped func(i64) i64, n i64) i64 { return q(0) + n + k.z }
type Z struct { z i64 }
func (k Z) Ap(q func(i64) i64, n i64) i64 { return q(0) + n + k.z }
func bump(mut v i64) i64 {
    v = v + 1
    return v * 100
}
func each(h func(scoped func(i64) i64, i64) i64, mut s S) {
    var u = s.n
    with mut w := s.n { w = h(func(y i64) i64 { return w }, bump(mut u)) }
}
func ap(q scoped func(i64) i64, n i64) i64 { return q(0) + n }
type H struct { Run func(scoped func(i64) i64, i64) i64 }
func main() i64 {
    var s = S{n: 1}
    var k Q = K{z: 5000}
    var j = 0
    with w := s.n { r0 := k.Ap(func(y i64) i64 { return w }, bump(mut j))
 print_i64(r0) }
    print_i64(j)
    each(ap, mut s)
    r := H{Run: ap}
    var u = s.n
    with mut w := s.n { w = r.Run(func(y i64) i64 { return w }, bump(mut u)) }
    print_i64(s.n)
    return 0
}
`, "5101120401")
	runsWith(t, `package main

type S struct { n i64 }
func ap(q scoped func(i64) i64) i64 { return q(0) }
type H struct { Run func(scoped func(i64) i64) i64 }
func main() i64 {
    var s = S{n: 1}
    r := H{Run: ap}
    fs := []func(scoped func(i64) i64) i64{ap}
    with w := s.n { print_i64(r.Run(func(y i64) i64 { return w })) }
    with w := s.n { print_i64(fs[0](func(y i64) i64 { return w })) }
    return 0
}
`, "11")
	refusals(t, "package main\n", "\n", [][2]string{
		{`type S struct { g []i64 }
func each(xs []i64, f scoped func(i64)) { for _, x := range xs { f(x) } }

func main() i64 {
    var s = S{g: []i64{1, 2}}
    var kept = []func() i64{}
    with w := s.g {
        each(w, func(x i64) { push(mut kept, func() i64 { return w[0] + x }) })
    }
    f := kept[1]
    print_i64(f())
    return 0
}`, "scoped projection \"w\" cannot be captured by an escaping closure"},
		{`type S struct { n i64 }
type Q interface { Ap(q scoped func(i64) i64, n i64) i64 }
type K struct { z i64 }
func (k K) Ap(q scoped func(i64) i64, n i64) i64 { return q(0) + n + k.z }
func ap(q scoped func(i64) i64, n i64) i64 { return q(0) + n }
func bump(mut v i64) i64 {
    v = v + 1
    return v * 100
}
func main() i64 {
    var s = S{n: 1}
    var k Q = K{z: 5000}
    h := ap
    with mut w := s.n { w = k.Ap(func(y i64) i64 { return w }, bump(mut w)) }
    with mut w := s.n { w = h(func(y i64) i64 { return w }, bump(mut w)) }
    with w := s.n { print_i64(k.Ap(func(y i64) i64 { return w }, bump(mut s.n))) }
    print_i64(s.n)
    return 0
}`, "cannot mutably borrow \"s.n\""},
	})
}

// An interface method may have several results; they are checked as those of a function.
func TestInterfaceMethodWithSeveralResults(t *testing.T) {
	runsWith(t, `package main
type Err interface { Error() str }

type Shape interface { Name() str }
type P struct { n i64 }
func (p P) Name() str { return i64_to_str(p.n) }
type Store interface {
    Get(k i64) (i64, bool)
    Pick(k str) (str, []str, Shape)
    Load(k str) (Map[str, i64], Err)
    Put(mut log []str, k str) (i64, i64)
}
type Bad struct { why str }
func (b Bad) Error() str { return b.why }
type M struct { v i64  names []str }
func (m M) Get(k i64) (i64, bool) { return m.v + k, k > 0 }
func (m M) Pick(k str) (str, []str, Shape) { return k + "!", m.names, P{n: 7} }
func (m M) Load(k str) (Map[str, i64], Err) {
    var x = make(Map[str, i64])
    map_set(mut x, k, 5)
    if k == "" { return x, Bad{why: "empty"} }
    return x, Bad{why: ""}
}
func (mut m M) Put(mut log []str, k str) (i64, i64) {
    push(mut log, k)
    m.v = m.v + 1
    return m.v, len(log)
}
func fwd(s Store) (i64, bool) { return s.Get(4) }
func sum(s Store) (i64, Err) {
    m, e := s.Load("a")
    if e.Error() != "" { return 0, e }
    return map_get(m, "a"), Bad{why: ""}
}
func main() i64 {
    var s Store = new(M{v: 1, names: []str{"x", "y" + "z"}})
    a, b := s.Get(3)
    if b { print_i64(a) }
    var t str = ""
    var ns = []str{}
    t, ns, _ = s.Pick("k" + "q")
    _, _, sh := s.Pick("r")
    print_str(t + ns[1] + sh.Name())
    var log = []str{}
    s.Put(mut log, "one" + "1")
    p, q := s.Put(mut log, "two")
    print_i64(p * 10 + q)
    _, e := s.Load("")
    if e.Error() != "" { print_str(e.Error()) }
    c, d := fwd(s)
    print_i64(c)
    v, _ := sum(s)
    print_i64(v)
    if d { return 0 }
    return 1
}
`, "4kq!yz732empty75")
	runsWith(t, `package main
type Q struct { n i64 }
type S interface { Get(k i64) (i64, bool)
    ensures r0 >= k
  Two() (Q, i64) }
type M struct { v i64 }
func (m M) Get(k i64) (i64, bool)
    ensures r0 >= k
{ return k, true }
func (m M) Two() (Q, i64) { return Q{n: 1}, 2 }
func up(s S, k i64) i64
    ensures result >= k
{
    a, ok := s.Get(k)
    if !ok { return a }
    return a
}
func main() i64 {
    var s S = M{v: 1}
    s.Two()
    d, e := s.Two()
    assert(d.n + e == 3)
    return up(s, 0)
}
`, "")
	refusals(t, "package main\n", "\n", [][2]string{
		{`type Err interface { Error() str }
type S interface { Get(k i64) (i64, Err)  Two() (i64, i64) }
type M struct { v i64 }
func (m M) Get(k i64) (i64, Err) { return 1, nil }
func (m M) Two() (i64, i64) { return 1, 2 }
func main() i64 {
    var s S = M{v: 1}
    s.Get(2)
    x := s.Two()
    print_i64(s.Two())
    a, b, c := s.Two()
    var q str = ""
    var r = 1
    q, r = s.Two()
    s.Two()
    return s.Two()
}`, "the error in this value (Err) is dropped"},
		{`type Err interface { Error() str }
type S interface { Get(k i64) (i64, Err)  Two() (i64, i64) }
type M struct { v i64 }
func (m M) Get(k i64) (i64, Err) { return 1, nil }
func (m M) Two() (i64, i64) { return 1, 2 }
func main() i64 {
    var s S = M{v: 1}
    s.Get(2)
    x := s.Two()
    print_i64(s.Two())
    a, b, c := s.Two()
    var q str = ""
    var r = 1
    q, r = s.Two()
    s.Two()
    return s.Two()
}`, "s.Two returns 2 values; take them with `a, b := s.Two(...)`"},
		{`type Err interface { Error() str }
type S interface { Get(k i64) (i64, Err)  Two() (i64, i64) }
type M struct { v i64 }
func (m M) Get(k i64) (i64, Err) { return 1, nil }
func (m M) Two() (i64, i64) { return 1, 2 }
func main() i64 {
    var s S = M{v: 1}
    s.Get(2)
    x := s.Two()
    print_i64(s.Two())
    a, b, c := s.Two()
    var q str = ""
    var r = 1
    q, r = s.Two()
    s.Two()
    return s.Two()
}`, "assignment count mismatch: 3 variables for \"s.Two\""},
		{`type Err interface { Error() str }
type S interface { Get(k i64) (i64, Err)  Two() (i64, i64) }
type M struct { v i64 }
func (m M) Get(k i64) (i64, Err) { return 1, nil }
func (m M) Two() (i64, i64) { return 1, 2 }
func main() i64 {
    var s S = M{v: 1}
    s.Get(2)
    x := s.Two()
    print_i64(s.Two())
    a, b, c := s.Two()
    var q str = ""
    var r = 1
    q, r = s.Two()
    s.Two()
    return s.Two()
}`, "cannot assign i64 to str"},
	})
}

// Keys are ordered field by field, `false` first, numbers by value.
func TestMapKeyTypes(t *testing.T) {
	runsWith(t, `package main

type Pos struct { X i32; Y i32 }
type Key struct { Name str; At Pos; On bool }
type Empty struct {}
type A_B struct { V i64 }
type A struct { V i64 }
type B_C struct { V i64 }
type C struct { V i64 }
type Pair[K, V] struct { First K; Second V }

func show(k Key) { print_str(k.Name) print_i64(i64(k.At.X)) print_str(",") print_i64(i64(k.At.Y)) if k.On { print_str("+") } print_str(" ") }

func count[K comparable](xs []K) Map[K, i64] {
    var m = make(Map[K, i64])
    for _, x := range xs { map_set(mut m, x, map_get(m, x) + 1) }
    return m
}

func main() i64 {
    var m = make(Map[Key, str])
    map_set(mut m, Key{"b", Pos{1, 2}, true}, "one" + "!")
    map_set(mut m, Key{"a" + "a", Pos{5, 2}, false}, "two")
    map_set(mut m, Key{"b", Pos{1, 2}, false}, "three")
    map_set(mut m, Key{"b", Pos{-1, 9}, false}, "four")
    map_set(mut m, Key{"b", Pos{1, 2}, true}, "five")
    for _, k := range map_keys(m) { show(k) print_str(map_get(m, k)) print_str("; ") }
    print_i64(len(m)) if map_has(m, Key{"b", Pos{1, 2}, true}) { print_i64(1) } if !map_has(m, Key{"b", Pos{1, 3}, true}) { print_i64(0) }
    old := m
    map_del(mut m, Key{"b", Pos{1, 2}, true})
    print_i64(len(m)) print_i64(len(old)) print_str(map_get(old, Key{"b", Pos{1, 2}, true})) print_str("\n")
    var u = make(Map[u8, str])
    map_set(mut u, 200, "x") map_set(mut u, 7, "y")
    for _, k := range map_keys(u) { print_i64(i64(k)) print_str(map_get(u, k)) }
    var b = make(Map[bool, i64])
    map_set(mut b, true, 1) map_set(mut b, false, 2)
    for _, k := range map_keys(b) { print_i64(map_get(b, k)) }
    var big = make(Map[u64, i64])
    map_set(mut big, 18446744073709551615, 1) map_set(mut big, 1, 2)
    print_i64(map_get(big, map_keys(big)[1]))
    print_str("\n")
    var e = make(Map[Empty, i64])
    map_set(mut e, Empty{}, 4) map_set(mut e, Empty{}, 5) print_i64(len(e)) print_i64(map_get(e, Empty{}))
    var p = make(Map[A_B, C])  var q = make(Map[A, B_C])
    map_set(mut p, A_B{1}, C{2}) map_set(mut q, A{1}, B_C{3})
    print_i64(map_get(p, A_B{1}).V) print_i64(map_get(q, A{1}).V)
    c := count([]Pos{{1, 1}, {0, 3}, {1, 1}})
    print_i64(map_get(c, Pos{1, 1})) print_i64(i64(map_keys(c)[0].Y))
    var g = make(Map[Pair[str, i16], []str])
    map_set(mut g, Pair[str, i16]{"z", 3}, []str{"q", "r"})
    print_str(map_get(g, map_keys(g)[0])[1])
    print_str("\n")
    return 0
}
`, "aa5,2 two; b-1,9 four; b1,2 three; b1,2+ five; 41034five 7y200x211 152323r")
	refusals(t, "package main\n", "\nfunc main() i64 { return 0 }\n", [][2]string{
		{"func f(m Map[f64, i64]) i64 { return 1 }", "an integer or a struct of those, not f64"},
		{"type P struct { X f32 }\nfunc f(m Map[P, i64]) i64 { return 1 }", "field P.X is f32"},
		{"type P struct { X i64; Y []u8 }\ntype Q struct { In P }\nfunc f(m Map[Q, i64]) i64 { return 1 }", "field P.Y is []u8"},
		{"type P struct { X i64; @secret Y i64 }\nfunc f(m Map[P, i64]) i64 { return 1 }", "field P.Y is `@secret`, and looking up a key would reveal it"},
		{"enum E { A, B }\nfunc f(m Map[E, i64]) i64 { return 1 }", "not E"},
		{"type P struct { X i64 }\nfunc f(m Map[Ref[P], i64]) i64 { return 1 }", "not Ref[P]"},
		{"type N struct { X i64 }\nfunc f(m Map[Weak[N], i64]) i64 { return 1 }", "map keys must be"},
		{"func f(m Map[Nope, i64]) i64 { return 1 }", "unknown type \"Nope\""},
		{"type P struct { X P }\nfunc f(m Map[P, i64]) i64 { return 1 }", "infinite size"},
		{"func f(m Map[[]u8, i64]) i64 { return 1 }", "not []u8"},
		{"func f(io IO, m Map[IO, i64]) i64 { return 1 }", "not IO"},
		{"type B[T] struct { V T }\nfunc f(m Map[B, i64]) i64 { return 1 }", "needs type arguments"},
		{"func f(mut m Map[u8, i64]) { map_set(mut m, 300, 1) }", "300 does not fit in u8"},
		{"func g[K](m Map[K, i64]) i64 { return 1 }\nfunc f() i64 { return g(make(Map[f64, i64])) }", "not f64"},
		{"type P struct { X i64 }\nfunc f(@secret k i64, m Map[P, i64]) i64 { return map_get(m, P{k}) }", "`P.X`"},
	})
}

// Many written numbers go through one table, with the same values.
func TestLongLiterals(t *testing.T) {
	runsWith(t, `package main
func main() i64 {
    a := []i64{-9223372036854775807, 1, 2, 3, 4, 5, 6, 7, 8, 9}
    b := []u8{255, 1, 2, 3, 4, 5, 6, 7, 8, 9}
    c := []bool{true, false, true, false, true, false, true, false, true, true}
    d := []f32{0.1, 1.5, -2.5, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.25}
    e := []u64{18446744073709551615, 1, 2, 3, 4, 5, 6, 7, 8, 9}
    f := []i8{-128, 1, 2, 3, 4, 5, 6, 7, 8, 9}
    print_i64(a[0])  print_str(" ")
    print_i64(i64(b[0]))  print_str(" ")
    if c[9] { print_str("t ") }
    print_f64(f64(d[2]) + f64(d[9]))  print_str(" ")
    if e[0] == 18446744073709551615 { print_str("max ") }
    print_i64(i64(f[0]))
    return 0
}
`, "-9223372036854775807 255 t 6.75 max -128")
}

// The built-in prover keeps what a call cannot have changed, and nothing else.
func TestProofsReachThroughCalls(t *testing.T) {
	runsWith(t, `package main
func ok(b []u8, n i64) bool nopanic
    ensures result ==> n >= 0 && n < len(b)
{ return n >= 0 && n < len(b) }
func at(b []u8, n i64) i64 nopanic {
    if ok(b, n) { return i64(b[n]) }
    return -1
}
func at2(b []u8, n i64) i64 nopanic {
    if !ok(b, n) { return -1 }
    return i64(b[n])
}
func main() i64 { print_i64(at([]u8{7}, 0))
 print_i64(at2([]u8{7}, 0))
 return 0 }
`, "77")
	runsWith(t, `package main
const MAX = 4
func f(b []u8) i64 nopanic {
    var n = len(b)
    if n > MAX { n = MAX }
    var t = 0
    var i = 0
    for i < n invariant i >= 0 { t = wrap_add(t, i64(b[i]))
        i++ }
    return t
}
func main() i64 { print_i64(f([]u8{1,2,3,4,5}))
 return 0 }
`, "10")
	runsWith(t, `package main
type R struct {
    b []u8
    pos i64
} invariant (s) s.pos >= 0 && s.pos <= len(s.b)

func (r mut R) Next() i64 nopanic
{
    if r.pos >= len(r.b) { return -1 }
    c := i64(r.b[r.pos])
    r.pos = r.pos + 1
    return c
}
func (r mut R) Skip() i64 nopanic {
    var n = 0
    for n < 10 {
        if r.Next() < 0 { return n }
        n = n + 1
    }
    return n
}
func use(mut r R) i64 nopanic {
    var i = 0
    for i < 3 {
        x := r.Next() _ = x
        i = i + 1
    }
    if r.pos < len(r.b) { return i64(r.b[r.pos]) }
    return -1
}
func main() i64 {
    var r = R{b: []u8{32, 32, 5, 6}, pos: 0}
    print_i64(use(mut r))
    print_i64(r.Skip())
    print_i64(r.pos)
    return 0
}
`, "614")
	runsWith(t, `package main
type R struct { b []u8
  pos i64
  n i64 }
func (r mut R) Next() nopanic
 requires r.pos < 1000
{ r.pos = r.pos + 1 }
func g(b []u8) i64 nopanic requires len(b) >= 1 {
    var r = R{b: b, pos: 0, n: 3}
    r.Next()
    return i64(r.b[0]) + r.n
}
func main() i64
 { print_i64(g([]u8{9}))
 return 0 }
`, "12")
	runsWith(t, `package main
func f(b []u8, lo i64, hi i64) i64 nopanic
 requires lo >= 0 && lo < hi && hi <= len(b)
{ c := b[lo:hi]
  proof_assert(len(c) == hi - lo)
  return i64(c[hi - lo - 1]) }
func g(s str) i64 nopanic requires len(s) >= 3
{ t := str_slice(s, 1, 3)
  proof_assert(len(t) == 2)
  return len(t) }
func main() i64 { print_i64(f([]u8{9,8,7}, 1, 3))
 print_i64(g("abcd"))
 return 0 }
`, "72")
	runsWith(t, `package main
func find(b []u8, x u8) i64 nopanic
    ensures result == -1 || result >= 0 && result < len(b)
{
    var i = 0
    for i < len(b) { if b[i] == x { return i }
        i = i + 1 }
    return -1
}
func isDigitAt(b []u8, i i64) bool nopanic
    ensures result ==> i >= 0 && i < len(b)
{ return i >= 0 && i < len(b) }
func pair(b []u8, x u8) (i64, bool) nopanic
    ensures r1 ==> r0 >= 0 && r0 < len(b)
    ensures r0 >= -1
{ at := find(b, x)
  return at, at >= 0 }
func use(b []u8) i64 nopanic {
    at := find(b, 7)
    if at >= 0 { return i64(b[at]) }
    if at != -1 { return i64(b[at]) }
    ok := isDigitAt(b, 2)
    if ok && b[2] == 3 { return 3 }
    k, good := pair(b, 9)
    if !good { return k }
    return i64(b[k])
}
func main() i64 { print_i64(use([]u8{1, 2, 3}))
  print_i64(use([]u8{1, 9, 4}))
  return 0 }
`, "39")
	refusals(t, "package main\n", "\n", [][2]string{
		{`func ok(b []u8, n i64) bool nopanic
    ensures result ==> n >= 0 && n < len(b)
{ return n >= 0 && n < len(b) }
func at(b []u8, n i64) i64 nopanic {
    if !ok(b, n) { return i64(b[n]) }
    return -1
}
func main() i64 { return at([]u8{7}, 0) }`, "`b[n]` may be out of range"},
		{`func ok(b []u8, n i64) bool nopanic
    ensures result ==> n >= 0 && n < len(b)
{ return n >= 0 && n < len(b) }
func at(b []u8, n i64) i64 nopanic {
    var m = n
    y := ok(b, m)
    m = wrap_add(m, 1)
    if y { return i64(b[m]) }
    return -1
}
func main() i64 { return at([]u8{7}, 0) }`, "`b[m]` may be out of range"},
		{`type R struct { b []u8
  pos i64 }
func (r mut R) Next() nopanic { r.b = []u8{}  }
func (r mut R) Via() nopanic { r.Next() }
func g(b []u8) i64 nopanic requires len(b) >= 1 {
    var r = R{b: b, pos: 0}
    r.Via()
    return i64(r.b[0])
}
func main() i64 { return g([]u8{9}) }`, "`r.b[0]` may be out of range"},
		{`type R struct { b []u8
  pos i64 }
func (r mut R) Next() nopanic { with mut q := r { q.b = []u8{} }  }
func g(b []u8) i64 nopanic requires len(b) >= 1 {
    var r = R{b: b, pos: 0}
    r.Next()
    return i64(r.b[0])
}
func main() i64 { return g([]u8{9}) }`, "`r.b[0]` may be out of range"},
		{`type R struct { b []u8
  pos i64 }
func run(f scoped func()) { f() }
func (r mut R) Next() { run(func() { r.b = []u8{} })  }
func g(b []u8) i64 requires len(b) >= 1 {
    var r = R{b: b, pos: 0}
    r.Next()
    proof_assert(len(r.b) >= 1)
    return i64(r.b[0])
}
func main() i64 { return g([]u8{9}) }`, "proof_assert failed in \"g\""},
		{`func f(b []u8, lo i64, hi i64) i64 nopanic
 requires lo < hi && hi <= len(b)
{ c := b[lo:hi]
  proof_assert(len(c) == hi - lo)
  return 0 }
func main() i64 { return f([]u8{1}, -1, 1) }`, "proof_assert failed in \"f\""},
		{`func f(b []u8, lo i64, hi i64) i64 nopanic
 requires lo >= 0 && lo < hi
{ c := b[lo:hi]
  proof_assert(len(c) == hi - lo)
  return 0 }
func main() i64 { return f([]u8{1}, 0, 2) }`, "proof_assert failed in \"f\""},
		{`func f(b []u8, lo i64, hi i64) i64 nopanic
 requires lo >= 0 && hi >= 0 && lo <= len(b) && hi <= len(b)
{ c := b[lo:hi]
  proof_assert(len(c) <= hi - lo)
  return 0 }
func main() i64 { return f([]u8{1}, 1, 0) }`, "proof_assert failed in \"f\""},
		{`type R struct {
    b []u8
    pos i64
} invariant (s) s.pos >= 0 && s.pos <= len(s.b)
func (r mut R) Next() nopanic { if r.pos < len(r.b) { r.pos = r.pos + 1 } }
func use(mut r R) i64 nopanic {
    var i = 0
    for i < 3 {
        r.Next()
        i = i + 1
        proof_assert(r.pos <= len(r.b))
        r.pos = 1000
    }
    r.pos = 0
    return -1
}
func use2(mut r R) i64 nopanic {
    var i = 0
    for i < 3 {
        proof_assert(r.pos <= len(r.b))
        i = i + 1
        r.pos = 1000
    }
    r.pos = 0
    return -1
}
func main() i64 { var r = R{b: []u8{32, 32, 5, 6}, pos: 0}
 use2(mut r)
 return use(mut r) }`, "proof_assert failed in \"use2\""},
		{`func pair(b []u8, at i64) (i64, bool) nopanic
    ensures r1 ==> r0 >= 0 && r0 < len(b)
{ return at, at >= 0 }
func pair2(b []u8, at i64) (bool, i64) nopanic
    ensures !r0 ==> r1 >= 0
{ return at >= 0 && at < len(b), at }
func pair3(b []u8, at i64) (i64, bool, bool) nopanic
    ensures r1 ==> r0 >= 0
    ensures r2 ==> r0 < len(b)
{ return at, at >= 0, at < len(b) }
func main() i64 { return 0 }`, "postcondition of \"pair\" is false"},
		{`func pair(b []u8, at i64) (i64, bool) nopanic
    ensures r1 ==> r0 >= 0
{ return at, at >= 0 }
func g(b []u8) i64 nopanic {
   m, ok := pair(b, 3)
   var k = m
   k = -5
   if ok { proof_assert(k >= 0) }
   return 0 }
func g2(b []u8) i64 nopanic {
   k, ok := pair(b, 3)
   if ok { proof_assert(k >= 0) }
   if !ok { proof_assert(k < 0) }
   return 0 }
func main() i64 { return 0 }`, "p.ao:9:12"},
		{`func pair(b []u8, at i64) (i64, bool) nopanic
    ensures r1 ==> r0 >= 0
{ return at, at >= 0 }
func g(b []u8) i64 nopanic {
   m, ok := pair(b, 3)
   var k = m
   k = -5
   if ok { proof_assert(k >= 0) }
   return 0 }
func g2(b []u8) i64 nopanic {
   k, ok := pair(b, 3)
   if ok { proof_assert(k >= 0) }
   if !ok { proof_assert(k < 0) }
   return 0 }
func main() i64 { return 0 }`, "p.ao:14:13"},
	})
}

// Literals beside each other are one literal, so where the zero stands changes nothing.
func TestLiteralSumKeepsTheType(t *testing.T) {
	for _, e := range []string{"1 + b", "0 + 1 + b", "b + 1 + 0", "-(1 - 2) + b", "(2 - 1) + b"} {
		src := "package main\nfunc f(b i32) i64 { return " + e + " }\nfunc main() i64 { print_i64(f(4))\n print_i64(f(2147483647))\n return 0 }\n"
		out, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": src}), "run", "a.ao")
		if code == 0 || strings.TrimSpace(out) != "5" || !strings.Contains(errOut, "integer overflow") {
			t.Errorf("%s: exit %d, out %q, %s", e, code, out, errOut)
		}
	}
}

// What a range loop sees does not depend on names nearby or on how the body changes the slice.
func TestRangeLoopKeepsToItsRules(t *testing.T) {
	runsWith(t, `package main

func p(v i64) { print_str(i64_to_str(v) + " ") }

type S struct { xs []i64  n i64 }

func (s mut S) Bump() { s.xs[1] = 50 }

func withLen(a []i64, len func([]i64) i64) { for i := range a { p(a[i]) } }

func replaced(mut xs []i64) i64 {
    var t = 0
    for i, x := range xs { with mut q := xs { q = []i64{} }
        t += x + i }
    return t
}

func main() i64 {
    withLen([]i64{5, 6, 7}, func(x []i64) i64 { return 5 })
    var s = S{xs: []i64{1, 2, 3}}
    for _, x := range s.xs { s.Bump()
        p(x) }
    s.xs = []i64{1, 2, 3}
    for _, x := range s.xs { s.xs[1] = 50
        p(x) }
    var xs = []i64{1, 2, 3}
    bump := func() { xs[1] = 50 }
    for _, x := range xs { bump()
        p(x) }
    print_str("| ")
    for i, x := range xs { xs[i] = x * 2 }
    own := func(ys []i64) i64 { var xs = ys
        xs = append(xs, 1)
        return len(xs) }
    p(own(xs))
    for _, x := range xs { x := x + 1
        p(x) }
    for xs, x := range xs { p(xs + x) }
    p(replaced(mut xs))
    for range xs[0:1] { p(1) }
    return 0
}
`, "5 6 7 1 2 3 1 50 3 1 50 3 | 4 3 101 7 2 101 8 111")
	refusals(t, "package main\ntype S struct { xs []i64 }\nfunc main() i64 {\n    var a = []i64{1, 2}\n    var s = S{xs: a}\n    x := 9\n    _ = s\n    ", "\n    return x\n}\n", [][2]string{
		{"cl := func() { s.xs = []i64{} }\n    for _, y := range s.xs { s.xs[0] = y\n cl() }", "or a closure also replaces the slice; run over a copy"},
		{"for _, y := range a { a[0] = y }\n    cl := func() { a = []i64{} }\n    cl()", ""},
		{"for i, x := range a invariant x > 0 { }", "`x` has no value in the loop's `invariant`"},
		{"for i, y := range a invariant x > 0 { _ = i + y }", ""},
		{"defer for _, y := range a { print_i64(y) }", ""},
		{"for range (a) { }", "a loop over a slice has no parentheses"},
		{"const M = []i64{1, 2}", "a slice is not a compile-time constant; use `var`"},
	})
}

// Names that only the compiler uses do not appear in messages.
func TestMessagesNameWhatWasWritten(t *testing.T) {
	refusals(t, "package main\nfunc p(v i64) { print_i64(v) }\n", "\nfunc main() i64 { return 0 }\n", [][2]string{
		{"func b(@secret k i64) {\n xs := []i64{k, 2}\n for range xs { p(1) } }", "implicit secret control flow cannot call \"p\""},
		{"func c(@secret k i64) {\n var t = [][]i64{{1}}\n t[0][0] = k }", `non-secret slice "t[0]"`},
	})
}

// `emit-gno` writes Go that builds, also when a name is `_` or never read.
func TestGnoUnusedLoopNames(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go")
	}
	src := "package p\nfunc two() (i64, i64) { return 1, 2 }\nfunc F(a []i64) i64 {\n var t = 0\n for i, _ := range a { t += i }\n for _, x := range a { t += x }\n _, _ := two()\n if t > 0 { _ := 1 _ := \"a\" }\n with _ := a { t++ }\n if t > 1 { z := 1\n var y = 2\n y = 3\n _ = y\n return z + t }\n return t }\n"
	dir := writeTree(t, map[string]string{"a.ao": src})
	out, errOut, code := runAionc(t, dir, "emit-gno", "a.ao")
	if code != 0 {
		t.Fatal(errOut)
	}
	gen := t.TempDir()
	if err := os.WriteFile(filepath.Join(gen, "a.go"), []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(goBin, "vet", filepath.Join(gen, "a.go")).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s\n%s", err, b, out)
	}
}

// `aionc test` says so when another package could not import the one it tested.
func TestTestWarnsOfAnOpenPromise(t *testing.T) {
	pkg := func(body string) map[string]string {
		return map[string]string{
			"p/p.ao":      "package p\nfunc Sum(n i64) i64\n    requires n >= 0 && n < 1000\n    ensures result == n * (n - 1) / 2\n{\n" + body + "}\n",
			"p/p_test.ao": "package p\nfunc test_half() { assert(Sum(4) == 6, \"sum\") }\n",
		}
	}
	const words = "another package cannot import p without --viper, since the built-in prover leaves 1 of its promises open"
	for body, want := range map[string]bool{
		"    var s = 0\n    var i = 0\n    for i < n { s = s + i\n        i++ }\n    return s\n": true,
		"    return n * (n - 1) / 2\n": false,
	} {
		out, errOut, code := runAionc(t, writeTree(t, pkg(body)), "test", "./p")
		if code != 0 || strings.Contains(out+errOut, words) != want {
			t.Errorf("exit %d, want the warning: %v\n%s%s", code, want, out, errOut)
		}
	}
}

// Each result says by itself whether it is secret.
func TestSecretMarkOnResults(t *testing.T) {
	runsWith(t, `package main
func stretch(@secret k str) (@secret str, bool) {
    if declassify(len(k) == 0) { return "", false }
    return k + k, true
}
func again(@secret k str) (@secret str, bool) { return stretch(k) }
func one(@secret k str) @secret str { return k + "." }
func main() i64 {
    @secret k := "se" + "ed"
    s, ok := again(k)
    if !ok { return 1 }
    print_str(sha256_hex(one(s)))
    return 0
}
`, "de8e6f6f0fc79b7ec016230c4b8056ac4d6ca283d460c99d4d0ec3cb6dc9f605")
	refusals(t, "package main\nfunc dh(@secret k str) (@secret str, bool) { return k + k, true }\nfunc one(@secret k str) @secret str { return k }\nfunc plain(@secret k str) (str, bool) { return declassify(k), true }\nfunc fresh() @secret str { return \"a\" + \"b\" }\n", "\nfunc main() i64 { return 0 }\n", [][2]string{
		{"func f(@secret k str) bool {\n    _, ok := dh(k)\n    if ok { return true }\n    return false\n}", ""},
		{"func f(@secret k str) str {\n    s, _ := dh(k)\n    return s\n}", "E109"},
		{"func f(@secret k str) { print_str(one(k)) }", "E109"},
		{"func f(@secret k str) bool {\n    _, ok := plain(k)\n    return ok\n}", "E109"},
		{"func f() { print_str(fresh()) }", "E109"},
		{"func f() str { return declassify(fresh()) }", ""},
		{"func f(@secret k str) (@secret str, bool) { return k, k == \"a\" }", "E109"},
		{"func f(@secret k str) (bool, @secret str) {\n    if k == \"a\" { return true, k }\n    return false, k\n}", "E109"},
		{"type K interface { Key() @secret str }", "E001"},
		{"func f(@secret xs []i64) i64 {\n    @secret var t = 0\n    for i, x := range xs { t = t + i * x }\n    for range xs { t = t + 1 }\n    return declassify(t)\n}", ""},
		{"func f(@secret xs []i64) i64 {\n    var n = 0\n    for range xs { n = n + 1 }\n    return n\n}", "E109"},
		{"func f(@secret xs []i64) i64 {\n    for i := range xs { return i }\n    return 0\n}", "E109"},
		{"func f(@secret xs []i64) { for i := range xs { print_i64(i) } }", "E109"},
		{"func f(@secret k str) { g := one }", "E109"},
	})
}

// A nil test in the condition of a promise is part of the condition: without it nothing is promised.
func TestNilTestInAPromiseCondition(t *testing.T) {
	for _, c := range []string{
		"ensures r1 && is_nil(r0) ==> r2 >= 0 && r2 < 3",
		"ensures !(r1 && is_nil(r0)) || r2 >= 0 && r2 < 3",
		"ensures (r1 && is_nil(r0)) == (r2 >= 0 && r2 < 3)",
		"ensures r1 && r0 == nil ==> r2 >= 0 && r2 < 3",
		"ensures r1 ==> is_nil(r0) ==> r2 >= 0 && r2 < 3",
	} {
		dir := writeTree(t, map[string]string{"a.ao": "package main\ntype N struct { v i64 }\nfunc idx(n i64) (Ref[N], bool, i64)\n    " + c + "\n{ return new(N{v: 1}), true, n }\nfunc main() i64 {\n    var xs = make([]i64, 3)\n    _, ok, k := idx(1000000)\n    if ok { xs[k] = 5 }\n    return xs[0]\n}\n"})
		if out, errOut, code := runAionc(t, dir, "run", "a.ao"); code == 0 || !strings.Contains(out+errOut, "index 1000000, len 3") {
			t.Errorf("%s: got exit %d: %s%s", c, code, out, errOut)
		}
	}
	runsWith(t, `package main
type N struct { v i64 }
func idx(n i64) (Ref[N], bool, i64)
    ensures r1 ==> !is_nil(r0) && r2 >= 0 && r2 < 3
{ return new(N{v: 1}), n >= 0 && n < 3, n }
func at(xs []i64, n i64) i64
    requires len(xs) == 3
{
    _, ok, k := idx(n)
    if ok { return xs[k] }
    return -1
}
func main() i64 {
    print_i64(at([]i64{4, 5, 6}, 2))
    print_i64(at([]i64{4, 5, 6}, 7))
    return 0
}
`, "6-1")
}

// A nil test that only the function asks for is listed as hidden by the interface.
func TestHiddenNilTestIsListed(t *testing.T) {
	for asks, want := range map[string]int{"n > 0 && !is_nil(r)": 1, "n > 0": 0} {
		c, errOut := checkValues(t, `package main
type N struct { v i64 }
type A interface { F(r Ref[N], n i64) i64
    requires n > 0 }
type K struct { z i64 }
func (k K) F(r Ref[N], n i64) i64
    requires `+asks+`
{ return n }
func f() i64 ensures result == 1 {
    var a A = K{z: 1}
    _ = a.F(nil, 1)
    return 1
}
func main() i64 { return 0 }
`)
		if errOut != "" || len(c.Trust.Hidden) != want || slices.Contains(c.Trust.Proven, "f") != (want == 0) {
			t.Errorf("requires %s: hidden %v, proven %v %s", asks, c.Trust.Hidden, c.Trust.Proven, errOut)
		}
	}
}

// The condition of a promise may need several facts, and may be written the other way round.
func TestPromiseConditionFromSeveralFacts(t *testing.T) {
	for _, body := range []string{
		"{ k := lt(n, m)\n if m > n { return b[k] }\n return 0 }",
		"{ k := ne(n, m)\n if m != n { return b[k] }\n return 0 }",
		"requires n < len(b)\n requires len(b) == m\n{ k := lt(n, m)\n return b[k] }",
		"{ if n > 0 && n < 100 {\n k := lt(n / 2, n)\n return b[k] }\n return 0 }",
		"{ if n >= 0 && m < 1000 && n < m {\n k := lt(2 * n, 2 * m)\n return b[k] }\n return 0 }",
		"requires n <= 5\n{ k := lt(n, m)\n if 5 < m { return b[k] }\n return 0 }",
		"requires n <= 5 && m >= 9\n{ return b[lt(n, m)] }",
	} {
		out, code := checkText(t, `package main
func lt(n i64, m i64) i64 nopanic
    ensures n < m ==> result == 1
{ if n < m { return 1 }
 return 5 }
func ne(n i64, m i64) i64 nopanic
    ensures n != m ==> result == 1
{ if n != m { return 1 }
 return 5 }
func f(n i64, m i64, b []i64) i64 nopanic
    requires len(b) == 2
`+body+"\nfunc main() i64 { return 0 }\n")
		if out != "" || code != 0 {
			t.Errorf("%s\n%s", body, out)
		}
	}
}

// Where a closure is only lent, a function that may keep it is refused, however it gets there.
func TestKeeperIsNotALender(t *testing.T) {
	const lends = "func(scoped func(i64) i64, Ref[Rk]) i64"
	const keeps = "func(func(i64) i64, Ref[Rk]) i64"
	pre := `package main
type Rk struct { fs []func(i64) i64 }
type F struct { h ` + lends + ` }
type M interface { Ap(f scoped func(i64) i64) i64 }
type Ms interface { Ap(f []` + lends + `) i64 }
type K struct { r Ref[Rk] }
func (k K) Ap(f func(i64) i64) i64 { return keep(f, k.r) }
type Ks struct { z i64 }
func (k Ks) Ap(f []` + keeps + `) i64 { return 0 }
func keep(f func(i64) i64, a Ref[Rk]) i64 {
    var r = a
    with mut w := r { push(mut w.fs, f) }
    return 0
}
func ok(f scoped func(i64) i64, a Ref[Rk]) i64 { return f(1) }
func id[T](x T) T { return x }
func deep(g scoped func(scoped func(i64) i64) i64) i64 { return g(func(i i64) i64 { return i }) }
func call(h ` + lends + `, a Ref[Rk]) { h(func(i i64) i64 { return i }, a) }
func add(mut fs []` + keeps + `) { push(mut fs, keep) }
func take(h ` + keeps + `, a Ref[Rk]) { h(func(i i64) i64 { return i }, a) }
func main() i64 {
    a := new(Rk{fs: make([]func(i64) i64, 0)})
    var n = 0
    _ = n
    `
	refusals(t, pre, "\n    return 0\n}\n", [][2]string{
		{"call(ok, a)\n take(keep, a)", ""},
		{"take(ok, a)", ""}, // a lender keeps nothing, so it may stand for a keeper
		{"var fs = []" + lends + "{ok}\n fs[0](func(i i64) i64 {\n n = n + i\n return n }, a)", ""},
		{"var m = make(Map[i64, " + lends + "])\n map_set(mut m, 1, ok)\n h := map_get(m, 1)\n h(func(i i64) i64 {\n n = n + i\n return n }, a)", ""},
		{"call(keep, a)", "it may keep the closure, which is only lent here"},
		{"call(id(keep), a)", "cannot assign " + keeps + " to " + lends},
		{"f := F{h: keep}", "cannot assign"},
		{"fs := []" + lends + "{keep}", "cannot assign"},
		{"gs := []" + keeps + "{keep}\n var fs []" + lends + " = gs", "cannot assign []" + keeps + " to []" + lends},
		{"var fs = []" + lends + "{ok}\n add(mut fs)", "so the argument must be too"},
		{"var m = make(Map[i64, " + lends + "])\n map_set(mut m, 1, keep)", "map_set value: cannot assign"},
		{"var m = make(Map[i64, " + keeps + "])\n map_set(mut m, 1, keep)\n call(map_get(m, 1), a)", "cannot assign"},
		{"var m = make(Map[i64, []" + keeps + "])\n x := map_get(m, 1)\n call(x[0], a)", "cannot assign"},
		{"c := make(Chan[" + lends + "], 1)\n chan_send(c, keep)", "chan_send value: cannot assign"},
		{"c := make(Mutex[" + lends + "], ok)\n mutex_set(c, keep)", "mutex_set value: cannot assign"},
		{"c := make(Mutex[" + lends + "], keep)", "it may keep the closure"},
		{"c := make(Mutex[[]" + lends + "], []" + keeps + "{keep})", "initial value of the mutex: cannot assign"},
		{"c := make(Mutex[" + keeps + "], ok)\n h := mutex_get(c)\n h(func(i i64) i64 { return i }, a)", ""},
		{"c := make(Mutex[func(i64) i64], func(s str) str { return s })", "initial value of the mutex: cannot assign"},
		{"var u func(scoped func(func(i64) i64) i64) i64 = deep", "to func(scoped func(func(i64) i64) i64) i64\n"},
		{"var q M = K{r: a}", "expects scoped func(i64) i64, got func(i64) i64"},
		{"var q Ms = Ks{z: 1}", "does not match interface"},
	})
}
