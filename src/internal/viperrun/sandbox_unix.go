//go:build unix

package viperrun

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// buildViperSolverSeatbeltProfile builds a strict default-deny macOS Seatbelt (.sb) profile
// that confines host JVM (Silicon / ViperServer) + Z3 solver subprocesses:
//   - DENIES all external network access (only optional localhost:<port> for ViperServer daemon)
//   - DENIES writing anywhere outside the solver's dedicated scratch/tmp directory
//   - DENIES reading user secrets (~/.ssh, workspace source trees outside the single .vpr tmp dir)
//   - ALLOWS read-only execution of the JRE, Viper JAR, Z3 binary, and macOS system libs.
func buildViperSolverSeatbeltProfile(javaBin, jarPath, z3Bin, scratchDir string, allowLoopbackPort int) (string, error) {
	return buildViperSolverSeatbeltProfileWithBoogie(javaBin, jarPath, z3Bin, "", scratchDir, allowLoopbackPort)
}

func buildViperSolverSeatbeltProfileWithBoogie(javaBin, jarPath, z3Bin, boogieBin, scratchDir string, allowLoopbackPort int) (string, error) {
	realJava, err := canonicalSandboxPath(javaBin)
	if err != nil {
		return "", fmt.Errorf("canonicalize java: %w", err)
	}
	// JRE root is 2 levels up from .../bin/java
	jreRoot := filepath.Dir(filepath.Dir(realJava))
	if realRoot, err := canonicalSandboxPath(jreRoot); err == nil {
		jreRoot = realRoot
	}
	realJar, err := canonicalSandboxPath(jarPath)
	if err != nil {
		return "", fmt.Errorf("canonicalize jar: %w", err)
	}
	realScratch, err := canonicalSandboxPath(scratchDir)
	if err != nil {
		return "", fmt.Errorf("canonicalize scratchDir: %w", err)
	}

	var realZ3 string
	if z3Bin != "" {
		if rz, err := canonicalSandboxPath(z3Bin); err == nil {
			realZ3 = rz
		}
	}
	var realBoogie string
	if boogieBin != "" {
		if rb, err := canonicalSandboxPath(boogieBin); err == nil {
			realBoogie = rb
		}
	}
	var qerr error
	q := func(p string) string {
		s, err := sbplQuote(p)
		if err != nil && qerr == nil {
			qerr = err
		}
		return s
	}

	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(deny default)\n")
	b.WriteString("(import \"dyld-support.sb\")\n")
	b.WriteString("(allow process-fork)\n")
	b.WriteString("(allow process-exec)\n")
	b.WriteString("(allow signal (target self))\n")
	b.WriteString("(allow signal (target children))\n")
	b.WriteString("(allow sysctl-read)\n")
	// Only the system services a headless JVM, Z3 and Boogie use (user lookup, logging, notify).
	b.WriteString("(allow mach-lookup\n")
	for _, svc := range viperSolverMachServices {
		fmt.Fprintf(&b, "  (global-name %s)\n", q(svc))
	}
	b.WriteString(")\n")
	b.WriteString("(allow ipc-posix-shm*)\n")
	if realBoogie != "" {
		// Self-contained .NET CoreCLR Boogie uses POSIX semaphores and realpath() metadata resolution
		// while remaining strictly denied all network access, workspace writes, and external file reads.
		b.WriteString("(allow ipc-posix-sem*)\n")
		b.WriteString("(allow file-read-metadata)\n")
	}

	// Metadata traversal along ancestors of JDK, JAR, Z3, Boogie, and scratch dirs
	seenAnc := map[string]bool{}
	var ancestors []string
	for _, p := range []string{jreRoot, filepath.Dir(realJar), realScratch} {
		appendAncestorLiterals(seenAnc, &ancestors, p)
	}
	if realZ3 != "" {
		appendAncestorLiterals(seenAnc, &ancestors, filepath.Dir(realZ3))
	}
	if realBoogie != "" {
		appendAncestorLiterals(seenAnc, &ancestors, filepath.Dir(realBoogie))
	}
	b.WriteString("(allow file-read-metadata\n")
	for _, anc := range ancestors {
		fmt.Fprintf(&b, "  (literal %s)\n", q(anc))
	}
	b.WriteString(")\n")

	// Read-only access to JDK/JRE, Viper JAR, Z3, Boogie, the job's scratch dir and macOS system libraries.
	b.WriteString("(allow file-read* file-map-executable\n")
	fmt.Fprintf(&b, "  (subpath %s)\n", q(jreRoot))
	fmt.Fprintf(&b, "  (subpath %s)\n", q(filepath.Dir(realJar)))
	fmt.Fprintf(&b, "  (subpath %s)\n", q(realScratch))
	b.WriteString("  (subpath \"/bin\")\n")
	b.WriteString("  (subpath \"/usr/bin\")\n")
	b.WriteString("  (subpath \"/private/var/select\")\n")
	b.WriteString("  (subpath \"/usr/lib\")\n")
	b.WriteString("  (subpath \"/usr/share\")\n")
	b.WriteString("  (subpath \"/System/Library\")\n")
	b.WriteString("  (subpath \"/System/Cryptexes\")\n")
	b.WriteString("  (subpath \"/Library/Apple\")\n")
	b.WriteString("  (subpath \"/Library/Java\")\n")
	b.WriteString("  (subpath \"/opt/homebrew\")\n")
	b.WriteString("  (literal \"/dev/null\")\n")
	b.WriteString("  (literal \"/dev/random\")\n")
	b.WriteString("  (literal \"/dev/urandom\")\n")
	b.WriteString("  (literal \"/private/etc/localtime\")\n")
	b.WriteString("  (subpath \"/private/var/db/timezone\")\n")
	if realZ3 != "" {
		fmt.Fprintf(&b, "  (subpath %s)\n", q(filepath.Dir(realZ3)))
	}
	if realBoogie != "" {
		fmt.Fprintf(&b, "  (subpath %s)\n", q(filepath.Dir(realBoogie)))
	}
	b.WriteString(")\n")

	// Writes only inside this job's scratch dir (also java.io.tmpdir and TMPDIR) and /dev/null:
	// never the shared /tmp, the user temp dir, the workspace or home.
	b.WriteString("(allow file-write*\n")
	fmt.Fprintf(&b, "  (subpath %s)\n", q(realScratch))
	b.WriteString("  (literal \"/dev/null\")\n")
	b.WriteString(")\n")

	// No network (covered by `(deny default)`), except the ViperServer daemon's own loopback port.
	if allowLoopbackPort > 0 {
		hp := q(fmt.Sprintf("localhost:%d", allowLoopbackPort))
		b.WriteString("(allow system-socket)\n")
		fmt.Fprintf(&b, "(allow network-bind (local ip %s))\n", hp)
		fmt.Fprintf(&b, "(allow network-inbound (local ip %s))\n", hp)
	}
	if qerr != nil {
		return "", qerr
	}
	return b.String(), nil
}

