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

// isRecursiveRefStruct reports whether sd has any field of type Ref[U] pointing to a struct U.
func (g *vipergen) isRecursiveRefStruct(sd *StructDecl) bool {
	if sd == nil {
		return false
	}
	for _, fld := range sd.Fields {
		if fld.Type.Name == "Ref" {
			dt := strings.TrimPrefix(fld.Type.DType, "Ref:")
			if child, ok := g.structs[dt]; ok && len(child.Fields) > 0 {
				return true
			}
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

// refParamPermClauses builds separation-logic permission clauses for a `Ref[T]` parameter,
// mirroring Aion's Law of Exclusivity (`mut` = full write, read-only = 1/2 shared read).
func (g *vipergen) refParamPermClauses(p Param, vName string) []string {
	sd, ok := g.structs[p.Type.DType]
	if !ok || len(sd.Fields) == 0 {
		return nil
	}
	perm := "1/2"
	if p.Mode == ModeMut || p.Mode == ModeSink {
		perm = "write"
	}
	// If auto-fold is enabled or the struct is recursive, use RefInv_<T>.
	// Persistent immutable recursive Ref[T] structs use duplicable `wildcard` permission.
	if g.refUsesPredicate(sd) {
		if g.persistentRefStructs[sd.Name] {
			return []string{fmt.Sprintf("acc(%s(%s), wildcard)", viperRefInvName(sd.Name), vName)}
		}
		if perm == "write" {
			return []string{fmt.Sprintf("%s != null ==> %s(%s)", vName, viperRefInvName(sd.Name), vName)}
		}
		return []string{fmt.Sprintf("%s != null ==> acc(%s(%s), %s)", vName, viperRefInvName(sd.Name), vName, perm)}
	}
	var clauses []string
	var fieldPerms []string
	for _, fld := range sd.Fields {
		hf := viperHeapField(sd.Name, fld.Name)
		if perm == "write" {
			fieldPerms = append(fieldPerms, fmt.Sprintf("acc(%s.%s)", vName, hf))
		} else {
			fieldPerms = append(fieldPerms, fmt.Sprintf("acc(%s.%s, %s)", vName, hf, perm))
		}
		if wp := viperIntWidthPred(fld.Type.Name); wp != "" {
			fieldPerms = append(fieldPerms, fmt.Sprintf("%s(%s.%s)", wp, vName, hf))
		}
	}
	clauses = append(clauses, fmt.Sprintf("%s != null ==> (%s)", vName, strings.Join(fieldPerms, " && ")))
	return clauses
}

// refReturnPermClauses returns exit permission clauses for a function returning `Ref[T]`.
// Constructors (returning freshly allocated Ref[T] with no shared read-only Ref[T] param of the same type)
// transfer full write permission to callers; structs with invariants/recursion return RefInv_<T>.
func (g *vipergen) refReturnPermClauses(fn *FnDecl, rt TypeRef, rn string) []string {
	rsd, ok := g.structs[rt.DType]
	if !ok || len(rsd.Fields) == 0 {
		return nil
	}
	if g.refUsesPredicate(rsd) {
		if g.persistentRefStructs[rsd.Name] {
			return []string{fmt.Sprintf("acc(%s(%s), wildcard)", viperRefInvName(rsd.Name), rn)}
		}
		return []string{fmt.Sprintf("%s != null ==> %s(%s)", rn, viperRefInvName(rsd.Name), rn)}
	}
	// Only return full write field perms when fn does not also borrow a read-only Ref[T] param of the same type
	// (avoiding aliasing/double-permission conflicts on read-only traversal helpers).
	for _, p := range fn.Params {
		if p.Type.Name == "Ref" && p.Type.DType == rt.DType && p.Mode != ModeSink {
			return nil
		}
	}
	return g.refParamPermClauses(Param{Type: rt, Mode: ModeMut}, rn)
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
		if child := g.childBundle(fld); child != "" {
			if g.persistentRefStructs[sd.Name] && g.persistentRefStructs[strings.TrimPrefix(fld.Type.DType, "Ref:")] {
				parts = append(parts, child+"("+pl+")")
			} else if perm == "" {
				parts = append(parts, fmt.Sprintf("(%s != null ==> %s(%s))", pl, child, pl))
			} else {
				// A share of none for a missing child: `==>` would split the proof in two each time.
				parts = append(parts, fmt.Sprintf("acc(%s(%s), %s != null ? %s : none)", child, pl, pl, perm))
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

// childBundle names the bundle an object holds for one of its Ref fields, or "".
func (g *vipergen) childBundle(f StructField) string {
	if f.Type.Name != "Ref" {
		return ""
	}
	child := strings.TrimPrefix(f.Type.DType, "Ref:")
	if sd, ok := g.structs[child]; ok && len(sd.Fields) > 0 && g.refStructs[child] {
		return viperRefInvName(child)
	}
	return ""
}
