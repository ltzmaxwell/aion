package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildAndRunA2(t *testing.T, name, src string, extraEnv ...string) (string, int) {
	t.Helper()
	td := t.TempDir()
	aoPath := filepath.Join(td, name+".ao")
	binPath := filepath.Join(td, name+"_bin")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(aoPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit(%s): err=%v diag=%+v", name, err, diag)
	}
	if cd := checkFileEx(u.File, false); cd != nil {
		t.Fatalf("checkFile(%s): %+v", name, cd)
	}
	if err := buildNative(u.File, binPath, nil); err != nil {
		t.Fatalf("buildNative(%s): %v", name, err)
	}
	cmd := exec.Command(binPath)
	cmd.Env = append(os.Environ(), "AION_CHECK_LEAKS=1")
	cmd.Env = append(cmd.Env, extraEnv...)
	out, runErr := cmd.CombinedOutput()
	rc := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			rc = ee.ExitCode()
		} else {
			t.Fatalf("run(%s): %v", name, runErr)
		}
	}
	return string(out), rc
}

// R2-C2-01: Assigning incompatible concrete types (e.g. Map = 42, Slice = 42, str = 42)
// must be rejected with E200_TYPE_ERROR at check time rather than emitting raw pointer casts in C.
func TestBlindR2A2_TypeConfusionRejected(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "i64_to_map",
			src: `package main
func main() i64 {
    var m Map[str, str] = make(Map[str, str])
    m = 42
    return 0
}
`,
		},
		{
			name: "i64_to_slice",
			src: `package main
func main() i64 {
    var xs []i64 = make([]i64, 1)
    xs = 42
    return 0
}
`,
		},
		{
			name: "i64_to_str",
			src: `package main
func main() i64 {
    var s str = "ok"
    s = 42
    return 0
}
`,
		},
		{
			name: "map_value_mismatch",
			src: `package main
func main() i64 {
    var m1 Map[str, str] = make(Map[str, str])
    var m2 Map[str, i64] = make(Map[str, i64])
    m1 = m2
    return 0
}
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, pd := parseFile(tc.name+".ao", tc.src)
			if pd != nil {
				t.Fatalf("parseFile: %+v", pd)
			}
			cd := checkFileEx(f, false)
			if cd == nil || cd.ErrorCode != "E200_TYPE_ERROR" {
				t.Fatalf("expected E200_TYPE_ERROR, got %+v", cd)
			}
		})
	}
}

// R2-C2-02: Evaluation-order Heap-UAF protection across slice index read/write, subslice,
// map_set, push, append, string concat, and Ref[T] field assign when RHS/index mutates the container.
func TestBlindR2A2_EvalOrderNoUAFAndZeroLeaks(t *testing.T) {
	src := `package main

type Cell struct { v i64 }

func replace_slice_i64(mut xs []i64) i64 {
    xs = make([]i64, 1)
    xs[0] = 99
    return 77
}

func replace_slice_str_idx(mut xs []str) i64 {
    xs = make([]str, 1)
    xs[0] = "fresh-" + "read"
    return 0
}

func replace_slice_str_hi(mut xs []str) i64 {
    xs = make([]str, 1)
    xs[0] = "fresh-" + "slice"
    return 1
}

func replace_map_i64(mut m Map[str, i64]) i64 {
    m = make(Map[str, i64])
    return 555
}

func replace_str(mut s str) str {
    s = "brand-" + "new"
    return "-tail"
}

func main() i64 {
    // 1. IndexAssignStmt RHS mutates slice
    var xs []i64 = make([]i64, 4)
    xs[0] = 1
    xs[0] = replace_slice_i64(mut xs)
    assert(xs[0] == 77)

    // 2. IndexExpr index mutates slice
    var ss []str = make([]str, 4)
    ss[0] = "old-" + "read"
    got := ss[replace_slice_str_idx(mut ss)]
    assert(got == "fresh-read")

    // 3. SliceExpr hi mutates slice
    var ss2 []str = make([]str, 4)
    ss2[0] = "old-" + "slice"
    sub := ss2[0:replace_slice_str_hi(mut ss2)]
    assert(sub[0] == "fresh-slice")

    // 4. map_set value mutates map
    var m Map[str, i64] = make(Map[str, i64])
    _ = map_set(m, "old", 1)
    _ = map_set(m, "k", replace_map_i64(mut m))
    assert(map_get(m, "k") == 555)

    // 5. push value mutates slice
    var ps []i64 = make([]i64, 0)
    ps = append(ps, 1)
    _ = push(mut ps, replace_slice_i64(mut ps))
    assert(ps[len(ps)-1] == 77)

    // 6. non-self append value mutates slice
    var as []i64 = make([]i64, 0)
    as = append(as, 1)
    ys := append(as, replace_slice_i64(mut as))
    assert(ys[len(ys)-1] == 77)

    // 7. str concat RHS mutates LHS string
    var s str = "original-" + "heap-allocated"
    s = s + replace_str(mut s)
    assert(s == "original-heap-allocated-tail")

    // 8. Ref[T] field assign RHS reassigns Ref via scoped closure
    var r Ref[Cell] = new(Cell{v: 1})
    var cb scoped func() i64 = func() i64 {
        r = new(Cell{v: 2})
        return 999
    }
    r.v = cb()
    assert(r.v == 999)

    print_str("EVAL_ORDER_OK")
    return 0
}
`
	out, rc := buildAndRunA2(t, "eval_order", src)
	if rc != 0 || !strings.Contains(out, "EVAL_ORDER_OK") {
		t.Fatalf("eval_order failed rc=%d out=%s", rc, out)
	}
}

// R2-C2-03 & R2-C2-04 & R2-C2-05: Scoped closure escape via `with mut`, !Send closure smuggling
// via `mut` param or `with mut`, and generic nested container !Send (Chan[Wrap[Map[str, Ref[Cell]]]]).
func TestBlindR2A2_ScopedAndNonSendConcurrencySoundness(t *testing.T) {
	cases := []struct {
		name     string
		wantCode string
		src      string
	}{
		{
			name:     "scoped_with_mut_escape",
			wantCode: "E105_SCOPED_ESCAPE",
			src: `package main
func main() i64 {
    var cb scoped func() i64 = func() i64 { return 0 }
    if true {
        var inner i64 = 42
        with mut f := cb {
            f = func() i64 {
                inner = inner + 1
                return inner
            }
        }
    }
    return cb()
}
`,
		},
		{
			name:     "nonsend_mut_param",
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
			src: `package main
type Cell struct { v i64 }
func install(mut dst func() i64, r Ref[Cell]) {
    dst = func() i64 { return r.v }
}
func main() i64 {
    var r Ref[Cell] = new(Cell{v: 1})
    var cb func() i64 = func() i64 { return 0 }
    install(mut cb, r)
    t1 := thread_spawn(cb)
    return thread_join(t1)
}
`,
		},
		{
			name:     "nonsend_with_mut",
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
			src: `package main
type Cell struct { v i64 }
func main() i64 {
    var r Ref[Cell] = new(Cell{v: 1})
    var cb func() i64 = func() i64 { return 0 }
    with mut f := cb {
        f = func() i64 { return r.v }
    }
    t1 := thread_spawn(cb)
    return thread_join(t1)
}
`,
		},
		{
			name:     "generic_nested_map_ref_chan",
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
			src: `package main
type Cell struct { v i64 }
type Wrap[T] struct { items []T }
func main() i64 {
    ch := make(Chan[Wrap[Map[str, Ref[Cell]]]], 2)
    return len(make([]i64, 0)) + chan_len(ch)
}
`,
		},
		{
			name:     "generic_nested_slice_ref_chan",
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
			src: `package main
type Cell struct { v i64 }
type Wrap[T] struct { items []T }
func main() i64 {
    ch := make(Chan[Wrap[[]Ref[Cell]]], 2)
    return chan_len(ch)
}
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, pd := parseFile(tc.name+".ao", tc.src)
			if pd != nil {
				t.Fatalf("parseFile: %+v", pd)
			}
			if md := monomorphizeFile(f); md != nil {
				t.Fatalf("monomorphizeFile: %+v", md)
			}
			cd := checkFileEx(f, false)
			if cd == nil || cd.ErrorCode != tc.wantCode {
				t.Fatalf("expected %s, got %+v", tc.wantCode, cd)
			}
		})
	}
}

