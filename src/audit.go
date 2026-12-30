package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// AuditOpts configures `aionc audit`.
type AuditOpts struct {
	JSON               bool
	StrictCaps         bool
	Viper              bool
	ViperIncremental   bool
	NoViperDaemon      bool
	RequireProven      bool
	RequireTerminating bool
	ForbidExtern       string   // "" | "non-std" | "all"
	ForbidCaps         []string // forbidden capability tokens (e.g. "Net", "OS")
}

// AuditReport is the deterministic, machine-auditable security, capability, FFI,
// and proof summary emitted by `aionc audit`.
type AuditReport struct {
	SchemaVersion    int                `json:"schema_version"`
	CompilerVersion  string             `json:"compiler_version"`
	Prover           string             `json:"prover"`
	Package          string             `json:"package"`
	Target           string             `json:"target"`
	SourceHash       string             `json:"source_hash"`
	Flags            []string           `json:"flags"`
	Files            []string           `json:"files"`
	Capabilities     AuditCapSummary    `json:"capabilities"`
	Externs          []AuditExternEntry `json:"externs"`
	TrustedRuntimes  []string           `json:"trusted_runtimes,omitempty"`
	Exports          []AuditExportEntry `json:"exports,omitempty"`
	Secrets          []AuditSecretEntry `json:"secrets"`
	Derives          []AuditDeriveEntry `json:"derives"`
	Proof            AuditProofSummary  `json:"proof"`
	Elisions         ProofElisionStats  `json:"elisions"`
	TrustedLibraries []string           `json:"trusted_libraries,omitempty"`
	Advisories       []string           `json:"advisories,omitempty"`
	PolicyViolations []string           `json:"policy_violations"`
	Pass             bool               `json:"pass"`
}

type AuditCapSummary struct {
	Declared        []string           `json:"declared"`
	Reachable       []string           `json:"reachable"`
	AmbientEffects  []string           `json:"ambient_effects"`
	UnresolvedCalls []string           `json:"unresolved_calls"`
	Complete        bool               `json:"complete"`
	ByFunction      []AuditFnCapDetail `json:"by_function"`
}

type AuditFnCapDetail struct {
	Fn              string   `json:"fn"`
	DirectCaps      []string `json:"direct_caps"`
	ReachableCaps   []string `json:"reachable_caps"`
	AmbientEffects  []string `json:"ambient_effects"`
	UnresolvedCalls []string `json:"unresolved_calls"`
}

type AuditExternEntry struct {
	Name   string `json:"name"`
	ABI    string `json:"abi"`
	Origin string `json:"origin"` // "user" | "dep" | "std"
	File   string `json:"file"`
	Line   int    `json:"line"`
}

type AuditExportEntry struct {
	Name     string `json:"name"`
	ABI      string `json:"abi"`
	MayAbort bool   `json:"may_abort"`
	File     string `json:"file"`
	Line     int    `json:"line"`
}

type AuditSecretEntry struct {
	Kind string `json:"kind"` // "param" | "field" | "var" | "declassify"
	Name string `json:"name"`
	File string `json:"file"`
	Line int    `json:"line"`
}

type AuditDeriveEntry struct {
	TypeName  string   `json:"type_name"`
	Traits    []string `json:"traits"`
	Generated []string `json:"generated"`
	File      string   `json:"file"`
	Line      int      `json:"line"`
}

type AuditProofSummary struct {
	Status           string   `json:"status"` // "proven" | "no_obligations" | "tier2_pending" | "partial"
	ObligationsTotal int      `json:"obligations_total"`
	Builtin          int      `json:"builtin"`
	Z3               int      `json:"z3"`
	Viper            int      `json:"viper"`
	Unknown          int      `json:"unknown"`
	Tier2Pending     int      `json:"tier2_pending"`
	AlwaysEnds       []string `json:"always_ends"`
	NotShownToEnd    []string `json:"not_shown_to_end"`
	AssumedContracts []string `json:"assumed_contracts"`
}

func runAuditCLI(args []string) int {
	var opts AuditOpts
	target := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			opts.JSON = true
		case a == "--strict-caps":
			opts.StrictCaps = true
		case a == "--viper":
			opts.Viper = true
		case a == "--viper-incremental":
			opts.ViperIncremental = true
		case a == "--no-viper-daemon":
			opts.NoViperDaemon = true
		case a == "--require-proven":
			opts.RequireProven = true
		case a == "--require-terminating":
			opts.RequireTerminating = true
		case a == "--forbid-extern":
			opts.ForbidExtern = "non-std"
		case a == "--forbid-extern=all":
			opts.ForbidExtern = "all"
		case a == "--forbid-extern=non-std":
			opts.ForbidExtern = "non-std"
		case a == "--forbid-caps":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "aionc audit: --forbid-caps requires a comma-separated capability list")
				return 2
			}
			i++
			for _, part := range strings.Split(args[i], ",") {
				p := strings.TrimSpace(part)
				if p != "" {
					opts.ForbidCaps = append(opts.ForbidCaps, p)
				}
			}
		case strings.HasPrefix(a, "--forbid-caps="):
			val := strings.TrimPrefix(a, "--forbid-caps=")
			for _, part := range strings.Split(val, ",") {
				p := strings.TrimSpace(part)
				if p != "" {
					opts.ForbidCaps = append(opts.ForbidCaps, p)
				}
			}
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "aionc audit: unknown option %q\n", a)
			return 2
		default:
			if target != "" {
				fmt.Fprintf(os.Stderr, "aionc audit: unexpected extra target %q\n", a)
				return 2
			}
			target = a
		}
	}
	if target == "" {
		fmt.Fprintln(os.Stderr, "usage: aionc audit [--json] [--strict-caps] [--viper] [--require-proven] [--require-terminating] [--forbid-extern[=all]] [--forbid-caps <csv>] <file.ao|pkgdir>")
		return 2
	}
	for _, c := range opts.ForbidCaps {
		if !isCapType(c) {
			fmt.Fprintf(os.Stderr, "aionc audit: unknown capability %q in --forbid-caps (expected one of OS,Dir,Net,Clock,Rand,Spawn,IO,GPU,Exec)\n", c)
			return 2
		}
	}

	rep, code, errMsg := runAudit(target, opts)
	if rep == nil {
		if opts.JSON {
			b, _ := json.MarshalIndent(map[string]any{"pass": false, "error": errMsg}, "", "  ")
			fmt.Println(string(b))
		} else {
			fmt.Fprintln(os.Stderr, errMsg)
		}
		return code
	}
	if opts.JSON {
		b, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Print(formatAuditReportText(rep))
	}
	return code
}

