package cgen

import (
	"sort"
	"strings"
)

// Phase 4a: Soundness-gated CoW elision & loop-invariant CoW hoisting (LICM).
//
// Strictly gated on `!noProofOptFlag` (so `--no-proof-opt` disables all CoW elisions for
// differential oracle testing).
//
// Two provably sound analyses:
//  1. `computeUniqueLocalSlices(fn)`: identifies local `[]T` variables initialized directly
//     by `make([]T, ...)` (`make_slice_*`) that are never shadowed, never reassigned, never
//     captured by any closure, never used in `defer` or `with`, and whose EVERY syntactic
//     use in `fn` is strictly in `{s[i], s[i]=v, len(s), cap(s), simd_load_*(s, i),
//     simd_store_*(mut s, i, v)}`. Because `make_slice_*` creates a fresh non-NULL,
//     non-mmap (`cap >= 0`) slice with `rc == 1`, and no alias can ever be created,
//     `rc == 1` holds for the entire lifetime of `s`, so `Slice_cow(&s)` is a no-op.
//
//  2. `loopCowHoistTargets(w)`: for a `*WhileStmt` `w` in a single-threaded unit
//     (`!g.usesConcurrency`) with no unelided runtime loop invariants, identifies slice
//     variables `s` (including `mut []T` parameters) that:
//       - are not already in `g.cowKnownUnique`,
//       - are never shadowed, never captured by any closure in `fn`, and not `ByRef`,
//       - have an unconditional top-level write (`s[i] = v` or `simd_store_*(mut s, i, v)`)
//         in `w.Body` preceded only by pure/proven non-trapping statements (guaranteeing
//         iteration 0 always executes CoW whenever `w.Cond` is true),
//       - contain NO non-builtin / indirect / interface / extern calls anywhere in `w`,
//       - use `s` inside `w` strictly within the non-aliasing whitelist.
//     Codegen rewrites `while (cond) { body }` into:
//       if (cond) { (void)Slice_cow(addr); do { body_nocow } while (cond); }
//     Guarantees 0 extra copies on 0-iteration loops and exact observational equivalence
//     even when `s` aliases another parameter at function entry (e.g. `f(mut x, x)`).

func isFreshMakeSliceExpr(e Expr) bool {
	ce, ok := e.(*CallExpr)
	if !ok {
		return false
	}
	if strings.HasPrefix(ce.Callee, "make_slice_") {
		return true
	}
	if ce.Callee == "make" && ce.MakeType != nil && ce.MakeType.Name == "Slice" {
		return true
	}
	return false
}

