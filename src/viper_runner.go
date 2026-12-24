package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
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

// ViperMethodTiming records per-method verification duration for `--viper-profile`.
type ViperMethodTiming struct {
	Func       string `json:"func"`
	DurationMs int64  `json:"duration_ms"`
	Cached     bool   `json:"cached,omitempty"`
	Status     string `json:"status"`
}

// ViperMutantOutcome records one single-site Aion AST mutant tested under `--viper-mutate`.
type ViperMutantOutcome struct {
	ID     string `json:"id"`
	Func   string `json:"func"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line"`
	Col    int    `json:"col,omitempty"`
	Kind   string `json:"kind"`
	Before string `json:"before"`
	After  string `json:"after"`
	Status string `json:"status"` // "killed", "survived", "timed_out", "invalid"
	Reason string `json:"reason,omitempty"`
}

// ViperMutateInfo summarizes a `--viper-mutate` spec-strength test run.
type ViperMutateInfo struct {
	Total     int                  `json:"total"`
	Evaluated int                  `json:"evaluated"` // killed + survived; the kill rate is over these
	Killed    int                  `json:"killed"`
	Survived  int                  `json:"survived"`
	TimedOut  int                  `json:"timed_out,omitempty"`
	Invalid   int                  `json:"invalid,omitempty"` // the changed program could not be checked at all
	KillRate  float64              `json:"kill_rate"`
	Outcomes  []ViperMutantOutcome `json:"outcomes,omitempty"`
}

// ViperLeanInfo records the Lean 4 premise manifest (`--lean-manifest`).
type ViperLeanInfo struct {
	ManifestPath string   `json:"manifest_path"`
	PremiseCount int      `json:"premise_count"`
	Premises     []string `json:"premises,omitempty"`
	// CheckedByLean is true only when Lean accepted the premises during the run that made this cert.
	CheckedByLean bool `json:"checked_by_lean"`

	manifest *leanManifest // set when `--export-lean` wrote the file
}

// ViperInfo records exact native Tier-2 Viper verification metadata inside Aion `.cert.json`.
type ViperInfo struct {
	Available     bool                `json:"available"`
	Backend       string              `json:"backend,omitempty"`
	ImageOrJar    string              `json:"image_or_jar,omitempty"`
	Z3Path        string              `json:"z3_path,omitempty"`
	Verdict       string              `json:"verdict,omitempty"`
	CheckOverflow bool                `json:"check_overflow,omitempty"`
	Vacuity       bool                `json:"vacuity,omitempty"`
	StrictAI      bool                `json:"strict_ai,omitempty"`
	AutoFold      bool                `json:"auto_fold,omitempty"`
	Incremental   bool                `json:"incremental,omitempty"`
	Isolated      bool                `json:"isolated,omitempty"`
	Covered       int                 `json:"covered,omitempty"`
	Dropped       int                 `json:"dropped,omitempty"`
	VprLines      int                 `json:"vpr_lines,omitempty"`
	VerifiedFns   []string            `json:"verified_fns,omitempty"`
	NotChecked    []string            `json:"not_checked_fns,omitempty"` // own functions Viper left out
	CachedFns     []string            `json:"cached_fns,omitempty"`
	Timings       []ViperMethodTiming `json:"timings,omitempty"`
	Diagnostics   []ViperMappedDiag   `json:"diagnostics,omitempty"`
	Mutation      *ViperMutateInfo    `json:"mutation,omitempty"`
	Lean          *ViperLeanInfo      `json:"lean,omitempty"`

	looked map[string][]ViperSourceLoc // in each verified function, the places Viper asserted
}

// viperLeavesOut lists stops from checkKindTable that no Viper check models (SPEC §7.2).
var viperLeavesOut = checkKindMsgsFor(func(k CheckKindInfo) bool { return k.ViperLeftOut })

