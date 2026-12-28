package main

import (
	"fmt"
	"math/rand"
	"slices"
)

// Statements and whole programs of the generator.

func (g *mgen) block(n int) []*mstmt {
	g.push()
	defer g.pop()
	return g.stmts(n)
}

func (g *mgen) stmts(n int) (out []*mstmt) {
	for ; n > 0; n-- {
		seen := len(g.vars[len(g.vars)-1])
		next := g.stmt()
		if len(next) == 1 { // its own names do not count yet
			top := g.vars[len(g.vars)-1]
			g.vars[len(g.vars)-1] = top[:seen:seen]
			g.tries(next[0])
			g.vars[len(g.vars)-1] = top
		}
		out = append(out, next...)
		if k := len(out); k > 0 {
			switch out[k-1].op {
			case "return", "break", "continue":
				return out
			}
		}
		if g.fn.name == "f" && !g.small && g.one(2) {
			if v, ok := g.pick(func(v mvar) bool { return v.t.kind != "func" && v.t.kind != "iface" && (v.name == g.hot || g.one(4)) }); ok {
				out = append(out, g.note(ref(v)))
			}
		}
	}
	return out
}

// note mixes a value into h, the checksum that f returns.
func (g *mgen) note(e *mexpr) *mstmt {
	h := ref(mvar{name: "h", t: tI64})
	return &mstmt{op: "set", s: "=", e: []*mexpr{h, builtin("wrap_add", tI64, builtin("wrap_mul", tI64, h, lit(tI64, 31)), g.digest(e))}}
}

// name is new, or hides a variable of an outer block.
func (g *mgen) name(p string) string {
	if len(g.vars) > 2 && g.one(6) {
		if v, ok := g.pick(func(v mvar) bool { return !v.loop }); ok {
			for _, w := range g.vars[len(g.vars)-1] {
				if w.name == v.name {
					return g.fresh(p)
				}
			}
			return v.name
		}
	}
	return g.fresh(p)
}

func (g *mgen) declare() *mstmt {
	t := g.anyType()
	if !g.gno && !g.small && g.one(10) {
		t = tFunc
	}
	if g.iface != nil && g.one(6) {
		t = g.iface
	}
	return g.declareAs(t)
}

func (g *mgen) declareAs(t *mtype) *mstmt {
	e := g.expr(t, 2)
	if e.op == "var" && t.kind == "func" {
		e = g.value(t)
	}
	if t.kind != "func" && t.kind != "iface" && e.op != "nil" && e.op != "lit" && g.one(3) {
		v := mvar{name: g.name("c"), t: t}
		g.add(v)
		return &mstmt{op: "let", s: v.name, e: []*mexpr{e}}
	}
	v := mvar{name: g.name("v"), t: t, set: t.kind != "func" && t.kind != "iface"}
	g.add(v)
	s := &mstmt{op: "var", s: v.name, t: t, e: []*mexpr{e}}
	if t.kind != "func" && t.kind != "iface" && e.op != "nil" && e.op != "lit" && g.one(4) {
		s.t = nil
	}
	return s
}

