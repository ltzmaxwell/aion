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

// GnoproveConfig controls Tier-2 formal verification via ltzmaxwell/gnoprove (Viper/Silicon + Z3).
type GnoproveConfig struct {
	Enabled       bool
	BinPath       string
	Backend       string // "silicon" (default) or "carbon"
	OnlyFns       map[string]bool
	CheckOverflow bool
	Vacuity       bool
	StrictAI      bool
	Warm          bool
	KeepTemp      bool
}

// GnoproveInfo records exact Tier-2 verification metadata inside Aion certificates.
type GnoproveInfo struct {
	Available     bool     `json:"available"`
	BinPath       string   `json:"bin_path,omitempty"`
	Version       string   `json:"version,omitempty"`
	Backend       string   `json:"backend,omitempty"`
	Verdict       string   `json:"verdict,omitempty"`
	CheckOverflow bool     `json:"check_overflow,omitempty"`
	Vacuity       bool     `json:"vacuity,omitempty"`
	StrictAI      bool     `json:"strict_ai,omitempty"`
	Covered       int      `json:"covered,omitempty"`
	Dropped       int      `json:"dropped,omitempty"`
	VprLines      int      `json:"vpr_lines,omitempty"`
	VerifiedFns   []string `json:"verified_fns,omitempty"`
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
// runs Silicon/Carbon + Z3 with `-check-overflow -vacuity -strict-ai -counterexample`,
// and returns verified Obligations + GnoproveInfo (or a Diagnostic on refusal/failure).
// Large function sets (>24 functions) are automatically verified in deterministic batches
// so the warm Silicon JVM stays fast and bounded in memory.
func runGnoproveVerify(f *File, cfg GnoproveConfig) ([]Obligation, *GnoproveInfo, *Diagnostic) {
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
		return dedupObs, aggInfo, nil
	}
	return runGnoproveBatch(f, cfg)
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
	if cfg.CheckOverflow {
		cmdArgs = append(cmdArgs, "-check-overflow")
	}
	if cfg.Vacuity {
		cmdArgs = append(cmdArgs, "-vacuity")
	}
	if cfg.StrictAI {
		cmdArgs = append(cmdArgs, "-strict-ai")
	}
	cmdArgs = append(cmdArgs, gnoPath)

	cmd := exec.Command(bin, cmdArgs...)
	// Ensure Docker / Homebrew binaries are discoverable even from minimal PATH shells.
	curPath := os.Getenv("PATH")
	extraPath := "/usr/local/bin:/opt/homebrew/bin"
	if curPath != "" {
		extraPath = extraPath + ":" + curPath
	}
	env := os.Environ()
	updatedPath := false
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + extraPath
			updatedPath = true
			break
		}
	}
	if !updatedPath {
		env = append(env, "PATH="+extraPath)
	}
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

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
		Covered:       rep.Covered,
		Dropped:       rep.Dropped,
		VprLines:      rep.VprLines,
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
