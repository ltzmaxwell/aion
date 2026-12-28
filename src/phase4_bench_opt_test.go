package main

import (
	"os"
	"strings"
	"testing"
)

func TestPhase4a_CowElisionBenchmarksAndNoProofOptGate(t *testing.T) {
	prev := noProofOptFlag
	defer func() { noProofOptFlag = prev }()

	for _, tc := range []struct {
		path       string
		minCowElid int
	}{
		{"../benchmarks/01_clearing_p99/main.ao", 7},
		{"../benchmarks/06_simd_scan/main.ao", 7},
	} {
		raw, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		// With --proof-opt (default): CoW elisions must fire!
		noProofOptFlag = false
		fOpt, d := parseFile(tc.path, string(raw))
		if d != nil || checkAndLower(fOpt) != nil {
			t.Fatalf("%s opt setup failed", tc.path)
		}
		if _, pd := proveFile(fOpt); pd != nil {
			t.Fatalf("%s opt prove: %v", tc.path, pd)
		}
		if _, err := genC(fOpt); err != nil {
			t.Fatalf("%s opt genC: %v", tc.path, err)
		}
		if fOpt.Elisions.Stats.CowElided < tc.minCowElid {
			t.Fatalf("%s: expected CowElided >= %d, got %d (kept=%d)", tc.path, tc.minCowElid, fOpt.Elisions.Stats.CowElided, fOpt.Elisions.Stats.CowKept)
		}

		// With --no-proof-opt: MUST disable all CoW elisions!
		noProofOptFlag = true
		fNo, d := parseFile(tc.path, string(raw))
		if d != nil || checkAndLower(fNo) != nil {
			t.Fatalf("%s noopt setup failed", tc.path)
		}
		if _, pd := proveFile(fNo); pd != nil {
			t.Fatalf("%s noopt prove: %v", tc.path, pd)
		}
		if _, err := genC(fNo); err != nil {
			t.Fatalf("%s noopt genC: %v", tc.path, err)
		}
		if fNo.Elisions.Stats.CowElided != 0 {
			t.Fatalf("%s: --no-proof-opt must have CowElided==0, got %d", tc.path, fNo.Elisions.Stats.CowElided)
		}
	}
}

