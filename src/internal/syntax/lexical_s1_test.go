package syntax_test

import (
	"reflect"
	"strings"
	"testing"

	"aionc/internal/syntax"
)

func TestBlockCommentsLexParseFmt(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string // expected normalized token texts (excluding EOF) if non-empty
	}{
		{
			name: "inline_between_tokens",
			src:  "package main\nfunc f(a /* left */ i64, /* right */ b i64) i64 {\n    return a /* mid */ + b\n}\n",
		},
		{
			name: "inline_call_and_parens",
			src:  "package main\nfunc g(x i64) i64 { return x }\nfunc f(a i64) i64 {\n    return g(/* arg */ a /* end */)\n}\n",
		},
		{
			name: "multiline_comment_and_line_tracking",
			src:  "package main\n/* line 2\n   line 3\n*/\nfunc f(a i64) i64 {\n    /* multi\n       body */\n    return a + 1\n}\n",
		},
		{
			name: "comment_markers_inside_strings_and_line_comments",
			src:  "package main\nfunc f() str {\n    // /* not a block comment\n    s := \"/* not a comment */\"\n    r := `/* also not */`\n    return s + r\n}\n",
		},
		{
			name: "empty_block_comment_and_trailing_line_comment",
			src:  "package main\nfunc f(a i64) i64 {\n    x := a /**/ + 1 /* a */ // b\n    return x\n}\n",
		},
		{
			name: "multiline_block_comment_acts_as_newline_after_return",
			src:  "package main\nfunc f() {\n    return /*\n*/\n}\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f1, diag := syntax.ParseFile("test.ao", tc.src)
			if diag != nil {
				t.Fatalf("ParseFile failed: %s: %s", diag.ErrorCode, diag.Message)
			}
			formatted1, fdiag := syntax.FormatSource("test.ao", tc.src)
			if fdiag != nil {
				t.Fatalf("FormatSource(1) failed: %s: %s", fdiag.ErrorCode, fdiag.Message)
			}
			formatted2, fdiag := syntax.FormatSource("test.ao", formatted1)
			if fdiag != nil {
				t.Fatalf("FormatSource(2) failed: %s: %s", fdiag.ErrorCode, fdiag.Message)
			}
			if formatted1 != formatted2 {
				t.Fatalf("FormatSource not idempotent:\n--- pass 1 ---\n%s--- pass 2 ---\n%s", formatted1, formatted2)
			}
			f2, diag2 := syntax.ParseFile("test.ao", formatted1)
			if diag2 != nil {
				t.Fatalf("ParseFile(formatted) failed: %s: %s\n%s", diag2.ErrorCode, diag2.Message, formatted1)
			}
			if len(f1.Funcs) != len(f2.Funcs) {
				t.Fatalf("function count changed after format: %d vs %d", len(f1.Funcs), len(f2.Funcs))
			}
			for i := range f1.Funcs {
				if f1.Funcs[i].Name != f2.Funcs[i].Name || len(f1.Funcs[i].Body) != len(f2.Funcs[i].Body) {
					t.Fatalf("fn %d AST mismatch after format: %s (%d stmts) vs %s (%d stmts)",
						i, f1.Funcs[i].Name, len(f1.Funcs[i].Body), f2.Funcs[i].Name, len(f2.Funcs[i].Body))
				}
			}
		})
	}

	// Verify line numbers after multi-line block comment and Go newline-vs-space semantics.
	toks := syntax.Lex("a /*\n*/ b")
	if len(toks) < 3 || toks[0].Span.Line != 1 || toks[1].Span.Line != 2 {
		t.Fatalf("expected multi-line block comment to advance line: got %+v", toks)
	}
	// Multi-line block comment between return and value ends return (just like a newline).
	f, diag := syntax.ParseFile("t.ao", "package main\nfunc f() {\n    return /*\n*/\n}\n")
	if diag != nil {
		t.Fatalf("unexpected parse error: %v", diag)
	}
	if len(f.Funcs) != 1 || len(f.Funcs[0].Body) != 1 {
		t.Fatalf("expected 1 return stmt, got %+v", f.Funcs)
	}
	// Unterminated block comments must fail with E001_PARSE_ERROR.
	for _, bad := range []string{"/* unclosed", "/*/", "package main\n/* no end\nfunc f() {}\n"} {
		_, d := syntax.ParseFile("bad.ao", bad)
		if d == nil || d.ErrorCode != "E001_PARSE_ERROR" {
			t.Fatalf("expected E001_PARSE_ERROR for %q, got %+v", bad, d)
		}
	}

	// Exact formatted output tests: block comments must not hide neighbors or break indent rules.
	exactCases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "unary_minus_after_block_comment",
			in:   "package main\nfunc g(x i64) i64 { return x }\nfunc f() i64 {\n    return g(/* n */ -1)\n}\n",
			want: "package main\nfunc g(x i64) i64 { return x }\nfunc f() i64 {\n    return g(/* n */ -1)\n}\n",
		},
		{
			name: "leading_block_comment_before_if_and_method",
			in:   "package main\ntype T struct { x i64 }\n/* c */ func (r T) m(a i64) i64 {\n    /* c */ if a > 0 {\n        return a\n    /* c */ }\n    return 0\n}\n",
			want: "package main\ntype T struct { x i64 }\n/* c */ func (r T) m(a i64) i64 {\n    /* c */ if a > 0 {\n        return a\n    /* c */ }\n    return 0\n}\n",
		},
		{
			name: "leading_block_comment_before_case_and_requires",
			in:   "package main\nfunc f(x i64) i64\n/* c */ requires x >= 0\n{\n    switch x {\n    /* c */ case 1:\n        return 1\n    /* c */ default:\n        return 0\n    }\n}\n",
			want: "package main\nfunc f(x i64) i64\n    /* c */ requires x >= 0\n{\n    switch x {\n    /* c */ case 1:\n        return 1\n    /* c */ default:\n        return 0\n    }\n}\n",
		},
		{
			name: "leading_block_comment_multi_return_and_slice_elem_braces",
			in:   "package main\ntype P struct { X i64 }\n/* c */ func divmod(a i64, b i64) (i64, i64) {\n    xs := []P{/* c */ {X: 1}}\n    return xs[0].X + a, b\n}\n",
			want: "package main\ntype P struct { X i64 }\n/* c */ func divmod(a i64, b i64) (i64, i64) {\n    xs := []P{ /* c */ {X: 1}}\n    return xs[0].X + a, b\n}\n",
		},
	}
	for _, tc := range exactCases {
		t.Run(tc.name, func(t *testing.T) {
			got, d := syntax.FormatSource("exact.ao", tc.in)
			if d != nil {
				t.Fatalf("FormatSource failed: %s: %s", d.ErrorCode, d.Message)
			}
			if got != tc.want {
				t.Fatalf("FormatSource mismatch:\ngot:\n%s\nwant:\n%s", got, tc.want)
			}
			got2, d2 := syntax.FormatSource("exact.ao", got)
			if d2 != nil || got2 != got {
				t.Fatalf("FormatSource pass 2 mismatch (d=%v):\n%s", d2, got2)
			}
		})
	}
}

