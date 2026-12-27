package go2ao

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"regexp"
	"strings"
)

// Mistake is one line that Go refuses, in the smallest program that still has that mistake.
type Mistake struct {
	Line  int
	Go    string // what Go says
	Aion  string // the program with the mistake
	Right string // the same without the statement or declaration that is wrong; "" when nothing is left to compare
	No    string // why there is no Aion program
}

var errorComment = regexp.MustCompile(`// (GC_)?ERROR(NEXT)? `)

// Mistakes finds what Go's own checker says about each line that the file marks with ERROR.
func Mistakes(name string, src []byte) []Mistake {
	std.Lock()
	defer std.Unlock()
	var out []Mistake
	want := map[int]bool{}
	for i, l := range strings.Split(string(src), "\n") {
		if m := errorComment.FindStringSubmatch(l); m != nil {
			n := i + 1
			if m[2] != "" {
				n++
			}
			want[n] = true
			out = append(out, Mistake{Line: n, No: "found by another part of the Go compiler"})
		}
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		for i := range out {
			out[i].No = "syntax error"
		}
		return out
	}
	r := &reducer{fset: fset, f: f}
	first := map[int]types.Error{}
	for _, e := range r.check(nil) {
		if n := fset.Position(e.Pos).Line; want[n] {
			if _, ok := first[n]; !ok {
				first[n] = e
			}
		}
	}
	for i := range out {
		e, ok := first[out[i].Line]
		if !ok {
			continue
		}
		// each mistake starts from a fresh tree, as reducing changes it
		r.f, _ = parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if e, ok = r.same(e, out[i].Line); !ok {
			continue
		}
		out[i].Go, out[i].No = strings.SplitN(e.Msg, "\n", 2)[0], ""
		if !r.reduce(e) {
			out[i].No = "mistakes that need each other"
			continue
		}
		out[i].Aion, out[i].No = r.write(e.Msg)
		if out[i].No == "" && r.dropWrong(e.Pos) {
			out[i].Right, _ = r.write("")
			if out[i].Right == out[i].Aion {
				out[i].Aion, out[i].Right, out[i].No = "", "", "the mistake is lost in translation"
			}
		}
	}
	return out
}

type reducer struct {
	fset *token.FileSet
	f    *ast.File
}

// check returns the errors of the file, without the lines that only add to the one before.
func (r *reducer) check(info *types.Info) []types.Error {
	var out []types.Error
	conf := types.Config{Importer: std.Importer, Error: func(err error) {
		if e, ok := err.(types.Error); ok && !strings.HasPrefix(e.Msg, "\t") {
			out = append(out, e)
		}
	}}
	func() {
		defer func() { _ = recover() }() // a half-removed tree may be one that Go's parser never makes
		_, _ = conf.Check("main", r.fset, []*ast.File{r.f}, info)
	}()
	return out
}

// same finds the mistake again in a new copy of the tree.
func (r *reducer) same(e types.Error, line int) (types.Error, bool) {
	for _, g := range r.check(nil) {
		if g.Msg == e.Msg && r.fset.Position(g.Pos).Line == line {
			return g, true
		}
	}
	return e, false
}

// others counts the mistakes beside e, or returns -1 when e is gone. Unused names do not count.
func (r *reducer) others(e types.Error) int {
	n, found := 0, false
	for _, g := range r.check(nil) {
		switch {
		case g.Pos == e.Pos && g.Msg == e.Msg:
			found = true
		case !g.Soft:
			n++
		}
	}
	if !found {
		return -1
	}
	return n
}

// reduce removes all that the mistake e does not need, and reports whether e is the only one left.
func (r *reducer) reduce(e types.Error) bool {
	best := r.others(e)
	try := func(change, undo func()) bool {
		change()
		if n := r.others(e); n >= 0 && n <= best {
			best = n
			return true
		}
		undo()
		return false
	}
	for again := true; again; {
		again = false
		for _, l := range r.lists(e.Pos) {
			if l.len() > 1 && l.at >= 0 && try(l.only(l.at)) {
				again = true
				continue
			}
			for i := l.len() - 1; i >= 0; i-- {
				if try(l.without(i)) {
					again = true
				} else if l.inner != nil {
					if in := l.inner(i); len(in) > 0 && try(l.replace(i, in)) {
						again = true
					}
				}
			}
		}
	}
	if best == 0 {
		r.plainTypes(e)
	}
	return best == 0
}

// plainTypes turns `type T int` into `type T = int` where Go still refuses the same place.
// Aion has no such types, so only a mistake that does not need T to be one can be written.
func (r *reducer) plainTypes(e types.Error) {
	ast.Inspect(r.f, func(n ast.Node) bool {
		s, ok := n.(*ast.TypeSpec)
		if !ok || s.Assign.IsValid() || s.TypeParams != nil {
			return true
		}
		switch s.Type.(type) {
		case *ast.StructType, *ast.InterfaceType:
			return true
		}
		s.Assign = s.Type.Pos()
		still, others := false, 0
		for _, g := range r.check(nil) {
			if g.Pos == e.Pos {
				still = true
			} else if !g.Soft {
				others++
			}
		}
		if !still || others > 0 {
			s.Assign = token.NoPos
		}
		return true
	})
}

// list is a part of the tree from which elements can go.
type list struct {
	len     func() int
	at      int // the element that holds the mistake, or -1
	only    func(int) (change, undo func())
	without func(int) (change, undo func())
	replace func(int, []ast.Stmt) (change, undo func())
	inner   func(int) []ast.Stmt // the statements inside a statement

	isReturn func(int) bool
}

