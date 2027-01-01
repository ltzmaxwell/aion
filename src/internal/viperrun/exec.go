package viperrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func viperParallelCores() int {
	n := runtime.NumCPU()
	if n < 1 {
		return 1
	}
	if n > 4 {
		return 4
	}
	return n
}

func viperExecTimeout(backend string) time.Duration {
	if s := strings.TrimSpace(os.Getenv("AION_VIPER_TIMEOUT_SEC")); s != "" {
		if sec, err := strconv.Atoi(s); err == nil && sec > 0 {
			return time.Duration(sec) * time.Second
		}
	}
	if backend == "carbon" {
		return 360 * time.Second
	}
	return 180 * time.Second
}

const (
	defaultViperSiliconImage = "ghcr.io/viperproject/gobra@sha256:866c80ba6435841e106896f414a4a38cda71e4bb85de25e9bd00bc2d718843f4"
	defaultViperCarbonImage  = "sha256:89ee98b4e6eec2038a11b79f623702288a57335dd3619b795242c8a4b24d87d3"
	warmViperContainerName   = "aion-viper-warm-silicon"
)

// ViperConfig controls Aion's standalone native Tier-2 Viper verification engine
// (Silicon / Carbon / dual-backend + Z3 + Vacuity + Strict-AI + Incremental Cache + Mutation + Lean 4).
type ViperConfig struct {
	Enabled            bool
	Backend            string // "silicon" (default), "carbon", or "both"
	BackendExplicit    bool
	OnlyFns            map[string]bool
	CheckOverflow      bool
	Vacuity            bool
	StrictAI           bool
	Warm               bool
	Local              bool
	UseDaemon          bool // persistent local ViperServer daemon (sub-second, zero-Docker)
	ForceDocker        bool // --viper-docker: force Docker even when native local stack is ready
	NoSandbox          bool // --viper-no-sandbox: disable OS confinement around local solver
	WantCounterexample bool // internal: enabled on-demand only for failing Silicon counterexample pass
	StubOtherLocalFns  bool // internal: whole-package batching stubs local callees verified in other batches
	AutoFold           bool
	Incremental        bool
	Isolate            bool
	Profile            bool
	Mutate             bool
	MutateLimit        int
	SarifOut           string
	LeanManifest       string
	KeepTemp           bool
	SiliconImage       string
	CarbonImage        string
	LocalJar           string
	Z3Path             string
	BoogiePath         string
	CacheDir           string
	OptElide           bool // --viper-opt: feed Viper-proven safety checks into ProofElisions
	// RequireConfinement (mcp-sandbox): run the solver only under Seatbelt or in the hardened
	// Docker container, never as a plain host process.
	RequireConfinement bool
	// Ctx cancels solver runs: their process groups are killed and daemon jobs discarded.
	Ctx context.Context
}

// runCtx is the context solver runs obey; nil means never cancelled.
func (c ViperConfig) runCtx() context.Context {
	if c.Ctx == nil {
		return context.Background()
	}
	return c.Ctx
}

func defaultViperConfig() ViperConfig {
	return ViperConfig{
		Backend:       "silicon",
		CheckOverflow: true,
		Vacuity:       true,
		StrictAI:      true,
		Warm:          true,
		UseDaemon:     true,
		SiliconImage:  defaultViperSiliconImage,
		CarbonImage:   defaultViperCarbonImage,
	}
}

// viperExecFn is the swappable execution seam for unit testing without Docker.
var viperExecFn = execViperBackendReal

func isExecutableZ3(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}
	out, err := exec.Command(path, "--version").CombinedOutput()
	return err == nil && strings.Contains(strings.ToLower(string(out)), "z3")
}

func findViperZ3(explicit string) string {
	var cands []string
	addCand := func(p string) {
		if p == "" {
			return
		}
		if st, err := os.Stat(p); err == nil {
			if st.IsDir() {
				cands = append(cands, filepath.Join(p, "z3"))
			} else {
				cands = append(cands, p)
			}
		}
	}
	addCand(explicit)
	for _, envName := range []string{"AION_Z3", "GNOPROVE_Z3"} {
		addCand(os.Getenv(envName))
	}
	// Prefer native host PATH/Homebrew Z3 first, then ~/.aion/solver and ~/.gnoprove
	if p := findZ3Binary(); p != "" {
		cands = append(cands, p)
	}
	cands = append(cands,
		filepath.Join(viperSolverDir(), "z3", "bin", "z3"),
		filepath.Join(viperSolverDir(), "z3"),
	)
	if home, err := os.UserHomeDir(); err == nil {
		cands = append(cands, filepath.Join(home, ".gnoprove", "z3", "bin", "z3"))
	}
	seen := map[string]bool{}
	for _, c := range cands {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		if isExecutableZ3(c) {
			return c
		}
	}
	return ""
}

