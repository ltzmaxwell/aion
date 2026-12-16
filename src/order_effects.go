package main

import (
	"fmt"
	"strings"
)

// orderEffects makes left-to-right evaluation explicit. When one part of an
// expression changes what another part reads (`f(x, inc(mut x))`), the earlier
// parts move into temporaries declared just before the statement. Expressions
// without such a conflict stay as written. It runs after uniqueLocalNames.
func orderEffects(f *File) {
	o := &orderer{fns: map[string]*FnDecl{}, methods: map[string]bool{}, imports: map[string]bool{}, structs: map[string]*StructDecl{}}
	for _, imp := range f.Imports {
		o.imports[imp.Name] = true
	}
	for _, sd := range f.Structs {
		o.structs[sd.Name] = sd
	}
	for _, fn := range f.Funcs {
		if fn.Recv == nil {
			o.fns[fn.Name] = fn
			continue
		}
		m := fn.Name[strings.LastIndexByte(fn.Name, '.')+1:]
		o.methods[m] = o.methods[m] || fn.Recv.Mode == ModeMut
	}
	for _, fn := range f.Funcs {
		if fn.Ghost || fn.ExternABI != "" {
			continue
		}
		o.vars = map[string]*orderVar{}
		o.tmps = 0
		if fn.Recv != nil {
			o.param(*fn.Recv)
		}
		for _, p := range fn.Params {
			o.param(p)
		}
		fn.Body = o.block(fn.Body)
	}
}

type orderVar struct {
	mutable bool
	ty      *TypeRef // nil when unknown
}

type orderer struct {
	fns     map[string]*FnDecl
	methods map[string]bool // own method name -> some version has a mut receiver
	imports map[string]bool
	structs map[string]*StructDecl
	vars    map[string]*orderVar
	tmps    int
}

// effects says what evaluating an expression reads and changes.
type effects struct {
	reads, writes map[string]bool
	readsHeap     bool // through a Ref
	writesHeap    bool
	writesAny     bool // may change any mutable local (closure call)
}

func (a *effects) add(b effects) {
	for k := range b.reads {
		a.reads[k] = true
	}
	for k := range b.writes {
		a.writes[k] = true
	}
	a.readsHeap = a.readsHeap || b.readsHeap
	a.writesHeap = a.writesHeap || b.writesHeap
	a.writesAny = a.writesAny || b.writesAny
}

func newEffects() effects { return effects{reads: map[string]bool{}, writes: map[string]bool{}} }

func (o *orderer) disturbs(w, r effects) bool {
	if w.writesHeap && (r.readsHeap || r.writesHeap) {
		return true
	}
	for k := range w.writes {
		if r.reads[k] || r.writes[k] {
			return true
		}
	}
	if w.writesAny {
		if r.writesAny {
			return true
		}
		for _, m := range []map[string]bool{r.reads, r.writes} {
			for k := range m {
				if o.mutable(k) {
					return true
				}
			}
		}
	}
	return false
}

func (o *orderer) mutable(nm string) bool { v := o.vars[nm]; return v != nil && v.mutable }

func (o *orderer) param(p Param) {
	ty := p.Type
	o.bind(p.Name, p.Mode == ModeMut, &ty)
}

// bind merges with an earlier variable of the same name in a sibling block.
func (o *orderer) bind(nm string, mut bool, ty *TypeRef) {
	if old := o.vars[nm]; old != nil {
		mut = mut || old.mutable
		if ty == nil || old.ty == nil || ty.Name != old.ty.Name || ty.DType != old.ty.DType {
			ty = nil
		}
	}
	o.vars[nm] = &orderVar{mutable: mut, ty: ty}
}

// mayRef reports whether a value of type t may lead to shared heap data.
func (o *orderer) mayRef(t *TypeRef) bool { return o.mayRefSeen(t, map[string]bool{}) }

func (o *orderer) mayRefSeen(t *TypeRef, seen map[string]bool) bool {
	if t == nil {
		return true
	}
	if isOrderScalar(t.Name) {
		return false
	}
	switch t.Name {
	case "Slice", "Map":
		if len(t.Inner) == 0 {
			return !isOrderScalar(t.DType)
		}
		for _, in := range t.Inner {
			if o.mayRefSeen(in, seen) {
				return true
			}
		}
		return false
	}
	sd := o.structs[t.Name]
	if sd == nil || len(sd.TypeParams) > 0 {
		return true
	}
	if seen[t.Name] {
		return false
	}
	seen[t.Name] = true
	for i := range sd.Fields {
		if o.mayRefSeen(&sd.Fields[i].Type, seen) {
			return true
		}
	}
	return false
}

