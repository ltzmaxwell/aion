package main

import (
	"bytes"
	"fmt"
	"strings"
)

// emitFn emits fn as C11.
func (g *cgen) emitFn(out *bytes.Buffer, fn *FnDecl) {
	g.fn, g.scopes, g.breakTargets, g.contTargets, g.inDefer = fn, nil, nil, nil, false
	g.preSnapshotRCs = nil
	g.cnames, g.paramVars, g.alwaysGhost = nil, nil, alwaysGhostVars(fn)
	g.resetOrder(fn.Params, fn.Body)
	if !g.cfg.NoProofOpt {
		g.cowKnownUnique = computeUniqueLocalSlices(fn, g.cfg.NoProofOpt)
	}
	g.fnRules = g.rules.of(fn)
	g.scanDefers(fn.Body)
	fm := g.meaning.Fns[fn]
	if fm == nil {
		g.fail(fn.Span, "internal: missing lowered FnMeaning for %q", fn.Name)
		return
	}
	needsCallGuard := fm.CallDepthCheck != nil
	g.traceActive = g.fnNeedsTrace(fn)
	var buf bytes.Buffer
	g.buf = &buf
	fnFile := fn.File
	if fnFile == "" {
		fnFile = "<aion>"
	}
	g.emitLineDirective(&buf, fnFile, fn.Span.Line)
	if g.multiTU {
		fmt.Fprintf(&buf, "%s {\n", g.sig(fn, cFuncName(fn.Name)))
	} else {
		fmt.Fprintf(&buf, "static %s {\n", g.sig(fn, cFuncName(fn.Name)))
	}
	if g.traceActive {
		fmt.Fprintf(&buf, "    aion_trace_push(%s, %s, %dLL);\n", cStrLit(messageText(fn.Name)), cStrLit(g.traceFile(fnFile)), fn.Span.Line)
	}
	g.prologue(&buf, fn, needsCallGuard)
	g.declareDefers(&buf)
	needOldCopy := false
	if fm != nil && !g.allEnsuresProven(fn) {
		for _, chk := range fm.Ensures {
			if exprHasOld(chk.CondExpr) {
				needOldCopy = true
				break
			}
		}
	}
	if needOldCopy {
		for _, p := range fn.Params {
			if p.Ghost {
				continue
			}
			pt := g.paramValTy(p)
			cn := cIdent(p.Name)
			if strings.HasPrefix(pt, "structptr:") {
				baseTy := "struct:" + strings.TrimPrefix(pt, "structptr:")
				fmt.Fprintf(&buf, "    %s _preval_%s = *%s;\n", cType(baseTy), p.Name, cn)
				if g.isManagedRC(baseTy) {
					fmt.Fprintf(&buf, "    %s;\n", g.rcInc("_preval_"+p.Name, baseTy))
					g.preSnapshotRCs = append(g.preSnapshotRCs, rcTemp{name: "_preval_" + p.Name, ty: baseTy})
				}
				fmt.Fprintf(&buf, "    %s _pre_%s = &_preval_%s;\n", cType(pt), p.Name, p.Name)
			} else if strings.HasPrefix(pt, "ref:") {
				srcExpr := cn
				if isMutHandleParam(p, pt) {
					srcExpr = "(*" + cn + ")"
				}
				baseTy := "struct:" + strings.TrimPrefix(pt, "ref:")
				baseC := strings.TrimSuffix(cType(pt), "*")
				fmt.Fprintf(&buf, "    %s _preval_%s = (%s != NULL) ? *(%s) : (%s){0};\n", baseC, p.Name, srcExpr, srcExpr, baseC)
				if g.isManagedRC(baseTy) {
					fmt.Fprintf(&buf, "    if (%s != NULL) { %s; }\n", srcExpr, g.rcInc("_preval_"+p.Name, baseTy))
					g.preSnapshotRCs = append(g.preSnapshotRCs, rcTemp{name: "_preval_" + p.Name, ty: baseTy})
				}
				fmt.Fprintf(&buf, "    %s _pre_%s = (%s != NULL) ? &_preval_%s : NULL;\n", cType(pt), p.Name, srcExpr, p.Name)
			} else if isMutHandleParam(p, pt) {
				fmt.Fprintf(&buf, "    %s _pre_%s = *%s;\n", cType(pt), p.Name, cn)
				if g.isManagedRC(pt) {
					// Retain the pre-state handle so CoW forks on mutation and `old(s)` stays intact until ensures completes!
					fmt.Fprintf(&buf, "    %s;\n", g.rcInc("_pre_"+p.Name, pt))
					g.preSnapshotRCs = append(g.preSnapshotRCs, rcTemp{name: "_pre_" + p.Name, ty: pt})
				}
			} else {
				fmt.Fprintf(&buf, "    %s _pre_%s = %s;\n", cType(pt), p.Name, cn)
				if g.isManagedRC(pt) {
					fmt.Fprintf(&buf, "    %s;\n", g.rcInc("_pre_"+p.Name, pt))
					g.preSnapshotRCs = append(g.preSnapshotRCs, rcTemp{name: "_pre_" + p.Name, ty: pt})
				}
			}
		}
	}
	g.block(fn.Body, "    ", "", false)
	if !isVoidFn(fn) {
		g.stopAtEnd(&buf, fn.Body, fn.Name)
	}
	g.emitDefers("    ")
	g.emitScopeCleanup(&buf, "    ", g.scopes[0])
	if isVoidFn(fn) {
		g.exitRules(&buf, "    ")
	}
	if (fn.RetType.Name == "" || fn.RetType.Name == "void") && len(fn.RetTypes) == 0 && fm != nil {
		g.inEnsures = true
		g.usePre = false
		g.withParamScope(func() {
			for _, chk := range fm.Ensures {
				if chk.IsProven() && len(g.defers) == 0 {
					if g.elisions != nil {
						g.elisions.Stats.PostcondElided++
					}
					continue
				}
				if g.elisions != nil {
					g.elisions.Stats.PostcondKept++
				}
				ec, et := g.expr(chk.CondExpr)
				g.flushPre("    ")
				fmt.Fprintf(&buf, "    if (!(%s)) %s;\n", g.val(ec, et, et), formatCheckFailC(chk.Kind, fn.Name, chk.Span.Line))
				g.flushTemps("    ")
			}
		})
		g.inEnsures = false
		g.usePre = false
	}
	for _, snap := range g.preSnapshotRCs {
		fmt.Fprintf(&buf, "    %s;\n", g.rcDec(snap.name, snap.ty))
	}
	if g.traceActive {
		buf.WriteString("    aion_trace_pop();\n")
	}
	if len(fn.RetTypes) > 1 {
		fmt.Fprintf(&buf, "    return (AionRet_%s){0};\n", mangleIdent(fn.Name))
	} else if rt := g.valTy(fn.RetType); strings.HasPrefix(rt, "slice:") || strings.HasPrefix(rt, "map:") || strings.HasPrefix(rt, "chan:") || strings.HasPrefix(rt, "mutex:") || strings.HasPrefix(rt, "ref:") || rt == "cap:Rand" || rt == "idmap" || rt == "weak" {
		buf.WriteString("    return NULL;\n")
	} else if strings.HasPrefix(rt, "struct:") || strings.HasPrefix(rt, "arr:") || strings.HasPrefix(rt, "enum:") || strings.HasPrefix(rt, "iface:") || strings.HasPrefix(rt, "fn:") || strings.HasPrefix(rt, "cap:") || rt == "str" {
		fmt.Fprintf(&buf, "    return (%s){0};\n", cType(rt))
	} else if rt == "u8x16" || rt == "u8x32" || rt == "f32x4" || rt == "i32x4" {
		fmt.Fprintf(&buf, "    return %s;\n", g.zeroExprFor(rt))
	} else {
		buf.WriteString("    return 0;\n")
	}
	buf.WriteString("}\n\n")
	out.Write(buf.Bytes())
}

