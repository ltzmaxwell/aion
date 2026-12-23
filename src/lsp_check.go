package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// lowerPackage runs the steps every freshly parsed package needs before its
// names are qualified and it is merged into its importer.
func lowerPackage(pkg *File) {
	uniqueLocalNames(pkg)
}

// lowerUnit runs the steps between merging the imports and checkFile, in the
// order that makes its input fit for the checker and the provers.
func lowerUnit(f *File) *Diagnostic {
	if f != nil && f.DeriveDiag != nil {
		return f.DeriveDiag
	}
	apartFromOuterNames(f)
	if d := settleTypes(f); d != nil {
		return d
	}
	markOwnPackage(f)
	if d := injectPrelude(f); d != nil {
		return d
	}
	if d := checkTypesApartFromPackages(f); d != nil {
		return d
	}
	if d := checkPrivateUses(f); d != nil {
		return d
	}
	if d := checkMethodHomes(f); d != nil {
		return d
	}
	if d := resolveConsts(f); d != nil {
		return d
	}
	if _, d := expandDerives(f, false); d != nil {
		return d
	}
	if d := monomorphizeFile(f); d != nil {
		return d
	}
	if added, d := expandDerives(f, true); d != nil {
		return d
	} else if added > 0 {
		if d := monomorphizeFile(f); d != nil {
			return d
		}
	}
	if d := validateTryPositions(f); d != nil {
		return d
	}
	orderEffects(f)
	hoistTryAndCoalesce(f)
	return nil
}

// mergePackage adds the lowered package dep to into under the import's name.
// The packages dep imports must have been merged before it.
func mergePackage(into, dep *File, imp Import) *Diagnostic {
	own := dep.Consts
	var all []*ConstDecl
	for _, cd := range into.Consts {
		if strings.Contains(cd.Name, ".") {
			all = append(all, cd)
		}
	}
	dep.Consts = append(all, own...)
	if d := resolveConsts(dep); d != nil {
		return d
	}
	dep.Consts = own
	// A local with the package's name would catch the names that get it as prefix.
	renameLocals(dep, nil, nil, map[string]bool{}, nil, imp.Name)
	if d := qualifyTypes(into, dep, imp.Name); d != nil {
		return d
	}
	qualify(dep, imp.Name)

	have := map[string]bool{}
	for _, cd := range into.Consts {
		have[cd.Name] = true
	}
	for _, cd := range own {
		if q := imp.Name + "." + cd.Name; !have[q] {
			have[q] = true
			into.Consts = append(into.Consts, &ConstDecl{
				Name: q, Type: cd.Type, Init: cd.Init, Iota: cd.Iota, Span: cd.Span, Pkg: cd.Pkg, Imported: true,
			})
		}
	}
	for _, sd := range dep.Structs {
		sd.Imported = true
	}
	for _, ed := range dep.Enums {
		ed.Imported = true
		if imp.Path == stdResultPkg {
			markStdResult(ed)
		}
	}
	for _, id := range dep.Interfaces {
		id.Imported = true
	}
	into.Structs = append(into.Structs, dep.Structs...)
	into.Enums = append(into.Enums, dep.Enums...)
	into.Interfaces = append(into.Interfaces, dep.Interfaces...)
	haveFn := map[string]bool{}
	for _, fn := range into.Funcs {
		haveFn[fn.Name] = true
	}
	for _, fn := range dep.Funcs {
		if !haveFn[fn.Name] {
			haveFn[fn.Name] = true
			into.Funcs = append(into.Funcs, fn)
		}
	}
	return nil
}

