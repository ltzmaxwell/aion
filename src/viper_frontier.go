package main

import (
	"bytes"
	"fmt"
	"strings"
)

// Phase 12: Language Frontier Closure for Tier-2 Viper Verification:
//  - 12A: Recursive `Ref[T]` separation-logic predicates + auto/explicit unfold/fold
//  - 12B: Interface behavioral subtyping (Liskov refinement verification methods)
//  - 12C: Higher-order function & closure literal contract verification

type viperClosureCheck struct {
	name     string
	span     Span
	fnFile   string
	lit      *FnLitExpr
	targetFn *FnDecl
	paramTy  TypeRef
	bare     bool // closure without a contract of its own
}

func fnDeclAsType(fn *FnDecl) TypeRef {
	t := TypeRef{Name: "Func"}
	for _, p := range fn.Params {
		t.FnParams = append(t.FnParams, p.Type)
		t.FnParamNames = append(t.FnParamNames, p.Name)
	}
	for _, ct := range fn.Contracts {
		for _, kind := range []string{"requires", "ensures"} {
			if ct.Kind == kind || ct.Kind == "preserves" {
				t.FnContracts = append(t.FnContracts, Contract{Kind: kind, Expr: ct.Expr, Span: ct.Span})
			}
		}
	}
	if fn.RetType.Name != "" {
		rt := fn.RetType
		t.FnRet = &rt
	}
	return t
}

func fnLitAsType(fl *FnLitExpr) TypeRef {
	t := TypeRef{Name: "Func", Scoped: fl.Scoped, FnContracts: fl.Contracts}
	for _, p := range fl.Params {
		t.FnParams = append(t.FnParams, p.Type)
		t.FnParamNames = append(t.FnParamNames, p.Name)
	}
	if fl.RetType.Name != "" {
		rt := fl.RetType
		t.FnRet = &rt
	}
	return t
}

// closureWritesRef reports whether a closure body may write through some Ref.
func closureWritesRef(fl *FnLitExpr) bool {
	refs := map[string]bool{}
	for _, c := range fl.Captures {
		refs[c.Name] = refs[c.Name] || c.Ty.Name == "Ref"
	}
	for _, p := range fl.Params {
		refs[p.Name] = p.Type.Name == "Ref"
	}
	writes := false
	astWalk{intoClosures: true, stmt: func(st Stmt) {
		switch s := st.(type) {
		case *FieldAssignStmt:
			writes = true
		case *WithStmt:
			writes = writes || s.IsMut
		}
	}, expr: func(e Expr) {
		if ce, ok := e.(*CallExpr); ok {
			if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 && refs[ce.Callee[:dot]] {
				writes = true
			}
			for _, a := range ce.Args {
				if id, isID := a.Expr.(*IdentExpr); isID && refs[id.Name] && (a.Mode == ModeMut || a.Mode == ModeSink) {
					writes = true
				}
			}
		}
	}}.stmts(fl.Body)
	return writes
}

// closureCaptureParams turns captured variables into parameters with unknown values: the body must
// hold for whatever they are when the closure runs.
func closureCaptureParams(fl *FnLitExpr) []Param {
	var out []Param
	own := map[string]bool{}
	for _, p := range fl.Params {
		own[p.Name] = true
	}
	writesRef := closureWritesRef(fl)
	for _, c := range fl.Captures {
		if own[c.Name] {
			continue
		}
		p := Param{Name: c.Name, Type: c.Ty, Span: fl.Span}
		if c.ByRef || (c.Ty.Name == "Ref" && writesRef) {
			p.Mode = ModeMut
		}
		out = append(out, p)
	}
	return out
}

// bodyReassigns reports whether stmts give the variable a new value (not just change a field of the
// object it names).
func bodyReassigns(stmts []Stmt, name string) bool {
	hit := false
	astWalk{intoClosures: true, stmt: func(st Stmt) {
		switch s := st.(type) {
		case *AssignStmt:
			hit = hit || s.Name == name
		case *MultiAssignStmt:
			for _, nm := range s.Names {
				hit = hit || nm == name
			}
		}
	}}.stmts(stmts)
	return hit
}

// closureNonNilCaptures lists captured Refs whose fields the body uses. They are checked when the
// closure is made, and cannot change after that.
func closureNonNilCaptures(fl *FnLitExpr) []string {
	var out []string
	for _, c := range fl.Captures {
		if c.Ty.Name == "Ref" && !bodyReassigns(fl.Body, c.Name) && stmtsAccessRefField(fl.Body, c.Name) {
			out = append(out, c.Name)
		}
	}
	return out
}

