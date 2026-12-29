package main

import (
	"fmt"
	"math/big"
	"math/rand"
)

// The generator: typed random programs over the trees of random_model_test.go.

type mvar struct {
	name string
	t    *mtype
	set  bool // it may be changed
	loop bool // it counts a loop: changed only by the loop itself
	fn   *mexpr
}

type mgen struct {
	r       *rand.Rand
	p       *mprog
	gno     bool // leave out what emit-gno refuses
	small   bool // only numbers, booleans and structs of them, without loops: what SMT and Lean cover
	vars    [][]mvar
	ban     map[string]bool // names that the rest of this call may not use (SPEC §5.2)
	seq     int
	short   bool   // functions of one or two statements
	nest    int    // calls around this expression
	hot     string // a variable that this part of the program prefers, so that its uses meet
	loops   int    // loops around this statement
	depth   int
	fn      *mfunc
	pure    bool
	inLent  bool // inside a closure for a `scoped func` parameter
	digests map[string]*mfunc
	maybes  map[string]*mfunc
	structs []*mtype
	enums   []*mtype
	node    *mtype // a struct used behind Ref
	iface   *mtype
	boxes   []*mtype
}

func (g *mgen) one(n int) bool        { return g.r.Intn(n) == 0 }
func (g *mgen) fresh(p string) string { g.seq++; return fmt.Sprintf("%s%d", p, g.seq) }

func lit(t *mtype, n int64) *mexpr { return &mexpr{op: "lit", t: t, v: num(n)} }
func ref(v mvar) *mexpr            { return &mexpr{op: "var", t: v.t, s: v.name} }
func bin(op string, t *mtype, a, b *mexpr) *mexpr {
	return &mexpr{op: "bin", s: op, t: t, a: []*mexpr{a, b}}
}
func builtin(name string, t *mtype, a ...*mexpr) *mexpr {
	return &mexpr{op: "builtin", s: name, t: t, a: a}
}
func asMut(e *mexpr) *mexpr { c := *e; c.mut = true; return &c }

func (g *mgen) pickType(ts []*mtype) *mtype { return ts[g.r.Intn(len(ts))] }

func (g *mgen) scalar() *mtype {
	if g.small {
		return g.pickType([]*mtype{tI64, tI64, tI64, tBool, g.pickType(tInts)})
	}
	switch g.r.Intn(10) {
	case 0, 1, 2, 3, 4:
		return tI64
	case 5:
		return tBool
	case 6:
		return tStr
	case 7:
		return g.pickType([]*mtype{tF64, tF64, tF32})
	}
	return g.pickType(tInts)
}

// anyType is a type for a variable, a field or a parameter.
func (g *mgen) anyType() *mtype {
	if g.small {
		if len(g.structs) > 0 && g.one(4) {
			return g.pickType(g.structs)
		}
		return g.scalar()
	}
	switch g.r.Intn(12) {
	case 0, 1:
		return listOf(g.pickType([]*mtype{tI64, tI64, tU8, tStr}))
	case 2:
		if len(g.structs) > 0 && g.one(2) {
			return listOf(g.pickType(g.structs))
		}
		valTy := tI64
		if len(g.enums) > 0 && g.one(3) {
			valTy = g.pickType(g.enums)
		}
		return mapOf(g.pickType([]*mtype{tI64, tStr}), valTy)
	case 3, 4, 5:
		if len(g.structs) > 0 {
			return g.pickType(g.structs)
		}
	case 6:
		if len(g.enums) > 0 {
			return g.pickType(g.enums)
		}
	case 7:
		if g.node != nil {
			return refOf(g.node)
		}
	}
	return g.scalar()
}

func (g *mgen) types() {
	for i := g.r.Intn(4); i > 0; i-- {
		t := &mtype{kind: "struct", name: g.fresh("S")}
		for n := 1 + g.r.Intn(3); n > 0; n-- {
			ft := g.anyType()
			if g.small {
				ft = g.scalar()
			}
			if ft.kind == "enum" { // it has no zero value in SPEC.md
				ft = tI64
			}
			t.fields = append(t.fields, mfield{g.fresh("f"), ft})
		}
		g.structs = append(g.structs, t)
		g.p.types = append(g.p.types, t)
	}
	if !g.small && g.one(2) {
		t := &mtype{kind: "enum", name: g.fresh("E")}
		for n := 2 + g.r.Intn(2); n > 0; n-- {
			v := mfield{name: g.fresh("V")}
			if g.one(2) {
				v.t = g.anyType()
			}
			t.fields = append(t.fields, v)
		}
		g.enums = append(g.enums, t)
		g.p.types = append(g.p.types, t)
	}
	if !g.small && !g.one(3) {
		t := g.scalar()
		if g.one(3) {
			t = g.anyType()
		}
		g.enums = append(g.enums, sumOf(t, g.pickType([]*mtype{nil, nil, tStr, tI64})))
	}
	if !g.small && len(g.enums) > 0 && g.one(3) {
		t := &mtype{kind: "struct", name: g.fresh("S")}
		t.fields = []mfield{{g.fresh("f"), tI64}, {g.fresh("f"), g.pickType(g.enums)}}
		g.structs = append(g.structs, t)
		g.p.types = append(g.p.types, t)
	}
	if !g.small && g.one(3) {
		t := &mtype{kind: "struct", name: g.fresh("N")}
		t.fields = []mfield{{g.fresh("f"), tI64}, {g.fresh("f"), refOf(t)}, {g.fresh("f"), g.pickType([]*mtype{listOf(tI64), tBool, tI64})}}
		g.node = t
		g.p.types = append(g.p.types, t)
	}
}

