package prover

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"sort"
	"strings"

	"aionc/proofcheck"
)

// Expression evaluation: one walk yields an expression's checks, its value and its condition.

// pvar is one declared variable; key is unique within the function.
type pvar struct {
	key     string
	ty      TypeRef
	shared  bool // the storage may also be reachable through another name
	isParam bool
	mutRef  bool // a `mut` Ref parameter: the caller holds the object for this function
	alias   bool // a `with` name for storage that has another name
}

type rangedLin struct {
	L  lin
	ty string
}

// pstate is everything known at one program point.
type pstate struct {
	bx         box
	facts      []cons
	env        map[string]lin
	later      []cons      // certain once the current statement's expression has finished
	laterRng   []rangedLin // same, for results of checked arithmetic
	ranged     []rangedLin // checked results: the path traps unless each fits its type
	guards     []cons      // other trap conditions, used only to validate counterexamples
	incomplete bool        // some condition on this path could not be expressed
	unsure     int         // path conditions that depend on values which are not inputs
	left       int         // branches before this point that returned or jumped away
	inArm      bool        // inside a match arm or switch case, whose condition may not be known
	promised   []*onlyIf   // promises of calls that wait for their condition, see prover_promises.go
}

func (p *prover) save() pstate {
	nf, nl, nr, ng, np := len(p.facts), len(p.later), len(p.laterRng), len(p.guards), len(p.ranged)
	return pstate{bx: cloneBox(p.bx), facts: p.facts[:nf:nf], env: cloneEnv(p.env), later: p.later[:nl:nl],
		laterRng: p.laterRng[:nr:nr], ranged: p.ranged[:np:np], guards: p.guards[:ng:ng], incomplete: p.incomplete, unsure: p.unsure, left: p.left, inArm: p.inArm,
		promised: p.promised[:len(p.promised):len(p.promised)]}
}

func (p *prover) restore(s pstate) {
	p.pstate = s
	p.bx, p.env = cloneBox(s.bx), cloneEnv(s.env)
}

// dead reports that the current point cannot be reached.
// dead reports that no run gets here. A path the checker does not confirm to be dead is walked.
func (p *prover) dead() bool {
	r, ok := contradictionNIA(p.bx, p.facts)
	p.rely(!ok || proofcheck.Impossible(r.get()))
	return ok
}

// rely is told whether the checker confirms a proof that later code of the function rests on
// although the program does not test it.
func (p *prover) rely(confirmed bool) {
	p.shaken = p.shaken || !confirmed
}

// symVal is the value of an expression at the moment it was evaluated.
type symVal struct {
	ty     TypeRef
	num    lin
	hasNum bool
	ln     lin
	hasLen bool
	flds   map[string]lin // "f" for scalars, "len(f)" for lengths
	cond   *condVal
	held   bool     // a Ref that is certainly not nil
	lock   int      // for a Ref, see lockRead
	parts  []symVal // the results of a call with several
}

// condVal remembers what a boolean says, so a branch can use exactly that.
type condVal struct {
	op           string // "", "!", "&&", "||", "==>"
	a, b         *condVal
	pos, neg     []cons
	posOK, negOK bool
	mid          pstate // state after the right side ran, under the left side's outcome
	nilVar       string // the Ref variable a nil test looks at
	nilWhen      bool   // the outcome that means it is nil
}

func (p *prover) lookVar(name string) *pvar {
	for i := len(p.scopes) - 1; i >= 0; i-- {
		if v, ok := p.scopes[i][name]; ok {
			return v
		}
	}
	return nil
}

func (p *prover) look(name string) (TypeRef, bool) {
	if v := p.lookVar(name); v != nil {
		return v.ty, true
	}
	return TypeRef{}, false
}

func (p *prover) outer(name string) (string, TypeRef, bool) {
	if v := p.lookVar(name); v != nil {
		return v.key, v.ty, true
	}
	return "", TypeRef{}, false
}

// declare adds a variable to the innermost scope under a key no earlier variable used.
func (p *prover) declare(name string, ty TypeRef) *pvar {
	p.keySeq[name]++
	key := name
	if n := p.keySeq[name]; n > 1 {
		key = fmt.Sprintf("%s~%d", name, n)
	}
	v := &pvar{key: key, ty: ty}
	p.byKey[key] = v
	p.scopes[len(p.scopes)-1][name] = v
	return v
}

func (p *prover) pushScope() { p.scopes = append(p.scopes, map[string]*pvar{}) }

func (p *prover) popScope() {
	for _, v := range p.scopes[len(p.scopes)-1] {
		p.dropPlace(v.key)
	}
	p.scopes = p.scopes[:len(p.scopes)-1]
}

func (p *prover) byValueStruct(key string) bool {
	v := p.byKey[key]
	if v == nil || v.shared {
		return false
	}
	_, ok := p.structs[v.ty.Name]
	return ok
}

// splitPlace breaks an env key into its variable key and field ("" when none).
func splitPlace(k string) (root, field string) {
	if strings.HasPrefix(k, "len(") && strings.HasSuffix(k, ")") {
		k = k[4 : len(k)-1]
	}
	if dot := strings.IndexByte(k, '.'); dot >= 0 {
		return k[:dot], k[dot+1:]
	}
	return k, ""
}

func (p *prover) isCaptured(key string) bool {
	if len(p.byRefCaptured) == 0 {
		return false
	}
	if t := strings.IndexByte(key, '~'); t > 0 {
		key = key[:t]
	}
	return p.byRefCaptured[key]
}

// hits reports whether eff may change the value stored under env key k.
func (p *prover) hits(eff *effects, k string) bool {
	if eff.empty() {
		return false
	}
	root, field := splitPlace(k)
	if eff.places[root] || (eff.all && p.isCaptured(root)) {
		return true
	}
	return field != "" && (eff.places[root+"."+field] || ((eff.all || eff.fields[field]) && !p.byValueStruct(root)))
}

func (p *prover) forget(eff *effects) {
	if eff.empty() {
		return
	}
	for k := range p.env {
		if p.hits(eff, k) {
			delete(p.env, k)
		}
	}
	if eff.all {
		p.incomplete = true
	}
}

func (p *prover) dropPlace(place string) {
	for k := range p.env {
		if k == place || k == "len("+place+")" || strings.HasPrefix(k, place+".") || strings.HasPrefix(k, "len("+place+".") {
			delete(p.env, k)
		}
	}
}

// spread adds what a write may change through a second name for the same storage.
func (p *prover) spread(eff *effects) *effects {
	if eff.empty() {
		return eff
	}
	for k := range eff.places {
		v := p.byKey[k]
		if v == nil || !v.shared {
			continue
		}
		if sd, ok := p.structs[v.ty.Name]; ok {
			for _, f := range sd.Fields {
				eff.fields[f.Name] = true
			}
		}
		for _, sd := range p.structs {
			for _, f := range sd.Fields {
				if f.Type.Name == v.ty.Name {
					eff.fields[f.Name] = true
				}
			}
		}
		for k2, v2 := range p.byKey {
			if v2.shared && v2.ty.Name == v.ty.Name {
				eff.places[k2] = true
			}
		}
	}
	if !eff.all && len(eff.fields) == 0 {
		return eff
	}
	written := map[string]bool{}
	for _, sd := range p.structs {
		for _, f := range sd.Fields {
			if eff.fields[f.Name] {
				written[f.Type.Name] = true
			}
		}
	}
	for k, v := range p.byKey {
		if v.shared && (eff.all || written[v.ty.Name]) {
			eff.places[k] = true
		}
	}
	return eff
}

func (p *prover) effectsOf(f func(*effScan)) *effects {
	s := &effScan{p: p, eff: noEffects(), outer: p.outer}
	s.scoped(func() { f(s) })
	return p.spread(s.eff)
}

func (p *prover) exprEffects(e Expr) *effects {
	if !hasCall(e) {
		return nil
	}
	eff := p.effectsOf(func(s *effScan) { s.expr(e) })
	if eff.empty() {
		return nil
	}
	return eff
}

func hasCall(e Expr) bool {
	switch x := e.(type) {
	case *CallExpr:
		return true
	case *BinaryExpr:
		return hasCall(x.Left) || hasCall(x.Right)
	case *UnaryExpr:
		return hasCall(x.X)
	case *FieldExpr:
		return hasCall(x.X)
	case *IndexExpr:
		if (x.BaseExpr != nil && hasCall(x.BaseExpr)) || hasCall(x.Index) {
			return true
		}
		for _, r := range x.Rest {
			if hasCall(r) {
				return true
			}
		}
	case *SliceExpr:
		return hasCall(x.Lo) || hasCall(x.Hi)
	case *StructLitExpr:
		for _, f := range x.Fields {
			if hasCall(f.Value) {
				return true
			}
		}
	}
	return false
}

func (p *prover) opaque() lin {
	p.fresh++
	return linVar(fmt.Sprintf("$%d", p.fresh))
}

const lenTy = "len" // pseudo type of lengths: an i64 that is never negative

