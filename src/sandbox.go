package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"aionc/internal/sandbox"
)

type SandboxPolicy = sandbox.Policy
type limitedBuffer = sandbox.LimitedBuffer

func defaultSandboxPolicy() *SandboxPolicy         { return sandbox.DefaultPolicy() }
func canonicalDirRoot(dir string) (string, error)  { return sandbox.CanonicalDirRoot(dir) }
func canonicalNetAllow(e string) (string, error)   { return sandbox.CanonicalNetAllow(e) }
func cEscapeString(s string) string                { return sandbox.CEscapeString(s) }
func prepareSandboxExec(policy *SandboxPolicy, tmpDir, binPath string, runArgs []string) (*exec.Cmd, string, error) {
	return sandbox.PrepareExec(policy, tmpDir, binPath, runArgs)
}
func runSandboxCmd(ctx context.Context, cmd *exec.Cmd) (bool, error) {
	return sandbox.RunCmd(ctx, cmd)
}

type SandboxResult struct {
	OK            bool               `json:"ok"`
	Stage         string             `json:"stage"`
	ExitCode      int                `json:"exit_code"`
	TimedOut      bool               `json:"timed_out,omitempty"`
	OSConfinement string             `json:"os_confinement,omitempty"`
	Stdout        string             `json:"stdout"`
	Stderr        string             `json:"stderr"`
	Leaks         int                `json:"leaks"`
	DurationMs    int64              `json:"duration_ms"`
	ElidedChecks  *ProofElisionStats `json:"elided_checks,omitempty"`
	Diagnostic    *Diagnostic        `json:"diagnostic,omitempty"`
	Error         string             `json:"error,omitempty"`
}


// sandboxBuildFloor is the least time a sandboxed build gets; a variable so tests can shrink it.
var sandboxBuildFloor = 60 * time.Second

// sandboxBuildTimeout bounds the whole build: load, check, prove (every z3 query), C and cc.
func sandboxBuildTimeout(policy *SandboxPolicy) time.Duration {
	if policy == nil {
		return sandboxBuildFloor
	}
	const maxMs = int64(24 * time.Hour / time.Millisecond)
	ms := min(policy.TimeoutMs, maxMs/6) * 6
	return max(time.Duration(ms)*time.Millisecond, sandboxBuildFloor)
}

