package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// renameIn renames what is at the first needle of file and returns every
// edited text, or the reason for the refusal.
func renameIn(t *testing.T, root string, open map[string]string, file, needle, newName string) (map[string]string, string) {
	t.Helper()
	srv := &LSPServer{ws: newLSPWorkspace(root)}
	srv.ws.IndexWorkspace()
	for name, text := range open {
		srv.ws.OpenOrUpdateDoc(filepath.Join(root, name), text, 1, true)
	}
	path := filepath.Join(root, file)
	doc := srv.ws.docs[path]
	if doc == nil {
		t.Fatalf("%s is not indexed", file)
	}
	edit, why := srv.rename(doc.URI, findPosInText(t, doc.Text, needle), newName)
	if why != "" {
		return nil, why
	}
	out := map[string]string{}
	for uri, es := range edit.Changes {
		d := srv.ws.docs[uriToPath(uri)]
		rel, _ := filepath.Rel(root, d.Path)
		out[rel] = applyTextEdits(t, d, es)
	}
	return out, ""
}

func applyTextEdits(t *testing.T, d *LSPDoc, es []LSPTextEdit) string {
	t.Helper()
	es = append([]LSPTextEdit{}, es...)
	sort.Slice(es, func(i, j int) bool {
		a, b := es[i].Range.Start, es[j].Range.Start
		return a.Line > b.Line || (a.Line == b.Line && a.Character > b.Character)
	})
	lines := append([]string{}, d.Lines...)
	last := LSPPosition{Line: 1 << 30}
	for _, e := range es {
		end := e.Range.End
		if end.Line > last.Line || (end.Line == last.Line && end.Character > last.Character) {
			t.Fatalf("overlapping edits in %s at line %d", d.Path, end.Line+1)
		}
		last = e.Range.Start
		l := lines[last.Line]
		a, b := utf16ToByteCol1(l, last.Character)-1, utf16ToByteCol1(l, end.Character)-1
		lines[last.Line] = l[:a] + e.NewText + l[b:]
	}
	return strings.Join(lines, "\n")
}

// Places a name can appear: each must follow the declaration. `@` marks every
// spelling of the renamed name.
func TestRenameReachesEveryPlace(t *testing.T) {
	cases := []struct{ name, src string }{
		{"parameter in contracts, quantifier and body", `package main
func first(@ []i64) i64
    requires len(@) > 0
    requires forall k, v in @: v >= 0
    ensures result >= 0 || len(@) > 0
{
    return @[0]
}
func main() i64 {
    var xs []i64 = make([]i64, 1)
    return first(xs)
}
`},
		{"field in a struct invariant and through a reference", `package main
type V struct {
    @ i64
} invariant (v) v.@ >= 0
func take(mut v V) i64 {
    v.@ += 1
    return v.@
}
func main() i64 {
    var v V = V{@: 3}
    r := new(V{@: 2})
    print_i64(take(mut v) + r.@)
    return 0
}
`},
		{"loop measure and compound assignment", `package main
func main() i64 {
    var @ i64 = 5
    for @ > 0
        decreases @
    {
        @ -= 1
        @++
        @ = @ - 1
    }
    return @
}
`},
		{"ghost block", `package main
func main() i64 {
    @ := 4
    ghost {
        proof_assert(@ == 4)
    }
    return @ - 4
}
`},
		{"captured by a closure", `package main
func main() i64 {
    @ := 4
    add := func(n i64) i64 { return n + @ }
    return add(0) - @
}
`},
		{"interface method and its implementations", `package main
type Shape interface { @() i64 }
type Sq struct { side i64 }
type Re struct { w i64 }
func (s Sq) @() i64 { return s.side * s.side }
func (r Re) @() i64 { return r.w }
func show(s Shape) i64 { return s.@() }
func main() i64 {
    print_i64(show(Sq{side: 2}) + show(Re{w: 1}))
    return 0
}
`},
		{"generic type and its arguments", `package main
type @[T] struct { val T }
func unbox[T](b @[T]) T { return b.val }
func main() i64 {
    print_i64(unbox[i64](@[i64]{val: 3}))
    return 0
}
`},
		{"local whose name an inner function name shares", `package main
func helper() i64 { return 1 }
func main() i64 {
    @ := helper()
    if @ == 1 {
        helper := 2
        print_i64(helper + @)
    }
    return 0
}
`},
		{"after wide characters", `package main
func main() i64 {
    @ := 7
    print_i64(len("é漢😀") + @)
    return 0
}
`},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			old := strings.ReplaceAll(tc.src, "@", "thing")
			want := strings.ReplaceAll(tc.src, "@", "renamed")
			dir := writeTree(t, map[string]string{"a.ao": old})
			srv := &LSPServer{ws: newLSPWorkspace(dir)}
			srv.ws.IndexWorkspace()
			doc := srv.ws.docs[filepath.Join(dir, "a.ao")]
			if doc.ParseDiag != nil {
				t.Fatal(doc.ParseDiag)
			}
			// Every spelling must be usable as the starting point.
			for _, tok := range doc.Toks.list {
				if tok.Text != "thing" {
					continue
				}
				edit, why := srv.rename(doc.URI, spanToLSPRange(doc.Lines, tok.Span).Start, "renamed")
				if why != "" {
					t.Fatalf("from line %d: refused: %s", tok.Span.Line, why)
				}
				if got := applyTextEdits(t, doc, edit.Changes[doc.URI]); got != want {
					t.Fatalf("from line %d:\n%s\nwant:\n%s", tok.Span.Line, got, want)
				}
			}
		})
	}
}

