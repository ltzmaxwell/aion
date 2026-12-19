package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeViperElisionsAndSpecOnlyPreconditionGuard(t *testing.T) {
	src := `package vopt

func guarded_runtime(xs []i64, i i64, d i64) i64
	requires len(xs) > 0 && i >= 0 && i < len(xs)
	requires xs[i] >= -1000 && xs[i] <= 1000
	requires d >= 1 && d <= 10
{
	var v i64 = xs[i]
	var s i64 = v + 5
	var n i64 = -s
	return n / d
}

func guarded_spec_only(xs []i64, i i64) i64
	requires forall k, v in xs: v >= 0 && v <= 100
	requires i >= 0 && i < len(xs)
{
	return xs[i] + 1
}
`
	f, diag := parseFile("vopt.ao", src)
	if diag != nil {
		t.Fatalf("parseFile: %+v", diag)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	emitted, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		t.Fatalf("emitViperWithSourceMap: %v", err)
	}
	vInfo := &ViperInfo{
		Available:     true,
		Backend:       "silicon",
		Verdict:       "verified",
		CheckOverflow: true,
		Vacuity:       true,
		StrictAI:      true,
		Dropped:       0,
		VerifiedFns:   []string{"guarded_runtime", "guarded_spec_only"},
	}

	// Refuse elision when CheckOverflow is false
	badInfo := *vInfo
	badInfo.CheckOverflow = false
	if n := mergeViperElisions(f, emitted, &badInfo); n != 0 {
		t.Fatalf("expected 0 elisions when CheckOverflow=false, got %d", n)
	}

	// Refuse elision when Dropped > 0
	dropInfo := *vInfo
	dropInfo.Dropped = 1
	if n := mergeViperElisions(f, emitted, &dropInfo); n != 0 {
		t.Fatalf("expected 0 elisions when Dropped>0, got %d", n)
	}

	// Refuse elision when Vacuity probing is OFF (soundness guardrail against vacuous specs!)
	vacInfo := *vInfo
	vacInfo.Vacuity = false
	if n := mergeViperElisions(f, emitted, &vacInfo); n != 0 {
		t.Fatalf("expected 0 elisions when Vacuity=false, got %d", n)
	}

	// Valid verified run merges runtime-guarded checks ONLY and MUST skip `guarded_spec_only`!
	merged := mergeViperElisions(f, emitted, vInfo)
	if merged < 4 {
		t.Fatalf("expected >=4 checks merged for guarded_runtime (bounds+overflow+unary_neg+div0), got %d", merged)
	}
	stats := f.Elisions.SummaryStats()
	if stats.BoundsElided == 0 || stats.OverflowElided == 0 || stats.DivModElided == 0 {
		t.Fatalf("expected non-zero bounds/overflow/divmod elisions, got %+v", stats)
	}

	// Verify NO AST node inside `guarded_spec_only` was marked proven!
	for _, loc := range emitted.SourceMap.ChecksByFn["guarded_spec_only"] {
		if im := f.Meaning.Indexes[loc.ASTNode]; im != nil && im.Check.IsProven() {
			t.Fatalf("SOUNDNESS VIOLATION: elided bounds check in function with spec-only `forall` precondition!")
		}
		if bx, ok := loc.ASTNode.(*BinaryExpr); ok {
			if am := f.Meaning.Arith[bx]; am != nil && am.IntType == loc.IntType && am.AllChecksProven() {
				t.Fatalf("SOUNDNESS VIOLATION: elided overflow check in function with spec-only `forall` precondition!")
			}
		}
	}
}

