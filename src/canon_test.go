package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

// Fields that cannot change an answer: places in the source, what the checker works out itself,
// what another field already says (a float's text, the list that a loop's promise is in), and what
// only words an error (WithStmt.Assign).
var canonSkips = []string{"File", "Pkg", "Imported", "Ends", "TypeParams", "OrderTemp", "MoveTemp", "OneUse", "TryContinuation", "Captures", "Template", "Derived",
	"FloatLitExpr.Val", "WithStmt.Assign", "WhileStmt.Invariants.Kind", "WhileStmt.Decreases.Kind"}

func canonSkip(owner, name string) bool {
	return strings.Contains(name, "Span") || slices.Contains(canonSkips, name) || slices.Contains(canonSkips, owner+"."+name)
}

var (
	canonExprs = []Expr{&IntLitExpr{}, &FloatLitExpr{}, &StrLitExpr{}, &BoolLitExpr{}, &NilLitExpr{}, &IdentExpr{}, &BinaryExpr{},
		&UnaryExpr{}, &IndexExpr{}, &FieldExpr{}, &SliceExpr{}, &StructLitExpr{}, &CallExpr{}, &FnLitExpr{}, &QuantExpr{}, &TryExpr{}, &CoalesceExpr{}}
	canonStmts = []Stmt{&VarDeclStmt{}, &ConstDeclStmt{}, &AssignStmt{}, &FieldAssignStmt{}, &IndexAssignStmt{}, &MultiVarDeclStmt{},
		&MultiAssignStmt{}, &ReturnStmt{}, &IfStmt{}, &WhileStmt{}, &RegionStmt{}, &GhostBlockStmt{}, &WithStmt{}, &MatchStmt{},
		&SwitchStmt{}, &BreakStmt{}, &ContinueStmt{}, &DeferStmt{}, &ExprStmt{}}
)

// canonSample gives a value of type t that is not empty.
func canonSample(t reflect.Type) reflect.Value {
	v := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.Bool:
		v.SetBool(true)
	case reflect.String:
		v.SetString("some")
	case reflect.Int, reflect.Int64:
		v.SetInt(7)
	case reflect.Uint64:
		v.SetUint(7)
	case reflect.Float64:
		v.SetFloat(7)
	case reflect.Slice:
		v.Set(reflect.Append(v, canonSample(t.Elem())))
	case reflect.Pointer:
		v.Set(reflect.New(t.Elem()))
		v.Elem().Set(canonSample(t.Elem()))
	case reflect.Struct:
		if t == reflect.TypeOf(TypeRef{}) {
			v.Set(reflect.ValueOf(TypeRef{Name: "some"}))
		}
	case reflect.Interface:
		if t == reflect.TypeOf((*Stmt)(nil)).Elem() {
			v.Set(reflect.ValueOf(&BreakStmt{}))
		} else {
			v.Set(reflect.ValueOf(&IdentExpr{Name: "some"}))
		}
	}
	return v
}

// canonGaps names every field, at any depth, whose value does not show in what write gives, neither
// with the other fields empty nor with them filled.
func canonGaps(name string, v reflect.Value, write func() string, gaps map[string]bool) {
	for i := 0; i < v.NumField(); i++ {
		f, n := v.Field(i), v.Type().Field(i).Name
		if canonSkip(name, n) {
			continue
		}
		empty := write()
		f.Set(canonSample(f.Type()))
		shows := write() != empty
		if !shows {
			for j := 0; j < v.NumField(); j++ {
				if j != i && !canonSkip(name, v.Type().Field(j).Name) {
					v.Field(j).Set(canonSample(v.Field(j).Type()))
				}
			}
			full := write()
			f.Set(reflect.Zero(f.Type()))
			shows = write() != full
			v.Set(reflect.Zero(v.Type()))
			f.Set(canonSample(f.Type()))
		}
		if !shows {
			gaps[name+"."+n] = true
		}
		// Look inside, but not into another expression, statement or type: those have their own turn.
		in := f
		for in.Kind() == reflect.Slice || in.Kind() == reflect.Pointer {
			if in.Kind() == reflect.Slice {
				in = in.Index(0)
			} else {
				in = in.Elem()
			}
		}
		if in.Kind() == reflect.Struct && in.Type() != reflect.TypeOf(TypeRef{}) && in.Type() != v.Type() {
			canonGaps(name+"."+n, in, write, gaps)
		}
		f.Set(reflect.Zero(f.Type()))
	}
}

