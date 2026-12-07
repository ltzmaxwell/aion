package main

import (
	"fmt"
	"strings"
)

type varInfo struct {
	ty         TypeRef
	mutable    bool
	moved      bool
	movedAt    Span
	lockedMut  bool
	lockedRead bool
	scopedProj bool
}

var strictCapsFlag bool

type Checker struct {
	file       string
	structs    map[string]*StructDecl
	enums      map[string]*EnumDecl
	ifaces     map[string]*InterfaceDecl
	funcs      map[string]*FnDecl
	vars       map[string]*varInfo
	cur        *FnDecl
	strictCaps bool
}

func hasOSMain(f *File) bool {
	for _, fn := range f.Funcs {
		if fn.Name == "main" && !fn.Imported && len(fn.Params) == 1 && fn.Params[0].Type.Name == "OS" {
			return true
		}
	}
	return false
}

// isImpureBuiltin returns true for ambient side-effecting builtins forbidden inside @pure
// functions and strict-capability modules.
func isImpureBuiltin(name string) bool {
	if strings.HasPrefix(name, "file_") || strings.HasPrefix(name, "dir_") ||
		strings.HasPrefix(name, "tcp_") || strings.HasPrefix(name, "time_") ||
		strings.HasPrefix(name, "sleep_") || strings.HasPrefix(name, "thread_") ||
		strings.HasPrefix(name, "mutex_") || strings.HasPrefix(name, "chan_") ||
		strings.HasPrefix(name, "print_") || strings.HasPrefix(name, "args_") ||
		strings.HasPrefix(name, "tensor_save_") || strings.HasPrefix(name, "tensor_load_") ||
		strings.HasPrefix(name, "safetensors_") || strings.HasPrefix(name, "shard_") {
		return true
	}
	return false
}

// checkPureTransitive verifies that a @pure function does not directly or transitively
// invoke any impure ambient builtin or extern "C" function.
func (c *Checker) checkPureTransitive(root *FnDecl) *Diagnostic {
	visited := map[string]bool{}
	var walk func(fn *FnDecl, originSpan Span) *Diagnostic
	walk = func(fn *FnDecl, originSpan Span) *Diagnostic {
		if visited[fn.Name] {
			return nil
		}
		visited[fn.Name] = true
		var found *Diagnostic
		walkCalls(fn.Body, func(ce *CallExpr) {
			if found != nil {
				return
			}
			sp := ce.Span
			if fn != root && originSpan.Line > 0 {
				sp = originSpan
			}
			if isImpureBuiltin(ce.Callee) {
				found = &Diagnostic{
					ErrorCode:     "E106_IMPURE_EFFECT",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("@pure function %q cannot perform side effect via %q", root.Name, ce.Callee),
					SuggestedEdit: "remove the side-effecting call or drop `@pure` from the function signature",
				}
				return
			}
			if callee, ok := c.funcs[ce.Callee]; ok {
				if callee.ExternABI != "" {
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@pure function %q cannot call extern %q function %q", root.Name, callee.ExternABI, callee.Name),
						SuggestedEdit: "move FFI calls out of `@pure` functions",
					}
					return
				}
				if d := walk(callee, sp); d != nil {
					found = d
				}
			}
		})
		return found
	}
	return walk(root, root.Span)
}

func checkFile(f *File) *Diagnostic {
	return checkFileEx(f, strictCapsFlag || hasOSMain(f))
}

func checkFileEx(f *File, strictCaps bool) *Diagnostic {
	c := &Checker{
		file:       f.Path,
		structs:    make(map[string]*StructDecl),
		enums:      make(map[string]*EnumDecl),
		ifaces:     make(map[string]*InterfaceDecl),
		funcs:      make(map[string]*FnDecl),
		strictCaps: strictCaps,
	}
	for _, sd := range f.Structs {
		c.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		c.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		c.ifaces[id.Name] = id
	}
	for _, fn := range f.Funcs {
		c.funcs[fn.Name] = fn
	}
	for _, fn := range f.Funcs {
		if err := c.checkFn(fn); err != nil {
			return err
		}
		if fn.Attr == "pure" && !fn.Imported && fn.ExternABI == "" {
			for _, p := range fn.Params {
				if isCapType(p.Type.Name) {
					return &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          p.Span,
						Message:       fmt.Sprintf("@pure function %q cannot accept capability ticket %q", fn.Name, p.Type.Name),
						SuggestedEdit: "remove the capability parameter or drop `@pure`",
					}
				}
			}
			if err := c.checkPureTransitive(fn); err != nil {
				return err
			}
		}
	}
	if c.strictCaps {
		for _, fn := range f.Funcs {
			if !fn.Imported || fn.ExternABI != "" {
				continue
			}
			var found *Diagnostic
			walkCalls(fn.Body, func(ce *CallExpr) {
				if found != nil {
					return
				}
				if isImpureBuiltin(ce.Callee) {
					ticket := capTicketForBuiltin(ce.Callee)
					found = &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_MISSING",
						File:          c.file,
						Span:          ce.Span,
						Message:       fmt.Sprintf("imported function %q calls ambient side-effect builtin %q without a %s capability ticket", fn.Name, ce.Callee, ticket),
						SuggestedEdit: fmt.Sprintf("update %q to accept a %s capability ticket instead of calling %q", fn.Name, ticket, ce.Callee),
					}
					return
				}
				if callee, ok := c.funcs[ce.Callee]; ok && callee.ExternABI != "" {
					found = &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_MISSING",
						File:          c.file,
						Span:          ce.Span,
						Message:       fmt.Sprintf("imported function %q calls extern %q function %q in strict capability mode", fn.Name, callee.ExternABI, callee.Name),
						SuggestedEdit: "remove ambient FFI calls from strict-capability packages",
					}
				}
			})
			if found != nil {
				return found
			}
		}
	}
	return nil
}

func (c *Checker) checkFn(fn *FnDecl) *Diagnostic {
	if fn.ExternABI != "" || fn.Imported {
		return nil
	}
	c.cur = fn
	c.vars = make(map[string]*varInfo)
	for _, d := range fn.DimParams {
		c.vars[d] = &varInfo{ty: TypeRef{Name: "i64"}}
	}
	for _, p := range fn.Params {
		c.vars[p.Name] = &varInfo{
			ty:      p.Type,
			mutable: p.Mode == ModeMut,
		}
	}
	for _, st := range fn.Body {
		if err := c.checkStmt(st); err != nil {
			return err
		}
	}
	return nil
}

func (c *Checker) findMethod(structName, methName string) *FnDecl {
	if fn, ok := c.funcs[structName+"."+methName]; ok {
		return fn
	}
	if fn, ok := c.funcs["Ref_"+structName+"."+methName]; ok {
		return fn
	}
	return nil
}

func (c *Checker) checkIfaceSatisfied(concrete TypeRef, ifaceName string, sp Span) *Diagnostic {
	id, ok := c.ifaces[ifaceName]
	if !ok {
		return nil
	}
	if concrete.Name == ifaceName || concrete.Name == "nil" {
		return nil
	}
	sn := concrete.Name
	if concrete.Name == "Ref" {
		sn = concrete.DType
	}
	for _, m := range id.Methods {
		mfn := c.findMethod(sn, m.Name)
		if mfn == nil || len(mfn.Params)-1 != len(m.Params) {
			return &Diagnostic{
				ErrorCode:     "E209_MISSING_METHOD",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q does not implement interface %q: missing method %q", sn, ifaceName, m.Name),
				SuggestedEdit: fmt.Sprintf("implement `func (x %s) %s(...)`", sn, m.Name),
			}
		}
	}
	return nil
}

func rootIdent(e Expr) *IdentExpr {
	for {
		switch x := e.(type) {
		case *IdentExpr:
			return x
		case *FieldExpr:
			e = x.X
		case *IndexExpr:
			if x.BaseExpr != nil {
				e = x.BaseExpr
			} else if x.Base != "" {
				return &IdentExpr{Name: x.Base, Span: x.Span}
			} else {
				return nil
			}
		default:
			return nil
		}
	}
}

