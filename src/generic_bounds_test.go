package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenericBoundsPositiveAndASanZeroLeaks(t *testing.T) {
	src := `package main

type Sizer interface {
	size() i64
}

type Named interface {
	name() str
}

type SafeScorer interface {
	@pure score(x i64) i64
		nopanic
		requires x >= 0 && x <= 100
		ensures result >= x
}

type Box struct {
	n i64
	label str
}

func (b Box) size() i64 { return b.n }
func (b Box) name() str { return b.label }

type GoodScorer struct {
	bonus i64
}

@pure
func (g GoodScorer) score(x i64) i64
	nopanic
	requires x >= -10 && x <= 100
	ensures result >= x
{
	if g.bonus >= 0 && g.bonus <= 10 {
		return x + g.bonus
	}
	return x
}

func measure[T: Sizer](x T) i64 {
	return x.size()
}

func describe[T: Sizer + Named](x T) str {
	return x.name() + ":" + i64_to_str(x.size())
}

func sendable_size[T: Sizer + Send](x T) i64 {
	return x.size()
}

@pure
func run_score[T: SafeScorer](s T, v i64) i64
	nopanic
	requires v >= 0 && v <= 100
	ensures result >= v
{
	return s.score(v)
}

func same_val[T: comparable](a T, b T) bool {
	return a == b
}

type Holder[T: Sizer] struct {
	item T
}

enum MaybeSized[T: Sizer] {
	Just(T),
	Empty
}

func main() i64 {
	b := Box{n: 42, label: "ok"}
	assert(measure(b) == 42, "inferred single bound")
	assert(measure[Box](b) == 42, "explicit single bound")
	assert(describe(b) == "ok:42", "composite bound")
	assert(sendable_size(b) == 42, "interface + Send bound")

	gs := GoodScorer{bonus: 5}
	assert(run_score(gs, 10) == 15, "pure nopanic contract bound")

	assert(same_val(3, 3), "comparable i64")
	assert(same_val("hi", "hi"), "comparable str")
	assert(same_val(b, Box{n: 42, label: "ok"}), "comparable struct")

	h := Holder[Box]{item: b}
	assert(h.item.size() == 42, "bounded generic struct")

	ms := MaybeSized[Box].Just(b)
	var got i64 = 0
	match ms {
	MaybeSized[Box].Just(v) => { got = v.size() }
	MaybeSized[Box].Empty => { got = -1 }
	}
	assert(got == 42, "bounded generic enum")

	print_str("BOUNDS_OK\n")
	return 0
}
`
	tmp := t.TempDir()
	path := filepath.Join(tmp, "bounds_ok.ao")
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
		if !strings.Contains(out, "BOUNDS_OK") {
			t.Fatalf("noOpt=%v missing BOUNDS_OK: %q", noOpt, out)
		}
	}
}

