package main

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

func (c *Checker) checkScopedBlock(stmts []Stmt, initial map[string]Span) *Diagnostic {
	saved := make(map[string]*varInfo, len(c.vars))
	for k, v := range c.vars {
		saved[k] = v
	}
	c.pushBlockDecls(initial)
	outErr := c.checkBody(stmts)
	c.popBlockDecls()
	c.vars = saved
	return outErr
}

func (c *Checker) checkFn(fn *FnDecl) *Diagnostic {
	if fn.ExternABI != "" {
		return nil
	}
	if fn.Imported {
		if !c.unit.readImported && !fnHasClosure(fn.Body) && !stmtsHaveTry(fn.Body) && !c.mayUseFuncValue(fn) {
			return nil
		}
		// Closures need their captures, methods as values their type, `?` and `??` the types of their values, emit-gno every call.
		prevStrict := c.strictCaps
		prevPol := c.sandbox
		c.strictCaps = false
		c.lenient = true
		c.sandbox = nil
		c.cur, c.top = fn, fn
		c.vars = make(map[string]*varInfo)
		c.blockDecls = nil
		for _, p := range fn.Params {
			sd := 1
			if p.Mode == ModeMut {
				sd = 0
			}
			mcd := 0
			if p.Type.Scoped && p.Mode != ModeMut {
				mcd = 1
			}
			c.vars[p.Name] = &varInfo{
				ty:              p.Type,
				mutable:         p.Mode == ModeMut,
				ghost:           fn.Ghost || p.Ghost,
				isMutParam:      p.Mode == ModeMut,
				isMutRefParam:   p.Mode == ModeMut && p.Type.Name == "Ref",
				scopeDepth:      sd,
				maxCaptureDepth: mcd,
			}
		}
		for _, st := range fn.Body {
			_ = c.checkStmt(st)
		}
		c.strictCaps = prevStrict
		c.lenient = false
		c.sandbox = prevPol
		return nil
	}
	c.cur, c.top = fn, fn
	c.vars = make(map[string]*varInfo)
	c.blockDecls = nil
	prevInGhost := c.inGhost
	c.inGhost = fn.Ghost
	defer func() { c.inGhost = prevInGhost }()
	paramDecls := make(map[string]Span, len(fn.Params))
	sigCap := c.paramsHaveCap(fn.Params)
	for _, p := range fn.Params {
		sd := 1
		if p.Mode == ModeMut {
			sd = 0
		}
		mcd := 0
		if p.Type.Scoped && p.Mode != ModeMut {
			mcd = 1
		}
		c.vars[p.Name] = &varInfo{
			ty:              p.Type,
			mutable:         p.Mode == ModeMut,
			ghost:           fn.Ghost || p.Ghost,
			isMutParam:      p.Mode == ModeMut,
			isMutRefParam:   p.Mode == ModeMut && p.Type.Name == "Ref",
			scopeDepth:      sd,
			maxCaptureDepth: mcd,
			capturesCap:     sigCap,
			capFixed:        p.Mode == ModeMut,
		}
		paramDecls[p.Name] = p.Span
	}
	c.pushBlockDecls(paramDecls)
	defer c.popBlockDecls()
	for _, p := range fn.Params {
		if err := c.checkTypeRefContractPurity(p.Type, "parameter type"); err != nil {
			return err
		}
	}
	if err := c.checkTypeRefContractPurity(fn.RetType, "return type"); err != nil {
		return err
	}
	for _, rt := range fn.RetTypes {
		if err := c.checkTypeRefContractPurity(rt, "return type"); err != nil {
			return err
		}
	}
	retExtra := map[string]TypeRef{"result": fn.RetType}
	for i, rt := range fn.RetTypes {
		retExtra[fmt.Sprintf("r%d", i)] = rt
	}
	for _, ct := range fn.Contracts {
		if err := c.checkContractExprPurity(ct.Expr, ct.Kind, retExtra); err != nil {
			return err
		}
		if err := c.checkContractClause(ct.Expr, retExtra); err != nil {
			return err
		}
	}
	if err := c.checkContractTypes(fn.Contracts, retExtra); err != nil {
		return err
	}
	if err := c.checkBody(fn.Body); err != nil {
		return err
	}
	if err := c.checkExits(fn, fn.Span); err != nil {
		return err
	}
	if err := c.checkSecretFlow(fn); err != nil {
		return err
	}
	if err := c.checkFuncStackArrays(fn); err != nil {
		return err
	}
	return nil
}

// checkBody checks the statements of a block. After an error it goes on with those
// that do not use a name the failed statement declares, so each error stands on its own.
func (c *Checker) checkBody(body []Stmt) *Diagnostic {
	var bad []Diagnostic
	unknown := map[string]bool{}
	for _, st := range body {
		if len(unknown) > 0 && usesAny(st, unknown) {
			declaredBy(st, unknown)
			continue
		}
		clean := *c
		err := c.checkStmt(st)
		if err == nil {
			continue
		}
		bad = append(bad, err.Each()...)
		*c = clean
		for _, vi := range c.vars {
			vi.lockedMut, vi.lockedRead = false, false // a `with` that failed inside
		}
		declaredBy(st, unknown)
	}
	return joinDiags(bad)
}

// declaredBy adds the names that st declares for the statements after it.
func declaredBy(st Stmt, names map[string]bool) {
	switch s := st.(type) {
	case *VarDeclStmt:
		names[s.Name] = true
	case *MultiVarDeclStmt:
		for _, nm := range s.Names {
			names[nm] = true
		}
	}
}

// usesAny reports whether st mentions one of names.
func usesAny(st Stmt, names map[string]bool) bool {
	found := false
	see := func(nm string) { found = found || names[head(nm)] }
	visitStmts([]Stmt{st}, func(e Expr) {
		see(exprBaseName(e))
		if ce, ok := e.(*CallExpr); ok {
			see(ce.Callee)
		}
	}, func(s Stmt) {
		switch x := s.(type) {
		case *AssignStmt:
			see(x.Name)
		case *MultiAssignStmt:
			for _, nm := range x.Names {
				see(nm)
			}
		case *IndexAssignStmt:
			see(x.Base)
		case *FieldAssignStmt:
			see(x.Base)
		}
	})
	return found
}

// idmapInContainer reports an IdMap used as a slice/map/channel element (unsupported).
func idmapInContainer(tr TypeRef) bool {
	switch tr.Name {
	case "Slice", "Array", "Map", "Chan", "Mutex":
		for _, part := range strings.Split(tr.DType, ":") {
			if part == "IdMap" {
				return true
			}
		}
	}
	for _, in := range tr.Inner {
		if in != nil && idmapInContainer(*in) {
			return true
		}
	}
	return false
}

func (c *Checker) idmapContainerErr(tr TypeRef) *Diagnostic {
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: tr.Span,
		Message:       fmt.Sprintf("IdMap cannot be an element of %s", formatTypeRefShort(tr)),
		SuggestedEdit: "wrap the IdMap in a struct field or keep it in a variable"}
}

func (c *Checker) checkTypeRefContractPurity(tr TypeRef, where string) *Diagnostic {
	if idmapInContainer(tr) {
		return c.idmapContainerErr(tr)
	}
	if tr.ResourceInv != nil {
		extra := map[string]TypeRef{}
		if tr.ResourceInv.Binder != "" && tr.DType != "" {
			extra[tr.ResourceInv.Binder] = TypeRef{Name: tr.DType}
		}
		if len(tr.Inner) > 0 && tr.Inner[0] != nil {
			extra[tr.ResourceInv.Binder] = *tr.Inner[0]
		}
		if err := c.checkContractExprPurity(tr.ResourceInv.Expr, where+" invariant", extra); err != nil {
			return err
		}
		if err := c.checkRulesInType([]Contract{{Kind: "invariant", Expr: tr.ResourceInv.Expr}}, extra); err != nil {
			return err
		}
	}
	if len(tr.FnContracts) > 0 {
		extra := map[string]TypeRef{}
		for i, pn := range tr.FnParamNames {
			if i < len(tr.FnParams) && pn != "" {
				extra[pn] = tr.FnParams[i]
			}
		}
		if tr.FnRet != nil {
			extra["result"] = *tr.FnRet
		}
		for _, ct := range tr.FnContracts {
			if err := c.checkContractExprPurity(ct.Expr, where+" "+ct.Kind, extra); err != nil {
				return err
			}
		}
		if err := c.checkRulesInType(tr.FnContracts, extra); err != nil {
			return err
		}
	}
	for _, fp := range tr.FnParams {
		if err := c.checkTypeRefContractPurity(fp, where); err != nil {
			return err
		}
	}
	if tr.FnRet != nil {
		if err := c.checkTypeRefContractPurity(*tr.FnRet, where); err != nil {
			return err
		}
	}
	for _, inner := range tr.Inner {
		if inner != nil {
			if err := c.checkTypeRefContractPurity(*inner, where); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkRulesInType type-checks rules written inside a type; their own names hide outer ones.
func (c *Checker) checkRulesInType(cts []Contract, own map[string]TypeRef) *Diagnostic {
	if c.lenient || c.typeRulesDone {
		return nil
	}
	saved := c.vars
	c.vars = make(map[string]*varInfo, len(saved)+len(own))
	for n, vi := range saved {
		c.vars[n] = vi
	}
	for n, ty := range own {
		c.vars[n] = &varInfo{ty: ty}
	}
	defer func() { c.vars = saved }()
	return c.checkContractTypes(cts, nil)
}

// checkContractExprPurity ensures specification/contract expressions (`requires`, `ensures`,
// `invariant`, `decreases`, `proof_assert`) never invoke ambient side-effect builtins,
// `extern "C"`, capability methods, interface methods, indirect closures, or impure user functions.
func (c *Checker) checkContractExprPurity(e Expr, where string, extraTypes map[string]TypeRef) *Diagnostic {
	if e == nil {
		return nil
	}
	var found *Diagnostic
	deny := func(sp Span, msg string) {
		if found != nil {
			return
		}
		code := "E106_IMPURE_EFFECT"
		if c.sandbox != nil {
			code = "E108_SANDBOX_CAP_DENIED"
		} else if c.strictCaps {
			code = "E107_CAPABILITY_MISSING"
		}
		found = &Diagnostic{
			ErrorCode:     code,
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("%s contract cannot invoke side-effecting/impure %s", where, msg),
			SuggestedEdit: "keep contract expressions pure and free of I/O, filesystem, network, clock, or FFI calls",
		}
	}
	lookupVarType := func(name string) (TypeRef, bool) {
		if c.vars != nil {
			if vi, ok := c.vars[name]; ok {
				return vi.ty, true
			}
		}
		if extraTypes != nil {
			if ty, ok := extraTypes[name]; ok {
				return ty, true
			}
		}
		return TypeRef{}, false
	}
	var walk func(Expr)
	walk = func(ex Expr) {
		if ex == nil || found != nil {
			return
		}
		switch x := ex.(type) {
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *UnaryExpr:
			walk(x.X)
		case *TryExpr:
			walk(x.X)
		case *CoalesceExpr:
			walk(x.Left)
			walk(x.Right)
		case *IndexExpr:
			walk(x.BaseExpr)
			walk(x.Index)
			for _, r := range x.Rest {
				walk(r)
			}
		case *FieldExpr:
			walk(x.X)
		case *SliceExpr:
			walk(x.Lo)
			walk(x.Hi)
		case *StructLitExpr:
			for _, fld := range x.Fields {
				walk(fld.Value)
			}
		case *QuantExpr:
			walk(x.Collection)
			walk(x.Where)
			walk(x.Body)
		case *FnLitExpr:
			deny(x.Span, "closure literal")
		case *CallExpr:
			for _, a := range x.Args {
				walk(a.Expr)
			}
			if found != nil {
				return
			}
			if x.Callee == "old" || x.Callee == "ite" {
				return
			}
			if callee, ok := c.funcs[x.Callee]; ok {
				if callee.ExternABI != "" {
					deny(x.Span, fmt.Sprintf("extern %q function %q", callee.ExternABI, callee.Name))
					return
				}
				if d := c.checkPureTransitive(callee); d != nil {
					deny(x.Span, fmt.Sprintf("function %q (%s)", callee.Name, d.Message))
					return
				}
				return
			}
			if dot := strings.IndexByte(x.Callee, '.'); dot > 0 {
				recv := x.Callee[:dot]
				meth := x.Callee[dot+1:]
				if _, isEnum := c.enums[recv]; isEnum {
					return
				}
				if lastDot := strings.LastIndexByte(x.Callee, '.'); lastDot > 0 {
					if _, isEnum := c.enums[x.Callee[:lastDot]]; isEnum {
						return
					}
				}
				if rty, ok := lookupVarType(recv); ok {
					if isCapType(rty.Name) {
						deny(x.Span, fmt.Sprintf("capability method %s.%s", rty.Name, meth))
						return
					}
					if _, isIface := c.ifaces[rty.Name]; isIface {
						deny(x.Span, fmt.Sprintf("interface method %s.%s", rty.Name, meth))
						return
					}
					target := rty.Name + "." + meth
					if rty.Name == "Ref" {
						target = "Ref_" + rty.DType + "." + meth
					}
					mfn, ok2 := c.funcs[target]
					if !ok2 && rty.Name == "Ref" {
						mfn, ok2 = c.funcs[rty.DType+"."+meth]
					}
					if !ok2 {
						suffix := "." + target
						for fnName, cand := range c.funcs {
							if cand.Recv != nil && strings.HasSuffix(fnName, suffix) {
								mfn = cand
								ok2 = true
								break
							}
						}
					}
					if ok2 {
						if mfn.ExternABI != "" {
							deny(x.Span, fmt.Sprintf("extern %q method %s", mfn.ExternABI, target))
							return
						}
						if d := c.checkPureTransitive(mfn); d != nil {
							deny(x.Span, fmt.Sprintf("method %s (%s)", target, d.Message))
							return
						}
						return
					}
				}
				deny(x.Span, fmt.Sprintf("unresolved/impure call %q", x.Callee))
				return
			}
			if vty, ok := lookupVarType(x.Callee); ok && vty.Name == "Func" {
				deny(x.Span, fmt.Sprintf("indirect function value %q", x.Callee))
				return
			}
			if isImpureBuiltin(x.Callee) || isAmbientImpureBuiltin(x.Callee) {
				deny(x.Span, fmt.Sprintf("builtin %q", x.Callee))
				return
			}
		}
	}
	walk(e)
	return found
}

// checkNoGhostInExpr enforces strict ghost non-interference: non-ghost runtime expressions
// must not read any ghost variable/parameter or call any ghost/lemma function.
func (c *Checker) checkNoGhostInExpr(e Expr, where string) *Diagnostic {
	if e == nil || c.inGhost || c.inSpecExpr {
		return nil
	}
	var found *Diagnostic
	var walk func(Expr)
	walk = func(ex Expr) {
		if ex == nil || found != nil {
			return
		}
		switch x := ex.(type) {
		case *IdentExpr:
			if vi, ok := c.vars[x.Name]; ok && vi.ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost variable %q cannot be used in %s", x.Name, where),
					SuggestedEdit: "restrict ghost variables to `ghost { ... }`, `ghost var`, `lemma`, `proof_assert`, or specifications",
				}
			}
		case *UnaryExpr:
			walk(x.X)
		case *TryExpr:
			walk(x.X)
		case *CoalesceExpr:
			walk(x.Left)
			walk(x.Right)
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *FieldExpr:
			walk(x.X)
		case *IndexExpr:
			if x.BaseExpr != nil {
				walk(x.BaseExpr)
			} else if vi, ok := c.vars[x.Base]; ok && vi.ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost variable %q cannot be indexed in %s", x.Base, where),
					SuggestedEdit: "move ghost reads into `ghost { ... }` or specifications",
				}
				return
			}
			walk(x.Index)
			for _, r := range x.Rest {
				walk(r)
			}
		case *SliceExpr:
			if vi, ok := c.vars[x.Base]; ok && vi.ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost variable %q cannot be sliced in %s", x.Base, where),
					SuggestedEdit: "move ghost reads into `ghost { ... }` or specifications",
				}
				return
			}
			walk(x.Lo)
			walk(x.Hi)
		case *StructLitExpr:
			for _, f := range x.Fields {
				walk(f.Value)
			}
		case *CallExpr:
			if x.Callee == "proof_assert" || x.Callee == "unfold" || x.Callee == "fold" {
				return
			}
			if callee, ok := c.funcs[x.Callee]; ok && callee.Ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost/lemma function %q cannot be called inside %s", callee.Name, where),
					SuggestedEdit: "call lemmas as standalone proof statements or inside `ghost { ... }` / contracts",
				}
				return
			}
			callee := c.funcs[x.Callee]
			for i, a := range x.Args {
				if callee != nil && i < len(callee.Params) && callee.Params[i].Ghost {
					continue
				}
				walk(a.Expr)
			}
		}
	}
	walk(e)
	return found
}

