package go2ao

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

// Every variable has a name of its own in the output (see name), so a Go block that only
// limits names, such as the header of an `if` or `for`, needs no block in Aion.

func (t *translator) stmts(list []ast.Stmt) {
	for _, s := range list {
		t.stmt(s)
	}
}

func (t *translator) block(list []ast.Stmt) {
	t.depth++
	t.stmts(list)
	t.depth--
}

func (t *translator) stmt(s ast.Stmt) {
	if t.loose && t.looseStmt(s) {
		return
	}
	switch s := s.(type) {
	case nil, *ast.EmptyStmt:
	case *ast.BlockStmt:
		t.stmts(s.List)
	case *ast.DeclStmt:
		t.genDecl(s.Decl.(*ast.GenDecl), false)
	case *ast.ExprStmt:
		c, ok := unparen(s.X).(*ast.CallExpr)
		if ch := received(s.X); ch != nil {
			t.line("_ = chan_recv(%s)", t.expr(ch))
			return
		}
		if !ok {
			t.no(s, "statement that is not a call")
		}
		if t.isBuiltin(c.Fun) == "copy" {
			t.line("_ = %s", t.copyCall(c))
			return
		}
		c = t.spread(c).(*ast.CallExpr)
		if !t.callStmt(c) {
			t.lift = true
			text := t.expr(c)
			t.line("%s", text)
		}
	case *ast.AssignStmt:
		t.assign(s)
	case *ast.IncDecStmt:
		op := token.ADD
		if s.Tok == token.DEC {
			op = token.SUB
		}
		t.update(s, s.X, op, "1")
	case *ast.ReturnStmt:
		t.ret(s)
	case *ast.IfStmt:
		t.ifStmt(s)
	case *ast.ForStmt:
		t.within(true, func() { t.forStmt(s) })
	case *ast.RangeStmt:
		t.within(true, func() { t.rangeStmt(s) })
	case *ast.SwitchStmt:
		t.within(false, func() { t.switchStmt(s) })
	case *ast.BranchStmt:
		t.branch(s)
	case *ast.DeferStmt:
		if b := t.isBuiltin(s.Call.Fun); b != "" && b != "close" {
			t.no(s, "defer of a built-in")
		}
		t.deferStmt(s)
	case *ast.LabeledStmt:
		if t.loose { // Aion could not see a mistake in a label
			t.no(s, "label")
		}
		switch s.Stmt.(type) {
		case *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.SelectStmt:
			t.label = s.Label.Name
		}
		t.stmt(s.Stmt)
	case *ast.GoStmt:
		t.goStmt(s)
	case *ast.SendStmt:
		t.send(s)
	case *ast.SelectStmt:
		t.within(false, func() { t.selectStmt(s) })
	case *ast.TypeSwitchStmt:
		t.no(s, "type switch")
	default:
		t.no(s, "statement")
	}
}

func (t *translator) varSpec(s *ast.ValueSpec) {
	if len(s.Values) == 1 && len(s.Names) > 1 {
		lhs := make([]ast.Expr, len(s.Names))
		for i, id := range s.Names {
			lhs[i] = id
		}
		t.multi(s, lhs, s.Values[0], true)
		return
	}
	if len(s.Names) > 1 && len(s.Values) > 0 {
		lhs := make([]ast.Expr, len(s.Names))
		for i, id := range s.Names {
			lhs[i] = id
		}
		t.parallel(s, lhs, s.Values, true)
		return
	}
	for i, id := range s.Names {
		if len(s.Values) == 0 {
			if id.Name != "_" {
				ty := t.info.Defs[id].Type()
				if holdsChan(ty) && !t.assigned[t.info.Defs[id]] {
					t.no(s, "nil channel")
				}
				val := t.zero(s, ty)
				if t.boxed[t.info.Defs[id]] {
					val = t.fresh(s, ty, val)
				}
				t.line("var %s %s = %s", t.name(t.info.Defs[id]), t.varType(s, t.info.Defs[id]), val)
				t.keep(t.info.Defs[id])
			}
			continue
		}
		t.declare(id, t.expr(s.Values[i]), s.Values[i])
	}
}

