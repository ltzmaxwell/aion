package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compileAndParseForGnoTest(t *testing.T, name, src string) *File {
	t.Helper()
	f, diag := parseFile(name, src)
	if diag != nil {
		t.Fatalf("parseFile %s failed: %s", name, diag.Message)
	}
	if diag := resolveConsts(f); diag != nil {
		t.Fatalf("resolveConsts %s failed: %s", name, diag.Message)
	}
	if diag := monomorphizeFile(f); diag != nil {
		t.Fatalf("monomorphizeFile %s failed: %s", name, diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile %s failed: %s", name, diag.Message)
	}
	return f
}

func runEmittedGnoWithHarness(t *testing.T, aionSrc string, onlyFns []string, harnessGo string) (string, error) {
	t.Helper()
	f := compileAndParseForGnoTest(t, "test.ao", aionSrc)
	only := map[string]bool{}
	for _, fn := range onlyFns {
		only[fn] = true
	}
	gnoSrc, err := emitGnoWithOptions(f, GnoEmitOptions{
		OnlyFns:   only,
		ForVerify: false,
	})
	if err != nil {
		t.Fatalf("emitGnoWithOptions failed: %v", err)
	}
	dir := t.TempDir()
	gnoPath := filepath.Join(dir, "unit.go")
	mainPath := filepath.Join(dir, "harness_main.go")
	if err := os.WriteFile(gnoPath, []byte(gnoSrc), 0o644); err != nil {
		t.Fatalf("write unit.go: %v", err)
	}
	if err := os.WriteFile(mainPath, []byte(harnessGo), 0o644); err != nil {
		t.Fatalf("write harness_main.go: %v", err)
	}
	cmd := exec.Command("go", "run", gnoPath, mainPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	if err != nil {
		return out.String(), err
	}
	return out.String(), nil
}

func runNativeAion(t *testing.T, aionSrc string) (string, error) {
	t.Helper()
	f := compileAndParseForGnoTest(t, "native.ao", aionSrc)
	dir := t.TempDir()
	bin := filepath.Join(dir, "prog")
	if err := buildNative(f, bin, nil); err != nil {
		t.Fatalf("buildNative failed: %v", err)
	}
	cmd := exec.Command(bin)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

func TestBlindR2C_F13_BitwisePrecedence(t *testing.T) {
	src := `package main

func mask_after_or(a i64, b i64, c i64) i64 {
	return (a | b) & c
}

func shift_after_or(a i64, b i64) i64 {
	return (a | b) << 1
}

func xor_then_and(a i64, b i64, c i64) i64 {
	return (a ^ b) & c
}

func main() i64 {
	_ = print_i64(mask_after_or(4, 2, 2))
	_ = print_str(",")
	_ = print_i64(shift_after_or(1, 2))
	_ = print_str(",")
	_ = print_i64(xor_then_and(7, 2, 4))
	_ = print_str("\n")
	return 0
}
`
	// Verify parens are preserved in ForVerify: true as well.
	f := compileAndParseForGnoTest(t, "bitprec.ao", src)
	vGno, err := emitGnoWithOptions(f, GnoEmitOptions{ForVerify: true})
	if err != nil {
		t.Fatalf("ForVerify emit failed: %v", err)
	}
	for _, want := range []string{"(a | b) & c", "(a | b) << 1", "(a ^ b) & c"} {
		if !strings.Contains(vGno, want) {
			t.Fatalf("ForVerify Gno dropped required parens %q:\n%s", want, vGno)
		}
	}

	cOut, err := runNativeAion(t, src)
	if err != nil {
		t.Fatalf("native C failed: %v\n%s", err, cOut)
	}
	harness := `package main
import "fmt"
func main() {
	fmt.Printf("%d,%d,%d\n", mask_after_or(4, 2, 2), shift_after_or(1, 2), xor_then_and(7, 2, 4))
}
`
	gOut, err := runEmittedGnoWithHarness(t, src, []string{"mask_after_or", "shift_after_or", "xor_then_and"}, harness)
	if err != nil {
		t.Fatalf("emitted Gno failed: %v\n%s", err, gOut)
	}
	if cOut != "2,6,4\n" || gOut != cOut {
		t.Fatalf("C vs Gno mismatch: C=%q Gno=%q", cOut, gOut)
	}
}

func TestBlindR2C_F14_CheckedArithAndShifts(t *testing.T) {
	src := `package main

func add_i64(a i64, b i64) i64 { return a + b }
func sub_i64(a i64, b i64) i64 { return a - b }
func mul_i64(a i64, b i64) i64 { return a * b }
func div_i64(a i64, b i64) i64 { return a / b }
func mod_i64(a i64, b i64) i64 { return a % b }
func neg_i64(a i64) i64 { return -a }
func add_i8(a i8, b i8) i8 { return a + b }
func sub_u8(a u8, b u8) u8 { return a - b }
func add_u64(a u64, b u64) u64 { return a + b }
func sub_u64(a u64, b u64) u64 { return a - b }
func mul_u64(a u64, b u64) u64 { return a * b }
func shl_i64(a i64, s i64) i64 { return a << s }
func shr_i64(a i64, s i64) i64 { return a >> s }
func shl_u64(a u64, s u64) u64 { return a << s }
func wadd(a i64, b i64) i64 { return wrap_add(a, b) }
func wsub(a i64, b i64) i64 { return wrap_sub(a, b) }

func main() i64 {
	_ = print_i64(mod_i64(-9223372036854775808, -1))
	_ = print_str(",")
	_ = print_i64(shr_i64(-8, 1))
	_ = print_str(",")
	_ = print_i64(wadd(9223372036854775807, 1))
	_ = print_str(",")
	_ = print_i64(wsub(-9223372036854775808, 1))
	_ = print_str("\n")
	return 0
}
`
	cOut, err := runNativeAion(t, src)
	if err != nil {
		t.Fatalf("native C failed: %v\n%s", err, cOut)
	}
	harness := `package main
import "fmt"
func mustPanic(name string, f func()) {
	defer func() {
		if r := recover(); r == nil {
			panic("expected panic in " + name)
		}
	}()
	f()
}
func main() {
	mustPanic("add_i64_ovf", func() { _ = add_i64(9223372036854775807, 1) })
	mustPanic("sub_i64_unf", func() { _ = sub_i64(-9223372036854775808, 1) })
	mustPanic("mul_i64_ovf", func() { _ = mul_i64(9223372036854775807, 2) })
	mustPanic("div_min_neg1", func() { _ = div_i64(-9223372036854775808, -1) })
	mustPanic("div_zero", func() { _ = div_i64(10, 0) })
	mustPanic("mod_zero", func() { _ = mod_i64(10, 0) })
	mustPanic("neg_min", func() { _ = neg_i64(-9223372036854775808) })
	mustPanic("add_i8_ovf", func() { _ = add_i8(120, 20) })
	mustPanic("sub_u8_unf", func() { _ = sub_u8(0, 1) })
	mustPanic("add_u64_ovf", func() { _ = add_u64(18446744073709551615, 1) })
	mustPanic("sub_u64_unf", func() { _ = sub_u64(0, 1) })
	mustPanic("mul_u64_ovf", func() { _ = mul_u64(18446744073709551615, 2) })
	mustPanic("shl_64", func() { _ = shl_i64(1, 64) })
	mustPanic("shl_neg", func() { _ = shl_i64(1, -1) })
	mustPanic("shr_64", func() { _ = shr_i64(1, 64) })
	mustPanic("shr_neg", func() { _ = shr_i64(1, -1) })
	mustPanic("shl_u64_64", func() { _ = shl_u64(1, 64) })

	fmt.Printf("%d,%d,%d,%d\n",
		mod_i64(-9223372036854775808, -1),
		shr_i64(-8, 1),
		wadd(9223372036854775807, 1),
		wsub(-9223372036854775808, 1))
}
`
	fns := []string{
		"add_i64", "sub_i64", "mul_i64", "div_i64", "mod_i64", "neg_i64",
		"add_i8", "sub_u8", "add_u64", "sub_u64", "mul_u64",
		"shl_i64", "shr_i64", "shl_u64", "wadd", "wsub",
	}
	gOut, err := runEmittedGnoWithHarness(t, src, fns, harness)
	if err != nil {
		t.Fatalf("emitted Gno failed: %v\n%s", err, gOut)
	}
	if gOut != cOut {
		t.Fatalf("C vs Gno mismatch: C=%q Gno=%q", cOut, gOut)
	}
}

func TestBlindR2C_F15_CoWSlicesMapsMutWritebackAndSubslice(t *testing.T) {
	src := `package main

type Bag struct {
	xs []i64
}

func test_cow_slice() i64 {
	var a []i64 = make([]i64, 2)
	a[0] = 10
	var b []i64 = a
	b[0] = 99
	var c = a
	c[0] = 88
	b = a
	b[0] = 77
	return a[0]
}

func test_cow_append() i64 {
	var a []i64 = make([]i64, 1)
	a[0] = 7
	push(a, 8)
	var ys = append(a, 99)
	ys[0] = 555
	return a[0] + len(ys)
}

func test_cow_map() i64 {
	var m Map[str, i64] = make(Map[str, i64])
	map_set(m, "k", 10)
	var m2 Map[str, i64] = m
	map_set(m2, "k", 99)
	return map_get(m, "k")
}

func test_cow_struct_slice() i64 {
	var init_xs []i64 = make([]i64, 2)
	init_xs[0] = 42
	var b1 Bag = Bag{xs: init_xs}
	var b2 Bag = b1
	push(b2.xs, 999)
	return len(b1.xs)*100 + len(b2.xs)*10 + b1.xs[0]
}

func grow(mut xs []i64) {
	push(xs, 42)
}

func grow_nested(mut xs []i64) {
	grow(mut xs)
	push(xs, 43)
}

func test_mut_push() i64 {
	var xs []i64 = make([]i64, 0)
	grow_nested(mut xs)
	return len(xs)*100 + xs[0] + xs[1]
}

func test_subslice_clamp() i64 {
	var xs []i64 = make([]i64, 3)
	xs[0] = 11
	xs[1] = 22
	xs[2] = 33
	var sub1 = xs[0:999]
	sub1[0] = 777
	sub2 := xs[-5:2]
	sub3 := xs[10:2]
	var s str = "hello"
	st1 := s[0:999]
	st2 := s[-3:2]
	st3 := s[5:2]
	return xs[0] + len(sub1) + len(sub2) + len(sub3) + len(st1) + len(st2) + len(st3)
}

func main() i64 {
	_ = print_i64(test_cow_slice())
	_ = print_str(",")
	_ = print_i64(test_cow_append())
	_ = print_str(",")
	_ = print_i64(test_cow_map())
	_ = print_str(",")
	_ = print_i64(test_cow_struct_slice())
	_ = print_str(",")
	_ = print_i64(test_mut_push())
	_ = print_str(",")
	_ = print_i64(test_subslice_clamp())
	_ = print_str("\n")
	return 0
}
`
	cOut, err := runNativeAion(t, src)
	if err != nil {
		t.Fatalf("native C failed: %v\n%s", err, cOut)
	}
	harness := `package main
import "fmt"
func main() {
	fmt.Printf("%d,%d,%d,%d,%d,%d\n",
		test_cow_slice(),
		test_cow_append(),
		test_cow_map(),
		test_cow_struct_slice(),
		test_mut_push(),
		test_subslice_clamp())
}
`
	fns := []string{
		"test_cow_slice", "test_cow_append", "test_cow_map",
		"test_cow_struct_slice", "test_mut_push", "test_subslice_clamp",
	}
	gOut, err := runEmittedGnoWithHarness(t, src, fns, harness)
	if err != nil {
		t.Fatalf("emitted Gno failed: %v\n%s", err, gOut)
	}
	if gOut != cOut {
		t.Fatalf("C vs Gno mismatch: C=%q Gno=%q", cOut, gOut)
	}
}

func TestBlindR2C_F16_WildcardMatchAndRuntimeContracts(t *testing.T) {
	src := `package main

enum Color {
	Red
	Blue
}

enum Maybe {
	None
	Some(i64)
}

type Counter struct {
	val i64
}

func wild_unit(c Color) i64 {
	match c {
		_ => { return 77 }
	}
	return 0
}

func wild_payload(m Maybe) i64 {
	match m {
		_ => { return 42 }
	}
	return 0
}

func positive_only(x i64) i64
	requires x > 0
	ensures result > 0
{
	return x
}

func bad_ensures(x i64) i64
	ensures result > 0
{
	return x
}

func bad_old_ensures(mut c Counter) i64
	ensures c.val == old(c.val) + 1
{
	return c.val
}

func good_old_ensures(mut c Counter) i64
	ensures c.val == old(c.val) + 1
	ensures result == c.val
{
	c.val = c.val + 1
	return c.val
}

func bad_multi_ensures(a i64, b i64) (i64, i64)
	ensures r0 + r1 == 10
{
	return a, b
}

func bad_void_ensures(mut c Counter)
	ensures c.val > old(c.val)
{
	c.val = c.val
}
`
	harness := `package main
import (
	"fmt"
	"strings"
)
func mustPanicContains(name, want string, f func()) {
	defer func() {
		r := recover()
		if r == nil {
			panic("expected panic in " + name)
		}
		if !strings.Contains(fmt.Sprint(r), want) {
			panic(fmt.Sprintf("%s panicked with %v, want %q", name, r, want))
		}
	}()
	f()
}
func main() {
	if wild_unit(Color_Red) != 77 {
		panic("wild_unit failed")
	}
	if wild_payload(Maybe{tag: Maybe_tag_None}) != 42 {
		panic("wild_payload failed")
	}
	if positive_only(5) != 5 {
		panic("positive_only(5) failed")
	}
	mustPanicContains("requires", "precondition failed", func() { _ = positive_only(-5) })
	mustPanicContains("ensures", "postcondition failed", func() { _ = bad_ensures(-1) })
	var c Counter
	mustPanicContains("old_ensures", "postcondition failed", func() { _ = bad_old_ensures(&c) })
	if good_old_ensures(&c) != 1 || c.val != 1 {
		panic("good_old_ensures failed")
	}
	mustPanicContains("multi_ensures", "postcondition failed", func() { _, _ = bad_multi_ensures(3, 4) })
	mustPanicContains("void_ensures", "postcondition failed", func() { bad_void_ensures(&c) })
	fmt.Println("OK")
}
`
	fns := []string{
		"wild_unit", "wild_payload", "positive_only", "bad_ensures",
		"bad_old_ensures", "good_old_ensures", "bad_multi_ensures", "bad_void_ensures",
	}
	gOut, err := runEmittedGnoWithHarness(t, src, fns, harness)
	if err != nil {
		t.Fatalf("emitted Gno failed: %v\n%s", err, gOut)
	}
	if strings.TrimSpace(gOut) != "OK" {
		t.Fatalf("unexpected output: %q", gOut)
	}
}

func TestBlindR2C_F17_FloatToIntSpec34AndLazyDefer(t *testing.T) {
	src := `package main

type Sink struct {
	val i64
}

func record(mut s Sink, v i64) {
	s.val = v
}

func test_defer_eval(mut s Sink) i64 {
	var x i64 = 10
	defer record(mut s, x)
	x = 20
	return x
}

func test_defer_lifo(mut out []i64) i64 {
	defer push(out, 1)
	defer push(out, 2)
	return 0
}

func check_f2i(x f64) i64 {
	return i64(x)
}

func check_f2u(x f64) u64 {
	return u64(x)
}

func check_f2i8(x f64) i8 {
	return i8(x)
}

func check_f32_i8(x f32) i8 {
	return i8(x)
}

func main() i64 {
	var s Sink = Sink{val: 0}
	_ = test_defer_eval(mut s)
	var out []i64 = make([]i64, 0)
	_ = test_defer_lifo(mut out)
	var z f64 = 0.0
	var nan f64 = z / z
	var pinf f64 = 1.0 / z
	var ninf f64 = -1.0 / z
	_ = print_i64(s.val)
	_ = print_str(",")
	_ = print_i64(out[0]*10 + out[1])
	_ = print_str(",")
	_ = print_i64(check_f2i(f64(1e30)))
	_ = print_str(",")
	_ = print_i64(check_f2i(nan))
	_ = print_str(",")
	_ = print_i64(check_f2i(pinf))
	_ = print_str(",")
	_ = print_i64(check_f2i(ninf))
	_ = print_str(",")
	_ = print_i64(check_f2i(-9223372036854775808.0))
	_ = print_str(",")
	_ = print_i64(check_f2i(9223372036854775808.0))
	_ = print_str(",")
	_ = print_i64(check_f2i(-3.9))
	_ = print_str(",")
	_ = print_i64(i64(check_f2u(-0.5)))
	_ = print_str(",")
	_ = print_i64(i64(check_f2u(18446744073709551616.0)))
	_ = print_str(",")
	_ = print_i64(i64(check_f2i8(1000.0)))
	_ = print_str(",")
	_ = print_i64(i64(check_f2i8(127.9)))
	_ = print_str(",")
	_ = print_i64(i64(check_f2i8(-128.9)))
	_ = print_str(",")
	_ = print_i64(i64(check_f32_i8(f32(500.0))))
	_ = print_str("\n")
	return 0
}
`
	cOut, err := runNativeAion(t, src)
	if err != nil {
		t.Fatalf("native C failed: %v\n%s", err, cOut)
	}
	harness := `package main
import "fmt"
func main() {
	var s Sink
	_ = test_defer_eval(&s)
	out := make([]int64, 0)
	_ = test_defer_lifo(&out)
	var z float64 = 0.0
	nan := z / z
	pinf := 1.0 / z
	ninf := -1.0 / z
	fmt.Printf("%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d\n",
		s.val,
		out[0]*10+out[1],
		check_f2i(1e30),
		check_f2i(nan),
		check_f2i(pinf),
		check_f2i(ninf),
		check_f2i(-9223372036854775808.0),
		check_f2i(9223372036854775808.0),
		check_f2i(-3.9),
		int64(check_f2u(-0.5)),
		int64(check_f2u(18446744073709551616.0)),
		int64(check_f2i8(1000.0)),
		int64(check_f2i8(127.9)),
		int64(check_f2i8(-128.9)),
		int64(check_f32_i8(float32(500.0))))
}
`
	fns := []string{"test_defer_eval", "test_defer_lifo", "check_f2i", "check_f2u", "check_f2i8", "check_f32_i8"}
	gOut, err := runEmittedGnoWithHarness(t, src, fns, harness)
	if err != nil {
		t.Fatalf("emitted Gno failed: %v\n%s", err, gOut)
	}
	if gOut != cOut {
		t.Fatalf("C vs Gno mismatch:\nC:   %q\nGno: %q", cOut, gOut)
	}
}

func TestBlindR2C_F18_ValidGoCodegenPatterns(t *testing.T) {
	src := `package main

const MAX_BYTE u8 = 255

type Box struct {
	v i64
}

enum Maybe {
	None
	Some(i64)
}

func take_u8(b u8) i64 {
	return i64(b)
}

func use_const() i64 {
	return take_u8(MAX_BYTE)
}

func id_box(b Box) Box {
	return b
}

func pass_lit() Box {
	return id_box(Box{v: 7})
}

func pass_call_result() Box {
	return id_box(pass_lit())
}

func short_decl_and_u8(bs []u8) i64 {
	x := 42
	return x + bs[0]
}

func narrow_cast_lit() i64 {
	return i64(i8(300))
}

func assign_push() i64 {
	var xs []i64 = make([]i64, 0)
	_ = push(xs, 1)
	n := push(xs, 2)
	return len(xs) + n
}

func two_matches(a Maybe, b Maybe) i64 {
	var s i64 = 0
	match a {
		Maybe.None => { s = s + 1 }
		Maybe.Some(v) => { s = s + v }
	}
	match b {
		Maybe.None => { s = s + 2 }
		Maybe.Some(v) => { s = s + v }
	}
	return s
}

func u64_cmp_and_lit() i64 {
	x := 18446744073709551615
	var y i64 = -1
	var acc i64 = 0
	if x > y {
		acc = acc + 1
	}
	if y < x {
		acc = acc + 2
	}
	if x == y {
		acc = acc + 100
	}
	if x > u64(1) {
		acc = acc + 4
	}
	return acc
}

func switch_in_loop() i64 {
	var i i64 = 0
	var hits i64 = 0
	while i < 3 {
		i = i + 1
		switch i {
		case 2:
			hits = hits + 10
			break
		default:
			hits = hits + 1
		}
	}
	return hits
}

func defer_push() i64 {
	var xs []i64 = make([]i64, 0)
	defer push(xs, 1)
	return len(xs)
}

func main() i64 {
	b := pass_call_result()
	var bs []u8 = make([]u8, 1)
	bs[0] = u8(5)
	r := use_const() + b.v + short_decl_and_u8(bs) + narrow_cast_lit() +
		assign_push() + two_matches(Maybe.Some(10), Maybe.None) +
		u64_cmp_and_lit() + switch_in_loop() + defer_push()
	_ = print_i64(r)
	_ = print_str("\n")
	return 0
}
`
	cOut, err := runNativeAion(t, src)
	if err != nil {
		t.Fatalf("native C failed: %v\n%s", err, cOut)
	}
	harness := `package main
import "fmt"
func main() {
	b := pass_call_result()
	bs := make([]byte, 1)
	bs[0] = byte(5)
	r := use_const() + b.v + short_decl_and_u8(bs) + narrow_cast_lit() +
		assign_push() + two_matches(Maybe{tag: Maybe_tag_Some, p_Some: 10}, Maybe{tag: Maybe_tag_None}) +
		u64_cmp_and_lit() + switch_in_loop() + defer_push()
	fmt.Println(r)
}
`
	fns := []string{
		"use_const", "pass_call_result", "short_decl_and_u8", "narrow_cast_lit",
		"assign_push", "two_matches", "u64_cmp_and_lit", "switch_in_loop", "defer_push",
	}
	gOut, err := runEmittedGnoWithHarness(t, src, fns, harness)
	if err != nil {
		t.Fatalf("emitted Gno failed: %v\n%s", err, gOut)
	}
	if gOut != cOut {
		t.Fatalf("C vs Gno mismatch: C=%q Gno=%q", cOut, gOut)
	}
}

// map_has over a Map whose value is a Ref or a slice must emit a real Go type
// in its helper ("Ref:Pkg" once reached the output and broke gofmt).
func TestEmitGnoMapHasCompositeValue(t *testing.T) {
	src := `
type Pkg struct {
    n i64
}

func has_pkg(m Map[str, Ref[Pkg]], k str) bool {
    return map_has(m, k)
}

func has_ids(m Map[str, []i64], k str) bool {
    return map_has(m, k)
}

func main() {
}
`
	harness := `package main

import "fmt"

func main() {
	fmt.Println(has_pkg(map[string]*Pkg{"a": {}}, "a"), has_pkg(nil, "a"))
	fmt.Println(has_ids(map[string][]int64{"b": nil}, "b"), has_ids(nil, "b"))
}
`
	out, err := runEmittedGnoWithHarness(t, src, []string{"has_pkg", "has_ids"}, harness)
	if err != nil {
		t.Fatalf("emitted Go does not run: %v\n%s", err, out)
	}
	if want := "true false\ntrue false\n"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}
