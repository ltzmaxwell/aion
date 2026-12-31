package ir

import (
	"fmt"
	"strings"
)

// Struct rules (`type S struct {..} invariant (s) ..`): where a whole value is checked.
// SPEC.md §7.1 lists the points. Every back end takes them from here, so they cannot differ.

// VarRule says when a variable may hold a value that breaks its rule.
type VarRule struct {
	Written bool // fields change one by one: the variable's own rule is checked at its next whole use
	Missing bool // may be the zero value of a map miss or empty receive: nested rules are checked too
}

// FnRules is the plan for one function, closures included.
type FnRules struct {
	Vars  map[string]VarRule
	After map[Stmt][]string  // last write of a run -> variables whose Ref target is checked there
	Lazy  map[*CallExpr]bool // calls whose result is checked at the next whole use of its variable
}

type RulePlan struct {
	Funcs  map[string]*FnDecl
	Ifaces map[string]bool
	Fns    map[*FnDecl]*FnRules
	Lits   map[*FnLitExpr]*FnRules // closures share the plan of the function they are in
	All    []*FnDecl
	Parts  map[*StructDecl]*RuleParts
	InRule map[string]bool // functions a rule calls: they may see a value before its rule holds
}

// RuleParts splits a struct's rules at `&&` into what can run and what only --viper can check.
type RuleParts struct {
	Run  []RulePart
	Spec []RulePart
}

type RulePart struct {
	Binder string
	Expr   Expr
	Span   Span
}

func rulesOf(f *File) *RulePlan {
	if f.Rules != nil {
		return f.Rules
	}
	rp := &RulePlan{Funcs: map[string]*FnDecl{}, Ifaces: map[string]bool{}, Fns: map[*FnDecl]*FnRules{}, Lits: map[*FnLitExpr]*FnRules{}, All: f.Funcs,
		Parts: map[*StructDecl]*RuleParts{}, InRule: map[string]bool{}}
	for _, fn := range f.Funcs {
		rp.Funcs[fn.Name] = fn
	}
	for _, id := range f.Interfaces {
		rp.Ifaces[id.Name] = true
	}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) == 0 {
			for _, pt := range rp.partsOf(sd).Run {
				rp.markCalls(&ExprStmt{Expr: pt.Expr})
			}
		}
	}
	f.Rules = rp
	return rp
}

func (rp *RulePlan) markCalls(st Stmt) {
	visitStmts([]Stmt{st}, func(e Expr) {
		name := exprBaseName(e)
		if ce, ok := e.(*CallExpr); ok {
			name = ce.Callee
		}
		if fn := rp.Funcs[name]; fn != nil && !rp.InRule[name] {
			rp.InRule[name] = true
			for _, s := range fn.Body {
				rp.markCalls(s)
			}
		}
	}, nil)
}

func (rp *RulePlan) partsOf(sd *StructDecl) *RuleParts {
	if pt := rp.Parts[sd]; pt != nil {
		return pt
	}
	out := &RuleParts{}
	for _, inv := range sd.Invariants {
		var split func(e Expr)
		split = func(e Expr) {
			if b, ok := e.(*BinaryExpr); ok && b.Op == "&&" {
				split(b.Left)
				split(b.Right)
				return
			}
			pt := RulePart{inv.Binder, e, inv.Span}
			if isSpecOnlyExpr(e) || exprHasGhostRef(e, rp.Funcs, nil) {
				out.Spec = append(out.Spec, pt)
			} else {
				out.Run = append(out.Run, pt)
			}
		}
		split(inv.Expr)
	}
	rp.Parts[sd] = out
	return out
}

// uncheckedRuleParts warns about the parts of a struct's rules that only --viper can check.
func uncheckedRuleParts(f *File) []string {
	var out []string
	seen := map[string]bool{}
	rp := rulesOf(f)
	for _, sd := range f.Structs {
		if sd.Imported || len(sd.TypeParams) > 0 {
			continue
		}
		file := sd.File
		if file == "" {
			file = f.Path
		}
		for _, pt := range rp.partsOf(sd).Spec {
			sp := pt.Expr.ExprSpan()
			if sp.Line == 0 {
				sp = pt.Span
			}
			w := fmt.Sprintf("%s:%d:%d: warning: this part of the struct invariant of %s cannot run and is not checked here; use --viper", file, sp.Line, sp.Col, sd.Name)
			if !seen[w] {
				seen[w] = true
				out = append(out, w)
			}
		}
	}
	return out
}

