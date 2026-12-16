package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type r3Case struct {
	name string
	src  string
	want string // exact stdout; exit code must be 0 with no leak and no sanitizer report
	trap string // when set: exit code 1 and stderr contains this
}

// runR3Cases builds every program with ASan+UBSan, runs it and compares stdout.
func runR3Cases(t *testing.T, cases []r3Case) {
	t.Helper()
	wrapper := makeSanitizerCCWrapper(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, errOut, code := buildRunR3(t, wrapper, "package main\n"+c.src)
			if hasSanitizerViolation(errOut) {
				t.Fatalf("sanitizer report:\n%s", clip(errOut, 1200))
			}
			if c.trap != "" {
				if code != 1 || !strings.Contains(errOut, c.trap) || out != c.want {
					t.Fatalf("want trap %q after stdout %q; got code %d stdout %q stderr %q", c.trap, c.want, code, out, clip(errOut, 400))
				}
				return
			}
			if code != 0 || out != c.want {
				t.Fatalf("want %q; got code %d stdout %q stderr %q", c.want, code, out, clip(errOut, 400))
			}
		})
	}
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func buildRunR3(t *testing.T, cc, src string) (string, string, int) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "prog.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(path, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: %v %+v", err, d)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatalf("checkFile: %+v", d)
	}
	if _, d := proveFile(u.File); d != nil {
		t.Fatalf("proveFile: %+v", d)
	}
	if cc != "" {
		t.Setenv("CC", cc)
	}
	prev := noCacheFlag
	noCacheFlag = true
	defer func() { noCacheFlag = prev }()
	bin := filepath.Join(dir, "prog")
	if err := buildNative(u.File, bin, nil); err != nil {
		t.Fatalf("build failed: %s", clip(err.Error(), 900))
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "ASAN_OPTIONS=detect_leaks=0:detect_stack_use_after_return=1", "UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1")
	var so, se strings.Builder
	cmd.Stdout, cmd.Stderr = &so, &se
	code := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return so.String(), se.String(), code
}

func TestR3M5ScopeFlags(t *testing.T) {
	runR3Cases(t, []r3Case{
		{name: "closure_shadow_capture", src: `
func ap(f scoped func() i64) i64 { return f() }
func main() i64 { var x []i64 = make([]i64, 0)
    r := ap(func() i64 { push(mut x, 1)
        if len(x) > 0 { var x []str = make([]str, 0) push(mut x, "abcdefgh") return len(x) }
        return 0 })
    print_i64(r) print_i64(len(x)) return 0 }`, want: "11"},
		{name: "match_binding_shadows_capture", src: `
enum E { A B(i64) }
func ap(f scoped func() i64) i64 { return f() }
func main() i64 { var v i64 = 1 e := E.B(50)
    r := ap(func() i64 { v = v + 1 match e { E.B(v) => { return v } E.A => { return 0 } } return 0 })
    print_i64(r) print_i64(v) return 0 }`, want: "502"},
		{name: "shadow_mut_param_scalar_and_slice", src: `
func f(mut n i64) i64 { n = n + 1 if n > 0 { var n i64 = 50 n = n + 1 return n } return 0 }
func g(mut xs []i64) i64 { push(mut xs, 1)
    if len(xs) > 0 { var xs []i64 = make([]i64, 0) push(mut xs, 5) xs = append(xs, 6) xs[0] = 9 return len(xs) + xs[0] }
    return 0 }
func main() i64 { var x i64 = 1 var y []i64 = make([]i64, 0)
    print_i64(f(mut x)) print_i64(x) print_i64(g(mut y)) print_i64(len(y)) return 0 }`, want: "512111"},
		{name: "shadow_mut_struct_and_ref_param", src: `
type P struct { a i64 }
func f(mut p P, mut r Ref[P]) i64 { p.a = 7 r.a = 8
    if p.a > 0 { var p P = P{a: 1} var r Ref[P] = new(P{a: 2}) p.a = p.a + 10 r.a = r.a + 10 return p.a * 100 + r.a }
    return 0 }
func main() i64 { var p P = P{a: 0} var r Ref[P] = new(P{a: 0})
    print_i64(f(mut p, mut r)) print_i64(p.a) print_i64(r.a) return 0 }`, want: "111278"},
		{name: "with_alias_then_sibling_scope", src: `
type P struct { a i64 }
type Q struct { p P }
func main() i64 { var q Q = Q{p: P{a: 1}}
    with mut v := q.p { v.a = 5 if true { v := 9 print_i64(v) } v.a = v.a + 1 }
    if true { var v i64 = 3 v = v + 1 print_i64(v) }
    print_i64(q.p.a) return 0 }`, want: "946"},
		{name: "ghost_name_reused_as_real", src: `
func main() i64 { var t i64 = 0
    if true { ghost var x i64 = 5 }
    if true { var x i64 = 1 x = x + 1 t = x }
    print_i64(t) return 0 }`, want: "2"},
	})
}

