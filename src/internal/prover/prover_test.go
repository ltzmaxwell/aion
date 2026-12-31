package prover

import (
	"math"
	"math/big"
	"os"
	"testing"

	"aionc/internal/checker"
	"aionc/internal/ir"
	"aionc/internal/syntax"
)

func parseCheckForProverTest(t *testing.T, src string) *ir.File {
	t.Helper()
	af, d := syntax.ParseFile("prover_test.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %+v", d)
	}
	f := &ir.File{File: *af}
	if d := checker.LowerUnit(f); d != nil {
		t.Fatalf("LowerUnit failed: %+v", d)
	}
	if d := checker.CheckAndLower(f); d != nil {
		t.Fatalf("CheckAndLower failed: %+v", d)
	}
	return f
}

func TestProverPositiveAndNegativePostcondition(t *testing.T) {
	okFile := parseCheckForProverTest(t, `package main
func inc(x i64) i64
	requires x >= 0 && x < 100
	ensures result == x + 1
{
	return x + 1
}
func main() i64 { return inc(5) }
`)
	obs, d := ProveFile(okFile)
	if d != nil {
		t.Fatalf("expected proof to succeed, got %+v", d)
	}
	if len(obs) == 0 || len(okFile.ProvedObligations()) != len(obs) {
		t.Fatalf("expected MarkProved obligations recorded, obs=%d proved=%d", len(obs), len(okFile.ProvedObligations()))
	}

	badFile := parseCheckForProverTest(t, `package main
func bad(x i64) i64
	requires x >= 0
	ensures result > x
{
	return x
}
func main() i64 { return bad(1) }
`)
	if _, d := ProveFile(badFile); d == nil || d.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
		t.Fatalf("expected E302_POSTCONDITION_UNPROVEN, got %+v", d)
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

// A long value is named by a fingerprint: equal values must stay equal, others must not meet.
func TestLongProductsStayApart(t *testing.T) {
	build := func(kind string, start lin, add int64, n int) lin {
		x := start
		for i := 0; i < n; i++ {
			y, ok := x.safeAdd(linConst(add))
			if !ok {
				t.Fatal("overflow")
			}
			x = linVar(registerNIAAtom(kind, x, y))
		}
		return x
	}
	x, y := linVar("x"), linVar("y")
	x1, _ := x.safeAdd(linConst(1))
	const n = 30
	values := []lin{build("mul", x, 0, n), build("mul", y, 0, n), build("mul", x1, 0, n), build("mul", x, 1, n),
		build("mul", x, 0, n-1), build("div", x, 0, n), build("mod", x, 0, n)}
	for i, a := range values {
		for j, b := range values {
			d, ok := safeSubLin(a, b)
			if same := ok && d.isConst(); same != (i == j) {
				t.Errorf("values %d and %d: same = %v", i, j, same)
			}
		}
	}
	if again := build("mul", x, 0, n); !linEqual(again, values[0]) {
		t.Error("the same value got two names")
	}
	if got, ok := substLin(values[1], map[string]lin{"y": x}); !ok || !linEqual(got, values[0]) {
		t.Error("y replaced by x is not the value built from x")
	}
	if v, ok := evalLinVal(values[0], map[string]int64{"x": -1}); !ok || v != 1 {
		t.Errorf("value at x = -1: %d, %v", v, ok)
	}
	if _, ok := evalLinVal(values[0], map[string]int64{"x": 3}); ok {
		t.Error("a number that does not fit was accepted")
	}
	if _, ok := buildSMTQuery(box{}, nil, cons{values[0], ">="}); ok {
		t.Error("a question of more than a billion terms was written out")
	}
	if _, ok := buildSMTQuery(box{}, nil, cons{x, ">="}); !ok {
		t.Error("a small question was refused")
	}
}

func TestEmptyDivisorBigLinRangeNoPanic(t *testing.T) {
	bb := map[string]bigIval{
		"a": {lo: big.NewInt(0), hi: big.NewInt(10)},
		"b": {lo: big.NewInt(1), hi: big.NewInt(0)},
	}
	vt := map[string]string{"a": "i64", "b": "i64"}
	divAtom := registerNIAAtom("div", linVar("a"), linVar("b"))
	modAtom := registerNIAAtom("mod", linVar("a"), linVar("b"))
	bigLinRange(linVar(divAtom), bb, vt)
	_, mhi, _, hiInf := bigLinRange(linVar(modAtom), bb, vt)
	if !hiInf && mhi.Sign() < 0 {
		t.Fatalf("mod on empty divisor interval produced negative upper bound %v", mhi)
	}
}

func TestZ3DirectSolverUnits(t *testing.T) {
	if smtInt(math.MinInt64) != "(- 9223372036854775808)" {
		t.Fatalf("smtInt(MinInt64) = %q, want (- 9223372036854775808)", smtInt(math.MinInt64))
	}
	z3 := findZ3Binary()
	if z3 == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("z3 binary not found in CI environment")
		}
		t.Skip("z3 not installed locally; skipping direct Z3 unit test")
	}
	facts := []cons{
		{L: lin{c: map[string]int64{"a": 1, "b": 1}, k: -10}, op: ">="},
		{L: lin{c: map[string]int64{"b": 1, "c": 1}, k: -10}, op: ">="},
		{L: lin{c: map[string]int64{"a": 1, "c": 1}, k: -10}, op: ">="},
	}
	targetTrue := cons{L: lin{c: map[string]int64{"a": 1, "b": 1, "c": 1}, k: -15}, op: ">="}
	proven, refuted, cex, used := tryZ3Check(box{}, facts, targetTrue)
	if !used || !proven || refuted {
		t.Fatalf("expected Z3 to prove 3-var LIA obligation, got proven=%v refuted=%v used=%v cex=%v", proven, refuted, used, cex)
	}
	targetFalse := cons{L: lin{c: map[string]int64{"a": 1, "b": 1, "c": 1}, k: -16}, op: ">="}
	proven, refuted, cex, used = tryZ3Check(box{}, facts, targetFalse)
	if !used || proven || !refuted || len(cex) == 0 {
		t.Fatalf("expected Z3 to refute a+b+c>=16 with counterexample, got proven=%v refuted=%v used=%v cex=%v", proven, refuted, used, cex)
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

// box.rng and box.refutes must not depend on Go's randomized map iteration order
// when intermediate partial sums cross MinInt64/MaxInt64 (e.g. a + b - 1 with a=MinInt64, b=1).
func TestBoxRngOrderIndependent(t *testing.T) {
	bx := box{
		"a": {lo: math.MinInt64, hi: math.MinInt64},
		"b": {lo: 1, hi: 1},
	}
	L := lin{c: map[string]int64{"a": 1, "b": 1}, k: -1}
	for i := 0; i < 200; i++ {
		lo, hi, loInf, hiInf := bx.rng(L)
		if loInf || hiInf || lo != math.MinInt64 || hi != math.MinInt64 {
			t.Fatalf("iter %d: rng=(%d,%d,%v,%v), want (MinInt64,MinInt64,false,false)", i, lo, hi, loInf, hiInf)
		}
		if !bx.refutes(cons{L: L, op: ">="}) {
			t.Fatalf("iter %d: box.refutes failed on a+b-1 >= 0", i)
		}
	}
}

func TestSettleNopanicFailsClosedWithoutViperHost(t *testing.T) {
	SetHost(Host{})
	defer SetHost(Host{})
	f := parseCheckForProverTest(t, `package main
func div_unsafe(a i64, b i64) i64 nopanic {
	return a / b
}
func main() i64 { return div_unsafe(10, 2) }
`)
	obs, d := ProveFile(f)
	if d != nil {
		t.Fatalf("unexpected ProveFile diag: %+v", d)
	}
	cfg := ViperConfig{Backend: "silicon"}
	if nd := SettleNopanic(f, obs, &cfg); nd == nil || nd.ErrorCode != "E314_NOPANIC_UNPROVEN" {
		t.Fatalf("expected E314_NOPANIC_UNPROVEN when Viper Host is unset, got %+v", nd)
	}
}
