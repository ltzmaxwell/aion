package main

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"
)

// uniqueLocalNames gives every local that hides an outer local its own name
// (`x` -> `x__s2`), so later passes may key facts by name. A local that is called
// while it hides a package function or a built-in is renamed too, so the local wins.
// It runs per package, before imports are qualified and generics expanded.
func uniqueLocalNames(f *File) {
	own := map[string]bool{}
	for _, fn := range f.Funcs {
		if fn.Recv == nil {
			own[fn.Name] = true
		}
	}
	taken := map[string]bool{}
	for nm := range own {
		taken[nm] = true
	}
	for _, nm := range typeNames(f) {
		taken[nm] = true
	}
	for _, cd := range f.Consts {
		taken[cd.Name] = true
	}
	for _, imp := range f.Imports {
		taken[imp.Name] = true
	}
	renameLocals(f, own, nil, taken, nil)
}

// apartFromOuterNames does the same once the imports are merged: a local `box` with
// `box.n` or `box.f()` must not mean the package or type `box` of any package.
func apartFromOuterNames(f *File) {
	own, outer := map[string]bool{}, map[string]bool{}
	for _, fn := range f.Funcs {
		if i := strings.IndexByte(fn.Name, '.'); i >= 0 {
			outer[fn.Name[:i]] = true
		} else {
			own[fn.Name] = true
		}
	}
	types := map[string]bool{}
	var long []string
	for _, nm := range typeNames(f) {
		types[nm] = true
		if strings.Contains(nm, ".") {
			long = append(long, longTypeName(nm))
		}
		outer[head(nm)], outer[nm[strings.IndexByte(nm, '.')+1:]] = true, true
	}
	for _, cd := range f.Consts {
		outer[head(cd.Name)] = true
	}
	for _, imp := range f.Imports {
		outer[imp.Name] = true
	}
	taken := map[string]bool{}
	for nm := range own {
		taken[nm] = true
	}
	for nm := range outer {
		taken[nm] = true
	}
	renameLocals(f, own, outer, taken, types, long...)
}

// renameLocals renames each local that hides another name, and those called as in always.
func renameLocals(f *File, own, outer, taken, types map[string]bool, always ...string) {
	var done []*nameResolver
	each := func(visit func(*nameResolver)) {
		r := &nameResolver{own: own, outer: outer, taken: taken, types: types, bare: map[string]bool{}, count: map[string]int{}, scopes: []map[string]*localName{{}}}
		for _, nm := range always {
			r.bare[nm] = true
		}
		visit(r)
		for _, b := range r.all {
			taken[b.name] = true
		}
		done = append(done, r)
	}
	for _, fn := range f.Funcs {
		each(func(r *nameResolver) { r.fn(fn) })
	}
	for _, sd := range f.Structs {
		each(func(r *nameResolver) { r.structDecl(sd) })
	}
	for _, ed := range f.Enums {
		each(func(r *nameResolver) { r.enumDecl(ed) })
	}
	for _, id := range f.Interfaces {
		each(func(r *nameResolver) { r.ifaceDecl(id) })
	}
	for _, r := range done {
		r.apply()
	}
}

// typeNames lists the names of f's types and their parameters.
func typeNames(f *File) []string {
	var out []string
	for _, d := range f.Structs {
		out = append(append(out, d.Name), d.TypeParams...)
	}
	for _, d := range f.Enums {
		out = append(append(out, d.Name), d.TypeParams...)
	}
	for _, d := range f.Interfaces {
		out = append(out, d.Name)
	}
	for _, fn := range f.Funcs {
		out = append(out, fn.TypeParams...)
	}
	return out
}

const shadowMark = "__s"

// internalNames maps each name this compiler made to the one the user wrote,
// so a user's own `x__s3` is never shortened in a message.
var internalNames sync.Map

var internalWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*` + shadowMark + `[0-9]+\b`)

var longTypeWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*` + typeMark + `[A-Za-z0-9_]*`)

// sourceNames restores the names the user wrote in a message.
func sourceNames(s string) string {
	if strings.Contains(s, typeMark) {
		s = longTypeWord.ReplaceAllStringFunc(s, sourceTypes)
	}
	if !strings.Contains(s, shadowMark) {
		return s
	}
	return internalWord.ReplaceAllStringFunc(s, func(w string) string {
		if src, ok := internalNames.Load(w); ok {
			return src.(string)
		}
		return w
	})
}