// isNonAliasingSliceUse checks whether every occurrence of `target` inside `stmts` (and optional
// `extraExprs`) is strictly within the non-aliasing whitelist:
//   - IndexExpr with Base == target (or BaseExpr == IdentExpr{target})
//   - IndexAssignStmt with Base == target
//   - CallExpr{"len" | "cap", [IdentExpr{target}]}
//   - CallExpr{simd_load_* | simd_store_*, [IdentExpr{target}, ...]}
//
// Returns false if `target` appears in ANY other position (alias, copy, reassignment, call arg,
// subslice, closure capture, `with`, `defer`, shadowing decl, return, struct lit, etc.).
func isNonAliasingSliceUse(target string, stmts []Stmt, extraExprs ...Expr) bool {
	ok := true

	var walkExpr func(e Expr)
	var walkStmts func(ss []Stmt)

	walkExpr = func(e Expr) {
		if !ok || e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if ex.Name == target {
				ok = false
			}
		case *IndexExpr:
			if ex.Base == target {
				// Allowed read `target[idx]`; still inspect indices.
				walkExpr(ex.Index)
				for _, r := range ex.Rest {
					walkExpr(r)
				}
				return
			}
			if id, isID := ex.BaseExpr.(*IdentExpr); isID && id.Name == target {
				walkExpr(ex.Index)
				for _, r := range ex.Rest {
					walkExpr(r)
				}
				return
			}
			walkExpr(ex.BaseExpr)
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *CallExpr:
			if (ex.Callee == "len" || ex.Callee == "cap") && len(ex.Args) == 1 {
				if id, isID := ex.Args[0].Expr.(*IdentExpr); isID && id.Name == target {
					return
				}
			}
			if _, isMem := simdLoadStoreWidth(ex.Callee); isMem && len(ex.Args) >= 2 {
				if id, isID := ex.Args[0].Expr.(*IdentExpr); isID && id.Name == target {
					for _, a := range ex.Args[1:] {
						walkExpr(a.Expr)
					}
					return
				}
			}
			if ex.Callee == target {
				ok = false
				return
			}
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *TryExpr:
			walkExpr(ex.X)
		case *CoalesceExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *FieldExpr:
			walkExpr(ex.X)
		case *SliceExpr:
			if ex.Base == target {
				ok = false
				return
			}
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, f := range ex.Fields {
				walkExpr(f.Value)
			}
		case *FnLitExpr:
			for _, capInfo := range ex.Captures {
				if capInfo.Name == target {
					ok = false
					return
				}
			}
			walkStmts(ex.Body)
		case *QuantExpr:
			walkExpr(ex.Collection)
			walkExpr(ex.Where)
			walkExpr(ex.Body)
		case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *StrLitExpr, *NilLitExpr:
			// safe literals
		default:
			ok = false
		}
	}

	walkStmts = func(ss []Stmt) {
		for _, st := range ss {
			if !ok {
				return
			}
			switch s := st.(type) {
			case *GhostBlockStmt, *ConstDeclStmt:
				// Erased at runtime / const decl; ignore.
			case *VarDeclStmt:
				if s.Ghost {
					continue
				}
				if s.Name == target {
					ok = false
					return
				}
				walkExpr(s.Init)
			case *MultiVarDeclStmt:
				for _, nm := range s.Names {
					if nm == target {
						ok = false
						return
					}
				}
				walkExpr(s.Init)
			case *AssignStmt:
				if s.Name == target {
					ok = false
					return
				}
				walkExpr(s.Value)
			case *MultiAssignStmt:
				for _, nm := range s.Names {
					if nm == target {
						ok = false
						return
					}
				}
				walkExpr(s.Init)
			case *IndexAssignStmt:
				// Allowed write `target[idx] = val` (still inspect idx and val!).
				walkExpr(s.Index)
				for _, r := range s.Rest {
					walkExpr(r)
				}
				walkExpr(s.Value)
			case *FieldAssignStmt:
				if s.Base == target {
					ok = false
					return
				}
				walkExpr(s.Value)
			case *ExprStmt:
				walkExpr(s.Expr)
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
				for _, inv := range s.Invariants {
					walkExpr(inv.Expr)
				}
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *WithStmt:
				if s.Name == target {
					ok = false
					return
				}
				walkExpr(s.Target)
				walkStmts(s.Body)
			case *DeferStmt:
				// Conservative: if `target` appears anywhere in a defer, disqualify.
				walkStmts([]Stmt{s.Stmt})
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						walkExpr(v)
					}
					walkStmts(sc.Body)
				}
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					if arm.Binding == target {
						ok = false
						return
					}
					walkStmts(arm.Body)
				}
			case *BreakStmt, *ContinueStmt:
				// safe control flow
			default:
				ok = false
			}
		}
	}

	for _, ex := range extraExprs {
		walkExpr(ex)
	}
	walkStmts(stmts)
	return ok
}

