package main

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// evalExpr evaluates an Aion expression into a pure Viper expression string, emitting any
// prerequisite statements/assertions/calls into `buf` at indentation `ind`.
func (g *vipergen) evalExpr(buf *bytes.Buffer, ind string, e Expr) (string, TypeRef) {
	if e == nil {
		return g.refuseExpr("missing expression"), TypeRef{Name: "i64"}
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return strconv.FormatUint(ex.UVal, 10), TypeRef{Name: "u64"}
		}
		return strconv.FormatInt(ex.Val, 10), TypeRef{Name: "i64"}

	case *FloatLitExpr:
		return g.floatLitExpr(ex), TypeRef{Name: viperFloatLitTy}

	case *BoolLitExpr:
		if ex.Val {
			return "true", TypeRef{Name: "bool"}
		}
		return "false", TypeRef{Name: "bool"}

	case *NilLitExpr:
		return g.nilValue(ex), TypeRef{Name: "nil"}

	case *StrLitExpr:
		g.needStr = true
		return g.emitStrLitExpr(ex.Val), TypeRef{Name: "str"}

	case *IdentExpr:
		if entry, ok := g.lookupVarEntry(ex.Name); ok {
			if entry.okVar != "" && buf != nil && !g.inGhost {
				g.markVprLine(buf, "fn", ex.Span, "uninit_enum", "", ex)
				fmt.Fprintf(buf, "%sassert %s // uninit_enum\n", ind, entry.okVar)
			}
			return entry.vName, entry.ty
		}
		if cv, ok := g.constVals[ex.Name]; ok {
			return g.constValToViper(cv)
		}
		if _, isFn := g.funcs[ex.Name]; isFn {
			return g.someFunc(), fnDeclAsType(g.funcs[ex.Name])
		}
		return viperVarIdent(ex.Name), g.exprTypeOrI64(ex)

	case *FnLitExpr:
		g.recordClosureBody(buf, ind, ex)
		return g.someFunc(), fnLitAsType(ex)

	case *UnaryExpr:
		xv, xty := g.evalExpr(buf, ind, ex.X)
		if ex.Op == "!" {
			return fmt.Sprintf("(!(%s))", g.ensureBoolExpr(xv, xty)), TypeRef{Name: "bool"}
		}
		if ex.Op == "-" {
			if isViperFloatType(xty.Name) {
				g.needFloat = true
				return fmt.Sprintf("fNeg(%s)", xv), xty
			}
			am := g.meaning.Arith[ex]
			intTy := g.resolvedIntType(ex, xty)
			if am != nil && isViperIntType(am.IntType) {
				intTy = am.IntType
			}
			if g.opts.CheckOverflow && !g.inGhost && (am == nil || (am.Mode == ArithChecked && am.OverflowCheck != nil)) {
				g.markVprLine(buf, "fn", ex.Span, "unary_neg", intTy, ex)
				if isViperSignedInt(intTy) {
					fmt.Fprintf(buf, "%sassert %s != %s // overflow: unary neg\n", ind, xv, viperIntMinLit(intTy))
				} else {
					fmt.Fprintf(buf, "%sassert %s == 0 // overflow: unsigned unary neg\n", ind, xv)
				}
			}
			return fmt.Sprintf("(-(%s))", xv), TypeRef{Name: intTy}
		}
		if ex.Op == "^" || ex.Op == "~" {
			g.needBitwise = true
			return fmt.Sprintf("aionBitXor(%s, -1)", xv), xty
		}
		return xv, xty

	case *BinaryExpr:
		return g.evalBinaryExpr(buf, ind, ex)

	case *FieldExpr:
		// Enum unit variant `Enum.Variant`
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, isE := g.enums[id.Name]; isE {
				g.keepEnums[ed.Name] = true
				return fmt.Sprintf("%s()", viperEnumCtor(ed.Name, ex.Field)), TypeRef{Name: ed.Name}
			}
		}
		baseExpr, baseTy := g.evalExpr(buf, ind, ex.X)
		if baseTy.Name == "Ref" {
			if g.persistentRefStructs[baseTy.DType] && !g.inSpec {
				predName := viperRefInvName(baseTy.DType)
				fldTy := g.structFieldType(baseTy.DType, ex.Field)
				hf := viperHeapField(baseTy.DType, ex.Field)
				// Unfold-once wildcard strategy: persistent Ref[T] is immutable, so unfolding
				// `acc(RefInv_T(r), wildcard)` once per variable splits a sub-wildcard while leaving
				// `acc(RefInv_T(r), k - p)` intact (zero fold needed, zero duplicate chunks, exact snapshots!).
				if _, isID := ex.X.(*IdentExpr); isID {
					if g.persistentUnfolded[baseExpr] {
						return g.readRefField(buf, ind, fmt.Sprintf("%s.%s", baseExpr, hf), baseTy.DType, ex.Field), fldTy
					}
					if fldTy.Name != "Ref" {
						if g.opts.CheckOverflow {
							g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
							fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, baseExpr)
						}
						rfn := fmt.Sprintf("__aion_pread_%s_%s", viperSanitizeRaw(baseTy.DType), viperSanitizeRaw(ex.Field))
						return g.readRefField(buf, ind, fmt.Sprintf("%s(%s)", rfn, baseExpr), baseTy.DType, ex.Field), fldTy
					}
					if g.opts.CheckOverflow {
						g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
						fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, baseExpr)
					}
					fmt.Fprintf(buf, "%sunfold acc(%s(%s), wildcard)\n", ind, predName, baseExpr)
					g.persistentUnfolded[baseExpr] = true
					return fmt.Sprintf("%s.%s", baseExpr, hf), fldTy
				}
				refTmp := g.freshTmp("pref")
				fmt.Fprintf(buf, "%svar %s: Ref\n", ind, refTmp)
				fmt.Fprintf(buf, "%s%s := %s\n", ind, refTmp, baseExpr)
				if g.opts.CheckOverflow {
					g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
					fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, refTmp)
				}
				if fldTy.Name != "Ref" {
					rfn := fmt.Sprintf("__aion_pread_%s_%s", viperSanitizeRaw(baseTy.DType), viperSanitizeRaw(ex.Field))
					return g.readRefField(buf, ind, fmt.Sprintf("%s(%s)", rfn, refTmp), baseTy.DType, ex.Field), fldTy
				}
				fmt.Fprintf(buf, "%sunfold acc(%s(%s), wildcard)\n", ind, predName, refTmp)
				valTmp := g.freshTmp("pfld")
				fmt.Fprintf(buf, "%svar %s: %s\n", ind, valTmp, g.viperType(fldTy))
				fmt.Fprintf(buf, "%s%s := %s.%s\n", ind, valTmp, refTmp, hf)
				return valTmp, fldTy
			}
			if g.opts.CheckOverflow {
				g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
				fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, baseExpr)
			}
			fldTy := g.structFieldType(baseTy.DType, ex.Field)
			place := fmt.Sprintf("%s.%s", baseExpr, viperHeapField(baseTy.DType, ex.Field))
			return g.readRefField(buf, ind, place, baseTy.DType, ex.Field), fldTy
		}
		if sd, ok := g.structs[baseTy.Name]; ok {
			fldTy := g.structFieldType(sd.Name, ex.Field)
			return fmt.Sprintf("%s.%s", baseExpr, viperADTField(sd.Name, ex.Field)), fldTy
		}
		return g.refuseExpr("field ." + ex.Field + " of a value that is not a struct"), g.exprTypeOrI64(ex)

	case *IndexExpr:
		// An indexed variable is located after its index; any other base is a value, read first.
		if g.exprMayMutate(ex.Index) && rootIdent(ex) != nil {
			ex = g.freezeIndexes(buf, ind, ex).(*IndexExpr)
		}
		var baseExpr string
		var baseTy TypeRef
		if ex.BaseExpr != nil {
			baseExpr, baseTy = g.evalExpr(buf, ind, ex.BaseExpr)
		} else {
			baseExpr = g.lookupVarVName(ex.Base)
			if e, ok := g.lookupVarEntry(ex.Base); ok {
				baseTy = e.ty
			}
		}
		if g.exprMayMutate(ex.Index) {
			baseExpr = g.snapshotExprVal(buf, ind, "base", baseExpr, baseTy)
		}
		idxExpr, _ := g.evalExpr(buf, ind, ex.Index)
		if baseTy.Name == "Map" {
			_, vty := g.mapKeyValTypeRefs(baseTy)
			defV := g.viperDefaultVal(vty)
			return fmt.Sprintf("((%s in domain(%s)) ? %s[%s] : %s)", idxExpr, baseExpr, baseExpr, idxExpr, defV), vty
		}
		if im := g.meaning.Indexes[ex]; g.opts.CheckOverflow && (im == nil || im.Check != nil) {
			g.markVprLine(buf, "fn", ex.Span, "bounds", "", ex)
			fmt.Fprintf(buf, "%sassert 0 <= %s && %s < |%s| // bounds\n", ind, idxExpr, idxExpr, baseExpr)
		}
		if baseTy.Name == "str" {
			return fmt.Sprintf("%s[%s]", baseExpr, idxExpr), TypeRef{Name: "u8"}
		}
		elemTy := g.sliceElemTypeRef(baseTy)
		return fmt.Sprintf("%s[%s]", baseExpr, idxExpr), elemTy

	case *SliceExpr:
		baseEntry, ok := g.lookupVarEntry(ex.Base)
		baseExpr := g.lookupVarVName(ex.Base)
		baseTy := TypeRef{Name: "Slice", DType: "i64"}
		if ok {
			baseTy = baseEntry.ty
		}
		loExpr := "0"
		if ex.Lo != nil {
			var loTy TypeRef
			loExpr, loTy = g.evalExpr(buf, ind, ex.Lo)
			if g.exprMayMutate(ex.Hi) {
				loExpr = g.snapshotExprVal(buf, ind, "slo", loExpr, loTy)
			}
		}
		hiExpr := fmt.Sprintf("|%s|", baseExpr)
		if ex.Hi != nil {
			hiExpr, _ = g.evalExpr(buf, ind, ex.Hi)
		}
		// SPEC.md §2.2: s[lo:hi] clamps out-of-range bounds cleanly.
		clampedLo := fmt.Sprintf("((%s) < 0 ? 0 : ((%s) > |%s| ? |%s| : (%s)))", loExpr, loExpr, baseExpr, baseExpr, loExpr)
		clampedHi := fmt.Sprintf("((%s) < (%s) ? (%s) : ((%s) > |%s| ? |%s| : (%s)))", hiExpr, clampedLo, clampedLo, hiExpr, baseExpr, baseExpr, hiExpr)
		return fmt.Sprintf("%s[%s..%s]", baseExpr, clampedLo, clampedHi), baseTy

	case *StructLitExpr:
		sd := g.structs[ex.TypeName]
		if sd == nil {
			return g.refuseExpr("literal of unknown struct " + ex.TypeName), TypeRef{Name: ex.TypeName}
		}
		g.keepStructs[sd.Name] = true
		vals := g.evalStructLitFieldVals(buf, ind, sd, ex)
		val := fmt.Sprintf("%s(%s)", viperADTCtor(sd.Name), strings.Join(vals, ", "))
		g.assertStructInv(buf, ind, ex.Span, sd, val)
		return val, TypeRef{Name: sd.Name}

	case *CallExpr:
		return g.evalCallExpr(buf, ind, ex)

	case *QuantExpr:
		return g.specQuantExpr(ex), TypeRef{Name: "bool"}
	}
	return g.refuseExpr(fmt.Sprintf("expression form %T", e)), TypeRef{Name: "i64"}
}

// coerceNarrowInt converts a value to the number type it is stored in: wraps ints, rounds to f32.
func (g *vipergen) coerceNarrowInt(srcExpr Expr, valExpr, srcTy, dstTy string) string {
	if isViperFloatType(dstTy) && (isViperFloatType(srcTy) || isViperIntType(srcTy)) {
		g.needFloat = true
		return viperToFloat(valExpr, srcTy, dstTy)
	}
	if isViperFloatType(srcTy) && isViperIntType(dstTy) {
		return fmt.Sprintf("%s(%s)", viperFloatToIntFn(dstTy), valExpr)
	}
	if g.inGhost || !isViperIntType(dstTy) {
		return valExpr
	}
	if srcTy != "" && (srcTy == dstTy || viperIsWideningIntCast(srcTy, dstTy)) {
		return valExpr
	}
	if lit, ok := srcExpr.(*IntLitExpr); ok && !lit.Unsigned && intLitFitsType(lit.Val, dstTy) {
		return valExpr
	}
	g.needWrap = true
	return fmt.Sprintf("%s(%s)", viperIntWrapFn(dstTy), valExpr)
}