func TestR3S3SelfReferencingShadow(t *testing.T) {
	runR3Cases(t, []r3Case{
		{name: "str_int_slice", src: `
func main() i64 { s := "hello" + "x" x := 42 xs := make([]i64, 3)
    if x > 0 { s := s x := x + 1 xs := append(xs, x) print_str(s) print_i64(x) print_i64(len(xs)) }
    print_i64(len(xs)) return 0 }`, want: "hellox4343"},
		{name: "struct_closure_multi_match", src: `
type P struct { a i64 s str }
enum E { A(str) B }
func two(a i64) (i64, i64) { return a, a + 1 }
func main() i64 { p := P{a: 3, s: "x" + "y"} x := 3 a := 3 e := E.A("q" + "r")
    if true { p := P{a: p.a + 1, s: p.s} print_i64(p.a) print_str(p.s)
        f := func() i64 { return x } x := f() + 1 print_i64(x)
        a, b := two(a) print_i64(a) print_i64(b) }
    match e { E.A(e) => { print_str(e) } E.B => print_str("b") }
    return 0 }`, want: "4xy434qr"},
		{name: "param_shadow_with_contract", src: `
func f(x i64) i64 requires x < 1000 ensures result == x + 1 { if true { var x i64 = x + 1 return x } return x + 1 }
func main() i64 { print_i64(f(41)) return 0 }`, want: "42"},
		{name: "with_alias_of_itself", src: `
type P struct { a i64 }
type Q struct { p P }
func main() i64 { var p Q = Q{p: P{a: 3}} with mut p := p.p { p.a = 4 } print_i64(p.p.a) return 0 }`, want: "4"},
	})
}

func TestR3S16CNames(t *testing.T) {
	runR3Cases(t, []r3Case{
		{name: "locals", src: `
func main() i64 { int := 1 double := 2 errno := 4 static := 7 NULL := 10 stdout := 11 EOF := 12 _ret := 13 INT64_MAX := 14 unix := 15 aion_fail := 16 _tmp1 := 17 _e := 18
    print_i64(int + double + errno + static + NULL + stdout + EOF + _ret + INT64_MAX + unix + aion_fail + _tmp1 + _e) return 0 }`, want: "140"},
		{name: "params_fields_variants", src: `
type S struct { int i64 register str errno i64 stdin i64 }
enum struct_ { union(i64) void }
func f(int i64, char str, void i64) i64 { return int + len(char) + void }
func g(mut default S, mut long i64) i64 { default.errno = 5 long = long + default.errno return long }
func main() i64 { var s S = S{int: 1, register: "x", errno: 3, stdin: 4} var sizeof i64 = 1
    print_i64(f(1, "ab", 3)) print_i64(g(mut s, mut sizeof)) print_i64(s.int + s.errno + s.stdin) print_str(s.register)
    e := struct_.union(4) match e { struct_.union(double) => print_i64(double) struct_.void => print_str("v") }
    return 0 }`, want: "6610x4"},
		{name: "captures_and_old", src: `
func inc(mut int i64, short_val i64, short i64) i64 requires int < 100 ensures int == old(int) + 1 { int = int + 1 return int + short + short_val }
func main() i64 { var signed i64 = 1 volatile := 5
    f := func(goto i64) i64 { return volatile + goto }
    print_i64(f(2)) print_i64(inc(mut signed, 1, 2)) return 0 }`, want: "75"},
	})
}

func TestR3S15DiscardedMultiReturn(t *testing.T) {
	runR3Cases(t, []r3Case{
		{name: "released", src: `
func two() (str, []str) { var r []str = make([]str, 0) push(mut r, "c" + "d") return "a" + "b", r }
func main() i64 { two() _ = two() f := func() i64 { two() return 1 } print_i64(f()) return 0 }`, want: "1"},
	})
}