// copyTexts maps each copy of a generic type or function to what the source writes: `Box__i64` to `Box[i64]`,
// and the prefix of a method on a reference, `Ref_T` to `Ref[T]`.
var copyTexts sync.Map

var copyWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*_[A-Za-z0-9_]+`)

// messageText is sourceNames that also restores copies. Certificates keep the names of copies.
func messageText(s string) string {
	if strings.Contains(s, "__") || strings.Contains(s, "Ref_") {
		s = copyWord.ReplaceAllStringFunc(s, func(w string) string {
			if src, ok := copyTexts.Load(w); ok {
				return src.(string)
			}
			if in, isRef := strings.CutPrefix(w, "Ref_"); isRef { // the receiver of a method
				if src, ok := copyTexts.Load(in); ok {
					return "Ref[" + src.(string) + "]"
				}
			}
			return w
		})
	}
	return sourceNames(s)
}

// writtenType is t as the source writes it.
func writtenType(t TypeRef) string {
	if strings.HasPrefix(t.Name, resultsName) && len(t.TypeArgs) > 0 {
		return resultsText(t.TypeArgs)
	}
	in := func(i int) string { return writtenType(*t.Inner[i]) }
	switch {
	case t.Name == "Slice" && len(t.Inner) == 1:
		return "[]" + in(0)
	case t.Name == "Map" && len(t.Inner) == 2:
		return "Map[" + in(0) + ", " + in(1) + "]"
	case t.Name != "Func" && len(t.Inner) == 1:
		return t.Name + "[" + in(0) + "]"
	}
	return messageText(formatTypeRefShort(t))
}

// withSourceNames is a copy of v with sourceNames applied to every text in it.
func withSourceNames[T any](v T) (out T) {
	copySourceNames(reflect.ValueOf(&out).Elem(), reflect.ValueOf(&v).Elem())
	return out
}

func copySourceNames(to, from reflect.Value) {
	to.Set(from)
	switch from.Kind() {
	case reflect.String:
		to.SetString(sourceNames(from.String()))
	case reflect.Pointer:
		if !from.IsNil() {
			to.Set(reflect.New(from.Type().Elem()))
			copySourceNames(to.Elem(), from.Elem())
		}
	case reflect.Slice:
		if !from.IsNil() {
			to.Set(reflect.MakeSlice(from.Type(), from.Len(), from.Len()))
			for i := 0; i < from.Len(); i++ {
				copySourceNames(to.Index(i), from.Index(i))
			}
		}
	case reflect.Map:
		if from.IsNil() || from.Type().Key().Kind() != reflect.String {
			return
		}
		to.Set(reflect.MakeMapWithSize(from.Type(), from.Len()))
		for _, own := range []bool{false, true} { // a name the user wrote wins over an internal one
			for _, k := range from.MapKeys() {
				if nm := sourceNames(k.String()); (nm == k.String()) == own {
					to.SetMapIndex(reflect.ValueOf(nm).Convert(k.Type()), from.MapIndex(k))
				}
			}
		}
	case reflect.Struct:
		for i := 0; i < from.NumField(); i++ {
			if from.Type().Field(i).IsExported() {
				copySourceNames(to.Field(i), from.Field(i))
			}
		}
	}
}

type localName struct {
	name   string
	hides  bool
	called bool
	member bool // used as `name.x`
	refs   []*string
}

type nameResolver struct {
	results bool // `result` in an `ensures` is the returned value, not a package
	own     map[string]bool
	outer   map[string]bool // packages and types
	scopes  []map[string]*localName
	all     []*localName
	blank   []*string       // parameters written `_`
	taken   map[string]bool // names no internal name may reuse
	types   map[string]bool // `pkg.T` of the imported types
	bare    map[string]bool // each T of a `pkg.T.v` seen: no local may keep that name, see settleTypes
	count   map[string]int

	// When set, these see each outer name read, each one assigned, and each call.
	visit  func(*string)
	assign func(string)
	call   func(*CallExpr, func(string) bool)
}

func (r *nameResolver) fn(fn *FnDecl) {
	r.push()
	if fn.Recv != nil {
		r.param(&fn.Recv.Name)
	}
	for i := range fn.Params {
		r.param(&fn.Params[i].Name)
	}
	for i := range fn.Params {
		r.typeRef(&fn.Params[i].Type)
	}
	r.typeRef(&fn.RetType)
	for i := range fn.RetTypes {
		r.typeRef(&fn.RetTypes[i])
	}
	r.contracts(fn.Contracts)
	r.stmts(fn.Body)
	r.pop()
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

// param declares a parameter. Each `_` gets a name of its own, which nothing in the program can read.
func (r *nameResolver) param(p *string) {
	if *p == "_" {
		r.blank = append(r.blank, p)
	}
	r.declare(p)
}

// use records *p, which is either `name` or `name.member`.
func (r *nameResolver) use(p *string) {
	head := *p
	if i := strings.IndexByte(head, '.'); i >= 0 {
		head = head[:i]
	}
	if b := r.find(head); b != nil {
		b.refs = append(b.refs, p)
		b.member = b.member || head != *p
		return
	}
	if parts := strings.SplitN(*p, ".", 3); len(parts) > 1 && r.types[parts[0]+"."+parts[1]] {
		r.bare[parts[1]] = true
	}
	if r.visit != nil {
		r.visit(p)
	}
}

// store is use for an assignment target.
func (r *nameResolver) store(p *string) {
	if h := head(*p); r.assign != nil && r.find(h) == nil {
		r.assign(h)
	}
	r.use(p)
}

func (r *nameResolver) apply() {
	for _, p := range r.blank {
		*p = r.fresh("_")
	}
	for _, b := range r.all {
		if !b.hides && !(b.called && (r.own[b.name] || isBuiltinName(b.name) || b.name == "Weak")) && !(b.member && r.outer[b.name]) && !r.bare[b.name] {
			continue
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
		if !r.taken[s] {
			internalNames.Store(s, sourceNames(nm))
			return s
		}
	}
}

func (r *nameResolver) contracts(cs []Contract) {
	for _, c := range cs {
		r.push()
		if result := "result"; r.results && c.Kind == "ensures" {
			r.declare(&result)
		}
		r.expr(c.Expr)
		r.pop()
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
	for i := range t.FnParams {
		r.typeRef(&t.FnParams[i])
	}
	r.typeRef(t.FnRet)
}

func (r *nameResolver) structDecl(sd *StructDecl) {
	for i := range sd.Fields {
		r.typeRef(&sd.Fields[i].Type)
	}
	for i := range sd.Invariants {
		r.push()
		r.declare(&sd.Invariants[i].Binder)
		r.expr(sd.Invariants[i].Expr)
		r.pop()
	}
}

func (r *nameResolver) enumDecl(ed *EnumDecl) {
	for i := range ed.Variants {
		r.typeRef(&ed.Variants[i].Type)
	}
}

func (r *nameResolver) ifaceDecl(id *InterfaceDecl) {
	for i := range id.Methods {
		m := &id.Methods[i]
		r.push()
		for j := range m.Params {
			r.declare(&m.Params[j].Name)
			r.typeRef(&m.Params[j].Type)
		}
		r.typeRef(&m.RetType)
		for j := range m.RetTypes {
			r.typeRef(&m.RetTypes[j])
		}
		r.contracts(m.Contracts)
		r.pop()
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
		if s.RangeOf { // the length of a `range` loop is the built-in's, whatever `len` means here
			if b := r.find("len"); b != nil {
				b.called = true
			}
			r.expr(s.Init.(*CallExpr).Args[0].Expr)
		} else {
			r.expr(s.Init)
		}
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
		r.store(&s.Name)
		r.expr(s.Value)
	case *MultiAssignStmt:
		for i := range s.Names {
			r.store(&s.Names[i])
		}
		r.expr(s.Init)
	case *IndexAssignStmt:
		r.store(&s.Base)
		r.expr(s.Index)
		r.exprs(s.Rest)
		r.expr(s.Value)
	case *FieldAssignStmt:
		if b := r.find(s.Base); b != nil {
			b.member = true
		}
		r.store(&s.Base)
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
		if id := rootIdent(s.Target); s.IsMut && id != nil && r.assign != nil && r.find(id.Name) == nil {
			r.assign(id.Name)
		}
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
	case *TryExpr:
		r.expr(x.X)
	case *CoalesceExpr:
		r.expr(x.Left)
		r.expr(x.Right)
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			if b := r.find(id.Name); b != nil {
				b.member = true
			}
		}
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
		if r.call != nil {
			r.call(x, func(nm string) bool { return r.find(nm) != nil })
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
			r.param(&x.Params[i].Name)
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
