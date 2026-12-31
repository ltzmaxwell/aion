package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"testing"
)

func extractASTNodeTypes(t *testing.T, astGoPath string) (exprTypes, stmtTypes []string) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, astGoPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", astGoPath, err)
	}
	exprSet := map[string]bool{}
	stmtSet := map[string]bool{}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		method := fn.Name.Name
		if method != "ExprSpan" && method != "StmtSpan" {
			continue
		}
		star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		ident, ok := star.X.(*ast.Ident)
		if !ok {
			continue
		}
		name := "*" + ident.Name
		if method == "ExprSpan" {
			exprSet[name] = true
		} else {
			stmtSet[name] = true
		}
	}
	for k := range exprSet {
		exprTypes = append(exprTypes, k)
	}
	for k := range stmtSet {
		stmtTypes = append(stmtTypes, k)
	}
	sort.Strings(exprTypes)
	sort.Strings(stmtTypes)
	if len(exprTypes) < 10 || len(stmtTypes) < 10 {
		t.Fatalf("unexpectedly few AST types discovered in %s: %d exprs, %d stmts", astGoPath, len(exprTypes), len(stmtTypes))
	}
	return exprTypes, stmtTypes
}

func collectTypeSwitchCases(t *testing.T, goPath, recvType, funcName string) []map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, goPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", goPath, err)
	}
	var target *ast.FuncDecl
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != funcName {
			continue
		}
		gotRecv := ""
		if fn.Recv != nil && len(fn.Recv.List) == 1 {
			switch rt := fn.Recv.List[0].Type.(type) {
			case *ast.Ident:
				gotRecv = rt.Name
			case *ast.StarExpr:
				if id, ok := rt.X.(*ast.Ident); ok {
					gotRecv = id.Name
				}
			}
		}
		if gotRecv == recvType {
			target = fn
			break
		}
	}
	if target == nil || target.Body == nil {
		t.Fatalf("function %s.%s not found in %s", recvType, funcName, goPath)
	}
	var switches []map[string]bool
	ast.Inspect(target.Body, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSwitchStmt)
		if !ok || ts.Body == nil {
			return true
		}
		handled := map[string]bool{}
		for _, stmt := range ts.Body.List {
			cc, ok := stmt.(*ast.CaseClause)
			if !ok {
				continue
			}
			for _, expr := range cc.List {
				switch te := expr.(type) {
				case *ast.StarExpr:
					if id, ok := te.X.(*ast.Ident); ok {
						handled["*"+id.Name] = true
					}
				case *ast.Ident:
					handled[te.Name] = true
				}
			}
		}
		switches = append(switches, handled)
		return true
	})
	return switches
}

func assertSwitchCoversAll(t *testing.T, label string, handled map[string]bool, want []string) {
	t.Helper()
	var missing []string
	for _, ty := range want {
		if !handled[ty] {
			missing = append(missing, ty)
		}
	}
	if len(missing) > 0 {
		t.Errorf("%s is missing AST node case(s): %v", label, missing)
	}
}

// TestASTWalkerExhaustiveness ensures that critical compiler AST walkers
// explicitly handle every Expr and Stmt node declared in ast.go so newly
// added AST nodes cannot be silently skipped.
func TestASTWalkerExhaustiveness(t *testing.T) {
	exprTypes, stmtTypes := extractASTNodeTypes(t, filepath.Join(".", "internal", "ast", "ast.go"))

	type walkerCheck struct {
		file      string
		recv      string
		fn        string
		switchIdx int
		kind      string
		want      []string
	}
	checks := []walkerCheck{
		{file: filepath.Join("internal", "ast", "ast.go"), recv: "", fn: "ExprParts", switchIdx: 0, kind: "Expr", want: exprTypes},
		{file: filepath.Join("internal", "ast", "ast.go"), recv: "", fn: "StmtExprs", switchIdx: 0, kind: "Stmt", want: stmtTypes},
		{file: filepath.Join("internal", "ast", "tree.go"), recv: "", fn: "CopyExpr", switchIdx: 0, kind: "Expr", want: exprTypes},
		{file: filepath.Join("internal", "ast", "tree.go"), recv: "", fn: "CopyStmt", switchIdx: 0, kind: "Stmt", want: stmtTypes},
		{file: filepath.Join("internal", "syntax", "range_loop.go"), recv: "freeScope", fn: "expr", switchIdx: 0, kind: "Expr", want: exprTypes},
		{file: filepath.Join("internal", "syntax", "range_loop.go"), recv: "freeScope", fn: "stmt", switchIdx: 0, kind: "Stmt", want: stmtTypes},
		{file: filepath.Join("internal", "viperemit", "viper_walk.go"), recv: "astWalk", fn: "oneExpr", switchIdx: 0, kind: "Expr", want: exprTypes},
		{file: filepath.Join("internal", "viperemit", "viper_walk.go"), recv: "astWalk", fn: "stmts", switchIdx: 0, kind: "Stmt", want: stmtTypes},
		{file: filepath.Join("internal", "ir", "sqlite.go"), recv: "", fn: "FileUsesSqlite", switchIdx: 0, kind: "Expr", want: exprTypes},
		{file: filepath.Join("internal", "ir", "sqlite.go"), recv: "", fn: "FileUsesSqlite", switchIdx: 1, kind: "Stmt", want: stmtTypes},
	}

	for _, chk := range checks {
		switches := collectTypeSwitchCases(t, filepath.Join(".", chk.file), chk.recv, chk.fn)
		if chk.switchIdx >= len(switches) {
			t.Fatalf("%s %s.%s expected at least %d type switch(es), got %d", chk.file, chk.recv, chk.fn, chk.switchIdx+1, len(switches))
		}
		label := chk.file + ":" + chk.fn + "[" + chk.kind + "]"
		if chk.recv != "" {
			label = chk.file + ":" + chk.recv + "." + chk.fn + "[" + chk.kind + "]"
		}
		assertSwitchCoversAll(t, label, switches[chk.switchIdx], chk.want)
	}
}

