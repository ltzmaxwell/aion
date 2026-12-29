package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func goExprShape(e ast.Expr, top bool) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.BasicLit:
		return x.Value
	case *ast.ParenExpr:
		return "(" + goExprShape(x.X, true) + ")"
	case *ast.BinaryExpr:
		s := goExprShape(x.X, false) + " " + x.Op.String() + " " + goExprShape(x.Y, false)
		if top {
			return s
		}
		return "(" + s + ")"
	}
	return fmt.Sprintf("%T", e)
}

func aionExprShape(e Expr, top bool) string {
	switch x := e.(type) {
	case *IdentExpr:
		return x.Name
	case *IntLitExpr:
		return fmt.Sprintf("%d", x.Val)
	case *BinaryExpr:
		s := aionExprShape(x.Left, false) + " " + x.Op + " " + aionExprShape(x.Right, false)
		if top {
			return s
		}
		return "(" + s + ")"
	}
	return fmt.Sprintf("%T", e)
}

// oldAionShape computes the legacy SPEC §1.3 grouping independently of src/precedence.go.
func oldAionShape(atoms, ops []string) string {
	prec := map[string]int{"|": 6, "^": 7, "&": 8, "<<": 9, ">>": 9, "+": 10, "-": 10, "*": 11, "/": 11, "%": 11}
	var build func(lo, hi int, top bool) string
	build = func(lo, hi int, top bool) string {
		if lo == hi {
			return atoms[lo]
		}
		k, minP := lo, prec[ops[lo]]
		for i := lo + 1; i < hi; i++ {
			if p := prec[ops[i]]; p <= minP {
				minP, k = p, i
			}
		}
		s := build(lo, k, false) + " " + ops[k] + " " + build(k+1, hi, false)
		if top {
			return s
		}
		return "(" + s + ")"
	}
	return build(0, len(ops), true)
}

// Exhaustive check over all 2-, 3-, and 4-operator chains against go/parser (11,100 cases).
func TestPrecedenceGuardExhaustiveAgainstGo(t *testing.T) {
	t.Parallel()
	ops := []string{"|", "^", "&", "<<", ">>", "+", "-", "*", "/", "%"}
	atoms := []string{"a", "b", "c", "d", "e"}
	check := func(chain []string) {
		var sb strings.Builder
		sb.WriteString(atoms[0])
		for i, op := range chain {
			sb.WriteString(" ")
			sb.WriteString(op)
			sb.WriteString(" ")
			sb.WriteString(atoms[i+1])
		}
		expr := sb.String()
		ge, err := parser.ParseExpr(expr)
		if err != nil {
			t.Fatalf("go/parser failed on %q: %v", expr, err)
		}
		goShape := goExprShape(ge, true)
		legacyShape := oldAionShape(atoms[:len(chain)+1], chain)
		src := "package main\nfunc f(a i64, b i64, c i64, d i64, e i64) i64 { return " + expr + " }\n"
		f, d := parseFile("prec.ao", src)
		if d == nil {
			ret := f.Funcs[0].Body[0].(*ReturnStmt).Value
			aoShape := aionExprShape(ret, true)
			if aoShape != goShape {
				t.Fatalf("silent mismatch on %q: Aion=%q Go=%q", expr, aoShape, goShape)
			}
			return
		}
		if d.ErrorCode != "E001_PARSE_ERROR" {
			t.Fatalf("%q: want E001_PARSE_ERROR, got %s: %s", expr, d.ErrorCode, d.Message)
		}
		if legacyShape == goShape {
			t.Fatalf("%q: over-refused (Go and legacy Aion agree on %q): %s", expr, goShape, d.Message)
		}
		wantHint := "Go reads '" + goShape + "', older Aion read '" + legacyShape + "'"
		if !strings.Contains(d.Message, wantHint) {
			t.Fatalf("%q: message %q missing %q", expr, d.Message, wantHint)
		}
	}
	for _, o1 := range ops {
		for _, o2 := range ops {
			check([]string{o1, o2})
			for _, o3 := range ops {
				check([]string{o1, o2, o3})
				for _, o4 := range ops {
					check([]string{o1, o2, o3, o4})
				}
			}
		}
	}
}