// recordClosureBody queues a closure literal's body for its own check.
func (g *vipergen) recordClosureBody(buf *bytes.Buffer, ind string, fl *FnLitExpr) {
	g.assertCaptures(buf, ind, fl)
	for _, nm := range closureNonNilCaptures(fl) {
		if entry, ok := g.lookupVarEntry(nm); ok && buf != nil && g.opts.CheckOverflow {
			g.markVprLine(buf, "fn", fl.Span, "nil_ref", "", fl)
			fmt.Fprintf(buf, "%sassert %s != null // nil_ref: captured by a closure that reads its fields\n", ind, entry.vName)
		}
	}
	if closureWritesRef(fl) {
		seen := map[string]int{}
		for _, c := range fl.Captures {
			if c.Ty.Name == "Ref" {
				seen[c.Ty.DType]++
			}
		}
		for _, p := range fl.Params {
			if p.Type.Name == "Ref" && seen[p.Type.DType] > 0 {
				seen[p.Type.DType]++
			}
		}
		for _, n := range seen {
			if n > 1 {
				g.refuse(fl.Span, "closure that writes through one of several Refs of the same type")
				return
			}
		}
	}
	fnFile := g.curFnFile
	if fnFile == "" {
		fnFile = g.rootFile
	}
	g.closureChecks = append(g.closureChecks, viperClosureCheck{
		name:   fmt.Sprintf("__closure_lit_%s_%d", viperSanitizeRaw(g.curFnName()), len(g.closureChecks)+1),
		span:   fl.Span,
		fnFile: fnFile,
		lit:    fl,
		bare:   len(fl.Contracts) == 0,
	})
}

// stmtsAccessRefField reports whether stmts directly read or assign a field of refVar.
func stmtsAccessRefField(stmts []Stmt, refVar string) bool {
	found := false
	var walkExpr func(Expr)
	var walkStmts func([]Stmt)
	walkExpr = func(e Expr) {
		if e == nil || found {
			return
		}
		switch x := e.(type) {
		case *FieldExpr:
			if id, ok := x.X.(*IdentExpr); ok && id.Name == refVar {
				found = true
				return
			}
			walkExpr(x.X)
		case *UnaryExpr:
			walkExpr(x.X)
		case *BinaryExpr:
			walkExpr(x.Left)
			walkExpr(x.Right)
		case *IndexExpr:
			walkExpr(x.BaseExpr)
			walkExpr(x.Index)
		case *StructLitExpr:
			for _, f := range x.Fields {
				walkExpr(f.Value)
			}
		case *CallExpr:
			for _, a := range x.Args {
				walkExpr(a.Expr)
			}
		}
	}
	walkStmts = func(ss []Stmt) {
		for _, st := range ss {
			if found {
				return
			}
			switch s := st.(type) {
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *FieldAssignStmt:
				if s.Base == refVar {
					found = true
					return
				}
				walkExpr(s.Value)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				walkExpr(s.Value)
			case *ReturnStmt:
				walkExpr(s.Value)
				for _, v := range s.Values {
					walkExpr(v)
				}
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *WhileStmt:
				walkExpr(s.Cond)
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *WithStmt:
				walkExpr(s.Target)
				walkStmts(s.Body)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					walkStmts(sc.Body)
				}
			case *ExprStmt:
				walkExpr(s.Expr)
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			}
		}
	}
	walkStmts(stmts)
	return found
}

// stmtsCallUnfoldOn reports whether stmts explicitly invoke `unfold(refVar)` or `fold(refVar)`.
func stmtsCallUnfoldOn(stmts []Stmt, refVar string) bool {
	found := false
	walkCalls(stmts, func(ce *CallExpr) {
		if (ce.Callee == "unfold" || ce.Callee == "fold") && len(ce.Args) == 1 {
			if id, ok := ce.Args[0].Expr.(*IdentExpr); ok && id.Name == refVar {
				found = true
			}
		}
	})
	return found
}

// stmtsPassRefToCall reports whether refVar is passed as a whole value to a user function call
// (in which case auto-unfolding it would strip the RefInv predicate needed by the callee).
func (g *vipergen) stmtsPassRefToCall(stmts []Stmt, refVar string) bool {
	found := false
	walkCalls(stmts, func(ce *CallExpr) {
		if ce.Callee == "is_nil" || ce.Callee == "unfold" || ce.Callee == "fold" || ce.Callee == "proof_assert" || ce.Callee == "old" {
			return
		}
		if _, isUserFn := g.funcs[ce.Callee]; !isUserFn {
			return
		}
		for _, a := range ce.Args {
			if id, ok := a.Expr.(*IdentExpr); ok && id.Name == refVar {
				found = true
			}
		}
	})
	return found
}

