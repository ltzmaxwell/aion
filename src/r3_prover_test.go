package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Markers on a source line say what the prover must decide about it:
//   #keep  every run-time check stays        #drop    some run-time check is removed
//   #open  its clause or call is not proven  #proven  its clause or call is proven
// A program with #open may also be rejected outright; every other program must be accepted.

// direct skips the passes loadUnit runs first, so the prover must cope on its own.
func proverVerdicts(t *testing.T, src string, direct bool) (map[int][]string, map[int]bool, *Diagnostic) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.ao")
	clean := src
	for _, m := range []string{"#keep", "#drop", "#open", "#proven"} {
		clean = strings.ReplaceAll(clean, m, "")
	}
	if err := os.WriteFile(path, []byte(clean), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(path, nil)
	if err != nil || d != nil {
		t.Fatalf("load: %v %v", err, d)
	}
	if direct {
		if u.File, d = parseFile(path, clean); d != nil {
			t.Fatal(d)
		}
	}
	if d := checkFile(u.File); d != nil {
		if strings.Contains(src, "set(mut y)") {
			t.Skipf("the checker refuses it: %v", d)
		}
		if !strings.Contains(d.Message, "can reach its end without returning") &&
			!strings.Contains(d.Message, "is also a built-in function") {
			t.Fatalf("check: %v", d)
		}
		// The checker may refuse these two shapes; the prover must be right about them anyway.
	}
	obs, d := proveFile(u.File)
	if d != nil {
		return nil, nil, d
	}
	status := map[int][]string{}
	for _, o := range obs {
		status[o.Line] = append(status[o.Line], o.Status)
	}
	dropped := map[int]bool{}
	e := u.File.Elisions
	for n, s := range e.SafeBounds {
		if s == elisionProven {
			switch x := n.(type) {
			case *IndexExpr:
				dropped[x.Span.Line] = true
			case *IndexAssignStmt:
				dropped[x.Span.Line] = true
			}
		}
	}
	for n, s := range e.SafeArith {
		if s.state == elisionProven {
			dropped[n.Span.Line] = true
		}
	}
	for n, s := range e.SafeDivMod {
		if s.state == elisionProven {
			dropped[n.Span.Line] = true
		}
	}
	for n, s := range e.SafeUnaryNeg {
		if s.state == elisionProven {
			dropped[n.Span.Line] = true
		}
	}
	for n, s := range e.SafeInvariant {
		if s == elisionProven {
			dropped[n.stmt.Invariants[n.idx].Span.Line] = true
		}
	}
	return status, dropped, nil
}

func checkProverCase(t *testing.T, src string, direct bool) {
	t.Helper()
	status, dropped, d := proverVerdicts(t, src, direct)
	if d != nil {
		if strings.Contains(src, "#open") && strings.HasPrefix(d.ErrorCode, "E30") {
			return
		}
		t.Fatalf("rejected: %s line %d: %s", d.ErrorCode, d.Span.Line, d.Message)
	}
	for i, line := range strings.Split(src, "\n") {
		n := i + 1
		allProven := len(status[n]) > 0
		for _, s := range status[n] {
			allProven = allProven && s == "proven"
		}
		switch {
		case strings.Contains(line, "#keep") && dropped[n]:
			t.Errorf("line %d: a needed run-time check was removed: %s", n, strings.TrimSpace(line))
		case strings.Contains(line, "#drop") && !dropped[n]:
			t.Errorf("line %d: no run-time check was removed: %s", n, strings.TrimSpace(line))
		case strings.Contains(line, "#open") && allProven:
			t.Errorf("line %d: wrongly proven: %s", n, strings.TrimSpace(line))
		case strings.Contains(line, "#proven") && !allProven:
			t.Errorf("line %d: not proven (%v): %s", n, status[n], strings.TrimSpace(line))
		}
	}
}

type proverCase struct{ name, src string }

const refNode = `type N struct { x i64
 xs []i64 }
type H struct { r Ref[N] }
`

