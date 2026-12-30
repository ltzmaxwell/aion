package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	iofs "io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Every name any backend switches on as a callee must be a known builtin, so
// only truly unresolved callees get the unknown type.
func TestKnownBuiltinCoversBackends(t *testing.T) {
	fs := token.NewFileSet()
	scannedInternalAst := false
	err := filepath.WalkDir(".", func(path string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != "." && (name == "stdlib" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if filepath.ToSlash(path) == "internal/ast/ast.go" {
			scannedInternalAst = true
		}
		f, err := parser.ParseFile(fs, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(nd ast.Node) bool {
			sw, ok := nd.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			if se, ok := sw.Tag.(*ast.SelectorExpr); !ok || se.Sel.Name != "Callee" {
				return true
			}
			for _, st := range sw.Body.List {
				for _, x := range st.(*ast.CaseClause).List {
					if bl, ok := x.(*ast.BasicLit); ok {
						if s, _ := strconv.Unquote(bl.Value); !isKnownBuiltin(s) {
							t.Errorf("%s: callee %q is not in isKnownBuiltin", fs.Position(bl.Pos()), s)
						}
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !scannedInternalAst {
		t.Fatal("expected TestKnownBuiltinCoversBackends to scan internal/ast/ast.go")
	}
}