// constants are numbers, strings and sums of earlier constants.
func (g *mgen) constants() {
	for n := g.r.Intn(3); n > 0; n-- {
		c := &mconst{name: g.fresh("K"), t: g.pickType([]*mtype{tI64, tI64, tU8, tI32, tStr, tF64, tBool})}
		if c.e = g.value(c.t); c.t == tI64 && len(g.p.consts) > 0 && g.one(2) {
			if d := g.p.consts[0]; d.t == tI64 && d.e.op == "lit" {
				c.e = bin([]string{"+", "-"}[g.r.Intn(2)], tI64, g.constant(d), lit(tI64, int64(g.r.Intn(9))))
				if !d.e.v.(*big.Int).IsInt64() || d.e.v.(*big.Int).BitLen() > 60 {
					c.e = lit(tI64, 4)
				}
			}
		}
		g.p.consts = append(g.p.consts, c)
	}
}

func (g *mgen) constant(c *mconst) *mexpr {
	return &mexpr{op: "const", t: c.t, s: c.name, a: []*mexpr{c.e}}
}

// Variables.

func (g *mgen) push() { g.vars = append(g.vars, nil) }
func (g *mgen) pop()  { g.vars = g.vars[:len(g.vars)-1] }
func (g *mgen) add(v mvar) {
	g.vars[len(g.vars)-1] = append(g.vars[len(g.vars)-1], v)
}

// visible lists the variables of the type, without those that an inner one hides.
func (g *mgen) visible(ok func(mvar) bool) (out []mvar) {
	seen := map[string]bool{}
	for i := len(g.vars) - 1; i >= 0; i-- {
		for j := len(g.vars[i]) - 1; j >= 0; j-- {
			v := g.vars[i][j]
			if !seen[v.name] && !g.ban[v.name] && ok(v) {
				out = append(out, v)
			}
			seen[v.name] = true
		}
	}
	return out
}

func (g *mgen) pick(ok func(mvar) bool) (mvar, bool) {
	vs := g.visible(ok)
	if len(vs) == 0 {
		return mvar{}, false
	}
	return vs[g.r.Intn(len(vs))], true
}

// path is a random place of type t inside a variable: x, x.f, x[i], x.f[i], r.f.
func (g *mgen) path(t *mtype, set bool) *mexpr {
	var all []*mexpr
	var walk func(e *mexpr, left int)
	walk = func(e *mexpr, left int) {
		if e.t.name == t.name {
			all = append(all, e)
		}
		if left == 0 {
			return
		}
		st := e.t
		if st.kind == "ref" {
			st = st.elem
		}
		switch {
		case st.kind == "struct":
			for i, f := range st.fields {
				walk(&mexpr{op: "field", t: f.t, s: f.name, n: []int{i}, a: []*mexpr{e}}, left-1)
			}
		case st.kind == "slice" && e.op != "index":
			walk(&mexpr{op: "index", t: st.elem, a: []*mexpr{e, nil}}, left-1)
		}
	}
	for _, v := range g.visible(func(v mvar) bool { return (!set || v.set) && v.t.kind != "func" }) {
		walk(ref(v), 2)
	}
	if len(all) == 0 {
		return nil
	}
	if near := all[:0:0]; g.hot != "" && !g.one(3) {
		for _, e := range all {
			if root(e) == g.hot {
				near = append(near, e)
			}
		}
		if len(near) > 0 {
			all = near
		}
	}
	e := all[g.r.Intn(len(all))]
	// Fill in the indices, each after the variable is chosen.
	var fill func(e *mexpr)
	fill = func(e *mexpr) {
		for _, a := range e.a {
			if a != nil {
				fill(a)
			}
		}
		if e.op == "index" {
			e.a[1] = g.index(e.a[0])
		}
	}
	fill(e)
	return e
}

// index is mostly inside base.
func (g *mgen) index(base *mexpr) *mexpr {
	switch g.r.Intn(8) {
	case 0:
		return g.expr(tI64, 1)
	case 1:
		return bin("-", tI64, builtin("len", tI64, base), lit(tI64, 1))
	case 2, 3:
		if v, ok := g.pick(func(v mvar) bool { return v.t == tI64 }); ok {
			return ref(v)
		}
	}
	return lit(tI64, int64(g.r.Intn(3)))
}

func root(e *mexpr) string {
	for e.op == "field" || e.op == "index" {
		e = e.a[0]
	}
	return e.s
}

// Expressions.

func (g *mgen) number(t *mtype) *mexpr {
	if g.one(25) {
		v := t.max()
		if g.one(2) {
			v = t.min()
		}
		return &mexpr{op: "lit", t: t, v: v}
	}
	n := int64([]int{0, 1, 1, 2, 2, 3, 5, 7, 10, 100}[g.r.Intn(10)])
	if t.signed && g.one(5) {
		n = -n
	}
	return lit(t, n)
}

