package main

import (
	"math"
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

// Relational overflow guards, b != -1 division guards, and MinInt64 comparisons must prove in nopanic functions.
func TestProverRelationalOverflowAndMinInt64(t *testing.T) {
	src := `package main
const MAX_I64 i64 = 9223372036854775807
const MIN_I64 i64 = -9223372036854775807 - 1

func gas_charge(used i64, cost i64) (i64, i64)
    nopanic
    requires used >= 0
    requires cost >= 0
    ensures r1 == 0 ==> r0 == used + cost
{
    if used >= MAX_I64 { return used, 1 }
    if cost > MAX_I64 - used { return MAX_I64, 1 }
    return used + cost, 0
}

func uvarint_ok(off i64, n_read i64, buf_len i64) bool
    nopanic
    requires buf_len >= 0
    ensures result ==> (off >= 0 && n_read >= 1 && n_read <= 10 && off + n_read <= buf_len)
{
    if off < 0 || off > buf_len || n_read < 1 || n_read > 10 { return false }
    if n_read > buf_len - off { return false }
    return true
}

func safe_div(a i64, b i64) (i64, i64)
    nopanic
    ensures (a < -9223372036854775807 && b == -1) ==> (r0 < -9223372036854775807 && r1 == 0)
{
    if b == 0 { return 0, 1 }
    if b == -1 {
        if a < -9223372036854775807 { return MIN_I64, 0 }
        return a / b, 0
    }
    return a / b, 0
}

func neg_non_min(a i64) i64
    nopanic
    requires a < 0
{
    lo := (-9223372036854775807) - 1
    if a == lo { return MAX_I64 }
    return 0 - a
}

func flow_refill(tokens i64, add i64, capacity i64) i64
    nopanic
    requires capacity >= 0
    requires tokens >= 0 && tokens <= capacity
    requires add >= 0
    ensures result >= tokens && result <= capacity
{
    if add >= capacity - tokens { return capacity }
    return tokens + add
}

func send_conserves(from_bal i64, to_bal i64, amount i64) (i64, i64)
    nopanic
    requires from_bal >= amount
    requires to_bal >= 0
    requires amount >= 1
    requires from_bal <= MAX_I64 - to_bal
    ensures r0 >= 0 && r1 >= 0 && r0 + r1 == from_bal + to_bal
{
    return from_bal - amount, to_bal + amount
}

func main() i64 {
    g, _ := gas_charge(10, 20)
    q, _ := safe_div(g, 3)
    a, b := send_conserves(10, 5, 3)
    if uvarint_ok(0, 2, 10) { return q + neg_non_min(-5) + flow_refill(1, 2, 10) + a + b }
    return 0
}
`
	path := filepath.Join(t.TempDir(), "rel_overflow.ao")
	_, obs, d, stage := proveSource(path, src)
	if d != nil {
		t.Fatalf("%s: unexpected diagnostic: %s %s", stage, d.ErrorCode, d.Message)
	}
	for _, ob := range obs {
		if ob.Status != "proven" {
			t.Errorf("unproven obligation %s (%s line %d): %s -> %s", ob.Fn, ob.Kind, ob.Line, ob.Claim, ob.Status)
		}
	}
}

// Hoisting a mut Ref[T] parameter into an orderEffects temporary must preserve mutRef lock downgrade,
// while an explicit user-written alias must still trap on exclusivity violation.
func TestOrderEffectsMutRefTempPreservesLock(t *testing.T) {
	src := `package main
type C struct { v i64 }
type M struct { n i64 }

func helper(mut c Ref[C], mut m Ref[M]) i64 {
    c.v = c.v + 1
    m.n = m.n + 1
    return m.n
}

func use_c(c Ref[C], x i64) i64 {
    return c.v + x
}

func outer(mut c Ref[C], mut m Ref[M]) i64 {
    return use_c(c, helper(mut c, mut m))
}

func user_alias(mut c Ref[C]) i64 {
    var alias = c
    return use_c(alias, 1)
}

func main() i64 {
    var c = new(C{v: 10})
    var m = new(M{n: 3})
    if args_len() > 1 {
        return user_alias(mut c)
    }
    return outer(mut c, mut m)
}
`
	dir := t.TempDir()
	path := filepath.Join(dir, "order_mutref.ao")
	u, _, d, stage := proveSource(path, src)
	if d != nil {
		t.Fatalf("%s: %s %s", stage, d.ErrorCode, d.Message)
	}
	bin := filepath.Join(dir, "prog")
	if err := buildNative(u.File, bin, nil); err != nil {
		t.Fatal(err)
	}
	outOk, err := exec.Command(bin).CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 15 {
		t.Fatalf("hoisted mutRef temp: err=%v out=%q, want exit 15", err, outOk)
	}
	outTrap, err := exec.Command(bin, "alias").CombinedOutput()
	if err == nil || !strings.Contains(string(outTrap), "exclusivity violation: cannot read Ref[T] while mutably borrowed") {
		t.Fatalf("user alias: err=%v out=%q, want exclusivity violation trap", err, outTrap)
	}
}

// proof_assert is erased at runtime like C and must not fail emit-gno looking for lowered arithmetic.
func TestEmitGnoErasesProofAssertArithmetic(t *testing.T) {
	src := `package main
func ok(a i64, b i64, lim i64) bool
    nopanic
    requires lim >= 0
{
    if a < 0 || a > lim || b < 1 || b > 10 { return false }
    if b > lim - a { return false }
    proof_assert(a + b <= lim)
    return true
}
func main() i64 {
    if ok(1, 2, 10) { return 1 }
    return 0
}
`
	harness := `package main
import "fmt"
func main() { fmt.Println(ok(1, 2, 10), ok(9, 2, 10)) }
`
	out, err := runEmittedGnoWithHarness(t, src, []string{"ok"}, harness)
	if err != nil {
		t.Fatalf("emit-gno / go run: %v\n%s", err, out)
	}
	if strings.TrimSpace(out) != "true false" {
		t.Fatalf("got %q, want %q", out, "true false")
	}
}

// map_has on a map[str, Ref[T]] must emit valid Go pointer types in _aion_map_has_*.
func TestEmitGnoMapHasRefValue(t *testing.T) {
	src := `package main
type Box struct { v i64 }
func has_key(m Map[str, Ref[Box]], k str) bool {
    return map_has(m, k)
}
func main() i64 {
    var m Map[str, Ref[Box]] = make(Map[str, Ref[Box]])
    map_set(mut m, "a", new(Box{v: 7}))
    if has_key(m, "a") {
        return 1
    }
    return 0
}
`
	harness := `package main
import "fmt"
func main() {
	m := map[string]*Box{"a": {v: 7}}
	fmt.Println(has_key(m, "a"), has_key(m, "b"))
}
`
	out, err := runEmittedGnoWithHarness(t, src, []string{"has_key"}, harness)
	if err != nil {
		t.Fatalf("emit-gno / go run: %v\n%s", err, out)
	}
	if strings.TrimSpace(out) != "true false" {
		t.Fatalf("got %q, want %q", out, "true false")
	}
}

// Imported certified functions indexing file_pread/tcp_read must lower slice/str bounds checks.
func TestImportedFilePreadIndexLowersBoundsCheck(t *testing.T) {
	dir := t.TempDir()
	libDir := filepath.Join(dir, "lib")
	if err := os.MkdirAll(libDir, 0755); err != nil {
		t.Fatal(err)
	}
	libSrc := `package lib
func ReadFirst(path str) i64 {
    fd := file_open(path, 0)
    if fd < 0 { return -1 }
    chunk := file_pread(fd, 0, 4)
    _ = file_close(fd)
    if len(chunk) == 0 { return 0 }
    return i64(chunk[0])
}
`
	if err := os.WriteFile(filepath.Join(libDir, "lib.ao"), []byte(libSrc), 0644); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main
import "./lib"
func main() i64 {
    return lib.ReadFirst("/nonexistent_aion_test_path")
}
`
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0644); err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "lib.cert.json")
	if _, errOut, rc := runAionc(t, dir, "check", "--emit-cert", certPath, libDir); rc != 0 {
		t.Fatalf("check lib: rc=%d %s", rc, errOut)
	}
	bin := filepath.Join(dir, "prog")
	if _, errOut, rc := runAionc(t, dir, "build", "--dep-cert", certPath, "-o", bin, mainPath); rc != 0 {
		t.Fatalf("build main importing file_pread: rc=%d %s", rc, errOut)
	}
}

// box.rng and box.refutes must not depend on Go's randomized map iteration order
// when intermediate partial sums cross MinInt64/MaxInt64 (e.g. a + b - 1 with a=MinInt64, b=1).
func TestBoxRngOrderIndependent(t *testing.T) {
	bx := box{
		"a": {lo: math.MinInt64, hi: math.MinInt64},
		"b": {lo: 1, hi: 1},
	}
	L := lin{c: map[string]int64{"a": 1, "b": 1}, k: -1}
	for i := 0; i < 200; i++ {
		lo, hi, loInf, hiInf := bx.rng(L)
		if loInf || hiInf || lo != math.MinInt64 || hi != math.MinInt64 {
			t.Fatalf("iter %d: rng=(%d,%d,%v,%v), want (MinInt64,MinInt64,false,false)", i, lo, hi, loInf, hiInf)
		}
		if !bx.refutes(cons{L: L, op: ">="}) {
			t.Fatalf("iter %d: box.refutes failed on a+b-1 >= 0", i)
		}
	}
}
