package main

import (
	"strings"
)

// checkAndLowerEx runs type/borrow/cap checking and then lowers shared meaning.
func checkAndLowerEx(f *File, strictCaps bool) *Diagnostic {
	if d := checkFileRaw(f, strictCaps); d != nil {
		return d
	}
	lowerMeaning(f)
	return nil
}

// checkAndLower checks f with the default strict-caps rule and lowers shared meaning.
func checkAndLower(f *File) *Diagnostic {
	return checkAndLowerEx(f, strictCapsFlag || f.Sandbox != nil || hasOSMain(f))
}

// checkAndLowerCaps checks f in strict-caps mode when requested and lowers shared meaning.
func checkAndLowerCaps(f *File, strict bool) *Diagnostic {
	return checkAndLowerEx(f, strict || strictCapsFlag || f.Sandbox != nil || hasOSMain(f))
}

type mlVar struct {
	ty     string
	mutRef bool
	ghost  bool
}

type meaningLowerer struct {
	f         *File
	m         *Meaning
	cg        *cgen // read-only type mapper reusing cgen's valTy/fieldValTy rules
	fn        *FnDecl
	fm        *FnMeaning
	scopes    []map[string]mlVar
	exactMode bool
}

// lowerMeaning populates f.Meaning with explicit CheckNodes and semantic modes.
func lowerMeaning(f *File) *Meaning {
	if f == nil {
		return nil
	}
	m := newMeaning(f)
	cg := &cgen{
		structs: map[string]*StructDecl{},
		enums:   map[string]*EnumDecl{},
		ifaces:  map[string]*InterfaceDecl{},
		funcs:   map[string]*FnDecl{},
	}
	for _, sd := range f.Structs {
		cg.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		cg.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		cg.ifaces[id.Name] = id
	}
	for _, fn := range f.Funcs {
		cg.funcs[fn.Name] = fn
	}
	l := &meaningLowerer{f: f, m: m, cg: cg}

	// Lower struct invariants in exact arithmetic mode (SPEC §7.1).
	rp := rulesOf(f)
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 || len(sd.Invariants) == 0 {
			continue
		}
		l.fn = &FnDecl{Name: sd.Name, File: sd.File, Span: sd.Span}
		l.fm = nil
		l.exactMode = true
		for _, pt := range rp.partsOf(sd).run {
			l.scopes = []map[string]mlVar{{pt.binder: {ty: "structptr:" + sd.Name}}}
			l.lowerExpr(pt.expr)
		}
		l.exactMode = false
		l.scopes = nil
	}

	// Lower every concrete runtime function.
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 || fn.ExternABI != "" || fn.Ghost {
			continue
		}
		l.lowerFn(fn)
	}
	f.Meaning = m
	return m
}

// lowerMeaningPreserveProven re-lowers f after post-prove AST splicing (e.g. test_runner),
// carrying forward proven CheckNode states for unchanged AST origins.
func lowerMeaningPreserveProven(f *File) *Meaning {
	old := f.Meaning
	m := lowerMeaning(f)
	if old == nil || m == nil {
		return m
	}
	for origin, oldChecks := range old.OriginChecks {
		newChecks := m.OriginChecks[origin]
		for i, oc := range oldChecks {
			if i < len(newChecks) && newChecks[i].Kind == oc.Kind && newChecks[i].IntType == oc.IntType {
				newChecks[i].State = oc.State
			}
		}
	}
	for k, oc := range old.RuleLink {
		if nc := m.RuleLink[k]; nc != nil {
			nc.State = oc.State
		} else if oc.State == elisionProven {
			m.EnsureRuleCheck(oc.Fn, k, oc.Span).State = oc.State
		}
	}
	return m
}

func (l *meaningLowerer) pushScope() {
	l.scopes = append(l.scopes, map[string]mlVar{})
}

func (l *meaningLowerer) popScope() {
	if len(l.scopes) > 0 {
		l.scopes = l.scopes[:len(l.scopes)-1]
	}
}

func (l *meaningLowerer) declare(name string, v mlVar) {
	if len(l.scopes) == 0 {
		l.pushScope()
	}
	l.scopes[len(l.scopes)-1][name] = v
}

func (l *meaningLowerer) lookup(name string) (mlVar, bool) {
	for i := len(l.scopes) - 1; i >= 0; i-- {
		if v, ok := l.scopes[i][name]; ok {
			return v, true
		}
	}
	return mlVar{}, false
}

func (l *meaningLowerer) hasLocal(name string) bool {
	_, ok := l.lookup(name)
	return ok
}

func (l *meaningLowerer) exprUsesGhost(e Expr) bool {
	if e == nil {
		return false
	}
	found := false
	visitStmts([]Stmt{&ExprStmt{Expr: e}}, func(sub Expr) {
		switch x := sub.(type) {
		case *IdentExpr:
			if v, ok := l.lookup(x.Name); ok && v.ghost {
				found = true
			}
		case *CallExpr:
			if fn := l.cg.funcs[x.Callee]; fn != nil && fn.Ghost {
				found = true
			}
			if x.Callee == "ghost_len" {
				found = true
			}
		}
	}, nil)
	return found
}

func (l *meaningLowerer) isMutRefExpr(e Expr) bool {
	id, ok := e.(*IdentExpr)
	if !ok {
		return false
	}
	v, found := l.lookup(id.Name)
	return found && v.mutRef
}

