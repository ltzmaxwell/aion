package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// GnoproveConfig controls Tier-2 formal verification via ltzmaxwell/gnoprove (Viper/Silicon + Carbon + Z3).
type GnoproveConfig struct {
	Enabled       bool
	BinPath       string
	Backend       string // "silicon" (default), "carbon", or "both" (dual-backend cross-check)
	OnlyFns       map[string]bool
	CheckOverflow bool
	Vacuity       bool
	StrictAI      bool
	Warm          bool
	Local         bool
	AutoFold      bool
	AutoFrame     bool
	Incremental   bool
	Isolate       bool
	Mutate        bool
	MutateLimit   int
	SarifOut      string
	CertOut       string
	KeepTemp      bool
}

// GnoproveMutateInfo summarizes a gnoprove -mutate spec-strength test run.
type GnoproveMutateInfo struct {
	Total     int     `json:"total"`
	Evaluated int     `json:"evaluated"`
	Killed    int     `json:"killed"`
	Survived  int     `json:"survived"`
	Refused   int     `json:"refused,omitempty"`
	TimedOut  int     `json:"timed_out,omitempty"`
	KillRate  float64 `json:"kill_rate"`
}

// GnoproveInfo records exact Tier-2 verification metadata inside Aion certificates.
type GnoproveInfo struct {
	Available     bool                `json:"available"`
	BinPath       string              `json:"bin_path,omitempty"`
	Version       string              `json:"version,omitempty"`
	Backend       string              `json:"backend,omitempty"`
	Verdict       string              `json:"verdict,omitempty"`
	CheckOverflow bool                `json:"check_overflow,omitempty"`
	Vacuity       bool                `json:"vacuity,omitempty"`
	StrictAI      bool                `json:"strict_ai,omitempty"`
	AutoFold      bool                `json:"auto_fold,omitempty"`
	AutoFrame     bool                `json:"auto_frame,omitempty"`
	Covered       int                 `json:"covered,omitempty"`
	Dropped       int                 `json:"dropped,omitempty"`
	VprLines      int                 `json:"vpr_lines,omitempty"`
	VerifiedFns   []string            `json:"verified_fns,omitempty"`
	Mutation      *GnoproveMutateInfo `json:"mutation,omitempty"`
}

