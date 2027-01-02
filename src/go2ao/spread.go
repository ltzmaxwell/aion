package go2ao

import (
	"go/ast"
	"go/types"
	"strings"
)

// spread writes `f(g())`, where g gives several values, with a variable for each of them.
// It is for a call that a statement computes first: anything else keeps the refusal in call.
func (t *translator) spread(e ast.Expr) ast.Expr {
	c, ok := unparen(e).(*ast.CallExpr)
	if !ok || len(c.Args) != 1 || t.loose {
		return e
	}
	tup, ok := t.info.TypeOf(c.Args[0]).(*types.Tuple)
	if _, call := unparen(c.Args[0]).(*ast.CallExpr); !ok || !call || !namesOnly(c.Fun) {
		return e
	}
	names, out := make([]string, tup.Len()), *c
	out.Args = make([]ast.Expr, tup.Len())
	for i := range names {
		names[i] = t.temp()
		out.Args[i] = t.known(e, names[i], tup.At(i).Type())
	}
	inner := t.spread(c.Args[0])
	t.line("%s := %s", strings.Join(names, ", "), t.call(unparen(inner).(*ast.CallExpr), true))
	t.info.Types[&out] = t.info.Types[e]
	return &out
}

// namesOnly reports whether e is a name or a field of one, so that computing it later changes nothing.
func namesOnly(e ast.Expr) bool {
	switch e := unparen(e).(type) {
	case *ast.Ident:
		return true
	case *ast.SelectorExpr:
		return namesOnly(e.X)
	}
	return false
}

// copyCall writes copy(dst, src): Aion's own `copy` does not exist, and a slice is a value there,
// so src keeps its old elements while dst changes.
func (t *translator) copyCall(c *ast.CallExpr) string {
	dst, lo, hi := unparen(c.Args[0]), "0", ""
	if s, ok := dst.(*ast.SliceExpr); ok {
		dst = unparen(s.X)
		if s.Low != nil {
			lo = t.expr(s.Low)
		}
		if s.High != nil {
			hi = t.expr(s.High)
		}
	}
	if !simple(dst) || !namesOnly(rootOf(dst)) {
		return t.no(c, "copy to a value without a name")
	}
	d, src := t.expr(dst), t.temp()
	if hi == "" {
		hi = "len(" + d + ")"
	}
	elem := ""
	switch u := t.info.TypeOf(dst).Underlying().(type) {
	case *types.Slice:
		elem = t.typ(c, u.Elem())
	case *types.Array:
		elem = t.typ(c, u.Elem())
	default:
		return t.no(c, "copy to a type parameter")
	}
	from := t.expr(c.Args[1])
	if b, ok := t.info.TypeOf(c.Args[1]).Underlying().(*types.Basic); ok && b.Info()&types.IsString != 0 {
		from = "str_to_bytes(" + from + ")"
	}
	t.line("var %s []%s = %s", src, elem, from)
	t.helpers["go_copy"] = helperCopy
	return "go_copy[" + elem + "](mut " + d + ", " + lo + ", " + hi + ", " + src + ")"
}

func rootOf(e ast.Expr) ast.Expr {
	for {
		switch x := unparen(e).(type) {
		case *ast.IndexExpr:
			e = x.X
		case *ast.SelectorExpr:
			e = x.X
		default:
			return x
		}
	}
}

const helperCopy = `func go_copy[T any](mut d []T, lo i64, hi i64, s []T) i64 {
    assert(lo >= 0 && lo <= hi && hi <= len(d), "slice bounds out of range")
    var i i64 = 0
    for i < hi - lo && i < len(s) {
        d[lo + i] = s[i]
        i += 1
    }
    return i
}`

// minMax writes min and max of integers. For floats Go has rules for NaN and -0 that `<` does not give.
func (t *translator) minMax(c *ast.CallExpr, name string) string {
	ty := t.info.TypeOf(c)
	if !isInteger(ty) {
		return t.no(c, "built-in "+name+" of values that are not integers")
	}
	op := map[string]string{"min": "<", "max": ">"}[name]
	t.helpers["go_"+name] = "func go_" + name + "[T any](a T, b T) T {\n    if a " + op + " b {\n        return a\n    }\n    return b\n}"
	out := t.expr(c.Args[0])
	for _, a := range c.Args[1:] {
		out = "go_" + name + "[" + t.typ(c, ty) + "](" + out + ", " + t.expr(a) + ")"
	}
	return out
}