// Claude Gate C3 Counterexample Regressions for Phase 4a CoW LICM!
func TestPhase4a_ClaudeC3CowCounterexamples(t *testing.T) {
	prev := noProofOptFlag
	defer func() { noProofOptFlag = prev }()

	// Counterexample 1: `defer` running on `return` inside loop aliases `dst` then mutates it.
	// `--no-proof-opt` and `--proof-opt` MUST BOTH return 1 (never 9!).
	srcDefer := `package main
func f(mut dst []i64, mut q []i64) i64 {
	defer dst[0] = 9
	defer q = dst
	var i i64 = 0
	while i < 1 {
		dst[0] = 1
		return 0
	}
	return 0
}
func main() i64 {
	var a []i64 = make([]i64, 1)
	var b []i64 = make([]i64, 1)
	_ = f(mut a, mut b)
	print_i64(b[0])
	return 0
}
`
	noProofOptFlag = false
	outOpt, err := compileAndRunR4(t, srcDefer, true)
	if err != nil || strings.TrimSpace(outOpt) != "1" {
		t.Fatalf("C3 #1 defer-in-loop opt failed: err=%v out=%q (want 1)", err, outOpt)
	}
	noProofOptFlag = true
	outNo, err := compileAndRunR4(t, srcDefer, false)
	if err != nil || strings.TrimSpace(outNo) != "1" {
		t.Fatalf("C3 #1 defer-in-loop noopt failed: err=%v out=%q (want 1)", err, outNo)
	}
	noProofOptFlag = false

	// Counterexample 2: Earlier RC-dropping assignment before write in loop MUST NOT hoist CoW above `b = c`.
	srcRCDrop := `package main
func main() i64 {
	var a []i64 = make([]i64, 10)
	var b []i64 = a
	var c []i64 = make([]i64, 1)
	var i i64 = 0
	while i < 1 {
		b = c
		a[0] = 7
		i = i + 1
	}
	print_i64(a[0])
	return 0
}
`
	f2, d := parseFile("c3_rcdrop.ao", srcRCDrop)
	if d != nil || checkAndLower(f2) != nil {
		t.Fatal("c3_rcdrop setup failed")
	}
	_, _ = proveFile(f2)
	c2, err := genC(f2)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c2, "do {") {
		t.Fatalf("C3 #2: CoW was unsafely hoisted across an RC-dropping assignment `b = c`")
	}
	out2, err := compileAndRunR4(t, srcRCDrop, true)
	if err != nil || strings.TrimSpace(out2) != "7" {
		t.Fatalf("C3 #2 run failed: err=%v out=%q", err, out2)
	}

	// Counterexample 3: Earlier unproven OOB write `o[k] = 1` MUST NOT allow hoisting `s`'s CoW before it.
	srcOOBOrder := `package main
func f(mut s []i64, k i64) i64 {
	var o []i64 = make([]i64, 1)
	var i i64 = 0
	while i < 1 {
		o[k] = 1
		s[0] = 1
		i = i + 1
	}
	return 0
}
func main() i64 {
	var a []i64 = make([]i64, 4)
	var b []i64 = a
	_ = f(mut a, 5)
	return b[0]
}
`
	f3, d := parseFile("c3_oob.ao", srcOOBOrder)
	if d != nil || checkAndLower(f3) != nil {
		t.Fatal("c3_oob setup failed")
	}
	_, _ = proveFile(f3)
	c3, err := genC(f3)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c3, "do {") {
		t.Fatalf("C3 #3: CoW for `s` was unsafely hoisted past earlier unproven OOB write `o[k] = 1`")
	}

	// Aliased SIMD store (`xor_and_sum(mut x, x, y)`) + 0-iteration loop (`len == 0`).
	srcSimdAlias := `package main
func xor_buf(mut dst []u8, a []u8) i64
	requires len(dst) == len(a)
{
	n := len(dst)
	var i i64 = 0
	while n - i >= 32
		invariant i >= 0 && i <= n
		invariant len(dst) == n
	{
		va := simd_load_u8x32(a, i)
		vx := simd_xor_u8x32(va, simd_splat_u8x32(u8(1)))
		simd_store_u8x32(mut dst, i, vx)
		i = i + 32
	}
	return i
}
func main() i64 {
	var x []u8 = make([]u8, 64)
	x[0] = u8(42)
	var orig []u8 = x
	_ = xor_buf(mut x, orig)
	var empty []u8 = make([]u8, 0)
	var empty2 []u8 = empty
	_ = xor_buf(mut empty, empty2)
	print_i64(i64(orig[0]) * 100 + i64(x[0]))
	return 0
}
`
	noProofOptFlag = false
	outS1, err := compileAndRunR4(t, srcSimdAlias, true)
	if err != nil || strings.TrimSpace(outS1) != "4243" {
		t.Fatalf("SIMD alias opt failed: err=%v out=%q (want 4243)", err, outS1)
	}
	noProofOptFlag = true
	outS2, err := compileAndRunR4(t, srcSimdAlias, false)
	if err != nil || strings.TrimSpace(outS2) != "4243" {
		t.Fatalf("SIMD alias noopt failed: err=%v out=%q (want 4243)", err, outS2)
	}
	noProofOptFlag = false
}

