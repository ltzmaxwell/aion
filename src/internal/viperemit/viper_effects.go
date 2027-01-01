package viperemit

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

// A call through an interface or closure can run code that writes heap objects the caller also
// holds, reached through another alias. This file finds which fields such code may write, and emits
// the statements that forget those fields after the call.

// refFieldSet maps struct name -> field names that may be written through a Ref.
type refFieldSet map[string]map[string]bool

func (s refFieldSet) add(sd *StructDecl, field string) {
	if s[sd.Name] == nil {
		s[sd.Name] = map[string]bool{}
	}
	for _, f := range sd.Fields {
		if field == "" || f.Name == field {
			s[sd.Name][f.Name] = true
		}
	}
}

type codeEffects struct {
	writes   refFieldSet
	callees  map[string]bool
	indirect bool // calls through an interface or closure, or code with no known body
}

// scanEffects collects the direct heap writes and calls of one body.
func (g *vipergen) scanEffects(params []Param, captures []CaptureInfo, body []Stmt, intoClosures bool) codeEffects {
	eff := codeEffects{writes: refFieldSet{}, callees: map[string]bool{}}
	vars := map[string]TypeRef{}
	ambiguous := map[string]bool{}
	bind := func(nm string, ty TypeRef) {
		if old, seen := vars[nm]; seen && (old.Name != ty.Name || old.DType != ty.DType) {
			ambiguous[nm] = true
		}
		vars[nm] = ty
	}
	exprTy := func(e Expr) TypeRef {
		if ty, ok := g.exprType(e); ok {
			return ty
		}
		if id, ok := e.(*IdentExpr); ok && !ambiguous[id.Name] {
			return vars[id.Name]
		}
		return TypeRef{}
	}
	addParams := func(ps []Param) {
		for _, p := range ps {
			bind(p.Name, p.Type)
		}
	}
	addParams(params)
	for _, c := range captures {
		bind(c.Name, c.Ty)
	}
	astWalk{intoClosures: intoClosures, stmt: func(st Stmt) {
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Type != nil {
				bind(s.Name, *s.Type)
			} else if s.Init != nil {
				ty, _ := g.exprType(s.Init)
				bind(s.Name, ty)
			}
		case *MultiVarDeclStmt:
			for _, nm := range s.Names {
				bind(nm, TypeRef{})
			}
		case *WithStmt:
			bind(s.Name, TypeRef{})
		case *MatchStmt:
			for _, a := range s.Arms {
				if a.Binding != "" {
					bind(a.Binding, TypeRef{})
				}
			}
		}
	}, expr: func(e Expr) {
		if fl, ok := e.(*FnLitExpr); ok && intoClosures {
			addParams(fl.Params)
		}
	}}.stmts(body)

	fieldWrite := func(baseTy TypeRef, field string) {
		switch {
		case baseTy.Name == "Ref":
			if sd := g.structs[strings.TrimPrefix(baseTy.DType, "Ref:")]; sd != nil {
				eff.writes.add(sd, field)
			}
		case baseTy.Name == "":
			for _, sd := range g.structs {
				if g.refStructs[sd.Name] {
					eff.writes.add(sd, field)
				}
			}
		}
	}
	// placeWrite records a write to the place e; only a field step through a Ref touches the heap.
	var placeWrite func(e Expr)
	placeWrite = func(e Expr) {
		switch p := e.(type) {
		case *FieldExpr:
			fieldWrite(exprTy(p.X), p.Field)
			placeWrite(p.X)
		case *IndexExpr:
			if p.BaseExpr != nil {
				placeWrite(p.BaseExpr)
			} else if dot := strings.LastIndexByte(p.Base, '.'); dot > 0 {
				fieldWrite(TypeRef{}, p.Base[dot+1:])
			}
		}
	}
	astWalk{intoClosures: intoClosures, stmt: func(st Stmt) {
		switch s := st.(type) {
		case *FieldAssignStmt:
			ty := vars[s.Base]
			if ambiguous[s.Base] || strings.Contains(s.Base, ".") {
				ty = TypeRef{}
			}
			fieldWrite(ty, s.Field)
		case *IndexAssignStmt:
			if dot := strings.LastIndexByte(s.Base, '.'); dot > 0 {
				fieldWrite(TypeRef{}, s.Base[dot+1:])
			}
		case *WithStmt:
			if s.IsMut {
				placeWrite(s.Target)
			}
		}
	}, expr: func(e Expr) {
		c, ok := e.(*CallExpr)
		if !ok {
			return
		}
		target := g.funcs[c.Callee]
		if rc := g.file.ResolvedCalls[c]; rc != nil {
			target = rc
		}
		for i, a := range c.Args {
			isMut := a.Mode == ModeMut
			if target != nil && i < len(target.Params) {
				isMut = isMut || target.Params[i].Mode == ModeMut
			} else if target == nil && i == 0 {
				switch c.Callee {
				case "push", "pop", "map_set", "map_del":
					isMut = true
				}
			}
			if !isMut {
				continue
			}
			placeWrite(a.Expr)
			// A `mut T` parameter given a Ref[T] writes every field of the object back.
			if target != nil && i < len(target.Params) && target.Params[i].Type.Name != "Ref" {
				if sd := g.structs[target.Params[i].Type.Name]; sd != nil {
					if aty := exprTy(a.Expr); aty.Name == "Ref" || (aty.Name == "" && g.refStructs[sd.Name]) {
						eff.writes.add(sd, "")
					}
				}
			}
		}
		if target != nil {
			eff.callees[target.Name] = true
			return
		}
		name := c.Callee
		if dot := strings.IndexByte(name, '.'); dot > 0 {
			if _, _, isVar := g.enumVariantCall(name); isVar {
				return
			}
			if ty := vars[name[:dot]]; !ambiguous[name[:dot]] && isCapabilityType(ty.Name) {
				return
			}
			eff.indirect = true
			return
		}
		if _, isLocal := vars[name]; isLocal {
			eff.indirect = true
		}
	}}.stmts(body)
	return eff
}