// declare makes a new variable, always with its type, so that Aion does not choose another.
func (t *translator) declare(id *ast.Ident, val string, from ...ast.Expr) {
	o := t.info.Defs[id]
	if id.Name == "_" || o == nil {
		t.line("_ = %s", val)
		return
	}
	if t.boxed[o] {
		t.line("var %s %s = %s", t.name(o), t.varType(id, o), t.fresh(id, o.Type(), val))
		return
	}
	if len(from) > 0 && !t.assigned[o] { // a closure that changes outer variables may not go into a `var`
		fn := t.target(from[0])
		if _, lit := unparen(from[0]).(*ast.FuncLit); lit || fn != nil || t.isMethodValue(from[0]) {
			t.line("%s := %s", t.name(o), val)
			t.keep(o)
			return
		}
	}
	t.line("var %s %s = %s", t.name(o), t.typ(id, o.Type()), val)
	t.keep(o)
}

func (t *translator) assign(s *ast.AssignStmt) {
	define := s.Tok == token.DEFINE
	if s.Tok != token.ASSIGN && !define {
		t.update(s, s.Lhs[0], opOf[s.Tok], t.expr(s.Rhs[0]), s.Rhs[0])
		return
	}
	switch {
	case len(s.Lhs) == 1:
		if c, ok := unparen(s.Rhs[0]).(*ast.CallExpr); ok && t.isBuiltin(c.Fun) == "copy" {
			t.store(s.Lhs[0], t.copyCall(c), define)
			return
		}
		if with := t.spread(s.Rhs[0]); with != s.Rhs[0] && simple(s.Lhs[0]) {
			t.store(s.Lhs[0], t.expr(with), define)
			return
		}
		if id, ok := s.Lhs[0].(*ast.Ident); ok && define {
			t.declare(id, t.expr(s.Rhs[0]), s.Rhs[0])
			return
		}
		t.store(s.Lhs[0], t.expr(s.Rhs[0]), false)
	case len(s.Rhs) == 1:
		r := s.Rhs[0]
		if !slices.ContainsFunc(s.Lhs, func(l ast.Expr) bool { return !simple(l) }) {
			r = t.spread(r)
		}
		t.multi(s, s.Lhs, r, define)
	default:
		t.parallel(s, s.Lhs, s.Rhs, define)
	}
}

var opOf = map[token.Token]token.Token{token.ADD_ASSIGN: token.ADD, token.SUB_ASSIGN: token.SUB, token.MUL_ASSIGN: token.MUL,
	token.QUO_ASSIGN: token.QUO, token.REM_ASSIGN: token.REM, token.AND_ASSIGN: token.AND, token.OR_ASSIGN: token.OR,
	token.XOR_ASSIGN: token.XOR, token.SHL_ASSIGN: token.SHL, token.SHR_ASSIGN: token.SHR, token.AND_NOT_ASSIGN: token.AND_NOT}

// store writes `l = val`, or declares l when `:=` makes it new.
func (t *translator) store(l ast.Expr, val string, define bool) {
	l = unparen(l)
	if id, ok := l.(*ast.Ident); ok && (id.Name == "_" || define && t.info.Defs[id] != nil) {
		t.declare(id, val)
		return
	}
	if !t.loose {
		l = t.hoist(l)
		if s, ok := l.(*ast.StarExpr); ok {
			t.storeStar(s, val)
			return
		}
		if v := t.boxedVar(l); v != nil {
			t.storeAt(l, v.Type(), t.name(v), val)
			return
		}
	}
	if ix, ok := l.(*ast.IndexExpr); ok {
		if _, isMap := t.info.TypeOf(ix.X).Underlying().(*types.Map); isMap {
			t.line("map_set(mut %s, %s, %s)", t.expr(ix.X), t.expr(ix.Index), val)
			return
		}
	}
	t.line("%s = %s", t.expr(l), val)
}