func (l *meaningLowerer) fnNeedsCallGuard(fn *FnDecl) bool {
	if fn == nil {
		return false
	}
	hasDefer := false
	visitStmts(fn.Body, func(Expr) {}, func(s Stmt) {
		if _, ok := s.(*DeferStmt); ok {
			hasDefer = true
		}
	})
	if hasDefer {
		return true
	}
	isPure := func(callee string, nargs int) bool {
		if l.cg.funcs[callee] != nil || l.hasLocal(callee) {
			return false
		}
		switch callee {
		case "wrap_add", "wrap_sub", "wrap_mul":
			return nargs == 2
		case "len", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
			return nargs == 1
		}
		return false
	}
	found := false
	for _, ct := range fn.Contracts {
		if !isSpecOnlyExpr(ct.Expr) && !l.exprUsesGhost(ct.Expr) {
			walkCalls([]Stmt{&ExprStmt{Expr: ct.Expr}}, func(c *CallExpr) {
				if !isPure(c.Callee, len(c.Args)) {
					found = true
				}
			})
			if found {
				return true
			}
		}
	}
	walkRuntimeCalls(fn.Body, l.cg.funcs, func(c *CallExpr) {
		if callee := l.cg.funcs[c.Callee]; (callee != nil && callee.Ghost) || (callee == nil && isProofStmtCall(c.Callee)) {
			return
		}
		if !isPure(c.Callee, len(c.Args)) {
			found = true
		}
	})
	return found
}

func (l *meaningLowerer) lowerFn(fn *FnDecl) {
	fm := &FnMeaning{
		Fn:       fn,
		LoopInvs: map[invKey][2]*CheckNode{},
		Rules:    map[ruleKey]*CheckNode{},
	}
	l.m.Fns[fn] = fm
	l.fn = fn
	l.fm = fm
	l.scopes = nil
	l.pushScope()
	for _, p := range fn.Params {
		ty := l.cg.paramValTy(p)
		l.declare(p.Name, mlVar{
			ty:     ty,
			mutRef: p.Mode == ModeMut && strings.HasPrefix(ty, "ref:"),
			ghost:  p.Ghost,
		})
	}
	if l.fnNeedsCallGuard(fn) {
		fm.CallDepthCheck = l.m.addCheck(&CheckNode{
			Kind:   CheckRecursionLimit,
			Origin: fn,
			Fn:     fn,
			Span:   fn.Span,
		})
	}
	for ci, ct := range fn.Contracts {
		if ct.Kind == "requires" && !isSpecOnlyExpr(ct.Expr) && !l.exprUsesGhost(ct.Expr) {
			l.lowerExpr(ct.Expr)
			chk := l.m.addCheck(&CheckNode{
				Kind:        CheckRequires,
				Origin:      fn,
				Fn:          fn,
				Span:        ct.Span,
				ContractIdx: ci,
				CondExpr:    ct.Expr,
			})
			fm.Requires = append(fm.Requires, chk)
		}
	}
	l.lowerStmts(fn.Body)
	// Lower runtime ensures with `result` in scope.
	l.pushScope()
	if fn.RetType.Name != "" && fn.RetType.Name != "void" && len(fn.RetTypes) == 0 {
		l.declare("result", mlVar{ty: l.cg.valTy(fn.RetType)})
	}
	for ci, ct := range fn.Contracts {
		if ct.Kind == "ensures" && !isSpecOnlyExpr(ct.Expr) && !l.exprUsesGhost(ct.Expr) {
			l.lowerExpr(ct.Expr)
			chk := l.m.addCheck(&CheckNode{
				Kind:        CheckEnsures,
				Origin:      fn,
				Fn:          fn,
				Span:        ct.Span,
				ContractIdx: ci,
				CondExpr:    ct.Expr,
			})
			fm.Ensures = append(fm.Ensures, chk)
			l.m.FnEnsuresLink[fn] = append(l.m.FnEnsuresLink[fn], chk)
		}
	}
	l.popScope()
	l.popScope()
}

func (l *meaningLowerer) lowerStmts(stmts []Stmt) {
	for _, st := range stmts {
		l.lowerStmt(st)
	}
}

