package main

import (
	"strings"
	"testing"
)

// Built-in types, `?`, `??` and @derive in programs of several packages.
func TestTryAndDeriveAcrossPackages(t *testing.T) {
	for _, c := range []struct {
		name, want string
		files      map[string]string
	}{
		{"built-in type hidden in make", "E312_TYPE_NAME_CLASH", map[string]string{
			"lib/lib.ao": `package lib

func F(n i64) i64
    ensures result == 1
{
    xs := make([]Option[i64], 1)
    var r i64 = 2
    match xs[0] {
        None => { r = 1 }
        Some(_) => { r = 1 }
    }
    return r
}
`,
			"main.ao": `package main

import "lib"

enum Option[T] { Third, None, Some(T) }

func main(os OS) {
    out := os.io()
    r := lib.F(3)
    proof_assert(r == 1)
    var a []i64 = make([]i64, 2)
    out.println(i64_to_str(r) + " " + i64_to_str(a[r]))
}
`,
		}},
		{"own plain type", "E312_TYPE_NAME_CLASH", map[string]string{
			"lib/lib.ao": `package lib



func F() i64 {
    xs := make([]Option[i64], 3)
    return len(xs)
}
`,
			"main.ao": `package main

import "lib"

type Option struct { N i64 }

func main(os OS) {
    out := os.io()
    out.println(i64_to_str(lib.F()))
}
`,
		}},
		{"folder that looks like std/result", "1002", map[string]string{
			"lib/lib.ao": `package lib

func F() i64 {
    xs := make([]Option[i64], 1)
    match xs[0] {
        None => { return 1 }
        Some(_) => { return 100 }
    }
    return 0
}
`,
			"main.ao": `package main

import "lib"
import "stdlib/result"

func main(os OS) {
    out := os.io()
    out.println(i64_to_str(lib.F() * 1000 + result.Two()))
}
`,
			"stdlib/result/result.ao": `package result

enum Option[T] { Some(T), None }

func Two() i64 { return 2 }
`,
		}},
		{"?? in a library", "3", map[string]string{
			"lib/lib.ao": `package lib

func F(n i64) i64 {
    o := Option[i64].Some(n)
    return o ?? 4
}
`,
			"main.ao": `package main

import "lib"

func main(os OS) {
    out := os.io()
    out.println(i64_to_str(lib.F(3)))
}
`,
		}},
		{"?? in a generic function", "5", map[string]string{
			"main.ao": `package main

func Or[T](x Option[T], d T) T { return x ?? d }

func main(os OS) {
    out := os.io()
    out.println(i64_to_str(Or(Option[i64].None, 5)))
}
`,
		}},
		{"library type with a private field", "4", map[string]string{
			"lib/lib.ao": `package lib

type P struct {
    X i64
    y i64
}

func New() P { return P{X: 4, y: 7} }
func Opt() Option[P] { return Option[P].Some(New()) }
`,
			"main.ao": `package main

import "lib"

func main(os OS) {
    out := os.io()
    q := lib.Opt() ?? lib.New()
    out.println(i64_to_str(q.X))
}
`,
		}},
		{"defer after ?", "2\n2", map[string]string{
			"main.ao": `package main

func get() Option[[]i64] { return Option[[]i64].Some(make([]i64, 2)) }
func f(out IO) Option[i64] {
    a := get()?
    defer out.println(i64_to_str(len(a)))
    return Option[i64].Some(len(a))
}
func main(os OS) {
    out := os.io()
    out.println(i64_to_str(f(out) ?? 7))
}
`,
		}},
		{"derive on a private field", "hi", map[string]string{
			"lib/lib.ao": `package lib

@derive(Debug)
type P struct {
    x i64
}

func New() P { return P{x: 1} }
`,
			"main.ao": `package main

import "lib"

func main(os OS) {
    out := os.io()
    p := lib.New() _ = p
    out.println("hi")
}
`,
		}},
		{"derived method of a library", "P{X: 3}", map[string]string{
			"lib/lib.ao": `package lib

@derive(Json, Debug)
type P struct { X i64 }
`,
			"main.ao": `package main

import "lib"

func main(os OS) {
    out := os.io()
    out.println(lib.P{X: 3}.debug())
}
`,
		}},
		{"derived function of a library", "1", map[string]string{
			"lib/lib.ao": `package lib

@derive(Json)
type P struct { X i64 }
`,
			"main.ao": `package main

import "lib"

func main(os OS) {
    out := os.io()
    match lib.P_from_json("{\"X\":1}") {
        Ok(p) => { out.println(i64_to_str(p.X)) }
        Err(e) => { out.println(e) }
    }
}
`,
		}},
		{"library uses its own derived function", "5", map[string]string{
			"lib/lib.ao": `package lib

@derive(Json, Debug)
type P struct {
    X i64
}

func Parse(s str) i64 {
    match P_from_json(s) {
        Ok(p) => { return p.X }
        Err(_) => { return 0 - 1 }
    }
}
`,
			"main.ao": `package main

import "lib"

func main(os OS) {
    out := os.io()
    out.println(i64_to_str(lib.Parse("{\"X\":5}")))
}
`,
		}},
		{"names in derived text", "P{A: Box{V: 4}}\n{\"A\":{\"V\":4}}\nP{A: Box{V: 4}}\nexpected '{' for json object Box", map[string]string{
			"a/a.ao": `package a

@derive(Json, Debug)
type Box[T] struct {
    V T
}

func Mk(x i64) Box[i64] { return Box[i64]{V: x} }
`,
			"main.ao": `package main

import "a"

@derive(Json, Debug)
type P struct {
    A a.Box[i64]
}

func main(os OS) {
    out := os.io()
    p := P{A: a.Mk(4)}
    out.println(p.debug())
    j := p.to_json()
    out.println(j)
    match P_from_json(j) {
        Ok(q) => { out.println(q.debug()) }
        Err(e) => { out.println(e) }
    }
    match P_from_json("{\"A\":3}") {
        Ok(q) => { out.println(q.debug()) }
        Err(e) => { out.println(e) }
    }
}
`,
		}},
		{"Option of an Option in Json", "E200_TYPE_ERROR", map[string]string{
			"main.ao": `package main

@derive(Json, Debug)
type P struct { 
    B Option[Option[i64]]
}
func main(os OS) {
    out := os.io()
    p := P{B: Option[Option[i64]].Some(Option[i64].None)}
    out.println(p.debug())
    out.println(p.to_json())
    match P_from_json(p.to_json()) {
        Ok(q) => { out.println(q.debug()) }
        Err(e) => { out.println(e) }
    }
}
`,
		}},
		{"own private debug", "E316_PRIVATE_NAME", map[string]string{"main.ao": `package main

import "lib"

func main(os OS) { out := os.io() 
 out.println(lib.Hand{X: 1}.debug()) }
`, "lib/lib.ao": deriveLib, "deep/deep.ao": deriveDeep}},
		{"derived method of a private type", "E316_PRIVATE_NAME", map[string]string{"main.ao": `package main

import "lib"

func main(os OS) { out := os.io() 
 out.println(lib.Hid().debug()) }
`, "lib/lib.ao": deriveLib, "deep/deep.ao": deriveDeep}},
		{"derived function of a private type", "E316_PRIVATE_NAME", map[string]string{"main.ao": `package main

import "lib"

func main(os OS) { out := os.io() 
 match lib.hid_from_json("{}") { Ok(_) => {} Err(e) => { out.println(e) } } }
`, "lib/lib.ao": deriveLib, "deep/deep.ao": deriveDeep}},
		{"own Result next to derive", "E312_TYPE_NAME_CLASH", map[string]string{"main.ao": `package main

enum Result { A, B }

@derive(Json, Debug)
type P struct { X i64 }

func main(os OS) { out := os.io() 
 out.println(P{X: 1}.debug()) }
`, "lib/lib.ao": deriveLib, "deep/deep.ao": deriveDeep}},
		{"defer after ? without an empty value", "2\n1\n7", map[string]string{"main.ao": `package main

import "deep"

func g(ok bool) Option[deep.Even] {
  if !ok { return Option[deep.Even].None }
  return Option[deep.Even].Some(deep.Even{N: 2})
}
func f(out IO, ok bool) Option[i64] {
  a := g(ok)?
  defer out.println(i64_to_str(a.N))
  return Option[i64].Some(1)
}
func main(os OS) { out := os.io() 
 out.println(i64_to_str(f(out, true) ?? 7))
 out.println(i64_to_str(f(out, false) ?? 7)) }
`, "lib/lib.ao": deriveLib, "deep/deep.ao": deriveDeep}},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.files["aion.mod"] = "module demo\n"
			out, errs, code := runAionc(t, writeTree(t, c.files), "run", "main.ao")
			if strings.TrimSpace(out) != c.want && !(code != 0 && strings.Contains(errs, c.want)) {
				t.Errorf("exit %d, want %s\n%s%s", code, c.want, out, errs)
			}
		})
	}
}

