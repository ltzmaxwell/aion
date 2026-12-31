package prover

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Statement walk: each statement's checks and effects, with branches merged explicitly.

// jumpCtx is an enclosing loop or switch that a jump may leave.
type jumpCtx struct {
	isSwitch bool
	stmt     *WhileStmt
	depth    int      // scopes visible at the loop statement itself
	withs    int      // `with` blocks around the statement
	exits    []pstate // state at every break
	atBreak  []bool   // per invariant: proven at every break so far
	atNext   []bool   // per invariant: proven at every continue so far

	measures []*measure // see ends.go
	rounds   int        // ways back to the top of the loop
}

// beginFn resets the walker to fn's entry point.
func (p *prover) beginFn(fn *FnDecl) {
	p.fn = fn
	p.ghostVars, p.shaken = collectFnGhostVars(fn), false
	p.pstate = pstate{}
	p.bx, p.facts = p.requiresState(fn)
	p.env = p.paramEnv(fn)
	p.varTypes = p.paramTypes(fn)
	p.inputs = map[string]bool{}
	for k := range p.env {
		p.inputs[k] = true
	}
	p.returns, p.hasUnknownRet, p.jumps, p.withEnds = nil, false, nil, nil
	p.exitSpan = fn.Span
	p.scopes, p.keySeq, p.byKey, p.unstable = nil, map[string]int{}, map[string]*pvar{}, map[string]bool{}
	p.byRefCaptured = map[string]bool{}
	writtenInClosures(fn.Body, p.byRefCaptured)
	if p.lent == nil {
		p.lent = p.lentFuncs()
	}
	p.pushScope()
	for _, prm := range fn.Params {
		v := p.declare(prm.Name, prm.Type)
		v.isParam = true
		v.shared = prm.Mode == ModeMut && prm.Type.Name != "Ref" && p.lent[fn]
	}
	if p.np != nil {
		p.beginStops()
	}
	// Deferred statements run at every exit, whatever the order they appear in.
	s := &effScan{p: p, eff: noEffects(), outer: p.outer, deferred: noEffects()}
	s.stmts(fn.Body)
	p.deferEff = p.spread(s.deferred)
}

// walk executes stmts symbolically; true means the end of the list is never reached.
func (p *prover) walk(stmts []Stmt) bool {
	for i, st := range stmts {
		if p.diag != nil {
			return true
		}
		if p.walkStmt(st) {
			p.never(stmts[i+1:])
			return true
		}
	}
	return p.diag != nil
}

func (p *prover) walkScoped(stmts []Stmt) bool {
	p.pushScope()
	defer p.popScope()
	return p.walk(stmts)
}

func (p *prover) assignPlace(place string, ty TypeRef, v symVal) {
	eff := noEffects()
	root, field := splitPlace(place)
	eff.places[place] = true
	if field != "" && !p.byValueStruct(root) {
		eff.fields[field] = true
	}
	v = p.convert(v, ty)
	p.forget(p.spread(eff))
	p.storePlace(place, v)
}

