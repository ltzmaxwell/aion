//go:build !unix

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
)

func buildViperSolverSeatbeltProfile(javaBin, jarPath, z3Bin, scratchDir string, allowLoopbackPort int) (string, error) {
	return "", nil
}

func buildViperSolverSeatbeltProfileWithBoogie(javaBin, jarPath, z3Bin, boogieBin, scratchDir string, allowLoopbackPort int) (string, error) {
	return "", nil
}

func viperOSSandboxAvailable() (name string, ok bool) {
	return "host-process", false
}

func newConfinedViperCmd(ctx context.Context, javaBin string, javaArgs []string, jarPath, z3Bin, scratchDir string, allowLoopbackPort int, disableSandbox bool) (*exec.Cmd, string, func(), error) {
	return newConfinedViperCmdWithBoogie(ctx, javaBin, javaArgs, jarPath, z3Bin, "", scratchDir, allowLoopbackPort, disableSandbox)
}

func newConfinedViperCmdWithBoogie(ctx context.Context, javaBin string, javaArgs []string, jarPath, z3Bin, boogieBin, scratchDir string, allowLoopbackPort int, disableSandbox bool) (*exec.Cmd, string, func(), error) {
	cmd := exec.CommandContext(ctx, javaBin, javaArgs...)
	env := append(os.Environ(), "TMPDIR="+scratchDir)
	if z3Bin != "" {
		env = append(env, "Z3_EXE="+z3Bin)
	}
	if boogieBin != "" {
		dotnetDir := filepath.Join(scratchDir, "dotnet-bundle")
		_ = os.MkdirAll(dotnetDir, 0o700)
		env = append(env,
			"BOOGIE_EXE="+boogieBin,
			"DOTNET_BUNDLE_EXTRACT_BASE_DIR="+dotnetDir,
			"DOTNET_EnableWriteXorExecute=0",
			"DOTNET_EnableDiagnostics=0",
			"COMPlus_EnableDiagnostics=0",
			"DOTNET_CLI_TELEMETRY_OPTOUT=1",
			"DOTNET_NOLOGO=1",
		)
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

func tryLockFile(f *os.File) (bool, error) { return true, nil }