func isOrderScalar(n string) bool {
	switch n {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool", "str":
		return true
	}
	return false
}

// guess returns e's type when the source makes it obvious, else nil.
func (o *orderer) guess(e Expr) *TypeRef {
	switch x := e.(type) {
	case *IntLitExpr:
		return &TypeRef{Name: "i64"}
	case *FloatLitExpr:
		return &TypeRef{Name: "f64"}
	case *StrLitExpr:
		return &TypeRef{Name: "str"}
	case *BoolLitExpr:
		return &TypeRef{Name: "bool"}
	case *UnaryExpr:
		return o.guess(x.X)
	case *BinaryExpr:
		return &TypeRef{Name: "i64"} // operators never yield a Ref
	case *StructLitExpr:
		return &TypeRef{Name: x.TypeName}
	case *IdentExpr:
		if v := o.vars[x.Name]; v != nil {
			return v.ty
		}
	case *FieldExpr:
		t := o.guess(x.X)
		if t == nil {
			return nil
		}
		nm := t.Name
		if nm == "Ref" {
			nm = t.DType
		}
		if sd := o.structs[nm]; sd != nil {
			for i := range sd.Fields {
				if sd.Fields[i].Name == x.Field {
					return &sd.Fields[i].Type
				}
			}
		}
	case *IndexExpr:
		if v := o.vars[x.Base]; x.BaseExpr == nil && v != nil && !o.mayRef(v.ty) {
			return &TypeRef{Name: "i64"}
		}
	case *CallExpr:
		if fn := o.fns[x.Callee]; fn != nil && len(fn.RetTypes) == 0 && o.vars[x.Callee] == nil {
			return &fn.RetType
		}
		if x.MakeType != nil {
			return x.MakeType
		}
	}
	return nil
}

// part is one operand, in source order. A fixed part is a place or a constant
// and never moves into a temporary.
type part struct {
	expr  *Expr
	name  *string // a base or receiver held by name
	fixed bool
	span  Span
}

func (o *orderer) parts(e Expr) []part {
	var ps []part
	add := func(x *Expr, fixed bool) {
		if *x != nil {
			ps = append(ps, part{expr: x, fixed: fixed || o.constant(*x), span: (*x).exprSpan()})
		}
	}
	base := func(nm *string, sp Span, fixed bool) {
		if o.vars[head(*nm)] != nil {
			ps = append(ps, part{name: nm, fixed: fixed || !o.mutable(head(*nm)), span: sp})
		}
	}
	// indexes adds the index expressions inside a place, not the place itself.
	indexes := func(e Expr) {
		for e != nil {
			switch pl := e.(type) {
			case *FieldExpr:
				e = pl.X
			case *IndexExpr:
				add(&pl.Index, false)
				for k := range pl.Rest {
					add(&pl.Rest[k], false)
				}
				e = pl.BaseExpr
			default:
				e = nil
			}
		}
	}
	switch x := e.(type) {
	case *BinaryExpr:
		add(&x.Left, false)
		add(&x.Right, false)
	case *UnaryExpr:
		add(&x.X, false)
	case *FieldExpr:
		add(&x.X, false)
	case *IndexExpr:
		// An indexed variable is a place: it is read after its index is known.
		place := x.BaseExpr != nil && rootIdent(x.BaseExpr) != nil
		if place {
			indexes(x.BaseExpr)
		} else if x.BaseExpr != nil {
			add(&x.BaseExpr, false)
		}
		add(&x.Index, false)
		for i := range x.Rest {
			add(&x.Rest[i], false)
		}
		if place {
			add(&x.BaseExpr, true)
		} else if x.BaseExpr == nil {
			base(&x.Base, x.Span, true)
		}
	case *SliceExpr:
		add(&x.Lo, false)
		add(&x.Hi, false)
		base(&x.Base, x.Span, true)
	case *StructLitExpr:
		for i := range x.Fields {
			add(&x.Fields[i].Value, false)
		}
	case *CallExpr:
		// A `mut` place is located after all values are known, so its address
		// cannot go stale; its index expressions still run in source order.
		mutRecv := o.mutReceiver(x)
		if strings.IndexByte(x.Callee, '.') > 0 && !mutRecv {
			base(&x.Callee, x.Span, false)
		}
		for i := range x.Args {
			a := &x.Args[i].Expr
			if o.argMode(x, i) == ModeValue {
				add(a, false)
				continue
			}
			indexes(*a)
		}
		if mutRecv {
			base(&x.Callee, x.Span, true)
		}
		for i := range x.Args {
			if o.argMode(x, i) != ModeValue {
				add(&x.Args[i].Expr, true)
			}
		}
	}
	return ps
}