func (c *Checker) findMethod(structName, methName string) *FnDecl {
	if fn, ok := c.funcs[structName+"."+methName]; ok {
		return fn
	}
	if fn, ok := c.funcs["Ref_"+structName+"."+methName]; ok {
		return fn
	}
	return nil
}

func typeRefExactEqual(a, b TypeRef) bool {
	if a.Name != b.Name || a.DType != b.DType || !sameElemFuncs(a, b) || !sameElemFuncs(b, a) {
		return false
	}
	if a.Name == "Func" {
		if a.Scoped != b.Scoped || len(a.FnParams) != len(b.FnParams) {
			return false
		}
		for i := range a.FnParams {
			if !typeRefExactEqual(a.FnParams[i], b.FnParams[i]) {
				return false
			}
		}
		if (a.FnRet == nil) != (b.FnRet == nil) {
			return false
		}
		if a.FnRet != nil && !typeRefExactEqual(*a.FnRet, *b.FnRet) {
			return false
		}
	}
	return true
}

// funcSigMatches reports whether a function value of type a may stand where b is expected.
// Where b lends a closure (`scoped`), a must not keep it.
func funcSigMatches(a, b TypeRef) bool {
	if a.DType == "?" || b.DType == "?" {
		return true
	}
	if len(a.FnParams) != len(b.FnParams) {
		return false
	}
	same := func(x, y TypeRef) bool {
		if isVoid(x) || isVoid(y) {
			return isVoid(x) && isVoid(y)
		}
		return x.Name == y.Name && (x.Name == "Func" && funcSigMatches(x, y) || x.Name != "Func" && x.DType == y.DType && sameElemFuncs(x, y))
	}
	for i := range a.FnParams {
		// b's arguments go into a's parameters
		if !same(b.FnParams[i], a.FnParams[i]) || b.FnParams[i].Scoped && !a.FnParams[i].Scoped {
			return false
		}
	}
	ar, br := TypeRef{}, TypeRef{}
	if a.FnRet != nil {
		ar = *a.FnRet
	}
	if b.FnRet != nil {
		br = *b.FnRet
	}
	return same(ar, br) && !(ar.Scoped && !br.Scoped)
}

// keepsWhatIsLent reports whether got lacks the `scoped` mark on a parameter where want has it.
func keepsWhatIsLent(got, want TypeRef) bool {
	for i, p := range want.FnParams {
		if p.Scoped && !got.FnParams[i].Scoped {
			return true
		}
	}
	return false
}

// formatParamType is formatTypeRefShort for a parameter, with its `scoped` mark.
func formatParamType(t TypeRef) string {
	if t.Scoped {
		return "scoped " + formatTypeRefShort(t)
	}
	return formatTypeRefShort(t)
}

func formatTypeRefShort(t TypeRef) string {
	if t.Name == "" {
		return "void"
	}
	if t.Name == "Func" && t.DType != "?" {
		var ps []string
		for _, p := range t.FnParams {
			ps = append(ps, formatParamType(p))
		}
		out := "func(" + strings.Join(ps, ", ") + ")"
		if t.FnRet != nil && !isVoid(*t.FnRet) {
			out += " " + formatTypeRefShort(*t.FnRet)
		}
		return out
	}
	if t.Name == "Array" {
		return formatArrayTypeRef(t, formatTypeRefShort)
	}
	if holdsFunc(t) { // the short key says only "Func"
		var in []string
		for _, x := range t.Inner {
			in = append(in, formatTypeRefShort(*x))
		}
		if t.Name == "Slice" {
			return "[]" + in[0]
		}
		return t.Name + "[" + strings.Join(in, ", ") + "]"
	}
	if t.DType != "" {
		of := func(key string) string { return formatTypeRefShort(parseContainerElemKey(key, t.Span)) }
		switch t.Name {
		case "Slice":
			return "[]" + of(t.DType)
		case "Map":
			key, val, _ := strings.Cut(t.DType, ":")
			return "Map[" + key + ", " + of(val) + "]"
		default:
			return t.Name + "[" + of(t.DType) + "]"
		}
	}
	return t.Name
}

// checkAssignType rejects incompatible type assignments that would cause C type confusion
// (e.g., assigning i64 to Map[K,V]/Slice/str/struct/enum/Func/Chan/Mutex/Ref, or mismatched container types).
func (c *Checker) checkAssignType(got, want TypeRef, sp Span, where string) *Diagnostic {
	if got.Name == "" || want.Name == "" {
		return nil
	}
	if got.Name == "nil" {
		switch want.Name {
		case "Ref", "Slice", "Map", "Chan", "Mutex", "Func":
			return nil
		}
		if _, isIface := c.ifaces[want.Name]; isIface {
			return nil
		}
		return &Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      c.file,
			Span:      sp,
			Message:   fmt.Sprintf("type mismatch in %s: cannot assign nil to non-nullable type %s", where, formatTypeRefShort(want)),
		}
	}
	if _, isIface := c.ifaces[want.Name]; isIface {
		return nil
	}
	mismatch := func(hint string) *Diagnostic {
		return &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("type mismatch in %s: cannot assign %s to %s", where, formatTypeRefShort(got), formatTypeRefShort(want)),
			SuggestedEdit: hint,
		}
	}
	if !sameElemFuncs(got, want) {
		return mismatch("make the functions inside agree, `scoped` marks included")
	}
	switch want.Name {
	case "Chan", "Mutex":
		if got.Name != want.Name || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch(fmt.Sprintf("construct a typed handle with `make(%s, ...)` instead of an untyped handle", formatTypeRefShort(want)))
		}
	case "Ref":
		if got.Name != "Ref" || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch("")
		}
	case "Map", "Slice":
		if got.Name != want.Name || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch("")
		}
	case "Array":
		if got.Name != "Array" || got.ArrayLen != want.ArrayLen || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch("")
		}
	case "str", "Func", "IdMap", weakCell:
		if got.Name != want.Name || (want.Name == "Func" && !funcSigMatches(got, want)) {
			if got.Name == "Func" && want.Name == "Func" && funcSigMatches(want, got) && keepsWhatIsLent(got, want) {
				d := mismatch("mark the parameter `scoped` too")
				d.Message += " (it may keep the closure, which is only lent here)"
				return d
			}
			return mismatch("")
		}
	case "bool":
		if got.Name != "bool" {
			return mismatch(boolHint(got.Name))
		}
	default:
		if isIntType(want.Name) || want.Name == "f32" || want.Name == "f64" {
			if got.Name == "bool" {
				return mismatch("choose the number with an `if`")
			}
			if !isNumType(got.Name) {
				return mismatch("")
			}
			return nil
		}
		if isCapType(want.Name) || c.structs[want.Name] != nil || c.enums[want.Name] != nil {
			if got.Name != want.Name {
				return mismatch("")
			}
		}
	}
	return nil
}

// ifaceNeedsRef returns the first implementing method of struct sn for interface id
// that requires a Ref[sn] receiver (mut receiver or Ref[sn] receiver), or nil if plain sn suffices.
func ifaceNeedsRef(funcs map[string]*FnDecl, sn string, id *InterfaceDecl) (*FnDecl, string) {
	if id == nil {
		return nil, ""
	}
	for _, m := range id.Methods {
		mfn := funcs[sn+"."+m.Name]
		if mfn == nil {
			mfn = funcs["Ref_"+sn+"."+m.Name]
		}
		if mfn == nil || len(mfn.Params) == 0 {
			continue
		}
		if mfn.Params[0].Mode == ModeMut {
			return mfn, m.Name
		}
		if mfn.Params[0].Type.Name == "Ref" {
			return mfn, m.Name
		}
	}
	return nil, ""
}

// isMutRootExpr reports whether e accesses a `mut` parameter or receiver (including fields, elements, or `with mut` projections).
func (c *Checker) isMutRootExpr(e Expr) bool {
	if e == nil {
		return false
	}
	id := rootIdent(e)
	if id == nil {
		return false
	}
	vi := c.vars[id.Name]
	for vi != nil && vi.scopedProj && vi.projRoot != "" {
		vi = c.vars[vi.projRoot]
	}
	return vi != nil && vi.isMutParam
}

func (c *Checker) checkIfaceSatisfied(e Expr, concrete TypeRef, ifaceName string, sp Span) *Diagnostic {
	return c.checkIfaceSatisfiedMode(e, concrete, ifaceName, sp, false)
}

