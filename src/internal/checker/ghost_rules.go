package checker

import "fmt"

// Ghost code is left out of the running program, so what it does must not reach real code.

func (c *Checker) ghostErr(sp Span, msg, fix string) *Diagnostic {
	d := diagAt(c.file, sp, "E306_GHOST_INTERFERENCE", msg)
	d.SuggestedEdit = fix
	return d
}

// checkGhostStays refuses a `return`, `break` or `continue` that would leave a `ghost` block.
func (c *Checker) checkGhostStays(stmts []Stmt, inLoop bool) *Diagnostic {
	for _, st := range stmts {
		word, sp := "", Span{}
		var inner [][]Stmt
		loop := inLoop
		switch s := st.(type) {
		case *ReturnStmt:
			word, sp = "return", s.Span
		case *BreakStmt:
			if !inLoop {
				word, sp = "break", s.Span
			}
		case *ContinueStmt:
			if !inLoop {
				word, sp = "continue", s.Span
			}
		case *IfStmt:
			inner = [][]Stmt{s.Then, s.Else}
		case *WhileStmt:
			inner, loop = [][]Stmt{s.Body}, true
		case *MatchStmt:
			for _, arm := range s.Arms {
				inner = append(inner, arm.Body)
			}
		case *SwitchStmt:
			for _, sc := range s.Cases {
				inner = append(inner, sc.Body)
			}
		case *RegionStmt:
			inner = [][]Stmt{s.Body}
		case *WithStmt:
			inner = [][]Stmt{s.Body}
		case *GhostBlockStmt:
			inner = [][]Stmt{s.Body}
		}
		if word != "" {
			return c.ghostErr(sp, fmt.Sprintf("`%s` cannot leave a `ghost` block: the block does not run", word),
				fmt.Sprintf("move the `%s` out of the `ghost` block", word))
		}
		for _, b := range inner {
			if err := c.checkGhostStays(b, loop); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkGhostRefWrite refuses a change through a Ref by ghost code: real code can hold the same object.
func (c *Checker) checkGhostRefWrite(name string, ghost bool, ty TypeRef, sp Span) *Diagnostic {
	if !ghost && !c.inGhost {
		return nil
	}
	if ns, what := c.typeIsNonSend(ty, nil); !ns || what == "Rand" {
		return nil
	}
	return c.ghostErr(sp, fmt.Sprintf("ghost code cannot change %q through its reference: real code may use the same object", name),
		"copy the values into a `ghost var` and change the copy")
}

// ghostParam is the first `ghost` parameter of fn, or nil. An interface method and a function
// value have none, so a caller through them would pass a value that fn does not take.
func ghostParam(fn *FnDecl) *Param {
	for i := range fn.Params {
		if fn.Params[i].Ghost {
			return &fn.Params[i]
		}
	}
	return nil
}

// checkGhostCallee refuses fn behind an interface or a function value (as says which) when the
// running program has no such function, or one with fewer parameters.
func (c *Checker) checkGhostCallee(fn *FnDecl, sp Span, as string) *Diagnostic {
	if p := ghostParam(fn); p != nil {
		return c.ghostErr(sp, fmt.Sprintf("%q has a `ghost` parameter %q, so it cannot be used as %s: the caller would pass a value it does not take", fn.Name, p.Name, as),
			fmt.Sprintf("remove `ghost` from parameter %q", p.Name))
	}
	if fn.Ghost && !c.inGhost && !c.inSpecExpr {
		return c.ghostErr(sp, fmt.Sprintf("%q is ghost code, so it cannot be used as %s: the running program does not have it", fn.Name, as),
			"make it a normal `func`")
	}
	return nil
}

// checkStoreIn is checkStore for a place that may be ghost: a ghost place may hold ghost functions.
func (c *Checker) checkStoreIn(ghost bool, e Expr, got, want TypeRef, sp Span, where string) *Diagnostic {
	prev := c.inGhost
	c.inGhost = prev || ghost
	defer func() { c.inGhost = prev }()
	return c.checkStore(e, got, want, sp, where)
}
