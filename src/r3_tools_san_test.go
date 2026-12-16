//go:build linux || darwin

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// The runner counts threads itself; a sanitizer must still know about every one of them.
func TestRunnerThreadsUnderSanitizer(t *testing.T) {
	wrapper, err := filepath.Abs("../scripts/cc_san.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := writeTree(t, map[string]string{"p/p_test.ao": "package p\nfunc test_join() {\n    h := thread_spawn(func() i64 { return 7 })\n    assert(thread_join(h) == 7)\n}\n"})
	toolsAionc(t) // build the compiler itself without the sanitizer
	t.Setenv("CC", wrapper)
	t.Setenv("ASAN_OPTIONS", "detect_leaks=0")
	_, errOut, code := runAionc(t, dir, "test", "p")
	if code != 0 || strings.Contains(errOut, "Sanitizer") {
		t.Fatalf("rc=%d\n%s", code, errOut)
	}
}
