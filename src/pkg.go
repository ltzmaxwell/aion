package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Unit is what check/build/verify-cert work on: a file or a package dir,
// plus its certified dependencies merged in under qualified names.
type Unit struct {
	File     *File
	FileHash string
	Deps     []Dep
}

// depRequiredObligations lists what a certificate of package f must hold proven, so it cannot
// leave a promise out: each ensures and preserves (spec-only, ghost and lemma ones too) and each
// lemma body by clause, and a struct-invariant check wherever a function builds such a struct.
// loopFns have loop invariants; they only need some proven obligation.
func depRequiredObligations(f *File) (keys map[string]string, loopFns []string) {
	keys = map[string]string{}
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
	ruled := map[string]bool{}
	for _, sd := range f.Structs {
		if !sd.Imported && len(sd.TypeParams) == 0 && len(sd.Invariants) > 0 {
			ruled[sd.Name] = true
		}
	}
	for _, fn := range f.Funcs {
		if fn.ExternABI != "" || fn.Imported || len(fn.TypeParams) > 0 {
			continue
		}
		clauses := 0
		for _, ct := range fn.Contracts {
			if ct.Kind == "ensures" || ct.Kind == "preserves" {
				keys[fmt.Sprintf("%s:%s:%d:%d", fn.Name, ct.Kind, ct.Span.Line, ct.Span.Col)] =
					fmt.Sprintf("%s of %q at L%d:%d", ct.Kind, fn.Name, ct.Span.Line, ct.Span.Col)
				clauses++
			}
		}
		if fn.Ghost {
			if clauses == 0 {
				keys[fmt.Sprintf("%s:lemma:%d:%d", fn.Name, fn.Span.Line, fn.Span.Col)] = fmt.Sprintf("lemma body of %q", fn.Name)
			}
			continue // the prover does not walk ghost bodies
		}
		if hasLinearInv(fn.Body) {
			loopFns = append(loopFns, fn.Name)
		}
		// Literals in ghost code and loop clauses are not checked at run time, so not here either.
		skip := map[Expr]bool{}
		mark := func(e Expr) { skip[e] = true }
		visitStmts(fn.Body, func(e Expr) {
			if sl, ok := e.(*StructLitExpr); ok && ruled[sl.TypeName] && !skip[e] {
				keys[fmt.Sprintf("%s:struct_invariant:%s", fn.Name, sl.TypeName)] =
					fmt.Sprintf("struct invariant of %s built in %q", sl.TypeName, fn.Name)
			}
		}, func(st Stmt) {
			switch s := st.(type) {
			case *GhostBlockStmt:
				visitStmts(s.Body, mark, nil)
			case *WhileStmt:
				for _, c := range append(append([]Contract{}, s.Invariants...), s.Decreases...) {
					visitExpr(c.Expr, mark, nil)
				}
			}
		})
	}
	return keys, loopFns
}

// depCoverageGap names a required obligation of dep that certificate c does not hold proven.
func depCoverageGap(dep *File, c Cert) string {
	have := map[string]bool{}
	provenFns := map[string]bool{}
	for _, ob := range c.Obligations {
		if ob.Status != "proven" {
			continue
		}
		provenFns[ob.Fn] = true
		have[fmt.Sprintf("%s:%s:%d:%d", ob.Fn, ob.Kind, ob.Line, ob.Col)] = true
		if ob.Kind == "struct_invariant" {
			have[fmt.Sprintf("%s:struct_invariant:%s", ob.Fn, ob.Callee)] = true
		}
	}
	keys, loopFns := depRequiredObligations(dep)
	missing := []string{}
	for k, what := range keys {
		if !have[k] {
			missing = append(missing, what)
		}
	}
	for _, fn := range loopFns {
		if !provenFns[fn] {
			missing = append(missing, fmt.Sprintf("loop invariants of %q", fn))
		}
	}
	if len(missing) == 0 {
		return ""
	}
	sort.Strings(missing)
	return missing[0]
}

