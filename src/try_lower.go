package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// M83: Prelude Option[T] / Result[T, E] / Unit, position validation,
// left-to-right hoisting, and single-point AST lowering (`lowerTry`) for
// postfix `?` and lazy fallback `??`.
//
// Pipeline contract:
//   1. injectPrelude(f)          — injects Unit, Option[T], Result[T, E] if not locally shadowed,
//                                  and stamps std/result declarations with identity metadata.
//   2. monomorphizeFile(f)       — stamps concrete instances with OriginName/OriginPkg/OriginArgs.
//   3. validateTryPositions(f)   — rejects `?`/`??` in illegal positions (defer, contracts,
//                                  invariants, ghost, while cond, RHS of &&/||).
//   4. orderEffects(f)           — makes general left-to-right side-effect order explicit.
//   5. hoistTryAndCoalesce(f)    — hoists every nested `?`/`??` (and all preceding sub-expressions
//                                  to its left, preserving `mut` places) to statement roots.
//   6. checkFileRaw (pass #1)    — checks `?`/`??` operand/return types, exact E match, must-use
//                                  Result, and `@secret` non-interference; populates f.ExprTypes.
//   7. lowerTry(f)               — single lowering point rewriting `?`/`??` into standard
//                                  MatchStmt + ReturnStmt (+ VarDeclStmt), then asserts 0 remain.
//   8. checkFileRaw (pass #2)    — re-verifies the lowered AST; everything downstream (prover,
//                                  nopanic, ends, Viper, C11, IncStore) sees ONLY match + return.

const (
	preludeOriginPkg = "#prelude" // no source can name a package so
	stdResultPkg     = "std/result"
)

// isPreludeType: these names mean the built-in type wherever the package has no type of that name.
func isPreludeType(name string) bool {
	return name == "Unit" || name == "Option" || name == "Result" || name == "Weak"
}

// isBuiltinResult reports whether ed is a stamped instance of prelude or std/result Result[T, E].
func isBuiltinResult(ed *EnumDecl) bool {
	if ed == nil {
		return false
	}
	return (ed.OriginPkg == preludeOriginPkg || ed.OriginPkg == stdResultPkg) &&
		ed.OriginName == "Result" && len(ed.OriginArgs) == 2
}

// isBuiltinOption reports whether ed is a stamped instance of prelude or std/result Option[T].
func isBuiltinOption(ed *EnumDecl) bool {
	if ed == nil {
		return false
	}
	return (ed.OriginPkg == preludeOriginPkg || ed.OriginPkg == stdResultPkg) &&
		ed.OriginName == "Option" && len(ed.OriginArgs) == 1
}

// sameTypeRef reports exact structural type equality (no implicit widening or conversion).
func sameTypeRef(a, b TypeRef) bool {
	if a.Name != b.Name || (a.ResourceInv == nil) != (b.ResourceInv == nil) {
		return false
	}
	if a.Name == "Func" {
		if len(a.FnParams) != len(b.FnParams) || (a.FnRet == nil) != (b.FnRet == nil) {
			return false
		}
		for i := range a.FnParams {
			if !sameTypeRef(a.FnParams[i], b.FnParams[i]) {
				return false
			}
		}
		if a.FnRet != nil && !sameTypeRef(*a.FnRet, *b.FnRet) {
			return false
		}
		return true
	}
	if a.DType != b.DType || mangleTypeRef(a) != mangleTypeRef(b) {
		return false
	}
	if len(a.Inner) > 0 && len(b.Inner) > 0 {
		if len(a.Inner) != len(b.Inner) {
			return false
		}
		for i := range a.Inner {
			if !sameTypeRef(*a.Inner[i], *b.Inner[i]) {
				return false
			}
		}
	}
	return true
}

func isStdResultOptionDecl(ed *EnumDecl) bool {
	if ed == nil || len(ed.TypeParams) != 1 || len(ed.Variants) != 2 {
		return false
	}
	if plainTypeName(ed.Name) != "Option" {
		return false
	}
	v0, v1 := ed.Variants[0], ed.Variants[1]
	return v0.Name == "None" && !v0.HasType && v1.Name == "Some" && v1.HasType && v1.Type.Name == ed.TypeParams[0]
}

func isStdResultResultDecl(ed *EnumDecl) bool {
	if ed == nil || len(ed.TypeParams) != 2 || len(ed.Variants) != 2 {
		return false
	}
	if plainTypeName(ed.Name) != "Result" {
		return false
	}
	v0, v1 := ed.Variants[0], ed.Variants[1]
	return v0.Name == "Ok" && v0.HasType && v0.Type.Name == ed.TypeParams[0] &&
		v1.Name == "Err" && v1.HasType && v1.Type.Name == ed.TypeParams[1]
}

// markStdResult makes std/result's Option and Result the built-in ones.
func markStdResult(ed *EnumDecl) {
	if ed.OriginName == "" && (isStdResultOptionDecl(ed) || isStdResultResultDecl(ed)) {
		ed.OriginPkg, ed.OriginName = stdResultPkg, plainTypeName(ed.Name)
	}
}

func isStdResultFile(path string) bool {
	sl := filepath.ToSlash(path)
	return sl == "stdlib/result/result.ao" || strings.HasSuffix(sl, "/stdlib/result/result.ao")
}

// injectPrelude stamps std/result enums and injects prelude Unit, Option[T], and Result[T, E]
// unless the unit already declares types with those names. Refuses local shadowing when an
// imported package relies on the built-in prelude type (H3).
func injectPrelude(f *File) *Diagnostic {
	if f == nil {
		return nil
	}
	hasType := map[string]bool{}
	localDeclSpan := map[string]Span{}
	localDeclFile := map[string]string{}
	recordLocal := func(name, file string, sp Span, imported bool) {
		hasType[name] = true
		if !imported {
			localDeclSpan[name] = sp
			if file == "" {
				file = f.Path
			}
			localDeclFile[name] = file
		}
	}
	for _, sd := range f.Structs {
		recordLocal(sd.Name, sd.File, sd.Span, sd.Imported)
	}
	for _, id := range f.Interfaces {
		recordLocal(id.Name, id.File, id.Span, id.Imported)
	}
	for _, ed := range f.Enums {
		if !ed.Imported && isStdResultFile(ed.File) { // std/result itself is being checked
			markStdResult(ed)
		}
		recordLocal(ed.Name, ed.File, ed.Span, ed.Imported || ed.OriginPkg == stdResultPkg)
	}
	if sp, own := localDeclSpan["Result"]; own {
		for _, sd := range f.Structs {
			if !sd.Imported && hasDerive(sd.Derives, "Json") {
				d := diagAt(localDeclFile["Result"], sp, "E312_TYPE_NAME_CLASH", "local type \"Result\" shadows the built-in type that @derive(Json) uses")
				d.SuggestedEdit = "rename local type \"Result\""
				return d
			}
		}
	}
	for _, pname := range []string{"Unit", "Option", "Result", "Weak"} {
		if sp, shadowedLocally := localDeclSpan[pname]; shadowedLocally {
			if f.preludeUses[pname] {
				return &Diagnostic{
					ErrorCode:     "E312_TYPE_NAME_CLASH",
					File:          localDeclFile[pname],
					Span:          sp,
					Message:       fmt.Sprintf("local type %q shadows built-in prelude type used by an imported package", pname),
					SuggestedEdit: fmt.Sprintf("rename local type %q so imported packages continue to bind the built-in prelude %s", pname, pname),
				}
			}
		}
	}
	if !hasType["Unit"] {
		f.Structs = append(f.Structs, &StructDecl{
			Name:     "Unit",
			Pkg:      preludeOriginPkg,
			Imported: true,
		})
	}
	if !hasType["Option"] {
		f.Enums = append(f.Enums, &EnumDecl{
			Name:       "Option",
			TypeParams: []string{"T"},
			OriginPkg:  preludeOriginPkg,
			OriginName: "Option",
			Pkg:        preludeOriginPkg,
			Imported:   true,
			Variants: []EnumVariant{
				{Name: "None", HasType: false},
				{Name: "Some", HasType: true, Type: TypeRef{Name: "T"}},
			},
		})
	}
	if !hasType["Result"] {
		f.Enums = append(f.Enums, &EnumDecl{
			Name:       "Result",
			TypeParams: []string{"T", "E"},
			OriginPkg:  preludeOriginPkg,
			OriginName: "Result",
			Pkg:        preludeOriginPkg,
			Imported:   true,
			Variants: []EnumVariant{
				{Name: "Ok", HasType: true, Type: TypeRef{Name: "T"}},
				{Name: "Err", HasType: true, Type: TypeRef{Name: "E"}},
			},
		})
	}
	return addWeak(f, hasType["Weak"])
}