func (g *mgen) effect() *mstmt {
	for i := 0; i < 8; i++ {
		switch g.r.Intn(8) {
		case 7:
			if s := g.setAll(); s != nil {
				return s
			}
			continue
		case 0, 1: // x = e, with any place
			e := g.target()
			if e == nil {
				continue
			}
			if e.t == tI64 && !g.gno && !g.small && g.one(4) {
				return &mstmt{op: "set", s: "=", e: []*mexpr{e, g.callNow(1)}}
			}
			return &mstmt{op: "set", s: "=", e: []*mexpr{e, g.expr(e.t, 2)}}
		case 2: // x += e
			e := g.target()
			if e == nil || e.t.kind != "int" && e.t.kind != "float" {
				continue
			}
			ops := []string{"+", "-", "+", "-", "*", "/"}
			if e.t.kind == "int" {
				ops = append(ops, "++", "--", "%")
				if !g.small {
					ops = append(ops, "&", "|", "^", "<<", ">>")
				}
			}
			op := ops[g.r.Intn(len(ops))]
			var by *mexpr
			switch {
			case op == "++" || op == "--":
				return &mstmt{op: "set", s: op, e: []*mexpr{e}}
			case op == "<<" || op == ">>":
				by = lit(tI64, int64(g.r.Intn(9)))
			case e.t.kind == "int" && (op == "/" || op == "%"):
				by = lit(e.t, int64(1+g.r.Intn(9)))
			case e.t == tI64 && !g.gno && !g.small && g.one(3):
				by = g.callNow(1) // it may change e: e is read after it
			default:
				by = g.expr(e.t, 1)
			}
			return &mstmt{op: "set", s: op + "=", e: []*mexpr{e, by}}
		case 3, 4:
			t := g.pickType([]*mtype{tI64, tI64, tU8, tStr})
			if len(g.structs) > 0 && g.one(3) {
				t = g.pickType(g.structs)
			}
			e := g.path(listOf(t), true)
			if e == nil || e.op == "index" {
				continue
			}
			return &mstmt{op: "do", e: []*mexpr{g.without(e, func() *mexpr { return builtin("push", nil, asMut(e), g.expr(t, 1)) })}}
		case 5:
			k := g.pickType([]*mtype{tI64, tStr})
			e := g.path(mapOf(k, tI64), true)
			if e == nil {
				continue
			}
			return &mstmt{op: "do", e: []*mexpr{g.without(e, func() *mexpr {
				if g.one(4) {
					return builtin("map_del", nil, asMut(e), g.expr(k, 1))
				}
				return builtin("map_set", nil, asMut(e), g.expr(k, 1), g.expr(tI64, 1))
			})}}
		case 6: // a call for its effect
			fn := g.anyFn(func(f *mfunc) bool { return len(f.res) == 0 && f.recv == nil })
			if fn == nil {
				continue
			}
			if a, ok := g.args(fn, 1); ok {
				return &mstmt{op: "do", e: []*mexpr{{op: "call", fn: fn, a: a}}}
			}
		}
	}
	return nil
}

// without makes an expression that does not name the variable of e.
func (g *mgen) without(e *mexpr, f func() *mexpr) *mexpr {
	old := g.ban
	g.ban = map[string]bool{root(e): true}
	for k := range old {
		g.ban[k] = true
	}
	defer func() { g.ban = old }()
	return f()
}

func (g *mgen) anyFn(ok func(*mfunc) bool) *mfunc {
	for _, i := range g.r.Perm(len(g.p.fns)) {
		if ok(g.p.fns[i]) {
			return g.p.fns[i]
		}
	}
	return nil
}

// target is a place to assign to: x, x.f or x[i] (SPEC §4.3).
// setAll is `x, y = e, f`; often a swap.
func (g *mgen) setAll() *mstmt {
	var to, vs []*mexpr
	for i := 0; i < 2+g.r.Intn(2); i++ {
		e := g.target()
		if e == nil {
			return nil
		}
		if i > 0 && g.one(2) {
			if p := g.path(to[0].t, true); p != nil && (p.op == "var" || p.a[0].op == "var") {
				e = p
			}
		}
		way := mway(e)
		for _, t := range to {
			if w := mway(t); slices.Contains(way[:len(way)-1], w[len(w)-1]) {
				return nil // refused: it is not clear which place e is
			}
		}
		to = append(to, e)
	}
	for i, e := range to {
		if o := to[(i+1)%len(to)]; o.t == e.t && !g.one(4) {
			vs = append(vs, o)
		} else {
			vs = append(vs, g.expr(e.t, 1))
		}
	}
	return &mstmt{op: "setall", n: len(to), e: append(to, vs...)}
}

// mway names the places on the way to a target, as SPEC §4.3 does.
func mway(e *mexpr) []string {
	switch e.op {
	case "field":
		return append(mway(e.a[0]), "."+e.s)
	case "index":
		way := mway(e.a[0])
		return append(way, way[len(way)-1]+"[]")
	}
	return []string{e.s}
}

func (g *mgen) target() *mexpr {
	for i := 0; i < 10; i++ {
		t := g.scalar()
		if g.one(3) {
			t = g.anyType()
		}
		e := g.path(t, true)
		if e == nil || e.op != "var" && e.a[0].op != "var" {
			continue
		}
		return e
	}
	return nil
}

func (g *mgen) inner(f func() []*mstmt) []*mstmt {
	g.depth++
	defer func() { g.depth-- }()
	return f()
}

