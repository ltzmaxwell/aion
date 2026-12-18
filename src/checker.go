package main

import (
	"fmt"
	"strings"
)

type varInfo struct {
	ty              TypeRef
	mutable         bool
	ghost           bool
	moved           bool
	movedAt         Span
	lockedMut       bool
	lockedRead      bool
	scopedProj      bool
	projRoot        string
	isMutParam      bool
	isMutRefParam   bool
	scopeDepth      int
	maxCaptureDepth int
	capturedByRef   []string
	capturedVars    []string
	capturesCap     bool
	nonSend         bool
	isKnownSendFn   bool
}

var strictCapsFlag bool

type Checker struct {
	file                string
	multiInit           Expr // call being bound by a multi-value decl/assign (idmap_get)
	structs             map[string]*StructDecl
	enums               map[string]*EnumDecl
	ifaces              map[string]*InterfaceDecl
	funcs               map[string]*FnDecl
	vars                map[string]*varInfo
	blockDecls          []map[string]Span
	cur                 *FnDecl
	strictCaps          bool
	inGhost             bool
	inSpecExpr          bool
	lastFnCaptures      []CaptureInfo
	lastCapturesCap     bool
	lastMaxCaptureDepth int
	exprTypes           map[Expr]TypeRef
	resolvedCalls       map[*CallExpr]*FnDecl
}

func hasOSMain(f *File) bool {
	for _, fn := range f.Funcs {
		if fn.Name == "main" && !fn.Imported && len(fn.Params) == 1 && fn.Params[0].Type.Name == "OS" {
			return true
		}
	}
	return false
}

// isPureBuiltin reports whether name is an explicitly allowlisted pure builtin
// with no ambient OS, IO, or concurrency side effects.
func isPureBuiltin(name string) bool {
	if strings.HasPrefix(name, "make_slice_") || strings.HasPrefix(name, "make_map:") {
		return true
	}
	switch name {
	case "new", "is_nil", "len", "append", "push",
		"slice_u8", "slice_i64", "slice_f32", "slice_str",
		"make_map_str_i64", "make_map_str_str", "map_set", "map_get", "map_has", "map_del", "map_keys",
		"idmap_new", "idmap_put", "idmap_get", "idmap_len",
		"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64",
		"wrap_add", "wrap_sub", "wrap_mul",
		"rsqrt", "sqrt", "exp", "log", "cos", "sin", "pow",
		"f32_to_bits", "f32_from_bits", "f64_to_bits", "f64_from_bits",
		"f64_to_str", "str_to_f64", "f64_is_nan", "f64_is_inf", "f64_nan", "f64_inf",
		"str_cmp", "str_eq", "str_concat", "str_slice", "str_find", "str_byte",
		"i64_to_str", "str_to_i64", "str_to_bytes", "bytes_to_str",
		"sha256_hex", "ed25519_pubkey", "ed25519_sign", "ed25519_verify",
		"assert", "proof_assert", "old", "ite", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "unfold", "fold", "declassify":
		return true
	}
	return false
}

// isObjectCapBuiltin reports whether name is a typed object-capability operation on
// `Chan[T]` or `Mutex[T]` handles. Allowed in `--strict-caps` / sandbox mode (no ambient
// OS authority), disallowed in `@pure` / `@kernel`.
func isObjectCapBuiltin(name string) bool {
	if strings.HasPrefix(name, "make_chan:") || strings.HasPrefix(name, "make_mutex:") {
		return true
	}
	switch name {
	case "chan_send", "chan_try_send", "chan_recv", "chan_try_recv", "chan_recv_timeout",
		"chan_close", "chan_len", "chan_select", "mutex_get", "mutex_set":
		return true
	}
	return false
}

// isImpureBuiltin fails closed: any builtin not in the explicit pure allowlist is
// treated as impure inside `@pure` and `@kernel` functions.
func isImpureBuiltin(name string) bool {
	return !isPureBuiltin(name)
}

// isAmbientImpureBuiltin fails closed: any builtin that is neither explicitly pure
// nor a typed object-capability builtin is forbidden in `--strict-caps` and sandbox mode.
func isAmbientImpureBuiltin(name string) bool {
	return !isPureBuiltin(name) && !isObjectCapBuiltin(name)
}

// typeContainsCap reports whether ty is a capability handle or recursively contains one
// (through structs, refs, enums, slices, maps, channels, or mutexes).
func (c *Checker) typeContainsCap(ty TypeRef, seen map[string]bool) bool {
	if isCapType(ty.Name) {
		return true
	}
	switch ty.Name {
	case "Slice", "Chan", "Mutex":
		if ty.DType != "" {
			return c.typeContainsCap(c.elemTypeFromKey(ty.DType, ty.Span), seen)
		}
		return false
	case "Map":
		if ty.DType != "" {
			return c.typeContainsCap(c.mapValType(ty.DType, ty.Span), seen)
		}
		return false
	}
	sn := ty.Name
	if sn == "Ref" {
		sn = ty.DType
	}
	if sd, ok := c.structs[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen[sn] {
			return false
		}
		seen[sn] = true
		for _, fld := range sd.Fields {
			if c.typeContainsCap(fld.Type, seen) {
				return true
			}
		}
	}
	if ed, ok := c.enums[sn]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["enum:"+sn] {
			return false
		}
		seen["enum:"+sn] = true
		for _, v := range ed.Variants {
			if v.HasType && c.typeContainsCap(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

func (c *Checker) checkClosureNotLocked(vi *varInfo, varName string, sp Span) *Diagnostic {
	if vi == nil {
		return nil
	}
	for _, cn := range vi.capturedVars {
		if outer, ok := c.vars[cn]; ok && outer.lockedMut {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("cannot use closure %q capturing %q while %q is mutably projected by an active `with mut` block", varName, cn, cn),
				SuggestedEdit: "wait until the `with mut` block ends before invoking or passing this closure",
			}
		}
	}
	for _, cn := range vi.capturedByRef {
		if outer, ok := c.vars[cn]; ok && (outer.lockedMut || outer.lockedRead) {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("cannot use closure %q that mutates %q while %q is projected by an active `with` block", varName, cn, cn),
				SuggestedEdit: "wait until the `with` block ends before invoking or passing this closure",
			}
		}
	}
	return nil
}

// inferExprTypeBestEffort resolves the TypeRef of an expression using localTypes,
// already-computed c.exprTypes, and AST structure (structs, refs, fields, indices, calls).
func (c *Checker) inferExprTypeBestEffort(e Expr, localTypes map[string]TypeRef) (TypeRef, bool) {
	if e == nil {
		return TypeRef{}, false
	}
	if c.exprTypes != nil {
		if ty, ok := c.exprTypes[e]; ok && ty.Name != "" {
			return ty, true
		}
	}
	switch ex := e.(type) {
	case *FnLitExpr:
		return TypeRef{Name: "Func", Span: ex.Span}, true
	case *StructLitExpr:
		return TypeRef{Name: ex.TypeName, Span: ex.Span}, true
	case *IdentExpr:
		if ty, ok := localTypes[ex.Name]; ok {
			return ty, true
		}
	case *FieldExpr:
		if baseTy, ok := c.inferExprTypeBestEffort(ex.X, localTypes); ok {
			sn := baseTy.Name
			if sn == "Ref" {
				sn = baseTy.DType
			}
			if sd, ok2 := c.structs[sn]; ok2 {
				for _, fld := range sd.Fields {
					if fld.Name == ex.Field {
						return fld.Type, true
					}
				}
			}
		}
	case *IndexExpr:
		var baseTy TypeRef
		var ok bool
		if ex.BaseExpr != nil {
			baseTy, ok = c.inferExprTypeBestEffort(ex.BaseExpr, localTypes)
		} else {
			baseTy, ok = localTypes[ex.Base]
		}
		if ok {
			if baseTy.Name == "Slice" {
				return c.elemTypeFromKey(baseTy.DType, ex.Span), true
			}
			if baseTy.Name == "Map" {
				return c.mapValType(baseTy.DType, ex.Span), true
			}
		}
	case *CallExpr:
		if ex.Callee == "new" && len(ex.Args) == 1 {
			if argTy, ok := c.inferExprTypeBestEffort(ex.Args[0].Expr, localTypes); ok && argTy.Name != "" {
				return TypeRef{Name: "Ref", DType: argTy.Name, Span: ex.Span}, true
			}
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			return TypeRef{Name: "Slice", DType: strings.TrimPrefix(ex.Callee, "make_slice_"), Span: ex.Span}, true
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			return TypeRef{Name: "Map", DType: strings.TrimPrefix(ex.Callee, "make_map:"), Span: ex.Span}, true
		}
		if strings.HasPrefix(ex.Callee, "make_chan:") {
			return TypeRef{Name: "Chan", DType: strings.TrimPrefix(ex.Callee, "make_chan:"), Span: ex.Span}, true
		}
		if strings.HasPrefix(ex.Callee, "make_mutex:") {
			return TypeRef{Name: "Mutex", DType: strings.TrimPrefix(ex.Callee, "make_mutex:"), Span: ex.Span}, true
		}
		if c.resolvedCalls != nil {
			if rc, ok := c.resolvedCalls[ex]; ok && rc != nil {
				return rc.RetType, true
			}
		}
		if callee, ok := c.funcs[ex.Callee]; ok {
			return callee.RetType, true
		}
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			recv := ex.Callee[:dot]
			meth := ex.Callee[dot+1:]
			if rty, ok2 := localTypes[recv]; ok2 {
				if isCapType(rty.Name) {
					if spec, ok3 := capMethodLookup(rty.Name, meth, ex.Span); ok3 {
						return spec.ret, true
					}
				}
				if mfn := c.resolveMethodByRecvType(rty, meth); mfn != nil {
					return mfn.RetType, true
				}
			}
		}
	}
	return TypeRef{}, false
}

func (c *Checker) resolveMethodByRecvType(rty TypeRef, meth string) *FnDecl {
	target := rty.Name + "." + meth
	if rty.Name == "Ref" {
		target = "Ref_" + rty.DType + "." + meth
	}
	if mfn, ok := c.funcs[target]; ok {
		return mfn
	}
	if rty.Name == "Ref" {
		if mfn, ok := c.funcs[rty.DType+"."+meth]; ok {
			return mfn
		}
	}
	suffix := "." + target
	for fnName, cand := range c.funcs {
		if cand.Recv != nil && strings.HasSuffix(fnName, suffix) {
			return cand
		}
	}
	if rty.Name == "Ref" {
		suffix2 := "." + rty.DType + "." + meth
		for fnName, cand := range c.funcs {
			if cand.Recv != nil && strings.HasSuffix(fnName, suffix2) {
				return cand
			}
		}
	}
	return nil
}

func (c *Checker) collectLocalTypesBestEffort(fn *FnDecl) map[string]TypeRef {
	localTypes := map[string]TypeRef{}
	if fn.Recv != nil {
		localTypes[fn.Recv.Name] = fn.Recv.Type
	}
	for _, p := range fn.Params {
		localTypes[p.Name] = p.Type
	}
	var scanDecls func([]Stmt)
	scanDecls = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Type != nil {
					localTypes[s.Name] = *s.Type
				} else if ty, ok := c.inferExprTypeBestEffort(s.Init, localTypes); ok {
					localTypes[s.Name] = ty
				}
			case *MultiVarDeclStmt:
				if ce, ok := s.Init.(*CallExpr); ok {
					var rets []TypeRef
					if c.resolvedCalls != nil && c.resolvedCalls[ce] != nil {
						rets = c.resolvedCalls[ce].RetTypes
					} else if callee, ok2 := c.funcs[ce.Callee]; ok2 {
						rets = callee.RetTypes
					} else if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
						if rty, ok2 := localTypes[ce.Callee[:dot]]; ok2 {
							if mfn := c.resolveMethodByRecvType(rty, ce.Callee[dot+1:]); mfn != nil {
								rets = mfn.RetTypes
							}
						}
					} else if ce.Callee == "chan_recv" || ce.Callee == "chan_try_recv" || ce.Callee == "chan_recv_timeout" {
						if len(ce.Args) >= 1 {
							if chTy, ok2 := c.inferExprTypeBestEffort(ce.Args[0].Expr, localTypes); ok2 && chTy.Name == "Chan" {
								rets = []TypeRef{c.elemTypeFromKey(chTy.DType, ce.Span), {Name: "bool"}}
							}
						}
					}
					for i, nm := range s.Names {
						if i < len(rets) && nm != "_" {
							localTypes[nm] = rets[i]
						}
					}
				}
			case *WithStmt:
				if tty, ok := c.inferExprTypeBestEffort(s.Target, localTypes); ok {
					if tty.Name == "Mutex" && tty.DType != "" {
						localTypes[s.Name] = c.elemTypeFromKey(tty.DType, s.Span)
					} else if tty.Name == "Ref" && tty.DType != "" {
						localTypes[s.Name] = TypeRef{Name: tty.DType, Span: s.Span}
					} else {
						localTypes[s.Name] = tty
					}
				}
				scanDecls(s.Body)
			case *IfStmt:
				scanDecls(s.Then)
				scanDecls(s.Else)
			case *WhileStmt:
				scanDecls(s.Body)
			case *RegionStmt:
				scanDecls(s.Body)
			case *GhostBlockStmt:
				scanDecls(s.Body)
			case *MatchStmt:
				ety, hasEty := c.inferExprTypeBestEffort(s.Expr, localTypes)
				for _, arm := range s.Arms {
					if arm.Binding != "" && arm.Binding != "_" && hasEty {
						if ed, ok := c.enums[ety.Name]; ok {
							for _, v := range ed.Variants {
								if v.Name == arm.Variant && v.HasType {
									localTypes[arm.Binding] = v.Type
									break
								}
							}
						}
					}
					scanDecls(arm.Body)
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					scanDecls(sc.Body)
				}
			case *DeferStmt:
				scanDecls([]Stmt{s.Stmt})
			}
		}
	}
	scanDecls(fn.Body)
	return localTypes
}

// checkPureTransitive verifies that a @pure/@kernel function does not directly or transitively
// invoke any impure ambient builtin, extern "C" function, capability method, interface method,
// or indirect function value.
func (c *Checker) checkPureTransitive(root *FnDecl) *Diagnostic {
	visited := map[string]bool{}
	var walk func(fn *FnDecl, originSpan Span) *Diagnostic
	walk = func(fn *FnDecl, originSpan Span) *Diagnostic {
		if visited[fn.Name] {
			return nil
		}
		visited[fn.Name] = true
		if fn.Recv != nil && c.typeContainsCap(fn.Recv.Type, nil) {
			sp := fn.Recv.Span
			if fn != root && originSpan.Line > 0 {
				sp = originSpan
			}
			return &Diagnostic{
				ErrorCode:     "E106_IMPURE_EFFECT",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("@%s function %q cannot transitively call %q accepting capability type %q", root.Attr, root.Name, fn.Name, fn.Recv.Type.Name),
				SuggestedEdit: "remove the capability-bearing call or drop `@" + root.Attr + "`",
			}
		}
		for _, p := range fn.Params {
			if c.typeContainsCap(p.Type, nil) {
				sp := p.Span
				if fn != root && originSpan.Line > 0 {
					sp = originSpan
				}
				return &Diagnostic{
					ErrorCode:     "E106_IMPURE_EFFECT",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("@%s function %q cannot transitively call %q accepting capability type %q", root.Attr, root.Name, fn.Name, p.Type.Name),
					SuggestedEdit: "remove the capability-bearing call or drop `@" + root.Attr + "`",
				}
			}
		}
		localTypes := c.collectLocalTypesBestEffort(fn)

		var found *Diagnostic
		var checkBody func([]Stmt)
		checkBody = func(stmts []Stmt) {
			walkCalls(stmts, func(ce *CallExpr) {
				if found != nil {
					return
				}
				sp := ce.Span
				if fn != root && originSpan.Line > 0 {
					sp = originSpan
				}
				if resolved := c.resolvedCalls[ce]; resolved != nil {
					if resolved.ExternABI != "" {
						found = &Diagnostic{
							ErrorCode:     "E106_IMPURE_EFFECT",
							File:          c.file,
							Span:          sp,
							Message:       fmt.Sprintf("@%s function %q cannot call extern %q function %q", root.Attr, root.Name, resolved.ExternABI, resolved.Name),
							SuggestedEdit: "move FFI calls out of `@" + root.Attr + "` functions",
						}
						return
					}
					if d := walk(resolved, sp); d != nil {
						found = d
					}
					return
				}
				if callee, ok := c.funcs[ce.Callee]; ok {
					if callee.ExternABI != "" {
						found = &Diagnostic{
							ErrorCode:     "E106_IMPURE_EFFECT",
							File:          c.file,
							Span:          sp,
							Message:       fmt.Sprintf("@%s function %q cannot call extern %q function %q", root.Attr, root.Name, callee.ExternABI, callee.Name),
							SuggestedEdit: "move FFI calls out of `@" + root.Attr + "` functions",
						}
						return
					}
					if d := walk(callee, sp); d != nil {
						found = d
					}
					return
				}
				// Check dot-calls: enum constructors, capability methods, interface methods, and struct methods.
				// Fail closed if receiver or target method cannot be statically resolved to a pure function.
				if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
					recv := ce.Callee[:dot]
					meth := ce.Callee[dot+1:]
					if _, isEnum := c.enums[recv]; isEnum {
						return
					}
					if lastDot := strings.LastIndexByte(ce.Callee, '.'); lastDot > 0 {
						if _, isEnum := c.enums[ce.Callee[:lastDot]]; isEnum {
							return
						}
					}
					if rty, ok := localTypes[recv]; ok {
						if isCapType(rty.Name) {
							found = &Diagnostic{
								ErrorCode:     "E106_IMPURE_EFFECT",
								File:          c.file,
								Span:          sp,
								Message:       fmt.Sprintf("@%s function %q cannot invoke capability method %s.%s", root.Attr, root.Name, rty.Name, meth),
								SuggestedEdit: "remove the capability call or drop `@" + root.Attr + "`",
							}
							return
						}
						if _, isIface := c.ifaces[rty.Name]; isIface {
							found = &Diagnostic{
								ErrorCode:     "E106_IMPURE_EFFECT",
								File:          c.file,
								Span:          sp,
								Message:       fmt.Sprintf("@%s function %q cannot invoke interface method %s.%s (dynamic dispatch may perform side effects)", root.Attr, root.Name, rty.Name, meth),
								SuggestedEdit: "use a concrete pure function instead of an interface call inside `@" + root.Attr + "`",
							}
							return
						}
						if mfn := c.resolveMethodByRecvType(rty, meth); mfn != nil {
							if d := walk(mfn, sp); d != nil {
								found = d
							}
							return
						}
					}
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@%s function %q cannot invoke unresolved method call %q (purity cannot be verified)", root.Attr, root.Name, ce.Callee),
						SuggestedEdit: "call a statically known pure function or drop `@" + root.Attr + "`",
					}
					return
				}
				// Indirect function-value calls may capture capabilities or perform side effects.
				if vty, ok := localTypes[ce.Callee]; ok && vty.Name == "Func" {
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@%s function %q cannot invoke indirect function value %q", root.Attr, root.Name, ce.Callee),
						SuggestedEdit: "call a concrete pure function directly or drop `@" + root.Attr + "`",
					}
					return
				}
				if isImpureBuiltin(ce.Callee) {
					found = &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          sp,
						Message:       fmt.Sprintf("@%s function %q cannot perform side effect via %q", root.Attr, root.Name, ce.Callee),
						SuggestedEdit: "remove the side-effecting call or drop `@" + root.Attr + "` from the function signature",
					}
					return
				}
			})
		}
		checkBody(fn.Body)
		return found
	}
	return walk(root, root.Span)
}

func checkFile(f *File) *Diagnostic {
	return checkFileEx(f, strictCapsFlag || activeSandboxPolicy != nil || hasOSMain(f))
}