func (g *mgen) value(t *mtype) *mexpr {
	for _, c := range g.p.consts {
		if c.t == t && g.one(4) {
			return g.constant(c)
		}
	}
	switch t.kind {
	case "int":
		return g.number(t)
	case "bool":
		return &mexpr{op: "lit", t: t, v: g.one(2)}
	case "str":
		return &mexpr{op: "lit", t: t, v: []string{"", "a", "ab", "b", "xyz", "\n", "é"}[g.r.Intn(7)]}
	case "float":
		return &mexpr{op: "lit", t: t, v: []float64{0, 1, 0.5, 2.5, 1.25, 100, 0.1}[g.r.Intn(7)]}
	case "slice":
		if g.one(2) {
			return g.listLit(t, g.r.Intn(4))
		}
		n := int64(g.r.Intn(4))
		if !t.elem.hasZero() {
			n = 0
		}
		return &mexpr{op: "make", t: t, a: []*mexpr{lit(tI64, n)}}
	case "map":
		return &mexpr{op: "makemap", t: t}
	case "enum":
		k := g.r.Intn(len(t.fields))
		e := &mexpr{op: "variant", t: t, n: []int{k}}
		if ft := t.fields[k].t; ft != nil {
			e.a = []*mexpr{g.expr(ft, 1)}
		}
		return e
	case "struct":
		return g.literal(t, 1)
	case "ref":
		if g.one(4) {
			return &mexpr{op: "nil", t: t}
		}
		return &mexpr{op: "new", t: t, a: []*mexpr{g.literal(t.elem, 0)}}
	case "func":
		if t == tLent {
			return g.lent()
		}
		if fn := g.anyFn(func(f *mfunc) bool {
			return f.recv == nil && !f.generic && len(f.ps) == 1 && f.ps[0].t == tI64 && !f.ps[0].mut && len(f.res) == 1 && f.res[0] == tI64 && len(f.requires) == 0
		}); fn != nil && g.one(2) {
			return &mexpr{op: "name", t: t, s: fn.name, fn: fn}
		}
		return g.closure()
	case "iface":
		b := g.pickType(g.boxes)
		return &mexpr{op: "box", t: t, a: []*mexpr{g.expr(b, 1)}}
	}
	panic("value of " + t.name)
}

func (g *mgen) listLit(t *mtype, n int) *mexpr {
	e := &mexpr{op: "list", t: t}
	for ; n > 0; n-- {
		e.a = append(e.a, g.expr(t.elem, 0))
	}
	return e
}

// ofLiteral is an element or a field of a literal, taken where the literal stands.
func (g *mgen) ofLiteral(t *mtype) *mexpr {
	if g.one(2) {
		n := 1 + g.r.Intn(3)
		at := lit(tI64, int64(g.r.Intn(n)))
		if e := g.live(tI64, 0); e != nil && g.one(6) {
			at = e
		}
		return &mexpr{op: "index", t: t, a: []*mexpr{g.listLit(listOf(t), n), at}}
	}
	for _, i := range g.r.Perm(len(g.p.types)) {
		st := g.p.types[i]
		if st.kind != "struct" {
			continue
		}
		for _, k := range g.r.Perm(len(st.fields)) {
			if st.fields[k].t == t {
				return &mexpr{op: "field", t: t, s: st.fields[k].name, n: []int{k}, a: []*mexpr{g.literal(st, 0)}}
			}
		}
	}
	return nil
}

func (g *mgen) literal(t *mtype, depth int) *mexpr {
	e := &mexpr{op: "struct", t: t}
	order := g.r.Perm(len(t.fields))
	if g.one(4) {
		e.op = "tuple"
		for i := range order {
			order[i] = i
		}
	}
	for _, k := range order {
		ft := t.fields[k].t
		if e.op == "struct" && ft.hasZero() && g.one(5) {
			continue // the zero value
		}
		e.n = append(e.n, k)
		if ft.kind == "ref" && ft.elem == t {
			if v, ok := g.pick(func(v mvar) bool { return v.t.name == ft.name }); ok && g.one(2) {
				e.a = append(e.a, ref(v))
			} else {
				e.a = append(e.a, &mexpr{op: "nil", t: ft})
			}
			continue
		}
		e.a = append(e.a, g.expr(ft, depth))
	}
	return e
}

// expr is a random expression of type t.
func (g *mgen) expr(t *mtype, depth int) *mexpr {
	if t == tLent && g.inLent {
		return g.closure()
	}
	if t.kind == "func" {
		return g.value(t)
	}
	if depth > 0 && g.one(5) {
		if e := g.call(t, depth-1); e != nil {
			return e
		}
	}
	if depth > 0 && g.one(2) {
		if e := g.deeper(t, depth-1); e != nil {
			return e
		}
	}
	if !g.one(4) {
		if e := g.path(t, false); e != nil {
			return e
		}
	}
	return g.value(t)
}

// same says that two expressions look alike: x - x is zero, and the prover knows it.
func same(a, b *mexpr) bool {
	p := &mprinter{}
	return p.expr(a, 0) == p.expr(b, 0)
}

func isConst(e *mexpr) bool {
	if e.op == "var" || e.op == "call" || e.op == "method" || e.op == "apply" || e.op == "callnow" || e.op == "index" || e.op == "field" {
		return false
	}
	if e.op == "builtin" && e.s == "len" {
		return false
	}
	for _, a := range e.a {
		if !isConst(a) {
			return false
		}
	}
	return true
}

// live is an expression of type t that names a variable, so that nothing is worked out at compile time.
func (g *mgen) live(t *mtype, depth int) *mexpr {
	for i := 0; i < 6; i++ {
		if e := g.expr(t, depth); !isConst(e) {
			return e
		}
	}
	return nil
}