func head(nm string) string {
	if i := strings.IndexByte(nm, '.'); i >= 0 {
		return nm[:i]
	}
	return nm
}

func (o *orderer) constant(e Expr) bool {
	switch x := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *StrLitExpr, *BoolLitExpr, *NilLitExpr, *FnLitExpr:
		return true
	case *IdentExpr:
		return !o.mutable(x.Name)
	case *UnaryExpr:
		return o.constant(x.X)
	case *FieldExpr:
		id, ok := x.X.(*IdentExpr)
		return ok && o.vars[id.Name] == nil // enum variant or package member
	}
	return false
}

// argMode is ModeMut or ModeSink for a place the call may change or consume,
// else ModeValue. Across packages `mut` may be left out at the call.
func (o *orderer) argMode(x *CallExpr, i int) PassMode {
	a := x.Args[i]
	if a.Mode == ModeMut || a.Mode == ModeSink {
		return a.Mode
	}
	if fn := o.fns[x.Callee]; fn != nil && o.vars[x.Callee] == nil {
		if i < len(fn.Params) && (fn.Params[i].Mode == ModeMut || fn.Params[i].Mode == ModeSink) {
			return fn.Params[i].Mode
		}
		return ModeValue
	}
	if i == 0 && mutatesFirstArg(x.Callee) {
		return ModeMut
	}
	if h := head(x.Callee); h != x.Callee && o.vars[h] == nil && o.imports[h] {
		if id := rootIdent(a.Expr); id != nil && o.mutable(id.Name) {
			return ModeMut
		}
	}
	return ModeValue
}

func mutatesFirstArg(callee string) bool {
	switch callee {
	case "push", "pop", "map_set", "map_delete", "map_del", "map_remove":
		return true
	}
	return false
}

// mutReceiver reports whether `v.m(...)` may change v.
func (o *orderer) mutReceiver(x *CallExpr) bool {
	h := head(x.Callee)
	if h == x.Callee || !o.mutable(h) {
		return false
	}
	mut, known := o.methods[x.Callee[strings.LastIndexByte(x.Callee, '.')+1:]]
	return mut || !known
}

func (o *orderer) effects(e Expr) effects {
	ef := newEffects()
	if e == nil {
		return ef
	}
	switch x := e.(type) {
	case *IdentExpr:
		if o.vars[x.Name] != nil {
			ef.reads[x.Name] = true
		}
		return ef
	case *FnLitExpr:
		walkIdents(x, func(nm string) {
			if o.vars[nm] != nil {
				ef.reads[nm] = true
			}
		})
		return ef
	}
	for _, p := range o.parts(e) {
		ef.add(o.partEffects(p))
	}
	switch x := e.(type) {
	case *FieldExpr:
		ef.readsHeap = ef.readsHeap || !o.constant(x) && o.mayRef(o.guess(x.X))
	case *IndexExpr:
		if x.BaseExpr != nil {
			ef.readsHeap = ef.readsHeap || o.mayRef(o.guess(x.BaseExpr))
		}
	case *CallExpr:
		o.callEffects(x, &ef)
	}
	return ef
}

func (o *orderer) partEffects(p part) effects {
	if p.name == nil {
		return o.effects(*p.expr)
	}
	ef := newEffects()
	ef.reads[head(*p.name)] = true
	return ef
}

