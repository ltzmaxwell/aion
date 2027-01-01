package viperemit

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

// Phase 2: Heap separation-logic support STRICTLY for `Ref[T]` (SPEC.md §5.5).
// Plain value structs, slices (`[]T`), and maps (`Map[K,V]`) stay pure Viper values
// (ADT / Seq / Map) with zero heap aliasing or quantified permission overhead.

// collectRefStructs scans the selected declarations to discover every struct type T
// that is allocated or referenced as `Ref[T]`.
func (g *vipergen) collectRefStructs(f *File) {
	var markTy func(t TypeRef)
	markTy = func(t TypeRef) {
		if t.Name == "Ref" {
			dt := strings.TrimPrefix(t.DType, "Ref:")
			if dt != "" {
				if _, ok := g.structs[dt]; ok {
					g.refStructs[dt] = true
					g.keepStructs[dt] = true
				}
			}
			if len(t.Inner) > 0 && t.Inner[0] != nil {
				if _, ok := g.structs[t.Inner[0].Name]; ok {
					g.refStructs[t.Inner[0].Name] = true
					g.keepStructs[t.Inner[0].Name] = true
				}
			}
		}
		if t.Name == "Slice" && strings.HasPrefix(t.DType, "Ref:") {
			dt := strings.TrimPrefix(t.DType, "Ref:")
			if _, ok := g.structs[dt]; ok {
				g.refStructs[dt] = true
				g.keepStructs[dt] = true
			}
		}
		for _, in := range t.Inner {
			if in != nil {
				markTy(*in)
			}
		}
	}

	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		for _, fld := range sd.Fields {
			markTy(fld.Type)
		}
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		for _, v := range ed.Variants {
			if v.HasType {
				markTy(v.Type)
			}
		}
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		for _, p := range fn.Params {
			markTy(p.Type)
		}
		markTy(fn.RetType)
		for _, rt := range fn.RetTypes {
			markTy(rt)
		}
	}
	for _, ty := range f.ExprTypes {
		markTy(ty)
	}

	// Detect purely persistent immutable recursive Ref[T] structs (e.g. std/avl.AvlNode):
	// recursive Ref[T] structs that have ZERO ModeMut/ModeSink Ref[T] params and ZERO
	// field writes (`r.f = ...`) anywhere in the unit can safely use duplicable `wildcard`
	// permissions so persistent functional trees can freely share subtrees across rotations.
	mutatedOrSunk := map[string]bool{}
	var scanMut func(stmts []Stmt, refEnv map[string]string)
	scanMut = func(stmts []Stmt, refEnv map[string]string) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Type != nil && s.Type.Name == "Ref" && s.Type.DType != "" {
					refEnv[s.Name] = strings.TrimPrefix(s.Type.DType, "Ref:")
				} else if s.Init != nil {
					if ty, ok := f.ExprTypes[s.Init]; ok && ty.Name == "Ref" && ty.DType != "" {
						refEnv[s.Name] = strings.TrimPrefix(ty.DType, "Ref:")
					}
				}
			case *FieldAssignStmt:
				if rt, ok := refEnv[s.Base]; ok && rt != "" {
					mutatedOrSunk[rt] = true
				}
			case *IfStmt:
				scanMut(s.Then, refEnv)
				scanMut(s.Else, refEnv)
			case *WhileStmt:
				scanMut(s.Body, refEnv)
			case *MatchStmt:
				for _, arm := range s.Arms {
					scanMut(arm.Body, refEnv)
				}
			case *SwitchStmt:
				for _, c := range s.Cases {
					scanMut(c.Body, refEnv)
				}
			case *RegionStmt:
				scanMut(s.Body, refEnv)
			case *GhostBlockStmt:
				scanMut(s.Body, refEnv)
			case *WithStmt:
				scanMut(s.Body, refEnv)
			}
		}
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		refEnv := map[string]string{}
		for _, p := range fn.Params {
			if p.Type.Name == "Ref" {
				dt := strings.TrimPrefix(p.Type.DType, "Ref:")
				if dt != "" {
					refEnv[p.Name] = dt
					if p.Mode == ModeMut || p.Mode == ModeSink {
						mutatedOrSunk[dt] = true
					}
				}
			}
		}
		scanMut(fn.Body, refEnv)
	}
	outside := false // code outside this library may run in the middle of a function
	for _, fn := range f.Funcs {
		eff := g.scanEffects(fn.Params, nil, fn.Body, true)
		for nm := range eff.writes {
			mutatedOrSunk[nm] = true
		}
		outside = outside || (eff.indirect && f.Package != "main")
	}
	for nm := range g.refStructs {
		sd := g.structs[nm]
		if g.isRecursiveRefStruct(sd) && !mutatedOrSunk[nm] && !outside {
			g.persistentRefStructs[nm] = true
		}
	}
}

