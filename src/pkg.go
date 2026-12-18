package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Dep pins an imported package to the cert its proofs are trusted from.
type Dep struct {
	Package  string `json:"package"`
	CertHash string `json:"cert_hash"`
}

// Unit is what check/build/verify-cert work on: a file or a package dir,
// plus its certified dependencies merged in under qualified names.
type Unit struct {
	File     *File
	FileHash string
	Deps     []Dep
}

func depContractedFns(f *File) []string {
	var out []string
	var hasLinearInv func([]Stmt) bool
	hasLinearInv = func(stmts []Stmt) bool {
		for _, st := range stmts {
			switch s := st.(type) {
			case *WhileStmt:
				for _, inv := range s.Invariants {
					if !isSpecOnlyExpr(inv.Expr) {
						return true
					}
				}
				if hasLinearInv(s.Body) {
					return true
				}
			case *IfStmt:
				if hasLinearInv(s.Then) || hasLinearInv(s.Else) {
					return true
				}
			case *RegionStmt:
				if hasLinearInv(s.Body) {
					return true
				}
			case *WithStmt:
				if hasLinearInv(s.Body) {
					return true
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					if hasLinearInv(sc.Body) {
						return true
					}
				}
			case *MatchStmt:
				for _, arm := range s.Arms {
					if hasLinearInv(arm.Body) {
						return true
					}
				}
			}
		}
		return false
	}
	for _, fn := range f.Funcs {
		if fn.ExternABI != "" || fn.Imported || len(fn.TypeParams) > 0 {
			continue
		}
		need := false
		for _, ct := range fn.Contracts {
			if ct.Kind == "ensures" && !isSpecOnlyExpr(ct.Expr) {
				need = true
				break
			}
		}
		if !need && hasLinearInv(fn.Body) {
			need = true
		}
		if need {
			out = append(out, fn.Name)
		}
	}
	return out
}

// unprovenNopanicIn names a function of dep whose `nopanic` the certificate does not back up.
// For an extern function the certificate must say that the word is only trusted.
func unprovenNopanicIn(dep *File, c Cert) string {
	backed := map[string]bool{}
	for _, ob := range c.Obligations {
		if ob.Kind == "nopanic" && ob.Status == "proven" {
			backed[fmt.Sprintf("%s:%d:%d", ob.Fn, ob.Line, ob.Col)] = true
		}
	}
	trusted := map[string]bool{}
	if c.TrustSummary != nil {
		for _, n := range c.TrustSummary.TrustedNopanic {
			trusted[n] = true
		}
	}
	for _, fn := range dep.Funcs {
		if fn.Imported || fn.Ghost || len(fn.TypeParams) > 0 {
			continue // a generic function is judged again for each use
		}
		for _, ct := range fn.Contracts {
			if !isNopanic(ct) {
				continue
			}
			if fn.ExternABI != "" && !trusted[fn.Name] ||
				fn.ExternABI == "" && !backed[fmt.Sprintf("%s:%d:%d", fn.Name, ct.Span.Line, ct.Span.Col)] {
				return fn.Name
			}
		}
	}
	return ""
}

func diagAt(file string, sp Span, code, msg string) *Diagnostic {
	return &Diagnostic{ErrorCode: code, File: file, Span: sp, Message: msg}
}

// loadPackage parses every non-test .ao file in dir into one File; the hash covers
// names relative to dir plus bytes, so a relocated copy hashes the same.
func loadPackage(dir string) (*File, string, *Diagnostic) {
	allPaths, _ := filepath.Glob(filepath.Join(dir, "*.ao"))
	var paths []string
	for _, p := range allPaths {
		if strings.HasSuffix(filepath.Base(p), "_test.ao") {
			continue
		}
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, "", diagAt(dir, Span{}, "E307_PKG_INVALID", "package directory has no .ao files")
	}
	name := filepath.Base(filepath.Clean(dir))
	pkg := &File{Path: dir, Package: name}
	h := sha256.New()
	seenImp := map[string]bool{}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, "", diagAt(p, Span{}, "E307_PKG_INVALID", err.Error())
		}
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.Base(p), len(raw))
		h.Write(raw)
		f, d := parseFile(p, string(raw))
		if d != nil {
			return nil, "", d
		}
		if f.Package != name {
			return nil, "", diagAt(p, Span{Line: 1, Col: 1}, "E307_PKG_INVALID",
				fmt.Sprintf("file declares package %q, expected %q (its directory)", f.Package, name))
		}
		for _, imp := range f.Imports {
			impKey := resolveImportDir(dir, imp.Path)
			if !seenImp[impKey] {
				seenImp[impKey] = true
				pkg.Imports = append(pkg.Imports, imp)
			}
		}
		pkg.Consts = append(pkg.Consts, f.Consts...)
		pkg.Structs = append(pkg.Structs, f.Structs...)
		pkg.Enums = append(pkg.Enums, f.Enums...)
		pkg.Interfaces = append(pkg.Interfaces, f.Interfaces...)
		pkg.Funcs = append(pkg.Funcs, f.Funcs...)
	}
	lowerPackage(pkg)
	return pkg, "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func loadCerts(paths []string) (map[string]Cert, error) {
	certs := map[string]Cert{}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var c Cert
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("E304_CERT_INVALID: %s: %v", p, err)
		}
		certs[c.Package] = c
	}
	return certs, nil
}

// loadUnit loads path (file or package dir) and each import, trusting the
// import's dep cert once its hash matches the dependency sources.
func loadUnit(path string, depCerts []string) (*Unit, *Diagnostic, error) {
	return loadUnitIn(path, depCerts, nil)
}

