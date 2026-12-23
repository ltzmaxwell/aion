package main

import (
	"runtime"
	"strings"
	"testing"
)

// Every line builds on the value of the one before, twice. A name, walk or z3 question that
// spells the value out doubles each time; 40 lines used more than 5 GB.
func TestCheckMemoryOnNestedProducts(t *testing.T) {
	const helper = "func sq(y i64) i64 ensures result == y * y { return y * y }\n" +
		"type P struct {\n    a i64\n}\nfunc bump(mut p P) { p.a = p.a * p.a }\n"
	prog := func(ensures, first, step, result string, n int) string {
		return helper + "func f(x0 i64, y0 i64) i64\n    ensures " + ensures + "\n{\n    " + first + "\n" +
			strings.Repeat("    "+step+"\n", n) + "    return " + result + "\n}\nfunc main() i64 { return 0 }\n"
	}
	for _, c := range []struct{ name, ensures, first, step, result string }{
		{"square", "result == result", "var x = x0", "x = x * x", "x"},
		{"sum cancels", "result == result", "var x = x0", "x = x * x + x - x", "x"},
		{"many terms", "result == result", "var x = x0", "x = x * x + x * 3 + x / 7", "x"},
		{"division", "result == result", "var x = x0", "x = x / (x + 3)", "x"},
		{"remainder", "result == result", "var x = x0", "x = x % (x + 3)", "x"},
		{"promise to test", "result >= 0", "var x = x0", "x = x * x", "x"},
		{"promise with or", "result >= 0 || result < y0", "var x = x0", "x = x * x", "x"},
		{"call", "result == result", "var x = x0", "x = sq(x)", "x"},
		{"field of a helper", "result == result", "var p = P{a: x0}", "bump(mut p)", "p.a"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Doubling makes 21 lines cost 16 times what 17 do: that fails before 40 does harm.
			limit := uint64(100)
			for _, n := range []int{12, 17, 21, 40} {
				f := r3File(t, prog(c.ensures, c.first, c.step, c.result, n))
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				obs, diag := proveFile(f)
				if _, err := emitSMT(f); err != nil {
					t.Fatal(err)
				}
				runtime.ReadMemStats(&after)
				used := (after.TotalAlloc - before.TotalAlloc) >> 20
				t.Logf("%d lines: %d MB", n, used)
				if diag != nil || len(obs) == 0 {
					t.Fatalf("%d lines: %v, %d promises", n, diag, len(obs))
				}
				if used > limit {
					t.Fatalf("%d lines used %d MB, limit %d", n, used, limit)
				}
				switch n {
				case 17:
					limit = 4*used + 20
				case 21:
					limit = 16*used + 100
				}
			}
		})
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
