// Package proofcheck confirms the arithmetic that lets the compiler leave out a run-time check.
// It shares no code with the prover: it adds up the reasons the prover hands over and compares
// them with its own statement of what each check needs. It cannot see whether the prover read
// the program correctly: that is what Given, GivenNot0, OfType and the ways of OnEvery state.
package proofcheck

import (
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// Num is a whole number written as a sum of products of named values. It has no upper limit.
type Num struct {
	terms map[string]term // by key; the key "" is the plain number
	bad   bool            // too large to work with: no step about it is confirmed
}

type term struct {
	names []string // sorted
	times *big.Int // never 0, never changed
}

const (
	maxTerms = 512
	maxKey   = 4096
	maxBits  = 2048
)

func key(names []string) string {
	var b strings.Builder
	for _, n := range names {
		b.WriteString(strconv.Itoa(len(n)))
		b.WriteByte(':')
		b.WriteString(n)
	}
	return b.String()
}

func build(ts []term) Num {
	out := Num{terms: map[string]term{}}
	for _, t := range ts {
		k := key(t.names)
		sum := new(big.Int).Set(t.times)
		if old, ok := out.terms[k]; ok {
			sum.Add(sum, old.times)
		}
		if sum.Sign() == 0 {
			delete(out.terms, k)
			continue
		}
		if len(k) > maxKey || sum.BitLen() > maxBits {
			return Num{bad: true}
		}
		out.terms[k] = term{t.names, sum}
	}
	if len(out.terms) > maxTerms {
		return Num{bad: true}
	}
	return out
}

func Big(k *big.Int) Num { return build([]term{{nil, k}}) }
func Int(k int64) Num    { return Big(big.NewInt(k)) }

// Name is the value the program calls name.
func Name(name string) Num { return build([]term{{[]string{"v" + name}, big.NewInt(1)}}) }

func (a Num) list() []term {
	out := make([]term, 0, len(a.terms))
	for _, t := range a.terms {
		out = append(out, t)
	}
	return out
}

func (a Num) Plus(b Num) Num {
	if a.bad || b.bad {
		return Num{bad: true}
	}
	return build(append(a.list(), b.list()...))
}

func (a Num) Times(b Num) Num {
	if a.bad || b.bad || len(a.terms)*len(b.terms) > maxTerms*8 {
		return Num{bad: true}
	}
	var out []term
	for _, x := range a.terms {
		for _, y := range b.terms {
			names := append(append([]string{}, x.names...), y.names...)
			sort.Strings(names)
			out = append(out, term{names, new(big.Int).Mul(x.times, y.times)})
		}
	}
	return build(out)
}

func (a Num) Minus(b Num) Num { return a.Plus(b.Times(Int(-1))) }

// text is the same for two numbers only when they are the same sum of products.
func (a Num) text() string {
	keys := make([]string, 0, len(a.terms))
	for k := range a.terms {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, a.terms[k].times.String(), k)
	}
	return key(parts)
}

// Quo and Rem are a / b and a % b, rounded toward zero as in the program. Nothing is known about
// them until Division is asked.
func Quo(a, b Num) Num { return divided("/", a, b) }
func Rem(a, b Num) Num { return divided("%", a, b) }

func divided(op string, a, b Num) Num {
	if a.bad || b.bad {
		return Num{bad: true}
	}
	return build([]term{{[]string{op + key([]string{a.text(), b.text()})}, big.NewInt(1)}})
}

func same(a, b Num) bool {
	if a.bad || b.bad || len(a.terms) != len(b.terms) {
		return false
	}
	for k, t := range a.terms {
		if u, ok := b.terms[k]; !ok || t.times.Cmp(u.times) != 0 {
			return false
		}
	}
	return true
}

// constant returns a's value when no name is left in it.
func (a Num) constant() (*big.Int, bool) {
	if a.bad || len(a.terms) > 1 {
		return nil, false
	}
	if len(a.terms) == 0 {
		return new(big.Int), true
	}
	t, ok := a.terms[""]
	return t.times, ok
}

// with puts is in the place of name; false when name is also inside a division or a product.
func (a Num) with(name string, is Num) (Num, bool) {
	if a.bad || is.bad {
		return Num{}, false
	}
	name = "v" + name
	inside := key([]string{name})
	var rest []term
	at := new(big.Int)
	for _, t := range a.terms {
		if len(t.names) == 1 && t.names[0] == name {
			at = t.times
			continue
		}
		for _, n := range t.names {
			if n == name || n[0] != 'v' && strings.Contains(n, inside) {
				return Num{}, false
			}
		}
		rest = append(rest, t)
	}
	return build(rest).Plus(is.Times(Big(at))), true
}
