package viperemit

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

func (g *vipergen) emitStmt(buf *bytes.Buffer, st Stmt, ind string) {
	if st == nil {
		return
	}
	switch s := st.(type) {
	case *VarDeclStmt:
		if fl, isFl := s.Init.(*FnLitExpr); isFl {
			g.fnLitBindings[s.Name] = fl
			g.snapshotClosureByValCaptures(buf, ind, s.Name, fl)
		} else {
			delete(g.fnLitBindings, s.Name)
			delete(g.fnLitCaptures, s.Name)
		}
		var valExpr string
		var initTy TypeRef
		prevGhostDecl := g.inGhost
		if s.Ghost {
			g.inGhost = true
		}
		if s.Init != nil {
			valExpr, initTy = g.evalExpr(buf, ind, s.Init)
		}
		g.inGhost = prevGhostDecl
		ty := initTy
		if ty.Name == viperFloatLitTy {
			ty = TypeRef{Name: "f32"}
		}
		if s.Type != nil && s.Type.Name != "" {
			ty = *s.Type
		}
		if ty.Name == "" {
			ty = TypeRef{Name: "i64"}
		}
		if s.Init == nil {
			valExpr = g.viperDefaultVal(ty)
			if !s.Ghost {
				g.assertZero(buf, ind, s.Span, ty, "")
			}
		} else {
			valExpr = g.flowInto(buf, ind, s.Span, s.Init, valExpr, initTy, ty)
		}
		if s.Name == "_" {
			return
		}
		vt := g.viperType(ty)
		if vt == "" {
			vt = "Int"
		}
		vn := g.declareLocal(s.Name, ty)
		if s.Ghost || g.inGhost {
			sc := g.scopes[len(g.scopes)-1]
			e := sc[s.Name]
			e.isGhost = true
			sc[s.Name] = e
		}
		if ty.Name == "Ref" {
			if fe, isFE := s.Init.(*FieldExpr); isFE {
				if baseID, isID := fe.X.(*IdentExpr); isID {
					if baseEntry, okB := g.lookupVarEntry(baseID.Name); okB {
						if baseEntry.isRef {
							if bsd, okS := g.structs[baseEntry.refType]; okS && !g.refUsesPredicate(bsd) {
								sc := g.scopes[len(g.scopes)-1]
								e := sc[s.Name]
								e.refFieldBase = baseEntry.vName
								e.refFieldHeap = viperHeapField(bsd.Name, fe.Field)
								sc[s.Name] = e
							}
						} else if bsd, okS := g.structs[baseEntry.ty.Name]; okS {
							sc := g.scopes[len(g.scopes)-1]
							e := sc[s.Name]
							e.refFieldBase = baseEntry.vName
							e.refFieldHeap = viperADTField(bsd.Name, fe.Field)
							sc[s.Name] = e
						}
					}
				}
			}
		}
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, valExpr)

	case *ConstDeclStmt:
		for _, cd := range s.Decls {
			if cd.Init == nil {
				continue
			}
			valExpr, initTy := g.evalExpr(buf, ind, cd.Init)
			ty := initTy
			if cd.Type != nil && cd.Type.Name != "" {
				ty = *cd.Type
			}
			if ty.Name == "" {
				ty = TypeRef{Name: "i64"}
			}
			valExpr = g.coerceNarrowInt(cd.Init, valExpr, initTy.Name, ty.Name)
			vt := g.viperType(ty)
			if vt == "" {
				vt = "Int"
			}
			vn := g.declareLocal(cd.Name, ty)
			fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
			fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, valExpr)
		}

	case *MultiVarDeclStmt:
		vals, tys := g.evalMultiExpr(buf, ind, s.Init, len(s.Names))
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		okGuard := ""
		if ce, isCall := s.Init.(*CallExpr); isCall &&
			(ce.Callee == "chan_recv" || ce.Callee == "chan_try_recv" || ce.Callee == "chan_recv_timeout") &&
			len(s.Names) == 2 && s.Names[0] != "_" && len(vals) >= 2 && len(tys) >= 1 && !g.typeHasZero(tys[0]) {
			okGuard = vals[1]
		}
		for i, nm := range s.Names {
			if nm == "_" || i >= len(vals) {
				continue
			}
			delete(g.fnLitBindings, nm)
			delete(g.fnLitCaptures, nm)
			ty := TypeRef{Name: "i64"}
			if i < len(tys) && tys[i].Name != "" {
				ty = tys[i]
			}
			vt := g.viperType(ty)
			if vt == "" {
				vt = "Int"
			}
			vn := g.declareLocal(nm, ty)
			if i == 0 && okGuard != "" {
				entry := g.scopes[len(g.scopes)-1][nm]
				entry.okVar = okGuard
				g.scopes[len(g.scopes)-1][nm] = entry
			}
			fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
			fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, vals[i])
		}

	case *MultiAssignStmt:
		vals, valTys := g.evalMultiExpr(buf, ind, s.Init, len(s.Names))
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		for i, nm := range s.Names {
			if nm == "_" || i >= len(vals) {
				continue
			}
			delete(g.fnLitBindings, nm)
			delete(g.fnLitCaptures, nm)
			vn := g.lookupVarVName(nm)
			delete(g.persistentUnfolded, vn)
			vExpr := vals[i]
			if entry, ok := g.lookupVarEntry(nm); ok && i < len(valTys) {
				vExpr = g.flowInto(buf, ind, s.Span, nil, vExpr, valTys[i], entry.ty)
			}
			fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, vExpr)
		}

	case *AssignStmt:
		assignedVName := ""
		for si := len(g.scopes) - 1; si >= 0; si-- {
			if e, ok := g.scopes[si][s.Name]; ok {
				assignedVName = e.vName
				e.refFieldBase = ""
				e.refFieldHeap = ""
				g.scopes[si][s.Name] = e
				break
			}
		}
		if assignedVName != "" {
			for si := range g.scopes {
				for nm, e := range g.scopes[si] {
					if e.refFieldBase == assignedVName {
						e.refFieldBase = ""
						e.refFieldHeap = ""
						g.scopes[si][nm] = e
					}
				}
			}
		}
		if fl, isFl := s.Value.(*FnLitExpr); isFl {
			g.fnLitBindings[s.Name] = fl
			g.snapshotClosureByValCaptures(buf, ind, s.Name, fl)
		} else {
			delete(g.fnLitBindings, s.Name)
			delete(g.fnLitCaptures, s.Name)
		}
		valExpr, rhsTy := g.evalExpr(buf, ind, s.Value)
		if s.Name == "_" {
			return
		}
		if entry, ok := g.lookupVarEntry(s.Name); ok {
			valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, rhsTy, entry.ty)
		}
		vn := g.lookupVarVName(s.Name)
		delete(g.persistentUnfolded, vn)
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, valExpr)

	case *FieldAssignStmt:
		valExpr, valTy := g.evalExpr(buf, ind, s.Value)
		entry, ok := g.lookupVarEntry(s.Base)
		if !ok {
			g.refuse(s.Span, "assignment into unknown variable "+s.Base)
			return
		}
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		// Invalidate ANY local Ref alias linked to this reassigned field, regardless of base var name (L3).
		{
			heapFld := ""
			adtFld := ""
			if entry.isRef {
				heapFld = viperHeapField(entry.refType, s.Field)
			} else {
				adtFld = viperADTField(entry.ty.Name, s.Field)
			}
			for si := range g.scopes {
				for nm, e := range g.scopes[si] {
					if e.refFieldHeap != "" && (e.refFieldHeap == heapFld || e.refFieldHeap == adtFld) {
						e.refFieldBase = ""
						e.refFieldHeap = ""
						g.scopes[si][nm] = e
					}
				}
			}
		}
		if entry.isRef {
			if sd, okS := g.structs[entry.refType]; okS {
				for _, fld := range sd.Fields {
					if fld.Name == s.Field {
						valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, valTy, fld.Type)
						break
					}
				}
			}
			if g.opts.CheckOverflow {
				g.markVprLine(buf, "fn", s.Span, "nil_ref", "", s)
				fmt.Fprintf(buf, "%sassert %s != null // nil_ref\n", ind, entry.vName)
			}
			g.storeRefField(buf, ind, entry.vName, entry.refType, s.Field, valExpr)
			g.assertRefRun(buf, ind, s)
		} else if sd, ok2 := g.structs[entry.ty.Name]; ok2 {
			for _, fld := range sd.Fields {
				if fld.Name == s.Field {
					valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, valTy, fld.Type)
					break
				}
			}
			updated := g.structWithFieldUpdated(sd, entry.vName, s.Field, valExpr)
			fmt.Fprintf(buf, "%s%s := %s\n", ind, entry.vName, updated)
		} else {
			g.refuse(s.Span, "field assignment to a value that is not a struct")
		}

	case *IndexAssignStmt:
		idxExpr, idxTy := g.evalExpr(buf, ind, s.Index)
		if g.exprMayMutate(s.Value) {
			idxExpr = g.snapshotExprVal(buf, ind, "idx", idxExpr, idxTy)
		}
		valExpr, valTy := g.evalExpr(buf, ind, s.Value)
		entry, ok := g.lookupVarEntry(s.Base)
		if !ok {
			g.refuse(s.Span, "assignment into unknown variable "+s.Base)
			return
		}
		if entry.ty.Name == "Map" {
			_, vty := g.mapKeyValTypeRefs(entry.ty)
			valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, valTy, vty)
			g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
			fmt.Fprintf(buf, "%s%s := %s[%s := %s]\n", ind, entry.vName, entry.vName, idxExpr, valExpr)
			return
		}
		elemTy := g.sliceElemTypeRef(entry.ty)
		valExpr = g.flowInto(buf, ind, s.Span, s.Value, valExpr, valTy, elemTy)
		if g.opts.CheckOverflow {
			g.markVprLine(buf, "fn", s.Span, "bounds", "", s)
			fmt.Fprintf(buf, "%sassert 0 <= %s && %s < |%s| // bounds\n", ind, idxExpr, idxExpr, entry.vName)
		}
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		setFn := g.ensureSeqSetHelper(entry.ty)
		fmt.Fprintf(buf, "%s%s := %s(%s, %s, %s)\n", ind, entry.vName, setFn, entry.vName, idxExpr, valExpr)

	case *ReturnStmt:
		if len(s.Values) > 0 {
			evald := make([]string, len(s.Values))
			for i, v := range s.Values {
				ev, evTy := g.evalExpr(buf, ind, v)
				if g.curFn != nil && i < len(g.curFn.RetTypes) {
					rt := g.curFn.RetTypes[i]
					ev = g.flowInto(buf, ind, s.Span, v, ev, evTy, rt)
				}
				for j := i + 1; j < len(s.Values); j++ {
					if g.exprMayMutate(s.Values[j]) {
						ev = g.snapshotExprVal(buf, ind, "rv", ev, evTy)
						break
					}
				}
				evald[i] = ev
			}
			for i, ev := range evald {
				fmt.Fprintf(buf, "%sres%d := %s\n", ind, i, ev)
			}
		} else if s.Value != nil {
			ev, evTy := g.evalExpr(buf, ind, s.Value)
			if g.curFn != nil && g.curFn.RetType.Name != "" && g.curFn.RetType.Name != "void" {
				ev = g.flowInto(buf, ind, s.Span, s.Value, ev, evTy, g.curFn.RetType)
				fmt.Fprintf(buf, "%sres0 := %s\n", ind, ev)
			}
		}
		// Flush active with-mut writebacks & LIFO defers before jumping to __ret_end.
		g.emitActiveWritebacks(buf, ind, s.Span, 0)
		g.emitPendingDefers(buf, ind)
		g.usedRetEnd = true
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		fmt.Fprintf(buf, "%sgoto __ret_end\n", ind)

	case *IfStmt:
		condExpr, condTy := g.evalExpr(buf, ind, s.Cond)
		condExpr = g.ensureBoolExpr(condExpr, condTy)
		savedLits := cloneFnLitBindings(g.fnLitBindings)
		savedCaps := cloneFnLitCaptures(g.fnLitCaptures)
		savedUnf := cloneBoolMap(g.persistentUnfolded)
		g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
		fmt.Fprintf(buf, "%sif (%s) {\n", ind, condExpr)
		g.pushScope()
		g.fnLitBindings = cloneFnLitBindings(savedLits)
		g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
		g.persistentUnfolded = cloneBoolMap(savedUnf)
		g.emitBlock(buf, s.Then, ind+"  ")
		g.popScope()
		if len(s.Else) > 0 {
			fmt.Fprintf(buf, "%s} else {\n", ind)
			g.pushScope()
			g.fnLitBindings = cloneFnLitBindings(savedLits)
			g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
			g.persistentUnfolded = cloneBoolMap(savedUnf)
			g.emitBlock(buf, s.Else, ind+"  ")
			g.popScope()
		}
		fmt.Fprintf(buf, "%s}\n", ind)
		g.fnLitBindings = savedLits
		g.fnLitCaptures = savedCaps
		g.persistentUnfolded = savedUnf
		mod := map[string]bool{}
		collectAssigned(s.Then, mod)
		collectAssigned(s.Else, mod)
		for nm := range mod {
			delete(g.fnLitBindings, nm)
			delete(g.fnLitCaptures, nm)
			delete(g.persistentUnfolded, g.lookupVarVName(nm))
		}

	case *WhileStmt:
		savedUnf := g.persistentUnfolded
		g.persistentUnfolded = map[string]bool{}
		g.emitWhileStmt(buf, s, ind)
		g.persistentUnfolded = savedUnf
		mod := map[string]bool{}
		collectAssigned(s.Body, mod)
		for nm := range mod {
			delete(g.persistentUnfolded, g.lookupVarVName(nm))
		}

	case *SwitchStmt:
		savedUnf := g.persistentUnfolded
		g.persistentUnfolded = map[string]bool{}
		g.emitSwitchStmt(buf, s, ind)
		g.persistentUnfolded = savedUnf

	case *MatchStmt:
		savedUnf := g.persistentUnfolded
		g.persistentUnfolded = map[string]bool{}
		g.emitMatchStmt(buf, s, ind)
		g.persistentUnfolded = savedUnf

	case *RegionStmt:
		g.pushScope()
		g.emitBlock(buf, s.Body, ind)
		g.popScope()

	case *GhostBlockStmt:
		prevGhost := g.inGhost
		g.inGhost = true
		g.pushScope()
		g.emitBlock(buf, s.Body, ind)
		g.popScope()
		g.inGhost = prevGhost

	case *WithStmt:
		g.emitWithStmt(buf, s, ind)

	case *BreakStmt:
		if len(g.breakStack) > 0 {
			lp := g.breakStack[len(g.breakStack)-1]
			g.emitActiveWritebacks(buf, ind, s.Span, lp.wbMark)
			lp.usedBreak = true
			g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
			fmt.Fprintf(buf, "%sgoto %s\n", ind, lp.breakLabel)
		}

	case *ContinueStmt:
		if len(g.loopStack) > 0 {
			lp := g.loopStack[len(g.loopStack)-1]
			g.emitActiveWritebacks(buf, ind, s.Span, lp.wbMark)
			if lp.decVar != "" && lp.decExpr != nil {
				g.inSpec = true
				decNext := g.specExpr(lp.decExpr)
				g.inSpec = false
				fmt.Fprintf(buf, "%sassert (%s) < %s // loop_termination_decreases\n", ind, decNext, lp.decVar)
			}
			lp.usedCont = true
			g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
			fmt.Fprintf(buf, "%sgoto %s\n", ind, lp.contLabel)
		}

	case *DeferStmt:
		if len(g.loopStack) > 0 {
			g.refuse(s.Span, "defer inside a loop (it runs once per pass, the translation has one flag)")
			return
		}
		// The deferred statement is lowered at the exit, where inner-block variables are out of scope.
		for _, nm := range stmtIdentNames(s.Stmt) {
			if cur, ok := g.lookupVarEntry(nm); ok && g.scopes[0][nm].vName != cur.vName {
				g.refuse(s.Span, "defer uses variable "+nm+" of an inner block")
				return
			}
		}
		if av, ok := g.deferByNode[s]; ok {
			g.deferSeen[s] = true
			fmt.Fprintf(buf, "%s%s := true\n", ind, av)
		}

	case *ExprStmt:
		_, _ = g.evalExpr(buf, ind, s.Expr)

	default:
		g.refuse(st.StmtSpan(), fmt.Sprintf("statement form %T", st))
	}
}