// freshOf is a new unknown of the given scalar type, with the type's range known.
func (p *prover) freshOf(ty string) lin {
	v := p.opaque()
	name := fmt.Sprintf("$%d", p.fresh)
	switch {
	case ty == lenTy:
		p.varTypes[name] = "i64"
		p.bx.tighten(cons{v, ">="})
	case ty == "bool":
		p.bx.tighten(cons{v, ">="})
		p.bx.tighten(cons{v.scale(-1).add(linConst(1)), ">="})
	case isIntType(ty):
		p.varTypes[name] = ty
		tightenIntTypeBounds(p.bx, name, ty)
	}
	return v
}

// load reads a tracked place, inventing a typed unknown when nothing is known.
func (p *prover) load(key, ty string) lin {
	if l, ok := p.env[key]; ok {
		return l
	}
	l := p.freshOf(ty)
	if root, field := splitPlace(key); !p.unstable[root] && !p.unstable[root+"."+field] {
		p.env[key] = l
	}
	return l
}

func numVal(ty TypeRef, l lin) symVal { return symVal{ty: ty, num: l, hasNum: true} }

// unknownOf is a value about which only the type is known.
func (p *prover) unknownOf(ty TypeRef) symVal {
	v := symVal{ty: ty}
	if scalarType(ty.Name) {
		v.num, v.hasNum = p.freshOf(ty.Name), true
	} else if ty.Name == "Array" && ty.ArrayLenName == "" {
		v.ln, v.hasLen = linConst(ty.ArrayLen), true
	} else if isSeqType(ty.Name) {
		v.ln, v.hasLen = p.freshOf(lenTy), true
	}
	return v
}

// readPlace reads a variable ("x") or a field of one ("x.f") of the given type.
func (p *prover) readPlace(place string, ty TypeRef) symVal {
	v := symVal{ty: ty}
	switch {
	case scalarType(ty.Name):
		v.num, v.hasNum = p.load(place, ty.Name), true
	case ty.Name == "Array" && ty.ArrayLenName == "":
		v.ln, v.hasLen = linConst(ty.ArrayLen), true
	case isSeqType(ty.Name):
		v.ln, v.hasLen = p.load("len("+place+")", lenTy), true
	case !strings.Contains(place, "."):
		if sd, ok := p.structDeclOf(ty); ok {
			v.flds = map[string]lin{}
			for _, f := range sd.Fields {
				if scalarType(f.Type.Name) {
					v.flds[f.Name] = p.load(place+"."+f.Name, f.Type.Name)
				} else if f.Type.Name == "Array" && f.Type.ArrayLenName == "" {
					v.flds["len("+f.Name+")"] = linConst(f.Type.ArrayLen)
				} else if isSeqType(f.Type.Name) {
					v.flds["len("+f.Name+")"] = p.load("len("+place+"."+f.Name+")", lenTy)
				}
			}
		}
	}
	return p.refState(v, place)
}

// storePlace overwrites a place with v, already converted to the place's type.
func (p *prover) storePlace(place string, v symVal) {
	p.dropPlace(place)
	if root, _ := splitPlace(place); p.unstable[root] || p.unstable[place] {
		return
	}
	if v.hasNum {
		p.env[place] = v.num
	}
	if v.hasLen {
		p.env["len("+place+")"] = v.ln
	}
	p.keepRefState(place, v)
	if strings.Contains(place, ".") {
		return
	}
	for f, l := range v.flds {
		if strings.HasPrefix(f, "len(") {
			p.env["len("+place+"."+f[4:]] = l
		} else {
			p.env[place+"."+f] = l
		}
	}
}

func (p *prover) linFitsIntType(l lin, dstTy string) bool {
	dlo, dhi, _, okD := intTypeBigBounds(dstTy)
	if !okD {
		return false
	}
	fits := func(low, high []share) bool {
		return proofcheck.Fits("+", numOf(l), proofcheck.Int(0), dstTy, aboveBig(l, dlo, low...).get(), belowBig(l, dhi, high...).get())
	}
	inBox := false
	if lo, hi, loInf, hiInf := p.bx.rng(l); !loInf && !hiInf && big.NewInt(lo).Cmp(dlo) >= 0 && big.NewInt(hi).Cmp(dhi) <= 0 {
		if inBox = true; fits(p.bx.lowest(l), p.bx.highest(l)) {
			return true
		}
	}
	r := newBigRanger(buildBigBox(p.bx, p.facts, p.varTypes), p.varTypes)
	lo, hi, loInf, hiInf := r.lin(l, 0)
	inBig := !loInf && !hiInf && lo.Cmp(dlo) >= 0 && hi.Cmp(dhi) <= 0
	p.rely(!inBox && !inBig || inBig && fits(r.lowest(l, 0), r.highest(l, 0)))
	return inBox || inBig
}

// toInt is l after conversion to integer type dst; a value that may not fit becomes unknown.
func (p *prover) toInt(l lin, src, dst string) lin {
	if src == dst || isWideningIntCast(src, dst) || p.linFitsIntType(l, dst) {
		return l
	}
	return p.freshOf(dst)
}

// convert is v after being stored in a place of type ty.
func (p *prover) convert(v symVal, ty TypeRef) symVal {
	if ty.Name == "" {
		v.cond = nil
		return v
	}
	out := symVal{ty: ty}
	if v.ty.Name == "Ref" {
		if ty.Name == "Ref" {
			out.held, out.lock = v.held, v.lock
		} else if p.structs[ty.Name] != nil {
			p.notModelled(p.npAt, fmt.Sprintf("a Ref is used here as a %s, which stops if it is nil or in use elsewhere", ty.Name), "copy its fields to a variable first")
		}
	}
	switch {
	case isIntType(ty.Name):
		if v.hasNum && scalarType(v.ty.Name) {
			out.num = p.toInt(v.num, v.ty.Name, ty.Name)
		} else {
			out.num = p.freshOf(ty.Name)
		}
		out.hasNum = true
	case ty.Name == "bool":
		switch {
		case v.hasNum && v.ty.Name == "bool":
			out.num = v.num
		case v.ty.Name == "bool":
			out.num = p.freshOf("bool")
		default:
			out.num = p.opaque() // an integer stored in a bool keeps its value
		}
		out.hasNum = true
	case ty.Name == "Array" && ty.ArrayLenName == "":
		out.ln = linConst(ty.ArrayLen)
		out.hasLen = true
	case isSeqType(ty.Name):
		if v.hasLen && v.ty.Name == ty.Name {
			out.ln = v.ln
		} else {
			out.ln = p.freshOf(lenTy)
		}
		out.hasLen = true
	default:
		sd, ok := p.structDeclOf(ty)
		if from, okF := p.structDeclOf(v.ty); ok && okF && from == sd {
			out.flds = v.flds
		}
	}
	return out
}

// flush turns what the finished expression made certain into ordinary facts.
func (p *prover) flush() { p.flushFrom(0, 0) }

// flushFrom does the same but keeps the first nl/nr entries pending for an enclosing expression.
func (p *prover) flushFrom(nl, nr int) {
	later, rng := p.later[nl:], p.laterRng[nr:]
	p.later, p.laterRng = p.later[:nl:nl], p.laterRng[:nr:nr]
	for _, c := range later {
		if c.op == "!=" {
			if lo, hi, li, hinf := p.bx.rng(c.L); !((!li && lo == 0) || (!hinf && hi == 0)) {
				continue
			}
		}
		if !p.bx.proves(c) {
			addFact(p.bx, &p.facts, c)
		}
	}
	for _, r := range rng {
		if len(p.ranged) < 256 && !r.L.isConst() {
			p.ranged = append(p.ranged, r)
		}
		p.tightenToType(r)
	}
}

// tightenToType bounds v from `a*v + k` fitting an integer type (a = 1 or -1).
func (p *prover) tightenToType(r rangedLin) {
	lo, hi, _, ok := intTypeBigBounds(r.ty)
	if !ok || len(r.L.c) != 1 {
		return
	}
	for v, a := range r.L.c {
		if a != 1 && a != -1 || isNIAAtom(v) {
			return
		}
		k := big.NewInt(r.L.k)
		min, max := new(big.Int).Sub(lo, k), new(big.Int).Sub(hi, k)
		if a == -1 {
			min, max = new(big.Int).Neg(max), new(big.Int).Neg(min)
		}
		low, high := typed(r.L, r.ty)
		if a == -1 {
			low, high = high, low
		}
		iv := p.bx.get(v)
		if min.IsInt64() && (iv.loInf || min.Int64() > iv.lo) {
			iv.lo, iv.loInf, iv.loWhy = min.Int64(), false, low
		}
		if max.IsInt64() && (iv.hiInf || max.Int64() < iv.hi) {
			iv.hi, iv.hiInf, iv.hiWhy = max.Int64(), false, high
		}
		p.bx[v] = iv
	}
}

func (p *prover) evalTop(e Expr) symVal {
	v := p.eval(e)
	p.flush()
	return v
}

