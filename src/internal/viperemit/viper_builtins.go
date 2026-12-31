package viperemit

import (
	"bytes"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// viperStubDecl describes an on-demand Viper pure `function` or effectful bodiless `method`
// emitted for Aion builtins, capability methods, concurrency handles, and abstract interfaces.
type viperStubDecl struct {
	name     string
	isPureFn bool // true -> Viper `function`, false -> bodiless Viper `method`
	params   []viperTypedParam
	returns  []viperTypedParam // for method: named returns; for function: single return type in returns[0].vtype
	requires []string
	ensures  []string

	returnsAlways bool // a method that always returns: functions with `decreases` may call it
}

type viperTypedParam struct {
	name  string
	vtype string
}

func (g *vipergen) ensureStub(stub viperStubDecl) string {
	if old, ok := g.stubs[stub.name]; !ok {
		g.stubs[stub.name] = stub
	} else if !reflect.DeepEqual(old, stub) {
		// Reusing the first description would promise the wrong things about this call.
		g.refuse(Span{}, "two different calls share the name "+stub.name)
	}
	return stub.name
}

func (g *vipergen) emitViperStubs(buf *bytes.Buffer) {
	if len(g.stubs) == 0 {
		return
	}
	names := make([]string, 0, len(g.stubs))
	for nm := range g.stubs {
		names = append(names, nm)
	}
	sort.Strings(names)
	buf.WriteString("// === Aion Builtin, Capability & Abstract Dispatch Contracts ===\n")
	for _, nm := range names {
		st := g.stubs[nm]
		var ps []string
		for _, p := range st.params {
			ps = append(ps, fmt.Sprintf("%s: %s", p.name, p.vtype))
		}
		if st.isPureFn {
			retTy := "Int"
			if len(st.returns) > 0 && st.returns[0].vtype != "" {
				retTy = st.returns[0].vtype
			}
			fmt.Fprintf(buf, "function %s(%s): %s\n", st.name, strings.Join(ps, ", "), retTy)
			for _, req := range st.requires {
				fmt.Fprintf(buf, "  requires %s\n", req)
			}
			if g.needDecreases {
				buf.WriteString("  decreases\n")
			}
			for _, ens := range st.ensures {
				fmt.Fprintf(buf, "  ensures %s\n", ens)
			}
			buf.WriteString("\n")
		} else {
			if len(st.returns) > 0 {
				var rs []string
				for _, r := range st.returns {
					rs = append(rs, fmt.Sprintf("%s: %s", r.name, r.vtype))
				}
				fmt.Fprintf(buf, "method %s(%s) returns (%s)\n", st.name, strings.Join(ps, ", "), strings.Join(rs, ", "))
			} else {
				fmt.Fprintf(buf, "method %s(%s)\n", st.name, strings.Join(ps, ", "))
			}
			for _, req := range st.requires {
				fmt.Fprintf(buf, "  requires %s\n", req)
			}
			if st.returnsAlways && g.needDecreases {
				buf.WriteString("  decreases\n")
			}
			for _, ens := range st.ensures {
				fmt.Fprintf(buf, "  ensures %s\n", ens)
			}
			buf.WriteString("\n")
		}
	}
}

// emitCapMethodCall lowers a capability ticket method call (e.g. `r.range(1, 7)`, `os.io()`, `d.exists(p)`)
// into a typed bodiless Viper method call with sound behavioral contracts.
func (g *vipergen) emitCapMethodCall(buf *bytes.Buffer, ind string, recvName, capName, methName string, args []CallArg, sp Span) (string, TypeRef, bool) {
	spec, ok := capMethodLookup(capName, methName, sp)
	if !ok {
		return "", TypeRef{}, false
	}
	vRecv := g.lookupVarVName(recvName)
	vCapType := g.viperType(TypeRef{Name: capName})

	evalArgs := make([]string, 0, len(args)+1)
	stubParams := []viperTypedParam{{name: "_cap", vtype: vCapType}}
	evalArgs = append(evalArgs, vRecv)
	avs, atys := g.evalArgsInOrder(buf, ind, args)
	for i, av := range avs {
		aty := atys[i]
		evalArgs = append(evalArgs, av)
		vt := g.viperType(aty)
		if vt == "" {
			vt = "Int"
		}
		stubParams = append(stubParams, viperTypedParam{
			name:  fmt.Sprintf("_a%d", i),
			vtype: vt,
		})
	}

	retVTy := g.viperType(spec.Ret)
	stubName := fmt.Sprintf("__cap_%s_%s", viperSanitizeRaw(capName), viperSanitizeRaw(methName))
	var reqs, enss []string
	if wp := viperIntWidthPred(spec.Ret.Name); wp != "" {
		enss = append(enss, fmt.Sprintf("%s(_res)", wp))
	} else if spec.Ret.Name == "str" {
		enss = append(enss, "inI64(|_res|)")
		enss = append(enss, "(forall __ti: Int :: { _res[__ti] } 0 <= __ti && __ti < |_res| ==> inU8(_res[__ti]))")
	} else if spec.Ret.Name == "Slice" {
		enss = append(enss, "inI64(|_res|)")
		if wp := viperIntWidthPred(spec.Ret.DType); wp != "" {
			enss = append(enss, fmt.Sprintf("(forall __ti: Int :: { _res[__ti] } 0 <= __ti && __ti < |_res| ==> %s(_res[__ti]))", wp))
		} else if spec.Ret.DType == "str" {
			enss = append(enss, "(forall __ti: Int :: { |_res[__ti]| } 0 <= __ti && __ti < |_res| ==> inI64(|_res[__ti]|))")
			enss = append(enss, "(forall __ti: Int, __tj: Int :: { _res[__ti][__tj] } 0 <= __ti && __ti < |_res| && 0 <= __tj && __tj < |_res[__ti]| ==> inU8(_res[__ti][__tj]))")
		}
	}

	// Sound, exact behavioral contracts for well-known capability methods.
	switch capName + "." + methName {
	case "Rand.range":
		if len(args) == 2 {
			reqs = append(reqs, "_a0 < _a1")
			enss = append(enss, "_a0 <= _res && _res < _a1")
		}
	case "Dir.exists", "Dir.stat_is_dir", "OS.shutdown_requested":
		enss = append(enss, "_res == 0 || _res == 1")
	case "Dir.file_size", "Clock.now_ms", "IO.args_len":
		enss = append(enss, "_res >= 0")
	case "OS.csprng_bytes":
		if len(args) == 1 {
			reqs = append(reqs, "_a0 >= 0")
			enss = append(enss, "|_res| == _a0")
			enss = append(enss, "(forall __ti: Int :: { _res[__ti] } 0 <= __ti && __ti < |_res| ==> inU8(_res[__ti]))")
		}
	}

	var stubRets []viperTypedParam
	if retVTy != "" {
		stubRets = []viperTypedParam{{name: "_res", vtype: retVTy}}
	}
	g.ensureStub(viperStubDecl{
		name:     stubName,
		isPureFn: false,
		params:   stubParams,
		returns:  stubRets,
		requires: reqs,
		ensures:  enss,
	})

	if retVTy == "" {
		g.markVprLine(buf, "fn", sp, "callee_pre", "", nil)
		fmt.Fprintf(buf, "%s%s(%s)\n", ind, stubName, strings.Join(evalArgs, ", "))
		return "", TypeRef{Name: "void"}, true
	}
	tmp := g.freshTmp("cap")
	fmt.Fprintf(buf, "%svar %s: %s\n", ind, tmp, retVTy)
	g.markVprLine(buf, "fn", sp, "callee_pre", "", nil)
	fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, stubName, strings.Join(evalArgs, ", "))
	return tmp, spec.Ret, true
}

