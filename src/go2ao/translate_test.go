package go2ao

import (
	"errors"
	"strings"
	"testing"
)

func TestTranslate(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"loop with continue runs the last part first", `for i := 0; i < 3; i++ { if i == 1 { continue }; println(i) }`, `
    var i i64 = 0
    for (i < 3) {
        if (i == 1) {
            i = (i + 1)
            continue
        }
        print_str(i64_to_str(i) + "\n")
        i = (i + 1)
    }`},
		{"swap", `a, b := 1, 2; a, b = b, a`, `
    var go_t1 i64 = 1
    var go_t2 i64 = 2
    var a i64 = go_t1
    var b i64 = go_t2
    a, b = b, a`},
		{"a name used twice", `x := 1; { x := x + 1; _ = x }; _ = x`, `
    var x i64 = 1
    var v_x1 i64 = (x + 1)
    _ = v_x1
    _ = x`},
		{"small integers and shifts", `var a uint8 = 1; var n uint = 3; a = a<<n | a &^ 1; _ = a`, `
    var a u8 = 1
    var n u64 = 3
    a = u8(u8(i64(a) << i64(n)) | u8(a & (255 - 1)))
    _ = a`},
		{"maps", `m := map[string]int{"a": 1}; m["b"]++; v, ok := m["c"]; _, _ = v, ok`, `
    var m Map[str, i64] = func() Map[str, i64] {
        var go_t1 = make(Map[str, i64])
        map_set(mut go_t1, "a", 1)
        return go_t1
    }()
    map_set(mut m, "b", (map_get(m, "b") + 1))
    var go_t2 str = "c"
    var go_t3 i64 = map_get(m, go_t2)
    var go_t4 bool = map_has(m, go_t2)
    var v i64 = go_t3
    var ok bool = go_t4
    var go_t5 i64 = v
    var go_t6 bool = ok
    _ = go_t5
    _ = go_t6`},
		{"a variable that Go lets nobody read", `func() (n int) { return 1 }()`, `
    func() i64 {
        var n i64 = 0
        _ = n
        return 1
    }()`},
		{"goroutine", `c, n := make(chan int), 1; go func(k int) { c <- k }(n + 1); n = 5; println(<-c, n)`, `
    var go_t1 Chan[i64] = make(Chan[i64])
    var go_t2 i64 = 1
    var c Chan[i64] = go_t1
    var n i64 = go_t2
    let go_t3 i64 = (n + 1)
    _ = thread_spawn(func() i64 {
        func(k i64) {
            assert(chan_send(c, k) == 0, "panic: send on closed channel")
        }(go_t3)
        return 0
    })
    n = 5
    print_str(i64_to_str(chan_recv(c)) + " " + i64_to_str(n) + "\n")`},
		{"range over a channel", `c := make(chan int, 2); c <- 1; close(c); for v := range c { if v == 0 { continue }; println(v) }`, `
    var c Chan[i64] = make(Chan[i64], 2)
    assert(chan_send(c, 1) == 0, "panic: send on closed channel")
    chan_close(c)
    let go_t1 Chan[i64] = c
    for true {
        go_t3, go_t2 := chan_recv(go_t1)
        if !go_t2 {
            break
        }
        var v i64 = go_t3
        if (v == 0) {
            continue
        }
        print_str(i64_to_str(v) + "\n")
    }`},
		{"receive two", `c := make(<-chan bool, uint8(3)); v, ok := <-c; _, ok = <-c; _, _ = <-c; <-c; println(v, ok, len(c))`, `
    var c Chan[bool] = make(Chan[bool], i64(3))
    go_t1, go_t2 := chan_recv(c)
    var v bool = go_t1
    var ok bool = go_t2
    _, go_t3 := chan_recv(c)
    ok = go_t3
    _ = chan_recv(c)
    _ = chan_recv(c)
    print_str(go_bool(v) + " " + go_bool(ok) + " " + i64_to_str(chan_len(c)) + "\n")
}

func go_bool(b bool) str {
    if b {
        return "true"
    }
    return "false"`},
		{"select", `a, b := make(chan int), make(chan string); select { case v := <-a: println(v); case <-b: default: println("none") }`, `
    var go_t1 Chan[i64] = make(Chan[i64])
    var go_t2 Chan[str] = make(Chan[str])
    var a Chan[i64] = go_t1
    var b Chan[str] = go_t2
    let go_t3 Chan[i64] = a
    let go_t4 Chan[str] = b
    switch chan_select(0, go_t3, go_t4) {
    case 0:
        var v i64 = chan_recv(go_t3)
        print_str(i64_to_str(v) + "\n")
    case 1:
        _ = chan_recv(go_t4)
    default:
        print_str("none" + "\n")
    }`},
		{"select with a send", `c := make(chan int); select { case c <- 1: default: println("full") }`, `
    var c Chan[i64] = make(Chan[i64])
    switch chan_try_send(c, 1) {
    case 1:
    case 0:
        print_str("full" + "\n")
    default:
        assert(false, "panic: send on closed channel")
    }`},
	} {
		got, err := Translate("x.go", []byte("package main\nfunc main() {"+c.src+"}\n"))
		if want := "func main() {" + c.want + "\n}\n"; err != nil || got != want {
			t.Errorf("%s: %v\n got: %s\nwant: %s", c.name, err, got, want)
		}
	}
}

