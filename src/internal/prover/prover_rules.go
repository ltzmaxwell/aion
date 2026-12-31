package prover

import (
	"fmt"
	"strings"

	"aionc/proofcheck"
)

// Struct rules in the built-in prover: each check of codegen_rules.go is judged at the same point.
// A proven check is removed; any other check runs, so what it says is certain afterwards.

type withEnd struct {
	stmt *WithStmt
	key  string
	ty   TypeRef
}

const (
	ruleProven  = "proven"
	ruleUnknown = "unknown"
	ruleBroken  = "broken"
)

// ruled returns the declaration of a by-value struct type that has a rule.
func (p *prover) ruled(ty TypeRef) *StructDecl {
	if ty.Name == "Ref" {
		return nil
	}
	if sd := p.structs[ty.Name]; sd != nil && len(sd.Invariants) > 0 {
		return sd
	}
	return nil
}

// trustsRules is false in functions that rules call: they see values before the rule is known.
func (p *prover) trustsRules() bool { return p.fn != nil && !p.rules.InRule[p.fn.Name] }

// judgePart decides one part of a rule under (bx, facts); cs is what it says when it is linear.
func (p *prover) judgePart(e Expr, env map[string]lin, bx box, facts []cons) (status string, cs []cons) {
	if cs, ok := constraints(e, env); ok {
		status = ruleProven
		for _, c := range cs {
			if refutesRel(bx, facts, c) {
				return ruleBroken, cs
			}
			if r, ok := prove(bx, facts, c); !p.sure(ok, ok && confirms(c, r)) {
				status = ruleUnknown
			}
		}
		return status, cs
	}
	b, ok := e.(*BinaryExpr)
	if !ok || b.Op != "||" && b.Op != "==>" && b.Op != "&&" {
		return ruleUnknown, nil
	}
	l, _ := p.judgePart(b.Left, env, bx, facts)
	r, _ := p.judgePart(b.Right, env, bx, facts)
	if b.Op == "&&" {
		switch {
		case l == ruleBroken || r == ruleBroken:
			return ruleBroken, nil
		case l == ruleProven && r == ruleProven:
			return ruleProven, nil
		}
		return ruleUnknown, nil
	}
	if b.Op == "||" && l == ruleBroken && r == ruleBroken || b.Op == "==>" && l == ruleProven && r == ruleBroken {
		return ruleBroken, nil
	}
	under := func(given []cons, ok bool, goal Expr) bool {
		if !ok {
			return false
		}
		sb, sf := cloneBox(bx), cloneFacts(facts)
		for _, c := range given {
			addFact(sb, &sf, c)
		}
		if why, never := contradiction(sb, sf); never {
			return p.sure(true, proofcheck.Impossible(why.get()))
		}
		st, _ := p.judgePart(goal, env, sb, sf)
		return st == ruleProven
	}
	if b.Op == "==>" {
		given, ok := constraints(b.Left, env)
		if under(given, ok, b.Right) {
			return ruleProven, nil
		}
		return ruleUnknown, nil
	}
	notL, okL := negConstraints(b.Left, env)
	notR, okR := negConstraints(b.Right, env)
	if under(notL, okL, b.Right) || under(notR, okR, b.Left) {
		return ruleProven, nil
	}
	return ruleUnknown, nil
}

func (p *prover) ruleEnv(binder string, v symVal, sd *StructDecl) map[string]lin {
	env := map[string]lin{}
	v.ty = TypeRef{Name: sd.Name}
	p.bindArg(env, binder, v)
	return env
}

// judgeRule judges the rule of value v; stated is everything the run-time check would establish.
func (p *prover) judgeRule(sd *StructDecl, v symVal) (status string, stated []cons, full bool) {
	status, full = ruleProven, true
	for _, pt := range p.rules.PartsOf(sd).Run {
		bits, exact := ruleForm(pt.Expr, sd, p.funcs)
		if !exact {
			status, full = worseRule(status, ruleUnknown), false
			continue
		}
		st, cs := p.judgePart(pt.Expr, p.ruleEnv(pt.Binder, v, sd), p.bx, p.facts)
		if st == ruleProven && bits < 0 {
			st = ruleUnknown // never false, but too large a number would stop the program
		}
		if st != ruleProven && cs == nil {
			full = false
		}
		status, stated = worseRule(status, st), append(stated, cs...)
	}
	return status, stated, full
}

