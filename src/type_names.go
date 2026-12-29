package main

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Every type gets one full name while a program is put together, so later passes compare
// plain names. mergePackage calls a library's types `pkg.T`; when all packages are in,
// settleTypes calls them `T_in_pkg`, which sourceNames shows as `pkg.T`.

const typeMark = "_in_"

type typeNamer struct {
	f      *File
	pkgs   map[string]bool     // packages whose types may be written `pkg.T`
	own    map[string]string   // name of a type of the package at hand -> its new name
	full   map[string]string   // `pkg.T` -> its new name
	owners map[string][]string // name of an imported type -> the packages that have one
	made   map[string]bool     // the long names, which no source may use

	prelude map[string]bool // set for each built-in type that is used, when not nil

	file   string
	params []string          // type parameters of the declaration
	homes  map[*TypeRef]bool // receivers: checkMethodHomes explains those of other packages
	seen   map[nodeKey]bool  // nodes done: a tree may hold one twice
	places map[*string]namePlace
	err    *Diagnostic
}

type nodeKey struct {
	at any // *TypeRef, *MatchArm, *string or the pointer of a node
}

// newTypeNamer knows the imported types of `known`, whose names are `pkg.T`.
func newTypeNamer(f, known *File) *typeNamer {
	n := &typeNamer{f: f, pkgs: map[string]bool{}, own: map[string]string{}, full: map[string]string{},
		owners: map[string][]string{}, homes: map[*TypeRef]bool{}, seen: map[nodeKey]bool{}}
	for _, imp := range f.Imports {
		n.pkgs[imp.Name] = true
	}
	eachType(known, func(_ bool, name, _, _ string, _ Span) {
		if pkg, base, ok := strings.Cut(name, "."); ok {
			n.full[name] = name
			n.owners[base] = append(n.owners[base], pkg)
		}
	})
	for _, o := range n.owners {
		sort.Strings(o)
	}
	return n
}

// qualifyTypes calls the types of the library dep `pkg.T`, in all of its code.
func qualifyTypes(into, dep *File, pkg string) *Diagnostic {
	n := newTypeNamer(dep, into)
	eachType(dep, func(_ bool, name, _, _ string, _ Span) { n.own[name] = pkg + "." + name })
	n.unit(func(bool) bool { return true })
	return n.err
}

// settleTypes gives every type of the whole program its last name.
func settleTypes(f *File) *Diagnostic {
	if len(f.Imports) == 0 {
		return nil
	}
	n := newTypeNamer(f, f)
	n.full, n.made = lastTypeNames(f), map[string]bool{}
	for name, long := range n.full {
		if long != plainTypeName(name) {
			n.made[long] = true
		}
	}
	eachType(f, func(imported bool, name, _, _ string, _ Span) {
		if !imported {
			n.own[name] = name
		}
	})
	n.unit(func(imported bool) bool { return !imported })
	n.own, n.owners = nil, nil // in a library each type is `pkg.T` by now
	f.preludeUses = map[string]bool{}
	n.prelude = f.preludeUses
	n.unit(func(imported bool) bool { return imported })
	return n.err
}

func lastTypeNames(f *File) map[string]string {
	taken := map[string]bool{}
	for _, nm := range typeNames(f) {
		taken[nm] = true
	}
	for _, fn := range f.Funcs {
		taken[head(fn.Name)] = true
	}
	for _, cd := range f.Consts {
		taken[head(cd.Name)] = true
	}
	for _, imp := range f.Imports {
		taken[imp.Name] = true
	}
	for nm := range taken {
		taken[head(nm)] = true
		taken[sourceType(nm)] = true // `T__i64` looks like a copy of the generic T
	}
	own, std := map[string]bool{}, map[string]bool{}
	eachType(f, func(imported bool, name, _, _ string, _ Span) { own[name] = own[name] || !imported })
	for _, ed := range f.Enums {
		std[ed.Name] = ed.Imported && ed.OriginPkg == stdResultPkg
	}
	out := map[string]string{}
	eachType(f, func(_ bool, name, _, _ string, _ Span) {
		if !strings.Contains(name, ".") {
			return
		}
		// std/result's Option and Result are the built-in ones, so they share the name.
		if base := plainTypeName(name); std[name] && !own[base] {
			out[name] = base
			return
		}
		first := longTypeName(name)
		long := first
		for n := 2; taken[long]; n++ {
			long = first + strconv.Itoa(n)
		}
		internalNames.Store(long, name)
		out[name], taken[long] = long, true
	})
	return out
}

// longTypeName is `T_in_pkg` for `pkg.T`, without `__`: that starts the type arguments of a copy.
func longTypeName(name string) string {
	pkg, base, _ := strings.Cut(name, ".")
	long := base + typeMark + pkg
	for strings.Contains(long, "__") {
		long = strings.ReplaceAll(long, "__", "_")
	}
	return strings.TrimRight(long, "_")
}

