package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compileAndRunR4(t *testing.T, src string, asan bool) (string, error) {
	t.Helper()
	return compileAndRunR4Cfg(t, src, asan, false)
}

func compileAndRunR4Cfg(t *testing.T, src string, asan bool, noProofOpt bool) (string, error) {
	t.Helper()
	tmp := t.TempDir()
	aoPath := filepath.Join(tmp, "main.ao")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	f, d := parseFile(aoPath, src)
	if d != nil {
		t.Fatalf("parse failed: %s: %s", d.ErrorCode, d.Message)
	}
	if noProofOpt {
		f.Config = &CompilerConfig{NoProofOpt: true}
	}
	if rd := resolveConsts(f); rd != nil {
		t.Fatalf("resolveConsts failed: %s: %s", rd.ErrorCode, rd.Message)
	}
	if cd := checkAndLower(f); cd != nil {
		t.Fatalf("check failed: %s: %s", cd.ErrorCode, cd.Message)
	}
	if _, pd := proveFile(f); pd != nil {
		t.Fatalf("prove failed: %s: %s", pd.ErrorCode, pd.Message)
	}
	bin := filepath.Join(tmp, "prog")
	if asan {
		cPath := filepath.Join(tmp, "prog.c")
		cSrc, err := genC(f)
		if err != nil {
			t.Fatalf("genC failed: %v", err)
		}
		if err := os.WriteFile(cPath, []byte(cSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		cc := "clang"
		cmd := exec.Command(cc, "-std=c11", "-O1", "-g", "-fsanitize=address,undefined", "-fno-omit-frame-pointer", cPath, "-lm", "-lpthread", "-o", bin)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("clang ASan build failed: %v\n%s", err, string(out))
		}
	} else {
		if err := buildNative(f, bin, nil); err != nil {
			t.Fatalf("buildNative failed: %v", err)
		}
	}
	run := exec.Command(bin)
	run.Env = append(os.Environ(), "AION_CHECK_LEAKS=1", "ASAN_OPTIONS=detect_leaks=0:halt_on_error=1", "UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1")
	out, err := run.CombinedOutput()
	return string(out), err
}

// Blind R4 (T5 High #1): ByRef closure capturing RC values by value must retain & release them (no UAF, 0 leaks).
func TestBlindR4_ByRefClosureByValueRCNoUAF(t *testing.T) {
	src := `package main
func main() i64 {
	var count i64 = 0
	var s str = str_concat("hello ", "world")
	var xs []i64 = make([]i64, 3)
	xs[0] = 42
	f := func() i64 {
		count = count + 1
		return str_byte(s, 0) + xs[0]
	}
	v := f()
	print_i64(v)
	print_i64(count)
	return 0
}
`
	out, err := compileAndRunR4(t, src, true)
	if err != nil {
		t.Fatalf("ByRef closure RC snapshot failed under ASan+UBSan: %v\n%s", err, out)
	}
	want := "1461" // 'h' (104) + 42 == 146, count == 1 (print_i64 has no newline)
	if out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

// Blind R4 (T5 High #3): `with mut` projection of Ref[T] must not be rebindable to bypass exclusivity.
func TestBlindR4_WithMutRefNotRebindable(t *testing.T) {
	src := `package main
type Box struct { x i64 }
func main() i64 {
	r1 := new(Box{x: 1})
	var r2 Ref[Box] = new(Box{x: 2})
	with ro := r1 {
		with mut b := r2 {
			b = r1
			b.x = 99
		}
		return ro.x
	}
}
`
	f, d := parseFile("rebind.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %v", d)
	}
	cd := checkFile(f)
	if cd == nil {
		t.Fatalf("expected checker to reject rebinding `with mut` Ref[T] projection, but checkFile succeeded")
	}
}

// Blind R4 (T5 Medium #10): `defer` must reject referencing a `with` / `with mut` projection.
func TestBlindR4_DeferRejectsWithProjection(t *testing.T) {
	src := `package main
func main() i64 {
	var b i64 = 100
	var x i64 = 1
	with mut b := x {
		defer b = 2
	}
	return x + b
}
`
	f, d := parseFile("defer_with.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %v", d)
	}
	cd := checkFile(f)
	if cd == nil {
		t.Fatalf("expected checker to reject defer referencing `with` projection")
	}
}

// Blind R4 (T5 Medium #11): Closure capturing a `mut Ref[T]` param must keep `mutRef` (no spurious trap).
func TestBlindR4_ClosureCapturesMutRefParam(t *testing.T) {
	src := `package main
type Box struct { x i64 }
func bump(mut r Ref[Box]) i64 {
	f := func() i64 {
		r.x = r.x + 1
		return r.x
	}
	return f()
}
func main() i64 {
	var r Ref[Box] = new(Box{x: 41})
	print_i64(bump(mut r))
	return 0
}
`
	out, err := compileAndRunR4(t, src, true)
	if err != nil {
		t.Fatalf("closure capturing mut Ref[T] failed: %v\n%s", err, out)
	}
	if strings.TrimSpace(out) != "42" {
		t.Fatalf("got %q, want 42", out)
	}
}

