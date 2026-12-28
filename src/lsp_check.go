package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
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
	f.unused = unusedVars(f)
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

// fnHasLoopOrSelfCall reports whether fn contains a loop or direct recursive call.
func fnHasLoopOrSelfCall(fn *FnDecl) bool {
	if fn == nil {
		return false
	}
	var walkExpr func(e Expr) bool
	walkExpr = func(e Expr) bool {
		if e == nil {
			return false
		}
		switch x := e.(type) {
		case *CallExpr:
			if x.Callee == fn.Name {
				return true
			}
			for _, a := range x.Args {
				if walkExpr(a.Expr) {
					return true
				}
			}
		case *BinaryExpr:
			return walkExpr(x.Left) || walkExpr(x.Right)
		case *UnaryExpr:
			return walkExpr(x.X)
		case *TryExpr:
			return walkExpr(x.X)
		case *CoalesceExpr:
			return walkExpr(x.Left) || walkExpr(x.Right)
		case *IndexExpr:
			return walkExpr(x.BaseExpr) || walkExpr(x.Index)
		case *FieldExpr:
			return walkExpr(x.X)
		}
		return false
	}
	var walkStmts func(ss []Stmt) bool
	walkStmts = func(ss []Stmt) bool {
		for _, st := range ss {
			switch s := st.(type) {
			case *WhileStmt:
				return true
			case *IfStmt:
				if walkExpr(s.Cond) || walkStmts(s.Then) || walkStmts(s.Else) {
					return true
				}
			case *WithStmt:
				if walkStmts(s.Body) {
					return true
				}
			case *RegionStmt:
				if walkStmts(s.Body) {
					return true
				}
			case *MatchStmt:
				if walkExpr(s.Expr) {
					return true
				}
				for _, arm := range s.Arms {
					if walkStmts(arm.Body) {
						return true
					}
				}
			case *SwitchStmt:
				if walkExpr(s.Expr) {
					return true
				}
				for _, c := range s.Cases {
					if walkStmts(c.Body) {
						return true
					}
				}
			case *ReturnStmt:
				if walkExpr(s.Value) {
					return true
				}
				for _, v := range s.Values {
					if walkExpr(v) {
						return true
					}
				}
			case *VarDeclStmt:
				if walkExpr(s.Init) {
					return true
				}
			case *AssignStmt:
				if walkExpr(s.Value) {
					return true
				}
			case *ExprStmt:
				if walkExpr(s.Expr) {
					return true
				}
			}
		}
		return false
	}
	return walkStmts(fn.Body)
}

// computeLSPProofHints runs the fast built-in Tier-1 prover (no Z3 subprocesses, 250ms budget)
// on a private checked+lowered *File copy and produces an immutable per-function summary map.
func computeLSPProofHints(merged *File, docPath string) map[string]LSPFnProofSummary {
	if merged == nil || merged.Meaning == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(withNoZ3(context.Background()), 250*time.Millisecond)
	defer cancel()
	obs, d := proveFileCtx(ctx, merged)
	if d != nil || ctx.Err() != nil {
		// Return hints only on clean, non-timed-out Tier-1 runs.
		return nil
	}
	alwaysEndsSet := map[string]bool{}
	alwaysEnds, _ := endsOf(merged)
	for _, nm := range alwaysEnds {
		alwaysEndsSet[nm] = true
	}
	cleanDoc := filepath.Clean(docPath)
	out := make(map[string]LSPFnProofSummary)
	fnByName := map[string]*FnDecl{}
	for _, fn := range merged.Funcs {
		if fn.Imported || fn.Derived || fn.ExternABI != "" || len(fn.Body) == 0 {
			continue
		}
		if fn.File != "" && filepath.Clean(fn.File) != cleanDoc {
			continue
		}
		fnByName[fn.Name] = fn
		hasNopanic := false
		for _, ct := range fn.Contracts {
			if ct.Kind == "nopanic" || ct.Kind == "nopanic_if" {
				hasNopanic = true
				break
			}
		}
		sum := LSPFnProofSummary{
			FnName:       fn.Name,
			Nopanic:      hasNopanic,
			AlwaysEnds:   alwaysEndsSet[fn.Name],
			HasLoopOrRec: fnHasLoopOrSelfCall(fn),
		}
		if fm := merged.Meaning.Fns[fn]; fm != nil {
			for _, chk := range fm.Checks {
				if chk == nil {
					continue
				}
				elided := chk.State == elisionProven
				kept := chk.State == elisionUnsafe
				if !elided && !kept {
					continue
				}
				switch chk.Kind {
				case CheckSliceBounds, CheckStrBounds:
					if elided {
						sum.ElidedBounds++
					} else {
						sum.TotalKept++
					}
				case CheckIntOverflow:
					if elided {
						sum.ElidedOverflow++
					} else {
						sum.TotalKept++
					}
				case CheckDivZero:
					if elided {
						sum.ElidedDivMod++
					} else {
						sum.TotalKept++
					}
				case CheckLoopInvEntry, CheckLoopInvBody:
					if elided {
						sum.ElidedInv++
					} else {
						sum.TotalKept++
					}
				case CheckSimdLoadU8x16, CheckSimdLoadU8x32, CheckSimdLoadF32x4, CheckSimdLoadI32x4,
					CheckSimdLoadStrU8x16, CheckSimdLoadStrU8x32,
					CheckSimdStoreU8x16, CheckSimdStoreU8x32, CheckSimdStoreF32x4, CheckSimdStoreI32x4:
					if elided {
						sum.ElidedSimd++
					} else {
						sum.TotalKept++
					}
				case CheckStructRule:
					if elided {
						sum.ElidedRules++
					} else {
						sum.TotalKept++
					}
				case CheckEnsures:
					if elided {
						sum.ElidedPost++
					} else {
						sum.TotalKept++
					}
				}
			}
			sum.TotalElided = sum.ElidedBounds + sum.ElidedOverflow + sum.ElidedDivMod + sum.ElidedInv + sum.ElidedSimd + sum.ElidedRules + sum.ElidedPost
		}
		out[fn.Name] = sum
	}
	for _, ob := range obs {
		sum, ok := out[ob.Fn]
		if !ok {
			continue
		}
		if ob.Status == "proven" {
			sum.ProvenObs++
		} else {
			sum.UnknownObs++
		}
		out[ob.Fn] = sum
	}
	return out
}

