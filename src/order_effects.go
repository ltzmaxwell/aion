package main

import (
	"fmt"
	"strings"
)

// orderEffects makes left-to-right evaluation explicit. When one part of an
// expression changes what another part reads (`f(x, inc(mut x))`), the earlier
// parts move into temporaries declared just before the statement. Expressions
// without such a conflict stay as written. It runs on the whole program, after
// imports are merged and generics expanded, so every callee's signature is known.
func orderEffects(f *File) {
	o := &orderer{fns: map[string]*FnDecl{}, methods: map[string]bool{}, structs: map[string]*StructDecl{}, ifaces: map[string]*InterfaceDecl{}, taken: map[string]bool{}}
	for _, sd := range f.Structs {
		o.structs[sd.Name] = sd
	}
	for _, id := range f.Interfaces {
		o.ifaces[id.Name] = id
	}
	for _, nm := range typeNames(f) {
		o.taken[nm] = true
	}
	for _, fn := range f.Funcs {
		o.fns[fn.Name] = fn
		o.taken[fn.Name] = true
		if fn.Recv != nil {
			m := fn.Name[strings.LastIndexByte(fn.Name, '.')+1:]
			o.methods[m] = o.methods[m] || fn.Recv.Mode == ModeMut
		}
		r := &nameResolver{}
		r.push()
		for i := range fn.Params {
			r.declare(&fn.Params[i].Name)
		}
		r.stmts(fn.Body)
		for _, b := range r.all {
			o.taken[b.name] = true
		}
	}
	for _, fn := range f.Funcs {
		if fn.Ghost || fn.ExternABI != "" {
			continue
		}
		o.vars = map[string]*orderVar{}
		for _, p := range fn.Params {
			o.param(p)
		}
		fn.Body = o.block(fn.Body)
	}
}

type orderVar struct {
	mutable bool
	ghost   bool
	ty      *TypeRef // nil when unknown
}

type orderer struct {
	fns     map[string]*FnDecl // by full name; methods are `Type.m`
	methods map[string]bool    // short method name -> some version changes its receiver
	structs map[string]*StructDecl
	ifaces  map[string]*InterfaceDecl
	vars    map[string]*orderVar
	taken   map[string]bool
	tmps    int

	// Answers for the current statement; without them nesting costs exponential time.
	fx   map[Expr]orderFx
	need map[Expr]bool
}

// orderFx says what evaluating an expression reads and changes.
type orderFx struct {
	reads, writes map[string]bool
	readsHeap     bool // through a Ref
	writesHeap    bool
	writesAny     bool // may change any mutable local (closure call)
}

func (a *orderFx) add(b orderFx) {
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

func (a orderFx) changes() bool { return a.writesAny || a.writesHeap || len(a.writes) > 0 }

func newEffects() orderFx { return orderFx{reads: map[string]bool{}, writes: map[string]bool{}} }

func (o *orderer) disturbs(w, r orderFx) bool {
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
	o.vars[p.Name].ghost = p.Ghost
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
	case "Slice", "Array", "Map":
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
	if isSimdType(n) {
		return true
	}
	switch n {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool", "str":
		return true
	}
	return false
}

// guess returns e's type when the source makes it obvious, else nil.
func (o *orderer) fieldType(t TypeRef, field string) *TypeRef {
	nm := t.Name
	if nm == "Ref" {
		nm = t.DType
	}
	if sd := o.structs[nm]; sd != nil {
		for i := range sd.Fields {
			if sd.Fields[i].Name == field {
				return &sd.Fields[i].Type
			}
		}
	}
	return nil
}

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
		if fn := o.fns[x.Name]; fn != nil && fn.Recv == nil {
			t := &TypeRef{Name: "Func"}
			for _, p := range fn.Params {
				t.FnParams = append(t.FnParams, p.Type)
			}
			return t
		}
	case *FieldExpr:
		if t := o.guess(x.X); t != nil {
			return o.fieldType(*t, x.Field)
		}
	case *IndexExpr:
		t := o.guess(x.BaseExpr)
		if v := o.vars[x.Base]; x.BaseExpr == nil && v != nil {
			t = v.ty
		}
		if t == nil || len(x.Rest) > 0 {
			return nil
		}
		if t.Name == "str" {
			return &TypeRef{Name: "i64"}
		}
		if t.Name == "Slice" {
			el := sliceElemRef(*t)
			return &el
		}
		if t.Name == "Array" {
			if len(t.Inner) == 1 && t.Inner[0] != nil {
				el := *t.Inner[0]
				return &el
			}
			if _, ek, ok := arrayDTypeParts(t.DType); ok {
				el := parseContainerElemKey(ek, t.Span)
				return &el
			}
		}
	case *FnLitExpr:
		return &TypeRef{Name: "Func"}
	case *CallExpr:
		if fn, _ := o.callee(x); fn != nil && len(fn.RetTypes) == 0 {
			return &fn.RetType
		}
		if x.MakeType != nil {
			return x.MakeType
		}
	}
	return nil
}

