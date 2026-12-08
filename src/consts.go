package main

import (
	"fmt"
	"strconv"
)

type constKind int

const (
	ckInt constKind = iota
	ckFloat
	ckStr
	ckBool
)

type constVal struct {
	kind    constKind
	ival    int64
	fval    float64
	ftext   string
	sval    string
	bval    bool
	typeRef *TypeRef // optional explicit type annotation (e.g. `const X u8 = 1`)
}

func (v constVal) toExpr(sp Span) Expr {
	var base Expr
	switch v.kind {
	case ckInt:
		base = &IntLitExpr{Val: v.ival, Span: sp}
	case ckFloat:
		txt := v.ftext
		if txt == "" {
			txt = strconv.FormatFloat(v.fval, 'g', -1, 64)
		}
		base = &FloatLitExpr{Val: v.fval, Text: txt, Span: sp}
	case ckStr:
		base = &StrLitExpr{Val: v.sval, Span: sp}
	case ckBool:
		base = &BoolLitExpr{Val: v.bval, Span: sp}
	}
	if v.typeRef != nil {
		switch v.typeRef.Name {
		case "i8", "i16", "i32", "u8", "u16", "u32", "u64", "f32", "f64":
			return &CallExpr{
				Callee: v.typeRef.Name,
				Args:   []CallArg{{Mode: ModeValue, Expr: base, Span: sp}},
				Span:   sp,
			}
		}
	}
	return base
}