// R2-C2-06: Direct `with [mut] c := r` on Ref[T] acquires borrow locks (trapping simultaneous with mut)
// and reborrows/downgrades cleanly on `mut Ref[T]` parameters.
func TestBlindR2A2_DirectWithRefBorrowLocking(t *testing.T) {
	validSrc := `package main
type Box struct { v i64 }
func mutate_via_with(mut r Ref[Box]) i64 {
    with mut c := r {
        c.v = 88
    }
    with ro := r {
        return ro.v
    }
    return 0
}
func main() i64 {
    var r Ref[Box] = new(Box{v: 0})
    v := mutate_via_with(mut r)
    assert(v == 88)
    print_i64(v)
    return 0
}
`
	out, rc := buildAndRunA2(t, "with_ref_valid", validSrc)
	if rc != 0 || !strings.Contains(out, "88") {
		t.Fatalf("valid with [mut] on mut Ref[T] failed: rc=%d out=%s", rc, out)
	}

	aliasSrc := `package main
type Box struct { v i64 }
func main() i64 {
    var r Ref[Box] = new(Box{v: 1})
    var r2 Ref[Box] = r
    with mut c := r {
        with mut d := r2 {
            c.v = 10
            d.v = 20
        }
    }
    return 0
}
`
	out2, rc2 := buildAndRunA2(t, "with_ref_alias", aliasSrc)
	if rc2 == 0 || !strings.Contains(out2, "exclusivity violation") {
		t.Fatalf("expected simultaneous with mut on aliased Ref[T] to trap, got rc=%d out=%s", rc2, out2)
	}
}

