package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertViperRejects(t *testing.T, name, src string, wantIRSubstr string) {
	t.Helper()
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, name+".ao", src)
	if wantIRSubstr != "" && !strings.Contains(vpr, wantIRSubstr) {
		t.Fatalf("%s: expected Viper IR to contain %q\nVPR:\n%s", name, wantIRSubstr, vpr)
	}
	if !hasLiveNativeSilicon(t) {
		return
	}
	if vDiag == nil && (vInfo != nil && vInfo.Verdict == "verified") {
		t.Fatalf("%s: expected Viper verification to FAIL, but got verified!\nVPR:\n%s", name, vpr)
	}
}

func assertViperAccepts(t *testing.T, name, src string) {
	t.Helper()
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, name+".ao", src)
	if !hasLiveNativeSilicon(t) {
		return
	}
	if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
		t.Fatalf("%s: expected Viper verification to PASS, got diag=%+v info=%+v\nVPR:\n%s", name, vDiag, vInfo, vpr)
	}
}

// R2-C1-10: Unlowerable @pure ghost func must NOT emit an unchecked `ensures` axiom.
func TestBlindR2B2_PureUnlowerableNoAxiom(t *testing.T) {
	src := `package main

@pure ghost func fake_zero(x i64) i64
    ensures result == 0
{
    var y i64 = x
    y = 1
    return y
}

func oob_pure_axiom(x i64) i64 {
    xs := make([]i64, 1)
    ghost {
        y := fake_zero(x)
        proof_assert(y == 0)
    }
    return xs[0]
}
`
	assertViperRejects(t, "r2_c1_10_pure_assign", src, "__pure_body_check_")
}

// R2-C1-11: Ghost blocks / lemmas cannot call non-terminating functions or indirect closures.
func TestBlindR2B2_GhostCallsNonTerminating(t *testing.T) {
	srcSpin := `package main

func spin(x i64) i64
    ensures result == 0 && result == 1
{
    return spin(x)
}

func oob_ghost_spin() i64 {
    ghost {
        y := spin(0)
        proof_assert(y == 0)
    }
    xs := make([]i64, 1)
    return xs[1000]
}
`
	assertViperRejects(t, "r2_c1_11_ghost_spin", srcSpin, "ghost code cannot call non-terminating function")

	srcLoop := `package main

func spin_loop() i64
    ensures false
{
    for true {
    }
    return 0
}

func oob_ghost_loop() i64 {
    ghost {
        _ = spin_loop()
    }
    xs := make([]i64, 1)
    return xs[1000]
}
`
	assertViperRejects(t, "r2_c1_11_ghost_loop", srcLoop, "ghost code cannot call non-terminating function")

	// Positive sanity: legitimate terminating lemma without `decreases` anywhere in file still passes.
	srcOK := `package main

lemma nonneg_add(a i64, b i64)
    requires a >= 0 && b >= 0
    ensures a + b >= 0
{
    proof_assert(a + b >= 0)
}

func ok_ghost(a i64, b i64) i64
    requires a >= 0 && a <= 100 && b >= 0 && b <= 100
    ensures result >= 0
{
    ghost {
        nonneg_add(a, b)
    }
    return a + b
}
`
	assertViperAccepts(t, "r2_c1_11_ghost_ok", srcOK)
}

// R2-C1-12: Implicit narrowing integer assignments / returns / args must apply wrapI*/wrapU*.
func TestBlindR2B2_NarrowIntTruncation(t *testing.T) {
	srcAssign := `package main

func viper_narrow_oob(big i64) i64
    requires big == 255
{
    var idx i8 = 0
    idx = i8(big)
    xs := make([]i64, 300)
    return xs[idx]
}
`
	assertViperRejects(t, "r2_c1_12_narrow_assign", srcAssign, "wrapI8(")

	srcArg := `package main

func take_i8(idx i8) i64 {
    xs := make([]i64, 300)
    return xs[idx]
}

func call_narrow(big i64) i64
    requires big == 255
{
    return take_i8(i8(big))
}
`
	assertViperRejects(t, "r2_c1_12_narrow_arg", srcArg, "wrapI8(")
}

// R2-C1-13: Float `==`/`!=` in specs must lower to NaN-safe `fEq` / `(!fEq)`.
func TestBlindR2B2_FloatNaNInSpec(t *testing.T) {
	src := `package main

func oob_nan(c i64, x f64) i64
    requires c == 0 || x != x
{
    xs := make([]i64, 1)
    if c != 0 {
        return xs[1000]
    }
    return 0
}
`
	assertViperRejects(t, "r2_c1_13_nan_spec", src, "(!fEq(")
}