func evalConstExpr(e Expr, env map[string]constVal, iotaVal int64, allowIota bool) (constVal, bool, string) {
	if e == nil {
		return constVal{}, false, "nil constant expression"
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		return constVal{kind: ckInt, ival: ex.Val}, true, ""
	case *FloatLitExpr:
		return constVal{kind: ckFloat, fval: ex.Val, ftext: ex.Text}, true, ""
	case *StrLitExpr:
		return constVal{kind: ckStr, sval: ex.Val}, true, ""
	case *BoolLitExpr:
		return constVal{kind: ckBool, bval: ex.Val}, true, ""
	case *IdentExpr:
		if ex.Name == "iota" && allowIota {
			return constVal{kind: ckInt, ival: iotaVal}, true, ""
		}
		if ex.Name == "true" {
			return constVal{kind: ckBool, bval: true}, true, ""
		}
		if ex.Name == "false" {
			return constVal{kind: ckBool, bval: false}, true, ""
		}
		if cv, ok := env[ex.Name]; ok {
			return cv, true, ""
		}
		return constVal{}, false, fmt.Sprintf("unresolved constant %q", ex.Name)
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if cv, ok2 := env[id.Name+"."+ex.Field]; ok2 {
				return cv, true, ""
			}
		}
		return constVal{}, false, fmt.Sprintf("unresolved qualified constant %q", ex.Field)
	case *UnaryExpr:
		sub, ok, msg := evalConstExpr(ex.X, env, iotaVal, allowIota)
		if !ok {
			return constVal{}, false, msg
		}
		switch ex.Op {
		case "-":
			if sub.kind == ckInt {
				return constVal{kind: ckInt, ival: -sub.ival}, true, ""
			}
			if sub.kind == ckFloat {
				return constVal{kind: ckFloat, fval: -sub.fval}, true, ""
			}
		case "+":
			if sub.kind == ckInt || sub.kind == ckFloat {
				return sub, true, ""
			}
		case "!":
			if sub.kind == ckBool {
				return constVal{kind: ckBool, bval: !sub.bval}, true, ""
			}
		case "^":
			if sub.kind == ckInt {
				return constVal{kind: ckInt, ival: ^sub.ival}, true, ""
			}
		}
		return constVal{}, false, fmt.Sprintf("invalid unary operator %q in const", ex.Op)
	case *BinaryExpr:
		lv, lok, lmsg := evalConstExpr(ex.Left, env, iotaVal, allowIota)
		if !lok {
			return constVal{}, false, lmsg
		}
		rv, rok, rmsg := evalConstExpr(ex.Right, env, iotaVal, allowIota)
		if !rok {
			return constVal{}, false, rmsg
		}
		if lv.kind == ckStr && rv.kind == ckStr {
			switch ex.Op {
			case "+":
				return constVal{kind: ckStr, sval: lv.sval + rv.sval}, true, ""
			case "==":
				return constVal{kind: ckBool, bval: lv.sval == rv.sval}, true, ""
			case "!=":
				return constVal{kind: ckBool, bval: lv.sval != rv.sval}, true, ""
			}
		}
		if lv.kind == ckBool && rv.kind == ckBool {
			switch ex.Op {
			case "&&":
				return constVal{kind: ckBool, bval: lv.bval && rv.bval}, true, ""
			case "||":
				return constVal{kind: ckBool, bval: lv.bval || rv.bval}, true, ""
			case "==":
				return constVal{kind: ckBool, bval: lv.bval == rv.bval}, true, ""
			case "!=":
				return constVal{kind: ckBool, bval: lv.bval != rv.bval}, true, ""
			}
		}
		if lv.kind == ckInt && rv.kind == ckInt {
			switch ex.Op {
			case "+":
				return constVal{kind: ckInt, ival: lv.ival + rv.ival}, true, ""
			case "-":
				return constVal{kind: ckInt, ival: lv.ival - rv.ival}, true, ""
			case "*":
				return constVal{kind: ckInt, ival: lv.ival * rv.ival}, true, ""
			case "/":
				if rv.ival == 0 {
					return constVal{}, false, "division by zero in constant expression"
				}
				return constVal{kind: ckInt, ival: lv.ival / rv.ival}, true, ""
			case "%":
				if rv.ival == 0 {
					return constVal{}, false, "modulo by zero in constant expression"
				}
				return constVal{kind: ckInt, ival: lv.ival % rv.ival}, true, ""
			case "<<":
				return constVal{kind: ckInt, ival: lv.ival << uint64(rv.ival)}, true, ""
			case ">>":
				return constVal{kind: ckInt, ival: lv.ival >> uint64(rv.ival)}, true, ""
			case "&":
				return constVal{kind: ckInt, ival: lv.ival & rv.ival}, true, ""
			case "|":
				return constVal{kind: ckInt, ival: lv.ival | rv.ival}, true, ""
			case "^":
				return constVal{kind: ckInt, ival: lv.ival ^ rv.ival}, true, ""
			case "==":
				return constVal{kind: ckBool, bval: lv.ival == rv.ival}, true, ""
			case "!=":
				return constVal{kind: ckBool, bval: lv.ival != rv.ival}, true, ""
			case "<":
				return constVal{kind: ckBool, bval: lv.ival < rv.ival}, true, ""
			case "<=":
				return constVal{kind: ckBool, bval: lv.ival <= rv.ival}, true, ""
			case ">":
				return constVal{kind: ckBool, bval: lv.ival > rv.ival}, true, ""
			case ">=":
				return constVal{kind: ckBool, bval: lv.ival >= rv.ival}, true, ""
			}
		}
		if (lv.kind == ckFloat || rv.kind == ckFloat) && (lv.kind == ckFloat || lv.kind == ckInt) && (rv.kind == ckFloat || rv.kind == ckInt) {
			lf := lv.fval
			if lv.kind == ckInt {
				lf = float64(lv.ival)
			}
			rf := rv.fval
			if rv.kind == ckInt {
				rf = float64(rv.ival)
			}
			switch ex.Op {
			case "+":
				return constVal{kind: ckFloat, fval: lf + rf}, true, ""
			case "-":
				return constVal{kind: ckFloat, fval: lf - rf}, true, ""
			case "*":
				return constVal{kind: ckFloat, fval: lf * rf}, true, ""
			case "/":
				if rf == 0 {
					return constVal{}, false, "float division by zero in constant expression"
				}
				return constVal{kind: ckFloat, fval: lf / rf}, true, ""
			case "==":
				return constVal{kind: ckBool, bval: lf == rf}, true, ""
			case "!=":
				return constVal{kind: ckBool, bval: lf != rf}, true, ""
			case "<":
				return constVal{kind: ckBool, bval: lf < rf}, true, ""
			case "<=":
				return constVal{kind: ckBool, bval: lf <= rf}, true, ""
			case ">":
				return constVal{kind: ckBool, bval: lf > rf}, true, ""
			case ">=":
				return constVal{kind: ckBool, bval: lf >= rf}, true, ""
			}
		}
		return constVal{}, false, fmt.Sprintf("invalid binary operator %q in const", ex.Op)
	case *CallExpr:
		if len(ex.Args) == 1 {
			sub, ok, msg := evalConstExpr(ex.Args[0].Expr, env, iotaVal, allowIota)
			if !ok {
				return constVal{}, false, msg
			}
			switch ex.Callee {
			case "i64", "i32", "i16", "i8", "u64", "u32", "u16", "u8":
				if sub.kind == ckInt {
					return constVal{kind: ckInt, ival: sub.ival, typeRef: &TypeRef{Name: ex.Callee, Span: ex.Span}}, true, ""
				}
				if sub.kind == ckFloat {
					return constVal{kind: ckInt, ival: int64(sub.fval), typeRef: &TypeRef{Name: ex.Callee, Span: ex.Span}}, true, ""
				}
			case "f64", "f32":
				if sub.kind == ckFloat {
					return constVal{kind: ckFloat, fval: sub.fval, ftext: sub.ftext, typeRef: &TypeRef{Name: ex.Callee, Span: ex.Span}}, true, ""
				}
				if sub.kind == ckInt {
					return constVal{kind: ckFloat, fval: float64(sub.ival), typeRef: &TypeRef{Name: ex.Callee, Span: ex.Span}}, true, ""
				}
			}
		}
		return constVal{}, false, fmt.Sprintf("non-constant call %q in const", ex.Callee)
	}
	return constVal{}, false, "expression is not a compile-time constant"
}

