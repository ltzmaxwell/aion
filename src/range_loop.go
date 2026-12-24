package main

import (
	"fmt"
	"slices"
	"strings"
)

// rangeAhead reports whether a `for` header is `i, x := range …`, `i := range …` or `range …`.
func (p *Parser) rangeAhead() bool {
	at := 0
	name := func(k int) bool { return p.peekAt(k).Kind == TokIdent }
	word := func(k int) bool { return name(k) && p.peekAt(k).Text == "range" }
	if name(0) && p.peekAt(1).Kind == TokComma && name(2) {
		at = 2
	}
	if k := p.peekAt(at + 1).Kind; name(at) && (k == TokColonAssign || k == TokAssign) {
		return word(at + 2)
	}
	if at > 0 || !word(0) || p.peekAt(1).Span.Line != p.peek().Span.Line {
		return false
	}
	// `range` is a name like any other when an operator, a call or an index follows it.
	switch p.peekAt(1).Kind {
	case TokIdent:
		return !isContractKeyword(p.peekAt(1).Text)
	case TokString:
		return true
	case TokLBracket:
		return p.peekAt(2).Kind == TokRBracket
	}
	return false
}

// parseRange parses the rest of `for i, x := range xs { … }`. It becomes a counting loop whose
// hidden counter c steps first, so that `continue` works:
//
//	n := len(xs); var c = 0
//	for c < n { i := c; x := xs[c]; c = c + 1; … }
func (p *Parser) parseRange(forSpan Span) (Stmt, *Diagnostic) {
	var vars []Token
	for p.peek().Text != "range" || p.peekAt(1).Kind == TokComma || p.peekAt(1).Kind == TokColonAssign || p.peekAt(1).Kind == TokAssign {
		vars = append(vars, p.next())
		if t := p.next(); t.Kind == TokAssign {
			return nil, p.fail(t.Span, "E001_PARSE_ERROR", "a `range` loop declares its variables: write `:=`")
		}
	}
	p.next() // range
	src, err := p.parseCondExpr()
	if err != nil {
		return nil, err
	}
	index := "round"
	if len(vars) > 0 && vars[0].Text != "_" {
		index = vars[0].Text
	}
	sp := src.exprSpan()
	hidden := func(name, shown string) string { // messages show it as `shown`
		name = p.unusedName(fmt.Sprintf("%s%s%d", name, shadowMark, forSpan.Line*1000+forSpan.Col))
		internalNames.Store(name, shown)
		return name
	}
	c, n := hidden(index, index), hidden("len", "len")
	if id, ok := src.(*IdentExpr); ok {
		n = hidden("len_"+id.Name, "len("+id.Name+")")
	}
	ident := func(name string) Expr { return &IdentExpr{Name: name, Span: sp} }
	num := func(v int64) Expr { return &IntLitExpr{Val: v, UVal: uint64(v), Span: sp} }

	outer := len(p.hiding)
	for _, v := range vars {
		p.bind(v.Text)
	}
	invs, decs, err := p.parseLoopContracts()
	if err != nil {
		return nil, err
	}
	body, err := p.parseBlock()
	p.endScope(outer)
	if err != nil {
		return nil, err
	}
	if len(vars) > 0 {
		for _, k := range append(append([]Contract(nil), invs...), decs...) {
			renameFree(k.Expr, vars[0].Text, c)
		}
	}

	src, err = p.rangeSource(src, body, hidden("slice", "slice"))
	if err != nil {
		return nil, err
	}
	i64 := func() *TypeRef { return &TypeRef{Name: "i64", Span: sp} }
	p.pending = append(p.pending,
		&VarDeclStmt{Name: n, RangeOf: true, Init: &CallExpr{Callee: "len", Args: []CallArg{{Expr: src, Span: sp}}, Span: sp}, Span: sp, NameSpan: sp},
		&VarDeclStmt{Name: c, Mutable: true, Type: i64(), Init: num(0), Span: sp, NameSpan: sp})
	var head []Stmt
	for i, v := range vars {
		if v.Text == "_" {
			continue
		}
		val := ident(c)
		if i == 1 {
			val = elementAt(src, ident(c), sp)
		}
		head = append(head, &VarDeclStmt{Name: v.Text, Init: val, Span: v.Span, NameSpan: v.Span})
	}
	head = append(head, &AssignStmt{Name: c, Value: &BinaryExpr{Op: "+", Left: ident(c), Right: num(1), Span: sp}, Span: sp})
	return &WhileStmt{
		Cond:       &BinaryExpr{Op: "<", Left: ident(c), Right: ident(n), Span: sp},
		Invariants: invs, Decreases: decs, Body: append(head, body...), Span: forSpan,
	}, nil
}