func (g *mgen) stmt() []*mstmt {
	one := func(s *mstmt) []*mstmt {
		if s == nil {
			return nil
		}
		return []*mstmt{s}
	}
	if g.hot == "" || g.one(4) {
		if v, ok := g.pick(func(v mvar) bool { return v.set }); ok {
			g.hot = v.name
		}
	}
	if !g.small && g.one(8) {
		if out := g.share(); out != nil {
			return out
		}
	}
	if !g.small && g.one(12) { // a call whose result says if it worked
		if fn := g.anyFn(func(f *mfunc) bool { return f.recv == nil && !f.generic && len(f.res) == 1 && isSum(f.res[0]) }); fn != nil {
			if a, ok := g.args(fn, 1); ok {
				v := mvar{name: g.fresh("c"), t: fn.res[0]}
				g.add(v)
				return one(&mstmt{op: "let", s: v.name, e: []*mexpr{{op: "call", t: v.t, fn: fn, a: a}}})
			}
		}
	}
	k := g.r.Intn(24)
	if g.small {
		k = []int{0, 5, 6, 12, 13, 20, 17, 21}[g.r.Intn(6+min(2, len(g.p.fns)))]
	}
	if g.depth > 2 && k >= 12 && k < 20 {
		k = 6
	}
	switch {
	case k < 4:
		return one(g.declare())
	case k < 12:
		return one(g.effect())
	case k < 15:
		s := &mstmt{op: "if", e: []*mexpr{g.cond(2)}}
		s.b = append(s.b, g.inner(func() []*mstmt { return g.block(1 + g.r.Intn(3)) }))
		if g.one(2) {
			s.b = append(s.b, g.inner(func() []*mstmt { return g.block(1 + g.r.Intn(2)) }))
			s.n = g.r.Intn(2) // "else if" where it can be
		}
		return one(s)
	case k < 17:
		return g.loop()
	case k == 17:
		return one(g.choose())
	case k == 18:
		return one(g.match())
	case k == 19:
		return one(g.wrapped())
	case k == 20:
		if g.loops == 0 && g.depth > 0 {
			return one(g.leave())
		}
		if g.loops > 0 {
			word := []string{"break", "continue"}[g.r.Intn(2)]
			return one(&mstmt{op: "if", e: []*mexpr{g.cond(1)}, b: [][]*mstmt{{{op: word}}}})
		}
	case k == 21:
		fn := g.anyFn(func(f *mfunc) bool { return len(f.res) == 2 })
		if fn == nil {
			return nil
		}
		a, ok := g.args(fn, 1)
		if !ok {
			return nil
		}
		call := &mexpr{op: "call", fn: fn, a: a}
		names := []string{g.name("c"), "_"}
		if g.one(2) {
			names[1] = g.fresh("c")
		}
		for i, n := range names {
			if n != "_" {
				g.add(mvar{name: n, t: fn.res[i]})
			}
		}
		return one(&mstmt{op: "multi", ss: names, e: []*mexpr{call}})
	case k == 22:
		if g.depth == 0 && g.loops == 0 && g.fn.name != "f" && g.one(2) {
			s := g.effect()
			if s != nil && slices.ContainsFunc(s.targets(), func(e *mexpr) bool { return !isPlain(e) }) {
				return one(s) // the target of a deferred assignment cannot have a call
			}
			if s != nil {
				return one(&mstmt{op: "defer", b: [][]*mstmt{{s}}})
			}
		}
	case k == 23:
		return one(&mstmt{op: "do", e: []*mexpr{builtin("assert", nil, g.cond(1))}})
	}
	return one(g.effect())
}

// share copies a container, and changes one of the two: the other must stay as it was (SPEC §5.3).
func (g *mgen) share() (out []*mstmt) {
	v, ok := g.pick(func(v mvar) bool {
		return v.set && (v.t.kind == "slice" || v.t.kind == "map" || v.t.kind == "struct")
	})
	if !ok {
		return nil
	}
	c := mvar{name: g.fresh("v"), t: v.t, set: true}
	out = append(out, &mstmt{op: "var", s: c.name, t: c.t, e: []*mexpr{ref(v)}})
	g.add(c)
	was := g.hot
	for i := 0; i < 2; i++ {
		if g.hot = v.name; g.one(2) {
			g.hot = c.name
		}
		if s := g.effect(); s != nil {
			out = append(out, s)
		}
	}
	if g.hot = was; g.fn.name == "f" {
		out = append(out, g.note(ref(v)), g.note(ref(c)))
	}
	return out
}

func (g *mgen) leave() *mstmt {
	s := &mstmt{op: "return"}
	for _, t := range g.fn.res {
		s.e = append(s.e, g.expr(t, 1))
	}
	if g.fn.name == "f" && !g.small {
		s.e[0] = g.note(s.e[0]).e[1]
	}
	return s
}