func TestRenameRefusesWhatWouldChangeTheProgram(t *testing.T) {
	const nested = `package main
func helper() i64 { return 1 }
type P struct {
    x i64
    y i64
}
func main() i64 {
    total := 1
    if total == 1 {
        y := 20
        print_i64(total + y + helper())
    }
    p := P{x: 1, y: 2}
    return p.x - total
}
`
	cases := []struct{ name, src, at, to, why string }{
		{"outer name captured by an inner one", nested, "total :=", "y", "something else"},
		{"inner name captures an outer one", nested, "y := 20", "total", "something else"},
		{"local hides a called function", nested, "total :=", "helper", "something else"},
		{"function hidden by a local", nested, "helper()", "total", "something else"},
		{"keyword", nested, "total :=", "if", "reserved"},
		{"proof keyword", nested, "total :=", "forall", "reserved"},
		{"builtin", nested, "helper()", "len", "reserved"},
		{"primitive type", nested, "P struct", "i64", "reserved"},
		{"internal name", nested, "total :=", "x__s2", "reserved"},
		{"C keyword", nested, "total :=", "register", "C code"},
		{"C macro", nested, "total :=", "NULL", "C code"},
		{"starts with a digit", nested, "total :=", "2x", "not a valid name"},
		{"two words", nested, "total :=", "a b", "not a valid name"},
		{"empty", nested, "total :=", "", "not a valid name"},
		{"not ASCII", nested, "total :=", "größe", "not a valid name"},
		{"trailing comment", nested, "total :=", "a//", "not a valid name"},
		{"existing field", nested, "x i64", "y", "already exists"},
		{"existing function", nested, "P struct", "helper", "already exists"},
		{"main", nested, "main()", "start", "fixed name"},
		{"builtin as the target", nested, "print_i64", "show", "not declared"},
		{"type parameter would capture a type", `package main
type Box struct { v i64 }
func pick[T](a T, b Box) T { return a }
func main() i64 { return pick[i64](0, Box{v: 1}) }
`, "Box struct", "T", ""},
		{"result has a fixed name", `package main
func one() i64
    ensures result == 1
{
    return 1
}
func main() i64 { return one() - 1 }
`, "result", "res", "fixed name"},
		{"match binding hides a name", `package main
type E enum { A(i64), B }
func main() i64 {
    k := 5
    e := E.A(3)
    match e {
        E.A(n) => { print_i64(n + k) }
        E.B => { print_i64(k) }
    }
    return 0
}
`, "k := 5", "n", "something else"},
		{"syntax error in the file", "package main\nfunc main() i64 {\n    x := 1\n    foo(\n    return x\n}\n", "x := 1", "w", "syntax error"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if _, d := parseFile("a.ao", tc.src); (d != nil) != strings.Contains(tc.why, "syntax") {
				t.Fatalf("parse: %v", d)
			}
			dir := writeTree(t, map[string]string{"a.ao": tc.src})
			got, why := renameIn(t, dir, nil, "a.ao", tc.at, tc.to)
			if why == "" {
				t.Fatalf("accepted:\n%s", got["a.ao"])
			}
			if !strings.Contains(why, tc.why) {
				t.Fatalf("refused with %q, want %q", why, tc.why)
			}
		})
	}
}