const bumpFn = `func bump(mut x i64) i64
    ensures x == old(x) + 1 && result == x
{ x = x + 1
  return x }
`

var proverCases = []proverCase{
	// P1: the stored value can change the slice that was just bounds-checked.
	{"P1/shrink_by_value", `func cut(mut xs []i64) i64 {
    xs = make([]i64, 0)
    return 9
}
func f() i64 {
    var xs = make([]i64, 3)
    xs[2] = cut(mut xs) // #keep
    return len(xs)
}
`},
	{"P1/index_changes", bumpFn + `func f() i64 {
    var xs = make([]i64, 2)
    var i i64 = 1
    xs[i] = bump(mut i) // #keep
    return 0
}
`},
	{"P1/plain_store_still_dropped", `func g(a i64) i64 { return a }
func f() i64 {
    var xs = make([]i64, 3)
    xs[2] = g(4) // #drop
    return len(xs)
}
`},
	// P2: a clause that is only partly understood, or never checked, says nothing.
	{"P2/partial_requires", `func f(xs []i64, n i64) i64
    requires n >= 0 && n < len(xs) && (forall k: i64 where k >= 0 && k < len(xs): xs[k] >= 0)
{ return xs[n] } // #keep
`},
	{"P2/partial_ensures", `func pick(xs []i64) i64
    ensures result >= 0 && result < len(xs) && (forall k: i64 where k >= 0 && k < len(xs): xs[k] >= xs[result])
{ return 70000 }
func g(xs []i64) i64 {
    i := pick(xs)
    return xs[i] // #keep
}
`},
	{"P2/implication", `func f(xs []i64, n i64) i64
    requires n >= 0 && n < len(xs) && (n > 2 ==> xs[0] > 0)
{ return xs[n] } // #keep
`},
	// P3: the right side of a short-circuit operator runs only sometimes.
	{"P3/and_call", `func pick(n i64) i64
    requires n >= 0
    ensures result >= 0 && result <= n
{ return n / 2 }
func f(n i64, xs []i64) i64 {
    if n >= 0 && pick(n) > 3 { return 1 }
    if n < len(xs) { return xs[n] } // #keep
    return 2
}
`},
	{"P3/and_mutates", `func bump(mut x i64) bool
    ensures x == old(x) + 1
{ x = x + 1
  return true }
func f(c bool) i64
    ensures result == 1 // #open
{
    var x i64 = 0
    if c && bump(mut x) { }
    return x
}
`},
	{"P3/or_divides", `func f(a i64, b i64) i64 {
    if a == 0 || 10 / b > 1 { return 10 / b } // #keep
    return 0
}
`},
	{"P3/or_in_value", `func need(n i64) bool
    requires n > 0
{ return n > 5 }
func f(c bool, n i64) i64 {
    var ok bool = c || need(n)
    if ok { return 10 / n } // #keep
    return 1
}
`},
	{"P3/guarded_div_ok", `func f(x i64, d i64) i64 {
    if d != 0 && x / d > 1 { return 1 }
    return 0
}
func g(x i64) i64 {
    d := 0
    if d != 0 && x / d > 1 { return 1 }
    return 0
}
`},
	{"P3/guarded_call_ok", `func g(x i64) bool
    requires x > 0
{ return x > 3 }
func f(n i64) i64 {
    if n > 0 && g(n) { return 1 } // #proven
    if n <= 0 || g(n) { return 2 } // #proven
    return 0
}
func h() i64 {
    n := 0
    if n > 0 && g(n) { return 1 }
    return 0
}
`},
	// P4: a later shadowing declaration must not hide an earlier assignment.
	{"P4/if", `func f(c bool) i64
    ensures result == 1 // #open
{
    var x i64 = 1
    if c {
        x = 0
        var x i64 = 5
        x = 6
    }
    return x
}
`},
	{"P4/region", `func f(a i64) i64 {
    var x i64 = 1
    region r {
        x = a
        var x i64 = 5
        x = 6
    }
    return 10 / x // #keep
}
`},
	{"P4/loop", `func f(a i64, n i64) i64 {
    var x i64 = 1
    var i i64 = 0
    for i < n {
        x = a
        var x i64 = 5
        x = 6
        i = i + 1
    }
    return 10 / x // #keep
}
`},
	{"P4/struct", `type P struct { a i64 }
func f(v i64) i64 {
    var p = P{a: 1}
    if v > 3 {
        p.a = 0
        var p = P{a: 7}
        p.a = 8
    }
    return 10 / p.a // #keep
}
`},
	{"P4/closure", `func ap(g scoped func(i64) i64) i64 { return g(0) }
func f() i64 {
    var d i64 = 5
    if true {
        _ = ap(func(v i64) i64 {
            d = v
            return 0 })
        var d i64 = 3
        d = 4
    }
    return 10 / d // #keep
}
`},
	{"P4/true_after_shadow", `func f(a i64) i64
    ensures result == a // #proven
{
    var x i64 = 1
    if true {
       x = a
       var x i64 = 2
       x = 3
    }
    return x
}
`},
	// P5: a shadowing declaration has its own type.
	{"P5/narrow_shadow", `func f(x i64, c bool) i64 {
    y := x
    if c {
        var x u8 = 3
        z := y + 1 // #keep
        return z + i64(x)
    }
    return 0
}
`},
	{"P5/after_block", `func f(x i64, c bool) i64 {
    if c {
        var x u8 = 3
        x = 4
    }
    return x + 1 // #keep
}
`},
	{"P5/match_payload", `enum E { A(u8), B }
func f(v i64, e E) i64 {
    y := v
    match e {
        A(v) => { return y + i64(v) } // #keep
        B => { return 0 }
    }
    return 1
}
`},
	// P6: old(x) is the callee's own value, never the caller's variable of that name.
	{"P6/old_nonmut", `func id(x i64) i64
    ensures result == old(x)
{ return x }
func g(x i64) i64
    ensures result == x // #open
{
    r := id(5)
    return r
}
func h(x i64) i64
    ensures result == 5 // #proven
{ return id(5) }
`},
	{"P6/index", `func id(n i64) i64
    ensures result == old(n)
{ return n }
func g(xs []i64, n i64) i64
    requires n >= 0 && n < len(xs)
{ return xs[id(5000)] } // #keep
`},
	{"P6/field", `type P struct { a i64 }
func get(p P) i64
    ensures result == old(p.a)
{ return p.a }
func g(p P) i64
    requires p.a == 3
    ensures result == 3 // #open
{
    q := P{a: 9}
    return get(q)
}
`},
	// P7: floats and strings are not integers.
	{"P7/float_sum", `func f(a f64, b f64) f64
    ensures result == a // #open
{ return a + b - b }
`},
	{"P7/nan", `func f(a f64) bool
    ensures result // #open
{ return a == a }
`},
	{"P7/float_gap", `func f(a f64, b f64) bool
    requires a > b
    ensures result // #open
{
    c := b + 1
    return a >= c
}
`},
	{"P7/cast", `func f(x f64) i64 {
    if x > 0 && x < 2 { return 10 / i64(x) } // #keep
    return 0
}
`},
	{"P7/concat", `func f(a str, b str) bool
    ensures result // #open
{ return a + b == b + a }
`},
	{"P7/struct_field", `type P struct { a f64
 b f64 }
func f(p P) bool
    requires p.a > p.b
    ensures result // #open
{ return p.a >= p.b + 1.0 }
`},
	{"P7/float_branches", `func f(a f64, b f64) i64
    ensures result <= 1 // #open
{
    if a > b { return 0 }
    if a <= b { return 1 }
    return 2
}
`},
	// P8: all fields are computed before the target changes.
	{"P8/self_read", `type P struct { x i64
 y i64 }
func f(a i64) i64
    ensures result == 1 // #open
{
    var p = P{x: 5, y: a}
    p = P{x: 1, y: p.x}
    return p.y
}
func g(a i64) i64 {
    var p = P{x: a, y: 5}
    p = P{x: 3, y: p.x}
    return 10 / p.y // #keep
}
`},
	{"P8/swap", `type P struct { x i64
 y i64 }
func swap(mut p P) i64
    ensures p.x == old(p.y) && p.y == old(p.x) // #proven
{
    p = P{x: p.y, y: p.x}
    return 0
}
`},
	{"P8/rotate", `type P struct { x i64
 y i64
 z i64 }
func rot() i64
    ensures result == 231 // #proven
{
    var p = P{x: 1, y: 2, z: 3}
    p = P{x: p.y, y: p.z, z: p.x}
    return p.x * 100 + p.y * 10 + p.z
}
`},
	// P9: a write through one Ref is visible through every other.
	{"P9/if_alias", refNode + `func f(c bool) i64
    ensures result == 5 // #open
{
    var r1 = new(N{x: 5, xs: make([]i64, 3)})
    if c {
        var r2 = r1
        r2.x = 0
    }
    return r1.x
}
`},
	{"P9/loop_alias", refNode + `func f(n i64) i64 {
    var r1 = new(N{x: 5, xs: make([]i64, 3)})
    var i i64 = 0
    var acc i64 = 0
    for i < n {
        acc = acc + 100 / r1.x // #keep
        var r2 = r1
        r2.x = 0
        i = i + 1
    }
    return acc
}
`},
	{"P9/field_alias", refNode + `func f(h H) i64
    ensures result == 5 // #open
{
    var r1 = h.r
    var r2 = h.r
    r2.x = 5
    r1.x = 0
    return r2.x
}
`},
	{"P9/callee_by_value", refNode + `func zap(r Ref[N]) {
    var q = r
    q.x = 0
    q.xs = make([]i64, 0)
}
func f() i64 {
    var r1 = new(N{x: 5, xs: make([]i64, 3)})
    zap(r1)
    return r1.xs[2] // #keep
}
`},
	{"P9/struct_argument", refNode + `func zap(h H) {
    var q = h.r
    q.x = 0 }
func f() i64
    ensures result == 5 // #open
{
    var r1 = new(N{x: 5, xs: make([]i64, 3)})
    h := H{r: r1}
    zap(h)
    return r1.x
}
`},
	{"P9/closure", refNode + `func f() i64
    ensures result == 5 // #open
{
    var r1 = new(N{x: 5, xs: make([]i64, 3)})
    g := func() i64 {
        var q = r1
        q.x = 0
        return 0 }
    _ = g()
    return r1.x
}
`},
	{"P9/slice_of_refs", refNode + `func f(rs []Ref[N]) i64
    requires len(rs) > 0
{
    var a = rs[0]
    var b = rs[0]
    a.x = 4
    b.x = 0
    return 10 / a.x // #keep
}
`},
	{"P9/two_mut_params", refNode + `func two(mut a Ref[N], mut b Ref[N]) i64
    ensures result == 1 // #open
{
    a.x = 1
    b.x = 2
    return a.x
}
`},
	{"P9/deferred_write", refNode + `func wipe(r Ref[N]) {
    var q = r
    q.x = 0 }
func f(r Ref[N]) i64
    ensures r.x == 5 // #open
{
    var q = r
    q.x = 5
    defer wipe(r)
    return 1
}
`},
	{"P9/single_ref_still_known", refNode + `func f() i64
    ensures result == 7 // #proven
{
    var r = new(N{x: 5, xs: make([]i64, 3)})
    r.x = r.x + 2
    return r.x
}
`},
	// P10: sibling operands with side effects.
	{"P10/arg_order", bumpFn + `func first(a i64, b i64) i64
    requires a >= 1
{ return a }
func f() i64 {
    var i i64 = 0
    return first(i, bump(mut i)) // #open
}
`},
	{"P10/index_then_mutate", `func mk(mut i i64) []i64 {
   i = 70000
   return make([]i64, 2) }
func two(a i64, b []i64) i64 { return a + len(b) }
func f() i64 {
    var xs = make([]i64, 3)
    var i i64 = 0
    return two(xs[i], mk(mut i)) // #keep
}
func g() i64 {
    var i i64 = 4
    return 100 / i + len(mk(mut i)) // #keep
}
`},
	{"P10/struct_literal", `type P struct { a i64
 b i64 }
` + bumpFn + `func f() i64 {
  var x i64 = 0
  p := P{a: x, b: bump(mut x)}
  return 10 / p.a // #keep
}
`},
	{"P10/compare", bumpFn + `func f() bool
    ensures result // #open
{
    var x i64 = 0
    return bump(mut x) == x + bump(mut x)
}
`},
	// P11: an invariant broken on a jump path.
	{"P11/break_under_or", `func f(n i64) i64
    ensures result >= 0 // #open
{
    var i i64 = 0
    for true
        invariant i >= 0 // #open
    {
        if n > 3 || n < 2 {
            i = -1
            break
        }
        i = i + 1
        if i > 5 { break }
    }
    return i
}
`},
	{"P11/continue_under_or", `func f(n i64) i64
{
    var i i64 = 0
    var k i64 = 0
    for k < 10
        invariant i >= 0 // #open
    {
        k = k + 1
        if n > 3 || n < 2 {
            i = -1
            continue
        }
        i = i + 1
    }
    return i
}
`},
	{"P11/break_index", `func f(xs []i64, n i64) i64
    requires len(xs) > 0
{
    var i i64 = 0
    for i < 10
        invariant i >= 0 // #open
    {
        if n > 3 || n < 2 {
            i = -50000
            break
        }
        i = i + 1
    }
    if i < len(xs) { return xs[i] } // #keep
    return 0
}
`},
	{"P11/break_in_match", `enum E { A, B }
func f(e E, xs []i64) i64
    requires len(xs) > 0
{
    var i i64 = 0
    for i < 10
        invariant i >= 0 // #open
    {
        match e {
            A => {
                i = -5
                break
            }
            B => { i = i + 1 }
        }
    }
    if i < len(xs) { return xs[i] } // #keep
    return 0
}
`},
	{"P11/break_keeps_invariant", `func f(xs []i64, n i64) i64
    ensures result >= 0 // #proven
{
    var i i64 = 0
    for i < len(xs)
        invariant i >= 0 && i <= len(xs) // #proven
    {
        if n > 3 || xs[i] == 2 { break } // #drop
        i = i + 1
    }
    return i
}
`},
	// P12: push changes its slice even when the argument is not marked mut.
	{"P12/push_in_loop", `func f() i64 {
    var m = make([]i64, 1)
    var i i64 = 0
    for i < 3 {
       push(m, 4)
       i = i + 1
    }
    d := 4 - len(m)
    return 10 / d // #keep
}
`},
	{"P12/push_in_branch", `func f(c bool) i64 {
    var m = make([]i64, 1)
    if c { push(m, 4) }
    d := 2 - len(m)
    return 10 / d // #keep
}
`},
	{"P12/push_length", `func f() i64 {
    var m = make([]i64, 1)
    push(mut m, 4)
    push(mut m, 5)
    return m[2] // #drop
}
`},
	// P13: a check whose own arithmetic can trap stays in both modes.
	{"P13/overflow", `func f(n i64) i64 {
    var i i64 = 0
    for i < 2
        invariant i + n >= n // #keep
    { i = i + 1 }
    return i
}
`},
	{"P13/divide", `func f(a i64, b i64) i64 {
    var i i64 = 0
    for i < 2
        invariant i >= 0 && 0 * (a / b) == 0 // #keep
    { i = i + 1 }
    return i
}
`},
	{"P13/guarded_ok", `func f(n i64) i64
    requires n >= 0 && n < 1000
{
    var i i64 = 0
    for i < 2
        invariant i >= 0 && i <= 2 && i + n >= n // #drop
    { i = i + 1 }
    return i
}
`},
	// P16: valid programs that were rejected.
	{"P16/gcd", `func gcd(a i64, b i64) i64
    requires a >= 0 && b >= 0
    ensures result >= 0 // #proven
{
    var x i64 = a
    var y i64 = b
    for y != 0
        invariant x >= 0 && y >= 0 // #proven
    {
        t := x % y
        x = y
        y = t
    }
    return x }
`},
	{"P16/switch_returns", `func s(a i64) i64
    ensures result >= 0 // #proven
{
    switch {
    case a > 0: return a
    case a == 0: return 0
    default: return 0
    }
    return -1 }
`},
	{"P16/traps_first", `func dec(x u64) u64
    ensures result >= 0
{ return x - 1 }
func inc(x u8) u8
    ensures result <= 255
{ return x + 1 }
func withdraw(mut bal u64, amt u64) u64
    ensures bal >= 0 && bal <= old(bal)
{ bal = bal - amt
  return bal }
func ratio(a i64, b i64) i64
    ensures result == 0 || b != 0
{ return a / b }
`},
	// S1: falling off the end returns something unknown.
	{"S1/missing_return", `func f(x i64) i64
    ensures result > 0 // #open
{ if x > 0 { return 5 } }
`},
	{"S1/after_loop", `func f(x i64) i64
    ensures result > 0 // #open
{
    var i i64 = 0
    for i < x {
        if i == 3 { return 5 }
        i = i + 1
    }
}
`},
	{"S1/endless_loop_ok", `func f(x i64) i64
    ensures result > 0 // #proven
{
    var i i64 = x
    for true {
        if i > 3 { return i }
        i = i + 1
    }
}
`},
	// S2: a `mut` argument of another type is not simply the parameter's final value.
	{"S2/narrow_argument", `func set(mut x i64)
    ensures x == 1
{ x = 1 }
func f() i64 {
    var y i32 = 50
    set(mut y)
    xs := make([]i64, 3)
    return xs[y] // #keep
}
`},
	{"S2/wide_argument", `func set(mut x u8)
    ensures x <= 2
{ x = 2 }
func f() i64 {
    var y i64 = 50000
    set(mut y)
    xs := make([]i64, 3)
    return xs[y] // #keep
}
`},
	{"S2/same_type_still_known", `func set(mut x i64)
    ensures x == 1
{ x = 1 }
func f() i64 {
    var y i64 = 50
    set(mut y)
    xs := make([]i64, 3)
    return xs[y] // #drop
}
`},
	// S4: a user function named like a builtin.
	{"S4/builtin_name", `func str_find(a str, b str) i64
    ensures result == 99
{ return 99 }
func f() i64 {
    r := str_find("abc", "c")
    xs := make([]i64, 1)
    return xs[r - 99] // #keep
}
`},
	{"S4/shadowed_by_param", `func pick(n i64) i64
    ensures result == 1
{ return 1 }
func g(xs []i64, pick func(i64) i64) i64
    requires len(xs) == 3
{
    i := pick(70000)
    return xs[i] // #keep
}
func h(xs []i64) i64
    requires len(xs) == 3
{
    pick := func(n i64) i64 { return n }
    i := pick(70000)
    return xs[i] // #keep
}
`},
	// The lowest i64 has no positive counterpart, so its bound must not be negated.
	{"loop/lowest_start", `func f(n i64) i64
    ensures result >= 0 // #open
{
    var i i64 = 0 - 9223372036854775807 - 1
    for i < n {
        i = i + 1
        if i > 0 - 9223372036854775807 - 1 { break }
    }
    return i
}
func g(xs []i64) i64
    requires len(xs) > 3
{
    var i i64 = 0 - 9223372036854775807 - 1
    for i < 0 - 9223372036854775807 + 1 { i = i + 1 }
    if i < 0 { return xs[4] } // #keep
    return 0
}
`},
	// The order rule: an indexed or sliced variable, a `mut` argument and a target are located last.
	{"order/index_located_last", `func cut(mut xs []i64) i64 {
    xs = make([]i64, 1)
    return 2
}
func f() i64 {
    var xs = make([]i64, 3)
    return xs[cut(mut xs)] // #keep
}
func g() []i64 {
    var xs = make([]i64, 3)
    return xs[0:cut(mut xs)] // #keep
}
func h() i64 {
    var xs = make([]i64, 3)
    var i i64 = 2
    xs[i] = cut(mut xs) + xs[i] // #keep
    return 0
}
`},
	{"order/value_read_earlier_is_kept", bumpFn + `func pair(a i64, b i64) i64
    ensures result == a
{ return a }
func f() i64
    ensures result == 1 // #open
{
    var x i64 = 1
    return pair(bump(mut x), x)
}
func g() i64
    ensures result == 5 // #open
{
    var x i64 = 1
    return x * 2 + bump(mut x)
}
`},
	{"order/mut_argument_located_last", bumpFn + `func take(a i64, mut x i64) i64
    ensures result == old(x)
{ return x }
func f() i64
    ensures result == 1 // #open
{
    var x i64 = 1
    return take(bump(mut x), mut x)
}
`},
	// The ordering pass turns a loop with effects in its condition into this shape.
	{"order/loop_with_condition_inside", bumpFn + `func f(n i64) i64
    requires n >= 0 && n < 1000
    ensures result >= n // #proven
{
    var i i64 = 0
    for true
        invariant i >= 0 && i <= n + 1 // #proven
    {
        t := bump(mut i)
        more := t < n
        if !more { break }
    }
    return i
}
func g(xs []i64) i64
{
    var i i64 = 0
    for true
        invariant i >= 0 // #proven
    {
        if !(i < len(xs)) { break }
        if xs[i] == 7 { return i } // #drop
        i = i + 1
    }
    return xs[i] // #keep
}
func h(n i64) i64
    ensures result == n // #open
{
    var i i64 = 0
    for true {
        if i > 3 { break }
        i = i + 1
        if !(i < n) { break }
    }
    return i
}
`},
	// X1: calls through an interface or a closure reach the heap.
	{"X1/interface", `type C struct { value i64 }
func (c mut C) bump() i64 {
    c.value = 1000
    return 0
}
type B interface { bump() i64 }
func go() i64 {
    var xs []i64 = make([]i64, 3)
    var c Ref[C] = new(C{value: 1})
    var b B = c
    _ = b.bump()
    return xs[c.value] // #keep
}
func through(b B) i64 { return b.bump() }
func go2() i64 {
    var xs []i64 = make([]i64, 3)
    var c Ref[C] = new(C{value: 1})
    _ = through(c)
    return xs[c.value] // #keep
}
`},
	{"X1/closure", `type C struct { value i64 }
func go() i64 {
    var xs []i64 = make([]i64, 3)
    var c Ref[C] = new(C{value: 1})
    var d Ref[C] = c
    f := func() i64 {
        c.value = 1000
        return 0
    }
    _ = f()
    return xs[d.value] // #keep
}
func run(f scoped func() i64) i64 { return f() }
func go2() i64 {
    var xs []i64 = make([]i64, 3)
    var c Ref[C] = new(C{value: 1})
    f := func() i64 {
        c.value = 1000
        return 0
    }
    _ = run(f)
    return xs[c.value] // #keep
}
`},
}

