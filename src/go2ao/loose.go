package go2ao

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"
)

// A program with a mistake is written as it stands: types come from the source text, since the
// checker may not know them, and nothing is added or cast that would repair the mistake.

func bad(ty types.Type) bool {
	if ty == nil {
		return true
	}
	b, ok := ty.Underlying().(*types.Basic)
	return ok && b.Kind() == types.Invalid
}

// looseType writes a type from the source text. A name that Go does not know stays.
func (t *translator) looseType(e ast.Expr) string {
	switch e := unparen(e).(type) {
	case *ast.Ident:
		tn, ok := t.info.Uses[e].(*types.TypeName)
		if ok && !bad(tn.Type()) {
			return t.typ(e, tn.Type())
		}
		if ok && tn.Pkg() == t.pkg {
			return t.name(tn)
		}
		if t.info.Uses[e] != nil {
			return t.ident(e)
		}
		return t.plain(e)
	case *ast.ArrayType:
		if e.Len != nil {
			return t.no(e, "array")
		}
		return "[]" + t.looseType(e.Elt)
	case *ast.MapType:
		return "Map[" + t.looseType(e.Key) + ", " + t.looseType(e.Value) + "]"
	case *ast.FuncType:
		if e.TypeParams != nil {
			return t.no(e, "generics")
		}
		var ps []string
		for _, f := range e.Params.List {
			if len(f.Names) > 0 {
				t.no(e, "function type with names for its parameters")
			}
			for i := 0; i < max(1, len(f.Names)); i++ {
				ps = append(ps, t.looseType(f.Type))
			}
		}
		return strings.TrimSpace("func(" + strings.Join(ps, ", ") + ") " + t.looseResults(e))
	case *ast.Ellipsis:
		return t.no(e, "variadic function")
	case *ast.StarExpr:
		return t.no(e, "pointer")
	case *ast.ChanType:
		return t.no(e, "channel")
	case *ast.StructType:
		return t.no(e, "struct type without a name")
	case *ast.InterfaceType:
		return t.no(e, "interface without a name")
	case *ast.IndexExpr, *ast.IndexListExpr:
		return t.no(e, "generics")
	case *ast.SelectorExpr:
		return t.no(e, "type of a package")
	}
	return t.no(e, "a mistake that go2ao has no spelling for")
}

func (t *translator) looseResults(ft *ast.FuncType) string {
	var rs []string
	if ft.Results != nil {
		for _, f := range ft.Results.List {
			if len(f.Names) > 0 {
				t.no(f, "named result")
			}
			rs = append(rs, t.looseType(f.Type))
		}
	}
	if len(rs) > 1 {
		return "(" + strings.Join(rs, ", ") + ")"
	}
	return strings.Join(rs, "")
}

// plain is a name that has no meaning in Go's eyes, such as one that is not declared.
func (t *translator) plain(id *ast.Ident) string {
	if reserved[id.Name] || !ascii(id.Name) {
		return t.no(id, "a name that means something else in Aion")
	}
	return id.Name
}

// def is the name of a declaration. Go forgets the second of two equal ones, so its name stays.
func (t *translator) def(id *ast.Ident) string {
	if o := t.info.Defs[id]; o != nil {
		return t.name(o)
	}
	return t.plain(id)
}

// keepName is keep where Go may not know the variable.
func (t *translator) keepName(id *ast.Ident) {
	if o := t.info.Defs[id]; o != nil {
		t.keep(o)
	} else if !t.unread {
		t.line("_ = %s", t.plain(id))
	}
}

// looseVars gives the variables of the package to the one function that uses them, else to main.
func (t *translator) looseVars(f *ast.File) {
	user := map[*ast.FuncDecl]bool{}
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.VAR {
			t.vars = append(t.vars, g)
		}
		if fd, ok := d.(*ast.FuncDecl); ok {
			ast.Inspect(fd, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					if v, ok := t.info.Uses[id].(*types.Var); ok && v.Parent() == t.pkg.Scope() {
						user[fd] = true
					}
				}
				return true
			})
		}
	}
	if len(t.vars) > 0 && len(user) > 1 {
		t.no(t.vars[0], "package variable")
	}
	for fd := range user {
		t.varsIn = fd
	}
	if len(t.vars) == 0 || t.varsIn != nil {
		return
	}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "main" {
			t.varsIn = fd
			return
		}
	}
	t.varsIn = &ast.FuncDecl{Name: ast.NewIdent("main"), Type: &ast.FuncType{Params: &ast.FieldList{}}, Body: &ast.BlockStmt{}}
	t.looseFunc(t.varsIn)
	t.hasMain = true
}

