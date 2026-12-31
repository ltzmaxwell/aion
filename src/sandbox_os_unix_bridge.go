//go:build unix

package main

import (
	"os/exec"

	"aionc/internal/sandbox"
)

const macOSSandboxExec = sandbox.MacOSSandboxExec

func sbplQuote(s string) (string, error)            { return sandbox.SBPLQuote(s) }
func canonicalSandboxPath(p string) (string, error) { return sandbox.CanonicalPath(p) }
func appendAncestorLiterals(seen map[string]bool, out *[]string, p string) {
	sandbox.AppendAncestorLiterals(seen, out, p)
}
func buildMacOSSeatbeltProfile(policy *SandboxPolicy, binPath string) (string, error) {
	return sandbox.BuildMacOSSeatbeltProfile(policy, binPath)
}
func prepareSandboxExecWith(sandboxExec string, policy *SandboxPolicy, tmpDir, binPath string, runArgs []string) (*exec.Cmd, string, error) {
	return sandbox.PrepareExecWith(sandboxExec, policy, tmpDir, binPath, runArgs)
}