func checkFileEx(f *File, strictCaps bool) *Diagnostic {
	f.ExprTypes = make(map[Expr]TypeRef)
	f.ResolvedCalls = make(map[*CallExpr]*FnDecl)
	c := &Checker{
		file:          f.Path,
		structs:       make(map[string]*StructDecl),
		enums:         make(map[string]*EnumDecl),
		ifaces:        make(map[string]*InterfaceDecl),
		funcs:         make(map[string]*FnDecl),
		strictCaps:    strictCaps,
		exprTypes:     f.ExprTypes,
		resolvedCalls: f.ResolvedCalls,
	}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		c.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		c.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		c.ifaces[id.Name] = id
	}
	if err := c.checkRecursiveValueTypes(f); err != nil {
		return err
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		c.funcs[fn.Name] = fn
	}
	for _, sd := range f.Structs {
		for _, fld := range sd.Fields {
			if err := c.checkTypeRefContractPurity(fld.Type, "struct field type"); err != nil {
				return err
			}
		}
		for _, inv := range sd.Invariants {
			extra := map[string]TypeRef{}
			if inv.Binder != "" {
				extra[inv.Binder] = TypeRef{Name: sd.Name}
			}
			if err := c.checkContractExprPurity(inv.Expr, "struct invariant", extra); err != nil {
				return err
			}
		}
	}
	for _, id := range f.Interfaces {
		for _, m := range id.Methods {
			extra := map[string]TypeRef{"result": m.RetType}
			for _, p := range m.Params {
				extra[p.Name] = p.Type
				if err := c.checkTypeRefContractPurity(p.Type, "interface param type"); err != nil {
					return err
				}
			}
			if err := c.checkTypeRefContractPurity(m.RetType, "interface return type"); err != nil {
				return err
			}
			for _, ct := range m.Contracts {
				if err := c.checkContractExprPurity(ct.Expr, ct.Kind, extra); err != nil {
					return err
				}
			}
		}
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		if err := c.checkFn(fn); err != nil {
			return err
		}
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		if (fn.Attr == "pure" || fn.Attr == "kernel" || fn.Ghost) && !fn.Imported && fn.ExternABI == "" {
			kindLbl := "@" + fn.Attr
			if fn.Attr == "" {
				if fn.IsLemma {
					kindLbl = "lemma"
				} else {
					kindLbl = "ghost"
				}
			}
			for _, p := range fn.Params {
				if c.typeContainsCap(p.Type, nil) {
					return &Diagnostic{
						ErrorCode:     "E106_IMPURE_EFFECT",
						File:          c.file,
						Span:          p.Span,
						Message:       fmt.Sprintf("%s function %q cannot accept capability ticket %q", kindLbl, fn.Name, p.Type.Name),
						SuggestedEdit: "remove the capability parameter or drop `" + kindLbl + "`",
					}
				}
				if fn.Attr == "kernel" {
					okKernelParam := isIntType(p.Type.Name) || p.Type.Name == "f32" || p.Type.Name == "f64" || p.Type.Name == "bool" ||
						(p.Type.Name == "Slice" && (p.Type.DType == "f32" || p.Type.DType == "f64" || p.Type.DType == "u8" || isIntType(p.Type.DType)))
					if !okKernelParam {
						return &Diagnostic{
							ErrorCode:     "E108_KERNEL_UNSUPPORTED",
							File:          c.file,
							Span:          p.Span,
							Message:       fmt.Sprintf("@kernel function %q parameter %q has non-accelerator type %q", fn.Name, p.Name, p.Type.Name),
							SuggestedEdit: "use flat numeric scalars or slices ([]f32, []u8, []i64) in @kernel signatures",
						}
					}
				}
			}
			if err := c.checkPureTransitive(fn); err != nil {
				return err
			}
		}
	}
	if c.strictCaps {
		reachable := c.reachableImportedFuncs(f)
		for _, fn := range f.Funcs {
			if activeSandboxPolicy != nil && fn.ExternABI != "" {
				return &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          fn.Span,
					Message:       fmt.Sprintf("extern %q declaration %q is forbidden in sandbox mode", fn.ExternABI, fn.Name),
					SuggestedEdit: "remove extern FFI declarations from sandboxed code",
				}
			}
			if !fn.Imported || fn.ExternABI != "" || !reachable[fn.Name] {
				continue
			}
			localNames := collectFnLocalNames(fn)
			var found *Diagnostic
			walkCalls(fn.Body, func(ce *CallExpr) {
				if found != nil {
					return
				}
				if callee, ok := c.funcs[ce.Callee]; ok {
					if callee.ExternABI != "" {
						found = &Diagnostic{
							ErrorCode:     "E107_CAPABILITY_MISSING",
							File:          c.file,
							Span:          ce.Span,
							Message:       fmt.Sprintf("imported function %q calls extern %q function %q in strict capability mode", fn.Name, callee.ExternABI, callee.Name),
							SuggestedEdit: "remove ambient FFI calls from strict-capability packages",
						}
					}
					return
				}
				if strings.IndexByte(ce.Callee, '.') > 0 {
					return
				}
				if localNames[ce.Callee] {
					return
				}
				if isAmbientImpureBuiltin(ce.Callee) {
					ticket := capTicketForBuiltin(ce.Callee)
					found = &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_MISSING",
						File:          c.file,
						Span:          ce.Span,
						Message:       fmt.Sprintf("imported function %q calls ambient side-effect builtin %q without a %s capability ticket", fn.Name, ce.Callee, ticket),
						SuggestedEdit: fmt.Sprintf("update %q to accept a %s capability ticket instead of calling %q", fn.Name, ticket, ce.Callee),
					}
					return
				}
			})
			if found != nil {
				return found
			}
			impExtra := map[string]TypeRef{"result": fn.RetType}
			for _, p := range fn.Params {
				impExtra[p.Name] = p.Type
			}
			for _, ct := range fn.Contracts {
				if err := c.checkContractExprPurity(ct.Expr, "imported "+ct.Kind, impExtra); err != nil {
					return err
				}
			}
			// Under an active sandbox policy, also enforce capability method restrictions on imported packages
			// so a caller-supplied --dep-cert cannot smuggle denied capability calls past the sandbox.
			if activeSandboxPolicy != nil {
				if err := c.checkImportedSandboxCaps(fn); err != nil {
					return err
				}
			}
		}
	}
	if (f.Package == "" && c.funcs["main"] == nil) || (f.Package == "main" && len(f.Funcs) == 0) {
		return &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          Span{Line: 1, Col: 1},
			Message:       "missing entry point: `func main` is required",
			SuggestedEdit: "define `func main() i64` or declare a library package name",
		}
	}
	return nil
}

func (c *Checker) reachableImportedFuncs(f *File) map[string]bool {
	visited := make(map[string]bool)
	seenMeth := make(map[string]bool)
	var queue []*FnDecl
	enqueue := func(fn *FnDecl) {
		if fn == nil || visited[fn.Name] {
			return
		}
		visited[fn.Name] = true
		queue = append(queue, fn)
	}
	for _, fn := range f.Funcs {
		if !fn.Imported && fn.ExternABI == "" && len(fn.TypeParams) == 0 {
			enqueue(fn)
		}
	}
	enqueueMeth := func(meth string) {
		if meth == "" || seenMeth[meth] {
			return
		}
		seenMeth[meth] = true
		suffix := "." + meth
		for _, fn := range f.Funcs {
			if fn.Recv != nil && strings.HasSuffix(fn.Name, suffix) {
				enqueue(fn)
			}
		}
	}
	var walkStmts func([]Stmt)
	var walkExpr func(Expr)
	walkExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if fn, ok := c.funcs[ex.Name]; ok {
				enqueue(fn)
			}
		case *CallExpr:
			if fn, ok := c.funcs[ex.Callee]; ok {
				enqueue(fn)
			}
			if dot := strings.LastIndex(ex.Callee, "."); dot >= 0 {
				enqueueMeth(ex.Callee[dot+1:])
			}
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				walkExpr(ex.BaseExpr)
			}
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *FieldExpr:
			walkExpr(ex.X)
		case *SliceExpr:
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		case *FnLitExpr:
			walkStmts(ex.Body)
		}
	}
	walkStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				for _, r := range s.Rest {
					walkExpr(r)
				}
				walkExpr(s.Value)
			case *ReturnStmt:
				for _, v := range s.Values {
					walkExpr(v)
				}
				walkExpr(s.Value)
			case *ExprStmt:
				walkExpr(s.Expr)
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						walkExpr(v)
					}
					walkStmts(sc.Body)
				}
			case *WhileStmt:
				walkExpr(s.Cond)
				for _, inv := range s.Invariants {
					walkExpr(inv.Expr)
				}
				for _, dec := range s.Decreases {
					walkExpr(dec.Expr)
				}
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			case *WithStmt:
				walkExpr(s.Target)
				walkStmts(s.Body)
			}
		}
	}
	for len(queue) > 0 {
		fn := queue[0]
		queue = queue[1:]
		for _, ct := range fn.Contracts {
			walkExpr(ct.Expr)
		}
		walkStmts(fn.Body)
	}
	for _, sd := range f.Structs {
		for _, inv := range sd.Invariants {
			walkExpr(inv.Expr)
		}
	}
	return visited
}

func collectFnLocalNames(fn *FnDecl) map[string]bool {
	names := make(map[string]bool, len(fn.Params)+8)
	for _, p := range fn.Params {
		names[p.Name] = true
	}
	var walkExpr func(Expr)
	var walkStmts func([]Stmt)
	walkExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *CallExpr:
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *IndexExpr:
			walkExpr(ex.BaseExpr)
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *FieldExpr:
			walkExpr(ex.X)
		case *SliceExpr:
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		case *FnLitExpr:
			for _, p := range ex.Params {
				names[p.Name] = true
			}
			walkStmts(ex.Body)
		}
	}
	walkStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				names[s.Name] = true
				walkExpr(s.Init)
			case *ConstDeclStmt:
				for _, cd := range s.Decls {
					names[cd.Name] = true
					walkExpr(cd.Init)
				}
			case *MultiVarDeclStmt:
				for _, n := range s.Names {
					names[n] = true
				}
				walkExpr(s.Init)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				for _, r := range s.Rest {
					walkExpr(r)
				}
				walkExpr(s.Value)
			case *ReturnStmt:
				for _, v := range s.Values {
					walkExpr(v)
				}
				walkExpr(s.Value)
			case *ExprStmt:
				walkExpr(s.Expr)
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *WhileStmt:
				walkExpr(s.Cond)
				for _, inv := range s.Invariants {
					walkExpr(inv.Expr)
				}
				for _, dec := range s.Decreases {
					walkExpr(dec.Expr)
				}
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *WithStmt:
				names[s.Name] = true
				walkExpr(s.Target)
				walkStmts(s.Body)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					if arm.Binding != "" {
						names[arm.Binding] = true
					}
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						walkExpr(v)
					}
					walkStmts(sc.Body)
				}
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			}
		}
	}
	walkStmts(fn.Body)
	return names
}

func (c *Checker) checkImportedSandboxCaps(fn *FnDecl) *Diagnostic {
	localTypes := c.collectLocalTypesBestEffort(fn)
	var found *Diagnostic
	walkCalls(fn.Body, func(ce *CallExpr) {
		if found != nil {
			return
		}
		if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
			recv := ce.Callee[:dot]
			meth := ce.Callee[dot+1:]
			if rty, ok := localTypes[recv]; ok && isCapType(rty.Name) {
				if diag := activeSandboxPolicy.checkCapMethod(rty.Name, meth, c.file, ce.Span); diag != nil {
					found = diag
				}
			}
		}
	})
	return found
}

func fnHasClosure(stmts []Stmt) bool {
	found := false
	var walkExpr func(Expr)
	var walkStmts func([]Stmt)
	walkExpr = func(e Expr) {
		if e == nil || found {
			return
		}
		switch ex := e.(type) {
		case *FnLitExpr:
			found = true
		case *CallExpr:
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *FieldExpr:
			walkExpr(ex.X)
		case *IndexExpr:
			walkExpr(ex.BaseExpr)
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *SliceExpr:
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		}
	}
	walkStmts = func(ss []Stmt) {
		for _, st := range ss {
			if found {
				return
			}
			switch s := st.(type) {
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				walkExpr(s.Value)
			case *ReturnStmt:
				for _, v := range s.Values {
					walkExpr(v)
				}
				walkExpr(s.Value)
			case *ExprStmt:
				walkExpr(s.Expr)
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					walkStmts(sc.Body)
				}
			case *WhileStmt:
				walkExpr(s.Cond)
				for _, inv := range s.Invariants {
					walkExpr(inv.Expr)
				}
				for _, dec := range s.Decreases {
					walkExpr(dec.Expr)
				}
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *GhostBlockStmt:
				walkStmts(s.Body)
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			case *WithStmt:
				walkExpr(s.Target)
				walkStmts(s.Body)
			}
		}
	}
	walkStmts(stmts)
	return found
}

func (c *Checker) pushBlockDecls(initial map[string]Span) {
	m := make(map[string]Span, len(initial))
	for k, v := range initial {
		m[k] = v
	}
	c.blockDecls = append(c.blockDecls, m)
}

func (c *Checker) popBlockDecls() {
	if len(c.blockDecls) > 0 {
		c.blockDecls = c.blockDecls[:len(c.blockDecls)-1]
	}
}

func (c *Checker) declareInBlock(name string, sp Span) *Diagnostic {
	if name == "" || name == "_" || len(c.blockDecls) == 0 {
		return nil
	}
	cur := c.blockDecls[len(c.blockDecls)-1]
	if prev, dup := cur[name]; dup {
		return &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("duplicate variable declaration %q in the same block (previously declared at line %d)", name, prev.Line),
			SuggestedEdit: fmt.Sprintf("assign to %q with `=` instead of redeclaring it, or use a distinct name", name),
		}
	}
	cur[name] = sp
	return nil
}

func (c *Checker) checkScopedBlock(stmts []Stmt, initial map[string]Span) *Diagnostic {
	saved := make(map[string]*varInfo, len(c.vars))
	for k, v := range c.vars {
		saved[k] = v
	}
	c.pushBlockDecls(initial)
	var outErr *Diagnostic
	for _, b := range stmts {
		if err := c.checkStmt(b); err != nil {
			outErr = err
			break
		}
	}
	c.popBlockDecls()
	c.vars = saved
	return outErr
}

func (c *Checker) checkFn(fn *FnDecl) *Diagnostic {
	if fn.ExternABI != "" {
		return nil
	}
	if fn.Imported {
		if !fnHasClosure(fn.Body) {
			return nil
		}
		// Populate FnLitExpr.Captures for closures inside imported packages.
		prevStrict := c.strictCaps
		prevPol := activeSandboxPolicy
		c.strictCaps = false
		activeSandboxPolicy = nil
		c.cur = fn
		c.vars = make(map[string]*varInfo)
		c.blockDecls = nil
		for _, p := range fn.Params {
			sd := 1
			if p.Mode == ModeMut {
				sd = 0
			}
			mcd := 0
			if p.Type.Scoped && p.Mode != ModeMut {
				mcd = 1
			}
			c.vars[p.Name] = &varInfo{
				ty:              p.Type,
				mutable:         p.Mode == ModeMut,
				ghost:           fn.Ghost || p.Ghost,
				isMutParam:      p.Mode == ModeMut,
				isMutRefParam:   p.Mode == ModeMut && p.Type.Name == "Ref",
				scopeDepth:      sd,
				maxCaptureDepth: mcd,
			}
		}
		for _, st := range fn.Body {
			_ = c.checkStmt(st)
		}
		c.strictCaps = prevStrict
		activeSandboxPolicy = prevPol
		return nil
	}
	c.cur = fn
	c.vars = make(map[string]*varInfo)
	c.blockDecls = nil
	prevInGhost := c.inGhost
	c.inGhost = fn.Ghost
	defer func() { c.inGhost = prevInGhost }()
	paramDecls := make(map[string]Span, len(fn.Params))
	for _, p := range fn.Params {
		sd := 1
		if p.Mode == ModeMut {
			sd = 0
		}
		mcd := 0
		if p.Type.Scoped && p.Mode != ModeMut {
			mcd = 1
		}
		c.vars[p.Name] = &varInfo{
			ty:              p.Type,
			mutable:         p.Mode == ModeMut,
			ghost:           fn.Ghost || p.Ghost,
			isMutParam:      p.Mode == ModeMut,
			isMutRefParam:   p.Mode == ModeMut && p.Type.Name == "Ref",
			scopeDepth:      sd,
			maxCaptureDepth: mcd,
		}
		paramDecls[p.Name] = p.Span
	}
	c.pushBlockDecls(paramDecls)
	defer c.popBlockDecls()
	for _, p := range fn.Params {
		if err := c.checkTypeRefContractPurity(p.Type, "parameter type"); err != nil {
			return err
		}
	}
	if err := c.checkTypeRefContractPurity(fn.RetType, "return type"); err != nil {
		return err
	}
	for _, rt := range fn.RetTypes {
		if err := c.checkTypeRefContractPurity(rt, "return type"); err != nil {
			return err
		}
	}
	retExtra := map[string]TypeRef{"result": fn.RetType}
	for i, rt := range fn.RetTypes {
		retExtra[fmt.Sprintf("r%d", i)] = rt
	}
	for _, ct := range fn.Contracts {
		if err := c.checkContractExprPurity(ct.Expr, ct.Kind, retExtra); err != nil {
			return err
		}
		if err := c.checkContractClause(ct.Expr, retExtra); err != nil {
			return err
		}
	}
	for _, st := range fn.Body {
		if err := c.checkStmt(st); err != nil {
			return err
		}
	}
	if err := c.checkSecretFlow(fn); err != nil {
		return err
	}
	return nil
}

// idmapInContainer reports an IdMap used as a slice/map/channel element (unsupported).
func idmapInContainer(tr TypeRef) bool {
	switch tr.Name {
	case "Slice", "Map", "Chan", "Mutex":
		for _, part := range strings.Split(tr.DType, ":") {
			if part == "IdMap" {
				return true
			}
		}
	}
	for _, in := range tr.Inner {
		if in != nil && idmapInContainer(*in) {
			return true
		}
	}
	return false
}

func (c *Checker) idmapContainerErr(tr TypeRef) *Diagnostic {
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: tr.Span,
		Message:       fmt.Sprintf("IdMap cannot be an element of %s", formatTypeRefShort(tr)),
		SuggestedEdit: "wrap the IdMap in a struct field or keep it in a variable"}
}