func exprHasTryOrCoalesce(e Expr) bool {
	found := false
	visitOwnExpr(e, func(in Expr) {
		switch in.(type) {
		case *TryExpr, *CoalesceExpr:
			found = true
		}
	})
	return found
}

func fileHasTryOrCoalesce(f *File) bool {
	if f == nil {
		return false
	}
	for _, fn := range f.Funcs {
		if !fn.Ghost && fn.ExternABI == "" && len(fn.TypeParams) == 0 && stmtsHaveTry(fn.Body) {
			return true
		}
	}
	return false
}

func stmtsHaveTry(stmts []Stmt) bool {
	found := false
	visitStmts(stmts, func(e Expr) {
		switch e.(type) {
		case *TryExpr, *CoalesceExpr:
			found = true
		}
	}, nil)
	return found
}

// validateTryPositions enforces where `?` and `??` are syntactically/semantically permitted.
func validateTryPositions(f *File) *Diagnostic {
	if f == nil {
		return nil
	}
	var fail *Diagnostic
	bad := func(file string, sp Span, msg, edit string) {
		if fail == nil {
			fail = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          file,
				Span:          sp,
				Message:       msg,
				SuggestedEdit: edit,
			}
		}
	}
	forbidExpr := func(file string, e Expr, where string) {
		visitExpr(e, func(in Expr) {
			switch x := in.(type) {
			case *TryExpr:
				bad(file, x.Span, fmt.Sprintf("`?` cannot be used inside %s", where), "evaluate the fallible call in a normal statement before "+where)
			case *CoalesceExpr:
				bad(file, x.Span, fmt.Sprintf("`??` cannot be used inside %s", where), "evaluate the fallback expression in a normal statement before "+where)
			}
		}, nil)
	}
	for _, sd := range f.Structs {
		file := sd.File
		if file == "" {
			file = f.Path
		}
		for _, inv := range sd.Invariants {
			forbidExpr(file, inv.Expr, "a struct invariant")
		}
	}
	for _, id := range f.Interfaces {
		file := id.File
		if file == "" {
			file = f.Path
		}
		for _, m := range id.Methods {
			for _, ct := range m.Contracts {
				forbidExpr(file, ct.Expr, "an interface contract")
			}
		}
	}

	var checkExpr func(file string, e Expr)
	var checkStmts func(file string, stmts []Stmt)
	// forbidOwn is forbidExpr for code that runs: a closure in there is checked on its own.
	forbidOwn := func(file string, e Expr, try, coalesce func(sp Span)) {
		visitOwnExpr(e, func(in Expr) {
			switch x := in.(type) {
			case *TryExpr:
				try(x.Span)
			case *CoalesceExpr:
				if coalesce != nil {
					coalesce(x.Span)
				}
			case *FnLitExpr:
				checkStmts(file, x.Body)
			}
		})
	}
	forbidIn := func(file string, e Expr, where string) {
		forbidOwn(file, e, func(sp Span) {
			bad(file, sp, fmt.Sprintf("`?` cannot be used inside %s", where), "evaluate the fallible call in a normal statement before "+where)
		}, func(sp Span) {
			bad(file, sp, fmt.Sprintf("`??` cannot be used inside %s", where), "evaluate the fallback expression in a normal statement before "+where)
		})
	}

	checkExpr = func(file string, e Expr) {
		if e == nil || fail != nil {
			return
		}
		switch x := e.(type) {
		case *UnaryExpr:
			checkExpr(file, x.X)
		case *BinaryExpr:
			checkExpr(file, x.Left)
			if x.Op == "&&" || x.Op == "||" || x.Op == "==>" {
				forbidOwn(file, x.Right, func(sp Span) {
					bad(file, sp, fmt.Sprintf("`?` is not allowed on the right-hand side of `%s`", x.Op),
						"evaluate the `?` expression in a statement inside an `if` branch instead")
				}, func(sp Span) {
					bad(file, sp, fmt.Sprintf("`??` is not allowed on the right-hand side of `%s`", x.Op),
						"bind the `??` expression in a variable before the condition")
				})
			} else {
				checkExpr(file, x.Right)
			}
		case *FieldExpr:
			checkExpr(file, x.X)
		case *IndexExpr:
			checkExpr(file, x.BaseExpr)
			checkExpr(file, x.Index)
			for _, r := range x.Rest {
				checkExpr(file, r)
			}
		case *SliceExpr:
			checkExpr(file, x.Lo)
			checkExpr(file, x.Hi)
		case *StructLitExpr:
			for _, fld := range x.Fields {
				checkExpr(file, fld.Value)
			}
		case *CallExpr:
			if x.Callee == "proof_assert" {
				for _, a := range x.Args {
					forbidExpr(file, a.Expr, "proof_assert")
				}
				return
			}
			for _, a := range x.Args {
				if a.Mode == ModeMut {
					var checkMutPlace func(Expr)
					checkMutPlace = func(pe Expr) {
						switch px := pe.(type) {
						case *FieldExpr:
							checkMutPlace(px.X)
						case *IndexExpr:
							if px.BaseExpr != nil {
								checkMutPlace(px.BaseExpr)
							}
							checkExpr(file, px.Index)
							for _, r := range px.Rest {
								checkExpr(file, r)
							}
						default:
							forbidIn(file, pe, "a `mut` argument place")
						}
					}
					checkMutPlace(a.Expr)
					continue
				}
				checkExpr(file, a.Expr)
			}
		case *TryExpr:
			checkExpr(file, x.X)
		case *CoalesceExpr:
			checkExpr(file, x.Left)
			// Right side of `??` is lazy; `?` on RHS is allowed only if evaluated inside the None branch,
			// which we disallow for now so hoisting never eagerly evaluates the fallback.
			visitOwnExpr(x.Right, func(in Expr) {
				if tx, ok := in.(*TryExpr); ok {
					bad(file, tx.Span, "`?` is not allowed on the right-hand side of `??`",
						"match the Option explicitly when the fallback itself can fail")
				}
			})
			checkExpr(file, x.Right)
		case *FnLitExpr:
			checkStmts(file, x.Body)
		}
	}

	checkStmts = func(file string, stmts []Stmt) {
		for _, st := range stmts {
			if st == nil || fail != nil {
				continue
			}
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Ghost {
					forbidExpr(file, s.Init, "ghost code")
				} else {
					checkExpr(file, s.Init)
				}
			case *MultiVarDeclStmt:
				checkExpr(file, s.Init)
			case *MultiAssignStmt:
				checkExpr(file, s.Init)
			case *AssignStmt:
				checkExpr(file, s.Value)
			case *FieldAssignStmt:
				checkExpr(file, s.Value)
			case *IndexAssignStmt:
				checkExpr(file, s.Index)
				for _, r := range s.Rest {
					checkExpr(file, r)
				}
				checkExpr(file, s.Value)
			case *ReturnStmt:
				checkExpr(file, s.Value)
				for _, v := range s.Values {
					checkExpr(file, v)
				}
			case *ExprStmt:
				checkExpr(file, s.Expr)
			case *IfStmt:
				checkExpr(file, s.Cond)
				checkStmts(file, s.Then)
				checkStmts(file, s.Else)
			case *WhileStmt:
				forbidIn(file, s.Cond, "a loop condition")
				for _, inv := range s.Invariants {
					forbidExpr(file, inv.Expr, "a loop invariant")
				}
				for _, dec := range s.Decreases {
					forbidExpr(file, dec.Expr, "a decreases clause")
				}
				checkStmts(file, s.Body)
			case *MatchStmt:
				checkExpr(file, s.Expr)
				for _, arm := range s.Arms {
					checkStmts(file, arm.Body)
				}
			case *SwitchStmt:
				checkExpr(file, s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						forbidIn(file, v, "a switch case expression")
					}
					checkStmts(file, sc.Body)
				}
			case *RegionStmt:
				checkStmts(file, s.Body)
			case *GhostBlockStmt:
				visitStmts(s.Body, func(in Expr) {
					forbidExpr(file, in, "a ghost block")
				}, nil)
			case *DeferStmt:
				stmtExprs([]Stmt{s.Stmt}, func(in Expr) {
					forbidIn(file, in, "a defer statement")
				}, nil)
			case *WithStmt:
				forbidIn(file, s.Target, "a `with` target")
				checkStmts(file, s.Body)
			}
		}
	}

	for _, fn := range f.Funcs {
		file := fn.File
		if file == "" {
			file = f.Path
		}
		for _, ct := range fn.Contracts {
			forbidExpr(file, ct.Expr, "a function contract")
		}
		if fn.Ghost {
			visitStmts(fn.Body, func(in Expr) {
				forbidExpr(file, in, "a ghost function")
			}, nil)
			continue
		}
		checkStmts(file, fn.Body)
	}
	return fail
}