type gnoproveJSONDiag struct {
	Kind    string `json:"kind"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	Func    string `json:"func"`
	Message string `json:"message"`
	Cex     string `json:"counterexample"`
}

type gnoproveJSONReport struct {
	Version     string             `json:"version"`
	Input       string             `json:"input"`
	Verdict     string             `json:"verdict"`
	Covered     int                `json:"covered"`
	Dropped     int                `json:"dropped"`
	VprPath     string             `json:"vpr_path"`
	VprLines    int                `json:"vpr_lines"`
	StrictAI    bool               `json:"strict_ai"`
	Diagnostics []gnoproveJSONDiag `json:"diagnostics"`
}

func findGnoproveBinary(explicit string) string {
	if explicit != "" {
		if _, err := os.Stat(explicit); err == nil {
			return explicit
		}
		return ""
	}
	if env := os.Getenv("AION_GNOPROVE"); env != "" {
		if _, err := os.Stat(env); err == nil {
			return env
		}
	}
	if p, err := exec.LookPath("gnoprove"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		cands := []string{
			filepath.Join(home, "workbench", "gemini_gno", "gnoprove", "gnoprove"),
			filepath.Join(home, "go", "bin", "gnoprove"),
		}
		for _, c := range cands {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
		}
	}
	return ""
}

// buildAionLocMap parses `// @aion-loc <file>:<line>` markers in emitted Gno so
// diagnostics from gnoprove/Silicon map back to the originating `.ao` file and line.
func buildAionLocMap(gnoSrc string) map[int]struct {
	file string
	line int
} {
	locByFnLine := map[int]struct {
		file string
		line int
	}{}
	lines := strings.Split(gnoSrc, "\n")
	var curFile string
	var curLine int
	for idx, ln := range lines {
		lineNo := idx + 1
		tr := strings.TrimSpace(ln)
		if strings.HasPrefix(tr, "// aion-loc: ") {
			spec := strings.TrimSpace(strings.TrimPrefix(tr, "// aion-loc: "))
			if sep := strings.LastIndex(spec, ":"); sep > 0 {
				if n, err := strconv.Atoi(spec[sep+1:]); err == nil {
					curFile = spec[:sep]
					curLine = n
				}
			}
			continue
		}
		if curFile != "" {
			locByFnLine[lineNo] = struct {
				file string
				line int
			}{file: curFile, line: curLine}
		}
	}
	return locByFnLine
}

// runGnoproveVerify lowers selected (or all) functions of `f` to gnoprove-annotated Gno,
// runs Silicon/Carbon (or both) + Z3 with `-check-overflow -vacuity -strict-ai -counterexample`,
// and returns verified Obligations + GnoproveInfo (or a Diagnostic on refusal/failure).
// Large function sets (>24 functions) are automatically verified in deterministic batches
// so the warm Silicon JVM stays fast and bounded in memory.
func runGnoproveVerify(f *File, cfg GnoproveConfig) ([]Obligation, *GnoproveInfo, *Diagnostic) {
	// Dual-backend cross-check: run Silicon first, then Carbon independently.
	if cfg.Backend == "both" {
		silCfg := cfg
		silCfg.Backend = "silicon"
		silCfg.Mutate = false
		obs1, info1, diag1 := runGnoproveVerify(f, silCfg)
		if diag1 != nil {
			return nil, info1, diag1
		}
		carCfg := cfg
		carCfg.Backend = "carbon"
		carCfg.Warm = false // Carbon runs in its own container image
		carCfg.Mutate = false
		carCfg.SarifOut = ""
		carCfg.CertOut = ""
		obs2, info2, diag2 := runGnoproveVerify(f, carCfg)
		if diag2 != nil {
			return nil, info2, diag2
		}
		if info1 != nil {
			info1.Backend = "silicon+carbon"
		}
		if cfg.Mutate {
			mutCfg := cfg
			mutCfg.Backend = "silicon"
			if mutInfo, mdiag := runGnoproveMutate(f, mutCfg); mdiag != nil {
				return nil, info1, mdiag
			} else if info1 != nil {
				info1.Mutation = mutInfo
			}
		}
		return append(obs1, obs2...), info1, nil
	}

	const maxBatch = 24
	if len(cfg.OnlyFns) > maxBatch {
		allNames := sortedFnNames(cfg.OnlyFns)
		var allObs []Obligation
		var allFns []string
		aggInfo := &GnoproveInfo{
			Available:     true,
			Backend:       cfg.Backend,
			Verdict:       "verified",
			CheckOverflow: cfg.CheckOverflow,
			Vacuity:       cfg.Vacuity,
			StrictAI:      cfg.StrictAI,
			AutoFold:      cfg.AutoFold,
			AutoFrame:     cfg.AutoFrame,
		}
		if aggInfo.Backend == "" {
			aggInfo.Backend = "silicon"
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
			subObs, subInfo, subDiag := runGnoproveBatch(f, subCfg)
			if subInfo != nil {
				aggInfo.BinPath = subInfo.BinPath
				aggInfo.Version = subInfo.Version
				aggInfo.Available = subInfo.Available
			}
			if subDiag != nil {
				aggInfo.Verdict = "failed"
				return nil, aggInfo, subDiag
			}
			allObs = append(allObs, subObs...)
			if subInfo != nil {
				aggInfo.Covered += subInfo.Covered
				aggInfo.Dropped += subInfo.Dropped
				aggInfo.VprLines += subInfo.VprLines
				allFns = append(allFns, subInfo.VerifiedFns...)
			}
		}
		// Deduplicate transitive helpers that may appear across batches.
		seenFn := map[string]bool{}
		var dedupObs []Obligation
		for _, o := range allObs {
			if !seenFn[o.Fn] {
				seenFn[o.Fn] = true
				dedupObs = append(dedupObs, o)
			}
		}
		dedupFns := sortedFnNames(seenFn)
		aggInfo.Covered = len(dedupFns)
		aggInfo.VerifiedFns = dedupFns
		if cfg.Mutate {
			if mutInfo, mdiag := runGnoproveMutate(f, cfg); mdiag != nil {
				return nil, aggInfo, mdiag
			} else {
				aggInfo.Mutation = mutInfo
			}
		}
		return dedupObs, aggInfo, nil
	}
	obs, info, diag := runGnoproveBatch(f, cfg)
	if diag != nil {
		return nil, info, diag
	}
	if cfg.Mutate {
		if mutInfo, mdiag := runGnoproveMutate(f, cfg); mdiag != nil {
			return nil, info, mdiag
		} else if info != nil {
			info.Mutation = mutInfo
		}
	}
	return obs, info, nil
}

func gnoproveEnv() []string {
	curPath := os.Getenv("PATH")
	extraPath := "/usr/local/bin:/opt/homebrew/bin"
	if curPath != "" {
		extraPath = extraPath + ":" + curPath
	}
	env := os.Environ()
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + extraPath
			return env
		}
	}
	return append(env, "PATH="+extraPath)
}