// loadUnitIn is loadUnit under sandbox policy pol (nil: none). Imports then resolve only
// inside the fixed stdlib, and the unit carries pol into check and codegen.
func loadUnitIn(path string, depCerts []string, pol *SandboxPolicy) (*Unit, *Diagnostic, error) {
	u := &Unit{}
	if st, err := os.Stat(path); err != nil {
		return nil, nil, err
	} else if st.IsDir() {
		f, hash, d := loadPackage(path)
		if d != nil {
			return nil, d, nil
		}
		u.File, u.FileHash = f, hash
	} else {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		f, d := parseFile(path, string(raw))
		if d != nil {
			return nil, d, nil
		}
		lowerPackage(f)
		h := sha256.Sum256(raw)
		u.File, u.FileHash = f, "sha256:"+hex.EncodeToString(h[:])
	}
	u.File.Sandbox = pol
	if len(u.File.Imports) == 0 {
		if d := lowerUnit(u.File); d != nil {
			return nil, d, nil
		}
		return u, nil, nil
	}
	certs, err := loadCerts(depCerts)
	if err != nil {
		return nil, nil, err
	}
	base := path
	if st, _ := os.Stat(path); !st.IsDir() {
		base = filepath.Dir(path)
	}
	loaded := map[string]bool{}
	directAdded := map[string]bool{}
	var loadDep func(impBase string, imp Import, direct bool) *Diagnostic
	loadDep = func(impBase string, imp Import, direct bool) *Diagnostic {
		if loaded[imp.Name] {
			if direct && !directAdded[imp.Name] {
				if c, ok := certs[imp.Name]; ok {
					directAdded[imp.Name] = true
					u.Deps = append(u.Deps, Dep{Package: imp.Name, CertHash: c.CertHash})
				}
			}
			return nil
		}
		c, ok := certs[imp.Name]
		if !ok {
			return diagAt(u.File.Path, imp.Span, "E306_DEP_CERT_MISSING",
				fmt.Sprintf("no --dep-cert given for imported package %q", imp.Name))
		}
		var depDir string
		if pol != nil {
			var sd *Diagnostic
			depDir, sd = resolveSandboxImportDir(u.File.Path, imp, pol)
			if sd != nil {
				return sd
			}
		} else {
			depDir = resolveImportDir(impBase, imp.Path)
		}
		dep, hash, d := loadPackage(depDir)
		if d != nil {
			return d
		}
		if hash != c.FileHash {
			return diagAt(u.File.Path, imp.Span, "E303_CERT_STALE",
				fmt.Sprintf("package %q sources (%s) do not match its certificate (%s)", imp.Name, hash, c.FileHash))
		}
		expectedDep := buildCertFull(c.FileHash, c.Package, c.Deps, c.Obligations, c.TrustSummary, c.ProverInfo)
		if c.Prover != proverID || expectedDep.CertHash != c.CertHash || expectedDep.Status != c.Status {
			return diagAt(u.File.Path, imp.Span, "E304_CERT_INVALID",
				fmt.Sprintf("certificate of %q fails its own cert_hash/status integrity check", imp.Name))
		}
		if c.Status != "proven" {
			return diagAt(u.File.Path, imp.Span, "E305_CERT_UNPROVEN",
				fmt.Sprintf("certificate of %q has status %q", imp.Name, c.Status))
		}
		for _, ob := range c.Obligations {
			if ob.Status != "proven" {
				return diagAt(u.File.Path, imp.Span, "E305_CERT_UNPROVEN",
					fmt.Sprintf("certificate of %q contains non-proven obligation on %q (%s)", imp.Name, ob.Fn, ob.Status))
			}
		}
		if fn := unprovenNopanicIn(dep, c); fn != "" {
			return diagAt(u.File.Path, imp.Span, "E304_CERT_INVALID",
				fmt.Sprintf("certificate of %q does not prove the `nopanic` of %q; check the package again", imp.Name, fn))
		}
		if c.TrustSummary != nil {
			for _, fn := range dep.Funcs {
				fn.Ends = slices.Contains(c.TrustSummary.AlwaysEnds, fn.Name)
			}
		}
		// Reject forged empty/omitted-obligation certs for packages that declare contracts or invariants.
		if reqFns := depContractedFns(dep); len(reqFns) > 0 {
			provenFns := map[string]bool{}
			provenByKey := map[string]bool{}
			for _, ob := range c.Obligations {
				if ob.Status == "proven" {
					provenFns[ob.Fn] = true
					provenByKey[fmt.Sprintf("%s:%s:%d:%d", ob.Fn, ob.Kind, ob.Line, ob.Col)] = true
				}
			}
			for _, fnName := range reqFns {
				if !provenFns[fnName] {
					return diagAt(u.File.Path, imp.Span, "E304_CERT_INVALID",
						fmt.Sprintf("certificate of %q omits required proven obligations for contracted function %q", imp.Name, fnName))
				}
			}
			for _, fn := range dep.Funcs {
				if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
					continue
				}
				for _, ct := range fn.Contracts {
					if ct.Kind == "ensures" {
						key := fmt.Sprintf("%s:ensures:%d:%d", fn.Name, ct.Span.Line, ct.Span.Col)
						if !provenByKey[key] {
							return diagAt(u.File.Path, imp.Span, "E304_CERT_INVALID",
								fmt.Sprintf("certificate of %q omits proven ensures obligation for %q at L%d:%d", imp.Name, fn.Name, ct.Span.Line, ct.Span.Col))
						}
					}
				}
			}
		}
		loaded[imp.Name] = true
		for _, subImp := range dep.Imports {
			if sd := loadDep(depDir, subImp, false); sd != nil {
				return sd
			}
		}
		// Verify that c.Deps pins every direct import of dep to the exact loaded cert_hash.
		pinnedDeps := make(map[string]string, len(c.Deps))
		for _, cd := range c.Deps {
			pinnedDeps[cd.Package] = cd.CertHash
		}
		expectedDeps := make(map[string]bool, len(dep.Imports))
		for _, subImp := range dep.Imports {
			expectedDeps[subImp.Name] = true
		}
		if len(pinnedDeps) != len(expectedDeps) {
			return diagAt(u.File.Path, imp.Span, "E303_CERT_STALE",
				fmt.Sprintf("certificate of %q pins %d dep(s), expected %d", imp.Name, len(pinnedDeps), len(expectedDeps)))
		}
		for _, subImp := range dep.Imports {
			subCert, okSub := certs[subImp.Name]
			if !okSub || pinnedDeps[subImp.Name] != subCert.CertHash {
				return diagAt(u.File.Path, imp.Span, "E303_CERT_STALE",
					fmt.Sprintf("certificate of %q pins stale or mismatched dependency %q", imp.Name, subImp.Name))
			}
		}
		if d := mergePackage(u.File, dep, imp); d != nil {
			return d
		}
		if direct && !directAdded[imp.Name] {
			directAdded[imp.Name] = true
			u.Deps = append(u.Deps, Dep{Package: imp.Name, CertHash: c.CertHash})
		}
		return nil
	}
	for _, imp := range u.File.Imports {
		if d := loadDep(base, imp, true); d != nil {
			return nil, d, nil
		}
	}
	if d := lowerUnit(u.File); d != nil {
		return nil, d, nil
	}
	return u, nil, nil
}