// R2-C1-14: Left-to-right operand evaluation must snapshot earlier operands before mutating calls.
func TestBlindR2B2_EvalOrderMutOperand(t *testing.T) {
	src := `package main

func clear_x(mut x i64) i64
    ensures result == 0
{
    x = 0
    return 0
}

func oob_viper_eval_order() i64 {
    xs := make([]i64, 1)
    var x i64 = 1000
    a := x - (clear_x(mut x) + x)
    return xs[a]
}
`
	assertViperRejects(t, "r2_c1_14_eval_order_bin", src, "__lhs_")

	srcArgs := `package main

func clear_x(mut x i64) i64
    ensures result == 0
{
    x = 0
    return 0
}

func sub2(a i64, b i64) i64
    requires a >= 0 && a <= 10000 && b >= 0 && b <= 10000
    ensures result == a - b
{
    return a - b
}

func oob_arg_eval_order() i64 {
    xs := make([]i64, 1)
    var x i64 = 1000
    a := sub2(x, clear_x(mut x))
    return xs[a]
}
`
	assertViperRejects(t, "r2_c1_14_eval_order_args", srcArgs, "__arg_")
}

// R2-C1-15: Multi-assign to a closure local must invalidate stale fnLitBindings.
func TestBlindR2B2_MultiAssignInvalidatesClosure(t *testing.T) {
	src := `package main

func pair_bad() (func(i64) i64, i64) {
    return func(x i64) i64 { return x + 1000 }, 0
}

func oob_multi_closure() i64 {
    xs := make([]i64, 1)
    var f func(i64) i64 = func(x i64) i64 { return x }
    var dummy i64 = 0
    f, dummy = pair_bad()
    return xs[f(0)]
}
`
	assertViperRejects(t, "r2_c1_15_multi_closure", src, "__aion_call_fn_")
}

// R2-C1-16: Mutex invariant must be asserted on make(Mutex[T], initVal) and unguarded rebinding blocked.
func TestBlindR2B2_MutexInitInvariantChecked(t *testing.T) {
	src := `package main

func oob_mutex_init() i64 {
    var mu Mutex[i64] invariant (v) v >= 0 && v < 1 = make(Mutex[i64], 1000)
    idx := mutex_get(mu)
    xs := make([]i64, 1)
    return xs[idx]
}
`
	assertViperRejects(t, "r2_c1_16_mutex_init", src, "mutex_init_inv")

	srcOK := `package main

func ok_mutex_init() i64 {
    var mu Mutex[i64] invariant (v) v >= 0 && v < 1 = make(Mutex[i64], 0)
    idx := mutex_get(mu)
    xs := make([]i64, 1)
    return xs[idx]
}
`
	assertViperAccepts(t, "r2_c1_16_mutex_init_ok", srcOK)
}