func (c *Checker) checkTypeRefContractPurity(tr TypeRef, where string) *Diagnostic {
	if idmapInContainer(tr) {
		return c.idmapContainerErr(tr)
	}
	if tr.ResourceInv != nil {
		extra := map[string]TypeRef{}
		if tr.ResourceInv.Binder != "" && tr.DType != "" {
			extra[tr.ResourceInv.Binder] = TypeRef{Name: tr.DType}
		}
		if err := c.checkContractExprPurity(tr.ResourceInv.Expr, where+" invariant", extra); err != nil {
			return err
		}
	}
	if len(tr.FnContracts) > 0 {
		extra := map[string]TypeRef{}
		for i, pn := range tr.FnParamNames {
			if i < len(tr.FnParams) && pn != "" {
				extra[pn] = tr.FnParams[i]
			}
		}
		if tr.FnRet != nil {
			extra["result"] = *tr.FnRet
		}
		for _, ct := range tr.FnContracts {
			if err := c.checkContractExprPurity(ct.Expr, where+" "+ct.Kind, extra); err != nil {
				return err
			}
		}
	}
	for _, fp := range tr.FnParams {
		if err := c.checkTypeRefContractPurity(fp, where); err != nil {
			return err
		}
	}
	if tr.FnRet != nil {
		if err := c.checkTypeRefContractPurity(*tr.FnRet, where); err != nil {
			return err
		}
	}
	for _, inner := range tr.Inner {
		if inner != nil {
			if err := c.checkTypeRefContractPurity(*inner, where); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkContractExprPurity ensures specification/contract expressions (`requires`, `ensures`,
// `invariant`, `decreases`, `proof_assert`) never invoke ambient side-effect builtins,
// `extern "C"`, capability methods, interface methods, indirect closures, or impure user functions.
func (c *Checker) checkContractExprPurity(e Expr, where string, extraTypes map[string]TypeRef) *Diagnostic {
	if e == nil {
		return nil
	}
	var found *Diagnostic
	deny := func(sp Span, msg string) {
		if found != nil {
			return
		}
		code := "E106_IMPURE_EFFECT"
		if activeSandboxPolicy != nil {
			code = "E108_SANDBOX_CAP_DENIED"
		} else if c.strictCaps {
			code = "E107_CAPABILITY_MISSING"
		}
		found = &Diagnostic{
			ErrorCode:     code,
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("%s contract cannot invoke side-effecting/impure %s", where, msg),
			SuggestedEdit: "keep contract expressions pure and free of I/O, filesystem, network, clock, or FFI calls",
		}
	}
	lookupVarType := func(name string) (TypeRef, bool) {
		if c.vars != nil {
			if vi, ok := c.vars[name]; ok {
				return vi.ty, true
			}
		}
		if extraTypes != nil {
			if ty, ok := extraTypes[name]; ok {
				return ty, true
			}
		}
		return TypeRef{}, false
	}
	var walk func(Expr)
	walk = func(ex Expr) {
		if ex == nil || found != nil {
			return
		}
		switch x := ex.(type) {
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *UnaryExpr:
			walk(x.X)
		case *IndexExpr:
			walk(x.BaseExpr)
			walk(x.Index)
			for _, r := range x.Rest {
				walk(r)
			}
		case *FieldExpr:
			walk(x.X)
		case *SliceExpr:
			walk(x.Lo)
			walk(x.Hi)
		case *StructLitExpr:
			for _, fld := range x.Fields {
				walk(fld.Value)
			}
		case *QuantExpr:
			walk(x.Collection)
			walk(x.Where)
			walk(x.Body)
		case *FnLitExpr:
			deny(x.Span, "closure literal")
		case *CallExpr:
			for _, a := range x.Args {
				walk(a.Expr)
			}
			if found != nil {
				return
			}
			if x.Callee == "old" || x.Callee == "ite" {
				return
			}
			if callee, ok := c.funcs[x.Callee]; ok {
				if callee.ExternABI != "" {
					deny(x.Span, fmt.Sprintf("extern %q function %q", callee.ExternABI, callee.Name))
					return
				}
				if d := c.checkPureTransitive(callee); d != nil {
					deny(x.Span, fmt.Sprintf("function %q (%s)", callee.Name, d.Message))
					return
				}
				return
			}
			if dot := strings.IndexByte(x.Callee, '.'); dot > 0 {
				recv := x.Callee[:dot]
				meth := x.Callee[dot+1:]
				if _, isEnum := c.enums[recv]; isEnum {
					return
				}
				if lastDot := strings.LastIndexByte(x.Callee, '.'); lastDot > 0 {
					if _, isEnum := c.enums[x.Callee[:lastDot]]; isEnum {
						return
					}
				}
				if rty, ok := lookupVarType(recv); ok {
					if isCapType(rty.Name) {
						deny(x.Span, fmt.Sprintf("capability method %s.%s", rty.Name, meth))
						return
					}
					if _, isIface := c.ifaces[rty.Name]; isIface {
						deny(x.Span, fmt.Sprintf("interface method %s.%s", rty.Name, meth))
						return
					}
					target := rty.Name + "." + meth
					if rty.Name == "Ref" {
						target = "Ref_" + rty.DType + "." + meth
					}
					mfn, ok2 := c.funcs[target]
					if !ok2 && rty.Name == "Ref" {
						mfn, ok2 = c.funcs[rty.DType+"."+meth]
					}
					if !ok2 {
						suffix := "." + target
						for fnName, cand := range c.funcs {
							if cand.Recv != nil && strings.HasSuffix(fnName, suffix) {
								mfn = cand
								ok2 = true
								break
							}
						}
					}
					if ok2 {
						if mfn.ExternABI != "" {
							deny(x.Span, fmt.Sprintf("extern %q method %s", mfn.ExternABI, target))
							return
						}
						if d := c.checkPureTransitive(mfn); d != nil {
							deny(x.Span, fmt.Sprintf("method %s (%s)", target, d.Message))
							return
						}
						return
					}
				}
				deny(x.Span, fmt.Sprintf("unresolved/impure call %q", x.Callee))
				return
			}
			if vty, ok := lookupVarType(x.Callee); ok && vty.Name == "Func" {
				deny(x.Span, fmt.Sprintf("indirect function value %q", x.Callee))
				return
			}
			if isImpureBuiltin(x.Callee) || isAmbientImpureBuiltin(x.Callee) {
				deny(x.Span, fmt.Sprintf("builtin %q", x.Callee))
				return
			}
		}
	}
	walk(e)
	return found
}

// checkNoGhostInExpr enforces strict ghost non-interference: non-ghost runtime expressions
// must not read any ghost variable/parameter or call any ghost/lemma function.
func (c *Checker) checkNoGhostInExpr(e Expr, where string) *Diagnostic {
	if e == nil || c.inGhost || c.inSpecExpr {
		return nil
	}
	var found *Diagnostic
	var walk func(Expr)
	walk = func(ex Expr) {
		if ex == nil || found != nil {
			return
		}
		switch x := ex.(type) {
		case *IdentExpr:
			if vi, ok := c.vars[x.Name]; ok && vi.ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost variable %q cannot be used in %s", x.Name, where),
					SuggestedEdit: "restrict ghost variables to `ghost { ... }`, `ghost var`, `lemma`, `proof_assert`, or specifications",
				}
			}
		case *UnaryExpr:
			walk(x.X)
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *FieldExpr:
			walk(x.X)
		case *IndexExpr:
			if x.BaseExpr != nil {
				walk(x.BaseExpr)
			} else if vi, ok := c.vars[x.Base]; ok && vi.ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost variable %q cannot be indexed in %s", x.Base, where),
					SuggestedEdit: "move ghost reads into `ghost { ... }` or specifications",
				}
				return
			}
			walk(x.Index)
			for _, r := range x.Rest {
				walk(r)
			}
		case *SliceExpr:
			if vi, ok := c.vars[x.Base]; ok && vi.ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost variable %q cannot be sliced in %s", x.Base, where),
					SuggestedEdit: "move ghost reads into `ghost { ... }` or specifications",
				}
				return
			}
			walk(x.Lo)
			walk(x.Hi)
		case *StructLitExpr:
			for _, f := range x.Fields {
				walk(f.Value)
			}
		case *CallExpr:
			if x.Callee == "proof_assert" || x.Callee == "unfold" || x.Callee == "fold" {
				return
			}
			if callee, ok := c.funcs[x.Callee]; ok && callee.Ghost {
				found = &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          x.Span,
					Message:       fmt.Sprintf("ghost/lemma function %q cannot be called inside %s", callee.Name, where),
					SuggestedEdit: "call lemmas as standalone proof statements or inside `ghost { ... }` / contracts",
				}
				return
			}
			callee := c.funcs[x.Callee]
			for i, a := range x.Args {
				if callee != nil && i < len(callee.Params) && callee.Params[i].Ghost {
					continue
				}
				walk(a.Expr)
			}
		}
	}
	walk(e)
	return found
}

func (c *Checker) findMethod(structName, methName string) *FnDecl {
	if fn, ok := c.funcs[structName+"."+methName]; ok {
		return fn
	}
	if fn, ok := c.funcs["Ref_"+structName+"."+methName]; ok {
		return fn
	}
	return nil
}

func typeRefExactEqual(a, b TypeRef) bool {
	if a.Name != b.Name || a.DType != b.DType {
		return false
	}
	if a.Name == "Func" {
		if a.Scoped != b.Scoped || len(a.FnParams) != len(b.FnParams) {
			return false
		}
		for i := range a.FnParams {
			if !typeRefExactEqual(a.FnParams[i], b.FnParams[i]) {
				return false
			}
		}
		if (a.FnRet == nil) != (b.FnRet == nil) {
			return false
		}
		if a.FnRet != nil && !typeRefExactEqual(*a.FnRet, *b.FnRet) {
			return false
		}
	}
	return true
}

func formatTypeRefShort(t TypeRef) string {
	if t.Name == "" {
		return "void"
	}
	if t.DType != "" {
		switch t.Name {
		case "Slice":
			return "[]" + t.DType
		case "Map":
			return "Map[" + strings.ReplaceAll(t.DType, ":", ", ") + "]"
		default:
			return t.Name + "[" + t.DType + "]"
		}
	}
	return t.Name
}

// checkAssignType rejects incompatible type assignments that would cause C type confusion
// (e.g., assigning i64 to Map[K,V]/Slice/str/struct/enum/Func/Chan/Mutex/Ref, or mismatched container types).
func (c *Checker) checkAssignType(got, want TypeRef, sp Span, where string) *Diagnostic {
	if got.Name == "" || want.Name == "" {
		return nil
	}
	if got.Name == "nil" {
		switch want.Name {
		case "Ref", "Slice", "Map", "Chan", "Mutex", "Func":
			return nil
		}
		if _, isIface := c.ifaces[want.Name]; isIface {
			return nil
		}
		return &Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      c.file,
			Span:      sp,
			Message:   fmt.Sprintf("type mismatch in %s: cannot assign nil to non-nullable type %s", where, formatTypeRefShort(want)),
		}
	}
	if _, isIface := c.ifaces[want.Name]; isIface {
		return nil
	}
	mismatch := func(hint string) *Diagnostic {
		return &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("type mismatch in %s: cannot assign %s to %s", where, formatTypeRefShort(got), formatTypeRefShort(want)),
			SuggestedEdit: hint,
		}
	}
	switch want.Name {
	case "Chan", "Mutex":
		if got.Name != want.Name || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch(fmt.Sprintf("construct a typed handle with `make(%s, ...)` instead of an untyped handle", formatTypeRefShort(want)))
		}
	case "Ref":
		if got.Name != "Ref" || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch("")
		}
	case "Map", "Slice":
		if got.Name != want.Name || (want.DType != "" && got.DType != "" && got.DType != want.DType) {
			return mismatch("")
		}
	case "str", "Func", "IdMap":
		if got.Name != want.Name {
			return mismatch("")
		}
	case "bool":
		if got.Name != "bool" && !isIntType(got.Name) {
			return mismatch("")
		}
	default:
		if isIntType(want.Name) || want.Name == "f32" || want.Name == "f64" {
			if !isIntType(got.Name) && got.Name != "f32" && got.Name != "f64" && got.Name != "bool" {
				return mismatch("")
			}
			return nil
		}
		if isCapType(want.Name) || c.structs[want.Name] != nil || c.enums[want.Name] != nil {
			if got.Name != want.Name {
				return mismatch("")
			}
		}
	}
	return nil
}

func (c *Checker) checkIfaceSatisfied(concrete TypeRef, ifaceName string, sp Span) *Diagnostic {
	id, ok := c.ifaces[ifaceName]
	if !ok {
		return nil
	}
	if concrete.Name == ifaceName || concrete.Name == "nil" {
		return nil
	}
	sn := concrete.Name
	if concrete.Name == "Ref" {
		sn = concrete.DType
	}
	for _, m := range id.Methods {
		mfn := c.findMethod(sn, m.Name)
		if mfn == nil || len(mfn.Params)-1 != len(m.Params) {
			return &Diagnostic{
				ErrorCode:     "E209_MISSING_METHOD",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q does not implement interface %q: missing method %q", sn, ifaceName, m.Name),
				SuggestedEdit: fmt.Sprintf("implement `func (x %s) %s(...)`", sn, m.Name),
			}
		}
		for i, mp := range m.Params {
			cp := mfn.Params[i+1]
			if cp.Mode != mp.Mode || !typeRefExactEqual(cp.Type, mp.Type) {
				return &Diagnostic{
					ErrorCode:     "E200_TYPE_ERROR",
					File:          c.file,
					Span:          sp,
					Message:       fmt.Sprintf("type %q method %q does not match interface %q: parameter %d expects %s, got %s", sn, m.Name, ifaceName, i+1, formatTypeRefShort(mp.Type), formatTypeRefShort(cp.Type)),
					SuggestedEdit: fmt.Sprintf("change parameter %d of `%s.%s` to `%s`", i+1, sn, m.Name, formatTypeRefShort(mp.Type)),
				}
			}
		}
		if !typeRefExactEqual(mfn.RetType, m.RetType) || len(mfn.RetTypes) != len(m.RetTypes) {
			return &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("type %q method %q does not match interface %q: return type expects %s, got %s", sn, m.Name, ifaceName, formatTypeRefShort(m.RetType), formatTypeRefShort(mfn.RetType)),
				SuggestedEdit: fmt.Sprintf("change return type of `%s.%s` to `%s`", sn, m.Name, formatTypeRefShort(m.RetType)),
			}
		}
		for i := range m.RetTypes {
			if !typeRefExactEqual(mfn.RetTypes[i], m.RetTypes[i]) {
				return &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      sp,
					Message:   fmt.Sprintf("type %q method %q does not match interface %q: return value %d expects %s, got %s", sn, m.Name, ifaceName, i+1, formatTypeRefShort(m.RetTypes[i]), formatTypeRefShort(mfn.RetTypes[i])),
				}
			}
		}
	}
	return nil
}

// refAddrDiag refuses an operation that would expose a Ref's heap address,
// which differs per run and must never reach consensus.
func (c *Checker) refAddrDiag(sp Span, what string) *Diagnostic {
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message:       what + ": a Ref[T] heap address differs per run (only == and != on Refs are allowed)",
		SuggestedEdit: "compare with == / != (or is_nil); use an IdMap or an explicit id field for identity keys"}
}

// checkRefBuiltinArgs fails closed: a builtin may take a Ref[T] argument only
// where the slot holds a heap reference, never a number, bool or str.
func (c *Checker) checkRefBuiltinArgs(callee string, args []CallArg, argTypes []TypeRef) *Diagnostic {
	scalarSlot := func(t TypeRef) bool {
		return isIntType(t.Name) || t.Name == "f32" || t.Name == "f64" || t.Name == "bool" || t.Name == "str"
	}
	for i, at := range argTypes {
		if at.Name != "Ref" {
			continue
		}
		ok := false
		switch callee {
		case "is_nil", "thread_spawn", "chan_send", "chan_try_send", "mutex_set", "assert", "proof_assert",
			"old", "ite", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "unfold", "fold", "declassify":
			ok = true
		case "idmap_put", "idmap_get":
			ok = i == 1
		case "push", "append":
			ok = i == 1 && len(argTypes) > 0 && argTypes[0].Name == "Slice" &&
				!scalarSlot(c.elemTypeFromKey(argTypes[0].DType, at.Span))
		case "map_set", "map_get", "map_has", "map_del":
			if i >= 1 && i <= 2 && len(argTypes) > 0 && argTypes[0].Name == "Map" {
				kv := strings.SplitN(argTypes[0].DType, ":", 2)
				if i == 1 {
					ok = !scalarSlot(c.elemTypeFromKey(kv[0], at.Span))
				} else {
					ok = callee == "map_set" && !scalarSlot(c.mapValType(argTypes[0].DType, at.Span))
				}
			}
		}
		if !ok {
			return c.refAddrDiag(args[i].Span, fmt.Sprintf("cannot pass Ref[T] to %s", callee))
		}
	}
	return c.checkBuiltinSlots(callee, args, argTypes)
}

// isNumSlotType: an integer or float type (unknown "" is left to later checks).
func isNumSlotType(t TypeRef) bool {
	return t.Name == "" || isIntType(t.Name) || t.Name == "f32" || t.Name == "f64"
}

// checkOperandTypes: arithmetic, bitwise and ordering take numbers only;
// `+` also joins two str, and `&`/`|`/`^` also combine two bool.
func (c *Checker) checkOperandTypes(op string, lt, rt TypeRef, sp Span) *Diagnostic {
	switch op {
	case "==", "!=":
		return c.checkEqTypes(op, lt, rt, sp)
	case "+", "-", "*", "/", "%", "&", "|", "^", "<<", ">>", "<", "<=", ">", ">=":
	default:
		return nil
	}
	if d := c.specUnknownOperand(op, lt, rt, sp); d != nil {
		return d
	}
	if isNumSlotType(lt) && isNumSlotType(rt) {
		return nil
	}
	if op == "+" && lt.Name == "str" && rt.Name == "str" {
		return nil
	}
	if (op == "&" || op == "|" || op == "^") && lt.Name == "bool" && rt.Name == "bool" {
		return nil
	}
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message: fmt.Sprintf("operator %s needs number operands, got %s and %s", op, formatTypeRefShort(lt), formatTypeRefShort(rt))}
}

// checkEqTypes: == / != need operands of one type, two numbers/bools, or a nil side;
// otherwise a handle could be compared with an integer and reveal its address.
func (c *Checker) checkEqTypes(op string, lt, rt TypeRef, sp Span) *Diagnostic {
	if d := c.specUnknownOperand(op, lt, rt, sp); d != nil {
		return d
	}
	if lt.Name == "" || rt.Name == "" || lt.Name == "nil" || rt.Name == "nil" {
		return nil
	}
	// bool vs number stays legal (as before T9): a bool is never an address.
	if (isNumSlotType(lt) || lt.Name == "bool") && (isNumSlotType(rt) || rt.Name == "bool") {
		return nil
	}
	if lt.Name == rt.Name && (lt.DType == rt.DType || lt.DType == "" || rt.DType == "") {
		return nil
	}
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message: fmt.Sprintf("operator %s needs operands of one type (or two numbers or bools, or nil), got %s and %s", op, formatTypeRefShort(lt), formatTypeRefShort(rt))}
}

// specUnknownOperand: in a contract clause an operand of unknown type is
// refused rather than skipped (it could be a handle's address).
func (c *Checker) specUnknownOperand(op string, lt, rt TypeRef, sp Span) *Diagnostic {
	if !c.inSpecExpr || (lt.Name != "" && rt.Name != "") {
		return nil
	}
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message: fmt.Sprintf("operator %s in a contract clause has an operand of unknown type", op)}
}

// checkContractClause type-checks a requires/ensures clause with the same
// expression checker as the body, with `result` / `rN` bound to the results.
func (c *Checker) checkContractClause(e Expr, extra map[string]TypeRef) *Diagnostic {
	added := []string{}
	for n, t := range extra {
		if _, ok := c.vars[n]; !ok && t.Name != "" {
			c.vars[n] = &varInfo{ty: t, ghost: true}
			added = append(added, n)
		}
	}
	prevSpec := c.inSpecExpr
	c.inSpecExpr = true
	_, err := c.checkExpr(e)
	c.inSpecExpr = prevSpec
	for _, n := range added {
		delete(c.vars, n)
	}
	return err
}

// builtinSlotSigs declares each builtin's argument slots: 'n' number, 's' str,
// 'c' Chan[T] or legacy number handle, 'x' checked elsewhere (element/key/value/handle slots, polymorphic args).
var builtinSlotSigs = map[string]string{
	"rsqrt": "n", "sqrt": "n", "exp": "n", "log": "n", "cos": "n", "sin": "n", "pow": "nn",
	"f32_to_bits": "n", "f32_from_bits": "n", "f64_to_bits": "n", "f64_from_bits": "n",
	"f64_to_str": "n", "f64_is_nan": "n", "f64_is_inf": "n", "f64_inf": "n",
	"wrap_add": "nn", "wrap_sub": "nn", "wrap_mul": "nn",
	"i64_to_str": "n", "print_i64": "n", "print_f32": "n", "print_f64": "n", "print_byte": "n",
	"print_str": "s", "args_get": "n", "sleep_ms": "n",
	"str_to_f64": "s", "str_to_i64": "s", "str_to_bytes": "s", "str_eq": "ss", "str_cmp": "ss",
	"str_concat": "ss", "str_find": "ss", "str_slice": "snn", "str_byte": "sn",
	"tcp_listen": "n", "tcp_port": "n", "tcp_accept": "n", "tcp_close": "n", "tcp_read": "nn",
	"tcp_write": "nx", "tcp_connect": "xn", "tcp_set_timeout": "nn", "tcp_accept_timeout": "nn",
	"mutex_lock": "n", "mutex_unlock": "n", "mutex_free": "n",
	"chan_new": "n", "chan_send_str": "nx", "chan_recv_str": "n", "chan_close": "c", "chan_free": "n",
	"chan_recv_timeout": "xn", "chan_select": "n", "thread_join": "n",
	"file_open": "xn", "file_pread": "nnn", "file_pwrite": "nnx", "file_read_bytes": "xnn",
	"file_fsync": "n", "file_size": "n", "file_close": "n", "csprng_bytes": "n",
	"idmap_put": "xxn",
}

// isKnownBuiltin: a name some backend accepts as a builtin. Any other callee not
// in c.funcs is unresolved (e.g. a sibling-file function in a one-file check).
func isKnownBuiltin(name string) bool {
	if strings.HasPrefix(name, "make_") || isPureBuiltin(name) || isObjectCapBuiltin(name) || otherBuiltins[name] {
		return true
	}
	_, ok := builtinSlotSigs[name]
	return ok
}

var otherBuiltins = map[string]bool{
	"args_len": true, "cap": true, "dir_list": true, "dir_mkdir_all": true, "env_get": true, "env_has": true,
	"file_append_line": true, "file_exists": true, "file_len": true, "file_read_text": true, "file_remove": true, "file_rename": true,
	"flush_stdout": true, "make": true, "mutex_new": true, "sig_shutdown_requested": true, "sig_trap_shutdown": true, "str_len": true,
	"thread_spawn": true, "time_ms": true, "view": true, "waitgroup_new": true,
}

// checkIntIndex requires an integer index or length (never an address).
func (c *Checker) checkIntIndex(ty TypeRef, sp Span, what string) *Diagnostic {
	if ty.Name == "" || isIntType(ty.Name) {
		return nil
	}
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message: fmt.Sprintf("%s must be an integer, got %s", what, formatTypeRefShort(ty))}
}

