package prover

import (
	"math/big"
	"sort"
	"sync"

	"aionc/proofcheck"
)

// Reasons are what the built-in prover hands to the separate checker (package proofcheck). Nothing
// here is trusted: a wrong or missing reason only means the checker does not confirm, and then the
// run-time check stays.

// reason says why a number is 0 or more. It is built only when somebody asks for it.
type reason struct {
	make  func() proofcheck.Step
	step  proofcheck.Step
	asked bool
	neg   *reason // of an `==`: why the number is 0 or less
	not0  func() proofcheck.Not0
}

func because(f func() proofcheck.Step) *reason { return &reason{make: f} }

func (r *reason) get() proofcheck.Step {
	if r == nil {
		return proofcheck.Step{}
	}
	if !r.asked {
		r.asked = true
		if r.make != nil {
			r.step = r.make()
		}
		r.make = nil // lets go of what it was built from
	}
	return r.step
}

func (r *reason) other() *reason {
	if r == nil {
		return nil
	}
	return r.neg
}

func (r *reason) apart() proofcheck.Not0 {
	if r == nil || r.not0 == nil {
		return proofcheck.Not0{}
	}
	return r.not0()
}

// confirms reports whether the checker accepts r as a reason for exactly c.
func confirms(c cons, r *reason) bool {
	switch c.op {
	case ">=":
		return proofcheck.Says(numOf(c.L), r.get())
	case "==":
		return proofcheck.Zero(numOf(c.L), r.get(), r.other().get())
	case "!=":
		return proofcheck.Never0(numOf(c.L), r.apart())
	}
	return false
}

var atomNums sync.Map // name of a product, division or remainder -> proofcheck.Num

// numOf writes l for the checker; products and divisions are written out down to the program's values.
func numOf(l lin) proofcheck.Num {
	names := make([]string, 0, len(l.c))
	for v := range l.c {
		names = append(names, v)
	}
	sort.Strings(names)
	parts := make([]proofcheck.Num, 0, len(names))
	for _, v := range names {
		n := numOfVar(v)
		if c := l.c[v]; c != 1 {
			n = n.Times(proofcheck.Int(c))
		}
		parts = append(parts, n)
	}
	return proofcheck.Int(l.k).Plus(parts...)
}

func numOfVar(v string) proofcheck.Num {
	at, ok := lookupNIAAtom(v)
	if !ok {
		return proofcheck.Name(v)
	}
	if n, ok := atomNums.Load(v); ok {
		return n.(proofcheck.Num)
	}
	var n proofcheck.Num
	switch a, b := numOf(at.Left), numOf(at.Right); at.Kind {
	case "div":
		n = proofcheck.Quo(a, b)
	case "mod":
		n = proofcheck.Rem(a, b)
	default:
		n = a.Times(b)
	}
	atomNums.Store(v, n)
	return n
}

// share is a reason counted n times, or many times when n is too small to hold it.
type share struct {
	n    int64
	many *big.Int
	why  *reason
}

func one(r *reason) share            { return share{n: 1, why: r} }
func times(n int64, r *reason) share { return share{n: n, why: r} }

// either is the reason for n >= 0 of an `==`, or the one for n <= 0.
func either(ge bool, r *reason) *reason {
	if ge {
		return r
	}
	return r.other()
}

func asNum(l lin) func() proofcheck.Num { return func() proofcheck.Num { return numOf(l) } }

// withoutFactor: d >= 0, given b >= 1 and the parts that add up to b*(d+1) - 1 >= 0.
func withoutFactor(d, b lin, bPos *reason, parts ...share) *reason {
	return quotient{b: b, bPos: bPos}.cancel(asNum(d), parts...)
}

// sumAs: d times goal, plus d-1, is the sum of the parts and a number that is 0 or more.
func sumAs(goal func() proofcheck.Num, d *big.Int, parts ...share) *reason {
	return because(func() proofcheck.Step {
		ps := make([]proofcheck.Part, len(parts))
		for i, p := range parts {
			ps[i] = proofcheck.Part{Times: p.many, Step: p.why.get()}
			if p.many == nil {
				ps[i].Times = big.NewInt(p.n)
			}
		}
		return proofcheck.Combine(goal(), d, ps...)
	})
}

func sum(goal lin, parts ...share) *reason {
	return sumAs(func() proofcheck.Num { return numOf(goal) }, big.NewInt(1), parts...)
}

func minus(goal lin) func() proofcheck.Num {
	return func() proofcheck.Num { return proofcheck.Int(0).Minus(numOf(goal)) }
}

