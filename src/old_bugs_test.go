package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Programs that `check` accepted and `build` could not compile.

func TestNilFunctionValue(t *testing.T) {
	runsWith(t, `package main
type P struct { f func(i64) i64 n i64 }
func isNil(h func(i64) i64) bool { return h == nil }
func pick(b bool) func(i64) i64 { if b { return nil } k := 3 return func(x i64) i64 { return x + k } }
func main() i64 {
  var h = pick(false)
  if h != nil { print_i64(h(1)) }
  h = pick(true)
  if nil == h { print_i64(7) }
  var p = P{n: 2}
  if p.f == nil { p.f = pick(false) }
  if p.f != nil { print_i64(p.f(2)) }
  if isNil(nil) && !isNil(h) { print_i64(9) }
  return 0
}
`, "475")

	const call = `package main

func main() i64 {
	var f func(i64) i64 = nil
	return f(1)
}
`
	if out, err := runAioncProg(t, toolsAionc(t), nil, call); err == nil || !strings.Contains(out, "nil function value call") {
		t.Fatalf("calling nil: err=%v\n%s", err, out)
	}
}

func TestInferTypeArgsOfAnyShape(t *testing.T) {
	runsWith(t, `package main
type Node struct { v i64 }
type Pair[A, B] struct { a A b B }
func (p Pair[A, B]) First() A { return p.a }
func first[T any](o Option[T], d T) T { return o ?? d }
func fa[A any, B any](p Pair[A, B]) A { return p.a }
func fb[A any, B any](p Pair[A, B]) B { return p.b }
func okOr[T any, E any](r Result[T, E], d T) T { match r { Ok(v) => { return v } Err(e) => { return d } } }
func main() i64 {
	p := Pair[Map[str, i64], []Ref[Node]]{a: make(Map[str, i64]), b: []Ref[Node]{new(Node{v: 6})}}
	xs := fb(p)
	print_i64(xs[0].v)
	m := fa(p)
	print_i64(len(xs))
	q := Pair[Pair[i64, str], func(i64) i64]{a: Pair[i64, str]{a: 3, b: "x"}, b: func(x i64) i64 { return x + 1 }}
	print_i64(fa(q).a)
	h := fb(q)
	print_i64(h(8))
	var o Option[[]i64] = Option[[]i64].None
	print_i64(first(o, []i64{5})[0])
	print_i64(okOr(Result[Pair[i64, str], str].Err("e"), Pair[i64, str]{a: 77, b: "x"}).a)
	return 0
}
`, "6139577")
}

func TestCapitalisedLocals(t *testing.T) {
	runsWith(t, `package main
type P struct { X i64 }
func (p P) Get(k i64) i64 { return p.X + k }
func id[T any](x T) T { return x }
func f(Ps []P, Fs []func(i64) i64) i64 { return Ps[0].X + Ps[1].Get(2) + Fs[Ps[0].X](5) }
func main() i64 {
	var Items = []P{P{X: 1}, P{X: 2}}
	Idx := []i64{1, 0}
	Items[1].X = 7
	print_i64(Items[1].X) print_i64(Items[Idx[0]].X) print_i64(Items[Idx[1]].Get(3))
	Fs := []func(i64) i64{func(x i64) i64 { return x }, func(x i64) i64 { return x * 2 }}
	print_i64(f(Items, Fs)) print_i64(Fs[Idx[0]](4)) print_i64(id[i64](9))
	for I, It := range Items { print_i64(Items[I].X + It.X) }
	g := func(Zs []P) i64 { return Zs[0].X }
	print_i64(g(Items))
	if Items[0].X == 1 { print_i64(5) }
	return 0
}
`, "774208921415")
}

func TestResultNextToPackageResult(t *testing.T) {
	runsWith(t, `package main

import "std/result"

type P struct { n i64 }

func mk(x i64) P requires x > 0 ensures result.n > 0 { return P{n: x} }

func g(x i64) Result[i64, str] { return Result[i64, str].Ok(x) }

func main() i64 {
	h := func(x i64) P ensures result.n == x { return P{n: x} }
	print_i64(mk(2).n)
	print_i64(result.UnwrapResultOr(g(4), 1))
	print_i64(h(5).n)
	return 0
}
`, "245")
}