// The ordering pass keeps the earlier value in these, so their check is not needed after it.
var orderedAway = map[string]bool{"P1/index_changes": true, "P10/index_then_mutate": true, "P10/struct_literal": true}

func TestR3Prover(t *testing.T) {
	for _, c := range proverCases {
		for _, direct := range []bool{false, true} {
			if !direct && orderedAway[c.name] {
				continue
			}
			t.Run(fmt.Sprintf("%s/direct=%v", c.name, direct), func(t *testing.T) {
				checkProverCase(t, c.src+"func main() i64 { return 0 }\n", direct)
			})
		}
	}
}

// Each exported query must not be "unsat" when the clause is false, missing, or not translated.
func TestR3ExportedQueries(t *testing.T) {
	z3 := findZ3Binary()
	if z3 == "" {
		t.Skip("z3 is not installed")
	}
	for _, c := range []struct {
		name, src string
		holds     bool
	}{
		{"true_clause", "func f(a i64) i64\n    ensures result == a\n{ return a }\n", true},
		{"either_or", "func f(a i64) i64\n    ensures result == a || result == 3\n{ return a }\n", true},
		{"missing_return", "func f(a i64) i64\n    ensures result == a\n{\n    if a > 0 { return a }\n}\n", false},
		{"array_clause", "func f(xs []i64) i64\n    ensures result == xs[0]\n{ return 4 }\n", false},
		{"quantified_clause", "func f(xs []i64) i64\n    ensures forall i: i64 where i >= 0 && i < len(xs): xs[i] == result\n{ return 4 }\n", false},
		{"float_clause", "func f(a f64) f64\n    ensures result > a || result < 0.0\n{ return a }\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.ao")
			if err := os.WriteFile(path, []byte("package main\n"+c.src), 0o644); err != nil {
				t.Fatal(err)
			}
			u, d, err := loadUnit(path, nil)
			if err != nil || d != nil {
				t.Fatalf("load: %v %v", err, d)
			}
			if d := checkFile(u.File); d != nil {
				t.Skipf("the checker refuses it: %v", d)
			}
			query := emitSMT(u.File)
			cmd := exec.Command(z3, "-smt2", "-T:10", "-in")
			cmd.Stdin = strings.NewReader(query)
			out, _ := cmd.CombinedOutput()
			holds := true
			for _, l := range strings.Fields(string(out)) {
				holds = holds && l == "unsat"
			}
			if holds != c.holds || len(out) == 0 {
				t.Errorf("z3 says %q, want all unsat = %v\n%s", out, c.holds, query)
			}
		})
	}
}

