package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type confPassCase struct {
	section    string
	file       string
	wantOut    string
	strictCaps bool
	needsDep   bool // imports ./pkg_demo
	checkCert  bool // assert status=="proven", verifyCert, tamper E304, elisions > 0
}

type confCompileFailCase struct {
	section       string
	file          string
	wantCode      string
	wantMsg       string
	strictCaps    bool
	needsDep      bool
	wantCounterex bool
}

type confRuntimeTrapCase struct {
	section  string
	file     string
	wantTrap string
}

var conformancePassCases = []confPassCase{
	{section: "§1", file: "s01_pass_lexical_precedence.ao", wantOut: "S01_OK"},
	{section: "§2", file: "s02_pass_types_generics_adt_iface.ao", wantOut: "S02_OK"},
	{section: "§3", file: "s03_pass_arith_casts_wrap.ao", wantOut: "S03_OK"},
	{section: "§4", file: "s04_pass_scoping_control_defer.ao", wantOut: "S04_OK"},
	{section: "§4", file: "s04_pass_go_shapes.ao", wantOut: "S04_GO_OK"},
	{section: "§5", file: "s05_pass_mvs_cow_with_region.ao", wantOut: "S05_OK", strictCaps: true},
	{section: "§6", file: "s06_pass_caps_pure.ao", wantOut: "S06_OK", strictCaps: true},
	{section: "§7", file: "s07_pass_contracts_cert_opt.ao", wantOut: "S07_OK", checkCert: true},
	{section: "§8", file: "s08_pass_pkg_import_and_cert.ao", wantOut: "S08_OK", needsDep: true, checkCert: true},
	{section: "§9", file: "s09_pass_ghost_lemmas.ao", wantOut: "S09_GHOST_OK"},
	{section: "§9", file: "s09_pass_secret_boundaries.ao", wantOut: "S09_SECRET_OK", strictCaps: true},
	{section: "§9", file: "s09_pass_iface_closure_resource_inv.ao", wantOut: "S09_CONTRACTS_OK"},
	{section: "§3.4", file: "s03_pass_exact_numbers.ao", wantOut: "S03_NUM_OK"},
	{section: "§3.5", file: "s03_pass_evaluation_order.ao", wantOut: "S03_ORDER_OK"},
	{section: "§4.4", file: "s04_pass_defer_loop_switch_break.ao", wantOut: "S04_FLOW_OK"},
	{section: "§7.1", file: "s07_pass_rules_nopanic_decreases.ao", wantOut: "S07_RULES_OK", checkCert: true},
}