// isRecursiveRefStruct reports whether sd sits on a cycle in the full type graph
// (walking struct fields, enum variant payloads, Ref, Slice, and Map inner types).
// Only cyclic structs need the RefInv_<T> separation-logic predicate; acyclic Ref
// wrappers (e.g. Conn -> Ref[net.Conn]) use flat nested permissions so callers can
// borrow and frame child Refs directly without unfold/fold or double-permission conflicts.
func (g *vipergen) isRecursiveRefStruct(sd *StructDecl) bool {
	if sd == nil {
		return false
	}
	target := sd.Name
	visited := map[string]bool{}
	var reaches func(t TypeRef) bool
	reaches = func(t TypeRef) bool {
		switch t.Name {
		case "Ref":
			dt := strings.TrimPrefix(t.DType, "Ref:")
			if dt == "" && len(t.Inner) > 0 && t.Inner[0] != nil {
				dt = t.Inner[0].Name
			}
			if dt == target {
				return true
			}
			if dt != "" && !visited["S:"+dt] {
				visited["S:"+dt] = true
				if csd, ok := g.structs[dt]; ok {
					for _, f := range csd.Fields {
						if reaches(f.Type) {
							return true
						}
					}
				}
			}
			return false
		case "Slice":
			if strings.HasPrefix(t.DType, "Ref:") {
				return reaches(TypeRef{Name: "Ref", DType: strings.TrimPrefix(t.DType, "Ref:")})
			}
			for _, in := range t.Inner {
				if in != nil && reaches(*in) {
					return true
				}
			}
			if t.DType != "" {
				return reaches(TypeRef{Name: t.DType})
			}
			return false
		case "Map":
			for _, in := range t.Inner {
				if in != nil && reaches(*in) {
					return true
				}
			}
			if k, v, ok := strings.Cut(t.DType, ":"); ok {
				if reaches(TypeRef{Name: k}) || reaches(TypeRef{Name: v}) {
					return true
				}
			}
			return false
		}
		if t.Name == target {
			return true
		}
		if csd, ok := g.structs[t.Name]; ok && !visited["S:"+t.Name] {
			visited["S:"+t.Name] = true
			for _, f := range csd.Fields {
				if reaches(f.Type) {
					return true
				}
			}
			return false
		}
		if ed, ok := g.enums[t.Name]; ok && !visited["E:"+t.Name] {
			visited["E:"+t.Name] = true
			for _, vr := range ed.Variants {
				if vr.HasType && reaches(vr.Type) {
					return true
				}
			}
			return false
		}
		for _, in := range t.Inner {
			if in != nil && reaches(*in) {
				return true
			}
		}
		return false
	}
	for _, f := range sd.Fields {
		if reaches(f.Type) {
			return true
		}
	}
	return false
}

// refUsesPredicate reports whether Ref[sd] is modeled with the RefInv_<T> separation-logic predicate.
// Recursive Ref[T] structs (e.g. linked lists / Merkle chains) ALWAYS use RefInv_<T>, because flat
// field permissions cannot represent unbounded heap recursion.
func (g *vipergen) refUsesPredicate(sd *StructDecl) bool {
	if sd == nil || len(sd.Fields) == 0 {
		return false
	}
	return g.isRecursiveRefStruct(sd) || (g.opts.AutoFold && len(sd.Invariants) > 0)
}

// emitRefHeapDecls emits Viper `field` declarations and optional `RefInv_<T>` predicates
// for every struct type T used via `Ref[T]`.
func (g *vipergen) emitRefHeapDecls(buf *bytes.Buffer) {
	if len(g.refStructs) == 0 {
		return
	}
	names := make([]string, 0, len(g.refStructs))
	for nm := range g.refStructs {
		names = append(names, nm)
	}
	sort.Strings(names)
	buf.WriteString("// === Heap Fields & Exclusivity Predicates for Ref[T] (SPEC.md §5.5) ===\n")
	for _, nm := range names {
		sd := g.structs[nm]
		if sd == nil {
			continue
		}
		for _, fld := range sd.Fields {
			fmt.Fprintf(buf, "field %s: %s\n", viperHeapField(sd.Name, fld.Name), g.viperType(fld.Type))
		}
		if len(sd.Fields) > 0 {
			// Emit predicate RefInv_<T>(r: Ref) bundling all field write permissions,
			// recursive child Ref[U] predicates, and struct invariants.
			fmt.Fprintf(buf, "predicate %s(r: Ref) {\n", viperRefInvName(sd.Name))
			parts := g.bundleParts(sd, "r", "")
			if g.persistentRefStructs[sd.Name] {
				// Null-safe persistent predicate: `r != null ==> (...)` avoids exponential
				// Silicon path-forking on `r != null ==> acc(RefInv_T(r), wildcard)` at every
				// pure function call site (200x speedup on AVL rotations!).
				fmt.Fprintf(buf, "  r != null ==> (\n    %s\n  )\n}\n\n", strings.Join(parts, " &&\n    "))
			} else {
				fmt.Fprintf(buf, "  %s\n}\n\n", strings.Join(parts, " &&\n  "))
			}
			if g.persistentRefStructs[sd.Name] {
				// Emit verified pure field-reader functions for persistent Ref[T] structs.
				predName := viperRefInvName(sd.Name)
				for _, fld := range sd.Fields {
					hf := viperHeapField(sd.Name, fld.Name)
					if fld.Type.Name == "Ref" {
						childName := strings.TrimPrefix(fld.Type.DType, "Ref:")
						if childSD, ok := g.structs[childName]; ok && len(childSD.Fields) > 0 && g.refStructs[childName] {
							cfn := fmt.Sprintf("__aion_pchildfn_%s_%s", viperSanitizeRaw(sd.Name), viperSanitizeRaw(fld.Name))
							fmt.Fprintf(buf, "function %s(r: Ref): Ref\n", cfn)
							fmt.Fprintf(buf, "  requires r != null && acc(%s(r), wildcard)\n", predName)
							if g.needDecreases {
								fmt.Fprintf(buf, "  decreases\n")
							}
							fmt.Fprintf(buf, "{\n  unfolding acc(%s(r), wildcard) in r.%s\n}\n\n", predName, hf)
						}
						continue
					}
					rfn := fmt.Sprintf("__aion_pread_%s_%s", viperSanitizeRaw(sd.Name), viperSanitizeRaw(fld.Name))
					fmt.Fprintf(buf, "function %s(r: Ref): %s\n", rfn, g.viperType(fld.Type))
					fmt.Fprintf(buf, "  requires r != null && acc(%s(r), wildcard)\n", predName)
					if g.needDecreases {
						fmt.Fprintf(buf, "  decreases\n")
					}
					if wp := viperIntWidthPred(fld.Type.Name); wp != "" {
						fmt.Fprintf(buf, "  ensures %s(result)\n", wp)
					} else if fld.Type.Name == "str" {
						fmt.Fprintf(buf, "  ensures inI64(|result|)\n")
						fmt.Fprintf(buf, "  ensures (forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> inU8(result[__ti]))\n")
					} else if fld.Type.Name == "Slice" {
						fmt.Fprintf(buf, "  ensures inI64(|result|)\n")
					}
					fmt.Fprintf(buf, "{\n  unfolding acc(%s(r), wildcard) in r.%s\n}\n\n", predName, hf)
				}
			}
		}
	}
}