func (t *translator) looseDecl(d *ast.GenDecl, top bool) {
	for _, s := range d.Specs {
		switch s := s.(type) {
		case *ast.TypeSpec:
			t.looseTypeSpec(s)
		case *ast.ValueSpec:
			if d.Tok == token.CONST {
				t.looseConst(s)
			} else if !top {
				t.looseVar(s)
			}
		}
	}
}

func (t *translator) looseTypeSpec(s *ast.TypeSpec) {
	if s.TypeParams != nil {
		t.no(s, "generics")
	}
	if s.Assign.IsValid() {
		if bad(t.info.TypeOf(s.Type)) {
			t.no(s, "alias")
		}
		return // written as the type it stands for
	}
	var b strings.Builder
	switch u := s.Type.(type) {
	case *ast.StructType:
		b.WriteString("type " + t.def(s.Name) + " struct {\n")
		for _, f := range u.Fields.List {
			if len(f.Names) == 0 {
				t.no(s, "embedded field")
			}
			for _, id := range f.Names {
				if id.Name == "_" {
					t.no(s, "field named _")
				}
				b.WriteString("    " + t.def(id) + " " + t.looseType(f.Type) + "\n")
			}
		}
	case *ast.InterfaceType:
		if len(u.Methods.List) == 0 {
			t.no(s, "empty or constraint interface")
		}
		b.WriteString("type " + t.def(s.Name) + " interface {\n")
		for _, m := range u.Methods.List {
			ft, ok := m.Type.(*ast.FuncType)
			if !ok || len(m.Names) != 1 {
				t.no(s, "empty or constraint interface")
			}
			b.WriteString("    " + m.Names[0].Name + "(" + t.looseParams(ft) + ") " + t.looseResults(ft) + "\n")
		}
	default:
		t.no(s, "named type that is not a struct or interface")
	}
	t.types.WriteString(b.String() + "}\n")
}

func (t *translator) looseParams(ft *ast.FuncType) string {
	var ps []string
	for _, f := range ft.Params.List {
		ty := t.looseType(f.Type)
		if len(f.Names) == 0 {
			ps = append(ps, t.temp()+" "+ty)
		}
		for _, id := range f.Names {
			if id.Name == "_" {
				ps = append(ps, t.temp()+" "+ty)
			} else {
				ps = append(ps, t.def(id)+" "+ty)
			}
		}
	}
	return strings.Join(ps, ", ")
}

func (t *translator) looseConst(s *ast.ValueSpec) {
	if len(s.Values) != len(s.Names) {
		t.no(s, "constants without values of their own")
	}
	for i, id := range s.Names {
		if usesIota(s.Values[i]) {
			t.no(s, "iota")
		}
		ty, name := "", ""
		if id.Name == "_" {
			name = t.temp()
		} else {
			name = t.def(id)
		}
		if s.Type != nil {
			ty = " " + t.looseType(s.Type)
		}
		t.line("const %s%s = %s", name, ty, t.expr(s.Values[i]))
	}
}

func (t *translator) looseVar(s *ast.ValueSpec) {
	if len(s.Values) > 0 && len(s.Values) != len(s.Names) || len(s.Names) > 1 && len(s.Values) > 0 {
		if len(s.Values) != 1 || s.Type != nil {
			t.no(s, "several variables in one line")
		}
		t.looseSeveral(s, s.Names, s.Values[0])
		return
	}
	for i, id := range s.Names {
		ty, val := "", ""
		if s.Type != nil {
			ty = " " + t.looseType(s.Type)
		}
		if len(s.Values) > 0 {
			val = t.expr(s.Values[i])
		} else if g := t.info.TypeOf(s.Type); !bad(g) {
			val = t.zero(s, g)
		} else {
			val = "nil"
		}
		if id.Name == "_" {
			if ty == "" {
				t.line("_ = %s", val)
			} else {
				t.line("var _%s = %s", ty, val)
			}
			continue
		}
		t.line("var %s%s = %s", t.def(id), ty, val)
		t.keepName(id)
	}
}