func (g *cgen) block(stmts []Stmt, indent, arena string, scoped bool) {
	prevSpan := g.curStmtSpan
	defer func() { g.curStmtSpan = prevSpan }()
	if scoped {
		g.push()
	}
	buf := g.buf
	for _, st := range stmts {
		if vd, ok := st.(*VarDeclStmt); ok && vd.Ghost {
			g.declare(vd.Name, "i64").ghost = true
			continue
		}
		if g.isErasedGhostStmt(st) {
			continue
		}
		if sp := st.stmtSpan(); sp.Line > 0 {
			g.curStmtSpan = sp
			if g.fn != nil {
				g.emitLineDirective(buf, g.fn.File, sp.Line)
				if g.cover != nil {
					if cid, ok := g.cover.Lookup(g.fn.File, sp.Line); ok {
						fmt.Fprintf(buf, "%s__atomic_add_fetch(&aion_cover_hits[%d], 1, __ATOMIC_RELAXED);\n", indent, cid)
					}
				}
			}
			if g.traceActive && g.stmtNeedsTraceLine(st) {
				fmt.Fprintf(buf, "%saion_trace_set_line(%dLL);\n", indent, sp.Line)
			}
		}
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Name == "_" {
				g.discard(s.Init, indent)
				break
			}
			c, t := g.expr(s.Init)
			ty := t
			if s.Type != nil {
				ty = g.valTy(*s.Type)
			} else if ty == "flit" {
				ty = "f32"
			}
			cv := g.coerce(c, t, ty)
			g.flushPre(indent)
			v := g.declare(s.Name, ty)
			v.oneUse = s.OneUse
			if s.OrderTemp && strings.HasPrefix(ty, "ref:") && g.isMutRef(s.Init) {
				v.mutRef = true
			}
			fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(ty), v.c, cv)
			if g.isManagedRC(ty) {
				moved := g.takeOwnedTemp(cv, ty) || (s.MoveTemp && ty == t && g.stealInnerOwnedLocal(cv, ty))
				if !moved {
					fmt.Fprintf(buf, "%s%s;\n", indent, g.rcInc(v.c, ty))
				}
				sc := g.scopes[len(g.scopes)-1]
				sc.ownedRC = append(sc.ownedRC, rcTemp{name: v.c, ty: ty})
			}
			g.dropOneUse(s.Init, indent)
			g.flushTemps(indent)
		case *MultiVarDeclStmt:
			ce, ok := s.Init.(*CallExpr)
			if !ok {
				g.fail(s.Span, "multi-value declaration requires a function call")
				break
			}
			mr, tys, ok := g.multiCall(ce, len(s.Names), indent)
			if !ok {
				g.fail(s.Span, "multi-value declaration callee mismatch: %q", ce.Callee)
				break
			}
			sc := g.scopes[len(g.scopes)-1]
			okVar := ""
			if (ce.Callee == "chan_recv" || ce.Callee == "chan_try_recv" || ce.Callee == "chan_recv_timeout") &&
				len(s.Names) == 2 && s.Names[0] != "_" && len(tys) >= 1 && !g.valTyHasZero(tys[0]) {
				g.tempSeq++
				okVar = fmt.Sprintf("_vok_%d", g.tempSeq)
				fmt.Fprintf(buf, "%sint %s = %s.r1;\n", indent, okVar, mr)
			}
			for i, nm := range s.Names {
				fld := fmt.Sprintf("%s.r%d", mr, i)
				if nm == "_" {
					g.dropResult(fld, tys[i], indent)
					continue
				}
				v := g.declare(nm, tys[i])
				v.oneUse = s.OneUse
				if i == 0 && okVar != "" {
					v.okVar = okVar
				}
				fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(tys[i]), v.c, fld)
				if g.isManagedRC(tys[i]) {
					sc.ownedRC = append(sc.ownedRC, rcTemp{name: v.c, ty: tys[i]})
				}
			}
			g.flushTemps(indent)
		case *MultiAssignStmt:
			ce, ok := s.Init.(*CallExpr)
			if !ok {
				g.fail(s.Span, "multi-value assignment requires a function call")
				break
			}
			mr, tys, ok := g.multiCall(ce, len(s.Names), indent)
			if !ok {
				g.fail(s.Span, "multi-value assignment callee mismatch: %q", ce.Callee)
				break
			}
			for i, nm := range s.Names {
				fld := fmt.Sprintf("%s.r%d", mr, i)
				if nm == "_" || g.isGhostVar(nm) {
					g.dropResult(fld, tys[i], indent)
					continue
				}
				dst := g.find(nm)
				if dst == nil {
					g.fail(s.Span, "unknown variable %q", nm)
					continue
				}
				lhs := dst.value()
				if g.isManagedRC(tys[i]) {
					fmt.Fprintf(buf, "%s{ %s _new = %s; %s; %s = _new; }\n", indent, cType(tys[i]), fld, g.rcDec(lhs, tys[i]), lhs)
				} else {
					fmt.Fprintf(buf, "%s%s = %s;\n", indent, lhs, fld)
				}
			}
			g.flushTemps(indent)
		case *AssignStmt:
			if s.Name == "_" {
				g.discard(s.Value, indent)
				continue
			}
			dst := g.find(s.Name)
			if dst == nil {
				g.fail(s.Span, "unknown variable %q", s.Name)
				continue
			}
			ty := dst.ty
			if strings.HasPrefix(ty, "slice:") {
				if ce, ok := s.Value.(*CallExpr); ok && ce.Callee == "append" && g.isBuiltinCall(ce.Callee) && len(ce.Args) == 2 {
					if id, ok2 := ce.Args[0].Expr.(*IdentExpr); ok2 && id.Name == s.Name && !g.exprEffects(id).conflicts(g.exprEffects(ce.Args[1].Expr)) {
						vc, vt := g.expr(ce.Args[1].Expr)
						var elemC, vcv string
						if ty == "slice:u8" {
							elemC = "uint8_t"
							vcv = fmt.Sprintf("(uint8_t)%s", g.val(vc, vt, "i64"))
						} else {
							et := g.sliceElemValTy(ty)
							elemC = cType(et)
							vcv = g.coerce(vc, vt, et)
						}
						g.flushPre(indent)
						fmt.Fprintf(buf, "%s{ %s _av = %s; (void)%s_push(%s_cow(%s), _av); }\n", indent, elemC, vcv, cType(ty), cType(ty), dst.addr())
						g.flushTemps(indent)
						continue
					}
				}
			}
			c, t := g.expr(s.Value)
			assignTy := ty
			if isStructPtr(ty) {
				assignTy = "struct:" + strings.TrimPrefix(ty, "structptr:")
			}
			lhs := dst.value()
			cv := g.coerce(c, t, assignTy)
			g.flushPre(indent)
			if g.isManagedRC(assignTy) {
				moved := g.takeOwnedTemp(cv, assignTy) || (s.MoveTemp && assignTy == t && cv != lhs && g.stealInnerOwnedLocal(cv, assignTy))
				if moved {
					fmt.Fprintf(buf, "%s{ %s _new = %s; %s; %s = _new; }\n", indent, cType(assignTy), cv, g.rcDec(lhs, assignTy), lhs)
				} else {
					fmt.Fprintf(buf, "%s{ %s _new = %s; %s; %s; %s = _new; }\n", indent, cType(assignTy), cv, g.rcInc("_new", assignTy), g.rcDec(lhs, assignTy), lhs)
				}
			} else {
				fmt.Fprintf(buf, "%s%s = %s;\n", indent, lhs, cv)
			}
			g.dropOneUse(s.Value, indent)
			g.flushTemps(indent)
		case *FieldAssignStmt:
			bt := g.lookup(s.Base, s.Span)
			bref := g.varRef(s.Base)
			vc, vt := g.expr(s.Value)
			var sn, target string
			if strings.HasPrefix(bt, "structptr:") {
				sn = strings.TrimPrefix(bt, "structptr:")
				target = fmt.Sprintf("(%s)->%s", bref, cIdent(s.Field))
			} else if strings.HasPrefix(bt, "ref:") {
				sn = strings.TrimPrefix(bt, "ref:")
				target = fmt.Sprintf("(%s)->%s", bref, cIdent(s.Field))
			} else if strings.HasPrefix(bt, "struct:") {
				sn = strings.TrimPrefix(bt, "struct:")
				target = fmt.Sprintf("(%s).%s", bref, cIdent(s.Field))
			} else {
				g.flushPre(indent)
				g.fail(s.Span, "field assignment on non-struct %q (%s)", s.Base, bt)
				g.flushTemps(indent)
				break
			}
			ft := g.fieldValTy(sn, s.Field)
			vcv := g.coerce(vc, vt, ft)
			g.flushPre(indent)
			// Evaluate RHS into a local temporary BEFORE loading/checking the target Ref[T]
			// so side effects in s.Value (e.g. a closure reassigning `r = new(...)`) cannot UAF `r`.
			fmt.Fprintf(buf, "%s{\n%s    %s _fval = %s;\n", indent, indent, cType(ft), vcv)
			if g.isManagedRC(ft) {
				fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc("_fval", ft))
			}
			if strings.HasPrefix(bt, "ref:") {
				rm := g.meaning.Refs[s]
				if rm == nil || rm.NilCheck == nil {
					g.fail(s.Span, "internal: missing lowered Ref check for field write %s.%s", s.Base, s.Field)
				} else if rm.IsMutRef {
					if rm.NilCheck.IsProven() {
						if g.elisions != nil {
							g.elisions.Stats.NonNullElided++
						}
					} else {
						if g.elisions != nil {
							g.elisions.Stats.NonNullKept++
						}
						fmt.Fprintf(buf, "%s    if (%s == NULL) %s;\n", indent, bref, formatCheckFailC(rm.NilCheck.Kind))
					}
				} else {
					fmt.Fprintf(buf, "%s    aion_ref_check_writable(%s);\n", indent, bref)
				}
			}
			if g.isManagedRC(ft) {
				fmt.Fprintf(buf, "%s    %s;\n%s    %s = _fval;\n%s}\n", indent, g.rcDec(target, ft), indent, target, indent)
			} else {
				fmt.Fprintf(buf, "%s    %s = _fval;\n%s}\n", indent, target, indent)
			}
			g.refRules(s, indent)
			g.dropOneUse(s.Value, indent)
			g.flushTemps(indent)
		case *IndexAssignStmt:
			bt := g.lookup(s.Base, s.Span)
			if strings.HasPrefix(bt, "slice:") {
				unpin := g.pinExprs(s.Index, s.Value)
				ic, it := g.expr(s.Index)
				vc, vt := g.expr(s.Value)
				unpin()
				idx := g.val(ic, it, "i64")
				addr := g.find(s.Base).addr()
				im := g.meaning.Indexes[s]
				if im == nil || im.Check == nil {
					g.fail(s.Span, "internal: missing lowered bounds check for index assignment")
				}
				elided := im != nil && im.Check.IsProven()
				if g.elisions != nil {
					if elided {
						g.elisions.Stats.BoundsElided++
					} else {
						g.elisions.Stats.BoundsKept++
					}
				}
				setFn := "_set"
				if elided {
					setFn = "_set_unchecked"
				}
				// Sequence index and value evaluation strictly BEFORE CoW on the target slice
				// so mutating `s.Base` inside `s.Index` or `s.Value` cannot UAF the CoW handle.
				cowExpr := fmt.Sprintf("%s_cow(%s)", cType(bt), addr)
				if !g.cfg.NoProofOpt && g.cowKnownUnique[s.Base] {
					cowExpr = g.find(s.Base).ref()
					if g.elisions != nil {
						g.elisions.Stats.CowElided++
					}
				} else if g.elisions != nil {
					g.elisions.Stats.CowKept++
				}
				if bt == "slice:u8" {
					g.flushPre(indent)
					fmt.Fprintf(buf, "%s{ int64_t _ix = %s; uint8_t _iv = (uint8_t)%s; AionSliceU8%s(%s, _ix, _iv); }\n", indent, idx, g.val(vc, vt, "i64"), setFn, cowExpr)
				} else {
					et := g.sliceElemValTy(bt)
					vcv := g.coerce(vc, vt, et)
					g.flushPre(indent)
					fmt.Fprintf(buf, "%s{ int64_t _ix = %s; %s _iv = %s; %s%s(%s, _ix, _iv); }\n", indent, idx, cType(et), vcv, cType(bt), setFn, cowExpr)
				}
				g.dropOneUse(s.Value, indent)
				g.flushTemps(indent)
				break
			}
			if n, et, ok := arrayValTyParts(bt); ok {
				unpin := g.pinExprs(s.Index, s.Value)
				ic, it := g.expr(s.Index)
				vc, vt := g.expr(s.Value)
				unpin()
				idx := g.val(ic, it, "i64")
				addr := g.find(s.Base).addr()
				im := g.meaning.Indexes[s]
				if im == nil || im.Check == nil {
					g.fail(s.Span, "internal: missing lowered bounds check for array index assignment")
				}
				elided := im != nil && im.Check.IsProven()
				if g.elisions != nil {
					if elided {
						g.elisions.Stats.BoundsElided++
					} else {
						g.elisions.Stats.BoundsKept++
					}
				}
				vcv := g.coerce(vc, vt, et)
				g.flushPre(indent)
				if n == 0 {
					fmt.Fprintf(buf, "%s{ int64_t _ix = %s; %s _iv = %s; (void)_iv; aion_arr_chk(_ix, 0); }\n", indent, idx, cType(et), vcv)
				} else {
					ixUse := fmt.Sprintf("aion_arr_chk(_ix, %d)", n)
					if elided {
						ixUse = "_ix"
					}
					if g.isManagedRC(et) {
						fmt.Fprintf(buf, "%s{ int64_t _ix = %s; %s _iv = %s; %s* _slot = &((*(%s)).data[%s]); %s; %s _old = *_slot; *_slot = _iv; %s; }\n",
							indent, idx, cType(et), vcv, cType(et), addr, ixUse, g.rcInc("_iv", et), cType(et), g.rcDec("_old", et))
					} else {
						fmt.Fprintf(buf, "%s{ int64_t _ix = %s; %s _iv = %s; (*(%s)).data[%s] = _iv; }\n",
							indent, idx, cType(et), vcv, addr, ixUse)
					}
				}
				g.flushTemps(indent)
				break
			}
			g.fail(s.Span, "index assignment on non-slice %q (%s)", s.Base, bt)
		case *ReturnStmt:
			g.ret(s, indent, arena)
		case *IfStmt:
			c, t := g.expr(s.Cond)
			if len(g.stmtTemps) > 0 || g.stmtPre.Len() > 0 {
				g.flushPre(indent)
				g.tempSeq++
				cv := fmt.Sprintf("_cond_%d", g.tempSeq)
				fmt.Fprintf(buf, "%sint %s = (%s) ? 1 : 0;\n", indent, cv, g.val(c, t, t))
				g.flushTemps(indent)
				fmt.Fprintf(buf, "%sif (%s) {\n", indent, cv)
			} else {
				fmt.Fprintf(buf, "%sif (%s) {\n", indent, g.val(c, t, t))
			}
			g.block(s.Then, indent+"    ", arena, true)
			if len(s.Else) > 0 {
				fmt.Fprintf(buf, "%s} else {\n", indent)
				g.block(s.Else, indent+"    ", arena, true)
			}
			fmt.Fprintf(buf, "%s}\n", indent)
		case *MatchStmt:
			g.emitMatch(s, indent, arena)
		case *SwitchStmt:
			g.emitSwitch(s, indent, arena)
		case *WhileStmt:
			for invIdx, inv := range s.Invariants {
				k := invKey{stmt: s, idx: invIdx}
				if g.meaning.InvSpecOnly[k] {
					continue
				}
				pair, ok := g.meaning.InvLink[k]
				if !ok || pair[0] == nil {
					g.fail(inv.Span, "internal: missing lowered loop invariant entry check")
					continue
				}
				if pair[0].IsProven() {
					if g.elisions != nil {
						g.elisions.Stats.InvariantsElided++
					}
					continue
				}
				if g.elisions != nil {
					g.elisions.Stats.InvariantsKept++
				}
				ic, it := g.expr(inv.Expr)
				g.flushPre(indent)
				fmt.Fprintf(buf, "%sif (!(%s)) %s;\n", indent, g.val(ic, it, it), formatCheckFailC(pair[0].Kind, pair[0].Span.Line))
				g.flushTemps(indent)
			}
			hoistedCows := g.loopCowHoistTargets(s)
			c, t := g.expr(s.Cond)
			condC := g.val(c, t, t)
			doWhileHoist := len(hoistedCows) > 0 && len(g.stmtTemps) == 0 && g.stmtPre.Len() == 0 && g.exprIsNonTrappingForLICM(s.Cond)
			loopIndent := indent
			if doWhileHoist {
				fmt.Fprintf(buf, "%sif (%s) {\n", indent, condC)
				for _, nm := range hoistedCows {
					v := g.find(nm)
					fmt.Fprintf(buf, "%s    (void)%s_cow(%s);\n", indent, cType(v.ty), v.addr())
					if g.cowKnownUnique == nil {
						g.cowKnownUnique = map[string]bool{}
					}
					g.cowKnownUnique[nm] = true
				}
				fmt.Fprintf(buf, "%s    do {\n", indent)
				loopIndent = indent + "    "
			} else if len(g.stmtTemps) > 0 || g.stmtPre.Len() > 0 {
				fmt.Fprintf(buf, "%swhile (1) {\n", indent)
				g.flushPre(indent + "    ")
				g.tempSeq++
				cv := fmt.Sprintf("_wcond_%d", g.tempSeq)
				fmt.Fprintf(buf, "%s    int %s = (%s) ? 1 : 0;\n", indent, cv, condC)
				g.flushTemps(indent + "    ")
				fmt.Fprintf(buf, "%s    if (!%s) break;\n", indent, cv)
			} else {
				fmt.Fprintf(buf, "%swhile (%s) {\n", indent, condC)
			}
			g.openLoopDefers(s)
			g.tempSeq++
			loopID := g.tempSeq
			breakTarget := &ctrlTarget{scopeIdx: len(g.scopes), label: fmt.Sprintf("__aion_break_%d", loopID)}
			contTarget := &ctrlTarget{scopeIdx: len(g.scopes), label: fmt.Sprintf("__aion_cont_%d", loopID)}
			g.breakTargets = append(g.breakTargets, breakTarget)
			g.contTargets = append(g.contTargets, contTarget)
			g.block(s.Body, loopIndent+"    ", arena, true)
			g.breakTargets = g.breakTargets[:len(g.breakTargets)-1]
			g.contTargets = g.contTargets[:len(g.contTargets)-1]
			if contTarget.used {
				fmt.Fprintf(buf, "%s    %s: ;\n", loopIndent, contTarget.label)
			}
			for invIdx, inv := range s.Invariants {
				k := invKey{stmt: s, idx: invIdx}
				if g.meaning.InvSpecOnly[k] {
					continue
				}
				pair, ok := g.meaning.InvLink[k]
				if !ok || pair[1] == nil {
					g.fail(inv.Span, "internal: missing lowered loop invariant body check")
					continue
				}
				if pair[1].IsProven() {
					if g.elisions != nil {
						g.elisions.Stats.InvariantsElided++
					}
					continue
				}
				if g.elisions != nil {
					g.elisions.Stats.InvariantsKept++
				}
				ic, it := g.expr(inv.Expr)
				g.flushPre(loopIndent + "    ")
				fmt.Fprintf(buf, "%s    if (!(%s)) %s;\n", loopIndent, g.val(ic, it, it), formatCheckFailC(pair[1].Kind, pair[1].Span.Line))
				g.flushTemps(loopIndent + "    ")
			}
			if bl, ok := s.Cond.(*BoolLitExpr); ok && bl.Val && !g.stmtsNeedTrace(s.Body) {
				fmt.Fprintf(buf, "#if defined(__GNUC__) || defined(__clang__)\n%s    __asm__ volatile(\"\");\n#endif\n", loopIndent)
			}
			if doWhileHoist {
				fmt.Fprintf(buf, "%s} while (%s);\n", loopIndent, condC)
				fmt.Fprintf(buf, "%s}\n", indent)
				for _, nm := range hoistedCows {
					delete(g.cowKnownUnique, nm)
				}
			} else {
				fmt.Fprintf(buf, "%s}\n", indent)
			}
			if breakTarget.used {
				fmt.Fprintf(buf, "%s%s: ;\n", indent, breakTarget.label)
			}
		case *BreakStmt:
			if len(g.breakTargets) > 0 {
				target := g.breakTargets[len(g.breakTargets)-1]
				for i := len(g.scopes) - 1; i >= target.scopeIdx; i-- {
					g.emitScopeCleanup(buf, indent, g.scopes[i])
				}
				target.used = true
				fmt.Fprintf(buf, "%sgoto %s;\n", indent, target.label)
			} else {
				fmt.Fprintf(buf, "%sbreak;\n", indent)
			}
		case *ContinueStmt:
			if len(g.contTargets) > 0 {
				target := g.contTargets[len(g.contTargets)-1]
				for i := len(g.scopes) - 1; i >= target.scopeIdx; i-- {
					g.emitScopeCleanup(buf, indent, g.scopes[i])
				}
				target.used = true
				fmt.Fprintf(buf, "%sgoto %s;\n", indent, target.label)
			} else {
				fmt.Fprintf(buf, "%scontinue;\n", indent)
			}
		case *DeferStmt:
			g.registerDefer(s, indent)
		case *RegionStmt:
			g.tempSeq++
			arenaVar := fmt.Sprintf("_arena_%d_%s", g.tempSeq, s.Name)
			fmt.Fprintf(buf, "%s{\n", indent)
			fmt.Fprintf(buf, "%s    AionArena %s = aion_arena_enter();\n", indent, arenaVar)
			g.push()
			arenaScope := g.scopes[len(g.scopes)-1]
			arenaScope.cleanupLines = append(arenaScope.cleanupLines, fmt.Sprintf("aion_arena_exit(&%s);", arenaVar))
			g.block(s.Body, indent+"    ", "", true)
			g.emitScopeCleanup(buf, indent+"    ", arenaScope)
			g.scopes = g.scopes[:len(g.scopes)-1]
			fmt.Fprintf(buf, "%s}\n", indent)
		case *WithStmt:
			fmt.Fprintf(buf, "%s{\n", indent)
			g.push()
			withScope := g.scopes[len(g.scopes)-1]
			inner := indent + "    "
			isPtr := false
			var elemTy string
			preLen := g.stmtPre.Len()
			tempsLen := len(g.stmtTemps)
			cleanupLen := len(withScope.cleanupLines)
			rcLen := len(withScope.ownedRC)
			var addr, ty string
			var ok bool
			near := g.collectAround(func() { addr, ty, ok = g.lvalueAddrEx(s.Target, s.IsMut, withScope) })
			if ok {
				g.preCheck(g.mutUse(s.Target, addr, ty))
				if strings.HasPrefix(ty, "mutex:") {
					g.flushPre(inner)
					g.tempSeq++
					wm := fmt.Sprintf("_wm_%d", g.tempSeq)
					elemTy = g.elemValTyFromKey(strings.TrimPrefix(ty, "mutex:"))
					fmt.Fprintf(buf, "%s%s %s = *(%s);\n", inner, cType(ty), wm, addr)
					fmt.Fprintf(buf, "%sif (%s == NULL) %s;\n", inner, wm, formatCheckFailC(CheckNilMutex))
					fmt.Fprintf(buf, "%s%s;\n", inner, g.rcInc(wm, ty))
					fmt.Fprintf(buf, "%spthread_mutex_lock(&%s->mu);\n", inner, wm)
					v := g.declare(s.Name, elemTy)
					v.ptr = true
					fmt.Fprintf(buf, "%s%s* %s = &%s->val;\n", inner, cType(elemTy), v.c, wm)
					g.flushTemps(inner)
					withScope.cleanupLines = append(withScope.cleanupLines, fmt.Sprintf("pthread_mutex_unlock(&%s->mu);", wm))
					withScope.ownedRC = append(withScope.ownedRC, rcTemp{name: wm, ty: ty})
					isPtr = true
				} else if strings.HasPrefix(ty, "ref:") {
					wr := g.lockWithRef(fmt.Sprintf("*(%s)", addr), ty, s.Target, s.IsMut, withScope)
					g.flushPre(inner)
					v := g.declare(s.Name, ty)
					v.ptr, v.mutRef = s.IsMut, s.IsMut
					if s.IsMut {
						fmt.Fprintf(buf, "%s%s* %s = %s;\n", inner, cType(ty), v.c, addr)
					} else {
						fmt.Fprintf(buf, "%s%s %s = %s;\n", inner, cType(ty), v.c, wr)
					}
					g.flushTemps(inner)
					isPtr = true
				} else {
					g.flushPre(inner)
					v := g.declare(s.Name, ty)
					v.ptr = true
					fmt.Fprintf(buf, "%s%s* %s = %s;\n", inner, cType(ty), v.c, addr)
					g.flushTemps(inner)
					isPtr = true
				}
			} else {
				g.stmtPre.Truncate(preLen)
				g.stmtTemps = g.stmtTemps[:tempsLen]
				withScope.cleanupLines = withScope.cleanupLines[:cleanupLen]
				withScope.ownedRC = withScope.ownedRC[:rcLen]
			}
			if !isPtr {
				tc, ty := g.expr(s.Target)
				if strings.HasPrefix(ty, "mutex:") {
					g.flushPre(inner)
					g.tempSeq++
					wm := fmt.Sprintf("_wm_%d", g.tempSeq)
					elemTy = g.elemValTyFromKey(strings.TrimPrefix(ty, "mutex:"))
					fmt.Fprintf(buf, "%s%s %s = %s;\n", inner, cType(ty), wm, tc)
					fmt.Fprintf(buf, "%sif (%s == NULL) %s;\n", inner, wm, formatCheckFailC(CheckNilMutex))
					fmt.Fprintf(buf, "%s%s;\n", inner, g.rcInc(wm, ty))
					fmt.Fprintf(buf, "%spthread_mutex_lock(&%s->mu);\n", inner, wm)
					v := g.declare(s.Name, elemTy)
					v.ptr = true
					fmt.Fprintf(buf, "%s%s* %s = &%s->val;\n", inner, cType(elemTy), v.c, wm)
					g.flushTemps(inner)
					withScope.cleanupLines = append(withScope.cleanupLines, fmt.Sprintf("pthread_mutex_unlock(&%s->mu);", wm))
					withScope.ownedRC = append(withScope.ownedRC, rcTemp{name: wm, ty: ty})
					isPtr = true
				} else if strings.HasPrefix(ty, "ref:") {
					wr := g.lockWithRef(tc, ty, s.Target, s.IsMut, withScope)
					g.flushPre(inner)
					v := g.declare(s.Name, ty)
					v.mutRef = s.IsMut
					fmt.Fprintf(buf, "%s%s %s = %s;\n", inner, cType(ty), v.c, wr)
					g.flushTemps(inner)
				} else {
					g.flushPre(inner)
					v := g.declare(s.Name, ty)
					fmt.Fprintf(buf, "%s%s %s = %s;\n", inner, cType(ty), v.c, tc)
					if g.isManagedRC(ty) {
						fmt.Fprintf(buf, "%s%s;\n", inner, g.rcInc(v.c, ty))
						withScope.ownedRC = append(withScope.ownedRC, rcTemp{name: v.c, ty: ty})
					}
					g.flushTemps(inner)
				}
			}
			if !ok {
				near = nil
			}
			g.withRules(s, withScope, near)
			g.block(s.Body, inner, arena, true)
			g.emitScopeCleanup(buf, inner, withScope)
			g.scopes = g.scopes[:len(g.scopes)-1]
			fmt.Fprintf(buf, "%s}\n", indent)
			if s.Assign {
				g.dropOneUse(storedValue(s.Body[len(s.Body)-1]), indent)
			}
		case *ExprStmt:
			g.discard(s.Expr, indent)
		}
	}
	if scoped {
		sc := g.scopes[len(g.scopes)-1]
		g.emitScopeCleanup(buf, indent, sc)
		g.scopes = g.scopes[:len(g.scopes)-1]
	}
}

