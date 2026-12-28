package main

import (
	"strings"
	"testing"
)

const ghostClosureSrc = `package main
type S struct { F func() i64 }
func ap(q func() i64) i64 { return q() }
func over(x i64, ghost q func() i64) i64 {
    ghost var g func() i64 = func() i64 { return x + 1 } ghost { _ = g }
    return x
}
func id[T](x T) T {
    ghost var g func() T = func() T { return x } ghost { _ = g }
    return x
}
func (s S) call() i64 {
    ghost var g = func() i64 { return 7000 } ghost { _ = g }
    return s.F()
}
func main() {
    v := 5
    ghost var g func() i64 = func() i64 { return v + 7001 }
    h := func() i64 { return v + 1 }
    ghost var k func(i64) i64 = func(y i64) i64 {
        inner := func() i64 { return y / 0 }
        return inner()
    }
    k = func(y i64) i64 { return y + 7002 } ghost { _ = k }
    ghost var s S = S{F: func() i64 { return 7003 }} ghost { _ = s }
    ghost var fs []func() i64 = []func() i64{func() i64 { return 7004 }} ghost { _ = fs }
    ghost var y i64 = g() ghost { _ = y }
    j := func() i64 {
        ghost var n func() i64 = func() i64 { return v + 7005 } ghost { _ = n }
        return h() * 10
    }
    for i, _ := range []i64{8, 9} {
        ghost var l func() i64 = func() i64 { return i + 7006 } ghost { _ = l }
        print_i64(ap(func() i64 { return i }))
    }
    print_i64(ap(h) + j() + S{F: func() i64 { return v }}.call())
    print_i64(over(id(v), func() i64 { return v }))
}
`

// A closure in `ghost` code never runs: it is left out, and the others keep their own bodies.
func TestGhostClosures(t *testing.T) {
	runsWith(t, ghostClosureSrc, "01715")
}

func TestGhostClosuresLeaveNoCode(t *testing.T) {
	f, d := parseFile("p.ao", ghostClosureSrc)
	for _, step := range []func(*File) *Diagnostic{resolveConsts, monomorphizeFile, checkFile} {
		if d == nil {
			d = step(f)
		}
	}
	if d != nil {
		t.Fatalf("%+v", d)
	}
	c, err := genC(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"7000", "7001", "7002", "7003", "7004", "7005", "7006"} {
		if strings.Contains(c, n+"LL") {
			t.Errorf("the ghost closure with %s is in the C code", n)
		}
	}
	if n := strings.Count(c, `aion_trace_push("closure#`); n != 5 {
		t.Errorf("%d closures in the C code, want 5", n)
	}
}
