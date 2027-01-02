package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// r3Diag runs the whole front half (parse, constants, generics, checker) on one source.
func r3Diag(src string) *Diagnostic {
	f, d := parseFile("r3.ao", src)
	if d != nil {
		return d
	}
	if d := resolveConsts(f); d != nil {
		return d
	}
	if d := monomorphizeFile(f); d != nil {
		return d
	}
	return checkFile(f)
}

type r3Case struct {
	name, src string
	want      string // error code expected, "" when the program must be accepted
}

func r3Run(t *testing.T, cases []r3Case) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := c.src
			if !strings.Contains(src, "package ") {
				src = "package main\n" + src
			}
			if !strings.Contains(src, "func main(") {
				src += "\nfunc main() i64 { return 0 }\n"
			}
			d := r3Diag(src)
			switch {
			case d == nil && c.want != "":
				t.Fatalf("accepted, want %s:\n%s", c.want, src)
			case d != nil && c.want == "":
				t.Fatalf("refused with %s at %d:%d: %s\n%s", d.ErrorCode, d.Span.Line, d.Span.Col, d.Message, src)
			case d != nil && !strings.HasPrefix(d.ErrorCode, c.want):
				t.Fatalf("got %s (%s), want %s\n%s", d.ErrorCode, d.Message, c.want, src)
			}
		})
	}
}

// r3Body wraps statements in a main function.
func r3Body(stmts string) string {
	return "func main() i64 {\n" + stmts + "\nreturn 0\n}\n"
}

func r3Out(t *testing.T, src, want string) {
	t.Helper()
	if !strings.Contains(src, "package ") {
		src = "package main\n" + src
	}
	out, errOut, rc, _ := runAionCode(t, src)
	if rc != 0 || out != want {
		t.Fatalf("rc=%d out=%q err=%q, want out=%q\n%s", rc, out, errOut, want, src)
	}
}

func TestR3LexerRejectsTypos(t *testing.T) {
	r3Run(t, []r3Case{
		{"missing_comma_fields", "type P struct { a i64; b i64 }\n" + r3Body("p := P{ a: 1 b: 2 }\nprint_i64(p.a)"), "E001"},
		{"missing_comma_params", "func f(a i64 b i64) i64 { return a + b }", "E001"},
		{"fields_on_own_lines", "type P struct { a i64; b i64 }\n" + r3Body("p := P{\na: 1\nb: 2\n}\nprint_i64(p.a)"), ""},
		{"trailing_comma", "func f(a i64, b i64,) i64 { return a + b }\n" + r3Body("print_i64(f(\n1,\n2,\n))"), ""},
		{"tilde", r3Body("x := ~5\nprint_i64(x)"), "E001"},
		{"dollar", r3Body("x := 5 $\nprint_i64(x)"), "E001"},
		{"hash", r3Body("# print_i64(1)"), "E001"},
		{"question", r3Body("x := 5 ? 1\nprint_i64(x)"), "E001"},
		{"backtick", r3Body("print_str(`a)"), "E001"},
		{"unterminated_string", r3Body("print_str(\"abc)\n"), "E001"},
		{"unterminated_string_eof", "package main\nfunc main() i64 { return 0 }\n// ok\n\"abc", "E001"},
		{"string_trailing_backslash", r3Body("print_str(\"abc\\\n\")"), "E001"},
		{"bad_string_escape", r3Body("print_i64(len(\"a\\0b\"))"), "E001"},
		{"octal_look", r3Body("x := 010\nprint_i64(x)"), "E001"},
		{"octal_bad_digit", r3Body("x := 089\nprint_i64(x)"), "E001"},
		{"binary_bad_digit", r3Body("x := 0b102\nprint_i64(x)"), "E001"},
		{"octal_prefix_bad_digit", r3Body("x := 0o78\nprint_i64(x)"), "E001"},
		{"underscore_double", r3Body("x := 1__0\nprint_i64(x)"), "E001"},
		{"underscore_trailing", r3Body("x := 1_\nprint_i64(x)"), "E001"},
		{"underscore_leading_zero", r3Body("x := 0_7\nprint_i64(x)"), "E001"},
		{"ok_binary_octal_underscore", r3Body("x := 0b101 + 0o10 + 1_000\nprint_i64(x)"), ""},
		{"empty_hex", r3Body("x := 0x\nprint_i64(x)"), "E001"},
		{"hex_tail", r3Body("x := 0xfg\nprint_i64(x)"), "E001"},
		{"float_tail", r3Body("x := 1.5f\nprint_i64(1)"), "E001"},
		{"exp_without_digits", r3Body("x := 1e\nprint_i64(1)"), "E001"},
		{"empty_char", r3Body("x := ''\nprint_i64(x)"), "E001"},
		{"multi_char", r3Body("x := 'ab'\nprint_i64(x)"), "E001"},
		{"bad_char_escape", r3Body("x := '\\q'\nprint_i64(x)"), "E001"},
		{"bad_char_hex", r3Body("x := '\\xZZ'\nprint_i64(x)"), "E001"},
		{"unterminated_char", r3Body("x := 'a\nprint_i64(x)"), "E001"},
		{"non_ascii_ident", r3Body("é := 5\nprint_i64(é)"), "E001"},
		{"nul_byte", r3Body("x := 5\x00\nprint_i64(x)"), "E001"},
		{"missing_comma_args", "func f(a i64, b i64) i64 { return a + b }\nfunc main() i64 { return f(1 2) }", "E001"},

		{"ok_literals", r3Body("a := 0\nb := 0xFF\nc := 0X1f\nd := 'é'\ne := '\\u00e9'\nf := '\\''\ng := '\\x41'\nh := 1.0e-6\nprint_i64(a + b + c + d + e + f + g)\nprint_f32(h)"), ""},
		{"ok_unicode_in_text", r3Body("// héllo $ ~ #\nprint_str(\"é $ ~ # \\\\d\")"), ""},
		{"ok_bom", "\xef\xbb\xbfpackage main\nfunc main() i64 { return 0 }\n", ""},
		{"bom_in_middle", r3Body("x := \xef\xbb\xbf5\nprint_i64(x)"), "E001"},
	})
}

func TestR3NegationAndFmt(t *testing.T) {
	r3Run(t, []r3Case{
		{"min_ok", r3Body("x := -9223372036854775808\nprint_i64(x)"), ""},
		{"neg_of_min", r3Body("x := -(-9223372036854775808)\nprint_i64(x)"), "E001"},
		{"neg_of_min_spaced", r3Body("x := - -9223372036854775808\nprint_i64(x)"), "E001"},
		{"triple_neg_of_min", r3Body("x := - - -9223372036854775808\nprint_i64(x)"), "E001"},
		{"positive_2_63_is_unsigned", r3Body("x := 9223372036854775808\nprint_i64(1)"), ""},
	})
	for _, src := range []string{
		"package main\nfunc main() i64 {\ny := 5\nx := -  -y\nz := 1 - - -y\nw := x - -(-y)\nprint_i64(x + z + w)\nreturn 0\n}\n",
		"\xef\xbb\xbfpackage main\nfunc main() i64 { return 0 }\n",
	} {
		once, d := formatAionSource("x.ao", src)
		if d != nil {
			t.Fatalf("fmt refused a valid file: %s\n%s", d.Message, src)
		}
		twice, d := formatAionSource("x.ao", once)
		if d != nil || twice != once {
			t.Fatalf("fmt is not stable: %v\n%q\n%q", d, once, twice)
		}
	}
	r3Out(t, r3Body("y := 5\nprint_i64(- -y)\nprint_i64(1 - - -y)"), "5-4")
}

func TestR3IndexTargets(t *testing.T) {
	t.Parallel()
	next := "func next(mut n i64) i64 {\n\tn = n + 1\n\treturn n - 1\n}\n"
	p := "type P struct { xs []i64; n i64 }\n"
	grid := "var g [][]i64 = make([][]i64, 2)\ng[0] = make([]i64, 2)\ng[1] = make([]i64, 2)\n"
	show := "print_str(i64_to_str(g[0][0]))\nprint_str(i64_to_str(g[0][1]))\nprint_str(i64_to_str(g[1][0]))\nprint_str(i64_to_str(g[1][1]))"
	for _, c := range []struct{ name, src, want string }{
		{"plus_assign_once", next + r3Body("var n i64 = 0\nvar xs []i64 = make([]i64, 3)\nxs[next(mut n)] += 5\nprint_i64(xs[0])\nprint_i64(n)"), "51"},
		{"increment_once", next + r3Body("var n i64 = 1\nvar xs []i64 = make([]i64, 3)\nxs[next(mut n)]++\nprint_i64(xs[1])\nprint_i64(n)"), "12"},
		{"in_switch_and_match_arm", next + "enum E { A, B }\n" + r3Body("var n i64 = 0\nvar xs []i64 = make([]i64, 3)\nswitch n {\ncase 0: xs[next(mut n)] += 5\n}\nmatch E.B { A => xs[0] = 9, B => xs[next(mut n)] -= 2 }\nprint_i64(xs[0])\nprint_i64(xs[1])\nprint_i64(n)"), "5-22"},
		{"field_slice", p + r3Body("var p P = P{ xs: make([]i64, 3), n: 1 }\np.xs[p.n] = 7\np.xs[p.n] += p.xs[1]\nprint_i64(p.xs[1])"), "14"},
		{"nested_slice", r3Body(grid + "g[1][1] = 6\ng[0][1] = g[1][1] - 1\ng[1][g[0][0]] += 2\n" + show), "0526"},
		{"nested_once", next + r3Body("var n i64 = 0\n"+grid+"g[next(mut n)][next(mut n)] += 4\n"+show+"\nprint_i64(n)"), "04002"},
	} {
		t.Run(c.name, func(t *testing.T) { r3Out(t, c.src, c.want) })
	}
	r3Run(t, []r3Case{
		{"immutable_root", p + r3Body("p := P{ xs: make([]i64, 3), n: 0 }\np.xs[1] = 7"), "E103"},
		{"deferred_call_index", next + r3Body("var n i64 = 0\nvar xs []i64 = make([]i64, 3)\ndefer xs[next(mut n)] += 1"), "E001"},
		{"call_result_target", p + "func mk() P { return P{ xs: make([]i64, 3), n: 0 } }\n" + r3Body("mk().xs[1] = 7"), "E001"},
	})
}

