package main

import (
	"fmt"
	"strings"
)

// Evaluation order. Aion evaluates operands strictly left to right; C does not order call
// arguments, initialisers or most operators, and hoisted temporaries always run before inline text.
// pinOrdered therefore moves an operand into a retained temporary when a later one could change
// it, or could run visibly before it. Operands that cannot affect each other stay inline.

// cfx is what evaluating an expression may read and change.
type cfx struct {
	rd, wr             map[string]bool // this function's own locals
	rdShared, wrShared bool            // memory others can reach: Ref fields, `mut` parameters, captured variables
	io                 bool            // output, files, time, threads, locks
	trap               bool
}

func mergeNames(dst *map[string]bool, src map[string]bool) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = map[string]bool{}
	}
	for n := range src {
		(*dst)[n] = true
	}
}

func (a *cfx) add(b cfx) {
	mergeNames(&a.rd, b.rd)
	mergeNames(&a.wr, b.wr)
	a.rdShared = a.rdShared || b.rdShared
	a.wrShared = a.wrShared || b.wrShared
	a.io = a.io || b.io
	a.trap = a.trap || b.trap
}

func (a *cfx) addOpaque() { a.rdShared, a.wrShared, a.io, a.trap = true, true, true, true }

func namesMeet(a, b map[string]bool) bool {
	for n := range a {
		if b[n] {
			return true
		}
	}
	return false
}

// conflicts reports whether a, written first, must also finish before b starts.
// Two operands that can only trap are left unordered: either way the program stops.
func (a cfx) conflicts(b cfx) bool {
	return namesMeet(a.rd, b.wr) || namesMeet(a.wr, b.rd) || namesMeet(a.wr, b.wr) ||
		(a.rdShared && b.wrShared) || (a.wrShared && (b.rdShared || b.wrShared)) ||
		(a.io && (b.io || b.trap)) || (a.trap && b.io)
}

type builtinKind int

const (
	builtinOpaque  builtinKind = iota // I/O, locks, threads, or unknown
	builtinPure                       // only reads its arguments; may trap
	builtinMutates                    // pure apart from changing its first argument
)

func builtinEffect(callee string) builtinKind {
	if isSimdStoreBuiltin(callee) {
		return builtinMutates
	}
	if isSimdBuiltin(callee) {
		return builtinPure
	}
	switch callee {
	case "push", "map_set", "map_del", "idmap_put":
		return builtinMutates
	case "new", "is_nil", "str_cmp", "rsqrt", "sqrt", "exp", "log", "cos", "sin", "pow",
		"f32", "f64", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64",
		"f32_to_bits", "f32_from_bits", "f64_to_bits", "f64_from_bits", "f64_to_str", "str_to_f64",
		"f64_is_nan", "f64_is_inf", "f64_nan", "f64_inf", "args_len", "args_get",
		"str_eq", "str_concat", "str_slice", "str_find", "str_byte", "i64_to_str", "str_to_i64",
		"str_to_bytes", "bytes_to_str", "len", "sha256_hex", "ed25519_pubkey", "ed25519_sign", "ed25519_verify",
		"make_map_str_i64", "make_map_str_str", "map_get", "map_has", "map_keys", "append",
		sliceLit, arrayLit, zeroBuiltin, "idmap_new", "idmap_get", "idmap_len",
		"proof_assert", "unfold", "fold", "declassify", "old", "wrap_add", "wrap_sub", "wrap_mul", "assert":
		return builtinPure
	}
	for _, p := range []string{"make_slice_", "make_map:", "make_chan:", "make_mutex:"} {
		if strings.HasPrefix(callee, p) {
			return builtinPure
		}
	}
	return builtinOpaque
}