// checkBuiltinSlots: number conversions take numbers only, and values flowing
// into a builtin's typed slot (length, element, key, value) must be assignable.
func (c *Checker) checkBuiltinSlots(callee string, args []CallArg, argTypes []TypeRef) *Diagnostic {
	if sig, ok := builtinSlotSigs[callee]; ok {
		for i, at := range argTypes {
			if i >= len(sig) {
				break
			}
			var bad bool
			var want string
			switch sig[i] {
			case 'n':
				bad, want = !isNumSlotType(at), "a number"
			case 's':
				bad, want = at.Name != "" && at.Name != "str", "str"
			case 'c':
				bad, want = !isNumSlotType(at) && at.Name != "Chan", "a channel"
			}
			if bad {
				return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
					Message: fmt.Sprintf("argument %d of %s must be %s, got %s", i+1, callee, want, formatTypeRefShort(at))}
			}
		}
	}
	switch callee {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
		for i, at := range argTypes {
			if at.Name != "" && !isIntType(at.Name) && at.Name != "f32" && at.Name != "f64" && at.Name != "bool" {
				return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
					Message: fmt.Sprintf("cannot convert %s to %s: only numbers and bool convert (a heap value's address differs per run)", formatTypeRefShort(at), callee)}
			}
		}
	case "chan_send", "chan_try_send", "mutex_set":
		if len(argTypes) == 2 && (argTypes[0].Name == "Chan" || argTypes[0].Name == "Mutex") {
			return c.checkAssignType(argTypes[1], c.elemTypeFromKey(argTypes[0].DType, args[1].Span), args[1].Span, callee+" value")
		}
	case "push", "append":
		if len(argTypes) == 2 && argTypes[0].Name == "Slice" {
			return c.checkAssignType(argTypes[1], c.elemTypeFromKey(argTypes[0].DType, args[1].Span), args[1].Span, callee+" element")
		}
	case "map_set", "map_get", "map_has", "map_del":
		if len(argTypes) >= 2 && argTypes[0].Name == "Map" {
			kv := strings.SplitN(argTypes[0].DType, ":", 2)
			if err := c.checkAssignType(argTypes[1], c.elemTypeFromKey(kv[0], args[1].Span), args[1].Span, callee+" key"); err != nil {
				return err
			}
			if callee == "map_set" && len(argTypes) == 3 {
				return c.checkAssignType(argTypes[2], c.mapValType(argTypes[0].DType, args[2].Span), args[2].Span, "map_set value")
			}
		}
	}
	return nil
}

// checkBuiltinMutTarget: a builtin that mutates its first argument needs a
// place (variable, field or element); a temporary may share its buffer (§5.2).
func (c *Checker) checkBuiltinMutTarget(callee string, args []CallArg) *Diagnostic {
	switch callee {
	case "push", "map_set", "map_del":
	default:
		return nil
	}
	if len(args) == 0 || c.isMutPlace(args[0].Expr) {
		return nil
	}
	return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[0].Span,
		Message:       fmt.Sprintf("%s needs a mutable variable, field or element, not a temporary value", callee),
		SuggestedEdit: "bind the value to a `var` first, mutate it, and use that variable"}
}

// isMutPlace: a variable, or a field/element path rooted at one or passing
// through a Ref[T] (a heap object is shared on purpose, so its field is a place).
func (c *Checker) isMutPlace(e Expr) bool {
	for {
		switch x := e.(type) {
		case *IdentExpr:
			return true
		case *FieldExpr:
			if ty, ok := c.inferExprTypeBestEffort(x.X, nil); ok && ty.Name == "Ref" {
				return true
			}
			e = x.X
		case *IndexExpr:
			if x.BaseExpr == nil {
				return x.Base != ""
			}
			e = x.BaseExpr
		default:
			return false
		}
	}
}

func rootIdent(e Expr) *IdentExpr {
	for {
		switch x := e.(type) {
		case *IdentExpr:
			return x
		case *FieldExpr:
			e = x.X
		case *IndexExpr:
			if x.BaseExpr != nil {
				e = x.BaseExpr
			} else if x.Base != "" {
				return &IdentExpr{Name: x.Base, Span: x.Span}
			} else {
				return nil
			}
		default:
			return nil
		}
	}
}

func (c *Checker) checkNotScopedEscape(ty TypeRef, sp Span, where string) *Diagnostic {
	if ty.Scoped {
		return &Diagnostic{
			ErrorCode:     "E105_SCOPED_ESCAPE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("scoped function value cannot escape via %s", where),
			SuggestedEdit: "use a non-capturing/read-only `func(...)` or keep the callback within its call frame",
		}
	}
	if ty.Name == "Func" && ty.NonSend {
		return &Diagnostic{
			ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("closure capturing non-thread-safe state (such as Ref[T]) cannot escape via %s", where),
			SuggestedEdit: "keep closures capturing `Ref[T]` local (or pass to `scoped func`), or use `Mutex[T]`/`Chan[T]` for Send closures",
		}
	}
	return nil
}

func (c *Checker) elemTypeFromKey(key string, sp Span) TypeRef {
	if strings.HasPrefix(key, "Ref:") {
		return TypeRef{Name: "Ref", DType: strings.TrimPrefix(key, "Ref:"), Span: sp}
	}
	if strings.HasPrefix(key, "Slice:") {
		return TypeRef{Name: "Slice", DType: strings.TrimPrefix(key, "Slice:"), Span: sp}
	}
	if strings.HasPrefix(key, "Map:") {
		return TypeRef{Name: "Map", DType: strings.TrimPrefix(key, "Map:"), Span: sp}
	}
	if strings.HasPrefix(key, "Chan:") {
		return TypeRef{Name: "Chan", DType: strings.TrimPrefix(key, "Chan:"), Span: sp}
	}
	if strings.HasPrefix(key, "Mutex:") {
		return TypeRef{Name: "Mutex", DType: strings.TrimPrefix(key, "Mutex:"), Span: sp}
	}
	return TypeRef{Name: key, Span: sp}
}

func (c *Checker) mapValType(mapDType string, sp Span) TypeRef {
	colon := strings.IndexByte(mapDType, ':')
	if colon < 0 {
		return TypeRef{Name: "i64", Span: sp}
	}
	return c.elemTypeFromKey(mapDType[colon+1:], sp)
}

func (c *Checker) builtinMultiRetTypes(ce *CallExpr) ([]TypeRef, bool) {
	switch ce.Callee {
	case "idmap_get":
		return []TypeRef{{Name: "i64", Span: ce.Span}, {Name: "bool", Span: ce.Span}}, true
	case "chan_recv", "chan_try_recv", "chan_recv_timeout":
		if len(ce.Args) >= 1 {
			if chTy, err := c.checkExpr(ce.Args[0].Expr); err == nil && chTy.Name == "Chan" {
				return []TypeRef{c.elemTypeFromKey(chTy.DType, ce.Span), {Name: "bool", Span: ce.Span}}, true
			}
		}
	}
	return nil, false
}

func (c *Checker) collectClosureCaptures(fl *FnLitExpr, outer map[string]*varInfo) []CaptureInfo {
	local := map[string]bool{}
	for _, p := range fl.Params {
		local[p.Name] = true
	}
	used := map[string]bool{}
	mutated := map[string]bool{}

	var scanExpr func(e Expr)
	var scanStmts func(stmts []Stmt)
	scanExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			if !local[ex.Name] {
				if _, ok := outer[ex.Name]; ok {
					used[ex.Name] = true
				}
			}
		case *BinaryExpr:
			scanExpr(ex.Left)
			scanExpr(ex.Right)
		case *UnaryExpr:
			scanExpr(ex.X)
		case *FieldExpr:
			scanExpr(ex.X)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				scanExpr(ex.BaseExpr)
			} else if ex.Base != "" && !local[ex.Base] {
				if _, ok := outer[ex.Base]; ok {
					used[ex.Base] = true
				}
			}
			scanExpr(ex.Index)
			for _, r := range ex.Rest {
				scanExpr(r)
			}
		case *SliceExpr:
			if ex.Base != "" && !local[ex.Base] {
				if _, ok := outer[ex.Base]; ok {
					used[ex.Base] = true
				}
			}
			scanExpr(ex.Lo)
			scanExpr(ex.Hi)
		case *StructLitExpr:
			for _, f := range ex.Fields {
				scanExpr(f.Value)
			}
		case *CallExpr:
			if !local[ex.Callee] {
				if _, ok := outer[ex.Callee]; ok {
					used[ex.Callee] = true
				}
			}
			if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
				recv := ex.Callee[:idx]
				if !local[recv] {
					if _, ok := outer[recv]; ok {
						used[recv] = true
					}
				}
			}
			calleeFn := c.funcs[ex.Callee]
			for ai, a := range ex.Args {
				isMutArg := a.Mode == ModeMut || (calleeFn != nil && ai < len(calleeFn.Params) && calleeFn.Params[ai].Mode == ModeMut)
				if isMutArg {
					if id := rootIdent(a.Expr); id != nil && !local[id.Name] {
						if _, ok := outer[id.Name]; ok {
							used[id.Name] = true
							mutated[id.Name] = true
						}
					}
				}
				scanExpr(a.Expr)
			}
		case *FnLitExpr:
			for _, capInfo := range c.collectClosureCaptures(ex, outer) {
				if !local[capInfo.Name] {
					used[capInfo.Name] = true
					if capInfo.ByRef {
						mutated[capInfo.Name] = true
					}
				}
			}
		}
	}
	scanStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *VarDeclStmt:
				scanExpr(s.Init)
				local[s.Name] = true
			case *MultiVarDeclStmt:
				scanExpr(s.Init)
				for _, nm := range s.Names {
					local[nm] = true
				}
			case *AssignStmt:
				scanExpr(s.Value)
				if !local[s.Name] {
					if _, ok := outer[s.Name]; ok {
						used[s.Name] = true
						mutated[s.Name] = true
					}
				}
			case *MultiAssignStmt:
				scanExpr(s.Init)
				for _, nm := range s.Names {
					if nm != "_" && !local[nm] {
						if _, ok := outer[nm]; ok {
							used[nm] = true
							mutated[nm] = true
						}
					}
				}
			case *FieldAssignStmt:
				scanExpr(s.Value)
				if !local[s.Base] {
					if _, ok := outer[s.Base]; ok {
						used[s.Base] = true
						mutated[s.Base] = true
					}
				}
			case *IndexAssignStmt:
				scanExpr(s.Index)
				scanExpr(s.Value)
				if !local[s.Base] {
					if _, ok := outer[s.Base]; ok {
						used[s.Base] = true
						mutated[s.Base] = true
					}
				}
			case *ReturnStmt:
				if len(s.Values) > 0 {
					for _, v := range s.Values {
						scanExpr(v)
					}
				} else {
					scanExpr(s.Value)
				}
			case *ExprStmt:
				scanExpr(s.Expr)
			case *IfStmt:
				scanExpr(s.Cond)
				scanStmts(s.Then)
				scanStmts(s.Else)
			case *WhileStmt:
				scanExpr(s.Cond)
				scanStmts(s.Body)
			case *SwitchStmt:
				scanExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						scanExpr(v)
					}
					scanStmts(sc.Body)
				}
			case *MatchStmt:
				scanExpr(s.Expr)
				for _, arm := range s.Arms {
					scanStmts(arm.Body)
				}
			case *RegionStmt:
				scanStmts(s.Body)
			case *DeferStmt:
				scanStmts([]Stmt{s.Stmt})
			case *WithStmt:
				scanExpr(s.Target)
				local[s.Name] = true
				scanStmts(s.Body)
			}
		}
	}
	scanStmts(fl.Body)
	var names []string
	for nm := range used {
		names = append(names, nm)
	}
	// Deterministic sorted order
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	var caps []CaptureInfo
	for _, nm := range names {
		caps = append(caps, CaptureInfo{Name: nm, Ty: outer[nm].ty, ByRef: mutated[nm]})
	}
	return caps
}

func (c *Checker) checkDeferStmtValid(st Stmt) *Diagnostic {
	if st == nil {
		return nil
	}
	var found *Diagnostic
	var checkIdent func(name string, sp Span)
	checkIdent = func(name string, sp Span) {
		if found != nil || name == "" || name == "_" {
			return
		}
		if vi, ok := c.vars[name]; ok && vi.scopeDepth > 1 {
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("defer statement cannot reference block-scoped variable %q declared inside a nested block", name),
				SuggestedEdit: fmt.Sprintf("declare %q in function top-level scope so it remains in scope when defer runs on return", name),
			}
		}
	}
	var walkExpr func(Expr)
	var walkStmt func(Stmt)
	walkExpr = func(e Expr) {
		if e == nil || found != nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			checkIdent(ex.Name, ex.Span)
		case *UnaryExpr:
			walkExpr(ex.X)
		case *BinaryExpr:
			walkExpr(ex.Left)
			walkExpr(ex.Right)
		case *FieldExpr:
			walkExpr(ex.X)
		case *IndexExpr:
			if ex.BaseExpr != nil {
				walkExpr(ex.BaseExpr)
			} else {
				checkIdent(ex.Base, ex.Span)
			}
			walkExpr(ex.Index)
			for _, r := range ex.Rest {
				walkExpr(r)
			}
		case *SliceExpr:
			checkIdent(ex.Base, ex.Span)
			walkExpr(ex.Lo)
			walkExpr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				walkExpr(fld.Value)
			}
		case *CallExpr:
			if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
				checkIdent(ex.Callee[:dot], ex.Span)
			} else {
				checkIdent(ex.Callee, ex.Span)
			}
			for _, a := range ex.Args {
				walkExpr(a.Expr)
			}
		case *FnLitExpr:
			// Closures inside defer may contain their own return/locals; still disallow capturing block-locals > depth 1
			// that wouldn't be alive at function exit if captured by-ref or referenced directly.
			return
		}
	}
	walkStmt = func(s Stmt) {
		if s == nil || found != nil {
			return
		}
		switch x := s.(type) {
		case *ReturnStmt:
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          x.Span,
				Message:       "defer statement cannot contain `return`",
				SuggestedEdit: "move the `return` out of `defer`",
			}
		case *BreakStmt:
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          x.Span,
				Message:       "defer statement cannot contain `break`",
				SuggestedEdit: "move `break` out of `defer`",
			}
		case *ContinueStmt:
			found = &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          x.Span,
				Message:       "defer statement cannot contain `continue`",
				SuggestedEdit: "move `continue` out of `defer`",
			}
		case *AssignStmt:
			checkIdent(x.Name, x.Span)
			walkExpr(x.Value)
		case *FieldAssignStmt:
			checkIdent(x.Base, x.Span)
			walkExpr(x.Value)
		case *IndexAssignStmt:
			checkIdent(x.Base, x.Span)
			walkExpr(x.Index)
			walkExpr(x.Value)
		case *ExprStmt:
			walkExpr(x.Expr)
		case *IfStmt:
			walkExpr(x.Cond)
			for _, b := range x.Then {
				walkStmt(b)
			}
			for _, b := range x.Else {
				walkStmt(b)
			}
		case *DeferStmt:
			walkStmt(x.Stmt)
		}
	}
	walkStmt(st)
	return found
}

