package main

import "testing"

const refLoopNode = `package main

type N struct {
    next Ref[N]
    side Ref[N]
    a i64
} invariant (x) x.a <= 100

func (n mut N) set() i64 {
    n.a = 9
    return 0
}

type Setter interface {
    set() i64
}

func change(mut r Ref[N]) {
    if is_nil(r) { return }
    r.a = 1
}
`

// A function opens a Ref parameter whose fields it reads; a loop must carry it along opened.
func TestViperLoopKeepsAnOpenedRef(t *testing.T) {
	r3Accept(t, "read_after_loop", refLoopNode+`
func f(r Ref[N], n i64) i64
    ensures result <= 100
{
    if is_nil(r) { return 0 }
    var i i64 = 0
    for i < n { i++ }
    return r.a
}
`)
	r3Accept(t, "written_in_nested_loops", refLoopNode+`
func f(mut r Ref[N], n i64) i64
    ensures result == 5
{
    if is_nil(r) { return 5 }
    r.a = 5
    var i i64 = 0
    for i < n
        invariant r.a == 5
    {
        var j i64 = 0
        for j < 2 { j++ }
        r.a = 5
        i++
    }
    return r.a
}
`)
	r3Accept(t, "written_beside_an_interface_call", refLoopNode+`
func f(mut r Ref[N], s Setter, n i64) i64 {
    if is_nil(r) { return 0 }
    var i i64 = 0
    for i < n {
        _ = s.set()
        r.a = 2
        i++
    }
    return i
}
`)
	r3Reject(t, "changed_by_the_loop", "Postcondition of f", refLoopNode+`
func f(mut r Ref[N]) i64
    ensures result == 5
{
    if is_nil(r) { return 5 }
    r.a = 5
    var i i64 = 0
    for i < 3 {
        r.a = i
        i++
    }
    return r.a
}
`)
	r3Reject(t, "changed_by_an_interface_call", "f: ", refLoopNode+`
func f(mut r Ref[N], s Setter) i64
    ensures result == 5
{
    if is_nil(r) { return 5 }
    r.a = 5
    var i i64 = 0
    for i < 3 {
        _ = s.set()
        i++
    }
    return r.a
}
`)
	const pair = `package main

type P struct {
    next Ref[P]
    a i64
    b i64
}

func writer() i64 {
    var p Ref[P] = new(P{next: nil, a: 1, b: 1})
    set := func() i64 {
        p.a = 9
        return 0
    }
    return set()
}

func get(r Ref[P]) i64
    ensures !is_nil(r) ==> result == r.a
{
    if is_nil(r) { return 0 }
    return r.a
}
`
	r3Accept(t, "other_field_kept_after_an_unknown_call", pair+`
func f(mut r Ref[P], set func() i64) i64
    ensures result == 5
{
    if is_nil(r) { return 5 }
    r.b = 5
    p := r.next
    _ = get(p)
    _ = set()
    _ = get(p)
    return r.b
}
`)
	r3Reject(t, "child_changed_by_an_unknown_call", "Postcondition of f", pair+`
func f(mut r Ref[P], set func() i64) bool
    ensures result
{
    if is_nil(r) { return true }
    r.b = 5
    p := r.next
    y := get(p)
    _ = set()
    return get(p) == y
}
`)
}