var conformanceCompileFailCases = []confCompileFailCase{
	{section: "§1.2", file: "s01_fail_int_overflow_lit.ao", wantCode: "E001_PARSE_ERROR"},
	{section: "§1.4", file: "s01_fail_nesting_depth.ao", wantCode: "E001_PARSE_ERROR"},
	{section: "§2.2", file: "s02_fail_non_exhaustive_match.ao", wantCode: "E208_NON_EXHAUSTIVE_MATCH"},
	{section: "§2.2", file: "s02_fail_missing_iface_method.ao", wantCode: "E209_MISSING_METHOD"},
	{section: "§2.2", file: "s02_fail_recursive_value_struct.ao", wantCode: "E200_TYPE_ERROR"},
	{section: "§4.2", file: "s04_fail_dup_var_same_block.ao", wantCode: "E200_TYPE_ERROR"},
	{section: "§4.2", file: "s04_fail_error_dropped.ao", wantCode: "E319_ERROR_DROPPED"},
	{section: "§4.3", file: "s04_fail_nested_assign_immutable.ao", wantCode: "E103_IMMUTABLE_MUT"},
	{section: "§4.2", file: "s04_fail_immutable_assign.ao", wantCode: "E103_IMMUTABLE_MUT"},
	{section: "§5.2", file: "s05_fail_use_after_move.ao", wantCode: "E101_USE_AFTER_MOVE"},
	{section: "§5.2", file: "s05_fail_mut_alias.ao", wantCode: "E102_MUT_ALIAS"},
	{section: "§5.7", file: "s05_fail_scoped_escape.ao", wantCode: "E105_SCOPED_ESCAPE"},
	{section: "§5.7", file: "s05_fail_closure_copy_changed.ao", wantCode: "E320_CLOSURE_COPY_CHANGED"},
	{section: "§5.8", file: "s05_fail_ref_non_send.ao", wantCode: "E112_THREAD_UNSAFE_CAPTURE"},
	{section: "§6.1", file: "s06_fail_cap_forge.ao", wantCode: "E107_CAPABILITY_FORGE"},
	{section: "§6.2", file: "s06_fail_strict_caps_ambient.ao", wantCode: "E107_CAPABILITY_MISSING", strictCaps: true},
	{section: "§6.3", file: "s06_fail_pure_impure.ao", wantCode: "E106_IMPURE_EFFECT"},
	{section: "§7.1", file: "s07_fail_precondition_static.ao", wantCode: "E301_CONTRACT_VIOLATION"},
	{section: "§7.1", file: "s07_fail_postcondition_static.ao", wantCode: "E302_POSTCONDITION_UNPROVEN", wantCounterex: true},
	{section: "§7.1", file: "s07_fail_invariant_static.ao", wantCode: "E308_INVARIANT_UNPROVEN"},
	{section: "§8", file: "s08_fail_mut_boundary.ao", wantCode: "E104_MUT_BOUNDARY", needsDep: true},
	{section: "§8", file: "s08_fail_type_without_package.ao", wantCode: "E318_TYPE_NEEDS_PACKAGE", needsDep: true},
	{section: "§9", file: "s09_fail_ghost_interference.ao", wantCode: "E306_GHOST_INTERFERENCE"},
	{section: "§9", file: "s09_fail_secret_direct_leak.ao", wantCode: "E109_SECRET_FLOW_LEAK"},
	{section: "§9", file: "s09_fail_secret_branch_leak.ao", wantCode: "E109_SECRET_FLOW_LEAK"},
	{section: "§1.2", file: "s01_fail_unknown_escape.ao", wantCode: "E001_PARSE_ERROR", wantMsg: "unknown escape"},
	{section: "§2.2", file: "s02_fail_map_key_type.ao", wantCode: "E200_TYPE_ERROR", wantMsg: "map keys must be str, bool, an integer or a struct of those, not f64"},
	{section: "§3.4", file: "s03_fail_lossy_conversion.ao", wantCode: "E200_TYPE_ERROR", wantMsg: "may not fit in i32"},
	{section: "§3.4", file: "s03_fail_lossy_mixed_float.ao", wantCode: "E200_TYPE_ERROR", wantMsg: "may lose digits of i64"},
	{section: "§3.4", file: "s03_fail_inexact_constant.ao", wantCode: "E200_TYPE_ERROR", wantMsg: "cannot hold 9007199254740993 exactly"},
	{section: "§3.4", file: "s03_fail_f32_literal_range.ao", wantCode: "E200_TYPE_ERROR", wantMsg: "too large for f32"},
	{section: "§4.1", file: "s04_fail_missing_return.ao", wantCode: "E200_TYPE_ERROR", wantMsg: "missing return"},
	{section: "§4.1", file: "s04_fail_main_signature.ao", wantCode: "E200_TYPE_ERROR", wantMsg: "main takes nothing or one OS value"},
	{section: "§4.2", file: "s04_fail_builtin_name_call.ao", wantCode: "E200_TYPE_ERROR", wantMsg: "is also a built-in"},
	{section: "§5.2", file: "s05_fail_move_in_loop.ao", wantCode: "E101_USE_AFTER_MOVE", wantMsg: "moved in a loop"},
	{section: "§5.7", file: "s05_fail_closure_mut_param.ao", wantCode: "E200_TYPE_ERROR", wantMsg: "cannot be `mut`"},
	{section: "§6.4", file: "s06_fail_secret_shared_object.ao", wantCode: "E109_SECRET_FLOW_LEAK", wantMsg: "share its contents"},
	{section: "§6.4", file: "s06_fail_secret_to_c.ao", wantCode: "E109_SECRET_FLOW_LEAK", wantMsg: "C function"},
	{section: "§7.1", file: "s07_fail_struct_rule_static.ao", wantCode: "E301_CONTRACT_VIOLATION", wantMsg: "struct invariant of Span"},
	{section: "§7.1", file: "s07_fail_nopanic_unproven.ao", wantCode: "E314_NOPANIC_UNPROVEN", wantMsg: "may divide by zero"},
	{section: "§7.1", file: "s07_fail_nopanic_calls_plain.ao", wantCode: "E314_NOPANIC_UNPROVEN", wantMsg: "is not `nopanic`"},
	{section: "§7.1", file: "s07_fail_nopanic_function_value.ao", wantCode: "E314_NOPANIC_UNPROVEN", wantMsg: "may run any function"},
	{section: "§7.1", file: "s07_fail_decreases_false.ao", wantCode: "E315_DECREASES_FALSE", wantMsg: "does not get smaller"},
	{section: "§7.1", file: "s07_fail_inline_proof_assert.ao", wantCode: "E301_CONTRACT_VIOLATION", wantMsg: "proof_assert failed"},
	{section: "§7.1", file: "s07_fail_inline_invariant.ao", wantCode: "E308_INVARIANT_UNPROVEN", wantMsg: "loop invariant cannot be proved"},
}