// emitIfaceMethodCall lowers an interface method call `x.m(args...)` conservatively
// via a typed abstract Viper method (preserves pure value frames, never assumes unverified postconditions).
func (g *vipergen) emitIfaceMethodCall(buf *bytes.Buffer, ind string, recvName string, iface *InterfaceDecl, methName string, args []CallArg, sp Span) (string, TypeRef, bool) {
	for idx := range iface.Methods {
		if im := &iface.Methods[idx]; im.Name == methName {
			tmps, tys := g.emitIfaceCallMulti(buf, ind, recvName, iface, im, args, sp)
			if len(tmps) == 0 {
				return "", TypeRef{Name: "void"}, true
			}
			return tmps[0], tys[0], true
		}
	}
	return "", TypeRef{}, false
}

func (g *vipergen) emitIfaceCallMulti(buf *bytes.Buffer, ind string, recvName string, iface *InterfaceDecl, im *IfaceMethod, args []CallArg, sp Span) ([]string, []TypeRef) {
	methName := im.Name
	vRecv := g.lookupVarVName(recvName)
	vIfaceTy := g.viperType(TypeRef{Name: iface.Name})

	evalArgs := []string{vRecv}
	stubParams := []viperTypedParam{{name: "_self", vtype: vIfaceTy}}
	avs, atys := g.evalArgsInOrder(buf, ind, args)
	for i, av := range avs {
		pt := atys[i]
		if i < len(im.Params) && im.Params[i].Type.Name != "" {
			pt = im.Params[i].Type
			if g.isMutValueParam(im.Params[i]) {
				g.refuse(sp, "interface method "+methName+" with a mut parameter")
			}
			av = g.flowInto(buf, ind, sp, args[i].Expr, av, atys[i], pt)
		}
		evalArgs = append(evalArgs, av)
		vt := g.viperType(pt)
		if vt == "" {
			vt = "Int"
		}
		stubParams = append(stubParams, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
	}

	stubName := fmt.Sprintf("__iface_%s_%s", viperSanitizeRaw(iface.Name), viperSanitizeRaw(methName))
	if strings.Contains(iface.Name+methName, "_") {
		stubName = fmt.Sprintf("__iface%d_%s_%s", len(iface.Name), viperSanitizeRaw(iface.Name), viperSanitizeRaw(methName))
	}
	var stubReqs []string
	var stubRets []viperTypedParam
	var enss []string
	if len(im.RetTypes) > 1 {
		for i, rt := range im.RetTypes {
			vt := g.viperType(rt)
			if vt == "" {
				vt = "Int"
			}
			rn := fmt.Sprintf("_r%d", i)
			stubRets = append(stubRets, viperTypedParam{name: rn, vtype: vt})
			enss = append(enss, g.valueTypeBoundsClauses(rt, rn)...)
		}
	} else if rt := g.viperType(im.RetType); rt != "" {
		stubRets = []viperTypedParam{{name: "_res", vtype: rt}}
		enss = append(enss, g.valueTypeBoundsClauses(im.RetType, "_res")...)
	}

	// Lower behavioral subtyping contracts declared on the interface method!
	if len(im.Contracts) > 0 {
		savedSubst := g.quantSubst
		savedTypes := g.quantTypes
		g.quantSubst = map[string]string{}
		g.quantTypes = map[string]TypeRef{}
		for i, p := range im.Params {
			g.quantSubst[p.Name] = fmt.Sprintf("_a%d", i)
			g.quantTypes[p.Name] = p.Type
		}
		if len(stubRets) == 1 {
			g.quantSubst["result"] = "_res"
			g.quantTypes["result"] = im.RetType
		}
		for i, rt := range im.RetTypes {
			g.quantSubst[fmt.Sprintf("r%d", i)] = fmt.Sprintf("_r%d", i)
			g.quantTypes[fmt.Sprintf("r%d", i)] = rt
		}
		prevSpec := g.inSpec
		prevEns := g.inEnsures
		g.inSpec = true
		for _, ct := range im.Contracts {
			switch ct.Kind {
			case "requires", "preserves":
				g.inEnsures = false
				stubReqs = append(stubReqs, g.calleeClause(ct.Expr, true))
			}
			switch ct.Kind {
			case "ensures", "preserves":
				g.inEnsures = true
				enss = append(enss, g.calleeClause(ct.Expr, false))
			}
		}
		g.inSpec = prevSpec
		g.inEnsures = prevEns
		g.quantSubst = savedSubst
		g.quantTypes = savedTypes
	}

	g.ensureStub(viperStubDecl{
		name:     stubName,
		isPureFn: false,
		params:   stubParams,
		returns:  stubRets,
		requires: stubReqs,
		ensures:  enss,
	})

	retTys := im.RetTypes
	if len(retTys) <= 1 {
		retTys = []TypeRef{im.RetType}
	}
	tmps := make([]string, len(stubRets))
	for i, r := range stubRets {
		tmps[i] = g.freshTmp("if")
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, tmps[i], r.vtype)
	}
	lhs := ""
	if len(tmps) > 0 {
		lhs = strings.Join(tmps, ", ") + " := "
	}
	g.markVprLine(buf, "fn", sp, "callee_pre", "", nil)
	fmt.Fprintf(buf, "%s%s%s(%s)\n", ind, lhs, stubName, strings.Join(evalArgs, ", "))
	g.forgetAfterIndirect(buf, ind)
	return tmps, retTys
}