// flatRefPermParts emits flat field permissions, integer/slice/string bounds, and
// nested child Ref[U] permissions for an acyclic struct sd rooted at vExpr.
// Any nested Ref[U] whose struct name appears in skipNestedTypes is omitted here
// so callers (such as refReturnPermClauses) can emit an alias-safe link or guard
// instead of a duplicate write permission.
func (g *vipergen) flatRefPermParts(sd *StructDecl, vExpr, perm string, skipNestedTypes map[string]bool, visited map[string]bool) []string {
	var parts []string
	for _, fld := range sd.Fields {
		pl := vExpr + "." + viperHeapField(sd.Name, fld.Name)
		if perm == "" || perm == "write" {
			parts = append(parts, "acc("+pl+")")
		} else {
			parts = append(parts, fmt.Sprintf("acc(%s, %s)", pl, perm))
		}
		if wp := viperIntWidthPred(fld.Type.Name); wp != "" {
			parts = append(parts, fmt.Sprintf("%s(%s)", wp, pl))
		}
		if fld.Type.Name == "Ref" {
			childName := strings.TrimPrefix(fld.Type.DType, "Ref:")
			if childName == "" && len(fld.Type.Inner) > 0 && fld.Type.Inner[0] != nil {
				childName = fld.Type.Inner[0].Name
			}
			if childSD, ok := g.structs[childName]; ok && len(childSD.Fields) > 0 && g.refStructs[childName] {
				if skipNestedTypes[childName] || visited[childName] {
					continue
				}
				if g.refUsesPredicate(childSD) {
					if g.persistentRefStructs[childName] {
						parts = append(parts, fmt.Sprintf("acc(%s(%s), wildcard)", viperRefInvName(childName), pl))
					} else if perm == "" || perm == "write" {
						parts = append(parts, fmt.Sprintf("(%s != null ==> %s(%s))", pl, viperRefInvName(childName), pl))
					} else {
						parts = append(parts, fmt.Sprintf("acc(%s(%s), %s != null ? %s : none)", viperRefInvName(childName), pl, pl, perm))
					}
				} else {
					visited[childName] = true
					cparts := g.flatRefPermParts(childSD, pl, perm, skipNestedTypes, visited)
					delete(visited, childName)
					if len(cparts) > 0 {
						parts = append(parts, fmt.Sprintf("(%s != null ==> (%s))", pl, strings.Join(cparts, " && ")))
					}
				}
			}
		}
	}
	return parts
}

// refParamPermClauses builds separation-logic permission clauses for a `Ref[T]` parameter,
// mirroring Aion's Law of Exclusivity (`mut` = full write, read-only = 1/2 shared read).
func (g *vipergen) refParamPermClauses(p Param, vName string) []string {
	dt := strings.TrimPrefix(p.Type.DType, "Ref:")
	sd, ok := g.structs[dt]
	if !ok || len(sd.Fields) == 0 {
		return nil
	}
	perm := "1/2"
	if p.Mode == ModeMut || p.Mode == ModeSink {
		perm = "write"
	}
	// If auto-fold is enabled or the struct is cyclic, use RefInv_<T>.
	// Persistent immutable cyclic Ref[T] structs use duplicable `wildcard` permission.
	if g.refUsesPredicate(sd) {
		if g.persistentRefStructs[sd.Name] {
			return []string{fmt.Sprintf("acc(%s(%s), wildcard)", viperRefInvName(sd.Name), vName)}
		}
		if perm == "write" {
			return []string{fmt.Sprintf("%s != null ==> %s(%s)", vName, viperRefInvName(sd.Name), vName)}
		}
		return []string{fmt.Sprintf("%s != null ==> acc(%s(%s), %s)", vName, viperRefInvName(sd.Name), vName, perm)}
	}
	fieldPerms := g.flatRefPermParts(sd, vName, perm, nil, map[string]bool{sd.Name: true})
	if len(fieldPerms) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%s != null ==> (%s)", vName, strings.Join(fieldPerms, " && "))}
}