// visitExprs calls f for every expression in stmts, including closure bodies.
func visitExprs(stmts []Stmt, f func(Expr)) {
	var expr func(Expr)
	expr = func(e Expr) {
		if e == nil {
			return
		}
		f(e)
		switch ex := e.(type) {
		case *UnaryExpr:
			expr(ex.X)
		case *BinaryExpr:
			expr(ex.Left)
			expr(ex.Right)
		case *FieldExpr:
			expr(ex.X)
		case *IndexExpr:
			expr(ex.BaseExpr)
			expr(ex.Index)
			for _, r := range ex.Rest {
				expr(r)
			}
		case *SliceExpr:
			expr(ex.Lo)
			expr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				expr(fld.Value)
			}
		case *CallExpr:
			for _, a := range ex.Args {
				expr(a.Expr)
			}
		case *FnLitExpr:
			visitExprs(ex.Body, f)
		}
	}
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			expr(s.Init)
		case *MultiVarDeclStmt:
			expr(s.Init)
		case *MultiAssignStmt:
			expr(s.Init)
		case *AssignStmt:
			expr(s.Value)
		case *FieldAssignStmt:
			expr(s.Value)
		case *IndexAssignStmt:
			expr(s.Index)
			for _, r := range s.Rest {
				expr(r)
			}
			expr(s.Value)
		case *ReturnStmt:
			expr(s.Value)
			for _, v := range s.Values {
				expr(v)
			}
		case *ExprStmt:
			expr(s.Expr)
		case *IfStmt:
			expr(s.Cond)
			visitExprs(s.Then, f)
			visitExprs(s.Else, f)
		case *WhileStmt:
			expr(s.Cond)
			for _, inv := range s.Invariants {
				expr(inv.Expr)
			}
			visitExprs(s.Body, f)
		case *MatchStmt:
			expr(s.Expr)
			for _, arm := range s.Arms {
				visitExprs(arm.Body, f)
			}
		case *SwitchStmt:
			expr(s.Expr)
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					expr(v)
				}
				visitExprs(sc.Body, f)
			}
		case *RegionStmt:
			visitExprs(s.Body, f)
		case *WithStmt:
			expr(s.Target)
			visitExprs(s.Body, f)
		case *DeferStmt:
			visitExprs([]Stmt{s.Stmt}, f)
		}
	}
}

// refCapturedNames lists variables some closure in stmts can change behind the function's back.
func refCapturedNames(stmts []Stmt) map[string]bool {
	out := map[string]bool{}
	visitExprs(stmts, func(e Expr) {
		if fl, ok := e.(*FnLitExpr); ok {
			for _, ci := range fl.Captures {
				if ci.ByRef {
					out[ci.Name] = true
				}
			}
		}
	})
	return out
}

// scanFns finds, over the whole call graph, which functions do more than compute on their arguments.
func (g *cgen) scanFns() {
	g.ioFns, g.wrFns = map[string]bool{}, map[string]bool{}
	calls := map[string][]string{}
	for name, f := range g.funcs {
		if f.ExternABI != "" {
			g.ioFns[name], g.wrFns[name] = true, true
			continue
		}
		g.wrFns[name] = writesThroughPlace(f.Body)
		locals := runtimeDecls(f.Body)
		for _, p := range f.Params {
			locals[p.Name] = true
		}
		see := func(e Expr) {
			ce, ok := e.(*CallExpr)
			if !ok {
				return
			}
			for _, a := range ce.Args {
				if a.Mode == ModeMut {
					g.wrFns[name] = true
				}
			}
			if builtinEffect(ce.Callee) == builtinMutates && len(ce.Args) > 0 {
				if _, isIdent := ce.Args[0].Expr.(*IdentExpr); !isIdent {
					g.wrFns[name] = true
				}
			}
			recv, _, dotted := strings.Cut(ce.Callee, ".")
			if _, isFn := g.funcs[ce.Callee]; isFn && !locals[ce.Callee] {
				calls[name] = append(calls[name], ce.Callee)
			} else if _, isEnum := g.enums[recv]; dotted && isEnum {
				return
			} else if locals[ce.Callee] || dotted || builtinEffect(ce.Callee) == builtinOpaque {
				g.ioFns[name], g.wrFns[name] = true, true
			}
		}
		visitExprs(f.Body, see)
		for _, ct := range f.Contracts {
			visitExprs([]Stmt{&ExprStmt{Expr: ct.Expr}}, see)
		}
	}
	for changed := true; changed; {
		changed = false
		for name, cs := range calls {
			for _, c := range cs {
				if g.ioFns[c] && !g.ioFns[name] {
					g.ioFns[name], changed = true, true
				}
				if g.wrFns[c] && !g.wrFns[name] {
					g.wrFns[name], changed = true, true
				}
			}
		}
	}
}