// sumOf is Option[t], or Result[t, bad].
func sumOf(t, bad *mtype) *mtype {
	s := &mtype{kind: "enum", name: "Option[" + t.name + "]", fields: []mfield{{"Some", t}, {name: "None"}}}
	if bad != nil {
		s = &mtype{kind: "enum", name: "Result[" + t.name + ", " + bad.name + "]", fields: []mfield{{"Ok", t}, {"Err", bad}}}
	}
	return s
}

func isSum(t *mtype) bool {
	return t.kind == "enum" && (t.fields[0].name == "Some" || t.fields[0].name == "Ok")
}

// maybe is a function that gives x back in a sum type, or None or an error.
func (g *mgen) maybe(sum *mtype) *mfunc {
	if f := g.maybes[sum.name]; f != nil {
		return f
	}
	x, ok := mparam{name: g.fresh("q"), t: sum.fields[0].t}, mparam{name: g.fresh("q"), t: tBool}
	bad := &mexpr{op: "variant", t: sum, n: []int{1}}
	if t := sum.fields[1].t; t != nil {
		bad.a = []*mexpr{plainValue(t)}
	}
	good := &mexpr{op: "variant", t: sum, n: []int{0}, a: []*mexpr{{op: "var", t: x.t, s: x.name}}}
	f := &mfunc{name: g.fresh("t"), ps: []mparam{x, ok}, res: []*mtype{sum}, body: []*mstmt{
		{op: "if", e: []*mexpr{{op: "var", t: tBool, s: ok.name}}, b: [][]*mstmt{{{op: "return", e: []*mexpr{good}}}}},
		{op: "return", e: []*mexpr{bad}}}}
	g.maybes[sum.name] = f
	g.p.fns = append(g.p.fns, f)
	return f
}

// allowOnly takes `?` and `??` out of the places where SPEC §4.5 refuses them.
func (p *mprog) allowOnly() {
	var expr func(e **mexpr, no bool)
	var stmts func(b []*mstmt, no bool)
	expr = func(e **mexpr, no bool) {
		x := *e
		if x == nil {
			return
		}
		if no && x.op == "try" {
			*e = x.a[0].a[0]
			expr(e, no)
			return
		}
		if no && x.op == "bin" && x.s == "??" {
			*e = x.a[1]
			expr(e, no)
			return
		}
		for i := range x.a {
			expr(&x.a[i], no || x.op == "bin" && i == 1 && (x.s == "&&" || x.s == "||" || x.s == "==>"))
		}
		stmts(x.body, false)
	}
	stmts = func(b []*mstmt, no bool) {
		for _, s := range b {
			for i := range s.e {
				expr(&s.e[i], no || s.op == "for" || s.op == "with" || (s.op == "range" || s.op == "switch") && i > 0)
			}
			for _, in := range s.b {
				stmts(in, no || s.op == "defer")
			}
		}
	}
	for _, f := range p.fns {
		stmts(f.body, false)
		for _, cs := range [][]*mexpr{f.requires, f.ensures} {
			for i := range cs {
				expr(&cs[i], true)
			}
		}
	}
}

// tries puts `?` behind some parts of a statement, where SPEC §4.5 allows it.
func (g *mgen) tries(s *mstmt) {
	if len(g.fn.res) != 1 || !isSum(g.fn.res[0]) || g.one(2) {
		return
	}
	var places []**mexpr
	ban := map[string]bool{}
	for k := range g.ban {
		ban[k] = true
	}
	var look func(e **mexpr, take bool)
	look = func(e **mexpr, take bool) {
		x := *e
		if x == nil || x.t == nil && x.op != "builtin" && x.op != "call" {
			return
		}
		if x.mut {
			take = false
			ban[root(x)] = true
		}
		if take && x.t != nil && x.t.kind != "func" && x.t.kind != "iface" && x.t.kind != "enum" {
			places = append(places, e)
		}
		if x.op == "const" || x.op == "func" {
			return
		}
		for i := range x.a {
			if x.op == "bin" && i == 1 && (x.s == "&&" || x.s == "||" || x.s == "??") {
				continue
			}
			look(&x.a[i], !(i == 0 && (x.op == "method" || x.op == "slice" || x.op == "new" || x.op == "box" || x.op == "callnow" || (x.op == "field" || x.op == "index") && !take)))
		}
	}
	eachStmt([]*mstmt{s}, func(s *mstmt) {
		for _, e := range s.targets() {
			ban[root(e)] = true
		}
	})
	switch s.op {
	case "set":
		look(&s.e[0], false)
		if len(s.e) > 1 {
			look(&s.e[1], true)
		}
	case "var", "let", "do", "return", "multi":
		for i := range s.e {
			look(&s.e[i], s.op != "multi")
		}
	case "if", "switch", "range", "match":
		look(&s.e[0], s.op != "range")
	}
	if len(places) == 0 {
		return
	}
	at := places[g.r.Intn(len(places))]
	x := *at
	sum := sumOf(x.t, g.fn.res[0].fields[1].t)
	old := g.ban
	g.ban = ban
	defer func() { g.ban = old }()
	*at = &mexpr{op: "try", t: x.t, a: []*mexpr{{op: "call", t: sum, fn: g.maybe(sum), a: []*mexpr{x, g.cond(1)}}}}
}