// fnVarMeta collects per-function parameter names, local declaration counts, closure-captured
// names, and top/block-level VarDeclStmts.
func fnVarMeta(fn *FnDecl) (paramNames map[string]bool, declCounts map[string]int, captured map[string]bool, varDecls map[string]*VarDeclStmt) {
	paramNames = map[string]bool{}
	declCounts = map[string]int{}
	captured = map[string]bool{}
	varDecls = map[string]*VarDeclStmt{}
	for _, p := range fn.Params {
		paramNames[p.Name] = true
	}
	if fn.Recv != nil {
		paramNames[fn.Recv.Name] = true
	}

	var scanExpr func(e Expr, inClosure bool)
	var scanStmts func(ss []Stmt, inClosure bool)

	scanExpr = func(e Expr, inClosure bool) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if inClosure {
				captured[ex.Name] = true
			}
		case *FnLitExpr:
			for _, c := range ex.Captures {
				captured[c.Name] = true
			}
			scanStmts(ex.Body, true)
		case *CallExpr:
			if inClosure {
				captured[ex.Callee] = true
			}
			for _, a := range ex.Args {
				scanExpr(a.Expr, inClosure)
			}
		case *BinaryExpr:
			scanExpr(ex.Left, inClosure)
			scanExpr(ex.Right, inClosure)
		case *UnaryExpr:
			scanExpr(ex.X, inClosure)
		case *TryExpr:
			scanExpr(ex.X, inClosure)
		case *CoalesceExpr:
			scanExpr(ex.Left, inClosure)
			scanExpr(ex.Right, inClosure)
		case *IndexExpr:
			if inClosure && ex.Base != "" {
				captured[ex.Base] = true
			}
			scanExpr(ex.BaseExpr, inClosure)
			scanExpr(ex.Index, inClosure)
			for _, r := range ex.Rest {
				scanExpr(r, inClosure)
			}
		case *FieldExpr:
			scanExpr(ex.X, inClosure)
		case *SliceExpr:
			if inClosure && ex.Base != "" {
				captured[ex.Base] = true
			}
			scanExpr(ex.Lo, inClosure)
			scanExpr(ex.Hi, inClosure)
		case *StructLitExpr:
			for _, f := range ex.Fields {
				scanExpr(f.Value, inClosure)
			}
		}
	}

	scanStmts = func(ss []Stmt, inClosure bool) {
		for _, st := range ss {
			switch s := st.(type) {
			case *GhostBlockStmt, *ConstDeclStmt:
				continue
			case *VarDeclStmt:
				if s.Ghost {
					continue
				}
				declCounts[s.Name]++
				if !inClosure {
					varDecls[s.Name] = s
				}
				scanExpr(s.Init, inClosure)
			case *MultiVarDeclStmt:
				for _, nm := range s.Names {
					declCounts[nm]++
				}
				scanExpr(s.Init, inClosure)
			case *AssignStmt:
				if inClosure {
					captured[s.Name] = true
				}
				scanExpr(s.Value, inClosure)
			case *MultiAssignStmt:
				if inClosure {
					for _, nm := range s.Names {
						captured[nm] = true
					}
				}
				scanExpr(s.Init, inClosure)
			case *IndexAssignStmt:
				if inClosure {
					captured[s.Base] = true
				}
				scanExpr(s.Index, inClosure)
				for _, r := range s.Rest {
					walkExpr := scanExpr
					walkExpr(r, inClosure)
				}
				scanExpr(s.Value, inClosure)
			case *FieldAssignStmt:
				if inClosure {
					captured[s.Base] = true
				}
				scanExpr(s.Value, inClosure)
			case *ExprStmt:
				scanExpr(s.Expr, inClosure)
			case *ReturnStmt:
				scanExpr(s.Value, inClosure)
				for _, v := range s.Values {
					scanExpr(v, inClosure)
				}
			case *IfStmt:
				scanExpr(s.Cond, inClosure)
				scanStmts(s.Then, inClosure)
				scanStmts(s.Else, inClosure)
			case *WhileStmt:
				scanExpr(s.Cond, inClosure)
				scanStmts(s.Body, inClosure)
			case *RegionStmt:
				scanStmts(s.Body, inClosure)
			case *WithStmt:
				declCounts[s.Name]++
				scanExpr(s.Target, inClosure)
				scanStmts(s.Body, inClosure)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt}, inClosure)
			case *SwitchStmt:
				scanExpr(s.Expr, inClosure)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						scanExpr(v, inClosure)
					}
					scanStmts(sc.Body, inClosure)
				}
			case *MatchStmt:
				scanExpr(s.Expr, inClosure)
				for _, arm := range s.Arms {
					if arm.Binding != "" {
						declCounts[arm.Binding]++
					}
					scanStmts(arm.Body, inClosure)
				}
			}
		}
	}

	scanStmts(fn.Body, false)
	return
}

