package go2ao

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

// Go's *T is Aion's Ref[T] when T is a struct. Aion wants to know where a function writes through a
// parameter: `mut p Ref[T]`, and `f(mut p)` in the call. findPointers finds those parameters.

func ptrElem(ty types.Type) types.Type {
	if ty != nil {
		if p, ok := ty.Underlying().(*types.Pointer); ok {
			return p.Elem()
		}
	}
	return nil
}

func (t *translator) ptrType(n ast.Node, ty *types.Pointer) string {
	if t.loose {
		return t.no(n, "pointer")
	}
	return "Ref[" + t.cell(n, ty.Elem()) + "]"
}

// cell is the struct that a pointer to a value of type ty refers to: Aion has none to a number.
func (t *translator) cell(n ast.Node, ty types.Type) string {
	if _, ok := ty.(*types.TypeParam); ok {
		return t.no(n, "pointer to a type parameter")
	}
	if isStruct(ty) {
		return t.typ(n, ty)
	}
	t.helpers["go_Box"] = "type go_Box[T any] struct {\n    V T\n}"
	return "go_Box[" + t.typ(n, ty) + "]"
}

// fresh makes a pointer to a new variable that holds val.
func (t *translator) fresh(n ast.Node, ty types.Type, val string) string {
	c := t.cell(n, ty)
	if isStruct(ty) {
		return "new(" + val + ")"
	}
	return "new(" + c + "{V: " + val + "})"
}

// varType is the type of the Aion variable for v: a Ref when some `&v` needs one.
func (t *translator) varType(n ast.Node, v types.Object) string {
	if t.boxed[v] {
		return "Ref[" + t.cell(n, v.Type()) + "]"
	}
	return t.typ(n, v.Type())
}

// boxedVar is the variable that e names, when it is a Ref in Aion only.
func (t *translator) boxedVar(e ast.Expr) types.Object {
	if id, ok := unparen(e).(*ast.Ident); ok && t.boxed[t.obj(id)] {
		return t.obj(id)
	}
	return nil
}

// base writes x of x.f: a Ref does as well as the struct.
func (t *translator) base(x ast.Expr) string {
	if s, ok := unparen(x).(*ast.StarExpr); ok && !t.loose {
		return t.expr(s.X)
	}
	if v := t.boxedVar(x); v != nil {
		if isStruct(v.Type()) {
			return t.name(v)
		}
	}
	return t.expr(x)
}

// indexed writes a of a[i], where a may be a pointer to an array.
func (t *translator) indexed(a ast.Expr) string {
	if ptrElem(t.info.TypeOf(a)) != nil {
		return t.expr(a) + ".V"
	}
	return t.operand(a)
}

// noPtr is ty, or the array that ty points to.
func noPtr(ty types.Type) types.Type {
	if e := ptrElem(ty); e != nil {
		if _, ok := e.Underlying().(*types.Array); ok {
			return e
		}
	}
	return ty
}

// crosses reports whether x.f goes through a pointer.
func crosses(sel *types.Selection) bool {
	ty := sel.Recv()
	for i, f := range sel.Index() {
		if e := ptrElem(ty); e != nil {
			return true
		}
		s, ok := ty.Underlying().(*types.Struct)
		if !ok || i == len(sel.Index())-1 && sel.Kind() != types.FieldVal {
			return false
		}
		ty = s.Field(f).Type()
	}
	return false
}

// root is the variable that e is a part of, and whether a pointer lies between them.
func (t *translator) root(e ast.Expr) (*types.Var, bool) {
	through := false
	for {
		switch x := unparen(e).(type) {
		case *ast.Ident:
			v, _ := t.obj(x).(*types.Var)
			return v, through
		case *ast.SelectorExpr:
			sel := t.info.Selections[x]
			if sel == nil {
				return nil, false
			}
			through = through || crosses(sel)
			e = x.X
		case *ast.IndexExpr:
			through, e = through || ptrElem(t.info.TypeOf(x.X)) != nil, x.X
		case *ast.SliceExpr:
			through, e = through || ptrElem(t.info.TypeOf(x.X)) != nil, x.X
		case *ast.StarExpr:
			through, e = true, x.X
		case *ast.UnaryExpr:
			if x.Op != token.AND {
				return nil, through
			}
			e = x.X
		default:
			return nil, through
		}
	}
}

