package main

import (
	"fmt"
	"strings"
)

// Phase 14B: Static Information-Flow & Non-Interference Checker for `@secret` data.
// Enforces that `@secret`-annotated parameters, local variables, and struct fields cannot leak
// directly, via variable/struct/slice smuggling, or via implicit control flow (branching on a secret)
// into capability sinks (`Net`, `Dir`, `Env`), IO/print builtins, public `mut` outputs, or return values
// without passing through an explicit cryptographic (`sha256_hex`, `ed25519_sign`, `ed25519_pubkey`)
// or audited `declassify(...)` boundary.

func isSecretDeclassifyBuiltin(name string) bool {
	switch name {
	case "declassify", "sha256_hex", "ed25519_sign", "ed25519_pubkey":
		return true
	}
	return false
}

// declassifies: x runs the built-in itself, not a function value or function of the same name.
func (sf *secretFlow) declassifies(x *CallExpr) bool {
	_, local := sf.types[x.Callee]
	return isSecretDeclassifyBuiltin(x.Callee) && !local && sf.c.funcs[x.Callee] == nil
}

func isSecretLeakSinkBuiltin(name string) bool {
	if strings.HasPrefix(name, "print_") || strings.HasPrefix(name, "file_") ||
		strings.HasPrefix(name, "http_") || strings.HasPrefix(name, "tcp_") ||
		strings.HasPrefix(name, "udp_") || strings.HasPrefix(name, "net_") ||
		strings.HasPrefix(name, "env_") || strings.HasPrefix(name, "dir_") ||
		strings.HasPrefix(name, "sqlite_") {
		return true
	}
	switch name {
	case "chan_send", "chan_send_str", "chan_try_send", "exec_cmd", "write_stdout", "flush_stdout", "sleep_ms", "thread_spawn":
		return true
	}
	return false
}

// isSharedStateBuiltin: calls that change an object other code can hold too.
func isSharedStateBuiltin(name string) bool {
	return strings.HasPrefix(name, "chan_") || strings.HasPrefix(name, "mutex_") || name == "thread_join"
}

// isContainerWrite: calls that change or use up part of their first argument.
func isContainerWrite(name string) bool {
	return name == "push" || name == "map_set" || name == "map_del" || isSharedStateBuiltin(name)
}

func (c *Checker) structFieldIsSecret(structName, fieldName string) bool {
	sd, ok := c.structs[structName]
	if !ok {
		return false
	}
	for _, f := range sd.Fields {
		if f.Name == fieldName {
			return f.Secret
		}
	}
	return false
}

func (c *Checker) anyStructHasSecret() bool {
	for _, sd := range c.structs {
		for _, fld := range sd.Fields {
			if fld.Secret {
				return true
			}
		}
	}
	return false
}

// secretMark is the `@secret ` in front of result i, or "".
func (fn *FnDecl) secretMark(i int) string {
	if i < len(fn.RetSecret) && fn.RetSecret[i] {
		return "@secret "
	}
	return ""
}

// secretResultHidden refuses a use of fn that would hide the `@secret` on its results from callers.
func (c *Checker) secretResultHidden(fn *FnDecl, sp Span, as string) *Diagnostic {
	if fn.RetSecret == nil {
		return nil
	}
	return &Diagnostic{ErrorCode: "E109_SECRET_FLOW_LEAK", File: c.file, Span: sp,
		Message:       fmt.Sprintf("%q has a `@secret` result, so it cannot be used as %s, which would hide that", fn.Name, as),
		SuggestedEdit: "call it by its own name"}
}

func (c *Checker) fnHasAnySecret(fn *FnDecl) bool {
	found := c.anyStructHasSecret() || fn.RetSecret != nil
	params := func(ps []Param) {
		for _, p := range ps {
			found = found || p.Secret
		}
	}
	params(fn.Params)
	visitStmts(fn.Body, func(e Expr) {
		if fl, ok := e.(*FnLitExpr); ok {
			params(fl.Params)
		}
		if ce, ok := e.(*CallExpr); ok && c.funcs[ce.Callee] != nil {
			found = found || c.funcs[ce.Callee].RetSecret != nil
		}
	}, func(st Stmt) {
		if vd, ok := st.(*VarDeclStmt); ok {
			found = found || vd.Secret
		}
	})
	return found
}

// secretFlow follows `@secret` data through one function. vars and types are per block:
// a declaration in an inner block must not change what the outer name means.
type secretFlow struct {
	c     *Checker
	fn    *FnDecl
	rets  []bool // the `@secret` results of fn; nil inside a closure
	vars  map[string]bool
	types map[string]TypeRef
}

