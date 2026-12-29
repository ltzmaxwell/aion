package main

import (
	"bytes"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

func (g *cgen) expr(e Expr) (string, string) {
	if v, ok := g.pins[e]; ok {
		return v.c, v.ty
	}
	c, t := g.exprText(e)
	c = g.checkedValue(e, c, t)
	if len(c) > 2*maxCNesting && isScalarTy(t) && cNesting(c) > maxCNesting {
		v := g.stable(c, t)
		return v.c, v.ty
	}
	return c, t
}

// pathBase evaluates the base of a field access; the rule of a variable read in part is not checked.
func (g *cgen) pathBase(e Expr) (string, string) {
	switch e.(type) {
	case *IdentExpr, *FieldExpr:
		if _, pinned := g.pins[e]; !pinned {
			return g.exprText(e)
		}
	}
	return g.expr(e)
}

// maxCNesting is the bracket depth at which a number moves into a temporary; clang rejects
// more than 256 levels, and the surrounding statement adds some of its own.
const maxCNesting = 64

func cNesting(c string) int {
	depth, most := 0, 0
	for i := 0; i < len(c); i++ {
		switch c[i] {
		case '(', '{', '[':
			depth++
			most = max(most, depth)
		case ')', '}', ']':
			depth--
		}
	}
	return most
}

func isScalarTy(t string) bool {
	switch t {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool":
		return true
	}
	return false
}

func (g *cgen) exprText(e Expr) (string, string) {
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return fmt.Sprintf("%dULL", ex.UVal), "u64"
		}
		if ex.Val == -1<<63 {
			return "INT64_MIN", "i64"
		}
		return fmt.Sprintf("%dLL", ex.Val), "i64"
	case *FloatLitExpr:
		// The parser folds each minus into Text; C would read "--" as a decrement.
		return strings.ReplaceAll(ex.Text, "--", ""), "flit"
	case *BoolLitExpr:
		if ex.Val {
			return "1", "bool"
		}
		return "0", "bool"
	case *NilLitExpr:
		return "NULL", "nil"
	case *StrLitExpr:
		if strings.IndexByte(ex.Val, 0) >= 0 {
			return fmt.Sprintf("aion_str_litn(%s, %dLL)", cStrLit(ex.Val), len(ex.Val)), "str"
		}
		return fmt.Sprintf("aion_str_lit(%s)", cStrLit(ex.Val)), "str"
	case *IdentExpr:
		if v := g.find(ex.Name); v != nil {
			if g.usePre && g.paramVars[ex.Name] == v {
				return "_pre_" + ex.Name, v.ty
			}
			if v.okVar != "" {
				g.preCheck(fmt.Sprintf("if (AION_UNLIKELY(!%s)) aion_fail(AION_MSG_UNINIT_ENUM);", v.okVar))
			}
			if isStructPtr(v.ty) {
				return v.value(), "struct:" + strings.TrimPrefix(v.ty, "structptr:")
			}
			return v.ref(), v.ty
		}
		if fn, ok := g.funcs[ex.Name]; ok {
			fnTy := g.fnValTyOfDecl(fn)
			return fmt.Sprintf("((%s){ aion_fnwrap_%s, NULL, NULL, NULL })", fnCType(fnTy), mangleIdent(fn.Name)), fnTy
		}
		g.unknownVar(ex.Span, "variable", ex.Name)
		return "0", "i64"
	case *FnLitExpr:
		cid, ok := g.closID[ex]
		if !ok {
			g.fail(ex.Span, "internal: missing lowered FnMeaning for a closure")
		}
		fnTy := g.fnValTyOfLit(ex)
		cname := fnCType(fnTy)
		if len(ex.Captures) == 0 {
			return fmt.Sprintf("((%s){ aion_clos_fn_%d, NULL, NULL, NULL })", cname, cid), fnTy
		}
		hasByRef := false
		for _, capInfo := range ex.Captures {
			if capInfo.ByRef {
				hasByRef = true
			}
		}
		if hasByRef {
			g.tempSeq++
			envVar := fmt.Sprintf("_senv_%d", g.tempSeq)
			var inits []string
			var rcFields []rcTemp
			for _, capInfo := range ex.Captures {
				v := g.find(capInfo.Name)
				if v == nil {
					g.unknownVar(ex.Span, "captured variable", capInfo.Name)
					return "0", "i64"
				}
				src := v.value()
				if capInfo.ByRef {
					src = v.addr()
				} else {
					g.captureRule(ex, v)
					cty := g.valTy(capInfo.Ty)
					if g.isManagedRC(cty) {
						rcFields = append(rcFields, rcTemp{name: envVar + "." + cIdent(capInfo.Name), ty: cty})
					}
				}
				inits = append(inits, fmt.Sprintf(".%s = %s", cIdent(capInfo.Name), src))
			}
			fmt.Fprintf(&g.stmtPre, "AionClosEnv_%d %s = { %s };\n", cid, envVar, strings.Join(inits, ", "))
			for _, rf := range rcFields {
				fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(rf.name, rf.ty))
				if len(g.scopes) > 0 {
					sc := g.scopes[len(g.scopes)-1]
					sc.ownedRC = append(sc.ownedRC, rf)
				}
			}
			return fmt.Sprintf("((%s){ aion_clos_fn_%d, (void*)&%s, NULL, NULL })", cname, cid, envVar), fnTy
		}
		var cargs []string
		for _, capInfo := range ex.Captures {
			v := g.find(capInfo.Name)
			if v == nil {
				g.unknownVar(ex.Span, "captured variable", capInfo.Name)
				return "0", "i64"
			}
			g.captureRule(ex, v)
			cargs = append(cargs, v.value())
		}
		return g.hoistTemp(fmt.Sprintf("aion_clos_new_%d(%s)", cid, strings.Join(cargs, ", ")), fnTy), fnTy
	case *UnaryExpr:
		c, t := g.expr(ex.X)
		if ex.Op == "!" {
			return fmt.Sprintf("(!(%s))", g.val(c, t, t)), "bool"
		}
		am := g.meaning.Arith[ex]
		if am == nil {
			g.fail(ex.Span, "internal: missing lowered meaning for unary %q", ex.Op)
			return fmt.Sprintf("(-(%s))", c), t
		}
		switch am.Mode {
		case ArithExact:
			c, t, _ = g.wideBinary("-", "0", "i64", c, t)
			return c, t
		case ArithChecked:
			ty := am.IntType
			if isIntType(t) && ty != t {
				g.fail(ex.Span, "internal: lowered unary %q type %q disagrees with %q", ex.Op, ty, t)
			}
			if g.cabiSafePre {
				return fmt.Sprintf("aion_cabi_chk_neg_%s(%s, &_cabi_pre_trap)", ty, g.val(c, t, ty)), ty
			}
			if isSignedIntType(ty) {
				if am.AllChecksProven() {
					if g.elisions != nil {
						g.elisions.Stats.OverflowElided++
					}
					return fmt.Sprintf("((%s)(-(%s)))", cType(ty), g.val(c, t, ty)), ty
				}
				if g.elisions != nil {
					g.elisions.Stats.OverflowKept++
				}
			}
			return fmt.Sprintf("aion_neg_%s(%s)", ty, g.val(c, t, ty)), ty
		default:
			return fmt.Sprintf("(-(%s))", c), t
		}
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, ok2 := g.enums[id.Name]; ok2 {
				for i, v := range ed.Variants {
					if v.Name == ex.Field {
						return fmt.Sprintf("((AionEnum_%s){.tag = %d})", ed.Name, i), "enum:" + ed.Name
					}
				}
			}
		}
		xc, xt := g.pathBase(ex.X)
		if id, ok := ex.X.(*IdentExpr); ok {
			if v := g.find(id.Name); v != nil && isStructPtr(v.ty) && xc == v.value() {
				xc, xt = v.ref(), v.ty
			}
		}
		if strings.HasPrefix(xt, "structptr:") {
			sn := strings.TrimPrefix(xt, "structptr:")
			return fmt.Sprintf("(%s->%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
		}
		if strings.HasPrefix(xt, "ref:") {
			sn := strings.TrimPrefix(xt, "ref:")
			rm := g.meaning.Refs[ex]
			if (rm != nil && rm.IsMutRef) || g.canElideBorrowCheckOnRefParam(ex) {
				if rm != nil && rm.NilCheck != nil && rm.NilCheck.IsProven() {
					if g.elisions != nil {
						g.elisions.Stats.NonNullElided++
					}
					return fmt.Sprintf("(%s->%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
				}
				if g.elisions != nil {
					g.elisions.Stats.NonNullKept++
				}
				return fmt.Sprintf("(((AionStruct_%s*)aion_ref_nonnull(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
			}
			return fmt.Sprintf("(((AionStruct_%s*)aion_ref_rd(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
		}
		if strings.HasPrefix(xt, "struct:") {
			sn := strings.TrimPrefix(xt, "struct:")
			return fmt.Sprintf("(%s.%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field)
		}
		g.fail(ex.Span, "field access %q on non-struct type %q", ex.Field, xt)
		return "0", "i64"
	case *SliceExpr:
		base := &IdentExpr{Name: ex.Base, Span: ex.Span}
		defer g.pinPlaceRead(base, ex.Lo, ex.Hi)()
		bref, bt := g.expr(base)
		lo := "0LL"
		if ex.Lo != nil {
			lc, lt := g.expr(ex.Lo)
			g.tempSeq++
			loTmp := fmt.Sprintf("_slo_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", loTmp, g.val(lc, lt, "i64"))
			lo = loTmp
		}
		hi := ""
		if ex.Hi != nil {
			hc, ht := g.expr(ex.Hi)
			g.tempSeq++
			hiTmp := fmt.Sprintf("_shi_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", hiTmp, g.val(hc, ht, "i64"))
			hi = hiTmp
		} else if bt == "str" {
			hi = fmt.Sprintf("((%s).len)", bref)
		} else if n, _, ok := arrayValTyParts(bt); ok {
			hi = fmt.Sprintf("INT64_C(%d)", n)
		} else {
			hi = fmt.Sprintf("((%s) != NULL ? (%s)->len : 0LL)", bref, bref)
		}
		if bt == "str" {
			return g.hoistTemp(fmt.Sprintf("aion_str_slice(%s, %s, %s)", bref, lo, hi), "str"), "str"
		}
		if strings.HasPrefix(bt, "slice:") {
			return g.hoistTemp(fmt.Sprintf("%s_subslice(%s, %s, %s)", cType(bt), bref, lo, hi), bt), bt
		}
		if _, et, ok := arrayValTyParts(bt); ok {
			sliceTy := g.sliceValTyOfElem(et)
			return g.hoistTemp(fmt.Sprintf("%s_slice(%s, %s, %s)", arrCType(bt), bref, lo, hi), sliceTy), sliceTy
		}
		g.fail(ex.Span, "cannot slice %q of type %q", ex.Base, bt)
		return "0", "i64"
	case *StructLitExpr:
		sd, ok := g.structs[ex.TypeName]
		if !ok {
			g.fail(ex.Span, "unknown struct type %q", ex.TypeName)
			return "0", "i64"
		}
		var vals []Expr
		for _, fld := range ex.Fields {
			vals = append(vals, fld.Value)
		}
		defer g.pinExprs(vals...)()
		var inits []string
		provided := map[string]bool{}
		for i, fld := range ex.Fields {
			fname := fld.Name
			if fname == "" && i < len(sd.Fields) {
				fname = sd.Fields[i].Name
			}
			provided[fname] = true
			vc, vt := g.expr(fld.Value)
			ft := g.fieldValTy(ex.TypeName, fname)
			inits = append(inits, fmt.Sprintf(".%s = %s", cIdent(fname), g.coerce(vc, vt, ft)))
		}
		for _, fld := range sd.Fields {
			if !provided[fld.Name] {
				ft := g.valTy(fld.Type)
				if z := g.zeroInitFieldExpr(ft); z != "" {
					inits = append(inits, fmt.Sprintf(".%s = %s", cIdent(fld.Name), z))
				}
			}
		}
		lit := fmt.Sprintf("(AionStruct_%s){%s}", ex.TypeName, strings.Join(inits, ", "))
		if len(inits) == 0 {
			lit = fmt.Sprintf("(AionStruct_%s){0}", ex.TypeName)
		}
		return g.checkedLit(ex, sd, provided, lit), "struct:" + ex.TypeName
	case *IndexExpr:
		var bc, bt string
		base := ex.BaseExpr
		if base == nil {
			base = &IdentExpr{Name: ex.Base, Span: ex.Span}
		}
		defer g.pinPlaceRead(base, ex.Index)()
		if ex.BaseExpr != nil {
			bc, bt = g.expr(base)
			if g.isManagedRC(bt) {
				g.tempSeq++
				btmp := fmt.Sprintf("_ib_%d", g.tempSeq)
				fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n%s;\n", cType(bt), btmp, bc, g.rcInc(btmp, bt))
				g.stmtTemps = append(g.stmtTemps, rcTemp{name: btmp, ty: bt})
				bc = btmp
			}
		} else {
			bc, bt = g.expr(base)
		}
		if bt == "str" {
			ic, it := g.expr(ex.Index)
			idxExpr := g.val(ic, it, "i64")
			if _, isId := ex.Index.(*IdentExpr); !isId {
				if _, isLit := ex.Index.(*IntLitExpr); !isLit {
					g.tempSeq++
					ixTmp := fmt.Sprintf("_ix_%d", g.tempSeq)
					fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", ixTmp, idxExpr)
					idxExpr = ixTmp
				}
			}
			im := g.meaning.Indexes[ex]
			if im == nil || im.Check == nil {
				g.fail(ex.Span, "internal: missing lowered str bounds check")
				return "0", "i64"
			}
			if g.cabiSafePre {
				return fmt.Sprintf("aion_cabi_str_byte(%s, %s, &_cabi_pre_trap)", bc, idxExpr), "i64"
			}
			if im.Check.IsProven() {
				if g.elisions != nil {
					g.elisions.Stats.BoundsElided++
				}
				return fmt.Sprintf("aion_str_byte_unchecked(%s, %s)", bc, idxExpr), "i64"
			}
			if g.elisions != nil {
				g.elisions.Stats.BoundsKept++
			}
			return fmt.Sprintf("aion_str_byte(%s, %s)", bc, idxExpr), "i64"
		}
		if strings.HasPrefix(bt, "slice:") {
			ic, it := g.expr(ex.Index)
			idxExpr := g.val(ic, it, "i64")
			if _, isId := ex.Index.(*IdentExpr); !isId {
				if _, isLit := ex.Index.(*IntLitExpr); !isLit {
					g.tempSeq++
					ixTmp := fmt.Sprintf("_ix_%d", g.tempSeq)
					fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", ixTmp, idxExpr)
					idxExpr = ixTmp
				}
			}
			im := g.meaning.Indexes[ex]
			if im == nil || im.Check == nil {
				g.fail(ex.Span, "internal: missing lowered slice bounds check")
				return "0", "i64"
			}
			if g.cabiSafePre {
				et := g.sliceElemValTy(bt)
				return fmt.Sprintf("((%s) != NULL && (%s) >= 0 && (%s) < (%s)->len ? (%s)->data[(%s)] : (_cabi_pre_trap = 1, %s))",
					bc, idxExpr, idxExpr, bc, bc, idxExpr, g.zeroExprFor(et)), et
			}
			elided := im.Check.IsProven()
			if g.elisions != nil {
				if elided {
					g.elisions.Stats.BoundsElided++
				} else {
					g.elisions.Stats.BoundsKept++
				}
			}
			getFn := "_get"
			if elided {
				getFn = "_get_unchecked"
			}
			return fmt.Sprintf("%s%s(%s, %s)", cType(bt), getFn, bc, idxExpr), g.sliceElemValTy(bt)
		}
		if n, et, ok := arrayValTyParts(bt); ok {
			ic, it := g.expr(ex.Index)
			idxExpr := g.val(ic, it, "i64")
			if _, isId := ex.Index.(*IdentExpr); !isId {
				if _, isLit := ex.Index.(*IntLitExpr); !isLit {
					g.tempSeq++
					ixTmp := fmt.Sprintf("_ix_%d", g.tempSeq)
					fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", ixTmp, idxExpr)
					idxExpr = ixTmp
				}
			}
			im := g.meaning.Indexes[ex]
			if im == nil || im.Check == nil {
				g.fail(ex.Span, "internal: missing lowered array bounds check")
				return "0", "i64"
			}
			if g.cabiSafePre {
				if n == 0 {
					return fmt.Sprintf("(_cabi_pre_trap = 1, %s)", g.zeroExprFor(et)), et
				}
				return fmt.Sprintf("((%s) >= 0 && (%s) < %d ? ((%s).data[(%s)]) : (_cabi_pre_trap = 1, %s))",
					idxExpr, idxExpr, n, bc, idxExpr, g.zeroExprFor(et)), et
			}
			elided := im.Check.IsProven()
			if g.elisions != nil {
				if elided {
					g.elisions.Stats.BoundsElided++
				} else {
					g.elisions.Stats.BoundsKept++
				}
			}
			if n == 0 {
				return fmt.Sprintf("(aion_arr_chk(%s, 0), %s)", idxExpr, g.zeroExprFor(et)), et
			}
			if elided {
				return fmt.Sprintf("((%s).data[%s])", bc, idxExpr), et
			}
			return fmt.Sprintf("((%s).data[aion_arr_chk(%s, %d)])", bc, idxExpr, n), et
		}
		g.fail(ex.Span, "cannot index expression of type %q", bt)
		return "0", "i64"
	case *BinaryExpr:
		if ex.Op == "&&" || ex.Op == "||" || ex.Op == "==>" {
			lc, _ := g.expr(ex.Left)
			rc := g.lazyBool(func() string { c, _ := g.expr(ex.Right); return c })
			if ex.Op == "==>" {
				return fmt.Sprintf("(!(%s) || (%s))", lc, rc), "bool"
			}
			return fmt.Sprintf("((%s) %s (%s))", lc, ex.Op, rc), "bool"
		}
		first, second := ex.inOrder()
		defer g.pinExprs(*first, *second)()
		lc, lt := g.expr(ex.Left)
		rc, rt := g.expr(ex.Right)
		if am := g.meaning.Arith[ex]; am != nil && am.Mode == ArithExact {
			if c, t, ok := g.wideBinary(ex.Op, lc, lt, rc, rt); ok {
				return c, t
			}
		}
		if (lt == "nil" || rt == "nil") && (ex.Op == "==" || ex.Op == "!=") {
			part := func(c, t string) string {
				switch {
				case strings.HasPrefix(t, "fn:"):
					return "(" + c + ").fn"
				case strings.HasPrefix(t, "iface:"):
					return "(" + c + ").vt"
				}
				return c
			}
			lc, rc = part(lc, lt), part(rc, rt)
			return fmt.Sprintf("((%s) %s (%s))", lc, ex.Op, rc), "bool"
		}
		if strings.HasPrefix(lt, "struct:") && lt == rt && (ex.Op == "==" || ex.Op == "!=") {
			return fmt.Sprintf("(%s(%s, %s) %s 1)", g.structEq(lt), lc, rc, ex.Op), "bool"
		}
		if strings.HasPrefix(lt, "arr:") && lt == rt && (ex.Op == "==" || ex.Op == "!=") {
			return fmt.Sprintf("(%s(%s, %s) %s 1)", g.arrayEq(lt), lc, rc, ex.Op), "bool"
		}
		if lt == "str" && rt == "str" {
			switch ex.Op {
			case "+":
				return g.hoistTemp(fmt.Sprintf("aion_str_concat(%s, %s)", lc, rc), "str"), "str"
			case "==":
				return fmt.Sprintf("(aion_str_eq_s(%s, %s) != 0)", lc, rc), "bool"
			case "!=":
				return fmt.Sprintf("(aion_str_eq_s(%s, %s) == 0)", lc, rc), "bool"
			}
		}
		switch ex.Op {
		case "+", "-", "*", "/", "%":
			am := g.meaning.Arith[ex]
			if am == nil {
				g.fail(ex.Span, "internal: missing lowered meaning for binary %q", ex.Op)
				return "0", "i64"
			}
			ty := am.IntType
			if expected := resolveBinArithType(ex.Op, ex.Left, ex.Right, lt, rt); expected != ty {
				g.fail(ex.Span, "internal: lowered binary %q type %q disagrees with %q", ex.Op, ty, expected)
			}
			if ty == "flit" {
				return fmt.Sprintf("(%s %s %s)", lc, ex.Op, rc), "flit"
			}
			if am.Mode == ArithChecked {
				lv, rv := g.val(lc, lt, ty), g.val(rc, rt, ty)
				opName := map[string]string{"+": "add", "-": "sub", "*": "mul", "/": "div", "%": "mod"}[ex.Op]
				if g.cabiSafePre {
					return fmt.Sprintf("aion_cabi_chk_%s_%s(%s, %s, &_cabi_pre_trap)", opName, ty, lv, rv), ty
				}
				if ex.Op == "/" || ex.Op == "%" {
					if am.AllChecksProven() {
						if g.elisions != nil {
							g.elisions.Stats.DivModElided++
						}
						return fmt.Sprintf("((%s)((%s) %s (%s)))", cType(ty), lv, ex.Op, rv), ty
					}
					if g.elisions != nil {
						g.elisions.Stats.DivModKept++
					}
				} else {
					if am.AllChecksProven() {
						if g.elisions != nil {
							g.elisions.Stats.OverflowElided++
						}
						return fmt.Sprintf("((%s)((%s) %s (%s)))", cType(ty), lv, ex.Op, rv), ty
					}
					if g.elisions != nil {
						g.elisions.Stats.OverflowKept++
					}
				}
				return fmt.Sprintf("aion_%s_%s(%s, %s)", opName, ty, lv, rv), ty
			}
			return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, ty), ex.Op, g.val(rc, rt, ty)), ty
		case "&", "|", "^":
			ty := bitType(ex.Op, ex.Left, ex.Right, lt, rt)
			return fmt.Sprintf("((%s)(%s %s %s))", cType(ty), g.val(lc, lt, ty), ex.Op, g.val(rc, rt, ty)), ty
		case "<<", ">>":
			am := g.meaning.Arith[ex]
			if am == nil {
				g.fail(ex.Span, "internal: missing lowered meaning for shift %q", ex.Op)
				return "0", "i64"
			}
			if (lt == "u64") != (am.LeftType == "u64") {
				g.fail(ex.Span, "internal: lowered shift %q left type %q disagrees with %q", ex.Op, am.LeftType, lt)
			}
			fnOp := "shl"
			if ex.Op == ">>" {
				fnOp = "shr"
			}
			if am.LeftType == "u64" {
				if am.RightType == "u64" {
					if g.cabiSafePre {
						return fmt.Sprintf("aion_cabi_%s_u64(%s, %s, &_cabi_pre_trap)", fnOp, g.val(lc, lt, "u64"), g.val(rc, rt, "u64")), "u64"
					}
					return fmt.Sprintf("aion_%s_u64(%s, %s)", fnOp, g.val(lc, lt, "u64"), g.val(rc, rt, "u64")), "u64"
				}
				if g.cabiSafePre {
					return fmt.Sprintf("aion_cabi_%s_u64_s(%s, %s, &_cabi_pre_trap)", fnOp, g.val(lc, lt, "u64"), g.val(rc, rt, "i64")), "u64"
				}
				return fmt.Sprintf("aion_%s_u64_s(%s, %s)", fnOp, g.val(lc, lt, "u64"), g.val(rc, rt, "i64")), "u64"
			}
			ty := bitType(ex.Op, ex.Left, ex.Right, lt, rt)
			if g.cabiSafePre {
				return fmt.Sprintf("((%s)aion_cabi_%s_i64(%s, %s, &_cabi_pre_trap))", cType(ty), fnOp, g.val(lc, lt, "i64"), g.val(rc, rt, "i64")), ty
			}
			return fmt.Sprintf("((%s)aion_%s_i64(%s, %s))", cType(ty), fnOp, g.val(lc, lt, "i64"), g.val(rc, rt, "i64")), ty
		case "&&", "||":
			return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, lt), ex.Op, g.val(rc, rt, rt)), "bool"
		default:
			return g.compare(ex.Op, ex.Left, lc, lt, ex.Right, rc, rt), "bool"
		}
	case *CallExpr:
		return g.call(ex)
	}
	return "0", "i64"
}

