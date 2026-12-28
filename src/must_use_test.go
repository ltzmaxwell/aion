package main

import (
	"strings"
	"testing"
)

const mustUseDecls = `package main

import "std/errors"

type Pair struct { N i64 E errors.Error }
type Hold struct { R Result[i64, str] }
enum Mine { Good(i64), Fail(errors.Error) }
enum Fault { Full, Bad(i64) }

func res(n i64) Result[i64, str] {
    if n < 0 { return Result[i64, str].Err("disk full") }
    return Result[i64, str].Ok(n)
}
func e() errors.Error { return errors.Error{Code: 1, Msg: "x", Cause: ""} }
func fault() Fault { return Fault.Full }
func two() (i64, errors.Error) { return 1, errors.Error{Code: 1, Msg: "x", Cause: ""} }
func twor() (i64, Result[i64, str]) { return 1, res(0 - 1) }
func pair() Pair { return Pair{N: 1, E: errors.Error{Code: 1, Msg: "x", Cause: ""}} }
func hold() Hold { return Hold{R: res(0 - 1)} }
func opt() Option[Result[i64, str]] { return Option[Result[i64, str]].Some(res(0 - 1)) }
func oe() Option[errors.Error] { return Option[errors.Error].None }
func many() []Result[i64, str] { return make([]Result[i64, str], 0) }
func mine() Mine { return Mine.Good(1) }
func gen[T](x T) T { return x }
type S struct { N i64 }
func (s S) Save() Result[i64, str] { return res(s.N) }
type Saver interface { Save() Result[i64, str] }
func saver() Saver { return S{N: 0 - 1} }

type Oops struct { N i64 }
func (o Oops) Error() str { return "oops" }
func oops() Oops { return Oops{N: 1} }
func opts() Option[i64] { return Option[i64].Some(1) }
type Bad struct { N i64 }
func (b Ref[Bad]) Error() str { return "bad" }
func bad() Ref[Bad] { return new(Bad{N: 1}) }
type Keep[T] struct { V T }
func keep() Keep[errors.Error] { return Keep[errors.Error]{V: e()} }
func by_name() Map[str, []errors.Error] { return make(Map[str, []errors.Error]) }
func fix(mut r errors.Error) { r = errors.OK() }
func shared() Ref[Pair] { return new(pair()) }
func try_it() Result[i64, str] {
    v := res(1)?
    res(v)?
    return Result[i64, str].Ok(v)
}
`

// An error that a statement ignores, or that a variable holds unread, is refused.
func TestErrorsAreNotDropped(t *testing.T) {
	const dropped, unread = "is dropped", "is never read"
	for _, c := range []struct{ name, want, body string }{
		{"result", dropped, "res(1)"},
		{"closure result", dropped, "f := func() Result[i64, str] { return res(1) }\nf()"},
		{"inside a closure", dropped, "f := func() { res(1) }\nf()"},
		{"method", dropped, "S{N: 1}.Save()"},
		{"interface method", dropped, "saver().Save()"},
		{"interface method of a variable", dropped, "s := saver()\ns.Save()"},
		{"interface method, unread", unread, "r := saver().Save()"},
		{"defer", dropped, "defer S{N: 1}.Save()"},
		{"generic", dropped, "gen(res(1))"},
		{"after ??", dropped, "opt() ?? res(1)"},
		{"variable alone", dropped, "r := res(1)\nr"},
		{"Error", dropped, "e()"},
		{"own error type", dropped, "oops()"},
		{"one of two results", dropped, "two()"},
		{"own error behind a Ref", "(Ref[Bad]) is dropped", "bad()"},
		{"own error behind a Ref, unread", unread, "b := bad()"},
		{"generic type", "(Keep[errors.Error]) is dropped", "keep()"},
		{"map", "(Map[str, []errors.Error]) is dropped", "by_name()"},
		{"field", dropped, "pair()"},
		{"enum case", dropped, "mine()"},
		{"option", dropped, "oe()"},
		{"slice", dropped, "many()"},
		{"unread variable", unread, "r := res(1)"},
		{"unread second result", unread, "n, err := two()\nout.println(i64_to_str(n))"},
		{"unread typed", unread, "var r errors.Error = e()"},
		{"unread only given a new value", unread, "var r errors.Error = e()\nr = e()"},
		{"unread only another r is read", unread, "r := e()\nif true {\n    r := e()\n    out.println(r.Msg)\n}"},
		{"unread match arm hides it", unread, "r := e()\nmatch res(1) { Ok(r) => { out.println(i64_to_str(r)) } Err(_) => {} }"},
		{"unread in a closure", unread, "f := func() { r := e() }\nf()"},
		{"unread in a loop", unread, "var i i64 = 0\nfor i < 2 {\n    r := e()\n    i++\n}"},
		{"unread holds one", unread, "p := pair()"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, errs, code := runAionc(t, mustUseProgram(t, c.body), "check", "main.ao")
			if code == 0 || !strings.Contains(errs, "E319_ERROR_DROPPED") || !strings.Contains(errs, c.want) {
				t.Errorf("exit %d, want %q for\n%s\n%s", code, c.want, c.body, errs)
			}
		})
	}
}

