package proofcheck

import (
	"math/big"
	"math/rand"
	"testing"
)

func one() *big.Int { return big.NewInt(1) }

// A sum that is off by one, a negative part, a missing step or no way at all confirms nothing.
func TestWrongReasonsAreRefused(t *testing.T) {
	x, y := Name("x"), Name("y")
	xs, ys := Given(x), Given(y)
	two := big.NewInt(2)
	good := []Step{
		Combine(x.Plus(y), one(), Part{one(), xs}, Part{one(), ys}),
		Combine(x, two, Part{one(), Given(x.Times(Int(2)).Plus(Int(1)))}), // 2x+1 >= 0
		Cancel(y, xs, Given(x.Times(y).Plus(x).Minus(Int(1)))),
		OffZero(xs, GivenNot0(x)),
		OnEvery(y, "y", Way{x, xs}, Way{Int(3), Combine(Int(3), one())}),
	}
	for i, s := range good {
		if !s.OK() {
			t.Errorf("good reason %d refused", i)
		}
	}
	q := Division(x, y, xs, Given(y.Minus(Int(1))))
	bad := []Step{
		{},
		Combine(x.Minus(Int(1)), one(), Part{one(), xs}),
		Combine(x, one(), Part{one(), Step{}}),
		Combine(x.Times(Int(-1)), one(), Part{big.NewInt(-1), xs}),
		Combine(x, big.NewInt(0), Part{one(), ys}),
		Combine(x, big.NewInt(-1), Part{one(), xs}),
		Combine(x, two, Part{one(), Given(x.Times(Int(2)).Plus(Int(2)))}), // x may be -1
		Combine(x, one(), Part{one(), ys}),
		Product(xs, Step{}),
		Cancel(y, xs, Given(x.Times(y))),
		OffZero(xs, GivenNot0(y)),
		OffZero(xs, Not0{}),
		OnEvery(y, "y"),
		OnEvery(y, "y", Way{x, ys}),
		OnEvery(y, "y", Way{x, xs}, Way{Int(3), Step{}}),
		OnEvery(Quo(y, x), "y", Way{x, Given(Quo(y, x))}),
		OnEvery(y.Times(y), "y", Way{x, Given(y.Times(y))}),
		Division(x, y, xs, ys).Quo,                     // y may be 0
		Division(x, y, ys, Given(y.Minus(Int(1)))).Rem, // about another number
	}
	for i, s := range bad {
		if s.OK() {
			t.Errorf("wrong reason %d confirmed", i)
		}
	}
	if !q.Quo.OK() || !q.Rem.OK() || !q.Below.OK() || !q.Most.OK() || !q.Less.OK() {
		t.Error("division of x >= 0 by y >= 1 refused")
	}
	huge := Name("a")
	for i := 0; i < 20; i++ {
		huge = huge.Times(huge.Plus(Name("b")))
	}
	if Given(huge).OK() || Combine(huge, one(), Part{one(), Given(huge)}).OK() {
		t.Error("a number too large to work with was used")
	}
}

func TestWhatEachCheckNeeds(t *testing.T) {
	i, n := Name("i"), Name("n")
	low, high := Given(i), Given(n.Minus(i).Minus(Int(1)))
	for _, tc := range []struct {
		what      string
		got, want bool
	}{
		{"index", InBounds(i, n, 1, low, high), true},
		{"index one too far", InBounds(i, n, 1, low, Given(n.Minus(i))), false},
		{"index without low", InBounds(i, n, 1, Step{}, high), false},
		{"index sides swapped", InBounds(i, n, 1, high, low), false},
		{"wide read", InBounds(i, n, 16, low, high), false},
		{"wide read", InBounds(i, n, 16, low, Given(n.Minus(i).Minus(Int(16)))), true},
		{"no width", InBounds(i, n, 0, low, Given(n.Minus(i))), false},
		{"u8 add", Fits("+", i, n, "u8", Given(i.Plus(n)), Given(Int(255).Minus(i).Minus(n))), true},
		{"u8 add to 256", Fits("+", i, n, "u8", Given(i.Plus(n)), Given(Int(256).Minus(i).Minus(n))), false},
		{"i8 sub", Fits("-", i, n, "i8", Given(i.Minus(n).Plus(Int(128))), Given(Int(127).Minus(i).Plus(n))), true},
		{"other operation", Fits("*", i, n, "i8", Given(i.Minus(n).Plus(Int(128))), Given(Int(127).Minus(i).Plus(n))), false},
		{"unknown type", Fits("+", i, n, "f64", Given(i.Plus(n)), Given(i.Plus(n))), false},
		{"u32 div", Divides(i, n, "u32", GivenNot0(n), Not0{}), true},
		{"i32 div", Divides(i, n, "i32", GivenNot0(n), Not0{}), false},
		{"i32 div, not -1", Divides(i, n, "i32", GivenNot0(n), GivenNot0(n.Plus(Int(1)))), true},
		{"i8 div, not least", Divides(i, n, "i8", GivenNot0(n), GivenNot0(i.Plus(Int(128)))), true},
		{"i8 div, wrong least", Divides(i, n, "i8", GivenNot0(n), GivenNot0(i.Plus(Int(127)))), false},
		{"div by another", Divides(i, n, "u8", GivenNot0(i), Not0{}), false},
		{"impossible", Impossible(Given(Int(-1))), true},
		{"possible", Impossible(Given(Int(0))) || Impossible(Given(i)) || Impossible(Step{}), false},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %v, want %v", tc.what, tc.got, tc.want)
		}
	}
	for ty, want := range map[string][2]string{"i8": {"-128", "127"}, "u16": {"0", "65535"},
		"i64": {"-9223372036854775808", "9223372036854775807"}, "u64": {"0", "18446744073709551615"}} {
		if lo, hi, _ := limits(ty); lo.String() != want[0] || hi.String() != want[1] {
			t.Errorf("%s: %s..%s", ty, lo, hi)
		}
	}
}