// compare is `left op right` for two values that are not text; lc and rc are their C text.
func (g *cgen) compare(op string, left Expr, lc, lt string, right Expr, rc, rt string) string {
	ty := unify(lt, rt)
	if ty == "flit" {
		ty = "f64"
	}
	if isIntType(lt) && isFloatTy(rt) {
		return g.cmpIntFloat(left, lc, lt, op, rc)
	}
	if isFloatTy(lt) && isIntType(rt) {
		return g.cmpIntFloat(right, rc, rt, flipCmp(op), lc)
	}
	// Exact mathematical comparison when mixing u64 with any signed/narrow int or literal:
	// never cast uint64_t down to signed int64_t (which wraps u64 >= 2^63 negative!).
	if lt == "u64" || rt == "u64" {
		if lt == "u64" && rt == "u64" {
			return fmt.Sprintf("((uint64_t)(%s) %s (uint64_t)(%s))", lc, op, rc)
		}
		if lt == "u64" && isIntType(rt) {
			if lit, ok := right.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 {
				return fmt.Sprintf("((uint64_t)(%s) %s (uint64_t)(%dULL))", lc, op, lit.Val)
			}
			if rt == "u8" || rt == "u16" || rt == "u32" {
				return fmt.Sprintf("((uint64_t)(%s) %s (uint64_t)(%s))", lc, op, rc)
			}
			uTmp := g.hoistTemp(g.val(lc, lt, "u64"), "u64")
			sTmp := g.hoistTemp(g.val(rc, rt, "i64"), "i64")
			switch op {
			case "==":
				return fmt.Sprintf("((%s) >= 0 && (%s) == (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case "!=":
				return fmt.Sprintf("((%s) < 0 || (%s) != (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case "<":
				return fmt.Sprintf("((%s) > 0 && (%s) < (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case "<=":
				return fmt.Sprintf("((%s) >= 0 && (%s) <= (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case ">":
				return fmt.Sprintf("((%s) < 0 || (%s) > (uint64_t)(%s))", sTmp, uTmp, sTmp)
			case ">=":
				return fmt.Sprintf("((%s) <= 0 || (%s) >= (uint64_t)(%s))", sTmp, uTmp, sTmp)
			}
		}
		if rt == "u64" && isIntType(lt) {
			if lit, ok := left.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 {
				return fmt.Sprintf("((uint64_t)(%dULL) %s (uint64_t)(%s))", lit.Val, op, rc)
			}
			if lt == "u8" || lt == "u16" || lt == "u32" {
				return fmt.Sprintf("((uint64_t)(%s) %s (uint64_t)(%s))", lc, op, rc)
			}
			sTmp := g.hoistTemp(g.val(lc, lt, "i64"), "i64")
			uTmp := g.hoistTemp(g.val(rc, rt, "u64"), "u64")
			switch op {
			case "==":
				return fmt.Sprintf("((%s) >= 0 && (uint64_t)(%s) == (%s))", sTmp, sTmp, uTmp)
			case "!=":
				return fmt.Sprintf("((%s) < 0 || (uint64_t)(%s) != (%s))", sTmp, sTmp, uTmp)
			case "<":
				return fmt.Sprintf("((%s) < 0 || (uint64_t)(%s) < (%s))", sTmp, sTmp, uTmp)
			case "<=":
				return fmt.Sprintf("((%s) <= 0 || (uint64_t)(%s) <= (%s))", sTmp, sTmp, uTmp)
			case ">":
				return fmt.Sprintf("((%s) > 0 && (uint64_t)(%s) > (%s))", sTmp, sTmp, uTmp)
			case ">=":
				return fmt.Sprintf("((%s) >= 0 && (uint64_t)(%s) >= (%s))", sTmp, sTmp, uTmp)
			}
		}
	}
	return fmt.Sprintf("(%s %s %s)", g.val(lc, lt, ty), op, g.val(rc, rt, ty))
}

// cmpIntFloat compares an integer with a float by their exact values.
func (g *cgen) cmpIntFloat(e Expr, n, ty, op, f string) string {
	if f64Holds(e, ty) {
		return fmt.Sprintf("((double)(%s) %s (double)(%s))", n, op, f)
	}
	if ty != "u64" {
		ty = "i64"
	}
	return fmt.Sprintf("(aion_cmp_%s_f64(%s, (double)(%s)) %s 0)", ty, n, f, op)
}

// f64Holds reports whether every value of the integer e of type ty is exact as an f64.
func f64Holds(e Expr, ty string) bool {
	if lit, ok := e.(*IntLitExpr); ok {
		n := big.NewInt(lit.Val)
		if lit.Unsigned {
			n.SetUint64(lit.UVal)
		}
		return floatHolds(n, "f64")
	}
	return intBits(ty) <= 32
}

// flipCmp is the comparison that holds for (b, a) when op holds for (a, b).
func flipCmp(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	case ">=":
		return "<="
	}
	return op
}

// lazyBool emits a condition whose own temporaries are created and released only when C reaches it.
func (g *cgen) lazyBool(emit func() string) string {
	savedPre, savedTemps := g.stmtPre.String(), g.stmtTemps
	g.stmtPre.Reset()
	g.stmtTemps = nil
	c := emit()
	pre, temps := g.stmtPre.String(), g.stmtTemps
	g.stmtPre.Reset()
	g.stmtPre.WriteString(savedPre)
	g.stmtTemps = savedTemps
	if pre == "" && len(temps) == 0 {
		return c
	}
	var sb strings.Builder
	sb.WriteString("({ ")
	sb.WriteString(pre)
	g.tempSeq++
	rv := fmt.Sprintf("_sc_%d", g.tempSeq)
	fmt.Fprintf(&sb, "int %s = ((%s) != 0); ", rv, c)
	for i := len(temps) - 1; i >= 0; i-- {
		fmt.Fprintf(&sb, "%s; ", g.rcDec(temps[i].name, temps[i].ty))
	}
	fmt.Fprintf(&sb, "%s; })", rv)
	return sb.String()
}

// zeroLiteral builds `zero[T]()` with proper RC-managed allocation hoisting and 0 leaks.
func (g *cgen) zeroLiteral(ex *CallExpr) (string, string) {
	ty := g.valTy(*ex.MakeType)
	if z := g.zeroInitFieldExpr(ty); z != "" {
		return z, ty
	}
	return g.zeroExprFor(ty), ty
}

// arrayLiteral builds `[N]T{a, b}` (or `[N]T{}`), element by element, from left to right.
func (g *cgen) arrayLiteral(ex *CallExpr) (string, string) {
	at := g.valTy(*ex.MakeType)
	n, et, _ := arrayValTyParts(at)
	cname := arrCType(at)
	if len(ex.Args) == 0 || n == 0 {
		if g.isManagedRC(at) {
			return g.hoistTemp(fmt.Sprintf("%s_zero()", cname), at), at
		}
		return fmt.Sprintf("%s_zero()", cname), at
	}
	g.tempSeq++
	name := fmt.Sprintf("_arr_%d", g.tempSeq)
	fmt.Fprintf(&g.stmtPre, "%s %s = {0};\n", cname, name)
	if g.isManagedRC(at) {
		g.stmtTemps = append(g.stmtTemps, rcTemp{name: name, ty: at})
	}
	managedElem := g.isManagedRC(et)
	for i, a := range ex.Args {
		vc, vt := g.expr(a.Expr)
		v := g.coerce(vc, vt, et)
		fmt.Fprintf(&g.stmtPre, "%s.data[%d] = %s;\n", name, i, v)
		if managedElem {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(fmt.Sprintf("%s.data[%d]", name, i), et))
		}
	}
	return name, at
}

// sliceLiteral builds `[]T{a, b}`, element by element, from left to right.
func (g *cgen) sliceLiteral(ex *CallExpr) (string, string) {
	st := g.valTy(*ex.MakeType)
	et := g.sliceElemValTy(st)
	plain := scalarType(et) || isFloatType(et)
	n := 0
	if plain {
		n = len(ex.Args)
	}
	s := g.hoistTemp(fmt.Sprintf("%s_new(%d)", cType(st), n), st)
	if plain && n > 8 && !slices.ContainsFunc(ex.Args, func(a CallArg) bool { return !numberLit(a.Expr) }) {
		vals := make([]string, n) // one copy: a statement for each is slow to compile
		for i, a := range ex.Args {
			vc, vt := g.expr(a.Expr)
			vals[i] = g.coerce(vc, vt, et)
		}
		fmt.Fprintf(&g.stmtPre, "{ static const %s all[] = {%s}; memcpy(%s->data, all, sizeof all); }\n", cType(et), strings.Join(vals, ", "), s)
		return s, st
	}
	for i, a := range ex.Args {
		vc, vt := g.expr(a.Expr)
		v := g.coerce(vc, vt, et)
		if plain {
			fmt.Fprintf(&g.stmtPre, "%s->data[%d] = %s;\n", s, i, v)
		} else {
			fmt.Fprintf(&g.stmtPre, "%s_push(%s, %s);\n", cType(st), s, v)
		}
	}
	return s, st
}

// numberLit reports whether e is a written number or bool, perhaps with a minus.
func numberLit(e Expr) bool {
	if u, ok := e.(*UnaryExpr); ok && u.Op == "-" {
		e = u.X
	}
	switch e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr:
		return true
	}
	return false
}

// isBuiltinCall reports whether callee reaches the language's own function: a local
// function value or a user function of the same name wins over it.
func (g *cgen) isBuiltinCall(callee string) bool {
	return g.localFn(callee) == nil && g.funcs[callee] == nil
}

func (g *cgen) call(ex *CallExpr) (string, string) {
	if v := g.localFn(ex.Callee); v != nil {
		return g.callFnValue(ex, v.ty)
	}
	if fn := g.funcs[ex.Callee]; fn != nil {
		return g.callUser(fn, ex)
	}
	if unpin := g.pinBuiltinArgs(ex); unpin != nil {
		defer unpin()
	}
	argv := func(i int) (string, string) { return g.expr(ex.Args[i].Expr) }
	unary := func() (string, string) {
		if len(ex.Args) != 1 {
			g.fail(ex.Span, "%s expects 1 argument", ex.Callee)
			return "0", "i64"
		}
		return argv(0)
	}
	if strings.HasPrefix(ex.Callee, "make_slice_") {
		dt := strings.TrimPrefix(ex.Callee, "make_slice_")
		st := g.sliceValTyFromDType(dt)
		if ex.MakeType != nil && ex.MakeType.Name == "Slice" {
			st = g.valTy(*ex.MakeType)
		}
		c, t := unary()
		n := g.val(c, t, "i64")
		if et := g.sliceElemValTy(st); g.valTyHasZero(et) && g.holdsRule(et) {
			n = g.plainTemp(n, "i64")
			g.checkedZero(ex, et, n+" > 0")
		}
		return g.hoistTemp(fmt.Sprintf("%s_new(%s)", cType(st), n), st), st
	}
	madeTy := func(kind, callee string) string {
		if ex.MakeType != nil {
			return g.valTy(*ex.MakeType)
		}
		return kind + strings.TrimPrefix(ex.Callee, callee)
	}
	if strings.HasPrefix(ex.Callee, "make_map:") {
		mt := madeTy("map:", "make_map:")
		return g.hoistTemp(fmt.Sprintf("%s_new()", cType(mt)), mt), mt
	}
	if strings.HasPrefix(ex.Callee, "make_chan:") {
		cht := madeTy("chan:", "make_chan:")
		capExpr := "0LL"
		if len(ex.Args) >= 1 {
			cc, ct := argv(0)
			capExpr = g.val(cc, ct, "i64")
		}
		return g.hoistTemp(fmt.Sprintf("%s_new(%s)", chanCType(cht), capExpr), cht), cht
	}
	if strings.HasPrefix(ex.Callee, "make_mutex:") {
		mut := madeTy("mutex:", "make_mutex:")
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(mut, "mutex:"))
		initExpr := g.zeroExprFor(elemTy)
		if len(ex.Args) >= 1 {
			vc, vt := argv(0)
			initExpr = g.coerce(vc, vt, elemTy)
		} else {
			g.checkedZero(ex, elemTy, "")
		}
		return g.hoistTemp(fmt.Sprintf("%s_new(%s)", mutexCType(mut), initExpr), mut), mut
	}
	if c, t, ok := g.emitSqliteBuiltinCall(ex, argv); ok {
		return c, t
	}
	switch ex.Callee {
	case "new":
		vc, vt := unary()
		if !strings.HasPrefix(vt, "struct:") {
			g.fail(ex.Span, "new(...) expects a struct literal, got %q", vt)
			return "NULL", "nil"
		}
		sn := strings.TrimPrefix(vt, "struct:")
		return g.hoistTemp(fmt.Sprintf("aion_ref_%s_new(%s)", sn, vc), "ref:"+sn), "ref:" + sn
	case sliceLit:
		return g.sliceLiteral(ex)
	case arrayLit:
		return g.arrayLiteral(ex)
	case zeroBuiltin:
		return g.zeroLiteral(ex)
	case weakNew:
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_weak_new((void*)(%s))", c), "weak"), "weak"
	case weakGet:
		c, _ := argv(0)
		_, rt := argv(1)
		return g.hoistTemp(fmt.Sprintf("(%s)aion_weak_get(%s)", cType(rt), c), rt), rt
	case "is_nil":
		c, _ := unary()
		return fmt.Sprintf("((%s) == NULL)", c), "bool"
	case "str_cmp":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_cmp expects 2 arguments")
			return "0LL", "i64"
		}
		ac, _ := argv(0)
		bc, _ := argv(1)
		return fmt.Sprintf("((int64_t)aion_str_cmp(%s, %s))", ac, bc), "i64"
	case "rsqrt", "sqrt":
		c, t := unary()
		if t == "f64" {
			if ex.Callee == "rsqrt" {
				return fmt.Sprintf("(1.0 / sqrt(%s))", c), "f64"
			}
			return fmt.Sprintf("sqrt(%s)", c), "f64"
		}
		if ex.Callee == "rsqrt" {
			return fmt.Sprintf("(1.0f / sqrtf(%s))", g.val(c, t, "f32")), "f32"
		}
		return fmt.Sprintf("sqrtf(%s)", g.val(c, t, "f32")), "f32"
	case "exp", "log", "cos", "sin":
		c, t := unary()
		if t == "f64" {
			return fmt.Sprintf("%s(%s)", ex.Callee, c), "f64"
		}
		return fmt.Sprintf("%sf(%s)", ex.Callee, g.val(c, t, "f32")), "f32"
	case "pow":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "pow expects 2 arguments")
			return "0", "f32"
		}
		ac, at := argv(0)
		bc, bt := argv(1)
		if at == "f64" || bt == "f64" {
			return fmt.Sprintf("pow(%s, %s)", g.val(ac, at, "f64"), g.val(bc, bt, "f64")), "f64"
		}
		return fmt.Sprintf("powf(%s, %s)", g.val(ac, at, "f32"), g.val(bc, bt, "f32")), "f32"
	case "f32", "f64", "i64", "i8", "i16", "i32", "u8", "u16", "u32", "u64":
		c, t := unary()
		cm := g.meaning.Casts[ex]
		if cm == nil {
			g.fail(ex.Span, "internal: missing lowered cast meaning for %s", ex.Callee)
			return g.val(c, t, ex.Callee), ex.Callee
		}
		switch cm.Mode {
		case CastExactFit:
			return fmt.Sprintf("((%s)%s)", cType(cm.DstType), g.fromWide(c, cm.DstType)), cm.DstType
		case CastFloatToIntZero:
			if t == "f32" {
				return fmt.Sprintf("aion_f32_to_%s(%s)", cm.DstType, c), cm.DstType
			}
			return fmt.Sprintf("aion_f64_to_%s((double)(%s))", cm.DstType, c), cm.DstType
		default:
			return g.val(c, t, cm.DstType), cm.DstType
		}
	case "f32_to_bits":
		c, t := unary()
		return fmt.Sprintf("aion_f32_to_bits(%s)", g.val(c, t, "f32")), "i64"
	case "f32_from_bits":
		c, t := unary()
		return fmt.Sprintf("aion_f32_from_bits(%s)", g.val(c, t, "i64")), "f32"
	case "f64_to_bits":
		c, t := unary()
		return fmt.Sprintf("aion_f64_to_bits(%s)", g.val(c, t, "f64")), "i64"
	case "f64_from_bits":
		c, t := unary()
		return fmt.Sprintf("aion_f64_from_bits(%s)", g.val(c, t, "i64")), "f64"
	case "f64_to_str":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_f64_to_str(%s)", g.val(c, t, "f64")), "str"), "str"
	case "str_to_f64":
		c, t := unary()
		return fmt.Sprintf("aion_str_to_f64(%s)", g.val(c, t, "str")), "f64"
	case "f64_is_nan":
		c, t := unary()
		return fmt.Sprintf("aion_f64_is_nan(%s)", g.val(c, t, "f64")), "bool"
	case "f64_is_inf":
		c, t := unary()
		return fmt.Sprintf("aion_f64_is_inf(%s)", g.val(c, t, "f64")), "bool"
	case "f64_nan":
		return "aion_f64_nan()", "f64"
	case "f64_inf":
		c, t := unary()
		return fmt.Sprintf("aion_f64_inf(%s)", g.val(c, t, "i64")), "f64"
	case "print_f64":
		c, t := unary()
		return fmt.Sprintf("(printf(\"%%.17g\", %s), 0LL)", g.val(c, t, "f64")), "i64"
	case "args_len":
		return "aion_args_len()", "i64"
	case "args_get":
		c, t := unary()
		return fmt.Sprintf("aion_str_lit(aion_args_get(%s))", g.val(c, t, "i64")), "str"
	case "str_eq":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_eq expects 2 arguments")
			return "0", "bool"
		}
		ac, _ := argv(0)
		bc, _ := argv(1)
		return fmt.Sprintf("aion_str_eq_s(%s, %s)", ac, bc), "bool"
	case "str_concat":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_concat expects 2 arguments")
			return "aion_str_lit(\"\")", "str"
		}
		ac, _ := argv(0)
		bc, _ := argv(1)
		return g.hoistTemp(fmt.Sprintf("aion_str_concat(%s, %s)", ac, bc), "str"), "str"
	case "str_slice":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "str_slice expects (s, lo, hi)")
			return "aion_str_lit(\"\")", "str"
		}
		sc, _ := argv(0)
		lc, lt := argv(1)
		hc, ht := argv(2)
		return g.hoistTemp(fmt.Sprintf("aion_str_slice(%s, %s, %s)", sc, g.val(lc, lt, "i64"), g.val(hc, ht, "i64")), "str"), "str"
	case "str_find":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_find expects (s, sub)")
			return "-1LL", "i64"
		}
		sc, _ := argv(0)
		subc, _ := argv(1)
		return fmt.Sprintf("aion_str_find(%s, %s)", sc, subc), "i64"
	case "str_byte":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "str_byte expects (s, i)")
			return "0LL", "i64"
		}
		sc, _ := argv(0)
		ic, it := argv(1)
		if g.cabiSafePre {
			return fmt.Sprintf("aion_cabi_str_byte(%s, %s, &_cabi_pre_trap)", sc, g.val(ic, it, "i64")), "i64"
		}
		return fmt.Sprintf("aion_str_byte(%s, %s)", sc, g.val(ic, it, "i64")), "i64"
	case "i64_to_str":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_i64_to_str(%s)", g.val(c, t, "i64")), "str"), "str"
	case "str_to_i64":
		c, _ := unary()
		return fmt.Sprintf("aion_str_to_i64(%s)", c), "i64"
	case "str_to_bytes":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_str_to_bytes(%s)", c), "slice:u8"), "slice:u8"
	case "bytes_to_str":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_bytes_to_str(%s)", c), "str"), "str"
	case "len":
		c, t := unary()
		switch {
		case t == "str":
			return fmt.Sprintf("(%s).len", c), "i64"
		case strings.HasPrefix(t, "arr:"):
			n, _, _ := arrayValTyParts(t)
			return fmt.Sprintf("((void)(%s), INT64_C(%d))", c, n), "i64"
		case strings.HasPrefix(t, "slice:"), strings.HasPrefix(t, "map:"):
			return fmt.Sprintf("({ %s _lv = (%s); _lv != NULL ? _lv->len : 0LL; })", cType(t), c), "i64"
		default:
			g.fail(ex.Span, "len() unsupported on type %q", t)
			return "0LL", "i64"
		}
	case "cap":
		c, t := unary()
		return fmt.Sprintf("({ %s _cv = (%s); _cv == NULL ? 0LL : _cv->cap < 0 ? _cv->len : _cv->cap; })", cType(t), c), "i64"
	case "sha256_hex":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_sha256_hex(%s)", c), "str"), "str"
	case "ed25519_pubkey":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_ed25519_pubkey(%s)", c), "str"), "str"
	case "ed25519_sign":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "ed25519_sign expects (seed_hex, msg)")
			return "aion_str_lit(\"\")", "str"
		}
		sc, _ := argv(0)
		mc, _ := argv(1)
		return g.hoistTemp(fmt.Sprintf("aion_ed25519_sign(%s, %s)", sc, mc), "str"), "str"
	case "ed25519_verify":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "ed25519_verify expects (pub_hex, msg, sig_hex)")
			return "0", "bool"
		}
		pc, _ := argv(0)
		mc, _ := argv(1)
		sigc, _ := argv(2)
		return fmt.Sprintf("aion_ed25519_verify(%s, %s, %s)", pc, mc, sigc), "bool"
	case "idmap_new":
		return g.hoistTemp("AionIdMap_new()", "idmap"), "idmap"
	case "idmap_len":
		mc, _ := unary()
		return fmt.Sprintf("AionIdMap_len(%s)", mc), "i64"
	case "idmap_put":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "idmap_put expects (mut IdMap, Ref[T], i64)")
			return "0LL", "i64"
		}
		// Key and value are evaluated before CoW, as in map_set.
		kc, kct := argv(1)
		if !strings.HasPrefix(kct, "ref:") {
			g.fail(ex.Span, "idmap_put key must be Ref[T], got %q", kct)
			return "0LL", "i64"
		}
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "void* %s = (void*)(%s);\n", ktmp, kc)
		vc, vct := argv(2)
		g.tempSeq++
		vtmp := fmt.Sprintf("_mv_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", vtmp, g.val(vc, vct, "i64"))
		var mc, addr, ty string
		var ok bool
		near := g.collectAround(func() { addr, ty, ok = g.lvalueAddr(ex.Args[0].Expr) })
		if ok && ty == "idmap" {
			mc = fmt.Sprintf("AionIdMap_cow(%s)", addr)
		} else {
			mc, _ = argv(0)
		}
		return g.afterBuiltin(ex, fmt.Sprintf("AionIdMap_put(%s, %s, aion_ref_%s_dec_void, %s)", mc, ktmp, strings.TrimPrefix(kct, "ref:"), vtmp), near), "i64"
	case "make_map_str_i64":
		return g.hoistTemp("AionMapStrI64_new()", "map:str:i64"), "map:str:i64"
	case "make_map_str_str":
		return g.hoistTemp("AionMapStrStr_new()", "map:str:str"), "map:str:str"
	case "map_set":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "map_set expects (mut map, key, val)")
			return "0LL", "i64"
		}
		// Evaluate key and value strictly BEFORE CoW on the map so mutating the map inside
		// key/value subexpressions cannot UAF the CoW handle.
		kc, kct := argv(1)
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		keep := kct == "str" || strings.HasPrefix(kct, "struct:")
		if keep {
			fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kct), ktmp, kc)
			if g.isManagedRC(kct) {
				fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ktmp, kct))
				g.stmtTemps = append(g.stmtTemps, rcTemp{name: ktmp, ty: kct})
			}
			kc = ktmp
		}
		vc, vct := argv(2)
		var mc, mt, addr, ty string
		var ok bool
		near := g.collectAround(func() { addr, ty, ok = g.lvalueAddr(ex.Args[0].Expr) })
		if ok && strings.HasPrefix(ty, "map:") {
			mt = ty
			mc = fmt.Sprintf("%s_cow(%s)", cType(mt), addr)
		} else {
			mc, mt = argv(0)
		}
		if !strings.HasPrefix(mt, "map:") {
			g.fail(ex.Span, "map_set unsupported on %q", mt)
			return "0LL", "i64"
		}
		kt, vt := g.mapKeyValTy(mt)
		kval := g.val(kc, kct, kt)
		if !keep {
			fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kt), ktmp, kval)
			kval = ktmp
		}
		g.tempSeq++
		vtmp := fmt.Sprintf("_mv_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(vt), vtmp, g.coerce(vc, vct, vt))
		if g.isManagedRC(vt) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(vtmp, vt))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: vtmp, ty: vt})
		}
		return g.afterBuiltin(ex, fmt.Sprintf("%s_set(%s, %s, %s)", cType(mt), mc, kval, vtmp), near), "i64"
	case "map_get":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "map_get expects (map, key)")
			return "0LL", "i64"
		}
		kc, kct := argv(1)
		mc, mt := argv(0)
		if !strings.HasPrefix(mt, "map:") {
			g.fail(ex.Span, "map_get unsupported on %q", mt)
			return "0LL", "i64"
		}
		kt, vt := g.mapKeyValTy(mt)
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kt), ktmp, g.val(kc, kct, kt))
		if g.isManagedRC(kt) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ktmp, kt))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: ktmp, ty: kt})
		}
		res := fmt.Sprintf("%s_get(%s, %s)", cType(mt), mc, ktmp)
		if g.valTyHasZero(vt) {
			return g.checkedResult(ex, res, vt), vt
		}
		return res, vt
	case "map_has":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "map_has expects (map, key)")
			return "0", "bool"
		}
		kc, kct := argv(1)
		mc, mt := argv(0)
		kt, _ := g.mapKeyValTy(mt)
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kt), ktmp, g.val(kc, kct, kt))
		if g.isManagedRC(kt) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ktmp, kt))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: ktmp, ty: kt})
		}
		return fmt.Sprintf("%s_has(%s, %s)", cType(mt), mc, ktmp), "bool"
	case "map_del":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "map_del expects (mut map, key)")
			return "0LL", "i64"
		}
		kc, kct := argv(1)
		var mc, mt, addr, ty string
		var ok bool
		near := g.collectAround(func() { addr, ty, ok = g.lvalueAddr(ex.Args[0].Expr) })
		if ok && strings.HasPrefix(ty, "map:") {
			mt = ty
			mc = fmt.Sprintf("%s_cow(%s)", cType(mt), addr)
		} else {
			mc, mt = argv(0)
		}
		kt, _ := g.mapKeyValTy(mt)
		g.tempSeq++
		ktmp := fmt.Sprintf("_mk_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(kt), ktmp, g.val(kc, kct, kt))
		if g.isManagedRC(kt) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ktmp, kt))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: ktmp, ty: kt})
		}
		return g.afterBuiltin(ex, fmt.Sprintf("%s_del(%s, %s)", cType(mt), mc, ktmp), near), "i64"
	case "map_keys":
		mc, mt := unary()
		kt, _ := g.mapKeyValTy(mt)
		kslice := keySliceTy(kt)
		return g.hoistTemp(fmt.Sprintf("%s_keys(%s)", cType(mt), mc), kslice), kslice
	case "flush_stdout":
		return "aion_flush_stdout()", "i64"
	case "tcp_listen":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_listen(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_listen_addr":
		hc, _ := argv(0)
		pc, pt := argv(1)
		return fmt.Sprintf("aion_tcp_listen_addr(%s, %s)", hc, g.val(pc, pt, "i64")), "i64"
	case "tcp_port":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_port(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_peer_addr":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_tcp_peer_addr(%s)", g.val(c, t, "i64")), "str"), "str"
	case "tcp_accept":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_accept(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_read":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "tcp_read expects (fd, max_bytes)")
			return "aion_str_lit(\"\")", "str"
		}
		fc, ft := argv(0)
		mc, mt := argv(1)
		return g.hoistTemp(fmt.Sprintf("aion_tcp_read(%s, %s)", g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "str"), "str"
	case "tcp_write":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "tcp_write expects (fd, data)")
			return "0LL", "i64"
		}
		fc, ft := argv(0)
		dc, _ := argv(1)
		return fmt.Sprintf("aion_tcp_write(%s, %s)", g.val(fc, ft, "i64"), dc), "i64"
	case "tcp_close":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_close(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_shutdown":
		c, t := unary()
		return fmt.Sprintf("aion_tcp_shutdown(%s)", g.val(c, t, "i64")), "i64"
	case "tcp_connect":
		hc, _ := argv(0)
		pc, pt := argv(1)
		return fmt.Sprintf("aion_tcp_connect(%s, %s)", hc, g.val(pc, pt, "i64")), "i64"
	case "tcp_connect_timeout":
		hc, _ := argv(0)
		pc, pt := argv(1)
		mc, mt := argv(2)
		return fmt.Sprintf("aion_tcp_connect_timeout(%s, %s, %s)", hc, g.val(pc, pt, "i64"), g.val(mc, mt, "i64")), "i64"
	case "tcp_set_timeout":
		fc, ft := argv(0)
		mc, mt := argv(1)
		return fmt.Sprintf("aion_tcp_set_timeout(%s, %s)", g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "i64"
	case "tcp_accept_timeout":
		fc, ft := argv(0)
		mc, mt := argv(1)
		return fmt.Sprintf("aion_tcp_accept_timeout(%s, %s)", g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "i64"
	case "proof_assert", "unfold", "fold":
		return "0LL", "i64"
	case "declassify":
		if len(ex.Args) == 1 {
			return g.expr(ex.Args[0].Expr)
		}
		return "0LL", "i64"
	case "old":
		savedPre := g.usePre
		g.usePre = true
		c, t := g.expr(ex.Args[0].Expr)
		g.usePre = savedPre
		return c, t
	case "time_ms":
		return "aion_time_ms()", "i64"
	case "sleep_ms":
		c, t := unary()
		return fmt.Sprintf("aion_sleep_ms(%s)", g.val(c, t, "i64")), "i64"
	case "mutex_new":
		return "aion_mutex_new()", "i64"
	case "mutex_lock":
		c, t := unary()
		return fmt.Sprintf("aion_mutex_lock(%s)", g.val(c, t, "i64")), "i64"
	case "mutex_unlock":
		c, t := unary()
		return fmt.Sprintf("aion_mutex_unlock(%s)", g.val(c, t, "i64")), "i64"
	case "mutex_free":
		c, t := unary()
		return fmt.Sprintf("aion_mutex_free(%s)", g.val(c, t, "i64")), "i64"
	case "chan_new":
		c, t := unary()
		return fmt.Sprintf("aion_chan_new(%s)", g.val(c, t, "i64")), "i64"
	case "chan_send_str":
		cc, ct := argv(0)
		mc, _ := argv(1)
		return fmt.Sprintf("aion_chan_send_str(%s, %s)", g.val(cc, ct, "i64"), mc), "i64"
	case "chan_recv_str":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_chan_recv_str(%s)", g.val(c, t, "i64")), "str"), "str"
	case "chan_send", "chan_try_send":
		cc, ct := argv(0)
		if !strings.HasPrefix(ct, "chan:") {
			g.fail(ex.Span, "%s requires Chan[T], got %q", ex.Callee, ct)
			return "-1LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(ct, "chan:"))
		vc, vt := argv(1)
		return fmt.Sprintf("%s_%s(%s, %s)", chanCType(ct), strings.TrimPrefix(ex.Callee, "chan_"), cc, g.coerce(vc, vt, elemTy)), "i64"
	case "chan_recv", "chan_try_recv":
		cc, ct := argv(0)
		if !strings.HasPrefix(ct, "chan:") {
			g.fail(ex.Span, "%s requires Chan[T], got %q", ex.Callee, ct)
			return "0LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(ct, "chan:"))
		resExpr := fmt.Sprintf("%s_%s(%s).r0", chanCType(ct), strings.TrimPrefix(ex.Callee, "chan_"), cc)
		if g.isManagedRC(elemTy) {
			resExpr = g.hoistTemp(resExpr, elemTy)
		}
		return g.checkedResult(ex, resExpr, elemTy), elemTy
	case "chan_recv_timeout":
		cc, ct := argv(0)
		if !strings.HasPrefix(ct, "chan:") {
			g.fail(ex.Span, "chan_recv_timeout requires Chan[T], got %q", ct)
			return "0LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(ct, "chan:"))
		tc, tt := argv(1)
		resExpr := fmt.Sprintf("%s_recv_timeout(%s, %s).r0", chanCType(ct), cc, g.val(tc, tt, "i64"))
		if g.isManagedRC(elemTy) {
			resExpr = g.hoistTemp(resExpr, elemTy)
		}
		return g.checkedResult(ex, resExpr, elemTy), elemTy
	case "chan_len":
		cc, ct := argv(0)
		if !strings.HasPrefix(ct, "chan:") {
			g.fail(ex.Span, "chan_len requires Chan[T], got %q", ct)
			return "0LL", "i64"
		}
		return fmt.Sprintf("%s_len(%s)", chanCType(ct), cc), "i64"
	case "chan_select":
		tc, tt := argv(0)
		var hdrs []string
		for i := 1; i < len(ex.Args); i++ {
			cc, ct := argv(i)
			if !strings.HasPrefix(ct, "chan:") {
				g.fail(ex.Args[i].Span, "chan_select arg %d requires Chan[T], got %q", i, ct)
				return "-1LL", "i64"
			}
			hdrs = append(hdrs, fmt.Sprintf("&(%s)->hdr", cc))
		}
		g.tempSeq++
		arrName := fmt.Sprintf("_sel_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "AionChanHeader* %s[] = { %s };\n", arrName, strings.Join(hdrs, ", "))
		return fmt.Sprintf("aion_chan_select_hdrs(%s, %dLL, %s)", g.val(tc, tt, "i64"), len(hdrs), arrName), "i64"
	case "mutex_get":
		mc, mt := argv(0)
		if !strings.HasPrefix(mt, "mutex:") {
			g.fail(ex.Span, "mutex_get requires Mutex[T], got %q", mt)
			return "0LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(mt, "mutex:"))
		resExpr := fmt.Sprintf("%s_get(%s)", mutexCType(mt), mc)
		if g.isManagedRC(elemTy) {
			resExpr = g.hoistTemp(resExpr, elemTy)
		}
		return g.checkedResult(ex, resExpr, elemTy), elemTy
	case "mutex_set":
		mc, mt := argv(0)
		if !strings.HasPrefix(mt, "mutex:") {
			g.fail(ex.Span, "mutex_set requires Mutex[T], got %q", mt)
			return "-1LL", "i64"
		}
		elemTy := g.elemValTyFromKey(strings.TrimPrefix(mt, "mutex:"))
		vc, vt := argv(1)
		return fmt.Sprintf("%s_set(%s, %s)", mutexCType(mt), mc, g.coerce(vc, vt, elemTy)), "i64"
	case "chan_close":
		c, t := unary()
		if strings.HasPrefix(t, "chan:") {
			return fmt.Sprintf("%s_close(%s)", chanCType(t), c), "i64"
		}
		return fmt.Sprintf("aion_chan_close(%s)", g.val(c, t, "i64")), "i64"
	case "chan_free":
		c, t := unary()
		return fmt.Sprintf("aion_chan_free(%s)", g.val(c, t, "i64")), "i64"
	case "thread_spawn":
		fc, ft := argv(0)
		g.tempSeq++
		tmp := fmt.Sprintf("_thr_%d", g.tempSeq)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\nif (%s.fn == NULL) %s;\n", cType(ft), tmp, fc, tmp, formatCheckFailC(CheckNilFunc))
		return fmt.Sprintf("aion_thread_spawn(%s.fn, %s.env, %s.inc, %s.dec)", tmp, tmp, tmp, tmp), "i64"
	case "thread_join":
		c, t := unary()
		return fmt.Sprintf("aion_thread_join(%s)", g.val(c, t, "i64")), "i64"
	case "file_open":
		pc, _ := argv(0)
		mc, mt := argv(1)
		return fmt.Sprintf("aion_file_open(%s, %s)", pc, g.val(mc, mt, "i64")), "i64"
	case "file_pread":
		fc, ft := argv(0)
		oc, ot := argv(1)
		nc, nt := argv(2)
		return g.hoistTemp(fmt.Sprintf("aion_file_pread(%s, %s, %s)", g.val(fc, ft, "i64"), g.val(oc, ot, "i64"), g.val(nc, nt, "i64")), "slice:u8"), "slice:u8"
	case "file_pwrite":
		fc, ft := argv(0)
		oc, ot := argv(1)
		dc, _ := argv(2)
		return fmt.Sprintf("aion_file_pwrite(%s, %s, %s)", g.val(fc, ft, "i64"), g.val(oc, ot, "i64"), dc), "i64"
	case "file_fsync":
		c, t := unary()
		return fmt.Sprintf("aion_file_fsync(%s)", g.val(c, t, "i64")), "i64"
	case "file_size":
		c, t := unary()
		return fmt.Sprintf("aion_file_size(%s)", g.val(c, t, "i64")), "i64"
	case "file_close":
		c, t := unary()
		return fmt.Sprintf("aion_file_close(%s)", g.val(c, t, "i64")), "i64"
	case "file_exists":
		c, _ := unary()
		return fmt.Sprintf("aion_file_exists(%s)", c), "bool"
	case "file_rename":
		a, _ := argv(0)
		b, _ := argv(1)
		return fmt.Sprintf("aion_file_rename(%s, %s)", a, b), "i64"
	case "file_remove":
		c, _ := unary()
		return fmt.Sprintf("aion_file_remove(%s)", c), "i64"
	case "dir_mkdir_all":
		c, _ := unary()
		return fmt.Sprintf("aion_dir_mkdir_all(%s)", c), "i64"
	case "env_get":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_env_get(%s)", c), "str"), "str"
	case "env_has":
		c, _ := unary()
		return fmt.Sprintf("aion_env_has(%s)", c), "bool"
	case "sig_trap_shutdown":
		return "aion_sig_trap_shutdown()", "i64"
	case "sig_shutdown_requested":
		return "aion_sig_shutdown_requested()", "bool"
	case "csprng_bytes":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("aion_csprng_bytes(%s)", g.val(c, t, "i64")), "slice:u8"), "slice:u8"
	case "dir_list":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_dir_list(%s)", c), "slice:str"), "slice:str"
	case "file_read_text":
		c, _ := unary()
		return g.hoistTemp(fmt.Sprintf("aion_file_read_text(%s)", c), "str"), "str"
	case "file_append_line":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "file_append_line expects (path, line)")
			return "0LL", "i64"
		}
		pc, _ := argv(0)
		lc, _ := argv(1)
		return fmt.Sprintf("aion_file_append_line(%s, %s)", pc, lc), "i64"
	case "make_slice_u8":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("AionSliceU8_new(%s)", g.val(c, t, "i64")), "slice:u8"), "slice:u8"
	case "make_slice_i64":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("AionSliceI64_new(%s)", g.val(c, t, "i64")), "slice:i64"), "slice:i64"
	case "make_slice_f32":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("AionSliceF32_new(%s)", g.val(c, t, "i64")), "slice:f32"), "slice:f32"
	case "make_slice_str":
		c, t := unary()
		return g.hoistTemp(fmt.Sprintf("AionSliceStr_new(%s)", g.val(c, t, "i64")), "slice:str"), "slice:str"
	case "push":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "push expects (mut slice, val)")
			return "0LL", "i64"
		}
		// Sequence value evaluation strictly BEFORE CoW on the slice so mutating the slice inside
		// the pushed expression cannot UAF the CoW handle.
		vc, vt := argv(1)
		var sc, st, addr, ty string
		var ok bool
		near := g.collectAround(func() { addr, ty, ok = g.lvalueAddr(ex.Args[0].Expr) })
		if ok && strings.HasPrefix(ty, "slice:") {
			st = ty
			sc = fmt.Sprintf("%s_cow(%s)", cType(st), addr)
		} else {
			sc, st = argv(0)
		}
		if !strings.HasPrefix(st, "slice:") {
			g.fail(ex.Span, "push expects a slice, got %q", st)
			return "0LL", "i64"
		}
		g.tempSeq++
		ptmp := fmt.Sprintf("_pv_%d", g.tempSeq)
		if st == "slice:u8" {
			fmt.Fprintf(&g.stmtPre, "uint8_t %s = (uint8_t)%s;\n", ptmp, g.val(vc, vt, "i64"))
			return g.afterBuiltin(ex, fmt.Sprintf("AionSliceU8_push(%s, %s)", sc, ptmp), near), "i64"
		}
		et := g.sliceElemValTy(st)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(et), ptmp, g.coerce(vc, vt, et))
		if g.isManagedRC(et) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ptmp, et))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: ptmp, ty: et})
		}
		return g.afterBuiltin(ex, fmt.Sprintf("%s_push(%s, %s)", cType(st), sc, ptmp), near), "i64"
	case "append":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "append expects (slice, val)")
			return "NULL", "slice:i64"
		}
		// Evaluate appended element strictly BEFORE loading the slice handle so
		// `ys := append(xs, replace(mut xs))` cannot read a freed handle.
		vc, vt := argv(1)
		sc, st := argv(0)
		if !strings.HasPrefix(st, "slice:") {
			g.fail(ex.Span, "append expects a slice, got %q", st)
			return "NULL", "slice:i64"
		}
		g.tempSeq++
		atmp := fmt.Sprintf("_av_%d", g.tempSeq)
		if st == "slice:u8" {
			fmt.Fprintf(&g.stmtPre, "uint8_t %s = (uint8_t)%s;\n", atmp, g.val(vc, vt, "i64"))
			return g.hoistTemp(fmt.Sprintf("AionSliceU8_append(%s, %s)", sc, atmp), st), st
		}
		et := g.sliceElemValTy(st)
		fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(et), atmp, g.coerce(vc, vt, et))
		if g.isManagedRC(et) {
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(atmp, et))
			g.stmtTemps = append(g.stmtTemps, rcTemp{name: atmp, ty: et})
		}
		return g.hoistTemp(fmt.Sprintf("%s_append(%s, %s)", cType(st), sc, atmp), st), st
	case "wrap_add", "wrap_sub", "wrap_mul":
		if len(ex.Args) != 2 {
			g.fail(ex.Span, "%s expects 2 arguments", ex.Callee)
			return "0LL", "i64"
		}
		if am := g.meaning.Arith[ex]; am == nil || am.Mode != ArithWrapping {
			g.fail(ex.Span, "internal: missing lowered wrapping meaning for %s", ex.Callee)
		}
		ac, at := argv(0)
		bc, bt := argv(1)
		return fmt.Sprintf("aion_%s_i64(%s, %s)", ex.Callee, g.val(ac, at, "i64"), g.val(bc, bt, "i64")), "i64"
	case "assert":
		cm := g.meaning.Calls[ex]
		if cm == nil || cm.AssertCheck == nil {
			g.fail(ex.Span, "internal: missing lowered assert check")
			return "0", "i64"
		}
		if len(ex.Args) == 1 {
			cc, _ := g.expr(ex.Args[0].Expr)
			return fmt.Sprintf("((%s) ? 0LL : (%s, 0LL))", cc, formatCheckFailC(cm.AssertCheck.Kind, ex.Span.Line)), "i64"
		}
		if len(ex.Args) == 2 {
			cc, _ := g.expr(ex.Args[0].Expr)
			mc, _ := g.expr(ex.Args[1].Expr)
			return fmt.Sprintf("((%s) ? 0LL : (aion_fail((%s).data), 0LL))", cc, mc), "i64"
		}
		g.fail(ex.Span, "assert expects 1 or 2 arguments")
		return "0", "i64"
	case "print_str":
		c, _ := unary()
		return fmt.Sprintf("aion_print_s(%s)", c), "i64"
	case "print_i64":
		c, t := unary()
		return fmt.Sprintf("aion_print_i64(%s)", g.val(c, t, "i64")), "i64"
	case "print_f32":
		c, t := unary()
		return fmt.Sprintf("aion_print_f32(%s)", g.val(c, t, "f32")), "i64"
	case "print_byte":
		c, t := unary()
		return fmt.Sprintf("aion_print_byte(%s)", g.val(c, t, "i64")), "i64"
	case "file_len":
		c, _ := unary()
		return fmt.Sprintf("aion_file_len((%s).data)", c), "i64"
	case "file_read_bytes":
		if len(ex.Args) != 3 {
			g.fail(ex.Span, "file_read_bytes expects (path, offset, count)")
			return "NULL", "slice:i64"
		}
		p, _ := argv(0)
		oc, ot := argv(1)
		nc, nt := argv(2)
		return g.hoistTemp(fmt.Sprintf("aion_file_read_bytes((%s).data, %s, %s)", p, g.val(oc, ot, "i64"), g.val(nc, nt, "i64")), "slice:i64"), "slice:i64"
	}
	if isSimdBuiltin(ex.Callee) {
		return g.emitSimdCall(ex, argv)
	}
	if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
		recvName := ex.Callee[:idx]
		methName := ex.Callee[idx+1:]
		if ed, ok := g.enums[recvName]; ok {
			for _, v := range ed.Variants {
				if v.Name == methName && v.HasType {
					vc, vt := argv(0)
					pt := g.valTy(v.Type)
					et := "enum:" + ed.Name
					ac := g.coerce(vc, vt, pt)
					makeFn := "make"
					if g.isManagedRC(pt) && g.takeOwnedTemp(ac, pt) {
						makeFn = "make_move"
					}
					callExpr := fmt.Sprintf("aion_enum_%s_%s_%s(%s)", ed.Name, makeFn, v.Name, ac)
					return g.hoistTemp(callExpr, et), et
				}
			}
		}
		// Dynamic dispatch on structural interface variable `s.method(args...)`
		if _, isFn := g.funcs[ex.Callee]; !isFn {
			if recv := g.find(recvName); recv != nil {
				ty := recv.ty
				{
					if strings.HasPrefix(ty, "cap:") {
						defer g.pinArgs(nil, ex.Args)()
						return g.emitCapCall(recvName, ty, methName, ex.Args, ex.Span)
					}
					if strings.HasPrefix(ty, "iface:") {
						iname := strings.TrimPrefix(ty, "iface:")
						if iface, ok2 := g.ifaces[iname]; ok2 {
							for _, im := range iface.Methods {
								if im.Name == methName {
									return g.callIface(recvName, ty, im, ex)
								}
							}
						}
					}
					if strings.HasPrefix(ty, "struct:") || strings.HasPrefix(ty, "structptr:") || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "enum:") {
						sn := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ty, "structptr:"), "struct:"), "ref:"), "enum:")
						if mfn := g.findIfaceMethod(sn, methName); mfn != nil {
							cm := g.meaning.Calls[ex]
							if cm == nil || cm.MethodRecv == nil {
								g.fail(ex.Span, "internal: missing lowered method receiver")
								return "0", "i64"
							}
							desugared := *ex
							desugared.Callee = mfn.Name
							// The checks were lowered for this receiver node and this call.
							desugared.Args = append([]CallArg{{Mode: mfn.Params[0].Mode, Expr: cm.MethodRecv, Span: ex.Span}}, ex.Args...)
							g.meaning.Calls[&desugared] = cm
							return g.call(&desugared)
						}
					}
				}
			}
		}
	}
	g.fail(ex.Span, "unknown function %q", ex.Callee)
	return "0", "i64"
}

