package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const netLib = `package netlib

type Config struct {
    Port i64
}
invariant (c) c.Port > 0

type state struct { n i64 }

type Pair[T] struct { A T }

enum Mode { Fast(i64), Slow }

type Shape interface { Area() i64 }

func (c Config) Total() i64
    ensures result == c.Port
{ return c.Port }

func New(p i64) Config
    requires p > 0
    ensures result.Port == p
{ return Config{Port: p} }

func Start() i64 {
    s := state{n: 1}
    return s.n
}

func (p Pair[T]) First() T { return p.A }

func Weight(m Mode) i64 {
    match m {
        Mode.Fast(n) => { return n }
        Slow => { return 1 }
    }
}

func Measure(s Shape) i64 { return s.Area() }
`

const diskLib = `package disklib

type Config struct {
    Path str
    Size i64
}
invariant (c) c.Size > 100

type state struct { name str }

type Pair[T] struct {
    A T
    B T
}

enum Mode { Slow, Fast(str) }

type Shape interface {
    Area() i64
    Sides() i64
}

func (c Config) Total() i64
    ensures result == c.Size
{ return c.Size }

func New(p str) Config
    ensures result.Size == 200
{ return Config{Path: p, Size: 200} }

func Start() i64 {
    s := state{name: "abc"}
    return len(s.name)
}

func (p Pair[T]) First() T { return p.B }

func Weight(m Mode) i64 {
    match m {
        Mode.Fast(s) => { return len(s) }
        Slow => { return 2 }
    }
}

func Measure(s Shape) i64 { return s.Area() * s.Sides() }
`

func bothLibs(main string) map[string]string {
	return map[string]string{
		"aion.mod":           "module demo\ncerts auto\n",
		"netlib/netlib.ao":   netLib,
		"disklib/disklib.ao": diskLib,
		"main.ao":            "package main\n\nimport \"./netlib\"\nimport \"./disklib\"\n\n" + main,
	}
}

func runBoth(t *testing.T, decls, body, want string) {
	t.Helper()
	dir := writeTree(t, bothLibs(decls+"\nfunc main(os OS) {\n    out := os.io()\n"+body+"\n}\n"))
	out, errs, code := runAionc(t, dir, "run", "main.ao")
	if got := strings.Join(strings.Fields(out), " "); code != 0 || got != want {
		t.Fatalf("exit %d, got %q want %q\n%s", code, got, want, errs)
	}
}