func TestTryAndDeriveAcrossPackagesNoLeaks(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{"aion.mod": "module demo\n", "lib/lib.ao": deriveLib, "deep/deep.ao": deriveDeep, "main_test.ao": deriveUser})
	out, errs, code := runAionc(t, dir, "test", "main_test.ao")
	if code != 0 || !strings.Contains(out+errs, "0 leaks") {
		t.Errorf("exit %d\n%s%s", code, out, errs)
	}
}

func TestFmtKeepsTryOperators(t *testing.T) {
	const src = "func a() {\n    x := o?-1\n    y := o??-1\n    z := (o??1)+2\n    q := p? ?\n    r := s?[0]\n}\n"
	const want = "func a() {\n    x := o? - 1\n    y := o ?? -1\n    z := (o ?? 1) + 2\n    q := p? ?\n    r := s?[0]\n}\n"
	if got, d := formatAionSource("a.ao", src); d != nil || got != want {
		t.Errorf("%v, got\n%s", d, got)
	}
}

func TestExpandRefusesWhatItCannotWrite(t *testing.T) {
	for want, src := range map[string]string{
		"for the generic type": "package main\n\n@derive(Debug)\ntype Box[T] struct { V T }\n",
		"reads this file only": "package main\n\nimport \"lib\"\n\n@derive(Debug)\ntype W struct { A lib.P }\n",
	} {
		_, errs, code := runAionc(t, writeTree(t, map[string]string{"main.ao": src}), "expand", "main.ao")
		if code == 0 || !strings.Contains(errs, want) {
			t.Errorf("exit %d, want %q\n%s", code, want, errs)
		}
	}
}

