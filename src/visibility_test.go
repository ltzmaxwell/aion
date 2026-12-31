package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const boxPkg = `package box

type secret struct {
    n i64
}

type LogBox struct {
    d Dir
    Written i64
}

type Bag struct {
    items []i64
    inner LogBox
    call func(i64) i64
    m Map[str, i64]
    N i64
}

type Pair[T] struct {
    a T
    B T
}

enum mode { on, off }

enum Color { red, green }

type Closer interface {
    Close() i64
    detach() i64
}

const limit = 7
const Limit = 9
const word = "abc"

func Open(d Dir) LogBox {
    return LogBox{d: d, Written: 0}
}

func (b LogBox) flush() i64 { return b.Written }

func (b LogBox) Flush() i64 { return b.flush() }

func MakePair[T](a T, b T) Pair[T] {
    return Pair[T]{a: a, B: b}
}

func (p Pair[T]) first() T { return p.a }

func (p Pair[T]) First() T { return p.first() }

func NewBag(d Dir) Bag {
    return Bag{items: make([]i64, 3), inner: Open(d), call: func(x i64) i64 { return x }, m: make(Map[str, i64]), N: 0}
}

func Make() secret { return secret{n: limit} }

func Mode() mode { return mode.on }

func Flip(m mode) i64 { return 1 }

func (b LogBox) ticket() Dir { return b.d }

func mk() []i64 { return make([]i64, 5) }

func Mid() i64 { return len(mk()[1:3]) }

func adder() func(i64) i64 { return func(x i64) i64 { return x + 1 } }

func Added() i64 { return adder()(1) }

func Half[T](x T, c Closer) i64 { return len(mk()[1:3]) + pick(c).Close() }

func pick(c Closer) Closer { return c }

type Door interface { Shut() i64 }

type Gate struct { n i64 }

func (g Gate) Shut() i64 { return g.n + 1 }

func OpenDoor() Door { return Gate{n: 1} }

func GenDoor[T](x T) i64 { return OpenDoor().Shut() }

type Shy struct { x i64 }

func (s Shy) Close() i64 { return 1 }

func (s Shy) detach() i64 { return 2 }

func NewShy() Shy { return Shy{x: 0} }

func helper(x i64) i64 { return x + limit }

func Read_all(x i64) i64
    requires helper2(x)
{
    return helper(x)
}

pure func helper2(x i64) bool { return x < 100 }

func Apply(f func(i64) i64) i64 { return f(1) }
`

// checkBox checks a program that imports package box the way the editor and the compiler do.
func checkBox(t *testing.T, decls, body string) *Diagnostic {
	t.Helper()
	dir := writeTree(t, map[string]string{
		"aion.mod":   "module demo\n",
		"box/box.ao": boxPkg,
		"main.ao":    "package main\n\nimport \"./box\"\n" + decls + "\nfunc main(os OS) {\n    out := os.io()\n    dir := os.dir(\".\")\n    _ = out\n    _ = dir\n" + body + "\n}\n",
	})
	s := newLSPServer(nil, newLSPWorkspace(dir), false)
	s.WS().IndexWorkspace()
	p := filepath.Join(dir, "main.ao")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	doc := s.WS().OpenOrUpdateDoc(p, string(raw), 1, false)
	if doc == nil {
		t.Fatal("no document")
	}
	return checkDocCertFree(s.WS(), doc)
}