// emitBuiltinCall handles all Aion builtins (pure, container, numeric, string, crypto, concurrency, and ambient IO).
// Returns (resultExpr, resultType, handled).
func (g *vipergen) emitBuiltinCall(buf *bytes.Buffer, ind string, ex *CallExpr) (string, TypeRef, bool) {
	name := ex.Callee

	// 1. Type casts: i8..u64, f32, f64, read from f.Meaning.Casts.
	if isViperIntType(name) && len(ex.Args) == 1 {
		av, aty := g.evalExpr(buf, ind, ex.Args[0].Expr)
		if cm := g.meaning.Casts[ex]; cm != nil {
			switch cm.Mode {
			case CastFloatToIntZero:
				g.needFloat = true
				return fmt.Sprintf("%s(%s)", viperFloatToIntFn(cm.DstType), av), TypeRef{Name: cm.DstType}, true
			case CastIntWidening:
				return av, TypeRef{Name: cm.DstType}, true
			case CastExactFit:
				if g.opts.CheckOverflow && !g.inGhost {
					if wp := viperIntWidthPred(cm.DstType); wp != "" {
						g.markVprLine(buf, "fn", ex.Span, "overflow", cm.DstType, ex)
						fmt.Fprintf(buf, "%sassert %s(%s) // struct_inv narrow\n", ind, wp, av)
					}
				}
				return av, TypeRef{Name: cm.DstType}, true
			case CastIntWrapping:
				g.needWrap = true
				return fmt.Sprintf("%s(%s)", viperIntWrapFn(cm.DstType), av), TypeRef{Name: cm.DstType}, true
			}
		}
		if isViperFloatType(aty.Name) {
			g.needFloat = true
			return fmt.Sprintf("%s(%s)", viperFloatToIntFn(name), av), TypeRef{Name: name}, true
		}
		if viperIsWideningIntCast(aty.Name, name) {
			return av, TypeRef{Name: name}, true
		}
		g.needWrap = true
		return fmt.Sprintf("%s(%s)", viperIntWrapFn(name), av), TypeRef{Name: name}, true
	}
	if (name == "f32" || name == "f64") && len(ex.Args) == 1 {
		g.needFloat = true
		av, aty := g.evalExpr(buf, ind, ex.Args[0].Expr)
		return viperToFloat(av, aty.Name, name), TypeRef{Name: name}, true
	}

	// 2. Explicit wrapping arithmetic (SPEC.md §3.2), read from f.Meaning.Arith.
	if am := g.meaning.Arith[ex]; am != nil && am.Mode == ArithWrapping && len(ex.Args) == 2 {
		g.needWrap = true
		avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
		return fmt.Sprintf("wrapI64((%s) %s (%s))", avs[0], am.Op, avs[1]), TypeRef{Name: am.IntType}, true
	}
	if (name == "wrap_add" || name == "wrap_sub" || name == "wrap_mul") && len(ex.Args) == 2 {
		g.needWrap = true
		avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
		lv, rv := avs[0], avs[1]
		op := "+"
		if name == "wrap_sub" {
			op = "-"
		} else if name == "wrap_mul" {
			op = "*"
		}
		return fmt.Sprintf("wrapI64((%s) %s (%s))", lv, op, rv), TypeRef{Name: "i64"}, true
	}

	if name == zeroBuiltin && ex.MakeType != nil {
		return g.viperDefaultVal(*ex.MakeType), *ex.MakeType, true
	}

	if name == sliceLit {
		elemTy := g.sliceElemTypeRef(*ex.MakeType)
		if len(ex.Args) == 0 {
			return "Seq[" + g.viperType(elemTy) + "]()", *ex.MakeType, true
		}
		avs, ats := g.evalArgsInOrder(buf, ind, ex.Args)
		for i := range avs {
			avs[i] = g.flowInto(buf, ind, ex.Span, ex.Args[i].Expr, avs[i], ats[i], elemTy)
		}
		return fmt.Sprintf("Seq(%s)", strings.Join(avs, ", ")), *ex.MakeType, true
	}

	// 3. Container constructors: make_slice_*, make_map:*, make_map_str_*, make_chan:*, make_mutex:*, slice_*
	if strings.HasPrefix(name, "make_slice_") || name == "slice_u8" || name == "slice_i64" || name == "slice_f32" || name == "slice_str" {
		dt := ""
		if strings.HasPrefix(name, "make_slice_") {
			dt = strings.TrimPrefix(name, "make_slice_")
		} else {
			dt = strings.TrimPrefix(name, "slice_")
		}
		sliceTy := TypeRef{Name: "Slice", DType: dt}
		if ex.MakeType != nil {
			sliceTy = *ex.MakeType
		}
		elemTy := g.sliceElemTypeRef(sliceTy)
		if len(ex.Args) == 0 {
			return "Seq[" + g.viperType(elemTy) + "]()", sliceTy, true
		}
		nv, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
		if im := g.meaning.Indexes[ex]; g.opts.CheckOverflow && (im == nil || im.Check != nil) {
			g.markVprLine(buf, "fn", ex.Span, "bounds", "", ex)
			fmt.Fprintf(buf, "%sassert %s >= 0 // bounds: negative slice length\n", ind, nv)
		}
		g.assertZero(buf, ind, ex.Span, elemTy, nv+" > 0")
		hName := g.ensureMakeSeqHelper(elemTy)
		return fmt.Sprintf("%s(%s)", hName, nv), sliceTy, true
	}
	if name == "make_map_str_i64" || name == "make_map_str_str" || strings.HasPrefix(name, "make_map:") {
		dt := "str:i64"
		if name == "make_map_str_str" {
			dt = "str:str"
		} else if strings.HasPrefix(name, "make_map:") {
			dt = strings.TrimPrefix(name, "make_map:")
		}
		mapTy := TypeRef{Name: "Map", DType: dt}
		if ex.MakeType != nil {
			mapTy = *ex.MakeType
		}
		kt, vt := g.mapKeyValTypeRefs(mapTy)
		return fmt.Sprintf("Map[%s, %s]()", g.viperType(kt), g.viperType(vt)), mapTy, true
	}
	if strings.HasPrefix(name, "make_chan:") {
		dt := strings.TrimPrefix(name, "make_chan:")
		chTy := TypeRef{Name: "Chan", DType: dt}
		if ex.MakeType != nil {
			chTy = *ex.MakeType
		}
		g.needDomains["AionChan"] = true
		evalArgs := make([]string, 0, len(ex.Args))
		params := make([]viperTypedParam, 0, len(ex.Args))
		avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
		for i, av := range avs {
			aty := atys[i]
			evalArgs = append(evalArgs, av)
			vt := g.viperType(aty)
			if vt == "" {
				vt = "Int"
			}
			params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
		}
		if len(ex.Args) == 0 {
			evalArgs, params = []string{"0"}, []viperTypedParam{{name: "_a0", vtype: "Int"}}
		} else if g.opts.CheckOverflow {
			g.markVprLine(buf, "fn", ex.Span, "bounds", "", ex)
			fmt.Fprintf(buf, "%sassert %s >= 0 // bounds: negative channel capacity\n", ind, evalArgs[0])
		}
		sname := "__aion_make_chan_" + viperSanitizeRaw(dt)
		g.ensureStub(viperStubDecl{
			name:    sname,
			params:  params,
			returns: []viperTypedParam{{name: "_ch", vtype: "AionChan"}},
		})
		tmp := g.freshTmp("ch")
		fmt.Fprintf(buf, "%svar %s: AionChan\n", ind, tmp)
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, sname, strings.Join(evalArgs, ", "))
		if chTy.ResourceInv == nil {
			g.freshResource[tmp] = ""
		}
		return tmp, chTy, true
	}
	if strings.HasPrefix(name, "make_mutex:") {
		dt := strings.TrimPrefix(name, "make_mutex:")
		muTy := TypeRef{Name: "Mutex", DType: dt}
		if ex.MakeType != nil {
			muTy = *ex.MakeType
		}
		g.needDomains["AionMutex"] = true
		evalArgs := make([]string, 0, len(ex.Args))
		params := make([]viperTypedParam, 0, len(ex.Args))
		avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
		for i, av := range avs {
			aty := atys[i]
			evalArgs = append(evalArgs, av)
			vt := g.viperType(aty)
			if vt == "" {
				vt = "Int"
			}
			params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
		}
		initVal := g.viperDefaultVal(g.resourceElemType(muTy))
		if len(evalArgs) >= 1 {
			initVal = g.flowInto(buf, ind, ex.Span, ex.Args[0].Expr, evalArgs[0], atys[0], g.resourceElemType(muTy))
			evalArgs[0] = initVal
		}
		g.assertResourceInit(buf, ind, ex.Span, muTy, initVal)
		sname := "__aion_make_mutex_" + viperSanitizeRaw(dt)
		g.ensureStub(viperStubDecl{
			name:    sname,
			params:  params,
			returns: []viperTypedParam{{name: "_mu", vtype: "AionMutex"}},
		})
		tmp := g.freshTmp("mu")
		fmt.Fprintf(buf, "%svar %s: AionMutex\n", ind, tmp)
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, sname, strings.Join(evalArgs, ", "))
		if muTy.ResourceInv == nil {
			g.freshResource[tmp] = initVal
		}
		return tmp, muTy, true
	}

	// 4. Core container & Ref builtins
	switch name {
	case "len":
		if len(ex.Args) == 1 {
			av, aty := g.evalExpr(buf, ind, ex.Args[0].Expr)
			if aty.Name == "Slice" || aty.Name == "str" || aty.Name == "Map" {
				g.readLength(buf, ind, av, aty)
				return fmt.Sprintf("|%s|", av), TypeRef{Name: "i64"}, true
			}
			// Tensor or opaque: abstract non-negative length
			vt := g.viperType(aty)
			if vt == "" {
				vt = "Int"
			}
			sname := "__aion_len_" + viperTypeTag(vt)
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params:   []viperTypedParam{{name: "_x", vtype: vt}},
				returns:  []viperTypedParam{{name: "_r", vtype: "Int"}},
				ensures:  []string{"result >= 0 && inI64(result)"},
			})
			return fmt.Sprintf("%s(%s)", sname, av), TypeRef{Name: "i64"}, true
		}
	case "cap":
		if len(ex.Args) == 1 {
			av, aty := g.evalExpr(buf, ind, ex.Args[0].Expr)
			if aty.Name == "Slice" || aty.Name == "str" {
				// Model slice/str capacity via a non-deterministic method stub returning Int >= |av|
				// (strict-AI safe, no `assume`, and no SMT function congruence across equal-length slices).
				g.ensureStub(viperStubDecl{
					name:     "__aion_cap_val",
					params:   []viperTypedParam{{name: "_n", vtype: "Int"}},
					returns:  []viperTypedParam{{name: "_res", vtype: "Int"}},
					requires: []string{"_n >= 0"},
					ensures:  []string{"_res >= _n && inI64(_res)"},
				})
				tmp := g.freshTmp("cap")
				fmt.Fprintf(buf, "%svar %s: Int\n", ind, tmp)
				fmt.Fprintf(buf, "%s%s := __aion_cap_val(|%s|)\n", ind, tmp, av)
				return tmp, TypeRef{Name: "i64"}, true
			}
			return g.refuseExpr("cap of a value that is not a slice or string"), TypeRef{Name: "i64"}, true
		}
	case "append":
		if len(ex.Args) == 2 {
			avs, ats := g.evalArgsInOrder(buf, ind, ex.Args)
			sv, vv := avs[0], avs[1]
			sty := ats[0]
			vv = g.flowInto(buf, ind, ex.Span, ex.Args[1].Expr, vv, ats[1], g.sliceElemTypeRef(sty))
			return fmt.Sprintf("(%s ++ Seq(%s))", sv, vv), sty, true
		}
	case "push":
		if len(ex.Args) == 2 {
			// `mut` container: locate it, evaluate the value, then read and update its current contents.
			place := g.freezeIndexes(buf, ind, ex.Args[0].Expr)
			vv, vty := g.evalExpr(buf, ind, ex.Args[1].Expr)
			place = g.freezePlace(buf, ind, place)
			sv, sty := g.evalExpr(buf, ind, place)
			vv = g.flowInto(buf, ind, ex.Span, ex.Args[1].Expr, vv, vty, g.sliceElemTypeRef(sty))
			newSeq := fmt.Sprintf("(%s ++ Seq(%s))", sv, vv)
			g.emitWritebackPlace(buf, ind, place, newSeq)
			g.assertAround(buf, ind, ex.Span, place)
			return "0", TypeRef{Name: "i64"}, true
		}
	case "new":
		rv, rty := g.emitNewRef(buf, ind, ex)
		return rv, rty, true
	case "is_nil":
		if len(ex.Args) == 1 {
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return fmt.Sprintf("(%s == null)", av), TypeRef{Name: "bool"}, true
		}
	case "map_has":
		if len(ex.Args) == 2 {
			avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
			mv, kv := avs[0], avs[1]
			return fmt.Sprintf("(%s in domain(%s))", kv, mv), TypeRef{Name: "bool"}, true
		}
	case "map_get":
		if len(ex.Args) == 2 {
			avs, ats := g.evalArgsInOrder(buf, ind, ex.Args)
			mv, kv := avs[0], avs[1]
			mty := ats[0]
			_, vty := g.mapKeyValTypeRefs(mty)
			if !g.typeHasZero(vty) {
				if buf != nil && !g.inGhost {
					g.markVprLine(buf, "fn", ex.Span, "map_get", "", ex)
					fmt.Fprintf(buf, "%sassert (%s in domain(%s)) // map_get\n", ind, kv, mv)
				}
				return fmt.Sprintf("%s[%s]", mv, kv), vty, true
			}
			defV := g.viperDefaultVal(vty)
			if g.checksRules(buf) && !g.fnRules.Lazy[ex] {
				g.assertZero(buf, ind, ex.Span, vty, fmt.Sprintf("!(%s in domain(%s))", kv, mv))
			}
			return fmt.Sprintf("((%s in domain(%s)) ? %s[%s] : %s)", kv, mv, mv, kv, defV), vty, true
		}
	case "idmap_new", "idmap_put", "idmap_get", "idmap_len":
		g.refuse(ex.Span, "IdMap builtin "+ex.Callee)
		return "0", TypeRef{Name: "i64"}, true
	case "map_set":
		if len(ex.Args) == 3 {
			place := g.freezeIndexes(buf, ind, ex.Args[0].Expr)
			avs, ats := g.evalArgsInOrder(buf, ind, ex.Args[1:])
			place = g.freezePlace(buf, ind, place)
			mv, mty := g.evalExpr(buf, ind, place)
			kt, vt := g.mapKeyValTypeRefs(mty)
			kv := g.flowInto(buf, ind, ex.Span, ex.Args[1].Expr, avs[0], ats[0], kt)
			vv := g.flowInto(buf, ind, ex.Span, ex.Args[2].Expr, avs[1], ats[1], vt)
			newMap := fmt.Sprintf("(%s[%s := %s])", mv, kv, vv)
			g.emitWritebackPlace(buf, ind, place, newMap)
			g.assertAround(buf, ind, ex.Span, place)
			return "0", TypeRef{Name: "i64"}, true
		}
	case "map_del":
		if len(ex.Args) == 2 {
			place := g.freezeIndexes(buf, ind, ex.Args[0].Expr)
			kv, kty := g.evalExpr(buf, ind, ex.Args[1].Expr)
			place = g.freezePlace(buf, ind, place)
			mv, mty := g.evalExpr(buf, ind, place)
			kt, vt := g.mapKeyValTypeRefs(mty)
			kv = g.flowInto(buf, ind, ex.Span, ex.Args[1].Expr, kv, kty, kt)
			hName := g.ensureMapDelHelper(kt, vt)
			newMap := fmt.Sprintf("%s(%s, %s)", hName, mv, kv)
			g.emitWritebackPlace(buf, ind, place, newMap)
			g.assertAround(buf, ind, ex.Span, place)
			return "0", TypeRef{Name: "i64"}, true
		}
	case "map_keys":
		if len(ex.Args) == 1 {
			mv, mty := g.evalExpr(buf, ind, ex.Args[0].Expr)
			kt, vt := g.mapKeyValTypeRefs(mty)
			hName := g.ensureMapKeysHelper(kt, vt)
			return fmt.Sprintf("%s(%s)", hName, mv), TypeRef{Name: "Slice", DType: kt.Name, Inner: []*TypeRef{&kt}}, true
		}

	// 5. String & byte builtins (exact Seq[Int] semantics!)
	case "str_eq":
		if len(ex.Args) == 2 {
			g.needStr = true
			avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
			av, bv := avs[0], avs[1]
			return fmt.Sprintf("(%s == %s)", av, bv), TypeRef{Name: "bool"}, true
		}
	case "str_cmp":
		if len(ex.Args) == 2 {
			g.needStr = true
			avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
			av, bv := avs[0], avs[1]
			return fmt.Sprintf("((%s == %s) ? 0 : (strLt(%s, %s) ? -1 : 1))", av, bv, av, bv), TypeRef{Name: "i64"}, true
		}
	case "str_concat":
		if len(ex.Args) == 2 {
			g.needStr = true
			avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
			av, bv := avs[0], avs[1]
			return fmt.Sprintf("strCat(%s, %s)", av, bv), TypeRef{Name: "str"}, true
		}
	case "str_byte":
		if len(ex.Args) == 2 {
			g.needStr = true
			avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
			sv, iv := avs[0], avs[1]
			if im := g.meaning.Indexes[ex]; g.opts.CheckOverflow && (im == nil || im.Check != nil) {
				g.markVprLine(buf, "fn", ex.Span, "bounds", "", ex)
				fmt.Fprintf(buf, "%sassert 0 <= %s && %s < |%s| // bounds: str_byte\n", ind, iv, iv, sv)
			}
			return fmt.Sprintf("%s[%s]", sv, iv), TypeRef{Name: "i64"}, true
		}
	case "str_slice":
		if len(ex.Args) == 3 {
			g.needStr = true
			avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
			sv, lo, hi := avs[0], avs[1], avs[2]
			// Aion str_slice clamps out-of-range bounds cleanly (never traps).
			sname := "__aion_str_slice"
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params: []viperTypedParam{
					{name: "_s", vtype: "Seq[Int]"},
					{name: "_lo", vtype: "Int"},
					{name: "_hi", vtype: "Int"},
				},
				returns: []viperTypedParam{{name: "_r", vtype: "Seq[Int]"}},
				ensures: []string{
					"|result| >= 0 && |result| <= |_s|",
					"(forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> inU8(result[__ti]))",
					"(0 <= _lo && _lo <= _hi && _hi <= |_s|) ==> result == _s[_lo.._hi]",
					"(_lo >= _hi || _lo >= |_s| || _hi <= 0) ==> |result| == 0",
				},
			})
			return fmt.Sprintf("%s(%s, %s, %s)", sname, sv, lo, hi), TypeRef{Name: "str"}, true
		}
	case "str_to_bytes":
		if len(ex.Args) == 1 {
			g.needStr = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return av, TypeRef{Name: "Slice", DType: "u8"}, true
		}
	case "bytes_to_str":
		if len(ex.Args) == 1 {
			g.needStr = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return av, TypeRef{Name: "str"}, true
		}
	case "str_find":
		if len(ex.Args) == 2 {
			g.needStr = true
			avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
			av, bv := avs[0], avs[1]
			sname := "__aion_str_find"
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params: []viperTypedParam{
					{name: "_hay", vtype: "Seq[Int]"},
					{name: "_ndl", vtype: "Seq[Int]"},
				},
				returns: []viperTypedParam{{name: "_r", vtype: "Int"}},
				ensures: []string{"result == -1 || (0 <= result && result + |_ndl| <= |_hay| && inI64(result))"},
			})
			return fmt.Sprintf("%s(%s, %s)", sname, av, bv), TypeRef{Name: "i64"}, true
		}
	case "i64_to_str":
		if len(ex.Args) == 1 {
			g.needStr = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			sname := "__aion_i64_to_str"
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params:   []viperTypedParam{{name: "_v", vtype: "Int"}},
				returns:  []viperTypedParam{{name: "_r", vtype: "Seq[Int]"}},
				ensures:  []string{"|result| >= 1 && |result| <= 24", "(forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> inU8(result[__ti]))"},
			})
			return fmt.Sprintf("%s(%s)", sname, av), TypeRef{Name: "str"}, true
		}
	case "str_to_i64":
		if len(ex.Args) == 1 {
			g.needStr = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			sname := "__aion_str_to_i64"
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params:   []viperTypedParam{{name: "_s", vtype: "Seq[Int]"}},
				returns:  []viperTypedParam{{name: "_r", vtype: "Int"}},
				ensures:  []string{"inI64(result)"},
			})
			return fmt.Sprintf("%s(%s)", sname, av), TypeRef{Name: "i64"}, true
		}
	case "f64_to_str":
		if len(ex.Args) == 1 {
			g.needStr = true
			g.needFloat = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			sname := "__aion_f64_to_str"
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params:   []viperTypedParam{{name: "_v", vtype: "Flt"}},
				returns:  []viperTypedParam{{name: "_r", vtype: "Seq[Int]"}},
				ensures:  []string{"|result| >= 1 && |result| <= 24", "(forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> inU8(result[__ti]))"},
			})
			return fmt.Sprintf("%s(%s)", sname, av), TypeRef{Name: "str"}, true
		}
	case "str_to_f64":
		if len(ex.Args) == 1 {
			g.needStr = true
			g.needFloat = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			sname := "__aion_str_to_f64"
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params:   []viperTypedParam{{name: "_s", vtype: "Seq[Int]"}},
				returns:  []viperTypedParam{{name: "_r", vtype: "Flt"}},
			})
			return fmt.Sprintf("%s(%s)", sname, av), TypeRef{Name: "f64"}, true
		}
	case "f64_is_nan":
		if len(ex.Args) == 1 {
			g.needFloat = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return fmt.Sprintf("fIsNaN(%s)", av), TypeRef{Name: "bool"}, true
		}
	case "f64_is_inf":
		if len(ex.Args) == 1 {
			g.needFloat = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return fmt.Sprintf("fIsInf(%s)", av), TypeRef{Name: "bool"}, true
		}
	case "f64_nan":
		g.needFloat = true
		return "fNaN()", TypeRef{Name: "f64"}, true
	case "f64_inf":
		if len(ex.Args) == 1 {
			g.needFloat = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return fmt.Sprintf("((%s) < 0 ? fNegInf() : fPosInf())", av), TypeRef{Name: "f64"}, true
		}
	case "f32_to_bits":
		if len(ex.Args) == 1 {
			g.needFloat = true
			av, aty := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return fmt.Sprintf("f32ToBits(%s)", viperToFloat(av, aty.Name, "f32")), TypeRef{Name: "i64"}, true
		}
	case "f64_to_bits":
		if len(ex.Args) == 1 {
			g.needFloat = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return fmt.Sprintf("f64ToBits(%s)", av), TypeRef{Name: "i64"}, true
		}
	case "f32_from_bits":
		if len(ex.Args) == 1 {
			g.needFloat = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return fmt.Sprintf("f32FromBits(%s)", av), TypeRef{Name: "f32"}, true
		}
	case "f64_from_bits":
		if len(ex.Args) == 1 {
			g.needFloat = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return fmt.Sprintf("f64FromBits(%s)", av), TypeRef{Name: "f64"}, true
		}
	case "rsqrt", "sqrt", "exp", "log", "cos", "sin", "pow":
		g.needFloat = true
		avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
		argNames := make([]string, len(atys))
		for i, aty := range atys {
			argNames[i] = aty.Name
		}
		width, _ := mathBuiltinResultType(name, argNames...)
		evalArgs := make([]string, 0, len(avs))
		params := make([]viperTypedParam, 0, len(avs))
		for i, av := range avs {
			evalArgs = append(evalArgs, viperToFloat(av, atys[i].Name, width))
			params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: "Flt"})
		}
		sname := "__aion_math_" + name + "_" + width
		g.ensureStub(viperStubDecl{
			name:     sname,
			isPureFn: true,
			params:   params,
			returns:  []viperTypedParam{{name: "_r", vtype: "Flt"}},
		})
		return fmt.Sprintf("%s(%s)", sname, strings.Join(evalArgs, ", ")), TypeRef{Name: width}, true
	case "sha256_hex":
		if len(ex.Args) == 1 {
			g.needStr = true
			av, _ := g.evalExpr(buf, ind, ex.Args[0].Expr)
			sname := "__aion_sha256_hex"
			g.ensureStub(viperStubDecl{
				name:     sname,
				isPureFn: true,
				params:   []viperTypedParam{{name: "_s", vtype: "Seq[Int]"}},
				returns:  []viperTypedParam{{name: "_r", vtype: "Seq[Int]"}},
				ensures:  []string{"|result| == 64", "(forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> inU8(result[__ti]))"},
			})
			return fmt.Sprintf("%s(%s)", sname, av), TypeRef{Name: "str"}, true
		}
	case "ed25519_pubkey", "ed25519_sign":
		g.needStr = true
		evalArgs := make([]string, 0, len(ex.Args))
		params := make([]viperTypedParam, 0, len(ex.Args))
		avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
		for i, av := range avs {
			aty := atys[i]
			evalArgs = append(evalArgs, av)
			vt := g.viperType(aty)
			if vt == "" {
				vt = "Seq[Int]"
			}
			params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
		}
		sname := "__aion_" + name
		g.ensureStub(viperStubDecl{
			name:     sname,
			isPureFn: true,
			params:   params,
			returns:  []viperTypedParam{{name: "_r", vtype: "Seq[Int]"}},
			ensures:  []string{"(forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> inU8(result[__ti]))"},
		})
		return fmt.Sprintf("%s(%s)", sname, strings.Join(evalArgs, ", ")), TypeRef{Name: "str"}, true
	case "ed25519_verify":
		g.needStr = true
		evalArgs := make([]string, 0, len(ex.Args))
		params := make([]viperTypedParam, 0, len(ex.Args))
		avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
		for i, av := range avs {
			aty := atys[i]
			evalArgs = append(evalArgs, av)
			vt := g.viperType(aty)
			if vt == "" {
				vt = "Seq[Int]"
			}
			params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
		}
		sname := "__aion_ed25519_verify"
		g.ensureStub(viperStubDecl{
			name:     sname,
			isPureFn: true,
			params:   params,
			returns:  []viperTypedParam{{name: "_r", vtype: "Bool"}},
		})
		return fmt.Sprintf("%s(%s)", sname, strings.Join(evalArgs, ", ")), TypeRef{Name: "bool"}, true
	case "assert":
		if len(ex.Args) >= 1 {
			av, aty := g.evalExpr(buf, ind, ex.Args[0].Expr)
			cond := av
			if aty.Name != "bool" {
				cond = fmt.Sprintf("(%s != 0)", av)
			}
			g.markVprLine(buf, "fn", ex.Span, "proof_assert", "", ex)
			fmt.Fprintf(buf, "%sassert %s\n", ind, cond)
			return "0", TypeRef{Name: "i64"}, true
		}
	case "proof_assert":
		if len(ex.Args) == 1 {
			g.inSpec = true
			as := g.specExpr(ex.Args[0].Expr)
			g.inSpec = false
			g.markVprLine(buf, "fn", ex.Span, "proof_assert", "", ex)
			fmt.Fprintf(buf, "%sassert %s\n", ind, as)
			return "0", TypeRef{Name: "i64"}, true
		}
	case "unfold", "fold":
		if len(ex.Args) == 1 {
			rv, rty := g.evalExpr(buf, ind, ex.Args[0].Expr)
			refStruct := rty.DType
			if refStruct == "" {
				if id, ok := ex.Args[0].Expr.(*IdentExpr); ok {
					refStruct = g.refVars[id.Name]
				}
			}
			if sd, ok := g.structs[refStruct]; ok && g.refUsesPredicate(sd) {
				perm := "write"
				if id, ok := ex.Args[0].Expr.(*IdentExpr); ok && g.curFn != nil {
					for _, fp := range g.curFn.Params {
						if fp.Name == id.Name && fp.Mode != ModeMut {
							perm = "1/2"
						}
					}
					if name == "unfold" {
						if g.refUnfoldedInScope == nil {
							g.refUnfoldedInScope = map[string]bool{}
						}
						g.refUnfoldedInScope[id.Name] = true
					} else {
						delete(g.refUnfoldedInScope, id.Name)
					}
				}
				g.markVprLine(buf, "fn", ex.Span, "stmt", "", ex)
				if perm == "write" {
					fmt.Fprintf(buf, "%s%s %s(%s)\n", ind, name, viperRefInvName(sd.Name), rv)
				} else {
					fmt.Fprintf(buf, "%s%s acc(%s(%s), %s)\n", ind, name, viperRefInvName(sd.Name), rv, perm)
				}
			}
		}
		return "0", TypeRef{Name: "i64"}, true
	case "declassify":
		if len(ex.Args) == 1 {
			av, aty := g.evalExpr(buf, ind, ex.Args[0].Expr)
			return av, aty, true
		}
		return "0", TypeRef{Name: "i64"}, true
	case "chan_send", "chan_try_send", "chan_close", "chan_len", "chan_select", "mutex_set":
		evalArgs := make([]string, 0, len(ex.Args))
		argTypes := make([]TypeRef, 0, len(ex.Args))
		params := make([]viperTypedParam, 0, len(ex.Args))
		var sigParts []string
		avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
		for i, av := range avs {
			aty := atys[i]
			evalArgs = append(evalArgs, av)
			argTypes = append(argTypes, aty)
			vt := g.viperType(aty)
			if vt == "" {
				vt = "Int"
			}
			params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
			sigParts = append(sigParts, viperTypeTag(vt))
		}
		// Phase 14A: Assert Mutex[T] / Chan[T] resource invariant before storing or sending!
		if (name == "mutex_set" || name == "chan_send" || name == "chan_try_send") && len(evalArgs) >= 2 {
			resTy := argTypes[0]
			if id, ok := ex.Args[0].Expr.(*IdentExpr); ok {
				if ve, ok2 := g.lookupVarEntry(id.Name); ok2 && (ve.ty.Name == "Mutex" || ve.ty.Name == "Chan") {
					resTy = ve.ty
				}
			}
			elemTy := parseElemKeyToTypeRef(resTy.DType)
			if len(resTy.Inner) > 0 && resTy.Inner[0] != nil {
				elemTy = *resTy.Inner[0]
			}
			evalArgs[1] = g.flowInto(buf, ind, ex.Span, ex.Args[1].Expr, evalArgs[1], argTypes[1], elemTy)
			params[1].vtype = g.viperType(elemTy)
			sigParts[1] = viperTypeTag(params[1].vtype)
			for _, cl := range g.resourceInvClauses(resTy, elemTy, evalArgs[1]) {
				g.markVprLine(buf, "fn", ex.Span, "invariant", "", ex)
				fmt.Fprintf(buf, "%sassert %s // resource_inv\n", ind, cl)
			}
		}
		sname := "__aion_" + name + "_" + strings.Join(sigParts, "_")
		var enss []string
		enss = append(enss, "inI64(_res)")
		if name == "chan_len" {
			enss = append(enss, "_res >= 0")
		}
		if name == "chan_try_send" {
			enss = append(enss, "-1 <= _res && _res <= 1") // nil channel, full, sent
		}
		g.ensureStub(viperStubDecl{
			name:    sname,
			params:  params,
			returns: []viperTypedParam{{name: "_res", vtype: "Int"}},
			ensures: enss,
		})
		tmp := g.freshTmp("sync")
		fmt.Fprintf(buf, "%svar %s: Int\n", ind, tmp)
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, sname, strings.Join(evalArgs, ", "))
		return tmp, TypeRef{Name: "i64"}, true
	case "chan_recv", "chan_try_recv", "chan_recv_timeout":
		v, _, ty := g.emitChanRecv(buf, ind, ex)
		return v, ty, true
	case "mutex_get":
		evalArgs := make([]string, 0, len(ex.Args))
		argTypes := make([]TypeRef, 0, len(ex.Args))
		params := make([]viperTypedParam, 0, len(ex.Args))
		retTy := TypeRef{Name: "i64"}
		var resTy TypeRef
		if len(ex.Args) >= 1 {
			if id, ok := ex.Args[0].Expr.(*IdentExpr); ok {
				if ve, ok2 := g.lookupVarEntry(id.Name); ok2 && (ve.ty.Name == "Mutex" || ve.ty.Name == "Chan") {
					resTy = ve.ty
				}
			}
		}
		if rt, ok := g.exprType(ex); ok && rt.Name != "" {
			retTy = rt
		} else if resTy.Name == "Chan" || resTy.Name == "Mutex" {
			retTy = parseElemKeyToTypeRef(resTy.DType)
		} else if len(ex.Args) >= 1 {
			if ct, ok := g.exprType(ex.Args[0].Expr); ok && (ct.Name == "Chan" || ct.Name == "Mutex") {
				resTy = ct
				retTy = parseElemKeyToTypeRef(ct.DType)
			}
		}
		var sigParts []string
		avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
		for i, av := range avs {
			aty := atys[i]
			evalArgs = append(evalArgs, av)
			argTypes = append(argTypes, aty)
			if i == 0 && resTy.Name == "" && (aty.Name == "Chan" || aty.Name == "Mutex") {
				resTy = aty
			}
			vt := g.viperType(aty)
			if vt == "" {
				vt = "Int"
			}
			params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
			sigParts = append(sigParts, viperTypeTag(vt))
		}
		retVTy := g.viperType(retTy)
		if retVTy == "" {
			retVTy = "Int"
		}
		sname := fmt.Sprintf("__aion_%s_%s_R_%s", name, strings.Join(sigParts, "_"), viperTypeTag(retVTy))
		if resTy.ResourceInv != nil {
			sname = fmt.Sprintf("__aion_%s_inv_%d_R_%s", name, len(g.stubs)+1, viperTypeTag(retVTy))
		}
		var enss []string
		for _, cl := range g.resourceInvClauses(resTy, retTy, "_res") {
			enss = append(enss, cl)
		}
		g.ensureStub(viperStubDecl{
			name:    sname,
			params:  params,
			returns: []viperTypedParam{{name: "_res", vtype: retVTy}},
			ensures: enss,
		})
		tmp := g.freshTmp("sync")
		fmt.Fprintf(buf, "%svar %s: %s\n", ind, tmp, retVTy)
		fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, sname, strings.Join(evalArgs, ", "))
		return tmp, retTy, true
	}

	// 6. Spec-only helper calls (when invoked inside expressions/specs)
	if name == "has" && len(ex.Args) == 2 {
		avs, _ := g.evalArgsInOrder(buf, ind, ex.Args)
		mv, kv := avs[0], avs[1]
		return fmt.Sprintf("(%s in domain(%s))", kv, mv), TypeRef{Name: "bool"}, true
	}
	if name == "ite" && len(ex.Args) == 3 {
		if g.anyArgMayMutate(ex.Args[1:]) {
			g.refuse(ex.Span, "ite with a branch that calls a function")
		}
		avs, ats := g.evalArgsInOrder(buf, ind, ex.Args)
		cv, tv, fv := avs[0], avs[1], avs[2]
		tty := ats[1]
		if isViperFloatType(ats[1].Name) || isViperFloatType(ats[2].Name) {
			g.needFloat = true
			ty := viperUnifyFloat(ats[1].Name, ats[2].Name)
			tv = viperToFloat(tv, ats[1].Name, ty)
			fv = viperToFloat(fv, ats[2].Name, ty)
			tty = TypeRef{Name: ty}
		}
		return fmt.Sprintf("((%s) ? (%s) : (%s))", cv, tv, fv), tty, true
	}

	// 7. M82 Safe SIMD builtins
	if sig, ok := simdBuiltinSigs[name]; ok {
		retTy := builtinType(sig.Ret)
		if w, isMem := simdLoadStoreWidth(name); isMem {
			if isSimdStoreBuiltin(name) && len(ex.Args) == 3 {
				place := g.freezeIndexes(buf, ind, ex.Args[0].Expr)
				pv, _ := g.evalExpr(buf, ind, ex.Args[1].Expr)
				vv, vty := g.evalExpr(buf, ind, ex.Args[2].Expr)
				place = g.freezePlace(buf, ind, place)
				sv, sty := g.evalExpr(buf, ind, place)
				g.markVprLine(buf, "fn", ex.Span, "simd", "", ex)
				fmt.Fprintf(buf, "%sassert 0 <= %s && %s + %d <= |%s| // simd: %s\n", ind, pv, pv, w, sv, name)
				seqVTy := g.viperType(sty)
				vecVTy := g.viperType(vty)
				sname := "__aion_" + name
				enss := []string{"|result| == |_s|"}
				if sty.Name == "Slice" {
					if wp := viperIntWidthPred(sty.DType); wp != "" {
						enss = append(enss, fmt.Sprintf("(forall __ti: Int :: { result[__ti] } 0 <= __ti && __ti < |result| ==> %s(result[__ti]))", wp))
					}
				}
				g.ensureStub(viperStubDecl{
					name:     sname,
					isPureFn: true,
					params: []viperTypedParam{
						{name: "_s", vtype: seqVTy},
						{name: "_pos", vtype: "Int"},
						{name: "_v", vtype: vecVTy},
					},
					returns: []viperTypedParam{{name: "_r", vtype: seqVTy}},
					ensures: enss,
				})
				newSeq := fmt.Sprintf("%s(%s, %s, %s)", sname, sv, pv, vv)
				g.emitWritebackPlace(buf, ind, place, newSeq)
				g.assertAround(buf, ind, ex.Span, place)
				return "0", TypeRef{Name: "i64"}, true
			}
			if len(ex.Args) == 2 {
				avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
				sv, pv := avs[0], avs[1]
				g.markVprLine(buf, "fn", ex.Span, "simd", "", ex)
				fmt.Fprintf(buf, "%sassert 0 <= %s && %s + %d <= |%s| // simd: %s\n", ind, pv, pv, w, sv, name)
				seqVTy := g.viperType(atys[0])
				retVTy := g.viperType(retTy)
				sname := "__aion_" + name
				g.ensureStub(viperStubDecl{
					name:     sname,
					isPureFn: true,
					params: []viperTypedParam{
						{name: "_s", vtype: seqVTy},
						{name: "_pos", vtype: "Int"},
					},
					returns: []viperTypedParam{{name: "_r", vtype: retVTy}},
				})
				return fmt.Sprintf("%s(%s, %s)", sname, sv, pv), retTy, true
			}
		}
		avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
		wantArgs := strings.Fields(sig.Args)
		params := make([]viperTypedParam, 0, len(avs))
		evalArgs := make([]string, 0, len(avs))
		for i, av := range avs {
			aty := atys[i]
			vt := g.viperType(aty)
			if i < len(wantArgs) && wantArgs[i] == "f32" {
				g.needFloat = true
				av = viperToFloat(av, aty.Name, "f32")
				vt = "Flt"
			}
			if vt == "" {
				vt = "Int"
			}
			evalArgs = append(evalArgs, av)
			params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
		}
		retVTy := g.viperType(retTy)
		var enss []string
		switch name {
		case "simd_ctz_u32", "simd_popcount_u32":
			enss = append(enss, "0 <= result && result <= 32")
		case "simd_sum_u8x16":
			enss = append(enss, "0 <= result && result <= 4080")
		case "simd_sum_u8x32":
			enss = append(enss, "0 <= result && result <= 8160")
		case "simd_movemask_u8x16":
			enss = append(enss, "0 <= result && result <= 65535")
		case "simd_movemask_u8x32":
			enss = append(enss, "inU32(result)")
		case "simd_dot_i8x16":
			enss = append(enss, "-262144 <= result && result <= 262144")
		}
		sname := "__aion_" + name
		g.ensureStub(viperStubDecl{
			name:     sname,
			isPureFn: true,
			params:   params,
			returns:  []viperTypedParam{{name: "_r", vtype: retVTy}},
			ensures:  enss,
		})
		return fmt.Sprintf("%s(%s)", sname, strings.Join(evalArgs, ", ")), retTy, true
	}

	return "", TypeRef{}, false
}