func (p *prover) walkStmt(st Stmt) bool {
	p.reach(st)
	switch s := st.(type) {
	case *ConstDeclStmt: // already substituted
	case *GhostBlockStmt: // not in the running program
		visitStmts(s.Body, p.ghostPromise, nil)
	case *VarDeclStmt:
		if s.Ghost {
			p.ghostVars[s.Name] = true
			p.declare(s.Name, TypeRef{})
			visitExpr(s.Init, p.ghostPromise, nil)
			break
		}
		v := p.evalTop(s.Init)
		ty := v.ty
		if s.Type != nil {
			ty = *s.Type
		}
		v = p.convert(v, ty)
		dv := p.declare(s.Name, ty)
		if s.OrderTemp && ty.Name == "Ref" {
			if id, ok := s.Init.(*IdentExpr); ok {
				if sv := p.lookVar(id.Name); sv != nil && sv.mutRef {
					dv.mutRef = true
				}
			}
		}
		p.storePlace(dv.key, v)
	case *AssignStmt:
		if p.ghostVars[s.Name] {
			visitExpr(s.Value, p.ghostPromise, nil)
			break
		}
		v := p.evalTop(s.Value)
		if t := p.lookVar(s.Name); t != nil {
			p.assignPlace(t.key, t.ty, v)
		}
	case *FieldAssignStmt:
		v := p.evalTop(s.Value)
		if p.np != nil {
			p.stopWrite(s, s.Base)
		}
		if place, ty, ok := p.placeOf(&FieldExpr{X: &IdentExpr{Name: s.Base}, Field: s.Field}); ok {
			p.assignPlace(place, ty, v)
			p.refRules(s)
		} else {
			p.forget(p.spread(&effects{places: map[string]bool{}, fields: map[string]bool{s.Field: true}}))
		}
	case *IndexAssignStmt:
		base := &IdentExpr{Name: s.Base}
		otherArgs := append(append([]Expr{s.Index}, s.Rest...), s.Value)
		vals := p.evalAll(append([]Expr{base}, otherArgs...)...)
		baseVal := p.freshBaseVal(base, vals[0], otherArgs...)
		inside, sure := false, false
		if len(s.Rest) == 0 {
			inside, sure = p.checkIndex(baseVal, vals[1])
			if im := p.meaning.Indexes[s]; im != nil {
				p.markCheck(im.Check, inside, sure)
			}
		}
		if p.np != nil && !inside {
			at := fmt.Sprintf("`%s` may be out of range", formatExprShort(&IndexExpr{Base: s.Base, Index: s.Index}))
			p.stop(byViperAt, s, s.Span, at, addGuard)
		}
		p.flush()
		if t := p.lookVar(s.Base); t == nil {
			p.forget(&effects{all: true})
		} else if t.ty.Name != "Slice" && t.ty.Name != "Array" {
			p.forget(p.spread(&effects{places: map[string]bool{t.key: true}, fields: map[string]bool{}}))
		}
	case *ExprStmt:
		p.evalTop(s.Expr)
	case *MultiVarDeclStmt:
		got := p.evalTop(s.Init).parts
		tys := p.multiTypes(s.Init, p.look)
		for i, nm := range s.Names {
			if nm == "_" {
				continue
			}
			ty := TypeRef{}
			if i < len(tys) {
				ty = tys[i]
			}
			v := p.declare(nm, ty)
			if i < len(got) {
				p.storePlace(v.key, p.convert(got[i], ty))
			}
		}
	case *MultiAssignStmt:
		got := p.evalTop(s.Init).parts
		eff := noEffects()
		for _, nm := range s.Names {
			if v := p.lookVar(nm); v != nil {
				eff.places[v.key] = true
			}
		}
		p.forget(p.spread(eff))
		for i, nm := range s.Names {
			if v := p.lookVar(nm); v != nil && i < len(got) {
				p.assignPlace(v.key, v.ty, got[i])
			}
		}
	case *DeferStmt:
		// It runs at function exit, so nothing known here may be used to check it.
		saved, jumps := p.save(), p.jumps
		p.pstate = pstate{bx: box{}, env: map[string]lin{}, incomplete: true}
		p.jumps = nil
		p.pushScope()
		if p.np != nil {
			p.np.deferred = true
		}
		p.walkStmt(s.Stmt)
		if p.np != nil {
			p.np.deferred = false
		}
		p.popScope()
		p.restore(saved)
		p.jumps = jumps
	case *WithStmt:
		return p.walkWith(s)
	case *BreakStmt:
		if n := len(p.jumps); n > 0 {
			j := p.jumps[n-1]
			p.endWiths(j.withs, false, s.Span)
			if !j.isSwitch {
				p.checkJump(j, j.atBreak, "break")
			}
			j.exits = append(j.exits, p.save())
		}
		return true
	case *ContinueStmt:
		for i := len(p.jumps) - 1; i >= 0; i-- {
			if j := p.jumps[i]; !j.isSwitch {
				p.endWiths(j.withs, false, s.Span)
				p.checkJump(j, j.atNext, "continue")
				p.roundLoop(j)
				break
			}
		}
		return true
	case *ReturnStmt:
		p.walkReturn(s)
		return true
	case *RegionStmt:
		return p.walkScoped(s.Body)
	case *IfStmt:
		return p.walkIf(s)
	case *MatchStmt:
		return p.walkMatch(s)
	case *SwitchStmt:
		return p.walkSwitch(s)
	case *WhileStmt:
		return p.walkLoop(s)
	default:
		p.notModelled(st.StmtSpan(), "this statement is not understood by the prover", "write it in a simpler form")
		p.forget(&effects{all: true})
		p.env = map[string]lin{}
	}
	return false
}

func (p *prover) walkWith(s *WithStmt) bool {
	v := p.evalTop(s.Target)
	ty := p.withType(s, p.look)
	isMutex := p.typeOf(s.Target, p.look).Name == "Mutex"
	target, _, isPlace := p.placeOf(s.Target)
	if isMutex && p.np != nil && p.np.ends != nil {
		p.np.ends.gap(s.Span, "`with` on a mutex may wait for another thread")
	}
	if p.np != nil && (isMutex || ty.Name == "Ref" || rootIdent(s.Target) != nil && p.throughRef(s.Target, p.look)) {
		p.notModelled(s.Span, fmt.Sprintf("`with` on `%s` locks an object that may be in use elsewhere", formatExprShort(s.Target)), "use the fields directly")
	}
	body := p.effectsOf(func(es *effScan) {
		es.scoped(func() {
			es.declare(s.Name, ty)
			es.stmts(s.Body)
		})
	})
	written := p.effectsOf(func(es *effScan) { es.writePlace(s.Target) })
	// The binding names the target itself, so a direct write to the target also changes it.
	moving := body.all && !isMutex
	for k := range written.places {
		root, field := splitPlace(k)
		for b := range body.places {
			if br, bf := splitPlace(b); br == root && (field == "" || bf == "" || bf == field) {
				moving = true
			}
		}
	}
	if root := rootIdent(s.Target); root != nil && hasIndex(s.Target) && mentions(s.Body, root.Name) {
		moving = true
	}
	for f := range written.fields {
		moving = moving || body.fields[f]
	}
	p.pushScope()
	nv := p.declare(s.Name, ty)
	nv.alias = true
	nv.shared = !isMutex && ty.Name != "Ref" && p.throughRef(s.Target, p.look)
	if root := rootIdent(s.Target); root != nil {
		if rv := p.lookVar(root.Name); rv != nil && rv.shared {
			nv.shared = ty.Name != "Ref"
		}
	}
	if moving {
		p.unstable[nv.key] = true
	} else if !isMutex {
		p.storePlace(nv.key, p.convert(v, ty))
	}
	lends := s.IsMut && !isMutex
	exactPlace := isPlace
	var after *effects
	if lends {
		after = p.effectsOf(func(es *effScan) {
			es.writePlace(s.Target)
			es.derefWrite(s.Target, ty)
		})
		p.forgetExcept(after, nv.key)
		if isPlace && ty.Name != "Ref" {
			p.unstable[target] = true
		} else if !isPlace {
			if root := rootIdent(s.Target); root != nil {
				if rv := p.lookVar(root.Name); rv != nil && rv.ty.Name != "Ref" {
					target, isPlace = rv.key, true
					p.unstable[target] = true
				}
			}
		}
	}
	if isMutex {
		p.assumeRule(p.readPlace(nv.key, ty))
	}
	checked := s.IsMut && p.ruled(ty) != nil && p.plan().Vars[s.Name].Written
	if checked {
		p.withEnds = append(p.withEnds, withEnd{s, nv.key, ty})
	}
	ended := p.walkScoped(s.Body)
	if checked {
		if !ended {
			p.endWiths(len(p.withEnds)-1, false, s.Span)
		}
		p.withEnds = p.withEnds[:len(p.withEnds)-1]
	}
	if s.IsMut {
		p.aroundRules(s.Target, s.Span)
	}
	var finalVal symVal
	hasFinalVal := lends && !ended && exactPlace && !moving && !nv.shared && ty.Name != "Ref" && !p.unstable[nv.key]
	if hasFinalVal {
		finalVal = p.readPlace(nv.key, ty)
	}
	p.popScope()
	delete(p.unstable, nv.key)
	if lends {
		delete(p.unstable, target)
		p.forget(after)
		if hasFinalVal {
			p.storePlace(target, finalVal)
		}
	}
	return ended
}