// callIface calls im on the interface variable recvName. The receiver is kept alive for the
// whole call; arguments follow the same rules as for a direct call.
func (g *cgen) callIface(recvName, ty string, im IfaceMethod, ex *CallExpr) (string, string) {
	retTy := g.valTy(im.RetType)
	c, ok := g.ifaceCallC(recvName, ty, im, ex)
	if retTy == "void" || retTy == "" || !ok {
		retTy = "i64"
	}
	if ok && g.isManagedRC(retTy) {
		return g.hoistTemp(c, retTy), retTy
	}
	return c, retTy
}

func (g *cgen) ifaceCallC(recvName, ty string, im IfaceMethod, ex *CallExpr) (string, bool) {
	fn := &FnDecl{Name: strings.TrimPrefix(ty, "iface:") + "." + im.Name, Params: im.Params, RetType: im.RetType}
	if len(ex.Args) != len(im.Params) {
		g.fail(ex.Span, "%s expects %d arguments, got %d", fn.Name, len(im.Params), len(ex.Args))
		return "0", false
	}
	recv := &IdentExpr{Name: recvName, Span: ex.Span}
	defer g.pinCallArgs(recv, fn, ex.Args)()
	rc, _ := g.expr(recv)
	g.tempSeq++
	ki := fmt.Sprintf("_ki_%d", g.tempSeq)
	retC, void := g.ifaceRetC(strings.TrimPrefix(ty, "iface:"), im), false
	if retTy := g.valTy(im.RetType); len(im.RetTypes) < 2 && (retTy == "void" || retTy == "") {
		void = true
	}
	call := g.emitProtectedCallExpr(fn, fmt.Sprintf("%s.vt->m_%s", ki, im.Name), ki+".self", ex.Args, retC, void)
	g.tempSeq++
	rv := fmt.Sprintf("_rr_%d", g.tempSeq)
	if void {
		retC = cType("i64")
	}
	cm := g.meaning.Calls[ex]
	if cm == nil || cm.NilIfaceCheck == nil {
		g.fail(ex.Span, "internal: missing lowered nil interface check")
		return "0", false
	}
	c := fmt.Sprintf("({ %s %s = %s; if (%s.vt == NULL) %s; %s; %s %s = %s; %s; %s; })",
		cType(ty), ki, rc, ki, formatCheckFailC(cm.NilIfaceCheck.Kind), g.rcInc(ki, ty), retC, rv, call, g.rcDec(ki, ty), rv)
	return c, true
}