// inPlace writes `l op= r` as it is, where Aion computes the same thing.
func (t *translator) inPlace(l ast.Expr, op token.Token, r string, rx ast.Expr) bool {
	switch x := unparen(l).(type) {
	case *ast.Ident:
	case *ast.IndexExpr:
		_, slice := t.info.TypeOf(x.X).Underlying().(*types.Slice)
		_, name := unparen(x.X).(*ast.Ident)
		if !slice || !name || t.acts(rx) { // Go reads the index after the call in rx
			return false
		}
	case *ast.SelectorExpr:
		if _, name := unparen(x.X).(*ast.Ident); !name {
			return false
		}
	default:
		return false
	}
	b, ok := t.info.TypeOf(l).Underlying().(*types.Basic)
	if !ok || t.loose || t.boxedVar(l) != nil {
		return false
	}
	switch op {
	case token.ADD, token.SUB, token.MUL, token.QUO, token.REM, token.AND, token.OR, token.XOR:
	case token.SHL, token.SHR:
		switch b.Kind() {
		case types.Int, types.Int64:
			r = "i64(" + r + ")"
		case types.Uint, types.Uint64:
			r = "u64(" + r + ")"
		default:
			return false
		}
	default:
		return false
	}
	t.line("%s %s= %s", t.expr(l), op, r)
	return true
}

// update writes `l op= r`. l may appear twice in the output, so computing it must do nothing else.
func (t *translator) update(n ast.Node, l ast.Expr, op token.Token, r string, rx ...ast.Expr) {
	if !simple(l) {
		t.no(n, "assignment like += whose target has a call")
	}
	if len(rx) > 0 && t.inPlace(l, op, r, rx[0]) {
		return
	}
	ty := t.info.TypeOf(l)
	var count types.Type = ty
	if len(rx) > 0 {
		count = t.info.TypeOf(rx[0])
		if t.acts(rx[0]) { // Go reads l after it
			first := t.temp()
			t.line("var %s %s = %s", first, t.typ(n, count), r)
			r = first
		}
	}
	t.store(l, t.binary(n, op, t.expr(l), r, ty, count), false)
}

// acts reports whether e calls a function or receives, so that computing it may change a variable.
func (t *translator) acts(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			found = found || !t.info.Types[x.Fun].IsType() && t.isBuiltin(x.Fun) == ""
		case *ast.UnaryExpr:
			found = found || x.Op == token.ARROW
		}
		return true
	})
	return found
}

// simple reports whether e can be computed twice without a visible effect.
func simple(e ast.Expr) bool {
	ok := true
	ast.Inspect(e, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.CallExpr, *ast.FuncLit, *ast.UnaryExpr:
			ok = false
		}
		return ok
	})
	return ok
}

// multi is `a, b = f()` and `v, ok = m[k]`.
func (t *translator) multi(n ast.Node, lhs []ast.Expr, r ast.Expr, define bool) {
	switch r := unparen(r).(type) {
	case *ast.CallExpr:
		tup := t.info.TypeOf(r).(*types.Tuple)
		names := make([]string, len(lhs))
		for i, l := range lhs {
			names[i] = "_"
			if id, ok := l.(*ast.Ident); !ok || id.Name != "_" {
				names[i] = t.temp()
			}
		}
		lhs = t.targets(n, lhs)
		if strings.Trim(strings.Join(names, ""), "_") == "" {
			t.line("%s = %s", strings.Join(names, ", "), t.call(r, true))
			return
		}
		t.line("%s := %s", strings.Join(names, ", "), t.call(r, true))
		for i, l := range lhs {
			if names[i] != "_" {
				_ = tup.At(i)
				t.store(l, names[i], define)
			}
		}
	case *ast.IndexExpr:
		m, ok := t.info.TypeOf(r.X).Underlying().(*types.Map)
		if !ok || holdsArray(m.Elem()) {
			t.no(n, "generics")
		}
		lhs = t.targets(n, lhs)
		k, v, has := t.temp(), t.temp(), t.temp()
		t.line("var %s %s = %s", k, t.typ(n, m.Key()), t.expr(r.Index))
		x := t.expr(r.X)
		t.line("var %s %s = map_get(%s, %s)", v, t.typ(n, m.Elem()), x, k)
		t.line("var %s bool = map_has(%s, %s)", has, x, k)
		t.store(lhs[0], v, define)
		t.store(lhs[1], has, define)
	case *ast.TypeAssertExpr:
		t.no(n, "type assertion")
	case *ast.UnaryExpr: // v, ok = <-c
		names := make([]string, 2)
		for i, l := range lhs {
			names[i] = "_"
			if id, ok := l.(*ast.Ident); !ok || id.Name != "_" {
				names[i] = t.temp()
			}
		}
		lhs = t.targets(n, lhs)
		t.recvTwo(names, r.X)
		for i, l := range lhs {
			if names[i] != "_" {
				t.store(l, names[i], define)
			}
		}
	default:
		t.no(n, "statement")
	}
}

