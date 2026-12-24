package proofcheck

import "math/big"

// What each run-time check needs, stated here a second time and not taken from the prover.

type intType struct {
	bits   uint
	signed bool
}

var intTypes = map[string]intType{
	"i8": {8, true}, "i16": {16, true}, "i32": {32, true}, "i64": {64, true},
	"u8": {8, false}, "u16": {16, false}, "u32": {32, false}, "u64": {64, false},
}

// limits returns the least and the greatest value of an integer type.
func limits(ty string) (lo, hi *big.Int, ok bool) {
	t, ok := intTypes[ty]
	if !ok {
		return nil, nil, false
	}
	one := big.NewInt(1)
	if !t.signed {
		return new(big.Int), new(big.Int).Sub(new(big.Int).Lsh(one, t.bits), one), true
	}
	half := new(big.Int).Lsh(one, t.bits-1)
	return new(big.Int).Neg(half), new(big.Int).Sub(half, one), true
}

// OfType takes from the prover that n is a value of type ty, or a length ("len").
func OfType(n Num, ty string) (low, high Step) {
	if ty == "len" {
		_, high = OfType(n, "i64")
		return step(n), high
	}
	lo, hi, ok := limits(ty)
	if !ok {
		return Step{}, Step{}
	}
	return step(n.Minus(Big(lo))), step(Big(hi).Minus(n))
}

func (s Step) says(n Num) bool { return s.OK() && same(*s.n, n) }

// InBounds reports that index up to index+width-1 are inside a sequence of this length.
func InBounds(index, length Num, width int64, low, high Step) bool {
	return width >= 1 && low.says(index) && high.says(length.Minus(index).Minus(Int(width)))
}

// Fits reports that a op b is a value of type ty; op is "+", "-" or "*".
func Fits(op string, a, b Num, ty string, low, high Step) bool {
	var n Num
	switch op {
	case "+":
		n = a.Plus(b)
	case "-":
		n = a.Minus(b)
	case "*":
		n = a.Times(b)
	default:
		return false
	}
	lo, hi, ok := limits(ty)
	return ok && low.says(n.Minus(Big(lo))) && high.says(Big(hi).Minus(n))
}

// Divides reports that a / b and a % b cannot stop: b is not 0, and it is not the least value
// divided by -1. edge says that b is not -1 or that a is not the least value.
func Divides(a, b Num, ty string, not0, edge Not0) bool {
	lo, _, ok := limits(ty)
	if !ok || !not0.is(b) {
		return false
	}
	return lo.Sign() == 0 || edge.is(b.Plus(Int(1))) || edge.is(a.Minus(Big(lo)))
}

// Result reports that is stands for a op b, rounded toward zero as in the program.
func Result(op string, a, b, is Num) bool {
	var x, y *big.Int
	fixed := false
	if op == "/" || op == "%" {
		var okA, okB bool
		x, okA = a.constant()
		y, okB = b.constant()
		if okB && y.Sign() == 0 {
			return false
		}
		if one := okB && y.IsInt64() && y.Int64() == 1; one && op == "/" {
			return Same(is, a)
		} else if one {
			return Same(is, Int(0))
		}
		fixed = okA && okB
	}
	switch {
	case op == "+":
		return Same(is, a.Plus(b))
	case op == "-":
		return Same(is, a.Minus(b))
	case op == "*":
		return Same(is, a.Times(b))
	case op == "/" && fixed:
		return Same(is, Big(new(big.Int).Quo(x, y)))
	case op == "%" && fixed:
		return Same(is, Big(new(big.Int).Rem(x, y)))
	case op == "/":
		return Same(is, Quo(a, b))
	case op == "%":
		return Same(is, Rem(a, b))
	}
	return false
}

// Same reports whether a and b are the same number. It also holds for two numbers too large to
// work with: no step about either is ever confirmed.
func Same(a, b Num) bool { return a.bad && b.bad || same(a, b) }

// Compares reports that `a op b` says "n rel 0", with rel one of ">=", "==" and "!=".
func Compares(op string, a, b, n Num, rel string) bool {
	switch op {
	case "<", "<=":
		op, a, b = map[string]string{"<": ">", "<=": ">="}[op], b, a
	case "==", "!=":
		return rel == op && (Same(n, a.Minus(b)) || Same(n, b.Minus(a)))
	}
	switch op {
	case ">":
		return rel == ">=" && Same(n, a.Minus(b).Minus(Int(1)))
	case ">=":
		return rel == ">=" && Same(n, a.Minus(b))
	}
	return false
}

// Says reports that s is "n >= 0", Zero that n is 0, Never0 that n is not 0.
func Says(n Num, s Step) bool { return s.says(n) }

func Zero(n Num, low, high Step) bool { return low.says(n) && high.says(Int(0).Minus(n)) }

func Never0(n Num, s Not0) bool { return s.is(n) }

// Impossible reports that s cannot be true, so what it follows from never happens.
func Impossible(s Step) bool {
	if !s.OK() {
		return false
	}
	k, ok := s.n.constant()
	return ok && k.Sign() < 0
}