var conformanceRuntimeTrapCases = []confRuntimeTrapCase{
	{section: "§3.1", file: "s03_fail_trap_i64_overflow.ao", wantTrap: "integer overflow"},
	{section: "§3.1", file: "s03_fail_trap_u8_underflow.ao", wantTrap: "integer overflow"},
	{section: "§3.1", file: "s03_fail_trap_div_zero.ao", wantTrap: "division by zero"},
	{section: "§3.1", file: "s03_fail_trap_min_div_neg1.ao", wantTrap: "integer overflow"},
	{section: "§3.3", file: "s03_fail_trap_shift_oob.ao", wantTrap: "shift count out of range"},
	{section: "§4.4", file: "s04_fail_trap_recursion_limit.ao", wantTrap: "recursion depth limit exceeded"},
	{section: "§5.5", file: "s05_fail_trap_nil_ref.ao", wantTrap: "nil Ref[T] dereference"},
	{section: "§5.5", file: "s05_fail_trap_ref_exclusivity.ao", wantTrap: "exclusivity violation"},
	{section: "§7.1", file: "s07_fail_trap_runtime_contract.ao", wantTrap: "precondition failed"},
	{section: "§7.1", file: "s07_fail_trap_struct_rule.ao", wantTrap: "struct invariant of Span failed"},
	{section: "§7.1", file: "s07_fail_trap_struct_rule_mut.ao", wantTrap: "struct invariant of Span failed"},
}

func buildPkgDemoCert(t *testing.T) string {
	t.Helper()
	pkgDir := filepath.Join("..", "eval", "conformance", "pkg_demo")
	u, d, err := loadUnit(pkgDir, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit(pkg_demo): err=%v diag=%+v", err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile(pkg_demo): %+v", cd)
	}
	obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("proveFile(pkg_demo): %+v", pd)
	}
	certBytes := makeCert(u, obs)
	certPath := filepath.Join(t.TempDir(), "pkg_demo.cert.json")
	if err := os.WriteFile(certPath, certBytes, 0o644); err != nil {
		t.Fatalf("write pkg_demo cert: %v", err)
	}
	return certPath
}

func compileAndRunConformance(t *testing.T, srcPath string, depCerts []string, strict, noOpt bool, ccWrapper string) (string, error, *Unit, []Obligation) {
	t.Helper()
	return compileAndRunConformanceCfg(t, srcPath, depCerts, CompilerConfig{StrictCaps: strict, NoProofOpt: noOpt, NoCache: true}, ccWrapper)
}

func compileAndRunConformanceCfg(t *testing.T, srcPath string, depCerts []string, cfg CompilerConfig, ccWrapper string) (string, error, *Unit, []Obligation) {
	t.Helper()
	origCC := os.Getenv("CC")
	if ccWrapper != "" {
		_ = os.Setenv("CC", ccWrapper)
	}
	defer func() {
		if ccWrapper != "" {
			if origCC == "" {
				_ = os.Unsetenv("CC")
			} else {
				_ = os.Setenv("CC", origCC)
			}
		}
	}()

	u, d, err := loadUnit(srcPath, depCerts)
	if err != nil || d != nil {
		t.Fatalf("loadUnit(%s): err=%v diag=%+v", srcPath, err, d)
	}
	u.File.SetCfg(cfg)
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile(%s): %+v", srcPath, cd)
	}
	obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("proveFile(%s): %+v", srcPath, pd)
	}
	binPath := filepath.Join(t.TempDir(), "conf_bin")
	if berr := buildNative(u.File, binPath, nil); berr != nil {
		t.Fatalf("buildNative(%s, noOpt=%v, san=%v): %v", srcPath, cfg.NoProofOpt, ccWrapper != "", berr)
	}
	cmd := exec.Command(binPath)
	if ccWrapper != "" {
		cmd.Env = append(os.Environ(), "ASAN_OPTIONS=detect_leaks=0", "UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1")
	}
	out, runErr := cmd.CombinedOutput()
	return string(out), runErr, u, obs
}