// isNilCheckOnRef detects `is_nil(r)`, `r == nil`, `!is_nil(r)`, `r != nil` for a Ref[T] param r.
// Returns (refVarName, structName, isEqNil, ok).
func (g *vipergen) isNilCheckOnRef(cond Expr) (string, string, bool, bool) {
	switch c := cond.(type) {
	case *CallExpr:
		if c.Callee == "is_nil" && len(c.Args) == 1 {
			if id, ok := c.Args[0].Expr.(*IdentExpr); ok {
				if rt, isRef := g.refVars[id.Name]; isRef {
					return id.Name, rt, true, true
				}
			}
		}
	case *UnaryExpr:
		if c.Op == "!" {
			if rn, rt, eqNil, ok := g.isNilCheckOnRef(c.X); ok {
				return rn, rt, !eqNil, true
			}
		}
	case *BinaryExpr:
		if c.Op == "==" || c.Op == "!=" {
			if id, ok := c.Left.(*IdentExpr); ok {
				if _, isNil := c.Right.(*NilLitExpr); isNil {
					if rt, isRef := g.refVars[id.Name]; isRef {
						return id.Name, rt, c.Op == "==", true
					}
				}
			}
			if id, ok := c.Right.(*IdentExpr); ok {
				if _, isNil := c.Left.(*NilLitExpr); isNil {
					if rt, isRef := g.refVars[id.Name]; isRef {
						return id.Name, rt, c.Op == "==", true
					}
				}
			}
		}
	}
	return "", "", false, false
}

// structImplementsIface reports whether concrete struct sn implements every method of id.
func (g *vipergen) structImplementsIface(sn string, id *InterfaceDecl) bool {
	for _, m := range id.Methods {
		mfn := g.funcs[sn+"."+m.Name]
		if mfn == nil {
			mfn = g.funcs["Ref_"+sn+"."+m.Name]
		}
		if mfn == nil || len(mfn.Params)-1 != len(m.Params) || ghostParam(mfn) != nil {
			return false
		}
	}
	return true
}

// ifaceReadsStruct reports whether a method that id asks for has the struct sn as its receiver, not a
// Ref to it: called through id, such a method stops when the Ref is nil.
func (g *vipergen) ifaceReadsStruct(sn string, id *InterfaceDecl) bool {
	for _, m := range id.Methods {
		mfn := g.funcs["Ref_"+sn+"."+m.Name]
		if mfn == nil {
			mfn = g.funcs[sn+"."+m.Name]
		}
		if mfn == nil || mfn.Params[0].Type.Name != "Ref" {
			return true
		}
	}
	return false
}

// emitIfaceRefinementChecks emits Liskov behavioral-subtyping verification methods
// `__iface_refines_<I>_<S>_<m>` for every concrete struct S implementing a contracted interface I.
// Calling concrete `fn_<S>_<m>` under `I.m.requires` and asserting `I.m.ensures` automatically proves
// BOTH contravariant preconditions (I.req ==> S.req) AND covariant postconditions (S.ens ==> I.ens)!
func (g *vipergen) emitIfaceRefinementChecks(buf *bytes.Buffer, f *File) {
	if len(f.Interfaces) == 0 || len(f.Structs) == 0 {
		return
	}
	for _, id := range f.Interfaces {
		if len(g.opts.OnlyFns) > 0 && !g.keepIfaces[id.Name] {
			continue
		}
		for _, sd := range f.Structs {
			if len(sd.TypeParams) > 0 {
				continue
			}
			// Skip only when both interface and struct originate from the exact same imported package
			// (which already verified their mutual refinement when producing its cert).
			if id.Imported && sd.Imported && id.Pkg != "" && id.Pkg == sd.Pkg {
				continue
			}
			if !g.structImplementsIface(sd.Name, id) {
				continue
			}
			for _, m := range id.Methods {
				mfn := g.funcs[sd.Name+"."+m.Name]
				if mfn == nil {
					mfn = g.funcs["Ref_"+sd.Name+"."+m.Name]
				}
				if mfn == nil || (len(m.Contracts) == 0 && !hasRequires(mfn.Contracts) && g.sameResourceSignature(m, mfn)) {
					continue
				}
				if !g.keepFns[mfn.Name] && !g.keepImportedFns[mfn.Name] {
					continue
				}
				g.emitOneIfaceRefinement(buf, id, sd, m, mfn)
			}
		}
	}
}

func hasRequires(cts []Contract) bool {
	for _, ct := range cts {
		if ct.Kind == "requires" || ct.Kind == "preserves" {
			return true
		}
	}
	return false
}

// sameResourceSignature reports whether an implementation declares the same Mutex/Chan promises as
// the interface method, for parameters and results.
func (g *vipergen) sameResourceSignature(m IfaceMethod, mfn *FnDecl) bool {
	for i, p := range m.Params {
		if i+1 < len(mfn.Params) && g.resourceShape(p.Type) != g.resourceShape(mfn.Params[i+1].Type) {
			return false
		}
	}
	for i, rt := range m.RetTypes {
		if i >= len(mfn.RetTypes) || g.resourceShape(rt) != g.resourceShape(mfn.RetTypes[i]) {
			return false
		}
	}
	return g.resourceShape(m.RetType) == g.resourceShape(mfn.RetType)
}