var shopTree = map[string]string{
	"util/util.ao":      "package util\nfunc Double(x i64) i64 { return x * 2 }\nfunc quad(x i64) i64 { return Double(Double(x)) }\n",
	"util/more.ao":      "package util\nfunc six(x i64) i64 { return Double(x) * 3 }\n",
	"util/util_test.ao": "package util\nfunc test_double() {\n    assert(Double(2) == 4)\n}\n",
	"util/more_test.ao": "package util\nfunc test_six() {\n    assert(six(2) == Double(6))\n}\n",
	"main.ao":           "package main\nimport \"./util\"\nfunc main() i64 {\n    doubled := 1\n    print_i64(util.Double(4) + doubled)\n    return 0\n}\n",
}

// A package function is used by sibling files, test files and importers, and
// must be renamed in all of them whichever file the editor has open.
func TestRenameAcrossFiles(t *testing.T) {
	for _, from := range []struct{ file, at string }{
		{"util/util.ao", "Double(x"}, {"util/more.ao", "Double(x"},
		{"util/util_test.ao", "Double(2"}, {"util/more_test.ao", "Double(6"}, {"main.ao", "Double(4"},
	} {
		dir := writeTree(t, shopTree)
		got, why := renameIn(t, dir, map[string]string{from.file: shopTree[from.file]}, from.file, from.at, "Twice")
		if why != "" {
			t.Fatalf("from %s: %s", from.file, why)
		}
		for name, text := range shopTree {
			want := strings.ReplaceAll(strings.ReplaceAll(text, "test_double(", "@"), "Double(", "Twice(")
			want = strings.ReplaceAll(want, "@", "test_double(")
			if got[name] != want {
				t.Fatalf("from %s: %s is\n%s\nwant\n%s", from.file, name, got[name], want)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(got[name]), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if from.file == "main.ao" {
			if out, errOut, code := runAionc(t, dir, "test", "util"); code != 0 {
				t.Errorf("tests fail after the rename: %s%s", out, errOut)
			}
			if out, errOut, code := runAionc(t, dir, "run", "--dev", "main.ao"); code != 0 || !strings.Contains(out, "9") {
				t.Errorf("main after the rename: code %d %s%s", code, out, errOut)
			}
		}
	}
}

// A test file belongs to its package, so a name only they use may become private.
func TestRenameToPrivateKeepsTestFiles(t *testing.T) {
	tree := map[string]string{}
	for name, text := range shopTree {
		if name != "main.ao" {
			tree[name] = text
		}
	}
	got, why := renameIn(t, writeTree(t, tree), nil, "util/util.ao", "Double(x", "twice")
	if why != "" || !strings.Contains(got["util/util_test.ao"], "assert(twice(2)") {
		t.Fatalf("%s\n%s", why, got["util/util_test.ao"])
	}
}

func TestRenameRefusalsAcrossFiles(t *testing.T) {
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range shopTree {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	typeA, typeB := "package util\ntype Item struct { n i64 }\n", "package other\ntype Thing struct { N i64 }\nfunc Mk() Thing { return Thing{N: 1} }\n"
	cases := []struct {
		name         string
		tree         map[string]string
		file, at, to string
		why          string
	}{
		{"name used by a sibling", shopTree, "util/util.ao", "Double(x", "six", "already exists"},
		{"private name for a use in another package", shopTree, "util/util.ao", "Double(x", "twice", "must start with a capital"},
		{"name used by a test", shopTree, "util/util.ao", "Double(x", "test_six", ""},
		{"test stops being a test", shopTree, "util/util_test.ao", "test_double", "check_double", "run as tests"},
		{"broken sibling uses it", with(map[string]string{"util/bad.ao": "package util\nfunc b() i64 { return Double( }\n"}),
			"util/util.ao", "Double(x", "Twice", "syntax error"},
		{"broken importer uses it", with(map[string]string{"app.ao": "package main\nimport \"./util\"\nfunc main() i64 { return util.Double( }\n"}),
			"util/util.ao", "Double(x", "Twice", "syntax error"},
		{"type of another package in the same program", with(map[string]string{"util/item.ao": typeA, "other/other.ao": typeB,
			"both.ao": "package main\nimport \"./util\"\nimport \"./other\"\nfunc main() i64 { return util.Double(other.Mk().N) }\n"}),
			"util/item.ao", "Item", "Thing", "already exists"},
		{"import name", with(map[string]string{"two.ao": "package main\nimport \"./util\"\nfunc main() i64 {\n    q := 2\n    return util.Double(q)\n}\n"}),
			"two.ao", "q := 2", "util", "import"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got, why := renameIn(t, writeTree(t, tc.tree), nil, tc.file, tc.at, tc.to)
			if why == "" || !strings.Contains(why, tc.why) {
				t.Fatalf("got %q (edits %v), want %q", why, got, tc.why)
			}
		})
	}
}

// An accepted rename can be undone, whatever the two names are: had two
// different names become one, the way back would not give the same text.
func TestRenameIsReversible(t *testing.T) {
	src := `package main
type P struct { x i64 }
func (p P) get() i64 { return p.x }
func f(x i64, y i64) i64
    requires x >= 0 && x < 10
    ensures result == x
{
    g := func(x i64) i64 { return x + y - y }
    if y == 0 {
        y := x
        return g(y)
    }
    return x
}
func main() i64 {
    p := P{x: 3}
    x := p.get()
    var i i64 = 0
    for i < 2 {
        print_i64(f(x, i))
        i += 1
    }
    return 0
}
`
	dir := writeTree(t, map[string]string{"a.ao": src})
	srv := &LSPServer{ws: newLSPWorkspace(dir)}
	srv.ws.IndexWorkspace()
	doc := srv.ws.docs[filepath.Join(dir, "a.ao")]
	if doc.ParseDiag != nil {
		t.Fatal(doc.ParseDiag)
	}
	names := []string{"x", "y", "p", "g", "i", "f", "get", "P", "fresh"}
	accepted := 0
	for _, o := range doc.Analysis.Occs {
		if isImplicitSym(o.SymID) || o.Name == "main" || o.Name == "result" {
			continue
		}
		i, _ := doc.Toks.at(o.Span)
		for _, nm := range names {
			edit, why := srv.rename(doc.URI, spanToLSPRange(doc.Lines, o.Span).Start, nm)
			if why != "" || nm == o.Name {
				if nm == "fresh" {
					t.Errorf("line %d: %s -> fresh refused: %s", o.Span.Line, o.Name, why)
				}
				continue
			}
			accepted++
			text := applyTextEdits(t, doc, edit.Changes[doc.URI])
			back := &LSPServer{ws: newLSPWorkspace("")}
			d := back.ws.OpenOrUpdateDoc(doc.Path, text, 1, true)
			edit, why = back.rename(d.URI, spanToLSPRange(d.Lines, d.Toks.list[i].Span).Start, o.Name)
			if why != "" {
				t.Errorf("line %d: %s -> %s cannot be undone: %s\n%s", o.Span.Line, o.Name, nm, why, text)
				continue
			}
			if got := applyTextEdits(t, d, edit.Changes[d.URI]); got != src {
				t.Errorf("line %d: %s -> %s and back gives\n%s", o.Span.Line, o.Name, nm, got)
			}
		}
	}
	if accepted < 100 {
		t.Errorf("only %d renames accepted", accepted)
	}
}

func TestRenameAnswersWithTheReason(t *testing.T) {
	dir := writeTree(t, map[string]string{"a.ao": "package main\nfunc main() i64 {\n    x := 1\n    return x - 1\n}\n"})
	h := startTestLSP(t, dir)
	path := filepath.Join(dir, "a.ao")
	ask := func(method string, line, col int, name string) *rpcError {
		h.nextID++
		id := fmt.Sprintf("%d", h.nextID)
		params := map[string]any{
			"textDocument": map[string]any{"uri": pathToURI(path)},
			"position":     map[string]any{"line": line, "character": col}, "newName": name,
		}
		if err := h.client.writePayload(map[string]any{"jsonrpc": "2.0", "id": h.nextID, "method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
		for m := range h.msgs {
			if string(m.ID) == id {
				return m.Error
			}
		}
		return nil
	}
	if e := ask("textDocument/rename", 2, 4, "if"); e == nil || !strings.Contains(e.Message, "reserved") {
		t.Errorf("keyword: %+v", e)
	}
	if e := ask("textDocument/prepareRename", 1, 5, ""); e == nil || !strings.Contains(e.Message, "fixed name") {
		t.Errorf("main: %+v", e)
	}
	if e := ask("textDocument/rename", 2, 4, "width"); e != nil {
		t.Errorf("valid rename refused: %+v", e)
	}
}