func TestExternNamesOfPackages(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"aion.mod": "module demo\n",
		"a.ao": `package main
import "demo/lib"
import "demo/r"
extern "C" func labs(x i64) i64
extern "C" func strlen(p i64) i64
func main() i64 { print_i64(lib.Abs(-3)) f := lib.Get() print_i64(f(-5)) print_i64(labs(-6)) print_i64(r.Abs(7)) return 0 }
`,
		"lib/l.ao": `package lib
extern "C" func labs(x i64) i64
func Abs(x i64) i64 { return labs(x) }
func Get() func(i64) i64 { return labs }
`,
		"r/r.ao": `package r
extern "C" func labs(x i32) i64
extern "C" func Llabs2(x i64) i64
func Abs(x i32) i64 { return labs(x) }
`,
	})
	out, errOut, code := runAionc(t, dir, "run", "a.ao")
	if code != 0 || out != "3567" {
		t.Fatalf("exit %d, printed %q, want 3567\n%s", code, out, errOut)
	}
}

func TestExternForms(t *testing.T) {
	refusals(t, "package main\n\ntype S struct { n i64 }\n\n", "\n\nfunc main() i64 { return 0 }\n", [][2]string{
		{`extern "C" func labs(x i64) i64`, ""},
		{`extern "Go" func f(x i64) i64`, "E001_PARSE_ERROR"},
		{`extern "C" func (s S) f() i64`, "E001_PARSE_ERROR"},
		{`extern "C" func f[T any](x T) i64`, "E001_PARSE_ERROR"},
	})
}

func TestRefusedBeforeTheCCompiler(t *testing.T) {
	refusals(t, "package main\n\ntype S struct { n i64 }\n\n", "\n\nfunc main() i64 { return 0 }\n", [][2]string{
		{"func f() { var x Ref[i64] = nil }", "a `Ref` points to a struct, and i64 is not one"},
		{"func f(x Ref[[]i64]) {}", "a `Ref` points to a struct, and []i64 is not one"},
		{"func f[T any](x Ref[T]) {}\nfunc g(s Ref[S]) { f(s) }", ""},
		{"func f(o Option[func(i64) i64], g scoped func(i64) i64) i64 {\n\th := o ?? g\n\treturn h(1)\n}", "E105_SCOPED_ESCAPE"},
	})
}

// Messages name types as the source writes them.
func TestMessagesUseWrittenTypes(t *testing.T) {
	const before = `package main

type P[T any] struct { x T }
type L struct { n i64 }

func id[T any](x T) T { return x }
func (l Ref[L]) Put(x i64) {}

func main() i64 {
	`
	refusals(t, before, "\n\treturn 0\n}\n", [][2]string{
		{"var x [][]i64 = 3", "cannot assign i64 to [][]i64"},
		{"var x Map[str, []i64] = 3", "to Map[str, []i64]"},
		{"var x Map[str, Option[P[i64]]] = 3", "to Map[str, Option[P[i64]]]"},
		{"var x Option[func(i64) i64] = 3", "to Option[func(i64) i64]"},
		{"var x Weak[L] = 3", "to Weak[L]"},
		{"x := []i64{1}\n\tx.foo()", `type "[]i64" has no method "foo"`},
		{"x := new(L{n: 1})\n\tx.foo()", `type "Ref[L]" has no method "foo"`},
		{"x := new(L{n: 1})\n\tx.Put(\"a\")", "of Ref[L].Put: cannot assign str"},
		{"x := P[P[i64]]{x: 3}", "field P[P[i64]].x: cannot assign i64 to P[i64]"},
		{"x := id[Ref[L]](3)", "of id[Ref[L]]: cannot assign i64 to Ref[L]"},
	})
}

func TestDeriveJsonFieldLimit(t *testing.T) {
	src := func(n int) string {
		return "package main\n\n@derive(Json)\ntype In struct { a i64 }\n\n@derive(Json)\ntype R struct {\n" +
			strings.Join(repeated("f", n), " In\n") + " In\n}\n\nfunc main() i64 { return 0 }\n"
	}
	if out, code := checkText(t, src(128)); code != 0 {
		t.Errorf("128 fields: %s", out)
	}
	if out, code := checkText(t, src(129)); code == 0 || !strings.Contains(out, "at most 128 fields") {
		t.Errorf("129 fields: exit %d: %s", code, out)
	}
}