// ifaceMethodOf is the interface method that ce calls, and the C-level type of its receiver.
func (g *cgen) ifaceMethodOf(ce *CallExpr) (string, *IfaceMethod) {
	recv, meth, dotted := strings.Cut(ce.Callee, ".")
	if ty, ok := g.lookupOpt(recv); dotted && ok && strings.HasPrefix(ty, "iface:") {
		return ty, g.ifaces[strings.TrimPrefix(ty, "iface:")].method(meth)
	}
	return "", nil
}

// callFnValue calls the local function value ex.Callee, holding a reference to it for the whole call.
func (g *cgen) callFnValue(ex *CallExpr, fty string) (string, string) {
	cm := g.meaning.Calls[ex]
	if cm == nil || cm.NilFuncCheck == nil {
		g.fail(ex.Span, "internal: missing lowered nil func check")
		return "0", "i64"
	}
	ptys, rty := parseFnSig(fty)
	callee := &IdentExpr{Name: ex.Callee, Span: ex.Span}
	defer g.pinArgs(callee, ex.Args)()
	fvar, _ := g.expr(callee)
	var body bytes.Buffer
	body.WriteString("({ ")
	kf := fmt.Sprintf("_kf_%d", g.tempSeq)
	g.tempSeq++
	fmt.Fprintf(&body, "%s %s = %s; if (%s.fn == NULL) %s; %s; ", cType(fty), kf, fvar, kf, formatCheckFailC(cm.NilFuncCheck.Kind), g.rcInc(kf, fty))
	cargs := []string{kf + ".env"}
	var kept []rcTemp
	for ai, a := range ex.Args {
		ac, at := g.expr(a.Expr)
		want := at
		if ai < len(ptys) {
			want = ptys[ai]
		}
		coerced := g.coerce(ac, at, want)
		if g.isManagedRC(want) {
			ka := fmt.Sprintf("_ka_%d", g.tempSeq)
			g.tempSeq++
			fmt.Fprintf(&body, "%s %s = %s; %s; ", cType(want), ka, coerced, g.rcInc(ka, want))
			kept = append(kept, rcTemp{name: ka, ty: want})
			cargs = append(cargs, ka)
		} else {
			cargs = append(cargs, coerced)
		}
	}
	callStr := fmt.Sprintf("%s.fn(%s)", kf, strings.Join(cargs, ", "))
	resVar := ""
	if rty != "void" && rty != "" {
		resVar = fmt.Sprintf("_rr_%d", g.tempSeq)
		g.tempSeq++
		fmt.Fprintf(&body, "%s %s = %s; ", cType(rty), resVar, callStr)
	} else {
		fmt.Fprintf(&body, "%s; ", callStr)
	}
	for i := len(kept) - 1; i >= 0; i-- {
		fmt.Fprintf(&body, "%s; ", g.rcDec(kept[i].name, kept[i].ty))
	}
	fmt.Fprintf(&body, "%s; ", g.rcDec(kf, fty))
	if resVar == "" {
		body.WriteString("0LL; })")
		return body.String(), "i64"
	}
	fmt.Fprintf(&body, "%s; })", resVar)
	exprStr := body.String()
	if g.isManagedRC(rty) {
		return g.hoistTemp(exprStr, rty), rty
	}
	return exprStr, rty
}