func TestPrivateNamesStayInTheirPackage(t *testing.T) {
	const open = "    var b box.LogBox = box.Open(dir)\n"
	const bag = "    var b box.Bag = box.NewBag(dir)\n"
	for _, c := range []struct{ name, decls, body, want string }{
		{"read a field", "", open + "    _ = b.d", `field "d" of box.LogBox is private to package "box"`},
		{"copy a field out", "", open + "    var stolen Dir = b.d\n    out.println(i64_to_str(b.Written))", `field "d" of box.LogBox`},
		{"write a field", "", open + "    b.d = dir", `field "d" of box.LogBox`},
		{"set a field by name", "", "    b := box.LogBox{d: dir, Written: 0}", `field "d" of box.LogBox`},
		{"set a field by place", "", "    b := box.LogBox{dir, 0}", `field "d" of box.LogBox`},
		{"field through with", "", open + "    with mut v := b { v.d = dir }", `field "d" of box.LogBox`},
		{"element read", "", bag + "    out.println(i64_to_str(b.items[0]))", `field "items" of box.Bag`},
		{"element write", "", bag + "    b.items[0] = 1", `field "items" of box.Bag`},
		{"element add", "", bag + "    b.items[0] += 1", `field "items" of box.Bag`},
		{"slice of a field", "", bag + "    s := b.items[0:1]", `field "items" of box.Bag`},
		{"push to a field", "", bag + "    push(mut b.items, 1)", `field "items" of box.Bag`},
		{"map field", "", bag + "    map_set(mut b.m, \"k\", 1)", `field "m" of box.Bag`},
		{"length of a field", "", bag + "    out.println(i64_to_str(len(b.items)))", `field "items" of box.Bag`},
		{"read through a private one", "", bag + "    out.println(i64_to_str(b.inner.Written))", `field "inner" of box.Bag`},
		{"method of a private field", "", bag + "    out.println(i64_to_str(b.inner.Flush()))", `field "inner" of box.Bag`},
		{"call a function field", "", bag + "    out.println(i64_to_str(b.call(1)))", `field "call" of box.Bag`},
		{"with on a private field", "", bag + "    with mut v := b.inner { v.Written = 1 }", `field "inner" of box.Bag`},
		{"add to a field", "", open + "    b.d = b.d", `field "d" of box.LogBox`},
		{"field in a deferred call", "", bag + "    defer push(mut b.items, 1)", `field "items" of box.Bag`},
		{"field in ghost code", "", bag + "    ghost { ghost var g i64 = len(b.items) }", `field "items" of box.Bag`},
		{"field in an assertion", "", bag + "    proof_assert(len(b.items) >= 0)", `field "items" of box.Bag`},
		{"field in a loop rule", "", bag + "    var i i64 = 0\n    for i < 3\n        invariant len(b.items) >= 0\n    { i = i + 1 }", `field "items" of box.Bag`},
		{"field in a struct rule", "type T struct { b box.Bag }\ninvariant (t) len(t.b.items) >= 0", "", `field "items" of box.Bag`},
		{"field of a call", "", "    out.println(i64_to_str(len(box.NewBag(dir).items)))", `field "items" of box.Bag`},
		{"method in a closure", "", open + "    f := func() i64 { return b.flush() }\n    out.println(i64_to_str(f()))", `method "flush" of box.LogBox`},
		{"field in a closure", "", open + "    f := func() i64 { _ = b.d\n        return 1 }\n    out.println(i64_to_str(f()))", `field "d" of box.LogBox`},
		{"field in a promise", "func g(p box.Pair[i64]) i64\n    ensures result == p.a\n{ return p.B }", "", `field "a" of box.Pair`},
		{"field in my generic", "func g[T](p box.Pair[T]) T { return p.a }", "    out.println(i64_to_str(g[i64](box.MakePair(1, 2))))", `field "a" of box.Pair is`},
		{"field of a private type", "", "    s := box.Make()\n    out.println(i64_to_str(s.n))", `field "n" of box.secret`},
		{"method", "", open + "    out.println(i64_to_str(b.flush()))", `method "flush" of box.LogBox`},
		{"method of a generic", "", "    p := box.MakePair(1, 2)\n    out.println(i64_to_str(p.first()))", `method "first" of box.Pair is`},
		{"interface method", "func g(c box.Closer) i64 { return c.detach() }", "", `method "detach" of box.Closer`},
		{"interface with a private method", "type T struct { x i64 }\nfunc (t T) Close() i64 { return 1 }\nfunc (t T) detach() i64 { return 1 }\nfunc g(c box.Closer) i64 { return c.Close() }", "    out.println(i64_to_str(g(T{x: 1})))", `method "detach" of box.Closer`},
		{"function", "", "    out.println(i64_to_str(box.helper(1)))", `function "helper" is private to package "box"`},
		{"function as a value", "", "    out.println(i64_to_str(box.Apply(box.helper)))", `function "helper"`},
		{"function in a promise", "func g(x i64) i64\n    requires box.helper2(x)\n{ return x }", "", `function "helper2"`},
		{"type of a variable", "", "    var s secret = box.Make()", `type "secret" is private to package "box"`},
		{"type of a parameter", "func g(s []secret) i64 { return len(s) }", "", `type "secret"`},
		{"type of a field", "type T struct { s Map[str, secret] }", "", `type "secret"`},
		{"type as an argument", "", "    s := make([]secret, 3)\n    out.println(i64_to_str(len(s)))", `type "secret"`},
		{"type in a literal", "", "    s := secret{}", `type "secret"`},
		{"enum value", "", "    m := mode.on", `type "mode"`},
		{"enum in a match", "", "    match box.Mode() { mode.on => { out.println(\"on\") } mode.off => { } }", `type "mode"`},
		{"constant", "", "    out.println(i64_to_str(box.limit))", `constant "limit" is private to package "box"`},
		{"constant in a constant", "const mine = box.limit + 1", "    out.println(i64_to_str(mine))", `constant "limit"`},
		{"constant in a promise", "func g(x i64) i64\n    requires x < box.limit\n{ return x }", "", `constant "limit"`},
		{"my own interface with a private method of theirs", "type W interface { ticket() Dir }\nfunc g(h W) Dir { return h.ticket() }", open + "    _ = g(b)", `method "ticket" of box.LogBox`},
		{"promise about a field in a function type", "func g(f func(p box.Bag) i64 requires len(p.items) > 0) i64 { return 1 }", "", `field "items" of box.Bag`},
		{"result in a function type", "func g(f func() box.Bag ensures len(result.items) > 0) i64 { return 1 }", "", `field "items" of box.Bag`},
		{"constant in a function type", "func g(f func(a i64) i64 requires a > box.limit) i64 { return 1 }", "", `constant "limit"`},
		{"function in a function type", "func g(f func(a i64) i64 requires box.helper2(a)) i64 { return 1 }", "", `function "helper2"`},
		{"rule of a lock", "func g(m Mutex[box.Gate] invariant (v) v.n > 0) i64 { return 1 }", "", `field "n" of box.Gate`},
		{"rule of a lock in a field", "type T struct { m Mutex[box.Gate] invariant (v) v.n > 0 }", "", `field "n" of box.Gate`},
		{"constant in the rule of a lock", "func g(m Mutex[i64] invariant (v) v > box.limit) i64 { return 1 }", "", `constant "limit"`},
		{"rule of a new channel", "", "    c := make(Chan[box.Gate] invariant (v) v.n > 0, 1)", `field "n" of box.Gate`},
		{"write a constant", "", "    box.limit = 4", `constant "limit"`},
		{"write into a constant", "", "    box.limit[0] = 4", `constant "limit"`},
		{"bare case of a private enum", "", "    match box.Mode() { on => { out.println(\"on\") } off => { } }", `case "on" of box.mode`},
		{"constant in the rule of an enum's value", "enum E { a(Mutex[i64] invariant (v) v > box.limit), b }", "", `constant "limit"`},
		{"field in the rule of an enum's value", "enum E { a(Mutex[box.Gate] invariant (v) v.n > 0), b }", "", `field "n" of box.Gate`},
		{"private method called on a call in my generic", "func g[T](x T, c box.Closer) i64 { return me(c).detach() }\nfunc me(c box.Closer) box.Closer { return c }", "    out.println(i64_to_str(g[i64](1, box.NewShy())))", `method "detach" of box.Closer`},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := checkBox(t, c.decls, c.body)
			if d == nil || d.ErrorCode != "E316_PRIVATE_NAME" || !strings.Contains(sourceNames(d.Message), c.want) {
				t.Fatalf("got %v, want E316_PRIVATE_NAME with %q", d, c.want)
			}
			if !strings.HasSuffix(d.File, "main.ao") || d.Span.Line < 4 {
				t.Fatalf("reported at %s:%d, want the line in main.ao", d.File, d.Span.Line)
			}
		})
	}
}

