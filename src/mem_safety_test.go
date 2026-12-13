package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func makeSanitizerCCWrapper(t *testing.T) string {
	t.Helper()
	cc, err := exec.LookPath("clang")
	if err != nil {
		cc, err = exec.LookPath("gcc")
		if err != nil {
			t.Skip("neither clang nor gcc found for ASan/UBSan test")
		}
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "sancc.sh")
	script := "#!/bin/sh\n" +
		"args=\"\"\n" +
		"for a in \"$@\"; do\n" +
		"  case \"$a\" in\n" +
		"    -O2) args=\"$args -O1\" ;;\n" +
		"    *) args=\"$args \\\"$a\\\"\" ;;\n" +
		"  esac\n" +
		"done\n" +
		"eval \"exec " + cc + " -fsanitize=address,undefined -fno-omit-frame-pointer -g $args\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatalf("write wrapper: %v", err)
	}
	return wrapper
}

func runAionUnderSanitizer(t *testing.T, wrapper, srcPath string) (string, error) {
	t.Helper()
	u, d, err := loadUnit(srcPath, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit(%s): err=%v diag=%+v", srcPath, err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile(%s): %+v", srcPath, cd)
	}
	origCC := os.Getenv("CC")
	origNoCache := noCacheFlag
	_ = os.Setenv("CC", wrapper)
	noCacheFlag = true
	defer func() {
		if origCC == "" {
			_ = os.Unsetenv("CC")
		} else {
			_ = os.Setenv("CC", origCC)
		}
		noCacheFlag = origNoCache
	}()

	binPath := filepath.Join(t.TempDir(), "test_bin")
	if bdiag := buildNative(u.File, binPath, nil); bdiag != nil {
		t.Fatalf("buildNative(%s) under ASan/UBSan failed: %+v", srcPath, bdiag)
	}
	cmd := exec.Command(binPath)
	cmd.Env = append(os.Environ(), "ASAN_OPTIONS=detect_leaks=0", "UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1")
	out, runErr := cmd.CombinedOutput()
	return string(out), runErr
}

func hasSanitizerViolation(out string) bool {
	return strings.Contains(out, "AddressSanitizer") ||
		strings.Contains(out, "UndefinedBehaviorSanitizer") ||
		strings.Contains(out, "runtime error:") ||
		strings.Contains(out, "SUMMARY: ")
}

func TestEvalMemSafetyRegressions(t *testing.T) {
	wrapper := makeSanitizerCCWrapper(t)

	// Compile-time rejections (must fail checkFile with expected error code).
	checkRejects := []struct {
		file     string
		wantCode string
	}{
		{"fail_mem_2_1_mut_field_alias.ao", "E102_MUT_ALIAS"},
		{"fail_mem_2_1_mut_elem_alias.ao", "E102_MUT_ALIAS"},
		{"fail_mem_2_1_mut_method_alias.ao", "E102_MUT_ALIAS"},
		{"fail_mem_2_2_ref_thread_race.ao", "E112_THREAD_UNSAFE_CAPTURE"},
		{"fail_mem_2_2_ref_chan_send.ao", "E112_THREAD_UNSAFE_CAPTURE"},
		{"fail_mem_2_2_ref_in_struct_thread.ao", "E112_THREAD_UNSAFE_CAPTURE"},
		{"fail_mem_2_4_enum_closure_escape.ao", "E105_SCOPED_ESCAPE"},
	}
	for _, tc := range checkRejects {
		t.Run(tc.file, func(t *testing.T) {
			p := filepath.Join("..", "eval", "tests", tc.file)
			u, d, err := loadUnit(p, nil)
			if err != nil {
				t.Fatalf("loadUnit(%s): %v", p, err)
			}
			if d == nil {
				d = checkFile(u.File)
			}
			if d == nil {
				t.Fatalf("expected compile-time rejection %s for %s, but check passed", tc.wantCode, tc.file)
			}
			if tc.wantCode != "" && d.ErrorCode != tc.wantCode {
				t.Fatalf("expected error code %s for %s, got %s (%s)", tc.wantCode, tc.file, d.ErrorCode, d.Message)
			}
		})
	}

	// Runtime trap regressions: must compile, trap cleanly (non-zero exit),
	// and trigger ZERO ASan/UBSan violations.
	runtimeTraps := []struct {
		file       string
		wantSubstr string
	}{
		{"fail_mem_2_3_slice_alloc_overflow.ao", "slice allocation size overflow"},
		{"fail_mem_2_3_chan_alloc_overflow.ao", "channel allocation size overflow"},
		{"fail_mem_2_5_double_thread_join.ao", "invalid or already-joined thread handle"},
		{"fail_mem_2_5_forged_thread_handle.ao", "invalid or already-joined thread handle"},
		{"fail_mem_2_5_chan_uaf.ao", "invalid or freed channel handle"},
		{"fail_mem_2_5_forged_mutex_handle.ao", "invalid or freed mutex handle"},
		{"fail_mem_2_7_shift_oob.ao", "shift count out of range"},
		{"fail_mem_2_7_nil_ref_read.ao", "nil Ref[T] dereference"},
		{"fail_mem_2_7_deep_recursion.ao", "stack overflow: recursion depth limit exceeded"},
		{"fail_mem_2_7_u8_slice_overflow.ao", "integer overflow"},
	}
	for _, tc := range runtimeTraps {
		t.Run(tc.file, func(t *testing.T) {
			p := filepath.Join("..", "eval", "tests", tc.file)
			out, err := runAionUnderSanitizer(t, wrapper, p)
			if hasSanitizerViolation(out) {
				t.Fatalf("ASan/UBSan violation on %s:\n%s", tc.file, out)
			}
			if err == nil {
				t.Fatalf("expected runtime trap on %s, but program exited 0\n%s", tc.file, out)
			}
			if tc.wantSubstr != "" && !strings.Contains(out, tc.wantSubstr) {
				t.Fatalf("expected trap output containing %q for %s, got:\n%s", tc.wantSubstr, tc.file, out)
			}
		})
	}

	// Must pass cleanly under ASan + UBSan (exit 0, zero sanitizer errors).
	passFiles := []string{
		"pass_mem_2_1_closure_keepalive.ao",
		"pass_mem_2_6_with_mut_nested.ao",
		"pass_mem_2_7_deep_ref_free.ao",
		"pass_mem_2_8_region_break_continue_escape.ao",
	}
	for _, name := range passFiles {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join("..", "eval", "tests", name)
			out, err := runAionUnderSanitizer(t, wrapper, p)
			if hasSanitizerViolation(out) {
				t.Fatalf("ASan/UBSan violation on %s:\n%s", name, out)
			}
			if err != nil {
				t.Fatalf("%s failed under ASan/UBSan: %v\n%s", name, err, out)
			}
		})
	}
}