// computeUniqueLocalSlices returns the set of local slice variable names in `fn` whose
// backing slice is provably unique (`rc == 1`, non-NULL, non-mmap) at every write in `fn`.
func computeUniqueLocalSlices(fn *FnDecl, noProofOpt bool) map[string]bool {
	out := map[string]bool{}
	if noProofOpt || fn == nil {
		return out
	}
	paramNames, declCounts, captured, varDecls := fnVarMeta(fn)
	for name, decl := range varDecls {
		if paramNames[name] || declCounts[name] != 1 || captured[name] {
			continue
		}
		if !isFreshMakeSliceExpr(decl.Init) {
			continue
		}
		if isNonAliasingSliceUseOutsideDecl(name, decl, fn.Body, fn.Contracts) {
			out[name] = true
		}
	}
	return out
}

func isNonAliasingSliceUseOutsideDecl(target string, decl *VarDeclStmt, body []Stmt, contracts []Contract) bool {
	var contractExprs []Expr
	for _, c := range contracts {
		if c.Expr != nil {
			contractExprs = append(contractExprs, c.Expr)
		}
	}
	var cloneStmts func(ss []Stmt) []Stmt
	cloneStmts = func(ss []Stmt) []Stmt {
		res := make([]Stmt, 0, len(ss))
		for _, st := range ss {
			if st == decl {
				res = append(res, &ExprStmt{Expr: decl.Init})
				continue
			}
			switch s := st.(type) {
			case *IfStmt:
				cp := *s
				cp.Then = cloneStmts(s.Then)
				cp.Else = cloneStmts(s.Else)
				res = append(res, &cp)
			case *WhileStmt:
				cp := *s
				cp.Body = cloneStmts(s.Body)
				res = append(res, &cp)
			case *RegionStmt:
				cp := *s
				cp.Body = cloneStmts(s.Body)
				res = append(res, &cp)
			case *WithStmt:
				cp := *s
				cp.Body = cloneStmts(s.Body)
				res = append(res, &cp)
			case *SwitchStmt:
				cp := *s
				cp.Cases = make([]SwitchCase, len(s.Cases))
				for i, sc := range s.Cases {
					cp.Cases[i] = sc
					cp.Cases[i].Body = cloneStmts(sc.Body)
				}
				res = append(res, &cp)
			case *MatchStmt:
				cp := *s
				cp.Arms = make([]MatchArm, len(s.Arms))
				for i, arm := range s.Arms {
					cp.Arms[i] = arm
					cp.Arms[i].Body = cloneStmts(arm.Body)
				}
				res = append(res, &cp)
			default:
				res = append(res, st)
			}
		}
		return res
	}
	return isNonAliasingSliceUse(target, cloneStmts(body), contractExprs...)
}

// unitUsesConcurrency reports whether any function in `f` references concurrency primitives
// (Spawn, Chan, Mutex, thread builtins) that could allow concurrent RC increments.
func unitUsesConcurrency(f *File) bool {
	if f == nil {
		return true
	}
	for _, fn := range f.Funcs {
		for _, p := range fn.Params {
			if p.Type.Name == "Spawn" || p.Type.Name == "Chan" || p.Type.Name == "Mutex" {
				return true
			}
		}
		found := false
		walkCalls(fn.Body, func(ce *CallExpr) {
			if ce.Callee == "spawn" || strings.HasPrefix(ce.Callee, "chan_") ||
				strings.HasPrefix(ce.Callee, "mutex_") || strings.HasPrefix(ce.Callee, "thread_") ||
				strings.HasPrefix(ce.Callee, "aion_thread_") ||
				strings.HasSuffix(ce.Callee, ".spawn") || strings.HasSuffix(ce.Callee, ".run") ||
				strings.HasSuffix(ce.Callee, ".join") {
				found = true
			}
		})
		if found {
			return true
		}
	}
	return false
}