func TestPublicNamesAreUsable(t *testing.T) {
	for _, c := range []struct{ name, decls, body string }{
		{"public names", "", "    var b box.LogBox = box.Open(dir)\n    b.Written = b.Written + box.Limit\n    out.println(i64_to_str(b.Flush() + box.Read_all(1)))"},
		{"a value of a private type", "", "    s := box.Make()\n    t := s\n    _ = t"},
		{"cases of a public enum", "", "    c := box.Color.red\n    match c { box.Color.red => { out.println(\"r\") } box.Color.green => { } }"},
		{"generic of the library", "", "    p := box.MakePair(1, 2)\n    out.println(i64_to_str(p.First() + p.B))"},
		{"zero value", "", "    var p box.Pair[i64] = box.Pair[i64]{}\n    ps := make([]box.Pair[i64], 2)\n    out.println(i64_to_str(p.B + ps[0].B))"},
		{"my own private names", "const limit = 3\ntype thing struct { n i64 }\nfunc (t thing) first() i64 { return t.n }\nfunc helper(x i64) i64 { return x + limit }", "    out.println(i64_to_str(helper(thing{n: 1}.first())))"},
		{"a variable named like a private type", "", "    secret := box.MakePair(1, 2)\n    out.println(i64_to_str(secret.B))"},
		{"library helper code beside mine", "func mine() []i64 { return make([]i64, 7) }\nfunc g[T](x T) i64 { return len(mine()[1:3]) }", "    out.println(i64_to_str(g[i64](1) + box.Mid()))"},
		{"calling a returned function in both", "func mine() func(i64) i64 { return func(x i64) i64 { return x } }\nfunc g[T](x T) i64 { return mine()(1) }", "    out.println(i64_to_str(g[i64](1) + box.Added()))"},
		{"generic of the library beside mine", "func mine() []i64 { return make([]i64, 7) }\nfunc g[T](x T) i64 { return len(mine()[1:3]) + box.OpenDoor().Shut() }", "    out.println(i64_to_str(g[i64](1) + box.Half[i64](1, box.NewShy()) + box.GenDoor[i64](1)))"},
		{"public interface of theirs for my type", "type T struct { n i64 }\nfunc (t T) Shut() i64 { return t.n }\nfunc g(d box.Door) i64 { return d.Shut() }", "    out.println(i64_to_str(g(T{n: 1})))"},
		{"rules in my own types", "type T struct { n i64 }\nfunc g(n str, f func(n T) i64 requires n.n > 0) i64 { return 1 }", "    c := make(Chan[T] invariant (v) v.n > 0, 1)\n    _ = c"},
		{"a type parameter named like a private type", "func id[secret](x secret) secret { return x }", "    out.println(i64_to_str(id[i64](4)))"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if d := checkBox(t, c.decls, c.body); d != nil {
				t.Fatal(d)
			}
		})
	}
}

