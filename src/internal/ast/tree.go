package ast

import (
	"math"
	"reflect"
	"strings"
)

const (
	// SliceLit is the synthetic call `[]T{a, b}` becomes: MakeType is []T, Args are the elements.
	SliceLit = "#slice"
	// ArrayLit is the synthetic call `[N]T{a, b}` becomes: MakeType is [N]T, Args are the elements.
	ArrayLit = "#array"
	// PreludeOriginPkg marks synthetic compiler-owned types/functions; no source can name a package so.
	PreludeOriginPkg = "#prelude"
)

// IsVoid reports whether t represents no return value (empty or "void").
func IsVoid(t TypeRef) bool { return t.Name == "" || t.Name == "void" }

// IsCapType reports whether name is a built-in capability type.
func IsCapType(name string) bool {
	switch name {
	case "OS", "Dir", "Net", "Clock", "Rand", "Spawn", "IO", "GPU", "Exec":
		return true
	}
	return false
}

// CopyExpr deep-copies an expression so passes that mutate names in place see each use once.
func CopyExpr(e Expr) Expr {
	if e == nil {
		return nil
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		cp := *ex
		return &cp
	case *FloatLitExpr:
		cp := *ex
		return &cp
	case *StrLitExpr:
		cp := *ex
		return &cp
	case *BoolLitExpr:
		cp := *ex
		return &cp
	case *NilLitExpr:
		cp := *ex
		return &cp
	case *IdentExpr:
		cp := *ex
		if len(ex.TypeArgs) > 0 {
			cp.TypeArgs = make([]TypeRef, len(ex.TypeArgs))
			for i, ta := range ex.TypeArgs {
				cp.TypeArgs[i] = CloneTypeRef(ta)
			}
		}
		return &cp
	case *BinaryExpr:
		cp := *ex
		cp.Left = CopyExpr(ex.Left)
		cp.Right = CopyExpr(ex.Right)
		return &cp
	case *UnaryExpr:
		cp := *ex
		cp.X = CopyExpr(ex.X)
		return &cp
	case *TryExpr:
		cp := *ex
		cp.X = CopyExpr(ex.X)
		return &cp
	case *CoalesceExpr:
		cp := *ex
		cp.Left = CopyExpr(ex.Left)
		cp.Right = CopyExpr(ex.Right)
		return &cp
	case *IndexExpr:
		cp := *ex
		cp.BaseExpr = CopyExpr(ex.BaseExpr)
		cp.Index = CopyExpr(ex.Index)
		if len(ex.Rest) > 0 {
			cp.Rest = make([]Expr, len(ex.Rest))
			for i, r := range ex.Rest {
				cp.Rest[i] = CopyExpr(r)
			}
		}
		return &cp
	case *SliceExpr:
		cp := *ex
		cp.Lo = CopyExpr(ex.Lo)
		cp.Hi = CopyExpr(ex.Hi)
		return &cp
	case *FieldExpr:
		cp := *ex
		cp.X = CopyExpr(ex.X)
		return &cp
	case *StructLitExpr:
		cp := *ex
		if len(ex.TypeArgs) > 0 {
			cp.TypeArgs = make([]TypeRef, len(ex.TypeArgs))
			for i, ta := range ex.TypeArgs {
				cp.TypeArgs[i] = CloneTypeRef(ta)
			}
		}
		cp.Fields = make([]StructLitField, len(ex.Fields))
		for i, f := range ex.Fields {
			fc := f
			fc.Value = CopyExpr(f.Value)
			cp.Fields[i] = fc
		}
		return &cp
	case *CallExpr:
		cp := *ex
		if len(ex.TypeArgs) > 0 {
			cp.TypeArgs = make([]TypeRef, len(ex.TypeArgs))
			for i, ta := range ex.TypeArgs {
				cp.TypeArgs[i] = CloneTypeRef(ta)
			}
		}
		if ex.MakeType != nil {
			mt := CloneTypeRef(*ex.MakeType)
			cp.MakeType = &mt
		}
		cp.Args = make([]CallArg, len(ex.Args))
		for i, a := range ex.Args {
			ac := a
			ac.Expr = CopyExpr(a.Expr)
			cp.Args[i] = ac
		}
		return &cp
	case *QuantExpr:
		cp := *ex
		cp.Collection = CopyExpr(ex.Collection)
		cp.Where = CopyExpr(ex.Where)
		cp.Body = CopyExpr(ex.Body)
		return &cp
	default:
		return e
	}
}

