package main

import (
	"fmt"
	"slices"
	"strings"
)

// `nopanic`: every operation in the function is either on the short list of those that cannot stop
// the program, or its run-time check is proven. Anything else is a gap, and a gap is refused.

type settledBy uint8

const (
	byNothing settledBy = iota // no prover models this operation
	byViperAt                  // Viper settles it when it checked this very place
	byViperFn                  // Viper settles it when it verified the function
)

// stopGap is an operation in a `nopanic` function that may stop the program.
type stopGap struct {
	Span Span
	What string // the operation, and why it may stop
	Add  string // what to add so that it is proven
	by   settledBy
	node any
}

// nopanicResult is the verdict on one `nopanic` clause.
type nopanicResult struct {
	fn   *FnDecl
	ct   Contract
	gaps []stopGap
}

// stopWalk is what a prover collects while it walks a `nopanic` function.
type stopWalk struct {
	given   Expr // the condition of `nopanic if`
	gaps    []stopGap
	noted   map[string]bool
	reached map[any]bool // statements and expressions the walk judged
	skipped map[any]bool // those that never run
	entry   map[string]bool

	deferred bool     // inside a deferred statement
	ends     *endWalk // set when the walk looks for ways to run forever instead
}

func isNopanic(ct Contract) bool { return ct.Kind == "nopanic" || ct.Kind == "nopanic_if" }

func hasNopanic(fn *FnDecl) bool {
	for _, ct := range fn.Contracts {
		if isNopanic(ct) {
			return true
		}
	}
	return false
}

// judgeNopanic walks fn once more for each of its `nopanic` clauses. The walk has its own prover,
// so what it assumes or learns never reaches the other obligations or the removal of checks.
func (p *prover) judgeNopanic(fn *FnDecl) (out []nopanicResult) {
	for _, ct := range fn.Contracts {
		if !isNopanic(ct) {
			continue
		}
		pe := p.sideProver()
		pe.np = &stopWalk{given: ct.Expr, noted: map[string]bool{}, reached: map[any]bool{}, skipped: map[any]bool{}, entry: map[string]bool{}}
		pe.proveFn(fn)
		if d := pe.diag; d != nil {
			pe.np.gaps = append(pe.np.gaps, stopGap{Span: d.Span, What: d.Message, Add: d.SuggestedEdit})
		} else {
			pe.np.gaps = append(pe.np.gaps, pe.np.unreached(fn)...)
		}
		out = append(out, nopanicResult{fn: fn, ct: ct, gaps: pe.np.gaps})
	}
	return out
}

// sideProver knows what p knows about the file, but collects its own results.
func (p *prover) sideProver() *prover {
	pe := &prover{
		ctx: p.ctx, file: p.file, exprTypes: p.exprTypes, structs: p.structs, enums: p.enums, funcs: p.funcs,
		fieldSummaries: map[string]map[string]lin{}, meaning: p.meaning, checkMarks: nil, fnEff: p.fnEff, lentEff: p.lentEff,
		lent: p.lent, ghostCache: p.ghostCache, rules: p.rules,
	}
	for k, v := range p.fieldSummaries {
		pe.fieldSummaries[k] = v
	}
	return pe
}

// beginStops notes which Ref parameters hold an object: the caller must keep the `requires`.
func (p *prover) beginStops() {
	for _, prm := range p.fn.Params {
		v := p.paramVar(prm.Name)
		if v == nil || prm.Type.Name != "Ref" {
			continue
		}
		v.mutRef = prm.Mode == ModeMut
		if !v.mutRef {
			p.env[lockKey(v.key)] = linConst(lockRead) // every caller holds it for reading
		}
	}
	know := func(e Expr) {
		for _, part := range conjuncts(e) {
			if name := notNilName(part); name != "" {
				if v := p.paramVar(name); v != nil && v.ty.Name == "Ref" {
					p.env[heldKey(v.key)] = linConst(1)
					p.np.entry[name] = true
				}
			}
		}
	}
	for _, ct := range p.fn.Contracts {
		if ct.Kind == "requires" && p.clauseChecked(ct.Expr, p.fn) {
			know(ct.Expr)
		}
	}
	if p.np.given != nil && p.clauseChecked(p.np.given, p.fn) {
		know(p.np.given)
	}
}

func conjuncts(e Expr) []Expr {
	if b, ok := e.(*BinaryExpr); ok && b.Op == "&&" {
		return append(conjuncts(b.Left), conjuncts(b.Right)...)
	}
	return []Expr{e}
}

