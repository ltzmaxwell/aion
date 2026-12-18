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

	// BackendExplicit: the user named Backend, so verify-cert must not take the cert's instead.
	BackendExplicit bool
}

// GnoproveMutantOutcome records one single-site mutant mapped back to its `.ao` location.
type GnoproveMutantOutcome struct {
	ID      string `json:"id"`
	Func    string `json:"func"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line"`
	Col     int    `json:"col,omitempty"`
	GnoLine int    `json:"gno_line,omitempty"`
	Kind    string `json:"kind"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
}

// GnoproveMutateInfo summarizes a gnoprove -mutate spec-strength test run.
type GnoproveMutateInfo struct {
	Total     int                     `json:"total"`
	Evaluated int                     `json:"evaluated"`
	Killed    int                     `json:"killed"`
	Survived  int                     `json:"survived"`
	Refused   int                     `json:"refused,omitempty"`
	TimedOut  int                     `json:"timed_out,omitempty"`
	KillRate  float64                 `json:"kill_rate"`
	Outcomes  []GnoproveMutantOutcome `json:"outcomes,omitempty"`
}

// GnoproveMappedDiag is a gnoprove diagnostic remapped to exact `.ao` coordinates.
type GnoproveMappedDiag struct {
	Kind      string   `json:"kind"`
	Category  string   `json:"category,omitempty"`
	Rule      string   `json:"rule,omitempty"`
	File      string   `json:"file"`
	Line      int      `json:"line"`
	Col       int      `json:"col"`
	EndCol    int      `json:"end_col,omitempty"`
	Func      string   `json:"func,omitempty"`
	Message   string   `json:"message"`
	Where     string   `json:"where,omitempty"`
	Hint      string   `json:"hint,omitempty"`
	Trace     []string `json:"trace,omitempty"`
}

// GnoproveInfo records exact Tier-2 verification metadata inside Aion certificates.
type GnoproveInfo struct {
	Available     bool                 `json:"available"`
	BinPath       string               `json:"bin_path,omitempty"`
	Version       string               `json:"version,omitempty"`
	Backend       string               `json:"backend,omitempty"`
	Verdict       string               `json:"verdict,omitempty"`
	CheckOverflow bool                 `json:"check_overflow,omitempty"`
	Vacuity       bool                 `json:"vacuity,omitempty"`
	StrictAI      bool                 `json:"strict_ai,omitempty"`
	AutoFold      bool                 `json:"auto_fold,omitempty"`
	AutoFrame     bool                 `json:"auto_frame,omitempty"`
	Covered       int                  `json:"covered,omitempty"`
	Dropped       int                  `json:"dropped,omitempty"`
	VprLines      int                  `json:"vpr_lines,omitempty"`
	VerifiedFns   []string             `json:"verified_fns,omitempty"`
	Diagnostics   []GnoproveMappedDiag `json:"diagnostics,omitempty"`
	Mutation      *GnoproveMutateInfo  `json:"mutation,omitempty"`
}

type gnoproveJSONDiag struct {
	Kind      string   `json:"kind"`
	Category  string   `json:"category,omitempty"`
	Rule      string   `json:"rule,omitempty"`
	File      string   `json:"file"`
	Line      int      `json:"line"`
	Col       int      `json:"col"`
	Func      string   `json:"func"`
	Message   string   `json:"message"`
	Generated string   `json:"generated,omitempty"`
	Hint      string   `json:"hint,omitempty"`
	Where     string   `json:"where,omitempty"`
	Cex       string   `json:"counterexample,omitempty"`
	Trace     []string `json:"trace,omitempty"`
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
	emitted, err := emitGnoWithSourceMap(f, GnoEmitOptions{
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
	gnoSrc := emitted.Source
	sm := emitted.SourceMap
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
	// Remap every mutant outcome from temporary `.gno` lines back to exact `.ao` file/line/col.
	for i := range rep.Outcomes {
		gnoLine := rep.Outcomes[i].Line
		rep.Outcomes[i].GnoLine = gnoLine
		if loc, ok := sm.LookupLine(gnoLine); ok {
			rep.Outcomes[i].File = loc.File
			rep.Outcomes[i].Line = loc.Line
			rep.Outcomes[i].Col = loc.Col
		} else {
			rep.Outcomes[i].File = f.Path
		}
		if rep.Outcomes[i].Reason != "" {
			rep.Outcomes[i].Reason = sm.rewriteGnoRefsInText(rep.Outcomes[i].Reason)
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

	emitted, err := emitGnoWithSourceMap(f, GnoEmitOptions{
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
	gnoSrc := emitted.Source
	sm := emitted.SourceMap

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
		strings.Contains(stdout.String()+stderr.String(), "start warm silicon container") ||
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

	// Optional SARIF 2.1.0 export via gnoprove -sarif, remapped to exact `.ao` source spans.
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
			sb = remapSARIFToAion(sb, sm, f.Path)
			_ = os.WriteFile(cfg.SarifOut, sb, 0o644)
		}
	}

	if runErr != nil || !parsedJSON || rep.Verdict != "verified" || rep.Dropped > 0 {
		diagFile := f.Path
		diagSpan := Span{Line: 1, Col: 1}
		var diagCex map[string]any
		diagHint := ""
		var msgs []string
		if parsedJSON && len(rep.Diagnostics) > 0 {
			for i, d := range rep.Diagnostics {
				loc := sm.ResolveDiagnostic(d, f.Path)
				where := d.Where
				if where == "" {
					where = d.Cex
				}
				hint := adaptHintToAion(d.Hint)
				msgClean := sm.rewriteGnoRefsInText(d.Message)
				var mappedTrace []string
				for _, tr := range d.Trace {
					mappedTrace = append(mappedTrace, sm.rewriteGnoRefsInText(tr))
				}
				info.Diagnostics = append(info.Diagnostics, GnoproveMappedDiag{
					Kind:     d.Kind,
					Category: d.Category,
					Rule:     d.Rule,
					File:     loc.File,
					Line:     loc.Line,
					Col:      loc.Col,
					EndCol:   loc.EndCol,
					Func:     d.Func,
					Message:  msgClean,
					Where:    where,
					Hint:     hint,
					Trace:    mappedTrace,
				})
				if i == 0 {
					if loc.File != "" {
						diagFile = loc.File
					}
					if loc.Line > 0 {
						col := loc.Col
						if col <= 0 {
							col = 1
						}
						diagSpan = Span{Line: loc.Line, Col: col, EndCol: loc.EndCol}
					}
					diagCex = parseGnoproveCounterexample(where)
					diagHint = hint
				}
				m := msgClean
				if d.Func != "" {
					m = d.Func + ": " + m
				}
				if where != "" {
					m = m + " [counterexample: " + where + "]"
				}
				msgs = append(msgs, m)
			}
		} else {
			comb := strings.TrimSpace(stderr.String() + "\n" + outStr)
			if comb == "" && runErr != nil {
				comb = runErr.Error()
			}
			// Locate `unit.gno:<line>` in raw output to map back to exact `.ao` span.
			reLine := regexp.MustCompile(`unit\.gno:(\d+)`)
			if m := reLine.FindStringSubmatch(comb); len(m) == 2 {
				if n, err := strconv.Atoi(m[1]); err == nil {
					if loc, ok := sm.LookupLine(n); ok {
						diagFile = loc.File
						col := loc.Col
						if col <= 0 {
							col = 1
						}
						diagSpan = Span{Line: loc.Line, Col: col, EndCol: loc.EndCol}
					}
				}
			}
			msgs = append(msgs, sm.rewriteGnoRefsInText(comb))
		}
		if parsedJSON && rep.Dropped > 0 && len(msgs) == 0 {
			msgs = append(msgs, fmt.Sprintf("gnoprove dropped %d function(s) (verdict=%s)", rep.Dropped, rep.Verdict))
		}
		return nil, info, &Diagnostic{
			ErrorCode:      "E310_GNOPROVE_FAILED",
			File:           diagFile,
			Span:           diagSpan,
			Message:        "gnoprove (" + backend + ") verification failed: " + strings.Join(msgs, "; "),
			Counterexample: diagCex,
			SuggestedEdit:  diagHint,
		}
	}

	verifiedFns := gnoDeclaredFns(gnoSrc)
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

var gnoFnDeclRe = regexp.MustCompile(`(?m)^func (?:\([^)]+\) )?([A-Za-z_][A-Za-z0-9_]*)\(`)

// gnoDeclaredFns lists, sorted, the functions declared in emitted Gno: what a gnoprove run verifies.
func gnoDeclaredFns(gnoSrc string) []string {
	var fns []string
	seen := map[string]bool{}
	for _, m := range gnoFnDeclRe.FindAllStringSubmatch(gnoSrc, -1) {
		if len(m) == 2 && !seen[m[1]] {
			seen[m[1]] = true
			fns = append(fns, m[1])
		}
	}
	sort.Strings(fns)
	return fns
}