func (c *Checker) checkNotScopedEscape(ty TypeRef, sp Span, where string) *Diagnostic {
	if ty.Scoped {
		return &Diagnostic{
			ErrorCode:     "E105_SCOPED_ESCAPE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("scoped function value cannot escape via %s", where),
			SuggestedEdit: "use a non-capturing/read-only `func(...)` or keep the callback within its call frame",
		}
	}
	return nil
}

func (c *Checker) mapValType(mapDType string, sp Span) TypeRef {
	colon := strings.IndexByte(mapDType, ':')
	if colon < 0 {
		return TypeRef{Name: "i64", Span: sp}
	}
	v := mapDType[colon+1:]
	if strings.HasPrefix(v, "Ref:") {
		return TypeRef{Name: "Ref", DType: strings.TrimPrefix(v, "Ref:"), Span: sp}
	}
	if strings.HasPrefix(v, "Slice:") {
		return TypeRef{Name: "Slice", DType: strings.TrimPrefix(v, "Slice:"), Span: sp}
	}
	return TypeRef{Name: v, Span: sp}
}

func (c *Checker) collectClosureCaptures(fl *FnLitExpr, outer map[string]*varInfo) []CaptureInfo {
	local := map[string]bool{}
	for _, p := range fl.Params {
		local[p.Name] = true
	}
	used := map[string]bool{}
	mutated := map[string]bool{}

	var scanExpr func(e Expr)
	var scanStmts func(stmts []Stmt)
	scanExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if !local[ex.Name] {
				if _, ok := outer[ex.Name]; ok {
					used[ex.Name] = true
				}
			}
		case *BinaryExpr:
			scanExpr(ex.Left)
			scanExpr(ex.Right)
		case *UnaryExpr:
			scanExpr(ex.X)
		case *FieldExpr:
			scanExpr(ex.X)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				scanExpr(ex.BaseExpr)
			} else if ex.Base != "" && !local[ex.Base] {
				if _, ok := outer[ex.Base]; ok {
					used[ex.Base] = true
				}
			}
			scanExpr(ex.Index)
			for _, r := range ex.Rest {
				scanExpr(r)
			}
		case *SliceExpr:
			if ex.Base != "" && !local[ex.Base] {
				if _, ok := outer[ex.Base]; ok {
					used[ex.Base] = true
				}
			}
			scanExpr(ex.Lo)
			scanExpr(ex.Hi)
		case *StructLitExpr:
			for _, f := range ex.Fields {
				scanExpr(f.Value)
			}
		case *CallExpr:
			if !local[ex.Callee] {
				if _, ok := outer[ex.Callee]; ok {
					used[ex.Callee] = true
				}
			}
			for _, a := range ex.Args {
				if a.Mode == ModeMut {
					if id := rootIdent(a.Expr); id != nil && !local[id.Name] {
						if _, ok := outer[id.Name]; ok {
							used[id.Name] = true
							mutated[id.Name] = true
						}
					}
				}
				scanExpr(a.Expr)
			}
		case *FnLitExpr:
			for _, capInfo := range c.collectClosureCaptures(ex, outer) {
				if !local[capInfo.Name] {
					used[capInfo.Name] = true
					if capInfo.ByRef {
						mutated[capInfo.Name] = true
					}
				}
			}
		}
	}
	scanStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				scanExpr(s.Init)
				local[s.Name] = true
			case *MultiVarDeclStmt:
				scanExpr(s.Init)
				for _, nm := range s.Names {
					local[nm] = true
				}
			case *AssignStmt:
				scanExpr(s.Value)
				if !local[s.Name] {
					if _, ok := outer[s.Name]; ok {
						used[s.Name] = true
						mutated[s.Name] = true
					}
				}
			case *MultiAssignStmt:
				scanExpr(s.Init)
				for _, nm := range s.Names {
					if nm != "_" && !local[nm] {
						if _, ok := outer[nm]; ok {
							used[nm] = true
							mutated[nm] = true
						}
					}
				}
			case *FieldAssignStmt:
				scanExpr(s.Value)
				if !local[s.Base] {
					if _, ok := outer[s.Base]; ok {
						used[s.Base] = true
						mutated[s.Base] = true
					}
				}
			case *IndexAssignStmt:
				scanExpr(s.Index)
				scanExpr(s.Value)
				if !local[s.Base] {
					if _, ok := outer[s.Base]; ok {
						used[s.Base] = true
						mutated[s.Base] = true
					}
				}
			case *ReturnStmt:
				if len(s.Values) > 0 {
					for _, v := range s.Values {
						scanExpr(v)
					}
				} else {
					scanExpr(s.Value)
				}
			case *ExprStmt:
				scanExpr(s.Expr)
			case *IfStmt:
				scanExpr(s.Cond)
				scanStmts(s.Then)
				scanStmts(s.Else)
			case *WhileStmt:
				scanExpr(s.Cond)
				scanStmts(s.Body)
			case *SwitchStmt:
				scanExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						scanExpr(v)
					}
					scanStmts(sc.Body)
				}
			case *MatchStmt:
				scanExpr(s.Expr)
				for _, arm := range s.Arms {
					scanStmts(arm.Body)
				}
			case *RegionStmt:
				scanStmts(s.Body)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt})
			case *WithStmt:
				scanExpr(s.Target)
				local[s.Name] = true
				scanStmts(s.Body)
			}
		}
	}
	scanStmts(fl.Body)
	var names []string
	for nm := range used {
		names = append(names, nm)
	}
	// Deterministic sorted order
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	var caps []CaptureInfo
	for _, nm := range names {
		caps = append(caps, CaptureInfo{Name: nm, Ty: outer[nm].ty, ByRef: mutated[nm]})
	}
	return caps
}