// nilTest reads `is_nil(x)`, `x == nil` and their opposites; holds is the outcome that means nil.
func nilTest(e Expr) (x Expr, holds, ok bool) {
	switch t := e.(type) {
	case *UnaryExpr:
		if t.Op == "!" {
			x, holds, ok = nilTest(t.X)
			return x, !holds, ok
		}
	case *CallExpr:
		if t.Callee == "is_nil" && len(t.Args) == 1 {
			return t.Args[0].Expr, true, true
		}
	case *BinaryExpr:
		if t.Op != "==" && t.Op != "!=" {
			return nil, false, false
		}
		if _, is := t.Right.(*NilLitExpr); is {
			return t.Left, t.Op == "==", true
		}
		if _, is := t.Left.(*NilLitExpr); is {
			return t.Right, t.Op == "==", true
		}
	}
	return nil, false, false
}

func notNilName(e Expr) string {
	if x, holds, ok := nilTest(e); ok && !holds {
		if id, is := x.(*IdentExpr); is {
			return id.Name
		}
	}
	return ""
}

// What is known about a Ref variable is kept beside its value, so branches and writes treat it alike.
const (
	lockRead  = 1 // nobody can hold the object for writing
	lockWrite = 2 // nobody can hold it at all: this function made it
)

func heldKey(v string) string { return v + ".$held" }
func lockKey(v string) string { return v + ".$lock" }

func (p *prover) refState(v symVal, key string) symVal {
	if p.np == nil || v.ty.Name != "Ref" {
		return v
	}
	_, v.held = p.env[heldKey(key)]
	if l, ok := p.env[lockKey(key)]; ok {
		v.lock = int(l.k)
	}
	return v
}

func (p *prover) keepRefState(place string, v symVal) {
	if p.np == nil || v.ty.Name != "Ref" || strings.Contains(place, ".") {
		return
	}
	if v.held {
		p.env[heldKey(place)] = linConst(1)
	}
	if v.lock > 0 {
		p.env[lockKey(place)] = linConst(int64(v.lock))
	}
}

// nilCond is the condition of a nil test on a variable, so that a branch can use it.
func (p *prover) nilCond(e Expr) *condVal {
	x, holds, ok := nilTest(e)
	id, isVar := x.(*IdentExpr)
	if p.np == nil || !ok || !isVar {
		return nil
	}
	v := p.lookVar(id.Name)
	if v == nil || v.ty.Name != "Ref" {
		return nil
	}
	return &condVal{nilVar: v.key, nilWhen: holds}
}

func (p *prover) learnNil(c *condVal, truth bool) {
	if c.nilVar != "" && truth != c.nilWhen && !p.unstable[c.nilVar] {
		p.env[heldKey(c.nilVar)] = linConst(1)
	}
}

func (p *prover) stop(by settledBy, node any, sp Span, what, add string) {
	if p.np == nil {
		return
	}
	k := fmt.Sprintf("%d:%d:%s", sp.Line, sp.Col, what)
	if p.np.deferred && by != byNothing {
		add = "nothing proven earlier is used in a deferred statement, so call a `nopanic` function that tests this itself"
	}
	if !p.np.noted[k] {
		p.np.noted[k] = true
		p.np.gaps = append(p.np.gaps, stopGap{Span: sp, What: what, Add: add, by: by, node: node})
	}
}

func (p *prover) stopUnless(ok bool, node Expr, why, add string) {
	if p.np != nil && !ok {
		p.stop(byViperAt, node, node.exprSpan(), fmt.Sprintf("`%s` %s", formatExprShort(node), why), add)
	}
}

func (p *prover) notModelled(sp Span, what, add string) { p.stop(byNothing, nil, sp, what, add) }

func (p *prover) reach(n any) {
	if p.np != nil {
		p.np.reached[n] = true
	}
}

func (w *stopWalk) skip(n any) { w.skipped[n] = true }

// never notes code that cannot run, so it needs no proof.
func (p *prover) never(stmts []Stmt, es ...Expr) {
	if p.np == nil {
		return
	}
	mark, markSt := func(e Expr) { p.np.skip(e) }, func(s Stmt) { p.np.skip(s) }
	visitStmts(stmts, mark, markSt)
	for _, e := range es {
		visitExpr(e, mark, markSt)
	}
}