func (o *orderer) callEffects(x *CallExpr, ef *effects) {
	h := head(x.Callee)
	local := o.vars[h]
	fn := o.fns[x.Callee]
	pure := local == nil && fn != nil && fn.Attr == "pure"
	if local != nil && h == x.Callee {
		ef.writesAny, ef.readsHeap, ef.writesHeap = true, true, true
		return
	}
	shared := local != nil && o.mayRef(local.ty)
	if local != nil && o.mutReceiver(x) {
		ef.writes[h] = true
	}
	for i := range x.Args {
		a := x.Args[i].Expr
		if o.argMode(x, i) == ModeMut {
			if id := rootIdent(a); id != nil && o.vars[id.Name] != nil {
				ef.writes[id.Name] = true
			}
		}
		t := o.guess(a)
		if _, lit := a.(*FnLitExpr); lit || t != nil && t.Name == "Func" {
			ef.writesAny = true
		}
		shared = shared || o.mayRef(t)
	}
	if shared {
		ef.readsHeap = true
		userCode := fn != nil || local != nil || o.imports[h]
		ef.writesHeap = ef.writesHeap || userCode && !pure
	}
}

// walkIdents visits every variable name used inside a closure literal.
func walkIdents(lit *FnLitExpr, visit func(string)) {
	r := &nameResolver{own: map[string]bool{}, imports: map[string]bool{}, count: map[string]int{}, visit: visit}
	r.push()
	r.stmts(lit.Body)
	r.pop()
}

func isShortCircuit(op string) bool { return op == "&&" || op == "||" || op == "==>" }

// split returns how many leading parts must move into temporaries, and whether
// any part needs lifting itself. It visits each child once: callers must not
// ask needs() about the children again, or nesting costs exponential time.
func (o *orderer) split(ps []part) (int, bool) {
	n, inner := 0, false
	effs := make([]effects, len(ps))
	for j, p := range ps {
		effs[j] = o.partEffects(p)
		if p.expr != nil && o.needs(*p.expr) {
			n, inner = j, true
		}
		for i := j - 1; i >= n; i-- {
			if o.disturbs(effs[j], effs[i]) || o.disturbs(effs[i], effs[j]) {
				n = i + 1
				break
			}
		}
	}
	return n, inner
}

// needs reports whether e cannot be evaluated in place in source order.
func (o *orderer) needs(e Expr) bool {
	if e == nil {
		return false
	}
	if b, ok := e.(*BinaryExpr); ok && isShortCircuit(b.Op) {
		return o.needs(b.Left) || o.needs(b.Right)
	}
	n, inner := o.split(o.parts(e))
	return n > 0 || inner
}

func (o *orderer) temp(init Expr, mut bool, sp Span, out *[]Stmt) string {
	o.tmps++
	nm := fmt.Sprintf("tmp%s%d", shadowMark, 1000+o.tmps)
	o.bind(nm, mut, o.guess(init))
	*out = append(*out, &VarDeclStmt{Mutable: mut, Name: nm, Init: init, Span: sp, NameSpan: sp})
	return nm
}

// lift rewrites e so it is safe in place, adding what must run first to out.
func (o *orderer) lift(e Expr, out *[]Stmt) Expr {
	if !o.needs(e) {
		return e
	}
	if b, ok := e.(*BinaryExpr); ok && isShortCircuit(b.Op) {
		b.Left = o.lift(b.Left, out)
		if !o.needs(b.Right) {
			return b
		}
		first := b.Left
		if b.Op == "==>" {
			first = &UnaryExpr{Op: "!", X: first, Span: b.Span}
		}
		nm := o.temp(first, true, b.Span, out)
		var body []Stmt
		right := o.lift(b.Right, &body)
		body = append(body, &AssignStmt{Name: nm, Value: right, Span: b.Span})
		var cond Expr = &IdentExpr{Name: nm, Span: b.Span}
		if b.Op != "&&" {
			cond = &UnaryExpr{Op: "!", X: cond, Span: b.Span}
		}
		*out = append(*out, &IfStmt{Cond: cond, Then: body, Span: b.Span})
		return &IdentExpr{Name: nm, Span: b.Span}
	}
	o.liftParts(o.parts(e), out)
	return e
}

func (o *orderer) liftParts(ps []part, out *[]Stmt) {
	n, _ := o.split(ps)
	for i, p := range ps {
		if p.expr != nil {
			*p.expr = o.lift(*p.expr, out)
		}
		if i >= n || p.fixed {
			continue
		}
		if p.name != nil {
			h := head(*p.name)
			nm := o.temp(&IdentExpr{Name: h, Span: p.span}, false, p.span, out)
			*p.name = nm + strings.TrimPrefix(*p.name, h)
			continue
		}
		*p.expr = &IdentExpr{Name: o.temp(*p.expr, false, p.span, out), Span: p.span}
	}
}