func worseRule(a, b string) string {
	if a == ruleBroken || b == ruleBroken {
		return ruleBroken
	}
	if a == ruleUnknown || b == ruleUnknown {
		return ruleUnknown
	}
	return ruleProven
}

// markRule removes the check of a rule when no proof since the last mark was left in doubt: the
// caller may have judged other parts first. Doubts about something else only keep a check.
func (p *prover) markRule(chk *CheckNode, proven bool) {
	p.markCheck(chk, proven, p.doubts == 0)
	p.doubts = 0
}

// checkRule judges one check of v's rule. also is the verdict on everything else the check covers.
func (p *prover) checkRule(key ruleKey, v symVal, sp Span, where, also string) {
	sd := p.structs[v.ty.Name]
	if sd == nil || p.diag != nil {
		return
	}
	status, stated, full := p.judgeRule(sd, v)
	if status == ruleBroken && !p.dead() {
		p.fail(&Diagnostic{
			ErrorCode:     "E301_CONTRACT_VIOLATION",
			File:          p.file,
			Span:          sp,
			Message:       fmt.Sprintf("the struct invariant of %s is always false %s", sd.Name, where),
			SuggestedEdit: fmt.Sprintf("give the fields of %s values that satisfy its invariant", sd.Name),
		})
		return
	}
	proven := status != ruleUnknown && also == ruleProven
	p.markRule(p.meaning.RuleLink[key], proven)
	p.ruleObligation(sd, sp, joinCons(stated), proven)
	if !proven {
		p.later = append(p.later, stated...) // the run-time check stops the program otherwise
		p.guards = append(p.guards, stated...)
		p.incomplete = p.incomplete || !full || also != ruleProven
	}
}

func ruleClaim(parts []rulePart) string {
	var all Expr
	for _, part := range parts {
		if all == nil {
			all = part.Expr
		} else {
			all = &BinaryExpr{Op: "&&", Left: all, Right: part.Expr}
		}
	}
	return claimOf(all)
}

func (p *prover) ruleObligation(sd *StructDecl, sp Span, formula string, proven bool) {
	ob := Obligation{Fn: p.fn.Name, Kind: "struct_invariant", Callee: sd.Name, Line: sp.Line, Col: sp.Col, Formula: formula, Status: "unknown"}
	if proven {
		ob.Status = "proven"
	}
	parts := p.rules.PartsOf(sd)
	if len(parts.Run) > 0 {
		ob.Claim = ruleClaim(parts.Run)
		p.obs = append(p.obs, ob)
		if !proven {
			p.stop(byViperFn, nil, sp, fmt.Sprintf("the struct invariant of %s is not proven here", sd.Name), addGuard)
		}
	}
	if len(parts.Spec) > 0 {
		ob.Claim = ruleClaim(parts.Spec)
		ob.Formula, ob.Status, ob.Solver = pendingShown, "tier2_pending", "tier2-pending"
		p.obs = append(p.obs, ob)
	}
}

// keptRule notes a check that is never removed.
func (p *prover) keptRule(sd *StructDecl, sp Span) {
	p.ruleObligation(sd, sp, "", false)
	p.incomplete = true
}

// assumeRule uses the rule of a value that was checked when it was built, changed or received.
func (p *prover) assumeRule(v symVal) symVal {
	sd := p.ruled(v.ty)
	if sd == nil || !p.trustsRules() {
		return v
	}
	if v.flds == nil {
		v.flds = p.unknownFields(sd)
	}
	for _, pt := range p.rules.PartsOf(sd).Run {
		if _, exact := ruleForm(pt.Expr, sd, p.funcs); !exact {
			continue
		}
		if cs, ok := constraints(pt.Expr, p.ruleEnv(pt.Binder, v, sd)); ok {
			for _, c := range cs {
				if !p.bx.proves(c) {
					addFact(p.bx, &p.facts, c)
				}
			}
		}
	}
	return v
}