// flowInto converts a value to the type of the variable, field, element, parameter or result it is
// stored in, and checks that a Mutex/Chan promise is the same on both sides.
func (g *vipergen) flowInto(buf *bytes.Buffer, ind string, sp Span, src Expr, v string, srcTy, dstTy TypeRef) string {
	if dstTy.Name == "" {
		dstTy = srcTy
	}
	g.assertWhole(buf, ind, src, v, srcTy)
	g.checkResourceFlow(buf, ind, sp, v, srcTy, dstTy)
	if dstTy.Name == "Func" && len(dstTy.FnContracts) > 0 && src != nil {
		g.checkFuncFlow(buf, ind, sp, src, dstTy, "value")
	}
	if _, isIface := g.ifaces[dstTy.Name]; isIface && srcTy.Name != "" && srcTy.Name != dstTy.Name {
		if srcTy.Name == "nil" {
			return g.viperDefaultVal(dstTy)
		}
		return g.boxInterfaceVal(v, srcTy, dstTy.Name)
	}
	return g.coerceNarrowInt(src, v, srcTy.Name, dstTy.Name)
}

func (g *vipergen) snapshotExprVal(buf *bytes.Buffer, ind, prefix, exprStr string, ty TypeRef) string {
	vt := g.viperType(ty)
	if vt == "" {
		vt = "Int"
	}
	tmp := g.freshTmp(prefix)
	fmt.Fprintf(buf, "%svar %s: %s\n", ind, tmp, vt)
	fmt.Fprintf(buf, "%s%s := %s\n", ind, tmp, exprStr)
	return tmp
}

// evalArgsInOrder evaluates arguments strictly left to right: a value is saved to a temporary
// whenever a later argument could change what it was read from.
func (g *vipergen) evalArgsInOrder(buf *bytes.Buffer, ind string, args []CallArg) ([]string, []TypeRef) {
	vals, tys := make([]string, len(args)), make([]TypeRef, len(args))
	for i, a := range args {
		vals[i], tys[i] = g.evalExpr(buf, ind, a.Expr)
		if !isLiteralExpr(a.Expr) && g.anyArgMayMutate(args[i+1:]) {
			vals[i] = g.snapshotExprVal(buf, ind, "arg", vals[i], tys[i])
		}
	}
	return vals, tys
}

func isLiteralExpr(e Expr) bool {
	switch e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *StrLitExpr, *NilLitExpr, *FnLitExpr:
		return true
	}
	return false
}

func (g *vipergen) anyArgMayMutate(args []CallArg) bool {
	for _, a := range args {
		if g.exprMayMutate(a.Expr) {
			return true
		}
	}
	return false
}

// placeNeedsFreeze reports whether re-evaluating a place at write-back could hit another location.
func (g *vipergen) placeNeedsFreeze(place Expr) bool {
	switch p := place.(type) {
	case *FieldExpr:
		return g.placeNeedsFreeze(p.X)
	case *IndexExpr:
		return p.BaseExpr != nil
	case *IdentExpr:
		return false
	}
	return true
}

// holdExpr evaluates e once into a temporary and returns an expression that names it.
func (g *vipergen) holdExpr(buf *bytes.Buffer, ind, prefix string, e Expr) Expr {
	if isLiteralExpr(e) {
		return e
	}
	if id, ok := e.(*IdentExpr); ok {
		if entry, found := g.lookupVarEntry(id.Name); found && entry.isTemp {
			return e
		}
	}
	v, ty := g.evalExpr(buf, ind, e)
	tmp := g.snapshotExprVal(buf, ind, prefix, v, ty)
	g.scopes[len(g.scopes)-1][tmp] = viperVarEntry{aionName: tmp, vName: tmp, ty: ty, isRef: ty.Name == "Ref", refType: ty.DType, isTemp: true}
	return &IdentExpr{Name: tmp, Span: e.ExprSpan()}
}

// freezeIndexes evaluates only the index expressions of a place, in source order. The place
// itself is located later, after the remaining operands have run.
func (g *vipergen) freezeIndexes(buf *bytes.Buffer, ind string, place Expr) Expr {
	switch p := place.(type) {
	case *FieldExpr:
		np := *p
		np.X = g.freezeIndexes(buf, ind, p.X)
		return &np
	case *IndexExpr:
		np := *p
		if p.BaseExpr != nil {
			np.BaseExpr = g.freezeIndexes(buf, ind, p.BaseExpr)
		}
		np.Index = g.holdExpr(buf, ind, "pidx", p.Index)
		return &np
	}
	return place
}

// freezePlace evaluates the index and Ref parts of an assignable place once and returns an
// equivalent place over temporaries, so reading it and writing it back hit the same location.
func (g *vipergen) freezePlace(buf *bytes.Buffer, ind string, place Expr) Expr {
	hold := func(prefix string, e Expr) Expr { return g.holdExpr(buf, ind, prefix, e) }
	switch p := place.(type) {
	case *FieldExpr:
		x := p.X
		ty, ok := g.exprType(p.X)
		if !ok {
			ty = g.inferSpecExprType(p.X)
		}
		if _, isID := p.X.(*IdentExpr); ty.Name == "Ref" && !isID {
			x = hold("pbase", p.X)
		} else {
			x = g.freezePlace(buf, ind, p.X)
		}
		return &FieldExpr{X: x, Field: p.Field, Span: p.Span, FieldSpan: p.FieldSpan}
	case *IndexExpr:
		np := *p
		if p.BaseExpr != nil {
			np.BaseExpr = g.freezePlace(buf, ind, p.BaseExpr)
		}
		np.Index = hold("pidx", p.Index)
		return &np
	}
	return place
}

func (g *vipergen) evalStructLitFieldVals(buf *bytes.Buffer, ind string, sd *StructDecl, sl *StructLitExpr) []string {
	vals := make([]string, len(sd.Fields))
	set := make([]bool, len(sd.Fields))
	idxByName := map[string]int{}
	for i, fld := range sd.Fields {
		idxByName[fld.Name] = i
	}
	for i, litFld := range sl.Fields {
		val, valTy := g.evalExpr(buf, ind, litFld.Value)
		targetIdx := -1
		if litFld.Name != "" {
			if idx, ok := idxByName[litFld.Name]; ok {
				targetIdx = idx
			}
		} else if i < len(sd.Fields) {
			targetIdx = i
		}
		if targetIdx >= 0 {
			fldTy := sd.Fields[targetIdx].Type
			val = g.flowInto(buf, ind, sl.Span, litFld.Value, val, valTy, fldTy)
			for j := i + 1; j < len(sl.Fields); j++ {
				if g.exprMayMutate(sl.Fields[j].Value) {
					val = g.snapshotExprVal(buf, ind, "sf", val, fldTy)
					break
				}
			}
			vals[targetIdx] = val
			set[targetIdx] = true
		}
	}
	for i, fld := range sd.Fields {
		if !set[i] {
			vals[i] = g.viperDefaultVal(fld.Type)
			g.assertZero(buf, ind, sl.Span, fld.Type, "")
			// A Mutex left out of the literal reads as the zero value, so zero must keep its promise.
			if fld.Type.Name == "Mutex" && fld.Type.ResourceInv != nil {
				g.assertResourceInit(buf, ind, sl.Span, fld.Type, g.viperDefaultVal(g.resourceElemType(fld.Type)))
			}
		}
	}
	return vals
}

// assertStructInv checks a struct's declared invariant where a value of it is built.
func (g *vipergen) assertStructInv(buf *bytes.Buffer, ind string, sp Span, sd *StructDecl, val string) {
	if len(sd.Invariants) == 0 || buf == nil {
		return
	}
	g.markVprLine(buf, "fn", sp, "invariant", "", nil)
	fmt.Fprintf(buf, "%sassert %s(%s) // struct_inv\n", ind, viperStructInvFn(sd.Name), val)
}

// someFunc is a function that is not nil; the zero value of a function type is nil.
func (g *vipergen) someFunc() string {
	g.needDomains["AionFunc"] = true
	g.needDefaultFns["AionFunc"] = true
	return "__aion_some_AionFunc()"
}

// nilValue is `nil` as a value of the type it is stored in or compared with.
func (g *vipergen) nilValue(ex *NilLitExpr) string {
	if ty := g.file.ExprTypes[ex]; ty.Name == "Slice" || ty.Name == "Map" || ty.Name == "Chan" || ty.Name == "Mutex" || ty.Name == "Func" {
		return g.viperDefaultVal(ty)
	}
	return "null"
}

// nilTest is `x == nil` or `x != nil` for a type that is no Viper reference, or "".
// An empty slice and a nil one are the same sequence here: code gets an open answer, a contract none.
func (g *vipergen) nilTest(buf *bytes.Buffer, ind string, ex *BinaryExpr, v string) string {
	lit, ok := ex.Right.(*NilLitExpr)
	if !ok {
		lit, ok = ex.Left.(*NilLitExpr)
	}
	if !ok || ex.Op != "==" && ex.Op != "!=" {
		return ""
	}
	not := strings.TrimSuffix(ex.Op, "=")
	if not == "=" {
		not = ""
	}
	name := g.file.ExprTypes[lit].Name
	if g.ifaces[name] != nil {
		name = "interface"
	}
	switch name {
	case "Func":
		g.someFunc()
		return fmt.Sprintf("(%saionFuncIsNil(%s))", not, v)
	case "Slice", "Map", "Chan", "Mutex", "interface":
		if buf == nil {
			return g.opaqueSpec()
		}
		tmp := g.freshTmp("nil")
		fmt.Fprintf(buf, "%svar %s: Bool\n", ind, tmp)
		return tmp
	}
	return ""
}

// compareStructs is `l == r` or `l != r` of two structs, else "".
func (g *vipergen) compareStructs(ex *BinaryExpr, l, r string, ty TypeRef) string {
	if g.structs[ty.Name] == nil || ex.Op != "==" && ex.Op != "!=" {
		return ""
	}
	eq := g.structEq(l, r, ty.Name)
	if ex.Op == "!=" {
		return "(!" + eq + ")"
	}
	return eq
}

