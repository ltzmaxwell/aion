package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

// evalFile builds f like `aionc build`, runs it with this process's streams and returns its
// exit code, so a program behaves the same on every route.
func evalFile(f *File) (int64, error) {
	dir, err := os.MkdirTemp("", "aion_run_*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	bin := filepath.Join(dir, "prog")
	if err := buildNative(f, bin, nil); err != nil {
		return 0, err
	}
	cmd := exec.Command(bin)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return int64(ee.ExitCode()), nil
	}
	return 0, err
}