// collectReachableRefTypes populates dst with every Ref[U] struct name transitively
// reachable from type t (through Ref, Slice, Map, struct fields, and enum variants).
func (g *vipergen) collectReachableRefTypes(t TypeRef, dst map[string]bool, seen map[string]bool) {
	switch t.Name {
	case "Ref":
		dt := strings.TrimPrefix(t.DType, "Ref:")
		if dt == "" && len(t.Inner) > 0 && t.Inner[0] != nil {
			dt = t.Inner[0].Name
		}
		if dt != "" {
			dst[dt] = true
			if !seen["S:"+dt] {
				seen["S:"+dt] = true
				if csd, ok := g.structs[dt]; ok {
					for _, f := range csd.Fields {
						g.collectReachableRefTypes(f.Type, dst, seen)
					}
				}
			}
		}
		return
	case "Slice":
		if strings.HasPrefix(t.DType, "Ref:") {
			g.collectReachableRefTypes(TypeRef{Name: "Ref", DType: strings.TrimPrefix(t.DType, "Ref:")}, dst, seen)
		}
		for _, in := range t.Inner {
			if in != nil {
				g.collectReachableRefTypes(*in, dst, seen)
			}
		}
		if t.DType != "" {
			g.collectReachableRefTypes(TypeRef{Name: t.DType}, dst, seen)
		}
		return
	case "Map":
		for _, in := range t.Inner {
			if in != nil {
				g.collectReachableRefTypes(*in, dst, seen)
			}
		}
		if k, v, ok := strings.Cut(t.DType, ":"); ok {
			g.collectReachableRefTypes(TypeRef{Name: k}, dst, seen)
			g.collectReachableRefTypes(TypeRef{Name: v}, dst, seen)
		}
		return
	}
	if csd, ok := g.structs[t.Name]; ok && !seen["S:"+t.Name] {
		seen["S:"+t.Name] = true
		for _, f := range csd.Fields {
			g.collectReachableRefTypes(f.Type, dst, seen)
		}
		return
	}
	if ed, ok := g.enums[t.Name]; ok && !seen["E:"+t.Name] {
		seen["E:"+t.Name] = true
		for _, vr := range ed.Variants {
			if vr.HasType {
				g.collectReachableRefTypes(vr.Type, dst, seen)
			}
		}
		return
	}
	for _, in := range t.Inner {
		if in != nil {
			g.collectReachableRefTypes(*in, dst, seen)
		}
	}
}

// linkedParamForReturnedField checks whether every return in fn that constructs structName
// (directly when variantName == "" or inside enumName.variantName) initializes fieldName
// with the exact same unmodified Ref parameter p. Viper still proves the emitted equality.
func (g *vipergen) linkedParamForReturnedField(fn *FnDecl, enumName, variantName, structName, fieldName string, directParams []Param) (Param, bool) {
	if fn == nil || fn.ExternABI != "" || len(fn.Body) == 0 || len(directParams) == 0 {
		return Param{}, false
	}
	paramByName := map[string]Param{}
	for _, p := range directParams {
		paramByName[p.Name] = p
	}
	// Reject if the parameter variable itself is reassigned anywhere in fn.Body.
	reassigned := map[string]bool{}
	astWalk{stmt: func(st Stmt) {
		switch s := st.(type) {
		case *AssignStmt:
			reassigned[s.Name] = true
		case *MultiAssignStmt:
			for _, nm := range s.Names {
				reassigned[nm] = true
			}
		}
	}}.stmts(fn.Body)

	var matched string
	okAll := true
	sawAny := false
	astWalk{stmt: func(st Stmt) {
		r, ok := st.(*ReturnStmt)
		if !ok || r.Value == nil {
			return
		}
		valExpr := r.Value
		if enumName != "" {
			ce, isCall := valExpr.(*CallExpr)
			if !isCall {
				okAll = false
				return
			}
			ed, vr, isVar := g.enumVariantCall(ce.Callee)
			if !isVar || ed.Name != enumName {
				okAll = false
				return
			}
			if vr.Name != variantName {
				return // e.g. Err(...) return doesn't construct Ok
			}
			if len(ce.Args) != 1 {
				okAll = false
				return
			}
			valExpr = ce.Args[0].Expr
		}
		newCall, isNew := valExpr.(*CallExpr)
		if !isNew || newCall.Callee != "new" || len(newCall.Args) != 1 {
			okAll = false
			return
		}
		sl, isSL := newCall.Args[0].Expr.(*StructLitExpr)
		if !isSL || sl.TypeName != structName {
			okAll = false
			return
		}
		foundField := ""
		for _, sf := range sl.Fields {
			if sf.Name == fieldName {
				if id, isID := sf.Value.(*IdentExpr); isID {
					if _, isP := paramByName[id.Name]; isP && !reassigned[id.Name] {
						foundField = id.Name
					}
				}
				break
			}
		}
		if foundField == "" {
			okAll = false
			return
		}
		sawAny = true
		if matched == "" {
			matched = foundField
		} else if matched != foundField {
			okAll = false
		}
	}}.stmts(fn.Body)
	if !sawAny || !okAll || matched == "" {
		return Param{}, false
	}
	return paramByName[matched], true
}

