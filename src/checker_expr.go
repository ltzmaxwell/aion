package main

import (
	"fmt"
	"strings"
)

func (c *Checker) checkExpr(e Expr) (TypeRef, *Diagnostic) {
	ce, call := e.(*CallExpr)
	whole := call && c.wholeCall == ce
	ty, err := c.checkExprInner(e)
	if call && !whole && err == nil {
		if n := len(resultsOf(c.structs, ty)); n > 0 {
			name := sourceNames(ce.Callee)
			err = c.typeErr(ce.Span, "%s returns %d values; take them with `a, b := %s(...)`", name, n, name)
		}
	}
	if err == nil && idmapInContainer(ty) {
		return TypeRef{}, c.idmapContainerErr(ty)
	}
	if err == nil {
		err = c.checkLeftTypeArgs(e)
	}
	if err == nil && c.exprTypes != nil && e != nil {
		c.exprTypes[e] = ty
	}
	return ty, err
}

// checkLeftTypeArgs refuses `f[str](3)` when f is not generic. A use of a generic was replaced
// by its copy, so type arguments that are still here would be ignored.
func (c *Checker) checkLeftTypeArgs(e Expr) *Diagnostic {
	switch ex := e.(type) {
	case *CallExpr:
		name := ex.Callee
		if dot := strings.LastIndexByte(name, '.'); dot > 0 && c.enums[name[:dot]] != nil {
			name = name[:dot]
		}
		if ex.MakeType != nil {
			name = "make"
		}
		return c.noTypeArgs(name, ex.TypeArgs, ex.Span)
	case *StructLitExpr:
		return c.noTypeArgs(ex.TypeName, ex.TypeArgs, ex.Span)
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			return c.noTypeArgs(id.Name, id.TypeArgs, id.Span)
		}
	}
	return nil
}

func (c *Checker) noTypeArgs(name string, targs []TypeRef, sp Span) *Diagnostic {
	if len(targs) == 0 {
		return nil
	}
	return c.typeErr(sp, "%s", notGenericText(name, targs))
}

func notGenericText(name string, targs []TypeRef) string {
	written := make([]string, len(targs))
	for i, ta := range targs {
		written[i] = strings.TrimPrefix(typeSourceSpell(ta), "#const:")
	}
	return fmt.Sprintf("%q is not generic; remove `[%s]` after it", sourceNames(name), strings.Join(written, ", "))
}