// unreached lists the code the walk neither judged nor found dead. It guards against an
// expression form that the walk does not know.
func (w *stopWalk) unreached(fn *FnDecl) (gaps []stopGap) {
	mark, markSt := func(e Expr) { w.skip(e) }, func(s Stmt) { w.skip(s) }
	visitStmts(fn.Body, func(e Expr) {
		switch x := e.(type) {
		case *FnLitExpr: // runs only when it is called, and such a call is refused
			visitStmts(x.Body, mark, markSt)
		case *CallExpr:
			if x.Callee == "proof_assert" {
				for _, a := range x.Args {
					visitExpr(a.Expr, mark, markSt)
				}
			}
		}
	}, func(s Stmt) {
		switch x := s.(type) {
		case *GhostBlockStmt:
			visitStmts(x.Body, mark, markSt)
			w.skip(s)
		case *ConstDeclStmt:
			w.skip(s)
		case *VarDeclStmt:
			if x.Ghost {
				visitExpr(x.Init, mark, markSt)
			}
		case *WhileStmt: // judged as clauses
			for _, c := range append(append([]Contract{}, x.Invariants...), x.Decreases...) {
				visitExpr(c.Expr, mark, markSt)
			}
		}
	})
	miss := func(n any, sp Span) {
		if !w.reached[n] && !w.skipped[n] {
			gaps = append(gaps, stopGap{Span: sp, What: "this code is not understood by the prover", Add: "write it in a simpler form"})
		}
	}
	visitStmts(fn.Body, func(e Expr) {
		switch e.(type) {
		case *BinaryExpr, *UnaryExpr, *IndexExpr, *SliceExpr, *CallExpr, *FieldExpr, *StructLitExpr:
			miss(e, e.exprSpan())
		}
	}, func(s Stmt) { miss(s, s.stmtSpan()) })
	return gaps
}

// calmBuiltins never stop the program, whatever their arguments. Running out of memory is outside
// the promise. The others are refused: files, network, threads, locks, channels, arguments, keys.
var calmBuiltins = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(`new is_nil len cap append push old declassify proof_assert
		str_cmp str_eq str_concat str_slice str_find i64_to_str str_to_i64 str_to_bytes bytes_to_str sha256_hex
		wrap_add wrap_sub wrap_mul sqrt rsqrt exp log cos sin pow f32_to_bits f32_from_bits f64_to_bits f64_from_bits
		f64_to_str str_to_f64 f64_is_nan f64_is_inf f64_nan f64_inf
		map_set map_get map_has map_del map_keys make_map_str_i64 make_map_str_str
		print_str print_i64 print_byte print_f32 print_f64 flush_stdout time_ms`) {
		m[n] = true
	}
	m[weakNew], m[weakGet], m[sliceLit], m[arrayLit], m[zeroBuiltin] = true, true, true, true, true
	return m
}()

func calmBuiltin(name string) bool {
	if isSimdBuiltin(name) {
		_, isMem := simdLoadStoreWidth(name)
		return !isMem
	}
	return calmBuiltins[name] || isNumType(name) || strings.HasPrefix(name, "make_map:")
}

const addGuard = "add a guard or a `requires` that rules it out"

// stopBuiltin judges a call of a builtin.
func (p *prover) stopBuiltin(x *CallExpr, vals []symVal) {
	if p.np == nil {
		return
	}
	if p.np.ends != nil {
		p.endBuiltin(x)
		return
	}
	for i, a := range x.Args {
		if a.Mode == ModeMut || i == 0 && (x.Callee == "push" || x.Callee == "map_set" || x.Callee == "map_del" || x.Callee == "idmap_put") {
			p.stopMutPlace(a.Expr)
		}
	}
	switch {
	case x.Callee == "assert":
		ok := len(vals) > 0 && p.always(condOf(vals[0]), true)
		p.stopUnless(ok, x, "may fail", "add a guard or a `requires` that makes the condition true")
	case x.Callee == "str_byte" && len(vals) == 2:
		inside, _ := p.checkIndex(vals[0], vals[1])
		p.stopUnless(inside, x, "may be out of range", addGuard)
	case x.Callee == "map_get" && len(vals) == 2:
		if mm := p.meaning.Maps[x]; mm != nil {
			if !mm.MissReturnsZero {
				p.stopUnless(false, x, "may miss a key", addGuard)
			}
		} else if mty := vals[0].ty; mty.Name == "Map" {
			hasZ := true
			if len(mty.Inner) >= 2 && mty.Inner[1] != nil {
				hasZ = p.typeHasZero(*mty.Inner[1])
			} else if _, vKey, ok := strings.Cut(mty.DType, ":"); ok {
				hasZ = p.typeHasZero(parseElemKeyToTypeRef(vKey))
			} else {
				hasZ = false
			}
			if !hasZ {
				p.stopUnless(false, x, "may miss a key", addGuard)
			}
		} else {
			p.stopUnless(false, x, "may miss a key", addGuard)
		}
	case strings.HasPrefix(x.Callee, "make_slice_") && len(vals) == 1:
		n := vals[0]
		ok := n.hasNum && isIntType(n.ty.Name) && provesRel(p.bx, p.facts, cons{n.num, ">="})
		p.stopUnless(ok, x, "may get a negative size", addGuard)
	case isSimdBuiltin(x.Callee):
		if w, isMem := simdLoadStoreWidth(x.Callee); isMem {
			inside := false
			if len(vals) >= 2 {
				inside, _ = p.checkSimdRange(vals[0], vals[1], w)
			}
			p.stopUnless(inside, x, "may be out of range", addGuard)
		}
	case !calmBuiltin(x.Callee):
		p.notModelled(x.Span, fmt.Sprintf("`%s` can stop the program", x.Callee), "call it outside the `nopanic` function and pass in the result")
	}
}

