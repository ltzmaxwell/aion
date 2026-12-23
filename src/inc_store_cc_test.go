package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The saved runtime header belongs to one compiler version, also when the program at the path stays the same.
func TestSavedHeaderFollowsCompilerVersion(t *testing.T) {
	real, err := exec.LookPath("clang")
	if err != nil {
		t.Skip("needs clang")
	}
	dir := t.TempDir()
	cc, version := filepath.Join(dir, "clang"), filepath.Join(dir, "version")
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then cat '" + version + "'; else exec '" + real + "' \"$@\"; fi\n"
	if err := os.WriteFile(cc, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	header := func(v string) string {
		if err := os.WriteFile(version, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
		ccVersions.Delete(cc)
		p, err := ensureRuntimePCH(context.Background(), cc, nil, "typedef int aion_x;\n", filepath.Join(dir, "cache"))
		if err != nil || p == "" {
			t.Fatalf("no header: %q %v", p, err)
		}
		return p
	}
	old := header("17.0")
	if header("18.0") == old {
		t.Error("a header of the old compiler is used after an update")
	}
	if header("17.0") != old {
		t.Error("the header is not reused")
	}
}