// CloneTypeRef returns a deep copy of tr.
func CloneTypeRef(tr TypeRef) TypeRef {
	out := tr
	if len(tr.FnParams) > 0 {
		out.FnParams = make([]TypeRef, len(tr.FnParams))
		for i, p := range tr.FnParams {
			out.FnParams[i] = CloneTypeRef(p)
		}
	}
	if tr.FnRet != nil {
		rt := CloneTypeRef(*tr.FnRet)
		out.FnRet = &rt
	}
	if len(tr.TypeArgs) > 0 {
		out.TypeArgs = make([]TypeRef, len(tr.TypeArgs))
		for i, ta := range tr.TypeArgs {
			out.TypeArgs[i] = CloneTypeRef(ta)
		}
	}
	if len(tr.Inner) > 0 {
		out.Inner = make([]*TypeRef, len(tr.Inner))
		for i, in := range tr.Inner {
			cp := CloneTypeRef(*in)
			out.Inner[i] = &cp
		}
	}
	if len(tr.FnParamNames) > 0 {
		out.FnParamNames = append([]string(nil), tr.FnParamNames...)
	}
	if len(tr.FnContracts) > 0 {
		out.FnContracts = append([]Contract(nil), tr.FnContracts...)
	}
	if tr.ResourceInv != nil {
		ri := *tr.ResourceInv
		out.ResourceInv = &ri
	}
	return out
}

// DeclaredBy adds the names that st declares for the statements after it.
func DeclaredBy(st Stmt, names map[string]bool) {
	switch s := st.(type) {
	case *VarDeclStmt:
		names[s.Name] = true
	case *MultiVarDeclStmt:
		for _, nm := range s.Names {
			names[nm] = true
		}
	}
}

// RootIdent returns the root identifier of a place expression (ident, field chain, or index chain).
func RootIdent(e Expr) *IdentExpr {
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

// IsFloatMixIntLit reports an untyped signed integer literal that can mix with floats.
func IsFloatMixIntLit(e Expr) bool {
	switch x := e.(type) {
	case *IntLitExpr:
		return !x.Typed && !x.Unsigned
	case *UnaryExpr:
		return (x.Op == "-" || x.Op == "+") && IsFloatMixIntLit(x.X)
	}
	return false
}

// IsFloatLit reports an expression built from float literals (and untyped integer literals);
// C computes it in f64 or adapts it to the other operand's width.
func IsFloatLit(e Expr) bool {
	switch x := e.(type) {
	case *FloatLitExpr:
		return true
	case *UnaryExpr:
		return x.Op == "-" && IsFloatLit(x.X)
	case *BinaryExpr:
		if !strings.Contains("+-*/", x.Op) {
			return false
		}
		return IsFloatLit(x.Left) && (IsFloatLit(x.Right) || IsFloatMixIntLit(x.Right)) ||
			IsFloatMixIntLit(x.Left) && IsFloatLit(x.Right)
	}
	return false
}

// IsPureLiteral reports a pure literal expression that never needs a temporary variable.
func IsPureLiteral(e Expr) bool {
	if IsFloatLit(e) {
		return true
	}
	switch x := e.(type) {
	case *IntLitExpr, *StrLitExpr, *BoolLitExpr, *NilLitExpr:
		return true
	case *UnaryExpr:
		if x.Op == "-" {
			if lit, ok := x.X.(*IntLitExpr); ok && lit.Val == math.MinInt64 {
				return false
			}
		}
		return (x.Op == "-" || x.Op == "+" || x.Op == "!") && IsPureLiteral(x.X)
	}
	return false
}

// PlacePath lists the steps of `a.b[i].c` as a, .b, [], .c.
func PlacePath(e Expr) ([]string, bool) {
	switch x := e.(type) {
	case *IdentExpr:
		return []string{x.Name}, true
	case *FieldExpr:
		path, ok := PlacePath(x.X)
		return append(path, "."+x.Field), ok
	case *IndexExpr:
		path, ok := []string{x.Base}, true
		if x.BaseExpr != nil {
			path, ok = PlacePath(x.BaseExpr)
		}
		for i := 0; i <= len(x.Rest); i++ {
			path = append(path, "[]")
		}
		return path, ok
	}
	return nil, false
}

var (
	exprType  = reflect.TypeOf((*Expr)(nil)).Elem()
	stmtsType = reflect.TypeOf([]Stmt(nil))
)

// WalkTree calls visit on every value that can be set below v, innermost first.
func WalkTree(v reflect.Value, visit func(reflect.Value)) {
	seen := map[uintptr]bool{}
	var walk func(reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			walk(v.Elem())
		case reflect.Slice:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		}
		if v.CanSet() {
			visit(v)
		}
	}
	walk(v)
}

// ReplaceExprs calls with on every expression below v, innermost first, and stores what it gives.
func ReplaceExprs(v reflect.Value, with func(Expr) Expr) {
	WalkTree(v, func(v reflect.Value) {
		if v.Type() == exprType && !v.IsNil() {
			v.Set(reflect.ValueOf(with(v.Interface().(Expr))))
		}
	})
}

// ReplaceStmts puts what with gives in the place of every statement below v.
func ReplaceStmts(v reflect.Value, with func(Stmt) []Stmt) {
	WalkTree(v, func(v reflect.Value) {
		if v.Type() == stmtsType && v.Len() > 0 {
			var out []Stmt
			for _, st := range v.Interface().([]Stmt) {
				out = append(out, with(st)...)
			}
			v.Set(reflect.ValueOf(out))
		}
	})
}
