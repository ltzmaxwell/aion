package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// A function type with several results, `func(A) (B, C)`, gives one value of a hidden generic struct
// with public fields R0 and R1. The parser writes it that way; `a, b := g(x)` is taken apart after the
// first check, when it is known that g is a function value.
const resultsName = "Results" + shadowMark

func resultsType(rets []TypeRef, sp Span) TypeRef {
	return TypeRef{Name: fmt.Sprintf("%s%d", resultsName, len(rets)), TypeArgs: rets, Span: sp}
}

func resultField(i int) string { return fmt.Sprintf("R%d", i) }

// resultsTemplate is the generic struct for name, or nil when name is not one of them.
func resultsTemplate(name string) *StructDecl {
	n := 0
	if s, ok := strings.CutPrefix(name, resultsName); !ok {
		return nil
	} else if _, err := fmt.Sscanf(s, "%d", &n); err != nil || n < 2 || fmt.Sprint(n) != s {
		return nil
	}
	sd := &StructDecl{Name: name, Pkg: preludeOriginPkg, Imported: true}
	for i := 0; i < n; i++ {
		tp := fmt.Sprintf("T%d", i)
		sd.TypeParams = append(sd.TypeParams, tp)
		sd.Fields = append(sd.Fields, StructField{Name: resultField(i), Type: TypeRef{Name: tp}})
	}
	return sd
}

// parseResultTypes reads the results of a function type or a closure after their `(`.
func (p *Parser) parseResultTypes() (TypeRef, *Diagnostic) {
	open := p.next()
	var rets []TypeRef
	for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
		rt, err := p.parseType()
		if err != nil {
			return TypeRef{}, err
		}
		rets = append(rets, rt)
		if err := p.listSep(TokRParen); err != nil {
			return TypeRef{}, err
		}
	}
	if _, err := p.expectKind(TokRParen, ")"); err != nil {
		return TypeRef{}, err
	}
	switch len(rets) {
	case 0:
		return TypeRef{}, nil
	case 1:
		return rets[0], nil
	}
	return resultsType(rets, open.Span), nil
}

// packResults makes the `return` of a closure with the results ty give one value.
func (p *Parser) packResults(st *ReturnStmt, ty TypeRef) *Diagnostic {
	n := len(ty.TypeArgs)
	if st.Value != nil {
		if _, ok := st.Value.(*CallExpr); !ok {
			return p.fail(st.Span, "E200_TYPE_ERROR", fmt.Sprintf("closure returns %d value(s), got 1", n))
		}
		all := &MultiVarDeclStmt{Init: st.Value, Span: st.Span, OneUse: true}
		for i := 0; i < n; i++ {
			name := p.tempName(claimOf(st.Value), st.Span, len(p.pending)+i)
			all.Names, all.NameSpans = append(all.Names, name), append(all.NameSpans, st.Span)
			st.Values = append(st.Values, &IdentExpr{Name: name, Span: st.Span})
		}
		p.pending = append(p.pending, all)
	}
	if len(st.Values) != n {
		return p.fail(st.Span, "E200_TYPE_ERROR", fmt.Sprintf("closure returns %d value(s), got %d", n, len(st.Values)))
	}
	st.Value, st.Values = packed(cloneTypeRef(ty), st.Values, st.Span), nil
	return nil
}

func packed(ty TypeRef, vals []Expr, sp Span) Expr {
	lit := &StructLitExpr{TypeName: ty.Name, TypeArgs: ty.TypeArgs, Span: sp}
	for i, v := range vals {
		lit.Fields = append(lit.Fields, StructLitField{Name: resultField(i), Value: v, Span: v.ExprSpan()})
	}
	return lit
}

// resultsOf is the types of the results that a value of type ty holds, or nil for any other type.
func resultsOf(structs map[string]*StructDecl, ty TypeRef) (out []TypeRef) {
	if !strings.HasPrefix(ty.Name, resultsName) || structs[ty.Name] == nil {
		return nil
	}
	for _, f := range structs[ty.Name].Fields {
		out = append(out, f.Type)
	}
	return out
}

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
	c.unit.methodValues[ex] = methodValue{params: fn.Params, ret: c.resultsStruct(fn.RetTypes), rets: fn.RetTypes, inPlace: true}
	return c.unit.methodValues[ex].ret
}

// unpackResults takes `a, b := g(x)`, `a, b = g(x)` and `return g(x)` of a function value apart.
func unpackResults(f *File) bool {
	if len(f.packedCalls) == 0 {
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
			if f.packedCalls[s.Init] == 0 {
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
			if f.packedCalls[s.Init] == 0 {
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
				n = f.packedCalls[s.Value]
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
	f.packedCalls = nil
	return true
}

var stmtsType = reflect.TypeOf([]Stmt(nil))

// replaceStmts puts what with gives in the place of every statement below v.
func replaceStmts(v reflect.Value, with func(Stmt) []Stmt) {
	walkTree(v, func(v reflect.Value) {
		if v.Type() == stmtsType && v.Len() > 0 {
			var out []Stmt
			for _, st := range v.Interface().([]Stmt) {
				out = append(out, with(st)...)
			}
			v.Set(reflect.ValueOf(out))
		}
	})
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

// resultNames makes r0, r1, … in a contract of a closure or function type with the results ty
// name the parts of `result`, as in the contract of a function.
func (p *Parser) resultNames(e Expr, ty TypeRef) Expr {
	if resultsTemplate(ty.Name) == nil {
		return e
	}
	replaceExprs(reflect.ValueOf(&e), func(x Expr) Expr {
		if id, ok := x.(*IdentExpr); ok && !slices.Contains(p.locals, id.Name) {
			for i := range ty.TypeArgs {
				if id.Name == fmt.Sprintf("r%d", i) {
					return &FieldExpr{X: &IdentExpr{Name: "result", Span: id.Span}, Field: resultField(i), Span: id.Span}
				}
			}
		}
		return x
	})
	return e
}
