package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

func diagAt(file string, sp Span, code, msg string) *Diagnostic {
	return &Diagnostic{ErrorCode: code, File: file, Span: sp, Message: msg}
}

// loadPackage parses every .ao file in dir into one File; the hash covers
// names relative to dir plus bytes, so a relocated copy hashes the same.
func loadPackage(dir string) (*File, string, *Diagnostic) {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.ao"))
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, "", diagAt(dir, Span{}, "E307_PKG_INVALID", "package directory has no .ao files")
	}
	name := filepath.Base(filepath.Clean(dir))
	pkg := &File{Path: dir, Package: name}
	h := sha256.New()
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
		pkg.Imports = append(pkg.Imports, f.Imports...)
		pkg.Structs = append(pkg.Structs, f.Structs...)
		pkg.Enums = append(pkg.Enums, f.Enums...)
		pkg.Interfaces = append(pkg.Interfaces, f.Interfaces...)
		pkg.Funcs = append(pkg.Funcs, f.Funcs...)
	}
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
		h := sha256.Sum256(raw)
		u.File, u.FileHash = f, "sha256:"+hex.EncodeToString(h[:])
	}
	if len(u.File.Imports) == 0 {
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
	var loadDep func(impBase string, imp Import, direct bool) *Diagnostic
	loadDep = func(impBase string, imp Import, direct bool) *Diagnostic {
		if loaded[imp.Name] {
			return nil
		}
		c, ok := certs[imp.Name]
		if !ok {
			return diagAt(u.File.Path, imp.Span, "E306_DEP_CERT_MISSING",
				fmt.Sprintf("no --dep-cert given for imported package %q", imp.Name))
		}
		depDir := resolveImportDir(impBase, imp.Path)
		dep, hash, d := loadPackage(depDir)
		if d != nil {
			return d
		}
		if hash != c.FileHash {
			return diagAt(u.File.Path, imp.Span, "E303_CERT_STALE",
				fmt.Sprintf("package %q sources (%s) do not match its certificate (%s)", imp.Name, hash, c.FileHash))
		}
		if buildCert(c.FileHash, c.Package, c.Deps, c.Obligations).CertHash != c.CertHash {
			return diagAt(u.File.Path, imp.Span, "E304_CERT_INVALID",
				fmt.Sprintf("certificate of %q fails its own cert_hash", imp.Name))
		}
		if c.Status != "proven" {
			return diagAt(u.File.Path, imp.Span, "E305_CERT_UNPROVEN",
				fmt.Sprintf("certificate of %q has status %q", imp.Name, c.Status))
		}
		loaded[imp.Name] = true
		for _, subImp := range dep.Imports {
			if sd := loadDep(depDir, subImp, false); sd != nil {
				return sd
			}
		}
		qualify(dep, imp.Name)
		seenS := map[string]bool{}
		for _, sd := range u.File.Structs {
			seenS[sd.Name] = true
		}
		for _, sd := range dep.Structs {
			sd.Imported = true
			if !seenS[sd.Name] {
				seenS[sd.Name] = true
				u.File.Structs = append(u.File.Structs, sd)
			}
		}
		seenE := map[string]bool{}
		for _, ed := range u.File.Enums {
			seenE[ed.Name] = true
		}
		for _, ed := range dep.Enums {
			ed.Imported = true
			if !seenE[ed.Name] {
				seenE[ed.Name] = true
				u.File.Enums = append(u.File.Enums, ed)
			}
		}
		seenI := map[string]bool{}
		for _, id := range u.File.Interfaces {
			seenI[id.Name] = true
		}
		for _, id := range dep.Interfaces {
			id.Imported = true
			if !seenI[id.Name] {
				seenI[id.Name] = true
				u.File.Interfaces = append(u.File.Interfaces, id)
			}
		}
		seenF := map[string]bool{}
		for _, fn := range u.File.Funcs {
			seenF[fn.Name] = true
		}
		for _, fn := range dep.Funcs {
			if !seenF[fn.Name] {
				seenF[fn.Name] = true
				u.File.Funcs = append(u.File.Funcs, fn)
			}
		}
		if direct {
			u.Deps = append(u.Deps, Dep{Package: imp.Name, CertHash: c.CertHash})
		}
		return nil
	}
	for _, imp := range u.File.Imports {
		if d := loadDep(base, imp, true); d != nil {
			return nil, d, nil
		}
	}
	return u, nil, nil
}

// autoProveDeps recursively proves any imported packages not already supplied in existingCerts
// into a temporary directory (used by `aionc run` for one-command execution like `go run`).
func autoProveDeps(path string, existingCerts []string) ([]string, func(), *Diagnostic, error) {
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

	have := map[string]bool{}
	if len(existingCerts) > 0 {
		if certs, err := loadCerts(existingCerts); err == nil {
			for k := range certs {
				have[k] = true
			}
		}
	}

	tmpDir, err := os.MkdirTemp("", "aion_run_certs_*")
	if err != nil {
		return existingCerts, noop, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }

	allCerts := append([]string{}, existingCerts...)
	visiting := map[string]bool{}
	var ensureDep func(impBase string, imp Import) (*Diagnostic, error)
	ensureDep = func(impBase string, imp Import) (*Diagnostic, error) {
		if have[imp.Name] || visiting[imp.Name] {
			return nil, nil
		}
		visiting[imp.Name] = true
		depDir := resolveImportDir(impBase, imp.Path)
		depFile, _, d := loadPackage(depDir)
		if d != nil {
			return d, nil
		}
		for _, sub := range depFile.Imports {
			if sd, err := ensureDep(depDir, sub); sd != nil || err != nil {
				return sd, err
			}
		}
		du, dd, err := loadUnit(depDir, allCerts)
		if err != nil || dd != nil {
			return dd, err
		}
		if cd := checkFile(du.File); cd != nil {
			return cd, nil
		}
		obs, pd := proveFile(du.File)
		if pd != nil {
			return pd, nil
		}
		certPath := filepath.Join(tmpDir, imp.Name+".cert.json")
		if err := os.WriteFile(certPath, makeCert(du, obs), 0o644); err != nil {
			return nil, err
		}
		allCerts = append(allCerts, certPath)
		have[imp.Name] = true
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

// resolveImportDir resolves "std/<pkg>" via AION_STDLIB, ./src/stdlib, or <exe>/../src/stdlib;
// all other imports resolve relative to the importing file's directory.
func resolveImportDir(base, impPath string) string {
	if strings.HasPrefix(impPath, "std/") {
		rel := strings.TrimPrefix(impPath, "std/")
		var candidates []string
		if env := os.Getenv("AION_STDLIB"); env != "" {
			candidates = append(candidates, filepath.Join(env, rel))
		}
		candidates = append(candidates, filepath.Join("src", "stdlib", rel))
		if exe, err := os.Executable(); err == nil {
			exeDir := filepath.Dir(exe)
			candidates = append(candidates,
				filepath.Join(exeDir, "..", "src", "stdlib", rel),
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
	return filepath.Join(base, impPath)
}

// qualify renames a dependency's fns (and its internal calls) to pkg.fn.
func qualify(dep *File, pkg string) {
	own := map[string]bool{}
	for _, fn := range dep.Funcs {
		if fn.Recv == nil {
			own[fn.Name] = true
		}
	}
	for _, fn := range dep.Funcs {
		if fn.Recv == nil {
			fn.Name = pkg + "." + fn.Name
		}
		fn.Imported = true
		walkCalls(fn.Body, func(c *CallExpr) {
			if own[c.Callee] {
				c.Callee = pkg + "." + c.Callee
			}
		})
	}
}