func (c *Checker) checkExprInner(e Expr) (TypeRef, *Diagnostic) {
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return TypeRef{Name: "u64", Span: ex.Span}, nil
		}
		return TypeRef{Name: "i64", Span: ex.Span}, nil

	case *FloatLitExpr:
		return TypeRef{Name: "f32", Span: ex.Span}, nil

	case *BoolLitExpr:
		return TypeRef{Name: "bool", Span: ex.Span}, nil

	case *NilLitExpr:
		return TypeRef{Name: "nil", Span: ex.Span}, nil

	case *StrLitExpr:
		return TypeRef{Name: "str", Span: ex.Span}, nil

	case *UnaryExpr:
		ty, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		return c.unaryType(ex, ty)

	case *TryExpr:
		opTy, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		opEd := c.enums[opTy.Name]
		if !isBuiltinResult(opEd) && !isBuiltinOption(opEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("`?` only applies to built-in `Result[T, E]` or `Option[T]`, got %s", formatTypeRefShort(opTy)),
				SuggestedEdit: "return `Result[T, E]` or `Option[T]` to propagate with `?`",
			}
		}
		if c.cur == nil || len(c.cur.RetTypes) > 0 || isVoid(c.cur.RetType) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       "`?` can only be used inside a function or closure returning `Result[T, E]` or `Option[T]`",
				SuggestedEdit: "change the enclosing return type to `Result[T, E]` / `Option[T]` or handle with `match`",
			}
		}
		retEd := c.enums[c.cur.RetType.Name]
		if isBuiltinResult(opEd) {
			if isBuiltinOption(retEd) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       "cannot use `?` on `Result[T, E]` inside a function returning `Option[U]`",
					SuggestedEdit: "handle the `Result` with `match` or change the return type to `Result[U, E]`",
				}
			}
			if !isBuiltinResult(retEd) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot use `?` on `Result[T, E]` in function %q returning %s", c.cur.Name, formatTypeRefShort(c.cur.RetType)),
					SuggestedEdit: "return `Result[U, E]` from the enclosing function or handle with `match`",
				}
			}
			if !sameTypeRef(opEd.OriginArgs[1], retEd.OriginArgs[1]) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("`?` error type mismatch: expression has error type %s, enclosing function %q returns error type %s", formatTypeRefShort(opEd.OriginArgs[1]), c.cur.Name, formatTypeRefShort(retEd.OriginArgs[1])),
					SuggestedEdit: "map the error explicitly with `match` before returning",
				}
			}
			valTy := opEd.OriginArgs[0]
			return capMarked(valTy, c.typeContainsCap(valTy, nil)), nil
		}
		// isBuiltinOption(opEd)
		if isBuiltinResult(retEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       "cannot use `?` on `Option[T]` inside a function returning `Result[U, E]`",
				SuggestedEdit: "convert the `Option` to `Result` explicitly with `match` or `??`",
			}
		}
		if !isBuiltinOption(retEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot use `?` on `Option[T]` in function %q returning %s", c.cur.Name, formatTypeRefShort(c.cur.RetType)),
				SuggestedEdit: "return `Option[U]` from the enclosing function or provide a default with `??`",
			}
		}
		valTy := opEd.OriginArgs[0]
		return capMarked(valTy, c.typeContainsCap(valTy, nil)), nil

	case *CoalesceExpr:
		lTy, err := c.checkExpr(ex.Left)
		if err != nil {
			return TypeRef{}, err
		}
		lEd := c.enums[lTy.Name]
		if isBuiltinResult(lEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          ex.Span,
				Message:       "`??` only works on `Option[T]`, not `Result[T, E]`",
				SuggestedEdit: "propagate errors with `?`, handle with `match`, or use `UnwrapResultOr` of `std/result`",
			}
		}
		if !isBuiltinOption(lEd) {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("`??` requires an `Option[T]` left-hand operand, got %s", formatTypeRefShort(lTy)),
			}
		}
		valTy := lEd.OriginArgs[0]
		rTy, err := c.checkExpr(ex.Right)
		if err != nil {
			return TypeRef{}, err
		}
		if err := c.checkStore(ex.Right, rTy, valTy, ex.Span, "`??` fallback"); err != nil {
			return TypeRef{}, err
		}
		if err := c.checkNotScopedEscape(rTy, ex.Span, "the fallback of `??`"); err != nil {
			return TypeRef{}, err
		}
		return capMarked(valTy, c.typeContainsCap(valTy, nil)), nil

	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, ok2 := c.enums[id.Name]; ok2 {
				for _, v := range ed.Variants {
					if v.Name == ex.Field {
						if v.HasType {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E200_TYPE_ERROR",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("enum variant %s.%s requires a payload argument", ed.Name, v.Name),
							}
						}
						return TypeRef{Name: ed.Name, Span: ex.Span}, nil
					}
				}
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      ex.Span,
					Message:   fmt.Sprintf("enum %q has no variant %q", ed.Name, ex.Field),
				}
			}
		}
		ty, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		sn := ty.Name
		if ty.Name == "Ref" {
			sn = ty.DType
		}
		sd, ok := c.structs[sn]
		if !ok {
			if mt, err := c.methodAsValue(ex, ty); mt.Name != "" || err != nil {
				return mt, err
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("cannot access field %q on non-struct type %q", ex.Field, writtenType(ty)),
			}
		}
		for _, fld := range sd.Fields {
			if fld.Name == ex.Field {
				if err := c.checkFieldVisible(sd, fld.Name, ex.Span); err != nil {
					return TypeRef{}, err
				}
				return capMarked(fld.Type, c.typeContainsCap(ty, nil)), nil
			}
		}
		if mt, err := c.methodAsValue(ex, ty); mt.Name != "" || err != nil {
			return mt, err
		}
		return TypeRef{}, withNearName(&Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      c.file,
			Span:      ex.Span,
			Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, ex.Field),
		}, ex.Field, fieldNames(sd))

	case *StructLitExpr:
		if isCapType(ex.TypeName) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_FORGE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot forge capability ticket %q via struct literal", ex.TypeName),
				SuggestedEdit: fmt.Sprintf("accept %q as a parameter derived from `main(os OS)`", ex.TypeName),
			}
		}
		sd, ok := c.structs[ex.TypeName]
		if !ok {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("unknown struct type %q", ex.TypeName),
			}
		}
		if sd.WeakOf != nil {
			if err := c.checkTypeKnown(*sd.WeakOf, ex.Span); err != nil {
				return TypeRef{}, err
			}
		}
		fieldSet := make(map[string]*StructField, len(sd.Fields))
		for idx := range sd.Fields {
			fieldSet[sd.Fields[idx].Name] = &sd.Fields[idx]
		}
		provided := make(map[string]bool, len(ex.Fields))
		for i, fld := range ex.Fields {
			var df *StructField
			if fld.Name != "" {
				var exists bool
				df, exists = fieldSet[fld.Name]
				if !exists {
					return TypeRef{}, withNearName(&Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      fld.Span,
						Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, fld.Name),
					}, fld.Name, fieldNames(sd))
				}
			} else if i >= len(sd.Fields) {
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      fld.Span,
					Message:   fmt.Sprintf("too many positional fields for struct %q", sd.Name),
				}
			} else {
				df = &sd.Fields[i]
			}
			if provided[df.Name] {
				if err := c.typeErr(fld.Span, "field %s.%s is given twice", sd.Name, df.Name); err != nil {
					return TypeRef{}, err
				}
			}
			if (fld.Name == "") != (ex.Fields[0].Name == "") {
				if err := c.typeErr(fld.Span, "struct literal %s mixes named and positional fields", sd.Name); err != nil {
					return TypeRef{}, err
				}
			}
			provided[df.Name] = true
			if err := c.checkFieldVisible(sd, df.Name, fld.Span); err != nil {
				return TypeRef{}, err
			}
			ft, err := c.checkExpr(fld.Value)
			if err != nil {
				return TypeRef{}, err
			}
			if isCapType(df.Type.Name) && ft.Name != df.Type.Name {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          fld.Span,
					Message:       fmt.Sprintf("cannot initialize capability field %s.%s (%s) from %q", sd.Name, df.Name, df.Type.Name, ft.Name),
					SuggestedEdit: fmt.Sprintf("pass a valid %s capability ticket", df.Type.Name),
				}
			}
			if err := c.checkNotScopedEscape(ft, fld.Span, "struct literal"); err != nil {
				return TypeRef{}, err
			}
			if !c.typeContainsCap(TypeRef{Name: sd.Name}, nil) {
				if err := c.refuseCapClosure(ft, fld.Span, fmt.Sprintf("field %s.%s of a struct without a capability", sd.Name, df.Name)); err != nil {
					return TypeRef{}, err
				}
			}
			if err := c.checkStore(fld.Value, ft, df.Type, fld.Span, fmt.Sprintf("field %s.%s", sd.Name, df.Name)); err != nil {
				return TypeRef{}, err
			}
		}
		for _, df := range sd.Fields {
			if c.zeroHasCap(df.Type, nil) && !provided[df.Name] {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot omit capability field %s.%s (%s) in struct literal (zero-init forging is forbidden)", sd.Name, df.Name, df.Type.Name),
					SuggestedEdit: fmt.Sprintf("provide an explicit %s capability ticket for field %q", df.Type.Name, df.Name),
				}
			}
			if !c.typeHasZero(df.Type) && !provided[df.Name] {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot omit field %s.%s (%s) in struct literal: type has no zero value", sd.Name, df.Name, writtenType(df.Type)),
					SuggestedEdit: fmt.Sprintf("provide an explicit value for field %q", df.Name),
				}
			}
		}
		return TypeRef{Name: ex.TypeName, Span: ex.Span}, nil

	case *FnLitExpr:
		flExtra := map[string]TypeRef{"result": ex.RetType}
		if err := c.checkParamTypes(ex.Params, ex.RetType, nil, ex.Span); err != nil {
			return TypeRef{}, err
		}
		for i, p := range ex.Params {
			for _, q := range ex.Params[:i] {
				if q.Name == p.Name && p.Name != "_" {
					if err := c.typeErr(p.Span, "duplicate parameter %q", p.Name); err != nil {
						return TypeRef{}, err
					}
				}
			}
			if mode := map[PassMode]string{ModeMut: "mut", ModeSink: "move"}[p.Mode]; mode != "" && !c.lenient {
				d := c.typeErr(p.Span, "closure parameter %q cannot be `%s`: a function value passes its arguments by value", p.Name, mode)
				d.SuggestedEdit = "capture the variable instead, return the new value, or declare a named function"
				return TypeRef{}, d
			}
			flExtra[p.Name] = p.Type
			if err := c.checkTypeRefContractPurity(p.Type, "closure parameter type"); err != nil {
				return TypeRef{}, err
			}
		}
		if err := c.checkTypeRefContractPurity(ex.RetType, "closure return type"); err != nil {
			return TypeRef{}, err
		}
		for _, ct := range ex.Contracts {
			if err := c.checkContractExprPurity(ct.Expr, "closure "+ct.Kind, flExtra); err != nil {
				return TypeRef{}, err
			}
		}
		c.noteRef(litSig(ex), inlineName, ex.Span)
		caps := c.collectClosureCaptures(ex, c.vars)
		ex.Captures = caps
		capturesCap := false
		capturesNonSend := false
		maxCapDepth := 0
		for _, capInfo := range caps {
			if outerVi, ok := c.vars[capInfo.Name]; ok {
				if capInfo.ByRef && !outerVi.mutable {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E103_IMMUTABLE_MUT",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("closure cannot mutate immutable outer binding %q", capInfo.Name),
						SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", capInfo.Name),
					}
				}
				if outerVi.lockedMut || (capInfo.ByRef && outerVi.lockedRead) {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("closure cannot capture %q while projected by an active `with` block", capInfo.Name),
						SuggestedEdit: "move closure creation outside the `with` block or capture by value",
					}
				}
				if c.typeContainsCap(capInfo.Ty, nil) || capMarked(outerVi.ty, outerVi.capturesCap).CapCapture {
					capturesCap = true
				}
				if outerVi.nonSend {
					capturesNonSend = true
				}
				if outerVi.scopedProj || outerVi.outerProj {
					if !ex.Scoped {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E105_SCOPED_ESCAPE",
							File:          c.file,
							Span:          ex.Span,
							Message:       fmt.Sprintf("scoped projection %q cannot be captured by an escaping closure", capInfo.Name),
							SuggestedEdit: "copy the value out of the projection or use a `scoped func`",
						}
					}
					ex.Scoped = true
				}
				if capInfo.ByRef || outerVi.scopedProj {
					if outerVi.scopeDepth > maxCapDepth {
						maxCapDepth = outerVi.scopeDepth
					}
				}
				if outerVi.maxCaptureDepth > maxCapDepth {
					maxCapDepth = outerVi.maxCaptureDepth
				}
			}
			if ns, _ := c.typeIsNonSend(capInfo.Ty, nil); ns {
				capturesNonSend = true
			}
			if capInfo.ByRef || capInfo.Ty.Scoped {
				ex.Scoped = true
				capturesNonSend = true
			}
		}
		if ex.Scoped && len(caps) > 0 && maxCapDepth < len(c.blockDecls) {
			maxCapDepth = len(c.blockDecls) // the captures of a scoped closure live in this block
		}
		savedVars := c.vars
		savedCur := c.cur
		savedDecls := c.blockDecls
		innerVars := make(map[string]*varInfo)
		for _, capInfo := range caps {
			outerMut := false
			outerCap := false
			outerDepth := len(savedDecls)
			outerMCD := 0
			outerMutRef := false
			outerFixed := false
			outerProj := false
			if ov, ok := savedVars[capInfo.Name]; ok {
				outerProj = ov.scopedProj || ov.outerProj
				outerMut = ov.mutable
				outerCap = ov.capturesCap
				outerDepth = ov.scopeDepth
				outerMCD = ov.maxCaptureDepth
				outerMutRef = ov.isMutRefParam
				outerFixed = ov.capFixed
			}
			innerVars[capInfo.Name] = &varInfo{
				ty:              capInfo.Ty,
				mutable:         capInfo.ByRef && outerMut,
				capturesCap:     outerCap,
				capFixed:        outerFixed,
				outerProj:       outerProj,
				scopeDepth:      outerDepth,
				maxCaptureDepth: outerMCD,
				isMutRefParam:   outerMutRef,
			}
		}
		var ptypes []TypeRef
		closDecls := make(map[string]Span, len(ex.Params))
		closDepth := len(savedDecls) + 1
		closSigCap := c.paramsHaveCap(ex.Params)
		for _, p := range ex.Params {
			pDepth := closDepth
			if p.Mode == ModeMut {
				pDepth = 0
			}
			pMCD := 0
			if p.Type.Scoped && p.Mode != ModeMut {
				pMCD = closDepth
			}
			innerVars[p.Name] = &varInfo{
				ty:              p.Type,
				mutable:         p.Mode == ModeMut,
				isMutRefParam:   p.Mode == ModeMut && p.Type.Name == "Ref",
				scopeDepth:      pDepth,
				maxCaptureDepth: pMCD,
				capturesCap:     closSigCap,
			}
			ptypes = append(ptypes, p.Type)
			closDecls[p.Name] = p.Span
		}
		savedLoops, savedBreakable := c.loops, c.breakable
		c.loops, c.breakable = 0, 0
		defer func() { c.loops, c.breakable = savedLoops, savedBreakable }()
		c.vars = innerVars
		c.cur = &FnDecl{Name: "<closure>", Params: ex.Params, RetType: ex.RetType, Pkg: savedCur.Pkg}
		c.blockDecls = append(append([]map[string]Span(nil), savedDecls...), closDecls)
		if err := c.checkContractTypes(ex.Contracts, map[string]TypeRef{"result": ex.RetType}); err != nil {
			c.vars, c.cur, c.blockDecls = savedVars, savedCur, savedDecls
			return TypeRef{}, err
		}
		if err := c.checkBody(ex.Body); err != nil {
			c.vars, c.cur, c.blockDecls = savedVars, savedCur, savedDecls
			return TypeRef{}, err
		}
		exitErr := c.checkExits(&FnDecl{Name: "closure", RetType: ex.RetType, Body: ex.Body}, ex.Span)
		c.vars = savedVars
		c.cur = savedCur
		c.blockDecls = savedDecls
		if exitErr != nil {
			return TypeRef{}, exitErr
		}
		for _, capInfo := range caps {
			if vi := innerVars[capInfo.Name]; vi != nil && vi.moved && !c.lenient {
				return TypeRef{}, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: vi.movedAt,
					Message:       fmt.Sprintf("closure moves captured variable %q, but a closure can run more than once", capInfo.Name),
					SuggestedEdit: fmt.Sprintf("pass %q to the closure as a parameter, or pass it on without `move`", capInfo.Name)}
			}
		}
		c.lastFnCaptures = caps
		for _, capInfo := range caps {
			c.lastFnCaptures = append(c.lastFnCaptures[:len(c.lastFnCaptures):len(c.lastFnCaptures)], c.heldCaptures(capInfo.Name)...)
		}
		c.lastMaxCaptureDepth = maxCapDepth
		rt := ex.RetType
		return TypeRef{Name: "Func", Scoped: ex.Scoped, NonSend: capturesNonSend, CapCapture: capturesCap, FnParams: ptypes, FnRet: &rt, Span: ex.Span}, nil

	case *SliceExpr:
		vi, ok := c.vars[ex.Base]
		if !ok {
			return TypeRef{}, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("undefined variable %q", ex.Base)}
		}
		if vi.moved {
			return TypeRef{}, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("use of moved variable %q", ex.Base)}
		}
		if vi.ty.Name != "Slice" && vi.ty.Name != "str" && vi.ty.Name != "Array" {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("cannot slice %q of type %s", ex.Base, writtenType(vi.ty))}
		}
		if err := c.checkIndexValue(ex.Lo); err != nil {
			return TypeRef{}, err
		}
		if err := c.checkIndexValue(ex.Hi); err != nil {
			return TypeRef{}, err
		}
		if vi.lockedMut {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot slice %q while mutably projected by an active `with mut` block", ex.Base),
				SuggestedEdit: "access it through the `with mut` projection variable instead",
			}
		}
		if vi.ty.Name == "Array" {
			el := c.elemType(vi.ty, ex.Span)
			ec := el
			return TypeRef{Name: "Slice", DType: containerElemKey(el), Inner: []*TypeRef{&ec}, Span: ex.Span}, nil
		}
		return vi.ty, nil

	case *IndexExpr:
		if ex.BaseExpr != nil {
			bty, err := c.checkExpr(ex.BaseExpr)
			if err != nil {
				return TypeRef{}, err
			}
			if c.specMap(bty) {
				return c.mapIndexType(ex, bty)
			}
			if err := c.checkIndexValue(ex.Index); err != nil {
				return TypeRef{}, err
			}
			if bty.Name == "str" {
				return TypeRef{Name: "i64", Span: ex.Span}, nil
			}
			if bty.Name == "Slice" || bty.Name == "Array" {
				return c.elemType(bty, ex.Span), nil
			}
			return TypeRef{}, &Diagnostic{ErrorCode: "E205_NOT_A_TENSOR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("cannot index value of type %s", bty.Name)}
		}
		vi, err := c.indexableVar(ex.Base, ex.Span, false)
		if err != nil {
			return TypeRef{}, err
		}
		if c.specMap(vi.ty) {
			return c.mapIndexType(ex, vi.ty)
		}
		if err := c.checkIndexValue(ex.Index); err != nil {
			return TypeRef{}, err
		}
		if vi.ty.Name == "str" {
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		return c.elemType(vi.ty, ex.Span), nil

	case *IdentExpr:
		if ex.Name == "_" {
			return TypeRef{}, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: ex.Span,
				Message: "cannot use _ as a value: it names nothing"}
		}
		vi, ok := c.vars[ex.Name]
		if !ok {
			if fn, ok2 := c.funcs[ex.Name]; ok2 {
				if c.strictCaps && fn.ExternABI != "" {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_MISSING",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("ambient extern %q function %q cannot be used as a value in strict capability mode", fn.ExternABI, fn.Name),
						SuggestedEdit: "use capability tickets instead of ambient FFI in strict capability mode",
					}
				}
				if err := c.checkFnVisible(fn, ex.Span); err != nil {
					return TypeRef{}, err
				}
				var ptypes []TypeRef
				for _, p := range fn.Params {
					if p.Mode == ModeMut || p.Mode == ModeSink {
						modeName := "mut"
						if p.Mode == ModeSink {
							modeName = "sink"
						}
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E200_TYPE_ERROR",
							File:          c.file,
							Span:          ex.Span,
							Message:       fmt.Sprintf("cannot use function %q with `%s` parameter %q as a first-class function value", fn.Name, modeName, p.Name),
							SuggestedEdit: "wrap the call in a closure or remove `mut`/`sink` from the parameter",
						}
					}
					ptypes = append(ptypes, p.Type)
				}
				if d := c.secretResultHidden(fn, ex.Span, "a function value"); d != nil {
					return TypeRef{}, d
				}
				if d := c.checkGhostCallee(fn, ex.Span, "a function value"); d != nil {
					return TypeRef{}, d
				}
				c.noteRef(fn, fn.Name, ex.Span)
				rt := fn.RetType
				if len(fn.RetTypes) > 1 {
					rt = c.funcAsValue(ex, fn)
				}
				return TypeRef{Name: "Func", Scoped: false, FnParams: ptypes, FnRet: &rt, Span: ex.Span}, nil
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("undefined variable %q", ex.Name) + typedCase(ex.Name),
			}
		}
		if vi.moved {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("use of moved variable %q (moved by `sink` at line %d)", ex.Name, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("use `borrow %s` instead of `sink %s`", ex.Name, ex.Name),
			}
		}
		if vi.lockedMut {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot access %q while mutably projected by an active `with mut` block", ex.Name),
				SuggestedEdit: "access it through the `with mut` projection variable instead",
			}
		}
		if err := c.checkClosureNotLocked(vi, ex.Name, ex.Span); err != nil {
			return TypeRef{}, err
		}
		if len(vi.capturedVars) > 0 {
			c.lastFnCaptures = c.heldCaptures(ex.Name)
		}
		c.lastMaxCaptureDepth = vi.maxCaptureDepth
		ty := capMarked(vi.ty, vi.capturesCap)
		ty.NonSend = ty.NonSend || ty.Name == "Func" && vi.nonSend
		return ty, nil

	case *QuantExpr:
		// Typecheck quantifier binders in a nested lexical scope.
		savedKey, hadKey := c.vars[ex.KeyVar]
		var savedVal *varInfo
		hadVal := false
		if ex.ValVar != "" {
			savedVal, hadVal = c.vars[ex.ValVar]
		}
		if ex.Collection != nil {
			colTy, err := c.checkExpr(ex.Collection)
			if err != nil {
				return TypeRef{}, err
			}
			elemTy := TypeRef{Name: "i64", Span: ex.Span}
			if colTy.Name == "Slice" || colTy.Name == "Array" {
				elemTy = c.elemType(colTy, ex.Span)
			}
			if ex.ValVar != "" {
				c.vars[ex.KeyVar] = &varInfo{ty: TypeRef{Name: "i64", Span: ex.Span}}
				c.vars[ex.ValVar] = &varInfo{ty: elemTy}
			} else {
				c.vars[ex.KeyVar] = &varInfo{ty: elemTy}
			}
		} else if ex.VarType != nil {
			c.vars[ex.KeyVar] = &varInfo{ty: *ex.VarType}
		} else {
			c.vars[ex.KeyVar] = &varInfo{ty: TypeRef{Name: "i64", Span: ex.Span}}
		}
		if ex.Where != nil {
			if _, err := c.checkExpr(ex.Where); err != nil {
				return TypeRef{}, err
			}
		}
		if _, err := c.checkExpr(ex.Body); err != nil {
			return TypeRef{}, err
		}
		if hadKey {
			c.vars[ex.KeyVar] = savedKey
		} else {
			delete(c.vars, ex.KeyVar)
		}
		if ex.ValVar != "" {
			if hadVal {
				c.vars[ex.ValVar] = savedVal
			} else {
				delete(c.vars, ex.ValVar)
			}
		}
		return TypeRef{Name: "bool", Span: ex.Span}, nil

	case *BinaryExpr:
		lt, err := c.checkExpr(ex.Left)
		if err != nil {
			return TypeRef{}, err
		}
		rt, err := c.checkExpr(ex.Right)
		if err != nil {
			return TypeRef{}, err
		}
		return c.binaryType(ex, lt, rt)

	case *CallExpr:
		wholeCall := c.wholeCall == ex
		c.wholeCall = nil
		var ifaceCall *IfaceMethod // set for a call through an interface value
		var ifaceRecv string
		// Resolve Go/Gno-style struct method calls: `a.deposit(150)` -> `Vault.deposit(mut a, 150)`.
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			if _, isFn := c.funcs[ex.Callee]; !isFn {
				recvName := ex.Callee[:dot]
				methName := ex.Callee[dot+1:]
				if _, isEnum := c.enums[recvName]; !isEnum {
					if vi, ok := c.vars[recvName]; ok {
						if vi.moved {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E101_USE_AFTER_MOVE",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("use of moved variable %q in method call %s", recvName, methName),
							}
						}
						if isCapType(vi.ty.Name) {
							if c.cur != nil && (c.cur.Attr == "pure" || c.cur.Attr == "kernel") {
								return TypeRef{}, &Diagnostic{
									ErrorCode:     "E106_IMPURE_EFFECT",
									File:          c.file,
									Span:          ex.Span,
									Message:       fmt.Sprintf("@%s function %q cannot invoke capability method %s.%s", c.cur.Attr, c.cur.Name, vi.ty.Name, methName),
									SuggestedEdit: "remove the capability call or drop `@" + c.cur.Attr + "`",
								}
							}
							spec, okCap := capMethodLookup(vi.ty.Name, methName, ex.Span)
							if !okCap {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("capability %q has no method %q", vi.ty.Name, methName),
								}
							}
							if diag := c.sandbox.CheckCapMethod(vi.ty.Name, methName, c.file, ex.Span); diag != nil {
								return TypeRef{}, diag
							}
							if len(ex.Args) != spec.nArgs {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("capability method %s.%s expects %d argument(s), got %d", vi.ty.Name, methName, spec.nArgs, len(ex.Args)),
								}
							}
							var atys []TypeRef
							for idx, a := range ex.Args {
								aty, err := c.checkExpr(a.Expr)
								if err != nil {
									return TypeRef{}, err
								}
								atys = append(atys, aty)
								if vi.ty.Name == "Spawn" && methName == "run" {
									if err := c.checkThreadSpawnArg(a, aty, "Spawn.run"); err != nil {
										return TypeRef{}, err
									}
								}
								if vi.ty.Name == "Clock" && methName == "timer_schedule" {
									if idx == 0 {
										if err := c.checkStore(a.Expr, aty, TypeRef{Name: "i64"}, a.Span, "argument 1 of Clock.timer_schedule"); err != nil {
											return TypeRef{}, err
										}
									} else if idx == 1 {
										if err := c.checkThreadSpawnArg(a, aty, "Clock.timer_schedule"); err != nil {
											return TypeRef{}, err
										}
									}
								}
							}
							if words, ok := capArgs[vi.ty.Name+"."+methName]; ok {
								if err := c.checkArgWords(vi.ty.Name+"."+methName, words, ex.Args, atys, ex.Span); err != nil {
									return TypeRef{}, err
								}
							}
							return spec.ret, nil
						}
						if iface, isIface := c.ifaces[vi.ty.Name]; isIface {
							im := iface.Method(methName)
							if im == nil {
								return TypeRef{}, withNearName(&Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("interface %q has no method %q", iface.Name, methName),
								}, methName, methodNames(iface))
							}
							if c.cur != nil && (c.cur.Attr == "kernel" || (c.cur.Attr == "pure" && !im.Pure)) {
								return TypeRef{}, &Diagnostic{
									ErrorCode:     "E106_IMPURE_EFFECT",
									File:          c.file,
									Span:          ex.Span,
									Message:       fmt.Sprintf("@%s function %q cannot invoke interface method %s.%s (dynamic dispatch may perform side effects)", c.cur.Attr, c.cur.Name, iface.Name, methName),
									SuggestedEdit: "call a concrete pure function or mark the interface method `@pure`",
								}
							}
							if len(ex.Args) != len(im.Params) {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("method %s.%s expects %d arguments, got %d", iface.Name, methName, len(im.Params), len(ex.Args)),
								}
							}
							if err := c.checkIfaceMethodVisible(iface, im.Name, ex.Span); err != nil {
								return TypeRef{}, err
							}
							ifaceCall, ifaceRecv = im, recvName
						} else {
							targetName, mfn := c.methodOf(vi.ty, methName)
							if mfn == nil {
								return TypeRef{}, withNearName(&Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("type %q has no method %q", writtenType(vi.ty), methName),
								}, methName, c.methodsOf(vi.ty.Name))
							}
							if mfn.Params[0].Mode == ModeMut && !vi.mutable {
								return TypeRef{}, &Diagnostic{
									ErrorCode:     "E103_IMMUTABLE_MUT",
									File:          c.file,
									Span:          ex.Span,
									Message:       fmt.Sprintf("cannot call mut method %q on immutable binding %q", methName, recvName),
									SuggestedEdit: fmt.Sprintf("declare %q with `var` or pass `mut %s`", recvName, recvName),
								}
							}
							ex.Callee = targetName
							ex.Args = append([]CallArg{{
								Mode: mfn.Params[0].Mode,
								Expr: &IdentExpr{Name: recvName, Span: ex.Span},
								Span: ex.Span,
							}}, ex.Args...)
						}
					}
				}
			}
		}

		// Check aliasing across arguments in the same call (handles plain vars,
		// field projections, and slice/map indexing via place-path overlap).
		// captures of the closures this call can run while it holds its `mut` arguments
		var callbackWrites []CaptureInfo
		if vi := c.vars[ex.Callee]; vi != nil && vi.ty.Name == "Func" {
			callbackWrites = append(callbackWrites, c.heldCaptures(ex.Callee)...)
		}
		var mutBorrowed []borrowedPlace
		var anyBorrowed []borrowedPlace
		argTypes := make([]TypeRef, 0, len(ex.Args))

		args := ex.Args
		calleeFn := c.funcs[ex.Callee]
		if err := c.checkFnVisible(calleeFn, ex.Span); err != nil {
			return TypeRef{}, err
		}
		if calleeFn != nil && calleeFn.Pkg == preludeOriginPkg {
			ret := calleeFn.RetType
			ret.Span = Span{}
			if err := c.checkTypeKnown(ret, ex.Span); err != nil {
				return TypeRef{}, err
			}
		}
		if isBuiltinName(ex.Callee) {
			// Later passes know built-ins by name. Locals were renamed, imported functions are qualified;
			// a package may reuse an outside-world name such as sleep_ms: no proof gives it a value.
			if vi := c.vars[ex.Callee]; vi != nil && vi.ty.Name == "Func" || calleeFn != nil && (c.program || !isCBuiltin(ex.Callee) || !isAmbientImpureBuiltin(ex.Callee)) {
				if err := c.typeErr(ex.Span, "%s is also a built-in function, so this call is unclear; give your own a different name", ex.Callee); err != nil {
					return TypeRef{}, err
				}
			}
		}
		var params []Param
		if ifaceCall != nil {
			params = ifaceCall.Params
			anyBorrowed = append(anyBorrowed, borrowedPlace{root: ifaceRecv, span: ex.Span})
		} else if calleeFn != nil {
			params = calleeFn.Params
		}

		for i, arg := range args {
			effMode := arg.Mode
			if arg.Mode == ModeMut {
				if err := c.checkMutWanted(ex.Callee, arg, i, params, ifaceCall != nil || calleeFn != nil); err != nil {
					return TypeRef{}, err
				}
			}
			if i < len(params) {
				if params[i].Mode == ModeMut {
					effMode = ModeMut
				} else if params[i].Mode == ModeSink {
					effMode = ModeSink
				}
			}
			if root, segs, ok := checkerPlacePath(arg.Expr); ok {
				place := borrowedPlace{root: root, segs: segs, span: arg.Span}
				placeLabel := formatPlacePath(root, segs)
				if effMode == ModeMut && (calleeFn == nil || c.cur == nil || calleeFn.Pkg == c.cur.Pkg) {
					if vi, exists := c.vars[root]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E103_IMMUTABLE_MUT",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("cannot pass immutable binding %q to `mut` parameter of %q", placeLabel, ex.Callee),
							SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", root),
						}
					}
				}
				if effMode == ModeMut || effMode == ModeSink {
					for _, prev := range mutBorrowed {
						if checkerPlacesOverlap(root, segs, prev.root, prev.segs) {
							return TypeRef{}, &Diagnostic{
								ErrorCode:     "E102_MUT_ALIAS",
								File:          c.file,
								Span:          arg.Span,
								Message:       fmt.Sprintf("cannot pass overlapping mutable/move borrow `mut %s` in the same call (first borrow at col %d)", placeLabel, prev.span.Col),
								SuggestedEdit: fmt.Sprintf("pass distinct variables or non-overlapping fields instead of %s", placeLabel),
							}
						}
					}
					if vi, exists := c.vars[root]; exists && (vi.lockedMut || vi.lockedRead) {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E102_MUT_ALIAS",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("cannot mutably borrow %q while projected by an active `with` block", placeLabel),
							SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
						}
					}
					for _, prev := range anyBorrowed {
						if checkerPlacesOverlap(root, segs, prev.root, prev.segs) {
							return TypeRef{}, &Diagnostic{
								ErrorCode:     "E102_MUT_ALIAS",
								File:          c.file,
								Span:          arg.Span,
								Message:       fmt.Sprintf("cannot mutably borrow %q while already borrowed at col %d", placeLabel, prev.span.Col),
								SuggestedEdit: "separate reads from mutable borrows",
							}
						}
					}
					mutBorrowed = append(mutBorrowed, place)
					anyBorrowed = append(anyBorrowed, place)
				} else if effMode == ModeBorrow || effMode == ModeValue {
					for _, prev := range mutBorrowed {
						if checkerPlacesOverlap(root, segs, prev.root, prev.segs) {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E102_MUT_ALIAS",
								File:      c.file,
								Span:      arg.Span,
								Message:   fmt.Sprintf("cannot borrow %q while mutably borrowed at col %d", placeLabel, prev.span.Col),
							}
						}
					}
					anyBorrowed = append(anyBorrowed, place)
				}
			}

			if c.inGhost && (effMode == ModeMut || effMode == ModeSink) {
				if root, _, ok := checkerPlacePath(arg.Expr); ok {
					if vi, exists := c.vars[root]; exists && !vi.ghost {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E306_GHOST_INTERFERENCE",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("ghost code cannot pass non-ghost variable %q as `mut`/`sink`", root),
							SuggestedEdit: "pass non-ghost values by value/borrow in ghost code, or mutate only `ghost var` bindings",
						}
					} else if exists && calleeFn != nil {
						if err := c.checkGhostRefWrite(root, true, vi.ty, arg.Span); err != nil {
							return TypeRef{}, err
						}
					}
				}
			}
			c.lastFnCaptures = nil
			c.lastMaxCaptureDepth = 0
			prevArgGhost := c.inGhost
			if calleeFn != nil && i < len(calleeFn.Params) && calleeFn.Params[i].Ghost {
				c.inGhost = true
			}
			if lit, ok := arg.Expr.(*FnLitExpr); ok {
				lent := i < len(params) && params[i].Type.Scoped
				if fv := c.vars[ex.Callee]; fv != nil && fv.ty.Name == "Func" {
					lent = i < len(fv.ty.FnParams) && fv.ty.FnParams[i].Scoped
				}
				if lent {
					lit.Scoped = true // it cannot outlive the call, so it may use a `with` name
				}
			}
			ty, err := c.checkExpr(arg.Expr)
			c.inGhost = prevArgGhost
			if err != nil {
				return TypeRef{}, err
			}
			if _, isCall := arg.Expr.(*CallExpr); ty.Name == "Func" && !isCall {
				callbackWrites = append(callbackWrites, c.lastFnCaptures...)
			}
			if i < len(params) && params[i].Mode == ModeMut {
				if err := c.checkMutArg(arg, ty, params[i], i == 0 && calleeFn != nil && calleeFn.Recv != nil); err != nil {
					return TypeRef{}, err
				}
			}
			argTypes = append(argTypes, ty)

			// Apply move semantics for `sink`
			if effMode == ModeSink {
				if id, ok := arg.Expr.(*IdentExpr); ok {
					if vi, exists := c.vars[id.Name]; exists {
						vi.moved = true
						vi.movedAt = arg.Span
					}
				}
			}
		}

		if err := c.checkCallbackWrites(callbackWrites, mutBorrowed, ex.Span); err != nil {
			return TypeRef{}, err
		}

		if ifaceCall != nil {
			for ai, a := range args {
				aty, where := argTypes[ai], fmt.Sprintf("argument %d of %s", ai+1, ex.Callee)
				if (aty.Scoped || (aty.Name == "Func" && aty.NonSend)) && !params[ai].Type.Scoped {
					if err := c.checkNotScopedEscape(aty, a.Span, "interface call "+ex.Callee); err != nil {
						return TypeRef{}, err
					}
				}
				if err := c.checkStore(a.Expr, aty, params[ai].Type, a.Span, where); err != nil {
					return TypeRef{}, err
				}
				if !c.paramsHaveCap(params) {
					if err := c.refuseCapClosure(aty, a.Span, fmt.Sprintf("interface method %q, which takes no capability", ex.Callee)); err != nil {
						return TypeRef{}, err
					}
				}
			}
			if n := len(ifaceCall.RetTypes); n > 1 && !wholeCall {
				if err := c.typeErr(ex.Span, "%s returns %d values; take them with `a, b := %s(...)`", ex.Callee, n, ex.Callee); err != nil {
					return TypeRef{}, err
				}
			}
			return capMarked(ifaceCall.RetType, c.paramsHaveCap(params)), nil
		}

		if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
			if _, isFn := c.funcs[ex.Callee]; !isFn {
				if ed, ok := c.enums[ex.Callee[:idx]]; ok {
					vName := ex.Callee[idx+1:]
					for _, v := range ed.Variants {
						if v.Name == vName {
							if !v.HasType {
								return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
									Message: fmt.Sprintf("unit variant %s.%s takes no arguments", ed.Name, v.Name)}
							}
							if len(args) != 1 {
								return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
									Message: fmt.Sprintf("enum variant %s.%s expects 1 payload argument, got %d", ed.Name, v.Name, len(args))}
							}
							if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, fmt.Sprintf("enum payload %s.%s", ed.Name, v.Name)); err != nil {
								return TypeRef{}, err
							}
							if !c.typeContainsCap(TypeRef{Name: ed.Name}, nil) {
								if err := c.refuseCapClosure(argTypes[0], args[0].Span, fmt.Sprintf("payload of %s.%s, an enum without a capability", ed.Name, v.Name)); err != nil {
									return TypeRef{}, err
								}
							}
							if err := c.checkStore(args[0].Expr, argTypes[0], v.Type, args[0].Span, fmt.Sprintf("payload of %s.%s", ed.Name, v.Name)); err != nil {
								return TypeRef{}, err
							}
							if err := c.checkArg(args[0], argTypes[0], v.Type, fmt.Sprintf("payload of %s.%s", ed.Name, v.Name)); err != nil {
								return TypeRef{}, err
							}
							return TypeRef{Name: ed.Name, Span: ex.Span}, nil
						}
					}
					return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
						Message: fmt.Sprintf("enum %q has no variant %q", ed.Name, vName)}
				}
			}
		}
		if fn, ok := c.funcs[ex.Callee]; ok {
			if fn.Ghost && !c.inGhost && !c.inSpecExpr {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ghost/lemma function %q cannot be used in a non-ghost expression", fn.Name),
					SuggestedEdit: "call lemmas as standalone statements or inside `ghost { ... }` / contracts",
				}
			}
			if c.inGhost && fn.ExternABI != "" {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ghost code cannot call extern %q function %q", fn.ExternABI, fn.Name),
					SuggestedEdit: "only call pure functions or lemmas inside ghost code",
				}
			}
			if c.strictCaps && fn.ExternABI != "" {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ambient extern %q call %q is forbidden in strict capability mode", fn.ExternABI, fn.Name),
					SuggestedEdit: "use capability tickets instead of ambient FFI in strict capability mode",
				}
			}
			if err := c.mutBoundary(fn, args); err != nil {
				return TypeRef{}, err
			}
			if len(args) != len(fn.Params) {
				self := 0
				if fn.Recv != nil {
					self = 1
				}
				if err := c.typeErr(ex.Span, "%s expects %d argument(s), got %d", fn.Name, len(fn.Params)-self, len(args)-self); err != nil {
					return TypeRef{}, err
				}
			}
			for i, at := range argTypes {
				if i >= len(fn.Params) {
					break
				}
				pt := fn.Params[i].Type
				if isCapType(pt.Name) && at.Name != pt.Name {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_FORGE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("argument %d of %s requires capability ticket %q, got %q", i+1, fn.Name, pt.Name, at.Name),
						SuggestedEdit: fmt.Sprintf("pass a valid %q capability ticket derived from `main(os OS)`", pt.Name),
					}
				}
				isAutoDerefRecv := i == 0 && fn.Recv != nil && at.Name == "Ref" && at.DType == pt.Name
				if !isAutoDerefRecv {
					if err := c.checkStoreIn(fn.Params[i].Ghost, args[i].Expr, at, pt, args[i].Span, fmt.Sprintf("argument %d of %s", i+1, fn.Name)); err != nil {
						return TypeRef{}, err
					}
				}
				if at.Scoped && !pt.Scoped {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E105_SCOPED_ESCAPE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("cannot pass scoped function value to non-scoped parameter %q of %s", fn.Params[i].Name, fn.Name),
						SuggestedEdit: fmt.Sprintf("declare parameter %q as `scoped func(...)`", fn.Params[i].Name),
					}
				}
				if at.Name == "Func" && at.NonSend && !pt.Scoped {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("cannot pass closure capturing non-thread-safe state (Ref[T]) to parameter %q of %s", fn.Params[i].Name, fn.Name),
						SuggestedEdit: fmt.Sprintf("declare parameter %q as `scoped func(...)` or avoid capturing `Ref[T]`", fn.Params[i].Name),
					}
				}
				if !c.paramsHaveCap(fn.Params) {
					if err := c.refuseCapClosure(at, args[i].Span, fmt.Sprintf("capability-free function %q", fn.Name)); err != nil {
						return TypeRef{}, err
					}
				}
			}
			if c.resolvedCalls != nil {
				c.resolvedCalls[ex] = fn
			}
			if len(fn.RetTypes) > 1 && !wholeCall {
				if err := c.typeErr(ex.Span, "%s returns %d values; take them with `a, b := %s(...)`", fn.Name, len(fn.RetTypes), fn.Name); err != nil {
					return TypeRef{}, err
				}
			}
			return capMarked(fn.RetType, c.paramsHaveCap(fn.Params)), nil
		}
		if vi, ok := c.vars[ex.Callee]; ok && vi.ty.Name == "Func" {
			if c.cur != nil && (c.cur.Attr == "pure" || c.cur.Attr == "kernel") {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E106_IMPURE_EFFECT",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("@%s function %q cannot invoke indirect function value %q", c.cur.Attr, c.cur.Name, ex.Callee),
					SuggestedEdit: "call a concrete pure function directly or drop `@" + c.cur.Attr + "`",
				}
			}
			if err := c.checkClosureNotLocked(vi, ex.Callee, ex.Span); err != nil {
				return TypeRef{}, err
			}
			if vi.ty.DType != "?" && len(argTypes) != len(vi.ty.FnParams) {
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      ex.Span,
					Message:   fmt.Sprintf("function value %q expects %d arguments, got %d", ex.Callee, len(vi.ty.FnParams), len(argTypes)),
				}
			}
			// The value's own parameters must show a capability before it may take such a closure.
			fnCap := vi.ty.DType != "?" && c.typesHaveCap(vi.ty.FnParams)
			for i, at := range argTypes {
				if !fnCap {
					if err := c.refuseCapClosure(at, args[i].Span, fmt.Sprintf("function value %q, which takes no capability", ex.Callee)); err != nil {
						return TypeRef{}, err
					}
				}
			}
			if vi.ty.DType == "?" {
				for i, at := range argTypes {
					if err := c.checkNotScopedEscape(TypeRef{Scoped: at.Scoped}, args[i].Span, "a function value of unknown type"); err != nil {
						return TypeRef{}, err
					}
				}
				return TypeRef{Name: "i64", Span: ex.Span}, nil
			}
			for i, at := range argTypes {
				if (at.Scoped || (at.Name == "Func" && at.NonSend)) && !vi.ty.FnParams[i].Scoped {
					return TypeRef{}, c.checkNotScopedEscape(at, args[i].Span, "non-scoped function call")
				}
				if err := c.checkArg(args[i], at, vi.ty.FnParams[i], fmt.Sprintf("argument %d of %s", i+1, ex.Callee)); err != nil {
					return TypeRef{}, err
				}
			}
			for i, at := range argTypes {
				if err := c.checkStore(args[i].Expr, at, vi.ty.FnParams[i], args[i].Span, fmt.Sprintf("argument %d of %s", i+1, ex.Callee)); err != nil {
					return TypeRef{}, err
				}
			}
			if vi.ty.FnRet != nil {
				return capMarked(*vi.ty.FnRet, fnCap || vi.capturesCap), nil
			}
			return TypeRef{}, nil
		}
		// Built-ins that keep a value (push, map_set, chan_send, new, ...) would hide the closure.
		into := fmt.Sprintf("built-in %q", ex.Callee)
		if ex.Callee == sliceLit {
			into = "a slice"
		}
		for i, at := range argTypes {
			if err := c.refuseCapClosure(at, args[i].Span, into); err != nil {
				return TypeRef{}, err
			}
		}
		if !strings.HasPrefix(ex.Callee, "idmap_") {
			for i, at := range argTypes {
				if at.Name == "IdMap" {
					return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
						Message: fmt.Sprintf("IdMap cannot be passed to %s: only idmap_* builtins accept it (no conversion or address)", ex.Callee)}
				}
			}
		}
		if mk := strings.TrimPrefix(ex.Callee, "make_slice_"); strings.HasPrefix(ex.Callee, "make_") &&
			idmapInContainer(TypeRef{Name: "Slice", DType: mk[strings.IndexByte(mk, ':')+1:]}) ||
			ex.Callee == sliceLit && idmapInContainer(*ex.MakeType) {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: "IdMap cannot be an element of a slice, map or channel"}
		}
		if c.inGhost && isImpureBuiltin(ex.Callee) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("ghost code cannot call impure builtin %q", ex.Callee),
				SuggestedEdit: "only call pure builtins or ghost/lemma functions inside ghost code",
			}
		}
		if ex.MakeType != nil {
			if err := c.checkTypeRefContractPurity(*ex.MakeType, "`make` type"); err != nil {
				return TypeRef{}, err
			}
			if err := c.checkTypeKnown(*ex.MakeType, ex.Span); err != nil {
				return TypeRef{}, err
			}
		}
		if vi, isVar := c.vars[ex.Callee]; isVar {
			if err := c.typeErr(ex.Span, "%q is a %s, not a function", ex.Callee, formatTypeRefShort(vi.ty)); err != nil {
				return TypeRef{}, err
			}
		}
		if d := c.checkRefBuiltinArgs(ex.Callee, args, argTypes); d != nil {
			return TypeRef{}, d
		}
		if err := c.checkBuiltinArgs(ex, argTypes); err != nil {
			return TypeRef{}, err
		}
		if ex.Callee == sliceLit || ex.Callee == arrayLit || ex.Callee == zeroBuiltin {
			sl := *ex.MakeType
			sl.Span = ex.Span
			return sl, nil
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			elemKey := strings.TrimPrefix(ex.Callee, "make_slice_")
			elemTy := c.elemTypeFromKey(elemKey, ex.Span)
			for i, at := range argTypes {
				if err := c.checkIntIndex(at, args[i].Span, "slice length"); err != nil {
					return TypeRef{}, err
				}
			}
			if c.typeContainsCap(elemTy, nil) {
				// Allow only empty make([]Cap, 0) since zero-length slices create no zero-initialized tickets.
				isZeroLen := len(args) == 1
				if isZeroLen {
					if il, ok := args[0].Expr.(*IntLitExpr); !ok || il.Unsigned || il.Val != 0 {
						isZeroLen = false
					}
				}
				if !isZeroLen {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_FORGE",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("cannot zero-initialize slice of capability-bearing type %q via make([]%s, ...)", elemKey, elemKey),
						SuggestedEdit: "construct an empty slice `make([]T, 0)` and push legitimately obtained capability tickets",
					}
				}
			}
			if !c.typeHasZero(elemTy) {
				isZeroLen := len(args) == 1
				if isZeroLen {
					if il, ok := args[0].Expr.(*IntLitExpr); !ok || il.Unsigned || il.Val != 0 {
						isZeroLen = false
					}
				}
				if !isZeroLen {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E200_TYPE_ERROR",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("cannot zero-initialize slice of type %q without a zero value via make([]%s, ...)", writtenType(elemTy), writtenType(elemTy)),
						SuggestedEdit: "construct an empty slice `make([]T, 0)` and push values, or use a slice literal",
					}
				}
			}
			sl := TypeRef{Name: "Slice", DType: elemKey, Span: ex.Span}
			return withElems(sl, ex.MakeType), nil
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			mapKey := strings.TrimPrefix(ex.Callee, "make_map:")
			valTy := c.mapValType(mapKey, ex.Span)
			if c.typeContainsCap(valTy, nil) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot create Map with capability-bearing value type %q (missing-key lookups would forge zero-initialized tickets)", writtenType(valTy)),
					SuggestedEdit: "store capability tickets in explicit struct fields or function parameters rather than Map values",
				}
			}
			return withElems(TypeRef{Name: "Map", DType: mapKey, Span: ex.Span}, ex.MakeType), nil
		}
		if strings.HasPrefix(ex.Callee, "make_chan:") {
			elemKey := strings.TrimPrefix(ex.Callee, "make_chan:")
			elemTy := c.elemTypeFromKey(elemKey, ex.Span)
			for i, at := range argTypes {
				if err := c.checkIntIndex(at, args[i].Span, "channel capacity"); err != nil {
					return TypeRef{}, err
				}
			}
			if c.typeContainsCap(elemTy, nil) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot create Chan of capability-bearing type %q (receiving from a closed channel would forge a zero-initialized ticket)", elemKey),
					SuggestedEdit: "pass capability tickets directly to spawned closures or wrap in a checked option",
				}
			}
			if err := c.checkSendType(elemTy, ex.Span, "Chan["+elemKey+"]"); err != nil {
				return TypeRef{}, err
			}
			return withElems(TypeRef{Name: "Chan", DType: elemKey, Span: ex.Span}, ex.MakeType), nil
		}
		if strings.HasPrefix(ex.Callee, "make_mutex:") {
			elemKey := strings.TrimPrefix(ex.Callee, "make_mutex:")
			elemTy := c.elemTypeFromKey(elemKey, ex.Span)
			if len(argTypes) >= 1 {
				if err := c.checkArg(args[0], argTypes[0], elemTy, "Mutex initial value"); err != nil {
					return TypeRef{}, err
				}
			}
			if len(argTypes) == 0 && c.typeContainsCap(elemTy, nil) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot zero-initialize Mutex of capability-bearing type %q without an initial value", elemKey),
					SuggestedEdit: "provide a legitimately obtained capability value to `make(Mutex[T], init)`",
				}
			}
			if len(argTypes) == 0 && !c.typeHasZero(elemTy) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot zero-initialize Mutex of type %q without an initial value", writtenType(elemTy)),
					SuggestedEdit: "provide an initial value to `make(Mutex[T], init)`",
				}
			}
			if err := c.checkSendType(elemTy, ex.Span, "Mutex["+elemKey+"]"); err != nil {
				return TypeRef{}, err
			}
			if len(argTypes) >= 1 {
				if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, "Mutex["+elemKey+"]"); err != nil {
					return TypeRef{}, err
				}
				if err := c.checkSendType(argTypes[0], args[0].Span, "Mutex["+elemKey+"]"); err != nil {
					return TypeRef{}, err
				}
			}
			return withElems(TypeRef{Name: "Mutex", DType: elemKey, Span: ex.Span}, ex.MakeType), nil
		}
		if c.strictCaps && isAmbientImpureBuiltin(ex.Callee) {
			ticket := capTicketForBuiltin(ex.Callee)
			fnName := "this function"
			if c.cur != nil && c.cur.Name != "" {
				fnName = c.cur.Name
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_MISSING",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("ambient side-effect builtin %q is forbidden in strict capability mode (requires %s ticket)", ex.Callee, ticket),
				SuggestedEdit: fmt.Sprintf("accept a %s capability parameter in %s instead of calling ambient %q", ticket, fnName, ex.Callee),
			}
		}
		if isSqliteBuiltin(ex.Callee) {
			return c.checkSqliteBuiltinCall(ex, argTypes)
		}
		if d := c.checkBuiltinMutTarget(ex.Callee, args); d != nil {
			return TypeRef{}, d
		}
		switch ex.Callee {
		case "new":
			if len(argTypes) != 1 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "new(...) expects 1 struct literal argument"}
			}
			if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, "new(...)"); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "Ref", DType: argTypes[0].Name, Span: ex.Span}, nil
		case weakNew:
			return TypeRef{Name: weakCell, Span: ex.Span}, nil
		case weakGet:
			return argTypes[1], nil
		case "is_nil", "map_has", "str_eq", "file_exists", "ed25519_verify", "sig_shutdown_requested":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "str_cmp":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "args_get", "str_concat", "str_slice", "i64_to_str", "bytes_to_str", "sha256_hex", "ed25519_pubkey", "ed25519_sign", "tcp_read", "tcp_peer_addr", "file_read_text", "chan_recv_str", "env_get":
			return TypeRef{Name: "str", Span: ex.Span}, nil
		case "env_has":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "sig_trap_shutdown", "file_rename", "file_remove", "dir_mkdir_all":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "thread_spawn":
			if len(argTypes) >= 1 {
				if err := c.checkThreadSpawnArg(args[0], argTypes[0], "thread_spawn"); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_send", "chan_try_send":
			if len(argTypes) != 2 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("%s expects (Chan[T], T)", ex.Callee)}
			}
			if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, ex.Callee); err != nil {
				return TypeRef{}, err
			}
			if err := c.checkSendType(argTypes[1], args[1].Span, ex.Callee); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "idmap_new":
			if len(argTypes) != 0 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "idmap_new expects no arguments"}
			}
			return TypeRef{Name: "IdMap", Span: ex.Span}, nil
		case "idmap_len":
			if len(argTypes) != 1 || argTypes[0].Name != "IdMap" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "idmap_len expects (IdMap)"}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "idmap_put", "idmap_get":
			want := 2
			sig := "idmap_get expects (IdMap, Ref[T])"
			if ex.Callee == "idmap_put" {
				want, sig = 3, "idmap_put expects (mut IdMap, Ref[T], i64)"
			}
			if len(argTypes) != want || argTypes[0].Name != "IdMap" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span, Message: sig}
			}
			if argTypes[1].Name != "Ref" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[1].Span,
					Message:       fmt.Sprintf("%s key must be a heap reference Ref[T], got %s", ex.Callee, formatTypeRefShort(argTypes[1])),
					SuggestedEdit: "allocate the key with new(T{...}); IdMap compares object identity, not values"}
			}
			if ex.Callee == "idmap_get" {
				if c.multiInit == Expr(ex) {
					return TypeRef{Name: "i64", Span: ex.Span}, nil
				}
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "idmap_get returns (i64, bool); bind both results: v, ok := idmap_get(m, r)"}
			}
			if !isIntType(argTypes[2].Name) {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[2].Span,
					Message: fmt.Sprintf("idmap_put value must be i64, got %s", formatTypeRefShort(argTypes[2]))}
			}
			id := rootIdent(args[0].Expr)
			if _, isCall := args[0].Expr.(*CallExpr); id == nil || isCall {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[0].Span,
					Message: "idmap_put needs a mutable variable or field, not a temporary value"}
			}
			if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
				return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
					Message: fmt.Sprintf("cannot mutate immutable IdMap %q", id.Name)}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_recv", "chan_try_recv":
			if len(argTypes) != 1 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("%s expects (Chan[T])", ex.Callee)}
			}
			elemTy := c.elemType(argTypes[0], ex.Span)
			if !c.typeHasZero(elemTy) && c.chanRecvOK != Expr(ex) {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message:       fmt.Sprintf("%s on Chan[%s] requires a fresh immutable `v, ok := %s(...)` or `_, ok = %s(...)` binding", ex.Callee, writtenType(elemTy), ex.Callee, ex.Callee),
					SuggestedEdit: fmt.Sprintf("bind the result with `v, ok := %s(...)`", ex.Callee)}
			}
			return elemTy, nil
		case "chan_recv_timeout":
			if len(argTypes) != 2 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "chan_recv_timeout expects (Chan[T], timeout_ms i64)"}
			}
			elemTy := c.elemType(argTypes[0], ex.Span)
			if !c.typeHasZero(elemTy) && c.chanRecvOK != Expr(ex) {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message:       fmt.Sprintf("chan_recv_timeout on Chan[%s] requires a fresh immutable `v, ok := chan_recv_timeout(...)` or `_, ok = chan_recv_timeout(...)` binding", writtenType(elemTy)),
					SuggestedEdit: "bind the result with `v, ok := chan_recv_timeout(...)`"}
			}
			return elemTy, nil
		case "chan_len":
			if len(argTypes) != 1 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "chan_len expects (Chan[T])"}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_close":
			if c.strictCaps && (len(argTypes) != 1 || argTypes[0].Name != "Chan") {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          ex.Span,
					Message:       "ambient chan_close(i64) is forbidden in strict capability mode; pass a typed Chan[T] handle",
					SuggestedEdit: "use a typed `Chan[T]` handle with `chan_close(ch)`",
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_select":
			if len(argTypes) < 2 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "chan_select expects (timeout_ms i64, ch0 Chan[T0], ...)"}
			}
			for i := 1; i < len(argTypes); i++ {
				if argTypes[i].Name != "Chan" {
					return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
						Message: fmt.Sprintf("chan_select argument %d must be Chan[T], got %s", i, argTypes[i].Name)}
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "mutex_get":
			if len(argTypes) != 1 || argTypes[0].Name != "Mutex" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "mutex_get expects (Mutex[T])"}
			}
			return c.elemType(argTypes[0], ex.Span), nil
		case "mutex_set":
			if len(argTypes) != 2 || argTypes[0].Name != "Mutex" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "mutex_set expects (Mutex[T], T)"}
			}
			if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "mutex_set"); err != nil {
				return TypeRef{}, err
			}
			if err := c.checkSendType(argTypes[1], args[1].Span, "mutex_set"); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "proof_assert", "unfold", "fold":
			if ex.Callee == "proof_assert" {
				for _, a := range ex.Args {
					if err := c.checkContractExprPurity(a.Expr, "proof_assert", nil); err != nil {
						return TypeRef{}, err
					}
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "unchanged", "has", "owns", "reads", "ownsAll", "readsAll":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "ite":
			if len(argTypes) >= 2 {
				return argTypes[1], nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "old", "declassify":
			if len(argTypes) >= 1 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "make_map_str_i64":
			return TypeRef{Name: "Map", DType: "str:i64", Span: ex.Span}, nil
		case "make_map_str_str":
			return TypeRef{Name: "Map", DType: "str:str", Span: ex.Span}, nil
		case "map_set", "map_del":
			if len(args) >= 1 {
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
							Message: fmt.Sprintf("cannot mutate immutable map %q", id.Name)}
					}
				}
			}
			if ex.Callee == "map_set" && len(argTypes) >= 3 {
				if err := c.checkNotScopedEscape(argTypes[2], args[2].Span, "map_set"); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_get":
			if len(argTypes) >= 1 && argTypes[0].Name == "Map" {
				return c.elemType(argTypes[0], ex.Span), nil
			}
			if len(argTypes) >= 1 && argTypes[0].Name == "" {
				return TypeRef{}, nil // map of unknown type (e.g. from an unresolved callee)
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_keys":
			key := "str"
			if len(argTypes) >= 1 && argTypes[0].Name == "Map" && argTypes[0].DType != "" {
				key, _, _ = strings.Cut(argTypes[0].DType, ":")
			}
			return TypeRef{Name: "Slice", DType: key, Span: ex.Span}, nil
		case "make_slice_u8", "slice_u8", "str_to_bytes", "file_pread", "csprng_bytes":
			return TypeRef{Name: "Slice", DType: "u8", Span: ex.Span}, nil
		case "make_slice_i64", "slice_i64":
			return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
		case "make_slice_f32", "slice_f32":
			return TypeRef{Name: "Slice", DType: "f32", Span: ex.Span}, nil
		case "make_slice_str", "slice_str", "dir_list":
			return TypeRef{Name: "Slice", DType: "str", Span: ex.Span}, nil
		case "append":
			if len(argTypes) != 2 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("append expects 2 arguments (slice, value), got %d", len(argTypes))}
			}
			if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "append"); err != nil {
				return TypeRef{}, err
			}
			if argTypes[0].Name == "Slice" {
				if err := c.checkIfaceSatisfied(args[1].Expr, argTypes[1], argTypes[0].DType, args[1].Span); err != nil {
					return TypeRef{}, err
				}
			}
			return argTypes[0], nil
		case "push":
			if len(args) >= 1 {
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
							Message: fmt.Sprintf("cannot push into immutable slice %q", id.Name)}
					}
				}
			}
			if len(argTypes) >= 2 {
				if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "push"); err != nil {
					return TypeRef{}, err
				}
			}
			if len(argTypes) >= 2 && argTypes[0].Name == "Slice" {
				if err := c.checkIfaceSatisfied(args[1].Expr, argTypes[1], argTypes[0].DType, args[1].Span); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "file_read_bytes":
			return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
		case "rsqrt", "sqrt", "exp", "log", "cos", "sin", "pow":
			names := make([]string, len(argTypes))
			for i, t := range argTypes {
				names[i] = t.Name
			}
			rt, _ := mathBuiltinResultType(ex.Callee, names...)
			if !c.lenient {
				for i, t := range argTypes {
					if msg := c.numberLoss(args[i].Expr, t.Name, rt); msg != "" {
						return TypeRef{}, c.typeErr(args[i].Span, "%s", msg)
					}
				}
			}
			return TypeRef{Name: rt, Span: ex.Span}, nil
		case "f32", "f64", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
			return TypeRef{Name: ex.Callee, Span: ex.Span}, nil
		case "f32_from_bits":
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		case "f64_from_bits", "str_to_f64", "f64_nan", "f64_inf":
			return TypeRef{Name: "f64", Span: ex.Span}, nil
		case "f64_to_str":
			return TypeRef{Name: "str", Span: ex.Span}, nil
		case "f64_is_nan", "f64_is_inf":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "f32_to_bits", "f64_to_bits", "print_f64", "wrap_add", "wrap_sub", "wrap_mul":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		if sig, ok := simdBuiltinSigs[ex.Callee]; ok {
			if isSimdStoreBuiltin(ex.Callee) && len(args) >= 1 {
				if args[0].Mode != ModeMut {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E103_IMMUTABLE_MUT",
						File:          c.file,
						Span:          args[0].Span,
						Message:       fmt.Sprintf("%s requires explicit `mut` on target slice", ex.Callee),
						SuggestedEdit: "pass `mut` on the destination slice argument",
					}
				}
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{
							ErrorCode: "E103_IMMUTABLE_MUT",
							File:      c.file,
							Span:      args[0].Span,
							Message:   fmt.Sprintf("cannot mutate immutable slice %q via %s", id.Name, ex.Callee),
						}
					}
				}
			}
			rt := builtinType(sig.ret)
			rt.Span = ex.Span
			return rt, nil
		}
		return TypeRef{Name: "i64", Span: ex.Span}, nil
	}
	return TypeRef{}, nil
}