// A user package with the name of a library it imports is still another package.
func TestSameNameIsNotTheSamePackage(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"aion.mod":   "module demo\ncerts auto\n",
		"url/url.ao": "package url\n\nimport \"std/url\"\n\nfunc F(u url.URL) i64 { return i64(url.upper_hex(3)) }\n",
	})
	out, errs, code := runAionc(t, dir, "check", "url")
	if code == 0 || !strings.Contains(out+errs, "E316_PRIVATE_NAME") {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
}

// As in Go, a type's methods are written in its own package: a method from
// outside could take the place of a private one.
func TestMethodsLiveWithTheirType(t *testing.T) {
	for _, c := range []struct{ name, decls, want, why string }{
		{"takes the place of a private method", "func (b box.LogBox) flush() i64 { return 9 }", "E317_FOREIGN_METHOD", `"box.LogBox" belongs to package "box"`},
		{"takes the place of a public method", "func (b box.LogBox) Flush() i64 { return 9 }", "E317_FOREIGN_METHOD", `"box.LogBox" belongs to package "box"`},
		{"a new method", "func (b box.LogBox) Mine() i64 { return b.Written }", "E317_FOREIGN_METHOD", `"box.LogBox" belongs to package "box"`},
		{"on a generic type", "func (p box.Pair[T]) Mine() T { return p.B }", "E317_FOREIGN_METHOD", `"box.Pair" belongs to package "box"`},
		{"on a reference", "func (b Ref[box.LogBox]) Mine() i64 { return 1 }", "E317_FOREIGN_METHOD", `"box.LogBox" belongs to package "box"`},
		{"on a private type", "func (s secret) Mine() i64 { return 1 }", "E316_PRIVATE_NAME", `type "secret"`},
		{"a type named like the package", "type box struct { n i64 }\nfunc (b box) helper(x i64) i64 { return 9 }", "E312_TYPE_NAME_CLASH", `"box"`},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := checkBox(t, c.decls, "")
			if d == nil || d.ErrorCode != c.want || !strings.Contains(sourceNames(d.Message), c.why) || d.Span.Line < 4 {
				t.Fatalf("got %v, want %s with %q", d, c.want, c.why)
			}
		})
	}
}