func isCapabilityType(name string) bool {
	switch name {
	case "OS", "IO", "FS", "Net", "Clock", "Rand", "Env", "Exec", "Args":
		return true
	}
	return false
}

// computeIndirectEffects fills g.indirectWrites (fields any interface method or closure may write)
// and g.mayCallIndirect (functions that may make such a call).
func (g *vipergen) computeIndirectEffects(f *File) {
	g.indirectWrites = refFieldSet{}
	g.mayCallIndirect = map[string]bool{}
	byName := map[string]codeEffects{}
	roots := map[string]bool{}
	var rootEffs []codeEffects
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		eff := g.scanEffects(fn.Params, nil, fn.Body, false)
		if len(fn.Body) == 0 {
			for _, p := range fn.Params {
				_, isIface := g.ifaces[p.Type.Name]
				eff.indirect = eff.indirect || isIface || p.Type.Name == "Func"
				if sd := g.structs[p.Type.DType]; p.Type.Name == "Ref" && sd != nil && (p.Mode == ModeMut || fn.ExternABI != "") {
					eff.writes.add(sd, "")
				}
			}
		}
		byName[fn.Name] = eff
		astWalk{intoClosures: true, expr: func(e Expr) {
			switch ex := e.(type) {
			case *FnLitExpr:
				rootEffs = append(rootEffs, g.scanEffects(ex.Params, ex.Captures, ex.Body, true))
			case *IdentExpr:
				if g.funcs[ex.Name] != nil {
					roots[ex.Name] = true
				}
			}
		}}.stmts(fn.Body)
	}
	for _, id := range g.ifaces {
		for _, sd := range g.structs {
			if !g.structImplementsIface(sd.Name, id) {
				continue
			}
			for _, m := range id.Methods {
				for _, nm := range []string{sd.Name + "." + m.Name, "Ref_" + sd.Name + "." + m.Name} {
					if g.funcs[nm] != nil {
						roots[nm] = true
					}
				}
			}
		}
	}
	merge := func(e codeEffects) {
		for sn, flds := range e.writes {
			for fld := range flds {
				g.indirectWrites.add(g.structs[sn], fld)
			}
		}
	}
	var work []string
	for nm := range roots {
		work = append(work, nm)
	}
	for _, e := range rootEffs {
		merge(e)
		for nm := range e.callees {
			work = append(work, nm)
		}
	}
	seen := map[string]bool{}
	// A method or function with a `mut T` parameter, reached through a boxed Ref[T], writes the object.
	for nm := range roots {
		for _, p := range g.funcs[nm].Params {
			if sd := g.structs[p.Type.Name]; p.Mode == ModeMut && sd != nil && g.refStructs[sd.Name] {
				g.indirectWrites.add(sd, "")
			}
		}
	}
	for len(work) > 0 {
		nm := work[len(work)-1]
		work = work[:len(work)-1]
		if seen[nm] {
			continue
		}
		seen[nm] = true
		e := byName[nm]
		merge(e)
		for c := range e.callees {
			work = append(work, c)
		}
	}
	outside := false
	for _, e := range byName {
		outside = outside || (e.indirect && f.Package != "main")
	}
	if outside {
		// Code outside a library may implement its interfaces and pass it closures; such code can
		// change any field of any object it reaches.
		for name := range g.refStructs {
			if sd := g.structs[name]; sd != nil {
				g.indirectWrites.add(sd, "")
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for nm, e := range byName {
			if g.mayCallIndirect[nm] {
				continue
			}
			hit := e.indirect
			for c := range e.callees {
				hit = hit || g.mayCallIndirect[c]
			}
			if hit {
				g.mayCallIndirect[nm] = true
				changed = true
			}
		}
	}
}

// bodyMayCallIndirect reports whether running stmts can reach an interface or closure call.
func (g *vipergen) bodyMayCallIndirect(stmts []Stmt) bool {
	hit := false
	astWalk{expr: func(e Expr) {
		c, ok := e.(*CallExpr)
		if !ok || hit {
			return
		}
		target := g.funcs[c.Callee]
		if rc := g.file.ResolvedCalls[c]; rc != nil {
			target = rc
		}
		if target != nil {
			hit = g.mayCallIndirect[target.Name]
			return
		}
		base := c.Callee
		if dot := strings.IndexByte(base, '.'); dot > 0 {
			base = base[:dot]
		}
		if entry, isVar := g.lookupVarEntry(base); isVar {
			_, isIface := g.ifaces[entry.ty.Name]
			hit = isIface || entry.ty.Name == "Func"
		} else if _, _, isEnumVar := g.enumVariantCall(c.Callee); isEnumVar {
			return
		} else if strings.Contains(c.Callee, ".") {
			hit = true // a variable declared inside the body
		} else if !isPureBuiltin(base) && !isImpureRuntimeName(base) {
			hit = true
		}
	}}.stmts(stmts)
	return hit
}

func isImpureRuntimeName(name string) bool {
	return isObjectCapBuiltin(name) || isViperTerminatingBuiltin(name) || strings.HasPrefix(name, "print_")
}

// typeForgotten reports whether an indirect call may change an object of type Ref[sd],
// including changes to any nested Ref child held inside sd (both predicate-backed and flat).
func (g *vipergen) typeForgotten(sd *StructDecl, seen map[string]bool) bool {
	if sd == nil || seen[sd.Name] || g.persistentRefStructs[sd.Name] {
		return false
	}
	seen[sd.Name] = true
	if len(g.indirectWrites[sd.Name]) > 0 {
		return true
	}
	for _, f := range sd.Fields {
		if childSD, ok := g.refFieldChildStruct(f.Type); ok && g.typeForgotten(childSD, seen) {
			return true
		}
	}
	return false
}

type heldRef struct {
	vName string
	sd    *StructDecl
}

// heldRefs lists every variable or temporary of this method that can name a heap object whose
// contents an indirect call may change.
func (g *vipergen) heldRefs(visibleOnly bool) []heldRef {
	seen := map[string]bool{}
	var out []heldRef
	add := func(vn, sn string) {
		sd := g.structs[strings.TrimPrefix(sn, "Ref:")]
		if !seen[vn] && g.typeForgotten(sd, map[string]bool{}) {
			seen[vn] = true
			out = append(out, heldRef{vn, sd})
		}
	}
	if visibleOnly {
		for _, e := range g.visibleVarsSorted() {
			if e.isRef {
				add(e.vName, e.refType)
			}
		}
		return out
	}
	for _, sc := range g.scopes {
		for _, e := range sc {
			if e.isRef {
				add(e.vName, e.refType)
			}
		}
	}
	for _, o := range g.refOrigins {
		add(o.vName, o.ty.DType)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].vName < out[j].vName })
	return out
}