// hoistTryAndCoalesce lifts every nested TryExpr and CoalesceExpr into statement-root
// VarDeclStmts while preserving strict left-to-right evaluation order for sibling operands
// and never hoisting a `mut` argument place itself.
func hoistTryAndCoalesce(f *File) {
	if !fileHasTryOrCoalesce(f) {
		return
	}
	h := &tryHoister{taken: map[string]bool{}, fns: map[string]*FnDecl{}}
	for _, nm := range typeNames(f) {
		h.taken[nm] = true
	}
	for _, fn := range f.Funcs {
		h.taken[fn.Name], h.fns[fn.Name] = true, fn
		r := &nameResolver{}
		r.push()
		for i := range fn.Params {
			r.declare(&fn.Params[i].Name)
		}
		r.stmts(fn.Body)
		for _, b := range r.all {
			h.taken[b.name] = true
		}
	}
	for _, fn := range f.Funcs {
		if fn.Ghost || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
			continue
		}
		fn.Body = h.block(fn.Body)
	}
}

type tryHoister struct {
	fns       map[string]*FnDecl
	taken     map[string]bool
	exprTypes map[Expr]TypeRef // optional: populated during late lowering inside None arms (M3)
	seq       int
}

func (h *tryHoister) fresh(prefix string) string {
	for {
		h.seq++
		nm := fmt.Sprintf("_%s_%d", prefix, h.seq)
		if !h.taken[nm] {
			h.taken[nm] = true
			return nm
		}
	}
}

func (h *tryHoister) block(stmts []Stmt) []Stmt {
	out := make([]Stmt, 0, len(stmts))
	for _, st := range stmts {
		out = append(out, h.stmt(st)...)
	}
	return out
}

func (h *tryHoister) stmt(st Stmt) []Stmt {
	if st == nil {
		return nil
	}
	var pre []Stmt
	switch s := st.(type) {
	case *VarDeclStmt:
		if !s.Ghost {
			s.Init = h.hoistRoot(s.Init, &pre)
		}
	case *MultiVarDeclStmt:
		s.Init = h.hoistSub(s.Init, &pre)
	case *MultiAssignStmt:
		s.Init = h.hoistSub(s.Init, &pre)
	case *AssignStmt:
		s.Value = h.hoistSub(s.Value, &pre)
	case *FieldAssignStmt:
		s.Value = h.hoistSub(s.Value, &pre)
	case *IndexAssignStmt:
		// Preserve strict left-to-right order: Index -> Rest[0..k] -> Value (M2).
		valHasTry := exprHasTryOrCoalesce(s.Value)
		anyRestTry := false
		lastRestTry := -1
		for i, r := range s.Rest {
			if exprHasTryOrCoalesce(r) {
				anyRestTry = true
				lastRestTry = i
			}
		}
		s.Index = h.hoistSub(s.Index, &pre)
		if anyRestTry || valHasTry {
			s.Index = h.forceTempIfComplex(s.Index, &pre)
		}
		for i := range s.Rest {
			s.Rest[i] = h.hoistSub(s.Rest[i], &pre)
			if i < lastRestTry || valHasTry {
				s.Rest[i] = h.forceTempIfComplex(s.Rest[i], &pre)
			}
		}
		s.Value = h.hoistSub(s.Value, &pre)
	case *ReturnStmt:
		if s.Value != nil {
			s.Value = h.hoistSub(s.Value, &pre)
		}
		if len(s.Values) > 0 {
			h.hoistSlice(s.Values, &pre)
		}
	case *ExprStmt:
		s.Expr = h.hoistRoot(s.Expr, &pre)
	case *IfStmt:
		s.Cond = h.hoistSub(s.Cond, &pre)
		s.Then = h.block(s.Then)
		s.Else = h.block(s.Else)
	case *WhileStmt:
		h.hoistClosuresInExpr(s.Cond)
		s.Body = h.block(s.Body)
	case *MatchStmt:
		s.Expr = h.hoistSub(s.Expr, &pre)
		for i := range s.Arms {
			s.Arms[i].Body = h.block(s.Arms[i].Body)
		}
	case *SwitchStmt:
		s.Expr = h.hoistSub(s.Expr, &pre)
		for i := range s.Cases {
			for _, v := range s.Cases[i].Values {
				h.hoistClosuresInExpr(v)
			}
			s.Cases[i].Body = h.block(s.Cases[i].Body)
		}
	case *RegionStmt:
		s.Body = h.block(s.Body)
	case *WithStmt:
		h.hoistClosuresInExpr(s.Target)
		s.Body = h.block(s.Body)
	case *DeferStmt:
		stmtExprs([]Stmt{s.Stmt}, h.hoistClosuresInExpr, nil)
	}
	return append(pre, st)
}

