package main

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

func sanitizeCIdent(s string) string {
	r := strings.NewReplacer(":", "_", "-", "_", ">", "_", ",", "__", ".", "__", "(", "L_", ")", "_R")
	return r.Replace(s)
}

// fnSigKey spells a function type as "fn:P,P->R". A parameter that is itself built from a
// function type is put in brackets, so its own "," and "->" are not read as the outer ones.
func fnSigKey(paramTys []string, retTy string) string {
	ps := make([]string, len(paramTys))
	for i, p := range paramTys {
		if strings.Contains(p, "->") {
			p = "(" + p + ")"
		}
		ps[i] = p
	}
	return "fn:" + strings.Join(ps, ",") + "->" + retTy
}

func parseFnSig(ty string) ([]string, string) {
	body := strings.TrimPrefix(ty, "fn:")
	var ps []string
	depth, start := 0, 0
	add := func(end int) {
		p := body[start:end]
		if strings.HasPrefix(p, "(") {
			p = p[1 : len(p)-1]
		}
		ps = append(ps, p)
	}
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				add(i)
				start = i + 1
			}
		case '-':
			if depth == 0 {
				if i > 0 {
					add(i)
				}
				return ps, body[i+2:]
			}
		}
	}
	return nil, "i64"
}

// containerKey is the part of a container's type name after "slice:", "map:", "chan:" or
// "mutex:". DType loses function types and nested maps, so those are rebuilt from Inner.
func (g *cgen) containerKey(t TypeRef) string {
	if !lossyDType(t) {
		return t.DType
	}
	key := g.elemKey(*t.Inner[len(t.Inner)-1])
	if t.Name == "Map" {
		return t.Inner[0].Name + ":" + key
	}
	return key
}

func (g *cgen) elemKey(t TypeRef) string {
	switch t.Name {
	case "Func":
		return g.fnValTyOf(t)
	case "Slice", "Map", "Chan", "Mutex":
		return t.Name + ":" + g.containerKey(t)
	case "Array":
		if len(t.Inner) == 1 && t.Inner[0] != nil {
			return fmt.Sprintf("Array:%d:%s", t.ArrayLen, g.elemKey(*t.Inner[0]))
		}
		return "Array:" + t.DType
	}
	return containerElemKey(t)
}

func lossyDType(t TypeRef) bool {
	switch t.Name {
	case "Slice", "Array", "Map", "Chan", "Mutex":
	default:
		return false
	}
	if len(t.Inner) == 0 || t.Inner[len(t.Inner)-1] == nil {
		return false
	}
	in := *t.Inner[len(t.Inner)-1]
	if in.Name == "Func" || lossyDType(in) {
		return true
	}
	return t.Name == "Map" && (in.Name == "Map" || in.Name == "Chan" || in.Name == "Mutex")
}

func fnCType(ty string) string {
	return "AionFn_" + sanitizeCIdent(strings.TrimPrefix(ty, "fn:"))
}

func mapCType(ty string) string {
	switch ty {
	case "map:str:i64":
		return "AionMapStrI64"
	case "map:str:str":
		return "AionMapStrStr"
	}
	// The length keeps `Map[A_B, C]` apart from `Map[A, B_C]`.
	if key, _, _ := strings.Cut(strings.TrimPrefix(ty, "map:"), ":"); !isScalarKey(key) {
		return fmt.Sprintf("AionMap_%d_%s", len(key), sanitizeCIdent(strings.TrimPrefix(ty, "map:")))
	}
	return "AionMap_" + sanitizeCIdent(strings.TrimPrefix(ty, "map:"))
}

func chanCType(ty string) string {
	return "AionChan_" + sanitizeCIdent(strings.TrimPrefix(ty, "chan:"))
}

func mutexCType(ty string) string {
	return "AionMutex_" + sanitizeCIdent(strings.TrimPrefix(ty, "mutex:"))
}

func (g *cgen) elemValTyFromKey(v string) string {
	if strings.HasPrefix(v, "Ref:") {
		return "ref:" + strings.TrimPrefix(v, "Ref:")
	}
	if strings.HasPrefix(v, "Slice:") {
		return g.sliceValTyFromDType(strings.TrimPrefix(v, "Slice:"))
	}
	if strings.HasPrefix(v, "Array:") {
		rest := strings.TrimPrefix(v, "Array:")
		if n, ek, ok := parseArrayDType(rest); ok {
			return fmt.Sprintf("arr:%d:%s", n, g.elemValTyFromKey(ek))
		}
	}
	if strings.HasPrefix(v, "Map:") {
		return "map:" + strings.TrimPrefix(v, "Map:")
	}
	if strings.HasPrefix(v, "Chan:") {
		return "chan:" + strings.TrimPrefix(v, "Chan:")
	}
	if strings.HasPrefix(v, "Mutex:") {
		return "mutex:" + strings.TrimPrefix(v, "Mutex:")
	}
	if _, ok := g.structs[v]; ok {
		return "struct:" + v
	}
	if _, ok := g.enums[v]; ok {
		return "enum:" + v
	}
	if _, ok := g.ifaces[v]; ok {
		return "iface:" + v
	}
	return v
}

func (g *cgen) mapKeyValTy(mapTy string) (string, string) {
	body := strings.TrimPrefix(mapTy, "map:")
	colon := strings.IndexByte(body, ':')
	if colon < 0 {
		return "str", "i64"
	}
	return g.elemValTyFromKey(body[:colon]), g.elemValTyFromKey(body[colon+1:])
}

func (g *cgen) zeroExprFor(ty string) string {
	switch {
	case ty == "i64" || ty == "bool":
		return "0"
	case ty == "f32":
		return "0.0f"
	case ty == "f64":
		return "0.0"
	case ty == "u8x16":
		return "aion_simd_splat_u8x16(0)"
	case ty == "u8x32":
		return "aion_simd_splat_u8x32(0)"
	case ty == "f32x4":
		return "aion_simd_splat_f32x4(0.0f)"
	case ty == "i32x4":
		return "aion_simd_splat_i32x4(0)"
	case ty == "str":
		return `aion_str_lit("")`
	case strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "slice:") || strings.HasPrefix(ty, "map:") || strings.HasPrefix(ty, "chan:") || strings.HasPrefix(ty, "mutex:") || ty == "cap:Dir" || ty == "cap:Rand" || ty == "idmap" || ty == "weak":
		return "NULL"
	case strings.HasPrefix(ty, "arr:"):
		return fmt.Sprintf("%s_zero()", arrCType(ty))
	default:
		return fmt.Sprintf("((%s){0})", cType(ty))
	}
}

func (g *cgen) fnValTyOf(t TypeRef) string {
	var ps []string
	for _, pt := range t.FnParams {
		ps = append(ps, g.valTy(pt))
	}
	rt := "i64"
	if t.FnRet != nil {
		rt = g.valTy(*t.FnRet)
	}
	return fnSigKey(ps, rt)
}

func (g *cgen) fnValTyOfDecl(fn *FnDecl) string {
	var ps []string
	for _, p := range fn.Params {
		ps = append(ps, g.valTy(p.Type))
	}
	return fnSigKey(ps, g.valTy(fn.RetType))
}