func (c *Checker) checkStmt(st Stmt) *Diagnostic {
	switch s := st.(type) {
	case *VarDeclStmt:
		c.lastFnCaptures = nil
		c.lastCapturesCap = false
		c.lastMaxCaptureDepth = 0
		isGhostDecl := s.Ghost || c.inGhost
		if !isGhostDecl {
			if err := c.checkNoGhostInExpr(s.Init, fmt.Sprintf("non-ghost variable %q", s.Name)); err != nil {
				return err
			}
		}
		if s.Type != nil && idmapInContainer(*s.Type) {
			return c.idmapContainerErr(*s.Type)
		}
		prevGhost := c.inGhost
		if isGhostDecl {
			c.inGhost = true
		}
		ty, err := c.checkExpr(s.Init)
		c.inGhost = prevGhost
		if err != nil {
			return err
		}
		caps := c.lastFnCaptures
		capsCap := c.lastCapturesCap
		if s.Type != nil {
			if err := c.checkTypeRefContractPurity(*s.Type, "variable type"); err != nil {
				return err
			}
			if lit, isLit := s.Init.(*IntLitExpr); isLit && lit.Unsigned && s.Type.Name != "u64" {
				return &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      s.Span,
					Message:   fmt.Sprintf("integer literal %d overflows type %q", lit.UVal, s.Type.Name),
				}
			}
			if isCapType(s.Type.Name) && ty.Name != s.Type.Name {
				return &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot forge capability %q from value of type %q", s.Type.Name, ty.Name),
					SuggestedEdit: fmt.Sprintf("obtain %q from `main(os OS)` or a caller parameter", s.Type.Name),
				}
			}
			if ty.Scoped && !s.Type.Scoped {
				return c.checkNotScopedEscape(ty, s.Span, fmt.Sprintf("non-scoped variable %q", s.Name))
			}
			if err := c.checkAssignType(ty, *s.Type, s.Span, fmt.Sprintf("declaration of %q", s.Name)); err != nil {
				return err
			}
			if err := c.checkIfaceSatisfied(ty, s.Type.Name, s.Span); err != nil {
				return err
			}
			rhsNonSend := ty.NonSend
			ty = *s.Type
			ty.NonSend = ty.NonSend || rhsNonSend
		}
		if s.Name != "_" {
			if err := c.declareInBlock(s.Name, s.Span); err != nil {
				return err
			}
			origNonSend := ty.NonSend
			if ns, _ := c.typeIsNonSend(ty, nil); ns {
				origNonSend = true
			}
			knownSendFn := c.exprIsKnownSendFn(s.Init, ty) && !origNonSend
			vi := &varInfo{
				ty:              ty,
				mutable:         s.Mutable,
				ghost:           isGhostDecl,
				scopeDepth:      len(c.blockDecls),
				maxCaptureDepth: c.lastMaxCaptureDepth,
				capturesCap:     capsCap,
				nonSend:         origNonSend,
				isKnownSendFn:   knownSendFn,
			}
			for _, ci := range caps {
				vi.capturedVars = append(vi.capturedVars, ci.Name)
				if ci.ByRef {
					vi.capturedByRef = append(vi.capturedByRef, ci.Name)
				}
			}
			c.vars[s.Name] = vi
		}
		return nil

	case *MultiVarDeclStmt:
		c.multiInit = s.Init
		_, err := c.checkExpr(s.Init)
		c.multiInit = nil
		if err != nil {
			return err
		}
		ce, ok := s.Init.(*CallExpr)
		if !ok {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: "multi-value declaration requires a function call"}
		}
		var retTypes []TypeRef
		if bRets, bok := c.builtinMultiRetTypes(ce); bok {
			retTypes = bRets
		} else if fn, fok := c.funcs[ce.Callee]; fok {
			retTypes = fn.RetTypes
		}
		if len(retTypes) != len(s.Names) {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: fmt.Sprintf("assignment count mismatch: %d variables for %q", len(s.Names), ce.Callee)}
		}
		for i, nm := range s.Names {
			if nm != "_" {
				sp := s.Span
				if i < len(s.NameSpans) && s.NameSpans[i].Line > 0 {
					sp = s.NameSpans[i]
				}
				if err := c.declareInBlock(nm, sp); err != nil {
					return err
				}
				c.vars[nm] = &varInfo{ty: retTypes[i], mutable: s.Mutable, scopeDepth: len(c.blockDecls)}
			}
		}
		return nil

	case *MultiAssignStmt:
		c.multiInit = s.Init
		_, err := c.checkExpr(s.Init)
		c.multiInit = nil
		if err != nil {
			return err
		}
		ce, ok := s.Init.(*CallExpr)
		if !ok {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: "multi-value assignment requires a function call"}
		}
		var retTypes []TypeRef
		if bRets, bok := c.builtinMultiRetTypes(ce); bok {
			retTypes = bRets
		} else if fn, fok := c.funcs[ce.Callee]; fok {
			retTypes = fn.RetTypes
		}
		if len(retTypes) != len(s.Names) {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: s.Span,
				Message: fmt.Sprintf("assignment count mismatch: %d targets for %q", len(s.Names), ce.Callee)}
		}
		for _, nm := range s.Names {
			if nm == "_" {
				continue
			}
			vi, exists := c.vars[nm]
			if !exists {
				return &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: s.Span,
					Message: fmt.Sprintf("undefined variable %q", nm)}
			}
			if vi.moved {
				return &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: s.Span,
					Message: fmt.Sprintf("variable %q was moved at line %d and cannot be assigned", nm, vi.movedAt.Line)}
			}
			if vi.lockedMut || vi.lockedRead {
				return &Diagnostic{
					ErrorCode:     "E102_MUT_ALIAS",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot assign to %q while projected by an active `with` block", nm),
					SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
				}
			}
			if !vi.mutable {
				return &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: s.Span,
					Message:       fmt.Sprintf("cannot assign to immutable binding %q", nm),
					SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", nm)}
			}
			if vi.isMutRefParam {
				return &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: s.Span,
					Message:       fmt.Sprintf("cannot rebind `mut Ref[T]` parameter %q", nm),
					SuggestedEdit: fmt.Sprintf("mutate fields of %q instead of reassigning the reference parameter", nm)}
			}
		}
		return nil

	case *AssignStmt:
		if s.Name == "_" {
			_, err := c.checkExpr(s.Value)
			return err
		}
		vi, ok := c.vars[s.Name]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("undefined variable %q", s.Name),
			}
		}
		if vi.moved {
			return &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("variable %q was moved at line %d and cannot be assigned", s.Name, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("pass `borrow %s` instead of `sink %s`", s.Name, s.Name),
			}
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign to %q while projected by an active `with` block", s.Name),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign to immutable binding %q", s.Name),
				SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", s.Name),
			}
		}
		if vi.isMutRefParam {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot rebind `mut Ref[T]` parameter %q", s.Name),
				SuggestedEdit: fmt.Sprintf("mutate fields of %q instead of reassigning the reference parameter", s.Name),
			}
		}
		if c.inGhost && !vi.ghost {
			return &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("ghost code cannot mutate non-ghost variable %q", s.Name),
				SuggestedEdit: "only assign to `ghost var` variables inside `ghost { ... }` or `lemma`",
			}
		}
		if !vi.ghost {
			if err := c.checkNoGhostInExpr(s.Value, fmt.Sprintf("assignment to non-ghost variable %q", s.Name)); err != nil {
				return err
			}
		}
		c.lastFnCaptures = nil
		c.lastCapturesCap = false
		c.lastMaxCaptureDepth = 0
		prevGhostAssign := c.inGhost
		if vi.ghost {
			c.inGhost = true
		}
		vty, err := c.checkExpr(s.Value)
		c.inGhost = prevGhostAssign
		if err != nil {
			return err
		}
		if vty.Scoped && !vi.ty.Scoped {
			return c.checkNotScopedEscape(vty, s.Span, fmt.Sprintf("assignment to non-scoped variable %q", s.Name))
		}
		if c.lastMaxCaptureDepth > vi.scopeDepth {
			return &Diagnostic{
				ErrorCode:     "E105_SCOPED_ESCAPE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("scoped closure capturing shorter-lived local cannot be assigned to outer binding %q", s.Name),
				SuggestedEdit: "declare the captured variable in an outer scope at least as broad as the closure variable, or capture by value",
			}
		}
		if lit, isLit := s.Value.(*IntLitExpr); isLit && lit.Unsigned && vi.ty.Name != "u64" {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("integer literal %d overflows type %q", lit.UVal, vi.ty.Name),
			}
		}
		vi.capturedVars = nil
		vi.capturedByRef = nil
		vi.capturesCap = c.lastCapturesCap
		if c.lastMaxCaptureDepth > vi.maxCaptureDepth {
			vi.maxCaptureDepth = c.lastMaxCaptureDepth
		}
		vNonSend := vty.NonSend
		if ns, _ := c.typeIsNonSend(vty, nil); ns {
			vNonSend = true
		}
		if vNonSend {
			if vi.isMutParam && !vi.ty.Scoped {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot assign non-Send closure/value into non-scoped mut parameter %q", s.Name),
					SuggestedEdit: "mark the parameter `scoped func(...)` or avoid capturing non-Send state like Ref[T]",
				}
			}
			if vi.scopedProj && vi.projRoot != "" {
				if rv, okR := c.vars[vi.projRoot]; okR {
					if rv.isMutParam && !rv.ty.Scoped {
						return &Diagnostic{
							ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
							File:          c.file,
							Span:          s.Span,
							Message:       fmt.Sprintf("cannot assign non-Send closure/value through `with mut` into non-scoped mut parameter %q", vi.projRoot),
							SuggestedEdit: "mark the parameter `scoped func(...)` or avoid capturing non-Send state like Ref[T]",
						}
					}
					rv.nonSend = true
					rv.isKnownSendFn = false
				}
			}
		}
		vi.nonSend = vNonSend
		vi.isKnownSendFn = c.exprIsKnownSendFn(s.Value, vty) && !vNonSend
		for _, ci := range c.lastFnCaptures {
			vi.capturedVars = append(vi.capturedVars, ci.Name)
			if ci.ByRef {
				vi.capturedByRef = append(vi.capturedByRef, ci.Name)
			}
		}
		if err := c.checkAssignType(vty, vi.ty, s.Span, fmt.Sprintf("assignment to %q", s.Name)); err != nil {
			return err
		}
		return c.checkIfaceSatisfied(vty, vi.ty.Name, s.Span)

	case *FieldAssignStmt:
		vi, ok := c.vars[s.Base]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("undefined variable %q", s.Base),
			}
		}
		if vi.moved {
			return &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("variable %q was moved at line %d and cannot be mutated", s.Base, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("borrow %s instead of moving it", s.Base),
			}
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot mutate field %q of %q while projected by an active `with` block", s.Field, s.Base),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot assign field %q on immutable binding %q", s.Field, s.Base),
				SuggestedEdit: fmt.Sprintf("pass `mut %s` or declare it with `var`", s.Base),
			}
		}
		if c.inGhost && !vi.ghost {
			return &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("ghost code cannot mutate field %q of non-ghost variable %q", s.Field, s.Base),
				SuggestedEdit: "only mutate `ghost var` bindings inside `ghost` blocks or lemmas",
			}
		}
		if !vi.ghost {
			if err := c.checkNoGhostInExpr(s.Value, fmt.Sprintf("field assignment `%s.%s`", s.Base, s.Field)); err != nil {
				return err
			}
		}
		structName := vi.ty.Name
		if vi.ty.Name == "Ref" {
			structName = vi.ty.DType
		}
		sd, ok := c.structs[structName]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("type %q is not a struct", vi.ty.Name),
			}
		}
		found := false
		var fldType TypeRef
		for _, fld := range sd.Fields {
			if fld.Name == s.Field {
				found = true
				fldType = fld.Type
				break
			}
		}
		if !found {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, s.Field),
			}
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "field assignment"); err != nil {
			return err
		}
		if err := c.checkAssignType(vty, fldType, s.Span, fmt.Sprintf("assignment to field %s.%s", s.Base, s.Field)); err != nil {
			return err
		}
		return c.checkIfaceSatisfied(vty, fldType.Name, s.Span)

	case *IndexAssignStmt:
		vi, err := c.indexableVar(s.Base, s.Span, true)
		if err != nil {
			return err
		}
		if vi.lockedMut || vi.lockedRead {
			return &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot mutate elements of %q while projected by an active `with` block", s.Base),
				SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
			}
		}
		if !vi.mutable {
			return &Diagnostic{
				ErrorCode:     "E103_IMMUTABLE_MUT",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("cannot store into elements of immutable binding %q", s.Base),
				SuggestedEdit: fmt.Sprintf("pass `mut %s` or declare it with `var`", s.Base),
			}
		}
		if c.inGhost && !vi.ghost {
			return &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          s.Span,
				Message:       fmt.Sprintf("ghost code cannot mutate elements of non-ghost slice %q", s.Base),
				SuggestedEdit: "only mutate `ghost var` bindings inside `ghost` blocks or lemmas",
			}
		}
		if !vi.ghost {
			if err := c.checkNoGhostInExpr(s.Index, fmt.Sprintf("index of non-ghost slice %q", s.Base)); err != nil {
				return err
			}
			if err := c.checkNoGhostInExpr(s.Value, fmt.Sprintf("element assignment to non-ghost slice %q", s.Base)); err != nil {
				return err
			}
		}
		ity, err := c.checkExpr(s.Index)
		if err != nil {
			return err
		}
		if err := c.checkIntIndex(ity, s.Span, "slice index"); err != nil {
			return err
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if vi.ty.Name == "Slice" && len(s.Rest) == 0 {
			if err := c.checkAssignType(vty, c.elemTypeFromKey(vi.ty.DType, s.Span), s.Span, fmt.Sprintf("element assignment to %q", s.Base)); err != nil {
				return err
			}
		}
		return c.checkNotScopedEscape(vty, s.Span, "slice element assignment")

	case *MatchStmt:
		if err := c.checkNoGhostInExpr(s.Expr, "non-ghost `match` scrutinee"); err != nil {
			return err
		}
		sty, err := c.checkExpr(s.Expr)
		if err != nil {
			return err
		}
		ed, ok := c.enums[sty.Name]
		if !ok {
			return &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      s.Span,
				Message:   fmt.Sprintf("match scrutinee has non-enum type %q", sty.Name),
			}
		}
		variants := make(map[string]EnumVariant, len(ed.Variants))
		for _, v := range ed.Variants {
			variants[v.Name] = v
		}
		covered := make(map[string]bool)
		hasWild := false
		for _, arm := range s.Arms {
			saved := make(map[string]*varInfo, len(c.vars))
			for k, v := range c.vars {
				saved[k] = v
			}
			if arm.Wildcard {
				hasWild = true
			} else {
				v, ok := variants[arm.Variant]
				if !ok {
					return &Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      arm.Span,
						Message:   fmt.Sprintf("enum %q has no variant %q", ed.Name, arm.Variant),
					}
				}
				covered[arm.Variant] = true
				if arm.Binding != "" {
					if !v.HasType {
						return &Diagnostic{
							ErrorCode: "E200_TYPE_ERROR",
							File:      c.file,
							Span:      arm.Span,
							Message:   fmt.Sprintf("unit variant %s.%s has no payload to bind", ed.Name, v.Name),
						}
					}
					c.vars[arm.Binding] = &varInfo{ty: v.Type, mutable: false, scopeDepth: len(c.blockDecls) + 1}
				}
			}
			armInit := map[string]Span{}
			if arm.Binding != "" {
				armInit[arm.Binding] = arm.Span
			}
			c.pushBlockDecls(armInit)
			for _, b := range arm.Body {
				if err := c.checkStmt(b); err != nil {
					c.popBlockDecls()
					c.vars = saved
					return err
				}
			}
			c.popBlockDecls()
			c.vars = saved
		}
		if !hasWild {
			var missing []string
			for _, v := range ed.Variants {
				if !covered[v.Name] {
					missing = append(missing, v.Name)
				}
			}
			if len(missing) > 0 {
				return &Diagnostic{
					ErrorCode:     "E208_NON_EXHAUSTIVE_MATCH",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("non-exhaustive match on enum %q: missing variant(s) %s", ed.Name, strings.Join(missing, ", ")),
					SuggestedEdit: fmt.Sprintf("add arm(s) for %s or a `_ => { ... }` wildcard", strings.Join(missing, ", ")),
				}
			}
		}
		return nil

	case *ReturnStmt:
		if len(s.Values) > 0 {
			for i, v := range s.Values {
				if err := c.checkNoGhostInExpr(v, "non-ghost return value"); err != nil {
					return err
				}
				vty, err := c.checkExpr(v)
				if err != nil {
					return err
				}
				if err := c.checkNotScopedEscape(vty, s.Span, "return"); err != nil {
					return err
				}
				if i < len(c.cur.RetTypes) {
					if err := c.checkAssignType(vty, c.cur.RetTypes[i], s.Span, "return statement"); err != nil {
						return err
					}
					if err := c.checkIfaceSatisfied(vty, c.cur.RetTypes[i].Name, s.Span); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if s.Value == nil {
			return nil
		}
		if err := c.checkNoGhostInExpr(s.Value, "non-ghost return value"); err != nil {
			return err
		}
		vty, err := c.checkExpr(s.Value)
		if err != nil {
			return err
		}
		if err := c.checkNotScopedEscape(vty, s.Span, "return"); err != nil {
			return err
		}
		if err := c.checkAssignType(vty, c.cur.RetType, s.Span, "return statement"); err != nil {
			return err
		}
		return c.checkIfaceSatisfied(vty, c.cur.RetType.Name, s.Span)

	case *SwitchStmt:
		var swTy TypeRef
		if s.Expr != nil {
			if err := c.checkNoGhostInExpr(s.Expr, "non-ghost switch scrutinee"); err != nil {
				return err
			}
			var derr *Diagnostic
			if swTy, derr = c.checkExpr(s.Expr); derr != nil {
				return derr
			}
		}
		for _, sc := range s.Cases {
			for _, v := range sc.Values {
				if err := c.checkNoGhostInExpr(v, "non-ghost switch case"); err != nil {
					return err
				}
				vty, err := c.checkExpr(v)
				if err != nil {
					return err
				}
				if s.Expr != nil {
					if err := c.checkEqTypes("==", swTy, vty, v.exprSpan()); err != nil {
						return err
					}
				}
			}
			if err := c.checkScopedBlock(sc.Body, nil); err != nil {
				return err
			}
		}
		return nil

	case *IfStmt:
		if err := c.checkNoGhostInExpr(s.Cond, "non-ghost `if` condition"); err != nil {
			return err
		}
		if ct, err := c.checkExpr(s.Cond); err != nil {
			return err
		} else if ct.Name == "IdMap" {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ct.Span,
				Message: "IdMap cannot be used as a condition"}
		}
		if err := c.checkScopedBlock(s.Then, nil); err != nil {
			return err
		}
		if err := c.checkScopedBlock(s.Else, nil); err != nil {
			return err
		}
		return nil

	case *WhileStmt:
		if err := c.checkNoGhostInExpr(s.Cond, "non-ghost loop condition"); err != nil {
			return err
		}
		for _, inv := range s.Invariants {
			if err := c.checkContractExprPurity(inv.Expr, "loop invariant", nil); err != nil {
				return err
			}
		}
		for _, dec := range s.Decreases {
			if err := c.checkContractExprPurity(dec.Expr, "decreases", nil); err != nil {
				return err
			}
		}
		if ct, err := c.checkExpr(s.Cond); err != nil {
			return err
		} else if ct.Name == "IdMap" {
			return &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ct.Span,
				Message: "IdMap cannot be used as a condition"}
		}
		prevSpec := c.inSpecExpr
		c.inSpecExpr = true
		for _, inv := range s.Invariants {
			if _, err := c.checkExpr(inv.Expr); err != nil {
				c.inSpecExpr = prevSpec
				return err
			}
		}
		for _, dec := range s.Decreases {
			if _, err := c.checkExpr(dec.Expr); err != nil {
				c.inSpecExpr = prevSpec
				return err
			}
		}
		c.inSpecExpr = prevSpec
		return c.checkScopedBlock(s.Body, nil)

	case *BreakStmt, *ContinueStmt:
		return nil

	case *DeferStmt:
		if err := c.checkDeferStmtValid(s.Stmt); err != nil {
			return err
		}
		return c.checkStmt(s.Stmt)

	case *RegionStmt:
		return c.checkScopedBlock(s.Body, nil)

	case *GhostBlockStmt:
		prevGhost := c.inGhost
		c.inGhost = true
		err := c.checkScopedBlock(s.Body, nil)
		c.inGhost = prevGhost
		return err

	case *WithStmt:
		if err := c.checkNoGhostInExpr(s.Target, "non-ghost `with` target"); err != nil {
			return err
		}
		targetTy, err := c.checkExpr(s.Target)
		if err != nil {
			return err
		}
		isMutex := targetTy.Name == "Mutex"
		boundTy := targetTy
		if isMutex {
			boundTy = c.elemTypeFromKey(targetTy.DType, s.Span)
		}
		root := ""
		if rid := rootIdent(s.Target); rid != nil {
			root = rid.Name
		}
		var rootVar *varInfo
		if root != "" {
			rootVar = c.vars[root]
		}
		if s.IsMut && !isMutex {
			switch s.Target.(type) {
			case *IdentExpr, *FieldExpr, *IndexExpr:
			default:
				return &Diagnostic{
					ErrorCode:     "E103_IMMUTABLE_MUT",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("`with mut %s` requires an addressable lvalue target (variable, field, or slice element)", s.Name),
					SuggestedEdit: "project a mutable variable, struct field, or slice element `items[i]`",
				}
			}
			if rootVar == nil || !rootVar.mutable {
				return &Diagnostic{
					ErrorCode:     "E103_IMMUTABLE_MUT",
					File:          c.file,
					Span:          s.Span,
					Message:       fmt.Sprintf("cannot create mutable projection `with mut %s` from immutable binding %q", s.Name, root),
					SuggestedEdit: fmt.Sprintf("declare %q with `var` or pass it as `mut`", root),
				}
			}
		}
		prevLockedMut := false
		prevLockedRead := false
		if rootVar != nil {
			prevLockedMut = rootVar.lockedMut
			prevLockedRead = rootVar.lockedRead
			if s.IsMut || isMutex {
				if rootVar.lockedMut || rootVar.lockedRead {
					return &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("cannot project/lock %q while already locked by an outer `with` block", root),
						SuggestedEdit: "finish the outer `with` block before re-acquiring",
					}
				}
				rootVar.lockedMut = true
			} else {
				if rootVar.lockedMut {
					return &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          s.Span,
						Message:       fmt.Sprintf("cannot project %q while mutably projected by an outer `with mut` block", root),
						SuggestedEdit: "read through the active `with mut` projection instead",
					}
				}
				rootVar.lockedRead = true
			}
		}
		prevBinding, hadPrev := c.vars[s.Name]
		projDepth := len(c.blockDecls) + 1
		if rootVar != nil && rootVar.scopeDepth < projDepth {
			projDepth = rootVar.scopeDepth
		}
		c.vars[s.Name] = &varInfo{ty: boundTy, mutable: s.IsMut, scopedProj: true, projRoot: root, scopeDepth: projDepth}
		withInit := map[string]Span{s.Name: s.Span}
		bodyErr := c.checkScopedBlock(s.Body, withInit)
		if hadPrev {
			c.vars[s.Name] = prevBinding
		} else {
			delete(c.vars, s.Name)
		}
		if rootVar != nil {
			rootVar.lockedMut = prevLockedMut
			rootVar.lockedRead = prevLockedRead
		}
		return bodyErr

	case *ExprStmt:
		if ce, ok := s.Expr.(*CallExpr); ok {
			if ce.Callee == "proof_assert" || ce.Callee == "unfold" || ce.Callee == "fold" {
				prevSpec := c.inSpecExpr
				c.inSpecExpr = true
				_, err := c.checkExpr(s.Expr)
				c.inSpecExpr = prevSpec
				return err
			}
			if callee, ok2 := c.funcs[ce.Callee]; ok2 && callee.Ghost {
				prevGhost := c.inGhost
				c.inGhost = true
				_, err := c.checkExpr(s.Expr)
				c.inGhost = prevGhost
				return err
			}
		}
		if err := c.checkNoGhostInExpr(s.Expr, "non-ghost statement"); err != nil {
			return err
		}
		_, err := c.checkExpr(s.Expr)
		return err
	}
	return nil
}

func (c *Checker) checkExpr(e Expr) (TypeRef, *Diagnostic) {
	ty, err := c.checkExprInner(e)
	if err == nil && idmapInContainer(ty) {
		return TypeRef{}, c.idmapContainerErr(ty)
	}
	if err == nil && c.exprTypes != nil && e != nil {
		c.exprTypes[e] = ty
	}
	return ty, err
}

