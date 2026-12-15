package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitScaffoldFormatsProvesTestsAndRuns(t *testing.T) {
	projDir := filepath.Join(t.TempDir(), "my-vault")
	if rc := runInitCLI([]string{projDir, "--module", "example.com/my-vault"}); rc != 0 {
		t.Fatalf("runInitCLI failed with exit %d", rc)
	}
	// Refuses to overwrite existing project.
	if rc := runInitCLI([]string{projDir}); rc == 0 {
		t.Fatalf("expected second runInitCLI on same dir to fail")
	}

	// Build real aionc binary and verify every step a user will run on the scaffolded project.
	binPath := filepath.Join(t.TempDir(), "aionc")
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build aionc: %v\n%s", err, string(out))
	}

	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(binPath, args...)
		cmd.Dir = projDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("aionc %v failed: %v\n%s", args, err, string(out))
		}
		return string(out)
	}

	run("fmt", "--check", ".")
	rep := run("check", "--strict-caps", "--report", "./core")
	if !strings.Contains(rep, "status=proven") || !strings.Contains(rep, "unknown=0") {
		t.Fatalf("expected scaffolded core to be 100%% proven, got:\n%s", rep)
	}
	testOut := run("test", "--strict-caps", "./core")
	if !strings.Contains(testOut, "0 leaks") {
		t.Fatalf("expected 0 leaks in scaffolded tests, got:\n%s", testOut)
	}
	runOut := run("run", "--dev", "main.ao")
	if !strings.Contains(runOut, "moved=300 alice=700 bob=550") {
		t.Fatalf("unexpected run output:\n%s", runOut)
	}

	// Verify CI workflow file exists.
	if _, err := os.Stat(filepath.Join(projDir, ".github", "workflows", "aion-ci.yml")); err != nil {
		t.Fatalf("missing generated CI workflow: %v", err)
	}
}