func TestR3CallsOnExpressions(t *testing.T) {
	t.Parallel()
	a := "type A struct { v i64 }\nfunc (a A) g() i64 { return a.v }\nfunc (a A) add(x i64) A { return A{ v: a.v + x } }\n" +
		"func (a mut A) bump(by i64) { a.v = a.v + by }\nfunc mk(n i64) A { return A{ v: n } }\n"
	for _, c := range []struct{ name, src, want string }{
		{"call_call", "func adder(n i64) func(i64) i64 { return func(x i64) i64 { return x + n } }\n" + r3Body("print_i64(adder(3)(4))"), "7"},
		{"method_chain", a + r3Body("b := A{ v: 1 }.add(2).add(3)\nprint_i64(b.v)\nprint_i64(mk(4).add(1).g())"), "65"},
		{"method_on_field", a + "type B struct { a A; n i64 }\n" + r3Body("var b B = B{ a: A{ v: 4 }, n: 0 }\nb.a.bump(3)\nprint_i64(b.a.g())"), "7"},
		{"method_on_element", a + r3Body("var xs []A = make([]A, 2)\nxs[1].bump(3)\nxs[0].bump(1)\nprint_i64(xs[1].g())\nprint_i64(xs[0].g())"), "31"},
		{"method_on_ref_field", a + "type B struct { a Ref[A]; n i64 }\n" + r3Body("var b B = B{ a: new(A{ v: 4 }), n: 0 }\nb.a.bump(3)\nprint_i64(b.a.g())"), "7"},
		{"function_field", "type F struct { f func(i64) i64 }\ntype G struct { in F }\n" + r3Body("a := F{ f: func(x i64) i64 { return x + 1 } }\ng := G{ in: a }\nprint_i64(a.f(4))\nprint_i64(g.in.f(5))"), "56"},
		{"function_element", "func inc(x i64) i64 { return x + 1 }\nfunc dbl(x i64) i64 { return x * 2 }\n" + r3Body("var fs []func(i64) i64 = make([]func(i64) i64, 0)\npush(fs, inc)\npush(fs, dbl)\nvar i i64 = 1\nprint_i64(fs[0](4))\nprint_i64(fs[i](4))\nprint_i64(fs[i - 1](1))"), "582"},
		{"interface_result", "type I interface { get(k i64) i64 }\ntype V struct { v i64 }\nfunc (a V) get(k i64) i64 { return a.v * k }\nfunc pick(n i64) I { return V{ v: n } }\n" + r3Body("print_i64(pick(3).get(5))"), "15"},
		{"slice_of_call", "func xs() []i64 {\n\tvar r []i64 = make([]i64, 4)\n\tr[2] = 8\n\treturn r\n}\ntype P struct { s str }\n" + r3Body("p := P{ s: \"hello\" }\nprint_i64(xs()[1:3][1])\nprint_i64(len(xs()[1:]))\nprint_str(p.s[1:3])\nprint_str(p.s[:2])"), "83elhe"},
		{"called_at_once", r3Body("var n i64 = 1\nfunc() { n = n + 4 }()\nprint_i64(n)\nprint_i64(func(x i64) i64 { return x * 2 }(8))"), "516"},
		{"void_function_field", "type F struct {\n\tf func(i64)\n\tn i64\n}\n" + r3Body("a := F{ f: func(x i64) { print_i64(x) }, n: 2 }\na.f(a.n)"), "2"},
		{"generic_receiver", "type Box[T] struct { v T }\nfunc (b Box[T]) get() T { return b.v }\nfunc box[T](v T) Box[T] { return Box[T]{ v: v } }\n" + r3Body("print_i64(box(5).get())\nprint_str(box(\"s\").get())"), "5s"},
		{"in_condition", a + r3Body("if mk(3).g() == 3 && mk(0).g() != 1 { print_str(\"y\") }\nvar i i64 = 0\nfor i < mk(2).g() { i = i + 1 }\nprint_i64(i)"), "y2"},
	} {
		t.Run(c.name, func(t *testing.T) { r3Out(t, c.src, c.want) })
	}
	r3Run(t, []r3Case{
		{"call_thrice", "func two(n i64) func(i64) func(i64) i64 { return func(x i64) func(i64) i64 { return func(y i64) i64 { return x + n + y } } }\n" + r3Body("print_i64(two(1)(2)(4))"), ""},
		{"unknown_method", a + r3Body("print_i64(mk(1).nope())"), "E200"},
		{"call_a_number", r3Body("xs := make([]i64, 1)\nprint_i64(xs[0 + 0](1))"), "E200"},
		{"mut_on_immutable", a + "type B struct { a A; n i64 }\n" + r3Body("b := B{ a: A{ v: 4 }, n: 0 }\nb.a.bump(3)"), "E103"},
	})
	// A parenthesis on the next line starts a new statement.
	if d := r3Diag("package main\ntype P struct { f i64 }\nfunc main() i64 {\np := P{ f: 1 }\nvar x i64 = p.f\n(x) + 1\nreturn 0\n}\n"); d == nil || d.Message != "nothing uses this value" {
		t.Fatalf("next-line parenthesis: %+v", d)
	}
}

func TestR3Consts(t *testing.T) {
	t.Parallel()
	use := func(decl string) string { return decl + "\n" + r3Body("print_i64(1)") }
	r3Run(t, []r3Case{
		{"add_overflow", use("const X = 9223372036854775807 + 1"), "E200"},
		{"sub_overflow", use("const X = -9223372036854775807 - 2"), "E200"},
		{"mul_overflow", use("const X = 4611686018427387904 * 4"), "E200"},
		{"min_div_minus_one", use("const M = -9223372036854775808\nconst D = M / -1"), "E200"},
		{"neg_min", use("const M = -9223372036854775808\nconst D = -M"), "E200"},
		{"shift_64", use("const X = 1 << 64"), "E200"},
		{"shift_negative", use("const X = 1 >> (0 - 1)"), "E200"},
		{"mod_zero", use("const X = 5 % 0"), "E200"},
		{"float_inf", use("const X = 1e308 * 10.0"), "E200"},
		{"f32_inf", use("const X f32 = 1e39"), "E200"},
		{"i64_holds_u64", use("const X i64 = 18446744073709551615"), "E200"},
		{"u8_300", use("const X u8 = 300"), "E200"},
		{"typed_overflow", use("const A u8 = 200\nconst B = A + A"), "E200"},
		{"float_as_int", use("const X i64 = 1.5"), "E200"},
		{"int_as_str", use("const X str = 5"), "E200"},
		{"int_as_bool", use("const X bool = 1"), "E200"},
		{"unknown_type", use("const X Nope = 5"), "E200"},
		{"mixed_kinds", use("const X = \"a\" + 1"), "E200"},
		{"duplicate", use("const X = 1\nconst X = 2"), "E200"},
		{"duplicate_local", r3Body("const X = 1\nconst X = 2\nprint_i64(X)"), "E200"},
		{"local_in_closure", r3Body("f := func(x i64) i64 {\nconst Q = x\nreturn Q\n}\nprint_i64(f(1))"), "E200"},
		{"blank_repeats", use("const (\nA = iota\n_\n_\nB\n)"), ""},
		{"u64_max", use("const X u64 = 18446744073709551615"), ""},
		{"in_struct_invariant", "const M = 10\ntype A struct { x i64 } invariant (a) a.x < M\n" + r3Body("a := A{ x: 3 }\nprint_i64(a.x)"), ""},
	})
	for _, c := range []struct{ name, src, want string }{
		{"float_result_stays_float", "const X = 2.0 + 3.0\nconst Y = 4.0 - 2.0\n" + r3Body("print_f64(X / Y)"), "2.5"},
		{"casts_wrap_like_run_time", "const A = i64(u8(300))\nconst B = i64(i8(200))\nconst C = i64(1e30)\n" + r3Body("print_i64(A)\nprint_i64(B)\nprint_i64(C)"), "44-560"},
		{"f32_rounds", "const X = f64(f32(0.1))\n" + r3Body("if X == f64(f32(0.1)) && X != 0.1 { print_str(\"y\") }"), "y"},
		{"u64_compare", "const X u64 = 18446744073709551615\nconst B = X > 1\n" + r3Body("var y u64 = X\nif B && y > 1 { print_str(\"y\") }"), "y"},
		{"string_index_and_slice", "const X = \"abc\"\n" + r3Body("print_i64(X[1])\nprint_str(X[1:])\nprint_i64(len(X))"), "98bc3"},
		{"generic_argument", "const N = 4\nfunc cap[const K i64]() i64 { return K }\n" + r3Body("print_i64(cap[N]())"), "4"},
		{"in_ghost_and_closure", "const N = 4\n" + r3Body("f := func(x i64) i64 requires x < N { return x + N }\nghost { assert(N == 4) }\nprint_i64(f(1))"), "5"},
	} {
		t.Run(c.name, func(t *testing.T) { r3Out(t, c.src, c.want) })
	}
}

