package main

import (
	"fmt"
	"slices"
)

func isBuiltinBound(name string) bool {
	return name == "any" || name == "comparable" || name == "Send"
}

func fnHasNoPanic(fn *FnDecl) bool {
	if fn == nil {
		return false
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "nopanic" {
			return true
		}
	}
	return false
}

// checkGenericBounds validates all declared generic type parameter bounds on templates
// (even uninstantiated ones) and verifies every concrete monomorphized instantiation
// recorded in f.monoBounds.
func (c *Checker) checkGenericBounds(f *File) *Diagnostic {
	checkDeclBounds := func(ownerFile string, tbounds []TypeParamBound) *Diagnostic {
		ef := ownerFile
		if ef == "" {
			ef = f.Path
		}
		for _, tb := range tbounds {
			for _, b := range tb.Bounds {
				if isBuiltinBound(b.Name) {
					continue
				}
				if c.ifaces[b.Name] == nil {
					return diagAt(ef, b.Span, "E200_TYPE_ERROR",
						fmt.Sprintf("generic bound %q on type parameter %s is not a known interface", sourceType(b.Name), tb.Param))
				}
			}
		}
		return nil
	}

	for _, sd := range f.Structs {
		if !sd.Imported && len(sd.TypeParamBounds) > 0 {
			if err := checkDeclBounds(sd.File, sd.TypeParamBounds); err != nil {
				return err
			}
		}
	}
	for _, ed := range f.Enums {
		if !ed.Imported && len(ed.TypeParamBounds) > 0 {
			if err := checkDeclBounds(ed.File, ed.TypeParamBounds); err != nil {
				return err
			}
		}
	}
	for _, fn := range f.Funcs {
		if !fn.Imported && len(fn.TypeParamBounds) > 0 {
			if err := checkDeclBounds(fn.File, fn.TypeParamBounds); err != nil {
				return err
			}
		}
	}

	for _, id := range f.Interfaces {
		if !id.Imported && isBuiltinBound(id.Name) {
			ef := id.File
			if ef == "" {
				ef = f.Path
			}
			return diagAt(ef, id.NameSpan, "E200_TYPE_ERROR",
				fmt.Sprintf("interface name %q is reserved for a built-in generic constraint", id.Name))
		}
	}

	prevFile := c.file
	prevPkg := c.pkg
	defer func() {
		c.file = prevFile
		c.pkg = prevPkg
	}()
	c.pkg = f.Package

	for _, mb := range f.monoBounds {
		c.file = mb.File
		if c.file == "" {
			c.file = f.Path
		}
		if mb.Pkg != "" {
			c.pkg = mb.Pkg
		} else {
			c.pkg = f.Package
		}
		for _, b := range mb.Bounds {
			switch b.Name {
			case "any":
				continue
			case "comparable":
				if why := c.noEquality(mb.Concrete, ""); why != "" {
					return diagAt(c.file, mb.Span, "E200_TYPE_ERROR",
						fmt.Sprintf("type %s does not satisfy comparable bound on %s.%s: %s",
							formatTypeRefShort(mb.Concrete), plainTypeName(mb.TemplateName), mb.TypeParam, why))
				}
			case "Send":
				if nonSend, why := c.typeIsNonSend(mb.Concrete, nil); nonSend {
					return &Diagnostic{
						ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
						File:          c.file,
						Span:          mb.Span,
						Message:       fmt.Sprintf("type %s does not satisfy Send bound on %s.%s (%s)", formatTypeRefShort(mb.Concrete), plainTypeName(mb.TemplateName), mb.TypeParam, why),
						SuggestedEdit: "use a Send value type (avoid Ref[T], Weak[T], IdMap, or non-Send closures/interfaces)",
					}
				}
			default:
				id := c.ifaces[b.Name]
				if id == nil {
					return diagAt(c.file, mb.Span, "E200_TYPE_ERROR",
						fmt.Sprintf("generic bound %q on %s.%s is not a known interface", sourceType(b.Name), plainTypeName(mb.TemplateName), mb.TypeParam))
				}
				if err := c.checkIfaceSatisfiedMode(nil, mb.Concrete, b.Name, mb.Span, true); err != nil {
					return err
				}
				c.recordIfaceRefinements(f, mb.Concrete, id, fmt.Sprintf("generic bound %s on %s.%s", sourceType(b.Name), plainTypeName(mb.TemplateName), mb.TypeParam), mb.Span)
			}
		}
	}
	return nil
}

// recordIfaceRefinements queues Liskov contract refinement checks between concrete (or sub-interface)
// type `got` and target interface `id` for verification in proveFile.
func (c *Checker) recordIfaceRefinements(f *File, got TypeRef, id *InterfaceDecl, ctx string, sp Span) {
	if id == nil || got.Name == id.Name || got.Name == "nil" {
		return
	}
	sn := got.Name
	if sn == "Ref" {
		sn = got.DType
	}
	if sub := c.ifaces[sn]; sub != nil {
		for _, m := range id.Methods {
			sm := sub.method(m.Name)
			if sm == nil {
				continue
			}
			f.boundRefinements = append(f.boundRefinements, boundRefinement{
				Context:   ctx,
				Concrete:  &FnDecl{Name: sub.Name + "." + sm.Name, Params: sm.Params, RetType: sm.RetType, RetTypes: sm.RetTypes, Contracts: sm.Contracts},
				Iface:     &FnDecl{Name: id.Name + "." + m.Name, Params: m.Params, RetType: m.RetType, RetTypes: m.RetTypes, Contracts: m.Contracts},
				IfaceName: id.Name,
				MethName:  m.Name,
				File:      c.file,
				Span:      sp,
			})
		}
		return
	}
	for _, m := range id.Methods {
		mfn := c.findMethod(sn, m.Name)
		if mfn == nil || len(mfn.Params) == 0 {
			continue
		}
		f.boundRefinements = append(f.boundRefinements, boundRefinement{
			Context:   ctx,
			Concrete:  &FnDecl{Name: mfn.Name, Params: mfn.Params[1:], RetType: mfn.RetType, RetTypes: mfn.RetTypes, Contracts: mfn.Contracts},
			Iface:     &FnDecl{Name: id.Name + "." + m.Name, Params: m.Params, RetType: m.RetType, RetTypes: m.RetTypes, Contracts: m.Contracts},
			IfaceName: id.Name,
			MethName:  m.Name,
			File:      c.file,
			Span:      sp,
		})
	}
}

// checkBoundRefinements verifies Liskov behavioral subtyping (contravariant requires,
// covariant ensures) for all recorded generic bound instantiations and interface upcasts.
func (p *prover) checkBoundRefinements(f *File) *Diagnostic {
	for _, br := range f.boundRefinements {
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