func (rp *RulePlan) of(fn *FnDecl) *FnRules {
	if fr := rp.Fns[fn]; fr != nil {
		return fr
	}
	fr := &FnRules{Vars: map[string]VarRule{}, After: map[Stmt][]string{}, Lazy: map[*CallExpr]bool{}}
	s := &ruleScan{rp: rp, fr: fr, locals: runtimeDecls(fn.Body)}
	for _, p := range fn.Params {
		s.locals[p.Name] = true
	}
	s.block(fn.Body)
	rp.Fns[fn] = fr
	return fr
}

func (rp *RulePlan) ofLit(fl *FnLitExpr) *FnRules {
	if rp.Lits[fl] == nil {
		for _, fn := range rp.All {
			rp.of(fn)
		}
	}
	return rp.Lits[fl]
}

type ruleScan struct {
	rp     *RulePlan
	fr     *FnRules
	locals map[string]bool
}

func (s *ruleScan) written(name string) {
	v := s.fr.Vars[name]
	v.Written = true
	s.fr.Vars[name] = v
}

// lend notes a place changed through `mut`: writing part of a variable makes it suspect.
func (s *ruleScan) lend(e Expr) {
	if _, whole := e.(*IdentExpr); whole {
		return
	}
	if root := rootIdent(e); root != nil {
		s.written(root.Name)
	}
}

func (s *ruleScan) builtin(name string) bool { return s.rp.Funcs[name] == nil && !s.locals[name] }

// mayBeMissing reports a call that gives the zero value when there is nothing to give.
func (s *ruleScan) mayBeMissing(e Expr) *CallExpr {
	if ce, ok := e.(*CallExpr); ok && s.builtin(ce.Callee) {
		switch ce.Callee {
		case "map_get", "chan_recv", "chan_try_recv", "chan_recv_timeout":
			return ce
		}
	}
	return nil
}

func (s *ruleScan) lazyResult(names []string, e Expr) {
	ce := s.mayBeMissing(e)
	if ce == nil {
		return
	}
	s.fr.Lazy[ce] = true
	for _, n := range names {
		v := s.fr.Vars[n]
		v.Missing = true
		s.fr.Vars[n] = v
	}
}

func (s *ruleScan) exprs(es ...Expr) (calls bool) {
	for _, e := range es {
		visitExpr(e, func(x Expr) {
			switch ex := x.(type) {
			case *CallExpr:
				pure := s.builtin(ex.Callee) && builtinEffect(ex.Callee) == builtinPure
				calls = calls || !pure
				if parts := strings.Split(ex.Callee, "."); len(parts) > 2 && s.builtin(ex.Callee) {
					s.written(parts[0]) // a method of a field, not yet resolved, may change that field
				}
				for i, a := range ex.Args {
					if a.Mode == ModeMut || i == 0 && s.builtin(ex.Callee) && builtinEffect(ex.Callee) == builtinMutates {
						s.lend(a.Expr)
					}
				}
			case *FnLitExpr:
				s.rp.Lits[ex] = s.fr
				for _, p := range ex.Params {
					s.locals[p.Name] = true
				}
				for n := range runtimeDecls(ex.Body) {
					s.locals[n] = true
				}
				s.block(ex.Body)
			}
		}, nil)
	}
	return calls
}

// block finds the runs of field writes; a run ends where other code could look at the object.
func (s *ruleScan) block(stmts []Stmt) {
	var names []string
	var last Stmt
	end := func() {
		if len(names) > 0 {
			s.fr.After[last] = names
		}
		names, last = nil, nil
	}
	rebind := func(n string) {
		for _, have := range names {
			if have == n {
				end()
				return
			}
		}
	}
	for _, st := range stmts {
		switch x := st.(type) {
		case *GhostBlockStmt, *ConstDeclStmt:
		case *FieldAssignStmt:
			if s.exprs(x.Value) {
				end()
			}
			s.written(x.Base)
			known := false
			for _, n := range names {
				known = known || n == x.Base
			}
			if !known {
				names = append(names, x.Base)
			}
			last = x
		case *VarDeclStmt:
			if x.Ghost {
				continue
			}
			if x.Type == nil || !s.rp.Ifaces[x.Type.Name] {
				s.lazyResult([]string{x.Name}, x.Init)
			}
			if s.exprs(x.Init) {
				end()
			}
		case *AssignStmt:
			if s.exprs(x.Value) {
				end()
			}
			rebind(x.Name)
		case *IndexAssignStmt:
			if s.exprs(append([]Expr{x.Index, x.Value}, x.Rest...)...) {
				end()
			}
		case *MultiVarDeclStmt:
			end()
			s.lazyResult(x.Names, x.Init)
			s.exprs(x.Init)
		case *MultiAssignStmt:
			end()
			s.lazyResult(x.Names, x.Init)
			s.exprs(x.Init)
		default:
			end()
			s.other(st)
		}
	}
	end()
}

