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

const refRangeHead = `package main

type P struct { xs []i64 }
type N struct {
    next Ref[N]
    xs []i64
    bs []u8
    ws []str
    m Map[str, i64]
    p P
}
type F struct {
    xs []i64
    bs []u8
}
func grow(mut v []i64) { push(mut v, 1) }
func ints(v []i64) i64 { return 0 }
func bytes(v []u8) i64 { return 0 }
func words(v []str) i64 { return 0 }
func table(v Map[str, i64]) i64 { return 0 }
func box(v P) i64 { return 0 }
func (f F) size() i64 { return 0 }
`

// Every element of a slice, map or struct read from a heap object fits its type.
func TestElementsReadFromHeapObject(t *testing.T) {
	vpr, verdict := verifyRules(t, refRangeHead+`
func change(mut r Ref[N], mut f Ref[F]) {
    if is_nil(r) || is_nil(f) { return }
    grow(mut r.xs)
    grow(mut f.xs)
    grow(mut r.xs)
}
func pass(r Ref[N], f Ref[F]) {
    if is_nil(r) || is_nil(f) { return }
    var v []i64 = r.xs
    _ = ints(v)
    _ = bytes(r.bs)
    _ = words(r.ws)
    _ = table(r.m)
    _ = box(r.p)
    _ = ints(r.p.xs)
    _ = ints(f.xs)
    _ = bytes(f.bs)
    _ = f.size()
}
func first(r Ref[N]) i64 {
    if is_nil(r) || len(r.xs) == 0 { return 0 }
    return r.xs[0]
}
func last(f Ref[F]) i64 {
    if is_nil(f) { return 0 }
    var x i64 = 0
    var i i64 = 0
    for i < len(f.xs) {
        x = f.xs[i]
        i++
    }
    return x
}
func whole(r Ref[N]) []i64 {
    if is_nil(r) { return make([]i64, 0) }
    return r.xs
}
func main() {}
`)
	if !strings.Contains(vpr, "method __aion_read_H_N_xs(") || !strings.Contains(vpr, "method __aion_read_H_F_xs(") {
		t.Errorf("nothing states the ranges of the elements\n%s", vpr)
	}
	if verdict != "" && verdict != "verified" {
		t.Errorf("want verified, got %s\n%s", verdict, vpr)
	}
	for _, c := range []struct{ name, body string }{
		{"nonsense", `func f(mut r Ref[N], x u8, y u8) {
    if is_nil(r) { return }
    push(mut r.bs, u8(x | y))
    var b u8 = r.bs[len(r.bs) - 1]
    _ = b
    proof_assert(1 == 2)
}`},
		{"small_element", `func f(r Ref[N]) {
    if is_nil(r) || len(r.xs) == 0 { return }
    var x i64 = r.xs[0]
    proof_assert(x <= 100)
}`},
		{"small_byte", `func f(r Ref[F]) {
    if is_nil(r) || len(r.bs) == 0 { return }
    var x u8 = r.bs[0]
    proof_assert(x <= 254)
}`},
	} {
		vpr, verdict := verifyRules(t, refRangeHead+c.body+"\nfunc main() {}\n")
		if verdict != "" && !strings.Contains(verdict, "Assert might fail") {
			t.Errorf("%s: want a refused claim, got %s\n%s", c.name, verdict, vpr)
		}
	}

	// A program may break a struct's rule between two writes, so a read must not promise it.
	vpr, _ = verifyRules(t, `package main

type R struct { x i64 } invariant (r) r.x >= 0
type H struct { rs []R }
func f(h Ref[H]) i64 {
    if is_nil(h) { return 0 }
    return len(h.rs)
}
func main() {}
`)
	_, stub, ok := strings.Cut(vpr, "method __aion_read_H_H_rs(")
	stub, _, _ = strings.Cut(stub, "\n\n")
	if !ok || strings.Contains(stub, "__aion_inv_") {
		t.Errorf("want ranges without the struct's rule, got %s\n%s", stub, vpr)
	}
}