func repeated(p string, n int) (out []string) {
	for i := 0; i < n; i++ {
		out = append(out, p+strings.Repeat("a", i+1))
	}
	return out
}

func TestEmitGnoWritesImportedCode(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"aion.mod": "module demo\n",
		"lib/l.ao": `package lib
const Max i64 = 5
const small = 2
enum Mode { On, Off }
type Inner struct { k i64 }
type T struct { N i64 In Inner M Mode } invariant (t) t.N >= 0
type Shape interface { Area() i64 }
type Sq struct { S i64 }
func (s Sq) Area() i64 { return help(s.S) }
func (s Sq) Other() i64 { return 3 }
func help(x i64) i64 { return wrap_mul(x, small) }
func Mk(n i64) T requires n >= 0 { return T{N: n, In: Inner{k: Max}, M: Mode.Off} }
func (t T) Sum() i64 { return wrap_add(t.N, t.In.k) }
func (t mut T) Add(n i64) { if n > 0 && t.N < 1000 && n < 1000 { t.N = t.N + n } }
func Use(s Shape) i64 { return s.Area() }
func Unused(x i64) i64 { print_i64(x) return 1 }
func id[A any](x A) A { return x }
func Id[A any](x A) A { return id(x) }
`,
		"a.ao": `package main
import "demo/lib"
import "std/errors"
func Run(n i64) i64 requires n >= 0 {
	var t = lib.Mk(n)
	t.Add(lib.Max)
	match t.M { On => { return 0 } Off => { } }
	return t.Sum() + lib.Use(lib.Sq{S: 4}) + lib.Id(7)
}
func F(n i64) Result[i64, errors.Error] { if n > 0 { return Result[i64, errors.Error].Ok(n) } return Result[i64, errors.Error].Err(errors.Invalid("bad")) }
func main() i64 { print_i64(Run(2)) return 0 }
`,
	})
	gno, errOut, code := runAionc(t, dir, "emit-gno", "a.ao")
	if code != 0 {
		t.Fatalf("emit-gno: %s", errOut)
	}
	if strings.Contains(gno, "Unused") {
		t.Error("the output holds a function that nothing uses")
	}
	out := writeTree(t, map[string]string{
		"go.mod":  "module x\n\ngo 1.21\n",
		"gno.go":  gno,
		"main.go": "package main\n\nfunc main() { print(Run(2), \" \", F(1).p_Ok, \" \", F(0).p_Err.Msg) }\n",
	})
	cmd := exec.Command("go", "run", ".")
	cmd.Dir, cmd.Env = out, append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off")
	got, err := cmd.CombinedOutput()
	if err != nil || string(got) != "27 1 bad" {
		t.Fatalf("go run: %v, printed %q, want \"27 1 bad\"\n%s", err, got, gno)
	}

	ext := `package main

extern "C" func labs(x i64) i64

func F(x i64) i64 { return labs(x) }

func main() i64 { return 0 }
`
	if err := os.WriteFile(filepath.Join(dir, "a.ao"), []byte(ext), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := runAionc(t, dir, "emit-gno", "a.ao"); code == 0 || !strings.Contains(errOut, "cannot call the C function") {
		t.Errorf("emit-gno of a C function: exit %d: %s", code, errOut)
	}
}

func TestViperNilFunctionValue(t *testing.T) {
	needLiveSilicon(t)
	const src = `package main

func f(b bool) i64 ensures result == 1 {
	var h func(i64) i64 = nil
	if b { h = func(x i64) i64 { return x } }
	if h == nil && b { return 2 }
	return 1
}

func main() i64 { return 0 }
`
	check := func(src string) (string, int) {
		out, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": src}), "check", "--viper", "a.ao")
		return out + errOut, code
	}
	if out, code := check(src); code != 0 {
		t.Errorf("true claim refused: %s", out)
	}
	for _, c := range [][2]string{{"&& b", "&& !b"}, {"h == nil", "h != nil"}} {
		if out, code := check(strings.Replace(src, c[0], c[1], 1)); code == 0 || !strings.Contains(out, "E311_VIPER_FAILED") {
			t.Errorf("false claim with %q: exit %d: %s", c[1], code, out)
		}
	}
}
