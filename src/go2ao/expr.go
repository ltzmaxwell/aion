package go2ao

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"
)

func (t *translator) isBuiltin(f ast.Expr) string {
	if id, ok := unparen(f).(*ast.Ident); ok {
		if b, ok := t.info.Uses[id].(*types.Builtin); ok {
			return b.Name()
		}
	}
	return ""
}

// pkgFunc is "fmt.Println" for a function of another package, else "".
func (t *translator) pkgFunc(f ast.Expr) string {
	if sel, ok := unparen(f).(*ast.SelectorExpr); ok {
		if o, ok := t.info.Uses[sel.Sel].(*types.Func); ok && o.Pkg() != t.pkg && o.Type().(*types.Signature).Recv() == nil {
			return o.Pkg().Path() + "." + o.Name()
		}
	}
	return ""
}

func (t *translator) exprs(es []ast.Expr) string {
	var out []string
	for _, e := range es {
		out = append(out, t.expr(e))
	}
	return strings.Join(out, ", ")
}

func (t *translator) expr(e ast.Expr) string {
	if tv := t.info.Types[e]; tv.Value != nil {
		if c, ok := e.(*ast.CallExpr); ok && t.loose {
			if sel, ok := unparen(c.Fun).(*ast.SelectorExpr); ok {
				return t.no(e, "package "+t.info.Uses[sel.Sel].Pkg().Path())
			}
			if t.info.Types[c.Fun].IsType() && isInteger(tv.Type) { // the type decides what the operator beside it does
				return t.typ(e, tv.Type) + "(" + t.constExpr(e, tv) + ")"
			}
		}
		return t.constExpr(e, tv)
	}
	if t.loose {
		if s, ok := t.looseExpr(e); ok {
			return s
		}
	}
	switch e := e.(type) {
	case *ast.ParenExpr:
		return "(" + t.expr(e.X) + ")"
	case *ast.Ident:
		return t.ident(e)
	case *ast.CallExpr:
		return t.call(e, false)
	case *ast.BinaryExpr:
		return t.binExpr(e)
	case *ast.UnaryExpr:
		return t.unary(e)
	case *ast.SelectorExpr:
		sel := t.info.Selections[e]
		if sel == nil {
			return t.no(e, "package "+t.info.Uses[e.Sel].Pkg().Path())
		}
		if sel.Kind() != types.FieldVal {
			return t.methodValue(e, sel)
		}
		if t.loose && len(sel.Index()) > 1 {
			return t.no(e, "embedded field")
		}
		return t.base(e.X) + t.path(e, sel.Recv(), sel.Index()) + "." + t.name(sel.Obj())
	case *ast.IndexExpr:
		switch u := noPtr(t.info.TypeOf(e.X)).Underlying().(type) {
		case *types.Slice, *types.Array:
			return t.indexed(e.X) + "[" + t.expr(e.Index) + "]"
		case *types.Map:
			if holdsArray(u.Elem()) {
				return t.no(e, "map of arrays")
			}
			return "map_get(" + t.expr(e.X) + ", " + t.expr(e.Index) + ")"
		case *types.Basic:
			return "u8(" + t.operand(e.X) + "[" + t.expr(e.Index) + "])"
		case *types.Signature:
			if id, ok := unparen(e.X).(*ast.Ident); ok && !t.loose {
				return t.funcValue(e, id)
			}
			return t.no(e, "generic function used as a value")
		default:
			return t.no(e, fmt.Sprintf("index of %v", u))
		}
	case *ast.SliceExpr:
		if e.Slice3 {
			return t.no(e, "slice with a capacity")
		}
		switch noPtr(t.info.TypeOf(e.X)).Underlying().(type) {
		case *types.Slice, *types.Basic, *types.Array:
		default:
			return t.no(e, "pointer")
		}
		lo, hi := "", ""
		if e.Low != nil {
			lo = t.expr(e.Low)
		}
		if e.High != nil {
			hi = t.expr(e.High)
		}
		return t.indexed(e.X) + "[" + lo + ":" + hi + "]"
	case *ast.CompositeLit:
		return t.composite(e)
	case *ast.FuncLit:
		sig := t.info.TypeOf(e).(*types.Signature)
		defer func(old *ast.FuncLit) { t.lit = old }(t.lit)
		t.lit = e
		params, body := t.funcParts(e, e.Type, sig, e.Body)
		return "func(" + params + ") " + spaced(t.resultType(e, sig.Results())) + "{\n" + body + strings.Repeat("    ", t.depth) + "}"
	case *ast.StarExpr:
		if t.loose {
			return t.no(e, "pointer")
		}
		return t.star(e)
	case *ast.TypeAssertExpr:
		return t.no(e, "type assertion")
	}
	return t.no(e, fmt.Sprintf("expression %T", e))
}

// methodCall turns T.m(x, …) into x.m(…), or gives nil.
func (t *translator) methodCall(c *ast.CallExpr, sel *ast.SelectorExpr, s *types.Selection) *ast.CallExpr {
	if t.loose || len(c.Args) == 0 || !types.Identical(t.info.TypeOf(c.Args[0]), s.Recv()) {
		return nil
	}
	val := types.NewMethodSet(s.Recv()).Lookup(s.Obj().Pkg(), s.Obj().Name())
	if val == nil {
		return nil
	}
	fun := &ast.SelectorExpr{X: c.Args[0], Sel: sel.Sel}
	m := &ast.CallExpr{Fun: fun, Lparen: c.Lparen, Args: c.Args[1:], Ellipsis: c.Ellipsis, Rparen: c.Rparen}
	t.info.Selections[fun] = val
	t.info.Types[fun] = types.TypeAndValue{Type: val.Type()}
	t.info.Types[m] = t.info.Types[c]
	return m
}