func (c *Checker) checkIfaceSatisfiedMode(e Expr, concrete TypeRef, ifaceName string, sp Span, forBound bool) *Diagnostic {
	id, ok := c.ifaces[ifaceName]
	if !ok {
		return nil
	}
	if concrete.Name == "" || concrete.Name == ifaceName || concrete.Name == "nil" {
		return nil
	}
	sn := concrete.Name
	if concrete.Name == "Ref" {
		sn = concrete.DType
	}
	if sub := c.ifaces[sn]; sub != nil {
		if id.IsSend && !sub.IsSend {
			return &Diagnostic{
				ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("non-Send interface %q cannot upcast to Send interface %q", sn, ifaceName),
				SuggestedEdit: fmt.Sprintf("add `Send` to interface `%s`, or target a non-Send interface", sn),
			}
		}
		for _, m := range id.Methods {
			sm := sub.Method(m.Name)
			// A private method counts only for an interface of the same package.
			if !isPublic(m.Name) && (sm == nil || sub.Pkg != id.Pkg) {
				if err := c.checkIfaceMethodVisible(id, m.Name, sp); err != nil {
					return err
				}
				sm = nil
			}
			if sm == nil || len(sm.Params) != len(m.Params) {
				return &Diagnostic{
					ErrorCode:     "E209_MISSING_METHOD",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("interface %q cannot upcast to interface %q: missing method %q", sn, ifaceName, m.Name),
					SuggestedEdit: fmt.Sprintf("add `%s(...)` to interface `%s`, or take `%s` directly", m.Name, sn, sn),
				}
			}
			for i, mp := range m.Params {
				sparam := sm.Params[i]
				if sparam.Mode != mp.Mode || !typeRefExactEqual(sparam.Type, mp.Type) {
					return &Diagnostic{
						ErrorCode:     "E200_TYPE_ERROR",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("interface %q method %q does not match interface %q: parameter %d expects %s, got %s", sn, m.Name, ifaceName, i+1, formatParamType(mp.Type), formatParamType(sparam.Type)),
						SuggestedEdit: fmt.Sprintf("match parameter %d of `%s.%s` to `%s`", i+1, sn, m.Name, formatTypeRefShort(mp.Type)),
					}
				}
			}
			if !typeRefExactEqual(sm.RetType, m.RetType) || len(sm.RetTypes) != len(m.RetTypes) {
				return &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("interface %q method %q does not match interface %q: return type expects %s, got %s", sn, m.Name, ifaceName, formatTypeRefShort(m.RetType), formatTypeRefShort(sm.RetType)),
					SuggestedEdit: fmt.Sprintf("match return type of `%s.%s` to `%s`", sn, m.Name, formatTypeRefShort(m.RetType)),
				}
			}
			for i := range m.RetTypes {
				if !typeRefExactEqual(sm.RetTypes[i], m.RetTypes[i]) {
					return &Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      sp,
						Message:   fmt.Sprintf("interface %q method %q does not match interface %q: return value %d expects %s, got %s", sn, m.Name, ifaceName, i+1, formatTypeRefShort(m.RetTypes[i]), formatTypeRefShort(sm.RetTypes[i])),
					}
				}
			}
			if m.Pure && !sm.Pure {
				return &Diagnostic{
					ErrorCode:     "E106_IMPURE_EFFECT",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("interface %q method %q must be @pure to upcast to interface %q", sn, m.Name, ifaceName),
					SuggestedEdit: fmt.Sprintf("annotate `%s.%s` with `@pure`", sn, m.Name),
				}
			}
			if m.NoPanic && !sm.NoPanic {
				return &Diagnostic{
					ErrorCode:     "E314_NOPANIC_UNPROVEN",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("interface %q method %q must declare `nopanic` to upcast to interface %q", sn, m.Name, ifaceName),
					SuggestedEdit: fmt.Sprintf("add `nopanic` to `%s.%s`", sn, m.Name),
				}
			}
		}
		if c.unit != nil && !c.lenient {
			c.recordIfaceRefinements(c.unit, concrete, id, fmt.Sprintf("interface upcast %s -> %s", sourceType(sn), sourceType(ifaceName)), sp)
		}
		return nil
	}
	nonStructDiag := func() *Diagnostic {
		w := writtenType(concrete)
		return &Diagnostic{
			ErrorCode:     "E209_MISSING_METHOD",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("type %q cannot implement interface %q: only structs and Ref[Struct] satisfy interfaces", w, ifaceName),
			SuggestedEdit: fmt.Sprintf("wrap %s in a struct to satisfy %s", w, ifaceName),
		}
	}
	if !forBound && len(id.Methods) == 0 && c.structs[sn] == nil {
		return nonStructDiag()
	}
	if id.IsSend {
		if ns, why := c.typeIsNonSend(concrete, nil); ns {
			return &Diagnostic{
				ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("non-Send type %q (%s) cannot implement Send interface %q", formatTypeRefShort(concrete), why, ifaceName),
				SuggestedEdit: fmt.Sprintf("remove non-Send fields (`Ref[T]`, `Weak[T]`, `IdMap`, `Rand`, non-Send interfaces) from `%s`; note `Mutex[T]` also requires a Send payload `T`", sn),
			}
		}
	}
	for _, m := range id.Methods {
		mfn := c.findMethod(sn, m.Name)
		// A private method counts only for an interface of the same package.
		if !isPublic(m.Name) && (mfn == nil || mfn.Pkg != id.Pkg) {
			if err := c.checkIfaceMethodVisible(id, m.Name, sp); err != nil {
				return err
			}
			if err := c.checkFnVisible(mfn, sp); err != nil {
				return err
			}
		}
		if mfn == nil || len(mfn.Params)-1 != len(m.Params) {
			return &Diagnostic{
				ErrorCode:     "E209_MISSING_METHOD",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q does not implement interface %q: missing method %q", sn, ifaceName, m.Name),
				SuggestedEdit: fmt.Sprintf("implement `func (x %s) %s(...)`", sn, m.Name),
			}
		}
		if !forBound && c.structs[sn] == nil {
			return nonStructDiag()
		}
		if id.IsSend && len(mfn.Params) > 0 && (mfn.Params[0].Mode == ModeMut || mfn.Params[0].Type.Name == "Ref") {
			return &Diagnostic{
				ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q method %q uses a mutable or Ref receiver and cannot implement Send interface %q", sn, m.Name, ifaceName),
				SuggestedEdit: fmt.Sprintf("use a value receiver on `%s.%s` and guard mutable state with `Mutex[T]`", sn, m.Name),
			}
		}
		if !forBound && concrete.Name != "Ref" && len(mfn.Params) > 0 && (mfn.Params[0].Mode == ModeMut || mfn.Params[0].Type.Name == "Ref") {
			w := writtenType(concrete)
			recvDesc := "a mut receiver"
			if mfn.Params[0].Mode != ModeMut {
				recvDesc = fmt.Sprintf("a Ref[%s] receiver", w)
			}
			hint := fmt.Sprintf("declare the value as a Ref (`var x = new(%s{...})`) at the owner (`new(v)` copies `v`), do not forward a Ref parameter into a mut-method interface, and read updated slice fields back from the Ref", w)
			if c.isMutRootExpr(e) {
				hint = fmt.Sprintf("take `%s` directly or hold `Ref[%s]` at the owner (required for foreign structs with private fields and hot loops); as a last resort, allocate `r := new(v)`, call the interface, and copy back every changed field before any `?` or `return` (copies slice fields per call)", ifaceName, w)
			}
			return &Diagnostic{
				ErrorCode:     "E209_MISSING_METHOD",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q does not implement interface %q: method %q has %s (use Ref[%s])", w, ifaceName, m.Name, recvDesc, w),
				SuggestedEdit: hint,
			}
		}
		for i, mp := range m.Params {
			cp := mfn.Params[i+1]
			if cp.Mode != mp.Mode || !typeRefExactEqual(cp.Type, mp.Type) {
				return &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("type %q method %q does not match interface %q: parameter %d expects %s, got %s", sn, m.Name, ifaceName, i+1, formatParamType(mp.Type), formatParamType(cp.Type)),
					SuggestedEdit: fmt.Sprintf("change parameter %d of `%s.%s` to `%s`", i+1, sn, m.Name, formatTypeRefShort(mp.Type)),
				}
			}
		}
		if !typeRefExactEqual(mfn.RetType, m.RetType) || len(mfn.RetTypes) != len(m.RetTypes) {
			return &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q method %q does not match interface %q: return type expects %s, got %s", sn, m.Name, ifaceName, formatTypeRefShort(m.RetType), formatTypeRefShort(mfn.RetType)),
				SuggestedEdit: fmt.Sprintf("change return type of `%s.%s` to `%s`", sn, m.Name, formatTypeRefShort(m.RetType)),
			}
		}
		as := fmt.Sprintf("the interface method `%s.%s`", ifaceName, m.Name)
		if d := c.secretResultHidden(mfn, sp, as); d != nil {
			return d
		}
		if d := c.checkGhostCallee(mfn, sp, as); d != nil {
			return d
		}
		if m.Pure && mfn.Attr != "pure" {
			return &Diagnostic{
				ErrorCode:     "E106_IMPURE_EFFECT",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q method %q must be @pure to satisfy interface %q", sn, m.Name, ifaceName),
				SuggestedEdit: fmt.Sprintf("annotate `%s.%s` with `@pure`", sn, m.Name),
			}
		}
		if m.NoPanic && !fnHasNoPanic(mfn) {
			return &Diagnostic{
				ErrorCode:     "E314_NOPANIC_UNPROVEN",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q method %q must declare `nopanic` to satisfy interface %q", sn, m.Name, ifaceName),
				SuggestedEdit: fmt.Sprintf("add `nopanic` to `%s.%s`", sn, m.Name),
			}
		}
		for i := range m.RetTypes {
			if !typeRefExactEqual(mfn.RetTypes[i], m.RetTypes[i]) {
				return &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      sp,
					Message:   fmt.Sprintf("type %q method %q does not match interface %q: return value %d expects %s, got %s", sn, m.Name, ifaceName, i+1, formatTypeRefShort(m.RetTypes[i]), formatTypeRefShort(mfn.RetTypes[i])),
				}
			}
		}
		// Prevent capability-capturing closure smuggling through interface erasure:
		// a capability-bearing concrete receiver could return a closure capturing its
		// capability field, which the interface call site would then treat as untainted.
		if c.typeContainsCap(concrete, nil) && !c.paramsHaveCap(m.Params) {
			retHasFunc := c.typeContainsFunc(m.RetType, nil)
			for _, rt := range m.RetTypes {
				if c.typeContainsFunc(rt, nil) {
					retHasFunc = true
					break
				}
			}
			if retHasFunc {
				return &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_VIOLATION",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("capability-bearing type %q cannot satisfy interface %q: method %q returns a function value without taking a capability parameter", sn, ifaceName, m.Name),
					SuggestedEdit: "pass the required capability explicitly to the interface method instead of hiding it inside a returned closure",
				}
			}
		}
	}
	return nil
}

// refAddrDiag refuses an operation that would expose a Ref's heap address,
// which differs per run and must never reach consensus.
func (c *Checker) refAddrDiag(sp Span, what string) *Diagnostic {
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message:       what + ": a Ref[T] heap address differs per run (only == and != on Refs are allowed)",
		SuggestedEdit: "compare with == / != (or is_nil); use an IdMap or an explicit id field for identity keys"}
}

// checkRefBuiltinArgs fails closed: a builtin may take a Ref[T] argument only
// where the slot holds a heap reference, never a number, bool or str.
func (c *Checker) checkRefBuiltinArgs(callee string, args []CallArg, argTypes []TypeRef) *Diagnostic {
	scalarSlot := func(t TypeRef) bool {
		return isIntType(t.Name) || t.Name == "f32" || t.Name == "f64" || t.Name == "bool" || t.Name == "str"
	}
	for i, at := range argTypes {
		if at.Name != "Ref" {
			continue
		}
		ok := false
		switch callee {
		case "is_nil", "thread_spawn", "chan_send", "chan_try_send", "mutex_set", "assert", "proof_assert",
			"old", "ite", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "unfold", "fold", "declassify":
			ok = true
		case "idmap_put", "idmap_get", weakGet:
			ok = i == 1
		case weakNew:
			ok = i == 0
		case sliceLit:
			ok = true // the element type was checked
		case "push", "append":
			ok = i == 1 && len(argTypes) > 0 && argTypes[0].Name == "Slice" &&
				!scalarSlot(c.elemTypeFromKey(argTypes[0].DType, at.Span))
		case "map_set", "map_get", "map_has", "map_del":
			if i >= 1 && i <= 2 && len(argTypes) > 0 && argTypes[0].Name == "Map" {
				kv := strings.SplitN(argTypes[0].DType, ":", 2)
				if i == 1 {
					ok = !scalarSlot(c.elemTypeFromKey(kv[0], at.Span))
				} else {
					ok = callee == "map_set" && !scalarSlot(c.mapValType(argTypes[0].DType, at.Span))
				}
			}
		}
		if !ok {
			return c.refAddrDiag(args[i].Span, fmt.Sprintf("cannot pass Ref[T] to %s", callee))
		}
	}
	return c.checkBuiltinSlots(callee, args, argTypes)
}