func (l *meaningLowerer) lowerStmt(st Stmt) {
	switch s := st.(type) {
	case *VarDeclStmt:
		if s.Ghost {
			ty := "i64"
			if s.Type != nil {
				ty = l.cg.valTy(*s.Type)
			}
			l.declare(s.Name, mlVar{ty: ty, ghost: true})
			return
		}
		initTy := ""
		if s.Init != nil {
			initTy = l.lowerExpr(s.Init)
		}
		ty := initTy
		if s.Type != nil {
			ty = l.cg.valTy(*s.Type)
		} else if ty == "flit" {
			ty = "f32"
		}
		if ty == "" {
			ty = "i64"
		}
		l.declare(s.Name, mlVar{ty: ty})
	case *MultiVarDeclStmt:
		l.lowerExpr(s.Init)
		var rts []TypeRef
		if ce, ok := s.Init.(*CallExpr); ok {
			if fn := l.resolveDirectFn(ce); fn != nil {
				rts = fn.RetTypes
			}
		}
		for i, name := range s.Names {
			if name == "_" {
				continue
			}
			ty := "i64"
			if i < len(rts) {
				ty = l.cg.valTy(rts[i])
			}
			l.declare(name, mlVar{ty: ty})
		}
	case *AssignStmt:
		if v, ok := l.lookup(s.Name); ok && v.ghost {
			return
		}
		l.lowerExpr(s.Value)
	case *MultiAssignStmt:
		l.lowerExpr(s.Init)
	case *FieldAssignStmt:
		l.lowerExpr(s.Value)
		if v, ok := l.lookup(s.Base); ok {
			if sn, isRef := refBaseOf(v.ty); isRef {
				rm := &RefMeaning{
					Origin:     s,
					StructName: sn,
					Field:      s.Field,
					IsWrite:    true,
					IsMutRef:   v.mutRef,
					NilCheck: l.m.addCheck(&CheckNode{
						Kind:   CheckNilRef,
						Origin: s,
						Fn:     l.fn,
						Span:   s.Span,
					}),
				}
				if !v.mutRef {
					rm.BorrowCheck = l.m.addCheck(&CheckNode{
						Kind:   CheckBorrowMutate,
						Origin: s,
						Fn:     l.fn,
						Span:   s.Span,
					})
				}
				l.m.Refs[s] = rm
			}
		}
	case *IndexAssignStmt:
		l.lowerExpr(s.Index)
		l.lowerExpr(s.Value)
		if v, ok := l.lookup(s.Base); ok && strings.HasPrefix(v.ty, "slice:") {
			chk := l.m.addCheck(&CheckNode{
				Kind:   CheckSliceBounds,
				Origin: s,
				Fn:     l.fn,
				Span:   s.Span,
			})
			l.m.Indexes[s] = &IndexMeaning{Origin: s, BaseType: v.ty, Check: chk}
			l.m.Copies[s] = &CopyMeaning{
				Origin: s,
				Kind:   CopySliceCoW,
				Target: &IdentExpr{Name: s.Base, Span: s.Span},
				Type:   v.ty,
			}
		}
	case *ReturnStmt:
		if len(s.Values) > 0 {
			for _, v := range s.Values {
				l.lowerExpr(v)
			}
		} else if s.Value != nil {
			l.lowerExpr(s.Value)
		}
	case *IfStmt:
		l.lowerExpr(s.Cond)
		l.pushScope()
		l.lowerStmts(s.Then)
		l.popScope()
		if len(s.Else) > 0 {
			l.pushScope()
			l.lowerStmts(s.Else)
			l.popScope()
		}
	case *WhileStmt:
		for invIdx, inv := range s.Invariants {
			if isSpecOnlyExpr(inv.Expr) || l.exprUsesGhost(inv.Expr) {
				continue
			}
			l.lowerExpr(inv.Expr)
			entryChk := l.m.addCheck(&CheckNode{
				Kind:        CheckLoopInvEntry,
				Origin:      s,
				Fn:          l.fn,
				Span:        inv.Span,
				ContractIdx: invIdx,
				CondExpr:    inv.Expr,
			})
			bodyChk := l.m.addCheck(&CheckNode{
				Kind:        CheckLoopInvBody,
				Origin:      s,
				Fn:          l.fn,
				Span:        inv.Span,
				ContractIdx: invIdx,
				CondExpr:    inv.Expr,
			})
			k := invKey{stmt: s, idx: invIdx}
			l.m.InvLink[k] = [2]*CheckNode{entryChk, bodyChk}
			if l.fm != nil {
				l.fm.LoopInvs[k] = [2]*CheckNode{entryChk, bodyChk}
			}
		}
		l.lowerExpr(s.Cond)
		l.pushScope()
		l.lowerStmts(s.Body)
		l.popScope()
	case *RegionStmt:
		l.pushScope()
		l.lowerStmts(s.Body)
		l.popScope()
	case *GhostBlockStmt, *ConstDeclStmt, *BreakStmt, *ContinueStmt:
		return
	case *DeferStmt:
		l.lowerStmt(s.Stmt)
	case *ExprStmt:
		l.lowerExpr(s.Expr)
	case *MatchStmt:
		et := l.lowerExpr(s.Expr)
		ename := strings.TrimPrefix(et, "enum:")
		ed := l.cg.enums[ename]
		for _, arm := range s.Arms {
			l.pushScope()
			if arm.Binding != "" && arm.Binding != "_" && ed != nil {
				for _, v := range ed.Variants {
					if v.Name == arm.Variant && v.HasType {
						l.declare(arm.Binding, mlVar{ty: l.cg.valTy(v.Type)})
						break
					}
				}
			}
			l.lowerStmts(arm.Body)
			l.popScope()
		}
	case *SwitchStmt:
		if s.Expr != nil {
			l.lowerExpr(s.Expr)
		}
		for _, sc := range s.Cases {
			for _, v := range sc.Values {
				l.lowerExpr(v)
			}
			l.pushScope()
			l.lowerStmts(sc.Body)
			l.popScope()
		}
	case *WithStmt:
		ty := l.lowerWithTarget(s.Target, s.IsMut)
		if strings.HasPrefix(ty, "mutex:") {
			l.m.Refs[s] = &RefMeaning{
				Origin:  s,
				IsWrite: s.IsMut,
				IsMutex: true,
				NilCheck: l.m.addCheck(&CheckNode{
					Kind:   CheckNilMutex,
					Origin: s,
					Fn:     l.fn,
					Span:   s.Span,
				}),
			}
			elemTy := l.cg.elemValTyFromKey(strings.TrimPrefix(ty, "mutex:"))
			l.pushScope()
			l.declare(s.Name, mlVar{ty: elemTy})
			l.lowerStmts(s.Body)
			l.popScope()
			return
		}
		if sn, isRef := refBaseOf(ty); isRef {
			bk := CheckBorrowRead
			if s.IsMut {
				bk = CheckBorrowDouble
			}
			l.m.Refs[s] = &RefMeaning{
				Origin:     s,
				StructName: sn,
				IsWrite:    s.IsMut,
				IsMutRef:   l.isMutRefExpr(s.Target),
				NilCheck: l.m.addCheck(&CheckNode{
					Kind:   CheckNilRef,
					Origin: s,
					Fn:     l.fn,
					Span:   s.Span,
				}),
				BorrowCheck: l.m.addCheck(&CheckNode{
					Kind:   bk,
					Origin: s,
					Fn:     l.fn,
					Span:   s.Span,
				}),
			}
		}
		l.pushScope()
		l.declare(s.Name, mlVar{ty: ty, mutRef: s.IsMut && strings.HasPrefix(ty, "ref:")})
		l.lowerStmts(s.Body)
		l.popScope()
	}
}

