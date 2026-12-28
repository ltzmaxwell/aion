package main

import (
	"strings"
	"testing"
)

// Blind R4 (T3 High #2a): IndexAssignStmt with mutating RHS must NOT elide bounds check on stale slice length.
func TestBlindR4_ProverStaleBaseLengthIndexAssignTraps(t *testing.T) {
	src := `package main
func clear(mut s []i64) i64 {
	s = make([]i64, 0)
	return 999
}
func main() i64 {
	var xs []i64 = make([]i64, 10)
	xs[5] = clear(mut xs)
	return xs[0]
}
`
	out, err := compileAndRunR4(t, src, true)
	if err == nil || !strings.Contains(out, "out of bounds") {
		t.Fatalf("expected runtime bounds trap (not OOB write), got err=%v out=%q", err, out)
	}
}

// Blind R4 (T3 High #2b): push(xs, mutating_rhs) must NOT compute len(xs) from stale pre-arg length.
func TestBlindR4_ProverStaleBaseLengthPushRejectsNopanicAndTraps(t *testing.T) {
	src := `package main
func clear_val(mut s []i64) i64
	nopanic
{
	s = make([]i64, 0)
	return 42
}
func bad() i64
	nopanic
{
	var xs []i64 = make([]i64, 10)
	_ = push(xs, clear_val(mut xs))
	return xs[5]
}
func main() i64 {
	return bad()
}
`
	f, d := parseFile("stale_push.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %v", d)
	}
	if cd := checkAndLower(f); cd != nil {
		t.Fatalf("check failed: %v", cd)
	}
	obs, pd := proveFile(f)
	if pd != nil {
		t.Fatalf("prove failed: %v", pd)
	}
	if nd := settleNopanic(f, obs, nil); nd == nil {
		t.Fatalf("expected nopanic to be REJECTED for bad() (xs[5] traps after push(xs, clear_val(mut xs)))")
	}

	// Without `nopanic`, default --proof-opt must STILL trap with bounds check (no heap OOB read).
	srcRun := strings.Replace(src, "\tnopanic\n{\n\tvar xs", "{\n\tvar xs", 1)
	out, err := compileAndRunR4(t, srcRun, true)
	if err == nil || !strings.Contains(out, "out of bounds") {
		t.Fatalf("expected runtime bounds trap after push(xs, clear_val(mut xs)), got err=%v out=%q", err, out)
	}
}

// Blind R4 (T3 High #2c): IndexExpr & SIMD store with mutating arg must NOT elide bounds check on stale length.
func TestBlindR4_ProverStaleBaseLengthIndexReadAndSimdTraps(t *testing.T) {
	srcRead := `package main
func clear_idx(mut s []i64) i64 {
	s = make([]i64, 0)
	return 5
}
func main() i64 {
	var xs []i64 = make([]i64, 10)
	return xs[clear_idx(mut xs)]
}
`
	out, err := compileAndRunR4(t, srcRead, true)
	if err == nil || !strings.Contains(out, "out of bounds") {
		t.Fatalf("expected runtime bounds trap on xs[clear_idx(mut xs)], got err=%v out=%q", err, out)
	}

	srcSimd := `package main
func clear_vec(mut b []u8) u8x16 {
	b = make([]u8, 0)
	return simd_splat_u8x16(u8(7))
}
func main() i64 {
	var buf []u8 = make([]u8, 32)
	_ = simd_store_u8x16(mut buf, 0, clear_vec(mut buf))
	return 0
}
`
	outSimd, errSimd := compileAndRunR4(t, srcSimd, true)
	if errSimd == nil || !strings.Contains(outSimd, "bounds check failed") {
		t.Fatalf("expected SIMD store bounds trap after clear_vec(mut buf), got err=%v out=%q", errSimd, outSimd)
	}
}

// Blind R4 (T3 High #5): Builtin `nopanic` must not certify push/map_set/map_del that violates enclosing struct invariant.
func TestBlindR4_NopanicRejectsPushViolatingStructRule(t *testing.T) {
	src := `package main
type S struct {
	xs []i64
} invariant (s) len(s.xs) <= 1
type Outer struct { s S }
func bad() i64
	nopanic
{
	var o Outer = Outer{s: S{xs: make([]i64, 1)}}
	_ = push(o.s.xs, 42)
	return 0
}
`
	f, d := parseFile("push_rule.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %v", d)
	}
	if cd := checkAndLower(f); cd != nil {
		t.Fatalf("check failed: %v", cd)
	}
	obs, pd := proveFile(f)
	if pd != nil {
		t.Fatalf("prove failed: %v", pd)
	}
	if nd := settleNopanic(f, obs, nil); nd == nil {
		t.Fatalf("expected nopanic to be REJECTED when push(o.s.xs, 42) can violate struct invariant of S")
	}
}

// Blind R4 (T3 High #4 + Low #3): Viper emits runtime trap safety for invariant, requires, and all ensures forms;
// mergeViperElisions requires info.StrictAI == true.
func TestBlindR4_ViperSpecRuntimeSafetyAndStrictAI(t *testing.T) {
	src := `package main
func boom_inv(x i64) i64 {
	var i i64 = 0
	while i < 1
		invariant x + 1 > x
	{
		i = i + 1
	}
	return i
}
func boom_req(x i64) i64
	requires x + 1 > x
{
	return x
}
func boom_ens_narrow(a i8) i8
	ensures 1 + a > a
{
	return a
}
func boom_ens_uneg(u u64) u64
	ensures -u == -u
{
	return u
}
func boom_ens_shift(n i64) i64
	ensures (1 << n) == (1 << n)
{
	return n
}
func boom_ens_idx(xs []i64, i i64) i64
	ensures xs[i] == xs[i]
{
	return i
}
`
	f, d := parseFile("vpr_safety.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %v", d)
	}
	if cd := checkAndLower(f); cd != nil {
		t.Fatalf("check failed: %v", cd)
	}
	emitted, err := emitViperWithSourceMap(f, ViperEmitOptions{ForVerify: true, CheckOverflow: true})
	if err != nil {
		t.Fatalf("emitViper failed: %v", err)
	}
	vpr := emitted.Source
	wants := []struct {
		label string
		sub   string
	}{
		{"invariant overflow", "invariant inI64((x) + (1))"},
		{"requires overflow", "requires inI64((x) + (1))"},
		{"narrow ensures overflow (1 + a:i8)", "assert inI8((1) + (a))"},
		{"unsigned unary neg ensures", "assert (u) == 0"},
		{"shift range ensures", "assert (n) >= 0 && (n) < 64"},
		{"index bounds ensures", "assert 0 <= (i) && (i) < |xs|"},
	}
	for _, w := range wants {
		if !strings.Contains(vpr, w.sub) {
			t.Errorf("missing %s (%q) in emitted Viper IVL:\n%s", w.label, w.sub, vpr)
		}
	}

	// Verify mergeViperElisions refuses runs with StrictAI == false.
	info := &ViperInfo{
		Verdict:       "verified",
		CheckOverflow: true,
		Vacuity:       true,
		StrictAI:      false,
		VerifiedFns:   emitted.EmittedFns,
	}
	if got := mergeViperElisions(f, emitted, info); got != 0 {
		t.Fatalf("mergeViperElisions must return 0 when StrictAI == false, got %d", got)
	}
}