func (p *prover) unknownFields(sd *StructDecl) map[string]lin {
	out := map[string]lin{}
	for _, f := range sd.Fields {
		if scalarType(f.Type.Name) {
			out[f.Name] = p.freshOf(f.Type.Name)
		} else if isSeqType(f.Type.Name) {
			out["len("+f.Name+")"] = p.freshOf(lenTy)
		}
	}
	return out
}

// paramRuleFacts are the rules of by-value struct parameters, which every caller keeps.
func (p *prover) paramRuleFacts(fn *FnDecl, bx box, facts *[]cons) {
	if p.rules.InRule[fn.Name] {
		return
	}
	for _, prm := range fn.Params {
		sd := p.ruled(prm.Type)
		if sd == nil || prm.Ghost {
			continue
		}
		for _, pt := range p.rules.PartsOf(sd).Run {
			if _, exact := ruleForm(pt.Expr, sd, p.funcs); !exact {
				continue
			}
			if cs, ok := constraints(pt.Expr, p.structParamInvEnv(prm, sd, pt.Binder)); ok {
				for _, c := range cs {
					addFact(bx, facts, c)
				}
			}
		}
	}
}

// ruleFullyKnown reports whether paramRuleFacts says everything the rule of ty says.
func (p *prover) ruleFullyKnown(fn *FnDecl, prm Param, sd *StructDecl) bool {
	pts := p.rules.PartsOf(sd)
	if prm.Type.Name == "Ref" || len(pts.Spec) > 0 || p.rules.InRule[fn.Name] {
		return false
	}
	for _, pt := range pts.Run {
		_, exact := ruleForm(pt.Expr, sd, p.funcs)
		if _, ok := constraints(pt.Expr, p.structParamInvEnv(prm, sd, pt.Binder)); !exact || !ok {
			return false
		}
	}
	return true
}

// zeroRule judges the zero value of ty, including every struct stored by value inside it.
func (p *prover) zeroRule(ty TypeRef) string {
	if ed := p.enums[ty.Name]; ed != nil && len(ed.Variants) > 0 && ed.Variants[0].HasType {
		return p.zeroRule(ed.Variants[0].Type)
	}
	sd := p.structs[ty.Name]
	if sd == nil {
		return ruleProven
	}
	status := ruleProven
	v := symVal{ty: ty, flds: map[string]lin{}}
	for _, f := range sd.Fields {
		if scalarType(f.Type.Name) {
			v.flds[f.Name] = linConst(0)
		} else if isSeqType(f.Type.Name) {
			v.flds["len("+f.Name+")"] = linConst(0)
		} else {
			status = worseRule(status, p.zeroRule(f.Type))
		}
	}
	if p.ruled(ty) != nil {
		st, _, _ := p.judgeRule(sd, v)
		status = worseRule(status, st)
	}
	return status
}

// checkZero judges a zero value the program certainly builds; a maybe is never refused.
func (p *prover) checkZero(key ruleKey, ty TypeRef, sp Span, certain bool, what string) {
	if !p.hasRule(ty, nil) {
		return
	}
	st := p.zeroRule(ty)
	if st == ruleBroken && certain && !p.dead() {
		p.fail(&Diagnostic{
			ErrorCode: "E301_CONTRACT_VIOLATION", File: p.file, Span: sp,
			Message:       fmt.Sprintf("the zero value of %s breaks the struct invariant of %s %s", ty.Name, p.firstRuledIn(ty), what),
			SuggestedEdit: "build the value with a literal that satisfies the invariant",
		})
		return
	}
	p.markRule(p.meaning.RuleLink[key], st == ruleProven)
	if sd := p.structs[p.firstRuledIn(ty)]; sd != nil {
		p.ruleObligation(sd, sp, "zero value", st == ruleProven)
	}
	if st != ruleProven {
		p.incomplete = true
	}
}

func (p *prover) firstRuledIn(ty TypeRef) string {
	if p.ruled(ty) != nil {
		return ty.Name
	}
	for _, t := range p.partTypes(ty) {
		if p.hasRule(t, nil) {
			return p.firstRuledIn(t)
		}
	}
	return ty.Name
}