// evalAll evaluates sibling expressions so that no result depends on their relative order.
func (p *prover) evalAll(es ...Expr) []symVal {
	vals := make([]symVal, len(es))
	effs := make([]*effects, len(es))
	learn, anyEff := 0, false
	for i, e := range es {
		if hasCall(e) {
			if p.learns(e) {
				learn++
			}
			effs[i] = p.exprEffects(e)
			anyEff = anyEff || effs[i] != nil
		}
	}
	if !anyEff && learn < 2 {
		for i, e := range es {
			vals[i] = p.eval(e)
		}
		return vals
	}
	base := p.save()
	states := make([]pstate, len(es))
	for i, e := range es {
		p.restore(base)
		for j, eff := range effs {
			if j != i {
				p.forget(eff)
			}
		}
		vals[i] = p.eval(e)
		states[i] = p.save()
	}
	p.restore(base)
	for _, eff := range effs {
		p.forget(eff)
	}
	for i, s := range states {
		p.facts = append(p.facts, s.facts[len(base.facts):]...)
		p.later = append(p.later, s.later[len(base.later):]...)
		p.laterRng = append(p.laterRng, s.laterRng[len(base.laterRng):]...)
		p.guards = append(p.guards, s.guards[len(base.guards):]...)
		p.incomplete = p.incomplete || s.incomplete
		p.unsure += s.unsure - base.unsure
		for _, o := range s.promised {
			if !slices.Contains(p.promised, o) {
				p.promised = append(p.promised, o)
			}
		}
		for v, iv := range s.bx {
			p.bx[v] = meet(p.bx.get(v), iv)
		}
	keys:
		for k, l := range s.env {
			if _, have := p.env[k]; have {
				continue
			}
			for j, eff := range effs {
				if j != i && p.hits(eff, k) {
					continue keys
				}
			}
			p.env[k] = l
		}
	}
	return vals
}

// learns reports whether evaluating e may add facts about values that existed before it.
func (p *prover) learns(e Expr) bool {
	found := false
	forEachExpr([]Stmt{&ExprStmt{Expr: e}}, func(in Expr) {
		if ce, ok := in.(*CallExpr); ok && (!isCBuiltin(ce.Callee) || ce.Callee == "assert" || p.funcs[ce.Callee] != nil) {
			found = true
		}
	})
	return found
}

func meet(a, b ival) ival {
	if !b.loInf && (a.loInf || b.lo > a.lo) {
		a.lo, a.loInf, a.loWhy = b.lo, false, b.loWhy
	}
	if !b.hiInf && (a.hiInf || b.hi < a.hi) {
		a.hi, a.hiInf, a.hiWhy = b.hi, false, b.hiWhy
	}
	return a
}

func (p *prover) eval(e Expr) symVal {
	if p.np != nil && e != nil {
		p.reach(e)
		p.npAt = e.ExprSpan()
	}
	switch x := e.(type) {
	case nil:
		return symVal{}
	case *IntLitExpr:
		if x.Unsigned {
			return symVal{ty: TypeRef{Name: "u64"}}
		}
		return numVal(TypeRef{Name: "i64"}, linConst(x.Val))
	case *BoolLitExpr:
		if x.Val {
			return numVal(TypeRef{Name: "bool"}, linConst(1))
		}
		return numVal(TypeRef{Name: "bool"}, linConst(0))
	case *StrLitExpr:
		return symVal{ty: TypeRef{Name: "str"}, ln: linConst(int64(len(x.Val))), hasLen: true}
	case *IdentExpr:
		if v := p.lookVar(x.Name); v != nil {
			return p.useWhole(x, ruleKey{Node: x}, p.readPlace(v.key, v.ty), x.Span)
		}
	case *FnLitExpr:
		p.captureRules(x)
		p.walkLit(x)
	case *FieldExpr:
		return p.useWhole(x, ruleKey{Node: x}, p.evalField(x), x.Span)
	case *IndexExpr:
		return p.evalIndex(x)
	case *SliceExpr:
		var base symVal
		if v := p.lookVar(x.Base); v != nil {
			base = p.readPlace(v.key, v.ty)
		}
		ends := p.evalAll(x.Lo, x.Hi)
		if t, ok := p.look(x.Base); p.np != nil && !(ok && (t.Name == "Slice" || t.Name == "Array" || t.Name == "str")) {
			p.notModelled(x.Span, "slicing this value is not understood by the prover", "assign it to a variable first")
		}
		lo, hi := ends[0], ends[1]
		if x.Lo == nil {
			lo = numVal(TypeRef{Name: "i64"}, linConst(0))
		}
		if x.Hi == nil {
			hi = symVal{num: base.ln, hasNum: base.hasLen}
		}
		return p.cut(p.typeOf(x, p.look), base, lo, hi)
	case *StructLitExpr:
		return p.evalStructLit(x)
	case *UnaryExpr:
		return p.evalUnary(x)
	case *BinaryExpr:
		switch x.Op {
		case "&&", "||", "==>":
			return p.evalLogic(x)
		case "==", "!=", "<", "<=", ">", ">=":
			return p.evalCompare(x)
		}
		return p.evalArith(x)
	case *CallExpr:
		return p.evalCall(x)
	}
	return p.unknownOf(p.typeOf(e, p.look))
}

func (p *prover) evalField(x *FieldExpr) symVal {
	if id, ok := x.X.(*IdentExpr); ok {
		if v := p.lookVar(id.Name); v != nil {
			if p.np != nil {
				p.stopRef(x, id, p.readPlace(v.key, v.ty), false)
			}
			return p.readPlace(v.key+"."+x.Field, p.typeOf(x, p.look))
		}
		if p.enums[id.Name] == nil {
			p.notModelled(x.Span, fmt.Sprintf("`%s` is not understood by the prover", formatExprShort(x)), "assign it to a variable first")
		}
		return p.unknownOf(p.typeOf(x, p.look))
	}
	base := p.eval(x.X)
	p.stopRef(x, x.X, base, false)
	ty := TypeRef{}
	if sd, ok := p.structDeclOf(base.ty); ok {
		for _, f := range sd.Fields {
			if f.Name == x.Field {
				ty = f.Type
			}
		}
	}
	if ty.Name == "" {
		ty = p.exprTypes[x]
	}
	if l, ok := base.flds[x.Field]; ok && scalarType(ty.Name) {
		return numVal(ty, l)
	}
	if l, ok := base.flds["len("+x.Field+")"]; ok && isSeqType(ty.Name) {
		return symVal{ty: ty, ln: l, hasLen: true}
	}
	return p.unknownOf(ty)
}

func (p *prover) evalStructLit(x *StructLitExpr) symVal {
	es := make([]Expr, len(x.Fields))
	for i, f := range x.Fields {
		es[i] = f.Value
	}
	vals := p.evalAll(es...)
	out := symVal{ty: TypeRef{Name: x.TypeName}}
	sd, ok := p.structs[x.TypeName]
	if !ok {
		p.notModelled(x.Span, "this value is not understood by the prover", "build it outside the `nopanic` function")
		return out
	}
	out.flds = map[string]lin{}
	tys := map[string]TypeRef{}
	for _, f := range sd.Fields {
		tys[f.Name] = f.Type
		if scalarType(f.Type.Name) {
			out.flds[f.Name] = linConst(0)
		} else if isSeqType(f.Type.Name) {
			out.flds["len("+f.Name+")"] = linConst(0)
		}
	}
	for i, f := range x.Fields {
		name := f.Name
		if name == "" && i < len(sd.Fields) {
			name = sd.Fields[i].Name
		}
		v := p.convert(vals[i], tys[name])
		if v.hasNum && scalarType(v.ty.Name) {
			out.flds[name] = v.num
		}
		if v.hasLen {
			out.flds["len("+name+")"] = v.ln
		} else {
			delete(out.flds, "len("+name+")")
		}
	}
	p.litRules(x, sd, out)
	return out
}

// freshBaseVal checks whether evaluating index/value arguments could have mutated `base`.
// If any later argument can write `base` (or unknown memory), drop length knowledge so we
// never elide bounds checks based on either a stale pre-mutation length OR a post-mutation
// length that might differ from a pinned base snapshot.
func (p *prover) freshBaseVal(base Expr, orig symVal, otherArgs ...Expr) symVal {
	if !orig.hasLen || len(otherArgs) == 0 {
		return orig
	}
	fx := p.effectsOf(func(s *effScan) {
		for _, a := range otherArgs {
			s.expr(a)
		}
	})
	if fx.all {
		orig.ln = lin{}
		orig.hasLen = false
		return orig
	}
	if place, _, ok := p.placeOf(base); ok {
		root, field := splitPlace(place)
		if fx.places[place] || fx.places[root] || (field != "" && fx.fields[field]) {
			orig.ln = lin{}
			orig.hasLen = false
			return orig
		}
		if l, has := p.env["len("+place+")"]; has {
			orig.ln = l
			orig.hasLen = true
		} else {
			orig.ln = lin{}
			orig.hasLen = false
		}
		return orig
	}
	if len(fx.places) > 0 || len(fx.fields) > 0 {
		orig.ln = lin{}
		orig.hasLen = false
	}
	return orig
}