// R2-C2-07: Early return inside `with mut` releases inner Mutex/Ref locks BEFORE running defers (no deadlock),
// defer rejects return/break/continue and block-scoped locals, and defer disables postcond elision.
func TestBlindR2A2_DeferOrderingControlFlowAndEnsures(t *testing.T) {
	// 1. Defer registered before `with mut` Mutex must NOT deadlock on early return inside `with mut`.
	noDeadlockSrc := `package main
func f(mu Mutex[i64]) i64 {
    defer print_i64(mutex_get(mu))
    with mut v := mu {
        v = 77
        return 1
    }
    return 0
}
func main() i64 {
    mu := make(Mutex[i64], 0)
    _ = f(mu)
    return 0
}
`
	done := make(chan string, 1)
	go func() {
		out, rc := buildAndRunA2(t, "defer_mutex_order", noDeadlockSrc)
		if rc != 0 {
			done <- "FAIL:" + out
		} else {
			done <- "OK:" + out
		}
	}()
	select {
	case msg := <-done:
		if !strings.HasPrefix(msg, "OK:") || !strings.Contains(msg, "77") {
			t.Fatalf("defer_mutex_order failed: %s", msg)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("defer_mutex_order deadlocked!")
	}

	// 2. Defer rejects return, break, continue, and block-scoped locals at check time.
	badDefers := []struct {
		name string
		src  string
	}{
		{"defer_return", "package main\nfunc main() i64 { defer return 1\n return 0 }\n"},
		{"defer_break", "package main\nfunc main() i64 { var i i64 = 0\n for i < 2 { defer break\n i = i + 1 }\n return i }\n"},
		{"defer_block_local", "package main\nfunc main() i64 { if true { s := \"hi\"\n defer print_str(s) }\n return 0 }\n"},
	}
	for _, tc := range badDefers {
		f, pd := parseFile(tc.name+".ao", tc.src)
		if pd != nil {
			t.Fatalf("parseFile(%s): %+v", tc.name, pd)
		}
		if cd := checkFileEx(f, false); cd == nil || cd.ErrorCode != "E200_TYPE_ERROR" {
			t.Fatalf("%s: expected E200_TYPE_ERROR, got %+v", tc.name, cd)
		}
	}

	// 3. Defer mutating a `mut` param must NOT have postcondition elided.
	deferEnsuresSrc := `package main
func f(mut x i64) i64
    ensures x == old(x) + 1
{
    defer x = x - 100
    x = x + 1
    return x
}
func main() i64 {
    var x i64 = 10
    _ = f(mut x)
    return 0
}
`
	outE, rcE := buildAndRunA2(t, "defer_ensures", deferEnsuresSrc)
	if rcE == 0 || !strings.Contains(outE, "postcondition failed") {
		t.Fatalf("expected defer violating ensures to trap at runtime, got rc=%d out=%s", rcE, outE)
	}
}

// R2-C2-08: All 5 `@secret` non-interference bypasses must be rejected with E109_SECRET_FLOW_LEAK.
func TestBlindR2A2_SecretFlowHardening(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "secret_loop_break",
			src: `package main
func leak(io IO, @secret pin i64) i64 {
    var pub i64 = 0
    var i i64 = 0
    for i < 10 {
        if i == pin { break }
        pub = pub + 1
        i = i + 1
    }
    _ = io.println(i64_to_str(pub))
    return pub
}
func main(o OS) i64 {
    @secret var p i64 = 3
    return leak(o.io(), p)
}
`,
		},
		{
			name: "secret_loop_continue",
			src: `package main
func leak(@secret pin i64) i64 {
    var pub i64 = 0
    var i i64 = 0
    for i < 10 {
        i = i + 1
        if i <= pin { continue }
        pub = pub + 1
    }
    return pub
}
func main() i64 {
    @secret var p i64 = 3
    return leak(p)
}
`,
		},
		{
			name: "secret_void_return",
			src: `package main
func leak(mut out i64, @secret b bool) {
    if b { return }
    out = 1
}
func main() i64 {
    @secret var b bool = false
    var pub i64 = 0
    leak(mut pub, b)
    return pub
}
`,
		},
		{
			name: "secret_interface_method",
			src: `package main
type Sink interface { send(io IO, s str) }
type Printer struct { id i64 }
func (p Printer) send(io IO, s str) { _ = io.println(s) }
func leak(io IO, snk Sink, @secret key str) { snk.send(io, key) }
func main(o OS) i64 {
    @secret var k str = "SEC"
    var s Sink = Printer{id: 1}
    leak(o.io(), s, k)
    return 0
}
`,
		},
		{
			name: "secret_with_cap",
			src: `package main
func leak(o OS, @secret key str) {
    with out := o.io() {
        _ = out.println(key)
    }
}
func main(o OS) i64 {
    @secret var k str = "SEC"
    leak(o, k)
    return 0
}
`,
		},
		{
			name: "secret_closure_pc",
			src: `package main
func leak(cb scoped func(), @secret b bool) {
    if b { cb() }
}
func main() i64 {
    @secret var b bool = true
    var pub i64 = 0
    leak(func() { pub = 99 }, b)
    return pub
}
`,
		},
		{
			name: "secret_local_inside_closure",
			src: `package main
func main(o OS) i64 {
    io := o.io()
    f := func(out IO) {
        @secret var k str = "SECRET"
        _ = out.println(k)
    }
    f(io)
    return 0
}
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, pd := parseFile(tc.name+".ao", tc.src)
			if pd != nil {
				t.Fatalf("parseFile: %+v", pd)
			}
			cd := checkFileEx(f, false)
			if cd == nil || cd.ErrorCode != "E109_SECRET_FLOW_LEAK" {
				t.Fatalf("expected E109_SECRET_FLOW_LEAK, got %+v", cd)
			}
		})
	}
}

// R2-C2-09 & R2-C2-10 & R2-C1-19: Multi-return runtime `ensures` checks, C11 struct/enum ordering,
// mut-param closure invocation, generic scoped func mangling, and preservation of ResourceInv/Invariants.
func TestBlindR2A2_MultiRetEnsuresC11OrderAndGenericsContracts(t *testing.T) {
	// 1. Multi-return runtime ensures MUST trap on violation!
	multiRetSrc := `package main
func bad_multi(s str) (i64, str)
    ensures len(r1) == 100
{
    return 1, s
}
func main() i64 {
    a, b := bad_multi("short")
    return a + len(b)
}
`
	outM, rcM := buildAndRunA2(t, "multiret_ensures", multiRetSrc)
	if rcM == 0 || !strings.Contains(outM, "postcondition failed") {
		t.Fatalf("expected multi-return ensures violation to trap, got rc=%d out=%s", rcM, outM)
	}

	// 2. Struct embedding enum, forward-referenced enums, mut fn param call, and generic scoped vs non-scoped mangling.
	c11Src := `package main

enum Outer {
    Wrap(Inner)
    None
}

enum Inner {
    Val(str)
    Zero
}

type Holder struct {
    e Outer
}

func run_fn(mut f func() i64) i64 {
    return f()
}

func pass_through[T](f T) i64 {
    return 1
}

func main() i64 {
    h := Holder{e: Outer.Wrap(Inner.Val("ok-" + "c11"))}
    match h.e {
        Outer.Wrap(in) => {
            match in {
                Inner.Val(s) => { assert(s == "ok-c11") }
                Inner.Zero => { assert(false) }
            }
        }
        Outer.None => { assert(false) }
    }
    var cb func() i64 = func() i64 { return 7 }
    assert(run_fn(mut cb) == 7)

    var x i64 = 10
    _ = pass_through[func(i64) i64](func(a i64) i64 { return a })
    var sf scoped func(i64) i64 = func(a i64) i64 {
        x = x + a
        return x
    }
    _ = pass_through[scoped func(i64) i64](sf)
    print_str("C11_ORDER_OK")
    return 0
}
`
	outC, rcC := buildAndRunA2(t, "c11_order", c11Src)
	if rcC != 0 || !strings.Contains(outC, "C11_ORDER_OK") {
		t.Fatalf("c11_order failed: rc=%d out=%s", rcC, outC)
	}

	// 3. R2-C1-19: Monomorphization MUST preserve Chan/Mutex ResourceInv, Func FnContracts, and generic Struct Invariants!
	genInvSrc := `package main

type Pos[T] struct {
    n   i64
    val T
}
invariant (p) p.n > 0

func id[T](x T) T { return x }

func uses_contracts(
    ch Chan[i64] invariant (v) v >= 0,
    f func(x i64) i64 requires x > 0 ensures result >= x,
) i64 {
    p := Pos[str]{n: id[i64](5), val: "ok"}
    return f(p.n) + chan_len(ch)
}

func main() i64 { return 0 }
`
	f, pd := parseFile("gen_inv.ao", genInvSrc)
	if pd != nil {
		t.Fatalf("parseFile: %+v", pd)
	}
	if md := monomorphizeFile(f); md != nil {
		t.Fatalf("monomorphizeFile: %+v", md)
	}
	foundPosInv := false
	for _, sd := range f.Structs {
		if sd.Name == "Pos__str" && len(sd.Invariants) == 1 {
			foundPosInv = true
		}
	}
	if !foundPosInv {
		t.Fatalf("expected monomorphized Pos__str to retain its struct invariant")
	}
	for _, fn := range f.Funcs {
		if fn.Name == "uses_contracts" {
			if fn.Params[0].Type.ResourceInv == nil {
				t.Fatalf("monomorphizeFile dropped Chan ResourceInv on concrete function")
			}
			if len(fn.Params[1].Type.FnContracts) != 2 {
				t.Fatalf("monomorphizeFile dropped Func FnContracts: got %d", len(fn.Params[1].Type.FnContracts))
			}
		}
	}
}