// part is one operand, in source order. A fixed part never moves into a
// temporary. A place is a variable, or a field or element of one, whose index
// expressions are listed as parts of their own.
type part struct {
	expr  *Expr
	name  *string // a variable held by name
	fixed bool
	place bool
	lent  bool // for a `scoped func` parameter
	span  Span
}

func (o *orderer) parts(e Expr) []part {
	var ps []part
	add := func(x *Expr) {
		if *x != nil {
			ps = append(ps, part{expr: x, fixed: o.constant(*x), span: (*x).ExprSpan()})
		}
	}
	base := func(nm *string, sp Span, fixed bool) {
		if o.vars[head(*nm)] != nil {
			ps = append(ps, part{name: nm, fixed: fixed || !o.mutable(head(*nm)), span: sp})
		}
	}
	place := func(x *Expr) { ps = append(ps, part{expr: x, fixed: true, place: true, span: (*x).ExprSpan()}) }
	// indexes adds the index expressions inside a place, outermost variable first.
	var indexes func(e Expr)
	indexes = func(e Expr) {
		switch pl := e.(type) {
		case *FieldExpr:
			indexes(pl.X)
		case *IndexExpr:
			if pl.BaseExpr != nil {
				indexes(pl.BaseExpr)
			}
			add(&pl.Index)
			for k := range pl.Rest {
				add(&pl.Rest[k])
			}
		}
	}
	switch x := e.(type) {
	case *BinaryExpr:
		first, second := x.InOrder()
		add(first)
		add(second)
	case *UnaryExpr:
		add(&x.X)
	case *TryExpr:
		add(&x.X)
	case *CoalesceExpr:
		add(&x.Left)
		// Right is lazy (only evaluated when Left is None); do not eagerly reorder across Left.
	case *FieldExpr:
		add(&x.X)
	case *IndexExpr:
		// An indexed variable is a place: it is read after its index is known.
		inPlace := x.BaseExpr != nil && rootIdent(x.BaseExpr) != nil
		if inPlace {
			indexes(x.BaseExpr)
		} else if x.BaseExpr != nil {
			add(&x.BaseExpr)
		}
		add(&x.Index)
		for i := range x.Rest {
			add(&x.Rest[i])
		}
		if inPlace {
			place(&x.BaseExpr)
		} else if x.BaseExpr == nil {
			base(&x.Base, x.Span, true)
		}
	case *SliceExpr:
		add(&x.Lo)
		add(&x.Hi)
		base(&x.Base, x.Span, true)
	case *StructLitExpr:
		for i := range x.Fields {
			add(&x.Fields[i].Value)
		}
	case *CallExpr:
		fn, skip := o.callee(x)
		if fn != nil && fn.Ghost {
			return nil // erased, so it has no order
		}
		// A `mut` place is located after all values are known, so its address
		// cannot go stale; its index expressions still run in source order.
		mutRecv := o.mutReceiver(x)
		if strings.IndexByte(x.Callee, '.') > 0 && !mutRecv {
			base(&x.Callee, x.Span, false)
		}
		isPlace := func(i int) bool {
			return o.argMode(x, i) != ModeValue && rootIdent(x.Args[i].Expr) != nil
		}
		isGhost := func(i int) bool { return fn != nil && i+skip < len(fn.Params) && fn.Params[i+skip].Ghost }
		for i := range x.Args {
			if isGhost(i) {
				continue
			}
			if isPlace(i) {
				indexes(x.Args[i].Expr)
			} else if add(&x.Args[i].Expr); o.lentParam(x, i) {
				ps[len(ps)-1].lent = true
			}
		}
		if mutRecv {
			base(&x.Callee, x.Span, true)
		}
		for i := range x.Args {
			if !isGhost(i) && isPlace(i) {
				place(&x.Args[i].Expr)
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
	if isPureLiteral(e) {
		return true
	}
	switch x := e.(type) {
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

// callee returns the declaration x calls and how many leading parameters are
// its receiver, or nil for a builtin, a closure or an unknown method.
func (o *orderer) callee(x *CallExpr) (*FnDecl, int) {
	h := head(x.Callee)
	v := o.vars[h]
	if v == nil {
		return o.fns[x.Callee], 0
	}
	if h == x.Callee || v.ty == nil {
		return nil, 0
	}
	m := x.Callee[len(h):]
	names := []string{v.ty.Name + m}
	if v.ty.Name == "Ref" {
		names = []string{"Ref_" + v.ty.DType + m, v.ty.DType + m}
	}
	for _, nm := range names {
		if fn := o.fns[nm]; fn != nil && fn.Recv != nil {
			return fn, 1
		}
	}
	return nil, 0
}

// lentParam reports whether argument i goes to a `scoped func` parameter. If the receiver's
// type is not known here, every method of that name must have one there.
func (o *orderer) lentParam(x *CallExpr, i int) bool {
	lent := func(fn *FnDecl, i int) bool { return i < len(fn.Params) && fn.Params[i].Type.Scoped }
	if fn, skip := o.callee(x); fn != nil {
		return lent(fn, i+skip)
	}
	h := head(x.Callee)
	v := o.vars[h]
	if v == nil {
		return false
	}
	member := strings.TrimPrefix(strings.TrimPrefix(x.Callee, h), ".")
	if v.ty != nil {
		if m := o.ifaces[v.ty.Name].Method(member); m != nil {
			return i < len(m.Params) && m.Params[i].Type.Scoped
		}
		if v.ty.Name == "Func" && member == "" {
			return i < len(v.ty.FnParams) && v.ty.FnParams[i].Scoped
		}
		if ft := o.fieldType(*v.ty, member); ft != nil {
			return i < len(ft.FnParams) && ft.FnParams[i].Scoped
		}
	}
	if member == "" {
		return false
	}
	return methodsLend(o.fns, x.Callee, i)
}

// methodsLend reports whether every method that callee could name has a `scoped func` parameter i.
func methodsLend(fns map[string]*FnDecl, callee string, i int) (found bool) {
	short := callee[strings.LastIndexByte(callee, '.'):]
	for nm, fn := range fns {
		if fn.Recv == nil || !strings.HasSuffix(nm, short) {
			continue
		}
		if i+1 >= len(fn.Params) || !fn.Params[i+1].Type.Scoped {
			return false
		}
		found = true
	}
	return found
}

// argMode is ModeMut or ModeSink for a place the call may change or consume,
// else ModeValue. Across packages `mut` may be left out at the call.
func (o *orderer) argMode(x *CallExpr, i int) PassMode {
	if m := x.Args[i].Mode; m == ModeMut || m == ModeSink {
		return m
	}
	if fn, skip := o.callee(x); fn != nil {
		if i+skip < len(fn.Params) && (fn.Params[i+skip].Mode == ModeMut || fn.Params[i+skip].Mode == ModeSink) {
			return fn.Params[i+skip].Mode
		}
		return ModeValue
	}
	if i == 0 && o.vars[x.Callee] == nil && mutatesFirstArg(x.Callee) {
		return ModeMut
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
	if fn, _ := o.callee(x); fn != nil {
		return fn.Recv.Mode == ModeMut
	}
	mut, known := o.methods[x.Callee[strings.LastIndexByte(x.Callee, '.')+1:]]
	return mut || !known
}

func (o *orderer) effects(e Expr) orderFx {
	if e == nil {
		return newEffects()
	}
	if ef, ok := o.fx[e]; ok {
		return ef
	}
	ef := o.findEffects(e)
	o.fx[e] = ef
	return ef
}

func (o *orderer) findEffects(e Expr) orderFx {
	ef := newEffects()
	switch x := e.(type) {
	case *IdentExpr:
		if o.vars[x.Name] != nil {
			ef.reads[x.Name] = true
		}
		return ef
	case *FnLitExpr:
		// A variable the closure only reads is copied when the literal runs.
		for nm := range o.copied(x) {
			ef.reads[nm] = true
		}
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

func (o *orderer) partEffects(p part) orderFx {
	if p.name == nil && !p.place {
		return o.effects(*p.expr)
	}
	ef := newEffects()
	if p.name != nil {
		ef.reads[head(*p.name)] = true
		return ef
	}
	if id := rootIdent(*p.expr); id != nil && o.vars[id.Name] != nil {
		ef.reads[id.Name] = true
	}
	for e := *p.expr; e != nil; {
		switch pl := e.(type) {
		case *FieldExpr:
			ef.readsHeap = ef.readsHeap || o.mayRef(o.guess(pl.X))
			e = pl.X
		case *IndexExpr:
			e = pl.BaseExpr
		default:
			e = nil
		}
	}
	return ef
}

func (o *orderer) callEffects(x *CallExpr, ef *orderFx) {
	fn, _ := o.callee(x)
	if fn != nil && fn.Ghost {
		return
	}
	h := head(x.Callee)
	local := o.vars[h]
	if local != nil && fn == nil {
		// A closure, an interface method, or a method of an unknown type.
		if h == x.Callee || local.ty == nil || local.ty.Name == "Func" {
			ef.writesAny = true
		}
		if h == x.Callee || o.mayRef(local.ty) {
			ef.readsHeap, ef.writesHeap = true, true
		}
	}
	shared := local != nil && o.mayRef(local.ty)
	if local != nil && o.mutReceiver(x) {
		ef.writes[h] = true
	}
	user := fn != nil || local != nil
	for i := range x.Args {
		a := x.Args[i].Expr
		if o.argMode(x, i) == ModeMut {
			if id := rootIdent(a); id != nil && o.vars[id.Name] != nil {
				ef.writes[id.Name] = true
			}
		}
		t := o.guess(a)
		if t != nil && t.Name == "Func" || t == nil && user {
			ef.writesAny = true
		}
		shared = shared || o.mayRef(t)
	}
	if shared {
		ef.readsHeap = true
		pure := fn != nil && fn.Attr == "pure"
		queue := strings.HasPrefix(x.Callee, "chan_") || strings.HasPrefix(x.Callee, "mutex_")
		ef.writesHeap = ef.writesHeap || (user || queue) && !pure
	}
}

// copied returns the outer variables a closure literal reads but never changes.
// The others are captured by reference and are read only when it runs.
func (o *orderer) copied(lit *FnLitExpr) map[string]bool {
	reads, writes := map[string]bool{}, map[string]bool{}
	r := &nameResolver{}
	note := func(m map[string]bool) func(string) {
		return func(nm string) {
			if o.vars[nm] != nil {
				m[nm] = true
			}
		}
	}
	read := note(reads)
	r.visit = func(p *string) { read(head(*p)) }
	r.assign = note(writes)
	r.call = func(x *CallExpr, inner func(string) bool) {
		if h := head(x.Callee); !inner(h) && o.mutReceiver(x) {
			writes[h] = true
		}
		for i := range x.Args {
			if id := rootIdent(x.Args[i].Expr); id != nil && !inner(id.Name) && o.argMode(x, i) == ModeMut {
				writes[id.Name] = true
			}
		}
	}
	r.push()
	for i := range lit.Params {
		nm := lit.Params[i].Name
		r.declare(&nm)
	}
	r.stmts(lit.Body)
	for nm := range writes {
		delete(reads, nm)
	}
	return reads
}

func isShortCircuit(op string) bool { return op == "&&" || op == "||" || op == "==>" }

// split returns how many leading parts must move into temporaries, and whether
// any part needs lifting itself.
func (o *orderer) split(ps []part) (int, bool) {
	n, inner := 0, false
	effs := make([]orderFx, len(ps))
	for j, p := range ps {
		effs[j] = o.partEffects(p)
		if p.expr != nil && !p.place && o.needs(*p.expr) {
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
	if v, ok := o.need[e]; ok {
		return v
	}
	v := false
	if b, ok := e.(*BinaryExpr); ok && isShortCircuit(b.Op) {
		v = o.needs(b.Left) || o.needs(b.Right)
	} else if o.effects(e).changes() {
		n, inner := o.split(o.parts(e))
		v = n > 0 || inner
	}
	o.need[e] = v
	return v
}

func (o *orderer) temp(init Expr, mut bool, sp Span, out *[]Stmt) string {
	nm := ""
	for nm == "" || o.taken[nm] {
		o.tmps++
		nm = fmt.Sprintf("tmp%s%d", shadowMark, 1000+o.tmps)
	}
	internalNames.Store(nm, "tmp")
	o.bind(nm, mut, o.guess(init))
	*out = append(*out, &VarDeclStmt{Mutable: mut, OrderTemp: true, Name: nm, Init: init, Span: sp, NameSpan: sp})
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
		if p.expr != nil && !p.place {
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
		if lit, ok := (*p.expr).(*FnLitExpr); ok && p.lent {
			lit.Scoped = true // it still cannot outlive the call, so it may use a `with` name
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
	fresh := func() { o.fx, o.need = map[Expr]orderFx{}, map[Expr]bool{} }
	fresh()
	one := func(e *Expr) {
		o.lits(*e)
		fresh()
		*e = o.lift(*e, out)
	}
	// dest, when set, is the variable stored into after all parts have run.
	many := func(dest *string, es ...*Expr) {
		var ps []part
		for _, e := range es {
			if *e != nil {
				o.lits(*e)
				fresh()
				ps = append(ps, part{expr: e, fixed: o.constant(*e), span: (*e).ExprSpan()})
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
			o.bind(s.Name, s.Mutable, s.Type)
			o.vars[s.Name].ghost = true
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
		if v := o.vars[s.Name]; v != nil && v.ghost {
			break
		}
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
		fresh()
		var pre []Stmt
		if o.needs(s.Cond) {
			// The condition becomes `if !cond { break }` at the top of the body.
			cond := o.lift(s.Cond, &pre)
			sp := s.Cond.ExprSpan()
			pre = append(pre, &IfStmt{Cond: &UnaryExpr{Op: "!", X: cond, Span: sp}, Then: []Stmt{&BreakStmt{Span: sp}}, Span: sp})
			s.Cond = &BoolLitExpr{Val: true, Span: sp}
		}
		s.Body = append(pre, o.block(s.Body)...)
	case *RegionStmt:
		s.Body = o.block(s.Body)
	case *WithStmt:
		one(&s.Target)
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
		if chain := o.switchChain(s, out); chain != nil {
			o.stmt(chain, out)
			return
		}
		one(&s.Expr)
		for i := range s.Cases {
			o.lits(s.Cases[i].Values...)
			s.Cases[i].Body = o.block(s.Cases[i].Body)
		}
	case *DeferStmt:
		// The whole statement runs at return, so its temporaries do too.
		var body []Stmt
		o.stmt(s.Stmt, &body)
		s.Stmt = body[0]
		if len(body) > 1 {
			s.Stmt = &IfStmt{Cond: &BoolLitExpr{Val: true, Span: s.Span}, Then: body, Span: s.Span}
		}
	}
	*out = append(*out, st)
}

// switchChain rewrites a switch whose case values change something into an
// equivalent `if` chain, so each value runs only when its turn comes. With a
// `break` in a case the chain only picks the case, and a switch runs its body.
// It returns nil when the switch can stay.
func (o *orderer) switchChain(s *SwitchStmt, out *[]Stmt) Stmt {
	changes, breaks := false, false
	for _, c := range s.Cases {
		breaks = breaks || hasBreak(c.Body)
		for _, v := range c.Values {
			changes = changes || o.effects(v).changes()
		}
	}
	if !changes {
		return nil
	}
	var tag Expr
	if s.Expr != nil {
		o.lits(s.Expr)
		if isFloatLit(s.Expr) {
			tag = s.Expr
		} else {
			tag = o.lift(s.Expr, out)
			tag = &IdentExpr{Name: o.temp(tag, false, s.Span, out), Span: s.Span}
		}
	}
	pick := ""
	if breaks {
		pick = o.temp(&UnaryExpr{Op: "-", X: &IntLitExpr{Val: 1, Span: s.Span}, Span: s.Span}, true, s.Span, out)
	}
	var first *IfStmt
	var last *IfStmt
	var rest []Stmt
	for i, c := range s.Cases {
		if c.Default {
			if !breaks {
				rest = c.Body
			}
			continue
		}
		var cond Expr
		for _, v := range c.Values {
			if tag != nil {
				left := tag
				if id, ok := tag.(*IdentExpr); ok {
					cp := *id
					left = &cp
				}
				v = &BinaryExpr{Op: "==", Left: left, Right: v, Span: v.ExprSpan()}
			}
			if cond != nil {
				v = &BinaryExpr{Op: "||", Left: cond, Right: v, Span: v.ExprSpan()}
			}
			cond = v
		}
		next := &IfStmt{Cond: cond, Then: c.Body, Span: c.Span}
		if breaks {
			next.Then = []Stmt{&AssignStmt{Name: pick, Value: &IntLitExpr{Val: int64(i), Span: c.Span}, Span: c.Span}}
			s.Cases[i].Values = []Expr{&IntLitExpr{Val: int64(i), Span: c.Span}}
		}
		if last == nil {
			first = next
		} else {
			last.Else = []Stmt{next}
		}
		last = next
	}
	last.Else = rest
	if breaks {
		o.stmt(first, out)
		s.Expr = &IdentExpr{Name: pick, Span: s.Span}
		return s
	}
	return first
}
