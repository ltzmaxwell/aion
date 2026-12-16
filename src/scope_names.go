package main

import (
	"fmt"
	"regexp"
	"strings"
)

// uniqueLocalNames gives every local that hides an outer local its own name
// (`x` -> `x__s2`), so later passes may key facts by name. A local that is
// called while it hides a package function is renamed too, so the local wins.
// It runs per package, before imports are qualified and generics expanded.
func uniqueLocalNames(f *File) {
	own := map[string]bool{}
	for _, fn := range f.Funcs {
		if fn.Recv == nil {
			own[fn.Name] = true
		}
	}
	imports := map[string]bool{}
	for _, imp := range f.Imports {
		imports[imp.Name] = true
	}
	for _, fn := range f.Funcs {
		r := &nameResolver{own: own, imports: imports, count: map[string]int{}}
		r.push()
		if fn.Recv != nil {
			r.declare(&fn.Recv.Name)
		}
		for i := range fn.Params {
			r.declare(&fn.Params[i].Name)
		}
		r.contracts(fn.Contracts)
		r.stmts(fn.Body)
		r.pop()
		r.apply()
	}
}

const shadowMark = "__s"

var shadowSuffix = regexp.MustCompile(`([A-Za-z0-9_])` + shadowMark + `[0-9]+\b`)

// sourceNames restores the names the user wrote in a message.
func sourceNames(s string) string {
	if !strings.Contains(s, shadowMark) {
		return s
	}
	return shadowSuffix.ReplaceAllString(s, "$1")
}

type localName struct {
	name   string
	hides  bool
	called bool
	refs   []*string
}

type nameResolver struct {
	own     map[string]bool
	imports map[string]bool
	scopes  []map[string]*localName
	all     []*localName
	count   map[string]int
	visit   func(string) // when set, called for each name not bound here
}

func (r *nameResolver) push() { r.scopes = append(r.scopes, map[string]*localName{}) }
func (r *nameResolver) pop()  { r.scopes = r.scopes[:len(r.scopes)-1] }

func (r *nameResolver) find(nm string) *localName {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		if b := r.scopes[i][nm]; b != nil {
			return b
		}
	}
	return nil
}

// declare binds *p in the innermost scope. A repeat in the same scope keeps
// the name, so the checker still reports the duplicate.
func (r *nameResolver) declare(p *string) {
	nm := *p
	if nm == "" || nm == "_" {
		return
	}
	top := r.scopes[len(r.scopes)-1]
	if b := top[nm]; b != nil {
		b.refs = append(b.refs, p)
		return
	}
	b := &localName{name: nm, hides: r.find(nm) != nil, refs: []*string{p}}
	top[nm] = b
	r.all = append(r.all, b)
}

// use records *p, which is either `name` or `name.member`.
func (r *nameResolver) use(p *string) {
	head := *p
	if i := strings.IndexByte(head, '.'); i >= 0 {
		head = head[:i]
	}
	if b := r.find(head); b != nil {
		b.refs = append(b.refs, p)
	} else if r.visit != nil {
		r.visit(head)
	}
}

func (r *nameResolver) apply() {
	for _, b := range r.all {
		if !b.hides && !(b.called && r.own[b.name]) {
			continue
		}
		if r.imports[b.name] {
			continue // `io.f()` may mean the package
		}
		fresh := r.fresh(b.name)
		for _, p := range b.refs {
			*p = fresh + strings.TrimPrefix(*p, b.name)
		}
	}
}

// fresh returns an unused internal name for nm.
func (r *nameResolver) fresh(nm string) string {
	for {
		r.count[nm]++
		s := fmt.Sprintf("%s%s%d", nm, shadowMark, r.count[nm]+1)
		if !r.own[s] && !r.declared(s) {
			return s
		}
	}
}

func (r *nameResolver) declared(nm string) bool {
	for _, b := range r.all {
		if b.name == nm {
			return true
		}
	}
	return false
}

func (r *nameResolver) contracts(cs []Contract) {
	for _, c := range cs {
		r.expr(c.Expr)
	}
}

