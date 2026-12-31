package cgen

import "strings"

// Phase 4b: Soundness-gated pure read-only Ref[T] traversal fast path.
//
// Strictly gated on `!noProofOptFlag && !unitUsesConcurrency(f)` (disabled completely
// by `--no-proof-opt` for differential oracle testing).
//
// Computes the greatest fixed point `pureRefReaders` over all free, concrete, non-extern,
// non-address-taken functions in `f` that:
//   - have zero `mut` parameters,
//   - return only a non-RC scalar type (or void),
//   - never reassign any parameter,
//   - contain no FieldAssignStmt, IndexAssignStmt, WithStmt, DeferStmt, RegionStmt,
//     FnLitExpr, StructLitExpr, `new(...)`, or `make_*`,
//   - call only other functions in `pureRefReaders` or pure read-only scalar/SIMD builtins.
//
// Because a `pureRefReader` (and its entire dynamic call tree) can never mutate any Ref,
// acquire any mutable borrow, or drop any caller-owned Ref:
//  1. At direct call sites (when all argument expressions are pure/non-mutating):
//     - Borrowed non-reborrow `Ref[T]` arguments skip `aion_ref_T_inc`/`aion_ref_T_dec` when
//       rooted at a stable local/param variable (`v` or `v.f1.f2...`).
//     - `aion_ref_borrow_read` + `aion_ref_release_read` (2 heap header writes) are replaced
//       by a single read-only `aion_ref_check_readable` (0 heap writes, identical exclusivity
//       trap if `borrow_state < 0`).
//  2. Inside a `pureRefReader`, field reads on an immutable `Ref[T]` parameter `p` already
//     verified `borrow_state >= 0` at entry:
//     - If `rm.NilCheck.IsProven()`, emit direct `p->field` (0 `aion_ref_rd`).
//     - Otherwise emit `aion_ref_nonnull(p)->field` (null check only).

func isPureScalarRetName(name string) bool {
	switch name {
	case "", "void", "bool", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
		return true
	}
	return false
}

func isPureReadOnlyBuiltin(callee string) bool {
	switch callee {
	case "is_nil", "len", "cap", "wrap_add", "wrap_sub", "wrap_mul",
		"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64",
		"str_byte", "str_cmp", "f64_is_nan", "f64_is_inf", "f32_is_nan", "f32_is_inf":
		return true
	}
	return isSimdBuiltin(callee) && !isSimdStoreBuiltin(callee)
}

// collectAddressTakenFns returns all function names that appear as an IdentExpr anywhere in `f`.
func collectAddressTakenFns(f *File) map[string]bool {
	fnNames := map[string]bool{}
	for _, fn := range f.Funcs {
		if fn.Recv == nil {
			fnNames[fn.Name] = true
		}
	}
	taken := map[string]bool{}
	for _, fn := range f.Funcs {
		walkIdentRefs(fn.Body, func(name string) {
			if fnNames[name] {
				taken[name] = true
			}
		})
		for _, c := range fn.Contracts {
			if c.Expr != nil {
				walkIdentRefs([]Stmt{&ExprStmt{Expr: c.Expr}}, func(name string) {
					if fnNames[name] {
						taken[name] = true
					}
				})
			}
		}
	}
	return taken
}