func (g *vipergen) evalBinaryExpr(buf *bytes.Buffer, ind string, ex *BinaryExpr) (string, TypeRef) {
	// Short-circuit logical operators (SPEC.md §3.5): guard RHS checks under LHS outcome!
	if ex.Op == "&&" || ex.Op == "||" || ex.Op == "==>" {
		lv, lty := g.evalExpr(buf, ind, ex.Left)
		lb := g.ensureBoolExpr(lv, lty)
		if !g.exprNeedsStmts(ex.Right) {
			rv, rty := g.evalExpr(buf, ind, ex.Right)
			rb := g.ensureBoolExpr(rv, rty)
			return fmt.Sprintf("((%s) %s (%s))", lb, ex.Op, rb), TypeRef{Name: "bool"}
		}
		tmp := g.freshTmp("sc")
		fmt.Fprintf(buf, "%svar %s: Bool\n", ind, tmp)
		switch ex.Op {
		case "&&":
			fmt.Fprintf(buf, "%sif (%s) {\n", ind, lb)
			rv, rty := g.evalExpr(buf, ind+"  ", ex.Right)
			fmt.Fprintf(buf, "%s  %s := %s\n", ind, tmp, g.ensureBoolExpr(rv, rty))
			fmt.Fprintf(buf, "%s} else {\n%s  %s := false\n%s}\n", ind, ind, tmp, ind)
		case "||":
			fmt.Fprintf(buf, "%sif (%s) {\n%s  %s := true\n%s} else {\n", ind, lb, ind, tmp, ind)
			rv, rty := g.evalExpr(buf, ind+"  ", ex.Right)
			fmt.Fprintf(buf, "%s  %s := %s\n%s}\n", ind, tmp, g.ensureBoolExpr(rv, rty), ind)
		case "==>":
			fmt.Fprintf(buf, "%sif (%s) {\n", ind, lb)
			rv, rty := g.evalExpr(buf, ind+"  ", ex.Right)
			fmt.Fprintf(buf, "%s  %s := %s\n", ind, tmp, g.ensureBoolExpr(rv, rty))
			fmt.Fprintf(buf, "%s} else {\n%s  %s := true\n%s}\n", ind, ind, tmp, ind)
		}
		return tmp, TypeRef{Name: "bool"}
	}

	lv, lty := g.evalExpr(buf, ind, ex.Left)
	// Preserve strict left-to-right evaluation order when RHS may mutate locals/heap:
	// snapshot LHS into a fresh temporary BEFORE evaluating RHS!
	if g.exprMayMutate(ex.Right) {
		lv = g.snapshotExprVal(buf, ind, "lhs", lv, lty)
	}
	rv, rty := g.evalExpr(buf, ind, ex.Right)
	side := lv
	if lty.Name == "nil" {
		side = rv
	}
	if t := g.nilTest(buf, ind, ex, side); t != "" {
		return t, TypeRef{Name: "bool"}
	}

	// String concatenation (`a + b`) and comparisons
	if lty.Name == "str" || rty.Name == "str" {
		g.needStr = true
		switch ex.Op {
		case "+":
			return fmt.Sprintf("strCat(%s, %s)", lv, rv), TypeRef{Name: "str"}
		case "==", "!=":
			return fmt.Sprintf("((%s) %s (%s))", lv, ex.Op, rv), TypeRef{Name: "bool"}
		case "<":
			return fmt.Sprintf("strLt(%s, %s)", lv, rv), TypeRef{Name: "bool"}
		case "<=":
			return fmt.Sprintf("(strLt(%s, %s) || %s == %s)", lv, rv, lv, rv), TypeRef{Name: "bool"}
		case ">":
			return fmt.Sprintf("strLt(%s, %s)", rv, lv), TypeRef{Name: "bool"}
		case ">=":
			return fmt.Sprintf("(strLt(%s, %s) || %s == %s)", rv, lv, lv, rv), TypeRef{Name: "bool"}
		}
	}

	// Floating-point ops (SPEC.md §3.4 NaN-safe Flt domain)
	if isViperFloatType(lty.Name) || isViperFloatType(rty.Name) {
		g.needFloat = true
		if res, ty, ok := viperFloatBinaryMode(ex.Op, lv, lty.Name, rv, rty.Name, isFloatLit(ex)); ok {
			return res, TypeRef{Name: ty}
		}
		return g.refuseExpr("float operator " + ex.Op), TypeRef{Name: "bool"}
	}

	if t := g.compareStructs(ex, lv, rv, lty); t != "" {
		return t, TypeRef{Name: "bool"}
	}

	// Comparisons over ints / bools / Refs / ADTs
	switch ex.Op {
	case "==", "!=", "<", "<=", ">", ">=":
		return fmt.Sprintf("((%s) %s (%s))", lv, ex.Op, rv), TypeRef{Name: "bool"}
	}

	// Checked trapping integer arithmetic & shifts (SPEC.md §3.1 & §3.3), read from f.Meaning.
	am := g.meaning.Arith[ex]
	intTy := g.resolvedIntType(ex, lty, rty)
	shift := ex.Op == "<<" || ex.Op == ">>"
	if am != nil && isViperIntType(am.IntType) && !shift {
		intTy = am.IntType
	}
	wPred := viperIntWidthPred(intTy)
	if wPred == "" {
		wPred = "inI64"
		intTy = "i64"
	}

	switch ex.Op {
	case "+", "-", "*":
		exprStr := fmt.Sprintf("((%s) %s (%s))", lv, ex.Op, rv)
		if g.opts.CheckOverflow && !g.inGhost && (am == nil || (am.Mode == ArithChecked && am.OverflowCheck != nil)) {
			g.markVprLine(buf, "fn", ex.Span, "overflow", intTy, ex)
			fmt.Fprintf(buf, "%sassert %s(%s) // overflow\n", ind, wPred, exprStr)
		}
		return exprStr, TypeRef{Name: intTy}
	case "/":
		g.needDiv = true
		if g.opts.CheckOverflow {
			if am == nil || am.DivZeroCheck != nil {
				g.markVprLine(buf, "fn", ex.Span, "div0", intTy, ex)
				fmt.Fprintf(buf, "%sassert (%s) != 0 // div0\n", ind, rv)
			}
			if (am == nil && isViperSignedInt(intTy)) || (am != nil && am.OverflowCheck != nil) {
				g.markVprLine(buf, "fn", ex.Span, "div0", intTy, ex)
				fmt.Fprintf(buf, "%sassert !((%s) == %s && (%s) == -1) // overflow: MIN / -1\n", ind, lv, viperIntMinLit(intTy), rv)
			}
		}
		return fmt.Sprintf("aionDiv(%s, %s)", lv, rv), TypeRef{Name: intTy}
	case "%":
		g.needDiv = true
		if g.opts.CheckOverflow {
			if am == nil || am.DivZeroCheck != nil {
				g.markVprLine(buf, "fn", ex.Span, "div0", intTy, ex)
				fmt.Fprintf(buf, "%sassert (%s) != 0 // div0\n", ind, rv)
			}
			if am != nil && am.OverflowCheck != nil {
				g.markVprLine(buf, "fn", ex.Span, "div0", intTy, ex)
				fmt.Fprintf(buf, "%sassert !((%s) == %s && (%s) == -1) // overflow: MIN %% -1\n", ind, lv, viperIntMinLit(intTy), rv)
			}
		}
		return fmt.Sprintf("aionRem(%s, %s)", lv, rv), TypeRef{Name: intTy}
	case "<<":
		shiftTy := intTy
		g.needBitwise = true
		if g.opts.CheckOverflow && (am == nil || am.ShiftCheck != nil) {
			g.markVprLine(buf, "fn", ex.Span, "shift", shiftTy, ex)
			fmt.Fprintf(buf, "%sassert 0 <= (%s) && (%s) < 64 // shift\n", ind, rv, rv)
		}
		g.needWrap = true
		return fmt.Sprintf("%s(aionShl(%s, %s))", viperIntWrapFn(shiftTy), lv, rv), TypeRef{Name: shiftTy}
	case ">>":
		shiftTy := intTy
		g.needBitwise = true
		if g.opts.CheckOverflow && (am == nil || am.ShiftCheck != nil) {
			g.markVprLine(buf, "fn", ex.Span, "shift", shiftTy, ex)
			fmt.Fprintf(buf, "%sassert 0 <= (%s) && (%s) < 64 // shift\n", ind, rv, rv)
		}
		return fmt.Sprintf("aionShr(%s, %s)", lv, rv), TypeRef{Name: shiftTy}
	case "&":
		g.needBitwise = true
		return fmt.Sprintf("aionBitAnd(%s, %s)", lv, rv), TypeRef{Name: intTy}
	case "|":
		g.needBitwise = true
		return fmt.Sprintf("aionBitOr(%s, %s)", lv, rv), TypeRef{Name: intTy}
	case "^":
		g.needBitwise = true
		return fmt.Sprintf("aionBitXor(%s, %s)", lv, rv), TypeRef{Name: intTy}
	}
	return fmt.Sprintf("((%s) %s (%s))", lv, ex.Op, rv), TypeRef{Name: intTy}
}

func (g *vipergen) evalCallExpr(buf *bytes.Buffer, ind string, ex *CallExpr) (string, TypeRef) {
	// 1. Enum payload constructor `Enum.Variant(val)`
	if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
		ename := ex.Callee[:dot]
		vname := ex.Callee[dot+1:]
		if ed, ok := g.enums[ename]; ok {
			g.keepEnums[ed.Name] = true
			if len(ex.Args) == 1 {
				av, aty := g.evalExpr(buf, ind, ex.Args[0].Expr)
				for _, v := range ed.Variants {
					if v.Name == vname && v.HasType {
						av = g.flowInto(buf, ind, ex.Span, ex.Args[0].Expr, av, aty, v.Type)
					}
				}
				return fmt.Sprintf("%s(%s)", viperEnumCtor(ed.Name, vname), av), TypeRef{Name: ed.Name}
			}
			return fmt.Sprintf("%s()", viperEnumCtor(ed.Name, vname)), TypeRef{Name: ed.Name}
		}
	}

	// 2. Capability ticket or interface dot-calls (`r.range(1, 7)`, `os.io()`, `iface.area()`)
	if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
		if _, isDirectFn := g.funcs[ex.Callee]; !isDirectFn {
			recvName := ex.Callee[:dot]
			methName := ex.Callee[dot+1:]
			if entry, ok := g.lookupVarEntry(recvName); ok {
				if isCapType(entry.ty.Name) {
					if g.inGhost {
						g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
						fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke capability method %q\n", ind, ex.Callee)
					}
					if res, ty, ok2 := g.emitCapMethodCall(buf, ind, recvName, entry.ty.Name, methName, ex.Args, ex.Span); ok2 {
						return res, ty
					}
				}
				if iface, isIface := g.ifaces[entry.ty.Name]; isIface {
					if g.inGhost {
						g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
						fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke potentially non-terminating interface method %q\n", ind, ex.Callee)
					}
					if res, ty, ok2 := g.emitIfaceMethodCall(buf, ind, recvName, iface, methName, ex.Args, ex.Span); ok2 {
						return res, ty
					}
				}
			}
		}
	}

	// 3. Builtins; a package's own function of that name wins
	if g.funcs[ex.Callee] == nil {
		if res, ty, ok := g.emitBuiltinCall(buf, ind, ex); ok {
			return res, ty
		}
	}

	// 4. Known local/imported Aion function or method
	var callee *FnDecl
	if fn, ok := g.file.ResolvedCalls[ex]; ok && fn != nil {
		callee = fn
	} else {
		callee = g.funcs[ex.Callee]
	}
	if callee != nil && callee.Pkg == preludeOriginPkg {
		return g.refuseExprAt(ex.Span, "Weak[T]"), callee.RetType
	}
	if callee != nil {
		g.recordClosureArgChecks(buf, ind, callee, ex)
		if callee.Ghost && callee.Attr == "pure" {
			g.pureSpecFns[callee.Name] = callee
			evalArgs, argTys := g.evalArgsInOrder(buf, ind, ex.Args)
			for i := range evalArgs {
				if i < len(callee.Params) {
					evalArgs[i] = g.flowInto(buf, ind, ex.Args[i].Span, ex.Args[i].Expr, evalArgs[i], argTys[i], callee.Params[i].Type)
				}
			}
			return fmt.Sprintf("pfn_%s(%s)", viperSanitizeRaw(callee.Name), strings.Join(evalArgs, ", ")), callee.RetType
		}
		vals, tys := g.emitFnCallMulti(buf, ind, callee, ex)
		if len(vals) == 0 {
			return "", TypeRef{Name: "void"}
		}
		return vals[0], tys[0]
	}

	// 5. Indirect call via local closure / function value variable (`cb(x)`)
	if entry, ok := g.lookupVarEntry(ex.Callee); ok && entry.ty.Name == "Func" {
		// If statically bound to a known pure single-return FnLitExpr (no ByRef captures), inline it
		// using ByVal capture values snapshotted at closure creation time!
		if fl, hasLit := g.fnLitBindings[ex.Callee]; hasLit && len(fl.Params) == len(ex.Args) {
			hasByRef := false
			for _, ci := range fl.Captures {
				if ci.ByRef {
					hasByRef = true
					break
				}
			}
			if !hasByRef {
				if rv, rty, okInline := g.tryInlineClosureCall(buf, ind, fl, ex.Args, g.fnLitCaptures[ex.Callee]); okInline {
					return rv, rty
				}
			}
		}
		// Phase 12C: If the Func type carries `requires`/`ensures` contracts, emit contract-bearing indirect stub!
		if g.inGhost {
			g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
			fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke potentially non-terminating indirect call %q\n", ind, ex.Callee)
		}
		if len(entry.ty.FnContracts) > 0 {
			rv, rty := g.emitContractedClosureCallStub(buf, ind, entry, ex)
			g.forgetAfterIndirect(buf, ind)
			return rv, rty
		}
		// Conservative abstract indirect call stub.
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
		sname := "__aion_call_fn_" + strings.Join(sigParts, "_") + "_R_" + viperTypeTag(retVTy) + "_" + viperSanitizeRaw(viperFullTypeKey(retTy))
		var stubRets []viperTypedParam
		var enss []string
		if retVTy != "" {
			stubRets = []viperTypedParam{{name: "_res", vtype: retVTy}}
			enss = append(enss, g.valueTypeBoundsClauses(retTy, "_res")...)
		}
		g.ensureStub(viperStubDecl{
			name:    sname,
			params:  params,
			returns: stubRets,
			ensures: enss,
		})
		if retVTy == "" {
			fmt.Fprintf(buf, "%s%s(%s)\n", ind, sname, strings.Join(evalArgs, ", "))
			g.forgetAfterIndirect(buf, ind)
			return "", TypeRef{Name: "void"}
		}
		tmp := g.freshTmp("fn")
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, tmp, retVTy)
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, sname, strings.Join(evalArgs, ", "))
		g.forgetAfterIndirect(buf, ind)
		return tmp, retTy
	}

	// 6. Ambient / runtime / extern fallback stub (never undeclared!)
	if g.inGhost {
		g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
		fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke opaque/unknown function %q\n", ind, ex.Callee)
	}
	v, ty := g.emitOpaqueCallStub(buf, ind, ex)
	if strings.Contains(ex.Callee, ".") {
		g.forgetAfterIndirect(buf, ind) // a function held in a struct field
	}
	return v, ty
}