func TestTwoLibrariesWithTheSameTypeNames(t *testing.T) {
	for _, c := range []struct{ name, decls, body, want string }{
		{"values and methods", "", "    a := netlib.New(80)\n    b := disklib.New(\"x\")\n    out.println(i64_to_str(a.Total() + b.Total()))", "280"},
		{"types in a signature", "func f(a netlib.Config, b disklib.Config) i64 { return a.Port + b.Size }",
			"    out.println(i64_to_str(f(netlib.New(1), disklib.New(\"x\"))))", "201"},
		{"literals", "", "    a := netlib.Config{Port: 3}\n    b := disklib.Config{Path: \"p\", Size: 400}\n    out.println(i64_to_str(a.Port + b.Size))", "403"},
		{"declared variables", "", "    var a netlib.Config = netlib.New(5)\n    var b disklib.Config = disklib.New(\"q\")\n    out.println(i64_to_str(a.Port) + b.Path)", "5q"},
		{"own type of that name", "type Config struct { Name str }\nfunc (c Config) Total() i64 { return len(c.Name) }",
			"    c := Config{Name: \"abcd\"}\n    out.println(i64_to_str(c.Total() + netlib.New(10).Total() + disklib.New(\"\").Total()))", "214"},
		{"private types", "", "    out.println(i64_to_str(netlib.Start() * 10 + disklib.Start()))", "13"},
		{"own type named like a private one", "type state struct { k i64 }", "    s := state{k: 7}\n    out.println(i64_to_str(s.k + netlib.Start()))", "8"},
		{"generics", "", "    a := netlib.Pair[i64]{A: 4}\n    b := disklib.Pair[i64]{A: 5, B: 6}\n    out.println(i64_to_str(a.First() * 10 + b.First()))", "46"},
		{"generic of an imported type", "func size(p disklib.Pair[netlib.Config]) i64 { return p.B.Port }",
			"    out.println(i64_to_str(size(disklib.Pair[netlib.Config]{A: netlib.New(1), B: netlib.New(2)})))", "2"},
		{"enum cases", "", "    out.println(i64_to_str(netlib.Weight(netlib.Mode.Fast(30)) + disklib.Weight(disklib.Mode.Fast(\"ab\")) + netlib.Weight(netlib.Mode.Slow) + disklib.Weight(disklib.Mode.Slow)))", "35"},
		{"match", "func w(m disklib.Mode) i64 {\n    match m {\n        disklib.Mode.Fast(s) => { return len(s) }\n        disklib.Mode.Slow => { return 9 }\n    }\n}\nfunc v(m netlib.Mode) i64 {\n    match m {\n        netlib.Mode.Fast(n) => { return n }\n        _ => { return 8 }\n    }\n}",
			"    out.println(i64_to_str(w(disklib.Mode.Fast(\"abc\")) + w(disklib.Mode.Slow) + v(netlib.Mode.Fast(100)) + v(netlib.Mode.Slow)))", "120"},
		{"interfaces", "type Sq struct { s i64 }\nfunc (q Sq) Area() i64 { return q.s * q.s }\nfunc (q Sq) Sides() i64 { return 4 }\nfunc both(a netlib.Shape, b disklib.Shape) i64 { return netlib.Measure(a) + disklib.Measure(b) }",
			"    out.println(i64_to_str(both(Sq{s: 3}, Sq{s: 2})))", "25"},
		{"containers", "type Box struct {\n    all []netlib.Config\n    by Map[str, disklib.Config]\n}",
			"    var by = make(Map[str, disklib.Config])\n    map_set(mut by, \"k\", disklib.New(\"zz\"))\n    var b = Box{all: make([]netlib.Config, 0), by: by}\n    push(mut b.all, netlib.New(6))\n    r := new(netlib.New(7))\n    out.println(i64_to_str(b.all[0].Port + r.Port) + map_get(b.by, \"k\").Path)", "13zz"},
		{"function values", "func ap(f func(netlib.Config) disklib.Config, c netlib.Config) i64 { return f(c).Size }",
			"    out.println(i64_to_str(ap(func(c netlib.Config) disklib.Config { return disklib.Config{Path: \"\", Size: c.Port + 300} }, netlib.New(1))))", "301"},
		{"a local named like the type", "", "    Config := 5\n    Mode := 6\n    a := netlib.Config{Port: 1}\n    m := netlib.Mode.Fast(2)\n    out.println(i64_to_str(Config + Mode + a.Port + netlib.Weight(m)))", "14"},
		{"a type parameter named like the type", "func f[Config](x Config, y netlib.Config) i64 { return y.Port }", "    out.println(i64_to_str(f(\"s\", netlib.New(3)) + f(1, netlib.New(4))))", "7"},
		{"an own type with the inner name", "type Config_in_netlib struct { q i64 }", "    c := Config_in_netlib{q: 2}\n    out.println(i64_to_str(c.q + netlib.New(3).Port + disklib.New(\"\").Size))", "205"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runBoth(t, c.decls, c.body, c.want)
		})
	}
}

