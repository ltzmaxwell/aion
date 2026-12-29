package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFastDevBuildAndSafeCacheKeyIsolation(t *testing.T) {
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "buildcache")
	t.Setenv("AION_CACHE_DIR", cacheDir)

	src := `package main

func sum_to(n i64) i64
    requires n >= 0 && n <= 10000
    ensures result >= 0
{
    var s i64 = 0
    var i i64 = 0
    for i < n
        invariant i >= 0 && i <= n && s >= 0
    {
        s = s + i
        i = i + 1
    }
    return s
}

func main(o OS) i64 {
    io := o.io()
    _ = io.println("SUM=" + i64_to_str(sum_to(100)))
    return 0
}
`
	aoPath := filepath.Join(tmp, "prog.ao")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(aoPath, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	if _, pd := proveFile(u.File); pd != nil {
		t.Fatalf("proveFile: %+v", pd)
	}

	// 1. Build in --dev (-O0) mode and verify output.
	u.File.mutateCfg(func(c *CompilerConfig) { c.DevBuild = true })
	devBin := filepath.Join(tmp, "prog_dev")
	if runtime.GOOS == "windows" {
		devBin += ".exe"
	}
	if err := buildNative(u.File, devBin, nil); err != nil {
		t.Fatalf("buildNative(--dev): %v", err)
	}
	out1, err := exec.Command(devBin).CombinedOutput()
	if err != nil || !strings.Contains(string(out1), "SUM=4950") {
		t.Fatalf("dev bin expected SUM=4950, err=%v out=%s", err, string(out1))
	}

	// 2. Build in release (-O2) mode and verify it creates a DISTINCT cache entry (not reusing -O0).
	u.File.mutateCfg(func(c *CompilerConfig) { c.DevBuild = false })
	relBin := filepath.Join(tmp, "prog_rel")
	if runtime.GOOS == "windows" {
		relBin += ".exe"
	}
	if err := buildNative(u.File, relBin, nil); err != nil {
		t.Fatalf("buildNative(-O2): %v", err)
	}
	out2, err := exec.Command(relBin).CombinedOutput()
	if err != nil || !strings.Contains(string(out2), "SUM=4950") {
		t.Fatalf("release bin expected SUM=4950, err=%v out=%s", err, string(out2))
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 2 {
		t.Fatalf("expected distinct cache entries for -O0 vs -O2, got %d", len(entries))
	}

	// 3. CC wrapper script change must produce a fresh cache entry (prevents ASan/normal cache collision).
	if runtime.GOOS != "windows" {
		realCC, err := findCCompiler()
		if err != nil {
			t.Fatal(err)
		}
		markerFile := filepath.Join(tmp, "cc_invoked.txt")
		wrap := filepath.Join(tmp, "cc_wrap.sh")
		script := fmt.Sprintf("#!/bin/sh\necho wrapped >> %q\nexec %q \"$@\"\n", markerFile, realCC)
		if err := os.WriteFile(wrap, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CC", wrap)
		wrapBin := filepath.Join(tmp, "prog_wrap")
		if err := buildNative(u.File, wrapBin, nil); err != nil {
			t.Fatalf("buildNative(wrapper CC): %v", err)
		}
		rawMark, err := os.ReadFile(markerFile)
		if err != nil || !strings.Contains(string(rawMark), "wrapped") {
			t.Fatalf("expected CC wrapper script to actually be invoked (not masked by prior cache), err=%v", err)
		}
		// Second build with same wrapper hits cache (marker count stays 1).
		wrapBin2 := filepath.Join(tmp, "prog_wrap2")
		if err := buildNative(u.File, wrapBin2, nil); err != nil {
			t.Fatalf("buildNative(wrapper CC cached): %v", err)
		}
		rawMark2, _ := os.ReadFile(markerFile)
		if strings.Count(string(rawMark2), "wrapped") != 1 {
			t.Fatalf("expected second identical wrapper build to hit cache, invocations=%d", strings.Count(string(rawMark2), "wrapped"))
		}
	}
}

func TestParallelRunTestsRaceFree(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AION_CACHE_DIR", filepath.Join(tmp, "cache"))
	for i := 0; i < 6; i++ {
		pdir := filepath.Join(tmp, fmt.Sprintf("pkg%d", i))
		if err := os.MkdirAll(pdir, 0o755); err != nil {
			t.Fatal(err)
		}
		src := fmt.Sprintf(`package pkg%d

func add_%d(a i64, b i64) i64
    requires a >= 0 && a <= 1000 && b >= 0 && b <= 1000
    ensures result == a + b
{
    return a + b
}
`, i, i)
		tsrc := fmt.Sprintf(`package pkg%d

func test_add_%d() {
    assert(add_%d(20, 22) == 42, "add")
}
`, i, i, i)
		_ = os.WriteFile(filepath.Join(pdir, "lib.ao"), []byte(src), 0o644)
		_ = os.WriteFile(filepath.Join(pdir, "lib_test.ao"), []byte(tsrc), 0o644)
	}
	trCfg := defaultTestRunConfig()
	trCfg.Jobs = 4
	rc := runTestsWithConfig([]string{filepath.Join(tmp, "...")}, nil, nil, false, false, nil, nil, trCfg)
	if rc != 0 {
		t.Fatalf("parallel runTests failed with exit code %d", rc)
	}
}
