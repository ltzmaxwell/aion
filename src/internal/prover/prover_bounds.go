package prover

import (
	"fmt"
	"slices"
)

// checkBoundRefinements verifies Liskov behavioral subtyping (contravariant requires,
// covariant ensures) for all recorded generic bound instantiations and interface upcasts.
func (p *prover) checkBoundRefinements(f *File) *Diagnostic {
	for _, br := range f.BoundRefinements {
		// 1. Contravariant requires: Iface.requires ==> Concrete.requires
		reqClaims, reqKeys, _ := promiseParts(br.Concrete, "requires")
		_, ifaceReqKeys, _ := promiseParts(br.Iface, "requires")
		for i, k := range reqKeys {
			if slices.Contains(ifaceReqKeys, k) {
				continue
			}
			if !p.followsRefinement("requires", reqClaims[i], br.Concrete, br.Iface, nil) {
				return &Diagnostic{
					ErrorCode:     "E301_CONTRACT_VIOLATION",
					File:          br.File,
					Span:          br.Span,
					Message:       fmt.Sprintf("%s: method %q has stricter requires (%s) than %s.%s", br.Context, sourceTypes(br.Concrete.Name), claimOf(reqClaims[i]), sourceType(br.IfaceName), br.MethName),
					SuggestedEdit: fmt.Sprintf("weaken the requires of %s so every caller satisfying %s.%s is accepted", sourceTypes(br.Concrete.Name), sourceType(br.IfaceName), br.MethName),
				}
			}
		}
		// 2. Covariant ensures: (Iface.requires && Concrete.ensures) ==> Iface.ensures
		ensClaims, ensKeys, _ := promiseParts(br.Iface, "ensures")
		_, concEnsKeys, _ := promiseParts(br.Concrete, "ensures")
		for i, k := range ensKeys {
			if slices.Contains(concEnsKeys, k) {
				continue
			}
			if !p.followsRefinement("ensures", ensClaims[i], br.Iface, br.Concrete, br.Iface) {
				return &Diagnostic{
					ErrorCode:     "E301_CONTRACT_VIOLATION",
					File:          br.File,
					Span:          br.Span,
					Message:       fmt.Sprintf("%s: method %q does not guarantee ensures (%s) of %s.%s", br.Context, sourceTypes(br.Concrete.Name), claimOf(ensClaims[i]), sourceType(br.IfaceName), br.MethName),
					SuggestedEdit: fmt.Sprintf("strengthen the ensures of %s to imply %s", sourceTypes(br.Concrete.Name), claimOf(ensClaims[i])),
				}
			}
		}
	}
	return nil
}

// followsRefinement checks whether `to`'s contracts (plus optional `preCtx` requires when proving ensures)
// imply `claim` (written in `from`'s parameter namespace).
func (p *prover) followsRefinement(kind string, claim Expr, from, to, preCtx *FnDecl) bool {
	bx := box{}
	var facts []cons
	env := func(fn *FnDecl, allowMut bool) map[string]lin {
		out := map[string]lin{}
		put := func(name, key string, ty TypeRef) {
			if name != "" && isIntType(ty.Name) {
				out[name] = linVar(key)
				tightenIntTypeBounds(bx, key, ty.Name)
			}
		}
		for i, prm := range fn.Params {
			if allowMut || prm.Mode != ModeMut {
				put(prm.Name, fmt.Sprintf("#%d", i), prm.Type)
			}
		}
		put("result", "#result", fn.RetType)
		for i, rt := range fn.RetTypes {
			put(fmt.Sprintf("r%d", i), fmt.Sprintf("#r%d", i), rt)
		}
		return out
	}
	allowMut := kind == "requires"
	if preCtx != nil && kind == "ensures" {
		preEnv := env(preCtx, false)
		for _, ct := range preCtx.Contracts {
			if ct.Kind == "requires" || ct.Kind == "preserves" {
				if cs, ok := p.clauseFacts(ct.Expr, preCtx, preEnv); ok {
					for _, c := range cs {
						addFact(bx, &facts, c)
					}
				}
			}
		}
	}
	have := env(to, allowMut)
	for _, ct := range to.Contracts {
		if ct.Kind == kind || ct.Kind == "preserves" {
			if cs, ok := p.clauseFacts(ct.Expr, to, have); ok {
				for _, c := range cs {
					addFact(bx, &facts, c)
				}
			}
		}
	}
	cs, ok := p.clauseFacts(claim, from, env(from, allowMut))
	if ok {
		cs, ok = constraints(claim, env(from, allowMut))
	}
	for _, c := range cs {
		ok = ok && provesRel(bx, facts, c)
	}
	return ok
}
