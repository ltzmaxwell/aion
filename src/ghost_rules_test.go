package main

import "testing"

// Each of these made a prover believe something that the program, which has no ghost code, does not do.
func TestGhostStaysInside(t *testing.T) {
	const (
		head = `package main
type C struct { N i64 }
type W struct { R Ref[C] }
type E enum { A }
func (c mut C) Add(x i64) { c.N = x }
func set(mut r Ref[C]) i64 requires !is_nil(r) { r.N = 5 return 5 }
func setw(mut w W) i64 { return 5 }
func two(v i64) (i64, i64) { return v, v }
func f(k i64, ghost gn i64) i64 {
    var v = k
    var c = new(C{N: k})
    ghost var g i64 = 1 ghost { _ = g }
    ghost var d Ref[C] = c ghost { _ = d }
    ghost var w W = W{R: c} ghost { _ = w }
    `
		tail  = "\n    return v }\nfunc main() { }\n"
		leave = "cannot leave a `ghost` block"
		ref   = "through its reference"
	)
	refusals(t, head, tail, [][2]string{
		{"ghost { return 5 }", "`return` " + leave},
		{"ghost { if k > 5 { return 5 } }", leave},
		{"ghost { if k > 5 { } else { return 5 } }", leave},
		{"ghost { with q := k { return 5 } }", leave},
		{"ghost { match E.A { A => { return 5 } } }", leave},
		{"ghost { switch k { case 1: return 5 } }", leave},
		{"ghost { ghost { return 5 } }", leave},
		{"for v < 3 { ghost { break } v++ }", "`break` " + leave},
		{"for v < 3 { v++ ghost { if k > 1 { continue } } }", "`continue` " + leave},
		{"h := func() i64 { ghost { return 5 } return k }\n    v = h()", leave},
		{"ghost { for true decreases 0 { return 5 } }", leave},
		{"ghost { _, v = two(5) }", "cannot mutate non-ghost variable \"v\""},
		{"_, v = two(gn)", "ghost variable \"gn\" cannot be used"},
		{"a, b := two(gn)\n    v = a + b", "ghost variable \"gn\" cannot be used"},
		{"d.N = 5", ref},
		{"ghost { d.N = 5 }", ref},
		{"ghost { set(mut d) }", ref},
		{"ghost { d.Add(5) }", ref},
		{"ghost { setw(mut w) }", ref},
		// nothing leaves
		{"ghost { for g < 3 decreases 3 - g { g = g + 1 if g == 2 { break } } }", ""},
		{"ghost { h := func() i64 { return 5 } _ = h }", ""},
		{"ghost { a, _ := two(5) var x = 1 x, _ = two(a) proof_assert(x == a) }", ""},
		{"g, v = two(5)", ""},
		{"ghost { g, _ = two(5) }", ""},
		{"ghost var s C = C{N: 1}\n    s.N = 2\n    ghost { s.Add(3) }", ""},
	})
}

const ghostCalleeSrc = `package main
type I interface { Get(n i64) i64 }
type S struct { a i64 }
type G struct { a i64 }
type T struct { a i64 }
type H struct { X I }
func (s S) Get(ghost n i64) i64 requires n > 5 { return s.a }
ghost func (g G) Get(n i64) i64 { return g.a }
func (t T) Get(n i64) i64 { return n }
func use(i I) i64 { return i.Get(3) }
func ap(f func(i64) i64) i64 { return f(1) }
func gp(ghost n i64) i64 { return 5 }
ghost func gf(n i64) i64 { return n }
ghost func two() (G, i64) { return G{a: 2}, 1 }
func real(ghost i I, v i64) i64 { return v }
`

// A caller through an interface or a function value knows nothing about ghost.
func TestGhostNotBehindInterfaceOrValue(t *testing.T) {
	const param, code = "has a `ghost` parameter \"n\"", "is ghost code, so it cannot be used as"
	refusals(t, ghostCalleeSrc+"func main() {\n    ", "\n}\n", [][2]string{
		{"print_i64(use(S{a: 4}))", param},
		{"ghost var i I = S{a: 4}", param},
		{"print_i64(ap(gp))", param},
		{"f := gp\n    print_i64(f(1))", param},
		{"print_i64(use(G{a: 4}))", code},
		{"var i I = T{a: 1}\n    i = G{a: 1}", code},
		{"var h = H{X: T{a: 1}}\n    h.X = G{a: 1}", code},
		{"var xs = []I{T{a: 1}}\n    xs[0] = G{a: 1}", code},
		{"print_i64(ap(gf))", code},
		{"f := gf\n    print_i64(f(1))", code},
	})
}

// S and G have the method's name but never stand behind I; ghost places may hold ghost code.
func TestGhostCalleeInGhostPlaces(t *testing.T) {
	runsWith(t, ghostCalleeSrc+`func main() {
    ghost var i I = G{a: 1}
    i = G{a: 2}
    ghost var h = H{X: G{a: 3}}
    h.X = G{a: 4}
    ghost var xs = []I{G{a: 1}}
    ghost { xs[0] = G{a: 2}
        var k = 1
        i, k = two() _ = i _ = k }
    ghost var f func(i64) i64 = gf ghost { _ = f }
    print_i64(use(T{a: 4}) * 10 + S{a: 1}.Get(7) + real(G{a: 1}, 5))
}
`, "36")
}