// writesThroughPlace reports a field assignment or `with mut`, the two statements that can change a Ref's fields.
func writesThroughPlace(stmts []Stmt) bool {
	for _, st := range stmts {
		found := false
		switch s := st.(type) {
		case *FieldAssignStmt:
			return true
		case *WithStmt:
			found = s.IsMut || writesThroughPlace(s.Body)
		case *IfStmt:
			found = writesThroughPlace(s.Then) || writesThroughPlace(s.Else)
		case *WhileStmt:
			found = writesThroughPlace(s.Body)
		case *RegionStmt:
			found = writesThroughPlace(s.Body)
		case *DeferStmt:
			found = writesThroughPlace([]Stmt{s.Stmt})
		case *MatchStmt:
			for _, arm := range s.Arms {
				found = found || writesThroughPlace(arm.Body)
			}
		case *SwitchStmt:
			for _, sc := range s.Cases {
				found = found || writesThroughPlace(sc.Body)
			}
		}
		if found {
			return true
		}
	}
	return false
}

// tyIsShared reports whether a value of type ty can lead to memory its holder does not own alone.
func (g *cgen) tyIsShared(ty string, seen map[string]bool) bool {
	base, rest, _ := strings.Cut(ty, ":")
	switch base {
	case "ref", "weak", "fn", "iface", "chan", "mutex", "cap":
		return true
	case "slice":
		return g.tyIsShared(g.sliceElemValTy(ty), seen)
	case "map":
		_, vt := g.mapKeyValTy(ty)
		return g.tyIsShared(vt, seen)
	case "struct", "structptr", "enum":
		if seen[rest] {
			return false
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		seen[rest] = true
		if sd := g.structs[rest]; sd != nil {
			for _, f := range sd.Fields {
				if g.tyIsShared(g.valTy(f.Type), seen) {
					return true
				}
			}
		}
		if ed := g.enums[rest]; ed != nil {
			for _, v := range ed.Variants {
				if v.HasType && g.tyIsShared(g.valTy(v.Type), seen) {
					return true
				}
			}
		}
	}
	return false
}

// exprTy is the value type of a variable, field or element chain, or "" when it is not one.
func (g *cgen) exprTy(e Expr) string {
	switch ex := e.(type) {
	case *IdentExpr:
		ty, _ := g.lookupOpt(ex.Name)
		return ty
	case *FieldExpr:
		base, sn, _ := strings.Cut(g.exprTy(ex.X), ":")
		if base == "struct" || base == "structptr" || base == "ref" {
			return g.fieldValTy(sn, ex.Field)
		}
	case *IndexExpr:
		bt := ""
		if ex.BaseExpr != nil {
			bt = g.exprTy(ex.BaseExpr)
		} else {
			bt, _ = g.lookupOpt(ex.Base)
		}
		if strings.HasPrefix(bt, "slice:") {
			return g.sliceElemValTy(bt)
		}
	case *CallExpr:
		if fn, _, ok := g.resolveCall(ex); ok {
			return g.valTy(fn.RetType)
		}
	case *StructLitExpr:
		return "struct:" + ex.TypeName
	}
	return ""
}

func (g *cgen) readVar(fx *cfx, name string) {
	v := g.find(name)
	if v == nil {
		return
	}
	if v.byRef || v.ptr || isStructPtr(v.ty) || g.refCaptured[name] {
		fx.rdShared = true
		return
	}
	mergeNames(&fx.rd, map[string]bool{name: true})
}

// writeTo records a change through the `mut` place e.
func (g *cgen) writeTo(fx *cfx, e Expr) {
	switch ex := e.(type) {
	case *IdentExpr:
		v := g.find(ex.Name)
		if v == nil || v.byRef || v.ptr || isStructPtr(v.ty) || g.refCaptured[ex.Name] || strings.HasPrefix(v.ty, "ref:") {
			fx.wrShared = true
			return
		}
		mergeNames(&fx.wr, map[string]bool{ex.Name: true})
	case *FieldExpr:
		if ty := g.exprTy(ex.X); !strings.HasPrefix(ty, "struct") {
			fx.wrShared = true
		}
		g.writeTo(fx, ex.X)
	case *IndexExpr:
		if ex.BaseExpr != nil {
			g.writeTo(fx, ex.BaseExpr)
		} else {
			g.writeTo(fx, &IdentExpr{Name: ex.Base, Span: ex.Span})
		}
	default:
		fx.wrShared = true
	}
}

func (g *cgen) exprEffects(e Expr) cfx {
	var fx cfx
	if e == nil {
		return fx
	}
	if _, pinned := g.pins[e]; pinned {
		return fx
	}
	if memo, ok := g.fxMemo[e]; ok {
		return memo
	}
	switch ex := e.(type) {
	case *IdentExpr:
		g.readVar(&fx, ex.Name)
	case *UnaryExpr:
		fx.add(g.exprEffects(ex.X))
		fx.trap = fx.trap || ex.Op == "-"
	case *BinaryExpr:
		fx.add(g.exprEffects(ex.Left))
		fx.add(g.exprEffects(ex.Right))
		switch ex.Op {
		case "+", "-", "*", "/", "%", "<<", ">>":
			fx.trap = true
		}
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok && g.enums[id.Name] != nil && g.find(id.Name) == nil {
			break
		}
		fx.add(g.exprEffects(ex.X))
		if ty := g.exprTy(ex.X); !strings.HasPrefix(ty, "struct") {
			fx.rdShared, fx.trap = true, true
		}
	case *IndexExpr:
		if ex.BaseExpr != nil {
			fx.add(g.exprEffects(ex.BaseExpr))
		} else {
			g.readVar(&fx, ex.Base)
		}
		fx.add(g.exprEffects(ex.Index))
		fx.trap = true
	case *SliceExpr:
		g.readVar(&fx, ex.Base)
		fx.add(g.exprEffects(ex.Lo))
		fx.add(g.exprEffects(ex.Hi))
	case *StructLitExpr:
		for _, f := range ex.Fields {
			fx.add(g.exprEffects(f.Value))
		}
	case *FnLitExpr:
		for _, ci := range ex.Captures {
			if !ci.ByRef {
				g.readVar(&fx, ci.Name)
			}
		}
	case *CallExpr:
		fx = g.callEffects(ex)
	}
	fx.trap = fx.trap || g.ruleMayStop(e)
	if g.fxMemo == nil {
		g.fxMemo = map[Expr]cfx{}
	}
	g.fxMemo[e] = fx
	return fx
}

func (g *cgen) callEffects(ex *CallExpr) cfx {
	var fx cfx
	recv, meth, dotted := strings.Cut(ex.Callee, ".")
	if g.localFn(ex.Callee) != nil {
		g.readVar(&fx, ex.Callee)
		fx.addOpaque()
	} else if fn, args, ok := g.resolveCall(ex); ok {
		if g.ioFns == nil {
			g.scanFns()
		}
		fx.trap = true
		for i, a := range args {
			if i >= len(fn.Params) {
				break
			}
			if fn.Params[i].Ghost {
				continue
			}
			fx.add(g.exprEffects(a.Expr))
			if fn.Params[i].Mode == ModeMut {
				g.writeTo(&fx, a.Expr)
			}
			if g.tyIsShared(g.valTy(fn.Params[i].Type), nil) {
				fx.rdShared = true
				fx.wrShared = fx.wrShared || g.wrFns[fn.Name]
			}
		}
		if g.ioFns[fn.Name] {
			fx.addOpaque()
		}
		return fx
	} else if dotted {
		if ed := g.enums[recv]; ed == nil || g.find(recv) != nil {
			g.readVar(&fx, recv)
			for i, p := range g.ifaceParams(recv, meth) {
				if p.Mode == ModeMut && i < len(ex.Args) {
					g.writeTo(&fx, ex.Args[i].Expr)
				}
			}
			fx.addOpaque()
		}
	} else {
		switch builtinEffect(ex.Callee) {
		case builtinOpaque:
			fx.addOpaque()
		case builtinMutates:
			if len(ex.Args) > 0 {
				g.writeTo(&fx, ex.Args[0].Expr)
			}
			fx.trap = true
		case builtinPure:
			fx.trap = true
		}
	}
	for _, a := range ex.Args {
		fx.add(g.exprEffects(a.Expr))
	}
	return fx
}

// localFn returns the function-typed local variable name refers to, if any.
func (g *cgen) localFn(name string) *cvar {
	if v := g.find(name); v != nil && !v.ghost && strings.HasPrefix(v.ty, "fn:") {
		return v
	}
	return nil
}

func (g *cgen) ifaceParams(recv, meth string) []Param {
	ty, _ := g.lookupOpt(recv)
	if id := g.ifaces[strings.TrimPrefix(ty, "iface:")]; id != nil && strings.HasPrefix(ty, "iface:") {
		for _, m := range id.Methods {
			if m.Name == meth {
				return m.Params
			}
		}
	}
	return nil
}

// cval is an operand already evaluated into C text.
type cval struct{ c, ty string }

type operand struct {
	e     Expr
	place bool // part of a `mut` place: evaluate now even without conflict, the address is taken last
}

// placeOperands lists the parts of a `mut` place that are values: indices and a non-place root.
func placeOperands(e Expr) []operand {
	switch ex := e.(type) {
	case *IdentExpr:
		return nil
	case *FieldExpr:
		return placeOperands(ex.X)
	case *IndexExpr:
		var out []operand
		if ex.BaseExpr != nil {
			out = placeOperands(ex.BaseExpr)
		}
		return append(out, operand{ex.Index, true})
	}
	return []operand{{e, true}}
}

// stable copies a value into a temporary that owns a reference to it.
func (g *cgen) stable(c, t string) cval {
	if t == "nil" || t == "flit" || g.isOwnedTemp(c) {
		return cval{c, t}
	}
	if isStructPtr(t) {
		c, t = "(*"+c+")", "struct:"+strings.TrimPrefix(t, "structptr:")
	}
	g.tempSeq++
	name := fmt.Sprintf("_t_%d", g.tempSeq)
	fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(t), name, c)
	if g.isManagedRC(t) {
		fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(name, t))
		g.stmtTemps = append(g.stmtTemps, rcTemp{name: name, ty: t})
	}
	return cval{name, t}
}