func TestGenericBoundsMustRejectCases(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name: "missing_method_on_func_bound",
			src: `package main
type Sizer interface { size() i64 }
type Plain struct { x i64 }
func measure[T: Sizer](v T) i64 { return v.size() }
func main() i64 { return measure(Plain{x: 1}) }`,
			wantCode: "E209_MISSING_METHOD",
		},
		{
			name: "wrong_method_signature",
			src: `package main
type Sizer interface { size() i64 }
type Bad struct { x i64 }
func (b Bad) size() str { return "nope" }
func measure[T: Sizer](v T) i64 { return 0 }
func main() i64 { return measure(Bad{x: 1}) }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "composite_bound_missing_second",
			src: `package main
type Sizer interface { size() i64 }
type Named interface { name() str }
type OnlySize struct { x i64 }
func (o OnlySize) size() i64 { return o.x }
func both[T: Sizer + Named](v T) i64 { return v.size() }
func main() i64 { return both(OnlySize{x: 1}) }`,
			wantCode: "E209_MISSING_METHOD",
		},
		{
			name: "send_bound_rejects_ref",
			src: `package main
type Box struct { x i64 }
func send_it[T: Send](v T) i64 { return 0 }
func main() i64 {
	r := new(Box{x: 1})
	return send_it(r)
}`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "composite_send_bound_rejects_non_send_struct",
			src: `package main
type Sizer interface { size() i64 }
type Inner struct { x i64 }
type BadSend struct { r Ref[Inner] }
func (b BadSend) size() i64 { return 1 }
func send_size[T: Sizer + Send](v T) i64 { return v.size() }
func main() i64 {
	return send_size(BadSend{r: new(Inner{x: 1})})
}`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "comparable_bound_rejects_slice",
			src: `package main
func eq[T: comparable](a T, b T) bool { return true }
func main() i64 {
	if eq([]i64{1}, []i64{1}) { return 1 }
	return 0
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "comparable_bound_rejects_map",
			src: `package main
func eq[T: comparable](a T, b T) bool { return true }
func main() i64 {
	m := make(Map[str, i64])
	if eq(m, m) { return 1 }
	return 0
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "pure_bound_rejects_impure_method",
			src: `package main
type PureCalc interface {
	@pure calc(x i64) i64
}
type Impure struct { v i64 }
func (im Impure) calc(x i64) i64 {
	print_i64(x)
	return x + im.v
}
func run[T: PureCalc](c T) i64 { return c.calc(1) }
func main() i64 { return run(Impure{v: 2}) }`,
			wantCode: "E106_IMPURE_EFFECT",
		},
		{
			name: "nopanic_bound_rejects_panicking_method",
			src: `package main
type SafeCalc interface {
	calc(x i64) i64
		nopanic
}
type Risky struct { v i64 }
func (r Risky) calc(x i64) i64 { return x / r.v }
func run[T: SafeCalc](c T) i64 { return c.calc(1) }
func main() i64 { return run(Risky{v: 2}) }`,
			wantCode: "E314_NOPANIC_UNPROVEN",
		},
		{
			name: "stricter_requires_contract_rejected",
			src: `package main
type Scorer interface {
	score(x i64) i64
		requires x >= 0
}
type Strict struct { k i64 }
func (s Strict) score(x i64) i64
	requires x > 10
{
	return x + s.k
}
func run[T: Scorer](s T) i64 { return s.score(20) }
func main() i64 { return run(Strict{k: 1}) }`,
			wantCode: "E301_CONTRACT_VIOLATION",
		},
		{
			name: "weaker_ensures_contract_rejected",
			src: `package main
type Scorer interface {
	score(x i64) i64
		requires x >= 0
		ensures result >= 10
}
type WeakScorer struct { k i64 }
func (w WeakScorer) score(x i64) i64
	requires x >= 0
	ensures result >= 0
{
	return x
}
func run[T: Scorer](s T) i64 { return s.score(1) }
func main() i64 { return run(WeakScorer{k: 0}) }`,
			wantCode: "E301_CONTRACT_VIOLATION",
		},
		{
			name: "unknown_bound_even_uninstantiated",
			src: `package main
func unused[T: DoesNotExist](x T) i64 { return 0 }
func main() i64 { return 0 }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "non_interface_struct_bound_rejected",
			src: `package main
type NotAnIface struct { x i64 }
func unused[T: NotAnIface](x T) i64 { return 0 }
func main() i64 { return 0 }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "bounded_struct_violation",
			src: `package main
type Sizer interface { size() i64 }
type Plain struct { x i64 }
type Wrap[T: Sizer] struct { v T }
func main() i64 {
	w := Wrap[Plain]{v: Plain{x: 1}}
	return w.v.x
}`,
			wantCode: "E209_MISSING_METHOD",
		},
		{
			name: "bounded_enum_violation",
			src: `package main
type Sizer interface { size() i64 }
type Plain struct { x i64 }
enum WrapE[T: Sizer] { One(T), None }
func main() i64 {
	w := WrapE[Plain].One(Plain{x: 1})
	match w {
	WrapE[Plain].One(v) => { return v.x }
	WrapE[Plain].None => { return 0 }
	}
}`,
			wantCode: "E209_MISSING_METHOD",
		},
		{
			name: "infinite_monomorphization_depth_limit",
			src: `package main
type Box[T] struct { v T }
func blowup[T](x T, n i64) i64 {
	if n <= 0 { return 0 }
	return blowup[Box[T]](Box[T]{v: x}, n - 1)
}
func main() i64 { return blowup[i64](1, 10) }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "branching_mono_explosion_C1",
			src: `package main
type L[T] struct { v T }
type R[T] struct { v T }
func branch[T](x T, n i64) i64 {
	if n <= 0 { return 0 }
	return branch[L[T]](L[T]{v: x}, n - 1) + branch[R[T]](R[T]{v: x}, n - 1)
}
func main() i64 { return branch[i64](1, 30) }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "doubling_type_size_explosion_C1",
			src: `package main
type Pair[A, B] struct { a A; b B }
func dbl[T](x T, n i64) i64 {
	if n <= 0 { return 0 }
	return dbl[Pair[T, T]](Pair[T, T]{a: x, b: x}, n - 1)
}
func main() i64 { return dbl[i64](1, 20) }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "recursive_method_mono_depth_C5",
			src: `package main
type Box[T] struct { v T }
type S[T] struct { v T }
func (s S[T]) m(n i64) i64 {
	if n <= 0 { return 0 }
	next := S[Box[T]]{v: Box[T]{v: s.v}}
	return next.m(n - 1)
}
func main() i64 { return S[i64]{v: 1}.m(10) }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "stricter_preserves_rejected_C3",
			src: `package main
type Scorer interface {
	score(x i64) i64
		preserves x >= 0
}
type StrictPres struct { k i64 }
func (s StrictPres) score(x i64) i64
	preserves x > 5
{ return x }
func run[T: Scorer](s T) i64 { return s.score(10) }
func main() i64 { return run(StrictPres{k: 0}) }`,
			wantCode: "E301_CONTRACT_VIOLATION",
		},
		{
			name: "unreadable_iface_promise_rejected_C3",
			src: `package main
type NonEmpty interface {
	take(xs []i64) i64
		ensures result == len(xs) * len(xs)
}
type Naive struct { k i64 }
func (n Naive) take(xs []i64) i64 { return 0 }
func run[T: NonEmpty](v T) i64 { return v.take([]i64{1}) }
func main() i64 { return run(Naive{k: 0}) }`,
			wantCode: "E301_CONTRACT_VIOLATION",
		},
		{
			name: "swapped_slice_param_names_rejected",
			src: `package main
type PairLen interface {
	pick(a []i64, b []i64) i64
		requires len(a) > 0
}
type Swapped struct { k i64 }
func (s Swapped) pick(b []i64, a []i64) i64
	requires len(a) > 0
{ return len(a) }
func run[T: PairLen](v T) i64 { return v.pick([]i64{1}, []i64{}) }
func main() i64 { return run(Swapped{k: 0}) }`,
			wantCode: "E301_CONTRACT_VIOLATION",
		},
		{
			name: "iface_arg_rejected_for_pure_nopanic_bound_C4",
			src: `package main
type PureSafe interface {
	@pure calc(x i64) i64
		nopanic
}
type Loose interface {
	calc(x i64) i64
}
func run[T: PureSafe](c T) i64 { return c.calc(1) }
func use(j Loose) i64 { return run[Loose](j) }
func main() i64 { return 0 }`,
			wantCode: "E106_IMPURE_EFFECT",
		},
		{
			name: "iface_arg_pure_missing_nopanic_C4",
			src: `package main
type PureSafe interface {
	@pure calc(x i64) i64
		nopanic
}
type PureOnly interface {
	@pure calc(x i64) i64
}
func run[T: PureSafe](c T) i64 { return c.calc(1) }
func use(j PureOnly) i64 { return run[PureOnly](j) }
func main() i64 { return 0 }`,
			wantCode: "E314_NOPANIC_UNPROVEN",
		},
		{
			name: "reserved_bound_interface_name_rejected",
			src: `package main
type Send interface { ping() i64 }
func main() i64 { return 0 }`,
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
				t.Fatalf("expected %s, but program passed!", tc.wantCode)
			}
			if d.ErrorCode != tc.wantCode {
				t.Fatalf("got %s (%s), want %s", d.ErrorCode, d.Message, tc.wantCode)
			}
		})
	}
}

func TestGenericBoundsProverDoesNotAssumeTotalOrder(t *testing.T) {
	// User-defined Ord interface and IEEE-754 floats must NOT inject total-order or reflexivity axioms into prover!
	src := `package main
type Ord interface {
	less(other i64) bool
}
type BadOrd struct { v i64 }
func (b BadOrd) less(other i64) bool { return true }

func check_ord[T: Ord](x T, a i64) bool
	ensures result == true
{
	return !x.less(a)
}

func check_float_eq[T: comparable](a T) bool
	ensures result == true
{
	return a == a
}

func main() i64 {
	var r i64 = 0
	if check_ord(BadOrd{v: 1}, 1) { r = 1 }
	if check_float_eq(0.0) { r = r + 1 }
	return r
}
`
	dir := t.TempDir()
	p := filepath.Join(dir, "ord_sound.ao")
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
	obs, pd := proveFile(u.File)
	if pd != nil {
		// Refutation with E302 is also sound.
		if pd.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
			t.Fatalf("unexpected prover error: %+v", pd)
		}
		return
	}
	for _, ob := range obs {
		if (strings.HasPrefix(ob.Fn, "check_ord__") || strings.HasPrefix(ob.Fn, "check_float_eq__")) && ob.Kind == "ensures" {
			if ob.Status == "proven" {
				t.Fatalf("prover unsoundly proved %s (%s) via bogus order/reflexivity axiom: %+v", ob.Fn, ob.Claim, ob)
			}
		}
	}
}

func TestGenericBoundsBackendsAndFmtAndLSP(t *testing.T) {
	src := `package main

type Scorer interface {
	score(x i64) i64
		requires x >= 0 && x <= 100
		ensures result >= x
}

type PlusOne struct {
	pad i64
}

func (p PlusOne) score(x i64) i64
	requires x >= 0 && x <= 100
	ensures result == x + 1
{
	return x + 1
}

func apply[T: Scorer](s T, v i64) i64
	requires v >= 0 && v <= 100
	ensures result >= v
{
	return s.score(v)
}

func main() i64 {
	return apply(PlusOne{pad: 0}, 5)
}
`
	dir := t.TempDir()
	p := filepath.Join(dir, "bounds_be.ao")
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
	if gnoOut, gErr := emitGnoWithOptions(u.File, GnoEmitOptions{Complete: true}); gErr != nil || !strings.Contains(gnoOut, "apply__PlusOne") {
		t.Fatalf("emitGno failed: err=%v\n%s", gErr, gnoOut)
	}
	if vpr, vErr := emitViperWithSourceMap(u.File, ViperEmitOptions{CheckOverflow: true}); vErr != nil || !strings.Contains(vpr.Source, "__iface_refines_Scorer_PlusOne_score") {
		t.Fatalf("emitViper failed or missing refinement check: err=%v", vErr)
	}
	formatted, fErr := formatAionSource("test.ao", "package main\nfunc f[T: A + B](x T) i64 { return 0 }\n")
	if fErr != nil {
		t.Fatalf("formatSource failed: %v", fErr)
	}
	if !strings.Contains(formatted, "[T: A + B]") {
		t.Fatalf("formatter mangled bounds: %q", formatted)
	}
	// Verify one-line slice expressions still keep `s[0:1]` tight (no bogus space after colon)
	formattedSlice, fErr2 := formatAionSource("slice.ao", "package main\nfunc f(s []i64) []i64 { return s[0:1] }\n")
	if fErr2 != nil || !strings.Contains(formattedSlice, "s[0:1]") {
		t.Fatalf("formatter mangled slice colon: err=%v out=%q", fErr2, formattedSlice)
	}

	// Verify LSP formats generic function bounds in hover detail
	pf, pd := parseFile("lsp.ao", src)
	if pd != nil {
		t.Fatalf("parseFile lsp: %+v", pd)
	}
	foundApplySig := ""
	for _, fn := range pf.Funcs {
		if fn.Name == "apply" {
			foundApplySig = formatFnSig(fn)
		}
	}
	if !strings.Contains(foundApplySig, "func apply[T: Scorer](") {
		t.Fatalf("LSP formatFnSig missing bound: %q", foundApplySig)
	}

	// Cross-package interface bound: `[T: io.Closer]`
	xpSrc := `package main
import "std/errors"
import "std/io"

type Handle struct { closed bool }
func (h mut Handle) Close() Result[Unit, errors.Error] {
	h.closed = true
	return Result[Unit, errors.Error].Ok(Unit{})
}

func close_it[T: io.Closer](mut c T) Result[Unit, errors.Error] {
	return c.Close()
}

func main() i64 {
	var h = Handle{closed: false}
	match close_it(mut h) {
	Ok(_) => {
		assert(h.closed, "closed")
		print_str("XP_BOUND_OK\n")
		return 0
	}
	Err(_) => { return 1 }
	}
}
`
	xpPath := filepath.Join(dir, "xp_bound.ao")
	if err := os.WriteFile(xpPath, []byte(xpSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, cleanup, cd, cerr := autoProveDeps(xpPath, nil)
	if cerr != nil || cd != nil {
		t.Fatalf("autoProveDeps xp_bound: err=%v diag=%+v", cerr, cd)
	}
	defer cleanup()
	out, rErr, _, _ := compileAndRunConformance(t, xpPath, certs, false, false, "")
	if rErr != nil || strings.TrimSpace(out) != "XP_BOUND_OK" {
		t.Fatalf("cross-pkg bound run failed: err=%v out=%q", rErr, out)
	}
}

func TestGenericBoundsImportedWrapperRejectsBadLocalType_C2(t *testing.T) {
	// C2: Imported generic wrapper `wrap.Wrap[U](x U)` calls bounded `wrap.Need[U: wrap.Sizer](x)`.
	// Passing a bad local type `Plain` through the imported wrapper MUST fail with E209_MISSING_METHOD,
	// both alone and when followed by a direct call.
	dir := t.TempDir()
	wrapDir := filepath.Join(dir, "wrap")
	if err := os.MkdirAll(wrapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wrapSrc := `package wrap
type Sizer interface {
	Size() i64
}
func Need[T: Sizer](x T) i64 {
	return x.Size()
}
func Wrap[U](x U) i64 {
	return Need[U](x)
}
`
	if err := os.WriteFile(filepath.Join(wrapDir, "wrap.ao"), []byte(wrapSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"via_wrapper_only", "return wrap.Wrap(Plain{x: 1})"},
		{"via_wrapper_then_direct", "a := wrap.Wrap(Plain{x: 1})\n\treturn a + wrap.Need(Plain{x: 2})"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mainPath := filepath.Join(dir, tc.name+".ao")
			mainSrc := "package main\nimport \"./wrap\"\ntype Plain struct { x i64 }\nfunc main() i64 {\n\t" + tc.body + "\n}\n"
			if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
				t.Fatal(err)
			}
			certs, cleanup, cd, cerr := autoProveDeps(mainPath, nil)
			if cerr != nil {
				t.Fatalf("autoProveDeps io err: %v", cerr)
			}
			if cleanup != nil {
				defer cleanup()
			}
			d := cd
			if d == nil {
				u, ld, lerr := loadUnit(mainPath, certs)
				if lerr != nil {
					t.Fatalf("loadUnit io err: %v", lerr)
				}
				d = ld
				if d == nil {
					d = checkAndLower(u.File)
				}
				if d == nil {
					_, d = proveFile(u.File)
				}
			}
			if d == nil || d.ErrorCode != "E209_MISSING_METHOD" {
				t.Fatalf("expected E209_MISSING_METHOD through imported wrapper, got %+v", d)
			}
		})
	}
}
