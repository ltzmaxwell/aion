// Package go2ao rewrites a Go program as an Aion program that should do the same.
// It changes the spelling only. What Aion has no spelling for ends in an *Unsupported error,
// never in a guess: a guess would hide the differences between the two languages.
package go2ao

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Unsupported says which Go feature has no Aion spelling here.
type Unsupported struct {
	Feature string
	Line    int
}

func (u *Unsupported) Error() string { return fmt.Sprintf("line %d: %s", u.Line, u.Feature) }

var std = func() *stdlib {
	fset := token.NewFileSet()
	return &stdlib{fset: fset, Importer: importer.ForCompiler(fset, "source", nil)}
}()

type stdlib struct {
	sync.Mutex
	types.Importer
	fset *token.FileSet
}

// Translate returns the Aion text of one Go file of package main.
func Translate(name string, src []byte) (out string, err error) {
	std.Lock() // type checking the standard library once is enough for all files
	defer std.Unlock()
	fset := std.fset
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	tr := newTranslator(fset, &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}, Instances: map[*ast.Ident]types.Instance{}})
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == "C" || strings.HasPrefix(p, ".") {
			return "", &Unsupported{Feature: "import of C or of a folder", Line: fset.Position(im.Pos()).Line}
		}
	}
	conf := types.Config{Importer: std.Importer}
	if tr.pkg, err = conf.Check("main", fset, []*ast.File{f}, tr.info); err != nil {
		return "", err
	}
	defer func() {
		if r := recover(); r != nil {
			u, ok := r.(*Unsupported)
			if !ok {
				panic(r)
			}
			out, err = "", u
		}
	}()
	return tr.file(f), nil
}

func newTranslator(fset *token.FileSet, info *types.Info) *translator {
	return &translator{fset: fset, info: info, names: map[types.Object]string{}, used: map[string]bool{}, helpers: map[string]string{},
		assigned: map[types.Object]bool{}, reads: map[types.Object]bool{}, elems: map[types.Object]bool{}, open: map[types.Type]bool{}, needs: map[types.Object]map[*types.Var]bool{}, printed: map[ast.Expr]bool{}, scoped: map[types.Object]bool{},
		through: map[types.Object]bool{}, byValue: map[types.Object]bool{}, boxed: map[types.Object]bool{}, mutNames: map[string]bool{}}
}

type translator struct {
	loose    bool // the program has a mistake, which must stay: see loose.go
	unread   bool // loose: the mistake is a variable that nothing reads
	fset     *token.FileSet
	info     *types.Info
	pkg      *types.Package
	names    map[types.Object]string
	used     map[string]bool
	helpers  map[string]string     // helper functions the output needs, by name
	assigned map[types.Object]bool // the variable itself gets a new value
	reads    map[types.Object]bool // something in the translation reads it
	elems    map[types.Object]bool // an element behind it does
	types    strings.Builder       // types declared inside functions, moved to the top
	out      strings.Builder
	open     map[types.Type]bool // named types that typ is writing now
	depth    int
	tmp      int
	fn       *funcCtx
	vars     []*ast.GenDecl                       // variables of the package
	needs    map[types.Object]map[*types.Var]bool // the package variables a function gets, true when it writes them
	inits    []types.Object                       // the functions named init
	structs  []*types.Struct                      // struct types without a name: go_S1, go_S2, …
	varsEnd  int                                  // where in main the package variables end
	printed  map[ast.Expr]bool                    // values that go into the output as they are
	varsIn   *ast.FuncDecl                        // loose: the function that gets them
	hasMain  bool                                 // loose: main is written already
	loops    []func()                             // what `continue` runs first in each open loop
	frames   []*frame                             // the open statements that `break` can leave
	label    string                               // of the statement that comes next
	scoped   map[types.Object]bool                // parameters that are `scoped func`
	seed     *types.Var                           // the state of math/rand, when the program uses it
	through  map[types.Object]bool                // pointer parameters that the function writes through: see ptr.go
	byValue  map[types.Object]bool                // receivers *T that some call gives a variable of type T
	boxed    map[types.Object]bool                // variables that have an address in the program: a Ref in Aion
	lift     bool                                 // the next call is a statement: see call
	lit      *ast.FuncLit                         // the closure that is being written
	mutNames map[string]bool                      // methods that write through their receiver
	pre      []string                             // variables that the call being written needs before it
}

type funcCtx struct {
	results  *types.Tuple
	named    []string // named results
	hasDef   bool
	late     bool         // the body is a func of its own: named results, then `return`
	namedIds []*ast.Ident // the named results
	generic  bool
}

func (t *translator) no(n ast.Node, feature string) string {
	panic(&Unsupported{Feature: feature, Line: t.fset.Position(n.Pos()).Line})
}

func (t *translator) line(format string, a ...any) {
	t.out.WriteString(strings.Repeat("    ", t.depth) + fmt.Sprintf(format, a...) + "\n")
}