func (p *prover) evalIndex(x *IndexExpr) symVal {
	base := x.BaseExpr
	if base == nil {
		base = &IdentExpr{Name: x.Base, Span: x.Span}
	}
	otherArgs := append([]Expr{x.Index}, x.Rest...)
	vals := p.evalAll(append([]Expr{base}, otherArgs...)...)
	baseVal := p.freshBaseVal(base, vals[0], otherArgs...)
	inside, sure := false, false
	if len(x.Rest) == 0 {
		inside, sure = p.checkIndex(baseVal, vals[1])
		if im := p.meaning.Indexes[x]; im != nil {
			p.markCheck(im.Check, inside, sure)
		}
	}
	p.stopUnless(inside, x, "may be out of range", addGuard)
	ty := p.typeOf(x, p.look)
	v := p.unknownOf(ty)
	if bt := baseVal.ty; v.hasNum && (bt.Name == "str" || (bt.Name == "Slice" && bt.DType == "u8")) {
		p.bx.tighten(cons{v.num, ">="})
		p.bx.tighten(cons{v.num.scale(-1).add(linConst(255)), ">="})
	}
	return p.assumeRule(v)
}

// checkIndex reports whether idx is certainly inside seq, and whether the checker confirms it;
// otherwise the access traps on a bad one.
func (p *prover) checkIndex(seq, idx symVal) (inside, confirmed bool) {
	return p.checkSimdRange(seq, idx, 1)
}

// checkSimdRange does the same for [idx .. idx+width-1].
func (p *prover) checkSimdRange(seq, idx symVal, width int64) (inside, confirmed bool) {
	if width <= 0 || !seq.hasLen || !idx.hasNum || (seq.ty.Name != "Slice" && seq.ty.Name != "Array" && seq.ty.Name != "str") || !isIntType(idx.ty.Name) {
		return false, false
	}
	low := cons{idx.num, ">="}
	d, ok := safeSubLin(seq.ln, idx.num)
	if !ok {
		return false, false
	}
	if d, ok = d.safeAdd(linConst(-width)); !ok {
		return false, false
	}
	high := cons{d, ">="}
	if lowWhy, ok := prove(p.bx, p.facts, low); ok {
		if highWhy, ok := prove(p.bx, p.facts, high); ok {
			return true, proofcheck.InBounds(numOf(idx.num), numOf(seq.ln), width, lowWhy.get(), highWhy.get())
		}
	}
	p.guards = append(p.guards, low, high)
	return false, false
}

func (p *prover) evalUnary(x *UnaryExpr) symVal {
	v := p.eval(x.X)
	if x.Op == "!" {
		out := symVal{ty: TypeRef{Name: "bool"}}
		if v.hasNum && v.ty.Name == "bool" {
			out.num, out.hasNum = negated(v.num, 1)
		}
		if c := condOf(v); c != nil {
			out.cond = &condVal{op: "!", a: c}
		}
		return out
	}
	if x.Op != "-" {
		return p.unknownOf(p.typeOf(x, p.look))
	}
	am := p.meaning.Arith[x]
	ty, safe, sure := "", false, false
	if am != nil && am.Mode == ArithChecked {
		ty = am.IntType
	} else if isIntType(v.ty.Name) {
		ty = v.ty.Name
	}
	if ty != "" && v.hasNum {
		safe, sure = checkUnaryNegSafe(p.bx, p.facts, p.varTypes, v.num, ty)
	}
	if am != nil && am.Mode == ArithChecked {
		p.markCheck(am.OverflowCheck, safe, sure)
	}
	p.stopArith(x, "-", v.ty, safe)
	if ty == "" {
		return p.unknownOf(v.ty)
	}
	if v.hasNum {
		if r, ok := negated(v.num, 0); ok && !isUnsignedInt(ty) {
			p.laterRng = append(p.laterRng, rangedLin{r, ty})
			return numVal(v.ty, r)
		}
	}
	return p.unknownOf(v.ty)
}

func isUnsignedInt(ty string) bool { return strings.HasPrefix(ty, "u") && isIntType(ty) }

func condOf(v symVal) *condVal {
	if v.cond != nil {
		return v.cond
	}
	if v.hasNum && v.ty.Name == "bool" {
		return &condVal{pos: []cons{{v.num.add(linConst(-1)), "=="}}, neg: []cons{{v.num, "=="}}, posOK: true, negOK: true}
	}
	return nil
}

func (p *prover) evalCompare(x *BinaryExpr) symVal {
	vals := p.evalAll(x.Left, x.Right)
	l, r := vals[0], vals[1]
	out := symVal{ty: TypeRef{Name: "bool"}, cond: p.nilCond(x)}
	if !l.hasNum || !r.hasNum || !scalarType(l.ty.Name) || !scalarType(r.ty.Name) {
		return out
	}
	env := map[string]lin{"l": l.num, "r": r.num}
	cmp := &BinaryExpr{Op: x.Op, Left: &IdentExpr{Name: "l"}, Right: &IdentExpr{Name: "r"}}
	c := &condVal{}
	c.pos, c.posOK = constraints(cmp, env)
	c.neg, c.negOK = negConstraints(cmp, env)
	if c.posOK || c.negOK {
		out.cond = c
	}
	return out
}

// evalLogic walks the right side as a branch taken only under the left side's outcome.
func (p *prover) evalLogic(x *BinaryExpr) symVal {
	out := symVal{ty: TypeRef{Name: "bool"}}
	nl, nr := len(p.later), len(p.laterRng)
	l := p.eval(x.Left)
	p.flushFrom(nl, nr)
	after := p.save()
	p.assume(condOf(l), x.Op != "||")
	eff := p.exprEffects(x.Right)
	if p.dead() {
		// The right side never runs: the result is the left side's outcome.
		p.restore(after)
		p.forget(eff)
		out.cond = condOf(l)
		if x.Op == "==>" && out.cond != nil {
			out.cond = &condVal{op: "!", a: out.cond}
		}
		return out
	}
	r := p.eval(x.Right)
	p.flushFrom(nl, nr)
	out.cond = &condVal{op: x.Op, a: condOf(l), b: condOf(r), mid: p.save()}
	p.restore(after)
	p.forget(eff)
	return out
}

// assume narrows the state to runs where c came out as truth; what is not certain is left out.
func (p *prover) assume(c *condVal, truth bool) {
	if c == nil {
		p.inexact()
		return
	}
	switch c.op {
	case "!":
		p.assume(c.a, !truth)
	case "&&", "||", "==>":
		if truth != (c.op == "&&") {
			p.inexact()
			return
		}
		p.restore(c.mid)
		p.assume(c.b, truth)
	default:
		p.learnNil(c, truth)
		cs, ok := c.pos, c.posOK
		if !truth {
			cs, ok = c.neg, c.negOK
		}
		if !ok {
			p.inexact()
			return
		}
		old := len(p.facts)
		for _, k := range cs {
			if !p.isInputLin(k.L) {
				p.unsure++
			}
			addFact(p.bx, &p.facts, k)
		}
		p.settlePromises(old, len(p.promised))
	}
}

// inexact notes that a condition on this path was not captured.
func (p *prover) inexact() {
	p.incomplete = true
	p.unsure++
}

// isInputLin reports whether l depends only on the function's inputs.
func (p *prover) isInputLin(l lin) bool {
	vs := map[string]bool{}
	collectBaseVars(l, vs)
	for v := range vs {
		if !p.inputs[v] {
			return false
		}
	}
	return true
}