func executeSandboxed(aoPath string, policy *SandboxPolicy, runArgs []string, depCerts []string) SandboxResult {
	t0 := time.Now()
	res := SandboxResult{Stage: "load"}

	// Every caller's policy is checked here, not only the CLI's.
	if err := policy.Validate(); err != nil {
		res.Error = err.Error()
		res.ExitCode = 2
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	if policy.DirRoot != "" {
		real, err := canonicalDirRoot(policy.DirRoot)
		if err != nil {
			res.Error = err.Error()
			res.ExitCode = 2
			res.DurationMs = time.Since(t0).Milliseconds()
			return res
		}
		policy.DirRoot = real
	}

	compileTimeout := sandboxBuildTimeout(policy)
	buildCtx, buildCancel := context.WithTimeout(context.Background(), compileTimeout)
	defer buildCancel()
	buildTimedOut := func() bool {
		if buildCtx.Err() == nil {
			return false
		}
		res.TimedOut = true
		res.ExitCode = 124
		res.Diagnostic = nil
		res.Error = fmt.Sprintf("sandbox build timeout exceeded (%v)", compileTimeout)
		res.DurationMs = time.Since(t0).Milliseconds()
		return true
	}

	// Auto-prove imported dependencies under the sandbox policy (never trust
	// caller-supplied --dep-cert to bypass sandbox policy or contract verification).
	// The policy is passed down, never set globally: MCP calls may overlap.
	autoCerts, cleanDeps, d, err := autoProveDepsSandbox(buildCtx, aoPath, policy)
	defer cleanDeps()
	if buildTimedOut() {
		return res
	}
	if err != nil {
		res.Error = err.Error()
		res.ExitCode = 2
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	if d != nil {
		res.Stage = "check"
		res.Diagnostic = d
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	// If the caller explicitly passed --dep-cert files, ensure none are stale/forged compared
	// against the freshly checked & proven dependency certificates.
	if len(depCerts) > 0 {
		supplied, serr := loadCerts(depCerts)
		if serr != nil {
			res.Error = serr.Error()
			res.ExitCode = 1
			res.DurationMs = time.Since(t0).Milliseconds()
			return res
		}
		proven, _ := loadCerts(autoCerts)
		for pkg, sc := range supplied {
			if pc, ok := proven[pkg]; ok {
				if sc.FileHash != pc.FileHash || sc.CertHash != pc.CertHash || sc.Status != "proven" {
					res.Stage = "check"
					res.Diagnostic = &Diagnostic{
						ErrorCode: "E304_CERT_INVALID",
						File:      aoPath,
						Message:   fmt.Sprintf("sandbox rejected --dep-cert for %q: does not match freshly verified certificate", pkg),
					}
					res.ExitCode = 1
					res.DurationMs = time.Since(t0).Milliseconds()
					return res
				}
			}
		}
	}

	u, diag, err := loadUnitIn(aoPath, autoCerts, policy)
	if buildTimedOut() {
		return res
	}
	if err != nil {
		res.Error = err.Error()
		res.ExitCode = 2
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	if diag != nil {
		res.Diagnostic = diag
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}

	res.Stage = "check"
	diag = checkAndLower(u.File)
	if buildTimedOut() {
		return res
	}
	if diag != nil {
		res.Diagnostic = diag
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}

	res.Stage = "prove"
	obs, diag := proveFileCtx(buildCtx, u.File)
	if buildTimedOut() {
		return res
	}
	if diag == nil {
		diag = refuseNopanic(u.File)
	}
	if diag != nil {
		res.Diagnostic = diag
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	if policy.RequireProven {
		for _, o := range obs {
			if o.Status != "proven" {
				res.Diagnostic = &Diagnostic{
					ErrorCode: "E305_CERT_UNPROVEN",
					File:      aoPath,
					Span:      Span{Line: o.Line, Col: o.Col},
					Message:   fmt.Sprintf("sandbox --require-proven: obligation in %q (%s) has status %q", o.Fn, o.Formula, o.Status),
				}
				res.ExitCode = 1
				res.DurationMs = time.Since(t0).Milliseconds()
				return res
			}
		}
	}

	res.Stage = "build"
	tmpDir, err := os.MkdirTemp("", "aion_sandbox_*")
	if err != nil {
		res.Error = err.Error()
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	defer os.RemoveAll(tmpDir)
	if realTmp, rerr := filepath.EvalSymlinks(tmpDir); rerr == nil {
		tmpDir = realTmp
	}
	binPath := filepath.Join(tmpDir, "sandbox_prog")
	if err := buildNativeCtx(buildCtx, u.File, binPath, nil); err != nil {
		if !buildTimedOut() {
			res.Error = err.Error()
			res.ExitCode = 1
			res.DurationMs = time.Since(t0).Milliseconds()
		}
		return res
	}
	if u.File.Elisions != nil {
		st := u.File.Elisions.Stats
		res.ElidedChecks = &st
	}

	res.Stage = "run"
	timeout := time.Duration(policy.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd, confLabel, perr := prepareSandboxExec(policy, tmpDir, binPath, runArgs)
	if perr != nil {
		res.Error = fmt.Sprintf("sandbox OS confinement setup failed: %v", perr)
		res.ExitCode = 1
		res.DurationMs = time.Since(t0).Milliseconds()
		return res
	}
	res.OSConfinement = confLabel
	if policy.DirRoot != "" {
		cmd.Dir = policy.DirRoot
	} else {
		cmd.Dir = tmpDir
	}
	// Strip host environment variables in sandboxed child unless explicitly allowed.
	if !policy.AllowEnv {
		cmd.Env = []string{}
	}
	stdoutBuf := &limitedBuffer{Limit: policy.MaxOutputBytes}
	stderrBuf := &limitedBuffer{Limit: policy.MaxOutputBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	timedOut, runErr := runSandboxCmd(ctx, cmd)
	res.Stdout = stdoutBuf.Buf.String()
	res.Stderr = stderrBuf.Buf.String()
	if stdoutBuf.Truncated {
		res.Stdout += "\n[stdout truncated at sandbox limit]"
	}
	if stderrBuf.Truncated {
		res.Stderr += "\n[stderr truncated at sandbox limit]"
	}
	res.DurationMs = time.Since(t0).Milliseconds()

	if timedOut || ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = 124
		res.Error = fmt.Sprintf("sandbox timeout exceeded (%d ms)", policy.TimeoutMs)
		return res
	}
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
			if res.ExitCode == 99 && strings.Contains(res.Stderr, "aion leak detected") {
				res.Leaks = 1
			}
		} else {
			res.ExitCode = 1
			res.Error = runErr.Error()
		}
		return res
	}
	res.OK = true
	res.ExitCode = 0
	return res
}


// readSandboxStdin reads `aionc sandbox -` input, capped like MCP source code.
func readSandboxStdin(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxMCPSourceBytes+1))
	if err == nil && len(data) > maxMCPSourceBytes {
		err = fmt.Errorf("sandbox source on stdin exceeds max size (%d bytes)", maxMCPSourceBytes)
	}
	return data, err
}

func runSandboxCLI(args []string) int {
	policy := defaultSandboxPolicy()
	asJSON := false
	var depCerts []string
	var runArgs []string
	var pos []string

	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			runArgs = append(runArgs, args[i+1:]...)
			break
		}
		if args[i] == "--json" {
			asJSON = true
			continue
		}
		if args[i] == "--dep-cert" {
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing value for --dep-cert")
				return 2
			}
			i++
			depCerts = append(depCerts, args[i])
			continue
		}
		if strings.HasPrefix(args[i], "--dep-cert=") {
			depCerts = append(depCerts, strings.TrimPrefix(args[i], "--dep-cert="))
			continue
		}
		extra, handled, err := policy.ParsePolicyFlag(args, i)
		if handled {
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			i += extra
			continue
		}
		if strings.HasPrefix(args[i], "--") {
			fmt.Fprintf(os.Stderr, "unknown sandbox flag %q\n", args[i])
			return 2
		}
		pos = append(pos, args[i])
	}

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage: aionc sandbox [--allow-caps io,dir-ro] [--dir <path>] [--allow-net host:port] [--max-mem-mb 64] [--timeout-ms 5000] [--require-proven] [--json] <file.ao | -> [-- args...]")
		return 2
	}
	if err := policy.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	target := pos[0]
	var cleanupTmp func()
	if target == "-" {
		data, err := readSandboxStdin(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		td, err := os.MkdirTemp("", "aion_stdin_*")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		cleanupTmp = func() { _ = os.RemoveAll(td) }
		target = filepath.Join(td, "stdin.ao")
		if err := os.WriteFile(target, data, 0o644); err != nil {
			cleanupTmp()
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	if cleanupTmp != nil {
		defer cleanupTmp()
	}

	res := executeSandboxed(target, policy, runArgs, depCerts)
	if asJSON {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	} else {
		if res.Stdout != "" {
			fmt.Print(res.Stdout)
		}
		if res.Stderr != "" {
			fmt.Fprint(os.Stderr, res.Stderr)
		}
		if res.Diagnostic != nil {
			printDiagnostic(*res.Diagnostic, false)
		}
		if res.Error != "" {
			fmt.Fprintln(os.Stderr, res.Error)
		}
	}
	if res.OK {
		return 0
	}
	if res.ExitCode != 0 {
		return res.ExitCode
	}
	return 1
}
