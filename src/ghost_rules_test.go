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
    ghost var g i64 = 1
    ghost var d Ref[C] = c
    ghost var w W = W{R: c}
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
		{"ghost { h := func() i64 { return 5 } }", ""},
		{"ghost { a, b := two(5) var x = 1 x, _ = two(a) proof_assert(x == a) }", ""},
		{"g, v = two(5)", ""},
		{"ghost { g, _ = two(5) }", ""},
		{"ghost var s C = C{N: 1}\n    s.N = 2\n    ghost { s.Add(3) }", ""},
	})
}