func (g *vipergen) emitWhileStmt(buf *bytes.Buffer, s *WhileStmt, ind string) {
	// Any closure binding reassigned in the loop body cannot be statically inlined inside or after the loop.
	loopMod := map[string]bool{}
	collectAssigned(s.Body, loopMod)
	for nm := range loopMod {
		delete(g.fnLitBindings, nm)
		delete(g.fnLitCaptures, nm)
	}
	if g.inGhost && len(s.Decreases) == 0 {
		g.markVprLine(buf, "fn", s.Span, "decreases", "", s)
		fmt.Fprintf(buf, "%sassert false // ghost loop requires explicit decreases clause for termination\n", ind)
	}
	loopID := g.freshLabelID()
	lctx := &viperLoopCtx{
		breakLabel: fmt.Sprintf("__loop_break_%d", loopID),
		contLabel:  fmt.Sprintf("__loop_cont_%d", loopID),
		wbMark:     len(g.writebacks),
	}
	g.loopStack = append(g.loopStack, lctx)
	g.breakStack = append(g.breakStack, lctx)

	// If loop condition requires statement-level checks/calls, use `while (true)` + guarded break.
	condIsPure := !g.exprNeedsStmts(s.Cond)
	var condStr string
	if condIsPure {
		var cty TypeRef
		condStr, cty = g.evalExpr(buf, ind, s.Cond)
		condStr = g.ensureBoolExpr(condStr, cty)
	} else {
		condStr = "true"
	}

	// Automatically preserve `|s|` across loop iterations for slices mutated ONLY via
	// in-place element writes (`s[i] = v` or `with mut e := s[i]`), never resized/reassigned.
	type lenKeep struct {
		vName  string
		lenTmp string
	}
	var lenKeeps []lenKeep
	visibleVars := g.visibleVarsSorted()
	for _, entry := range g.loopLengthPreservingSlices(s.Body, visibleVars) {
		lt := g.freshTmp("llen")
		fmt.Fprintf(buf, "%svar %s: Int\n", ind, lt)
		fmt.Fprintf(buf, "%s%s := |%s|\n", ind, lt, entry.vName)
		lenKeeps = append(lenKeeps, lenKeep{vName: entry.vName, lenTmp: lt})
	}

	heldPerms, forgetOutside := g.loopHeldPerms(buf, ind, s, loopMod)
	g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
	fmt.Fprintf(buf, "%swhile (%s)\n", ind, condStr)

	// Carry integer width bounds, length-preserving slice invariants, and Ref[T] permissions across loop iterations!
	for _, entry := range visibleVars {
		if cls, ok := heldPerms[entry.vName]; ok {
			for _, cl := range cls {
				fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
			}
			continue
		}
		if entry.isRef {
			if sd, ok := g.structs[entry.refType]; ok && len(sd.Fields) > 0 {
				// If this local Ref is an alias of a flat outer Ref's field (e.g. `rc := c.raw_conn`),
				// link it to the outer field instead of emitting a duplicate permission invariant.
				if entry.refFieldBase != "" && !loopMod[entry.aionName] {
					baseVisible := false
					baseIsRef := false
					baseAion := ""
					baseStruct := ""
					for _, oe := range visibleVars {
						if oe.vName == entry.refFieldBase && !loopMod[oe.aionName] {
							baseVisible = true
							baseIsRef = oe.isRef
							baseAion = oe.aionName
							if oe.isRef {
								baseStruct = oe.refType
							} else {
								baseStruct = oe.ty.Name
							}
							break
						}
					}
					if baseVisible {
						fieldChanged := false
						astWalk{stmt: func(st Stmt) {
							if fa, okFA := st.(*FieldAssignStmt); okFA && baseStruct != "" {
								if baseIsRef && viperHeapField(baseStruct, fa.Field) == entry.refFieldHeap {
									fieldChanged = true
								} else if !baseIsRef && viperADTField(baseStruct, fa.Field) == entry.refFieldHeap {
									fieldChanged = true
								}
							}
						}, expr: func(ex Expr) {
							if ce, okCE := ex.(*CallExpr); okCE {
								for _, a := range ce.Args {
									if a.Mode == ModeMut {
										if id, okID := a.Expr.(*IdentExpr); okID && id.Name == baseAion {
											fieldChanged = true
										}
									}
								}
							}
						}}.stmts(s.Body)
						if !fieldChanged {
							if baseIsRef {
								// Outer Ref already carries the nested child's heap permission; link only.
								fmt.Fprintf(buf, "%s  invariant %s != null ==> %s == %s.%s\n", ind, entry.refFieldBase, entry.vName, entry.refFieldBase, entry.refFieldHeap)
								continue
							}
							// Outer value struct does not emit its own Ref permission invariant;
							// emit the link equality AND fall through to carry `entry`'s Ref permissions!
							fmt.Fprintf(buf, "%s  invariant %s == %s.%s\n", ind, entry.vName, entry.refFieldBase, entry.refFieldHeap)
						}
					}
				}
				p := Param{Name: entry.aionName, Type: entry.ty, Mode: ModeBorrow}
				isParam := false
				if g.curFn != nil {
					for _, fp := range g.curFn.Params {
						if fp.Name == entry.aionName {
							p.Mode = fp.Mode
							isParam = true
							break
						}
					}
				}
				if !isParam && !g.refUsesPredicate(sd) {
					// Freshly owned local Ref[T] mutated or passed `mut` in the loop needs write permission.
					mutLocal := false
					astWalk{stmt: func(st Stmt) {
						if fa, okFA := st.(*FieldAssignStmt); okFA && fa.Base == entry.aionName {
							mutLocal = true
						}
					}, expr: func(ex Expr) {
						if ce, okCE := ex.(*CallExpr); okCE {
							for _, a := range ce.Args {
								if a.Mode == ModeMut {
									if id, okID := a.Expr.(*IdentExpr); okID && id.Name == entry.aionName {
										mutLocal = true
									}
								}
							}
						}
					}}.stmts(s.Body)
					if mutLocal {
						p.Mode = ModeMut
					}
				}
				cls := g.refParamPermClauses(p, entry.vName)
				if cl := g.openRefClause(entry.vName, sd); cl != "" {
					cls = []string{cl}
				}
				for _, cl := range cls {
					fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
				}
			}
		} else if !entry.isGhost && !g.inGhost {
			if wp := viperIntWidthPred(entry.ty.Name); wp != "" {
				fmt.Fprintf(buf, "%s  invariant %s(%s)\n", ind, wp, entry.vName)
			} else if entry.ty.Name == "str" {
				fmt.Fprintf(buf, "%s  invariant (forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> inU8(%s[__ti]))\n", ind, entry.vName, entry.vName, entry.vName)
			} else if entry.ty.Name == "Slice" {
				if wp := viperIntWidthPred(entry.ty.DType); wp != "" {
					fmt.Fprintf(buf, "%s  invariant (forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> %s(%s[__ti]))\n", ind, entry.vName, entry.vName, wp, entry.vName)
				} else if entry.ty.DType == "str" {
					fmt.Fprintf(buf, "%s  invariant (forall __ti: Int, __tj: Int :: { %s[__ti][__tj] } 0 <= __ti && __ti < |%s| && 0 <= __tj && __tj < |%s[__ti]| ==> inU8(%s[__ti][__tj]))\n", ind, entry.vName, entry.vName, entry.vName, entry.vName)
				} else if _, isStruct := g.structs[entry.ty.DType]; isStruct {
					for _, cl := range g.valueTypeBoundsClauses(entry.ty, entry.vName) {
						fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
					}
				} else if _, isEnum := g.enums[entry.ty.DType]; isEnum {
					for _, cl := range g.valueTypeBoundsClauses(entry.ty, entry.vName) {
						fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
					}
				}
			} else if entry.ty.Name == "Map" {
				for _, cl := range g.valueTypeBoundsClauses(entry.ty, entry.vName) {
					fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
				}
			} else if _, isStruct := g.structs[entry.ty.Name]; isStruct {
				for _, cl := range g.valueTypeBoundsClauses(entry.ty, entry.vName) {
					if entry.okVar != "" {
						cl = fmt.Sprintf("(%s ==> (%s))", entry.okVar, cl)
					}
					fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
				}
			} else if _, isEnum := g.enums[entry.ty.Name]; isEnum {
				for _, cl := range g.valueTypeBoundsClauses(entry.ty, entry.vName) {
					if entry.okVar != "" {
						cl = fmt.Sprintf("(%s ==> (%s))", entry.okVar, cl)
					}
					fmt.Fprintf(buf, "%s  invariant %s\n", ind, cl)
				}
			}
		}
	}
	if len(g.persistentRefStructs) > 0 {
		var pnames []string
		for nm := range g.persistentRefStructs {
			if sd, ok := g.structs[nm]; ok && g.refUsesPredicate(sd) {
				pnames = append(pnames, nm)
			}
		}
		sort.Strings(pnames)
		for _, nm := range pnames {
			fmt.Fprintf(buf, "%s  invariant acc(%s(null), wildcard)\n", ind, viperRefInvName(nm))
		}
	}
	for _, lk := range lenKeeps {
		fmt.Fprintf(buf, "%s  invariant |%s| == %s\n", ind, lk.vName, lk.lenTmp)
	}
	for _, inv := range g.autoSoundLoopInvariants(s, visibleVars) {
		fmt.Fprintf(buf, "%s  invariant %s\n", ind, inv)
	}

	for _, fact := range g.rangeInvariants(s) {
		g.inSpec = true
		fmt.Fprintf(buf, "%s  invariant %s\n", ind, g.specExpr(fact))
		g.inSpec = false
	}

	var loopGhostVars map[string]bool
	if g.curFn != nil {
		loopGhostVars = collectFnGhostVars(g.curFn)
	}
	for invIdx, inv := range s.Invariants {
		if g.opts.CheckOverflow && !g.inGhost && !isSpecOnlyExpr(inv.Expr) && !exprHasGhostRef(inv.Expr, g.funcs, loopGhostVars) {
			g.emitSpecRuntimeSafety(buf, inv.Expr, "invariant", "invariant", ind+"  ", false)
		}
		g.inSpec = true
		invStr := g.specExpr(inv.Expr)
		g.inSpec = false
		g.markVprLineAt(buf, "fn", g.curFnFile, inv.Span, "invariant", g.curFnName(), "", invIdx, s)
		fmt.Fprintf(buf, "%s  invariant %s\n", ind, invStr)
	}
	for _, dec := range s.Decreases {
		g.inSpec = true
		decStr := g.specExpr(dec.Expr)
		g.inSpec = false
		g.markVprLine(buf, "fn", dec.Span, "decreases", "", dec.Expr)
		fmt.Fprintf(buf, "%s  decreases %s\n", ind, decStr)
	}

	fmt.Fprintf(buf, "%s{\n", ind)
	g.pushScope()
	if !condIsPure {
		cv, cty := g.evalExpr(buf, ind+"  ", s.Cond)
		cv = g.ensureBoolExpr(cv, cty)
		lctx.usedBreak = true
		fmt.Fprintf(buf, "%s  if (!(%s)) { goto %s }\n", ind, cv, lctx.breakLabel)
	} else {
		g.readCondLengths(buf, ind+"  ", s.Cond)
	}
	if g.inGhost && len(s.Decreases) > 0 && s.Decreases[0].Expr != nil {
		g.inSpec = true
		decInit := g.specExpr(s.Decreases[0].Expr)
		g.inSpec = false
		dv := g.freshTmp("ldec")
		lctx.decVar = dv
		lctx.decExpr = s.Decreases[0].Expr
		fmt.Fprintf(buf, "%s  var %s: Int\n", ind, dv)
		fmt.Fprintf(buf, "%s  %s := %s\n", ind, dv, decInit)
		g.markVprLine(buf, "fn", s.Decreases[0].Span, "decreases", "", s.Decreases[0].Expr)
		fmt.Fprintf(buf, "%s  assert %s >= 0 // loop_termination_measure\n", ind, dv)
	}
	g.emitBlock(buf, s.Body, ind+"  ")
	if lctx.decVar != "" && lctx.decExpr != nil {
		g.inSpec = true
		decNext := g.specExpr(lctx.decExpr)
		g.inSpec = false
		g.markVprLine(buf, "fn", s.Decreases[0].Span, "decreases", "", lctx.decExpr)
		fmt.Fprintf(buf, "%s  assert (%s) < %s // loop_termination_decreases\n", ind, decNext, lctx.decVar)
	}
	g.popScope()
	if lctx.usedCont {
		fmt.Fprintf(buf, "%s  label %s\n", ind, lctx.contLabel)
	}
	fmt.Fprintf(buf, "%s}\n", ind)
	if lctx.usedBreak {
		fmt.Fprintf(buf, "%slabel %s\n", ind, lctx.breakLabel)
	}
	if condIsPure {
		g.readCondLengths(buf, ind, s.Cond)
	}
	forgetOutside()
	g.loopStack = g.loopStack[:len(g.loopStack)-1]
	g.breakStack = g.breakStack[:len(g.breakStack)-1]
	for nm := range loopMod {
		delete(g.fnLitBindings, nm)
		delete(g.fnLitCaptures, nm)
	}
}

