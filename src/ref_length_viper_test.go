package main

import (
	"strings"
	"testing"
)

const refLengthHead = `package main

type N struct {
    next Ref[N]
    xs []i64
    s str
}
type Few struct {
    next Ref[Few]
    xs []i64
} invariant (f) len(f.xs) <= 3
type Box struct { xs []i64 }
func run(f scoped func(i64) i64) i64 { return 0 }
`

// A slice or string that has just grown fits the length rule of the heap object that takes it.
func TestGrownValueInHeapObject(t *testing.T) {
	vpr, verdict := verifyRules(t, refLengthHead+`
func param(mut v []i64, s str) {
    push(mut v, 0)
    var r Ref[N] = new(N{xs: v, s: s + "x"})
    var n N = N{xs: append(v, 1)}
    var q Ref[N] = new(n)
    _ = r
    _ = q
}
func fields(mut r Ref[N], v []i64, s str) {
    if is_nil(r) { return }
    push(mut r.xs, 0)
    r.xs = append(v, 1)
    r.s = s + "x"
}
func captured(n i64) i64 {
    var v []i64 = make([]i64, 3)
    var s str = "ab"
    var b Box = Box{xs: v}
    return run(func(x i64) i64 {
        push(mut v, 0)
        s = s + "c"
        push(mut b.xs, 0)
        var r Ref[N] = new(N{xs: v, s: s})
        var q Ref[N] = new(N{xs: b.xs})
        _ = r
        _ = q
        var i i64 = 0
        for i < 3 {
            i++
            v = append(v, 1)
            var l Ref[N] = new(N{xs: v})
            _ = l
        }
        return run(func(y i64) i64 {
            push(mut v, 1)
            var w Ref[N] = new(N{xs: v})
            _ = w
            return 0
        })
    })
}
func main() {}
`)
	if n := strings.Count(vpr, "H_N_xs)\n"); n < 8 {
		t.Errorf("%d reads of the length of a stored slice, want one for each of the 8 stores\n%s", n, vpr)
	}
	if verdict != "" && verdict != "verified" {
		t.Errorf("want verified, got %s\n%s", verdict, vpr)
	}
	for _, c := range []struct{ name, body, want string }{
		{"nonsense", `func f(mut v []i64) {
    push(mut v, 0)
    var r Ref[N] = new(N{xs: v})
    _ = r
    proof_assert(1 == 2)
}`, "Assert might fail"},
		{"too_short", `func f(mut v []i64)
    ensures len(v) <= 100
{
    push(mut v, 0)
    var r Ref[N] = new(N{xs: v})
    _ = r
}`, "Postcondition"},
		{"nonsense_in_closure", `func f(n i64) i64 {
    var v []i64 = make([]i64, 3)
    return run(func(x i64) i64 {
        push(mut v, 0)
        var r Ref[N] = new(N{xs: v})
        _ = r
        proof_assert(len(v) <= 100)
        return 0
    })
}`, "Assert might fail"},
		{"nonsense_after_field_write", `func f(mut r Ref[N]) {
    if is_nil(r) { return }
    push(mut r.xs, 0)
    proof_assert(len(r.xs) <= 100)
}`, "Assert might fail"},
		{"own_rule_broken", `func f(mut v []i64) {
    push(mut v, 0)
    var r Ref[Few] = new(Few{xs: v})
    _ = r
}`, "RefInv_Few"},
	} {
		vpr, verdict := verifyRules(t, refLengthHead+c.body+"\nfunc main() {}\n")
		if verdict != "" && !strings.Contains(verdict, c.want) {
			t.Errorf("%s: want %q, got %s\n%s", c.name, c.want, verdict, vpr)
		}
	}
}