func findViperLocalJar(explicit string) string {
	if explicit != "" {
		if st, err := os.Stat(explicit); err == nil && !st.IsDir() {
			return explicit
		}
	}
	if v := os.Getenv("AION_VIPER_JAR"); v != "" {
		if st, err := os.Stat(v); err == nil && !st.IsDir() {
			return v
		}
	}
	sdir := viperSolverDir()
	cands := []string{
		filepath.Join(sdir, "viperserver.jar"),
		filepath.Join(sdir, "silicon.jar"),
		filepath.Join(sdir, "gobra.jar"),
	}
	if home, err := os.UserHomeDir(); err == nil {
		cands = append(cands,
			filepath.Join(home, ".aion", "solver", "viperserver.jar"),
			filepath.Join(home, ".aion", "solver", "silicon.jar"),
			filepath.Join(home, ".aion", "solver", "gobra.jar"),
			filepath.Join(home, ".gnoprove", "solver", "silicon.jar"),
			filepath.Join(home, ".gnoprove", "solver", "gobra.jar"),
			filepath.Join(home, ".gnoprove", "silicon.jar"),
		)
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func findExecOnCommonPath(name string) string {
	if p, err := exec.LookPath(name); err == nil && p != "" {
		return p
	}
	for _, dir := range []string{"/usr/local/bin", "/opt/homebrew/bin", "/usr/bin"} {
		cand := filepath.Join(dir, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func viperDockerAvailable() (bin string, running bool) {
	p := findExecOnCommonPath("docker")
	if p == "" {
		return "", false
	}
	cmd := exec.Command(p, "info", "--format", "{{.ServerVersion}}")
	cmd.Env = gnoproveEnv()
	if out, err := cmd.CombinedOutput(); err == nil && strings.TrimSpace(string(out)) != "" {
		return p, true
	}
	return p, false
}

// runViperDoctor implements `aionc viper-doctor` to transparently check local solver readiness.
func runViperDoctor(cfg ViperConfig) int {
	fmt.Println("aionc viper-doctor (Native Aion -> Viper IVL Verification Stack)")
	fmt.Println()
	ready := false
	nativeReady := false

	javaBin, javaVer := findViperJava("")
	jar := findViperLocalJar(cfg.LocalJar)
	z3 := findViperZ3(cfg.Z3Path)
	boogie := findViperBoogie(cfg.BoogiePath)

	if javaBin != "" {
		fmt.Printf("  [OK]   Native Java (JRE)      %s (%s)\n", javaBin, javaVer)
	} else {
		fmt.Println("  [WARN] Native Java (JRE)      not found (run `aionc viper-setup` to install isolated portable JRE)")
	}
	if jar != "" {
		shaStr := ""
		if h, err := sha256FileHex(jar); err == nil && len(h) >= 12 {
			shaStr = " (sha256:" + h[:12] + "...)"
		}
		fmt.Printf("  [OK]   Native Viper JAR       %s%s\n", jar, shaStr)
	} else {
		fmt.Println("  [WARN] Native Viper JAR       not found (run `aionc viper-setup`)")
	}
	if z3 != "" {
		fmt.Printf("  [OK]   Z3 SMT solver          %s\n", z3)
	} else {
		fmt.Println("  [WARN] Z3 SMT solver          not found (set AION_Z3 / install z3)")
	}
	if boogie != "" {
		bSha := ""
		if h, err := sha256FileHex(boogie); err == nil && len(h) >= 12 {
			bSha = " (sha256:" + h[:12] + "...)"
		}
		fmt.Printf("  [OK]   Native Boogie (Carbon) %s%s\n", boogie, bSha)
	} else {
		fmt.Println("  [INFO] Native Boogie (Carbon) not found (run `aionc viper-setup --carbon` for zero-Docker Carbon)")
	}

	nativeCarbonReady := false
	if javaBin != "" && jar != "" && z3 != "" {
		nativeReady = true
		ready = true
		if boogie != "" {
			nativeCarbonReady = true
		}
	}

	confName, confOK := viperOSSandboxAvailable()
	if confOK {
		fmt.Printf("  [OK]   Aion OS Confinement    %s (no-external-network, no-workspace-write)\n", confName)
	} else {
		fmt.Printf("  [INFO] Aion OS Confinement    %s\n", confName)
	}

	if st, ok := loadViperDaemonState(); ok && isViperDaemonHealthy(st) {
		fmt.Printf("  [OK]   ViperServer daemon     running (http://127.0.0.1:%d, pid=%d, %s)\n", st.Port, st.PID, st.Confinement)
	} else if nativeReady && strings.Contains(strings.ToLower(filepath.Base(jar)), "viperserver") {
		fmt.Println("  [INFO] ViperServer daemon     idle (auto-starts on first `aionc check --viper`)")
	} else {
		fmt.Println("  [INFO] ViperServer daemon     inactive (run `aionc viper-setup` for sub-second native mode)")
	}

	dockerBin, dockerRunning := viperDockerAvailable()
	if dockerRunning {
		fmt.Printf("  [OK]   Docker fallback/Carbon running (%s)\n", dockerBin)
		ready = true
	} else if dockerBin != "" {
		fmt.Printf("  [INFO] Docker fallback/Carbon docker found (%s), daemon not running\n", dockerBin)
	} else {
		fmt.Println("  [INFO] Docker fallback/Carbon not found (optional; needed only for Carbon without native Boogie)")
	}

	if leanBin, leanVer := findLeanBinary(""); leanBin != "" {
		fmt.Printf("  [OK]   Lean 4 (companion)     %s (%s)\n", leanBin, leanVer)
	} else {
		fmt.Println("  [INFO] Lean 4 (companion)     not found (run `aionc viper-setup --lean` for --verify-lean kernel checks)")
	}

	silImg := cfg.SiliconImage
	if silImg == "" {
		silImg = defaultViperSiliconImage
	}
	carImg := cfg.CarbonImage
	if carImg == "" {
		carImg = defaultViperCarbonImage
	}
	fmt.Printf("  [INFO] Pinned Silicon image   %s\n", silImg)
	fmt.Printf("  [INFO] Pinned Carbon image    %s\n", carImg)
	fmt.Println()
	if nativeReady && nativeCarbonReady {
		fmt.Println("Summary: READY (zero-Docker native Silicon + Carbon + Aion OS confinement active!)")
		return 0
	}
	if nativeReady {
		fmt.Println("Summary: READY (zero-Docker native Silicon + Aion OS confinement active!)")
		return 0
	}
	if ready {
		fmt.Println("Summary: READY (Docker mode; run `aionc viper-setup` for faster zero-Docker native Silicon)")
		return 0
	}
	fmt.Println("Summary: NOT READY — run `aionc viper-setup` or start Docker daemon.")
	return 1
}

// stopViperWarmContainer implements `aionc viper-warm-stop`.
func stopViperWarmContainer() int {
	dockerBin := findExecOnCommonPath("docker")
	if dockerBin == "" {
		fmt.Fprintln(os.Stderr, "docker not found on PATH")
		return 1
	}
	cmd := exec.Command(dockerBin, "rm", "-f", warmViperContainerName)
	cmd.Env = gnoproveEnv()
	_ = cmd.Run()
	return 0
}

// auditViperStrictAI enforces the Strict-AI soundness gate structurally:
// forbids any user `assume` or `inhale` statements inside emitted method bodies.
func auditViperStrictAI(vprSrc string) *Diagnostic {
	lines := strings.Split(vprSrc, "\n")
	inMethodBody := false
	depth := 0
	for i, raw := range lines {
		code := strings.TrimSpace(strings.SplitN(raw, "//", 2)[0])
		if code == "" {
			continue
		}
		if strings.HasPrefix(code, "method ") {
			inMethodBody = false
			depth = 0
			continue
		}
		if !inMethodBody {
			if strings.HasPrefix(code, "{") {
				inMethodBody = true
				depth = strings.Count(code, "{") - strings.Count(code, "}")
				if depth <= 0 {
					inMethodBody = false
				}
			}
			continue
		}
		depth += strings.Count(code, "{") - strings.Count(code, "}")
		if strings.HasPrefix(code, "assume ") || code == "assume" || strings.HasPrefix(code, "inhale ") || code == "inhale" {
			return &Diagnostic{
				ErrorCode: "E311_VIPER_STRICT_AI",
				Span:      Span{Line: i + 1, Col: 1},
				Message:   fmt.Sprintf("strict-AI gate rejected forbidden %q statement at generated Viper line %d", code, i+1),
			}
		}
		if depth <= 0 {
			inMethodBody = false
		}
	}
	return nil
}

// buildViperVacuityProbe constructs a companion Viper file containing one reachability probe
// method `__vacuity_fn_<name>` per emitted method (`requires P { assert false }`).
// Every probe MUST fail; if Silicon/Carbon verifies `assert false`, the precondition P is vacuous!
func buildViperVacuityProbe(vprSrc string) (probeSrc string, probeToFn map[string]string, probeAssertLine map[string]int) {
	probeToFn = map[string]string{}
	probeAssertLine = map[string]int{}
	lines := strings.Split(vprSrc, "\n")

	// Copy everything up to the first `method fn_`, then append bodiless declarations + vacuity probes.
	var prefixBuf bytes.Buffer
	var probeBuf bytes.Buffer

	reMethodHdr := regexp.MustCompile(`^method\s+(fn_[A-Za-z0-9_]+)\s*\(([^)]*)\)(?:\s*returns\s*\([^)]*\))?\s*$`)
	i := 0
	for i < len(lines) {
		raw := lines[i]
		trim := strings.TrimSpace(raw)
		if m := reMethodHdr.FindStringSubmatch(trim); len(m) == 3 {
			mName := m[1]
			params := m[2]
			var reqs []string
			j := i + 1
			hasBody := false
			for j < len(lines) {
				t := strings.TrimSpace(lines[j])
				if strings.HasPrefix(t, "requires ") {
					reqs = append(reqs, t)
				} else if strings.HasPrefix(t, "ensures ") || t == "decreases" || strings.HasPrefix(t, "decreases ") {
					// skip for precondition satisfiability probe
				} else if strings.HasPrefix(t, "{") {
					hasBody = true
					// Skip method body
					depth := strings.Count(t, "{") - strings.Count(t, "}")
					j++
					for j < len(lines) && depth > 0 {
						depth += strings.Count(lines[j], "{") - strings.Count(lines[j], "}")
						j++
					}
					break
				} else if t == "" {
					j++
					break
				} else {
					break
				}
				j++
			}
			if hasBody && len(reqs) > 0 {
				pName := "__vacuity_" + mName
				probeToFn[pName] = mName
				fmt.Fprintf(&probeBuf, "method %s(%s)\n", pName, params)
				for _, r := range reqs {
					fmt.Fprintf(&probeBuf, "  %s\n", r)
				}
				fmt.Fprintf(&probeBuf, "{\n  assert false // probe:%s\n}\n\n", pName)
			}
			i = j
			continue
		}
		// Keep all prelude/domains/ADTs/fields/predicates/functions/stubs in prefix.
		if strings.HasPrefix(trim, "method __") {
			// Skip stub method declarations not needed by precondition probes
			j := i + 1
			for j < len(lines) && strings.TrimSpace(lines[j]) != "" {
				j++
			}
			i = j + 1
			continue
		}
		prefixBuf.WriteString(raw)
		prefixBuf.WriteByte('\n')
		i++
	}
	full := prefixBuf.String() + "\n" + probeBuf.String()
	for idx, ln := range strings.Split(full, "\n") {
		if pos := strings.Index(ln, "// probe:"); pos >= 0 {
			pName := strings.TrimSpace(ln[pos+len("// probe:"):])
			probeAssertLine[pName] = idx + 1
		}
	}
	return full, probeToFn, probeAssertLine
}

// execViperBackendReal runs Silicon or Carbon on `vprPath` using:
//  1. Zero-Docker persistent local ViperServer daemon (sub-second, Aion OS-confined)
//  2. Zero-Docker single-shot native JVM inside Aion OS confinement (`--viper-local` or automatic)
//  3. Pinned Docker images (warm Silicon container / Carbon fallback)
func execViperBackendReal(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
	if backend == "" {
		backend = "silicon"
	}
	z3 := findViperZ3(cfg.Z3Path)
	nativeJava, nativeJar, nativeZ3, nativeOK := viperHasNativeSilicon(cfg)
	_, _, _, nativeBoogie, nativeCarbonOK := viperHasNativeCarbon(cfg)

	// 1. Zero-Docker native host execution (automatic when installed via `viper-setup`, or explicit `--viper-local`)
	nativeConfinable := !cfg.RequireConfinement || viperNativeConfinable(cfg)
	wantNative := !cfg.ForceDocker && nativeConfinable && (cfg.Local || (backend == "silicon" && nativeOK) || (backend == "carbon" && nativeCarbonOK))
	if wantNative {
		if nativeJava == "" {
			return "", "", 127, fmt.Errorf("E311_VIPER_UNAVAILABLE: native Java 17+ not found (run `aionc viper-setup`)")
		}
		if nativeJar == "" {
			return "", "", 127, fmt.Errorf("E311_VIPER_UNAVAILABLE: local Viper JAR not found (run `aionc viper-setup` or pass --viper-jar)")
		}
		if backend == "carbon" && nativeBoogie == "" {
			return "", "", 127, fmt.Errorf("E311_VIPER_UNAVAILABLE: native Boogie not found for Carbon (run `aionc viper-setup --carbon` or pass --viper-boogie)")
		}
		if nativeZ3 != "" {
			z3 = nativeZ3
		}
		// 1a. Sub-second persistent local ViperServer daemon fast path (for Silicon; Carbon runs
		// via confined single-shot `viper.carbon.Carbon` to avoid ViperServer Akka/Boogie pipe hangs).
		if backend == "silicon" && cfg.UseDaemon && strings.Contains(strings.ToLower(filepath.Base(nativeJar)), "viperserver") {
			out, errS, code, derr := execViperViaDaemon(vprPath, backend, cfg)
			if derr == nil {
				return out, errS, code, nil
			}
			if err := cfg.runCtx().Err(); err != nil {
				return "", "", 1, fmt.Errorf("viper %s cancelled: %w", backend, err)
			}
			// Try once more on a new server, then use a one-shot run.
			if out2, errS2, code2, derr2 := execViperViaDaemon(vprPath, backend, cfg); derr2 == nil {
				return out2, errS2, code2, nil
			}
		}

		// 1b. Single-shot native JVM inside Aion OS confinement (no network, no workspace write, pgid cleanup)
		cores := viperParallelCores()
		mainClass := "viper.silicon.SiliconRunner"
		args := []string{"-Xmx2g", "-Xss128m", "-cp", nativeJar, mainClass, "--logLevel", "ERROR", "--numberOfParallelVerifiers", strconv.Itoa(cores), "--exhaleMode", "2", "--proverArgs", "memory_max_size=2000", "--proverConfigArgs", "smt.arith.solver=6"}
		if cfg.WantCounterexample {
			args = append(args, "--counterexample", "variables")
		}
		if backend == "carbon" {
			mainClass = "viper.carbon.Carbon"
			args = []string{"-Xmx2g", "-Xss128m", "-cp", nativeJar, mainClass, "--boogieOpt", fmt.Sprintf("/vcsCores:%d /proverOpt:O:smt.arith.solver=6", cores)}
			if nativeBoogie != "" {
				args = append(args, "--boogieExe", nativeBoogie)
			}
		}
		if z3 != "" {
			args = append(args, "--z3Exe", z3)
		}
		absVpr, err := filepath.Abs(vprPath)
		if err != nil {
			absVpr = vprPath
		}
		if realVpr, err := filepath.EvalSymlinks(absVpr); err == nil {
			absVpr = realVpr
		}
		args = append(args, absVpr)

		timeout := viperExecTimeout(backend)
		ctx, cancel := context.WithTimeout(cfg.runCtx(), timeout)
		defer cancel()
		cmd, _, cleanup, err := newConfinedViperCmdWithBoogie(ctx, nativeJava, args, nativeJar, z3, nativeBoogie, filepath.Dir(absVpr), 0, cfg.NoSandbox, cfg.RequireConfinement)
		if err != nil && cfg.RequireConfinement {
			return "", "", 127, err
		}
		if err != nil {
			return "", "", 1, err
		}
		defer cleanup()
		var out, errB bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errB
		runErr := cmd.Run()
		if err := cfg.runCtx().Err(); err != nil {
			return out.String(), errB.String(), 1, fmt.Errorf("viper %s cancelled: %w", backend, err)
		}
		if ctx.Err() != nil {
			return out.String(), errB.String(), 1, fmt.Errorf("viper %s timed out after %v: %w", backend, timeout, ctx.Err())
		}
		code := 0
		if runErr != nil {
			if ee, ok := runErr.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				return out.String(), errB.String(), 1, runErr
			}
		}
		return out.String(), errB.String(), code, nil
	}

	// 2. Docker Silicon / Carbon execution (uses container's native Linux Z3 & Boogie binaries)
	dockerBin, running := viperDockerAvailable()
	if !running {
		if cfg.RequireConfinement && (nativeOK || nativeCarbonOK) {
			return "", "", 127, fmt.Errorf("E311_VIPER_UNAVAILABLE: mcp-sandbox runs the solver only under macOS Seatbelt or in the hardened Docker container, and neither is available")
		}
		return "", "", 127, fmt.Errorf("E311_VIPER_UNAVAILABLE: Docker daemon is not running (start Docker Desktop or pass --viper-local)")
	}
	img := cfg.SiliconImage
	if img == "" {
		img = defaultViperSiliconImage
	}
	if backend == "carbon" {
		img = cfg.CarbonImage
		if img == "" {
			img = defaultViperCarbonImage
		}
	}

	absVpr, err := filepath.Abs(vprPath)
	if err != nil {
		return "", "", 1, err
	}
	vprDir := filepath.Dir(absVpr)
	vprBase := filepath.Base(absVpr)
	ctx := cfg.runCtx()
	// A killed docker client leaves its container running: remove the container on cancel.
	runDocker := func(cmd *exec.Cmd, container string) (string, string, int, error) {
		cmd.Env = gnoproveEnv()
		var out, errB bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errB
		runErr := cmd.Run()
		if cerr := ctx.Err(); cerr != nil {
			rmCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = exec.CommandContext(rmCtx, dockerBin, "rm", "-f", container).Run()
			return out.String(), errB.String(), 1, fmt.Errorf("viper %s cancelled: %w", backend, cerr)
		}
		code := 0
		if runErr != nil {
			if ee, ok := runErr.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				return out.String(), errB.String(), 1, runErr
			}
		}
		return out.String(), errB.String(), code, nil
	}

	// Persistent warm Silicon container fast path
	if backend == "silicon" && cfg.Warm {
		ensureWarm := func() error {
			chk := exec.Command(dockerBin, "inspect", "-f", "{{.State.Running}} {{index .Config.Labels \"aion.hardened\"}}", warmViperContainerName)
			chk.Env = gnoproveEnv()
			if b, err := chk.Output(); err == nil && strings.TrimSpace(string(b)) == "true "+viperDockerHardenedLabel {
				return nil
			}
			_ = exec.Command(dockerBin, "rm", "-f", warmViperContainerName).Run()
			startArgs := append([]string{"run", "-d", "--rm", "--name", warmViperContainerName}, viperDockerHardening()...)
			startArgs = append(startArgs, "--entrypoint", "sh", img, "-c", "sleep infinity")
			sc := exec.Command(dockerBin, startArgs...)
			sc.Env = gnoproveEnv()
			if out, err := sc.CombinedOutput(); err != nil {
				return fmt.Errorf("failed to start warm silicon container: %v (%s)", err, strings.TrimSpace(string(out)))
			}
			return nil
		}

		runInWarm := func() (string, string, int, error) {
			if err := ensureWarm(); err != nil {
				return "", "", 1, err
			}
			// Stream the file in (docker cp cannot write the tmpfs /tmp); a unique name keeps
			// checks that share the container from reading each other's file.
			job := fmt.Sprintf("job_%d_%s", time.Now().UnixNano(), vprBase)
			if !reDockerJobName.MatchString(job) {
				return "", "", 1, fmt.Errorf("unexpected .vpr file name %q", vprBase)
			}
			src, err := os.Open(absVpr)
			if err != nil {
				return "", "", 1, err
			}
			cpCmd := exec.CommandContext(ctx, dockerBin, "exec", "-i", warmViperContainerName, "sh", "-c", "cat > /tmp/"+job)
			cpCmd.Stdin = src
			cpCmd.Env = gnoproveEnv()
			out, err := cpCmd.CombinedOutput()
			_ = src.Close()
			if err != nil {
				return "", "", 1, fmt.Errorf("copy into warm container failed: %v (%s)", err, strings.TrimSpace(string(out)))
			}
			cexFlag := ""
			if cfg.WantCounterexample {
				cexFlag = " --counterexample variables"
			}
			inner := fmt.Sprintf("java -Xmx2g -Xss128m -cp /gobra/gobra.jar:/viper/backends/viperserver.jar viper.silicon.SiliconRunner --numberOfParallelVerifiers 4 --exhaleMode 2 --proverArgs memory_max_size=2000 --proverConfigArgs smt.arith.solver=6%s /tmp/%s; rc=$?; rm -f /tmp/%s; exit $rc", cexFlag, job, job)
			return runDocker(exec.CommandContext(ctx, dockerBin, "exec", warmViperContainerName, "sh", "-c", inner), warmViperContainerName)
		}

		out, errS, code, err := runInWarm()
		comb := out + errS
		if ctx.Err() == nil && (err != nil || strings.Contains(comb, "OutOfMemoryError") || strings.Contains(comb, ": EOF")) {
			_ = exec.Command(dockerBin, "rm", "-f", warmViperContainerName).Run()
			out, errS, code, err = runInWarm()
		}
		return out, errS, code, err
	}

	// Ephemeral Docker run for Carbon or non-warm Silicon
	name := fmt.Sprintf("aion-viper-%d-%d", os.Getpid(), time.Now().UnixNano())
	runArgs := append([]string{"run", "--rm", "--name", name}, viperDockerHardening()...)
	runArgs = append(runArgs, "-v", vprDir+":/work:ro")
	var inner string
	if backend == "carbon" {
		inner = fmt.Sprintf("java -Xmx2g -Xss128m -cp /viper/backends/viperserver.jar:/gobra/gobra.jar viper.carbon.Carbon --z3Exe /usr/bin/z3 --boogieExe /boogie/Boogie /work/%s", vprBase)
	} else {
		cexFlag := ""
		if cfg.WantCounterexample {
			cexFlag = " --counterexample variables"
		}
		inner = fmt.Sprintf("java -Xmx2g -Xss128m -cp /gobra/gobra.jar:/viper/backends/viperserver.jar viper.silicon.SiliconRunner --numberOfParallelVerifiers 4 --exhaleMode 2 --proverArgs memory_max_size=2000 --proverConfigArgs smt.arith.solver=6%s /work/%s", cexFlag, vprBase)
	}
	runArgs = append(runArgs, "--entrypoint", "sh", img, "-c", inner)
	return runDocker(exec.CommandContext(ctx, dockerBin, runArgs...), name)
}

const viperDockerHardenedLabel = "1"

var reDockerJobName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// viperDockerHardening confines a solver container: no network, read-only root with a small
// /tmp, no capabilities or privilege gain, and bounded processes and memory.
func viperDockerHardening() []string {
	return []string{
		"--label", "aion.hardened=" + viperDockerHardenedLabel,
		"--network=none",
		"--read-only",
		"--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=512m",
		"--workdir", "/tmp",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--pids-limit=512",
		"--memory=5g",
		"--memory-swap=5g",
	}
}

// viperNativeConfinable says whether a native solver run would get OS confinement (Seatbelt).
func viperNativeConfinable(cfg ViperConfig) bool {
	if cfg.NoSandbox || os.Getenv("AION_VIPER_NO_SANDBOX") == "1" {
		return false
	}
	_, ok := viperOSSandboxAvailable()
	return ok
}

var reViperSuccess = regexp.MustCompile(`(?mi)^\s*(?:(?:silicon|carbon) finished verification successfully\b.*|no errors found\.?)\s*$`)

// viperBackendSucceeded accepts only an explicit success line with exit status 0 and no reported
// problem. Anything else (crash, empty or unknown output) is not verified.
func viperBackendSucceeded(stdout, stderr string, exitCode int) bool {
	comb := stdout + "\n" + stderr
	if exitCode != 0 || !reViperSuccess.MatchString(comb) {
		return false
	}
	for _, bad := range []string{"might not hold", "might fail", "Typechecker error", "Parse error", "Consistency error",
		"OutOfMemoryError", "StackOverflowError", "Exception in thread", "timed out", "TimeoutException", "TimeoutOccurred", "prover crashed"} {
		if strings.Contains(comb, bad) {
			return false
		}
	}
	return true
}

// viperExec runs one solver job unless cfg's context is already done.
func viperExec(path, backend string, cfg ViperConfig) (string, string, int, error) {
	if err := cfg.runCtx().Err(); err != nil {
		return "", "", 1, fmt.Errorf("viper %s not run: %w", backend, err)
	}
	return viperExecFn(path, backend, cfg)
}

var reViperCrash = regexp.MustCompile(`None\.get|\b(?:java|scala)\.[\w.$]*(?:Exception|Error)\b|(?m)^\s*\[0\] Verification failed: |OutOfMemoryError`)

// viperAnswerCrashed reports whether Viper itself broke, so its answer says nothing about the program.
func viperAnswerCrashed(stdout, stderr string, code int) bool {
	return !viperBackendSucceeded(stdout, stderr, code) && reViperCrash.MatchString(stdout+"\n"+stderr)
}

// runViperBackend runs the solver and retries once when Viper itself crashed, which it does at random
// on a busy machine. crashed means the last run says nothing about the program.
func runViperBackend(path, backend string, cfg ViperConfig) (stdout, stderr string, code int, crashed bool, err error) {
	for try := 0; try < 2; try++ {
		stdout, stderr, code, err = viperExec(path, backend, cfg)
		// A run that is out of memory often also times out: it is still a crash.
		crashed = viperAnswerCrashed(stdout, stderr, code) &&
			(err == nil || strings.Contains(stdout+stderr, "OutOfMemoryError"))
		if crashed {
			err = nil
		}
		if !crashed {
			break
		}
	}
	return
}

func viperFailVerdict(d *Diagnostic) string {
	if d.ErrorCode == "E311_VIPER_CRASHED" {
		return "crashed"
	}
	return "failed"
}

func viperCacheKey(vprSrc, backend string, cfg ViperConfig) string {
	h := sha256.New()
	fmt.Fprintf(h, "v3\nsolver=%s\nbackend=%s\noverflow=%t\nvacuity=%t\nstrict_ai=%t\nautofold=%t\nimg=%s\njar=%s\n",
		viperSolverIdentity(cfg), backend, cfg.CheckOverflow, cfg.Vacuity, cfg.StrictAI, cfg.AutoFold, cfg.SiliconImage, cfg.LocalJar)
	h.Write([]byte(vprSrc))
	return hex.EncodeToString(h.Sum(nil))
}

// viperSolverIdentity changes whenever the local solver file does.
func viperSolverIdentity(cfg ViperConfig) string {
	jar := findViperLocalJar(cfg.LocalJar)
	st, err := os.Stat(jar)
	if jar == "" || err != nil {
		return "none"
	}
	return fmt.Sprintf("%s:%d:%d", jar, st.Size(), st.ModTime().UnixNano())
}

func viperSolverTag(cfg ViperConfig) string {
	_, _, _, _, nativeCarbonOK := viperHasNativeCarbon(cfg)
	if !cfg.ForceDocker && (cfg.Local || cfg.Backend == "silicon" || ((cfg.Backend == "carbon" || cfg.Backend == "both") && nativeCarbonOK)) {
		if _, jar, _, ok := viperHasNativeSilicon(cfg); ok {
			if cfg.UseDaemon && strings.Contains(strings.ToLower(filepath.Base(jar)), "viperserver") {
				return "native-viperserver:" + filepath.Base(jar)
			}
			return "native-local:" + filepath.Base(jar)
		}
		if cfg.Local {
			if j := findViperLocalJar(cfg.LocalJar); j != "" {
				return "native-local:" + filepath.Base(j)
			}
			return "native-local"
		}
	}
	if cfg.Backend == "carbon" {
		if cfg.CarbonImage != "" {
			return cfg.CarbonImage
		}
		return defaultViperCarbonImage
	}
	if cfg.SiliconImage != "" {
		return cfg.SiliconImage
	}
	return defaultViperSiliconImage
}

func uniqueSorted(xs []string) []string {
	m := map[string]bool{}
	for _, x := range xs {
		if x != "" {
			m[x] = true
		}
	}
	return sortedFnNames(m)
}
