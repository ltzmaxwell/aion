package syntax_test

import (
	"testing"

	"aionc/internal/syntax"
)

func TestS3GrammarParserParity(t *testing.T) {
	// Statements in blocks/switch cases do NOT accept trailing semicolons.
	for _, bad := range []struct {
		name string
		src  string
	}{
		{"semi_in_block", "package main\nfunc f() i64 { return 0; }\n"},
		{"semi_in_switch", "package main\nfunc f(x i64) i64 { switch x { case 1: return 1; default: return 0 } }\n"},
		{"bodyless_non_extern_func", "package main\nfunc g() i64\n"},
		{"extern_func_with_body", "package main\nextern \"C\" func puts(s i64) i64 { return 0 }\n"},
		{"closure_grouped_params", "package main\nfunc main() i64 {\n    f := func(a, b i64) i64 { return a + b }\n    return f(1, 2)\n}\n"},
		{"closure_secret_param", "package main\nfunc main() i64 {\n    f := func(@secret a i64) i64 { return a }\n    return f(1)\n}\n"},
		{"closure_ghost_param", "package main\nfunc main() i64 {\n    f := func(ghost a i64) i64 { return a }\n    return f(1)\n}\n"},
		{"iface_named_array_no_colon", "package main\ntype Bad interface {\n    Fixed(a [4]i64) i64\n}\n"},
	} {
		t.Run("refuse_"+bad.name, func(t *testing.T) {
			_, d := syntax.ParseFile(bad.name+".ao", bad.src)
			if d == nil || d.ErrorCode != "E001_PARSE_ERROR" {
				t.Errorf("%s: expected E001_PARSE_ERROR, got %+v", bad.name, d)
			}
		})
	}

	// Control: a valid multi-parameter closure without semicolons must parse cleanly.
	ctrlSrc := "package main\nfunc main() i64 {\n    f := func(a i64, b i64) i64 { return a + b }\n    return f(1, 2)\n}\n"
	if _, d := syntax.ParseFile("closure_control.ao", ctrlSrc); d != nil {
		t.Fatalf("closure control failed to parse: %s: %s", d.ErrorCode, d.Message)
	}

	// Unnamed package-qualified, func, scoped func, and colon-separated named fixed-array interface params must parse cleanly.
	good := `package main
import "std/io"
type Consumer interface {
    ReadFrom(io.Reader) i64
    Each(func(i64) i64) i64
    EachScoped(scoped func(i64) i64) i64
    Fixed(a: [4]i64) i64
}
`
	f, d := syntax.ParseFile("iface_unnamed.ao", good)
	if d != nil {
		t.Fatalf("expected unnamed qualified/func/scoped and named fixed-array interface params to parse, got %s: %s", d.ErrorCode, d.Message)
	}
	if len(f.Interfaces) != 1 || len(f.Interfaces[0].Methods) != 4 {
		t.Fatalf("unexpected interface AST: %+v", f.Interfaces)
	}
	if got := f.Interfaces[0].Methods[0].Params[0].Type.Name; got != "io.Reader" {
		t.Fatalf("method 0 param type = %q, want io.Reader", got)
	}
	m1p := f.Interfaces[0].Methods[1].Params[0].Type
	if m1p.Name != "Func" || m1p.Scoped {
		t.Fatalf("method 1 param type = %+v, want non-scoped Func", m1p)
	}
	m2p := f.Interfaces[0].Methods[2].Params[0].Type
	if m2p.Name != "Func" || !m2p.Scoped {
		t.Fatalf("method 2 param type = %+v, want scoped Func", m2p)
	}
	m3 := f.Interfaces[0].Methods[3].Params[0]
	if m3.Name != "a" || m3.Type.Name != "Array" || m3.Type.ArrayLen != 4 {
		t.Fatalf("method 3 param = %+v, want named a: [4]i64", m3)
	}
}