func (p *prover) evalArith(x *BinaryExpr) symVal {
	vals := p.evalAll(x.Left, x.Right)
	l, r := vals[0], vals[1]
	am := p.meaning.Arith[x]
	ty := p.binType(x, l.ty, r.ty)
	if am != nil && am.IntType != "" && am.Mode == ArithChecked && x.Op != "<<" && x.Op != ">>" {
		ty = TypeRef{Name: am.IntType}
	}
	isInt := isIntType(ty.Name)
	a, b := l.num, r.num
	ok := isInt && l.hasNum && r.hasNum && isIntType(l.ty.Name) && isIntType(r.ty.Name)
	if x.Op == "<<" || x.Op == ">>" {
		p.stopShift(x, r)
	}
	switch x.Op {
	case "&":
		v := p.unknownOf(ty)
		if k, has := nonNegBitMask(x.Right); has && isInt {
			p.bx.tighten(cons{v.num, ">="})
			p.bx.tighten(cons{v.num.scale(-1).add(linConst(k)), ">="})
		} else if k, has := nonNegBitMask(x.Left); has && isInt {
			p.bx.tighten(cons{v.num, ">="})
			p.bx.tighten(cons{v.num.scale(-1).add(linConst(k)), ">="})
		}
		return v
	case ">>":
		if ok {
			if s, has := nonNegBitMask(x.Right); has && s < 64 {
				if res, done := p.shiftRight(a, s, l.ty.Name); done {
					return numVal(ty, res)
				}
			}
		}
		return p.unknownOf(ty)
	case "+", "-", "*", "/", "%":
	default:
		return p.unknownOf(ty)
	}
	// An operand converted to the operation's type keeps its value only when it fits.
	ok = ok && (isWideningIntCast(l.ty.Name, ty.Name) || p.linFitsIntType(a, ty.Name))
	ok = ok && (isWideningIntCast(r.ty.Name, ty.Name) || p.linFitsIntType(b, ty.Name))
	opTy := ""
	if isInt {
		opTy = ty.Name
	}
	if x.Op == "/" || x.Op == "%" {
		if ok && !(b.isConst() && b.k != 0) {
			if provesRel(p.bx, p.facts, cons{b, "=="}) && !p.dead() {
				p.fail(&Diagnostic{
					ErrorCode:     "E301_CONTRACT_VIOLATION",
					File:          p.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("division/modulo by zero in %q: divisor (%s) is provably 0", p.fn.Name, b.String()),
					SuggestedEdit: "guard the divisor with `if d != 0` or add a `requires d != 0` contract",
				})
			}
			p.later = append(p.later, cons{b, "!="})
			p.guards = append(p.guards, cons{b, "!="})
		}
		needSafe := p.np != nil || (p.checkMarks != nil && am != nil && am.Mode == ArithChecked && am.IntType == opTy)
		safe, sure := false, false
		if needSafe && ok {
			safe, sure = checkDivModSafe(p.bx, p.facts, p.varTypes, a, b, opTy)
		}
		if am != nil && am.Mode == ArithChecked && am.IntType == opTy {
			for _, chk := range am.Checks {
				p.markCheck(chk, safe, sure)
			}
		}
		p.stopArith(x, x.Op, ty, safe)
	} else {
		needSafe := p.np != nil || (p.checkMarks != nil && am != nil && am.Mode == ArithChecked && am.IntType == opTy)
		safe, sure := false, false
		if needSafe && ok {
			safe, sure = checkArithNoOverflow(p.bx, p.facts, p.varTypes, x.Op, a, b, opTy)
		}
		if am != nil && am.Mode == ArithChecked && am.IntType == opTy {
			p.markCheck(am.OverflowCheck, safe, sure)
		}
		p.stopArith(x, x.Op, ty, safe)
	}
	if ok {
		if res, okR := linearize(&BinaryExpr{Op: x.Op, Left: &IdentExpr{Name: "l"}, Right: &IdentExpr{Name: "r"}},
			map[string]lin{"l": a, "r": b}); okR {
			p.laterRng = append(p.laterRng, rangedLin{res, opTy})
			return numVal(ty, res)
		}
	}
	return p.unknownOf(ty)
}

// shiftRight models a >> s for a >= 0, where it equals division by 2^s.
func (p *prover) shiftRight(a lin, s int64, leftTy string) (lin, bool) {
	aNot, ok := prove(p.bx, p.facts, cons{a, ">="})
	if !ok {
		return lin{}, false
	}
	p.rely(confirms(cons{a, ">="}, aNot))
	is := func(v lin) (lin, bool) { // the checker must agree that v is a / 2^s
		p.rely(proofcheck.Result("/", numOf(a), proofcheck.Big(new(big.Int).Lsh(big.NewInt(1), uint(s))), numOf(v)))
		return v, true
	}
	if a.isConst() {
		return is(linConst(a.k >> uint(s)))
	}
	if s == 0 {
		return is(a)
	}
	if s <= 30 {
		return is(linVar(registerNIAAtom("div", a, linConst(int64(1)<<uint(s)))))
	}
	if leftTy != "u64" && !p.linFitsIntType(a, leftTy) {
		return lin{}, false
	}
	if s == 63 && leftTy != "u64" { // sure only for the prover: 2^63 does not fit the checker's step
		return is(linConst(0))
	}
	v := p.freshOf(lenTy)
	// v is a / 2^s. For s = 63 that number is too large to write down here, so nothing is confirmed.
	q := quotient{}
	if s < 63 {
		q = divide(a, linConst(int64(1)<<uint(s)), aNot, sum(linConst(int64(1)<<uint(s)-1)))
	}
	isQuo := func(goal lin, why *reason) lin {
		if s < 63 {
			name := registerNIAAtom("div", a, q.b)
			goal.why = joined(goal, v, way{is: linVar(name), why: why})
		}
		return goal
	}
	if d, ok := safeSubLin(a, v); ok { // a - q is (a - b*q - r) + r + (b-1)*q
		why := (*reason)(nil)
		if s < 63 {
			why = sumAs(func() proofcheck.Num { return numOf(a).Minus(proofcheck.Quo(numOf(a), numOf(q.b))) }, big.NewInt(1),
				one(q.most), one(q.rem), one(product(q.bPos, q.quo)))
		}
		learn(p.bx, &p.facts, cons{isQuo(d, why), ">="})
	}
	lo, hi, loInf, hiInf := p.bx.rng(a)
	if !loInf && lo >= 0 {
		least := lo >> uint(s)
		p.bx.narrow(cons{isQuo(v.add(linConst(-least)), q.atLeast(func() proofcheck.Num { return proofcheck.Int(least) }, p.bx.lowest(a)...)), ">="})
	}
	_, top := typed(a, leftTy)
	tops := []share{one(top)}
	max := int64(math.MaxInt64) >> uint(s)
	if leftTy == "u64" {
		max = int64(^uint64(0) >> uint(s))
	}
	if !hiInf && hi >= 0 && hi>>uint(s) < max {
		max, tops = hi>>uint(s), p.bx.highest(a)
	}
	p.bx.narrow(cons{isQuo(v.scale(-1).add(linConst(max)), q.atMost(func() proofcheck.Num { return proofcheck.Int(max) }, tops...)), ">="})
	return v, true
}

func (p *prover) fail(d *Diagnostic) {
	if p.diag == nil {
		p.diag = d
	}
}

func (p *prover) evalCall(x *CallExpr) symVal {
	kind, fn := p.resolveCallee(x, p.look)
	if kind == calleeBuiltin && x.Callee == "proof_assert" && len(x.Args) == 1 {
		p.proofAssert(x) // erased at run time: nothing in it is evaluated
		return numVal(TypeRef{Name: "i64"}, linConst(0))
	}
	if kind == calleeFunc && fn.Ghost {
		for _, a := range x.Args {
			p.never(nil, a.Expr)
		}
		return symVal{ty: fn.RetType}
	}
	es := make([]Expr, len(x.Args))
	for i, a := range x.Args {
		es[i] = a.Expr
	}
	vals := p.evalAll(es...)
	if p.diag != nil {
		return symVal{}
	}
	if kind == calleeUnknown {
		p.checkHidden(x, vals)
	}
	if kind == calleeCap || kind == calleeUnknown {
		p.endUnknown(x, kind)
	}
	switch kind {
	case calleeFunc:
		return p.userCall(x, fn, vals)
	case calleeBuiltin:
		return p.builtinCall(x, vals)
	case calleeCap:
		p.notModelled(x.Span, fmt.Sprintf("`%s` can stop the program", x.Callee), "call it outside the `nopanic` function and pass in the result")
	case calleeUnknown:
		p.notModelled(x.Span, fmt.Sprintf("`%s` may run any function, so it may stop", x.Callee), "call a `nopanic` function by name")
	}
	p.forget(p.effectsOf(func(s *effScan) { s.call(x) }))
	return p.unknownOf(p.typeOf(x, p.look))
}