// lowerWithTarget lowers an lvalue/projection chain for `with` and mut arguments.
func (l *meaningLowerer) lowerWithTarget(e Expr, isMut bool) string {
	switch ex := e.(type) {
	case *FieldExpr:
		bt := l.lowerWithTarget(ex.X, isMut)
		if strings.HasPrefix(bt, "structptr:") {
			return l.cg.fieldValTy(strings.TrimPrefix(bt, "structptr:"), ex.Field)
		}
		if strings.HasPrefix(bt, "struct:") {
			return l.cg.fieldValTy(strings.TrimPrefix(bt, "struct:"), ex.Field)
		}
		if sn, isRef := refBaseOf(bt); isRef {
			bk := CheckBorrowRead
			if isMut {
				bk = CheckBorrowDouble
			}
			l.m.Refs[ex] = &RefMeaning{
				Origin:     ex,
				StructName: sn,
				Field:      ex.Field,
				IsWrite:    isMut,
				IsMutRef:   l.isMutRefExpr(ex.X),
				NilCheck: l.m.addCheck(&CheckNode{
					Kind:   CheckNilRef,
					Origin: ex,
					Fn:     l.fn,
					Span:   ex.Span,
				}),
				BorrowCheck: l.m.addCheck(&CheckNode{
					Kind:   bk,
					Origin: ex,
					Fn:     l.fn,
					Span:   ex.Span,
				}),
			}
			return l.cg.fieldValTy(sn, ex.Field)
		}
	case *IndexExpr:
		var bt string
		if ex.BaseExpr != nil {
			bt = l.lowerWithTarget(ex.BaseExpr, isMut)
		} else if v, ok := l.lookup(ex.Base); ok {
			bt = v.ty
		}
		l.lowerExpr(ex.Index)
		if strings.HasPrefix(bt, "slice:") {
			l.m.Indexes[ex] = &IndexMeaning{
				Origin:   ex,
				BaseType: bt,
				Check: l.m.addCheck(&CheckNode{
					Kind:   CheckSliceBounds,
					Origin: ex,
					Fn:     l.fn,
					Span:   ex.Span,
				}),
			}
			if isMut {
				l.m.Copies[ex] = &CopyMeaning{
					Origin: ex,
					Kind:   CopySliceCoW,
					Target: ex.BaseExpr,
					Type:   bt,
				}
			}
			return l.cg.sliceElemValTy(bt)
		}
	}
	return l.lowerExpr(e)
}

