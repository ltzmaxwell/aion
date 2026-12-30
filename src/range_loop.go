package main

import "slices"

// checkRange refuses `range e` when e is not a slice or fixed-size array.
func (c *Checker) checkRange(s *VarDeclStmt) *Diagnostic {
	src := s.Init.(*CallExpr).Args[0].Expr
	ty, err := c.checkExpr(src)
	if err != nil || ty.Name == "Slice" || ty.Name == "Array" || ty.Name == "" {
		return err
	}
	hint := ""
	switch {
	case ty.Name == "str":
		hint = "; for its bytes, write `range str_to_bytes(s)`"
	case ty.Name == "Map":
		hint = "; for its keys, write `range map_keys(m)`"
	case isIntType(ty.Name):
		hint = "; to count, write `var i = 0` and then `for i < n { … i++ }`"
	}
	return c.typeErr(s.Span, "`range` runs over a slice, not %s%s", formatTypeRefShort(ty), hint)
}

// rangeInvariants are the facts about a range loop that a second prover cannot guess: the hidden
// counter stays within the length, and a slice whose elements change keeps that length.
func (g *vipergen) rangeInvariants(s *WhileStmt) []Expr {
	cond, _ := s.Cond.(*BinaryExpr)
	if g.curFn == nil || g.inGhost || cond == nil {
		return nil
	}
	n, isName := cond.Right.(*IdentExpr)
	if !isName {
		return nil
	}
	var facts []Expr
	visitStmts(g.curFn.Body, func(Expr) {}, func(st Stmt) {
		d, ok := st.(*VarDeclStmt)
		if !ok || !d.RangeOf || d.Name != n.Name {
			return
		}
		atMost := func(l, r Expr) Expr { return &BinaryExpr{Op: "<=", Left: l, Right: r, Span: d.Span} }
		facts = append(facts, atMost(cond.Left, n))
		src := d.Init.(*CallExpr).Args[0].Expr
		if path, ok := placePath(src); ok && !lentWhole(s.Body, path) {
			facts = append(facts, atMost(n, d.Init))
		}
	})
	return facts
}

// lentWhole reports whether stmts hand the slice at path, or a value that holds it, to code that
// may change its length.
func lentWhole(stmts []Stmt, path []string) (lent bool) {
	visitStmts(stmts, func(e Expr) {
		ce, ok := e.(*CallExpr)
		if !ok {
			return
		}
		for i, a := range ce.Args {
			if a.Mode == ModeMut || i == 0 && builtinEffect(ce.Callee) == builtinMutates {
				at, ok := placePath(a.Expr)
				lent = lent || ok && len(at) <= len(path) && slices.Equal(at, path[:len(at)])
			}
		}
	}, func(Stmt) {})
	return lent
}