// reserved holds words that Aion keeps, and its built-in functions.
var reserved = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`fn let while match enum with mut move sink borrow region pure kernel ghost lemma
		requires ensures invariant decreases preserves nopanic extern scoped trait impl proof_assert old ite unchanged has owns reads
		ownsAll readsAll unfold fold declassify new is_nil len cap append push slice_u8 slice_i64 slice_f32 slice_str map_set map_get
		map_has map_del map_keys i8 i16 i32 i64 u8 u16 u32 u64 f32 f64 str bool wrap_add wrap_sub wrap_mul rsqrt sqrt exp log cos sin pow
		str_cmp str_eq str_concat str_slice str_find str_byte assert Option Result Some None Ok Err Map Ref Weak Chan Mutex IdMap Unit
		print_i64 print_str print_f64 print_f32 true false nil self main invariant test by in as forall exists`) {
		reserved[w] = true
	}
}

// name gives obj one Aion name, different from every other name in the file.
func (t *translator) name(obj types.Object) string {
	switch o := obj.(type) { // P[int].f and P[T].f are one name
	case *types.Var:
		obj = o.Origin()
	case *types.Func:
		obj = o.Origin()
	}
	if n, ok := t.names[obj]; ok {
		return n
	}
	base := obj.Name()
	if obj.Pkg() == t.pkg && obj.Parent() == t.pkg.Scope() && base == "main" {
		t.names[obj] = "main"
		return "main"
	}
	n := base
	for i := 1; base == "_" && (n == "_" || t.used[n]); i++ {
		n = "v_" + strconv.Itoa(i)
	}
	for i := 1; reserved[n] || t.used[n] && obj.Parent() != nil || !ascii(n) || strings.HasPrefix(n, "go_"); i++ {
		n = "v_" + strings.Map(func(r rune) rune {
			if r < 128 {
				return r
			}
			return 'u'
		}, base) + strconv.Itoa(i)
		if !t.used[n] {
			break
		}
	}
	t.used[n] = true
	t.names[obj] = n
	return n
}

func ascii(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return true
}

func (t *translator) temp() string {
	t.tmp++
	return "go_t" + strconv.Itoa(t.tmp)
}

// ---- types

var basics = map[types.BasicKind]string{types.Bool: "bool", types.UntypedBool: "bool", types.Int: "i64", types.Int8: "i8", types.Int16: "i16",
	types.Int32: "i32", types.Int64: "i64", types.Uint: "u64", types.Uint8: "u8", types.Uint16: "u16", types.Uint32: "u32", types.Uint64: "u64",
	types.Uintptr: "u64", types.Float32: "f32", types.Float64: "f64", types.String: "str", types.UntypedString: "str", types.UntypedInt: "i64",
	types.UntypedRune: "i32", types.UntypedFloat: "f64"}

func (t *translator) typ(n ast.Node, ty types.Type) string {
	switch ty := ty.(type) {
	case *types.Basic:
		if s := basics[ty.Kind()]; s != "" {
			return s
		}
		return t.no(n, "type "+ty.Name())
	case *types.Slice:
		return "[]" + t.typ(n, ty.Elem())
	case *types.Map:
		return "Map[" + t.typ(n, ty.Key()) + ", " + t.typ(n, ty.Elem()) + "]"
	case *types.Named:
		if t.loose && ty.TypeArgs().Len() > 0 {
			return t.no(n, "generics")
		}
		if ty.Obj().Pkg() == nil {
			return t.no(n, "type "+ty.Obj().Name()+" of Go")
		}
		if ty.Obj().Pkg() != t.pkg {
			return t.no(n, "type "+ty.String())
		}
		switch u := ty.Underlying().(type) {
		case *types.Struct:
			return t.name(ty.Obj()) + t.typeArgs(n, ty.TypeArgs())
		case *types.Interface:
			if ty.TypeArgs().Len() > 0 {
				return t.no(n, "interface with type parameters")
			}
			return t.name(ty.Obj())
		default: // `type T int` has no Aion form; without methods T and int act the same
			if t.loose {
				return t.no(n, "named type that is not a struct or interface")
			}
			if t.open[ty] {
				return t.no(n, "type that contains itself")
			}
			t.open[ty] = true
			defer delete(t.open, ty)
			return t.typ(n, u)
		}
	case *types.Signature:
		if t.loose && ty.Variadic() {
			return t.no(n, "variadic function")
		}
		var ps []string
		for i := 0; i < ty.Params().Len(); i++ {
			ps = append(ps, t.typ(n, ty.Params().At(i).Type()))
		}
		return strings.TrimSpace("func(" + strings.Join(ps, ", ") + ") " + t.resultType(n, ty.Results()))
	case *types.Struct:
		return t.namedStruct(n, ty)
	case *types.Array: // a slice of Aion is a value, as an array of Go is
		if t.loose {
			return t.no(n, "array")
		}
		return "[]" + t.typ(n, ty.Elem())
	case *types.Pointer:
		return t.ptrType(n, ty)
	case *types.Chan:
		return t.chanType(n, ty)
	case *types.Interface:
		return t.no(n, "interface without a name")
	case *types.TypeParam:
		if t.loose {
			return t.no(n, "generics")
		}
		return t.name(ty.Obj())
	}
	return t.no(n, fmt.Sprintf("type %T", ty))
}

func (t *translator) typeArgs(n ast.Node, l *types.TypeList) string {
	var as []string
	for i := 0; i < l.Len(); i++ {
		as = append(as, t.typ(n, l.At(i)))
	}
	if len(as) == 0 {
		return ""
	}
	return "[" + strings.Join(as, ", ") + "]"
}