func (t *translator) looseSeveral(n ast.Node, ids []*ast.Ident, r ast.Expr) {
	if _, ok := unparen(r).(*ast.CallExpr); !ok {
		t.no(n, "several variables in one line")
	}
	var names []string
	for _, id := range ids {
		if id.Name == "_" {
			names = append(names, "_")
		} else {
			names = append(names, t.def(id))
		}
	}
	t.line("%s := %s", strings.Join(names, ", "), t.expr(r))
	for _, id := range ids {
		if id.Name != "_" {
			t.keepName(id)
		}
	}
}

func (t *translator) looseFunc(d *ast.FuncDecl) {
	recv, name := "", ""
	if d.Recv != nil {
		if len(d.Recv.List) != 1 || len(d.Recv.List[0].Names) > 1 {
			t.no(d, "a mistake that go2ao has no spelling for")
		}
		recv = "(" + t.looseParams(&ast.FuncType{Params: d.Recv}) + ") "
		name = d.Name.Name
	} else {
		if d.Body == nil {
			t.no(d, "function without a body")
		}
		switch name = d.Name.Name; name {
		case "init":
			t.no(d, "func init")
		case "_":
			name = t.temp()
		case "main":
		default:
			name = t.def(d.Name)
		}
	}
	t.looseBody("func "+recv+name, d.Type, d.Body, d == t.varsIn)
	t.line("}")
}

// looseBody writes a function up to its last brace.
func (t *translator) looseBody(head string, ft *ast.FuncType, body *ast.BlockStmt, vars bool) {
	ast.Inspect(ft.Params, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && t.assigned[t.info.Defs[id]] && t.info.Defs[id] != nil {
			t.no(id, "parameter that gets a new value")
		}
		return true
	})
	t.line("%s(%s) %s{", head, t.looseParams(ft), spaced(t.looseResults(ft)))
	loops := t.loops
	t.loops = nil
	t.depth++
	if vars {
		for _, g := range t.vars {
			for _, s := range g.Specs {
				t.looseVar(s.(*ast.ValueSpec))
			}
		}
	}
	t.stmts(body.List)
	t.depth--
	t.loops = loops
}

// looseExpr writes the expressions where the usual way needs a type or would repair something.
func (t *translator) looseExpr(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit: // Go gave it no value, as the expression around it is wrong
		if v := constant.MakeFromLiteral(e.Value, e.Kind, 0); v.Kind() == constant.String {
			return t.str(e, constant.StringVal(v)), true
		} else if e.Kind == token.INT || e.Kind == token.CHAR {
			return v.ExactString(), true
		} else if e.Kind == token.FLOAT {
			return t.float(e, v), true
		}
	case *ast.Ident:
		switch o := t.obj(e).(type) {
		case nil:
			if e.Name == "_" {
				return "_", true
			}
			return t.plain(e), true
		case *types.TypeName:
			return t.typ(e, o.Type()), true
		case *types.Builtin, *types.PkgName:
			return t.no(e, "built-in or package used as a value"), true
		}
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok {
			if _, pkg := t.info.Uses[id].(*types.PkgName); pkg {
				return t.no(e, "package "+id.Name), true
			}
		}
		if t.info.Selections[e] == nil {
			t.values(e.X)
			return t.expr(e.X) + "." + e.Sel.Name, true
		}
	case *ast.IndexExpr:
		ty := t.info.TypeOf(e.X)
		if tv := t.info.Types[e.X]; tv.IsType() {
			return t.no(e, "generics"), true
		}
		if bad(ty) || !indexable(ty) {
			t.values(e.X)
			return t.operand(e.X) + "[" + t.expr(e.Index) + "]", true
		}
	case *ast.SliceExpr:
		if ty := t.info.TypeOf(e.X); e.Slice3 || !bad(ty) && !indexable(ty) {
			return t.no(e, "slice of something else"), true
		}
	case *ast.BinaryExpr:
		return t.looseBinary(e), true
	case *ast.UnaryExpr:
		if e.Op == token.XOR || e.Op == token.ADD {
			return t.no(e, "unary ^ or +"), true
		}
	case *ast.CompositeLit:
		return t.looseComposite(e), true
	case *ast.FuncLit:
		saved := t.out
		t.out = strings.Builder{}
		t.looseBody("func", e.Type, e.Body, false)
		s := strings.TrimSpace(t.out.String()) + "\n" + strings.Repeat("    ", t.depth) + "}"
		t.out = saved
		return s, true
	case *ast.CallExpr:
		return t.looseCall(e), true
	case *ast.ArrayType, *ast.MapType, *ast.FuncType, *ast.StructType, *ast.InterfaceType, *ast.ChanType:
		return t.looseType(e), true
	}
	return "", false
}