// rangeIndex names the index variable of a range loop and the hidden counter behind it.
func rangeIndex(s *WhileStmt) (index, counter string) {
	cond, _ := s.Cond.(*BinaryExpr)
	if cond == nil || len(s.Body) == 0 {
		return "", ""
	}
	c, _ := cond.Left.(*IdentExpr)
	d, _ := s.Body[0].(*VarDeclStmt)
	if c == nil || d == nil || !strings.HasPrefix(c.Name, d.Name+shadowMark) {
		return "", ""
	}
	if from, ok := d.Init.(*IdentExpr); !ok || from.Name != c.Name {
		return "", ""
	}
	return d.Name, c.Name
}

func elementAt(place, idx Expr, sp Span) Expr {
	if id, ok := place.(*IdentExpr); ok {
		return &IndexExpr{Base: id.Name, Index: idx, Span: sp}
	}
	return &IndexExpr{BaseExpr: copyPlace(place), Index: idx, Span: sp}
}

// copyPlace copies a place whose indexes are names or numbers: two uses must not share nodes.
func copyPlace(e Expr) Expr {
	switch x := e.(type) {
	case *IdentExpr:
		cp := *x
		return &cp
	case *IntLitExpr:
		cp := *x
		return &cp
	case *FieldExpr:
		cp := *x
		cp.X = copyPlace(x.X)
		return &cp
	case *IndexExpr:
		cp := *x
		if x.BaseExpr != nil {
			cp.BaseExpr = copyPlace(x.BaseExpr)
		}
		cp.Index = copyPlace(x.Index)
		cp.Rest = nil
		for _, r := range x.Rest {
			cp.Rest = append(cp.Rest, copyPlace(r))
		}
		return &cp
	}
	return e
}