func (g *vipergen) emitOneIfaceRefinement(buf *bytes.Buffer, id *InterfaceDecl, sd *StructDecl, m IfaceMethod, mfn *FnDecl) {
	vName := fmt.Sprintf("__iface_refines_%s_%s_%s", viperSanitizeRaw(id.Name), viperSanitizeRaw(sd.Name), viperSanitizeRaw(m.Name))
	g.vprFnToAion[vName] = mfn.Name
	g.curFn = mfn
	g.curFnFile = mfn.File
	if g.curFnFile == "" {
		g.curFnFile = g.rootFile
	}
	g.scopes = []map[string]viperVarEntry{{}}
	g.usedVNames = map[string]bool{}
	g.varTypes = map[string]TypeRef{}
	g.refVars = map[string]string{}
	g.mutParamIn = map[string]string{}
	g.mutParamOut = map[string]string{}
	g.quantSubst = map[string]string{}
	g.quantTypes = map[string]TypeRef{}

	recvParam := mfn.Params[0]
	recvVTy := g.viperType(recvParam.Type)
	if recvVTy == "" {
		recvVTy = "Int"
	}
	ps := []string{fmt.Sprintf("_self: %s", recvVTy)}
	callArgs := []string{"_self"}
	var reqClauses []string
	if recvParam.Type.Name == "Ref" {
		reqClauses = append(reqClauses, g.refParamPermClauses(recvParam, "_self")...)
	} else {
		reqClauses = append(reqClauses, g.valueTypeBoundsClauses(recvParam.Type, "_self")...)
	}
	for i, mp := range m.Params {
		pn := fmt.Sprintf("_p%d", i)
		pt := mp.Type
		if i+1 < len(mfn.Params) && mfn.Params[i+1].Type.Name != "" {
			pt = mfn.Params[i+1].Type
		}
		vt := g.viperType(pt)
		if vt == "" {
			vt = "Int"
		}
		ps = append(ps, fmt.Sprintf("%s: %s", pn, vt))
		callArgs = append(callArgs, pn)
		g.varTypes[mp.Name] = pt
		g.quantSubst[mp.Name] = pn
		g.quantTypes[mp.Name] = pt
		reqClauses = append(reqClauses, g.valueTypeBoundsClauses(pt, pn)...)
	}

	var rs []string
	var retNames []string
	if len(mfn.RetTypes) > 1 {
		for i, rt := range mfn.RetTypes {
			vt := g.viperType(rt)
			if vt == "" {
				vt = "Int"
			}
			rn := fmt.Sprintf("res%d", i)
			rs = append(rs, fmt.Sprintf("%s: %s", rn, vt))
			retNames = append(retNames, rn)
			g.quantSubst[fmt.Sprintf("r%d", i)] = rn
			g.quantTypes[fmt.Sprintf("r%d", i)] = rt
		}
	} else if vt := g.viperType(mfn.RetType); vt != "" {
		rs = append(rs, fmt.Sprintf("res0: %s", vt))
		retNames = append(retNames, "res0")
		g.quantSubst["result"] = "res0"
		g.quantTypes["result"] = mfn.RetType
	}
	mutOutIdx := 0
	for _, fp := range mfn.Params {
		if g.isMutValueParam(fp) {
			vt := g.viperType(fp.Type)
			if vt == "" {
				vt = "Int"
			}
			mn := fmt.Sprintf("_mout_%d", mutOutIdx)
			mutOutIdx++
			rs = append(rs, fmt.Sprintf("%s: %s", mn, vt))
			retNames = append(retNames, mn)
		}
	}

	g.markVprLine(buf, "fn", mfn.Span, "fn", "", mfn)
	if len(rs) > 0 {
		fmt.Fprintf(buf, "method %s(%s) returns (%s)\n", vName, strings.Join(ps, ", "), strings.Join(rs, ", "))
	} else {
		fmt.Fprintf(buf, "method %s(%s)\n", vName, strings.Join(ps, ", "))
	}
	for _, rc := range reqClauses {
		fmt.Fprintf(buf, "  requires %s\n", rc)
	}
	for _, ct := range m.Contracts {
		if ct.Kind == "requires" || ct.Kind == "preserves" {
			g.inSpec = true
			g.inEnsures = false
			ce := g.specExpr(ct.Expr)
			g.inSpec = false
			g.markVprLine(buf, "fn", ct.Span, "requires", "", ct.Expr)
			fmt.Fprintf(buf, "  requires %s\n", ce)
		}
	}
	for _, ct := range m.Contracts {
		if ct.Kind == "ensures" || ct.Kind == "preserves" {
			g.inSpec = true
			g.inEnsures = true
			ce := g.specExpr(ct.Expr)
			g.inSpec = false
			g.inEnsures = false
			g.markVprLine(buf, "fn", ct.Span, "ensures", "", ct.Expr)
			fmt.Fprintf(buf, "  ensures %s\n", ce)
		}
	}
	buf.WriteString("{\n")
	g.markVprLine(buf, "fn", mfn.Span, "callee_pre", "", mfn)
	if !g.sameResourceSignature(m, mfn) {
		fmt.Fprintf(buf, "  assert false // the interface and %s declare different Mutex/Chan promises\n", mfn.Name)
	}
	if len(retNames) > 0 {
		fmt.Fprintf(buf, "  %s := %s(%s)\n", strings.Join(retNames, ", "), viperFnIdent(mfn.Name), strings.Join(callArgs, ", "))
	} else {
		fmt.Fprintf(buf, "  %s(%s)\n", viperFnIdent(mfn.Name), strings.Join(callArgs, ", "))
	}
	buf.WriteString("}\n\n")
	g.quantSubst = nil
	g.quantTypes = nil
	g.curFn = nil
}

