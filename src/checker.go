package main

import (
	"fmt"
	"strings"
)

type varInfo struct {
	ty      TypeRef
	mutable bool
	moved   bool
	movedAt Span
}

type Checker struct {
	file    string
	structs map[string]*StructDecl
	enums   map[string]*EnumDecl
	ifaces  map[string]*InterfaceDecl
	funcs   map[string]*FnDecl
	vars    map[string]*varInfo
	cur     *FnDecl
}

func checkFile(f *File) *Diagnostic {
	c := &Checker{
		file:    f.Path,
		structs: make(map[string]*StructDecl),
		enums:   make(map[string]*EnumDecl),
		ifaces:  make(map[string]*InterfaceDecl),
		funcs:   make(map[string]*FnDecl),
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
		default:
			return nil
		}
	}
}

func (c *Checker) checkStmt(st Stmt) *Diagnostic {
	switch s := st.(type) {
	case *VarDeclStmt:
		ty, err := c.checkExpr(s.Init)
		if err != nil {
			return err
		}
		if s.Type != nil {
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
			if !vi.mutable {
				return &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: s.Span,
					Message:       fmt.Sprintf("cannot assign to immutable binding %q", nm),
					SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", nm)}
			}
		}
		return nil

	case *AssignStmt:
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
		return c.checkIfaceSatisfied(vty, fldType.Name, s.Span)

	case *IndexAssignStmt:
		vi, err := c.indexableVar(s.Base, s.Span, true)
		if err != nil {
			return err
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
		return c.checkIfaceSatisfied(vty, c.cur.RetType.Name, s.Span)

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
		sd, ok := c.structs[ex.TypeName]
		if !ok {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("unknown struct type %q", ex.TypeName),
			}
		}
		fieldSet := make(map[string]bool, len(sd.Fields))
		for _, fld := range sd.Fields {
			fieldSet[fld.Name] = true
		}
		for i, fld := range ex.Fields {
			if fld.Name != "" {
				if !fieldSet[fld.Name] {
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
			}
			if _, err := c.checkExpr(fld.Value); err != nil {
				return TypeRef{}, err
			}
		}
		return TypeRef{Name: ex.TypeName, Span: ex.Span}, nil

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
			if err := c.mutBoundary(fn, args); err != nil {
				return TypeRef{}, err
			}
			for i, at := range argTypes {
				if i >= len(fn.Params) {
					break
				}
				pt := fn.Params[i].Type
				if at.Name == "Tensor" && pt.Name == "Tensor" && at.DType != "" && pt.DType != "" && at.DType != pt.DType {
					return TypeRef{}, &Diagnostic{ErrorCode: "E207_DTYPE_MISMATCH", File: c.file, Span: args[i].Span,
						Message:       fmt.Sprintf("argument %d of %s is Tensor[%s, ...] but parameter %q expects Tensor[%s, ...]", i+1, fn.Name, at.DType, fn.Params[i].Name, pt.DType),
						SuggestedEdit: fmt.Sprintf("convert the tensor to %s first or change the parameter dtype", pt.DType)}
				}
				if err := c.checkIfaceSatisfied(at, pt.Name, args[i].Span); err != nil {
					return TypeRef{}, err
				}
			}
			return fn.RetType, nil
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			return TypeRef{Name: "Slice", DType: strings.TrimPrefix(ex.Callee, "make_slice_"), Span: ex.Span}, nil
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
		case "args_get", "str_concat", "str_slice", "i64_to_str", "bytes_to_str", "sha256_hex", "ed25519_pubkey", "ed25519_sign", "tcp_read", "file_read_text":
			return TypeRef{Name: "str", Span: ex.Span}, nil
		case "ed25519_verify":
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
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_get":
			if len(argTypes) >= 1 && argTypes[0].Name == "Map" && strings.HasSuffix(argTypes[0].DType, ":str") {
				return TypeRef{Name: "str", Span: ex.Span}, nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_keys":
			return TypeRef{Name: "Slice", DType: "str", Span: ex.Span}, nil
		case "map_has":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "make_slice_u8", "slice_u8", "str_to_bytes":
			return TypeRef{Name: "Slice", DType: "u8", Span: ex.Span}, nil
		case "make_slice_i64", "slice_i64":
			return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
		case "make_slice_f32", "slice_f32":
			return TypeRef{Name: "Slice", DType: "f32", Span: ex.Span}, nil
		case "make_slice_str", "slice_str":
			return TypeRef{Name: "Slice", DType: "str", Span: ex.Span}, nil
		case "append":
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
		case "f32", "f64":
			return TypeRef{Name: ex.Callee, Span: ex.Span}, nil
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
