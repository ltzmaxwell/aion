package syntax_test

import (
	"testing"

	"aionc/internal/ast"
	"aionc/internal/syntax"
)

func TestMovePassModeInInterfacesAndClosures(t *testing.T) {
	// Interface methods accept both canonical `move` and legacy `sink`, mapping both to ModeSink.
	src := `package main
type Mover interface {
    TakeNamed(move xs []i64) i64
    TakeUnnamed(move []i64) i64
    TakeLegacy(sink xs []i64) i64
}
`
	f, diag := syntax.ParseFile("iface_move.ao", src)
	if diag != nil {
		t.Fatalf("ParseFile failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	if len(f.Interfaces) != 1 || len(f.Interfaces[0].Methods) != 3 {
		t.Fatalf("unexpected interface decl: %+v", f.Interfaces)
	}
	for i, m := range f.Interfaces[0].Methods {
		if len(m.Params) != 1 || m.Params[0].Mode != ast.ModeSink {
			t.Errorf("method %d (%s): got params %+v, want 1 param with ModeSink", i, m.Name, m.Params)
		}
	}

	// Closure literals accept `move` in the parser (mapping to ModeSink) so the checker can emit
	// the semantic diagnostic consistently with `sink`/`mut` rather than a syntax error.
	litSrc := `package main
func main() i64 {
    fn := func(move x i64) i64 { return x }
    return fn(1)
}
`
	f2, diag2 := syntax.ParseFile("lit_move.ao", litSrc)
	if diag2 != nil {
		t.Fatalf("ParseFile(closure move) failed: %s: %s", diag2.ErrorCode, diag2.Message)
	}
	vd := f2.Funcs[0].Body[0].(*syntax.VarDeclStmt)
	fl := vd.Init.(*syntax.FnLitExpr)
	if len(fl.Params) != 1 || fl.Params[0].Mode != ast.ModeSink || fl.Params[0].Name != "x" {
		t.Fatalf("unexpected closure params: %+v", fl.Params)
	}

	// `move` is a pass-mode keyword in parameter position, so a parameter cannot be named `move`
	// in ordinary functions or closures (and in interfaces `Take(move i64)` is an unnamed move param).
	_, badDiag := syntax.ParseFile("param_named_move.ao", "package main\nfunc f(move i64) i64 { return 0 }\n")
	if badDiag == nil || badDiag.ErrorCode != "E001_PARSE_ERROR" {
		t.Fatalf("expected E001_PARSE_ERROR for function parameter named `move`, got %+v", badDiag)
	}
	_, badLitDiag := syntax.ParseFile("closure_named_move.ao", "package main\nfunc main() i64 { f := func(move i64) i64 { return 0 }; return f(1) }\n")
	if badLitDiag == nil || badLitDiag.ErrorCode != "E001_PARSE_ERROR" {
		t.Fatalf("expected E001_PARSE_ERROR for closure parameter named `move`, got %+v", badLitDiag)
	}
}