func TestSameNamedTypesDoNotMix(t *testing.T) {
	for _, c := range []struct{ name, main, code, why string }{
		{"argument", "func f(c netlib.Config) i64 { return c.Port }\nfunc main() i64 { return f(disklib.New(\"x\")) }\n", "", "disklib.Config"},
		{"own and imported", "type Config struct { Port i64 }\nfunc f(c Config) i64 { return c.Port }\nfunc main() i64 { return f(netlib.New(1)) }\n", "", "netlib.Config"},
		{"field of the other", "func main() i64 { return netlib.New(1).Size }\n", "", "Size"},
		{"case of the other enum", "func w(m disklib.Mode) i64 {\n    match m {\n        netlib.Mode.Fast(s) => { return 1 }\n        netlib.Mode.Slow => { return 9 }\n    }\n}\n", "E200_TYPE_ERROR", `case of "netlib.Mode"`},
		{"case of another own enum", "enum A { x, y }\nenum B { x, y }\nfunc w(m A) i64 {\n    match m {\n        B.x => { return 1 }\n        _ => { return 9 }\n    }\n}\n", "E200_TYPE_ERROR", `case of "B"`},
		{"bare name of two", "func f(c Config) i64 { return 1 }\n", "E318_TYPE_NEEDS_PACKAGE", "`disklib.Config` or `netlib.Config`"},
		{"bare name of one", "func f(c Dish) i64 { return 1 }\n", "E200_TYPE_ERROR", `unknown type "Dish"`},
		{"no such type", "func f(c netlib.Dish) i64 { return 1 }\n", "E200_TYPE_ERROR", `package "netlib" has no type "Dish"`},
		{"not imported", "func f(c other.Config) i64 { return 1 }\n", "", `"other"`},
		{"private", "func f(c netlib.state) i64 { return 1 }\n", "E316_PRIVATE_NAME", `type "state"`},
		{"private literal", "func f() i64 { s := netlib.state{n: 1}\n    return 1 }\n", "E316_PRIVATE_NAME", `type "state"`},
		{"method from outside", "func (c netlib.Config) Mine() i64 { return 1 }\n", "E317_FOREIGN_METHOD", `belongs to package "netlib"`},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, bothLibs(c.main))
			out, errs, code := runAionc(t, dir, "check", "main.ao")
			if all := out + errs; code == 0 || !strings.Contains(all, c.code) || !strings.Contains(all, c.why) || strings.Contains(all, "_in_") {
				t.Fatalf("exit %d, want %s with %s\n%s", code, c.code, c.why, all)
			}
		})
	}
}

// As in Go, a type of another package is written with the package's name.
func TestImportedTypesNeedTheirPackage(t *testing.T) {
	for _, c := range []struct{ name, decls, body, want string }{
		{"parameter", "func f(b LogBox) i64 { return 1 }", "", "box.LogBox"},
		{"inside a slice", "func f(b []LogBox) i64 { return 1 }", "", "box.LogBox"},
		{"inside a map", "func f(b Map[str, LogBox]) i64 { return 1 }", "", "box.LogBox"},
		{"field", "type W struct { b LogBox }", "", "box.LogBox"},
		{"literal", "", "    p := Pair[i64]{B: 1}", "box.Pair"},
		{"case", "", "    c := Color.red", "box.Color"},
		{"make", "", "    c := make([]LogBox, 0)", "box.LogBox"},
		{"type argument", "func id[T](x T) T { return x }", "    c := id[LogBox](box.Open(dir))", "box.LogBox"},
		{"closure", "", "    f := func(b LogBox) i64 { return 1 }", "box.LogBox"},
		{"match", "func f(c box.Color) i64 {\n    match c {\n        Color.red => { return 1 }\n        _ => { return 2 }\n    }\n}", "", "box.Color"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := checkBox(t, c.decls, c.body)
			if d == nil || d.ErrorCode != "E318_TYPE_NEEDS_PACKAGE" || !strings.Contains(d.SuggestedEdit, "`"+c.want+"`") || d.Span.Line < 4 {
				t.Fatalf("got %+v, want E318 with a hint to write %s", d, c.want)
			}
		})
	}
	if d := checkBox(t, "enum Color { blue }\ntype Pair struct { X i64 }", "    c := Color.blue\n    _ = c\n    p := Pair{X: 1}\n    out.println(i64_to_str(p.X))"); d != nil {
		t.Fatalf("own types need no package: %v", d)
	}
}