func (l *meaningLowerer) lowerExpr(e Expr) string {
	if e == nil {
		return "i64"
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return "u64"
		}
		return "i64"
	case *FloatLitExpr:
		return "flit"
	case *BoolLitExpr:
		return "bool"
	case *NilLitExpr:
		return "nil"
	case *StrLitExpr:
		return "str"
	case *IdentExpr:
		if v, ok := l.lookup(ex.Name); ok {
			return v.ty
		}
		if fn := l.cg.funcs[ex.Name]; fn != nil {
			return l.cg.fnValTyOfDecl(fn)
		}
		if tr, ok := l.f.ExprTypes[ex]; ok && tr.Name != "" {
			return l.cg.valTy(tr)
		}
		return "i64"
	case *UnaryExpr:
		xt := l.lowerExpr(ex.X)
		if ex.Op == "!" {
			return "bool"
		}
		if ex.Op == "-" {
			if l.exactMode && isWideOrInt(xt) {
				chk := l.m.addCheck(&CheckNode{
					Kind:    CheckStructInvTooLarge,
					Origin:  ex,
					Fn:      l.fn,
					Span:    ex.Span,
					Arith:   ArithExact,
					IntType: "wide",
					Op:      "neg",
				})
				l.m.Arith[ex] = &ArithMeaning{
					Origin:        ex,
					Op:            "neg",
					Mode:          ArithExact,
					IntType:       "wide",
					LeftType:      xt,
					Checks:        []*CheckNode{chk},
					OverflowCheck: chk,
				}
				return "wide"
			}
			if isIntType(xt) {
				chk := l.m.addCheck(&CheckNode{
					Kind:    CheckIntOverflow,
					Origin:  ex,
					Fn:      l.fn,
					Span:    ex.Span,
					Arith:   ArithChecked,
					IntType: xt,
					Op:      "neg",
				})
				l.m.Arith[ex] = &ArithMeaning{
					Origin:        ex,
					Op:            "neg",
					Mode:          ArithChecked,
					IntType:       xt,
					LeftType:      xt,
					Checks:        []*CheckNode{chk},
					OverflowCheck: chk,
				}
				return xt
			}
			l.m.Arith[ex] = &ArithMeaning{
				Origin:   ex,
				Op:       "neg",
				Mode:     ArithNone,
				IntType:  xt,
				LeftType: xt,
			}
		}
		return xt
	case *BinaryExpr:
		lt := l.lowerExpr(ex.Left)
		rt := l.lowerExpr(ex.Right)
		switch ex.Op {
		case "&&", "||", "==>":
			return "bool"
		case "==", "!=", "<", "<=", ">", ">=":
			return "bool"
		case "&", "|", "^":
			if lt == "u64" {
				return "u64"
			}
			return "i64"
		case "<<", ">>":
			lty, rty := "i64", "i64"
			if lt == "u64" {
				lty = "u64"
				if rt == "u64" {
					rty = "u64"
				}
			}
			chk := l.m.addCheck(&CheckNode{
				Kind:    CheckShiftRange,
				Origin:  ex,
				Fn:      l.fn,
				Span:    ex.Span,
				Arith:   ArithChecked,
				IntType: lty,
				Op:      ex.Op,
			})
			l.m.Arith[ex] = &ArithMeaning{
				Origin:     ex,
				Op:         ex.Op,
				Mode:       ArithChecked,
				IntType:    lty,
				LeftType:   lty,
				RightType:  rty,
				Checks:     []*CheckNode{chk},
				ShiftCheck: chk,
			}
			return lty
		case "+", "-", "*", "/", "%":
			if l.exactMode && isWideOrInt(lt) && isWideOrInt(rt) {
				am := &ArithMeaning{
					Origin:    ex,
					Op:        ex.Op,
					Mode:      ArithExact,
					IntType:   "wide",
					LeftType:  lt,
					RightType: rt,
				}
				if ex.Op == "/" || ex.Op == "%" {
					if ex.Op == "/" {
						am.DivMod = DivExact
					} else {
						am.DivMod = ModExact
					}
					chk := l.m.addCheck(&CheckNode{
						Kind:    CheckStructInvDivZero,
						Origin:  ex,
						Fn:      l.fn,
						Span:    ex.Span,
						Arith:   ArithExact,
						IntType: "wide",
						Op:      ex.Op,
					})
					am.DivZeroCheck = chk
					am.Checks = []*CheckNode{chk}
				} else {
					chk := l.m.addCheck(&CheckNode{
						Kind:    CheckStructInvTooLarge,
						Origin:  ex,
						Fn:      l.fn,
						Span:    ex.Span,
						Arith:   ArithExact,
						IntType: "wide",
						Op:      ex.Op,
					})
					am.OverflowCheck = chk
					am.Checks = []*CheckNode{chk}
				}
				l.m.Arith[ex] = am
				return "wide"
			}
			if lt == "str" && rt == "str" && ex.Op == "+" {
				return "str"
			}
			ty := resolveBinArithType(ex.Op, ex.Left, ex.Right, lt, rt)
			if isIntType(ty) {
				am := &ArithMeaning{
					Origin:    ex,
					Op:        ex.Op,
					Mode:      ArithChecked,
					IntType:   ty,
					LeftType:  lt,
					RightType: rt,
				}
				switch ex.Op {
				case "+", "-", "*":
					chk := l.m.addCheck(&CheckNode{
						Kind:    CheckIntOverflow,
						Origin:  ex,
						Fn:      l.fn,
						Span:    ex.Span,
						Arith:   ArithChecked,
						IntType: ty,
						Op:      ex.Op,
					})
					am.OverflowCheck = chk
					am.Checks = []*CheckNode{chk}
				case "/":
					am.DivMod = DivChecked
					dz := l.m.addCheck(&CheckNode{
						Kind:    CheckDivZero,
						Origin:  ex,
						Fn:      l.fn,
						Span:    ex.Span,
						Arith:   ArithChecked,
						IntType: ty,
						Op:      ex.Op,
					})
					am.DivZeroCheck = dz
					am.Checks = append(am.Checks, dz)
					if isSignedIntType(ty) {
						ov := l.m.addCheck(&CheckNode{
							Kind:    CheckIntOverflow,
							Origin:  ex,
							Fn:      l.fn,
							Span:    ex.Span,
							Arith:   ArithChecked,
							IntType: ty,
							Op:      ex.Op,
						})
						am.OverflowCheck = ov
						am.Checks = append(am.Checks, ov)
					}
				case "%":
					if isSignedIntType(ty) {
						am.DivMod = ModMinNeg1Zero
					} else {
						am.DivMod = DivChecked
					}
					dz := l.m.addCheck(&CheckNode{
						Kind:    CheckDivZero,
						Origin:  ex,
						Fn:      l.fn,
						Span:    ex.Span,
						Arith:   ArithChecked,
						IntType: ty,
						Op:      ex.Op,
					})
					am.DivZeroCheck = dz
					am.Checks = []*CheckNode{dz}
				}
				l.m.Arith[ex] = am
				return ty
			}
			l.m.Arith[ex] = &ArithMeaning{
				Origin:    ex,
				Op:        ex.Op,
				Mode:      ArithNone,
				IntType:   ty,
				LeftType:  lt,
				RightType: rt,
			}
			return ty
		}
		return "i64"
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, ok2 := l.cg.enums[id.Name]; ok2 {
				return "enum:" + ed.Name
			}
		}
		xt := l.lowerExpr(ex.X)
		if strings.HasPrefix(xt, "structptr:") {
			return l.cg.fieldValTy(strings.TrimPrefix(xt, "structptr:"), ex.Field)
		}
		if strings.HasPrefix(xt, "struct:") {
			return l.cg.fieldValTy(strings.TrimPrefix(xt, "struct:"), ex.Field)
		}
		if sn, isRef := refBaseOf(xt); isRef {
			mutRef := l.isMutRefExpr(ex.X)
			rm := &RefMeaning{
				Origin:     ex,
				StructName: sn,
				Field:      ex.Field,
				IsWrite:    false,
				IsMutRef:   mutRef,
				NilCheck: l.m.addCheck(&CheckNode{
					Kind:   CheckNilRef,
					Origin: ex,
					Fn:     l.fn,
					Span:   ex.Span,
				}),
			}
			if !mutRef {
				rm.BorrowCheck = l.m.addCheck(&CheckNode{
					Kind:   CheckBorrowRead,
					Origin: ex,
					Fn:     l.fn,
					Span:   ex.Span,
				})
			}
			l.m.Refs[ex] = rm
			return l.cg.fieldValTy(sn, ex.Field)
		}
		if tr, ok := l.f.ExprTypes[ex]; ok && tr.Name != "" {
			return l.cg.valTy(tr)
		}
		return "i64"
	case *IndexExpr:
		var bt string
		if ex.BaseExpr != nil {
			bt = l.lowerExpr(ex.BaseExpr)
		} else if v, ok := l.lookup(ex.Base); ok {
			bt = v.ty
		}
		l.lowerExpr(ex.Index)
		if bt == "str" {
			l.m.Indexes[ex] = &IndexMeaning{
				Origin:   ex,
				BaseType: "str",
				Check: l.m.addCheck(&CheckNode{
					Kind:   CheckStrBounds,
					Origin: ex,
					Fn:     l.fn,
					Span:   ex.Span,
				}),
			}
			return "i64"
		}
		if strings.HasPrefix(bt, "slice:") {
			l.m.Indexes[ex] = &IndexMeaning{
				Origin:   ex,
				BaseType: bt,
				Check: l.m.addCheck(&CheckNode{
					Kind:   CheckSliceBounds,
					Origin: ex,
					Fn:     l.fn,
					Span:   ex.Span,
				}),
			}
			return l.cg.sliceElemValTy(bt)
		}
		return "i64"
	case *SliceExpr:
		bt := "str"
		if v, ok := l.lookup(ex.Base); ok {
			bt = v.ty
		}
		if ex.Lo != nil {
			l.lowerExpr(ex.Lo)
		}
		if ex.Hi != nil {
			l.lowerExpr(ex.Hi)
		}
		l.m.Slices[ex] = &SliceMeaning{Origin: ex, BaseType: bt, Clamps: true}
		return bt
	case *StructLitExpr:
		for _, fld := range ex.Fields {
			l.lowerExpr(fld.Value)
		}
		return "struct:" + ex.TypeName
	case *FnLitExpr:
		l.pushScope()
		for _, p := range ex.Params {
			ty := l.cg.paramValTy(p)
			l.declare(p.Name, mlVar{ty: ty, mutRef: p.Mode == ModeMut && strings.HasPrefix(ty, "ref:"), ghost: p.Ghost})
		}
		for _, ct := range ex.Contracts {
			if !isSpecOnlyExpr(ct.Expr) && !l.exprUsesGhost(ct.Expr) {
				l.lowerExpr(ct.Expr)
			}
		}
		l.lowerStmts(ex.Body)
		l.popScope()
		return l.cg.fnValTyOfLit(ex)
	case *CallExpr:
		return l.lowerCall(ex)
	case *QuantExpr:
		return "bool"
	}
	return "i64"
}