// depTier2Gap names how a dependency certificate's Tier-2 claim is weaker than this run
// allows (need: the Viper run of the importing unit, if any), or returns "".
func depTier2Gap(c Cert, need *ViperConfig) string {
	var vp *ViperInfo
	var gp *GnoproveInfo
	if c.ProverInfo != nil {
		vp, gp = c.ProverInfo.Viper, c.ProverInfo.Gnoprove
	}
	for _, ob := range c.Obligations {
		if strings.HasPrefix(ob.Solver, "viper-") && vp == nil || strings.HasPrefix(ob.Solver, "gnoprove-") && gp == nil {
			return fmt.Sprintf("obligation on %q is credited to %s but no such run is recorded", ob.Fn, ob.Solver)
		}
	}
	overflow, vacuity, strictAI := true, true, true
	if need != nil && need.Enabled {
		overflow, vacuity, strictAI = need.CheckOverflow, need.Vacuity, need.StrictAI
	}
	weak := func(tool string, avail bool, verdict string, dropped int, ov, va, sa bool) string {
		if !avail || verdict != "verified" || dropped > 0 {
			return fmt.Sprintf("its %s run is not a complete verified run (available=%v verdict=%q dropped=%d)", tool, avail, verdict, dropped)
		}
		if overflow && !ov || vacuity && !va || strictAI && !sa {
			return fmt.Sprintf("its %s run turned checks off (check_overflow=%v vacuity=%v strict_ai=%v)", tool, ov, va, sa)
		}
		return ""
	}
	if need != nil && need.Enabled {
		if vp == nil {
			return "dependency certificate lacks a verified Tier-2 Viper run required by --viper"
		}
		if need.BackendExplicit && !tier2BackendIs(need.Backend, vp.Backend) {
			return fmt.Sprintf("--viper-backend %s requested but dependency certificate records %q", need.Backend, vp.Backend)
		}
	}
	if vp != nil {
		if w := weak("Viper", vp.Available, vp.Verdict, vp.Dropped, vp.CheckOverflow, vp.Vacuity, vp.StrictAI); w != "" {
			return w
		}
		if len(vp.NotChecked) > 0 {
			return fmt.Sprintf("its Viper run left functions unchecked: %s", strings.Join(vp.NotChecked, ", "))
		}
		if vp.Lean != nil && vp.Lean.PremiseCount > 0 && !vp.Lean.CheckedByLean {
			return fmt.Sprintf("its Viper run records %d Lean premises not checked by Lean", vp.Lean.PremiseCount)
		}
	}
	if gp != nil {
		if w := weak("gnoprove", gp.Available, gp.Verdict, gp.Dropped, gp.CheckOverflow, gp.Vacuity, gp.StrictAI); w != "" {
			return w
		}
	}
	return ""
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

// loadPackage parses every non-test .ao file in dir into one File; the hash covers
// names relative to dir plus bytes, so a relocated copy hashes the same.
func loadPackage(dir string) (*File, string, *Diagnostic) {
	return loadPackageTraced(dir, nil)
}

func loadPackageTraced(dir string, trace *devLoadTrace) (*File, string, *Diagnostic) {
	paths, err := packageSources(dir, false)
	if err != nil {
		code := "E307_PKG_INVALID"
		if errors.Is(err, errCachedSymlink) {
			code = "E309_LOCK_MISMATCH"
		}
		return nil, "", diagAt(dir, Span{}, code, err.Error())
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, "", diagAt(dir, Span{}, "E307_PKG_INVALID", "package directory has no .ao files")
	}
	trace.recordPkgDir(dir, paths)
	name := filepath.Base(filepath.Clean(dir))
	pkg := newFile(dir, name)
	h := sha256.New()
	seenImp := map[string]bool{}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, "", diagAt(p, Span{}, "E307_PKG_INVALID", err.Error())
		}
		trace.recordFile(p, raw)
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

var errCachedSymlink = errors.New("symlinked source file inside a cached module")

// packageSources lists dir's *_test.ao files (tests) or its other .ao files, reading the
// directory itself: a glob would take [ * ? in dir as a pattern and read another directory.
// Only regular files count; in the module cache a symlink is refused (it is not hashed).
func packageSources(dir string, tests bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil // as a glob would: no sources
	}
	cached := inModuleCache(dir)
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".ao") || strings.HasSuffix(name, "_test.ao") != tests || e.IsDir() {
			continue
		}
		p := filepath.Join(dir, name)
		if e.Type()&os.ModeSymlink != 0 {
			if cached {
				return nil, fmt.Errorf("%w: %s", errCachedSymlink, p)
			}
			if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
				return nil, fmt.Errorf("source %s is not a regular file", p)
			}
		} else if !e.Type().IsRegular() {
			return nil, fmt.Errorf("source %s is not a regular file", p)
		}
		out = append(out, p)
	}
	return out, nil
}

// inModuleCache reports whether dir lies in the cache of fetched modules.
func inModuleCache(dir string) bool {
	root, err := aionPkgCacheRoot()
	return err == nil && isPathWithinRoot(canonicalDir(root), canonicalDir(dir))
}

// DepTrust says which dependency certificates loadUnit may take without proving them here.
type DepTrust struct {
	PubKey ed25519.PublicKey // --pubkey: certificates signed with it are taken as given
	Viper  *ViperConfig      // the importing unit's Viper run: dep Tier-2 claims must be as strong
	// inLockCheck: loading a locked package while its aion.lock is checked; skip the lock gate.
	inLockCheck bool
	// trace records exact loader filesystem observations for fail-closed --dev binary caching.
	trace *devLoadTrace
}

// provedHere holds the cert_hash of every proven certificate this process built from its own
// proof; equal hash means equal content, so such a certificate needs no signature.
var provedHere sync.Map

func markProvedHere(c Cert) {
	if c.Status == "proven" && c.CertHash != "" {
		provedHere.Store(c.CertHash, true)
	}
}

func isProvedHere(c Cert) bool {
	_, ok := provedHere.Load(c.CertHash)
	return ok
}