// checkSecretFlow validates non-interference for all `@secret` values inside fn.
func (c *Checker) checkSecretFlow(fn *FnDecl) *Diagnostic {
	if fn == nil || fn.Imported || fn.ExternABI != "" || fn.Ghost || !c.fnHasAnySecret(fn) {
		return nil
	}
	if fn.RetSecret != nil && fn.Name == "main" {
		return c.secretResultHidden(fn, fn.NameSpan, "the start of the program")
	}
	sf := &secretFlow{c: c, fn: fn, rets: fn.RetSecret, vars: map[string]bool{}, types: map[string]TypeRef{}}
	for _, p := range fn.Params {
		sf.declare(p.Name, p.Type, p.Secret)
	}
	return sf.stmts(fn.Body, false)
}

func (sf *secretFlow) declare(name string, ty TypeRef, secret bool) {
	if name != "_" && name != "" {
		sf.types[name], sf.vars[name] = ty, secret
	}
}

// scoped runs f and then forgets the names it declared.
func (sf *secretFlow) scoped(f func() *Diagnostic) *Diagnostic {
	vars, types := sf.vars, sf.types
	sf.vars, sf.types = make(map[string]bool, len(vars)), make(map[string]TypeRef, len(types))
	for k, v := range vars {
		sf.vars[k] = v
	}
	for k, v := range types {
		sf.types[k] = v
	}
	d := f()
	sf.vars, sf.types = vars, types
	return d
}

func (sf *secretFlow) block(ss []Stmt, pc bool) *Diagnostic {
	return sf.scoped(func() *Diagnostic { return sf.stmts(ss, pc) })
}

func (sf *secretFlow) leak(sp Span, hint, format string, args ...any) *Diagnostic {
	return &Diagnostic{ErrorCode: "E109_SECRET_FLOW_LEAK", File: sf.c.file, Span: sp,
		Message: fmt.Sprintf(format, args...), SuggestedEdit: hint}
}

func (sf *secretFlow) typeOf(e Expr) TypeRef {
	if id, ok := e.(*IdentExpr); ok {
		if ty, known := sf.types[id.Name]; known {
			return ty
		}
	}
	return sf.c.exprTypes[e]
}

func (sf *secretFlow) fieldIsSecret(ty TypeRef, field string) bool {
	if ty.Name == "Ref" {
		return sf.c.structFieldIsSecret(ty.DType, field)
	}
	return sf.c.structFieldIsSecret(ty.Name, field)
}

// secretResult reports whether result i of e depends on `@secret` data. A function that marks
// some of its results has judged the others in its own body, so only the marked ones do.
func (sf *secretFlow) secretResult(e Expr, i int) bool {
	if ce, ok := e.(*CallExpr); ok {
		_, local := sf.types[ce.Callee]
		if fn := sf.c.funcs[ce.Callee]; fn != nil && !local && fn.RetSecret != nil {
			return i < len(fn.RetSecret) && fn.RetSecret[i]
		}
	}
	return sf.secret(e)
}

// secret reports whether the value of e depends on `@secret` data.
func (sf *secretFlow) secret(e Expr) bool {
	any := func(es ...Expr) bool {
		for _, x := range es {
			if x != nil && sf.secret(x) {
				return true
			}
		}
		return false
	}
	switch x := e.(type) {
	case *IdentExpr:
		return sf.vars[x.Name]
	case *UnaryExpr:
		return any(x.X)
	case *TryExpr:
		return any(x.X)
	case *CoalesceExpr:
		return any(x.Left, x.Right)
	case *BinaryExpr:
		return any(x.Left, x.Right)
	case *FieldExpr:
		return sf.fieldIsSecret(sf.typeOf(x.X), x.Field) || any(x.X)
	case *IndexExpr:
		return sf.vars[x.Base] || any(x.BaseExpr, x.Index) || any(x.Rest...)
	case *SliceExpr:
		return sf.vars[x.Base] || any(x.Lo, x.Hi)
	case *CallExpr:
		if sf.declassifies(x) {
			return false
		}
		_, local := sf.types[x.Callee]
		if fn := sf.c.funcs[x.Callee]; fn != nil && !local && fn.RetSecret != nil {
			return true
		}
		if sf.vars[exprBaseName(x)] {
			return true
		}
		for _, a := range x.Args {
			if any(a.Expr) {
				return true
			}
		}
	}
	// A struct literal is not secret as a whole: its secret values sit in `@secret` fields.
	return false
}

// anyHandle stands for the shared objects an interface or function value may hold.
const anyHandle = "*"

