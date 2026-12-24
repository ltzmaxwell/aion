package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Functions used as values: the bodies of inline functions, and promises that a value hides from
// whoever calls it.

// walkLit judges the body of an inline function where it is made. When it will run is not known, so
// only captured copies keep their value. Its results count for the function around it.
func (p *prover) walkLit(fl *FnLitExpr) {
	if p.noLits || p.diag != nil || p.np != nil && p.np.ends == nil {
		return
	}
	outer := *p
	defer func() {
		obs, hidden, diag, fresh := p.obs, p.hidden, p.diag, p.fresh
		*p = outer
		p.obs, p.hidden, p.diag, p.fresh = obs, hidden, diag, fresh
	}()
	// Its run-time checks all stay, so what is proven about it here is not recorded.
	p.checkMarks = nil
	fn := &FnDecl{Name: p.fn.Name, File: p.fn.File, Params: fl.Params, RetType: fl.RetType, Body: fl.Body, Span: fl.Span, EndSpan: fl.Span}
	if p.lit == nil {
		p.around = p.fn
	}
	p.fn, p.lit = fn, fl
	p.ghostVars = collectFnGhostVars(fn)
	for n := range outer.ghostVars {
		p.ghostVars[n] = true
	}
	w := p.beginLitEnds(fn)
	p.beginLit(fl, &outer)
	s := &effScan{p: p, eff: noEffects(), outer: p.outer, deferred: noEffects()}
	s.stmts(fl.Body)
	p.deferEff = p.spread(s.deferred)

	open := p.litClauses(fn, fl)
	ended := p.walkScoped(fl.Body)
	if p.diag == nil && !ended && !p.dead() {
		if isVoidFn(fn) {
			p.addReturn(nil)
		} else {
			p.hasUnknownRet = true
		}
	}
	if p.diag == nil {
		p.obs = append(p.obs, open...)
		p.judgeEnsures(fn)
	}
	if w != nil {
		w.endLit(outer.np.ends, p.diag)
		p.diag = nil // the walk of the obligations reports it
	}
}

// beginLit sets the state in which the body starts: copies of what it captured by value, and
// nothing about its parameters or about variables and objects that others may change.
func (p *prover) beginLit(fl *FnLitExpr, outer *prover) {
	type captured struct {
		ci  CaptureInfo
		v   *pvar
		val symVal
	}
	var caps []captured
	lost := len(fl.Contracts) > 0 // its `requires` is not used: no caller is asked for it
	for _, ci := range fl.Captures {
		c := captured{ci: ci, v: p.lookVar(ci.Name)}
		if c.v != nil && !ci.ByRef {
			c.val = p.readPlace(c.v.key, c.v.ty)
		}
		lost = lost || ci.ByRef || ci.Ty.Name == "Ref"
		caps = append(caps, c)
	}
	p.later, p.laterRng, p.guards = nil, nil, nil
	p.bx, p.facts = cloneBox(p.bx), p.facts[:len(p.facts):len(p.facts)]
	p.env, p.unstable, p.inputs = map[string]lin{}, map[string]bool{}, map[string]bool{}
	p.returns, p.hasUnknownRet, p.jumps, p.withEnds = nil, false, nil, nil
	p.exitSpan = fl.Span
	p.incomplete, p.unsure = outer.incomplete || lost, 1
	p.scopes = nil
	p.pushScope()
	for _, c := range caps {
		if c.v == nil {
			p.declare(c.ci.Name, c.ci.Ty)
			continue
		}
		v := p.declare(c.ci.Name, c.v.ty)
		if c.ci.ByRef {
			continue
		}
		if c.v.ty.Name == "Ref" {
			c.val.flds, c.val.lock = nil, 0
		}
		p.storePlace(v.key, c.val)
	}
	for _, prm := range fl.Params {
		v := p.declare(prm.Name, prm.Type)
		p.nameInput(v)
		p.assumeRule(p.readPlace(v.key, v.ty)) // a struct keeps its rule wherever it is passed whole
	}
}

