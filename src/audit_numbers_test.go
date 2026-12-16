package main

import (
	"strings"
	"testing"
)

func numProg(decls, body string) string {
	return "package main\n" + decls + "\nfunc main() i64 {\n" + body + "\n    return 0\n}\n"
}

// Constants, variables and literals follow one rule for mixed and inexact numbers (SPEC 3.4).
func TestMixedNumbersAreExact(t *testing.T) {
	t.Parallel()
	const big, two53 = "9007199254740993", "9007199254740992.0"
	eq := func(cond string) string {
		return "    if " + cond + " { print_str(\"yes\") } else { print_str(\"no\") }"
	}
	for _, tc := range []struct{ name, decls, body, want string }{
		{"min % -1", "const M = -9223372036854775807 - 1\nconst R = M % -1", "    print_i64(R)", "0"},
		{"u64 + negative", "const U u64 = 5\nconst N i64 = -3\nconst V = U + N", "    print_i64(i64(V))", "2"},
		{"literal == literal", "", eq(big + " == " + two53), "no"},
		{"const == literal", "const N i64 = " + big + "\nconst B = N == " + two53, eq("B"), "no"},
		{"i64 == f64", "", "    var n i64 = " + big + "\n    var f f64 = " + two53 + "\n" + eq("n == f"), "no"},
		{"i64 > f64", "", "    var n i64 = " + big + "\n    var f f64 = " + two53 + "\n" + eq("n > f && f < n && n != f && !(n <= f) && !(f >= n)"), "yes"},
		{"i64 max < 2^63", "", "    var n i64 = 9223372036854775807\n    var f f64 = 9223372036854775808.0\n" + eq("n < f && f > n"), "yes"},
		{"u64 max < 2^64", "", "    var n u64 = 18446744073709551615\n    var f f64 = 18446744073709551616.0\n" + eq("n < f && !(n == f)"), "yes"},
		{"u64 and a negative float", "", "    var n u64 = 0\n    var f f64 = -0.5\n" + eq("n > f && f <= n"), "yes"},
		{"fractions", "", "    var n i64 = -3\n    var f f64 = -3.5\n" + eq("n > f && n != f && f < n"), "yes"},
		{"NaN", "", "    var n i64 = 3\n    var f = f64_nan()\n" + eq("n == f || n < f || n >= f || f <= n"), "no"},
		{"NaN is different", "", "    var n i64 = 3\n    var f = f64_nan()\n" + eq("n != f"), "yes"},
		{"i32 == f32", "", "    var n i32 = 16777217\n    var g f32 = 16777216.0\n" + eq("n == g"), "no"},
		{"i32 == literal", "", "    var n i32 = 16777217\n" + eq("n == 16777216.0"), "no"},
		{"f32 == literal", "", "    var g f32 = 0.1\n" + eq("g == 0.1"), "yes"},
		{"f32 const == literal", "const G f32 = 0.1\nconst B = G == 0.1", eq("B"), "yes"},
		{"cast rounds once", "const X = f32(9007199791611905)", "    var n i64 = 9007199791611905\n" + eq("f32(n) == X"), "yes"},
		{"exact large literal", "const F f64 = 9007199254740994", "    var f f64 = 9007199254740994\n" + eq("f == F"), "yes"},
		{"cast to f32 is allowed", "", "    var g = f32(1e300)\n" + eq("f64_is_inf(f64(g))"), "yes"},
		{"large f64 literal", "", "    var f f64 = 1e200 * 1e100\n" + eq("f > 1e299"), "yes"},
	} {
		out, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": numProg(tc.decls, tc.body)}), "run", "a.ao")
		if code != 0 || strings.TrimSpace(out) != tc.want {
			t.Errorf("%s: want %s, got rc=%d %s%s", tc.name, tc.want, code, out, errOut)
		}
	}
	for _, tc := range []struct{ name, decls, body, why string }{
		{"u64 & negative", "const U u64 = 5\nconst N i64 = -3\nconst V = U & N", "", "cannot hold -3"},
		{"u64 too large for i64", "const U u64 = 18446744073709551615\nconst V = U + (-9223372036854775807)", "", "cannot hold 18446744073709551615"},
		{"f64 const", "const F f64 = " + big, "", "exactly"},
		{"f32 const", "const F f32 = 16777217", "", "exactly"},
		{"const sum", "const F = " + big + " + 1.0", "", "exactly"},
		{"f64 variable", "", "    var f f64 = " + big, "exactly"},
		{"f32 variable", "", "    var g f32 = 1e300", "too large for f32"},
		{"inferred f32", "", "    x := 1e300", "too large for f32"},
		{"f32 argument", "func h(g f32) i64 { return 0 }", "    h(-1e300)", "too large for f32"},
		{"f32 field", "type P struct { g f32 }", "    p := P{g: 1e300}", "too large for f32"},
		{"f32 element", "", "    var xs = make([]f32, 1)\n    xs[0] = 1e39", "too large for f32"},
		{"f32 result", "func r() f32 { return 1e300 }", "", "too large for f32"},
		{"f32 sum", "", "    var g f32 = 1.0\n    g = g + 1e300", "too large for f32"},
		{"f32 comparison", "", "    var g f32 = 1.0\n    if g == 1e300 { return 1 }", "too large for f32"},
	} {
		_, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": numProg(tc.decls, tc.body)}), "check", "a.ao")
		if code == 0 || !strings.Contains(errOut, tc.why) {
			t.Errorf("%s: want a refusal with %q, got rc=%d %s", tc.name, tc.why, code, errOut)
		}
	}
}