// What cannot be spelled is refused with its name, and never written in some other way.
func TestUnsupported(t *testing.T) {
	for src, want := range map[string]string{
		`x := []int{1}; p := &x[0]; _ = p`:                         "address of an element",
		`x := struct{ a int }{}; p := &x.a; _ = p`:                 "address of a field",
		`x := [2]int{}; p := &x; for i := range *p { _ = i }`:      "range over a pointer to an array",
		`defer func() { recover() }()`:                             "built-in recover",
		`a := []int{1}; a, a[0] = nil, 2; _ = a`:                   "assignment whose targets depend on each other",
		`f := func() int { return 0 }; a := []int{1}; a[f()] += 1`: "assignment like += whose target has a call",
		`f := func(a []int) { a[0] = 1; a = nil }; f(nil)`:         "parameter that gets a new slice and new elements",
		`a := make(chan int); select { case a <- 1: case <-a: }`:   "select with a send and other cases",
		`a := make(chan int); a = nil; _ = a`:                      "nil channel",
		`L: x := 1; if x > 1 { goto L }`:                           "goto",
		`a := []int{1}; for copy(a, a) > 1 { }`:                    "built-in copy",
		`var c chan int; c <- 1`:                                   "nil channel",
	} {
		_, err := Translate("x.go", []byte("package main\nfunc main() {"+src+"}\n"))
		var no *Unsupported
		if !errors.As(err, &no) || no.Feature != want {
			t.Errorf("%s: got %v, want %q", src, err, want)
		}
	}
	for src, want := range map[string]string{
		`func f() (n int) { p := &n; *p = 1; return }`:                                            "address of a receiver or result",
		`func f[T any](p *T) {}`:                                                                  "pointer to a type parameter",
		`type E struct{}; func f(p *E) E { return *p }`:                                           "*p of an empty or generic struct",
		`type I interface { m(*int) }; type S struct{}; func (S) m(p *int) { *p = 1 }`:            "pointer that a method of an interface writes through",
		`type S struct{ n int }; func (s *S) m() { s.n = 1 }; func f(s *S) { g := s.m; g() }`:     "method value that writes through a pointer",
		`type S struct{ n int }; var l *S; func (s *S) m() { l = s }; func f(a []S) { a[0].m() }`: "method that keeps the address of its variable",
	} {
		_, err := Translate("x.go", []byte("package main\n"+src+"\n"))
		var no *Unsupported
		if !errors.As(err, &no) || no.Feature != want {
			t.Errorf("%s: got %v, want %q", src, err, want)
		}
	}
	if _, err := Translate("x.go", []byte("package main\nfunc main() { x }\n")); err == nil || !strings.Contains(err.Error(), "undefined") {
		t.Errorf("a file that Go refuses: %v", err)
	}
}

