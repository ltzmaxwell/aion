package checker

import (
	"aionc/internal/names"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// isPublic is Go's rule: other packages can use a name only if it starts with a capital letter.
func isPublic(name string) bool { return names.IsPublic(name) }

const ownMark = " (this program)" // tells a package from the library of the same name that it imports

func privateName(file string, sp Span, kind, name, owner, pkg string, others []string) *Diagnostic {
	what := fmt.Sprintf("%s %q", kind, name)
	if owner != "" {
		what += " of " + owner
	}
	where := fmt.Sprintf("package %q", strings.TrimSuffix(pkg, ownMark))
	if pkg == preludeOriginPkg {
		where = "the compiler"
	}
	d := diagAt(file, sp, "E316_PRIVATE_NAME", what+" is private to "+where)
	d.SuggestedEdit = "use a public name of the package; public names start with a capital letter"
	return withNearName(d, name, others)
}

// withNearName adds the name in others that differs from name only in capitals and underscores.
func withNearName(d *Diagnostic, name string, others []string) *Diagnostic {
	plain := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", "")) }
	for _, o := range others {
		if o != name && isPublic(o[strings.LastIndexByte(o, '.')+1:]) && plain(o) == plain(name) {
			d.SuggestedEdit = fmt.Sprintf("use `%s`", o)
			break
		}
	}
	return d
}

// typedCase says how to write a value of Option or Result; the short name works only in a `match`.
func typedCase(name string) string {
	switch name {
	case "Some", "None":
		return fmt.Sprintf("; write the type before it, such as `Option[i64].%s`", name)
	case "Ok", "Err":
		return fmt.Sprintf("; write the type before it, such as `Result[i64, str].%s`", name)
	}
	return ""
}

// here is the package whose code is being checked.
func (c *Checker) here() string {
	if c.cur != nil {
		return c.cur.Pkg
	}
	return c.pkg
}

func (c *Checker) hidden(name, pkg string) bool {
	return !isPublic(name) && !c.lenient && pkg != c.here()
}

func fieldNames(sd *StructDecl) []string {
	var out []string
	for _, f := range sd.Fields {
		out = append(out, f.Name)
	}
	return out
}

func methodNames(id *InterfaceDecl) []string {
	var out []string
	for _, m := range id.Methods {
		out = append(out, m.Name)
	}
	return out
}

func (c *Checker) checkFieldVisible(sd *StructDecl, field string, sp Span) *Diagnostic {
	if !c.hidden(field, sd.Pkg) {
		return nil
	}
	return privateName(c.file, sp, "field", field, sourceType(sd.Name), sd.Pkg, fieldNames(sd))
}

func (c *Checker) checkIfaceMethodVisible(id *InterfaceDecl, m string, sp Span) *Diagnostic {
	if !c.hidden(m, id.Pkg) {
		return nil
	}
	return privateName(c.file, sp, "method", m, sourceType(id.Name), id.Pkg, methodNames(id))
}

// checkFnVisible is for a function or a method; a generic copy counts as its original.
func (c *Checker) checkFnVisible(fn *FnDecl, sp Span) *Diagnostic {
	if fn == nil {
		return nil
	}
	full := fn.Name
	if fn.Template != nil {
		full = fn.Template.Name
	}
	owner, name := "", full
	if i := strings.LastIndexByte(full, '.'); i >= 0 {
		owner, name = full[:i], full[i+1:]
	}
	if !c.hidden(name, fn.Pkg) {
		return nil
	}
	// What @derive writes is as public as its type; its helpers call each other.
	if fn.Derived && (fn.Recv != nil && isPublic(owner) || strings.HasPrefix(name, "_aion_")) {
		return nil
	}
	if fn.Recv == nil {
		d := privateName(c.file, sp, "function", name, "", fn.Pkg, nil)
		return withNearName(d, full, c.fnNames(owner))
	}
	return privateName(c.file, sp, "method", name, sourceType(owner), fn.Pkg, c.methodsOf(owner))
}

// fnNames lists `pkg.name` for the functions of an imported package.
func (c *Checker) fnNames(pkg string) []string { return c.namesUnder(pkg, false) }

func (c *Checker) methodsOf(ty string) []string { return c.namesUnder(sourceType(ty), true) }

func (c *Checker) namesUnder(owner string, methods bool) []string {
	var out []string
	if c.unit == nil {
		return nil
	}
	for _, fn := range c.unit.Funcs {
		if m, ok := strings.CutPrefix(fn.Name, owner+"."); ok && (fn.Recv != nil) == methods {
			if methods {
				out = append(out, m)
			} else {
				out = append(out, fn.Name)
			}
		}
	}
	return out
}

// sourceType is a type's name without the arguments of its generic copy.
func sourceType(name string) string {
	if i := strings.Index(name, "__"); i > 0 {
		return name[:i]
	}
	return name
}

// markOwnPackage keeps the code of f apart from an imported library with the same package name.
func markOwnPackage(f *File) {
	same := false
	mark := func(imported bool, pkg *string) {
		if imported && *pkg == f.Package {
			same = true
		}
	}
	each := func(do func(bool, *string)) {
		for _, d := range f.Funcs {
			do(d.Imported, &d.Pkg)
		}
		for _, d := range f.Structs {
			do(d.Imported, &d.Pkg)
		}
		for _, d := range f.Enums {
			do(d.Imported, &d.Pkg)
		}
		for _, d := range f.Interfaces {
			do(d.Imported, &d.Pkg)
		}
	}
	if each(mark); !same {
		return
	}
	each(func(imported bool, pkg *string) {
		if !imported {
			*pkg = f.Package + ownMark
		}
	})
}

// checkPrivateUses refuses private types and constants of the packages that f imports. It runs
// before constants become values and generic copies are made: both would hide who wrote the name.
func checkPrivateUses(f *File) *Diagnostic {
	types, consts := map[string]string{}, map[string]string{}
	var typeNames, constNames []string
	addType := func(imported bool, name, pkg string) {
		if imported && !isPublic(name) {
			types[name] = pkg
		} else if imported {
			typeNames = append(typeNames, writtenTypeName(name, pkg))
		}
	}
	for _, d := range f.Structs {
		addType(d.Imported, d.Name, d.Pkg)
	}
	for _, d := range f.Enums {
		addType(d.Imported, d.Name, d.Pkg)
	}
	for _, d := range f.Interfaces {
		addType(d.Imported, d.Name, d.Pkg)
	}
	for _, d := range f.Consts {
		if i := strings.LastIndexByte(d.Name, '.'); d.Imported && !isPublic(d.Name[i+1:]) {
			consts[d.Name] = d.Pkg
		} else if d.Imported {
			constNames = append(constNames, d.Name)
		}
	}
	u := &privateUses{types: types, consts: consts, typeNames: typeNames, constNames: constNames, generic: genericNames(f)}
	for _, d := range f.Structs {
		if !d.Imported {
			u.decl(f, d.File, d.TypeParams, d, func(r *nameResolver) { r.structDecl(d) })
			u.made(d.Name, d.NameSpan)
		}
	}
	for _, d := range f.Enums {
		if !d.Imported {
			u.decl(f, d.File, d.TypeParams, d, func(r *nameResolver) { r.enumDecl(d) })
			u.made(d.Name, d.NameSpan)
		}
	}
	for _, d := range f.Interfaces {
		if !d.Imported {
			u.decl(f, d.File, nil, d, func(r *nameResolver) { r.ifaceDecl(d) })
			u.made(d.Name, d.NameSpan)
		}
	}
	for _, d := range f.Funcs {
		if !d.Imported {
			u.decl(f, d.File, d.TypeParams, d, func(r *nameResolver) { r.fn(d) })
			u.made(d.Name, d.NameSpan)
		}
	}
	for _, d := range f.Consts {
		if !d.Imported {
			u.decl(f, d.File, nil, d, func(r *nameResolver) { r.expr(d.Init) })
		}
	}
	return u.err
}

func eachType(f *File, do func(imported bool, name, pkg, file string, sp Span)) {
	for _, d := range f.Structs {
		do(d.Imported, d.Name, d.Pkg, d.File, d.NameSpan)
	}
	for _, d := range f.Enums {
		do(d.Imported, d.Name, d.Pkg, d.File, d.NameSpan)
	}
	for _, d := range f.Interfaces {
		do(d.Imported, d.Name, d.Pkg, d.File, d.NameSpan)
	}
}

func fileOr(file string, f *File) string {
	if file == "" {
		return f.Path
	}
	return file
}

// checkTypesApartFromPackages refuses a type named like a package in use: `box.F` would mean
// both a method and a function.
func checkTypesApartFromPackages(f *File) *Diagnostic {
	pkgs := map[string]bool{}
	for _, imp := range f.Imports {
		pkgs[imp.Name] = true
	}
	eachType(f, func(imported bool, _, pkg, _ string, _ Span) {
		if imported {
			pkgs[pkg] = true
		}
	})
	for _, fn := range f.Funcs {
		if fn.Imported {
			pkgs[fn.Pkg] = true
		}
	}
	var clash *Diagnostic
	eachType(f, func(imported bool, name, pkg, file string, sp Span) {
		if !imported && pkgs[name] && clash == nil {
			clash = diagAt(fileOr(file, f), sp, "E312_TYPE_NAME_CLASH", fmt.Sprintf("type %q has the name of a package this program uses", name))
			clash.SuggestedEdit = "rename the type"
		}
	})
	return clash
}

// checkMethodHomes keeps methods beside their type, as Go does.
func checkMethodHomes(f *File) *Diagnostic {
	home := map[string]string{}
	eachType(f, func(imported bool, name, pkg, _ string, _ Span) {
		if imported {
			home[name] = pkg
		}
	})
	for _, fn := range f.Funcs {
		if fn.Recv == nil || fn.Imported {
			continue
		}
		ty := fn.Recv.Type.Name
		if ty == "Ref" {
			ty = fn.Recv.Type.DType
		}
		if pkg, ok := home[ty]; ok {
			d := diagAt(fileOr(fn.File, f), fn.NameSpan, "E317_FOREIGN_METHOD", fmt.Sprintf("type %q belongs to package %q, so its methods can only be written there", ty, pkg))
			d.SuggestedEdit = "write a function that takes the value as a parameter"
			return d
		}
		if isBuiltinType(ty) {
			d := diagAt(fileOr(fn.File, f), fn.NameSpan, "E317_FOREIGN_METHOD", fmt.Sprintf("type %q belongs to the language, so it takes no methods", ty))
			d.SuggestedEdit = "write a function that takes the value as a parameter"
			return d
		}
	}
	return nil
}

type privateUses struct {
	types, consts         map[string]string // private name -> its package
	typeNames, constNames []string
	generic               map[string]bool
	file                  string
	params                []string
	places                map[*string]namePlace
	err                   *Diagnostic
}

// namePlace is where an outer name is written, and the member taken from it.
type namePlace struct {
	span   Span
	member string
}

func genericNames(f *File) map[string]bool {
	out := map[string]bool{}
	for _, d := range f.Structs {
		out[d.Name] = len(d.TypeParams) > 0
	}
	for _, d := range f.Enums {
		out[d.Name] = len(d.TypeParams) > 0
	}
	for _, d := range f.Funcs {
		out[d.Name] = out[d.Name] || len(d.TypeParams) > 0
	}
	return out
}

// made refuses a name the compiler gives to a copy of a generic, such as `Pair__i64`.
func (u *privateUses) made(name string, sp Span) {
	for i := range name {
		if i > 0 && strings.HasPrefix(name[i:], "__") && u.generic[name[:i]] && u.err == nil {
			u.err = diagAt(u.file, sp, "E200_TYPE_ERROR", fmt.Sprintf("%q is a name the compiler keeps for copies of the generic %q", name, name[:i]))
			u.err.SuggestedEdit = "write the type arguments in brackets, or choose another name"
		}
	}
}

// value refuses a type parameter where a value of a named type is built or matched: `T{…}`, `T.on`.
func (u *privateUses) value(name string, sp Span) {
	if slices.Contains(u.params, name) && u.err == nil {
		u.err = diagAt(u.file, sp, "E200_TYPE_ERROR", fmt.Sprintf("%q is a type parameter here, so its fields and cases are not known", name))
		u.err.SuggestedEdit = "take the value as a parameter"
	}
	u.typeName(name, sp)
}

func (u *privateUses) decl(f *File, file string, params []string, d any, resolve func(*nameResolver)) {
	if u.err != nil {
		return
	}
	if u.file = file; file == "" {
		u.file = f.Path
	}
	u.params, u.places = params, map[*string]namePlace{}
	u.walk(reflect.ValueOf(d))
	if resolve == nil || u.err != nil {
		return
	}
	resolve(&nameResolver{visit: func(p *string) {
		at := u.places[p]
		full := *p
		if at.member != "" {
			full += "." + at.member
		}
		u.constant(full, at.span)
		if i := strings.IndexByte(full, '.'); i > 0 {
			u.value(full[:i], at.span)
		}
	}, scopes: []map[string]*localName{{}}})
}

func (u *privateUses) typeName(name string, sp Span) {
	u.made(name, sp)
	pkg, ok := u.types[name]
	for _, p := range u.params {
		ok = ok && p != name
	}
	if ok && u.err == nil {
		u.err = withNearName(privateName(u.file, sp, "type", plainTypeName(name), "", pkg, nil), writtenTypeName(name, pkg), u.typeNames)
	}
}

func (u *privateUses) constant(full string, sp Span) {
	u.made(full, sp)
	if pkg, ok := u.consts[full]; ok && u.err == nil {
		u.err = withNearName(privateName(u.file, sp, "constant", full[strings.IndexByte(full, '.')+1:], "", pkg, nil), full, u.constNames)
	}
}

// walk checks the types written in v and notes the place of each name.
func (u *privateUses) walk(v reflect.Value) {
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			return
		}
		switch x := v.Interface().(type) {
		case *IdentExpr:
			u.at(&x.Name, x.Span, "")
		case *FieldExpr:
			if id, ok := x.X.(*IdentExpr); ok {
				u.at(&id.Name, x.Span, x.Field)
				return
			}
		case *CallExpr:
			u.at(&x.Callee, x.Span, "")
		case *IndexExpr:
			u.at(&x.Base, x.Span, "")
		case *SliceExpr:
			u.at(&x.Base, x.Span, "")
		case *AssignStmt:
			u.at(&x.Name, x.Span, "")
		case *IndexAssignStmt:
			u.at(&x.Base, x.Span, "")
		case *StructLitExpr:
			u.value(x.TypeName, x.Span)
		}
		u.walk(v.Elem())
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			u.walk(v.Index(i))
		}
	case reflect.Struct:
		switch x := v.Interface().(type) {
		case Span:
			return
		case TypeParamBound:
			for _, b := range x.Bounds {
				if !isBuiltinBound(b.Name) {
					u.typeName(b.Name, b.Span)
				}
			}
			return
		case TypeRef:
			u.typeName(x.Name, x.Span)
			u.constant(x.Name, x.Span)
			if len(x.Inner) == 0 && len(x.TypeArgs) == 0 {
				u.typeName(x.DType, x.Span)
			}
		case MatchArm:
			u.value(x.EnumName, x.EnumSpan)
		}
		for i := 0; i < v.NumField(); i++ {
			u.walk(v.Field(i))
		}
	}
}

func (u *privateUses) at(p *string, sp Span, member string) { u.places[p] = namePlace{sp, member} }