func (g *vipergen) tryInlineClosureCall(buf *bytes.Buffer, ind string, fl *FnLitExpr, args []CallArg, byValSnaps map[string]string) (string, TypeRef, bool) {
	if len(fl.Body) != 1 {
		return "", TypeRef{}, false
	}
	rs, ok := fl.Body[0].(*ReturnStmt)
	if !ok || rs.Value == nil {
		return "", TypeRef{}, false
	}
	evald, tys := g.evalArgsInOrder(buf, ind, args)
	g.pushScope()
	// Bind snapshotted ByVal captures from closure creation site (not live mutated outer vars!).
	for cname, snapVName := range byValSnaps {
		var cty TypeRef
		if outer, okO := g.lookupVarEntry(cname); okO {
			cty = outer.ty
		}
		g.scopes[len(g.scopes)-1][cname] = viperVarEntry{
			aionName: cname,
			vName:    snapVName,
			ty:       cty,
			isRef:    cty.Name == "Ref",
			refType:  cty.DType,
		}
	}
	for i, p := range fl.Params {
		ty := p.Type
		if ty.Name == "" {
			ty = tys[i]
		}
		evald[i] = g.flowInto(buf, ind, fl.Span, args[i].Expr, evald[i], tys[i], ty)
		vt := g.viperType(ty)
		if vt == "" {
			vt = "Int"
		}
		vn := g.declareLocal(p.Name, ty)
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, evald[i])
	}
	for _, ct := range fl.Contracts { // the body is used in place of the call, so ask what a call would
		if ct.Kind == "requires" || ct.Kind == "preserves" {
			g.markVprLine(buf, "fn", ct.Span, "requires", "", ct.Expr)
			fmt.Fprintf(buf, "%sassert %s\n", ind, g.specExpr(ct.Expr))
		}
	}
	rv, rty := g.evalExpr(buf, ind, rs.Value)
	g.popScope()
	if fl.RetType.Name != "" {
		rv = g.flowInto(buf, ind, rs.Span, rs.Value, rv, rty, fl.RetType)
		rty = fl.RetType
	}
	return rv, rty, true
}

func (g *vipergen) evalMultiExpr(buf *bytes.Buffer, ind string, e Expr, wantN int) ([]string, []TypeRef) {
	cx, ok := e.(*CallExpr)
	if !ok {
		v, ty := g.evalExpr(buf, ind, e)
		return []string{v}, []TypeRef{ty}
	}
	// Multi-return channel receive: `v, ok := chan_recv(ch)` -> `(T, bool)`
	if (cx.Callee == "chan_recv" || cx.Callee == "chan_try_recv" || cx.Callee == "chan_recv_timeout") && wantN == 2 {
		if g.inGhost {
			g.markVprLine(buf, "fn", cx.Span, "decreases", "", cx)
			fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke blocking channel op %q\n", ind, cx.Callee)
		}
		v, okTmp, ty := g.emitChanRecv(buf, ind, cx)
		return []string{v, okTmp}, []TypeRef{ty, {Name: "bool"}}
	}
	var callee *FnDecl
	if fn, ok2 := g.file.ResolvedCalls[cx]; ok2 && fn != nil {
		callee = fn
	} else {
		callee = g.funcs[cx.Callee]
	}
	if callee != nil {
		return g.emitFnCallMulti(buf, ind, callee, cx)
	}
	// Interface multi-return call
	if dot := strings.IndexByte(cx.Callee, '.'); dot > 0 {
		recvName := cx.Callee[:dot]
		methName := cx.Callee[dot+1:]
		if entry, ok2 := g.lookupVarEntry(recvName); ok2 {
			if iface, isIf := g.ifaces[entry.ty.Name]; isIf {
				for idx := range iface.Methods {
					im := &iface.Methods[idx]
					if im.Name == methName && len(im.RetTypes) > 1 {
						if g.inGhost {
							g.markVprLine(buf, "fn", cx.Span, "decreases", "", cx)
							fmt.Fprintf(buf, "%sassert false // ghost code cannot invoke potentially non-terminating interface method %q\n", ind, cx.Callee)
						}
						tmps, _ := g.emitIfaceCallMulti(buf, ind, recvName, iface, im, cx.Args, cx.Span)
						return tmps, im.RetTypes
					}
				}
			}
		}
	}
	v, ty := g.evalExpr(buf, ind, cx)
	return []string{v}, []TypeRef{ty}
}

// emitFnCallMulti invokes a local or certified imported Aion function/method,
// unpacking formal returns and writing back all `mut` value out-parameters!
func (g *vipergen) emitFnCallMulti(buf *bytes.Buffer, ind string, callee *FnDecl, ex *CallExpr) ([]string, []TypeRef) {
	if callee.Imported || callee.ExternABI != "" {
		g.keepImportedFns[callee.Name] = true
	} else {
		g.keepFns[callee.Name] = true
	}
	if g.inGhost {
		if callee.Imported || callee.ExternABI != "" {
			if !callee.Ghost && !callee.IsLemma {
				g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
				fmt.Fprintf(buf, "%sassert false // ghost code cannot call potentially non-terminating imported/extern function %q\n", ind, callee.Name)
			}
		} else if !g.terminatingFns[callee.Name] && fnFirstDecreases(callee) == nil {
			g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
			fmt.Fprintf(buf, "%sassert false // ghost code cannot call non-terminating function %q\n", ind, callee.Name)
		}
	}

	evalArgs := make([]string, 0, len(callee.Params))
	savedMutIdx := map[int]string{}
	type refAutoDerefInfo struct {
		refExpr string
		sd      *StructDecl
	}
	refAutoDeref := map[int]refAutoDerefInfo{}
	// Calls write `mut` arguments back through the same place they were read from.
	places := make([]Expr, len(ex.Args))
	laterHasStmt := make([]bool, len(ex.Args))
	seenStmt := false
	for j := len(ex.Args) - 1; j >= 0; j-- {
		laterHasStmt[j] = seenStmt
		if g.exprMayMutate(ex.Args[j].Expr) {
			seenStmt = true
		}
	}
	evalArg := func(i int, p Param) string {
		argExpr := places[i]
		if g.isMutValueParam(p) && (laterHasStmt[i] || g.placeNeedsFreeze(argExpr)) {
			argExpr = g.freezePlace(buf, ind, argExpr)
		}
		places[i] = argExpr
		// Capture index for `f(mut xs[i])` so writeback uses exact index!
		if g.isMutValueParam(p) {
			if ix, isIdx := argExpr.(*IndexExpr); isIdx {
				var baseExpr string
				var baseTy TypeRef
				if ix.BaseExpr != nil {
					baseExpr, baseTy = g.evalExpr(buf, ind, ix.BaseExpr)
				} else {
					baseExpr = g.lookupVarVName(ix.Base)
					if e, ok := g.lookupVarEntry(ix.Base); ok {
						baseTy = e.ty
					}
				}
				idxV, _ := g.evalExpr(buf, ind, ix.Index)
				idxTmp := g.freshTmp("cidx")
				fmt.Fprintf(buf, "%svar %s: Int\n", ind, idxTmp)
				fmt.Fprintf(buf, "%s%s := %s\n", ind, idxTmp, idxV)
				savedMutIdx[i] = idxTmp
				if baseTy.Name != "Map" && g.opts.CheckOverflow {
					g.markVprLine(buf, "fn", ix.Span, "bounds", "", ix)
					fmt.Fprintf(buf, "%sassert 0 <= %s && %s < |%s| // bounds\n", ind, idxTmp, idxTmp, baseExpr)
				}
				return fmt.Sprintf("%s[%s]", baseExpr, idxTmp)
			}
		}
		av, aty := g.evalExpr(buf, ind, argExpr)
		// Auto-deref `Ref[T]` receiver when calling a value/`mut T` method (`h.write(...)`, `h.sum32()`)!
		if aty.Name == "Ref" && aty.DType == p.Type.Name {
			if sd, ok := g.structs[p.Type.Name]; ok {
				g.refStructs[sd.Name] = true
				g.keepStructs[sd.Name] = true
				if g.opts.CheckOverflow {
					g.markVprLine(buf, "fn", ex.Span, "nil_ref", "", ex)
					fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, av)
				}
				fExprs := make([]string, len(sd.Fields))
				for fi, fld := range sd.Fields {
					place := fmt.Sprintf("%s.%s", av, viperHeapField(sd.Name, fld.Name))
					fExprs[fi] = g.readRefField(buf, ind, place, sd.Name, fld.Name)
				}
				refAutoDeref[i] = refAutoDerefInfo{refExpr: av, sd: sd}
				av = fmt.Sprintf("%s(%s)", viperADTCtor(sd.Name), strings.Join(fExprs, ", "))
			}
		}
		// Coerce concrete struct/Ref into interface domain if parameter expects an interface.
		if _, isIf := g.ifaces[p.Type.Name]; isIf && aty.Name != p.Type.Name {
			g.assertWhole(buf, ind, argExpr, av, aty)
			av = g.boxInterfaceVal(av, aty, p.Type.Name)
		}
		g.checkResourceFlow(buf, ind, ex.Span, av, aty, p.Type)
		// Narrow-int truncation when passing wider/differently-signed int to narrow formal param.
		if !g.isMutValueParam(p) && (!p.Ghost && !callee.Ghost || isViperFloatType(p.Type.Name)) {
			av = g.coerceNarrowInt(argExpr, av, aty.Name, p.Type.Name)
		}
		// Keep the value an earlier argument had before later arguments changed its source.
		if laterHasStmt[i] && !g.isMutValueParam(p) {
			snapTy := p.Type
			if snapTy.Name == "" {
				snapTy = aty
			}
			av = g.snapshotExprVal(buf, ind, "arg", av, snapTy)
		}
		return av
	}
	// Values first, left to right; a `mut` place is located after them, only its indexes are not.
	for i, p := range callee.Params {
		if i >= len(ex.Args) {
			evalArgs = append(evalArgs, g.viperDefaultVal(p.Type))
			continue
		}
		places[i] = ex.Args[i].Expr
		if g.isMutValueParam(p) && laterHasStmt[i] {
			places[i] = g.freezeIndexes(buf, ind, places[i])
			evalArgs = append(evalArgs, "")
			continue
		}
		evalArgs = append(evalArgs, evalArg(i, p))
	}
	for i, p := range callee.Params {
		if i < len(ex.Args) && g.isMutValueParam(p) && laterHasStmt[i] {
			evalArgs[i] = evalArg(i, p)
		}
	}

	// Explicit termination measure check for recursive ghost functions & lemmas.
	if g.curFn != nil && callee == g.curFn && g.curFnDecVar != "" && g.curFnDecExpr != nil && len(evalArgs) == len(callee.Params) {
		savedSub := g.quantSubst
		sub := map[string]string{}
		for i, p := range callee.Params {
			sub[p.Name] = "(" + evalArgs[i] + ")"
		}
		g.quantSubst = sub
		g.inSpec = true
		nextDec := g.specExpr(g.curFnDecExpr)
		g.inSpec = false
		g.quantSubst = savedSub
		g.markVprLine(buf, "fn", ex.Span, "decreases", "", ex)
		fmt.Fprintf(buf, "%sassert (%s) >= 0 && (%s) < %s // termination_decreases\n", ind, nextDec, nextDec, g.curFnDecVar)
	}

	var retTmps []string
	var retTys []TypeRef
	var allLhs []string

	if len(callee.RetTypes) > 1 {
		for _, rt := range callee.RetTypes {
			vt := g.viperType(rt)
			if vt == "" {
				vt = "Int"
			}
			t := g.freshTmp("r")
			fmt.Fprintf(buf, "%svar %s: %s\n", ind, t, vt)
			retTmps = append(retTmps, t)
			retTys = append(retTys, rt)
			allLhs = append(allLhs, t)
		}
	} else if vt := g.viperType(callee.RetType); vt != "" {
		t := g.freshTmp("r")
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, t, vt)
		retTmps = append(retTmps, t)
		retTys = append(retTys, callee.RetType)
		allLhs = append(allLhs, t)
	}

	type mutOutBinding struct {
		argIdx int
		tmp    string
	}
	var mutOuts []mutOutBinding
	for i, p := range callee.Params {
		if g.isMutValueParam(p) {
			vt := g.viperType(p.Type)
			if vt == "" {
				vt = "Int"
			}
			t := g.freshTmp("mout")
			fmt.Fprintf(buf, "%svar %s: %s\n", ind, t, vt)
			allLhs = append(allLhs, t)
			mutOuts = append(mutOuts, mutOutBinding{argIdx: i, tmp: t})
		}
	}

	for i, p := range callee.Params {
		if i < len(ex.Args) && !p.Ghost && !callee.Ghost {
			g.readArgLengths(buf, ind, callee, p, evalArgs[i])
		}
	}
	g.markVprLine(buf, "fn", ex.Span, "callee_pre", "", ex)
	vFnName := viperFnIdent(callee.Name)
	if len(allLhs) > 0 {
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, strings.Join(allLhs, ", "), vFnName, strings.Join(evalArgs, ", "))
	} else {
		fmt.Fprintf(buf, "%s%s(%s)\n", ind, vFnName, strings.Join(evalArgs, ", "))
	}

	// Write back every `mut` value out-parameter to its call-site place!
	for _, mo := range mutOuts {
		if rd, isRef := refAutoDeref[mo.argIdx]; isRef {
			for _, fld := range rd.sd.Fields {
				g.storeRefField(buf, ind, rd.refExpr, rd.sd.Name, fld.Name, fmt.Sprintf("%s.%s", mo.tmp, viperADTField(rd.sd.Name, fld.Name)))
			}
			continue
		}
		if mo.argIdx < len(ex.Args) {
			g.emitWritebackWithSavedIdx(buf, ind, places[mo.argIdx], mo.tmp, savedMutIdx[mo.argIdx])
		}
	}
	for _, mo := range mutOuts {
		if mo.argIdx < len(ex.Args) {
			g.assertAround(buf, ind, ex.Span, places[mo.argIdx])
		}
	}
	for i, t := range retTmps {
		g.trackRefOrigin(buf, ind, t, retTys[i])
	}
	if g.mayCallIndirect[callee.Name] {
		g.forgetAfterIndirect(buf, ind)
	}
	return retTmps, retTys
}