// loopLengthPreservingSlices returns visible Slice variables whose ONLY mutations inside
// `body` are in-place element writes (`s[i] = v` / `with mut e := s[i]`), so `|s|` is
// guaranteed invariant across every loop iteration.
func (g *vipergen) loopLengthPreservingSlices(body []Stmt, visible []viperVarEntry) []viperVarEntry {
	sliceSet := map[string]bool{}
	for _, e := range visible {
		if e.ty.Name == "Slice" {
			sliceSet[e.aionName] = true
		}
	}
	if len(sliceSet) == 0 {
		return nil
	}
	elemWritten := map[string]bool{}
	wholeMut := map[string]bool{}

	var scanExpr func(e Expr)
	var scanStmts func(ss []Stmt)
	scanExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *UnaryExpr:
			scanExpr(ex.X)
		case *BinaryExpr:
			scanExpr(ex.Left)
			scanExpr(ex.Right)
		case *FieldExpr:
			scanExpr(ex.X)
		case *IndexExpr:
			scanExpr(ex.BaseExpr)
			scanExpr(ex.Index)
		case *SliceExpr:
			scanExpr(ex.Lo)
			scanExpr(ex.Hi)
		case *StructLitExpr:
			for _, f := range ex.Fields {
				scanExpr(f.Value)
			}
		case *CallExpr:
			callee := g.file.ResolvedCalls[ex]
			if callee == nil {
				callee = g.funcs[ex.Callee]
			}
			for i, a := range ex.Args {
				isMut := a.Mode == ModeMut || (callee != nil && i < len(callee.Params) && callee.Params[i].Mode == ModeMut)
				if isMut {
					if id, ok := a.Expr.(*IdentExpr); ok && sliceSet[id.Name] {
						wholeMut[id.Name] = true
					}
				}
				scanExpr(a.Expr)
			}
		}
	}
	scanStmts = func(ss []Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *VarDeclStmt:
				scanExpr(s.Init)
			case *AssignStmt:
				if sliceSet[s.Name] {
					wholeMut[s.Name] = true
				}
				scanExpr(s.Value)
			case *MultiVarDeclStmt:
				scanExpr(s.Init)
			case *MultiAssignStmt:
				for _, nm := range s.Names {
					if sliceSet[nm] {
						wholeMut[nm] = true
					}
				}
				scanExpr(s.Init)
			case *FieldAssignStmt:
				scanExpr(s.Value)
			case *IndexAssignStmt:
				if sliceSet[s.Base] {
					elemWritten[s.Base] = true
				}
				scanExpr(s.Index)
				scanExpr(s.Value)
			case *ExprStmt:
				scanExpr(s.Expr)
			case *ReturnStmt:
				scanExpr(s.Value)
				for _, v := range s.Values {
					scanExpr(v)
				}
			case *IfStmt:
				scanExpr(s.Cond)
				scanStmts(s.Then)
				scanStmts(s.Else)
			case *WhileStmt:
				scanExpr(s.Cond)
				scanStmts(s.Body)
			case *SwitchStmt:
				scanExpr(s.Expr)
				for _, c := range s.Cases {
					scanStmts(c.Body)
				}
			case *MatchStmt:
				scanExpr(s.Expr)
				for _, arm := range s.Arms {
					scanStmts(arm.Body)
				}
			case *RegionStmt:
				scanStmts(s.Body)
			case *WithStmt:
				if s.IsMut {
					if ix, ok := s.Target.(*IndexExpr); ok {
						base := ix.Base
						if base == "" {
							if id, ok2 := ix.BaseExpr.(*IdentExpr); ok2 {
								base = id.Name
							}
						}
						if sliceSet[base] {
							elemWritten[base] = true
						}
					} else if id, ok := s.Target.(*IdentExpr); ok && sliceSet[id.Name] {
						wholeMut[id.Name] = true
					}
				}
				scanExpr(s.Target)
				scanStmts(s.Body)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt})
			}
		}
	}
	scanStmts(body)

	var out []viperVarEntry
	for _, e := range visible {
		if e.ty.Name == "Slice" && elemWritten[e.aionName] && !wholeMut[e.aionName] {
			out = append(out, e)
		}
	}
	return out
}