func listOf[T ast.Node](p *[]T, pos token.Pos) list {
	at := -1
	for i, n := range *p {
		if n.Pos() <= pos && pos < n.End() {
			at = i
		}
	}
	set := func(new []T) (func(), func()) {
		old := *p
		return func() { *p = new }, func() { *p = old }
	}
	isReturn := func(i int) bool {
		_, ok := any((*p)[i]).(*ast.ReturnStmt)
		return ok
	}
	return list{at: at, isReturn: isReturn, len: func() int { return len(*p) },
		only: func(i int) (func(), func()) { return set([]T{(*p)[i]}) },
		without: func(i int) (func(), func()) {
			return set(append(append([]T{}, (*p)[:i]...), (*p)[i+1:]...))
		}}
}

func stmtList(p *[]ast.Stmt, pos token.Pos) list {
	l := listOf(p, pos)
	l.inner = func(i int) []ast.Stmt { return insideOf((*p)[i]) }
	l.replace = func(i int, in []ast.Stmt) (func(), func()) {
		old := *p
		return func() { *p = append(append(append([]ast.Stmt{}, old[:i]...), in...), old[i+1:]...) }, func() { *p = old }
	}
	return l
}

func insideOf(s ast.Stmt) []ast.Stmt {
	switch s := s.(type) {
	case *ast.BlockStmt:
		return s.List
	case *ast.IfStmt:
		in := append([]ast.Stmt{}, s.Body.List...)
		if s.Else != nil {
			in = append(in, s.Else)
		}
		if s.Init != nil {
			in = append([]ast.Stmt{s.Init}, in...)
		}
		return in
	case *ast.ForStmt:
		if s.Init != nil {
			return append([]ast.Stmt{s.Init}, s.Body.List...)
		}
		return s.Body.List
	case *ast.RangeStmt:
		return s.Body.List
	case *ast.SwitchStmt:
		var in []ast.Stmt
		for _, c := range s.Body.List {
			in = append(in, c.(*ast.CaseClause).Body...)
		}
		return in
	case *ast.LabeledStmt:
		return []ast.Stmt{s.Stmt}
	}
	return nil
}

func (r *reducer) lists(pos token.Pos) []list {
	out := []list{listOf(&r.f.Decls, pos)}
	ast.Inspect(r.f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BlockStmt:
			if n != nil {
				out = append(out, stmtList(&n.List, pos))
			}
		case *ast.CaseClause:
			out = append(out, stmtList(&n.Body, pos))
			if len(n.List) > 1 {
				out = append(out, listOf(&n.List, pos))
			}
		case *ast.CommClause:
			out = append(out, stmtList(&n.Body, pos))
		case *ast.GenDecl:
			if n.Tok != token.IMPORT && len(n.Specs) > 1 {
				out = append(out, listOf(&n.Specs, pos))
			}
		case *ast.StructType:
			if n.Fields != nil {
				out = append(out, listOf(&n.Fields.List, pos))
			}
		case *ast.InterfaceType:
			if n.Methods != nil {
				out = append(out, listOf(&n.Methods.List, pos))
			}
		case *ast.FuncType:
			if n.Params != nil {
				out = append(out, listOf(&n.Params.List, pos))
			}
		case *ast.CompositeLit:
			out = append(out, listOf(&n.Elts, pos))
		}
		return true
	})
	return out
}

// dropWrong removes the smallest statement, declaration or field that holds the mistake.
// A return with a value does not go alone, as the function would miss it.
func (r *reducer) dropWrong(pos token.Pos) bool {
	needed := false
	ast.Inspect(r.f, func(n ast.Node) bool {
		var ft *ast.FuncType
		switch n := n.(type) {
		case *ast.FuncDecl:
			ft = n.Type
		case *ast.FuncLit:
			ft = n.Type
		}
		if ft != nil && n.Pos() <= pos && pos < n.End() {
			needed = ft.Results != nil
		}
		return true
	})
	ls := r.lists(pos)
	for i := len(ls) - 1; i >= 0; i-- {
		if ls[i].at >= 0 && !(needed && ls[i].isReturn(ls[i].at)) {
			change, _ := ls[i].without(ls[i].at)
			change()
			return true
		}
	}
	return false
}

// write translates the tree as it stands; msg is what Go says about it, "" when it should be right.
func (r *reducer) write(msg string) (out, no string) {
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	t := newTranslator(r.fset, info)
	t.loose = true
	t.unread = strings.HasPrefix(msg, "declared and not used")
	conf := types.Config{Importer: std.Importer, Error: func(error) {}}
	defer func() {
		if e := recover(); e != nil {
			out, no = "", "a mistake that go2ao has no spelling for"
			if u, ok := e.(*Unsupported); ok {
				no = u.Feature
			}
		}
	}()
	if strings.HasPrefix(msg, "invalid package name") {
		return "", "package clause"
	}
	if strings.HasPrefix(msg, "initialization cycle") {
		return "", "package variable"
	}
	if strings.Contains(msg, "already declared through") {
		return "", "import"
	}
	t.pkg, _ = conf.Check("main", r.fset, []*ast.File{r.f}, info)
	if out = t.file(r.f); strings.Contains(out, "<go2ao: ") {
		return "", "text of a value that is not a number, string or bool"
	}
	return out, ""
}
