package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestWrittenProgramRunsAtOnce: Linux says "text file busy" while any process holds the file open for writing.
func TestWrittenProgramRunsAtOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/true")
	}
	path, err := exec.LookPath("true")
	if err != nil {
		t.Skip(err)
	}
	prog, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sideBySide(400, func(i int) {
		bin := filepath.Join(dir, fmt.Sprint("p", i))
		if err := writeFileAtomic(bin, prog, 0o755); err != nil {
			t.Error(err)
			return
		}
		if err := exec.Command(bin).Run(); err != nil {
			t.Error(err)
		}
	})
}
