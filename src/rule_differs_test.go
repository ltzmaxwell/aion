package main

import (
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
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
type I interface { get() i64 }
type C struct { v i64  w i64 }
func (c C) get() i64 { return c.v }
type S struct { a i64 } invariant (s) s.a + s.a >= 0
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
    var iface I = C{v: 1, w: 2}
    k := S{a: 1}
    return r.v + down(3) + k.a + iface.get()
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

// Lean says which stops of the C program it has no check for, in words the C program uses.
func TestLeanSaysWhatItLeavesOut(t *testing.T) {
	src := `package main
type S struct { a i64 } invariant (s) s.a + s.a >= 0
func f(a i64) i64 requires a >= 0 ensures result == a {
    s := S{a: a}
    return s.a
}
func main() i64 { return f(1) }
`
	f := compileAndParseForGnoTest(t, "lean_leaves.ao", src)
	csrc, err := genC(f)
	if err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(t.TempDir(), "Out.lean")
	if _, err := exportLeanFileWithOptions(f, outPath, true); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	leanSrc := string(raw)
	for _, msg := range leanLeavesOut {
		if !strings.Contains(csrc, `"`+msg) {
			t.Errorf("the C program never stops with %q", msg)
		}
		if !strings.Contains(leanSrc, `"`+msg+`"`) {
			t.Errorf("export-lean does not say that it leaves out %q", msg)
		}
		if leanModelsStop(msg) {
			t.Errorf("leanModelsStop(%q) = true", msg)
		}
	}
	for _, msg := range []string{"", "division by zero", "integer overflow in a struct invariant"} {
		if !leanModelsStop(msg) {
			t.Errorf("leanModelsStop(%q) = false", msg)
		}
	}
}

// Calling a by-value method on a Ref[T] checks both nil and the borrow lock.
func TestRefValMethodChecksNilAndBorrow(t *testing.T) {
	src := `package main
type C struct { v i64  w i64 }
func (c C) get() i64 { return c.v }
func run_case(mode i64) i64 {
    if mode == 1 {
        var r Ref[C] = nil
        return r.get()
    }
    var r Ref[C] = new(C{v: 7, w: 2})
    var s Ref[C] = r
    var got i64 = 0
    with mut x := r.w {
        got = s.get()
        x = 3
    }
    return got
}
func main() i64 { return run_case(args_len()) }
`
	dir := t.TempDir()
	path := filepath.Join(dir, "ref_val_method.ao")
	u, _, d, stage := proveSource(path, src)
	if d != nil {
		t.Fatalf("%s: %s %s", stage, d.ErrorCode, d.Message)
	}
	bin := filepath.Join(dir, "prog")
	if err := buildNative(u.File, bin, nil); err != nil {
		t.Fatal(err)
	}
	outNil, err := exec.Command(bin).CombinedOutput()
	if err == nil || !strings.Contains(string(outNil), "nil Ref[T] dereference") {
		t.Fatalf("nil Ref by-value method: err=%v out=%q", err, outNil)
	}
	outBorrow, err := exec.Command(bin, "borrow").CombinedOutput()
	if err == nil || !strings.Contains(string(outBorrow), "exclusivity violation: cannot read Ref[T] while mutably borrowed") {
		t.Fatalf("borrowed Ref by-value method: err=%v out=%q", err, outBorrow)
	}
}

// An empty divisor interval (rlo >= 1, rhi == 0) in an unreachable branch must not panic proof_opt.
func TestProofOptEmptyDivisorRangeNoPanic(t *testing.T) {
	bb := map[string]bigIval{
		"a": {lo: big.NewInt(0), hi: big.NewInt(10)},
		"b": {lo: big.NewInt(1), hi: big.NewInt(0)},
	}
	vt := map[string]string{"a": "i64", "b": "i64"}
	divAtom := registerNIAAtom("div", linVar("a"), linVar("b"))
	modAtom := registerNIAAtom("mod", linVar("a"), linVar("b"))
	bigLinRange(linVar(divAtom), bb, vt)
	_, mhi, _, hiInf := bigLinRange(linVar(modAtom), bb, vt)
	if !hiInf && mhi.Sign() < 0 {
		t.Fatalf("mod on empty divisor interval produced negative upper bound %v", mhi)
	}
	src := `package main
func f(a i64, b i64) i64 {
    if a >= 0 && b >= 1 && b <= 0 {
        return (a / b) + (a % b) + 1
    }
    return 0
}
func main() i64 { return f(10, 2) }
`
	path := filepath.Join(t.TempDir(), "empty_div.ao")
	_, _, d, stage := proveSource(path, src)
	if d != nil {
		t.Fatalf("%s: %s %s", stage, d.ErrorCode, d.Message)
	}
}

// A switch whose later default arm returns must mark the joined exit incomplete so it cannot refute a true postcondition.
func TestProverSwitchLaterDefaultReturnNoSpuriousRefute(t *testing.T) {
	src := `package main
func claim(a i64, b i64) i64
    requires a == 100 && b == 1
    ensures result == 0
{
    c := 1 % a
    switch c * a {
    case 1:
    case 3:
    default:
        return 0
    }
    return 1
}
func main() i64 { return claim(100, 1) }
`
	path := filepath.Join(t.TempDir(), "switch_default_ret.ao")
	_, _, d, stage := proveSource(path, src)
	if d != nil {
		t.Fatalf("%s: unexpected diagnostic: %s %s", stage, d.ErrorCode, d.Message)
	}
}