// AionMod represents a project-root `aion.mod` manifest.
type AionMod struct {
	Root       string
	Module     string
	AionVer    string
	AutoCerts  bool
	StrictCaps bool
	Replaces   map[string]string // import prefix -> absolute local directory
	Requires   []ModRequire      // pinned/remote Git module dependencies
}

// modDeclaresStrictCaps reports whether the aion.mod of the module rooted at modRoot says
// `caps strict`; an aion.mod above modRoot does not count.
func modDeclaresStrictCaps(modRoot string) bool {
	m, ok := findAionMod(modRoot)
	if !ok {
		return false
	}
	a, _ := filepath.Abs(modRoot)
	return m.StrictCaps && filepath.Clean(m.Root) == filepath.Clean(a)
}

// checkFileCaps checks f in strict capability mode when strict, --strict-caps or f's own
// shape asks for it.
func checkFileCaps(f *File, strict bool) *Diagnostic {
	return checkFileEx(f, strict || strictCapsFlag || f.Sandbox != nil || hasOSMain(f))
}

// findAionMod walks upward from targetPath looking for `aion.mod`.
func findAionMod(targetPath string) (*AionMod, bool) {
	abs, err := filepath.Abs(targetPath)
	if err != nil {
		return nil, false
	}
	dir := abs
	if st, err := os.Stat(abs); err == nil && !st.IsDir() {
		dir = filepath.Dir(abs)
	}
	for {
		cand := filepath.Join(dir, "aion.mod")
		if raw, err := os.ReadFile(cand); err == nil {
			m := &AionMod{Root: dir, AutoCerts: true, Replaces: map[string]string{}}
			for _, line := range strings.Split(string(raw), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") {
					continue
				}
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					switch fields[0] {
					case "module":
						m.Module = fields[1]
					case "aion":
						m.AionVer = fields[1]
					case "certs":
						m.AutoCerts = (fields[1] != "manual")
					case "caps":
						m.StrictCaps = (fields[1] == "strict")
					case "replace":
						// Syntax: replace <prefix> => <path>  OR  replace <prefix> <path>
						if len(fields) >= 4 && fields[2] == "=>" {
							target := fields[3]
							if !filepath.IsAbs(target) {
								target = filepath.Join(dir, filepath.FromSlash(target))
							}
							m.Replaces[fields[1]] = filepath.Clean(target)
						} else if len(fields) >= 3 {
							target := fields[2]
							if !filepath.IsAbs(target) {
								target = filepath.Join(dir, filepath.FromSlash(target))
							}
							m.Replaces[fields[1]] = filepath.Clean(target)
						}
					case "require":
						// Syntax: require <module_path> <ref> [git_url]
						if len(fields) >= 3 {
							req := ModRequire{Module: fields[1], Ref: fields[2]}
							if len(fields) >= 4 {
								req.URL = fields[3]
							}
							m.Requires = append(m.Requires, req)
						}
					}
				}
			}
			return m, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil, false
}

func autoProveDeps(path string, existingCerts []string) ([]string, func(), *Diagnostic, error) {
	return autoProveDepsWithCache(path, existingCerts, "")
}

func autoProveDepsWithCache(path string, existingCerts []string, cacheDir string) ([]string, func(), *Diagnostic, error) {
	return autoProveDepsWithCacheEx(path, existingCerts, cacheDir, nil)
}

func autoProveDepsWithCacheEx(path string, existingCerts []string, cacheDir string, vpCfg *ViperConfig) ([]string, func(), *Diagnostic, error) {
	return autoProveDepsIn(context.Background(), path, existingCerts, cacheDir, vpCfg, nil)
}