// always reports whether c comes out as truth at this point.
func (p *prover) always(c *condVal, truth bool) bool {
	if c == nil {
		return false
	}
	switch {
	case c.op == "!":
		return p.always(c.a, !truth)
	case c.op == "&&" && truth, (c.op == "||" || c.op == "==>") && !truth:
		if !p.always(c.a, c.op != "||") {
			return false
		}
		st := p.save()
		p.restore(c.mid)
		ok := p.always(c.b, truth)
		p.restore(st)
		return ok
	case c.op == "" && c.nilVar != "":
		_, held := p.env[heldKey(c.nilVar)]
		return held && truth != c.nilWhen
	case c.op == "":
		cs, ok := c.pos, c.posOK
		if !truth {
			cs, ok = c.neg, c.negOK
		}
		for _, k := range cs {
			ok = ok && provesRel(p.bx, p.facts, k)
		}
		return ok
	}
	st := p.save()
	p.assume(c, !truth)
	ok := p.dead()
	p.restore(st)
	return ok
}

// stopArith judges an integer operation after the prover decided whether its check is proven.
func (p *prover) stopArith(x Expr, op string, ty TypeRef, safe bool) {
	if p.np == nil || safe {
		return
	}
	if am := p.meaning.Arith[x]; am != nil {
		if len(am.Checks) == 0 {
			return
		}
		if am.DivZeroCheck != nil {
			p.stopUnless(false, x, "may divide by zero or overflow", "add a guard or a `requires` that keeps the divisor from 0 (and from -1 if the left side can be the smallest number)")
		} else {
			p.stopUnless(false, x, "may overflow", "bound the operands with a `requires` or a guard")
		}
		return
	}
	if isFloatType(ty.Name) || ty.Name == "str" && op == "+" {
		return
	}
	switch op {
	case "/", "%":
		p.stopUnless(false, x, "may divide by zero or overflow", "add a guard or a `requires` that keeps the divisor from 0 (and from -1 if the left side can be the smallest number)")
	default:
		p.stopUnless(false, x, "may overflow", "bound the operands with a `requires` or a guard")
	}
}

func (p *prover) stopShift(x *BinaryExpr, by symVal) {
	if p.np == nil {
		return
	}
	if am := p.meaning.Arith[x]; am != nil && am.ShiftCheck == nil {
		return
	}
	ok := by.hasNum && isIntType(by.ty.Name) && provesRel(p.bx, p.facts, cons{by.num, ">="})
	if ok {
		d, fits := safeSubLin(linConst(63), by.num)
		ok = fits && provesRel(p.bx, p.facts, cons{d, ">="})
	}
	p.stopUnless(ok, x, "may shift by less than 0 or more than 63", addGuard)
}

// stopRef judges reading (or writing) a field through the Ref e; node is the whole access.
func (p *prover) stopRef(node any, e Expr, v symVal, write bool) {
	if p.np == nil {
		return
	}
	if v.ty.Name == "" {
		p.notModelled(e.exprSpan(), fmt.Sprintf("the type of `%s` is not known here", formatExprShort(e)), "assign it to a variable first")
		return
	}
	if v.ty.Name != "Ref" {
		return
	}
	mutRef := false
	if id, ok := e.(*IdentExpr); ok {
		if pv := p.lookVar(id.Name); pv != nil {
			mutRef = pv.mutRef
		}
	}
	name := formatExprShort(e)
	if !v.held {
		p.stop(byViperAt, node, e.exprSpan(), fmt.Sprintf("`%s` may be nil", name), fmt.Sprintf("add `requires !is_nil(%s)`, or test it first", name))
	}
	switch {
	case !mutRef && write && v.lock < lockWrite:
		p.notModelled(e.exprSpan(), fmt.Sprintf("the object behind `%s` may be in use elsewhere, and then writing to it stops", name), "take it as a `mut` parameter")
	case !mutRef && v.lock < lockRead:
		p.notModelled(e.exprSpan(), fmt.Sprintf("the object behind `%s` may be in use for writing elsewhere, and then reading it stops", name), "take it as a parameter")
	}
}

