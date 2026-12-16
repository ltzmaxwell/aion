package main

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

// A formula that is printed and read again must be the same formula.
func TestPrintedFormulaKeepsItsMeaning(t *testing.T) {
	if got := formatExprShort(mustExpr(t, "100 / (i - 10)")); got != "100 / (i - 10)" {
		t.Errorf("got %s", got)
	}
	r := rand.New(rand.NewSource(1))
	ops := strings.Fields("==> || && == != < <= > >= | ^ & << >> + - * / %")
	var gen func(depth int) Expr
	gen = func(depth int) Expr {
		if depth == 0 {
			return []Expr{&IdentExpr{Name: "a"}, &IntLitExpr{Val: 7, UVal: 7}, &IntLitExpr{Val: -3}, &FieldExpr{X: &IdentExpr{Name: "p"}, Field: "n"}}[r.Intn(4)]
		}
		switch r.Intn(7) {
		case 0:
			return &UnaryExpr{Op: []string{"-", "!"}[r.Intn(2)], X: gen(depth - 1)}
		case 1:
			return &CallExpr{Callee: "f", Args: []CallArg{{Expr: gen(depth - 1)}, {Expr: gen(depth - 1)}}}
		case 2:
			return &IndexExpr{Base: "xs", Index: gen(depth - 1)}
		case 3:
			return &SliceExpr{Base: "xs", Lo: gen(depth - 1), Hi: gen(depth - 1)}
		}
		return &BinaryExpr{Op: ops[r.Intn(len(ops))], Left: gen(depth - 1), Right: gen(depth - 1)}
	}
	for n := 0; n < 3000; n++ {
		e := gen(1 + r.Intn(4))
		text := formatExprShort(e)
		if got, want := shape(mustExpr(t, text)), shape(e); got != want {
			t.Fatalf("%s\n is read as %s\n     not as %s", text, got, want)
		}
	}
}

func mustExpr(t *testing.T, text string) Expr {
	t.Helper()
	f, d := parseFile("x.ao", "package main\nfunc f(x i64) bool ensures "+text+" { return true }\n")
	if d != nil {
		t.Fatalf("%s: %s", text, d.Message)
	}
	return f.Funcs[0].Contracts[0].Expr
}

// shape writes e with every parenthesis, independently of formatExprShort.
func shape(e Expr) string {
	switch x := e.(type) {
	case *IdentExpr:
		return x.Name
	case *IntLitExpr:
		if x.Val < 0 {
			return fmt.Sprintf("(-%d)", -x.Val)
		}
		return fmt.Sprint(x.Val)
	case *FieldExpr:
		return shape(x.X) + "." + x.Field
	case *UnaryExpr:
		in := shape(x.X)
		if n, err := strconv.ParseInt(strings.Trim(in, "()"), 10, 64); err == nil && x.Op == "-" { // the parser folds it
			return shape(&IntLitExpr{Val: -n})
		}
		return "(" + x.Op + in + ")"
	case *BinaryExpr:
		return "(" + shape(x.Left) + " " + x.Op + " " + shape(x.Right) + ")"
	case *CallExpr:
		s := x.Callee
		for _, a := range x.Args {
			s += "[" + shape(a.Expr) + "]"
		}
		return s
	case *IndexExpr:
		return x.Base + "[" + shape(x.Index) + "]"
	case *SliceExpr:
		return x.Base + "[" + shape(x.Lo) + ":" + shape(x.Hi) + "]"
	}
	return fmt.Sprintf("%T", e)
}
