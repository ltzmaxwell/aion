package go2ao

import (
	"go/ast"
	"go/types"
)

// findScoped finds the parameters that must be `scoped func`: some call gives them a closure that
// changes outer variables. That works only for one that is called, or given to another such parameter.
func (t *translator) findScoped(f *ast.File) {
	type give struct {
		to  *types.Var
		arg ast.Expr
	}
	can, called, seen := map[types.Object]bool{}, map[*ast.Ident]bool{}, map[*ast.Ident][]*types.Var{}
	var gives []give
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Body != nil {
			ps := t.info.Defs[fd.Name].Type().(*types.Signature).Params()
			for i := 0; i < ps.Len(); i++ {
				_, fn := ps.At(i).Type().Underlying().(*types.Signature)
				can[ps.At(i)] = fn && !t.assigned[ps.At(i)]
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if id, ok := unparen(c.Fun).(*ast.Ident); ok {
			called[id] = true
		}
		fn := t.target(c.Fun)
		if fn == nil {
			return true
		}
		called[calledName(c.Fun)] = true
		ps := fn.Origin().Type().(*types.Signature).Params()
		for i, a := range c.Args {
			if i < ps.Len() && can[ps.At(i)] {
				gives = append(gives, give{ps.At(i), unparen(a)})
				if id, ok := unparen(a).(*ast.Ident); ok {
					seen[id] = append(seen[id], ps.At(i))
				}
			}
		}
		return true
	})
	for more := true; more; { // a parameter used in any other way, or of a function that is itself a value, cannot
		more = false
		for id, o := range t.info.Uses {
			ok := called[id] || len(seen[id]) > 0 && can[seen[id][0]]
			if fn, is := o.(*types.Func); is && !called[id] && fn.Pkg() == t.pkg {
				ps := fn.Origin().Type().(*types.Signature).Params()
				for i := 0; i < ps.Len(); i++ {
					more = more || can[ps.At(i)]
					can[ps.At(i)] = false
				}
			} else if can[o] && !ok {
				can[o], more = false, true
			}
		}
	}
	for more := true; more; {
		more = false
		for _, g := range gives {
			if can[g.to] && !t.scoped[g.to] && t.changesOuter(g.arg) {
				t.scoped[g.to], more = true, true
			}
		}
	}
}

func calledName(e ast.Expr) *ast.Ident {
	switch e := unparen(e).(type) {
	case *ast.Ident:
		return e
	case *ast.IndexExpr:
		return calledName(e.X)
	case *ast.IndexListExpr:
		return calledName(e.X)
	}
	return nil
}

// changesOuter reports whether function value e changes variables outside of it, or holds one that does.
func (t *translator) changesOuter(e ast.Expr) bool {
	if fn := t.target(e); fn != nil {
		for _, w := range t.needs[fn] {
			if w {
				return true
			}
		}
	}
	lit, isLit := e.(*ast.FuncLit)
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch o := t.useOf(n).(type) {
		case *types.Var:
			outer := isLit && !o.IsField() && (o.Pos() < lit.Pos() || o.Pos() > lit.End())
			found = found || t.scoped[o] || outer && t.writes(lit, o)
		case *types.Func:
			for _, w := range t.needs[o.Origin()] {
				found = found || w
			}
		}
		return true
	})
	return found
}
