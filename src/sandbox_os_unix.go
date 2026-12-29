//go:build unix

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func sbplQuote(s string) (string, error) {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == 0 || c == '\n' || c == '\r' {
			return "", fmt.Errorf("invalid control character in sandbox path %q", s)
		}
		if c == '\\' || c == '"' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	b.WriteByte('"')
	return b.String(), nil
}

func canonicalSandboxPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real, nil
	}
	return abs, nil
}

func appendAncestorLiterals(seen map[string]bool, out *[]string, p string) {
	cur := filepath.Clean(p)
	for {
		if !seen[cur] {
			seen[cur] = true
			*out = append(*out, cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
}

// buildMacOSSeatbeltProfile synthesizes a strict default-deny macOS Seatbelt (.sb)
// profile tailored to the exact SandboxPolicy and compiled binary path.
// It deliberately imports only Apple's minimal dyld-support.sb (never system.sb or
// bsd.sb, which grant ambient reads of /private/etc/passwd).
func buildMacOSSeatbeltProfile(policy *SandboxPolicy, binPath string) (string, error) {
	realBin, err := canonicalSandboxPath(binPath)
	if err != nil {
		return "", fmt.Errorf("canonicalize sandbox binary: %w", err)
	}
	qBin, err := sbplQuote(realBin)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(deny default)\n")
	b.WriteString("(import \"dyld-support.sb\")\n")
	b.WriteString("(allow signal (target self))\n")
	b.WriteString("(allow sysctl-read)\n")

	if policy.AllowExec {
		// Exec allow list: the program itself and the system tools in /bin and /usr/bin
		// (the same directories Landlock grants on Linux). Children inherit this profile.
		b.WriteString("(allow process-fork)\n")
		b.WriteString("(allow signal (target children))\n") // a time limit ends its child
		fmt.Fprintf(&b, "(allow process-exec (literal %s) (subpath \"/bin\") (subpath \"/usr/bin\"))\n", qBin)
	} else {
		fmt.Fprintf(&b, "(allow process-exec (literal %s))\n", qBin)
	}

	// Minimal ancestor metadata (stat-only, no directory listing or file reads)
	// so dyld and getcwd() can resolve the binary and working directory.
	seenAnc := map[string]bool{}
	var ancestors []string
	appendAncestorLiterals(seenAnc, &ancestors, realBin)
	var realDir string
	if policy.DirRoot != "" {
		realDir, err = canonicalSandboxPath(policy.DirRoot)
		if err != nil {
			return "", fmt.Errorf("canonicalize sandbox DirRoot: %w", err)
		}
		appendAncestorLiterals(seenAnc, &ancestors, realDir)
	}
	var sslCfg openSSLConfig
	var hasOpenSSL bool
	if policy.AllowNet {
		if c, serr := resolveOpenSSLConfig(); serr == nil {
			sslCfg = c
			hasOpenSSL = true
			for _, d := range sslCfg.LibDirs {
				appendAncestorLiterals(seenAnc, &ancestors, d)
			}
			for _, ca := range sslCfg.CAPaths {
				appendAncestorLiterals(seenAnc, &ancestors, ca)
			}
		}
	}
	b.WriteString("(allow file-read-metadata\n")
	for _, anc := range ancestors {
		q, qerr := sbplQuote(anc)
		if qerr != nil {
			return "", qerr
		}
		fmt.Fprintf(&b, "  (literal %s)\n", q)
	}
	b.WriteString(")\n")

	// Minimal read-only dynamic linker & standard C runtime libraries.
	b.WriteString("(allow file-read* file-map-executable\n")
	fmt.Fprintf(&b, "  (literal %s)\n", qBin)
	b.WriteString("  (subpath \"/usr/lib\")\n")
	b.WriteString("  (subpath \"/System/Library\")\n")
	b.WriteString("  (subpath \"/System/Cryptexes\")\n")
	b.WriteString("  (subpath \"/Library/Apple\")\n")
	if policy.AllowExec {
		b.WriteString("  (subpath \"/bin\")\n")
		b.WriteString("  (subpath \"/usr/bin\")\n")
	}
	b.WriteString("  (literal \"/dev/null\")\n")
	b.WriteString("  (literal \"/dev/zero\")\n")
	b.WriteString("  (literal \"/dev/urandom\")\n")
	b.WriteString("  (literal \"/dev/random\"))\n")

	// Policy-gated filesystem access: ONLY inside DirRoot.
	if realDir != "" && (policy.AllowDirRO || policy.AllowDirRW) {
		qDir, qerr := sbplQuote(realDir)
		if qerr != nil {
			return "", qerr
		}
		fmt.Fprintf(&b, "(allow file-read* (subpath %s))\n", qDir)
		if policy.AllowDirRW {
			fmt.Fprintf(&b, "(allow file-write* (subpath %s))\n", qDir)
		}
	}

	// Policy-gated networking: default-deny unless AllowNet + NetAllow / AllowNetListen.
	// SBPL can only say "localhost" or "*" for a remote host, so "*:port" also reaches loopback:
	// a later "localhost:port" deny is honoured only for some ports (macOS 26.6). Exact hosts
	// and the refusal of internal addresses are enforced by the runtime (AION_SANDBOX_NET_ALLOW).
	if policy.AllowNet {
		// Allow dyld to map OpenSSL shared libs (symlink + canonical Cellar lib dirs) and read
		// the platform CA bundle when networking is permitted.
		if hasOpenSSL {
			for _, d := range sslCfg.LibDirs {
				if qLib, qerr := sbplQuote(d); qerr == nil {
					fmt.Fprintf(&b, "(allow file-read* file-map-executable (subpath %s))\n", qLib)
				}
			}
			for _, ca := range sslCfg.CAPaths {
				if qCA, qerr := sbplQuote(ca); qerr == nil {
					fmt.Fprintf(&b, "(allow file-read* (literal %s))\n", qCA)
				}
			}
		}
		needDNS := false
		for _, entry := range policy.NetAllow {
			host, port, serr := net.SplitHostPort(strings.TrimSpace(entry))
			if serr != nil || port == "" {
				continue
			}
			// Ensure port is strictly numeric before interpolating into SBPL.
			validPort := true
			for i := 0; i < len(port); i++ {
				if port[i] < '0' || port[i] > '9' {
					validPort = false
					break
				}
			}
			if !validPort {
				continue
			}
			if host == "127.0.0.1" || host == "localhost" || host == "::1" {
				fmt.Fprintf(&b, "(allow network-outbound (remote ip \"localhost:%s\"))\n", port)
			} else {
				fmt.Fprintf(&b, "(allow network-outbound (remote ip \"*:%s\"))\n", port)
				if net.ParseIP(host) == nil {
					needDNS = true
				}
			}
		}
		if needDNS {
			// macOS resolves through mDNSResponder's socket (reached via the /var symlink);
			// no raw UDP 53, which would let the program talk to any host on that port.
			b.WriteString("(allow network-outbound (literal \"/private/var/run/mDNSResponder\"))\n")
			b.WriteString("(allow file-read-metadata (literal \"/var\"))\n")
			b.WriteString("(allow mach-lookup (global-name \"com.apple.dnssd.service\"))\n")
		}
		if policy.AllowNetListen {
			b.WriteString("(allow network-bind (local ip \"localhost:*\"))\n")
			b.WriteString("(allow network-inbound (local ip \"localhost:*\"))\n")
		}
	}

	if policy.AllowGPU {
		// Only the user clients a Metal compute program opens on Apple silicon; Accelerate needs none.
		b.WriteString("(allow iokit-open (iokit-user-client-class \"AGXDeviceUserClient\" \"IOSurfaceRootUserClient\"))\n")
		b.WriteString("(allow mach-lookup (global-name \"com.apple.MTLCompilerService\"))\n")
	}

	return b.String(), nil
}

const macOSSandboxExec = "/usr/bin/sandbox-exec"

func prepareSandboxExec(policy *SandboxPolicy, tmpDir, binPath string, runArgs []string) (*exec.Cmd, string, error) {
	return prepareSandboxExecWith(macOSSandboxExec, policy, tmpDir, binPath, runArgs)
}

// prepareSandboxExecWith takes the sandbox-exec path so tests can simulate its absence.
func prepareSandboxExecWith(sandboxExec string, policy *SandboxPolicy, tmpDir, binPath string, runArgs []string) (*exec.Cmd, string, error) {
	var cmd *exec.Cmd
	label := "posix-rlimit+pgid"

	if runtime.GOOS == "darwin" {
		// No Seatbelt means no OS confinement: refuse rather than run the program unconfined.
		if _, err := os.Stat(sandboxExec); err != nil {
			return nil, "", fmt.Errorf("macOS Seatbelt unavailable (%v); refusing to run the program unconfined", err)
		}
		profile, perr := buildMacOSSeatbeltProfile(policy, binPath)
		if perr != nil {
			return nil, "", perr
		}
		profilePath := filepath.Join(tmpDir, "sandbox.sb")
		if werr := os.WriteFile(profilePath, []byte(profile), 0o600); werr != nil {
			return nil, "", werr
		}
		sbArgs := append([]string{"-f", profilePath, binPath}, runArgs...)
		cmd = exec.Command(sandboxExec, sbArgs...)
		label = "macos-seatbelt+rlimit+pgid"
	} else if runtime.GOOS == "linux" {
		label = "linux-seccomp-landlock+rlimit+pgid"
	}

	if cmd == nil {
		cmd = exec.Command(binPath, runArgs...)
	}
	// Isolate child in its own process group so timeout and post-exit cleanup
	// deterministically SIGKILL the entire process tree. WaitDelay ensures a
	// detached descendant holding stdout/stderr open cannot hang cmd.Wait().
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 500 * time.Millisecond
	return cmd, label, nil
}

func runSandboxCmd(ctx context.Context, cmd *exec.Cmd) (bool, error) {
	if err := cmd.Start(); err != nil {
		return false, err
	}
	pid := cmd.Process.Pid
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		// Sweep the entire process group in case an allowed child left detached descendants.
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		return false, err
	case <-ctx.Done():
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-done
		return true, ctx.Err()
	}
}