// typeParams writes `[T any, K comparable]`. Aion has no other limits: it checks each use of the function.
func (t *translator) typeParams(l *types.TypeParamList) string {
	var ps []string
	for i := 0; i < l.Len(); i++ {
		limit := "any"
		if c := l.At(i).Constraint(); types.Identical(c, types.Universe.Lookup("comparable").Type()) {
			limit = "comparable"
		}
		ps = append(ps, t.name(l.At(i).Obj())+" "+limit)
	}
	if len(ps) == 0 {
		return ""
	}
	return "[" + strings.Join(ps, ", ") + "]"
}

// holdsArray reports whether the zero value of ty has elements, which Aion wants written.
func holdsArray(ty types.Type) bool {
	switch u := ty.Underlying().(type) {
	case *types.Array:
		return true
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if holdsArray(u.Field(i).Type()) {
				return true
			}
		}
	}
	return false
}

// makeSlice makes n elements with the zero value of elem.
func (t *translator) makeSlice(at ast.Node, elem types.Type, n string) string {
	ty := t.typ(at, elem)
	if !holdsArray(elem) {
		return "make([]" + ty + ", " + n + ")"
	}
	t.helpers["go_make"] = "func go_make[T any](n i64, zero T) []T {\n    var r []T = make([]T, n)\n    var i i64 = 0\n    for i < n {\n        r[i] = zero\n        i += 1\n    }\n    return r\n}"
	return "go_make[" + ty + "](" + n + ", " + t.zero(at, elem) + ")"
}

// namedStruct gives a struct type without a name one: equal types get the same.
func (t *translator) namedStruct(n ast.Node, ty *types.Struct) string {
	if t.loose || t.fn != nil && t.fn.generic {
		return t.no(n, "struct type without a name")
	}
	for i, old := range t.structs {
		if types.Identical(old, ty) {
			return "go_S" + strconv.Itoa(i+1)
		}
	}
	t.structs = append(t.structs, ty)
	name := "go_S" + strconv.Itoa(len(t.structs))
	var b strings.Builder
	b.WriteString("type " + name + " struct {\n")
	t.fields(&b, n, ty)
	t.types.WriteString(b.String() + "}\n")
	return name
}

// fields writes the fields of a struct. An embedded one gets the name that Go gives it, and a use of
// what it brings along is written in full: see path.
func (t *translator) fields(b *strings.Builder, n ast.Node, u *types.Struct) {
	for i := 0; i < u.NumFields(); i++ {
		f := u.Field(i)
		if f.Embedded() {
			ms := types.NewMethodSet(f.Type())
			for j := 0; j < ms.Len(); j++ {
				if t.loose || t.inInterface(ms.At(j).Obj().Name()) {
					t.no(n, "embedded field with a method of an interface")
				}
			}
			if t.loose {
				t.no(n, "embedded field")
			}
		}
		if f.Name() == "_" && t.loose {
			t.no(n, "field named _")
		}
		fmt.Fprintf(b, "    %s %s\n", t.name(f), t.typ(n, f.Type()))
	}
}

// path writes the embedded fields between x and what it names: all of index but the last.
func (t *translator) path(n ast.Node, ty types.Type, index []int) string {
	out := ""
	for _, i := range index[:len(index)-1] {
		if e := ptrElem(ty); e != nil && !t.loose {
			ty = e
		}
		u, ok := ty.Underlying().(*types.Struct)
		if !ok {
			return t.no(n, "pointer")
		}
		f := u.Field(i)
		out += "." + t.name(f)
		ty = f.Type()
	}
	return out
}

func (t *translator) resultType(n ast.Node, r *types.Tuple) string {
	var rs []string
	for i := 0; i < r.Len(); i++ {
		rs = append(rs, t.typ(n, r.At(i).Type()))
	}
	if len(rs) > 1 {
		return "(" + strings.Join(rs, ", ") + ")"
	}
	return strings.Join(rs, "")
}

// zero is the zero value of ty, which Aion wants written.
func (t *translator) zero(n ast.Node, ty types.Type) string {
	if _, ok := ty.(*types.TypeParam); ok {
		return t.no(n, "zero value of a type parameter")
	}
	switch u := ty.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Info()&types.IsBoolean != 0:
			return "false"
		case u.Info()&types.IsString != 0:
			return `""`
		case u.Info()&types.IsFloat != 0:
			return "0.0"
		}
		return "0"
	case *types.Map: // a nil map reads like an empty one; writing to it stops a Go program
		return "make(" + t.typ(n, ty) + ")"
	case *types.Struct:
		var fs []string
		for i := 0; i < u.NumFields(); i++ {
			if f := u.Field(i); holdsArray(f.Type()) {
				fs = append(fs, t.name(f)+": "+t.zero(n, f.Type()))
			}
		}
		return t.typ(n, ty) + "{" + strings.Join(fs, ", ") + "}"
	case *types.Array:
		return t.makeSlice(n, u.Elem(), strconv.FormatInt(u.Len(), 10))
	case *types.Slice, *types.Signature, *types.Interface, *types.Chan, *types.Pointer:
		return "nil"
	}
	return t.no(n, "zero value of "+ty.String())
}

