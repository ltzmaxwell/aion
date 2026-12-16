package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func exportAndVerifyLeanSrc(t *testing.T, name, src string) (leanSrc string, verifyErr error, hasLean bool) {
	t.Helper()
	f, d := parseFile(name+".ao", src)
	if d != nil {
		t.Fatalf("parseFile(%s): %+v", name, d)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile(%s): %+v", name, cd)
	}
	leanPath := filepath.Join(t.TempDir(), name+".lean")
	if _, err := exportLeanFileWithOptions(f, leanPath, true); err != nil {
		t.Fatalf("exportLeanFileWithOptions(%s): %v", name, err)
	}
	raw, err := os.ReadFile(leanPath)
	if err != nil {
		t.Fatalf("read %s: %v", leanPath, err)
	}
	leanBin, _ := findLeanBinary("")
	if leanBin == "" {
		return string(raw), nil, false
	}
	_, vErr := verifyLeanFile(leanPath, leanBin)
	return string(raw), vErr, true
}

func exportAndRunZ3Src(t *testing.T, name, src string) map[string]struct {
	smt    string
	status string
} {
	t.Helper()
	f, d := parseFile(name+".ao", src)
	if d != nil {
		t.Fatalf("parseFile(%s): %+v", name, d)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile(%s): %+v", name, cd)
	}
	outDir := filepath.Join(t.TempDir(), "smt_"+name)
	res, err := exportSMT2Dir(f, outDir)
	if err != nil {
		t.Fatalf("exportSMT2Dir(%s): %v", name, err)
	}
	z3Bin, _ := exec.LookPath("z3")
	out := map[string]struct {
		smt    string
		status string
	}{}
	for _, p := range res.Files {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		st := ""
		if z3Bin != "" {
			b, _ := exec.Command(z3Bin, p).CombinedOutput()
			st = strings.TrimSpace(string(b))
		}
		out[filepath.Base(p)] = struct {
			smt    string
			status string
		}{smt: string(raw), status: st}
	}
	return out
}

// R2-C1-22: Narrow-int truncation must be modeled in both Lean 4 and SMT-LIB2 exports.
func TestBlindR2B3_NarrowIntTruncationLeanAndSMT2(t *testing.T) {
	t.Parallel()
	badSrc := `package main

func narrow_trunc(big i64) i64
    requires big == 256
    ensures result == 256
{
    var b u8 = 0
    b = u8(big)
    return b
}
`
	leanSrc, vErr, hasLean := exportAndVerifyLeanSrc(t, "r2_c1_22_bad", badSrc)
	if !strings.Contains(leanSrc, "% 256") {
		t.Fatalf("expected Euclidean %% 256 narrow-int wrapping in Lean 4 output:\n%s", leanSrc)
	}
	if hasLean && vErr == nil {
		t.Fatalf("expected Lean 4 kernel to REJECT false narrow_trunc theorem, but it passed!\n%s", leanSrc)
	}

	smtRes := exportAndRunZ3Src(t, "r2_c1_22_bad", badSrc)
	entry, ok := smtRes["narrow_trunc.smt2"]
	if !ok {
		t.Fatalf("expected narrow_trunc.smt2 to be exported")
	}
	if !strings.Contains(entry.smt, "(mod ") {
		t.Fatalf("expected SMT-LIB2 narrow-int mod wrapping:\n%s", entry.smt)
	}
	if entry.status == "unsat" {
		t.Fatalf("expected z3 NOT to return unsat for false narrow_trunc, got %q\n%s", entry.status, entry.smt)
	}

	// Positive sanity: true wrapped result (256 mod 256 == 0) proves in BOTH Lean 4 and z3!
	goodSrc := `package main

func narrow_trunc_ok(big i64) i64
    requires big == 256
    ensures result == 0
{
    var b u8 = 0
    b = u8(big)
    return b
}
`
	leanGood, vErrGood, hasLean := exportAndVerifyLeanSrc(t, "r2_c1_22_good", goodSrc)
	if hasLean && vErrGood != nil {
		t.Fatalf("expected Lean 4 kernel to PROVE true narrow_trunc_ok, got error: %v\n%s", vErrGood, leanGood)
	}
	smtGood := exportAndRunZ3Src(t, "r2_c1_22_good", goodSrc)
	if smtGood["narrow_trunc_ok.smt2"].status != "" && smtGood["narrow_trunc_ok.smt2"].status != "unsat" {
		t.Fatalf("expected z3 unsat for true narrow_trunc_ok, got %q", smtGood["narrow_trunc_ok.smt2"].status)
	}
}

// R2-C1-23: Nested-if shadowing in Lean 4 must not leak block-local variables to outer continuation.
func TestBlindR2B3_LeanNestedIfShadow(t *testing.T) {
	t.Parallel()
	src := `package main

func nested_if_shadow(k i64, c2 bool) i64
    ensures result == 99
{
    var x i64 = 1
    if k > 0 {
        var x i64 = 99
        if c2 {
            x = 99
        }
    } else {
        x = 99
    }
    return x
}
`
	leanSrc, vErr, hasLean := exportAndVerifyLeanSrc(t, "r2_c1_23_nested_if", src)
	if !strings.Contains(leanSrc, "__b") {
		t.Fatalf("expected alpha-renamed inner local in Lean 4 output:\n%s", leanSrc)
	}
	if hasLean && vErr == nil {
		t.Fatalf("expected Lean 4 kernel to REJECT nested_if_shadow, but it passed!\n%s", leanSrc)
	}
}