// multiCall evaluates ce, a call with n results, into a new C struct variable with fields r0..rn-1.
// The caller owns every result and flushes the statement temporaries.
func (g *cgen) multiCall(ce *CallExpr, n int, indent string) (string, []string, bool) {
	var retC, callC string
	var tys []string
	var externFn *FnDecl
	var externNear []around
	if fn, args, ok := g.resolveCall(ce); ok {
		if len(fn.RetTypes) != n || n < 2 {
			return "", nil, false
		}
		retC = "AionRet_" + mangleIdent(fn.Name)
		defer g.pinCallArgs(nil, fn, args)()
		if g.needsProtectedCall(fn, args) {
			callC = g.emitProtectedCallExpr(fn, cFuncName(fn.Name), "", args, retC, false)
		} else if fn.ExternABI != "" {
			externFn = fn
			var argStr string
			externNear = g.collectAround(func() { argStr = g.args(fn, args) })
			callC = fmt.Sprintf("%s(%s)", cFuncName(fn.Name), argStr)
		} else {
			callC = fmt.Sprintf("%s(%s)", cFuncName(fn.Name), g.args(fn, args))
		}
		for _, rt := range fn.RetTypes {
			tys = append(tys, g.valTy(rt))
		}
	} else if ty, im := g.ifaceMethodOf(ce); im != nil {
		if len(im.RetTypes) != n || n < 2 {
			return "", nil, false
		}
		recv, _, _ := strings.Cut(ce.Callee, ".")
		retC = g.ifaceRetC(strings.TrimPrefix(ty, "iface:"), *im)
		if callC, ok = g.ifaceCallC(recv, ty, *im, ce); !ok {
			return "", nil, false
		}
		for _, rt := range im.RetTypes {
			tys = append(tys, g.valTy(rt))
		}
	} else if g.isBuiltinCall(ce.Callee) && ce.Callee == "idmap_get" && len(ce.Args) == 2 && n == 2 {
		if unpin := g.pinBuiltinArgs(ce); unpin != nil {
			defer unpin()
		}
		mc, _ := g.expr(ce.Args[0].Expr)
		kc, _ := g.expr(ce.Args[1].Expr)
		retC = "AionIdMap_GetRes"
		callC = fmt.Sprintf("AionIdMap_get(%s, (void*)(%s))", mc, kc)
		tys = []string{"i64", "bool"}
	} else if g.isBuiltinCall(ce.Callee) && strings.HasPrefix(ce.Callee, "chan_") && strings.Contains(ce.Callee, "recv") && len(ce.Args) > 0 && n == 2 {
		if unpin := g.pinBuiltinArgs(ce); unpin != nil {
			defer unpin()
		}
		chC, chT := g.expr(ce.Args[0].Expr)
		if !strings.HasPrefix(chT, "chan:") {
			return "", nil, false
		}
		retC = chanCType(chT) + "_RecvRes"
		callC = fmt.Sprintf("%s_%s(%s)", chanCType(chT), strings.TrimPrefix(ce.Callee, "chan_"), chC)
		if ce.Callee == "chan_recv_timeout" {
			tc, tt := g.expr(ce.Args[1].Expr)
			callC = fmt.Sprintf("%s_recv_timeout(%s, %s)", chanCType(chT), chC, g.val(tc, tt, "i64"))
		}
		tys = []string{g.elemValTyFromKey(strings.TrimPrefix(chT, "chan:")), "bool"}
	} else {
		return "", nil, false
	}
	g.flushPre(indent)
	g.tempSeq++
	mr := fmt.Sprintf("_mr_%d", g.tempSeq)
	fmt.Fprintf(g.buf, "%s%s %s = %s;\n", indent, retC, mr, callC)
	if externFn != nil {
		lines := append(g.lent, g.aroundChecks(ruleKey{node: ce}, ce.Span, externNear)...)
		g.lent = nil
		for _, l := range lines {
			fmt.Fprintf(g.buf, "%s%s\n", indent, l)
		}
		for i, ty := range tys {
			if g.valTyHasEnum(ty) {
				fmt.Fprintf(g.buf, "%sif (AION_UNLIKELY(!%s(&%s.r%d))) aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", indent, enumValidFn(ty), mr, i)
			}
			if g.fnRules != nil && g.holdsRule(ty) {
				if line := g.deepRuleCheck(fmt.Sprintf("&%s.r%d", mr, i), ty, ruleKey{node: ce, name: fmt.Sprintf("r%d", i)}, ce.Span); line != "" {
					fmt.Fprintf(g.buf, "%s%s\n", indent, line)
				}
			}
		}
	}
	return mr, tys, true
}