// ---- declarations

func (t *translator) file(f *ast.File) string {
	for _, obj := range t.info.Defs { // names of the package first, so that locals give way
		if obj != nil && obj.Parent() == t.pkg.Scope() {
			t.used[obj.Name()] = true
		}
	}
	for _, name := range t.pkg.Scope().Names() {
		obj := t.pkg.Scope().Lookup(name)
		delete(t.used, name)
		t.name(obj)
	}
	t.findReads(f)
	ast.Inspect(f, func(n ast.Node) bool {
		mark := func(e ast.Expr) {
			for {
				switch x := unparen(e).(type) {
				case *ast.Ident:
					if o := t.obj(x); o != nil {
						t.assigned[o] = true
					}
					return
				case *ast.SelectorExpr:
					if s := t.info.Selections[x]; s != nil && crosses(s) {
						return // see findPointers
					}
					e = x.X
				case *ast.IndexExpr:
					if _, ok := t.info.TypeOf(x.X).Underlying().(*types.Array); ok && !t.loose {
						e = x.X
						continue
					}
					if id, ok := unparen(x.X).(*ast.Ident); ok {
						o := t.obj(id)
						t.elems[o] = true
						if v, ok := o.(*types.Var); ok && !t.loose && v.Parent() == t.pkg.Scope() {
							t.assigned[o] = true
						}
					}
					return // the variable keeps its slice or map
				default:
					return
				}
			}
		}
		if !t.loose {
			t.nilChan(n)
		}
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, l := range n.Lhs {
				if id, ok := l.(*ast.Ident); n.Tok != token.DEFINE || !ok || t.info.Defs[id] == nil {
					mark(l)
				}
			}
		case *ast.IncDecStmt:
			mark(n.X)
		case *ast.RangeStmt:
			if n.Tok == token.ASSIGN {
				mark(n.Key)
				if n.Value != nil {
					mark(n.Value)
				}
			}
		case *ast.UnaryExpr:
			_, lit := unparen(n.X).(*ast.CompositeLit)
			_, id := unparen(n.X).(*ast.Ident)
			if n.Op == token.AND && (t.loose || !lit && !id) {
				t.address(n)
			}
		case *ast.CallExpr:
			if b := t.isBuiltin(n.Fun); (b == "delete" || b == "clear") && len(n.Args) > 0 {
				if t.loose {
					mark(n.Args[0])
				} else { // Go's caller sees it, like a write to an element
					mark(&ast.IndexExpr{X: unparen(n.Args[0])})
				}
			}
			if t.isBuiltin(n.Fun) == "copy" { // it writes elements
				dst := unparen(n.Args[0])
				if s, ok := dst.(*ast.SliceExpr); ok {
					dst = s.X
				}
				mark(&ast.IndexExpr{X: dst})
			}
		}
		return true
	})
	if t.loose {
		t.looseVars(f)
	} else {
		t.findPointers(f)
		t.packageVars(f)
		t.findScoped(f)
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			t.genDecl(d, true)
		case *ast.FuncDecl:
			t.funcDecl(d)
		}
	}
	if !t.hasMain && t.pkg.Scope().Lookup("main") == nil { // a file that Go only compiles
		t.line("func main() {")
		if !t.loose {
			t.fn, t.depth = &funcCtx{results: types.NewTuple()}, t.depth+1
			done := t.out
			t.out = strings.Builder{}
			t.mainVars()
			t.useVars()
			text := t.out.String()
			t.out = done
			t.out.WriteString(text)
			t.depth--
		}
		t.line("}")
	}
	var b strings.Builder
	b.WriteString(t.types.String())
	names := make([]string, 0, len(t.helpers))
	for n := range t.helpers {
		names = append(names, n)
	}
	sort.Strings(names)
	b.WriteString(t.out.String())
	for _, n := range names {
		b.WriteString("\n" + t.helpers[n] + "\n")
	}
	return b.String()
}

// packageVars finds the variables of the package. Aion has none: they become variables of main, made in
// the order in which Go sets them, and each function that uses one, or calls such a function, gets it.
func (t *translator) packageVars(f *ast.File) {
	calls := map[types.Object]map[types.Object]bool{}
	var methods []*types.Func
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.VAR {
			t.vars = append(t.vars, g)
		}
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if fd.Recv == nil && fd.Name.Name == "main" {
			ast.Inspect(fd, func(n ast.Node) bool {
				if o, ok := t.useOf(n).(*types.Func); ok {
					t.usesSeed(o)
				}
				return true
			})
			continue
		}
		fn := t.info.Defs[fd.Name].(*types.Func)
		if fd.Recv == nil && fd.Name.Name == "init" {
			t.inits = append(t.inits, fn)
			t.names[fn] = "go_init" + strconv.Itoa(len(t.inits))
		}
		if fd.Recv != nil {
			methods = append(methods, fn)
		}
		t.needs[fn], calls[fn] = map[*types.Var]bool{}, map[types.Object]bool{}
		ast.Inspect(fd, func(n ast.Node) bool {
			switch o := t.useOf(n).(type) {
			case *types.Var:
				if o.Parent() == t.pkg.Scope() {
					t.needs[fn][o] = t.needs[fn][o] || t.assigned[o] && t.writes(fd, o)
				}
			case *types.Func:
				if t.usesSeed(o) {
					t.needs[fn][t.seed] = true
				}
				calls[fn][o.Origin()] = true
			}
			return true
		})
	}
	for more := true; more; {
		more = false
		for fn, cs := range calls {
			for c := range cs {
				for v, w := range t.needs[c] {
					if old, ok := t.needs[fn][v]; !ok || w && !old {
						t.needs[fn][v], more = w || old, true
					}
				}
			}
		}
	}
	for _, m := range methods {
		if len(t.needs[m]) > 0 && t.inInterface(m.Name()) {
			t.no(f, "package variable in a method of an interface")
		}
	}
}