// A library may use a type of a package that its user never names.
func TestTypesOfPackagesFurtherDown(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"aion.mod":     "module demo\ncerts auto\n",
		"low/low.ao":   "package low\n\ntype Config struct { N i64 }\n\nfunc Mk(n i64) Config { return Config{N: n} }\n",
		"mid/mid.ao":   "package mid\n\nimport \"../low\"\n\ntype Config struct { In low.Config, M i64 }\n\nfunc Mk() Config { return Config{In: low.Mk(4), M: 5} }\n\nfunc Low() low.Config { return low.Config{N: 6} }\n",
		"main.ao":      "package main\n\nimport \"./mid\"\n\ntype Config struct { c mid.Config }\n\nfunc main(os OS) {\n    out := os.io()\n    c := Config{c: mid.Mk()}\n    out.println(i64_to_str(c.c.In.N * 100 + c.c.M * 10 + mid.Low().N))\n}\n",
		"bad/main.ao":  "package main\n\nimport \"../mid\"\n\nfunc f(c low.Config) i64 { return c.N }\n\nfunc main() i64 { return f(mid.Low()) }\n",
		"bare/main.ao": "package main\n\nimport \"../mid\"\nimport \"../low\"\n\nfunc main() i64 {\n    c := Config{N: 1}\n    return c.N + low.Mk(1).N\n}\n",
	})
	if out, errs, code := runAionc(t, dir, "run", "main.ao"); code != 0 || strings.TrimSpace(out) != "456" {
		t.Errorf("exit %d\n%s%s", code, out, errs)
	}
	if out, errs, code := runAionc(t, dir, "check", "bad/main.ao"); code == 0 || !strings.Contains(out+errs, `package "low" is not imported`) {
		t.Errorf("not imported: exit %d\n%s%s", code, out, errs)
	}
	if out, errs, code := runAionc(t, dir, "check", "bare/main.ao"); code == 0 || !strings.Contains(out+errs, "`low.Config` or `mid.Config`") {
		t.Errorf("bare: exit %d\n%s%s", code, out, errs)
	}
}

const bothInOne = `func sum(a netlib.Config, b disklib.Config) i64
    requires a.Port < 1000 && b.Size < 1000
    ensures result == a.Port + b.Size && result > 101
{
    return a.Total() + b.Total()
}

func pick(m disklib.Mode) i64
    ensures result >= 0
{
    match m {
        disklib.Mode.Fast(s) => { return len(s) }
        disklib.Mode.Slow => { return 9 }
    }
}

func TestSum() {
    assert(sum(netlib.New(5), disklib.New("a")) == 205)
    assert(pick(disklib.Mode.Slow) == 9)
}

func main(os OS) {
    out := os.io()
    out.println(i64_to_str(sum(netlib.New(5), disklib.New("a")) + pick(disklib.Mode.Fast("abc"))))
}
`

// Every tool must keep the two types apart in the same way.
func TestEveryToolKeepsSameNamedTypesApart(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, bothLibs(bothInOne))
	if err := os.WriteFile(filepath.Join(dir, "sum_test.ao"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"check", "main.ao"}, []string{""}},
		{[]string{"run", "main.ao"}, []string{"208"}},
		{[]string{"emit-gno", "main.ao"}, []string{"func sum(a *Config_in_netlib, b *Config_in_disklib)"}},
		{[]string{"emit-vpr", "main.ao"}, []string{"Config_in_netlib", "Config_in_disklib"}},
	} {
		out, errs, code := runAionc(t, dir, c.args...)
		for _, w := range c.want {
			if code != 0 || !strings.Contains(out, w) {
				t.Errorf("%v: exit %d, want %q\n%s%s", c.args, code, w, out, errs)
			}
		}
	}
	for _, c := range [][2]string{{"netlib", "n.json"}, {"disklib", "d.json"}, {"main.ao", "c.json"}} {
		if out, errs, code := runAionc(t, dir, "check", c[0], "--emit-cert", c[1]); code != 0 {
			t.Fatalf("exit %d\n%s%s", code, out, errs)
		}
	}
	cert, err := os.ReadFile(filepath.Join(dir, "c.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cert), "_in_netlib") {
		t.Errorf("a certificate shows an inner name:\n%s", cert)
	}
	if out, errs, code := runAionc(t, dir, "verify-cert", "--dep-cert", "n.json", "--dep-cert", "d.json", "main.ao", "c.json"); code != 0 {
		t.Errorf("verify-cert: exit %d\n%s%s", code, out, errs)
	}
}

