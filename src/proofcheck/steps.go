package proofcheck

import "math/big"

// Step is a confirmed "n is 0 or more"; only this package can make one. The empty Step is refused.
type Step struct{ n *Num }

// Not0 is a confirmed "n is not 0".
type Not0 struct{ n *Num }

func step(n Num) Step {
	if n.bad {
		return Step{}
	}
	return Step{&n}
}

func (s Step) OK() bool { return s.n != nil }
func (s Not0) OK() bool { return s.n != nil }

// Given takes "n is 0 or more" from the prover's reading of the program.
func Given(n Num) Step { return step(n) }

// GivenNot0 takes "n is not 0" from the prover's reading of the program.
func GivenNot0(n Num) Not0 {
	if n.bad {
		return Not0{}
	}
	return Not0{&n}
}

// Part is a step taken Times times; Times is not negative.
type Part struct {
	Times *big.Int
	Step  Step
}

// Combine confirms goal >= 0 from parts: d*goal + (d-1) minus all of them is a number >= 0.
// As goal is whole, d*goal >= -(d-1) means goal >= 0.
func Combine(goal Num, d *big.Int, parts ...Part) Step {
	if d.Sign() <= 0 {
		return Step{}
	}
	rest := goal.Times(Big(d)).Plus(Big(d)).Minus(Int(1))
	for _, p := range parts {
		if !p.Step.OK() || p.Times.Sign() < 0 {
			return Step{}
		}
		rest = rest.Minus(p.Step.n.Times(Big(p.Times)))
	}
	if k, ok := rest.constant(); !ok || k.Sign() < 0 {
		return Step{}
	}
	return step(goal)
}

// Product confirms that two numbers >= 0 have a product >= 0.
func Product(a, b Step) Step {
	if !a.OK() || !b.OK() {
		return Step{}
	}
	return step(a.n.Times(*b.n))
}

// Divided is what a >= 0 and b >= 1 say about q = a / b and r = a % b.
type Divided struct {
	Quo, Rem   Step // q >= 0, r >= 0
	Below      Step // r <= b - 1
	Most, Less Step // b*q + r <= a and b*q + r >= a
}

func Division(a, b Num, aNot, bPos Step) Divided {
	if !aNot.OK() || !bPos.OK() || !same(*aNot.n, a) || !same(*bPos.n, b.Minus(Int(1))) {
		return Divided{}
	}
	q, r := Quo(a, b), Rem(a, b)
	left := a.Minus(b.Times(q)).Minus(r)
	return Divided{step(q), step(r), step(b.Minus(Int(1)).Minus(r)), step(left), step(Int(0).Minus(left))}
}

// Cancel confirms d >= 0 from b >= 0 and b*(d+1) >= 1: a d below 0 would make b*(d+1) 0 or less.
func Cancel(d Num, b, s Step) Step {
	if !b.OK() || !s.OK() || !same(*s.n, b.n.Times(d.Plus(Int(1))).Minus(Int(1))) {
		return Step{}
	}
	return step(d)
}

// OffZero confirms n >= 1 from n >= 0 and n is not 0.
func OffZero(s Step, not Not0) Step {
	if !s.OK() || !not.is(*s.n) {
		return Step{}
	}
	return step(s.n.Minus(Int(1)))
}

func (s Not0) is(n Num) bool {
	return s.OK() && (same(*s.n, n) || same(*s.n, Int(0).Minus(n)))
}

// Outside confirms that n is not 0 from n >= 1 or n <= -1.
func Outside(n Num, s Step) Not0 {
	if s.OK() && (same(*s.n, n.Minus(Int(1))) || same(*s.n, Int(-1).Minus(n))) {
		return Not0{&n}
	}
	return Not0{}
}

// Way is one path to a point: there the name is Is, and Step is what holds.
type Way struct {
	Is   Num
	Step Step
}

// OnEvery confirms goal >= 0 where paths meet: it holds on each, with the name's value there.
func OnEvery(goal Num, name string, ways ...Way) Step {
	for _, w := range ways {
		at, ok := goal.with(name, w.Is)
		if !ok || !w.Step.OK() || !same(*w.Step.n, at) {
			return Step{}
		}
	}
	if len(ways) == 0 {
		return Step{}
	}
	return step(goal)
}