func TestErrorsUsedOrDroppedOnPurpose(t *testing.T) {
	for _, body := range []string{
		"_ = res(1)",
		"_ := res(1)",
		"defer _ = res(1)",
		"n, _ := two()\nout.println(i64_to_str(n))",
		"_, _ = two()",
		"_ = opt() ?? res(1)",
		"fault()",
		"opts()",
		"shared()",
		"x := opts()\n_ = x",
		"r := e()\nif r.IsErr() { out.println(r.Msg) }",
		"r := res(1)\nif true {\n    match r { Ok(_) => {} Err(_) => {} }\n}",
		"r := e()\nf := func() bool { return r.IsErr() }\nif f() { out.println(\"bad\") }",
		"rs := many()\nout.println(i64_to_str(len(rs)))",
		"var r errors.Error = e()\nfix(mut r)",
		"r := e()\nq := r\nout.println(q.Msg)",
		"p := pair()\nwith x := p.E { out.println(x.Msg) }",
		"var r errors.Error = e()\nvar i i64 = 0\nfor i < 2 {\n    if r.IsErr() { out.println(\"bad\") }\n    r = e()\n    i++\n}",
		"x := opt() ?? res(3)\nmatch x { Ok(_) => {} Err(_) => {} }",
		"_ = try_it()",
		"s := saver()\n_ = s.Save()",
		"match saver().Save() { Ok(_) => {} Err(m) => { out.println(m) } }",
	} {
		body := body
		t.Run("", func(t *testing.T) {
			t.Parallel()
			if _, errs, code := runAionc(t, mustUseProgram(t, body), "run", "main.ao"); code != 0 {
				t.Errorf("exit %d for\n%s\n%s", code, body, errs)
			}
		})
	}
}

// A generic function is judged in its own package, with the types that it is used with there.
func TestImportedGenericIsNotJudgedByItsUser(t *testing.T) {
	const lib = `package lib

type Box[T] struct { V T }
func (b Box[T]) Skip() i64 { w := b.V _ = w
    return 1 }
func Each[T, U](xs []T, f func(T) U) i64 {
    var i i64 = 0
    for i < len(xs) {
        f(xs[i])
        i++
    }
    return i
}
`
	dir := writeTree(t, map[string]string{
		"aion.mod":   "module demo\n",
		"lib/lib.ao": lib,
		"main.ao": `package main
import "std/errors"
import "demo/lib"
func main() i64 {
    b := lib.Box[errors.Error]{V: errors.Err("x")}
    n := lib.Each[i64, errors.Error](make([]i64, 3), func(x i64) errors.Error { return errors.Err("x") })
    return n + b.Skip() - 4
}
`,
		"lib/lib_test.ao": `package lib
func test_each() {
    n := Each[i64, Result[i64, str]](make([]i64, 3), func(x i64) Result[i64, str] { return Result[i64, str].Ok(x) })
    assert(n == 3, "n")
}
`,
	})
	if _, errs, code := runAionc(t, dir, "run", "main.ao"); code != 0 {
		t.Errorf("exit %d\n%s", code, errs)
	}
	if out, errs, code := runAionc(t, dir, "test", "lib"); code == 0 || !strings.Contains(out+errs, "E319_ERROR_DROPPED") {
		t.Errorf("exit %d, want E319 for the package itself\n%s%s", code, out, errs)
	}
}

func mustUseProgram(t *testing.T, body string) string {
	return writeTree(t, map[string]string{
		"aion.mod": "module demo\n",
		"main.ao":  mustUseDecls + "\nfunc main(os OS) {\n    out := os.io()\n    out.println(\"start\")\n" + body + "\n}\n",
	})
}
