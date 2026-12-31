package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type r3RunCase struct {
	name string
	src  string
	want string // exact stdout; exit code must be 0 with no leak and no sanitizer report
	trap string // when set: exit code 1 and stderr contains this
	// orRefused: the checker may refuse the program, but only with this text. Without a
	// refusal the program must still build and behave as stated above.
	orRefused string
}

// runR3Cases builds every program with ASan+UBSan, runs it and compares stdout.
func runR3Cases(t *testing.T, cases []r3RunCase) {
	t.Helper()
	useSanitizerCC(t) // set once for all cases: they run side by side
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, errOut, code := buildRunHere(t, "package main\n"+c.src, c.orRefused)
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

// useSanitizerCC makes builds use ASan+UBSan and no build cache until the test ends.
func useSanitizerCC(t *testing.T) {
	t.Helper()
	t.Setenv("CC", makeSanitizerCCWrapper(t))
	skipBuildCache(t)
}

func skipBuildCache(t *testing.T) {
	t.Setenv("AION_CACHE_DIR", t.TempDir())
}

// buildRunR3 builds with the machine's own compiler.
func buildRunR3(t *testing.T, src string) (string, string, int) {
	t.Helper()
	skipBuildCache(t)
	return buildRunHere(t, src)
}

// buildRunHere changes no shared setting, so cases can run side by side.
func buildRunHere(t *testing.T, src string, orRefused ...string) (string, string, int) {
	t.Helper()
	return buildRunHereCfg(t, src, CompilerConfig{NoCache: true}, orRefused...)
}

func buildRunHereCfg(t *testing.T, src string, cfg CompilerConfig, orRefused ...string) (string, string, int) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "prog.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(path, nil)
	if err == nil && d == nil {
		u.File.SetCfg(cfg)
		d = checkFile(u.File)
	}
	if d != nil && len(orRefused) == 1 && orRefused[0] != "" && strings.Contains(d.Message, orRefused[0]) {
		t.Skipf("refused by the checker as allowed: %s", d.Message)
	}
	if err != nil || d != nil {
		t.Fatalf("load and check: %v %+v", err, d)
	}
	if _, d := proveFile(u.File); d != nil {
		t.Fatalf("proveFile: %+v", d)
	}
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

const r3Lib = `
type P struct { s str xs []str n i64 }
func mks(n i64) []str { var r []str = make([]str, 0) push(mut r, "elem-" + i64_to_str(n)) push(mut r, "elem-" + i64_to_str(n + 1)) return r }
func reset(mut xs []str) i64 { xs = mks(70) return 1 }
func resets(mut s str) i64 { s = "new-" + i64_to_str(len(s)) return 2 }
func resetm(mut m Map[str, str]) i64 { m = make(Map[str, str]) map_set(mut m, "k", "new" + i64_to_str(1)) return 1 }
func bump(mut n i64) i64 { n = n + 1 return n }
func grow(mut xs []i64) i64 { var i i64 = 0 for i < 1000 { push(mut xs, i) i = i + 1 } return 7 }
func say(s str, n i64) i64 { print_str(s) return n }
func setx(mut x i64, n i64) i64 { x = n return x }
func show2(a []str, n i64) i64 { print_str(a[0]) return len(a) + n }
func three(a i64, b i64, c i64) i64 { return a * 100 + b * 10 + c }
`

func TestR3M1OperandOrder(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{name: "call_arg_then_mut", src: r3Lib + `
func main() i64 { var xs []str = mks(1)
    print_i64(show2(xs, reset(mut xs))) print_str(xs[0]) return 0 }`, want: "elem-13elem-70"},
		{name: "struct_field_then_mut", src: r3Lib + `
func main() i64 { var xs []str = mks(1)
    p := P{s: xs[0], n: reset(mut xs)}
    print_str(p.s) return 0 }`, want: "elem-1"},
		{name: "builtin_operand_then_mut", src: r3Lib + `
func main() i64 { var m Map[str, str] = make(Map[str, str])
    map_set(mut m, "k", "orig-value-" + i64_to_str(9))
    print_str(str_slice(map_get(m, "k"), 0, resetm(mut m) + 3)) return 0 }`, want: "orig"},
		{name: "str_byte_then_mut", src: r3Lib + `
func main() i64 { var xs []str = mks(1)
    print_i64(str_byte(xs[0], reset(mut xs))) return 0 }`, want: "108"},
		{name: "mut_address_taken_last", src: r3Lib + `
func main() i64 { var xs []i64 = make([]i64, 2)
    r := setx(mut xs[0], grow(mut xs))
    print_i64(r) print_i64(xs[0]) print_i64(len(xs)) return 0 }`, want: "771002"},
		{name: "scalar_operands", src: r3Lib + `
func main() i64 { var n i64 = 1
    print_i64(n + bump(mut n)) print_str(" ")
    print_i64(bump(mut n) * 10 + n) print_str(" ")
    print_i64(three(n, bump(mut n), n)) return 0 }`, want: "3 33 344"},
		{name: "print_order_args_fields_operands", src: r3Lib + `
type T struct { a i64 b i64 c i64 }
func main() i64 {
    r := three(say("1", 1), say("2", 2), say("3", 3))
    t := T{c: say("4", 4), a: say("5", 5), b: say("6", 6)}
    k := say("7", 7) + say("8", 8) * say("9", 9)
    print_i64(r) print_i64(t.a * 100 + t.b * 10 + t.c) print_i64(k) return 0 }`, want: "12345678912356479"},
		{name: "ref_field_behind_call", src: r3Lib + `
func swap(mut r Ref[P]) i64 { r.s = "swapped" + i64_to_str(r.n) return 5 }
func cat(a str, n i64) str { return a + i64_to_str(n) }
func main() i64 { var r Ref[P] = new(P{s: "first-" + i64_to_str(0), n: 1})
    print_str(cat(r.s, swap(mut r))) print_str(r.s + i64_to_str(swap(mut r))) return 0 }`, want: "first-05swapped15"},
		{name: "map_key_and_value", src: r3Lib + `
func main() i64 { var m Map[str, i64] = make(Map[str, i64])
    var k str = "key-" + i64_to_str(1)
    map_set(mut m, k, resets(mut k))
    print_i64(map_get(m, "key-1")) print_str(k)
    if map_has(m, k) { print_i64(1) } print_i64(map_get(m, k) + resets(mut k)) return 0 }`, want: "2new-52"},
		{name: "index_base_then_index", src: r3Lib + `
func main() i64 { var xs []str = mks(1)
    print_str(xs[reset(mut xs)]) print_str(xs[1]) return 0 }`, want: "elem-71elem-71"},
		{name: "slice_expr_bounds", src: r3Lib + `
func main() i64 { var s str = "abcdef" + i64_to_str(1)
    print_str(s[0:resets(mut s)]) print_str(s) return 0 }`, want: "nenew-7"},
		{name: "append_reads_slice_first", src: r3Lib + `
func main() i64 { var xs []i64 = make([]i64, 1)
    xs = append(xs, grow(mut xs)) print_i64(len(xs)) print_i64(xs[1]) return 0 }`, want: "27"},
		{name: "multi_return_values", src: r3Lib + `
func f(mut s str) (str, i64, str) { return s, resets(mut s), s }
func main() i64 { var s str = "abc" + i64_to_str(1) a, b, c := f(mut s)
    print_str(a) print_i64(b) print_str(c) return 0 }`, want: "abc12new-4"},
		{name: "closure_changes_captured", src: r3Lib + `
func ap(a str, f scoped func() i64) i64 { return len(a) + f() }
func main() i64 { var s str = "abcdefgh" + i64_to_str(1)
    f := func() i64 { s = "z" + i64_to_str(2) return 1 }
    k := str_concat(s, i64_to_str(f()))
    print_str(k) print_str(s) return 0 }`, want: "abcdefgh11z2"},
		{name: "method_mut_receiver_last", src: r3Lib + `
func (p mut P) ed(n i64) i64 { p.s = p.s + i64_to_str(n) return n }
func repl(mut p P) i64 { p = P{s: "fresh" + i64_to_str(1), xs: mks(3), n: 0} return 4 }
func main() i64 { var p P = P{s: "old" + i64_to_str(1), xs: mks(1), n: 0}
    _ = p.ed(repl(mut p)) print_str(p.s) return 0 }`, want: "fresh14"},
		{name: "trap_after_earlier_print", src: r3Lib + `
func main() i64 { xs := make([]i64, 1) n := len(xs) + 4
    print_i64(say("a", 1) + xs[n]) return 0 }`, want: "a", trap: "out of bounds"},
		{name: "mut_index_hoists_owned_temp", src: r3Lib + `
func main() i64 { var m Map[str, i64] = make(Map[str, i64]) map_set(mut m, "a1", 1)
    var xs []i64 = make([]i64, 4)
    r := bump(mut xs[map_get(m, "a" + i64_to_str(1))]) q := bump(mut xs[len(mks(1))])
    print_i64(r + q) print_i64(xs[1]) return 0 }`, want: "21"},
	})
}

