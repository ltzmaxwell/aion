//go:build unix

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Without /usr/bin/sandbox-exec a macOS run must be refused, never started unconfined.
func TestSandboxMacOSMissingSeatbeltFailsClosed(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt is macOS-only")
	}
	td := t.TempDir()
	bin := filepath.Join(td, "prog")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd, label, err := prepareSandboxExecWith(filepath.Join(td, "no-sandbox-exec"), defaultSandboxPolicy(), td, bin, nil)
	if err == nil {
		t.Fatalf("missing sandbox-exec must fail closed, got cmd=%v label=%q", cmd, label)
	}
	if !strings.Contains(err.Error(), "refusing to run the program unconfined") {
		t.Fatalf("unexpected error: %v", err)
	}
}