// A saved proof is used again when the text that stands for the function is the same, so each part
// of the source must show in that text.
func TestSavedProofsSeeEveryPartOfTheSource(t *testing.T) {
	gaps := map[string]bool{}
	text := func(f func(*bytes.Buffer)) func() string {
		return func() string { var b bytes.Buffer; f(&b); return b.String() }
	}
	known := map[string]bool{}
	for _, e := range canonExprs {
		v := reflect.ValueOf(e).Elem()
		known[v.Type().Name()] = true
		canonGaps(v.Type().Name(), v, text(func(b *bytes.Buffer) { writeCanonExpr(b, e) }), gaps)
	}
	for _, s := range canonStmts {
		v := reflect.ValueOf(s).Elem()
		known[v.Type().Name()] = true
		if text(func(b *bytes.Buffer) { writeCanonStmts(b, []Stmt{s}) })() == "" {
			t.Errorf("%s is not written", v.Type().Name())
		}
		canonGaps(v.Type().Name(), v, text(func(b *bytes.Buffer) { writeCanonStmts(b, []Stmt{s}) }), gaps)
	}
	var ty TypeRef
	canonGaps("TypeRef", reflect.ValueOf(&ty).Elem(), text(func(b *bytes.Buffer) { writeCanonType(b, ty) }), gaps)
	fn, sd, ed, id, cd := &FnDecl{}, &StructDecl{}, &EnumDecl{}, &InterfaceDecl{}, &ConstDecl{}
	canonGaps("FnDecl", reflect.ValueOf(fn).Elem(), func() string { return hashFnBody(fn) }, gaps)
	canonGaps("StructDecl", reflect.ValueOf(sd).Elem(), func() string { return hashStructDecl(sd) }, gaps)
	canonGaps("EnumDecl", reflect.ValueOf(ed).Elem(), func() string { return hashEnumDecl(ed) }, gaps)
	canonGaps("InterfaceDecl", reflect.ValueOf(id).Elem(), func() string { return hashInterfaceDecl(id) }, gaps)
	canonGaps("ConstDecl", reflect.ValueOf(cd).Elem(), func() string { return hashConstDecl(cd) }, gaps)

	var list []string
	for g := range gaps {
		list = append(list, g)
	}
	sort.Strings(list)
	for _, g := range list {
		t.Errorf("%s can change and the saved proof is still used", g)
	}

	file, err := parser.ParseFile(token.NewFileSet(), "ast.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range file.Decls {
		if m, ok := d.(*ast.FuncDecl); ok && m.Recv != nil && (m.Name.Name == "exprSpan" || m.Name.Name == "stmtSpan") {
			if n := m.Recv.List[0].Type.(*ast.StarExpr).X.(*ast.Ident).Name; !known[n] {
				t.Errorf("add %s to canonExprs or canonStmts", n)
			}
		}
	}
}

// After an edit, the answer that uses saved proofs must be the answer without any.
func TestSavedProofsAfterAnEdit(t *testing.T) {
	const end = "\nfunc main() i64 { return 0 }\n"
	for _, c := range []struct{ name, src, old, new string }{
		{"promise of an inline function", `func f(n i64) i64 ensures result == 1 { g := func(y i64) i64 { return y } _ = g(n) return 1 }`,
			"i64 { return y }", "i64 ensures result > 0 { return y }"},
		{"rule of a struct in a struct", `type Q struct { x i64 } invariant (q) q.x >= 0
type P struct { q Q }
func f(p P) i64 ensures result >= 0 { return p.q.x }`, "q.x >= 0", "q.x >= 0 - 9"},
		{"rule of a struct that a callee returns", `type Q struct { x i64 } invariant (q) q.x >= 0
func mk() Q { return Q{x: 20} }
func f(n i64) i64 ensures result >= 0 { return mk().x }`, "q.x >= 0", "q.x >= 0 - 9"},
		{"constant in a rule", `const K = 0
type P struct { x i64 } invariant (p) p.x >= K
func f(n i64) i64 ensures result == 1 { p := P{x: 3} _ = p.x return 1 }`, "K = 0", "K = 9"},
		{"new cycle with a false measure", `func h(x i64) i64 decreases 6 { return x }
func f(n i64) i64 decreases 5 { return h(n) }`, "{ return x }", "{ return f(x) }"},
		{"a rule starts to run a function", `type P struct { x i64 } invariant (p) h(p.x)
@pure func h(x i64) bool { return x > 0 }
@pure func f(n i64) bool { let p = P{x: 3} return p.x > 0 }`, "{ return x > 0 }", "{ return f(x) }"},
	} {
		t.Run(c.name, func(t *testing.T) {
			check := func(cache, src string) string {
				t.Setenv("AION_CACHE_DIR", cache)
				out, errOut, _ := runAionc(t, writeTree(t, map[string]string{"a.ao": src + end}), "check", "--report", "a.ao")
				return out + errOut
			}
			edited, cache := strings.Replace(c.src, c.old, c.new, 1), t.TempDir()
			before := check(cache, c.src)
			after, fresh := check(cache, edited), check(t.TempDir(), edited)
			if after != fresh || before == fresh {
				t.Errorf("before the edit:\n%s\nafter it:\n%s\nafter it, with nothing saved:\n%s", before, after, fresh)
			}
		})
	}
}