func TestGnoComparesIntegersWithFloatsExactly(t *testing.T) {
	t.Parallel()
	src := "package main\nfunc lt(n i64, f f64) bool { return n < f }\nfunc gt(f f64, u u64) bool { return f > u }\nfunc small(n i32) bool { return n < 3.5 }\n"
	out, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": src}), "emit-gno", "a.ao")
	for _, want := range []string{"_aion_cmp_i64_f64(n, float64(f)) < 0", "_aion_cmp_u64_f64(u, float64(f)) < 0", "float64(n) < float64(3.5)"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("rc=%d, %q is not in\n%s%s", code, want, out, errOut)
		}
	}
}

// The model must not take the exact comparison for the one with a rounded integer.
func TestViperKeepsExactAndRoundedComparisonsApart(t *testing.T) {
	if findExecOnCommonPath("java") == "" || findViperLocalJar("") == "" {
		t.Skip("no local Viper (Java and the Silicon jar) on this machine")
	}
	prog := func(pre string) string {
		return "package main\nfunc same(n i64, f f64) i64\n" + pre + "    ensures result == 1\n{\n    if n == f {\n        if f64(n) == f { return 1 }\n        return 0\n    }\n    if f64(n) == f { return 0 }\n    return 1\n}\nfunc main() i64 { return 0 }\n"
	}
	for pre, ok := range map[string]bool{"": false, "    requires n >= 0 && n <= 9007199254740992\n": true} {
		out, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": prog(pre)}), "check", "--viper", "a.ao")
		if (code == 0) != ok {
			t.Errorf("%q: rc=%d %s%s", pre, code, out, errOut)
		}
	}
}

func TestKernelRefusesAComparisonThatRounds(t *testing.T) {
	t.Parallel()
	for limit, ok := range map[string]bool{"3": true, "i": false, "16777217": false} {
		src := "package main\n@kernel\nfunc k(mut out []f32, xs []f32, n i64)\n    requires n >= 0 && len(out) >= n && len(xs) >= n\n{\n    var i = 0\n    for i < n {\n        if xs[i] < " + limit + " { out[i] = 1.0 }\n        i = i + 1\n    }\n}\nfunc main() i64 { return 0 }\n"
		out, errOut, _ := runAionc(t, writeTree(t, map[string]string{"a.ao": src}), "emit-metal", "a.ao")
		if refused := strings.Contains(out+errOut, "may lose digits"); refused == ok {
			t.Errorf("xs[i] < %s: %s%s", limit, out, errOut)
		}
	}
}