func (g *mgen) loop() []*mstmt {
	if g.one(2) {
		if out := g.rangeLoop(); out != nil {
			return out
		}
	}
	i := mvar{name: g.fresh("k"), t: tI64, loop: true}
	start := &mstmt{op: "var", s: i.name, t: tI64, e: []*mexpr{lit(tI64, 0)}}
	g.add(i)
	var to *mexpr = lit(tI64, int64(1+g.r.Intn(5)))
	if g.one(3) {
		if e := g.path(listOf(tI64), false); e != nil && e.op == "var" {
			to = builtin("len", tI64, e)
		}
	}
	s := &mstmt{op: "for", e: []*mexpr{bin("<", tBool, ref(i), to)}}
	if g.one(5) {
		s.e[0] = &mexpr{op: "lit", t: tBool, v: true}
	}
	if g.one(2) {
		s.e = append(s.e, bin(">=", tBool, ref(i), lit(tI64, 0)))
	}
	if to.op == "lit" && g.one(3) {
		s.e = append(s.e, bin("<=", tBool, ref(i), to))
	}
	if g.one(3) {
		s.e = append(s.e, g.guess()...)
	}
	step := &mstmt{op: "set", s: "=", e: []*mexpr{ref(i), bin("+", tI64, ref(i), lit(tI64, 1))}}
	if g.one(3) {
		step = &mstmt{op: "set", s: "++", e: []*mexpr{ref(i)}}
	}
	g.loops++
	g.push()
	body := g.inner(func() []*mstmt { return g.stmts(1 + g.r.Intn(3)) })
	g.pop()
	g.loops--
	if s.e[0].op == "lit" {
		leave := &mstmt{op: "if", e: []*mexpr{bin(">=", tBool, ref(i), to)}, b: [][]*mstmt{{{op: "break"}}}}
		body = append([]*mstmt{leave, step}, body...)
	} else {
		body = append([]*mstmt{step}, body...)
	}
	s.b = [][]*mstmt{body}
	return []*mstmt{start, s}
}

// rangeLoop runs over a list: mostly a variable, which the body may change.
func (g *mgen) rangeLoop() (out []*mstmt) {
	var over *mexpr
	if v, ok := g.pick(func(v mvar) bool { return v.t.kind == "slice" }); ok && !g.one(4) {
		over = ref(v)
	} else if over = g.expr(listOf(g.pickType([]*mtype{tI64, tI64, tU8, tStr})), 2); over.op != "var" && over.op != "call" && over.op != "builtin" && over.op != "make" {
		return nil
	}
	s := &mstmt{op: "range", ss: []string{"_", "_"}, e: []*mexpr{over}}
	g.push()
	defer g.pop()
	if !g.one(4) {
		s.ss[0] = g.fresh("k")
		g.add(mvar{name: s.ss[0], t: tI64})
		if g.one(3) {
			s.e = append(s.e, bin(">=", tBool, ref(mvar{name: s.ss[0], t: tI64}), lit(tI64, 0)))
		}
	}
	if g.one(3) {
		s.e = append(s.e, g.guess()...)
	}
	if !g.one(4) {
		s.ss[1] = g.fresh("v")
		g.add(mvar{name: s.ss[1], t: over.t.elem})
	}
	g.loops++
	body := g.inner(func() []*mstmt { return g.stmts(1 + g.r.Intn(3)) })
	g.loops--
	s.b = [][]*mstmt{body}
	if over.op != "var" {
		return []*mstmt{s}
	}
	whole, part := false, false
	eachStmt(body, func(b *mstmt) {
		for _, e := range b.targets() {
			if root(e) == over.s {
				whole, part = whole || e.op == "var", part || e.op != "var"
			}
		}
		for _, n := range b.ss {
			whole = whole || b.op == "multiset" && n == over.s
		}
		for _, e := range b.e {
			eachExpr(e, func(e *mexpr) { part = part || (e.mut || e.op == "method") && root(e) == over.s })
		}
	})
	if whole && part { // refused (E102): run over a copy
		c := g.fresh("v")
		out = append(out, &mstmt{op: "let", s: c, t: over.t, e: []*mexpr{over}})
		s.e[0] = ref(mvar{name: c, t: over.t})
	}
	return append(out, s)
}