// autoSoundLoopInvariants emits 100%-sound (Silicon-checked, zero `assume`) loop invariants
// for trivial idiomatic patterns:
//  1. Local `i64` counters initialized to a non-negative literal (or `len(...)`) whose ONLY
//     mutations in the enclosing function are non-negative literals or `v = v + pos_lit` -> `v >= 0`.
//  2. Local `str` cursors initialized from a `str` param or literal whose ONLY loop-body updates
//     are `str_slice(v, ...)` or string literals -> `inI64(|v|)`.
func (g *vipergen) autoSoundLoopInvariants(ws *WhileStmt, visible []viperVarEntry) []string {
	if g.curFn == nil || g.inGhost {
		return nil
	}
	initNonNeg := map[string]bool{}
	badNonNeg := map[string]bool{}
	// Local i64 vars initialized to `len(seq)` or `len(seq) - 1` and ONLY decremented in the function.
	type decInitSpec struct {
		seqAion string
		offset  int64 // 0 for `len(s)`, -1 for `len(s) - 1`
	}
	initDec := map[string]decInitSpec{}
	badDec := map[string]bool{}
	strInitBounded := map[string]bool{}
	paramStr := map[string]bool{}
	paramSeq := map[string]bool{}
	for _, p := range g.curFn.Params {
		if p.Type.Name == "str" {
			paramStr[p.Name] = true
			paramSeq[p.Name] = true
		} else if p.Type.Name == "Slice" && p.Mode != ModeMut {
			paramSeq[p.Name] = true
		}
		badNonNeg[p.Name] = true
		badDec[p.Name] = true
	}
	matchLenInit := func(e Expr) (decInitSpec, bool) {
		if ce, ok := e.(*CallExpr); ok && ce.Callee == "len" && len(ce.Args) == 1 {
			if id, ok1 := ce.Args[0].Expr.(*IdentExpr); ok1 && paramSeq[id.Name] {
				return decInitSpec{seqAion: id.Name, offset: 0}, true
			}
		}
		if be, ok := e.(*BinaryExpr); ok && be.Op == "-" {
			if ce, ok1 := be.Left.(*CallExpr); ok1 && ce.Callee == "len" && len(ce.Args) == 1 {
				if id, ok2 := ce.Args[0].Expr.(*IdentExpr); ok2 && paramSeq[id.Name] {
					if il, ok3 := be.Right.(*IntLitExpr); ok3 && !il.Unsigned && il.Val == 1 {
						return decInitSpec{seqAion: id.Name, offset: -1}, true
					}
				}
			}
		}
		return decInitSpec{}, false
	}
	isSafeDec := func(name string, e Expr) bool {
		if be, ok := e.(*BinaryExpr); ok && be.Op == "-" {
			if id, ok1 := be.Left.(*IdentExpr); ok1 && id.Name == name {
				if il, ok2 := be.Right.(*IntLitExpr); ok2 && !il.Unsigned && il.Val > 0 {
					return true
				}
			}
		}
		return false
	}
	isNonNegInit := func(e Expr) bool {
		if il, ok := e.(*IntLitExpr); ok && !il.Unsigned && il.Val >= 0 {
			return true
		}
		if ce, ok := e.(*CallExpr); ok && ce.Callee == "len" {
			return true
		}
		return false
	}
	isSafeInc := func(name string, e Expr) bool {
		if il, ok := e.(*IntLitExpr); ok && !il.Unsigned && il.Val >= 0 {
			return true
		}
		if be, ok := e.(*BinaryExpr); ok && be.Op == "+" {
			if id, ok1 := be.Left.(*IdentExpr); ok1 && id.Name == name {
				if il, ok2 := be.Right.(*IntLitExpr); ok2 && !il.Unsigned && il.Val > 0 {
					return true
				}
			}
		}
		return false
	}
	var scanFn func(stmts []Stmt)
	scanFn = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Ghost {
					continue
				}
				if s.Init != nil && isNonNegInit(s.Init) {
					initNonNeg[s.Name] = true
				} else {
					badNonNeg[s.Name] = true
				}
				if s.Init != nil {
					if sp, okDec := matchLenInit(s.Init); okDec {
						initDec[s.Name] = sp
					} else {
						badDec[s.Name] = true
					}
				} else {
					badDec[s.Name] = true
				}
				if s.Init != nil {
					if _, isLit := s.Init.(*StrLitExpr); isLit {
						strInitBounded[s.Name] = true
					} else if id, ok := s.Init.(*IdentExpr); ok && paramStr[id.Name] {
						strInitBounded[s.Name] = true
					}
				}
			case *MultiVarDeclStmt:
				for _, nm := range s.Names {
					badNonNeg[nm] = true
					badDec[nm] = true
				}
			case *AssignStmt:
				if !isSafeInc(s.Name, s.Value) {
					badNonNeg[s.Name] = true
				}
				if !isSafeDec(s.Name, s.Value) {
					badDec[s.Name] = true
				}
			case *MultiAssignStmt:
				for _, nm := range s.Names {
					badNonNeg[nm] = true
					badDec[nm] = true
				}
			case *ExprStmt:
				if ce, ok := s.Expr.(*CallExpr); ok {
					for _, a := range ce.Args {
						if a.Mode == ModeMut {
							if id, ok2 := a.Expr.(*IdentExpr); ok2 {
								badNonNeg[id.Name] = true
								badDec[id.Name] = true
							}
						}
					}
				}
			case *IfStmt:
				scanFn(s.Then)
				scanFn(s.Else)
			case *WhileStmt:
				scanFn(s.Body)
			case *SwitchStmt:
				for _, c := range s.Cases {
					scanFn(c.Body)
				}
			case *MatchStmt:
				for _, arm := range s.Arms {
					scanFn(arm.Body)
				}
			case *RegionStmt:
				scanFn(s.Body)
			case *WithStmt:
				if s.IsMut {
					if id, ok := s.Target.(*IdentExpr); ok {
						badNonNeg[id.Name] = true
					}
				}
				scanFn(s.Body)
			}
		}
	}
	scanFn(g.curFn.Body)

	mutInLoop := map[string]bool{}
	strShrinkOnly := map[string]bool{}
	for k := range strInitBounded {
		strShrinkOnly[k] = true
	}
	var scanLoop func(stmts []Stmt)
	scanLoop = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *AssignStmt:
				mutInLoop[s.Name] = true
				if strShrinkOnly[s.Name] {
					okShrink := false
					if _, isLit := s.Value.(*StrLitExpr); isLit {
						okShrink = true
					} else if ce, ok := s.Value.(*CallExpr); ok && ce.Callee == "str_slice" && len(ce.Args) == 3 {
						if id, ok2 := ce.Args[0].Expr.(*IdentExpr); ok2 && id.Name == s.Name {
							okShrink = true
						}
					}
					if !okShrink {
						strShrinkOnly[s.Name] = false
					}
				}
			case *MultiAssignStmt:
				for _, nm := range s.Names {
					mutInLoop[nm] = true
					strShrinkOnly[nm] = false
				}
			case *IfStmt:
				scanLoop(s.Then)
				scanLoop(s.Else)
			case *WhileStmt:
				scanLoop(s.Body)
			case *SwitchStmt:
				for _, c := range s.Cases {
					scanLoop(c.Body)
				}
			case *MatchStmt:
				for _, arm := range s.Arms {
					scanLoop(arm.Body)
				}
			case *RegionStmt:
				scanLoop(s.Body)
			case *WithStmt:
				scanLoop(s.Body)
			}
		}
	}
	scanLoop(ws.Body)

	var invs []string
	for _, e := range visible {
		if e.isGhost || !mutInLoop[e.aionName] {
			continue
		}
		if e.ty.Name == "i64" && initNonNeg[e.aionName] && !badNonNeg[e.aionName] {
			invs = append(invs, fmt.Sprintf("%s >= 0", e.vName))
		}
		if e.ty.Name == "i64" && !badDec[e.aionName] {
			if sp, okDec := initDec[e.aionName]; okDec {
				seqV := g.lookupVarVName(sp.seqAion)
				if sp.offset == 0 {
					invs = append(invs, fmt.Sprintf("%s <= |%s|", e.vName, seqV))
				} else {
					invs = append(invs, fmt.Sprintf("%s <= |%s| - 1", e.vName, seqV))
				}
			}
		}
		if e.ty.Name == "str" && strShrinkOnly[e.aionName] {
			invs = append(invs, fmt.Sprintf("inI64(|%s|)", e.vName))
		}
	}
	return invs
}

