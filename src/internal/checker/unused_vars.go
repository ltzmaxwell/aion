package checker

import "fmt"

// unusedVars finds the variables of f that nothing reads. As in Go, `x = 1` is not a use of x,
// `x.n = 1` and `x[0] = 1` are, and a parameter may stay unused.
// It reads what the user wrote, so generic functions count and code made later does not;
// checkAndLowerEx reports it after every other mistake.
func unusedVars(f *File) (out []*Diagnostic) {
	for _, fn := range f.Funcs {
		if fn.Imported || fn.Derived {
			continue
		}
		declared, stores := map[*string]Span{}, map[*string]bool{}
		counters := map[string]*string{} // hidden counter of a range loop -> its index variable
		visitStmts(fn.Body, func(Expr) {}, func(st Stmt) {
			switch s := st.(type) {
			case *VarDeclStmt:
				declared[&s.Name] = s.NameSpan
			case *MultiVarDeclStmt:
				for i := range s.Names {
					declared[&s.Names[i]] = s.NameSpans[i]
				}
			case *WithStmt:
				if !s.IsMut { // an assignment to it changes what it stands for
					declared[&s.Name] = s.NameSpan
				}
			case *MatchStmt:
				for i := range s.Arms {
					declared[&s.Arms[i].Binding] = s.Arms[i].BindingSpan
				}
			case *AssignStmt:
				stores[&s.Name] = true
			case *MultiAssignStmt:
				for i := range s.Names {
					stores[&s.Names[i]] = true
				}
			case *WhileStmt:
				cond, _ := s.Cond.(*BinaryExpr)
				if cond == nil {
					break
				}
				c, _ := cond.Left.(*IdentExpr)
				for _, inner := range s.Body[:min(2, len(s.Body))] {
					d, _ := inner.(*VarDeclStmt)
					if c == nil || d == nil {
						continue
					}
					if from, ok := d.Init.(*IdentExpr); ok && from.Name == c.Name && sourceNames(c.Name) != c.Name {
						counters[c.Name] = &d.Name
					}
				}
			}
		})
		// A loop's rules name the index by its counter.
		inRules := map[*string]bool{}
		visitStmts(fn.Body, func(Expr) {}, func(st Stmt) {
			if s, ok := st.(*WhileStmt); ok {
				for _, k := range append(append([]Contract(nil), s.Invariants...), s.Decreases...) {
					visitExpr(k.Expr, func(e Expr) {
						if id, ok := e.(*IdentExpr); ok && counters[id.Name] != nil {
							inRules[counters[id.Name]] = true
						}
					}, nil)
				}
			}
		})
		r := &nameResolver{scopes: []map[string]*localName{{}}}
		r.fn(fn)
		for _, local := range r.all {
			at, ok := declared[local.refs[0]]
			used := !ok || inRules[local.refs[0]]
			for _, ref := range local.refs[1:] {
				used = used || !stores[ref]
			}
			if used {
				continue
			}
			d := diagAt(fileOr(fn.File, f), at, "E200_TYPE_ERROR", fmt.Sprintf("declared and not used: %s", sourceNames(local.name)))
			d.SuggestedEdit = "delete it, or name it `_`"
			if len(local.refs) > 1 {
				d.SuggestedEdit = "delete it: it gets new values, but nothing reads them"
			}
			out = append(out, d)
		}
	}
	return out
}