func TestR3Declarations(t *testing.T) {
	r3Run(t, []r3Case{
		{"dup_func", "func f() i64 { return 1 }\nfunc f() i64 { return 2 }", "E200"},
		{"dup_generic_func", "func f[T](x T) T { return x }\nfunc f[T](x T) T { return x }", "E200"},
		{"dup_method", "type A struct { x i64 }\nfunc (a A) m() i64 { return 1 }\nfunc (a A) m() i64 { return 2 }", "E200"},
		{"dup_struct", "type A struct { x i64 }\ntype A struct { y i64 }", "E200"},
		{"dup_struct_enum", "type A struct { x i64 }\nenum A { B }", "E200"},
		{"dup_struct_interface", "type A struct { x i64 }\ntype A interface { m() i64 }", "E200"},
		{"dup_field", "type A struct { x i64; x i64 }", "E200"},
		{"dup_variant", "enum A { B, B(i64) }", "E200"},
		{"dup_interface_method", "type A interface { m() i64\nm() i64 }", "E200"},
		{"dup_param", "func f(a i64, a i64) i64 { return a }", "E200"},
		{"dup_closure_param", r3Body("f := func(a i64, a i64) i64 { return a }\nprint_i64(f(1, 2))"), "E200"},
		{"dup_type_param", "func f[T, T](x T) T { return x }", "E200"},
		{"dup_arm", "enum A { B, C }\n" + r3Body("a := A.B\nmatch a {\nA.B => { print_i64(1) }\nA.B => { print_i64(2) }\nA.C => { print_i64(3) }\n}"), "E200"},
		{"field_given_twice", "type A struct { x i64 }\n" + r3Body("a := A{x: 1, x: 2}\nprint_i64(a.x)"), "E200"},
		{"named_then_positional", "type A struct { x i64; y i64 }\n" + r3Body("a := A{y: 5, 7}\nprint_i64(a.x)"), "E200"},
		{"unknown_var_type", r3Body("var x Nope = 5\nprint_i64(x)"), "E200"},
		{"unknown_param_type", "func f(x Nope) i64 { return 1 }", "E200"},
		{"unknown_result_type", "func f() Nope { return 1 }", "E200"},
		{"unknown_second_result", "func f() (i64, Nope) { return 1, 2 }", "E200"},
		{"unknown_field_type", "type A struct { x Nope }", "E200"},
		{"unknown_payload_type", "enum A { B(Nope) }", "E200"},
		{"unknown_element_type", "func f(xs []Nope) i64 { return 1 }", "E200"},
		{"unknown_nested_type", "func f(xs [][]Nope) i64 { return 1 }", "E200"},
		{"unknown_map_value", "func f(m Map[str, Nope]) i64 { return 1 }", "E200"},
		{"unknown_func_param", "func f(g func(Nope) i64) i64 { return 1 }", "E200"},
		{"unknown_make_type", r3Body("xs := make([]Nope, 1)\nprint_i64(len(xs))"), "E200"},
		{"unknown_closure_type", r3Body("g := func(x Nope) i64 { return 1 }\nprint_i64(g(1))"), "E200"},
		{"unknown_interface_type", "type I interface { m(x Nope) i64 }", "E200"},
		{"generic_without_arguments", "type Box[T] struct { v T }\nfunc f(b Box) i64 { return 1 }", "E200"},
		{"map_key_f64", r3Body("m := make(Map[f64, i64])\nprint_i64(len(m))"), "E200"},
		{"map_key_slice", r3Body("m := make(Map[[]u8, i64])\nprint_i64(len(m))"), "E200"},
		{"map_key_struct_with_float", "type K struct { a f32 }\nfunc f(m Map[K, i64]) i64 { return 1 }", "E200"},
		{"all_known", "type Box[T] struct { v T }\nenum E { A([]str), B }\ntype I interface { m(x f32) Map[i64, Ref[N]] }\ntype N struct { c Chan[[]u8]; f func([]i64) str }\n" +
			"func f[T](b Box[T], g scoped func(T) bool) (Mutex[i64], T) { return make(Mutex[i64], 0), b.v }", ""},
		{"same_method_two_types", "type A struct { x i64 }\ntype B struct { x i64 }\nfunc (a A) m() i64 { return 1 }\nfunc (b B) m() i64 { return 2 }", ""},
	})
}

func TestR3NamesTheBuildCannotUse(t *testing.T) {
	r3Run(t, []r3Case{
		{"main_parameter", "func main(x i64) i64 { return x }", "E200"},
		{"main_two_parameters", "func main(o OS, x i64) i64 { return x }", "E200"},
		{"main_str", "func main() str { return \"x\" }", "E200"},
		{"main_two_results", "func main() (i64, i64) { return 1, 2 }", "E200"},
		{"main_bool", "func main() bool { return true }", "E200"},
		{"call_own_len", "func len(x i64) i64 { return x }\nfunc f() i64 { return len(1) }", "E200"},
		{"call_own_cast", "func u8(x i64) i64 { return x }\nfunc f() i64 { return u8(1) }", "E200"},
		{"call_own_same_types", "func str_find(a str, b str) i64 { return 99 }\nfunc f() i64 { return str_find(\"a\", \"b\") }", "E200"},
		{"call_closure_len", "func f(len func(i64) i64) i64 { return len(4) }", "E200"},
		{"method_and_function", "type A struct { x i64 }\nfunc (a A) m() i64 { return 1 }\nfunc A__m(a A) i64 { return 2 }", "E200"},
		{"defer_defer", "func f() i64 {\ndefer defer print_str(\"q\")\nreturn 0 }", "E001"},

		{"main_os", "func main(o OS) i64 { return 0 }", ""},
		{"main_void", "func main() { print_i64(3) }", ""},
		{"method_named_len", "type A struct { x i64 }\nfunc (a A) len() i64 { return 1 }\nfunc f(a A) i64 { return a.len() }", ""},
		{"package_may_reuse_a_name", "package clock\nfunc sleep_ms(x i64) i64 { return x }\nfunc f() i64 { return sleep_ms(1) }", ""},
		{"variable_named_len", "func f(xs []i64) i64 {\nvar len i64 = 1\nreturn len }", ""},
	})
}

func TestR3NameClashMessage(t *testing.T) {
	const typ, method, fn = "package main\ntype A struct { x i64 }\n", "func (a A) m() i64 { return 1 }\n", "func A__m(a A) i64 { return 2 }\n"
	for src, want := range map[string]string{
		typ + method + fn: `function "A__m" clashes with method "A.m" (line 3), because both get the same name in the generated code; rename one`,
		typ + fn + method: `method "A.m" clashes with function "A__m" (line 3), because both get the same name in the generated code; rename one`,
		typ + "type A__b struct { x i64 }\nfunc (a A) b__c() i64 { return 1 }\nfunc (a A__b) c() i64 { return 1 }\n": `method "A__b.c" clashes with method "A.b__c" (line 4), because both get the same name in the generated code; rename one`,
		typ + method + method: `duplicate function "A.m" (first declared at line 3)`,
	} {
		if d := r3Diag(src + "func main() i64 { return 0 }\n"); d == nil || d.Message != want || d.Span.Line < 4 {
			t.Errorf("want %s\ngot  %+v\n%s", want, d, src)
		}
	}
}