func (s *ruleScan) other(st Stmt) {
	switch x := st.(type) {
	case *ReturnStmt:
		s.exprs(append([]Expr{x.Value}, x.Values...)...)
	case *ExprStmt:
		s.exprs(x.Expr)
	case *IfStmt:
		s.exprs(x.Cond)
		s.block(x.Then)
		s.block(x.Else)
	case *WhileStmt:
		s.exprs(x.Cond)
		s.block(x.Body)
	case *MatchStmt:
		s.exprs(x.Expr)
		for _, arm := range x.Arms {
			s.block(arm.Body)
		}
	case *SwitchStmt:
		s.exprs(x.Expr)
		for _, c := range x.Cases {
			s.exprs(c.Values...)
			s.block(c.Body)
		}
	case *RegionStmt:
		s.block(x.Body)
	case *DeferStmt:
		s.block([]Stmt{x.Stmt})
	case *WithStmt:
		s.exprs(x.Target)
		if x.IsMut {
			s.lend(x.Target)
		}
		s.block(x.Body)
	}
}

// varOf is the plan for the variable e names; path also allows fields of it.
func (fr *FnRules) varOf(e Expr, path bool) VarRule {
	if fr == nil {
		return VarRule{}
	}
	switch x := e.(type) {
	case *IdentExpr:
		return fr.Vars[x.Name]
	case *FieldExpr:
		if path {
			return VarRule{Missing: fr.varOf(x.X, true).Missing}
		}
	}
	return VarRule{}
}

// ruleForm describes a rule's arithmetic: exact says it means the same in mathematics and at run
// time, and bits bounds its largest value (-1 when evaluating it can stop the program itself).
func ruleForm(e Expr, sd *StructDecl, user map[string]*FnDecl) (bits int, exact bool) {
	two := func(a, b Expr) (int, int, bool) {
		l, ok1 := ruleForm(a, sd, user)
		r, ok2 := ruleForm(b, sd, user)
		return l, r, ok1 && ok2
	}
	switch x := e.(type) {
	case *BinaryExpr:
		l, r, ok := two(x.Left, x.Right)
		switch x.Op {
		case "+", "-":
			bits = max(l, r) + 1
		case "*":
			bits = l + r
		case "/", "%":
			bits = l
			if lit, isLit := x.Right.(*IntLitExpr); !isLit || lit.Val == 0 {
				bits = -1
			}
		case "&&", "||", "==>", "==", "!=", "<", "<=", ">", ">=":
			bits = max(l, r)
		default:
			return -1, false
		}
		if l < 0 || r < 0 || bits > 126 {
			bits = -1
		}
		return bits, ok
	case *UnaryExpr:
		return ruleForm(x.X, sd, user)
	case *FieldExpr:
		if _, ok := x.X.(*IdentExpr); ok {
			for _, f := range sd.Fields {
				if f.Name == x.Field && f.Type.Name != "u64" {
					return 63, true
				}
			}
			return 64, true
		}
		bits, exact = ruleForm(x.X, sd, user)
		return max(bits, 64), exact && bits >= 0
	case *IntLitExpr:
		return 64, true
	case *IdentExpr, *BoolLitExpr, *StrLitExpr, *FloatLitExpr, *NilLitExpr:
		return 1, true
	case *CallExpr:
		if user[x.Callee] == nil && x.Callee == "len" && len(x.Args) == 1 {
			bits, exact = ruleForm(x.Args[0].Expr, sd, user)
			if bits >= 0 {
				bits = 63
			}
			return bits, exact
		}
	}
	return -1, false
}

// enclosing lists the parts of a `mut` place that contain the part being written, outermost first.
// A plain variable at the root is left out: its next whole use is checked instead.
func enclosing(e Expr, isRef func(Expr) bool) []Expr {
	switch x := e.(type) {
	case *FieldExpr:
		out := enclosing(x.X, isRef)
		if _, root := x.X.(*IdentExpr); !root || isRef(x.X) {
			out = append(out, x.X)
		}
		return out
	case *IndexExpr:
		return enclosing(x.BaseExpr, isRef)
	}
	return nil
}

func structRuleMsg(sd *StructDecl, fn string, line int) string {
	return sourceNames(fmt.Sprintf(checkKindMsg(CheckStructRule), strings.ReplaceAll(sd.Name, "\"", ""), fn, line))
}