func TestNumericLiteralsBasesAndSeparators(t *testing.T) {
	src := `package main
func f() i64 {
    a := 1_000_000
    b := 0x_FF_00
    c := 0b_1010_0101
    d := 0B1111_0000
    e := 0o_755
    g := 0O10
    var x f64 = 3.14_15
    var y f64 = 1_0.2_5e+1_0
    var z f64 = 1_00e-2
    return a + b + c + d + e + g + i64(x) + i64(y) + i64(z)
}
`
	f, diag := syntax.ParseFile("num.ao", src)
	if diag != nil {
		t.Fatalf("ParseFile failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	// Verify FloatLitExpr.Text has '_' stripped so C11/Gno/Viper see valid float text.
	var floatTexts []string
	for _, st := range f.Funcs[0].Body {
		if vd, ok := st.(*syntax.VarDeclStmt); ok {
			if fl, ok2 := vd.Init.(*syntax.FloatLitExpr); ok2 {
				floatTexts = append(floatTexts, fl.Text)
			}
		}
	}
	wantFloats := []string{"3.1415", "10.25e+10", "100e-2"}
	if !reflect.DeepEqual(floatTexts, wantFloats) {
		t.Fatalf("normalized float texts = %v, want %v", floatTexts, wantFloats)
	}

	// Formatter must preserve raw '_' and base prefixes losslessly and idempotently.
	fmt1, fdiag := syntax.FormatSource("num.ao", src)
	if fdiag != nil {
		t.Fatalf("FormatSource failed: %s: %s", fdiag.ErrorCode, fdiag.Message)
	}
	for _, raw := range []string{"1_000_000", "0x_FF_00", "0b_1010_0101", "0o_755", "3.14_15", "1_0.2_5e+1_0"} {
		if !strings.Contains(fmt1, raw) {
			t.Errorf("FormatSource dropped raw literal %q:\n%s", raw, fmt1)
		}
	}
	fmt2, fdiag := syntax.FormatSource("num.ao", fmt1)
	if fdiag != nil || fmt1 != fmt2 {
		t.Fatalf("FormatSource not idempotent (diag=%v)", fdiag)
	}

	// Malformed numeric literals & invalid '_' placements MUST fail with E001_PARSE_ERROR.
	badLits := []string{
		"1__0", "1_", "1_.5", "1._5", "1_e2", "1e_2", "1e+_2", "1e2_",
		"0_7", "0755", "0x_", "0x__1", "0x1_", "0b", "0b_", "0b12", "0b1_",
		"0o", "0o_", "0o8", "0o7_",
	}
	for _, lit := range badLits {
		_, d := syntax.ParseFile("bad.ao", "package main\nfunc f() i64 { return "+lit+" }\n")
		if d == nil || d.ErrorCode != "E001_PARSE_ERROR" {
			t.Errorf("literal %q: expected E001_PARSE_ERROR, got %+v", lit, d)
		}
	}
}

func TestCharLiteralEscapesAndValidation(t *testing.T) {
	good := []struct {
		lit  string
		want int64
	}{
		{"'A'", 65},
		{`'\''`, '\''},
		{`'"'`, '"'},
		{`'\0'`, 0},
		{`'\000'`, 0},
		{`'\377'`, 255},
		{`'\xFF'`, 255},
		{`'\u20AC'`, 0x20AC},
		{`'\U0001F600'`, 0x1F600},
		{"'😀'", 0x1F600},
	}
	for _, tc := range good {
		f, diag := syntax.ParseFile("ch.ao", "package main\nfunc f() i64 { return "+tc.lit+" }\n")
		if diag != nil {
			t.Fatalf("%s: unexpected error: %s: %s", tc.lit, diag.ErrorCode, diag.Message)
		}
		ret := f.Funcs[0].Body[0].(*syntax.ReturnStmt)
		il, ok := ret.Value.(*syntax.IntLitExpr)
		if !ok || il.Val != tc.want {
			t.Errorf("%s: got %+v, want %d", tc.lit, ret.Value, tc.want)
		}
	}

	bad := []string{
		`''`,
		`'ab'`,
		`'\"'`,         // Go-aligned: \" is invalid in rune literal (use '"')
		`'\uD800'`,     // UTF-16 surrogate rejected
		`'\uDFFF'`,     // UTF-16 surrogate rejected
		`'\U00110000'`, // above Unicode MaxRune rejected
		`'\U0000D800'`, // surrogate via \U rejected
		"'\x80'",       // raw invalid UTF-8 byte rejected
		"'\xff'",       // raw invalid UTF-8 byte rejected
		"'\n'",         // raw newline rejected
	}
	for _, lit := range bad {
		_, d := syntax.ParseFile("bad.ao", "package main\nfunc f() i64 { return "+lit+" }\n")
		if d == nil || d.ErrorCode != "E001_PARSE_ERROR" {
			t.Errorf("char literal %q: expected E001_PARSE_ERROR, got %+v", lit, d)
		}
	}
}
