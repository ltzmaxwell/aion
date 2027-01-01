package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"aionc/internal/toolutil"
	"aionc/internal/viperrun"
)

// viperExecFn is the swappable execution seam for unit testing without Docker.
var viperExecFn = viperrun.ExecBackendReal

func init() {
	viperrun.ExecFn = func(path, backend string, cfg viperrun.Config) (string, string, int, error) {
		return viperExecFn(path, backend, cfg)
	}
}

// viperLeavesOut lists stops from checkKindTable that no Viper check models (SPEC §7.2).
var viperLeavesOut = checkKindMsgsFor(func(k CheckKindInfo) bool { return k.ViperLeftOut })

// viperModelsStop reports whether Viper checks for the stop with this message.
func viperModelsStop(msg string) bool {
	return !slices.ContainsFunc(viperLeavesOut, func(s string) bool { return strings.Contains(msg, s) })
}

// leanPremisesFor reads a `--lean-manifest` file for f. One written by `--export-lean` must match f
// and claim every premise checked; CheckedByLean is set only if Lean accepts it again in this run.
// Without Lean installed, or for a manifest from another tool, it stays false.
func leanPremisesFor(path string, f *File) (*ViperLeanInfo, error) {
	info, err := loadLeanPremiseManifest(path)
	if err != nil || info.Manifest() == nil {
		return info, err
	}
	text, err := info.Manifest().(*leanManifest).CheckedByLean(f)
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
		info.SetManifest(&doc)
	}
	return info, nil
}

// viperCrashDiag reports a check that ended without a verdict: not proven, and not a failed proof.
func viperCrashDiag(f *File, backend, out string) *Diagnostic {
	why := ""
	for _, ln := range strings.Split(out, "\n") {
		if viperrun.MatchesCrashLine(ln) {
			why = strings.TrimSpace(ln)
			break
		}
	}
	return &Diagnostic{ErrorCode: "E311_VIPER_CRASHED", File: f.Path, Span: Span{Line: 1, Col: 1},
		Message: fmt.Sprintf("viper (%s) gave no verdict: the solver crashed twice; run the check again (%s)", backend, why)}
}

// viperResolveCacheDir returns where Viper's results are remembered, or "" for nowhere.
func viperResolveCacheDir(filePath string, cfg ViperConfig) string {
	if cfg.CacheDir != "" {
		return cfg.CacheDir
	}
	root := resolveCacheRoot(filePath)
	if root == "" {
		return ""
	}
	return filepath.Join(root, "viper")
}