func isBuiltinType(name string) bool {
	switch name {
	case "bool", "str", "IdMap", "Slice", "Ref", "Chan", "Mutex", "Map", "Func",
		"u8x16", "u8x32", "f32x4", "i32x4",
		"Unit", "Option", "Result", "Weak":
		return true
	}
	return isNumType(name) || isCapType(name) || strings.HasPrefix(name, resultsName)
}

// plainTypeName is T for `pkg.T` and for its last name.
func plainTypeName(name string) string {
	src := sourceNames(name)
	return src[strings.LastIndexByte(src, '.')+1:]
}

// writtenTypeName is `pkg.T`, as the source of another package writes it.
func writtenTypeName(name, pkg string) string { return pkg + "." + plainTypeName(name) }

// sourceTypes restores `pkg.T` in the word w, which may be `T_in_pkg__i64` or `Ref_T_in_pkg`.
func sourceTypes(w string) string {
	for i := range w {
		if i > 0 && w[i-1] != '_' {
			continue
		}
		for j := len(w); j > i; j-- {
			if j < len(w) && w[j] != '_' {
				continue
			}
			if src, ok := internalNames.Load(w[i:j]); ok {
				return w[:i] + src.(string) + sourceTypes(w[j:])
			}
		}
	}
	return w
}

func (n *typeNamer) unit(want func(imported bool) bool) {
	for _, d := range n.f.Structs {
		if want(d.Imported) {
			n.decl(d.File, d.TypeParams, d, func(r *nameResolver) { r.structDecl(d) })
			d.Name = n.declared(d.Name)
		}
	}
	for _, d := range n.f.Enums {
		if want(d.Imported) {
			n.decl(d.File, d.TypeParams, d, func(r *nameResolver) { r.enumDecl(d) })
			d.Name = n.declared(d.Name)
		}
	}
	for _, d := range n.f.Interfaces {
		if want(d.Imported) {
			n.decl(d.File, nil, d, func(r *nameResolver) { r.ifaceDecl(d) })
			d.Name = n.declared(d.Name)
		}
	}
	for _, d := range n.f.Consts {
		if want(d.Imported) {
			n.decl(d.File, nil, d, func(r *nameResolver) { r.expr(d.Init) })
		}
	}
	for _, fn := range n.f.Funcs {
		if !want(fn.Imported) {
			continue
		}
		if fn.Recv != nil {
			n.homes[receiverBase(&fn.Recv.Type)] = true
			n.homes[receiverBase(&fn.Params[0].Type)] = true
		}
		n.decl(fn.File, fn.TypeParams, fn, func(r *nameResolver) { r.fn(fn) })
		if fn.Recv != nil {
			fn.Name = methodName(fn.Recv.Type, fn.Name[strings.LastIndexByte(fn.Name, '.')+1:])
		}
	}
}

func receiverBase(t *TypeRef) *TypeRef {
	if t.Name == "Ref" && len(t.Inner) == 1 {
		return t.Inner[0]
	}
	return t
}

func (n *typeNamer) declared(name string) string {
	if to, ok := n.own[name]; ok {
		return to
	}
	if to, ok := n.full[name]; ok {
		return to
	}
	return name
}

func (n *typeNamer) decl(file string, params []string, d any, resolve func(*nameResolver)) {
	n.file, n.params, n.places = fileOr(file, n.f), params, map[*string]namePlace{}
	n.walk(reflect.ValueOf(d))
	resolve(&nameResolver{visit: n.value, results: true, scopes: []map[string]*localName{{}}})
}

func (n *typeNamer) fail(sp Span, code, msg, hint string) {
	if n.err == nil {
		n.err = diagAt(n.file, sp, code, msg)
		n.err.SuggestedEdit = hint
	}
}

// name returns the new name of the type written as `T` or `pkg.T`.
func (n *typeNamer) name(name string, sp Span, receiver bool) string {
	pkg, _, qualified := strings.Cut(name, ".")
	if qualified {
		to, ok := n.full[name]
		if !ok && n.pkgs[pkg] {
			n.fail(sp, "E200_TYPE_ERROR", fmt.Sprintf("package %q has no type %q", pkg, name[len(pkg)+1:]), "")
			if n.err != nil {
				withNearName(n.err, name, n.publicTypes())
			}
		}
		if ok {
			return to
		}
		return name
	}
	if slices.Contains(n.params, name) {
		return name
	}
	if to, ok := n.own[name]; ok {
		return to
	}
	if isPreludeType(name) {
		if n.prelude != nil {
			n.prelude[name] = true
		}
		return name
	}
	if n.madeName(name, sp) {
		return name
	}
	owners := n.owners[name]
	if len(owners) == 0 || isBuiltinType(name) {
		return name
	}
	if !isPublic(name) || receiver { // the later checks say why it cannot be used at all
		return n.full[owners[0]+"."+name]
	}
	hint := "write "
	for i, o := range owners {
		if i > 0 {
			hint += " or "
		}
		hint += "`" + o + "." + name + "`"
		if !n.pkgs[o] {
			hint += fmt.Sprintf(" (after an import of %q)", o)
		}
	}
	n.fail(sp, "E318_TYPE_NEEDS_PACKAGE", fmt.Sprintf("type %q is from another package: %s", name, hint), hint)
	return name
}

