package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Decidable core: contracts are linearized over i64 params and checked
// against the box (interval) implied by the fn's own `requires`. Products of
// two non-constant forms become opaque atoms; anything else is "unknown".

type lin struct {
	c map[string]int64
	k int64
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

func substLin(L lin, sub map[string]lin) (lin, bool) {
	r := linConst(L.k)
	for v, a := range L.c {
		sv, ok := sub[v]
		if !ok {
			if at, isNIA := lookupNIAAtom(v); isNIA {
				sl, ok1 := substLin(at.Left, sub)
				sr, ok2 := substLin(at.Right, sub)
				if !ok1 || !ok2 {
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
					if l, ok3 := env["len("+id.Name+")"]; ok3 {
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
						if l, ok4 := env["len("+id.Name+"."+fe.Field+")"]; ok4 {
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
					return linVar(id.Name + "." + fe.Field), true
				}
			}
			if id, ok := x.Args[0].Expr.(*IdentExpr); ok {
				if l, ok2 := env["old:"+id.Name]; ok2 {
					return l, true
				}
				return linVar(id.Name), true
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
		l, ok := env[callKey(x)]
		return l, ok
	case *UnaryExpr:
		if x.Op == "-" {
			l, ok := linearize(x.X, env)
			if !ok {
				return lin{}, false
			}
			return l.safeScale(-1)
		}
		if x.Op == "!" {
			l, ok := linearize(x.X, env)
			if !ok {
				return lin{}, false
			}
			neg, okN := l.safeScale(-1)
			if !okN {
				return lin{}, false
			}
			return linConst(1).safeAdd(neg)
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
		switch x.Op {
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
		negC, okNeg := c.safeScale(-1)
		if !okNeg {
			return nil, false
		}
		d, okSub := a.safeAdd(negC)
		if !okSub {
			return nil, false
		}
		switch x.Op {
		case ">=":
			return []cons{{d, ">="}}, true
		case ">":
			d1, ok := d.safeAdd(linConst(-1))
			if !ok {
				return nil, false
			}
			return []cons{{d1, ">="}}, true
		case "<=":
			dn, ok := d.safeScale(-1)
			if !ok {
				return nil, false
			}
			return []cons{{dn, ">="}}, true
		case "<":
			dn, ok1 := d.safeScale(-1)
			if !ok1 {
				return nil, false
			}
			dn1, ok2 := dn.safeAdd(linConst(-1))
			if !ok2 {
				return nil, false
			}
			return []cons{{dn1, ">="}}, true
		case "==":
			return []cons{{d, "=="}}, true
		case "!=":
			return []cons{{d, "!="}}, true
		}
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
		negC, okNeg := c.safeScale(-1)
		if !okNeg {
			return nil, false
		}
		d, okSub := a.safeAdd(negC)
		if !okSub {
			return nil, false
		}
		switch x.Op {
		case ">=":
			dn, ok1 := d.safeScale(-1)
			if !ok1 {
				return nil, false
			}
			dn1, ok2 := dn.safeAdd(linConst(-1))
			if !ok2 {
				return nil, false
			}
			return []cons{{dn1, ">="}}, true // a < b
		case ">":
			dn, ok := d.safeScale(-1)
			if !ok {
				return nil, false
			}
			return []cons{{dn, ">="}}, true // a <= b
		case "<=":
			d1, ok := d.safeAdd(linConst(-1))
			if !ok {
				return nil, false
			}
			return []cons{{d1, ">="}}, true // a > b
		case "<":
			return []cons{{d, ">="}}, true // a >= b
		case "==":
			return []cons{{d, "!="}}, true
		case "!=":
			return []cons{{d, "=="}}, true
		}
	}
	return nil, false
}

// boxInfeasible reports whether (bx, facts) is statically contradictory (unreachable branch).
func boxInfeasible(bx box, facts []cons) bool {
	for _, iv := range bx {
		if !iv.loInf && !iv.hiInf && iv.lo > iv.hi {
			return true
		}
	}
	for _, f := range facts {
		if f.L.isConst() {
			switch f.op {
			case ">=":
				if f.L.k < 0 {
					return true
				}
			case "==":
				if f.L.k != 0 {
					return true
				}
			case "!=":
				if f.L.k == 0 {
					return true
				}
			}
		} else {
			lo, hi, li, hiInf := bx.rng(f.L)
			switch f.op {
			case ">=":
				if !hiInf && hi < 0 {
					return true
				}
			case "==":
				if (!li && lo > 0) || (!hiInf && hi < 0) {
					return true
				}
			case "!=":
				if !li && !hiInf && lo == 0 && hi == 0 {
					return true
				}
			}
		}
	}
	return false
}

func hasNIAVar(l lin) bool {
	for v := range l.c {
		if isNIAAtom(v) {
			return true
		}
	}
	return false
}

func boxInfeasibleNIA(bx box, facts []cons) bool {
	if boxInfeasible(bx, facts) {
		return true
	}
	if len(facts) <= 160 && hasAnyNIA(bx, facts, cons{}) {
		nbx, nfacts := augmentNIA(bx, facts, cons{})
		if boxInfeasible(nbx, nfacts) {
			return true
		}
	}
	return false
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

func addFact(bx box, facts *[]cons, c cons) {
	bx.tighten(c)
	if c.op == "==" {
		*facts = append(*facts, cons{c.L, ">="}, c)
		if neg, ok := c.L.safeScale(-1); ok {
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
					bx[v] = iv
					changed = true
				}
				if a == -1 && (iv.hiInf || bound < iv.hi) {
					iv.hi, iv.hiInf = bound, false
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

func safeSubLin(a, b lin) (lin, bool) {
	negB, ok := b.safeScale(-1)
	if !ok {
		return lin{}, false
	}
	return a.safeAdd(negB)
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
	if provesRelCore(bx, facts, c) {
		return true
	}
	if hasAnyNIA(bx, facts, c) {
		nbx, nfacts := augmentNIA(bx, facts, c)
		if provesRelCore(nbx, nfacts, c) {
			return true
		}
	}
	return false
}

// provesRelCore soundly checks whether bx + linear facts imply c.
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
	if bx.proves(c) {
		return true
	}
	switch c.op {
	case "==":
		neg, ok := c.L.safeScale(-1)
		return ok && provesRelCore(bx, facts, cons{c.L, ">="}) && provesRelCore(bx, facts, cons{neg, ">="})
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
			if scale > 1 && bx.proves(cons{target, ">="}) {
				return true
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
						return true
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
							return true
						}
					}
				}
			}
		}
	case "!=":
		if l1, ok := c.L.safeAdd(linConst(-1)); ok && provesRelCore(bx, facts, cons{l1, ">="}) {
			return true
		}
		if neg, ok := c.L.safeScale(-1); ok {
			if l2, ok2 := neg.safeAdd(linConst(-1)); ok2 && provesRelCore(bx, facts, cons{l2, ">="}) {
				return true
			}
		}
	}
	return false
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
}

var unbounded = ival{loInf: true, hiInf: true}

type box map[string]ival

func (bx box) get(v string) ival {
	if iv, ok := bx[v]; ok {
		return iv
	}
	return unbounded
}

// rng returns the exact min/max of L over the box (soundly widening to Inf on int64 overflow).
func (bx box) rng(L lin) (lo, hi int64, loInf, hiInf bool) {
	lo, hi = L.k, L.k
	for v, a := range L.c {
		iv := bx.get(v)
		l, h, li, hi2 := iv.lo, iv.hi, iv.loInf, iv.hiInf
		if a < 0 {
			l, h, li, hi2 = h, l, hi2, li
		}
		loInf = loInf || li
		hiInf = hiInf || hi2
		if !loInf {
			p, ok1 := safeMul64(a, l)
			s, ok2 := safeAdd64(lo, p)
			if !ok1 || !ok2 {
				loInf = true
			} else {
				lo = s
			}
		}
		if !hiInf {
			p, ok1 := safeMul64(a, h)
			s, ok2 := safeAdd64(hi, p)
			if !ok1 || !ok2 {
				hiInf = true
			} else {
				hi = s
			}
		}
	}
	return
}

func (bx box) proves(c cons) bool {
	lo, hi, li, hinf := bx.rng(c.L)
	switch c.op {
	case ">=":
		return !li && lo >= 0
	case "==":
		return !li && !hinf && lo == 0 && hi == 0
	}
	return (!li && lo > 0) || (!hinf && hi < 0)
}

func (bx box) refutes(c cons) bool {
	lo, hi, li, hinf := bx.rng(c.L)
	switch c.op {
	case ">=":
		return !hinf && hi < 0
	case "==":
		return (!li && lo > 0) || (!hinf && hi < 0)
	}
	return !li && !hinf && lo == 0 && hi == 0
}

func (bx box) tighten(c cons) {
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
		if (a == 1 || c.op == "==") && (iv.loInf || bound > iv.lo) {
			iv.lo, iv.loInf = bound, false
		}
		if (a == -1 || c.op == "==") && (iv.hiInf || bound < iv.hi) {
			iv.hi, iv.hiInf = bound, false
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
	Formula string `json:"formula"`
	Status  string `json:"status"`
	Solver  string `json:"solver,omitempty"`
}

type retPath struct {
	bx           box
	facts        []cons
	ret          lin
	rets         []lin
	retFields    map[string]lin
	hasRetStruct bool
	retLen       lin
	hasRetLen    bool
	hasRetVoid   bool
	incomplete   bool
	env          map[string]lin
}

type prover struct {
	file           string
	exprTypes      map[Expr]TypeRef
	structs        map[string]*StructDecl
	enums          map[string]*EnumDecl
	funcs          map[string]*FnDecl
	fieldSummaries map[string]map[string]lin
	fn             *FnDecl
	bx             box
	facts          []cons
	env            map[string]lin
	varTypes       map[string]string
	elisions       *ProofElisions
	fresh          int
	obs            []Obligation
	diag           *Diagnostic
	returns        []retPath
	hasUnknownRet  bool
	pathIncomplete bool
	activeLoopStmt *WhileStmt
	activeLoopInvs []Contract
	loopSawBreak   bool
	defers         []Stmt
	byRefCaptured  map[string]bool
	ghostVars      map[string]bool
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
		if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || fld.Type.Name == "Tensor" {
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
		if sd, ok := p.structDeclOf(prm.Type); ok && len(sd.Invariants) > 0 {
			// Struct parameter invariants are not runtime-checked at callee entry, so Tier-1
			// deliberately omits them from `requiresState` to keep `--proof-opt` check elision sound.
			// Defer unproven obligations to `tier2_pending` so `--viper` discharges them.
			return true
		}
	}
	for _, ct := range p.fn.Contracts {
		if ct.Kind != "requires" && ct.Kind != "preserves" {
			continue
		}
		if p.isTier2Invariant(ct.Expr) {
			return true
		}
		if _, ok := constraints(ct.Expr, p.env); !ok {
			return true
		}
	}
	return false
}

func proveFile(f *File) ([]Obligation, *Diagnostic) {
	p := &prover{
		file:           f.Path,
		exprTypes:      f.ExprTypes,
		structs:        map[string]*StructDecl{},
		enums:          map[string]*EnumDecl{},
		funcs:          map[string]*FnDecl{},
		fieldSummaries: map[string]map[string]lin{},
		elisions:       newProofElisions(),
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
					p.obs = append(p.obs, Obligation{Fn: fn.Name, Kind: ct.Kind, Line: ct.Span.Line, Col: ct.Span.Col,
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
		p.proveFn(fn)
		if p.diag != nil {
			return nil, p.diag
		}
	}
	if mainFn != nil {
		p.proveFn(mainFn)
		if p.diag != nil {
			return nil, p.diag
		}
	}
	// Also collect sound proof-opt elisions for imported package functions in isolated
	// elision-only passes (no Z3 calls, never alters f's certificate obligations, and
	// re-proves each imported body from its AST + runtime-checked requires/ensures so
	// forged certs can never bypass runtime checks).
	if !noProofOptFlag {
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
	f.Elisions = p.elisions
	return p.obs, nil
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

func (p *prover) paramEnv(fn *FnDecl) map[string]lin {
	env := map[string]lin{}
	for _, prm := range fn.Params {
		env[prm.Name] = linVar(prm.Name)
		if prm.Type.Name == "Slice" || prm.Type.Name == "str" || prm.Type.Name == "Map" || prm.Type.Name == "Tensor" {
			k := "len(" + prm.Name + ")"
			env[k] = linVar(k)
		}
		if sd, ok := p.structDeclOf(prm.Type); ok {
			for _, fld := range sd.Fields {
				if isIntType(fld.Type.Name) || fld.Type.Name == "bool" {
					k := prm.Name + "." + fld.Name
					env[k] = linVar(k)
				}
				if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || fld.Type.Name == "Tensor" {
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
			// Note: do NOT add `sd.Invariants` to `requiresState` here — struct parameter
			// invariants are not runtime-checked at callee entry, so assuming them in Tier-1
			// would unsoundly allow `--proof-opt` to elide div0/bounds checks on unverified callers.
		}
	}
	for _, ct := range fn.Contracts {
		if ct.Kind != "requires" {
			continue
		}
		cs, _ := constraints(ct.Expr, env)
		for _, c := range cs {
			addFact(bx, &facts, c)
		}
	}
	return bx, facts
}

func (p *prover) collectImportedElisions(fn *FnDecl) {
	pe := &prover{
		file:           fn.File,
		exprTypes:      p.exprTypes,
		structs:        p.structs,
		enums:          p.enums,
		funcs:          p.funcs,
		fieldSummaries: map[string]map[string]lin{},
		elisions:       newProofElisions(),
	}
	pe.fn = fn
	pe.bx, pe.facts = pe.requiresState(fn)
	pe.env = pe.paramEnv(fn)
	pe.varTypes = pe.paramTypes(fn)
	pe.byRefCaptured = map[string]bool{}
	pe.ghostVars = collectFnGhostVars(fn)
	collectByRefCaptures(fn.Body, pe.byRefCaptured)
	pe.walk(fn.Body)
	if pe.diag == nil {
		p.elisions.mergeFrom(pe.elisions)
	}
}

func (p *prover) proveFn(fn *FnDecl) {
	p.fn = fn
	p.bx, p.facts = p.requiresState(fn)
	p.env = p.paramEnv(fn)
	p.varTypes = p.paramTypes(fn)
	p.returns = nil
	p.hasUnknownRet = false
	p.pathIncomplete = false
	p.activeLoopStmt = nil
	p.activeLoopInvs = nil
	p.loopSawBreak = false
	p.defers = nil
	p.byRefCaptured = map[string]bool{}
	p.ghostVars = collectFnGhostVars(fn)
	collectByRefCaptures(fn.Body, p.byRefCaptured)
	ended := p.walk(fn.Body)
	if p.diag != nil {
		return
	}
	if !ended && (fn.RetType.Name == "" || fn.RetType.Name == "void") && len(fn.RetTypes) == 0 {
		postEnv := cloneEnv(p.env)
		p.applyDeferHavoc(postEnv)
		p.returns = append(p.returns, retPath{bx: cloneBox(p.bx), facts: cloneFacts(p.facts), env: postEnv, hasRetVoid: true, incomplete: p.pathIncomplete})
	}
	// Record exact linear post-state summary for mut struct fields when unambiguous.
	if len(p.returns) == 1 && !p.hasUnknownRet {
		baseEnv := p.paramEnv(fn)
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
				if l, ok := retEnv[k]; ok {
					pure := true
					for v := range l.c {
						if _, ok := baseEnv[v]; !ok {
							pure = false
							break
						}
					}
					if pure {
						sum[k] = l
					}
				}
			}
		}
		if len(sum) > 0 {
			p.fieldSummaries[fn.Name] = sum
		}
	}
	for _, ct := range fn.Contracts {
		if ct.Kind != "ensures" {
			continue
		}
		if p.isSpecOrGhost(ct.Expr) {
			p.obs = append(p.obs, Obligation{Fn: fn.Name, Kind: "ensures", Line: ct.Span.Line, Col: ct.Span.Col,
				Formula: "tier2-spec (requires --viper or --gnoprove)", Status: "tier2_pending", Solver: "tier2-pending"})
			continue
		}
		ob := Obligation{Fn: fn.Name, Kind: "ensures", Line: ct.Span.Line, Col: ct.Span.Col, Status: "unknown"}
		canCheck := !p.hasUnknownRet && len(p.returns) > 0
		if canCheck {
			allProven := true
			var formula string
			usedZ3 := false
			for _, rp := range p.returns {
				if boxInfeasible(rp.bx, rp.facts) {
					continue
				}
				env := p.paramEnv(fn)
				for _, prm := range fn.Params {
					if prm.Mode != ModeMut {
						continue
					}
					env["old:"+prm.Name] = linVar(prm.Name)
					if l, ok2 := rp.env[prm.Name]; ok2 {
						env[prm.Name] = l
					}
					if prm.Type.Name == "Slice" || prm.Type.Name == "str" || prm.Type.Name == "Map" || prm.Type.Name == "Tensor" {
						lk := "len(" + prm.Name + ")"
						env["old:"+lk] = linVar(lk)
						if l, ok2 := rp.env[lk]; ok2 {
							env[lk] = l
						}
					}
					if sd, ok := p.structDeclOf(prm.Type); ok {
						for _, fld := range sd.Fields {
							k := prm.Name + "." + fld.Name
							env["old:"+k] = linVar(k)
							if l, ok2 := rp.env[k]; ok2 {
								env[k] = l
							}
							if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || fld.Type.Name == "Tensor" {
								lk := "len(" + k + ")"
								env["old:"+lk] = linVar(lk)
								if l, ok2 := rp.env[lk]; ok2 {
									env[lk] = l
								}
							}
						}
					}
				}
				if len(rp.rets) > 0 {
					for i, rl := range rp.rets {
						env[fmt.Sprintf("r%d", i)] = rl
					}
				} else if rp.hasRetStruct {
					for fk, fv := range rp.retFields {
						if strings.HasPrefix(fk, "len(") && strings.HasSuffix(fk, ")") {
							env["len(result."+fk[4:len(fk)-1]+")"] = fv
						} else {
							env["result."+fk] = fv
						}
					}
				} else if rp.hasRetLen {
					env["len(result)"] = rp.retLen
				} else if !rp.hasRetVoid {
					env["result"] = rp.ret
				}
				fStr, st, z3 := p.judgeContractExpr(ct.Expr, env, ct.Span, fn, rp.bx, rp.facts, rp.incomplete)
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
				}
			}
			ob.Formula = formula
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
		p.obs = append(p.obs, ob)
	}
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
		if z3Proven, z3Refuted, z3Cex, z3Ran := tryZ3Check(bx, facts, c); z3Ran {
			if z3Proven {
				usedZ3 = true
				continue
			}
			if z3Refuted && z3Cex != nil && p.hasOnlyInputVars(c.L, fn) && canRefute {
				p.diag = &Diagnostic{
					ErrorCode:      "E302_POSTCONDITION_UNPROVEN",
					File:           p.file,
					Span:           sp,
					Message:        fmt.Sprintf("postcondition of %q is false for some inputs satisfying its requires (%s %s 0)", fn.Name, c.L.String(), c.op),
					Counterexample: p.cleanZ3Cex(fn, z3Cex),
				}
				return strings.Join(parts, " && "), "unknown", true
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

func pathFactsHold(facts []cons, env map[string]lin, pt map[string]int64) bool {
	for _, f := range facts {
		bvars := map[string]bool{}
		collectBaseVars(f.L, bvars)
		allKnown := true
		for v := range bvars {
			if _, ok := env[v]; !ok {
				allKnown = false
				break
			}
		}
		if allKnown && !evalCons(f, pt) {
			return false
		}
	}
	return true
}

func (p *prover) cleanZ3Cex(fn *FnDecl, raw map[string]any) map[string]any {
	if len(raw) == 0 {
		return raw
	}
	env := p.paramEnv(fn)
	clean := make(map[string]any, len(raw))
	for k, v := range raw {
		if strings.HasPrefix(k, "$") {
			continue
		}
		if _, ok := env[k]; ok {
			clean[k] = v
		}
	}
	if len(clean) > 0 {
		return clean
	}
	return raw
}

func (p *prover) formatCex(fn *FnDecl, pt map[string]int64) map[string]any {
	cex := map[string]any{}
	for _, prm := range fn.Params {
		if sd, ok := p.structDeclOf(prm.Type); ok {
			for _, fld := range sd.Fields {
				if fld.Type.Name == "i64" || fld.Type.Name == "bool" {
					k := prm.Name + "." + fld.Name
					if fld.Type.Name == "bool" {
						cex[k] = pt[k] != 0
					} else {
						cex[k] = pt[k]
					}
				}
			}
		} else if prm.Type.Name == "bool" {
			cex[prm.Name] = pt[prm.Name] != 0
		} else {
			cex[prm.Name] = pt[prm.Name]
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
			if evalConsFalse(c, pt) && p.requiresHold(fn, pt) && pathFactsHold(facts, env, pt) {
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
				return evalConsFalse(c, base) && p.requiresHold(fn, base) && pathFactsHold(facts, env, base)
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

func (p *prover) opaque() lin {
	p.fresh++
	return linVar(fmt.Sprintf("$%d", p.fresh))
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
	if lit, ok := right.(*IntLitExpr); ok && !lit.Unsigned && isNarrowOrUnsignedInt(lt) && intLitFitsType(lit.Val, lt) {
		return lt
	}
	if lit, ok := left.(*IntLitExpr); ok && !lit.Unsigned && isNarrowOrUnsignedInt(rt) && intLitFitsType(lit.Val, rt) {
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

func (p *prover) exprIntType(e Expr) string {
	switch x := e.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return "u64"
		}
		return "i64"
	case *IdentExpr:
		if ty, ok := p.varTypes[x.Name]; ok && isIntType(ty) {
			return ty
		}
		if p.exprTypes != nil {
			if ty, ok := p.exprTypes[e]; ok && isIntType(ty.Name) {
				return ty.Name
			}
		}
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			if ty, ok2 := p.varTypes[id.Name+"."+x.Field]; ok2 && isIntType(ty) {
				return ty
			}
		}
		if p.exprTypes != nil {
			if ty, ok := p.exprTypes[e]; ok && isIntType(ty.Name) {
				return ty.Name
			}
		}
	case *UnaryExpr:
		if x.Op == "-" {
			return p.exprIntType(x.X)
		}
	case *BinaryExpr:
		switch x.Op {
		case "+", "-", "*", "/", "%":
			return unifyBinIntType(p.exprIntType(x.Left), p.exprIntType(x.Right), x.Left, x.Right)
		case "&", "|", "^", "<<", ">>":
			lt := p.exprIntType(x.Left)
			if lt == "u64" {
				return "u64"
			}
			if lt != "" {
				return "i64"
			}
		}
	case *IndexExpr:
		if x.BaseExpr == nil {
			if elem, ok := p.varTypes["slice:"+x.Base]; ok {
				if elem == "u8" || elem == "str" {
					return "i64"
				}
				if isIntType(elem) {
					return elem
				}
			}
		}
	case *CallExpr:
		if isIntType(x.Callee) {
			return x.Callee
		}
		if x.Callee == "len" {
			return "i64"
		}
		if fn, ok := p.funcs[x.Callee]; ok && isIntType(fn.RetType.Name) {
			return fn.RetType.Name
		}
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

func (p *prover) havocVarLen(name string) {
	k := "len(" + name + ")"
	v := p.opaque()
	p.bx.tighten(cons{v, ">="})
	p.env[k] = v
	// Also havoc any struct field lengths belonging to `name`.
	prefix := "len(" + name + "."
	for ek := range p.env {
		if strings.HasPrefix(ek, prefix) {
			fv := p.opaque()
			p.bx.tighten(cons{fv, ">="})
			p.env[ek] = fv
		}
	}
}

func (p *prover) freshOpaqueForKey(k string) lin {
	v := p.opaque()
	if ty, ok := p.varTypes[k]; ok && isIntType(ty) {
		for atom := range v.c {
			tightenIntTypeBounds(p.bx, atom, ty)
		}
	}
	return v
}

// havocSubfields forgets every fact about any struct field or field length under `name`.
func (p *prover) havocSubfields(name string) {
	dotPrefix := name + "."
	for ek := range p.env {
		if strings.HasPrefix(ek, dotPrefix) {
			p.env[ek] = p.freshOpaqueForKey(ek)
		}
	}
	lenDotPrefix := "len(" + name + "."
	for ek := range p.env {
		if strings.HasPrefix(ek, lenDotPrefix) {
			fv := p.opaque()
			p.bx.tighten(cons{fv, ">="})
			p.env[ek] = fv
		}
	}
	if sname, ok := p.varTypes["struct:"+name]; ok {
		if sd, okS := p.structs[sname]; okS {
			for _, fld := range sd.Fields {
				fk := name + "." + fld.Name
				if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || fld.Type.Name == "Tensor" {
					fv := p.opaque()
					p.bx.tighten(cons{fv, ">="})
					p.env["len("+fk+")"] = fv
				} else if isIntType(fld.Type.Name) || fld.Type.Name == "bool" {
					p.env[fk] = p.freshOpaqueForKey(fk)
				}
			}
		}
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

// havocRefAliases forgets fields (or a single named field) on every other Ref[T] variable
// that may alias `base` (same struct type or wildcard).
func (p *prover) havocRefAliases(base, field string) {
	refTy, ok := p.varTypes["ref:"+base]
	if !ok {
		return
	}
	var aliases []string
	for k, ty := range p.varTypes {
		if !strings.HasPrefix(k, "ref:") {
			continue
		}
		other := strings.TrimPrefix(k, "ref:")
		if other == base {
			continue
		}
		if refTy == "*" || ty == "*" || ty == refTy {
			aliases = append(aliases, other)
		}
	}
	sort.Strings(aliases)
	for _, other := range aliases {
		if field != "" {
			ofk := other + "." + field
			p.env[ofk] = p.freshOpaqueForKey(ofk)
			p.havocVarLen(ofk)
			p.havocSubfields(ofk)
		} else {
			p.havocSubfields(other)
		}
	}
}

// expandRefAliases augments `mod` with all same-type Ref[T] aliases of any modified Ref root or field.
func (p *prover) expandRefAliases(mod map[string]bool) {
	var extra []string
	for v := range mod {
		base, field := v, ""
		if dot := strings.IndexByte(v, '.'); dot > 0 {
			base = v[:dot]
			field = v[dot+1:]
		}
		refTy, ok := p.varTypes["ref:"+base]
		if !ok {
			continue
		}
		for k, ty := range p.varTypes {
			if !strings.HasPrefix(k, "ref:") {
				continue
			}
			other := strings.TrimPrefix(k, "ref:")
			if other == base {
				continue
			}
			if refTy == "*" || ty == "*" || ty == refTy {
				if field != "" {
					extra = append(extra, other+"."+field)
				} else {
					extra = append(extra, other)
				}
			}
		}
	}
	for _, e := range extra {
		mod[e] = true
	}
}

// exprHasMutEffect reports whether evaluating e may mutate any variable in p.env
// (via a `mut` argument, mutating builtin `push`, or a call while by-ref closures exist).
func (p *prover) exprHasMutEffect(e Expr) bool {
	if e == nil {
		return false
	}
	found := false
	var walk func(Expr)
	walk = func(ex Expr) {
		if ex == nil || found {
			return
		}
		switch x := ex.(type) {
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *UnaryExpr:
			walk(x.X)
		case *IndexExpr:
			walk(x.BaseExpr)
			walk(x.Index)
			for _, r := range x.Rest {
				walk(r)
			}
		case *FieldExpr:
			walk(x.X)
		case *SliceExpr:
			walk(x.Lo)
			walk(x.Hi)
		case *StructLitExpr:
			for _, f := range x.Fields {
				walk(f.Value)
			}
		case *CallExpr:
			if x.Callee == "push" {
				found = true
				return
			}
			callee := p.funcs[x.Callee]
			for i, a := range x.Args {
				if a.Mode == ModeMut || (callee != nil && i < len(callee.Params) && callee.Params[i].Mode == ModeMut) {
					found = true
					return
				}
				walk(a.Expr)
			}
			if len(p.byRefCaptured) > 0 && x.Callee != "len" && x.Callee != "old" && x.Callee != "proof_assert" && !isIntType(x.Callee) {
				found = true
				return
			}
		}
	}
	walk(e)
	return found
}

// exprIsCompoundWithMut reports whether e mixes a mutating call with outer/sibling expressions
// so that evaluating p.calls(e) before linearizeChecked(e) would conflate pre- and post-mutation values.
func (p *prover) exprIsCompoundWithMut(e Expr) bool {
	if ce, ok := e.(*CallExpr); ok {
		for _, a := range ce.Args {
			if p.exprHasMutEffect(a.Expr) {
				return true
			}
		}
		return false
	}
	return p.exprHasMutEffect(e)
}

// havocTarget implements the general soundness rule: any write or `mut` pass of `name`
// forgets every fact about `name`, its length, all of its struct fields and field lengths,
// and any aliased Ref[T] variables.
func (p *prover) havocTarget(name string) {
	p.env[name] = p.freshOpaqueForKey(name)
	p.havocVarLen(name)
	p.havocSubfields(name)
	if dot := strings.IndexByte(name, '.'); dot > 0 {
		p.havocRefAliases(name[:dot], name[dot+1:])
	} else {
		p.havocRefAliases(name, "")
	}
}

func cloneVarTypes(vt map[string]string) map[string]string {
	cp := make(map[string]string, len(vt))
	for k, v := range vt {
		cp[k] = v
	}
	return cp
}

// collectBlockLocalDecls returns variable names directly declared inside stmts (not nested blocks).
func collectBlockLocalDecls(stmts []Stmt) map[string]bool {
	decls := map[string]bool{}
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Name != "" && s.Name != "_" {
				decls[s.Name] = true
			}
		case *MultiVarDeclStmt:
			for _, nm := range s.Names {
				if nm != "" && nm != "_" {
					decls[nm] = true
				}
			}
		}
	}
	return decls
}

func (p *prover) clearVarScope(nm string) {
	dotPrefix := nm + "."
	lenDotPrefix := "len(" + nm + "."
	sliceDotPrefix := "slice:" + nm + "."
	for k := range p.env {
		if k == nm || k == "len("+nm+")" || strings.HasPrefix(k, dotPrefix) || strings.HasPrefix(k, lenDotPrefix) {
			delete(p.env, k)
		}
	}
	for k := range p.varTypes {
		if k == nm || k == "slice:"+nm || k == "struct:"+nm || k == "ref:"+nm || strings.HasPrefix(k, dotPrefix) || strings.HasPrefix(k, sliceDotPrefix) {
			delete(p.varTypes, k)
		}
	}
}

func (p *prover) restoreVarScope(nm string, savedEnv map[string]lin, savedVT map[string]string) {
	p.clearVarScope(nm)
	dotPrefix := nm + "."
	lenDotPrefix := "len(" + nm + "."
	sliceDotPrefix := "slice:" + nm + "."
	for k, v := range savedEnv {
		if k == nm || k == "len("+nm+")" || strings.HasPrefix(k, dotPrefix) || strings.HasPrefix(k, lenDotPrefix) {
			p.env[k] = v
		}
	}
	for k, v := range savedVT {
		if k == nm || k == "slice:"+nm || k == "struct:"+nm || k == "ref:"+nm || strings.HasPrefix(k, dotPrefix) || strings.HasPrefix(k, sliceDotPrefix) {
			p.varTypes[k] = v
		}
	}
}

func (p *prover) seedMatchArmBinding(arm MatchArm) {
	var payloadTy TypeRef
	hasPayload := false
	if arm.EnumName != "" {
		if ed, ok := p.enums[arm.EnumName]; ok {
			for _, v := range ed.Variants {
				if v.Name == arm.Variant && v.HasType {
					payloadTy = v.Type
					hasPayload = true
					break
				}
			}
		}
	} else if arm.Variant != "" {
		for _, ed := range p.enums {
			for _, v := range ed.Variants {
				if v.Name == arm.Variant && v.HasType {
					if hasPayload {
						hasPayload = false // ambiguous across multiple enums; leave conservatively unbounded
						break
					}
					payloadTy = v.Type
					hasPayload = true
				}
			}
		}
	}
	nm := arm.Binding
	v := p.opaque()
	p.env[nm] = v
	if !hasPayload {
		return
	}
	if isIntType(payloadTy.Name) {
		p.varTypes[nm] = payloadTy.Name
		for atom := range v.c {
			addIntTypeBounds(p.bx, &p.facts, atom, payloadTy.Name)
		}
	} else if payloadTy.Name == "bool" {
		addFact(p.bx, &p.facts, cons{v, ">="})
		if sub, ok := safeSubLin(linConst(1), v); ok {
			addFact(p.bx, &p.facts, cons{sub, ">="})
		}
	} else if payloadTy.Name == "Slice" || payloadTy.Name == "str" || payloadTy.Name == "Map" || payloadTy.Name == "Tensor" {
		if payloadTy.Name == "Slice" {
			p.varTypes["slice:"+nm] = payloadTy.DType
		} else if payloadTy.Name == "str" {
			p.varTypes["slice:"+nm] = "str"
		}
		lv := p.opaque()
		addFact(p.bx, &p.facts, cons{lv, ">="})
		p.env["len("+nm+")"] = lv
	} else if payloadTy.Name == "Ref" {
		refTy := payloadTy.DType
		if refTy == "" {
			refTy = "*"
		}
		p.varTypes["ref:"+nm] = refTy
	}
	if sd, okSD := p.structDeclOf(payloadTy); okSD {
		p.seedOpaqueStructVar(nm, sd)
	}
}

// walkScoped executes a lexically scoped block (region/with/if branch) and restores
// any outer variable bindings that were shadowed by local declarations inside the block.
func (p *prover) walkScoped(stmts []Stmt, extraShadow ...string) bool {
	decls := collectBlockLocalDecls(stmts)
	for _, nm := range extraShadow {
		if nm != "" && nm != "_" {
			decls[nm] = true
		}
	}
	if len(decls) == 0 {
		return p.walk(stmts)
	}
	savedEnv := cloneEnv(p.env)
	savedVT := cloneVarTypes(p.varTypes)
	ended := p.walk(stmts)
	for nm := range decls {
		p.restoreVarScope(nm, savedEnv, savedVT)
	}
	return ended
}

func hasUnnestedBreak(stmts []Stmt) bool {
	for _, st := range stmts {
		switch s := st.(type) {
		case *BreakStmt:
			return true
		case *IfStmt:
			if hasUnnestedBreak(s.Then) || hasUnnestedBreak(s.Else) {
				return true
			}
		case *RegionStmt:
			if hasUnnestedBreak(s.Body) {
				return true
			}
		case *WithStmt:
			if hasUnnestedBreak(s.Body) {
				return true
			}
		case *MatchStmt:
			for _, arm := range s.Arms {
				if hasUnnestedBreak(arm.Body) {
					return true
				}
			}
		case *SwitchStmt:
			for _, sc := range s.Cases {
				if hasUnnestedBreak(sc.Body) {
					return true
				}
			}
		}
	}
	return false
}

func (p *prover) checkActiveLoopInvs(contextMsg string) {
	if len(p.activeLoopInvs) == 0 {
		return
	}
	for invIdx, inv := range p.activeLoopInvs {
		if p.isTier2Invariant(inv.Expr) {
			p.elisions.recordInvariant(p.activeLoopStmt, invIdx, false)
			continue
		}
		cs, ok := constraints(inv.Expr, p.env)
		if !ok {
			p.elisions.recordInvariant(p.activeLoopStmt, invIdx, false)
			if p.fnHasTier2Pre() || p.pathIncomplete {
				continue
			}
			p.diag = &Diagnostic{ErrorCode: "E308_INVARIANT_UNPROVEN", File: p.file, Span: inv.Span,
				Message: fmt.Sprintf("loop invariant is outside the linear prover core before %s", contextMsg)}
			return
		}
		for _, c := range cs {
			if !provesRel(p.bx, p.facts, c) {
				p.elisions.recordInvariant(p.activeLoopStmt, invIdx, false)
				if p.fnHasTier2Pre() || p.pathIncomplete {
					break
				}
				p.diag = &Diagnostic{ErrorCode: "E308_INVARIANT_UNPROVEN", File: p.file, Span: inv.Span,
					Message: fmt.Sprintf("loop invariant is not preserved before %s (%s %s 0)", contextMsg, c.L.String(), c.op)}
				return
			}
		}
	}
}

func (p *prover) bindSliceLen(name string, init Expr, declType *TypeRef) {
	if declType != nil {
		if isIntType(declType.Name) {
			p.varTypes[name] = declType.Name
		} else if declType.Name == "Slice" {
			p.varTypes["slice:"+name] = declType.DType
		} else if declType.Name == "str" {
			p.varTypes["slice:"+name] = "str"
		}
	} else if _, exists := p.varTypes[name]; !exists {
		if ty := p.exprIntType(init); ty != "" {
			p.varTypes[name] = ty
		}
	}
	if lit, ok := init.(*StrLitExpr); ok {
		p.varTypes["slice:"+name] = "str"
		p.env["len("+name+")"] = linConst(int64(len(lit.Val)))
		return
	}
	if c, ok := init.(*CallExpr); ok {
		if strings.HasPrefix(c.Callee, "make_slice_") && len(c.Args) == 1 {
			if c.MakeType != nil {
				p.varTypes["slice:"+name] = c.MakeType.DType
			} else {
				p.varTypes["slice:"+name] = strings.TrimPrefix(c.Callee, "make_slice_")
			}
			if l, okL := p.linearizeChecked(c.Args[0].Expr); okL {
				p.env["len("+name+")"] = l
				addFact(p.bx, &p.facts, cons{l, ">="})
			} else {
				v := p.opaque()
				addFact(p.bx, &p.facts, cons{v, ">="})
				p.env["len("+name+")"] = v
			}
			return
		}
		if c.Callee == "append" && len(c.Args) == 2 {
			if id, okId := c.Args[0].Expr.(*IdentExpr); okId {
				if elem, okE := p.varTypes["slice:"+id.Name]; okE {
					p.varTypes["slice:"+name] = elem
				}
				if oldL, okL := p.env["len("+id.Name+")"]; okL {
					p.env["len("+name+")"] = oldL.add(linConst(1))
					return
				}
			}
			v := p.opaque()
			addFact(p.bx, &p.facts, cons{v.add(linConst(-1)), ">="})
			p.env["len("+name+")"] = v
			return
		}
		if (c.Callee == "str_to_bytes" || c.Callee == "bytes_to_str") && len(c.Args) == 1 {
			if c.Callee == "str_to_bytes" {
				p.varTypes["slice:"+name] = "u8"
			} else {
				p.varTypes["slice:"+name] = "str"
			}
			if argLen, okL := p.sliceLenOfExpr(c.Args[0].Expr); okL {
				p.env["len("+name+")"] = argLen
				addFact(p.bx, &p.facts, cons{argLen, ">="})
				return
			}
		}
		if callLen, okL := p.env["len("+callKey(c)+")"]; okL {
			if elem, okE := p.varTypes["slice:"+callKey(c)]; okE {
				p.varTypes["slice:"+name] = elem
			}
			p.env["len("+name+")"] = callLen
			addFact(p.bx, &p.facts, cons{callLen, ">="})
			return
		}
	}
	if id, ok := init.(*IdentExpr); ok {
		if elem, okE := p.varTypes["slice:"+id.Name]; okE {
			p.varTypes["slice:"+name] = elem
		}
		if oldL, okL := p.env["len("+id.Name+")"]; okL {
			p.env["len("+name+")"] = oldL
			return
		}
	}
	if fe, ok := init.(*FieldExpr); ok {
		if base, okB := fe.X.(*IdentExpr); okB {
			fk := base.Name + "." + fe.Field
			if elem, okE := p.varTypes["slice:"+fk]; okE {
				p.varTypes["slice:"+name] = elem
			}
			if oldL, okL := p.env["len("+fk+")"]; okL {
				p.env["len("+name+")"] = oldL
				return
			}
		}
	}
	p.havocVarLen(name)
}

func (p *prover) sliceLenOfExpr(e Expr) (lin, bool) {
	switch x := e.(type) {
	case *IdentExpr:
		if l, ok := p.env["len("+x.Name+")"]; ok {
			return l, true
		}
	case *FieldExpr:
		if base, ok := x.X.(*IdentExpr); ok {
			if l, okL := p.env["len("+base.Name+"."+x.Field+")"]; okL {
				return l, true
			}
		}
	case *StrLitExpr:
		return linConst(int64(len(x.Val))), true
	case *CallExpr:
		if strings.HasPrefix(x.Callee, "make_slice_") && len(x.Args) == 1 {
			if l, ok := p.linearizeChecked(x.Args[0].Expr); ok {
				return l, true
			}
		} else if x.Callee == "append" && len(x.Args) == 2 {
			if baseLen, ok := p.sliceLenOfExpr(x.Args[0].Expr); ok {
				return baseLen.add(linConst(1)), true
			}
		} else if (x.Callee == "str_to_bytes" || x.Callee == "bytes_to_str") && len(x.Args) == 1 {
			if argLen, ok := p.sliceLenOfExpr(x.Args[0].Expr); ok {
				return argLen, true
			}
		} else if l, ok := p.env["len("+callKey(x)+")"]; ok {
			return l, true
		}
	}
	return lin{}, false
}

func (p *prover) applyDeferHavoc(postEnv map[string]lin) {
	if len(p.defers) == 0 {
		return
	}
	dmod := map[string]bool{}
	collectAssigned(p.defers, dmod)
	collectUnsafeMutVarsWithClosures(p.defers, p.funcs, p.byRefCaptured, dmod)
	p.expandRefAliases(dmod)
	for dv := range dmod {
		postEnv[dv] = p.opaque()
		postEnv["len("+dv+")"] = p.opaque()
		dotPrefix := dv + "."
		lenDotPrefix := "len(" + dv + "."
		for ek := range postEnv {
			if strings.HasPrefix(ek, dotPrefix) || strings.HasPrefix(ek, lenDotPrefix) {
				postEnv[ek] = p.opaque()
			}
		}
	}
}

func (p *prover) bindStructFromExpr(name string, expr Expr, declType *TypeRef) {
	if declType != nil && declType.Name == "Ref" {
		refTy := declType.DType
		if refTy == "" {
			refTy = "*"
		}
		p.varTypes["ref:"+name] = refTy
	}
	if ce, ok := expr.(*CallExpr); ok && ce.Callee == "new" && len(ce.Args) == 1 {
		refTy := "*"
		if sl, okSL := ce.Args[0].Expr.(*StructLitExpr); okSL {
			refTy = sl.TypeName
		} else if id, okID := ce.Args[0].Expr.(*IdentExpr); okID {
			if sn, okS := p.varTypes["struct:"+id.Name]; okS {
				refTy = sn
			}
		} else if declType != nil && declType.Name == "Ref" && declType.DType != "" {
			refTy = declType.DType
		}
		p.varTypes["ref:"+name] = refTy
		if sl, okSL := ce.Args[0].Expr.(*StructLitExpr); okSL {
			p.bindStructFromExpr(name, sl, declType)
			p.varTypes["ref:"+name] = refTy
			return
		}
	}
	if sl, ok := expr.(*StructLitExpr); ok {
		if sd, okD := p.structs[sl.TypeName]; okD {
			p.varTypes["struct:"+name] = sl.TypeName
			for _, fld := range sd.Fields {
				if isIntType(fld.Type.Name) {
					p.varTypes[name+"."+fld.Name] = fld.Type.Name
				}
				if isIntType(fld.Type.Name) || fld.Type.Name == "bool" {
					p.env[name+"."+fld.Name] = linConst(0)
				}
			}
			for i, fld := range sl.Fields {
				fname := fld.Name
				if fname == "" && i < len(sd.Fields) {
					fname = sd.Fields[i].Name
				}
				if fname != "" {
					initTy := p.exprIntType(fld.Value)
					p.bind(name+"."+fname, fld.Value)
					if targetTy, okT := p.varTypes[name+"."+fname]; okT && isIntType(targetTy) {
						p.applyIntTargetNarrowGuard(name+"."+fname, initTy, targetTy)
					}
					p.bindSliceLen(name+"."+fname, fld.Value, nil)
				}
			}
		}
		return
	}
	if id, ok := expr.(*IdentExpr); ok {
		if rt, okR := p.varTypes["ref:"+id.Name]; okR {
			p.varTypes["ref:"+name] = rt
		}
		if sn, okS := p.varTypes["struct:"+id.Name]; okS {
			p.varTypes["struct:"+name] = sn
		}
		dotPrefix := id.Name + "."
		lenDotPrefix := "len(" + id.Name + "."
		for k, v := range cloneEnv(p.env) {
			if strings.HasPrefix(k, dotPrefix) {
				p.env[name+"."+strings.TrimPrefix(k, dotPrefix)] = v
			} else if strings.HasPrefix(k, lenDotPrefix) && strings.HasSuffix(k, ")") {
				fldSuffix := k[len(lenDotPrefix) : len(k)-1]
				p.env["len("+name+"."+fldSuffix+")"] = v
			}
		}
		return
	}
	if ce, ok := expr.(*CallExpr); ok {
		ck := callKey(ce)
		if sn, okS := p.varTypes["struct:"+ck]; okS {
			p.varTypes["struct:"+name] = sn
			if sd, okD := p.structs[sn]; okD {
				for _, fld := range sd.Fields {
					if isIntType(fld.Type.Name) {
						p.varTypes[name+"."+fld.Name] = fld.Type.Name
					}
					if fv, okF := p.env[ck+"."+fld.Name]; okF {
						p.env[name+"."+fld.Name] = fv
					}
					if fl, okFL := p.env["len("+ck+"."+fld.Name+")"]; okFL {
						p.env["len("+name+"."+fld.Name+")"] = fl
					}
				}
			}
			return
		}
		if fn, okF := p.funcs[ce.Callee]; okF {
			if fn.RetType.Name == "Ref" {
				refTy := fn.RetType.DType
				if refTy == "" {
					refTy = "*"
				}
				p.varTypes["ref:"+name] = refTy
			}
			if sd, okD := p.structDeclOf(fn.RetType); okD {
				p.seedOpaqueStructVar(name, sd)
				return
			}
		}
	}
	if declType != nil {
		if sd, okD := p.structDeclOf(*declType); okD {
			p.seedOpaqueStructVar(name, sd)
			return
		}
	} else if sn, okS := p.varTypes["struct:"+name]; okS {
		if sd, okD := p.structs[sn]; okD {
			p.seedOpaqueStructVar(name, sd)
		}
	}
}

func (p *prover) checkBoundsElision(node any, base string, baseExpr Expr, idxExpr Expr) {
	if p.elisions == nil {
		return
	}
	if p.exprHasMutEffect(idxExpr) || p.exprHasMutEffect(baseExpr) {
		p.elisions.recordBounds(node, false)
		return
	}
	var lenKey string
	if baseExpr == nil && base != "" {
		lenKey = "len(" + base + ")"
	} else if id, ok := baseExpr.(*IdentExpr); ok {
		lenKey = "len(" + id.Name + ")"
	} else if fe, ok := baseExpr.(*FieldExpr); ok {
		if id, ok2 := fe.X.(*IdentExpr); ok2 {
			lenKey = "len(" + id.Name + "." + fe.Field + ")"
		}
	}
	if lenKey == "" {
		p.elisions.recordBounds(node, false)
		return
	}
	lenLin, okLen := p.env[lenKey]
	if !okLen {
		p.elisions.recordBounds(node, false)
		return
	}
	idxLin, okIdx := p.linearizeChecked(idxExpr)
	if !okIdx {
		p.elisions.recordBounds(node, false)
		return
	}
	lowOK := provesRel(p.bx, p.facts, cons{idxLin, ">="})
	// Check idx <= len - 1  <=>  len - idx - 1 >= 0 (short-circuit if lowOK is false)
	highOK := false
	if lowOK {
		if negIdx, okNeg := idxLin.safeScale(-1); okNeg {
			if diff, okAdd := lenLin.safeAdd(negIdx); okAdd {
				if diff1, okAdd2 := diff.safeAdd(linConst(-1)); okAdd2 {
					highOK = provesRel(p.bx, p.facts, cons{diff1, ">="})
				}
			}
		}
	}
	p.elisions.recordBounds(node, lowOK && highOK)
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

func (p *prover) linFitsIntType(l lin, dstTy string) bool {
	dlo, dhi, _, okD := intTypeBigBounds(dstTy)
	if !okD {
		return false
	}
	bb := buildBigBox(p.bx, p.facts, p.varTypes)
	lo, hi, loInf, hiInf := bigLinRange(l, bb, p.varTypes)
	return !loInf && !hiInf && lo.Cmp(dlo) >= 0 && hi.Cmp(dhi) <= 0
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

// linearizeChecked maps e to a linear form recursively, treating an integer type cast
// T(arg) as mathematical identity ONLY when:
//  1. the cast is strictly value-preserving widening (e.g. u8/u16/u32/i8/i16/i32 -> i64), OR
//  2. arg is provably within [min(T), max(T)] under (p.bx, p.facts, p.varTypes).
//
// Narrowing and sign-changing casts without proven in-range bounds remain opaque.
func (p *prover) linearizeChecked(e Expr) (lin, bool) {
	switch x := e.(type) {
	case *UnaryExpr:
		if x.Op == "-" {
			l, ok := p.linearizeChecked(x.X)
			if !ok {
				return lin{}, false
			}
			return l.safeScale(-1)
		}
		if x.Op == "!" {
			l, ok := p.linearizeChecked(x.X)
			if !ok {
				return lin{}, false
			}
			neg, okN := l.safeScale(-1)
			if !okN {
				return lin{}, false
			}
			return linConst(1).safeAdd(neg)
		}
		return lin{}, false
	case *BinaryExpr:
		if x.Op == "&" {
			if k, ok := nonNegBitMask(x.Right); ok {
				v := p.opaque()
				addFact(p.bx, &p.facts, cons{v, ">="})
				addFact(p.bx, &p.facts, cons{v.scale(-1).add(linConst(k)), ">="})
				return v, true
			}
			if k, ok := nonNegBitMask(x.Left); ok {
				v := p.opaque()
				addFact(p.bx, &p.facts, cons{v, ">="})
				addFact(p.bx, &p.facts, cons{v.scale(-1).add(linConst(k)), ">="})
				return v, true
			}
			return lin{}, false
		}
		if x.Op == ">>" {
			// Sound non-negative right-shift: ONLY when `a >= 0` is proven and shift count `0 <= s < 64`.
			// Negative signed right-shift stays opaque because (-1 >> 1) == -1 != (-1 / 2).
			if s, okS := nonNegBitMask(x.Right); okS && s >= 0 && s < 64 {
				if a, okL := p.linearizeChecked(x.Left); okL && provesRel(p.bx, p.facts, cons{a, ">="}) {
					if a.isConst() && a.k >= 0 {
						return linConst(a.k >> uint(s)), true
					}
					if s == 0 {
						return a, true
					}
					if s <= 30 {
						return linVar(registerNIAAtom("div", a, linConst(int64(1)<<uint(s)))), true
					}
					leftTy := p.exprIntType(x.Left)
					if leftTy == "" {
						return lin{}, false
					}
					if leftTy != "u64" && !p.linFitsIntType(a, leftTy) {
						return lin{}, false
					}
					if s == 63 && leftTy != "u64" {
						return linConst(0), true
					}
					v := p.opaque()
					addFact(p.bx, &p.facts, cons{v, ">="})
					if av, okS := safeSubLin(a, v); okS {
						addFact(p.bx, &p.facts, cons{av, ">="})
					}
					loA, hiA, loInf, hiInf := p.bx.rng(a)
					if !loInf && loA >= 0 {
						if vl, okA := v.safeAdd(linConst(-(loA >> uint(s)))); okA {
							addFact(p.bx, &p.facts, cons{vl, ">="})
						}
					}
					if !hiInf && hiA >= 0 {
						if hv, okS := safeSubLin(linConst(hiA>>uint(s)), v); okS {
							addFact(p.bx, &p.facts, cons{hv, ">="})
						}
					} else if leftTy == "u64" {
						maxShifted := int64((^uint64(0)) >> uint(s))
						if hv, okS := safeSubLin(linConst(maxShifted), v); okS {
							addFact(p.bx, &p.facts, cons{hv, ">="})
						}
					} else {
						maxShifted := int64(math.MaxInt64) >> uint(s)
						if hv, okS := safeSubLin(linConst(maxShifted), v); okS {
							addFact(p.bx, &p.facts, cons{hv, ">="})
						}
					}
					return v, true
				}
			}
			return lin{}, false
		}
		if x.Op != "+" && x.Op != "-" && x.Op != "*" && x.Op != "/" && x.Op != "%" {
			return lin{}, false
		}
		a, ok1 := p.linearizeChecked(x.Left)
		b, ok2 := p.linearizeChecked(x.Right)
		if !ok1 || !ok2 {
			return lin{}, false
		}
		// Reject implicit narrowing/sign-changing casts in C binary arithmetic
		// (e.g. `u64 + u8` unified to `i64` wraps `u64 >= 2^63` negative!).
		opTy := p.exprIntType(x)
		lTy := p.exprIntType(x.Left)
		rTy := p.exprIntType(x.Right)
		if opTy != "" {
			if lTy != "" && lTy != opTy && !isWideningIntCast(lTy, opTy) && !p.linFitsIntType(a, opTy) {
				return lin{}, false
			}
			if rTy != "" && rTy != opTy && !isWideningIntCast(rTy, opTy) && !p.linFitsIntType(b, opTy) {
				return lin{}, false
			}
		}
		switch x.Op {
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
	case *CallExpr:
		if isIntType(x.Callee) && len(x.Args) == 1 {
			argLin, okA := p.linearizeChecked(x.Args[0].Expr)
			if !okA {
				return lin{}, false
			}
			if srcTy := p.exprIntType(x.Args[0].Expr); isWideningIntCast(srcTy, x.Callee) {
				return argLin, true
			}
			tlo, thi, _, okB := intTypeBigBounds(x.Callee)
			if !okB {
				return lin{}, false
			}
			if argLin.isConst() {
				if tlo.IsInt64() && thi.IsInt64() && argLin.k >= tlo.Int64() && argLin.k <= thi.Int64() {
					return argLin, true
				}
				if x.Callee == "u64" && argLin.k >= 0 {
					return argLin, true
				}
				return lin{}, false
			}
			// Fast path: check interval box directly before building full bigBox.
			lo, hi, loInf, hiInf := p.bx.rng(argLin)
			if !loInf && !hiInf {
				if tlo.IsInt64() && thi.IsInt64() && lo >= tlo.Int64() && hi <= thi.Int64() {
					return argLin, true
				}
				if x.Callee == "u64" && lo >= 0 {
					return argLin, true
				}
			}
			bb := buildBigBox(p.bx, p.facts, p.varTypes)
			alo, ahi, ali, ahiInf := bigLinRange(argLin, bb, p.varTypes)
			if !ali && !ahiInf && alo.Cmp(tlo) >= 0 && ahi.Cmp(thi) <= 0 {
				return argLin, true
			}
			return lin{}, false
		}
	}
	return linearize(e, p.env)
}

func (p *prover) bind(name string, e Expr) {
	if p.exprIsCompoundWithMut(e) {
		p.env[name] = p.opaqueExpr(e)
		return
	}
	if l, ok := p.linearizeChecked(e); ok {
		p.env[name] = l
	} else {
		p.env[name] = p.opaqueExpr(e)
	}
}

// narrowLinToIntType returns l unchanged if it is provably representable in targetTy
// (or initTy widens into targetTy), otherwise returns a fresh opaque atom constrained
// to targetTy's exact bounds.
func (p *prover) narrowLinToIntType(l lin, initTy, targetTy string) lin {
	if !isIntType(targetTy) {
		return l
	}
	if initTy != "" && (initTy == targetTy || isWideningIntCast(initTy, targetTy)) {
		return l
	}
	if p.linFitsIntType(l, targetTy) {
		return l
	}
	v := p.opaque()
	for atom := range v.c {
		addIntTypeBounds(p.bx, &p.facts, atom, targetTy)
	}
	return v
}

// applyIntTargetNarrowGuard ensures assigning/binding an expression of type initTy to
// a target variable/field of integer type targetTy never trusts out-of-range values
// (replacing them with a fresh opaque atom constrained to targetTy's exact bounds).
func (p *prover) applyIntTargetNarrowGuard(key, initTy, targetTy string) {
	if !isIntType(targetTy) {
		return
	}
	if initTy != "" && initTy == targetTy {
		return
	}
	if initTy != "" && isWideningIntCast(initTy, targetTy) {
		return
	}
	if l, okL := p.env[key]; !okL || !p.linFitsIntType(l, targetTy) {
		v := p.opaque()
		for atom := range v.c {
			addIntTypeBounds(p.bx, &p.facts, atom, targetTy)
		}
		p.env[key] = v
	}
}

// opaqueExpr returns a fresh opaque atom for a non-linear expression, seeding
// exact mathematically sound bounds for bitwise masking (x & K -> [0, K] for K >= 0).
func (p *prover) opaqueExpr(e Expr) lin {
	v := p.opaque()
	if b, ok := e.(*BinaryExpr); ok && b.Op == "&" {
		if lit, ok := b.Right.(*IntLitExpr); ok && lit.Val >= 0 {
			addFact(p.bx, &p.facts, cons{v, ">="})
			addFact(p.bx, &p.facts, cons{v.scale(-1).add(linConst(lit.Val)), ">="})
		} else if lit, ok := b.Left.(*IntLitExpr); ok && lit.Val >= 0 {
			addFact(p.bx, &p.facts, cons{v, ">="})
			addFact(p.bx, &p.facts, cons{v.scale(-1).add(linConst(lit.Val)), ">="})
		}
	}
	return v
}

// walk symbolically executes stmts; returns true once a return is reached.
func (p *prover) walk(stmts []Stmt) bool {
	for _, st := range stmts {
		if p.diag != nil {
			return true
		}
		switch s := st.(type) {
		case *GhostBlockStmt:
			// Ghost proof blocks are erased at runtime and verified by Tier-2 Viper.
			continue
		case *VarDeclStmt:
			if s.Ghost {
				if p.ghostVars == nil {
					p.ghostVars = map[string]bool{}
				}
				p.ghostVars[s.Name] = true
				continue
			}
			p.calls(s.Init)
			initTy := p.exprIntType(s.Init)
			p.bind(s.Name, s.Init)
			if s.Type != nil && isIntType(s.Type.Name) {
				p.varTypes[s.Name] = s.Type.Name
				p.applyIntTargetNarrowGuard(s.Name, initTy, s.Type.Name)
			}
			p.bindSliceLen(s.Name, s.Init, s.Type)
			p.bindStructFromExpr(s.Name, s.Init, s.Type)
		case *AssignStmt:
			if p.ghostVars[s.Name] {
				continue
			}
			p.calls(s.Value)
			initTy := p.exprIntType(s.Value)
			p.havocSubfields(s.Name)
			p.bind(s.Name, s.Value)
			if targetTy, okT := p.varTypes[s.Name]; okT && isIntType(targetTy) {
				p.applyIntTargetNarrowGuard(s.Name, initTy, targetTy)
			}
			p.bindSliceLen(s.Name, s.Value, nil)
			p.bindStructFromExpr(s.Name, s.Value, nil)
		case *FieldAssignStmt:
			p.calls(s.Value)
			initTy := p.exprIntType(s.Value)
			fk := s.Base + "." + s.Field
			p.havocSubfields(fk)
			p.bind(fk, s.Value)
			if targetTy, okT := p.varTypes[fk]; okT && isIntType(targetTy) {
				p.applyIntTargetNarrowGuard(fk, initTy, targetTy)
			}
			p.bindSliceLen(fk, s.Value, nil)
			p.havocRefAliases(s.Base, s.Field)
		case *IndexAssignStmt:
			mutIdx := p.exprHasMutEffect(s.Index)
			p.calls(s.Index)
			for _, e := range s.Rest {
				p.calls(e)
			}
			if len(s.Rest) == 0 {
				if mutIdx {
					p.elisions.recordBounds(s, false)
				} else {
					p.checkBoundsElision(s, s.Base, nil, s.Index)
				}
			}
			p.calls(s.Value)
		case *ExprStmt:
			p.calls(s.Expr)
		case *MultiVarDeclStmt:
			p.calls(s.Init)
			var retTypes []TypeRef
			if ce, ok := s.Init.(*CallExpr); ok {
				if fn, fok := p.funcs[ce.Callee]; fok {
					retTypes = fn.RetTypes
				}
			}
			for i, nm := range s.Names {
				if nm != "_" {
					if i < len(retTypes) {
						rt := retTypes[i]
						if isIntType(rt.Name) {
							p.varTypes[nm] = rt.Name
						} else if rt.Name == "Slice" {
							p.varTypes["slice:"+nm] = rt.DType
						} else if rt.Name == "str" {
							p.varTypes["slice:"+nm] = "str"
						} else if rt.Name == "Ref" {
							refTy := rt.DType
							if refTy == "" {
								refTy = "*"
							}
							p.varTypes["ref:"+nm] = refTy
						}
						if sd, okSD := p.structDeclOf(rt); okSD {
							p.varTypes["struct:"+nm] = sd.Name
						}
					}
					p.havocTarget(nm)
				}
			}
		case *MultiAssignStmt:
			p.calls(s.Init)
			for _, nm := range s.Names {
				if nm != "_" {
					p.havocTarget(nm)
				}
			}
		case *DeferStmt:
			// Deferred statements execute at function exit, NOT at the defer site.
			// Record for post-state return havoc and inspect the deferred stmt in a
			// conservative havoced copy so it neither poisons current facts nor elides
			// checks based on pre-exit state.
			p.defers = append(p.defers, s.Stmt)
			savedBx, savedFacts, savedEnv, savedVT := p.bx, p.facts, p.env, p.varTypes
			savedLoopInvs, savedLoopStmt, savedLoopBreak := p.activeLoopInvs, p.activeLoopStmt, p.loopSawBreak
			p.bx, p.facts, p.env, p.varTypes = box{}, nil, cloneEnv(savedEnv), cloneVarTypes(savedVT)
			p.activeLoopInvs, p.activeLoopStmt, p.loopSawBreak = nil, nil, false
			for k := range p.env {
				if strings.HasPrefix(k, "len(") {
					v := p.opaque()
					addFact(p.bx, &p.facts, cons{v, ">="})
					p.env[k] = v
				} else {
					p.env[k] = p.opaque()
				}
			}
			p.walk([]Stmt{s.Stmt})
			p.bx, p.facts, p.env, p.varTypes = savedBx, savedFacts, savedEnv, savedVT
			p.activeLoopInvs, p.activeLoopStmt, p.loopSawBreak = savedLoopInvs, savedLoopStmt, savedLoopBreak
		case *WithStmt:
			p.calls(s.Target)
			savedEnv := cloneEnv(p.env)
			savedVT := cloneVarTypes(p.varTypes)
			targetKey := ""
			if s.IsMut {
				targetKey = withMutTargetKey(s.Target)
			}
			// Snapshot target's pre-with metadata/value before clearing shadowed s.Name.
			initTy := p.exprIntType(s.Target)
			initLin, hasInitLin := lin{}, false
			if !p.exprHasMutEffect(s.Target) {
				initLin, hasInitLin = p.linearizeChecked(s.Target)
			}
			// Shadow s.Name cleanly BEFORE walking s.Body so outer `s.Name` never leaks inside.
			if s.Name != "" && s.Name != "_" {
				p.clearVarScope(s.Name)
				if initTy != "" {
					p.varTypes[s.Name] = initTy
				}
				if hasInitLin {
					p.env[s.Name] = initLin
				} else {
					p.env[s.Name] = p.freshOpaqueForKey(s.Name)
				}
				p.bindSliceLen(s.Name, s.Target, nil)
				p.bindStructFromExpr(s.Name, s.Target, nil)
			}
			// For `with mut v := target`, havoc the mutated target BEFORE walking s.Body too,
			// so any early `return` inside s.Body cannot snapshot stale pre-mutation fields/vars
			// into function summaries or ensures proofs.
			if s.IsMut && targetKey != "" && targetKey != s.Name {
				p.havocTarget(targetKey)
			}
			p.walkScoped(s.Body)
			if s.Name != "" && s.Name != "_" {
				p.restoreVarScope(s.Name, savedEnv, savedVT)
			}
			if s.IsMut && targetKey != "" {
				p.havocTarget(targetKey)
			}
		case *BreakStmt:
			p.loopSawBreak = true
			p.checkActiveLoopInvs("break")
			// control jump terminates fallthrough of the enclosing branch so walkIf propagates !cond
			return true
		case *ContinueStmt:
			p.checkActiveLoopInvs("continue")
			// control jump terminates fallthrough of the enclosing branch so walkIf propagates !cond
			return true
		case *ReturnStmt:
			if len(s.Values) > 0 {
				var rl []lin
				allOK := true
				for i, v := range s.Values {
					p.calls(v)
					if !p.exprIsCompoundWithMut(v) {
						if l, ok := p.linearizeChecked(v); ok {
							if p.fn != nil && i < len(p.fn.RetTypes) && isIntType(p.fn.RetTypes[i].Name) {
								l = p.narrowLinToIntType(l, p.exprIntType(v), p.fn.RetTypes[i].Name)
							}
							rl = append(rl, l)
							continue
						}
					}
					allOK = false
				}
				postEnv := cloneEnv(p.env)
				p.applyDeferHavoc(postEnv)
				if allOK {
					p.returns = append(p.returns, retPath{bx: cloneBox(p.bx), facts: cloneFacts(p.facts), rets: rl, env: postEnv, incomplete: p.pathIncomplete})
				} else {
					p.hasUnknownRet = true
				}
			} else if s.Value == nil {
				postEnv := cloneEnv(p.env)
				p.applyDeferHavoc(postEnv)
				p.returns = append(p.returns, retPath{bx: cloneBox(p.bx), facts: cloneFacts(p.facts), env: postEnv, hasRetVoid: true, incomplete: p.pathIncomplete})
			} else {
				p.calls(s.Value)
				postEnv := cloneEnv(p.env)
				p.applyDeferHavoc(postEnv)
				if sd, okS := func() (*StructDecl, bool) {
					if p.fn == nil {
						return nil, false
					}
					return p.structDeclOf(p.fn.RetType)
				}(); okS {
					rfields := map[string]lin{}
					if sl, ok := s.Value.(*StructLitExpr); ok {
						if lsd, okL := p.structs[sl.TypeName]; okL {
							sd = lsd
						}
						fldTypes := map[string]string{}
						for _, fld := range sd.Fields {
							if isIntType(fld.Type.Name) {
								fldTypes[fld.Name] = fld.Type.Name
							}
							if isIntType(fld.Type.Name) || fld.Type.Name == "bool" {
								rfields[fld.Name] = linConst(0)
							}
						}
						for i, fld := range sl.Fields {
							fname := fld.Name
							if fname == "" && i < len(sd.Fields) {
								fname = sd.Fields[i].Name
							}
							if fname == "" {
								continue
							}
							if fl, okF := p.linearizeChecked(fld.Value); okF {
								if ft, okT := fldTypes[fname]; okT {
									fl = p.narrowLinToIntType(fl, p.exprIntType(fld.Value), ft)
								}
								rfields[fname] = fl
							} else {
								rfields[fname] = p.opaqueExpr(fld.Value)
							}
							if ll, okL := p.sliceLenOfExpr(fld.Value); okL {
								rfields["len("+fname+")"] = ll
							}
						}
					} else {
						srcPrefix := ""
						if id, okId := s.Value.(*IdentExpr); okId {
							srcPrefix = id.Name
						} else if ce, okC := s.Value.(*CallExpr); okC {
							srcPrefix = callKey(ce)
						}
						if srcPrefix != "" {
							for _, fld := range sd.Fields {
								if fl, okF := p.env[srcPrefix+"."+fld.Name]; okF {
									rfields[fld.Name] = fl
								} else if isIntType(fld.Type.Name) || fld.Type.Name == "bool" {
									rfields[fld.Name] = p.opaque()
								}
								if ll, okL := p.env["len("+srcPrefix+"."+fld.Name+")"]; okL {
									rfields["len("+fld.Name+")"] = ll
								}
							}
						}
					}
					p.returns = append(p.returns, retPath{bx: cloneBox(p.bx), facts: cloneFacts(p.facts), env: postEnv, retFields: rfields, hasRetStruct: true, incomplete: p.pathIncomplete})
				} else if p.fn != nil && (p.fn.RetType.Name == "Slice" || p.fn.RetType.Name == "str") {
					if rlen, okLen := p.sliceLenOfExpr(s.Value); okLen {
						p.returns = append(p.returns, retPath{bx: cloneBox(p.bx), facts: cloneFacts(p.facts), env: postEnv, retLen: rlen, hasRetLen: true, incomplete: p.pathIncomplete})
					} else {
						p.returns = append(p.returns, retPath{bx: cloneBox(p.bx), facts: cloneFacts(p.facts), env: postEnv, hasRetVoid: true, incomplete: p.pathIncomplete})
					}
				} else if p.fn != nil && p.fn.RetType.Name == "bool" {
					if l, ok := p.linearizeChecked(s.Value); ok {
						p.returns = append(p.returns, retPath{bx: cloneBox(p.bx), facts: cloneFacts(p.facts), ret: l, env: postEnv, incomplete: p.pathIncomplete})
					} else {
						// Split boolean condition return `return cond` into (cond => true) and (!cond => false)
						tcs, okT := constraints(s.Value, p.env)
						fcs, okF := negConstraints(s.Value, p.env)
						if okT && okF {
							tbx, tfacts := cloneBox(p.bx), cloneFacts(p.facts)
							for _, c := range tcs {
								addFact(tbx, &tfacts, c)
							}
							if !boxInfeasible(tbx, tfacts) {
								p.returns = append(p.returns, retPath{bx: tbx, facts: tfacts, ret: linConst(1), env: cloneEnv(postEnv), incomplete: p.pathIncomplete})
							}
							fbx, ffacts := cloneBox(p.bx), cloneFacts(p.facts)
							for _, c := range fcs {
								addFact(fbx, &ffacts, c)
							}
							if !boxInfeasible(fbx, ffacts) {
								p.returns = append(p.returns, retPath{bx: fbx, facts: ffacts, ret: linConst(0), env: cloneEnv(postEnv), incomplete: p.pathIncomplete})
							}
						} else {
							p.hasUnknownRet = true
						}
					}
				} else if !p.exprIsCompoundWithMut(s.Value) {
					if l, ok := p.linearizeChecked(s.Value); ok {
						if p.fn != nil && isIntType(p.fn.RetType.Name) {
							l = p.narrowLinToIntType(l, p.exprIntType(s.Value), p.fn.RetType.Name)
						}
						p.returns = append(p.returns, retPath{bx: cloneBox(p.bx), facts: cloneFacts(p.facts), ret: l, env: postEnv, incomplete: p.pathIncomplete})
					} else {
						p.hasUnknownRet = true
					}
				} else {
					p.hasUnknownRet = true
				}
			}
			return true
		case *RegionStmt:
			if p.walkScoped(s.Body) {
				return true
			}
		case *IfStmt:
			p.calls(s.Cond)
			if p.walkIf(s) {
				return true
			}
		case *MatchStmt:
			p.calls(s.Expr)
			savedBx, savedFacts, savedEnv, savedVT := cloneBox(p.bx), cloneFacts(p.facts), cloneEnv(p.env), cloneVarTypes(p.varTypes)
			savedIncomplete := p.pathIncomplete
			var blocks [][]Stmt
			for _, arm := range s.Arms {
				blocks = append(blocks, arm.Body)
				p.bx, p.facts, p.env, p.varTypes = cloneBox(savedBx), cloneFacts(savedFacts), cloneEnv(savedEnv), cloneVarTypes(savedVT)
				p.pathIncomplete = true
				if arm.Binding != "" && arm.Binding != "_" {
					p.clearVarScope(arm.Binding)
					p.seedMatchArmBinding(arm)
				}
				p.walkScoped(arm.Body)
			}
			p.bx, p.facts, p.env, p.varTypes = savedBx, savedFacts, savedEnv, savedVT
			p.pathIncomplete = savedIncomplete
			p.havocBranchBlocks(blocks)
		case *SwitchStmt:
			if s.Expr != nil {
				p.calls(s.Expr)
			}
			var blocks [][]Stmt
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					p.calls(v)
				}
				blocks = append(blocks, sc.Body)
			}
			p.branch(blocks...)
		case *WhileStmt:
			if len(s.Invariants) > 0 {
				p.walkWhileInv(s)
			} else {
				inferred := p.inferCountingLoopFacts(s)
				loopWithCond := append([]Stmt{&ExprStmt{Expr: s.Cond}}, s.Body...)
				p.havoc(loopWithCond)
				for v, lo := range inferred {
					if lv, ok := p.env[v]; ok {
						if negLo, okN := safeMul64(lo, -1); okN {
							if shifted, okA := lv.safeAdd(linConst(negLo)); okA {
								addFact(p.bx, &p.facts, cons{shifted, ">="})
							}
						}
					}
				}
				p.calls(s.Cond)
				savedBx, savedFacts, savedEnv := cloneBox(p.bx), cloneFacts(p.facts), cloneEnv(p.env)
				savedLoopStmt, savedLoopInvs, savedLoopBreak := p.activeLoopStmt, p.activeLoopInvs, p.loopSawBreak
				p.activeLoopStmt, p.activeLoopInvs, p.loopSawBreak = s, nil, false
				if !p.exprHasMutEffect(s.Cond) {
					if cs, ok := constraints(s.Cond, p.env); ok {
						for _, c := range cs {
							addFact(p.bx, &p.facts, c)
						}
					}
				}
				if !boxInfeasible(p.bx, p.facts) {
					p.walkScoped(s.Body)
				}
				p.activeLoopStmt, p.activeLoopInvs, p.loopSawBreak = savedLoopStmt, savedLoopInvs, savedLoopBreak
				p.bx, p.facts, p.env = savedBx, savedFacts, savedEnv
				p.havoc(loopWithCond)
				for v, lo := range inferred {
					if lv, ok := p.env[v]; ok {
						if negLo, okN := safeMul64(lo, -1); okN {
							if shifted, okA := lv.safeAdd(linConst(negLo)); okA {
								addFact(p.bx, &p.facts, cons{shifted, ">="})
							}
						}
					}
				}
			}
		}
	}
	return false
}

// allPreExistingAtoms reports whether every SSA atom referenced by l existed before origFresh.
func allPreExistingAtoms(l lin, origFresh int) bool {
	bvars := map[string]bool{}
	collectBaseVars(l, bvars)
	for v := range bvars {
		if strings.HasPrefix(v, "$") {
			var id int
			if _, err := fmt.Sscanf(v[1:], "%d", &id); err != nil || id > origFresh {
				return false
			}
		}
	}
	return true
}

// walkIf proves both branches path-sensitively under cond / !cond and propagates !cond past early returns.
func (p *prover) walkIf(s *IfStmt) bool {
	origBx, origFacts, origEnv := cloneBox(p.bx), cloneFacts(p.facts), cloneEnv(p.env)
	origFresh := p.fresh
	origIncomplete := p.pathIncomplete

	condMut := p.exprHasMutEffect(s.Cond)
	// Then branch
	p.bx, p.facts, p.env = cloneBox(origBx), cloneFacts(origFacts), cloneEnv(origEnv)
	p.pathIncomplete = origIncomplete
	if !condMut {
		if cs, ok := constraints(s.Cond, origEnv); ok {
			for _, c := range cs {
				addFact(p.bx, &p.facts, c)
			}
		} else {
			p.pathIncomplete = true
		}
	} else {
		p.pathIncomplete = true
	}
	thenRet := true
	if !boxInfeasibleNIA(p.bx, p.facts) {
		thenRet = p.walkScoped(s.Then)
		if p.diag != nil {
			return true
		}
	}
	thenBx, thenFacts, thenEnv, thenIncomplete := p.bx, p.facts, p.env, p.pathIncomplete

	// Else branch
	p.bx, p.facts, p.env = cloneBox(origBx), cloneFacts(origFacts), cloneEnv(origEnv)
	p.pathIncomplete = origIncomplete
	if !condMut {
		if cs, ok := negConstraints(s.Cond, origEnv); ok {
			for _, c := range cs {
				addFact(p.bx, &p.facts, c)
			}
		} else {
			p.pathIncomplete = true
		}
	} else {
		p.pathIncomplete = true
	}
	elseRet := false
	if boxInfeasibleNIA(p.bx, p.facts) {
		elseRet = true
	} else if len(s.Else) > 0 {
		elseRet = p.walkScoped(s.Else)
		if p.diag != nil {
			return true
		}
	}
	elseBx, elseFacts, elseEnv, elseIncomplete := p.bx, p.facts, p.env, p.pathIncomplete

	if thenRet && elseRet {
		p.pathIncomplete = origIncomplete
		return true
	}
	if thenRet && !elseRet {
		p.bx, p.facts, p.env = elseBx, elseFacts, elseEnv
		p.pathIncomplete = elseIncomplete
		return false
	}
	if !thenRet && elseRet {
		p.bx, p.facts, p.env = thenBx, thenFacts, thenEnv
		p.pathIncomplete = thenIncomplete
		return false
	}
	p.bx, p.facts, p.env = cloneBox(origBx), cloneFacts(origFacts), cloneEnv(origEnv)
	p.pathIncomplete = origIncomplete || thenIncomplete || elseIncomplete
	// Sound interval + delta + relational join for variables assigned in either branch.
	mod := map[string]bool{}
	collectAssigned(s.Then, mod)
	collectAssigned(s.Else, mod)
	collectUnsafeMutVarsWithClosures(s.Then, p.funcs, p.byRefCaptured, mod)
	collectUnsafeMutVarsWithClosures(s.Else, p.funcs, p.byRefCaptured, mod)
	p.expandRefAliases(mod)
	// Exclude purely local variables declared in a branch that do not exist in origEnv.
	// Expand modified root variables to include all existing struct subfields (e.g. a -> a.n).
	modExpanded := map[string]bool{}
	for v := range mod {
		if _, existed := origEnv[v]; existed {
			modExpanded[v] = true
		} else if _, existedLen := origEnv["len("+v+")"]; existedLen {
			modExpanded[v] = true
		}
		dotPrefix := v + "."
		for ek := range origEnv {
			if strings.HasPrefix(ek, dotPrefix) {
				modExpanded[ek] = true
			}
		}
		lenDotPrefix := "len(" + v + "."
		for ek := range origEnv {
			if strings.HasPrefix(ek, lenDotPrefix) {
				inner := strings.TrimSuffix(strings.TrimPrefix(ek, "len("), ")")
				modExpanded[inner] = true
			}
		}
	}
	modNames := make([]string, 0, len(modExpanded))
	for v := range modExpanded {
		modNames = append(modNames, v)
	}
	sort.Strings(modNames)
	// Collect unmodified keys in origEnv for sound relational join across branches.
	unmodKeys := make([]string, 0, len(origEnv))
	for uk := range origEnv {
		if modExpanded[uk] || strings.HasPrefix(uk, "old:") {
			continue
		}
		if strings.HasPrefix(uk, "len(") && strings.HasSuffix(uk, ")") {
			inner := uk[4 : len(uk)-1]
			if modExpanded[inner] {
				continue
			}
		}
		unmodKeys = append(unmodKeys, uk)
	}
	sort.Strings(unmodKeys)

	joinVarBounds := func(atom lin, lt, le lin, origVal lin, hasOrig bool, checkRel bool) {
		var atomName string
		for k := range atom.c {
			atomName = k
		}
		// 1. Constant interval join: [min(lo1, lo2), max(hi1, hi2)], tightened by NIA + >= 0 proofs.
		tbx, tf := thenBx, thenFacts
		if hasNIAVar(lt) && len(thenFacts) <= 160 {
			tbx, tf = augmentNIA(thenBx, thenFacts, cons{lt, ">="})
		}
		ebx, ef := elseBx, elseFacts
		if hasNIAVar(le) && len(elseFacts) <= 160 {
			ebx, ef = augmentNIA(elseBx, elseFacts, cons{le, ">="})
		}
		lo1, hi1, li1, hiInf1 := tbx.rng(lt)
		lo2, hi2, li2, hiInf2 := ebx.rng(le)
		if (li1 || lo1 < 0) && len(tf) <= 160 && provesRelCore(tbx, tf, cons{lt, ">="}) {
			lo1, li1 = 0, false
		}
		if (li2 || lo2 < 0) && len(ef) <= 160 && provesRelCore(ebx, ef, cons{le, ">="}) {
			lo2, li2 = 0, false
		}
		iv := unbounded
		if !li1 && !li2 {
			lo := lo1
			if lo2 < lo {
				lo = lo2
			}
			iv.lo, iv.loInf = lo, false
		}
		if !hiInf1 && !hiInf2 {
			hi := hi1
			if hi2 > hi {
				hi = hi2
			}
			iv.hi, iv.hiInf = hi, false
		}
		if !iv.loInf || !iv.hiInf {
			p.bx[atomName] = iv
		}
		// 2. Delta join against pre-if value: origVal + min(dLo) <= atom <= origVal + max(dHi).
		if hasOrig && len(p.facts) < 128 && len(thenFacts) <= 160 && len(elseFacts) <= 160 {
			dt, okDt := safeSubLin(lt, origVal)
			de, okDe := safeSubLin(le, origVal)
			if okDt && okDe {
				dLo1, dHi1, dli1, dhi1 := tbx.rng(dt)
				dLo2, dHi2, dli2, dhi2 := ebx.rng(de)
				if (dli1 || dLo1 < 0) && provesRelCore(tbx, tf, cons{dt, ">="}) {
					dLo1, dli1 = 0, false
				}
				if (dli2 || dLo2 < 0) && provesRelCore(ebx, ef, cons{de, ">="}) {
					dLo2, dli2 = 0, false
				}
				if negDt, okN := dt.safeScale(-1); okN && (dhi1 || dHi1 > 0) && provesRelCore(tbx, tf, cons{negDt, ">="}) {
					dHi1, dhi1 = 0, false
				}
				if negDe, okN := de.safeScale(-1); okN && (dhi2 || dHi2 > 0) && provesRelCore(ebx, ef, cons{negDe, ">="}) {
					dHi2, dhi2 = 0, false
				}
				if !dli1 && !dli2 {
					dMin := dLo1
					if dLo2 < dMin {
						dMin = dLo2
					}
					if negMin, okN := safeMul64(dMin, -1); okN {
						if dAO, okS := safeSubLin(atom, origVal); okS {
							if dC, okA := dAO.safeAdd(linConst(negMin)); okA {
								c := cons{dC, ">="}
								if !p.bx.proves(c) {
									addFact(p.bx, &p.facts, c)
								}
							}
						}
					}
				}
				if !dhi1 && !dhi2 {
					dMax := dHi1
					if dHi2 > dMax {
						dMax = dHi2
					}
					if oMax, okA := origVal.safeAdd(linConst(dMax)); okA {
						if dC, okS := safeSubLin(oMax, atom); okS {
							c := cons{dC, ">="}
							if !p.bx.proves(c) {
								addFact(p.bx, &p.facts, c)
							}
						}
					}
				}
			}
		}
		// 3. Relational join against unmodified variables u in origEnv (v <= u, v < u, v >= u, v > u).
		// Capped to keep large functions (e.g. VM dispatch loops) strictly linear-time.
		if checkRel && len(p.facts) < 128 && len(thenFacts) <= 128 && len(elseFacts) <= 128 && len(modNames) <= 12 && len(unmodKeys) <= 24 {
			for _, uk := range unmodKeys {
				if len(p.facts) >= 128 {
					break
				}
				u := origEnv[uk]
				if u.isConst() || (hasOrig && linEqual(u, origVal)) {
					continue
				}
				if linEqual(lt, u) && linEqual(le, u) {
					if eqAU, ok := safeSubLin(atom, u); ok {
						addFact(p.bx, &p.facts, cons{eqAU, "=="})
					}
					continue
				}
				if ult, ok1 := safeSubLin(u, lt); ok1 {
					if ule, ok2 := safeSubLin(u, le); ok2 {
						if provesRelCore(tbx, tf, cons{ult, ">="}) && provesRelCore(ebx, ef, cons{ule, ">="}) {
							ult1, ok1m := ult.safeAdd(linConst(-1))
							ule1, ok2m := ule.safeAdd(linConst(-1))
							if ok1m && ok2m && provesRelCore(tbx, tf, cons{ult1, ">="}) && provesRelCore(ebx, ef, cons{ule1, ">="}) {
								if ua, ok3 := safeSubLin(u, atom); ok3 {
									if ua1, ok4 := ua.safeAdd(linConst(-1)); ok4 {
										c := cons{ua1, ">="}
										if !p.bx.proves(c) {
											addFact(p.bx, &p.facts, c)
										}
									}
								}
							} else if ua, ok3 := safeSubLin(u, atom); ok3 {
								c := cons{ua, ">="}
								if !p.bx.proves(c) {
									addFact(p.bx, &p.facts, c)
								}
							}
						}
					}
				}
				if ltu, ok1 := safeSubLin(lt, u); ok1 {
					if leu, ok2 := safeSubLin(le, u); ok2 {
						if provesRelCore(tbx, tf, cons{ltu, ">="}) && provesRelCore(ebx, ef, cons{leu, ">="}) {
							ltu1, ok1m := ltu.safeAdd(linConst(-1))
							leu1, ok2m := leu.safeAdd(linConst(-1))
							if ok1m && ok2m && provesRelCore(tbx, tf, cons{ltu1, ">="}) && provesRelCore(ebx, ef, cons{leu1, ">="}) {
								if au, ok3 := safeSubLin(atom, u); ok3 {
									if au1, ok4 := au.safeAdd(linConst(-1)); ok4 {
										c := cons{au1, ">="}
										if !p.bx.proves(c) {
											addFact(p.bx, &p.facts, c)
										}
									}
								}
							} else if au, ok3 := safeSubLin(atom, u); ok3 {
								c := cons{au, ">="}
								if !p.bx.proves(c) {
									addFact(p.bx, &p.facts, c)
								}
							}
						}
					}
				}
			}
		}
	}

	for _, v := range modNames {
		origVal, hasOrig := origEnv[v]
		lt, okT := thenEnv[v]
		le, okE := elseEnv[v]
		if okT && okE {
			leEqLt := false
			if d, ok := safeSubLin(le, lt); ok && len(elseFacts) <= 160 {
				leEqLt = provesRelCore(elseBx, elseFacts, cons{d, "=="})
			}
			ltEqLe := false
			if d, ok := safeSubLin(lt, le); ok && len(thenFacts) <= 160 {
				ltEqLe = provesRelCore(thenBx, thenFacts, cons{d, "=="})
			}
			if allPreExistingAtoms(lt, origFresh) && (linEqual(lt, le) || leEqLt) {
				p.env[v] = lt
			} else if allPreExistingAtoms(le, origFresh) && ltEqLe {
				p.env[v] = le
			} else {
				atom := p.opaque()
				p.env[v] = atom
				joinVarBounds(atom, lt, le, origVal, hasOrig, true)
			}
		} else {
			p.env[v] = p.opaque()
		}
		// Join slice/str length if tracked, preserving unchanged or bounded lengths across branches.
		lk := "len(" + v + ")"
		if origL, hasOrigL := origEnv[lk]; hasOrigL {
			ltL, okTL := thenEnv[lk]
			leL, okEL := elseEnv[lk]
			if okTL && okEL && linEqual(ltL, origL) && linEqual(leL, origL) {
				p.env[lk] = origL
			} else if okTL && okEL {
				latom := p.opaque()
				p.env[lk] = latom
				addFact(p.bx, &p.facts, cons{latom, ">="})
				joinVarBounds(latom, ltL, leL, origL, true, false)
			} else {
				p.havocVarLen(v)
			}
		} else {
			p.havocVarLen(v)
		}
	}
	return false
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

// walkWhileInv verifies loop invariants by induction (base + step) and assumes invariant (and !cond when no break) after the loop.
func (p *prover) walkWhileInv(s *WhileStmt) {
	// Any len(...) atom is inherently non-negative.
	for _, inv := range s.Invariants {
		if cs, ok := constraints(inv.Expr, p.env); ok {
			for _, c := range cs {
				for v := range c.L.c {
					if strings.HasPrefix(v, "len(") {
						addFact(p.bx, &p.facts, cons{linVar(v), ">="})
					}
				}
			}
		}
	}
	// 1. Base case: invariants must hold at loop entry.
	for invIdx, inv := range s.Invariants {
		if p.isTier2Invariant(inv.Expr) {
			p.elisions.recordInvariant(s, invIdx, false)
			p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "invariant_base", Line: inv.Span.Line, Col: inv.Span.Col,
				Formula: "tier2-spec (requires --viper or --gnoprove)", Status: "tier2_pending", Solver: "tier2-pending"})
			continue
		}
		cs, ok := constraints(inv.Expr, p.env)
		if !ok {
			if p.fnHasTier2Pre() || p.pathIncomplete {
				p.elisions.recordInvariant(s, invIdx, false)
				p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "invariant_base", Line: inv.Span.Line, Col: inv.Span.Col,
					Formula: "tier2-spec (requires --viper or --gnoprove)", Status: "tier2_pending", Solver: "tier2-pending"})
				continue
			}
			p.diag = &Diagnostic{ErrorCode: "E308_INVARIANT_UNPROVEN", File: p.file, Span: inv.Span,
				Message: "loop invariant is outside the linear prover core at loop entry"}
			return
		}
		parts := []string{}
		deferredTier2 := false
		for _, c := range cs {
			parts = append(parts, c.L.String()+" "+c.op+" 0")
			if !provesRel(p.bx, p.facts, c) {
				if p.fnHasTier2Pre() || p.pathIncomplete {
					deferredTier2 = true
					break
				}
				p.diag = &Diagnostic{ErrorCode: "E308_INVARIANT_UNPROVEN", File: p.file, Span: inv.Span,
					Message: fmt.Sprintf("loop invariant cannot be proved at loop entry (%s %s 0)", c.L.String(), c.op)}
				return
			}
		}
		if deferredTier2 {
			p.elisions.recordInvariant(s, invIdx, false)
			p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "invariant_base", Line: inv.Span.Line, Col: inv.Span.Col,
				Formula: strings.Join(parts, " && "), Status: "tier2_pending", Solver: "tier2-pending"})
			continue
		}
		p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "invariant_base", Line: inv.Span.Line, Col: inv.Span.Col,
			Formula: strings.Join(parts, " && "), Status: "proven"})
	}

	// 2. Inductive step: havoc loop-modified vars (including mutations in s.Cond!),
	// assume invariants, check s.Cond calls/overflow/div0 BEFORE assuming s.Cond,
	// then assume s.Cond, walk body, and re-check invariants.
	mod := map[string]bool{}
	collectAssigned(s.Body, mod)
	collectUnsafeMutVarsWithClosures(s.Body, p.funcs, p.byRefCaptured, mod)
	collectUnsafeMutVarsWithClosures([]Stmt{&ExprStmt{Expr: s.Cond}}, p.funcs, p.byRefCaptured, mod)
	p.expandRefAliases(mod)
	modNames := make([]string, 0, len(mod))
	for v := range mod {
		modNames = append(modNames, v)
	}
	sort.Strings(modNames)

	origBx, origFacts, origEnv := cloneBox(p.bx), cloneFacts(p.facts), cloneEnv(p.env)
	origIncomplete := p.pathIncomplete
	p.bx, p.facts, p.env = cloneBox(origBx), cloneFacts(origFacts), cloneEnv(origEnv)
	for _, v := range modNames {
		p.havocTarget(v)
	}
	for _, inv := range s.Invariants {
		if cs, ok := constraints(inv.Expr, p.env); ok {
			for _, c := range cs {
				addFact(p.bx, &p.facts, c)
			}
		} else {
			p.pathIncomplete = true
		}
	}
	condMut := p.exprHasMutEffect(s.Cond)
	p.calls(s.Cond)
	if !condMut {
		if cs, ok := constraints(s.Cond, p.env); ok {
			for _, c := range cs {
				addFact(p.bx, &p.facts, c)
			}
		} else {
			p.pathIncomplete = true
		}
	} else {
		p.pathIncomplete = true
	}
	savedLoopStmt, savedLoopInvs, savedLoopBreak := p.activeLoopStmt, p.activeLoopInvs, p.loopSawBreak
	p.activeLoopStmt = s
	p.activeLoopInvs = s.Invariants
	p.loopSawBreak = false
	bodyEnded := p.walkScoped(s.Body)
	sawBreak := p.loopSawBreak || hasUnnestedBreak(s.Body)
	p.activeLoopStmt, p.activeLoopInvs, p.loopSawBreak = savedLoopStmt, savedLoopInvs, savedLoopBreak
	if p.diag != nil {
		return
	}
	for invIdx, inv := range s.Invariants {
		if p.isTier2Invariant(inv.Expr) {
			p.elisions.recordInvariant(s, invIdx, false)
			p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "invariant_step", Line: inv.Span.Line, Col: inv.Span.Col,
				Formula: "tier2-spec (requires --viper or --gnoprove)", Status: "tier2_pending", Solver: "tier2-pending"})
			continue
		}
		if !bodyEnded {
			cs, ok := constraints(inv.Expr, p.env)
			if !ok {
				p.elisions.recordInvariant(s, invIdx, false)
				if p.fnHasTier2Pre() || p.pathIncomplete {
					p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "invariant_step", Line: inv.Span.Line, Col: inv.Span.Col,
						Formula: "tier2-spec (requires --viper or --gnoprove)", Status: "tier2_pending", Solver: "tier2-pending"})
					continue
				}
				p.diag = &Diagnostic{ErrorCode: "E308_INVARIANT_UNPROVEN", File: p.file, Span: inv.Span,
					Message: "loop invariant is outside the linear prover core after loop body"}
				return
			}
			parts := []string{}
			deferredTier2 := false
			for _, c := range cs {
				parts = append(parts, c.L.String()+" "+c.op+" 0")
				if !provesRel(p.bx, p.facts, c) {
					p.elisions.recordInvariant(s, invIdx, false)
					if p.fnHasTier2Pre() || p.pathIncomplete {
						deferredTier2 = true
						break
					}
					p.diag = &Diagnostic{ErrorCode: "E308_INVARIANT_UNPROVEN", File: p.file, Span: inv.Span,
						Message: fmt.Sprintf("loop invariant is not preserved by loop body (%s %s 0)", c.L.String(), c.op)}
					return
				}
			}
			if deferredTier2 {
				p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "invariant_step", Line: inv.Span.Line, Col: inv.Span.Col,
					Formula: strings.Join(parts, " && "), Status: "tier2_pending", Solver: "tier2-pending"})
				continue
			}
			p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "invariant_step", Line: inv.Span.Line, Col: inv.Span.Col,
				Formula: strings.Join(parts, " && "), Status: "proven"})
		} else {
			p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "invariant_step", Line: inv.Span.Line, Col: inv.Span.Col,
				Formula: "verified on all jump paths", Status: "proven"})
		}
		p.elisions.recordInvariant(s, invIdx, true)
	}

	// 3. Post-loop state: fresh symbolic values for modified vars (including slice lengths and struct fields!)
	// satisfying invariants, and !cond ONLY when the loop cannot exit via break.
	p.bx, p.facts, p.env = origBx, origFacts, origEnv
	p.pathIncomplete = origIncomplete
	for _, v := range modNames {
		p.havocTarget(v)
	}
	for _, inv := range s.Invariants {
		if cs, ok := constraints(inv.Expr, p.env); ok {
			for _, c := range cs {
				addFact(p.bx, &p.facts, c)
			}
		} else {
			p.pathIncomplete = true
		}
	}
	if !sawBreak && !condMut {
		if cs, ok := negConstraints(s.Cond, p.env); ok {
			for _, c := range cs {
				addFact(p.bx, &p.facts, c)
			}
		} else {
			p.pathIncomplete = true
		}
	} else {
		p.pathIncomplete = true
	}
}

// branch walks each block from the current env, then forgets anything assigned.
func (p *prover) branch(blocks ...[]Stmt) {
	savedBx, savedFacts, savedEnv := cloneBox(p.bx), cloneFacts(p.facts), cloneEnv(p.env)
	savedIncomplete := p.pathIncomplete
	for _, b := range blocks {
		p.bx, p.facts, p.env = cloneBox(savedBx), cloneFacts(savedFacts), cloneEnv(savedEnv)
		p.pathIncomplete = true
		p.walkScoped(b)
	}
	p.bx, p.facts, p.env = savedBx, savedFacts, savedEnv
	p.pathIncomplete = savedIncomplete
	p.havocBranchBlocks(blocks)
}

func (p *prover) havocBranchBlocks(blocks [][]Stmt) {
	targets := map[string]bool{}
	for _, b := range blocks {
		collectAssigned(b, targets)
		collectUnsafeMutVarsWithClosures(b, p.funcs, p.byRefCaptured, targets)
	}
	p.expandRefAliases(targets)
	names := make([]string, 0, len(targets))
	for v := range targets {
		if _, ok := p.env[v]; ok {
			names = append(names, v)
		} else if _, okL := p.env["len("+v+")"]; okL {
			names = append(names, v)
		} else if _, okS := p.varTypes["struct:"+v]; okS {
			names = append(names, v)
		}
	}
	sort.Strings(names)
	for _, v := range names {
		p.havocTarget(v)
	}
}

func (p *prover) havoc(stmts []Stmt) {
	targets := map[string]bool{}
	collectAssigned(stmts, targets)
	collectUnsafeMutVarsWithClosures(stmts, p.funcs, p.byRefCaptured, targets)
	p.expandRefAliases(targets)
	names := make([]string, 0, len(targets))
	for v := range targets {
		names = append(names, v)
	}
	sort.Strings(names)
	for _, v := range names {
		p.havocTarget(v)
	}
}

// calls checks the `requires` of every callee in e against its arguments.
func (p *prover) calls(e Expr) {
	switch x := e.(type) {
	case *BinaryExpr:
		mutSides := p.exprHasMutEffect(x.Left) || p.exprHasMutEffect(x.Right)
		p.calls(x.Left)
		p.calls(x.Right)
		if (x.Op == "/" || x.Op == "%") && p.diag == nil && !mutSides {
			if r, ok := p.linearizeChecked(x.Right); ok && !(r.isConst() && r.k != 0) {
				if provesRel(p.bx, p.facts, cons{r, "=="}) && !provesRel(p.bx, p.facts, cons{linConst(-1), ">="}) {
					p.diag = &Diagnostic{
						ErrorCode:     "E301_CONTRACT_VIOLATION",
						File:          p.file,
						Span:          x.Span,
						Message:       fmt.Sprintf("division/modulo by zero in %q: divisor (%s) is provably 0", p.fn.Name, r.String()),
						SuggestedEdit: "guard the divisor with `if d != 0` or add a `requires d != 0` contract",
					}
				}
			}
		}
		if p.elisions != nil && p.diag == nil {
			ty := p.exprIntType(x)
			switch x.Op {
			case "+", "-", "*":
				safe := false
				if !mutSides {
					a, ok1 := p.linearizeChecked(x.Left)
					b, ok2 := p.linearizeChecked(x.Right)
					safe = ok1 && ok2 && ty != "" && checkArithNoOverflow(p.bx, p.facts, p.varTypes, x.Op, a, b, ty)
				}
				p.elisions.recordArith(x, ty, safe)
			case "/", "%":
				safe := false
				if !mutSides {
					a, ok1 := p.linearizeChecked(x.Left)
					b, ok2 := p.linearizeChecked(x.Right)
					safe = ok1 && ok2 && ty != "" && checkDivModSafe(p.bx, p.facts, p.varTypes, a, b, ty)
				}
				p.elisions.recordDivMod(x, ty, safe)
			}
		}
	case *UnaryExpr:
		mutX := p.exprHasMutEffect(x.X)
		p.calls(x.X)
		if x.Op == "-" && p.elisions != nil && p.diag == nil {
			ty := p.exprIntType(x)
			safe := false
			if !mutX {
				a, ok := p.linearizeChecked(x.X)
				safe = ok && ty != "" && checkUnaryNegSafe(p.bx, p.facts, p.varTypes, a, ty)
			}
			p.elisions.recordUnaryNeg(x, ty, safe)
		}
	case *IndexExpr:
		mutIdx := p.exprHasMutEffect(x.BaseExpr) || p.exprHasMutEffect(x.Index)
		if x.BaseExpr != nil {
			p.calls(x.BaseExpr)
		}
		p.calls(x.Index)
		for _, e := range x.Rest {
			p.calls(e)
		}
		if len(x.Rest) == 0 {
			if mutIdx {
				p.elisions.recordBounds(x, false)
			} else {
				p.checkBoundsElision(x, x.Base, x.BaseExpr, x.Index)
			}
		}
	case *FieldExpr:
		p.calls(x.X)
	case *SliceExpr:
		if x.Lo != nil {
			p.calls(x.Lo)
		}
		if x.Hi != nil {
			p.calls(x.Hi)
		}
	case *StructLitExpr:
		for _, f := range x.Fields {
			p.calls(f.Value)
		}
	case *CallExpr:
		for _, a := range x.Args {
			p.calls(a.Expr)
		}
		var callee *FnDecl
		var sub map[string]lin
		if x.Callee == "proof_assert" && len(x.Args) == 1 && p.diag == nil {
			if p.isSpecOrGhost(x.Args[0].Expr) {
				p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: "assert", Line: x.Span.Line, Col: x.Span.Col,
					Formula: "tier2-spec (requires --viper)", Status: "tier2_pending", Solver: "tier2-pending"})
				return
			}
			cs, ok := constraints(x.Args[0].Expr, p.env)
			ob := Obligation{Fn: p.fn.Name, Kind: "assert", Line: x.Span.Line, Col: x.Span.Col, Status: "unknown"}
			if ok {
				parts := []string{}
				allP := true
				for _, c := range cs {
					parts = append(parts, c.L.String()+" "+c.op+" 0")
					if !provesRel(p.bx, p.facts, c) {
						allP = false
					}
				}
				ob.Formula = strings.Join(parts, " && ")
				if allP {
					ob.Status = "proven"
					for _, c := range cs {
						addFact(p.bx, &p.facts, c)
					}
				} else {
					p.diag = &Diagnostic{
						ErrorCode: "E301_CONTRACT_VIOLATION",
						File:      p.file,
						Span:      x.Span,
						Message:   fmt.Sprintf("proof_assert failed in %q: cannot prove (%s)", p.fn.Name, ob.Formula),
					}
				}
			} else {
				p.diag = &Diagnostic{
					ErrorCode: "E301_CONTRACT_VIOLATION",
					File:      p.file,
					Span:      x.Span,
					Message:   fmt.Sprintf("proof_assert failed in %q: condition outside decidable linear core", p.fn.Name),
				}
			}
			p.obs = append(p.obs, ob)
		} else if fn, ok := p.funcs[x.Callee]; ok && p.diag == nil {
			if fn.Ghost {
				return
			}
			callee = fn
			if len(x.Args) == len(callee.Params) {
				sub = p.argSub(x, callee)
			}
			p.checkCall(x, callee)
		}
		if x.Callee == "push" && len(x.Args) == 2 {
			// push(mut xs, v) always appends exactly 1 element when it returns.
			var pushKey string
			if id, ok := x.Args[0].Expr.(*IdentExpr); ok {
				pushKey = id.Name
			} else if fe, ok := x.Args[0].Expr.(*FieldExpr); ok {
				if base, okB := fe.X.(*IdentExpr); okB {
					pushKey = base.Name + "." + fe.Field
				}
			}
			if pushKey != "" {
				oldLen, hasOld := p.env["len("+pushKey+")"]
				p.havocTarget(pushKey)
				if hasOld {
					addFact(p.bx, &p.facts, cons{oldLen, ">="})
					p.env["len("+pushKey+")"] = oldLen.add(linConst(1))
				} else if newLen, okNew := p.env["len("+pushKey+")"]; okNew {
					addFact(p.bx, &p.facts, cons{newLen.add(linConst(-1)), ">="})
				}
			} else if rid := rootIdent(x.Args[0].Expr); rid != nil {
				p.havocTarget(rid.Name)
			}
		} else {
			for i, a := range x.Args {
				isMutArg := a.Mode == ModeMut || (callee != nil && i < len(callee.Params) && callee.Params[i].Mode == ModeMut)
				if !isMutArg {
					continue
				}
				if id, ok := a.Expr.(*IdentExpr); ok {
					p.havocTarget(id.Name)
					if callee != nil && i < len(callee.Params) {
						if sd, ok := p.structDeclOf(callee.Params[i].Type); ok {
							fsum := p.fieldSummaries[callee.Name]
							for _, fld := range sd.Fields {
								if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || fld.Type.Name == "Tensor" {
									p.havocVarLen(id.Name + "." + fld.Name)
									continue
								}
								if !isIntType(fld.Type.Name) && fld.Type.Name != "bool" {
									continue
								}
								cKey := id.Name + "." + fld.Name
								sKey := callee.Params[i].Name + "." + fld.Name
								if fld.Type.Name == "i64" && fsum != nil && sub != nil {
									if postL, ok := fsum[sKey]; ok {
										if resolved, ok := substLin(postL, sub); ok {
											p.env[cKey] = resolved
											continue
										}
									}
								}
								p.env[cKey] = p.freshOpaqueForKey(cKey)
							}
						}
					}
				} else if fe, ok := a.Expr.(*FieldExpr); ok {
					if base, okB := fe.X.(*IdentExpr); okB {
						p.havocTarget(base.Name + "." + fe.Field)
					} else if rid := rootIdent(a.Expr); rid != nil {
						p.havocTarget(rid.Name)
					}
				} else if rid := rootIdent(a.Expr); rid != nil {
					p.havocTarget(rid.Name)
				}
			}
		}
		// Any call (especially indirect closure invocation) may mutate outer variables captured ByRef.
		if len(p.byRefCaptured) > 0 && x.Callee != "len" && x.Callee != "old" && x.Callee != "proof_assert" && x.Callee != "push" && !isIntType(x.Callee) {
			for cv := range p.byRefCaptured {
				p.havocTarget(cv)
			}
		}
		if callee != nil && p.diag == nil {
			hasEns := false
			for _, ct := range callee.Contracts {
				if ct.Kind == "ensures" {
					hasEns = true
					break
				}
			}
			if callee.Imported || (callee != p.fn && callee.ExternABI == "" && hasEns) {
				p.compose(x, callee, sub)
			}
		}
	}
}

func (p *prover) checkCall(x *CallExpr, callee *FnDecl) {
	if len(x.Args) != len(callee.Params) {
		return
	}
	sub := p.argSub(x, callee)
	for _, ct := range callee.Contracts {
		if ct.Kind != "requires" {
			continue
		}
		cs, ok := constraints(ct.Expr, sub)
		if !ok {
			continue // mentions dims/floats: left to the runtime check
		}
		ob := Obligation{Fn: p.fn.Name, Kind: "requires", Callee: callee.Name, Line: x.Span.Line, Col: x.Span.Col, Status: "proven"}
		parts := []string{}
		for _, c := range cs {
			parts = append(parts, c.L.String()+" "+c.op+" 0")
			if refutesRel(p.bx, p.facts, c) && !provesRel(p.bx, p.facts, cons{linConst(-1), ">="}) {
				p.diag = &Diagnostic{
					ErrorCode:     "E301_CONTRACT_VIOLATION",
					File:          p.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("call to %q always violates its precondition (%s %s 0)", callee.Name, c.L.String(), c.op),
					SuggestedEdit: fmt.Sprintf("pass arguments satisfying the `requires` of %q", callee.Name),
				}
				return
			}
			if !provesRel(p.bx, p.facts, c) {
				ob.Status = "unknown"
			}
		}
		ob.Formula = strings.Join(parts, " && ")
		p.obs = append(p.obs, ob)
	}
}

func callKey(x *CallExpr) string { return fmt.Sprintf("call@%p", x) }

// argSub maps callee params to the linearized call args (opaque if non-linear).
func (p *prover) argSub(x *CallExpr, callee *FnDecl) map[string]lin {
	sub := map[string]lin{}
	for i, prm := range callee.Params {
		if sd, ok := p.structDeclOf(prm.Type); ok {
			if id, ok := x.Args[i].Expr.(*IdentExpr); ok {
				for _, fld := range sd.Fields {
					if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || fld.Type.Name == "Tensor" {
						lk := "len(" + id.Name + "." + fld.Name + ")"
						if l, okL := p.env[lk]; okL {
							addFact(p.bx, &p.facts, cons{l, ">="})
							sub["len("+prm.Name+"."+fld.Name+")"] = l
						} else {
							v := p.opaque()
							addFact(p.bx, &p.facts, cons{v, ">="})
							sub["len("+prm.Name+"."+fld.Name+")"] = v
						}
						continue
					}
					if !isIntType(fld.Type.Name) && fld.Type.Name != "bool" {
						continue
					}
					if l, ok := p.env[id.Name+"."+fld.Name]; ok {
						sub[prm.Name+"."+fld.Name] = l
					} else {
						sub[prm.Name+"."+fld.Name] = p.opaque()
					}
				}
			}
			continue
		}
		if prm.Type.Name == "Slice" || prm.Type.Name == "str" || prm.Type.Name == "Map" || prm.Type.Name == "Tensor" {
			if id, ok := x.Args[i].Expr.(*IdentExpr); ok {
				k := "len(" + id.Name + ")"
				if l, ok2 := p.env[k]; ok2 {
					addFact(p.bx, &p.facts, cons{l, ">="})
					sub["len("+prm.Name+")"] = l
				} else {
					v := p.opaque()
					addFact(p.bx, &p.facts, cons{v, ">="})
					sub["len("+prm.Name+")"] = v
				}
			} else if fe, ok := x.Args[i].Expr.(*FieldExpr); ok {
				if id, ok2 := fe.X.(*IdentExpr); ok2 {
					k := "len(" + id.Name + "." + fe.Field + ")"
					if l, ok3 := p.env[k]; ok3 {
						addFact(p.bx, &p.facts, cons{l, ">="})
						sub["len("+prm.Name+")"] = l
					} else {
						v := p.opaque()
						addFact(p.bx, &p.facts, cons{v, ">="})
						sub["len("+prm.Name+")"] = v
					}
				}
			} else {
				v := p.opaque()
				addFact(p.bx, &p.facts, cons{v, ">="})
				sub["len("+prm.Name+")"] = v
			}
		}
		if l, ok := p.linearizeChecked(x.Args[i].Expr); ok {
			if isIntType(prm.Type.Name) {
				l = p.narrowLinToIntType(l, p.exprIntType(x.Args[i].Expr), prm.Type.Name)
			}
			sub[prm.Name] = l
		} else {
			sub[prm.Name] = p.opaqueExpr(x.Args[i].Expr)
		}
	}
	return sub
}

// seedOpaqueStructVar registers fresh opaque linear atoms (with type bounds) for a
// local struct variable initialized from a slice read or uncontracted call so branch
// guards like `if ak.balance >= 0` propagate into downstream calls and proofs.
func (p *prover) seedOpaqueStructVar(name string, sd *StructDecl) {
	if sd == nil {
		return
	}
	p.varTypes["struct:"+name] = sd.Name
	for _, fld := range sd.Fields {
		fk := name + "." + fld.Name
		if isIntType(fld.Type.Name) {
			p.varTypes[fk] = fld.Type.Name
			v := p.opaque()
			for atom := range v.c {
				tightenIntTypeBounds(p.bx, atom, fld.Type.Name)
			}
			p.env[fk] = v
		} else if fld.Type.Name == "bool" {
			v := p.opaque()
			p.bx.tighten(cons{v, ">="})
			p.bx.tighten(cons{linConst(1).add(v.scale(-1)), ">="})
			p.env[fk] = v
		} else if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || fld.Type.Name == "Tensor" {
			lv := p.opaque()
			p.bx.tighten(cons{lv, ">="})
			p.env["len("+fk+")"] = lv
		}
	}
}

// compose names the result of a certified call and assumes the callee's `ensures`
// using pre-call arg values (preSub) for `old(...)` and post-call values for bare `mut` params,
// their lengths, and their struct fields.
func (p *prover) compose(x *CallExpr, callee *FnDecl, preSub map[string]lin) {
	if len(x.Args) != len(callee.Params) {
		return
	}
	rt := callee.RetType.Name
	retStruct, isRetStruct := p.structDeclOf(callee.RetType)
	isRetScalar := isIntType(rt) || rt == "bool"
	isRetSeq := rt == "Slice" || rt == "str"
	isRetVoid := rt == "" || rt == "void"
	if !isRetScalar && !isRetStruct && !isRetSeq && !isRetVoid {
		return
	}
	sub := cloneEnv(preSub)
	if sub == nil {
		sub = p.argSub(x, callee)
	}
	for i, prm := range callee.Params {
		if prm.Mode != ModeMut && x.Args[i].Mode != ModeMut {
			continue
		}
		var argName string
		if id, ok := x.Args[i].Expr.(*IdentExpr); ok {
			argName = id.Name
		} else if fe, ok := x.Args[i].Expr.(*FieldExpr); ok {
			if id, ok2 := fe.X.(*IdentExpr); ok2 {
				argName = id.Name + "." + fe.Field
			}
		}
		if pre, ok := sub[prm.Name]; ok {
			sub["old:"+prm.Name] = pre
			if argName != "" {
				if post, okP := p.env[argName]; okP {
					sub[prm.Name] = post
				} else {
					sub[prm.Name] = p.opaque()
				}
			} else {
				sub[prm.Name] = p.opaque()
			}
		}
		if preLen, ok := sub["len("+prm.Name+")"]; ok {
			sub["old:len("+prm.Name+")"] = preLen
			if argName != "" {
				if postLen, okP := p.env["len("+argName+")"]; okP {
					addFact(p.bx, &p.facts, cons{postLen, ">="})
					sub["len("+prm.Name+")"] = postLen
				} else {
					v := p.opaque()
					addFact(p.bx, &p.facts, cons{v, ">="})
					sub["len("+prm.Name+")"] = v
				}
			} else {
				v := p.opaque()
				addFact(p.bx, &p.facts, cons{v, ">="})
				sub["len("+prm.Name+")"] = v
			}
		}
		if sd, ok := p.structDeclOf(prm.Type); ok {
			for _, fld := range sd.Fields {
				fk := prm.Name + "." + fld.Name
				if preF, okF := sub[fk]; okF {
					sub["old:"+fk] = preF
					if argName != "" {
						if postF, okP := p.env[argName+"."+fld.Name]; okP {
							sub[fk] = postF
						} else {
							sub[fk] = p.opaque()
						}
					} else {
						sub[fk] = p.opaque()
					}
				}
				flk := "len(" + fk + ")"
				if preFL, okFL := sub[flk]; okFL {
					sub["old:"+flk] = preFL
					if argName != "" {
						if postFL, okP := p.env["len("+argName+"."+fld.Name+")"]; okP {
							addFact(p.bx, &p.facts, cons{postFL, ">="})
							sub[flk] = postFL
						} else {
							v := p.opaque()
							addFact(p.bx, &p.facts, cons{v, ">="})
							sub[flk] = v
						}
					} else {
						v := p.opaque()
						addFact(p.bx, &p.facts, cons{v, ">="})
						sub[flk] = v
					}
				}
			}
		}
	}
	ck := callKey(x)
	if isRetScalar {
		r := p.opaque()
		if isIntType(rt) {
			for atom := range r.c {
				addIntTypeBounds(p.bx, &p.facts, atom, rt)
			}
		} else if rt == "bool" {
			addFact(p.bx, &p.facts, cons{r, ">="})
			addFact(p.bx, &p.facts, cons{linConst(1).add(r.scale(-1)), ">="})
		}
		sub["result"] = r
		p.env[ck] = r
	} else if isRetStruct {
		p.varTypes["struct:"+ck] = retStruct.Name
		for _, fld := range retStruct.Fields {
			if isIntType(fld.Type.Name) {
				fa := p.opaque()
				for atom := range fa.c {
					addIntTypeBounds(p.bx, &p.facts, atom, fld.Type.Name)
				}
				sub["result."+fld.Name] = fa
				p.env[ck+"."+fld.Name] = fa
			} else if fld.Type.Name == "bool" {
				fa := p.opaque()
				addFact(p.bx, &p.facts, cons{fa, ">="})
				addFact(p.bx, &p.facts, cons{linConst(1).add(fa.scale(-1)), ">="})
				sub["result."+fld.Name] = fa
				p.env[ck+"."+fld.Name] = fa
			} else if fld.Type.Name == "Slice" || fld.Type.Name == "str" || fld.Type.Name == "Map" || fld.Type.Name == "Tensor" {
				fl := p.opaque()
				addFact(p.bx, &p.facts, cons{fl, ">="})
				sub["len(result."+fld.Name+")"] = fl
				p.env["len("+ck+"."+fld.Name+")"] = fl
			}
		}
	} else if isRetSeq {
		rl := p.opaque()
		addFact(p.bx, &p.facts, cons{rl, ">="})
		sub["len(result)"] = rl
		p.env["len("+ck+")"] = rl
		if rt == "Slice" {
			p.varTypes["slice:"+ck] = callee.RetType.DType
		} else {
			p.varTypes["slice:"+ck] = "str"
		}
	}
	for _, ct := range callee.Contracts {
		if ct.Kind != "ensures" {
			continue
		}
		cs, _ := constraints(ct.Expr, sub)
		for _, c := range cs {
			addFact(p.bx, &p.facts, c)
		}
	}
}