// TestFileUsesSqliteNestedASTNodes verifies that fileUsesSqlite traverses
// nested AST positions (WithStmt.Target, SwitchStmt case values, ConstDeclStmt,
// IndexExpr.Rest, QuantExpr, GhostBlockStmt, FnLitExpr, DeferStmt).
func TestFileUsesSqliteNestedASTNodes(t *testing.T) {
	stdRoot := canonicalStdlibRoot()
	if stdRoot == "" {
		t.Fatal("canonicalStdlibRoot returned empty string")
	}
	sqliteFile := filepath.Join(stdRoot, "sqlite", "sqlite.ao")
	sqliteCall := &CallExpr{Callee: "sqlite_open_mem"}

	cases := []struct {
		name string
		body []Stmt
		want bool
	}{
		{
			name: "no sqlite call",
			body: []Stmt{&ExprStmt{Expr: &CallExpr{Callee: "len"}}},
			want: false,
		},
		{
			name: "WithStmt.Target",
			body: []Stmt{&WithStmt{Name: "x", Target: sqliteCall}},
			want: true,
		},
		{
			name: "SwitchStmt.Cases.Values",
			body: []Stmt{&SwitchStmt{Expr: &IntLitExpr{Val: 1}, Cases: []SwitchCase{{Values: []Expr{sqliteCall}}}}},
			want: true,
		},
		{
			name: "ConstDeclStmt",
			body: []Stmt{&ConstDeclStmt{Decls: []*ConstDecl{{Name: "C", Init: sqliteCall}}}},
			want: true,
		},
		{
			name: "IndexExpr.Rest",
			body: []Stmt{&ExprStmt{Expr: &IndexExpr{Base: "a", Index: &IntLitExpr{Val: 0}, Rest: []Expr{sqliteCall}}}},
			want: true,
		},
		{
			name: "QuantExpr.Body",
			body: []Stmt{&ExprStmt{Expr: &QuantExpr{Kind: "forall", KeyVar: "i", Body: sqliteCall}}},
			want: true,
		},
		{
			name: "GhostBlockStmt",
			body: []Stmt{&GhostBlockStmt{Body: []Stmt{&ExprStmt{Expr: sqliteCall}}}},
			want: true,
		},
		{
			name: "FnLitExpr",
			body: []Stmt{&ExprStmt{Expr: &FnLitExpr{Body: []Stmt{&ExprStmt{Expr: sqliteCall}}}}},
			want: true,
		},
		{
			name: "DeferStmt",
			body: []Stmt{&DeferStmt{Stmt: &ExprStmt{Expr: sqliteCall}}},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFile("", "")
			f.Funcs = []*FnDecl{
				{Name: "probe", File: sqliteFile, Body: tc.body},
			}
			if got := fileUsesSqlite(f); got != tc.want {
				t.Fatalf("fileUsesSqlite(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestNodeNameStripsPackagePrefix(t *testing.T) {
	if got := nodeName(&MatchStmt{}); got != "match" {
		t.Fatalf("nodeName(&MatchStmt{}) = %q, want %q", got, "match")
	}
	if got := nodeName(&CallExpr{}); got != "call" {
		t.Fatalf("nodeName(&CallExpr{}) = %q, want %q", got, "call")
	}
}