// methodValue writes x.m or T.m, used as a value, as a function that calls the method.
func (t *translator) methodValue(e *ast.SelectorExpr, sel *types.Selection) string {
	fn := sel.Obj().(*types.Func)
	sig := sel.Type().(*types.Signature)
	recv := fn.Type().(*types.Signature).Recv().Type()
	x := unparen(e.X)
	for {
		if s, ok := x.(*ast.SelectorExpr); ok && sel.Kind() == types.MethodVal {
			x = unparen(s.X)
			continue
		}
		break
	}
	_, isName := x.(*ast.Ident) // anything else must be computed now, not in each call
	switch {
	case !t.loose && isPointer(sel.Recv()) && sel.Kind() == types.MethodVal && t.writesThrough(fn):
		return t.no(e, "method value that writes through a pointer")
	case t.loose || sig.Variadic() || sig.Results().Len() > 1 || t.plainMethod(e, fn.Origin()) || sel.Kind() == types.MethodVal && !isName:
		return t.no(e, "method used as a value")
	case isPointer(recv) || isPointer(sel.Recv()):
		return t.no(e, "method of a pointer used as a value")
	}
	var ps, args []string
	for i := 0; i < sig.Params().Len(); i++ {
		n := t.temp()
		ps = append(ps, n+" "+t.typ(e, sig.Params().At(i).Type()))
		args = append(args, n)
	}
	if vs := t.varArgs(fn.Origin()); vs != "" {
		args = append(args, vs)
	}
	on := ""
	if sel.Kind() == types.MethodExpr {
		on, args = args[0], args[1:]
	} else {
		on = t.expr(e.X)
	}
	call := on + t.path(e, sel.Recv(), sel.Index()) + "." + t.method(fn.Origin()) + "(" + strings.Join(args, ", ") + ")"
	return t.wrapper(e, sig, ps, call)
}

func (t *translator) ident(e *ast.Ident) string {
	o := t.obj(e)
	if _, ok := o.(*types.Nil); ok {
		return "nil"
	}
	if t.boxed[o] {
		return t.load(e, o.Type(), t.name(o))
	}
	if fn, ok := o.(*types.Func); ok && !t.loose {
		if fn.Pkg() == t.pkg && (fn.Type().(*types.Signature).TypeParams().Len() > 0 || len(t.needs[fn]) > 0) {
			return t.funcValue(e, e)
		}
	}
	return t.name(o)
}

func fitsI64(v constant.Value) bool {
	if v.Kind() != constant.Int {
		return false
	}
	_, ok := constant.Int64Val(v)
	return ok
}

// constExpr keeps the shape of integer arithmetic, so that Aion computes it too;
// any other constant is written as the value Go found.
func (t *translator) constExpr(e ast.Expr, tv types.TypeAndValue) string {
	b, _ := tv.Type.Underlying().(*types.Basic)
	isInt := b != nil && b.Info()&types.IsInteger != 0
	whole := func(x ast.Expr) bool {
		v := t.info.Types[x]
		vb, _ := v.Type.Underlying().(*types.Basic)
		return v.Value != nil && fitsI64(v.Value) && vb.Info()&types.IsInteger != 0
	}
	switch x := e.(type) {
	case *ast.ParenExpr:
		return "(" + t.expr(x.X) + ")"
	case *ast.Ident:
		c, ok := t.obj(x).(*types.Const)
		if ok && c.Pkg() == t.pkg && c.Name() != "_" && (isInt && isInteger(c.Type()) && fitsI64(tv.Value) || tv.Value.Kind() == constant.String || tv.Value.Kind() == constant.Bool) {
			if tv.Value.Kind() == constant.String && strings.HasPrefix(t.str(e, constant.StringVal(tv.Value)), "bytes_to_str(") {
				break
			}
			return t.name(c)
		}
	case *ast.BinaryExpr, *ast.UnaryExpr:
		// Aion gives a constant shift or & the type i64, so a narrower place needs a cast
		if s := t.constShape(e, whole); s != "" && isInt {
			if ty := t.typ(e, tv.Type); ty != "i64" && needsCast(e) {
				return ty + "(" + s + ")"
			}
			return s
		}
	}
	return t.constant(e, tv.Value, tv.Type)
}

// constShape writes integer arithmetic on constants as it stands, or "" when a part does not fit an i64.
func (t *translator) constShape(e ast.Expr, whole func(ast.Expr) bool) string {
	if !whole(e) {
		return ""
	}
	switch x := e.(type) {
	case *ast.ParenExpr:
		return t.constShape(x.X, whole)
	case *ast.BinaryExpr:
		a, b := t.constShape(x.X, whole), t.constShape(x.Y, whole)
		if a == "" || b == "" || x.Op == token.AND_NOT {
			return ""
		}
		if n, _ := constant.Int64Val(t.info.Types[x.Y].Value); n > 62 && (x.Op == token.SHL || x.Op == token.SHR) {
			return ""
		}
		return "(" + a + " " + x.Op.String() + " " + b + ")"
	case *ast.UnaryExpr:
		if a := t.constShape(x.X, whole); x.Op == token.SUB && a != "" {
			return "(-" + a + ")"
		}
		return ""
	case *ast.Ident:
		return t.constExpr(x, t.info.Types[x])
	}
	return t.constant(e, t.info.Types[e].Value, types.Typ[types.Int64])
}