// recordClosureArgChecks registers Viper contract-refinement proof obligations whenever a closure
// literal (`FnLitExpr`) or named function is passed to a parameter whose Func type declares `FnContracts`.
// Fails closed by emitting `assert false` if an unverified Func value (e.g. from a struct field or
// uncontracted local variable) is coerced into a contracted Func parameter.
func (g *vipergen) recordClosureArgChecks(buf *bytes.Buffer, ind string, callee *FnDecl, ex *CallExpr) {
	if callee == nil {
		return
	}
	for i, a := range ex.Args {
		if i >= len(callee.Params) {
			break
		}
		pt := callee.Params[i].Type
		if pt.Name != "Func" || len(pt.FnContracts) == 0 {
			continue
		}
		g.checkFuncFlow(buf, ind, a.Span, a.Expr, pt, callee.Name)
	}
}

// checkFuncFlow requires a closure or function stored under a contracted Func type to keep that
// contract; a value whose contract is not known to match is rejected.
func (g *vipergen) checkFuncFlow(buf *bytes.Buffer, ind string, sp Span, src Expr, pt TypeRef, label string) {
	fnFile := g.curFnFile
	if fnFile == "" {
		fnFile = g.rootFile
	}
	if fl, ok := src.(*FnLitExpr); ok {
		g.closureCovered[fl] = true
		g.closureChecks = append(g.closureChecks, viperClosureCheck{
			name:    fmt.Sprintf("__closure_refines_%s_%d", viperSanitizeRaw(label), len(g.closureChecks)+1),
			span:    fl.Span,
			fnFile:  fnFile,
			lit:     fl,
			paramTy: pt,
		})
		return
	}
	if id, ok := src.(*IdentExpr); ok {
		if fl, okLit := g.fnLitBindings[id.Name]; okLit {
			g.closureChecks = append(g.closureChecks, viperClosureCheck{
				name:    fmt.Sprintf("__closure_refines_%s_%d", viperSanitizeRaw(label), len(g.closureChecks)+1),
				span:    sp,
				fnFile:  fnFile,
				lit:     fl,
				paramTy: pt,
			})
			return
		}
		if targetFn, okFn := g.funcs[id.Name]; okFn {
			g.closureChecks = append(g.closureChecks, viperClosureCheck{
				name:     fmt.Sprintf("__closure_refines_%s_%d", viperSanitizeRaw(label), len(g.closureChecks)+1),
				span:     sp,
				fnFile:   fnFile,
				targetFn: targetFn,
				paramTy:  pt,
			})
			return
		}
		if entry, okE := g.lookupVarEntry(id.Name); okE && entry.ty.Name == "Func" && len(entry.ty.FnContracts) == len(pt.FnContracts) && len(pt.FnContracts) > 0 {
			sameContracts := len(entry.ty.FnParamNames) == len(pt.FnParamNames)
			if sameContracts {
				for pi := range pt.FnParamNames {
					if entry.ty.FnParamNames[pi] != pt.FnParamNames[pi] {
						sameContracts = false
						break
					}
				}
			}
			if sameContracts {
				savedSub := g.quantSubst
				savedInSpec := g.inSpec
				sub := map[string]string{"result": "result"}
				for _, pn := range pt.FnParamNames {
					if pn != "" {
						sub[pn] = pn
					}
				}
				g.quantSubst = sub
				g.inSpec = true
				for ci := range pt.FnContracts {
					if entry.ty.FnContracts[ci].Kind != pt.FnContracts[ci].Kind ||
						g.specExpr(entry.ty.FnContracts[ci].Expr) != g.specExpr(pt.FnContracts[ci].Expr) {
						sameContracts = false
						break
					}
				}
				g.quantSubst = savedSub
				g.inSpec = savedInSpec
			}
			if sameContracts {
				return
			}
		}
	}
	if buf != nil {
		g.markVprLine(buf, "fn", sp, "requires", "", src)
		fmt.Fprintf(buf, "%sassert false // unverified coercion to contracted Func of %s\n", ind, label)
	}
}