const deriveDeep = `package deep

enum Fault { Low(i64), High }

type Even struct { N i64 }
    invariant(s) s.N % 2 == 0

func Num(n i64) Result[i64, Fault] {
    if n < 0 { return Result[i64, Fault].Err(Fault.Low(n)) }
    return Result[i64, Fault].Ok(n)
}
`

const deriveLib = `package lib

import "../deep"

@derive(Json, Debug)
type P struct { X i64 y str }

@derive(Json, Debug)
type hid struct { X i64 }

type Hand struct { X i64 }

func (h Hand) debug() str { return "hand" }

func New() P { return P{X: 4, y: "k"} }
func Hid() hid { return hid{X: 1} }

func Sum(a i64, b i64) Result[i64, deep.Fault] {
    x := deep.Num(a)?
    f := func(k i64) i64 { return Option[i64].Some(k) ?? 0 }
    y := deep.Num(b)?
    return Result[i64, deep.Fault].Ok(x + f(y))
}

func Parts(ok bool) Option[[]str] {
    if !ok { return Option[[]str].None }
    var xs []str = make([]str, 2)
    xs[0] = "a" + i64_to_str(1)
    return Option[[]str].Some(xs)
}

func First(ok bool) Option[str] {
    xs := Parts(ok)?
    return Option[str].Some(xs[0])
}

func Or[T](x Option[T], d T) T { return x ?? d }
`

const deriveUser = `package main

import "lib"
import "deep"
import "std/testing"

@derive(Json, Debug)
type W struct { A lib.P B Option[lib.P] }

func total(a i64) Result[i64, deep.Fault] {
    return Result[i64, deep.Fault].Ok(lib.Sum(a, 2)? + lib.Sum(1, 1)? - 1)
}

func later(ok bool, mut log i64) Option[i64] {
    xs := lib.Parts(ok)?
    ys := lib.Parts(false) ?? xs
    defer note(len(ys), mut log)
    return Option[i64].Some(len(xs))
}

func note(n i64, mut log i64) { log = log + n }

func test_all() {
    match total(3) { Ok(v) => { assert(v == 6, "sum") } Err(_) => { assert(false, "err") } }
    match total(0 - 3) { Ok(_) => { assert(false, "ok") } Err(e) => { match e { Low(n) => { assert(n == 0 - 3, "low") } High => { assert(false, "high") } } } }
    var log i64 = 0
    assert((later(true, mut log) ?? 9) == 2, "later")
    assert((later(false, mut log) ?? 9) == 9, "later none")
    assert(log == 2, "log")
    assert((lib.First(true) ?? "z") == "a1", "first")
    assert(lib.Or(lib.First(false), "q") == "q", "or")
    w := W{A: lib.New(), B: Option[lib.P].Some(lib.New())}
    j := w.to_json()
    match W_from_json(j) { Ok(q) => { assert(q.debug() == w.debug(), "round") } Err(e) => { assert(false, e) } }
    assert(w.debug() == "W{A: P{X: 4, y: \"k\"}, B: Some(P{X: 4, y: \"k\"})}", w.debug())
}
`