// targets computes the i of a[i] in `i, a[i] = …` first, as Go does, and refuses other targets like that.
func (t *translator) targets(n ast.Node, lhs []ast.Expr) []ast.Expr {
	lhs = append([]ast.Expr{}, lhs...)
	set := map[types.Object]bool{}
	for _, l := range lhs {
		if id, ok := unparen(l).(*ast.Ident); ok {
			set[t.obj(id)] = true
		}
	}
	uses := func(e ast.Expr) bool {
		found := false
		ast.Inspect(e, func(m ast.Node) bool {
			id, ok := m.(*ast.Ident)
			found = found || ok && set[t.obj(id)]
			return true
		})
		return found
	}
	for i, l := range lhs {
		if _, ok := unparen(l).(*ast.Ident); ok {
			continue
		}
		if ix, ok := unparen(l).(*ast.IndexExpr); ok && !t.loose && uses(ix.Index) && !uses(ix.X) {
			ty := types.Default(t.info.TypeOf(ix.Index))
			v := types.NewVar(ix.Pos(), t.pkg, "", ty)
			id := &ast.Ident{NamePos: ix.Index.Pos(), Name: t.temp()}
			t.names[v], t.info.Uses[id], t.info.Types[id] = id.Name, v, types.TypeAndValue{Type: ty}
			t.line("var %s %s = %s", id.Name, t.typ(n, ty), t.expr(ix.Index))
			l = &ast.IndexExpr{X: ix.X, Lbrack: ix.Lbrack, Index: id, Rbrack: ix.Rbrack}
			lhs[i] = l
			t.info.Types[l] = t.info.Types[ix]
		}
		if uses(l) {
			t.no(n, "assignment whose targets depend on each other")
		}
		if !simple(l) {
			t.no(n, "assignment of several values to a target with a call")
		}
	}
	return lhs
}

// together reports whether Aion does `lhs = rhs` in one statement as Go does: variables and
// elements of slices that are variables, and no call, which could change what is read before it.
func (t *translator) together(lhs, rhs []ast.Expr) bool {
	set := map[types.Object]bool{}
	for _, l := range lhs {
		id, name := unparen(l).(*ast.Ident)
		if name && (id.Name == "_" || t.boxedVar(l) != nil) {
			return false
		}
		if name {
			set[t.obj(id)] = true
		}
	}
	for i, l := range lhs {
		if ix, ok := unparen(l).(*ast.IndexExpr); ok {
			id, name := unparen(ix.X).(*ast.Ident)
			_, slice := t.info.TypeOf(ix.X).Underlying().(*types.Slice)
			if !name || !slice || set[t.obj(id)] || t.boxedVar(ix.X) != nil || !simple(ix.Index) {
				return false
			}
		} else if _, name := unparen(l).(*ast.Ident); !name {
			return false
		}
		if !simple(rhs[i]) || isNil(t.info.TypeOf(rhs[i])) || !types.Identical(t.info.TypeOf(l), t.info.TypeOf(rhs[i])) {
			return false
		}
	}
	return !t.loose
}