// trackRefOrigin keeps a method-wide name for a heap object that a call or `new` returned, so it
// can still be found when the program only keeps it inside another value.
func (g *vipergen) trackRefOrigin(buf *bytes.Buffer, ind, vName string, ty TypeRef) {
	sd := g.structs[strings.TrimPrefix(ty.DType, "Ref:")]
	if ty.Name != "Ref" || sd == nil || g.inSpec || !g.typeForgotten(sd, map[string]bool{}) {
		return
	}
	on := fmt.Sprintf("__org_%d", len(g.refOrigins)+1)
	g.refOrigins = append(g.refOrigins, viperVarEntry{vName: on, ty: TypeRef{Name: "Ref", DType: sd.Name}})
	fmt.Fprintf(buf, "%s%s := %s\n", ind, on, vName)
}

func (g *vipergen) refFieldChildStruct(ty TypeRef) (*StructDecl, bool) {
	if ty.Name != "Ref" {
		return nil, false
	}
	childName := strings.TrimPrefix(ty.DType, "Ref:")
	if childName == "" && len(ty.Inner) > 0 && ty.Inner[0] != nil {
		childName = ty.Inner[0].Name
	}
	sd, ok := g.structs[childName]
	if !ok || len(sd.Fields) == 0 || !g.refStructs[childName] {
		return nil, false
	}
	return sd, true
}