// autoProveDepsSandbox checks and proves the imports of path under sandbox policy pol,
// stopping with ctx's error once ctx is done.
func autoProveDepsSandbox(ctx context.Context, path string, pol *SandboxPolicy) ([]string, func(), *Diagnostic, error) {
	return autoProveDepsIn(ctx, path, nil, "", nil, pol)
}

func autoProveDepsIn(ctx context.Context, path string, existingCerts []string, cacheDir string, vpCfg *ViperConfig, pol *SandboxPolicy) ([]string, func(), *Diagnostic, error) {
	noop := func() {}
	var rootImports []Import
	var base string
	if st, err := os.Stat(path); err != nil {
		return existingCerts, noop, nil, err
	} else if st.IsDir() {
		f, _, d := loadPackage(path)
		if d != nil {
			return existingCerts, noop, d, nil
		}
		rootImports = f.Imports
		base = path
	} else {
		raw, err := os.ReadFile(path)
		if err != nil {
			return existingCerts, noop, nil, err
		}
		f, d := parseFile(path, string(raw))
		if d != nil {
			return existingCerts, noop, d, nil
		}
		rootImports = f.Imports
		base = filepath.Dir(path)
	}
	if len(rootImports) == 0 {
		return existingCerts, noop, nil, nil
	}
	if pol == nil {
		if mod, ok := findAionMod(path); ok {
			if lerr := verifyAionLock(mod); lerr != nil {
				return existingCerts, noop, diagAt(path, Span{}, "E309_LOCK_MISMATCH", lerr.Error()), nil
			}
		}
	}

	have := map[string]bool{}
	haveCertHash := map[string]string{}
	if len(existingCerts) > 0 {
		if certs, err := loadCerts(existingCerts); err == nil {
			for k, c := range certs {
				have[k] = true
				haveCertHash[k] = c.CertHash
			}
		}
	}

	outDir := cacheDir
	cleanup := noop
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return existingCerts, noop, nil, err
		}
	} else {
		tmpDir, err := os.MkdirTemp("", "aion_run_certs_*")
		if err != nil {
			return existingCerts, noop, nil, err
		}
		outDir = tmpDir
		cleanup = func() { _ = os.RemoveAll(tmpDir) }
	}

	allCerts := append([]string{}, existingCerts...)
	visiting := map[string]bool{}
	var ensureDep func(impBase string, imp Import) (*Diagnostic, error)
	ensureDep = func(impBase string, imp Import) (*Diagnostic, error) {
		if have[imp.Name] {
			return nil, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if visiting[imp.Name] {
			return diagAt(impBase, imp.Span, "E307_PKG_CYCLE",
				fmt.Sprintf("circular package import detected involving %q", imp.Path)), nil
		}
		visiting[imp.Name] = true
		defer delete(visiting, imp.Name)
		var depDir string
		if pol != nil {
			var sd *Diagnostic
			depDir, sd = resolveSandboxImportDir(path, imp, pol)
			if sd != nil {
				return sd, nil
			}
		} else {
			depDir = resolveImportDir(impBase, imp.Path)
		}
		depFile, depHash, d := loadPackage(depDir)
		if d != nil {
			return d, nil
		}
		for _, sub := range depFile.Imports {
			if sd, err := ensureDep(depDir, sub); sd != nil || err != nil {
				return sd, err
			}
		}
		shortHash := strings.TrimPrefix(depHash, "sha256:")
		if len(shortHash) > 16 {
			shortHash = shortHash[:16]
		}
		certPath := filepath.Join(outDir, imp.Name+"_"+shortHash+".cert.json")
		du, dd, err := loadUnitIn(depDir, allCerts, pol)
		if err != nil || dd != nil {
			return dd, err
		}
		// A dependency is checked standalone without the policy: unused std/* helpers (e.g.
		// std/fs.write_file under --dir-ro) must not reject the import. The root unit's check
		// enforces the policy on every transitively reachable imported function.
		du.File.Sandbox = nil
		cd := checkFileEx(du.File, false)
		if cd != nil {
			return cd, nil
		}
		obs, pd := proveFileCtx(ctx, du.File)
		if pd != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return pd, nil
		}
		if vpCfg == nil || !vpCfg.Enabled {
			if nd := refuseNopanic(du.File); nd != nil {
				return nd, nil
			}
		}
		var certBytes []byte
		if vpCfg != nil && vpCfg.Enabled {
			needsTier2 := false
			for _, ob := range obs {
				if ob.Status != "proven" {
					needsTier2 = true
					break
				}
			}
			if needsTier2 {
				depCfg := *vpCfg
				depCfg.OnlyFns = nil
				depCfg.Mutate = false
				depCfg.SarifOut = ""
				vpObs, vpInfo, emitted, vpDiag := runViperVerify(du.File, depCfg)
				if vpDiag != nil {
					return vpDiag, nil
				}
				if vpInfo != nil && vpInfo.Verdict == "verified" && vpInfo.Dropped == 0 {
					merged := applyTier2Discharge(obs, vpInfo.VerifiedFns, "viper-"+vpInfo.Backend, vpObs)
					dischargeNopanic(du.File, merged, emitted, vpInfo)
					certBytes = makeCertWithTier2(du, merged, nil, vpInfo)
				}
			}
			if nd := refuseNopanic(du.File); nd != nil {
				return nd, nil
			}
		}
		if len(certBytes) == 0 {
			certBytes = makeCert(du, obs)
		}
		var written Cert
		_ = json.Unmarshal(certBytes, &written)
		if written.Status != "proven" {
			// Never trust or poison cacheDir with an unproven cert; emit to an ephemeral temp file
			// so loadUnit rejects the dependency cleanly with E305_CERT_UNPROVEN.
			tmpDir, terr := os.MkdirTemp("", "aion_unproven_cert_*")
			if terr != nil {
				return nil, terr
			}
			prevClean := cleanup
			cleanup = func() {
				_ = os.RemoveAll(tmpDir)
				prevClean()
			}
			unprovenPath := filepath.Join(tmpDir, imp.Name+"_"+shortHash+".cert.json")
			if err := writeFileAtomic(unprovenPath, certBytes, 0o644); err != nil {
				return nil, err
			}
			allCerts = append(allCerts, unprovenPath)
			have[imp.Name] = true
			haveCertHash[imp.Name] = written.CertHash
			return nil, nil
		}
		// Preserve an existing matching cert on disk (e.g. Ed25519-signed cert in .aion/certs)
		// only when its CertHash matches our fresh live proof.
		keepExisting := false
		if cacheDir != "" {
			if cached, cerr := loadCerts([]string{certPath}); cerr == nil {
				if c, ok := cached[imp.Name]; ok && c.FileHash == depHash && c.CertHash == written.CertHash && c.Status == "proven" {
					keepExisting = true
				}
			}
		}
		if !keepExisting {
			if err := writeFileAtomic(certPath, certBytes, 0o644); err != nil {
				return nil, err
			}
		}
		allCerts = append(allCerts, certPath)
		have[imp.Name] = true
		haveCertHash[imp.Name] = written.CertHash
		return nil, nil
	}

	for _, imp := range rootImports {
		if d, err := ensureDep(base, imp); d != nil || err != nil {
			cleanup()
			return nil, noop, d, err
		}
	}
	return allCerts, cleanup, nil, nil
}

func isPathWithinRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// sandboxStdlibRootForTests replaces the executable's location in `go test`, whose binary
// lives in a build cache; nothing outside tests sets it.
var sandboxStdlibRootForTests string

// resolveFixedStdlibRoot returns the canonical stdlib root directory for sandboxed
// builds. It deliberately ignores AION_STDLIB, aion.mod and the working directory so
// untrusted environments or repositories cannot redirect std/* imports to arbitrary code.
func resolveFixedStdlibRoot() (string, error) {
	var candidates []string
	if sandboxStdlibRootForTests != "" {
		candidates = append(candidates, sandboxStdlibRootForTests)
	} else if exe, err := os.Executable(); err == nil {
		if realExe, err := filepath.EvalSymlinks(exe); err == nil {
			exe = realExe
		}
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "..", "src", "stdlib"),
			filepath.Join(exeDir, "..", "stdlib"),
			filepath.Join(exeDir, "..", "share", "aion", "stdlib"),
			filepath.Join(exeDir, "stdlib"),
		)
	}
	for _, c := range candidates {
		st, err := os.Stat(c)
		if err != nil || !st.IsDir() {
			continue
		}
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			abs = real
		}
		return abs, nil
	}
	return "", fmt.Errorf("could not locate fixed stdlib root for sandbox")
}

// resolveSandboxImportDir restricts sandbox imports strictly to clean `std/<pkg>`
// paths inside the fixed stdlib root, rejecting absolute paths, relative paths,
// `..` traversal, `aion.mod` replaces, and symlink escapes.
func resolveSandboxImportDir(file string, imp Import, pol *SandboxPolicy) (string, *Diagnostic) {
	deny := func(msg, fix string) *Diagnostic {
		return &Diagnostic{
			ErrorCode:     "E108_SANDBOX_CAP_DENIED",
			File:          file,
			Span:          imp.Span,
			Message:       msg,
			SuggestedEdit: fix,
		}
	}
	if !strings.HasPrefix(imp.Path, "std/") {
		return "", deny(
			fmt.Sprintf("sandbox policy only allows standard library imports (`std/...`), not %q", imp.Path),
			"import only `std/...` packages or inline helper functions in sandboxed code",
		)
	}
	if imp.Path == "std/net" && pol != nil && !pol.AllowNet {
		return "", deny(
			"sandbox policy denies importing \"std/net\": Net capability not granted",
			"pass --allow-caps=io,net --allow-net host:port or remove std/net import",
		)
	}
	rel := strings.TrimPrefix(imp.Path, "std/")
	if rel == "" || strings.ContainsAny(rel, "\\\x00") || strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") {
		return "", deny(
			fmt.Sprintf("sandbox policy rejected invalid stdlib import path %q", imp.Path),
			"use a clean `std/<pkg>` import path without traversal or special characters",
		)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", deny(
				fmt.Sprintf("sandbox policy rejected traversal in import path %q", imp.Path),
				"remove `.` and `..` segments from the import path",
			)
		}
		for i := 0; i < len(seg); i++ {
			ch := seg[i]
			ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-'
			if !ok {
				return "", deny(
					fmt.Sprintf("sandbox policy rejected invalid character in import path %q", imp.Path),
					"use only alphanumeric, `_`, or `-` characters in `std/...` import paths",
				)
			}
		}
	}
	stdRoot, err := resolveFixedStdlibRoot()
	if err != nil {
		return "", deny(err.Error(), "ensure the Aion stdlib directory is installed next to aionc")
	}
	candDir := filepath.Join(stdRoot, filepath.FromSlash(rel))
	st, err := os.Stat(candDir)
	if err != nil || !st.IsDir() {
		return "", deny(
			fmt.Sprintf("sandbox stdlib package %q not found under fixed stdlib root", imp.Path),
			"check that the `std/...` package exists in the Aion standard library",
		)
	}
	realDep, err := filepath.EvalSymlinks(candDir)
	if err != nil || !isPathWithinRoot(stdRoot, realDep) {
		return "", deny(
			fmt.Sprintf("sandbox policy rejected symlink escape in import %q", imp.Path),
			"import only genuine standard library packages inside stdlib",
		)
	}
	if entries, err := os.ReadDir(realDep); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".ao") && !strings.HasSuffix(e.Name(), "_test.ao") {
				fp := filepath.Join(realDep, e.Name())
				realFile, rerr := filepath.EvalSymlinks(fp)
				if rerr != nil || !isPathWithinRoot(stdRoot, realFile) {
					return "", deny(
						fmt.Sprintf("sandbox policy rejected symlinked source file in %q", imp.Path),
						"import only genuine standard library packages inside stdlib",
					)
				}
			}
		}
	}
	return realDep, nil
}