// stopWrite judges writing a field of variable name.
func (p *prover) stopWrite(node Stmt, name string) {
	sp := node.stmtSpan()
	v := p.lookVar(name)
	if v == nil {
		p.notModelled(sp, fmt.Sprintf("writing to `%s` is not understood by the prover", name), "use a local variable")
		return
	}
	p.stopRef(node, &IdentExpr{Name: name, Span: sp}, p.readPlace(v.key, v.ty), true)
}

// stopMutPlace judges lending a place for writing: one behind a Ref needs the object to be free.
func (p *prover) stopMutPlace(e Expr) {
	if p.np == nil || !p.throughRef(e, p.look) {
		return
	}
	switch x := e.(type) {
	case *IdentExpr, *FieldExpr, *IndexExpr:
		root := rootIdent(x)
		if f, ok := x.(*FieldExpr); ok && root != nil && f.X == Expr(root) {
			if v := p.lookVar(root.Name); v != nil {
				p.stopRef(f, root, p.readPlace(v.key, v.ty), true)
				return
			}
		}
		if id, ok := x.(*IdentExpr); ok {
			if ty, known := p.look(id.Name); known && ty.Name == "Ref" {
				return // the Ref itself is lent; judged as an argument
			}
		}
		p.notModelled(e.exprSpan(), fmt.Sprintf("`%s` is behind a Ref that may be in use elsewhere", formatExprShort(e)), "copy the value to a variable, change it, and write it back")
	}
}

// stopCall judges a call of a function: it must be `nopanic` itself and its `requires` must hold.
func (p *prover) stopCall(x *CallExpr, fn *FnDecl, vals []symVal, pre map[string]lin) {
	if p.np == nil {
		return
	}
	if p.np.ends != nil {
		p.keepsClauses(x, fn, vals, pre)
		p.endCallee(x, fn, pre)
		return
	}
	name := sourceNames(fn.Name)
	synthetic := len(fn.Params) > 0 && fn.Params[0].Name == "self__"
	switch {
	case synthetic && strings.HasPrefix(fn.Name, "slice"): // f()[a:b], which clamps
	case synthetic && strings.HasPrefix(fn.Name, "call__"):
		p.notModelled(x.Span, "the function value called here is not known, so it may stop", "call a `nopanic` function by name")
		return
	case synthetic && strings.HasPrefix(fn.Name, "dyn__"):
		p.notModelled(x.Span, "the method called here through an interface is not known, so it may stop", "call a `nopanic` method of a known type, or use a type parameter")
		return
	case !hasNopanic(fn):
		p.notModelled(x.Span, fmt.Sprintf("%q is called but is not `nopanic`", name), fmt.Sprintf("add `nopanic` to %q", name))
		return
	case !p.nopanicHere(fn, vals, pre):
		p.stop(byNothing, x, x.Span, fmt.Sprintf("the condition of `nopanic if` on %q is not proven here", name), "add a guard that makes it true")
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" || ct.Kind == "preserves" {
			if why := p.needUnproven(ct.Expr, fn, vals, pre); why != "" {
				p.stop(byViperFn, x, x.Span, fmt.Sprintf("the `requires` of %q on line %d %s", name, ct.Span.Line, why), addGuard)
			}
		}
	}
	p.stopArgs(x, fn, vals)
}

func (p *prover) nopanicHere(fn *FnDecl, vals []symVal, pre map[string]lin) bool {
	for _, ct := range fn.Contracts {
		if ct.Kind == "nopanic" || ct.Kind == "nopanic_if" && p.needUnproven(ct.Expr, fn, vals, pre) == "" {
			return true
		}
	}
	return false
}