// parallel is `a, b = b, a`: all values first, then the stores from left to right.
func (t *translator) parallel(n ast.Node, lhs, rhs []ast.Expr, define bool) {
	if !define && t.together(lhs, rhs) {
		var ls, rs []string
		for i := range lhs {
			ls, rs = append(ls, t.expr(lhs[i])), append(rs, t.expr(rhs[i]))
		}
		t.line("%s = %s", strings.Join(ls, ", "), strings.Join(rs, ", "))
		return
	}
	lhs = t.targets(n, lhs)
	vals := make([]string, len(rhs))
	for i, r := range rhs {
		ty := t.info.TypeOf(lhs[i])
		if id, ok := lhs[i].(*ast.Ident); ok && id.Name == "_" || ty == nil {
			ty = types.Default(t.info.TypeOf(r))
		}
		if isNil(ty) {
			t.no(n, "nil given to _")
		}
		vals[i] = t.temp()
		t.line("var %s %s = %s", vals[i], t.typ(n, ty), t.expr(r))
	}
	for i, l := range lhs {
		t.store(l, vals[i], define)
	}
}

func isNil(ty types.Type) bool {
	b, ok := ty.(*types.Basic)
	return ok && b.Kind() == types.UntypedNil
}

func (t *translator) ret(s *ast.ReturnStmt) {
	switch {
	case t.fn.late: // the deferred calls may still change the results
		if len(s.Results) > 0 {
			lhs := make([]ast.Expr, len(t.fn.namedIds))
			for i, id := range t.fn.namedIds {
				lhs[i] = id
			}
			switch {
			case len(lhs) == 1:
				t.store(lhs[0], t.expr(t.spread(s.Results[0])), false)
			case len(s.Results) == 1:
				t.multi(s, lhs, s.Results[0], false)
			default:
				t.parallel(s, lhs, s.Results, false)
			}
		}
		t.line("return")
	case len(s.Results) == 0 && len(t.fn.named) > 0:
		t.line("return %s", strings.Join(t.fn.named, ", "))
	case len(s.Results) == 1 && t.fn.results.Len() > 1:
		t.line("return %s", t.call(unparen(t.spread(s.Results[0])).(*ast.CallExpr), true))
	default:
		var rs []string
		for _, r := range s.Results {
			if len(s.Results) == 1 {
				if c, ok := unparen(r).(*ast.CallExpr); ok && t.isBuiltin(c.Fun) == "copy" {
					rs = append(rs, t.copyCall(c))
					continue
				}
				r = t.spread(r)
			}
			rs = append(rs, t.expr(r))
		}
		t.line("%s", strings.TrimSpace("return "+strings.Join(rs, ", ")))
	}
}

func (t *translator) ifStmt(s *ast.IfStmt) {
	t.stmt(s.Init)
	t.line("if %s {", t.expr(s.Cond))
	t.block(s.Body.List)
	for s.Else != nil {
		next, ok := s.Else.(*ast.IfStmt)
		if !ok || next.Init != nil {
			break
		}
		t.line("} else if %s {", t.expr(next.Cond))
		t.block(next.Body.List)
		s = next
	}
	if s.Else != nil {
		t.line("} else {")
		t.block([]ast.Stmt{s.Else})
	}
	t.line("}")
}

func (t *translator) forStmt(s *ast.ForStmt) {
	t.stmt(s.Init)
	var again []string // each round has a variable of its own, with an address of its own
	if as, ok := s.Init.(*ast.AssignStmt); ok && as.Tok == token.DEFINE {
		for _, l := range as.Lhs {
			if v := t.boxedVar(l); v != nil {
				again = append(again, t.name(v)+" = "+t.fresh(l, v.Type(), t.load(l, v.Type(), t.name(v))))
			}
		}
	}
	cond := "true"
	if s.Cond != nil {
		cond = t.expr(s.Cond)
	}
	t.line("for %s {", cond)
	t.loopBody(s.Body, func() {
		for _, a := range again {
			t.line("%s", a)
		}
		if s.Post != nil {
			t.stmt(s.Post)
		}
	})
	t.line("}")
}

