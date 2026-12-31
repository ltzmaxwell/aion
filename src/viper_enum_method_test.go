package main

import (
	"strings"
	"testing"
)

// TestViperEnumMethodCallsAndMutationSoundness verifies that methods declared on enums
// (e.g. `v.AsInt()` lowered to `Val.AsInt(v)`) are dispatched as functions rather than
// nonexistent ADT variant constructors, and that `exprMayMutate` does not treat enum
// method calls as mutation-free.
func TestViperEnumMethodCallsAndMutationSoundness(t *testing.T) {
	t.Parallel()
	check := func(name, src string, wantViperFail bool) string {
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
		if findExecOnCommonPath("java") == "" || findViperLocalJar("") == "" {
			return vpr
		}
		_, _, _, diag := runViperVerify(f, defaultViperConfig())
		if wantViperFail && diag == nil {
			t.Fatalf("%s: Viper falsely verified invalid program", name)
		}
		if !wantViperFail && diag != nil {
			t.Fatalf("%s: Viper unexpectedly rejected valid program: %+v", name, diag)
		}
		return vpr
	}

	vpr := check("enum_method_call.ao", `package main
enum OptInt {
    None
    Some(i64)
}

enum Val {
    Null
    Int(i64)
}

func (v Val) AsInt() OptInt {
    match v {
        Val.Int(n) => { return OptInt.Some(n) }
        Val.Null => { return OptInt.None }
    }
    return OptInt.None
}

func (v Val) OrZero() i64 {
    match v.AsInt() {
        OptInt.Some(n) => { return n }
        OptInt.None => { return 0 }
    }
    return 0
}

func main() i64 {
    v := Val.Int(42)
    return v.OrZero()
}
`, false)
	if strings.Contains(vpr, "T_Val_AsInt") || strings.Contains(vpr, "T_Val_OrZero") {
		t.Fatalf("enum methods must not be emitted as ADT constructors:\n%s", vpr)
	}
	if !strings.Contains(vpr, "T_Val_Int") {
		t.Fatalf("expected real variant constructor T_Val_Int in Viper output:\n%s", vpr)
	}

	mutProg := func(want string) string {
		return `package main
enum Val {
    Null
    Int(i64)
}

func (v Val) Bump(mut y i64) i64
    requires y >= 0 && y <= 100
    ensures y == old(y) + 10 && result == y
{
    y = y + 10
    return y
}

func test_order() i64
    ensures result == ` + want + `
{
    var x i64 = 1
    v := Val.Int(0)
    return x + v.Bump(mut x)
}

func main() i64 {
    return test_order()
}
`
	}
	check("enum_method_mut_ok.ao", mutProg("12"), false)
	check("enum_method_mut_fail.ao", mutProg("22"), true)

	// Slice of enum carrying []u8 payload, struct containing []Enum, and loop pushing into []Enum.
	check("enum_slice_blob_bounds.ao", `package main
enum Val {
    Null
    Int(i64)
    Blob([]u8)
}

type Row struct {
    Vals []Val
}

func first_val(rows []Row) Val {
    if len(rows) == 0 || len(rows[0].Vals) == 0 {
        return Val.Null
    }
    return rows[0].Vals[0]
}

func build_vals(n i64) []Val
    requires n >= 0 && n <= 4
{
    var out []Val = make([]Val, 0)
    var i i64 = 0
    while i < n
        invariant i >= 0 && i <= n
    {
        var b []u8 = make([]u8, 1)
        b[0] = u8(i)
        push(mut out, Val.Blob(b))
        i = i + 1
    }
    return out
}

func main() i64 {
    vs := build_vals(2)
    var rs []Row = make([]Row, 1)
    rs[0] = Row{Vals: vs}
    _ = first_val(rs)
    return 0
}
`, false)
}