func (g *mgen) deeper(t *mtype, depth int) *mexpr {
	if !g.small && !g.pure && t.kind != "ref" && t.kind != "iface" && g.one(14) {
		return bin("??", t, g.expr(sumOf(t, nil), depth), g.expr(t, 0))
	}
	if (t.kind == "int" || t.kind == "str" || t.kind == "bool" || t.kind == "float") && g.one(12) {
		return g.ofLiteral(t)
	}
	switch t.kind {
	case "int":
		x := g.live(t, depth)
		if g.small {
			if y := g.expr(t, depth); x != nil && !same(x, y) {
				return bin([]string{"+", "-", "*", "/", "%"}[g.r.Intn(5)], t, x, y)
			}
			return x
		}
		if t == tI64 && g.one(4) {
			return g.measure(depth)
		}
		if t == tI64 && g.one(5) {
			if e := g.clash(depth); e != nil {
				return e
			}
		}
		if g.one(6) {
			if from := g.pickType(append([]*mtype{tF64}, tInts...)); true {
				if y := g.live(from, depth); y != nil {
					return &mexpr{op: "cast", t: t, a: []*mexpr{y}}
				}
			}
		}
		if x == nil {
			return nil
		}
		if t == tI64 && g.one(8) { // a narrower operand needs no cast
			n := g.pickType([]*mtype{tU8, tI32})
			if y := g.live(n, depth); y != nil {
				return bin("+", t, x, &mexpr{op: "widen", t: t, a: []*mexpr{y}})
			}
		}
		op := []string{"+", "+", "+", "-", "-", "*", "/", "%", "&", "|", "^", "<<", ">>"}[g.r.Intn(13)]
		y := g.expr(t, depth)
		for i := 0; i < 3 && same(x, y); i++ {
			y = g.expr(t, depth)
		}
		switch op {
		case "&", "|", "^":
			if t == tI64 && g.one(3) {
				n := g.pickType(tInts)
				if v := g.live(n, depth); v != nil && n != tU64 {
					return &mexpr{op: "cast", t: t, a: []*mexpr{bin(op, n, v, g.expr(n, depth))}}
				}
			}
		case "/", "%":
			if g.one(2) {
				y = lit(t, int64(1+g.r.Intn(9)))
			}
		case "<<", ">>":
			if t != tI64 { // the count has a type of its own
				if y = lit(tI64, int64(g.r.Intn(9))); g.one(3) {
					y = g.expr(tI64, depth)
				}
				return bin(op, t, x, y)
			}
			if !g.one(3) {
				y = lit(t, int64(g.r.Intn(9)))
			}
		}
		if op == "-" && t.signed && g.one(5) {
			return &mexpr{op: "un", s: "-", t: t, a: []*mexpr{x}}
		}
		if g.one(6) && y.op != "lit" {
			x, y = y, x
		}
		if isConst(x) {
			x, y = y, x
		}
		return bin(op, t, x, y)
	case "bool":
		return g.cond(depth)
	case "float":
		if t == tF64 && g.one(5) {
			if y := g.live(g.pickType([]*mtype{tI64, tI32, tF32}), depth); y != nil {
				return &mexpr{op: "cast", t: t, a: []*mexpr{y}}
			}
		}
		if x := g.live(t, depth); x != nil {
			return bin([]string{"+", "-", "*", "/"}[g.r.Intn(4)], t, x, g.expr(t, depth))
		}
	case "str":
		switch g.r.Intn(6) {
		case 2:
			if x := g.live(listOf(tU8), 0); x != nil {
				return builtin("bytes_to_str", t, x)
			}
		case 0:
			return builtin("i64_to_str", t, g.expr(tI64, depth))
		case 1:
			if x := g.live(t, 0); x != nil {
				return builtin("str_slice", t, x, g.expr(tI64, 0), g.expr(tI64, 0))
			}
		}
		if x := g.live(t, depth); x != nil {
			return bin("+", t, x, g.expr(t, depth))
		}
	case "slice":
		if v, ok := g.pick(func(v mvar) bool { return v.t.name == t.name }); ok && g.one(2) {
			return &mexpr{op: "slice", t: t, a: []*mexpr{ref(v), g.expr(tI64, 0), g.expr(tI64, depth)}}
		}
		if x := g.live(t, 0); x != nil && g.one(3) {
			return builtin("append", t, x, g.expr(t.elem, 0))
		}
		if x := g.live(tStr, 0); x != nil && t.elem == tU8 && g.one(2) {
			return builtin("str_to_bytes", t, x)
		}
		if t.elem.kind == "str" || t.elem == tI64 {
			if m := g.path(mapOf(t.elem, tI64), false); m != nil {
				return builtin("map_keys", t, m)
			}
		}
	case "enum":
		for _, kt := range []*mtype{tI64, tStr} {
			if m := g.path(mapOf(kt, t), false); m != nil && g.one(2) {
				return builtin("map_get", t, m, g.expr(kt, depth))
			}
		}
	}
	return nil
}