func (p *prover) builtinCall(x *CallExpr, vals []symVal) symVal {
	ty := p.typeOf(x, p.look)
	p.stopBuiltin(x, vals)
	if v, done := p.builtinRules(x, vals, ty); done {
		return v
	}
	switch {
	case isIntType(x.Callee) && len(vals) == 1:
		if cm := p.meaning.Casts[x]; cm != nil {
			out := symVal{ty: TypeRef{Name: cm.DstType}, hasNum: true}
			if vals[0].hasNum && (cm.Mode == CastIntWidening || (cm.Mode == CastIntWrapping && p.linFitsIntType(vals[0].num, cm.DstType))) {
				out.num = vals[0].num
				return out
			}
			out.num = p.freshOf(cm.DstType)
			return out
		}
		return p.convert(vals[0], TypeRef{Name: x.Callee})
	case x.Callee == "len" && len(vals) == 1:
		if vals[0].hasLen {
			return numVal(TypeRef{Name: "i64"}, vals[0].ln)
		}
		return numVal(TypeRef{Name: "i64"}, p.freshOf(lenTy))
	case strings.HasPrefix(x.Callee, "make_slice_") && len(vals) == 1:
		if n := vals[0]; n.hasNum && isIntType(n.ty.Name) {
			p.later = append(p.later, cons{n.num, ">="}) // a negative size traps
			p.guards = append(p.guards, cons{n.num, ">="})
			return symVal{ty: ty, ln: n.num, hasLen: true}
		}
	case x.Callee == sliceLit:
		return symVal{ty: ty, ln: linConst(int64(len(vals))), hasLen: true}
	case x.Callee == arrayLit:
		if ty.ArrayLenName == "" {
			return symVal{ty: ty, ln: linConst(ty.ArrayLen), hasLen: true}
		}
	case x.Callee == zeroBuiltin:
		switch {
		case isIntType(ty.Name) || ty.Name == "bool":
			return numVal(ty, linConst(0))
		case ty.Name == "str" || ty.Name == "Slice" || ty.Name == "Map":
			return symVal{ty: ty, ln: linConst(0), hasLen: true}
		case ty.Name == "Array" && ty.ArrayLenName == "":
			return symVal{ty: ty, ln: linConst(ty.ArrayLen), hasLen: true}
		}
		if sd, ok := p.structDeclOf(ty); ok {
			out := symVal{ty: ty, flds: map[string]lin{}}
			for _, f := range sd.Fields {
				if scalarType(f.Type.Name) {
					out.flds[f.Name] = linConst(0)
				} else if f.Type.Name == "Array" {
					if f.Type.ArrayLenName == "" {
						out.flds["len("+f.Name+")"] = linConst(f.Type.ArrayLen)
					}
				} else if isSeqType(f.Type.Name) {
					out.flds["len("+f.Name+")"] = linConst(0)
				}
			}
			return out
		}
		return p.unknownOf(ty)
	case x.Callee == "append" && len(vals) == 2 && vals[0].hasLen:
		p.bx.tighten(cons{vals[0].ln, ">="})
		return symVal{ty: ty, ln: p.oneLonger(vals[0].ln), hasLen: true}
	case (x.Callee == "str_to_bytes" || x.Callee == "bytes_to_str") && len(vals) == 1 && vals[0].hasLen:
		return symVal{ty: ty, ln: vals[0].ln, hasLen: true}
	case x.Callee == "new" && len(vals) == 1:
		out := p.convert(vals[0], vals[0].ty)
		out.ty, out.held, out.lock = ty, true, lockWrite
		return out
	case x.Callee == "assert" && len(vals) >= 1:
		p.flush()
		p.assume(condOf(vals[0]), true)
	case x.Callee == "push" && len(vals) == 2:
		baseVal := p.freshBaseVal(x.Args[0].Expr, vals[0], x.Args[1].Expr)
		p.forget(p.effectsOf(func(s *effScan) { s.call(x) }))
		if place, _, ok := p.placeOf(x.Args[0].Expr); ok && baseVal.hasLen {
			p.storePlace(place, symVal{ln: p.oneLonger(baseVal.ln), hasLen: true})
		}
		return p.unknownOf(ty)
	case isSimdBuiltin(x.Callee):
		if im := p.meaning.Indexes[x]; im != nil && im.Width > 0 {
			var other []Expr
			for i := 1; i < len(x.Args); i++ {
				other = append(other, x.Args[i].Expr)
			}
			inside, sure := false, false
			if len(vals) >= 2 && len(x.Args) >= 2 {
				baseVal := p.freshBaseVal(x.Args[0].Expr, vals[0], other...)
				inside, sure = p.checkSimdRange(baseVal, vals[1], int64(im.Width))
			}
			p.markCheck(im.Check, inside, sure)
			p.forget(p.effectsOf(func(s *effScan) { s.call(x) }))
			if isSimdStoreBuiltin(x.Callee) {
				return numVal(TypeRef{Name: "i64"}, linConst(0))
			}
			return p.unknownOf(ty)
		}
		switch x.Callee {
		case "simd_ctz_u32", "simd_popcount_u32":
			v := p.unknownOf(TypeRef{Name: "i64"})
			p.bx.tighten(cons{v.num, ">="})
			p.bx.tighten(cons{v.num.scale(-1).add(linConst(32)), ">="})
			return v
		case "simd_sum_u8x16":
			v := p.unknownOf(TypeRef{Name: "i64"})
			p.bx.tighten(cons{v.num, ">="})
			p.bx.tighten(cons{v.num.scale(-1).add(linConst(4080)), ">="})
			return v
		case "simd_sum_u8x32":
			v := p.unknownOf(TypeRef{Name: "i64"})
			p.bx.tighten(cons{v.num, ">="})
			p.bx.tighten(cons{v.num.scale(-1).add(linConst(8160)), ">="})
			return v
		case "simd_dot_i8x16":
			v := p.unknownOf(TypeRef{Name: "i32"})
			p.bx.tighten(cons{v.num.add(linConst(262144)), ">="})
			p.bx.tighten(cons{v.num.scale(-1).add(linConst(262144)), ">="})
			return v
		}
		return p.unknownOf(ty)
	}
	p.forget(p.effectsOf(func(s *effScan) { s.call(x) }))
	v := p.unknownOf(ty)
	switch {
	case x.Callee == "str_slice" && len(vals) == 3:
		return p.cut(ty, vals[0], vals[1], vals[2])
	case x.Callee == "str_find" && len(vals) == 2 && vals[0].hasLen:
		p.found(v.num, vals[0].ln, vals[1])
	case x.Callee == "str_byte":
		p.bx.tighten(cons{v.num, ">="})
		p.bx.tighten(cons{v.num.scale(-1).add(linConst(255)), ">="})
	}
	if c := p.nilCond(x); c != nil && v.hasNum {
		is := condOf(v)
		c.pos, c.neg, c.posOK, c.negOK = is.pos, is.neg, true, true
		v.cond = c
	}
	return v
}

// found: at = str_find(s, sub) is -1 or a place in s, whose length is ln. Only an empty sub can be found at len(s).
func (p *prover) found(at, ln lin, sub symVal) {
	last := linConst(0)
	if sub.hasLen && provesRel(p.bx, p.facts, cons{sub.ln.add(linConst(-1)), ">="}) {
		last = linConst(-1)
	}
	p.bx.tighten(cons{at.add(linConst(1)), ">="})
	if room, ok := ln.safeAdd(last); ok {
		if room, ok = room.safeAdd(at.scale(-1)); ok {
			addFact(p.bx, &p.facts, cons{room, ">="})
		}
	}
}

// cut is base[lo:hi]. The program moves an end that lies outside to the nearest place inside.
func (p *prover) cut(ty TypeRef, base, lo, hi symVal) symVal {
	out := p.unknownOf(ty)
	if !base.hasLen || !out.hasLen {
		return out
	}
	atLeast0 := func(a, b lin) (lin, bool) { // a - b >= 0, also for the separate checker
		d, ok := safeSubLin(a, b)
		if ok {
			_, ok = proveSure(p.bx, p.facts, cons{d, ">="})
		}
		return d, ok
	}
	if lo.hasNum && hi.hasNum {
		if n, ok := atLeast0(hi.num, lo.num); ok {
			_, low := atLeast0(lo.num, linConst(0))
			_, high := atLeast0(base.ln, hi.num)
			if low && high {
				out.ln = n
				return out
			}
			if d, ok := safeSubLin(n, out.ln); ok {
				addFact(p.bx, &p.facts, cons{d, ">="})
			}
		}
	}
	if d, ok := safeSubLin(base.ln, out.ln); ok {
		addFact(p.bx, &p.facts, cons{d, ">="})
	}
	return out
}

// oneLonger is the length after one more element. A length's linear form may hold a constant
// near the i64 limit next to a negative variable, so the sum can leave the range.
func (p *prover) oneLonger(ln lin) lin {
	if n, ok := ln.safeAdd(linConst(1)); ok {
		return n
	}
	n := p.freshOf(lenTy)
	p.bx.tighten(cons{n.add(linConst(-1)), ">="})
	return n
}

// placeOf names the tracked place an expression denotes: a variable or a field of one.
func (p *prover) placeOf(e Expr) (string, TypeRef, bool) {
	switch x := e.(type) {
	case *IdentExpr:
		if v := p.lookVar(x.Name); v != nil {
			return v.key, v.ty, true
		}
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			if v := p.lookVar(id.Name); v != nil {
				return v.key + "." + x.Field, p.typeOf(x, p.look), true
			}
		}
	}
	return "", TypeRef{}, false
}

// bindArg records v as parameter (or result) `name` in a contract environment.
func (p *prover) bindArg(env map[string]lin, name string, v symVal) {
	if scalarType(v.ty.Name) {
		if !v.hasNum {
			v.num = p.freshOf(v.ty.Name)
		}
		env[name] = v.num
		return
	}
	if isSeqType(v.ty.Name) {
		if !v.hasLen {
			v.ln = p.freshOf(lenTy)
		}
		env["len("+name+")"] = v.ln
		return
	}
	sd, ok := p.structDeclOf(v.ty)
	if !ok {
		return
	}
	for _, f := range sd.Fields {
		if scalarType(f.Type.Name) {
			l, has := v.flds[f.Name]
			if !has {
				l = p.freshOf(f.Type.Name)
			}
			env[name+"."+f.Name] = l
		} else if isSeqType(f.Type.Name) {
			l, has := v.flds["len("+f.Name+")"]
			if !has {
				l = p.freshOf(lenTy)
			}
			env["len("+name+"."+f.Name+")"] = l
		}
	}
}

func sameType(a, b TypeRef) bool {
	return a.Name == b.Name && a.DType == b.DType && a.ArrayLen == b.ArrayLen
}