func (g *vipergen) emitSwitchStmt(buf *bytes.Buffer, s *SwitchStmt, ind string) {
	var scrut, sv string
	var sty TypeRef
	hasScrut := s.Expr != nil
	if hasScrut {
		sv, sty = g.evalExpr(buf, ind, s.Expr)
		vt := g.viperType(sty)
		if vt == "" {
			vt = "Int"
		}
		scrut = g.freshTmp("sw")
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, scrut, vt)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, scrut, sv)
	}

	out := &viperLoopCtx{breakLabel: fmt.Sprintf("__switch_break_%d", g.freshLabelID()), wbMark: len(g.writebacks)}
	g.breakStack = append(g.breakStack, out)

	var defaultCase *SwitchCase
	var nonDefault []SwitchCase
	for _, c := range s.Cases {
		if c.Default {
			cc := c
			defaultCase = &cc
		} else {
			nonDefault = append(nonDefault, c)
		}
	}

	savedLits := cloneFnLitBindings(g.fnLitBindings)
	savedCaps := cloneFnLitCaptures(g.fnLitCaptures)
	var emitChain func(idx int, curInd string)
	emitChain = func(idx int, curInd string) {
		if idx >= len(nonDefault) {
			if defaultCase != nil {
				g.pushScope()
				g.fnLitBindings = cloneFnLitBindings(savedLits)
				g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
				g.emitBlock(buf, defaultCase.Body, curInd)
				g.popScope()
			}
			return
		}
		c := nonDefault[idx]
		var conds []string
		for _, v := range c.Values {
			vv, vty := g.evalExpr(buf, curInd, v)
			if hasScrut {
				same := g.compareStructs(&BinaryExpr{Op: "=="}, scrut, vv, sty)
				if isViperFloatType(sty.Name) || isViperFloatType(vty.Name) {
					g.needFloat = true
					same, _, _ = viperFloatBinary("==", scrut, sty.Name, vv, vty.Name)
				}
				if same == "" {
					same = fmt.Sprintf("(%s == %s)", scrut, vv)
				}
				conds = append(conds, same)
			} else {
				conds = append(conds, g.ensureBoolExpr(vv, vty))
			}
		}
		cond := "false"
		if len(conds) > 0 {
			cond = strings.Join(conds, " || ")
		}
		fmt.Fprintf(buf, "%sif (%s) {\n", curInd, cond)
		g.pushScope()
		g.fnLitBindings = cloneFnLitBindings(savedLits)
		g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
		g.emitBlock(buf, c.Body, curInd+"  ")
		g.popScope()
		if idx+1 < len(nonDefault) || defaultCase != nil {
			fmt.Fprintf(buf, "%s} else {\n", curInd)
			emitChain(idx+1, curInd+"  ")
		}
		fmt.Fprintf(buf, "%s}\n", curInd)
	}
	emitChain(0, ind)
	g.breakStack = g.breakStack[:len(g.breakStack)-1]
	if out.usedBreak {
		fmt.Fprintf(buf, "%slabel %s\n", ind, out.breakLabel)
	}
	g.fnLitBindings = savedLits
	g.fnLitCaptures = savedCaps
	swMod := map[string]bool{}
	for _, sc := range s.Cases {
		collectAssigned(sc.Body, swMod)
	}
	for nm := range swMod {
		delete(g.fnLitBindings, nm)
		delete(g.fnLitCaptures, nm)
	}
}

