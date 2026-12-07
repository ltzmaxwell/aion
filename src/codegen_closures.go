package main

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

func sanitizeCIdent(s string) string {
	r := strings.NewReplacer(":", "_", "-", "_", ">", "_", ",", "__", ".", "__")
	return r.Replace(s)
}

func fnSigKey(paramTys []string, retTy string) string {
	return "fn:" + strings.Join(paramTys, ",") + "->" + retTy
}

func parseFnSig(ty string) ([]string, string) {
	body := strings.TrimPrefix(ty, "fn:")
	idx := strings.Index(body, "->")
	if idx < 0 {
		return nil, "i64"
	}
	pstr := body[:idx]
	rty := body[idx+2:]
	if pstr == "" {
		return nil, rty
	}
	return strings.Split(pstr, ","), rty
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
	return "AionMap_" + sanitizeCIdent(strings.TrimPrefix(ty, "map:"))
}

func (g *cgen) mapKeyValTy(mapTy string) (string, string) {
	body := strings.TrimPrefix(mapTy, "map:")
	colon := strings.IndexByte(body, ':')
	if colon < 0 {
		return "str", "i64"
	}
	kt := body[:colon]
	v := body[colon+1:]
	if strings.HasPrefix(v, "Ref:") {
		return kt, "ref:" + strings.TrimPrefix(v, "Ref:")
	}
	if strings.HasPrefix(v, "Slice:") {
		inner := strings.TrimPrefix(v, "Slice:")
		if strings.HasPrefix(inner, "Ref:") {
			return kt, "slice:ref:" + strings.TrimPrefix(inner, "Ref:")
		}
		return kt, "slice:" + inner
	}
	if _, ok := g.structs[v]; ok {
		return kt, "struct:" + v
	}
	if _, ok := g.enums[v]; ok {
		return kt, "enum:" + v
	}
	if _, ok := g.ifaces[v]; ok {
		return kt, "iface:" + v
	}
	return kt, v
}

func (g *cgen) zeroExprFor(ty string) string {
	switch {
	case ty == "i64" || ty == "bool":
		return "0"
	case ty == "f32":
		return "0.0f"
	case ty == "f64":
		return "0.0"
	case ty == "str":
		return `aion_str_lit("")`
	case strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "slice:") || strings.HasPrefix(ty, "map:"):
		return "NULL"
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

// collectMapsAndClosures discovers every custom Map[K,V], every distinct fn: signature,
// every FnLitExpr, and every top-level function referenced as a first-class value.
func (g *cgen) collectMapsAndClosures(f *File, reach map[string]bool) ([]string, []string, []*FnLitExpr, []string) {
	mapSet := map[string]bool{}
	sigSet := map[string]bool{}
	wrapSet := map[string]bool{}
	var lits []*FnLitExpr
	g.closID = map[*FnLitExpr]int{}

	addType := func(t TypeRef) {
		if t.Name == "Map" && t.DType != "" && t.DType != "str:i64" && t.DType != "str:str" {
			mapSet["map:"+t.DType] = true
		}
		if t.Name == "Func" {
			sigSet[g.fnValTyOf(t)] = true
		}
	}

	for _, sd := range f.Structs {
		for _, fld := range sd.Fields {
			addType(fld.Type)
		}
	}
	for _, ed := range f.Enums {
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

	var scanExpr func(e Expr, locals map[string]bool)
	var scanStmts func(stmts []Stmt, locals map[string]bool)
	scanExpr = func(e Expr, locals map[string]bool) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if !locals[ex.Name] {
				if fn, ok := g.funcs[ex.Name]; ok && fn.ExternABI == "" && reach[ex.Name] && len(fn.RetTypes) == 0 {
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
			if strings.HasPrefix(ex.Callee, "make_map:") {
				dt := strings.TrimPrefix(ex.Callee, "make_map:")
				if dt != "str:i64" && dt != "str:str" {
					mapSet["map:"+dt] = true
				}
			}
			startArg := 0
			if ex.Callee == "grad_x" || ex.Callee == "value_and_grads" {
				startArg = 1
			}
			for _, a := range ex.Args[startArg:] {
				scanExpr(a.Expr, locals)
			}
		case *FnLitExpr:
			if _, seen := g.closID[ex]; !seen {
				g.closID[ex] = len(lits)
				lits = append(lits, ex)
				sigSet[g.fnValTyOfLit(ex)] = true
				inner := map[string]bool{}
				for k, v := range locals {
					inner[k] = v
				}
				for _, p := range ex.Params {
					addType(p.Type)
					inner[p.Name] = true
				}
				addType(ex.RetType)
				scanStmts(ex.Body, inner)
			}
		}
	}
	scanStmts = func(stmts []Stmt, locals map[string]bool) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Type != nil {
					addType(*s.Type)
				}
				scanExpr(s.Init, locals)
				locals[s.Name] = true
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
					scanStmts(arm.Body, locals)
				}
			case *RegionStmt:
				scanStmts(s.Body, locals)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt}, locals)
			case *WithStmt:
				scanExpr(s.Target, locals)
				scanStmts(s.Body, locals)
			}
		}
	}

	for _, fn := range f.Funcs {
		if !reach[fn.Name] {
			continue
		}
		locals := map[string]bool{}
		for _, p := range fn.Params {
			addType(p.Type)
			locals[p.Name] = true
		}
		addType(fn.RetType)
		for _, rt := range fn.RetTypes {
			addType(rt)
		}
		scanStmts(fn.Body, locals)
	}

	var maps, sigs, wraps []string
	for m := range mapSet {
		maps = append(maps, m)
	}
	for s := range sigSet {
		sigs = append(sigs, s)
	}
	for w := range wrapSet {
		wraps = append(wraps, w)
	}
	sort.Strings(maps)
	sort.Strings(sigs)
	sort.Strings(wraps)
	return maps, sigs, lits, wraps
}

