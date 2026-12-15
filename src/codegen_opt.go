package main

import "strings"

// Codegen performance analysis helpers (Milestone 6.2):
//   - Leaf non-calling functions omit redundant recursion-depth guard (aion_call_guard_enter/exit).
//   - Provably non-trapping, non-calling statements omit aion_trace_set_line(line) TLS stores,
//     removing global side effects inside hot loops so Clang/LLVM can auto-vectorize (NEON/AVX2)
//     while preserving 100% identical file:line stack traces on every trap or panic.

func isPurePrimitiveCall(callee string, nargs int) bool {
	switch callee {
	case "wrap_add", "wrap_sub", "wrap_mul":
		return nargs == 2
	case "len", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
		return nargs == 1
	}
	return false
}

// fnMayCallOrRecurse conservatively returns true if fn can invoke any user function,
// closure, interface method, or defer. False guarantees fn is a leaf that cannot cause
// unbounded recursion, so aion_call_guard_enter/exit can be safely omitted.
func (g *cgen) fnMayCallOrRecurse(fn *FnDecl) bool {
	if fn == nil || len(g.defers) > 0 {
		return true
	}
	found := false
	for _, ct := range fn.Contracts {
		if !isSpecOnlyExpr(ct.Expr) && !g.exprUsesGhost(ct.Expr) {
			walkCalls([]Stmt{&ExprStmt{Expr: ct.Expr}}, func(c *CallExpr) {
				if !isPurePrimitiveCall(c.Callee, len(c.Args)) {
					found = true
				}
			})
			if found {
				return true
			}
		}
	}
	walkRuntimeCalls(fn.Body, g.funcs, func(c *CallExpr) {
		if c.Callee == "proof_assert" || c.Callee == "unfold" || c.Callee == "fold" {
			return
		}
		if callee, ok := g.funcs[c.Callee]; ok && callee.Ghost {
			return
		}
		if !isPurePrimitiveCall(c.Callee, len(c.Args)) {
			found = true
		}
	})
	return found
}

func (g *cgen) lookupOpt(name string) (string, bool) {
	for i := len(g.scopes) - 1; i >= 0; i-- {
		if ty, ok := g.scopes[i].vars[name]; ok {
			return ty, true
		}
	}
	return "", false
}

// exprCanTrapOrCall conservatively returns true if evaluating e may trap via aion_fail*
// or invoke any user/runtime function that could trap.
func (g *cgen) exprCanTrapOrCall(e Expr) bool {
	if e == nil {
		return false
	}
	switch ex := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *NilLitExpr, *StrLitExpr, *IdentExpr:
		return false
	case *UnaryExpr:
		if g.exprCanTrapOrCall(ex.X) {
			return true
		}
		if ex.Op == "!" || ex.Op == "~" {
			return false
		}
		if ex.Op == "-" {
			return g.elisions == nil || g.elisions.SafeUnaryNeg[ex].state != elisionProven
		}
		return true
	case *BinaryExpr:
		if g.exprCanTrapOrCall(ex.Left) || g.exprCanTrapOrCall(ex.Right) {
			return true
		}
		switch ex.Op {
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||", "&", "|", "^":
			return false
		case "+", "-", "*":
			return g.elisions == nil || g.elisions.SafeArith[ex].state != elisionProven
		case "/", "%":
			return g.elisions == nil || g.elisions.SafeDivMod[ex].state != elisionProven
		case "<<", ">>":
			if k, ok := nonNegBitMask(ex.Right); ok && k < 64 {
				return false
			}
			return true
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
		if g.elisions == nil || g.elisions.SafeBounds[ex] != elisionProven {
			return true
		}
		if ex.BaseExpr == nil && ex.Base != "" {
			if ty, ok := g.lookupOpt(ex.Base); ok && (strings.HasPrefix(ty, "slice:") || ty == "str") {
				return false
			}
		}
		return true
	case *FieldExpr:
		if g.exprCanTrapOrCall(ex.X) {
			return true
		}
		if id, ok := ex.X.(*IdentExpr); ok {
			if ty, found := g.lookupOpt(id.Name); found && (strings.HasPrefix(ty, "struct:") || strings.HasPrefix(ty, "structptr:")) {
				return false
			}
		}
		// Value-struct field read on a proven-safe slice index (e.g. `receipts[k].fee`) cannot trap.
		if ix, ok := ex.X.(*IndexExpr); ok && ix.BaseExpr == nil && ix.Base != "" {
			if ty, found := g.lookupOpt(ix.Base); found && strings.HasPrefix(ty, "slice:struct:") {
				return false
			}
		}
		return true
	case *CallExpr:
		if !isPurePrimitiveCall(ex.Callee, len(ex.Args)) {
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

func (g *cgen) fnHasRuntimeRequires(fn *FnDecl) bool {
	if fn == nil {
		return false
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" && !isSpecOnlyExpr(ct.Expr) && !g.exprUsesGhost(ct.Expr) {
			return true
		}
	}
	return false
}

func (g *cgen) fnHasRuntimeEnsures(fn *FnDecl) bool {
	if fn == nil || g.elisions.isPostcondProven(fn) {
		return false
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "ensures" && !isSpecOnlyExpr(ct.Expr) && !g.exprUsesGhost(ct.Expr) {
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
	if debugInfoFlag || activeSandboxPolicy != nil {
		return true
	}
	switch s := st.(type) {
	case *BreakStmt, *ContinueStmt, *GhostBlockStmt:
		return false
	case *VarDeclStmt:
		if s.Ghost {
			return false
		}
		return s.Init != nil && g.exprCanTrapOrCall(s.Init)
	case *AssignStmt:
		if g.ghostVars[s.Name] {
			return false
		}
		return g.exprCanTrapOrCall(s.Value)
	case *IfStmt:
		return g.exprCanTrapOrCall(s.Cond)
	case *WhileStmt:
		if g.exprCanTrapOrCall(s.Cond) {
			return true
		}
		for idx, inv := range s.Invariants {
			if isSpecOnlyExpr(inv.Expr) || g.exprUsesGhost(inv.Expr) {
				continue
			}
			if !g.elisions.isInvariantProven(s, idx) {
				return true
			}
		}
		return false
	case *ReturnStmt:
		if g.fnHasRuntimeEnsures(g.fn) {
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
	if debugInfoFlag || activeSandboxPolicy != nil || fn == nil {
		return true
	}
	if g.fnHasRuntimeRequires(fn) || g.fnHasRuntimeEnsures(fn) || g.fnMayCallOrRecurse(fn) {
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

// isStableLocalRCArg returns true if expr is a plain local identifier of a value-semantic
// RC type (slice/str/map) whose binding cannot be mutated by a read-only callee.
func (g *cgen) isStableLocalRCArg(e Expr, pt string) bool {
	id, ok := e.(*IdentExpr)
	if !ok {
		return false
	}
	if g.byRefVars[id.Name] || g.projPtrVars[id.Name] || g.mutHandleParams[id.Name] {
		return false
	}
	if _, found := g.lookupOpt(id.Name); !found {
		return false
	}
	return pt == "str" || strings.HasPrefix(pt, "slice:") || strings.HasPrefix(pt, "map:")
}