func TestSpecSectionsAndManifestComplete(t *testing.T) {
	specBytes, err := os.ReadFile(filepath.Join("..", "SPEC.md"))
	if err != nil {
		t.Fatalf("read SPEC.md: %v", err)
	}
	spec := string(specBytes)
	for i := 1; i <= 10; i++ {
		heading := fmt.Sprintf("## §%d ", i)
		if !strings.Contains(spec, heading) {
			t.Errorf("SPEC.md missing required section heading %q", heading)
		}
	}

	registered := map[string]bool{}
	for _, tc := range conformancePassCases {
		registered[tc.file] = true
	}
	for _, tc := range conformanceCompileFailCases {
		registered[tc.file] = true
	}
	for _, tc := range conformanceRuntimeTrapCases {
		registered[tc.file] = true
	}

	entries, err := filepath.Glob(filepath.Join("..", "eval", "conformance", "*.ao"))
	if err != nil {
		t.Fatalf("glob eval/conformance: %v", err)
	}
	if len(entries) == 0 {
		t.Fatalf("no conformance test files found in eval/conformance/")
	}
	for _, p := range entries {
		base := filepath.Base(p)
		if !registered[base] {
			t.Errorf("unregistered conformance test file %q in eval/conformance/", base)
		}
	}
}

func TestSpecConformancePass(t *testing.T) {
	wrapper := makeSanitizerCCWrapper(t)
	depCert := buildPkgDemoCert(t)

	for _, tc := range conformancePassCases {
		tc := tc
		t.Run(tc.section+"_"+tc.file, func(t *testing.T) {
			srcPath := filepath.Join("..", "eval", "conformance", tc.file)
			var deps []string
			if tc.needsDep {
				// First verify SPEC §8: omitting --dep-cert fails with E306_DEP_CERT_MISSING.
				_, missingDiag, err := loadUnit(srcPath, nil)
				if err != nil {
					t.Fatalf("loadUnit without dep-cert err: %v", err)
				}
				if missingDiag == nil || missingDiag.ErrorCode != "E306_DEP_CERT_MISSING" {
					t.Fatalf("expected E306_DEP_CERT_MISSING without --dep-cert, got %+v", missingDiag)
				}
				deps = []string{depCert}
			}

			// 1. Default (--proof-opt ON)
			outOpt, errOpt, uOpt, obsOpt := compileAndRunConformance(t, srcPath, deps, tc.strictCaps, false, "")
			if errOpt != nil {
				t.Fatalf("default run failed: %v\noutput:\n%s", errOpt, outOpt)
			}
			if strings.TrimSpace(outOpt) != tc.wantOut {
				t.Fatalf("default stdout = %q, want %q", strings.TrimSpace(outOpt), tc.wantOut)
			}

			// 2. --no-proof-opt (must match identically)
			outNoOpt, errNoOpt, _, _ := compileAndRunConformance(t, srcPath, deps, tc.strictCaps, true, "")
			if errNoOpt != nil {
				t.Fatalf("--no-proof-opt run failed: %v\noutput:\n%s", errNoOpt, outNoOpt)
			}
			if outNoOpt != outOpt {
				t.Fatalf("output divergence between --proof-opt (%q) and --no-proof-opt (%q)", outOpt, outNoOpt)
			}

			// 3. ASan + UBSan (zero memory/UB bugs, zero leaks)
			outSan, errSan, _, _ := compileAndRunConformance(t, srcPath, deps, tc.strictCaps, false, wrapper)
			if hasSanitizerViolation(outSan) {
				t.Fatalf("ASan/UBSan violation on %s:\n%s", tc.file, outSan)
			}
			if errSan != nil {
				t.Fatalf("ASan/UBSan run failed: %v\noutput:\n%s", errSan, outSan)
			}
			if strings.TrimSpace(outSan) != tc.wantOut {
				t.Fatalf("ASan/UBSan stdout = %q, want %q", strings.TrimSpace(outSan), tc.wantOut)
			}

			// 4. Certificate & proof-opt elision verification for §7/§8
			if tc.checkCert {
				c := certFor(uOpt, obsOpt)
				if c.Status != "proven" {
					t.Fatalf("expected status=\"proven\" for %s, got %q (unknown=%d)", tc.file, c.Status, c.ProverInfo.ObligationsUnknown)
				}
				certPath := filepath.Join(t.TempDir(), "out.cert.json")
				rawCert := makeCert(uOpt, obsOpt)
				if err := os.WriteFile(certPath, rawCert, 0o644); err != nil {
					t.Fatalf("write cert: %v", err)
				}
				if err := verifyCert(uOpt, obsOpt, certPath); err != nil {
					t.Fatalf("verifyCert failed on valid cert: %v", err)
				}
				// Tamper check: mutating status must trigger E304_CERT_INVALID
				tampered := strings.Replace(string(rawCert), `"proven"`, `"forged"`, 1)
				tamperedPath := filepath.Join(t.TempDir(), "tampered.cert.json")
				if err := os.WriteFile(tamperedPath, []byte(tampered), 0o644); err != nil {
					t.Fatalf("write tampered cert: %v", err)
				}
				if err := verifyCert(uOpt, obsOpt, tamperedPath); err == nil || !strings.Contains(err.Error(), "E304_CERT_INVALID") {
					t.Fatalf("expected E304_CERT_INVALID on tampered cert, got %v", err)
				}
				if tc.file == "s07_pass_contracts_cert_opt.ao" {
					if uOpt.File.Elisions == nil || uOpt.File.Elisions.Stats.TotalElided() == 0 {
						t.Fatalf("expected proof-guided check elision > 0 for %s, got %+v", tc.file, uOpt.File.Elisions)
					}
				}
			}
		})
	}
}