// loopBody writes the body; next is what runs before each later pass, `continue` included.
func (t *translator) loopBody(b *ast.BlockStmt, next func()) {
	t.loops = append(t.loops, next)
	t.block(b.List)
	t.loops = t.loops[:len(t.loops)-1]
	if k := len(b.List); k > 0 {
		switch s := b.List[k-1].(type) {
		case *ast.BranchStmt, *ast.ReturnStmt:
			_ = s
			return
		}
	}
	t.depth++
	next()
	t.depth--
}

func (t *translator) rangeStmt(s *ast.RangeStmt) {
	define := s.Tok == token.DEFINE
	blank := func(e ast.Expr) bool {
		id, ok := e.(*ast.Ident)
		return e == nil || ok && id.Name == "_"
	}
	none := func() {}
	set := func(e ast.Expr, val string) {
		if !blank(e) {
			t.depth++
			t.store(e, val, define)
			t.depth--
		}
	}
	switch u := noPtr(t.info.TypeOf(s.X)).Underlying().(type) {
	case *types.Slice, *types.Array:
		_, star := unparen(s.X).(*ast.StarExpr)
		if _, array := u.(*types.Array); array && (star || ptrElem(t.info.TypeOf(s.X)) != nil) {
			if blank(s.Value) { // Go does not look behind the pointer
				t.no(s, "range over a pointer to an array")
			}
		}
		i, x := t.temp(), t.temp()
		switch {
		case blank(s.Value) && blank(s.Key):
			t.line("for range %s {", t.expr(s.X))
		case blank(s.Value):
			t.line("for %s := range %s {", i, t.expr(s.X))
		case blank(s.Key):
			t.line("for _, %s := range %s {", x, t.indexed(s.X))
		default:
			t.line("for %s, %s := range %s {", i, x, t.indexed(s.X))
		}
		set(s.Key, i)
		set(s.Value, x)
	case *types.Basic:
		if u.Info()&types.IsInteger == 0 {
			t.helpers["go_runes"] = helperRunes
			rs, i, r := t.temp(), "_", "_"
			if !blank(s.Key) {
				i = t.temp()
			}
			if !blank(s.Value) {
				r = t.temp()
			}
			t.line("var %s go_Runes = go_runes(%s)", rs, t.expr(s.X))
			t.line("for %s, %s := range %s.Rs {", i, r, rs)
			set(s.Key, rs+".At["+i+"]")
			set(s.Value, r)
			break
		}
		i, n := t.temp(), t.temp()
		ty := t.typ(s, types.Default(t.info.TypeOf(s.X)))
		t.line("var %s %s = %s", n, ty, t.expr(s.X))
		t.line("var %s %s = 0", i, ty)
		t.line("for %s < %s {", i, n)
		set(s.Key, i)
		t.depth++
		t.line("%s += 1", i)
		t.depth--
	case *types.Map:
		deletes := false
		ast.Inspect(s.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && (t.isBuiltin(c.Fun) == "delete" || t.isBuiltin(c.Fun) == "clear") {
				deletes = true
				if t.loose {
					t.no(s, "delete in a range over a map")
				}
			}
			return true
		})
		if !simple(s.X) {
			t.no(s, "range over a map that a call returns")
		}
		ast.Inspect(s.Body, func(n ast.Node) bool {
			if as, ok := n.(*ast.AssignStmt); ok {
				for _, l := range as.Lhs {
					if types.ExprString(unparen(l)) == types.ExprString(unparen(s.X)) {
						t.no(s, "range over a map that the body replaces")
					}
				}
			}
			return true
		})
		k := t.temp()
		m := t.expr(s.X)
		if blank(s.Key) && blank(s.Value) && !deletes {
			t.line("for range map_keys(%s) {", m)
		} else {
			t.line("for _, %s := range map_keys(%s) {", k, m)
		}
		if deletes { // Go does not reach a deleted key
			t.line("    if !map_has(%s, %s) {", m, k)
			t.line("        continue")
			t.line("    }")
		}
		set(s.Key, k)
		if !blank(s.Value) {
			set(s.Value, "map_get("+m+", "+k+")")
		}
	case *types.Pointer:
		t.no(s, "pointer")
	case *types.Chan:
		t.rangeChan(s, set)
	default:
		t.no(s, "range over a function")
	}
	t.loopBody(s.Body, none)
	t.line("}")
}