// hoistRoot allows a single TryExpr or CoalesceExpr to stay at the statement root,
// while hoisting any nested `?`/`??` inside its operands.
func (h *tryHoister) hoistRoot(e Expr, pre *[]Stmt) Expr {
	if e == nil {
		return nil
	}
	switch x := e.(type) {
	case *TryExpr:
		x.X = h.hoistSub(x.X, pre)
		return x
	case *CoalesceExpr:
		x.Left = h.hoistSub(x.Left, pre)
		// Right is lazy: only rewrite closures inside it, do not hoist eagerly.
		h.hoistClosuresInExpr(x.Right)
		return x
	default:
		return h.hoistSub(e, pre)
	}
}

func (h *tryHoister) hoistClosuresInExpr(e Expr) {
	visitExpr(e, func(in Expr) {
		if fl, ok := in.(*FnLitExpr); ok {
			fl.Body = h.block(fl.Body)
		}
	}, nil)
}

func (h *tryHoister) isTrivialPure(e Expr) bool {
	switch x := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *StrLitExpr, *BoolLitExpr, *NilLitExpr:
		return true
	case *UnaryExpr:
		return (x.Op == "-" || x.Op == "+") && h.isTrivialPure(x.X)
	}
	return false
}

// lends reports whether argument i of callee goes to a `scoped func` parameter.
func (h *tryHoister) lends(callee string, i int) bool {
	if fn := h.fns[callee]; fn != nil && fn.Recv == nil {
		return i < len(fn.Params) && fn.Params[i].Type.Scoped
	}
	return strings.Contains(callee, ".") && methodsLend(h.fns, callee, i)
}

func (h *tryHoister) recordExprType(id *IdentExpr, orig Expr) {
	if h.exprTypes != nil {
		if ty, ok := h.exprTypes[orig]; ok {
			h.exprTypes[id] = ty
		}
	}
}

func (h *tryHoister) forceTempIfComplex(e Expr, pre *[]Stmt) Expr {
	if e == nil || h.isTrivialPure(e) {
		return e
	}
	nm := h.fresh("aion_seq")
	*pre = append(*pre, &VarDeclStmt{
		Name: nm,
		Init: e,
		Span: e.exprSpan(),
	})
	id := &IdentExpr{Name: nm, Span: e.exprSpan()}
	h.recordExprType(id, e)
	return id
}

func (h *tryHoister) hoistSlice(es []Expr, pre *[]Stmt) {
	lastTry := -1
	for i, e := range es {
		if exprHasTryOrCoalesce(e) {
			lastTry = i
		}
	}
	for i := range es {
		es[i] = h.hoistSub(es[i], pre)
		if i < lastTry {
			es[i] = h.forceTempIfComplex(es[i], pre)
		}
	}
}

func (h *tryHoister) hoistMutPlaceIndexes(e Expr, pre *[]Stmt, forceAll bool) {
	switch x := e.(type) {
	case *FieldExpr:
		h.hoistMutPlaceIndexes(x.X, pre, forceAll)
	case *IndexExpr:
		if x.BaseExpr != nil {
			h.hoistMutPlaceIndexes(x.BaseExpr, pre, forceAll)
		}
		anyRestTry := false
		lastRestTry := -1
		for i, r := range x.Rest {
			if exprHasTryOrCoalesce(r) {
				anyRestTry = true
				lastRestTry = i
			}
		}
		x.Index = h.hoistSub(x.Index, pre)
		if forceAll || anyRestTry {
			x.Index = h.forceTempIfComplex(x.Index, pre)
		}
		for i := range x.Rest {
			x.Rest[i] = h.hoistSub(x.Rest[i], pre)
			if forceAll || i < lastRestTry {
				x.Rest[i] = h.forceTempIfComplex(x.Rest[i], pre)
			}
		}
	}
}

// hoistSub rewrites e so NO TryExpr or CoalesceExpr remains inside e; any found are lifted
// into statement-root temporaries appended to pre in strict left-to-right order.
func (h *tryHoister) hoistSub(e Expr, pre *[]Stmt) Expr {
	if e == nil {
		return nil
	}
	if fl, ok := e.(*FnLitExpr); ok {
		fl.Body = h.block(fl.Body)
		return fl
	}
	if !exprHasTryOrCoalesce(e) {
		h.hoistClosuresInExpr(e)
		return e
	}
	switch x := e.(type) {
	case *TryExpr:
		x.X = h.hoistSub(x.X, pre)
		nm := h.fresh("aion_try")
		*pre = append(*pre, &VarDeclStmt{
			Name: nm,
			Init: x,
			Span: x.Span,
		})
		id := &IdentExpr{Name: nm, Span: x.Span}
		h.recordExprType(id, x)
		return id
	case *CoalesceExpr:
		x.Left = h.hoistSub(x.Left, pre)
		h.hoistClosuresInExpr(x.Right)
		nm := h.fresh("aion_coal")
		*pre = append(*pre, &VarDeclStmt{
			Name: nm,
			Init: x,
			Span: x.Span,
		})
		id := &IdentExpr{Name: nm, Span: x.Span}
		h.recordExprType(id, x)
		return id
	case *UnaryExpr:
		x.X = h.hoistSub(x.X, pre)
		return x
	case *BinaryExpr:
		first, second := x.inOrder()
		*first = h.hoistSub(*first, pre)
		if exprHasTryOrCoalesce(*second) {
			*first = h.forceTempIfComplex(*first, pre)
		}
		*second = h.hoistSub(*second, pre)
		return x
	case *FieldExpr:
		x.X = h.hoistSub(x.X, pre)
		return x
	case *IndexExpr:
		anyRestTry := false
		for _, r := range x.Rest {
			if exprHasTryOrCoalesce(r) {
				anyRestTry = true
			}
		}
		hasIdxTry := exprHasTryOrCoalesce(x.Index) || anyRestTry
		if x.BaseExpr != nil {
			x.BaseExpr = h.hoistSub(x.BaseExpr, pre)
			if hasIdxTry {
				x.BaseExpr = h.forceTempIfComplex(x.BaseExpr, pre)
			}
		} else if x.Base != "" && hasIdxTry {
			// Save named base before evaluating an index that may mutate it (e.g. xs[g(mut xs)?]) (M2).
			savedBase := h.forceTempIfComplex(&IdentExpr{Name: x.Base, Span: x.Span}, pre)
			if id, ok := savedBase.(*IdentExpr); ok {
				x.Base = id.Name
			}
		}
		x.Index = h.hoistSub(x.Index, pre)
		if anyRestTry {
			x.Index = h.forceTempIfComplex(x.Index, pre)
		}
		if len(x.Rest) > 0 {
			h.hoistSlice(x.Rest, pre)
		}
		return x
	case *SliceExpr:
		x.Lo = h.hoistSub(x.Lo, pre)
		if exprHasTryOrCoalesce(x.Hi) {
			x.Lo = h.forceTempIfComplex(x.Lo, pre)
		}
		x.Hi = h.hoistSub(x.Hi, pre)
		return x
	case *StructLitExpr:
		lastTry := -1
		for i, fld := range x.Fields {
			if exprHasTryOrCoalesce(fld.Value) {
				lastTry = i
			}
		}
		for i := range x.Fields {
			x.Fields[i].Value = h.hoistSub(x.Fields[i].Value, pre)
			if i < lastTry {
				x.Fields[i].Value = h.forceTempIfComplex(x.Fields[i].Value, pre)
			}
		}
		return x
	case *CallExpr:
		lastTry := -1
		for i, a := range x.Args {
			if exprHasTryOrCoalesce(a.Expr) {
				lastTry = i
			}
		}
		for i := range x.Args {
			if x.Args[i].Mode == ModeMut {
				// Never hoist a `mut` place itself — only hoist indices inside `mut xs[i]`.
				// If a later arg has `?`/`??`, freeze indices now so later args cannot alter them (M2).
				h.hoistMutPlaceIndexes(x.Args[i].Expr, pre, i < lastTry)
				continue
			}
			x.Args[i].Expr = h.hoistSub(x.Args[i].Expr, pre)
			if i < lastTry {
				if lit, ok := x.Args[i].Expr.(*FnLitExpr); ok && h.lends(x.Callee, i) {
					lit.Scoped = true // it still cannot outlive the call, so it may use a `with` name
				}
				x.Args[i].Expr = h.forceTempIfComplex(x.Args[i].Expr, pre)
			}
		}
		return x
	}
	return e
}