func mentions(body []Stmt, name string) bool {
	found := map[string]bool{}
	collectAssigned(body, found)
	for k := range found {
		if root, _ := splitPlace(k); root == name {
			return true
		}
	}
	hit := false
	forEachStmt(body, func(st Stmt) {
		if ia, ok := st.(*IndexAssignStmt); ok && ia.Base == name {
			hit = true
		}
	})
	forEachExpr(body, func(e Expr) {
		if id := rootIdent(e); id != nil && id.Name == name {
			hit = true
		}
	})
	return hit
}

// forgetExcept forgets what eff writes but keeps variable key: it already names the new storage.
func (p *prover) forgetExcept(eff *effects, key string) {
	kept := map[string]lin{}
	for k, l := range p.env {
		if root, _ := splitPlace(k); root == key {
			kept[k] = l
		}
	}
	p.forget(eff)
	for k, l := range kept {
		p.env[k] = l
	}
}

func (p *prover) walkReturn(s *ReturnStmt) {
	fn := p.fn
	p.exitSpan = s.Span
	if len(s.Values) > 0 {
		vals := p.evalAll(s.Values...)
		p.flush()
		p.endWiths(0, true, s.Span)
		for i := range vals {
			if i < len(fn.RetTypes) && (vals[i].hasNum || vals[i].cond == nil || fn.RetTypes[i].Name != "bool") {
				vals[i] = p.convert(vals[i], fn.RetTypes[i])
			}
		}
		p.returnEach(s.Values, vals)
		return
	}
	if s.Value == nil {
		p.endWiths(0, true, s.Span)
		p.addReturn(nil)
		return
	}
	v := p.evalTop(s.Value)
	p.endWiths(0, true, s.Span)
	if p.diag != nil {
		return
	}
	if fn.RetType.Name == "bool" && !v.hasNum && v.cond != nil {
		st := p.save()
		for _, truth := range []bool{true, false} {
			p.restore(st)
			p.assume(v.cond, truth)
			p.flush()
			if !p.dead() {
				r := linConst(0)
				if truth {
					r = linConst(1)
				}
				p.addReturn([]symVal{numVal(fn.RetType, r)})
			}
		}
		return
	}
	known := v.hasNum
	v = p.convert(v, fn.RetType)
	if scalarType(fn.RetType.Name) && !known {
		p.incomplete = true
	}
	p.addReturn([]symVal{v})
}

// returnEach records one return for each outcome of the last result that is a condition.
func (p *prover) returnEach(es []Expr, vals []symVal) {
	split := -1
	for i := range vals {
		c := vals[i].cond
		if vals[i].hasNum || c == nil {
			continue
		}
		vals[i] = numVal(vals[i].ty, p.freshOf("bool"))
		// Assuming a compound condition goes back to the state in which it was read.
		if simple(c) || i == len(vals)-1 && !slices.ContainsFunc(es, hasCall) {
			vals[i].cond, split = c, i
		}
	}
	if split < 0 {
		p.addReturn(vals)
		return
	}
	st, c := p.save(), vals[split].cond
	for _, truth := range []int64{1, 0} {
		p.restore(st)
		p.assume(c, truth == 1)
		p.flush()
		if !p.dead() {
			out := slices.Clone(vals)
			out[split] = numVal(vals[split].ty, linConst(truth))
			p.addReturn(out)
		}
	}
}

func simple(c *condVal) bool { return c.op == "" || c.op == "!" && c.a != nil && simple(c.a) }