func (t *translator) useOf(n ast.Node) types.Object {
	if id, ok := n.(*ast.Ident); ok {
		return t.info.Uses[id]
	}
	return nil
}

// writes reports whether fd gives v, or a part of it, a new value.
func (t *translator) writes(fd ast.Node, v *types.Var) bool {
	found := false
	target := func(e ast.Expr) {
		for {
			switch x := unparen(e).(type) {
			case *ast.Ident:
				found = found || t.obj(x) == v
				return
			case *ast.SelectorExpr:
				e = x.X
			case *ast.IndexExpr:
				e = x.X
			case *ast.SliceExpr: // of copy
				e = x.X
			case *ast.StarExpr:
				e = x.X
			case *ast.UnaryExpr:
				e = x.X
			default:
				return
			}
		}
	}
	ast.Inspect(fd, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, l := range n.Lhs {
				target(l)
			}
		case *ast.IncDecStmt:
			target(n.X)
		case *ast.RangeStmt:
			if n.Tok == token.ASSIGN {
				target(n.Key)
				if n.Value != nil {
					target(n.Value)
				}
			}
		case *ast.CallExpr:
			if b := t.isBuiltin(n.Fun); b == "delete" || b == "copy" || b == "clear" {
				target(n.Args[0])
			}
			for _, p := range t.mutPlaces(n) {
				target(p)
			}
		}
		return true
	})
	return found
}

// inInterface reports whether an interface of the package has a method with this name.
func (t *translator) inInterface(name string) bool {
	for _, o := range t.info.Defs {
		if tn, ok := o.(*types.TypeName); ok {
			if it, ok := tn.Type().Underlying().(*types.Interface); ok {
				for i := 0; i < it.NumMethods(); i++ {
					if it.Method(i).Name() == name {
						return true
					}
				}
			}
		}
	}
	return false
}

// needed lists the package variables that fn gets, those it only reads first.
func (t *translator) needed(fn types.Object) []*types.Var {
	var vs []*types.Var
	for v := range t.needs[fn] {
		vs = append(vs, v)
	}
	sort.Slice(vs, func(i, j int) bool {
		if a, b := t.needs[fn][vs[i]], t.needs[fn][vs[j]]; a != b {
			return b
		}
		return vs[i].Pos() < vs[j].Pos()
	})
	return vs
}

func (t *translator) varParams(n ast.Node, fn types.Object) string {
	var out []string
	for _, v := range t.needed(fn) {
		mut := ""
		if t.needs[fn][v] {
			mut = "mut "
		}
		out = append(out, mut+t.name(v)+" "+t.varType(n, v))
	}
	return strings.Join(out, ", ")
}

// varArgs are the arguments for varParams.
func (t *translator) varArgs(fn types.Object) string {
	var out []string
	for _, v := range t.needed(fn) {
		if t.needs[fn][v] {
			out = append(out, "mut "+t.name(v))
		} else {
			out = append(out, t.name(v))
		}
	}
	return strings.Join(out, ", ")
}

// withVars adds the package variables that fn needs to the arguments of a call. Aion does not take x and `mut x` together.
func (t *translator) withVars(c *ast.CallExpr, fn types.Object, args string) string {
	extra := t.varArgs(fn)
	if extra == "" {
		return args
	}
	for _, a := range c.Args {
		ast.Inspect(a, func(n ast.Node) bool {
			if v, ok := t.useOf(n).(*types.Var); ok && t.needs[fn][v] {
				t.no(c, "package variable given to a function that writes it")
			}
			return true
		})
	}
	return strings.TrimPrefix(args+", "+extra, ", ")
}

// mainVars writes the package variables at the top of main.
func (t *translator) mainVars() {
	if t.seed != nil {
		t.line("var %s u64 = 88172645463325252", t.name(t.seed))
	}
	for _, g := range t.vars { // those without a value first: a later value may read them
		for _, s := range g.Specs {
			if s := s.(*ast.ValueSpec); len(s.Values) == 0 {
				t.varSpec(s)
			}
		}
	}
	for _, in := range t.info.InitOrder {
		ids := make([]ast.Expr, len(in.Lhs))
		for i, v := range in.Lhs {
			id := ast.NewIdent(v.Name())
			id.NamePos = v.Pos()
			t.info.Defs[id] = v
			ids[i] = id
		}
		if len(ids) == 1 {
			t.declare(ids[0].(*ast.Ident), t.expr(in.Rhs))
		} else {
			t.multi(ids[0], ids, in.Rhs, true)
		}
	}
	for _, fn := range t.inits {
		t.line("%s(%s)", t.name(fn), t.varArgs(fn))
	}
	t.varsEnd = t.out.Len()
}