func (g *vipergen) boxInterfaceVal(val string, srcTy TypeRef, ifaceName string) string {
	srcVTy := g.viperType(srcTy)
	if srcVTy == "" {
		srcVTy = "Int"
	}
	dstVTy := viperIfaceType(ifaceName)
	g.needDomains[dstVTy] = true
	sname := fmt.Sprintf("__aion_box_%s_to_%s", viperTypeTag(srcVTy), viperSanitizeRaw(ifaceName))
	var requires []string
	if srcVTy == "Ref" && g.ifaceReadsStruct(srcTy.DType, g.ifaces[ifaceName]) {
		sname, requires = "__aion_box_set_Ref_to_"+viperSanitizeRaw(ifaceName), []string{"_v != null"} // the call would stop
	}
	g.ensureStub(viperStubDecl{
		name:     sname,
		isPureFn: true,
		requires: requires,
		params:   []viperTypedParam{{name: "_v", vtype: srcVTy}},
		returns:  []viperTypedParam{{name: "_r", vtype: dstVTy}},
	})
	return fmt.Sprintf("%s(%s)", sname, val)
}

// specExpr lowers pure specification expressions inside `requires`, `ensures`, `invariant`,
// `decreases`, `struct invariant`, and `proof_assert`.
func (g *vipergen) specExpr(e Expr) string {
	if e == nil {
		return "true"
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return strconv.FormatUint(ex.UVal, 10)
		}
		return strconv.FormatInt(ex.Val, 10)
	case *FloatLitExpr:
		return g.floatLitExpr(ex)
	case *BoolLitExpr:
		if ex.Val {
			return "true"
		}
		return "false"
	case *NilLitExpr:
		return g.nilValue(ex)
	case *StrLitExpr:
		g.needStr = true
		return g.emitStrLitExpr(ex.Val)
	case *IdentExpr:
		if g.quantSubst != nil {
			if rep, ok := g.quantSubst[ex.Name]; ok {
				return rep
			}
		}
		if g.inEnsures && g.curFn != nil {
			if len(g.curFn.RetTypes) > 1 {
				switch ex.Name {
				case "r0":
					return "res0"
				case "r1":
					return "res1"
				case "r2":
					return "res2"
				case "r3":
					return "res3"
				}
			} else if ex.Name == "result" {
				return "res0"
			}
		}
		if ex.Name == "result" && g.curFn == nil {
			return "result"
		}
		if g.inOld {
			if inN, ok := g.mutParamIn[ex.Name]; ok {
				return inN
			}
		}
		if g.inEnsures {
			if outN, ok := g.mutParamOut[ex.Name]; ok {
				return outN
			}
		} else {
			if inN, ok := g.mutParamIn[ex.Name]; ok {
				// Inside a loop invariant or proof_assert (body), use the live local variable;
				// inside method `requires`/`decreases`, use `p_in`!
				if entry, ok2 := g.lookupVarEntry(ex.Name); ok2 {
					return entry.vName
				}
				return inN
			}
		}
		if entry, ok := g.lookupVarEntry(ex.Name); ok {
			return entry.vName
		}
		if cv, ok := g.constVals[ex.Name]; ok {
			s, _ := g.constValToViper(cv)
			return s
		}
		return viperVarIdent(ex.Name)

	case *UnaryExpr:
		x := g.specExpr(ex.X)
		if ex.Op == "!" {
			return fmt.Sprintf("(!(%s))", x)
		}
		if ex.Op == "-" {
			xty := g.inferSpecExprType(ex.X)
			if isViperFloatType(xty.Name) {
				g.needFloat = true
				return fmt.Sprintf("fNeg(%s)", x)
			}
		}
		return fmt.Sprintf("(%s(%s))", ex.Op, x)

	case *BinaryExpr:
		l := g.specExpr(ex.Left)
		r := g.specExpr(ex.Right)
		lty := g.inferSpecExprType(ex.Left)
		rty := g.inferSpecExprType(ex.Right)
		side := l
		if _, ok := ex.Left.(*NilLitExpr); ok {
			side = r
		}
		if t := g.nilTest(nil, "", ex, side); t != "" {
			return t
		}
		if isViperFloatType(lty.Name) || isViperFloatType(rty.Name) {
			g.needFloat = true
			if res, _, ok := viperFloatBinaryMode(ex.Op, l, lty.Name, r, rty.Name, isFloatLit(ex)); ok {
				return res
			}
		}
		if t := g.compareStructs(ex, l, r, lty); t != "" {
			return t
		}
		switch ex.Op {
		case "+":
			if lty.Name == "str" || rty.Name == "str" {
				g.needStr = true
				return fmt.Sprintf("strCat(%s, %s)", l, r)
			}
		case "==>":
			return fmt.Sprintf("((%s) ==> (%s))", l, r)
		case "/":
			g.needDiv = true
			return fmt.Sprintf("aionDiv(%s, %s)", l, r)
		case "%":
			g.needDiv = true
			return fmt.Sprintf("aionRem(%s, %s)", l, r)
		case "<<":
			g.needBitwise = true
			g.needWrap = true
			shiftTy := bitType(ex.Op, ex.Left, ex.Right, g.inferSpecExprType(ex.Left).Name, "i64")
			return fmt.Sprintf("%s(aionShl(%s, %s))", viperIntWrapFn(shiftTy), l, r)
		case ">>":
			g.needBitwise = true
			return fmt.Sprintf("aionShr(%s, %s)", l, r)
		case "&":
			g.needBitwise = true
			return fmt.Sprintf("aionBitAnd(%s, %s)", l, r)
		case "|":
			g.needBitwise = true
			return fmt.Sprintf("aionBitOr(%s, %s)", l, r)
		case "^":
			g.needBitwise = true
			return fmt.Sprintf("aionBitXor(%s, %s)", l, r)
		}
		return fmt.Sprintf("((%s) %s (%s))", l, ex.Op, r)

	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, isE := g.enums[id.Name]; isE {
				g.keepEnums[ed.Name] = true
				return fmt.Sprintf("%s()", viperEnumCtor(ed.Name, ex.Field))
			}
		}
		if g.inSpec && !g.inRefPredDef {
			if raw, hops, ok := g.specPersistentRefChain(ex); ok {
				return wrapPersistentUnfolding(hops, raw)
			}
		}
		if id, ok := ex.X.(*IdentExpr); ok {
			if refT, isRef := g.refVars[id.Name]; isRef {
				base := g.specExpr(ex.X)
				fldAccess := fmt.Sprintf("%s.%s", base, viperHeapField(refT, ex.Field))
				if g.inSpec && !g.inRefPredDef && !g.refUnfoldedInScope[id.Name] {
					if sd, ok := g.structs[refT]; ok && g.refUsesPredicate(sd) {
						perm := "1/2"
						if g.persistentRefStructs[refT] {
							perm = "wildcard"
						}
						return fmt.Sprintf("(unfolding acc(%s(%s), %s) in (%s))", viperRefInvName(refT), base, perm, fldAccess)
					}
				}
				return fldAccess
			}
		}
		base := g.specExpr(ex.X)
		baseTy := g.inferSpecExprType(ex.X)
		if baseTy.Name == "Ref" {
			fldAccess := fmt.Sprintf("%s.%s", base, viperHeapField(baseTy.DType, ex.Field))
			if g.inSpec && !g.inRefPredDef {
				if sd, ok := g.structs[baseTy.DType]; ok && g.refUsesPredicate(sd) {
					perm := "1/2"
					if g.persistentRefStructs[baseTy.DType] {
						perm = "wildcard"
					}
					return fmt.Sprintf("(unfolding acc(%s(%s), %s) in (%s))", viperRefInvName(baseTy.DType), base, perm, fldAccess)
				}
			}
			return fldAccess
		}
		if sd, ok := g.structs[baseTy.Name]; ok {
			return fmt.Sprintf("%s.%s", base, viperADTField(sd.Name, ex.Field))
		}
		return g.opaqueSpec()

	case *IndexExpr:
		var base string
		var baseTy TypeRef
		if ex.BaseExpr != nil {
			base = g.specExpr(ex.BaseExpr)
			baseTy = g.inferSpecExprType(ex.BaseExpr)
		} else {
			base = g.specExpr(&IdentExpr{Name: ex.Base, Span: ex.Span})
			baseTy = g.inferSpecExprType(&IdentExpr{Name: ex.Base, Span: ex.Span})
		}
		idx := g.specExpr(ex.Index)
		if baseTy.Name == "Map" {
			return fmt.Sprintf("%s[%s]", base, idx)
		}
		return fmt.Sprintf("%s[%s]", base, idx)

	case *QuantExpr:
		return g.specQuantExpr(ex)

	case *CallExpr:
		return g.specCallExpr(ex)
	}
	return g.opaqueSpec()
}

// opaqueSpec stands for a spec term that has no translation; the clause must then not be trusted.
func (g *vipergen) opaqueSpec() string {
	g.needOpaqueSpec = true
	g.opaqueSpecID++
	g.curFnUnsupportedSp = true
	return fmt.Sprintf("__aion_opaque_bool(%d)", g.opaqueSpecID)
}

// specClause lowers a contract clause and reports whether every part of it was translated.
func (g *vipergen) specClause(e Expr) (string, bool) {
	saved := g.curFnUnsupportedSp
	g.curFnUnsupportedSp = false
	s := g.specExpr(e)
	ok := !g.curFnUnsupportedSp
	g.curFnUnsupportedSp = saved
	return s, ok
}

// calleeClause lowers a clause of code that is only called here. A requires that cannot be stated
// makes the call fail; an ensures that cannot be stated promises nothing.
func (g *vipergen) calleeClause(e Expr, isRequires bool) string {
	s, ok := g.specClause(e)
	switch {
	case ok:
		return s
	case isRequires:
		return "false"
	}
	return "true"
}