// exprIsNonTrappingForLICM returns true iff `e` cannot trap and has no user/indirect calls,
// using the file's lowered Meaning check states.
func (g *cgen) exprIsNonTrappingForLICM(e Expr) bool {
	if e == nil {
		return true
	}
	switch ex := e.(type) {
	case *IdentExpr, *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *StrLitExpr, *NilLitExpr:
		return true
	case *UnaryExpr:
		if am := g.meaning.Arith[ex]; am != nil && am.Mode == ArithChecked && !am.AllChecksProven() {
			return false
		}
		return g.exprIsNonTrappingForLICM(ex.X)
	case *BinaryExpr:
		am := g.meaning.Arith[ex]
		if am == nil {
			// String concatenation (`+` on `str`) has no Arith meaning entry and allocates on the heap;
			// disallow any arithmetic operator lacking lowered Arith metadata so peak memory cannot shift.
			switch ex.Op {
			case "+", "-", "*", "/", "%":
				return false
			}
		} else if am.Mode == ArithChecked && !am.AllChecksProven() {
			return false
		}
		return g.exprIsNonTrappingForLICM(ex.Left) && g.exprIsNonTrappingForLICM(ex.Right)
	case *IndexExpr:
		im := g.meaning.Indexes[ex]
		if im == nil || im.Check == nil || !im.Check.IsProven() {
			return false
		}
		if !g.exprIsNonTrappingForLICM(ex.BaseExpr) || !g.exprIsNonTrappingForLICM(ex.Index) {
			return false
		}
		for _, r := range ex.Rest {
			if !g.exprIsNonTrappingForLICM(r) {
				return false
			}
		}
		return true
	case *CallExpr:
		for _, a := range ex.Args {
			if !g.exprIsNonTrappingForLICM(a.Expr) {
				return false
			}
		}
		switch ex.Callee {
		case "len", "cap", "wrap_add", "wrap_sub", "wrap_mul", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
			return true
		}
		if _, isMem := simdLoadStoreWidth(ex.Callee); isMem && !isSimdStoreBuiltin(ex.Callee) {
			im := g.meaning.Indexes[ex]
			return im != nil && im.Check != nil && im.Check.IsProven()
		}
		if isSimdBuiltin(ex.Callee) && !isSimdStoreBuiltin(ex.Callee) {
			return true
		}
		return false
	default:
		return false
	}
}