func (g *cgen) dropResult(c, ty, indent string) {
	if g.isManagedRC(ty) {
		fmt.Fprintf(g.buf, "%s%s;\n", indent, g.rcDec(c, ty))
	}
}

// discard evaluates e for its effects and releases every result.
func (g *cgen) discard(e Expr, indent string) {
	if ce, ok := e.(*CallExpr); ok {
		n := 0
		if fn, _, ok := g.resolveCall(ce); ok {
			n = len(fn.RetTypes)
		} else if _, im := g.ifaceMethodOf(ce); im != nil {
			n = len(im.RetTypes)
		}
		if n > 1 {
			if mr, tys, ok := g.multiCall(ce, n, indent); ok {
				for i, ty := range tys {
					g.dropResult(fmt.Sprintf("%s.r%d", mr, i), ty, indent)
				}
				fmt.Fprintf(g.buf, "%s(void)%s;\n", indent, mr)
				g.flushTemps(indent)
				return
			}
		}
	}
	c, _ := g.expr(e)
	g.flushPre(indent)
	fmt.Fprintf(g.buf, "%s(void)(%s);\n", indent, c)
	g.flushTemps(indent)
}

func (g *cgen) emitMatch(s *MatchStmt, indent, arena string) {
	buf := g.buf
	sc, st := g.expr(s.Expr)
	if !strings.HasPrefix(st, "enum:") {
		g.fail(s.Span, "match on non-enum type %q", st)
		return
	}
	en := strings.TrimPrefix(st, "enum:")
	ed := g.enums[en]
	g.tempSeq++
	mv := fmt.Sprintf("_m_%d", g.tempSeq)
	if s.TryContinuation && len(s.Arms) == 2 && !s.Arms[0].Wildcard && !s.Arms[1].Wildcard {
		okArm, errArm := s.Arms[0], s.Arms[1]
		okTag, errTag := -1, -1
		var okDecl, errDecl EnumVariant
		for i, v := range ed.Variants {
			if v.Name == okArm.Variant {
				okTag, okDecl = i, v
			}
			if v.Name == errArm.Variant {
				errTag, errDecl = i, v
			}
		}
		if okTag >= 0 && errTag >= 0 {
			g.flushPre(indent)
			mvOwned := g.takeOwnedTemp(sc, st)
			fmt.Fprintf(buf, "%s%s %s = %s;\n", indent, cType(st), mv, sc)
			if !mvOwned {
				fmt.Fprintf(buf, "%s%s;\n", indent, g.rcInc(mv, st))
			}
			g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: mv, ty: st})
			g.flushTemps(indent)
			fmt.Fprintf(buf, "%sif (AION_UNLIKELY(%s.tag != %d)) {\n", indent, mv, okTag)
			fmt.Fprintf(buf, "%s    if (AION_UNLIKELY(%s.tag != %d)) aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", indent, mv, errTag)
			g.push()
			if errArm.Binding != "" && errDecl.HasType {
				bt := g.valTy(errDecl.Type)
				v := g.declare(errArm.Binding, bt)
				fmt.Fprintf(buf, "%s    %s %s = %s.u.v_%s;\n", indent, cType(bt), v.c, mv, errDecl.Name)
				if g.isManagedRC(bt) {
					fmt.Fprintf(buf, "%s    %s.tag = -1;\n", indent, mv)
					g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: v.c, ty: bt})
				}
			}
			g.block(errArm.Body, indent+"    ", arena, false)
			errScope := g.scopes[len(g.scopes)-1]
			for i := len(errScope.ownedRC) - 1; i >= 0; i-- {
				rc := errScope.ownedRC[i]
				fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcDec(rc.name, rc.ty))
			}
			g.scopes = g.scopes[:len(g.scopes)-1]
			fmt.Fprintf(buf, "%s}\n", indent)
			if okArm.Binding != "" && okDecl.HasType {
				bt := g.valTy(okDecl.Type)
				v := g.declare(okArm.Binding, bt)
				fmt.Fprintf(buf, "%s%s %s = %s.u.v_%s;\n", indent, cType(bt), v.c, mv, okDecl.Name)
				if g.isManagedRC(bt) {
					fmt.Fprintf(buf, "%s%s.tag = -1;\n", indent, mv)
					g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: v.c, ty: bt})
				}
			}
			g.block(okArm.Body, indent, arena, false)
			return
		}
	}
	fmt.Fprintf(buf, "%s{\n", indent)
	g.push()
	g.flushPre(indent + "    ")
	mvOwned := g.takeOwnedTemp(sc, st)
	fmt.Fprintf(buf, "%s    %s %s = %s;\n", indent, cType(st), mv, sc)
	if !mvOwned {
		fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc(mv, st))
	}
	g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: mv, ty: st})
	g.flushTemps(indent + "    ")

	fmt.Fprintf(buf, "%s    switch (%s.tag) {\n", indent, mv)
	hasWildcard := false
	for _, arm := range s.Arms {
		if arm.Wildcard {
			hasWildcard = true
			fmt.Fprintf(buf, "%s    default: {\n", indent)
			fmt.Fprintf(buf, "%s        if (AION_UNLIKELY((uint32_t)%s.tag >= %dU)) aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", indent, mv, len(ed.Variants))
			g.block(arm.Body, indent+"        ", arena, true)
			fmt.Fprintf(buf, "%s        break;\n%s    }\n", indent, indent)
			continue
		}
		tagIdx := -1
		var vDecl EnumVariant
		for i, v := range ed.Variants {
			if v.Name == arm.Variant {
				tagIdx = i
				vDecl = v
				break
			}
		}
		if tagIdx < 0 {
			g.fail(arm.Span, "unknown variant %q of enum %q", arm.Variant, en)
			continue
		}
		fmt.Fprintf(buf, "%s    case %d: {\n", indent, tagIdx)
		g.push()
		if arm.Binding != "" && vDecl.HasType {
			bt := g.valTy(vDecl.Type)
			v := g.declare(arm.Binding, bt)
			fmt.Fprintf(buf, "%s        %s %s = %s.u.v_%s;\n", indent, cType(bt), v.c, mv, vDecl.Name)
			if g.isManagedRC(bt) {
				// Transfer ownership of the payload directly from compiler temp `mv` into `arm.Binding`;
				// invalidating `mv.tag = -1` makes the outer `aion_enum_*_dec(mv)` a no-op.
				fmt.Fprintf(buf, "%s        %s.tag = -1;\n", indent, mv)
				g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: v.c, ty: bt})
			}
		}
		g.block(arm.Body, indent+"        ", arena, false)
		armScope := g.scopes[len(g.scopes)-1]
		for i := len(armScope.ownedRC) - 1; i >= 0; i-- {
			rc := armScope.ownedRC[i]
			fmt.Fprintf(buf, "%s        %s;\n", indent, g.rcDec(rc.name, rc.ty))
		}
		g.scopes = g.scopes[:len(g.scopes)-1]
		fmt.Fprintf(buf, "%s        break;\n%s    }\n", indent, indent)
	}
	if !hasWildcard {
		fmt.Fprintf(buf, "%s    default: aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", indent)
	}
	fmt.Fprintf(buf, "%s    }\n", indent)
	mScope := g.scopes[len(g.scopes)-1]
	for i := len(mScope.ownedRC) - 1; i >= 0; i-- {
		rc := mScope.ownedRC[i]
		fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcDec(rc.name, rc.ty))
	}
	g.scopes = g.scopes[:len(g.scopes)-1]
	fmt.Fprintf(buf, "%s}\n", indent)
}

