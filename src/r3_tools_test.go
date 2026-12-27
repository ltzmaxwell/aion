package main

import (
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// sharedFolder holds files that the whole run uses; TestMain removes it.
var sharedFolder struct {
	sync.Once
	path string
	err  error
}

func sharedFile(t *testing.T, name string) string {
	t.Helper()
	sharedFolder.Do(func() { sharedFolder.path, sharedFolder.err = os.MkdirTemp("", "aion_tests_*") })
	if sharedFolder.err != nil {
		t.Fatal(sharedFolder.err)
	}
	return filepath.Join(sharedFolder.path, name)
}

var toolsBin struct {
	sync.Once
	path string
	err  error
}

// toolsAionc builds the compiler once for the whole run. No cgo, as in a release build, so a
// test that changes CC cannot change the compiler.
func toolsAionc(t *testing.T) string {
	t.Helper()
	path := sharedFile(t, "aionc")
	toolsBin.Do(func() {
		toolsBin.path = path
		if runtime.GOOS == "windows" {
			toolsBin.path += ".exe"
		}
		cmd := exec.Command("go", "build", "-o", toolsBin.path, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			toolsBin.err = err
			t.Logf("%s", out)
		}
	})
	if toolsBin.err != nil {
		t.Fatal(toolsBin.err)
	}
	return toolsBin.path
}

// testWorkers leaves half of the processors to the rest of the machine.
func testWorkers() int { return min(4, max(1, runtime.NumCPU()/2)) }

// sideBySide calls f(0) to f(n-1), a few at a time, and waits. f must not write shared settings.
// Each call has its own goroutine, so a t.Fatal in one ends only that one.
func sideBySide(n int, f func(int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, testWorkers())
	for i := 0; i < n; i++ {
		i := i
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			f(i)
		}()
	}
	wg.Wait()
}

// TestMain caps tests that run side by side, unless -parallel is given, and removes the shared files.
func TestMain(m *testing.M) {
	flag.Parse()
	// The test binary is not next to the stdlib; sandbox builds take it from the source tree.
	if root, err := filepath.Abs("stdlib"); err == nil {
		sandboxStdlibRootForTests = root
	}
	given := false
	flag.Visit(func(f *flag.Flag) { given = given || f.Name == "test.parallel" })
	if !given {
		_ = flag.Set("test.parallel", strconv.Itoa(testWorkers()))
	}
	code := m.Run()
	if sharedFolder.path != "" {
		_ = os.RemoveAll(sharedFolder.path)
	}
	os.Exit(code)
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runAionc(t *testing.T, dir string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(toolsAionc(t), args...)
	cmd.Dir = dir
	lib, _ := filepath.Abs("stdlib")
	cmd.Env = append(os.Environ(), "AION_STDLIB="+lib)
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	_ = cmd.Run()
	return o.String(), e.String(), cmd.ProcessState.ExitCode()
}

func TestRunnerCountsOnlyFinishedTests(t *testing.T) {
	const c = `#include <stdlib.h>
#include <stdint.h>
#include <signal.h>
#include <unistd.h>
int64_t quit_now(void) { exit(0); }
int64_t quit_hard(void) { _exit(0); }
int64_t kill_self(void) { raise(SIGKILL); return 0; }
`
	const quit = "extern \"C\" func quit_now() i64\nextern \"C\" func quit_hard() i64\nextern \"C\" func kill_self() i64\n"
	const ctx = "import \"std/testing\"\n"
	cases := []struct {
		name, src string
		want      []string // empty means the suite passes
	}{
		{"exit0", quit + "func test_a() { _ = quit_now() }\nfunc test_b() { assert(false) }\n", []string{"test_a", "not run: test_b"}},
		{"exit0 in the last test", quit + "func test_a() { }\nfunc test_b() { _ = quit_hard() }\n", []string{"test_b: the program ended"}},
		{"killed", quit + "func test_a() { _ = kill_self() }\n", []string{"test_a", "killed"}},
		{"exit0 in a thread", quit + "func test_a() {\n    h := thread_spawn(func() i64 { return quit_now() })\n    _ = thread_join(h)\n}\n", []string{"test_a"}},
		{"returns bool", "func test_a() bool { return false }\n", []string{"must not return a value"}},
		{"returns error pair", "func test_a() (i64, bool) { return 1, false }\n", []string{"must not return a value"}},
		{"parameter", "func test_ok() { }\nfunc TestX(x i64) { assert(x == 2) }\n", []string{"TestX", "must not have parameters"}},
		{"type parameter", "func test_a[T any]() { assert(false) }\n", []string{"type parameters"}},
		{"context", ctx + "func test_a() {\n    var t testing.TestCtx = testing.NewCtx(\"sum\")\n    t.CheckEqI64(1 + 1, 3, \"adds\")\n}\n", []string{"failed check sum: adds (got 2, want 3)"}},
		{"context in a subtest", ctx + "func test_a() {\n    var t testing.TestCtx = testing.NewCtx(\"s\")\n    t.Subtest(\"in\", func(u0 testing.TestCtx) testing.TestCtx {\n        var u testing.TestCtx = u0\n        u.CheckTrue(false, \"no\")\n        return u\n    })\n    t.CheckTrue(true, \"yes\")\n}\n", []string{"s/in: no"}},
		{"context in a helper", ctx + "func helper(mut c testing.TestCtx) { c.CheckEqStr(\"a\", \"b\", \"text\") }\nfunc test_a() {\n    var t testing.TestCtx = testing.NewCtx(\"h\")\n    helper(mut t)\n}\n", []string{"h: text"}},
		{"expected context failure", ctx + "func test_a() {\n    var t testing.TestCtx = testing.NewCtx(\"neg\")\n    t.CheckTrue(false, \"no\")\n    assert(t.Failed())\n    t.CheckTrue(true, \"yes\")\n}\n", nil},
		{"failure after the question", ctx + "func test_a() {\n    var t testing.TestCtx = testing.NewCtx(\"neg\")\n    assert(!t.Failed())\n    t.CheckTrue(false, \"late\")\n}\n", []string{"neg: late"}},
		{"thread not joined", "func test_a() {\n    h := thread_spawn(func() i64 {\n        _ = sleep_ms(50)\n        assert(false, \"in thread\")\n        return 0\n    })\n    _ = h\n}\n", []string{"in thread", "test_a"}},
		{"all good", ctx + quit + "func test_a() { }\nfunc TestB() { assert(true) }\n", nil},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"q.c": c, "p/p_test.ao": "package p\n" + tc.src})
			out, errOut, code := runAionc(t, dir, "test", "--c-src", filepath.Join(dir, "q.c"), "p")
			if len(tc.want) == 0 {
				if code != 0 || !strings.Contains(out, "ok  \t") {
					t.Fatalf("want a pass, got rc=%d\n%s%s", code, out, errOut)
				}
				return
			}
			if code != 1 || strings.Contains(out, "ok  \t") {
				t.Fatalf("want a failure, got rc=%d\n%s%s", code, out, errOut)
			}
			for _, w := range tc.want {
				if !strings.Contains(errOut, w) {
					t.Errorf("missing %q in:\n%s", w, errOut)
				}
			}
			out, _, code = runAionc(t, dir, "test", "--json", "--c-src", filepath.Join(dir, "q.c"), "p")
			for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
				var d Diagnostic
				if err := json.Unmarshal([]byte(line), &d); err != nil || d.ErrorCode == "" || d.File == "" || code != 1 {
					t.Errorf("--json line is not a diagnostic (rc=%d, %v): %s", code, err, line)
				}
			}
		})
	}
}