func TestR3Types(t *testing.T) {
	a := "type A struct { v i64 }\nfunc (a A) m(x i64) i64 { return x }\nenum E { P(str), Q }\ntype I interface { m(x i64) i64 }\n"
	r3Run(t, []r3Case{
		{"arity_many", "func f(a i64) i64 { return a }\n" + r3Body("print_i64(f(1, 2))"), "E200"},
		{"arity_none", "func f(a i64) i64 { return a }\n" + r3Body("print_i64(f())"), "E200"},
		{"arity_method", a + r3Body("x := A{v: 1}\nprint_i64(x.m())"), "E200"},
		{"arity_chain", "func adder(n i64) func(i64) i64 { return func(x i64) i64 { return x + n } }\n" + r3Body("print_i64(adder(3)(4, 5))"), "E200"},
		{"arity_builtin", r3Body("print_i64(len(\"a\", \"b\"))"), "E200"},
		{"arity_make", r3Body("xs := make([]i64)\nprint_i64(len(xs))"), "E200"},
		{"unknown_function", r3Body("print_i64(nofn(1))"), "E100"},
		{"unknown_package_function", r3Body("print_i64(lib.nofn(1))"), "E100"},
		{"call_a_number", r3Body("x := 5\nprint_i64(x(1))"), "E200"},
		{"str_plus_int", r3Body("print_str(\"a\" + 5)"), "E200"},
		{"neg_str", r3Body("x := -\"a\""), "E200"},
		{"not_str", r3Body("x := !\"a\""), "E200"},
		{"neg_bool", r3Body("x := -true"), "E200"},
		{"if_str", r3Body("if \"a\" { print_i64(1) }"), "E200"},
		{"if_float", r3Body("if 1.5 { print_i64(1) }"), "E200"},
		{"for_slice", r3Body("xs := make([]i64, 1)\nfor xs { print_i64(1) }"), "E200"},
		{"struct_eq", a + r3Body("x := A{v: 1}\nif x == x { print_i64(1) }"), ""},
		{"enum_eq", a + r3Body("e := E.Q\nif e == E.Q { print_i64(1) }"), "E200"},
		{"enum_switch", a + r3Body("e := E.Q\nswitch e { case E.Q: print_i64(1) }"), "E200"},
		{"slice_eq", r3Body("xs := make([]i64, 1)\nys := xs\nif xs == ys { print_i64(1) }"), "E200"},
		{"func_eq", r3Body("f := func(x i64) i64 { return x }\nif f == f { print_i64(1) }"), "E200"},
		{"nil_int", r3Body("x := 5\nif x == nil { print_i64(1) }"), "E200"},
		{"str_order", r3Body("if \"a\" < \"b\" { print_i64(1) }"), ""},
		{"str_order_int", r3Body("if \"a\" < 5 { print_i64(1) }"), "E200"},
		{"chained_compare", r3Body("if 1 < 2 < 3 { print_i64(1) }"), "E200"},
		{"float_mod", r3Body("x := 5.5 % 2.0"), "E200"},
		{"float_bits", r3Body("x := 1.5 | 2.5"), "E200"},
		{"bool_sum", r3Body("x := true + true"), "E200"},
		{"float_index", r3Body("xs := make([]i64, 3)\nprint_i64(xs[1.7])"), "E200"},
		{"float_slice_bound", r3Body("s := \"abc\"\nprint_str(s[0:1.5])"), "E200"},
		{"float_store_index", r3Body("var xs = make([]i64, 3)\nxs[1.5] = 2"), "E200"},
		{"field_type", a + r3Body("x := A{v: \"s\"}"), "E200"},
		{"payload_type", a + r3Body("x := E.P(4)"), "E200"},
		{"element_type", r3Body("var xs = make([]i64, 3)\nxs[1] = \"a\""), "E200"},
		{"append_type", r3Body("var xs = make([]i64, 0)\nxs = append(xs, \"a\")"), "E200"},
		{"map_key_type", r3Body("var m = make(Map[str, i64])\nmap_set(mut m, 1, 1)"), "E200"},
		{"map_value_type", r3Body("var m = make(Map[str, i64])\nmap_set(mut m, \"a\", \"b\")"), "E200"},
		{"chan_value_type", r3Body("c := make(Chan[i64], 1)\nchan_send(c, \"a\")"), "E200"},
		{"mutex_value_type", r3Body("c := make(Mutex[i64], \"a\")"), "E200"},
		{"interface_argument", a + r3Body("var i I = A{v: 1}\nprint_i64(i.m(\"s\"))"), "E200"},
		{"closure_argument", r3Body("f := func(x i64) i64 { return x }\nprint_i64(f(\"a\"))"), "E200"},
		{"closure_signature", r3Body("var f func(i64) i64 = func(a i64, b i64) i64 { return a }"), "E200"},
		{"closure_result", "func ap(f func(i64) str) str { return f(1) }\n" + r3Body("print_str(ap(func(x i64) i64 { return x }))"), "E200"},
		{"ticket_argument", "func main(os OS) i64 {\nd := os.dir(5)\nreturn 0\n}", "E200"},
		{"return_too_many", "func two() (i64, i64) { return 1, 2, 3 }", "E200"},
		{"return_too_few", "func two() (i64, i64) { return 1 }", "E200"},
		{"return_extra", "func one() i64 { return 1, 2 }", "E200"},
		{"return_nothing", "func one() i64 { return }", "E200"},
		{"return_from_void", "func v() { return 5 }", "E200"},
		{"closure_return_nothing", r3Body("f := func(x i64) i64 { return }\nprint_i64(f(1))"), "E200"},
		{"pass_on_wrong_types", "func two() (i64, str) { return 1, \"a\" }\nfunc p() (i64, i64) { return two() }", "E200"},
		{"pair_as_value", "func two() (i64, i64) { return 1, 2 }\n" + r3Body("print_i64(two())"), "E200"},
		{"void_as_value", "func v() { print_i64(1) }\n" + r3Body("x := v()"), "E200"},
		{"void_as_argument", "func v() { print_i64(1) }\n" + r3Body("print_i64(v())"), "E200"},
		{"assign_pair_types", "func two() (i64, str) { return 1, \"a\" }\n" + r3Body("var a = \"\"\nvar b = \"\"\na, b = two()"), "E200"},
		{"break_outside", r3Body("break"), "E200"},
		{"continue_outside", r3Body("continue"), "E200"},
		{"break_in_match_only", a + r3Body("match E.Q {\nE.Q => { break }\n_ => {}\n}"), "E200"},
		{"break_in_closure", r3Body("for true {\nf := func() i64 { break\nreturn 1 }\nprint_i64(f())\n}"), "E200"},
		{"continue_in_switch_only", r3Body("switch 1 { case 1: continue }"), "E200"},

		{"requires_unknown", "func f(x i64) i64 requires y > 0 { return x }", "E100"},
		{"requires_str", "func f(x str) i64 requires x { return 1 }", "E200"},
		{"ensures_mixed", "func f(x str) i64 ensures result == x { return 1 }", "E200"},
		{"ensures_unknown_function", "func f(x i64) i64 ensures nofn(x) { return 1 }", "E106"},
		{"invariant_mixed", "type B struct { x i64 } invariant (b) b.x == \"a\"", "E200"},
		{"interface_contract", "type J interface { m(x i64) i64 requires x == \"a\" }", "E200"},
		{"closure_contract", r3Body("f := func(x i64) i64 requires x == \"a\" { return x }\nprint_i64(f(1))"), "E200"},
		{"contracts_fine", "func f(mut xs []i64, i i64) (i64, str) requires i >= 0 && i < len(xs) ensures r0 == old(xs[i]) && r1 == \"a\" ensures len(xs) == old(len(xs)) { return xs[i], \"a\" }", ""},

		{"pass_on_results", "func two() (i64, str) { return 1, \"a\" }\nfunc p() (i64, str) { return two() }\n" + r3Body("a, b := p()\n_, _ = two()\np()\nprint_i64(a)\nprint_str(b)"), ""},
		{"break_in_switch", r3Body("switch 1 { case 1: break }\nfor true { switch 2 { case 2: continue } }"), ""},
		{"map_has_condition", r3Body("m := make(Map[str, i64])\nif map_has(m, \"a\") && !is_nil(m) { print_i64(1) }"), ""},
		{"compare_handles", "type N struct { v i64 }\n" + r3Body("a := new(N{v: 1})\nb := a\nif a == b && a != nil { print_i64(1) }"), ""},
		{"functions_in_slices", r3Body("var fs = make([]func(i64) i64, 0)\nfs = append(fs, func(x i64) i64 { return x })\nf := fs[0]\nprint_i64(f(2) + fs[0](3))"), ""},
		{"void_function_value", r3Body("var g func(i64) = func(x i64) { print_i64(x) }\ng(4)"), ""},
		{"float_literals_adapt", r3Body("var x f64 = 2.0\ny := x * 1.5 + 1.0\nprint_f64(y / 2.0)"), ""},
	})
}

func TestR3ContractOnlyForms(t *testing.T) {
	r3Run(t, []r3Case{
		{"cap", "func f(xs []i64) i64 ensures result >= len(xs) { return cap(xs) }", ""},
		{"cap_of_int", "func f(x i64) i64 { return cap(x) }", "E200"},
		{"map_index", "func f(m Map[str, i64], k str) i64 requires has(m, k) ==> m[k] >= 0 { return 1 }", ""},
		{"map_index_field", "type S struct { m Map[i64, str] }\nfunc f(s S) i64 requires has(s.m, 1) ==> len(s.m[1]) > 0 { return 1 }", ""},
		{"map_index_key_type", "func f(m Map[str, i64]) i64 requires m[1] >= 0 { return 1 }", "E200"},
		{"map_index_value_type", "func f(m Map[str, str]) i64 requires m[\"a\"] >= 0 { return 1 }", "E200"},
		{"map_index_in_code", "func f(m Map[str, i64]) i64 { return m[\"a\"] }", "E200"},
	})
}