func needsCast(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		b, ok := n.(*ast.BinaryExpr)
		found = found || ok && b.Op != token.ADD && b.Op != token.SUB && b.Op != token.MUL
		return true
	})
	return found
}

func (t *translator) binExpr(e *ast.BinaryExpr) string {
	xt, yt := t.info.TypeOf(e.X), t.info.TypeOf(e.Y)
	switch e.Op {
	case token.LAND, token.LOR:
		return "(" + t.expr(e.X) + " " + e.Op.String() + " " + t.expr(e.Y) + ")"
	case token.EQL, token.NEQ:
		if isNil(xt) || isNil(yt) {
			other := xt
			if isNil(xt) {
				other = yt
			}
			if _, m := other.Underlying().(*types.Map); m {
				return t.no(e, "map compared with nil")
			}
			return "(" + t.expr(e.X) + " " + e.Op.String() + " " + t.expr(e.Y) + ")"
		}
		if !types.Identical(types.Default(xt), types.Default(yt)) {
			return t.no(e, "interface compared with a value")
		}
		eq := t.equal(e, xt, t.expr(e.X), t.expr(e.Y))
		if e.Op == token.NEQ {
			if strings.HasPrefix(eq, "go_eq_") {
				return "!" + eq
			}
			return strings.Replace(eq, " == ", " != ", 1)
		}
		return eq
	}
	return t.binary(e, e.Op, t.expr(e.X), t.expr(e.Y), xt, yt)
}

// equal compares two values. Aion has no == for structs, so a helper compares the fields.
func (t *translator) equal(n ast.Node, ty types.Type, x, y string) string {
	if _, ok := ty.(*types.TypeParam); ok {
		return "(" + x + " == " + y + ")"
	}
	switch u := ty.Underlying().(type) {
	case *types.Basic, *types.Chan, *types.Pointer:
		return "(" + x + " == " + y + ")"
	case *types.Array:
		name := t.typ(n, ty)
		fn := "go_eq_a" + strings.NewReplacer("[]", "a", "[", "_", "]", "_", ", ", "_").Replace(name)
		if t.fn != nil && t.fn.generic {
			return t.no(n, "comparison of arrays in a generic function")
		}
		if t.helpers[fn] == "" {
			t.helpers[fn] = "-"
			t.helpers[fn] = fmt.Sprintf("func %s(a %s, b %s) bool {\n    for i, x := range a {\n        if !%s {\n            return false\n        }\n    }\n    return true\n}", fn, name, name, t.equal(n, u.Elem(), "x", "b[i]"))
		}
		return fn + "(" + x + ", " + y + ")"
	case *types.Struct:
		name := t.typ(n, ty)
		if strings.Contains(name, "[") {
			return t.no(n, "comparison of generic structs")
		}
		fn := "go_eq_" + name
		if t.helpers[fn] == "" {
			t.helpers[fn] = "-"
			body := "true"
			for i := 0; i < u.NumFields(); i++ {
				if u.Field(i).Name() == "_" { // Go does not compare these
					continue
				}
				f := t.name(u.Field(i))
				body += " && " + t.equal(n, u.Field(i).Type(), "a."+f, "b."+f)
			}
			t.helpers[fn] = fmt.Sprintf("func %s(a %s, b %s) bool {\n    return %s\n}", fn, name, name, body)
		}
		return fn + "(" + x + ", " + y + ")"
	}
	return t.no(n, "comparison of interfaces or other values")
}

// binary writes x op y for operands that Go gave the type ty; yt is the type of a shift count.
func (t *translator) binary(n ast.Node, op token.Token, x, y string, ty, yt types.Type) string {
	b, ok := ty.Underlying().(*types.Basic)
	if _, param := ty.(*types.TypeParam); param {
		switch op {
		case token.ADD, token.SUB, token.MUL, token.QUO, token.REM, token.LSS, token.LEQ, token.GTR, token.GEQ:
			return "(" + x + " " + op.String() + " " + y + ")"
		}
	}
	if !ok {
		return t.no(n, "operator on "+ty.String())
	}
	str := b.Info()&types.IsString != 0
	switch op {
	case token.SHL, token.SHR:
		// The count keeps its value: a cast to i64 or u64 turns a count that Go refuses,
		// or that is 64 or more, into one that Aion stops at.
		to := t.typ(n, types.Default(ty))
		wide := "i64"
		if to == "u64" {
			wide = "u64"
		}
		return fmt.Sprintf("%s(%s(%s) %s %s(%s))", to, wide, x, op, wide, y)
	case token.AND_NOT:
		return t.narrow(n, ty, "("+x+" & "+t.flip(n, y, ty)+")")
	case token.AND, token.OR, token.XOR:
		return t.narrow(n, ty, "("+x+" "+op.String()+" "+y+")")
	case token.LSS, token.LEQ, token.GTR, token.GEQ:
		if str {
			return "(str_cmp(" + x + ", " + y + ") " + op.String() + " 0)"
		}
	}
	return "(" + x + " " + op.String() + " " + y + ")"
}

