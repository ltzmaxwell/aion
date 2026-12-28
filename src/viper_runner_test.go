package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func checkAionUnitFromSrc(t *testing.T, dir, filename, src string) *Unit {
	t.Helper()
	path := filepath.Join(dir, filename)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	u, diag, err := loadUnit(path, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit(%s): err=%v diag=%+v", path, err, diag)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile(%s): %+v", path, cd)
	}
	return u
}

func TestViperRunnerVerifiedDischargeAndDualBackendAndCertVerify(t *testing.T) {
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()

	var seenBackends []string
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		txt := string(raw)
		if strings.HasSuffix(vprPath, "vacuity.vpr") {
			// Report `assert false` failure on every probe line so vacuity passes.
			var errs []string
			for i, ln := range strings.Split(txt, "\n") {
				if strings.Contains(ln, "assert false") {
					errs = append(errs, "  [0] Assert might fail. Assertion false might not hold. (vacuity.vpr@"+strconv.Itoa(i+1)+".3)")
				}
			}
			return strings.Join(errs, "\n"), "", 1, nil
		}
		seenBackends = append(seenBackends, backend)
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}

	tmp := t.TempDir()
	src := `package vault

func sum_nonneg(xs []i64) i64
	requires forall i, x in xs: x >= 0 && x <= 100
	requires len(xs) <= 100
	ensures forall i, x in xs: x >= 0
	ensures result >= 0
{
	var acc i64 = 0
	var i i64 = 0
	for i < len(xs)
		invariant 0 <= i && i <= len(xs)
		invariant acc >= 0
		decreases len(xs) - i
	{
		var e i64 = xs[i]
		if e >= 0 {
			acc = acc + e
		}
		i = i + 1
	}
	return acc
}
`
	u := checkAionUnitFromSrc(t, tmp, "vault.ao", src)

	// Tier-1 prover leaves `forall` as `tier2_pending` -> cert must be `tier2_pending` before Viper!
	tier1Obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("proveFile unexpected failure: %+v", pd)
	}
	cBefore := certFor(u, tier1Obs)
	if cBefore.Status != "tier2_pending" {
		t.Fatalf("expected Tier-1 status=tier2_pending before Viper, got %q (obs=%+v)", cBefore.Status, tier1Obs)
	}

	// Run native Viper with dual-backend (`both` = silicon+carbon) + SARIF + Lean 4 manifest!
	sarifPath := filepath.Join(tmp, "out.sarif")
	leanPath := filepath.Join(tmp, "lean_manifest.json")
	if err := os.WriteFile(leanPath, []byte(`{
  "premises": [
    {"name": "sum_monotone", "lean_theorem": "Aion.Vault.sum_monotone", "sha256": "abc123"}
  ],
  "axioms": ["nonneg_add"]
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	vcfg := defaultViperConfig()
	vcfg.Enabled = true
	vcfg.Backend = "both"
	vcfg.SarifOut = sarifPath
	vcfg.LeanManifest = leanPath

	vObs, vInfo, _, vDiag := runViperVerify(u.File, vcfg)
	if vDiag != nil {
		t.Fatalf("runViperVerify(both) failed: %+v", vDiag)
	}
	if vInfo == nil || vInfo.Verdict != "verified" || vInfo.Backend != "silicon+carbon" {
		t.Fatalf("unexpected ViperInfo: %+v", vInfo)
	}
	if vInfo.Lean == nil || vInfo.Lean.PremiseCount != 2 {
		t.Fatalf("expected 2 Lean premises loaded, got %+v", vInfo.Lean)
	}
	if len(seenBackends) != 2 || seenBackends[0] != "silicon" || seenBackends[1] != "carbon" {
		t.Fatalf("expected silicon then carbon execution, got %v", seenBackends)
	}

	// Discharge Tier-1 pending obligations & emit `.cert.json`
	allObs := applyTier2Discharge(tier1Obs, vInfo.VerifiedFns, "viper-"+vInfo.Backend, vObs)
	cert := certForWithTier2(u, allObs, nil, vInfo)
	if cert.Status != "proven" {
		t.Fatalf("expected Cert.Status=proven after Viper discharge, got %q (obs=%+v)", cert.Status, allObs)
	}
	if cert.ProverInfo == nil || cert.ProverInfo.ObligationsViper == 0 || cert.ProverInfo.Viper == nil || cert.ProverInfo.Viper.Backend != "silicon+carbon" {
		t.Fatalf("expected ProverInfo.ObligationsViper > 0 & Viper metadata, got %+v", cert.ProverInfo)
	}
	certPath := filepath.Join(tmp, "vault.cert.json")
	cb, err := json.MarshalIndent(cert, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, cb, 0o644); err != nil {
		t.Fatal(err)
	}

	// Valid Viper cert verifies cleanly under verifyCertWithTier2!
	if err := verifyCertWithTier2(u, tier1Obs, certPath, GnoproveConfig{}, vcfg); err != nil {
		t.Fatalf("verifyCertWithTier2 on valid cert failed: %v", err)
	}

	// Tamper test 1: flip ViperInfo.CheckOverflow in `.cert.json` -> MUST fail with E304_CERT_INVALID!
	tampered := cert
	tProver := *cert.ProverInfo
	tViper := *cert.ProverInfo.Viper
	tViper.CheckOverflow = false
	tProver.Viper = &tViper
	tampered.ProverInfo = &tProver
	tb, _ := json.MarshalIndent(&tampered, "", "  ")
	tamperedPath := filepath.Join(tmp, "tampered.cert.json")
	_ = os.WriteFile(tamperedPath, tb, 0o644)
	if err := verifyCertWithTier2(u, tier1Obs, tamperedPath, GnoproveConfig{}, vcfg); err == nil || !strings.Contains(err.Error(), "E304_CERT_INVALID") {
		t.Fatalf("expected E304_CERT_INVALID for tampered ViperInfo, got %v", err)
	}

	// Tamper test 2: mutate source file on disk -> MUST fail with E303_CERT_STALE!
	if err := os.WriteFile(u.File.Path, []byte(src+"\n// edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	uEdited, dEd, errEd := loadUnit(u.File.Path, nil)
	if errEd != nil || dEd != nil {
		t.Fatalf("reload edited unit: err=%v diag=%+v", errEd, dEd)
	}
	if err := verifyCertWithTier2(uEdited, tier1Obs, certPath, GnoproveConfig{}, vcfg); err == nil || !strings.Contains(err.Error(), "E303_CERT_STALE") {
		t.Fatalf("expected E303_CERT_STALE after source edit, got %v", err)
	}
}

func TestViperRunnerFailureCounterexampleAndSARIF(t *testing.T) {
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()

	tmp := t.TempDir()
	src := `package bad

func bad_add(a i64, b i64) i64
	requires a >= 0 && b >= 0
	ensures result > a
{
	return a + b
}
`
	u := checkAionUnitFromSrc(t, tmp, "bad.ao", src)

	// Mock Silicon failing on the `ensures` line with a Z3 counterexample!
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		ensLine := 1
		for i, ln := range strings.Split(string(raw), "\n") {
			if strings.Contains(ln, "ensures ((res0) > (a))") {
				ensLine = i + 1
				break
			}
		}
		out := "Silicon found 1 error in 0.12s:\n" +
			"  [0] Postcondition of fn_bad_add might not hold. Assertion ((res0) > (a)) might not hold. (unit.vpr@" + strconv.Itoa(ensLine) + ".3)\n" +
			"      Counterexample:\n" +
			"        a -> 5\n" +
			"        b -> 0\n" +
			"        res0 -> 5\n"
		return out, "", 1, nil
	}

	sarifPath := filepath.Join(tmp, "bad.sarif")
	vcfg := defaultViperConfig()
	vcfg.Enabled = true
	vcfg.SarifOut = sarifPath

	_, vInfo, _, vDiag := runViperVerify(u.File, vcfg)
	if vDiag == nil || vDiag.ErrorCode != "E311_VIPER_FAILED" {
		t.Fatalf("expected E311_VIPER_FAILED, got %+v", vDiag)
	}
	if vDiag.Span.Line != 5 {
		t.Fatalf("expected exact Aion line 5 for `ensures result > a`, got line %d (diag=%+v)", vDiag.Span.Line, vDiag)
	}
	if vDiag.Counterexample == nil || vDiag.Counterexample["a"] == nil || vDiag.Counterexample["b"] == nil {
		t.Fatalf("expected parsed counterexample containing a and b, got %+v", vDiag.Counterexample)
	}
	if vDiag.SuggestedEdit == "" {
		t.Fatalf("expected non-empty SuggestedEdit hint on postcondition failure")
	}
	if vInfo == nil || len(vInfo.Diagnostics) != 1 || vInfo.Diagnostics[0].Category != "postcondition" {
		t.Fatalf("expected mapped postcondition diagnostic, got %+v", vInfo)
	}

	// Validate SARIF 2.1.0 output
	sb, err := os.ReadFile(sarifPath)
	if err != nil {
		t.Fatalf("read SARIF: %v", err)
	}
	var sarif map[string]any
	if err := json.Unmarshal(sb, &sarif); err != nil {
		t.Fatalf("invalid SARIF JSON: %v", err)
	}
	if sarif["version"] != "2.1.0" {
		t.Fatalf("expected SARIF 2.1.0, got %v", sarif["version"])
	}
	if !strings.Contains(string(sb), "aion-viper/postcondition") {
		t.Fatalf("expected rule id aion-viper/postcondition in SARIF: %s", string(sb))
	}
}

func TestViperRunnerMultiFnVacuityAndStrictAI(t *testing.T) {
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()

	tmp := t.TempDir()
	src := `package vac

func good_fn(x i64) i64
	requires x >= 0 && x <= 100
	ensures result == x + 1
{
	return x + 1
}

func vacuous_fn(x i64) i64
	requires x > 10 && x < 5
	ensures result == 999
{
	return 0
}
`
	u := checkAionUnitFromSrc(t, tmp, "vac.ao", src)

	// Mock Silicon: main proof passes, vacuity probe fails ONLY on `good_fn`'s assert false (meaning `vacuous_fn` proved `assert false`!)
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		txt := string(raw)
		if strings.HasSuffix(vprPath, "vacuity.vpr") {
			for i, ln := range strings.Split(txt, "\n") {
				if strings.Contains(ln, "// probe:__vacuity_fn_good_fn") {
					return "  [0] Assert might fail. Assertion false might not hold. (vacuity.vpr@" + strconv.Itoa(i+1) + ".3)", "", 1, nil
				}
			}
			return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
		}
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}

	vcfg := defaultViperConfig()
	vcfg.Enabled = true
	_, vInfo, _, vDiag := runViperVerify(u.File, vcfg)
	if vDiag == nil || vDiag.ErrorCode != "E311_VIPER_VACUOUS" {
		t.Fatalf("expected E311_VIPER_VACUOUS on vacuous_fn even when good_fn is satisfiable, got diag=%+v info=%+v", vDiag, vInfo)
	}
	if !strings.Contains(vDiag.Message, "vacuous_fn") {
		t.Fatalf("expected vacuous_fn named in diagnostic, got %q", vDiag.Message)
	}
	if strings.Contains(vDiag.Message, "good_fn") {
		t.Fatalf("good_fn should NOT be flagged as vacuous: %q", vDiag.Message)
	}

	// Strict-AI audit gate must reject injected `assume` or `inhale` inside method body.
	badVprAssume := "method fn_x(a: Int)\n{\n  assume a > 0\n}\n"
	if d := auditViperStrictAI(badVprAssume); d == nil || d.ErrorCode != "E311_VIPER_STRICT_AI" {
		t.Fatalf("expected E311_VIPER_STRICT_AI on assume, got %+v", d)
	}
	badVprInhale := "method fn_x(a: Int)\n{\n  inhale a > 0\n}\n"
	if d := auditViperStrictAI(badVprInhale); d == nil || d.ErrorCode != "E311_VIPER_STRICT_AI" {
		t.Fatalf("expected E311_VIPER_STRICT_AI on inhale, got %+v", d)
	}
	cleanVpr := "method fn_x(a: Int)\n  requires a > 0\n{\n  assert a > 0\n}\n"
	if d := auditViperStrictAI(cleanVpr); d != nil {
		t.Fatalf("expected clean Viper to pass Strict-AI, got %+v", d)
	}
}

func TestViperRunnerIncrementalCacheAndIsolateProfile(t *testing.T) {
	t.Setenv("AION_CACHE_DIR", t.TempDir()) // the made-up answers below must not reach the real cache
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()

	backendCalls := 0
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		txt := string(raw)
		if strings.HasSuffix(vprPath, "vacuity.vpr") {
			var errs []string
			for i, ln := range strings.Split(txt, "\n") {
				if strings.Contains(ln, "assert false") {
					errs = append(errs, "  [0] Assert might fail. Assertion false might not hold. (vacuity.vpr@"+strconv.Itoa(i+1)+".3)")
				}
			}
			return strings.Join(errs, "\n"), "", 1, nil
		}
		backendCalls++
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}

	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, ".viper-cache")
	src := `package prof

func f1(x i64) i64
	requires x >= 0 && x <= 10
	ensures result == x + 1
{
	return x + 1
}

func f2(x i64) i64
	requires x >= 0 && x <= 10
	ensures result == x + 2
{
	return x + 2
}
`
	u := checkAionUnitFromSrc(t, tmp, "prof.ao", src)

	// 1. Run with `--viper-incremental --viper-isolate --viper-profile`: 2 isolated backend calls
	vcfg := defaultViperConfig()
	vcfg.Enabled = true
	vcfg.Incremental = true
	vcfg.Isolate = true
	vcfg.Profile = true
	vcfg.CacheDir = cacheDir

	_, info1, _, diag1 := runViperVerify(u.File, vcfg)
	if diag1 != nil {
		t.Fatalf("first isolated run failed: %+v", diag1)
	}
	if backendCalls != 2 {
		t.Fatalf("expected 2 isolated backend calls, got %d", backendCalls)
	}
	if len(info1.Timings) != 2 {
		t.Fatalf("expected 2 per-method timings, got %+v", info1.Timings)
	}

	// 2. Second identical run MUST hit cache with ZERO new backend calls!
	_, info2, _, diag2 := runViperVerify(u.File, vcfg)
	if diag2 != nil {
		t.Fatalf("cached run failed: %+v", diag2)
	}
	if backendCalls != 2 {
		t.Fatalf("expected cache hit (0 new backend calls), got total=%d", backendCalls)
	}
	if len(info2.CachedFns) != 2 {
		t.Fatalf("expected 2 cached fns, got %+v", info2.CachedFns)
	}

	// 3. Edit ONLY `f2` -> `f1` stays cached, `f2` re-runs (1 new backend call)!
	srcEdited := strings.Replace(src, "return x + 2", "return x + 1 + 1", 1)
	u2 := checkAionUnitFromSrc(t, tmp, "prof.ao", srcEdited)
	_, info3, _, diag3 := runViperVerify(u2.File, vcfg)
	if diag3 != nil {
		t.Fatalf("partial-edit run failed: %+v", diag3)
	}
	if backendCalls != 3 {
		t.Fatalf("expected 1 new backend call for edited f2 only, got total=%d", backendCalls)
	}
	if len(info3.CachedFns) != 1 || info3.CachedFns[0] != "f1" {
		t.Fatalf("expected only f1 cached after editing f2, got %+v", info3.CachedFns)
	}
}

func TestViperCrossPackageDepCertConsumption(t *testing.T) {
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()

	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		txt := string(raw)
		if strings.HasSuffix(vprPath, "vacuity.vpr") {
			var errs []string
			for i, ln := range strings.Split(txt, "\n") {
				if strings.Contains(ln, "assert false") {
					errs = append(errs, "  [0] Assert might fail. Assertion false might not hold. (vacuity.vpr@"+strconv.Itoa(i+1)+".3)")
				}
			}
			return strings.Join(errs, "\n"), "", 1, nil
		}
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}

	tmp := t.TempDir()
	libDir := filepath.Join(tmp, "libmath")
	appDir := filepath.Join(tmp, "app")
	_ = os.MkdirAll(libDir, 0o755)
	_ = os.MkdirAll(appDir, 0o755)

	libSrc := `package libmath

func ClampPos(x i64) i64
	requires x >= -100 && x <= 100
	ensures result >= 0 && result <= 100
{
	if x < 0 {
		return 0
	}
	return x
}
`
	if err := os.WriteFile(filepath.Join(libDir, "lib.ao"), []byte(libSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	uLib, lDiag, lErr := loadUnit(libDir, nil)
	if lErr != nil || lDiag != nil {
		t.Fatalf("loadUnit(libDir): err=%v diag=%+v", lErr, lDiag)
	}
	if cd := checkFile(uLib.File); cd != nil {
		t.Fatalf("checkFile(libDir): %+v", cd)
	}
	t1Obs, pd := proveFile(uLib.File)
	if pd != nil {
		t.Fatalf("lib proveFile: %+v", pd)
	}
	vcfg := defaultViperConfig()
	vcfg.Enabled = true
	vObs, vInfo, _, vd := runViperVerify(uLib.File, vcfg)
	if vd != nil {
		t.Fatalf("lib runViperVerify: %+v", vd)
	}
	libCert := certForWithTier2(uLib, applyTier2Discharge(t1Obs, vInfo.VerifiedFns, "viper-"+vInfo.Backend, vObs), nil, vInfo)
	if libCert.Status != "proven" {
		t.Fatalf("expected lib cert proven, got %q", libCert.Status)
	}
	libCertPath := filepath.Join(libDir, "libmath.cert.json")
	cb, _ := json.MarshalIndent(libCert, "", "  ")
	_ = os.WriteFile(libCertPath, cb, 0o644)

	// Consumer package imports `../libmath` via `--dep-cert` and emits Viper with bodiless certified stub!
	appSrc := `package main
import "../libmath"

func use_clamp(v i64) i64
	requires v >= -50 && v <= 50
	ensures result >= 0 && result <= 100
{
	return libmath.ClampPos(v)
}
`
	appPath := filepath.Join(appDir, "main.ao")
	_ = os.WriteFile(appPath, []byte(appSrc), 0o644)
	uApp, diag, err := loadUnit(appPath, []string{libCertPath})
	if err != nil || diag != nil {
		t.Fatalf("loadUnit(app with dep-cert): err=%v diag=%+v", err, diag)
	}
	if cd := checkFile(uApp.File); cd != nil {
		t.Fatalf("checkFile(app): %+v", cd)
	}
	emitted, err := emitViperWithSourceMap(uApp.File, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		t.Fatalf("emitViper(app): %v", err)
	}
	// Certified imported function must appear as a bodiless method stub with its contract!
	if !strings.Contains(emitted.Source, "method fn_libmath_ClampPos(") {
		t.Fatalf("expected bodiless certified stub for libmath.ClampPos:\n%s", emitted.Source)
	}
	if strings.Contains(emitted.Source, "fn_libmath_ClampPos(x: Int) returns (res0: Int)\n  requires inI64(x)\n  requires ((((x) >= (-100))) && (((x) <= (100))))\n  ensures inI64(res0)\n  ensures ((((res0) >= (0))) && (((res0) <= (100))))\n{") {
		t.Fatalf("imported certified dependency body should not be re-emitted")
	}
}

func TestViperLiveSolverSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip(noLiveSilicon())
	}
	_, dockerRunning := viperDockerAvailable()
	javaBin := findExecOnCommonPath("java")
	localJar := findViperLocalJar("")
	if !dockerRunning && (javaBin == "" || localJar == "") {
		t.Skip("live Viper Silicon solver not ready on this host (Docker daemon not running and no AION_VIPER_JAR); skipping live solver smoke test honestly")
	}

	tmp := t.TempDir()
	goodSrc := `package live
func inc(x i64) i64
	requires x >= 0 && x < 100
	ensures result == x + 1
{
	return x + 1
}
`
	uGood := checkAionUnitFromSrc(t, tmp, "good.ao", goodSrc)
	vcfg := defaultViperConfig()
	vcfg.Enabled = true
	if !dockerRunning {
		vcfg.Local = true
		vcfg.LocalJar = localJar
	}
	_, info, _, diag := runViperVerify(uGood.File, vcfg)
	if diag != nil {
		t.Fatalf("live Silicon failed on valid inc(): %+v", diag)
	}
	if info == nil || info.Verdict != "verified" {
		t.Fatalf("expected live verified verdict, got %+v", info)
	}

	badSrc := `package livebad
func broken(x i64) i64
	requires x >= 0 && x < 100
	ensures result == x + 2
{
	return x + 1
}
`
	uBad := checkAionUnitFromSrc(t, tmp, "bad.ao", badSrc)
	_, _, _, badDiag := runViperVerify(uBad.File, vcfg)
	if badDiag == nil || badDiag.ErrorCode != "E311_VIPER_FAILED" {
		t.Fatalf("expected live Silicon to reject broken(), got %+v", badDiag)
	}
}

func TestViperCarbonTimeoutAndParallelCores(t *testing.T) {
	cores := viperParallelCores()
	if cores < 1 || cores > 4 || cores > runtime.NumCPU() {
		t.Fatalf("unexpected viperParallelCores=%d (NumCPU=%d)", cores, runtime.NumCPU())
	}
	t.Setenv("AION_VIPER_TIMEOUT_SEC", "")
	if got := viperExecTimeout("carbon"); got < 300*time.Second {
		t.Fatalf("expected carbon timeout >= 300s, got %v", got)
	}
	if got := viperExecTimeout("silicon"); got < 120*time.Second {
		t.Fatalf("expected silicon timeout >= 120s, got %v", got)
	}
	t.Setenv("AION_VIPER_TIMEOUT_SEC", "42")
	if got := viperExecTimeout("carbon"); got != 42*time.Second {
		t.Fatalf("expected env override 42s, got %v", got)
	}

	// Ensure partial stdout ("carbon 1.0") does not swallow a timeout error in diagnostics.
	tmp := t.TempDir()
	u := checkAionUnitFromSrc(t, tmp, "to.ao", `package to
func ok(x i64) i64
	requires x >= 0 && x < 10
	ensures result == x + 1
{
	return x + 1
}
`)
	prevExec := viperExecFn
	defer func() { viperExecFn = prevExec }()
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		return "carbon 1.0\n", "", 1, fmt.Errorf("viper carbon timed out after 360s: %w", context.DeadlineExceeded)
	}
	cfg := defaultViperConfig()
	cfg.Enabled = true
	cfg.Backend = "carbon"
	cfg.Vacuity = false
	_, _, _, diag := runViperVerify(u.File, cfg)
	if diag == nil || !strings.Contains(diag.Message, "timed out") || !strings.Contains(diag.Message, "carbon 1.0") {
		t.Fatalf("expected diagnostic to preserve both partial stdout and timeout error, got: %+v", diag)
	}
}
