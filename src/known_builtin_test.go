package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Every name any backend switches on as a callee must be a known builtin, so
// only truly unresolved callees get the unknown type.
func TestKnownBuiltinCoversBackends(t *testing.T) {
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fs := token.NewFileSet()
	for _, e := range ents {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fs, n, nil, 0)
		if err != nil {
			t.Fatal(err)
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
	}
}