func (p *prover) partTypes(ty TypeRef) []TypeRef {
	var out []TypeRef
	if sd := p.structs[ty.Name]; sd != nil {
		for _, f := range sd.Fields {
			out = append(out, f.Type)
		}
	} else if ed := p.enums[ty.Name]; ed != nil {
		for _, v := range ed.Variants {
			if v.HasType {
				out = append(out, v.Type)
			}
		}
	}
	return out
}

// hasRule reports whether a value of type ty contains a struct with a rule.
func (p *prover) hasRule(ty TypeRef, seen map[string]bool) bool {
	if p.ruled(ty) != nil {
		return true
	}
	if seen[ty.Name] {
		return false
	}
	if seen == nil {
		seen = map[string]bool{}
	}
	seen[ty.Name] = true
	for _, t := range p.partTypes(ty) {
		if p.hasRule(t, seen) {
			return true
		}
	}
	return false
}

// useWhole judges a variable or field path read as a whole, when the plan has a check there.
func (p *prover) useWhole(e Expr, key ruleKey, v symVal, sp Span) symVal {
	if !p.hasRule(v.ty, nil) {
		return v
	}
	r := p.plan().VarOf(e, true)
	switch {
	case r.Missing && !r.Written:
		p.checkZero(key, v.ty, sp, false, "")
	case r.Missing:
		if p.ruled(v.ty) != nil {
			p.checkRule(key, v, sp, "here", p.zeroRule(v.ty))
		}
	case r.Written && p.ruled(v.ty) != nil:
		p.checkRule(key, v, sp, "here", ruleProven)
	case p.ruled(v.ty) != nil && v.flds == nil:
		return p.assumeRule(v)
	}
	return v
}

func (p *prover) captureRules(fl *FnLitExpr) {
	for _, ci := range fl.Captures {
		if v := p.lookVar(ci.Name); v != nil && !ci.ByRef {
			p.useWhole(&IdentExpr{Name: ci.Name}, ruleKey{Node: fl, Name: ci.Name}, p.readPlace(v.key, v.ty), fl.Span)
		}
	}
}

// litRules judges a struct literal: its own rule and the zero values of omitted fields.
func (p *prover) litRules(x *StructLitExpr, sd *StructDecl, v symVal) {
	given := map[string]bool{}
	for i, f := range x.Fields {
		if f.Name != "" {
			given[f.Name] = true
		} else if i < len(sd.Fields) {
			given[sd.Fields[i].Name] = true
		}
	}
	also, omitted, inner := ruleProven, "", ""
	for _, f := range sd.Fields {
		if !given[f.Name] && p.hasRule(f.Type, nil) {
			also, omitted, inner = worseRule(also, p.zeroRule(f.Type)), f.Name, p.firstRuledIn(f.Type)
		}
	}
	if also == ruleBroken && !p.dead() {
		p.fail(&Diagnostic{ErrorCode: "E301_CONTRACT_VIOLATION", File: p.file, Span: x.Span,
			Message:       fmt.Sprintf("omitted field %q of %s starts as a zero value that breaks the struct invariant of %s", omitted, sd.Name, inner),
			SuggestedEdit: "give the field a value"})
		return
	}
	key := ruleKey{Node: x}
	if p.ruled(v.ty) != nil {
		p.checkRule(key, v, x.Span, "for this literal", also)
	} else if omitted != "" {
		p.markRule(p.meaning.RuleLink[key], also == ruleProven)
		p.incomplete = p.incomplete || also != ruleProven
		if also != ruleProven {
			p.stop(byViperFn, nil, x.Span, fmt.Sprintf("the struct invariant of %s is not proven for the omitted field %q", inner, omitted), "give the field a value")
		}
	}
}

// aroundRules notes the checks of the structs around a `mut` place.
func (p *prover) aroundRules(e Expr, sp Span) {
	isRef := func(x Expr) bool { return p.typeOf(x, p.look).Name == "Ref" }
	for _, base := range enclosing(e, isRef) {
		if sd, ok := p.structDeclOf(p.typeOf(base, p.look)); ok && len(sd.Invariants) > 0 {
			p.keptRule(sd, sp)
		}
	}
}