// emitChanRecv lowers a receive to (value, ok). The channel's promise holds only when ok; a closed,
// empty or timed-out channel gives the zero value.
func (g *vipergen) emitChanRecv(buf *bytes.Buffer, ind string, ex *CallExpr) (string, string, TypeRef) {
	avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
	if len(atys) == 0 || atys[0].Name != "Chan" {
		return g.refuseExpr(ex.Callee + " on a value that is not a channel"), "false", g.exprTypeOrI64(ex)
	}
	chTy := atys[0]
	elemTy := g.resourceElemType(chTy)
	params := make([]viperTypedParam, 0, len(avs))
	for i := range avs {
		vt := g.viperType(atys[i])
		if vt == "" {
			vt = "Int"
		}
		params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
	}
	vt := g.viperType(elemTy)
	if vt == "" {
		vt = "Int"
	}
	hasZero := g.typeHasZero(elemTy)
	var enss []string
	if hasZero {
		enss = append(enss, fmt.Sprintf("!_ok ==> _res == %s", g.viperDefaultVal(elemTy)))
	}
	for _, cl := range g.resourceInvClauses(chTy, elemTy, "_res") {
		enss = append(enss, fmt.Sprintf("_ok ==> (%s)", cl))
	}
	sname := fmt.Sprintf("__aion_%s_%s_%s", ex.Callee, viperTypeTag(vt), viperSanitizeRaw(chTy.DType))
	if chTy.ResourceInv != nil {
		sname = fmt.Sprintf("__aion_%s_inv_%d", ex.Callee, len(g.stubs)+1)
	}
	g.ensureStub(viperStubDecl{
		name:    sname,
		params:  params,
		returns: []viperTypedParam{{name: "_res", vtype: vt}, {name: "_ok", vtype: "Bool"}},
		ensures: enss,
	})
	tmp, okTmp := g.freshTmp("sync"), g.freshTmp("chok")
	fmt.Fprintf(buf, "%svar %s: %s\n%svar %s: Bool\n", ind, tmp, vt, ind, okTmp)
	fmt.Fprintf(buf, "%s%s, %s := %s(%s)\n", ind, tmp, okTmp, sname, strings.Join(avs, ", "))
	if hasZero && g.checksRules(buf) && !g.fnRules.Lazy[ex] {
		g.assertZero(buf, ind, ex.Span, elemTy, "!"+okTmp)
	}
	return tmp, okTmp, elemTy
}