// R2-C1-24: Lean 4 emitProp must honor lexical varMap alpha-renaming for shadowed bool locals.
func TestBlindR2B3_LeanBoolShadow(t *testing.T) {
	t.Parallel()
	src := `package main

func bool_shadow(b bool, k i64) i64
    ensures result == 1
{
    var r i64 = 1
    if b {
        b := k > 10
        if b {
            r = 1
        } else {
            r = 2
        }
    }
    return r
}
`
	leanSrc, vErr, hasLean := exportAndVerifyLeanSrc(t, "r2_c1_24_bool_shadow", src)
	if !strings.Contains(leanSrc, "(b__b") {
		t.Fatalf("expected inner condition to reference alpha-renamed b__b* in Lean 4 output:\n%s", leanSrc)
	}
	if hasLean && vErr == nil {
		t.Fatalf("expected Lean 4 kernel to REJECT bool_shadow, but it passed!\n%s", leanSrc)
	}
}

// R2-C1-25: Lean 4 safety-prop lowering must not leak if-branch shadowing into continuation overflow checks.
func TestBlindR2B3_LeanShadowOverflow(t *testing.T) {
	t.Parallel()
	src := `package main

func shadow_ovf(k i64, x i64) i64
    requires k == 1 && x == 9223372036854775807
    ensures result > 0
{
    if k == 1 {
        x := 0
    }
    return x + 1
}
`
	leanSrc, vErr, hasLean := exportAndVerifyLeanSrc(t, "r2_c1_25_shadow_ovf", src)
	if !strings.Contains(leanSrc, "x__ov") {
		t.Fatalf("expected alpha-renamed x__ov* in Lean 4 safety prop:\n%s", leanSrc)
	}
	if hasLean && vErr == nil {
		t.Fatalf("expected Lean 4 kernel to REJECT shadow_ovf, but it passed!\n%s", leanSrc)
	}
}

// R2-C1-26: Lean 4 must check callee requires/bounds and postcondition (ensures) overflow.
func TestBlindR2B3_LeanCalleePreAndEnsuresOverflow(t *testing.T) {
	t.Parallel()
	calleeSrc := `package main

func neg_safe(x i64) i64
    requires x >= 0
    ensures result <= 0
{
    return -x
}

func call_traps(m i64) i64
    ensures result == 0
{
    return neg_safe(m) - neg_safe(m)
}
`
	leanSrc, vErr, hasLean := exportAndVerifyLeanSrc(t, "r2_c1_26_callee_pre", calleeSrc)
	if !strings.Contains(leanSrc, "(m) >= 0") && !strings.Contains(leanSrc, "((m) >= 0)") {
		t.Fatalf("expected callee precondition check for neg_safe(m) in Lean 4 output:\n%s", leanSrc)
	}
	if hasLean && vErr == nil {
		t.Fatalf("expected Lean 4 kernel to REJECT call_traps violating neg_safe requires!\n%s", leanSrc)
	}

	ensOvfSrc := `package main

func ens_ovf_lean(x i64) i64
    ensures result + 1 > x
{
    return x
}
`
	leanEns, vErrEns, hasLean := exportAndVerifyLeanSrc(t, "r2_c1_26_ens_ovf", ensOvfSrc)
	if !strings.Contains(leanEns, "9223372036854775807") {
		t.Fatalf("expected ensures overflow bound check in Lean 4 output:\n%s", leanEns)
	}
	if hasLean && vErrEns == nil {
		t.Fatalf("expected Lean 4 kernel to REJECT ens_ovf_lean with overflowing ensures!\n%s", leanEns)
	}

	// Positive sanity: caller satisfying callee requires proves cleanly!
	goodCalleeSrc := `package main

func neg_safe(x i64) i64
    requires x >= 0
    ensures result <= 0
{
    return -x
}

func call_ok(m i64) i64
    requires m >= 0 && m <= 1000
    ensures result == 0
{
    return neg_safe(m) - neg_safe(m)
}
`
	leanOK, vErrOK, hasLean := exportAndVerifyLeanSrc(t, "r2_c1_26_callee_ok", goodCalleeSrc)
	if hasLean && vErrOK != nil {
		t.Fatalf("expected Lean 4 kernel to PROVE call_ok, got error: %v\n%s", vErrOK, leanOK)
	}
}

// R2-C1-27: SMT-LIB2 export must not leak if-branch shadowing and must check overflow/div0.
func TestBlindR2B3_SMT2ShadowAndOverflowDiv0(t *testing.T) {
	src := `package main

func shadow_smt(c bool) i64
    ensures result == 99
{
    var x i64 = 1
    if c {
        x := 99
    } else {
        x = 99
    }
    return x
}

func ovf_and_div0_smt(x i64, y i64) i64
    ensures result == 0
{
    return (x + 1) - (x + 1) + (x / y) - (x / y)
}
`
	res := exportAndRunZ3Src(t, "r2_c1_27_smt2", src)
	sh, ok1 := res["shadow_smt.smt2"]
	if !ok1 {
		t.Fatalf("expected shadow_smt.smt2")
	}
	if sh.status == "unsat" {
		t.Fatalf("expected z3 NOT to return unsat for shadow_smt, got %q\n%s", sh.status, sh.smt)
	}
	ov, ok2 := res["ovf_and_div0_smt.smt2"]
	if !ok2 {
		t.Fatalf("expected ovf_and_div0_smt.smt2")
	}
	if !strings.Contains(ov.smt, "(not (= p_y 0))") {
		t.Fatalf("expected div0 safety check in ovf_and_div0_smt.smt2:\n%s", ov.smt)
	}
	if ov.status == "unsat" {
		t.Fatalf("expected z3 NOT to return unsat for ovf_and_div0_smt, got %q\n%s", ov.status, ov.smt)
	}
}
