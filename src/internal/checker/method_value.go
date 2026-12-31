package checker

import (
	"fmt"
	"reflect"
	"strings"
)

// A method without a call, `x.m`, is a function value that keeps a copy of x, as in Go. The checker
// notes each one in File.MethodValues; lowerMethodValues then writes it as a call of a small
// function `func(r R) func(P) T { return func(p P) T { return r.m(p) } }`.

// methodAsValue is the type of `x.m` for a value of type recv, or no type when recv has no method m.
func (c *Checker) methodAsValue(ex *FieldExpr, recv TypeRef) (none TypeRef, d *Diagnostic) {
	mv := methodValue{Recv: recv}
	refuse := func(format string, args ...any) *Diagnostic {
		return c.typeHint(fmt.Sprintf("write a closure that calls it: `func(…) { x.%s(…) }`", ex.Field), ex.Span, format, args...)
	}
	fn := c.resolveMethodByRecvType(recv, ex.Field)
	if im := c.ifaces[recv.Name].Method(ex.Field); im != nil {
		mv.Params, mv.Ret, mv.Rets = im.Params, im.RetType, im.RetTypes
	} else if fn != nil && fn.Recv != nil && len(fn.Params) > 0 {
		if err := c.checkFnVisible(fn, ex.Span); err != nil {
			return none, err
		}
		if d := c.secretResultHidden(fn, ex.Span, "a function value"); d != nil {
			return none, d
		}
		if d := c.checkGhostCallee(fn, ex.Span, "a function value"); d != nil {
			return none, d
		}
		c.noteRef(fn, fn.Name, ex.Span)
		mv.Params, mv.Ret, mv.Rets = fn.Params[1:], fn.RetType, fn.RetTypes
		mv.Mut = fn.Params[0].Mode == ModeMut
		if mv.Mut && recv.Name != "Ref" || fn.Params[0].Mode == ModeSink {
			return none, refuse("method %s changes its receiver, and a function value would change a copy", ex.Field)
		}
	} else {
		return none, nil
	}
	if len(mv.Rets) > 1 {
		mv.Ret = c.resultsStruct(mv.Rets)
	}
	ty := TypeRef{Name: "Func", FnRet: &mv.Ret, Span: ex.Span}
	for _, p := range mv.Params {
		if p.Mode == ModeMut || p.Mode == ModeSink {
			return none, refuse("method %s has the `mut` or `sink` parameter %q and cannot be used as a value", ex.Field, p.Name)
		}
		ty.FnParams = append(ty.FnParams, p.Type)
	}
	if c.typeContainsCap(recv, nil) {
		return none, refuse("%s holds a capability, so its method cannot be used as a value", formatTypeRefShort(recv))
	}
	if ty.NonSend, _ = c.typeIsNonSend(recv, nil); ty.NonSend {
		// No function may return a closure that holds a Ref, so this one is written in place.
		// checkClosureCopies refuses it when the variable changes later.
		if id, ok := ex.X.(*IdentExpr); !ok || c.vars[id.Name] == nil {
			return none, c.typeHint(fmt.Sprintf("write `r := …` first, then `r.%s`", ex.Field), ex.Span,
				"%s has a `Ref` inside, so its method is a value only when the program gives it a name", formatTypeRefShort(recv))
		}
		mv.InPlace = true
	}
	if c.unit != nil {
		c.unit.MethodValues[ex] = mv
	}
	return ty, nil
}

// lowerMethodValues replaces each noted `x.m` and reports whether there was one.
func lowerMethodValues(f *File) bool {
	if len(f.MethodValues) == 0 {
		return false
	}
	taken := map[string]bool{}
	for _, fn := range f.Funcs {
		taken[fn.Name] = true
	}
	made := map[string]string{}
	for _, in := range f.Funcs {
		replaceExprs(reflect.ValueOf(in), func(e Expr) Expr {
			mv, ok := f.MethodValues[e]
			if !ok {
				return e
			}
			if id, ok := e.(*IdentExpr); ok {
				return methodClosure(id.Span, id.Name, id, mv)
			}
			fe := e.(*FieldExpr)
			if mv.InPlace {
				return methodClosure(fe.Span, "."+fe.Field, fe.X, mv)
			}
			key := in.Pkg + " " + formatTypeRef(mv.Recv) + "." + fe.Field
			if made[key] == "" {
				name := "method_" + fe.Field
				for taken[name] {
					name += "_"
				}
				taken[name], made[key] = true, name
				fn := boundMethod(name, fe, mv)
				fn.File, fn.Pkg, fn.Imported = in.File, in.Pkg, in.Imported // which may call the method
				f.Funcs = append(f.Funcs, fn)
			}
			return &CallExpr{Callee: made[key], Args: []CallArg{{Expr: fe.X, Span: fe.Span}}, Span: fe.Span}
		})
	}
	f.MethodValues = nil
	return true
}

// methodClosure is `func(p P) T { return r.m(p) }`.
func methodClosure(sp Span, callee string, r Expr, mv methodValue) *FnLitExpr {
	if callee[0] == '.' {
		callee = r.(*IdentExpr).Name + callee
	}
	lit := &FnLitExpr{RetType: cloneTypeRef(mv.Ret), Span: sp}
	call := &CallExpr{Callee: callee, Span: sp}
	for i, p := range mv.Params {
		nm := fmt.Sprintf("p%s%d", shadowMark, i)
		lit.Params = append(lit.Params, Param{Mode: ModeValue, Name: nm, Type: cloneTypeRef(p.Type), Span: sp, NameSpan: sp})
		call.Args = append(call.Args, CallArg{Expr: &IdentExpr{Name: nm, Span: sp}, Span: sp})
	}
	lit.Body = []Stmt{&ReturnStmt{Value: call, Span: sp}}
	if isVoid(mv.Ret) {
		lit.Body = []Stmt{&ExprStmt{Expr: call, Span: sp}}
	}
	if len(mv.Rets) > 1 {
		all := &MultiVarDeclStmt{Init: call, Span: sp}
		var vals []Expr
		for i := range mv.Rets {
			nm := fmt.Sprintf("v%s%d", shadowMark, i)
			all.Names, all.NameSpans = append(all.Names, nm), append(all.NameSpans, sp)
			vals = append(vals, &IdentExpr{Name: nm, Span: sp})
		}
		lit.Body = []Stmt{all, &ReturnStmt{Value: packed(mv.Ret, vals, sp), Span: sp}}
	}
	if mv.Mut {
		q := "q" + shadowMark
		call.Callee = q + callee[strings.LastIndexByte(callee, '.'):]
		lit.Body = append([]Stmt{&VarDeclStmt{Mutable: true, Name: q, Init: r, Span: sp, NameSpan: sp}}, lit.Body...)
	}
	return lit
}

func boundMethod(name string, fe *FieldExpr, mv methodValue) *FnDecl {
	sp := fe.Span
	lit := methodClosure(sp, "."+fe.Field, &IdentExpr{Name: "r", Span: sp}, mv)
	ty := TypeRef{Name: "Func", FnRet: &lit.RetType, Span: sp}
	for _, p := range lit.Params {
		ty.FnParams = append(ty.FnParams, cloneTypeRef(p.Type))
	}
	return &FnDecl{Name: name, RetType: ty, Span: sp, NameSpan: sp, EndSpan: sp, Derived: true,
		Params: []Param{{Mode: ModeValue, Name: "r", Type: cloneTypeRef(mv.Recv), Span: sp, NameSpan: sp}},
		Body:   []Stmt{&ReturnStmt{Value: lit, Span: sp}}}
}