// madeName refuses a long name or a copy of its type; error texts show long names as `pkg.T`.
func (n *typeNamer) madeName(name string, sp Span) bool {
	if !n.made[name] && !n.made[sourceType(name)] {
		return false
	}
	n.fail(sp, "E200_TYPE_ERROR", "unknown type: a name the compiler keeps for "+name, "write `"+name+"`")
	return true
}

func (n *typeNamer) publicTypes() []string {
	var out []string
	for nm := range n.full {
		out = append(out, nm)
	}
	sort.Strings(out)
	return out
}

func (n *typeNamer) done(p any) bool {
	k := nodeKey{p}
	was := n.seen[k]
	n.seen[k] = true
	return was
}

// value renames the type at the start of a name in an expression: `E.v`, `pkg.E.v`.
func (n *typeNamer) value(p *string) {
	if n.done(p) {
		return
	}
	at := n.places[p]
	parts := strings.Split(*p, ".")
	typed := len(parts) // parts that may name the type; the last one is a member
	if at.member == "" {
		typed--
	}
	if typed < 1 {
		return
	}
	first, rest := parts[0], (*p)[len(parts[0]):]
	if _, own := n.own[first]; !own && !isPreludeType(first) && (n.pkgs[first] || len(n.owners[first]) == 0) {
		if n.madeName(first, at.span) || typed < 2 {
			return
		}
		first += "." + parts[1]
		rest = (*p)[len(first):]
		if _, ok := n.full[first]; !ok {
			return // a function or a constant of the package
		}
	}
	*p = n.name(first, at.span, false) + rest
}

// walk renames the types written in v and notes the place of each other name.
func (n *typeNamer) walk(v reflect.Value) {
	switch v.Kind() {
	case reflect.Interface:
		n.walk(v.Elem())
	case reflect.Pointer:
		if v.IsNil() {
			return
		}
		p := v.Interface()
		if n.done(p) {
			return
		}
		switch x := p.(type) {
		case *TypeRef:
			delete(n.seen, nodeKey{p}) // the struct case below marks it
		case *IdentExpr:
			n.at(&x.Name, x.Span, "")
		case *FieldExpr:
			if id, ok := x.X.(*IdentExpr); ok {
				n.walk(reflect.ValueOf(id))
				n.at(&id.Name, id.Span, x.Field)
				return
			}
		case *CallExpr:
			n.at(&x.Callee, x.Span, "")
			if x.Callee == "Weak" && n.prelude != nil {
				n.prelude["Weak"] = true
			}
		case *StructLitExpr:
			x.TypeName = n.name(x.TypeName, x.Span, false)
		}
		n.walk(v.Elem())
		if x, ok := p.(*CallExpr); ok && x.MakeType != nil && x.Callee != sliceLit && x.Callee != arrayLit && x.Callee != zeroBuiltin {
			x.Callee = makeCallee(*x.MakeType)
			n.done(&x.Callee)
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			n.walk(v.Index(i))
		}
	case reflect.Struct:
		switch v.Interface().(type) {
		case Span:
			return
		case TypeParamBound:
			tb := v.Addr().Interface().(*TypeParamBound)
			if n.done(tb) {
				return
			}
			for i := range tb.Bounds {
				if isBuiltinBound(tb.Bounds[i].Name) {
					continue
				}
				tb.Bounds[i].Name = n.name(tb.Bounds[i].Name, tb.Bounds[i].Span, false)
			}
			return
		case TypeRef:
			t := v.Addr().Interface().(*TypeRef)
			if n.done(t) {
				return
			}
			n.fields(v)
			t.Name = n.name(t.Name, t.Span, n.homes[t])
			t.DType = innerKey(*t)
			return
		case MatchArm:
			arm := v.Addr().Interface().(*MatchArm)
			if !n.done(arm) && arm.EnumName != "" {
				arm.EnumName = n.name(arm.EnumName, arm.EnumSpan, false)
			}
		}
		n.fields(v)
	}
}

func (n *typeNamer) fields(v reflect.Value) {
	for i := 0; i < v.NumField(); i++ {
		n.walk(v.Field(i))
	}
}

func (n *typeNamer) at(p *string, sp Span, member string) { n.places[p] = namePlace{sp, member} }