// viperSkipsMain reports whether a contract-free main can be left out: it must not build, change or
// hand over a value whose declared invariant or promise other functions rely on. What its calls ask
// for is listed as pending by the built-in prover, so a main left out never counts as proven.
func viperSkipsMain(f *File, fn *FnDecl) bool {
	if fn.Name != "main" || len(fn.Contracts) > 0 {
		return false
	}
	structs, enums := map[string]*StructDecl{}, map[string]*EnumDecl{}
	guarded := map[string]bool{} // fields of structs with an invariant
	for _, sd := range f.Structs {
		structs[sd.Name] = sd
		for _, fld := range sd.Fields {
			guarded[fld.Name] = guarded[fld.Name] || len(sd.Invariants) > 0
		}
	}
	for _, ed := range f.Enums {
		enums[ed.Name] = ed
	}
	// reaches: t holds a promise; with throughStructs also one declared on a struct inside t.
	var reaches func(t TypeRef, throughStructs bool, seen map[string]bool) bool
	reaches = func(t TypeRef, throughStructs bool, seen map[string]bool) bool {
		if t.ResourceInv != nil || len(t.FnContracts) > 0 {
			return true
		}
		for _, in := range t.Inner {
			if in != nil && reaches(*in, throughStructs, seen) {
				return true
			}
		}
		for _, ta := range t.TypeArgs {
			if reaches(ta, throughStructs, seen) {
				return true
			}
		}
		for _, name := range []string{t.Name, t.DType} {
			if !throughStructs || name == "" || seen[name] {
				continue
			}
			seen[name] = true
			if sd := structs[name]; sd != nil {
				if len(sd.Invariants) > 0 {
					return true
				}
				for _, fld := range sd.Fields {
					if reaches(fld.Type, true, seen) {
						return true
					}
				}
			}
			if ed := enums[name]; ed != nil {
				for _, v := range ed.Variants {
					if v.HasType && reaches(v.Type, true, seen) {
						return true
					}
				}
			}
		}
		return false
	}
	builds := func(t *TypeRef) bool { return t != nil && reaches(*t, true, map[string]bool{}) }
	writes := func(place string) bool {
		for _, part := range strings.Split(place, ".")[1:] {
			if guarded[part] {
				return true
			}
		}
		return false
	}
	byName := map[string]*FnDecl{}
	for _, fd := range f.Funcs {
		byName[fd.Name] = fd
	}
	unchecked := map[string]bool{} // interface methods that ask for something no code checks
	for _, id := range f.Interfaces {
		for _, m := range id.Methods {
			if asksUncheckedByCode(&FnDecl{Params: m.Params, Contracts: m.Contracts}, byName) {
				unchecked[m.Name] = true
			}
		}
	}
	skip := true
	astWalk{intoClosures: true, stmt: func(st Stmt) {
		switch s := st.(type) {
		case *VarDeclStmt:
			skip = skip && !builds(s.Type)
		case *FieldAssignStmt:
			skip = skip && !guarded[s.Field] && !writes(s.Base)
		case *IndexAssignStmt:
			skip = skip && !writes(s.Base)
		}
	}, expr: func(e Expr) {
		skip = skip && !reaches(f.ExprTypes[e], false, nil)
		switch ex := e.(type) {
		case *StructLitExpr:
			skip = skip && !builds(&TypeRef{Name: ex.TypeName})
		case *CallExpr:
			skip = skip && !builds(ex.MakeType)
			for _, a := range ex.Args {
				if fe, ok := a.Expr.(*FieldExpr); ok && a.Mode == ModeMut {
					skip = skip && !guarded[fe.Field]
				}
			}
			callee := f.ResolvedCalls[ex]
			if callee == nil {
				skip = skip && !unchecked[ex.Callee[strings.LastIndexByte(ex.Callee, '.')+1:]]
			} else {
				for _, p := range callee.Params {
					skip = skip && !reaches(p.Type, false, nil)
				}
			}
		}
	}}.stmts(fn.Body)
	return skip
}

// asksUncheckedByCode reports whether fn asks its callers for something the built program never
// checks: a clause only a prover can read, or a `preserves`.
func asksUncheckedByCode(fn *FnDecl, funcs map[string]*FnDecl) bool {
	ghosts := collectFnGhostVars(fn)
	for _, ct := range fn.Contracts {
		if ct.Kind == "preserves" || (ct.Kind == "requires" && (isSpecOnlyExpr(ct.Expr) || exprHasGhostRef(ct.Expr, funcs, ghosts))) {
			return true
		}
	}
	return false
}

