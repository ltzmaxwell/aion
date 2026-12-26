package main

import (
	"bytes"
	"fmt"
	"strings"
)

// Ghost code never runs, so runnable Gno output leaves it out, as the C output does. A prover
// reads all of it, so with ForVerify nothing here counts as ghost.

// ghostNamesOf holds every place in fn that names one of its ghost parameters or variables.
func (g *gnogen) ghostNamesOf(fn *FnDecl) map[*string]bool {
	if g.opts.ForVerify {
		return nil
	}
	if names, ok := g.ghostNames[fn]; ok {
		return names
	}
	decls := map[*string]bool{}
	for i := range fn.Params {
		if fn.Params[i].Ghost {
			decls[&fn.Params[i].Name] = true
		}
	}
	visitStmts(fn.Body, func(Expr) {}, func(st Stmt) {
		if s, ok := st.(*VarDeclStmt); ok && s.Ghost {
			decls[&s.Name] = true
		}
	})
	names := map[*string]bool{}
	if len(decls) > 0 {
		r := &nameResolver{}
		r.fn(fn)
		for _, local := range r.all {
			ghost := false
			for _, p := range local.refs {
				ghost = ghost || decls[p]
			}
			for _, p := range local.refs {
				if ghost {
					names[p] = true
				}
			}
		}
	}
	g.ghostNames[fn] = names
	return names
}

func (g *gnogen) isGhostFn(name string) bool {
	fn := g.funcs[name]
	return fn != nil && fn.Ghost && !g.opts.ForVerify
}

func (g *gnogen) isGhostParam(fn *FnDecl, i int) bool {
	return fn != nil && i < len(fn.Params) && fn.Params[i].Ghost && !g.opts.ForVerify
}

// usesGhost reports whether e, an expression of the current function, names anything ghost.
func (g *gnogen) usesGhost(e Expr) bool {
	found := false
	visitExpr(e, func(x Expr) {
		switch x := x.(type) {
		case *IdentExpr:
			found = found || g.ghost[&x.Name]
		case *IndexExpr:
			found = found || g.ghost[&x.Base]
		case *SliceExpr:
			found = found || g.ghost[&x.Base]
		case *CallExpr:
			found = found || g.ghost[&x.Callee] || g.isGhostFn(x.Callee)
		}
	}, nil)
	return found
}

// isGhostStmt reports whether st only changes or calls something ghost.
func (g *gnogen) isGhostStmt(st Stmt) bool {
	switch s := st.(type) {
	case *GhostBlockStmt:
		return !g.opts.ForVerify
	case *VarDeclStmt:
		return g.ghost[&s.Name]
	case *AssignStmt:
		return g.ghost[&s.Name]
	case *FieldAssignStmt:
		return g.ghost[&s.Base]
	case *IndexAssignStmt:
		return g.ghost[&s.Base]
	case *DeferStmt:
		return g.isGhostStmt(s.Stmt)
	case *ExprStmt:
		ce, ok := s.Expr.(*CallExpr)
		return ok && g.isGhostFn(ce.Callee)
	}
	return false
}

// leftOut writes a note in place of a clause that names ghost code, so its loss can be seen.
func (g *gnogen) leftOut(buf *bytes.Buffer, ind, kind string, e Expr, sp Span) bool {
	if !g.usesGhost(e) {
		return false
	}
	fmt.Fprintf(buf, "%s// left out, it uses ghost code: %s, line %d\n", ind, strings.TrimPrefix(kind, "proof_"), sp.Line)
	return true
}