// resolveImportDir resolves "std/<pkg>" via AION_STDLIB, ./src/stdlib, or <exe>/../src/stdlib;
// module-prefixed paths via nearest aion.mod; all other imports relative to base.
func resolveImportDir(base, impPath string) string {
	if strings.HasPrefix(impPath, "std/") {
		rel := strings.TrimPrefix(impPath, "std/")
		var candidates []string
		if env := os.Getenv("AION_STDLIB"); env != "" {
			candidates = append(candidates, filepath.Join(env, rel))
		}
		candidates = append(candidates,
			filepath.Join("src", "stdlib", rel),
			filepath.Join("stdlib", rel),
		)
		if exe, err := os.Executable(); err == nil {
			if realExe, rerr := filepath.EvalSymlinks(exe); rerr == nil {
				exe = realExe
			}
			exeDir := filepath.Dir(exe)
			candidates = append(candidates,
				filepath.Join(exeDir, "..", "src", "stdlib", rel),
				filepath.Join(exeDir, "..", "stdlib", rel),
				filepath.Join(exeDir, "..", "share", "aion", "stdlib", rel),
				filepath.Join(exeDir, "stdlib", rel),
			)
		}
		for _, c := range candidates {
			if st, err := os.Stat(c); err == nil && st.IsDir() {
				return c
			}
		}
		return filepath.Join("src", "stdlib", rel)
	}
	if filepath.IsAbs(impPath) {
		return impPath
	}
	if mod, ok := findAionMod(base); ok {
		// Longest matching `replace` prefix wins.
		bestPref := ""
		bestDir := ""
		for pref, dir := range mod.Replaces {
			if impPath == pref || strings.HasPrefix(impPath, pref+"/") {
				if len(pref) > len(bestPref) {
					bestPref = pref
					bestDir = dir
				}
			}
		}
		if bestPref != "" {
			if impPath == bestPref {
				return bestDir
			}
			rel := strings.TrimPrefix(impPath, bestPref+"/")
			return filepath.Join(bestDir, filepath.FromSlash(rel))
		}
		if mod.Module != "" && strings.HasPrefix(impPath, mod.Module+"/") {
			rel := strings.TrimPrefix(impPath, mod.Module+"/")
			return filepath.Join(mod.Root, filepath.FromSlash(rel))
		}
		if lockedDir, okL := resolveLockedImportDir(mod, impPath); okL {
			return lockedDir
		}
	}
	return filepath.Join(base, impPath)
}