func (g *cgen) emitReturnUnwindAndEnsures(indent string, isMulti bool, skipRCName string) {
	buf := g.buf
	// Unwind nested scopes (releasing inner `with mut` Mutex/Ref locks and `region` arenas)
	// BEFORE running function-exit defers, then unwind top-level function locals (scope 0) AFTER defers.
	for i := len(g.scopes) - 1; i >= 1; i-- {
		g.emitScopeCleanupSkip(buf, indent, g.scopes[i], skipRCName)
	}
	g.emitDefers(indent)
	if len(g.scopes) > 0 {
		g.emitScopeCleanupSkip(buf, indent, g.scopes[0], skipRCName)
	}
	g.exitRules(buf, indent)
	savedScopes := g.scopes
	g.scopes = []*cscope{{vars: g.paramVars}}
	g.push()
	results := g.scopes[1].vars
	if isMulti {
		for i, rt := range g.fn.RetTypes {
			results[fmt.Sprintf("r%d", i)] = &cvar{ty: g.valTy(rt), c: fmt.Sprintf("_ret.r%d", i)}
		}
	} else {
		results["result"] = &cvar{ty: g.valTy(g.fn.RetType), c: "_ret"}
	}
	g.inEnsures = true
	g.usePre = false
	fm := g.meaning.Fns[g.fn]
	if fm == nil {
		g.fail(g.fn.Span, "internal: missing lowered FnMeaning for %q", g.fn.Name)
	} else {
		for _, chk := range fm.Ensures {
			if chk.IsProven() && len(g.defers) == 0 {
				if g.elisions != nil {
					g.elisions.Stats.PostcondElided++
				}
				continue
			}
			if g.elisions != nil {
				g.elisions.Stats.PostcondKept++
			}
			ec, et := g.expr(chk.CondExpr)
			g.flushPre(indent)
			fmt.Fprintf(buf, "%sif (!(%s)) %s;\n", indent, g.val(ec, et, et), formatCheckFailC(chk.Kind, g.fn.Name, chk.Span.Line))
			g.flushTemps(indent)
		}
	}
	for _, snap := range g.preSnapshotRCs {
		fmt.Fprintf(buf, "%s%s;\n", indent, g.rcDec(snap.name, snap.ty))
	}
	g.scopes = savedScopes
	g.inEnsures = false
	g.usePre = false
}

