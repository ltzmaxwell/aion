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