// parsePackageTexts parses a package given as path -> text.
func parsePackageTexts(path, name string, texts map[string]string) (*File, *Diagnostic) {
	pkg := &File{Path: path, Package: name}
	paths := make([]string, 0, len(texts))
	for p := range texts {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	seen := map[string]bool{}
	for _, p := range paths {
		f, d := parseFile(p, texts[p])
		if d != nil {
			return nil, d
		}
		for _, imp := range f.Imports {
			if !seen[imp.Path] {
				seen[imp.Path] = true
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
	return pkg, nil
}

// packageTexts reads the non-test files of dir, taking the editor's text for
// each open file.
func (ws *LSPWorkspace) packageTexts(dir string) map[string]string {
	out := map[string]string{}
	paths, _ := packageSources(dir, false)
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	for _, p := range paths {
		if doc := ws.docs[p]; doc != nil && doc.Open {
			out[p] = doc.Text
		} else if raw, err := os.ReadFile(p); err == nil {
			out[p] = string(raw)
		}
	}
	for p, doc := range ws.docs {
		if doc.Open && filepath.Dir(p) == dir && !strings.HasSuffix(p, "_test.ao") {
			out[p] = doc.Text
		}
	}
	return out
}

// checkDocCertFree reports the first error `aionc check` would find in doc's
// package before proving. Dependencies come from source, without certificates.
func (s *LSPServer) checkDocCertFree(doc *LSPDoc) *Diagnostic {
	_, d := s.checkDocCertFreeWithFile(doc)
	return d
}

// checkDocCertFreeWithFile works on a fresh copy lowered as in loadUnit, so the
// trees used for rename, hover and navigation keep the names the user wrote.
func (s *LSPServer) checkDocCertFreeWithFile(doc *LSPDoc) (*File, *Diagnostic) {
	s.ws.mu.RLock()
	pkg := s.ws.pkgs[s.ws.filePkg[doc.Path]]
	if pkg == nil {
		s.ws.mu.RUnlock()
		return nil, nil
	}
	texts := make(map[string]string, len(pkg.Files))
	for p, d := range pkg.Files {
		texts[p] = d.Text
	}
	s.ws.mu.RUnlock()

	merged, d := parsePackageTexts(doc.Path, pkg.Name, texts)
	if d != nil {
		return nil, d
	}
	loaded := map[string]bool{}
	var load func(base string, imp Import) *Diagnostic
	load = func(base string, imp Import) *Diagnostic {
		if loaded[imp.Name] {
			return nil
		}
		loaded[imp.Name] = true
		dir := s.ws.resolveImportDirWS(base, imp.Path)
		depTexts := s.ws.packageTexts(dir)
		if len(depTexts) == 0 {
			return diagAt(doc.Path, imp.Span, "E307_PKG_INVALID", fmt.Sprintf("package directory %s has no .ao files", dir))
		}
		dep, d := parsePackageTexts(dir, filepath.Base(dir), depTexts)
		if d != nil {
			return d
		}
		for _, sub := range dep.Imports {
			if d := load(dir, sub); d != nil {
				return d
			}
		}
		return mergePackage(merged, dep, imp)
	}
	for _, imp := range append([]Import{}, merged.Imports...) {
		if d := load(pkg.Dir, imp); d != nil {
			return nil, atImport(d, doc, imp)
		}
	}
	if d := lowerUnit(merged); d != nil {
		return nil, d
	}
	strict := hasOSMain(merged)
	if mod, ok := findAionMod(doc.Path); ok && mod.StrictCaps {
		strict = true
	}
	// Errors in sibling files are reported when those files are checked, so
	// their functions only lend their signatures here.
	for _, fn := range merged.Funcs {
		if fn.File != "" && filepath.Clean(fn.File) != filepath.Clean(doc.Path) {
			fn.Imported = true
		}
	}
	if d := checkAndLowerEx(merged, strict); d != nil {
		return nil, d
	}
	return merged, nil
}

// atImport shows an error found in an imported package on the import line of
// doc, since the editor shows only errors that belong to the open file.
func atImport(d *Diagnostic, doc *LSPDoc, imp Import) *Diagnostic {
	if filepath.Clean(d.File) == filepath.Clean(doc.Path) {
		return d
	}
	ast := doc.effectiveAST()
	if ast == nil {
		return d
	}
	for _, own := range ast.Imports {
		if own.Path == imp.Path {
			at := diagAt(doc.Path, own.Span, d.ErrorCode,
				fmt.Sprintf("in imported package %q: %s:%d:%d: %s", imp.Name, d.File, d.Span.Line, d.Span.Col, d.Message))
			at.SuggestedEdit = d.SuggestedEdit
			return at
		}
	}
	return d
}