func (g *vipergen) structHasFlatNestedRef(sd *StructDecl) bool {
	if sd == nil || g.refUsesPredicate(sd) {
		return false
	}
	for _, f := range sd.Fields {
		if _, ok := g.refFieldChildStruct(f.Type); ok {
			return true
		}
	}
	return false
}

func (g *vipergen) structOrNestedHasIndirectWrites(sd *StructDecl, seen map[string]bool) bool {
	if sd == nil || seen[sd.Name] {
		return false
	}
	seen[sd.Name] = true
	if len(g.indirectWrites[sd.Name]) > 0 {
		return true
	}
	for _, f := range sd.Fields {
		if childSD, ok := g.refFieldChildStruct(f.Type); ok {
			if g.structOrNestedHasIndirectWrites(childSD, seen) {
				return true
			}
		}
	}
	return false
}

// flatUniformPermAsserts returns Viper assertion expressions checking that every field
// of sd (and recursively every reachable nested Ref child's fields/predicate) carries the
// exact same permission as pVar. Failing closed on any mismatch prevents a uniform-perm
// forget stub or loop invariant from leaving a leftover share holding stale values.
func (g *vipergen) flatUniformPermAsserts(sd *StructDecl, vExpr, pVar, activeGuard string, isRoot bool, seen map[string]bool) []string {
	if sd == nil || seen[sd.Name] {
		return nil
	}
	seen[sd.Name] = true
	defer delete(seen, sd.Name)
	var out []string
	var fieldChecks []string
	for i, f := range sd.Fields {
		if isRoot && i == 0 {
			continue // pVar was measured directly from sd.Fields[0]
		}
		pl := vExpr + "." + viperHeapField(sd.Name, f.Name)
		fieldChecks = append(fieldChecks, fmt.Sprintf("perm(%s) == %s", pl, pVar))
	}
	if len(fieldChecks) > 0 {
		out = append(out, fmt.Sprintf("(%s) ==> (%s)", activeGuard, strings.Join(fieldChecks, " && ")))
	}
	for _, f := range sd.Fields {
		childSD, ok := g.refFieldChildStruct(f.Type)
		if !ok {
			continue
		}
		pl := vExpr + "." + viperHeapField(sd.Name, f.Name)
		childGuard := fmt.Sprintf("%s && %s > none && %s != null", activeGuard, pVar, pl)
		if g.refUsesPredicate(childSD) {
			if !g.persistentRefStructs[childSD.Name] {
				out = append(out, fmt.Sprintf("(%s) ==> perm(%s(%s)) == %s", childGuard, viperRefInvName(childSD.Name), pl, pVar))
			}
		} else {
			out = append(out, g.flatUniformPermAsserts(childSD, pl, pVar, childGuard, false, seen)...)
		}
	}
	return out
}