func TestCompilerRefusesPrivateNames(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"aion.mod":   "module demo\ncerts auto\n",
		"box/box.ao": boxPkg,
		"bad.ao":     "package main\n\nimport \"./box\"\n\nfunc main(os OS) {\n    b := box.Open(os.dir(\".\"))\n    _ = b.d\n}\n",
		"good.ao":    "package main\n\nimport \"./box\"\n\nfunc main(os OS) {\n    b := box.Open(os.dir(\".\"))\n    p := box.MakePair(3, 4)\n    out := os.io()\n    out.println(i64_to_str(b.Flush() + p.First()))\n}\n",
	})
	if out, errs, code := runAionc(t, dir, "run", "bad.ao"); code == 0 || !strings.Contains(out+errs, "E316_PRIVATE_NAME") {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	if out, errs, code := runAionc(t, dir, "run", "good.ao"); code != 0 || strings.TrimSpace(out) != "3" {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
}

// Old code used lower-case names: the error says what to write now.
func TestOldNameGetsAHint(t *testing.T) {
	for _, c := range []struct{ body, hint string }{
		{"    out.println(i64_to_str(box.make_pair(1, 2).B))", "box.MakePair"},
		{"    out.println(i64_to_str(box.MakePair(1, 2).b))", "B"},
		{"    p := box.MakePair(1, 2)\n    out.println(i64_to_str(p.first()))", "First"},
		{"    out.println(i64_to_str(box.limit))", "box.Limit"},
	} {
		d := checkBox(t, "", c.body)
		if d == nil || !strings.Contains(d.SuggestedEdit, "`"+c.hint+"`") {
			t.Errorf("%s: got %+v, want a hint to use %s", c.body, d, c.hint)
		}
	}
}

// As in Go, a local hides the package or type of the same name.
func TestLocalHidesPackageAndType(t *testing.T) {
	t.Parallel()
	const mine = "type T struct {\n    limit i64\n    Limit i64\n    helper i64\n}\nfunc (t T) Helper(x i64) i64 { return x + t.limit }\n"
	for _, c := range []struct{ name, decls, body, want string }{
		{"field", mine + "func f(box T) i64 { return box.limit * 100 + box.Limit * 10 + box.helper }", "f(T{limit: 1, Limit: 2, helper: 3})", "123"},
		{"method", mine + "func f(box T) i64 { return box.Helper(4) }", "f(T{limit: 1, Limit: 2, helper: 3})", "5"},
		{"assignment", mine + "func f(x T) i64 {\n    var box = x\n    box.limit = 8\n    return box.limit\n}", "f(T{limit: 1, Limit: 2, helper: 3})", "8"},
		{"after the block", mine + "func f(x T) i64 {\n    if true {\n        box := x\n        assert(box.limit == 1)\n    }\n    return box.Limit\n}", "f(T{limit: 1, Limit: 2, helper: 3})", "9"},
		{"closure", mine + "func f(x T) i64 {\n    g := func(box T) i64 { return box.limit }\n    return g(x) + box.Limit\n}", "f(T{limit: 1, Limit: 2, helper: 3})", "10"},
		{"with", mine + "type W struct { t T }\nfunc f(x T) i64 {\n    var w = W{t: x}\n    with mut box := w.t { box.limit = 6 }\n    return w.t.limit + box.Limit\n}", "f(T{limit: 1, Limit: 2, helper: 3})", "15"},
		{"match", mine + "enum E { some(T), none }\nfunc f(x T) i64 {\n    match E.some(x) {\n        some(box) => { return box.limit }\n        none => { return 0 }\n    }\n}", "f(T{limit: 1, Limit: 2, helper: 3})", "1"},
		{"private enum of the package", "type P struct { on i64 }\nfunc f(mode P) i64 { return mode.on }", "f(P{on: 4})", "4"},
		{"own type", "enum light { on, off }\ntype P struct { on i64 }\nfunc f(light P) i64 { return light.on }", "f(P{on: 3})", "3"},
		{"rule", "type P struct { limit i64 }\ninvariant (box) box.limit > 0\nfunc f(p P) i64 { return p.limit }", "f(P{limit: 2})", "2"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{
				"aion.mod":   "module demo\ncerts auto\n",
				"box/box.ao": boxPkg,
				"main.ao":    "package main\n\nimport \"./box\"\n\n" + c.decls + "\n\nfunc main(os OS) {\n    out := os.io()\n    out.println(i64_to_str(" + c.body + "))\n}\n",
			})
			if out, errs, code := runAionc(t, dir, "run", "main.ao"); code != 0 || strings.TrimSpace(out) != c.want {
				t.Fatalf("exit %d, got %q want %q\n%s", code, out, c.want, errs)
			}
		})
	}
}

