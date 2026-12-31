package prover

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// onlyIf is a promise with a condition: once all of when holds, all of then holds.
type onlyIf struct{ when, then []cons }

// usePromises adds the checked `ensures` of a call to fn; env has its arguments and results.
func (p *prover) usePromises(fn *FnDecl, env map[string]lin) {
	facts, waiting := len(p.facts), len(p.promised)
	for _, ct := range fn.Contracts {
		if ct.Kind != "ensures" {
			continue
		}
		if cs, ok := p.clauseFacts(ct.Expr, fn, env); ok {
			p.addNew(cs)
		} else if p.clauseChecked(ct.Expr, fn) {
			p.splitPromise(ct.Expr, clauseLook(fn), env)
		}
	}
	p.settlePromises(facts, waiting)
}

func (p *prover) addNew(cs []cons) {
	for _, c := range cs {
		if !p.bx.proves(c) {
			addFact(p.bx, &p.facts, c)
		}
	}
}

// splitPromise reads a promise that is not one list of facts. The running program has tested e.
func (p *prover) splitPromise(e Expr, look typeLookup, env map[string]lin) {
	says := func(e Expr, truth bool) ([]cons, bool) {
		if !p.exactInMath(e, look) {
			return nil, false
		}
		if truth {
			return constraintsNil(e, env)
		}
		return negConstraints(e, env)
	}
	// A condition must be read in full: a nil test left out of it would make it hold too often.
	asks := func(e Expr, truth bool) ([]cons, bool) {
		cs, ok := says(e, truth)
		if ok && truth {
			cs, ok = constraints(e, env)
		}
		return cs, ok
	}
	// left and right are read as "if left came out as a, right came out as b", and the other way round.
	link := func(l Expr, a bool, r Expr, b bool) {
		add := func(l Expr, a bool, r Expr, b bool) {
			for _, either := range allParts(l, !a) { // one of them is enough for l to come out as a
				when, ok := asks(either, a)
				if !ok || len(when) == 0 {
					continue
				}
				for _, part := range allParts(r, b) {
					if then, ok := says(part, b); ok && len(then) > 0 && len(p.promised) < 64 {
						p.promised = append(p.promised, &onlyIf{when, then})
					}
				}
			}
		}
		add(l, a, r, b)
		add(r, !b, l, !a)
	}
	x, ok := e.(*BinaryExpr)
	if !ok {
		return
	}
	switch x.Op {
	case "&&":
		for _, part := range allParts(e, true) {
			if cs, ok := says(part, true); ok {
				p.addNew(cs)
			} else {
				p.splitPromise(part, look, env)
			}
		}
	case "==>":
		link(x.Left, true, x.Right, true)
	case "||":
		link(x.Left, false, x.Right, true)
	case "==":
		if p.typeOf(x.Left, look).Name == "bool" && p.typeOf(x.Right, look).Name == "bool" {
			link(x.Left, true, x.Right, true)
			link(x.Left, false, x.Right, false)
		}
	}
}

// allParts are the parts that all hold when e came out as truth.
func allParts(e Expr, truth bool) []Expr {
	if x, ok := e.(*BinaryExpr); ok && (x.Op == "&&" && truth || x.Op == "||" && !truth) {
		return append(allParts(x.Left, truth), allParts(x.Right, truth)...)
	}
	return []Expr{e}
}

// atoms adds the names l is made of to into, those inside its products and quotients too.
func (l lin) atoms(into map[string]bool) {
	for v := range l.c {
		if into[v] {
			continue
		}
		into[v] = true
		if at, ok := lookupNIAAtom(v); ok {
			at.Left.atoms(into)
			at.Right.atoms(into)
		}
	}
}

// settlePromises uses the promises whose condition is now known to hold. Those before the known-th
// were tried with the first old facts; as a full try is slow, one waits for a fact about its condition.
func (p *prover) settlePromises(old, known int) {
	touches := func(c cons, names map[string]bool) bool {
		own := map[string]bool{}
		c.L.atoms(own)
		for v := range own {
			if names[v] {
				return true
			}
		}
		return false
	}
	facts := map[string]bool{}
	for _, f := range p.facts[:old] {
		f.L.atoms(facts)
	}
	for len(p.promised) > 0 {
		news := map[string]bool{}
		for _, f := range p.facts[old:] {
			f.L.atoms(news)
		}
		maps.Copy(facts, news)
		old = len(p.facts)
		var wait []*onlyIf
		for i, o := range p.promised {
			holds := i >= known || slices.ContainsFunc(o.when, func(c cons) bool { return touches(c, news) })
			// Skip what the ranges show to be false, or what only they could show and do not.
			holds = holds && !slices.ContainsFunc(o.when, func(c cons) bool {
				return p.bx.refutes(c) || !p.bx.proves(c) && !touches(c, facts) && !hasAnyNIA(nil, nil, c)
			})
			for _, c := range o.when {
				if holds {
					_, holds = proveSure(p.bx, p.facts, c)
				}
			}
			if holds {
				p.addNew(o.then)
			} else {
				wait = append(wait, o)
			}
		}
		if len(wait) == len(p.promised) {
			return
		}
		p.promised, known = wait, len(wait)
	}
}

