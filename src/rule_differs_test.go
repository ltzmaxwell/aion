package main

import (
	"strings"
	"testing"
)

// The Gno output stops on a nil Ref with the message of the C program, for reads and writes,
// and a write still computes its value first, as C does.
func TestGnoNilRefStopsWithAionMessage(t *testing.T) {
	src := `package main
type C struct { v i64 }
func read(a i64) i64 {
    var r Ref[C] = nil
    if a > 0 { r = new(C{v: a}) }
    return r.v + 1
}
func write(a i64) i64 {
    var r Ref[C] = nil
    if a > 0 { r = new(C{v: a}) }
    r.v = 5
    r.v += a
    return r.v
}
func first(a i64) i64 {
    var r Ref[C] = nil
    r.v = a + 1
    return 0
}
func main() i64 { return read(1) + write(1) + first(1) }
`
	harness := `package main
import "fmt"
func try(f func() int64) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("stop %v\n", r)
		}
	}()
	fmt.Printf("%d\n", f())
}
func main() {
	try(func() int64 { return read(2) })
	try(func() int64 { return read(0) })
	try(func() int64 { return write(2) })
	try(func() int64 { return write(0) })
	try(func() int64 { return first(9223372036854775807) })
	try(func() int64 { return first(1) })
}
`
	out, err := runEmittedGnoWithHarness(t, src, []string{"read", "write", "first"}, harness)
	if err != nil {
		t.Fatalf("go run: %v\n%s", err, out)
	}
	want := strings.Join([]string{
		"3",
		"stop nil Ref[T] dereference",
		"7",
		"stop nil Ref[T] dereference",
		"stop integer overflow",
		"stop nil Ref[T] dereference",
	}, "\n") + "\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Viper says which stops of the C program it has no check for, in words the C program uses.
func TestViperSaysWhatItLeavesOut(t *testing.T) {
	src := `package main
type C struct { v i64  w i64 }
func down(n i64) i64 {
    if n <= 0 { return 0 }
    return down(n - 1)
}
func f(share bool) i64 {
    var r Ref[C] = new(C{v: 1, w: 2})
    var s Ref[C] = r
    if !share { s = new(C{v: 5, w: 6}) }
    with mut x := r.v {
        s.w = 9
        x = 3
    }
    return r.v + down(3)
}
func main() i64 { return f(false) }
`
	f := compileAndParseForGnoTest(t, "leaves.ao", src)
	csrc, err := genC(f)
	if err != nil {
		t.Fatal(err)
	}
	vpr, err := emitViper(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range viperLeavesOut {
		if !strings.Contains(csrc, `"`+msg) {
			t.Errorf("the C program never stops with %q", msg)
		}
		if !strings.Contains(vpr, `"`+msg+`"`) {
			t.Errorf("emit-vpr does not say that it leaves out %q", msg)
		}
		if viperModelsStop(msg) {
			t.Errorf("viperModelsStop(%q) = true", msg)
		}
	}
	for _, msg := range []string{"", "nil Ref[T] dereference", "division by zero", "exclusivity violation", "exclusivity violation: aliased Ref[T] in call to g"} {
		if !viperModelsStop(msg) {
			t.Errorf("viperModelsStop(%q) = false", msg)
		}
	}
}