func TestR3MissingReturn(t *testing.T) {
	e := "enum E { P(i64), Q }\n"
	r3Run(t, []r3Case{
		{"if_only", "func f(x i64) i64 ensures result > 0 { if x > 0 { return 5 } }", "E200"},
		{"empty", "func f() i64 { }", "E200"},
		{"else_if_gap", "func f(x i64) i64 { if x > 0 { return 1 } else if x < 0 { return 2 } }", "E200"},
		{"counted_loop", "func f(n i64) i64 { var i = 0\nfor i < n { return i } }", "E200"},
		{"loop_with_break", "func f(n i64) i64 { for true { if n > 3 { break }\nreturn 1 } }", "E200"},
		{"loop_break_in_match", e + "func f(x E) i64 { for true { match x { E.P(v) => { break }\n_ => { return 2 } } } }", "E200"},
		{"switch_no_default", "func f(n i64) i64 { switch n { case 1: return 1 } }", "E200"},
		{"switch_break", "func f(n i64) i64 { switch n { case 1: if n > 0 { break }\nreturn 1\ndefault: return 2 } }", "E200"},
		{"match_one_arm", e + "func f(x E) i64 { match x { E.P(v) => { return v }\nE.Q => { } } }", "E200"},
		{"second_result", "func f(x i64) (i64, str) { if x > 0 { return 1, \"a\" } }", "E200"},
		{"closure", r3Body("g := func(x i64) i64 { if x > 0 { return 1 } }\nprint_i64(g(1))"), "E200"},
		{"main", "func main() i64 { print_i64(1) }", "E200"},

		{"if_else", "func f(x i64) i64 { if x > 0 { return 1 } else if x < 0 { return 2 } else { return 3 } }", ""},
		{"endless_loop", "func f(x i64) i64 { var i = x\nfor true { i++\nif i > 10 { return i } } }", ""},
		{"endless_loop_inner_breaks", "func f(x i64) i64 { var i = x\nfor true { i++\nfor true { break }\nswitch i { case 9: break\ndefault: return i } } }", ""},
		{"switch_default", "func f(n i64) i64 { switch n { case 1: return 1\ndefault: return 2 } }", ""},
		{"match_all", e + "func f(x E) i64 { match x { E.P(v) => { return v }\nE.Q => { return 2 } } }", ""},
		{"match_wildcard", e + "func f(x E) i64 { match x { E.P(v) => { return v }\n_ => { return 2 } } }", ""},
		{"region_and_with", "type A struct { x i64 }\nfunc f(mut a A) i64 { region r { with mut x := a.x { x = 1\nreturn x } } }", ""},
		{"impossible_path", "func f(x i64) i64 { if x > 0 { return 1 }\nassert(false, \"x must be positive\") }", ""},
		{"void", "func f(x i64) { if x > 0 { return } }", ""},
	})
}

func TestR3MutArguments(t *testing.T) {
	set := "func set(mut x i64) ensures x == 1 { x = 1 }\n"
	i := "type I interface { v() i64 }\ntype C struct { n i64 }\nfunc (c C) v() i64 { return c.n }\nfunc swap(mut x I) { x = C{n: 5} }\n"
	m := "type M interface { fill(mut x i64, y i64) i64 }\ntype D struct { n i64 }\nfunc (d D) fill(mut x i64, y i64) i64 { x = d.n + y\nreturn x }\n"
	r3Run(t, []r3Case{
		{"narrow_var", set + r3Body("var y i32 = 50\nset(mut y)"), "E200"},
		{"unsigned_var", set + r3Body("var y u64 = 50\nset(mut y)"), "E200"},
		{"narrow_field", set + "type N struct { v i32 }\n" + r3Body("var r = N{v: 50}\nset(mut r.v)"), "E200"},
		{"narrow_element", set + r3Body("var r = make([]u8, 3)\nset(mut r[1])"), "E200"},
		{"float_width", "func z(mut x f64) { x = 0.5 }\n" + r3Body("var y f32 = 1.5\nz(mut y)"), "E200"},
		{"struct_as_interface", i + r3Body("var c = C{n: 1}\nswap(mut c)"), "E200"},
		{"literal", set + r3Body("set(mut 3)"), "E103"},
		{"constant", set + "const K = 3\n" + r3Body("set(mut K)"), "E103"},
		{"sum", set + r3Body("var y = 1\nset(mut y + 1)"), "E103"},
		{"call_result", set + "func g() i64 { return 1 }\n" + r3Body("set(mut g())"), "E103"},
		{"unmarked_temporary", set + r3Body("set(3)"), "E103"},
		{"string_byte", set + r3Body("var s = \"abc\"\nset(mut s[0])"), "E103"},
		{"through_interface_narrow", m + r3Body("var d M = D{n: 1}\nvar y i32 = 5\nprint_i64(d.fill(mut y, 2))"), "E200"},
		{"through_interface_immutable", m + r3Body("var d M = D{n: 1}\ny := 5\nprint_i64(d.fill(mut y, 2))"), "E103"},
		{"through_interface_overlap", m + r3Body("var d M = D{n: 1}\nvar y = 5\nprint_i64(d.fill(mut y, y))"), "E102"},
		{"exact", set + "type N struct { v i64; w []i64 }\n" + r3Body("var r = N{v: 50, w: make([]i64, 2)}\nvar y = 1\nset(mut y)\nset(mut r.v)\nset(mut r.w[1])\nset(y)"), ""},
		{"exact_interface", i + r3Body("var c I = C{n: 1}\nswap(mut c)\nprint_i64(c.v())"), ""},
		{"through_interface", m + r3Body("var d M = D{n: 1}\nvar y = 5\nprint_i64(d.fill(mut y, 2))"), ""},
		{"method_on_ref", "type N struct { v i64 }\nfunc (mut n N) up() { n.v = n.v + 1 }\n" + r3Body("var r = new(N{v: 1})\nr.up()\nprint_i64(r.v)"), ""},
	})
}

func TestR3RepeatedMove(t *testing.T) {
	eat := "func eat(move x []i64) i64 { return len(x) }\n"
	xs := "xs := make([]i64, 3)\n"
	r3Run(t, []r3Case{
		{"loop", eat + r3Body(xs+"var i = 0\nfor i < 2 { eat(move xs)\ni++ }"), "E101"},
		{"loop_in_condition", eat + r3Body(xs+"for eat(move xs) > 5 { print_i64(1) }"), "E101"},
		{"loop_in_branch", eat + r3Body(xs+"var i = 0\nfor i < 2 { if i > 0 { eat(move xs) }\ni++ }"), "E101"},
		{"loop_then_continue", eat + r3Body(xs+"var i = 0\nfor true { i++\nif i < 5 { eat(move xs)\ncontinue }\nreturn 1 }"), "E101"},
		{"loop_break_of_switch", eat + r3Body(xs+"var i = 0\nfor i < 2 { i++\nswitch i { case 1: eat(move xs)\nbreak } }"), "E101"},
		{"inner_loop", eat + r3Body(xs+"var i = 0\nfor i < 2 { for true { eat(move xs)\nbreak }\ni++ }"), "E101"},
		{"method", "type A struct { v []i64 }\nfunc (a A) eat(move x []i64) i64 { return len(x) }\n" + r3Body("a := A{v: make([]i64, 1)}\n"+xs+"var i = 0\nfor i < 2 { i = i + a.eat(move xs) }"), "E101"},
		{"closure", eat + r3Body(xs+"f := func() i64 { return eat(move xs) }\nprint_i64(f() + f())"), "E101"},
		{"scoped_closure", eat + "func ap(f scoped func() i64) i64 { return f() + f() }\n" + r3Body(xs+"print_i64(ap(func() i64 { return eat(move xs) }))"), "E101"},

		{"declared_inside", eat + r3Body("var i = 0\nfor i < 2 { "+xs+"eat(move xs)\ni++ }"), ""},
		{"then_break", eat + r3Body(xs+"var i = 0\nfor i < 9 { i++\nif i == 3 { eat(move xs)\nbreak } }"), ""},
		{"return_moved", eat + r3Body(xs+"var i = 0\nfor i < 9 { i++\nif i == 3 { return eat(move xs) } }"), ""},
		{"inner_loop_leaves_both", eat + r3Body(xs+"var i = 0\nfor i < 2 { for true { return eat(move xs) }\ni++ }"), ""},
		{"closure_own_parameter", eat + r3Body(xs+"f := func(v []i64) i64 { return eat(move v) }\nprint_i64(f(xs) + f(xs))"), ""},
	})
}