func (r *nameResolver) typeRef(t *TypeRef) {
	if t == nil {
		return
	}
	if t.ResourceInv != nil {
		r.push()
		r.declare(&t.ResourceInv.Binder)
		r.expr(t.ResourceInv.Expr)
		r.pop()
	}
	if len(t.FnContracts) > 0 {
		r.push()
		for i := range t.FnParamNames {
			r.declare(&t.FnParamNames[i])
		}
		r.contracts(t.FnContracts)
		r.pop()
	}
	for _, in := range t.Inner {
		r.typeRef(in)
	}
}

func (r *nameResolver) block(body []Stmt) {
	r.push()
	r.stmts(body)
	r.pop()
}

func (r *nameResolver) stmts(body []Stmt) {
	for _, s := range body {
		r.stmt(s)
	}
}

func (r *nameResolver) stmt(st Stmt) {
	switch s := st.(type) {
	case *VarDeclStmt:
		r.typeRef(s.Type)
		r.expr(s.Init)
		r.declare(&s.Name)
	case *ConstDeclStmt:
		for _, d := range s.Decls {
			r.expr(d.Init)
			r.declare(&d.Name)
		}
	case *MultiVarDeclStmt:
		r.expr(s.Init)
		for i := range s.Names {
			r.declare(&s.Names[i])
		}
	case *AssignStmt:
		r.use(&s.Name)
		r.expr(s.Value)
	case *MultiAssignStmt:
		for i := range s.Names {
			r.use(&s.Names[i])
		}
		r.expr(s.Init)
	case *IndexAssignStmt:
		r.use(&s.Base)
		r.expr(s.Index)
		r.exprs(s.Rest)
		r.expr(s.Value)
	case *FieldAssignStmt:
		r.use(&s.Base)
		r.expr(s.Value)
	case *ReturnStmt:
		r.expr(s.Value)
		r.exprs(s.Values)
	case *ExprStmt:
		r.expr(s.Expr)
	case *IfStmt:
		r.expr(s.Cond)
		r.block(s.Then)
		r.block(s.Else)
	case *WhileStmt:
		r.expr(s.Cond)
		r.contracts(s.Invariants)
		r.contracts(s.Decreases)
		r.block(s.Body)
	case *RegionStmt:
		r.block(s.Body)
	case *GhostBlockStmt:
		r.block(s.Body)
	case *WithStmt:
		r.expr(s.Target)
		r.push()
		r.declare(&s.Name)
		r.stmts(s.Body)
		r.pop()
	case *MatchStmt:
		r.expr(s.Expr)
		for i := range s.Arms {
			r.push()
			r.declare(&s.Arms[i].Binding)
			r.stmts(s.Arms[i].Body)
			r.pop()
		}
	case *SwitchStmt:
		r.expr(s.Expr)
		for i := range s.Cases {
			r.exprs(s.Cases[i].Values)
			r.block(s.Cases[i].Body)
		}
	case *DeferStmt:
		r.stmt(s.Stmt)
	}
}

func (r *nameResolver) exprs(es []Expr) {
	for _, e := range es {
		r.expr(e)
	}
}

func (r *nameResolver) expr(e Expr) {
	switch x := e.(type) {
	case *IdentExpr:
		r.use(&x.Name)
	case *BinaryExpr:
		r.expr(x.Left)
		r.expr(x.Right)
	case *UnaryExpr:
		r.expr(x.X)
	case *FieldExpr:
		r.expr(x.X)
	case *IndexExpr:
		r.use(&x.Base)
		r.expr(x.BaseExpr)
		r.expr(x.Index)
		r.exprs(x.Rest)
	case *SliceExpr:
		r.use(&x.Base)
		r.expr(x.Lo)
		r.expr(x.Hi)
	case *StructLitExpr:
		for i := range x.Fields {
			r.expr(x.Fields[i].Value)
		}
	case *CallExpr:
		if b := r.find(x.Callee); b != nil {
			b.called = true
		}
		r.use(&x.Callee)
		r.typeRef(x.MakeType)
		for i := range x.Args {
			r.expr(x.Args[i].Expr)
		}
	case *FnLitExpr:
		r.push()
		for i := range x.Params {
			r.typeRef(&x.Params[i].Type)
			r.declare(&x.Params[i].Name)
		}
		r.contracts(x.Contracts)
		r.stmts(x.Body)
		r.pop()
	case *QuantExpr:
		r.expr(x.Collection)
		r.push()
		r.declare(&x.KeyVar)
		r.declare(&x.ValVar)
		r.expr(x.Where)
		r.expr(x.Body)
		r.pop()
	}
}