func indexable(ty types.Type) bool {
	switch u := ty.Underlying().(type) {
	case *types.Slice, *types.Map:
		return true
	case *types.Basic:
		return u.Info()&types.IsString != 0
	}
	return false
}

// values refuses operands that Aion has no form for, though the expression around them could be written.
func (t *translator) values(es ...ast.Expr) {
	for _, e := range es {
		if ty := t.info.TypeOf(e); !bad(ty) {
			switch u := ty.(type) {
			case *types.Basic, *types.Tuple:
			default:
				t.typ(e, u)
			}
		}
	}
}

func (t *translator) looseBinary(e *ast.BinaryExpr) string {
	t.values(e.X, e.Y)
	x, y := t.expr(e.X), t.expr(e.Y)
	ty := t.info.TypeOf(e.X)
	switch e.Op {
	case token.AND_NOT:
		return t.no(e, "operator &^")
	case token.LSS, token.LEQ, token.GTR, token.GEQ:
		yt := t.info.TypeOf(e.Y)
		if !bad(ty) && !bad(yt) && isStr(ty) && isStr(yt) {
			return "(str_cmp(" + x + ", " + y + ") " + e.Op.String() + " 0)"
		}
	case token.AND, token.OR, token.XOR, token.SHL, token.SHR:
		if got := t.info.TypeOf(e); !bad(got) && isInteger(got) {
			return t.narrow(e, got, "("+x+" "+e.Op.String()+" "+y+")")
		}
	}
	return "(" + x + " " + e.Op.String() + " " + y + ")"
}

func isStr(ty types.Type) bool {
	b, ok := ty.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsString != 0
}

func (t *translator) looseComposite(e *ast.CompositeLit) string {
	ty := t.info.TypeOf(e)
	if e.Type == nil && bad(ty) {
		return t.no(e, "a mistake that go2ao has no spelling for")
	}
	head := ""
	if e.Type != nil {
		head = t.looseType(e.Type)
	} else {
		head = t.typ(e, ty)
	}
	if !bad(ty) {
		switch ty.Underlying().(type) {
		case *types.Struct, *types.Slice:
		case *types.Map:
			return t.no(e, "map literal")
		default:
			if len(e.Elts) > 0 {
				return t.no(e, "literal of another type")
			}
		}
	}
	var out []string
	_, isStruct := ty.Underlying().(*types.Struct)
	for _, x := range e.Elts {
		kv, ok := x.(*ast.KeyValueExpr)
		if !ok {
			if isStruct {
				return t.no(e, "struct literal without field names")
			}
			out = append(out, t.expr(x))
			continue
		}
		id, ok := kv.Key.(*ast.Ident)
		if !ok || !isStruct {
			return t.no(e, "slice literal with positions")
		}
		key := id.Name
		if o := t.obj(id); o != nil {
			key = t.name(o)
		}
		out = append(out, key+": "+t.expr(kv.Value))
	}
	return head + "{" + strings.Join(out, ", ") + "}"
}