// guess is a promise about a number or a length. The ones that do not hold are dropped later.
func (g *mgen) guess() []*mexpr {
	var x *mexpr
	if v, ok := g.pick(func(v mvar) bool { return v.t.kind == "int" }); ok && !g.one(3) {
		x = ref(v)
	} else if v, ok := g.pick(func(v mvar) bool { return v.t.kind == "slice" }); ok {
		x = builtin("len", tI64, ref(v))
	} else {
		return nil
	}
	if x.t == tI64 && g.one(3) { // the promise itself can overflow
		x = bin([]string{"+", "-", "*"}[g.r.Intn(3)], tI64, x, lit(tI64, int64(1+g.r.Intn(3))))
	}
	op := []string{">=", "<=", "==", "!=", ">="}[g.r.Intn(5)]
	return []*mexpr{bin(op, tBool, x, lit(x.t, int64(g.r.Intn(4))))}
}

func (g *mgen) choose() *mstmt {
	s := &mstmt{op: "switch"}
	var cases []*mexpr
	if g.one(3) {
		s.e = []*mexpr{nil}
		for i := 1 + g.r.Intn(2); i > 0; i-- {
			cases = append(cases, g.cond(1))
		}
	} else {
		t := g.pickType([]*mtype{tI64, tI64, tU8, tStr})
		if g.small {
			t = tI64
		}
		x := g.live(t, 1)
		if x == nil {
			return nil
		}
		s.e = []*mexpr{x}
		for _, n := range g.r.Perm(4)[:1+g.r.Intn(3)] {
			if t == tStr {
				cases = append(cases, &mexpr{op: "lit", t: t, v: []string{"", "a", "ab", "b"}[n]})
			} else {
				cases = append(cases, lit(t, int64(n)))
			}
		}
	}
	s.e = append(s.e, cases...)
	n := len(cases)
	if g.one(2) {
		n++
	}
	for i := 0; i < n; i++ {
		b := g.inner(func() []*mstmt { return g.block(1 + g.r.Intn(2)) })
		if g.one(5) {
			b = append([]*mstmt{{op: "if", e: []*mexpr{g.cond(1)}, b: [][]*mstmt{{{op: "break"}}}}}, b...)
		}
		s.b = append(s.b, b)
	}
	return s
}

func (g *mgen) match() *mstmt {
	if len(g.enums) == 0 {
		return nil
	}
	t := g.pickType(g.enums)
	e := g.path(t, false)
	if e == nil || e.op != "var" {
		return nil
	}
	s := &mstmt{op: "match", t: t, e: []*mexpr{e}, n: len(t.fields)}
	if g.one(3) {
		s.n = 1 + g.r.Intn(len(t.fields)-1)
	}
	for i := 0; i <= s.n; i++ {
		if i == s.n && s.n == len(t.fields) {
			break
		}
		g.push()
		name := ""
		if i < s.n && t.fields[i].t != nil {
			name = g.fresh("p")
			g.add(mvar{name: name, t: t.fields[i].t})
		}
		s.ss = append(s.ss, name)
		s.b = append(s.b, g.inner(func() []*mstmt { return g.stmts(1 + g.r.Intn(2)) }))
		g.pop()
	}
	return s
}

// wrapped is a `with mut` or a `region` block.
func (g *mgen) wrapped() *mstmt {
	if g.gno || g.one(3) {
		return &mstmt{op: "region", s: g.fresh("a"), b: [][]*mstmt{g.inner(func() []*mstmt { return g.block(1 + g.r.Intn(3)) })}}
	}
	t := g.anyType()
	e := g.path(t, true)
	if e == nil || e.op == "var" || t.kind == "ref" {
		return nil
	}
	s := &mstmt{op: "with", s: g.fresh("w"), e: []*mexpr{e}}
	old := g.ban
	g.ban = map[string]bool{root(e): true}
	for k := range old {
		g.ban[k] = true
	}
	for _, n := range g.named(e) {
		g.ban[n] = true
	}
	g.push()
	g.add(mvar{name: s.s, t: t, set: true})
	s.b = [][]*mstmt{g.inner(func() []*mstmt { return g.stmts(1 + g.r.Intn(3)) })}
	g.pop()
	g.ban = old
	return s
}

// Functions.

