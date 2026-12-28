package go2ao

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

// Channels and goroutines. A channel type of Aion has no direction, and a thread gets no variable
// that changes: Aion itself refuses such a closure, so nothing shared is lost silently.

func (t *translator) chanType(n ast.Node, ty *types.Chan) string {
	if t.loose {
		return t.no(n, "channel")
	}
	if holdsArray(ty.Elem()) { // a closed channel gives the zero value, which would have no elements
		return t.no(n, "channel of arrays")
	}
	return "Chan[" + t.typ(n, ty.Elem()) + "]"
}

// holdsChan reports whether the zero value of ty has a nil channel. In Go that one waits for ever,
// in Aion it acts as a closed one.
func holdsChan(ty types.Type) bool {
	switch u := ty.Underlying().(type) {
	case *types.Chan:
		return true
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if holdsChan(u.Field(i).Type()) {
				return true
			}
		}
	}
	return false
}

// nilChan refuses nil given to a channel by an assignment, a declaration or a call.
func (t *translator) nilChan(n ast.Node) {
	give := func(to types.Type, e ast.Expr) {
		if to != nil && holdsChan(to) && isNil(t.info.TypeOf(e)) {
			t.no(e, "nil channel")
		}
	}
	switch n := n.(type) {
	case *ast.AssignStmt:
		for i, e := range n.Rhs {
			if len(n.Lhs) == len(n.Rhs) {
				give(t.info.TypeOf(n.Lhs[i]), e)
			}
		}
	case *ast.ValueSpec:
		for _, e := range n.Values {
			if n.Type != nil {
				give(t.info.TypeOf(n.Type), e)
			}
		}
	case *ast.CallExpr:
		if sig, ok := t.info.TypeOf(n.Fun).(*types.Signature); ok && !sig.Variadic() && len(n.Args) == sig.Params().Len() {
			for i, e := range n.Args {
				give(sig.Params().At(i).Type(), e)
			}
		}
	}
}

func (t *translator) makeChan(c *ast.CallExpr, ty *types.Chan) string {
	size := ""
	if len(c.Args) > 1 {
		size = t.expr(c.Args[1])
		if t.typ(c, types.Default(t.info.TypeOf(c.Args[1]))) != "i64" {
			size = "i64(" + size + ")"
		}
		size = ", " + size
	}
	return "make(" + t.typ(c, ty) + size + ")"
}

func (t *translator) send(s *ast.SendStmt) {
	t.line(`assert(chan_send(%s, %s) == 0, "panic: send on closed channel")`, t.expr(s.Chan), t.expr(s.Value))
}

// rangeChan opens the loop of `for v := range c`; the caller writes the body and the end.
func (t *translator) rangeChan(s *ast.RangeStmt, set func(ast.Expr, string)) {
	c, v, ok := t.temp(), "_", t.temp()
	if id, name := s.Key.(*ast.Ident); s.Key != nil && !(name && id.Name == "_") {
		v = t.temp()
	}
	t.line("let %s %s = %s", c, t.typ(s, t.info.TypeOf(s.X)), t.expr(s.X))
	t.line("for true {")
	t.depth++
	t.line("%s, %s := chan_recv(%s)", v, ok, c)
	t.line("if !%s {", ok)
	t.line("    break")
	t.line("}")
	t.depth--
	set(s.Key, v)
}

