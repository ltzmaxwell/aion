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
		Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}})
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
		assigned: map[types.Object]bool{}, reads: map[types.Object]bool{}, elems: map[types.Object]bool{}, open: map[types.Type]bool{}}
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
	vars     []*ast.GenDecl // variables of the package
	varsIn   *ast.FuncDecl  // loose: the function that gets them
	hasMain  bool           // loose: main is written already
	loops    []func()       // what `continue` runs first in each open loop
}

type funcCtx struct {
	results *types.Tuple
	named   []string // named results
	hasDef  bool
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
	if n, ok := t.names[obj]; ok {
		return n
	}
	base := obj.Name()
	if obj.Pkg() == t.pkg && obj.Parent() == t.pkg.Scope() && base == "main" {
		t.names[obj] = "main"
		return "main"
	}
	n := base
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
		if ty.TypeArgs().Len() > 0 {
			return t.no(n, "generics")
		}
		if ty.Obj().Pkg() == nil {
			return t.no(n, "type "+ty.Obj().Name()+" of Go")
		}
		if ty.Obj().Pkg() != t.pkg {
			return t.no(n, "type "+ty.String())
		}
		switch u := ty.Underlying().(type) {
		case *types.Struct, *types.Interface:
			return t.name(ty.Obj())
		default: // `type T int` has no Aion form; without methods T and int act the same
			if t.loose {
				return t.no(n, "named type that is not a struct or interface")
			}
			if ty.NumMethods() > 0 {
				return t.no(n, "methods on a named basic type")
			}
			if t.open[ty] {
				return t.no(n, "type that contains itself")
			}
			t.open[ty] = true
			defer delete(t.open, ty)
			return t.typ(n, u)
		}
	case *types.Signature:
		if ty.Variadic() {
			return t.no(n, "variadic function")
		}
		var ps []string
		for i := 0; i < ty.Params().Len(); i++ {
			ps = append(ps, t.typ(n, ty.Params().At(i).Type()))
		}
		return strings.TrimSpace("func(" + strings.Join(ps, ", ") + ") " + t.resultType(n, ty.Results()))
	case *types.Struct:
		return t.no(n, "struct type without a name")
	case *types.Array:
		return t.no(n, "array")
	case *types.Pointer:
		return t.no(n, "pointer")
	case *types.Chan:
		return t.no(n, "channel")
	case *types.Interface:
		return t.no(n, "interface without a name")
	case *types.TypeParam:
		return t.no(n, "generics")
	}
	return t.no(n, fmt.Sprintf("type %T", ty))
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
		return t.typ(n, ty) + "{}"
	case *types.Slice, *types.Signature, *types.Interface:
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
					e = x.X
				case *ast.IndexExpr:
					if id, ok := unparen(x.X).(*ast.Ident); ok {
						t.elems[t.obj(id)] = true
					}
					return // the variable keeps its slice or map
				default:
					return
				}
			}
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
			if n.Op == token.AND {
				t.no(n, "pointer")
			}
		case *ast.CallExpr:
			if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "delete" && len(n.Args) == 2 {
				mark(n.Args[0])
			}
		}
		return true
	})
	if t.loose {
		t.looseVars(f)
	} else {
		t.packageVars(f)
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			t.genDecl(d, true)
		case *ast.FuncDecl:
			t.funcDecl(d)
		}
	}
	if t.loose && !t.hasMain && t.pkg.Scope().Lookup("main") == nil {
		t.line("func main() {\n}")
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

// packageVars finds the variables of the package. Aion has none, so one that only main uses
// becomes a variable of main, made in the order in which Go sets them.
func (t *translator) packageVars(f *ast.File) {
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.VAR {
			t.vars = append(t.vars, g)
		}
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Recv == nil && fd.Name.Name == "main" {
			continue
		}
		ast.Inspect(fd, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				if v, ok := t.info.Uses[id].(*types.Var); ok && v.Parent() == t.pkg.Scope() {
					t.no(n, "package variable")
				}
			}
			return true
		})
	}
}

// mainVars writes the package variables at the top of main.
func (t *translator) mainVars() {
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
			t.typeSpec(s)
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
			return t.no(n, "string with a byte that has no escape")
		default:
			b.WriteRune(r)
		}
	}
	return b.String() + `"`
}

func (t *translator) typeSpec(s *ast.TypeSpec) {
	if s.TypeParams != nil {
		t.no(s, "generics")
	}
	obj := t.info.Defs[s.Name]
	if s.Assign.IsValid() {
		return // an alias is written as the type it stands for
	}
	if s.Name.Name == "_" {
		return
	}
	var b strings.Builder
	switch u := obj.Type().Underlying().(type) {
	case *types.Struct:
		fmt.Fprintf(&b, "type %s struct {\n", t.name(obj))
		for i := 0; i < u.NumFields(); i++ {
			f := u.Field(i)
			if f.Embedded() {
				t.no(s, "embedded field")
			}
			if f.Name() == "_" {
				t.no(s, "field named _")
			}
			fmt.Fprintf(&b, "    %s %s\n", t.name(f), t.typ(s, f.Type()))
		}
	case *types.Interface:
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

func (t *translator) funcDecl(d *ast.FuncDecl) {
	if d.Type.TypeParams != nil {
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
	name, recv := "", ""
	if d.Recv != nil {
		if _, ptr := sig.Recv().Type().(*types.Pointer); ptr {
			t.no(d, "pointer")
		}
		r := t.temp()
		if len(d.Recv.List[0].Names) > 0 && d.Recv.List[0].Names[0].Name != "_" {
			o := t.info.Defs[d.Recv.List[0].Names[0]]
			if t.assigned[o] {
				t.no(d, "receiver that is assigned")
			}
			r = t.name(o)
		}
		recv = "(" + r + " " + t.typ(d, sig.Recv().Type()) + ") "
		name = t.method(obj)
	} else {
		if d.Name.Name == "init" {
			t.no(d, "func init")
		}
		if d.Name.Name == "_" {
			return
		}
		name = t.name(obj)
	}
	params, body := t.funcParts(d, d.Type, sig, d.Body)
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
	if sig.Variadic() {
		t.no(n, "variadic function")
	}
	saved, savedLoops, savedFn, savedDepth := t.out, t.loops, t.fn, t.depth
	t.out, t.loops, t.fn, t.depth = strings.Builder{}, nil, &funcCtx{results: sig.Results()}, t.depth+1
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
			name := t.name(o)
			if t.assigned[o] {
				if t.elems[o] { // a copy would hide that Go's caller sees the write
					t.no(f, "parameter that gets a new slice and new elements")
				}
				in := t.temp()
				t.line("var %s %s = %s", name, ty, in)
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
					t.no(f, "named result and defer")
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
	t.stmts(body.List)
	if sig.Results().Len() > 0 {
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