func (g *mgen) function(name string) *mfunc {
	f := &mfunc{name: name}
	g.fn, g.vars, g.depth, g.loops = f, [][]mvar{nil}, 0, 0
	for n := 1 + g.r.Intn(3); n > 0; n-- {
		p := mparam{name: g.fresh("q"), t: g.anyType()}
		switch p.t.kind {
		case "int", "bool", "str", "float", "enum":
			p.mut = !g.gno && g.one(3)
		case "struct", "slice", "map":
			p.mut = g.one(2)
		}
		f.ps = append(f.ps, p)
		g.add(mvar{name: p.name, t: p.t, set: p.mut})
	}
	switch g.r.Intn(6) {
	case 0:
	case 1:
		f.res = []*mtype{g.scalar(), g.scalar()}
	case 2:
		f.res = []*mtype{g.anyType()}
	case 3:
		f.res = []*mtype{g.scalar()}
	default:
		f.res = []*mtype{tI64}
	}
	if len(g.enums) > 0 && g.one(2) {
		if t := g.pickType(g.enums); isSum(t) {
			f.res = []*mtype{t}
		}
	}
	if g.one(3) {
		f.requires = g.guess()
	}
	f.ensures = g.promises(f)
	if g.one(8) && len(f.res) == 1 { // it calls itself with a smaller number
		n := mparam{name: g.fresh("n"), t: tI64}
		f.ps = append(f.ps, n)
		g.add(mvar{name: n.name, t: n.t})
		stop := &mstmt{op: "if", e: []*mexpr{bin("<=", tBool, ref(mvar{name: n.name, t: n.t}), lit(tI64, 0))}, b: [][]*mstmt{{g.leave()}}}
		if a, ok := g.args(f, 1); ok {
			a[len(a)-1] = bin("-", tI64, ref(mvar{name: n.name, t: n.t}), lit(tI64, int64(1+g.r.Intn(2))))
			v := mvar{name: g.fresh("c"), t: f.res[0]}
			f.body = []*mstmt{stop, {op: "let", s: v.name, e: []*mexpr{{op: "call", t: f.res[0], fn: f, a: a}}}}
			g.add(v)
		} else {
			f.body = []*mstmt{stop}
		}
	}
	if g.short {
		f.body = append(f.body, g.stmts(1)...)
	} else {
		f.body = append(f.body, g.stmts(1+g.r.Intn(5))...)
	}
	if len(f.res) > 0 {
		f.body = append(f.body, g.leave())
		g.tries(f.body[len(f.body)-1])
	}
	return f
}

// promises are guesses about the result and the `mut` parameters.
func (g *mgen) promises(f *mfunc) (out []*mexpr) {
	if len(f.res) == 1 && f.res[0].kind == "int" && g.one(2) {
		r := &mexpr{op: "var", t: f.res[0], s: "result"}
		out = append(out, bin([]string{">=", "<=", "!="}[g.r.Intn(3)], tBool, r, lit(r.t, int64(g.r.Intn(3)))))
		for _, p := range f.ps {
			if p.t == r.t && !p.mut && g.one(2) {
				out = append(out, bin([]string{">=", "<=", "=="}[g.r.Intn(3)], tBool, r, ref(mvar{name: p.name, t: p.t})))
			}
		}
	}
	for _, p := range f.ps {
		if !p.mut || g.one(2) {
			continue
		}
		v := ref(mvar{name: p.name, t: p.t})
		if p.t.kind == "slice" {
			v = builtin("len", tI64, v)
		} else if p.t.kind != "int" {
			continue
		}
		op := []string{">=", "<=", "==", "=="}[g.r.Intn(4)]
		out = append(out, bin(op, tBool, v, &mexpr{op: "old", t: v.t, a: []*mexpr{v}}))
	}
	return out
}