// lowerTry rewrites every hoisted TryExpr and CoalesceExpr in f into standard
// MatchStmt + ReturnStmt (+ VarDeclStmt) using the resolved types from checkFileRaw pass #1.
func lowerTry(f *File) *Diagnostic {
	if !fileHasTryOrCoalesce(f) {
		return nil
	}
	taken := map[string]bool{}
	for _, nm := range typeNames(f) {
		taken[nm] = true
	}
	fns := map[string]*FnDecl{}
	for _, fn := range f.Funcs {
		taken[fn.Name], fns[fn.Name] = true, fn
		r := &nameResolver{}
		r.push()
		for i := range fn.Params {
			r.declare(&fn.Params[i].Name)
		}
		r.stmts(fn.Body)
		for _, b := range r.all {
			taken[b.name] = true
		}
	}
	lt := &tryLowerer{
		f:       f,
		enums:   map[string]*EnumDecl{},
		structs: map[string]*StructDecl{},
		taken:   taken,
		hoister: &tryHoister{taken: taken, fns: fns, exprTypes: f.ExprTypes},
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) == 0 {
			lt.enums[ed.Name] = ed
		}
	}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) == 0 {
			lt.structs[sd.Name] = sd
		}
	}
	for _, fn := range f.Funcs {
		if fn.Ghost || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
			continue
		}
		lt.secretVars, lt.pkg = collectFnSecretVars(fn), fn.Pkg
		retEd := lt.enums[fn.RetType.Name]
		fn.Body = lt.lowerBlockTop(fn.Body, retEd, fn.File, true)
		if lt.err != nil {
			return lt.err
		}
	}
	return assertNoTryOrCoalesce(f)
}

func collectFnSecretVars(fn *FnDecl) map[string]bool {
	out := map[string]bool{}
	for _, p := range fn.Params {
		if p.Secret {
			out[p.Name] = true
		}
	}
	visitStmts(fn.Body, func(e Expr) {
		if fl, ok := e.(*FnLitExpr); ok {
			for _, p := range fl.Params {
				if p.Secret {
					out[p.Name] = true
				}
			}
		}
	}, func(st Stmt) {
		if vd, ok := st.(*VarDeclStmt); ok && vd.Secret {
			out[vd.Name] = true
		}
	})
	return out
}

type tryLowerer struct {
	f          *File
	enums      map[string]*EnumDecl
	structs    map[string]*StructDecl
	secretVars map[string]bool
	pkg        string // the package of the function at hand
	taken      map[string]bool
	hoister    *tryHoister
	seq        int
	err        *Diagnostic
}

func (lt *tryLowerer) exprTouchesSecret(e Expr) bool {
	if e == nil {
		return false
	}
	found := false
	visitExpr(e, func(in Expr) {
		if found {
			return
		}
		switch x := in.(type) {
		case *IdentExpr:
			if lt.secretVars[x.Name] {
				found = true
			}
		case *FieldExpr:
			ty := lt.f.ExprTypes[x.X]
			sn := ty.Name
			if sn == "Ref" {
				sn = ty.DType
			}
			if sd := lt.structs[sn]; sd != nil {
				for _, fld := range sd.Fields {
					if fld.Name == x.Field && fld.Secret {
						found = true
						return
					}
				}
			}
		}
	}, nil)
	return found
}

func (lt *tryLowerer) fresh(prefix string) string {
	for {
		lt.seq++
		nm := fmt.Sprintf("_%s_%d", prefix, lt.seq)
		if !lt.taken[nm] {
			lt.taken[nm] = true
			return nm
		}
	}
}

func (lt *tryLowerer) fail(file string, sp Span, msg string) {
	if lt.err == nil {
		if file == "" {
			file = lt.f.Path
		}
		lt.err = &Diagnostic{
			ErrorCode: "E900_INTERNAL_ERROR",
			File:      file,
			Span:      sp,
			Message:   "lowerTry: " + msg,
		}
	}
}

// zeroExprForType returns a pure, zero-allocation Aion literal expression of type ty
// if ty can safely be zero-initialized without forging a capability ticket, violating
// a struct invariant, or allocating on the heap. Returns nil otherwise.
func (lt *tryLowerer) zeroExprForType(ty TypeRef, sp Span, seen map[string]bool) Expr {
	if isCapType(ty.Name) || ty.Name == "Func" || ty.ResourceInv != nil {
		return nil
	}
	switch ty.Name {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		return &IntLitExpr{Val: 0, Span: sp}
	case "f32", "f64":
		return &FloatLitExpr{Val: 0.0, Text: "0.0", Span: sp}
	case "bool":
		return &BoolLitExpr{Val: false, Span: sp}
	case "str":
		return &StrLitExpr{Val: "", Span: sp}
	}
	if sd, ok := lt.structs[ty.Name]; ok {
		if len(sd.Invariants) > 0 {
			return nil
		}
		if !isPublic(sourceType(sd.Name)) && sd.Pkg != lt.pkg {
			return nil
		}
		if seen[sd.Name] {
			return nil
		}
		seen[sd.Name] = true
		defer delete(seen, sd.Name)
		fields := make([]StructLitField, 0, len(sd.Fields))
		for _, fld := range sd.Fields {
			if fld.Secret || !isPublic(fld.Name) && sd.Pkg != lt.pkg {
				return nil
			}
			fe := lt.zeroExprForType(fld.Type, sp, seen)
			if fe == nil {
				return nil
			}
			fields = append(fields, StructLitField{Name: fld.Name, Value: fe, Span: sp})
		}
		return &StructLitExpr{TypeName: sd.Name, Fields: fields, Span: sp}
	}
	if ed, ok := lt.enums[ty.Name]; ok {
		if len(ed.Variants) == 0 {
			return nil
		}
		if !isPublic(sourceType(ed.Name)) && ed.Pkg != lt.pkg {
			return nil
		}
		v0 := ed.Variants[0]
		if !v0.HasType && (isPublic(v0.Name) || ed.Pkg == lt.pkg) {
			return &FieldExpr{
				X:     &IdentExpr{Name: ed.Name, Span: sp},
				Field: v0.Name,
				Span:  sp,
			}
		}
	}
	return nil
}

