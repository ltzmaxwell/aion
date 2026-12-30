package main

import (
	"strings"
	"testing"
)

// TestViperF64InfSignDistinction verifies Viper distinguishes +Inf from -Inf
// and evaluates the sign argument (catching stops inside f64_inf's argument).
func TestViperF64InfSignDistinction(t *testing.T) {
	t.Parallel()
	check := func(name, src string, wantViperFail bool) {
		t.Helper()
		f, pd := parseFile(name, src)
		if pd != nil {
			t.Fatalf("%s parse: %+v", name, pd)
		}
		if d := checkAndLower(f); d != nil {
			t.Fatalf("%s checkAndLower: %+v", name, d)
		}
		vpr, err := emitViper(f)
		if err != nil {
			t.Fatalf("%s emitViper: %v", name, err)
		}
		if !strings.Contains(vpr, "fPosInf()") || !strings.Contains(vpr, "fNegInf()") {
			t.Fatalf("%s expected fPosInf() and fNegInf() in Viper output:\n%s", name, vpr)
		}
		if strings.Contains(vpr, "fInf()") {
			t.Fatalf("%s unexpected sign-less fInf() in Viper output:\n%s", name, vpr)
		}
		if findExecOnCommonPath("java") == "" || findViperLocalJar("") == "" {
			return
		}
		_, _, _, diag := runViperVerify(f, defaultViperConfig())
		if wantViperFail && diag == nil {
			t.Fatalf("%s: Viper falsely verified invalid program", name)
		}
		if !wantViperFail && diag != nil {
			t.Fatalf("%s: Viper unexpectedly rejected valid program: %+v", name, diag)
		}
	}

	check("sign_diff.ao", `package main
func same_inf_bits() bool
    ensures result
{
    return f64_to_bits(f64_inf(1)) == f64_to_bits(f64_inf(-1))
}
func main() i64 {
    _ = same_inf_bits()
    return 0
}
`, true)

	check("stop_in_arg.ao", `package main
func stop_in_arg(x i64) f64 {
    return f64_inf(1 / x)
}
func main() i64 {
    _ = stop_in_arg(1)
    return 0
}
`, true)

	check("same_sign.ao", `package main
func same_pos_bits() bool
    ensures result
{
    return f64_to_bits(f64_inf(1)) == f64_to_bits(f64_inf(42))
}
func main() i64 {
    _ = same_pos_bits()
    return 0
}
`, false)
}
