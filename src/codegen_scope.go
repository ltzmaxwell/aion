package main

import "fmt"

// cvar is one Aion variable in one scope. All facts about how C reaches it live here,
// so an inner variable of the same name never inherits them.
type cvar struct {
	name   string
	ty     string // value type ("i64", "str", "slice:*", "structptr:*", ...)
	c      string // C identifier, unique in the emitted C function
	byRef  bool   // captured by reference: `_e->c` is a pointer to the value
	ptr    bool   // c is a pointer to the value (`mut` handle parameter, `with` projection)
	mutRef bool   // Ref[T] reached through `mut`: the caller already holds its write lock
	ghost  bool   // proof-only; has no C variable
	oneUse bool   // VarDeclStmt.OneUse
	okVar  string // per-scope `_vok_N` flag guarding !hasZero channel receive
}

// cIdent gives a user name a C spelling no keyword, macro, libc name or generated name can have.
func cIdent(name string) string { return "v_" + name }

// ref is the C expression naming the variable (a pointer for `structptr:` types).
func (v *cvar) ref() string {
	if v.byRef {
		return "(*_e->" + v.c + ")"
	}
	if v.ptr {
		return "(*" + v.c + ")"
	}
	return v.c
}

// addr is the C address of the variable's value.
func (v *cvar) addr() string {
	switch {
	case v.byRef:
		return "_e->" + v.c
	case v.ptr || isStructPtr(v.ty):
		return v.c
	}
	return "&" + v.c
}

// value is the C expression for the variable's value, also for `structptr:` types.
func (v *cvar) value() string {
	if isStructPtr(v.ty) {
		return "(*" + v.ref() + ")"
	}
	return v.ref()
}

func (g *cgen) push() { g.scopes = append(g.scopes, &cscope{vars: map[string]*cvar{}}) }

// declare adds name to the innermost scope; a repeated name in one function gets a new C identifier.
func (g *cgen) declare(name, ty string) *cvar {
	if g.cnames == nil {
		g.cnames = map[string]int{}
	}
	g.cnames[name]++
	v := &cvar{name: name, ty: ty, c: cIdent(name)}
	if n := g.cnames[name]; n > 1 {
		v.c = fmt.Sprintf("v%d_%s", n, name)
	}
	g.scopes[len(g.scopes)-1].vars[name] = v
	return v
}

func (g *cgen) find(name string) *cvar {
	for i := len(g.scopes) - 1; i >= 0; i-- {
		if v, ok := g.scopes[i].vars[name]; ok {
			return v
		}
	}
	return nil
}

func (g *cgen) lookup(name string, sp Span) string {
	if v := g.find(name); v != nil {
		return v.ty
	}
	g.fail(sp, "unknown variable %q", name)
	return "i64"
}

func (g *cgen) lookupOpt(name string) (string, bool) {
	if v := g.find(name); v != nil && !v.ghost {
		return v.ty, true
	}
	return "", false
}

func (g *cgen) varRef(name string) string {
	if v := g.find(name); v != nil {
		return v.ref()
	}
	return cIdent(name)
}

// isMutRef reports whether e names a Ref[T] whose write lock the caller already holds.
func (g *cgen) isMutRef(e Expr) bool {
	id, ok := e.(*IdentExpr)
	if !ok {
		return false
	}
	v := g.find(id.Name)
	return v != nil && v.mutRef
}

// isGhostVar resolves name in the open scopes first. Before the scopes exist (the analyses that
// run ahead of emission) only names that are ghost everywhere in the function count.
func (g *cgen) isGhostVar(name string) bool {
	if v := g.find(name); v != nil {
		return v.ghost
	}
	return g.alwaysGhost[name]
}

func (g *cgen) ghostNames() map[string]bool {
	out := map[string]bool{}
	for n := range g.alwaysGhost {
		out[n] = true
	}
	for _, sc := range g.scopes {
		for n, v := range sc.vars {
			if v.ghost {
				out[n] = true
			} else {
				delete(out, n)
			}
		}
	}
	return out
}

// alwaysGhostVars lists the names fn declares only as ghost variables.
func alwaysGhostVars(fn *FnDecl) map[string]bool {
	out := collectFnGhostVars(fn)
	if fn == nil || len(out) == 0 {
		return out
	}
	for _, p := range fn.Params {
		if !p.Ghost && !fn.Ghost {
			delete(out, p.Name)
		}
	}
	for name := range runtimeDecls(fn.Body) {
		delete(out, name)
	}
	return out
}

// runtimeDecls collects every non-ghost name declared anywhere in stmts (closures excluded).
func runtimeDecls(stmts []Stmt) map[string]bool {
	out := map[string]bool{}
	var walk func([]Stmt)
	walk = func(ss []Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *VarDeclStmt:
				if !s.Ghost {
					out[s.Name] = true
				}
			case *MultiVarDeclStmt:
				for _, n := range s.Names {
					out[n] = true
				}
			case *IfStmt:
				walk(s.Then)
				walk(s.Else)
			case *WhileStmt:
				walk(s.Body)
			case *RegionStmt:
				walk(s.Body)
			case *WithStmt:
				out[s.Name] = true
				walk(s.Body)
			case *MatchStmt:
				for _, arm := range s.Arms {
					if arm.Binding != "" {
						out[arm.Binding] = true
					}
					walk(arm.Body)
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					walk(sc.Body)
				}
			}
		}
	}
	walk(stmts)
	return out
}

// withParamScope runs f with only the parameters visible, so a contract never reads a local of the same name.
func (g *cgen) withParamScope(f func()) {
	saved := g.scopes
	g.scopes = []*cscope{{vars: g.paramVars}}
	f()
	g.scopes = saved
}
