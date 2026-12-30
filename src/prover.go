package main

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"os"
	"slices"
	"sort"
	"strings"

	"aionc/proofcheck"
)

// Decidable core: contracts are linearized over i64 params and checked
// against the box (interval) implied by the fn's own `requires`. Products of
// two non-constant forms become opaque atoms; anything else is "unknown".

type lin struct {
	c   map[string]int64
	k   int64
	why *reason // in a fact: why it holds; empty elsewhere
}

func linConst(k int64) lin  { return lin{c: map[string]int64{}, k: k} }
func linVar(n string) lin   { return lin{c: map[string]int64{n: 1}} }
func (a lin) isConst() bool { return len(a.c) == 0 }
func (a lin) scale(s int64) lin {
	r := linConst(a.k * s)
	if s != 0 {
		for v, x := range a.c {
			r.c[v] = x * s
		}
	}
	return r
}
func (a lin) add(b lin) lin {
	r := linConst(a.k + b.k)
	for v, x := range a.c {
		r.c[v] = x
	}
	for v, x := range b.c {
		if r.c[v] += x; r.c[v] == 0 {
			delete(r.c, v)
		}
	}
	return r
}

func (a lin) String() string {
	keys := make([]string, 0, len(a.c))
	for v := range a.c {
		keys = append(keys, v)
	}
	sort.Strings(keys)
	parts := []string{}
	for _, v := range keys {
		parts = append(parts, fmt.Sprintf("%d*%s", a.c[v], v))
	}
	parts = append(parts, fmt.Sprint(a.k))
	return strings.Join(parts, " + ")
}

// substLin replaces the variables in L by sub, which it leaves unchanged.
func substLin(L lin, sub map[string]lin) (lin, bool) {
	return substLinSeen(L, sub, map[string]lin{})
}

// substLinSeen rewrites each atom once: seen holds the ones already done.
func substLinSeen(L lin, sub, seen map[string]lin) (lin, bool) {
	r := linConst(L.k)
	for v, a := range L.c {
		sv, ok := sub[v]
		if !ok {
			sv, ok = seen[v]
		}
		if !ok {
			if at, isNIA := lookupNIAAtom(v); isNIA {
				sl, ok1 := substLinSeen(at.Left, sub, seen)
				if !ok1 {
					return lin{}, false // before the right side: a failure is not in seen
				}
				sr, ok2 := substLinSeen(at.Right, sub, seen)
				if !ok2 {
					return lin{}, false
				}
				switch at.Kind {
				case "mul":
					if sr.isConst() {
						var okS bool
						sv, okS = sl.safeScale(sr.k)
						if !okS {
							return lin{}, false
						}
					} else if sl.isConst() {
						var okS bool
						sv, okS = sr.safeScale(sl.k)
						if !okS {
							return lin{}, false
						}
					} else {
						sv = linVar(registerNIAAtom("mul", sl, sr))
					}
				case "div":
					if sl.isConst() && sr.isConst() && sr.k != 0 {
						if sl.k == math.MinInt64 && sr.k == -1 {
							return lin{}, false
						}
						sv = linConst(sl.k / sr.k)
					} else if sr.isConst() && sr.k == 1 {
						sv = sl
					} else {
						sv = linVar(registerNIAAtom("div", sl, sr))
					}
				case "mod":
					if sl.isConst() && sr.isConst() && sr.k != 0 {
						if sl.k == math.MinInt64 && sr.k == -1 {
							return lin{}, false
						}
						sv = linConst(sl.k % sr.k)
					} else if sr.isConst() && sr.k == 1 {
						sv = linConst(0)
					} else {
						sv = linVar(registerNIAAtom("mod", sl, sr))
					}
				default:
					return lin{}, false
				}
				ok = true
				seen[v] = sv
			}
		}
		if !ok {
			return lin{}, false
		}
		scaled, okS := sv.safeScale(a)
		if !okS {
			return lin{}, false
		}
		var okA bool
		r, okA = r.safeAdd(scaled)
		if !okA {
			return lin{}, false
		}
	}
	return r, true
}

// linearize maps an expression to a linear form; ok=false when out of the core.
func linearize(e Expr, env map[string]lin) (lin, bool) {
	switch x := e.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return lin{}, false
		}
		return linConst(x.Val), true
	case *BoolLitExpr:
		if x.Val {
			return linConst(1), true
		}
		return linConst(0), true
	case *IdentExpr:
		l, ok := env[x.Name]
		return l, ok
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			l, ok := env[id.Name+"."+x.Field]
			return l, ok
		}
		return lin{}, false
	case *CallExpr: // result atom of a composed (certified) call, or len(x), or old(x)
		if x.Callee == "old" && len(x.Args) == 1 {
			if ce, ok := x.Args[0].Expr.(*CallExpr); ok && ce.Callee == "len" && len(ce.Args) == 1 {
				if id, ok2 := ce.Args[0].Expr.(*IdentExpr); ok2 {
					k := "old:len(" + id.Name + ")"
					if l, ok3 := env[k]; ok3 {
						return l, true
					}
					return lin{}, false
				}
				if fe, ok2 := ce.Args[0].Expr.(*FieldExpr); ok2 {
					if id, ok3 := fe.X.(*IdentExpr); ok3 {
						k := "old:len(" + id.Name + "." + fe.Field + ")"
						if l, ok4 := env[k]; ok4 {
							return l, true
						}
						return lin{}, false
					}
				}
			}
			if fe, ok := x.Args[0].Expr.(*FieldExpr); ok {
				if id, ok := fe.X.(*IdentExpr); ok {
					k := "old:" + id.Name + "." + fe.Field
					if l, ok2 := env[k]; ok2 {
						return l, true
					}
					return lin{}, false
				}
			}
			if id, ok := x.Args[0].Expr.(*IdentExpr); ok {
				if l, ok2 := env["old:"+id.Name]; ok2 {
					return l, true
				}
				return lin{}, false
			}
		}
		// Integer casts (e.g. i8(x), u8(x), i32(x), u64(x)) may truncate or change sign,
		// so never treat them as mathematical identity in linearize.
		if x.Callee == "len" && len(x.Args) == 1 {
			if id, ok := x.Args[0].Expr.(*IdentExpr); ok {
				k := "len(" + id.Name + ")"
				if l, ok2 := env[k]; ok2 {
					return l, true
				}
				return lin{}, false
			}
			if fe, ok := x.Args[0].Expr.(*FieldExpr); ok {
				if base, ok2 := fe.X.(*IdentExpr); ok2 {
					k := "len(" + base.Name + "." + fe.Field + ")"
					if l, ok3 := env[k]; ok3 {
						return l, true
					}
					return lin{}, false
				}
			}
		}
		return lin{}, false
	case *UnaryExpr:
		if x.Op == "-" {
			l, ok := linearize(x.X, env)
			if !ok {
				return lin{}, false
			}
			return negated(l, 0)
		}
		if x.Op == "!" {
			l, ok := linearize(x.X, env)
			if !ok {
				return lin{}, false
			}
			return negated(l, 1)
		}
		return lin{}, false
	case *BinaryExpr:
		if x.Op != "+" && x.Op != "-" && x.Op != "*" && x.Op != "/" && x.Op != "%" {
			return lin{}, false
		}
		a, ok1 := linearize(x.Left, env)
		b, ok2 := linearize(x.Right, env)
		if !ok1 || !ok2 {
			return lin{}, false
		}
		// The separate checker does it again; a result it does not get is unknown.
		res, ok := arith(x.Op, a, b)
		if !ok || !proofcheck.Result(x.Op, numOf(a), numOf(b), numOf(res)) {
			return lin{}, false
		}
		return res, true
	}
	return lin{}, false
}

// negated is from - l, confirmed as in linearize.
func negated(l lin, from int64) (lin, bool) {
	res, ok := l.safeScale(-1)
	if ok && from != 0 {
		res, ok = linConst(from).safeAdd(res)
	}
	return res, ok && proofcheck.Result("-", proofcheck.Int(from), numOf(l), numOf(res))
}

// arith is a op b when it can be written down; op is one of + - * / %.
func arith(op string, a, b lin) (lin, bool) {
	switch op {
	case "+":
		return a.safeAdd(b)
	case "-":
		negB, okN := b.safeScale(-1)
		if !okN {
			return lin{}, false
		}
		return a.safeAdd(negB)
	case "*":
		if b.isConst() {
			return a.safeScale(b.k)
		}
		if a.isConst() {
			return b.safeScale(a.k)
		}
		return linVar(registerNIAAtom("mul", a, b)), true
	case "/":
		if a.isConst() && b.isConst() {
			if b.k == 0 || (a.k == math.MinInt64 && b.k == -1) {
				return lin{}, false
			}
			return linConst(a.k / b.k), true
		}
		if b.isConst() && b.k == 1 {
			return a, true
		}
		if b.isConst() && b.k == 0 {
			return lin{}, false
		}
		return linVar(registerNIAAtom("div", a, b)), true
	case "%":
		if a.isConst() && b.isConst() {
			if b.k == 0 || (a.k == math.MinInt64 && b.k == -1) {
				return lin{}, false
			}
			return linConst(a.k % b.k), true
		}
		if b.isConst() && b.k == 1 {
			return linConst(0), true
		}
		if b.isConst() && b.k == 0 {
			return lin{}, false
		}
		return linVar(registerNIAAtom("mod", a, b)), true
	}
	return lin{}, false
}

// cons is `L >= 0`, `L == 0` or `L != 0`.
type cons struct {
	L  lin
	op string
}

// constraints splits a contract on `&&` into linear constraints (supporting native bool & !expr).
func constraints(e Expr, env map[string]lin) ([]cons, bool) {
	switch x := e.(type) {
	case *BoolLitExpr:
		if x.Val {
			return []cons{{linConst(0), ">="}}, true
		}
		return []cons{{linConst(-1), ">="}}, true
	case *IdentExpr, *FieldExpr:
		l, ok := linearize(x, env)
		if !ok {
			return nil, false
		}
		// Bool variable `b` means `b == 1`
		return []cons{{l.add(linConst(-1)), "=="}}, true
	case *UnaryExpr:
		if x.Op == "!" {
			return negConstraints(x.X, env)
		}
		return nil, false
	case *BinaryExpr:
		if x.Op == "&&" {
			l, ok1 := constraints(x.Left, env)
			r, ok2 := constraints(x.Right, env)
			return append(l, r...), ok1 && ok2
		}
		a, ok1 := linearize(x.Left, env)
		c, ok2 := linearize(x.Right, env)
		if !ok1 || !ok2 {
			return nil, false
		}
		return cmpConstraints(x.Op, a, c)
	}
	return nil, false
}