// ret releases managed RC locals in open scopes, exits the active arena,
// and checks ensures against pre-state snapshots.
func (g *cgen) ret(s *ReturnStmt, indent, arena string) {
	buf := g.buf
	if len(g.fn.RetTypes) > 1 {
		if len(s.Values) == 0 && s.Value != nil {
			ce, ok := s.Value.(*CallExpr)
			if !ok {
				g.fail(s.Span, "multi-return forwarding requires a function call")
				return
			}
			fmt.Fprintf(buf, "%s{\n", indent)
			mr, _, ok := g.multiCall(ce, len(g.fn.RetTypes), indent+"    ")
			if !ok {
				g.fail(s.Span, "multi-return forwarding callee mismatch: %q", ce.Callee)
				return
			}
			fmt.Fprintf(buf, "%s    AionRet_%s _ret;\n", indent, mangleIdent(g.fn.Name))
			for i := range g.fn.RetTypes {
				fmt.Fprintf(buf, "%s    _ret.r%d = %s.r%d;\n", indent, i, mr, i)
			}
			g.flushTemps(indent + "    ")
			g.emitReturnUnwindAndEnsures(indent+"    ", true, "")
			if g.traceActive {
				fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
			}
			fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
			return
		}
		defer g.pinExprs(s.Values...)()
		vcs := make([]string, len(s.Values))
		for i, v := range s.Values {
			c, t := g.expr(v)
			vcs[i] = g.coerce(c, t, g.valTy(g.fn.RetTypes[i]))
		}
		fmt.Fprintf(buf, "%s{\n", indent)
		g.flushPre(indent + "    ")
		fmt.Fprintf(buf, "%s    AionRet_%s _ret;\n", indent, mangleIdent(g.fn.Name))
		for i, rt := range g.fn.RetTypes {
			ti := g.valTy(rt)
			fmt.Fprintf(buf, "%s    _ret.r%d = %s;\n", indent, i, vcs[i])
			if g.isManagedRC(ti) {
				fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc(fmt.Sprintf("_ret.r%d", i), ti))
			}
		}
		g.flushTemps(indent + "    ")
		g.emitReturnUnwindAndEnsures(indent+"    ", true, "")
		if g.traceActive {
			fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
		}
		fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
		return
	}
	retTy := g.valTy(g.fn.RetType)
	// Fast path 1: `return x` moving an owned local variable directly into `_ret` (0 inc, 0 dec on this path).
	if movedC, ok := g.canMoveReturnLocal(s.Value, retTy); ok {
		fmt.Fprintf(buf, "%s{\n", indent)
		fmt.Fprintf(buf, "%s    %s _ret = %s;\n", indent, cType(retTy), movedC)
		g.emitReturnUnwindAndEnsures(indent+"    ", false, movedC)
		if g.traceActive {
			fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
		}
		fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
		return
	}
	// Fast path 2: `return Enum.Variant(x)` moving an owned local `x` straight into the returned enum.
	if ce, ok := s.Value.(*CallExpr); ok && len(ce.Args) == 1 && strings.HasPrefix(retTy, "enum:") {
		if idx := strings.LastIndexByte(ce.Callee, '.'); idx > 0 {
			en := strings.TrimPrefix(retTy, "enum:")
			if ce.Callee[:idx] == en {
				if ed := g.enums[en]; ed != nil {
					methName := ce.Callee[idx+1:]
					for _, v := range ed.Variants {
						if v.Name == methName && v.HasType {
							pt := g.valTy(v.Type)
							if movedC, ok2 := g.canMoveReturnLocal(ce.Args[0].Expr, pt); ok2 {
								fmt.Fprintf(buf, "%s{\n", indent)
								fmt.Fprintf(buf, "%s    %s _ret = aion_enum_%s_make_move_%s(%s);\n", indent, cType(retTy), ed.Name, v.Name, movedC)
								g.emitReturnUnwindAndEnsures(indent+"    ", false, movedC)
								if g.traceActive {
									fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
								}
								fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
								return
							}
							break
						}
					}
				}
			}
		}
	}
	c, t := g.expr(s.Value)
	cv := g.coerce(c, t, retTy)
	fmt.Fprintf(buf, "%s{\n", indent)
	g.flushPre(indent + "    ")
	if g.isManagedRC(retTy) {
		fmt.Fprintf(buf, "%s    %s _ret = %s;\n", indent, cType(retTy), cv)
		if !g.takeOwnedTemp(cv, retTy) {
			fmt.Fprintf(buf, "%s    %s;\n", indent, g.rcInc("_ret", retTy))
		}
	} else {
		fmt.Fprintf(buf, "%s    %s _ret = %s;\n", indent, cType(retTy), cv)
	}
	g.flushTemps(indent + "    ")
	g.emitReturnUnwindAndEnsures(indent+"    ", false, "")
	if g.traceActive {
		fmt.Fprintf(buf, "%s    aion_trace_pop();\n", indent)
	}
	fmt.Fprintf(buf, "%s    return _ret;\n%s}\n", indent, indent)
}