// Names of the program itself may be those of a library's types.
func TestTypesOfOneLibrary(t *testing.T) {
	for _, c := range []struct{ name, decls, body, want string }{
		{"literal", "", "    out.println(i64_to_str(netlib.Config{Port: 3}.Port))", "3"},
		{"local of that name", "", "    Mode := 6\n    Config := 5\n    m := netlib.Mode.Fast(2)\n    c := netlib.Config{Port: 1}\n    out.println(i64_to_str(Mode + Config + netlib.Weight(m) + c.Port))", "14"},
		{"parameter of that name", "func f(Config i64) i64 { return Config + netlib.Config{Port: 2}.Port }", "    out.println(i64_to_str(f(5)))", "7"},
		{"function of that name", "func Config() i64 { return 9 }", "    out.println(i64_to_str(Config() + netlib.Config{Port: 2}.Port))", "11"},
		{"constant of that name", "const Mode = 4", "    out.println(i64_to_str(Mode + netlib.Weight(netlib.Mode.Slow)))", "5"},
		{"function named like the enum", "func Mode() i64 { return 3 }", "    out.println(i64_to_str(Mode() + netlib.Weight(netlib.Mode.Fast(4)) + netlib.Weight(netlib.Mode.Slow)))", "8"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tree := bothLibs("")
			delete(tree, "disklib/disklib.ao")
			tree["main.ao"] = "package main\n\nimport \"./netlib\"\n\n" + c.decls + "\nfunc main(os OS) {\n    out := os.io()\n" + c.body + "\n}\n"
			out, errs, code := runAionc(t, writeTree(t, tree), "run", "main.ao")
			if code != 0 || strings.TrimSpace(out) != c.want {
				t.Fatalf("exit %d, got %q want %q\n%s", code, out, c.want, errs)
			}
		})
	}
}