func (g *vipergen) specQuantExpr(q *QuantExpr) string {
	// Collection form: `forall k, x in s [where W]: P` -> pure Viper `Seq`/`Map` quantifier (ZERO view(s) heap perms!)
	if q.Collection != nil {
		col := g.specExpr(q.Collection)
		colTy := g.inferSpecExprType(q.Collection)
		kVar := viperVarIdent(q.KeyVar)
		valAion := q.ValVar
		if valAion == "" {
			valAion = q.KeyVar
			kVar = "_qk"
		}
		savedSubst := g.quantSubst
		savedTypes := g.quantTypes
		g.quantSubst = map[string]string{}
		g.quantTypes = map[string]TypeRef{}
		for sk, sv := range savedSubst {
			g.quantSubst[sk] = sv
		}
		for sk, sv := range savedTypes {
			g.quantTypes[sk] = sv
		}
		defer func() {
			g.quantSubst = savedSubst
			g.quantTypes = savedTypes
		}()

		if colTy.Name == "Map" {
			kStr, vStr := splitMapKeyVal(colTy.DType)
			kTyRef := parseElemKeyToTypeRef(kStr)
			vTyRef := parseElemKeyToTypeRef(vStr)
			vkTy := g.viperType(kTyRef)
			elemExpr := fmt.Sprintf("%s[%s]", col, kVar)
			g.quantSubst[q.KeyVar] = kVar
			g.quantTypes[q.KeyVar] = kTyRef
			g.quantSubst[valAion] = elemExpr
			g.quantTypes[valAion] = vTyRef
			guard := fmt.Sprintf("%s in domain(%s)", kVar, col)
			if q.Where != nil {
				guard = fmt.Sprintf("(%s) && (%s)", guard, g.specExpr(q.Where))
			}
			body := g.specExpr(q.Body)
			if q.Kind == "exists" {
				return fmt.Sprintf("(exists %s: %s :: { %s } (%s) && (%s))", kVar, vkTy, elemExpr, guard, body)
			}
			return fmt.Sprintf("(forall %s: %s :: { %s } (%s) ==> (%s))", kVar, vkTy, elemExpr, guard, body)
		}

		elemExpr := fmt.Sprintf("%s[%s]", col, kVar)
		elemTy := TypeRef{Name: "i64"}
		if colTy.Name == "Slice" && colTy.DType != "" {
			elemTy = parseElemKeyToTypeRef(colTy.DType)
		} else if colTy.Name == "str" {
			elemTy = TypeRef{Name: "u8"}
		}
		g.quantSubst[q.KeyVar] = kVar
		g.quantTypes[q.KeyVar] = TypeRef{Name: "i64"}
		g.quantSubst[valAion] = elemExpr
		g.quantTypes[valAion] = elemTy
		guard := fmt.Sprintf("0 <= %s && %s < |%s|", kVar, kVar, col)
		if q.Where != nil {
			guard = fmt.Sprintf("(%s) && (%s)", guard, g.specExpr(q.Where))
		}
		body := g.specExpr(q.Body)
		if q.Kind == "exists" {
			return fmt.Sprintf("(exists %s: Int :: { %s } (%s) && (%s))", kVar, elemExpr, guard, body)
		}
		return fmt.Sprintf("(forall %s: Int :: { %s } (%s) ==> (%s))", kVar, elemExpr, guard, body)
	}

	// Typed form: `forall k: T [where W]: P`
	vTy := "Int"
	if q.VarType != nil {
		if vt := g.viperType(*q.VarType); vt != "" {
			vTy = vt
		}
	}
	kv := viperVarIdent(q.KeyVar)
	savedSubst := g.quantSubst
	savedTypes := g.quantTypes
	g.quantSubst = map[string]string{}
	g.quantTypes = map[string]TypeRef{}
	for sk, sv := range savedSubst {
		g.quantSubst[sk] = sv
	}
	for sk, sv := range savedTypes {
		g.quantTypes[sk] = sv
	}
	defer func() {
		g.quantSubst = savedSubst
		g.quantTypes = savedTypes
	}()
	g.quantSubst[q.KeyVar] = kv
	if q.VarType != nil {
		g.quantTypes[q.KeyVar] = *q.VarType
	} else {
		g.quantTypes[q.KeyVar] = TypeRef{Name: "i64"}
	}

	// Matching-loop elimination for shifted sequence quantifiers (e.g. `xs[a] <= xs[a + 1]`):
	// Emitting `{ xs[a] }` when the body also contains `xs[a + 1]` creates an unbounded SMT
	// E-matching loop (`xs[a] -> xs[a+1] -> xs[a+2] -> ...`) that OOMs Z3 4.13/4.16.
	// Rewriting to the logically equivalent two-binder form:
	//   `forall a, __adj_a :: { xs[a], xs[__adj_a] } (__adj_a == a + c && W) ==> P[a+c / __adj_a]`
	// keeps triggers arithmetic-free and 100% loop-free across all Z3 versions.
	if q.Kind == "forall" && vTy == "Int" {
		if delta, loopBases, ok := g.detectShiftedQuantLoop(q.KeyVar, q.Body, q.Where); ok {
			adjAion := "__adj_" + q.KeyVar
			adjVpr := "__adj_" + kv
			g.quantSubst[adjAion] = adjVpr
			g.quantTypes[adjAion] = TypeRef{Name: "i64"}
			rwBody := rewriteShiftedQuantExpr(q.Body, q.KeyVar, delta, adjAion)
			var rwWhere Expr
			if q.Where != nil {
				rwWhere = rewriteShiftedQuantExpr(q.Where, q.KeyVar, delta, adjAion)
			}
			var trigGroups []string
			for _, b := range loopBases {
				trigGroups = append(trigGroups, fmt.Sprintf("{ %s[%s], %s[%s] }", b, kv, b, adjVpr))
			}
			trigStr := strings.Join(trigGroups, " ") + " "
			var adjGuard string
			if delta > 0 {
				adjGuard = fmt.Sprintf("((%s) == (((%s) + (%d))))", adjVpr, kv, delta)
			} else {
				adjGuard = fmt.Sprintf("((%s) == (((%s) - (%d))))", adjVpr, kv, -delta)
			}
			body := g.specExpr(rwBody)
			if rwWhere != nil {
				w := g.specExpr(rwWhere)
				return fmt.Sprintf("(forall %s: Int, %s: Int :: %s((%s) && (%s)) ==> (%s))", kv, adjVpr, trigStr, adjGuard, w, body)
			}
			return fmt.Sprintf("(forall %s: Int, %s: Int :: %s(%s) ==> (%s))", kv, adjVpr, trigStr, adjGuard, body)
		}
	}

	trigs := g.findViperQuantTriggers(q.KeyVar, q.Body, q.Where)
	trigStr := ""
	if len(trigs) > 0 {
		trigStr = "{ " + strings.Join(trigs, ", ") + " } "
	}
	body := g.specExpr(q.Body)
	var out string
	if q.Where != nil {
		w := g.specExpr(q.Where)
		if q.Kind == "exists" {
			out = fmt.Sprintf("(exists %s: %s :: %s(%s) && (%s))", kv, vTy, trigStr, w, body)
		} else {
			out = fmt.Sprintf("(forall %s: %s :: %s(%s) ==> (%s))", kv, vTy, trigStr, w, body)
		}
	} else {
		out = fmt.Sprintf("(%s %s: %s :: %s(%s))", q.Kind, kv, vTy, trigStr, body)
	}
	return out
}

func matchQuantVarOffset(e Expr, aionVar string) (int64, bool) {
	be, ok := e.(*BinaryExpr)
	if !ok {
		return 0, false
	}
	switch be.Op {
	case "+":
		if id, ok := be.Left.(*IdentExpr); ok && id.Name == aionVar {
			if lit, ok := be.Right.(*IntLitExpr); ok && lit.Val != 0 {
				return lit.Val, true
			}
		}
		if id, ok := be.Right.(*IdentExpr); ok && id.Name == aionVar {
			if lit, ok := be.Left.(*IntLitExpr); ok && lit.Val != 0 {
				return lit.Val, true
			}
		}
	case "-":
		if id, ok := be.Left.(*IdentExpr); ok && id.Name == aionVar {
			if lit, ok := be.Right.(*IntLitExpr); ok && lit.Val != 0 {
				return -lit.Val, true
			}
		}
	}
	return 0, false
}

func (g *vipergen) detectShiftedQuantLoop(aionVar string, exprs ...Expr) (int64, []string, bool) {
	directBases := map[string]bool{}
	shiftedBases := map[string]map[int64]bool{}
	var baseOrder []string
	seenOrder := map[string]bool{}

	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *IndexExpr:
			var baseStr string
			var baseTy TypeRef
			if x.BaseExpr != nil {
				baseStr = g.specExpr(x.BaseExpr)
				baseTy = g.inferSpecExprType(x.BaseExpr)
			} else {
				baseStr = g.specExpr(&IdentExpr{Name: x.Base})
				baseTy = g.inferSpecExprType(&IdentExpr{Name: x.Base})
			}
			if baseStr != "" && baseTy.Name != "Map" {
				if id, ok := x.Index.(*IdentExpr); ok && id.Name == aionVar {
					directBases[baseStr] = true
					if !seenOrder[baseStr] {
						seenOrder[baseStr] = true
						baseOrder = append(baseOrder, baseStr)
					}
				} else if d, ok := matchQuantVarOffset(x.Index, aionVar); ok {
					if shiftedBases[baseStr] == nil {
						shiftedBases[baseStr] = map[int64]bool{}
					}
					shiftedBases[baseStr][d] = true
				}
			}
			walk(x.BaseExpr)
			walk(x.Index)
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *UnaryExpr:
			walk(x.X)
		case *FieldExpr:
			walk(x.X)
		case *CallExpr:
			for _, a := range x.Args {
				walk(a.Expr)
			}
		}
	}
	for _, e := range exprs {
		walk(e)
	}

	var foundDelta int64
	hasDelta := false
	var loopBases []string
	for _, b := range baseOrder {
		if !directBases[b] || len(shiftedBases[b]) == 0 {
			continue
		}
		for d := range shiftedBases[b] {
			if !hasDelta {
				foundDelta = d
				hasDelta = true
			} else if d != foundDelta {
				// Multiple distinct shifts in one quantifier — leave untouched.
				return 0, nil, false
			}
		}
		loopBases = append(loopBases, b)
	}
	if !hasDelta || len(loopBases) == 0 {
		return 0, nil, false
	}
	return foundDelta, loopBases, true
}

func rewriteShiftedQuantExpr(e Expr, aionVar string, delta int64, adjName string) Expr {
	if e == nil {
		return nil
	}
	if d, ok := matchQuantVarOffset(e, aionVar); ok && d == delta {
		return &IdentExpr{Name: adjName}
	}
	switch x := e.(type) {
	case *BinaryExpr:
		nl := rewriteShiftedQuantExpr(x.Left, aionVar, delta, adjName)
		nr := rewriteShiftedQuantExpr(x.Right, aionVar, delta, adjName)
		if nl == x.Left && nr == x.Right {
			return x
		}
		cp := *x
		cp.Left = nl
		cp.Right = nr
		return &cp
	case *UnaryExpr:
		nx := rewriteShiftedQuantExpr(x.X, aionVar, delta, adjName)
		if nx == x.X {
			return x
		}
		cp := *x
		cp.X = nx
		return &cp
	case *FieldExpr:
		nx := rewriteShiftedQuantExpr(x.X, aionVar, delta, adjName)
		if nx == x.X {
			return x
		}
		cp := *x
		cp.X = nx
		return &cp
	case *IndexExpr:
		nb := rewriteShiftedQuantExpr(x.BaseExpr, aionVar, delta, adjName)
		ni := rewriteShiftedQuantExpr(x.Index, aionVar, delta, adjName)
		if nb == x.BaseExpr && ni == x.Index {
			return x
		}
		cp := *x
		cp.BaseExpr = nb
		cp.Index = ni
		return &cp
	case *CallExpr:
		changed := false
		args := make([]CallArg, len(x.Args))
		for i, a := range x.Args {
			ne := rewriteShiftedQuantExpr(a.Expr, aionVar, delta, adjName)
			if ne != a.Expr {
				changed = true
			}
			args[i] = a
			args[i].Expr = ne
		}
		if !changed {
			return x
		}
		cp := *x
		cp.Args = args
		return &cp
	}
	return e
}