func (c *Checker) checkStmt(st Stmt) *Diagnostic {
	switch s := st.(type) {
	case *VarDeclStmt:
		ty, err := c.checkExpr(s.Init)
		if err != nil {
			return err
		}
		if s.Type != nil {
			if isCapType(s.Type.Name) && ty.Name != s.Type.Name {
				return &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot forge capability %q from value of type %q", s.Type.Name, ty.Name),
					SuggestedEdit: fmt.Sprintf("obtain %q from `main(os OS)` or a caller parameter", s.Type.Name),
				}
			}
			if err := c.checkIfaceSatisfied(ty, s.Type.Name, s.Span); err != nil {
				return err
			}
			ty = *s.Type
		}
		if s.Name != "_" {
			c.vars[s.Name] = &varInfo{ty: ty, mutable: s.Mutable}
		}
		return nil

	case *MultiVarDeclStmt:
		if _, err := c.checkExpr(s.Init); err != nil {
			return err
		}
		ce, ok := s.Init.(*CallExpr)
		if !ok {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: "multi-value declaration requires a function call"}
		}
		fn, ok := c.funcs[ce.Callee]
		if !ok || len(fn.RetTypes) != len(s.Names) {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: fmt.Sprintf("assignment count mismatch: %d variables for %q", len(s.Names), ce.Callee)}
		}
		for i, nm := range s.Names {
			if nm != "_" {
				c.vars[nm] = &varInfo{ty: fn.RetTypes[i], mutable: s.Mutable}
			}
		}
		return nil

	case *MultiAssignStmt:
		if _, err := c.checkExpr(s.Init); err != nil {
			return err
		}
		ce, ok := s.Init.(*CallExpr)
		if !ok {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: "multi-value assignment requires a function call"}
		}
		fn, ok := c.funcs[ce.Callee]
		if !ok || len(fn.RetTypes) != len(s.Names) {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: fmt.Sprintf("assignment count mismatch: %d targets for %q", len(s.Names), ce.Callee)}
		}
		for _, nm := range s.Names {
			if nm == "_" {
				continue
			}
			vi, exists := c.vars[nm]
			if !exists {
				return &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: s.Span,
					Message: fmt.Sprintf("undefined variable %q", nm)}
			}
			if vi.moved {
				return &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: s.Span,
					Message: fmt.Sprintf("variable %q was moved at line %d and cannot be assigned", nm, vi.movedAt.Line)}
			}
			if vi.lockedMut || vi.lockedRead {
				return &Diagnostic{
					ErrorCode:     "E102_MUT_ALIAS",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot assign to %q while projected by an active `with` block", nm),
					SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
				}
			}
			if !vi.mutable {
				return &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: s.Span,
					Message:       fmt.Sprintf("cannot assign to immutable binding %q", nm),
					SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", nm)}
			}
		}
		return nil

	case *AssignStmt:
		if s.Name == "_" {
			_, err := c.checkExpr(s.Value)
			return err
		}
		vi, ok := c.vars[s.Name]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("undefined variable %q", s.Name),
			}
		}
		if vi.moved {
			return &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("variable %q was moved at line %d and cannot be assigned", s.Name, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("pass `borrow %s` instead of `sink %s`", s.Name, s.Name),
			}
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign to %q while projected by an active `with` block", s.Name),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign to immutable binding %q", s.Name),
				SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", s.Name),
			}
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		return c.checkIfaceSatisfied(vty, vi.ty.Name, s.Span)

	case *FieldAssignStmt:
		vi, ok := c.vars[s.Base]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("undefined variable %q", s.Base),
			}
		}
		if vi.moved {
			return &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("variable %q was moved at line %d and cannot be mutated", s.Base, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("borrow %s instead of moving it", s.Base),
			}
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot mutate field %q of %q while projected by an active `with` block", s.Field, s.Base),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign field %q on immutable binding %q", s.Field, s.Base),
				SuggestedEdit: fmt.Sprintf("pass `mut %s` or declare it with `var`", s.Base),
			}
		}
		structName := vi.ty.Name
		if vi.ty.Name == "Ref" {
			structName = vi.ty.DType
		}
		sd, ok := c.structs[structName]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("type %q is not a struct", vi.ty.Name),
			}
		}
		found := false
		var fldType TypeRef
		for _, fld := range sd.Fields {
			if fld.Name == s.Field {
				found = true
				fldType = fld.Type
				break
			}
		}
		if !found {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, s.Field),
			}
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "field assignment"); err != nil {
			return err
		}
		return c.checkIfaceSatisfied(vty, fldType.Name, s.Span)

	case *IndexAssignStmt:
		vi, err := c.indexableVar(s.Base, s.Span, true)
		if err != nil {
			return err
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot mutate elements of %q while projected by an active `with` block", s.Base),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot store into elements of immutable binding %q", s.Base),
				SuggestedEdit: fmt.Sprintf("pass `mut %s` or declare it with `var`", s.Base),
			}
		}
		if vi.ty.Name == "Tensor" {
			if err := c.checkIndices(vi, s.Index, s.Rest, s.Span); err != nil {
				return err
			}
		} else {
			if _, err := c.checkExpr(s.Index); err != nil {
				return err
			}
		}
		_, err = c.checkExpr(s.Value)
		return err

	case *MatchStmt:
		sty, err := c.checkExpr(s.Expr)
		if err != nil {
			return err
		}
		ed, ok := c.enums[sty.Name]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("match scrutinee has non-enum type %q", sty.Name),
			}
		}
		variants := make(map[string]EnumVariant, len(ed.Variants))
		for _, v := range ed.Variants {
			variants[v.Name] = v
		}
		covered := make(map[string]bool)
		hasWild := false
		for _, arm := range s.Arms {
			saved := make(map[string]*varInfo, len(c.vars))
			for k, v := range c.vars {
				saved[k] = v
			}
			if arm.Wildcard {
				hasWild = true
			} else {
				v, ok := variants[arm.Variant]
				if !ok {
					return &Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      arm.Span,
						Message:   fmt.Sprintf("enum %q has no variant %q", ed.Name, arm.Variant),
					}
				}
				covered[arm.Variant] = true
				if arm.Binding != "" {
					if !v.HasType {
						return &Diagnostic{
							ErrorCode: "E200_TYPE_ERROR",
							File:      c.file,
							Span:      arm.Span,
							Message:   fmt.Sprintf("unit variant %s.%s has no payload to bind", ed.Name, v.Name),
						}
					}
					c.vars[arm.Binding] = &varInfo{ty: v.Type, mutable: false}
				}
			}
			for _, b := range arm.Body {
				if err := c.checkStmt(b); err != nil {
					c.vars = saved
					return err
				}
			}
			c.vars = saved
		}
		if !hasWild {
			var missing []string
			for _, v := range ed.Variants {
				if !covered[v.Name] {
					missing = append(missing, v.Name)
				}
			}
			if len(missing) > 0 {
				return &Diagnostic{
					ErrorCode:     "E208_NON_EXHAUSTIVE_MATCH",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("non-exhaustive match on enum %q: missing variant(s) %s", ed.Name, strings.Join(missing, ", ")),
					SuggestedEdit: fmt.Sprintf("add arm(s) for %s or a `_ => { ... }` wildcard", strings.Join(missing, ", ")),
				}
			}
		}
		return nil

	case *ReturnStmt:
		if len(s.Values) > 0 {
			for i, v := range s.Values {
				vty, err := c.checkExpr(v)
				if err != nil {
					return err
				}
				if err := c.checkNotScopedEscape(vty, s.Span, "return"); err != nil {
					return err
				}
				if i < len(c.cur.RetTypes) {
					if err := c.checkIfaceSatisfied(vty, c.cur.RetTypes[i].Name, s.Span); err != nil {
						return err
					}
				}
			}
			return nil
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "return"); err != nil {
			return err
		}
		return c.checkIfaceSatisfied(vty, c.cur.RetType.Name, s.Span)

	case *SwitchStmt:
		if s.Expr != nil {
			if _, err := c.checkExpr(s.Expr); err != nil {
				return err
			}
		}
		for _, sc := range s.Cases {
			for _, v := range sc.Values {
				if _, err := c.checkExpr(v); err != nil {
					return err
				}
			}
			saved := make(map[string]*varInfo, len(c.vars))
			for k, v := range c.vars {
				saved[k] = v
			}
			for _, b := range sc.Body {
				if err := c.checkStmt(b); err != nil {
					c.vars = saved
					return err
				}
			}
			c.vars = saved
		}
		return nil

	case *IfStmt:
		if _, err := c.checkExpr(s.Cond); err != nil {
			return err
		}
		for _, b := range s.Then {
			if err := c.checkStmt(b); err != nil {
				return err
			}
		}
		for _, b := range s.Else {
			if err := c.checkStmt(b); err != nil {
				return err
			}
		}
		return nil

	case *WhileStmt:
		if _, err := c.checkExpr(s.Cond); err != nil {
			return err
		}
		for _, inv := range s.Invariants {
			if _, err := c.checkExpr(inv.Expr); err != nil {
				return err
			}
		}
		for _, b := range s.Body {
			if err := c.checkStmt(b); err != nil {
				return err
			}
		}
		return nil

	case *BreakStmt, *ContinueStmt:
		return nil

	case *DeferStmt:
		return c.checkStmt(s.Stmt)

	case *RegionStmt:
		for _, b := range s.Body {
			if err := c.checkStmt(b); err != nil {
				return err
			}
		}
		return nil

	case *WithStmt:
		targetTy, err := c.checkExpr(s.Target)
		if err != nil {
			return err
		}
		root := ""
		if rid := rootIdent(s.Target); rid != nil {
			root = rid.Name
		}
		var rootVar *varInfo
		if root != "" {
			rootVar = c.vars[root]
		}
		if s.IsMut {
			switch s.Target.(type) {
			case *IdentExpr, *FieldExpr, *IndexExpr:
			default:
				return &Diagnostic{
					ErrorCode:     "E103_IMMUTABLE_MUT",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("`with mut %s` requires an addressable lvalue target (variable, field, or slice element)", s.Name),
					SuggestedEdit: "project a mutable variable, struct field, or slice element `items[i]`",
				}
			}
			if rootVar == nil || !rootVar.mutable {
				return &Diagnostic{
					ErrorCode:     "E103_IMMUTABLE_MUT",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot create mutable projection `with mut %s` from immutable binding %q", s.Name, root),
					SuggestedEdit: fmt.Sprintf("declare %q with `var` or pass it as `mut`", root),
				}
			}
		}
		prevLockedMut := false
		prevLockedRead := false
		if rootVar != nil {
			prevLockedMut = rootVar.lockedMut
			prevLockedRead = rootVar.lockedRead
			if s.IsMut {
				if rootVar.lockedMut || rootVar.lockedRead {
					return &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("cannot mutably project %q while already projected by an outer `with` block", root),
						SuggestedEdit: "finish the outer `with` block before taking another mutable projection",
					}
				}
				rootVar.lockedMut = true
			} else {
				if rootVar.lockedMut {
					return &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("cannot project %q while mutably projected by an outer `with mut` block", root),
						SuggestedEdit: "read through the active `with mut` projection instead",
					}
				}
				rootVar.lockedRead = true
			}
		}
		prevBinding, hadPrev := c.vars[s.Name]
		c.vars[s.Name] = &varInfo{ty: targetTy, mutable: s.IsMut, scopedProj: true}
		var bodyErr *Diagnostic
		for _, b := range s.Body {
			if err := c.checkStmt(b); err != nil {
				bodyErr = err
				break
			}
		}
		if hadPrev {
			c.vars[s.Name] = prevBinding
		} else {
			delete(c.vars, s.Name)
		}
		if rootVar != nil {
			rootVar.lockedMut = prevLockedMut
			rootVar.lockedRead = prevLockedRead
		}
		return bodyErr

	case *ExprStmt:
		_, err := c.checkExpr(s.Expr)
		return err
	}
	return nil
}

