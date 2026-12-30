package syntax

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"aionc/internal/ast"
	"aionc/internal/diag"
	"aionc/internal/names"
)

// A function type with several results, `func(A) (B, C)`, gives one value of a hidden generic struct
// with public fields R0 and R1. The parser writes it that way; `a, b := g(x)` is taken apart after the
// first check, when it is known that g is a function value.
const ResultsName = "Results" + names.ShadowMark

// ResultsType builds the synthetic packed-results TypeRef for multiple return types.
func ResultsType(rets []ast.TypeRef, sp diag.Span) ast.TypeRef {
	return ast.TypeRef{Name: fmt.Sprintf("%s%d", ResultsName, len(rets)), TypeArgs: rets, Span: sp}
}

// ResultField returns the synthetic struct field name for result index i.
func ResultField(i int) string { return fmt.Sprintf("R%d", i) }

// ResultsTemplate is the generic struct for name, or nil when name is not one of them.
func ResultsTemplate(name string) *ast.StructDecl {
	n := 0
	if s, ok := strings.CutPrefix(name, ResultsName); !ok {
		return nil
	} else if _, err := fmt.Sscanf(s, "%d", &n); err != nil || n < 2 || fmt.Sprint(n) != s {
		return nil
	}
	sd := &ast.StructDecl{Name: name, Pkg: ast.PreludeOriginPkg, Imported: true}
	for i := 0; i < n; i++ {
		tp := fmt.Sprintf("T%d", i)
		sd.TypeParams = append(sd.TypeParams, tp)
		sd.Fields = append(sd.Fields, ast.StructField{Name: ResultField(i), Type: ast.TypeRef{Name: tp}})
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
	return ResultsType(rets, open.Span), nil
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
	st.Value, st.Values = Packed(cloneTypeRef(ty), st.Values, st.Span), nil
	return nil
}

// Packed constructs the struct literal packing vals into the synthetic Results type ty.
func Packed(ty ast.TypeRef, vals []ast.Expr, sp diag.Span) ast.Expr {
	lit := &ast.StructLitExpr{TypeName: ty.Name, TypeArgs: ty.TypeArgs, Span: sp}
	for i, v := range vals {
		lit.Fields = append(lit.Fields, ast.StructLitField{Name: ResultField(i), Value: v, Span: v.ExprSpan()})
	}
	return lit
}

// ResultsOf is the types of the results that a value of type ty holds, or nil for any other type.
func ResultsOf(structs map[string]*ast.StructDecl, ty ast.TypeRef) (out []ast.TypeRef) {
	if !strings.HasPrefix(ty.Name, ResultsName) || structs[ty.Name] == nil {
		return nil
	}
	for _, f := range structs[ty.Name].Fields {
		out = append(out, f.Type)
	}
	return out
}

// resultNames makes r0, r1, … in a contract of a closure or function type with the results ty
// name the parts of `result`, as in the contract of a function.
func (p *Parser) resultNames(e Expr, ty TypeRef) Expr {
	if ResultsTemplate(ty.Name) == nil {
		return e
	}
	replaceExprs(reflect.ValueOf(&e), func(x Expr) Expr {
		if id, ok := x.(*IdentExpr); ok && !slices.Contains(p.locals, id.Name) {
			for i := range ty.TypeArgs {
				if id.Name == fmt.Sprintf("r%d", i) {
					return &FieldExpr{X: &IdentExpr{Name: "result", Span: id.Span}, Field: ResultField(i), Span: id.Span}
				}
			}
		}
		return x
	})
	return e
}