func (t *translator) switchStmt(s *ast.SwitchStmt) {
	t.stmt(s.Init)
	tag, on := "", ""
	if s.Tag != nil {
		if _, ok := t.info.TypeOf(s.Tag).Underlying().(*types.Basic); ok {
			tag = t.expr(s.Tag) + " "
		} else if t.loose {
			t.no(s, "switch on a value that is not a number, string or bool")
		} else { // compared case by case
			on = t.temp()
			t.line("var %s %s = %s", on, t.typ(s, t.info.TypeOf(s.Tag)), t.expr(s.Tag))
			if !slices.ContainsFunc(s.Body.List, func(c ast.Stmt) bool { return c.(*ast.CaseClause).List != nil }) {
				t.line("_ = %s", on)
			}
		}
	}
	t.line("switch %s{", tag)
	for _, c := range s.Body.List {
		c := c.(*ast.CaseClause)
		if c.List == nil {
			t.line("default:")
		} else {
			var vs []string
			for _, v := range c.List {
				switch vt := t.info.TypeOf(v); {
				case on == "":
					vs = append(vs, t.expr(v))
				case isNil(vt):
					vs = append(vs, "("+on+" == nil)")
				case !types.Identical(vt, t.info.TypeOf(s.Tag)):
					t.no(v, "interface compared with a value")
				default:
					vs = append(vs, t.equal(v, vt, on, t.expr(v)))
				}
			}
			t.line("case %s:", strings.Join(vs, ", "))
		}
		t.block(c.Body)
	}
	t.line("}")
}

// callStmt handles calls that are statements in Aion, and reports whether it did.
func (t *translator) callStmt(c *ast.CallExpr) bool {
	switch t.isBuiltin(c.Fun) {
	case "print", "println":
		t.print(c, c.Args, t.isBuiltin(c.Fun) == "println", true)
		return true
	case "panic":
		msg := `"panic"`
		if v := t.info.Types[c.Args[0]].Value; v != nil && v.Kind() == constant.String {
			msg = t.str(c, "panic: "+constant.StringVal(v))
		} else if _, basic := t.info.TypeOf(c.Args[0]).Underlying().(*types.Basic); basic {
			t.line("print_str(%s)", t.text(c, c.Args[0], false))
		} else {
			t.no(c, "panic with a value that is not a number or string")
		}
		t.line("assert(false, %s)", msg)
		return true
	case "clear":
		t.clearStmt(c)
		return true
	case "delete":
		t.line("_ = map_del(mut %s, %s)", t.expr(c.Args[0]), t.expr(c.Args[1]))
		return true
	}
	if t.waits(c, t.pkgFunc(c.Fun)) {
		return true
	}
	switch t.pkgFunc(c.Fun) {
	case "fmt.Println":
		t.print(c, c.Args, true, false)
		return true
	case "fmt.Printf", "fmt.Print":
		if c.Ellipsis.IsValid() {
			t.no(c, "call with ...")
		}
		t.line("print_str(%s)", t.format(c))
		return true
	case "os.Exit": // reached only when a Go test fails
		if v := t.info.Types[c.Args[0]].Value; v == nil || v.ExactString() == "0" {
			t.no(c, "os.Exit(0)")
		}
		t.line(`assert(false, "os.Exit")`)
		return true
	}
	return false
}

func (t *translator) print(n *ast.CallExpr, args []ast.Expr, ln, builtin bool) {
	if n.Ellipsis.IsValid() {
		t.no(n, "call with ...")
	}
	var parts []string
	for i, a := range args {
		if i > 0 && ln {
			parts = append(parts, `" "`)
		}
		parts = append(parts, t.text(n, a, builtin))
	}
	if ln {
		parts = append(parts, `"\n"`)
	}
	if len(parts) > 0 {
		t.line("print_str(%s)", strings.Join(parts, " + "))
	}
}