// indexableVar resolves a live Slice or (for reads) str binding used with x[i].
func (c *Checker) indexableVar(name string, sp Span, write bool) (*varInfo, *Diagnostic) {
	vi, ok := c.vars[name]
	if !ok {
		return nil, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: sp,
			Message: fmt.Sprintf("undefined variable %q", name)}
	}
	if vi.moved {
		return nil, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: sp,
			Message: fmt.Sprintf("use of moved variable %q (moved at line %d)", name, vi.movedAt.Line)}
	}
	if vi.ty.Name == "Slice" || vi.ty.Name == "Array" || (!write && (vi.ty.Name == "str" || c.specMap(vi.ty))) {
		return vi, nil
	}
	return nil, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message: fmt.Sprintf("cannot index %q of type %s", name, writtenType(vi.ty))}
}

type borrowedPlace struct {
	root string
	segs []string
	span Span
}

// placeDepth is the block depth of the variable that a write to name ends up in.
func (c *Checker) placeDepth(name string) int {
	vi := c.vars[name]
	for vi.scopedProj && c.vars[vi.projRoot] != nil && c.vars[vi.projRoot] != vi {
		vi = c.vars[vi.projRoot]
	}
	return vi.scopeDepth
}

// heldCaptures lists what the closure in variable name captures, also through closures it holds.
func (c *Checker) heldCaptures(name string) []CaptureInfo {
	vi := c.vars[name]
	if vi == nil {
		return nil
	}
	byRef := map[string]bool{}
	for _, r := range vi.capturedByRef {
		byRef[r] = true
	}
	var out []CaptureInfo
	for _, n := range vi.capturedVars {
		out = append(out, CaptureInfo{Name: n, ByRef: byRef[n]})
	}
	return out
}