// callee is the function or method that c names, or nil.
func (t *translator) callee(c *ast.CallExpr) *types.Func {
	if sel, ok := unparen(c.Fun).(*ast.SelectorExpr); ok {
		if s := t.info.Selections[sel]; s != nil && s.Kind() == types.MethodVal {
			return s.Obj().(*types.Func).Origin()
		}
		return nil
	}
	if fn := t.target(c.Fun); fn != nil {
		return fn.Origin()
	}
	return nil
}

// writesThrough reports whether fn, or some method that fn may stand for, writes through its receiver.
func (t *translator) writesThrough(fn *types.Func) bool {
	r := fn.Type().(*types.Signature).Recv()
	if r == nil {
		return false
	}
	if _, ok := r.Type().Underlying().(*types.Interface); ok {
		return t.mutNames[fn.Name()]
	}
	return t.through[r]
}

// mutPlaces are the receiver and the arguments of c that it may write through.
func (t *translator) mutPlaces(c *ast.CallExpr) []ast.Expr {
	fn := t.callee(c)
	if fn == nil {
		return nil
	}
	var out []ast.Expr
	if t.writesThrough(fn) {
		out = append(out, unparen(c.Fun).(*ast.SelectorExpr).X)
	}
	ps := fn.Type().(*types.Signature).Params()
	for i, a := range c.Args {
		if i < ps.Len() && t.through[ps.At(i)] {
			out = append(out, a)
		}
	}
	return out
}

func (t *translator) findPointers(f *ast.File) {
	canMut, recvOf := map[*types.Var]bool{}, map[*ast.FuncDecl]*types.Var{}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok {
			sig := t.info.Defs[fd.Name].Type().(*types.Signature)
			for i := 0; i < sig.Params().Len(); i++ {
				canMut[sig.Params().At(i)] = true
			}
			if sig.Recv() != nil {
				canMut[sig.Recv()], recvOf[fd] = true, sig.Recv()
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if u, ok := n.(*ast.UnaryExpr); ok && u.Op == token.AND {
			if id, ok := unparen(u.X).(*ast.Ident); ok {
				t.boxed[t.obj(id)] = true
			}
		}
		return true
	})
	for _, d := range f.Decls { // Aion does not let a function give a `mut p Ref[T]` another value
		if fd, ok := d.(*ast.FuncDecl); ok && (fd.Recv != nil || fd.Name.Name != "main") {
			ast.Inspect(fd, func(n ast.Node) bool {
				for _, l := range t.written(n) {
					if id, ok := unparen(l).(*ast.Ident); ok {
						if v, ok := t.obj(id).(*types.Var); ok && v.Parent() == t.pkg.Scope() && ptrElem(v.Type()) != nil {
							t.boxed[v] = true
						}
					}
				}
				return true
			})
		}
	}
	bare := t.bareReceivers(f, recvOf)
	more := true
	set := func(m map[types.Object]bool, v *types.Var) {
		if !m[v] {
			m[v], more = true, true
		}
	}
	changed := func(v *types.Var) {
		switch {
		case v == nil:
		case ptrElem(v.Type()) != nil && canMut[v]:
			set(t.through, v)
		default:
			set(t.assigned, v)
		}
	}
	for more {
		more = false
		for _, d := range f.Decls {
			fd, _ := d.(*ast.FuncDecl)
			ast.Inspect(d, func(n ast.Node) bool {
				for _, l := range t.written(n) {
					if v, through := t.root(l); through {
						changed(v)
					}
				}
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				for _, l := range t.mutPlaces(c) {
					v, _ := t.root(l)
					changed(v)
				}
				// x.m() is (&x).m() when x is no pointer: then m gets `mut T`
				fn := t.callee(c)
				if fn == nil {
					return true
				}
				if r := fn.Type().(*types.Signature).Recv(); r != nil && ptrElem(r.Type()) != nil {
					sel := unparen(c.Fun).(*ast.SelectorExpr)
					v, _ := t.root(sel.X)
					_, own := unparen(sel.X).(*ast.Ident)
					if own && v != nil && (bare[r] || !isStruct(ptrElem(r.Type()))) && !crosses(t.info.Selections[sel]) && len(t.info.Selections[sel].Index()) == 1 {
						set(t.boxed, v)
					} else if !crosses(t.info.Selections[sel]) || own && fd != nil && v != nil && v == recvOf[fd] && t.byValue[v] {
						set(t.byValue, r)
					}
				}
				return true
			})
		}
		for _, r := range recvOf {
			if t.through[r] {
				for id, o := range t.info.Defs {
					if fn, ok := o.(*types.Func); ok && fn.Type().(*types.Signature).Recv() == r && !t.mutNames[id.Name] {
						t.mutNames[id.Name], more = true, true
					}
				}
			}
		}
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		r := recvOf[fd]
		if r != nil && t.inInterface(fd.Name.Name) {
			ps := t.info.Defs[fd.Name].Type().(*types.Signature).Params()
			for i := 0; i < ps.Len(); i++ {
				if t.through[ps.At(i)] {
					t.no(fd, "pointer that a method of an interface writes through")
				}
			}
		}
		if r != nil && t.byValue[r] && bare[r] {
			t.no(fd, "method that keeps the address of its variable")
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		var ids []ast.Expr
		switch n := n.(type) {
		case *ast.FuncDecl:
			ids = append(names(n.Recv), names(n.Type.Results)...)
		case *ast.FuncLit:
			ids = names(n.Type.Results)
		}
		for _, e := range ids {
			if t.boxedVar(e) != nil {
				t.no(e, "address of a receiver or result")
			}
		}
		return true
	})
}

