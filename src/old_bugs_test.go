package main

import (
	"fmt"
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
type Cell struct { N i64 }
func (c Ref[Cell]) Area() i64 { return 2 }
func (c Cell) Fill(mut xs []i64) { push(mut xs, c.N) }
func NewCell() Ref[Cell] { return new(Cell{N: 3}) }
func Calls() i64 { var h = Sq{S: 2} var xs = []i64{} Cell{N: 7}.Fill(mut xs) return wrap_add(h.Area(), len(xs)) }
func Nil() i64 { var r Ref[Sq] = nil return r.Area() }
`,
		"a.ao": `package main
import "demo/lib"
import "std/errors"
extern "C" func labs(x i64) i64
type E enum { A(i64), B }
func (e E) V() i64 { match e { A(c) => { return c } B => { return 0 } } }
func Calls() i64 { e := E.A(4) return lib.Calls() * 100 + lib.Use(lib.NewCell()) * 10 + e.V() }
func Nil() i64 { return lib.Nil() }
func Run(n i64) i64 requires n >= 0 {
	var t = lib.Mk(n)
	t.Add(lib.Max)
	match t.M { On => { return 0 } Off => { } }
	return t.Sum() + lib.Use(lib.Sq{S: 4}) + lib.Id(7)
}
func F(n i64) Result[i64, errors.Error] { if n > 0 { return Result[i64, errors.Error].Ok(n) } return Result[i64, errors.Error].Err(errors.Invalid("bad")) }
func main() i64 { print_i64(labs(Run(2))) return 0 }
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
		"main.go": "package main\n\nfunc main() { print(Run(2), \" \", F(1).p_Ok, \" \", F(0).p_Err.Msg, \" \", Calls())\n\tdefer func() { print(\" \", recover().(string)) }()\n\tNil()\n}\n",
	})
	cmd := exec.Command("go", "run", ".")
	cmd.Dir, cmd.Env = out, append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off")
	const want = "27 1 bad 524 nil Ref[T] dereference"
	got, err := cmd.CombinedOutput()
	if err != nil || string(got) != want {
		t.Fatalf("go run: %v, printed %q, want %q\n%s", err, got, want, gno)
	}

	ext := `package main

extern "C" func labs(x i64) i64

func F(x i64) i64 { return labs(x) }

func main() i64 { return 0 }
`
	if err := os.WriteFile(filepath.Join(dir, "a.ao"), []byte(ext), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := runAionc(t, dir, "emit-gno", "a.ao"); code == 0 || !strings.Contains(errOut, "C function \"labs\" has no Gno equivalent") {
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

// What a prover accepts must hold at run time, also with nil and with imported names.
func TestNilAndNamesGiveNoFalseProof(t *testing.T) {
	needLiveSilicon(t)
	for _, src := range []string{
		`func F(xs []i64) i64 ensures xs == nil || result == 1 { if len(xs) == 0 { return 2 } return 1 }`,
		`func F() []i64 ensures result == nil { var xs = []i64{1, 2} return xs[1:1] }`,
		`func F() Map[str, i64] ensures result == nil { return make(Map[str, i64]) }`,
	} {
		dir := writeTree(t, map[string]string{"a.ao": "package main\n" + src + "\nfunc main() i64 { return 0 }\n"})
		if out, _, code := runAionc(t, dir, "check", "--viper", "a.ao"); code == 0 {
			t.Errorf("a false claim passes: %s\n%s", src, out)
		}
	}
	dir := writeTree(t, map[string]string{
		"aion.mod": "module demo\n",
		"lib/l.ao": "package lib\nfunc Abs(x i64) i64 { return 0 - 1 }\n",
		"a.ao": `package main
import "demo/lib"
func Abs_in_lib(x i64) i64 ensures result >= 0 { return 3 }
func F(x i64) i64 ensures result >= 0 { return lib.Abs(x) }
func main() i64 { return Abs_in_lib(0) - 3 }
`,
	})
	cert := b4ProveDir(t, filepath.Join(dir, "lib"), nil, filepath.Join(dir, "lib.json"))
	u, d, err := loadUnit(filepath.Join(dir, "a.ao"), []string{cert})
	if err != nil || d != nil {
		t.Fatal(err, d)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatal(d.Message)
	}
	if out, err := emitGnoWithOptions(u.File, GnoEmitOptions{ForVerify: true}); err == nil && !strings.Contains(out, "return lib.Abs(x)") {
		t.Errorf("the prover sees another function than lib.Abs:\n%s", out)
	}
	if out, _, code := runAionc(t, dir, "emit-gno", "a.ao"); code != 0 || strings.Count(out, "func Abs_in_lib(") != 1 {
		t.Errorf("two functions of one name:\n%s", out)
	}
}

func TestNilFunctionForThread(t *testing.T) {
	const src = `package main
func main() i64 {
	var f func() i64 = nil
	t := thread_spawn(f)
	return thread_join(t)
}
`
	if out, err := runAioncProg(t, toolsAionc(t), nil, src); err == nil || !strings.Contains(out, "nil function value call") {
		t.Errorf("err %v, output %q", err, out)
	}
}

func TestLocalNamedLikeItsGenericType(t *testing.T) {
	runsWith(t, `package main
type box[T any] struct { v T }
type S struct { N i64 }
func f(box box[i64]) i64 { b := box[i64]{v: 2} return b.v + box.v }
func main() i64 {
	box := box[i64]{v: 1}
	b2 := box[i64]{v: 2}
	print_i64(box.v + b2.v)
	print_i64(f(b2))
	print_i64(un(mk()).N)
	return 0
}
func un[T any](b box[T]) T { return b.v }
func mk() box[S] { return box[S]{v: S{N: 5}} }
`, "345")
}

// The rules written for gnoprove say that no slice, map or Ref is nil; only a `requires` may use that.
func TestGnoproveAssumesNoNil(t *testing.T) {
	if findGnoproveBinary("") == "" {
		t.Skip("no gnoprove here")
	}
	const head = "package main\ntype L struct { n i64 }\nfunc main() i64 { return 0 }\n" +
		"func one(l Ref[L]) i64 requires !is_nil(l) ensures result == l.n { return l.n }\n"
	for _, c := range []struct {
		src  string
		want bool
	}{
		{"func f(xs []i64) i64 ensures result == 1 { ys := xs if ys == nil { return 2 } return 1 }", false},
		{"func f(xs Map[i64, i64]) i64 ensures result == 1 { if xs == nil { return 2 } return 1 }", false},
		{"func f(l Ref[L]) i64 ensures result == 1 { if is_nil(l) { return 2 } return 1 }", false},
		{"func f(l Ref[L]) i64 ensures result == 1 { var z Ref[L] = nil if l == z { return 2 } return 1 }", false},
		{"func f(xs []i64) []i64 ensures result != nil { return xs }", false},
		{"func f(l Ref[L]) i64 ensures result == 1 { x := one(l) return 1 }", false},
		{"func f(l Ref[L], m Ref[L]) i64 requires !is_nil(l) ensures result == 1 { if true { l := m if l == nil { return 2 } } return 1 }", false},
		{"func f(l Ref[L]) i64 ensures result >= 0 { if l == nil { return 0 } if l.n > 0 { return l.n } return 1 }", true},
		{"func f(l Ref[L]) i64 requires !is_nil(l) ensures result == l.n { if is_nil(l) { return 0 } return one(l) }", true},
		{"func f() i64 ensures result == 4 { l := new(L{n: 4}) return one(l) }", true},
	} {
		dir := writeTree(t, map[string]string{"a.ao": head + c.src + "\n"})
		if out, errs, code := runAionc(t, dir, "check", "--gnoprove", "a.ao"); (code == 0) != c.want {
			t.Errorf("accepted: %v, want %v: %s\n%s%s", code == 0, c.want, c.src, out, errs)
		}
	}
}

// An early return comes before a `defer` whose variables do not exist yet.
func TestViperReturnBeforeDefer(t *testing.T) {
	needLiveSilicon(t)
	for _, c := range []struct {
		src  string
		want bool
	}{
		{"func f(mut q []i64, c bool) i64 requires len(q) == 3 ensures len(q) == 3 && (c || q[2] == 7) { if c { return 1 } var k i64 = 7 defer q[2] = k return 2 }", true},
		{"func f(mut q []i64, c bool) i64 requires len(q) == 3 ensures len(q) == 3 && q[2] == 7 { if c { return 1 } var k i64 = 7 defer q[2] = k return 2 }", false},
		{"func f(mut q []i64) i64 ensures result == 1 { return 1 var k i64 = 0 defer q[2] = q[k] }", true},
		{"func f(mut q []i64, k i64, c bool) i64 requires len(q) == 3 ensures len(q) == 3 && q[0] == k { defer q[0] = k if c { k := 9 return k } j := 5 defer q[0] = j return 1 }", true},
		{"func f(mut q []i64, k i64, c bool) i64 requires len(q) == 3 ensures len(q) == 3 && q[0] == 9 { defer q[0] = k if c { k := 9 return k } return 1 }", false},
		{"func f(mut q []i64, c bool) i64 requires len(q) == 3 ensures len(q) == 3 && (!c || q[0] == 4) { a := 4 if c { defer q[0] = a } if len(q) == 3 { return 1 } b := 5 defer q[0] = b return 2 }", true},
	} {
		dir := writeTree(t, map[string]string{"a.ao": "package main\n" + c.src + "\nfunc main() i64 { return 0 }\n"})
		if out, errs, code := runAionc(t, dir, "check", "--viper", "a.ao"); (code == 0) != c.want {
			t.Errorf("accepted: %v, want %v: %s\n%s%s", code == 0, c.want, c.src, out, errs)
		}
	}
}

// `ensures` is judged after the defers have run, in the Go output too.
func TestGnoEnsuresAfterDefers(t *testing.T) {
	t.Parallel()
	src := `package main
func early(mut q []i64, c bool) i64 requires len(q) == 1 ensures len(q) == 1 && (c || q[0] == 7) {
    if c { return 1 }
    defer q[0] = 7
    return 2
}
func broken(mut q []i64) i64 requires len(q) == 1 ensures len(q) == 1 && q[0] == 0 {
    defer q[0] = 7
    return q[0]
}
func two(mut q []i64) (i64, bool) requires len(q) == 1 ensures len(q) == 1 && q[0] == old(q[0]) + 1 && r0 == old(q[0]) && r1 {
    defer q[0] = q[0] + 1
    return q[0], true
}
func pass(mut q []i64) (i64, bool) requires len(q) == 1 ensures len(q) == 1 && q[0] == 9 {
    defer q[0] = 9
    return two(mut q)
}
func none(mut q []i64, c bool) requires len(q) == 1 ensures len(q) == 1 && (!c || q[0] == 5) {
    if c { defer q[0] = 5 }
    if len(q) == 1 { return }
    q[0] = 4
}
func loop(mut q []i64) requires len(q) == 1 ensures len(q) == 1 && q[0] == 3 {
    for i := range []i64{4, 5, 6} { defer q[0] = q[0] + 1 }
    q[0] = 0
}
func prog(k i64) i64 {
    var q = []i64{0}
    if k == 0 { r := early(mut q, true) return r * 10 + q[0] }
    if k == 1 { r := early(mut q, false) return r * 10 + q[0] }
    if k == 2 { r := broken(mut q) return r * 10 + q[0] }
    if k == 3 { a, b := two(mut q) if b { return a * 10 + q[0] } }
    if k == 4 { a, b := pass(mut q) if b { return a * 10 + q[0] } }
    if k == 5 { none(mut q, true) }
    if k == 6 { none(mut q, false) }
    if k == 7 { loop(mut q) }
    return q[0]
}
`
	want := []string{"10", "27", "postcondition failed", "1", "9", "5", "0", "3"}
	body := ""
	for k := range want {
		body += fmt.Sprintf("\ttry(func() { fmt.Print(prog(%d)) })\n", k)
	}
	got, err := runGnoRules(t, src, body)
	if err != nil {
		t.Fatal(err)
	}
	for k, w := range want {
		main := src + fmt.Sprintf("func main() i64 { print_i64(prog(%d)) return 0 }\n", k)
		out, _ := runAioncProg(t, toolsAionc(t), nil, main)
		if k >= len(got) || got[k] != w+" => <nil>" && got[k] != " => "+w || !strings.Contains(out, w) {
			t.Errorf("prog(%d): want %q\ngo: %q\naion: %s", k, w, got, out)
		}
	}
}