func (c *Checker) checkExpr(e Expr) (TypeRef, *Diagnostic) {
	switch ex := e.(type) {
	case *IntLitExpr:
		return TypeRef{Name: "i64", Span: ex.Span}, nil

	case *FloatLitExpr:
		return TypeRef{Name: "f32", Span: ex.Span}, nil

	case *BoolLitExpr:
		return TypeRef{Name: "bool", Span: ex.Span}, nil

	case *NilLitExpr:
		return TypeRef{Name: "nil", Span: ex.Span}, nil

	case *StrLitExpr:
		return TypeRef{Name: "str", Span: ex.Span}, nil

	case *UnaryExpr:
		ty, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		if ex.Op == "!" {
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		}
		return ty, nil

	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, ok2 := c.enums[id.Name]; ok2 {
				for _, v := range ed.Variants {
					if v.Name == ex.Field {
						if v.HasType {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E200_TYPE_ERROR",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("enum variant %s.%s requires a payload argument", ed.Name, v.Name),
							}
						}
						return TypeRef{Name: ed.Name, Span: ex.Span}, nil
					}
				}
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      ex.Span,
					Message:   fmt.Sprintf("enum %q has no variant %q", ed.Name, ex.Field),
				}
			}
		}
		ty, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		sn := ty.Name
		if ty.Name == "Ref" {
			sn = ty.DType
		}
		sd, ok := c.structs[sn]
		if !ok {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("cannot access field %q on non-struct type %q", ex.Field, ty.Name),
			}
		}
		for _, fld := range sd.Fields {
			if fld.Name == ex.Field {
				return fld.Type, nil
			}
		}
		return TypeRef{}, &Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      c.file,
			Span:      ex.Span,
			Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, ex.Field),
		}

	case *StructLitExpr:
		if isCapType(ex.TypeName) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_FORGE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot forge capability ticket %q via struct literal", ex.TypeName),
				SuggestedEdit: fmt.Sprintf("accept %q as a parameter derived from `main(os OS)`", ex.TypeName),
			}
		}
		sd, ok := c.structs[ex.TypeName]
		if !ok {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("unknown struct type %q", ex.TypeName),
			}
		}
		fieldSet := make(map[string]*StructField, len(sd.Fields))
		for idx := range sd.Fields {
			fieldSet[sd.Fields[idx].Name] = &sd.Fields[idx]
		}
		provided := make(map[string]bool, len(ex.Fields))
		for i, fld := range ex.Fields {
			var df *StructField
			if fld.Name != "" {
				var exists bool
				df, exists = fieldSet[fld.Name]
				if !exists {
					return TypeRef{}, &Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      fld.Span,
						Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, fld.Name),
					}
				}
			} else if i >= len(sd.Fields) {
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      fld.Span,
					Message:   fmt.Sprintf("too many positional fields for struct %q", sd.Name),
				}
			} else {
				df = &sd.Fields[i]
			}
			provided[df.Name] = true
			ft, err := c.checkExpr(fld.Value)
			if err != nil {
				return TypeRef{}, err
			}
			if isCapType(df.Type.Name) && ft.Name != df.Type.Name {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          fld.Span,
					Message:       fmt.Sprintf("cannot initialize capability field %s.%s (%s) from %q", sd.Name, df.Name, df.Type.Name, ft.Name),
					SuggestedEdit: fmt.Sprintf("pass a valid %s capability ticket", df.Type.Name),
				}
			}
			if err := c.checkNotScopedEscape(ft, fld.Span, "struct literal"); err != nil {
				return TypeRef{}, err
			}
		}
		for _, df := range sd.Fields {
			if isCapType(df.Type.Name) && !provided[df.Name] {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot omit capability field %s.%s (%s) in struct literal (zero-init forging is forbidden)", sd.Name, df.Name, df.Type.Name),
					SuggestedEdit: fmt.Sprintf("provide an explicit %s capability ticket for field %q", df.Type.Name, df.Name),
				}
			}
		}
		return TypeRef{Name: ex.TypeName, Span: ex.Span}, nil

	case *FnLitExpr:
		caps := c.collectClosureCaptures(ex, c.vars)
		ex.Captures = caps
		for _, capInfo := range caps {
			if outerVi, ok := c.vars[capInfo.Name]; ok && outerVi.scopedProj {
				if !ex.Scoped {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E105_SCOPED_ESCAPE",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("scoped projection %q cannot be captured by an escaping closure", capInfo.Name),
						SuggestedEdit: "copy the value out of the projection or use a `scoped func`",
					}
				}
				ex.Scoped = true
			}
			if capInfo.ByRef || capInfo.Ty.Scoped {
				ex.Scoped = true
			}
		}
		savedVars := c.vars
		savedCur := c.cur
		innerVars := make(map[string]*varInfo)
		for _, capInfo := range caps {
			innerVars[capInfo.Name] = &varInfo{ty: capInfo.Ty, mutable: capInfo.ByRef}
		}
		var ptypes []TypeRef
		for _, p := range ex.Params {
			innerVars[p.Name] = &varInfo{ty: p.Type, mutable: p.Mode == ModeMut}
			ptypes = append(ptypes, p.Type)
		}
		c.vars = innerVars
		c.cur = &FnDecl{Name: "<closure>", Params: ex.Params, RetType: ex.RetType, Pkg: savedCur.Pkg}
		for _, st := range ex.Body {
			if err := c.checkStmt(st); err != nil {
				c.vars = savedVars
				c.cur = savedCur
				return TypeRef{}, err
			}
		}
		c.vars = savedVars
		c.cur = savedCur
		rt := ex.RetType
		return TypeRef{Name: "Func", Scoped: ex.Scoped, FnParams: ptypes, FnRet: &rt, Span: ex.Span}, nil

	case *SliceExpr:
		vi, ok := c.vars[ex.Base]
		if !ok {
			return TypeRef{}, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("undefined variable %q", ex.Base)}
		}
		if vi.moved {
			return TypeRef{}, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("use of moved variable %q", ex.Base)}
		}
		if vi.ty.Name != "Slice" && vi.ty.Name != "str" {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("cannot slice %q of type %s", ex.Base, vi.ty.Name)}
		}
		if ex.Lo != nil {
			if _, err := c.checkExpr(ex.Lo); err != nil {
				return TypeRef{}, err
			}
		}
		if ex.Hi != nil {
			if _, err := c.checkExpr(ex.Hi); err != nil {
				return TypeRef{}, err
			}
		}
		if vi.lockedMut {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot slice %q while mutably projected by an active `with mut` block", ex.Base),
				SuggestedEdit: "access it through the `with mut` projection variable instead",
			}
		}
		return vi.ty, nil

	case *IndexExpr:
		if ex.BaseExpr != nil {
			bty, err := c.checkExpr(ex.BaseExpr)
			if err != nil {
				return TypeRef{}, err
			}
			if _, err := c.checkExpr(ex.Index); err != nil {
				return TypeRef{}, err
			}
			if bty.Name == "str" {
				return TypeRef{Name: "i64", Span: ex.Span}, nil
			}
			if bty.Name == "Slice" {
				if bty.DType == "u8" || bty.DType == "i32" {
					return TypeRef{Name: "i64", Span: ex.Span}, nil
				}
				if strings.HasPrefix(bty.DType, "Ref:") {
					return TypeRef{Name: "Ref", DType: strings.TrimPrefix(bty.DType, "Ref:"), Span: ex.Span}, nil
				}
				return TypeRef{Name: bty.DType, Span: ex.Span}, nil
			}
			return TypeRef{}, &Diagnostic{ErrorCode: "E205_NOT_A_TENSOR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("cannot index value of type %s", bty.Name)}
		}
		vi, err := c.indexableVar(ex.Base, ex.Span, false)
		if err != nil {
			return TypeRef{}, err
		}
		if vi.ty.Name == "Tensor" {
			if err := c.checkIndices(vi, ex.Index, ex.Rest, ex.Span); err != nil {
				return TypeRef{}, err
			}
			if vi.ty.DType == "bf16" { // autocast: bf16 storage reads as f32
				return TypeRef{Name: "f32", Span: ex.Span}, nil
			}
			if vi.ty.DType == "i32" { // integer token ids read as i64 (usable as indices)
				return TypeRef{Name: "i64", Span: ex.Span}, nil
			}
			return TypeRef{Name: vi.ty.DType, Span: ex.Span}, nil
		}
		if _, err := c.checkExpr(ex.Index); err != nil {
			return TypeRef{}, err
		}
		if vi.ty.Name == "str" {
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		if vi.ty.DType == "u8" || vi.ty.DType == "i32" {
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		if strings.HasPrefix(vi.ty.DType, "Ref:") {
			return TypeRef{Name: "Ref", DType: strings.TrimPrefix(vi.ty.DType, "Ref:"), Span: ex.Span}, nil
		}
		return TypeRef{Name: vi.ty.DType, Span: ex.Span}, nil

	case *IdentExpr:
		vi, ok := c.vars[ex.Name]
		if !ok {
			if fn, ok2 := c.funcs[ex.Name]; ok2 {
				var ptypes []TypeRef
				for _, p := range fn.Params {
					ptypes = append(ptypes, p.Type)
				}
				rt := fn.RetType
				return TypeRef{Name: "Func", Scoped: false, FnParams: ptypes, FnRet: &rt, Span: ex.Span}, nil
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("undefined variable %q", ex.Name),
			}
		}
		if vi.moved {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("use of moved variable %q (moved by `sink` at line %d)", ex.Name, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("use `borrow %s` instead of `sink %s`", ex.Name, ex.Name),
			}
		}
		if vi.lockedMut {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot access %q while mutably projected by an active `with mut` block", ex.Name),
				SuggestedEdit: "access it through the `with mut` projection variable instead",
			}
		}
		return vi.ty, nil

	case *BinaryExpr:
		lt, err := c.checkExpr(ex.Left)
		if err != nil {
			return TypeRef{}, err
		}
		if _, err := c.checkExpr(ex.Right); err != nil {
			return TypeRef{}, err
		}
		return lt, nil

	case *CallExpr:
		// Resolve Go/Gno-style struct method calls: `a.deposit(150)` -> `Vault.deposit(mut a, 150)`.
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			if _, isFn := c.funcs[ex.Callee]; !isFn {
				recvName := ex.Callee[:dot]
				methName := ex.Callee[dot+1:]
				if _, isEnum := c.enums[recvName]; !isEnum {
					if vi, ok := c.vars[recvName]; ok {
						if vi.moved {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E101_USE_AFTER_MOVE",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("use of moved variable %q in method call %s", recvName, methName),
							}
						}
						if isCapType(vi.ty.Name) {
							if c.cur != nil && c.cur.Attr == "pure" {
								return TypeRef{}, &Diagnostic{
									ErrorCode:     "E106_IMPURE_EFFECT",
									File:          c.file,
									Span:          ex.Span,
									Message:       fmt.Sprintf("@pure function %q cannot invoke capability method %s.%s", c.cur.Name, vi.ty.Name, methName),
									SuggestedEdit: "remove the capability call or drop `@pure`",
								}
							}
							spec, okCap := capMethodLookup(vi.ty.Name, methName, ex.Span)
							if !okCap {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("capability %q has no method %q", vi.ty.Name, methName),
								}
							}
							if len(ex.Args) != spec.nArgs {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("capability method %s.%s expects %d argument(s), got %d", vi.ty.Name, methName, spec.nArgs, len(ex.Args)),
								}
							}
							for _, a := range ex.Args {
								aty, err := c.checkExpr(a.Expr)
								if err != nil {
									return TypeRef{}, err
								}
								if vi.ty.Name == "Spawn" && methName == "run" {
									if err := c.checkNotScopedEscape(aty, a.Span, "Spawn.run"); err != nil {
										return TypeRef{}, err
									}
								}
							}
							return spec.ret, nil
						}
						if iface, isIface := c.ifaces[vi.ty.Name]; isIface {
							var im *IfaceMethod
							for idx := range iface.Methods {
								if iface.Methods[idx].Name == methName {
									im = &iface.Methods[idx]
									break
								}
							}
							if im == nil {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("interface %q has no method %q", iface.Name, methName),
								}
							}
							if len(ex.Args) != len(im.Params) {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("method %s.%s expects %d arguments, got %d", iface.Name, methName, len(im.Params), len(ex.Args)),
								}
							}
							for ai, a := range ex.Args {
								aty, err := c.checkExpr(a.Expr)
								if err != nil {
									return TypeRef{}, err
								}
								if err := c.checkIfaceSatisfied(aty, im.Params[ai].Type.Name, a.Span); err != nil {
									return TypeRef{}, err
								}
							}
							return im.RetType, nil
						}
						targetName := vi.ty.Name + "." + methName
						if vi.ty.Name == "Ref" {
							targetName = "Ref_" + vi.ty.DType + "." + methName
						}
						mfn, ok2 := c.funcs[targetName]
						if !ok2 && vi.ty.Name == "Ref" {
							targetName = vi.ty.DType + "." + methName
							mfn, ok2 = c.funcs[targetName]
						}
						if !ok2 {
							// Also search package-qualified imported methods `<pkg>.<Type>.<method>`.
							suffix := "." + targetName
							for fnName, cand := range c.funcs {
								if cand.Recv != nil && strings.HasSuffix(fnName, suffix) {
									mfn = cand
									targetName = fnName
									ok2 = true
									break
								}
							}
						}
						if !ok2 {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E200_TYPE_ERROR",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("type %q has no method %q", vi.ty.Name, methName),
							}
						}
						if mfn.Params[0].Mode == ModeMut && !vi.mutable {
							return TypeRef{}, &Diagnostic{
								ErrorCode:     "E103_IMMUTABLE_MUT",
								File:          c.file,
								Span:          ex.Span,
								Message:       fmt.Sprintf("cannot call mut method %q on immutable binding %q", methName, recvName),
								SuggestedEdit: fmt.Sprintf("declare %q with `var` or pass `mut %s`", recvName, recvName),
							}
						}
						ex.Callee = targetName
						ex.Args = append([]CallArg{{
							Mode: mfn.Params[0].Mode,
							Expr: &IdentExpr{Name: recvName, Span: ex.Span},
							Span: ex.Span,
						}}, ex.Args...)
					}
				}
			}
		}

		// Check aliasing across arguments in the same call
		mutBorrowed := make(map[string]Span)
		anyBorrowed := make(map[string]Span)
		argTypes := make([]TypeRef, 0, len(ex.Args))

		args := ex.Args
		var gradTarget *FnDecl
		var vjpTarget *FnDecl
		vjpNWrt := 0
		if ex.Callee == "grad_x" {
			fn, err := c.gradTarget(ex)
			if err != nil {
				return TypeRef{}, err
			}
			gradTarget = fn
			args = args[1:]
		} else if ex.Callee == "value_and_grads" {
			fn, nWrt, err := c.vjpTarget(ex)
			if err != nil {
				return TypeRef{}, err
			}
			vjpTarget = fn
			vjpNWrt = nWrt
			args = args[2:]
		}

		for _, arg := range args {
			if id, ok := arg.Expr.(*IdentExpr); ok {
				if arg.Mode == ModeMut {
					if prev, exists := mutBorrowed[id.Name]; exists {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E102_MUT_ALIAS",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("cannot pass `mut %s` twice in the same call (first mutable borrow at col %d)", id.Name, prev.Col),
							SuggestedEdit: fmt.Sprintf("pass distinct variables or use `borrow %s`", id.Name),
						}
					}
					if vi, ok := c.vars[id.Name]; ok && (vi.lockedMut || vi.lockedRead) {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E102_MUT_ALIAS",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("cannot mutably borrow %q while projected by an active `with` block", id.Name),
							SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
						}
					}
					if prev, exists := anyBorrowed[id.Name]; exists {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E102_MUT_ALIAS",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("cannot mutably borrow %q while already borrowed at col %d", id.Name, prev.Col),
							SuggestedEdit: "separate reads from mutable borrows",
						}
					}
					mutBorrowed[id.Name] = arg.Span
					anyBorrowed[id.Name] = arg.Span
				} else if arg.Mode == ModeBorrow || arg.Mode == ModeValue {
					if prev, exists := mutBorrowed[id.Name]; exists {
						return TypeRef{}, &Diagnostic{
							ErrorCode: "E102_MUT_ALIAS",
							File:      c.file,
							Span:      arg.Span,
							Message:   fmt.Sprintf("cannot borrow %q while mutably borrowed at col %d", id.Name, prev.Col),
						}
					}
					anyBorrowed[id.Name] = arg.Span
				}
			}

			ty, err := c.checkExpr(arg.Expr)
			if err != nil {
				return TypeRef{}, err
			}
			argTypes = append(argTypes, ty)

			// Apply move semantics for `sink`
			if arg.Mode == ModeSink {
				if id, ok := arg.Expr.(*IdentExpr); ok {
					if vi, exists := c.vars[id.Name]; exists {
						vi.moved = true
						vi.movedAt = arg.Span
					}
				}
			}
		}

		// Builtin compile-time tensor shape check for matmul(a, b)
		if ex.Callee == "matmul" {
			return c.checkMatmul(ex.Span, argTypes)
		}

		if gradTarget != nil {
			return gradTarget.Params[0].Type, nil
		}
		if vjpTarget != nil {
			nP := len(vjpTarget.Params)
			for i := 0; i < nP; i++ {
				at := argTypes[i]
				pt := vjpTarget.Params[i].Type
				if at.Name == "Tensor" && pt.Name == "Tensor" && at.DType != "" && pt.DType != "" && at.DType != pt.DType {
					return TypeRef{}, &Diagnostic{ErrorCode: "E207_DTYPE_MISMATCH", File: c.file, Span: args[i].Span,
						Message: fmt.Sprintf("argument %d of %s is Tensor[%s, ...] but parameter %q expects Tensor[%s, ...]", i+1, vjpTarget.Name, at.DType, vjpTarget.Params[i].Name, pt.DType)}
				}
			}
			for i := 0; i < vjpNWrt; i++ {
				ga := args[nP+i]
				gt := argTypes[nP+i]
				if ga.Mode != ModeMut {
					return TypeRef{}, &Diagnostic{ErrorCode: "E300_AD_TARGET", File: c.file, Span: ga.Span,
						Message: fmt.Sprintf("value_and_grads gradient output %d must be passed with `mut`", i+1)}
				}
				if id, ok := ga.Expr.(*IdentExpr); ok {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: ga.Span,
							Message: fmt.Sprintf("cannot write gradient into immutable binding %q", id.Name)}
					}
				}
				if gt.Name != "Tensor" {
					return TypeRef{}, &Diagnostic{ErrorCode: "E300_AD_TARGET", File: c.file, Span: ga.Span,
						Message: fmt.Sprintf("value_and_grads gradient output %d must be Tensor[f32, ...]", i+1)}
				}
				if gt.DType != "" && gt.DType != "f32" {
					return TypeRef{}, &Diagnostic{ErrorCode: "E207_DTYPE_MISMATCH", File: c.file, Span: ga.Span,
						Message: fmt.Sprintf("value_and_grads gradient output %d is Tensor[%s, ...], expected Tensor[f32, ...]", i+1, gt.DType)}
				}
			}
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		}
		if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
			if ed, ok := c.enums[ex.Callee[:idx]]; ok {
				vName := ex.Callee[idx+1:]
				for _, v := range ed.Variants {
					if v.Name == vName {
						if !v.HasType {
							return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
								Message: fmt.Sprintf("unit variant %s.%s takes no arguments", ed.Name, v.Name)}
						}
						if len(args) != 1 {
							return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
								Message: fmt.Sprintf("enum variant %s.%s expects 1 payload argument, got %d", ed.Name, v.Name, len(args))}
						}
						return TypeRef{Name: ed.Name, Span: ex.Span}, nil
					}
				}
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("enum %q has no variant %q", ed.Name, vName)}
			}
		}
		if fn, ok := c.funcs[ex.Callee]; ok {
			if c.strictCaps && fn.ExternABI != "" {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ambient extern %q call %q is forbidden in strict capability mode", fn.ExternABI, fn.Name),
					SuggestedEdit: "use capability tickets instead of ambient FFI in strict capability mode",
				}
			}
			if err := c.mutBoundary(fn, args); err != nil {
				return TypeRef{}, err
			}
			for i, at := range argTypes {
				if i >= len(fn.Params) {
					break
				}
				pt := fn.Params[i].Type
				if isCapType(pt.Name) && at.Name != pt.Name {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_FORGE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("argument %d of %s requires capability ticket %q, got %q", i+1, fn.Name, pt.Name, at.Name),
						SuggestedEdit: fmt.Sprintf("pass a valid %q capability ticket derived from `main(os OS)`", pt.Name),
					}
				}
				if at.Name == "Tensor" && pt.Name == "Tensor" && at.DType != "" && pt.DType != "" && at.DType != pt.DType {
					return TypeRef{}, &Diagnostic{ErrorCode: "E207_DTYPE_MISMATCH", File: c.file, Span: args[i].Span,
						Message:       fmt.Sprintf("argument %d of %s is Tensor[%s, ...] but parameter %q expects Tensor[%s, ...]", i+1, fn.Name, at.DType, fn.Params[i].Name, pt.DType),
						SuggestedEdit: fmt.Sprintf("convert the tensor to %s first or change the parameter dtype", pt.DType)}
				}
				if err := c.checkIfaceSatisfied(at, pt.Name, args[i].Span); err != nil {
					return TypeRef{}, err
				}
				if at.Scoped && !pt.Scoped {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E105_SCOPED_ESCAPE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("cannot pass scoped function value to non-scoped parameter %q of %s", fn.Params[i].Name, fn.Name),
						SuggestedEdit: fmt.Sprintf("declare parameter %q as `scoped func(...)`", fn.Params[i].Name),
					}
				}
			}
			return fn.RetType, nil
		}
		if vi, ok := c.vars[ex.Callee]; ok && vi.ty.Name == "Func" {
			if len(argTypes) != len(vi.ty.FnParams) {
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      ex.Span,
					Message:   fmt.Sprintf("function value %q expects %d arguments, got %d", ex.Callee, len(vi.ty.FnParams), len(argTypes)),
				}
			}
			for i, at := range argTypes {
				if at.Scoped && !vi.ty.FnParams[i].Scoped {
					return TypeRef{}, c.checkNotScopedEscape(at, args[i].Span, "non-scoped function call")
				}
			}
			if vi.ty.FnRet != nil {
				return *vi.ty.FnRet, nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			return TypeRef{Name: "Slice", DType: strings.TrimPrefix(ex.Callee, "make_slice_"), Span: ex.Span}, nil
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			return TypeRef{Name: "Map", DType: strings.TrimPrefix(ex.Callee, "make_map:"), Span: ex.Span}, nil
		}
		if c.strictCaps && isImpureBuiltin(ex.Callee) {
			ticket := capTicketForBuiltin(ex.Callee)
			fnName := "this function"
			if c.cur != nil && c.cur.Name != "" {
				fnName = c.cur.Name
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_MISSING",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("ambient side-effect builtin %q is forbidden in strict capability mode (requires %s ticket)", ex.Callee, ticket),
				SuggestedEdit: fmt.Sprintf("accept a %s capability parameter in %s instead of calling ambient %q", ticket, fnName, ex.Callee),
			}
		}
		switch ex.Callee {
		case "new":
			if len(argTypes) != 1 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "new(...) expects 1 struct literal argument"}
			}
			return TypeRef{Name: "Ref", DType: argTypes[0].Name, Span: ex.Span}, nil
		case "is_nil":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "str_cmp":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "args_get", "str_concat", "str_slice", "i64_to_str", "bytes_to_str", "sha256_hex", "ed25519_pubkey", "ed25519_sign", "tcp_read", "file_read_text", "chan_recv_str":
			return TypeRef{Name: "str", Span: ex.Span}, nil
		case "thread_spawn":
			if len(argTypes) >= 1 {
				if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, "thread_spawn"); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "ed25519_verify", "proof_assert":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "make_map_str_i64":
			return TypeRef{Name: "Map", DType: "str:i64", Span: ex.Span}, nil
		case "make_map_str_str":
			return TypeRef{Name: "Map", DType: "str:str", Span: ex.Span}, nil
		case "map_set", "map_del":
			if len(args) >= 1 {
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
							Message: fmt.Sprintf("cannot mutate immutable map %q", id.Name)}
					}
				}
			}
			if ex.Callee == "map_set" && len(argTypes) >= 3 {
				if err := c.checkNotScopedEscape(argTypes[2], args[2].Span, "map_set"); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_get":
			if len(argTypes) >= 1 && argTypes[0].Name == "Map" {
				return c.mapValType(argTypes[0].DType, ex.Span), nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_keys":
			if len(argTypes) >= 1 && argTypes[0].Name == "Map" && strings.HasPrefix(argTypes[0].DType, "i64:") {
				return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
			}
			return TypeRef{Name: "Slice", DType: "str", Span: ex.Span}, nil
		case "map_has":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "make_slice_u8", "slice_u8", "str_to_bytes", "file_pread":
			return TypeRef{Name: "Slice", DType: "u8", Span: ex.Span}, nil
		case "make_slice_i64", "slice_i64":
			return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
		case "make_slice_f32", "slice_f32":
			return TypeRef{Name: "Slice", DType: "f32", Span: ex.Span}, nil
		case "make_slice_str", "slice_str", "dir_list":
			return TypeRef{Name: "Slice", DType: "str", Span: ex.Span}, nil
		case "append":
			if len(argTypes) >= 2 {
				if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "append"); err != nil {
					return TypeRef{}, err
				}
			}
			if len(argTypes) >= 2 && argTypes[0].Name == "Slice" {
				if err := c.checkIfaceSatisfied(argTypes[1], argTypes[0].DType, args[1].Span); err != nil {
					return TypeRef{}, err
				}
			}
			if len(argTypes) >= 1 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
		case "push":
			if len(args) >= 1 {
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
							Message: fmt.Sprintf("cannot push into immutable slice %q", id.Name)}
					}
				}
			}
			if len(argTypes) >= 2 {
				if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "push"); err != nil {
					return TypeRef{}, err
				}
			}
			if len(argTypes) >= 2 && argTypes[0].Name == "Slice" {
				if err := c.checkIfaceSatisfied(argTypes[1], argTypes[0].DType, args[1].Span); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "tensor_zeros_i32", "shard_load_u16", "file_read_bytes":
			return TypeRef{Name: "Tensor", DType: "i32", Span: ex.Span}, nil
		case "tensor_f32", "tensor_zeros_f32", "tensor_load_f32", "tensor_to_f32", "safetensors_load_f32":
			return TypeRef{Name: "Tensor", DType: "f32", Span: ex.Span}, nil
		case "tensor_to_bf16":
			return TypeRef{Name: "Tensor", DType: "bf16", Span: ex.Span}, nil
		case "matmul_f32": // (borrow a, borrow b, M, K, N): row-major [M,K] x [K,N]
			if len(argTypes) != 5 || argTypes[0].Name != "Tensor" || argTypes[1].Name != "Tensor" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E204_SHAPE_MISMATCH", File: c.file, Span: ex.Span,
					Message: "matmul_f32 expects (Tensor, Tensor, M, K, N)"}
			}
			return TypeRef{Name: "Tensor", DType: "f32", Span: ex.Span}, nil
		case "rsqrt", "sqrt", "exp", "log", "cos", "sin":
			if len(argTypes) == 1 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		case "pow":
			if len(argTypes) == 2 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		case "f32", "f64", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
			return TypeRef{Name: ex.Callee, Span: ex.Span}, nil
		case "f64_from_bits", "str_to_f64", "f64_nan", "f64_inf":
			return TypeRef{Name: "f64", Span: ex.Span}, nil
		case "f64_to_str":
			return TypeRef{Name: "str", Span: ex.Span}, nil
		case "f64_is_nan", "f64_is_inf":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "f64_to_bits", "print_f64", "wrap_add", "wrap_sub", "wrap_mul":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		return TypeRef{Name: "i64", Span: ex.Span}, nil
	}
	return TypeRef{}, nil
}