func (l *meaningLowerer) resolveDirectFn(ex *CallExpr) *FnDecl {
	if fn := l.cg.funcs[ex.Callee]; fn != nil {
		return fn
	}
	if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
		recvName, methName := ex.Callee[:idx], ex.Callee[idx+1:]
		if v, ok := l.lookup(recvName); ok {
			ty := v.ty
			if strings.HasPrefix(ty, "struct:") || strings.HasPrefix(ty, "structptr:") || strings.HasPrefix(ty, "ref:") {
				sn := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ty, "structptr:"), "struct:"), "ref:")
				return l.cg.findIfaceMethod(sn, methName)
			}
		}
	}
	return nil
}

func (l *meaningLowerer) lowerCall(ex *CallExpr) string {
	// Skip proof-only calls completely.
	if isProofStmtCall(ex.Callee) {
		return "i64"
	}
	if ex.Callee == "old" && len(ex.Args) == 1 {
		return l.lowerExpr(ex.Args[0].Expr)
	}
	argTys := make([]string, len(ex.Args))
	for i, a := range ex.Args {
		if a.Mode == ModeMut {
			argTys[i] = l.lowerWithTarget(a.Expr, true)
		} else {
			argTys[i] = l.lowerExpr(a.Expr)
		}
	}

	// First-class function value call (local variable or parameter).
	if v, ok := l.lookup(ex.Callee); ok && strings.HasPrefix(v.ty, "fn:") {
		_, rty := parseFnSig(v.ty)
		l.m.Calls[ex] = &CallMeaning{
			Origin: ex,
			NilFuncCheck: l.m.addCheck(&CheckNode{
				Kind:   CheckNilFunc,
				Origin: ex,
				Fn:     l.fn,
				Span:   ex.Span,
			}),
		}
		return rty
	}

	// Direct user function call.
	if fn := l.cg.funcs[ex.Callee]; fn != nil {
		if !fn.Ghost {
			l.lowerDirectCallChecks(ex, fn, argTys)
		}
		return l.cg.valTy(fn.RetType)
	}

	// Builtins (wrapping arith, casts, slices, maps, SIMD, assert, etc.).
	switch ex.Callee {
	case "wrap_add", "wrap_sub", "wrap_mul":
		op := map[string]string{"wrap_add": "+", "wrap_sub": "-", "wrap_mul": "*"}[ex.Callee]
		l.m.Arith[ex] = &ArithMeaning{
			Origin:    ex,
			Op:        op,
			Mode:      ArithWrapping,
			IntType:   "i64",
			LeftType:  "i64",
			RightType: "i64",
		}
		return "i64"
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
		srcTy := "i64"
		if len(argTys) > 0 {
			srcTy = argTys[0]
		}
		mode := classifyCastMode(srcTy, ex.Callee, l.exactMode)
		cm := &CastMeaning{
			Origin:  ex,
			Mode:    mode,
			SrcType: srcTy,
			DstType: ex.Callee,
		}
		if mode == CastExactFit {
			cm.Check = l.m.addCheck(&CheckNode{
				Kind:    CheckStructInvNarrow,
				Origin:  ex,
				Fn:      l.fn,
				Span:    ex.Span,
				Arith:   ArithExact,
				IntType: ex.Callee,
			})
		}
		l.m.Casts[ex] = cm
		return ex.Callee
	case "str_slice":
		l.m.Slices[ex] = &SliceMeaning{Origin: ex, BaseType: "str", Clamps: true}
		return "str"
	case "str_byte":
		l.m.Indexes[ex] = &IndexMeaning{
			Origin:   ex,
			BaseType: "str",
			Check: l.m.addCheck(&CheckNode{
				Kind:   CheckStrBounds,
				Origin: ex,
				Fn:     l.fn,
				Span:   ex.Span,
			}),
		}
		return "i64"
	case "push":
		if len(argTys) > 0 && strings.HasPrefix(argTys[0], "slice:") {
			l.m.Copies[ex] = &CopyMeaning{
				Origin: ex,
				Kind:   CopySliceCoW,
				Target: ex.Args[0].Expr,
				Type:   argTys[0],
			}
		}
		return "i64"
	case "map_get":
		if len(argTys) > 0 && strings.HasPrefix(argTys[0], "map:") {
			kt, vt := l.cg.mapKeyValTy(argTys[0])
			l.m.Maps[ex] = &MapMeaning{
				Origin:          ex,
				Op:              "map_get",
				MapType:         argTys[0],
				KeyType:         kt,
				ValType:         vt,
				MissReturnsZero: true,
			}
			return vt
		}
		return "i64"
	case "map_set", "map_del":
		if len(argTys) > 0 && strings.HasPrefix(argTys[0], "map:") {
			kt, vt := l.cg.mapKeyValTy(argTys[0])
			l.m.Maps[ex] = &MapMeaning{
				Origin:  ex,
				Op:      ex.Callee,
				MapType: argTys[0],
				KeyType: kt,
				ValType: vt,
				CoW:     true,
			}
			l.m.Copies[ex] = &CopyMeaning{
				Origin: ex,
				Kind:   CopyMapCoW,
				Target: ex.Args[0].Expr,
				Type:   argTys[0],
			}
		}
		return "i64"
	case "assert":
		kind := CheckAssert
		var condExpr, msgExpr Expr
		if len(ex.Args) >= 1 {
			condExpr = ex.Args[0].Expr
		}
		if len(ex.Args) == 2 {
			kind = CheckAssertMsg
			msgExpr = ex.Args[1].Expr
		}
		l.m.Calls[ex] = &CallMeaning{
			Origin: ex,
			AssertCheck: l.m.addCheck(&CheckNode{
				Kind:     kind,
				Origin:   ex,
				Fn:       l.fn,
				Span:     ex.Span,
				CondExpr: condExpr,
				MsgExpr:  msgExpr,
			}),
		}
		return "i64"
	case "new":
		if len(argTys) == 1 && strings.HasPrefix(argTys[0], "struct:") {
			return "ref:" + strings.TrimPrefix(argTys[0], "struct:")
		}
		if tr, ok := l.f.ExprTypes[ex]; ok && tr.Name != "" {
			return l.cg.valTy(tr)
		}
		return "ref:"
	case "append":
		if len(argTys) > 0 {
			return argTys[0]
		}
		return "slice:i64"
	case "map_keys":
		if len(argTys) > 0 && strings.HasPrefix(argTys[0], "map:") {
			kt, _ := l.cg.mapKeyValTy(argTys[0])
			return "slice:" + kt
		}
		return "slice:str"
	case "make_map_str_i64":
		return "map:str:i64"
	case "make_map_str_str":
		return "map:str:str"
	case "chan_recv", "chan_try_recv":
		if len(argTys) > 0 && strings.HasPrefix(argTys[0], "chan:") {
			return l.cg.elemValTyFromKey(strings.TrimPrefix(argTys[0], "chan:"))
		}
		return "i64"
	case "mutex_get":
		if len(argTys) > 0 && strings.HasPrefix(argTys[0], "mutex:") {
			return l.cg.elemValTyFromKey(strings.TrimPrefix(argTys[0], "mutex:"))
		}
		return "i64"
	case "str_to_bytes", "csprng_bytes", "file_read_u8", "tcp_read", "tcp_read_n", "tls_read":
		return "slice:u8"
	case "dir_list":
		return "slice:str"
	case "file_read_bytes":
		return "slice:i64"
	case "bytes_to_str", "str_concat", "i64_to_str", "f64_to_str", "sha256_hex",
		"ed25519_pubkey", "ed25519_sign", "args_get", "file_read_text", "env_get",
		"http_get", "tcp_peer_addr":
		return "str"
	case "is_nil", "f64_is_nan", "f64_is_inf":
		return "bool"
	case "f32_from_bits":
		return "f32"
	case "f64_from_bits", "str_to_f64", "f64_nan", "f64_inf":
		return "f64"
	case "sqrt", "rsqrt", "exp", "log", "cos", "sin":
		if len(argTys) > 0 && argTys[0] == "f64" {
			return "f64"
		}
		return "f32"
	case "pow":
		if (len(argTys) > 0 && argTys[0] == "f64") || (len(argTys) > 1 && argTys[1] == "f64") {
			return "f64"
		}
		return "f32"
	}

	if strings.HasPrefix(ex.Callee, "make_slice_") {
		dt := strings.TrimPrefix(ex.Callee, "make_slice_")
		st := l.cg.sliceValTyFromDType(dt)
		if ex.MakeType != nil && ex.MakeType.Name == "Slice" {
			st = l.cg.valTy(*ex.MakeType)
		}
		l.m.Indexes[ex] = &IndexMeaning{
			Origin:   ex,
			BaseType: st,
			Check: l.m.addCheck(&CheckNode{
				Kind:   CheckMakeSliceLen,
				Origin: ex,
				Fn:     l.fn,
				Span:   ex.Span,
			}),
		}
		return st
	}
	if strings.HasPrefix(ex.Callee, "make_map:") {
		if ex.MakeType != nil {
			return l.cg.valTy(*ex.MakeType)
		}
		return "map:" + strings.TrimPrefix(ex.Callee, "make_map:")
	}
	if strings.HasPrefix(ex.Callee, "make_chan:") {
		if ex.MakeType != nil {
			return l.cg.valTy(*ex.MakeType)
		}
		return "chan:" + strings.TrimPrefix(ex.Callee, "make_chan:")
	}
	if strings.HasPrefix(ex.Callee, "make_mutex:") {
		if ex.MakeType != nil {
			return l.cg.valTy(*ex.MakeType)
		}
		return "mutex:" + strings.TrimPrefix(ex.Callee, "make_mutex:")
	}

	if w, isMem := simdLoadStoreWidth(ex.Callee); isMem {
		if ck, ok := simdCheckKind(ex.Callee); ok {
			bt := ""
			if len(argTys) > 0 {
				bt = argTys[0]
			}
			l.m.Indexes[ex] = &IndexMeaning{
				Origin:   ex,
				BaseType: bt,
				Width:    int(w),
				Check: l.m.addCheck(&CheckNode{
					Kind:      ck,
					Origin:    ex,
					Fn:        l.fn,
					Span:      ex.Span,
					SimdWidth: int(w),
				}),
			}
			if isSimdStoreBuiltin(ex.Callee) && len(ex.Args) > 0 {
				l.m.Copies[ex] = &CopyMeaning{
					Origin: ex,
					Kind:   CopySliceCoW,
					Target: ex.Args[0].Expr,
					Type:   bt,
				}
			}
		}
		return simdBuiltinSigs[ex.Callee].ret
	}

	// Receiver method calls (enum constructor, interface dispatch, struct/Ref method).
	if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
		recvName, methName := ex.Callee[:idx], ex.Callee[idx+1:]
		if ed, ok := l.cg.enums[recvName]; ok {
			return "enum:" + ed.Name
		}
		if v, ok := l.lookup(recvName); ok {
			ty := v.ty
			if strings.HasPrefix(ty, "cap:") {
				if spec, found := capMethodLookup(strings.TrimPrefix(ty, "cap:"), methName, ex.Span); found {
					return l.cg.valTy(spec.ret)
				}
			}
			if strings.HasPrefix(ty, "iface:") {
				iname := strings.TrimPrefix(ty, "iface:")
				if iface, ok2 := l.cg.ifaces[iname]; ok2 {
					for _, im := range iface.Methods {
						if im.Name == methName {
							cm := &CallMeaning{
								Origin: ex,
								NilIfaceCheck: l.m.addCheck(&CheckNode{
									Kind:   CheckNilInterface,
									Origin: ex,
									Fn:     l.fn,
									Span:   ex.Span,
								}),
							}
							l.attachAliasChecks(cm, ex, im.Params, argTys)
							l.m.Calls[ex] = cm
							return l.cg.valTy(im.RetType)
						}
					}
				}
			}
			if strings.HasPrefix(ty, "struct:") || strings.HasPrefix(ty, "structptr:") || strings.HasPrefix(ty, "ref:") {
				sn := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ty, "structptr:"), "struct:"), "ref:")
				if mfn := l.cg.findIfaceMethod(sn, methName); mfn != nil {
					fullArgTys := append([]string{ty}, argTys...)
					l.lowerDirectCallChecks(ex, mfn, fullArgTys)
					return l.cg.valTy(mfn.RetType)
				}
			}
		}
	}

	if tr, ok := l.f.ExprTypes[ex]; ok && tr.Name != "" {
		return l.cg.valTy(tr)
	}
	return "i64"
}