// nameInput gives a number parameter an unknown value that errors can show by its own name: a key
// is used once in a function, so no other value has it.
func (p *prover) nameInput(v *pvar) {
	l := linVar(v.key)
	switch {
	case v.ty.Name == "bool":
		p.bx.tighten(cons{l, ">="})
		p.bx.tighten(cons{l.scale(-1).add(linConst(1)), ">="})
	case isIntType(v.ty.Name):
		p.varTypes[v.key] = v.ty.Name
		tightenIntTypeBounds(p.bx, v.key, v.ty.Name)
	default:
		return
	}
	p.env[v.key] = l
}

// litClauses lists the promises written on the inline function itself: `requires` is asked of
// nobody, and only an `ensures` about its own parameters and result is left for judgeEnsures.
func (p *prover) litClauses(fn *FnDecl, fl *FnLitExpr) (open []Obligation) {
	if p.np != nil {
		return nil
	}
	own := map[string]bool{"result": true}
	for _, prm := range fl.Params {
		own[prm.Name] = true
	}
	for _, ct := range fl.Contracts {
		if ct.Kind != "ensures" {
			continue // listed by the checker, which sees where the value goes
		}
		plain := !exprHasOld(ct.Expr)
		visitExpr(ct.Expr, func(e Expr) {
			if n := exprBaseName(e); n != "" && !own[n] {
				plain = false
			}
		}, nil)
		if plain {
			fn.Contracts = append(fn.Contracts, ct)
			continue
		}
		open = append(open, Obligation{Fn: fn.Name, Kind: ct.Kind, Line: ct.Span.Line, Col: ct.Span.Col, Claim: claimOf(ct.Expr), Status: "unknown",
			Formula: "a promise of an inline function about more than its own parameters"})
	}
	return open
}

// beginLitEnds gives the walk that looks for ways to run forever its own results for the body.
func (p *prover) beginLitEnds(fn *FnDecl) *endWalk {
	if p.np == nil {
		return nil
	}
	w := &endWalk{rec: p.np.ends.rec, out: fnEnd{fn: fn, kept: map[callClause]bool{}}, loops: map[*WhileStmt]bool{}, calls: map[*CallExpr]bool{}, lost: map[string]bool{}}
	p.np = &stopWalk{noted: map[string]bool{}, reached: map[any]bool{}, skipped: map[any]bool{}, entry: map[string]bool{}, ends: w}
	return w
}

// endLit hands on what is also true of the function around: making an inline function runs nothing,
// but a `decreases` in it is a promise, and the `requires` of its calls were judged.
func (w *endWalk) endLit(to *endWalk, d *Diagnostic) {
	for k, ok := range w.out.kept {
		before, seen := to.out.kept[k]
		to.out.kept[k] = ok && d == nil && (before || !seen)
	}
	for l, ok := range w.loops {
		if len(l.Decreases) > 0 {
			to.loops[l] = ok
		}
	}
	if to.wrong == nil {
		to.wrong = w.wrong
	}
}

// plan holds the checks of struct rules in the code being walked.
func (p *prover) plan() *fnRules {
	if p.lit != nil {
		if fr := p.rules.ofLit(p.lit); fr != nil {
			return fr
		}
	}
	return p.rules.of(p.fn)
}

// checkHidden judges the `requires` that an interface method or a function type states, at a call
// of one whose code is not known. What is not proven is listed: nothing tests it here.
func (p *prover) checkHidden(x *CallExpr, vals []symVal) {
	if p.np != nil || len(p.fn.Params) > 0 && p.fn.Params[0].Name == "self__" {
		return // such a generated function states the same `requires`, so its callers are asked
	}
	callee := p.hiddenCallee(x)
	if callee == nil || len(callee.Params) != len(vals) {
		return
	}
	pre := map[string]lin{}
	for i, prm := range callee.Params {
		p.bindArg(pre, prm.Name, p.convert(vals[i], prm.Type))
	}
	for _, ct := range callee.Contracts {
		if ct.Kind != "requires" && ct.Kind != "preserves" {
			continue
		}
		cs, ok := constraints(ct.Expr, pre)
		ok = ok && p.clauseChecked(ct.Expr, callee) && p.exactInMath(ct.Expr, clauseLook(callee))
		for _, c := range cs {
			ok = ok && provesRel(p.bx, p.facts, c)
		}
		if !ok {
			p.hidden = append(p.hidden, HiddenPromise{Fn: p.fn.Name, Line: x.Span.Line, Callee: callee.Name, Kind: "requires", Claim: claimOf(ct.Expr), Use: useCall})
		}
	}
}