// exprIsNonRCLocalInit conservatively checks that an untyped `x := init` initializer
// produces a pure non-RC scalar/SIMD value (cannot allocate or alias an RC handle).
func (g *cgen) exprIsNonRCLocalInit(e Expr) bool {
	switch ex := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *UnaryExpr:
		return true
	case *BinaryExpr:
		// Reject string concatenation (`+` with no Arith entry), which yields an RC-managed `str`.
		if ex.Op == "+" && g.meaning.Arith[ex] == nil {
			return false
		}
		return true
	case *CallExpr:
		switch ex.Callee {
		case "len", "cap", "wrap_add", "wrap_sub", "wrap_mul", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
			return true
		}
		return isSimdBuiltin(ex.Callee)
	case *IdentExpr:
		if v := g.find(ex.Name); v != nil && !g.isManagedRC(v.ty) {
			return true
		}
		return false
	case *IndexExpr:
		if ex.Base != "" {
			if v := g.find(ex.Base); v != nil && strings.HasPrefix(v.ty, "slice:") && !g.isManagedRC(g.SliceElemValTy(v.ty)) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// loopHasOnlyBuiltinCalls returns true iff `w` contains ONLY pure scalar/SIMD/slice builtins
// and zero user function calls, closures, method calls, or extern calls.
func loopHasOnlyBuiltinCalls(w *WhileStmt) bool {
	ok := true
	walkCalls([]Stmt{w}, func(ce *CallExpr) {
		if !ok {
			return
		}
		switch ce.Callee {
		case "len", "cap", "wrap_add", "wrap_sub", "wrap_mul", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
			return
		}
		if isSimdBuiltin(ce.Callee) {
			return
		}
		ok = false
	})
	return ok
}

// loopCowHoistTargets returns the sorted slice variable names whose CoW can be soundly hoisted
// right before `w` (rewriting `while (cond)` to `if (cond) { (void)Slice_cow(addr); do { ... } while (cond); }`).
func (g *cgen) loopCowHoistTargets(w *WhileStmt) []string {
	if g.cfg.NoProofOpt || g.usesConcurrency || g.fn == nil || w == nil || len(g.defers) > 0 {
		return nil
	}
	// Require all loop invariants to be spec-only or proven so we don't duplicate/reorder invariant checks.
	for invIdx := range w.Invariants {
		k := invKey{Stmt: w, Idx: invIdx}
		if g.meaning.InvSpecOnly[k] {
			continue
		}
		pair, ok := g.meaning.InvLink[k]
		if !ok || pair[0] == nil || pair[1] == nil || !pair[0].IsProven() || !pair[1].IsProven() {
			return nil
		}
	}
	if !loopHasOnlyBuiltinCalls(w) {
		return nil
	}
	// Find slice variables that have an UNCONDITIONAL top-level write in `w.Body` preceded only
	// by pure, non-trapping, non-RC-dropping statements (guaranteeing iteration 0 always runs
	// CoW with identical trap and memory-allocation order as `--no-proof-opt`).
	candidates := map[string]bool{}
	for _, st := range w.Body {
		switch s := st.(type) {
		case *GhostBlockStmt:
			continue
		case *IndexAssignStmt:
			if !g.exprIsNonTrappingForLICM(s.Index) || !g.exprIsNonTrappingForLICM(s.Value) {
				goto donePrefix
			}
			// `Slice_cow` runs before `_set` bounds check on `s.Base`, so `s.Base` itself
			// is safe to record; however, if its bounds check is NOT proven or its element
			// type is RC-managed (replacing an element could drop another reference), we
			// must stop before hoisting any subsequent slice past it.
			candidates[s.Base] = true
			im := g.meaning.Indexes[s]
			if im == nil || im.Check == nil || !im.Check.IsProven() {
				goto donePrefix
			}
			if v := g.find(s.Base); v == nil || !strings.HasPrefix(v.ty, "slice:") || g.isManagedRC(g.SliceElemValTy(v.ty)) {
				goto donePrefix
			}
		case *ExprStmt:
			if ce, ok := s.Expr.(*CallExpr); ok && isSimdStoreBuiltin(ce.Callee) && len(ce.Args) == 3 {
				if id, isID := ce.Args[0].Expr.(*IdentExpr); isID && g.exprIsNonTrappingForLICM(ce.Args[1].Expr) && g.exprIsNonTrappingForLICM(ce.Args[2].Expr) {
					candidates[id.Name] = true
					im := g.meaning.Indexes[ce]
					if im == nil || im.Check == nil || !im.Check.IsProven() {
						goto donePrefix
					}
					continue
				}
			}
			if !g.exprIsNonTrappingForLICM(s.Expr) {
				goto donePrefix
			}
		case *VarDeclStmt:
			if s.Ghost {
				continue
			}
			if !g.exprIsNonTrappingForLICM(s.Init) {
				goto donePrefix
			}
			if s.Type != nil {
				switch s.Type.Name {
				case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool",
					"u8x16", "u8x32", "f32x4", "i32x4":
				default:
					goto donePrefix
				}
			} else if !g.exprIsNonRCLocalInit(s.Init) {
				goto donePrefix
			}
		case *AssignStmt:
			if !g.exprIsNonTrappingForLICM(s.Value) {
				goto donePrefix
			}
			// Assigning to an RC-managed variable could release another owner of a slice
			// before the write runs, changing whether CoW needs to allocate.
			if v := g.find(s.Name); v == nil || g.isManagedRC(v.ty) {
				goto donePrefix
			}
		default:
			goto donePrefix
		}
	}
donePrefix:
	if len(candidates) == 0 {
		return nil
	}

	_, declCounts, captured, _ := fnVarMeta(g.fn)
	var out []string
	for name := range candidates {
		if g.cowKnownUnique[name] || captured[name] || declCounts[name] > 1 || g.refCaptured[name] {
			continue
		}
		v := g.find(name)
		if v == nil || v.byRef || !strings.HasPrefix(v.ty, "slice:") {
			continue
		}
		if !isNonAliasingSliceUse(name, w.Body, w.Cond) {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