// narrow casts the result of & | ^, which in Aion is an i64 even for two u8.
func (t *translator) narrow(n ast.Node, ty types.Type, x string) string {
	if to := t.typ(n, types.Default(ty)); to != "i64" && to != "u64" {
		return to + x
	}
	return x
}

var maxOf = map[string]string{"u8": "255", "u16": "65535", "u32": "4294967295", "u64": "18446744073709551615"}

// flip is Go's ^x, which Aion lacks: all bits of x turned over. It never overflows.
func (t *translator) flip(n ast.Node, x string, ty types.Type) string {
	if m := maxOf[t.typ(n, ty)]; m != "" {
		return "(" + m + " - " + x + ")"
	}
	return "(-1 - " + x + ")"
}

func (t *translator) unary(e *ast.UnaryExpr) string {
	switch e.Op {
	case token.NOT:
		return "!(" + t.expr(e.X) + ")"
	case token.SUB:
		return "(-" + t.expr(e.X) + ")"
	case token.ADD:
		return t.expr(e.X)
	case token.XOR:
		return t.flip(e, t.expr(e.X), t.info.TypeOf(e.X))
	case token.ARROW:
		return "chan_recv(" + t.expr(e.X) + ")"
	}
	return t.address(e)
}

func (t *translator) composite(e *ast.CompositeLit) string {
	return t.literal(e, t.info.TypeOf(e))
}

func (t *translator) literal(e *ast.CompositeLit, ty types.Type) string {
	switch u := ty.Underlying().(type) {
	case *types.Struct:
		var fs []string
		given := map[string]bool{}
		for i, x := range e.Elts {
			if kv, ok := x.(*ast.KeyValueExpr); ok {
				given[kv.Key.(*ast.Ident).Name] = true
				fs = append(fs, t.name(t.obj(kv.Key.(*ast.Ident)))+": "+t.expr(kv.Value))
			} else {
				fs = append(fs, t.name(u.Field(i))+": "+t.expr(x))
				given[u.Field(i).Name()] = true
			}
		}
		for i := 0; i < u.NumFields(); i++ {
			if f := u.Field(i); !given[f.Name()] && holdsChan(f.Type()) {
				t.no(e, "nil channel")
			} else if !given[f.Name()] && holdsArray(f.Type()) {
				fs = append(fs, t.name(f)+": "+t.zero(e, f.Type()))
			}
		}
		return t.typ(e, ty) + "{" + strings.Join(fs, ", ") + "}"
	case *types.Array:
		return t.elements(e, u.Elem(), u.Len())
	case *types.Slice:
		return t.elements(e, u.Elem(), -1)
	case *types.Pointer: // {…} in a []*T
		return t.fresh(e, u.Elem(), t.literal(e, u.Elem()))
	case *types.Map: // no map literal in Aion: a function makes the map
		mt, m := t.typ(e, ty), t.temp()
		out := "func() " + mt + " {\n"
		in := strings.Repeat("    ", t.depth+1)
		out += in + "var " + m + " = make(" + mt + ")\n"
		for _, x := range e.Elts {
			kv := x.(*ast.KeyValueExpr)
			out += in + "map_set(mut " + m + ", " + t.expr(kv.Key) + ", " + t.expr(kv.Value) + ")\n"
		}
		return out + in + "return " + m + "\n" + strings.Repeat("    ", t.depth) + "}()"
	}
	return t.no(e, "array")
}

// elements writes the list of an array or slice literal; n is the length of the array, or -1.
func (t *translator) elements(e *ast.CompositeLit, elem types.Type, n int64) string {
	at, last, moved := make([]int64, len(e.Elts)), int64(-1), false
	vals := make([]string, len(e.Elts))
	size := max(n, 0)
	for i, x := range e.Elts {
		at[i] = last + 1
		if kv, ok := x.(*ast.KeyValueExpr); ok {
			at[i], _ = constant.Int64Val(constant.ToInt(t.info.Types[kv.Key].Value))
			x, moved = kv.Value, true
		}
		last = at[i]
		size = max(size, last+1)
		vals[i] = t.expr(x)
	}
	ty := "[]" + t.typ(e, elem)
	if moved && t.loose {
		return t.no(e, "slice literal with positions")
	}
	if !moved && size == int64(len(vals)) || t.loose {
		return ty + "{" + strings.Join(vals, ", ") + "}"
	}
	if len(vals) == 0 || t.fn == nil {
		return t.makeSlice(e, elem, fmt.Sprint(size))
	}
	a := t.temp()
	in := strings.Repeat("    ", t.depth+1)
	out := "func() " + ty + " {\n" + in + "var " + a + " " + ty + " = " + t.makeSlice(e, elem, fmt.Sprint(size)) + "\n"
	for i, v := range vals {
		out += in + fmt.Sprintf("%s[%d] = %s\n", a, at[i], v)
	}
	return out + in + "return " + a + "\n" + strings.Repeat("    ", t.depth) + "}()"
}