func (g *cgen) callUser(fn *FnDecl, ex *CallExpr) (string, string) {
	name := cFuncName(fn.Name)
	retTy := g.valTy(fn.RetType)
	defer g.pinCallArgs(nil, fn, ex.Args)()
	if fn.ExternABI == "" && len(ex.Args) == len(fn.Params) && g.needsProtectedCall(fn, ex.Args) {
		exprStr := g.emitProtectedCallExpr(fn, name, "", ex.Args, cType(retTy), retTy == "void" || retTy == "")
		if retTy == "void" || retTy == "" {
			return exprStr, "i64"
		}
		if g.isManagedRC(retTy) {
			return g.hoistTemp(exprStr, retTy), retTy
		}
		return exprStr, retTy
	}
	var callArgs string
	near := g.collectAround(func() { callArgs = g.args(fn, ex.Args) })
	callStr := fmt.Sprintf("%s(%s)", name, callArgs)
	if fn.ExternABI != "" {
		return g.externCall(fn, ex, callStr, retTy, near)
	}
	if g.isManagedRC(retTy) {
		return g.hoistTemp(callStr, retTy), retTy
	}
	return callStr, retTy
}

func (g *cgen) needsProtectedCall(fn *FnDecl, args []CallArg) bool {
	if fn.ExternABI != "" || len(args) != len(fn.Params) {
		return false
	}
	hasMutOrIndirect := false
	for _, p := range fn.Params {
		pt := g.paramValTy(p)
		if strings.HasPrefix(pt, "ref:") || strings.HasPrefix(pt, "structptr:") ||
			strings.HasPrefix(pt, "fn:") || strings.HasPrefix(pt, "iface:") ||
			strings.HasPrefix(pt, "chan:") || strings.HasPrefix(pt, "mutex:") ||
			isMutHandleParam(p, pt) || p.Mode == ModeMut {
			hasMutOrIndirect = true
			break
		}
	}
	if hasMutOrIndirect {
		return true
	}
	// Read-only callee with no mut/ref/closure/iface parameters: a plain owned local
	// slice/str/map variable in the caller frame cannot be overwritten during the call.
	for i, p := range fn.Params {
		pt := g.paramValTy(p)
		if g.isManagedRC(pt) {
			if !g.isStableLocalRCArg(args[i].Expr, pt) {
				return true
			}
		}
	}
	return false
}