// emitOpaqueCallStub generates a well-typed bodiless Viper method call for any ambient/runtime/extern
// builtin not handled explicitly above (e.g., `print_i64`, `print_str`, `file_exists`, `extern "C"`).
// Guarantees zero undeclared identifiers in emitted `.vpr` while remaining strictly sound (havocs result).
func (g *vipergen) emitOpaqueCallStub(buf *bytes.Buffer, ind string, ex *CallExpr) (string, TypeRef) {
	retTy := TypeRef{Name: "i64"}
	if rt, ok := g.exprType(ex); ok && rt.Name != "" {
		retTy = rt
	}
	evalArgs := make([]string, 0, len(ex.Args))
	params := make([]viperTypedParam, 0, len(ex.Args))
	var sigParts []string
	avs, atys := g.evalArgsInOrder(buf, ind, ex.Args)
	for i, av := range avs {
		aty := atys[i]
		evalArgs = append(evalArgs, av)
		vt := g.viperType(aty)
		if vt == "" {
			vt = "Int"
		}
		params = append(params, viperTypedParam{name: fmt.Sprintf("_a%d", i), vtype: vt})
		sigParts = append(sigParts, viperTypeTag(vt))
	}
	retVTy := g.viperType(retTy)
	sname := "__aion_rt_" + viperSanitizeRaw(ex.Callee)
	if len(sigParts) > 0 {
		sname += "_" + strings.Join(sigParts, "_")
	}
	var stubRets []viperTypedParam
	var enss []string
	if retVTy != "" {
		stubRets = []viperTypedParam{{name: "_res", vtype: retVTy}}
		if wp := viperIntWidthPred(retTy.Name); wp != "" {
			enss = append(enss, fmt.Sprintf("%s(_res)", wp))
		} else if retTy.Name == "str" {
			enss = append(enss, "(forall __ti: Int :: { _res[__ti] } 0 <= __ti && __ti < |_res| ==> inU8(_res[__ti]))")
		} else if retTy.Name == "Slice" {
			if wp := viperIntWidthPred(retTy.DType); wp != "" {
				enss = append(enss, fmt.Sprintf("(forall __ti: Int :: { _res[__ti] } 0 <= __ti && __ti < |_res| ==> %s(_res[__ti]))", wp))
			} else if retTy.DType == "str" {
				enss = append(enss, "(forall __ti: Int, __tj: Int :: { _res[__ti][__tj] } 0 <= __ti && __ti < |_res| && 0 <= __tj && __tj < |_res[__ti]| ==> inU8(_res[__ti][__tj]))")
			}
		}
	}
	g.ensureStub(viperStubDecl{
		name:     sname,
		isPureFn: false,
		params:   params,
		returns:  stubRets,
		ensures:  enss,
	})
	if retVTy == "" {
		fmt.Fprintf(buf, "%s%s(%s)\n", ind, sname, strings.Join(evalArgs, ", "))
		return "", TypeRef{Name: "void"}
	}
	tmp := g.freshTmp("rt")
	fmt.Fprintf(buf, "%svar %s: %s\n", ind, tmp, retVTy)
	fmt.Fprintf(buf, "%s%s := %s(%s)\n", ind, tmp, sname, strings.Join(evalArgs, ", "))
	return tmp, retTy
}