// clash reads a variable in one part of an expression and changes it in another (SPEC §3.5).
func (g *mgen) clash(depth int) *mexpr {
	if g.pure {
		return nil
	}
	v, ok := g.pick(func(v mvar) bool { return v.set && (v.t == tI64 || v.t.name == "[]i64") })
	if !ok {
		return nil
	}
	fn := g.anyFn(func(f *mfunc) bool {
		return f.recv == nil && len(f.ps) == 1 && f.ps[0].mut && f.ps[0].t.name == v.t.name && len(f.res) == 1 && f.res[0] == tI64
	})
	if fn == nil {
		return nil
	}
	read := ref(v)
	if v.t != tI64 {
		if read = builtin("len", tI64, ref(v)); g.one(2) {
			read = &mexpr{op: "index", t: tI64, a: []*mexpr{ref(v), lit(tI64, 0)}}
		}
	}
	if g.one(4) {
		read = g.expr(tI64, depth)
	}
	write := &mexpr{op: "call", t: tI64, fn: fn, a: []*mexpr{asMut(ref(v))}}
	x, y := read, write
	if g.one(3) {
		x, y = y, x
	}
	if two := g.anyFn(func(f *mfunc) bool { return f.mixes && f.ps[0].t == tI64 }); two != nil && g.one(2) {
		return &mexpr{op: "call", t: tI64, fn: two, a: []*mexpr{x, y}}
	}
	if two := g.anyFn(func(f *mfunc) bool { return f.mixes && f.ps[0].t.name == v.t.name }); two != nil && !g.one(3) {
		return &mexpr{op: "call", t: tI64, fn: two, a: []*mexpr{ref(v), write}}
	}
	return builtin("wrap_sub", tI64, x, y)
}

// measure asks a container or a string for a number.
func (g *mgen) measure(depth int) *mexpr {
	switch g.r.Intn(8) {
	case 4:
		if s := g.live(tStr, 0); s != nil {
			return builtin("str_to_i64", tI64, s)
		}
	case 5:
		if s := g.live(tStr, 0); s != nil {
			return builtin("str_cmp", tI64, s, g.expr(tStr, depth))
		}
	case 0:
		if m := g.path(mapOf(tI64, tI64), false); m != nil {
			return builtin("map_get", tI64, m, g.expr(tI64, depth))
		}
	case 1:
		if m := g.path(mapOf(tStr, tI64), false); m != nil {
			return builtin("map_get", tI64, m, g.expr(tStr, depth))
		}
	case 2:
		if s := g.path(tStr, false); s != nil {
			return builtin("str_byte", tI64, s, g.index(s))
		}
	case 3:
		if s := g.path(tStr, false); s != nil {
			return builtin("str_find", tI64, s, g.expr(tStr, depth))
		}
	}
	for _, i := range g.r.Perm(4) {
		t := []*mtype{tStr, listOf(tI64), listOf(tU8), listOf(tStr)}[i]
		if s := g.path(t, false); s != nil {
			return builtin("len", tI64, s)
		}
	}
	if x := g.live(tI64, depth); x != nil {
		y := g.expr(tI64, depth)
		if g.one(4) {
			if z := g.live(g.pickType([]*mtype{tU8, tI32}), depth); z != nil {
				y = &mexpr{op: "widen", t: tI64, a: []*mexpr{z}}
			}
		}
		return builtin([]string{"wrap_add", "wrap_mul", "wrap_sub"}[g.r.Intn(3)], tI64, x, y)
	}
	return nil
}

func (g *mgen) cond(depth int) *mexpr {
	switch g.r.Intn(9) {
	case 0, 1:
		if depth > 0 {
			return bin([]string{"&&", "||", "==>"}[g.r.Intn(3)], tBool, g.cond(depth-1), g.cond(depth-1))
		}
	case 2:
		return &mexpr{op: "un", s: "!", t: tBool, a: []*mexpr{g.cond(depth)}}
	case 3:
		if e := g.path(tBool, false); e != nil {
			return e
		}
	case 4:
		if g.node != nil {
			if e := g.path(refOf(g.node), false); e != nil {
				if o := g.path(refOf(g.node), false); o != nil && g.one(2) {
					return bin([]string{"==", "!="}[g.r.Intn(2)], tBool, e, o)
				}
				return builtin("is_nil", tBool, e)
			}
		}
	case 5:
		if m := g.path(mapOf(tI64, tI64), false); m != nil {
			has := builtin("map_has", tBool, m, g.expr(tI64, depth))
			if g.one(2) {
				return has
			}
			return &mexpr{op: "un", s: "!", t: tBool, a: []*mexpr{has}}
		}
	}
	for i := 0; i < 8; i++ {
		t := g.pickType([]*mtype{tI64, tI64, tI64, tStr, tF64, tU8, g.pickType(tInts)})
		if g.small && t.kind != "int" {
			continue
		}
		if x := g.live(t, depth); x != nil {
			op := []string{"<", "<=", ">", ">=", "==", "!="}[g.r.Intn(6)]
			if t == tStr {
				op = []string{"==", "!="}[g.r.Intn(2)]
			}
			if t == tF64 && g.one(3) {
				if y := g.live(g.pickType([]*mtype{tI64, tU64, tI32}), depth); y != nil {
					if g.one(2) {
						x, y = y, x
					}
					return bin(op, tBool, x, y)
				}
			}
			return bin(op, tBool, x, g.expr(t, depth))
		}
	}
	return &mexpr{op: "lit", t: tBool, v: g.one(2)}
}