func (g *cgen) fnValTyOfLit(fl *FnLitExpr) string {
	var ps []string
	for _, p := range fl.Params {
		ps = append(ps, g.valTy(p.Type))
	}
	return fnSigKey(ps, g.valTy(fl.RetType))
}

// collectMapsAndClosures discovers every custom Map[K,V], Chan[T], Mutex[T], custom Slice,
// fixed-size Array, every distinct fn: signature, every FnLitExpr, and every top-level function referenced as a first-class value.
func (g *cgen) collectMapsAndClosures(f *File, reach map[string]bool) ([]string, []string, []string, []string, []string, []string, []*FnLitExpr, []string) {
	mapSet := map[string]bool{}
	chanSet := map[string]bool{}
	mutexSet := map[string]bool{}
	sliceSet := map[string]bool{}
	arrSet := map[string]bool{}
	sigSet := map[string]bool{}
	wrapSet := map[string]bool{}
	var lits []*FnLitExpr
	g.closID = map[*FnLitExpr]int{}

	addSliceValTy := func(st string) {
		for strings.HasPrefix(st, "slice:") {
			dt := strings.TrimPrefix(st, "slice:")
			isBuiltin := dt == "u8" || dt == "i64" || dt == "f32" || dt == "str" ||
				strings.HasPrefix(dt, "ref:") || strings.HasPrefix(dt, "chan:") || strings.HasPrefix(dt, "mutex:")
			if !isBuiltin {
				if _, isS := g.structs[dt]; !isS {
					if _, isE := g.enums[dt]; !isE {
						if _, isI := g.ifaces[dt]; !isI {
							sliceSet[st] = true
						}
					}
				}
			}
			if strings.HasPrefix(dt, "slice:") {
				st = dt
			} else {
				break
			}
		}
	}

	var addArrValTy func(at string)
	addArrValTy = func(at string) {
		if !strings.HasPrefix(at, "arr:") || arrSet[at] {
			return
		}
		arrSet[at] = true
		if _, et, ok := arrayValTyParts(at); ok {
			if strings.HasPrefix(et, "arr:") {
				addArrValTy(et)
			}
			addSliceValTy(g.sliceValTyOfElem(et))
		}
	}

	addMap := func(mt string) {
		mapSet[mt] = true
		if kt, _ := g.mapKeyValTy(mt); kt != "str" {
			addSliceValTy(keySliceTy(kt))
		}
	}

	var addType func(t TypeRef)
	addType = func(t TypeRef) {
		if t.Name == "Array" {
			addArrValTy(g.valTy(t))
		}
		if t.Name == "Slice" {
			addSliceValTy(g.valTy(t))
		}
		if t.Name == "Map" && t.DType != "" && t.DType != "str:i64" && t.DType != "str:str" {
			addMap(g.valTy(t))
		}
		if t.Name == "Chan" && t.DType != "" {
			chanSet[g.valTy(t)] = true
		}
		if t.Name == "Mutex" && t.DType != "" {
			mutexSet[g.valTy(t)] = true
		}
		if t.Name == "Func" {
			sigSet[g.fnValTyOf(t)] = true
			for _, fp := range t.FnParams {
				addType(fp)
			}
			if t.FnRet != nil {
				addType(*t.FnRet)
			}
		}
		for _, in := range t.Inner {
			if in != nil {
				addType(*in)
			}
		}
	}

	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue // only its instances, listed beside it, have concrete field types
		}
		for _, fld := range sd.Fields {
			addType(fld.Type)
		}
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		for _, v := range ed.Variants {
			if v.HasType {
				addType(v.Type)
			}
		}
	}
	for _, id := range f.Interfaces {
		for _, m := range id.Methods {
			for _, p := range m.Params {
				addType(p.Type)
			}
			addType(m.RetType)
			for _, rt := range m.RetTypes {
				addType(rt)
			}
		}
	}

	// Full types of the current function's variables. A capture's type comes from the checker,
	// which keeps no Inner for an inferred container, so its function type is restored from here.
	var declared map[string]TypeRef
	noteDecl := func(s *VarDeclStmt) {
		switch init := s.Init.(type) {
		case *CallExpr:
			if s.Type == nil && init.MakeType != nil {
				declared[s.Name] = *init.MakeType
				return
			}
		case *IdentExpr:
			if t, ok := declared[init.Name]; ok && s.Type == nil {
				declared[s.Name] = t
				return
			}
		}
		delete(declared, s.Name)
		if s.Type != nil {
			declared[s.Name] = *s.Type
		}
	}

	var scanExpr func(e Expr, locals map[string]bool)
	var scanStmts func(stmts []Stmt, locals map[string]bool)
	scanExpr = func(e Expr, locals map[string]bool) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if !locals[ex.Name] {
				if fn, ok := g.funcs[ex.Name]; ok && (fn.ExternABI == "C" || reach[ex.Name]) && len(fn.RetTypes) == 0 {
					wrapSet[ex.Name] = true
					sigSet[g.fnValTyOfDecl(fn)] = true
				}
			}
		case *BinaryExpr:
			scanExpr(ex.Left, locals)
			scanExpr(ex.Right, locals)
		case *UnaryExpr:
			scanExpr(ex.X, locals)
		case *FieldExpr:
			scanExpr(ex.X, locals)
		case *IndexExpr:
			scanExpr(ex.BaseExpr, locals)
			scanExpr(ex.Index, locals)
			for _, r := range ex.Rest {
				scanExpr(r, locals)
			}
		case *SliceExpr:
			scanExpr(ex.Lo, locals)
			scanExpr(ex.Hi, locals)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				scanExpr(fld.Value, locals)
			}
		case *CallExpr:
			if ex.MakeType != nil {
				addType(*ex.MakeType)
			} else if strings.HasPrefix(ex.Callee, "make_slice_") {
				dt := strings.TrimPrefix(ex.Callee, "make_slice_")
				addSliceValTy(g.sliceValTyFromDType(dt))
			} else if strings.HasPrefix(ex.Callee, "make_map:") {
				dt := strings.TrimPrefix(ex.Callee, "make_map:")
				if dt != "str:i64" && dt != "str:str" {
					addMap("map:" + dt)
				}
			} else if strings.HasPrefix(ex.Callee, "make_chan:") {
				chanSet["chan:"+strings.TrimPrefix(ex.Callee, "make_chan:")] = true
			} else if strings.HasPrefix(ex.Callee, "make_mutex:") {
				mutexSet["mutex:"+strings.TrimPrefix(ex.Callee, "make_mutex:")] = true
			}
			for _, a := range ex.Args {
				scanExpr(a.Expr, locals)
			}
		case *FnLitExpr:
			if g.meaning.ClosureOwners[ex] == nil {
				return // only in `ghost` code, which never runs
			}
			if _, seen := g.closID[ex]; !seen {
				g.closID[ex] = len(lits)
				lits = append(lits, ex)
				sigSet[g.fnValTyOfLit(ex)] = true
				inner := map[string]bool{}
				for k, v := range locals {
					inner[k] = v
				}
				for i, ci := range ex.Captures {
					if t, ok := declared[ci.Name]; ok && len(ci.Ty.Inner) == 0 && t.Name == ci.Ty.Name && lossyDType(t) {
						ex.Captures[i].Ty = t
					}
				}
				for _, p := range ex.Params {
					addType(p.Type)
					declared[p.Name] = p.Type
					inner[p.Name] = true
				}
				addType(ex.RetType)
				scanStmts(ex.Body, inner)
			}
		}
	}
	scanStmts = func(stmts []Stmt, outer map[string]bool) {
		locals := map[string]bool{}
		for n := range outer {
			locals[n] = true
		}
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Type != nil {
					addType(*s.Type)
				}
				scanExpr(s.Init, locals)
				locals[s.Name] = true
				noteDecl(s)
			case *MultiVarDeclStmt:
				scanExpr(s.Init, locals)
				for _, nm := range s.Names {
					locals[nm] = true
				}
			case *AssignStmt:
				scanExpr(s.Value, locals)
			case *MultiAssignStmt:
				scanExpr(s.Init, locals)
			case *FieldAssignStmt:
				scanExpr(s.Value, locals)
			case *IndexAssignStmt:
				scanExpr(s.Index, locals)
				for _, r := range s.Rest {
					scanExpr(r, locals)
				}
				scanExpr(s.Value, locals)
			case *ReturnStmt:
				if len(s.Values) > 0 {
					for _, v := range s.Values {
						scanExpr(v, locals)
					}
				} else {
					scanExpr(s.Value, locals)
				}
			case *ExprStmt:
				scanExpr(s.Expr, locals)
			case *IfStmt:
				scanExpr(s.Cond, locals)
				scanStmts(s.Then, locals)
				scanStmts(s.Else, locals)
			case *WhileStmt:
				scanExpr(s.Cond, locals)
				scanStmts(s.Body, locals)
			case *SwitchStmt:
				scanExpr(s.Expr, locals)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						scanExpr(v, locals)
					}
					scanStmts(sc.Body, locals)
				}
			case *MatchStmt:
				scanExpr(s.Expr, locals)
				for _, arm := range s.Arms {
					inner := map[string]bool{arm.Binding: true}
					mergeNames(&inner, locals)
					scanStmts(arm.Body, inner)
				}
			case *RegionStmt:
				scanStmts(s.Body, locals)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt}, locals)
			case *WithStmt:
				scanExpr(s.Target, locals)
				inner := map[string]bool{s.Name: true}
				mergeNames(&inner, locals)
				scanStmts(s.Body, inner)
			}
		}
	}

	for _, fn := range f.Funcs {
		if !reach[fn.Name] {
			continue
		}
		locals := map[string]bool{}
		declared = map[string]TypeRef{}
		for _, p := range fn.Params {
			addType(p.Type)
			declared[p.Name] = p.Type
			locals[p.Name] = true
		}
		addType(fn.RetType)
		for _, rt := range fn.RetTypes {
			addType(rt)
		}
		scanStmts(fn.Body, locals)
	}

	var maps, chans, mutexes, slices, sigs, wraps []string
	for m := range mapSet {
		maps = append(maps, m)
	}
	for ch := range chanSet {
		chans = append(chans, ch)
	}
	for mu := range mutexSet {
		mutexes = append(mutexes, mu)
	}
	for sl := range sliceSet {
		slices = append(slices, sl)
	}
	var arrays []string
	for ar := range arrSet {
		arrays = append(arrays, ar)
	}
	for s := range sigSet {
		sigs = append(sigs, s)
	}
	for w := range wrapSet {
		wraps = append(wraps, w)
	}
	sort.Strings(maps)
	sort.Strings(chans)
	sort.Strings(mutexes)
	sort.Slice(slices, func(i, j int) bool {
		di := strings.Count(slices[i], "slice:")
		dj := strings.Count(slices[j], "slice:")
		if di != dj {
			return di < dj
		}
		return slices[i] < slices[j]
	})
	sort.Slice(arrays, func(i, j int) bool {
		di := strings.Count(arrays[i], "arr:")
		dj := strings.Count(arrays[j], "arr:")
		if di != dj {
			return di < dj
		}
		return arrays[i] < arrays[j]
	})
	// A signature that mentions another one is defined after it.
	sort.Slice(sigs, func(i, j int) bool {
		di, dj := strings.Count(sigs[i], "->"), strings.Count(sigs[j], "->")
		if di != dj {
			return di < dj
		}
		return sigs[i] < sigs[j]
	})
	sort.Strings(wraps)
	return maps, chans, mutexes, slices, arrays, sigs, lits, wraps
}

