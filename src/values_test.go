package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const valuesHead = `package main
type Pos struct { x i64 } invariant (p) p.x > 0
type Node struct { v i64 }
type Sh interface { area(k i64) i64 requires k > 3 ensures result > 0 }
type Wide struct { w i64 }
func (s Wide) area(j i64) i64 requires j >= 0 ensures result > 3 { return 4 }
type Slim struct { w i64 }
func (s Slim) area(j i64) i64 requires j > 4 { return 4 }
func r(x i64) i64 requires x > 0 { return x }
func pv(x i64) i64 preserves x < 10 { return x }
func ap(h func(i64) i64, n i64) i64 { return h(n) }
func asks(h func(y i64) i64 requires y > 1, n i64) i64 { if n > 4 { return h(n) } return 0 }
func asksA(h func(b str, a str) i64 requires len(a) < len("a.b")) i64 { return 0 }
func asksB(h func(b str, a str) i64 requires len(b) < len("a.b")) i64 { return 0 }
func gives(h func(y i64) i64 ensures result > 1) i64 { return h(1) }
func use(s Sh, n i64) i64 { if n > 5 { return s.area(n) } return 1 }
`

type valuesCert struct {
	Status      string `json:"status"`
	FullyProven bool   `json:"fully_proven"`
	Obligations []Obligation
	Trust       struct {
		Proven  []string `json:"proven_fns"`
		Runtime []string `json:"runtime_checked_fns"`
		Nothing []string `json:"nothing_stated_fns"`
		Not     []struct {
			Fn string `json:"fn"`
		} `json:"not_shown_to_end"`
		Hidden []struct {
			Fn, Use, Callee, Kind, Claim string
			Line                         int
			Tested                       bool
		} `json:"hidden_promises"`
	} `json:"trust_summary"`
}

// checkValues runs `aionc check` on src and returns the certificate, or the error it printed.
func checkValues(t *testing.T, src string, flags ...string) (c valuesCert, errOut string) {
	t.Helper()
	dir := writeTree(t, map[string]string{"a.ao": src})
	_, errOut, code := runAionc(t, dir, append(append([]string{"check"}, flags...), "--emit-cert", "a.json", "a.ao")...)
	if code != 0 {
		return c, errOut
	}
	b, err := os.ReadFile(filepath.Join(dir, "a.json"))
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		t.Fatal(err)
	}
	return c, ""
}