func (g *cgen) emitCustomMap(out *bytes.Buffer, mapTy string) {
	kt, vt := g.mapKeyValTy(mapTy)
	cname := mapCType(mapTy)
	z := g.zeroExprFor(vt)
	inc := "(void)0"
	dec := "(void)0"
	if g.isManagedRC(vt) {
		inc = g.rcInc("_v", vt)
		dec = g.rcDec("_v", vt)
	}
	macro := "AION_DEFINE_MAP"
	if kt == "i64" {
		macro = "AION_DEFINE_MAP_I64"
	}
	fmt.Fprintf(out, "%s(%s, %s, %s, %s, %s)\n", macro, cname, cType(vt), z, inc, dec)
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
	for _, p := range fn.Params {
		ps = append(ps, cType(g.valTy(p.Type))+" "+p.Name)
		args = append(args, p.Name)
	}
	fmt.Fprintf(out, "static %s aion_fnwrap_%s(%s) { (void)_env; return %s(%s); }\n",
		cType(g.valTy(fn.RetType)), mangleIdent(fnName), strings.Join(ps, ", "), cFuncName(fnName), strings.Join(args, ", "))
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
				fmt.Fprintf(out, "    %s* %s;\n", ct, capInfo.Name)
			} else {
				fmt.Fprintf(out, "    %s %s;\n", ct, capInfo.Name)
			}
		}
		fmt.Fprintf(out, "} AionClosEnv_%d;\n", cid)
	}

	// Emit thunk body
	var ps []string
	ps = append(ps, "void* _env")
	for _, p := range fl.Params {
		ps = append(ps, cType(g.valTy(p.Type))+" "+p.Name)
	}
	rt := g.valTy(fl.RetType)
	var bodyBuf bytes.Buffer
	fmt.Fprintf(&bodyBuf, "static %s aion_clos_fn_%d(%s) {\n    (void)_env;\n", cType(rt), cid, strings.Join(ps, ", "))
	if len(fl.Captures) > 0 {
		fmt.Fprintf(&bodyBuf, "    AionClosEnv_%d* _e = (AionClosEnv_%d*)_env;\n", cid, cid)
	}

	savedFn := g.fn
	savedBuf := g.buf
	savedScopes := g.scopes
	savedMutRefs := g.curMutRefParams
	savedMutHandles := g.mutHandleParams
	savedProjPtrs := g.projPtrVars
	g.curMutRefParams = map[string]bool{}
	g.mutHandleParams = map[string]bool{}
	g.projPtrVars = map[string]bool{}
	savedLoops := g.loopScopes
	savedDefers := g.defers
	savedDeferSeq := g.deferSeq
	savedInDefer := g.inDefer
	savedByRef := g.byRefVars

	g.fn = &FnDecl{Name: fmt.Sprintf("clos_%d", cid), Params: fl.Params, RetType: fl.RetType}
	g.buf = &bodyBuf
	g.scopes = nil
	g.loopScopes = nil
	g.defers = nil
	g.deferSeq = 0
	g.inDefer = false
	g.byRefVars = map[string]bool{}
	collectDefers(fl.Body, &g.defers)
	g.push()
	for i := range g.defers {
		fmt.Fprintf(&bodyBuf, "    int _def_%d = 0;\n", i)
	}
	for _, capInfo := range fl.Captures {
		cty := g.valTy(capInfo.Ty)
		g.declare(capInfo.Name, cty)
		if capInfo.ByRef {
			g.byRefVars[capInfo.Name] = true
		} else {
			fmt.Fprintf(&bodyBuf, "    %s %s = _e->%s;\n", cType(cty), capInfo.Name, capInfo.Name)
		}
	}
	for _, p := range fl.Params {
		g.declare(p.Name, g.valTy(p.Type))
	}
	g.block(fl.Body, "    ", "", false)
	g.emitDefers("    ")
	for _, o := range g.scopes[0].owned {
		fmt.Fprintf(&bodyBuf, "    aion_rc_dec(%s.data);\n", o)
	}
	for i := len(g.scopes[0].ownedRC) - 1; i >= 0; i-- {
		rc := g.scopes[0].ownedRC[i]
		fmt.Fprintf(&bodyBuf, "    %s;\n", g.rcDec(rc.name, rc.ty))
	}
	fmt.Fprintf(&bodyBuf, "    return %s;\n}\n", g.zeroExprFor(rt))
	out.Write(bodyBuf.Bytes())

	g.fn = savedFn
	g.buf = savedBuf
	g.scopes = savedScopes
	g.curMutRefParams = savedMutRefs
	g.mutHandleParams = savedMutHandles
	g.projPtrVars = savedProjPtrs
	g.loopScopes = savedLoops
	g.defers = savedDefers
	g.deferSeq = savedDeferSeq
	g.inDefer = savedInDefer
	g.byRefVars = savedByRef

	if len(fl.Captures) > 0 && !hasByRef {
		fmt.Fprintf(out, "static void aion_clos_env_%d_inc(void* _p) { if (_p != NULL) aion_rc_inc(_p); }\n", cid)
		fmt.Fprintf(out, "static void aion_clos_env_%d_dec(void* _p) {\n    if (_p != NULL && aion_rc_dec_check(_p)) {\n        AionClosEnv_%d* _e = (AionClosEnv_%d*)_p;\n        (void)_e;\n", cid, cid, cid)
		for _, capInfo := range fl.Captures {
			cty := g.valTy(capInfo.Ty)
			if g.isManagedRC(cty) {
				fmt.Fprintf(out, "        %s;\n", g.rcDec("_e->"+capInfo.Name, cty))
			}
		}
		fmt.Fprintf(out, "        aion_rc_free_header(_p);\n    }\n}\n")
		var cparams []string
		for _, capInfo := range fl.Captures {
			cparams = append(cparams, cType(g.valTy(capInfo.Ty))+" "+capInfo.Name)
		}
		fmt.Fprintf(out, "static %s aion_clos_new_%d(%s) {\n", cname, cid, strings.Join(cparams, ", "))
		fmt.Fprintf(out, "    AionClosEnv_%d* _e = (AionClosEnv_%d*)aion_rc_alloc((int64_t)sizeof(AionClosEnv_%d));\n", cid, cid, cid)
		for _, capInfo := range fl.Captures {
			cty := g.valTy(capInfo.Ty)
			fmt.Fprintf(out, "    _e->%s = %s;\n", capInfo.Name, capInfo.Name)
			if g.isManagedRC(cty) {
				fmt.Fprintf(out, "    %s;\n", g.rcInc("_e->"+capInfo.Name, cty))
			}
		}
		fmt.Fprintf(out, "    return (%s){ aion_clos_fn_%d, (void*)_e, aion_clos_env_%d_inc, aion_clos_env_%d_dec };\n}\n\n", cname, cid, cid, cid)
	}
}