func computePureRefReaders(f *File) map[string]bool {
	out := map[string]bool{}
	if f == nil || f.Cfg().NoProofOpt || unitUsesConcurrency(f) {
		return out
	}
	addrTaken := collectAddressTakenFns(f)
	candidates := map[string]*FnDecl{}
	fnCallees := map[string][]string{}

	for _, fn := range f.Funcs {
		if fn.Recv != nil || fn.Name == "main" || fn.ExternABI != "" || fn.Ghost || addrTaken[fn.Name] {
			continue
		}
		if len(fn.RetTypes) > 1 || !isPureScalarRetName(fn.RetType.Name) {
			continue
		}
		paramSet := map[string]bool{}
		hasMut := false
		for _, p := range fn.Params {
			if p.Mode == ModeMut {
				hasMut = true
				break
			}
			paramSet[p.Name] = true
		}
		if hasMut {
			continue
		}

		// Inspect body & contracts for any mutating/allocating/escaping construct.
		clean := true
		var callees []string
		var scanExpr func(e Expr)
		var scanStmts func(ss []Stmt)

		scanExpr = func(e Expr) {
			if !clean || e == nil {
				return
			}
			switch ex := e.(type) {
			case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *StrLitExpr, *NilLitExpr, *IdentExpr:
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
				for _, r := range ex.Rest {
					scanExpr(r)
				}
			case *CallExpr:
				if paramSet[ex.Callee] {
					clean = false
					return
				}
				for _, a := range ex.Args {
					if a.Mode == ModeMut {
						clean = false
						return
					}
					scanExpr(a.Expr)
				}
				if !isPureReadOnlyBuiltin(ex.Callee) {
					callees = append(callees, ex.Callee)
				}
			default:
				// StructLitExpr, FnLitExpr, SliceExpr, QuantExpr, etc. disqualify.
				clean = false
			}
		}

		scanStmts = func(ss []Stmt) {
			for _, st := range ss {
				if !clean {
					return
				}
				switch s := st.(type) {
				case *GhostBlockStmt, *ConstDeclStmt, *BreakStmt, *ContinueStmt:
				case *VarDeclStmt:
					if s.Ghost {
						continue
					}
					// Only allow non-RC scalar locals so no RC dec can run on scope exit.
					if s.Type != nil && !isPureScalarRetName(s.Type.Name) {
						clean = false
						return
					}
					if s.Type == nil {
						// Conservative: require scalar/pure literal or arithmetic/call init,
						// disallowing bare Ref/slice/str copying into locals.
						if _, isID := s.Init.(*IdentExpr); isID {
							clean = false
							return
						}
						if _, isFld := s.Init.(*FieldExpr); isFld {
							clean = false
							return
						}
						if _, isIdx := s.Init.(*IndexExpr); isIdx {
							clean = false
							return
						}
					}
					scanExpr(s.Init)
				case *AssignStmt:
					if paramSet[s.Name] {
						clean = false
						return
					}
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
					for _, inv := range s.Invariants {
						scanExpr(inv.Expr)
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
				default:
					// FieldAssignStmt, IndexAssignStmt, WithStmt, DeferStmt, RegionStmt,
					// MatchStmt, MultiVarDeclStmt, MultiAssignStmt disqualify.
					clean = false
				}
			}
		}

		for _, c := range fn.Contracts {
			scanExpr(c.Expr)
		}
		scanStmts(fn.Body)
		if clean {
			candidates[fn.Name] = fn
			fnCallees[fn.Name] = callees
		}
	}

	// Greatest fixed point: remove any candidate calling a function outside candidates.
	changed := true
	for changed {
		changed = false
		for name := range candidates {
			for _, callee := range fnCallees[name] {
				if candidates[callee] == nil {
					delete(candidates, name)
					changed = true
					break
				}
			}
		}
	}
	for name := range candidates {
		out[name] = true
	}
	return out
}

// exprHasNoRefMutation reports whether evaluating `e` cannot mutate any Ref or drop any
// caller-owned Ref (only pure reads, arithmetic, and calls to `pureRefReaders`/read-only builtins).
func (g *cgen) exprHasNoRefMutation(e Expr) bool {
	if e == nil {
		return true
	}
	switch ex := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *BoolLitExpr, *StrLitExpr, *NilLitExpr, *IdentExpr:
		return true
	case *UnaryExpr:
		return g.exprHasNoRefMutation(ex.X)
	case *BinaryExpr:
		return g.exprHasNoRefMutation(ex.Left) && g.exprHasNoRefMutation(ex.Right)
	case *FieldExpr:
		return g.exprHasNoRefMutation(ex.X)
	case *IndexExpr:
		if !g.exprHasNoRefMutation(ex.BaseExpr) || !g.exprHasNoRefMutation(ex.Index) {
			return false
		}
		for _, r := range ex.Rest {
			if !g.exprHasNoRefMutation(r) {
				return false
			}
		}
		return true
	case *CallExpr:
		if g.find(ex.Callee) != nil {
			return false
		}
		for _, a := range ex.Args {
			if a.Mode == ModeMut || !g.exprHasNoRefMutation(a.Expr) {
				return false
			}
		}
		return isPureReadOnlyBuiltin(ex.Callee) || g.pureRefReaders[ex.Callee]
	default:
		return false
	}
}

// isStableBorrowedRefExpr reports whether `e` is a direct identifier `v` or field-read chain
// `v.f1.f2...` rooted at a non-ByRef variable `v` in scope (so `v` keeps the Ref alive >= 1
// across a non-mutating call without needing a temporary inc/dec pair).
func (g *cgen) isStableBorrowedRefExpr(e Expr) bool {
	switch ex := e.(type) {
	case *IdentExpr:
		v := g.find(ex.Name)
		return v != nil && !v.byRef
	case *FieldExpr:
		return g.isStableBorrowedRefExpr(ex.X)
	default:
		return false
	}
}

// canElideBorrowCheckOnRefParam reports whether `ex.X` in a `FieldExpr` is an immutable Ref
// parameter of a `pureRefReader` function (already checked `borrow_state >= 0` at call entry).
func (g *cgen) canElideBorrowCheckOnRefParam(ex *FieldExpr) bool {
	if g.cfg.NoProofOpt || g.usesConcurrency || g.fn == nil || !g.pureRefReaders[g.fn.Name] {
		return false
	}
	id, ok := ex.X.(*IdentExpr)
	if !ok {
		return false
	}
	v := g.paramVars[id.Name]
	return v != nil && g.find(id.Name) == v && !v.byRef && strings.HasPrefix(v.ty, "ref:")
}