// refReturnPermClauses returns exit permission clauses for a function returning `Ref[T]`
// or an enum (such as `Result[Ref[T], E]` or `Option[Ref[T]]`) carrying a `Ref[T]` payload.
// It checks ALL Ref types transitively reachable from every non-sink parameter to prevent
// double-write-permission contradictions (e.g. `Accept(mut rc) -> Result[Ref[Conn], Error]`
// or `get_raw(mut c Ref[Conn]) -> Ref[net.Conn]`).
func (g *vipergen) refReturnPermClauses(fn *FnDecl, rt TypeRef, rn string) []string {
	// Never emit unproved return permissions for extern or body-less functions.
	if fn == nil || fn.ExternABI != "" || len(fn.Body) == 0 {
		return nil
	}
	type retTarget struct {
		enumName    string
		variantName string
		guard       string
		refExpr     string
		structName  string
	}
	var targets []retTarget
	if rt.Name == "Ref" {
		dt := strings.TrimPrefix(rt.DType, "Ref:")
		if dt == "" && len(rt.Inner) > 0 && rt.Inner[0] != nil {
			dt = rt.Inner[0].Name
		}
		if dt != "" {
			targets = append(targets, retTarget{refExpr: rn, structName: dt})
		}
	} else if ed, ok := g.enums[rt.Name]; ok {
		for _, vr := range ed.Variants {
			if !vr.HasType || vr.Type.Name != "Ref" {
				continue
			}
			dt := strings.TrimPrefix(vr.Type.DType, "Ref:")
			if dt == "" && len(vr.Type.Inner) > 0 && vr.Type.Inner[0] != nil {
				dt = vr.Type.Inner[0].Name
			}
			if dt == "" {
				continue
			}
			g.keepEnums[ed.Name] = true
			targets = append(targets, retTarget{
				enumName:    ed.Name,
				variantName: vr.Name,
				guard:       fmt.Sprintf("%s.is%s", rn, viperEnumCtor(ed.Name, vr.Name)),
				refExpr:     fmt.Sprintf("%s.%s", rn, viperEnumPayload(ed.Name, vr.Name)),
				structName:  dt,
			})
		}
	}
	if len(targets) == 0 {
		return nil
	}

	// Collect all Ref types transitively reachable from any non-sink parameter.
	reachableFromParams := map[string]bool{}
	directRefParamsByType := map[string][]Param{}
	deeperRefTypes := map[string]bool{}
	if fn != nil {
		for _, p := range fn.Params {
			if p.Mode == ModeSink {
				continue
			}
			pReach := map[string]bool{}
			g.collectReachableRefTypes(p.Type, pReach, map[string]bool{})
			pDirect := ""
			if p.Type.Name == "Ref" {
				pDirect = strings.TrimPrefix(p.Type.DType, "Ref:")
				if pDirect != "" {
					directRefParamsByType[pDirect] = append(directRefParamsByType[pDirect], p)
				}
			}
			for rnm := range pReach {
				reachableFromParams[rnm] = true
				if rnm != pDirect {
					deeperRefTypes[rnm] = true
				}
			}
		}
	}

	var out []string
	wrapGuard := func(guard, cl string) string {
		if guard == "" {
			return cl
		}
		return fmt.Sprintf("(%s ==> (%s))", guard, cl)
	}

	for _, tgt := range targets {
		rsd, ok := g.structs[tgt.structName]
		if !ok || len(rsd.Fields) == 0 {
			continue
		}
		// Persistent immutable cyclic Ref[T] uses duplicable `wildcard` permission.
		if g.refUsesPredicate(rsd) {
			if g.persistentRefStructs[rsd.Name] {
				out = append(out, wrapGuard(tgt.guard, fmt.Sprintf("acc(%s(%s), wildcard)", viperRefInvName(rsd.Name), tgt.refExpr)))
				continue
			}
			if reachableFromParams[rsd.Name] {
				continue
			}
			out = append(out, wrapGuard(tgt.guard, fmt.Sprintf("%s != null ==> %s(%s)", tgt.refExpr, viperRefInvName(rsd.Name), tgt.refExpr)))
			continue
		}
		// Top-level flat Ref[S] aliases a type reachable from a non-sink parameter -> omit to prevent double write permission.
		if reachableFromParams[rsd.Name] {
			continue
		}
		parts := g.flatRefPermParts(rsd, tgt.refExpr, "write", reachableFromParams, map[string]bool{rsd.Name: true})
		// Handle nested Ref[U] fields whose type U is reachable from a non-sink parameter (e.g. Accept's `raw_conn: rc`).
		for _, fld := range rsd.Fields {
			if fld.Type.Name != "Ref" {
				continue
			}
			childName := strings.TrimPrefix(fld.Type.DType, "Ref:")
			if !reachableFromParams[childName] {
				continue
			}
			childSD, okC := g.structs[childName]
			if !okC || len(childSD.Fields) == 0 || !g.refStructs[childName] {
				continue
			}
			pl := tgt.refExpr + "." + viperHeapField(rsd.Name, fld.Name)
			if linkedP, okLink := g.linkedParamForReturnedField(fn, tgt.enumName, tgt.variantName, rsd.Name, fld.Name, directRefParamsByType[childName]); okLink {
				// Emit exact link equality (`v.raw_conn == rc`) with ZERO second write permission.
				parts = append(parts, fmt.Sprintf("%s == %s", pl, g.paramSpecInName(linkedP.Name)))
			} else if !deeperRefTypes[childName] && len(directRefParamsByType[childName]) > 0 {
				// Sound fallback when child may or may not equal a direct Ref[U] param:
				// only grant child write permissions when distinct from every such param.
				var neqs []string
				neqs = append(neqs, fmt.Sprintf("%s != null", pl))
				for _, dp := range directRefParamsByType[childName] {
					neqs = append(neqs, fmt.Sprintf("%s != %s", pl, g.paramSpecInName(dp.Name)))
				}
				var cperm string
				if g.refUsesPredicate(childSD) {
					if g.persistentRefStructs[childName] {
						cperm = fmt.Sprintf("acc(%s(%s), wildcard)", viperRefInvName(childName), pl)
					} else {
						cperm = fmt.Sprintf("%s(%s)", viperRefInvName(childName), pl)
					}
				} else {
					cparts := g.flatRefPermParts(childSD, pl, "write", reachableFromParams, map[string]bool{rsd.Name: true, childName: true})
					if len(cparts) > 0 {
						cperm = "(" + strings.Join(cparts, " && ") + ")"
					}
				}
				if cperm != "" {
					parts = append(parts, fmt.Sprintf("((%s) ==> %s)", strings.Join(neqs, " && "), cperm))
				}
			}
		}
		if len(parts) > 0 {
			out = append(out, wrapGuard(tgt.guard, fmt.Sprintf("%s != null ==> (%s)", tgt.refExpr, strings.Join(parts, " && "))))
		}
	}
	return out
}