func (g *vipergen) emitMatchStmt(buf *bytes.Buffer, s *MatchStmt, ind string) {
	sv, sty := g.evalExpr(buf, ind, s.Expr)
	var ed *EnumDecl
	if e, ok := g.enums[sty.Name]; ok {
		ed = e
	}
	if ed == nil {
		for _, arm := range s.Arms {
			if arm.EnumName != "" {
				if e, ok := g.enums[arm.EnumName]; ok {
					ed = e
					break
				}
			}
		}
	}
	if ed == nil {
		g.refuse(s.Span, "match on a value of unknown enum type")
		return
	}
	scrut := g.freshTmp("m")
	fmt.Fprintf(buf, "%svar %s: %s\n", ind, scrut, viperTypeIdent(ed.Name))
	fmt.Fprintf(buf, "%s%s := %s\n", ind, scrut, sv)

	var wildArm *MatchArm
	var namedArms []MatchArm
	for _, arm := range s.Arms {
		if arm.Wildcard {
			a := arm
			wildArm = &a
		} else {
			namedArms = append(namedArms, arm)
		}
	}

	savedLits := cloneFnLitBindings(g.fnLitBindings)
	savedCaps := cloneFnLitCaptures(g.fnLitCaptures)
	var emitChain func(idx int, curInd string)
	emitChain = func(idx int, curInd string) {
		if idx >= len(namedArms) {
			if wildArm != nil {
				g.pushScope()
				g.fnLitBindings = cloneFnLitBindings(savedLits)
				g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
				g.emitBlock(buf, wildArm.Body, curInd)
				g.popScope()
			}
			return
		}
		arm := namedArms[idx]
		ctor := viperEnumCtor(ed.Name, arm.Variant)
		fmt.Fprintf(buf, "%sif (%s.is%s) {\n", curInd, scrut, ctor)
		g.pushScope()
		g.fnLitBindings = cloneFnLitBindings(savedLits)
		g.fnLitCaptures = cloneFnLitCaptures(savedCaps)
		if arm.Binding != "" && arm.Binding != "_" {
			var pTy TypeRef
			for _, v := range ed.Variants {
				if v.Name == arm.Variant && v.HasType {
					pTy = v.Type
					break
				}
			}
			if pTy.Name != "" {
				vt := g.viperType(pTy)
				vn := g.declareLocal(arm.Binding, pTy)
				fmt.Fprintf(buf, "%s  var %s: %s\n", curInd, vn, vt)
				fmt.Fprintf(buf, "%s  %s := %s.%s\n", curInd, vn, scrut, viperEnumPayload(ed.Name, arm.Variant))
			}
		}
		g.emitBlock(buf, arm.Body, curInd+"  ")
		g.popScope()
		if idx+1 < len(namedArms) || wildArm != nil {
			fmt.Fprintf(buf, "%s} else {\n", curInd)
			emitChain(idx+1, curInd+"  ")
		}
		fmt.Fprintf(buf, "%s}\n", curInd)
	}
	emitChain(0, ind)
	g.fnLitBindings = savedLits
	g.fnLitCaptures = savedCaps
	mMod := map[string]bool{}
	for _, arm := range s.Arms {
		collectAssigned(arm.Body, mMod)
	}
	for nm := range mMod {
		delete(g.fnLitBindings, nm)
		delete(g.fnLitCaptures, nm)
	}
}