// goStmt starts a thread. Go computes the function and its arguments before the thread runs.
func (t *translator) goStmt(s *ast.GoStmt) {
	c := *s.Call
	fun := unparen(c.Fun)
	if t.isBuiltin(fun) == "copy" {
		t.no(s, "built-in copy in a goroutine")
	}
	if t.info.Types[fun].IsType() {
		t.no(s, "goroutine that converts a value")
	}
	sel, method := fun.(*ast.SelectorExpr)
	method = method && t.info.Selections[sel] != nil && t.info.Selections[sel].Kind() == types.MethodVal
	var fn types.Object
	if method {
		fn = t.info.Selections[sel].Obj().(*types.Func).Origin()
		with := *sel
		with.X = t.bind(sel.X)
		t.info.Selections[&with] = t.info.Selections[sel]
		t.info.Types[&with] = t.info.Types[sel]
		c.Fun = &with
	} else if f := t.target(fun); f != nil {
		fn = f.Origin()
	} else if _, lit := fun.(*ast.FuncLit); !lit && t.isBuiltin(fun) == "" && t.pkgFunc(fun) == "" {
		c.Fun = t.bind(fun)
	}
	for v := range t.needs[fn] {
		if t.assigned[v] {
			t.no(s, "goroutine that uses a package variable")
		}
	}
	c.Args = make([]ast.Expr, len(s.Call.Args))
	for i, a := range s.Call.Args {
		c.Args[i] = t.bind(a)
	}
	t.info.Types[&c] = t.info.Types[s.Call]
	t.line("_ = thread_spawn(func() i64 {")
	t.depth++
	t.stmt(&ast.ExprStmt{X: &c})
	t.line("return 0")
	t.depth--
	t.line("})")
}

// bind computes e now and gives a name for its value; a constant stays as it is.
func (t *translator) bind(e ast.Expr) ast.Expr {
	tv := t.info.Types[e]
	if _, several := tv.Type.(*types.Tuple); tv.Value != nil || tv.IsNil() || several {
		return e
	}
	name := t.temp()
	let := "let"
	if ptrElem(tv.Type) != nil { // the call may write through it
		let = "var"
	}
	t.line("%s %s %s = %s", let, name, t.typ(e, tv.Type), t.expr(e))
	return t.known(e, name, tv.Type)
}

// deferStmt computes now what Go computes now: Aion reads the arguments of a deferred call at the end.
func (t *translator) deferStmt(s *ast.DeferStmt) {
	c := *s.Call
	now := func(e ast.Expr) ast.Expr {
		if _, lit := unparen(e).(*ast.FuncLit); lit || t.steady(e) {
			return e
		}
		if id, ok := unparen(e).(*ast.Ident); ok && t.elems[t.obj(id)] {
			t.no(s, "defer with a slice or map that changes")
		}
		return t.bind(e)
	}
	fun := unparen(c.Fun)
	if sel, ok := fun.(*ast.SelectorExpr); ok {
		if m := t.info.Selections[sel]; m != nil && m.Kind() == types.MethodVal {
			byPtr := isPointer(m.Obj().Type().(*types.Signature).Recv().Type())
			with := *sel
			to := ptrElem(t.info.TypeOf(sel.X))
			if !byPtr && to != nil { // the call works on a copy of *p
				all := &ast.StarExpr{Star: sel.Pos(), X: sel.X}
				t.info.Types[all] = types.TypeAndValue{Type: to}
				with.X = t.bind(all)
			} else if !byPtr || to != nil {
				with.X = now(sel.X)
			} else if _, name := unparen(sel.X).(*ast.Ident); !name {
				t.no(s, "defer of a method on a part of a variable")
			}
			t.info.Selections[&with], t.info.Types[&with] = m, t.info.Types[sel]
			c.Fun = &with
		} else if m != nil && m.Kind() == types.FieldVal {
			c.Fun = now(fun)
		}
	} else if t.target(fun) == nil && t.isBuiltin(fun) == "" && !t.info.Types[fun].IsType() {
		c.Fun = now(fun)
	}
	c.Args = make([]ast.Expr, len(s.Call.Args))
	for i, a := range s.Call.Args {
		c.Args[i] = now(a)
	}
	t.info.Types[&c] = t.info.Types[s.Call]
	t.line("defer %s", t.expr(&c))
}

// steady says whether e has the same value at the end of the function.
func (t *translator) steady(e ast.Expr) bool {
	if tv := t.info.Types[e]; tv.Value != nil || tv.IsNil() {
		return true
	}
	id, ok := unparen(e).(*ast.Ident)
	if !ok {
		return false
	}
	o := t.obj(id)
	_, variable := o.(*types.Var)
	return !variable || !t.assigned[o] && !t.boxed[o]
}