func auditRelPath(baseDir, p string) string {
	if p == "" {
		return ""
	}
	absBase, err1 := filepath.Abs(baseDir)
	absP, err2 := filepath.Abs(p)
	if err1 == nil && err2 == nil {
		if rel, err := filepath.Rel(absBase, absP); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(filepath.Base(p))
}

func auditOriginForFile(filePath, targetDir string, imported bool) string {
	if !imported {
		return "user"
	}
	if _, ok := canonicalStdlibRel(filePath); ok {
		return "std"
	}
	if absF, err1 := filepath.Abs(filePath); err1 == nil {
		if absT, err2 := filepath.Abs(targetDir); err2 == nil {
			if rel, err := filepath.Rel(absT, absF); err == nil && !strings.HasPrefix(rel, "..") {
				return "user"
			}
		}
	}
	return "dep"
}

func runAudit(target string, opts AuditOpts) (*AuditReport, int, string) {
	info, statErr := os.Stat(target)
	if statErr != nil {
		return nil, 2, fmt.Sprintf("aionc audit: %v", statErr)
	}
	baseDir := target
	if !info.IsDir() {
		baseDir = filepath.Dir(target)
	}

	var vpCfg *ViperConfig
	if opts.Viper {
		cfg := defaultViperConfig()
		cfg.Enabled = true
		cfg.Incremental = opts.ViperIncremental
		if opts.NoViperDaemon {
			cfg.UseDaemon = false
		}
		vpCfg = &cfg
	}

	depCerts, cleanup, depDiag, depErr := autoProveDepsWithCacheEx(target, nil, resolveCacheRoot(target), vpCfg)
	if cleanup != nil {
		defer cleanup()
	}
	if depErr != nil {
		return nil, 2, fmt.Sprintf("aionc audit: dependency error: %v", depErr)
	}
	if depDiag != nil {
		return nil, 2, fmt.Sprintf("aionc audit: %s", depDiag.WithSourceNames().Message)
	}

	u, loadDiag, loadErr := loadUnit(target, depCerts)
	if loadErr != nil {
		return nil, 2, fmt.Sprintf("aionc audit: %v", loadErr)
	}
	if loadDiag != nil {
		return nil, 2, fmt.Sprintf("aionc audit: %s", loadDiag.WithSourceNames().Message)
	}

	f := u.File
	// Snapshot pre-lowering AST metadata (derives, secrets, externs, files) before checkAndLowerEx
	// expands @derive into functions so we can accurately report user derives & generated symbols.
	deriveEntries := collectAuditDerives(f, baseDir)
	secretEntries := collectAuditSecrets(f, baseDir)
	externEntries := collectAuditExterns(f, baseDir)
	exportEntries := collectAuditExports(f, baseDir)
	auditedFiles := collectAuditFiles(f, baseDir)

	// Always check with strictCaps=false first so we can still collect the full audit report
	// even when --strict-caps finds a policy violation.
	if cd := checkAndLowerEx(f, false); cd != nil {
		return nil, 2, fmt.Sprintf("aionc audit: %s", cd.WithSourceNames().Message)
	}

	// Separately evaluate --strict-caps on a clean load so strict-caps violations become policy violations.
	var strictCapsViolation string
	if opts.StrictCaps {
		uStrict, d1, e1 := loadUnit(target, depCerts)
		if e1 != nil {
			return nil, 2, fmt.Sprintf("aionc audit: strict-caps reload failed: %v", e1)
		}
		if d1 != nil {
			return nil, 2, fmt.Sprintf("aionc audit: strict-caps reload failed: %s", d1.WithSourceNames().Message)
		}
		if sd := checkAndLowerEx(uStrict.File, true); sd != nil {
			strictCapsViolation = fmt.Sprintf("strict-caps: [%s] %s", sd.ErrorCode, sd.WithSourceNames().Message)
		}
	}

	// Tier-1 prover + check elision analysis (exact same pass as `build`).
	obs, _, proveDiag := proveFileCtxWithCache(context.Background(), f, nil, true)
	if proveDiag != nil {
		return nil, 2, fmt.Sprintf("aionc audit: prover failed: %s", proveDiag.WithSourceNames().Message)
	}

	// Optional Tier-2 Viper Silicon verification (canonical discharge path matching `check --viper`).
	viperCount := 0
	viperDropped := 0
	viperVerified := false
	if opts.Viper {
		vObs, vInfo, vEmit, vDiag := runViperVerify(f, *vpCfg)
		if vDiag != nil {
			return nil, 2, fmt.Sprintf("aionc audit: viper failed: %s", vDiag.WithSourceNames().Message)
		}
		if vInfo == nil || !vInfo.Available {
			return nil, 2, "aionc audit: viper requested (--viper) but Viper solver is unavailable"
		}
		viperDropped = vInfo.Dropped
		viperVerified = vInfo.Verdict == "verified" && vInfo.Dropped == 0
		if vInfo.Verdict == "verified" && len(vInfo.VerifiedFns) > 0 {
			obs = applyTier2Discharge(obs, vInfo.VerifiedFns, "viper-"+vInfo.Backend, vObs)
			dischargeNopanic(f, obs, vEmit, vInfo)
			if vEmit != nil {
				mergeViperElisions(f, vEmit, vInfo)
			}
		} else {
			obs = append(obs, vObs...)
		}
		viperCount = len(vObs)
		if vInfo.Covered > viperCount {
			viperCount = vInfo.Covered
		}
	}

	// Match exact `build` check-elision stats (run genC in-memory when `main` exists, matching `check --report-elided`).
	var elisions ProofElisionStats
	if f.Elisions != nil {
		elisions = f.Elisions.SummaryStats()
		if _, ok := funcMapHasMain(f); ok {
			if _, err := genC(f); err == nil {
				elisions = f.Elisions.Stats
			}
		}
	}

	// Termination analysis (non-imported audited functions).
	alwaysEndsAll, notShownAll := endsOf(f)
	userFnSet := map[string]bool{}
	for _, fn := range f.Funcs {
		if !fn.Imported && !fn.Derived && fn.ExternABI == "" && len(fn.Body) > 0 {
			userFnSet[fn.Name] = true
		}
	}
	alwaysEnds := []string{}
	for _, nm := range alwaysEndsAll {
		if userFnSet[nm] {
			alwaysEnds = append(alwaysEnds, nm)
		}
	}
	sort.Strings(alwaysEnds)
	notShown := []string{}
	for _, nr := range notShownAll {
		if userFnSet[nr.Fn] {
			notShown = append(notShown, fmt.Sprintf("%s (line %d: %s)", nr.Fn, nr.Line, nr.Why))
		}
	}
	sort.Strings(notShown)

	// Proof summary (honest status: 0 obligations => "no_obligations", never "proven").
	builtinCnt, z3Cnt, viperDischargedCnt, unknownCnt, pendingCnt := 0, 0, 0, 0, 0
	for _, ob := range obs {
		switch ob.Status {
		case "proven":
			switch {
			case ob.Solver == "z3":
				z3Cnt++
			case strings.HasPrefix(ob.Solver, "viper-"):
				viperDischargedCnt++
			default:
				builtinCnt++
			}
		case "tier2_pending":
			pendingCnt++
		default:
			unknownCnt++
		}
	}
	if viperDischargedCnt > viperCount {
		viperCount = viperDischargedCnt
	}
	if opts.Viper && viperVerified && viperCount > 0 {
		pendingCnt = 0
	}
	proofStatus := "proven"
	if len(obs) == 0 && viperCount == 0 {
		proofStatus = "no_obligations"
	} else if unknownCnt > 0 || viperDropped > 0 {
		proofStatus = "partial"
	} else if pendingCnt > 0 {
		proofStatus = "tier2_pending"
	}

	assumedContracts := collectAssumedContracts(f)
	capSummary := collectAuditCapabilities(f)
	var trustedRuntimes []string
	if fileUsesSqlite(f) {
		trustedRuntimes = append(trustedRuntimes, "sqlite3 (std/sqlite): trusted native C engine (not formally proven); capability-isolated via in-memory/Dir snapshots or Dir-confined VFS and sqlite3_set_authorizer")
	}

	// Compute deterministic combined source_hash over unit hash + sorted dep hashes.
	h := sha256.New()
	fmt.Fprintf(h, "unit:%s\n", u.FileHash)
	depSorted := append([]Dep{}, u.Deps...)
	sort.Slice(depSorted, func(i, j int) bool { return depSorted[i].Package < depSorted[j].Package })
	for _, d := range depSorted {
		fmt.Fprintf(h, "dep:%s:%s\n", d.Package, d.CertHash)
	}
	sourceHash := hex.EncodeToString(h.Sum(nil))

	// Active flags recorded deterministically.
	flags := []string{}
	if opts.StrictCaps {
		flags = append(flags, "--strict-caps")
	}
	if opts.Viper {
		flags = append(flags, "--viper")
	}
	if opts.RequireProven {
		flags = append(flags, "--require-proven")
	}
	if opts.RequireTerminating {
		flags = append(flags, "--require-terminating")
	}
	if opts.ForbidExtern != "" {
		flags = append(flags, "--forbid-extern="+opts.ForbidExtern)
	}
	if len(opts.ForbidCaps) > 0 {
		fc := append([]string{}, opts.ForbidCaps...)
		sort.Strings(fc)
		flags = append(flags, "--forbid-caps="+strings.Join(fc, ","))
	}

	// Evaluate policy flags (never suppress report output on policy violation).
	violations := []string{}
	if strictCapsViolation != "" {
		violations = append(violations, strictCapsViolation)
	}
	if opts.RequireProven && proofStatus != "proven" {
		violations = append(violations, fmt.Sprintf("require-proven: proof status is %q (obligations=%d, unknown=%d, tier2_pending=%d)", proofStatus, len(obs), unknownCnt, pendingCnt))
	}
	if opts.RequireTerminating && len(notShown) > 0 {
		violations = append(violations, fmt.Sprintf("require-terminating: %d function(s) not shown to terminate: %s", len(notShown), strings.Join(notShown, "; ")))
	}
	if opts.ForbidExtern != "" {
		for _, ex := range externEntries {
			if opts.ForbidExtern == "all" || ex.Origin != "std" {
				violations = append(violations, fmt.Sprintf("forbid-extern: %s extern %q %q (%s:%d)", ex.Origin, ex.ABI, ex.Name, ex.File, ex.Line))
			}
		}
		if opts.ForbidExtern == "all" {
			for _, tr := range trustedRuntimes {
				violations = append(violations, fmt.Sprintf("forbid-extern: trusted runtime %s", tr))
			}
		}
	}
	if len(opts.ForbidCaps) > 0 {
		declSet := map[string]bool{}
		for _, c := range capSummary.Declared {
			declSet[c] = true
		}
		reachSet := map[string]bool{}
		for _, c := range capSummary.Reachable {
			reachSet[c] = true
		}
		for _, fc := range opts.ForbidCaps {
			if reachSet[fc] || declSet[fc] {
				violations = append(violations, fmt.Sprintf("forbid-caps: capability %q is required by audited code", fc))
			}
		}
		if len(capSummary.AmbientEffects) > 0 {
			violations = append(violations, fmt.Sprintf("forbid-caps: ambient impure builtin(s) bypass capability isolation: %s", strings.Join(capSummary.AmbientEffects, ", ")))
		}
		if !capSummary.Complete {
			violations = append(violations, fmt.Sprintf("forbid-caps: capability graph is incomplete due to %d unresolved dynamic call(s): %s", len(capSummary.UnresolvedCalls), strings.Join(capSummary.UnresolvedCalls, ", ")))
		}
	}
	sort.Strings(violations)

	trustedLibs, advisories := collectAuditTrustAndAdvisories(f)

	rep := &AuditReport{
		SchemaVersion:   1,
		CompilerVersion: aionVersion,
		Prover:          proverID,
		Package:         f.Package,
		Target:          filepath.ToSlash(filepath.Clean(target)),
		SourceHash:      sourceHash,
		Flags:           flags,
		Files:           auditedFiles,
		Capabilities:    capSummary,
		Externs:         externEntries,
		TrustedRuntimes: trustedRuntimes,
		Exports:         exportEntries,
		Secrets:         secretEntries,
		Derives:         deriveEntries,
		Proof: AuditProofSummary{
			Status:           proofStatus,
			ObligationsTotal: len(obs),
			Builtin:          builtinCnt,
			Z3:               z3Cnt,
			Viper:            viperCount,
			Unknown:          unknownCnt,
			Tier2Pending:     pendingCnt,
			AlwaysEnds:       alwaysEnds,
			NotShownToEnd:    notShown,
			AssumedContracts: assumedContracts,
		},
		Elisions:         elisions,
		TrustedLibraries: trustedLibs,
		Advisories:       advisories,
		PolicyViolations: violations,
		Pass:             len(violations) == 0,
	}
	if !rep.Pass {
		return rep, 1, ""
	}
	return rep, 0, ""
}

func collectAuditFiles(f *File, baseDir string) []string {
	seen := map[string]bool{}
	out := []string{}
	absBase, _ := filepath.Abs(baseDir)
	add := func(p string) {
		if p == "" || strings.HasPrefix(p, "<") {
			return
		}
		if absP, err := filepath.Abs(p); err == nil && absBase != "" {
			if rel, err2 := filepath.Rel(absBase, absP); err2 != nil || strings.HasPrefix(rel, "..") {
				return
			}
		}
		rel := auditRelPath(baseDir, p)
		if !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
		}
	}
	for _, fn := range f.Funcs {
		if !fn.Imported {
			add(fn.File)
		}
	}
	for _, sd := range f.Structs {
		if !sd.Imported {
			add(sd.File)
		}
	}
	for _, ed := range f.Enums {
		if !ed.Imported {
			add(ed.File)
		}
	}
	sort.Strings(out)
	return out
}