func (g *cgen) isOwnedTemp(c string) bool {
	for _, t := range g.stmtTemps {
		if t.name == c {
			return true
		}
	}
	return false
}

// pinOrdered evaluates the operands that must not be left to C's ordering. tail is what happens
// after the last operand but before the operation (taking `mut` addresses). The returned func unpins.
func (g *cgen) pinOrdered(ops []operand, tail cfx) func() {
	force := make([]bool, len(ops))
	later, any := tail, false
	for i := len(ops) - 1; i >= 0; i-- {
		fx := g.exprEffects(ops[i].e)
		force[i] = fx.conflicts(later)
		any = any || force[i] || ops[i].place
		later.add(fx)
	}
	if !any {
		return func() {}
	}
	var added []Expr
	for i, op := range ops {
		if op.e == nil || !(force[i] || op.place) {
			continue
		}
		if _, done := g.pins[op.e]; done {
			continue
		}
		c, t := g.expr(op.e)
		v := cval{c, t}
		if force[i] {
			v = g.stable(c, t)
		}
		if g.pins == nil {
			g.pins = map[Expr]cval{}
		}
		g.pins[op.e] = v
		added = append(added, op.e)
	}
	return func() {
		for _, e := range added {
			delete(g.pins, e)
		}
	}
}

// pinExprs orders plain value operands.
func (g *cgen) pinExprs(es ...Expr) func() {
	ops := make([]operand, 0, len(es))
	for _, e := range es {
		if e != nil {
			ops = append(ops, operand{e: e})
		}
	}
	if len(ops) < 2 {
		return func() {}
	}
	return g.pinOrdered(ops, cfx{})
}