// args writes the arguments; those of a `...T` parameter go into a slice, as Go does it.
func (t *translator) args(c *ast.CallExpr, sig *types.Signature) string {
	if fn := t.callee(c); fn != nil && !t.loose {
		ps, any := fn.Type().(*types.Signature).Params(), false
		out := make([]string, len(c.Args))
		for i, a := range c.Args {
			if i < ps.Len() && t.through[ps.At(i)] {
				out[i], any = "mut "+t.place(c, a), true
			}
		}
		if any {
			if sig.Variadic() {
				return t.no(c, "variadic function that writes through a pointer")
			}
			for i, a := range c.Args {
				if out[i] == "" {
					out[i] = t.expr(a)
				}
			}
			return strings.Join(out, ", ")
		}
	}
	if !sig.Variadic() || c.Ellipsis.IsValid() {
		return t.exprs(c.Args)
	}
	last := sig.Params().Len() - 1
	rest := t.zero(c, sig.Params().At(last).Type())
	if len(c.Args) > last {
		rest = t.typ(c, sig.Params().At(last).Type()) + "{" + t.exprs(c.Args[last:]) + "}"
	}
	return strings.TrimPrefix(t.exprs(c.Args[:last])+", "+rest, ", ")
}

// target is the function that a call names, or nil for a function value or an interface method.
func (t *translator) target(fun ast.Expr) *types.Func {
	switch f := unparen(fun).(type) {
	case *ast.Ident:
		fn, _ := t.info.Uses[f].(*types.Func)
		return fn
	case *ast.IndexExpr:
		return t.target(f.X)
	case *ast.IndexListExpr:
		return t.target(f.X)
	}
	return nil
}

func (t *translator) call(c *ast.CallExpr, multi bool) string {
	saved, lift := t.pre, t.lift
	t.pre, t.lift = nil, false
	s := t.plainCall(c, multi)
	if lift { // the call is the statement
		for _, p := range t.pre {
			t.line("%s", p)
		}
	} else if len(t.pre) > 0 {
		s = t.withPre(c, t.pre, s)
	}
	t.pre = saved
	return s
}

func (t *translator) plainCall(c *ast.CallExpr, multi bool) string {
	if tv := t.info.Types[c.Fun]; tv.IsType() {
		return t.convert(c, tv.Type, c.Args[0])
	}
	if b := t.isBuiltin(c.Fun); b != "" {
		return t.builtin(c, b)
	}
	if p := t.pkgFunc(c.Fun); p != "" {
		if p == "fmt.Sprintf" && !c.Ellipsis.IsValid() {
			s := t.format(c)
			if strings.Contains(s, "<go2ao: ") && !t.printed[c] { // what is printed is compared; anything else must be right
				return t.no(c, "text of a value that is not a number, string or bool")
			}
			return s
		}
		if (p == "fmt.Sprint" || p == "fmt.Sprintln") && !c.Ellipsis.IsValid() {
			s := t.sprint(c, p == "fmt.Sprintln")
			if strings.Contains(s, "<go2ao: ") && !t.printed[c] {
				return t.no(c, "text of a value that is not a number, string or bool")
			}
			return s
		}
		if !t.loose {
			if s := t.mathCall(c, p); s != "" {
				return s
			}
		}
		return t.no(c, "package "+p[:strings.LastIndex(p, ".")])
	}
	if t.loose && c.Ellipsis.IsValid() {
		return t.no(c, "call with ...")
	}
	sig, ok := t.info.TypeOf(c.Fun).Underlying().(*types.Signature)
	if !ok {
		return t.no(c, "generics")
	}
	if t.loose && sig.Variadic() {
		return t.no(c, "variadic function")
	}
	if len(c.Args) == 1 && sig.Params().Len() > 1 {
		return t.no(c, "call with the results of another call")
	}
	if !multi && sig.Results().Len() > 1 {
		if _, stmt := t.info.TypeOf(c).(*types.Tuple); !stmt {
			return t.no(c, "call with several results")
		}
	}
	fun := unparen(c.Fun)
	if sel, ok := fun.(*ast.SelectorExpr); ok {
		if s := t.info.Selections[sel]; s != nil && s.Kind() == types.MethodVal {
			if t.loose && len(s.Index()) > 1 {
				return t.no(c, "embedded field")
			}
			if r := s.Obj().Type().(*types.Signature).Recv(); t.loose && r != nil && isPointer(r.Type()) {
				return t.no(c, "pointer")
			}
			fn := s.Obj().(*types.Func).Origin()
			if t.plainMethod(c, fn) {
				recv := s.Recv()
				for _, i := range s.Index()[:len(s.Index())-1] {
					if e := ptrElem(recv); e != nil {
						recv = e
					}
					recv = recv.Underlying().(*types.Struct).Field(i).Type()
				}
				on, byPtr := t.path(c, s.Recv(), s.Index()), ptrElem(fn.Type().(*types.Signature).Recv().Type()) != nil
				switch v := t.boxedVar(sel.X); {
				case byPtr && ptrElem(recv) == nil && (v == nil || on != ""):
					return t.no(c, "address of a field or element")
				case byPtr && v != nil && ptrElem(recv) == nil:
					on = t.name(v)
				case byPtr && t.writesThrough(fn):
					on = t.place(c, sel.X) + on
				case !byPtr && ptrElem(recv) != nil:
					on = t.expr(sel.X) + on + ".V"
				default:
					on = t.expr(sel.X) + on
				}
				if byPtr && t.writesThrough(fn) {
					on = "mut " + on
				}
				if e := ptrElem(recv); e != nil {
					recv = e
				}
				args := strings.TrimSuffix(on+", "+t.args(c, sig), ", ")
				return t.plainName(fn) + t.typeArgs(c, recv.(*types.Named).TypeArgs()) + "(" + t.withVars(c, fn, args) + ")"
			}
			on := ""
			if !t.loose && t.writesThrough(fn) {
				on = t.place(c, sel.X)
			} else {
				on = t.base(sel.X)
			}
			return on + t.path(c, s.Recv(), s.Index()) + "." + t.method(fn) + "(" + t.withVars(c, fn, t.args(c, sig)) + ")"
		} else if s != nil && s.Kind() == types.MethodExpr {
			if m := t.methodCall(c, sel, s); m != nil {
				return t.call(m, multi)
			}
			return t.expr(sel) + "(" + t.args(c, sig) + ")"
		}
	}
	if fn := t.target(fun); fn != nil && !t.loose {
		for {
			if ix, ok := fun.(*ast.IndexExpr); ok {
				fun = unparen(ix.X)
			} else if ix, ok := fun.(*ast.IndexListExpr); ok {
				fun = unparen(ix.X)
			} else {
				break
			}
		}
		return t.name(fn) + t.typeArgs(c, t.info.Instances[fun.(*ast.Ident)].TypeArgs) + "(" + t.withVars(c, fn, t.args(c, sig)) + ")"
	}
	return t.expr(fun) + "(" + t.args(c, sig) + ")"
}