func names(l *ast.FieldList) (ids []ast.Expr) {
	if l != nil {
		for _, f := range l.List {
			for _, id := range f.Names {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// bareReceivers finds the *T receivers that are used as pointers, not only for their fields and methods.
func (t *translator) bareReceivers(f *ast.File, recvOf map[*ast.FuncDecl]*types.Var) map[*types.Var]bool {
	bare, calls := map[*types.Var]bool{}, map[*types.Var][]*types.Var{}
	for fd, r := range recvOf {
		if ptrElem(r.Type()) == nil || fd.Body == nil {
			continue
		}
		part := map[*ast.Ident]bool{}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			var x ast.Expr
			switch n := n.(type) {
			case *ast.SelectorExpr:
				x = n.X
				if s := t.info.Selections[n]; s != nil && s.Kind() == types.MethodVal && len(s.Index()) == 1 {
					if id, ok := unparen(x).(*ast.Ident); ok && t.info.Uses[id] == types.Object(r) {
						if m := s.Obj().(*types.Func).Origin().Type().(*types.Signature).Recv(); ptrElem(m.Type()) != nil {
							calls[r] = append(calls[r], m)
						}
					}
				}
			case *ast.StarExpr:
				x = n.X
			case *ast.Ident:
				if t.info.Uses[n] == types.Object(r) && !part[n] {
					bare[r] = true
				}
			}
			if x != nil {
				if id, ok := unparen(x).(*ast.Ident); ok {
					part[id] = true
				}
			}
			return true
		})
	}
	for more := true; more; {
		more = false
		for r, ms := range calls {
			for _, m := range ms {
				if bare[m] && !bare[r] {
					bare[r], more = true, true
				}
			}
		}
	}
	return bare
}

// written lists what statement n gives a new value.
func (t *translator) written(n ast.Node) []ast.Expr {
	switch n := n.(type) {
	case *ast.AssignStmt:
		if n.Tok != token.DEFINE {
			return n.Lhs
		}
	case *ast.IncDecStmt:
		return []ast.Expr{n.X}
	case *ast.RangeStmt:
		if n.Tok == token.ASSIGN {
			if n.Value != nil {
				return []ast.Expr{n.Key, n.Value}
			}
			return []ast.Expr{n.Key}
		}
	case *ast.CallExpr:
		if b := t.isBuiltin(n.Fun); (b == "delete" || b == "copy" || b == "clear") && len(n.Args) > 0 {
			return n.Args[:1]
		}
	}
	return nil
}

// isPlace reports whether Aion takes `mut e`: a variable, or a field or element of one.
func (t *translator) isPlace(e ast.Expr) bool {
	switch e := unparen(e).(type) {
	case *ast.Ident:
		_, ok := t.obj(e).(*types.Var)
		return ok
	case *ast.SelectorExpr:
		s := t.info.Selections[e]
		return s != nil && s.Kind() == types.FieldVal && t.isPlace(e.X)
	case *ast.StarExpr:
		return t.isPlace(e.X)
	case *ast.UnaryExpr:
		return e.Op == token.AND && t.boxedVar(e.X) != nil
	case *ast.IndexExpr:
		switch noPtr(t.info.TypeOf(e.X)).Underlying().(type) {
		case *types.Slice, *types.Array:
			return simple(e.Index) && t.isPlace(e.X)
		}
	}
	return false
}

// place writes e for a `mut` receiver or argument of c. A value without a name gets one first: see call.
func (t *translator) place(c *ast.CallExpr, e ast.Expr) string {
	v, _ := t.root(e)
	if t.isPlace(e) && !t.captured(v) {
		return t.base(e)
	}
	for _, a := range c.Args {
		if a != e && !simple(a) {
			t.no(c, "call that writes to a value without a name and has another call in it")
		}
	}
	n := t.temp()
	t.pre = append(t.pre, "var "+n+" "+t.typ(c, t.info.TypeOf(e))+" = "+t.expr(e))
	return n
}

// captured reports whether v is a pointer from outside the closure that is being written. Aion takes a
// write through it for a change of v, and such a closure may not leave its block; a copy of v may.
func (t *translator) captured(v *types.Var) bool {
	return v != nil && t.lit != nil && (v.Pos() < t.lit.Pos() || v.Pos() > t.lit.End()) && (t.boxed[v] || ptrElem(v.Type()) != nil)
}

func isStruct(ty types.Type) bool {
	_, ok := ty.Underlying().(*types.Struct)
	return ok
}

// withPre puts the variables that place made before call.
func (t *translator) withPre(c *ast.CallExpr, pre []string, call string) string {
	in := "\n" + strings.Repeat("    ", t.depth+1)
	res := ""
	switch ty := t.info.TypeOf(c).(type) {
	case nil:
	case *types.Tuple:
		if ty.Len() > 0 {
			t.no(c, "call with several results that writes to a value without a name")
		}
	default:
		res, call = t.typ(c, ty)+" ", "return "+call
	}
	return "func() " + res + "{" + in + strings.Join(pre, in) + in + call + in[:len(in)-4] + "}()"
}

// hoist gives a name to the pointer in l that the write goes through, when l is not a place: m[k].f, f().x
func (t *translator) hoist(l ast.Expr) ast.Expr {
	v, through := t.root(l)
	if t.captured(v) && (through || t.boxed[v]) {
		return t.viaCopy(l, v)
	}
	named := func(x ast.Expr) ast.Expr {
		if ptrElem(t.info.TypeOf(x)) == nil {
			return t.hoist(x)
		}
		n, ty := t.temp(), t.info.TypeOf(x)
		t.line("var %s %s = %s", n, t.typ(l, ty), t.expr(x))
		return t.known(x, n, ty)
	}
	switch x := unparen(l).(type) {
	case *ast.SelectorExpr:
		if !t.isPlace(x) && t.info.Selections[x] != nil {
			return t.onto(x, named(x.X))
		}
	case *ast.StarExpr:
		if !t.isPlace(x) {
			return t.onto(x, named(x.X))
		}
	case *ast.IndexExpr:
		if through && !t.isPlace(x.X) {
			return t.onto(x, t.hoist(x.X))
		}
	}
	return l
}

// onto is the expression e (x.f, *x or x[i]) with another x.
func (t *translator) onto(e, x ast.Expr) ast.Expr {
	var out ast.Expr
	switch e := e.(type) {
	case *ast.SelectorExpr:
		with := *e
		with.X, out = x, &with
		t.info.Selections[&with] = t.info.Selections[e]
	case *ast.StarExpr:
		with := *e
		with.X, out = x, &with
	case *ast.IndexExpr:
		with := *e
		with.X, out = x, &with
	}
	t.info.Types[out] = t.info.Types[e]
	return out
}

// viaCopy writes `var c = v` and gives l with c in the place of v.
func (t *translator) viaCopy(l ast.Expr, v *types.Var) ast.Expr {
	name := t.temp()
	t.line("var %s %s = %s", name, t.varType(l, v), t.name(v))
	c := types.NewVar(l.Pos(), t.pkg, name, v.Type())
	t.names[c], t.boxed[c] = name, t.boxed[v]
	var in func(e ast.Expr) ast.Expr
	in = func(e ast.Expr) ast.Expr {
		switch x := unparen(e).(type) {
		case *ast.Ident:
			id := &ast.Ident{NamePos: x.Pos(), Name: name}
			t.info.Uses[id], t.info.Types[id] = c, types.TypeAndValue{Type: v.Type()}
			return id
		case *ast.SelectorExpr:
			return t.onto(x, in(x.X))
		case *ast.StarExpr:
			return t.onto(x, in(x.X))
		case *ast.IndexExpr:
			return t.onto(x, in(x.X))
		}
		return e
	}
	return in(l)
}

// star writes *p, a copy of what p points to.
func (t *translator) star(e *ast.StarExpr) string {
	if v := t.receiver(e.X); v != "" {
		return v
	}
	return t.load(e, ptrElem(t.info.TypeOf(e.X)), t.expr(e.X))
}

// load writes the value behind pointer p.
func (t *translator) load(e ast.Expr, elem types.Type, p string) string {
	if !isStruct(elem) {
		return p + ".V"
	}
	name, u := t.whole(e, elem)
	fn, fs := "go_load_"+name, []string{}
	for i := 0; i < u.NumFields(); i++ {
		if f := t.name(u.Field(i)); u.Field(i).Name() != "_" {
			fs = append(fs, f+": p."+f)
		}
	}
	t.helpers[fn] = fmt.Sprintf("func %s(p Ref[%s]) %s {\n    return %s{%s}\n}", fn, name, name, name, strings.Join(fs, ", "))
	return fn + "(" + p + ")"
}

// receiver is the name of a receiver that is written as `mut T` though it is a *T in Go, or "".
func (t *translator) receiver(e ast.Expr) string {
	if id, ok := unparen(e).(*ast.Ident); ok && t.byValue[t.obj(id)] {
		return t.name(t.obj(id))
	}
	return ""
}

// storeStar writes *p = val.
func (t *translator) storeStar(e *ast.StarExpr, val string) {
	if v := t.receiver(e.X); v != "" {
		t.line("%s = %s", v, val)
		return
	}
	t.storeAt(e, ptrElem(t.info.TypeOf(e.X)), t.expr(e.X), val)
}

// storeAt puts val behind pointer p.
func (t *translator) storeAt(e ast.Expr, elem types.Type, p, val string) {
	if !isStruct(elem) {
		t.line("%s.V = %s", p, val)
		return
	}
	name, u := t.whole(e, elem)
	fn, body := "go_store_"+name, ""
	for i := 0; i < u.NumFields(); i++ {
		if f := t.name(u.Field(i)); u.Field(i).Name() != "_" {
			body += "    p." + f + " = v." + f + "\n"
		}
	}
	t.helpers[fn] = fmt.Sprintf("func %s(mut p Ref[%s], v %s) {\n%s}", fn, name, name, body)
	t.line("%s(mut %s, %s)", fn, p, val)
}

func (t *translator) whole(e ast.Expr, elem types.Type) (string, *types.Struct) {
	u := elem.Underlying().(*types.Struct)
	name := t.typ(e, elem)
	if u.NumFields() == 0 || strings.Contains(name, "[") {
		t.no(e, "*p of an empty or generic struct")
	}
	return name, u
}

// address writes &x.
func (t *translator) address(e *ast.UnaryExpr) string {
	switch x := unparen(e.X).(type) {
	case *ast.CompositeLit:
		if t.loose {
			break
		}
		return t.fresh(e, t.info.TypeOf(x), t.composite(x))
	case *ast.Ident:
		if v := t.boxedVar(x); v != nil {
			return t.name(v)
		}
		return t.no(e, "address of a variable")
	case *ast.SelectorExpr:
		return t.no(e, "address of a field")
	case *ast.IndexExpr:
		return t.no(e, "address of an element")
	case *ast.StarExpr: // &*p
		if !t.loose {
			return t.expr(x.X)
		}
	}
	return t.no(e, "pointer")
}