func TestInlineFunctionsAreJudged(t *testing.T) {
	const proven, open = "proven", "open"
	for _, c := range []struct{ body, want string }{
		{`g := func(y i64) i64 { return r(y) } _ = g(n)`, open},
		{`g := func(y i64) i64 { if y > 0 { return r(y) } return 0 } _ = g(n)`, proven},
		{`if n > 0 { g := func(n i64) i64 { return r(n) } _ = g(0 - 1) }`, open},
		{`if n > 0 { g := func() i64 { return r(n) } _ = g() }`, proven},
		{`_ = ap(func(y i64) i64 { return r(y) }, n)`, open},
		{`defer ap(func(y i64) i64 { return r(y) }, n)`, open},
		{`g := func(y i64) i64 { h := func(z i64) i64 { return r(z) } return h(y) } _ = g(n)`, open},
		{`g := func(y i64) i64 { p := Pos{x: y} return p.x } _ = g(n)`, open},
		{`g := func(p Pos) i64 { return r(p.x) } _ = g(Pos{x: 1})`, proven},
		{`g := func(y i64) i64 ensures result > 0 { return y } _ = g(n)`, open},
		{`g := func(y i64) i64 ensures result > 0 { if y > 0 { return y } return 1 } _ = g(n)`, proven},
		{`g := func(y i64) i64 requires y > 0 { return y } _ = g(n)`, open},
		// A copied variable keeps its value; one that the body writes, or an object, may change.
		{`var m = 5 g := func() i64 { return r(m) } _ = g() m = 0`, proven},
		{`var m = 5 g := func() i64 { let q = r(m) m = m - 5 return q } _ = g()`, open},
		{`var q Ref[Node] = new(Node{v: 5}) g := func() i64 { return r(q.v) } q.v = 0 _ = g()`, open},
		{`g := func(y i64) i64 { proof_assert(y > 0) return y } _ = g(1)`, "E301_CONTRACT_VIOLATION"},
		{`if n > 0 { g := func(n i64) i64 { proof_assert(n > 0) return n } _ = g(1) }`, "E301_CONTRACT_VIOLATION"},
		{`var m = 5 g := func() i64 { proof_assert(m == 5) return m } _ = g() m = 0`, proven},
		{`g := func(y i64) i64 { var i = 0 for i < 3 invariant i <= y { i = i + 1 } return i } _ = g(9)`, "E308_INVARIANT_UNPROVEN"},
		{`g := func(y i64) i64 { var i = 0 for i < 3 invariant i >= 0 { i = i + 1 } return i } _ = g(n)`, proven},
		{`g := func(y i64) i64 { var i = 0 for i < 3 decreases 5 { i = i + 1 } return i } _ = g(n)`, "E315_DECREASES_FALSE"},
		{`g := func(y i64) i64 { var i = 0 for i < y decreases y - i { i = i + 1 } return i } _ = g(n)`, proven},
		{`g := func(y i64) i64 { assert(y > 0) return r(y) } _ = g(n)`, proven}, // a plain assert is a test of the running program
	} {
		src := valuesHead + "func f(n i64) i64 ensures result == 1 { " + c.body + " return 1 }\nfunc main() i64 { return 0 }\n"
		got, errOut := checkValues(t, src)
		have := open
		switch {
		case errOut != "":
			have = errOut
		case slices.Contains(got.Trust.Proven, "f"):
			have = proven
		case !slices.Contains(got.Trust.Runtime, "f") || got.FullyProven:
			have = fmt.Sprintf("%+v", got)
		}
		if have != c.want && !strings.Contains(have, c.want+"]") {
			t.Errorf("%s\n got %s\nwant %s", c.body, have, c.want)
		}
	}
}

func TestPromisesHiddenByValues(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`g := r _ = g(n)`, "f value r requires x > 0 true"},
		{`_ = ap(r, n)`, "f value r requires x > 0 true"},
		{`_ = ap(pv, n)`, "f value pv requires x < 10 false"},
		{`g := func() i64 { h := r return h(0) } _ = g()`, "f value r requires x > 0 true"},
		{`g := func(y i64) i64 requires y > 0 { return y } _ = g(n)`, "f value an inline function requires y > 0 false"},
		{`var s Sh = Slim{w: 1} _ = use(s, n)`, "f value Slim.area requires j > 4 true, f value Slim.area ensures result > 0 false"},
		{`var ss []Sh = make([]Sh, 0) push(mut ss, Slim{w: 1})`, "f value Slim.area requires j > 4 true, f value Slim.area ensures result > 0 false"},
		{`var s Sh = Wide{w: 1} _ = s.area(n)`, "f call Sh.area requires k > 3 false"},
		{`_ = gives(r)`, "f value r requires x > 0 true, f value r ensures result > 1 false"},
		{`h := func(y i64) i64 requires y > 1 { return y } _ = asks(h, n)`, "f value an inline function requires y > 1 false"},
		{`_ = asksA(func(a str, b str) i64 requires len(a) < len("a.b") { return 1 })`, `f value an inline function requires len(a) < len("a.b") false`},
		// What both sides state, or what follows from it, is not open.
		{`var s Sh = Wide{w: 1} _ = use(s, n)`, ""},
		{`_ = asks(r, n)`, ""},
		{`_ = asksB(func(a str, b str) i64 requires len(a) < len("a.b") { return 1 })`, ""},
		{`_ = asks(func(z i64) i64 requires z > 1 { return z }, n)`, ""},
	} {
		src := valuesHead + "func f(n i64) i64 ensures result == 1 { " + c.body + " return 1 }\nfunc main() i64 { return 0 }\n"
		got, errOut := checkValues(t, src)
		var have []string
		for _, h := range got.Trust.Hidden {
			have = append(have, fmt.Sprintf("%s %s %s %s %s %t", h.Fn, h.Use, h.Callee, h.Kind, h.Claim, h.Tested))
		}
		if s := strings.Join(have, ", "); errOut != "" || s != c.want {
			t.Errorf("%s\n got %s%s\nwant %s", c.body, s, errOut, c.want)
		}
		if slices.Contains(got.Trust.Proven, "f") != (c.want == "") || got.FullyProven {
			t.Errorf("%s: proven %v, fully proven %t", c.body, got.Trust.Proven, got.FullyProven)
		}
	}
}