func TestRunnerWorksUnderStrictCapsAndOwnMain(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"p/p.ao":      "package p\n\nfunc main() i64 {\n    return 3\n}\n",
		"p/p_test.ao": "package p\n\nfunc test_a() {\n    assert(1 + 1 == 2)\n}\n",
	})
	if out, errOut, code := runAionc(t, dir, "test", "-v", "--strict-caps", "p"); code != 0 || !strings.Contains(out, "--- PASS: test_a") {
		t.Fatalf("rc=%d\n%s%s", code, out, errOut)
	}
}

// A package may have its own main next to the tests, and a test may call it.
func TestRunnerKeepsOwnMain(t *testing.T) {
	t.Parallel()
	const prog = "package p\n\nfunc twice(n i64) i64 { return n * 2 }\n\nfunc main() i64 {\n    return twice(2)\n}\n"
	cases := []struct{ name, src, test, want string }{
		{"called by a test", prog, "func test_a() { assert(main() == 4) }\n", ""},
		{"used as a value", prog, "func test_a() {\n    f := main\n    assert(f() == 4)\n}\n", ""},
		{"a local hides it", prog, "func test_a() {\n    main := func() i64 { return 7 }\n    assert(main() == 7)\n}\n", ""},
		{"called by package code", "package p\n\nfunc run(n i64) i64 {\n    if n > 0 { return main() }\n    return 1\n}\n\nfunc main() i64 { return run(0) }\n",
			"func test_a() { assert(run(1) == 1) }\n", ""},
		{"wrong result", prog, "func test_a() { assert(main() == 5) }\n", "test_a"},
		{"error inside main", strings.Replace(prog, "twice(2)", "twice(\"x\")", 1), "func test_a() { }\n", ":6:18"},
		{"called with the wrong arguments", prog, "func test_a() { assert(main(1) == 4) }\n", "argument"},
		{"needs a ticket", "package p\n\nfunc main(os OS) i64 { return 0 }\n", "func test_a() { assert(1 == 1) }\n", ""},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"p/p.ao": tc.src, "p/p_test.ao": "package p\n\n" + tc.test})
			out, errOut, code := runAionc(t, dir, "test", "p")
			all := out + errOut
			if strings.Contains(all, "main__prog") || strings.Contains(all, "aion_test_main") {
				t.Errorf("internal name shown:\n%s", all)
			}
			if tc.want == "" && code != 0 {
				t.Errorf("rc=%d\n%s", code, all)
			}
			if tc.want != "" && (code == 0 || !strings.Contains(all, tc.want)) {
				t.Errorf("rc=%d, want %q in\n%s", code, tc.want, all)
			}
		})
	}
}