// pinPlaceRead orders an indexed or sliced base and its indices: a base that is a variable, or
// part of one, is read after them; any other base is a value and comes first.
func (g *cgen) pinPlaceRead(base Expr, idx ...Expr) func() {
	if rootIdent(base) == nil {
		return g.pinExprs(append([]Expr{base}, idx...)...)
	}
	ops := placeOperands(base)
	for i := range ops {
		ops[i].place = false
	}
	for _, e := range idx {
		if e != nil {
			ops = append(ops, operand{e: e})
		}
	}
	return g.pinOrdered(ops, g.exprEffects(base))
}

// pinArgs orders a callee or receiver and its by-value arguments.
func (g *cgen) pinArgs(first Expr, args []CallArg) func() {
	es := []Expr{first}
	for _, a := range args {
		es = append(es, a.Expr)
	}
	return g.pinExprs(es...)
}

// placeEffects is what taking the address of the `mut` place e does, just before the call.
func (g *cgen) placeEffects(e Expr) cfx {
	fx := g.exprEffects(e)
	out := cfx{rd: fx.rd, rdShared: fx.rdShared, trap: fx.trap}
	if hasIndex(e) {
		// An element address bypasses copy-on-write, so earlier readers must hold their own reference.
		out.rd = nil
		mergeNames(&out.rd, fx.rd)
		g.writeTo(&out, e)
	}
	return out
}

