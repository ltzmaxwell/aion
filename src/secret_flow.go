package main

import (
	"fmt"
	"strings"
)

// Phase 14B: Static Information-Flow & Non-Interference Checker for `@secret` data.
// Enforces that `@secret`-annotated parameters, local variables, and struct fields cannot leak
// directly, via variable/struct/slice smuggling, or via implicit control flow (branching on a secret)
// into capability sinks (`Net`, `Dir`, `Env`), IO/print builtins, public `mut` outputs, or return values
// without passing through an explicit cryptographic (`sha256`, `ed25519_sign`, `ed25519_pubkey`)
// or audited `declassify(...)` boundary.

func isSecretDeclassifyBuiltin(name string) bool {
	switch name {
	case "declassify", "sha256", "sha256_hex", "sha256_bytes", "ed25519_sign", "ed25519_pubkey":
		return true
	}
	return false
}

func isSecretLeakSinkBuiltin(name string) bool {
	if strings.HasPrefix(name, "print_") || strings.HasPrefix(name, "file_") ||
		strings.HasPrefix(name, "http_") || strings.HasPrefix(name, "tcp_") ||
		strings.HasPrefix(name, "udp_") || strings.HasPrefix(name, "net_") ||
		strings.HasPrefix(name, "env_") || strings.HasPrefix(name, "dir_") {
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

func (c *Checker) fnHasAnySecret(fn *FnDecl) bool {
	found := c.anyStructHasSecret()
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
	vars  map[string]bool
	types map[string]TypeRef
}

// checkSecretFlow validates non-interference for all `@secret` values inside fn.
func (c *Checker) checkSecretFlow(fn *FnDecl) *Diagnostic {
	if fn == nil || fn.Imported || fn.ExternABI != "" || fn.Ghost || !c.fnHasAnySecret(fn) {
		return nil
	}
	sf := &secretFlow{c: c, fn: fn, vars: map[string]bool{}, types: map[string]TypeRef{}}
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
	case *BinaryExpr:
		return any(x.Left, x.Right)
	case *FieldExpr:
		return sf.fieldIsSecret(sf.typeOf(x.X), x.Field) || any(x.X)
	case *IndexExpr:
		return sf.vars[x.Base] || any(x.BaseExpr, x.Index) || any(x.Rest...)
	case *SliceExpr:
		return sf.vars[x.Base] || any(x.Lo, x.Hi)
	case *CallExpr:
		if isSecretDeclassifyBuiltin(x.Callee) && sf.c.funcs[x.Callee] == nil {
			return false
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

// sharedHandle reports whether copies of a ty value still refer to one shared object.
func (sf *secretFlow) sharedHandle(ty TypeRef, seen map[string]bool) bool {
	switch ty.Name {
	case "Ref", "Mutex", "Chan":
		return true
	case "Slice":
		return ty.DType != "" && sf.sharedHandle(sf.c.elemTypeFromKey(ty.DType, ty.Span), seen)
	case "Map":
		return ty.DType != "" && sf.sharedHandle(sf.c.mapValType(ty.DType, ty.Span), seen)
	}
	if seen[ty.Name] {
		return false
	}
	next := map[string]bool{ty.Name: true}
	for k := range seen {
		next[k] = true
	}
	if sd := sf.c.structs[ty.Name]; sd != nil {
		for _, f := range sd.Fields {
			if sf.sharedHandle(f.Type, next) {
				return true
			}
		}
	}
	if ed := sf.c.enums[ty.Name]; ed != nil {
		for _, v := range ed.Variants {
			if v.HasType && sf.sharedHandle(v.Type, next) {
				return true
			}
		}
	}
	return false
}

// publicAlias refuses to give a public shared object a secret name: a secret stored
// through that name could be read back through the public one.
func (sf *secretFlow) publicAlias(e Expr, sp Span, name string) *Diagnostic {
	if _, _, isPlace := checkerPlacePath(e); !isPlace || sf.secret(e) || !sf.sharedHandle(sf.typeOf(e), nil) {
		return nil
	}
	return sf.leak(sp, "create the shared object as `@secret`, or copy the values out of it",
		"`@secret` %q would share its contents with a public value", name)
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
	shared := func(name string) bool {
		ty, known := types[name]
		return !known || ty.Name == "Ref" || ty.Name == "Mutex" || ty.Name == "Chan"
	}
	visitStmts(fn.Body, func(e Expr) {
		ce, isCall := e.(*CallExpr)
		if !isCall || !ok {
			return
		}
		if callee := c.funcs[ce.Callee]; callee != nil {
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
		return sf.scoped(func() *Diagnostic {
			for _, p := range x.Params {
				sf.declare(p.Name, p.Type, p.Secret)
			}
			return sf.stmts(x.Body, pc)
		})
	case *UnaryExpr:
		return each(x.X)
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
		return each(x.Rest...)
	case *SliceExpr:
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
					return sf.leak(x.Span, fmt.Sprintf("annotate field `%s` with `@secret` or pass through `sha256`/`ed25519_sign`/`declassify`", name),
						"cannot smuggle `@secret` value into non-secret field `%s.%s`", x.TypeName, name)
				}
			} else if d := sf.publicAlias(fld.Value, fld.Value.exprSpan(), name); d != nil {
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

func (sf *secretFlow) call(x *CallExpr, pc bool) *Diagnostic {
	if isSecretDeclassifyBuiltin(x.Callee) && sf.c.funcs[x.Callee] == nil {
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
		return observable(fmt.Sprintf("capability sink `%s.%s`", rty.Name, meth), "hash/sign with `sha256`/`ed25519_sign` or explicitly audit with `declassify(...)`")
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
		return observable(fmt.Sprintf("output sink %q", x.Callee), "never log/write raw secrets; use `sha256`/`ed25519_sign` or explicit `declassify(...)`")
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
			return sf.leak(a.Span, fmt.Sprintf("mark parameter %q as `@secret` or pass through `sha256`/`ed25519_sign`/`declassify`", p.Name),
				"cannot pass `@secret` value to non-secret parameter %q of %q", p.Name, callee.Name)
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
			if d := sf.publicAlias(a.Expr, a.Span, p.Name); d != nil {
				return d
			}
		}
	}
	return nil
}

func (sf *secretFlow) stmts(ss []Stmt, pc bool) *Diagnostic {
	for _, st := range ss {
		if d := sf.stmt(st, pc); d != nil {
			return d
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
			if d := sf.publicAlias(s.Init, s.Span, s.Name); d != nil {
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
			}
		}
		secret := pc || sf.secret(s.Init)
		for i, name := range s.Names {
			var ty TypeRef
			if i < len(rets) {
				ty = rets[i]
			}
			sf.declare(name, ty, secret)
		}
	case *MultiAssignStmt:
		if d := sf.sinks(s.Init, pc); d != nil {
			return d
		}
		if pc || sf.secret(s.Init) {
			for _, name := range s.Names {
				if name != "_" && !sf.vars[name] {
					return toVar(name, s.Span)
				}
			}
		}
	case *AssignStmt:
		if d := sf.sinks(s.Value, pc); d != nil {
			return d
		}
		if sf.vars[s.Name] {
			return sf.publicAlias(s.Value, s.Span, s.Name)
		}
		if pc || sf.secret(s.Value) {
			return toVar(s.Name, s.Span)
		}
	case *FieldAssignStmt:
		if d := sf.sinks(s.Value, pc); d != nil {
			return d
		}
		if sf.vars[s.Base] || sf.fieldIsSecret(sf.types[s.Base], s.Field) {
			return sf.publicAlias(s.Value, s.Span, s.Base+"."+s.Field)
		}
		if pc || sf.secret(s.Value) {
			return sf.leak(s.Span, "mark the target field `@secret` or declassify explicitly",
				"cannot flow `@secret` data into non-secret field `%s.%s`", s.Base, s.Field)
		}
	case *IndexAssignStmt:
		secret := pc
		for _, e := range append([]Expr{s.Index, s.Value}, s.Rest...) {
			if d := sf.sinks(e, pc); d != nil {
				return d
			}
			secret = secret || sf.secret(e)
		}
		if sf.vars[s.Base] {
			return sf.publicAlias(s.Value, s.Span, s.Base)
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
		for _, v := range vals {
			if d := sf.sinks(v, pc); d != nil {
				return d
			}
			if pc || sf.secret(v) {
				return sf.leak(s.Span, "return a cryptographic digest/signature (`sha256`/`ed25519_sign`) or explicitly `declassify(...)`",
					"cannot return `@secret` value directly from %q", sf.fn.Name)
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
				sf.declare(arm.Binding, ty, pc)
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
				ty = sf.c.elemTypeFromKey(ty.DType, s.Span)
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