func (o *orderer) block(body []Stmt) []Stmt {
	var out []Stmt
	for _, s := range body {
		o.stmt(s, &out)
	}
	return out
}

// lits orders the bodies of closures written inside e.
func (o *orderer) lits(es ...Expr) {
	for _, e := range es {
		if e == nil {
			continue
		}
		if x, ok := e.(*FnLitExpr); ok {
			for _, p := range x.Params {
				o.param(p)
			}
			x.Body = o.block(x.Body)
			continue
		}
		for _, p := range o.parts(e) {
			if p.expr != nil {
				o.lits(*p.expr)
			}
		}
	}
}

func (o *orderer) stmt(st Stmt, out *[]Stmt) {
	one := func(e *Expr) {
		o.lits(*e)
		*e = o.lift(*e, out)
	}
	// dest, when set, is the variable stored into after all parts have run.
	many := func(dest *string, es ...*Expr) {
		var ps []part
		for _, e := range es {
			if *e != nil {
				o.lits(*e)
				ps = append(ps, part{expr: e, fixed: o.constant(*e), span: (*e).exprSpan()})
			}
		}
		if dest != nil {
			ps = append(ps, part{name: dest, fixed: true})
		}
		o.liftParts(ps, out)
	}
	switch s := st.(type) {
	case *VarDeclStmt:
		if s.Ghost {
			break
		}
		one(&s.Init)
		ty := s.Type
		if ty == nil {
			ty = o.guess(s.Init)
		}
		o.bind(s.Name, s.Mutable, ty)
	case *MultiVarDeclStmt:
		one(&s.Init)
		for _, nm := range s.Names {
			o.bind(nm, s.Mutable, nil)
		}
	case *AssignStmt:
		one(&s.Value)
	case *MultiAssignStmt:
		one(&s.Init)
	case *IndexAssignStmt:
		es := []*Expr{&s.Index}
		for i := range s.Rest {
			es = append(es, &s.Rest[i])
		}
		many(&s.Base, append(es, &s.Value)...)
	case *FieldAssignStmt:
		many(&s.Base, &s.Value)
	case *ReturnStmt:
		if len(s.Values) > 0 {
			var es []*Expr
			for i := range s.Values {
				es = append(es, &s.Values[i])
			}
			many(nil, es...)
		} else {
			one(&s.Value)
		}
	case *ExprStmt:
		one(&s.Expr)
	case *IfStmt:
		one(&s.Cond)
		s.Then = o.block(s.Then)
		s.Else = o.block(s.Else)
	case *WhileStmt:
		o.lits(s.Cond)
		var pre []Stmt
		if o.needs(s.Cond) {
			// The condition becomes `if !cond { break }` at the top of the body.
			cond := o.lift(s.Cond, &pre)
			sp := s.Cond.exprSpan()
			pre = append(pre, &IfStmt{Cond: &UnaryExpr{Op: "!", X: cond, Span: sp}, Then: []Stmt{&BreakStmt{Span: sp}}, Span: sp})
			s.Cond = &BoolLitExpr{Val: true, Span: sp}
		}
		s.Body = append(pre, o.block(s.Body)...)
	case *RegionStmt:
		s.Body = o.block(s.Body)
	case *WithStmt:
		o.bind(s.Name, s.IsMut, nil)
		s.Body = o.block(s.Body)
	case *MatchStmt:
		one(&s.Expr)
		for i := range s.Arms {
			if s.Arms[i].Binding != "" {
				o.bind(s.Arms[i].Binding, false, nil)
			}
			s.Arms[i].Body = o.block(s.Arms[i].Body)
		}
	case *SwitchStmt:
		one(&s.Expr)
		for i := range s.Cases {
			o.lits(s.Cases[i].Values...)
			s.Cases[i].Body = o.block(s.Cases[i].Body)
		}
	case *DeferStmt:
		var pre []Stmt
		o.stmt(s.Stmt, &pre)
		*out = append(*out, pre[:len(pre)-1]...)
		s.Stmt = pre[len(pre)-1]
	}
	*out = append(*out, st)
}