// needUnproven says why a clause of fn is not known to hold, and to run safely, for this call.
func (p *prover) needUnproven(e Expr, fn *FnDecl, vals []symVal, pre map[string]lin) string {
	if fn.ExternABI == "" && !p.clauseChecked(e, fn) {
		return "is only understood by Viper"
	}
	look := clauseLook(fn)
	held := func(name string) bool {
		for i, prm := range fn.Params {
			if prm.Name == name {
				return i < len(vals) && vals[i].held
			}
		}
		return false
	}
	for _, part := range conjuncts(e) {
		if x, holds, ok := nilTest(part); ok {
			if id, isVar := x.(*IdentExpr); !isVar || holds || !held(id.Name) {
				return "is not proven here"
			}
			continue
		}
		cs, ok := constraints(part, pre)
		if !ok || !p.exactInMath(part, look) {
			return "is not understood by the built-in prover"
		}
		for _, c := range cs {
			if !provesRel(p.bx, p.facts, c) {
				return "is not proven here"
			}
		}
	}
	if !p.clauseArithOK(e, pre, look, p.bx, p.facts) {
		return "may overflow while it is tested"
	}
	return p.clauseStops(e, held, look)
}

// clauseStops says why testing a clause may stop the program, apart from its arithmetic.
func (p *prover) clauseStops(e Expr, held func(string) bool, look typeLookup) string {
	if _, _, ok := nilTest(e); ok {
		return ""
	}
	all := func(es ...Expr) string {
		for _, x := range es {
			if why := p.clauseStops(x, held, look); why != "" {
				return why
			}
		}
		return ""
	}
	switch x := e.(type) {
	case nil, *IntLitExpr, *BoolLitExpr, *FloatLitExpr, *StrLitExpr, *NilLitExpr, *IdentExpr:
		return ""
	case *UnaryExpr:
		return all(x.X)
	case *BinaryExpr:
		if n, isLit := x.Right.(*IntLitExpr); (x.Op == "<<" || x.Op == ">>") && !(isLit && !n.Unsigned && n.Val >= 0 && n.Val < 64) {
			return "shifts by an amount that is not a constant"
		}
		return all(x.Left, x.Right)
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			if ty, known := look(id.Name); known && (ty.Name != "Ref" || held(id.Name)) {
				return ""
			}
			return fmt.Sprintf("reads `%s`, which may be nil", formatExprShort(x))
		}
		if ty := p.typeOf(x.X, look).Name; ty == "Ref" || ty == "" {
			return fmt.Sprintf("reads `%s`, which may be nil", formatExprShort(x))
		}
		return all(x.X)
	case *CallExpr:
		if x.Callee == "map_get" && len(x.Args) == 2 {
			if mm := p.meaning.Maps[x]; mm != nil && !mm.MissReturnsZero {
				return fmt.Sprintf("calls %q on a map whose value type has no zero value", x.Callee)
			}
			if mty := p.typeOf(x.Args[0].Expr, look); mty.Name == "Map" {
				if len(mty.Inner) >= 2 && mty.Inner[1] != nil && !p.typeHasZero(*mty.Inner[1]) {
					return fmt.Sprintf("calls %q on a map whose value type has no zero value", x.Callee)
				}
				if _, vKey, ok := strings.Cut(mty.DType, ":"); ok && !p.typeHasZero(parseElemKeyToTypeRef(vKey)) {
					return fmt.Sprintf("calls %q on a map whose value type has no zero value", x.Callee)
				}
			}
		}
		fn := p.funcs[x.Callee]
		plain := fn != nil && !isCBuiltin(x.Callee) && hasNopanic(fn) && len(fn.Contracts) == 1 && fn.Contracts[0].Kind == "nopanic"
		if !plain && (fn != nil || !calmBuiltin(x.Callee)) {
			return fmt.Sprintf("calls %q, which may stop", sourceNames(x.Callee))
		}
		for _, a := range x.Args {
			if why := all(a.Expr); why != "" {
				return why
			}
		}
		return ""
	}
	return fmt.Sprintf("tests `%s`, which may stop", formatExprShort(e))
}