// R2-C1-17: Contracted local interface implemented by an imported struct must still emit Liskov refinement check.
func TestBlindR2B2_ImportedIfaceRefinement(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "aion.mod"), []byte("module testiface\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	depDir := filepath.Join(dir, "dep")
	if err := os.MkdirAll(depDir, 0o755); err != nil {
		t.Fatal(err)
	}
	depSrc := `package dep

type Bad struct {
    n i64
}

func (b Bad) Pick() i64 {
    return b.n
}

func MakeBad() Bad {
    return Bad{n: 1000}
}
`
	mainSrc := `package main

import "dep"

type Picker interface {
    Pick() i64
        ensures result >= 0 && result < 1
}

func oob_imported() i64 {
    var p Picker = dep.MakeBad()
    xs := make([]i64, 1)
    idx := p.Pick()
    return xs[idx]
}
`
	if err := os.WriteFile(filepath.Join(depDir, "dep.ao"), []byte(depSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Auto-prove dep and load main unit with resolved imports.
	depCerts, cleanup, d1, err := autoProveDeps(mainPath, nil)
	if cleanup != nil {
		defer cleanup()
	}
	if d1 != nil || err != nil {
		t.Fatalf("autoProveDeps: diag=%+v err=%v", d1, err)
	}
	u, d2, err := loadUnit(mainPath, depCerts)
	if d2 != nil || err != nil {
		t.Fatalf("loadUnit: diag=%+v err=%v", d2, err)
	}
	fMain := u.File
	if cd := checkFile(fMain); cd != nil {
		t.Fatalf("check main: %+v", cd)
	}
	emitted, err := emitViperWithSourceMap(fMain, ViperEmitOptions{CheckOverflow: true, ForVerify: true})
	if err != nil {
		t.Fatalf("emitViper: %v", err)
	}
	if !strings.Contains(emitted.Source, "__iface_refines_Picker_Bad_in_dep_Pick") {
		t.Fatalf("expected __iface_refines_Picker_Bad_in_dep_Pick for imported struct Bad implementing local Picker\nVPR:\n%s", emitted.Source)
	}
	if !hasLiveNativeSilicon(t) {
		return
	}
	cfg := defaultViperConfig()
	cfg.Enabled = true
	_, vInfo, _, vDiag := runViperVerify(fMain, cfg)
	if vDiag == nil && vInfo != nil && vInfo.Verdict == "verified" {
		t.Fatalf("expected imported interface refinement check to FAIL in live Silicon!\nVPR:\n%s", emitted.Source)
	}
}

// R2-C1-18: `--viper-fn` + `--viper-opt` with enum-wrapped contracted interface or invariant struct
// must check interface refinement and refuse unsafe elision.
func TestBlindR2B2_EnumViperOptElision(t *testing.T) {
	srcIface := `package main

type Picker interface {
    Pick() i64
        ensures result >= 0 && result < 1
}

type Bad struct {
    n i64
}

func (b Bad) Pick() i64 {
    return b.n
}

type Wrap enum {
    Hold(Picker),
    Empty
}

func oob_enum_iface(w Wrap) i64 {
    xs := make([]i64, 1)
    match w {
        Hold(p) => { return xs[p.Pick()] }
        Empty => { return 0 }
    }
    return 0
}
`
	f, d := parseFile("r2_c1_18_enum_iface.ao", srcIface)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("check: %+v", cd)
	}
	emitted, err := emitViperWithSourceMap(f, ViperEmitOptions{
		CheckOverflow: true,
		ForVerify:     true,
		OnlyFns:       map[string]bool{"oob_enum_iface": true},
	})
	if err != nil {
		t.Fatalf("emitViper: %v", err)
	}
	if !strings.Contains(emitted.Source, "__iface_refines_Picker_Bad_Pick") {
		t.Fatalf("expected --viper-fn on enum-wrapped interface to emit __iface_refines_Picker_Bad_Pick\nVPR:\n%s", emitted.Source)
	}

	// Also verify mergeViperElisions blocks elision for enum payloads containing invariant structs under --viper-fn!
	srcInv := `package main

type Pos struct {
    val i64
} invariant (p) p.val >= 0 && p.val < 1

type Box enum {
    Some(Pos),
    None
}

func oob_enum_inv(b Box) i64 {
    xs := make([]i64, 1)
    match b {
        Some(p) => { return xs[p.val] }
        None => { return 0 }
    }
    return 0
}
`
	f2, d2 := parseFile("r2_c1_18_enum_inv.ao", srcInv)
	if d2 != nil {
		t.Fatalf("parse inv: %+v", d2)
	}
	if cd := checkFile(f2); cd != nil {
		t.Fatalf("check inv: %+v", cd)
	}
	// Simulate verified-single-fn Viper result with partial scope (OnlyFns = oob_enum_inv).
	emitted2, err := emitViperWithSourceMap(f2, ViperEmitOptions{
		CheckOverflow: true,
		ForVerify:     true,
		OnlyFns:       map[string]bool{"oob_enum_inv": true},
	})
	if err != nil {
		t.Fatalf("emitViper inv: %v", err)
	}
	added := mergeViperElisions(f2, emitted2, &ViperInfo{
		Verdict:       "verified",
		CheckOverflow: true,
		Vacuity:       true,
		StrictAI:      true,
		Dropped:       0,
	})
	if added > 0 || (f2.Elisions != nil && f2.Elisions.SummaryStats().BoundsElided > 0) {
		t.Fatalf("mergeViperElisions must NOT elide bounds in oob_enum_inv when enum Box carries invariant struct Pos! added=%d", added)
	}
}

// R2-C1-20: Arithmetic inside `old(...)` in `ensures` must be checked for runtime overflow.
func TestBlindR2B2_OldInEnsuresOverflow(t *testing.T) {
	src := `package main

func old_ovf(mut x i64) i64
    ensures old(x + 1) > 0 || old(x + 1) <= 0
{
    x = 0
    return 0
}
`
	assertViperRejects(t, "r2_c1_20_old_ovf", src, "inI64(")
}

// R2-C1-21: `cap(xs)` must NOT assume congruence on equal-length slices, and must pass strict-AI gate.
func TestBlindR2B2_CapNoCongruence(t *testing.T) {
	srcBad := `package main

func oob_cap_congruence() i64 {
    var xs []i64 = make([]i64, 0)
    push(mut xs, 1)
    push(mut xs, 2)
    push(mut xs, 3)
    ys := make([]i64, 3)
    if cap(xs) != cap(ys) {
        return ys[1000]
    }
    return 0
}
`
	assertViperRejects(t, "r2_c1_21_cap_congruence", srcBad, "__aion_cap_val")

	// Positive sanity: legitimate `cap(xs) >= len(xs)` still passes strict-AI + live Silicon.
	srcOK := `package main

func ok_cap_ge_len(xs []i64) i64
    ensures result >= len(xs)
{
    return cap(xs)
}
`
	assertViperAccepts(t, "r2_c1_21_cap_ok", srcOK)
}