// alwaysNewInVariant reports whether every return of fn that produces enumName.variantName
// constructs a non-null Ref[T] via `new(...)` or forwards a call with the same property.
// Viper proves the emitted `is_Variant(res) ==> payload(res) != null` clause on fn's body.
func (g *vipergen) alwaysNewInVariant(fn *FnDecl, enumName, variantName string, seen map[string]bool) bool {
	if fn == nil || fn.ExternABI != "" || len(fn.Body) == 0 || seen[fn.Name] {
		return false
	}
	seen[fn.Name] = true
	// Track locals initialized exclusively from `new(...)` or alwaysNew calls (and never reassigned).
	nonNullLocals := map[string]bool{}
	reassigned := map[string]bool{}
	astWalk{stmt: func(st Stmt) {
		switch s := st.(type) {
		case *AssignStmt:
			reassigned[s.Name] = true
		case *MultiAssignStmt:
			for _, nm := range s.Names {
				reassigned[nm] = true
			}
		case *VarDeclStmt:
			if c, ok := s.Init.(*CallExpr); ok {
				if c.Callee == "new" || g.alwaysNew(g.funcs[c.Callee], map[string]bool{}) {
					nonNullLocals[s.Name] = true
				}
			}
		}
	}}.stmts(fn.Body)

	sawVariantOrForward := false
	allOK := true
	astWalk{stmt: func(st Stmt) {
		r, ok := st.(*ReturnStmt)
		if !ok || r.Value == nil {
			return
		}
		ce, isCall := r.Value.(*CallExpr)
		if !isCall {
			allOK = false
			return
		}
		if ed, vr, isVar := g.enumVariantCall(ce.Callee); isVar && ed.Name == enumName {
			if vr.Name != variantName {
				return // e.g. Err(...) or None
			}
			sawVariantOrForward = true
			if len(ce.Args) != 1 {
				allOK = false
				return
			}
			arg := ce.Args[0].Expr
			if ac, isAC := arg.(*CallExpr); isAC && (ac.Callee == "new" || g.alwaysNew(g.funcs[ac.Callee], map[string]bool{})) {
				return
			}
			if id, isID := arg.(*IdentExpr); isID && nonNullLocals[id.Name] && !reassigned[id.Name] {
				return
			}
			allOK = false
			return
		}
		// Forwarding return (e.g. `return Accept(...)` or `return listener_from(...)`).
		if callee := g.funcs[ce.Callee]; callee != nil {
			sawVariantOrForward = true
			if !g.alwaysNewInVariant(callee, enumName, variantName, seen) {
				allOK = false
			}
			return
		}
		allOK = false
	}}.stmts(fn.Body)
	return sawVariantOrForward && allOK
}

// refReturnNonNullClauses emits `is_Variant(rn) ==> payload(rn) != null` for enum returns
// whose Ref[T] payload is guaranteed non-null by alwaysNewInVariant.
func (g *vipergen) refReturnNonNullClauses(fn *FnDecl, rt TypeRef, rn string) []string {
	ed, ok := g.enums[rt.Name]
	if !ok || fn == nil {
		return nil
	}
	var out []string
	for _, vr := range ed.Variants {
		if !vr.HasType || vr.Type.Name != "Ref" {
			continue
		}
		if g.alwaysNewInVariant(fn, ed.Name, vr.Name, map[string]bool{}) {
			g.keepEnums[ed.Name] = true
			guard := fmt.Sprintf("%s.is%s", rn, viperEnumCtor(ed.Name, vr.Name))
			refExpr := fmt.Sprintf("%s.%s", rn, viperEnumPayload(ed.Name, vr.Name))
			out = append(out, fmt.Sprintf("(%s ==> %s != null)", guard, refExpr))
		}
	}
	return out
}

// valueStructRefFieldPermClauses emits separation-logic permission clauses for any `Ref[U]`
// fields nested inside a value-struct parameter (such as method receiver `(c mut Conn)`).
func (g *vipergen) valueStructRefFieldPermClauses(p Param, vExpr string) []string {
	sd, ok := g.structs[p.Type.Name]
	if !ok || len(sd.Fields) == 0 {
		return nil
	}
	var out []string
	for _, fld := range sd.Fields {
		if fld.Type.Name != "Ref" {
			continue
		}
		fldExpr := vExpr + "." + viperADTField(sd.Name, fld.Name)
		out = append(out, g.refParamPermClauses(Param{Name: p.Name, Type: fld.Type, Mode: p.Mode}, fldExpr)...)
	}
	return out
}

// valueStructRefFieldFrameClauses emits `outName.<fld> == inName.<fld>` for a `mut` value-struct
// parameter whose nested `Ref[U]` field `fld` is never modified by fn.
func (g *vipergen) valueStructRefFieldFrameClauses(fn *FnDecl, p Param, inName, outName string) []string {
	if fn == nil || fn.ExternABI != "" || len(fn.Body) == 0 || p.Mode != ModeMut {
		return nil
	}
	sd, ok := g.structs[p.Type.Name]
	if !ok || len(sd.Fields) == 0 {
		return nil
	}
	mutatedFields := map[string]bool{}
	reassignedOrPassedMut := false
	astWalk{stmt: func(st Stmt) {
		switch s := st.(type) {
		case *AssignStmt:
			if s.Name == p.Name {
				reassignedOrPassedMut = true
			}
		case *FieldAssignStmt:
			if s.Base == p.Name {
				mutatedFields[s.Field] = true
			}
		}
	}, expr: func(ex Expr) {
		if ce, ok := ex.(*CallExpr); ok {
			for _, a := range ce.Args {
				if a.Mode == ModeMut {
					if id, isID := a.Expr.(*IdentExpr); isID && id.Name == p.Name {
						reassignedOrPassedMut = true
					}
				}
			}
		}
	}}.stmts(fn.Body)
	if reassignedOrPassedMut || g.bodyMayCallIndirect(fn.Body) {
		return nil
	}
	var out []string
	for _, fld := range sd.Fields {
		if fld.Type.Name != "Ref" || mutatedFields[fld.Name] {
			continue
		}
		af := viperADTField(sd.Name, fld.Name)
		out = append(out, fmt.Sprintf("%s.%s == %s.%s", outName, af, inName, af))
	}
	return out
}