// known is a use of the Aion variable name, which has the type ty.
func (t *translator) known(at ast.Node, name string, ty types.Type) ast.Expr {
	id := &ast.Ident{NamePos: at.Pos(), Name: name}
	v := types.NewVar(at.Pos(), t.pkg, name, ty)
	t.names[v] = name
	t.info.Uses[id] = v
	t.info.Types[id] = types.TypeAndValue{Type: ty}
	return id
}

// received is what `<-c` names, or nil when e is something else.
func received(e ast.Expr) ast.Expr {
	if u, ok := unparen(e).(*ast.UnaryExpr); ok && u.Op == token.ARROW {
		return u.X
	}
	return nil
}

func (t *translator) recvTwo(lhs []string, c ast.Expr) {
	if strings.Trim(strings.Join(lhs, ""), "_") == "" {
		t.line("_ = chan_recv(%s)", t.expr(c))
		return
	}
	t.line("%s := chan_recv(%s)", strings.Join(lhs, ", "), t.expr(c))
}

// selectStmt writes the forms that Aion has: receives, with or without `default`, and one send.
// Go picks one of several ready cases at random, Aion the first: both are allowed.
func (t *translator) selectStmt(s *ast.SelectStmt) {
	var cases []*ast.CommClause
	var def *ast.CommClause
	sends := 0
	for _, c := range s.Body.List {
		c := c.(*ast.CommClause)
		if c.Comm == nil {
			def = c
			continue
		}
		if _, ok := c.Comm.(*ast.SendStmt); ok {
			sends++
		}
		cases = append(cases, c)
	}
	if len(cases) == 0 && def == nil {
		t.line("_ = chan_recv(make(Chan[i64]))") // waits for ever
		return
	}
	if len(cases) == 0 {
		t.line("switch 0 {")
		t.line("default:")
		t.block(def.Body)
		t.line("}")
		return
	}
	if sends > 0 && len(cases) > 1 {
		t.no(s, "select with a send and other cases")
	}
	if sends > 0 {
		c := cases[0].Comm.(*ast.SendStmt)
		if def == nil {
			t.line("switch 1 {")
			t.line("case 1:")
			t.depth++
			t.send(c)
			t.depth--
		} else {
			t.line("switch chan_try_send(%s, %s) {", t.expr(c.Chan), t.expr(c.Value))
			t.line("case 1:")
		}
		t.block(cases[0].Body)
		if def != nil {
			t.line("case 0:")
			t.block(def.Body)
			t.line("default:")
			t.line(`    assert(false, "panic: send on closed channel")`)
		}
		t.line("}")
		return
	}
	chans := make([]string, len(cases))
	for i, c := range cases {
		cases[i], chans[i] = t.boundRecv(c)
	}
	wait := "-1"
	if def != nil {
		wait = "0"
	}
	t.line("switch chan_select(%s) {", strings.Join(append([]string{wait}, chans...), ", "))
	for i, c := range cases {
		t.line("case %d:", i)
		t.depth++
		t.stmt(c.Comm)
		t.depth--
		t.block(c.Body)
	}
	if def != nil {
		t.line("default:")
		t.block(def.Body)
	}
	t.line("}")
}

// boundRecv computes the channel of a receiving case now, and gives the case with its name.
func (t *translator) boundRecv(c *ast.CommClause) (*ast.CommClause, string) {
	var e ast.Expr
	as, assign := c.Comm.(*ast.AssignStmt)
	if assign {
		e = as.Rhs[0]
	} else {
		e = c.Comm.(*ast.ExprStmt).X
	}
	id := t.bind(received(e))
	u := &ast.UnaryExpr{OpPos: e.Pos(), Op: token.ARROW, X: id}
	t.info.Types[u] = t.info.Types[e]
	out := *c
	if assign {
		with := *as
		with.Rhs = []ast.Expr{u}
		out.Comm = &with
	} else {
		out.Comm = &ast.ExprStmt{X: u}
	}
	return &out, t.expr(id)
}