// userCall checks the callee's requires, applies its writes, and uses its checked ensures.
func (p *prover) userCall(x *CallExpr, fn *FnDecl, vals []symVal) symVal {
	pre := map[string]lin{}
	for i, prm := range fn.Params {
		if !prm.Ghost {
			p.bindArg(pre, prm.Name, p.convert(vals[i], prm.Type))
		}
	}
	p.stopCall(x, fn, vals, pre)
	p.checkCall(x, fn, pre)
	if p.diag != nil {
		return symVal{}
	}
	eff := p.effectsOf(func(s *effScan) { s.call(x) })
	p.forget(eff)
	for _, a := range x.Args {
		if a.Mode == ModeMut {
			p.aroundRules(a.Expr, x.Span)
		}
	}
	post := cloneEnv(pre)
	for k, l := range pre {
		post["old:"+k] = l
	}
	for i, prm := range fn.Params {
		lent := prm.Mode == ModeMut || x.Args[i].Mode == ModeMut
		if prm.Ghost || (!lent && prm.Type.Name != "Ref") {
			continue
		}
		place, pty, isPlace := p.placeOf(x.Args[i].Expr)
		sd, isStruct := p.structDeclOf(prm.Type)
		asd, argStruct := p.structDeclOf(pty)
		after := symVal{ty: prm.Type}
		switch {
		case isPlace && isStruct && argStruct && sd == asd:
			if lent {
				p.applySummary(fn, prm, sd, place, pre)
			}
			after = p.readPlace(place, pty)
			if lent {
				p.assumeRule(after)
			}
			after.ty = prm.Type
		case isPlace && !isStruct && sameType(pty, prm.Type):
			after = p.readPlace(place, pty)
		case !lent:
			after.flds = map[string]lin{}
			for f, l := range vals[i].flds {
				if _, name := splitPlace("x." + strings.TrimSuffix(strings.TrimPrefix(f, "len("), ")")); !eff.all && !eff.fields[name] {
					after.flds[f] = l
				}
			}
		}
		p.bindArg(post, prm.Name, after)
	}
	var res symVal
	if len(fn.RetTypes) > 0 {
		for i, t := range fn.RetTypes {
			r := p.newResult(t)
			p.bindArg(post, fmt.Sprintf("r%d", i), r)
			res.parts = append(res.parts, r)
		}
	} else {
		res = p.newResult(fn.RetType)
		p.bindArg(post, "result", res)
	}
	if fn == p.fn || p.lit != nil && fn == p.around {
		return res
	}
	p.usePromises(fn, post)
	return res
}

// newResult is a value that a call returned: nothing is known of it but its type and its rule.
func (p *prover) newResult(ty TypeRef) symVal {
	res := p.unknownOf(ty)
	if sd, ok := p.structDeclOf(ty); ok {
		tmp := map[string]lin{}
		p.bindArg(tmp, "r", symVal{ty: ty})
		res.flds = map[string]lin{}
		for _, f := range sd.Fields {
			if l, ok := tmp["r."+f.Name]; ok {
				res.flds[f.Name] = l
			}
			if l, ok := tmp["len(r."+f.Name+")"]; ok {
				res.flds["len("+f.Name+")"] = l
			}
		}
		p.assumeRule(res)
	}
	return res
}

// applySummary uses the exact final field values computed when fn itself was walked.
func (p *prover) applySummary(fn *FnDecl, prm Param, sd *StructDecl, place string, pre map[string]lin) {
	if strings.Contains(place, ".") || p.unstable[place] {
		return
	}
	for _, f := range sd.Fields {
		if l, ok := p.fieldSummaries[fn.Name][prm.Name+"."+f.Name]; ok {
			if r, ok := substLin(l, pre); ok {
				p.env[place+"."+f.Name] = r
			}
		}
	}
}

func (p *prover) ghostsOf(fn *FnDecl) map[string]bool {
	if p.ghostCache == nil {
		p.ghostCache = map[*FnDecl]map[string]bool{}
	}
	g, ok := p.ghostCache[fn]
	if !ok {
		g = collectFnGhostVars(fn)
		p.ghostCache[fn] = g
	}
	return g
}

// clauseChecked reports whether the C backend checks a requires/ensures clause of fn at run time.
func (p *prover) clauseChecked(e Expr, fn *FnDecl) bool {
	return fn.ExternABI == "" && !isSpecOnlyExpr(e) && !exprHasGhostRef(e, p.funcs, p.ghostsOf(fn))
}

func clauseLook(fn *FnDecl) typeLookup {
	return func(name string) (TypeRef, bool) {
		for _, prm := range fn.Params {
			if prm.Name == name {
				return prm.Type, true
			}
		}
		if name == "result" {
			return fn.RetType, true
		}
		for i, t := range fn.RetTypes {
			if name == fmt.Sprintf("r%d", i) {
				return t, true
			}
		}
		return TypeRef{}, false
	}
}

// clauseFacts are the constraints a clause states, only when all of it is understood and checked.
func (p *prover) clauseFacts(e Expr, fn *FnDecl, env map[string]lin) ([]cons, bool) {
	if !p.clauseChecked(e, fn) || !p.exactInMath(e, clauseLook(fn)) {
		return nil, false
	}
	return constraintsNil(e, env)
}

// constraintsNil is constraints, except that a nil test in a conjunction is understood as "no number".
func constraintsNil(e Expr, env map[string]lin) ([]cons, bool) {
	in := e
	if u, ok := in.(*UnaryExpr); ok && u.Op == "!" {
		in = u.X
	}
	if ce, ok := in.(*CallExpr); ok && ce.Callee == "is_nil" && len(ce.Args) == 1 {
		return nil, true
	}
	if b, ok := e.(*BinaryExpr); ok && b.Op == "&&" {
		l, ok1 := constraintsNil(b.Left, env)
		r, ok2 := constraintsNil(b.Right, env)
		return append(l, r...), ok1 && ok2
	}
	return constraints(e, env)
}

// exactInMath reports whether e means the same over mathematical integers as it does in C,
// given that its arithmetic does not trap.
func (p *prover) exactInMath(e Expr, look typeLookup) bool {
	switch x := e.(type) {
	case *UnaryExpr:
		return p.exactInMath(x.X, look) && !(x.Op == "-" && isUnsignedInt(p.typeOf(x.X, look).Name))
	case *BinaryExpr:
		if !p.exactInMath(x.Left, look) || !p.exactInMath(x.Right, look) {
			return false
		}
		switch x.Op {
		case "+", "-", "*", "/", "%":
			ty := p.typeOf(x, look).Name
			return p.keepsValue(x.Left, ty, look) && p.keepsValue(x.Right, ty, look)
		}
	case *CallExpr:
		if p.funcs[x.Callee] != nil {
			return false
		}
		for _, a := range x.Args {
			if !p.exactInMath(a.Expr, look) {
				return false
			}
		}
	}
	return true
}

func (p *prover) keepsValue(e Expr, ty string, look typeLookup) bool {
	if lit, ok := e.(*IntLitExpr); ok && !lit.Unsigned {
		return intLitFitsType(lit.Val, ty)
	}
	return isWideningIntCast(p.typeOf(e, look).Name, ty)
}

// sure records in p.doubts a proof that the checker does not confirm; it returns proven unchanged.
func (p *prover) sure(proven, confirmed bool) bool {
	if proven && !confirmed {
		p.doubts++
	}
	return proven
}

// clauseArithOK is clauseArithSafe for a clause that removes no check by itself.
func (p *prover) clauseArithOK(e Expr, env map[string]lin, look typeLookup, bx box, facts []cons) bool {
	doubts := p.doubts
	ok := p.clauseArithSafe(e, env, look, bx, facts)
	p.doubts = doubts
	return ok
}

// clauseArithSafe reports whether evaluating a clause at this point can never trap.
func (p *prover) clauseArithSafe(e Expr, env map[string]lin, look typeLookup, bx box, facts []cons) bool {
	switch x := e.(type) {
	case *UnaryExpr:
		if !p.clauseArithSafe(x.X, env, look, bx, facts) {
			return false
		}
		if x.Op == "-" {
			if _, ok := x.X.(*IntLitExpr); ok {
				return true
			}
			l, ok := linearize(x.X, env)
			return ok && p.sure(checkUnaryNegSafe(bx, facts, p.varTypes, l, p.typeOf(x.X, look).Name))
		}
	case *BinaryExpr:
		if !p.clauseArithSafe(x.Left, env, look, bx, facts) {
			return false
		}
		switch x.Op {
		case "&&", "||", "==>":
			cs, ok := constraints(x.Left, env)
			if x.Op == "||" {
				cs, ok = negConstraints(x.Left, env)
			}
			if ok {
				bx, facts = cloneBox(bx), cloneFacts(facts)
				for _, c := range cs {
					addFact(bx, &facts, c)
				}
				if why, never := contradiction(bx, facts); never {
					return p.sure(true, proofcheck.Impossible(why.get()))
				}
			}
		}
		if !p.clauseArithSafe(x.Right, env, look, bx, facts) {
			return false
		}
		switch x.Op {
		case "+", "-", "*", "/", "%":
			a, ok1 := linearize(x.Left, env)
			b, ok2 := linearize(x.Right, env)
			ty := p.typeOf(x, look).Name
			if !ok1 || !ok2 || !isIntType(ty) {
				return false
			}
			if x.Op == "/" || x.Op == "%" {
				return p.sure(checkDivModSafe(bx, facts, p.varTypes, a, b, ty))
			}
			if p.sure(checkArithNoOverflow(bx, facts, p.varTypes, x.Op, a, b, ty)) {
				return true
			}
			res, ok := linearize(x, env)
			return ok && p.sure(p.knownInRange(res, ty, bx, facts))
		}
	case *CallExpr:
		for _, a := range x.Args {
			if !p.clauseArithSafe(a.Expr, env, look, bx, facts) {
				return false
			}
		}
	}
	return true
}