// emitProtectedCallExpr keeps all managed-RC arguments (and Ref[T] bases) alive across
// the call, enforces runtime Ref[T] exclusivity and pairwise mut-pointer non-aliasing,
// and releases retained arguments immediately on return. Uses a self-contained statement
// expression so short-circuit `&&`/`||` and loop conditions are preserved.
// self, when set, is an extra leading C argument (the receiver of an interface method).
func (g *cgen) emitProtectedCallExpr(fn *FnDecl, name, self string, args []CallArg, retCType string, isVoid bool) string {
	type refArgInfo struct {
		tmpVar        string
		isMut         bool
		isReborrow    bool
		downgraded    string
		argIdx        int
		lockGuard     string
		readCheckOnly bool
	}
	isPureReader := !g.cfg.NoProofOpt && !g.usesConcurrency && self == "" && fn != nil && g.pureRefReaders[fn.Name]
	allArgsPure := isPureReader
	if allArgsPure {
		for _, a := range args {
			if a.Mode == ModeMut || !g.exprHasNoRefMutation(a.Expr) {
				allArgsPure = false
				break
			}
		}
	}
	var body bytes.Buffer
	body.WriteString("({ ")
	var cargs []string
	if self != "" {
		cargs = append(cargs, self)
	}
	var refs []refArgInfo
	var mutPtrs []string
	var kept []rcTemp
	var checks []string // rules of the structs around `mut` places, tested once the call returns
	onRefForArg := func(argIdx int) func(string, string, Expr) string {
		return func(refExpr, refTy string, baseExpr Expr) string {
			kr := fmt.Sprintf("_kr_%d", g.tempSeq)
			g.tempSeq++
			fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(refTy), kr, refExpr)
			fmt.Fprintf(&g.stmtPre, "if (%s == NULL) %s;\n", kr, formatCheckFailC(CheckNilRef))
			isReb := false
			if g.isMutRef(baseExpr) {
				isReb = true
			}
			if isReb {
				fmt.Fprintf(&g.stmtPre, "aion_ref_check_reborrow_mut(%s);\n", kr)
			} else {
				fmt.Fprintf(&g.stmtPre, "aion_ref_check_writable(%s);\n", kr)
			}
			fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(kr, refTy))
			kept = append(kept, rcTemp{name: kr, ty: refTy})
			refs = append(refs, refArgInfo{tmpVar: kr, isMut: true, isReborrow: isReb, argIdx: argIdx})
			return kr
		}
	}
	for i, a := range args {
		if i < len(fn.Params) && fn.Params[i].Ghost {
			continue
		}
		pt := g.paramValTy(fn.Params[i])
		if isMutHandleParam(fn.Params[i], pt) {
			savedPre := g.stmtPre
			g.stmtPre = bytes.Buffer{}
			tempsLen := len(g.stmtTemps)
			keptLen := len(kept)
			refsLen := len(refs)
			if addr, lt, near, ok := g.mutPlace(a.Expr, onRefForArg(i)); ok && lt == pt {
				if g.stmtPre.Len() > 0 {
					body.WriteString(strings.ReplaceAll(g.stmtPre.String(), "\n", " "))
				}
				g.stmtPre = savedPre
				mp := fmt.Sprintf("_mp_%d", g.tempSeq)
				g.tempSeq++
				fmt.Fprintf(&body, "%s* %s = %s; ", cType(pt), mp, addr)
				checks = append(checks, g.aroundChecks(ruleKey{node: a.Expr}, a.Expr.exprSpan(), near)...)
				mutPtrs = append(mutPtrs, mp)
				cargs = append(cargs, mp)
				continue
			}
			g.stmtPre = savedPre
			g.stmtTemps = g.stmtTemps[:tempsLen]
			kept = kept[:keptLen]
			refs = refs[:refsLen]
			c, t := g.expr(a.Expr)
			val := g.coerce(c, t, pt)
			mt := fmt.Sprintf("_mt_%d", g.tempSeq)
			mp := fmt.Sprintf("_mp_%d", g.tempSeq)
			g.tempSeq++
			fmt.Fprintf(&body, "%s %s = %s; ", cType(pt), mt, val)
			if g.isManagedRC(pt) {
				fmt.Fprintf(&body, "%s; ", g.rcInc(mt, pt))
				kept = append(kept, rcTemp{name: mt, ty: pt})
			}
			fmt.Fprintf(&body, "%s* %s = &%s; ", cType(pt), mp, mt)
			mutPtrs = append(mutPtrs, mp)
			cargs = append(cargs, mp)
			continue
		}
		if strings.HasPrefix(pt, "structptr:") {
			wantStruct := "struct:" + strings.TrimPrefix(pt, "structptr:")
			savedPre := g.stmtPre
			g.stmtPre = bytes.Buffer{}
			tempsLen := len(g.stmtTemps)
			keptLen := len(kept)
			refsLen := len(refs)
			if addr, lt, near, ok := g.mutPlace(a.Expr, onRefForArg(i)); ok && lt == wantStruct {
				if g.stmtPre.Len() > 0 {
					body.WriteString(strings.ReplaceAll(g.stmtPre.String(), "\n", " "))
				}
				g.stmtPre = savedPre
				mp := fmt.Sprintf("_mp_%d", g.tempSeq)
				g.tempSeq++
				fmt.Fprintf(&body, "%s %s = %s; %s ", cType(pt), mp, addr, g.mutUse(a.Expr, mp, wantStruct))
				checks = append(checks, g.aroundChecks(ruleKey{node: a.Expr}, a.Expr.exprSpan(), near)...)
				mutPtrs = append(mutPtrs, mp)
				cargs = append(cargs, mp)
				continue
			}
			g.stmtPre = savedPre
			g.stmtTemps = g.stmtTemps[:tempsLen]
			kept = kept[:keptLen]
			refs = refs[:refsLen]
		}
		c, t := g.expr(a.Expr)
		if strings.HasPrefix(pt, "structptr:") {
			mp := fmt.Sprintf("_mp_%d", g.tempSeq)
			g.tempSeq++
			val := g.argOne(fn.Params[i], c, t, pt)
			fmt.Fprintf(&body, "%s %s = %s; ", cType(pt), mp, val)
			if strings.HasPrefix(t, "ref:") {
				fmt.Fprintf(&body, "if (%s == NULL) %s; %s; ", mp, formatCheckFailC(CheckNilRef), g.rcInc(mp, t))
				kept = append(kept, rcTemp{name: mp, ty: t})
				isReb := false
				if g.isMutRef(a.Expr) {
					isReb = true
				}
				refs = append(refs, refArgInfo{tmpVar: mp, isMut: true, isReborrow: isReb, argIdx: i})
			}
			mutPtrs = append(mutPtrs, mp)
			cargs = append(cargs, mp)
		} else if strings.HasPrefix(pt, "ref:") {
			tv := fmt.Sprintf("_rb%d", g.tempSeq)
			g.tempSeq++
			val := g.coerce(c, t, pt)
			isMut := fn.Params[i].Mode == ModeMut
			isReb := g.isMutRef(a.Expr)
			skipRC := allArgsPure && !isMut && !isReb && g.isStableBorrowedRefExpr(a.Expr)
			if skipRC {
				fmt.Fprintf(&body, "%s %s = %s; ", cType(pt), tv, val)
			} else {
				fmt.Fprintf(&body, "%s %s = %s; %s; ", cType(pt), tv, val, g.rcInc(tv, pt))
				kept = append(kept, rcTemp{name: tv, ty: pt})
			}
			refs = append(refs, refArgInfo{tmpVar: tv, isMut: isMut, isReborrow: isReb, argIdx: i, readCheckOnly: isPureReader && !isMut && !isReb})
			cargs = append(cargs, tv)
		} else if g.isManagedRC(pt) {
			ka := fmt.Sprintf("_ka_%d", g.tempSeq)
			g.tempSeq++
			val := g.argOne(fn.Params[i], c, t, pt)
			fmt.Fprintf(&body, "%s %s = %s; %s; ", cType(pt), ka, val, g.rcInc(ka, pt))
			kept = append(kept, rcTemp{name: ka, ty: pt})
			cargs = append(cargs, ka)
		} else {
			cargs = append(cargs, g.argOne(fn.Params[i], c, t, pt))
		}
	}
	// 1. Pairwise check: any mut Ref[T] arg must not alias any other Ref[T] arg in the same call.
	for i := 0; i < len(refs); i++ {
		if !refs[i].isMut {
			continue
		}
		for j := 0; j < len(refs); j++ {
			if i == j || refs[i].argIdx == refs[j].argIdx {
				continue
			}
			fmt.Fprintf(&body, "if (%s != NULL && (void*)%s == (void*)%s) %s; ",
				refs[i].tmpVar, refs[i].tmpVar, refs[j].tmpVar, formatCheckFailC(CheckAliasedRef, fn.Name))
		}
	}
	// 1b. Pairwise check: distinct mut handle/struct pointers must not alias.
	for i := 0; i < len(mutPtrs); i++ {
		for j := i + 1; j < len(mutPtrs); j++ {
			fmt.Fprintf(&body, "if (%s != NULL && (void*)%s == (void*)%s) %s; ",
				mutPtrs[i], mutPtrs[i], mutPtrs[j], formatCheckFailC(CheckAliasedMut, fn.Name))
		}
	}
	// 2. Acquire borrow_state locks before call (supports reborrow, downgrade reborrow, and multi-hop Ref chains).
	for i := range refs {
		r := &refs[i]
		if r.isMut {
			if !r.isReborrow {
				var prevSameArg []string
				for j := 0; j < i; j++ {
					if refs[j].argIdx == r.argIdx {
						prevSameArg = append(prevSameArg, fmt.Sprintf("((void*)%s != (void*)%s)", r.tmpVar, refs[j].tmpVar))
					}
				}
				if len(prevSameArg) > 0 {
					lg := fmt.Sprintf("_rlg%d", g.tempSeq)
					g.tempSeq++
					r.lockGuard = lg
					fmt.Fprintf(&body, "int %s = (%s); if (%s) aion_ref_borrow_mut(%s); ", lg, strings.Join(prevSameArg, " && "), lg, r.tmpVar)
				} else {
					fmt.Fprintf(&body, "aion_ref_borrow_mut(%s); ", r.tmpVar)
				}
			}
		} else if r.isReborrow {
			dw := fmt.Sprintf("_rdw%d", g.tempSeq)
			g.tempSeq++
			r.downgraded = dw
			fmt.Fprintf(&body, "int %s = aion_ref_downgrade_or_read(%s); ", dw, r.tmpVar)
		} else if r.readCheckOnly {
			fmt.Fprintf(&body, "aion_ref_check_readable(%s); ", r.tmpVar)
		} else {
			fmt.Fprintf(&body, "aion_ref_borrow_read(%s); ", r.tmpVar)
		}
	}
	// 3. Invoke callee and capture result before releasing locks & retained args on return.
	callExpr := fmt.Sprintf("%s(%s)", name, strings.Join(cargs, ", "))
	resVar := ""
	if !isVoid && retCType != "void" && retCType != "" {
		resVar = fmt.Sprintf("_rr%d", g.tempSeq)
		g.tempSeq++
		fmt.Fprintf(&body, "%s %s = %s; ", retCType, resVar, callExpr)
	} else {
		fmt.Fprintf(&body, "%s; ", callExpr)
	}
	for _, line := range checks {
		body.WriteString(line + " ")
	}
	// 4. Release borrow_state locks in reverse order immediately after the call returns.
	for i := len(refs) - 1; i >= 0; i-- {
		r := refs[i]
		if r.isMut {
			if !r.isReborrow {
				if r.lockGuard != "" {
					fmt.Fprintf(&body, "if (%s) aion_ref_release_mut(%s); ", r.lockGuard, r.tmpVar)
				} else {
					fmt.Fprintf(&body, "aion_ref_release_mut(%s); ", r.tmpVar)
				}
			}
		} else if r.isReborrow {
			fmt.Fprintf(&body, "aion_ref_undowngrade_or_release(%s, %s); ", r.tmpVar, r.downgraded)
		} else if !r.readCheckOnly {
			fmt.Fprintf(&body, "aion_ref_release_read(%s); ", r.tmpVar)
		}
	}
	// 5. Release all retained argument keep-alives in reverse order.
	for i := len(kept) - 1; i >= 0; i-- {
		fmt.Fprintf(&body, "%s; ", g.rcDec(kept[i].name, kept[i].ty))
	}
	if resVar == "" {
		body.WriteString("0LL; })")
		return body.String()
	}
	fmt.Fprintf(&body, "%s; })", resVar)
	return body.String()
}