func (c *Checker) checkExprInner(e Expr) (TypeRef, *Diagnostic) {
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return TypeRef{Name: "u64", Span: ex.Span}, nil
		}
		return TypeRef{Name: "i64", Span: ex.Span}, nil

	case *FloatLitExpr:
		return TypeRef{Name: "f32", Span: ex.Span}, nil

	case *BoolLitExpr:
		return TypeRef{Name: "bool", Span: ex.Span}, nil

	case *NilLitExpr:
		return TypeRef{Name: "nil", Span: ex.Span}, nil

	case *StrLitExpr:
		return TypeRef{Name: "str", Span: ex.Span}, nil

	case *UnaryExpr:
		ty, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		if ty.Name == "IdMap" {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("operator %s is not defined on IdMap", ex.Op)}
		}
		if ty.Name == "Ref" && ex.Op != "!" {
			return TypeRef{}, c.refAddrDiag(ex.Span, fmt.Sprintf("operator %s is not defined on Ref[T]", ex.Op))
		}
		if ex.Op != "!" && !isNumSlotType(ty) {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("operator %s needs a number operand, got %s", ex.Op, formatTypeRefShort(ty))}
		}
		if ex.Op == "!" {
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		}
		return ty, nil

	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, ok2 := c.enums[id.Name]; ok2 {
				for _, v := range ed.Variants {
					if v.Name == ex.Field {
						if v.HasType {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E200_TYPE_ERROR",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("enum variant %s.%s requires a payload argument", ed.Name, v.Name),
							}
						}
						return TypeRef{Name: ed.Name, Span: ex.Span}, nil
					}
				}
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      ex.Span,
					Message:   fmt.Sprintf("enum %q has no variant %q", ed.Name, ex.Field),
				}
			}
		}
		ty, err := c.checkExpr(ex.X)
		if err != nil {
			return TypeRef{}, err
		}
		sn := ty.Name
		if ty.Name == "Ref" {
			sn = ty.DType
		}
		sd, ok := c.structs[sn]
		if !ok {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("cannot access field %q on non-struct type %q", ex.Field, ty.Name),
			}
		}
		for _, fld := range sd.Fields {
			if fld.Name == ex.Field {
				return fld.Type, nil
			}
		}
		return TypeRef{}, &Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      c.file,
			Span:      ex.Span,
			Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, ex.Field),
		}

	case *StructLitExpr:
		if isCapType(ex.TypeName) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_FORGE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot forge capability ticket %q via struct literal", ex.TypeName),
				SuggestedEdit: fmt.Sprintf("accept %q as a parameter derived from `main(os OS)`", ex.TypeName),
			}
		}
		sd, ok := c.structs[ex.TypeName]
		if !ok {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("unknown struct type %q", ex.TypeName),
			}
		}
		fieldSet := make(map[string]*StructField, len(sd.Fields))
		for idx := range sd.Fields {
			fieldSet[sd.Fields[idx].Name] = &sd.Fields[idx]
		}
		provided := make(map[string]bool, len(ex.Fields))
		for i, fld := range ex.Fields {
			var df *StructField
			if fld.Name != "" {
				var exists bool
				df, exists = fieldSet[fld.Name]
				if !exists {
					return TypeRef{}, &Diagnostic{
						ErrorCode: "E200_TYPE_ERROR",
						File:      c.file,
						Span:      fld.Span,
						Message:   fmt.Sprintf("struct %q has no field %q", sd.Name, fld.Name),
					}
				}
			} else if i >= len(sd.Fields) {
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      fld.Span,
					Message:   fmt.Sprintf("too many positional fields for struct %q", sd.Name),
				}
			} else {
				df = &sd.Fields[i]
			}
			provided[df.Name] = true
			ft, err := c.checkExpr(fld.Value)
			if err != nil {
				return TypeRef{}, err
			}
			if isCapType(df.Type.Name) && ft.Name != df.Type.Name {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          fld.Span,
					Message:       fmt.Sprintf("cannot initialize capability field %s.%s (%s) from %q", sd.Name, df.Name, df.Type.Name, ft.Name),
					SuggestedEdit: fmt.Sprintf("pass a valid %s capability ticket", df.Type.Name),
				}
			}
			if err := c.checkNotScopedEscape(ft, fld.Span, "struct literal"); err != nil {
				return TypeRef{}, err
			}
			if err := c.checkAssignType(ft, df.Type, fld.Span, fmt.Sprintf("field %s.%s", sd.Name, df.Name)); err != nil {
				return TypeRef{}, err
			}
		}
		for _, df := range sd.Fields {
			if isCapType(df.Type.Name) && !provided[df.Name] {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot omit capability field %s.%s (%s) in struct literal (zero-init forging is forbidden)", sd.Name, df.Name, df.Type.Name),
					SuggestedEdit: fmt.Sprintf("provide an explicit %s capability ticket for field %q", df.Type.Name, df.Name),
				}
			}
		}
		return TypeRef{Name: ex.TypeName, Span: ex.Span}, nil

	case *FnLitExpr:
		flExtra := map[string]TypeRef{"result": ex.RetType}
		for _, p := range ex.Params {
			flExtra[p.Name] = p.Type
			if err := c.checkTypeRefContractPurity(p.Type, "closure parameter type"); err != nil {
				return TypeRef{}, err
			}
		}
		if err := c.checkTypeRefContractPurity(ex.RetType, "closure return type"); err != nil {
			return TypeRef{}, err
		}
		for _, ct := range ex.Contracts {
			if err := c.checkContractExprPurity(ct.Expr, "closure "+ct.Kind, flExtra); err != nil {
				return TypeRef{}, err
			}
		}
		caps := c.collectClosureCaptures(ex, c.vars)
		ex.Captures = caps
		capturesCap := false
		capturesNonSend := false
		maxCapDepth := 0
		for _, capInfo := range caps {
			if outerVi, ok := c.vars[capInfo.Name]; ok {
				if capInfo.ByRef && !outerVi.mutable {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E103_IMMUTABLE_MUT",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("closure cannot mutate immutable outer binding %q", capInfo.Name),
						SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", capInfo.Name),
					}
				}
				if outerVi.lockedMut || (capInfo.ByRef && outerVi.lockedRead) {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E102_MUT_ALIAS",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("closure cannot capture %q while projected by an active `with` block", capInfo.Name),
						SuggestedEdit: "move closure creation outside the `with` block or capture by value",
					}
				}
				if c.typeContainsCap(capInfo.Ty, nil) || outerVi.capturesCap {
					capturesCap = true
				}
				if outerVi.nonSend {
					capturesNonSend = true
				}
				if outerVi.scopedProj {
					if !ex.Scoped {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E105_SCOPED_ESCAPE",
							File:          c.file,
							Span:          ex.Span,
							Message:       fmt.Sprintf("scoped projection %q cannot be captured by an escaping closure", capInfo.Name),
							SuggestedEdit: "copy the value out of the projection or use a `scoped func`",
						}
					}
					ex.Scoped = true
				}
				if capInfo.ByRef || outerVi.scopedProj {
					if outerVi.scopeDepth > maxCapDepth {
						maxCapDepth = outerVi.scopeDepth
					}
				}
				if outerVi.maxCaptureDepth > maxCapDepth {
					maxCapDepth = outerVi.maxCaptureDepth
				}
			}
			if ns, _ := c.typeIsNonSend(capInfo.Ty, nil); ns {
				capturesNonSend = true
			}
			if capInfo.ByRef || capInfo.Ty.Scoped {
				ex.Scoped = true
				capturesNonSend = true
			}
		}
		savedVars := c.vars
		savedCur := c.cur
		savedDecls := c.blockDecls
		innerVars := make(map[string]*varInfo)
		for _, capInfo := range caps {
			outerMut := false
			outerCap := false
			outerDepth := len(savedDecls)
			outerMCD := 0
			outerMutRef := false
			if ov, ok := savedVars[capInfo.Name]; ok {
				outerMut = ov.mutable
				outerCap = ov.capturesCap
				outerDepth = ov.scopeDepth
				outerMCD = ov.maxCaptureDepth
				outerMutRef = ov.isMutRefParam
			}
			innerVars[capInfo.Name] = &varInfo{
				ty:              capInfo.Ty,
				mutable:         capInfo.ByRef && outerMut,
				capturesCap:     outerCap,
				scopeDepth:      outerDepth,
				maxCaptureDepth: outerMCD,
				isMutRefParam:   outerMutRef,
			}
		}
		var ptypes []TypeRef
		closDecls := make(map[string]Span, len(ex.Params))
		closDepth := len(savedDecls) + 1
		for _, p := range ex.Params {
			pDepth := closDepth
			if p.Mode == ModeMut {
				pDepth = 0
			}
			pMCD := 0
			if p.Type.Scoped && p.Mode != ModeMut {
				pMCD = closDepth
			}
			innerVars[p.Name] = &varInfo{
				ty:              p.Type,
				mutable:         p.Mode == ModeMut,
				isMutRefParam:   p.Mode == ModeMut && p.Type.Name == "Ref",
				scopeDepth:      pDepth,
				maxCaptureDepth: pMCD,
			}
			ptypes = append(ptypes, p.Type)
			closDecls[p.Name] = p.Span
		}
		c.vars = innerVars
		c.cur = &FnDecl{Name: "<closure>", Params: ex.Params, RetType: ex.RetType, Pkg: savedCur.Pkg}
		c.blockDecls = append(append([]map[string]Span(nil), savedDecls...), closDecls)
		for _, st := range ex.Body {
			if err := c.checkStmt(st); err != nil {
				c.vars = savedVars
				c.cur = savedCur
				c.blockDecls = savedDecls
				return TypeRef{}, err
			}
		}
		c.vars = savedVars
		c.cur = savedCur
		c.blockDecls = savedDecls
		c.lastFnCaptures = caps
		c.lastCapturesCap = capturesCap
		c.lastMaxCaptureDepth = maxCapDepth
		rt := ex.RetType
		return TypeRef{Name: "Func", Scoped: ex.Scoped, NonSend: capturesNonSend, FnParams: ptypes, FnRet: &rt, Span: ex.Span}, nil

	case *SliceExpr:
		vi, ok := c.vars[ex.Base]
		if !ok {
			return TypeRef{}, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("undefined variable %q", ex.Base)}
		}
		if vi.moved {
			return TypeRef{}, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("use of moved variable %q", ex.Base)}
		}
		if vi.ty.Name != "Slice" && vi.ty.Name != "str" {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("cannot slice %q of type %s", ex.Base, vi.ty.Name)}
		}
		if ex.Lo != nil {
			if _, err := c.checkExpr(ex.Lo); err != nil {
				return TypeRef{}, err
			}
		}
		if ex.Hi != nil {
			if _, err := c.checkExpr(ex.Hi); err != nil {
				return TypeRef{}, err
			}
		}
		if vi.lockedMut {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot slice %q while mutably projected by an active `with mut` block", ex.Base),
				SuggestedEdit: "access it through the `with mut` projection variable instead",
			}
		}
		return vi.ty, nil

	case *IndexExpr:
		if ex.BaseExpr != nil {
			bty, err := c.checkExpr(ex.BaseExpr)
			if err != nil {
				return TypeRef{}, err
			}
			ity, err := c.checkExpr(ex.Index)
			if err != nil {
				return TypeRef{}, err
			}
			if bty.Name == "Map" && c.inSpecExpr {
				return c.specMapIndex(bty, ity, ex.Span)
			}
			if bty.Name == "str" || bty.Name == "Slice" {
				if err := c.checkIntIndex(ity, ex.Span, "index"); err != nil {
					return TypeRef{}, err
				}
			}
			if bty.Name == "str" {
				return TypeRef{Name: "i64", Span: ex.Span}, nil
			}
			if bty.Name == "Slice" {
				if bty.DType == "u8" || bty.DType == "i32" {
					return TypeRef{Name: "i64", Span: ex.Span}, nil
				}
				return c.elemTypeFromKey(bty.DType, ex.Span), nil
			}
			return TypeRef{}, &Diagnostic{ErrorCode: "E205_NOT_A_TENSOR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("cannot index value of type %s", bty.Name)}
		}
		if mv, ok := c.vars[ex.Base]; ok && c.inSpecExpr && mv.ty.Name == "Map" {
			ity, err := c.checkExpr(ex.Index)
			if err != nil {
				return TypeRef{}, err
			}
			return c.specMapIndex(mv.ty, ity, ex.Span)
		}
		vi, err := c.indexableVar(ex.Base, ex.Span, false)
		if err != nil {
			return TypeRef{}, err
		}
		ity, err := c.checkExpr(ex.Index)
		if err != nil {
			return TypeRef{}, err
		}
		if vi.ty.Name == "str" || vi.ty.Name == "Slice" {
			if err := c.checkIntIndex(ity, ex.Span, "index"); err != nil {
				return TypeRef{}, err
			}
		}
		if vi.ty.Name == "str" {
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		if vi.ty.DType == "u8" || vi.ty.DType == "i32" {
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		if strings.Contains(vi.ty.DType, ":") {
			return c.elemTypeFromKey(vi.ty.DType, ex.Span), nil
		}
		return TypeRef{Name: vi.ty.DType, Span: ex.Span}, nil

	case *IdentExpr:
		vi, ok := c.vars[ex.Name]
		if !ok {
			if fn, ok2 := c.funcs[ex.Name]; ok2 {
				var ptypes []TypeRef
				for _, p := range fn.Params {
					if p.Mode == ModeMut || p.Mode == ModeSink {
						modeName := "mut"
						if p.Mode == ModeSink {
							modeName = "sink"
						}
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E200_TYPE_ERROR",
							File:          c.file,
							Span:          ex.Span,
							Message:       fmt.Sprintf("cannot use function %q with `%s` parameter %q as a first-class function value", fn.Name, modeName, p.Name),
							SuggestedEdit: "wrap the call in a closure or remove `mut`/`sink` from the parameter",
						}
					}
					ptypes = append(ptypes, p.Type)
				}
				rt := fn.RetType
				return TypeRef{Name: "Func", Scoped: false, FnParams: ptypes, FnRet: &rt, Span: ex.Span}, nil
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E100_UNBOUND_VAR",
				File:      c.file,
				Span:      ex.Span,
				Message:   fmt.Sprintf("undefined variable %q", ex.Name),
			}
		}
		if vi.moved {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E101_USE_AFTER_MOVE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("use of moved variable %q (moved by `sink` at line %d)", ex.Name, vi.movedAt.Line),
				SuggestedEdit: fmt.Sprintf("use `borrow %s` instead of `sink %s`", ex.Name, ex.Name),
			}
		}
		if vi.lockedMut {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E102_MUT_ALIAS",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("cannot access %q while mutably projected by an active `with mut` block", ex.Name),
				SuggestedEdit: "access it through the `with mut` projection variable instead",
			}
		}
		if err := c.checkClosureNotLocked(vi, ex.Name, ex.Span); err != nil {
			return TypeRef{}, err
		}
		if len(vi.capturedVars) > 0 {
			byRefSet := map[string]bool{}
			for _, r := range vi.capturedByRef {
				byRefSet[r] = true
			}
			var caps []CaptureInfo
			for _, cn := range vi.capturedVars {
				caps = append(caps, CaptureInfo{Name: cn, ByRef: byRefSet[cn]})
			}
			c.lastFnCaptures = caps
		}
		c.lastCapturesCap = vi.capturesCap
		c.lastMaxCaptureDepth = vi.maxCaptureDepth
		return vi.ty, nil

	case *QuantExpr:
		// Typecheck quantifier binders in a nested lexical scope.
		savedKey, hadKey := c.vars[ex.KeyVar]
		var savedVal *varInfo
		hadVal := false
		if ex.ValVar != "" {
			savedVal, hadVal = c.vars[ex.ValVar]
		}
		if ex.Collection != nil {
			colTy, err := c.checkExpr(ex.Collection)
			if err != nil {
				return TypeRef{}, err
			}
			elemTy := TypeRef{Name: "i64", Span: ex.Span}
			if colTy.Name == "Slice" {
				if len(colTy.Inner) > 0 && colTy.Inner[0] != nil {
					elemTy = *colTy.Inner[0]
				} else if colTy.DType != "" {
					elemTy = TypeRef{Name: colTy.DType, Span: ex.Span}
				}
			}
			if ex.ValVar != "" {
				c.vars[ex.KeyVar] = &varInfo{ty: TypeRef{Name: "i64", Span: ex.Span}}
				c.vars[ex.ValVar] = &varInfo{ty: elemTy}
			} else {
				c.vars[ex.KeyVar] = &varInfo{ty: elemTy}
			}
		} else if ex.VarType != nil {
			c.vars[ex.KeyVar] = &varInfo{ty: *ex.VarType}
		} else {
			c.vars[ex.KeyVar] = &varInfo{ty: TypeRef{Name: "i64", Span: ex.Span}}
		}
		if ex.Where != nil {
			if _, err := c.checkExpr(ex.Where); err != nil {
				return TypeRef{}, err
			}
		}
		if _, err := c.checkExpr(ex.Body); err != nil {
			return TypeRef{}, err
		}
		if hadKey {
			c.vars[ex.KeyVar] = savedKey
		} else {
			delete(c.vars, ex.KeyVar)
		}
		if ex.ValVar != "" {
			if hadVal {
				c.vars[ex.ValVar] = savedVal
			} else {
				delete(c.vars, ex.ValVar)
			}
		}
		return TypeRef{Name: "bool", Span: ex.Span}, nil

	case *BinaryExpr:
		lt, err := c.checkExpr(ex.Left)
		if err != nil {
			return TypeRef{}, err
		}
		rt, err := c.checkExpr(ex.Right)
		if err != nil {
			return TypeRef{}, err
		}
		if lt.Name == "IdMap" || rt.Name == "IdMap" {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: fmt.Sprintf("operator %s is not defined on IdMap (no comparison, ordering or arithmetic)", ex.Op)}
		}
		if lt.Name == "Ref" || rt.Name == "Ref" {
			okEq := (ex.Op == "==" || ex.Op == "!=") &&
				(lt.Name == "Ref" || lt.Name == "nil") && (rt.Name == "Ref" || rt.Name == "nil")
			if !okEq && (ex.Op == "==" || ex.Op == "!=") {
				return TypeRef{}, c.refAddrDiag(ex.Span, fmt.Sprintf("Ref[T] %s needs another Ref[T] or nil", ex.Op))
			}
			if !okEq {
				return TypeRef{}, c.refAddrDiag(ex.Span, fmt.Sprintf("operator %s is not defined on Ref[T]", ex.Op))
			}
		}
		if d := c.checkOperandTypes(ex.Op, lt, rt, ex.Span); d != nil {
			return TypeRef{}, d
		}
		switch ex.Op {
		case "==>", "==", "!=", "<", "<=", ">", ">=", "&&", "||":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		}
		return lt, nil

	case *CallExpr:
		// Resolve Go/Gno-style struct method calls: `a.deposit(150)` -> `Vault.deposit(mut a, 150)`.
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			if _, isFn := c.funcs[ex.Callee]; !isFn {
				recvName := ex.Callee[:dot]
				methName := ex.Callee[dot+1:]
				if _, isEnum := c.enums[recvName]; !isEnum {
					if vi, ok := c.vars[recvName]; ok {
						if vi.moved {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E101_USE_AFTER_MOVE",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("use of moved variable %q in method call %s", recvName, methName),
							}
						}
						if isCapType(vi.ty.Name) {
							if c.cur != nil && (c.cur.Attr == "pure" || c.cur.Attr == "kernel") {
								return TypeRef{}, &Diagnostic{
									ErrorCode:     "E106_IMPURE_EFFECT",
									File:          c.file,
									Span:          ex.Span,
									Message:       fmt.Sprintf("@%s function %q cannot invoke capability method %s.%s", c.cur.Attr, c.cur.Name, vi.ty.Name, methName),
									SuggestedEdit: "remove the capability call or drop `@" + c.cur.Attr + "`",
								}
							}
							spec, okCap := capMethodLookup(vi.ty.Name, methName, ex.Span)
							if !okCap {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("capability %q has no method %q", vi.ty.Name, methName),
								}
							}
							if diag := activeSandboxPolicy.checkCapMethod(vi.ty.Name, methName, c.file, ex.Span); diag != nil {
								return TypeRef{}, diag
							}
							if len(ex.Args) != spec.nArgs {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("capability method %s.%s expects %d argument(s), got %d", vi.ty.Name, methName, spec.nArgs, len(ex.Args)),
								}
							}
							for _, a := range ex.Args {
								aty, err := c.checkExpr(a.Expr)
								if err != nil {
									return TypeRef{}, err
								}
								if vi.ty.Name == "Spawn" && methName == "run" {
									if err := c.checkThreadSpawnArg(a, aty, "Spawn.run"); err != nil {
										return TypeRef{}, err
									}
								}
							}
							return spec.ret, nil
						}
						if iface, isIface := c.ifaces[vi.ty.Name]; isIface {
							if c.cur != nil && (c.cur.Attr == "pure" || c.cur.Attr == "kernel") {
								return TypeRef{}, &Diagnostic{
									ErrorCode:     "E106_IMPURE_EFFECT",
									File:          c.file,
									Span:          ex.Span,
									Message:       fmt.Sprintf("@%s function %q cannot invoke interface method %s.%s (dynamic dispatch may perform side effects)", c.cur.Attr, c.cur.Name, iface.Name, methName),
									SuggestedEdit: "call a concrete pure function instead of an interface method inside `@" + c.cur.Attr + "`",
								}
							}
							var im *IfaceMethod
							for idx := range iface.Methods {
								if iface.Methods[idx].Name == methName {
									im = &iface.Methods[idx]
									break
								}
							}
							if im == nil {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("interface %q has no method %q", iface.Name, methName),
								}
							}
							if len(ex.Args) != len(im.Params) {
								return TypeRef{}, &Diagnostic{
									ErrorCode: "E200_TYPE_ERROR",
									File:      c.file,
									Span:      ex.Span,
									Message:   fmt.Sprintf("method %s.%s expects %d arguments, got %d", iface.Name, methName, len(im.Params), len(ex.Args)),
								}
							}
							for ai, a := range ex.Args {
								aty, err := c.checkExpr(a.Expr)
								if err != nil {
									return TypeRef{}, err
								}
								if (aty.Scoped || (aty.Name == "Func" && aty.NonSend)) && !im.Params[ai].Type.Scoped {
									if err := c.checkNotScopedEscape(aty, a.Span, fmt.Sprintf("interface call %s.%s", iface.Name, methName)); err != nil {
										return TypeRef{}, err
									}
								}
								if err := c.checkIfaceSatisfied(aty, im.Params[ai].Type.Name, a.Span); err != nil {
									return TypeRef{}, err
								}
								if err := c.checkAssignType(aty, im.Params[ai].Type, a.Span, fmt.Sprintf("argument %d of %s.%s", ai+1, iface.Name, methName)); err != nil {
									return TypeRef{}, err
								}
							}
							return im.RetType, nil
						}
						targetName := vi.ty.Name + "." + methName
						if vi.ty.Name == "Ref" {
							targetName = "Ref_" + vi.ty.DType + "." + methName
						}
						mfn, ok2 := c.funcs[targetName]
						if !ok2 && vi.ty.Name == "Ref" {
							targetName = vi.ty.DType + "." + methName
							mfn, ok2 = c.funcs[targetName]
						}
						if !ok2 {
							// Also search package-qualified imported methods `<pkg>.<Type>.<method>`.
							suffix := "." + targetName
							for fnName, cand := range c.funcs {
								if cand.Recv != nil && strings.HasSuffix(fnName, suffix) {
									mfn = cand
									targetName = fnName
									ok2 = true
									break
								}
							}
						}
						if !ok2 {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E200_TYPE_ERROR",
								File:      c.file,
								Span:      ex.Span,
								Message:   fmt.Sprintf("type %q has no method %q", vi.ty.Name, methName),
							}
						}
						if mfn.Params[0].Mode == ModeMut && !vi.mutable {
							return TypeRef{}, &Diagnostic{
								ErrorCode:     "E103_IMMUTABLE_MUT",
								File:          c.file,
								Span:          ex.Span,
								Message:       fmt.Sprintf("cannot call mut method %q on immutable binding %q", methName, recvName),
								SuggestedEdit: fmt.Sprintf("declare %q with `var` or pass `mut %s`", recvName, recvName),
							}
						}
						ex.Callee = targetName
						ex.Args = append([]CallArg{{
							Mode: mfn.Params[0].Mode,
							Expr: &IdentExpr{Name: recvName, Span: ex.Span},
							Span: ex.Span,
						}}, ex.Args...)
					}
				}
			}
		}

		// Check aliasing across arguments in the same call (handles plain vars,
		// field projections, and slice/map indexing via place-path overlap).
		type borrowedPlace struct {
			root string
			segs []string
			span Span
		}
		var mutBorrowed []borrowedPlace
		var anyBorrowed []borrowedPlace
		argTypes := make([]TypeRef, 0, len(ex.Args))
		argCapsCap := make([]bool, 0, len(ex.Args))

		args := ex.Args
		calleeFn := c.funcs[ex.Callee]

		for i, arg := range args {
			effMode := arg.Mode
			if calleeFn != nil && i < len(calleeFn.Params) {
				if calleeFn.Params[i].Mode == ModeMut {
					effMode = ModeMut
				} else if calleeFn.Params[i].Mode == ModeSink {
					effMode = ModeSink
				}
			}
			if root, segs, ok := checkerPlacePath(arg.Expr); ok {
				place := borrowedPlace{root: root, segs: segs, span: arg.Span}
				placeLabel := formatPlacePath(root, segs)
				if effMode == ModeMut && (calleeFn == nil || c.cur == nil || calleeFn.Pkg == c.cur.Pkg) {
					if vi, exists := c.vars[root]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E103_IMMUTABLE_MUT",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("cannot pass immutable binding %q to `mut` parameter of %q", placeLabel, ex.Callee),
							SuggestedEdit: fmt.Sprintf("declare %q with `var` or `mut`", root),
						}
					}
				}
				if effMode == ModeMut || effMode == ModeSink {
					for _, prev := range mutBorrowed {
						if checkerPlacesOverlap(root, segs, prev.root, prev.segs) {
							return TypeRef{}, &Diagnostic{
								ErrorCode:     "E102_MUT_ALIAS",
								File:          c.file,
								Span:          arg.Span,
								Message:       fmt.Sprintf("cannot pass overlapping mutable/move borrow `mut %s` in the same call (first borrow at col %d)", placeLabel, prev.span.Col),
								SuggestedEdit: fmt.Sprintf("pass distinct variables or non-overlapping fields instead of %s", placeLabel),
							}
						}
					}
					if vi, exists := c.vars[root]; exists && (vi.lockedMut || vi.lockedRead) {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E102_MUT_ALIAS",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("cannot mutably borrow %q while projected by an active `with` block", placeLabel),
							SuggestedEdit: "mutate through the `with mut` projection variable or wait until the `with` block ends",
						}
					}
					for _, prev := range anyBorrowed {
						if checkerPlacesOverlap(root, segs, prev.root, prev.segs) {
							return TypeRef{}, &Diagnostic{
								ErrorCode:     "E102_MUT_ALIAS",
								File:          c.file,
								Span:          arg.Span,
								Message:       fmt.Sprintf("cannot mutably borrow %q while already borrowed at col %d", placeLabel, prev.span.Col),
								SuggestedEdit: "separate reads from mutable borrows",
							}
						}
					}
					mutBorrowed = append(mutBorrowed, place)
					anyBorrowed = append(anyBorrowed, place)
				} else if effMode == ModeBorrow || effMode == ModeValue {
					for _, prev := range mutBorrowed {
						if checkerPlacesOverlap(root, segs, prev.root, prev.segs) {
							return TypeRef{}, &Diagnostic{
								ErrorCode: "E102_MUT_ALIAS",
								File:      c.file,
								Span:      arg.Span,
								Message:   fmt.Sprintf("cannot borrow %q while mutably borrowed at col %d", placeLabel, prev.span.Col),
							}
						}
					}
					anyBorrowed = append(anyBorrowed, place)
				}
			}

			if c.inGhost && (effMode == ModeMut || effMode == ModeSink) {
				if root, _, ok := checkerPlacePath(arg.Expr); ok {
					if vi, exists := c.vars[root]; exists && !vi.ghost {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E306_GHOST_INTERFERENCE",
							File:          c.file,
							Span:          arg.Span,
							Message:       fmt.Sprintf("ghost code cannot pass non-ghost variable %q as `mut`/`sink`", root),
							SuggestedEdit: "pass non-ghost values by value/borrow in ghost code, or mutate only `ghost var` bindings",
						}
					}
				}
			}
			c.lastFnCaptures = nil
			c.lastCapturesCap = false
			c.lastMaxCaptureDepth = 0
			prevArgGhost := c.inGhost
			if calleeFn != nil && i < len(calleeFn.Params) && calleeFn.Params[i].Ghost {
				c.inGhost = true
			}
			ty, err := c.checkExpr(arg.Expr)
			c.inGhost = prevArgGhost
			if err != nil {
				return TypeRef{}, err
			}
			argTypes = append(argTypes, ty)
			argCapsCap = append(argCapsCap, c.lastCapturesCap)

			// Apply move semantics for `sink`
			if effMode == ModeSink {
				if id, ok := arg.Expr.(*IdentExpr); ok {
					if vi, exists := c.vars[id.Name]; exists {
						vi.moved = true
						vi.movedAt = arg.Span
					}
				}
			}
		}

		if idx := strings.IndexByte(ex.Callee, '.'); idx > 0 {
			if ed, ok := c.enums[ex.Callee[:idx]]; ok {
				vName := ex.Callee[idx+1:]
				for _, v := range ed.Variants {
					if v.Name == vName {
						if !v.HasType {
							return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
								Message: fmt.Sprintf("unit variant %s.%s takes no arguments", ed.Name, v.Name)}
						}
						if len(args) != 1 {
							return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
								Message: fmt.Sprintf("enum variant %s.%s expects 1 payload argument, got %d", ed.Name, v.Name, len(args))}
						}
						if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, fmt.Sprintf("enum payload %s.%s", ed.Name, v.Name)); err != nil {
							return TypeRef{}, err
						}
						if err := c.checkIfaceSatisfied(argTypes[0], v.Type.Name, args[0].Span); err != nil {
							return TypeRef{}, err
						}
						if err := c.checkAssignType(argTypes[0], v.Type, args[0].Span, fmt.Sprintf("payload of %s.%s", ed.Name, v.Name)); err != nil {
							return TypeRef{}, err
						}
						return TypeRef{Name: ed.Name, Span: ex.Span}, nil
					}
				}
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("enum %q has no variant %q", ed.Name, vName)}
			}
		}
		if fn, ok := c.funcs[ex.Callee]; ok {
			if fn.Ghost && !c.inGhost && !c.inSpecExpr {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ghost/lemma function %q cannot be used in a non-ghost expression", fn.Name),
					SuggestedEdit: "call lemmas as standalone statements or inside `ghost { ... }` / contracts",
				}
			}
			if c.inGhost && fn.ExternABI != "" {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E306_GHOST_INTERFERENCE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ghost code cannot call extern %q function %q", fn.ExternABI, fn.Name),
					SuggestedEdit: "only call pure functions or lemmas inside ghost code",
				}
			}
			if c.strictCaps && fn.ExternABI != "" {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("ambient extern %q call %q is forbidden in strict capability mode", fn.ExternABI, fn.Name),
					SuggestedEdit: "use capability tickets instead of ambient FFI in strict capability mode",
				}
			}
			if err := c.mutBoundary(fn, args); err != nil {
				return TypeRef{}, err
			}
			for i, at := range argTypes {
				if i >= len(fn.Params) {
					break
				}
				pt := fn.Params[i].Type
				if isCapType(pt.Name) && at.Name != pt.Name {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_FORGE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("argument %d of %s requires capability ticket %q, got %q", i+1, fn.Name, pt.Name, at.Name),
						SuggestedEdit: fmt.Sprintf("pass a valid %q capability ticket derived from `main(os OS)`", pt.Name),
					}
				}
				isAutoDerefRecv := i == 0 && fn.Recv != nil && at.Name == "Ref" && at.DType == pt.Name
				if !isAutoDerefRecv {
					if err := c.checkAssignType(at, pt, args[i].Span, fmt.Sprintf("argument %d of %s", i+1, fn.Name)); err != nil {
						return TypeRef{}, err
					}
				}
				if err := c.checkIfaceSatisfied(at, pt.Name, args[i].Span); err != nil {
					return TypeRef{}, err
				}
				if at.Scoped && !pt.Scoped {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E105_SCOPED_ESCAPE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("cannot pass scoped function value to non-scoped parameter %q of %s", fn.Params[i].Name, fn.Name),
						SuggestedEdit: fmt.Sprintf("declare parameter %q as `scoped func(...)`", fn.Params[i].Name),
					}
				}
				if at.Name == "Func" && at.NonSend && !pt.Scoped {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
						File:          c.file,
						Span:          args[i].Span,
						Message:       fmt.Sprintf("cannot pass closure capturing non-thread-safe state (Ref[T]) to parameter %q of %s", fn.Params[i].Name, fn.Name),
						SuggestedEdit: fmt.Sprintf("declare parameter %q as `scoped func(...)` or avoid capturing `Ref[T]`", fn.Params[i].Name),
					}
				}
				if c.strictCaps && i < len(argCapsCap) && argCapsCap[i] {
					calleeHasCap := false
					for _, cp := range fn.Params {
						if c.typeContainsCap(cp.Type, nil) {
							calleeHasCap = true
							break
						}
					}
					if !calleeHasCap {
						return TypeRef{}, &Diagnostic{
							ErrorCode:     "E107_CAPABILITY_MISSING",
							File:          c.file,
							Span:          args[i].Span,
							Message:       fmt.Sprintf("cannot smuggle capability-capturing closure into capability-free function %q in strict capability mode", fn.Name),
							SuggestedEdit: fmt.Sprintf("pass the capability explicitly to %q instead of capturing it inside a closure", fn.Name),
						}
					}
				}
			}
			if c.resolvedCalls != nil {
				c.resolvedCalls[ex] = fn
			}
			return fn.RetType, nil
		}
		if vi, ok := c.vars[ex.Callee]; ok && vi.ty.Name == "Func" {
			if c.cur != nil && (c.cur.Attr == "pure" || c.cur.Attr == "kernel") {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E106_IMPURE_EFFECT",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("@%s function %q cannot invoke indirect function value %q", c.cur.Attr, c.cur.Name, ex.Callee),
					SuggestedEdit: "call a concrete pure function directly or drop `@" + c.cur.Attr + "`",
				}
			}
			if err := c.checkClosureNotLocked(vi, ex.Callee, ex.Span); err != nil {
				return TypeRef{}, err
			}
			if len(argTypes) != len(vi.ty.FnParams) {
				return TypeRef{}, &Diagnostic{
					ErrorCode: "E200_TYPE_ERROR",
					File:      c.file,
					Span:      ex.Span,
					Message:   fmt.Sprintf("function value %q expects %d arguments, got %d", ex.Callee, len(vi.ty.FnParams), len(argTypes)),
				}
			}
			for i, at := range argTypes {
				if (at.Scoped || (at.Name == "Func" && at.NonSend)) && !vi.ty.FnParams[i].Scoped {
					return TypeRef{}, c.checkNotScopedEscape(at, args[i].Span, "non-scoped function call")
				}
				if err := c.checkAssignType(at, vi.ty.FnParams[i], args[i].Span, fmt.Sprintf("argument %d of %s", i+1, ex.Callee)); err != nil {
					return TypeRef{}, err
				}
			}
			if vi.ty.FnRet != nil {
				return *vi.ty.FnRet, nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		if !strings.HasPrefix(ex.Callee, "idmap_") {
			for i, at := range argTypes {
				if at.Name == "IdMap" {
					return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
						Message: fmt.Sprintf("IdMap cannot be passed to %s: only idmap_* builtins accept it (no conversion or address)", ex.Callee)}
				}
			}
		}
		if mk := strings.TrimPrefix(ex.Callee, "make_slice_"); strings.HasPrefix(ex.Callee, "make_") &&
			idmapInContainer(TypeRef{Name: "Slice", DType: mk[strings.IndexByte(mk, ':')+1:]}) {
			return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
				Message: "IdMap cannot be an element of a slice, map or channel"}
		}
		if c.inGhost && isImpureBuiltin(ex.Callee) {
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E306_GHOST_INTERFERENCE",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("ghost code cannot call impure builtin %q", ex.Callee),
				SuggestedEdit: "only call pure builtins or ghost/lemma functions inside ghost code",
			}
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			elemKey := strings.TrimPrefix(ex.Callee, "make_slice_")
			elemTy := c.elemTypeFromKey(elemKey, ex.Span)
			for i, at := range argTypes {
				if err := c.checkIntIndex(at, args[i].Span, "slice length"); err != nil {
					return TypeRef{}, err
				}
			}
			if c.typeContainsCap(elemTy, nil) {
				// Allow only empty make([]Cap, 0) since zero-length slices create no zero-initialized tickets.
				isZeroLen := len(args) == 1
				if isZeroLen {
					if il, ok := args[0].Expr.(*IntLitExpr); !ok || il.Unsigned || il.Val != 0 {
						isZeroLen = false
					}
				}
				if !isZeroLen {
					return TypeRef{}, &Diagnostic{
						ErrorCode:     "E107_CAPABILITY_FORGE",
						File:          c.file,
						Span:          ex.Span,
						Message:       fmt.Sprintf("cannot zero-initialize slice of capability-bearing type %q via make([]%s, ...)", elemKey, elemKey),
						SuggestedEdit: "construct an empty slice `make([]T, 0)` and push legitimately obtained capability tickets",
					}
				}
			}
			return TypeRef{Name: "Slice", DType: elemKey, Span: ex.Span}, nil
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			mapKey := strings.TrimPrefix(ex.Callee, "make_map:")
			valTy := c.mapValType(mapKey, ex.Span)
			if c.typeContainsCap(valTy, nil) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot create Map with capability-bearing value type %q (missing-key lookups would forge zero-initialized tickets)", valTy.Name),
					SuggestedEdit: "store capability tickets in explicit struct fields or function parameters rather than Map values",
				}
			}
			return TypeRef{Name: "Map", DType: mapKey, Span: ex.Span}, nil
		}
		if strings.HasPrefix(ex.Callee, "make_chan:") {
			elemKey := strings.TrimPrefix(ex.Callee, "make_chan:")
			elemTy := c.elemTypeFromKey(elemKey, ex.Span)
			for i, at := range argTypes {
				if err := c.checkIntIndex(at, args[i].Span, "channel capacity"); err != nil {
					return TypeRef{}, err
				}
			}
			if c.typeContainsCap(elemTy, nil) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot create Chan of capability-bearing type %q (receiving from a closed channel would forge a zero-initialized ticket)", elemKey),
					SuggestedEdit: "pass capability tickets directly to spawned closures or wrap in a checked option",
				}
			}
			if err := c.checkSendType(elemTy, ex.Span, "Chan["+elemKey+"]"); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "Chan", DType: elemKey, Span: ex.Span}, nil
		}
		if strings.HasPrefix(ex.Callee, "make_mutex:") {
			elemKey := strings.TrimPrefix(ex.Callee, "make_mutex:")
			elemTy := c.elemTypeFromKey(elemKey, ex.Span)
			if len(argTypes) >= 1 {
				if err := c.checkAssignType(argTypes[0], elemTy, args[0].Span, "Mutex initial value"); err != nil {
					return TypeRef{}, err
				}
			}
			if len(argTypes) == 0 && c.typeContainsCap(elemTy, nil) {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_FORGE",
					File:          c.file,
					Span:          ex.Span,
					Message:       fmt.Sprintf("cannot zero-initialize Mutex of capability-bearing type %q without an initial value", elemKey),
					SuggestedEdit: "provide a legitimately obtained capability value to `make(Mutex[T], init)`",
				}
			}
			if err := c.checkSendType(elemTy, ex.Span, "Mutex["+elemKey+"]"); err != nil {
				return TypeRef{}, err
			}
			if len(argTypes) >= 1 {
				if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, "Mutex["+elemKey+"]"); err != nil {
					return TypeRef{}, err
				}
				if err := c.checkSendType(argTypes[0], args[0].Span, "Mutex["+elemKey+"]"); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "Mutex", DType: elemKey, Span: ex.Span}, nil
		}
		if c.strictCaps && isAmbientImpureBuiltin(ex.Callee) {
			ticket := capTicketForBuiltin(ex.Callee)
			fnName := "this function"
			if c.cur != nil && c.cur.Name != "" {
				fnName = c.cur.Name
			}
			return TypeRef{}, &Diagnostic{
				ErrorCode:     "E107_CAPABILITY_MISSING",
				File:          c.file,
				Span:          ex.Span,
				Message:       fmt.Sprintf("ambient side-effect builtin %q is forbidden in strict capability mode (requires %s ticket)", ex.Callee, ticket),
				SuggestedEdit: fmt.Sprintf("accept a %s capability parameter in %s instead of calling ambient %q", ticket, fnName, ex.Callee),
			}
		}
		if d := c.checkRefBuiltinArgs(ex.Callee, args, argTypes); d != nil {
			return TypeRef{}, d
		}
		if d := c.checkBuiltinMutTarget(ex.Callee, args); d != nil {
			return TypeRef{}, d
		}
		switch ex.Callee {
		case "new":
			if len(argTypes) != 1 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "new(...) expects 1 struct literal argument"}
			}
			if err := c.checkNotScopedEscape(argTypes[0], args[0].Span, "new(...)"); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "Ref", DType: argTypes[0].Name, Span: ex.Span}, nil
		case "is_nil":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "str_cmp":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "args_get", "str_concat", "str_slice", "i64_to_str", "bytes_to_str", "sha256_hex", "ed25519_pubkey", "ed25519_sign", "tcp_read", "file_read_text", "chan_recv_str", "env_get":
			return TypeRef{Name: "str", Span: ex.Span}, nil
		case "env_has":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "sig_trap_shutdown", "sig_shutdown_requested", "file_rename", "file_remove", "dir_mkdir_all":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "thread_spawn":
			if len(argTypes) >= 1 {
				if err := c.checkThreadSpawnArg(args[0], argTypes[0], "thread_spawn"); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_send", "chan_try_send":
			if len(argTypes) != 2 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("%s expects (Chan[T], T)", ex.Callee)}
			}
			if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, ex.Callee); err != nil {
				return TypeRef{}, err
			}
			if err := c.checkSendType(argTypes[1], args[1].Span, ex.Callee); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "idmap_new":
			if len(argTypes) != 0 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "idmap_new expects no arguments"}
			}
			return TypeRef{Name: "IdMap", Span: ex.Span}, nil
		case "idmap_len":
			if len(argTypes) != 1 || argTypes[0].Name != "IdMap" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "idmap_len expects (IdMap)"}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "idmap_put", "idmap_get":
			want := 2
			sig := "idmap_get expects (IdMap, Ref[T])"
			if ex.Callee == "idmap_put" {
				want, sig = 3, "idmap_put expects (mut IdMap, Ref[T], i64)"
			}
			if len(argTypes) != want || argTypes[0].Name != "IdMap" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span, Message: sig}
			}
			if argTypes[1].Name != "Ref" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[1].Span,
					Message:       fmt.Sprintf("%s key must be a heap reference Ref[T], got %s", ex.Callee, formatTypeRefShort(argTypes[1])),
					SuggestedEdit: "allocate the key with new(T{...}); IdMap compares object identity, not values"}
			}
			if ex.Callee == "idmap_get" {
				if c.multiInit == Expr(ex) {
					return TypeRef{Name: "i64", Span: ex.Span}, nil
				}
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "idmap_get returns (i64, bool); bind both results: v, ok := idmap_get(m, r)"}
			}
			if !isIntType(argTypes[2].Name) {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[2].Span,
					Message: fmt.Sprintf("idmap_put value must be i64, got %s", formatTypeRefShort(argTypes[2]))}
			}
			id := rootIdent(args[0].Expr)
			if _, isCall := args[0].Expr.(*CallExpr); id == nil || isCall {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[0].Span,
					Message: "idmap_put needs a mutable variable or field, not a temporary value"}
			}
			if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
				return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
					Message: fmt.Sprintf("cannot mutate immutable IdMap %q", id.Name)}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_recv", "chan_try_recv":
			if len(argTypes) != 1 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("%s expects (Chan[T])", ex.Callee)}
			}
			return c.elemTypeFromKey(argTypes[0].DType, ex.Span), nil
		case "chan_recv_timeout":
			if len(argTypes) != 2 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "chan_recv_timeout expects (Chan[T], timeout_ms i64)"}
			}
			return c.elemTypeFromKey(argTypes[0].DType, ex.Span), nil
		case "chan_len":
			if len(argTypes) != 1 || argTypes[0].Name != "Chan" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "chan_len expects (Chan[T])"}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_close":
			if c.strictCaps && (len(argTypes) != 1 || argTypes[0].Name != "Chan") {
				return TypeRef{}, &Diagnostic{
					ErrorCode:     "E107_CAPABILITY_MISSING",
					File:          c.file,
					Span:          ex.Span,
					Message:       "ambient chan_close(i64) is forbidden in strict capability mode; pass a typed Chan[T] handle",
					SuggestedEdit: "use a typed `Chan[T]` handle with `chan_close(ch)`",
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "chan_select":
			if len(argTypes) < 2 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "chan_select expects (timeout_ms i64, ch0 Chan[T0], ...)"}
			}
			for i := 1; i < len(argTypes); i++ {
				if argTypes[i].Name != "Chan" {
					return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: args[i].Span,
						Message: fmt.Sprintf("chan_select argument %d must be Chan[T], got %s", i, argTypes[i].Name)}
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "mutex_get":
			if len(argTypes) != 1 || argTypes[0].Name != "Mutex" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "mutex_get expects (Mutex[T])"}
			}
			return c.elemTypeFromKey(argTypes[0].DType, ex.Span), nil
		case "mutex_set":
			if len(argTypes) != 2 || argTypes[0].Name != "Mutex" {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: "mutex_set expects (Mutex[T], T)"}
			}
			if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "mutex_set"); err != nil {
				return TypeRef{}, err
			}
			if err := c.checkSendType(argTypes[1], args[1].Span, "mutex_set"); err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "ed25519_verify", "proof_assert", "unfold", "fold":
			if ex.Callee == "proof_assert" {
				for _, a := range ex.Args {
					if err := c.checkContractExprPurity(a.Expr, "proof_assert", nil); err != nil {
						return TypeRef{}, err
					}
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "unchanged", "has", "owns", "reads", "ownsAll", "readsAll":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "ite":
			if len(argTypes) >= 2 {
				return argTypes[1], nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "old", "declassify":
			if len(argTypes) >= 1 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "make_map_str_i64":
			return TypeRef{Name: "Map", DType: "str:i64", Span: ex.Span}, nil
		case "make_map_str_str":
			return TypeRef{Name: "Map", DType: "str:str", Span: ex.Span}, nil
		case "map_set", "map_del":
			if len(args) >= 1 {
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
							Message: fmt.Sprintf("cannot mutate immutable map %q", id.Name)}
					}
				}
			}
			if ex.Callee == "map_set" && len(argTypes) >= 3 {
				if err := c.checkNotScopedEscape(argTypes[2], args[2].Span, "map_set"); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_get":
			if len(argTypes) >= 1 && argTypes[0].Name == "Map" {
				return c.mapValType(argTypes[0].DType, ex.Span), nil
			}
			if len(argTypes) >= 1 && argTypes[0].Name == "" {
				return TypeRef{}, nil // map of unknown type (e.g. from an unresolved callee)
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "map_keys":
			if len(argTypes) >= 1 && argTypes[0].Name == "Map" && strings.HasPrefix(argTypes[0].DType, "i64:") {
				return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
			}
			return TypeRef{Name: "Slice", DType: "str", Span: ex.Span}, nil
		case "map_has":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "make_slice_u8", "slice_u8", "str_to_bytes", "file_pread", "csprng_bytes":
			return TypeRef{Name: "Slice", DType: "u8", Span: ex.Span}, nil
		case "make_slice_i64", "slice_i64":
			return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
		case "make_slice_f32", "slice_f32":
			return TypeRef{Name: "Slice", DType: "f32", Span: ex.Span}, nil
		case "make_slice_str", "slice_str", "dir_list":
			return TypeRef{Name: "Slice", DType: "str", Span: ex.Span}, nil
		case "append":
			if len(argTypes) != 2 {
				return TypeRef{}, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: ex.Span,
					Message: fmt.Sprintf("append expects 2 arguments (slice, value), got %d", len(argTypes))}
			}
			if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "append"); err != nil {
				return TypeRef{}, err
			}
			if argTypes[0].Name == "Slice" {
				if err := c.checkIfaceSatisfied(argTypes[1], argTypes[0].DType, args[1].Span); err != nil {
					return TypeRef{}, err
				}
			}
			return argTypes[0], nil
		case "push":
			if len(args) >= 1 {
				if id := rootIdent(args[0].Expr); id != nil {
					if vi, exists := c.vars[id.Name]; exists && !vi.mutable {
						return TypeRef{}, &Diagnostic{ErrorCode: "E103_IMMUTABLE_MUT", File: c.file, Span: args[0].Span,
							Message: fmt.Sprintf("cannot push into immutable slice %q", id.Name)}
					}
				}
			}
			if len(argTypes) >= 2 {
				if err := c.checkNotScopedEscape(argTypes[1], args[1].Span, "push"); err != nil {
					return TypeRef{}, err
				}
			}
			if len(argTypes) >= 2 && argTypes[0].Name == "Slice" {
				if err := c.checkIfaceSatisfied(argTypes[1], argTypes[0].DType, args[1].Span); err != nil {
					return TypeRef{}, err
				}
			}
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		case "file_read_bytes":
			return TypeRef{Name: "Slice", DType: "i64", Span: ex.Span}, nil
		case "rsqrt", "sqrt", "exp", "log", "cos", "sin":
			if len(argTypes) == 1 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		case "pow":
			if len(argTypes) == 2 {
				return argTypes[0], nil
			}
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		case "f32", "f64", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
			return TypeRef{Name: ex.Callee, Span: ex.Span}, nil
		case "f32_from_bits":
			return TypeRef{Name: "f32", Span: ex.Span}, nil
		case "f64_from_bits", "str_to_f64", "f64_nan", "f64_inf":
			return TypeRef{Name: "f64", Span: ex.Span}, nil
		case "f64_to_str":
			return TypeRef{Name: "str", Span: ex.Span}, nil
		case "f64_is_nan", "f64_is_inf":
			return TypeRef{Name: "bool", Span: ex.Span}, nil
		case "f32_to_bits", "f64_to_bits", "print_f64", "wrap_add", "wrap_sub", "wrap_mul":
			return TypeRef{Name: "i64", Span: ex.Span}, nil
		}
		// Unresolved plain callee (e.g. defined in a sibling file): unknown type.
		// Codegen refuses it, and contract clauses refuse unknown operands.
		if !isKnownBuiltin(ex.Callee) && !strings.Contains(ex.Callee, ".") {
			return TypeRef{}, nil
		}
		return TypeRef{Name: "i64", Span: ex.Span}, nil
	}
	return TypeRef{}, nil
}