// emitContractedClosureCallStub emits a contract-bearing Viper stub for an indirect call `cb(args...)`
// where `cb`'s Func type carries `requires`/`ensures` contracts (`FnContracts`).
func (g *vipergen) emitContractedClosureCallStub(buf *bytes.Buffer, ind string, entry viperVarEntry, ex *CallExpr) (string, TypeRef) {
	evalArgs := []string{entry.vName}
	params := []viperTypedParam{{name: "_fn", vtype: "AionFunc"}}
	var sigParts []string
	avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
	for i, av := range avs {
		pt := atys[i]
		if i < len(entry.ty.FnParams) && entry.ty.FnParams[i].Name != "" {
			pt = entry.ty.FnParams[i]
			av = g.flowInto(buf, ind, ex.Span, ex.Args[i].Expr, av, atys[i], pt)
		}
		evalArgs = append(evalArgs, av)
		vt := g.viperType(pt)
		if vt == "" {
			vt = "Int"
		}
		params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
		sigParts = append(sigParts, viperTypeTag(vt))
	}
	retTy := TypeRef{Name: "i64"}
	if entry.ty.FnRet != nil {
		retTy = *entry.ty.FnRet
	}
	retVTy := g.viperType(retTy)
	sname := fmt.Sprintf("__aion_call_cfn_%s_%s_%d", viperSanitizeRaw(g.curFnName()), viperSanitizeRaw(entry.aionName), len(g.stubs)+1)
	var stubReqs []string
	var stubRets []viperTypedParam
	var enss []string
	if retVTy != "" {
		stubRets = []viperTypedParam{{name: "_res", vtype: retVTy}}
		if wp := viperIntWidthPred(retTy.Name); wp != "" {
			enss = append(enss, fmt.Sprintf("%s(_res)", wp))
		}
	}
	savedSubst := g.quantSubst
	savedTypes := g.quantTypes
	g.quantSubst = map[string]string{}
	g.quantTypes = map[string]TypeRef{}
	for i, pt := range entry.ty.FnParams {
		pn := fmt.Sprintf("arg%d", i)
		if i < len(entry.ty.FnParamNames) && entry.ty.FnParamNames[i] != "" {
			pn = entry.ty.FnParamNames[i]
		}
		g.quantSubst[pn] = fmt.Sprintf("_a%d", i)
		g.quantTypes[pn] = pt
	}
	if retVTy != "" {
		g.quantSubst["result"] = "_res"
		g.quantTypes["result"] = retTy
	}
	prevSpec, prevEns := g.inSpec, g.inEnsures
	g.inSpec = true
	for _, ct := range entry.ty.FnContracts {
		if ct.Kind == "requires" {
			g.inEnsures = false
			stubReqs = append(stubReqs, g.calleeClause(ct.Expr, true))
		} else if ct.Kind == "ensures" {
			g.inEnsures = true
			enss = append(enss, g.calleeClause(ct.Expr, false))
		}
	}
	g.inSpec, g.inEnsures = prevSpec, prevEns
	g.quantSubst, g.quantTypes = savedSubst, savedTypes

	g.ensureStub(viperStubDecl{
		name:     sname,
		params:   params,
		returns:  stubRets,
		requires: stubReqs,
		ensures:  enss,
	})
	if retVTy == "" {
		fmt.Fprintf(buf, "%s%s(%s)\n", ind, sname, strings.Join(evalArgs, ", "))
		return "", TypeRef{Name: "void"}
	}
	tmp := g.freshTmp("fn")
	fmt.Fprintf(buf, "%svar %s: %s\n", ind, tmp, retVTy)
	fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, sname, strings.Join(evalArgs, ", "))
	return tmp, retTy
}