func resolveConsts(f *File) *Diagnostic {
	pkgEnv := map[string]constVal{}
	done := make([]bool, len(f.Consts))
	// Multi-pass fixed-point evaluation for forward-referenced package constants
	for pass := 0; pass <= len(f.Consts); pass++ {
		progressed := false
		for i, cd := range f.Consts {
			if done[i] {
				continue
			}
			cv, ok, _ := evalConstExpr(cd.Init, pkgEnv, cd.Iota, true)
			if ok {
				if cd.Type != nil {
					cv.typeRef = cd.Type
				}
				pkgEnv[cd.Name] = cv
				done[i] = true
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	for i, cd := range f.Consts {
		if !done[i] {
			_, _, msg := evalConstExpr(cd.Init, pkgEnv, cd.Iota, true)
			return diagAt(f.Path, cd.Span, "E200_TYPE_ERROR", fmt.Sprintf("const %q: %s", cd.Name, msg))
		}
	}
	// Replace every const's Init with its resolved literal so imported deps carry pre-evaluated values
	for _, cd := range f.Consts {
		if cv, ok := pkgEnv[cd.Name]; ok {
			cd.Init = cv.toExpr(cd.Span)
		}
	}
	// Inline constants into all non-imported function contracts and bodies (and resolve local consts!)
	for _, fn := range f.Funcs {
		if fn.Imported {
			continue
		}
		shadow := map[string]bool{}
		if fn.Recv != nil {
			shadow[fn.Recv.Name] = true
		}
		for _, p := range fn.Params {
			shadow[p.Name] = true
		}
		localEnv := cloneConstEnv(pkgEnv)
		for ci := range fn.Contracts {
			fn.Contracts[ci].Expr = inlineConstExpr(fn.Contracts[ci].Expr, localEnv, shadow)
		}
		var err *Diagnostic
		fn.Body, err = inlineConstStmts(f.Path, fn.Body, localEnv, shadow)
		if err != nil {
			return err
		}
	}
	return nil
}

func cloneConstEnv(src map[string]constVal) map[string]constVal {
	out := make(map[string]constVal, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func cloneShadow(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func inlineConstStmts(filePath string, stmts []Stmt, env map[string]constVal, shadow map[string]bool) ([]Stmt, *Diagnostic) {
	out := make([]Stmt, 0, len(stmts))
	for _, st := range stmts {
		switch s := st.(type) {
		case *ConstDeclStmt:
			for _, cd := range s.Decls {
				cv, ok, msg := evalConstExpr(cd.Init, env, cd.Iota, true)
				if !ok {
					return nil, diagAt(filePath, cd.Span, "E200_TYPE_ERROR", fmt.Sprintf("const %q: %s", cd.Name, msg))
				}
				if cd.Type != nil {
					cv.typeRef = cd.Type
				}
				env[cd.Name] = cv
				delete(shadow, cd.Name)
			}
			// Local const declarations are fully inlined at compile time
			continue
		case *VarDeclStmt:
			s.Init = inlineConstExpr(s.Init, env, shadow)
			if s.Name != "_" {
				shadow[s.Name] = true
			}
		case *MultiVarDeclStmt:
			s.Init = inlineConstExpr(s.Init, env, shadow)
			for _, nm := range s.Names {
				if nm != "_" {
					shadow[nm] = true
				}
			}
		case *AssignStmt:
			s.Value = inlineConstExpr(s.Value, env, shadow)
		case *MultiAssignStmt:
			s.Init = inlineConstExpr(s.Init, env, shadow)
		case *IndexAssignStmt:
			s.Index = inlineConstExpr(s.Index, env, shadow)
			for i := range s.Rest {
				s.Rest[i] = inlineConstExpr(s.Rest[i], env, shadow)
			}
			s.Value = inlineConstExpr(s.Value, env, shadow)
		case *FieldAssignStmt:
			s.Value = inlineConstExpr(s.Value, env, shadow)
		case *ReturnStmt:
			s.Value = inlineConstExpr(s.Value, env, shadow)
			for i := range s.Values {
				s.Values[i] = inlineConstExpr(s.Values[i], env, shadow)
			}
		case *ExprStmt:
			s.Expr = inlineConstExpr(s.Expr, env, shadow)
		case *IfStmt:
			s.Cond = inlineConstExpr(s.Cond, env, shadow)
			var err *Diagnostic
			s.Then, err = inlineConstStmts(filePath, s.Then, cloneConstEnv(env), cloneShadow(shadow))
			if err != nil {
				return nil, err
			}
			if len(s.Else) > 0 {
				s.Else, err = inlineConstStmts(filePath, s.Else, cloneConstEnv(env), cloneShadow(shadow))
				if err != nil {
					return nil, err
				}
			}
		case *WhileStmt:
			s.Cond = inlineConstExpr(s.Cond, env, shadow)
			for i := range s.Invariants {
				s.Invariants[i].Expr = inlineConstExpr(s.Invariants[i].Expr, env, shadow)
			}
			for i := range s.Decreases {
				s.Decreases[i].Expr = inlineConstExpr(s.Decreases[i].Expr, env, shadow)
			}
			var err *Diagnostic
			s.Body, err = inlineConstStmts(filePath, s.Body, cloneConstEnv(env), cloneShadow(shadow))
			if err != nil {
				return nil, err
			}
		case *SwitchStmt:
			s.Expr = inlineConstExpr(s.Expr, env, shadow)
			for ci := range s.Cases {
				for vi := range s.Cases[ci].Values {
					s.Cases[ci].Values[vi] = inlineConstExpr(s.Cases[ci].Values[vi], env, shadow)
				}
				var err *Diagnostic
				s.Cases[ci].Body, err = inlineConstStmts(filePath, s.Cases[ci].Body, cloneConstEnv(env), cloneShadow(shadow))
				if err != nil {
					return nil, err
				}
			}
		case *MatchStmt:
			s.Expr = inlineConstExpr(s.Expr, env, shadow)
			for ai := range s.Arms {
				sh := cloneShadow(shadow)
				if s.Arms[ai].Binding != "" && s.Arms[ai].Binding != "_" {
					sh[s.Arms[ai].Binding] = true
				}
				var err *Diagnostic
				s.Arms[ai].Body, err = inlineConstStmts(filePath, s.Arms[ai].Body, cloneConstEnv(env), sh)
				if err != nil {
					return nil, err
				}
			}
		case *RegionStmt:
			var err *Diagnostic
			s.Body, err = inlineConstStmts(filePath, s.Body, cloneConstEnv(env), cloneShadow(shadow))
			if err != nil {
				return nil, err
			}
		case *WithStmt:
			s.Target = inlineConstExpr(s.Target, env, shadow)
			sh := cloneShadow(shadow)
			if s.Name != "" && s.Name != "_" {
				sh[s.Name] = true
			}
			var err *Diagnostic
			s.Body, err = inlineConstStmts(filePath, s.Body, cloneConstEnv(env), sh)
			if err != nil {
				return nil, err
			}
		case *DeferStmt:
			if s.Stmt != nil {
				res, err := inlineConstStmts(filePath, []Stmt{s.Stmt}, cloneConstEnv(env), cloneShadow(shadow))
				if err != nil {
					return nil, err
				}
				if len(res) > 0 {
					s.Stmt = res[0]
				}
			}
		}
		out = append(out, st)
	}
	return out, nil
}

func inlineConstExpr(e Expr, env map[string]constVal, shadow map[string]bool) Expr {
	if e == nil {
		return nil
	}
	switch ex := e.(type) {
	case *IdentExpr:
		if !shadow[ex.Name] {
			if cv, ok := env[ex.Name]; ok {
				return cv.toExpr(ex.Span)
			}
		}
		return ex
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok && !shadow[id.Name] {
			if cv, ok2 := env[id.Name+"."+ex.Field]; ok2 {
				return cv.toExpr(ex.Span)
			}
		}
		ex.X = inlineConstExpr(ex.X, env, shadow)
		return ex
	case *UnaryExpr:
		ex.X = inlineConstExpr(ex.X, env, shadow)
		return ex
	case *BinaryExpr:
		ex.Left = inlineConstExpr(ex.Left, env, shadow)
		ex.Right = inlineConstExpr(ex.Right, env, shadow)
		return ex
	case *CallExpr:
		for i := range ex.Args {
			ex.Args[i].Expr = inlineConstExpr(ex.Args[i].Expr, env, shadow)
		}
		return ex
	case *IndexExpr:
		ex.BaseExpr = inlineConstExpr(ex.BaseExpr, env, shadow)
		ex.Index = inlineConstExpr(ex.Index, env, shadow)
		for i := range ex.Rest {
			ex.Rest[i] = inlineConstExpr(ex.Rest[i], env, shadow)
		}
		return ex
	case *SliceExpr:
		ex.Lo = inlineConstExpr(ex.Lo, env, shadow)
		ex.Hi = inlineConstExpr(ex.Hi, env, shadow)
		return ex
	case *StructLitExpr:
		for i := range ex.Fields {
			ex.Fields[i].Value = inlineConstExpr(ex.Fields[i].Value, env, shadow)
		}
		return ex
	case *QuantExpr:
		ex.Collection = inlineConstExpr(ex.Collection, env, shadow)
		sh := cloneShadow(shadow)
		sh[ex.KeyVar] = true
		if ex.ValVar != "" {
			sh[ex.ValVar] = true
		}
		ex.Where = inlineConstExpr(ex.Where, env, sh)
		ex.Body = inlineConstExpr(ex.Body, env, sh)
		return ex
	case *FnLitExpr:
		sh := cloneShadow(shadow)
		for _, p := range ex.Params {
			sh[p.Name] = true
		}
		body, err := inlineConstStmts("", ex.Body, cloneConstEnv(env), sh)
		if err == nil {
			ex.Body = body
		}
		return ex
	}
	return e
}