// emptyValue is what a variable of type ty holds until `?` or `??` gives its value, or nil: then
// rest moves into a match arm. A `defer` in rest could not use names from there, so a slice
// starts empty in that case.
func (lt *tryLowerer) emptyValue(ty TypeRef, sp Span, rest []Stmt) Expr {
	seen := map[string]bool{}
	if z := lt.zeroExprForType(ty, sp, seen); z != nil || ty.Name != "Slice" || len(ty.Inner) != 1 || !hasDefer(rest) {
		return z
	}
	if lt.zeroExprForType(*ty.Inner[0], sp, seen) == nil {
		return nil
	}
	mt := ty
	return &CallExpr{Callee: makeCallee(mt), MakeType: &mt, Args: []CallArg{{Expr: &IntLitExpr{Span: sp}, Span: sp}}, Span: sp}
}

func hasDefer(stmts []Stmt) bool {
	found := false
	visitStmts(stmts, func(Expr) {}, func(st Stmt) {
		_, ok := st.(*DeferStmt)
		found = found || ok
	})
	return found
}

func (lt *tryLowerer) lowerClosuresInExpr(e Expr, file string) {
	visitExpr(e, func(in Expr) {
		if fl, ok := in.(*FnLitExpr); ok {
			retEd := lt.enums[fl.RetType.Name]
			fl.Body = lt.lowerBlockTop(fl.Body, retEd, file, true)
		}
	}, nil)
}

func (lt *tryLowerer) lowerBlock(stmts []Stmt, retEd *EnumDecl, file string) []Stmt {
	return lt.lowerBlockTop(stmts, retEd, file, false)
}

func (lt *tryLowerer) lowerBlockTop(stmts []Stmt, retEd *EnumDecl, file string, topLevel bool) []Stmt {
	var out []Stmt
	for i := 0; i < len(stmts); i++ {
		st := stmts[i]
		if st == nil {
			continue
		}
		// 1. VarDeclStmt with root TryExpr or CoalesceExpr
		if vd, ok := st.(*VarDeclStmt); ok && !vd.Ghost {
			if tx, isTry := vd.Init.(*TryExpr); isTry {
				if vd.Name == "" || vd.Name == "_" {
					out = append(out, lt.buildTryDiscard(tx, retEd, file))
					continue
				}
				valTy := lt.f.ExprTypes[tx]
				if z := lt.emptyValue(valTy, tx.Span, stmts[i+1:]); z != nil {
					out = append(out, lt.buildTryFlat(tx, vd.Name, vd.Mutable, vd.Secret, vd.Type, valTy, z, retEd, file)...)
					continue
				}
				rest := lt.lowerBlockTop(stmts[i+1:], retEd, file, topLevel)
				m := lt.buildTryMatch(tx, vd.Name, vd.Mutable, vd.Secret, vd.Type, rest, retEd, file)
				if m != nil {
					m.TryContinuation = topLevel
					out = append(out, m)
				}
				return out
			}
			if cx, isCoal := vd.Init.(*CoalesceExpr); isCoal {
				lt.lowerClosuresInExpr(cx.Left, file)
				lt.lowerClosuresInExpr(cx.Right, file)
				valTy := lt.f.ExprTypes[cx]
				if vd.Name == "" || vd.Name == "_" {
					out = append(out, lt.buildCoalesceDiscard(cx, retEd, file))
					continue
				}
				if z := lt.emptyValue(valTy, cx.Span, stmts[i+1:]); z != nil {
					out = append(out, lt.buildCoalesceSafeZero(cx, vd.Name, vd.Mutable, vd.Secret, vd.Type, valTy, z, retEd, file)...)
					continue
				}
				rest := lt.lowerBlockTop(stmts[i+1:], retEd, file, topLevel)
				out = append(out, lt.buildCoalesceSingleTail(cx, vd.Name, vd.Mutable, vd.Secret, vd.Type, valTy, rest, retEd, file, topLevel)...)
				return out
			}
		}
		// 2. Bare ExprStmt with root TryExpr or CoalesceExpr
		if es, ok := st.(*ExprStmt); ok {
			if tx, isTry := es.Expr.(*TryExpr); isTry {
				out = append(out, lt.buildTryDiscard(tx, retEd, file))
				continue
			}
			if cx, isCoal := es.Expr.(*CoalesceExpr); isCoal {
				lt.lowerClosuresInExpr(cx.Left, file)
				lt.lowerClosuresInExpr(cx.Right, file)
				out = append(out, lt.buildCoalesceDiscard(cx, retEd, file))
				continue
			}
		}
		// 3. Recurse into nested statement blocks and closures
		lt.lowerNested(st, retEd, file)
		out = append(out, st)
	}
	return out
}

func (lt *tryLowerer) lowerNested(st Stmt, retEd *EnumDecl, file string) {
	closures := func(e Expr) { lt.lowerClosuresInExpr(e, file) }
	switch s := st.(type) {
	case *VarDeclStmt:
		closures(s.Init)
	case *MultiVarDeclStmt:
		closures(s.Init)
	case *MultiAssignStmt:
		closures(s.Init)
	case *AssignStmt:
		closures(s.Value)
	case *FieldAssignStmt:
		closures(s.Value)
	case *IndexAssignStmt:
		closures(s.Index)
		for _, r := range s.Rest {
			closures(r)
		}
		closures(s.Value)
	case *ReturnStmt:
		closures(s.Value)
		for _, v := range s.Values {
			closures(v)
		}
	case *ExprStmt:
		closures(s.Expr)
	case *IfStmt:
		closures(s.Cond)
		s.Then = lt.lowerBlock(s.Then, retEd, file)
		s.Else = lt.lowerBlock(s.Else, retEd, file)
	case *WhileStmt:
		closures(s.Cond)
		s.Body = lt.lowerBlock(s.Body, retEd, file)
	case *MatchStmt:
		closures(s.Expr)
		for i := range s.Arms {
			s.Arms[i].Body = lt.lowerBlock(s.Arms[i].Body, retEd, file)
		}
	case *SwitchStmt:
		closures(s.Expr)
		for i := range s.Cases {
			for _, v := range s.Cases[i].Values {
				closures(v)
			}
			s.Cases[i].Body = lt.lowerBlock(s.Cases[i].Body, retEd, file)
		}
	case *RegionStmt:
		s.Body = lt.lowerBlock(s.Body, retEd, file)
	case *WithStmt:
		closures(s.Target)
		s.Body = lt.lowerBlock(s.Body, retEd, file)
	case *DeferStmt:
		stmtExprs([]Stmt{s.Stmt}, closures, nil)
	}
}

func (lt *tryLowerer) buildTryDiscard(tx *TryExpr, retEd *EnumDecl, file string) *MatchStmt {
	return lt.buildTryMatch(tx, "", false, false, nil, nil, retEd, file)
}