func TestR3ClosureAliasing(t *testing.T) {
	h := "func hold(mut a []i64, f scoped func() i64) i64 { with mut q := a[0] { q = f() }\nreturn a[0] }\n"
	xs := "var xs = make([]i64, 2)\n"
	r3Run(t, []r3Case{
		{"literal", h + r3Body(xs+"print_i64(hold(mut xs, func() i64 { xs = make([]i64, 0)\nreturn 1 }))"), "E102"},
		{"closure_first", "func hold(f scoped func() i64, mut a []i64) i64 { a[0] = f()\nreturn 1 }\n" + r3Body(xs+"print_i64(hold(func() i64 { push(mut xs, 1)\nreturn 1 }, mut xs))"), "E102"},
		{"element", "func set(mut a i64, f scoped func() i64) { a = f() }\n" + r3Body(xs+"set(mut xs[0], func() i64 { push(mut xs, 1)\nreturn 1 })"), "E102"},
		{"receiver", "type H struct { v []i64 }\nfunc (mut h H) go(f scoped func() i64) i64 { h.v[0] = f()\nreturn 1 }\n" + r3Body("var h = H{v: make([]i64, 1)}\nprint_i64(h.go(func() i64 { h.v = make([]i64, 0)\nreturn 1 }))"), "E102"},
		{"variable", h + r3Body(xs+"g := func() i64 { xs = make([]i64, 0)\nreturn 1 }\nprint_i64(hold(mut xs, g))"), "E102"},
		{"copy_of_variable", h + r3Body(xs+"g := func() i64 { xs = make([]i64, 0)\nreturn 1 }\nk := g\nprint_i64(hold(mut xs, k))"), "E102"},
		{"closure_in_closure", h + r3Body(xs+"g := func() i64 { xs = make([]i64, 0)\nreturn 1 }\nprint_i64(hold(mut xs, func() i64 { return g() }))"), "E102"},
		{"assigned_in_branch", h + r3Body(xs+"var n = 0\nvar g scoped func() i64 = func() i64 { xs = make([]i64, 0)\nreturn 1 }\nif len(xs) > 5 { g = func() i64 { return 2 } }\nprint_i64(hold(mut xs, g) + n)"), "E102"},

		{"other_variable", h + r3Body(xs+"var n = 0\nprint_i64(hold(mut xs, func() i64 { n = n + 1\nreturn n }))"), ""},
		{"reading_closure", h + r3Body(xs+"print_i64(hold(mut xs, func() i64 { return len(xs) }))"), "E320"},
		{"replaced", h + r3Body(xs+"var g scoped func() i64 = func() i64 { xs = make([]i64, 0)\nreturn 1 }\nprint_i64(g())\ng = func() i64 { return 2 }\nprint_i64(hold(mut xs, g))"), ""},
	})
}

func TestR3ClosureParameters(t *testing.T) {
	r3Run(t, []r3Case{
		{"mut", r3Body("f := func(mut xs []i64) i64 { push(mut xs, 1)\nreturn len(xs) }\nvar a = make([]i64, 0)\nprint_i64(f(mut a))"), "E200"},
		{"mut_unused", r3Body("f := func(x i64, mut y i64) i64 { return x }\nprint_i64(1)"), "E200"},
		{"move", r3Body("f := func(sink xs []i64) i64 { return len(xs) }\nprint_i64(1)"), "E200"},
		{"as_argument", "func ap(f scoped func(i64) i64) i64 { return f(1) }\n" + r3Body("print_i64(ap(func(mut x i64) i64 { x = 2\nreturn x }))"), "E200"},
		{"plain", r3Body("f := func(xs []i64) i64 { return len(xs) }\nprint_i64(f(make([]i64, 2)))"), ""},
	})
}

func TestR3ClosureLifetime(t *testing.T) {
	v := "var z = 1\nvar f scoped func() i64 = func() i64 { return 1 }\n"
	w := "func() i64 { z = z + 1\nreturn z }"
	r3Run(t, []r3Case{
		{"branch", r3Body(v + "if z > 0 { f = " + w + " }\nprint_i64(f())"), "E105"},
		{"loop", r3Body(v + "for z < 3 { z++\nf = " + w + " }\nprint_i64(f())"), "E105"},
		{"through_inner_variable", r3Body(v + "if z > 0 { g := " + w + "\nf = g }\nprint_i64(f())"), "E105"},
		{"switch_case", r3Body(v + "switch z { case 1: f = " + w + " }\nprint_i64(f())"), "E105"},
		{"wrapped", r3Body(v + "g := " + w + "\nif z > 0 { f = func() i64 { return g() } }\nprint_i64(f())"), "E105"},
		{"with_projection", r3Body(v + "with mut q := f { q = " + w + " }\nprint_i64(f())"), "E105"},
		{"mut_parameter", "func set(mut f scoped func() i64) { var z = 1\nf = " + w + " }\n" + r3Body("print_i64(1)"), "E105"},

		{"same_block", r3Body(v + "f = " + w + "\nprint_i64(f())"), ""},
		{"inner_block_only", r3Body("var z = 1\nif z > 0 { var g scoped func() i64 = " + w + "\ng = " + w + "\nprint_i64(g()) }"), ""},
		{"no_captures", r3Body(v + "if z > 0 { f = func() i64 { return 2 } }\nprint_i64(f())"), ""},
		{"read_only", r3Body("var z = 1\nvar f = func() i64 { return 1 }\nif z > 0 { f = func() i64 { return z } }\nprint_i64(f())"), ""},
	})
}

func TestR3ThreadSafety(t *testing.T) {
	p := "type P struct { n i64 }\ntype W struct { f func() i64 }\nenum E { F(func() i64) }\nfunc launch(sp Spawn, f func() i64) i64 { return sp.run(f) }\nfunc pack(f func() i64) W { return W{f: f} }\n"
	body := func(b string) string {
		return p + "func main(os OS) i64 {\nsp := os.spawn()\nrd := os.rand_seeded(7)\nout := os.io()\nvar r = new(P{n: 1})\nvar f func() i64 = func() i64 { return 1 }\nf = func() i64 { return r.n }\n" + b + "\nreturn rd.next_i64()\n}"
	}
	r3Run(t, []r3Case{
		{"as_argument", body("_ = out.println(i64_to_str(launch(sp, f)))"), "E112"},
		{"direct", body("_ = out.println(i64_to_str(sp.run(f)))"), "E112"},
		{"copy", body("g := f\n_ = out.println(i64_to_str(launch(sp, g)))"), "E112"},
		{"typed_copy", body("var g func() i64 = f\n_ = out.println(i64_to_str(launch(sp, g)))"), "E112"},
		{"struct", body("w := W{f: f}\n_ = out.println(i64_to_str(sp.run(w.f)))"), "E112"},
		{"through_function", body("w := pack(f)\n_ = out.println(i64_to_str(sp.run(w.f)))"), "E112"},
		{"field", body("var w = W{f: func() i64 { return 1 }}\nw.f = f\n_ = out.println(i64_to_str(sp.run(w.f)))"), "E112"},
		{"slice", body("var fs = make([]func() i64, 1)\nfs[0] = f\n_ = out.println(i64_to_str(sp.run(fs[0])))"), "E112"},
		{"push", body("var fs = make([]func() i64, 0)\npush(mut fs, f)\n_ = out.println(i64_to_str(sp.run(fs[0])))"), "E112"},
		{"append", body("var fs = make([]func() i64, 0)\nfs = append(fs, f)\n_ = out.println(i64_to_str(sp.run(fs[0])))"), "E112"},
		{"map", body("var m = make(Map[str, func() i64])\nmap_set(mut m, \"a\", f)\ng := map_get(m, \"a\")\n_ = out.println(i64_to_str(sp.run(g)))"), "E112"},
		{"enum", body("e := E.F(f)\nmatch e { E.F(g) => { _ = out.println(i64_to_str(sp.run(g))) } }"), "E112"},
		{"captured", body("g := func() i64 { return f() }\n_ = out.println(i64_to_str(launch(sp, g)))"), "E112"},
		{"returned", p + "func mk(r Ref[P]) func() i64 { var f func() i64 = func() i64 { return 1 }\nf = func() i64 { return r.n }\nreturn f }\n" + r3Body("print_i64(mk(new(P{n: 1}))())"), "E112"},
		{"rand_ticket", body("_ = out.println(i64_to_str(sp.run(func() i64 { return rd.next_i64() })))"), "E112"},
		{"rand_ticket_stored", body("g := func() i64 { return rd.next_i64() }\n_ = out.println(i64_to_str(launch(sp, g)))"), "E112"},

		{"local_call", body("_ = out.println(i64_to_str(f()))"), ""},
		{"replaced", body("f = func() i64 { return 2 }\n_ = out.println(i64_to_str(launch(sp, f)))"), ""},
		{"thread_safe", body("m := make(Mutex[i64], 0)\n_ = out.println(i64_to_str(launch(sp, func() i64 { mutex_set(m, 1)\nreturn 1 })))"), ""},
		{"rand_on_one_thread", body("g := func() i64 { return rd.next_i64() }\n_ = out.println(i64_to_str(g()))"), ""},
	})
}

