package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestZeroPositiveAndASanZeroLeaks(t *testing.T) {
	src := `package main

type Box struct {
	v i64
}

type Holder struct {
	n i64
	s str
	xs []i64
	arr [2]str
	r Ref[Box]
}

type Sizer interface {
	size() i64
}

enum UnitFirst {
	Empty,
	Text(str)
}

enum MapOpt {
	None,
	Bag(Map[str, i64])
}

type EnumBox struct {
	uf UnitFirst
}

@pure
func pure_zero_i64() i64
	nopanic
	ensures result == 0
{
	return zero[i64]()
}

func make_default[T]() T {
	return zero[T]()
}

func main() i64 {
	assert(zero[i64]() == 0, "i64")
	assert(zero[u8]() == 0, "u8")
	assert(zero[bool]() == false, "bool")
	assert(zero[str]() == "", "str")
	assert(zero[f32]() == 0.0, "f32")
	assert(zero[f64]() == 0.0, "f64")

	var sl []i64 = zero[[]i64]()
	assert(len(sl) == 0, "slice len")
	push(mut sl, 42)
	assert(len(sl) == 1 && sl[0] == 42, "slice push")

	var m Map[str, i64] = zero[Map[str, i64]]()
	assert(len(m) == 0, "map len")
	map_set(mut m, "k", 7)
	assert(map_get(m, "k") == 7, "map set")

	ar := zero[[3]i64]()
	assert(len(ar) == 3 && ar[0] == 0 && ar[2] == 0, "arr i64")
	ars := zero[[2]str]()
	assert(len(ars) == 2 && ars[0] == "" && ars[1] == "", "arr str")

	rf := zero[Ref[Box]]()
	assert(is_nil(rf), "ref nil")

	w := zero[Weak[Box]]()
	assert(is_nil(w.Value()), "weak nil")

	opt := zero[Option[i64]]()
	var isNone bool = false
	match opt {
	Option.None => {
		isNone = true
	}
	Option.Some(_) => {
		isNone = false
	}
	}
	assert(isNone, "option zero is None")

	h := zero[Holder]()
	assert(h.n == 0 && h.s == "" && len(h.xs) == 0 && h.arr[0] == "" && is_nil(h.r), "holder")

	var iface Sizer = zero[Sizer]()
	assert(iface == nil, "iface nil")

	var fnv func(i64) i64 = zero[func(i64) i64]()
	assert(fnv == nil, "fn nil")

	// Generic make_default[T]()
	assert(make_default[i64]() == 0, "gen i64")
	assert(make_default[str]() == "", "gen str")
	gs := make_default[[]str]()
	assert(len(gs) == 0, "gen slice")
	ga := make_default[[2]str]()
	assert(ga[0] == "" && ga[1] == "", "gen arr")
	gh := make_default[Holder]()
	assert(gh.s == "" && len(gh.xs) == 0, "gen struct")

	// Unit-first enum (ADR 0003: tag-0 unit variant is a valid zero value, direct and inside [2]T/struct)
	uf := zero[UnitFirst]()
	var gotText str = "bad"
	match uf {
	UnitFirst.Empty => { gotText = "empty" }
	UnitFirst.Text(s) => { gotText = s }
	}
	assert(gotText == "empty", "enum unit variant 0")
	ufa := zero[[2]UnitFirst]()
	var gotText2 str = "bad"
	match ufa[1] {
	UnitFirst.Empty => { gotText2 = "empty" }
	UnitFirst.Text(s) => { gotText2 = s }
	}
	assert(gotText2 == "empty", "array of enum unit variant 0")

	eb := zero[EnumBox]()
	var gotText3 str = "bad"
	match eb.uf {
	UnitFirst.Empty => { gotText3 = "empty" }
	UnitFirst.Text(s) => { gotText3 = s }
	}
	assert(gotText3 == "empty", "struct holding enum unit variant 0")

	mo := zero[MapOpt]()
	var gotMapVal i64 = -1
	match mo {
	MapOpt.None => { gotMapVal = 99 }
	MapOpt.Bag(_) => { gotMapVal = -2 }
	}
	assert(gotMapVal == 99, "enum unit variant 0 with payload sibling")

	// [2]Map[str, i64] has independent zero-initialized maps
	ma := zero[[2]Map[str, i64]]()
	var m0 = ma[0]
	map_set(mut m0, "k", 1)
	assert(map_get(m0, "k") == 1 && !map_has(ma[1], "k"), "array of maps has independent maps")
	assert(pure_zero_i64() == 0, "pure nopanic zero")

	print_str("ZERO_OK\n")
	return 0
}
`
	tmp := t.TempDir()
	path := filepath.Join(tmp, "zero_ok.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	wrapper := makeSanitizerCCWrapper(t)
	for _, noOpt := range []bool{false, true} {
		out, err, _, _ := compileAndRunConformance(t, path, nil, false, noOpt, wrapper)
		if err != nil {
			t.Fatalf("noOpt=%v failed: %v\n%s", noOpt, err, out)
		}
		if hasSanitizerViolation(out) {
			t.Fatalf("noOpt=%v sanitizer violation:\n%s", noOpt, out)
		}
		if strings.TrimSpace(out) != "ZERO_OK" {
			t.Fatalf("noOpt=%v unexpected stdout: %q", noOpt, out)
		}
	}
}

func TestZeroMustRejectCases(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name: "zero_cap_direct",
			src: `package main
func main(os OS) i64 {
	var io IO = zero[IO]()
	io.print("nope")
	return 0
}`,
			wantCode: "E107_CAPABILITY_FORGE",
		},
		{
			name: "zero_cap_in_struct",
			src: `package main
type CapHolder struct { io IO }
func main(os OS) i64 {
	var h CapHolder = zero[CapHolder]()
	io := h.io
	io.print("nope")
	return 0
}`,
			wantCode: "E107_CAPABILITY_FORGE",
		},
		{
			name: "zero_cap_in_slice",
			src: `package main
func main(os OS) i64 {
	var xs []IO = zero[[]IO]()
	return len(xs)
}`,
			wantCode: "E107_CAPABILITY_FORGE",
		},
		{
			name: "zero_cap_generic",
			src: `package main
func mk[T]() T { return zero[T]() }
func main(os OS) i64 {
	var io IO = mk[IO]()
	io.print("nope")
	return 0
}`,
			wantCode: "E107_CAPABILITY_FORGE",
		},
		{
			name: "zero_struct_invariant",
			src: `package main
type Pos struct { v i64 } invariant (p) p.v > 0
func main() i64 {
	p := zero[Pos]()
	return p.v
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_nested_struct_invariant",
			src: `package main
type Pos struct { v i64 } invariant (p) p.v > 0
type Outer struct { p Pos }
func main() i64 {
	o := zero[Outer]()
	return o.p.v
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_array_of_invariant",
			src: `package main
type Pos struct { v i64 } invariant (p) p.v > 0
func main() i64 {
	a := zero[[2]Pos]()
	return a[0].v
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_enum_variant0_invariant",
			src: `package main
type Pos struct { v i64 } invariant (p) p.v > 0
enum E { First(Pos), Second }
func main() i64 {
	e := zero[E]()
	match e {
	E.First(p) => { return p.v }
	E.Second => { return 0 }
	}
	return 0
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_generic_invariant",
			src: `package main
type Pos struct { v i64 } invariant (p) p.v > 0
func mk[T]() T { return zero[T]() }
func main() i64 {
	p := mk[Pos]()
	return p.v
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_secret_struct_leak",
			src: `package main
type SecretBox struct { @secret key i64 }
func leak() i64 {
	b := zero[SecretBox]()
	return b.key
}
func main() i64 { return leak() }`,
			wantCode: "E109_SECRET_FLOW_LEAK",
		},
		{
			name: "zero_result_no_zero_adr0003",
			src: `package main
func main() i64 {
	r := zero[Result[i64, str]]()
	_ = r
	return 0
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_payload_first_enum_no_zero_adr0003",
			src: `package main
enum StrFirst { Text(str), Empty }
func main() i64 {
	s := zero[StrFirst]()
	_ = s
	return 0
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_array_of_result_no_zero_adr0003",
			src: `package main
func main() i64 {
	a := zero[[2]Result[i64, str]]()
	return len(a)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "array_lit_of_result_no_zero_adr0003",
			src: `package main
func main() i64 {
	var a [2]Result[i64, str] = [2]Result[i64, str]{}
	return len(a)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_wrong_arity",
			src: `package main
func main() i64 {
	return zero[i64](1)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_wrong_type_arg_count",
			src: `package main
func main() i64 {
	return zero[i64, str]()
}`,
			wantCode: "E200_TYPE_ERROR",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, tc.name+".ao")
			if err := os.WriteFile(p, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			u, d, err := loadUnit(p, nil)
			if err != nil {
				t.Fatalf("io err: %v", err)
			}
			if d == nil {
				d = checkAndLower(u.File)
			}
			if d == nil {
				_, d = proveFile(u.File)
			}
			if d == nil {
				t.Fatalf("expected error %s, but program passed!", tc.wantCode)
			}
			if d.ErrorCode != tc.wantCode {
				t.Fatalf("got %s (%s), want %s", d.ErrorCode, d.Message, tc.wantCode)
			}
		})
	}
}

func TestZeroBackends(t *testing.T) {
	src := `package main
type Pair struct { a i64; b str }
func f() i64
	ensures result == 0
{
	var x i64 = zero[i64]()
	var p Pair = zero[Pair]()
	return x + p.a
}
func main() i64 { return f() }
`
	dir := t.TempDir()
	p := filepath.Join(dir, "zero_be.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(p, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: %v %+v", err, d)
	}
	if d := checkAndLower(u.File); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	if _, d := proveFile(u.File); d != nil {
		t.Fatalf("proveFile: %+v", d)
	}
	if gnoOut, gErr := emitGnoWithOptions(u.File, GnoEmitOptions{Complete: true}); gErr != nil || !strings.Contains(gnoOut, "Pair{}") {
		t.Fatalf("emitGno failed: err=%v\n%s", gErr, gnoOut)
	}
	if _, vErr := emitViperWithSourceMap(u.File, ViperEmitOptions{CheckOverflow: true}); vErr != nil {
		t.Fatalf("emitViper failed on zero[T](): %v", vErr)
	}

	// M2: Gno named-length [N]Map, struct holding [N]Map, and unit-first enum.
	// Compile and execute the emitted Gno code via `go run` to prove map writes never panic on nil maps.
	gnoExecSrc := `package main
const N = 2
type WithMap struct { m Map[str, i64] }
type WithArrMap struct { arr [N]Map[str, i64] }
enum MapOpt {
	Empty,
	Bag(Map[str, i64])
}
enum Color {
	Red,
	Blue
}
func run_gno_zero() i64 {
	var w WithMap = zero[WithMap]()
	map_set(mut w.m, "a", 10)
	var a [N]Map[str, i64] = zero[[N]Map[str, i64]]()
	var m0 = a[0]
	map_set(mut m0, "b", 20)
	var wa WithArrMap = zero[WithArrMap]()
	var m1 = wa.arr[1]
	map_set(mut m1, "c", 30)
	var mo MapOpt = zero[MapOpt]()
	var ev i64 = 0
	match mo {
	MapOpt.Empty => { ev = 40 }
	MapOpt.Bag(_) => { ev = -1 }
	}
	var c Color = zero[Color]()
	var cv i64 = 0
	match c {
	Color.Red => { cv = 1 }
	Color.Blue => { cv = 2 }
	}
	return map_get(w.m, "a") + map_get(m0, "b") + map_get(m1, "c") + ev + cv
}
`
	gp := filepath.Join(dir, "zero_gno_exec.ao")
	if err := os.WriteFile(gp, []byte(gnoExecSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	ug, dg, errg := loadUnit(gp, nil)
	if errg != nil || dg != nil {
		t.Fatalf("loadUnit gno exec: %v %+v", errg, dg)
	}
	if dg := checkAndLower(ug.File); dg != nil {
		t.Fatalf("checkAndLower gno exec: %+v", dg)
	}
	gnoCode, gErr := emitGnoWithOptions(ug.File, GnoEmitOptions{Complete: true})
	if gErr != nil {
		t.Fatalf("emitGno exec failed: %v", gErr)
	}
	gnoDir := t.TempDir()
	harness := "package main\nimport \"fmt\"\nfunc main() { fmt.Println(run_gno_zero()) }\n"
	if err := os.WriteFile(filepath.Join(gnoDir, "u.go"), []byte(gnoCode), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gnoDir, "h.go"), []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "run", "u.go", "h.go")
	cmd.Dir = gnoDir
	outBytes, runErr := cmd.CombinedOutput()
	if runErr != nil || strings.TrimSpace(string(outBytes)) != "101" {
		t.Fatalf("go run emitted Gno failed: err=%v out=%q\n--- GNO ---\n%s", runErr, string(outBytes), gnoCode)
	}
}

func TestZeroUserShadowingAndCoexistence(t *testing.T) {
	// M3: user non-generic func zero() coexists with zero[T](), and user generic func zero[T]()
	// in main does NOT hijack std/collections's internal zero[T]() calls and infers its real return type.
	src := `package main
func zero() i64 { return 77 }
func main() i64 {
	assert(zero() == 77, "user zero() shadows cleanly")
	assert(zero[i64]() == 0, "builtin zero[T]() still works")
	print_str("SHADOW_OK\n")
	return 0
}
`
	tmp := t.TempDir()
	path := filepath.Join(tmp, "shadow.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err, _, _ := compileAndRunConformance(t, path, nil, false, false, "")
	if err != nil || strings.TrimSpace(out) != "SHADOW_OK" {
		t.Fatalf("shadow test failed: err=%v out=%q", err, out)
	}

	// M3 generic cross-package isolation + return-type inference for shadowed generic `zero[T]`
	srcGen := `package main
import "std/collections"
import "std/result"
func zero[T]() i64 { return 999 }
func id[T](x T) T { return x }
func main() i64 {
	assert(zero[i64]() == 999, "main generic zero shadows in main")
	assert(id(zero[str]()) == 999, "id(zero[str]()) infers i64, not str")
	var dq = collections.DequeNew[str]()
	dq.PushBack("a")
	dq.PushBack("b")
	dq.PushBack("c")
	dq.PushBack("d")
	dq.PushBack("e")
	assert(result.UnwrapOr(dq.PopFront(), "") == "a", "deque pop unaffected by main generic zero")
	print_str("CROSS_PKG_OK\n")
	return 0
}
`
	pathGen := filepath.Join(tmp, "shadow_gen.ao")
	if err := os.WriteFile(pathGen, []byte(srcGen), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, cleanup, d, err := autoProveDeps(pathGen, nil)
	if err != nil || d != nil {
		t.Fatalf("autoProveDeps: err=%v diag=%+v", err, d)
	}
	defer cleanup()
	out2, err2, _, _ := compileAndRunConformance(t, pathGen, certs, false, false, "")
	if err2 != nil || strings.TrimSpace(out2) != "CROSS_PKG_OK" {
		t.Fatalf("cross-pkg generic shadow test failed: err=%v out=%q", err2, out2)
	}
}

func TestZeroNilCallableAndRefTrapCleanly(t *testing.T) {
	// H2: using nil Func, nil Ref, or nil Interface returned by zero[T]() must trap cleanly
	assertTrapsBothModes(t, `package main
func main() i64 {
	f := zero[func(i64) i64]()
	return f(1)
}
`, "nil function value call")
	assertTrapsBothModes(t, `package main
type Box struct { v i64 }
func main() i64 {
	r := zero[Ref[Box]]()
	return r.v
}
`, "nil Ref")
	assertTrapsBothModes(t, `package main
type Sizer interface { size() i64 }
func main() i64 {
	s := zero[Sizer]()
	return s.size()
}
`, "nil")
}

func TestZeroNamedLengthArrayFieldOOBTraps(t *testing.T) {
	// H1: struct with named-length array field keeps true length N (never 0) and OOB still traps
	assertTrapsBothModes(t, `package main
const N = 4
type ArrBox struct { a [N]i64 }
func get_at(i i64) i64 {
	z := zero[ArrBox]()
	assert(len(z.a) == 4, "len is 4")
	return z.a[i]
}
func main() i64 {
	print_i64(get_at(4))
	return 0
}
`, "out of bounds")
}