// indexableVar resolves a live Tensor, Slice, or (for reads) str binding used with x[i].
func (c *Checker) indexableVar(name string, sp Span, write bool) (*varInfo, *Diagnostic) {
	vi, ok := c.vars[name]
	if !ok {
		return nil, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: sp,
			Message: fmt.Sprintf("undefined variable %q", name)}
	}
	if vi.moved {
		return nil, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: sp,
			Message: fmt.Sprintf("use of moved variable %q (moved at line %d)", name, vi.movedAt.Line)}
	}
	if vi.ty.Name == "Tensor" || vi.ty.Name == "Slice" || (!write && vi.ty.Name == "str") {
		return vi, nil
	}
	return nil, &Diagnostic{ErrorCode: "E205_NOT_A_TENSOR", File: c.file, Span: sp,
		Message: fmt.Sprintf("cannot index %q of type %s", name, vi.ty.Name)}
}

// tensorVar resolves a live (not moved) Tensor binding used with t[i].
func (c *Checker) tensorVar(name string, sp Span) (*varInfo, *Diagnostic) {
	vi, ok := c.vars[name]
	if !ok {
		return nil, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: sp,
			Message: fmt.Sprintf("undefined variable %q", name)}
	}
	if vi.moved {
		return nil, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: sp,
			Message: fmt.Sprintf("use of moved tensor %q (moved by `sink` at line %d)", name, vi.movedAt.Line)}
	}
	if vi.ty.Name != "Tensor" {
		return nil, &Diagnostic{ErrorCode: "E205_NOT_A_TENSOR", File: c.file, Span: sp,
			Message: fmt.Sprintf("cannot index %q of type %s", name, vi.ty.Name)}
	}
	return vi, nil
}