// coerce converts an expression of type t to want, hoisting an RC fat pointer when boxing to an interface.
func (g *cgen) coerce(c, t, want string) string {
	if strings.HasPrefix(want, "iface:") && t != want {
		iname := strings.TrimPrefix(want, "iface:")
		base, sn, _ := strings.Cut(t, ":")
		if id := g.ifaces[iname]; id != nil && (base == "struct" || base == "structptr" || base == "ref") && !g.implementsIface(sn, id) {
			g.fail(Span{}, "type %s does not implement %s: a method is missing or its signature differs", sn, iname)
			return "0"
		}
		if id := g.ifaces[iname]; id != nil && base == "iface" && !g.ifaceUpcastsTo(g.ifaces[sn], id) {
			g.fail(Span{}, "interface %s cannot upcast to %s: a method is missing or its signature differs", sn, iname)
			return "0"
		}
		switch {
		case t == "nil":
			return fmt.Sprintf("((AionIface_%s){0})", iname)
		case strings.HasPrefix(t, "iface:"):
			sn := strings.TrimPrefix(t, "iface:")
			return g.hoistTemp(fmt.Sprintf("aion_iface_%s_from_iface_%s(%s)", iname, sn, c), want)
		case strings.HasPrefix(t, "struct:"):
			sn := strings.TrimPrefix(t, "struct:")
			if mfn, mname := ifaceNeedsRef(g.funcs, sn, g.ifaces[iname]); mfn != nil {
				g.fail(Span{}, "type %q does not implement interface %q: method %q requires Ref[%s]", sn, iname, mname, sn)
				return "0"
			}
			return g.hoistTemp(fmt.Sprintf("aion_iface_%s_from_%s(%s)", iname, sn, c), want)
		case strings.HasPrefix(t, "structptr:"):
			sn := strings.TrimPrefix(t, "structptr:")
			if mfn, mname := ifaceNeedsRef(g.funcs, sn, g.ifaces[iname]); mfn != nil {
				g.fail(Span{}, "type %q does not implement interface %q: method %q requires Ref[%s]", sn, iname, mname, sn)
				return "0"
			}
			return g.hoistTemp(fmt.Sprintf("aion_iface_%s_from_%s(*%s)", iname, sn, c), want)
		case strings.HasPrefix(t, "ref:"):
			sn := strings.TrimPrefix(t, "ref:")
			return g.hoistTemp(fmt.Sprintf("aion_iface_%s_from_Ref_%s(%s)", iname, sn, c), want)
		}
	}
	return g.val(c, t, want)
}