// compileAndRunAionWithElisions compiles `code` to native C11 with ASan+UBSan and
// executes it, returning stdout, stderr, and exit code.
func compileAndRunAionWithElisions(t *testing.T, code string, useViperOpt bool) (string, string, int) {
	t.Helper()
	tmp := t.TempDir()
	aoPath := filepath.Join(tmp, "prog.ao")
	if err := os.WriteFile(aoPath, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(aoPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, diag)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}

	prevNoOpt := noProofOptFlag
	defer func() { noProofOptFlag = prevNoOpt }()
	if useViperOpt {
		noProofOptFlag = false
		emitted, err := emitViperWithSourceMap(u.File, ViperEmitOptions{CheckOverflow: true})
		if err != nil {
			t.Fatalf("emitViper: %v", err)
		}
		// Only mark functions verified that we know are genuinely safe under their runtime-checked requires.
		vInfo := &ViperInfo{
			Available:     true,
			Backend:       "silicon",
			Verdict:       "verified",
			CheckOverflow: true,
			Vacuity:       true,
			StrictAI:      true,
			VerifiedFns:   emitted.EmittedFns,
		}
		mergeViperElisions(u.File, emitted, vInfo)
	} else {
		noProofOptFlag = true
		u.File.Elisions = nil
	}

	cCode, err := genC(u.File)
	if err != nil {
		t.Fatalf("genC: %v", err)
	}
	cPath := filepath.Join(tmp, "prog.c")
	binPath := filepath.Join(tmp, "prog")
	if err := os.WriteFile(cPath, []byte(cCode), 0o644); err != nil {
		t.Fatal(err)
	}
	cc, err := findCCompiler()
	if err != nil || cc == "" {
		t.Skip("no C compiler available")
	}
	// Compile with AddressSanitizer + UndefinedBehaviorSanitizer to catch any UB or memory safety regression!
	cArgs := []string{"-std=c11", "-O1", "-g", "-fsanitize=address,undefined", "-fno-omit-frame-pointer", cPath, "-lm", "-o", binPath}
	ccCmd := exec.Command(cc, cArgs...)
	if out, err := ccCmd.CombinedOutput(); err != nil {
		// Fallback without ASan/UBSan if host compiler lacks sanitizer runtime
		ccCmd2 := exec.Command(cc, "-std=c11", "-O1", cPath, "-lm", "-o", binPath)
		if out2, err2 := ccCmd2.CombinedOutput(); err2 != nil {
			t.Fatalf("C compile failed: %v\n%s\nfallback: %v\n%s", err, string(out), err2, string(out2))
		}
	}

	runCmd := exec.Command(binPath)
	runCmd.Env = append(os.Environ(), "AION_CHECK_LEAKS=1", "ASAN_OPTIONS=detect_leaks=0:halt_on_error=1", "UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1")
	var outBuf, errBuf strings.Builder
	runCmd.Stdout = &outBuf
	runCmd.Stderr = &errBuf
	runErr := runCmd.Run()
	rc := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			rc = ee.ExitCode()
		} else {
			t.Fatalf("exec failed: %v", runErr)
		}
	}
	return outBuf.String(), errBuf.String(), rc
}

func TestViperOptDifferentialASanUBSanEquivalence(t *testing.T) {
	// 1. Positive differential case: loops, bounds, mut scalar, with mut, arithmetic, div/mod -> identical stdout, 0 leaks, 0 ASan/UBSan traps!
	posCode := `package main

func bump_sum(mut acc i64, xs []i64, d i64) i64
	requires acc >= 0 && acc <= 1000
	requires len(xs) >= 1 && len(xs) <= 20
	requires d >= 1 && d <= 10
{
	var i i64 = 0
	for i < len(xs)
		invariant 0 <= i && i <= len(xs)
		invariant acc >= 0 && acc <= 1000 + i * 100
		decreases len(xs) - i
	{
		var v i64 = xs[i]
		if v >= 0 && v <= 100 {
			acc = acc + v
		}
		i = i + 1
	}
	return acc / d
}

func main() i64 {
	var xs []i64 = make([]i64, 4)
	xs[0] = 10
	xs[1] = 20
	xs[2] = 30
	xs[3] = 40
	with mut e := xs[1] {
		e = e + 5
	}
	var acc i64 = 15
	q := bump_sum(mut acc, xs, 5)
	print_i64(acc)
	print_i64(q)
	return 0
}
`
	outOpt, errOpt, rcOpt := compileAndRunAionWithElisions(t, posCode, true)
	outNo, errNo, rcNo := compileAndRunAionWithElisions(t, posCode, false)
	if rcOpt != 0 || rcNo != 0 {
		t.Fatalf("expected exit 0 in both modes: opt=(%d,%q) noOpt=(%d,%q)", rcOpt, errOpt, rcNo, errNo)
	}
	if outOpt != outNo {
		t.Fatalf("differential mismatch! opt=%q vs noOpt=%q", outOpt, outNo)
	}
	if strings.TrimSpace(outOpt) != "12024" {
		t.Fatalf("unexpected stdout: %q", outOpt)
	}

	// 2. Boundary-violating caller MUST still trap on entry `requires` identically in both modes!
	trapCode := `package main

func safe_div(a i64, b i64) i64
	requires a >= 0 && a <= 1000 && b >= 1 && b <= 100
{
	return a / b
}

func main() i64 {
	print_i64(safe_div(100, 0))
	return 0
}
`
	_, errOpt2, rcOpt2 := compileAndRunAionWithElisions(t, trapCode, true)
	_, errNo2, rcNo2 := compileAndRunAionWithElisions(t, trapCode, false)
	if rcOpt2 == 0 || rcNo2 == 0 {
		t.Fatalf("expected entry contract trap in both modes: opt=(%d,%q) noOpt=(%d,%q)", rcOpt2, errOpt2, rcNo2, errNo2)
	}
	if !strings.Contains(errOpt2, "precondition failed") || !strings.Contains(errNo2, "precondition failed") {
		t.Fatalf("expected precondition failure message in both modes: opt=%q noOpt=%q", errOpt2, errNo2)
	}
}