// sameValue reports whether a and b are written the same, for the prover and for the checker.
func sameValue(a, b lin) bool {
	return linEqual(a, b) && proofcheck.Same(numOf(a), numOf(b))
}

// cmpConstraints encodes `a op c`; what the separate checker reads differently is unknown.
func cmpConstraints(op string, a, c lin) ([]cons, bool) {
	cs, ok := compared(op, a, c)
	if !ok || len(cs) != 1 || !proofcheck.Compares(op, numOf(a), numOf(c), numOf(cs[0].L), cs[0].op) {
		return nil, false
	}
	return cs, true
}

// compared is `a op c` as linear constraints, without overflowing on MinInt64 constants.
func compared(op string, a, c lin) ([]cons, bool) {
	switch op {
	case ">=":
		d, ok := safeSubLin(a, c)
		if !ok {
			return nil, false
		}
		return []cons{{d, ">="}}, true
	case ">": // a - c - 1, or a - (c + 1) so c == MinInt64 does not overflow
		if d, ok := safeSubLin(a, c); ok {
			if d1, ok1 := d.safeAdd(linConst(-1)); ok1 {
				return []cons{{d1, ">="}}, true
			}
		}
		c1, ok1 := c.safeAdd(linConst(1))
		if !ok1 {
			return nil, false
		}
		d1, ok := safeSubLin(a, c1)
		if !ok {
			return nil, false
		}
		return []cons{{d1, ">="}}, true
	case "<=":
		dn, ok := safeSubLin(c, a)
		if !ok {
			return nil, false
		}
		return []cons{{dn, ">="}}, true
	case "<": // c - 1 - a, using safeSubLin so MinInt64 operands do not overflow negation
		c1, ok1 := c.safeAdd(linConst(-1))
		if !ok1 {
			return nil, false
		}
		dn1, ok := safeSubLin(c1, a)
		if !ok {
			return nil, false
		}
		return []cons{{dn1, ">="}}, true
	case "==":
		d, ok := safeSubLin(a, c)
		if !ok {
			d, ok = safeSubLin(c, a)
		}
		if !ok {
			return nil, false
		}
		return []cons{{d, "=="}}, true
	case "!=":
		d, ok := safeSubLin(a, c)
		if !ok {
			d, ok = safeSubLin(c, a)
		}
		if !ok {
			return nil, false
		}
		return []cons{{d, "!="}}, true
	}
	return nil, false
}

// negConstraints returns the logical negation of a boolean/comparison expression.
func negConstraints(e Expr, env map[string]lin) ([]cons, bool) {
	switch x := e.(type) {
	case *BoolLitExpr:
		if x.Val {
			return []cons{{linConst(-1), ">="}}, true
		}
		return []cons{{linConst(0), ">="}}, true
	case *IdentExpr, *FieldExpr:
		l, ok := linearize(x, env)
		if !ok {
			return nil, false
		}
		// `!b` means `b == 0`
		return []cons{{l, "=="}}, true
	case *UnaryExpr:
		if x.Op == "!" {
			return constraints(x.X, env)
		}
		return nil, false
	case *BinaryExpr:
		if x.Op == "||" {
			// De Morgan: !(A || B) == (!A && !B)
			l, ok1 := negConstraints(x.Left, env)
			r, ok2 := negConstraints(x.Right, env)
			return append(l, r...), ok1 && ok2
		}
		a, ok1 := linearize(x.Left, env)
		c, ok2 := linearize(x.Right, env)
		if !ok1 || !ok2 {
			return nil, false
		}
		switch x.Op {
		case ">=":
			return cmpConstraints("<", a, c)
		case ">":
			return cmpConstraints("<=", a, c)
		case "<=":
			return cmpConstraints(">", a, c)
		case "<":
			return cmpConstraints(">=", a, c)
		case "==":
			return cmpConstraints("!=", a, c)
		case "!=":
			return cmpConstraints("==", a, c)
		}
	}
	return nil, false
}

// boxInfeasible reports whether (bx, facts) is statically contradictory (unreachable branch).
func boxInfeasible(bx box, facts []cons) bool {
	_, ok := contradiction(bx, facts)
	return ok
}

// contradiction is boxInfeasible with the reason, which says that -1 >= 0.
func contradiction(bx box, facts []cons) (*reason, bool) {
	never := linConst(-1)
	for _, iv := range bx {
		if !iv.loInf && !iv.hiInf && iv.lo > iv.hi {
			return sum(never, one(iv.loWhy), one(iv.hiWhy)), true
		}
	}
	for _, f := range facts {
		if f.L.isConst() {
			switch f.op {
			case ">=":
				if f.L.k < 0 {
					return sum(never, one(f.L.why)), true
				}
			case "==":
				if f.L.k < 0 {
					return sum(never, one(f.L.why)), true
				}
				if f.L.k > 0 {
					return sum(never, one(f.L.why.other())), true
				}
			case "!=":
				if f.L.k == 0 {
					return sum(never, one(offZero(sum(f.L), f.L.why))), true
				}
			}
		} else {
			lo, hi, li, hiInf := bx.rng(f.L)
			switch f.op {
			case ">=":
				if !hiInf && hi < 0 {
					return sum(never, append(bx.highest(f.L), one(f.L.why))...), true
				}
			case "==":
				if !hiInf && hi < 0 {
					return sum(never, append(bx.highest(f.L), one(f.L.why))...), true
				}
				if !li && lo > 0 {
					return sum(never, append(bx.lowest(f.L), one(f.L.why.other()))...), true
				}
			case "!=":
				if !li && !hiInf && lo == 0 && hi == 0 {
					atLeast1 := offZero(sum(f.L, bx.lowest(f.L)...), f.L.why)
					return sum(never, append(bx.highest(f.L), one(atLeast1))...), true
				}
			}
		}
	}
	return nil, false
}

func hasNIAVar(l lin) bool {
	for v := range l.c {
		if isNIAAtom(v) {
			return true
		}
	}
	return false
}

func contradictionNIA(bx box, facts []cons) (*reason, bool) {
	if r, ok := contradiction(bx, facts); ok {
		return r, true
	}
	if len(facts) <= 160 && hasAnyNIA(bx, facts, cons{}) {
		return contradiction(augmentNIA(bx, facts, cons{}))
	}
	return nil, false
}

func cloneBox(b box) box {
	r := make(box, len(b))
	for k, v := range b {
		r[k] = v
	}
	return r
}

func cloneFacts(fs []cons) []cons {
	if len(fs) == 0 {
		return nil
	}
	r := make([]cons, len(fs))
	copy(r, fs)
	return r
}

func cloneEnv(e map[string]lin) map[string]lin {
	r := make(map[string]lin, len(e))
	for k, v := range e {
		r[k] = v
	}
	return r
}

// addFact adds what the program itself says at this point.
func addFact(bx box, facts *[]cons, c cons) {
	c.L.why = given(c)
	learn(bx, facts, c)
}

// learn adds a fact with the reason it carries; without one, nothing built on it is confirmed.
func learn(bx box, facts *[]cons, c cons) {
	if c.op == "!=" {
		// A value that cannot be 0 and cannot be on one side of 0 is on the other side.
		lo, hi, loInf, hiInf := bx.rng(c.L)
		if d, ok := c.L.safeAdd(linConst(-1)); ok && !loInf && lo == 0 {
			d.why = offZero(sum(c.L, bx.lowest(c.L)...), c.L.why)
			c = cons{d, ">="}
		} else if n, ok := c.L.safeScale(-1); ok && !hiInf && hi == 0 {
			if d, ok := n.safeAdd(linConst(-1)); ok {
				d.why = offZero(sum(n, bx.highest(c.L)...), c.L.why)
				c = cons{d, ">="}
			}
		}
	}
	bx.narrow(c)
	if c.op == "==" {
		*facts = append(*facts, cons{c.L, ">="}, c)
		if neg, ok := c.L.safeScale(-1); ok {
			neg.why = c.L.why.other()
			*facts = append(*facts, cons{neg, ">="})
		}
	} else {
		*facts = append(*facts, c)
	}
	propagateBox(bx, *facts)
}

// propagateBox tightens single-variable interval bounds using multi-variable facts (e.g. a >= b && b >= 1 => a >= 1).
func propagateBox(bx box, facts []cons) {
	for pass := 0; pass < 3; pass++ {
		changed := false
		for _, f := range facts {
			if f.op != ">=" || len(f.L.c) < 2 {
				continue
			}
			for v, a := range f.L.c {
				if a != 1 && a != -1 {
					continue
				}
				// a*v + rest >= 0  =>  a*v + max(rest) >= 0
				rest := lin{c: map[string]int64{}, k: f.L.k}
				for u, cu := range f.L.c {
					if u != v {
						rest.c[u] = cu
					}
				}
				_, hi, _, hiInf := bx.rng(rest)
				if hiInf {
					continue
				}
				bound, ok := safeMul64(hi, -a)
				if !ok {
					continue
				}
				iv := bx.get(v)
				if a == 1 && (iv.loInf || bound > iv.lo) {
					iv.lo, iv.loInf = bound, false
					iv.loWhy = above(linVar(v), bound, append(bx.highest(rest), one(f.L.why))...)
					bx[v] = iv
					changed = true
				}
				if a == -1 && (iv.hiInf || bound < iv.hi) {
					iv.hi, iv.hiInf = bound, false
					iv.hiWhy = below(linVar(v), bound, append(bx.highest(rest), one(f.L.why))...)
					bx[v] = iv
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
}

func safeSub64(a, b int64) (int64, bool) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, false
	}
	return a - b, true
}

func safeSubLin(a, b lin) (lin, bool) {
	k, ok := safeSub64(a.k, b.k)
	if !ok {
		return lin{}, false
	}
	c := map[string]int64{}
	for v, cf := range a.c {
		c[v] = cf
	}
	for v, cf := range b.c {
		nv, ok2 := safeSub64(c[v], cf)
		if !ok2 {
			return lin{}, false
		}
		if nv == 0 {
			delete(c, v)
		} else {
			c[v] = nv
		}
	}
	return lin{k: k, c: c}, true
}

func safeAdd64(a, b int64) (int64, bool) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, false
	}
	return a + b, true
}

func safeMul64(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a == math.MinInt64 && b == -1 || b == math.MinInt64 && a == -1 {
		return 0, false
	}
	r := a * b
	if r/b != a {
		return 0, false
	}
	return r, true
}

func (a lin) safeScale(s int64) (lin, bool) {
	k, ok := safeMul64(a.k, s)
	if !ok {
		return lin{}, false
	}
	r := linConst(k)
	if s != 0 {
		for v, c := range a.c {
			sc, ok := safeMul64(c, s)
			if !ok {
				return lin{}, false
			}
			r.c[v] = sc
		}
	}
	return r, true
}