// depCertSignedBy checks c's signature, if it has one: against pub when set, else against the
// key it names (that only finds corruption). It reports whether pub signed c; errors are E306.
func depCertSignedBy(c Cert, pub ed25519.PublicKey) (bool, error) {
	if c.Signature == "" && c.SignerPubKey == "" {
		if len(pub) > 0 {
			return false, fmt.Errorf("certificate of %q is unsigned but --pubkey was given", c.Package)
		}
		return false, nil
	}
	if len(pub) > 0 {
		if err := verifyCertSignature(c, pub); err != nil {
			return false, errors.New(strings.TrimPrefix(err.Error(), "E306_CERT_SIGNATURE_INVALID: "))
		}
		return true, nil
	}
	raw, err := hex.DecodeString(strings.TrimSpace(c.SignerPubKey))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return false, fmt.Errorf("malformed signer_pubkey")
	}
	if err := verifyCertSignature(c, ed25519.PublicKey(raw)); err != nil {
		return false, errors.New(strings.TrimPrefix(err.Error(), "E306_CERT_SIGNATURE_INVALID: "))
	}
	return false, nil
}

// runCerts holds the certs this process made for its dependencies, by the name keepRunCert gives.
var runCerts sync.Map

// keepRunCert keeps raw, the cert in the file path, and returns the name to load it by. The file
// is shared: another run may replace it before this one reads it again.
func keepRunCert(path string, raw []byte) string {
	h := sha256.Sum256(raw)
	name := path + "@" + hex.EncodeToString(h[:])
	runCerts.LoadOrStore(name, raw)
	return name
}

// loadCertList reads each certificate in paths.
func loadCertList(paths []string) ([]Cert, error) {
	var out []Cert
	for _, p := range paths {
		var raw []byte
		if kept, ok := runCerts.Load(p); ok {
			raw = kept.([]byte)
		} else {
			var err error
			if raw, err = os.ReadFile(p); err != nil {
				return nil, err
			}
		}
		var c Cert
		if err := decodeStrictJSON(raw, &c); err != nil {
			return nil, fmt.Errorf("E304_CERT_INVALID: %s: %v", p, err)
		}
		out = append(out, c)
	}
	return out, nil
}

// loadCerts reads certificates by package name; two different ones for one name are refused,
// since either could be taken.
func loadCerts(paths []string) (map[string]Cert, error) {
	list, err := loadCertList(paths)
	if err != nil {
		return nil, err
	}
	certs := map[string]Cert{}
	for _, c := range list {
		if prev, ok := certs[c.Package]; ok && prev.CertHash != c.CertHash {
			return nil, fmt.Errorf("E304_CERT_INVALID: two different certificates name package %q", c.Package)
		}
		certs[c.Package] = c
	}
	return certs, nil
}

