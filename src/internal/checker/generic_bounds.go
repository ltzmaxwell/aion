package checker

import "fmt"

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
// recorded in f.MonoBounds.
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

	for _, mb := range f.MonoBounds {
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
			sm := sub.Method(m.Name)
			if sm == nil {
				continue
			}
			f.BoundRefinements = append(f.BoundRefinements, boundRefinement{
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
		f.BoundRefinements = append(f.BoundRefinements, boundRefinement{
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
