package main

import (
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
		{"backtick", r3Body("print_str(`a`)"), "E001"},
		{"unterminated_string", r3Body("print_str(\"abc)\n"), "E001"},
		{"unterminated_string_eof", "package main\nfunc main() i64 { return 0 }\n// ok\n\"abc", "E001"},
		{"string_trailing_backslash", r3Body("print_str(\"abc\\\n\")"), "E001"},
		{"bad_string_escape", r3Body("print_i64(len(\"a\\0b\"))"), "E001"},
		{"octal_look", r3Body("x := 010\nprint_i64(x)"), "E001"},
		{"octal_bad_digit", r3Body("x := 089\nprint_i64(x)"), "E001"},
		{"binary", r3Body("x := 0b101\nprint_i64(x)"), "E001"},
		{"underscore", r3Body("x := 1_000\nprint_i64(x)"), "E001"},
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