// args makes arguments for fn; nothing else in the call names the variable of a `mut` one.
func (g *mgen) args(fn *mfunc, depth int) (out []*mexpr, ok bool) {
	ban := map[string]bool{}
	for k := range g.ban {
		ban[k] = true
	}
	old := g.ban
	g.ban = ban
	defer func() { g.ban = old }()
	out = make([]*mexpr, len(fn.ps))
	for i, p := range fn.ps {
		if !p.mut {
			continue
		}
		if g.pure {
			return nil, false
		}
		e := g.path(p.t, true)
		if e == nil || p.t.kind == "ref" && e.op != "var" {
			return nil, false
		}
		ban[root(e)] = true
		for _, v := range g.named(e) {
			ban[v] = true
		}
		out[i] = asMut(e)
	}
	for i, p := range fn.ps {
		if !p.mut {
			out[i] = g.expr(p.t, depth)
		}
	}
	return out, true
}

// named lists every variable below e.
func (g *mgen) named(e *mexpr) (out []string) {
	if e.op == "var" || e.op == "apply" {
		out = append(out, e.s)
	}
	for _, a := range e.a {
		out = append(out, g.named(a)...)
	}
	return out
}

func (g *mgen) call(t *mtype, depth int) *mexpr {
	if g.nest > 2 {
		return nil
	}
	g.nest++
	defer func() { g.nest-- }()
	if t == tI64 && g.one(4) {
		if v, ok := g.pick(func(v mvar) bool { return v.t.kind == "func" }); ok {
			return &mexpr{op: "apply", t: tI64, s: v.name, a: []*mexpr{g.expr(tI64, depth)}}
		}
	}
	if t == tI64 && !g.gno && !g.small && !g.pure && g.one(12) {
		return g.callNow(depth)
	}
	for _, i := range g.r.Perm(len(g.p.fns)) {
		fn := g.p.fns[i]
		if fn.generic && t.kind != "func" && t.kind != "iface" {
			use := *fn
			use.ps, use.res = append([]mparam(nil), fn.ps...), []*mtype{t}
			for k, p := range fn.ps {
				switch p.t.name {
				case "T":
					use.ps[k].t = t
				case "[]T":
					use.ps[k].t = listOf(t)
				}
			}
			if a, ok := g.args(&use, depth); ok {
				return &mexpr{op: "call", t: t, fn: fn, a: a}
			}
			continue
		}
		if len(fn.res) != 1 || fn.res[0].name != t.name {
			continue
		}
		if fn.recv != nil {
			if fn.recv.mut && g.pure {
				continue
			}
			v, ok := g.pick(func(v mvar) bool {
				through := v.t.kind == "ref" && fn.recv.t.kind == "struct" && v.t.elem.name == fn.recv.t.name
				return (through || v.t.name == fn.recv.t.name) && (v.set || !fn.recv.mut)
			})
			if !ok {
				continue
			}
			was := g.ban
			g.ban = map[string]bool{v.name: true}
			for k := range was {
				g.ban[k] = true
			}
			a, ok := g.args(fn, depth)
			g.ban = was
			if ok {
				return &mexpr{op: "method", t: t, s: fn.name, fn: fn, a: append([]*mexpr{ref(v)}, a...)}
			}
			continue
		}
		if a, ok := g.args(fn, depth); ok {
			return &mexpr{op: "call", t: t, fn: fn, a: a}
		}
	}
	return nil
}

// callNow is a closure that is called where it stands. It reads any variable: none can change before it is done.
func (g *mgen) callNow(depth int) *mexpr {
	arg := g.expr(tI64, depth)
	seen := g.visible(func(v mvar) bool { return v.t.kind != "func" && v.t.kind != "ref" && v.t.kind != "iface" })
	for i := range seen {
		seen[i].set, seen[i].loop = false, false
	}
	e := g.closureOver(seen, !g.one(2))
	for _, v := range seen {
		if v.t == tI64 && g.one(2) {
			last := e.body[len(e.body)-1]
			last.e[0] = builtin("wrap_add", tI64, last.e[0], ref(v))
			break
		}
	}
	call := &mexpr{op: "callnow", t: tI64, a: []*mexpr{e}}
	if e.s != "" {
		call.a = append(call.a, arg)
	}
	return call
}

// closure reads outer names that nothing changes.
func (g *mgen) closure() *mexpr {
	return g.closureOver(g.visible(func(v mvar) bool {
		return !v.set && !v.loop && v.t.kind != "func" && v.t.kind != "ref" && v.t.kind != "iface"
	}), true)
}

func (g *mgen) closureOver(fixed []mvar, param bool) *mexpr {
	was, loops, depth, fn := g.vars, g.loops, g.depth, g.fn
	defer func() { g.vars, g.loops, g.depth, g.fn = was, loops, depth, fn }()
	g.vars, g.loops, g.depth = [][]mvar{fixed}, 0, 2
	g.fn = &mfunc{res: []*mtype{tI64}}
	e := &mexpr{op: "func", t: tFunc}
	g.push()
	if param {
		e.s = g.fresh("x")
		g.add(mvar{name: e.s, t: tI64})
	}
	e.body = g.stmts(g.r.Intn(2))
	e.body = append(e.body, &mstmt{op: "return", e: []*mexpr{g.expr(tI64, 2)}})
	return e
}