func (g *vipergen) findViperQuantTriggers(aionVar string, exprs ...Expr) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	var mentions func(e Expr) bool
	mentions = func(e Expr) bool {
		if e == nil {
			return false
		}
		switch x := e.(type) {
		case *IdentExpr:
			return x.Name == aionVar
		case *UnaryExpr:
			return mentions(x.X)
		case *BinaryExpr:
			return mentions(x.Left) || mentions(x.Right)
		case *FieldExpr:
			return mentions(x.X)
		case *IndexExpr:
			return mentions(x.BaseExpr) || mentions(x.Index)
		case *CallExpr:
			for _, a := range x.Args {
				if mentions(a.Expr) {
					return true
				}
			}
		}
		return false
	}
	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *IndexExpr:
			// Viper forbids arithmetic inside quantifier triggers (e.g. `xs[a + 1]` is rejected);
			// only emit direct variable-indexed triggers `xs[a]`!
			if id, isIdent := x.Index.(*IdentExpr); isIdent && id.Name == aionVar {
				var base string
				var baseTy TypeRef
				if x.BaseExpr != nil {
					base = g.specExpr(x.BaseExpr)
					baseTy = g.inferSpecExprType(x.BaseExpr)
				} else {
					base = g.specExpr(&IdentExpr{Name: x.Base})
					baseTy = g.inferSpecExprType(&IdentExpr{Name: x.Base})
				}
				idx := g.specExpr(x.Index)
				if baseTy.Name == "Map" {
					add(fmt.Sprintf("%s in domain(%s)", idx, base))
				} else {
					add(fmt.Sprintf("%s[%s]", base, idx))
				}
				return
			}
			walk(x.BaseExpr)
			walk(x.Index)
		case *CallExpr:
			if (x.Callee == "has" || x.Callee == "map_has" || x.Callee == "map_get") && len(x.Args) == 2 && mentions(x.Args[1].Expr) {
				add(fmt.Sprintf("%s in domain(%s)", g.specExpr(x.Args[1].Expr), g.specExpr(x.Args[0].Expr)))
				return
			}
			for _, a := range x.Args {
				walk(a.Expr)
			}
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *UnaryExpr:
			walk(x.X)
		case *FieldExpr:
			walk(x.X)
		}
	}
	for _, e := range exprs {
		walk(e)
	}
	return out
}

func (g *vipergen) specCallExpr(ex *CallExpr) string {
	switch ex.Callee {
	case "old":
		if len(ex.Args) == 1 {
			// Both halves of the entry state: `mut` values through their p_in copy, heap fields through old().
			savedOld := g.inOld
			g.inOld = true
			res := g.specExpr(ex.Args[0].Expr)
			g.inOld = savedOld
			if g.specTouchesHeap(ex.Args[0].Expr) {
				return fmt.Sprintf("old(%s)", res)
			}
			return res
		}
	case "unchanged":
		if len(ex.Args) == 1 {
			cur := g.specExpr(ex.Args[0].Expr)
			old := g.specCallExpr(&CallExpr{Callee: "old", Args: ex.Args, Span: ex.Span})
			return fmt.Sprintf("((%s) == (%s))", cur, old)
		}
	case "len":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("|%s|", g.specExpr(ex.Args[0].Expr))
		}
	case "cap":
		if len(ex.Args) == 1 {
			g.needCap = true
			g.capSpecID++
			return fmt.Sprintf("aionCap(%d, |%s|)", g.capSpecID, g.specExpr(ex.Args[0].Expr))
		}
	case "f64_is_nan":
		if len(ex.Args) == 1 {
			g.needFloat = true
			return fmt.Sprintf("fIsNaN(%s)", g.specExpr(ex.Args[0].Expr))
		}
	case "f64_is_inf":
		if len(ex.Args) == 1 {
			g.needFloat = true
			return fmt.Sprintf("fIsInf(%s)", g.specExpr(ex.Args[0].Expr))
		}
	case "has":
		if len(ex.Args) == 2 {
			return fmt.Sprintf("(%s in domain(%s))", g.specExpr(ex.Args[1].Expr), g.specExpr(ex.Args[0].Expr))
		}
	case "map_has":
		if len(ex.Args) == 2 {
			return fmt.Sprintf("(%s in domain(%s))", g.specExpr(ex.Args[1].Expr), g.specExpr(ex.Args[0].Expr))
		}
	case "map_get":
		if len(ex.Args) == 2 {
			return fmt.Sprintf("%s[%s]", g.specExpr(ex.Args[0].Expr), g.specExpr(ex.Args[1].Expr))
		}
	case "ite":
		if len(ex.Args) == 3 {
			tv, fv := g.specExpr(ex.Args[1].Expr), g.specExpr(ex.Args[2].Expr)
			tt, ft := g.inferSpecExprType(ex.Args[1].Expr), g.inferSpecExprType(ex.Args[2].Expr)
			if isViperFloatType(tt.Name) || isViperFloatType(ft.Name) {
				g.needFloat = true
				ty := viperUnifyFloat(tt.Name, ft.Name)
				tv = viperToFloat(tv, tt.Name, ty)
				fv = viperToFloat(fv, ft.Name, ty)
			}
			return fmt.Sprintf("((%s) ? (%s) : (%s))", g.specExpr(ex.Args[0].Expr), tv, fv)
		}
	case "is_nil":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("(%s == null)", g.specExpr(ex.Args[0].Expr))
		}
	case "str_eq":
		if len(ex.Args) == 2 {
			g.needStr = true
			return fmt.Sprintf("((%s) == (%s))", g.specExpr(ex.Args[0].Expr), g.specExpr(ex.Args[1].Expr))
		}
	case "str_cmp":
		if len(ex.Args) == 2 {
			g.needStr = true
			av := g.specExpr(ex.Args[0].Expr)
			bv := g.specExpr(ex.Args[1].Expr)
			return fmt.Sprintf("(((%s) == (%s)) ? 0 : (strLt(%s, %s) ? -1 : 1))", av, bv, av, bv)
		}
	case "str_concat":
		if len(ex.Args) == 2 {
			g.needStr = true
			return fmt.Sprintf("strCat(%s, %s)", g.specExpr(ex.Args[0].Expr), g.specExpr(ex.Args[1].Expr))
		}
	case "sha256_hex":
		if len(ex.Args) == 1 {
			g.needStr = true
			av := g.specExpr(ex.Args[0].Expr)
			sname := "__aion_sha256_hex"
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params:   []viperTypedParam{{name: "_s", vtype: "Seq[Int]"}},
				returns:  []viperTypedParam{{name: "_r", vtype: "Seq[Int]"}},
				ensures:  []string{"|result| == 64", "(forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> inU8(result[__ti]))"},
			})
			return fmt.Sprintf("%s(%s)", sname, av)
		}
	case "f32", "f64":
		if len(ex.Args) == 1 {
			g.needFloat = true
			av := g.specExpr(ex.Args[0].Expr)
			aty := g.inferSpecExprType(ex.Args[0].Expr)
			return viperToFloat(av, aty.Name, ex.Callee)
		}
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		if len(ex.Args) == 1 {
			av := g.specExpr(ex.Args[0].Expr)
			aty := g.inferSpecExprType(ex.Args[0].Expr)
			if isViperFloatType(aty.Name) {
				g.needFloat = true
				return fmt.Sprintf("%s(%s)", viperFloatToIntFn(ex.Callee), av)
			}
			if viperIsWideningIntCast(aty.Name, ex.Callee) {
				return av
			}
			g.needWrap = true
			return fmt.Sprintf("%s(%s)", viperIntWrapFn(ex.Callee), av)
		}
	case "owns", "reads", "ownsAll", "readsAll":
		// Pure value types don't need explicit heap permissions in native Viper mode;
		// keep `true` so migrated gnoprove specs remain valid without double-exhale!
		return "true"
	case "view":
		if len(ex.Args) == 1 {
			return g.specExpr(ex.Args[0].Expr)
		}
	case "wrap_add", "wrap_sub", "wrap_mul":
		if len(ex.Args) == 2 {
			g.needWrap = true
			op := "+"
			if ex.Callee == "wrap_sub" {
				op = "-"
			} else if ex.Callee == "wrap_mul" {
				op = "*"
			}
			return fmt.Sprintf("wrapI64((%s) %s (%s))", g.specExpr(ex.Args[0].Expr), op, g.specExpr(ex.Args[1].Expr))
		}
	}
	// Pure Aion function invoked inside a spec: emit pure Viper `pfn_<name>` summary!
	if fn, ok := g.funcs[ex.Callee]; ok {
		g.pureSpecFns[fn.Name] = fn
		args := make([]string, 0, len(ex.Args))
		var outerHops []persistentRefHop
		for i, a := range ex.Args {
			var av string
			if g.inSpec && !g.inRefPredDef {
				if raw, hops, pok := g.specPersistentRefChain(a.Expr); pok {
					outerHops = append(outerHops, hops...)
					av = raw
				}
			}
			if av == "" {
				av = g.specExpr(a.Expr)
			}
			if i < len(fn.Params) && isViperFloatType(fn.Params[i].Type.Name) {
				g.needFloat = true
				av = viperToFloat(av, g.inferSpecExprType(a.Expr).Name, fn.Params[i].Type.Name)
			}
			args = append(args, av)
		}
		callStr := fmt.Sprintf("pfn_%s(%s)", viperSanitizeRaw(fn.Name), strings.Join(args, ", "))
		if len(outerHops) > 0 {
			return wrapPersistentUnfolding(outerHops, callStr)
		}
		return callStr
	}
	return g.opaqueSpec()
}

// --- Scope, Type & Helper Utilities ---

func cloneBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

type persistentRefHop struct {
	refExpr  string
	structTy string
}

// specPersistentRefChain recognizes a non-empty chain of field accesses rooted at a
// persistent Ref[T] expression (e.g. `y.left`, `y.left.left`, `y.left.right`, `result.height`),
// returning the raw unfolded Viper field path and the outer-to-inner list of predicate hops
// that must be unfolded around any expression (including `pfn_*` calls!) that dereferences
// or requires predicate permission on the leaf.
func (g *vipergen) specPersistentRefChain(e Expr) (rawExpr string, hops []persistentRefHop, ok bool) {
	fe, isFE := e.(*FieldExpr)
	if !isFE {
		return "", nil, false
	}
	if parentRaw, parentHops, pok := g.specPersistentRefChain(fe.X); pok {
		parentTy := g.inferSpecExprType(fe.X)
		if parentTy.Name == "Ref" && g.persistentRefStructs[parentTy.DType] {
			if sd, okS := g.structs[parentTy.DType]; okS && g.refUsesPredicate(sd) {
				hops = append(parentHops, persistentRefHop{refExpr: parentRaw, structTy: parentTy.DType})
				rawExpr = fmt.Sprintf("%s.%s", parentRaw, viperHeapField(parentTy.DType, fe.Field))
				return rawExpr, hops, true
			}
		}
		return "", nil, false
	}
	baseTy := g.inferSpecExprType(fe.X)
	if baseTy.Name != "Ref" || !g.persistentRefStructs[baseTy.DType] {
		return "", nil, false
	}
	sd, okS := g.structs[baseTy.DType]
	if !okS || !g.refUsesPredicate(sd) {
		return "", nil, false
	}
	baseExpr := g.specExpr(fe.X)
	if id, isID := fe.X.(*IdentExpr); !(isID && g.refUnfoldedInScope[id.Name]) {
		hops = append(hops, persistentRefHop{refExpr: baseExpr, structTy: baseTy.DType})
	}
	rawExpr = fmt.Sprintf("%s.%s", baseExpr, viperHeapField(baseTy.DType, fe.Field))
	return rawExpr, hops, true
}

func wrapPersistentUnfolding(hops []persistentRefHop, inner string) string {
	seen := map[string]bool{}
	var uniq []persistentRefHop
	for _, h := range hops {
		key := h.structTy + "|" + h.refExpr
		if !seen[key] {
			seen[key] = true
			uniq = append(uniq, h)
		}
	}
	res := inner
	for i := len(uniq) - 1; i >= 0; i-- {
		h := uniq[i]
		res = fmt.Sprintf("(unfolding acc(%s(%s), wildcard) in (%s))", viperRefInvName(h.structTy), h.refExpr, res)
	}
	return res
}

func (g *vipergen) emitStrLitExpr(raw string) string {
	if len(raw) == 0 {
		return "Seq[Int]()"
	}
	if len(raw) == 1 {
		return fmt.Sprintf("Seq(%d)", raw[0])
	}
	if fn, ok := g.strLits[raw]; ok {
		return fn + "()"
	}
	fn := fmt.Sprintf("__aion_str_%d", len(g.strLitOrder))
	g.strLits[raw] = fn
	g.strLitOrder = append(g.strLitOrder, raw)
	return fn + "()"
}

func (g *vipergen) floatLitExpr(ex *FloatLitExpr) string {
	g.needFloat = true
	if ex.Val == 0 {
		if math.Signbit(ex.Val) {
			return "fNegZero()"
		}
		return "fZero()"
	}
	id, ok := g.fltLits[ex.Text]
	if !ok {
		id = len(g.fltLits) + 1
		g.fltLits[ex.Text] = id
	}
	return fmt.Sprintf("fLit(%d)", id)
}