func TestPrecedenceGuardAcceptedAndRefusedForms(t *testing.T) {
	t.Parallel()
	refused := []struct {
		name string
		src  string
		want string
	}{
		{"add-shl", "package main\nfunc f(x i64) i64 { return x + 1 << 3 }\n", "Go reads 'x + (1 << 3)'"},
		{"and-add", "package main\nfunc f(y i64) i64 { return y & 3 + 1 }\n", "Go reads '(y & 3) + 1'"},
		{"and-shl", "package main\nfunc f(a i64) i64 { return a & 1 << 3 }\n", "Go reads '(a & 1) << 3'"},
		{"or-xor", "package main\nfunc f(b i64) i64 { return b | 3 ^ 1 }\n", "Go reads '(b | 3) ^ 1'"},
		{"or-add", "package main\nfunc f(a i64, b i64, c i64) i64 { return c | a + b }\n", "Go reads '(c | a) + b'"},
		{"three-op-and-shl-add", "package main\nfunc f() i64 { return 7 & 1 << 3 + 4 }\n", "Go reads '((7 & 1) << 3) + 4'"},
		{"three-op-or-xor-add", "package main\nfunc f() i64 { return 1 | 1 ^ 1 + 2 }\n", "Go reads '((1 | 1) ^ 1) + 2'"},
		{"user-var-order", "package main\nfunc f(a i64, b i64, c i64) i64 { return c >> b + a }\n", "Go reads '(c >> b) + a'"},
		{"math-bits-popcount", "package main\nfunc f(x i64, m0 i64, m i64) i64 { return x>>1&(m0&m) + x&(m0&m) }\n", "Go reads '((x >> 1) & (m0 & m)) + (x & (m0 & m))'"},
		{"paren-then-conflict", "package main\nfunc f(a i64, b i64) i64 { return (a + b) << 3 + 1 }\n", "Go reads '((a + b) << 3) + 1'"},
		{"unary-left", "package main\nfunc f(a i64, b i64) i64 { return -a + b << 2 }\n", "Go reads '-a + (b << 2)'"},
		{"mul-add-shl", "package main\nfunc f(a i64, b i64, c i64, d i64) i64 { return a * b + c << d }\n", "Go reads '(a * b) + (c << d)'"},
		{"nested-in-parens", "package main\nfunc f(a i64, b i64, c i64, d i64) i64 { return a + (b | c + d) }\n", "Go reads '(b | c) + d'"},
		{"in-contract", "package main\nfunc f(a i64) i64 ensures result == a + 1 << 2 { return 0 }\n", "Go reads 'a + (1 << 2)'"},
		{"in-const", "package main\nconst K = 1 + 1 << 3\n", "Go reads '1 + (1 << 3)'"},
		{"in-closure", "package main\nfunc f() i64 { g := func(x i64) i64 { return x + 1 << 2 }\n return g(1) }\n", "Go reads 'x + (1 << 2)'"},
		{"try-expr-atom", "package main\nfunc g() Result[i64, str] { return Ok(1) }\nfunc f() Result[i64, str] { return Ok(g()? + 1 << 2) }\n", "Go reads 'g()? + (1 << 2)'"},
		{"slice-lit-atom", "package main\nfunc f() i64 { return []i64{1}[0] + 1 << 2 }\n", "Go reads '(...) + (1 << 2)'"},
		{"long-chain", "package main\nfunc f(a i64) i64 { return a + a << a + a << a + a << a + a << a + a }\n", "ambiguous precedence across 9 operators"},
	}
	for _, tc := range refused {
		_, d := parseFile("t.ao", tc.src)
		if d == nil {
			t.Errorf("%s: expected E001_PARSE_ERROR, parsed cleanly", tc.name)
			continue
		}
		if d.ErrorCode != "E001_PARSE_ERROR" || !strings.Contains(d.Message, tc.want) {
			t.Errorf("%s: got %s %q, want substring %q", tc.name, d.ErrorCode, d.Message, tc.want)
		}
	}

	accepted := []string{
		"package main\nfunc f(a i64, b i64, c i64) i64 { return a + b | c }\n",
		"package main\nfunc f(a i64, b i64, c i64) i64 { return a ^ b | c }\n",
		"package main\nfunc f(a i64, b i64, c i64) i64 { return a & b | c }\n",
		"package main\nfunc f(a i64, b i64, c i64) i64 { return a | b & c }\n",
		"package main\nfunc f(a i64, b i64, c i64) i64 { return a | b << c }\n",
		"package main\nfunc f(x i64) i64 { return x >> 8 & 0xff }\n",
		"package main\nfunc f(a i64, b i64, c i64) i64 { return a * b << c }\n",
		"package main\nfunc f(x i64) bool { return x & 3 == 0 }\n",
		"package main\nfunc f(a i64, b i64, c i64) i64 { return a + b * c }\n",
		"package main\nfunc f(a i64, b i64, c i64) i64 { return (a + b) << c }\n",
		"package main\nfunc f(a i64, b i64, c i64) i64 { return ((a + b)) << c }\n",
		"package main\nfunc f(a i64, b i64, c i64) i64 { return -(a + b) << c }\n",
		"package main\nfunc f(a i64) i64 { return -a << 2 }\n",
		"package main\nfunc f(a i64, b i64) i64 { var x = 1\n x <<= a + b\n x |= a + b\n x &= a << b\n return x }\n",
		"package main\nfunc f(a bool, b bool, c bool) bool { return a ==> b ==> c }\n",
		"package main\nfunc f(a Option[i64], b Option[i64], c i64) i64 { return a ?? b ?? c }\n",
	}
	for i, src := range accepted {
		if _, d := parseFile("ok.ao", src); d != nil {
			t.Errorf("accepted[%d]: unexpected error %s: %s", i, d.ErrorCode, d.Message)
		}
	}
}