func TestPhase4b_PureRefReaderOptAndSoundness(t *testing.T) {
	prev := noProofOptFlag
	defer func() { noProofOptFlag = prev }()

	// 1. Verify Phase 4b fires on 02_tree_arena's check_tree under --proof-opt and is disabled under --no-proof-opt.
	raw, err := os.ReadFile("../benchmarks/02_tree_arena/main.ao")
	if err != nil {
		t.Fatal(err)
	}
	noProofOptFlag = false
	fOpt, d := parseFile("b02.ao", string(raw))
	if d != nil || checkAndLower(fOpt) != nil {
		t.Fatal("b02 opt setup failed")
	}
	_, _ = proveFile(fOpt)
	cOpt, err := genC(fOpt)
	if err != nil {
		t.Fatal(err)
	}
	ctStart := strings.LastIndex(cOpt, "static int64_t aion_fn_check_tree(")
	ctEnd := strings.Index(cOpt[ctStart:], "\nstatic int64_t aion_main(")
	ctBody := cOpt[ctStart : ctStart+ctEnd]
	if strings.Contains(ctBody, "aion_ref_TreeNode_inc") || strings.Contains(ctBody, "aion_ref_borrow_read") {
		t.Fatalf("Phase 4b failed to eliminate inc/borrow_read in check_tree:\n%s", ctBody)
	}
	if !strings.Contains(ctBody, "aion_ref_check_readable(") {
		t.Fatalf("Phase 4b expected aion_ref_check_readable in check_tree:\n%s", ctBody)
	}
	t.Logf("Phase 4b optimized check_tree:\n%s", ctBody)

	noProofOptFlag = true
	fNo, _ := parseFile("b02.ao", string(raw))
	_ = checkAndLower(fNo)
	_, _ = proveFile(fNo)
	cNo, _ := genC(fNo)
	ctStartNo := strings.LastIndex(cNo, "static int64_t aion_fn_check_tree(")
	if strings.Contains(cNo[ctStartNo:], "aion_ref_check_readable(") {
		t.Fatalf("Phase 4b must be disabled under --no-proof-opt")
	}
	noProofOptFlag = false

	// 2. Exclusivity trap MUST STILL FIRE when a child node is mutably borrowed (`with mut l := root.left`)!
	srcChildMut := `package main
type Node struct {
	v i64
	l Ref[Node]
}
func sum_nodes(n Ref[Node]) i64 {
	if is_nil(n) { return 0 }
	return wrap_add(n.v, sum_nodes(n.l))
}
func main() i64 {
	var leaf Ref[Node] = new(Node{v: 10, l: nil})
	var root Ref[Node] = new(Node{v: 1, l: leaf})
	with mut lm := leaf {
		_ = sum_nodes(root)
		lm.v = 20
	}
	return 0
}
`
	outTrap, errTrap := compileAndRunR4(t, srcChildMut, false)
	if errTrap == nil || !strings.Contains(strings.ToLower(outTrap), "exclusivity") {
		t.Fatalf("Phase 4b MUST preserve exclusivity trap on mutably borrowed child node: err=%v out=%q", errTrap, outTrap)
	}

	// 3. Fresh temp `new(Node{...})` passed to pureRefReader MUST still be freed (0 leaks under ASan!).
	// 4. Sibling mutating argument `read2(r, drop_r(mut r))` MUST still retain `r` (0 UAF under ASan!).
	srcLifetime := `package main
type Node struct {
	v i64
	l Ref[Node]
}
func sum_nodes(n Ref[Node]) i64 {
	if is_nil(n) { return 0 }
	return wrap_add(n.v, sum_nodes(n.l))
}
func read2(n Ref[Node], extra i64) i64 {
	if is_nil(n) { return extra }
	return wrap_add(n.v, extra)
}
func clear_child(mut p Ref[Node]) i64 {
	p.l = nil
	return 7
}
func main() i64 {
	a := sum_nodes(new(Node{v: 42, l: nil}))
	var root Ref[Node] = new(Node{v: 1, l: new(Node{v: 100, l: nil})})
	b := read2(root.l, clear_child(mut root))
	print_i64(a + b)
	return 0
}
`
	outLife, errLife := compileAndRunR4(t, srcLifetime, true)
	if errLife != nil || strings.TrimSpace(outLife) != "149" {
		t.Fatalf("Phase 4b lifetime/temp/sibling-mut test failed: err=%v out=%q (want 149)", errLife, outLife)
	}
}

// Claude Gate C4 re-review counterexample: string `+` allocates a heap temporary (`t + t`)
// even when wrapped in `len(t + t)`. Hoisting Slice_cow(&s) before `len(t + t)` would raise
// peak memory under `--max-mem-mb`, causing a false OOM. Verify loop CoW hoisting refuses it.
func TestPhase4a_NoHoistOverStringConcatTemp(t *testing.T) {
	src := `package main
func touch_after_concat(t str, mut s []u8) i64
	requires len(s) >= 1
{
	var total i64 = 0
	var i i64 = 0
	while i < 1
		invariant i >= 0 && i <= 1 && len(s) >= 1
	{
		n := len(t + t)
		s[0] = u8(1)
		total = wrap_add(total, n)
		i = i + 1
	}
	return total
}
func main() i64 {
	var t str = "abcd"
	var s []u8 = make([]u8, 4)
	var orig []u8 = s
	r := touch_after_concat(t, mut s)
	if r != 8 || i64(s[0]) != 1 || i64(orig[0]) != 0 {
		return 99
	}
	print_i64(r)
	return 0
}
`
	prev := noProofOptFlag
	noProofOptFlag = false
	defer func() { noProofOptFlag = prev }()

	f, pd := parseFile("cow_str_concat.ao", src)
	if pd != nil {
		t.Fatalf("parse: %s", pd.Message)
	}
	if cd := checkAndLower(f); cd != nil {
		t.Fatalf("check: %s", cd.Message)
	}
	if _, prd := proveFile(f); prd != nil {
		t.Fatalf("prove: %s", prd.Message)
	}
	cCode, err := genC(f)
	if err != nil {
		t.Fatalf("genC: %v", err)
	}
	idx := strings.LastIndex(cCode, "aion_fn_touch_after_concat(")
	if idx < 0 {
		t.Fatalf("missing aion_fn_touch_after_concat in generated C")
	}
	body := cCode[idx:]
	if strings.Contains(body, "AionSliceU8_set_nocow") || strings.Contains(body, "(void)AionSliceU8_cow") {
		t.Fatalf("MUST NOT hoist Slice_cow over string concat temporary `len(t + t)`; got:\n%s", body)
	}
	out, err := compileAndRunR4(t, src, true)
	if err != nil || strings.TrimSpace(out) != "8" {
		t.Fatalf("runtime check failed: err=%v out=%q (want 8)", err, out)
	}
}