// refParamFrameClauses emits `inName != null ==> inName.H_S_fld == old(inName.H_S_fld)`
// for flat `mut` Ref[S] parameters whose nested Ref[U] field `fld` is never assigned by fn.
// Viper proves this postcondition on fn's body, allowing callers to preserve child identity.
func (g *vipergen) refParamFrameClauses(fn *FnDecl, p Param, inName string) []string {
	if fn == nil || fn.ExternABI != "" || len(fn.Body) == 0 || p.Type.Name != "Ref" || p.Mode != ModeMut {
		return nil
	}
	dt := strings.TrimPrefix(p.Type.DType, "Ref:")
	sd, ok := g.structs[dt]
	if !ok || len(sd.Fields) == 0 || g.refUsesPredicate(sd) {
		return nil
	}
	// Check whether fn's body may mutate any nested Ref field of sd directly,
	// via passing p as `mut` to another function, or via an indirect call.
	mutatedFields := map[string]bool{}
	passedMutOrIndirect := false
	astWalk{stmt: func(st Stmt) {
		if fa, ok := st.(*FieldAssignStmt); ok {
			mutatedFields[fa.Field] = true
		}
	}, expr: func(ex Expr) {
		ce, ok := ex.(*CallExpr)
		if !ok {
			return
		}
		for _, a := range ce.Args {
			if a.Mode == ModeMut {
				if id, isID := a.Expr.(*IdentExpr); isID && id.Name == p.Name {
					passedMutOrIndirect = true
				}
			}
		}
	}}.stmts(fn.Body)
	if passedMutOrIndirect || g.bodyMayCallIndirect(fn.Body) {
		return nil
	}
	var out []string
	for _, fld := range sd.Fields {
		if fld.Type.Name != "Ref" || mutatedFields[fld.Name] {
			continue
		}
		hf := viperHeapField(sd.Name, fld.Name)
		out = append(out, fmt.Sprintf("%s != null ==> %s.%s == old(%s.%s)", inName, inName, hf, inName, hf))
	}
	return out
}

// alwaysNew reports whether every return of fn gives `new(…)` or the result of such a function, so that
// callers need no `ensures result != nil`. Viper proves the clause like any other.
func (g *vipergen) alwaysNew(fn *FnDecl, seen map[string]bool) bool {
	if fn == nil || seen[fn.Name] {
		return false
	}
	seen[fn.Name] = true
	some, all := false, true
	astWalk{stmt: func(st Stmt) {
		if r, ok := st.(*ReturnStmt); ok {
			c, call := r.Value.(*CallExpr)
			some, all = true, all && call && (c.Callee == "new" || g.alwaysNew(g.funcs[c.Callee], seen))
		}
	}}.stmts(fn.Body)
	return some && all
}

// emitNewRef lowers `new(T{...})` into a Viper `new(...)` heap allocation and initializes all fields.
func (g *vipergen) emitNewRef(buf *bytes.Buffer, ind string, ex *CallExpr) (string, TypeRef) {
	if len(ex.Args) != 1 {
		g.refuse(ex.Span, "new without a single value")
		return "null", TypeRef{Name: "Ref"}
	}
	sl, ok := ex.Args[0].Expr.(*StructLitExpr)
	if !ok {
		// Evaluate arbitrary struct expression and copy fields into a fresh Ref.
		valExpr, valTy := g.evalExpr(buf, ind, ex.Args[0].Expr)
		sd := g.structs[valTy.Name]
		if sd == nil {
			g.refuse(ex.Span, "new of a value that is not a struct")
			return "null", TypeRef{Name: "Ref", DType: valTy.Name}
		}
		g.refStructs[sd.Name] = true
		tmp := g.freshTmp("ref")
		fields := make([]string, 0, len(sd.Fields))
		for _, fld := range sd.Fields {
			fields = append(fields, viperHeapField(sd.Name, fld.Name))
		}
		fmt.Fprintf(buf, "%svar %s: Ref\n", ind, tmp)
		fmt.Fprintf(buf, "%s%s := new(%s)\n", ind, tmp, strings.Join(fields, ", "))
		for _, fld := range sd.Fields {
			g.storeRefField(buf, ind, tmp, sd.Name, fld.Name, fmt.Sprintf("%s.%s", valExpr, viperADTField(sd.Name, fld.Name)))
		}
		if g.refUsesPredicate(sd) {
			if g.persistentRefStructs[sd.Name] {
				fmt.Fprintf(buf, "%sfold acc(%s(%s), wildcard)\n", ind, viperRefInvName(sd.Name), tmp)
			} else {
				fmt.Fprintf(buf, "%sfold %s(%s)\n", ind, viperRefInvName(sd.Name), tmp)
			}
		}
		g.trackRefOrigin(buf, ind, tmp, TypeRef{Name: "Ref", DType: sd.Name})
		return tmp, TypeRef{Name: "Ref", DType: sd.Name}
	}
	sd := g.structs[sl.TypeName]
	if sd == nil {
		g.refuse(ex.Span, "new of unknown struct "+sl.TypeName)
		return "null", TypeRef{Name: "Ref", DType: sl.TypeName}
	}
	g.refStructs[sd.Name] = true
	fieldVals := g.evalStructLitFieldVals(buf, ind, sd, sl)
	if !g.refUsesPredicate(sd) {
		g.keepStructs[sd.Name] = true
		g.assertStructInv(buf, ind, sl.Span, sd, fmt.Sprintf("%s(%s)", viperADTCtor(sd.Name), strings.Join(fieldVals, ", ")))
	}
	tmp := g.freshTmp("ref")
	fields := make([]string, 0, len(sd.Fields))
	for _, fld := range sd.Fields {
		fields = append(fields, viperHeapField(sd.Name, fld.Name))
	}
	fmt.Fprintf(buf, "%svar %s: Ref\n", ind, tmp)
	fmt.Fprintf(buf, "%s%s := new(%s)\n", ind, tmp, strings.Join(fields, ", "))
	for i, fld := range sd.Fields {
		g.storeRefField(buf, ind, tmp, sd.Name, fld.Name, fieldVals[i])
	}
	if g.refUsesPredicate(sd) {
		if g.persistentRefStructs[sd.Name] {
			fmt.Fprintf(buf, "%sfold acc(%s(%s), wildcard)\n", ind, viperRefInvName(sd.Name), tmp)
		} else {
			fmt.Fprintf(buf, "%sfold %s(%s)\n", ind, viperRefInvName(sd.Name), tmp)
		}
	}
	g.trackRefOrigin(buf, ind, tmp, TypeRef{Name: "Ref", DType: sd.Name})
	return tmp, TypeRef{Name: "Ref", DType: sd.Name}
}