func (g *vipergen) emitForget(buf *bytes.Buffer, ind string, r heldRef, unless string) {
	one := func(stub, res string, ensures []string) {
		g.ensureStub(viperStubDecl{
			name:     stub,
			params:   []viperTypedParam{{name: "r", vtype: "Ref"}, {name: "p", vtype: "Perm"}},
			requires: []string{"p >= none", "acc(" + res + ", p)"},
			ensures:  append([]string{"acc(" + res + ", p)"}, ensures...),
		})
		held := fmt.Sprintf("perm(%s)", strings.Replace(res, "(r)", "("+r.vName+")", 1))
		if strings.HasPrefix(res, "r.") {
			held = fmt.Sprintf("perm(%s.%s)", r.vName, res[2:])
		}
		fmt.Fprintf(buf, "%s%s(%s, (%s == null%s ? none : %s))\n", ind, stub, r.vName, r.vName, unless, held)
	}
	// When a flat struct has nested Ref fields and either the struct or any nested Ref child
	// has indirect writes, forget the entire flat bundle in one uniform-permission stub call
	// after explicitly asserting that all reachable fields carry the exact same permission p
	// (fail-closed against split/unequal permissions or first-field-none).
	if g.structHasFlatNestedRef(r.sd) && g.structOrNestedHasIndirectWrites(r.sd, map[string]bool{}) && len(r.sd.Fields) > 0 {
		stubName := "__aion_forget_flat_" + viperSanitizeRaw(r.sd.Name)
		parts := g.flatRefPermParts(r.sd, "r", "p", nil, map[string]bool{r.sd.Name: true})
		if len(parts) > 0 {
			bundle := strings.Join(parts, " && ")
			g.ensureStub(viperStubDecl{
				name:     stubName,
				params:   []viperTypedParam{{name: "r", vtype: "Ref"}, {name: "p", vtype: "Perm"}},
				requires: []string{"p >= none", "p > none ==> (" + bundle + ")"},
				ensures:  []string{"p > none ==> (" + bundle + ")"},
			})
			firstField := r.vName + "." + viperHeapField(r.sd.Name, r.sd.Fields[0].Name)
			pv := g.freshTmp("fperm")
			fmt.Fprintf(buf, "%svar %s: Perm\n%s%s := (%s == null%s ? none : perm(%s))\n", ind, pv, ind, pv, r.vName, unless, firstField)
			activeGuard := fmt.Sprintf("!(%s == null%s)", r.vName, unless)
			for _, a := range g.flatUniformPermAsserts(r.sd, r.vName, pv, activeGuard, true, map[string]bool{}) {
				fmt.Fprintf(buf, "%sassert %s\n", ind, a)
			}
			fmt.Fprintf(buf, "%s%s(%s, %s)\n", ind, stubName, r.vName, pv)
			return
		}
	}
	var names []string
	for nm := range g.indirectWrites[r.sd.Name] {
		names = append(names, nm)
	}
	sort.Strings(names)
	for _, nm := range names {
		res := "r." + viperHeapField(r.sd.Name, nm)
		ft := g.structFieldType(r.sd.Name, nm)
		var ens []string
		for _, cl := range g.valueTypeBoundsClauses(ft, res) {
			ens = append(ens, fmt.Sprintf("p > none ==> (%s)", cl))
		}
		one(fmt.Sprintf("__aion_forget_%s_%s", viperSanitizeRaw(r.sd.Name), viperSanitizeRaw(nm)), res, ens)
	}
	if g.refUsesPredicate(r.sd) {
		one("__aion_forget_all_"+viperSanitizeRaw(r.sd.Name), viperRefInvName(r.sd.Name)+"(r)", nil)
	}
}