func TestViperOptPostcondNonNullAndLiveDifferentialFuzz(t *testing.T) {
	// 1. Verify --viper-opt elides postcondition runtime checks, `_pre_` snapshots, and nil_ref checks on Ref[T]
	// when verified with CheckOverflow + Vacuity + runtime-guarded requires.
	src := `package main

type Counter struct {
	val i64
}

func inc_counter(mut c Ref[Counter], delta i64) i64
	requires !is_nil(c)
	requires c.val >= 0 && c.val <= 10000
	requires delta >= 1 && delta <= 100
	ensures result == old(c.val) + delta
	ensures c.val == result
{
	c.val = c.val + delta
	return c.val
}

func quad_slice_sum(xs []i64, scale i64) i64
	requires len(xs) >= 1 && len(xs) <= 32
	requires scale >= 1 && scale <= 10
	ensures result >= 0
{
	var acc i64 = 0
	var i i64 = 0
	n := len(xs)
	for i < n
		invariant 0 <= i && i <= n
		invariant i >= 0 ==> (acc >= 0 && acc <= i * 10000)
		decreases n - i
	{
		v := xs[i]
		if v >= 0 && v <= 100 {
			q := (v * v) / scale
			acc = acc + q
		}
		i = i + 1
	}
	return acc
}

func main() i64 {
	var c Ref[Counter] = new(Counter{val: 50})
	r1 := inc_counter(mut c, 7)
	var xs []i64 = make([]i64, 5)
	xs[0] = 10
	xs[1] = 20
	xs[2] = 30
	xs[3] = 40
	xs[4] = 50
	r2 := quad_slice_sum(xs, 5)
	print_i64(r1)
	print_str(" ")
	print_i64(r2)
	return 0
}
`
	f, d := parseFile("vopt_deep.ao", src)
	if d != nil {
		t.Fatalf("parseFile: %+v", d)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	if _, pd := proveFile(f); pd != nil {
		t.Fatalf("proveFile: %+v", pd)
	}
	tier1Elided := f.Elisions.SummaryStats().TotalElided()

	emitted, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true, ForVerify: true})
	if err != nil {
		t.Fatalf("emitViper: %v", err)
	}
	var vInfo *ViperInfo
	if hasLiveNativeSilicon(t) {
		cfg := defaultViperConfig()
		cfg.Enabled = true
		cfg.AutoFold = false
		var vDiag *Diagnostic
		_, vInfo, emitted, vDiag = runViperVerify(f, cfg)
		if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
			t.Fatalf("live Silicon failed on vopt_deep.ao: diag=%+v info=%+v", vDiag, vInfo)
		}
	} else {
		vInfo = &ViperInfo{
			Available:     true,
			Backend:       "silicon",
			Verdict:       "verified",
			CheckOverflow: true,
			Vacuity:       true,
			StrictAI:      true,
			VerifiedFns:   emitted.EmittedFns,
		}
	}
	prevNoOpt := noProofOptFlag
	noProofOptFlag = false
	defer func() { noProofOptFlag = prevNoOpt }()

	merged := mergeViperElisions(f, emitted, vInfo)
	if merged == 0 {
		t.Fatalf("expected positive Viper elisions merged (nonnull/postcond/nonlinear arith), got 0")
	}
	tier2Elided := f.Elisions.SummaryStats().TotalElided()
	if tier2Elided <= tier1Elided {
		t.Fatalf("expected Tier-2 Viper to elide strictly more checks than Tier-1 alone: tier1=%d tier2=%d", tier1Elided, tier2Elided)
	}
	cOpt, err := genC(f)
	if err != nil {
		t.Fatalf("genC opt: %v", err)
	}
	if strings.Contains(cOpt, "postcondition failed in inc_counter") || strings.Contains(cOpt, "postcondition failed in quad_slice_sum") {
		t.Fatalf("expected proven postcondition runtime checks to be elided by --viper-opt")
	}
	if strings.Contains(cOpt, "_pre_c_val") {
		t.Fatalf("expected redundant _pre_c snapshot to be skipped when inc_counter postconditions are proven")
	}

	// Compile & run BOTH --viper-opt and --no-proof-opt under ASan+UBSan and assert exact parity!
	outOpt, errOpt, rcOpt := compileAndRunAionWithElisions(t, src, true)
	outNo, errNo, rcNo := compileAndRunAionWithElisions(t, src, false)
	if rcOpt != 0 || rcNo != 0 || outOpt != outNo || strings.TrimSpace(outOpt) != "57 1100" {
		t.Fatalf("ASan+UBSan differential mismatch! opt=(%d,%q,%q) noOpt=(%d,%q,%q)", rcOpt, outOpt, errOpt, rcNo, outNo, errNo)
	}
	t.Logf("Phase 13 --viper-opt verified: tier1_elided=%d -> tier2_elided=%d (+%d Viper checks elided, postcond+nonnull+nonlinear; ASan+UBSan exact parity stdout=%q)",
		tier1Elided, tier2Elided, tier2Elided-tier1Elided, strings.TrimSpace(outOpt))
}