// lvalueAddr returns the C pointer address (`T*`) of an addressable variable,
// field, or slice element for CoW mutation or `mut` parameter forwarding.
func (g *cgen) lvalueAddr(e Expr) (string, string, bool) {
	return g.lvalueAddrMode(e, true)
}

func (g *cgen) sliceElemStorageTy(bt string) string {
	dt := strings.TrimPrefix(bt, "slice:")
	switch dt {
	case "u8", "i8", "i16", "i32", "i64", "u16", "u32", "u64", "f32", "f64", "bool", "str", "u8x16", "u8x32", "f32x4", "i32x4":
		return dt
	}
	return g.sliceElemValTy(bt)
}

func (g *cgen) lvalueAddrMode(e Expr, isMut bool) (string, string, bool) {
	return g.lvalueAddrEx(e, isMut, nil)
}

func (g *cgen) lockWithRef(refExpr, refTy string, baseExpr Expr, isMut bool, lockScope *cscope) string {
	g.tempSeq++
	wr := fmt.Sprintf("_wr_%d", g.tempSeq)
	fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(refTy), wr, refExpr)
	fmt.Fprintf(&g.stmtPre, "if (%s == NULL) %s;\n", wr, formatCheckFailC(CheckNilRef))
	fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(wr, refTy))
	lockScope.ownedRC = append(lockScope.ownedRC, rcTemp{name: wr, ty: refTy})
	isReb := false
	if g.isMutRef(baseExpr) {
		isReb = true
	}
	if isMut {
		if isReb {
			fmt.Fprintf(&g.stmtPre, "aion_ref_check_reborrow_mut(%s);\n", wr)
		} else {
			fmt.Fprintf(&g.stmtPre, "aion_ref_borrow_mut(%s);\n", wr)
			lockScope.cleanupLines = append(lockScope.cleanupLines, fmt.Sprintf("aion_ref_release_mut(%s);", wr))
		}
	} else {
		if isReb {
			g.tempSeq++
			wdw := fmt.Sprintf("_wdw_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "int %s = aion_ref_downgrade_or_read(%s);\n", wdw, wr)
			lockScope.cleanupLines = append(lockScope.cleanupLines, fmt.Sprintf("aion_ref_undowngrade_or_release(%s, %s);", wr, wdw))
		} else {
			fmt.Fprintf(&g.stmtPre, "aion_ref_borrow_read(%s);\n", wr)
			lockScope.cleanupLines = append(lockScope.cleanupLines, fmt.Sprintf("aion_ref_release_read(%s);", wr))
		}
	}
	return wr
}

