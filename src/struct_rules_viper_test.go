package main

import (
	"strings"
	"testing"
)

const viperRuleHead = `package main

type A struct { x i64 } invariant (a) a.x >= 0
type P struct {
    lo i64
    hi i64
} invariant (p) p.lo <= p.hi
type B struct {
    xs []i64
    n i64
} invariant (b) len(b.xs) <= b.n
type Pos struct { x i64 } invariant (p) p.x > 0
func take(a A) i64 { return a.x }
func spoil(mut v i64) { v = 0 - 5 }
`

// verifyRules gives the emitted model and Viper's verdict, "" without a live solver.
func verifyRules(t *testing.T, src string) (vpr, verdict string) {
	t.Helper()
	f, d := parseFile("rules.ao", src)
	if d == nil {
		d = checkFile(f)
	}
	if d != nil {
		t.Fatal(d.Message)
	}
	out, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true, ForVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	if !hasLiveNativeSilicon(t) {
		return out.Source, ""
	}
	cfg := defaultViperConfig()
	cfg.Enabled = true
	_, info, _, diag := runViperVerify(f, cfg)
	if info == nil {
		t.Fatalf("no verdict: %+v", diag)
	}
	if diag != nil {
		return out.Source, diag.Message
	}
	return out.Source, info.Verdict
}

// Viper asks for a struct's rule where the program tests it, and nowhere between two field writes.
func TestStructRulesInViper(t *testing.T) {
	vpr, verdict := verifyRules(t, viperRuleHead+`
func shift(mut p P)
    requires p.lo <= 100
{
    p.lo = p.lo + 10
    p.hi = p.lo + 20
}
func last(mut a A) {
    defer a.x = 7
    a.x = 0 - 1
}
func lend(mut xs []A)
    requires len(xs) == 1
{
    with mut e := xs[0] {
        e.x = 0 - 1
        e.x = 4
    }
}
func main() i64 {
    var p P = P{lo: 1, hi: 2}
    shift(mut p)
    var a A = A{x: 3}
    last(mut a)
    var r Ref[P] = new(P{lo: 1, hi: 8})
    r.lo = 10
    r.hi = 12
    var xs []A = make([]A, 1)
    lend(mut xs)
    return take(a) * 0
}
`)
	if verdict != "" && verdict != "verified" {
		t.Errorf("rules are kept, got %s\n%s", verdict, vpr)
	}
	for _, c := range []struct{ name, body string }{
		{"passed", `func main() i64 {
    var a A = A{x: 1}
    a.x = str_to_i64("5")
    return take(a) * 0
}`},
		{"zero_made", `func f(n i64) i64
    requires n >= 1 && n <= 5
{
    xs := make([]Pos, n)
    return len(xs)
}`},
		{"exit", `func f(mut a A, v i64) { a.x = v }`},
		{"lent_exit", `func f(mut xs []A, v i64) i64
    requires len(xs) == 1
{
    with mut e := xs[0] {
        e.x = v
        if v < 3 { return 1 }
        e.x = 4
    }
    return 0
}`},
		{"lent_element", `func f(mut xs []A)
    requires len(xs) == 1
{
    spoil(mut xs[0].x)
}`},
		{"pushed_around", `func f(mut bs []B)
    requires len(bs) == 1
{
    push(mut bs[0].xs, 1)
}`},
		{"ref_run", `func f(v i64) {
    var r Ref[P] = new(P{lo: 1, hi: 8})
    r.lo = v
}`},
		{"closure", `func main() i64 {
    var a A = A{x: 1}
    var f scoped func() i64 = func() i64 {
        a.x = 0 - 1
        return 0
    }
    _ = f()
    return take(a)
}`},
	} {
		vpr, verdict := verifyRules(t, viperRuleHead+c.body+"\n")
		if verdict != "" && !strings.Contains(verdict, "__aion_inv_") {
			t.Errorf("%s: want a broken rule, got %s\n%s", c.name, verdict, vpr)
		}
	}
}