// checkIndices checks index exprs and, for tensors of known rank, the index count.
func (c *Checker) checkIndices(vi *varInfo, first Expr, rest []Expr, sp Span) *Diagnostic {
	for _, e := range append([]Expr{first}, rest...) {
		if _, err := c.checkExpr(e); err != nil {
			return err
		}
	}
	if r := len(vi.ty.Dims); r > 0 && r != 1+len(rest) {
		return &Diagnostic{ErrorCode: "E206_RANK_MISMATCH", File: c.file, Span: sp,
			Message: fmt.Sprintf("tensor of rank %d indexed with %d indices", r, 1+len(rest))}
	}
	return nil
}

// gradTarget validates grad_x(f, ...): f must be a @pure fn returning a scalar
// whose first parameter is the Tensor being differentiated.
func (c *Checker) gradTarget(ex *CallExpr) (*FnDecl, *Diagnostic) {
	fail := func(msg string) (*FnDecl, *Diagnostic) {
		return nil, &Diagnostic{ErrorCode: "E300_AD_TARGET", File: c.file, Span: ex.Span, Message: msg}
	}
	if len(ex.Args) == 0 {
		return fail("grad_x expects a function as its first argument")
	}
	id, ok := ex.Args[0].Expr.(*IdentExpr)
	if !ok {
		return fail("grad_x expects a function name as its first argument")
	}
	fn, ok := c.funcs[id.Name]
	if !ok {
		return fail(fmt.Sprintf("unknown function %q", id.Name))
	}
	if fn.Attr != "pure" {
		return fail(fmt.Sprintf("grad_x target %q must be @pure", fn.Name))
	}
	if len(fn.Params) == 0 || fn.Params[0].Type.Name != "Tensor" || fn.RetType.Name == "Tensor" {
		return fail(fmt.Sprintf("grad_x target %q must map a Tensor first parameter to a scalar", fn.Name))
	}
	if len(ex.Args)-1 != len(fn.Params) {
		return fail(fmt.Sprintf("grad_x(%s, ...) expects %d arguments, got %d", fn.Name, len(fn.Params), len(ex.Args)-1))
	}
	return fn, nil
}