// val converts an expression of type t to a plain C value of type want.
func (g *cgen) val(c, t, want string) string {
	if t == "nil" {
		if strings.HasPrefix(want, "fn:") {
			return fmt.Sprintf("((%s){0})", cType(want))
		}
		return "NULL"
	}
	if strings.HasPrefix(t, "structptr:") && want == "struct:"+strings.TrimPrefix(t, "structptr:") {
		return "(*" + c + ")"
	}
	if t == "wide" && isIntType(want) {
		return fmt.Sprintf("((%s)%s)", cType(want), g.fromWide(c, want))
	}
	if t == want || want == "bool" || (t == "bool" && want == "i64") {
		return c
	}
	if t == "flit" {
		if want == "f32" && !strings.ContainsAny(c, "() ") {
			return c + "f"
		}
		if want == "f64" {
			return c
		}
	}
	if t == "f32" || t == "f64" || t == "flit" {
		switch want {
		case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
			if t == "f32" {
				return fmt.Sprintf("aion_f32_to_%s(%s)", want, c)
			}
			return fmt.Sprintf("aion_f64_to_%s((double)(%s))", want, c)
		}
	}
	if strings.HasPrefix(want, "map:") || strings.HasPrefix(want, "slice:") || strings.HasPrefix(want, "ref:") ||
		strings.HasPrefix(want, "chan:") || strings.HasPrefix(want, "mutex:") || strings.HasPrefix(want, "struct:") ||
		strings.HasPrefix(want, "enum:") || strings.HasPrefix(want, "iface:") || strings.HasPrefix(want, "fn:") ||
		strings.HasPrefix(want, "cap:") || want == "str" || want == "idmap" || t == "idmap" || want == "weak" || t == "weak" || isSimdType(want) {
		g.fail(Span{}, "type mismatch: cannot cast %q to %q", t, want)
		return c
	}
	return fmt.Sprintf("((%s)%s)", cType(want), c)
}

func unify(a, b string) string {
	switch {
	case a == "f64" || b == "f64":
		return "f64"
	case a == "f32" || b == "f32":
		return "f32"
	case a == "flit" && b == "flit":
		return "flit"
	case a == "flit" || b == "flit":
		return "f32"
	case a == b && (a == "i8" || a == "i16" || a == "i32" || a == "u8" || a == "u16" || a == "u32" || a == "u64"):
		return a
	}
	return "i64"
}

func (g *cgen) unknownVar(sp Span, what, name string) {
	if g.inDefer {
		g.fail(sp, "a deferred statement runs when the function returns, where %q no longer exists: declare it outside the inner block", name)
		return
	}
	g.fail(sp, "unknown %s %q", what, name)
}
