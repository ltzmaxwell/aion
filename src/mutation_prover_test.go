package main

import (
	"strings"
	"testing"
)

// Prover checks that planted bugs (eval/mutation) showed no test depended on.

// x != 0 at the edge of x's range leaves a live path, so the false promise
// must be refused, not proved as dead code.
func TestProverMutNotEqualAtRangeEdge(t *testing.T) {
	for _, req := range []string{"x >= -5 && x <= 0 && x != 0", "x >= 0 && x <= 5 && x != 0"} {
		src := "package mutprover\n\nfunc edge(x i64) i64\n\trequires " + req +
			"\n\tensures result > 100\n{\n\treturn x\n}\n"
		_, d, _ := parseCheckProve(t, src)
		if d == nil || d.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
			t.Errorf("requires %s: false promise not refused: %+v", req, d)
		}
	}
}

// boxInfeasible says "no input reaches here" only when that is true.
func TestProverMutBoxInfeasibleEdges(t *testing.T) {
	x := func(k int64) lin { return lin{c: map[string]int64{"x": 1}, k: k} }
	rng := func(lo, hi int64) box { return box{"x": {lo: lo, hi: hi}} }
	for _, tc := range []struct {
		bx   box
		f    cons
		want bool
	}{
		{rng(0, 0), cons{x(0), "!="}, true},
		{rng(-5, 0), cons{x(0), "!="}, false},
		{rng(0, 5), cons{x(0), "!="}, false},
		{rng(-5, -1), cons{x(0), ">="}, true},
		{rng(-5, 0), cons{x(0), ">="}, false},
		{rng(1, 5), cons{x(0), "=="}, true},
		{rng(-5, -1), cons{x(0), "=="}, true},
		{rng(0, 5), cons{x(0), "=="}, false},
		{rng(-5, 0), cons{x(0), "=="}, false},
		{rng(2, 1), cons{x(0), ">="}, true},
	} {
		if got := boxInfeasible(tc.bx, []cons{tc.f}); got != tc.want {
			t.Errorf("box %v fact %v %s: infeasible=%v, want %v", tc.bx, tc.f.L, tc.f.op, got, tc.want)
		}
	}
}

// A runtime-checked `ensures` can trap, so `nopanic` needs it proven.
func TestProverMutNopanicNeedsProvenEnsures(t *testing.T) {
	for _, fn := range []string{
		"func g(x i64) i64 nopanic { return x }\nfunc f(x i64) i64 ensures result >= 0 nopanic { return g(x) }\n",
		"func f(x i64) i64 ensures result >= 0 nopanic { return labs(x) }\n",
	} {
		_, _, d := judge(t, nopanicHead+fn)
		if d == nil || d.ErrorCode != "E314_NOPANIC_UNPROVEN" || !strings.Contains(d.Message, "`ensures` is not proven") {
			t.Errorf("%s: want E314 for the unproven ensures, got %v", fn, d)
		}
	}
}

// Calling a by-value method on a Ref copies the struct, which stops if the
// Ref is nil, so `nopanic` must refuse it.
func TestProverMutNopanicRefAsValue(t *testing.T) {
	fn := "func (c Cell) get_v() i64 nopanic { return c.v }\nfunc f(r Ref[Cell]) i64 nopanic { return r.get_v() }\n"
	_, _, d := judge(t, nopanicHead+fn)
	if d == nil || d.ErrorCode != "E314_NOPANIC_UNPROVEN" || !strings.Contains(d.Message, "a Ref is used here as a Cell") {
		t.Errorf("want E314 for a Ref used as a Cell, got %v", d)
	}
}

// box.refutes says "this can never hold" only when that is true.
func TestProverMutBoxRefutesEdges(t *testing.T) {
	x := lin{c: map[string]int64{"x": 1}}
	rng := func(lo, hi int64) box { return box{"x": {lo: lo, hi: hi}} }
	for _, tc := range []struct {
		bx   box
		op   string
		want bool
	}{
		{rng(0, 0), "!=", true},
		{rng(0, 1), "!=", false},
		{rng(-1, 0), "!=", false},
		{rng(-5, -1), ">=", true},
		{rng(-5, 0), ">=", false},
		{rng(1, 5), "==", true},
		{rng(0, 5), "==", false},
	} {
		if got := tc.bx.refutes(cons{x, tc.op}); got != tc.want {
			t.Errorf("box %v: refutes(x %s 0)=%v, want %v", tc.bx, tc.op, got, tc.want)
		}
	}
}