// canonicalDir is dir made absolute with symlinks resolved: the identity of a package.
func canonicalDir(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

// certCachePath is where the cert of package pkg (sources srcHash) at dir is kept in cacheDir:
// the whole source hash and a hash of the canonical dir keep two packages out of one file.
func certCachePath(cacheDir, pkg, srcHash, dir string) string {
	key := sha256.Sum256([]byte(canonicalDir(dir)))
	name := fmt.Sprintf("%s_%s_%s.cert.json", pkg, strings.TrimPrefix(srcHash, "sha256:"), hex.EncodeToString(key[:8]))
	return filepath.Join(cacheDir, name)
}

// pkgNameClash refuses a second directory for package name: calls name a package by its
// short name only, so two would merge under one qualifier.
func pkgNameClash(nameDir map[string]string, file string, imp Import, dir string) *Diagnostic {
	if prev, ok := nameDir[imp.Name]; ok && prev != dir {
		d := diagAt(file, imp.Span, "E307_PKG_INVALID",
			fmt.Sprintf("two different packages are named %q: %s and %s", imp.Name, prev, dir))
		d.SuggestedEdit = fmt.Sprintf("rename one of the two %q packages", imp.Name)
		return d
	}
	nameDir[imp.Name] = dir
	return nil
}

// loadUnit loads path (file or package dir) and each import, taking the import's dep cert
// once it matches the dependency sources and was proved in this process.
func loadUnit(path string, depCerts []string) (*Unit, *Diagnostic, error) {
	return loadUnitTrusted(path, depCerts, nil, DepTrust{})
}

// loadUnitIn is loadUnit under sandbox policy pol (nil: none). Imports then resolve only
// inside the fixed stdlib, and the unit carries pol into check and codegen.
func loadUnitIn(path string, depCerts []string, pol *SandboxPolicy) (*Unit, *Diagnostic, error) {
	return loadUnitTrusted(path, depCerts, pol, DepTrust{})
}

// loadUnitTrusted is loadUnitIn that also takes dep certs signed with trust.PubKey.
func loadUnitTrusted(path string, depCerts []string, pol *SandboxPolicy, trust DepTrust) (*Unit, *Diagnostic, error) {
	u := &Unit{}
	if trust.trace != nil {
		findAionModTraced(path, trust.trace)
		if inModuleCache(path) {
			trust.trace.ineligible = true
		}
	}
	if st, err := os.Stat(path); err != nil {
		return nil, nil, err
	} else if st.IsDir() {
		f, hash, d := loadPackageTraced(path, trust.trace)
		if d != nil {
			return nil, d, nil
		}
		u.File, u.FileHash = f, hash
	} else {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		trust.trace.recordFile(path, raw)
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
	if pol == nil && !trust.inLockCheck {
		if d := lockGate(path); d != nil {
			return nil, d, nil
		}
	}
	certList, err := loadCertList(depCerts)
	if err != nil {
		return nil, nil, err
	}
	byName := map[string][]Cert{}
	for _, c := range certList {
		byName[c.Package] = append(byName[c.Package], c)
	}
	base := path
	if st, _ := os.Stat(path); !st.IsDir() {
		base = filepath.Dir(path)
	}
	// Packages are keyed by directory; certs (one per name, see pkgNameClash) by name.
	loaded := map[string]bool{}
	nameDir := map[string]string{}
	certs := map[string]Cert{}
	directAdded := map[string]bool{}
	var loadDep func(impBase string, imp Import, direct bool) *Diagnostic
	loadDep = func(impBase string, imp Import, direct bool) *Diagnostic {
		if len(byName[imp.Name]) == 0 {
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
			var rerr error
			if depDir, rerr = resolveImportDirCheckedTraced(impBase, imp.Path, trust.trace); rerr != nil {
				return diagAt(u.File.Path, imp.Span, "E307_PKG_INVALID", rerr.Error())
			}
			if trust.trace != nil {
				if inModuleCache(depDir) {
					trust.trace.ineligible = true
				}
				findAionModTraced(depDir, trust.trace)
			}
			if !trust.inLockCheck {
				if d := lockGate(depDir); d != nil {
					return d
				}
			}
		}
		key := canonicalDir(depDir)
		if cd := pkgNameClash(nameDir, u.File.Path, imp, key); cd != nil {
			return cd
		}
		if loaded[key] {
			if direct && !directAdded[imp.Name] {
				if c, ok := certs[imp.Name]; ok {
					directAdded[imp.Name] = true
					u.Deps = append(u.Deps, Dep{Package: imp.Name, CertHash: c.CertHash})
				}
			}
			return nil
		}
		dep, hash, d := loadPackageTraced(depDir, trust.trace)
		if d != nil {
			return d
		}
		var c Cert
		var match []Cert
		for _, cand := range byName[imp.Name] {
			if cand.FileHash == hash && (len(match) == 0 || cand.CertHash != match[0].CertHash) {
				match = append(match, cand)
			}
		}
		switch len(match) {
		case 0:
			return diagAt(u.File.Path, imp.Span, "E303_CERT_STALE",
				fmt.Sprintf("package %q sources (%s) do not match its certificate (%s)", imp.Name, hash, byName[imp.Name][0].FileHash))
		case 1:
			c = match[0]
		default:
			return diagAt(u.File.Path, imp.Span, "E304_CERT_INVALID",
				fmt.Sprintf("two different certificates match the sources of package %q", imp.Name))
		}
		certs[imp.Name] = c
		if err := certSelfCheck(c); err != nil {
			return diagAt(u.File.Path, imp.Span, "E304_CERT_INVALID", fmt.Sprintf("certificate of %q: %v", imp.Name, err))
		}
		if c.Package != dep.Package {
			return diagAt(u.File.Path, imp.Span, "E304_CERT_INVALID",
				fmt.Sprintf("certificate names package %q, but the sources of %q are package %q", c.Package, imp.Name, dep.Package))
		}
		signed, serr := depCertSignedBy(c, trust.PubKey)
		if serr != nil && !isProvedHere(c) {
			return diagAt(u.File.Path, imp.Span, "E306_CERT_SIGNATURE_INVALID", fmt.Sprintf("certificate of %q: %v", imp.Name, serr))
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
		if gap := depTier2Gap(c, trust.Viper); gap != "" {
			return diagAt(u.File.Path, imp.Span, "E305_CERT_UNPROVEN", fmt.Sprintf("certificate of %q: %s", imp.Name, gap))
		}
		if gap := depCoverageGap(dep, c); gap != "" {
			return diagAt(u.File.Path, imp.Span, "E304_CERT_INVALID",
				fmt.Sprintf("certificate of %q does not hold the %s proven", imp.Name, gap))
		}
		if c.ProverInfo != nil && c.ProverInfo.Viper != nil {
			if gap := depViperFnCoverageGap(dep, c.ProverInfo.Viper); gap != "" {
				return diagAt(u.File.Path, imp.Span, "E305_CERT_UNPROVEN",
					fmt.Sprintf("certificate of %q: %s", imp.Name, gap))
			}
		}
		loaded[key] = true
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
		// Last, so a forged cert is named by what is wrong with it.
		if !signed && !isProvedHere(c) {
			return diagAt(u.File.Path, imp.Span, "E306_CERT_SIGNATURE_INVALID",
				fmt.Sprintf("certificate of %q is neither signed with --pubkey nor proved again here; drop --no-auto-certs or sign it", imp.Name))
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

// depViperFnCoverageGap checks that every concrete non-extern function in dep's source
// (including methods on value/Ref receivers, lemmas, and @pure ghost functions) appears in
// vp.VerifiedFns, matching viper_emit.go's exact emission set and closing the gap where a
// crafted cert leaves a function absent from both VerifiedFns and NotChecked.
// Generic templates (len(fn.TypeParams) > 0, which parser.go populates for both generic
// functions and generic-receiver methods) are skipped because they are never emitted as
// templates and every monomorphized instantiation in an importer gets Imported=false
// (generics.go) and is verified by the importer itself.
func depViperFnCoverageGap(dep *File, vp *ViperInfo) string {
	if dep == nil || vp == nil {
		return ""
	}
	verified := make(map[string]bool, len(vp.VerifiedFns))
	for _, nm := range vp.VerifiedFns {
		verified[nm] = true
	}
	var missing []string
	for _, fn := range dep.Funcs {
		if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
			continue
		}
		if viperSkipsMain(dep, fn) {
			continue
		}
		name := fn.Name
		if fn.Recv != nil && !strings.Contains(name, ".") {
			name = methodName(fn.Recv.Type, name)
		}
		if !verified[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	sort.Strings(missing)
	return fmt.Sprintf("its Viper run did not verify function %q", missing[0])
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
	BadRequire string            // first malformed `require` line, refused by lock checks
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
	return checkAndLowerCaps(f, strict)
}

// findAionMod walks upward from targetPath looking for `aion.mod`.
func findAionMod(targetPath string) (*AionMod, bool) {
	return findAionModTraced(targetPath, nil)
}

func findAionModTraced(targetPath string, trace *devLoadTrace) (*AionMod, bool) {
	abs, err := filepath.Abs(targetPath)
	if err != nil {
		return nil, false
	}
	dir := abs
	if st, err := os.Stat(abs); err == nil && !st.IsDir() {
		dir = filepath.Dir(abs)
	}
	// A fetched module sees only aion.mod files inside its own snapshot, without their replaces.
	up := -1
	snap, inCache := cachedModuleSnapshot(dir)
	if inCache {
		if trace != nil {
			trace.ineligible = true
		}
		rel, _ := filepath.Rel(snap, realPath(dir))
		up = 0
		if rel != "." {
			up = len(strings.Split(rel, string(filepath.Separator)))
		}
	}
	for {
		cand := filepath.Join(dir, "aion.mod")
		if raw, err := os.ReadFile(cand); err == nil {
			trace.recordModFile(cand, raw)
			lockPath := filepath.Join(dir, "aion.lock")
			if lraw, lerr := os.ReadFile(lockPath); lerr == nil {
				trace.recordModFile(lockPath, lraw)
			} else if os.IsNotExist(lerr) {
				trace.recordMissing(lockPath)
			} else if trace != nil {
				trace.ineligible = true
			}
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
						if len(fields) == 3 || len(fields) == 4 {
							req := ModRequire{Module: fields[1], Ref: fields[2]}
							if len(fields) == 4 {
								req.URL = fields[3]
							}
							m.Requires = append(m.Requires, req)
						} else if m.BadRequire == "" {
							m.BadRequire = line
						}
					}
				}
			}
			if inCache {
				m.Replaces = map[string]string{}
			}
			if trace != nil && (len(m.Requires) > 0 || m.BadRequire != "") {
				trace.ineligible = true
			}
			return m, true
		} else if os.IsNotExist(err) {
			trace.recordMissing(cand)
		} else if trace != nil {
			trace.ineligible = true
		}
		parent := filepath.Dir(dir)
		if parent == dir || up == 0 {
			break
		}
		up--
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
	return autoProveDepsKeyed(ctx, path, existingCerts, cacheDir, vpCfg, pol, nil)
}

type stdOnlyKey struct{} // a context value: prove only imports of the standard library

// autoProveDepsKeyed proves the imports of path that have no cert signed with pub among
// existingCerts. Any other given cert only pins its package: the dependency is proved again
// here, and a cert made for other sources is refused.
func autoProveDepsKeyed(ctx context.Context, path string, existingCerts []string, cacheDir string, vpCfg *ViperConfig, pol *SandboxPolicy, pub ed25519.PublicKey) ([]string, func(), *Diagnostic, error) {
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
	if ctx.Value(stdOnlyKey{}) != nil {
		rootImports = slices.DeleteFunc(slices.Clone(rootImports), func(imp Import) bool { return !strings.HasPrefix(imp.Path, "std/") })
	}
	if len(rootImports) == 0 {
		return existingCerts, noop, nil, nil
	}
	inLockCheck := ctx.Value(lockCheckKey{}) != nil
	if pol == nil && !inLockCheck {
		if d := lockGate(path); d != nil {
			return existingCerts, noop, d, nil
		}
	}

	have := map[string]bool{}
	pinned := map[string]Cert{}
	var trusted []string
	for _, p := range existingCerts {
		certs, err := loadCerts([]string{p})
		if err != nil {
			return existingCerts, noop, nil, err
		}
		for k, c := range certs {
			signed, serr := depCertSignedBy(c, pub)
			if serr != nil {
				return existingCerts, noop, diagAt(p, Span{}, "E306_CERT_SIGNATURE_INVALID", fmt.Sprintf("--dep-cert %s: %v", p, serr)), nil
			}
			if signed {
				have[k] = true
				trusted = append(trusted, p)
			} else {
				pinned[k] = c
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

	allCerts := trusted
	// have: names with a signed cert; done and visiting: package dirs.
	done := map[string]bool{}
	visiting := map[string]bool{}
	nameDir := map[string]string{}
	var ensureDep func(impBase string, imp Import) (*Diagnostic, error)
	ensureDep = func(impBase string, imp Import) (*Diagnostic, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var depDir string
		if pol != nil {
			var sd *Diagnostic
			depDir, sd = resolveSandboxImportDir(path, imp, pol)
			if sd != nil {
				return sd, nil
			}
		} else {
			var rerr error
			if depDir, rerr = resolveImportDirChecked(impBase, imp.Path); rerr != nil {
				return diagAt(impBase, imp.Span, "E307_PKG_INVALID", rerr.Error()), nil
			}
			if !inLockCheck {
				if d := lockGate(depDir); d != nil {
					return d, nil
				}
			}
		}
		key := canonicalDir(depDir)
		if cd := pkgNameClash(nameDir, impBase, imp, key); cd != nil {
			return cd, nil
		}
		if have[imp.Name] || done[key] {
			return nil, nil
		}
		if visiting[key] {
			return diagAt(impBase, imp.Span, "E307_PKG_CYCLE",
				fmt.Sprintf("circular package import detected involving %q", imp.Path)), nil
		}
		visiting[key] = true
		defer delete(visiting, key)
		depFile, depHash, d := loadPackage(depDir)
		if d != nil {
			return d, nil
		}
		if pc, ok := pinned[imp.Name]; ok && pc.FileHash != depHash {
			return diagAt(impBase, imp.Span, "E303_CERT_STALE",
				fmt.Sprintf("--dep-cert for %q was made for other sources (%s, now %s)", imp.Name, pc.FileHash, depHash)), nil
		}
		for _, sub := range depFile.Imports {
			if sd, err := ensureDep(depDir, sub); sd != nil || err != nil {
				return sd, err
			}
		}
		certPath := certCachePath(outDir, depFile.Package, depHash, depDir)
		du, dd, err := loadUnitTrusted(depDir, allCerts, pol, DepTrust{PubKey: pub, Viper: vpCfg, inLockCheck: inLockCheck})
		if err != nil || dd != nil {
			return dd, err
		}
		// A dependency is checked standalone without the policy: unused std/* helpers (e.g.
		// std/fs.write_file under --dir-ro) must not reject the import. The root unit's check
		// enforces the policy on every transitively reachable imported function.
		du.File.Sandbox = nil
		depCfg := ctxCompilerConfig(ctx)
		depCfg.StrictCaps = false
		du.File.SetCfg(depCfg)
		cd := checkAndLowerEx(du.File, false)
		if cd != nil {
			return cd, nil
		}
		var depStore *IncStore
		if pol == nil && !depCfg.NoCache {
			depStore = openIncStore(depDir)
		}
		obs, _, pd := proveFileCtxWithCache(ctx, du.File, depStore, false)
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
			unprovenPath := certCachePath(tmpDir, depFile.Package, depHash, depDir)
			if err := writeFileAtomic(unprovenPath, certBytes, 0o644); err != nil {
				return nil, err
			}
			allCerts = append(allCerts, unprovenPath)
			done[key] = true
			return nil, nil
		}
		// Preserve an existing matching cert on disk (e.g. Ed25519-signed cert in .aion/certs)
		// only when its CertHash matches our fresh live proof.
		keepExisting := false
		if cacheDir != "" {
			var c Cert
			if raw, rerr := os.ReadFile(certPath); rerr == nil && decodeStrictJSON(raw, &c) == nil && c.Package == imp.Name &&
				c.FileHash == depHash && c.CertHash == written.CertHash && c.Status == "proven" && certSelfCheck(c) == nil {
				keepExisting, certBytes = true, raw
			}
		}
		if !keepExisting {
			if err := writeFileAtomic(certPath, certBytes, 0o644); err != nil {
				return nil, err
			}
		}
		if cacheDir != "" {
			certPath = keepRunCert(certPath, certBytes)
		}
		allCerts = append(allCerts, certPath)
		done[key] = true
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

// resolveImportDir is resolveImportDirChecked for callers without a diagnostic: a refused
// import maps to a directory that cannot exist, so loading it fails.
func resolveImportDir(base, impPath string) string {
	dir, err := resolveImportDirChecked(base, impPath)
	if err != nil {
		return filepath.Join(os.DevNull, "refused-import")
	}
	return dir
}

// cleanSubpath refuses empty, `.` and `..` segments in the part of an import path below a
// std/, replace or module prefix, so it cannot climb out of the directory it maps to.
func cleanSubpath(impPath, rel string) error {
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "\\\x00") {
			return fmt.Errorf("import %q has an invalid path segment %q", impPath, seg)
		}
	}
	return nil
}

// resolveImportDirChecked resolves "std/<pkg>" via AION_STDLIB, ./src/stdlib, or <exe>/../src/stdlib;
// module-prefixed paths via nearest aion.mod; all other imports relative to base. An import
// from a fetched module (in the package cache) must stay inside that module's snapshot or be
// a locked package; absolute imports and its own replace directives are not honoured there.
func resolveImportDirChecked(base, impPath string) (string, error) {
	return resolveImportDirCheckedTraced(base, impPath, nil)
}

func resolveImportDirCheckedTraced(base, impPath string, trace *devLoadTrace) (string, error) {
	if strings.HasPrefix(impPath, "std/") {
		rel := strings.TrimPrefix(impPath, "std/")
		if err := cleanSubpath(impPath, rel); err != nil {
			return "", err
		}
		var candidates []string
		if env := os.Getenv("AION_STDLIB"); env != "" {
			candidates = append(candidates, filepath.Join(env, rel))
		}
		// Prefer stdlib shipped beside the running aionc executable so an untrusted
		// repo's `./stdlib/` cannot shadow the standard library; fall back to CWD
		// paths for `go test` / in-tree development binaries.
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
		candidates = append(candidates,
			filepath.Join("src", "stdlib", rel),
			filepath.Join("stdlib", rel),
		)
		for _, c := range candidates {
			if st, err := os.Stat(c); err == nil && st.IsDir() {
				return c, nil
			} else if os.IsNotExist(err) {
				trace.recordMissing(c)
			} else if trace != nil {
				trace.ineligible = true
			}
		}
		return filepath.Join("src", "stdlib", rel), nil
	}
	snap, inCache := cachedModuleSnapshot(base)
	if inCache && trace != nil {
		trace.ineligible = true
	}
	if filepath.IsAbs(impPath) {
		if inCache {
			return "", fmt.Errorf("absolute import %q is not allowed in a fetched module", impPath)
		}
		return impPath, nil
	}
	dir := filepath.Join(base, impPath)
	if mod, ok := findAionModTraced(base, trace); ok {
		// Longest matching `replace` prefix wins (findAionMod drops them for fetched modules).
		bestPref := ""
		bestDir := ""
		for pref, d := range mod.Replaces {
			if impPath == pref || strings.HasPrefix(impPath, pref+"/") {
				if len(pref) > len(bestPref) {
					bestPref = pref
					bestDir = d
				}
			}
		}
		if bestPref != "" {
			if impPath == bestPref {
				return bestDir, nil
			}
			rel := strings.TrimPrefix(impPath, bestPref+"/")
			if err := cleanSubpath(impPath, rel); err != nil {
				return "", err
			}
			return filepath.Join(bestDir, filepath.FromSlash(rel)), nil
		}
		if mod.Module != "" && strings.HasPrefix(impPath, mod.Module+"/") {
			rel := strings.TrimPrefix(impPath, mod.Module+"/")
			if err := cleanSubpath(impPath, rel); err != nil {
				return "", err
			}
			dir = filepath.Join(mod.Root, filepath.FromSlash(rel))
		} else if lockedDir, okL := resolveLockedImportDir(mod, impPath); okL {
			if trace != nil {
				trace.ineligible = true
			}
			return lockedDir, nil // confined to its own snapshot by resolveLockedPkgDir
		}
	}
	if inCache && !isPathWithinRoot(snap, realPath(dir)) {
		return "", fmt.Errorf("import %q resolves outside the fetched module (%s)", impPath, snap)
	}
	return dir, nil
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
			depDir, rerr := resolveImportDirChecked(fromBase, imp.Path)
			if rerr != nil {
				printDiagnostic(*diagAt(fromBase, imp.Span, "E307_PKG_INVALID", rerr.Error()), false)
				return 1
			}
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
				cp := certCachePath(filepath.Join(modRoot, ".aion", "certs"), depFile.Package, depHash, depDir)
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
	// Lstat and O_EXCL: a symlink named aion.mod, even a dangling one, is never written through.
	if _, err := os.Lstat(modFile); err == nil {
		fmt.Fprintf(os.Stderr, "aionc mod init: %s already exists\n", modFile)
		return 1
	}
	content := fmt.Sprintf("module %s\naion 0.1\ncerts auto\ncaps strict\n", strings.TrimSpace(modulePath))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if err := writeNewFile(modFile, []byte(content), 0o644); err != nil {
		if errors.Is(err, fs.ErrExist) {
			fmt.Fprintf(os.Stderr, "aionc mod init: %s already exists\n", modFile)
			return 1
		}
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
			depDir, rerr := resolveImportDirChecked(fromBase, imp.Path)
			if rerr != nil {
				printDiagnostic(*diagAt(fromBase, imp.Span, "E307_PKG_INVALID", rerr.Error()), false)
				return 1
			}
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
			depTrust := DepTrust{PubKey: verifyOpts.PubKey}
			if opts.UseViper {
				vpNeed := opts.ViperCfg
				vpNeed.Enabled = true
				depTrust.Viper = &vpNeed
			}
			u, d3, err := loadUnitTrusted(depDir, verifiedCerts, nil, depTrust)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			if d3 != nil {
				printDiagnostic(*d3, false)
				return 1
			}
			if cd := checkAndLowerCaps(u.File, strict); cd != nil {
				printDiagnostic(*cd, false)
				return 1
			}
			obs, pd := proveFile(u.File)
			if pd != nil {
				printDiagnostic(*pd, false)
				return 1
			}
			short := strings.TrimPrefix(depHash, "sha256:")
			if cacheDir != "" {
				cp := certCachePath(cacheDir, depFile.Package, depHash, depDir)
				if _, serr := os.Stat(cp); serr == nil {
					vpCfg := opts.ViperCfg
					if opts.UseViper {
						vpCfg.Enabled = true
					}
					verifiedSnap, verr := verifyCertSnapshot(u, obs, cp, GnoproveConfig{}, vpCfg, verifyOpts)
					if verr != nil {
						fmt.Fprintf(os.Stderr, "mod verify FAILED for %s (%s): %v\n", imp.Path, cp, verr)
						return 1
					}
					if !opts.Offline && verifiedSnap != nil { // proved again just now (verified snapshot, no TOCTOU)
						markProvedHere(*verifiedSnap)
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
				tmpCP := certCachePath(tmpCertDir, depFile.Package, depHash, depDir)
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
			tmpCP := certCachePath(tmpCertDir, depFile.Package, depHash, depDir)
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

type stdlibRelCacheEntry struct {
	rel string
	ok  bool
}

var (
	stdlibCacheMu   sync.RWMutex
	stdlibRootCache = map[string]string{}
	stdlibRelCache  = map[string]stdlibRelCacheEntry{}
)

func canonicalStdlibRoot() string {
	wd, _ := os.Getwd()
	rootKey := sandboxStdlibRootForTests + "\x00" + wd
	stdlibCacheMu.RLock()
	if cached, ok := stdlibRootCache[rootKey]; ok {
		stdlibCacheMu.RUnlock()
		return cached
	}
	stdlibCacheMu.RUnlock()

	resolved := ""
	if stdRoot, err := resolveFixedStdlibRoot(); err == nil && stdRoot != "" {
		resolved = stdRoot
	} else if errDir, err := resolveImportDirChecked("", "std/errors"); err == nil && errDir != "" {
		// Fallback for `go test` binaries whose executable lives in a temp dir:
		// locate the compiler repo's `stdlib/errors` directory and take its parent.
		parent := filepath.Dir(errDir)
		if abs, err := filepath.Abs(parent); err == nil {
			parent = abs
		}
		if real, err := filepath.EvalSymlinks(parent); err == nil {
			parent = real
		}
		resolved = parent
	}
	stdlibCacheMu.Lock()
	stdlibRootCache[rootKey] = resolved
	stdlibCacheMu.Unlock()
	return resolved
}

// canonicalStdlibRel reports whether filePath lies strictly inside the real
// Aion stdlib root, returning its slash-normalized path relative to stdlib.
func canonicalStdlibRel(filePath string) (string, bool) {
	if filePath == "" {
		return "", false
	}
	stdRoot := canonicalStdlibRoot()
	if stdRoot == "" {
		return "", false
	}
	cacheKey := stdRoot + "\x00" + filePath
	stdlibCacheMu.RLock()
	if ent, ok := stdlibRelCache[cacheKey]; ok {
		stdlibCacheMu.RUnlock()
		return ent.rel, ent.ok
	}
	stdlibCacheMu.RUnlock()

	absFile, err := filepath.Abs(filePath)
	if err != nil {
		return "", false
	}
	if realFile, err := filepath.EvalSymlinks(absFile); err == nil {
		absFile = realFile
	}
	rel, err := filepath.Rel(stdRoot, absFile)
	ent := stdlibRelCacheEntry{}
	if err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
		ent = stdlibRelCacheEntry{rel: filepath.ToSlash(rel), ok: true}
	}
	stdlibCacheMu.Lock()
	stdlibRelCache[cacheKey] = ent
	stdlibCacheMu.Unlock()
	return ent.rel, ent.ok
}

func isStdSqliteFile(filePath string) bool {
	rel, ok := canonicalStdlibRel(filePath)
	return ok && strings.HasPrefix(rel, "sqlite/")
}