// methods give two structs the same method, and an interface that has it.
func (g *mgen) methods() {
	if g.small || len(g.structs) == 0 || !g.one(2) {
		return
	}
	name, changes := g.fresh("m"), g.one(3)
	kinds := append([]*mtype(nil), g.structs[:min(2, len(g.structs))]...)
	if g.node != nil {
		kinds[0] = g.node
	}
	for i, t := range kinds {
		if i == 2 {
			break
		}
		f := &mfunc{name: name, recv: &mparam{name: g.fresh("s"), t: t, mut: changes}, ps: []mparam{{name: g.fresh("q"), t: tI64}}, res: []*mtype{tI64}}
		g.fn, g.vars, g.depth, g.loops = f, [][]mvar{nil}, 0, 0
		g.add(mvar{name: f.recv.name, t: t, set: changes})
		g.add(mvar{name: f.ps[0].name, t: tI64})
		f.body = append(g.stmts(g.r.Intn(3)), g.leave())
		g.p.fns = append(g.p.fns, f)
		g.boxes = append(g.boxes, t)
	}
	if changes {
		return // a box would need a method that changes nothing
	}
	g.iface = &mtype{kind: "iface", name: g.fresh("I")}
	g.p.ifcs = append(g.p.ifcs, fmt.Sprintf("type %s interface { %s(q i64) i64 }", g.iface.name, name))
	// Through the interface, the method is found when the program runs.
	q, x := mparam{name: g.fresh("q"), t: g.iface}, mparam{name: g.fresh("q"), t: tI64}
	via := &mexpr{op: "method", t: tI64, s: name, a: []*mexpr{{op: "var", t: g.iface, s: q.name}, {op: "var", t: tI64, s: x.name}}}
	g.p.fns = append(g.p.fns, &mfunc{name: g.fresh("g"), ps: []mparam{q, x}, res: []*mtype{tI64}, body: []*mstmt{{op: "return", e: []*mexpr{via}}}})
}

// A digest turns a value of any type into a number, so that a wrong part of it is seen.
func (g *mgen) digest(e *mexpr) *mexpr {
	mix := func(h *mexpr, x *mexpr) *mexpr {
		return builtin("wrap_add", tI64, builtin("wrap_mul", tI64, h, lit(tI64, 31)), x)
	}
	switch e.t.kind {
	case "int":
		if e.t == tI64 {
			return e
		}
		return &mexpr{op: "cast", t: tI64, a: []*mexpr{e}}
	case "float":
		return &mexpr{op: "cast", t: tI64, a: []*mexpr{bin("*", e.t, e, &mexpr{op: "lit", t: e.t, v: 8.0})}}
	}
	if f := g.digests[e.t.name]; f != nil {
		return &mexpr{op: "call", t: tI64, fn: f, a: []*mexpr{e}}
	}
	q := mparam{name: g.fresh("q"), t: e.t}
	x, h := &mexpr{op: "var", t: e.t, s: q.name}, mvar{name: g.fresh("h"), t: tI64}
	f := &mfunc{name: g.fresh("d"), ps: []mparam{q}, res: []*mtype{tI64}}
	g.digests[e.t.name] = f
	add := func(v *mexpr) *mstmt { return &mstmt{op: "set", s: "=", e: []*mexpr{ref(h), mix(ref(h), v)}} }
	ret := func(v *mexpr) *mstmt { return &mstmt{op: "return", e: []*mexpr{v}} }
	start := &mstmt{op: "var", s: h.name, t: tI64, e: []*mexpr{lit(tI64, 1)}}
	i := mvar{name: g.fresh("k"), t: tI64}
	each := func(n *mexpr, body ...*mstmt) []*mstmt {
		body = append(body, &mstmt{op: "set", s: "++", e: []*mexpr{ref(i)}})
		return []*mstmt{{op: "var", s: i.name, t: tI64, e: []*mexpr{lit(tI64, 0)}},
			{op: "for", e: []*mexpr{bin("<", tBool, ref(i), n), bin(">=", tBool, ref(i), lit(tI64, 0))}, b: [][]*mstmt{body}}}
	}
	switch e.t.kind {
	case "bool":
		f.body = []*mstmt{{op: "if", e: []*mexpr{x}, b: [][]*mstmt{{ret(lit(tI64, 1))}}}, ret(lit(tI64, 0))}
	case "str":
		f.body = append([]*mstmt{start}, each(builtin("len", tI64, x), add(builtin("str_byte", tI64, x, ref(i))))...)
		f.body = append(f.body, ret(ref(h)))
	case "slice":
		f.body = append([]*mstmt{start}, each(builtin("len", tI64, x), add(g.digest(&mexpr{op: "index", t: e.t.elem, a: []*mexpr{x, ref(i)}})))...)
		f.body = append(f.body, ret(ref(h)))
	case "map":
		ks := mvar{name: g.fresh("c"), t: listOf(e.t.key)}
		k := &mexpr{op: "index", t: e.t.key, a: []*mexpr{ref(ks), ref(i)}}
		f.body = append([]*mstmt{start, {op: "let", s: ks.name, e: []*mexpr{builtin("map_keys", ks.t, x)}}},
			each(builtin("len", tI64, ref(ks)), add(g.digest(k)), add(g.digest(builtin("map_get", e.t.elem, x, k))))...)
		f.body = append(f.body, ret(ref(h)))
	case "struct":
		f.body = []*mstmt{start}
		for n, fl := range e.t.fields {
			f.body = append(f.body, add(g.digest(&mexpr{op: "field", t: fl.t, s: fl.name, n: []int{n}, a: []*mexpr{x}})))
		}
		f.body = append(f.body, ret(ref(h)))
	case "enum":
		s := &mstmt{op: "match", t: e.t, e: []*mexpr{x}, n: len(e.t.fields)}
		for n, v := range e.t.fields {
			p, r := "", lit(tI64, int64(n))
			if v.t != nil {
				p = g.fresh("p")
				r = mix(r, g.digest(&mexpr{op: "var", t: v.t, s: p}))
			}
			s.ss, s.b = append(s.ss, p), append(s.b, []*mstmt{ret(r)})
		}
		f.body = []*mstmt{s, ret(lit(tI64, -1))}
	case "ref": // one step only: a list may be a ring
		f.body = []*mstmt{{op: "if", e: []*mexpr{builtin("is_nil", tBool, x)}, b: [][]*mstmt{{ret(lit(tI64, 9))}}},
			ret(&mexpr{op: "field", t: tI64, s: e.t.elem.fields[0].name, n: []int{0}, a: []*mexpr{x}})}
	}
	g.p.fns = append(g.p.fns, f)
	return &mexpr{op: "call", t: tI64, fn: f, a: []*mexpr{e}}
}