func collectAuditDerives(f *File, baseDir string) []AuditDeriveEntry {
	out := []AuditDeriveEntry{}
	add := func(name string, derives []string, file string, line int) {
		if len(derives) == 0 {
			return
		}
		traits := append([]string{}, derives...)
		sort.Strings(traits)
		gen := []string{}
		for _, tr := range traits {
			switch tr {
			case "Json":
				gen = append(gen, name+".to_json", name+"_from_json")
			case "Debug":
				gen = append(gen, name+".debug")
			}
		}
		sort.Strings(gen)
		out = append(out, AuditDeriveEntry{
			TypeName:  name,
			Traits:    traits,
			Generated: gen,
			File:      auditRelPath(baseDir, file),
			Line:      line,
		})
	}
	for _, sd := range f.Structs {
		if !sd.Imported {
			ln := sd.DeriveSpan.Line
			if ln == 0 {
				ln = sd.Span.Line
			}
			add(sd.Name, sd.Derives, sd.File, ln)
		}
	}
	for _, ed := range f.Enums {
		if !ed.Imported {
			ln := ed.DeriveSpan.Line
			if ln == 0 {
				ln = ed.Span.Line
			}
			add(ed.Name, ed.Derives, ed.File, ln)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TypeName < out[j].TypeName })
	return out
}