// emitClosureContractChecks emits standalone Viper verification methods for every closure literal
// with contracts or closure/function passed to a contracted Func parameter.
func (g *vipergen) emitClosureContractChecks(buf *bytes.Buffer) {
	if len(g.closureChecks) == 0 {
		return
	}
	// emitFn can append checks for nested closures, so the length is re-read each time.
	for ci := 0; ci < len(g.closureChecks); ci++ {
		ck := g.closureChecks[ci]
		if ck.bare && g.closureCovered[ck.lit] {
			continue
		}
		if ck.lit != nil {
			// Synthesize a temporary FnDecl for the closure literal checked against target paramTy contracts
			// (or the literal's own Contracts if standalone).
			contracts := ck.lit.Contracts
			if len(ck.paramTy.FnContracts) > 0 {
				contracts = ck.paramTy.FnContracts
			}
			params := make([]Param, len(ck.lit.Params), len(ck.lit.Params)+len(ck.lit.Captures))
			copy(params, ck.lit.Params)
			// Align parameter names with paramTy.FnParamNames so contract expressions resolve cleanly!
			if len(ck.paramTy.FnContracts) > 0 {
				for i := range params {
					if i < len(ck.paramTy.FnParamNames) && ck.paramTy.FnParamNames[i] != "" && params[i].Name != ck.paramTy.FnParamNames[i] {
						// Bind both by renaming in a wrapper or remapping via quantSubst below; keep original param names in body!
					}
				}
			}
			retTy := ck.lit.RetType
			if retTy.Name == "" && ck.paramTy.FnRet != nil {
				retTy = *ck.paramTy.FnRet
			}
			synthFn := &FnDecl{
				Name:      ck.name,
				Params:    params,
				RetType:   retTy,
				Contracts: nil,
				Body:      ck.lit.Body,
				Span:      ck.span,
				File:      ck.fnFile,
			}
			// Lower contracts with param-name mapping from paramTy.FnParamNames -> lit.Params[i].Name
			savedSubst := g.quantSubst
			savedTypes := g.quantTypes
			g.quantSubst = map[string]string{}
			g.quantTypes = map[string]TypeRef{}
			if len(ck.paramTy.FnContracts) > 0 {
				for i, p := range params {
					pn := fmt.Sprintf("arg%d", i)
					if i < len(ck.paramTy.FnParamNames) && ck.paramTy.FnParamNames[i] != "" {
						pn = ck.paramTy.FnParamNames[i]
					}
					g.quantSubst[pn] = viperVarIdent(p.Name)
					g.quantTypes[pn] = p.Type
				}
			}
			synthFn.Contracts = append([]Contract(nil), contracts...)
			for _, nm := range closureNonNilCaptures(ck.lit) {
				synthFn.Contracts = append(synthFn.Contracts, Contract{Kind: "requires", Span: ck.span,
					Expr: &BinaryExpr{Op: "!=", Left: &IdentExpr{Name: nm, Span: ck.span}, Right: &NilLitExpr{Span: ck.span}, Span: ck.span}})
			}
			synthFn.Params = append(synthFn.Params, closureCaptureParams(ck.lit)...)
			g.closureLit, g.sharedParams = ck.lit, map[string]bool{}
			for _, c := range ck.lit.Captures {
				g.sharedParams[c.Name] = c.ByRef
			}
			g.emitFn(buf, synthFn)
			g.closureLit, g.sharedParams = nil, nil
			g.quantSubst = savedSubst
			g.quantTypes = savedTypes
		} else if ck.targetFn != nil && len(ck.paramTy.FnContracts) > 0 {
			// Named function passed to a contracted Func parameter: prove refinement via wrapper call!
			tf := ck.targetFn
			g.vprFnToAion[ck.name] = tf.Name
			g.curFn = tf
			g.curFnFile = ck.fnFile
			g.scopes = []map[string]viperVarEntry{{}}
			g.usedVNames = map[string]bool{}
			g.varTypes = map[string]TypeRef{}
			g.refVars = map[string]string{}
			g.mutParamIn = map[string]string{}
			g.mutParamOut = map[string]string{}
			g.quantSubst = map[string]string{}
			g.quantTypes = map[string]TypeRef{}

			var ps, callArgs, reqClauses []string
			for i, fp := range tf.Params {
				pn := fmt.Sprintf("_p%d", i)
				vt := g.viperType(fp.Type)
				if vt == "" {
					vt = "Int"
				}
				ps = append(ps, fmt.Sprintf("%s: %s", pn, vt))
				callArgs = append(callArgs, pn)
				reqClauses = append(reqClauses, g.valueTypeBoundsClauses(fp.Type, pn)...)
				cn := fmt.Sprintf("arg%d", i)
				if i < len(ck.paramTy.FnParamNames) && ck.paramTy.FnParamNames[i] != "" {
					cn = ck.paramTy.FnParamNames[i]
				}
				g.quantSubst[cn] = pn
				g.quantTypes[cn] = fp.Type
			}
			retVTy := g.viperType(tf.RetType)
			g.markVprLine(buf, "fn", ck.span, "fn", "", tf)
			if retVTy != "" {
				g.quantSubst["result"] = "res0"
				g.quantTypes["result"] = tf.RetType
				fmt.Fprintf(buf, "method %s(%s) returns (res0: %s)\n", ck.name, strings.Join(ps, ", "), retVTy)
			} else {
				fmt.Fprintf(buf, "method %s(%s)\n", ck.name, strings.Join(ps, ", "))
			}
			for _, rc := range reqClauses {
				fmt.Fprintf(buf, "  requires %s\n", rc)
			}
			for _, ct := range ck.paramTy.FnContracts {
				if ct.Kind == "requires" {
					g.inSpec, g.inEnsures = true, false
					fmt.Fprintf(buf, "  requires %s\n", g.specExpr(ct.Expr))
					g.inSpec = false
				}
			}
			for _, ct := range ck.paramTy.FnContracts {
				if ct.Kind == "ensures" {
					g.inSpec, g.inEnsures = true, true
					fmt.Fprintf(buf, "  ensures %s\n", g.specExpr(ct.Expr))
					g.inSpec, g.inEnsures = false, false
				}
			}
			buf.WriteString("{\n")
			g.markVprLine(buf, "fn", ck.span, "callee_pre", "", tf)
			if retVTy != "" {
				fmt.Fprintf(buf, "  res0 := %s(%s)\n", viperFnIdent(tf.Name), strings.Join(callArgs, ", "))
			} else {
				fmt.Fprintf(buf, "  %s(%s)\n", viperFnIdent(tf.Name), strings.Join(callArgs, ", "))
			}
			buf.WriteString("}\n\n")
			g.quantSubst, g.quantTypes, g.curFn = nil, nil, nil
		}
	}
}