// specMapIndex types `m[k]` in a contract clause (spec-only map lookup):
// the key must be assignable to the map's key type.
func (c *Checker) specMapIndex(mty, kty TypeRef, sp Span) (TypeRef, *Diagnostic) {
	kv := strings.SplitN(mty.DType, ":", 2)
	if err := c.checkAssignType(kty, c.elemTypeFromKey(kv[0], sp), sp, "map key in contract"); err != nil {
		return TypeRef{}, err
	}
	return c.mapValType(mty.DType, sp), nil
}

// indexableVar resolves a live Slice or (for reads) str binding used with x[i].
func (c *Checker) indexableVar(name string, sp Span, write bool) (*varInfo, *Diagnostic) {
	vi, ok := c.vars[name]
	if !ok {
		return nil, &Diagnostic{ErrorCode: "E100_UNBOUND_VAR", File: c.file, Span: sp,
			Message: fmt.Sprintf("undefined variable %q", name)}
	}
	if vi.moved {
		return nil, &Diagnostic{ErrorCode: "E101_USE_AFTER_MOVE", File: c.file, Span: sp,
			Message: fmt.Sprintf("use of moved variable %q (moved at line %d)", name, vi.movedAt.Line)}
	}
	if vi.ty.Name == "Slice" || (!write && vi.ty.Name == "str") {
		return vi, nil
	}
	return nil, &Diagnostic{ErrorCode: "E200_TYPE_ERROR", File: c.file, Span: sp,
		Message: fmt.Sprintf("cannot index %q of type %s", name, vi.ty.Name)}
}