func hasIndex(e Expr) bool {
	switch ex := e.(type) {
	case *IndexExpr:
		return true
	case *FieldExpr:
		return hasIndex(ex.X)
	}
	return false
}

// pinCallArgs also finishes every read of shared memory before the call locks its Ref arguments.
// recv, when set, is a receiver evaluated before the arguments.
func (g *cgen) pinCallArgs(recv Expr, fn *FnDecl, args []CallArg) func() {
	if len(args) != len(fn.Params) {
		return func() {}
	}
	var ops []operand
	var tail cfx
	if recv != nil {
		ops = append(ops, operand{e: recv})
	}
	for i, a := range args {
		p := fn.Params[i]
		if p.Ghost {
			continue
		}
		pt := g.paramValTy(p)
		if strings.HasPrefix(pt, "ref:") {
			tail.rdShared = true
			tail.wrShared = tail.wrShared || p.Mode == ModeMut
		}
		if !isMutHandleParam(p, pt) && !isStructPtr(pt) && p.Mode != ModeSink {
			ops = append(ops, operand{e: a.Expr})
			continue
		}
		ops = append(ops, placeOperands(a.Expr)...)
		tail.add(g.placeEffects(a.Expr))
	}
	return g.pinOrdered(ops, tail)
}

// pinBuiltinArgs orders the arguments of everything g.call handles before user functions.
func (g *cgen) pinBuiltinArgs(ex *CallExpr) func() {
	if len(ex.Args) < 2 || ex.Callee == "old" || strings.Contains(ex.Callee, ".") || !g.isBuiltinCall(ex.Callee) {
		return nil
	}
	mutates := builtinEffect(ex.Callee) == builtinMutates
	var ops []operand
	var tail cfx
	for i, a := range ex.Args {
		if i == 0 && mutates {
			ops = append(ops, placeOperands(a.Expr)...)
			tail.add(g.placeEffects(a.Expr))
			continue
		}
		ops = append(ops, operand{e: a.Expr})
	}
	return g.pinOrdered(ops, tail)
}

// resetOrder starts the per-function facts for a function or closure body.
func (g *cgen) resetOrder(params []Param, body []Stmt) {
	g.pins, g.fxMemo, g.refCaptured, g.cowKnownUnique = nil, nil, refCapturedNames(body), nil
	g.localNames = runtimeDecls(body)
	for _, p := range params {
		g.localNames[p.Name] = true
	}
}