func (g *cgen) emitArrayStructDef(out *bytes.Buffer, arrTy string) {
	n, et, ok := arrayValTyParts(arrTy)
	if !ok {
		return
	}
	cname := arrCType(arrTy)
	fmt.Fprintf(out, "struct %s {\n", cname)
	if n == 0 {
		fmt.Fprintf(out, "    uint8_t _empty;\n")
	} else {
		fmt.Fprintf(out, "    %s data[%d];\n", cType(et), n)
	}
	fmt.Fprintf(out, "};\n_Static_assert(sizeof(%s) <= %d, \"Aion stack array exceeds 64 KiB limit\");\n\n", cname, maxArrayBytes)
}

// zeroExprInline builds a self-contained C expression for zero-initializing a value of type ft
// inside a static helper function (no stmtPre hoisting). Returns "" when `{0}` is already valid.
func (g *cgen) zeroExprInline(ft string, seen map[string]bool) string {
	switch {
	case ft == "str":
		return `aion_str_lit("")`
	case strings.HasPrefix(ft, "slice:"):
		return fmt.Sprintf("%s_new(0)", cType(ft))
	case strings.HasPrefix(ft, "map:"):
		return fmt.Sprintf("%s_new()", cType(ft))
	case ft == "idmap":
		return "AionIdMap_new()"
	case strings.HasPrefix(ft, "arr:"):
		return fmt.Sprintf("%s_zero()", arrCType(ft))
	case strings.HasPrefix(ft, "struct:"):
		sn := strings.TrimPrefix(ft, "struct:")
		sd, ok := g.structs[sn]
		if !ok {
			return ""
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen[sn] {
			return ""
		}
		seen[sn] = true
		defer delete(seen, sn)
		var subInits []string
		for _, sf := range sd.Fields {
			if z := g.zeroExprInline(g.valTy(sf.Type), seen); z != "" {
				subInits = append(subInits, fmt.Sprintf(".%s = %s", cIdent(sf.Name), z))
			}
		}
		if len(subInits) == 0 {
			return ""
		}
		return fmt.Sprintf("(AionStruct_%s){%s}", sn, strings.Join(subInits, ", "))
	case strings.HasPrefix(ft, "enum:"):
		en := strings.TrimPrefix(ft, "enum:")
		ed, ok := g.enums[en]
		if !ok || len(ed.Variants) == 0 || !ed.Variants[0].HasType {
			return ""
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["E:"+en] {
			return ""
		}
		seen["E:"+en] = true
		defer delete(seen, "E:"+en)
		v0 := ed.Variants[0]
		if z := g.zeroExprInline(g.valTy(v0.Type), seen); z != "" {
			return fmt.Sprintf("(AionEnum_%s){.tag = 0, .u = {.v_%s = %s}}", en, v0.Name, z)
		}
		return ""
	}
	return ""
}

func (g *cgen) emitArrayHelpers(out *bytes.Buffer, arrTy string) {
	n, et, ok := arrayValTyParts(arrTy)
	if !ok {
		return
	}
	cname := arrCType(arrTy)
	managed := g.isManagedRC(et)

	// _inc
	fmt.Fprintf(out, "static inline void %s_inc(%s a) {\n", cname, cname)
	if managed && n > 0 {
		fmt.Fprintf(out, "    for (int64_t _i = 0; _i < %d; _i++) { %s; }\n", n, g.rcInc("a.data[_i]", et))
	} else {
		fmt.Fprintf(out, "    (void)a;\n")
	}
	fmt.Fprintf(out, "}\n")

	// _dec
	fmt.Fprintf(out, "static inline void %s_dec(%s a) {\n", cname, cname)
	if managed && n > 0 {
		fmt.Fprintf(out, "    for (int64_t _i = 0; _i < %d; _i++) { %s; }\n", n, g.rcDec("a.data[_i]", et))
	} else {
		fmt.Fprintf(out, "    (void)a;\n")
	}
	fmt.Fprintf(out, "}\n")

	// _zero
	fmt.Fprintf(out, "static inline %s %s_zero(void) {\n    %s a = {0};\n", cname, cname, cname)
	if n > 0 {
		if z := g.zeroExprInline(et, nil); z != "" {
			fmt.Fprintf(out, "    for (int64_t _i = 0; _i < %d; _i++) { a.data[_i] = %s; }\n", n, z)
		}
	}
	fmt.Fprintf(out, "    return a;\n}\n")

	// _slice (produces a fresh heap-owned []T copy so stack arrays never escape as dangling pointers)
	sliceTy := g.sliceValTyOfElem(et)
	sliceC := cType(sliceTy)
	fmt.Fprintf(out, "static inline %s %s_slice(%s a, int64_t lo, int64_t hi) {\n", sliceC, cname, cname)
	fmt.Fprintf(out, "    (void)a;\n")
	fmt.Fprintf(out, "    if (lo < 0) lo = 0;\n    if (hi > %d) hi = %d;\n    if (hi < lo) hi = lo;\n", n, n)
	fmt.Fprintf(out, "    %s out = %s_new(0);\n", sliceC, sliceC)
	if n > 0 {
		fmt.Fprintf(out, "    for (int64_t _i = lo; _i < hi; _i++) { %s_push(out, a.data[_i]); }\n", sliceC)
	}
	fmt.Fprintf(out, "    return out;\n}\n\n")
}

func (g *cgen) emitCustomSliceDef(out *bytes.Buffer, sliceTy string) {
	et := g.sliceElemValTy(sliceTy)
	cname := cType(sliceTy)
	elemC := cType(et)
	z := g.zeroExprFor(et)
	inc := "(void)0"
	dec := "(void)0"
	if g.isManagedRC(et) {
		inc = g.rcInc("_e", et)
		dec = g.rcDec("_e", et)
	}
	fmt.Fprintf(out, "%s(%s, %s, %s, %s, %s)\n\n", g.sliceMacro(sliceTy), cname, elemC, z, inc, dec)
	if sliceTy == "slice:i32" {
		out.WriteString(aionCSimdI32SliceHelpers)
	}
}

func (g *cgen) emitChanDef(out *bytes.Buffer, chanTy string) {
	et := g.elemValTyFromKey(strings.TrimPrefix(chanTy, "chan:"))
	cname := chanCType(chanTy)
	ct := cType(et)
	z := g.sentinelZeroExprFor(et)
	inc := "(void)0"
	dec := "(void)0"
	if g.isManagedRC(et) {
		inc = g.rcInc("_v", et)
		dec = g.rcDec("_v", et)
	}
	fmt.Fprintf(out, `struct %sBody {
    AionChanHeader hdr;
    %s* buf;
};
typedef struct { %s r0; int r1; } %s_RecvRes;
static %s %s_new(int64_t cap) {
    if (cap < 0) aion_fail(AION_MSG_CHAN_CAPACITY);
    size_t _buf_sz = aion_checked_mul_size(cap > 0 ? cap : 1, sizeof(%s), "channel allocation size overflow");
    aion_mem_track_add((int64_t)_buf_sz);
    %s c = (%s)aion_rc_alloc((int64_t)sizeof(struct %sBody));
    aion_chan_hdr_init(&c->hdr, cap);
    c->buf = (%s*)aion_xmalloc(_buf_sz);
    return c;
}
static inline void %s_inc(%s c) { if (c != NULL) aion_rc_inc(c); }
static void %s_destroy(void* _raw) {
    %s c = (%s)_raw;
    pthread_mutex_lock(&c->hdr.mu);
    while (c->hdr.count > 0) {
        %s _v = c->buf[c->hdr.head];
        (void)_v;
        %s;
        c->hdr.head = (c->hdr.head + 1) %% c->hdr.cap;
        c->hdr.count--;
    }
    pthread_mutex_unlock(&c->hdr.mu);
    aion_mem_track_sub((int64_t)((size_t)c->hdr.cap * sizeof(%s)));
    free(c->buf);
    aion_chan_hdr_destroy(&c->hdr);
    aion_rc_free_header(c);
}
static void %s_dec(%s c) {
    if (c != NULL && aion_rc_dec_check(c)) aion_drop_run((void*)c, %s_destroy);
}
static int64_t %s_send(%s c, %s val) {
    if (!c) return -1;
    pthread_mutex_lock(&c->hdr.mu);
    while (c->hdr.count == c->hdr.cap && !c->hdr.closed) {
        aion_chan_wait(&c->hdr, &c->hdr.not_full);
    }
    if (c->hdr.closed) aion_chan_misuse(&c->hdr.mu, AION_MSG_SEND_CLOSED);
    %s _v = val; (void)_v; %s;
    c->buf[c->hdr.tail] = val;
    c->hdr.tail = (c->hdr.tail + 1) %% c->hdr.cap;
    c->hdr.count++;
    pthread_cond_signal(&c->hdr.not_empty);
    aion_chan_notify_waiters_locked(&c->hdr);
    if (!aion_chan_handover(&c->hdr)) aion_chan_misuse(&c->hdr.mu, AION_MSG_SEND_CLOSED);
    pthread_mutex_unlock(&c->hdr.mu);
    return 0;
}
static int64_t %s_try_send(%s c, %s val) {
    if (!c) return -1;
    pthread_mutex_lock(&c->hdr.mu);
    if (c->hdr.closed) aion_chan_misuse(&c->hdr.mu, AION_MSG_SEND_CLOSED);
    if (c->hdr.count == c->hdr.cap || (c->hdr.sync && c->hdr.receivers == 0)) {
        pthread_mutex_unlock(&c->hdr.mu);
        return 0;
    }
    c->hdr.promised = c->hdr.sync;
    %s _v = val; (void)_v; %s;
    c->buf[c->hdr.tail] = val;
    c->hdr.tail = (c->hdr.tail + 1) %% c->hdr.cap;
    c->hdr.count++;
    pthread_cond_signal(&c->hdr.not_empty);
    aion_chan_notify_waiters_locked(&c->hdr);
    aion_chan_handover(&c->hdr);
    pthread_mutex_unlock(&c->hdr.mu);
    return 1;
}
static %s_RecvRes %s_recv(%s c) {
    if (!c) return (%s_RecvRes){ %s, 0 };
    pthread_mutex_lock(&c->hdr.mu);
    while (c->hdr.count == 0 && !c->hdr.closed) {
        c->hdr.receivers++;
        aion_chan_wait(&c->hdr, &c->hdr.not_empty);
        c->hdr.receivers--;
    }
    if (!aion_chan_has_value(&c->hdr)) {
        pthread_mutex_unlock(&c->hdr.mu);
        return (%s_RecvRes){ %s, 0 };
    }
    %s val = c->buf[c->hdr.head];
    aion_chan_took_locked(&c->hdr);
    pthread_mutex_unlock(&c->hdr.mu);
    return (%s_RecvRes){ val, 1 };
}
static %s_RecvRes %s_try_recv(%s c) {
    if (!c) return (%s_RecvRes){ %s, 0 };
    pthread_mutex_lock(&c->hdr.mu);
    if (!aion_chan_has_value(&c->hdr)) {
        pthread_mutex_unlock(&c->hdr.mu);
        return (%s_RecvRes){ %s, 0 };
    }
    %s val = c->buf[c->hdr.head];
    aion_chan_took_locked(&c->hdr);
    pthread_mutex_unlock(&c->hdr.mu);
    return (%s_RecvRes){ val, 1 };
}
static %s_RecvRes %s_recv_timeout(%s c, int64_t timeout_ms) {
    if (!c) return (%s_RecvRes){ %s, 0 };
    if (timeout_ms == 0) return %s_try_recv(c);
    if (timeout_ms < 0) return %s_recv(c);
    struct timespec dl = aion_deadline_from_ms(timeout_ms);
    pthread_mutex_lock(&c->hdr.mu);
    while (c->hdr.count == 0 && !c->hdr.closed) {
        c->hdr.receivers++;
        int rc = pthread_cond_timedwait(&c->hdr.not_empty, &c->hdr.mu, &dl);
        c->hdr.receivers--;
        if (rc == ETIMEDOUT) break;
    }
    if (!aion_chan_has_value(&c->hdr)) {
        pthread_mutex_unlock(&c->hdr.mu);
        return (%s_RecvRes){ %s, 0 };
    }
    %s val = c->buf[c->hdr.head];
    aion_chan_took_locked(&c->hdr);
    pthread_mutex_unlock(&c->hdr.mu);
    return (%s_RecvRes){ val, 1 };
}
static int64_t %s_close(%s c) {
    if (!c) return 0;
    pthread_mutex_lock(&c->hdr.mu);
    if (c->hdr.closed) aion_chan_misuse(&c->hdr.mu, AION_MSG_CLOSE_CLOSED);
    c->hdr.closed = 1;
    pthread_cond_broadcast(&c->hdr.not_empty);
    pthread_cond_broadcast(&c->hdr.not_full);
    aion_chan_notify_waiters_locked(&c->hdr);
    pthread_mutex_unlock(&c->hdr.mu);
    return 0;
}
static int64_t %s_len(%s c) {
    if (!c) return 0;
    pthread_mutex_lock(&c->hdr.mu);
    int64_t n = c->hdr.sync ? 0 : c->hdr.count;
    pthread_mutex_unlock(&c->hdr.mu);
    return n;
}
%s(AionSlice_%s, %s, NULL, %s_inc(_e), %s_dec(_e))
`,
		cname, ct,
		ct, cname,
		cname, cname,
		ct,
		cname, cname, cname,
		ct,
		cname, cname,
		cname, cname, cname,
		ct, dec, ct,
		cname, cname, cname,
		cname, cname, ct,
		ct, inc,
		cname, cname, ct,
		ct, inc,
		cname, cname, cname,
		cname, z,
		cname, z,
		ct,
		cname,
		cname, cname, cname,
		cname, z,
		cname, z,
		ct,
		cname,
		cname, cname, cname,
		cname, z,
		cname, cname,
		cname, z,
		ct,
		cname,
		cname, cname,
		cname, cname,
		g.sliceMacro("slice:"+chanTy), cname, cname, cname, cname,
	)
}

func (g *cgen) emitMutexDef(out *bytes.Buffer, mutexTy string) {
	et := g.elemValTyFromKey(strings.TrimPrefix(mutexTy, "mutex:"))
	cname := mutexCType(mutexTy)
	ct := cType(et)
	nilAct := fmt.Sprintf("return %s", g.zeroExprFor(et))
	if !g.valTyHasZero(et) {
		nilAct = "aion_fail(AION_MSG_NIL_MUTEX)"
	}
	inc := "(void)0"
	dec := "(void)0"
	if g.isManagedRC(et) {
		inc = g.rcInc("_v", et)
		dec = g.rcDec("_v", et)
	}
	fmt.Fprintf(out, `struct %sBody {
    pthread_mutex_t mu;
    %s val;
};
static %s %s_new(%s init) {
    %s m = (%s)aion_rc_alloc((int64_t)sizeof(struct %sBody));
    pthread_mutex_init(&m->mu, NULL);
    %s _v = init; (void)_v; %s;
    m->val = init;
    return m;
}
static inline void %s_inc(%s m) { if (m != NULL) aion_rc_inc(m); }
static void %s_destroy(void* _raw) {
    %s m = (%s)_raw;
    %s _v = m->val; (void)_v; %s;
    pthread_mutex_destroy(&m->mu);
    aion_rc_free_header(m);
}
static void %s_dec(%s m) {
    if (m != NULL && aion_rc_dec_check(m)) aion_drop_run((void*)m, %s_destroy);
}
static %s %s_get(%s m) {
    if (!m) { %s; }
    pthread_mutex_lock(&m->mu);
    %s _v = m->val;
    (void)_v;
    %s;
    pthread_mutex_unlock(&m->mu);
    return _v;
}
static int64_t %s_set(%s m, %s val) {
    if (!m) return -1;
    pthread_mutex_lock(&m->mu);
    %s _nv = val; (void)_nv;
    { %s _v = _nv; (void)_v; %s; }
    { %s _v = m->val; (void)_v; %s; }
    m->val = _nv;
    pthread_mutex_unlock(&m->mu);
    return 0;
}
%s(AionSlice_%s, %s, NULL, %s_inc(_e), %s_dec(_e))
`,
		cname, ct,
		cname, cname, ct,
		cname, cname, cname,
		ct, inc,
		cname, cname,
		cname, cname, cname,
		ct, dec,
		cname, cname, cname,
		ct, cname, cname, nilAct,
		ct, inc,
		cname, cname, ct,
		ct, ct, inc,
		ct, dec,
		g.sliceMacro("slice:"+mutexTy), cname, cname, cname, cname,
	)
}

// unboundedDrop reports whether a container of type ty can hold itself through value types.
// Ref, interface and closure drops are always queued, so nesting through them is safe.
func (g *cgen) unboundedDrop(ty string) bool {
	seen := map[string]bool{}
	var reach func(t string) bool
	reach = func(t string) bool {
		if t == ty && len(seen) > 0 {
			return true
		}
		if seen[t] {
			return false
		}
		seen[t] = true
		kind, name, _ := strings.Cut(t, ":")
		switch kind {
		case "slice":
			return reach(g.sliceElemValTy(t))
		case "map":
			_, vt := g.mapKeyValTy(t)
			return reach(vt)
		case "chan", "mutex":
			return reach(g.elemValTyFromKey(name))
		case "struct":
			for _, f := range g.structs[name].Fields {
				if reach(g.valTy(f.Type)) {
					return true
				}
			}
		case "enum":
			for _, v := range g.enums[name].Variants {
				if v.HasType && reach(g.valTy(v.Type)) {
					return true
				}
			}
		}
		return false
	}
	return reach(ty)
}

func (g *cgen) sliceMacro(sliceTy string) string {
	if g.unboundedDrop(sliceTy) {
		return "AION_DEFINE_SLICE_DEEP"
	}
	return "AION_DEFINE_SLICE"
}

func (g *cgen) emitCustomMap(out *bytes.Buffer, mapTy string) {
	kt, vt := g.mapKeyValTy(mapTy)
	cname := mapCType(mapTy)
	onMiss := fmt.Sprintf("return (%s)", g.zeroExprFor(vt))
	if !g.valTyHasZero(vt) {
		onMiss = "aion_fail(AION_MSG_MAP_GET_MISSING)"
	}
	inc := "(void)0"
	dec := "(void)0"
	if g.isManagedRC(vt) {
		inc = g.rcInc("_v", vt)
		dec = g.rcDec("_v", vt)
	}
	drop := "AION_DROP_NOW"
	if g.unboundedDrop(mapTy) {
		drop = "AION_DROP_LATER"
	}
	if kt == "str" {
		fmt.Fprintf(out, "AION_DEFINE_MAP_X(%s, %s, %s, %s, %s, %s)\n", cname, cType(vt), onMiss, inc, dec, drop)
		return
	}
	incK, decK := "(void)0", "(void)0"
	if g.isManagedRC(kt) {
		incK, decK = g.rcInc("_k", kt), g.rcDec("_k", kt)
	}
	fmt.Fprintf(out, "AION_DEFINE_MAP_K(%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)\n",
		cname, cType(kt), cType(keySliceTy(kt)), g.keyCmp(out, kt), incK, decK, cType(vt), onMiss, inc, dec, drop)
}

func keySliceTy(kt string) string { return "slice:" + strings.TrimPrefix(kt, "struct:") }

// keyCmp names the C function or macro that orders two map keys, writing it when it is missing.
// Structs are ordered by their first field, then the second, and so on.
func (g *cgen) keyCmp(out *bytes.Buffer, kt string) string {
	name, isStruct := strings.CutPrefix(kt, "struct:")
	switch {
	case kt == "str":
		return "aion_str_cmp"
	case !isStruct:
		return "AION_INT_CMP"
	}
	fn := "aion_key_cmp_" + name
	if g.keyCmps[name] {
		return fn
	}
	if g.keyCmps == nil {
		g.keyCmps = map[string]bool{}
	}
	g.keyCmps[name] = true
	var body strings.Builder
	for _, f := range g.structs[name].Fields {
		c := cIdent(f.Name)
		fmt.Fprintf(&body, "    c = %s(a.%s, b.%s);\n    if (c != 0) return c;\n", g.keyCmp(out, g.valTy(f.Type)), c, c)
	}
	fmt.Fprintf(out, "static int %s(AionStruct_%s a, AionStruct_%s b) {\n    int c = 0;\n    (void)a; (void)b;\n%s    return c;\n}\n", fn, name, name, body.String())
	return fn
}

// structEq names the C function that says whether two structs are equal: 1 when all fields are.
func (g *cgen) structEq(ty string) string {
	name := strings.TrimPrefix(ty, "struct:")
	fn := "aion_eq_" + name
	if g.eqs[name] {
		return fn
	}
	if g.eqs == nil {
		g.eqs = map[string]bool{}
	}
	g.eqs[name] = true
	same := "1"
	for _, f := range g.structs[name].Fields {
		c, ft := cIdent(f.Name), g.valTy(f.Type)
		switch {
		case ft == "str":
			same += fmt.Sprintf(" && aion_str_eq_s(a.%s, b.%s)", c, c)
		case strings.HasPrefix(ft, "struct:"):
			same += fmt.Sprintf(" && %s(a.%s, b.%s)", g.structEq(ft), c, c)
		case strings.HasPrefix(ft, "arr:"):
			same += fmt.Sprintf(" && %s(a.%s, b.%s)", g.arrayEq(ft), c, c)
		default:
			same += fmt.Sprintf(" && a.%s == b.%s", c, c)
		}
	}
	fmt.Fprintf(&g.eqFns, "static int %s(AionStruct_%s a, AionStruct_%s b) {\n    (void)a; (void)b;\n    return %s;\n}\n", fn, name, name, same)
	return fn
}

// arrayEq names the C function that compares two fixed-size arrays element-by-element.
func (g *cgen) arrayEq(ty string) string {
	cname := arrCType(ty)
	fn := "aion_eq_" + cname
	if g.eqs[fn] {
		return fn
	}
	if g.eqs == nil {
		g.eqs = map[string]bool{}
	}
	g.eqs[fn] = true
	n, et, ok := arrayValTyParts(ty)
	if !ok || n == 0 {
		fmt.Fprintf(&g.eqFns, "static int %s(%s a, %s b) {\n    (void)a; (void)b;\n    return 1;\n}\n", fn, cname, cname)
		return fn
	}
	var cond string
	switch {
	case et == "str":
		cond = "aion_str_eq_s(a.data[_i], b.data[_i])"
	case strings.HasPrefix(et, "struct:"):
		cond = fmt.Sprintf("%s(a.data[_i], b.data[_i])", g.structEq(et))
	case strings.HasPrefix(et, "arr:"):
		cond = fmt.Sprintf("%s(a.data[_i], b.data[_i])", g.arrayEq(et))
	default:
		cond = "(a.data[_i] == b.data[_i])"
	}
	fmt.Fprintf(&g.eqFns, "static int %s(%s a, %s b) {\n    for (int64_t _i = 0; _i < %d; _i++) {\n        if (!%s) return 0;\n    }\n    return 1;\n}\n", fn, cname, cname, n, cond)
	return fn
}

func (g *cgen) emitFnSigType(out *bytes.Buffer, sigTy string) {
	ps, rt := parseFnSig(sigTy)
	cname := fnCType(sigTy)
	cparams := []string{"void*"}
	for _, p := range ps {
		cparams = append(cparams, cType(p))
	}
	fmt.Fprintf(out, "typedef struct {\n    %s (*fn)(%s);\n    void* env;\n    void (*inc)(void*);\n    void (*dec)(void*);\n} %s;\n",
		cType(rt), strings.Join(cparams, ", "), cname)
	fmt.Fprintf(out, "static inline void %s_inc(%s f) { if (f.env != NULL && f.inc != NULL) f.inc(f.env); }\n", cname, cname)
	fmt.Fprintf(out, "static inline void %s_dec(%s f) { if (f.env != NULL && f.dec != NULL) f.dec(f.env); }\n\n", cname, cname)
}

func (g *cgen) emitFnWrap(out *bytes.Buffer, fnName string) {
	fn := g.funcs[fnName]
	var ps, args []string
	ps = append(ps, "void* _env")
	for i, p := range fn.Params {
		pt := g.paramValTy(p)
		pn := fmt.Sprintf("_a%d", i)
		ps = append(ps, cType(g.valTy(p.Type))+" "+pn)
		if isMutHandleParam(p, pt) || isStructPtr(pt) {
			args = append(args, "&"+pn)
		} else {
			args = append(args, pn)
		}
	}
	rt := g.valTy(fn.RetType)
	var postChecks []string
	if fn.ExternABI != "" {
		for i, p := range fn.Params {
			pt := g.paramValTy(p)
			if sn, ok := strings.CutPrefix(pt, "ref:"); ok && g.valTyHasEnum("struct:"+sn) {
				postChecks = append(postChecks, fmt.Sprintf("    if (AION_UNLIKELY(_a%d != NULL && !%s(_a%d))) aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", i, enumValidFn("struct:"+sn), i))
			}
		}
		if g.valTyHasEnum(rt) {
			postChecks = append(postChecks, fmt.Sprintf("    if (AION_UNLIKELY(!%s(&_r))) aion_fail(AION_MSG_INVALID_ENUM_TAG);\n", enumValidFn(rt)))
		}
		if g.holdsRule(rt) {
			rname := strings.ReplaceAll(strings.TrimPrefix(g.firstRuled(rt), "struct:"), "\"", "")
			postChecks = append(postChecks, fmt.Sprintf("    if (AION_UNLIKELY(!%s(&_r))) %s;\n", deepRuleFn(rt), formatCheckFailC(CheckStructRule, rname, fn.Name, fn.Span.Line)))
		}
	}
	if len(postChecks) > 0 {
		if rt == "void" || rt == "" {
			fmt.Fprintf(out, "static void aion_fnwrap_%s(%s) {\n    (void)_env;\n    %s(%s);\n%s}\n",
				mangleIdent(fnName), strings.Join(ps, ", "), cFuncName(fnName), strings.Join(args, ", "), strings.Join(postChecks, ""))
			return
		}
		fmt.Fprintf(out, "static %s aion_fnwrap_%s(%s) {\n    (void)_env;\n    %s _r = %s(%s);\n%s    return _r;\n}\n",
			cType(rt), mangleIdent(fnName), strings.Join(ps, ", "), cType(rt), cFuncName(fnName), strings.Join(args, ", "), strings.Join(postChecks, ""))
		return
	}
	fmt.Fprintf(out, "static %s aion_fnwrap_%s(%s) { (void)_env; return %s(%s); }\n",
		cType(rt), mangleIdent(fnName), strings.Join(ps, ", "), cFuncName(fnName), strings.Join(args, ", "))
}

func (g *cgen) emitClosure(out *bytes.Buffer, fl *FnLitExpr, cid int) {
	sigTy := g.fnValTyOfLit(fl)
	cname := fnCType(sigTy)
	hasByRef := false
	for _, capInfo := range fl.Captures {
		if capInfo.ByRef {
			hasByRef = true
		}
	}
	if len(fl.Captures) > 0 {
		fmt.Fprintf(out, "typedef struct {\n")
		for _, capInfo := range fl.Captures {
			ct := cType(g.valTy(capInfo.Ty))
			if capInfo.ByRef {
				fmt.Fprintf(out, "    %s* %s;\n", ct, cIdent(capInfo.Name))
			} else {
				fmt.Fprintf(out, "    %s %s;\n", ct, cIdent(capInfo.Name))
			}
		}
		fmt.Fprintf(out, "} AionClosEnv_%d;\n", cid)
	}

	// Emit thunk body
	var ps []string
	ps = append(ps, "void* _env")
	for _, p := range fl.Params {
		ps = append(ps, cType(g.valTy(p.Type))+" "+cIdent(p.Name))
	}
	rt := g.valTy(fl.RetType)
	var bodyBuf bytes.Buffer
	fmt.Fprintf(&bodyBuf, "static %s aion_clos_fn_%d(%s) {\n    int _aion_cg __attribute__((cleanup(aion_call_guard_exit))) = aion_call_guard_enter(); (void)_aion_cg;\n    (void)_env;\n", cType(rt), cid, strings.Join(ps, ", "))
	if len(fl.Captures) > 0 {
		fmt.Fprintf(&bodyBuf, "    AionClosEnv_%d* _e = (AionClosEnv_%d*)_env;\n", cid, cid)
	}

	savedFn := g.fn
	savedBuf := g.buf
	savedScopes := g.scopes
	savedNames, savedParams, savedGhost, savedSnaps := g.cnames, g.paramVars, g.alwaysGhost, g.preSnapshotRCs
	savedBreaks := g.breakTargets
	savedConts := g.contTargets
	savedDefers, savedDeferList, savedDeferOpen := g.defers, g.deferList, g.deferOpen
	savedInDefer := g.inDefer
	savedTrace := g.traceActive

	closFile := "<closure>"
	if savedFn != nil && savedFn.File != "" {
		closFile = savedFn.File
	}
	if owner := g.meaning.ClosureOwners[fl]; owner != nil {
		g.fn = owner
	} else {
		g.fail(fl.Span, "internal: missing lowered FnMeaning for closure#%d", cid)
		g.fn = &FnDecl{Name: fmt.Sprintf("clos_%d", cid), Params: fl.Params, RetType: fl.RetType, Body: fl.Body, File: closFile, Span: fl.Span}
	}
	g.traceActive = true
	g.fnRules = g.rules.ofLit(fl)
	fmt.Fprintf(&bodyBuf, "    aion_trace_push(%s, %s, %dLL);\n", fmt.Sprintf("\"closure#%d\"", cid), cStrLit(g.traceFile(closFile)), fl.Span.Line)
	g.buf = &bodyBuf
	g.scopes = nil
	g.breakTargets = nil
	g.contTargets = nil
	g.inDefer = false
	g.cnames, g.paramVars, g.alwaysGhost, g.preSnapshotRCs = nil, nil, alwaysGhostVars(g.fn), nil
	g.resetOrder(fl.Params, fl.Body)
	for _, ci := range fl.Captures {
		g.localNames[ci.Name] = true
	}
	g.scanDefers(fl.Body)
	g.push()
	g.declareDefers(&bodyBuf)
	for _, capInfo := range fl.Captures {
		cty := g.valTy(capInfo.Ty)
		v := g.declare(capInfo.Name, cty)
		v.byRef = capInfo.ByRef
		v.mutRef = capInfo.MutRef
		if !capInfo.ByRef {
			fmt.Fprintf(&bodyBuf, "    %s %s = _e->%s;\n", cType(cty), v.c, v.c)
		}
	}
	for _, p := range fl.Params {
		g.declare(p.Name, g.valTy(p.Type))
	}
	g.block(fl.Body, "    ", "", false)
	if !isVoidFn(g.fn) {
		g.stopAtEnd(&bodyBuf, fl.Body, "a closure")
	}
	g.emitDefers("    ")
	g.emitScopeCleanup(&bodyBuf, "    ", g.scopes[0])
	if g.traceActive {
		bodyBuf.WriteString("    aion_trace_pop();\n")
	}
	fmt.Fprintf(&bodyBuf, "    return %s;\n}\n", g.zeroExprFor(rt))
	out.Write(bodyBuf.Bytes())

	g.fn = savedFn
	g.buf = savedBuf
	g.scopes = savedScopes
	g.cnames, g.paramVars, g.alwaysGhost, g.preSnapshotRCs = savedNames, savedParams, savedGhost, savedSnaps
	g.breakTargets = savedBreaks
	g.contTargets = savedConts
	g.defers, g.deferList, g.deferOpen = savedDefers, savedDeferList, savedDeferOpen
	g.inDefer = savedInDefer
	g.traceActive = savedTrace
	g.fnRules = nil

	if len(fl.Captures) > 0 && !hasByRef {
		fmt.Fprintf(out, "static void aion_clos_env_%d_inc(void* _p) { if (_p != NULL) aion_rc_inc(_p); }\n", cid)
		fmt.Fprintf(out, "static void aion_clos_env_%d_destroy(void* _p) {\n    AionClosEnv_%d* _e = (AionClosEnv_%d*)_p;\n    (void)_e;\n", cid, cid, cid)
		for _, capInfo := range fl.Captures {
			cty := g.valTy(capInfo.Ty)
			if g.isManagedRC(cty) {
				fmt.Fprintf(out, "    %s;\n", g.rcDec("_e->"+cIdent(capInfo.Name), cty))
			}
		}
		fmt.Fprintf(out, "    aion_rc_free_header(_p);\n}\n")
		fmt.Fprintf(out, "static void aion_clos_env_%d_dec(void* _p) {\n    if (_p != NULL && aion_rc_dec_check(_p)) aion_drop_run(_p, aion_clos_env_%d_destroy);\n}\n", cid, cid)
		var cparams []string
		for _, capInfo := range fl.Captures {
			cparams = append(cparams, cType(g.valTy(capInfo.Ty))+" "+cIdent(capInfo.Name))
		}
		fmt.Fprintf(out, "static %s aion_clos_new_%d(%s) {\n", cname, cid, strings.Join(cparams, ", "))
		fmt.Fprintf(out, "    AionClosEnv_%d* _e = (AionClosEnv_%d*)aion_rc_alloc((int64_t)sizeof(AionClosEnv_%d));\n", cid, cid, cid)
		for _, capInfo := range fl.Captures {
			cty := g.valTy(capInfo.Ty)
			fmt.Fprintf(out, "    _e->%s = %s;\n", cIdent(capInfo.Name), cIdent(capInfo.Name))
			if g.isManagedRC(cty) {
				fmt.Fprintf(out, "    %s;\n", g.rcInc("_e->"+cIdent(capInfo.Name), cty))
			}
		}
		fmt.Fprintf(out, "    return (%s){ aion_clos_fn_%d, (void*)_e, aion_clos_env_%d_inc, aion_clos_env_%d_dec };\n}\n\n", cname, cid, cid, cid)
	}
}

func isNumTy(ty string) bool { return isIntType(ty) || isFloatTy(ty) }

func (g *cgen) emitSwitch(s *SwitchStmt, indent, arena string) {
	buf := g.buf
	g.tempSeq++
	swID := g.tempSeq
	swEndLbl := fmt.Sprintf("__aion_sw_end_%d", swID)
	swMatched := fmt.Sprintf("_swm_%d", swID)
	fmt.Fprintf(buf, "%s{\n", indent)
	innerInd := indent + "    "
	g.push()
	swBreak := &ctrlTarget{scopeIdx: len(g.scopes) - 1, label: swEndLbl}
	g.breakTargets = append(g.breakTargets, swBreak)

	swVar := ""
	swTy := ""
	if s.Expr != nil {
		sc, st := g.expr(s.Expr)
		g.flushPre(innerInd)
		if st == "flit" {
			swVar = sc
			swTy = "flit"
		} else {
			g.tempSeq++
			swVar = fmt.Sprintf("_sw_%d", g.tempSeq)
			swTy = st
			fmt.Fprintf(buf, "%s%s %s = %s;\n", innerInd, cType(st), swVar, sc)
			if g.isManagedRC(st) {
				fmt.Fprintf(buf, "%s%s;\n", innerInd, g.rcInc(swVar, st))
				g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: swVar, ty: st})
			}
		}
		g.flushTemps(innerInd)
	}
	fmt.Fprintf(buf, "%sint %s = 0;\n", innerInd, swMatched)

	var defCase *SwitchCase
	for i := range s.Cases {
		sc := &s.Cases[i]
		if sc.Default {
			defCase = sc
			continue
		}
		fmt.Fprintf(buf, "%sif (!%s) {\n", innerInd, swMatched)
		caseInd := innerInd + "    "
		var conds []string
		for _, v := range sc.Values {
			conds = append(conds, "("+g.lazyBool(func() string {
				vc, vt := g.expr(v)
				if s.Expr == nil {
					return g.val(vc, vt, vt)
				} else if swTy == "str" {
					return fmt.Sprintf("aion_str_eq_s(%s, %s) != 0", swVar, vc)
				} else if isNumTy(swTy) && isNumTy(vt) && swTy != vt {
					return g.compare("==", s.Expr, swVar, swTy, v, vc, vt)
				} else if strings.HasPrefix(swTy, "struct:") {
					return fmt.Sprintf("%s(%s, %s)", g.structEq(swTy), swVar, vc)
				}
				return fmt.Sprintf("%s == %s", swVar, g.val(vc, vt, swTy))
			})+")")
		}
		condExpr := strings.Join(conds, " || ")
		g.flushPre(caseInd)
		g.tempSeq++
		cv := fmt.Sprintf("_swc_%d", g.tempSeq)
		fmt.Fprintf(buf, "%sint %s = (%s) ? 1 : 0;\n", caseInd, cv, condExpr)
		g.flushTemps(caseInd)
		fmt.Fprintf(buf, "%sif (%s) {\n", caseInd, cv)
		fmt.Fprintf(buf, "%s    %s = 1;\n", caseInd, swMatched)
		g.block(sc.Body, caseInd+"    ", arena, true)
		fmt.Fprintf(buf, "%s}\n", caseInd)
		fmt.Fprintf(buf, "%s}\n", innerInd)
	}
	if defCase != nil {
		fmt.Fprintf(buf, "%sif (!%s) {\n", innerInd, swMatched)
		g.block(defCase.Body, innerInd+"    ", arena, true)
		fmt.Fprintf(buf, "%s}\n", innerInd)
	}

	g.breakTargets = g.breakTargets[:len(g.breakTargets)-1]
	top := g.scopes[len(g.scopes)-1]
	g.emitScopeCleanup(buf, innerInd, top)
	g.scopes = g.scopes[:len(g.scopes)-1]
	fmt.Fprintf(buf, "%s}\n", indent)
	if swBreak.used {
		fmt.Fprintf(buf, "%s%s: ;\n", indent, swEndLbl)
	}
}
