package main

import (
	"fmt"
	"slices"
)

// Several assignments in one statement: `a, b = b, a` and `xs[i], n = f()`. As in Go, everything
// on both sides is computed before anything is stored; then the values are stored from left to right.

func isTarget(e Expr) bool {
	switch e.(type) {
	case *IdentExpr, *FieldExpr, *IndexExpr:
		return true
	}
	return false
}

// moreValues reads the rest of `v, w, …`. In a `match` arm the comma may end the arm instead: `A => a, b = f(), B => …`.
func (p *Parser) moreValues(first Expr, want int) ([]Expr, *Diagnostic) {
	vals := []Expr{first}
	for p.peek().Kind == TokComma {
		comma := p.pos
		p.next()
		v, err := p.parseExpr()
		if p.peek().Kind == TokFatArrow || err != nil && len(vals) == want {
			p.pos = comma
			break
		}
		if err != nil {
			return nil, err
		}
		vals = append(vals, v)
	}
	if len(vals) > 1 && len(vals) != want {
		return nil, p.fail(first.exprSpan(), "E200_TYPE_ERROR", fmt.Sprintf("%d variables but %d values", want, len(vals)))
	}
	return vals, nil
}

// steps names the places on the way to a target: `a.xs[i].v` goes through "a", ".xs", ".xs[]" and ".v".
// The same place always has the same name, also when it is reached through another Ref.
func steps(e Expr) []string {
	switch x := e.(type) {
	case *IdentExpr:
		return []string{x.Name}
	case *FieldExpr:
		return append(steps(x.X), "."+x.Field)
	case *IndexExpr:
		way := []string{x.Base}
		if x.BaseExpr != nil {
			way = steps(x.BaseExpr)
		}
		if len(way) == 0 {
			return nil
		}
		return append(way, way[len(way)-1]+"[]")
	}
	return nil
}

func (p *Parser) assignEach(targets, vals []Expr) (Stmt, *Diagnostic) {
	var ways [][]string
	for _, t := range targets {
		if !isTarget(t) {
			return nil, p.fail(t.exprSpan(), "E001_PARSE_ERROR", "invalid assignment target")
		}
		way := steps(t)
		if len(way) == 0 {
			return nil, p.fail(t.exprSpan(), "E001_PARSE_ERROR", "only a variable, or a field or element of one, can be assigned to")
		}
		for i, w := range ways {
			if last := w[len(w)-1]; last != "_" && slices.Contains(way[:len(way)-1], last) {
				return nil, p.fail(t.exprSpan(), "E200_TYPE_ERROR", fmt.Sprintf(
					"`%s` may change which place `%s` is; write two assignments, one below the other", claimOf(targets[i]), claimOf(t)))
			}
		}
		ways = append(ways, way)
	}

	p.targetCalls = p.targetCalls || slices.ContainsFunc(targets, exprCalls)
	calls := slices.ContainsFunc(append(slices.Clone(targets), vals...), exprCalls)
	inside := slices.ContainsFunc(targets, func(t Expr) bool { _, name := t.(*IdentExpr); return !name })
	// first moves e into a helper variable when one of the calls or assignments could change it.
	first := func(e *Expr, hoist func(Expr) Expr) {
		moves := calls && !isConstant(*e) || inside && exprReadsInside(*e)
		for _, w := range ways {
			moves = moves || exprMentions(*e, w[0])
		}
		if moves {
			*e = hoist(*e)
		}
	}
	for _, t := range targets {
		for _, ix := range targetIndexes(t) {
			first(ix, p.hoist)
		}
	}
	if len(vals) == 1 {
		several := &MultiVarDeclStmt{OneUse: true, Init: vals[0], Span: vals[0].exprSpan()}
		vals = nil
		for i, t := range targets {
			sp := t.exprSpan()
			name := p.tempName(claimOf(t), sp, len(p.pending)+i)
			several.Names, several.NameSpans = append(several.Names, name), append(several.NameSpans, sp)
			vals = append(vals, &IdentExpr{Name: name, Span: sp})
		}
		p.pending = append(p.pending, several)
	} else {
		for i := range vals {
			first(&vals[i], p.hoistOnce)
		}
	}
	var st Stmt
	for i, t := range targets {
		var err *Diagnostic
		if st, err = p.makeAssign(t, vals[i], t.exprSpan()); err != nil {
			return nil, err
		}
		if i < len(targets)-1 {
			p.pending = append(p.pending, st)
		}
	}
	return st, nil
}

// isConstant reports whether e is a literal, which no other part of a statement can change.
func isConstant(e Expr) bool {
	switch x := e.(type) {
	case *IntLitExpr, *FloatLitExpr, *StrLitExpr, *BoolLitExpr, *NilLitExpr:
		return true
	case *UnaryExpr:
		return isConstant(x.X)
	}
	return false
}