// forgetAfterIndirect drops everything an interface or closure call may have changed: heap fields
// and variables that a closure captured by reference.
func (g *vipergen) forgetAfterIndirect(buf *bytes.Buffer, ind string) {
	g.havocByRefCapturedVars(buf, ind)
	if g.inGhost || g.inSpec {
		return
	}
	// An opened parameter is closed, forgotten whole and opened again: its rules still hold, its
	// children stay with it, and so do the fields that no such call writes.
	held := g.heldRefs(false)
	var reopen []string
	for _, r := range held {
		perm := g.openRefPerm(r.vName)
		if perm == "" {
			continue
		}
		bundle := fmt.Sprintf("acc(%s(%s), %s)", viperRefInvName(r.sd.Name), r.vName, perm)
		again := "unfold " + bundle
		for _, f := range r.sd.Fields {
			if g.indirectWrites[r.sd.Name][f.Name] {
				continue
			}
			place, kept := r.vName+"."+viperHeapField(r.sd.Name, f.Name), g.freshTmp("kept")
			fmt.Fprintf(buf, "%svar %s: %s\n%sif (%s != null) { %s := %s }\n", ind, kept, g.viperType(f.Type), ind, r.vName, kept, place)
			again += fmt.Sprintf("; inhale %s == %s", place, kept)
		}
		fmt.Fprintf(buf, "%sif (%s != null) { fold %s }\n", ind, r.vName, bundle)
		reopen = append(reopen, fmt.Sprintf("%sif (%s != null) { %s }\n", ind, r.vName, again))
	}
	for _, r := range held {
		g.emitForget(buf, ind, r, "")
	}
	buf.WriteString(strings.Join(reopen, ""))
}