// formatFnProofPill formats a compact honest single-line Tier-1 proof & elision label.
// Returns "" for trivial functions with no obligations and 0 elisions.
func formatFnProofPill(sum LSPFnProofSummary) string {
	var parts []string
	totalObs := sum.ProvenObs + sum.UnknownObs
	if totalObs > 0 {
		if sum.UnknownObs == 0 {
			parts = append(parts, fmt.Sprintf("✓ proven (Tier-1, %d/%d)", sum.ProvenObs, totalObs))
		} else {
			parts = append(parts, fmt.Sprintf("◐ Tier-1 %d/%d proven", sum.ProvenObs, totalObs))
		}
	}
	if sum.TotalElided > 0 {
		parts = append(parts, fmt.Sprintf("⚡ %d elided", sum.TotalElided))
	}
	if sum.Nopanic {
		parts = append(parts, "nopanic")
	}
	if sum.AlwaysEnds && sum.HasLoopOrRec {
		parts = append(parts, "always ends")
	}
	return strings.Join(parts, " · ")
}

// formatFnProofMarkdown formats a detailed hover section for Tier-1 proof & check-elision telemetry.
func formatFnProofMarkdown(sum LSPFnProofSummary) string {
	pill := formatFnProofPill(sum)
	if pill == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n**Verification (Tier-1):** ")
	b.WriteString(pill)
	if sum.TotalElided > 0 {
		var cats []string
		if sum.ElidedBounds > 0 {
			cats = append(cats, fmt.Sprintf("bounds=%d", sum.ElidedBounds))
		}
		if sum.ElidedOverflow > 0 {
			cats = append(cats, fmt.Sprintf("overflow=%d", sum.ElidedOverflow))
		}
		if sum.ElidedDivMod > 0 {
			cats = append(cats, fmt.Sprintf("divmod=%d", sum.ElidedDivMod))
		}
		if sum.ElidedInv > 0 {
			cats = append(cats, fmt.Sprintf("invariants=%d", sum.ElidedInv))
		}
		if sum.ElidedSimd > 0 {
			cats = append(cats, fmt.Sprintf("simd=%d", sum.ElidedSimd))
		}
		if sum.ElidedRules > 0 {
			cats = append(cats, fmt.Sprintf("struct_rules=%d", sum.ElidedRules))
		}
		if sum.ElidedPost > 0 {
			cats = append(cats, fmt.Sprintf("postcond=%d", sum.ElidedPost))
		}
		if len(cats) > 0 {
			b.WriteString("\n- Elided runtime checks: `" + strings.Join(cats, "`, `") + "`")
		}
	}
	return b.String()
}