func (lt *tryLowerer) buildTryFlat(tx *TryExpr, bindName string, mutable, isSecret bool, explicitTy *TypeRef, valTy TypeRef, zeroExpr Expr, retEd *EnumDecl, file string) []Stmt {
	lt.lowerClosuresInExpr(tx.X, file)
	opTy := lt.f.ExprTypes[tx.X]
	opEd := lt.enums[opTy.Name]
	if opEd == nil {
		lt.fail(file, tx.Span, fmt.Sprintf("missing resolved enum type for `?` operand (%q)", opTy.Name))
		return nil
	}
	if retEd == nil {
		lt.fail(file, tx.Span, "missing resolved enclosing return enum for `?`")
		return nil
	}
	tmp := lt.fresh("try_res")
	okBind := lt.fresh("try_ok")
	tyCopy := valTy
	decl := &VarDeclStmt{
		Name:    tmp,
		Type:    &tyCopy,
		Mutable: true,
		Secret:  isSecret,
		Init:    zeroExpr,
		Span:    tx.Span,
	}
	var ms *MatchStmt
	if isBuiltinResult(opEd) {
		errBind := lt.fresh("try_err")
		retExpr := &CallExpr{
			Callee: retEd.Name + ".Err",
			Args:   []CallArg{{Expr: &IdentExpr{Name: errBind, Span: tx.Span}, Span: tx.Span}},
			Span:   tx.Span,
		}
		ms = &MatchStmt{
			Expr: tx.X,
			Span: tx.Span,
			Arms: []MatchArm{
				{
					EnumName: opEd.Name,
					Variant:  "Ok",
					Binding:  okBind,
					Body:     []Stmt{&AssignStmt{Name: tmp, Value: &IdentExpr{Name: okBind, Span: tx.Span}, MoveTemp: true, Span: tx.Span}},
					Span:     tx.Span,
				},
				{
					EnumName: opEd.Name,
					Variant:  "Err",
					Binding:  errBind,
					Body:     []Stmt{&ReturnStmt{Value: retExpr, Span: tx.Span}},
					Span:     tx.Span,
				},
			},
		}
	} else if isBuiltinOption(opEd) {
		retExpr := &FieldExpr{
			X:     &IdentExpr{Name: retEd.Name, Span: tx.Span},
			Field: "None",
			Span:  tx.Span,
		}
		ms = &MatchStmt{
			Expr: tx.X,
			Span: tx.Span,
			Arms: []MatchArm{
				{
					EnumName: opEd.Name,
					Variant:  "Some",
					Binding:  okBind,
					Body:     []Stmt{&AssignStmt{Name: tmp, Value: &IdentExpr{Name: okBind, Span: tx.Span}, MoveTemp: true, Span: tx.Span}},
					Span:     tx.Span,
				},
				{
					EnumName: opEd.Name,
					Variant:  "None",
					Body:     []Stmt{&ReturnStmt{Value: retExpr, Span: tx.Span}},
					Span:     tx.Span,
				},
			},
		}
	} else {
		lt.fail(file, tx.Span, fmt.Sprintf("unsupported enum %q in lowerTry", opEd.Name))
		return nil
	}
	bind := &VarDeclStmt{
		Name:     bindName,
		Type:     explicitTy,
		Mutable:  mutable,
		Secret:   isSecret,
		MoveTemp: true,
		Init:     &IdentExpr{Name: tmp, Span: tx.Span},
		Span:     tx.Span,
	}
	return []Stmt{decl, ms, bind}
}

func (lt *tryLowerer) buildTryMatch(tx *TryExpr, bindName string, mutable, isSecret bool, explicitTy *TypeRef, rest []Stmt, retEd *EnumDecl, file string) *MatchStmt {
	lt.lowerClosuresInExpr(tx.X, file)
	opTy := lt.f.ExprTypes[tx.X]
	opEd := lt.enums[opTy.Name]
	if opEd == nil {
		lt.fail(file, tx.Span, fmt.Sprintf("missing resolved enum type for `?` operand (%q)", opTy.Name))
		return nil
	}
	if retEd == nil {
		lt.fail(file, tx.Span, "missing resolved enclosing return enum for `?`")
		return nil
	}

	var okBody []Stmt
	armBind := bindName
	if bindName == "" || bindName == "_" {
		armBind = ""
	} else if mutable || isSecret || explicitTy != nil {
		tmpBind := lt.fresh("try_ok")
		armBind = tmpBind
		okBody = append(okBody, &VarDeclStmt{
			Name:     bindName,
			Type:     explicitTy,
			Mutable:  mutable,
			Secret:   isSecret,
			MoveTemp: true,
			Init:     &IdentExpr{Name: tmpBind, Span: tx.Span},
			Span:     tx.Span,
		})
	}
	okBody = append(okBody, rest...)

	if isBuiltinResult(opEd) {
		errBind := lt.fresh("try_err")
		retExpr := &CallExpr{
			Callee: retEd.Name + ".Err",
			Args:   []CallArg{{Expr: &IdentExpr{Name: errBind, Span: tx.Span}, Span: tx.Span}},
			Span:   tx.Span,
		}
		return &MatchStmt{
			Expr: tx.X,
			Span: tx.Span,
			Arms: []MatchArm{
				{
					EnumName: opEd.Name,
					Variant:  "Ok",
					Binding:  armBind,
					Body:     okBody,
					Span:     tx.Span,
				},
				{
					EnumName: opEd.Name,
					Variant:  "Err",
					Binding:  errBind,
					Body:     []Stmt{&ReturnStmt{Value: retExpr, Span: tx.Span}},
					Span:     tx.Span,
				},
			},
		}
	}
	if isBuiltinOption(opEd) {
		retExpr := &FieldExpr{
			X:     &IdentExpr{Name: retEd.Name, Span: tx.Span},
			Field: "None",
			Span:  tx.Span,
		}
		return &MatchStmt{
			Expr: tx.X,
			Span: tx.Span,
			Arms: []MatchArm{
				{
					EnumName: opEd.Name,
					Variant:  "Some",
					Binding:  armBind,
					Body:     okBody,
					Span:     tx.Span,
				},
				{
					EnumName: opEd.Name,
					Variant:  "None",
					Body:     []Stmt{&ReturnStmt{Value: retExpr, Span: tx.Span}},
					Span:     tx.Span,
				},
			},
		}
	}
	lt.fail(file, tx.Span, fmt.Sprintf("unsupported enum %q in lowerTry", opEd.Name))
	return nil
}

func (lt *tryLowerer) buildCoalesceDiscard(cx *CoalesceExpr, retEd *EnumDecl, file string) *MatchStmt {
	opTy := lt.f.ExprTypes[cx.Left]
	opEd := lt.enums[opTy.Name]
	if opEd == nil || !isBuiltinOption(opEd) {
		lt.fail(file, cx.Span, fmt.Sprintf("missing Option enum for `??` operand (%q)", opTy.Name))
		return nil
	}
	// Use `_ = cx.Right` (AssignStmt) so discarding a Result value via `_ := opt ?? res()` never triggers must-use E200 in pass #2 (M7).
	noneBody := []Stmt{&AssignStmt{Name: "_", Value: cx.Right, Span: cx.Span}}
	if exprHasTryOrCoalesce(cx.Right) {
		noneBody = lt.lowerBlock(lt.hoister.block(noneBody), retEd, file)
	}
	return &MatchStmt{
		Expr: cx.Left,
		Span: cx.Span,
		Arms: []MatchArm{
			{
				EnumName: opEd.Name,
				Variant:  "Some",
				Body:     nil,
				Span:     cx.Span,
			},
			{
				EnumName: opEd.Name,
				Variant:  "None",
				Body:     noneBody,
				Span:     cx.Span,
			},
		},
	}
}