// convert writes Go's T(x).
func (t *translator) convert(n ast.Node, to types.Type, x ast.Expr) string {
	from := t.info.TypeOf(x)
	if isNil(from) && ptrElem(to) != nil && !t.loose {
		return "func() " + t.typ(n, to) + " { return nil }()"
	}
	if _, ok := to.(*types.TypeParam); ok {
		return t.no(n, "conversion to a type parameter")
	}
	if _, ok := from.(*types.TypeParam); ok {
		return t.no(n, "conversion of a type parameter")
	}
	_, toArray := to.Underlying().(*types.Array)
	if _, ok := from.Underlying().(*types.Array); ok != toArray {
		return t.no(n, "conversion between a slice and an array")
	}
	tb, tOK := to.Underlying().(*types.Basic)
	fb, fOK := from.Underlying().(*types.Basic)
	const num = types.IsInteger | types.IsFloat
	switch {
	case tOK && fOK && tb.Info()&num != 0 && fb.Info()&num != 0:
		return t.typ(n, to) + "(" + t.expr(x) + ")"
	case tOK && fOK && tb.Kind() != types.UnsafePointer && (tb.Info()&types.IsString != 0 && fb.Info()&types.IsString != 0 || tb.Info()&types.IsBoolean != 0):
		return "(" + t.expr(x) + ")"
	case tOK && tb.Info()&types.IsString != 0 && isBytes(from):
		return "bytes_to_str(" + t.expr(x) + ")"
	case fOK && fb.Info()&types.IsString != 0 && isBytes(to):
		return "str_to_bytes(" + t.expr(x) + ")"
	case tOK && tb.Info()&types.IsString != 0:
		t.helpers["go_rune"] = helperRune
		if fOK {
			return "go_rune(i64(" + t.expr(x) + "))"
		}
		t.helpers["go_from_runes"] = helperFromRunes
		return "go_from_runes(" + t.expr(x) + ")"
	case fOK && fb.Info()&types.IsString != 0:
		t.helpers["go_runes"] = helperRunes
		return "go_runes(" + t.expr(x) + ").Rs"
	case t.typ(n, to) == t.typ(n, from):
		return "(" + t.expr(x) + ")"
	}
	if _, ok := to.Underlying().(*types.Interface); ok {
		return t.no(n, "conversion to an interface")
	}
	return t.no(n, "conversion between types")
}

func isPointer(ty types.Type) bool { _, ok := ty.(*types.Pointer); return ok }

func isBytes(ty types.Type) bool {
	s, ok := ty.Underlying().(*types.Slice)
	if !ok {
		return false
	}
	b, ok := s.Elem().Underlying().(*types.Basic)
	return ok && b.Kind() == types.Uint8
}