func TestR3Defer(t *testing.T) {
	pre := "func ap(f scoped func() i64) i64 { return f() }\nfunc show(s str) i64 { print_str(s)\nreturn 0 }\nenum E { P(i64), Q }\n"
	in := "var n = 3\nif n > 0 { var s = \"in\"\n"
	r3Run(t, []r3Case{
		{"closure", pre + r3Body(in+"defer ap(func() i64 { return show(s) }) }"), "E200"},
		{"closure_writes", pre + r3Body(in+"defer ap(func() i64 { s = \"b\"\nreturn 1 }) }"), "E200"},
		{"closure_in_closure", pre + r3Body(in+"defer ap(func() i64 { return ap(func() i64 { return show(s) }) }) }"), "E200"},
		{"block_loop", pre + r3Body(in+"defer for len(s) < 3 { s = s + \"x\" } }"), "E200"},
		{"block_switch", pre + r3Body(in+"defer switch n { case 1: show(s) } }"), "E200"},
		{"block_match", pre + r3Body(in+"defer match E.Q { E.P(v) => { }\n_ => { show(s) } } }"), "E200"},
		{"block_with", pre + r3Body(in+"defer with mut q := s { q = \"b\" } }"), "E200"},
		{"shadowed", pre + r3Body("var s = \"out\"\nif len(s) > 0 { var s = \"in\"\ndefer ap(func() i64 { return show(s) }) }"), "E200"},

		{"closure_over_outer", pre + r3Body("var s = \"out\"\nif len(s) > 0 { defer ap(func() i64 { return show(s) }) }"), ""},
		{"closure_own_local", pre + r3Body("if 1 > 0 { var s = \"in\"\nshow(s)\ndefer ap(func() i64 { var s = \"mine\"\nreturn show(s) }) }"), ""},
	})
}

func TestR3SecretFlow(t *testing.T) {
	pre := `type P struct { n i64 }
type H struct { pub i64; @secret key i64; out IO }
type I interface { m() i64 }
type A struct { n i64 }
func (a A) m() i64 { return a.n }
type B struct { n i64 }
func (b B) m() i64 { return b.n + 1 }
enum E { V(i64), N }
func say(out IO, msg str) bool { _ = out.println(msg)
return true }
func say2(out IO, msg str) { if len(msg) > 0 { say(out, msg) } }
func set(@secret k i64, @secret mut o i64) { o = k }
func add(@secret a i64, @secret b i64) { }
func bump(r Ref[P]) { var q = r
q.n = q.n + 1 }
func stop(x i64) { assert(x > 0, "x") }
func twice(x i64) i64 { var y = x
y = y * 2
return y }
`
	f := func(b string) string {
		return pre + "func f(out IO, mut h H, pub i64, @secret key i64, @secret ks str) i64 {\n" + b + "\nreturn 0\n}\n" + r3Body("print_i64(1)")
	}
	bad := map[string]string{
		"and":                   "b := (key == 42) && say(out, \"x\")",
		"or":                    "b := (key == 42) || say(out, \"x\")",
		"and_in_condition":      "if key == 42 && say(out, \"x\") { }",
		"helper":                "if key > 1 { say(out, \"1\") }",
		"helper_of_helper":      "if key > 1 { say2(out, \"1\") }",
		"helper_changes_shared": "r := new(P{n: 1})\nif key > 1 { bump(r) }\n_ = out.println(i64_to_str(r.n))",
		"helper_stops":          "if key > 1 { stop(0) }",
		"out_parameter":         "var o = 0\nset(key, mut o)\n_ = out.println(i64_to_str(o))",
		"out_parameter_field":   "set(key, mut h.pub)",
		"mutex":                 "mu := make(Mutex[i64], 0)\nmutex_set(mu, key)\n_ = out.println(i64_to_str(mutex_get(mu)))",
		"mutex_in_branch":       "mu := make(Mutex[i64], 0)\nif key > 1 { mutex_set(mu, 1) }",
		"mutex_with":            "mu := make(Mutex[i64], 0)\nwith mut g := mu { g = key }",
		"channel_in_branch":     "c := make(Chan[i64], 1)\nchan_send(c, 1)\nif key > 1 { chan_close(c) }",
		"assert_message":        "assert(pub == 2, ks)",
		"assert_condition":      "assert(key == 2, \"no\")",
		"assert_in_branch":      "if key > 1 { assert(false, \"big\") }",
		"shared_alias":          "p := new(P{n: 1})\n@secret var r = p\nr.n = key\n_ = out.println(i64_to_str(p.n))",
		"shared_alias_assigned": "p := new(P{n: 1})\n@secret var r = new(P{n: 1})\nr = p\nr.n = key",
		"secret_function":       "@secret var g func() i64 = func() i64 { return pub }\nif key > 1 { g = func() i64 { _ = out.println(\"1\")\nreturn 1 } }\ng()",
		"secret_dispatch":       "@secret var i I = A{n: 1}\nif key > 1 { i = B{n: 1} }\n_ = out.println(i64_to_str(declassify(i.m())))",
		"match_payload":         "match E.V(key) { E.V(v) => { _ = out.println(i64_to_str(v)) }\nE.N => { } }",
		"closure":               "g := func() i64 { _ = out.println(i64_to_str(key))\nreturn 1 }",
		"closure_return":        "g := func() i64 { return key }",
		"field_capability":      "o := h.out\n_ = o.println(i64_to_str(key))",
		"field_secret":          "_ = out.println(i64_to_str(h.key))",
		"element_index":         "var xs = make([]i64, 9)\nxs[key] = 1",
		"map_key":               "var m = make(Map[str, i64])\nmap_set(mut m, ks, 1)",
		"shadowed_output":       "if pub > 0 { out := 5\nprint_i64(out) }\n_ = out.println(ks)",
		"loop_condition":        "for key > 1 && say(out, \"x\") { }",
		"switch":                "switch pub { case key: say(out, \"x\") }",
		"switch_default_first":  "switch pub { default: say(out, \"x\")\ncase key: h.key = 1 }",
		"own_declassify":        "_ = out.println(sha256(ks))",
		"deferred":              "if key > 1 { defer say(out, \"x\") }",
	}
	var cases []r3Case
	for name, b := range bad {
		src := f(b)
		if name == "own_declassify" {
			src += "func sha256(x str) str { return x }\n"
		}
		cases = append(cases, r3Case{name, src, "E109"})
	}
	good := map[string]string{
		"secret_out_parameter":  "@secret var o = 0\nset(key, mut o)\nset(key, mut h.key)\nset(1, mut o)",
		"helper_without_effect": "@secret var o = 0\nif key > 1 { o = twice(3) } else { o = twice(4) }",
		"branch_on_public":      "if pub > 1 && say(out, \"x\") { say(out, \"y\") }",
		"left_side_runs_always": "b := say(out, \"x\") && key > 1",
		"secret_mutex":          "@secret var mu = make(Mutex[i64], 0)\nmutex_set(mu, key)",
		"secret_shared":         "@secret var r = new(P{n: 1})\nr.n = key",
		"declassified":          "_ = out.println(i64_to_str(declassify(key)))\nassert(declassify(key) > 0, \"no\")",
		"inner_name_only":       "var x = 1\nif pub > 0 { x := key\nh.key = x }\n_ = out.println(i64_to_str(x))",
		"container":             "@secret var xs = make([]i64, 0)\npush(mut xs, key)",
		"secret_payload":        "match E.V(key) { E.V(v) => { h.key = v }\nE.N => { } }",
	}
	for name, b := range good {
		cases = append(cases, r3Case{name, f(b), ""})
	}
	r3Run(t, cases)
}

func TestR3DiagnosticFiles(t *testing.T) {
	files := map[string]string{
		"lib/a.ao":  "package lib\nfunc one() i64 { return 1 }\n",
		"lib/b.ao":  "package lib\n\n\nfunc two() i64 { break\nreturn 2 }\n",
		"lib2/a.ao": "package lib2\ntype T struct { a i64 }\n",
		"lib2/b.ao": "package lib2\n\ntype U struct { a Missing }\n",
		"own.ao":    "package main\ntype I interface { m(x str) i64 requires x > 1 }\nfunc main() i64 { return 1 }\n",
	}
	dir := t.TempDir()
	for name, src := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for target, want := range map[string]string{"lib": "lib/b.ao:4", "lib2": "lib2/b.ao:3", "own.ao": "own.ao:2"} {
		u, d, err := loadUnit(filepath.Join(dir, target), nil)
		if err != nil {
			t.Fatal(err)
		}
		if d == nil {
			d = checkFile(u.File)
		}
		if d == nil || !strings.HasSuffix(fmt.Sprintf("%s:%d", d.File, d.Span.Line), want) {
			t.Errorf("%s: got %v, want an error at %s", target, d, want)
		}
	}
}

func TestR3BuildDiagnostic(t *testing.T) {
	one := newFile("a.ao", "")
	one.Funcs = []*FnDecl{{Name: "main", File: "a.ao"}}
	two := newFile("a.ao", "")
	two.Funcs = []*FnDecl{{Name: "main", File: "a.ao"}, {Name: "lib.f", File: "lib/b.ao"}}
	for _, tc := range []struct {
		f    *File
		err  string
		want string
	}{
		{one, "7:3: codegen: no such thing", "a.ao:7:3: [E210_BUILD_FAILED] no such thing"},
		{one, "0:0: codegen: no such thing", "a.ao:1:1: [E210_BUILD_FAILED] no such thing"},
		{one, "clang failed: exit status 1", "a.ao:1:1: [E210_BUILD_FAILED] clang failed: exit status 1"},
		{two, "7:3: codegen: no such thing", "a.ao:1:1: [E210_BUILD_FAILED] no such thing (line 7, column 3 of one of the program's files)"},
	} {
		if got := buildDiagnostic(tc.f, errors.New(tc.err)).Error(); got != tc.want {
			t.Errorf("got  %s\nwant %s", got, tc.want)
		}
	}
}

