package main

import (
	"os"
	"os/exec"
	"path/filepath"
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
	vprMut := check("enum_method_mut_ok.ao", mutProg("12"), false)
	// Even when Java/Viper is absent, verify emitted .vpr snapshots `x` into a temp before calling Val.Bump.
	if !strings.Contains(vprMut, "__lhs_") || strings.Contains(vprMut, "T_Val_Bump") {
		t.Fatalf("expected LHS snapshot temp `__lhs_` before mutating enum method call (no T_Val_Bump):\n%s", vprMut)
	}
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

	// Enum in loop carrying struct, []str, and nested enum payloads extracted from []Enum.
	check("enum_loop_struct_nested_payloads.ao", `package main
type Point struct {
    X i64
    Y i64
}

enum Inner {
    Empty
    Num(i64)
}

enum Entry {
    None
    Pt(Point)
    Lines([]str)
    Wrap(Inner)
}

func walk_entries(xs []Entry) i64 {
    if len(xs) == 0 {
        return 0
    }
    var cur Entry = xs[0]
    var i i64 = 0
    var acc i64 = 0
    while i < len(xs)
        invariant i >= 0 && i <= len(xs)
    {
        cur = xs[i]
        match cur {
            Entry.Pt(p) => {
                if p.X >= 0 && p.X <= 100 && acc >= 0 && acc <= 1000 {
                    acc = acc + p.X
                }
            }
            Entry.Lines(_) => {}
            Entry.Wrap(_) => {}
            Entry.None => {}
        }
        i = i + 1
    }
    return acc
}

func main() i64 {
    var xs []Entry = make([]Entry, 0)
    return walk_entries(xs)
}
`, false)
}

// TestViperStdMLVerifiedCallerChain verifies that a Viper-checked caller importing std/ml
// can chain Zeros -> Set -> Get -> Add -> Scale -> Relu -> Matmul -> SoftmaxRow -> Argmax
// using only std/ml's proven postconditions and preconditions.
func TestViperStdMLVerifiedCallerChain(t *testing.T) {
	if findExecOnCommonPath("java") == "" || findViperLocalJar("") == "" {
		t.Skip("Viper/Java unavailable")
	}
	bin := buildTestAioncBin(t)
	root := repoRootFromSrc(t)
	tmp := t.TempDir()
	mlCert := filepath.Join(tmp, "ml.cert.json")
	mlDir := filepath.Join(root, "src", "stdlib", "ml")
	env := append(os.Environ(), "AION_STDLIB="+filepath.Join(root, "src", "stdlib"))

	c1 := exec.Command(bin, "check", "--viper", "--emit-cert", mlCert, mlDir)
	c1.Env = env
	if out, err := c1.CombinedOutput(); err != nil {
		t.Fatalf("aionc check --viper std/ml failed: %v\n%s", err, string(out))
	}

	callerPath := filepath.Join(tmp, "caller.ao")
	callerSrc := `package main
import "std/ml"

func pipeline() i64
    ensures result >= 0 && result < 2
{
    var a ml.Tensor = ml.Zeros(2, 2)
    ml.Set(mut a, 0, 0, 1.0)
    ml.Set(mut a, 1, 1, 2.0)
    _ = ml.Get(a, 0, 0)
    var b ml.Tensor = ml.Zeros(2, 2)
    ml.Set(mut b, 0, 0, 3.0)
    s := ml.Add(a, b)
    sc := ml.Scale(s, 0.5)
    r := ml.Relu(sc)
    c := ml.Matmul(r, b)
    probs := ml.SoftmaxRow(c, 1)
    return ml.Argmax(probs)
}

func main() i64 {
    return pipeline()
}
`
	if err := os.WriteFile(callerPath, []byte(callerSrc), 0o644); err != nil {
		t.Fatalf("write caller: %v", err)
	}
	c2 := exec.Command(bin, "check", "--viper", "--dep-cert", mlCert, callerPath)
	c2.Env = env
	if out, err := c2.CombinedOutput(); err != nil {
		t.Fatalf("Viper rejected valid chained std/ml caller: %v\n%s", err, string(out))
	}
}
