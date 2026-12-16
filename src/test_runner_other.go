//go:build !unix

package main

import (
	"os"
	"os/exec"
	"os/signal"
)

func ownProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

func notifyStop(c chan os.Signal) { signal.Notify(c, os.Interrupt) }