func (lt *tryLowerer) buildCoalesceSafeZero(cx *CoalesceExpr, bindName string, mutable, isSecret bool, explicitTy *TypeRef, valTy TypeRef, zeroExpr Expr, retEd *EnumDecl, file string) []Stmt {
	opTy := lt.f.ExprTypes[cx.Left]
	opEd := lt.enums[opTy.Name]
	if opEd == nil || !isBuiltinOption(opEd) {
		lt.fail(file, cx.Span, fmt.Sprintf("missing Option enum for `??` operand (%q)", opTy.Name))
		return nil
	}
	tmp := lt.fresh("coal_res")
	cv := lt.fresh("coal_val")
	tyCopy := valTy
	tmpSecret := isSecret || lt.exprTouchesSecret(cx)
	decl := &VarDeclStmt{
		Name:    tmp,
		Type:    &tyCopy,
		Mutable: true,
		Secret:  tmpSecret,
		Init:    zeroExpr,
		Span:    cx.Span,
	}
	noneBody := []Stmt{&AssignStmt{Name: tmp, Value: cx.Right, Span: cx.Span}}
	if exprHasTryOrCoalesce(cx.Right) {
		noneBody = lt.lowerBlock(lt.hoister.block(noneBody), retEd, file)
	}
	ms := &MatchStmt{
		Expr: cx.Left,
		Span: cx.Span,
		Arms: []MatchArm{
			{
				EnumName: opEd.Name,
				Variant:  "Some",
				Binding:  cv,
				Body:     []Stmt{&AssignStmt{Name: tmp, Value: &IdentExpr{Name: cv, Span: cx.Span}, MoveTemp: true, Span: cx.Span}},
				Span:     cx.Span,
			},
			{
				EnumName: opEd.Name,
				Variant:  "None",
				Body:     noneBody,
				Span:     cx.Span,
			},
		},
	}
	if bindName == "" || bindName == "_" {
		return []Stmt{decl, ms}
	}
	bind := &VarDeclStmt{
		Name:     bindName,
		Type:     explicitTy,
		Mutable:  mutable,
		Secret:   isSecret,
		MoveTemp: true,
		Init:     &IdentExpr{Name: tmp, Span: cx.Span},
		Span:     cx.Span,
	}
	return []Stmt{decl, ms, bind}
}

// buildCoalesceSingleTail lowers `x := opt ?? rhs` for types without a safe zero value
// (invariant structs, slices, capabilities, Result, secret structs) in O(1) AST size:
// wraps the result in `Option[T]` (`opEd`, already present and safely zero-initialized to `None`)
// so `rest` is emitted ONCE (eliminating exponential 2^N tail cloning, H1).
func (lt *tryLowerer) buildCoalesceSingleTail(cx *CoalesceExpr, bindName string, mutable, isSecret bool, explicitTy *TypeRef, valTy TypeRef, rest []Stmt, retEd *EnumDecl, file string, topLevel bool) []Stmt {
	opTy := lt.f.ExprTypes[cx.Left]
	opEd := lt.enums[opTy.Name]
	if opEd == nil || !isBuiltinOption(opEd) {
		lt.fail(file, cx.Span, fmt.Sprintf("missing Option enum for `??` operand (%q)", opTy.Name))
		return nil
	}
	optTmp := lt.fresh("coal_opt")
	cv := lt.fresh("coal_val")
	optTy := TypeRef{Name: opEd.Name, Span: cx.Span}
	tmpSecret := isSecret || lt.exprTouchesSecret(cx)
	decl := &VarDeclStmt{
		Name:    optTmp,
		Type:    &optTy,
		Mutable: true,
		Secret:  tmpSecret,
		Init: &FieldExpr{
			X:     &IdentExpr{Name: opEd.Name, Span: cx.Span},
			Field: "None",
			Span:  cx.Span,
		},
		Span: cx.Span,
	}
	noneAssign := &AssignStmt{
		Name: optTmp,
		Value: &CallExpr{
			Callee: opEd.Name + ".Some",
			Args:   []CallArg{{Expr: cx.Right, Span: cx.Span}},
			Span:   cx.Span,
		},
		Span: cx.Span,
	}
	noneBody := []Stmt{noneAssign}
	if exprHasTryOrCoalesce(cx.Right) {
		noneBody = lt.lowerBlock(lt.hoister.block(noneBody), retEd, file)
	}
	fillMatch := &MatchStmt{
		Expr: cx.Left,
		Span: cx.Span,
		Arms: []MatchArm{
			{
				EnumName: opEd.Name,
				Variant:  "Some",
				Binding:  cv,
				Body: []Stmt{&AssignStmt{
					Name: optTmp,
					Value: &CallExpr{
						Callee: opEd.Name + ".Some",
						Args:   []CallArg{{Expr: &IdentExpr{Name: cv, Span: cx.Span}, Span: cx.Span}},
						Span:   cx.Span,
					},
					Span: cx.Span,
				}},
				Span: cx.Span,
			},
			{
				EnumName: opEd.Name,
				Variant:  "None",
				Body:     noneBody,
				Span:     cx.Span,
			},
		},
	}

	var unwrapBody []Stmt
	armBind := bindName
	if mutable || isSecret || explicitTy != nil {
		uv := lt.fresh("coal_u")
		armBind = uv
		unwrapBody = append(unwrapBody, &VarDeclStmt{
			Name:     bindName,
			Type:     explicitTy,
			Mutable:  mutable,
			Secret:   isSecret,
			MoveTemp: true,
			Init:     &IdentExpr{Name: uv, Span: cx.Span},
			Span:     cx.Span,
		})
	}
	unwrapBody = append(unwrapBody, rest...)

	unwrapMatch := &MatchStmt{
		Expr:            &IdentExpr{Name: optTmp, Span: cx.Span},
		TryContinuation: topLevel,
		Span:            cx.Span,
		Arms: []MatchArm{
			{
				EnumName: opEd.Name,
				Variant:  "Some",
				Binding:  armBind,
				Body:     unwrapBody,
				Span:     cx.Span,
			},
			{
				EnumName: opEd.Name,
				Variant:  "None",
				Body: []Stmt{&ExprStmt{
					Expr: &CallExpr{
						Callee: "assert",
						Args: []CallArg{
							{Expr: &BoolLitExpr{Val: false, Span: cx.Span}, Span: cx.Span},
							{Expr: &StrLitExpr{Val: "unreachable coalesce", Span: cx.Span}, Span: cx.Span},
						},
						Span: cx.Span,
					},
					Span: cx.Span,
				}},
				Span: cx.Span,
			},
		},
	}
	return []Stmt{decl, fillMatch, unwrapMatch}
}

func assertNoTryOrCoalesce(f *File) *Diagnostic {
	if f == nil {
		return nil
	}
	var bad *Diagnostic
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue // only its copies are compiled
		}
		file := fn.File
		if file == "" {
			file = f.Path
		}
		visitStmts(fn.Body, func(e Expr) {
			if bad != nil {
				return
			}
			switch x := e.(type) {
			case *TryExpr:
				bad = &Diagnostic{
					ErrorCode: "E900_INTERNAL_ERROR",
					File:      file,
					Span:      x.Span,
					Message:   "internal compiler error: unlowered `?` expression survived lowerTry",
				}
			case *CoalesceExpr:
				bad = &Diagnostic{
					ErrorCode: "E900_INTERNAL_ERROR",
					File:      file,
					Span:      x.Span,
					Message:   "internal compiler error: unlowered `??` expression survived lowerTry",
				}
			}
		}, nil)
	}
	return bad
}