// mutBoundary: a `mut` param of another package's fn needs an explicit
// `mut v` arg, and v must be mutable here (a `var` or our own `mut` param).
func (c *Checker) mutBoundary(fn *FnDecl, args []CallArg) *Diagnostic {
	if c.cur == nil || fn.Pkg == c.cur.Pkg {
		return nil
	}
	for i, prm := range fn.Params {
		if prm.Mode != ModeMut || i >= len(args) {
			continue
		}
		a := args[i]
		if a.Mode != ModeMut {
			return &Diagnostic{ErrorCode: "E104_MUT_BOUNDARY", File: c.file, Span: a.Span,
				Message:       fmt.Sprintf("%s mutates parameter %q across a package boundary; the call must say `mut`", fn.Name, prm.Name),
				SuggestedEdit: "pass the argument as `mut <var>`"}
		}
		var vi *varInfo
		if id := rootIdent(a.Expr); id != nil {
			vi = c.vars[id.Name]
		}
		if vi == nil || !vi.mutable {
			return &Diagnostic{ErrorCode: "E104_MUT_BOUNDARY", File: c.file, Span: a.Span,
				Message:       fmt.Sprintf("only a `var` or `mut` binding can be lent as `mut` to %s", fn.Name),
				SuggestedEdit: "copy the value into a `var` and pass `mut` of that"}
		}
	}
	return nil
}

// checkerPlacePath decomposes an addressable place expression (`x`, `b.items`,
// `xs[0].name`, etc.) into its root variable name and projection segments.
// Index expressions map to a wildcard segment "[]" so two indices into the same
// container are conservatively treated as potentially overlapping.
func checkerPlacePath(e Expr) (string, []string, bool) {
	switch x := e.(type) {
	case *IdentExpr:
		return x.Name, nil, true
	case *FieldExpr:
		root, segs, ok := checkerPlacePath(x.X)
		if !ok {
			return "", nil, false
		}
		return root, append(segs, "."+x.Field), true
	case *IndexExpr:
		if x.BaseExpr != nil {
			root, segs, ok := checkerPlacePath(x.BaseExpr)
			if !ok {
				return "", nil, false
			}
			return root, append(segs, "[]"), true
		}
		if x.Base != "" {
			return x.Base, []string{"[]"}, true
		}
		return "", nil, false
	default:
		return "", nil, false
	}
}

// checkerPlacesOverlap reports whether two place paths may refer to overlapping
// storage (identical path, one is a prefix of the other, or both index into the
// same container). Disjoint struct fields (e.g. `b.x` and `b.y`) do not overlap.
func checkerPlacesOverlap(r1 string, s1 []string, r2 string, s2 []string) bool {
	if r1 != r2 {
		return false
	}
	n := len(s1)
	if len(s2) < n {
		n = len(s2)
	}
	for i := 0; i < n; i++ {
		if s1[i] == "[]" || s2[i] == "[]" {
			continue
		}
		if s1[i] != s2[i] {
			return false
		}
	}
	return true
}

func formatPlacePath(root string, segs []string) string {
	var b strings.Builder
	b.WriteString(root)
	for _, s := range segs {
		b.WriteString(s)
	}
	return b.String()
}

// typeIsNonSend reports whether a value of type ty cannot safely cross thread
// boundaries (Ref[T], interfaces that may wrap Ref[T], non-Send/scoped closures,
// or containers/structs/enums transitively containing any of the above).
func (c *Checker) typeIsNonSend(ty TypeRef, seen map[string]bool) (bool, string) {
	if ty.Scoped || ty.NonSend {
		return true, "closure capturing non-thread-safe state"
	}
	if ty.Name == "Ref" {
		if ty.DType != "" {
			return true, "Ref[" + ty.DType + "]"
		}
		return true, "Ref"
	}
	if ty.Name == "IdMap" {
		return true, "IdMap (holds Ref keys)"
	}
	if ty.Name == "Slice" && ty.DType != "" {
		return c.typeIsNonSend(c.elemTypeFromKey(ty.DType, ty.Span), seen)
	}
	if ty.Name == "Map" && ty.DType != "" {
		return c.typeIsNonSend(c.mapValType(ty.DType, ty.Span), seen)
	}
	if _, isIface := c.ifaces[ty.Name]; isIface {
		return true, "interface " + ty.Name
	}
	if sd, ok := c.structs[ty.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["S:"+sd.Name] {
			return false, ""
		}
		seen["S:"+sd.Name] = true
		for _, fld := range sd.Fields {
			if ns, why := c.typeIsNonSend(fld.Type, seen); ns {
				return true, fmt.Sprintf("%s.%s (%s)", sd.Name, fld.Name, why)
			}
		}
	}
	if ed, ok := c.enums[ty.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["E:"+ed.Name] {
			return false, ""
		}
		seen["E:"+ed.Name] = true
		for _, v := range ed.Variants {
			if v.HasType {
				if ns, why := c.typeIsNonSend(v.Type, seen); ns {
					return true, fmt.Sprintf("%s.%s (%s)", ed.Name, v.Name, why)
				}
			}
		}
	}
	return false, ""
}

func (c *Checker) exprIsKnownSendFn(e Expr, ty TypeRef) bool {
	if ty.Scoped || ty.NonSend {
		return false
	}
	switch x := e.(type) {
	case *FnLitExpr:
		return true
	case *IdentExpr:
		if vi, ok := c.vars[x.Name]; ok {
			return vi.isKnownSendFn && !vi.nonSend && len(vi.capturedByRef) == 0
		}
		if _, isFn := c.funcs[x.Name]; isFn {
			return true
		}
	}
	return false
}

func (c *Checker) checkSendType(ty TypeRef, sp Span, where string) *Diagnostic {
	if ns, why := c.typeIsNonSend(ty, nil); ns {
		return &Diagnostic{
			ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
			File:          c.file,
			Span:          sp,
			Message:       fmt.Sprintf("cannot share non-thread-safe type %s via %s (Ref[T] is single-thread shared mutable state)", why, where),
			SuggestedEdit: "store owned values directly inside `Mutex[T]` or send value copies over `Chan[T]` instead of sharing `Ref[T]` across threads",
		}
	}
	return nil
}

func (c *Checker) checkThreadSpawnArg(arg CallArg, aty TypeRef, where string) *Diagnostic {
	if fl, ok := arg.Expr.(*FnLitExpr); ok {
		for _, capInfo := range fl.Captures {
			if capInfo.ByRef {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          arg.Span,
					Message:       fmt.Sprintf("%s closure cannot capture mutable stack variable %q by reference across threads", where, capInfo.Name),
					SuggestedEdit: fmt.Sprintf("wrap shared mutable state in `Mutex[T]` or pass messages through `Chan[T]` instead of mutating %q directly", capInfo.Name),
				}
			}
			if ns, why := c.typeIsNonSend(capInfo.Ty, nil); ns {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          arg.Span,
					Message:       fmt.Sprintf("%s closure cannot capture non-thread-safe variable %q (%s) across threads", where, capInfo.Name, why),
					SuggestedEdit: fmt.Sprintf("wrap shared state in `Mutex[T]` or pass values through `Chan[T]` instead of sharing %q across threads", capInfo.Name),
				}
			}
			if outerVi, ok2 := c.vars[capInfo.Name]; ok2 && outerVi.nonSend {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          arg.Span,
					Message:       fmt.Sprintf("%s closure cannot capture non-thread-safe binding %q across threads", where, capInfo.Name),
					SuggestedEdit: "use `Mutex[T]` or `Chan[T]` for cross-thread sharing",
				}
			}
		}
	}
	if err := c.checkNotScopedEscape(aty, arg.Span, where); err != nil {
		return err
	}
	if aty.NonSend {
		return &Diagnostic{
			ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
			File:          c.file,
			Span:          arg.Span,
			Message:       fmt.Sprintf("%s cannot spawn closure capturing non-thread-safe state (such as Ref[T])", where),
			SuggestedEdit: "use `Mutex[T]` or `Chan[T]` instead of sharing `Ref[T]` across threads",
		}
	}
	if id, ok := arg.Expr.(*IdentExpr); ok {
		if vi, exists := c.vars[id.Name]; exists {
			if len(vi.capturedByRef) > 0 || vi.nonSend {
				return &Diagnostic{
					ErrorCode:     "E112_THREAD_UNSAFE_CAPTURE",
					File:          c.file,
					Span:          arg.Span,
					Message:       fmt.Sprintf("%s cannot spawn closure %q capturing non-thread-safe state across threads", where, id.Name),
					SuggestedEdit: "use `Mutex[T]` or `Chan[T]` instead of sharing mutable references or `Ref[T]` across threads",
				}
			}
		}
	}
	return nil
}

// checkRecursiveValueTypes rejects direct value-type cycles in structs/enums
// (e.g. `type A struct { a A }`) that have infinite size and would overflow the
// compiler stack during C layout/zero-init generation.
func (c *Checker) checkRecursiveValueTypes(f *File) *Diagnostic {
	state := map[string]int{} // 0=unvisited, 1=visiting, 2=done
	var dfs func(key string, sp Span, displayName string) *Diagnostic
	dfs = func(key string, sp Span, displayName string) *Diagnostic {
		if state[key] == 2 {
			return nil
		}
		if state[key] == 1 {
			return &Diagnostic{
				ErrorCode:     "E200_TYPE_ERROR",
				File:          c.file,
				Span:          sp,
				Message:       fmt.Sprintf("recursive value type %q has infinite size", displayName),
				SuggestedEdit: fmt.Sprintf("wrap the recursive field in `Ref[%s]` or `[]%s` for heap indirection", displayName, displayName),
			}
		}
		state[key] = 1
		if strings.HasPrefix(key, "S:") {
			sn := strings.TrimPrefix(key, "S:")
			if sd, ok := c.structs[sn]; ok {
				for _, fld := range sd.Fields {
					fn := fld.Type.Name
					if _, isS := c.structs[fn]; isS {
						if err := dfs("S:"+fn, fld.Span, fn); err != nil {
							return err
						}
					} else if _, isE := c.enums[fn]; isE {
						if err := dfs("E:"+fn, fld.Span, fn); err != nil {
							return err
						}
					}
				}
			}
		} else if strings.HasPrefix(key, "E:") {
			en := strings.TrimPrefix(key, "E:")
			if ed, ok := c.enums[en]; ok {
				for _, v := range ed.Variants {
					if !v.HasType {
						continue
					}
					vn := v.Type.Name
					if _, isS := c.structs[vn]; isS {
						if err := dfs("S:"+vn, v.Span, vn); err != nil {
							return err
						}
					} else if _, isE := c.enums[vn]; isE {
						if err := dfs("E:"+vn, v.Span, vn); err != nil {
							return err
						}
					}
				}
			}
		}
		state[key] = 2
		return nil
	}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		if err := dfs("S:"+sd.Name, sd.Span, sd.Name); err != nil {
			return err
		}
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		if err := dfs("E:"+ed.Name, ed.Span, ed.Name); err != nil {
			return err
		}
	}
	return nil
}
