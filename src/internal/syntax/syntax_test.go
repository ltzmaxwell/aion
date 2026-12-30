package syntax

import (
	"strings"
	"testing"

	"aionc/internal/ast"
)

func TestLexBasicTokens(t *testing.T) {
	toks := Lex("package main\nfunc add(a i64, b i64) i64 { return a + b }\n")
	if len(toks) == 0 || toks[len(toks)-1].Kind != TokEOF {
		t.Fatalf("expected trailing TokEOF, got %v", toks)
	}
	if toks[0].Kind != TokIdent || toks[0].Text != "package" {
		t.Fatalf("toks[0] = %+v, want package ident", toks[0])
	}
	for _, tok := range toks {
		if tok.Kind == TokBad {
			t.Fatalf("unexpected TokBad: %+v", tok)
		}
	}
}

func TestParseFileAndRangeDesugar(t *testing.T) {
	src := `package main

func sum(xs []i64) i64
    requires len(xs) >= 0
{
    var total = 0
    for i, x := range xs
        invariant i >= 0
    {
        total += x
    }
    return total
}
`
	f, d := ParseFile("sum.ao", src)
	if d != nil {
		t.Fatalf("ParseFile failed: %+v", d)
	}
	if f.Package != "main" || len(f.Funcs) != 1 {
		t.Fatalf("unexpected file: pkg=%q funcs=%d", f.Package, len(f.Funcs))
	}
	fn := f.Funcs[0]
	var whileStmt *ast.WhileStmt
	for _, st := range fn.Body {
		if ws, ok := st.(*ast.WhileStmt); ok {
			whileStmt = ws
		}
	}
	if whileStmt == nil {
		t.Fatalf("expected range loop to desugar into WhileStmt")
	}
	idx, counter := RangeIndex(whileStmt)
	if idx != "i" || !strings.HasPrefix(counter, "i"+shadowMark) {
		t.Fatalf("RangeIndex = (%q, %q), want (i, i%s*)", idx, counter, shadowMark)
	}
}

func TestPrecedenceConflictRejected(t *testing.T) {
	src := "package main\nfunc f(a i64, b i64, c i64) i64 { return a + b << c }\n"
	_, d := ParseFile("prec.ao", src)
	if d == nil || !strings.Contains(d.Message, "ambiguous precedence") {
		t.Fatalf("expected ambiguous precedence diagnostic, got %+v", d)
	}
}

func TestFormatSourceIdempotent(t *testing.T) {
	src := "package main\nfunc f(a i64,b i64) i64{\nreturn a+b\n}\n"
	f1, d1 := FormatSource("f.ao", src)
	if d1 != nil {
		t.Fatalf("FormatSource #1 failed: %+v", d1)
	}
	f2, d2 := FormatSource("f.ao", f1)
	if d2 != nil {
		t.Fatalf("FormatSource #2 failed: %+v", d2)
	}
	if f1 != f2 {
		t.Fatalf("FormatSource not idempotent:\n--- 1 ---\n%s\n--- 2 ---\n%s", f1, f2)
	}
}

func TestResultsTemplateAndPacking(t *testing.T) {
	ty := ResultsType([]ast.TypeRef{{Name: "i64"}, {Name: "str"}}, Span{})
	sd := ResultsTemplate(ty.Name)
	if sd == nil || len(sd.Fields) != 2 || sd.Fields[0].Name != "R0" || sd.Fields[1].Name != "R1" {
		t.Fatalf("unexpected ResultsTemplate: %+v", sd)
	}
	if ResultsTemplate("Results"+shadowMark+"1") != nil {
		t.Fatalf("expected nil for arity 1")
	}
	if ResultsTemplate("Other") != nil {
		t.Fatalf("expected nil for non-results name")
	}
}

func TestFreeScopeShadowing(t *testing.T) {
	src := `package main
func f(x i64) i64 {
    if x > 0 {
        x := 10
        return x
    }
    return x
}
`
	f, d := ParseFile("shadow.ao", src)
	if d != nil {
		t.Fatalf("ParseFile failed: %+v", d)
	}
	uses := freeUses("x", func(r *freeScope) { r.stmts(f.Funcs[0].Body) })
	// Outer x appears in `x > 0` and final `return x`, NOT in inner `return x` after `x := 10`.
	if len(uses) != 2 {
		t.Fatalf("expected 2 free uses of outer x, got %d", len(uses))
	}
}

func TestOpAssignAndIncCopyClosureTarget(t *testing.T) {
	cases := []struct {
		name string
		stmt string
	}{
		{"op_assign", "xs[S{f: func(x i64) i64 { return x }, n: 0}.n] += 1"},
		{"inc", "xs[S{f: func(x i64) i64 { return x }, n: 0}.n]++"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `package main
type S struct { f func(i64) i64; n i64 }
func f(mut xs []i64, x i64) i64 {
    ` + tc.stmt + `
    return x
}
`
			f, d := ParseFile(tc.name+".ao", src)
			if d != nil {
				t.Fatalf("ParseFile failed: %+v", d)
			}
			ia, ok := f.Funcs[0].Body[0].(*ast.IndexAssignStmt)
			if !ok {
				t.Fatalf("expected *ast.IndexAssignStmt, got %T", f.Funcs[0].Body[0])
			}
			var lhsClosures, rhsClosures []*ast.FnLitExpr
			ast.VisitExpr(ia.Index, func(e ast.Expr) {
				if fl, ok := e.(*ast.FnLitExpr); ok {
					lhsClosures = append(lhsClosures, fl)
				}
			}, nil)
			ast.VisitExpr(ia.Value, func(e ast.Expr) {
				if fl, ok := e.(*ast.FnLitExpr); ok {
					rhsClosures = append(rhsClosures, fl)
				}
			}, nil)
			if len(lhsClosures) != 1 || len(rhsClosures) != 1 {
				t.Fatalf("expected 1 closure on each side, got lhs=%d rhs=%d", len(lhsClosures), len(rhsClosures))
			}
			if lhsClosures[0] == rhsClosures[0] {
				t.Fatalf("LHS and RHS share the same *ast.FnLitExpr pointer")
			}
			lhsStmts := map[ast.Stmt]bool{}
			lhsExprs := map[ast.Expr]bool{}
			ast.VisitStmts(lhsClosures[0].Body, func(e ast.Expr) { lhsExprs[e] = true }, func(s ast.Stmt) { lhsStmts[s] = true })
			ast.VisitStmts(rhsClosures[0].Body, func(e ast.Expr) {
				if lhsExprs[e] {
					t.Fatalf("LHS and RHS closure bodies share Expr pointer %T", e)
				}
			}, func(s ast.Stmt) {
				if lhsStmts[s] {
					t.Fatalf("LHS and RHS closure bodies share Stmt pointer %T", s)
				}
			})
		})
	}
}