// pathInside reports whether dir is project or below it, following symbolic links where possible.
func pathInside(dir, project string) bool {
	return toolutil.PathInside(dir, project)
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

	// Automatic batching for large function selections (>15 for Silicon / native parallel Carbon,
	// >8 for legacy Docker Carbon so Boogie stays well within its memory envelope).
	maxBatch := 15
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
		batches := packBatchesPreservingSCCs(f, batchNames, maxBatch)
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
		for _, batch := range batches {
			subCfg := cfg
			subCfg.Mutate = false
			subCfg.StubOtherLocalFns = len(cfg.OnlyFns) == 0 && len(batches) > 1
			subCfg.OnlyFns = map[string]bool{}
			for _, nm := range batch {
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
				addLooked(aggInfo, subInfo)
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

// computeSCCs partitions names into deterministic strongly connected components over
// local call edges (walking bodies and contracts).
func computeSCCs(f *File, names []string) [][]string {
	inSet := make(map[string]bool, len(names))
	for _, nm := range names {
		inSet[nm] = true
	}
	adj := make(map[string][]string, len(names))
	for _, fn := range f.Funcs {
		if !inSet[fn.Name] {
			continue
		}
		edges := map[string]bool{}
		addCall := func(ce *CallExpr) {
			target := ce.Callee
			if rc, ok := f.ResolvedCalls[ce]; ok && rc != nil {
				target = rc.Name
			}
			if inSet[target] {
				edges[target] = true
			}
		}
		walkCalls(fn.Body, addCall)
		for _, ct := range fn.Contracts {
			if ct.Expr != nil {
				walkCalls([]Stmt{&ExprStmt{Expr: ct.Expr}}, addCall)
			}
		}
		adj[fn.Name] = sortedFnNames(edges)
	}
	sortedNames := append([]string(nil), names...)
	sort.Strings(sortedNames)
	idx := 0
	indexOf := map[string]int{}
	lowlink := map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	var sccs [][]string
	var strongConnect func(v string)
	strongConnect = func(v string) {
		idx++
		indexOf[v] = idx
		lowlink[v] = idx
		stack = append(stack, v)
		onStack[v] = true
		for _, w := range adj[v] {
			if indexOf[w] == 0 {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] && indexOf[w] < lowlink[v] {
				lowlink[v] = indexOf[w]
			}
		}
		if lowlink[v] == indexOf[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			sort.Strings(comp)
			sccs = append(sccs, comp)
		}
	}
	for _, nm := range sortedNames {
		if indexOf[nm] == 0 {
			strongConnect(nm)
		}
	}
	sort.Slice(sccs, func(i, j int) bool { return sccs[i][0] < sccs[j][0] })
	return sccs
}

// packBatchesPreservingSCCs groups target functions into deterministic batches of size <= maxBatch
// while keeping every strongly connected component (mutually recursive call cycle) intact inside a
// single batch so termination/decreases checks never see a cycle split across bodiless stubs.
func packBatchesPreservingSCCs(f *File, names []string, maxBatch int) [][]string {
	sccs := computeSCCs(f, names)
	var batches [][]string
	var cur []string
	for _, comp := range sccs {
		if len(cur) > 0 && len(cur)+len(comp) > maxBatch {
			batches = append(batches, cur)
			cur = nil
		}
		cur = append(cur, comp...)
		if len(cur) >= maxBatch {
			batches = append(batches, cur)
			cur = nil
		}
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}
	return batches
}

// vprInterfaceFingerprint hashes everything in vprSrc outside method `{ ... }` bodies
// (all domains, ADTs, fields, predicates, pure functions, method signatures/contracts,
// and inferred __aion_forget* stubs) so per-function incremental caches invalidate whenever
// any callee's explicit/body-derived contract or package-wide indirect effect changes.
func vprInterfaceFingerprint(vprSrc string) string {
	h := sha256.New()
	inMethod := false
	depth := 0
	for _, line := range strings.Split(vprSrc, "\n") {
		tr := strings.TrimSpace(line)
		if !inMethod {
			if strings.HasPrefix(tr, "method ") {
				inMethod = true
			}
			h.Write([]byte(line))
			h.Write([]byte{'\n'})
			continue
		}
		if depth == 0 {
			if tr == "{" {
				depth = 1
				continue
			}
			h.Write([]byte(line))
			h.Write([]byte{'\n'})
			if tr == "" {
				// Bodiless method stub ended cleanly.
				inMethod = false
			}
			continue
		}
		for i := 0; i < len(line); i++ {
			switch line[i] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		if depth <= 0 {
			depth = 0
			inMethod = false
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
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
			addLooked(info, subInfo)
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
		OnlyFns:           cfg.OnlyFns,
		ForVerify:         true,
		CheckOverflow:     cfg.CheckOverflow,
		AutoFold:          cfg.AutoFold,
		StubOtherLocalFns: cfg.StubOtherLocalFns,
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
				noteLooked(info, emitted)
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
	if cfg.Incremental && !f.Cfg().NoCache && !cfg.WantCounterexample && len(emitted.EmittedFns) > 0 {
		viperStore = openIncStore(f.Path)
		if viperStore != nil {
			dg := buildDefGraph(f)
			viperSalt := fmt.Sprintf("backend=%s|solver=%s|jar=%s|z3=%s|ovf=%t|vac=%t|sai=%t|af=%t|lean=%s|stub=%t|iface=%s",
				backend, viperSolverTag(cfg), fileFingerprint(findViperLocalJar(cfg.LocalJar)),
				fileFingerprint(findViperZ3(cfg.Z3Path)),
				cfg.CheckOverflow, cfg.Vacuity, cfg.StrictAI, cfg.AutoFold, cfg.LeanManifest,
				cfg.StubOtherLocalFns, vprInterfaceFingerprint(vprSrc))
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
				noteLooked(info, emitted)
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
				// Close dirtySet under strongly connected components so a newly formed
				// mutual-recursion cycle is never split between dirty bodies and cached stubs.
				for _, comp := range computeSCCs(f, allTargets) {
					hasDirty := false
					for _, nm := range comp {
						if dirtySet[nm] {
							hasDirty = true
							break
						}
					}
					if hasDirty {
						for _, nm := range comp {
							dirtySet[nm] = true
						}
					}
				}
				if len(dirtySet) < len(allTargets) {
					if subEmitted, serr := emitViperWithSourceMap(f, ViperEmitOptions{
						OnlyFns:           dirtySet,
						ForVerify:         true,
						CheckOverflow:     cfg.CheckOverflow,
						AutoFold:          cfg.AutoFold,
						StubOtherLocalFns: true,
					}); serr == nil && len(subEmitted.SkippedFns) == 0 {
						solveSrc = subEmitted.Source
						sm = subEmitted.SourceMap
					}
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
			msgs = append(msgs, sm.RewriteVprRefsInText(comb))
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
	noteLooked(info, emitted)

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