func TestHiddenNameDoesNotOpenThePackage(t *testing.T) {
	const mine = "type T struct { Limit i64 }\n"
	for _, c := range []struct{ name, decls, body, want string }{
		{"constant through a number", "func f(box i64) i64 { return box.limit }", "", `cannot access field "limit"`},
		{"constant in a promise", mine + "func f(box i64) i64\n    ensures result == box.Limit\n{ return 9 }", "", `cannot access field "Limit"`},
		{"enum case through a number", "func f(mode i64) mode { return mode.on }", "", `"mode" is private`},
		{"enum case through a local", "", "    mode := 1\n    _ = box.Flip(mode.on)", `cannot access field "on"`},
		{"literal of a type parameter", "func f[secret](x secret) i64 {\n    s := secret{}\n    return 1\n}", "", `"secret" is a type parameter`},
		{"case of a type parameter", "func f[mode](x mode) i64 { return box.Flip(mode.on) }", "", `"mode" is a type parameter`},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if d := checkBox(t, c.decls, c.body); d == nil || !strings.Contains(sourceNames(d.Message), c.want) {
				t.Fatalf("got %v, want %q", d, c.want)
			}
		})
	}
}

// The compiler's names for copies of generics cannot be written, or they would open the package.
func TestMadeNamesAreReserved(t *testing.T) {
	const keeps, unknown = "is a name the compiler keeps", "unknown type"
	const own = "type Two[T] struct { A T }\nfunc pick[T](x T) T { return x }\n"
	for _, c := range []struct{ name, decls, body, want string }{
		{"literal", own, "    p := Two__i64{A: 1}", keeps},
		{"variable", own, "    var p Two__i64 = Two[i64]{A: 1}", keeps},
		{"method", own + "func (p Two__i64) First() i64 { return 99 }", "", keeps},
		{"method on a reference", own + "func (p Ref[Two__i64]) First() i64 { return 99 }", "", keeps},
		{"type", own + "type Two__i64 struct { a i64 }", "", keeps},
		{"enum", own + "enum Two__i64 { a, b }", "", keeps},
		{"own generic", own + "func pick__i64(x i64) i64 { return 9 }", "", keeps},
		{"call of a copy", "", "    p := box.MakePair__i64(1, 2)", keeps},
		{"long name", "", "    p := Pair_in_box[i64]{B: 2}", unknown},
		{"long name of a copy", "", "    p := Pair_in_box__i64{B: 2}", unknown},
		{"long name of a private type", "func f(s secret_in_box) i64 { return 1 }", "", unknown},
		{"literal of a private type", "", "    s := secret_in_box{}", unknown},
		{"case of a private enum", "", "    m := mode_in_box.on", unknown},
		{"match on a private enum", "func f(m box.Color) i64 {\n    match m {\n        Color_in_box.red => { return 1 }\n        _ => { return 2 }\n    }\n}", "", unknown},
		{"call of a method", "", "    out.println(i64_to_str(Pair_in_box__i64.First(box.MakePair(1, 2))))", unknown},
		{"receiver", "func (b LogBox_in_box) Mine() i64 { return 9 }", "", unknown},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if d := checkBox(t, c.decls, c.body); d == nil || !strings.Contains(sourceNames(d.Message), c.want) {
				t.Fatalf("got %v, want %q", d, c.want)
			}
		})
	}
	if d := checkBox(t, "type Pair__i64 struct { n i64 }\nfunc a__b(x i64) i64 { return x }", "    out.println(i64_to_str(a__b(Pair__i64{n: 1}.n)))"); d != nil {
		t.Fatalf("names of no generic here: %v", d)
	}
}