func (a lin) safeAdd(b lin) (lin, bool) {
	k, ok := safeAdd64(a.k, b.k)
	if !ok {
		return lin{}, false
	}
	r := linConst(k)
	for v, c := range a.c {
		r.c[v] = c
	}
	for v, c := range b.c {
		nv, ok := safeAdd64(r.c[v], c)
		if !ok {
			return lin{}, false
		}
		if nv == 0 {
			delete(r.c, v)
		} else {
			r.c[v] = nv
		}
	}
	return r, true
}

// provesRel soundly checks whether bx + facts imply c (fast QF_LIA core + sound QF_NIA/div/mod axioms).
func provesRel(bx box, facts []cons, c cons) bool {
	_, ok := prove(bx, facts, c)
	return ok
}

// prove is provesRel with the reason.
func prove(bx box, facts []cons, c cons) (*reason, bool) {
	if r, ok := proveCore(bx, facts, c); ok {
		return r, true
	}
	if hasAnyNIA(bx, facts, c) {
		nbx, nfacts := augmentNIA(bx, facts, c)
		return proveCore(nbx, nfacts, c)
	}
	return nil, false
}

// proveSure is prove that also asks the checker, for a proof that changes how the rest is read.
func proveSure(bx box, facts []cons, c cons) (*reason, bool) {
	r, ok := prove(bx, facts, c)
	return r, ok && confirms(c, r)
}

func sharesVar(a, b map[string]int64) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	for k := range a {
		if _, ok := b[k]; ok {
			return true
		}
	}
	return false
}

func provesRelCore(bx box, facts []cons, c cons) bool {
	_, ok := proveCore(bx, facts, c)
	return ok
}

// proveCore soundly checks whether bx + linear facts imply c.
func proveCore(bx box, facts []cons, c cons) (*reason, bool) {
	if r, ok := bx.why(c); ok {
		return r, true
	}
	switch c.op {
	case "==":
		neg, ok := c.L.safeScale(-1)
		if !ok {
			return nil, false
		}
		ge, ok := proveCore(bx, facts, cons{c.L, ">="})
		if !ok {
			return nil, false
		}
		le, ok := proveCore(bx, facts, cons{neg, ">="})
		return equal(ge, le), ok
	case ">=":
		// Sound integer rounding cut (Chvatal-Gomory): for integer L, k*L + (k-1) >= 0 <=> L >= 0.
		for _, scale := range []int64{1, 2, 3, 4} {
			sc, ok1 := c.L.safeScale(scale)
			if !ok1 {
				continue
			}
			target, ok2 := sc.safeAdd(linConst(scale - 1))
			if !ok2 {
				continue
			}
			// c.L times scale, plus scale-1, is left over the parts and what the box says of the rest.
			found := func(rest lin, parts ...share) (*reason, bool) {
				goal := func() proofcheck.Num { return numOf(c.L) }
				return sumAs(goal, big.NewInt(scale), append(bx.lowest(rest), parts...)...), true
			}
			if scale > 1 && bx.proves(cons{target, ">="}) {
				return found(target)
			}
			for _, f := range facts {
				if f.op != ">=" || (len(target.c) > 0 && !sharesVar(target.c, f.L.c)) {
					continue
				}
				// Try multiplier k = 1, plus any exact positive integer ratio matching a variable coef in target
				// (e.g. target has 64*n - 64*bid - tid - 1 >= 0 and fact has n - bid - 1 >= 0 => mult=64).
				mults := []int64{1}
				for v, cf := range f.L.c {
					if ct, ok := target.c[v]; ok && cf != 0 && ((ct > 0 && cf > 0) || (ct < 0 && cf < 0)) {
						if q := ct / cf; q > 1 && ct%cf == 0 {
							seenM := false
							for _, pm := range mults {
								if pm == q {
									seenM = true
									break
								}
							}
							if !seenM {
								mults = append(mults, q)
							}
						}
					}
				}
				for _, mult := range mults {
					negF, ok3 := f.L.safeScale(-mult)
					if !ok3 {
						continue
					}
					rem, ok4 := target.safeAdd(negF)
					if !ok4 {
						continue
					}
					if bx.proves(cons{rem, ">="}) {
						return found(rem, share{n: mult, why: f.L.why})
					}
					if mult != 1 {
						continue
					}
					for _, g := range facts {
						if g.op != ">=" || !sharesVar(rem.c, g.L.c) {
							continue
						}
						negG, ok5 := g.L.safeScale(-1)
						if !ok5 {
							continue
						}
						rem2, ok6 := rem.safeAdd(negG)
						if ok6 && bx.proves(cons{rem2, ">="}) {
							return found(rem2, one(f.L.why), one(g.L.why))
						}
					}
				}
			}
		}
	case "!=":
		for _, f := range facts {
			if f.op == "!=" && sameOrOpposite(f.L, c.L) {
				return f.L.why, true
			}
		}
		if l1, ok := c.L.safeAdd(linConst(-1)); ok {
			if r, ok := proveCore(bx, facts, cons{l1, ">="}); ok {
				return outside(c.L, r), true
			}
		}
		if neg, ok := c.L.safeScale(-1); ok {
			if l2, ok2 := neg.safeAdd(linConst(-1)); ok2 {
				if r, ok := proveCore(bx, facts, cons{l2, ">="}); ok {
					return outside(c.L, r), true
				}
			}
		}
	}
	return nil, false
}

// sameOrOpposite reports whether a and b, or a and -b, are the same form: one is 0 only when the other is.
func sameOrOpposite(a, b lin) bool {
	if d, ok := safeSubLin(a, b); ok && d.isConst() && d.k == 0 {
		return true
	}
	d, ok := a.safeAdd(b)
	return ok && d.isConst() && d.k == 0
}

// refutesRel checks whether bx + linear facts imply c is always false.
func refutesRel(bx box, facts []cons, c cons) bool {
	if bx.proves(c) {
		return false
	}
	if bx.refutes(c) {
		return true
	}
	switch c.op {
	case ">=":
		if neg, ok := c.L.safeScale(-1); ok {
			if l, ok2 := neg.safeAdd(linConst(-1)); ok2 {
				return provesRel(bx, facts, cons{l, ">="})
			}
		}
	case "==":
		return provesRel(bx, facts, cons{c.L, "!="})
	case "!=":
		return provesRel(bx, facts, cons{c.L, "=="})
	}
	return false
}

type ival struct {
	lo, hi       int64
	loInf, hiInf bool
	loWhy, hiWhy *reason // why the value is at least lo, at most hi
}

var unbounded = ival{loInf: true, hiInf: true}

type box map[string]ival

func (bx box) get(v string) ival {
	if iv, ok := bx[v]; ok {
		return iv
	}
	return unbounded
}

// rngBig returns the exact min/max of L over the box without int64 intermediate overflow.
func (bx box) rngBig(L lin) (lo, hi *big.Int, loInf, hiInf bool) {
	lo, hi = big.NewInt(L.k), big.NewInt(L.k)
	var aBig, boundBig, term big.Int
	for v, a := range L.c {
		iv := bx.get(v)
		l, h, li, hi2 := iv.lo, iv.hi, iv.loInf, iv.hiInf
		if a < 0 {
			l, h, li, hi2 = h, l, hi2, li
		}
		loInf = loInf || li
		hiInf = hiInf || hi2
		if !loInf {
			aBig.SetInt64(a)
			boundBig.SetInt64(l)
			term.Mul(&aBig, &boundBig)
			lo.Add(lo, &term)
		}
		if !hiInf {
			aBig.SetInt64(a)
			boundBig.SetInt64(h)
			term.Mul(&aBig, &boundBig)
			hi.Add(hi, &term)
		}
	}
	return
}

// rng returns the exact min/max of L over the box, independent of map iteration order.
func (bx box) rng(L lin) (lo, hi int64, loInf, hiInf bool) {
	lo, hi = L.k, L.k
	ovLo, ovHi := false, false
	for v, a := range L.c {
		iv := bx.get(v)
		l, h, li, hi2 := iv.lo, iv.hi, iv.loInf, iv.hiInf
		if a < 0 {
			l, h, li, hi2 = h, l, hi2, li
		}
		loInf = loInf || li
		hiInf = hiInf || hi2
		if !loInf && !ovLo {
			p, ok1 := safeMul64(a, l)
			s, ok2 := safeAdd64(lo, p)
			if !ok1 || !ok2 {
				ovLo = true
			} else {
				lo = s
			}
		}
		if !hiInf && !ovHi {
			p, ok1 := safeMul64(a, h)
			s, ok2 := safeAdd64(hi, p)
			if !ok1 || !ok2 {
				ovHi = true
			} else {
				hi = s
			}
		}
	}
	if (!loInf && ovLo) || (!hiInf && ovHi) {
		blo, bhi, bli, bhi2 := bx.rngBig(L)
		loInf, hiInf = bli, bhi2
		if !loInf {
			if blo.IsInt64() {
				lo = blo.Int64()
			} else {
				loInf = true
			}
		}
		if !hiInf {
			if bhi.IsInt64() {
				hi = bhi.Int64()
			} else {
				hiInf = true
			}
		}
	}
	return
}

func (bx box) proves(c cons) bool {
	lo, hi, li, hinf := bx.rngBig(c.L)
	switch c.op {
	case ">=":
		return !li && lo.Sign() >= 0
	case "==":
		return !li && !hinf && lo.Sign() == 0 && hi.Sign() == 0
	}
	return (!li && lo.Sign() > 0) || (!hinf && hi.Sign() < 0)
}

func (bx box) refutes(c cons) bool {
	lo, hi, li, hinf := bx.rngBig(c.L)
	switch c.op {
	case ">=":
		return !hinf && hi.Sign() < 0
	case "==":
		return (!li && lo.Sign() > 0) || (!hinf && hi.Sign() < 0)
	}
	return !li && !hinf && lo.Sign() == 0 && hi.Sign() == 0
}

// tighten narrows the range of a value by what the program itself says of it.
func (bx box) tighten(c cons) {
	c.L.why = given(c)
	bx.narrow(c)
}

// narrow does the same with the reason c carries.
func (bx box) narrow(c cons) {
	if len(c.L.c) != 1 || c.op == "!=" {
		return
	}
	for v, a := range c.L.c {
		if a != 1 && a != -1 {
			return
		}
		bound, ok := safeMul64(c.L.k, -a) // a*v + k >= 0  =>  v >= -k (a=1) or v <= k (a=-1)
		if !ok {
			return
		}
		iv := bx.get(v)
		low, high := c.L.why, c.L.why.other()
		if a == -1 {
			low, high = high, low
		}
		if (a == 1 || c.op == "==") && (iv.loInf || bound > iv.lo) {
			iv.lo, iv.loInf, iv.loWhy = bound, false, low
		}
		if (a == -1 || c.op == "==") && (iv.hiInf || bound < iv.hi) {
			iv.hi, iv.hiInf, iv.hiWhy = bound, false, high
		}
		bx[v] = iv
	}
}