// isNumSlotType: an integer or float type (unknown "" is left to later checks).
func isNumSlotType(t TypeRef) bool {
	return t.Name == "" || isIntType(t.Name) || t.Name == "f32" || t.Name == "f64"
}

// checkContractClause type-checks a requires/ensures clause with the same
// expression checker as the body, with `result` / `rN` bound to the results.
func (c *Checker) checkContractClause(e Expr, extra map[string]TypeRef) *Diagnostic {
	added := []string{}
	for n, t := range extra {
		if _, ok := c.vars[n]; !ok && t.Name != "" {
			c.vars[n] = &varInfo{ty: t, ghost: true}
			added = append(added, n)
		}
	}
	prevSpec := c.inSpecExpr
	c.inSpecExpr = true
	_, err := c.checkExpr(e)
	c.inSpecExpr = prevSpec
	for _, n := range added {
		delete(c.vars, n)
	}
	return err
}

// builtinSlotSigs declares each builtin's argument slots: 'n' number, 's' str,
// 'c' Chan[T] or legacy number handle, 'x' checked elsewhere (element/key/value/handle slots, polymorphic args).
var builtinSlotSigs = map[string]string{
	"rsqrt": "n", "sqrt": "n", "exp": "n", "log": "n", "cos": "n", "sin": "n", "pow": "nn",
	"f32_to_bits": "n", "f32_from_bits": "n", "f64_to_bits": "n", "f64_from_bits": "n",
	"f64_to_str": "n", "f64_is_nan": "n", "f64_is_inf": "n", "f64_inf": "n",
	"wrap_add": "nn", "wrap_sub": "nn", "wrap_mul": "nn",
	"i64_to_str": "n", "print_i64": "n", "print_f32": "n", "print_f64": "n", "print_byte": "n",
	"print_str": "s", "args_get": "n", "sleep_ms": "n",
	"str_to_f64": "s", "str_to_i64": "s", "str_to_bytes": "s", "str_eq": "ss", "str_cmp": "ss",
	"str_concat": "ss", "str_find": "ss", "str_slice": "snn", "str_byte": "sn",
	"tcp_listen": "n", "tcp_listen_addr": "sn", "tcp_port": "n", "tcp_peer_addr": "n",
	"tcp_accept": "n", "tcp_close": "n", "tcp_shutdown": "n", "tcp_read": "nn",
	"tcp_write": "nx", "tcp_connect": "xn", "tcp_connect_timeout": "xnn", "tcp_set_timeout": "nn", "tcp_accept_timeout": "nn",
	"mutex_lock": "n", "mutex_unlock": "n", "mutex_free": "n",
	"chan_new": "n", "chan_send_str": "nx", "chan_recv_str": "n", "chan_close": "c", "chan_free": "n",
	"chan_recv_timeout": "xn", "chan_select": "n", "thread_join": "n",
	"file_open": "xn", "file_pread": "nnn", "file_pwrite": "nnx", "file_read_bytes": "xnn",
	"file_fsync": "n", "file_size": "n", "file_close": "n", "csprng_bytes": "n",
	"idmap_put": "xxn",
}

// isKnownBuiltin: a name some backend accepts as a builtin. Any other callee not
// in c.funcs is unresolved (e.g. a sibling-file function in a one-file check).
func isKnownBuiltin(name string) bool {
	if strings.HasPrefix(name, "make_") || isPureBuiltin(name) || isObjectCapBuiltin(name) || isSimdBuiltin(name) || otherBuiltins[name] {
		return true
	}
	_, ok := builtinSlotSigs[name]
	return ok
}

var otherBuiltins = map[string]bool{
	"args_len": true, "cap": true, "dir_list": true, "dir_mkdir_all": true, "env_get": true, "env_has": true,
	"file_append_line": true, "file_exists": true, "file_len": true, "file_read_text": true, "file_read_u8": true,
	"file_remove": true, "file_rename": true, "flush_stdout": true, "http_get": true, "make": true, "mutex_new": true,
	"pop": true, "sig_shutdown_requested": true, "sig_trap_shutdown": true, "str_len": true, "tcp_peer_addr": true,
	"tcp_read_n": true, "thread_spawn": true, "time_ms": true, "tls_read": true, "view": true, "waitgroup_new": true,
}

// checkIntIndex requires an integer index or length (never an address).
func (c *Checker) checkIntIndex(ty TypeRef, sp Span, what string) *Diagnostic {
	if ty.Name == "" || isIntType(ty.Name) {
		return nil
	}
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message: fmt.Sprintf("%s must be an integer, got %s", what, formatTypeRefShort(ty))}
}

// checkBuiltinSlots: number conversions take numbers only, and values flowing
// into a builtin's typed slot (length, element, key, value) must be assignable.
func (c *Checker) checkBuiltinSlots(callee string, args []CallArg, argTypes []TypeRef) *Diagnostic {
	if sig, ok := builtinSlotSigs[callee]; ok {
		for i, at := range argTypes {
			if i >= len(sig) {
				break
			}
			var bad bool
			var want string
			switch sig[i] {
			case 'n':
				bad, want = !isNumSlotType(at), "a number"
			case 's':
				bad, want = at.Name != "" && at.Name != "str", "str"
			case 'c':
				bad, want = !isNumSlotType(at) && at.Name != "Chan", "a channel"
			}
			if bad {
				return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
					Message: fmt.Sprintf("argument %d of %s must be %s, got %s", i+1, callee, want, formatTypeRefShort(at))}
			}
		}
	}
	switch callee {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
		for i, at := range argTypes {
			if at.Name == "bool" {
				return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
					Message:       fmt.Sprintf("cannot convert bool to %s: a bool is not a number", callee),
					SuggestedEdit: "choose the number with an `if`"}
			}
			if at.Name != "" && !isNumType(at.Name) {
				return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
					Message: fmt.Sprintf("cannot convert %s to %s: only numbers convert (a heap value's address differs per run)", formatTypeRefShort(at), callee)}
			}
		}
	case "chan_send", "chan_try_send", "mutex_set":
		if len(argTypes) == 2 && (argTypes[0].Name == "Chan" || argTypes[0].Name == "Mutex") {
			return c.checkArg(args[1], argTypes[1], c.elemType(argTypes[0], args[1].Span), callee+" value")
		}
	case "push", "append":
		if len(argTypes) == 2 && argTypes[0].Name == "Slice" {
			return c.checkArg(args[1], argTypes[1], c.elemType(argTypes[0], args[1].Span), callee+" element")
		}
	case "map_set", "map_get", "map_has", "map_del":
		if len(argTypes) >= 2 && argTypes[0].Name == "Map" {
			kv := strings.SplitN(argTypes[0].DType, ":", 2)
			if err := c.checkArg(args[1], argTypes[1], c.elemTypeFromKey(kv[0], args[1].Span), callee+" key"); err != nil {
				return err
			}
			if callee == "map_set" && len(argTypes) == 3 {
				return c.checkArg(args[2], argTypes[2], c.elemType(argTypes[0], args[2].Span), "map_set value")
			}
		}
	}
	return nil
}

// checkBuiltinMutTarget: a builtin that mutates its first argument needs a
// place (variable, field or element); a temporary may share its buffer (§5.2).
func (c *Checker) checkBuiltinMutTarget(callee string, args []CallArg) *Diagnostic {
	switch callee {
	case "push", "map_set", "map_del":
	default:
		return nil
	}
	if len(args) == 0 || c.isMutPlace(args[0].Expr) {
		return nil
	}
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[0].Span,
		Message:       fmt.Sprintf("%s needs a mutable variable, field or element, not a temporary value", callee),
		SuggestedEdit: "bind the value to a `var` first, mutate it, and use that variable"}
}

// isMutPlace: a variable, or a field/element path rooted at one or passing
// through a Ref[T] (a heap object is shared on purpose, so its field is a place).
func (c *Checker) isMutPlace(e Expr) bool {
	for {
		switch x := e.(type) {
		case *IdentExpr:
			return true
		case *FieldExpr:
			if ty, ok := c.inferExprTypeBestEffort(x.X, nil); ok && ty.Name == "Ref" {
				return true
			}
			e = x.X
		case *IndexExpr:
			if x.BaseExpr == nil {
				return x.Base != ""
			}
			e = x.BaseExpr
		default:
			return false
		}
	}
}

func rootIdent(e Expr) *IdentExpr {
	for {
		switch x := e.(type) {
		case *IdentExpr:
			return x
		case *FieldExpr:
			e = x.X
		case *IndexExpr:
			if x.BaseExpr != nil {
				e = x.BaseExpr
			} else if x.Base != "" {
				return &IdentExpr{Name: x.Base, Span: x.Span}
			} else {
				return nil
			}
		default:
			return nil
		}
	}
}

func (c *Checker) checkNotScopedEscape(ty TypeRef, sp Span, where string) *Diagnostic {
	if ty.Scoped {
		return &Diagnostic{
			ErrorCode:     "E105_SCOPED_ESCAPE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("scoped function value cannot escape via %s", where),
			SuggestedEdit: "use a non-capturing/read-only `func(...)` or keep the callback within its call frame",
		}
	}
	if ty.Name == "Func" && ty.NonSend {
		return &Diagnostic{
			ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("closure capturing non-thread-safe state (such as Ref[T]) cannot escape via %s", where),
			SuggestedEdit: "keep closures capturing `Ref[T]` local (or pass to `scoped func`), or use `Mutex[T]`/`Chan[T]` for Send closures",
		}
	}
	return nil
}

func (c *Checker) elemTypeFromKey(key string, sp Span) TypeRef {
	if key == "Func" {
		return TypeRef{Name: "Func", DType: "?", Span: sp} // the key does not carry the signature
	}
	if strings.HasPrefix(key, "Ref:") {
		return TypeRef{Name: "Ref", DType: strings.TrimPrefix(key, "Ref:"), Span: sp}
	}
	if strings.HasPrefix(key, "Slice:") {
		return TypeRef{Name: "Slice", DType: strings.TrimPrefix(key, "Slice:"), Span: sp}
	}
	if strings.HasPrefix(key, "Array:") {
		rest := strings.TrimPrefix(key, "Array:")
		if n, _, ok := parseArrayDType(rest); ok {
			return TypeRef{Name: "Array", ArrayLen: n, DType: rest, Span: sp}
		}
		return TypeRef{Name: "Array", DType: rest, Span: sp}
	}
	if strings.HasPrefix(key, "Map:") {
		return TypeRef{Name: "Map", DType: strings.TrimPrefix(key, "Map:"), Span: sp}
	}
	if strings.HasPrefix(key, "Chan:") {
		return TypeRef{Name: "Chan", DType: strings.TrimPrefix(key, "Chan:"), Span: sp}
	}
	if strings.HasPrefix(key, "Mutex:") {
		return TypeRef{Name: "Mutex", DType: strings.TrimPrefix(key, "Mutex:"), Span: sp}
	}
	return TypeRef{Name: key, Span: sp}
}

func (c *Checker) mapValType(mapDType string, sp Span) TypeRef {
	colon := strings.IndexByte(mapDType, ':')
	if colon < 0 {
		return TypeRef{Name: "i64", Span: sp}
	}
	return c.elemTypeFromKey(mapDType[colon+1:], sp)
}

func (c *Checker) builtinMultiRetTypes(ce *CallExpr) ([]TypeRef, bool) {
	switch ce.Callee {
	case "idmap_get":
		return []TypeRef{{Name: "i64", Span: ce.Span}, {Name: "bool", Span: ce.Span}}, true
	case "chan_recv", "chan_try_recv", "chan_recv_timeout":
		if len(ce.Args) >= 1 {
			if chTy, err := c.checkExpr(ce.Args[0].Expr); err == nil && chTy.Name == "Chan" {
				return []TypeRef{c.elemType(chTy, ce.Span), {Name: "bool", Span: ce.Span}}, true
			}
		}
	}
	return nil, false
}

// ifaceMethod is the interface method that ce calls through a variable, or nil.
func (c *Checker) ifaceMethod(ce *CallExpr) *IfaceMethod {
	recv, meth, _ := strings.Cut(ce.Callee, ".")
	if vi := c.vars[recv]; vi != nil {
		return c.ifaces[vi.ty.Name].Method(meth)
	}
	return nil
}

// methodOf finds a method of ty, also of the struct behind a Ref and of an imported type.
func (c *Checker) methodOf(ty TypeRef, meth string) (string, *FnDecl) {
	names := []string{ty.Name + "." + meth}
	if ty.Name == "Ref" {
		names = []string{"Ref_" + ty.DType + "." + meth, ty.DType + "." + meth}
	}
	for _, n := range names {
		if fn := c.funcs[n]; fn != nil {
			return n, fn
		}
	}
	for n, fn := range c.funcs {
		if fn.Recv != nil && strings.HasSuffix(n, "."+names[len(names)-1]) {
			return n, fn
		}
	}
	return "", nil
}