func (t *translator) builtin(c *ast.CallExpr, name string) string {
	switch name {
	case "len", "cap":
		switch noPtr(t.info.TypeOf(c.Args[0])).Underlying().(type) {
		case *types.Slice, *types.Map, *types.Basic, *types.Array:
			if ptrElem(t.info.TypeOf(c.Args[0])) != nil {
				return name + "(" + t.expr(c.Args[0]) + ".V)"
			}
			return name + "(" + t.expr(c.Args[0]) + ")"
		case *types.Chan:
			if name == "cap" {
				return t.no(c, "cap of a channel")
			}
			return "chan_len(" + t.expr(c.Args[0]) + ")"
		}
		return t.no(c, "array")
	case "append":
		xs := t.expr(c.Args[0])
		if c.Ellipsis.IsValid() {
			if b, ok := t.info.TypeOf(c.Args[1]).Underlying().(*types.Basic); ok && b.Info()&types.IsString != 0 {
				return t.no(c, "append of a string")
			}
			if _, ok := t.info.TypeOf(c.Args[1]).(*types.TypeParam); ok {
				return t.no(c, "append to a type parameter")
			}
			if _, ok := t.info.TypeOf(c).(*types.TypeParam); ok {
				return t.no(c, "append to a type parameter")
			}
			t.helpers["go_append"] = "func go_append[T any](a []T, b []T) []T {\n    var r []T = a\n    for _, x := range b {\n        push(mut r, x)\n    }\n    return r\n}"
			return "go_append[" + t.typ(c, t.info.TypeOf(c).Underlying().(*types.Slice).Elem()) + "](" + xs + ", " + t.expr(c.Args[1]) + ")"
		}
		for _, a := range c.Args[1:] {
			xs = "append(" + xs + ", " + t.expr(a) + ")"
		}
		return xs
	case "make":
		ty := t.info.TypeOf(c)
		switch ty.Underlying().(type) {
		case *types.Slice:
			if len(c.Args) > 2 {
				if t.loose {
					return t.no(c, "make with a capacity")
				}
				for id, o := range t.info.Uses {
					if _, ok := o.(*types.Builtin); ok && id.Name == "cap" {
						return t.no(c, "make with a capacity that the program asks for")
					}
				}
				t.helpers["go_len"] = "func go_len(n i64, most i64) i64 {\n    assert(n >= 0 && n <= most, \"panic: makeslice: cap out of range\")\n    return n\n}"
				return t.makeSlice(c, ty.Underlying().(*types.Slice).Elem(), "go_len("+t.expr(c.Args[1])+", "+t.expr(c.Args[2])+")")
			}
			return t.makeSlice(c, ty.Underlying().(*types.Slice).Elem(), t.expr(c.Args[1]))
		case *types.Map:
			return "make(" + t.typ(c, ty) + ")"
		case *types.Chan:
			return t.makeChan(c, ty.Underlying().(*types.Chan))
		}
		return t.no(c, "make of a type parameter")
	case "new":
		if t.loose {
			return t.no(c, "pointer")
		}
		elem := ptrElem(t.info.TypeOf(c))
		t.cell(c, elem)
		if !t.info.Types[c.Args[0]].IsType() { // new(x) of Go 1.26
			return t.fresh(c, elem, t.expr(c.Args[0]))
		}
		return t.fresh(c, elem, t.zero(c, elem))
	case "close":
		return "chan_close(" + t.expr(c.Args[0]) + ")"
	case "min", "max":
		return t.minMax(c, name)
	}
	return t.no(c, "built-in "+name)
}

// ---- runes: an Aion str is bytes only

const helperRune = `func go_rune(r i64) str {
    if r < 0 || r > 0x10FFFF || r >= 0xD800 && r <= 0xDFFF {
        return go_rune(0xFFFD)
    }
    if r < 0x80 {
        return bytes_to_str([]u8{u8(r)})
    }
    if r < 0x800 {
        return bytes_to_str([]u8{u8(0xC0 | (r >> 6)), u8(0x80 | (r & 63))})
    }
    if r < 0x10000 {
        return bytes_to_str([]u8{u8(0xE0 | (r >> 12)), u8(0x80 | ((r >> 6) & 63)), u8(0x80 | (r & 63))})
    }
    return bytes_to_str([]u8{u8(0xF0 | (r >> 18)), u8(0x80 | ((r >> 12) & 63)), u8(0x80 | ((r >> 6) & 63)), u8(0x80 | (r & 63))})
}`

const helperFromRunes = `func go_from_runes(rs []i32) str {
    var s str = ""
    for _, r := range rs {
        s = s + go_rune(i64(r))
    }
    return s
}`

// go_runes gives the runes of s and where each starts; a wrong byte is a 0xFFFD of its own.
const helperRunes = `type go_Runes struct {
    Rs []i32
    At []i64
}
func go_runes(s str) go_Runes {
    b := str_to_bytes(s)
    var out go_Runes = go_Runes{Rs: []i32{}, At: []i64{}}
    var i i64 = 0
    for i < len(b) {
        c := i64(b[i])
        var n i64 = 0
        var r i64 = 0xFFFD
        var least i64 = 0
        if c < 0x80 {
            r = c
        } else if c >= 0xC2 && c <= 0xDF {
            n = 1
            r = c & 31
            least = 0x80
        } else if c >= 0xE0 && c <= 0xEF {
            n = 2
            r = c & 15
            least = 0x800
        } else if c >= 0xF0 && c <= 0xF4 {
            n = 3
            r = c & 7
            least = 0x10000
        }
        var k i64 = 1
        var ok bool = i + n < len(b)
        for ok && k <= n {
            d := i64(b[i + k])
            ok = d >= 0x80 && d <= 0xBF
            r = (r << 6) | (d & 63)
            k += 1
        }
        if n > 0 && (!ok || r < least || r > 0x10FFFF || r >= 0xD800 && r <= 0xDFFF) {
            r = 0xFFFD
            n = 0
        }
        push(mut out.Rs, i32(r))
        push(mut out.At, i)
        i += n + 1
    }
    return out
}`

// ---- text of values