// addReturn records the state seen by the caller: the result, then deferred writes.
func (p *prover) addReturn(vals []symVal) {
	st := p.save()
	p.forget(p.deferEff)
	p.exitRules()
	p.stopClauses(vals)
	for i := range vals {
		if vals[i].ty.Name != "Ref" {
			continue
		}
		kept := map[string]lin{}
		for f, l := range vals[i].flds {
			if _, name := splitPlace("x." + strings.TrimSuffix(strings.TrimPrefix(f, "len("), ")")); !p.deferEff.all && !p.deferEff.fields[name] {
				kept[f] = l
			}
		}
		vals[i].flds = kept
	}
	rp := retPath{pstate: p.save(), vals: vals}
	post := map[string]lin{}
	for _, prm := range p.fn.Params {
		if v := p.paramVar(prm.Name); v != nil && !prm.Ghost {
			p.bindArg(post, prm.Name, p.readPlace(v.key, v.ty))
		}
	}
	if len(p.fn.RetTypes) > 0 {
		for i, v := range vals {
			p.bindArg(post, fmt.Sprintf("r%d", i), v)
		}
	} else if len(vals) == 1 {
		p.bindArg(post, "result", vals[0])
	}
	rp.bx, rp.env = cloneBox(p.bx), post
	p.returns = append(p.returns, rp)
	p.restore(st)
}

func (p *prover) paramVar(name string) *pvar {
	if len(p.scopes) == 0 {
		return nil
	}
	return p.scopes[0][name]
}

func (p *prover) walkIf(s *IfStmt) bool {
	v := p.evalTop(s.Cond)
	if p.diag != nil {
		return true
	}
	c, orig := condOf(v), p.save()
	var live []pstate
	split, ended := true, false
	for _, truth := range []bool{true, false} {
		p.restore(orig)
		p.assume(c, truth)
		p.flush()
		block := s.Then
		if !truth {
			block = s.Else
		}
		if p.dead() {
			p.never(block)
			continue
		}
		unsure := p.unsure
		if p.walkScoped(block) {
			if p.diag != nil {
				return true
			}
			split, ended = false, true
			continue
		}
		split = split && p.unsure == unsure
		live = append(live, p.save())
	}
	if !p.join(orig, live) {
		return true
	}
	if len(live) == 1 && ended {
		p.left++
	}
	if split && len(live) == 2 {
		p.unsure = orig.unsure // both outcomes continue here, so the choice no longer matters
	}
	return false
}

func (p *prover) walkMatch(s *MatchStmt) bool {
	v := p.evalTop(s.Expr)
	orig := p.save()
	var live []pstate
	covered := map[string]bool{}
	wild, allStay := false, true
	for _, arm := range s.Arms {
		wild = wild || arm.Wildcard
		covered[arm.Variant] = true
		p.restore(orig)
		p.inArm = true
		p.unsure++ // which arm runs is not known
		p.pushScope()
		if arm.Binding != "" && arm.Binding != "_" {
			ty, _ := p.armPayload(arm)
			p.declare(arm.Binding, ty)
		}
		ended := p.walkScoped(arm.Body)
		p.popScope()
		if p.diag != nil {
			return true
		}
		if !ended {
			live = append(live, p.save())
		}
		allStay = allStay && !ended && p.unsure == orig.unsure+1
	}
	if !wild {
		ed := p.enums[v.ty.Name]
		all := ed != nil
		if ed != nil {
			for _, vr := range ed.Variants {
				all = all && covered[vr.Name]
			}
		}
		if !all {
			rest := orig
			rest.unsure++
			live = append(live, rest)
		}
	}
	return p.leaveArms(orig, live, allStay)
}

// leaveArms continues after a match or switch. When every arm gets here, which one ran no longer
// matters; otherwise the missing condition stays noted.
func (p *prover) leaveArms(orig pstate, live []pstate, allStay bool) bool {
	if !p.join(orig, live) {
		return true
	}
	p.inArm = orig.inArm
	if allStay {
		p.unsure = orig.unsure
	} else {
		p.left++
		if len(live) > 1 {
			p.incomplete = true
		}
	}
	return false
}