// useVars uses the package variables that main has and only other functions, which it never calls, read.
func (t *translator) useVars() {
	text, uses := t.out.String(), ""
	for _, v := range t.info.InitOrder {
		for _, l := range v.Lhs {
			uses += t.useVar(l, text)
		}
	}
	for _, g := range t.vars {
		for _, s := range g.Specs {
			for _, id := range s.(*ast.ValueSpec).Names {
				if len(s.(*ast.ValueSpec).Values) == 0 {
					uses += t.useVar(t.info.Defs[id], text)
				}
			}
		}
	}
	t.out.Reset()
	t.out.WriteString(text[:t.varsEnd] + uses + text[t.varsEnd:])
}

func (t *translator) useVar(v types.Object, text string) string {
	if v == nil || v.Name() == "_" || len(regexp.MustCompile(`(^|[^.\w])`+t.name(v)+`\b`).FindAllString(text, 2)) > 1 {
		return ""
	}
	return strings.Repeat("    ", t.depth) + "_ = " + t.name(v) + "\n"
}

// findReads fills t.reads. `x = 1` does not read x, and a constant such as `len("a")` reads nothing.
func (t *translator) findReads(f *ast.File) {
	targets := map[*ast.Ident]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if e, ok := n.(ast.Expr); ok && t.info.Types[e].Value != nil && !t.loose {
			return false
		}
		var lhs []ast.Expr
		switch s := n.(type) {
		case *ast.AssignStmt:
			if s.Tok == token.ASSIGN {
				lhs = s.Lhs
			}
		case *ast.RangeStmt:
			lhs = []ast.Expr{s.Key, s.Value}
		case *ast.Ident:
			if o := t.info.Uses[s]; o != nil && !targets[s] {
				t.reads[o] = true
			}
		}
		for _, l := range lhs {
			if l == nil {
				continue
			}
			if id, ok := unparen(l).(*ast.Ident); ok {
				targets[id] = true
			}
		}
		return true
	})
}

// keep writes `_ = x` for a variable that nothing reads: Go allows that for a package variable
// and a named result, Aion for none.
func (t *translator) keep(o types.Object) {
	if !t.reads[o] && !t.unread {
		t.line("_ = %s", t.name(o))
	}
}

func (t *translator) obj(id *ast.Ident) types.Object {
	if o := t.info.Defs[id]; o != nil {
		return o
	}
	return t.info.Uses[id]
}

func (t *translator) genDecl(d *ast.GenDecl, top bool) {
	if t.loose {
		t.looseDecl(d, top)
		return
	}
	for i, s := range d.Specs {
		switch s := s.(type) {
		case *ast.TypeSpec:
			t.typeSpec(s, top)
		case *ast.ValueSpec:
			if d.Tok == token.CONST {
				// go/types reads a repeated line again and forgets what its names meant first
				next, _ := d.Specs[min(i+1, len(d.Specs)-1)].(*ast.ValueSpec)
				t.constSpec(s, len(next.Values) > 0)
				continue
			}
			if top {
				continue // see packageVars
			}
			t.varSpec(s)
		}
	}
}

// constSpec writes each constant with the value Go computed: iota and repeated lines are gone.
func (t *translator) constSpec(s *ast.ValueSpec, keep bool) {
	for i, id := range s.Names {
		if id.Name == "_" {
			continue
		}
		c := t.info.Defs[id].(*types.Const)
		if k := c.Val().Kind(); k == constant.Complex || k == constant.Int && !fitsI64(c.Val()) || k == constant.Float && tooLarge(c.Val()) {
			continue // every use is written as its value
		}
		ty, val := "", t.constant(s, c.Val(), c.Type())
		if strings.HasPrefix(val, "bytes_to_str(") {
			continue // the same: a constant of Aion cannot be a call
		}
		if b, ok := c.Type().Underlying().(*types.Basic); ok && b.Info()&types.IsUntyped == 0 || c.Val().Kind() == constant.Float {
			ty = " " + t.typ(s, c.Type())
		} else if keep && i < len(s.Values) && len(s.Values) == len(s.Names) && !usesIota(s.Values[i]) {
			val = t.expr(s.Values[i])
		}
		t.line("const %s%s = %s", t.name(c), ty, val)
	}
}

func tooLarge(v constant.Value) bool {
	f, _ := constant.Float64Val(v)
	return math.IsInf(f, 0)
}

func usesIota(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		found = found || ok && id.Name == "iota"
		return true
	})
	return found
}

func (t *translator) constant(n ast.Node, v constant.Value, ty types.Type) string {
	b, _ := ty.Underlying().(*types.Basic)
	switch v.Kind() {
	case constant.Bool:
		return v.String()
	case constant.String:
		return t.str(n, constant.StringVal(v))
	case constant.Int:
		if b != nil && b.Info()&types.IsFloat != 0 && b.Info()&types.IsUntyped == 0 {
			return t.float(n, v)
		}
		return v.ExactString()
	case constant.Float:
		if iv := constant.ToInt(v); iv.Kind() == constant.Int && b != nil && b.Info()&types.IsInteger != 0 {
			return iv.ExactString()
		}
		return t.float(n, v)
	}
	return t.no(n, "complex number")
}