// text is the string that Println prints for a; builtin is the one inside the language.
func (t *translator) text(n ast.Node, a ast.Expr, builtin bool) string {
	t.printed[unparen(a)] = true
	ty := types.Default(t.info.TypeOf(a))
	b, ok := ty.Underlying().(*types.Basic)
	if !ok || !builtin && hasText(ty) {
		if !simple(a) {
			return t.no(n, "printing a value that is not a number, string or bool")
		}
		t.discard(a)
		return unprinted("not a number, string or bool")
	}
	if b.Info()&(types.IsFloat|types.IsComplex) != 0 {
		t.discard(a)
	}
	return t.basicText(n, b, t.expr(a))
}

// hasText reports whether fmt asks a method of the value for its text.
func hasText(ty types.Type) bool {
	ms := types.NewMethodSet(ty)
	for _, name := range []string{"String", "Error", "Format"} {
		if ms.Lookup(nil, name) != nil {
			return true
		}
	}
	return false
}

// sprint is the text of fmt.Sprint, with a space between two values that are both not strings,
// or of fmt.Sprintln, with a space between all.
func (t *translator) sprint(c *ast.CallExpr, line bool) string {
	isStr := func(a ast.Expr) bool {
		b, ok := t.info.TypeOf(a).Underlying().(*types.Basic)
		return ok && b.Info()&types.IsString != 0
	}
	out := ""
	for i, a := range c.Args {
		if i > 0 {
			if line || !isStr(c.Args[i-1]) && !isStr(a) {
				out += ` + " "`
			}
			out += " + "
		}
		s := t.text(c, a, false)
		if strings.ContainsAny(s, "+") && !strings.HasPrefix(s, `"`) {
			s = "(" + s + ")"
		}
		out += s
	}
	switch {
	case line && out != "":
		out += ` + "\n"`
	case line:
		out = `"\n"`
	case out == "":
		out = `""`
	}
	if strings.Contains(out, " + ") {
		out = "(" + out + ")"
	}
	return out
}

// unprinted stands for text we cannot make. Go prints something else, so a program that gets
// here is reported as different; most are messages for a failure that never comes.
func unprinted(what string) string { return `"<go2ao: ` + what + `>"` }

func (t *translator) basicText(n ast.Node, b *types.Basic, x string) string {
	switch {
	case b.Info()&types.IsString != 0:
		return x
	case b.Info()&types.IsBoolean != 0:
		t.helpers["go_bool"] = "func go_bool(b bool) str {\n    if b {\n        return \"true\"\n    }\n    return \"false\"\n}"
		return "go_bool(" + x + ")"
	case t.typ(n, b) == "u64":
		t.helpers["go_u64"] = "func go_u64(n u64) str {\n    if n < 10 {\n        return i64_to_str(i64(n))\n    }\n    return i64_to_str(i64(n / 10)) + i64_to_str(i64(n % 10))\n}"
		return "go_u64(" + x + ")"
	case b.Info()&types.IsInteger != 0:
		return "i64_to_str(" + x + ")"
	}
	return unprinted("a float or complex number")
}

// discard uses a value whose text is left out, so that its variable stays used.
func (t *translator) discard(e ast.Expr) {
	if tv := t.info.Types[e]; !t.loose && tv.Value == nil && !tv.IsNil() && simple(e) {
		t.line("_ = %s", t.expr(e))
	}
}

// format writes Printf and Sprintf with a constant format and plain verbs as a sum of strings.
func (t *translator) format(c *ast.CallExpr) string {
	if t.pkgFunc(c.Fun) == "fmt.Print" {
		return t.sprint(c, false)
	}
	v := t.info.Types[c.Args[0]].Value
	if v == nil {
		return t.no(c, "format that is not a constant")
	}
	f, args := constant.StringVal(v), c.Args[1:]
	parts, lit := []string{}, ""
	flush := func() {
		if lit != "" {
			parts = append(parts, t.str(c, lit))
			lit = ""
		}
	}
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			lit += f[i : i+1]
			continue
		}
		i++
		if i < len(f) && f[i] == '%' {
			lit += "%"
			continue
		}
		if i == len(f) || len(args) == 0 {
			return t.no(c, "format that does not match its values")
		}
		b, ok := types.Default(t.info.TypeOf(args[0])).Underlying().(*types.Basic)
		want := map[byte]types.BasicInfo{'d': types.IsInteger, 's': types.IsString, 't': types.IsBoolean, 'v': types.IsInteger | types.IsString | types.IsBoolean}[f[i]]
		flush()
		if !ok || b.Info()&want == 0 {
			if !simple(args[0]) {
				return t.no(c, "format verb %"+f[i:i+1])
			}
			for strings.IndexByte("0123456789.+-# ", f[i]) >= 0 && i+1 < len(f) {
				i++
			}
			t.discard(args[0])
			parts = append(parts, unprinted("verb "+f[i:i+1]))
			args = args[1:]
			continue
		}
		parts = append(parts, t.text(c, args[0], false))
		args = args[1:]
	}
	flush()
	if len(args) > 0 {
		return t.no(c, "format that does not match its values")
	}
	if len(parts) == 0 {
		return `""`
	}
	return "(" + strings.Join(parts, " + ") + ")"
}

// operand puts a literal in parentheses: Aion does not take "abc"[1] or []i64{1}[0].
func (t *translator) operand(e ast.Expr) string {
	s := t.expr(e)
	if _, lit := unparen(e).(*ast.CompositeLit); (lit || t.info.Types[e].Value != nil) && !strings.HasPrefix(s, "(") {
		return "(" + s + ")"
	}
	return s
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}