func (t *translator) looseCall(c *ast.CallExpr) string {
	if c.Ellipsis.IsValid() {
		return t.no(c, "call with ...")
	}
	if tv := t.info.Types[c.Fun]; tv.IsType() {
		if b, ok := unparen(c.Args[0]).(*ast.BinaryExpr); ok && len(c.Args) == 1 && !bad(tv.Type) && isStr(tv.Type) && b.Op == token.SHL {
			return t.no(c, "string made from a number")
		}
		if len(c.Args) == 1 && !bad(tv.Type) && !bad(t.info.TypeOf(c)) {
			return t.convert(c, tv.Type, c.Args[0])
		}
		t.values(c.Args...)
		return t.looseType(c.Fun) + "(" + t.exprs(c.Args) + ")"
	}
	if b := t.isBuiltin(c.Fun); b != "" {
		if len(c.Args) > 1 && b == "make" {
			if _, m := typeUnder(t.info.TypeOf(c.Args[0])).(*types.Map); m {
				return t.no(c, "size for a map")
			}
		}
		if !bad(t.info.TypeOf(c)) && len(c.Args) > 0 {
			return t.builtin(c, b)
		}
		t.values(c.Args...)
		switch b {
		case "len", "cap", "append":
			return b + "(" + t.exprs(c.Args) + ")"
		case "make":
			if len(c.Args) > 0 && len(c.Args) < 3 {
				s := "make(" + t.looseType(c.Args[0])
				for _, a := range c.Args[1:] {
					s += ", " + t.expr(a)
				}
				return s + ")"
			}
		}
		return t.no(c, "built-in "+b)
	}
	if t.pkgFunc(c.Fun) != "" {
		return t.call(c, false)
	}
	if sig, ok := typeUnder(t.info.TypeOf(c.Fun)).(*types.Signature); ok {
		if sig.Variadic() {
			return t.no(c, "variadic function")
		}
		if sig.TypeParams() != nil {
			return t.no(c, "generics")
		}
		if sig.Recv() != nil && isPointer(sig.Recv().Type()) {
			return t.no(c, "pointer")
		}
	}
	t.values(c.Args...)
	if sel, ok := unparen(c.Fun).(*ast.SelectorExpr); ok {
		if s := t.info.Selections[sel]; s != nil && s.Kind() == types.MethodVal && len(s.Index()) == 1 {
			return t.expr(sel.X) + "." + sel.Sel.Name + "(" + t.exprs(c.Args) + ")"
		}
	}
	return t.expr(c.Fun) + "(" + t.exprs(c.Args) + ")"
}

func typeUnder(ty types.Type) types.Type {
	if ty == nil {
		return nil
	}
	return ty.Underlying()
}

// looseStmt writes the statements where the usual way needs a type or would repair something.
func (t *translator) looseStmt(s ast.Stmt) bool {
	switch s := s.(type) {
	case *ast.ExprStmt:
		if c, ok := unparen(s.X).(*ast.CallExpr); ok && !bad(t.info.TypeOf(c)) && t.callStmt(c) {
			return true
		}
		t.line("%s", t.expr(s.X))
	case *ast.AssignStmt:
		return t.looseAssign(s)
	case *ast.IncDecStmt:
		t.looseTarget(s.X)
		t.line("%s %s= 1", t.lhs(s.X), s.Tok.String()[:1])
	case *ast.ReturnStmt:
		t.values(s.Results...)
		t.line("%s", strings.TrimSpace("return "+t.exprs(s.Results)))
	case *ast.BranchStmt:
		if s.Tok == token.CONTINUE && s.Label == nil && len(t.loops) == 0 {
			t.line("continue")
			return true
		}
		return false
	case *ast.ForStmt:
		if a, ok := s.Post.(*ast.AssignStmt); ok && a.Tok == token.DEFINE {
			t.no(s, "a := after each pass")
		}
		return false
	case *ast.RangeStmt:
		if ty := t.info.TypeOf(s.X); !bad(ty) && indexable(ty) || !bad(ty) && isInteger(ty) {
			return false
		}
		t.values(s.X)
		if s.Tok == token.ASSIGN || s.Key == nil {
			t.no(s, "range over something else")
		}
		names := t.def(s.Key.(*ast.Ident))
		if s.Value != nil {
			names += ", " + t.def(s.Value.(*ast.Ident))
		}
		t.line("for %s := range %s {", names, t.expr(s.X))
		t.depth++
		for _, e := range []ast.Expr{s.Key, s.Value} {
			if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
				t.keepName(id)
			}
		}
		t.depth--
		t.loopBody(s.Body, func() {})
		t.line("}")
	default:
		return false
	}
	return true
}