// What a user reads names a type as they write it, whatever other libraries are loaded.
func TestTypeNamesShownAreTheWrittenOnes(t *testing.T) {
	t.Parallel()
	const main = `func pick[T](x T, n i64) i64
    requires n > 0
    ensures result == n
{ return n }

func slow(n i64) i64 {
    var i = 0
    for i < n { i = i + 1 }
    return i
}

func need[T](x T, n i64) i64
    requires n > 100
{ return n }

func two(c netlib.Config) i64
    ensures result == 4
{ return pick(c, 4) }

func main(os OS) {
    a := netlib.New(1)
    if two(a) + a.Total() == 5 { _ = need(a, slow(3)) }
}
`
	tree := bothLibs(main)
	tree["one/main.ao"] = "package main\n\nimport \"../netlib\"\n\n" + main
	tree["rule.ao"] = "package main\n\nimport \"./netlib\"\nimport \"./disklib\"\n\nfunc slow(n i64) i64 {\n    var i = 0\n    for i < n { i = i + 1 }\n    return i\n}\n\nfunc main() i64 {\n    c := netlib.Config{Port: slow(3) - 50}\n    return c.Port\n}\n"
	tree["wrong/main.ao"] = "package main\n\nimport \"../netlib\"\n\nfunc f(n i64) i64 { return n }\n\nfunc main() i64 { return f(netlib.New(1)) }\n"
	dir := writeTree(t, tree)

	certs := map[string]string{}
	for _, at := range []string{"main.ao", "one/main.ao"} {
		if out, errs, code := runAionc(t, dir, "check", at, "--emit-cert", "c.json"); code != 0 {
			t.Fatalf("%s: exit %d\n%s%s", at, code, out, errs)
		}
		b, err := os.ReadFile(filepath.Join(dir, "c.json"))
		if err != nil {
			t.Fatal(err)
		}
		certs[at] = string(b)
		for _, w := range []string{`"fn": "pick__netlib.Config"`, `"callee": "pick__netlib.Config"`, `"netlib.Config.Total"`} {
			if !strings.Contains(certs[at], w) {
				t.Errorf("%s: no %s in the certificate:\n%s", at, w, b)
			}
		}
		if strings.Contains(certs[at], typeMark+"netlib") {
			t.Errorf("%s: inner name in the certificate:\n%s", at, b)
		}
	}
	for _, c := range []struct{ cmd, at, want string }{
		{"run", "main.ao", "precondition failed in need[netlib.Config]"},
		{"run", "one/main.ao", "precondition failed in need[netlib.Config]"},
		{"run", "rule.ao", "struct invariant of netlib.Config failed in main"},
		{"check", "wrong/main.ao", "cannot assign netlib.Config to i64"},
	} {
		out, errs, code := runAionc(t, dir, c.cmd, c.at)
		if all := out + errs; code == 0 || !strings.Contains(all, c.want) || strings.Contains(all, typeMark+"netlib") {
			t.Errorf("%s %s: exit %d, want %q\n%s", c.cmd, c.at, code, c.want, all)
		}
	}
}

func TestLongTypeNameIsNobodyElses(t *testing.T) {
	t.Parallel()
	tree := bothLibs("type Pair_in_netlib__i64 struct { n i64 }\ntype Config_in_disklib struct { n i64 }\n\nfunc main(os OS) {\n    out := os.io()\n    a := netlib.Pair[i64]{A: 4}\n    b := Pair_in_netlib__i64{n: 5}\n    c := Config_in_disklib{n: 6}\n    d := disklib.New(\"x\")\n    e := a__b.Box[i64]{V: 7}\n    g := netlib.New(Config_in_netlib.F())\n    out.println(i64_to_str(a.A + b.n + c.n + d.Size + e.V + g.Port))\n}\n")
	tree["Config_in_netlib/c.ao"] = "package Config_in_netlib\n\nfunc F() i64 { return 30 }\n"
	tree["a__b/a__b.ao"] = "package a__b\n\ntype Box[T] struct { V T }\n"
	tree["main.ao"] = strings.Replace(tree["main.ao"], "import \"./netlib\"", "import \"./a__b\"\nimport \"./Config_in_netlib\"\nimport \"./netlib\"", 1)
	out, errs, code := runAionc(t, writeTree(t, tree), "run", "main.ao")
	if code != 0 || strings.TrimSpace(out) != "252" {
		t.Fatalf("exit %d, got %q\n%s", code, out, errs)
	}
}

func TestLocalNamedLikeALongTypeName(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, bothLibs("func f(Config_in_netlib i64) i64\n    requires Config_in_netlib > 0\n{\n    c := netlib.Config{Port: Config_in_netlib}\n    return c.Port + Config_in_netlib\n}\n\nfunc main(os OS) {\n    out := os.io()\n    out.println(i64_to_str(f(4)))\n}\n"))
	if out, errs, code := runAionc(t, dir, "run", "main.ao"); code != 0 || strings.TrimSpace(out) != "8" {
		t.Errorf("exit %d, got %q\n%s", code, out, errs)
	}
	if out, errs, code := runAionc(t, dir, "emit-gno", "main.ao"); code != 0 || strings.Contains(out, "Port: Config_in_netlib}") {
		t.Errorf("the local hides the type: exit %d\n%s%s", code, out, errs)
	}
}