func (t *translator) float(n ast.Node, v constant.Value) string {
	f, _ := constant.Float64Val(v)
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if strings.Contains(s, "Inf") {
		return t.no(n, "number too large for a float64")
	}
	if !strings.ContainsAny(s, ".e") {
		s += ".0"
	}
	return s
}

func (t *translator) str(n ast.Node, s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '"' || r == '\\':
			b.WriteString(`\` + string(r))
		case r < 32 || r == 127 || r == 0xFFFD:
			if t.loose || len(s) > 64 {
				return t.no(n, "string with a byte that has no escape")
			}
			return "bytes_to_str([]u8{" + strings.Trim(strings.ReplaceAll(fmt.Sprint([]byte(s)), " ", ", "), "[]") + "})"
		default:
			b.WriteRune(r)
		}
	}
	return b.String() + `"`
}

func (t *translator) typeSpec(s *ast.TypeSpec, top bool) {
	obj := t.info.Defs[s.Name]
	params := ""
	if nt, ok := obj.Type().(*types.Named); ok && nt.TypeParams().Len() > 0 {
		if t.loose {
			t.no(s, "generics")
		}
		params = t.typeParams(nt.TypeParams())
	}
	if s.Assign.IsValid() {
		return // an alias is written as the type it stands for
	}
	if s.Name.Name == "_" {
		return
	}
	var b strings.Builder
	switch u := obj.Type().Underlying().(type) {
	case *types.Struct:
		if !top && t.fn != nil && t.fn.generic {
			t.no(s, "type declared in a generic function")
		}
		fmt.Fprintf(&b, "type %s%s struct {\n", t.name(obj), params)
		t.fields(&b, s, u)
	case *types.Interface:
		if !t.loose && (!u.IsMethodSet() || params != "") {
			return // a limit for type parameters; typ refuses other uses
		}
		if u.NumMethods() == 0 || !u.IsMethodSet() {
			t.no(s, "empty or constraint interface")
		}
		fmt.Fprintf(&b, "type %s interface {\n", t.name(obj))
		for i := 0; i < u.NumMethods(); i++ {
			m := u.Method(i)
			sig := m.Type().(*types.Signature)
			var ps []string
			for j := 0; j < sig.Params().Len(); j++ {
				ps = append(ps, fmt.Sprintf("p%d %s", j, t.typ(s, sig.Params().At(j).Type())))
			}
			fmt.Fprintf(&b, "    %s(%s) %s\n", t.method(m), strings.Join(ps, ", "), t.resultType(s, sig.Results()))
		}
	default:
		return // see typ: the name is replaced by the type under it
	}
	b.WriteString("}\n")
	t.types.WriteString(b.String())
}

func (t *translator) method(m types.Object) string { return m.Name() }

// plainMethod reports whether fn is a method of a type such as `type T int`. Aion has no such type,
// so T is written as i64 and its methods become functions, unless an interface may call them.
func (t *translator) plainMethod(n ast.Node, fn *types.Func) bool {
	ty := fn.Type().(*types.Signature).Recv().Type()
	if e := ptrElem(ty); e != nil {
		ty = e
	}
	switch ty.Underlying().(type) {
	case *types.Struct, *types.Interface:
		return false
	}
	if t.inInterface(fn.Name()) {
		t.no(n, "interface with a named basic type in it")
	}
	return true
}

func (t *translator) plainName(fn *types.Func) string {
	fn = fn.Origin()
	n, ok := t.names[fn]
	if !ok {
		ty := fn.Type().(*types.Signature).Recv().Type()
		if e := ptrElem(ty); e != nil {
			ty = e
		}
		n = "go_" + ty.(*types.Named).Obj().Name() + "_" + fn.Name()
		if !ascii(n) {
			n = "go_method" + strconv.Itoa(len(t.names))
		}
		t.names[fn] = n
	}
	return n
}

func (t *translator) funcDecl(d *ast.FuncDecl) {
	if t.loose && d.Type.TypeParams != nil {
		t.no(d, "generics")
	}
	if d.Body == nil {
		t.no(d, "function without a body")
	}
	if t.loose {
		t.looseFunc(d)
		return
	}
	obj := t.info.Defs[d.Name].(*types.Func)
	sig := obj.Type().(*types.Signature)
	name, recv, first := "", "", ""
	if d.Recv != nil {
		r := t.temp()
		if len(d.Recv.List[0].Names) > 0 && d.Recv.List[0].Names[0].Name != "_" {
			o := t.info.Defs[d.Recv.List[0].Names[0]]
			if t.assigned[o] {
				t.no(d, "receiver that is assigned")
			}
			r = t.name(o)
		}
		rt := sig.Recv().Type()
		if t.byValue[sig.Recv()] {
			t.typ(d, rt)
			rt = ptrElem(rt)
		}
		if recv = r + " "; t.through[sig.Recv()] {
			recv += "mut "
		}
		recv += t.typ(d, rt)
		if name = t.method(obj); t.plainMethod(d, obj) {
			if t.through[sig.Recv()] {
				recv = "mut " + r + " " + t.typ(d, rt)
			}
			name, first, recv = t.plainName(obj)+t.typeParams(sig.RecvTypeParams()), recv, ""
		} else {
			recv = "(" + recv + ") "
		}
	} else {
		if d.Name.Name == "_" {
			return
		}
		name = t.name(obj) + t.typeParams(sig.TypeParams())
	}
	params, body := t.funcParts(d, d.Type, sig, d.Body)
	if first != "" {
		params = strings.TrimSuffix(first+", "+params, ", ")
	}
	if vs := t.varParams(d, obj); vs != "" {
		params = strings.TrimPrefix(params+", "+vs, ", ")
	}
	t.line("func %s%s(%s) %s{", recv, name, params, spaced(t.resultType(d, sig.Results())))
	t.out.WriteString(body)
	t.line("}")
}

func spaced(s string) string {
	if s != "" {
		return s + " "
	}
	return s
}

// funcParts writes parameters and body. A parameter that the body changes is copied first.
func (t *translator) funcParts(n ast.Node, ft *ast.FuncType, sig *types.Signature, body *ast.BlockStmt) (string, string) {
	if t.loose && sig.Variadic() {
		t.no(n, "variadic function")
	}
	saved, savedLoops, savedFn, savedDepth := t.out, t.loops, t.fn, t.depth
	defer func(old []*frame) { t.frames = old }(t.frames)
	t.frames = nil
	t.out, t.loops, t.fn, t.depth = strings.Builder{}, nil, &funcCtx{results: sig.Results()}, t.depth+1
	t.fn.generic = sig.TypeParams().Len() > 0 || sig.RecvTypeParams().Len() > 0 || savedFn != nil && savedFn.generic
	ast.Inspect(body, func(m ast.Node) bool {
		if _, lit := m.(*ast.FuncLit); lit {
			return false
		}
		_, def := m.(*ast.DeferStmt)
		t.fn.hasDef = t.fn.hasDef || def
		return true
	})
	var ps []string
	for _, f := range ft.Params.List {
		ty := t.typ(f, t.info.TypeOf(f.Type))
		if len(f.Names) == 0 {
			ps = append(ps, t.temp()+" "+ty)
		}
		for _, id := range f.Names {
			if id.Name == "_" {
				ps = append(ps, t.temp()+" "+ty)
				continue
			}
			o := t.info.Defs[id]
			name, ty := t.name(o), ty
			if t.scoped[o] {
				ty = "scoped " + ty
			}
			if t.through[o] {
				if t.assigned[o] {
					t.no(f, "pointer parameter that is assigned and written through")
				}
				name = "mut " + name
			} else if t.assigned[o] || t.boxed[o] {
				if _, array := o.Type().Underlying().(*types.Array); t.elems[o] && !array { // a copy would hide that Go's caller sees the write
					t.no(f, "parameter that gets a new slice and new elements")
				}
				in := t.temp()
				if t.boxed[o] {
					t.line("var %s %s = %s", name, t.varType(f, o), t.fresh(f, o.Type(), in))
				} else {
					t.line("var %s %s = %s", name, ty, in)
				}
				t.keep(o)
				name = in
			}
			ps = append(ps, name+" "+ty)
		}
	}
	if ft.Results != nil {
		for _, f := range ft.Results.List {
			for _, id := range f.Names {
				if t.fn.hasDef {
					if t.loose || id.Name == "_" {
						t.no(f, "named result and defer")
					}
					t.fn.late, t.fn.namedIds = true, append(t.fn.namedIds, id)
				}
				name := t.temp()
				if id.Name != "_" {
					name = t.name(t.info.Defs[id])
				}
				ty := t.info.TypeOf(f.Type)
				t.fn.named = append(t.fn.named, name)
				t.line("var %s %s = %s", name, t.typ(f, ty), t.zero(f, ty))
				if !bareReturn(body) && (id.Name == "_" || !t.reads[t.info.Defs[id]]) {
					t.line("_ = %s", name)
				}
			}
		}
	}
	if d, ok := n.(*ast.FuncDecl); ok && d.Recv == nil && d.Name.Name == "main" {
		t.mainVars()
	}
	if t.fn.late {
		t.line("func() {")
		t.block(body.List)
		t.line("}()")
		t.line("return %s", strings.Join(t.fn.named, ", "))
	} else {
		t.stmts(body.List)
	}
	if d, ok := n.(*ast.FuncDecl); ok && d.Recv == nil && d.Name.Name == "main" {
		t.useVars()
	}
	if sig.Results().Len() > 0 && !t.fn.late {
		if k := len(body.List); k == 0 || !isReturn(body.List[k-1]) {
			t.line(`assert(false, "unreachable")`) // Go sees that the end is not reached, Aion may not
		}
	}
	text := t.out.String()
	t.out, t.loops, t.fn, t.depth = saved, savedLoops, savedFn, savedDepth
	return strings.Join(ps, ", "), text
}

// bareReturn reports whether body has a `return` that gives the named results.
func bareReturn(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if _, lit := n.(*ast.FuncLit); lit {
			return false
		}
		r, ok := n.(*ast.ReturnStmt)
		found = found || ok && len(r.Results) == 0
		return !found
	})
	return found
}

func isReturn(s ast.Stmt) bool { _, ok := s.(*ast.ReturnStmt); return ok }
