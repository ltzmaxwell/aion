package cgen

import (
	"strings"
	"testing"

	"aionc/internal/checker"
	"aionc/internal/ir"
	"aionc/internal/prover"
	"aionc/internal/syntax"
)

func parseCheckProveForCgenTest(t *testing.T, src string) *ir.File {
	t.Helper()
	af, d := syntax.ParseFile("cgen_test.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %+v", d)
	}
	f := &ir.File{File: *af}
	if d := checker.LowerUnit(f); d != nil {
		t.Fatalf("LowerUnit failed: %+v", d)
	}
	if d := checker.CheckAndLower(f); d != nil {
		t.Fatalf("CheckAndLower failed: %+v", d)
	}
	if _, d := prover.ProveFile(f); d != nil {
		t.Fatalf("ProveFile failed: %+v", d)
	}
	return f
}

func TestGenCAndFreestandingFailClosedWithoutHost(t *testing.T) {
	f := parseCheckProveForCgenTest(t, `package main

func add(a i64, b i64) i64
	requires a >= 0 && b >= 0 && a <= 1000 && b <= 1000
	ensures result == a + b
{
	return a + b
}

func main() i64 {
	return add(20, 22)
}
`)
	code, err := GenC(f)
	if err != nil {
		t.Fatalf("GenC failed: %v", err)
	}
	if !strings.Contains(code, "aion_fn_add") || !strings.Contains(code, "int main(") {
		t.Fatalf("unexpected C output")
	}

	// Freestanding emission must fail closed when CheckFreestandingCaps host is unset.
	SetHost(Host{})
	defer SetHost(Host{})
	if _, err := GenCFreestanding(f, true); err == nil {
		t.Fatalf("expected GenCFreestanding to fail closed when Host is unset")
	}

	// With a clean zero-capability host registered, freestanding C11 succeeds.
	SetHost(Host{
		CheckFreestandingCaps: func(*File) ([]string, []string, []string) { return nil, nil, nil },
	})
	fsCode, err := GenCFreestanding(f, true)
	if err != nil {
		t.Fatalf("GenCFreestanding with clean host failed: %v", err)
	}
	if !strings.Contains(fsCode, "aion_fn_add") || strings.Contains(fsCode, "int main(") {
		t.Fatalf("unexpected freestanding C output")
	}
}

func TestResolveCacheRootFailsClosedWithoutHost(t *testing.T) {
	SetHost(Host{})
	defer SetHost(Host{})
	cacheDir := t.TempDir()
	t.Setenv("AION_CACHE_DIR", cacheDir)
	if got := resolveCacheRoot("/some/project/main.ao"); got != "" {
		t.Fatalf("expected empty cache root when FindModInfo host is unset (fail-closed), got %q", got)
	}
	SetHost(Host{
		FindModInfo: func(string) (string, string, bool) { return "/some/project", "demo", true },
	})
	if got := resolveCacheRoot("/some/project/main.ao"); got != cacheDir {
		t.Fatalf("expected cacheDir %q when FindModInfo reports outside project, got %q", cacheDir, got)
	}
}
