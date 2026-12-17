package main

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// makeSanitizerCCWrapper writes the script once for the whole run: macOS takes about half a
// second to check each new program or script at its first start, one after another.
func makeSanitizerCCWrapper(t *testing.T) string {
	t.Helper()
	cc, err := exec.LookPath("clang")
	if err != nil {
		cc, err = exec.LookPath("gcc")
		if err != nil {
			t.Skip("neither clang nor gcc found for ASan/UBSan test")
		}
	}
	wrapper := sharedFile(t, "sancc.sh")
	if _, err := os.Stat(wrapper); err == nil {
		return wrapper
	}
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
	return runSanitizedHere(t, srcPath)
}

// runSanitizedHere changes no shared setting; the caller has chosen the sanitizer (useSanitizerCC).
func runSanitizedHere(t *testing.T, srcPath string) (string, error) {
	t.Helper()
	u, d, err := loadUnit(srcPath, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit(%s): err=%v diag=%+v", srcPath, err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile(%s): %+v", srcPath, cd)
	}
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
	useSanitizerCC(t) // set once for all cases: the ones that build run side by side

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
		{"fail_mem_2_9_rec_struct.ao", "E200_TYPE_ERROR"},
		{"fail_mem_2_9_deep_nesting.ao", "E001_PARSE_ERROR"},
		{"fail_mem_r2_dup_var.ao", "E200_TYPE_ERROR"},
		{"fail_mem_r2_no_main.ao", "E200_TYPE_ERROR"},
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
		{"fail_mem_r2_1_ref_alias_mut_call.ao", "exclusivity violation"},
		{"fail_mem_r2_1_ref_alias_mut_write.ao", "exclusivity violation"},
		{"fail_mem_r2_1_ref_alias_read_with.ao", "exclusivity violation"},
	}
	for _, tc := range runtimeTraps {
		tc := tc
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join("..", "eval", "tests", tc.file)
			out, err := runSanitizedHere(t, p)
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
		"pass_mem_2_9_fn_value_var.ao",
		"pass_mem_2_9_mut_elem_field.ao",
		"pass_mem_2_9_nested_slice.ao",
		"pass_r2_2_mut_number_writeback.ao",
	}
	for _, name := range passFiles {
		name := name
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join("..", "eval", "tests", name)
			out, err := runSanitizedHere(t, p)
			if hasSanitizerViolation(out) {
				t.Fatalf("ASan/UBSan violation on %s:\n%s", name, out)
			}
			if err != nil {
				t.Fatalf("%s failed under ASan/UBSan: %v\n%s", name, err, out)
			}
		})
	}
}

// Phase 2 fuzz smoke test: mutate real examples through parseFile+checkFile
// (must never panic) and run randomized memory-intensive programs under ASan/UBSan.
func TestMemSafetyFuzzNoCrashOrSanitizerViolation(t *testing.T) {
	// 1. Parser/checker mutation fuzzing (never panic on malformed/nested inputs).
	examples, err := filepath.Glob(filepath.Join("..", "examples", "*.ao"))
	if err != nil || len(examples) == 0 {
		t.Fatalf("glob examples: err=%v count=%d", err, len(examples))
	}
	var corpus []string
	for _, p := range examples {
		b, err := os.ReadFile(p)
		if err == nil && len(b) > 0 && len(b) < 6000 {
			corpus = append(corpus, string(b))
		}
	}
	toks := []string{
		"{", "}", "(", ")", "[", "]", "mut ", "move ", "with ", "match ", "func ",
		".", ",", ":=", "=", "[]", "Ref[", "Map[", "<<", "-", "\"", "return ",
		"enum ", "type ", "interface ", "struct ", "for ", "if ", "nil", "0",
		"9223372036854775808", "=>", "_",
	}
	rng := rand.New(rand.NewSource(20261213))
	for iter := 0; iter < 200; iter++ {
		s := corpus[rng.Intn(len(corpus))]
		mutations := 1 + rng.Intn(3)
		for m := 0; m < mutations && len(s) > 0; m++ {
			pos := rng.Intn(len(s))
			switch rng.Intn(4) {
			case 0:
				s = s[:pos]
			case 1:
				end := pos + 1 + rng.Intn(12)
				if end > len(s) {
					end = len(s)
				}
				s = s[:pos] + s[end:]
			case 2:
				s = s[:pos] + toks[rng.Intn(len(toks))] + s[pos:]
			case 3:
				srcPos := rng.Intn(len(s))
				srcEnd := srcPos + 1 + rng.Intn(32)
				if srcEnd > len(s) {
					srcEnd = len(s)
				}
				s = s[:pos] + s[srcPos:srcEnd] + s[pos:]
			}
		}
		func(code string, idx int) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("compiler panic on fuzz iteration %d: %v\nsource:\n%s", idx, r, code)
				}
			}()
			f, d := parseFile("fuzz.ao", code)
			if d == nil && f != nil {
				_ = checkFile(f)
			}
		}(s, iter)
	}

	// 2. Randomized valid memory-heavy Aion programs under ASan + UBSan.
	wrapper := makeSanitizerCCWrapper(t)
	var sb strings.Builder
	sb.WriteString("package main\n")
	sb.WriteString("type Item struct { name str\n count i64 }\n")
	sb.WriteString("type Box struct { items []Item\n one Item }\n")
	sb.WriteString("func bump(mut xs []Item, tag str) i64 {\n")
	sb.WriteString("    push(mut xs, Item{name: tag + \"!\", count: len(xs)})\n")
	sb.WriteString("    return len(xs)\n}\n")
	sb.WriteString("func main() i64 {\n")
	sb.WriteString("    var boxes []Box = make([]Box, 0)\n")
	sb.WriteString("    var grid [][]i64 = make([][]i64, 0)\n")
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&sb, "    region r%d {\n", i)
		fmt.Fprintf(&sb, "        var b%d Box = Box{items: make([]Item, 0), one: Item{name: \"a\" + \"%d\", count: %d}}\n", i, i, i)
		fmt.Fprintf(&sb, "        _ = bump(mut b%d.items, \"k\" + \"%d\")\n", i, i)
		fmt.Fprintf(&sb, "        with mut it := b%d.items[0] { it.count = it.count + %d }\n", i, i+1)
		fmt.Fprintf(&sb, "        push(mut boxes, b%d)\n", i)
		fmt.Fprintf(&sb, "        var row%d []i64 = make([]i64, 0)\n", i)
		fmt.Fprintf(&sb, "        push(mut row%d, %d)\n", i, i*3)
		fmt.Fprintf(&sb, "        push(mut grid, row%d)\n", i)
		fmt.Fprintf(&sb, "    }\n")
	}
	sb.WriteString("    assert(len(boxes) == 20)\n")
	sb.WriteString("    assert(len(grid) == 20)\n")
	sb.WriteString("    assert(boxes[19].items[0].count == 20)\n")
	sb.WriteString("    assert(grid[19][0] == 57)\n")
	sb.WriteString("    return 0\n}\n")

	fuzzFile := filepath.Join(t.TempDir(), "mem_fuzz_valid.ao")
	if err := os.WriteFile(fuzzFile, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out, runErr := runAionUnderSanitizer(t, wrapper, fuzzFile)
	if hasSanitizerViolation(out) {
		t.Fatalf("ASan/UBSan violation in fuzz valid program:\n%s", out)
	}
	if runErr != nil {
		t.Fatalf("fuzz valid program failed under ASan/UBSan: %v\n%s", runErr, out)
	}
}