func (g *vipergen) emitWithStmt(buf *bytes.Buffer, s *WithStmt, ind string) {
	// Check if target is `Mutex[T]` without eagerly double-evaluating an IndexExpr target.
	targetTy, hasTargetTy := g.exprType(s.Target)
	if !hasTargetTy {
		targetTy = g.inferSpecExprType(s.Target)
	}
	if targetTy.Name == "Mutex" {
		tExpr, tTy := g.evalExpr(buf, ind, s.Target)
		elemTy := parseElemKeyToTypeRef(tTy.DType)
		vt := g.viperType(elemTy)
		if vt == "" {
			vt = "Int"
		}
		lockFn := "__aion_mutex_lock_" + viperTypeTag(vt)
		var enss []string
		for _, cl := range g.resourceInvClauses(tTy, elemTy, "_val") {
			enss = append(enss, cl)
		}
		if tTy.ResourceInv != nil {
			lockFn = fmt.Sprintf("__aion_mutex_lock_%s_%d", viperTypeTag(vt), len(g.stubs)+1)
		}
		g.ensureStub(viperStubDecl{
			name:    lockFn,
			params:  []viperTypedParam{{name: "_mu", vtype: "AionMutex"}},
			returns: []viperTypedParam{{name: "_val", vtype: vt}},
			ensures: enss,
		})
		g.pushScope()
		vn := g.declareLocal(s.Name, elemTy)
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, vn, lockFn, tExpr)
		wbMark := len(g.writebacks)
		if s.IsMut {
			g.writebacks = append(g.writebacks, viperWriteback{
				isMutex:   true,
				mutexExpr: tExpr,
				mutexElem: elemTy,
				mutexType: tTy,
				varVName:  vn,
			})
		}
		g.emitBlock(buf, s.Body, ind)
		if s.IsMut {
			g.emitActiveWritebacks(buf, ind, s.Span, wbMark)
			g.writebacks = g.writebacks[:wbMark]
		}
		g.popScope()
		return
	}

	// Normal value / field / slice-element projection: capture index once so writeback is exact!
	savedIdx := ""
	var valExpr string
	var valTy TypeRef
	target := s.Target
	if s.IsMut && (g.placeNeedsFreeze(target) || g.exprMayMutate(target)) {
		target = g.freezePlace(buf, ind, target)
	}
	if ix, isIdx := target.(*IndexExpr); isIdx && s.IsMut {
		// Evaluate base & index once, bounds-check once, save index in temp for writeback.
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
		savedIdx = g.freshTmp("widx")
		fmt.Fprintf(buf, "%svar %s: Int\n", ind, savedIdx)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, savedIdx, idxV)
		if baseTy.Name == "Map" {
			_, vty := g.mapKeyValTypeRefs(baseTy)
			valTy = vty
			valExpr = fmt.Sprintf("((%s in domain(%s)) ? %s[%s] : %s)", savedIdx, baseExpr, baseExpr, savedIdx, g.viperDefaultVal(vty))
		} else {
			if g.opts.CheckOverflow {
				g.markVprLine(buf, "fn", ix.Span, "bounds", "", ix)
				fmt.Fprintf(buf, "%sassert 0 <= %s && %s < |%s| // bounds\n", ind, savedIdx, savedIdx, baseExpr)
			}
			valTy = g.sliceElemTypeRef(baseTy)
			valExpr = fmt.Sprintf("%s[%s]", baseExpr, savedIdx)
		}
	} else {
		valExpr, valTy = g.evalExpr(buf, ind, target)
	}

	if valTy.Name == "" {
		valTy = TypeRef{Name: "i64"}
	}
	g.assertWhole(buf, ind, s.Target, valExpr, valTy)
	vt := g.viperType(valTy)
	if vt == "" {
		vt = "Int"
	}
	g.pushScope()
	vn := g.declareLocal(s.Name, valTy)
	g.markVprLine(buf, "fn", s.Span, "stmt", "", s)
	fmt.Fprintf(buf, "%svar %s: %s\n", ind, vn, vt)
	fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, valExpr)
	wbMark := len(g.writebacks)
	if s.IsMut {
		g.writebacks = append(g.writebacks, viperWriteback{
			varVName:  vn,
			placeExpr: target,
			ty:        valTy,
			stmt:      s,
			savedIdx:  savedIdx,
		})
	}
	g.emitBlock(buf, s.Body, ind)
	if s.IsMut {
		g.emitActiveWritebacks(buf, ind, s.Span, wbMark)
		g.writebacks = g.writebacks[:wbMark]
	}
	g.popScope()
}

// emitWritebackPlace writes `newVal` back to an addressable Aion place (`x`, `s.f`, `xs[i]`, `s.xs[i]`).
func (g *vipergen) emitWritebackPlace(buf *bytes.Buffer, ind string, place Expr, newVal string) {
	g.emitWritebackWithSavedIdx(buf, ind, place, newVal, "")
}