func collectAuditExterns(f *File, baseDir string) []AuditExternEntry {
	out := []AuditExternEntry{}
	for _, fn := range f.Funcs {
		if fn.ExternABI == "" {
			continue
		}
		out = append(out, AuditExternEntry{
			Name:   fn.Name,
			ABI:    fn.ExternABI,
			Origin: auditOriginForFile(fn.File, baseDir, fn.Imported),
			File:   auditRelPath(baseDir, fn.File),
			Line:   fn.Span.Line,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Origin != out[j].Origin {
			return out[i].Origin < out[j].Origin
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func collectAuditExports(f *File, baseDir string) []AuditExportEntry {
	out := []AuditExportEntry{}
	for _, fn := range f.Funcs {
		if fn.ExportABI == "" || fn.Imported {
			continue
		}
		out = append(out, AuditExportEntry{
			Name:     fn.Name,
			ABI:      fn.ExportABI,
			MayAbort: fn.ExportMayAbort,
			File:     auditRelPath(baseDir, fn.File),
			Line:     fn.Span.Line,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func collectAuditSecrets(f *File, baseDir string) []AuditSecretEntry {
	out := []AuditSecretEntry{}
	for _, sd := range f.Structs {
		if sd.Imported {
			continue
		}
		for _, fld := range sd.Fields {
			if fld.Secret {
				out = append(out, AuditSecretEntry{
					Kind: "field",
					Name: sd.Name + "." + fld.Name,
					File: auditRelPath(baseDir, sd.File),
					Line: sd.Span.Line,
				})
			}
		}
	}
	var walkExpr func(fn *FnDecl, e Expr)
	walkExpr = func(fn *FnDecl, e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *CallExpr:
			if x.Callee == "declassify" {
				out = append(out, AuditSecretEntry{
					Kind: "declassify",
					Name: fn.Name,
					File: auditRelPath(baseDir, fn.File),
					Line: x.Span.Line,
				})
			}
			for _, a := range x.Args {
				walkExpr(fn, a.Expr)
			}
		case *BinaryExpr:
			walkExpr(fn, x.Left)
			walkExpr(fn, x.Right)
		case *UnaryExpr:
			walkExpr(fn, x.X)
		case *TryExpr:
			walkExpr(fn, x.X)
		case *CoalesceExpr:
			walkExpr(fn, x.Left)
			walkExpr(fn, x.Right)
		case *IndexExpr:
			walkExpr(fn, x.BaseExpr)
			walkExpr(fn, x.Index)
		case *FieldExpr:
			walkExpr(fn, x.X)
		case *StructLitExpr:
			for _, fld := range x.Fields {
				walkExpr(fn, fld.Value)
			}
		case *FnLitExpr:
			walkAuditStmts(fn, x.Body, walkExpr, &out, baseDir)
		}
	}
	for _, fn := range f.Funcs {
		if fn.Imported || fn.Derived {
			continue
		}
		for _, p := range fn.Params {
			if p.Secret {
				out = append(out, AuditSecretEntry{
					Kind: "param",
					Name: fn.Name + "." + p.Name,
					File: auditRelPath(baseDir, fn.File),
					Line: fn.Span.Line,
				})
			}
		}
		for i, secret := range fn.RetSecret {
			if secret {
				out = append(out, AuditSecretEntry{Kind: "result", Name: fmt.Sprintf("%s.r%d", fn.Name, i),
					File: auditRelPath(baseDir, fn.File), Line: fn.Span.Line})
			}
		}
		walkAuditStmts(fn, fn.Body, walkExpr, &out, baseDir)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Line < out[j].Line
	})
	return out
}

func walkAuditStmts(fn *FnDecl, ss []Stmt, walkExpr func(*FnDecl, Expr), out *[]AuditSecretEntry, baseDir string) {
	for _, st := range ss {
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Secret {
				*out = append(*out, AuditSecretEntry{
					Kind: "var",
					Name: fn.Name + "." + s.Name,
					File: auditRelPath(baseDir, fn.File),
					Line: s.Span.Line,
				})
			}
			walkExpr(fn, s.Init)
		case *MultiVarDeclStmt:
			walkExpr(fn, s.Init)
		case *AssignStmt:
			walkExpr(fn, s.Value)
		case *MultiAssignStmt:
			walkExpr(fn, s.Init)
		case *FieldAssignStmt:
			walkExpr(fn, s.Value)
		case *IndexAssignStmt:
			walkExpr(fn, s.Index)
			for _, r := range s.Rest {
				walkExpr(fn, r)
			}
			walkExpr(fn, s.Value)
		case *ExprStmt:
			walkExpr(fn, s.Expr)
		case *ReturnStmt:
			walkExpr(fn, s.Value)
			for _, v := range s.Values {
				walkExpr(fn, v)
			}
		case *IfStmt:
			walkExpr(fn, s.Cond)
			walkAuditStmts(fn, s.Then, walkExpr, out, baseDir)
			walkAuditStmts(fn, s.Else, walkExpr, out, baseDir)
		case *WhileStmt:
			walkExpr(fn, s.Cond)
			walkAuditStmts(fn, s.Body, walkExpr, out, baseDir)
		case *RegionStmt:
			walkAuditStmts(fn, s.Body, walkExpr, out, baseDir)
		case *WithStmt:
			walkAuditStmts(fn, s.Body, walkExpr, out, baseDir)
		case *MatchStmt:
			walkExpr(fn, s.Expr)
			for _, arm := range s.Arms {
				walkAuditStmts(fn, arm.Body, walkExpr, out, baseDir)
			}
		case *SwitchStmt:
			walkExpr(fn, s.Expr)
			for _, sc := range s.Cases {
				walkAuditStmts(fn, sc.Body, walkExpr, out, baseDir)
			}
		case *DeferStmt:
			walkAuditStmts(fn, []Stmt{s.Stmt}, walkExpr, out, baseDir)
		}
	}
}

func collectAssumedContracts(f *File) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, fn := range f.Funcs {
		if len(fn.Contracts) == 0 {
			continue
		}
		if fn.ExternABI != "" || (fn.Imported && len(fn.Body) == 0) {
			label := fn.Name
			if fn.ExternABI != "" {
				label = fmt.Sprintf("extern(%s) %s", fn.ExternABI, fn.Name)
			}
			if !seen[label] {
				seen[label] = true
				out = append(out, label)
			}
		}
	}
	sort.Strings(out)
	return out
}

func collectAuditCapabilities(f *File) AuditCapSummary {
	structs := map[string]*StructDecl{}
	for _, sd := range f.Structs {
		structs[sd.Name] = sd
	}
	enums := map[string]*EnumDecl{}
	for _, ed := range f.Enums {
		enums[ed.Name] = ed
	}
	ifaces := map[string]*InterfaceDecl{}
	for _, id := range f.Interfaces {
		ifaces[id.Name] = id
	}
	funcs := map[string]*FnDecl{}
	for _, fn := range f.Funcs {
		funcs[fn.Name] = fn
	}

	var capsInType func(ty TypeRef, seen map[string]bool, dst map[string]bool)
	capsInType = func(ty TypeRef, seen map[string]bool, dst map[string]bool) {
		if ty.Name == "" {
			return
		}
		if isCapType(ty.Name) {
			dst[ty.Name] = true
			return
		}
		if strings.HasPrefix(ty.Name, "cap:") {
			c := strings.TrimPrefix(ty.Name, "cap:")
			if isCapType(c) {
				dst[c] = true
			}
			return
		}
		if ty.DType != "" {
			for _, part := range strings.Split(ty.DType, ":") {
				if isCapType(part) {
					dst[part] = true
				} else if part != "" && !seen["T:"+part] {
					capsInType(TypeRef{Name: part}, seen, dst)
				}
			}
		}
		for _, ta := range ty.TypeArgs {
			capsInType(ta, seen, dst)
		}
		if ty.FnRet != nil {
			capsInType(*ty.FnRet, seen, dst)
		}
		for _, fp := range ty.FnParams {
			capsInType(fp, seen, dst)
		}
		if sd := structs[ty.Name]; sd != nil && !seen["S:"+sd.Name] {
			seen["S:"+sd.Name] = true
			for _, fld := range sd.Fields {
				capsInType(fld.Type, seen, dst)
			}
		}
		if ed := enums[ty.Name]; ed != nil && !seen["E:"+ed.Name] {
			seen["E:"+ed.Name] = true
			for _, v := range ed.Variants {
				if v.HasType {
					capsInType(v.Type, seen, dst)
				}
			}
		}
	}

	directCaps := map[string]map[string]bool{}
	directAmbient := map[string]map[string]bool{}
	directUnresolved := map[string]map[string]bool{}
	callees := map[string]map[string]bool{}

	declaredSet := map[string]bool{}
	for _, sd := range f.Structs {
		if !sd.Imported {
			capsInType(TypeRef{Name: sd.Name}, map[string]bool{}, declaredSet)
		}
	}

	for _, fn := range f.Funcs {
		dc := map[string]bool{}
		da := map[string]bool{}
		du := map[string]bool{}
		cs := map[string]bool{}

		for _, p := range fn.Params {
			capsInType(p.Type, map[string]bool{}, dc)
		}
		capsInType(fn.RetType, map[string]bool{}, dc)
		for _, rt := range fn.RetTypes {
			capsInType(rt, map[string]bool{}, dc)
		}
		if !fn.Imported {
			for c := range dc {
				declaredSet[c] = true
			}
		}

		// Track local variable types for recognizing closure / interface calls.
		localVars := map[string]TypeRef{}
		for _, p := range fn.Params {
			localVars[p.Name] = p.Type
		}

		var scanExpr func(e Expr)
		var scanStmts func(ss []Stmt)
		scanExpr = func(e Expr) {
			if e == nil {
				return
			}
			switch x := e.(type) {
			case *IdentExpr:
				// Function value passed as an argument/expression: propagate its call-graph edge.
				if _, isLocal := localVars[x.Name]; !isLocal {
					if targetFn := funcs[x.Name]; targetFn != nil {
						cs[x.Name] = true
						if targetFn.ExternABI != "" {
							du[fmt.Sprintf("%s -> %s (extern %s value)", fn.Name, targetFn.Name, targetFn.ExternABI)] = true
						}
					}
				}
			case *CallExpr:
				for _, a := range x.Args {
					scanExpr(a.Expr)
				}
				name := x.Callee
				// 1. Check locals FIRST (shadowing a global with a closure/Func value must be unresolved).
				if ty, ok := localVars[name]; ok {
					if ty.Name == "Func" || strings.HasPrefix(ty.Name, "func") {
						du[fmt.Sprintf("%s -> %s (closure/func value)", fn.Name, name)] = true
					} else {
						du[fmt.Sprintf("%s -> %s (dynamic local call)", fn.Name, name)] = true
					}
					return
				}
				// 2. Static function / method call (resolved to qualified or Type.Method name).
				if targetFn := funcs[name]; targetFn != nil {
					cs[name] = true
					if targetFn.ExternABI != "" {
						du[fmt.Sprintf("%s -> %s (extern %s call)", fn.Name, targetFn.Name, targetFn.ExternABI)] = true
					}
					return
				}
				// 3. Dotted call: check local receiver BEFORE enum constructors, fail closed on unmatched calls.
				if dot := strings.LastIndexByte(name, '.'); dot > 0 {
					recv := name[:dot]
					meth := name[dot+1:]
					if ty, ok := localVars[recv]; ok {
						baseTy := ty.Name
						if baseTy == "Ref" && ty.DType != "" {
							baseTy = ty.DType
						}
						if isCapType(baseTy) {
							dc[baseTy] = true
							return
						}
						if ifaces[baseTy] != nil {
							du[fmt.Sprintf("%s -> %s.%s (interface dispatch)", fn.Name, baseTy, meth)] = true
							return
						}
						if targetFn := funcs[baseTy+"."+meth]; targetFn != nil {
							cs[baseTy+"."+meth] = true
							if targetFn.ExternABI != "" {
								du[fmt.Sprintf("%s -> %s (extern %s method)", fn.Name, targetFn.Name, targetFn.ExternABI)] = true
							}
							return
						}
						// Fail closed: field closure `s.cb()` or unknown method on local receiver.
						du[fmt.Sprintf("%s -> %s (unresolved method/field call)", fn.Name, name)] = true
						return
					}
					if enums[recv] != nil {
						return
					}
					if isObjectCapBuiltin(name) {
						return
					}
					// Check if `recv` is a chained field expression or unknown target: fail closed!
					du[fmt.Sprintf("%s -> %s (unresolved dotted call)", fn.Name, name)] = true
					return
				}
				// 4. Builtin call: pure & typed object-cap builtins are safe; ambient impure builtins are flagged.
				if isPureBuiltin(name) || isObjectCapBuiltin(name) {
					return
				}
				if isAmbientImpureBuiltin(name) {
					da[name] = true
					return
				}
				du[fmt.Sprintf("%s -> %s (unresolved call)", fn.Name, name)] = true
			case *BinaryExpr:
				scanExpr(x.Left)
				scanExpr(x.Right)
			case *UnaryExpr:
				scanExpr(x.X)
			case *TryExpr:
				scanExpr(x.X)
			case *CoalesceExpr:
				scanExpr(x.Left)
				scanExpr(x.Right)
			case *IndexExpr:
				scanExpr(x.BaseExpr)
				scanExpr(x.Index)
			case *SliceExpr:
				scanExpr(x.Lo)
				scanExpr(x.Hi)
			case *FieldExpr:
				scanExpr(x.X)
			case *StructLitExpr:
				for _, fld := range x.Fields {
					scanExpr(fld.Value)
				}
			case *FnLitExpr:
				for _, cp := range x.Params {
					capsInType(cp.Type, map[string]bool{}, dc)
				}
				scanStmts(x.Body)
			}
		}
		scanStmts = func(ss []Stmt) {
			for _, st := range ss {
				switch s := st.(type) {
				case *VarDeclStmt:
					if s.Type != nil && s.Type.Name != "" {
						localVars[s.Name] = *s.Type
						capsInType(*s.Type, map[string]bool{}, dc)
					} else if f.ExprTypes != nil && s.Init != nil {
						if it, ok := f.ExprTypes[s.Init]; ok {
							localVars[s.Name] = it
						}
					}
					scanExpr(s.Init)
				case *MultiVarDeclStmt:
					scanExpr(s.Init)
				case *AssignStmt:
					scanExpr(s.Value)
				case *MultiAssignStmt:
					scanExpr(s.Init)
				case *FieldAssignStmt:
					scanExpr(s.Value)
				case *IndexAssignStmt:
					scanExpr(s.Index)
					for _, r := range s.Rest {
						scanExpr(r)
					}
					scanExpr(s.Value)
				case *ExprStmt:
					scanExpr(s.Expr)
				case *ReturnStmt:
					scanExpr(s.Value)
					for _, v := range s.Values {
						scanExpr(v)
					}
				case *IfStmt:
					scanExpr(s.Cond)
					scanStmts(s.Then)
					scanStmts(s.Else)
				case *WhileStmt:
					scanExpr(s.Cond)
					scanStmts(s.Body)
				case *RegionStmt:
					scanStmts(s.Body)
				case *WithStmt:
					scanStmts(s.Body)
				case *MatchStmt:
					scanExpr(s.Expr)
					for _, arm := range s.Arms {
						scanStmts(arm.Body)
					}
				case *SwitchStmt:
					scanExpr(s.Expr)
					for _, sc := range s.Cases {
						scanStmts(sc.Body)
					}
				case *DeferStmt:
					scanStmts([]Stmt{s.Stmt})
				}
			}
		}
		scanStmts(fn.Body)

		directCaps[fn.Name] = dc
		directAmbient[fn.Name] = da
		directUnresolved[fn.Name] = du
		callees[fn.Name] = cs
	}

	// Fixpoint propagation over call graph.
	reachCaps := map[string]map[string]bool{}
	reachAmb := map[string]map[string]bool{}
	reachUnres := map[string]map[string]bool{}
	for name := range funcs {
		reachCaps[name] = copyBoolSet(directCaps[name])
		reachAmb[name] = copyBoolSet(directAmbient[name])
		reachUnres[name] = copyBoolSet(directUnresolved[name])
	}
	changed := true
	for changed {
		changed = false
		for caller, cs := range callees {
			for callee := range cs {
				for c := range reachCaps[callee] {
					if !reachCaps[caller][c] {
						reachCaps[caller][c] = true
						changed = true
					}
				}
				for a := range reachAmb[callee] {
					if !reachAmb[caller][a] {
						reachAmb[caller][a] = true
						changed = true
					}
				}
				for u := range reachUnres[callee] {
					if !reachUnres[caller][u] {
						reachUnres[caller][u] = true
						changed = true
					}
				}
			}
		}
	}

	// Entrypoints: `main` plus all exported non-imported functions (or all non-imported if no `main`).
	entrypoints := []string{}
	hasMain := funcs["main"] != nil && !funcs["main"].Imported
	for _, fn := range f.Funcs {
		if fn.Imported || fn.Derived || fn.ExternABI != "" {
			continue
		}
		if !hasMain || fn.Name == "main" || isPublic(fn.Name) {
			entrypoints = append(entrypoints, fn.Name)
		}
	}
	sort.Strings(entrypoints)

	totalReachCaps := map[string]bool{}
	totalReachAmb := map[string]bool{}
	totalReachUnres := map[string]bool{}
	for _, ep := range entrypoints {
		for c := range reachCaps[ep] {
			totalReachCaps[c] = true
		}
		for a := range reachAmb[ep] {
			totalReachAmb[a] = true
		}
		for u := range reachUnres[ep] {
			totalReachUnres[u] = true
		}
	}

	byFn := []AuditFnCapDetail{}
	for _, fn := range f.Funcs {
		if fn.Imported || fn.Derived || fn.ExternABI != "" {
			continue
		}
		dc := auditSortedKeys(directCaps[fn.Name])
		rc := auditSortedKeys(reachCaps[fn.Name])
		ra := auditSortedKeys(reachAmb[fn.Name])
		ru := auditSortedKeys(reachUnres[fn.Name])
		if len(dc) == 0 && len(rc) == 0 && len(ra) == 0 && len(ru) == 0 {
			continue
		}
		byFn = append(byFn, AuditFnCapDetail{
			Fn:              fn.Name,
			DirectCaps:      dc,
			ReachableCaps:   rc,
			AmbientEffects:  ra,
			UnresolvedCalls: ru,
		})
	}
	sort.Slice(byFn, func(i, j int) bool { return byFn[i].Fn < byFn[j].Fn })

	unresList := auditSortedKeys(totalReachUnres)
	return AuditCapSummary{
		Declared:        auditSortedKeys(declaredSet),
		Reachable:       auditSortedKeys(totalReachCaps),
		AmbientEffects:  auditSortedKeys(totalReachAmb),
		UnresolvedCalls: unresList,
		Complete:        len(unresList) == 0,
		ByFunction:      byFn,
	}
}

func copyBoolSet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		if v {
			out[k] = true
		}
	}
	return out
}

func auditSortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func collectAuditTrustAndAdvisories(f *File) ([]string, []string) {
	usesOpenSSL := false
	usesExpTLS := false
	for _, imp := range f.Imports {
		if imp.Path == "std/tls/sys" || imp.Path == "std/https" {
			usesOpenSSL = true
		}
	}
	for _, fn := range f.Funcs {
		if strings.Contains(filepath.ToSlash(fn.File), "/stdlib/tls/sys/") {
			usesOpenSSL = true
		}
		visitStmts(fn.Body, func(e Expr) {
			ce, ok := e.(*CallExpr)
			if !ok {
				return
			}
			if ce.Callee == "tls.Dial" || ce.Callee == "tls.Accept" || ce.Callee == "tls.DialExperimental" || ce.Callee == "tls.AcceptExperimental" {
				usesExpTLS = true
			}
			if strings.HasSuffix(ce.Callee, ".tls_client_new") || strings.HasSuffix(ce.Callee, ".tls_server_new") {
				usesOpenSSL = true
			}
		}, nil)
	}
	var trusted, advisories []string
	if usesOpenSSL {
		trusted = append(trusted, "OpenSSL (std/tls/sys): trusted C library, not proven; revocation (CRL/OCSP) not checked")
	}
	if usesExpTLS {
		advisories = append(advisories, "std/tls.{Dial,Accept}: deprecated experimental unaudited pure-Aion TLS prototype; use std/tls/sys or std/https for production TLS")
	}
	return trusted, advisories
}

func formatAuditReportText(rep *AuditReport) string {
	var b strings.Builder
	verdict := "PASS"
	if !rep.Pass {
		verdict = "FAIL"
	}
	fmt.Fprintf(&b, "aionc audit: %s  package=%s  hash=%s\n", verdict, rep.Package, rep.SourceHash[:12])
	fmt.Fprintf(&b, "  capabilities: declared=[%s] reachable=[%s] complete=%v\n",
		strings.Join(rep.Capabilities.Declared, ", "),
		strings.Join(rep.Capabilities.Reachable, ", "),
		rep.Capabilities.Complete)
	if len(rep.Capabilities.AmbientEffects) > 0 {
		fmt.Fprintf(&b, "  ambient:      [%s]\n", strings.Join(rep.Capabilities.AmbientEffects, ", "))
	}
	if len(rep.Capabilities.UnresolvedCalls) > 0 {
		fmt.Fprintf(&b, "  unresolved:   [%s]\n", strings.Join(rep.Capabilities.UnresolvedCalls, "; "))
	}
	fmt.Fprintf(&b, "  externs:      %d  exports: %d  secrets: %d  derives: %d\n", len(rep.Externs), len(rep.Exports), len(rep.Secrets), len(rep.Derives))
	for _, tr := range rep.TrustedRuntimes {
		fmt.Fprintf(&b, "  trusted:      %s\n", tr)
	}
	for _, ex := range rep.Exports {
		mode := "nopanic"
		if ex.MayAbort {
			mode = "may_abort"
		}
		fmt.Fprintf(&b, "    export %q %s (%s) at %s:%d\n", ex.ABI, ex.Name, mode, ex.File, ex.Line)
	}
	fmt.Fprintf(&b, "  proof:        status=%s obligations=%d (builtin=%d z3=%d viper=%d unknown=%d pending=%d) always_ends=%d not_shown=%d\n",
		rep.Proof.Status, rep.Proof.ObligationsTotal, rep.Proof.Builtin, rep.Proof.Z3, rep.Proof.Viper, rep.Proof.Unknown, rep.Proof.Tier2Pending,
		len(rep.Proof.AlwaysEnds), len(rep.Proof.NotShownToEnd))
	fmt.Fprintf(&b, "  elisions:     total_elided=%d total_kept=%d (bounds=%d/%d overflow=%d/%d divmod=%d/%d simd=%d/%d)\n",
		rep.Elisions.TotalElided(), rep.Elisions.TotalKept(),
		rep.Elisions.BoundsElided, rep.Elisions.BoundsElided+rep.Elisions.BoundsKept,
		rep.Elisions.OverflowElided, rep.Elisions.OverflowElided+rep.Elisions.OverflowKept,
		rep.Elisions.DivModElided, rep.Elisions.DivModElided+rep.Elisions.DivModKept,
		rep.Elisions.SimdElided, rep.Elisions.SimdElided+rep.Elisions.SimdKept)
	for _, tl := range rep.TrustedLibraries {
		fmt.Fprintf(&b, "  trusted-lib:  %s\n", tl)
	}
	for _, adv := range rep.Advisories {
		fmt.Fprintf(&b, "  advisory:     %s\n", adv)
	}
	for _, v := range rep.PolicyViolations {
		fmt.Fprintf(&b, "  VIOLATION:    %s\n", v)
	}
	return b.String()
}