// Helper functions the compiler makes are apart for each file, and from names in the source.
func TestMadeHelpersAreApart(t *testing.T) {
	t.Parallel()
	half := func(name, rule string) string {
		return "package pk\n\nfunc " + name + "(p []func(x i64) i64 ensures " + rule + ") i64\n    requires len(p) == 1\n{\n    return p[0](1)\n}\n"
	}
	dir := writeTree(t, map[string]string{
		"aion.mod":   "module demo\ncerts auto\n",
		"box/box.ao": boxPkg,
		"pk/a.ao":    half("G", "result > 0"),
		"pk/b.ao":    half("H", "result < 0") + "\nfunc down(x i64) i64\n    ensures result < 0\n{ return 0 - 5 }\n\nfunc main(os OS) {\n    out := os.io()\n    var fs []func(i64) i64 = make([]func(i64) i64, 0)\n    push(mut fs, down)\n    out.println(i64_to_str(H(fs)))\n}\n",
		"take.ao":    "package main\n\nimport \"./box\"\n\nfunc dyn__Door_Shut(self__ box.Door) i64 { return 99 }\n\nfunc dyn__Door_Shut__2(self__ box.Door) i64 { return 98 }\n\nfunc main(os OS) {\n    out := os.io()\n    out.println(i64_to_str(box.OpenDoor().Shut() + box.GenDoor(1)))\n}\n",
	})
	if out, errs, code := runAionc(t, dir, "run", "pk"); code != 0 || strings.TrimSpace(out) != "-5" {
		t.Errorf("two files: exit %d\n%s%s", code, out, errs)
	}
	if out, errs, code := runAionc(t, dir, "run", "take.ao"); code != 0 || strings.TrimSpace(out) != "4" {
		t.Errorf("taken name: exit %d\n%s%s", code, out, errs)
	}
}

func TestLibraryTypeNamedLikeAPackage(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"aion.mod":   "module demo\n",
		"web/web.ao": "package web\n\ntype url struct { n i64 }\n\nfunc F() i64 { return url{n: 3}.n }\n",
		"url/url.ao": "package url\n\nfunc Encode() i64 { return 9 }\n",
		"main.ao":    "package main\n\nimport \"./web\"\nimport \"./url\"\n\nfunc main() i64 { return web.F() + url.Encode() }\n",
	})
	out, errs, code := runAionc(t, dir, "run", "main.ao")
	if code != 12 {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
}

// Constants of the package are known in every rule, wherever the type is written.
func TestConstantsInRulesOfTypes(t *testing.T) {
	t.Parallel()
	const rule = " invariant (v) v < lim"
	dir := writeTree(t, map[string]string{
		"aion.mod": "module demo\ncerts auto\n",
		"lib/lib.ao": "package lib\n\nconst lim = 10\nconst Lim = 20\n\ntype I interface { Go(m Mutex[i64]" + rule + ") i64 }\n\nenum E { a(Mutex[i64]" + rule + "), b }\n\n" +
			"func Send() i64 {\n    c := make(Chan[i64]" + rule + ", 3)\n    chan_send(c, 4)\n    return chan_recv(c)\n}\n",
		"main.ao": "package main\n\nimport \"./lib\"\n\nfunc main(os OS) {\n    const top = 15\n    out := os.io()\n    c := make(Chan[i64] invariant (v) v < top && v < lib.Lim, 3)\n    chan_send(c, 5)\n    out.println(i64_to_str(chan_recv(c) + lib.Send()))\n}\n",
	})
	if out, errs, code := runAionc(t, dir, "run", "main.ao"); code != 0 || strings.TrimSpace(out) != "9" {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
}