// loopHeldPerms handles a loop whose body may make an indirect call. It returns, per visible Ref,
// the variable holding how much of the object the loop takes along (all that is held now), and a
// function that forgets the objects left outside once the loop is done.
func (g *vipergen) loopHeldPerms(buf *bytes.Buffer, ind string, s *WhileStmt, reassigned map[string]bool) (map[string][]string, func()) {
	if g.inGhost || !(g.bodyMayCallIndirect(s.Body) || g.bodyMayCallIndirect([]Stmt{&ExprStmt{Expr: s.Cond}})) {
		return nil, func() {}
	}
	taken := map[string][]string{}
	unless := ""
	prevSameType := map[string][]string{}
	refs := g.heldRefs(true)
	// Process open-parameter refs first so local aliases of an open parameter get deduplicated
	// rather than shadowing the parameter's fixed openRefClause permission.
	var ordered []heldRef
	for _, r := range refs {
		if g.openRefClause(r.vName, r.sd) != "" {
			ordered = append(ordered, r)
		}
	}
	for _, r := range refs {
		if g.openRefClause(r.vName, r.sd) == "" {
			ordered = append(ordered, r)
		}
	}
	for _, r := range ordered {
		moved := false
		for _, e := range g.visibleVarsSorted() {
			moved = moved || (e.vName == r.vName && reassigned[e.aionName])
		}
		if moved {
			g.emitForget(buf, ind, r, "")
			continue
		}
		unless += fmt.Sprintf(" || %%s == %s", r.vName)
		if cl := g.openRefClause(r.vName, r.sd); cl != "" {
			taken[r.vName] = []string{cl}
			prevSameType[r.sd.Name] = append(prevSameType[r.sd.Name], r.vName)
			continue
		}
		skipCond := r.vName + " == null"
		guardCond := r.vName + " != null"
		if prevs := prevSameType[r.sd.Name]; len(prevs) > 0 {
			for _, prev := range prevs {
				skipCond += " || " + r.vName + " == " + prev
			}
			guardCond = "!(" + skipCond + ")"
		}
		prevSameType[r.sd.Name] = append(prevSameType[r.sd.Name], r.vName)
		if g.structHasFlatNestedRef(r.sd) && len(r.sd.Fields) > 0 {
			firstPlace := r.vName + "." + viperHeapField(r.sd.Name, r.sd.Fields[0].Name)
			pv := g.freshTmp("held")
			fmt.Fprintf(buf, "%svar %s: Perm\n%s%s := (%s ? none : perm(%s))\n", ind, pv, ind, pv, skipCond, firstPlace)
			for _, a := range g.flatUniformPermAsserts(r.sd, r.vName, pv, guardCond, true, map[string]bool{}) {
				fmt.Fprintf(buf, "%sassert %s\n", ind, a)
			}
			parts := g.flatRefPermParts(r.sd, r.vName, pv, nil, map[string]bool{r.sd.Name: true})
			if len(parts) > 0 {
				taken[r.vName] = []string{fmt.Sprintf("%s >= none && ((%s != null && %s > none) ==> (%s))", pv, r.vName, pv, strings.Join(parts, " && "))}
				continue
			}
		}
		var res []string
		if g.refUsesPredicate(r.sd) {
			res = append(res, viperRefInvName(r.sd.Name)+"("+r.vName+")")
		} else {
			for _, f := range r.sd.Fields {
				res = append(res, r.vName+"."+viperHeapField(r.sd.Name, f.Name))
			}
		}
		for i, place := range res {
			pv := g.freshTmp("held")
			fmt.Fprintf(buf, "%svar %s: Perm\n%s%s := (%s ? none : perm(%s))\n", ind, pv, ind, pv, skipCond, place)
			cl := fmt.Sprintf("%s >= none && (%s != null ==> acc(%s, %s))", pv, r.vName, place, pv)
			taken[r.vName] = append(taken[r.vName], cl)
			if !g.refUsesPredicate(r.sd) {
				for _, w := range g.valueTypeBoundsClauses(r.sd.Fields[i].Type, place) {
					taken[r.vName] = append(taken[r.vName], fmt.Sprintf("(%s != null && %s > none) ==> (%s)", r.vName, pv, w))
				}
			}
		}
	}
	return taken, func() {
		for _, r := range g.heldRefs(false) {
			if _, carried := taken[r.vName]; !carried {
				g.emitForget(buf, ind, r, strings.ReplaceAll(unless, "%s", r.vName))
			}
		}
	}
}

// openRefPerm is the share a function has of a parameter whose bundle it opened at its start (see
// autoUnfolded), or "" for any other variable.
func (g *vipergen) openRefPerm(vName string) string {
	if g.curFn == nil {
		return ""
	}
	for _, p := range g.curFn.Params {
		if g.refUnfoldedInScope[p.Name] && g.scopes[0][p.Name].vName == vName {
			if p.Mode == ModeMut {
				return "write"
			}
			return "1/2"
		}
	}
	return ""
}

// openRefClause says what a loop takes along of an opened parameter: all that its bundle holds.
func (g *vipergen) openRefClause(vName string, sd *StructDecl) string {
	perm := g.openRefPerm(vName)
	if perm == "" {
		return ""
	}
	return fmt.Sprintf("%s != null ==> %s", vName, strings.Join(g.bundleParts(sd, vName, perm), " && "))
}
