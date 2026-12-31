package viperemit

// astWalk visits every statement and expression below stmts, parents first. Closure bodies are
// entered only when intoClosures is set; nil callbacks are skipped.
type astWalk struct {
	stmt         func(Stmt)
	expr         func(Expr)
	intoClosures bool
}

func (w astWalk) exprs(es ...Expr) {
	for _, e := range es {
		w.oneExpr(e)
	}
}

func (w astWalk) oneExpr(e Expr) {
	if e == nil {
		return
	}
	if w.expr != nil {
		w.expr(e)
	}
	switch ex := e.(type) {
	case *IntLitExpr, *IdentExpr, *FloatLitExpr, *StrLitExpr, *BoolLitExpr, *NilLitExpr:
		// leaf expressions
	case *BinaryExpr:
		w.exprs(ex.Left, ex.Right)
	case *UnaryExpr:
		w.exprs(ex.X)
	case *TryExpr:
		w.exprs(ex.X)
	case *CoalesceExpr:
		w.exprs(ex.Left, ex.Right)
	case *FieldExpr:
		w.exprs(ex.X)
	case *IndexExpr:
		w.exprs(ex.BaseExpr, ex.Index)
		w.exprs(ex.Rest...)
	case *SliceExpr:
		w.exprs(ex.Lo, ex.Hi)
	case *StructLitExpr:
		for _, f := range ex.Fields {
			w.exprs(f.Value)
		}
	case *CallExpr:
		for _, a := range ex.Args {
			w.exprs(a.Expr)
		}
	case *QuantExpr:
		w.exprs(ex.Collection, ex.Where, ex.Body)
	case *FnLitExpr:
		if w.intoClosures {
			w.stmts(ex.Body)
		}
	}
}

func (w astWalk) stmts(stmts []Stmt) {
	for _, st := range stmts {
		if st == nil {
			continue
		}
		if w.stmt != nil {
			w.stmt(st)
		}
		switch s := st.(type) {
		case *BreakStmt, *ContinueStmt:
			// leaf statements
		case *VarDeclStmt:
			w.exprs(s.Init)
		case *ConstDeclStmt:
			for _, d := range s.Decls {
				w.exprs(d.Init)
			}
		case *MultiVarDeclStmt:
			w.exprs(s.Init)
		case *MultiAssignStmt:
			w.exprs(s.Init)
		case *AssignStmt:
			w.exprs(s.Value)
		case *FieldAssignStmt:
			w.exprs(s.Value)
		case *IndexAssignStmt:
			w.exprs(s.Index)
			w.exprs(s.Rest...)
			w.exprs(s.Value)
		case *ReturnStmt:
			if len(s.Values) > 0 {
				w.exprs(s.Values...)
			} else {
				w.exprs(s.Value)
			}
		case *ExprStmt:
			w.exprs(s.Expr)
		case *IfStmt:
			w.exprs(s.Cond)
			w.stmts(s.Then)
			w.stmts(s.Else)
		case *WhileStmt:
			w.exprs(s.Cond)
			w.stmts(s.Body)
		case *MatchStmt:
			w.exprs(s.Expr)
			for _, a := range s.Arms {
				w.stmts(a.Body)
			}
		case *SwitchStmt:
			w.exprs(s.Expr)
			for _, c := range s.Cases {
				w.exprs(c.Values...)
				w.stmts(c.Body)
			}
		case *RegionStmt:
			w.stmts(s.Body)
		case *GhostBlockStmt:
			w.stmts(s.Body)
		case *WithStmt:
			w.exprs(s.Target)
			w.stmts(s.Body)
		case *DeferStmt:
			w.stmts([]Stmt{s.Stmt})
		}
	}
}
