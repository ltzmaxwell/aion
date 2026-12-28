package main

import (
	"os"
	"os/exec"
	"path/filepath"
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
	mainIdx2 := strings.Index(c2, "int64_t aion_main(")
	if mainIdx2 < 0 {
		t.Fatal("c3_rcdrop missing aion_main")
	}
	if strings.Contains(c2[mainIdx2:], "do {") {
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
	fnIdx3 := strings.Index(c3, "int64_t aion_fn_f(")
	if fnIdx3 < 0 {
		t.Fatal("c3_oob missing aion_fn_f")
	}
	if strings.Contains(c3[fnIdx3:], "do {") {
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

// Claude Gate C4 item #3: Real runtime guard mutation self-test for Phase 4 (`cow_opt.go` and `ref_opt.go`).
// Proves that weakening or removing each key Phase 4 soundness guard produces an observable runtime
// divergence (corruption, missed exclusivity trap, or ASan heap-use-after-free) caught by our oracles.
func TestPhase4_GuardMutationSelfTest(t *testing.T) {
	cc, err := findCCompiler()
	if err != nil {
		t.Fatalf("findCCompiler: %v", err)
	}
	prev := noProofOptFlag
	noProofOptFlag = false
	defer func() { noProofOptFlag = prev }()

	compileAndRunC := func(name, cCode string, asan bool) (string, error) {
		td := t.TempDir()
		cPath := filepath.Join(td, name+".c")
		binPath := filepath.Join(td, name)
		if err := os.WriteFile(cPath, []byte(cCode), 0o600); err != nil {
			t.Fatal(err)
		}
		args := []string{"-O2", "-std=c11", "-ffp-contract=off", "-o", binPath, cPath, "-lm"}
		if asan {
			args = append([]string{"-fsanitize=address,undefined", "-fno-omit-frame-pointer"}, args...)
		}
		cmd := exec.Command(cc, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("cc %s failed: %v\n%s", name, err, string(out))
		}
		run := exec.Command(binPath)
		run.Env = append(os.Environ(), "AION_CHECK_LEAKS=1")
		out, err := run.CombinedOutput()
		return string(out), err
	}

	genOptC := func(name, src string) string {
		f, pd := parseFile(name+".ao", src)
		if pd != nil {
			t.Fatalf("parse %s: %s", name, pd.Message)
		}
		if cd := checkAndLower(f); cd != nil {
			t.Fatalf("check %s: %s", name, cd.Message)
		}
		if _, prd := proveFile(f); prd != nil {
			t.Fatalf("prove %s: %s", name, prd.Message)
		}
		cCode, err := genC(f)
		if err != nil {
			t.Fatalf("genC %s: %v", name, err)
		}
		return cCode
	}

	// Mutant P4-1 (cow_opt.go unique-local alias guard): removing CoW on an aliased local corrupts `orig[0]`.
	srcAlias := `package main
func main() i64 {
	var s []i64 = make([]i64, 4)
	s[0] = 1
	var orig []i64 = s
	s[0] = 9
	print_i64(orig[0])
	return 0
}
`
	cAlias := genOptC("p4_m1", srcAlias)
	if !strings.Contains(cAlias, "AionSliceI64_set(") && !strings.Contains(cAlias, "AionSliceI64_cow(") {
		t.Fatalf("P4-1 baseline must retain CoW on aliased slice")
	}
	baseOut1, baseErr1 := compileAndRunC("p4_m1_base", cAlias, false)
	if baseErr1 != nil || strings.TrimSpace(baseOut1) != "1" {
		t.Fatalf("P4-1 baseline failed: err=%v out=%q", baseErr1, baseOut1)
	}
	mutAlias := strings.ReplaceAll(cAlias, "AionSliceI64_set(&v_s,", "AionSliceI64_set_nocow(&v_s,")
	mutAlias = strings.ReplaceAll(mutAlias, "AionSliceI64_set_unchecked(&v_s,", "AionSliceI64_set_nocow_unchecked(&v_s,")
	mutAlias = strings.ReplaceAll(mutAlias, "AionSliceI64_cow(&v_s)", "v_s")
	if mutAlias == cAlias {
		t.Fatalf("P4-1 failed to inject CoW mutation into generated C")
	}
	mutOut1, _ := compileAndRunC("p4_m1_mut", mutAlias, false)
	if strings.TrimSpace(mutOut1) == "1" {
		t.Fatalf("P4-1 mutant SURVIVED: removing alias CoW guard still printed 1")
	}

	// Mutant P4-2 (cow_opt.go LICM defer-aliasing guard): hoisting CoW / forcing nocow in a loop
	// with `defer` aliasing (`defer dst[0] = 9; defer q = dst`) corrupts `b[0]` from 1 to 9!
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
	cDefer := genOptC("p4_m2", srcDefer)
	baseOut2, baseErr2 := compileAndRunC("p4_m2_base", cDefer, false)
	if baseErr2 != nil || strings.TrimSpace(baseOut2) != "1" {
		t.Fatalf("P4-2 baseline failed: err=%v out=%q", baseErr2, baseOut2)
	}
	mutDefer := strings.ReplaceAll(cDefer, "AionSliceI64_set(v_dst,", "AionSliceI64_set_nocow(v_dst,")
	mutDefer = strings.ReplaceAll(mutDefer, "AionSliceI64_set_unchecked(v_dst,", "AionSliceI64_set_nocow_unchecked(v_dst,")
	mutDefer = strings.ReplaceAll(mutDefer, "AionSliceI64_cow(v_dst)", "(*v_dst)")
	if mutDefer == cDefer {
		t.Fatalf("P4-2 failed to inject nocow mutation")
	}
	mutOut2, _ := compileAndRunC("p4_m2_mut", mutDefer, false)
	if strings.TrimSpace(mutOut2) == "1" {
		t.Fatalf("P4-2 mutant SURVIVED: forcing nocow in defer-aliased loop still printed 1")
	}

	// Mutant P4-3 (ref_opt.go `aion_ref_check_readable` guard): stripping the read-only exclusivity
	// check on pure Ref[T] fast-path calls causes a mutably borrowed child to succeed instead of trapping.
	srcExcl := `package main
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
	cExcl := genOptC("p4_m3", srcExcl)
	if !strings.Contains(cExcl, "aion_ref_check_readable(") {
		t.Fatalf("P4-3 baseline must emit aion_ref_check_readable on pure Ref fast path")
	}
	baseOut3, baseErr3 := compileAndRunC("p4_m3_base", cExcl, false)
	if baseErr3 == nil || !strings.Contains(strings.ToLower(baseOut3), "exclusivity") {
		t.Fatalf("P4-3 baseline must trap on exclusivity: err=%v out=%q", baseErr3, baseOut3)
	}
	sumIdx := strings.Index(cExcl, "static int64_t aion_fn_sum_nodes(")
	if sumIdx < 0 {
		t.Fatalf("P4-3 missing aion_fn_sum_nodes definition")
	}
	mutExcl := cExcl[:sumIdx] + strings.ReplaceAll(cExcl[sumIdx:], "aion_ref_check_readable(", "(void)(")
	mutOut3, mutErr3 := compileAndRunC("p4_m3_mut", mutExcl, false)
	if mutErr3 != nil && strings.Contains(strings.ToLower(mutOut3), "exclusivity") {
		t.Fatalf("P4-3 mutant SURVIVED: stripping aion_ref_check_readable still trapped on exclusivity")
	}

	// Mutant P4-4 (ref_opt.go sibling-mutating-arg retain guard): dropping the retain on `root.l`
	// when `clear_child(mut root)` frees `root.l` before `read2` runs triggers ASan heap-use-after-free.
	srcUAF := `package main
type Node struct {
	v i64
	l Ref[Node]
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
	var root Ref[Node] = new(Node{v: 1, l: new(Node{v: 100, l: nil})})
	print_i64(read2(root.l, clear_child(mut root)))
	return 0
}
`
	cUAF := genOptC("p4_m4", srcUAF)
	baseOut4, baseErr4 := compileAndRunC("p4_m4_base", cUAF, true)
	if baseErr4 != nil || strings.TrimSpace(baseOut4) != "107" {
		t.Fatalf("P4-4 baseline failed under ASan: err=%v out=%q", baseErr4, baseOut4)
	}
	// Strip the `AionStruct_Node_inc` on the sibling-mutated call arg inside `aion_fn_main`.
	mainIdx := strings.Index(cUAF, "int64_t aion_main(")
	if mainIdx < 0 {
		t.Fatalf("P4-4 missing aion_main")
	}
	mainBody := cUAF[mainIdx:]
	if !strings.Contains(mainBody, "aion_ref_Node_inc(") {
		t.Fatalf("P4-4 baseline main must retain root.l across clear_child(mut root); main:\n%s", mainBody)
	}
	mutMainBody := strings.Replace(mainBody, "aion_ref_Node_inc(", "(void)(", 1)
	mutMainBody = strings.Replace(mutMainBody, "aion_ref_Node_dec(", "(void)(", 1)
	mutUAF := cUAF[:mainIdx] + mutMainBody
	mutOut4, mutErr4 := compileAndRunC("p4_m4_mut", mutUAF, true)
	if mutErr4 == nil {
		t.Fatalf("P4-4 mutant SURVIVED under ASan: removing sibling-mut retain did not trigger UAF (out=%q)", mutOut4)
	}

	t.Logf("Phase 4 Guard Mutation Self-Test PASS: all 4 real Phase 4 guard mutants caught (alias_cow=%q!=1, defer_cow=%q!=1, excl_trap_lost=%v, sibling_uaf_caught=%v)",
		strings.TrimSpace(mutOut1), strings.TrimSpace(mutOut2), mutErr3 == nil, mutErr4 != nil)
}