func (g *cgen) lvalueAddrEx(e Expr, isMut bool, lockScope *cscope) (string, string, bool) {
	return g.lvalueAddrWithRefHook(e, isMut, lockScope, nil)
}

func (g *cgen) lvalueAddrWithRefHook(e Expr, isMut bool, lockScope *cscope, onRef func(refExpr, refTy string, baseExpr Expr) string) (string, string, bool) {
	switch ex := e.(type) {
	case *IdentExpr:
		if v := g.find(ex.Name); v != nil {
			if v.okVar != "" {
				g.preCheck(fmt.Sprintf("if (AION_UNLIKELY(!%s)) aion_fail(AION_MSG_UNINIT_ENUM);", v.okVar))
			}
			if isStructPtr(v.ty) {
				return v.addr(), "struct:" + strings.TrimPrefix(v.ty, "structptr:"), true
			}
			return v.addr(), v.ty, true
		}
	case *FieldExpr:
		if baseAddr, baseTy, ok := g.lvalueAddrWithRefHook(ex.X, isMut, lockScope, onRef); ok {
			switch {
			case strings.HasPrefix(baseTy, "struct:"):
				sn := strings.TrimPrefix(baseTy, "struct:")
				g.noteAround(ex.X, baseAddr, baseTy)
				return fmt.Sprintf("&((%s)->%s)", baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			case strings.HasPrefix(baseTy, "ref:"):
				sn := strings.TrimPrefix(baseTy, "ref:")
				if onRef != nil {
					kr := onRef(fmt.Sprintf("*(%s)", baseAddr), baseTy, ex.X)
					g.noteAround(ex.X, kr, "struct:"+sn)
					return fmt.Sprintf("&(%s->%s)", kr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				if lockScope != nil {
					wr := g.lockWithRef(fmt.Sprintf("*(%s)", baseAddr), baseTy, ex.X, isMut, lockScope)
					g.noteAround(ex.X, wr, "struct:"+sn)
					return fmt.Sprintf("&(%s->%s)", wr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				if g.isMutRef(ex.X) {
					g.noteAround(ex.X, fmt.Sprintf("(*(%s))", baseAddr), "struct:"+sn)
					if rm := g.meaning.Refs[ex]; rm != nil && rm.NilCheck.IsProven() {
						if g.elisions != nil {
							g.elisions.Stats.NonNullElided++
						}
						return fmt.Sprintf("&((*(%s))->%s)", baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
					}
					return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_nonnull(*(%s)))->%s)", sn, baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				if isMut {
					if g.arounds != nil && g.ruledStruct("struct:"+sn) != nil {
						ptr := g.plainTemp(fmt.Sprintf("(AionStruct_%s*)aion_ref_wr(*(%s))", sn, baseAddr), "structptr:"+sn)
						g.noteAround(ex.X, ptr, "struct:"+sn)
						return fmt.Sprintf("&(%s->%s)", ptr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
					}
					return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_wr(*(%s)))->%s)", sn, baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_rd(*(%s)))->%s)", sn, baseAddr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
		}
		xc, xt := g.expr(ex.X)
		switch {
		case strings.HasPrefix(xt, "structptr:"):
			sn := strings.TrimPrefix(xt, "structptr:")
			return fmt.Sprintf("&(%s->%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
		case strings.HasPrefix(xt, "ref:"):
			sn := strings.TrimPrefix(xt, "ref:")
			if onRef != nil {
				kr := onRef(xc, xt, ex.X)
				g.noteAround(ex.X, kr, "struct:"+sn)
				return fmt.Sprintf("&(%s->%s)", kr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
			if lockScope != nil {
				wr := g.lockWithRef(xc, xt, ex.X, isMut, lockScope)
				g.noteAround(ex.X, wr, "struct:"+sn)
				return fmt.Sprintf("&(%s->%s)", wr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
			if g.isMutRef(ex.X) {
				if rm := g.meaning.Refs[ex]; rm != nil && rm.NilCheck.IsProven() {
					if g.elisions != nil {
						g.elisions.Stats.NonNullElided++
					}
					return fmt.Sprintf("&((%s)->%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_nonnull(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
			if isMut {
				if g.arounds != nil && g.ruledStruct("struct:"+sn) != nil {
					ptr := g.plainTemp(fmt.Sprintf("(AionStruct_%s*)aion_ref_wr(%s)", sn, xc), "structptr:"+sn)
					g.noteAround(ex.X, ptr, "struct:"+sn)
					return fmt.Sprintf("&(%s->%s)", ptr, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
				}
				return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_wr(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
			}
			return fmt.Sprintf("&(((AionStruct_%s*)aion_ref_rd(%s))->%s)", sn, xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
		case strings.HasPrefix(xt, "struct:"):
			sn := strings.TrimPrefix(xt, "struct:")
			return fmt.Sprintf("&(%s.%s)", xc, cIdent(ex.Field)), g.fieldValTy(sn, ex.Field), true
		}
	case *IndexExpr:
		var baseAddr, bt string
		var ok bool
		if ex.BaseExpr != nil {
			baseAddr, bt, ok = g.lvalueAddrWithRefHook(ex.BaseExpr, isMut, lockScope, onRef)
		} else if ex.Base != "" {
			baseAddr, bt, ok = g.lvalueAddrWithRefHook(&IdentExpr{Name: ex.Base, Span: ex.Span}, isMut, lockScope, onRef)
		}
		if ok && strings.HasPrefix(bt, "slice:") {
			ic, it := g.expr(ex.Index)
			idx := g.val(ic, it, "i64")
			g.tempSeq++
			ws := fmt.Sprintf("_ws_%d", g.tempSeq)
			wi := fmt.Sprintf("_wi_%d", g.tempSeq)
			wp := fmt.Sprintf("_wp_%d", g.tempSeq)
			// Evaluate index strictly BEFORE CoW/load on baseAddr so index mutations cannot UAF.
			fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", wi, idx)
			if isMut {
				fmt.Fprintf(&g.stmtPre, "%s %s = %s_cow(%s);\n", cType(bt), ws, cType(bt), baseAddr)
			} else {
				fmt.Fprintf(&g.stmtPre, "%s %s = *(%s);\n", cType(bt), ws, baseAddr)
				if lockScope != nil {
					fmt.Fprintf(&g.stmtPre, "%s;\n", g.rcInc(ws, bt))
					lockScope.ownedRC = append(lockScope.ownedRC, rcTemp{name: ws, ty: bt})
				}
			}
			fmt.Fprintf(&g.stmtPre, "if (%s == NULL || %s < 0 || %s >= %s->len) aion_fail_oob(\"slice\", %s, (%s != NULL ? %s->len : 0LL));\n", ws, wi, wi, ws, wi, ws, ws)
			elemTy := g.sliceElemStorageTy(bt)
			fmt.Fprintf(&g.stmtPre, "%s* %s = &%s->data[%s];\n", cType(elemTy), wp, ws, wi)
			return wp, elemTy, true
		}
		if ok && strings.HasPrefix(bt, "arr:") {
			n, elemTy, _ := arrayValTyParts(bt)
			ic, it := g.expr(ex.Index)
			idx := g.val(ic, it, "i64")
			g.tempSeq++
			wi := fmt.Sprintf("_wi_%d", g.tempSeq)
			wp := fmt.Sprintf("_wp_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "int64_t %s = %s;\n", wi, idx)
			fmt.Fprintf(&g.stmtPre, "aion_arr_chk(%s, %d);\n", wi, n)
			if n == 0 {
				fmt.Fprintf(&g.stmtPre, "%s* %s = NULL;\n", cType(elemTy), wp)
			} else {
				fmt.Fprintf(&g.stmtPre, "%s* %s = &((*(%s)).data[%s]);\n", cType(elemTy), wp, baseAddr, wi)
			}
			return wp, elemTy, true
		}
	}
	return "", "", false
}

func (g *cgen) argOne(p Param, c, t, pt string) string {
	switch {
	case strings.HasPrefix(pt, "structptr:"):
		if strings.HasPrefix(t, "structptr:") || strings.HasPrefix(t, "ref:") {
			return c
		}
		return "&" + c
	case strings.HasPrefix(pt, "struct:"):
		if strings.HasPrefix(t, "ref:") {
			return fmt.Sprintf("(*(%s*)aion_ref_rd(%s))", cType(pt), c)
		}
		if strings.HasPrefix(t, "structptr:") {
			return "(*" + c + ")"
		}
		return c
	default:
		return g.coerce(c, t, pt)
	}
}

func (g *cgen) args(fn *FnDecl, args []CallArg) string {
	if len(args) != len(fn.Params) {
		g.fail(fn.Span, "%s expects %d arguments, got %d", fn.Name, len(fn.Params), len(args))
		return ""
	}
	var out []string
	for i, a := range args {
		if i < len(fn.Params) && fn.Params[i].Ghost {
			continue
		}
		pt := g.paramValTy(fn.Params[i])
		if isMutHandleParam(fn.Params[i], pt) {
			if addr, _, ok := g.lvalueAddr(a.Expr); ok {
				if fn.ExternABI != "" && g.valTyHasEnum(pt) {
					g.tempSeq++
					p := fmt.Sprintf("_ce_%d", g.tempSeq)
					fmt.Fprintf(&g.stmtPre, "%s* %s = %s;\n", cType(pt), p, addr)
					g.lent = append(g.lent, fmt.Sprintf("if (AION_UNLIKELY(!%s(%s))) aion_fail(AION_MSG_INVALID_ENUM_TAG);", enumValidFn(pt), p))
					out = append(out, p)
					continue
				}
				out = append(out, addr)
				continue
			}
		}
		if fn.Params[i].Mode == ModeMut && fn.ExternABI != "" && strings.HasPrefix(pt, "structptr:") && (g.holdsRule("struct:"+pt[len("structptr:"):]) || g.valTyHasEnum("struct:"+pt[len("structptr:"):])) {
			if addr, ty, ok := g.lvalueAddr(a.Expr); ok {
				g.preCheck(g.mutUse(a.Expr, addr, ty))
				out = append(out, g.lentToC(a.Expr, g.plainTemp(addr, pt), ty))
				continue
			}
		}
		c, t := g.expr(a.Expr)
		arg := g.argOne(fn.Params[i], c, t, pt)
		if fn.ExternABI != "" && strings.HasPrefix(pt, "ref:") {
			arg = g.lentToC(a.Expr, arg, "struct:"+pt[len("ref:"):])
		}
		out = append(out, arg)
	}
	return strings.Join(out, ", ")
}