// stopArgs judges the checks a call makes on its arguments before the callee starts: locks on
// shared objects, and no two `mut` arguments in the same place.
func (p *prover) stopArgs(x *CallExpr, fn *FnDecl, vals []symVal) {
	var places []Expr
	refs, mutRefs := 0, 0
	for i, prm := range fn.Params {
		if prm.Ghost || i >= len(vals) {
			continue
		}
		arg, isMut := x.Args[i].Expr, prm.Mode == ModeMut
		if prm.Type.Name == "Ref" {
			if _, isNil := arg.(*NilLitExpr); isNil {
				continue
			}
			refs++
			lent := false
			if id, ok := arg.(*IdentExpr); ok {
				if v := p.lookVar(id.Name); v != nil {
					lent = v.mutRef
				}
			}
			need := lockRead
			if isMut {
				mutRefs, need = mutRefs+1, lockWrite
			}
			if !lent && vals[i].lock < need {
				p.notModelled(x.Span, fmt.Sprintf("the object behind `%s` may be in use elsewhere, and then this call stops", formatExprShort(arg)), "take it as a parameter of the same kind")
			}
			continue
		}
		if !isMut || isCapType(prm.Type.Name) {
			continue
		}
		places = append(places, arg)
		if p.throughRef(arg, p.look) && rootIdent(arg) != nil {
			p.stopMutPlace(arg)
			refs, mutRefs = refs+1, mutRefs+1
		}
	}
	if mutRefs > 0 && refs > 1 {
		p.notModelled(x.Span, "two arguments of this call may be the same shared object, and one of them is `mut`", "pass the second one by value")
	}
	if len(places) > 1 && !p.apart(places) {
		p.notModelled(x.Span, "two `mut` arguments of this call may be the same place", "copy one of them to a variable first")
	}
}

// apart reports whether `mut` arguments certainly name different storage.
func (p *prover) apart(places []Expr) bool {
	seen, plain, lent := map[string]bool{}, true, 0
	for _, e := range places {
		root := rootIdent(e)
		if root == nil {
			continue // a temporary
		}
		v := p.lookVar(root.Name)
		if v == nil || v.alias || seen[v.key] {
			return false
		}
		seen[v.key] = true
		if _, whole := e.(*IdentExpr); !whole {
			plain = false
		}
		if v.isParam {
			lent++
		}
	}
	return plain || lent <= 1
}

// stopClauses judges testing fn's own `ensures` at an exit; vals are the results.
func (p *prover) stopClauses(vals []symVal) {
	if p.np == nil {
		return
	}
	held := func(name string) bool {
		if name == "result" && len(vals) == 1 {
			return vals[0].held && vals[0].lock >= lockRead
		}
		v := p.paramVar(name)
		return v != nil && p.np.entry[name] && p.readPlace(v.key, v.ty).held
	}
	for _, ct := range p.fn.Contracts {
		if ct.Kind == "preserves" {
			p.notModelled(ct.Span, "`preserves` is not checked for this function", "write it as `requires` and `ensures`")
		}
		if ct.Kind != "ensures" || !p.clauseChecked(ct.Expr, p.fn) {
			continue
		}
		if why := p.clauseStops(ct.Expr, held, clauseLook(p.fn)); why != "" {
			p.stop(byViperFn, nil, ct.Span, "this `ensures` "+why, "state it without that, or add `!is_nil` to the `requires`")
		}
	}
}

// stopInvariant judges testing a loop invariant at this point.
func (p *prover) stopInvariant(inv Contract, status string, depth int) {
	if p.np == nil || status == invSpec && p.isSpecOrGhost(inv.Expr) {
		return
	}
	held := func(name string) bool {
		v := p.lookVar(name)
		return v != nil && p.readPlace(v.key, v.ty).held && (v.mutRef || p.readPlace(v.key, v.ty).lock >= lockRead)
	}
	why := p.clauseStops(inv.Expr, held, p.lookAt(depth))
	switch {
	case status == invMayTrap:
		why = "may overflow while it is tested"
	case status != invProven:
		why = "is not proven"
	}
	if why != "" {
		p.stop(byViperFn, nil, inv.Span, "this loop invariant "+why, "strengthen the invariants, or remove this one")
	}
}

const nopanicAlways = "never stops the program"

// nopanicObligations turns verdicts into certificate entries.
func nopanicObligations(rs []nopanicResult) (obs []Obligation) {
	for _, r := range rs {
		ob := Obligation{Fn: r.fn.Name, Kind: "nopanic", Line: r.ct.Span.Line, Col: r.ct.Span.Col, Formula: nopanicAlways, Status: "unknown", Solver: "runtime"}
		if r.ct.Expr != nil {
			ob.Formula = nopanicAlways + " if " + formatExprShort(r.ct.Expr)
		}
		if len(r.gaps) == 0 {
			ob.Status, ob.Solver = "proven", "builtin"
		}
		obs = append(obs, ob)
	}
	return obs
}