func product(a, b *reason) *reason {
	return because(func() proofcheck.Step { return proofcheck.Product(a.get(), b.get()) })
}

// equal is the reason of an `==` from the reasons for both sides.
func equal(ge, le *reason) *reason { return &reason{make: ge.get, neg: le} }

// given: the program itself says c.
func given(c cons) *reason {
	l := lin{c: c.L.c, k: c.L.k}
	switch c.op {
	case "!=":
		return &reason{not0: func() proofcheck.Not0 { return proofcheck.GivenNot0(numOf(l)) }}
	case "==":
		return equal(because(func() proofcheck.Step { return proofcheck.Given(numOf(l)) }),
			because(func() proofcheck.Step { return proofcheck.Given(minus(l)()) }))
	}
	return because(func() proofcheck.Step { return proofcheck.Given(numOf(l)) })
}

// typed: l is a value of type ty, so it is at least the type's least value and at most its greatest.
func typed(l lin, ty string) (low, high *reason) {
	return because(func() proofcheck.Step { s, _ := proofcheck.OfType(numOf(l), ty); return s }),
		because(func() proofcheck.Step { _, s := proofcheck.OfType(numOf(l), ty); return s })
}

// outside: l is not 0 because side says l >= 1 or l <= -1.
func outside(l lin, side *reason) *reason {
	return &reason{not0: func() proofcheck.Not0 { return proofcheck.Outside(numOf(l), side.get()) }}
}

// offZero: side says n >= 0 and n is not 0, so n >= 1.
func offZero(side, not *reason) *reason {
	return because(func() proofcheck.Step { return proofcheck.OffZero(side.get(), not.apart()) })
}

// way is one branch that leads to a join: what the joined value is there, and why the claim holds.
type way struct {
	is  lin
	why *reason
}

// joined: goal holds for the new value atom, as it holds for what atom is on every way.
func joined(goal, atom lin, ways ...way) *reason {
	name := ""
	for v, a := range atom.c {
		if len(atom.c) != 1 || a != 1 || atom.k != 0 {
			return nil
		}
		name = v
	}
	return because(func() proofcheck.Step {
		ws := make([]proofcheck.Way, len(ways))
		for i, w := range ways {
			ws[i] = proofcheck.Way{Is: numOf(w.is), Step: w.why.get()}
		}
		return proofcheck.OnEvery(numOf(goal), name, ws...)
	})
}

// lowest are the reasons why l is at least its least value over the box, highest at most its greatest.
func (bx box) lowest(l lin) []share  { return bx.edge(l, true) }
func (bx box) highest(l lin) []share { return bx.edge(l, false) }

func (bx box) edge(l lin, low bool) []share {
	out := make([]share, 0, len(l.c)+2)
	for v, a := range l.c {
		iv := bx.get(v)
		n, why := a, iv.loWhy
		if a < 0 {
			n = -a
		}
		if (a > 0) != low {
			why = iv.hiWhy
		}
		out = append(out, share{n: n, why: why})
	}
	return out
}

// why is bx.proves with the reason.
func (bx box) why(c cons) (*reason, bool) {
	if !bx.proves(c) {
		return nil, false
	}
	switch c.op {
	case ">=":
		return sum(c.L, bx.lowest(c.L)...), true
	case "==":
		return equal(sum(c.L, bx.lowest(c.L)...), sumAs(minus(c.L), big.NewInt(1), bx.highest(c.L)...)), true
	}
	if lo, _, loInf, _ := bx.rngBig(c.L); !loInf && lo.Sign() > 0 {
		return outside(c.L, above(c.L, 1, bx.lowest(c.L)...)), true
	}
	return outside(c.L, below(c.L, -1, bx.highest(c.L)...)), true
}

// above: l >= k; below: l <= k.
func above(l lin, k int64, parts ...share) *reason {
	return sumAs(func() proofcheck.Num { return numOf(l).Minus(proofcheck.Int(k)) }, big.NewInt(1), parts...)
}

func below(l lin, k int64, parts ...share) *reason {
	return sumAs(func() proofcheck.Num { return proofcheck.Int(k).Minus(numOf(l)) }, big.NewInt(1), parts...)
}

func aboveBig(l lin, k *big.Int, parts ...share) *reason {
	return sumAs(func() proofcheck.Num { return numOf(l).Minus(proofcheck.Big(k)) }, big.NewInt(1), parts...)
}

func belowBig(l lin, k *big.Int, parts ...share) *reason {
	return sumAs(func() proofcheck.Num { return proofcheck.Big(k).Minus(numOf(l)) }, big.NewInt(1), parts...)
}