// viperSolverMachServices are the only Mach services the solver may look up.
var viperSolverMachServices = []string{
	"com.apple.system.opendirectoryd.libinfo",
	"com.apple.system.notification_center",
	"com.apple.system.logger",
	"com.apple.logd",
	"com.apple.diagnosticd",
}

// viperSandboxExec is the only sandbox-exec run: never one found on PATH.
const viperSandboxExec = "/usr/bin/sandbox-exec"

// viperOSSandboxAvailable reports whether Aion can apply OS-level kernel confinement around local Java+Z3.
// On macOS, Seatbelt denies external network access and workspace writes; on Linux, native Viper
// currently uses clean-env + Setpgid process-group teardown only (no kernel FS/network isolation).
func viperOSSandboxAvailable() (name string, ok bool) {
	if os.Getenv("AION_VIPER_NO_SANDBOX") == "1" {
		return "disabled-by-env", false
	}
	if runtime.GOOS == "darwin" {
		if st, err := os.Stat(viperSandboxExec); err == nil && st.Mode().IsRegular() {
			// Probe whether Seatbelt can be applied (fails inside an outer nested Seatbelt sandbox).
			probe := exec.Command(viperSandboxExec, "-p", "(version 1)(allow default)", "/usr/bin/true")
			if err := probe.Run(); err == nil {
				return "macos-seatbelt+pgid", true
			}
			return "unix-pgid (nested-seatbelt-bypassed)", false
		}
	}
	return "unix-pgid+clean-env (no kernel FS/net isolation)", false
}