// refRules judges the object behind a Ref after the last of a run of field writes.
func (p *prover) refRules(st Stmt) {
	for _, n := range p.plan().After[st] {
		v := p.lookVar(n)
		if v == nil || v.ty.Name != "Ref" || p.diag != nil {
			continue
		}
		if sd := p.structs[v.ty.DType]; sd != nil && len(sd.Invariants) > 0 {
			ty := TypeRef{Name: sd.Name}
			p.checkRule(ruleKey{Node: st, Name: n}, p.readPlace(v.key, ty), st.StmtSpan(), "after this write", ruleProven)
			p.flush()
		}
	}
}

// endWiths judges the bindings of the `with mut` blocks opened since depth, which end here.
func (p *prover) endWiths(depth int, returning bool, sp Span) {
	for i := len(p.withEnds) - 1; i >= depth; i-- {
		w := p.withEnds[i]
		if returning && p.deferEff != nil && !p.deferEff.empty() {
			p.markRule(p.meaning.RuleLink[ruleKey{Node: w.stmt}], false)
			p.keptRule(p.structs[w.ty.Name], sp)
			continue
		}
		p.checkRule(ruleKey{Node: w.stmt}, p.readPlace(w.key, w.ty), sp, fmt.Sprintf("when the `with` block of %q ends here", w.stmt.Name), ruleProven)
		p.flush()
	}
}

// exitRules judges the `mut` parameters the function changed, at one of its exits.
func (p *prover) exitRules() {
	fr := p.plan()
	for _, prm := range p.fn.Params {
		v := p.paramVar(prm.Name)
		if v == nil || prm.Ghost || prm.Mode != ModeMut || !fr.Vars[prm.Name].Written || p.ruled(prm.Type) == nil {
			continue
		}
		n := len(p.obs)
		p.checkRule(ruleKey{Node: p.fn, Name: prm.Name}, p.readPlace(v.key, prm.Type), p.exitSpan, fmt.Sprintf("for %q when %s returns", prm.Name, p.fn.Name), ruleProven)
		for i := n; i < len(p.obs); i++ {
			p.obs[i].SetAtExit(true)
		}
		p.flush()
	}
}

// builtinRules handles the built-ins that make zero values or change part of a struct.
func (p *prover) builtinRules(x *CallExpr, vals []symVal, ty TypeRef) (symVal, bool) {
	elem := TypeRef{Name: ty.DType}
	switch {
	case strings.HasPrefix(x.Callee, "make_slice_") && len(vals) == 1:
		if !p.typeHasZero(elem) {
			break
		}
		less, some := vals[0].num.safeAdd(linConst(-1))
		some = some && vals[0].hasNum && provesRel(p.bx, p.facts, cons{less, ">="})
		p.checkZero(ruleKey{Node: x}, elem, x.Span, some, "in this slice")
	case ty.Name == "Mutex" && strings.HasPrefix(x.Callee, "make_mutex") && len(vals) == 0:
		p.checkZero(ruleKey{Node: x}, elem, x.Span, true, "in this Mutex")
	case x.Callee == "map_get", x.Callee == "mutex_get":
		if !p.hasRule(ty, nil) {
			break
		}
		hasZ := p.typeHasZero(ty)
		lazy := p.plan().Lazy[x]
		if hasZ && !lazy {
			p.checkZero(ruleKey{Node: x}, ty, x.Span, false, "")
		}
		p.forget(p.effectsOf(func(s *effScan) { s.call(x) }))
		v := p.unknownOf(ty)
		if !hasZ {
			// On miss or nil Mutex the program stops; a returned value kept the rule.
			v = p.assumeRule(v)
			return v, true
		}
		if lazy {
			p.doubts = 0
			lazy = p.zeroRule(ty) != ruleProven
			p.rely(lazy || p.doubts == 0) // the program does not test it
			p.doubts = 0
		}
		if !lazy {
			v = p.assumeRule(v)
		}
		return v, true
	case len(x.Args) > 0 && (x.Args[0].Mode == ModeMut || builtinEffect(x.Callee) == builtinMutates):
		p.aroundRules(x.Args[0].Expr, x.Span)
	}
	return symVal{}, false
}