// handles collects the kinds of shared object that a ty value gives access to.
func (c *Checker) handles(ty TypeRef, out, seen map[string]bool) {
	key := ty.Name + ":" + ty.DType
	if seen[key] {
		return
	}
	seen[key] = true
	switch ty.Name {
	case "Ref", "Mutex", "Chan":
		out[key] = true
	}
	switch ty.Name {
	case "Ref", "Mutex", "Chan", "Slice":
		if ty.DType != "" {
			c.handles(c.elemTypeFromKey(ty.DType, ty.Span), out, seen)
		}
	case "Array":
		c.handles(c.elemType(ty, ty.Span), out, seen)
		return
	case "Map":
		if ty.DType != "" {
			c.handles(c.mapValType(ty.DType, ty.Span), out, seen)
		}
		return
	case "Func":
		out[anyHandle] = true
		return
	}
	if c.ifaces[ty.Name] != nil {
		out[anyHandle] = true
	}
	if sd := c.structs[ty.Name]; sd != nil {
		if sd.WeakOf != nil {
			c.handles(TypeRef{Name: "Ref", DType: sd.WeakOf.Name, Span: ty.Span}, out, seen)
		}
		for _, f := range sd.Fields {
			c.handles(f.Type, out, seen)
		}
	}
	if ed := c.enums[ty.Name]; ed != nil {
		for _, v := range ed.Variants {
			if v.HasType {
				c.handles(v.Type, out, seen)
			}
		}
	}
}

// secretPlace is secret for a place that itself holds `@secret` data; a secret index alone does not count.
func (sf *secretFlow) secretPlace(e Expr) bool {
	switch x := e.(type) {
	case *IdentExpr:
		return sf.vars[x.Name]
	case *FieldExpr:
		return sf.fieldIsSecret(sf.typeOf(x.X), x.Field) || sf.secretPlace(x.X)
	case *IndexExpr:
		return sf.vars[x.Base] || x.BaseExpr != nil && sf.secretPlace(x.BaseExpr)
	case *SliceExpr:
		return sf.vars[x.Base]
	}
	return false
}

// mayShare reports whether the value of e can give access to a public shared object of a kind in want.
// A call may pass on any object that its arguments, or the function value itself, can reach.
func (sf *secretFlow) mayShare(e Expr, want map[string]bool) bool {
	overlaps := func(ty TypeRef) bool {
		have := map[string]bool{}
		sf.c.handles(ty, have, map[string]bool{})
		for k := range have {
			if k == anyHandle || want[k] {
				return true
			}
		}
		return false
	}
	switch x := e.(type) {
	case *IdentExpr, *FieldExpr, *IndexExpr, *SliceExpr:
		if _, _, isPlace := checkerPlacePath(e); !isPlace {
			if fe, ok := e.(*FieldExpr); ok {
				return overlaps(sf.typeOf(e)) && sf.mayShare(fe.X, want)
			}
			if ie, ok := e.(*IndexExpr); ok && ie.BaseExpr != nil {
				return overlaps(sf.typeOf(e)) && sf.mayShare(ie.BaseExpr, want)
			}
		}
		return !sf.secretPlace(e) && overlaps(sf.typeOf(e))
	case *StructLitExpr:
		for _, f := range x.Fields {
			if sf.mayShare(f.Value, want) {
				return true
			}
		}
	case *CallExpr:
		for _, a := range x.Args {
			if sf.mayShare(a.Expr, want) {
				return true
			}
		}
		from := x.Callee
		if ty, ok := sf.types[from]; ok && ty.Name == "Func" {
			return !sf.vars[from]
		}
		if dot := strings.IndexByte(from, '.'); dot > 0 {
			if ty, ok := sf.types[from[:dot]]; ok {
				return !sf.vars[from[:dot]] && overlaps(ty)
			}
		}
	}
	return false
}

// publicShare reports whether e, of type ty, can give access to a public shared object.
func (sf *secretFlow) publicShare(e Expr, ty TypeRef) bool {
	want := map[string]bool{}
	sf.c.handles(ty, want, map[string]bool{})
	delete(want, anyHandle) // writing through a function or interface value is refused at the call
	return len(want) > 0 && sf.mayShare(e, want)
}

// publicAlias refuses to give a public shared object a secret name: a secret stored
// through that name could be read back through the public one.
func (sf *secretFlow) publicAlias(e Expr, ty TypeRef, sp Span, name string) *Diagnostic {
	if !sf.publicShare(e, ty) {
		return nil
	}
	return sf.leak(sp, "create the shared object as `@secret`, or copy the values out of it",
		"`@secret` %q would share its contents with a public value", name)
}

