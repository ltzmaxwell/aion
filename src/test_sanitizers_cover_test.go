package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestAionc(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "aionc")
	goBin := findExecOnCommonPath("go")
	if goBin == "" {
		goBin = "go"
	}
	cmd := exec.Command(goBin, "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build aionc failed: %v\n%s", err, string(out))
	}
	return bin
}

func TestSanitizerConfigCacheSaltAndMutualExclusion(t *testing.T) {
	base := CompilerConfig{}
	asan := CompilerConfig{ASan: true}
	tsan := CompilerConfig{TSan: true, ForceAtomicRC: true}
	cov := CompilerConfig{Cover: true, NoProofOpt: true}
	salts := map[string]string{
		"base": base.CacheSalt(),
		"asan": asan.CacheSalt(),
		"tsan": tsan.CacheSalt(),
		"cov":  cov.CacheSalt(),
	}
	seen := map[string]string{}
	for name, s := range salts {
		if prev, dup := seen[s]; dup {
			t.Fatalf("CacheSalt collision between %s and %s: %q", prev, name, s)
		}
		seen[s] = name
	}

	bin := buildTestAionc(t)
	cmd := exec.Command(bin, "test", "--asan", "--tsan", "stdlib/errors")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected --asan --tsan together to fail, got exit 0:\n%s", string(out))
	}
	if !strings.Contains(string(out), "cannot be used together") {
		t.Fatalf("expected mutual-exclusion error message, got:\n%s", string(out))
	}
}