type Obligation struct {
	Fn      string `json:"fn"`
	Kind    string `json:"kind"`
	Callee  string `json:"callee,omitempty"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	Claim   string `json:"claim,omitempty"` // the promise as written; Formula is the prover's own form of it
	Formula string `json:"formula"`
	Status  string `json:"status"`
	Solver  string `json:"solver,omitempty"`

	ConfirmedBy string `json:"confirmed_by,omitempty"` // a second prover with its own translation, that proved it too

	atExit bool // the rule of a changed `mut` parameter, when the function returns
}

func claimOf(e Expr) string { return sourceNames(formatExprShort(e)) }

// retPath is one way out of a function: the state there and, in env, its parameters and result.
type retPath struct {
	pstate
	vals []symVal
}

type prover struct {
	pstate
	ctx            context.Context // nil: no deadline
	z3Stopped      bool            // the real-time limit ended a z3 check of the current clause
	file           string
	exprTypes      map[Expr]TypeRef
	structs        map[string]*StructDecl
	enums          map[string]*EnumDecl
	funcs          map[string]*FnDecl
	fieldSummaries map[string]map[string]lin
	fnEff          map[*FnDecl]*effects
	lentEff        map[*FnDecl]*effects // see lentWrites
	lent           map[*FnDecl]bool
	ghostCache     map[*FnDecl]map[string]bool
	meaning        *Meaning
	checkMarks     map[CheckID]elisionState // nil when check elision recording is disabled (walkLit, nopanic)
	rules          *rulePlan
	exitSpan       Span      // the `return` being walked
	withEnds       []withEnd // `with mut` blocks around the current statement whose binding has a rule
	obs            []Obligation
	diag           *Diagnostic
	fresh          int
	doubts         int  // proofs the separate checker did not confirm, see sure
	shaken         bool // what the prover believes here rests on such a proof: nothing more is confirmed

	// Current function.
	fn            *FnDecl
	varTypes      map[string]string // integer type of each symbol
	inputs        map[string]bool   // symbols that stand for the function's inputs
	scopes        []map[string]*pvar
	keySeq        map[string]int
	byKey         map[string]*pvar
	unstable      map[string]bool // places another live name may write at any time
	jumps         []*jumpCtx
	returns       []retPath
	hasUnknownRet bool // a value-returning function may reach its end
	deferEff      *effects
	byRefCaptured map[string]bool
	ghostVars     map[string]bool
	np            *stopWalk  // set while judging a `nopanic` clause
	npAt          Span       // the expression being judged
	lit           *FnLitExpr // the inline function being judged, and the named one around it
	around        *FnDecl
	noLits        bool // leave inline functions alone
	hidden        []HiddenPromise
	ifaces        map[string]*InterfaceDecl
}

func (p *prover) isSpecOrGhost(e Expr) bool {
	return isSpecOnlyExpr(e) || exprHasGhostRef(e, p.funcs, p.ghostVars)
}

// isTier2Invariant reports whether an invariant uses Tier-2 predicates (spec-only, ghost,
// implication `==>`, or slice/map element indexing `xs[k]`) that Tier-1 LIA defers honestly
// as `tier2_pending` while preserving runtime checks unless discharged by Tier-2 Viper.
func (p *prover) isTier2Invariant(e Expr) bool {
	if p.isSpecOrGhost(e) {
		return true
	}
	var hasTier2 func(Expr) bool
	hasTier2 = func(ex Expr) bool {
		if ex == nil {
			return false
		}
		switch x := ex.(type) {
		case *IndexExpr:
			return true
		case *UnaryExpr:
			return hasTier2(x.X)
		case *BinaryExpr:
			if x.Op == "==>" {
				return true
			}
			return hasTier2(x.Left) || hasTier2(x.Right)
		case *FieldExpr:
			return hasTier2(x.X)
		case *CallExpr:
			for _, a := range x.Args {
				if hasTier2(a.Expr) {
					return true
				}
			}
		}
		return false
	}
	return hasTier2(e)
}

// structParamInvEnv builds a linear-prover environment mapping a struct invariant's
// binder (e.g. `p.reserve_x`) to the corresponding function parameter's field atoms
// (`pool.reserve_x`).
func (p *prover) structParamInvEnv(prm Param, sd *StructDecl, binder string) map[string]lin {
	invEnv := map[string]lin{}
	for _, fld := range sd.Fields {
		if isIntType(fld.Type.Name) || fld.Type.Name == "bool" {
			invEnv[binder+"."+fld.Name] = linVar(prm.Name + "." + fld.Name)
		}
		if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || plainTypeName(fld.Type.Name) == "Tensor" {
			invEnv["len("+binder+"."+fld.Name+")"] = linVar("len(" + prm.Name + "." + fld.Name + ")")
		}
	}
	return invEnv
}

// collectLinearConjuncts extracts all linear constraints from a top-level `&&` tree,
// returning `allLinear == false` if any conjunct falls outside Tier-1's linear fragment.
func collectLinearConjuncts(e Expr, env map[string]lin) ([]cons, bool) {
	if b, ok := e.(*BinaryExpr); ok && b.Op == "&&" {
		lc, lok := collectLinearConjuncts(b.Left, env)
		rc, rok := collectLinearConjuncts(b.Right, env)
		return append(lc, rc...), lok && rok
	}
	cs, ok := constraints(e, env)
	return cs, ok
}

// fnHasTier2Pre reports whether the current function declares any `requires`/`preserves`
// precondition or parameter struct invariant outside Tier-1's linear prover core
// (quantifiers, ghost specs, slice indexing, disjunctions, or nonlinear arithmetic).
// When true, Tier-1's dropped preconditions can make valid invariants or postconditions
// look unprovable in Tier-1 alone; those obligations stay runtime-checked / `tier2_pending`
// instead of producing false Tier-1 rejections before `--viper`.
func (p *prover) fnHasTier2Pre() bool {
	if p.fn == nil {
		return false
	}
	for _, prm := range p.fn.Params {
		if sd, ok := p.structDeclOf(prm.Type); ok && len(sd.Invariants) > 0 && !p.ruleFullyKnown(p.fn, prm, sd) {
			return true
		}
	}
	env := p.paramEnv(p.fn)
	for _, ct := range p.fn.Contracts {
		if ct.Kind != "requires" && ct.Kind != "preserves" {
			continue
		}
		if p.isTier2Invariant(ct.Expr) {
			return true
		}
		if _, ok := constraints(ct.Expr, env); !ok {
			return true
		}
	}
	return false
}

func proveFile(f *File) ([]Obligation, *Diagnostic) {
	return proveFileCtx(context.Background(), f)
}

// proveFileCtx is proveFile that stops, with E108_SANDBOX_TIMEOUT, once ctx is done.
func proveFileCtx(ctx context.Context, f *File) ([]Obligation, *Diagnostic) {
	obs, _, d := proveFileCtxWithCache(ctx, f, nil, true)
	return obs, d
}

// markCheck records one prover path's verdict for chk: the check is removed only when every path
// proves it and the separate checker confirms each of those proofs.
func (p *prover) markCheck(chk *CheckNode, proven, confirmed bool) {
	if p == nil || p.checkMarks == nil || chk == nil || chk.ID == 0 {
		return
	}
	st := elisionUnsafe
	if proven && confirmed && !p.shaken {
		st = elisionProven
	} else if proven {
		st = elisionUnconfirmed
	}
	p.checkMarks[chk.ID] = max(p.checkMarks[chk.ID], st)
}

// mergeCheckMarks folds per-function marks into p.checkMarks preserving unsafe dominance.
func (p *prover) mergeCheckMarks(src map[CheckID]elisionState) {
	if p == nil || p.checkMarks == nil {
		return
	}
	for id, st := range src {
		p.checkMarks[id] = max(p.checkMarks[id], st)
	}
}

// rebaseCachedProveHit adjusts cached obligation and contract line numbers when a function moved.
func rebaseCachedProveHit(fn *FnDecl, hit *CachedProveEntry) ([]Obligation, int, bool) {
	if hit.FnLine == 0 && fn.Span.Line > 0 && len(hit.Obligations) > 0 {
		return nil, 0, false
	}
	delta := 0
	if hit.FnLine > 0 && fn.Span.Line > 0 {
		delta = fn.Span.Line - hit.FnLine
	}
	obs := make([]Obligation, len(hit.Obligations))
	copy(obs, hit.Obligations)
	for i := range obs {
		obs[i].Line += delta
	}
	// Align ensures/preserves obligations directly to fn.Contracts in case whitespace changed.
	var ensSpans, presSpans []Span
	for _, ct := range fn.Contracts {
		switch ct.Kind {
		case "ensures":
			ensSpans = append(ensSpans, ct.Span)
		case "preserves":
			presSpans = append(presSpans, ct.Span)
		}
	}
	ei, pi := 0, 0
	for i := range obs {
		switch obs[i].Kind {
		case "ensures":
			if ei >= len(ensSpans) {
				return nil, 0, false
			}
			obs[i].Line, obs[i].Col = ensSpans[ei].Line, ensSpans[ei].Col
			ei++
		case "preserves":
			if pi >= len(presSpans) {
				return nil, 0, false
			}
			obs[i].Line, obs[i].Col = presSpans[pi].Line, presSpans[pi].Col
			pi++
		case "lemma":
			obs[i].Line, obs[i].Col = fn.Span.Line, fn.Span.Col
		}
	}
	if ei != len(ensSpans) || pi != len(presSpans) {
		return nil, 0, false
	}
	return obs, delta, true
}

// proveFileCtxWithCache proves f, reusing per-function Tier-1 results from store when
// !needElisions and the function's DefGraph.ProveKey matches.
func proveFileCtxWithCache(ctx context.Context, f *File, store *IncStore, needElisions bool) ([]Obligation, ProveCacheStats, *Diagnostic) {
	var stats ProveCacheStats
	m, err := requireMeaning(f, "proveFile")
	if err != nil {
		return nil, stats, &Diagnostic{ErrorCode: "E300_INTERNAL", File: f.Path, Message: err.Error()}
	}
	if needElisions {
		m.ResetCheckStates()
	}
	var marks map[CheckID]elisionState
	if needElisions {
		marks = map[CheckID]elisionState{}
	}
	p := &prover{
		ctx:            ctx,
		file:           f.Path,
		exprTypes:      f.ExprTypes,
		structs:        map[string]*StructDecl{},
		enums:          map[string]*EnumDecl{},
		funcs:          map[string]*FnDecl{},
		fieldSummaries: map[string]map[string]lin{},
		meaning:        m,
		checkMarks:     marks,
		rules:          rulesOf(f),
		ifaces:         map[string]*InterfaceDecl{},
	}
	for _, id := range f.Interfaces {
		p.ifaces[id.Name] = id
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		p.enums[ed.Name] = ed
	}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		p.structs[sd.Name] = sd
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		p.funcs[fn.Name] = fn
	}

	var dg *DefGraph
	useStore := store != nil && !f.cfg().NoCache && !needElisions && (f == nil || f.Sandbox == nil)
	if useStore {
		dg = buildDefGraph(f)
	}
	cachedEnds := map[string]fnEnd{}
	pendingEntries := map[string]*CachedProveEntry{}
	pendingKeys := map[string]string{}

	proveOne := func(fn *FnDecl) bool {
		if useStore {
			key := dg.ProveKey(fn.Name)
			if hit, ok := store.LookupProve(key); ok {
				if rebasedObs, lineDelta, okHit := rebaseCachedProveHit(fn, hit); okHit {
					stats.Hits++
					p.obs = append(p.obs, rebasedObs...)
					for _, hp := range hit.HiddenPromises {
						hp.Line += lineDelta
						p.hidden = append(p.hidden, hp)
					}
					if len(hit.FieldSummary) > 0 {
						fs := make(map[string]lin, len(hit.FieldSummary))
						for fld, cl := range hit.FieldSummary {
							cMap := make(map[string]int64, len(cl.C))
							for k, v := range cl.C {
								cMap[k] = v
							}
							fs[fld] = lin{c: cMap, k: cl.K}
						}
						p.fieldSummaries[fn.Name] = fs
					}
					if hit.EndSummary != nil && hit.EndSummary.Valid && !hit.EndSummary.Recursive {
						gaps := make([]endGap, len(hit.EndSummary.Gaps))
						copy(gaps, hit.EndSummary.Gaps)
						for i := range gaps {
							gaps[i].Span.Line += lineDelta
						}
						fe := fnEnd{fn: fn, gaps: gaps}
						for _, ec := range hit.EndSummary.Calls {
							if cfn := p.funcs[ec.FnName]; cfn != nil {
								sp := ec.Span
								sp.Line += lineDelta
								fe.calls = append(fe.calls, endCall{fn: cfn, sp: sp})
							}
						}
						if len(hit.EndSummary.Kept) > 0 {
							fe.kept = make(map[callClause]bool, len(hit.EndSummary.Kept))
							for _, kc := range hit.EndSummary.Kept {
								fe.kept[callClause{callee: kc.Callee, claim: kc.Claim, line: kc.Line + lineDelta, col: kc.Col}] = kc.Held
							}
						}
						cachedEnds[fn.Name] = fe
					}
					return true
				}
			}
			stats.Misses++
			beforeObs := len(p.obs)
			beforeHidden := len(p.hidden)
			p.proveFn(fn)
			if p.diag != nil {
				return false
			}
			fnObs := make([]Obligation, len(p.obs)-beforeObs)
			copy(fnObs, p.obs[beforeObs:])
			for i := range fnObs {
				if fnObs[i].Status != "proven" {
					fnObs[i].Solver = "runtime"
				} else if fnObs[i].Solver == "z3-smt2" || fnObs[i].Solver == "z3" {
					fnObs[i].Solver = "z3"
				} else {
					fnObs[i].Solver = "builtin"
				}
			}
			entry := &CachedProveEntry{
				Fn:          fn.Name,
				FnLine:      fn.Span.Line,
				Obligations: fnObs,
			}
			if len(p.hidden) > beforeHidden {
				entry.HiddenPromises = append([]HiddenPromise(nil), p.hidden[beforeHidden:]...)
			}
			if fs, ok := p.fieldSummaries[fn.Name]; ok && len(fs) > 0 {
				entry.FieldSummary = make(map[string]cachedLin, len(fs))
				for fld, l := range fs {
					cMap := make(map[string]int64, len(l.c))
					for k, v := range l.c {
						cMap[k] = v
					}
					entry.FieldSummary[fld] = cachedLin{C: cMap, K: l.k}
				}
			}
			pendingEntries[fn.Name] = entry
			pendingKeys[fn.Name] = key
			return true
		}
		stats.Misses++
		p.proveFn(fn)
		return p.diag == nil
	}

	// After an error the other functions are judged too, except those that call a function whose
	// effect on its `mut` arguments is now unknown: their errors may only follow from that.
	var bad []Diagnostic
	unclear := map[string]bool{}
	copies := map[string]bool{} // errors told once for all copies of a generic function
	tryOne := func(fn *FnDecl) {
		if len(unclear) > 0 {
			calls := false
			walkCalls(fn.Body, func(ce *CallExpr) {
				callee := f.ResolvedCalls[ce]
				calls = calls || unclear[ce.Callee] || callee != nil && unclear[callee.Name]
			})
			if calls {
				unclear[fn.Name] = true
				return
			}
		}
		if proveOne(fn) {
			return
		}
		d := *p.diag
		p.diag = nil
		if at := fmt.Sprint(d.ErrorCode, d.Span); fn.Template == nil || !copies[at] {
			bad = append(bad, d)
			copies[at] = fn.Template != nil
		}
		if p.fieldSummaries[fn.Name] == nil {
			unclear[fn.Name] = true
		}
	}

	var mainFn *FnDecl
	for _, fn := range f.Funcs {
		if fn.ExternABI != "" || fn.Imported || len(fn.TypeParams) > 0 {
			continue
		}
		if fn.Ghost {
			// Ghost functions and lemmas are verified exclusively by Tier-2 (Viper);
			// record honest `tier2_pending` obligations so Tier-1 never claims them proven.
			hasOb := false
			for _, ct := range fn.Contracts {
				if ct.Kind == "ensures" || ct.Kind == "preserves" {
					p.obs = append(p.obs, Obligation{Fn: fn.Name, Kind: ct.Kind, Line: ct.Span.Line, Col: ct.Span.Col, Claim: claimOf(ct.Expr),
						Formula: "ghost/lemma (requires --viper)", Status: "tier2_pending", Solver: "tier2-pending"})
					hasOb = true
				}
			}
			if !hasOb {
				p.obs = append(p.obs, Obligation{Fn: fn.Name, Kind: "lemma", Line: fn.Span.Line, Col: fn.Span.Col,
					Formula: "ghost/lemma body (requires --viper)", Status: "tier2_pending", Solver: "tier2-pending"})
			}
			continue
		}
		if fn.Name == "main" {
			mainFn = fn
			continue
		}
		if ctx.Err() != nil {
			return nil, stats, proveDeadlineDiag(f.Path, ctx)
		}
		tryOne(fn)
	}
	if mainFn != nil {
		if ctx.Err() != nil {
			return nil, stats, proveDeadlineDiag(f.Path, ctx)
		}
		tryOne(mainFn)
	}
	if len(bad) > 0 {
		return nil, stats, joinDiags(bad)
	}
	f.Nopanic = nil
	for _, fn := range f.Funcs {
		if fn.ExternABI == "" && !fn.Imported && !fn.Ghost && len(fn.TypeParams) == 0 {
			f.Nopanic = append(f.Nopanic, p.judgeNopanic(fn)...)
		}
	}
	f.Ends = nil
	used := usedTemplates(f)
	rec := p.recursionOf()
	for _, fn := range f.Funcs {
		if fn.ExternABI != "" || fn.Imported || fn.Ghost {
			continue
		}
		if len(fn.TypeParams) > 0 {
			if !used[fn] {
				f.Ends = append(f.Ends, fnEnd{fn: fn, gaps: []endGap{{Span: fn.Span, Why: "it is generic and is not used here, so it is not judged"}}})
			}
		} else {
			// Whether a function in a cycle, or run by a struct's rule, ends also depends on the bodies
			// of others, which its key does not cover: those are judged each time.
			alone := !rec.self[fn] && !p.rules.inRule[fn.Name]
			if ce, ok := cachedEnds[fn.Name]; ok && alone {
				f.Ends = append(f.Ends, ce)
				continue
			}
			e, d := p.judgeEnds(fn, rec)
			if d != nil {
				return nil, stats, d
			}
			f.Ends = append(f.Ends, e)
			if ent, ok := pendingEntries[fn.Name]; ok {
				canCacheEnd := alone
				for _, g := range e.gaps {
					if len(g.clauses) > 0 {
						canCacheEnd = false
						break
					}
				}
				if canCacheEnd {
					cfe := &cachedFnEnd{Valid: true, Recursive: rec.self[fn], Gaps: e.gaps}
					for _, ec := range e.calls {
						if ec.fn != nil {
							cfe.Calls = append(cfe.Calls, cachedEndCall{FnName: ec.fn.Name, Span: ec.sp})
						}
					}
					for kc, held := range e.kept {
						cfe.Kept = append(cfe.Kept, cachedKeptClause{
							Callee: kc.callee, Claim: kc.claim, Line: kc.line, Col: kc.col, Held: held,
						})
					}
					ent.EndSummary = cfe
				}
			}
		}
	}
	if useStore {
		for fnName, ent := range pendingEntries {
			store.PutProve(pendingKeys[fnName], ent)
		}
	}
	p.obs, f.UnprovenCalls = settleUnread(p.obs, f.Ends)
	f.HiddenPromises = p.hidden
	for _, u := range f.valueUses {
		if !slices.Contains(f.HiddenPromises, u.HiddenPromise) && !p.follows(u) {
			f.HiddenPromises = append(f.HiddenPromises, u.HiddenPromise)
		}
	}
	if d := p.checkBoundRefinements(f); d != nil {
		return nil, stats, d
	}
	// Also collect sound proof-opt elisions for imported package functions in isolated
	// elision-only passes (no Z3 calls, never alters f's certificate obligations, and
	// re-proves each imported body from its AST + runtime-checked requires/ensures so
	// forged certs can never bypass runtime checks).
	if needElisions && !f.cfg().NoProofOpt {
		for _, fn := range f.Funcs {
			if !fn.Imported || fn.ExternABI != "" || fn.Ghost || len(fn.TypeParams) > 0 || len(fn.Body) == 0 {
				continue
			}
			p.collectImportedElisions(fn)
		}
	}
	for i := range p.obs {
		if p.obs[i].Status != "proven" {
			p.obs[i].Solver = "runtime"
		} else if p.obs[i].Solver == "z3-smt2" || p.obs[i].Solver == "z3" {
			p.obs[i].Solver = "z3"
		} else {
			p.obs[i].Solver = "builtin"
		}
	}
	if ctx.Err() != nil {
		return nil, stats, proveDeadlineDiag(f.Path, ctx)
	}
	if needElisions {
		m.CommitMarks(p.checkMarks)
	}
	f.Elisions = newProofElisions(m)
	p.obs = append(p.obs, nopanicObligations(f.Nopanic)...)
	f.proved = slices.Clone(p.obs)
	return p.obs, stats, nil
}

func proveDeadlineDiag(file string, ctx context.Context) *Diagnostic {
	return &Diagnostic{ErrorCode: "E108_SANDBOX_TIMEOUT", File: file,
		Message: fmt.Sprintf("proof stopped: the build deadline passed (%v)", context.Cause(ctx))}
}

func (p *prover) structDeclOf(t TypeRef) (*StructDecl, bool) {
	if t.Name == "Ref" && t.DType != "" {
		sd, ok := p.structs[t.DType]
		return sd, ok
	}
	sd, ok := p.structs[t.Name]
	return sd, ok
}

func isIntType(name string) bool {
	switch name {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		return true
	}
	return false
}

func addIntTypeBounds(bx box, facts *[]cons, varName, tyName string) {
	switch tyName {
	case "i8":
		addFact(bx, facts, cons{linVar(varName).add(linConst(128)), ">="})
		addFact(bx, facts, cons{linVar(varName).scale(-1).add(linConst(127)), ">="})
	case "u8":
		addFact(bx, facts, cons{linVar(varName), ">="})
		addFact(bx, facts, cons{linVar(varName).scale(-1).add(linConst(255)), ">="})
	case "i16":
		addFact(bx, facts, cons{linVar(varName).add(linConst(32768)), ">="})
		addFact(bx, facts, cons{linVar(varName).scale(-1).add(linConst(32767)), ">="})
	case "u16":
		addFact(bx, facts, cons{linVar(varName), ">="})
		addFact(bx, facts, cons{linVar(varName).scale(-1).add(linConst(65535)), ">="})
	case "i32":
		addFact(bx, facts, cons{linVar(varName).add(linConst(2147483648)), ">="})
		addFact(bx, facts, cons{linVar(varName).scale(-1).add(linConst(2147483647)), ">="})
	case "u32":
		addFact(bx, facts, cons{linVar(varName), ">="})
		addFact(bx, facts, cons{linVar(varName).scale(-1).add(linConst(4294967295)), ">="})
	case "u64":
		addFact(bx, facts, cons{linVar(varName), ">="})
	}
}

// paramEnv names the entry value of everything tracked about fn's parameters.
func (p *prover) paramEnv(fn *FnDecl) map[string]lin {
	env := map[string]lin{}
	for _, prm := range fn.Params {
		if scalarType(prm.Type.Name) {
			env[prm.Name] = linVar(prm.Name)
		}
		if prm.Type.Name == "Slice" || prm.Type.Name == "str" || prm.Type.Name == "Map" || plainTypeName(prm.Type.Name) == "Tensor" {
			k := "len(" + prm.Name + ")"
			env[k] = linVar(k)
		}
		if sd, ok := p.structDeclOf(prm.Type); ok {
			for _, fld := range sd.Fields {
				if isIntType(fld.Type.Name) || fld.Type.Name == "bool" {
					k := prm.Name + "." + fld.Name
					env[k] = linVar(k)
				}
				if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || plainTypeName(fld.Type.Name) == "Tensor" {
					k := "len(" + prm.Name + "." + fld.Name + ")"
					env[k] = linVar(k)
				}
			}
		}
	}
	return env
}

// requiresState is the interval box + relational facts implied by fn's own linear `requires`.
func (p *prover) requiresState(fn *FnDecl) (box, []cons) {
	bx := box{}
	var facts []cons
	env := p.paramEnv(fn)
	for _, prm := range fn.Params {
		if prm.Type.Name == "Slice" || prm.Type.Name == "str" {
			addFact(bx, &facts, cons{linVar("len(" + prm.Name + ")"), ">="})
		}
		if isIntType(prm.Type.Name) {
			addIntTypeBounds(bx, &facts, prm.Name, prm.Type.Name)
		}
		if prm.Type.Name == "bool" {
			addFact(bx, &facts, cons{linVar(prm.Name), ">="})
			addFact(bx, &facts, cons{linVar(prm.Name).scale(-1).add(linConst(1)), ">="})
		}
		if sd, ok := p.structDeclOf(prm.Type); ok {
			for _, fld := range sd.Fields {
				k := prm.Name + "." + fld.Name
				if isIntType(fld.Type.Name) {
					addIntTypeBounds(bx, &facts, k, fld.Type.Name)
				}
				if fld.Type.Name == "bool" {
					addFact(bx, &facts, cons{linVar(k), ">="})
					addFact(bx, &facts, cons{linVar(k).scale(-1).add(linConst(1)), ">="})
				}
				if fld.Type.Name == "Slice" || fld.Type.Name == "str" {
					addFact(bx, &facts, cons{linVar("len(" + k + ")"), ">="})
				}
			}
		}
	}
	p.paramRuleFacts(fn, bx, &facts)
	for _, ct := range fn.Contracts {
		if ct.Kind != "requires" {
			continue
		}
		if cs, ok := p.clauseFacts(ct.Expr, fn, env); ok {
			for _, c := range cs {
				addFact(bx, &facts, c)
			}
		}
	}
	if p.np != nil && p.np.given != nil {
		if cs, ok := p.clauseFacts(p.np.given, fn, env); ok {
			for _, c := range cs {
				addFact(bx, &facts, c)
			}
		}
	}
	return bx, facts
}

func (p *prover) collectImportedElisions(fn *FnDecl) {
	pe := &prover{
		ctx:            p.ctx,
		file:           fn.File,
		exprTypes:      p.exprTypes,
		structs:        p.structs,
		enums:          p.enums,
		funcs:          p.funcs,
		fieldSummaries: map[string]map[string]lin{},
		meaning:        p.meaning,
		checkMarks:     map[CheckID]elisionState{},
		fnEff:          p.fnEff,
		lent:           p.lent,
		ghostCache:     p.ghostCache,
		rules:          p.rules,
		noLits:         true,
	}
	pe.beginFn(fn)
	pe.walkScoped(fn.Body)
	if pe.diag == nil {
		p.mergeCheckMarks(pe.checkMarks)
	}
}

func isVoidFn(fn *FnDecl) bool {
	return (fn.RetType.Name == "" || fn.RetType.Name == "void") && len(fn.RetTypes) == 0
}

func (p *prover) proveFn(fn *FnDecl) {
	p.beginFn(fn)
	ended := p.walkScoped(fn.Body)
	if p.diag != nil {
		return
	}
	if !ended && !p.dead() {
		if isVoidFn(fn) {
			p.exitSpan = fn.Span
			p.addReturn(nil)
		} else {
			p.hasUnknownRet = true
			p.notModelled(fn.EndSpan, "its end can be reached without a `return`", "return a value on every path")
		}
	}
	// Record exact linear post-state summary for mut struct fields when unambiguous.
	if len(p.returns) == 1 && !p.hasUnknownRet {
		retEnv := p.returns[0].env
		sum := map[string]lin{}
		for _, prm := range fn.Params {
			if prm.Mode != ModeMut {
				continue
			}
			sd, ok := p.structDeclOf(prm.Type)
			if !ok {
				continue
			}
			for _, fld := range sd.Fields {
				if fld.Type.Name != "i64" {
					continue
				}
				k := prm.Name + "." + fld.Name
				if l, ok := retEnv[k]; ok && p.isInputLin(l) {
					sum[k] = l
				}
			}
		}
		if len(sum) > 0 {
			p.fieldSummaries[fn.Name] = sum
		}
	}
	p.judgeEnsures(fn)
}

// judgeEnsures judges what fn promises about its end, at every way out of it.
func (p *prover) judgeEnsures(fn *FnDecl) {
	for _, ct := range fn.Contracts {
		if ct.Kind == "preserves" { // neither this prover nor the running program tests it at the end
			p.obs = append(p.obs, Obligation{Fn: fn.Name, Kind: "preserves", Line: ct.Span.Line, Col: ct.Span.Col, Claim: claimOf(ct.Expr),
				Formula: "still true at the end (requires --viper)", Status: "tier2_pending", Solver: "tier2-pending"})
		}
		if ct.Kind != "ensures" {
			continue
		}
		if p.isSpecOrGhost(ct.Expr) {
			p.obs = append(p.obs, Obligation{Fn: fn.Name, Kind: "ensures", Line: ct.Span.Line, Col: ct.Span.Col, Claim: claimOf(ct.Expr),
				Formula: "tier2-spec (requires --viper or --gnoprove)", Status: "tier2_pending", Solver: "tier2-pending"})
			continue
		}
		ob := Obligation{Fn: fn.Name, Kind: "ensures", Line: ct.Span.Line, Col: ct.Span.Col, Claim: claimOf(ct.Expr), Status: "unknown"}
		canCheck := !p.hasUnknownRet && len(p.returns) > 0
		if canCheck {
			allProven, mayTrap := p.exactInMath(ct.Expr, clauseLook(fn)), false
			var formula string
			usedZ3 := false
			p.z3Stopped = false
			for _, rp := range p.returns {
				if boxInfeasible(rp.bx, rp.facts) {
					continue
				}
				p.ranged, p.guards = rp.ranged, rp.guards
				env := p.ensuresEnv(fn, rp)
				fStr, st, z3 := p.judgeContractExpr(ct.Expr, env, ct.Span, fn, rp.bx, rp.facts, rp.incomplete || rp.inArm || rp.unsure > 0)
				if p.diag != nil {
					return
				}
				if formula == "" && fStr != "" {
					formula = fStr
				}
				if z3 {
					usedZ3 = true
				}
				if st != "proven" {
					allProven = false
				} else if !p.clauseArithOK(ct.Expr, env, clauseLook(fn), rp.bx, rp.facts) {
					mayTrap = true
				}
			}
			ob.Formula = formula
			if p.z3Stopped && !allProven {
				ob.Formula += z3StoppedNote
				fmt.Fprintf(os.Stderr, "%s:%d:%d: warning: %v (%v), so this ensures is unproven; a faster or less busy machine may prove it\n",
					p.file, ct.Span.Line, ct.Span.Col, errZ3Time, z3TimeLimit)
			}
			if mayTrap {
				ob.Formula += mayTrapNote
			}
			if allProven {
				ob.Status = "proven"
				if usedZ3 {
					ob.Solver = "z3-smt2"
				}
			}
		}
		if p.diag != nil {
			return
		}
		if p.np != nil && (p.hasUnknownRet || len(p.returns) > 0) {
			if ob.Status != "proven" {
				p.stop(byViperFn, nil, ct.Span, "this `ensures` is not proven", "strengthen the `requires`, or state less")
			} else if strings.HasSuffix(ob.Formula, mayTrapNote) {
				p.stop(byViperFn, nil, ct.Span, "this `ensures` may overflow while it is tested", "bound the values it uses with a `requires`")
			}
		}
		p.obs = append(p.obs, ob)
	}
}

// z3StoppedNote marks a clause left unproven by lack of real time, not by a decision of z3.
const z3StoppedNote = " [z3 stopped by the real-time safety limit]"

// mayTrapNote marks a clause that is never false, but whose own arithmetic can stop the program.
const mayTrapNote = " [its own arithmetic may trap]"

// ensuresEnv gives each name an ensures clause may use its value at the exit rp.
func (p *prover) ensuresEnv(fn *FnDecl, rp retPath) map[string]lin {
	env := map[string]lin{}
	for k, l := range p.paramEnv(fn) {
		env["old:"+k] = l
	}
	for k, l := range rp.env {
		env[k] = l
	}
	return env
}

// judgeContractExpr checks a conjunctive or disjunctive (implication `A || B`) postcondition
// under (bx, facts). Disjunction `A || B` holds iff A holds, B holds, or (bx, facts, !A) |= B.
func (p *prover) judgeContractExpr(e Expr, env map[string]lin, sp Span, fn *FnDecl, bx box, facts []cons, incomplete bool) (string, string, bool) {
	if cs, ok := constraints(e, env); ok {
		return p.judgeAt(cs, sp, fn, bx, facts, incomplete)
	}
	if b, ok := e.(*BinaryExpr); ok && b.Op == "==>" {
		// Split A ==> B: assume A and check B!
		posA, okPosA := constraints(b.Left, env)
		if okPosA {
			subBx := cloneBox(bx)
			subFacts := cloneFacts(facts)
			for _, c := range posA {
				addFact(subBx, &subFacts, c)
			}
			if boxInfeasible(subBx, subFacts) {
				return smtBoolContract(e, env), "proven", false
			}
			fStr, st, z3 := p.judgeContractExpr(b.Right, env, sp, fn, subBx, subFacts, incomplete)
			if p.diag != nil {
				return fStr, "unknown", z3
			}
			if st == "proven" {
				return smtBoolContract(e, env), "proven", z3
			}
		}
	}
	if b, ok := e.(*BinaryExpr); ok && b.Op == "||" {
		// Split A || B: assume !A and check B!
		negA, okNegA := negConstraints(b.Left, env)
		if okNegA {
			subBx := cloneBox(bx)
			subFacts := cloneFacts(facts)
			for _, c := range negA {
				addFact(subBx, &subFacts, c)
			}
			if boxInfeasible(subBx, subFacts) {
				// !A is impossible => A is always true => A || B holds!
				return smtBoolContract(e, env), "proven", false
			}
			fStr, st, z3 := p.judgeContractExpr(b.Right, env, sp, fn, subBx, subFacts, incomplete)
			if p.diag != nil {
				return fStr, "unknown", z3
			}
			if st == "proven" {
				return smtBoolContract(e, env), "proven", z3
			}
		}
		// Symmetric: assume !B and check A
		negB, okNegB := negConstraints(b.Right, env)
		if okNegB {
			subBx := cloneBox(bx)
			subFacts := cloneFacts(facts)
			for _, c := range negB {
				addFact(subBx, &subFacts, c)
			}
			if boxInfeasible(subBx, subFacts) {
				return smtBoolContract(e, env), "proven", false
			}
			fStr, st, z3 := p.judgeContractExpr(b.Left, env, sp, fn, subBx, subFacts, incomplete)
			if p.diag != nil {
				return fStr, "unknown", z3
			}
			if st == "proven" {
				return smtBoolContract(e, env), "proven", z3
			}
		}
		return smtBoolContract(e, env), "unknown", false
	}
	return "", "unknown", false
}

func (p *prover) hasOnlyInputVars(L lin, fn *FnDecl) bool {
	env := p.paramEnv(fn)
	bvars := map[string]bool{}
	collectBaseVars(L, bvars)
	for v := range bvars {
		if _, ok := env[v]; !ok {
			return false
		}
	}
	return true
}

// judgeAt proves every constraint under (bx, facts) (Tier 1: built-in LIA/interval, Tier 2: Z3 SMT-LIB2 if installed),
// or reports E302 with a concrete counterexample (only when every symbol in c is a genuine input variable,
// never when an over-approximated opaque atom or dropped path guard causes a spurious SAT model).
func (p *prover) judgeAt(cs []cons, sp Span, fn *FnDecl, bx box, facts []cons, incomplete bool) (string, string, bool) {
	status, parts, usedZ3 := "proven", []string{}, false
	canRefute := !incomplete && !p.fnHasTier2Pre()
	for _, c := range cs {
		parts = append(parts, c.L.String()+" "+c.op+" 0")
		if provesRel(bx, facts, c) {
			continue
		}
		ctx := p.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		z3Proven, z3Refuted, z3Cex, z3Ran, z3Err := checkWithZ3(ctx, bx, p.withTrapFacts(facts), c)
		if z3Err != nil && ctx.Err() == nil {
			p.z3Stopped = true
		}
		if z3Ran {
			if z3Proven {
				usedZ3 = true
				continue
			}
			if z3Refuted && p.hasOnlyInputVars(c.L, fn) && canRefute {
				if pt := p.fullPoint(fn, bx, z3Cex); p.pointRefutes(c, fn, bx, facts, pt) {
					p.diag = &Diagnostic{
						ErrorCode:      "E302_POSTCONDITION_UNPROVEN",
						File:           p.file,
						Span:           sp,
						Message:        fmt.Sprintf("postcondition of %q is false for some inputs satisfying its requires (%s %s 0)", fn.Name, c.L.String(), c.op),
						Counterexample: p.formatCex(fn, pt),
					}
					return strings.Join(parts, " && "), "unknown", true
				}
			}
		}
		status = "unknown"
		if canRefute {
			if cex := p.counterexample(c, fn, bx, facts); cex != nil {
				p.diag = &Diagnostic{
					ErrorCode:      "E302_POSTCONDITION_UNPROVEN",
					File:           p.file,
					Span:           sp,
					Message:        fmt.Sprintf("postcondition of %q is false for some inputs satisfying its requires (%s %s 0)", fn.Name, c.L.String(), c.op),
					Counterexample: cex,
				}
			}
		}
	}
	return strings.Join(parts, " && "), status, usedZ3
}

// pathFactsHold reports whether every fact is true at input pt. A fact about a value that is not an
// input cannot be checked there, so it counts as false: pt may not reach this exit.
func pathFactsHold(facts []cons, env map[string]lin, pt map[string]int64) bool {
	for _, f := range facts {
		bvars := map[string]bool{}
		collectBaseVars(f.L, bvars)
		for v := range bvars {
			if _, ok := env[v]; !ok {
				return false
			}
		}
		if !evalCons(f, pt) {
			return false
		}
	}
	return true
}

// withTrapFacts adds what must hold at an exit because the path would have trapped otherwise.
func (p *prover) withTrapFacts(facts []cons) []cons {
	out := append(facts[:len(facts):len(facts)], p.guards...)
	for _, r := range p.ranged {
		lo, hi, _, ok := intTypeBigBounds(r.ty)
		if !ok {
			continue
		}
		if neg, okN := r.L.safeScale(-1); okN && hi.IsInt64() {
			if d, okA := neg.safeAdd(linConst(hi.Int64())); okA {
				out = append(out, cons{d, ">="})
			}
		}
		if lo.IsInt64() && lo.Int64() != math.MinInt64 {
			if d, okA := r.L.safeAdd(linConst(-lo.Int64())); okA {
				out = append(out, cons{d, ">="})
			}
		}
	}
	return out
}

// fullPoint completes a solver model with a value for every input it left open.
func (p *prover) fullPoint(fn *FnDecl, bx box, model map[string]any) map[string]int64 {
	pt := map[string]int64{}
	for v := range p.paramEnv(fn) {
		if n, ok := model[v].(int64); ok {
			pt[v] = n
			continue
		}
		iv := bx.get(v)
		if !iv.loInf && iv.lo > 0 {
			pt[v] = iv.lo
		} else if !iv.hiInf && iv.hi < 0 {
			pt[v] = iv.hi
		}
	}
	return pt
}

// pointRefutes reports whether input pt reaches this exit without trapping and violates c there.
func (p *prover) pointRefutes(c cons, fn *FnDecl, bx box, facts []cons, pt map[string]int64) bool {
	if !evalConsFalse(c, pt) || !p.requiresHold(fn, pt) {
		return false
	}
	env := p.paramEnv(fn)
	for v := range env {
		if iv := bx.get(v); (!iv.loInf && pt[v] < iv.lo) || (!iv.hiInf && pt[v] > iv.hi) {
			return false
		}
	}
	if !pathFactsHold(facts, env, pt) || !pathFactsHold(p.guards, env, pt) {
		return false
	}
	for _, r := range p.ranged {
		if !p.hasOnlyInputVars(r.L, fn) {
			continue
		}
		v, ok := evalLinVal(r.L, pt)
		lo, hi, _, okT := intTypeBigBounds(r.ty)
		if !ok || !okT || big.NewInt(v).Cmp(lo) < 0 || big.NewInt(v).Cmp(hi) > 0 {
			return false
		}
	}
	return true
}

func (p *prover) formatCex(fn *FnDecl, pt map[string]int64) map[string]any {
	cex := map[string]any{}
	show := func(name string, ty TypeRef) {
		switch {
		case ty.Name == "bool":
			cex[name] = pt[name] != 0
		case isIntType(ty.Name):
			cex[name] = pt[name]
		case isSeqType(ty.Name):
			cex["len("+name+")"] = pt["len("+name+")"]
		}
	}
	for _, prm := range fn.Params {
		if sd, ok := p.structDeclOf(prm.Type); ok {
			for _, fld := range sd.Fields {
				show(prm.Name+"."+fld.Name, fld.Type)
			}
		} else {
			show(prm.Name, prm.Type)
		}
	}
	return cex
}

// counterexample searches box vertices and a small bounded lattice for a point
// that satisfies all `requires` AND path branch `facts`, while violating c.
func (p *prover) counterexample(c cons, fn *FnDecl, bx box, facts []cons) map[string]any {
	env := p.paramEnv(fn)
	bvars := map[string]bool{}
	collectBaseVars(c.L, bvars)
	for v := range bvars {
		if _, ok := env[v]; !ok {
			return nil // opaque atom: no concrete witness
		}
	}
	for _, dir := range []int64{-1, 1} {
		for _, K := range []int64{0, 1, 10, 1000, 1000000} {
			pt := map[string]int64{}
			for v := range env {
				want := dir * c.L.c[v] // dir=-1 minimizes L, dir=1 maximizes it
				iv := bx.get(v)
				switch {
				case want < 0 && !iv.loInf:
					pt[v] = iv.lo
				case want < 0 && !iv.hiInf:
					pt[v] = iv.hi - K
				case want < 0:
					pt[v] = -K
				case !iv.hiInf:
					pt[v] = iv.hi
				case !iv.loInf:
					pt[v] = iv.lo + K
				default:
					pt[v] = K
				}
			}
			if p.pointRefutes(c, fn, bx, facts, pt) {
				return p.formatCex(fn, pt)
			}
		}
	}
	// Small bounded search for 1-4 variable relational & nonlinear counterexamples.
	vars := make([]string, 0, len(bvars))
	for v := range bvars {
		vars = append(vars, v)
	}
	sort.Strings(vars)
	if len(vars) >= 1 && len(vars) <= 4 {
		base := map[string]int64{}
		for v := range env {
			iv := bx.get(v)
			if !iv.loInf {
				base[v] = iv.lo
			} else if !iv.hiInf {
				base[v] = iv.hi
			}
		}
		maxSpan := int64(12)
		if len(vars) == 4 {
			maxSpan = 4
		}
		valsFor := func(v string) []int64 {
			iv := bx.get(v)
			lo := int64(-2)
			hi := int64(8)
			if !iv.loInf && iv.lo > lo {
				lo = iv.lo
			}
			if !iv.hiInf && iv.hi < hi {
				hi = iv.hi
			}
			if hi-lo > maxSpan {
				hi = lo + maxSpan
			}
			var out []int64
			for x := lo; x <= hi; x++ {
				out = append(out, x)
			}
			return out
		}
		var dfs func(idx int) bool
		dfs = func(idx int) bool {
			if idx == len(vars) {
				return p.pointRefutes(c, fn, bx, facts, base)
			}
			v := vars[idx]
			for _, x := range valsFor(v) {
				base[v] = x
				if dfs(idx + 1) {
					return true
				}
			}
			return false
		}
		if dfs(0) {
			return p.formatCex(fn, base)
		}
	}
	return nil
}

func evalCons(c cons, pt map[string]int64) bool {
	v, ok := evalLinVal(c.L, pt)
	if !ok {
		return false
	}
	switch c.op {
	case ">=":
		return v >= 0
	case "==":
		return v == 0
	}
	return v != 0
}

func evalConsFalse(c cons, pt map[string]int64) bool {
	v, ok := evalLinVal(c.L, pt)
	if !ok {
		return false // undefined (e.g. div by 0): not a valid counterexample
	}
	switch c.op {
	case ">=":
		return v < 0
	case "==":
		return v != 0
	}
	return v == 0
}

func (p *prover) requiresHold(fn *FnDecl, pt map[string]int64) bool {
	env := p.paramEnv(fn)
	for _, prm := range fn.Params {
		if sd, ok := p.structDeclOf(prm.Type); ok {
			for _, inv := range sd.Invariants {
				invEnv := p.structParamInvEnv(prm, sd, inv.Binder)
				cs, allLin := collectLinearConjuncts(inv.Expr, invEnv)
				if !allLin {
					return false
				}
				for _, c := range cs {
					if !evalCons(c, pt) {
						return false
					}
				}
			}
		}
	}
	for _, ct := range fn.Contracts {
		if ct.Kind != "requires" {
			continue
		}
		cs, ok := constraints(ct.Expr, env)
		if !ok {
			return false
		}
		for _, c := range cs {
			if !evalCons(c, pt) {
				return false
			}
		}
	}
	return true
}

func (p *prover) paramTypes(fn *FnDecl) map[string]string {
	vt := map[string]string{}
	for _, prm := range fn.Params {
		if isIntType(prm.Type.Name) {
			vt[prm.Name] = prm.Type.Name
		} else if prm.Type.Name == "Slice" {
			vt["slice:"+prm.Name] = prm.Type.DType
		} else if prm.Type.Name == "str" {
			vt["slice:"+prm.Name] = "str"
		}
		if prm.Type.Name == "Ref" {
			refTy := prm.Type.DType
			if refTy == "" {
				refTy = "*"
			}
			vt["ref:"+prm.Name] = refTy
		}
		if sd, ok := p.structDeclOf(prm.Type); ok {
			vt["struct:"+prm.Name] = sd.Name
			for _, fld := range sd.Fields {
				if isIntType(fld.Type.Name) {
					vt[prm.Name+"."+fld.Name] = fld.Type.Name
				} else if fld.Type.Name == "Slice" {
					vt["slice:"+prm.Name+"."+fld.Name] = fld.Type.DType
				} else if fld.Type.Name == "str" {
					vt["slice:"+prm.Name+"."+fld.Name] = "str"
				}
			}
		}
	}
	return vt
}

func intLitFitsType(val int64, ty string) bool {
	switch ty {
	case "i8":
		return val >= -128 && val <= 127
	case "u8":
		return val >= 0 && val <= 255
	case "i16":
		return val >= -32768 && val <= 32767
	case "u16":
		return val >= 0 && val <= 65535
	case "i32":
		return val >= -2147483648 && val <= 2147483647
	case "u32":
		return val >= 0 && val <= 4294967295
	case "u64":
		return val >= 0
	case "i64":
		return true
	}
	return false
}

func isNarrowOrUnsignedInt(ty string) bool {
	switch ty {
	case "i8", "i16", "i32", "u8", "u16", "u32", "u64":
		return true
	}
	return false
}

func unifyBinIntType(lt, rt string, left, right Expr) string {
	if lit, ok := right.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && isNarrowOrUnsignedInt(lt) && intLitFitsType(lit.Val, lt) {
		return lt
	}
	if lit, ok := left.(*IntLitExpr); ok && !lit.Unsigned && !lit.Typed && isNarrowOrUnsignedInt(rt) && intLitFitsType(lit.Val, rt) {
		return rt
	}
	return unifyIntType(lt, rt)
}

func unifyIntType(a, b string) string {
	if a == "" || b == "" {
		return ""
	}
	if a == b && isIntType(a) {
		return a
	}
	if isIntType(a) && isIntType(b) {
		return "i64"
	}
	return ""
}

func tightenIntTypeBounds(bx box, varName, tyName string) {
	switch tyName {
	case "i8":
		bx.tighten(cons{linVar(varName).add(linConst(128)), ">="})
		bx.tighten(cons{linVar(varName).scale(-1).add(linConst(127)), ">="})
	case "u8":
		bx.tighten(cons{linVar(varName), ">="})
		bx.tighten(cons{linVar(varName).scale(-1).add(linConst(255)), ">="})
	case "i16":
		bx.tighten(cons{linVar(varName).add(linConst(32768)), ">="})
		bx.tighten(cons{linVar(varName).scale(-1).add(linConst(32767)), ">="})
	case "u16":
		bx.tighten(cons{linVar(varName), ">="})
		bx.tighten(cons{linVar(varName).scale(-1).add(linConst(65535)), ">="})
	case "i32":
		bx.tighten(cons{linVar(varName).add(linConst(2147483648)), ">="})
		bx.tighten(cons{linVar(varName).scale(-1).add(linConst(2147483647)), ">="})
	case "u32":
		bx.tighten(cons{linVar(varName), ">="})
		bx.tighten(cons{linVar(varName).scale(-1).add(linConst(4294967295)), ">="})
	case "u64":
		bx.tighten(cons{linVar(varName), ">="})
	}
}

// withMutTargetKey returns the most specific target key mutated by `with mut v := target`:
// - `a` -> "a" (havocs `a` and all `a.*` subfields)
// - `s.field` -> "s.field" (havocs `s.field`, `len(s.field)`, and `s.field.*`, preserving disjoint sibling fields)
// - `s.field[i]` -> "s.field"
// - fallback -> rootIdent(target).Name
func withMutTargetKey(e Expr) string {
	switch t := e.(type) {
	case *IdentExpr:
		return t.Name
	case *FieldExpr:
		if id, ok := t.X.(*IdentExpr); ok {
			return id.Name + "." + t.Field
		}
	case *IndexExpr:
		if t.BaseExpr != nil {
			if k := withMutTargetKey(t.BaseExpr); k != "" {
				return k
			}
		} else if t.Base != "" {
			return t.Base
		}
	}
	if rid := rootIdent(e); rid != nil {
		return rid.Name
	}
	return ""
}

// isWideningIntCast returns true iff every value of srcTy is exactly representable
// in dstTy ([min(srcTy), max(srcTy)] subseteq [min(dstTy), max(dstTy)]).
func isWideningIntCast(srcTy, dstTy string) bool {
	if srcTy == "" || dstTy == "" {
		return false
	}
	slo, shi, _, okS := intTypeBigBounds(srcTy)
	dlo, dhi, _, okD := intTypeBigBounds(dstTy)
	if !okS || !okD {
		return false
	}
	return slo.Cmp(dlo) >= 0 && shi.Cmp(dhi) <= 0
}

// nonNegBitMask extracts a non-negative integer constant mask K >= 0 from a literal
// or an in-range integer cast of a literal (e.g. `4095`, `u64(4095)`).
// For any signed or unsigned integer x and K >= 0 (fitting in int64), two's-complement
// bitwise AND guarantees 0 <= (x & K) <= K unconditionally.
func nonNegBitMask(e Expr) (int64, bool) {
	if lit, ok := e.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 {
		return lit.Val, true
	}
	if ce, ok := e.(*CallExpr); ok && isIntType(ce.Callee) && len(ce.Args) == 1 {
		if lit, ok := ce.Args[0].Expr.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 && intLitFitsType(lit.Val, ce.Callee) {
			return lit.Val, true
		}
	}
	return 0, false
}

func collectAssigned(stmts []Stmt, out map[string]bool) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *AssignStmt:
			out[s.Name] = true
		case *FieldAssignStmt:
			out[s.Base+"."+s.Field] = true
		case *VarDeclStmt:
			out[s.Name] = true
		case *MultiVarDeclStmt:
			for _, nm := range s.Names {
				if nm != "_" {
					out[nm] = true
				}
			}
		case *MultiAssignStmt:
			for _, nm := range s.Names {
				if nm != "_" {
					out[nm] = true
				}
			}
		case *WithStmt:
			if s.IsMut {
				if k := withMutTargetKey(s.Target); k != "" {
					out[k] = true
				}
			}
			collectAssigned(s.Body, out)
		case *DeferStmt:
			collectAssigned([]Stmt{s.Stmt}, out)
		case *IfStmt:
			collectAssigned(s.Then, out)
			collectAssigned(s.Else, out)
		case *WhileStmt:
			collectAssigned(s.Body, out)
		case *RegionStmt:
			collectAssigned(s.Body, out)
		case *SwitchStmt:
			for _, sc := range s.Cases {
				collectAssigned(sc.Body, out)
			}
		case *MatchStmt:
			for _, arm := range s.Arms {
				collectAssigned(arm.Body, out)
			}
		}
	}
}