// `result` is the returned value in an `ensures`, and the package everywhere else.
func TestPackageNamedResult(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"result/result.ao": "package result\n\nenum Option[T] { None, Some(T) }\n",
		"main.ao": `package main

import "result"

func find(n i64) result.Option[i64] {
    if n == 0 {
        return result.Option[i64].None
    }
    return result.Option[i64].Some(n)
}

func twice(n i64) i64
    ensures result == n + n
{
    return n + n
}

func main(os OS) {
    out := os.io()
    match find(4) {
        result.Option[i64].Some(v) => { out.println(i64_to_str(v + twice(3))) }
        result.Option[i64].None => { out.println("none") }
    }
}
`})
	if out, errs, code := runAionc(t, dir, "run", "main.ao"); code != 0 || strings.TrimSpace(out) != "10" {
		t.Errorf("exit %d, got %q\n%s", code, out, errs)
	}
}

// `Option`, `Result` and `Unit` are built in; std/result's are the same types.
func TestBuiltInResultTypes(t *testing.T) {
	const lib = `package lib

enum Fault { Bad, Worse }

func Find(n i64) Option[i64] {
    if n == 0 { return Option[i64].None }
    return Option[i64].Some(n)
}

func Load(n i64) Result[i64, Fault] {
    if n < 0 { return Result[i64, Fault].Err(Fault.Bad) }
    return Result[i64, Fault].Ok(n)
}
`
	const mixed = `package main

import "lib"
import "std/result"

func sum(n i64) Result[i64, lib.Fault] {
    x := lib.Load(n)?
    y := lib.Load(x + 1)?
    return result.Result[i64, lib.Fault].Ok(x + y)
}

func pick(o result.Option[i64]) i64 {
    return o ?? 9
}

func main(os OS) {
    out := os.io()
    match sum(3) {
        Result[i64, lib.Fault].Ok(v) => { out.println(i64_to_str(v + pick(lib.Find(0)))) }
        result.Result[i64, lib.Fault].Err(_) => { out.println("bad") }
    }
}
`
	const rest = "\nfunc half(n i64) result.Option[i64] {\n    if n % 2 == 1 { return result.Option[i64].None }\n    return result.Option[i64].Some(n / 2)\n}\n\nfunc main(os OS) {\n    out := os.io()\n    out.println(i64_to_str(half(8) ?? 1))\n}\n"
	for _, c := range []struct{ name, src, want string }{
		{"with std/result", mixed, "16"},
		{"without it", strings.ReplaceAll(strings.Replace(mixed, "import \"std/result\"\n", "", 1), "result.", ""), "16"},
		{"own type of that name", "package main\n\nimport \"std/result\"\n\nenum Option { Left, Right }\n\nfunc side() Option { return Option.Left }\n" + rest, "4"},
		{"a library's own", "package main\n\nimport \"own\"\nimport \"std/result\"\n\nfunc f(r own.Result) Result[i64, i64] { return Result[i64, i64].Ok(r.N) }\n" + rest, "4"},
		{"name of a copy", "package main\n\nimport \"std/result\"\n\nfunc f(o Option__i64) i64 { return 1 }\n" + rest, "E200_TYPE_ERROR"},
		{"method on it", "package main\n\nimport \"std/result\"\n\nfunc (o Option[i64]) Mine() i64 { return 1 }\n" + rest, "E317_FOREIGN_METHOD"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"lib/lib.ao": lib, "own/own.ao": "package own\n\ntype Result struct { N i64 }\n", "main.ao": c.src})
			out, errs, code := runAionc(t, dir, "run", "main.ao")
			if strings.HasPrefix(c.want, "E") {
				if code == 0 || !strings.Contains(errs, c.want) {
					t.Errorf("exit %d, want %s\n%s%s", code, c.want, out, errs)
				}
			} else if code != 0 || strings.TrimSpace(out) != c.want {
				t.Errorf("exit %d, got %q, want %q\n%s", code, out, c.want, errs)
			}
		})
	}
}
