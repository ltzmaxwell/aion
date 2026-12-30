package ast

import "testing"

func TestASTFormatAndWalkers(t *testing.T) {
	expr := &BinaryExpr{
		Op:    "+",
		Left:  &IntLitExpr{Val: 1},
		Right: &BinaryExpr{Op: "&", Left: &IdentExpr{Name: "a"}, Right: &IntLitExpr{Val: 3}},
	}
	if got := FormatExprShort(expr); got != "1 + (a & 3)" {
		t.Fatalf("FormatExprShort = %q, want %q", got, "1 + (a & 3)")
	}
	if got := FormatTypeRef(TypeRef{Name: "Map", DType: "str:Slice:u8"}); got != "Map[str, []u8]" {
		t.Fatalf("FormatTypeRef = %q", got)
	}
	var seen int
	VisitExpr(expr, func(Expr) { seen++ }, nil)
	if seen != 5 {
		t.Fatalf("VisitExpr visited %d nodes, want 5", seen)
	}
}