// hiddenCallee is what the type of the called value states.
func (p *prover) hiddenCallee(x *CallExpr) *FnDecl {
	root, meth, isMethod := strings.Cut(x.Callee, ".")
	v := p.lookVar(root)
	if v == nil {
		return nil
	}
	ty := v.ty
	if isMethod {
		if id := p.ifaces[ty.Name]; id != nil {
			for _, m := range id.Methods {
				if m.Name == meth {
					return &FnDecl{Name: id.Name + "." + meth, Params: m.Params, RetType: m.RetType, RetTypes: m.RetTypes, Contracts: m.Contracts}
				}
			}
			return nil
		}
		ty = p.typeOf(&FieldExpr{X: &IdentExpr{Name: root}, Field: meth}, p.look)
	}
	if ty.Name != "Func" || len(ty.FnContracts) == 0 {
		return nil
	}
	fn := typeSig(ty)
	fn.Name = x.Callee
	return fn
}

func typeParams(ty TypeRef) (out []Param) {
	for i, t := range ty.FnParams {
		prm := Param{Type: t}
		if i < len(ty.FnParamNames) {
			prm.Name = ty.FnParamNames[i]
		}
		out = append(out, prm)
	}
	return out
}

// HiddenPromise is a promise that no prover looked at, because a function type or an interface
// stands between the code and those who call it.
type HiddenPromise struct {
	Fn     string `json:"fn"`
	Line   int    `json:"line"`
	Use    string `json:"use"` // "call": fn calls callee; "value": fn makes callee a value, or stores it under another type
	Callee string `json:"callee"`
	Kind   string `json:"kind"` // "requires", or "ensures" for a result that the type promises
	Claim  string `json:"claim"`
	Tested bool   `json:"tested"` // at run time
}

const (
	useCall  = "call"
	useValue = "value"
)

func (h HiddenPromise) String() string {
	s := fmt.Sprintf("%s (line %d) ", sourceNames(h.Fn), h.Line)
	switch {
	case h.Use == useCall:
		s += fmt.Sprintf("calls %s, which requires %s", sourceNames(h.Callee), h.Claim)
	case h.Kind == "ensures":
		s += fmt.Sprintf("uses %s under a type that ensures %s", sourceNames(h.Callee), h.Claim)
	default:
		s += fmt.Sprintf("uses %s as a value, which requires %s", sourceNames(h.Callee), h.Claim)
	}
	if h.Tested {
		return s + " (tested at run time)"
	}
	return s + " (not tested)"
}

// valueUse is a promise that gets out of sight where a function or a struct becomes a value.
type valueUse struct {
	HiddenPromise
	ref   Span // the function named or written there
	claim Expr
	from  *FnDecl // the side that states claim
	to    *FnDecl // the side that has to state it too
}