func TestSanitizerASanCatchesCFFIBugAndPassesStdlib(t *testing.T) {
	bin := buildTestAionc(t)

	// 1. Positive: real stdlib package passes cleanly under `aionc test --asan`.
	cmd := exec.Command(bin, "test", "--asan", "--no-cache", "stdlib/collections")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("aionc test --asan stdlib/collections failed: %v\n%s", err, string(out))
	}

	// 2. Negative: intentional C-FFI heap buffer overflow MUST be caught by ASan.
	dir := t.TempDir()
	badC := filepath.Join(dir, "bad_ffi.c")
	cSrc := `#include <stdint.h>
#include <stdlib.h>
int64_t trigger_heap_oob(void) {
    volatile char* p = (volatile char*)malloc(4);
    if (!p) return 0;
    p[16] = 42;
    int64_t v = (int64_t)p[0];
    free((void*)p);
    return v;
}
`
	if err := os.WriteFile(badC, []byte(cSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	aoSrc := `package main
extern "C" func trigger_heap_oob() i64
func test_bad_ffi() {
    v := trigger_heap_oob()
    assert(v >= -1000, "unreachable")
}
`
	aoPath := filepath.Join(dir, "bad_test.ao")
	if err := os.WriteFile(aoPath, []byte(aoSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd2 := exec.Command(bin, "test", "--asan", "--no-cache", "--c-src", badC, aoPath)
	out2, err2 := cmd2.CombinedOutput()
	if err2 == nil {
		t.Fatalf("expected --asan to fail on C-FFI heap-buffer-overflow, got exit 0:\n%s", string(out2))
	}
	if !strings.Contains(string(out2), "AddressSanitizer") && !strings.Contains(string(out2), "heap-buffer-overflow") {
		t.Fatalf("expected AddressSanitizer diagnostic in output, got:\n%s", string(out2))
	}

	// 2b. Negative: C-FFI signed integer overflow MUST fail non-zero under --asan (-fno-sanitize-recover=undefined).
	ubDir := t.TempDir()
	ubC := filepath.Join(ubDir, "ub_ffi.c")
	ubCSrc := `#include <stdint.h>
#include <limits.h>
int64_t trigger_signed_overflow(int64_t x) {
    return x + 1;
}
`
	if err := os.WriteFile(ubC, []byte(ubCSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	ubAo := `package main
extern "C" func trigger_signed_overflow(x i64) i64
func test_ub_overflow() {
    _ = trigger_signed_overflow(9223372036854775807)
}
`
	ubAoPath := filepath.Join(ubDir, "ub_test.ao")
	if err := os.WriteFile(ubAoPath, []byte(ubAo), 0o644); err != nil {
		t.Fatal(err)
	}
	ubCmd := exec.Command(bin, "test", "--asan", "--no-cache", "--c-src", ubC, ubAoPath)
	ubOut, ubErr := ubCmd.CombinedOutput()
	if ubErr == nil {
		t.Fatalf("expected --asan (-fno-sanitize-recover=undefined) to fail on signed overflow, got exit 0:\n%s", string(ubOut))
	}
	if !strings.Contains(string(ubOut), "runtime error") && !strings.Contains(string(ubOut), "overflow") {
		t.Fatalf("expected UBSan overflow error, got:\n%s", string(ubOut))
	}

	// 3. Negative: arena chunk poisoning catches use-after-free inside a region slab.
	arenaDir := t.TempDir()
	arenaAo := `package main
func main() i64 {
    region r {
        var s = make([]i64, 4)
        s[0] = 77
    }
    return 0
}
`
	arenaPath := filepath.Join(arenaDir, "arena.ao")
	if err := os.WriteFile(arenaPath, []byte(arenaAo), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(arenaPath, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit arena: %v %+v", err, d)
	}
	u.File.SetCfg(CompilerConfig{ASan: true})
	if d := checkAndLower(u.File); d != nil {
		t.Fatalf("checkAndLower arena: %+v", d)
	}
	csrc, err := genC(u.File)
	if err != nil {
		t.Fatalf("genC arena: %v", err)
	}
	if !strings.Contains(csrc, "ASAN_POISON_MEMORY_REGION") || !strings.Contains(csrc, "ASAN_UNPOISON_MEMORY_REGION") {
		t.Fatalf("expected ASan arena poison/unpoison macros in emitted C runtime")
	}
	// Verify live arena UAF triggers use-after-poison in a tiny standalone C probe using Aion's runtime.
	probeC := stripCMain(csrc) + `
int main(void) {
    AionArenaChunk* ac = (AionArenaChunk*)aion_xmalloc(sizeof(AionArenaChunk) + 4096);
    ac->live_refs = 1; ac->used = 0; ac->cap = 4096; ac->prev = NULL;
    aion_cur_arena = ac;
    volatile int64_t* p = (volatile int64_t*)aion_rc_alloc(32);
    p[0] = 123;
    aion_rc_dec((void*)p);
    int64_t bad = p[0]; // use-after-poison inside live arena slab!
    aion_cur_arena = NULL;
    aion_arena_chunk_release(ac);
    return (int)bad;
}
`
	probePath := filepath.Join(arenaDir, "arena_uaf.c")
	probeBin := filepath.Join(arenaDir, "arena_uaf")
	if err := os.WriteFile(probePath, []byte(probeC), 0o644); err != nil {
		t.Fatal(err)
	}
	cc, err := findCCompiler()
	if err != nil {
		t.Skipf("no C compiler: %v", err)
	}
	if out, err := exec.Command(cc, "-g", "-O1", "-std=c11", "-fsanitize=address,undefined", "-fno-omit-frame-pointer", "-Wno-parentheses-equality", "-Wno-unused-function", probePath, "-o", probeBin).CombinedOutput(); err != nil {
		t.Fatalf("compile arena UAF probe failed: %v\n%s", err, string(out))
	}
	uafOut, uafErr := exec.Command(probeBin).CombinedOutput()
	if uafErr == nil {
		t.Fatalf("expected ASan use-after-poison trap on freed arena object, got exit 0:\n%s", string(uafOut))
	}
	if !strings.Contains(string(uafOut), "use-after-poison") {
		t.Fatalf("expected use-after-poison in ASan output, got:\n%s", string(uafOut))
	}
}

func TestSanitizerTSanMultiThreadedStdlibZeroRaces(t *testing.T) {
	bin := buildTestAionc(t)

	// Run multi-threaded std/sync and std/http suites natively under --tsan!
	for _, pkg := range []string{"stdlib/sync", "stdlib/http"} {
		cmd := exec.Command(bin, "test", "--tsan", "--no-cache", pkg)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("aionc test --tsan %s failed: %v\n%s", pkg, err, string(out))
		}
		if strings.Contains(string(out), "WARNING: ThreadSanitizer") {
			t.Fatalf("ThreadSanitizer reported a data race in %s:\n%s", pkg, string(out))
		}
	}
}

func TestCoverageAccurateDeadFnGenericsAndPanicFlush(t *testing.T) {
	bin := buildTestAionc(t)

	// 1. Package with live fn, partial branch fn, dead fn (0%), multi-instantiation generic fn, and uncalled generic fn (0%).
	dir := t.TempDir()
	pkgSrc := `package demo

func live_add(a i64, b i64) i64 {
    c := wrap_add(a, b)
    return c
}

func branchy(x i64) i64 {
    if x > 0 {
        return 1
    } else {
        return 2
    }
}

func never_called(x i64) i64 {
    y := wrap_add(x, 10)
    return y
}

func id_generic[T](x T) T {
    v := x
    return v
}

func dead_generic[T](x T) T {
    return x
}

func foo__bar(x i64) i64 {
    ghost var g i64 = x
    g = wrap_add(g, 1)
    return wrap_add(x, 1)
}
`
	testSrc := `package demo

func test_demo() {
    assert(live_add(2, 3) == 5, "live_add")
    assert(branchy(10) == 1, "branchy")
    assert(id_generic[i64](7) == 7, "gen i64")
    assert(str_eq(id_generic[str]("ok"), "ok"), "gen str")
    assert(foo__bar(41) == 42, "foo__bar")
}
`
	if err := os.WriteFile(filepath.Join(dir, "demo.ao"), []byte(pkgSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "demo_test.ao"), []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bin, "test", "--cover-json", dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("aionc test --cover-json failed: %v\n%s", err, string(out))
	}
	var payload struct {
		Status   string       `json:"status"`
		Coverage *CoverReport `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &payload); err != nil {
		t.Fatalf("failed to parse --cover-json output: %v\nraw:\n%s", err, string(out))
	}
	if payload.Status != "ok" || payload.Coverage == nil {
		t.Fatalf("unexpected --cover-json payload: %+v", payload)
	}
	fnByName := map[string]CoverFuncReport{}
	for _, fn := range payload.Coverage.Funcs {
		fnByName[fn.Func] = fn
	}
	if fn, ok := fnByName["live_add"]; !ok || fn.Percent != 100.0 {
		t.Fatalf("expected live_add 100%%, got %+v (ok=%v)", fn, ok)
	}
	if fn, ok := fnByName["never_called"]; !ok || fn.CoveredLines != 0 || fn.TotalLines < 2 || fn.Percent != 0.0 {
		t.Fatalf("expected never_called 0%% with >=2 lines, got %+v (ok=%v)", fn, ok)
	}
	if fn, ok := fnByName["branchy"]; !ok || fn.Percent <= 0.0 || fn.Percent >= 100.0 {
		t.Fatalf("expected branchy partial coverage (0 < pct < 100), got %+v (ok=%v)", fn, ok)
	}
	if fn, ok := fnByName["id_generic"]; !ok || fn.TotalLines != 2 || fn.CoveredLines != 2 {
		t.Fatalf("expected id_generic monomorphized instances merged to 2/2 lines, got %+v (ok=%v)", fn, ok)
	}
	if fn, ok := fnByName["dead_generic"]; !ok || fn.CoveredLines != 0 || fn.TotalLines < 1 {
		t.Fatalf("expected uninstantiated dead_generic 0%%, got %+v (ok=%v)", fn, ok)
	}
	if fn, ok := fnByName["foo__bar"]; !ok || fn.Percent != 100.0 || fn.TotalLines != 1 {
		t.Fatalf("expected foo__bar preserved name with ghost lines excluded (100%%, 1 line), got %+v (ok=%v)", fn, ok)
	}

	// 2. Verify coverage still flushes when a test panics via `aion_fail` (`assert(false, ...)`).
	failDir := t.TempDir()
	failPkg := `package faildemo
func step_before_fail(x i64) i64 {
    return wrap_add(x, 1)
}
`
	failTest := `package faildemo
func test_panics() {
    r := step_before_fail(4)
    assert(r == 999, "intentional failure")
}
`
	if err := os.WriteFile(filepath.Join(failDir, "f.ao"), []byte(failPkg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(failDir, "f_test.ao"), []byte(failTest), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdFail := exec.Command(bin, "test", "--cover-json", failDir)
	outFail, errFail := cmdFail.CombinedOutput()
	if errFail == nil {
		t.Fatalf("expected panic test to fail, got exit 0:\n%s", string(outFail))
	}
	// Find JSON line in output.
	var foundJSON bool
	for _, line := range strings.Split(string(outFail), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var fp struct {
			Status   string       `json:"status"`
			Coverage *CoverReport `json:"coverage"`
		}
		if json.Unmarshal([]byte(line), &fp) == nil && fp.Coverage != nil {
			foundJSON = true
			if fp.Coverage.CoveredLines == 0 {
				t.Fatalf("expected flushed non-zero coverage on aion_fail, got %+v", fp.Coverage)
			}
		}
	}
	if !foundJSON {
		t.Fatalf("expected coverage JSON to be flushed even on aion_fail, got output:\n%s", string(outFail))
	}
}