func (p *prover) walkSwitch(s *SwitchStmt) bool {
	var subj symVal
	if s.Expr != nil {
		subj = p.evalTop(s.Expr)
	}
	orig := p.save()
	j := &jumpCtx{isSwitch: true, withs: len(p.withEnds)}
	p.jumps = append(p.jumps, j)
	var def *SwitchCase
	allStay := true
	// run walks a case body; its normal end and every break inside it leave the switch.
	run := func(body []Stmt) {
		if p.dead() {
			p.never(body)
			return
		}
		p.inArm = true
		unsure, before := p.unsure, len(j.exits)
		if !p.walkScoped(body) {
			j.exits = append(j.exits, p.save())
		}
		allStay = allStay && len(j.exits) > before
		for _, st := range j.exits[before:] {
			allStay = allStay && st.unsure == unsure
		}
	}
	for i := range s.Cases {
		sc := &s.Cases[i]
		if sc.Default {
			def = sc
			continue
		}
		conds := make([]*condVal, len(sc.Values))
		// first is what the body may rely on: a later value is not computed when the first matches.
		var first pstate
		for k, e := range sc.Values {
			v := p.evalTop(e)
			conds[k] = condOf(v)
			if s.Expr != nil {
				conds[k] = nil
				if subj.hasNum && v.hasNum && scalarType(subj.ty.Name) && scalarType(v.ty.Name) {
					if eq, ok := cmpConstraints("==", subj.num, v.num); ok {
						conds[k] = &condVal{pos: eq, neg: []cons{{eq[0].L, "!="}}, posOK: true, negOK: true}
					}
				}
			}
			if k == 0 {
				first = p.save()
				if len(sc.Values) > 1 {
					p.unsure++ // no failure of a later value is certain
				}
			}
		}
		st := p.save()
		if len(sc.Values) > 1 {
			p.restore(first)
			for _, e := range sc.Values[1:] {
				p.forget(p.exprEffects(e))
			}
		}
		known := len(conds) == 1 && conds[0] != nil
		if known {
			p.assume(conds[0], true)
			p.flush()
		} else {
			p.unsure++
		}
		before := len(j.exits)
		run(sc.Body)
		if p.diag != nil {
			break
		}
		p.restore(st)
		if len(j.exits) == before {
			p.left++
		}
		if known && len(s.Cases) <= 8 {
			p.assume(conds[0], false)
			p.flush()
		} else {
			p.unsure++
		}
	}
	if p.diag == nil {
		if def != nil {
			run(def.Body)
		} else if !p.dead() {
			j.exits = append(j.exits, p.save())
		}
	}
	p.jumps = p.jumps[:len(p.jumps)-1]
	if p.diag != nil {
		return true
	}
	return p.leaveArms(orig, j.exits, allStay)
}