func (g *vipergen) constValToViper(cv constVal) (string, TypeRef) {
	switch cv.kind {
	case ckInt:
		return strconv.FormatInt(cv.ival, 10), TypeRef{Name: "i64"}
	case ckBool:
		if cv.bval {
			return "true", TypeRef{Name: "bool"}
		}
		return "false", TypeRef{Name: "bool"}
	case ckStr:
		g.needStr = true
		return g.emitStrLitExpr(cv.sval), TypeRef{Name: "str"}
	case ckFloat:
		ex, ty := cv.toExpr(Span{}), viperFloatLitTy
		if ce, ok := ex.(*CallExpr); ok {
			ex, ty = ce.Args[0].Expr, ce.Callee
		}
		return viperToFloat(g.floatLitExpr(ex.(*FloatLitExpr)), viperFloatLitTy, ty), TypeRef{Name: ty}
	}
	return g.refuseExpr("constant of unknown kind"), TypeRef{Name: "i64"}
}

// refuse records that the current function (or the unit, outside any function) has no faithful
// translation. runViperBatch then reports it as dropped instead of verified.
func (g *vipergen) refuse(sp Span, reason string) {
	fn, file := g.curFnName(), g.curFnFile
	if g.curFn != nil && sp.Line <= 0 {
		sp = g.curFn.Span
	}
	g.curFnUnsupportedSp = true
	for _, s := range g.skippedFns {
		if s.Func == fn && s.Reason == reason {
			return
		}
	}
	g.skippedFns = append(g.skippedFns, ViperSkippedFn{Func: fn, Reason: reason, File: file, Line: sp.Line, Col: sp.Col})
}

// refuseExpr is refuse for a value position; the returned term only keeps the output well formed.
func (g *vipergen) refuseExpr(reason string) string { return g.refuseExprAt(Span{}, reason) }

func (g *vipergen) refuseExprAt(sp Span, reason string) string {
	g.refuse(sp, reason)
	return "0"
}

func (g *vipergen) pushScope() {
	g.scopes = append(g.scopes, map[string]viperVarEntry{})
}

func (g *vipergen) popScope() {
	if len(g.scopes) > 1 {
		g.scopes = g.scopes[:len(g.scopes)-1]
	}
}

func (g *vipergen) allocUniqueVName(base string) string {
	if !g.usedVNames[base] {
		g.usedVNames[base] = true
		return base
	}
	for i := 1; ; i++ {
		cand := fmt.Sprintf("%s_%d", base, i)
		if !g.usedVNames[cand] {
			g.usedVNames[cand] = true
			return cand
		}
	}
}

func (g *vipergen) declareLocal(aionName string, ty TypeRef) string {
	vn := g.allocUniqueVName(viperVarIdent(aionName))
	g.varToAion[vn] = aionName
	entry := viperVarEntry{
		aionName: aionName,
		vName:    vn,
		ty:       ty,
		isRef:    ty.Name == "Ref",
		refType:  ty.DType,
	}
	g.scopes[len(g.scopes)-1][aionName] = entry
	g.varTypes[aionName] = ty
	if entry.isRef {
		g.refVars[aionName] = entry.refType
	}
	return vn
}

func (g *vipergen) lookupVarEntry(aionName string) (viperVarEntry, bool) {
	for i := len(g.scopes) - 1; i >= 0; i-- {
		if e, ok := g.scopes[i][aionName]; ok {
			return e, true
		}
	}
	return viperVarEntry{}, false
}

func (g *vipergen) lookupVarVName(aionName string) string {
	if e, ok := g.lookupVarEntry(aionName); ok {
		return e.vName
	}
	return viperVarIdent(aionName)
}

func (g *vipergen) visibleVarsSorted() []viperVarEntry {
	seen := map[string]bool{}
	var out []viperVarEntry
	for i := len(g.scopes) - 1; i >= 0; i-- {
		for nm, e := range g.scopes[i] {
			if e.isTemp {
				continue
			}
			if !seen[nm] {
				seen[nm] = true
				out = append(out, e)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].vName < out[j].vName })
	return out
}

func (g *vipergen) paramSpecInName(aionName string) string {
	if inN, ok := g.mutParamIn[aionName]; ok {
		return inN
	}
	if e, ok := g.lookupVarEntry(aionName); ok {
		return e.vName
	}
	return viperVarIdent(aionName)
}

func (g *vipergen) freshTmp(prefix string) string {
	g.tmpCounter++
	return fmt.Sprintf("__%s_%d", prefix, g.tmpCounter)
}

func (g *vipergen) freshLabelID() int {
	g.labelCounter++
	return g.labelCounter
}

func (g *vipergen) curFnName() string {
	if g.curFn != nil {
		return g.curFn.Name
	}
	return ""
}

func (g *vipergen) markVprLine(buf *bytes.Buffer, section string, sp Span, kind, intTy string, node any) {
	g.markVprLineAt(buf, section, g.curFnFile, sp, kind, g.curFnName(), intTy, 0, node)
}

func (g *vipergen) markVprLineAt(buf *bytes.Buffer, section, file string, sp Span, kind, fnName, intTy string, invIdx int, node any) {
	if sp.Line <= 0 {
		return
	}
	if file == "" {
		file = g.rootFile
	}
	rawLine := bytes.Count(buf.Bytes(), []byte{'\n'}) + 1
	g.rawLocs = append(g.rawLocs, rawViperLocEntry{
		section: section,
		rawLine: rawLine,
		loc: ViperSourceLoc{
			File:    file,
			Line:    sp.Line,
			Col:     maxInt(1, sp.Col),
			EndCol:  sp.EndCol,
			Kind:    kind,
			Func:    fnName,
			IntType: intTy,
			InvIdx:  invIdx,
			ASTNode: node,
		},
	})
}

func (g *vipergen) exprType(e Expr) (TypeRef, bool) {
	if g.file != nil && g.file.ExprTypes != nil {
		if ty, ok := g.file.ExprTypes[e]; ok && ty.Name != "" {
			return ty, true
		}
	}
	return TypeRef{}, false
}

func (g *vipergen) exprTypeOrI64(e Expr) TypeRef {
	if ty, ok := g.exprType(e); ok {
		return ty
	}
	return TypeRef{Name: "i64"}
}

func (g *vipergen) resolvedIntType(e Expr, fallbacks ...TypeRef) string {
	if ty, ok := g.exprType(e); ok && isViperIntType(ty.Name) {
		return ty.Name
	}
	for _, fb := range fallbacks {
		if isViperIntType(fb.Name) {
			return fb.Name
		}
	}
	return "i64"
}

func (g *vipergen) ensureBoolExpr(expr string, ty TypeRef) string {
	if ty.Name == "bool" {
		return expr
	}
	return fmt.Sprintf("((%s) != 0)", expr)
}

func (g *vipergen) structFieldType(structName, fieldName string) TypeRef {
	if sd, ok := g.structs[structName]; ok {
		for _, fld := range sd.Fields {
			if fld.Name == fieldName {
				return fld.Type
			}
		}
	}
	return TypeRef{Name: "i64"}
}

func (g *vipergen) inferSpecExprType(e Expr) TypeRef {
	if id, ok := e.(*IdentExpr); ok && g.quantTypes != nil {
		if ty, ok2 := g.quantTypes[id.Name]; ok2 {
			return ty
		}
	}
	// The checker calls every float literal f32; keep literals adaptable so `x64 + 0.1` stays f64.
	switch x := e.(type) {
	case *FloatLitExpr:
		return TypeRef{Name: viperFloatLitTy}
	case *UnaryExpr:
		if x.Op == "-" {
			return g.inferSpecExprType(x.X)
		}
	case *BinaryExpr:
		if isFloatLit(x) {
			return TypeRef{Name: viperFloatLitTy}
		}
		if x.Op == "+" || x.Op == "-" || x.Op == "*" || x.Op == "/" {
			lt, rt := g.inferSpecExprType(x.Left), g.inferSpecExprType(x.Right)
			if isViperFloatType(lt.Name) || isViperFloatType(rt.Name) {
				return TypeRef{Name: viperUnifyFloat(lt.Name, rt.Name)}
			}
		}
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			return g.inferSpecExprType(x.Args[0].Expr)
		}
		if x.Callee == "ite" && len(x.Args) == 3 {
			lt, rt := g.inferSpecExprType(x.Args[1].Expr), g.inferSpecExprType(x.Args[2].Expr)
			if isViperFloatType(lt.Name) || isViperFloatType(rt.Name) {
				return TypeRef{Name: viperUnifyFloat(lt.Name, rt.Name)}
			}
		}
	}
	if ty, ok := g.exprType(e); ok {
		return ty
	}
	switch x := e.(type) {
	case *StrLitExpr:
		return TypeRef{Name: "str"}
	case *BoolLitExpr:
		return TypeRef{Name: "bool"}
	case *UnaryExpr:
		if x.Op == "!" {
			return TypeRef{Name: "bool"}
		}
		return g.inferSpecExprType(x.X)
	case *BinaryExpr:
		lt := g.inferSpecExprType(x.Left)
		rt := g.inferSpecExprType(x.Right)
		if x.Op == "+" && (lt.Name == "str" || rt.Name == "str") {
			return TypeRef{Name: "str"}
		}
	case *IdentExpr:
		if x.Name == "result" && g.curFn != nil && g.curFn.RetType.Name != "" {
			return g.curFn.RetType
		}
		if len(x.Name) >= 2 && x.Name[0] == 'r' && g.curFn != nil && len(g.curFn.RetTypes) > 0 {
			if idx, err := strconv.Atoi(x.Name[1:]); err == nil && idx >= 0 && idx < len(g.curFn.RetTypes) {
				return g.curFn.RetTypes[idx]
			}
		}
		if e2, ok := g.lookupVarEntry(x.Name); ok {
			return e2.ty
		}
		if ty, ok := g.varTypes[x.Name]; ok {
			return ty
		}
		if cv, ok := g.constVals[x.Name]; ok {
			switch cv.kind {
			case ckFloat:
				if cv.typ != "" {
					return TypeRef{Name: cv.typ}
				}
				return TypeRef{Name: viperFloatLitTy}
			case ckStr:
				return TypeRef{Name: "str"}
			case ckBool:
				return TypeRef{Name: "bool"}
			}
		}
	case *CallExpr:
		if x.Callee == "old" && len(x.Args) == 1 {
			return g.inferSpecExprType(x.Args[0].Expr)
		}
		if x.Callee == "f32" || x.Callee == "f64" {
			return TypeRef{Name: x.Callee}
		}
		if x.Callee == "sha256_hex" || x.Callee == "str_concat" || x.Callee == "bytes_to_str" {
			return TypeRef{Name: "str"}
		}
		if rc, ok := g.file.ResolvedCalls[x]; ok && rc != nil && rc.RetType.Name != "" {
			return rc.RetType
		}
		if fn, ok := g.funcs[x.Callee]; ok && fn != nil && fn.RetType.Name != "" {
			return fn.RetType
		}
	case *FieldExpr:
		bt := g.inferSpecExprType(x.X)
		if bt.Name == "Ref" {
			return g.structFieldType(bt.DType, x.Field)
		}
		return g.structFieldType(bt.Name, x.Field)
	case *IndexExpr:
		var bt TypeRef
		if x.BaseExpr != nil {
			bt = g.inferSpecExprType(x.BaseExpr)
		} else {
			bt = g.inferSpecExprType(&IdentExpr{Name: x.Base})
		}
		if bt.Name == "Map" {
			_, vt := g.mapKeyValTypeRefs(bt)
			return vt
		}
		if bt.Name == "Slice" {
			return g.sliceElemTypeRef(bt)
		}
		if bt.Name == "str" {
			return TypeRef{Name: "u8"}
		}
	}
	return TypeRef{Name: "i64"}
}

// specTouchesHeap reports whether a spec expression may read a Ref; unknown forms count as yes.
func (g *vipergen) specTouchesHeap(e Expr) bool {
	if e == nil {
		return false
	}
	if g.inferSpecExprType(e).Name == "Ref" {
		return true
	}
	switch x := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *NilLitExpr, *StrLitExpr:
		return false
	case *IdentExpr:
		_, ok := g.refVars[x.Name]
		return ok
	case *UnaryExpr:
		return g.specTouchesHeap(x.X)
	case *BinaryExpr:
		return g.specTouchesHeap(x.Left) || g.specTouchesHeap(x.Right)
	case *FieldExpr:
		return g.specTouchesHeap(x.X)
	case *IndexExpr:
		return g.specTouchesHeap(x.BaseExpr) || g.specTouchesHeap(x.Index)
	case *CallExpr:
		for _, a := range x.Args {
			if g.specTouchesHeap(a.Expr) {
				return true
			}
		}
		return false
	}
	return true
}