func replaceWholeIdent(s, oldIdent, newIdent string) string {
	if oldIdent == newIdent || oldIdent == "" {
		return s
	}
	var out strings.Builder
	isWord := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
	}
	n := len(oldIdent)
	for i := 0; i < len(s); {
		if i+n <= len(s) && s[i:i+n] == oldIdent {
			prevOK := i == 0 || !isWord(s[i-1])
			nextOK := i+n == len(s) || !isWord(s[i+n])
			if prevOK && nextOK {
				out.WriteString(newIdent)
				i += n
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

// bundleParts writes out what the bundle of r holds: the right to each field (perm "" is all of
// it), what is always true of its value, the bundles of its children, and the struct's rules.
func (g *vipergen) bundleParts(sd *StructDecl, r, perm string) []string {
	var parts []string
	for _, fld := range sd.Fields {
		pl := r + "." + viperHeapField(sd.Name, fld.Name)
		if perm == "" {
			parts = append(parts, "acc("+pl+")")
		} else {
			parts = append(parts, fmt.Sprintf("acc(%s, %s)", pl, perm))
		}
		if wp := viperIntWidthPred(fld.Type.Name); wp != "" {
			parts = append(parts, fmt.Sprintf("%s(%s)", wp, pl))
		} else if fld.Type.Name == "str" {
			parts = append(parts, fmt.Sprintf("inI64(|%s|)", pl))
			parts = append(parts, fmt.Sprintf("(forall __ti: Int :: { %s[__ti] } 0 <= __ti && __ti < |%s| ==> inU8(%s[__ti]))", pl, pl, pl))
		} else if fld.Type.Name == "Slice" {
			parts = append(parts, fmt.Sprintf("inI64(|%s|)", pl))
		}
		if fld.Type.Name == "Ref" {
			childName := strings.TrimPrefix(fld.Type.DType, "Ref:")
			if childSD, ok := g.structs[childName]; ok && len(childSD.Fields) > 0 && g.refStructs[childName] {
				if g.refUsesPredicate(childSD) {
					child := viperRefInvName(childName)
					if g.persistentRefStructs[sd.Name] && g.persistentRefStructs[childName] {
						parts = append(parts, child+"("+pl+")")
					} else if perm == "" {
						parts = append(parts, fmt.Sprintf("(%s != null ==> %s(%s))", pl, child, pl))
					} else {
						// A share of none for a missing child: `==>` would split the proof in two each time.
						parts = append(parts, fmt.Sprintf("acc(%s(%s), %s != null ? %s : none)", child, pl, pl, perm))
					}
				} else {
					cparts := g.flatRefPermParts(childSD, pl, perm, nil, map[string]bool{sd.Name: true, childName: true})
					if len(cparts) > 0 {
						parts = append(parts, fmt.Sprintf("(%s != null ==> (%s))", pl, strings.Join(cparts, " && ")))
					}
				}
			}
		}
	}
	for _, inv := range sd.Invariants {
		savedVars, savedRef, savedPred, savedSpec := g.varTypes, g.refVars, g.inRefPredDef, g.inSpec
		g.varTypes = map[string]TypeRef{inv.Binder: {Name: "Ref", DType: sd.Name}}
		g.refVars = map[string]string{inv.Binder: sd.Name}
		g.inSpec, g.inRefPredDef = true, true
		rule := g.specExpr(inv.Expr)
		g.varTypes, g.refVars, g.inRefPredDef, g.inSpec = savedVars, savedRef, savedPred, savedSpec
		parts = append(parts, "("+replaceWholeIdent(rule, viperVarIdent(inv.Binder), r)+")")
	}
	return parts
}

// childBundle names the RefInv_<T> bundle an object holds for one of its cyclic/predicate Ref fields, or "".
func (g *vipergen) childBundle(f StructField) string {
	if f.Type.Name != "Ref" {
		return ""
	}
	child := strings.TrimPrefix(f.Type.DType, "Ref:")
	if sd, ok := g.structs[child]; ok && len(sd.Fields) > 0 && g.refStructs[child] && g.refUsesPredicate(sd) {
		return viperRefInvName(child)
	}
	return ""
}