// knownInRange uses results the program itself already computed without trapping:
// l is in range when it lies between two such values of the same type.
func (p *prover) knownInRange(l lin, ty string, bx box, facts []cons) (proven, confirmed bool) {
	tlo, thi, _, ok := intTypeBigBounds(ty)
	if !ok {
		return false, false
	}
	fits := func(low, high *reason) (bool, bool) {
		return true, proofcheck.Fits("+", numOf(l), proofcheck.Int(0), ty, low.get(), high.get())
	}
	var low, high *reason
	lo, hi := false, false
	for _, r := range p.ranged {
		if r.ty != ty {
			continue
		}
		least, most := typed(r.L, ty)
		if linEqual(r.L, l) {
			return fits(least, most)
		}
		if !hi {
			if d, ok := safeSubLin(r.L, l); ok {
				var why *reason
				why, hi = prove(bx, facts, cons{d, ">="})
				high = belowBig(l, thi, one(why), one(most))
			}
		}
		if !lo {
			if d, ok := safeSubLin(l, r.L); ok {
				var why *reason
				why, lo = prove(bx, facts, cons{d, ">="})
				low = aboveBig(l, tlo, one(why), one(least))
			}
		}
	}
	if lo && hi {
		return fits(low, high)
	}
	if !lo && !hi {
		return false, false
	}
	r := newBigRanger(buildBigBox(bx, facts, p.varTypes), p.varTypes)
	blo, bhi, loInf, hiInf := r.lin(l, 0)
	if !lo {
		if loInf || blo.Cmp(tlo) < 0 {
			return false, false
		}
		low = aboveBig(l, tlo, r.lowest(l, 0)...)
	}
	if !hi {
		if hiInf || bhi.Cmp(thi) > 0 {
			return false, false
		}
		high = belowBig(l, thi, r.highest(l, 0)...)
	}
	return fits(low, high)
}

func joinCons(cs []cons) string {
	parts := make([]string, len(cs))
	for i, c := range cs {
		parts[i] = c.L.String() + " " + c.op + " 0"
	}
	return strings.Join(parts, " && ")
}

// notLinear marks a requires that is not about whole numbers only; settleUnread may still prove it.
const notLinear = "outside the built-in prover: tested at run time"

// checkCall records whether each requires of the callee holds for these arguments.
func (p *prover) checkCall(x *CallExpr, callee *FnDecl, pre map[string]lin) {
	for _, ct := range callee.Contracts {
		if ct.Kind != "requires" && ct.Kind != "preserves" {
			continue
		}
		ob := Obligation{Fn: p.fn.Name, Kind: ct.Kind, Callee: callee.Name, Line: x.Span.Line, Col: x.Span.Col, Claim: claimOf(ct.Expr), Status: "unknown"}
		if !p.clauseChecked(ct.Expr, callee) && callee.ExternABI == "" {
			ob.Formula, ob.Status, ob.Solver = "tier2-spec (requires --viper)", "tier2_pending", "tier2-pending"
			p.obs = append(p.obs, ob)
			continue
		}
		cs, ok := constraints(ct.Expr, pre)
		if !ok { // mentions dims/floats: left to the runtime check
			ob.Formula = notLinear
			p.obs = append(p.obs, ob)
			continue
		}
		look := clauseLook(callee)
		ok = p.exactInMath(ct.Expr, look)
		ob.Formula = joinCons(cs)
		proven := ok
		for _, c := range cs {
			if ok && refutesRel(p.bx, p.facts, c) && !p.dead() {
				p.fail(&Diagnostic{
					ErrorCode:     "E301_CONTRACT_VIOLATION",
					File:          p.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("call to %q always violates its precondition (%s %s 0)", callee.Name, c.L.String(), c.op),
					SuggestedEdit: fmt.Sprintf("pass arguments satisfying the `requires` of %q", callee.Name),
				})
				return
			}
			proven = proven && provesRel(p.bx, p.facts, c)
		}
		if proven {
			ob.Status = "proven"
			if !p.clauseArithOK(ct.Expr, pre, look, p.bx, p.facts) {
				ob.Formula += mayTrapNote
			}
		} else if ok && ct.Kind == "requires" && p.clauseChecked(ct.Expr, callee) {
			p.later = append(p.later, cs...) // the callee's own check traps otherwise
			p.guards = append(p.guards, cs...)
		}
		p.obs = append(p.obs, ob)
	}
}

// viewEnv maps the names visible at scope depth n to their current values, for contract clauses.
func (p *prover) viewEnv(e Expr, n int) map[string]lin {
	saved := p.scopes
	p.scopes = p.scopes[:n]
	defer func() { p.scopes = saved }()
	out := map[string]lin{}
	names := map[string]bool{}
	forEachExpr([]Stmt{&ExprStmt{Expr: e}}, func(in Expr) {
		switch x := in.(type) {
		case *IdentExpr:
			names[x.Name] = true
		case *IndexExpr:
			names[x.Base] = true
		case *SliceExpr:
			names[x.Base] = true
		}
	})
	sorted := make([]string, 0, len(names))
	for nm := range names {
		sorted = append(sorted, nm)
	}
	sort.Strings(sorted)
	for _, nm := range sorted {
		v := p.lookVar(nm)
		if v == nil {
			continue
		}
		p.bindArg(out, nm, p.readPlace(v.key, v.ty))
		if v.isParam {
			entry := map[string]lin{}
			p.bindArg(entry, nm, symVal{ty: v.ty})
			for k := range entry {
				out["old:"+k] = linVar(k)
			}
		}
	}
	return out
}

// ghostPromise lists what e, code for provers only, has to keep: only --viper reads such code.
func (p *prover) ghostPromise(e Expr) {
	x, ok := e.(*CallExpr)
	if !ok || p.np != nil {
		return
	}
	add := func(kind, callee string, claim Expr) {
		p.obs = append(p.obs, Obligation{Fn: p.fn.Name, Kind: kind, Callee: callee, Line: x.Span.Line, Col: x.Span.Col, Claim: claimOf(claim),
			Formula: "ghost code (requires --viper)", Status: "tier2_pending", Solver: "tier2-pending"})
	}
	if x.Callee == "proof_assert" && len(x.Args) == 1 {
		add("assert", "", x.Args[0].Expr)
		return
	}
	fn := p.funcs[x.Callee]
	if fn == nil {
		return
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" || ct.Kind == "preserves" {
			add(ct.Kind, fn.Name, ct.Expr)
		}
	}
}

func (p *prover) proofAssert(x *CallExpr) {
	arg := x.Args[0].Expr
	ob := Obligation{Fn: p.fn.Name, Kind: "assert", Line: x.Span.Line, Col: x.Span.Col, Claim: claimOf(arg), Status: "unknown"}
	if p.isSpecOrGhost(arg) {
		ob.Formula, ob.Status, ob.Solver = "tier2-spec (requires --viper)", "tier2_pending", "tier2-pending"
		p.obs = append(p.obs, ob)
		return
	}
	env := p.viewEnv(arg, len(p.scopes))
	cs, ok := constraints(arg, env)
	ok = ok && p.exactInMath(arg, p.look)
	if !ok {
		p.fail(&Diagnostic{ErrorCode: "E301_CONTRACT_VIOLATION", File: p.file, Span: x.Span,
			Message: fmt.Sprintf("proof_assert failed in %q: condition outside decidable linear core", p.fn.Name)})
		p.obs = append(p.obs, ob)
		return
	}
	ob.Formula = joinCons(cs)
	for i, c := range cs {
		// The program does not test this clause, so what follows from it rests on its proof.
		if cs[i].L.why, ok = prove(p.bx, p.facts, c); !ok {
			p.fail(&Diagnostic{ErrorCode: "E301_CONTRACT_VIOLATION", File: p.file, Span: x.Span,
				Message: fmt.Sprintf("proof_assert failed in %q: cannot prove (%s)", p.fn.Name, ob.Formula)})
			p.obs = append(p.obs, ob)
			return
		}
	}
	for _, c := range cs {
		learn(p.bx, &p.facts, c)
	}
	ob.Status = "proven" // erased at run time, so its own arithmetic cannot trap
	p.obs = append(p.obs, ob)
}
