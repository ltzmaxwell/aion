package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestAionc(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "aionc")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = "."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build aionc failed: %v\n%s", err, out)
	}
	return bin
}

func runAioncProg(t *testing.T, bin string, extraArgs []string, src string) (string, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "prog.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	args := append(append([]string{"run"}, extraArgs...), p)
	cmd := exec.Command(bin, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func proveSrcStatus(t *testing.T, src string) (string, *Diagnostic) {
	t.Helper()
	f, pdiag := parseFile("test.ao", src)
	if pdiag != nil {
		t.Fatalf("parse error: %s", pdiag.Message)
	}
	if cdiag := checkFile(f); cdiag != nil {
		return "check_error", cdiag
	}
	obs, diag := proveFile(f)
	if diag != nil {
		return "refuted", diag
	}
	for _, ob := range obs {
		if ob.Status != "proven" {
			return "partial", nil
		}
	}
	return "proven", nil
}

func TestBlindW2_U64ComparisonsAndFloatCasts(t *testing.T) {
	bin := buildTestAionc(t)

	// W2.1: u64 comparisons against non-negative/signed literals must use exact mathematical semantics.
	u64Src := `package main
func u64_lt_oob(x u64) i64 {
    xs := make([]i64, 10)
    if x < 10 {
        idx := i64(x)
        return xs[idx]
    }
    return 7
}
func main() i64 {
    var a u64 = 9223372036854775807
    var big u64 = a + a + 1
    if !(big >= 0) { return 1 }
    if big < 10 { return 2 }
    if !(big > -1) { return 3 }
    if big == -1 { return 4 }
    if u64_lt_oob(big) != 7 { return 5 }
    print_str("U64_OK")
    return 0
}
`
	if out, err := runAioncProg(t, bin, []string{"--proof-opt"}, u64Src); err != nil || !strings.Contains(out, "U64_OK") {
		t.Fatalf("u64 comparison regression failed: err=%v out=%q", err, out)
	}

	// W2.9b: SPEC §3.4 float-to-integer casts: NaN, +/-Inf, out-of-range yield 0 across all widths.
	fltSrc := `package main
func main() i64 {
    var z f64 = 0.0
    var nan f64 = z / z
    var inf f64 = 1.0 / z
    var ninf f64 = -1.0 / z
    if i64(nan) != 0 || i64(inf) != 0 || i64(ninf) != 0 || i64(1e300) != 0 { return 1 }
    if u64(nan) != u64(0) || u64(inf) != u64(0) || u64(ninf) != u64(0) { return 2 }
    if u64(-5.0) != u64(0) || u64(1e30) != u64(0) { return 3 }
    if u64(1e19) == u64(0) { return 4 }
    if i64(u8(-5.0)) != 0 || i64(u8(256.0)) != 0 || i64(u8(255.9)) != 255 { return 5 }
    if i64(i8(200.0)) != 0 || i64(i8(-129.0)) != 0 || i64(i8(-128.9)) != -128 { return 6 }
    if i64(i32(1e12)) != 0 || i64(u32(-5.0)) != 0 { return 7 }
    print_str("FLOAT_CAST_OK")
    return 0
}
`
	if out, err := runAioncProg(t, bin, nil, fltSrc); err != nil || !strings.Contains(out, "FLOAT_CAST_OK") {
		t.Fatalf("float cast SPEC 3.4 test failed: err=%v out=%q", err, out)
	}
}

func TestBlindW2_Tier1SoundnessNoFalseProofOrOOB(t *testing.T) {
	bin := buildTestAionc(t)

	// W2.2: Narrow AssignStmt truncation must NOT elide bounds/overflow/div0.
	narrowOOB := `package main
func main() i64 {
    var s []i64 = make([]i64, 300)
    var idx i8 = 0
    var big i64 = 255
    idx = i8(big)
    s[idx] = 42
    return s[0]
}
`
	if out, err := runAioncProg(t, bin, []string{"--proof-opt"}, narrowOOB); err == nil || !strings.Contains(out, "slice index out of bounds") {
		t.Fatalf("narrow AssignStmt OOB must trap under --proof-opt, got err=%v out=%q", err, out)
	}

	// W2.3: Ref[T] alias FieldAssignStmt must havoc sibling aliases.
	refAliasOOB := `package main
type Holder struct { items []i64 }
func main() i64 {
    var r1 Ref[Holder] = new(Holder{items: make([]i64, 100)})
    var r2 Ref[Holder] = r1
    if len(r1.items) >= 100 {
        r2.items = make([]i64, 1)
        return r1.items[99]
    }
    return 0
}
`
	if out, err := runAioncProg(t, bin, []string{"--proof-opt"}, refAliasOOB); err == nil || !strings.Contains(out, "slice index out of bounds") {
		t.Fatalf("Ref[T] alias OOB must trap under --proof-opt, got err=%v out=%q", err, out)
	}

	// W2.4: ByRef closure mutations in if/defer must havoc captured vars.
	closureIf := `package main
func bad(cond bool) i64
    ensures result == 10
{
    var x i64 = 10
    f := func() i64 {
        x = -1
        return 0
    }
    if cond {
        _ = f()
    }
    return x
}
func main() i64 { return bad(true) }
`
	if st, _ := proveSrcStatus(t, closureIf); st == "proven" {
		t.Fatalf("ByRef closure inside if was falsely proven")
	}
	closureDefer := `package main
func bad(mut x i64) i64
    requires x == 10
    ensures x == 10
{
    f := func() i64 {
        x = -99
        return 0
    }
    defer f()
    return 0
}
func main() i64 {
    var a i64 = 10
    return bad(mut a)
}
`
	if st, _ := proveSrcStatus(t, closureDefer); st == "proven" {
		t.Fatalf("ByRef closure inside defer was falsely proven")
	}

	// W2.5: Side-effecting mut call inside compound expression must not cancel x - (bump(mut x) + x) to 0.
	evalOrder := `package main
func bump(mut x i64) i64
    ensures result == 0
{
    x = x + 100
    return 0
}
func bad_oob() i64 {
    xs := make([]i64, 1)
    var x i64 = 10
    a := x - (bump(mut x) + x)
    return xs[a]
}
func main() i64 { return bad_oob() }
`
	if out, err := runAioncProg(t, bin, []string{"--proof-opt"}, evalOrder); err == nil || !strings.Contains(out, "slice index out of bounds") {
		t.Fatalf("compound mut-call eval order OOB must trap under --proof-opt, got err=%v out=%q", err, out)
	}

	// W2.6: lin.scale / lin.add overflow must fall back to opaque instead of wrapping.
	linOvfDiv0 := `package main
func boom(x i64, y i64) i64 {
    d := x - y
    t1 := d * 4611686018427387904
    t2 := t1 * 2
    if x == 1 && y == 1 {
        return 100 / t2
    }
    return 0
}
func main() i64 { return boom(1, 1) }
`
	if out, err := runAioncProg(t, bin, []string{"--proof-opt"}, linOvfDiv0); err == nil || !strings.Contains(out, "division by zero") {
		t.Fatalf("lin overflow div0 must trap under --proof-opt, got err=%v out=%q", err, out)
	}

	// W2.7: walkWhileInv must check s.Cond before assuming s.Cond.
	whileCondDiv0 := `package main
func cond_div0(mut x i64) i64
    requires x >= 0
{
    for (10 / x >= 0) && (x >= 1)
        invariant x >= 0
    {
        x = x - 1
    }
    return x
}
func main() i64 {
    var z i64 = 0
    return cond_div0(mut z)
}
`
	if out, err := runAioncProg(t, bin, []string{"--proof-opt"}, whileCondDiv0); err == nil || !strings.Contains(out, "division by zero") {
		t.Fatalf("while cond div0 must trap under --proof-opt, got err=%v out=%q", err, out)
	}

	// W2.8a: Z3 NIA fallback must use truncated-toward-zero div/mod, refuting x % 3 >= 0 for arbitrary i64.
	negMod := `package main
func neg_mod(x i64) i64
    ensures result >= 0
{
    return x % 3
}
func main() i64 { return neg_mod(-5) }
`
	if st, _ := proveSrcStatus(t, negMod); st == "proven" {
		t.Fatalf("neg_mod (x %% 3 >= 0) was falsely proven by Euclidean Z3 mod")
	}

	// W2.8b: mut call in while condition must be havoced.
	whileCondMut := `package main
func dec(mut x i64) bool {
    x = x - 10
    return x > -100
}
func bad_inv() i64
    ensures result == 5
{
    var i i64 = 5
    for dec(mut i)
        invariant true
    {}
    return i
}
func main() i64 { return bad_inv() }
`
	if st, _ := proveSrcStatus(t, whileCondMut); st == "proven" {
		t.Fatalf("mut call inside while condition was falsely proven unchanged")
	}

	// W2.8c: u64 >> 63 must never fold to 0 after reassignment or multi-return.
	u64Shr := `package main
func bad_u64_assign(big u64, c bool) u64
    ensures result == 0
{
    var x u64 = 0
    if c { x = big } else { x = 0 }
    return x >> 63
}
func main() i64 { return 0 }
`
	if st, _ := proveSrcStatus(t, u64Shr); st == "proven" {
		t.Fatalf("u64 >> 63 after literal assignment was falsely proven == 0")
	}
}

func TestBlindW2_ChanNewAndInterfaceSignatureChecks(t *testing.T) {
	// W2.9a: Reject assigning raw i64 chan_new(1) to typed Chan[i64].
	chanSrc := `package main
func main() i64 {
    var ch Chan[i64] = chan_new(1)
    _ = chan_send(ch, 1)
    return 0
}
`
	if st, diag := proveSrcStatus(t, chanSrc); st != "check_error" || diag == nil || diag.ErrorCode != "E200_TYPE_ERROR" {
		t.Fatalf("expected E200_TYPE_ERROR for Chan[i64] = chan_new(1), got status=%s diag=%v", st, diag)
	}

	// W2.9c: Interface satisfaction must validate exact method param and return types.
	ifaceCases := []string{
		`package main
type Calc interface { op(x f64) f64 }
type Bad struct { n i64 }
func (b Bad) op(x i64) i64 { return x + b.n }
func main() i64 {
    var c Calc = Bad{n: 1}
    _ = c.op(3.5)
    return 0
}
`,
		`package main
type Secret struct { x i64 }
type Public struct { s str }
type Maker interface { take(p Ref[Public]) i64 }
type Bad struct { n i64 }
func (b Bad) take(s Ref[Secret]) i64 { return s.x }
func main() i64 {
    var m Maker = Bad{n: 0}
    _ = m
    return 0
}
`,
		`package main
type Greeter interface { greet(x i64) str }
type Bad struct { n i64 }
func (b Bad) greet(x i64) i64 { return x + b.n }
func main() i64 {
    var g Greeter = Bad{n: 1}
    _ = g
    return 0
}
`,
	}
	for i, src := range ifaceCases {
		if st, diag := proveSrcStatus(t, src); st != "check_error" || diag == nil || diag.ErrorCode != "E200_TYPE_ERROR" {
			t.Fatalf("iface mismatch case %d expected E200_TYPE_ERROR, got status=%s diag=%v", i, st, diag)
		}
	}
}