// dischargeNopanic settles the gaps of `nopanic` and `decreases` with a Viper run. Only a full run
// counts, and only for what it modelled: an operation that Viper did not look at stays a gap.
func dischargeNopanic(f *File, obs []Obligation, emitted *ViperEmitResult, info *ViperInfo) {
	if emitted == nil || emitted.SourceMap == nil || info == nil || info.Verdict != "verified" ||
		!info.CheckOverflow || !info.Vacuity || !info.StrictAI || info.Dropped > 0 {
		return
	}
	verified := map[string]bool{}
	for _, fn := range info.VerifiedFns {
		verified[fn] = true
	}
	dischargeEnds(f, func(fn, kind string, node any) bool {
		return verified[fn] && slices.ContainsFunc(emitted.SourceMap.ByFunc[fn], func(l ViperSourceLoc) bool { return l.Kind == kind && l.ASTNode == node })
	})
	for i := range f.Nopanic {
		r := &f.Nopanic[i]
		if len(r.gaps) == 0 || !verified[r.fn.Name] {
			continue
		}
		looked := map[any]bool{}
		for _, loc := range emitted.SourceMap.ByFunc[r.fn.Name] {
			switch loc.Kind {
			case "overflow", "unary_neg", "bounds", "div0", "shift", "nil_ref", "proof_assert", "map_get":
				if loc.ASTNode != nil {
					looked[loc.ASTNode] = true
				}
			}
		}
		var left []stopGap
		for _, g := range r.gaps {
			if g.by == byNothing || g.by == byViperAt && !looked[g.node] {
				left = append(left, g)
			}
		}
		if r.gaps = left; len(left) > 0 {
			continue
		}
		for j := range obs {
			o := &obs[j]
			if o.Kind == "nopanic" && o.Fn == r.fn.Name && o.Line == r.ct.Span.Line && o.Col == r.ct.Span.Col {
				o.Status, o.Solver = "proven", "viper-"+info.Backend
			}
		}
	}
}

// settleNopanic refuses f unless every `nopanic` in it is proven. With Viper enabled it first asks
// Viper about the functions the built-in prover could not settle.
func settleNopanic(f *File, obs []Obligation, cfg *ViperConfig) *Diagnostic {
	if cfg != nil && cfg.Enabled {
		ask := map[string]bool{}
		for _, r := range f.Nopanic {
			all := len(r.gaps) > 0
			for _, g := range r.gaps {
				all = all && g.by != byNothing
			}
			if all {
				ask[r.fn.Name] = true
			}
		}
		if len(ask) > 0 {
			c := *cfg
			c.OnlyFns, c.Mutate, c.SarifOut = ask, false, ""
			_, info, emitted, d := runViperVerify(f, c)
			if d != nil {
				return d
			}
			dischargeNopanic(f, obs, emitted, info)
		}
	}
	return refuseNopanic(f)
}

// trustedNopanic lists the extern functions whose `nopanic` nobody can check.
func trustedNopanic(f *File) (out []string) {
	for _, fn := range f.Funcs {
		if fn.ExternABI != "" && !fn.Imported && hasNopanic(fn) {
			out = append(out, fn.Name)
		}
	}
	return out
}

// unjudgedNopanic names a `nopanic` function that never went through the prover, "" when none.
func unjudgedNopanic(f *File) string {
	judged := map[*FnDecl]bool{}
	for _, r := range f.Nopanic {
		judged[r.fn] = true
	}
	for _, fn := range f.Funcs {
		if !judged[fn] && !fn.Imported && !fn.Ghost && fn.ExternABI == "" && len(fn.TypeParams) == 0 && hasNopanic(fn) {
			return fn.Name
		}
	}
	return ""
}

// refuseNopanic is the error for the first `nopanic` that is not proven, nil when all are.
func refuseNopanic(f *File) *Diagnostic {
	for _, r := range f.Nopanic {
		if len(r.gaps) == 0 {
			continue
		}
		g := r.gaps[0]
		for _, other := range r.gaps {
			if g.by != byNothing && other.by == byNothing {
				g = other // --viper will not help then, so do not send the user there
			}
		}
		file := r.fn.File
		if file == "" {
			file = f.Path
		}
		add := g.Add
		if g.by != byNothing {
			add += "; or run with --viper, a stronger prover"
		}
		if r.fn.ExportABI == "C" {
			add += "; or explicitly opt into abort-on-panic with `may_abort`"
		}
		msg := fmt.Sprintf("%q is `nopanic`, but %s: %s", r.fn.Name, g.What, add)
		if n := len(r.gaps) - 1; n > 0 {
			msg += fmt.Sprintf(" (and %d more to prove)", n)
		}
		return &Diagnostic{ErrorCode: "E314_NOPANIC_UNPROVEN", File: file, Span: g.Span, Message: msg, SuggestedEdit: add}
	}
	return nil
}