func (g *vipergen) emitWritebackWithSavedIdx(buf *bytes.Buffer, ind string, place Expr, newVal string, savedIdx string) {
	switch p := place.(type) {
	case *IdentExpr:
		if p.Name == "_" {
			return
		}
		vn := g.lookupVarVName(p.Name)
		fmt.Fprintf(buf, "%s%s := %s\n", ind, vn, newVal)
	case *FieldExpr:
		baseExpr, baseTy := g.evalExpr(buf, ind, p.X)
		if baseTy.Name == "Ref" {
			g.storeRefField(buf, ind, baseExpr, baseTy.DType, p.Field, newVal)
			return
		}
		if sd, ok := g.structs[baseTy.Name]; ok {
			updated := g.structWithFieldUpdated(sd, baseExpr, p.Field, newVal)
			g.emitWritebackWithSavedIdx(buf, ind, p.X, updated, "")
			return
		}
		g.refuseExpr("write to field ." + p.Field + " of a value that is not a struct")
	case *IndexExpr:
		idxV := savedIdx
		if idxV == "" {
			idxV, _ = g.evalExpr(buf, ind, p.Index)
		}
		if p.BaseExpr != nil {
			baseExpr, baseTy := g.evalExpr(buf, ind, p.BaseExpr)
			var updated string
			if baseTy.Name == "Map" {
				updated = fmt.Sprintf("(%s[%s := %s])", baseExpr, idxV, newVal)
			} else {
				setFn := g.ensureSeqSetHelper(baseTy)
				updated = fmt.Sprintf("%s(%s, %s, %s)", setFn, baseExpr, idxV, newVal)
			}
			g.emitWritebackWithSavedIdx(buf, ind, p.BaseExpr, updated, "")
		} else if p.Base != "" {
			if entry, ok := g.lookupVarEntry(p.Base); ok && entry.ty.Name != "Map" {
				setFn := g.ensureSeqSetHelper(entry.ty)
				fmt.Fprintf(buf, "%s%s := %s(%s, %s, %s)\n", ind, entry.vName, setFn, entry.vName, idxV, newVal)
			} else {
				vn := g.lookupVarVName(p.Base)
				fmt.Fprintf(buf, "%s%s := %s[%s := %s]\n", ind, vn, vn, idxV, newVal)
			}
		}
	}
}

func (g *vipergen) structWithFieldUpdated(sd *StructDecl, baseExpr, fieldName, newVal string) string {
	args := make([]string, 0, len(sd.Fields))
	for _, fld := range sd.Fields {
		if fld.Name == fieldName {
			args = append(args, newVal)
		} else {
			args = append(args, fmt.Sprintf("%s.%s", baseExpr, viperADTField(sd.Name, fld.Name)))
		}
	}
	return fmt.Sprintf("%s(%s)", viperADTCtor(sd.Name), strings.Join(args, ", "))
}

// exprNeedsStmts reports whether lowering `e` emits Viper statements (calls, assertions, or allocations).
func (g *vipergen) exprNeedsStmts(e Expr) bool {
	if e == nil {
		return false
	}
	switch ex := e.(type) {
	case *IdentExpr:
		if entry, ok := g.lookupVarEntry(ex.Name); ok && entry.okVar != "" {
			return true
		}
		return false
	case *UnaryExpr:
		if ex.Op == "-" && g.opts.CheckOverflow && !g.inGhost {
			return true
		}
		return g.exprNeedsStmts(ex.X)
	case *BinaryExpr:
		if g.opts.CheckOverflow {
			switch ex.Op {
			case "+", "-", "*", "/", "%", "<<", ">>":
				return true
			}
		}
		return g.exprNeedsStmts(ex.Left) || g.exprNeedsStmts(ex.Right)
	case *IndexExpr:
		return g.opts.CheckOverflow || g.exprNeedsStmts(ex.BaseExpr) || g.exprNeedsStmts(ex.Index)
	case *FieldExpr:
		if g.opts.CheckOverflow {
			if ty, ok := g.exprType(ex.X); ok && ty.Name == "Ref" {
				return true
			}
		}
		return g.exprNeedsStmts(ex.X)
	case *SliceExpr:
		return g.exprNeedsStmts(ex.Lo) || g.exprNeedsStmts(ex.Hi)
	case *StructLitExpr:
		for _, fld := range ex.Fields {
			if g.exprNeedsStmts(fld.Value) {
				return true
			}
		}
		return false
	case *CallExpr:
		switch ex.Callee {
		case "map_get":
			if len(ex.Args) == 2 {
				mty, ok := g.exprType(ex.Args[0].Expr)
				if !ok {
					mty = g.inferSpecExprType(ex.Args[0].Expr)
				}
				if mty.Name == "Map" {
					_, vty := g.mapKeyValTypeRefs(mty)
					if !g.typeHasZero(vty) {
						return true
					}
				}
			}
			for _, a := range ex.Args {
				if g.exprNeedsStmts(a.Expr) {
					return true
				}
			}
			return false
		case "len", "cap", "is_nil", "has", "map_has", "str_eq", "str_cmp", "str_concat",
			"str_to_bytes", "bytes_to_str", "ite", "wrap_add", "wrap_sub", "wrap_mul",
			"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64",
			"f64_is_nan", "f64_is_inf", "f32_to_bits", "f64_to_bits", "f32_from_bits", "f64_from_bits":
			for _, a := range ex.Args {
				if g.exprNeedsStmts(a.Expr) {
					return true
				}
			}
			return false
		}
		return true
	}
	return false
}

// exprMayMutate reports whether evaluating `e` may mutate any local variable or heap location
// (i.e. contains a potentially effectful call). Pure assertions/indexing cannot mutate state,
// so only expressions with `exprMayMutate == true` require snapshotting earlier operands.
func (g *vipergen) exprMayMutate(e Expr) bool {
	if e == nil {
		return false
	}
	switch ex := e.(type) {
	case *UnaryExpr:
		return g.exprMayMutate(ex.X)
	case *BinaryExpr:
		return g.exprMayMutate(ex.Left) || g.exprMayMutate(ex.Right)
	case *IndexExpr:
		if g.exprMayMutate(ex.BaseExpr) || g.exprMayMutate(ex.Index) {
			return true
		}
		for _, r := range ex.Rest {
			if g.exprMayMutate(r) {
				return true
			}
		}
		return false
	case *FieldExpr:
		return g.exprMayMutate(ex.X)
	case *SliceExpr:
		return g.exprMayMutate(ex.Lo) || g.exprMayMutate(ex.Hi)
	case *StructLitExpr:
		for _, fld := range ex.Fields {
			if g.exprMayMutate(fld.Value) {
				return true
			}
		}
		return false
	case *CallExpr:
		switch ex.Callee {
		case "len", "cap", "has", "map_has", "map_get", "is_nil",
			"str_eq", "str_cmp", "str_len", "str_concat", "sha256_hex",
			"ite", "wrap_add", "wrap_sub", "wrap_mul",
			"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64",
			"f64_is_nan", "f64_is_inf", "f32_to_bits", "f64_to_bits", "f32_from_bits", "f64_from_bits":
			for _, a := range ex.Args {
				if g.exprMayMutate(a.Expr) {
					return true
				}
			}
			return false
		}
		if _, _, isVar := g.enumVariantCall(ex.Callee); isVar {
			for _, a := range ex.Args {
				if g.exprMayMutate(a.Expr) {
					return true
				}
			}
			return false
		}
		if fn, ok := g.funcs[ex.Callee]; ok && fn != nil && fn.Ghost && fn.Attr == "pure" {
			for _, a := range ex.Args {
				if g.exprMayMutate(a.Expr) {
					return true
				}
			}
			return false
		}
		return true
	}
	return false
}