// runGnoproveDoctor delegates `aionc gnoprove-doctor` directly to `gnoprove -doctor`.
func runGnoproveDoctor(explicitBin string) int {
	bin := findGnoproveBinary(explicitBin)
	if bin == "" {
		fmt.Fprintln(os.Stderr, "gnoprove binary not found (set AION_GNOPROVE, pass --gnoprove-bin, or install gnoprove in PATH)")
		return 1
	}
	cmd := exec.Command(bin, "-doctor")
	cmd.Env = gnoproveEnv()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// runGnoproveMutate invokes gnoprove's built-in `-mutate -output-json` spec-strength tester.
func runGnoproveMutate(f *File, cfg GnoproveConfig) (*GnoproveMutateInfo, *Diagnostic) {
	bin := findGnoproveBinary(cfg.BinPath)
	if bin == "" {
		return nil, &Diagnostic{
			ErrorCode: "E310_GNOPROVE_UNAVAILABLE",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   "gnoprove binary not found for -mutate",
		}
	}
	gnoSrc, err := emitGnoWithOptions(f, GnoEmitOptions{
		OnlyFns:   cfg.OnlyFns,
		ForVerify: true,
	})
	if err != nil {
		return nil, &Diagnostic{
			ErrorCode: "E310_GNOPROVE_LOWER_FAILED",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   fmt.Sprintf("failed to lower Aion unit for gnoprove -mutate: %v", err),
		}
	}
	tmpDir, err := os.MkdirTemp("", "aion-gnoprove-mut-*")
	if err != nil {
		return nil, &Diagnostic{ErrorCode: "E310_GNOPROVE_IO", File: f.Path, Span: Span{Line: 1, Col: 1}, Message: err.Error()}
	}
	if !cfg.KeepTemp {
		defer os.RemoveAll(tmpDir)
	}
	gnoPath := filepath.Join(tmpDir, "unit.gno")
	if err := os.WriteFile(gnoPath, []byte(gnoSrc), 0o644); err != nil {
		return nil, &Diagnostic{ErrorCode: "E310_GNOPROVE_IO", File: f.Path, Span: Span{Line: 1, Col: 1}, Message: err.Error()}
	}
	cmdArgs := []string{"-mutate", "-output-json"}
	if cfg.Warm {
		cmdArgs = append(cmdArgs, "-warm")
	}
	if cfg.Local {
		cmdArgs = append(cmdArgs, "-local")
	}
	if cfg.CheckOverflow {
		cmdArgs = append(cmdArgs, "-check-overflow")
	}
	if cfg.Vacuity {
		cmdArgs = append(cmdArgs, "-vacuity")
	}
	if cfg.StrictAI {
		cmdArgs = append(cmdArgs, "-strict-ai")
	}
	if cfg.AutoFold {
		cmdArgs = append(cmdArgs, "-auto-fold")
	}
	if cfg.MutateLimit > 0 {
		cmdArgs = append(cmdArgs, "-mutate-limit", strconv.Itoa(cfg.MutateLimit))
	}
	cmdArgs = append(cmdArgs, gnoPath)

	cmd := exec.Command(bin, cmdArgs...)
	cmd.Env = gnoproveEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	_ = cmd.Run()

	outStr := stdout.String()
	jsonStart := strings.Index(outStr, "{")
	if jsonStart < 0 {
		return nil, &Diagnostic{
			ErrorCode: "E310_GNOPROVE_MUTATE_FAILED",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   "gnoprove -mutate produced no JSON report: " + strings.TrimSpace(stderr.String()+"\n"+outStr),
		}
	}
	var rep GnoproveMutateInfo
	if jerr := json.Unmarshal([]byte(outStr[jsonStart:]), &rep); jerr != nil {
		return nil, &Diagnostic{
			ErrorCode: "E310_GNOPROVE_MUTATE_FAILED",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   "failed to parse gnoprove -mutate JSON: " + jerr.Error(),
		}
	}
	return &rep, nil
}

func runGnoproveBatch(f *File, cfg GnoproveConfig) ([]Obligation, *GnoproveInfo, *Diagnostic) {
	bin := findGnoproveBinary(cfg.BinPath)
	if bin == "" {
		return nil, &GnoproveInfo{Available: false}, &Diagnostic{
			ErrorCode: "E310_GNOPROVE_UNAVAILABLE",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   "gnoprove binary not found (set AION_GNOPROVE, pass --gnoprove-bin, or install gnoprove in PATH)",
		}
	}
	backend := cfg.Backend
	if backend == "" {
		backend = "silicon"
	}

	gnoSrc, err := emitGnoWithOptions(f, GnoEmitOptions{
		OnlyFns:   cfg.OnlyFns,
		ForVerify: true,
	})
	if err != nil {
		return nil, &GnoproveInfo{Available: true, BinPath: bin, Backend: backend}, &Diagnostic{
			ErrorCode: "E310_GNOPROVE_LOWER_FAILED",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   fmt.Sprintf("failed to lower Aion unit to gnoprove: %v", err),
		}
	}

	tmpDir, err := os.MkdirTemp("", "aion-gnoprove-*")
	if err != nil {
		return nil, nil, &Diagnostic{
			ErrorCode: "E310_GNOPROVE_IO",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   err.Error(),
		}
	}
	if !cfg.KeepTemp {
		defer os.RemoveAll(tmpDir)
	}
	gnoPath := filepath.Join(tmpDir, "unit.gno")
	vprPath := filepath.Join(tmpDir, "unit.vpr")
	if err := os.WriteFile(gnoPath, []byte(gnoSrc), 0o644); err != nil {
		return nil, nil, &Diagnostic{
			ErrorCode: "E310_GNOPROVE_IO",
			File:      f.Path,
			Span:      Span{Line: 1, Col: 1},
			Message:   err.Error(),
		}
	}

	cmdArgs := []string{"-verify", "-backend", backend, "-counterexample", "-output-json", "-o", vprPath}
	if cfg.Warm {
		cmdArgs = append(cmdArgs, "-warm")
	}
	if cfg.Local {
		cmdArgs = append(cmdArgs, "-local")
	}
	if cfg.CheckOverflow {
		cmdArgs = append(cmdArgs, "-check-overflow")
	}
	if cfg.Vacuity {
		cmdArgs = append(cmdArgs, "-vacuity")
	}
	if cfg.StrictAI {
		cmdArgs = append(cmdArgs, "-strict-ai")
	}
	if cfg.AutoFold {
		cmdArgs = append(cmdArgs, "-auto-fold")
	}
	if cfg.AutoFrame {
		cmdArgs = append(cmdArgs, "-auto-frame")
	}
	if cfg.Incremental {
		cmdArgs = append(cmdArgs, "-incremental")
	}
	if cfg.Isolate {
		cmdArgs = append(cmdArgs, "-isolate-methods")
	}
	if cfg.CertOut != "" {
		cmdArgs = append(cmdArgs, "-cert", cfg.CertOut)
	}
	cmdArgs = append(cmdArgs, gnoPath)

	cmd := exec.Command(bin, cmdArgs...)
	cmd.Env = gnoproveEnv()

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	// Self-heal if the persistent warm Silicon JVM container ran out of heap or exited mid-batch:
	// restart the warm container once and retry cleanly.
	if cfg.Warm && (strings.Contains(stdout.String()+stderr.String(), "the backend reported nothing to read") ||
		strings.Contains(stdout.String()+stderr.String(), ": EOF")) {
		stopCmd := exec.Command(bin, "-warm-stop")
		stopCmd.Env = gnoproveEnv()
		_ = stopCmd.Run()
		stdout.Reset()
		stderr.Reset()
		retryCmd := exec.Command(bin, cmdArgs...)
		retryCmd.Env = gnoproveEnv()
		retryCmd.Stdout = &stdout
		retryCmd.Stderr = &stderr
		runErr = retryCmd.Run()
	}

	// Extract JSON block from stdout (gnoprove may print vacuity notices before JSON).
	outStr := stdout.String()
	jsonStart := strings.Index(outStr, "{")
	var rep gnoproveJSONReport
	parsedJSON := false
	if jsonStart >= 0 {
		if jerr := json.Unmarshal([]byte(outStr[jsonStart:]), &rep); jerr == nil && rep.Verdict != "" {
			parsedJSON = true
		}
	}

	locMap := buildAionLocMap(gnoSrc)
	info := &GnoproveInfo{
		Available:     true,
		BinPath:       bin,
		Version:       rep.Version,
		Backend:       backend,
		Verdict:       rep.Verdict,
		CheckOverflow: cfg.CheckOverflow,
		Vacuity:       cfg.Vacuity,
		StrictAI:      cfg.StrictAI,
		AutoFold:      cfg.AutoFold,
		AutoFrame:     cfg.AutoFrame,
		Covered:       rep.Covered,
		Dropped:       rep.Dropped,
		VprLines:      rep.VprLines,
	}

	// Optional SARIF 2.1.0 export via gnoprove -sarif.
	if cfg.SarifOut != "" {
		sarifArgs := []string{"-verify", "-backend", backend, "-sarif"}
		if cfg.Warm {
			sarifArgs = append(sarifArgs, "-warm")
		}
		if cfg.CheckOverflow {
			sarifArgs = append(sarifArgs, "-check-overflow")
		}
		if cfg.Vacuity {
			sarifArgs = append(sarifArgs, "-vacuity")
		}
		if cfg.StrictAI {
			sarifArgs = append(sarifArgs, "-strict-ai")
		}
		if cfg.AutoFold {
			sarifArgs = append(sarifArgs, "-auto-fold")
		}
		sarifArgs = append(sarifArgs, gnoPath)
		scmd := exec.Command(bin, sarifArgs...)
		scmd.Env = gnoproveEnv()
		if sb, _ := scmd.Output(); len(sb) > 0 {
			_ = os.WriteFile(cfg.SarifOut, sb, 0o644)
		}
	}

	if runErr != nil || !parsedJSON || rep.Verdict != "verified" || rep.Dropped > 0 {
		diagFile := f.Path
		diagLine := 1
		var msgs []string
		if parsedJSON && len(rep.Diagnostics) > 0 {
			for i, d := range rep.Diagnostics {
				if i == 0 {
					if loc, ok := locMap[d.Line]; ok {
						diagFile = loc.file
						diagLine = loc.line
					}
				}
				m := d.Message
				if d.Func != "" {
					m = d.Func + ": " + m
				}
				if d.Cex != "" {
					m = m + " [counterexample: " + d.Cex + "]"
				}
				msgs = append(msgs, m)
			}
		} else {
			comb := strings.TrimSpace(stderr.String() + "\n" + outStr)
			if comb == "" && runErr != nil {
				comb = runErr.Error()
			}
			// Try to locate `unit.gno:<line>` in raw output to map back to .ao line.
			reLine := regexp.MustCompile(`unit\.gno:(\d+)`)
			if m := reLine.FindStringSubmatch(comb); len(m) == 2 {
				if n, err := strconv.Atoi(m[1]); err == nil {
					if loc, ok := locMap[n]; ok {
						diagFile = loc.file
						diagLine = loc.line
					}
				}
			}
			msgs = append(msgs, comb)
		}
		if parsedJSON && rep.Dropped > 0 && len(msgs) == 0 {
			msgs = append(msgs, fmt.Sprintf("gnoprove dropped %d function(s) (verdict=%s)", rep.Dropped, rep.Verdict))
		}
		return nil, info, &Diagnostic{
			ErrorCode: "E310_GNOPROVE_FAILED",
			File:      diagFile,
			Span:      Span{Line: diagLine, Col: 1},
			Message:   "gnoprove (" + backend + ") verification failed: " + strings.Join(msgs, "; "),
		}
	}

	// Collect verified function names from emitted Gno declarations.
	reFn := regexp.MustCompile(`(?m)^func (?:\([^)]+\) )?([A-Za-z_][A-Za-z0-9_]*)\(`)
	var verifiedFns []string
	fnSeen := map[string]bool{}
	for _, m := range reFn.FindAllStringSubmatch(gnoSrc, -1) {
		if len(m) == 2 && !fnSeen[m[1]] {
			fnSeen[m[1]] = true
			verifiedFns = append(verifiedFns, m[1])
		}
	}
	sort.Strings(verifiedFns)
	info.VerifiedFns = verifiedFns

	solverTag := "gnoprove-" + backend
	fnByName := map[string]*FnDecl{}
	for _, fn := range f.Funcs {
		fnByName[fn.Name] = fn
	}

	var gpObs []Obligation
	for _, fnName := range verifiedFns {
		line := 1
		col := 1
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
		gpObs = append(gpObs, Obligation{
			Fn:      fnName,
			Kind:    "gnoprove",
			Line:    line,
			Col:     col,
			Formula: strings.Join(tags, ", "),
			Status:  "proven",
			Solver:  solverTag,
		})
	}
	return gpObs, info, nil
}