const z3OnlyFn = `func f(x i64, y i64) i64
    requires x >= 0 && y >= 0 && x <= 100000 && y <= 100000
    ensures result * 2 <= x * x + y * y
{ return x * y }
`

// The answer must not depend on speed, and a check cut short by the clock must say so.
func TestR3Z3LimitedByWork(t *testing.T) {
	z3 := findZ3Binary()
	if z3 == "" {
		t.Skip("z3 is not installed")
	}
	if status, _, d := proverVerdicts(t, z3OnlyFn+"func main() i64 { return 0 }\n", false); d != nil || len(status[3]) != 1 || status[3][0] != "proven" {
		t.Fatalf("status %v, diagnostic %v", status[3], d)
	}
	hard := "(declare-const x Int)(declare-const y Int)(declare-const z Int)\n" +
		"(assert (and (> x 0) (> y 0) (> z 0) (= (+ (* x x x) (* y y y)) (* z z z))))\n(check-sat)\n"
	// z3 4.8 ignores the work limit for this strategy, so only the real-time limit stops it.
	version, _ := exec.Command(z3, "--version").Output()
	if strings.Contains(string(version), " 4.8.") {
		t.Logf("work limit not tested with %s", version)
	} else if answer, _, err := askZ3(context.Background(), z3, hard); answer != "unknown" || err != nil {
		t.Errorf("a check ended by the work limit: answer %q, error %v", answer, err)
	}
	defer func(d time.Duration) { z3TimeLimit = d }(z3TimeLimit)
	z3TimeLimit = time.Microsecond
	obs, d, _ := parseCheckProve(t, "package testz3\n"+z3OnlyFn)
	if d != nil || len(obs) != 1 || obs[0].Status != "unknown" || !strings.Contains(obs[0].Formula, z3StoppedNote) {
		t.Errorf("a check ended by the clock must be reported: %v %+v", d, obs)
	}
}

// A promise may not be called false because of an assumption about a value that is not an input.
func TestR3UnknownValueDoesNotRefute(t *testing.T) {
	st, d := proveSrcStatus(t, `package main
pure func g(a i64, b i64) i64
    requires a >= 0 && b >= 0
    ensures result >= 0
    ensures (a == 0 && b == 0) || result > 0
{
    if b == 0 { return a }
    return g(b, a % b)
}
func main() i64 { return g(12, 18) }
`)
	if d != nil {
		t.Fatalf("true promise refused (%s): %+v", st, d)
	}
}