// Blind R4 (T5 Medium #6): IdMap left-to-right CoW snapshot and struct invariant enforcement.
func TestBlindR4_IdMapEvalOrderAndStructRule(t *testing.T) {
	srcOrder := `package main
type Node struct { id i64 }
func check_len(m IdMap, _ i64) i64 { return idmap_len(m) }
func main() i64 {
	var m IdMap = idmap_new()
	r := new(Node{id: 1})
	print_i64(check_len(m, idmap_put(m, r, 10)))
	print_i64(idmap_len(m))
	return 0
}
`
	out, err := compileAndRunR4(t, srcOrder, true)
	if err != nil {
		t.Fatalf("IdMap eval-order run failed: %v\n%s", err, out)
	}
	if out != "01" {
		t.Fatalf("IdMap CoW left-to-right broken: got %q, want \"01\"", out)
	}

	srcRule := `package main
type Node struct { id i64 }
type S struct {
	m IdMap
} invariant (s) idmap_len(s.m) <= 1
func inspect(s S) i64 { return idmap_len(s.m) }
func main() i64 {
	var s S = S{m: idmap_new()}
	a := new(Node{id: 1})
	b := new(Node{id: 2})
	_ = idmap_put(s.m, a, 1)
	_ = idmap_put(s.m, b, 2)
	return inspect(s)
}
`
	outRule, errRule := compileAndRunR4(t, srcRule, false)
	if errRule == nil || !strings.Contains(outRule, "struct invariant of S failed") {
		t.Fatalf("expected struct invariant trap on idmap_put, got err=%v out=%q", errRule, outRule)
	}
}

// Blind R4 (T5 Medium #7): Callee mutating a Ref via `push` must not be hoisted before an earlier read of that Ref.
func TestBlindR4_EvalOrderPushThroughRef(t *testing.T) {
	src := `package main
type Bag struct { xs []i64 }
type Wrap struct { b Ref[Bag] }
func add_and_tag(w Wrap) str {
	var r2 Ref[Bag] = w.b
	push(r2.xs, 99)
	return "x"
}
func main() i64 {
	r := new(Bag{xs: make([]i64, 0)})
	w := Wrap{b: r}
	v := len(r.xs) * 10 + len(add_and_tag(w))
	print_i64(v)
	return 0
}
`
	out, err := compileAndRunR4(t, src, true)
	if err != nil {
		t.Fatalf("eval-order push-through-Ref failed: %v\n%s", err, out)
	}
	if strings.TrimSpace(out) != "1" {
		t.Fatalf("eval-order broken (hoisted ref push before read): got %q, want 1", out)
	}
}

// Blind R4 (T5 Medium #8): ARM64 NEON simd_hsum_i32x4 must widen lanes to i64 before summing (matching x86/scalar).
func TestBlindR4_SimdHsumI32x4Widening(t *testing.T) {
	src := `package main
func main() i64 {
	v := simd_splat_i32x4(i32(1073741824))
	print_i64(simd_hsum_i32x4(v))
	return 0
}
`
	out, err := compileAndRunR4(t, src, false)
	if err != nil {
		t.Fatalf("simd_hsum_i32x4 failed: %v\n%s", err, out)
	}
	if strings.TrimSpace(out) != "4294967296" {
		t.Fatalf("simd_hsum_i32x4 overflowed 32-bit lane sum: got %q, want 4294967296", out)
	}
}

// Blind R4 (T3 High #1): emit-gno must return int64 (i64) for wrap_*(u64, u64), matching C & SPEC.
func TestBlindR4_EmitGnoWrapU64ReturnsI64(t *testing.T) {
	src := `package main
func below(a u64, b u64) bool {
	return wrap_sub(a, b) < 0
}
func main() i64 {
	if below(u64(0), u64(1)) {
		print_i64(1)
	} else {
		print_i64(0)
	}
	return 0
}
`
	f, d := parseFile("wrap_u64.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %v", d)
	}
	if cd := checkAndLower(f); cd != nil {
		t.Fatalf("check failed: %v", cd)
	}
	gnoSrc, err := emitGno(f)
	if err != nil {
		t.Fatalf("emitGno failed: %v", err)
	}
	if !strings.Contains(gnoSrc, "int64(") {
		t.Fatalf("expected emit-gno to cast wrap_sub(u64, u64) result to int64:\n%s", gnoSrc)
	}
	// Also verify the emitted Go/Gno code compiles and prints 1, matching C!
	cOut, err := compileAndRunR4(t, src, false)
	if err != nil || strings.TrimSpace(cOut) != "1" {
		t.Fatalf("C output mismatch: err=%v out=%q", err, cOut)
	}
}
