package checker

import (
	"fmt"
	"reflect"
	"strings"
)

// resultsStruct is the concrete struct for rets, which the file gets when it has none yet.
func (c *Checker) resultsStruct(rets []TypeRef) TypeRef {
	ty := resultsType(rets, Span{})
	name := mangleInstanceName(ty.Name, rets)
	if c.structs[name] == nil {
		sd := &StructDecl{Name: name, Pkg: preludeOriginPkg}
		for i, rt := range rets {
			sd.Fields = append(sd.Fields, StructField{Name: resultField(i), Type: rt})
		}
		c.structs[name] = sd
		c.unit.Structs = append(c.unit.Structs, sd)
		storeCopyText(name, ty.Name, rets)
	}
	return TypeRef{Name: name}
}

// funcAsValue notes that ex names a function with several results; methodValues lowers it.
func (c *Checker) funcAsValue(ex Expr, fn *FnDecl) TypeRef {
	c.unit.MethodValues[ex] = methodValue{Params: fn.Params, Ret: c.resultsStruct(fn.RetTypes), Rets: fn.RetTypes, InPlace: true}
	return c.unit.MethodValues[ex].Ret
}

// unpackResults takes `a, b := g(x)`, `a, b = g(x)` and `return g(x)` of a function value apart.
func unpackResults(f *File) bool {
	if len(f.PackedCalls) == 0 {
		return false
	}
	k := 0
	split := func(ce Expr, sp Span) (Stmt, func(int) Expr) {
		tmp := fmt.Sprintf("res%s%d", shadowMark, k)
		k++
		return &VarDeclStmt{Name: tmp, Init: ce, Span: sp, NameSpan: sp}, func(i int) Expr {
			return &FieldExpr{X: &IdentExpr{Name: tmp, Span: sp}, Field: resultField(i), Span: sp}
		}
	}
	replaceStmts(reflect.ValueOf(f.Funcs), func(st Stmt) []Stmt {
		switch s := st.(type) {
		case *MultiVarDeclStmt:
			if f.PackedCalls[s.Init] == 0 {
				break
			}
			first, part := split(s.Init, s.Span)
			out := []Stmt{first}
			for i, nm := range s.Names {
				if nm != "_" {
					out = append(out, &VarDeclStmt{Mutable: s.Mutable, Name: nm, Init: part(i), Span: s.Span, NameSpan: s.NameSpans[i]})
				}
			}
			return out
		case *MultiAssignStmt:
			if f.PackedCalls[s.Init] == 0 {
				break
			}
			first, part := split(s.Init, s.Span)
			out := []Stmt{first}
			for i, nm := range s.Names {
				if nm != "_" {
					out = append(out, &AssignStmt{Name: nm, Value: part(i), Span: s.Span})
				}
			}
			return out
		case *ReturnStmt:
			n := 0
			if s.Value != nil {
				n = f.PackedCalls[s.Value]
			}
			if n == 0 {
				break
			}
			first, part := split(s.Value, s.Span)
			ret := &ReturnStmt{Span: s.Span}
			for i := 0; i < n; i++ {
				ret.Values = append(ret.Values, part(i))
			}
			return []Stmt{first, ret}
		}
		return []Stmt{st}
	})
	f.PackedCalls = nil
	return true
}

// resultsText is what the source writes for several results.
func resultsText(rets []TypeRef) string {
	var in []string
	for _, r := range rets {
		in = append(in, writtenType(r))
	}
	return "(" + strings.Join(in, ", ") + ")"
}

// refuseResults: a type parameter stands for one type, never for several results.
func (m *monomorphizer) refuseResults(name string, args []TypeRef, sp Span) {
	for _, a := range args {
		if resultsOf(m.concreteStructs, a) != nil || len(a.TypeArgs) > 0 && resultsTemplate(a.Name) != nil {
			m.fail(sp, "E200_TYPE_ERROR", fmt.Sprintf("a type parameter of %s cannot stand for the several results %s", sourceNames(name), writtenType(a)))
		}
	}
}

// mayUseFuncValue: fn may hold what lowerMethodValues or unpackResults rewrites. It says yes too often.
func (c *Checker) mayUseFuncValue(fn *FnDecl) bool {
	if c.methodNames == nil {
		c.methodNames = map[string]bool{}
		for _, m := range c.funcs {
			if m.Recv != nil {
				c.methodNames[m.Name[strings.LastIndexByte(m.Name, '.')+1:]] = true
			}
		}
		for _, id := range c.unit.Interfaces {
			for _, m := range id.Methods {
				c.methodNames[m.Name] = true
			}
		}
	}
	found := false
	whole := func(e Expr) {
		if ce, ok := e.(*CallExpr); ok && c.funcs[ce.Callee] == nil && !isBuiltinName(ce.Callee) {
			found = true
		}
	}
	visitStmts(fn.Body, func(e Expr) {
		switch ex := e.(type) {
		case *FieldExpr:
			found = found || c.methodNames[ex.Field]
		case *IdentExpr:
			found = found || c.funcs[ex.Name] != nil && len(c.funcs[ex.Name].RetTypes) > 1
		}
	}, func(st Stmt) {
		switch s := st.(type) {
		case *MultiVarDeclStmt:
			whole(s.Init)
		case *MultiAssignStmt:
			whole(s.Init)
		case *ReturnStmt:
			if len(fn.RetTypes) > 1 {
				whole(s.Value)
			}
		}
	})
	return found
}