type point map[string]int64

func (a Num) at(p point) *big.Int {
	sum := new(big.Int)
	for _, t := range a.terms {
		v := new(big.Int).Set(t.times)
		for _, n := range t.names {
			v.Mul(v, big.NewInt(p[n]))
		}
		sum.Add(sum, v)
	}
	return sum
}

// Whatever steps are built from true ones, each confirmed step is true at the chosen point.
func TestConfirmedStepsAreTrue(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	confirmed := 0
	for round := 0; round < 4000; round++ {
		p := point{}
		for _, n := range []string{"a", "b", "c"} {
			p["v"+n] = int64(r.Intn(13) - 6)
		}
		num := func() Num {
			n := Int(int64(r.Intn(9) - 4))
			for _, v := range []string{"a", "b", "c"} {
				n = n.Plus(Name(v).Times(Int(int64(r.Intn(5) - 2))))
			}
			return n
		}
		steps := []Step{{}}
		add := func(s Step) {
			if s.OK() {
				confirmed++
				if s.n.at(p).Sign() < 0 {
					t.Fatalf("round %d: %s is below 0 at %v", round, s.n.text(), p)
				}
				steps = append(steps, s)
			}
		}
		pick := func() Step { return steps[r.Intn(len(steps))] }
		for i := 0; i < 12; i++ {
			n := num()
			switch r.Intn(6) {
			case 0, 1:
				if n.at(p).Sign() >= 0 {
					add(Given(n))
				}
			case 2:
				add(Product(pick(), pick()))
			case 3:
				a, b := pick(), pick()
				if a.OK() && b.OK() {
					d := int64(1 + r.Intn(3))
					goal := a.n.Plus(*b.n).Plus(Int(int64(r.Intn(3) - 1)))
					if d > 1 { // a goal whose d-fold is near the sum
						goal = n
						b = Given(goal.Times(Int(d)).Minus(*a.n).Plus(Int(int64(r.Intn(4)))))
						if b.n.at(p).Sign() < 0 {
							continue
						}
					}
					add(Combine(goal, big.NewInt(d), Part{one(), a}, Part{one(), b}))
				}
			case 4:
				if b := pick(); b.OK() {
					s := b.n.Times(n.Plus(Int(1))).Minus(Int(1))
					if s.at(p).Sign() >= 0 {
						add(Cancel(n, b, Given(s)))
					}
				}
			case 5:
				if s := pick(); s.OK() && s.n.at(p).Sign() != 0 {
					add(OffZero(s, GivenNot0(*s.n)))
				}
			}
		}
	}
	if confirmed < 10000 {
		t.Errorf("only %d steps confirmed", confirmed)
	}
}

// Division says only what whole-number division does, for every small a and b.
func TestDivisionIsTrue(t *testing.T) {
	a, b := Name("a"), Name("b")
	d := Division(a, b, Given(a), Given(b.Minus(Int(1))))
	q, r := Quo(a, b).list()[0].names[0], Rem(a, b).list()[0].names[0]
	for av := int64(0); av < 40; av++ {
		for bv := int64(1); bv < 40; bv++ {
			p := point{"va": av, "vb": bv, q: av / bv, r: av % bv}
			for i, s := range []Step{d.Quo, d.Rem, d.Below, d.Most, d.Less} {
				if s.n.at(p).Sign() < 0 {
					t.Fatalf("%d / %d: step %d is false", av, bv, i)
				}
			}
		}
	}
	if same(Quo(a, b), Quo(b, a)) || same(Quo(a, b), Rem(a, b)) || same(Quo(a, b), Name("a")) {
		t.Error("different divisions count as the same")
	}
}
