package checker

import (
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
	f.Unused = unusedVars(f)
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
	pkg := newFile(path, name)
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

// qualify renames a dependency's fns (and its internal calls, contracts, and invariants) to pkg.fn.
func qualify(dep *File, pkg string) {
	own := map[string]bool{}
	for _, fn := range dep.Funcs {
		if fn.Recv == nil {
			own[fn.Name] = true
		}
	}
	for _, sd := range dep.Structs {
		if hasDerive(sd.Derives, "Json") { // @derive writes it later
			own[plainTypeName(sd.Name)+"_from_json"] = true
		}
	}
	// A package function is named by a call or as a value; a local of that name is neither.
	r := &nameResolver{visit: func(p *string) {
		if own[*p] {
			*p = pkg + "." + *p
		}
	}}
	for _, sd := range dep.Structs {
		r.structDecl(sd)
	}
	for _, ed := range dep.Enums {
		r.enumDecl(ed)
	}
	for _, id := range dep.Interfaces {
		r.ifaceDecl(id)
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