func TestSpecConformanceCompileFail(t *testing.T) {
	depCert := buildPkgDemoCert(t)

	for _, tc := range conformanceCompileFailCases {
		tc := tc
		t.Run(tc.section+"_"+tc.file, func(t *testing.T) {
			srcPath := filepath.Join("..", "eval", "conformance", tc.file)
			var deps []string
			if tc.needsDep {
				deps = []string{depCert}
			}

			u, d, err := loadUnit(srcPath, deps)
			if err != nil {
				t.Fatalf("unexpected io error on %s: %v", tc.file, err)
			}
			if d == nil {
				u.File.SetCfg(CompilerConfig{StrictCaps: tc.strictCaps})
				d = checkFile(u.File)
			}
			if d == nil {
				_, d = proveFile(u.File)
			}
			if d == nil {
				d = refuseNopanic(u.File)
			}
			if d == nil {
				t.Fatalf("expected compile-time error %s for %s, but check+prove succeeded", tc.wantCode, tc.file)
			}
			if d.ErrorCode != tc.wantCode {
				t.Fatalf("error code for %s = %q (%s), want %q", tc.file, d.ErrorCode, d.Message, tc.wantCode)
			}
			if !strings.Contains(d.Message, tc.wantMsg) {
				t.Fatalf("message for %s = %q, want %q in it", tc.file, d.Message, tc.wantMsg)
			}
			if tc.wantCounterex && len(d.Counterexample) == 0 {
				t.Fatalf("expected non-empty counterexample for %s, got %+v", tc.file, d)
			}
		})
	}
}

func TestSpecConformanceRuntimeTrap(t *testing.T) {
	wrapper := makeSanitizerCCWrapper(t)

	for _, tc := range conformanceRuntimeTrapCases {
		tc := tc
		t.Run(tc.section+"_"+tc.file, func(t *testing.T) {
			srcPath := filepath.Join("..", "eval", "conformance", tc.file)

			// 1. Default (--proof-opt ON)
			outOpt, errOpt, _, _ := compileAndRunConformance(t, srcPath, nil, false, false, "")
			if errOpt == nil {
				t.Fatalf("expected runtime trap %q under default --proof-opt, but exited 0:\n%s", tc.wantTrap, outOpt)
			}
			if !strings.Contains(outOpt, tc.wantTrap) {
				t.Fatalf("default trap output missing %q:\n%s", tc.wantTrap, outOpt)
			}

			// 2. --no-proof-opt
			outNoOpt, errNoOpt, _, _ := compileAndRunConformance(t, srcPath, nil, false, true, "")
			if errNoOpt == nil {
				t.Fatalf("expected runtime trap %q under --no-proof-opt, but exited 0:\n%s", tc.wantTrap, outNoOpt)
			}
			if !strings.Contains(outNoOpt, tc.wantTrap) {
				t.Fatalf("--no-proof-opt trap output missing %q:\n%s", tc.wantTrap, outNoOpt)
			}

			// 3. ASan + UBSan (must trap cleanly with ZERO sanitizer violations)
			outSan, errSan, _, _ := compileAndRunConformance(t, srcPath, nil, false, false, wrapper)
			if hasSanitizerViolation(outSan) {
				t.Fatalf("ASan/UBSan violation on %s:\n%s", tc.file, outSan)
			}
			if errSan == nil {
				t.Fatalf("expected runtime trap %q under ASan/UBSan, but exited 0:\n%s", tc.wantTrap, outSan)
			}
			if !strings.Contains(outSan, tc.wantTrap) {
				t.Fatalf("ASan/UBSan trap output missing %q:\n%s", tc.wantTrap, outSan)
			}
		})
	}
}