// newConfinedViperCmd constructs an *exec.Cmd for native host JVM + Z3 execution wrapped in
// Aion's solver isolation (macOS Seatbelt no-external-network/no-workspace-write + process-group kill;
// Linux clean sanitized environment + process-group kill).
func newConfinedViperCmd(ctx context.Context, javaBin string, javaArgs []string, jarPath, z3Bin, scratchDir string, allowLoopbackPort int, disableSandbox bool) (*exec.Cmd, string, func(), error) {
	return newConfinedViperCmdWithBoogie(ctx, javaBin, javaArgs, jarPath, z3Bin, "", scratchDir, allowLoopbackPort, disableSandbox, false)
}

// newConfinedViperCmdWithBoogie wraps the solver in Seatbelt when it can. With require set it
// fails instead of running the solver without Seatbelt.
func newConfinedViperCmdWithBoogie(ctx context.Context, javaBin string, javaArgs []string, jarPath, z3Bin, boogieBin, scratchDir string, allowLoopbackPort int, disableSandbox, require bool) (*exec.Cmd, string, func(), error) {
	var cleanupPaths []string
	confinement := "unix-pgid"
	var cmd *exec.Cmd

	// The JVM's temp dir and perf data would otherwise go to the user temp dir, which it may not write.
	javaArgs = append([]string{"-Djava.io.tmpdir=" + scratchDir, "-XX:-UsePerfData"}, javaArgs...)
	useSeatbelt := !disableSandbox && os.Getenv("AION_VIPER_NO_SANDBOX") != "1" && runtime.GOOS == "darwin"
	var sbErr error
	if useSeatbelt {
		if _, ok := viperOSSandboxAvailable(); ok {
			sbpl, err := buildViperSolverSeatbeltProfileWithBoogie(javaBin, jarPath, z3Bin, boogieBin, scratchDir, allowLoopbackPort)
			if err == nil {
				sbFile, err2 := os.CreateTemp(scratchDir, "aion-viper-*.sb")
				if err2 == nil {
					_, err2 = sbFile.WriteString(sbpl)
					if cerr := sbFile.Close(); err2 == nil {
						err2 = cerr
					}
					cleanupPaths = append(cleanupPaths, sbFile.Name())
				}
				if err2 == nil {
					sbArgs := append([]string{"-f", cleanupPaths[len(cleanupPaths)-1], javaBin}, javaArgs...)
					cmd = exec.CommandContext(ctx, viperSandboxExec, sbArgs...)
					confinement = "macos-seatbelt+pgid"
				}
				sbErr = err2
			} else {
				sbErr = err
			}
		}
	}
	if cmd == nil && require {
		for _, p := range cleanupPaths {
			_ = os.Remove(p)
		}
		why := "macOS Seatbelt is not available"
		if sbErr != nil {
			why = sbErr.Error()
		}
		return nil, "", nil, fmt.Errorf("E311_VIPER_UNAVAILABLE: the solver must run under OS confinement, which cannot be applied here: %s", why)
	}
	if cmd == nil {
		cmd = exec.CommandContext(ctx, javaBin, javaArgs...)
	}

	// Minimal sanitized environment (never leak unrelated secrets/tokens into solver JVM/Z3/Boogie).
	env := []string{
		"PATH=/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin",
		"TMPDIR=" + scratchDir,
		"HOME=" + scratchDir,
		"LC_ALL=C",
	}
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
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// On cancel kill the whole group (JVM and its Z3 children), not only the leader, and do not
	// wait forever for pipes a straggler still holds.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second

	cleanup := func() {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		for _, p := range cleanupPaths {
			_ = os.Remove(p)
		}
	}
	return cmd, confinement, cleanup, nil
}

func killViperProcessGroup(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	_ = syscall.Kill(pid, syscall.SIGTERM)
}

func forceKillViperProcessGroup(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func isViperServerProcess(pid int) bool {
	out, err := exec.Command("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.Contains(string(out), "ViperServerRunner")
}

func viperProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	var ws syscall.WaitStatus
	if wpid, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); err == nil && wpid == pid {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

// tryLockFile takes the lock on f if it is free. Closing f, or the end of the process, gives it back.
func tryLockFile(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == syscall.EWOULDBLOCK {
		return false, nil
	}
	return err == nil, err
}

// shareLockFile takes a lock on f that others may share; tryLockFile fails while anyone has it.
func shareLockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
}

// ensurePrivateDir creates dir 0700, or makes an existing one 0700, and refuses one owned by
// another user: the daemon state in it says which local port to trust.
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !st.IsDir() || !ok || int(sys.Uid) != os.Getuid() {
		return fmt.Errorf("solver state dir %s is not a directory owned by this user", dir)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return os.Chmod(dir, 0o700)
	}
	return nil
}