// Declarations of a package: what main gets for them.
func TestTranslateDeclarations(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"package variables", `
var n = 2
var seen int
func add(d int) { seen += d * n }
func init() { seen = 1 }
func main() { add(3); println(seen) }`, `
func add(d i64, n i64, mut seen i64) {
    seen += (d * n)
}
func go_init1(mut seen i64) {
    seen = 1
}
func main() {
    var seen i64 = 0
    var n i64 = 2
    go_init1(mut seen)
    add(3, n, mut seen)
    print_str(i64_to_str(seen) + "\n")
}`},
		{"generics", `
type P[K comparable, V any] struct { k K; v V }
func (p P[A, B]) Val() B { return p.v }
func mk[K comparable, V any](k K, v V) P[K, V] { return P[K, V]{k, v} }
func main() { println(mk(1, "a").Val()) }`, `
type P[K comparable, V any] struct {
    k K
    v V
}
func (p P[A, B]) Val() B {
    return p.v
}
func mk[v_K1 comparable, v_V1 any](v_k1 v_K1, v_v1 v_V1) P[v_K1, v_V1] {
    return P[v_K1, v_V1]{k: v_k1, v: v_v1}
}
func main() {
    print_str(mk[i64, str](1, "a").Val() + "\n")
}`},
		{"variadic function and method of a basic type", `
type T int
func (t T) plus(xs ...int) int { for _, x := range xs { t2 := x; _ = t2 }; return int(t) + len(xs) }
func main() { println(T(1).plus(), T(1).plus(2, 3), T(1).plus([]int{4}...)) }`, `
func go_T_plus(t i64, xs []i64) i64 {
    for _, go_t3 := range xs {
        var x i64 = go_t3
        var t2 i64 = x
        _ = t2
    }
    return (i64(t) + len(xs))
}
func main() {
    print_str(i64_to_str(go_T_plus(1, nil)) + " " + i64_to_str(go_T_plus(1, []i64{2, 3})) + " " + i64_to_str(go_T_plus(1, []i64{4})) + "\n")
}`},
		{"pointers", `
type S struct { n int }
func (s *S) inc() { s.n++ }
func set(p *S, q *int) { p.n = *q; *q = 5 }
func get(p *S) int { return p.n }
func main() { s := S{1}; s.inc(); k := 2; r := &S{}; set(r, &k); r.inc(); println(s.n, k, get(r), r == nil) }`, `
type S struct {
    n i64
}
func (s mut S) inc() {
    s.n = (s.n + 1)
}
func set(mut p Ref[S], mut q Ref[go_Box[i64]]) {
    p.n = q.V
    q.V = 5
}
func get(v_p1 Ref[S]) i64 {
    return v_p1.n
}
func main() {
    var v_s1 S = S{n: 1}
    v_s1.inc()
    var k Ref[go_Box[i64]] = new(go_Box[i64]{V: 2})
    var r Ref[S] = new(S{})
    set(mut r, mut k)
    r.inc()
    print_str(i64_to_str(v_s1.n) + " " + i64_to_str(k.V) + " " + i64_to_str(get(r)) + " " + go_bool((r == nil)) + "\n")
}

type go_Box[T any] struct {
    V T
}

func go_bool(b bool) str {
    if b {
        return "true"
    }
    return "false"
}`},
		{"what defer computes now", `
type S struct { n int }
func (s S) get(i int) { println(s.n, i) }
func (s *S) inc() { s.n++ }
func f(q *S) { k, p := 1, q; defer p.get(k); defer p.inc(); k = 2; p = &S{k}; same := 3; defer p.get(same) }
func main() { f(&S{1}) }`, `
type S struct {
    n i64
}
func (s S) get(i i64) {
    print_str(i64_to_str(s.n) + " " + i64_to_str(i) + "\n")
}
func (v_s1 mut Ref[S]) inc() {
    v_s1.n = (v_s1.n + 1)
}
func f(q Ref[S]) {
    var go_t3 i64 = 1
    var go_t4 Ref[S] = q
    var k i64 = go_t3
    var p Ref[S] = go_t4
    let go_t5 S = go_load_S(p)
    let go_t6 i64 = k
    defer go_t5.get(go_t6)
    var go_t7 Ref[S] = p
    defer go_t7.inc()
    k = 2
    p = new(S{n: k})
    var same i64 = 3
    let go_t8 S = go_load_S(p)
    defer go_t8.get(same)
}
func main() {
    f(new(S{n: 1}))
}

func go_load_S(p Ref[S]) S {
    return S{n: p.n}
}`},
		{"methods as values, fields without a name, no main", `
type S struct { a, _ int; _ bool }
func (s S) add(n int) int { return s.a + n }
var used, unused = 1, 2
func f(s S) bool { g, h := s.add, S.add; return g(used) == h(s, 1) && s == s }`, `
type S struct {
    a i64
    v_1 i64
    v_2 bool
}
func (s S) add(n i64) i64 {
    return (s.a + n)
}
func f(v_s1 S, used i64) bool {
    var go_t2 func(i64) i64 = func(go_t3 i64) i64 {
        return v_s1.add(go_t3)
    }
    var go_t4 func(S, i64) i64 = func(go_t5 S, go_t6 i64) i64 {
        return go_t5.add(go_t6)
    }
    var g func(i64) i64 = go_t2
    var h func(S, i64) i64 = go_t4
    return ((g(used) == h(v_s1, 1)) && go_eq_S(v_s1, v_s1))
}
func main() {
    var used i64 = 1
    var unused i64 = 2
    _ = unused
    _ = used
}

func go_eq_S(a S, b S) bool {
    return true && (a.a == b.a)
}`},
		{"method_ref_to_mut_iface", `
type Swapper interface { Swap() }
type H struct { n int }
func (h *H) Swap() { h.n = h.n + 1 }
func run(s Swapper) { s.Swap() }
func (h *H) Sort() { run(h) }
func main() { h := &H{}; h.Sort() }`, `
type Swapper interface {
    Swap() 
}
type H struct {
    n i64
}
func (h mut Ref[H]) Swap() {
    h.n = (h.n + 1)
}
func run(go_t2 Swapper) {
    var s Swapper = go_t2
    s.Swap()
}
func (v_h1 Ref[H]) Sort() {
    run(v_h1)
}
func main() {
    var v_h2 Ref[H] = new(H{})
    v_h2.Sort()
}`},
	} {
		got, err := Translate("x.go", []byte("package main\n"+c.src+"\n"))
		if want := strings.TrimPrefix(c.want, "\n") + "\n"; err != nil || got != want {
			t.Errorf("%s: %v\n got: %s\nwant: %s", c.name, err, got, want)
		}
	}
}
