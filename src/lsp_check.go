package main

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

// packageTexts reads the non-test files of dir, taking the editor's text for
// each open file.
func packageTexts(ws *LSPWorkspace, dir string) map[string]string {
	paths, _ := packageSources(dir, false)
	return ws.ReadPackageTexts(dir, paths)
}

// checkDocCertFree reports the first error `aionc check` would find in doc's
// package before proving. Dependencies come from source, without certificates.
func checkDocCertFree(ws *LSPWorkspace, doc *LSPDoc) *Diagnostic {
	_, d := checkDocCertFreeWithFile(ws, doc)
	return d
}

// checkDocCertFreeWithFile works on a fresh copy lowered as in loadUnit, so the
// trees used for rename, hover and navigation keep the names the user wrote.
func checkDocCertFreeWithFile(ws *LSPWorkspace, doc *LSPDoc) (*File, *Diagnostic) {
	pkgName, pkgDir, texts, ok := ws.PackageSnapshot(doc.Path)
	if !ok {
		return nil, nil
	}

	merged, d := parsePackageTexts(doc.Path, pkgName, texts)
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
		dir := ws.ResolveImportDir(base, imp.Path)
		depTexts := packageTexts(ws, dir)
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
		if d := load(pkgDir, imp); d != nil {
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
	ast := doc.EffectiveAST()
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