// vjpTarget validates value_and_grads(f, n_wrt, args..., mut g0, ..., mut g_{n_wrt-1}).
func (c *Checker) vjpTarget(ex *CallExpr) (*FnDecl, int, *Diagnostic) {
	fail := func(msg string) (*FnDecl, int, *Diagnostic) {
		return nil, 0, &Diagnostic{ErrorCode: "E300_AD_TARGET", File: c.file, Span: ex.Span, Message: msg}
	}
	if len(ex.Args) < 2 {
		return fail("value_and_grads expects (fn, n_wrt, args..., mut grads...)")
	}
	id, ok := ex.Args[0].Expr.(*IdentExpr)
	if !ok {
		return fail("value_and_grads expects a function name as its first argument")
	}
	fn, ok := c.funcs[id.Name]
	if !ok {
		return fail(fmt.Sprintf("unknown function %q", id.Name))
	}
	if fn.Attr != "pure" {
		return fail(fmt.Sprintf("value_and_grads target %q must be @pure", fn.Name))
	}
	if fn.RetType.Name != "f32" {
		return fail(fmt.Sprintf("value_and_grads target %q must return f32", fn.Name))
	}
	lit, ok := ex.Args[1].Expr.(*IntLitExpr)
	if !ok || lit.Val < 1 || int(lit.Val) > len(fn.Params) {
		return fail(fmt.Sprintf("value_and_grads n_wrt must be an integer literal in 1..%d", len(fn.Params)))
	}
	nWrt := int(lit.Val)
	for i := 0; i < nWrt; i++ {
		pt := fn.Params[i].Type
		if pt.Name != "Tensor" || pt.DType != "f32" {
			return fail(fmt.Sprintf("value_and_grads parameter %d (%q) of %q must be Tensor[f32, ...]", i+1, fn.Params[i].Name, fn.Name))
		}
	}
	wantArgs := len(fn.Params) + nWrt
	if len(ex.Args)-2 != wantArgs {
		return fail(fmt.Sprintf("value_and_grads(%s, %d, ...) expects %d arguments (%d inputs + %d mut grads), got %d",
			fn.Name, nWrt, wantArgs, len(fn.Params), nWrt, len(ex.Args)-2))
	}
	return fn, nWrt, nil
}