// namesInText finds quoted text, field names with their dot, and names.
var namesInText = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|\.?[\pL_][\pL\w]*`)

// promiseParts lists the conjuncts of kind with parameters numbered, so that two sides can be
// compared; plain says that the running program can test one.
func promiseParts(s *FnDecl, kind string) (claims []Expr, keys []string, plain []bool) {
	for _, ct := range s.Contracts {
		if ct.Kind != kind && ct.Kind != "preserves" {
			continue
		}
		for _, e := range conjuncts(ct.Expr) {
			key := namesInText.ReplaceAllStringFunc(formatExprShort(e), func(word string) string {
				for i, prm := range s.Params {
					if prm.Name == word {
						return fmt.Sprintf("#%d", i)
					}
				}
				return word
			})
			claims, keys, plain = append(claims, e), append(keys, key), append(plain, ct.Kind != "preserves" && !isSpecOnlyExpr(e))
		}
	}
	return claims, keys, plain
}

// noteStep lists each `requires` of the code that its users cannot see, and each `ensures` they see
// that the code does not state. Both sides are a signature with its promises.
func (c *Checker) noteStep(code, seen *FnDecl, name string, sp, ref Span) {
	if c.lenient || c.inSpecExpr || c.inGhost || c.top == nil {
		return
	}
	add := func(kind string, from, to *FnDecl) {
		claims, keys, plain := promiseParts(from, kind)
		_, have, _ := promiseParts(to, kind)
		for i, k := range keys {
			if !slices.Contains(have, k) {
				h := HiddenPromise{Fn: c.top.Name, Line: sp.Line, Callee: name, Kind: kind, Claim: claimOf(claims[i]), Use: useValue}
				h.Tested = kind == "requires" && name != inlineName && name != valueName && plain[i] && !exprHasGhostRef(claims[i], c.funcs, nil)
				*c.valueUses = append(*c.valueUses, valueUse{h, ref, claims[i], from, to})
			}
		}
	}
	add("requires", code, seen)
	add("ensures", seen, code)
}

const (
	inlineName = "an inline function"
	valueName  = "a function value"
)

// noteRef notes a function used as a value, for now as if nobody could see what it states.
func (c *Checker) noteRef(code *FnDecl, name string, sp Span) {
	c.noteStep(code, &FnDecl{}, name, sp, sp)
}

func litSig(fl *FnLitExpr) *FnDecl {
	return &FnDecl{Params: fl.Params, RetType: fl.RetType, Contracts: fl.Contracts}
}

func typeSig(ty TypeRef) *FnDecl {
	fn := &FnDecl{Params: typeParams(ty), Contracts: ty.FnContracts}
	if ty.FnRet != nil {
		fn.RetType = *ty.FnRet
	}
	return fn
}

// follows reports whether the other side's promises imply the claim, by whole numbers alone.
func (p *prover) follows(u valueUse) bool {
	bx := box{}
	var facts []cons
	env := func(fn *FnDecl) map[string]lin {
		out := map[string]lin{}
		put := func(name, key string, ty TypeRef) {
			if name != "" && isIntType(ty.Name) {
				out[name] = linVar(key)
				tightenIntTypeBounds(bx, key, ty.Name)
			}
		}
		for i, prm := range fn.Params {
			if prm.Mode != ModeMut {
				put(prm.Name, fmt.Sprintf("#%d", i), prm.Type)
			}
		}
		put("result", "#result", fn.RetType)
		for i, rt := range fn.RetTypes {
			put(fmt.Sprintf("r%d", i), fmt.Sprintf("#r%d", i), rt)
		}
		return out
	}
	have := env(u.to)
	for _, ct := range u.to.Contracts {
		if ct.Kind == u.Kind || ct.Kind == "preserves" {
			if cs, ok := p.clauseFacts(ct.Expr, u.to, have); ok {
				for _, c := range cs {
					bx.tighten(c)
					facts = append(facts, c)
				}
			}
		}
	}
	cs, ok := p.clauseFacts(u.claim, u.from, env(u.from))
	if ok {
		cs, ok = constraints(u.claim, env(u.from)) // all of it: a nil test left out would go unproven
	}
	for _, c := range cs {
		ok = ok && provesRel(bx, facts, c)
	}
	return ok
}

// noteStore compares both sides where a value is stored under a type that hides its code.
func (c *Checker) noteStore(e Expr, got, want TypeRef, sp Span) {
	if id := c.ifaces[want.Name]; id != nil && got.Name != want.Name && got.Name != "nil" {
		sn := got.Name
		if sn == "Ref" {
			sn = got.DType
		}
		for _, m := range id.Methods {
			if fn := c.findMethod(sn, m.Name); fn != nil && len(fn.Params) > 0 {
				c.noteStep(&FnDecl{Params: fn.Params[1:], RetType: fn.RetType, RetTypes: fn.RetTypes, Contracts: fn.Contracts},
					&FnDecl{Params: m.Params, RetType: m.RetType, RetTypes: m.RetTypes, Contracts: m.Contracts}, fn.Name, sp, Span{})
			}
		}
		return
	}
	if want.Name != "Func" || got.Name != "Func" {
		return
	}
	code, name, ref := typeSig(got), valueName, Span{}
	switch x := e.(type) {
	case *IdentExpr:
		if fn := c.funcs[x.Name]; fn != nil && c.vars[x.Name] == nil {
			code, name, ref = fn, fn.Name, x.Span
		}
	case *FnLitExpr:
		code, name, ref = litSig(x), inlineName, x.Span
	}
	if ref != (Span{}) && !c.lenient {
		*c.valueUses = slices.DeleteFunc(*c.valueUses, func(u valueUse) bool { return u.ref == ref && u.Fn == c.top.Name })
	}
	c.noteStep(code, typeSig(want), name, sp, ref)
}