// lent is a closure for a `scoped func` parameter: it may change outer variables.
func (g *mgen) lent() *mexpr {
	was, loops, depth, fn := g.vars, g.loops, g.depth, g.fn
	g.inLent = true
	defer func() { g.vars, g.loops, g.depth, g.fn, g.inLent = was, loops, depth, fn, false }()
	seen := g.visible(func(v mvar) bool {
		return !v.loop && v.t.kind != "func" && v.t.kind != "ref" && v.t.kind != "iface"
	})
	g.vars, g.loops, g.depth = [][]mvar{seen}, 0, 3
	g.fn = &mfunc{res: []*mtype{tI64}}
	e := &mexpr{op: "func", t: tLent, s: g.fresh("x")}
	g.push()
	g.add(mvar{name: e.s, t: tI64})
	e.body = g.stmts(1 + g.r.Intn(2))
	if g.one(2) {
		if s := g.effect(); s != nil {
			e.body = append(e.body, s)
		}
	}
	e.body = append(e.body, &mstmt{op: "return", e: []*mexpr{g.expr(tI64, 1)}})
	return e
}

// shared adds helpers with a type parameter, and one that borrows a closure.
func (g *mgen) shared() {
	v := func(p mparam) *mexpr { return &mexpr{op: "var", t: p.t, s: p.name} }
	ret := func(e *mexpr) *mstmt { return &mstmt{op: "return", e: []*mexpr{e}} }
	if !g.gno && !g.one(3) { // they change a variable in the middle of an expression
		x := mparam{name: g.fresh("q"), t: tI64, mut: true}
		g.p.fns = append(g.p.fns, &mfunc{name: g.fresh("g"), ps: []mparam{x}, res: []*mtype{tI64},
			body: []*mstmt{{op: "set", s: "=", e: []*mexpr{v(x), builtin("wrap_add", tI64, v(x), lit(tI64, 1))}}, ret(v(x))}})
	}
	if !g.one(3) {
		x, y := mparam{name: g.fresh("q"), t: tI64}, mparam{name: g.fresh("q"), t: tI64}
		g.p.fns = append(g.p.fns, &mfunc{name: g.fresh("g"), mixes: true, ps: []mparam{x, y}, res: []*mtype{tI64},
			body: []*mstmt{ret(builtin("wrap_sub", tI64, builtin("wrap_mul", tI64, v(x), lit(tI64, 7)), v(y)))}})
		xs := mparam{name: g.fresh("q"), t: listOf(tI64)}
		y = mparam{name: g.fresh("q"), t: tI64}
		size := builtin("wrap_mul", tI64, builtin("len", tI64, v(xs)), lit(tI64, 7))
		first := &mexpr{op: "index", t: tI64, a: []*mexpr{v(xs), lit(tI64, 0)}}
		g.p.fns = append(g.p.fns, &mfunc{name: g.fresh("g"), mixes: true, ps: []mparam{xs, y}, res: []*mtype{tI64},
			body: []*mstmt{ret(builtin("wrap_sub", tI64, builtin("wrap_add", tI64, first, size), v(y)))}})
	}
	if !g.one(3) {
		xs := mparam{name: g.fresh("q"), t: listOf(tI64), mut: true}
		n := builtin("len", tI64, v(xs))
		g.p.fns = append(g.p.fns, &mfunc{name: g.fresh("g"), ps: []mparam{xs}, res: []*mtype{tI64},
			body: []*mstmt{{op: "do", e: []*mexpr{builtin("push", nil, asMut(v(xs)), n)}}, {op: "set", s: "++", e: []*mexpr{{op: "index", t: tI64, a: []*mexpr{v(xs), lit(tI64, 0)}}}}, ret(n)}})
	}
	if g.one(3) {
		c, x, y := mparam{name: g.fresh("q"), t: tBool}, mparam{name: g.fresh("q"), t: tAny}, mparam{name: g.fresh("q"), t: tAny}
		g.p.fns = append(g.p.fns, &mfunc{name: g.fresh("g"), generic: true, ps: []mparam{c, x, y}, res: []*mtype{tAny},
			body: []*mstmt{{op: "if", e: []*mexpr{v(c)}, b: [][]*mstmt{{ret(v(x))}}}, ret(v(y))}})
	}
	if g.one(3) {
		xs, x := mparam{name: g.fresh("q"), t: listOf(tAny), mut: true}, mparam{name: g.fresh("q"), t: tAny}
		at := bin("/", tI64, builtin("len", tI64, v(xs)), lit(tI64, 2))
		g.p.fns = append(g.p.fns, &mfunc{name: g.fresh("g"), generic: true, ps: []mparam{xs, x}, res: []*mtype{tAny},
			body: []*mstmt{{op: "do", e: []*mexpr{builtin("push", nil, asMut(v(xs)), v(x))}}, ret(&mexpr{op: "index", t: tAny, a: []*mexpr{v(xs), at}})}})
	}
	if !g.gno && g.one(3) {
		q, n := mparam{name: g.fresh("q"), t: tLent}, mparam{name: g.fresh("q"), t: tI64}
		use := func(e *mexpr) *mexpr { return &mexpr{op: "apply", t: tI64, s: q.name, a: []*mexpr{e}} }
		c := mparam{name: g.fresh("c"), t: tI64}
		g.p.fns = append(g.p.fns, &mfunc{name: g.fresh("g"), ps: []mparam{q, n}, res: []*mtype{tI64},
			body: []*mstmt{{op: "let", s: c.name, e: []*mexpr{use(v(n))}}, ret(builtin("wrap_sub", tI64, use(v(c)), v(c)))}})
	}
}