func (l *meaningLowerer) lowerDirectCallChecks(ex *CallExpr, fn *FnDecl, argTys []string) {
	cm := &CallMeaning{Origin: ex}
	anyCheck := false
	for i, p := range fn.Params {
		if i >= len(argTys) {
			break
		}
		pt := l.cg.paramValTy(p)
		at := argTys[i]
		// Passing Ref[S] to a by-value struct:S parameter (e.g. by-value method on Ref[S]).
		if strings.HasPrefix(pt, "struct:") {
			if sn, isRef := refBaseOf(at); isRef {
				if cm.RefValRecvChecks == nil {
					cm.RefValRecvChecks = map[int]*RefMeaning{}
				}
				cm.RefValRecvChecks[i] = &RefMeaning{
					Origin:     ex,
					StructName: sn,
					IsWrite:    false,
					NilCheck: l.m.addCheck(&CheckNode{
						Kind:   CheckNilRef,
						Origin: ex,
						Fn:     l.fn,
						Span:   ex.Span,
					}),
					BorrowCheck: l.m.addCheck(&CheckNode{
						Kind:   CheckBorrowRead,
						Origin: ex,
						Fn:     l.fn,
						Span:   ex.Span,
					}),
				}
				anyCheck = true
			}
		}
	}
	if l.attachAliasChecks(cm, ex, fn.Params, argTys) {
		anyCheck = true
	}
	if anyCheck {
		l.m.Calls[ex] = cm
	}
}

func (l *meaningLowerer) attachAliasChecks(cm *CallMeaning, ex *CallExpr, params []Param, argTys []string) bool {
	refCount, mutRefCount, mutPtrCount := 0, 0, 0
	for i, p := range params {
		pt := l.cg.paramValTy(p)
		if strings.HasPrefix(pt, "ref:") {
			refCount++
			if p.Mode == ModeMut {
				mutRefCount++
			}
		} else if isMutHandleParam(p, pt) || isStructPtr(pt) {
			mutPtrCount++
		} else if i < len(argTys) && strings.HasPrefix(argTys[i], "ref:") && p.Mode == ModeMut {
			refCount++
			mutRefCount++
		}
	}
	added := false
	if mutRefCount > 0 && refCount >= 2 {
		cm.AliasRefCheck = l.m.addCheck(&CheckNode{
			Kind:   CheckAliasedRef,
			Origin: ex,
			Fn:     l.fn,
			Span:   ex.Span,
		})
		added = true
	}
	if mutPtrCount >= 2 {
		cm.AliasMutCheck = l.m.addCheck(&CheckNode{
			Kind:   CheckAliasedMut,
			Origin: ex,
			Fn:     l.fn,
			Span:   ex.Span,
		})
		added = true
	}
	return added
}
