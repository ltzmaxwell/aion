package main

import "fmt"

type retSignal struct {
	val int64
}

type Evaluator struct {
	funcs map[string]*FnDecl
}

func evalFile(f *File) (int64, error) {
	ev := &Evaluator{funcs: make(map[string]*FnDecl)}
	for _, fn := range f.Funcs {
		ev.funcs[fn.Name] = fn
	}
	mainFn, ok := ev.funcs["main"]
	if !ok {
		return 0, fmt.Errorf("missing main() function")
	}
	return ev.callFn(mainFn, nil)
}

func (ev *Evaluator) callFn(fn *FnDecl, args []int64) (int64, error) {
	env := make(map[string]int64)
	preEnv := make(map[string]int64)
	for i, p := range fn.Params {
		if i < len(args) {
			env[p.Name] = args[i]
			preEnv[p.Name] = args[i]
		}
	}
	// Check runtime preconditions
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" && !isSpecOnlyExpr(ct.Expr) {
			v, err := ev.evalExpr(ct.Expr, preEnv)
			if err != nil {
				return 0, err
			}
			if v == 0 {
				return 0, fmt.Errorf("precondition failed in %s at line %d", fn.Name, ct.Span.Line)
			}
		}
	}

	var res int64
	if sig, err := ev.evalBlock(fn.Body, env); err != nil {
		return 0, err
	} else if sig != nil {
		res = sig.val
	}

	// Check runtime postconditions (`result` bound to return value; params reflect entry values)
	preEnv["result"] = res
	for _, ct := range fn.Contracts {
		if ct.Kind == "ensures" && !isSpecOnlyExpr(ct.Expr) {
			v, err := ev.evalExpr(ct.Expr, preEnv)
			if err != nil {
				return 0, err
			}
			if v == 0 {
				return 0, fmt.Errorf("postcondition failed in %s at line %d", fn.Name, ct.Span.Line)
			}
		}
	}
	return res, nil
}

func (ev *Evaluator) evalBlock(stmts []Stmt, env map[string]int64) (*retSignal, error) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			v, err := ev.evalExpr(s.Init, env)
			if err != nil {
				return nil, err
			}
			env[s.Name] = v
		case *AssignStmt:
			v, err := ev.evalExpr(s.Value, env)
			if err != nil {
				return nil, err
			}
			env[s.Name] = v
		case *ReturnStmt:
			v, err := ev.evalExpr(s.Value, env)
			if err != nil {
				return nil, err
			}
			return &retSignal{val: v}, nil
		case *IfStmt:
			c, err := ev.evalExpr(s.Cond, env)
			if err != nil {
				return nil, err
			}
			if c != 0 {
				if sig, err := ev.evalBlock(s.Then, env); err != nil || sig != nil {
					return sig, err
				}
			} else if len(s.Else) > 0 {
				if sig, err := ev.evalBlock(s.Else, env); err != nil || sig != nil {
					return sig, err
				}
			}
		case *WhileStmt:
			for {
				c, err := ev.evalExpr(s.Cond, env)
				if err != nil {
					return nil, err
				}
				if c == 0 {
					break
				}
				if sig, err := ev.evalBlock(s.Body, env); err != nil || sig != nil {
					return sig, err
				}
			}
		case *RegionStmt:
			if sig, err := ev.evalBlock(s.Body, env); err != nil || sig != nil {
				return sig, err
			}
		case *ExprStmt:
			if _, err := ev.evalExpr(s.Expr, env); err != nil {
				return nil, err
			}
		}
	}
	return nil, nil
}

func (ev *Evaluator) evalExpr(e Expr, env map[string]int64) (int64, error) {
	switch ex := e.(type) {
	case *IntLitExpr:
		return ex.Val, nil
	case *IdentExpr:
		return env[ex.Name], nil
	case *BinaryExpr:
		l, err := ev.evalExpr(ex.Left, env)
		if err != nil {
			return 0, err
		}
		r, err := ev.evalExpr(ex.Right, env)
		if err != nil {
			return 0, err
		}
		switch ex.Op {
		case "+":
			return l + r, nil
		case "-":
			return l - r, nil
		case "*":
			return l * r, nil
		case "/":
			return l / r, nil
		case "%":
			return l % r, nil
		case "==":
			return boolInt(l == r), nil
		case "!=":
			return boolInt(l != r), nil
		case "<":
			return boolInt(l < r), nil
		case "<=":
			return boolInt(l <= r), nil
		case ">":
			return boolInt(l > r), nil
		case ">=":
			return boolInt(l >= r), nil
		case "&&":
			return boolInt(l != 0 && r != 0), nil
		case "||":
			return boolInt(l != 0 || r != 0), nil
		case "==>":
			return boolInt(l == 0 || r != 0), nil
		}
	case *CallExpr:
		fn, ok := ev.funcs[ex.Callee]
		if !ok {
			return 0, fmt.Errorf("unknown function %q", ex.Callee)
		}
		vals := make([]int64, len(ex.Args))
		for i, a := range ex.Args {
			v, err := ev.evalExpr(a.Expr, env)
			if err != nil {
				return 0, err
			}
			vals[i] = v
		}
		return ev.callFn(fn, vals)
	}
	return 0, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