func (g *cgen) emitSwitch(s *SwitchStmt, indent, arena string) {
	buf := g.buf
	fmt.Fprintf(buf, "%sdo {\n", indent)
	innerInd := indent + "    "
	g.push()
	g.loopScopes = append(g.loopScopes, len(g.scopes)-1)

	swVar := ""
	swTy := ""
	if s.Expr != nil {
		sc, st := g.expr(s.Expr)
		g.flushPre(innerInd)
		g.tempSeq++
		swVar = fmt.Sprintf("_sw_%d", g.tempSeq)
		swTy = st
		fmt.Fprintf(buf, "%s%s %s = %s;\n", innerInd, cType(st), swVar, sc)
		if g.isManagedRC(st) {
			fmt.Fprintf(buf, "%s%s;\n", innerInd, g.rcInc(swVar, st))
			g.scopes[len(g.scopes)-1].ownedRC = append(g.scopes[len(g.scopes)-1].ownedRC, rcTemp{name: swVar, ty: st})
		}
		g.flushTemps(innerInd)
	}

	var defCase *SwitchCase
	first := true
	for i := range s.Cases {
		sc := &s.Cases[i]
		if sc.Default {
			defCase = sc
			continue
		}
		var conds []string
		for _, v := range sc.Values {
			vc, vt := g.expr(v)
			if s.Expr == nil {
				conds = append(conds, fmt.Sprintf("(%s)", g.val(vc, vt, vt)))
			} else if swTy == "str" {
				conds = append(conds, fmt.Sprintf("(aion_str_eq_s(%s, %s) != 0)", swVar, vc))
			} else {
				conds = append(conds, fmt.Sprintf("(%s == %s)", swVar, g.val(vc, vt, swTy)))
			}
		}
		condExpr := strings.Join(conds, " || ")
		// Evaluate case condition cleanly with temp cleanup if needed
		if g.stmtPre.Len() > 0 || len(g.stmtTemps) > 0 {
			if first {
				g.flushPre(innerInd)
				g.tempSeq++
				cv := fmt.Sprintf("_swc_%d", g.tempSeq)
				fmt.Fprintf(buf, "%sint %s = (%s) ? 1 : 0;\n", innerInd, cv, condExpr)
				g.flushTemps(innerInd)
				fmt.Fprintf(buf, "%sif (%s) {\n", innerInd, cv)
			} else {
				fmt.Fprintf(buf, "%s} else {\n", innerInd)
				g.flushPre(innerInd + "    ")
				g.tempSeq++
				cv := fmt.Sprintf("_swc_%d", g.tempSeq)
				fmt.Fprintf(buf, "%s    int %s = (%s) ? 1 : 0;\n", innerInd, cv, condExpr)
				g.flushTemps(innerInd + "    ")
				fmt.Fprintf(buf, "%s    if (%s) {\n", innerInd, cv)
				g.block(sc.Body, innerInd+"        ", arena, true)
				fmt.Fprintf(buf, "%s        break;\n%s    }\n", innerInd, innerInd)
				continue
			}
		} else {
			if first {
				fmt.Fprintf(buf, "%sif (%s) {\n", innerInd, condExpr)
			} else {
				fmt.Fprintf(buf, "%s} else if (%s) {\n", innerInd, condExpr)
			}
		}
		first = false
		g.block(sc.Body, innerInd+"    ", arena, true)
	}
	if defCase != nil {
		if first {
			fmt.Fprintf(buf, "%s{\n", innerInd)
		} else {
			fmt.Fprintf(buf, "%s} else {\n", innerInd)
		}
		g.block(defCase.Body, innerInd+"    ", arena, true)
		fmt.Fprintf(buf, "%s}\n", innerInd)
	} else if !first {
		fmt.Fprintf(buf, "%s}\n", innerInd)
	}

	g.loopScopes = g.loopScopes[:len(g.loopScopes)-1]
	top := g.scopes[len(g.scopes)-1]
	for _, o := range top.owned {
		fmt.Fprintf(buf, "%saion_rc_dec(%s.data);\n", innerInd, o)
	}
	for i := len(top.ownedRC) - 1; i >= 0; i-- {
		rc := top.ownedRC[i]
		fmt.Fprintf(buf, "%s%s;\n", innerInd, g.rcDec(rc.name, rc.ty))
	}
	g.scopes = g.scopes[:len(g.scopes)-1]
	fmt.Fprintf(buf, "%s} while (0);\n", indent)
}