func TestR3M5ScopeFlags(t *testing.T) {
	runR3Cases(t, []r3RunCase{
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
    if true { ghost var x i64 = 5 ghost { _ = x } }
    if true { var x i64 = 1 x = x + 1 t = x }
    print_i64(t) return 0 }`, want: "2"},
	})
}

func TestR3S3SelfReferencingShadow(t *testing.T) {
	runR3Cases(t, []r3RunCase{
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
	runR3Cases(t, []r3RunCase{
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

func TestR3S4S5OwnFunctionsWin(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{name: "function_over_builtin", src: `
func str_find(a str, b str) i64 { return 99 }
func sqrt(x f64) f64 { return 7.0 }
func push(a i64, b i64) i64 { return a * b }
func fold(a i64) i64 { print_str("fold") return a }
func main() i64 { print_i64(str_find("abc", "c")) var x f64 = 4.0 print_f64(sqrt(x)) print_i64(push(6, 7)) fold(1) return 0 }`, want: "99742fold", orRefused: "is also a built-in function"},
		{name: "param_and_closure_over_function", src: `
func foo(x i64) i64 { return 0 }
func ap(foo func(i64) i64) i64 { return foo(5) }
func main() i64 { print_i64(ap(func(x i64) i64 { return x * 2 }))
    if true { foo := func(x i64) i64 { return x + 100 } print_i64(foo(1)) }
    print_i64(foo(1)) return 0 }`, want: "101010"},
		{name: "closure_over_builtin", src: `
func main() i64 { exp := func(x i64) i64 { return x + 100 } len := func(x i64) i64 { return x + 1 }
    print_i64(i64(exp(1))) print_i64(len(1)) return 0 }`, want: "1012", orRefused: "is also a built-in function"},
		{name: "function_value_after_sibling_shadow", src: `
func foo(x i64) i64 { return x + 1 }
func ap(f func(i64) i64) i64 { return f(1) }
func main() i64 { if true { foo := 5 print_i64(foo) } print_i64(ap(foo)) return 0 }`, want: "52"},
	})
}

func TestR3S8Implication(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{name: "right_side_not_run", src: `
func se(s str) bool { print_str(s) return true }
func idx() i64 { print_str("IDX") return 0 }
func main() i64 { xs := make([]i64, 2) var f bool = false var g bool = true
    a := f ==> se("x") b := f ==> xs[idx()] == 0 c := f ==> i64_to_str(idx()) == "0" d := g ==> i64_to_str(idx()) == "1"
    if a && b && c && !d { print_str("ok") } return 0 }`, want: "IDXok"},
		{name: "contract_guard", src: `
func g(xs []i64, i i64) i64 requires i >= 0 && i < 100 requires (i > 0) ==> (len(xs) > 10 / i) { return 1 }
func main() i64 { xs := make([]i64, 12) var i i64 = 0 print_i64(g(xs, i)) return 0 }`, want: "1"},
	})
}

func TestR3S10DeferInLoop(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{name: "once_per_pass", src: `
func main() i64 { var i i64 = 0 for i < 3 { defer print_i64(i) i = i + 1 } print_str("body ") return 0 }`, want: "body 333"},
		{name: "lifo_mixed_with_plain", src: `
func f(n i64) i64 { var i i64 = 0
    defer print_str("A")
    for i < n { if i == 1 { defer print_str("X") } defer print_str("Y") i = i + 1 if i == 5 { return i } }
    defer print_str("B")
    return 0 }
func main() i64 { _ = f(2) print_str("|") _ = f(9) print_str("|") _ = f(0) return 0 }`, want: "BYXYA|YYYYXYA|BA"},
		{name: "return_before_later_defer", src: `
func f(b bool) i64 { defer print_str("1") if b { return 1 } s := "x" + i64_to_str(2) defer print_str(s) if b { print_str("no") } return 2 }
func main() i64 { _ = f(true) _ = f(false) return 0 }`, want: "1x21"},
		{name: "defer_sees_its_own_variable", src: `
func f() i64 { var s str = "outer" + i64_to_str(1) defer print_str(s)
    if true { s := 7 print_i64(s) return s } return 0 }
func main() i64 { _ = f() return 0 }`, want: "7outer1"},
		{name: "closure_defer_loop", src: `
func main() i64 { f := func(n i64) i64 { var i i64 = 0 for i < n { defer print_str("d") i = i + 1 } return i }
    print_i64(f(20)) return 0 }`, want: "dddddddddddddddddddd20"},
	})
}

func TestR3S11StringBytes(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{name: "nul_and_trigraph", src: "\nfunc main() i64 { s := \"\x00b\" print_i64(len(s)) print_i64(i64(s[0])) print_i64(i64(s[1]))\n" +
			"t := \"\x01ab\" print_i64(len(t)) print_str(\"what??/|\") print_i64(len(\"a\x00\" + \"b\")) return 0 }", want: "20983what??/|3"},
		{name: "c1_control_and_bad_utf8", src: "\nfunc main() i64 { s := \"x\u0085y\" print_i64(len(s)) print_i64(i64(s[2])) t := \"\xffb\" print_i64(i64(t[0])) print_i64(len(t)) return 0 }", want: "41332552"},
		{name: "print_keeps_nul", src: "\nfunc main() i64 { s := \"a\x00b\" print_str(s + \"\x00\") return 0 }", want: "a\x00b\x00"},
	})
}

func TestR3S15DiscardedMultiReturn(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{name: "released", src: `
func two() (str, []str) { var r []str = make([]str, 0) push(mut r, "c" + "d") return "a" + "b", r }
func main() i64 { two() _, _ = two() f := func() i64 { two() return 1 } print_i64(f()) return 0 }`, want: "1"},
	})
}

func TestR3S16RequiresAndMaps(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{name: "computed_requires", src: `
func g(xs []i64, i i64) i64 requires i >= 0 && i < 5 requires len(xs) == 10 requires xs[i + 1] > 0 { return 1 }
func h(s str) i64 requires len(s) > 0 requires s[0:1] == "a" requires s + "x" == "ax" { return 1 }
func main() i64 { var xs []i64 = make([]i64, 10) xs[1] = 5 print_i64(g(xs, 0)) print_i64(h("a")) return 0 }`, want: "11"},
		{name: "integer_and_bool_map_keys", src: `
func main() i64 { var m Map[u64, i64] = make(Map[u64, i64]) var b Map[bool, str] = make(Map[bool, str]) var s Map[i8, i64] = make(Map[i8, i64])
    var big u64 = 18446744073709551615 var one u64 = 1 var neg i8 = -5 var pos i8 = 5
    map_set(mut m, big, 1) map_set(mut m, one, 2) map_set(mut b, true, "t" + "r") map_set(mut s, pos, 3) map_set(mut s, neg, 4)
    print_i64(map_get(m, big)) assert(map_has(m, one)) print_str(map_get(b, true)) assert(!map_has(b, false))
    print_i64(map_get(s, neg)) print_i64(map_del(mut s, pos)) print_i64(len(s)) return 0 }`, want: "1tr411"},
	})
}

func TestR3S16DeepExpressions(t *testing.T) {
	sum := "1" + strings.Repeat(" + 1", 999)
	runR3Cases(t, []r3RunCase{
		{name: "long_sum", src: "\nfunc main() i64 { x := " + sum + " print_i64(x) return 0 }", want: "1000"},
		{name: "long_and_in_loop", src: "\nfunc t(n i64) bool { print_i64(n) return n < 2 }\nfunc main() i64 { var i i64 = 0 for t(i)" + strings.Repeat(" && i < 5", 400) + " { i = i + 1 } x := 1 + (2 * (3 + " + strings.Repeat("(i + ", 60) + "1" + strings.Repeat(")", 60) + ")) print_i64(x) return 0 }", want: "012249"},
		{name: "long_sum_of_calls", src: "\nfunc f(n i64) i64 { return n }\nfunc main() i64 { x := " + strings.ReplaceAll(sum, "1", "f(1)") + " print_i64(x) return 0 }", want: "1000"},
	})
}

func TestR3M7InterfaceCalls(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{name: "receiver_locked_against_closure", src: `
type P struct { name str n i64 }
type Namer interface { show(f scoped func() i64) i64 }
func (p P) show(f scoped func() i64) i64 { k := f() print_str(p.name) return k }
func call(a Namer, f scoped func() i64) i64 { return a.show(f) }
func main() i64 { var r Ref[P] = new(P{name: "hello-" + i64_to_str(42), n: 1})
    _ = call(r, func() i64 { r.name = "other-" + i64_to_str(7) return 3 }) return 0 }`, trap: "exclusivity violation"},
		{name: "read_only_reentry_ok", src: `
type P struct { name str }
type Namer interface { show(f scoped func() i64) i64 size() i64 }
func (p P) show(f scoped func() i64) i64 { k := f() print_str(p.name) return k }
func (p P) size() i64 { return len(p.name) }
func main() i64 { var a Namer = P{name: "ab" + i64_to_str(1)} var b Namer = a
    print_i64(a.show(func() i64 { return b.size() })) return 0 }`, want: "ab13"},
		{name: "receiver_replaced_by_argument", src: `
type P struct { name str }
type Namer interface { show(n i64) i64 }
func (p P) show(n i64) i64 { print_str(p.name) return n }
func repl(mut a Namer) i64 { a = P{name: "new" + i64_to_str(1)} return 2 }
func main() i64 { var a Namer = P{name: "old" + i64_to_str(1)} print_i64(a.show(repl(mut a))) print_i64(a.show(3)) return 0 }`, want: "old12new13"},
		{name: "mut_slice_scalar_struct_params", src: `
type Q struct { n i64 s str }
type Ad interface { add(mut xs []i64, mut n i64, mut q Q) i64 }
type A struct { k i64 }
func (a A) add(mut xs []i64, mut n i64, mut q Q) i64 { push(mut xs, a.k) xs = append(xs, 6) n = n + 1 q.n = q.n + a.k q.s = q.s + "!" return len(xs) }
func main() i64 { var a Ad = A{k: 5} var xs []i64 = make([]i64, 0) var n i64 = 0 var r i64 = 6 var q Q = Q{n: 1, s: "s" + i64_to_str(1)}
    print_i64(a.add(mut xs, mut n, mut q)) print_i64(a.add(mut xs, mut r, mut q)) print_i64(len(xs)) print_i64(n) print_i64(q.n) print_str(q.s) print_i64(xs[1]) return 0 }`, want: "2441" + "11s1!!6"},
		{name: "mut_slice_reassigned", src: `
type Z interface { zap(mut xs []i64) i64 }
type A struct { k i64 }
func (a A) zap(mut xs []i64) i64 { xs = make([]i64, 1) return 1 }
func main() i64 { var z Z = A{k: 1} var xs []i64 = make([]i64, 4000) _ = z.zap(mut xs) print_i64(len(xs)) return 0 }`, want: "1"},
		{name: "methods_named_inc_dec", src: `
type C interface { inc() i64 dec() i64 get() i64 }
type A struct { v i64 }
func (a mut A) inc() i64 { a.v = a.v + 1 return 0 }
func (a mut A) dec() i64 { a.v = a.v - 10 return 0 }
func (a A) get() i64 { return a.v }
func main() i64 { var c C = new(A{v: 1}) _ = c.inc() _ = c.inc() print_i64(c.get()) _ = c.dec() print_i64(c.get()) return 0 }`, want: "3-7"},
		{name: "nested_fn_types", src: `
func inc(x i64) i64 { return x + 1 }
func tw(f func(i64) i64) i64 { return f(f(1)) }
func ap(g func(func(i64) i64) i64, f func(i64) i64) i64 { return g(f) }
func main() i64 { print_i64(ap(tw, inc)) return 0 }`, want: "3"},
		{name: "fn_types_in_containers", src: `
func mk(n i64) func() i64 { return func() i64 { return n } }
func sum(fs []func() i64, x i64) i64 { var t i64 = 0 var i i64 = 0 for i < len(fs) { h := fs[i] t = t + h() + x i = i + 1 } return t }
func main() i64 {
    ch := make(Chan[func() i64], 2) _ = chan_send(ch, mk(1)) g := chan_recv(ch) print_i64(g())
    var m Map[str, func() i64] = make(Map[str, func() i64]) map_set(mut m, "a" + i64_to_str(1), mk(2)) f := map_get(m, "a1") print_i64(f())
    mu := make(Mutex[func() i64], mk(3)) h := mutex_get(mu) print_i64(h())
    var fs []func() i64 = make([]func() i64, 0) push(mut fs, g) push(mut fs, f)
    k := func(q []func() i64, x i64) i64 { return sum(q, x) + x } print_i64(k(fs, 10)) return 0 }`, want: "12333"},
		{name: "double_negation", src: `
func main() i64 { y := 2.5 print_f64(-(-y)) assert(-(-5.0) == 5.0) print_f64(-(-(-y))) return 0 }`, want: "2.5-2.5"},
		{name: "underscore_names", src: `
type A struct { x i64 }
func (a A) m() i64 { return a.x }
func A__m(a A) i64 { return a.x + 1 }
func (a A) n__k() i64 { return a.x + 2 }
func A__n__k(a A) i64 { return a.x + 3 }
func main() i64 { a := A{x: 1} print_i64(a.m()) print_i64(A__m(a)) print_i64(a.n__k()) print_i64(A__n__k(a)) return 0 }`, want: "1234", orRefused: "both get the same name in the generated code"},
		{name: "generic_map_key_and_nested_slices_in_containers", src: `
type Set[K] struct { m Map[K, i64] }
func one[K](k K) Set[K] { var s Set[K] = Set[K]{m: make(Map[K, i64])} map_set(mut s.m, k, 1) return s }
func main() i64 { s := one("a") t := one(7) print_i64(len(s.m) + len(t.m))
    var m Map[str, [][]i64] = make(Map[str, [][]i64]) var n [][]i64 = make([][]i64, 2) n[1] = make([]i64, 3) map_set(mut m, "a", n)
    q := map_get(m, "a") print_i64(len(q[1]))
    ch := make(Chan[[][][]str], 1) var d [][][]str = make([][][]str, 1) push(mut d[0], make([]str, 5)) _ = chan_send(ch, d)
    e := chan_recv(ch) print_i64(len(e[0][0]))
    var mm Map[str, []Map[str, i64]] = make(Map[str, []Map[str, i64]]) var ms []Map[str, i64] = make([]Map[str, i64], 6) map_set(mut mm, "z", ms)
    z := map_get(mm, "z") print_i64(len(z)) return 0 }`, want: "2356"},
		{name: "captured_container_of_functions", src: `
func ap(f func() i64) i64 { return f() }
func mk(n i64) func() i64 { return func() i64 { return n } }
func main() i64 { ch := make(Chan[func() i64], 2) c2 := ch _ = chan_send(ch, mk(4)) _ = chan_send(ch, mk(5))
    print_i64(ap(func() i64 { g := chan_recv(ch) return g() }))
    print_i64(ap(func() i64 { return ap(func() i64 { g := chan_recv(c2) return g() }) })) return 0 }`, want: "45"},
		{name: "mut_struct_param_as_value", src: `
type P struct { s str n i64 }
func bump(mut p P) P { p.n = p.n + 1 q := p p.n = p.n + 5 print_i64(q.n) return p }
func main() i64 { var a P = P{s: "a" + i64_to_str(1), n: 1} b := bump(mut a) print_i64(b.n) print_str(b.s) return 0 }`, want: "27a1"},
	})
}

func TestR3M9DeepDrops(t *testing.T) {
	build := func(typ, empty, wrap string) string {
		return typ + `
func main() i64 { var h N = ` + empty + `
    var i i64 = 1
    for i < 200000 { ` + wrap + ` i = i + 1 }
    print_str("built") return 0 }`
	}
	runR3Cases(t, []r3RunCase{
		{name: "slice", src: build(`type N struct { v i64 kids []N }`, `N{v: 0, kids: make([]N, 0)}`,
			`var ks []N = make([]N, 0) push(mut ks, h) h = N{v: i, kids: ks}`), want: "built"},
		{name: "map", src: build(`type N struct { v i64 kids Map[str, N] }`, `N{v: 0, kids: make(Map[str, N])}`,
			`var ks Map[str, N] = make(Map[str, N]) map_set(mut ks, "c", h) h = N{v: i, kids: ks}`), want: "built"},
		{name: "enum_in_slice", src: build("enum K { Leaf Node(N) }\ntype N struct { v i64 kids []K }", `N{v: 0, kids: make([]K, 0)}`,
			`var ks []K = make([]K, 0) push(mut ks, K.Node(h)) h = N{v: i, kids: ks}`), want: "built"},
		{name: "closure_chain", src: `
func wrap(f func() i64) func() i64 { return func() i64 { return f() + 1 } }
func main() i64 { var f func() i64 = func() i64 { return 1 } var i i64 = 0
    for i < 200000 { f = wrap(f) i = i + 1 } print_str("built") return 0 }`, want: "built"},
		{name: "interface_chain", src: `
type L interface { size() i64 }
type E struct { n i64 }
type C struct { next L }
func (e E) size() i64 { return 0 }
func (c C) size() i64 { return 1 }
func main() i64 { var l L = E{n: 0} var i i64 = 0 for i < 200000 { l = C{next: l} i = i + 1 } print_i64(l.size()) return 0 }`, want: "1"},
	})
}

const r3DeepThread = `
type B struct { a i64 b i64 c i64 d i64 s str t str u str w str }
func rec(n i64, b B) i64 { if n == 0 { return b.a } var c B = b c.a = c.a + 1 c.s = c.s + "x" k := rec(n - 1, c) return k + c.b }
func main(os OS) i64 { sp := os.spawn() io := os.io()
    id := sp.run(func() i64 { return rec(%N%, B{a: 0, b: 0, c: 0, d: 0, s: "", t: "", u: "", w: ""}) })
    _ = io.print(i64_to_str(sp.join(id))) return 0 }`

func TestR3M10ThreadStack(t *testing.T) {
	runPlain := func(t *testing.T, dev bool, n string) (string, string, int) {
		return buildRunHereCfg(t, "package main\n"+strings.ReplaceAll(r3DeepThread, "%N%", n), CompilerConfig{DevBuild: dev, NoCache: true})
	}
	for _, dev := range []bool{false, true} {
		out, errOut, code := runPlain(t, dev, "2000")
		if code != 0 || out != "2000" {
			t.Fatalf("dev=%v depth 2000: code %d stdout %q stderr %q", dev, code, out, clip(errOut, 300))
		}
		_, errOut, code = runPlain(t, dev, "100000")
		if code != 1 || !strings.Contains(errOut, "stack overflow") {
			t.Fatalf("dev=%v runaway: code %d stderr %q", dev, code, clip(errOut, 300))
		}
	}
	// Frames too large for the depth limit must still trap instead of crashing.
	var fields, vals, adds strings.Builder
	for i := 0; i < 900; i++ {
		f := "f" + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + i64s(i)
		fields.WriteString(" " + f + " i64")
		vals.WriteString(f + ": 1, ")
		adds.WriteString("")
	}
	src := "package main\ntype W struct {" + fields.String() + " }\nfunc rec(n i64, w W) i64 { if n == 0 { return w.fa0 } var c W = w c.fa0 = n k := rec(n - 1, c) return k + c.fa0 }\n" +
		"func main(os OS) i64 { sp := os.spawn() io := os.io() w := W{" + strings.TrimSuffix(vals.String(), ", ") + "}\n id := sp.run(func() i64 { return rec(2000, w) }) _ = io.print(i64_to_str(sp.join(id))) return 0 }"
	_, errOut, code := buildRunR3(t, src)
	if code != 0 && !(code == 1 && strings.Contains(errOut, "stack overflow")) {
		t.Fatalf("large frames: code %d stderr %q", code, clip(errOut, 300))
	}
}

func i64s(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return i64s(n/10) + string(rune('0'+n%10))
}

func TestR3W2RunningThreadIsNotALeak(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{name: "still_running_at_exit", src: `
func main(os OS) i64 { sp := os.spawn() io := os.io() ck := os.clock() s := "x" + i64_to_str(1)
    id := sp.run(func() i64 { _ = ck.sleep_ms(400) return len(s) }) _ = id _ = io.print("bye") return 0 }`, want: "bye"},
	})
}

func TestR3D9ExternRunTrapsLikeBuild(t *testing.T) {
	t.Parallel()
	bin := toolsAionc(t)
	src := "package main\nextern \"C\" func unused_c(x i64) i64\nfunc add(a i64, b i64) i64 { return a + b }\nfunc main() i64 { print_i64(7) var x i64 = add(9223372036854775807, 1) if x < 0 { return 7 } return 3 }\n"
	out, err := runAioncProg(t, bin, nil, src)
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 || !strings.Contains(out, "7") || !strings.Contains(out, "integer overflow") {
		t.Fatalf("overflow must trap with code 1 in a program with extern declarations, got err %v, output %q", err, out)
	}
}

func TestR3T12HeaderChangeRebuilds(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AION_CACHE_DIR", filepath.Join(dir, "cache"))
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ao := write("h.ao", "package main\nextern \"C\" func magic() i64\nfunc main() i64 { return magic() }\n")
	c := write("h.c", "#include <stdint.h>\n#include \"mid.h\"\nint64_t magic(void) { return V; }\n")
	write("mid.h", "#include \"v.h\"\n")
	for _, want := range []int{11, 22} {
		write("v.h", "#define V "+i64s(want)+"\n")
		u, d, err := loadUnit(ao, nil)
		if err != nil || d != nil {
			t.Fatalf("%v %+v", err, d)
		}
		if d := checkFile(u.File); d != nil {
			t.Fatalf("%+v", d)
		}
		bin := filepath.Join(dir, "prog")
		if err := buildNative(u.File, bin, []string{c}); err != nil {
			t.Fatal(err)
		}
		err = exec.Command(bin).Run()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != want {
			t.Fatalf("want exit code %d after changing the header, got %v", want, err)
		}
	}
}

func TestR3T14SameCInAnyFolder(t *testing.T) {
	gen := func(root string, abs bool) string {
		for name, text := range map[string]string{
			"aion.mod":     "module demo\naion 1.0\n",
			"main.ao":      "package main\nimport \"demo/core\"\nfunc main() i64 { xs := make([]i64, 2) return core.Pick(xs, 5) }\n",
			"core/core.ao": "package core\nfunc at(xs []i64, i i64) i64 { return xs[i] }\nfunc Pick(xs []i64, i i64) i64 { f := func() i64 { return at(xs, i) } return f() }\n",
		} {
			p := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		main := filepath.Join(root, "main.ao")
		if !abs {
			old, err := os.Getwd()
			if err != nil || os.Chdir(root) != nil {
				t.Fatal("chdir", err)
			}
			defer func() { _ = os.Chdir(old) }()
			main = "main.ao"
		}
		certs, clean, d, err := autoProveDepsWithCache(main, nil, filepath.Join(root, ".aion", "certs"))
		if err != nil || d != nil {
			t.Fatalf("%v %+v", err, d)
		}
		defer clean()
		u, d, err := loadUnit(main, certs)
		if err != nil || d != nil {
			t.Fatalf("%v %+v", err, d)
		}
		if d := checkFile(u.File); d != nil {
			t.Fatalf("%+v", d)
		}
		src, err := genC(u.File)
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	a := gen(filepath.Join(t.TempDir(), "one"), true)
	b := gen(filepath.Join(t.TempDir(), "other", "deep", "two"), true)
	c := gen(filepath.Join(t.TempDir(), "three"), false)
	if a != b || a != c {
		t.Fatal("generated C depends on the project folder or on how the main file is named")
	}
	if !strings.Contains(a, `"core/core.ao"`) || !strings.Contains(a, `"main.ao"`) {
		t.Fatal("traces must still name the source files")
	}
}

func TestR3CapPrintKeepsZeroBytes(t *testing.T) {
	t.Parallel()
	src := "package main\nfunc main(os OS) i64 { io := os.io() var b []u8 = make([]u8, 3) b[0] = 65 b[2] = 66 s := bytes_to_str(b) _ = io.print(s) _ = io.println(s) return 0 }\n"
	if out, err := runAioncProg(t, toolsAionc(t), nil, src); err != nil || out != "A\x00BA\x00B\n" {
		t.Fatalf("got %q, err %v", out, err)
	}
}

func TestR3CapBuilds(t *testing.T) {
	runR3Cases(t, []r3RunCase{{name: "cap", src: `
func main() i64 { var xs []i64 = make([]i64, 3) var e []str = make([]str, 0) push(mut xs, 4)
    assert(cap(xs) >= len(xs)) assert(cap(e) >= 0) print_i64(len(xs)) return 0 }`, want: "4"}})
}

func TestR3FunctionUsedOnlyInContractBuilds(t *testing.T) {
	runR3Cases(t, []r3RunCase{{name: "contracts", src: `
pure func pos(x i64) bool { return x > 0 }
pure func small(x i64) bool { return x < 100 }
func f(x i64) i64 requires pos(x) ensures small(result) { return x }
func main() i64 { var i i64 = 1 for i < 3 { i++ } print_i64(f(i)) return 0 }`, want: "3"}})
}

func TestR3FmtKeepsSpaceAfterElseIf(t *testing.T) {
	src := "package main\n\nfunc main() {\n    i := 1\n    lo := 0\n    if i == 5 {\n        print_i64(1)\n    } else if i > lo {\n        print_i64(2)\n    }\n}\n"
	out, d := formatAionSource("e.ao", src)
	if d != nil || out != src {
		t.Fatalf("got %+v\n%s", d, out)
	}
}
