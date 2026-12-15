//go:build !unix

package main

import (
	"context"
	"os"
	"os/exec"
)

func buildViperSolverSeatbeltProfile(javaBin, jarPath, z3Bin, scratchDir string, allowLoopbackPort int) (string, error) {
	return "", nil
}

func viperOSSandboxAvailable() (name string, ok bool) {
	return "host-process", false
}

func newConfinedViperCmd(ctx context.Context, javaBin string, javaArgs []string, jarPath, z3Bin, scratchDir string, allowLoopbackPort int, disableSandbox bool) (*exec.Cmd, string, func(), error) {
	cmd := exec.CommandContext(ctx, javaBin, javaArgs...)
	env := append(os.Environ(), "TMPDIR="+scratchDir)
	if z3Bin != "" {
		env = append(env, "Z3_EXE="+z3Bin)
	}
	cmd.Dir = scratchDir
	cmd.Env = env
	return cmd, "host-process", func() {}, nil
}

func killViperProcessGroup(pid int) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

func viperProcessAlive(pid int) bool {
	return false
}