// printModGraph walks and prints the resolved package DAG for `aionc mod graph <path>`.
func printModGraph(targetPath string) int {
	var rootImports []Import
	var base, rootName string
	if st, err := os.Stat(targetPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	} else if st.IsDir() {
		f, _, d := loadPackage(targetPath)
		if d != nil {
			printDiagnostic(*d, false)
			return 1
		}
		rootImports = f.Imports
		base = targetPath
		rootName = f.Package
	} else {
		raw, err := os.ReadFile(targetPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		f, d := parseFile(targetPath, string(raw))
		if d != nil {
			printDiagnostic(*d, false)
			return 1
		}
		rootImports = f.Imports
		base = filepath.Dir(targetPath)
		rootName = filepath.Base(targetPath)
	}
	modRoot := ""
	if mod, ok := findAionMod(targetPath); ok {
		modRoot = mod.Root
		fmt.Printf("module %s (root: %s)\n", mod.Module, mod.Root)
	}
	seen := map[string]bool{}
	var walk func(fromName, fromBase string, imps []Import, depth int) int
	walk = func(fromName, fromBase string, imps []Import, depth int) int {
		for _, imp := range imps {
			depDir := resolveImportDir(fromBase, imp.Path)
			depFile, depHash, d := loadPackage(depDir)
			if d != nil {
				printDiagnostic(*d, false)
				return 1
			}
			short := strings.TrimPrefix(depHash, "sha256:")
			if len(short) > 12 {
				short = short[:12]
			}
			cacheTag := "uncached"
			if modRoot != "" {
				fullShort := strings.TrimPrefix(depHash, "sha256:")
				if len(fullShort) > 16 {
					fullShort = fullShort[:16]
				}
				cp := filepath.Join(modRoot, ".aion", "certs", imp.Name+"_"+fullShort+".cert.json")
				if _, err := os.Stat(cp); err == nil {
					cacheTag = "cert-cached"
				}
			}
			fmt.Printf("%s%s -> %s (%s, %s, %s)\n", strings.Repeat("  ", depth), fromName, imp.Path, depDir, short, cacheTag)
			if !seen[depDir] {
				seen[depDir] = true
				if rc := walk(imp.Name, depDir, depFile.Imports, depth+1); rc != 0 {
					return rc
				}
			}
		}
		return 0
	}
	return walk(rootName, base, rootImports, 0)
}

// runModInit creates a canonical `aion.mod` manifest in dir (default ".").
func runModInit(modulePath, dir string) int {
	if strings.TrimSpace(modulePath) == "" {
		fmt.Fprintln(os.Stderr, "usage: aionc mod init <module_path> [dir]")
		return 2
	}
	if err := validateModPath(strings.TrimSpace(modulePath)); err != nil {
		fmt.Fprintf(os.Stderr, "aionc mod init: %v\n", err)
		return 1
	}
	if dir == "" {
		dir = "."
	}
	modFile := filepath.Join(dir, "aion.mod")
	if _, err := os.Stat(modFile); err == nil {
		fmt.Fprintf(os.Stderr, "aionc mod init: %s already exists\n", modFile)
		return 1
	}
	content := fmt.Sprintf("module %s\naion 0.1\ncerts auto\ncaps strict\n", strings.TrimSpace(modulePath))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if err := os.WriteFile(modFile, []byte(content), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Printf("created %s\n", modFile)
	return 0
}

// ModVerifyOpts configures transitive dependency verification (`aionc mod verify`).
type ModVerifyOpts struct {
	UseViper   bool
	ViperCfg   ViperConfig
	PubKeyPath string
	Offline    bool
}

// runModVerify checks every transitive dependency of targetPath against its cached
// `.aion/certs/<pkg>_<hash>.cert.json` certificate (if present) or verifies fresh
// provenance with zero stale/tampered certificates.
func runModVerify(targetPath string) int {
	return runModVerifyWithOpts(targetPath, ModVerifyOpts{})
}

func runModVerifyWithOpts(targetPath string, opts ModVerifyOpts) int {
	var verifyOpts CertVerifyOpts
	verifyOpts.Offline = opts.Offline
	if opts.PubKeyPath != "" {
		pk, err := loadEd25519PublicKey(opts.PubKeyPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		verifyOpts.PubKey = pk
	}
	if opts.Offline && len(verifyOpts.PubKey) == 0 {
		fmt.Fprintln(os.Stderr, "E306_CERT_SIGNATURE_INVALID: mod verify --offline requires --pubkey <pubfile|hex>")
		return 2
	}

	mod, hasMod := findAionMod(targetPath)
	strict := hasMod && mod.StrictCaps
	cacheDir := ""
	if hasMod {
		if lerr := verifyAionLock(mod); lerr != nil {
			fmt.Fprintln(os.Stderr, lerr)
			return 1
		}
		cacheDir = filepath.Join(mod.Root, ".aion", "certs")
	}
	var rootImports []Import
	var base string
	if st, err := os.Stat(targetPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	} else if st.IsDir() {
		f, _, d := loadPackage(targetPath)
		if d != nil {
			printDiagnostic(*d, false)
			return 1
		}
		rootImports = f.Imports
		base = targetPath
	} else {
		raw, err := os.ReadFile(targetPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		f, d := parseFile(targetPath, string(raw))
		if d != nil {
			printDiagnostic(*d, false)
			return 1
		}
		rootImports = f.Imports
		base = filepath.Dir(targetPath)
	}

	verified := 0
	seen := map[string]bool{}
	verifiedCerts := []string{}
	tmpCertDir, err := os.MkdirTemp("", "aion_mod_verify_*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	defer os.RemoveAll(tmpCertDir)
	var walk func(fromBase string, imps []Import) int
	walk = func(fromBase string, imps []Import) int {
		for _, imp := range imps {
			depDir := resolveImportDir(fromBase, imp.Path)
			if seen[depDir] {
				continue
			}
			seen[depDir] = true
			depFile, depHash, d := loadPackage(depDir)
			if d != nil {
				printDiagnostic(*d, false)
				return 1
			}
			if rc := walk(depDir, depFile.Imports); rc != 0 {
				return rc
			}
			// All transitive dependencies of depDir were already verified in post-order above.
			u, d3, err := loadUnit(depDir, verifiedCerts)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			if d3 != nil {
				printDiagnostic(*d3, false)
				return 1
			}
			if cd := checkFileCaps(u.File, strict); cd != nil {
				printDiagnostic(*cd, false)
				return 1
			}
			obs, pd := proveFile(u.File)
			if pd != nil {
				printDiagnostic(*pd, false)
				return 1
			}
			short := strings.TrimPrefix(depHash, "sha256:")
			if len(short) > 16 {
				short = short[:16]
			}
			if cacheDir != "" {
				cp := filepath.Join(cacheDir, imp.Name+"_"+short+".cert.json")
				if _, serr := os.Stat(cp); serr == nil {
					vpCfg := opts.ViperCfg
					if opts.UseViper {
						vpCfg.Enabled = true
					}
					if verr := verifyCertWithOptions(u, obs, cp, GnoproveConfig{}, vpCfg, verifyOpts); verr != nil {
						fmt.Fprintf(os.Stderr, "mod verify FAILED for %s (%s): %v\n", imp.Path, cp, verr)
						return 1
					}
					mode := "cached cert verified"
					if opts.Offline {
						mode = "offline signed cert verified"
					} else if opts.UseViper {
						mode = "cached viper cert verified"
					}
					fmt.Printf("ok  %s (%s, %s)\n", imp.Path, short[:12], mode)
					verifiedCerts = append(verifiedCerts, cp)
					verified++
					continue
				}
			}
			if len(verifyOpts.PubKey) > 0 {
				fmt.Fprintf(os.Stderr, "mod verify FAILED for %s: --pubkey specified but no signed cached cert found in %s\n", imp.Path, cacheDir)
				return 1
			}
			if opts.UseViper {
				vpCfg := opts.ViperCfg
				vpCfg.Enabled = true
				vpObs, vpInfo, emitted, vpDiag := runViperVerify(u.File, vpCfg)
				if vpDiag != nil {
					printDiagnostic(*vpDiag, false)
					return 1
				}
				if vpInfo == nil || vpInfo.Verdict != "verified" || vpInfo.Dropped > 0 {
					fmt.Fprintf(os.Stderr, "mod verify FAILED for %s: viper verification did not achieve verified verdict\n", imp.Path)
					return 1
				}
				obs = applyTier2Discharge(obs, vpInfo.VerifiedFns, "viper-"+vpInfo.Backend, vpObs)
				dischargeNopanic(u.File, obs, emitted, vpInfo)
				if nd := refuseNopanic(u.File); nd != nil {
					printDiagnostic(*nd, false)
					return 1
				}
				c := certForWithTier2(u, obs, nil, vpInfo)
				if c.Status != "proven" {
					fmt.Fprintf(os.Stderr, "mod verify FAILED for %s: status=%s (unknown=%d)\n", imp.Path, c.Status, c.ProverInfo.ObligationsUnknown)
					return 1
				}
				tmpCP := filepath.Join(tmpCertDir, imp.Name+"_"+short+".cert.json")
				_ = writeFileAtomic(tmpCP, makeCertWithTier2(u, obs, nil, vpInfo), 0o644)
				verifiedCerts = append(verifiedCerts, tmpCP)
				fmt.Printf("ok  %s (%s, viper-%s proven, %d fns)\n", imp.Path, short[:12], vpInfo.Backend, len(vpInfo.VerifiedFns))
				verified++
				continue
			}
			if nd := refuseNopanic(u.File); nd != nil {
				printDiagnostic(*nd, false)
				return 1
			}
			c := certFor(u, obs)
			if c.Status != "proven" {
				fmt.Fprintf(os.Stderr, "mod verify FAILED for %s: status=%s (unknown=%d)\n", imp.Path, c.Status, c.ProverInfo.ObligationsUnknown)
				return 1
			}
			tmpCP := filepath.Join(tmpCertDir, imp.Name+"_"+short+".cert.json")
			_ = writeFileAtomic(tmpCP, makeCert(u, obs), 0o644)
			verifiedCerts = append(verifiedCerts, tmpCP)
			fmt.Printf("ok  %s (%s, proven)\n", imp.Path, short[:12])
			verified++
		}
		return 0
	}
	if rc := walk(base, rootImports); rc != 0 {
		return rc
	}
	fmt.Printf("all %d dependencies verified\n", verified)
	return 0
}

// qualify renames a dependency's fns (and its internal calls, contracts, and invariants) to pkg.fn.
// typeNameClash refuses a package whose type has the name of one already
// loaded: types are referenced unqualified, so one would silently replace the other.
func typeNameClash(into, dep *File, imp Import) *Diagnostic {
	owner := map[string]string{}
	for _, t := range typeOwners(into) {
		owner[t[0]] = t[1]
	}
	for _, t := range typeOwners(dep) {
		first, ok := owner[t[0]]
		if !ok {
			continue
		}
		d := diagAt(into.Path, imp.Span, "E312_TYPE_NAME_CLASH",
			fmt.Sprintf("type %q is defined in both package %q and package %q", t[0], first, imp.Name))
		d.SuggestedEdit = fmt.Sprintf("rename one of the two %q types", t[0])
		return d
	}
	return nil
}

// typeOwners lists {type name, package} for every type in f.
func typeOwners(f *File) [][2]string {
	var out [][2]string
	add := func(name, pkg string) {
		if pkg == "" {
			pkg = f.Package
		}
		out = append(out, [2]string{name, pkg})
	}
	for _, d := range f.Structs {
		add(d.Name, d.Pkg)
	}
	for _, d := range f.Enums {
		add(d.Name, d.Pkg)
	}
	for _, d := range f.Interfaces {
		add(d.Name, d.Pkg)
	}
	return out
}

func qualify(dep *File, pkg string) {
	own := map[string]bool{}
	for _, fn := range dep.Funcs {
		if fn.Recv == nil {
			own[fn.Name] = true
		}
	}
	// A package function is named by a call or as a value; a local of that name is neither.
	r := &nameResolver{visit: func(p *string) {
		if own[*p] {
			*p = pkg + "." + *p
		}
	}}
	for _, sd := range dep.Structs {
		for _, inv := range sd.Invariants {
			r.push()
			r.declare(&inv.Binder)
			r.expr(inv.Expr)
			r.pop()
		}
	}
	result := "result" // what `ensures` calls the returned value
	for _, fn := range dep.Funcs {
		r.push()
		r.declare(&result)
		r.fn(fn)
		r.pop()
		if fn.Recv == nil {
			fn.Name = pkg + "." + fn.Name
		}
		fn.Imported = true
	}
}