func (c *Checker) checkMatmul(sp Span, args []TypeRef) (TypeRef, *Diagnostic) {
	if len(args) != 2 || args[0].Name != "Tensor" || args[1].Name != "Tensor" {
		return TypeRef{}, &Diagnostic{
			ErrorCode: "E204_SHAPE_MISMATCH",
			File:      c.file,
			Span:      sp,
			Message:   "matmul expects two Tensor arguments",
		}
	}
	a, b := args[0], args[1]
	if len(a.Dims) < 2 || len(b.Dims) < 2 {
		return TypeRef{}, &Diagnostic{
			ErrorCode: "E204_SHAPE_MISMATCH",
			File:      c.file,
			Span:      sp,
			Message:   "matmul requires tensors of rank >= 2",
		}
	}
	aInner := a.Dims[len(a.Dims)-1]
	bInner := b.Dims[len(b.Dims)-2]
	if aInner != bInner {
		return TypeRef{}, &Diagnostic{
			ErrorCode: "E204_SHAPE_MISMATCH",
			File:      c.file,
			Span:      sp,
			Message: fmt.Sprintf(
				"matmul inner dimension mismatch: Tensor[%s, %s] x Tensor[%s, %s] (%s != %s)",
				a.DType, strings.Join(a.Dims, ", "),
				b.DType, strings.Join(b.Dims, ", "),
				aInner, bInner,
			),
			Counterexample: map[string]any{aInner: 64, bInner: 16},
			SuggestedEdit:  "transpose(b, -2, -1)",
		}
	}
	outDims := append([]string{}, a.Dims[:len(a.Dims)-1]...)
	outDims = append(outDims, b.Dims[len(b.Dims)-1])
	return TypeRef{Name: "Tensor", DType: a.DType, Dims: outDims, Span: sp}, nil
}

// mutBoundary: a `mut` param of another package's fn needs an explicit
// `mut v` arg, and v must be mutable here (a `var` or our own `mut` param).
func (c *Checker) mutBoundary(fn *FnDecl, args []CallArg) *Diagnostic {
	if c.cur == nil || fn.Pkg == c.cur.Pkg {
		return nil
	}
	for i, prm := range fn.Params {
		if prm.Mode != ModeMut || i >= len(args) {
			continue
		}
		a := args[i]
		if a.Mode != ModeMut {
			return &Diagnostic{ErrorCode: "E104_MUT_BOUNDARY", File: c.file, Span: a.Span,
				Message:       fmt.Sprintf("%s mutates parameter %q across a package boundary; the call must say `mut`", fn.Name, prm.Name),
				SuggestedEdit: "pass the argument as `mut <var>`"}
		}
		var vi *varInfo
		if id := rootIdent(a.Expr); id != nil {
			vi = c.vars[id.Name]
		}
		if vi == nil || !vi.mutable {
			return &Diagnostic{ErrorCode: "E104_MUT_BOUNDARY", File: c.file, Span: a.Span,
				Message:       fmt.Sprintf("only a `var` or `mut` binding can be lent as `mut` to %s", fn.Name),
				SuggestedEdit: "copy the value into a `var` and pass `mut` of that"}
		}
	}
	return nil
}
