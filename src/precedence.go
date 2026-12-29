package main

import (
	"fmt"
	"strings"
)

// goBitArithPrec maps operators in Go's precedence levels 4 and 5; all other ops return 0.
func goBitArithPrec(op string) int {
	switch op {
	case "+", "-", "|", "^":
		return 4
	case "*", "/", "%", "<<", ">>", "&":
		return 5
	}
	return 0
}

// precConflict reports whether parent and an unparenthesized child in Go levels 4-5 group
// differently in Go and Aion (left child needs Go(child) >= Go(parent); right needs >).
func precConflict(parent, child string, isRight bool) bool {
	gp, gc := goBitArithPrec(parent), goBitArithPrec(child)
	if gp == 0 || gc == 0 {
		return false
	}
	if isRight {
		return gc <= gp
	}
	return gc < gp
}

// checkBitArithPrec rejects a maximal unparenthesized run of level 6-11 ops whose Go and Aion
// parse trees differ, printing both whole-run groupings when the run has at most 8 operators.
func (p *Parser) checkBitArithPrec(root Expr) *Diagnostic {
	b, ok := root.(*BinaryExpr)
	if !ok || p.paren[b] || goBitArithPrec(b.Op) == 0 {
		return nil
	}
	if !p.hasPrecConflict(b) {
		return nil
	}
	var atoms, ops []string
	p.flattenBitArith(b, &atoms, &ops)
	if len(ops) > 8 {
		return p.fail(b.Span, "E001_PARSE_ERROR", fmt.Sprintf("ambiguous precedence across %d operators (Go and Aion group them differently); add parentheses", len(ops)))
	}
	goStr := formatGroupedByPrec(atoms, ops, goBitArithPrec)
	aionStr := formatGroupedByPrec(atoms, ops, opLevel)
	return p.fail(b.Span, "E001_PARSE_ERROR", fmt.Sprintf("ambiguous precedence: Go reads '%s', older Aion read '%s'; add parentheses", goStr, aionStr))
}

func (p *Parser) hasPrecConflict(b *BinaryExpr) bool {
	if lb, ok := b.Left.(*BinaryExpr); ok && !p.paren[lb] && goBitArithPrec(lb.Op) > 0 {
		if precConflict(b.Op, lb.Op, false) || p.hasPrecConflict(lb) {
			return true
		}
	}
	if rb, ok := b.Right.(*BinaryExpr); ok && !p.paren[rb] && goBitArithPrec(rb.Op) > 0 {
		if precConflict(b.Op, rb.Op, true) || p.hasPrecConflict(rb) {
			return true
		}
	}
	return false
}

func (p *Parser) flattenBitArith(e Expr, atoms, ops *[]string) {
	if b, ok := e.(*BinaryExpr); ok && !p.paren[b] && goBitArithPrec(b.Op) > 0 {
		p.flattenBitArith(b.Left, atoms, ops)
		*ops = append(*ops, b.Op)
		p.flattenBitArith(b.Right, atoms, ops)
		return
	}
	*atoms = append(*atoms, shortAtomLabel(e))
}

func shortAtomLabel(e Expr) string {
	if t, ok := e.(*TryExpr); ok {
		s := shortAtomLabel(t.X) + "?"
		if len(s) > 16 {
			return "(...)"
		}
		return s
	}
	s := formatExprShort(e)
	if len(s) > 16 || strings.Contains(s, "#") {
		return "(...)"
	}
	if _, isBin := e.(*BinaryExpr); isBin {
		return "(" + s + ")"
	}
	return s
}

// formatGroupedByPrec parenthesizes a flat left-associative run under the given precedence table.
func formatGroupedByPrec(atoms, ops []string, prec func(string) int) string {
	var build func(lo, hi int, top bool) string
	build = func(lo, hi int, top bool) string {
		if lo == hi {
			return atoms[lo]
		}
		k := lo
		minP := prec(ops[lo])
		for i := lo + 1; i < hi; i++ {
			if pi := prec(ops[i]); pi <= minP {
				minP = pi
				k = i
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