// checkRange refuses `range e` when e is not a slice.
func (c *Checker) checkRange(s *VarDeclStmt) *Diagnostic {
	src := s.Init.(*CallExpr).Args[0].Expr
	ty, err := c.checkExpr(src)
	if err != nil || ty.Name == "Slice" || ty.Name == "" {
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

// rangeSource is what the loop reads its elements from. As in Go, x shows an element that the
// body has just changed (`xs[j] = v`), but a new slice (`xs = ys`) does not change the loop:
// for that, and for an expression, the loop keeps the slice it started with.
func (p *Parser) rangeSource(src Expr, body []Stmt, copyName string) (Expr, *Diagnostic) {
	sp := src.exprSpan()
	path, isPlace := placePath(src)
	if isPlace {
		elems, whole := placeWrites(body, path)
		whole = whole || len(path) == 1 && p.closureAssigns(path[0])
		if elems && whole {
			return nil, p.fail(sp, "E102_MUT_ALIAS", "the loop body changes elements of the slice it runs over, and also replaces the slice; run over a copy: `all := …` before the loop, then `range all`")
		}
		if elems || !whole && len(path) == 1 {
			p.onceTarget(src, true)
			return src, nil
		}
	}
	p.pending = append(p.pending, &VarDeclStmt{Name: copyName, Init: src, Span: sp, NameSpan: sp})
	return &IdentExpr{Name: copyName, Span: sp}, nil
}

// placePath lists the steps of `a.b[i].c` as a, .b, [], .c.
func placePath(e Expr) ([]string, bool) {
	switch x := e.(type) {
	case *IdentExpr:
		return []string{x.Name}, true
	case *FieldExpr:
		path, ok := placePath(x.X)
		return append(path, "."+x.Field), ok
	case *IndexExpr:
		path, ok := []string{x.Base}, true
		if x.BaseExpr != nil {
			path, ok = placePath(x.BaseExpr)
		}
		for i := 0; i <= len(x.Rest); i++ {
			path = append(path, "[]")
		}
		return path, ok
	}
	return nil, false
}

// placeWrites reports what stmts do to the slice at path: change elements, or replace it whole.
func placeWrites(stmts []Stmt, path []string) (elems, whole bool) {
	write := func(at []string, ok, replaces bool) {
		for i := 0; i < len(at) && i < len(path); i++ {
			ok = ok && at[i] == path[i]
		}
		if !ok {
			return
		}
		if len(at) > len(path) || len(at) == len(path) && !replaces {
			elems = true
		} else if replaces {
			whole = true
		}
	}
	expr := func(e Expr) {
		ce, ok := e.(*CallExpr)
		if !ok {
			return
		}
		for i, a := range ce.Args {
			if a.Mode == ModeMut || i == 0 && builtinEffect(ce.Callee) == builtinMutates {
				at, ok := placePath(a.Expr)
				write(at, ok, false)
			}
		}
	}
	visitStmts(stmts, expr, func(st Stmt) {
		switch s := st.(type) {
		case *AssignStmt:
			write([]string{s.Name}, true, true)
		case *MultiAssignStmt:
			for _, nm := range s.Names {
				write([]string{nm}, true, true)
			}
		case *FieldAssignStmt:
			write([]string{s.Base, "." + s.Field}, true, true)
		case *IndexAssignStmt:
			at, _ := placePath(&IndexExpr{Base: s.Base, Rest: s.Rest})
			write(at, true, true)
		case *WithStmt:
			at, ok := placePath(s.Target)
			if s.Assign {
				step := "[]"
				if f, isField := s.Body[0].(*FieldAssignStmt); isField {
					step = "." + f.Field
				}
				write(append(at, step), ok, true)
			} else if s.IsMut {
				write(at, ok, false)
			}
		}
	})
	return elems, whole
}

// closureAssigns reports whether a closure of the function being parsed may assign name.
func (p *Parser) closureAssigns(name string) bool {
	depth, inside := 0, 0
	for i := p.fnStart; i < len(p.toks); i++ {
		switch t := p.toks[i]; {
		case t.Kind == TokLBrace:
			depth++
		case t.Kind == TokRBrace:
			if depth--; depth == 0 {
				return false
			}
			if depth < inside {
				inside = 0
			}
		case t.Kind == TokIdent && t.Text == "func" && depth > 0 && inside == 0:
			inside = depth + 1
		case t.Kind == TokIdent && t.Text == name && depth > 0 && inside > 0 && depth >= inside:
			k := i + 1
			for k+1 < len(p.toks) && p.toks[k].Kind == TokComma && p.toks[k+1].Kind == TokIdent {
				k += 2
			}
			if p.toks[k].Kind == TokAssign {
				return true
			}
		}
	}
	return false
}

// renameFree renames the variable from in the contract e, except where a quantifier hides it.
func renameFree(e Expr, from, to string) {
	bound := map[Expr]bool{}
	visitExpr(e, func(x Expr) {
		if q, ok := x.(*QuantExpr); ok && (q.KeyVar == from || q.ValVar == from) {
			for _, part := range []Expr{q.Where, q.Body} {
				visitExpr(part, func(y Expr) { bound[y] = true }, nil)
			}
		}
	}, nil)
	visitExpr(e, func(x Expr) {
		if bound[x] {
			return
		}
		switch x := x.(type) {
		case *IdentExpr:
			if x.Name == from {
				x.Name = to
			}
		case *IndexExpr:
			if x.Base == from {
				x.Base = to
			}
		case *SliceExpr:
			if x.Base == from {
				x.Base = to
			}
		}
	}, nil)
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
