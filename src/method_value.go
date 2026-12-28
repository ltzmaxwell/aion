package main

import (
	"fmt"
	"reflect"
	"strings"
)

// A method without a call, `x.m`, is a function value that keeps a copy of x, as in Go. The checker
// notes each one in File.methodValues; lowerMethodValues then writes it as a call of a small
// function `func(r R) func(P) T { return func(p P) T { return r.m(p) } }`.

type methodValue struct {
	recv    TypeRef
	params  []Param
	ret     TypeRef
	rets    []TypeRef // several results, which ret holds
	inPlace bool      // see methodAsValue
	mut     bool      // the method takes a `mut` receiver; recv is a Ref then
}

// methodAsValue is the type of `x.m` for a value of type recv, or no type when recv has no method m.
func (c *Checker) methodAsValue(ex *FieldExpr, recv TypeRef) (none TypeRef, d *Diagnostic) {
	mv := methodValue{recv: recv}
	refuse := func(format string, args ...any) *Diagnostic {
		return c.typeHint(fmt.Sprintf("write a closure that calls it: `func(…) { x.%s(…) }`", ex.Field), ex.Span, format, args...)
	}
	fn := c.resolveMethodByRecvType(recv, ex.Field)
	if im := c.ifaces[recv.Name].method(ex.Field); im != nil {
		mv.params, mv.ret, mv.rets = im.Params, im.RetType, im.RetTypes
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
		mv.params, mv.ret, mv.rets = fn.Params[1:], fn.RetType, fn.RetTypes
		mv.mut = fn.Params[0].Mode == ModeMut
		if mv.mut && recv.Name != "Ref" || fn.Params[0].Mode == ModeSink {
			return none, refuse("method %s changes its receiver, and a function value would change a copy", ex.Field)
		}
	} else {
		return none, nil
	}
	if len(mv.rets) > 1 {
		mv.ret = c.resultsStruct(mv.rets)
	}
	ty := TypeRef{Name: "Func", FnRet: &mv.ret, Span: ex.Span}
	for _, p := range mv.params {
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
		mv.inPlace = true
	}
	if c.unit != nil {
		c.unit.methodValues[ex] = mv
	}
	return ty, nil
}

// lowerMethodValues replaces each noted `x.m` and reports whether there was one.
func lowerMethodValues(f *File) bool {
	if len(f.methodValues) == 0 {
		return false
	}
	taken := map[string]bool{}
	for _, fn := range f.Funcs {
		taken[fn.Name] = true
	}
	made := map[string]string{}
	for _, in := range f.Funcs {
		replaceExprs(reflect.ValueOf(in), func(e Expr) Expr {
			mv, ok := f.methodValues[e]
			if !ok {
				return e
			}
			if id, ok := e.(*IdentExpr); ok {
				return methodClosure(id.Span, id.Name, id, mv)
			}
			fe := e.(*FieldExpr)
			if mv.inPlace {
				return methodClosure(fe.Span, "."+fe.Field, fe.X, mv)
			}
			key := in.Pkg + " " + formatTypeRef(mv.recv) + "." + fe.Field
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
	f.methodValues = nil
	return true
}

// methodClosure is `func(p P) T { return r.m(p) }`.
func methodClosure(sp Span, callee string, r Expr, mv methodValue) *FnLitExpr {
	if callee[0] == '.' {
		callee = r.(*IdentExpr).Name + callee
	}
	lit := &FnLitExpr{RetType: cloneTypeRef(mv.ret), Span: sp}
	call := &CallExpr{Callee: callee, Span: sp}
	for i, p := range mv.params {
		nm := fmt.Sprintf("p%s%d", shadowMark, i)
		lit.Params = append(lit.Params, Param{Mode: ModeValue, Name: nm, Type: cloneTypeRef(p.Type), Span: sp, NameSpan: sp})
		call.Args = append(call.Args, CallArg{Expr: &IdentExpr{Name: nm, Span: sp}, Span: sp})
	}
	lit.Body = []Stmt{&ReturnStmt{Value: call, Span: sp}}
	if isVoid(mv.ret) {
		lit.Body = []Stmt{&ExprStmt{Expr: call, Span: sp}}
	}
	if len(mv.rets) > 1 {
		all := &MultiVarDeclStmt{Init: call, Span: sp}
		var vals []Expr
		for i := range mv.rets {
			nm := fmt.Sprintf("v%s%d", shadowMark, i)
			all.Names, all.NameSpans = append(all.Names, nm), append(all.NameSpans, sp)
			vals = append(vals, &IdentExpr{Name: nm, Span: sp})
		}
		lit.Body = []Stmt{all, &ReturnStmt{Value: packed(mv.ret, vals, sp), Span: sp}}
	}
	if mv.mut {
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
		Params: []Param{{Mode: ModeValue, Name: "r", Type: cloneTypeRef(mv.recv), Span: sp, NameSpan: sp}},
		Body:   []Stmt{&ReturnStmt{Value: lit, Span: sp}}}
}

var exprType = reflect.TypeOf((*Expr)(nil)).Elem()

// replaceExprs calls with on every expression below v, innermost first, and stores what it gives.
func replaceExprs(v reflect.Value, with func(Expr) Expr) {
	walkTree(v, func(v reflect.Value) {
		if v.Type() == exprType && !v.IsNil() {
			v.Set(reflect.ValueOf(with(v.Interface().(Expr))))
		}
	})
}

// walkTree calls visit on every value that can be set below v, innermost first.
func walkTree(v reflect.Value, visit func(reflect.Value)) {
	seen := map[uintptr]bool{}
	var walk func(reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			walk(v.Elem())
		case reflect.Slice:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		}
		if v.CanSet() {
			visit(v)
		}
	}
	walk(v)
}