// quotient holds what is known of a / b and a % b for a >= 0 and b >= 1.
type quotient struct {
	a, b                        lin
	aNot, bPos                  *reason
	quo, rem, under, most, less *reason // as in proofcheck.Divided
}

// divide takes the reasons for a >= 0 and for b - 1 >= 0.
func divide(a, b lin, aNot, bPos *reason) quotient {
	var d proofcheck.Divided
	done := false
	get := func() proofcheck.Divided {
		if !done {
			d, done = proofcheck.Division(numOf(a), numOf(b), aNot.get(), bPos.get()), true
		}
		return d
	}
	return quotient{a: a, b: b, aNot: aNot, bPos: bPos,
		quo:   because(func() proofcheck.Step { return get().Quo }),
		rem:   because(func() proofcheck.Step { return get().Rem }),
		under: because(func() proofcheck.Step { return get().Below }),
		most:  because(func() proofcheck.Step { return get().Most }),
		less:  because(func() proofcheck.Step { return get().Less }),
	}
}

func (q quotient) divisor() *reason { return sum(q.b, one(q.bPos)) }

func (q quotient) cancel(d func() proofcheck.Num, parts ...share) *reason {
	return because(func() proofcheck.Step {
		b, one := numOf(q.b), proofcheck.Int(1)
		s := sumAs(func() proofcheck.Num { return b.Times(d().Plus(one)).Minus(one) }, big.NewInt(1), parts...)
		return proofcheck.Cancel(d(), q.divisor().get(), s.get())
	})
}

// atLeast: a / b >= e, given the reasons that add up to a - b*e >= 0.
func (q quotient) atLeast(e func() proofcheck.Num, parts ...share) *reason {
	return q.cancel(func() proofcheck.Num { return proofcheck.Quo(numOf(q.a), numOf(q.b)).Minus(e()) },
		append(parts, one(q.less), one(q.under))...)
}

// atMost: a / b <= e, given the reasons that add up to b*e + b - 1 - a >= 0.
func (q quotient) atMost(e func() proofcheck.Num, parts ...share) *reason {
	return q.cancel(func() proofcheck.Num { return e().Minus(proofcheck.Quo(numOf(q.a), numOf(q.b))) },
		append(parts, one(q.most), one(q.rem))...)
}

// side is a number with its range and the reasons for both ends.
type side struct {
	l         lin
	lo, hi    *big.Int
	low, high *reason
}

// productEdge: x*y >= edge, or <= edge when upper, as that is so at the four corners of the ranges.
func productEdge(x, y side, edge *big.Int, upper bool) *reason {
	return because(func() proofcheck.Step {
		if x.lo.Cmp(x.hi) != 0 && y.lo.Cmp(y.hi) == 0 {
			x, y = y, x
		}
		goal := func() proofcheck.Num {
			g := numOf(x.l).Times(numOf(y.l)).Minus(proofcheck.Big(edge))
			if upper {
				g = proofcheck.Int(0).Minus(g)
			}
			return g
		}
		if x.lo.Cmp(x.hi) == 0 {
			// x is the number a: x*y = (x-a)*(y-c) + c*(x-a) + a*y, where c is the least y.
			zero, other := x.low, x.high
			if upper {
				zero, other = other, zero
			}
			signed := func(n *big.Int, pos, neg *reason) share {
				if n.Sign() < 0 {
					return share{many: new(big.Int).Neg(n), why: neg}
				}
				return share{many: n, why: pos}
			}
			yLow, yHigh := y.low, y.high
			if upper {
				yLow, yHigh = yHigh, yLow
			}
			return sumAs(goal, big.NewInt(1), one(product(zero, y.low)), signed(y.lo, zero, other), signed(x.lo, yLow, yHigh)).get()
		}
		weight := func(a, b *big.Int) *big.Int {
			w := new(big.Int).Mul(a, b)
			if w.Sub(w, edge); upper {
				w.Neg(w)
			}
			return w
		}
		d := new(big.Int).Mul(new(big.Int).Sub(x.hi, x.lo), new(big.Int).Sub(y.hi, y.lo))
		return sumAs(goal, d,
			share{many: weight(x.lo, y.lo), why: product(x.high, y.high)},
			share{many: weight(x.lo, y.hi), why: product(x.high, y.low)},
			share{many: weight(x.hi, y.lo), why: product(x.low, y.high)},
			share{many: weight(x.hi, y.hi), why: product(x.low, y.low)}).get()
	})
}
