//go:build !unix

package sandbox

import (
	"context"
	"os/exec"
)

func PrepareExec(policy *Policy, tmpDir, binPath string, runArgs []string) (*exec.Cmd, string, error) {
	return exec.Command(binPath, runArgs...), "none", nil
}

func RunCmd(ctx context.Context, cmd *exec.Cmd) (bool, error) {
	if err := cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		return false, err
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return true, ctx.Err()
	}
}