func (c *Checker) collectClosureCaptures(fl *FnLitExpr, outer map[string]*varInfo) []CaptureInfo {
	local := map[string]bool{"_": true} // no variable: an outer `_` is a parameter or a match binding
	for _, p := range fl.Params {
		local[p.Name] = true
	}
	used := map[string]bool{}
	mutated := map[string]bool{}

	var scanExpr func(e Expr)
	var scanStmts func(stmts []Stmt)
	scanExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if !local[ex.Name] {
				if _, ok := outer[ex.Name]; ok {
					used[ex.Name] = true
				}
			}
		case *BinaryExpr:
			scanExpr(ex.Left)
			scanExpr(ex.Right)
		case *UnaryExpr:
			scanExpr(ex.X)
		case *TryExpr:
			scanExpr(ex.X)
		case *CoalesceExpr:
			scanExpr(ex.Left)
			scanExpr(ex.Right)
		case *FieldExpr:
			scanExpr(ex.X)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				scanExpr(ex.BaseExpr)
			} else if ex.Base != "" && !local[ex.Base] {
				if _, ok := outer[ex.Base]; ok {
					used[ex.Base] = true
				}
			}
			scanExpr(ex.Index)
			for _, r := range ex.Rest {
				scanExpr(r)
			}
		case *SliceExpr:
			if ex.Base != "" && !local[ex.Base] {
				if _, ok := outer[ex.Base]; ok {
					used[ex.Base] = true
				}
			}
			scanExpr(ex.Lo)
			scanExpr(ex.Hi)
		case *StructLitExpr:
			for _, f := range ex.Fields {
				scanExpr(f.Value)
			}
		case *CallExpr:
			if !local[ex.Callee] {
				if _, ok := outer[ex.Callee]; ok {
					used[ex.Callee] = true
				}
			}
			if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
				recv := ex.Callee[:idx]
				if !local[recv] {
					if vi, ok := outer[recv]; ok {
						used[recv] = true
						if _, fn := c.methodOf(vi.ty, ex.Callee[idx+1:]); fn != nil && len(fn.Params) > 0 && fn.Params[0].Mode == ModeMut {
							mutated[recv] = true
						}
					}
				}
			}
			calleeFn := c.funcs[ex.Callee]
			for ai, a := range ex.Args {
				isMutArg := a.Mode == ModeMut || (calleeFn != nil && ai < len(calleeFn.Params) && calleeFn.Params[ai].Mode == ModeMut)
				if isMutArg {
					if id := rootIdent(a.Expr); id != nil && !local[id.Name] {
						if _, ok := outer[id.Name]; ok {
							used[id.Name] = true
							mutated[id.Name] = true
						}
					}
				}
				scanExpr(a.Expr)
			}
		case *FnLitExpr:
			for _, capInfo := range c.collectClosureCaptures(ex, outer) {
				if !local[capInfo.Name] {
					used[capInfo.Name] = true
					if capInfo.ByRef {
						mutated[capInfo.Name] = true
					}
				}
			}
		}
	}
	scanStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				scanExpr(s.Init)
				local[s.Name] = true
			case *MultiVarDeclStmt:
				scanExpr(s.Init)
				for _, nm := range s.Names {
					local[nm] = true
				}
			case *AssignStmt:
				scanExpr(s.Value)
				if s.Name != "_" && !local[s.Name] {
					if _, ok := outer[s.Name]; ok {
						used[s.Name] = true
						mutated[s.Name] = true
					}
				}
			case *MultiAssignStmt:
				scanExpr(s.Init)
				for _, nm := range s.Names {
					if nm != "_" && !local[nm] {
						if _, ok := outer[nm]; ok {
							used[nm] = true
							mutated[nm] = true
						}
					}
				}
			case *FieldAssignStmt:
				scanExpr(s.Value)
				if !local[s.Base] {
					if _, ok := outer[s.Base]; ok {
						used[s.Base] = true
						mutated[s.Base] = true
					}
				}
			case *IndexAssignStmt:
				scanExpr(s.Index)
				for _, r := range s.Rest {
					scanExpr(r)
				}
				scanExpr(s.Value)
				if !local[s.Base] {
					if _, ok := outer[s.Base]; ok {
						used[s.Base] = true
						mutated[s.Base] = true
					}
				}
			case *ReturnStmt:
				if len(s.Values) > 0 {
					for _, v := range s.Values {
						scanExpr(v)
					}
				} else {
					scanExpr(s.Value)
				}
			case *ExprStmt:
				scanExpr(s.Expr)
			case *IfStmt:
				scanExpr(s.Cond)
				scanStmts(s.Then)
				scanStmts(s.Else)
			case *WhileStmt:
				scanExpr(s.Cond)
				for _, cs := range [][]Contract{s.Invariants, s.Decreases} {
					for _, ct := range cs {
						scanExpr(ct.Expr)
					}
				}
				scanStmts(s.Body)
			case *SwitchStmt:
				scanExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						scanExpr(v)
					}
					scanStmts(sc.Body)
				}
			case *MatchStmt:
				scanExpr(s.Expr)
				for _, arm := range s.Arms {
					scanStmts(arm.Body)
				}
			case *RegionStmt:
				scanStmts(s.Body)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt})
			case *WithStmt:
				scanExpr(s.Target)
				if id := rootIdent(s.Target); s.IsMut && id != nil && !local[id.Name] {
					// A Mutex is a handle: what it holds changes, the variable does not.
					if vi, ok := outer[id.Name]; ok && vi.ty.Name != "Mutex" {
						mutated[id.Name] = true
					}
				}
				local[s.Name] = true
				scanStmts(s.Body)
			}
		}
	}
	scanStmts(fl.Body)
	var names []string
	for nm := range used {
		names = append(names, nm)
	}
	// Deterministic sorted order
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	var caps []CaptureInfo
	for _, nm := range names {
		caps = append(caps, CaptureInfo{Name: nm, Ty: outer[nm].ty, ByRef: mutated[nm], MutRef: outer[nm].isMutRefParam})
	}
	return caps
}

const deferScope = "defer statement cannot reference block-scoped variable"

func (c *Checker) checkDeferStmtValid(st Stmt) *Diagnostic {
	if st == nil {
		return nil
	}
	var found *Diagnostic
	var checkIdent func(name string, sp Span)
	checkIdent = func(name string, sp Span) {
		if found != nil || name == "" || name == "_" {
			return
		}
		if vi, ok := c.vars[name]; ok && (vi.scopeDepth > 1 || vi.scopedProj) {
			msg := fmt.Sprintf(deferScope+" %q declared inside a nested block", name)
			if vi.scopedProj {
				msg = fmt.Sprintf("defer statement cannot reference `with` projection %q, which ends before the function returns", name)
			}
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          sp,
				Message:       msg,
				SuggestedEdit: fmt.Sprintf("declare %q in function top-level scope so it remains in scope when defer runs on return", name),
			}
		}
	}
	var walkExpr func(Expr)
	var walkStmt func(Stmt)
	walkExpr = func(e Expr) {
		if e == nil || found != nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			checkIdent(ex.Name, ex.Span)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *TryExpr:
			walkExpr(ex.X)
		case *CoalesceExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *FieldExpr:
			walkExpr(ex.X)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				walkExpr(ex.BaseExpr)
			} else {
				checkIdent(ex.Base, ex.Span)
			}
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *SliceExpr:
			checkIdent(ex.Base, ex.Span)
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		case *CallExpr:
			if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
				checkIdent(ex.Callee[:dot], ex.Span)
			} else {
				checkIdent(ex.Callee, ex.Span)
			}
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *FnLitExpr:
			for _, capInfo := range c.collectClosureCaptures(ex, c.vars) {
				checkIdent(capInfo.Name, ex.Span)
			}
		case *QuantExpr:
			walkExpr(ex.Collection)
			walkExpr(ex.Where)
			walkExpr(ex.Body)
		}
	}
	walkBlock := func(b []Stmt) {
		for _, st := range b {
			walkStmt(st)
		}
	}
	walkStmt = func(s Stmt) {
		if s == nil || found != nil {
			return
		}
		switch x := s.(type) {
		case *ReturnStmt:
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          x.Span,
				Message:       "defer statement cannot contain `return`",
				SuggestedEdit: "move the `return` out of `defer`",
			}
		case *BreakStmt:
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          x.Span,
				Message:       "defer statement cannot contain `break`",
				SuggestedEdit: "move `break` out of `defer`",
			}
		case *ContinueStmt:
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          x.Span,
				Message:       "defer statement cannot contain `continue`",
				SuggestedEdit: "move `continue` out of `defer`",
			}
		case *AssignStmt:
			checkIdent(x.Name, x.Span)
			walkExpr(x.Value)
		case *FieldAssignStmt:
			checkIdent(x.Base, x.Span)
			walkExpr(x.Value)
		case *IndexAssignStmt:
			checkIdent(x.Base, x.Span)
			walkExpr(x.Index)
			for _, r := range x.Rest {
				walkExpr(r)
			}
			walkExpr(x.Value)
		case *VarDeclStmt:
			walkExpr(x.Init)
		case *MultiVarDeclStmt:
			walkExpr(x.Init)
		case *MultiAssignStmt:
			for _, n := range x.Names {
				checkIdent(n, x.Span)
			}
			walkExpr(x.Init)
		case *ExprStmt:
			walkExpr(x.Expr)
		case *IfStmt:
			walkExpr(x.Cond)
			walkBlock(x.Then)
			walkBlock(x.Else)
		case *WhileStmt:
			walkExpr(x.Cond)
			walkBlock(x.Body)
		case *SwitchStmt:
			walkExpr(x.Expr)
			for _, sc := range x.Cases {
				for _, v := range sc.Values {
					walkExpr(v)
				}
				walkBlock(sc.Body)
			}
		case *MatchStmt:
			walkExpr(x.Expr)
			for _, arm := range x.Arms {
				walkBlock(arm.Body)
			}
		case *WithStmt:
			walkExpr(x.Target)
			walkBlock(x.Body)
		case *RegionStmt:
			walkBlock(x.Body)
		case *DeferStmt:
			walkStmt(x.Stmt)
		}
	}
	walkStmt(st)
	return found
}

