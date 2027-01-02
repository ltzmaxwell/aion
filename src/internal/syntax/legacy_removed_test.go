package syntax_test

import (
	"strings"
	"testing"

	"aionc/internal/syntax"
)

func TestRemovedLegacyAliasesRejectedWithMigrationErrors(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantSub string
	}{
		{"fn_decl", "package main\nfn main() i64 { return 0 }\n", "`fn` was removed"},
		{"extern_fn", "package main\nextern \"C\" fn puts(x i64) i64\n", "`fn` was removed"},
		{"extern_void_followed_by_fn", "package main\nextern \"C\" func a(x i64)\nfn main() i64 { return 0 }\n", "`fn` was removed"},
		{"arrow_fn", "package main\nfunc main() -> i64 { return 0 }\n", "`->` return arrow was removed"},
		{"arrow_iface", "package main\ntype R interface { Get() -> i64 }\n", "`->` return arrow was removed"},
		{"arrow_functype", "package main\nfunc apply(f func(i64) -> i64) i64 { return f(1) }\n", "`->` return arrow was removed"},
		{"arrow_closure", "package main\nfunc main() i64 {\n    g := func(x i64) -> i64 { return x }\n    return g(1)\n}\n", "`->` return arrow was removed"},
		{"let_stmt", "package main\nfunc main() i64 {\n    let x = 1\n    return x\n}\n", "`let` was removed"},
		{"let_typed_stmt", "package main\nfunc main() i64 {\n    let x i64 = 1\n    return x\n}\n", "`let` was removed"},
		{"secret_let", "package main\nfunc main() i64 {\n    @secret let k i64 = 1\n    return 0\n}\n", "`let` was removed"},
		{"ghost_let", "package main\nfunc main() i64 {\n    ghost let g i64 = 1\n    return 0\n}\n", "`let` was removed"},
		{"while_loop", "package main\nfunc main() i64 {\n    var i = 0\n    while i < 3 { i++ }\n    return i\n}\n", "`while` was removed"},
		{"while_paren_loop", "package main\nfunc main() i64 {\n    var i = 0\n    while (i < 3) { i++ }\n    return i\n}\n", "`while` was removed"},
		{"borrow_fn_param", "package main\nfunc f(borrow x i64) i64 { return x }\n", "`borrow` pass mode was removed"},
		{"borrow_iface_param", "package main\ntype R interface { Read(borrow x i64) i64 }\n", "`borrow` pass mode was removed"},
		{"borrow_closure_param", "package main\nfunc main() i64 {\n    g := func(borrow x i64) i64 { return x }\n    return g(1)\n}\n", "`borrow` pass mode was removed"},
		{"borrow_call_arg", "package main\nfunc f(x i64) i64 { return x }\nfunc main() i64 {\n    x := 1\n    return f(borrow x)\n}\n", "`borrow` pass mode was removed"},
		{"borrow_call_slice_lit", "package main\nfunc f(xs []i64) i64 { return len(xs) }\nfunc main() i64 {\n    return f(borrow []i64{1, 2})\n}\n", "`borrow` pass mode was removed"},
		{"sink_fn_param", "package main\nfunc eat(sink x i64) i64 { return x }\n", "`sink` pass mode was removed"},
		{"sink_iface_param", "package main\ntype R interface { Take(sink i64) i64 }\n", "`sink` pass mode was removed"},
		{"sink_closure_param", "package main\nfunc main() i64 {\n    g := func(sink x i64) i64 { return x }\n    return g(1)\n}\n", "`sink` pass mode was removed"},
		{"sink_call_arg", "package main\nfunc eat(move x i64) i64 { return x }\nfunc main() i64 {\n    x := 1\n    return eat(sink x)\n}\n", "`sink` pass mode was removed"},
		{"sink_call_slice_lit", "package main\nfunc eat(move xs []i64) i64 { return len(xs) }\nfunc main() i64 {\n    return eat(sink []i64{1, 2})\n}\n", "`sink` pass mode was removed"},
		{"at_pure_fn", "package main\n@pure func add(a i64, b i64) i64 { return a + b }\n", "`@pure` was removed"},
		{"at_pure_iface", "package main\ntype R interface { @pure Get() i64 }\n", "`@pure` was removed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, d := syntax.ParseFile(tc.name+".ao", tc.src)
			if d == nil || d.ErrorCode != "E001_PARSE_ERROR" {
				t.Fatalf("%s: expected E001_PARSE_ERROR, got %+v", tc.name, d)
			}
			if !strings.Contains(d.Message, tc.wantSub) {
				t.Errorf("%s: message %q does not contain %q", tc.name, d.Message, tc.wantSub)
			}
		})
	}
}

func TestLegacyNamesRemainValidIdentifiers(t *testing.T) {
	src := `package main
type Box struct { f i64 }
func id(x i64) i64 { return x }
func idb(b bool) bool { return b }
func main() i64 {
    fn := func(x i64) i64 { return x + 1 }
    var borrow i64 = 10
    var sink i64 = 20
    var let i64 = 30
    var while i64 = 40
    let = let + 1
    while = while + 1
    while++
    while += 2
    y := 0
    while, y = 1, 2
    x := 3
    _ = id(borrow) + id(borrow - 1) + id(borrow -x) + id(borrow + 1)
    _ = id(sink) + id(sink - 1) + id(sink -x) + id(sink + 1)
    _ = idb(borrow == 0)
    _ = idb(sink == 0)
    return fn(borrow) + id(let) + id(while) + y
}
func callAndIndexForms() i64 {
    borrow := func(x i64) i64 { return x }
    sink := func(x i64) i64 { return x }
    while := func(x i64) i64 { return x }
    while(1)
    return id(borrow(2)) + id(sink(3))
}
func indexAndFieldForms() i64 {
    borrow := []i64{10, 20}
    sink := []i64{30, 40}
    var while []i64 = []i64{1, 2}
    while[0] = 5
    return id(borrow[0]) + id(sink[0]) + while[0]
}
func structFieldForms() i64 {
    borrow := Box{f: 1}
    sink := Box{f: 2}
    var while Box = Box{f: 3}
    while.f = 4
    return id(borrow.f) + id(sink.f) + while.f
}
func secretAndGhostLetIdent() i64 {
    @secret let := 1
    ghost let := 2
    _ = let
    return 0
}
`
	if _, d := syntax.ParseFile("idents.ao", src); d != nil {
		t.Fatalf("expected fn/borrow/sink/let/while as ordinary variable identifiers to parse cleanly, got %s: %s", d.ErrorCode, d.Message)
	}
}