func TestR3NopanicIsReported(t *testing.T) {
	f, d := parseFile("r3.ao", "package main\nfunc f(x i64) i64 nopanic { return x }\nfunc g(x i64) i64 nopanic if x > 0 { return x }\nfunc main() i64 { return f(1) }\n")
	if d != nil {
		t.Fatal(d)
	}
	if got := uncheckedNopanic(f); len(got) != 2 || !strings.Contains(got[1], `"g"`) {
		t.Errorf("got %q", got)
	}
}

func TestR3Arguments(t *testing.T) {
	for line, want := range map[string]string{
		"check good.ao bad.ao":                        `only one`,
		"build a.ao b.ao":                             `only one`,
		"emit-smt a.ao b.ao":                          `only one`,
		"run a.ao extra":                              "after `--`",
		"check --vipre a.ao":                          `"--vipre"`,
		"check a.ao --strict-cap":                     `"--strict-cap"`,
		"run a.ao --bogus":                            `"--bogus"`,
		"test --bogus":                                `"--bogus"`,
		"build --target=ascend a.ao":                  `"--target=ascend"`,
		"build a.ao -o":                               `needs a value`,
		"check a.ao --emit-cert":                      `needs a value`,
		"check a.ao -- x":                             `"--"`,
		"test -j many":                                `"many"`,
		"verify-cert a.ao c.json d.json":              `"d.json"`,
		"port-eval a.ao r.py x":                       `"x"`,
		"sim a.ao b.ao":                               "after `--`",
		"sim --sede 4 a.ao":                           `"--sede"`,
		"sandbox a.ao b.ao":                           "after `--`",
		"prove-assist a.ao --aply":                    `"--aply"`,
		"prove-assist a.ao b.ao":                      `only one`,
		"mod verify --ofline a.ao":                    `"--ofline"`,
		"mod verify a.ao b.ao":                        `only one`,
		"mod get m@v1 --url":                          `needs a value`,
		"mod get m@v1 dir x":                          `"x"`,
		"mod tidy --upgrad":                           `"--upgrad"`,
		"mod graph a.ao b.ao":                         `only one`,
		"cert keygen -p x":                            `"-p"`,
		"cert export-gnosight a.json b.json":          `"b.json"`,
		"clean a b":                                   `"b"`,
		"clean --all":                                 `"--all"`,
		"version --jsn":                               `"--jsn"`,
		"init a b":                                    `"b"`,
		"viper-daemon stop now":                       `"now"`,
		"viper-doctor --viper-jr x":                   `"--viper-jr"`,
		"gnoprove-doctor x":                           `"x"`,
		"lsp x":                                       `"x"`,
		"viper-warm-stop x":                           `"x"`,
		"check a.ao --strict-caps --json":             "",
		"check --viper --viper-fn f,g -- ":            "",
		"run a.ao -- --bogus x y":                     "",
		"run --dev a.ao --json":                       "",
		"build --c-src x.c --c-src y.c a.ao -o out":   "",
		"build --target=metal a.ao":                   "",
		"test a b c -j 4 -v":                          "",
		"test":                                        "",
		"verify-cert --pubkey k a.ao c.json":          "",
		"port-eval --py-arg --fast a.ao r.py":         "",
		"sim --seeds 1..9 a.ao -- --inject-bug=x":     "",
		"sandbox --allow-caps=io,dir-ro --json -":     "",
		"mod get m@v1 --url u dir":                    "",
		"mod get m v1 dir":                            "",
		"mod init example.com/x dir":                  "",
		"mod verify --viper --backend both a.ao":      "",
		"cert keygen -o k":                            "",
		"cert export-gnosight --scope package a.json": "",
		"lsp --stdio":                                 "",
		"viper-daemon start":                          "",
		"fmt --check a b c":                           "",
	} {
		args := strings.Fields(line)
		err := checkArgs(args[0], args[1:])
		if want == "" && err != nil {
			t.Errorf("%s: refused: %v", line, err)
		} else if want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: want an error with %s, got %v", line, want, err)
		}
	}
	// An option main knows must also be in the table, or it can never be used.
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`"(--?[a-z][a-z0-9-]*)"`).FindAllStringSubmatch(string(src), -1) {
		known := false
		for _, s := range commandArgs {
			known = known || slices.Contains(strings.Fields(s.flags+" "+s.values), m[1])
		}
		if !known && m[1] != "--help" && m[1] != "--version" && m[1] != "-h" && m[1] != "-V" {
			t.Errorf("main.go reads %s but commandArgs does not list it", m[1])
		}
	}
}

func TestR3Narrowing(t *testing.T) {
	pre := "type N struct { b u8; w u64 }\nenum E { P(u8), Q }\nfunc take(x u8) i64 { return i64(x) }\nfunc gen(n i64, u u64, b u8, i32v i32, d f64, s f32) i64 {\n"
	f := func(b string) string { return pre + b + "\nreturn 0\n}\n" }
	r3Run(t, []r3Case{
		{"argument", f("take(n)"), "E200"},
		{"argument_constant", f("take(300)"), "E200"},
		{"negative_constant", f("var x u8 = -1"), "E200"},
		{"constant_sum", f("var x u8 = 200 + 100"), "E200"},
		{"assignment", f("var x u8 = 1\nx = n"), "E200"},
		{"compound", f("var x u8 = 1\nx += n"), "E200"},
		{"return", "func g(n i64) u8 { return n }", "E200"},
		{"returns", "func g(n i64) (i64, u8) { return 1, n }", "E200"},
		{"returns_passed_on", "func h() (i64, i64) { return 1, 2 }\nfunc g() (i64, u8) { return h() }", "E200"},
		{"assign_returns", "func h() (i64, i64) { return 1, 2 }\n" + f("var x u8 = 1\nvar y = 1\ny, x = h()"), "E200"},
		{"field", f("x := N{b: n, w: 1}"), "E200"},
		{"field_assign", f("var x = N{b: 1, w: 1}\nx.b = n"), "E200"},
		{"element", f("var xs = make([]u8, 1)\nxs[0] = n"), "E200"},
		{"push", f("var xs = make([]u8, 1)\npush(mut xs, n)"), "E200"},
		{"map_value", f("var m = make(Map[str, u8])\nmap_set(mut m, \"a\", n)"), "E200"},
		{"channel", f("c := make(Chan[u8], 1)\nchan_send(c, n)"), "E200"},
		{"payload", f("x := E.P(n)"), "E200"},
		{"closure", f("g := func(x u8) i64 { return 1 }\ng(n)"), "E200"},
		{"signed_to_unsigned", f("var x u64 = n"), "E200"},
		{"unsigned_to_signed", f("var x i64 = u"), "E200"},
		{"small_signed_to_unsigned", f("var x u32 = i32v"), "E200"},
		{"float_to_int", f("var x i64 = d"), "E200"},
		{"float_literal_to_int", f("var x i64 = 2.5"), "E200"},
		{"double_to_single", f("var x f32 = d"), "E200"},
		{"int_to_single", f("var x f32 = n"), "E200"},
		{"int_to_double", f("var x f64 = n"), "E200"},
		{"number_to_bool", f("var x bool = 5"), "E200"},
		{"int_to_bool", f("var x bool = n"), "E200"},
		{"mixed_sum", f("x := u + n"), "E200"},
		{"mixed_small_sum", f("x := u + b"), "E200"},
		{"mixed_bits", f("x := n | u"), "E200"},
		{"mixed_float", f("x := n * s"), "E200"},
		{"mask_too_wide", f("var x u8 = n & 511"), "E200"},
		{"shift_unknown_sign", f("var x u8 = n >> 60"), "E200"},

		{"fitting_constants", f("take(255)\nvar a i8 = -128\nvar c u64 = 18446744073709551615\nvar e u8 = 200 + 55\nvar g f64 = 3\nvar h f32 = 0.1"), ""},
		{"named_constant", "const K = 7\nconst M = 1 << 7\n" + f("take(K)\ntake(K | M)"), ""},
		{"widening", f("var a i64 = b\nvar c i32 = b\nvar e u64 = b\nvar g i64 = i32v\nvar h f64 = i32v\nvar k f64 = s\nvar m f32 = b"), ""},
		{"cast", f("take(u8(n))\nvar x i64 = i64(u)\nvar y f64 = f64(n)\nvar z = n + i64(u)"), ""},
		{"mask", f("take(n & 255)\ntake((n >> 8) & 0xff)\ntake(u & 127)\nvar x u64 = n & 1"), ""},
		{"known_range", f("ab := \"abc\"\ntake(b / 2)\ntake(b % 10)\ntake(ab[1])\nvar x u64 = len(\"abc\")\ntake((b >> 4) | 1)\nvar y i8 = b >> 1"), ""},
		{"truth_from_builtin", "func has(m Map[str, i64]) bool { return map_has(m, \"a\") }\nfunc one(x bool) i64 { if x { return 1 } return 0 }", ""},
		{"wrapping", f("var x u64 = wrap_add(u, 1)\nvar y = wrap_mul(n, n)\nx = wrap_mul(x ^ (x >> 30), u64(7))"), ""},
		{"mixed_exact", f("x := u + 1\ny := (u & 255) + n\nz := b + n\nw := u == n\nv := u << n\nq := u | b"), ""},
	})
}