func (c *Checker) checkStmt(st Stmt) *Diagnostic {
	switch s := st.(type) {
	case *VarDeclStmt:
		c.lastFnCaptures = nil
		c.lastMaxCaptureDepth = 0
		isGhostDecl := s.Ghost || c.inGhost
		if !isGhostDecl {
			if err := c.checkNoGhostInExpr(s.Init, fmt.Sprintf("non-ghost variable %q", s.Name)); err != nil {
				return err
			}
		}
		if s.Type != nil && idmapInContainer(*s.Type) {
			return c.idmapContainerErr(*s.Type)
		}
		prevGhost := c.inGhost
		if isGhostDecl {
			c.inGhost = true
		}
		if s.RangeOf {
			if err := c.checkRange(s); err != nil {
				return err
			}
		}
		if strings.HasPrefix(s.Name, "res"+shadowMark) {
			c.wholeCall, _ = s.Init.(*CallExpr)
		}
		ty, err := c.checkExpr(s.Init)
		c.inGhost = prevGhost
		if err != nil {
			return err
		}
		c.dropCaptures(ty)
		caps := c.lastFnCaptures
		capsCap := ty.CapCapture
		if s.Type != nil {
			if err := c.checkTypeKnown(*s.Type, s.Span); err != nil {
				return err
			}
			if err := c.checkTypeRefContractPurity(*s.Type, "variable type"); err != nil {
				return err
			}
			if lit, isLit := s.Init.(*IntLitExpr); isLit && lit.Unsigned && s.Type.Name != "u64" {
				return &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      s.Span,
					Message:   fmt.Sprintf("integer literal %d overflows type %q", lit.UVal, s.Type.Name),
				}
			}
			if isCapType(s.Type.Name) && ty.Name != s.Type.Name {
				return &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot forge capability %q from value of type %q", s.Type.Name, ty.Name),
					SuggestedEdit: fmt.Sprintf("obtain %q from `main(os OS)` or a caller parameter", s.Type.Name),
				}
			}
			if ty.Scoped && !s.Type.Scoped {
				return c.checkNotScopedEscape(ty, s.Span, fmt.Sprintf("non-scoped variable %q", s.Name))
			}
			if err := c.checkStoreIn(isGhostDecl, s.Init, ty, *s.Type, s.Span, fmt.Sprintf("declaration of %q", s.Name)); err != nil {
				return err
			}
			rhsNonSend := ty.NonSend
			ty = *s.Type
			ty.NonSend = ty.NonSend || rhsNonSend
		} else if isVoid(ty) || ty.Name == "nil" {
			if err := c.typeErr(s.Span, "cannot tell the type of %q from its value (%s)", s.Name, formatTypeRefShort(ty)); err != nil {
				return err
			}
		}
		if s.Type == nil && ty.Name == "f32" && !c.lenient {
			if why := c.numberLoss(s.Init, "f32", "f32"); why != "" {
				d := c.typeErr(s.Span, "declaration of %q: %s", s.Name, why)
				d.SuggestedEdit = fmt.Sprintf("give it a type: `var %s f64 = ...`", s.Name)
				return d
			}
		}
		if s.Name != "_" {
			if err := c.declareInBlock(s.Name, s.Span); err != nil {
				return err
			}
			origNonSend := ty.NonSend
			if ns, _ := c.typeIsNonSend(ty, nil); ns {
				origNonSend = true
			}
			knownSendFn := c.exprIsKnownSendFn(s.Init, ty) && !origNonSend
			vi := &varInfo{
				ty:              ty,
				mutable:         s.Mutable,
				ghost:           isGhostDecl,
				scopeDepth:      len(c.blockDecls),
				maxCaptureDepth: c.lastMaxCaptureDepth,
				capturesCap:     capsCap,
				nonSend:         origNonSend,
				isKnownSendFn:   knownSendFn,
			}
			for _, ci := range caps {
				vi.capturedVars = append(vi.capturedVars, ci.Name)
				if ci.ByRef {
					vi.capturedByRef = append(vi.capturedByRef, ci.Name)
				}
			}
			c.vars[s.Name] = vi
			if !isGhostDecl {
				c.noteErrorVar(s, s.Name, s.Span, ty)
			}
		}
		return nil

	case *MultiVarDeclStmt:
		if err := c.checkNoGhostInExpr(s.Init, "a call whose results are kept"); err != nil {
			return err
		}
		c.wholeCall, _ = s.Init.(*CallExpr)
		c.multiInit = s.Init
		if !s.Mutable && !s.OneUse && len(s.Names) == 2 {
			c.chanRecvOK = s.Init
		}
		ity, err := c.checkExpr(s.Init)
		c.multiInit = nil
		c.chanRecvOK = nil
		if err != nil {
			return err
		}
		ce, ok := s.Init.(*CallExpr)
		if !ok {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: "multi-value declaration requires a function call"}
		}
		var retTypes []TypeRef
		retCap := false
		if bRets, bok := c.builtinMultiRetTypes(ce); bok {
			retTypes = bRets
		} else if fn, fok := c.funcs[ce.Callee]; fok {
			retTypes = fn.RetTypes
			retCap = c.paramsHaveCap(fn.Params)
		} else if im := c.ifaceMethod(ce); im != nil {
			retTypes = im.RetTypes
			retCap = c.paramsHaveCap(im.Params)
		}
		if rets := resultsOf(c.structs, ity); rets != nil {
			retTypes = rets
			c.unit.packedCalls[s.Init] = len(rets)
			retCap = retCap || ity.CapCapture
		}
		if len(retTypes) != len(s.Names) {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: fmt.Sprintf("assignment count mismatch: %d variables for %q", len(s.Names), ce.Callee)}
		}
		for i, nm := range s.Names {
			if nm != "_" {
				sp := s.Span
				if i < len(s.NameSpans) && s.NameSpans[i].Line > 0 {
					sp = s.NameSpans[i]
				}
				if err := c.declareInBlock(nm, sp); err != nil {
					return err
				}
				c.vars[nm] = &varInfo{ty: retTypes[i], mutable: s.Mutable, ghost: c.inGhost, scopeDepth: len(c.blockDecls), capturesCap: retCap}
				c.noteErrorVar(s, nm, sp, retTypes[i])
			}
		}
		return nil

	case *MultiAssignStmt:
		if err := c.checkNoGhostInExpr(s.Init, "a call whose results are kept"); err != nil {
			return err
		}
		c.wholeCall, _ = s.Init.(*CallExpr)
		c.multiInit = s.Init
		if len(s.Names) == 2 && s.Names[0] == "_" {
			c.chanRecvOK = s.Init
		}
		ity, err := c.checkExpr(s.Init)
		c.multiInit = nil
		c.chanRecvOK = nil
		if err != nil {
			return err
		}
		ce, ok := s.Init.(*CallExpr)
		if !ok {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: "multi-value assignment requires a function call"}
		}
		var retTypes []TypeRef
		retCap := false
		if bRets, bok := c.builtinMultiRetTypes(ce); bok {
			retTypes = bRets
		} else if fn, fok := c.funcs[ce.Callee]; fok {
			retTypes = fn.RetTypes
			retCap = c.paramsHaveCap(fn.Params)
		} else if im := c.ifaceMethod(ce); im != nil {
			retTypes = im.RetTypes
			retCap = c.paramsHaveCap(im.Params)
		}
		if rets := resultsOf(c.structs, ity); rets != nil {
			retTypes = rets
			c.unit.packedCalls[s.Init] = len(rets)
			retCap = retCap || ity.CapCapture
		}
		if len(retTypes) != len(s.Names) {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: fmt.Sprintf("assignment count mismatch: %d targets for %q", len(s.Names), ce.Callee)}
		}
		for i, nm := range s.Names {
			if nm == "_" {
				continue
			}
			vi, exists := c.vars[nm]
			if !exists {
				return &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: s.Span,
					Message: fmt.Sprintf("undefined variable %q", nm)}
			}
			if vi.moved {
				return &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: s.Span,
					Message: fmt.Sprintf("variable %q was moved at line %d and cannot be assigned", nm, vi.movedAt.Line)}
			}
			if vi.lockedMut || vi.lockedRead {
				return &Diagnostic{
					ErrorCode:     "E102_MUT_ALIAS",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot assign to %q while projected by an active `with` block", nm),
					SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
				}
			}
			if !vi.mutable {
				return &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: s.Span,
					Message:       fmt.Sprintf("cannot assign to immutable binding %q", nm),
					SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", nm)}
			}
			if vi.isMutRefParam {
				return &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: s.Span,
					Message:       fmt.Sprintf("cannot rebind `mut Ref[T]` parameter %q", nm),
					SuggestedEdit: fmt.Sprintf("mutate fields of %q instead of reassigning the reference parameter", nm)}
			}
			if c.inGhost && !vi.ghost {
				return c.ghostErr(s.Span, fmt.Sprintf("ghost code cannot mutate non-ghost variable %q", nm),
					"only assign to `ghost var` variables inside `ghost { ... }` or `lemma`")
			}
			if err := c.checkStoreIn(vi.ghost, nil, retTypes[i], vi.ty, s.Span, fmt.Sprintf("assignment to %q", nm)); err != nil {
				return err
			}
			if rt := capMarked(retTypes[i], retCap); rt.CapCapture && (!vi.capturesCap || vi.capFixed) {
				if err := c.refuseCapClosure(rt, s.Span, fmt.Sprintf("variable %q, which was declared without one or belongs to a caller", nm)); err != nil {
					return err
				}
				vi.capturesCap = true
			}
		}
		return nil

	case *AssignStmt:
		if s.Name == "_" {
			ty, err := c.checkExpr(s.Value)
			if err == nil && isVoid(ty) {
				err = c.typeHint("write the call alone, without `_ =`", s.Span, "assignment to _: the expression has no value")
			}
			if err == nil && ty.Name == "nil" {
				err = c.typeErr(s.Span, "assignment to _: `nil` has no type here")
			}
			return err
		}
		vi, ok := c.vars[s.Name]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("undefined variable %q", s.Name),
			}
		}
		if vi.moved {
			return &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("variable %q was moved at line %d and cannot be assigned", s.Name, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("pass `borrow %s` instead of `sink %s`", s.Name, s.Name),
			}
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign to %q while projected by an active `with` block", s.Name),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign to immutable binding %q", s.Name),
				SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", s.Name),
			}
		}
		if vi.isMutRefParam {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot rebind `mut Ref[T]` parameter %q", s.Name),
				SuggestedEdit: fmt.Sprintf("mutate fields of %q instead of reassigning the reference parameter", s.Name),
			}
		}
		if c.inGhost && !vi.ghost {
			return &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("ghost code cannot mutate non-ghost variable %q", s.Name),
				SuggestedEdit: "only assign to `ghost var` variables inside `ghost { ... }` or `lemma`",
			}
		}
		if !vi.ghost {
			if err := c.checkNoGhostInExpr(s.Value, fmt.Sprintf("assignment to non-ghost variable %q", s.Name)); err != nil {
				return err
			}
		}
		c.lastFnCaptures = nil
		c.lastMaxCaptureDepth = 0
		prevGhostAssign := c.inGhost
		if vi.ghost {
			c.inGhost = true
		}
		vty, err := c.checkExpr(s.Value)
		c.inGhost = prevGhostAssign
		if err != nil {
			return err
		}
		c.dropCaptures(vty)
		if vty.Scoped && !vi.ty.Scoped {
			return c.checkNotScopedEscape(vty, s.Span, fmt.Sprintf("assignment to non-scoped variable %q", s.Name))
		}
		if c.lastMaxCaptureDepth > c.placeDepth(s.Name) {
			return &Diagnostic{
				ErrorCode:     "E105_SCOPED_ESCAPE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("scoped closure ends with the block it is created in, so it cannot be assigned to outer binding %q", s.Name),
				SuggestedEdit: fmt.Sprintf("create the closure in the block that declares %q, or write to no captured variable", s.Name),
			}
		}
		if lit, isLit := s.Value.(*IntLitExpr); isLit && lit.Unsigned && vi.ty.Name != "u64" {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("integer literal %d overflows type %q", lit.UVal, vi.ty.Name),
			}
		}
		if len(c.blockDecls) <= vi.scopeDepth { // in a branch the old closure may stay
			vi.capturedVars = nil
			vi.capturedByRef = nil
		}
		if vty.CapCapture && (!vi.capturesCap || vi.capFixed) {
			// The binding's mark is fixed where it is declared, so a later read cannot miss it.
			if err := c.refuseCapClosure(vty, s.Span, fmt.Sprintf("variable %q, which was declared without one or belongs to a caller", s.Name)); err != nil {
				return err
			}
			vi.capturesCap = true
		}
		if c.lastMaxCaptureDepth > vi.maxCaptureDepth {
			vi.maxCaptureDepth = c.lastMaxCaptureDepth
		}
		vNonSend := vty.NonSend
		if ns, _ := c.typeIsNonSend(vty, nil); ns {
			vNonSend = true
		}
		if vNonSend {
			if vi.isMutParam && !vi.ty.Scoped {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot assign non-Send closure/value into non-scoped mut parameter %q", s.Name),
					SuggestedEdit: "mark the parameter `scoped func(...)` or avoid capturing non-Send state like Ref[T]",
				}
			}
			if vi.scopedProj && vi.projRoot != "" {
				if rv, okR := c.vars[vi.projRoot]; okR {
					if rv.isMutParam && !rv.ty.Scoped {
						return &Diagnostic{
							ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
							File:          c.file,
							Span:          s.Span,
							Message:       fmt.Sprintf("cannot assign non-Send closure/value through `with mut` into non-scoped mut parameter %q", vi.projRoot),
							SuggestedEdit: "mark the parameter `scoped func(...)` or avoid capturing non-Send state like Ref[T]",
						}
					}
					rv.nonSend = true
					rv.isKnownSendFn = false
				}
			}
		}
		vi.nonSend = vNonSend
		vi.isKnownSendFn = c.exprIsKnownSendFn(s.Value, vty) && !vNonSend
		for _, ci := range c.lastFnCaptures {
			vi.capturedVars = append(vi.capturedVars, ci.Name)
			if ci.ByRef {
				vi.capturedByRef = append(vi.capturedByRef, ci.Name)
			}
		}
		return c.checkStoreIn(vi.ghost, s.Value, vty, vi.ty, s.Span, fmt.Sprintf("assignment to %q", s.Name))

	case *FieldAssignStmt:
		vi, ok := c.vars[s.Base]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("undefined variable %q", s.Base),
			}
		}
		if vi.moved {
			return &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("variable %q was moved at line %d and cannot be mutated", s.Base, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("borrow %s instead of moving it", s.Base),
			}
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot mutate field %q of %q while projected by an active `with` block", s.Field, s.Base),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign field %q on immutable binding %q", s.Field, s.Base),
				SuggestedEdit: fmt.Sprintf("pass `mut %s` or declare it with `var`", s.Base),
			}
		}
		if c.inGhost && !vi.ghost {
			return &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("ghost code cannot mutate field %q of non-ghost variable %q", s.Field, s.Base),
				SuggestedEdit: "only mutate `ghost var` bindings inside `ghost` blocks or lemmas",
			}
		}
		if vi.ty.Name == "Ref" {
			if err := c.checkGhostRefWrite(s.Base, vi.ghost, vi.ty, s.Span); err != nil {
				return err
			}
		}
		if !vi.ghost {
			if err := c.checkNoGhostInExpr(s.Value, fmt.Sprintf("field assignment `%s.%s`", s.Base, s.Field)); err != nil {
				return err
			}
		}
		structName := vi.ty.Name
		if vi.ty.Name == "Ref" {
			structName = vi.ty.DType
		}
		sd, ok := c.structs[structName]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("type %q is not a struct", writtenType(vi.ty)),
			}
		}
		found := false
		var fldType TypeRef
		for _, fld := range sd.Fields {
			if fld.Name == s.Field {
				found = true
				if err := c.checkFieldVisible(sd, fld.Name, s.Span); err != nil {
					return err
				}
				fldType = fld.Type
				break
			}
		}
		if !found {
			return withNearName(&Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, s.Field),
			}, s.Field, fieldNames(sd))
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "field assignment"); err != nil {
			return err
		}
		if !c.typeContainsCap(TypeRef{Name: sd.Name}, nil) {
			if err := c.refuseCapClosure(vty, s.Span, fmt.Sprintf("field %s.%s of a struct without a capability", sd.Name, s.Field)); err != nil {
				return err
			}
		}
		return c.checkStoreIn(vi.ghost, s.Value, vty, fldType, s.Span, fmt.Sprintf("assignment to field %s.%s", s.Base, s.Field))

	case *IndexAssignStmt:
		vi, err := c.indexableVar(s.Base, s.Span, true)
		if err != nil {
			return err
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot mutate elements of %q while projected by an active `with` block", s.Base),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot store into elements of immutable binding %q", s.Base),
				SuggestedEdit: fmt.Sprintf("pass `mut %s` or declare it with `var`", s.Base),
			}
		}
		if c.inGhost && !vi.ghost {
			return &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("ghost code cannot mutate elements of non-ghost slice %q", s.Base),
				SuggestedEdit: "only mutate `ghost var` bindings inside `ghost` blocks or lemmas",
			}
		}
		if !vi.ghost {
			if err := c.checkNoGhostInExpr(s.Index, fmt.Sprintf("index of non-ghost slice %q", s.Base)); err != nil {
				return err
			}
			if err := c.checkNoGhostInExpr(s.Value, fmt.Sprintf("element assignment to non-ghost slice %q", s.Base)); err != nil {
				return err
			}
		}
		if err := c.checkIndexValue(s.Index); err != nil {
			return err
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "slice element assignment"); err != nil {
			return err
		}
		if err := c.refuseCapClosure(vty, s.Span, fmt.Sprintf("an element of %q", s.Base)); err != nil {
			return err
		}
		return c.checkStoreIn(vi.ghost, s.Value, vty, c.elemType(vi.ty, s.Span), s.Span, fmt.Sprintf("element of %q", s.Base))

	case *MatchStmt:
		if err := c.checkNoGhostInExpr(s.Expr, "non-ghost `match` scrutinee"); err != nil {
			return err
		}
		sty, err := c.checkExpr(s.Expr)
		if err != nil {
			return err
		}
		ed, ok := c.enums[sty.Name]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("match scrutinee has non-enum type %q", writtenType(sty)),
			}
		}
		variants := make(map[string]EnumVariant, len(ed.Variants))
		for _, v := range ed.Variants {
			variants[v.Name] = v
		}
		covered := make(map[string]bool)
		hasWild := false
		// For synthetic top-level `?`/`??` continuation matches, check the early-exit arm
		// (Arms[1]) first in a nested block scope, then check the continuation arm (Arms[0])
		// in the enclosing block scope so top-level bindings and statements remain at
		// scopeDepth == 1 for `defer`.
		armOrder := make([]int, len(s.Arms))
		if s.TryContinuation && len(s.Arms) == 2 {
			armOrder[0], armOrder[1] = 1, 0
		} else {
			for i := range s.Arms {
				armOrder[i] = i
			}
		}
		for _, ai := range armOrder {
			arm := s.Arms[ai]
			flatCont := s.TryContinuation && len(s.Arms) == 2 && ai == 0
			if name := sourceType(ed.Name); !arm.Wildcard && c.hidden(name, ed.Pkg) {
				return privateName(c.file, arm.Span, "case", arm.Variant, name, ed.Pkg, nil)
			}
			saved := make(map[string]*varInfo, len(c.vars))
			for k, v := range c.vars {
				saved[k] = v
			}
			if arm.Wildcard {
				hasWild = true
			} else {
				v, ok := variants[arm.Variant]
				if !ok {
					return &Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      arm.Span,
						Message:   fmt.Sprintf("enum %q has no variant %q", ed.Name, arm.Variant),
					}
				}
				if arm.EnumName != "" && arm.EnumName != ed.Name && arm.EnumName != sourceType(ed.Name) {
					return &Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      arm.EnumSpan,
						Message:   fmt.Sprintf("case of %q in a match on %q", arm.EnumName, ed.Name),
					}
				}
				armOwner := arm.EnumName
				if armOwner == "" {
					armOwner = arm.Variant
				}
				if err := c.noTypeArgs(armOwner, arm.EnumTypeArgs, arm.Span); err != nil {
					return err
				}
				if covered[arm.Variant] {
					if err := c.typeErr(arm.Span, "variant %s.%s is matched twice", ed.Name, arm.Variant); err != nil {
						return err
					}
				}
				covered[arm.Variant] = true
				if arm.Binding != "" {
					if !v.HasType {
						return &Diagnostic{
							ErrorCode: "E200_TYPE_ERROR",
							File:      c.file,
							Span:      arm.Span,
							Message:   fmt.Sprintf("unit variant %s.%s has no payload to bind", ed.Name, v.Name),
						}
					}
					sd := len(c.blockDecls) + 1
					if flatCont {
						sd = len(c.blockDecls)
					}
					c.vars[arm.Binding] = &varInfo{ty: v.Type, mutable: false, scopeDepth: sd,
						capturesCap: c.typeContainsCap(TypeRef{Name: ed.Name}, nil)}
				}
			}
			if flatCont {
				if arm.Binding != "" && len(c.blockDecls) > 0 {
					c.blockDecls[len(c.blockDecls)-1][arm.Binding] = arm.Span
				}
				err := c.checkBody(arm.Body)
				c.vars = saved
				if err != nil {
					return err
				}
				continue
			}
			armInit := map[string]Span{}
			if arm.Binding != "" {
				armInit[arm.Binding] = arm.Span
			}
			c.pushBlockDecls(armInit)
			err := c.checkBody(arm.Body)
			c.popBlockDecls()
			c.vars = saved
			if err != nil {
				return err
			}
		}
		if !hasWild {
			var missing []string
			for _, v := range ed.Variants {
				if !covered[v.Name] {
					missing = append(missing, v.Name)
				}
			}
			if len(missing) > 0 {
				return &Diagnostic{
					ErrorCode:     "E208_NON_EXHAUSTIVE_MATCH",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("non-exhaustive match on enum %q: missing variant(s) %s", ed.Name, strings.Join(missing, ", ")),
					SuggestedEdit: fmt.Sprintf("add arm(s) for %s or a `_ => { ... }` wildcard", strings.Join(missing, ", ")),
				}
			}
		}
		return nil

	case *ReturnStmt:
		if len(s.Values) > 0 {
			if err := c.checkReturnCount(s); err != nil {
				return err
			}
			for i, v := range s.Values {
				if err := c.checkNoGhostInExpr(v, "non-ghost return value"); err != nil {
					return err
				}
				vty, err := c.checkExpr(v)
				if err != nil {
					return err
				}
				if err := c.checkNotScopedEscape(vty, s.Span, "return"); err != nil {
					return err
				}
				if err := c.checkCapReturn(vty, s.Span); err != nil {
					return err
				}
				if i < len(c.cur.RetTypes) {
					if err := c.checkStore(v, vty, c.cur.RetTypes[i], s.Span, "return statement"); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if s.Value == nil {
			return c.checkReturnCount(s)
		}
		if err := c.checkNoGhostInExpr(s.Value, "non-ghost return value"); err != nil {
			return err
		}
		if len(c.cur.RetTypes) > 1 {
			c.wholeCall, _ = s.Value.(*CallExpr)
		} else if resultsOf(c.structs, c.cur.RetType) != nil {
			c.wholeCall, _ = s.Value.(*CallExpr) // of a function that this compiler wrote
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "return"); err != nil {
			return err
		}
		if err := c.checkCapReturn(vty, s.Span); err != nil {
			return err
		}
		if err := c.checkReturnCount(s); err != nil || len(c.cur.RetTypes) > 1 {
			return err
		}
		return c.checkStore(s.Value, vty, c.cur.RetType, s.Span, "return statement")

	case *SwitchStmt:
		var scrut TypeRef
		if s.Expr != nil {
			if err := c.checkNoGhostInExpr(s.Expr, "non-ghost switch scrutinee"); err != nil {
				return err
			}
			ty, err := c.checkExpr(s.Expr)
			if err != nil {
				return err
			}
			scrut = ty
		}
		c.breakable++
		defer func() { c.breakable-- }()
		seen := map[string]Span{}
		for _, sc := range s.Cases {
			for _, v := range sc.Values {
				if err := c.checkNoGhostInExpr(v, "non-ghost switch case"); err != nil {
					return err
				}
				if s.Expr == nil {
					if err := c.checkCond(v, "switch case"); err != nil {
						return err
					}
					continue
				}
				vty, err := c.checkExpr(v)
				if err != nil {
					return err
				}
				if _, err := c.binaryType(&BinaryExpr{Op: "==", Left: s.Expr, Right: v, Span: v.ExprSpan()}, scrut, vty); err != nil {
					return err
				}
				if err := c.checkCaseOnce(v, seen); err != nil {
					return err
				}
			}
			if err := c.checkScopedBlock(sc.Body, nil); err != nil {
				return err
			}
		}
		return nil

	case *IfStmt:
		if err := c.checkNoGhostInExpr(s.Cond, "non-ghost `if` condition"); err != nil {
			return err
		}
		if err := c.checkCond(s.Cond, "`if` condition"); err != nil {
			return err
		}
		var bad []Diagnostic
		for _, body := range [][]Stmt{s.Then, s.Else} {
			if err := c.checkScopedBlock(body, nil); err != nil {
				bad = append(bad, err.Each()...)
			}
		}
		return joinDiags(bad)

	case *WhileStmt:
		if err := c.checkNoGhostInExpr(s.Cond, "non-ghost loop condition"); err != nil {
			return err
		}
		for _, inv := range s.Invariants {
			if err := c.checkContractExprPurity(inv.Expr, "loop invariant", nil); err != nil {
				return err
			}
		}
		for _, dec := range s.Decreases {
			if err := c.checkContractExprPurity(dec.Expr, "decreases", nil); err != nil {
				return err
			}
		}
		live := map[string]*varInfo{}
		for n, vi := range c.vars {
			if !vi.moved {
				live[n] = vi
			}
		}
		if err := c.checkCond(s.Cond, "loop condition"); err != nil {
			return err
		}
		prevSpec := c.inSpecExpr
		c.inSpecExpr = true
		for _, inv := range s.Invariants {
			if err := c.checkCond(inv.Expr, "loop invariant"); err != nil {
				c.inSpecExpr = prevSpec
				return err
			}
		}
		for _, dec := range s.Decreases {
			if _, err := c.checkExpr(dec.Expr); err != nil {
				c.inSpecExpr = prevSpec
				return err
			}
		}
		c.inSpecExpr = prevSpec
		c.loops++
		c.breakable++
		defer func() { c.loops--; c.breakable-- }()
		if err := c.checkScopedBlock(s.Body, nil); err != nil {
			return err
		}
		return c.checkLoopMoves(s, live)

	case *BreakStmt:
		if c.breakable == 0 {
			return c.typeErr(s.Span, "`break` is not inside a loop or switch")
		}
		return nil

	case *ContinueStmt:
		if c.loops == 0 {
			return c.typeErr(s.Span, "`continue` is not inside a loop")
		}
		return nil

	case *DeferStmt:
		if err := c.checkDeferStmtValid(s.Stmt); err != nil {
			return err
		}
		return c.checkStmt(s.Stmt)

	case *RegionStmt:
		return c.checkScopedBlock(s.Body, nil)

	case *GhostBlockStmt:
		if !c.inGhost {
			if err := c.checkGhostStays(s.Body, false); err != nil {
				return err
			}
		}
		prevGhost := c.inGhost
		c.inGhost = true
		err := c.checkScopedBlock(s.Body, nil)
		c.inGhost = prevGhost
		return err

	case *WithStmt:
		if err := c.checkNoGhostInExpr(s.Target, "non-ghost `with` target"); err != nil {
			return err
		}
		targetTy, err := c.checkExpr(s.Target)
		if err != nil {
			return err
		}
		isMutex := targetTy.Name == "Mutex"
		boundTy := targetTy
		if isMutex {
			boundTy = c.elemType(targetTy, s.Span)
		}
		root := ""
		if rid := rootIdent(s.Target); rid != nil {
			root = rid.Name
		}
		var rootVar *varInfo
		if root != "" {
			rootVar = c.vars[root]
		}
		if s.Assign && isMutex {
			d := diagAt(c.file, s.Span, "E200_TYPE_ERROR", "cannot assign to a part of a Mutex: what it holds changes only while it is locked")
			d.SuggestedEdit = "lock it first: `with mut v := m { ... }`"
			return d
		}
		if s.IsMut && !isMutex {
			switch s.Target.(type) {
			case *IdentExpr, *FieldExpr, *IndexExpr:
			default:
				return &Diagnostic{
					ErrorCode:     "E103_IMMUTABLE_MUT",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("`with mut %s` requires an addressable lvalue target (variable, field, or slice element)", s.Name),
					SuggestedEdit: "project a mutable variable, struct field, or slice element `items[i]`",
				}
			}
			if rootVar == nil || !rootVar.mutable {
				msg := fmt.Sprintf("cannot create mutable projection `with mut %s` from immutable binding %q", s.Name, root)
				if s.Assign {
					msg = fmt.Sprintf("cannot assign to a part of immutable binding %q", root)
				}
				return &Diagnostic{
					ErrorCode:     "E103_IMMUTABLE_MUT",
					File:          c.file,
					Span:          s.Span,
					Message:       msg,
					SuggestedEdit: fmt.Sprintf("declare %q with `var` or pass it as `mut`", root),
				}
			}
		}
		prevLockedMut := false
		prevLockedRead := false
		if rootVar != nil {
			prevLockedMut = rootVar.lockedMut
			prevLockedRead = rootVar.lockedRead
			if s.IsMut || isMutex {
				if rootVar.lockedMut || rootVar.lockedRead {
					msg := fmt.Sprintf("cannot project/lock %q while already locked by an outer `with` block", root)
					if s.Assign {
						msg = fmt.Sprintf("cannot assign to a part of %q while projected by an active `with` block", root)
					}
					return &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          s.Span,
						Message:       msg,
						SuggestedEdit: "finish the outer `with` block before re-acquiring",
					}
				}
				rootVar.lockedMut = true
			} else {
				if rootVar.lockedMut {
					return &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("cannot project %q while mutably projected by an outer `with mut` block", root),
						SuggestedEdit: "read through the active `with mut` projection instead",
					}
				}
				rootVar.lockedRead = true
			}
		}
		prevBinding, hadPrev := c.vars[s.Name]
		projDepth := len(c.blockDecls) + 1
		if rootVar != nil && rootVar.scopeDepth < projDepth {
			projDepth = rootVar.scopeDepth
		}
		wv := &varInfo{
			ty:            boundTy,
			mutable:       s.IsMut,
			isMutRefParam: s.IsMut && boundTy.Name == "Ref",
			scopedProj:    true,
			projRoot:      root,
			scopeDepth:    projDepth,
		}
		wv.capturesCap = !isMutex && targetTy.CapCapture
		if _, direct := s.Target.(*IdentExpr); direct && rootVar != nil {
			wv.capFixed = rootVar.capFixed
		}
		c.vars[s.Name] = wv
		withInit := map[string]Span{s.Name: s.Span}
		bodyErr := c.checkScopedBlock(s.Body, withInit)
		if hadPrev {
			c.vars[s.Name] = prevBinding
		} else {
			delete(c.vars, s.Name)
		}
		if rootVar != nil {
			rootVar.lockedMut = prevLockedMut
			rootVar.lockedRead = prevLockedRead
		}
		return bodyErr

	case *ExprStmt:
		if ce, ok := s.Expr.(*CallExpr); ok {
			if ce.Callee == "proof_assert" || ce.Callee == "unfold" || ce.Callee == "fold" {
				prevSpec := c.inSpecExpr
				c.inSpecExpr = true
				_, err := c.checkExpr(s.Expr)
				c.inSpecExpr = prevSpec
				return err
			}
			if callee, ok2 := c.funcs[ce.Callee]; ok2 && callee.Ghost {
				prevGhost := c.inGhost
				c.inGhost = true
				_, err := c.checkExpr(s.Expr)
				c.inGhost = prevGhost
				return err
			}
		}
		if err := c.checkNoGhostInExpr(s.Expr, "non-ghost statement"); err != nil {
			return err
		}
		c.wholeCall, _ = s.Expr.(*CallExpr)
		ty, err := c.checkExpr(s.Expr)
		if err != nil {
			return err
		}
		if err := c.checkErrorDropped(s, ty); err != nil {
			return err
		}
		return c.checkValueUsed(s)
	}
	return nil
}