// carriesSecret reports whether a ty value has a `@secret` field somewhere inside.
func (c *Checker) carriesSecret(ty TypeRef, seen map[string]bool) bool {
	key := ty.Name + ":" + ty.DType
	if seen[key] {
		return false
	}
	seen[key] = true
	switch ty.Name {
	case "Ref", "Mutex", "Chan", "Slice":
		return ty.DType != "" && c.carriesSecret(c.elemTypeFromKey(ty.DType, ty.Span), seen)
	case "Array":
		return c.carriesSecret(c.elemType(ty, ty.Span), seen)
	case "Map":
		return ty.DType != "" && c.carriesSecret(c.mapValType(ty.DType, ty.Span), seen)
	}
	if sd := c.structs[ty.Name]; sd != nil {
		if sd.WeakOf != nil && c.carriesSecret(*sd.WeakOf, seen) {
			return true
		}
		for _, f := range sd.Fields {
			if f.Secret || c.carriesSecret(f.Type, seen) {
				return true
			}
		}
	}
	if ed := c.enums[ty.Name]; ed != nil {
		for _, v := range ed.Variants {
			if v.HasType && c.carriesSecret(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

// ownPlace reports whether changing the place e changes only a variable of the function:
// its type is known and no shared object lies on the way to it.
func (c *Checker) ownPlace(e Expr, types map[string]TypeRef) bool {
	own := func(ty TypeRef) bool {
		return ty.Name != "" && ty.Name != "Ref" && ty.Name != "Mutex" && ty.Name != "Chan"
	}
	switch x := e.(type) {
	case *IdentExpr:
		return own(types[x.Name])
	case *FieldExpr:
		return c.ownPlace(x.X, types) && own(c.exprTypes[x])
	case *IndexExpr:
		if x.BaseExpr != nil {
			return c.ownPlace(x.BaseExpr, types) && own(c.exprTypes[x])
		}
		return own(types[x.Base]) && own(c.exprTypes[x])
	}
	return false
}

// quiet reports whether calling fn can be noticed only through its result and `mut` arguments.
func (c *Checker) quiet(fn *FnDecl, seen map[*FnDecl]bool) bool {
	if fn == nil || fn.ExternABI != "" {
		return false
	}
	if seen[fn] {
		return true
	}
	seen[fn] = true
	types := map[string]TypeRef{}
	for _, p := range fn.Params {
		types[p.Name] = p.Type
	}
	ok := true
	shared := func(name string) bool { return !c.ownPlace(&IdentExpr{Name: name}, types) }
	visitStmts(fn.Body, func(e Expr) {
		ce, isCall := e.(*CallExpr)
		if !isCall || !ok {
			return
		}
		callee := c.funcs[ce.Callee]
		for i, a := range ce.Args {
			changes := a.Mode == ModeMut || i == 0 && isContainerWrite(ce.Callee) ||
				callee != nil && i < len(callee.Params) && callee.Params[i].Mode == ModeMut
			if changes && !c.ownPlace(a.Expr, types) {
				ok = false
				return
			}
		}
		if callee != nil {
			ok = c.quiet(callee, seen)
			return
		}
		if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
			ok = c.enums[ce.Callee[:dot]] != nil
			return
		}
		_, builtin := builtinSigs[ce.Callee]
		ok = builtin && !isSecretLeakSinkBuiltin(ce.Callee) && !isSharedStateBuiltin(ce.Callee)
	}, func(st Stmt) {
		switch s := st.(type) {
		case *VarDeclStmt:
			types[s.Name] = c.exprTypes[s.Init]
			if s.Type != nil {
				types[s.Name] = *s.Type
			}
		case *FieldAssignStmt:
			ok = ok && !shared(s.Base)
		case *IndexAssignStmt:
			ok = ok && !shared(s.Base)
		case *WithStmt:
			ok = ok && !s.IsMut
		}
	})
	return ok
}

// sinks checks every call and struct literal inside e. pc says whether running e at all
// already depends on a secret.
func (sf *secretFlow) sinks(e Expr, pc bool) *Diagnostic {
	each := func(es ...Expr) *Diagnostic {
		for _, x := range es {
			if x == nil {
				continue
			}
			if d := sf.sinks(x, pc); d != nil {
				return d
			}
		}
		return nil
	}
	switch x := e.(type) {
	case *FnLitExpr:
		rets := sf.rets
		sf.rets = nil
		defer func() { sf.rets = rets }()
		return sf.scoped(func() *Diagnostic {
			for _, p := range x.Params {
				sf.declare(p.Name, p.Type, p.Secret)
			}
			return sf.stmts(x.Body, pc)
		})
	case *UnaryExpr:
		return each(x.X)
	case *TryExpr:
		if d := each(x.X); d != nil {
			return d
		}
		if pc || sf.secret(x.X) {
			return sf.leak(x.Span, "handle the `@secret` Result/Option explicitly without early return or `declassify(...)` first",
				"cannot propagate `@secret` Result/Option with `?`: early return would leak secret control flow")
		}
		return nil
	case *CoalesceExpr:
		if d := each(x.Left); d != nil {
			return d
		}
		return sf.sinks(x.Right, pc || sf.secret(x.Left))
	case *BinaryExpr:
		if d := each(x.Left); d != nil {
			return d
		}
		// the right side of a short-circuit operator runs only for some left values
		return sf.sinks(x.Right, pc || (x.Op == "&&" || x.Op == "||" || x.Op == "==>") && sf.secret(x.Left))
	case *FieldExpr:
		return each(x.X)
	case *IndexExpr:
		if d := each(x.BaseExpr, x.Index); d != nil {
			return d
		}
		var bty TypeRef
		if x.BaseExpr != nil {
			bty = sf.typeOf(x.BaseExpr)
		} else {
			bty = sf.types[x.Base]
		}
		if bty.Name == "Array" && sf.secret(x.Index) {
			return sf.leak(x.Index.exprSpan(), "declassify the index or avoid secret-dependent indexing into stack arrays",
				"cannot index fixed-size array with `@secret` value (timing and bounds-error side channel)")
		}
		return each(x.Rest...)
	case *SliceExpr:
		if sf.types[x.Base].Name == "Array" && (sf.secret(x.Lo) || sf.secret(x.Hi)) {
			return sf.leak(x.Span, "declassify slice bounds before slicing a fixed-size array",
				"cannot slice fixed-size array with `@secret` bounds")
		}
		return each(x.Lo, x.Hi)
	case *StructLitExpr:
		sd := sf.c.structs[x.TypeName]
		for i, fld := range x.Fields {
			if d := each(fld.Value); d != nil {
				return d
			}
			name := fld.Name
			if name == "" && sd != nil && i < len(sd.Fields) {
				name = sd.Fields[i].Name
			}
			if !sf.c.structFieldIsSecret(x.TypeName, name) {
				if sf.secret(fld.Value) {
					return sf.leak(x.Span, fmt.Sprintf("annotate field `%s` with `@secret` or pass through `sha256_hex`/`ed25519_sign`/`declassify`", name),
						"cannot smuggle `@secret` value into non-secret field `%s.%s`", x.TypeName, name)
				}
			} else if d := sf.publicAlias(fld.Value, sf.typeOf(fld.Value), fld.Value.exprSpan(), name); d != nil {
				return d
			}
		}
	case *CallExpr:
		for _, a := range x.Args {
			if d := each(a.Expr); d != nil {
				return d
			}
		}
		return sf.call(x, pc)
	}
	return nil
}

// declassified: e is a direct `declassify(...)` call.
func (sf *secretFlow) declassified(e Expr) bool {
	x, ok := e.(*CallExpr)
	return ok && x.Callee == "declassify" && sf.declassifies(x)
}

func (sf *secretFlow) call(x *CallExpr, pc bool) *Diagnostic {
	if sf.declassifies(x) {
		return nil
	}
	const move = "move the call out of `@secret`-dependent branches or audit with `declassify(...)`"
	secretArg := -1
	for i, a := range x.Args {
		if sf.secret(a.Expr) {
			secretArg = i
			break
		}
	}
	// observable refuses a call that someone outside can see happen, or that shows its arguments
	observable := func(what, hint string) *Diagnostic {
		if pc {
			return sf.leak(x.Span, move, "implicit secret control flow cannot invoke %s", what)
		}
		if secretArg >= 0 {
			return sf.leak(x.Args[secretArg].Span, hint, "`@secret` value cannot flow into %s", what)
		}
		return nil
	}

	recv, meth := "", ""
	if dot := strings.IndexByte(x.Callee, '.'); dot > 0 {
		recv, meth = x.Callee[:dot], x.Callee[dot+1:]
	}
	if rty, ok := sf.types[recv]; ok && isCapType(rty.Name) {
		return observable(fmt.Sprintf("capability sink `%s.%s`", rty.Name, meth), "hash/sign with `sha256_hex`/`ed25519_sign` or explicitly audit with `declassify(...)`")
	} else if ok && sf.c.ifaces[rty.Name] != nil {
		if sf.vars[recv] {
			return sf.leak(x.Span, move, "which `%s.%s` runs depends on a `@secret` value", rty.Name, meth)
		}
		return observable(fmt.Sprintf("interface method `%s.%s`", rty.Name, meth), "call a concrete function with an `@secret` parameter or audit with `declassify(...)`")
	}
	if fty, ok := sf.types[x.Callee]; ok && fty.Name == "Func" {
		if sf.vars[x.Callee] {
			return sf.leak(x.Span, move, "which function %q runs depends on a `@secret` value", x.Callee)
		}
		return observable(fmt.Sprintf("indirect function value %q", x.Callee), "call a named function with an `@secret` parameter or declassify explicitly")
	}

	callee := sf.c.funcs[x.Callee]
	if callee == nil && recv != "" && sf.c.enums[recv] == nil {
		return observable(fmt.Sprintf("`%s`", x.Callee), "declassify the value explicitly")
	}
	if callee == nil && isSecretLeakSinkBuiltin(x.Callee) {
		return observable(fmt.Sprintf("output sink %q", x.Callee), "never log/write raw secrets; use `sha256_hex`/`ed25519_sign` or explicit `declassify(...)`")
	}
	if callee == nil && x.Callee == "assert" {
		if len(x.Args) > 1 && sf.secret(x.Args[1].Expr) {
			return sf.leak(x.Args[1].Span, "use a fixed message", "a failing `assert` would print its `@secret` message")
		}
		if pc || secretArg >= 0 {
			return sf.leak(x.Span, "return a result that callers must `declassify` instead of stopping", "a failing `assert` would reveal a `@secret` condition")
		}
		return nil
	}
	if callee == nil && isContainerWrite(x.Callee) && len(x.Args) > 0 && (pc || secretArg > 0) && !sf.secret(x.Args[0].Expr) {
		name := x.Callee
		if rid := rootIdent(x.Args[0].Expr); rid != nil {
			name = rid.Name
		}
		return sf.leak(x.Span, fmt.Sprintf("annotate %q with `@secret` or declassify the value explicitly", name),
			"cannot smuggle `@secret` value into non-secret container %q via %s", name, x.Callee)
	}
	if callee == nil && isContainerWrite(x.Callee) {
		for _, a := range x.Args[min(1, len(x.Args)):] { // the container is secret here, or nothing is
			if sf.secretPlace(x.Args[0].Expr) {
				if d := sf.publicAlias(a.Expr, sf.typeOf(a.Expr), a.Span, exprBaseName(x.Args[0].Expr)); d != nil {
					return d
				}
			}
		}
	}
	if callee == nil || callee.Ghost {
		return nil
	}
	if pc && !sf.c.quiet(callee, map[*FnDecl]bool{}) {
		return sf.leak(x.Span, move, "implicit secret control flow cannot call %q, which has effects outside its result", callee.Name)
	}
	for i, a := range x.Args {
		if i >= len(callee.Params) {
			break
		}
		p, isSecret := callee.Params[i], sf.secret(a.Expr)
		isMut := p.Mode == ModeMut || a.Mode == ModeMut
		if isSecret && !p.Secret {
			return sf.leak(a.Span, fmt.Sprintf("mark parameter %q as `@secret` or pass through `sha256_hex`/`ed25519_sign`/`declassify`", p.Name),
				"cannot pass `@secret` value to non-secret parameter %q of %q", p.Name, callee.Name)
		}
		if callee.ExternABI != "" && !p.Secret && !sf.declassified(a.Expr) && sf.c.carriesSecret(sf.typeOf(a.Expr), map[string]bool{}) {
			return sf.leak(a.Span, fmt.Sprintf("pass only the fields it needs, mark parameter %q as `@secret`, or audit with `declassify(...)`", p.Name),
				"C function %q could read the `@secret` fields inside %q", callee.Name, p.Name)
		}
		if isMut && !isSecret {
			name := p.Name
			if rid := rootIdent(a.Expr); rid != nil {
				name = rid.Name
			}
			hint := fmt.Sprintf("declare %q with `@secret`", name)
			if pc {
				return sf.leak(a.Span, hint, "implicit secret control flow cannot mutate non-secret binding %q via `mut` parameter of %q", name, callee.Name)
			}
			if p.Secret {
				return sf.leak(a.Span, hint, "%q can write a secret into its `@secret mut` parameter %q, but %q is not secret", callee.Name, p.Name, name)
			}
		}
		if p.Secret {
			if d := sf.publicAlias(a.Expr, p.Type, a.Span, p.Name); d != nil {
				return d
			}
		}
	}
	return nil
}

func (sf *secretFlow) stmts(ss []Stmt, pc bool) *Diagnostic {
	for i, st := range ss {
		if d := sf.stmt(st, pc); d != nil {
			return d
		}
		// The hidden counter of a `range` over a secret slice, declared just before, is secret too.
		if i > 0 {
			n, _ := ss[i-1].(*VarDeclStmt)
			if count, _ := st.(*VarDeclStmt); count != nil && n != nil && n.RangeOf && sf.vars[n.Name] {
				sf.vars[count.Name] = true
			}
		}
	}
	return nil
}

func (sf *secretFlow) stmt(st Stmt, pc bool) *Diagnostic {
	toVar := func(name string, sp Span) *Diagnostic {
		return sf.leak(sp, fmt.Sprintf("declare %q with `@secret` or explicitly audit with `declassify(...)`", name),
			"cannot flow `@secret` data (or secret branch) into non-secret variable %q", name)
	}
	jump := func(sp Span, what string) *Diagnostic {
		if !pc {
			return nil
		}
		return sf.leak(sp, "compute the result without leaving the `@secret` branch early, or explicitly `declassify(...)`",
			"implicit secret control flow cannot execute %s in %q", what, sf.fn.Name)
	}
	switch s := st.(type) {
	case *VarDeclStmt:
		if s.Ghost {
			return nil
		}
		if d := sf.sinks(s.Init, pc); d != nil {
			return d
		}
		ty := sf.typeOf(s.Init)
		if s.Type != nil {
			ty = *s.Type
		}
		secret := s.Secret || pc || sf.secret(s.Init)
		if secret {
			if d := sf.publicAlias(s.Init, ty, s.Span, s.Name); d != nil {
				return d
			}
		}
		sf.declare(s.Name, ty, secret)
	case *MultiVarDeclStmt:
		if d := sf.sinks(s.Init, pc); d != nil {
			return d
		}
		var rets []TypeRef
		if ce, ok := s.Init.(*CallExpr); ok {
			if b, isBuiltin := sf.c.builtinMultiRetTypes(ce); isBuiltin {
				rets = b
			} else if callee := sf.c.funcs[ce.Callee]; callee != nil {
				rets = callee.RetTypes
			} else if recv, meth, dotted := strings.Cut(ce.Callee, "."); dotted {
				if im := sf.c.ifaces[sf.types[recv].Name].method(meth); im != nil {
					rets = im.RetTypes
				}
			}
		}
		for i, name := range s.Names {
			secret := pc || sf.secretResult(s.Init, i)
			var ty TypeRef
			if i < len(rets) {
				ty = rets[i]
			}
			if secret && name != "_" {
				if d := sf.publicAlias(s.Init, ty, s.Span, name); d != nil {
					return d
				}
			}
			sf.declare(name, ty, secret)
		}
	case *MultiAssignStmt:
		if d := sf.sinks(s.Init, pc); d != nil {
			return d
		}
		for i, name := range s.Names {
			if name != "_" && !sf.vars[name] && (pc || sf.secretResult(s.Init, i)) {
				return toVar(name, s.Span)
			}
		}
		for _, name := range s.Names {
			if sf.vars[name] {
				if d := sf.publicAlias(s.Init, sf.types[name], s.Span, name); d != nil {
					return d
				}
			}
		}
	case *AssignStmt:
		if d := sf.sinks(s.Value, pc); d != nil || s.Name == "_" {
			return d
		}
		if sf.vars[s.Name] {
			return sf.publicAlias(s.Value, sf.typeOf(s.Value), s.Span, s.Name)
		}
		if pc || sf.secret(s.Value) {
			return toVar(s.Name, s.Span)
		}
	case *FieldAssignStmt:
		if d := sf.sinks(s.Value, pc); d != nil {
			return d
		}
		if sf.vars[s.Base] || sf.fieldIsSecret(sf.types[s.Base], s.Field) {
			return sf.publicAlias(s.Value, sf.typeOf(s.Value), s.Span, s.Base+"."+s.Field)
		}
		if pc || sf.secret(s.Value) {
			return sf.leak(s.Span, "mark the target field `@secret` or declassify explicitly",
				"cannot flow `@secret` data into non-secret field `%s.%s`", s.Base, s.Field)
		}
	case *IndexAssignStmt:
		if sf.types[s.Base].Name == "Array" && sf.secret(s.Index) {
			return sf.leak(s.Index.exprSpan(), "declassify the index or avoid secret-dependent indexing into stack arrays",
				"cannot index fixed-size array with `@secret` value (timing and bounds-error side channel)")
		}
		secret := pc
		for _, e := range append([]Expr{s.Index, s.Value}, s.Rest...) {
			if d := sf.sinks(e, pc); d != nil {
				return d
			}
			secret = secret || sf.secret(e)
		}
		if sf.vars[s.Base] {
			return sf.publicAlias(s.Value, sf.typeOf(s.Value), s.Span, s.Base)
		}
		if secret {
			return sf.leak(s.Span, fmt.Sprintf("declare %q with `@secret` or declassify explicitly", s.Base),
				"cannot flow `@secret` data into non-secret slice %q", s.Base)
		}
	case *ReturnStmt:
		vals := s.Values
		if len(vals) == 0 && s.Value != nil {
			vals = []Expr{s.Value}
		}
		for i, v := range vals {
			if d := sf.sinks(v, pc); d != nil {
				return d
			}
			secret := func(at, i int) bool { return (at >= len(sf.rets) || !sf.rets[at]) && sf.secretResult(v, i) }
			leaks := secret(i, 0)
			if len(s.Values) == 0 { // one call may give all results
				for at := 1; at < len(sf.fn.RetTypes); at++ {
					leaks = leaks || secret(at, at)
				}
			}
			if pc || leaks {
				return sf.leak(s.Span, "mark the result `@secret`, return a cryptographic digest/signature (`sha256_hex`/`ed25519_sign`) or explicitly `declassify(...)`",
					"cannot return `@secret` value directly from %q", sf.fn.Name)
			}
			if i < len(sf.rets) && sf.rets[i] && !sf.secret(v) {
				if d := sf.publicAlias(v, sf.typeOf(v), s.Span, "result"); d != nil {
					return d
				}
			}
		}
		return jump(s.Span, "early return")
	case *BreakStmt:
		return jump(s.Span, "`break`")
	case *ContinueStmt:
		return jump(s.Span, "`continue`")
	case *IfStmt:
		if d := sf.sinks(s.Cond, pc); d != nil {
			return d
		}
		pc = pc || sf.secret(s.Cond)
		if d := sf.block(s.Then, pc); d != nil {
			return d
		}
		return sf.block(s.Else, pc)
	case *WhileStmt:
		pc = pc || sf.secret(s.Cond) // the condition runs again only if it was true before
		if d := sf.sinks(s.Cond, pc); d != nil {
			return d
		}
		return sf.block(s.Body, pc)
	case *MatchStmt:
		if d := sf.sinks(s.Expr, pc); d != nil {
			return d
		}
		pc = pc || sf.secret(s.Expr)
		ed := sf.c.enums[sf.typeOf(s.Expr).Name]
		for _, arm := range s.Arms {
			d := sf.scoped(func() *Diagnostic {
				var ty TypeRef
				for i := 0; ed != nil && i < len(ed.Variants); i++ {
					if ed.Variants[i].Name == arm.Variant {
						ty = ed.Variants[i].Type
					}
				}
				// A public shared object stays public inside a secret branch, so writing to it is refused.
				share := arm.Binding != "" && arm.Binding != "_" && sf.publicShare(s.Expr, ty)
				if share && sf.secret(s.Expr) {
					return sf.publicAlias(s.Expr, ty, s.Expr.exprSpan(), arm.Binding)
				}
				sf.declare(arm.Binding, ty, pc && !share)
				return sf.stmts(arm.Body, pc)
			})
			if d != nil {
				return d
			}
		}
	case *SwitchStmt:
		if d := sf.sinks(s.Expr, pc); d != nil {
			return d
		}
		pc = pc || s.Expr != nil && sf.secret(s.Expr)
		for _, sc := range s.Cases {
			for _, v := range sc.Values {
				if d := sf.sinks(v, pc); d != nil {
					return d
				}
				pc = pc || sf.secret(v) // later cases are reached only if this one did not match
			}
			if d := sf.block(sc.Body, pc); d != nil {
				return d
			}
		}
		for _, sc := range s.Cases { // `default` may be written before a secret case
			if sc.Default && pc {
				if d := sf.block(sc.Body, pc); d != nil {
					return d
				}
			}
		}
	case *RegionStmt:
		return sf.block(s.Body, pc)
	case *WithStmt:
		if d := sf.sinks(s.Target, pc); d != nil {
			return d
		}
		return sf.scoped(func() *Diagnostic {
			ty := sf.typeOf(s.Target)
			if ty.Name == "Mutex" && ty.DType != "" {
				ty = sf.c.elemType(ty, s.Span)
			}
			sf.declare(s.Name, ty, sf.secret(s.Target))
			return sf.stmts(s.Body, pc)
		})
	case *DeferStmt:
		return sf.stmt(s.Stmt, pc)
	case *ExprStmt:
		return sf.sinks(s.Expr, pc)
	}
	return nil
}