func TestGhostCodeIsListed(t *testing.T) {
	c, errOut := checkValues(t, `package main
ghost func twice(x i64) i64 { return x + x }
func f(x i64) i64 requires x < 100 && x > 0 - 100 ensures result == x {
    ghost { proof_assert(twice(x) == 7) }
    return x
}
func main() i64 { return 0 }
`)
	open := 0
	for _, o := range c.Obligations {
		if o.Fn == "f" && o.Kind == "assert" && o.Status == "tier2_pending" {
			open++
		}
	}
	if errOut != "" || open != 1 || slices.Contains(c.Trust.Proven, "f") {
		t.Errorf("%s%+v", errOut, c)
	}
}

func TestGenericFunctionsInCertificates(t *testing.T) {
	c, errOut := checkValues(t, `package main
func used[T](x T, n i64) i64 ensures result == n { for true { } return n }
func unused[T](x T) i64 ensures result == 1 { return 2 }
func main() i64 { return used(1, 2) }
`)
	var ends []string
	for _, u := range c.Trust.Not {
		ends = append(ends, u.Fn)
	}
	if errOut != "" || !slices.Equal(ends, []string{"main", "unused", "used__i64"}) && !slices.Equal(ends, []string{"unused", "main", "used__i64"}) {
		t.Errorf("not shown to end: %v %s", ends, errOut)
	}
	all := append(append([]string{}, c.Trust.Runtime...), c.Trust.Nothing...)
	if slices.Contains(all, "used") || !slices.Contains(c.Trust.Runtime, "unused") || slices.Contains(c.Trust.Nothing, "unused") {
		t.Errorf("%+v", c.Trust)
	}
}

// No check in an inline function is removed: not for its `requires`, which nobody tests, and not
// for what holds at one call of it. The one that goes is in main.
func TestChecksInInlineFunctionsStay(t *testing.T) {
	const src = `package main
func f() i64 ensures result == 1 {
    g := func(y i64) i64 requires y < 10 { return y + 1 }
    _ = g(1)
    return 1
}
func main() i64 { return f() - 1 }
`
	dir := writeTree(t, map[string]string{"a.ao": src})
	for _, flags := range [][]string{nil, {"--viper", "--viper-opt"}} {
		if flags != nil {
			needLiveSilicon(t)
		}
		_, errOut, code := runAionc(t, dir, append(append([]string{"run", "--report-elided"}, flags...), "a.ao")...)
		if code != 0 || !strings.Contains(errOut, "overflow=1/2") {
			t.Errorf("%v: exit %d: %s", flags, code, errOut)
		}
	}
}

func TestViperAsksForRequiresOfInlineFunction(t *testing.T) {
	needLiveSilicon(t)
	for body, ok := range map[string]bool{
		`_ = g(n)`:              false,
		`if n > 3 { _ = g(n) }`: true,
	} {
		_, errOut := checkValues(t, "package main\nfunc f(n i64) i64 ensures result == 1 { g := func(y i64) i64 requires y > 3 { return y } "+
			body+" return 1 }\nfunc main() i64 { return f(0 - 4) }\n", "--viper")
		if ok && errOut != "" || !ok && !strings.Contains(errOut, "E311_VIPER_FAILED") {
			t.Errorf("%s: %s", body, errOut)
		}
	}
}
