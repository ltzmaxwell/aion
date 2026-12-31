package main

import (
	"fmt"
	"strings"
)

// Codegen performance analysis helpers (Milestone 6.2):
// provably non-trapping statements omit aion_trace_set_line(line) TLS stores.

func (g *cgen) isPurePrimitiveCall(callee string, nargs int) bool {
	if g.Funcs[callee] != nil || g.localNames[callee] {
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

// exprCanTrapOrCall conservatively returns true if evaluating e may trap or call.
func (g *cgen) exprCanTrapOrCall(e Expr) bool {
	if e == nil {
		return false
	}
	switch ex := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *NilLitExpr, *StrLitExpr:
		return false
	case *IdentExpr:
		if g.ruleMayStop(ex) {
			return true
		}
		if v := g.find(ex.Name); v != nil && v.okVar != "" {
			return true
		}
		return false
	case *UnaryExpr:
		if g.exprCanTrapOrCall(ex.X) {
			return true
		}
		if ex.Op == "!" || ex.Op == "~" {
			return false
		}
		if ex.Op == "-" {
			am := g.meaning.Arith[ex]
			return am == nil || (am.Mode != ArithNone && !am.AllChecksProven())
		}
		return true
	case *BinaryExpr:
		if g.exprCanTrapOrCall(ex.Left) || g.exprCanTrapOrCall(ex.Right) {
			return true
		}
		switch ex.Op {
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||", "&", "|", "^":
			return false
		case "+", "-", "*", "/", "%":
			am := g.meaning.Arith[ex]
			return am == nil || (am.Mode != ArithNone && !am.AllChecksProven())
		case "<<", ">>":
			if k, ok := nonNegBitMask(ex.Right); ok && k < 64 {
				return false
			}
			am := g.meaning.Arith[ex]
			return am == nil || !am.AllChecksProven()
		default:
			return true
		}
	case *IndexExpr:
		if len(ex.Rest) > 0 {
			return true
		}
		if ex.BaseExpr != nil && g.exprCanTrapOrCall(ex.BaseExpr) {
			return true
		}
		if g.exprCanTrapOrCall(ex.Index) {
			return true
		}
		im := g.meaning.Indexes[ex]
		if im == nil || im.Check == nil || !im.Check.IsProven() {
			return true
		}
		baseName := ex.Base
		if baseName == "" {
			if id, ok := ex.BaseExpr.(*IdentExpr); ok {
				baseName = id.Name
			}
		}
		if baseName != "" {
			if ty, ok := g.lookupOpt(baseName); ok && (strings.HasPrefix(ty, "slice:") || ty == "str") {
				return false
			}
		}
		return true
	case *FieldExpr:
		if g.ruleMayStop(ex) || g.exprCanTrapOrCall(ex.X) {
			return true
		}
		if id, ok := ex.X.(*IdentExpr); ok {
			if ty, found := g.lookupOpt(id.Name); found && (strings.HasPrefix(ty, "struct:") || strings.HasPrefix(ty, "structptr:")) {
				return false
			}
		}
		// Value-struct field read on a proven-safe slice index (e.g. `receipts[k].fee`) cannot trap.
		if ix, ok := ex.X.(*IndexExpr); ok {
			baseName := ix.Base
			if baseName == "" {
				if id, ok := ix.BaseExpr.(*IdentExpr); ok {
					baseName = id.Name
				}
			}
			if baseName != "" {
				if ty, found := g.lookupOpt(baseName); found && strings.HasPrefix(ty, "slice:") && strings.HasPrefix(g.SliceElemValTy(ty), "struct:") {
					return false
				}
			}
		}
		return true
	case *StructLitExpr:
		sd := g.Structs[ex.TypeName]
		if sd == nil || g.ruleMayStop(ex) || g.LitNeedsRule(ex, sd, nil) {
			return true
		}
		provided := make(map[string]bool, len(ex.Fields))
		for i, fld := range ex.Fields {
			if g.exprCanTrapOrCall(fld.Value) {
				return true
			}
			fname := fld.Name
			if fname == "" && i < len(sd.Fields) {
				fname = sd.Fields[i].Name
			}
			if fname != "" {
				provided[fname] = true
				if strings.HasPrefix(g.FieldValTy(sd.Name, fname), "iface:") {
					return true
				}
			}
		}
		// Omitted fields that allocate (slice/map/chan/mutex), require interface conversion, or
		// contain nested structs/arrays may trap on OOM or rule checks.
		for _, sf := range sd.Fields {
			if provided[sf.Name] {
				continue
			}
			ft := g.ValTy(sf.Type)
			if !isZeroNonTrappingScalarTy(ft) {
				return true
			}
		}
		return false
	case *CallExpr:
		if !g.isPurePrimitiveCall(ex.Callee, len(ex.Args)) {
			return true
		}
		for _, a := range ex.Args {
			if g.exprCanTrapOrCall(a.Expr) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func isZeroNonTrappingScalarTy(ft string) bool {
	switch ft {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool", "str":
		return true
	}
	return false
}

func (g *cgen) fnHasRuntimeRequires(fn *FnDecl) bool {
	fm := g.meaning.Fns[fn]
	if fm == nil {
		g.fail(fn.Span, "internal: missing lowered FnMeaning for %q", fn.Name)
		return true
	}
	return len(fm.Requires) > 0
}

func (g *cgen) fnHasRuntimeEnsures(fn *FnDecl) bool {
	fm := g.meaning.Fns[fn]
	if fm == nil {
		g.fail(fn.Span, "internal: missing lowered FnMeaning for %q", fn.Name)
		return true
	}
	if len(fm.Ensures) == 0 {
		return false
	}
	return !g.allEnsuresProven(fn)
}

func (g *cgen) fnHasRuntimeExitRules(fn *FnDecl) bool {
	if fn == nil || g.Rules == nil {
		return false
	}
	fr := g.Rules.Fns[fn]
	if fr == nil {
		return false
	}
	for _, p := range fn.Params {
		if p.Mode != ModeMut || p.Ghost || !fr.Vars[p.Name].Written {
			continue
		}
		if g.RuledStruct(g.ValTy(p.Type)) == nil {
			continue
		}
		chk := g.meaning.RuleLink[ruleKey{Node: fn, Name: p.Name}]
		if chk == nil || !chk.IsProven() {
			return true
		}
	}
	return false
}

func (g *cgen) mutParamHasRuntimeRule(fn *FnDecl, name string) bool {
	if fn == nil || g.Rules == nil {
		return false
	}
	for _, p := range fn.Params {
		if p.Name == name && p.Mode == ModeMut && !p.Ghost {
			return g.RuledStruct(g.ValTy(p.Type)) != nil
		}
	}
	return false
}

func (g *cgen) fnRetHasIface(fn *FnDecl) bool {
	if fn == nil {
		return false
	}
	if fn.RetType.Name != "" && strings.HasPrefix(g.ValTy(fn.RetType), "iface:") {
		return true
	}
	for _, rt := range fn.RetTypes {
		if strings.HasPrefix(g.ValTy(rt), "iface:") {
			return true
		}
	}
	return false
}

// stmtNeedsTraceLine returns true if aion_trace_set_line(line) must be emitted before st
// so that any trap/panic inside st reports the exact source line.
func (g *cgen) stmtNeedsTraceLine(st Stmt) bool {
	if g.isErasedGhostStmt(st) {
		return false
	}
	if g.cfg.DebugInfo || g.sandbox != nil {
		return true
	}
	switch s := st.(type) {
	case *BreakStmt, *ContinueStmt, *GhostBlockStmt:
		return false
	case *VarDeclStmt:
		if s.Ghost {
			return false
		}
		if s.Type != nil && strings.HasPrefix(g.ValTy(*s.Type), "iface:") {
			return true
		}
		return s.Init != nil && g.exprCanTrapOrCall(s.Init)
	case *AssignStmt:
		if g.isGhostVar(s.Name) {
			return false
		}
		if bt, ok := g.lookupOpt(s.Name); ok {
			if strings.HasPrefix(bt, "iface:") {
				return true
			}
		} else if g.fn != nil {
			for _, p := range g.fn.Params {
				if p.Name == s.Name && strings.HasPrefix(g.ValTy(p.Type), "iface:") {
					return true
				}
			}
		}
		return g.exprCanTrapOrCall(s.Value)
	case *FieldAssignStmt:
		if g.isGhostVar(s.Base) {
			return false
		}
		if g.fnRules != nil {
			for _, rn := range g.fnRules.After[s] {
				if rv := g.find(rn); rv != nil && strings.HasPrefix(rv.ty, "ref:") {
					return true
				}
			}
		}
		if g.mutParamHasRuntimeRule(g.fn, s.Base) {
			return true
		}
		if v := g.find(s.Base); v == nil || v.okVar != "" {
			return true
		}
		bt, ok := g.lookupOpt(s.Base)
		if !ok || (!strings.HasPrefix(bt, "struct:") && !strings.HasPrefix(bt, "structptr:")) {
			return true
		}
		sn := strings.TrimPrefix(strings.TrimPrefix(bt, "structptr:"), "struct:")
		if strings.HasPrefix(g.FieldValTy(sn, s.Field), "iface:") {
			return true
		}
		return g.exprCanTrapOrCall(s.Value)
	case *IndexAssignStmt:
		if len(s.Rest) > 0 {
			return true
		}
		if v := g.find(s.Base); v == nil || v.okVar != "" {
			return true
		}
		bt, ok := g.lookupOpt(s.Base)
		if !ok || !strings.HasPrefix(bt, "slice:") {
			return true
		}
		im := g.meaning.Indexes[s]
		if im == nil || im.Check == nil || !im.Check.IsProven() {
			return true
		}
		// Only omit trace line when CoW copy is elided (guaranteed no heap allocation/OOM trap).
		if g.cfg.NoProofOpt || !g.cowKnownUnique[s.Base] {
			return true
		}
		// Conservatively keep trace line if element type is a struct with runtime invariants or interface.
		et := g.SliceElemValTy(bt)
		if strings.HasPrefix(et, "iface:") {
			return true
		}
		if strings.HasPrefix(et, "struct:") {
			sn := strings.TrimPrefix(et, "struct:")
			if sd := g.Structs[sn]; sd == nil || (g.Rules != nil && len(g.Rules.PartsOf(sd).Run) > 0) {
				return true
			}
		}
		return g.exprCanTrapOrCall(s.Index) || g.exprCanTrapOrCall(s.Value)
	case *IfStmt:
		return g.exprCanTrapOrCall(s.Cond)
	case *WhileStmt:
		if g.exprCanTrapOrCall(s.Cond) {
			return true
		}
		for idx := range s.Invariants {
			pair, ok := g.meaning.InvLink[invKey{Stmt: s, Idx: idx}]
			if !ok {
				continue
			}
			if !pair[0].IsProven() || !pair[1].IsProven() {
				return true
			}
		}
		return false
	case *ReturnStmt:
		if g.fnHasRuntimeEnsures(g.fn) || g.fnHasRuntimeExitRules(g.fn) || g.fnRetHasIface(g.fn) {
			return true
		}
		if s.Value != nil && g.exprCanTrapOrCall(s.Value) {
			return true
		}
		for _, v := range s.Values {
			if g.exprCanTrapOrCall(v) {
				return true
			}
		}
		return false
	case *ExprStmt:
		return g.exprCanTrapOrCall(s.Expr)
	default:
		return true
	}
}

func (g *cgen) stmtsNeedTrace(stmts []Stmt) bool {
	for _, st := range stmts {
		if g.stmtNeedsTraceLine(st) {
			return true
		}
		switch s := st.(type) {
		case *IfStmt:
			if g.stmtsNeedTrace(s.Then) || g.stmtsNeedTrace(s.Else) {
				return true
			}
		case *WhileStmt:
			if g.stmtsNeedTrace(s.Body) {
				return true
			}
		}
	}
	return false
}

// fnNeedsTrace returns false only for pure, non-trapping, non-calling leaf functions
// (e.g., lcg_next) that can never invoke aion_fail or push a child frame.
func (g *cgen) fnNeedsTrace(fn *FnDecl) bool {
	if g.cfg.DebugInfo || g.sandbox != nil || fn == nil {
		return true
	}
	fm := g.meaning.Fns[fn]
	if g.fnHasRuntimeRequires(fn) || g.fnHasRuntimeEnsures(fn) || g.fnHasRuntimeExitRules(fn) || g.fnRetHasIface(fn) || (fm != nil && fm.CallDepthCheck != nil) {
		return true
	}
	return g.stmtsNeedTrace(fn.Body)
}

// takeOwnedTemp transfers ownership of a freshly hoisted statement temporary
// directly to a destination variable/return slot, eliminating a redundant rcInc+rcDec pair.
func (g *cgen) takeOwnedTemp(name, ty string) bool {
	for i := len(g.stmtTemps) - 1; i >= 0; i-- {
		if g.stmtTemps[i].name == name && g.stmtTemps[i].ty == ty {
			g.stmtTemps = append(g.stmtTemps[:i], g.stmtTemps[i+1:]...)
			return true
		}
	}
	return false
}

// stealInnerOwnedLocal transfers ownership of a compiler-generated single-use local
// declared in the innermost scope directly to a destination binding/variable, removing it
// from the innermost scope's ownedRC list so no rcInc+rcDec pair is emitted.
func (g *cgen) stealInnerOwnedLocal(cName, ty string) bool {
	if len(g.scopes) == 0 {
		return false
	}
	sc := g.scopes[len(g.scopes)-1]
	for i := len(sc.ownedRC) - 1; i >= 0; i-- {
		if sc.ownedRC[i].name == cName && sc.ownedRC[i].ty == ty {
			sc.ownedRC = append(sc.ownedRC[:i], sc.ownedRC[i+1:]...)
			return true
		}
	}
	return false
}

// dropOneUse releases a VarDeclStmt.OneUse variable right after the assignment that stored it,
// so that a later write into the value need not copy it.
func (g *cgen) dropOneUse(e Expr, indent string) {
	id, ok := e.(*IdentExpr)
	if !ok {
		return
	}
	v := g.find(id.Name)
	if v == nil || !v.oneUse {
		return
	}
	sc := g.scopes[len(g.scopes)-1]
	for i, rc := range sc.ownedRC {
		if rc.name == v.c {
			sc.ownedRC = append(sc.ownedRC[:i:i], sc.ownedRC[i+1:]...)
			fmt.Fprintf(g.buf, "%s%s;\n", indent, g.rcDec(rc.name, rc.ty))
			return
		}
	}
}

func storedValue(st Stmt) Expr {
	switch s := st.(type) {
	case *AssignStmt:
		return s.Value
	case *FieldAssignStmt:
		return s.Value
	case *IndexAssignStmt:
		return s.Value
	}
	return nil
}

// canMoveReturnLocal returns the C variable name of a plain owned local variable in an open
// scope whose ownership can be transferred directly to the return value `_ret` (skipping
// rcInc("_ret") and skipping rcDec(v.c) on this return path only).
// Disabled when the function has any `defer` (a defer could read or mutate the local).
func (g *cgen) canMoveReturnLocal(e Expr, wantTy string) (string, bool) {
	if len(g.defers) > 0 || !g.isManagedRC(wantTy) {
		return "", false
	}
	id, ok := e.(*IdentExpr)
	if !ok {
		return "", false
	}
	v := g.find(id.Name)
	if v == nil || v.ghost || v.byRef || v.ptr || v.okVar != "" || v.ty != wantTy {
		return "", false
	}
	if g.paramVars[id.Name] == v {
		return "", false
	}
	// Never bypass deferred struct-invariant checks when returning a mutated ruled struct.
	if own, deep := g.wholeUse(e, v.ty); own || deep {
		return "", false
	}
	for i := len(g.scopes) - 1; i >= 0; i-- {
		for _, rc := range g.scopes[i].ownedRC {
			if rc.name == v.c && rc.ty == wantTy {
				return v.c, true
			}
		}
	}
	return "", false
}

// isStableLocalRCArg returns true if expr is a plain local identifier of a value-semantic
// RC type (str/slice/map, or a non-shared struct/enum containing no Ref/Func/Iface/Chan/Mutex)
// whose binding cannot be mutated by a read-only callee.
func (g *cgen) isStableLocalRCArg(e Expr, pt string) bool {
	id, ok := e.(*IdentExpr)
	if !ok {
		return false
	}
	if v := g.find(id.Name); v == nil || v.byRef || v.ptr {
		return false
	}
	if pt == "str" || strings.HasPrefix(pt, "slice:") || strings.HasPrefix(pt, "map:") {
		return true
	}
	if (strings.HasPrefix(pt, "struct:") || strings.HasPrefix(pt, "enum:")) && !g.tyIsShared(pt, nil) {
		return true
	}
	return false
}