func TestPrecedenceGuardFormatExprShort(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want string
	}{
		{"a ==> b ==> c", "a ==> b ==> c"},
		{"(x + 1) >> 1", "(x + 1) >> 1"},
		{"(a | b) ^ c", "(a | b) ^ c"},
		{"(a & 1) << 3", "(a & 1) << 3"},
		{"a + b | c", "a + b | c"},
		{"x >> 8 & 255", "x >> 8 & 255"},
	}
	for _, tc := range cases {
		got := formatExprShort(mustExpr(t, tc.in))
		if got != tc.want {
			t.Errorf("formatExprShort(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPrecedenceGuardCertOldClaimRejected(t *testing.T) {
	t.Parallel()
	src := "package main\nfunc Half(x i64) i64 requires (x + 1) >> 1 >= 0 ensures result == x { return x }\nfunc main() i64 { return Half(4) }\n"
	dir := writeTree(t, map[string]string{"half.ao": src})
	if _, errOut, code := runAionc(t, dir, "check", "--emit-cert", "half.json", "half.ao"); code != 0 {
		t.Fatalf("emit-cert failed: %s", errOut)
	}
	p := filepath.Join(dir, "half.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	wantClaim := `(x + 1) \u003e\u003e 1 \u003e= 0`
	if !strings.Contains(string(b), wantClaim) {
		t.Fatalf("new cert missing parenthesized claim:\n%s", string(b))
	}
	if _, errOut, code := runAionc(t, dir, "verify-cert", "half.ao", "half.json"); code != 0 {
		t.Fatalf("verify-cert on fresh cert failed: %s", errOut)
	}
	// Simulate an old-binary certificate storing the unparenthesized claim text.
	oldCert := strings.ReplaceAll(string(b), wantClaim, `x + 1 \u003e\u003e 1 \u003e= 0`)
	if oldCert == string(b) {
		t.Fatal("failed to construct old-format cert")
	}
	if err := os.WriteFile(p, []byte(oldCert), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := runAionc(t, dir, "verify-cert", "half.ao", "half.json"); code == 0 || !strings.Contains(errOut, "E304_CERT_INVALID") {
		t.Fatalf("expected E304_CERT_INVALID on old-format claim, got exit %d: %s", code, errOut)
	}
}