// checkCaseOnce refuses a constant that an earlier case of the same switch has too.
func (c *Checker) checkCaseOnce(v Expr, seen map[string]Span) *Diagnostic {
	val, isConst, _ := evalConstExpr(v, nil, 0, false)
	if !isConst {
		return nil
	}
	var key string
	switch val.kind {
	case ckInt:
		key = val.num.String()
	case ckFloat:
		key = floatText(val.fval)
		if val.fval == math.Trunc(val.fval) {
			key = new(big.Float).SetFloat64(val.fval).Text('f', 0)
		}
	case ckStr:
		key = strconv.Quote(val.sval)
	case ckBool:
		key = strconv.FormatBool(val.bval)
	}
	if prev, dup := seen[key]; dup {
		return c.typeErr(v.ExprSpan(), "duplicate case %s (first at line %d), which can never run", key, prev.Line)
	}
	seen[key] = v.ExprSpan()
	return nil
}

// checkValueUsed refuses a statement that only computes a value. Which calls count is Go's list.
func (c *Checker) checkValueUsed(s *ExprStmt) *Diagnostic {
	switch e := s.Expr.(type) {
	case *TryExpr, *CoalesceExpr:
		return nil
	case *CallExpr:
		switch name := e.Callee; {
		case c.funcs[name] != nil || c.vars[name] != nil:
			return nil
		case isNumType(name), name == "len", name == "cap", name == "append", name == "new", name == sliceLit, strings.HasPrefix(name, "make_"):
		case name == "map_get", name == "map_has", name == "str_eq", name == "str_cmp", name == "str_concat", name == "str_slice",
			name == "str_byte", name == "bytes_to_str", name == "str_to_bytes": // operators and conversions in Go
		default:
			return nil
		}
	}
	return c.typeHint("use it, remove it, or write `_ = ...` to drop it on purpose", s.Span, "nothing uses this value")
}