// join continues from any of the live states, keeping what holds in all; false when there is none.
func (p *prover) join(orig pstate, live []pstate) bool {
	if len(live) == 0 {
		return false
	}
	p.restore(live[0])
	if len(live) == 1 {
		return true
	}
	p.restore(orig)
	p.env = map[string]lin{}
	p.incomplete, p.unsure = false, 0
	for _, s := range live {
		// Which inputs left inside one branch is forgotten here, so no input is a sure counterexample.
		p.incomplete = p.incomplete || s.incomplete || s.left > orig.left
		p.left = max(p.left, s.left)
		if s.unsure > p.unsure {
			p.unsure = s.unsure
		}
	}
	var keys, mod, unmod []string
	for k := range live[0].env {
		all := true
		for _, s := range live[1:] {
			_, ok := s.env[k]
			all = all && ok
		}
		if all {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		same := true
		for _, s := range live[1:] {
			same = same && sameValue(s.env[k], live[0].env[k])
		}
		if !same {
			mod = append(mod, k)
			continue
		}
		p.env[k] = live[0].env[k]
		if o, ok := orig.env[k]; ok && linEqual(o, p.env[k]) {
			unmod = append(unmod, k)
		}
	}
	for _, k := range mod {
		p.env[k] = p.joinKey(k, orig, live, unmod, len(mod))
	}
	return true
}

func (p *prover) placeType(k string) string {
	if strings.HasPrefix(k, "len(") {
		return lenTy
	}
	root, field := splitPlace(k)
	v := p.byKey[root]
	if v == nil {
		return ""
	}
	if field == "" {
		return v.ty.Name
	}
	if sd, ok := p.structDeclOf(v.ty); ok {
		for _, f := range sd.Fields {
			if f.Name == field {
				return f.Type.Name
			}
		}
	}
	return ""
}

// joinKey finds a value for k that covers each live state.
func (p *prover) joinKey(k string, orig pstate, live []pstate, unmod []string, nmod int) lin {
	if len(live) == 2 {
		a, b := live[0].env[k], live[1].env[k]
		for i := 1; i >= 0; i-- {
			// One side's value also describes the other when they are provably equal there.
			s := live[i]
			if eq, ok := cmpConstraints("==", live[1-i].env[k], s.env[k]); ok && len(s.facts) <= 160 {
				if r, same := proveCore(s.bx, s.facts, eq[0]); !same || !confirms(eq[0], r) {
					continue
				}
				if i == 0 {
					return b
				}
				return a
			}
		}
		atom := p.freshOf(p.placeType(k))
		o, hasOrig := orig.env[k]
		p.joinBounds(atom, live[0], live[1], a, b, o, hasOrig, orig, unmod, nmod, !strings.HasPrefix(k, "len("))
		return atom
	}
	atom := p.freshOf(p.placeType(k))
	iv := ival{}
	for i, s := range live {
		lo, hi, li, hinf := s.bx.rng(s.env[k])
		if i == 0 || lo < iv.lo {
			iv.lo = lo
		}
		if i == 0 || hi > iv.hi {
			iv.hi = hi
		}
		iv.loInf, iv.hiInf = iv.loInf || li, iv.hiInf || hinf
	}
	var low, high []way
	for _, s := range live {
		v := s.env[k]
		low = append(low, way{v, above(v, iv.lo, s.bx.lowest(v)...)})
		high = append(high, way{v, below(v, iv.hi, s.bx.highest(v)...)})
	}
	iv.loWhy, iv.hiWhy = joinedEdges(atom, iv, low, high)
	for v := range atom.c {
		p.bx[v] = meet(p.bx.get(v), iv)
	}
	return atom
}

// joinedEdges are the reasons for atom >= iv.lo and atom <= iv.hi.
func joinedEdges(atom lin, iv ival, low, high []way) (*reason, *reason) {
	var lo, hi *reason
	if d, ok := safeSubLin(atom, linConst(iv.lo)); ok && !iv.loInf {
		lo = joined(d, atom, low...)
	}
	if d, ok := safeSubLin(linConst(iv.hi), atom); ok && !iv.hiInf {
		hi = joined(d, atom, high...)
	}
	return lo, hi
}

// joinBounds states what both branches agree on about atom, which is lt in one and le in the other.
func (p *prover) joinBounds(atom lin, then, els pstate, lt, le, origVal lin, hasOrig bool, orig pstate, unmod []string, nmod int, checkRel bool) {
	tbx, tf := then.bx, then.facts
	if hasNIAVar(lt) && len(tf) <= 160 {
		tbx, tf = augmentNIA(tbx, tf, cons{lt, ">="})
	}
	ebx, ef := els.bx, els.facts
	if hasNIAVar(le) && len(ef) <= 160 {
		ebx, ef = augmentNIA(ebx, ef, cons{le, ">="})
	}
	small := len(tf) <= 160 && len(ef) <= 160
	// both reports whether a >= 0 holds in the first branch and b >= 0 in the second.
	both := func(a, b lin) (inThen, inElse *reason, ok bool) {
		if !small {
			return nil, nil, false
		}
		if inThen, ok = proveCore(tbx, tf, cons{a, ">="}); ok {
			inElse, ok = proveCore(ebx, ef, cons{b, ">="})
		}
		return inThen, inElse, ok
	}
	// bounds of a value that is a in the first branch and b in the second, with each branch's reasons
	span := func(a, b lin) (iv ival, low1, low2, high1, high2 *reason) {
		lo1, hi1, li1, hinf1 := tbx.rng(a)
		lo2, hi2, li2, hinf2 := ebx.rng(b)
		low1, low2 = above(a, lo1, tbx.lowest(a)...), above(b, lo2, ebx.lowest(b)...)
		high1, high2 = below(a, hi1, tbx.highest(a)...), below(b, hi2, ebx.highest(b)...)
		if small {
			// Where the interval alone is weak, try the other branch's bound, then 1 and 0.
			low := func(bx box, facts []cons, l lin, lo int64, inf bool, other int64, otherInf bool, why *reason) (int64, bool, *reason) {
				for i, c := range []int64{other, 1, 0} {
					if (i == 0 && otherInf) || (!inf && lo >= c) {
						continue
					}
					if d, ok := safeSubLin(l, linConst(c)); ok {
						if r, ok := proveCore(bx, facts, cons{d, ">="}); ok {
							return c, false, r
						}
					}
				}
				return lo, inf, why
			}
			lo1, li1, low1 = low(tbx, tf, a, lo1, li1, lo2, li2, low1)
			lo2, li2, low2 = low(ebx, ef, b, lo2, li2, lo1, li1, low2)
			high := func(bx box, facts []cons, l lin, hi int64, inf bool, other int64, otherInf bool, why *reason) (int64, bool, *reason) {
				for i, c := range []int64{other, -1, 0} {
					if (i == 0 && otherInf) || (!inf && hi <= c) {
						continue
					}
					if d, ok := safeSubLin(linConst(c), l); ok {
						if r, ok := proveCore(bx, facts, cons{d, ">="}); ok {
							return c, false, r
						}
					}
				}
				return hi, inf, why
			}
			hi1, hinf1, high1 = high(tbx, tf, a, hi1, hinf1, hi2, hinf2, high1)
			hi2, hinf2, high2 = high(ebx, ef, b, hi2, hinf2, hi1, hinf1, high2)
		}
		iv = ival{lo: lo1, hi: hi1, loInf: li1 || li2, hiInf: hinf1 || hinf2}
		if lo2 < iv.lo {
			iv.lo = lo2
		}
		if hi2 > iv.hi {
			iv.hi = hi2
		}
		return iv, above(a, iv.lo, one(low1)), above(b, iv.lo, one(low2)), below(a, iv.hi, one(high1)), below(b, iv.hi, one(high2))
	}
	add := func(a, b lin, k int64, inThen, inElse *reason) { // a - b + k >= 0
		if d, ok := safeSubLin(a, b); ok {
			if d, ok = d.safeAdd(linConst(k)); ok && !p.bx.proves(cons{d, ">="}) && len(p.facts) < 128 {
				d.why = joined(d, atom, way{lt, inThen}, way{le, inElse})
				learn(p.bx, &p.facts, cons{d, ">="})
			}
		}
	}
	for v := range atom.c {
		iv, low1, low2, high1, high2 := span(lt, le)
		iv.loWhy, iv.hiWhy = joinedEdges(atom, iv, []way{{lt, low1}, {le, low2}}, []way{{lt, high1}, {le, high2}})
		p.bx[v] = meet(p.bx.get(v), iv)
	}
	if hasOrig {
		dt, ok1 := safeSubLin(lt, origVal)
		de, ok2 := safeSubLin(le, origVal)
		if ok1 && ok2 && len(p.facts) < 128 && small {
			iv, low1, low2, high1, high2 := span(dt, de)
			if n, ok := safeMul64(iv.lo, -1); ok && !iv.loInf {
				add(atom, origVal, n, low1, low2)
			}
			if !iv.hiInf {
				add(origVal, atom, iv.hi, high1, high2)
			}
		}
	}
	// Capped to keep very large functions linear in size.
	if !checkRel || nmod > 12 || len(unmod) > 24 || len(tf) > 128 || len(ef) > 128 {
		return
	}
	for _, uk := range unmod {
		if len(p.facts) >= 128 {
			return
		}
		u := orig.env[uk]
		if u.isConst() || (hasOrig && linEqual(u, origVal)) {
			continue
		}
		for _, sign := range []int64{1, -1} {
			a, ok1 := safeSubLin(u, lt)
			b, ok2 := safeSubLin(u, le)
			if !ok1 || !ok2 {
				break
			}
			a, ok1 = a.safeScale(sign)
			b, ok2 = b.safeScale(sign)
			if !ok1 || !ok2 {
				continue
			}
			inThen, inElse, holds := both(a, b)
			if !holds {
				continue
			}
			k := int64(0)
			a1, ok1 := a.safeAdd(linConst(-1))
			b1, ok2 := b.safeAdd(linConst(-1))
			if ok1 && ok2 {
				if r1, r2, holds := both(a1, b1); holds {
					k, inThen, inElse = -1, r1, r2
				}
			}
			if sign == 1 {
				add(u, atom, k, inThen, inElse)
			} else {
				add(atom, u, k, inThen, inElse)
			}
		}
	}
}

const (
	invSpec      = "spec"     // checked only by Tier-2
	invOutside   = "outside"  // not expressible in the linear core
	invUnproven  = "unproven" // expressible, not proved
	invMayTrap   = "may trap" // proved, but its own arithmetic can overflow
	invProven    = "proven"
	pendingShown = "tier2-spec (requires --viper or --gnoprove)"
)

// judgeInv checks one invariant at the current point; depth selects the loop's own scope.
// p.doubts is 0 afterwards only when the checker confirms every proof it rests on.
func (p *prover) judgeInv(inv Contract, depth int) (status, formula, failing string) {
	defer func() { p.stopInvariant(inv, status, depth) }()
	p.doubts = 0
	if p.isTier2Invariant(inv.Expr) {
		return invSpec, pendingShown, ""
	}
	env := p.viewEnv(inv.Expr, depth)
	cs, ok := constraints(inv.Expr, env)
	if !ok || !p.exactInMath(inv.Expr, p.lookAt(depth)) {
		return invOutside, pendingShown, ""
	}
	for i, c := range cs {
		if r, ok := prove(p.bx, p.facts, c); !p.sure(ok, ok && confirms(c, r)) {
			return invUnproven, joinCons(cs[:i+1]), joinCons(cs[i : i+1])
		}
	}
	if !p.clauseArithSafe(inv.Expr, env, p.lookAt(depth), p.bx, p.facts) {
		return invMayTrap, joinCons(cs) + mayTrapNote, ""
	}
	return invProven, joinCons(cs), ""
}

func (p *prover) lookAt(depth int) typeLookup {
	return func(name string) (TypeRef, bool) {
		for i := depth - 1; i >= 0; i-- {
			if v, ok := p.scopes[i][name]; ok {
				return v.ty, true
			}
		}
		return TypeRef{}, false
	}
}

// invFailure rejects an unproved invariant, unless Tier-1 knows it is missing information here.
func (p *prover) invFailure(inv Contract, status, failing, where string) {
	if status == invProven || status == invSpec || status == invMayTrap || p.fnHasTier2Pre() || p.incomplete || p.inArm {
		return
	}
	msg := fmt.Sprintf("loop invariant is outside the linear prover core %s", where)
	if status == invUnproven {
		switch where {
		case "at loop entry":
			msg = fmt.Sprintf("loop invariant cannot be proved at loop entry (%s)", failing)
		case "after loop body":
			msg = fmt.Sprintf("loop invariant is not preserved by loop body (%s)", failing)
		default:
			msg = fmt.Sprintf("loop invariant is not preserved %s (%s)", where, failing)
		}
	}
	p.fail(&Diagnostic{ErrorCode: "E308_INVARIANT_UNPROVEN", File: p.file, Span: inv.Span, Message: msg})
}

// checkJump checks the loop's invariants where a break or continue leaves the body.
func (p *prover) checkJump(j *jumpCtx, held []bool, what string) {
	for i, inv := range j.stmt.Invariants {
		status, _, failing := p.judgeInv(inv, j.depth)
		p.invFailure(inv, status, failing, "before "+what)
		held[i] = held[i] && (status == invProven || status == invMayTrap)
		p.rely(!held[i] || p.doubts == 0) // the program does not test it here
		p.markInvariant(j.stmt, i, status == invProven)
	}
}

// markInvariant records the verdict of the judgeInv just before on both checks of invariant i.
func (p *prover) markInvariant(s *WhileStmt, i int, proven bool) {
	if pair, ok := p.meaning.InvLink[invKey{Stmt: s, Idx: i}]; ok {
		p.markCheck(pair[0], proven, p.doubts == 0)
		p.markCheck(pair[1], proven, p.doubts == 0)
	}
}

func (p *prover) invObligation(kind string, inv Contract, status, formula string) {
	ob := Obligation{Fn: p.fn.Name, Kind: kind, Line: inv.Span.Line, Col: inv.Span.Col, Claim: claimOf(inv.Expr), Formula: formula}
	switch status {
	case invProven:
		ob.Status = "proven"
	case invMayTrap:
		ob.Status = "proven" // never false; its run-time check stays, so both modes trap alike
	default:
		ob.Status, ob.Solver = "tier2_pending", "tier2-pending"
	}
	p.obs = append(p.obs, ob)
}

// assumeInvs uses the invariants that the program itself checks at this point.
func (p *prover) assumeInvs(s *WhileStmt, holds func(int) bool) {
	for i, inv := range s.Invariants {
		if p.isTier2Invariant(inv.Expr) || !p.exactInMath(inv.Expr, p.look) {
			p.incomplete = true
			continue
		}
		if !holds(i) {
			p.incomplete = true
			continue
		}
		cs, ok := constraints(inv.Expr, p.viewEnv(inv.Expr, len(p.scopes)))
		if !ok {
			p.incomplete = true
			continue
		}
		for _, c := range cs {
			if !p.bx.proves(c) {
				addFact(p.bx, &p.facts, c)
			}
		}
	}
}

// assumeCounters adds what the loop keeps true of its counters, whatever their value is now.
func (p *prover) assumeCounters(inferred inferredLoopFacts) {
	keep := func(d, now lin, start lin, why *reason) {
		if !p.bx.proves(cons{d, ">="}) {
			d.why = joined(d, now, way{start, why})
			learn(p.bx, &p.facts, cons{d, ">="})
		}
	}
	sorted := func(m map[string]counter) []string {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return keys
	}
	for _, k := range sorted(inferred.low) {
		c, now := inferred.low[k], p.load(k, p.placeType(k))
		if d, ok := safeSubLin(now, linConst(c.edge)); ok {
			keep(d, now, c.start, c.why)
		}
	}
	for _, k := range sorted(inferred.high) {
		c, now := inferred.high[k], p.load(k, p.placeType(k))
		if d, ok := safeSubLin(linConst(c.edge), now); ok {
			keep(d, now, c.start, c.why)
		}
	}
	for _, r := range inferred.rel {
		now := p.load(r.varKey, p.placeType(r.varKey))
		if d1, ok1 := safeSubLin(r.target, now); ok1 {
			if d2, ok2 := safeSubLin(d1, linConst(r.minDiff)); ok2 {
				keep(d2, now, r.start, r.why)
			}
		}
	}
}

func (p *prover) walkLoop(s *WhileStmt) bool {
	n := len(s.Invariants)
	j := &jumpCtx{stmt: s, depth: len(p.scopes), withs: len(p.withEnds), atBreak: make([]bool, n), atNext: make([]bool, n)}
	// 1. The invariants hold on entry.
	for i, inv := range s.Invariants {
		j.atBreak[i], j.atNext[i] = true, true
		status, formula, failing := p.judgeInv(inv, j.depth)
		p.invFailure(inv, status, failing, "at loop entry")
		if p.diag != nil {
			return true
		}
		p.markInvariant(s, i, status == invProven)
		p.invObligation("invariant_base", inv, status, formula)
	}
	// 2. Any iteration: forget what the loop changes, then rely on the checked invariants.
	eff := p.effectsOf(func(es *effScan) {
		es.expr(s.Cond)
		es.stmts(s.Body)
	})
	inferred := p.inferCountingLoopFacts(s, eff)
	before := p.incomplete
	ruled := p.keptRules(s, eff)
	p.forget(eff)
	p.assumeRules(ruled)
	p.assumeCounters(inferred)
	p.assumeInvs(s, func(int) bool { return true })
	p.startLoop(j)
	head := p.save()
	c := condOf(p.evalTop(s.Cond))
	afterCond := p.save()
	p.assume(c, true)
	p.flush()
	p.inLoop(j)
	p.jumps = append(p.jumps, j)
	ended := p.dead()
	if ended {
		p.never(s.Body)
	} else {
		ended = p.walkScoped(s.Body)
	}
	p.jumps = p.jumps[:len(p.jumps)-1]
	if p.diag != nil {
		return true
	}
	if !ended {
		p.roundLoop(j)
	}
	p.endLoop(j)
	for i, inv := range s.Invariants {
		status, formula := invProven, "verified on all jump paths"
		p.doubts = 0
		if p.isTier2Invariant(inv.Expr) {
			status, formula = invSpec, pendingShown
		} else if !ended {
			var failing string
			status, formula, failing = p.judgeInv(inv, j.depth)
			p.invFailure(inv, status, failing, "after loop body")
			if p.diag != nil {
				return true
			}
		}
		if status == invProven && !(j.atBreak[i] && j.atNext[i]) {
			status, formula = invUnproven, "not proved on every break/continue path"
		}
		p.markInvariant(s, i, status == invProven)
		p.invObligation("invariant_step", inv, status, formula)
	}
	// 3. The loop is left when the condition fails, or through a break.
	exits := j.exits
	if lit, ok := s.Cond.(*BoolLitExpr); !ok || !lit.Val {
		p.restore(afterCond)
		p.assume(c, false)
		p.flush()
		if !p.dead() {
			exits = append([]pstate{p.save()}, exits...)
		}
	}
	if !p.join(head, exits) {
		return true
	}
	if len(j.exits) > 0 {
		p.assumeRules(ruled)
		p.assumeCounters(inferred)
		p.assumeInvs(s, func(i int) bool { return j.atBreak[i] })
	}
	if n > 0 {
		p.incomplete = p.incomplete || len(j.exits) > 0
	} else {
		p.incomplete = before || eff.all
	}
	return false
}