// viperModelsStop reports whether Viper checks for the stop with this message.
func viperModelsStop(msg string) bool {
	return !slices.ContainsFunc(viperLeavesOut, func(s string) bool { return strings.Contains(msg, s) })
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

// leanPremisesFor reads a `--lean-manifest` file for f. One written by `--export-lean` must match f
// and claim every premise checked; CheckedByLean is set only if Lean accepts it again in this run.
// Without Lean installed, or for a manifest from another tool, it stays false.
func leanPremisesFor(path string, f *File) (*ViperLeanInfo, error) {
	info, err := loadLeanPremiseManifest(path)
	if err != nil || info.manifest == nil {
		return info, err
	}
	text, err := info.manifest.checkedByLean(f)
	if err != nil {
		return nil, fmt.Errorf("Lean manifest %s: %w", path, err)
	}
	if bin, _ := findLeanBinary(""); bin == "" {
		return info, nil
	}
	if err := leanRecheck(text); err != nil {
		return nil, fmt.Errorf("Lean manifest %s: Lean rejects the proofs it lists: %w", path, err)
	}
	info.CheckedByLean = true
	return info, nil
}

// loadLeanPremiseManifest only reads the file; leanPremisesFor decides whether it counts.
func loadLeanPremiseManifest(path string) (*ViperLeanInfo, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc leanManifest
	var keys struct {
		Premises []map[string]any `json:"premises"`
	}
	var top map[string]any
	for _, v := range []any{&doc, &keys, &top} {
		if err := json.Unmarshal(raw, v); err != nil {
			return nil, fmt.Errorf("invalid Lean manifest JSON: %w", err)
		}
	}
	ours := false
	for _, k := range []string{"source", "lean_file", "lean_sha256", "proved_count", "unchecked_count", "sorry_count", "skipped_count"} {
		_, has := top[k]
		ours = ours || has
	}
	for _, p := range keys.Premises {
		_, has := p["proof_status"]
		ours = ours || has
	}
	var names []string
	for _, p := range doc.Premises {
		nm := p.Name
		if p.LeanTheorem != "" {
			nm = nm + " (" + p.LeanTheorem + ")"
		}
		if nm != "" {
			names = append(names, nm)
		}
	}
	for _, ax := range doc.Axioms {
		if ax != "" {
			names = append(names, ax)
		}
	}
	sort.Strings(names)
	info := &ViperLeanInfo{ManifestPath: path, PremiseCount: len(names), Premises: names}
	if ours {
		info.manifest = &doc
	}
	return info, nil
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

// viperCrashDiag reports a check that ended without a verdict: not proven, and not a failed proof.
func viperCrashDiag(f *File, backend, out string) *Diagnostic {
	why := ""
	for _, ln := range strings.Split(out, "\n") {
		if reViperCrash.MatchString(ln) {
			why = strings.TrimSpace(ln)
			break
		}
	}
	return &Diagnostic{ErrorCode: "E311_VIPER_CRASHED", File: f.Path, Span: Span{Line: 1, Col: 1},
		Message: fmt.Sprintf("viper (%s) gave no verdict: the solver crashed twice; run the check again (%s)", backend, why)}
}

func viperFailVerdict(d *Diagnostic) string {
	if d.ErrorCode == "E311_VIPER_CRASHED" {
		return "crashed"
	}
	return "failed"
}

func viperCacheKey(vprSrc, backend string, cfg ViperConfig) string {
	h := sha256.New()
	fmt.Fprintf(h, "v2\nsolver=%s\nbackend=%s\noverflow=%t\nvacuity=%t\nstrict_ai=%t\nautofold=%t\nimg=%s\njar=%s\n",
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

// viperResolveCacheDir returns where results are remembered, or "" for nowhere. Results never live
// inside the project, because anyone who can supply project files could then supply "verified".
func viperResolveCacheDir(filePath string, cfg ViperConfig) string {
	if cfg.CacheDir != "" {
		return cfg.CacheDir
	}
	root := os.Getenv("AION_CACHE_DIR")
	if root == "" {
		uc, err := os.UserCacheDir()
		if err != nil || uc == "" {
			return ""
		}
		root = filepath.Join(uc, "aion")
	}
	if !filepath.IsAbs(root) {
		return "" // it would follow the current directory, often the project itself
	}
	dir := filepath.Join(root, "viper")
	if mod, ok := findAionMod(filePath); ok && pathInside(dir, mod.Root) {
		return ""
	}
	return dir
}

// pathInside reports whether dir is project or below it, following symbolic links where possible.
func pathInside(dir, project string) bool {
	real := func(p string) string {
		abs, err := filepath.Abs(p)
		if err != nil {
			return p
		}
		rest := ""
		for cur := abs; ; cur = filepath.Dir(cur) {
			if r, err := filepath.EvalSymlinks(cur); err == nil {
				return filepath.Join(r, rest)
			}
			if cur == filepath.Dir(cur) {
				return abs
			}
			rest = filepath.Join(filepath.Base(cur), rest)
		}
	}
	rel, err := filepath.Rel(real(project), real(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// runViperVerify runs Aion's standalone native Viper verification pipeline on `f`,
// supporting single-backend, dual-backend (`both`), batching (>24 fns), per-method isolation,
// profiling, incremental caching, vacuity probing, Strict-AI auditing, SARIF, Lean 4 manifests,
// and native AST mutation testing (`--viper-mutate`).
func runViperVerify(f *File, cfg ViperConfig) ([]Obligation, *ViperInfo, *ViperEmitResult, *Diagnostic) {
	obs, info, emitted, diag := runViperFns(f, cfg)
	if info != nil && len(cfg.OnlyFns) == 0 {
		info.NotChecked = nil
		for _, fn := range f.Funcs {
			if !fn.Imported && viperSkipsMain(f, fn) {
				info.NotChecked = append(info.NotChecked, fn.Name)
			}
		}
	}
	return obs, info, emitted, diag
}

func runViperFns(f *File, cfg ViperConfig) ([]Obligation, *ViperInfo, *ViperEmitResult, *Diagnostic) {
	if cfg.Backend == "" {
		cfg.Backend = "silicon"
	}
	if cfg.SiliconImage == "" {
		cfg.SiliconImage = defaultViperSiliconImage
	}
	if cfg.CarbonImage == "" {
		cfg.CarbonImage = defaultViperCarbonImage
	}

	// Dual-backend cross-check: Silicon first, then Carbon independently.
	if cfg.Backend == "both" {
		silCfg := cfg
		silCfg.Backend = "silicon"
		silCfg.Mutate = false
		obs1, info1, emit1, diag1 := runViperVerify(f, silCfg)
		if diag1 != nil {
			return nil, info1, emit1, diag1
		}
		carCfg := cfg
		carCfg.Backend = "carbon"
		carCfg.Warm = false
		carCfg.Mutate = false
		carCfg.SarifOut = ""
		if silCfg.Vacuity {
			// Silicon already verified non-vacuity of every precondition on the identical IVL unit.
			carCfg.Vacuity = false
		}
		obs2, info2, _, diag2 := runViperVerify(f, carCfg)
		if diag2 != nil {
			return nil, info2, emit1, diag2
		}
		if info1 != nil {
			info1.Backend = "silicon+carbon"
		}
		if cfg.Mutate {
			mutCfg := cfg
			mutCfg.Backend = "silicon"
			if mutInfo, mdiag := runViperMutate(f, mutCfg); mdiag != nil {
				return nil, info1, emit1, mdiag
			} else if info1 != nil {
				info1.Mutation = mutInfo
			}
		}
		return append(obs1, obs2...), info1, emit1, nil
	}

	var leanInfo *ViperLeanInfo
	if cfg.LeanManifest != "" {
		li, err := leanPremisesFor(cfg.LeanManifest, f)
		if err != nil {
			return nil, nil, nil, &Diagnostic{
				ErrorCode: "E311_VIPER_LEAN_MANIFEST",
				File:      f.Path,
				Span:      Span{Line: 1, Col: 1},
				Message:   err.Error(),
			}
		}
		leanInfo = li
	}

	// Per-method isolation or profiling mode: verify each target function independently!
	if cfg.Isolate || cfg.Profile {
		obs, info, emitRes, diag := runViperIsolated(f, cfg, leanInfo)
		if diag != nil {
			return nil, info, emitRes, diag
		}
		if cfg.Mutate {
			if mutInfo, mdiag := runViperMutate(f, cfg); mdiag != nil {
				return nil, info, emitRes, mdiag
			} else if info != nil {
				info.Mutation = mutInfo
			}
		}
		return obs, info, emitRes, nil
	}

	// Automatic batching for very large function selections (>48 for Silicon / native parallel Carbon,
	// >8 for legacy Docker Carbon so Boogie stays well within its memory envelope).
	maxBatch := 48
	if cfg.Backend == "carbon" {
		_, _, _, _, nativeCarbonOK := viperHasNativeCarbon(cfg)
		if cfg.ForceDocker || !nativeCarbonOK {
			maxBatch = 8
		}
	}
	var batchNames []string
	if len(cfg.OnlyFns) > 0 {
		batchNames = sortedFnNames(cfg.OnlyFns)
	} else {
		for _, fn := range f.Funcs {
			if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
				continue
			}
			if viperSkipsMain(f, fn) {
				continue
			}
			batchNames = append(batchNames, fn.Name)
		}
		sort.Strings(batchNames)
	}
	if len(batchNames) > maxBatch {
		allNames := batchNames
		var allObs []Obligation
		var allFns []string
		var allCached []string
		aggInfo := &ViperInfo{
			Available:     true,
			Backend:       cfg.Backend,
			ImageOrJar:    viperSolverTag(cfg),
			Z3Path:        findViperZ3(cfg.Z3Path),
			Verdict:       "verified",
			CheckOverflow: cfg.CheckOverflow,
			Vacuity:       cfg.Vacuity,
			StrictAI:      cfg.StrictAI,
			AutoFold:      cfg.AutoFold,
			Incremental:   cfg.Incremental,
			Lean:          leanInfo,
		}
		for start := 0; start < len(allNames); start += maxBatch {
			end := start + maxBatch
			if end > len(allNames) {
				end = len(allNames)
			}
			subCfg := cfg
			subCfg.Mutate = false
			subCfg.OnlyFns = map[string]bool{}
			for _, nm := range allNames[start:end] {
				subCfg.OnlyFns[nm] = true
			}
			subObs, subInfo, _, subDiag := runViperBatch(f, subCfg, leanInfo)
			if subDiag != nil {
				aggInfo.Verdict = viperFailVerdict(subDiag)
				if subInfo != nil {
					aggInfo.Diagnostics = subInfo.Diagnostics
				}
				return nil, aggInfo, nil, subDiag
			}
			allObs = append(allObs, subObs...)
			if subInfo != nil {
				aggInfo.VprLines += subInfo.VprLines
				aggInfo.addLooked(subInfo)
				allFns = append(allFns, subInfo.VerifiedFns...)
				allCached = append(allCached, subInfo.CachedFns...)
			}
		}
		seen := map[string]bool{}
		var dedupObs []Obligation
		for _, o := range allObs {
			if !seen[o.Fn] {
				seen[o.Fn] = true
				dedupObs = append(dedupObs, o)
			}
		}
		sort.Slice(dedupObs, func(i, j int) bool { return dedupObs[i].Fn < dedupObs[j].Fn })
		aggInfo.VerifiedFns = sortedFnNames(seen)
		aggInfo.Covered = len(aggInfo.VerifiedFns)
		aggInfo.CachedFns = uniqueSorted(allCached)
		if cfg.Mutate {
			if mutInfo, mdiag := runViperMutate(f, cfg); mdiag != nil {
				return nil, aggInfo, nil, mdiag
			} else {
				aggInfo.Mutation = mutInfo
			}
		}
		return dedupObs, aggInfo, nil, nil
	}

	obs, info, emitRes, diag := runViperBatch(f, cfg, leanInfo)
	if diag != nil {
		return nil, info, emitRes, diag
	}
	if cfg.Mutate {
		if mutInfo, mdiag := runViperMutate(f, cfg); mdiag != nil {
			return nil, info, emitRes, mdiag
		} else if info != nil {
			info.Mutation = mutInfo
		}
	}
	return obs, info, emitRes, nil
}

func runViperIsolated(f *File, cfg ViperConfig, leanInfo *ViperLeanInfo) ([]Obligation, *ViperInfo, *ViperEmitResult, *Diagnostic) {
	var targetFns []string
	if len(cfg.OnlyFns) > 0 {
		targetFns = sortedFnNames(cfg.OnlyFns)
	} else {
		for _, fn := range f.Funcs {
			if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
				continue
			}
			if viperSkipsMain(f, fn) {
				continue
			}
			targetFns = append(targetFns, fn.Name)
		}
	}
	info := &ViperInfo{
		Available:     true,
		Backend:       cfg.Backend,
		ImageOrJar:    viperSolverTag(cfg),
		Z3Path:        findViperZ3(cfg.Z3Path),
		Verdict:       "verified",
		CheckOverflow: cfg.CheckOverflow,
		Vacuity:       cfg.Vacuity,
		StrictAI:      cfg.StrictAI,
		AutoFold:      cfg.AutoFold,
		Incremental:   cfg.Incremental,
		Isolated:      true,
		Lean:          leanInfo,
	}
	var allObs []Obligation
	var allDiags []ViperMappedDiag
	var firstErrDiag *Diagnostic
	verifiedSet := map[string]bool{}
	cachedSet := map[string]bool{}

	for _, fnName := range targetFns {
		t0 := time.Now()
		subCfg := cfg
		subCfg.Isolate = false
		subCfg.Profile = false
		subCfg.Mutate = false
		subCfg.SarifOut = ""
		subCfg.OnlyFns = map[string]bool{fnName: true}

		subObs, subInfo, _, subDiag := runViperBatch(f, subCfg, leanInfo)
		elapsed := time.Since(t0).Milliseconds()
		isCached := subInfo != nil && len(subInfo.CachedFns) > 0
		if subDiag != nil {
			status := viperFailVerdict(subDiag)
			if info.Verdict != "failed" {
				info.Verdict = status
			}
			info.Timings = append(info.Timings, ViperMethodTiming{Func: fnName, DurationMs: elapsed, Cached: isCached, Status: status})
			if subInfo != nil {
				allDiags = append(allDiags, subInfo.Diagnostics...)
			}
			if firstErrDiag == nil || viperFailVerdict(firstErrDiag) == "crashed" && status == "failed" {
				firstErrDiag = subDiag
			}
			continue
		}
		info.Timings = append(info.Timings, ViperMethodTiming{Func: fnName, DurationMs: elapsed, Cached: isCached, Status: "verified"})
		if subInfo != nil {
			info.VprLines += subInfo.VprLines
			info.addLooked(subInfo)
			for _, c := range subInfo.CachedFns {
				cachedSet[c] = true
			}
		}
		verifiedSet[fnName] = true
		for _, o := range subObs {
			if o.Fn == fnName {
				allObs = append(allObs, o)
			}
		}
	}
	// Sort timings slowest-first for `--viper-profile`.
	sort.Slice(info.Timings, func(i, j int) bool {
		if info.Timings[i].DurationMs != info.Timings[j].DurationMs {
			return info.Timings[i].DurationMs > info.Timings[j].DurationMs
		}
		return info.Timings[i].Func < info.Timings[j].Func
	})
	info.VerifiedFns = sortedFnNames(verifiedSet)
	info.CachedFns = sortedFnNames(cachedSet)
	info.Covered = len(info.VerifiedFns)
	info.Diagnostics = allDiags
	if cfg.SarifOut != "" && info.Verdict != "crashed" { // an empty list would read as "all fine"
		_ = os.WriteFile(cfg.SarifOut, BuildViperSARIF(allDiags, f.Path), 0o644)
	}
	if firstErrDiag != nil {
		return nil, info, nil, firstErrDiag
	}
	// Re-emit full unit SourceMap for `--viper-opt` consumers when everything passed.
	fullEmit, _ := emitViperWithSourceMap(f, ViperEmitOptions{
		OnlyFns:       cfg.OnlyFns,
		ForVerify:     true,
		CheckOverflow: cfg.CheckOverflow,
		AutoFold:      cfg.AutoFold,
	})
	return allObs, info, fullEmit, nil
}

func runViperBatch(f *File, cfg ViperConfig, leanInfo *ViperLeanInfo) ([]Obligation, *ViperInfo, *ViperEmitResult, *Diagnostic) {
	backend := cfg.Backend
	if backend == "" {
		backend = "silicon"
	}
	emitted, err := emitViperWithSourceMap(f, ViperEmitOptions{
		OnlyFns:       cfg.OnlyFns,
		ForVerify:     true,
		CheckOverflow: cfg.CheckOverflow,
		AutoFold:      cfg.AutoFold,
	})
	if err != nil {
		return nil, &ViperInfo{Available: true, Backend: backend, Verdict: "lower_failed"}, nil, &Diagnostic{
			ErrorCode: "E311_VIPER_LOWER_FAILED",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   fmt.Sprintf("failed to lower Aion unit to Viper IVL: %v", err),
		}
	}
	vprSrc := emitted.Source
	sm := emitted.SourceMap
	vprLines := strings.Count(vprSrc, "\n") + 1

	info := &ViperInfo{
		Available:     true,
		Backend:       backend,
		ImageOrJar:    viperSolverTag(cfg),
		Z3Path:        findViperZ3(cfg.Z3Path),
		CheckOverflow: cfg.CheckOverflow,
		Vacuity:       cfg.Vacuity,
		StrictAI:      cfg.StrictAI,
		AutoFold:      cfg.AutoFold,
		Incremental:   cfg.Incremental,
		VprLines:      vprLines,
		Dropped:       len(emitted.SkippedFns),
		Lean:          leanInfo,
	}

	// Refuse silent drops (zero-shrinkage invariant!).
	if len(emitted.SkippedFns) > 0 {
		info.Verdict = "failed"
		first := emitted.SkippedFns[0]
		file := first.File
		if file == "" {
			file = f.Path
		}
		names := make([]string, 0, len(emitted.SkippedFns))
		for _, s := range emitted.SkippedFns {
			nm := s.Func
			if nm == "" {
				nm = "(declarations)"
			}
			names = append(names, fmt.Sprintf("%s: %s", nm, s.Reason))
		}
		return nil, info, emitted, &Diagnostic{
			ErrorCode: "E311_VIPER_DROPPED",
			File:      file,
			Span:      Span{Line: maxInt(1, first.Line), Col: maxInt(1, first.Col)},
			Message:   fmt.Sprintf("not verified by Viper, no faithful translation: %s", strings.Join(names, "; ")),
		}
	}

	// Strict-AI soundness gate: zero user assume/inhale in generated .vpr.
	if cfg.StrictAI {
		if sdiag := auditViperStrictAI(vprSrc); sdiag != nil {
			sdiag.File = f.Path
			info.Verdict = "failed"
			return nil, info, emitted, sdiag
		}
	}

	// Check content-addressed incremental cache before launching solver.
	cacheKey := ""
	cacheFile := ""
	if cacheDir := viperResolveCacheDir(f.Path, cfg); cfg.Incremental && cacheDir != "" {
		cacheKey = viperCacheKey(vprSrc, backend, cfg)
		cacheFile = filepath.Join(cacheDir, cacheKey+".json")
		if raw, err := os.ReadFile(cacheFile); err == nil {
			var cached struct {
				Verdict     string   `json:"verdict"`
				VerifiedFns []string `json:"verified_fns"`
			}
			if jerr := json.Unmarshal(raw, &cached); jerr == nil && cached.Verdict == "verified" &&
				slices.Equal(cached.VerifiedFns, uniqueSorted(emitted.EmittedFns)) {
				info.Verdict = "verified"
				info.VerifiedFns = cached.VerifiedFns
				info.CachedFns = cached.VerifiedFns
				info.Covered = len(cached.VerifiedFns)
				info.noteLooked(emitted)
				if cfg.SarifOut != "" {
					_ = os.WriteFile(cfg.SarifOut, BuildViperSARIF(nil, f.Path), 0o644)
				}
				return buildViperObligations(f, info.VerifiedFns, backend, cfg), info, emitted, nil
			}
		}
	}

	// M81: Definition-addressed per-function incremental Viper store.
	// When editing 1 function in a multi-function package, reuse cached verdicts for
	// unchanged functions and send ONLY dirty functions to Silicon/Carbon, while keeping
	// full `emitted` intact for `--viper-opt` (`mergeViperElisions`).
	var viperStore *IncStore
	var viperFnKeys map[string]string
	var viperCachedFns []string
	solveSrc := vprSrc
	if cfg.Incremental && !noCacheFlag && !cfg.WantCounterexample && len(emitted.EmittedFns) > 0 {
		viperStore = openIncStore(f.Path)
		if viperStore != nil {
			dg := buildDefGraph(f)
			viperSalt := fmt.Sprintf("backend=%s|solver=%s|z3=%s|ovf=%t|vac=%t|sai=%t|af=%t|lean=%s",
				backend, viperSolverTag(cfg), findViperZ3(cfg.Z3Path),
				cfg.CheckOverflow, cfg.Vacuity, cfg.StrictAI, cfg.AutoFold, cfg.LeanManifest)
			allTargets := uniqueSorted(emitted.EmittedFns)
			viperFnKeys = make(map[string]string, len(allTargets))
			var dirtyFns []string
			for _, fnName := range allTargets {
				k := dg.ViperKey(fnName, viperSalt)
				viperFnKeys[fnName] = k
				if _, hit := viperStore.LookupViper(k); hit {
					viperCachedFns = append(viperCachedFns, fnName)
				} else {
					dirtyFns = append(dirtyFns, fnName)
				}
			}
			if len(dirtyFns) == 0 {
				info.Verdict = "verified"
				info.VerifiedFns = allTargets
				info.CachedFns = allTargets
				info.Covered = len(allTargets)
				info.noteLooked(emitted)
				if cfg.SarifOut != "" {
					_ = os.WriteFile(cfg.SarifOut, BuildViperSARIF(nil, f.Path), 0o644)
				}
				return buildViperObligations(f, info.VerifiedFns, backend, cfg), info, emitted, nil
			}
			if len(viperCachedFns) > 0 && len(dirtyFns) < len(allTargets) {
				dirtySet := make(map[string]bool, len(dirtyFns))
				for _, nm := range dirtyFns {
					dirtySet[nm] = true
				}
				if subEmitted, serr := emitViperWithSourceMap(f, ViperEmitOptions{
					OnlyFns:       dirtySet,
					ForVerify:     true,
					CheckOverflow: cfg.CheckOverflow,
					AutoFold:      cfg.AutoFold,
				}); serr == nil && len(subEmitted.SkippedFns) == 0 {
					solveSrc = subEmitted.Source
					sm = subEmitted.SourceMap
				}
			}
		}
	}

	tmpDir, err := os.MkdirTemp("", "aion-viper-*")
	if err != nil {
		return nil, info, emitted, &Diagnostic{ErrorCode: "E311_VIPER_IO", File: f.Path, Span: Span{Line: 1, Col: 1}, Message: err.Error()}
	}
	if !cfg.KeepTemp {
		defer os.RemoveAll(tmpDir)
	}
	vprPath := filepath.Join(tmpDir, "unit.vpr")
	if err := os.WriteFile(vprPath, []byte(solveSrc), 0o644); err != nil {
		return nil, info, emitted, &Diagnostic{ErrorCode: "E311_VIPER_IO", File: f.Path, Span: Span{Line: 1, Col: 1}, Message: err.Error()}
	}

	stdout, stderr, exitCode, crashed, runErr := runViperBackend(vprPath, backend, cfg)
	if runErr != nil && exitCode == 127 {
		info.Available = false
		info.Verdict = "unavailable"
		return nil, info, emitted, &Diagnostic{
			ErrorCode: "E311_VIPER_UNAVAILABLE",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   runErr.Error(),
		}
	}

	if crashed {
		// Real failures listed beside a crash still count, but not when memory ran out.
		out := stdout + "\n" + stderr
		if strings.Contains(out, "OutOfMemoryError") || !viperProofFailed(sm.ParseSiliconCarbonErrors(out, f.Path)) {
			info.Verdict = "crashed"
			return nil, info, emitted, viperCrashDiag(f, backend, out)
		}
	}

	if runErr != nil || !viperBackendSucceeded(stdout, stderr, exitCode) {
		info.Verdict = "failed"
		comb := strings.TrimSpace(stdout + "\n" + stderr)
		mapped := sm.ParseSiliconCarbonErrors(comb, f.Path)
		// On-demand counterexample pass: primary verification runs without `--counterexample=variables`
		// so Z3 4.13/4.16 never OOMs constructing models for valid recursive `Seq` proofs.
		// When a genuine verification failure occurs without counterexample info, do a targeted
		// counterexample pass to attach concrete variable assignments.
		if runErr == nil && backend == "silicon" && !cfg.WantCounterexample &&
			len(mapped) > 0 && len(mapped[0].Counterexample) == 0 &&
			!strings.Contains(comb, "out of memory") && !strings.Contains(comb, "prover crashed") {
			cexCfg := cfg
			cexCfg.WantCounterexample = true
			if cOut, cErr, cCode, cRunErr := viperExec(vprPath, backend, cexCfg); cRunErr == nil && !viperBackendSucceeded(cOut, cErr, cCode) {
				cComb := strings.TrimSpace(cOut + "\n" + cErr)
				if cMapped := sm.ParseSiliconCarbonErrors(cComb, f.Path); len(cMapped) > 0 && len(cMapped[0].Counterexample) > 0 {
					mapped = cMapped
				}
			}
		}
		noteDisputes(f, sm, mapped)
		info.Diagnostics = mapped
		if cfg.SarifOut != "" {
			_ = os.WriteFile(cfg.SarifOut, BuildViperSARIF(mapped, f.Path), 0o644)
		}
		diagFile := f.Path
		diagSpan := Span{Line: 1, Col: 1}
		var diagCex map[string]any
		diagHint := ""
		var msgs []string
		if len(mapped) > 0 {
			diagFile = mapped[0].File
			diagSpan = Span{Line: mapped[0].Line, Col: mapped[0].Col, EndCol: mapped[0].EndCol}
			diagCex = mapped[0].Counterexample
			diagHint = mapped[0].Hint
			for _, d := range mapped {
				m := d.Message
				if d.Func != "" {
					m = d.Func + ": " + m
				}
				msgs = append(msgs, m)
			}
		} else {
			if runErr != nil {
				if comb != "" {
					comb = comb + " (" + runErr.Error() + ")"
				} else {
					comb = runErr.Error()
				}
			}
			if comb == "" {
				comb = "the solver gave no result"
			}
			msgs = append(msgs, sm.rewriteVprRefsInText(comb))
		}
		return nil, info, emitted, &Diagnostic{
			ErrorCode:      "E311_VIPER_FAILED",
			File:           diagFile,
			Span:           diagSpan,
			Message:        "viper (" + backend + ") verification failed: " + strings.Join(msgs, "; "),
			Counterexample: diagCex,
			SuggestedEdit:  diagHint,
		}
	}

	// Vacuity probe: verify that every method's `requires` preconditions are satisfiable (not contradictory).
	if cfg.Vacuity {
		probeSrc, probeToFn, probeAssertLine := buildViperVacuityProbe(vprSrc)
		if len(probeToFn) > 0 {
			probePath := filepath.Join(tmpDir, "vacuity.vpr")
			probeFailed := func(err error) *Diagnostic {
				info.Verdict = "failed"
				return &Diagnostic{ErrorCode: "E311_VIPER_FAILED", File: f.Path, Span: Span{Line: 1, Col: 1},
					Message: fmt.Sprintf("viper (%s) could not check that the preconditions can be met: %v", backend, err)}
			}
			if err := os.WriteFile(probePath, []byte(probeSrc), 0o644); err != nil {
				return nil, info, emitted, probeFailed(err)
			}
			vacCfg := cfg
			vacCfg.WantCounterexample = false
			pOut, pErr, pCode, crashed, pRunErr := runViperBackend(probePath, backend, vacCfg)
			if crashed {
				info.Verdict = "crashed"
				return nil, info, emitted, viperCrashDiag(f, backend, pOut+"\n"+pErr)
			}
			if pRunErr != nil {
				return nil, info, emitted, probeFailed(pRunErr)
			}
			pComb := pOut + "\n" + pErr
			var vacuousFns []string
			for pName, vprFn := range probeToFn {
				// Probe MUST fail `assert false` at its exact probe line or by probe method name.
				// If Silicon/Carbon reports 0 errors or does not flag this specific probe, its precondition is vacuous!
				aLine := probeAssertLine[pName]
				lineMatched := aLine > 0 && (strings.Contains(pComb, fmt.Sprintf("@%d.", aLine)) ||
					strings.Contains(pComb, fmt.Sprintf("(%d,", aLine)) ||
					strings.Contains(pComb, fmt.Sprintf(":%d:", aLine)) ||
					strings.Contains(pComb, fmt.Sprintf("line %d", aLine)))
				// Fallback when there is only a single probe and solver emitted generic `Assertion false might not hold` without line info.
				singleGeneric := len(probeToFn) == 1 && strings.Contains(pComb, "Assertion false might not hold")
				if viperBackendSucceeded(pOut, pErr, pCode) || (!strings.Contains(pComb, pName) && !lineMatched && !singleGeneric) {
					aionFn := vprFn
					if orig, ok := sm.VprFnToAion[vprFn]; ok {
						aionFn = orig
					}
					vacuousFns = append(vacuousFns, aionFn)
				}
			}
			if len(vacuousFns) > 0 {
				sort.Strings(vacuousFns)
				info.Verdict = "vacuous"
				vFn := vacuousFns[0]
				vLoc := ViperSourceLoc{File: f.Path, Line: 1, Col: 1, Func: vFn}
				if hdr, ok := sm.FnHeader[vFn]; ok {
					vLoc = hdr
				}
				for _, loc := range sm.ByFunc[vFn] {
					if loc.Kind == "requires" {
						vLoc = loc
						break
					}
				}
				vDiag := ViperMappedDiag{
					Kind:     "vacuity",
					Category: "vacuity",
					Rule:     "aion-viper/vacuous-precondition",
					File:     vLoc.File,
					Line:     vLoc.Line,
					Col:      maxInt(1, vLoc.Col),
					Func:     vFn,
					Message:  fmt.Sprintf("vacuous precondition in %q: `requires` clauses are contradictory (`assert false` proved reachable)", vFn),
					Hint:     "fix contradictory `requires` clauses so at least one valid input satisfies the precondition",
				}
				info.Diagnostics = []ViperMappedDiag{vDiag}
				if cfg.SarifOut != "" {
					_ = os.WriteFile(cfg.SarifOut, BuildViperSARIF(info.Diagnostics, f.Path), 0o644)
				}
				return nil, info, emitted, &Diagnostic{
					ErrorCode:     "E311_VIPER_VACUOUS",
					File:          vDiag.File,
					Span:          Span{Line: vDiag.Line, Col: vDiag.Col},
					Message:       vDiag.Message,
					SuggestedEdit: vDiag.Hint,
				}
			}
		}
	}

	verifiedFns := uniqueSorted(emitted.EmittedFns)
	info.Verdict = "verified"
	info.VerifiedFns = verifiedFns
	if len(viperCachedFns) > 0 {
		info.CachedFns = uniqueSorted(viperCachedFns)
	}
	info.Covered = len(verifiedFns)
	info.noteLooked(emitted)

	if cfg.SarifOut != "" {
		_ = os.WriteFile(cfg.SarifOut, BuildViperSARIF(nil, f.Path), 0o644)
	}
	if cfg.Incremental && cacheFile != "" {
		_ = os.MkdirAll(filepath.Dir(cacheFile), 0o700)
		b, _ := json.Marshal(map[string]any{
			"verdict":      "verified",
			"verified_fns": verifiedFns,
			"cache_key":    cacheKey,
		})
		_ = writeFileAtomic(cacheFile, b, 0o600)
	}
	if viperStore != nil && len(viperFnKeys) > 0 {
		for _, fnName := range verifiedFns {
			if k := viperFnKeys[fnName]; k != "" {
				viperStore.PutViper(k, &CachedViperEntry{
					Fn:      fnName,
					Backend: backend,
					Verdict: "verified",
				})
			}
		}
	}

	return buildViperObligations(f, verifiedFns, backend, cfg), info, emitted, nil
}

func buildViperObligations(f *File, verifiedFns []string, backend string, cfg ViperConfig) []Obligation {
	fnByName := map[string]*FnDecl{}
	for _, fn := range f.Funcs {
		fnByName[fn.Name] = fn
	}
	solverTag := "viper-" + backend
	var obs []Obligation
	for _, fnName := range verifiedFns {
		line, col := 1, 1
		if fn := fnByName[fnName]; fn != nil {
			line = fn.Span.Line
			col = fn.Span.Col
		}
		tags := []string{"viper=" + backend}
		if cfg.CheckOverflow {
			tags = append(tags, "overflow=checked")
		}
		if cfg.Vacuity {
			tags = append(tags, "vacuity=ok")
		}
		if cfg.StrictAI {
			tags = append(tags, "strict_ai=true")
		}
		obs = append(obs, Obligation{
			Fn:      fnName,
			Kind:    "viper",
			Line:    line,
			Col:     col,
			Formula: strings.Join(tags, ", "),
			Status:  "proven",
			Solver:  solverTag,
		})
	}
	return obs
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