// blockExits reports whether control can never reach the end of stmts.
func blockExits(stmts []Stmt) bool {
	for _, st := range stmts {
		switch s := st.(type) {
		case *ReturnStmt:
			return true
		case *ExprStmt:
			if ce, ok := s.Expr.(*CallExpr); ok && ce.Callee == "assert" && len(ce.Args) > 0 {
				if b, ok := ce.Args[0].Expr.(*BoolLitExpr); ok && !b.Val {
					return true
				}
			}
		case *IfStmt:
			if blockExits(s.Then) && blockExits(s.Else) {
				return true
			}
		case *WhileStmt:
			if b, ok := s.Cond.(*BoolLitExpr); ok && b.Val && !hasBreak(s.Body) {
				return true
			}
		case *RegionStmt:
			if blockExits(s.Body) {
				return true
			}
		case *WithStmt:
			if blockExits(s.Body) {
				return true
			}
		case *SwitchStmt:
			exits, hasDefault := true, false
			for _, sc := range s.Cases {
				hasDefault = hasDefault || sc.Default
				exits = exits && blockExits(sc.Body) && !hasBreak(sc.Body)
			}
			if exits && hasDefault {
				return true
			}
		case *MatchStmt:
			exits := len(s.Arms) > 0
			for _, arm := range s.Arms {
				exits = exits && blockExits(arm.Body)
			}
			if exits {
				return true
			}
		}
	}
	return false
}

// hasBreak reports a `break` that leaves the loop or switch directly around stmts.
func hasBreak(stmts []Stmt) bool {
	for _, st := range stmts {
		found := false
		switch s := st.(type) {
		case *BreakStmt:
			return true
		case *IfStmt:
			found = hasBreak(s.Then) || hasBreak(s.Else)
		case *RegionStmt:
			found = hasBreak(s.Body)
		case *WithStmt:
			found = hasBreak(s.Body)
		case *MatchStmt:
			for _, arm := range s.Arms {
				found = found || hasBreak(arm.Body)
			}
		}
		if found {
			return true
		}
	}
	return false
}

// leavesLoop reports whether stmts always end the loop around them before its next pass.
// breaks says that a `break` here belongs to that loop and not to a switch.
func leavesLoop(stmts []Stmt, breaks bool) bool {
	again := false
	visitStmts(stmts, func(e Expr) {}, func(st Stmt) {
		if _, ok := st.(*ContinueStmt); ok {
			again = true
		}
	})
	if again {
		return false
	}
	for i, st := range stmts {
		if _, ok := st.(*BreakStmt); ok && breaks || blockExits(stmts[i:i+1]) {
			return true
		}
		if s, ok := st.(*IfStmt); ok && leavesLoop(s.Then, breaks) && leavesLoop(s.Else, breaks) {
			return true
		}
	}
	return false
}

// checkLoopMoves refuses a `move` of an outer variable that a second pass of the loop would repeat.
func (c *Checker) checkLoopMoves(loop *WhileStmt, live map[string]*varInfo) *Diagnostic {
	var found *Diagnostic
	moves1 := func(x Expr) {
		ce, ok := x.(*CallExpr)
		if !ok {
			return
		}
		fn := c.funcs[ce.Callee]
		for i, a := range ce.Args {
			id, isVar := a.Expr.(*IdentExpr)
			sinks := a.Mode == ModeSink || fn != nil && i < len(fn.Params) && fn.Params[i].Mode == ModeSink
			if isVar && sinks && found == nil && live[id.Name] != nil && live[id.Name].moved {
				found = &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: a.Span,
					Message:       fmt.Sprintf("%q is moved in a loop, so the next pass would use it after the move", id.Name),
					SuggestedEdit: "declare the variable inside the loop, leave the loop after the move, or drop `move`"}
			}
		}
	}
	moves := func(e Expr) { visitExpr(e, moves1, nil) }
	var scan func(stmts []Stmt, breaks bool)
	scan = func(stmts []Stmt, breaks bool) {
		for i, st := range stmts {
			if leavesLoop(stmts[i:], breaks) {
				return
			}
			switch s := st.(type) {
			case *IfStmt:
				moves(s.Cond)
				scan(s.Then, breaks)
				scan(s.Else, breaks)
			case *SwitchStmt:
				moves(s.Expr)
				for _, sc := range s.Cases {
					scan(sc.Body, false)
				}
			case *MatchStmt:
				moves(s.Expr)
				for _, arm := range s.Arms {
					scan(arm.Body, breaks)
				}
			case *RegionStmt:
				scan(s.Body, breaks)
			case *WithStmt:
				scan(s.Body, breaks)
			case *WhileStmt:
				moves(s.Cond)
				scan(s.Body, false)
			default:
				visitStmts([]Stmt{st}, moves1, nil)
			}
		}
	}
	if !c.lenient {
		moves(loop.Cond)
		scan(loop.Body, true)
	}
	return found
}

// checkExits refuses a function with a result whose body can end without returning one.
func (c *Checker) checkExits(fn *FnDecl, sp Span) *Diagnostic {
	if isVoid(fn.RetType) && len(fn.RetTypes) == 0 || blockExits(fn.Body) {
		return nil
	}
	d := c.typeErr(sp, "missing return: %s can reach its end without returning a value", fn.Name)
	if d != nil {
		d.SuggestedEdit = "add a `return` on every path, or end an impossible path with `assert(false)`"
	}
	return d
}

// checkReturnCount checks that a return gives as many values as the function declares.
// It runs after the value is checked, so a method call already names its function.
func (c *Checker) checkReturnCount(s *ReturnStmt) *Diagnostic {
	want := len(c.cur.RetTypes)
	if want == 0 && !isVoid(c.cur.RetType) {
		want = 1
	}
	got := len(s.Values)
	if got == 0 && s.Value != nil {
		got = 1
		if ce, ok := s.Value.(*CallExpr); ok && want > 1 {
			var rets []TypeRef
			if callee := c.funcs[ce.Callee]; callee != nil {
				rets = callee.RetTypes
			} else if im := c.ifaceMethod(ce); im != nil {
				rets = im.RetTypes
			}
			if in := resultsOf(c.structs, c.exprTypes[s.Value]); in != nil {
				rets = in
				c.unit.packedCalls[s.Value] = len(in)
			}
			if len(rets) == want {
				for i, rt := range rets {
					if err := c.checkStore(nil, rt, c.cur.RetTypes[i], s.Span, "return statement"); err != nil {
						return err
					}
				}
				return nil
			}
		} else if want == 0 && ok && isVoid(c.exprTypes[s.Value]) {
			return nil
		}
	}
	if got == want {
		return nil
	}
	return c.typeErr(s.Span, "%s returns %d value(s), got %d", c.cur.Name, want, got)
}