// randomProg makes one program; f is its last function.
func randomProg(seed int64) *mprog { return randomProgWith(seed, 0) }

// randomProgWith adds that many short functions.
func randomProgWith(seed int64, more int) *mprog {
	g := &mgen{r: rand.New(rand.NewSource(seed)), p: &mprog{}, digests: map[string]*mfunc{}, maybes: map[string]*mfunc{}, gno: seed%4 == 1, small: seed%4 == 2 || seed%8 == 3}
	helpers := g.r.Intn(4)
	if seed%8 == 3 { // one function without structs and calls: all that SMT covers
		helpers = 0
	} else {
		g.types()
		g.constants()
		if !g.small {
			g.shared()
		}
		g.methods()
	}
	for n := helpers; n > 0; n-- {
		g.p.fns = append(g.p.fns, g.function(g.fresh("g")))
	}
	for g.short = true; more > 0; more-- {
		g.p.fns = append(g.p.fns, g.function(g.fresh("s")))
	}
	g.short = false
	f := &mfunc{name: "f", res: []*mtype{tI64}}
	g.fn, g.vars, g.depth, g.loops = f, [][]mvar{nil}, 0, 0
	for i, t := range []*mtype{tI64, g.pickType([]*mtype{tI64, tI64, tBool, tU8, tI32})}[:1+g.r.Intn(2)] {
		p := mparam{name: []string{"a", "b"}[i], t: t}
		f.ps = append(f.ps, p)
		g.add(mvar{name: p.name, t: t})
	}
	if !g.small { // something to work with
		h := mvar{name: "h", t: tI64, loop: true}
		g.add(h)
		f.body = append(f.body, &mstmt{op: "var", s: "h", t: tI64, e: []*mexpr{lit(tI64, 1)}})
		for _, t := range []*mtype{tI64, listOf(tI64), g.anyType(), g.anyType()} {
			if g.one(3) {
				continue
			}
			if v := plainValue(t); v != nil {
				d := mvar{name: g.fresh("v"), t: t, set: true}
				g.add(d)
				f.body = append(f.body, &mstmt{op: "var", s: d.name, t: t, e: []*mexpr{v}})
			}
		}
	}
	f.body = append(f.body, g.stmts(4+g.r.Intn(7))...)
	if !g.small {
		for _, v := range g.visible(func(v mvar) bool { return v.name != "h" && v.t.kind != "func" && v.t.kind != "iface" }) {
			f.body = append(f.body, g.note(ref(v)))
		}
	}
	f.body = append(f.body, g.leave())
	g.p.fns = append(g.p.fns, f)
	g.p.allowOnly()
	if !g.one(5) {
		g.p.repair(seed)
	}
	return g.p
}

func isPlain(e *mexpr) (plain bool) {
	plain = true
	eachExpr(e, func(x *mexpr) {
		plain = plain && x.op != "call" && x.op != "apply" && x.op != "callnow" && x.op != "method" && (x.op != "builtin" || x.s == "len")
	})
	return plain
}