func isInteger(ty types.Type) bool {
	b, ok := ty.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsInteger != 0
}

func (t *translator) looseTarget(l ast.Expr) {
	if ix, ok := unparen(l).(*ast.IndexExpr); ok {
		if _, m := typeUnder(t.info.TypeOf(ix.X)).(*types.Map); m {
			t.no(l, "map element that is changed in place")
		}
	}
}

// lhs is a place that gets a value: without the cast that reading a byte of a string has.
func (t *translator) lhs(l ast.Expr) string {
	switch x := unparen(l).(type) {
	case *ast.IndexExpr:
		return t.operand(x.X) + "[" + t.expr(x.Index) + "]"
	case *ast.Ident:
		if c, ok := t.obj(x).(*types.Const); ok && c.Pkg() == t.pkg && c.Val().Kind() != constant.Unknown {
			return t.name(c)
		}
	}
	return t.expr(l)
}

func (t *translator) looseAssign(s *ast.AssignStmt) bool {
	t.values(s.Rhs...)
	define := s.Tok == token.DEFINE
	switch {
	case s.Tok == token.AND_NOT_ASSIGN:
		t.no(s, "operator &^")
	case s.Tok != token.ASSIGN && !define:
		t.looseTarget(s.Lhs[0])
		t.line("%s %s %s", t.lhs(s.Lhs[0]), s.Tok, t.expr(s.Rhs[0]))
	case len(s.Lhs) == 1 && len(s.Rhs) == 1:
		id, name := s.Lhs[0].(*ast.Ident)
		switch {
		case name && id.Name == "_":
			if define {
				t.no(s, "_ on the left of :=")
			}
			t.line("_ = %s", t.expr(s.Rhs[0]))
		case define && !name:
			t.line("%s := %s", t.lhs(s.Lhs[0]), t.expr(s.Rhs[0]))
		case define && t.info.Defs[id] == nil: // Go says that nothing here is new
			t.line("%s := %s", t.expr(id), t.expr(s.Rhs[0]))
		case define && t.assigned[t.info.Defs[id]]:
			t.line("var %s = %s", t.def(id), t.expr(s.Rhs[0]))
			t.keepName(id)
		case define:
			t.line("%s := %s", t.def(id), t.expr(s.Rhs[0]))
			t.keepName(id)
		default:
			if ix, ok := unparen(s.Lhs[0]).(*ast.IndexExpr); ok {
				if _, m := typeUnder(t.info.TypeOf(ix.X)).(*types.Map); m {
					t.line("map_set(mut %s, %s, %s)", t.expr(ix.X), t.expr(ix.Index), t.expr(s.Rhs[0]))
					return true
				}
			}
			t.line("%s = %s", t.lhs(s.Lhs[0]), t.expr(s.Rhs[0]))
		}
	case len(s.Rhs) == 1 && define:
		var ids []*ast.Ident
		for _, l := range s.Lhs {
			id, ok := l.(*ast.Ident)
			if !ok || id.Name != "_" && t.info.Defs[id] == nil {
				t.no(s, "a := with old and new names")
			}
			ids = append(ids, id)
		}
		t.looseSeveral(s, ids, s.Rhs[0])
	case !define:
		var ls, rs []string
		for _, l := range s.Lhs {
			if ix, ok := unparen(l).(*ast.IndexExpr); ok {
				if _, m := typeUnder(t.info.TypeOf(ix.X)).(*types.Map); m {
					t.no(s, "assignment of several values to a map")
				}
			}
			t.looseTarget(l)
			ls = append(ls, t.lhs(l))
		}
		for _, r := range s.Rhs {
			rs = append(rs, t.expr(r))
		}
		t.line("%s = %s", strings.Join(ls, ", "), strings.Join(rs, ", "))
	default:
		t.no(s, "assignment of several values")
	}
	return true
}