const ownParam = "#" // marks fn's own parameters while lentWrites reads its body

// lentWrites says which fields of its i-th parameter, a struct lent with `mut`, fn may change;
// all means any of them.
func (p *prover) lentWrites(fn *FnDecl, i int) (fields map[string]bool, all bool) {
	if p.lentEff == nil {
		p.lentEff = map[*FnDecl]*effects{}
		type job struct {
			fn     *FnDecl
			inside map[string]bool
		}
		var jobs []job
		for _, f := range p.funcs {
			if len(f.Body) == 0 || f.Ghost {
				continue
			}
			for _, prm := range f.Params {
				if _, ok := p.structs[prm.Type.Name]; ok && prm.Mode == ModeMut {
					inside := map[string]bool{}
					writtenInClosures(f.Body, inside)
					jobs = append(jobs, job{f, inside})
					p.lentEff[f] = noEffects()
					break
				}
			}
		}
		for changed := true; changed; {
			changed = false
			for _, j := range jobs {
				types := map[string]TypeRef{}
				for _, prm := range j.fn.Params {
					types[prm.Name] = prm.Type
				}
				s := &effScan{p: p, eff: noEffects(), outer: func(n string) (string, TypeRef, bool) {
					ty, ok := types[n]
					return ownParam + n, ty, ok
				}}
				s.stmts(j.fn.Body)
				for n := range j.inside {
					s.eff.places[ownParam+n] = true
				}
				now := p.lentEff[j.fn]
				before := len(now.places)
				now.addAll(s.eff)
				changed = changed || len(now.places) != before
			}
		}
	}
	eff := p.lentEff[fn]
	own := ownParam + fn.Params[i].Name
	if eff == nil || eff.places[own] {
		return nil, true
	}
	fields = map[string]bool{}
	for k := range eff.places {
		if f, ok := strings.CutPrefix(k, own+"."); ok {
			fields[f] = true
		}
	}
	return fields, false
}

// lendWhole records what a call changes in the by-value struct variable e that it borrows; false
// when that is not known field by field.
func (s *effScan) lendWhole(e Expr, fn *FnDecl, i int) bool {
	id, ok := e.(*IdentExpr)
	if !ok || s.outer == nil {
		return false
	}
	if _, isLocal := s.local(id.Name); isLocal {
		return false
	}
	key, ty, ok := s.outer(id.Name)
	if !ok || !sameType(ty, fn.Params[i].Type) || s.p.structs[ty.Name] == nil {
		return false
	}
	if !strings.HasPrefix(key, ownParam) && !s.p.byValueStruct(key) {
		return false
	}
	s.lending = true
	defer func() { s.lending = false }()
	fields, all := s.p.lentWrites(fn, i)
	if all {
		s.writeVar(id.Name)
		return true
	}
	for f := range fields {
		s.writeField(id.Name, f)
	}
	return true
}

// keptRules are the variables of a struct with a rule that a loop changes only by lending the whole
// variable to calls. Each call gives it back with its rule, so the rule holds before every pass.
func (p *prover) keptRules(s *WhileStmt, eff *effects) []*pvar {
	es := &effScan{p: p, eff: noEffects(), outer: p.outer, direct: map[string]bool{}}
	es.scoped(func() {
		es.expr(s.Cond)
		es.stmts(s.Body)
	})
	var out []*pvar
	seen := map[string]bool{}
	for i := len(p.scopes) - 1; i >= 0; i-- {
		for name, v := range p.scopes[i] {
			sd := p.ruled(v.ty)
			if seen[name] || sd == nil || !p.trustsRules() || !p.byValueStruct(v.key) || p.unstable[v.key] ||
				p.isCaptured(v.key) || es.direct[v.key] || !p.changes(eff, v, sd) {
				continue
			}
			doubts := p.doubts
			status, _, _ := p.judgeRule(sd, p.readPlace(v.key, v.ty))
			if status == ruleProven && p.doubts == doubts {
				out = append(out, v)
			}
			p.doubts = doubts
		}
		for name := range p.scopes[i] {
			seen[name] = true
		}
	}
	return out
}

func (p *prover) changes(eff *effects, v *pvar, sd *StructDecl) bool {
	for _, f := range sd.Fields {
		if p.hits(eff, fmt.Sprintf("%s.%s", v.key, f.Name)) {
			return true
		}
	}
	return false
}

func (p *prover) assumeRules(vs []*pvar) {
	for _, v := range vs {
		p.assumeRule(p.readPlace(v.key, v.ty))
	}
}
