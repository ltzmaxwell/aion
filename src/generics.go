package main

import (
	"fmt"
	"strconv"
	"strings"
)

// Compile-time monomorphization pass for user-defined generics (M70):
//   - Generic functions: `func sort_by[T](mut xs []T, less func(T, T) bool)`
//   - Generic structs & methods: `type Pair[A, B] struct`, `func (r mut Ring[T]) push(v T)`
//   - Generic enums: `enum Option[T] { None, Some(T) }`, `enum Result[T, E] { Ok(T), Err(E) }`
// Zero-GC, zero-boxing: every concrete instantiation becomes a regular concrete AST decl
// before checker.go, prover.go, and codegen_c.go run.

const (
	maxMonoInstances = 128
	maxMonoDepth     = 64
	maxMonoTotal     = 4096
	maxMonoNameLen   = 2048
)

type monomorphizer struct {
	file            *File
	structTemplates map[string]*StructDecl
	enumTemplates   map[string]*EnumDecl
	fnTemplates     map[string]*FnDecl
	methodTemplates map[string][]*FnDecl   // structTemplateName -> generic methods
	jsonReaders     map[string]*StructDecl // `G_from_json` -> the generic struct that @derive(Json) reads

	concreteStructs map[string]*StructDecl
	concreteEnums   map[string]*EnumDecl
	concreteFuncs   map[string]*FnDecl

	helpers    map[string]string // file, package and purpose -> name of the made function
	instCount  map[string]int    // templateName -> instantiation count
	totalInst  int               // total generic instantiations across the whole unit
	fnDepth    map[*FnDecl]int   // instantiated function -> recursion depth
	instDepth  int               // current nested instantiation call-stack depth
	curFnDepth int               // depth of the function currently being rewritten
	curOwnerFn string            // name of the function currently being rewritten
	queue      []*FnDecl         // newly instantiated concrete functions to rewrite
	err        *Diagnostic
	curFile    string // file and package of the function being rewritten
	curPkg     string
}

func declName(fn *FnDecl) string {
	if strings.Contains(fn.Name, ".") {
		return fmt.Sprintf("method %q", fn.Name)
	}
	return fmt.Sprintf("function %q", fn.Name)
}

// checkDuplicateDecls refuses two declarations of one name; every later pass keeps only the last.
func checkDuplicateDecls(f *File) *Diagnostic {
	var found *Diagnostic
	once := func(file string, seen map[string]Span, what, name string, sp Span) {
		if file == "" {
			file = f.Path
		}
		if prev, dup := seen[name]; dup && name != "_" && found == nil {
			found = diagAt(file, sp, "E200_TYPE_ERROR", fmt.Sprintf("duplicate %s %q (first declared at line %d)", what, name, prev.Line))
		}
		seen[name] = sp
	}
	refuse := func(file string, sp Span, msg, hint string) {
		if found == nil {
			found = diagAt(fileOr(file, f), sp, "E200_TYPE_ERROR", msg)
			found.SuggestedEdit = hint
		}
	}
	typeParams := func(file string, names []string, sp Span) {
		seen := map[string]Span{}
		for _, n := range names {
			once(file, seen, "type parameter", n, sp)
		}
	}
	params := func(file string, ps []Param) {
		seen := map[string]Span{}
		for _, p := range ps {
			once(file, seen, "parameter", p.Name, p.Span)
		}
	}
	types, funcs := map[string]Span{}, map[string]Span{}
	methods := map[string]Span{}   // by base "Type.method" (stripping Ref[])
	cNames := map[string]*FnDecl{} // by name in the generated C
	fields := map[string]Span{}    // by "Type.field"
	checkRefPrefix := func(file, name string, sp Span) {
		local := name
		if dot := strings.LastIndexByte(local, '.'); dot >= 0 {
			local = local[dot+1:]
		}
		if strings.HasPrefix(local, "Ref_") {
			refuse(file, sp, fmt.Sprintf("type name %q cannot start with \"Ref_\" (reserved for Ref[T] methods)", name), "choose a type name without the `Ref_` prefix")
		}
	}
	for _, sd := range f.Structs {
		checkRefPrefix(sd.File, sd.Name, sd.Span)
		once(sd.File, types, "type", sd.Name, sd.Span)
		typeParams(sd.File, sd.TypeParams, sd.Span)
		seen := map[string]Span{}
		for _, fld := range sd.Fields {
			once(sd.File, seen, "field", fld.Name, fld.Span)
			fields[sd.Name+"."+fld.Name] = fld.Span
		}
	}
	for _, ed := range f.Enums {
		checkRefPrefix(ed.File, ed.Name, ed.Span)
		once(ed.File, types, "type", ed.Name, ed.Span)
		typeParams(ed.File, ed.TypeParams, ed.Span)
		seen := map[string]Span{}
		for _, v := range ed.Variants {
			once(ed.File, seen, "variant", v.Name, v.Span)
		}
	}
	for _, id := range f.Interfaces {
		checkRefPrefix(id.File, id.Name, id.Span)
		once(id.File, types, "type", id.Name, id.Span)
		seen := map[string]Span{}
		for _, im := range id.Methods {
			once(id.File, seen, "method", im.Name, im.Span)
			if im.Name == "_" {
				refuse(id.File, im.Span, "a method cannot be named _", "give it a name")
			}
			params(id.File, im.Params)
		}
	}
	for _, fn := range f.Funcs {
		_, sameName := funcs[fn.Name]
		once(fn.File, funcs, "function", fn.Name, fn.Span)
		if key := methodBaseKey(fn); key != "" {
			if prev, dup := methods[key]; dup && !sameName {
				base := key[:strings.LastIndexByte(key, '.')]
				refuse(fn.File, fn.Span, fmt.Sprintf("duplicate method %q (first declared at line %d): a type cannot define the same method on both %s and Ref[%s]", key, prev.Line, base, base), "keep only one receiver form for this method")
			}
			methods[key] = fn.Span
		}
		if at, both := fields[fn.Name]; both && fn.Recv != nil && !fn.Derived {
			refuse(fn.File, fn.NameSpan, fmt.Sprintf("%s has the name of a field (line %d)", declName(fn), at.Line), "rename one of them")
		}
		if plain := fn.Name[strings.LastIndexByte(fn.Name, '.')+1:]; plain == "init" && fn.Recv == nil && fn.ExternABI == "" {
			refuse(fn.File, fn.NameSpan, "a function cannot be named init: Go runs `init` by itself, and aion runs only what `main` calls", "rename it, and call it from `main`")
		}
		cName := strings.Replace(fn.Name, ".", "__", 1)
		if prev := cNames[cName]; prev != nil && prev.Name != fn.Name && found == nil {
			file := fn.File
			if file == "" {
				file = f.Path
			}
			found = diagAt(file, fn.Span, "E200_TYPE_ERROR", fmt.Sprintf("%s clashes with %s (line %d), because both get the same name in the generated code; rename one", declName(fn), declName(prev), prev.Span.Line))
		}
		cNames[cName] = fn
		typeParams(fn.File, fn.TypeParams, fn.Span)
		params(fn.File, fn.Params)
	}
	return found
}

// methodBaseKey returns "BaseType.method" for a method declaration, stripping Ref[...].
func methodBaseKey(fn *FnDecl) string {
	if fn.Recv == nil {
		return ""
	}
	base := fn.Recv.Type.Name
	if base == "Ref" {
		if len(fn.Recv.Type.Inner) == 1 && fn.Recv.Type.Inner[0].Name != "" {
			base = fn.Recv.Type.Inner[0].Name
		} else {
			base = fn.Recv.Type.DType
		}
	}
	dot := strings.LastIndexByte(fn.Name, '.')
	if dot < 0 || base == "" {
		return ""
	}
	return base + fn.Name[dot:]
}

func monomorphizeFile(f *File) *Diagnostic {
	if d := checkDuplicateDecls(f); d != nil {
		return d
	}
	f.monoBounds = nil
	m := &monomorphizer{
		file:            f,
		structTemplates: map[string]*StructDecl{},
		enumTemplates:   map[string]*EnumDecl{},
		fnTemplates:     map[string]*FnDecl{},
		methodTemplates: map[string][]*FnDecl{},
		jsonReaders:     map[string]*StructDecl{},
		concreteStructs: map[string]*StructDecl{},
		concreteEnums:   map[string]*EnumDecl{},
		concreteFuncs:   map[string]*FnDecl{},
		instCount:       map[string]int{},
		fnDepth:         map[*FnDecl]int{},
		helpers:         map[string]string{},
	}

	hasGenerics := usesPostfixCalls(f)
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			m.structTemplates[sd.Name] = sd
			if hasDerive(sd.Derives, "Json") {
				m.jsonReaders[jsonReaderName(sd)] = sd
			}
			hasGenerics = true
		} else {
			m.concreteStructs[sd.Name] = sd
		}
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			m.enumTemplates[ed.Name] = ed
			hasGenerics = true
		} else {
			m.concreteEnums[ed.Name] = ed
		}
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			hasGenerics = true
			if fn.Recv != nil {
				base := fn.Recv.Type.Name
				if base == "Ref" && fn.Recv.Type.DType != "" {
					base = fn.Recv.Type.DType
				}
				m.methodTemplates[base] = append(m.methodTemplates[base], fn)
			} else {
				m.fnTemplates[fn.Name] = fn
			}
		} else {
			m.concreteFuncs[fn.Name] = fn
		}
	}
	if d := m.checkReceivers(); d != nil {
		return d
	}
	if !hasGenerics {
		return nil
	}

	for _, sd := range f.Structs {
		if len(sd.TypeParams) == 0 && !sd.DeriveExpanded {
			m.announceDerived(sd.Name, jsonReaderName(sd), sd.Derives)
		}
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) == 0 && !ed.DeriveExpanded {
			m.announceDerived(ed.Name, "", ed.Derives)
		}
	}

	// 1. Rewrite generic type references inside all existing concrete structs & enums
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		m.curFile, m.curPkg = sd.File, sd.Pkg
		for i := range sd.Fields {
			sd.Fields[i].Type = m.rewriteType(sd.Fields[i].Type, nil)
		}
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		m.curFile, m.curPkg = ed.File, ed.Pkg
		for i := range ed.Variants {
			if ed.Variants[i].HasType {
				ed.Variants[i].Type = m.rewriteType(ed.Variants[i].Type, nil)
			}
		}
	}
	for _, id := range f.Interfaces {
		m.curFile, m.curPkg = id.File, id.Pkg
		for i := range id.Methods {
			for j := range id.Methods[i].Params {
				id.Methods[i].Params[j].Type = m.rewriteType(id.Methods[i].Params[j].Type, nil)
			}
			id.Methods[i].RetType = m.rewriteType(id.Methods[i].RetType, nil)
			for j := range id.Methods[i].RetTypes {
				id.Methods[i].RetTypes[j] = m.rewriteType(id.Methods[i].RetTypes[j], nil)
			}
		}
	}

	// 2. Rewrite all existing concrete functions (they may trigger template instantiations)
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		m.curFnDepth = 0
		m.curOwnerFn = fn.Name
		m.rewriteFn(fn, nil)
		if m.err != nil {
			return m.err
		}
	}

	// 3. Drain instantiation worklist to fixed point (transitive generic calls)
	for len(m.queue) > 0 {
		fn := m.queue[0]
		m.queue = m.queue[1:]
		m.curFnDepth = m.fnDepth[fn]
		m.curOwnerFn = fn.Name
		m.rewriteFn(fn, nil)
		if m.err != nil {
			return m.err
		}
	}
	return m.err
}

// receiverType is the type a method belongs to: T of T and of Ref[T].
func receiverType(fn *FnDecl) TypeRef {
	if ty := fn.Recv.Type; ty.Name != "Ref" || len(ty.Inner) != 1 {
		return ty
	}
	return *fn.Recv.Type.Inner[0]
}

// checkReceivers refuses a method whose receiver does not name each type parameter of its type.
// Go reads M[S] there as a parameter named S, never as "only for the type S".
func (m *monomorphizer) checkReceivers() *Diagnostic {
	types := map[string]bool{}
	for _, sd := range m.file.Structs {
		types[sd.Name] = true
	}
	for _, ed := range m.file.Enums {
		types[ed.Name] = true
	}
	for _, id := range m.file.Interfaces {
		types[id.Name] = true
	}
	for _, fn := range m.file.Funcs {
		if fn.Recv == nil {
			continue
		}
		ty := receiverType(fn)
		var want []string
		if sd := m.structTemplates[ty.Name]; sd != nil {
			want = sd.TypeParams
		} else if ed := m.enumTemplates[ty.Name]; ed != nil {
			want = ed.TypeParams
		} else if m.concreteStructs[ty.Name] == nil && m.concreteEnums[ty.Name] == nil {
			continue
		}
		msg, spelled := "", ty.Name
		if len(want) > 0 {
			spelled += "[" + strings.Join(want, ", ") + "]"
		}
		if len(ty.TypeArgs) != len(want) {
			msg = fmt.Sprintf("the receiver of %s names %d type parameter(s), but %s has %d", declName(fn), len(ty.TypeArgs), ty.Name, len(want))
		}
		if own := fn.TypeParams[len(ty.TypeArgs):]; msg == "" && len(own) > 0 {
			d := diagAt(fn.File, fn.NameSpan, "E200_TYPE_ERROR", fmt.Sprintf("a method cannot have type parameters of its own, and %s has %q", declName(fn), own[0]))
			d.SuggestedEdit = "make it a function that takes the receiver as its first argument"
			return d
		}
		for i, a := range ty.TypeArgs {
			if msg == "" && a.Name != want[i] && (len(a.Inner)+len(a.TypeArgs) > 0 || types[a.Name] || isBuiltinType(a.Name) || strings.HasPrefix(a.Name, "#const:")) {
				msg = fmt.Sprintf("the receiver of %s must name the type parameters of %s, and %s is not a new name", declName(fn), ty.Name, formatTypeRefShort(a))
			}
		}
		for i := range ty.TypeArgs {
			if msg == "" && ty.TypeArgs[i].Name == "_" { // each _ is a parameter of its own
				ty.TypeArgs[i].Name = fmt.Sprintf("_%d", i+1)
				fn.TypeParams[i] = ty.TypeArgs[i].Name
			}
		}
		if msg != "" {
			d := diagAt(fn.File, fn.Recv.Span, "E200_TYPE_ERROR", msg)
			d.SuggestedEdit = "write the receiver as " + spelled
			return d
		}
	}
	return nil
}

func (m *monomorphizer) fail(sp Span, code, msg string) {
	if m.err == nil {
		m.err = diagAt(m.file.Path, sp, code, msg)
	}
}

func mangleTypeRef(tr TypeRef) string {
	switch tr.Name {
	case "Slice":
		if len(tr.Inner) == 1 {
			return "Slice_" + mangleTypeRef(*tr.Inner[0])
		}
		return "Slice_" + strings.ReplaceAll(tr.DType, ":", "_")
	case "Array":
		if len(tr.Inner) == 1 {
			return fmt.Sprintf("Arr_%d_%s", tr.ArrayLen, mangleTypeRef(*tr.Inner[0]))
		}
		return "Arr_" + strings.ReplaceAll(tr.DType, ":", "_")
	case "Ref":
		if len(tr.Inner) == 1 {
			return "Ref_" + mangleTypeRef(*tr.Inner[0])
		}
		return "Ref_" + tr.DType
	case "Chan":
		if len(tr.Inner) == 1 {
			return "Chan_" + mangleTypeRef(*tr.Inner[0])
		}
		return "Chan_" + strings.ReplaceAll(tr.DType, ":", "_")
	case "Mutex":
		if len(tr.Inner) == 1 {
			return "Mutex_" + mangleTypeRef(*tr.Inner[0])
		}
		return "Mutex_" + strings.ReplaceAll(tr.DType, ":", "_")
	case "Map":
		if len(tr.Inner) == 2 {
			return "Map_" + mangleTypeRef(*tr.Inner[0]) + "_" + mangleTypeRef(*tr.Inner[1])
		}
		return "Map_" + strings.ReplaceAll(tr.DType, ":", "_")
	case "Func":
		var parts []string
		for _, p := range tr.FnParams {
			parts = append(parts, mangleTypeRef(p))
		}
		ret := "void"
		if tr.FnRet != nil {
			ret = mangleTypeRef(*tr.FnRet)
		}
		prefix := "Fn_"
		if tr.Scoped {
			prefix = "ScopedFn_"
		}
		return prefix + strings.Join(parts, "_") + "_R_" + ret
	default:
		if strings.HasPrefix(tr.Name, "#const:") {
			return "C" + strings.TrimPrefix(tr.Name, "#const:")
		}
		if len(tr.TypeArgs) > 0 {
			var parts []string
			for _, ta := range tr.TypeArgs {
				parts = append(parts, mangleTypeRef(ta))
			}
			return stripPkgPrefix(tr.Name) + "__" + strings.Join(parts, "__")
		}
		return tr.Name
	}
}

func stripPkgPrefix(name string) string {
	if idx := strings.LastIndexByte(name, '.'); idx >= 0 {
		return name[idx+1:]
	}
	return name
}

func mangleInstanceName(base string, args []TypeRef) string {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = mangleTypeRef(a)
	}
	return base + "__" + strings.Join(parts, "__")
}

func isConcreteTypeRef(tr TypeRef, tparams map[string]bool) bool {
	if tr.Name == "" {
		return false
	}
	if tparams[tr.Name] {
		return false
	}
	for _, in := range tr.Inner {
		if !isConcreteTypeRef(*in, tparams) {
			return false
		}
	}
	for _, ta := range tr.TypeArgs {
		if !isConcreteTypeRef(ta, tparams) {
			return false
		}
	}
	for _, fp := range tr.FnParams {
		if !isConcreteTypeRef(fp, tparams) {
			return false
		}
	}
	if tr.FnRet != nil && !isConcreteTypeRef(*tr.FnRet, tparams) {
		return false
	}
	return true
}

func parseContainerElemKey(key string, sp Span) TypeRef {
	switch {
	case strings.HasPrefix(key, "Ref:"):
		inner := parseContainerElemKey(strings.TrimPrefix(key, "Ref:"), sp)
		return TypeRef{Name: "Ref", DType: inner.Name, Inner: []*TypeRef{&inner}, Span: sp}
	case strings.HasPrefix(key, "Slice:"):
		inner := parseContainerElemKey(strings.TrimPrefix(key, "Slice:"), sp)
		return TypeRef{Name: "Slice", DType: containerElemKey(inner), Inner: []*TypeRef{&inner}, Span: sp}
	case strings.HasPrefix(key, "Array:"):
		rest := strings.TrimPrefix(key, "Array:")
		if n, ek, ok := parseArrayDType(rest); ok {
			inner := parseContainerElemKey(ek, sp)
			arr := TypeRef{Name: "Array", ArrayLen: n, Inner: []*TypeRef{&inner}, Span: sp}
			arr.DType = innerKey(arr)
			return arr
		}
	case strings.HasPrefix(key, "Chan:"):
		inner := parseContainerElemKey(strings.TrimPrefix(key, "Chan:"), sp)
		return TypeRef{Name: "Chan", DType: containerElemKey(inner), Inner: []*TypeRef{&inner}, Span: sp}
	case strings.HasPrefix(key, "Mutex:"):
		inner := parseContainerElemKey(strings.TrimPrefix(key, "Mutex:"), sp)
		return TypeRef{Name: "Mutex", DType: containerElemKey(inner), Inner: []*TypeRef{&inner}, Span: sp}
	case strings.HasPrefix(key, "Map:"):
		rest := strings.TrimPrefix(key, "Map:")
		if parts := strings.SplitN(rest, ":", 2); len(parts) == 2 {
			kt := TypeRef{Name: parts[0], Span: sp}
			vt := parseContainerElemKey(parts[1], sp)
			return TypeRef{Name: "Map", DType: kt.Name + ":" + containerElemKey(vt), Inner: []*TypeRef{&kt, &vt}, Span: sp}
		}
	}
	return TypeRef{Name: key, Span: sp}
}

func (m *monomorphizer) rewriteType(tr TypeRef, env map[string]TypeRef) TypeRef {
	if tr.Name == "" {
		return tr
	}
	if env != nil && len(tr.TypeArgs) == 0 {
		if rep, ok := env[tr.Name]; ok {
			out := cloneTypeRef(rep)
			out.Span = tr.Span
			return out
		}
	}
	switch tr.Name {
	case "Slice":
		var elem TypeRef
		if len(tr.Inner) == 1 {
			elem = m.rewriteType(*tr.Inner[0], env)
		} else if tr.DType != "" {
			elem = m.rewriteType(parseContainerElemKey(tr.DType, tr.Span), env)
		}
		elemCopy := elem
		return TypeRef{Name: "Slice", DType: containerElemKey(elem), Inner: []*TypeRef{&elemCopy}, Span: tr.Span}
	case "Array":
		var elem TypeRef
		arrLen := tr.ArrayLen
		arrLenName := tr.ArrayLenName
		if arrLenName != "" && env != nil {
			if rep, ok := env[arrLenName]; ok && strings.HasPrefix(rep.Name, "#const:") {
				if v, err := strconv.ParseInt(strings.TrimPrefix(rep.Name, "#const:"), 10, 64); err == nil && v >= 0 {
					arrLen = v
					arrLenName = ""
				}
			}
		}
		if len(tr.Inner) == 1 {
			elem = m.rewriteType(*tr.Inner[0], env)
		} else if _, ek, ok := arrayDTypeParts(tr.DType); ok {
			elem = m.rewriteType(parseContainerElemKey(ek, tr.Span), env)
		}
		elemCopy := elem
		out := TypeRef{Name: "Array", ArrayLen: arrLen, ArrayLenName: arrLenName, Inner: []*TypeRef{&elemCopy}, Span: tr.Span}
		out.DType = innerKey(out)
		return out
	case "Ref":
		var elem TypeRef
		if len(tr.Inner) == 1 {
			elem = m.rewriteType(*tr.Inner[0], env)
		} else if tr.DType != "" {
			elem = m.rewriteType(TypeRef{Name: tr.DType, Span: tr.Span}, env)
		}
		elemCopy := elem
		return TypeRef{Name: "Ref", DType: elem.Name, Inner: []*TypeRef{&elemCopy}, Span: tr.Span}
	case "Chan", "Mutex":
		var elem TypeRef
		if len(tr.Inner) == 1 {
			elem = m.rewriteType(*tr.Inner[0], env)
		} else if tr.DType != "" {
			elem = m.rewriteType(parseContainerElemKey(tr.DType, tr.Span), env)
		}
		elemCopy := elem
		out := TypeRef{Name: tr.Name, DType: containerElemKey(elem), Inner: []*TypeRef{&elemCopy}, Span: tr.Span}
		if tr.ResourceInv != nil {
			out.ResourceInv = &StructInvariant{
				Binder: tr.ResourceInv.Binder,
				Expr:   m.cloneExpr(tr.ResourceInv.Expr, env),
				Span:   tr.ResourceInv.Span,
			}
		}
		return out
	case "Map":
		var kt, vt TypeRef
		if len(tr.Inner) == 2 {
			kt = m.rewriteType(*tr.Inner[0], env)
			vt = m.rewriteType(*tr.Inner[1], env)
		} else if parts := strings.SplitN(tr.DType, ":", 2); len(parts) == 2 {
			kt = m.rewriteType(TypeRef{Name: parts[0], Span: tr.Span}, env)
			vt = m.rewriteType(parseContainerElemKey(parts[1], tr.Span), env)
		}
		ktCopy, vtCopy := kt, vt
		return TypeRef{Name: "Map", DType: kt.Name + ":" + containerElemKey(vt), Inner: []*TypeRef{&ktCopy, &vtCopy}, Span: tr.Span}
	case "Func":
		out := TypeRef{Name: "Func", Scoped: tr.Scoped, NonSend: tr.NonSend, Span: tr.Span}
		for _, fp := range tr.FnParams {
			out.FnParams = append(out.FnParams, m.rewriteType(fp, env))
		}
		if len(tr.FnParamNames) > 0 {
			out.FnParamNames = append([]string(nil), tr.FnParamNames...)
		}
		if tr.FnRet != nil {
			rt := m.rewriteType(*tr.FnRet, env)
			out.FnRet = &rt
		}
		for _, ct := range tr.FnContracts {
			out.FnContracts = append(out.FnContracts, Contract{
				Kind: ct.Kind,
				Expr: m.cloneExpr(ct.Expr, env),
				Span: ct.Span,
			})
		}
		return out
	}
	if len(tr.TypeArgs) > 0 {
		rewArgs := make([]TypeRef, len(tr.TypeArgs))
		for i, ta := range tr.TypeArgs {
			rewArgs[i] = m.rewriteType(ta, env)
		}
		base := stripPkgPrefix(tr.Name)
		if m.structTemplates[base] == nil && resultsTemplate(base) != nil {
			m.structTemplates[base] = resultsTemplate(base)
		}
		if sd, ok := m.structTemplates[base]; ok {
			cname := m.instantiateStruct(sd, rewArgs, tr.Span)
			return TypeRef{Name: cname, Span: tr.Span}
		}
		if ed, ok := m.enumTemplates[base]; ok {
			cname := m.instantiateEnum(ed, rewArgs, tr.Span)
			return TypeRef{Name: cname, Span: tr.Span}
		}
		m.fail(tr.Span, "E200_TYPE_ERROR", fmt.Sprintf("unknown generic type %q", tr.Name))
		return tr
	}
	return tr
}

func (m *monomorphizer) recordBounds(tmplName string, tparams []string, tbounds []TypeParamBound, args []TypeRef, sp Span) {
	if len(tbounds) == 0 {
		return
	}
	idx := make(map[string]int, len(tparams))
	for i, tp := range tparams {
		idx[tp] = i
	}
	f := m.curFile
	if f == "" {
		f = m.file.Path
	}
	for _, tb := range tbounds {
		pos, ok := idx[tb.Param]
		if !ok || pos >= len(args) {
			continue
		}
		m.file.monoBounds = append(m.file.monoBounds, monoBoundCheck{
			TemplateName: tmplName,
			TypeParam:    tb.Param,
			Concrete:     args[pos],
			Bounds:       tb.Bounds,
			OwnerFn:      m.curOwnerFn,
			Span:         sp,
			File:         f,
			Pkg:          m.curPkg,
		})
	}
}

func (m *monomorphizer) checkMonoLimits(kind, tmplName, cname string, sp Span) (int, bool) {
	nextDepth := m.curFnDepth + m.instDepth + 1
	if nextDepth > maxMonoDepth {
		m.fail(sp, "E200_TYPE_ERROR", fmt.Sprintf("generic monomorphization recursion depth limit (%d) exceeded for %q", maxMonoDepth, tmplName))
		return nextDepth, false
	}
	if len(cname) > maxMonoNameLen {
		m.fail(sp, "E200_TYPE_ERROR", fmt.Sprintf("generic instantiated type size limit (%d bytes) exceeded for %q", maxMonoNameLen, tmplName))
		return nextDepth, false
	}
	m.totalInst++
	if m.totalInst > maxMonoTotal {
		m.fail(sp, "E200_TYPE_ERROR", fmt.Sprintf("total generic instantiation budget (%d) exceeded at %q", maxMonoTotal, tmplName))
		return nextDepth, false
	}
	if kind != "" {
		key := kind + ":" + tmplName
		m.instCount[key]++
		if m.instCount[key] > maxMonoInstances {
			m.fail(sp, "E200_TYPE_ERROR", fmt.Sprintf("generic instantiation limit exceeded for %q", tmplName))
			return nextDepth, false
		}
	}
	return nextDepth, true
}

func (m *monomorphizer) instantiateStruct(tmpl *StructDecl, args []TypeRef, sp Span) string {
	if m.err != nil {
		return tmpl.Name
	}
	if len(args) != len(tmpl.TypeParams) {
		m.fail(sp, "E200_TYPE_ERROR", fmt.Sprintf("generic struct %q expects %d type arg(s), got %d", tmpl.Name, len(tmpl.TypeParams), len(args)))
		return tmpl.Name
	}
	m.refuseResults(tmpl.Name, args, sp)
	cname := mangleInstanceName(tmpl.Name, args)
	if _, exists := m.concreteStructs[cname]; exists {
		return cname
	}
	if _, ok := m.checkMonoLimits("struct", tmpl.Name, cname, sp); !ok {
		return cname
	}
	m.instDepth++
	defer func() { m.instDepth-- }()
	m.recordBounds(tmpl.Name, tmpl.TypeParams, tmpl.TypeParamBounds, args, sp)
	env := make(map[string]TypeRef, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		env[tp] = args[i]
	}
	inst := &StructDecl{
		Name:        cname,
		FromGeneric: true,
		Derives:     tmpl.Derives,
		DeriveSpan: tmpl.DeriveSpan,
		Span:       tmpl.Span,
		NameSpan:   tmpl.NameSpan,
		EndSpan:    tmpl.EndSpan,
		File:       tmpl.File,
		Pkg:        tmpl.Pkg,
		Imported:   false,
	}
	if tmpl.WeakOf != nil {
		of := args[0]
		of.Span = Span{} // each use reports its own place
		inst.WeakOf = &of
	}
	m.nameCopy(cname, tmpl.Name, args)
	// Register before rewriting fields to allow recursive Ref[Node[T]]!
	m.concreteStructs[cname] = inst
	for _, fld := range tmpl.Fields {
		inst.Fields = append(inst.Fields, StructField{
			Name:   fld.Name,
			Type:   m.rewriteType(fld.Type, env),
			Secret: fld.Secret,
			Span:   fld.Span,
		})
	}
	for _, inv := range tmpl.Invariants {
		inst.Invariants = append(inst.Invariants, StructInvariant{
			Binder: inv.Binder,
			Expr:   m.cloneExpr(inv.Expr, env),
			Span:   inv.Span,
		})
	}
	m.file.Structs = append(m.file.Structs, inst)

	// Instantiate all generic methods declared on this struct template.
	for _, mtmpl := range m.methodTemplates[tmpl.Name] {
		names := map[string]TypeRef{}
		for i, tp := range receiverType(mtmpl).TypeArgs {
			names[tp.Name] = args[i] // by position, as in Go: a method names them itself
		}
		m.instantiateMethod(mtmpl, cname, names, sp)
	}
	m.announceDerived(cname, jsonReaderName(inst), inst.Derives)
	if hasDerive(inst.Derives, "Json") {
		storeCopyText(jsonReaderName(inst), jsonReaderName(tmpl), args)
	}
	return cname
}

// announceDerived gives the signatures of what expandDerives writes for ty after this pass,
// so calls of them are resolved now. A function that exists already stays.
func (m *monomorphizer) announceDerived(ty, reader string, derives []string) {
	announce := func(name string, param Param, ret TypeRef) {
		if m.concreteFuncs[name] == nil {
			m.concreteFuncs[name] = &FnDecl{Name: name, Params: []Param{param}, RetType: ret, Derived: true}
		}
	}
	self, str := Param{Name: "self", Type: TypeRef{Name: ty}}, TypeRef{Name: "str"}
	if hasDerive(derives, "Debug") {
		announce(ty+".debug", self, str)
	}
	if hasDerive(derives, "Json") {
		announce(ty+".to_json", self, str)
		result := TypeRef{Name: "Result", TypeArgs: []TypeRef{{Name: ty}, str}}
		announce(reader, Param{Name: "raw", Type: str}, m.rewriteType(result, nil))
	}
}

func (m *monomorphizer) nameCopy(cname, name string, args []TypeRef) {
	if m.file.copyNames == nil {
		m.file.copyNames = map[string]TypeRef{}
	}
	m.file.copyNames[cname] = TypeRef{Name: name, TypeArgs: args}
	storeCopyText(cname, name, args)
}

func storeCopyText(cname, name string, args []TypeRef) {
	in := make([]string, len(args))
	for i, a := range args {
		in[i] = writtenType(a)
	}
	text := sourceNames(name) + "[" + strings.Join(in, ", ") + "]"
	if strings.HasPrefix(name, resultsName) {
		text = resultsText(args)
	}
	copyTexts.Store(cname, text)
}

func (m *monomorphizer) instantiateMethod(tmpl *FnDecl, concreteStruct string, env map[string]TypeRef, sp Span) string {
	if m.err != nil {
		return tmpl.Name
	}
	dot := strings.LastIndexByte(tmpl.Name, '.')
	methName := tmpl.Name
	if dot >= 0 {
		methName = tmpl.Name[dot+1:]
	}
	prefix := concreteStruct
	if tmpl.Recv != nil && tmpl.Recv.Type.Name == "Ref" {
		prefix = "Ref_" + concreteStruct
	}
	cname := prefix + "." + methName
	if _, exists := m.concreteFuncs[cname]; exists {
		return cname
	}
	nextDepth, ok := m.checkMonoLimits("", tmpl.Name, cname, sp)
	if !ok {
		return cname
	}
	inst := m.cloneAndSubstFn(tmpl, cname, env)
	m.concreteFuncs[cname] = inst
	m.fnDepth[inst] = nextDepth
	m.file.Funcs = append(m.file.Funcs, inst)
	m.queue = append(m.queue, inst)
	return cname
}

func (m *monomorphizer) instantiateEnum(tmpl *EnumDecl, args []TypeRef, sp Span) string {
	if m.err != nil {
		return tmpl.Name
	}
	if len(args) != len(tmpl.TypeParams) {
		m.fail(sp, "E200_TYPE_ERROR", fmt.Sprintf("generic enum %q expects %d type arg(s), got %d", tmpl.Name, len(tmpl.TypeParams), len(args)))
		return tmpl.Name
	}
	m.refuseResults(tmpl.Name, args, sp)
	cname := mangleInstanceName(tmpl.Name, args)
	if _, exists := m.concreteEnums[cname]; exists {
		return cname
	}
	if _, ok := m.checkMonoLimits("enum", tmpl.Name, cname, sp); !ok {
		return cname
	}
	m.instDepth++
	defer func() { m.instDepth-- }()
	m.recordBounds(tmpl.Name, tmpl.TypeParams, tmpl.TypeParamBounds, args, sp)
	env := make(map[string]TypeRef, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		env[tp] = args[i]
	}
	origArgs := make([]TypeRef, len(args))
	copy(origArgs, args)
	inst := &EnumDecl{
		Name:        cname,
		FromGeneric: true,
		Derives:     tmpl.Derives,
		DeriveSpan: tmpl.DeriveSpan,
		OriginName: tmpl.OriginName,
		OriginPkg:  tmpl.OriginPkg,
		OriginArgs: origArgs,
		Span:       tmpl.Span,
		NameSpan:   tmpl.NameSpan,
		EndSpan:    tmpl.EndSpan,
		File:       tmpl.File,
		Pkg:        tmpl.Pkg,
		Imported:   false,
	}
	m.concreteEnums[cname] = inst
	m.nameCopy(cname, tmpl.Name, args)
	for _, v := range tmpl.Variants {
		vc := EnumVariant{Name: v.Name, HasType: v.HasType, Span: v.Span}
		if v.HasType {
			if v.Span.Line == 0 { // a built-in enum: point at its use
				vc.Span = sp
			}
			vc.Type = m.rewriteType(v.Type, env)
		}
		inst.Variants = append(inst.Variants, vc)
	}
	m.file.Enums = append(m.file.Enums, inst)
	m.announceDerived(cname, "", inst.Derives)
	return cname
}

func (m *monomorphizer) instantiateFn(tmpl *FnDecl, args []TypeRef, sp Span) string {
	if m.err != nil {
		return tmpl.Name
	}
	if len(args) != len(tmpl.TypeParams) {
		m.fail(sp, "E200_TYPE_ERROR", fmt.Sprintf("generic function %q expects %d type arg(s), got %d", tmpl.Name, len(tmpl.TypeParams), len(args)))
		return tmpl.Name
	}
	m.refuseResults(tmpl.Name, args, sp)
	cname := mangleInstanceName(tmpl.Name, args)
	if _, exists := m.concreteFuncs[cname]; exists {
		return cname
	}
	nextDepth, ok := m.checkMonoLimits("fn", tmpl.Name, cname, sp)
	if !ok {
		return cname
	}
	m.instDepth++
	defer func() { m.instDepth-- }()
	m.recordBounds(tmpl.Name, tmpl.TypeParams, tmpl.TypeParamBounds, args, sp)
	storeCopyText(cname, tmpl.Name, args)
	env := make(map[string]TypeRef, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		env[tp] = args[i]
	}
	inst := m.cloneAndSubstFn(tmpl, cname, env)
	m.concreteFuncs[cname] = inst
	m.fnDepth[inst] = nextDepth
	m.file.Funcs = append(m.file.Funcs, inst)
	m.queue = append(m.queue, inst)
	return cname
}

func (m *monomorphizer) cloneAndSubstFn(tmpl *FnDecl, cname string, env map[string]TypeRef) *FnDecl {
	inst := &FnDecl{
		Attr:      tmpl.Attr,
		Ghost:     tmpl.Ghost,
		IsLemma:   tmpl.IsLemma,
		ExternABI: tmpl.ExternABI,
		Name:      cname,
		RetType:   m.rewriteType(tmpl.RetType, env),
		RetSecret: tmpl.RetSecret,
		Span:      tmpl.Span,
		NameSpan:  tmpl.NameSpan,
		EndSpan:   tmpl.EndSpan,
		File:      tmpl.File,
		Pkg:       tmpl.Pkg,
		Imported:  tmpl.Pkg == preludeOriginPkg, // the compiler answers for its own
		Ends:      tmpl.Ends,
		Template:  tmpl,
	}
	if tmpl.Recv != nil {
		rc := *tmpl.Recv
		rc.Type = m.rewriteType(rc.Type, env)
		inst.Recv = &rc
	}
	for _, p := range tmpl.Params {
		pc := p
		pc.Type = m.rewriteType(p.Type, env)
		inst.Params = append(inst.Params, pc)
	}
	for _, rt := range tmpl.RetTypes {
		inst.RetTypes = append(inst.RetTypes, m.rewriteType(rt, env))
	}
	for _, c := range tmpl.Contracts {
		inst.Contracts = append(inst.Contracts, Contract{
			Kind: c.Kind,
			Expr: m.cloneExpr(c.Expr, env),
			Span: c.Span,
		})
	}
	inst.Body = m.cloneStmts(tmpl.Body, env)
	return inst
}

// --- Lightweight local type tracking + call-site type inference ---

func (m *monomorphizer) rewriteFn(fn *FnDecl, env map[string]TypeRef) {
	if fn.Recv != nil {
		fn.Recv.Type = m.rewriteType(fn.Recv.Type, env)
	}
	vars := map[string]TypeRef{}
	for i := range fn.Params {
		fn.Params[i].Type = m.rewriteType(fn.Params[i].Type, env)
		vars[fn.Params[i].Name] = fn.Params[i].Type
	}
	fn.RetType = m.rewriteType(fn.RetType, env)
	for i := range fn.RetTypes {
		fn.RetTypes[i] = m.rewriteType(fn.RetTypes[i], env)
	}
	m.curFile, m.curPkg = fn.File, fn.Pkg
	if len(fn.Contracts) > 0 {
		contractVars := make(map[string]TypeRef, len(vars)+1)
		for k, v := range vars {
			contractVars[k] = v
		}
		if !isVoid(fn.RetType) {
			contractVars["result"] = fn.RetType
		}
		for i := range fn.Contracts {
			fn.Contracts[i].Expr = m.rewriteExpr(fn.Contracts[i].Expr, env, contractVars)
		}
	}
	m.rewriteStmts(fn.Body, env, vars)
}

func (m *monomorphizer) rewriteStmts(stmts []Stmt, env map[string]TypeRef, vars map[string]TypeRef) {
	for i := range stmts {
		switch s := stmts[i].(type) {
		case *VarDeclStmt:
			if s.Type != nil {
				rt := m.rewriteType(*s.Type, env)
				s.Type = &rt
			}
			s.Init = m.rewriteExpr(s.Init, env, vars)
			if s.Type != nil {
				vars[s.Name] = *s.Type
			} else if ty, ok := m.inferExprType(s.Init, vars); ok {
				vars[s.Name] = ty
			}
		case *MultiVarDeclStmt:
			s.Init = m.rewriteExpr(s.Init, env, vars)
			if ce, ok := s.Init.(*CallExpr); ok {
				if fn, ok2 := m.concreteFuncs[ce.Callee]; ok2 && len(fn.RetTypes) == len(s.Names) {
					for idx, nm := range s.Names {
						if nm != "_" {
							vars[nm] = m.rewriteType(fn.RetTypes[idx], nil)
						}
					}
				} else if fn2, ok3 := m.lookupMethodOnExpr(ce.Callee, vars); ok3 && len(fn2.RetTypes) == len(s.Names) {
					for idx, nm := range s.Names {
						if nm != "_" {
							vars[nm] = m.rewriteType(fn2.RetTypes[idx], nil)
						}
					}
				} else if recv, meth, dotted := strings.Cut(ce.Callee, "."); dotted {
					for _, id := range m.file.Interfaces {
						if im := id.method(meth); id.Name == vars[recv].Name && im != nil && len(im.RetTypes) == len(s.Names) {
							for idx, nm := range s.Names {
								if nm != "_" {
									vars[nm] = im.RetTypes[idx]
								}
							}
						}
					}
				}
			}
			if ty, ok := m.inferExprType(s.Init, vars); ok {
				for i, rt := range resultsOf(m.concreteStructs, ty) {
					if i < len(s.Names) && s.Names[i] != "_" {
						vars[s.Names[i]] = rt
					}
				}
			}
		case *MultiAssignStmt:
			s.Init = m.rewriteExpr(s.Init, env, vars)
		case *AssignStmt:
			s.Value = m.rewriteExpr(s.Value, env, vars)
		case *IndexAssignStmt:
			s.Index = m.rewriteExpr(s.Index, env, vars)
			for j := range s.Rest {
				s.Rest[j] = m.rewriteExpr(s.Rest[j], env, vars)
			}
			s.Value = m.rewriteExpr(s.Value, env, vars)
		case *FieldAssignStmt:
			s.Value = m.rewriteExpr(s.Value, env, vars)
		case *ReturnStmt:
			if s.Value != nil {
				s.Value = m.rewriteExpr(s.Value, env, vars)
			}
			for j := range s.Values {
				s.Values[j] = m.rewriteExpr(s.Values[j], env, vars)
			}
		case *IfStmt:
			s.Cond = m.rewriteExpr(s.Cond, env, vars)
			m.rewriteStmts(s.Then, env, cloneVarMap(vars))
			m.rewriteStmts(s.Else, env, cloneVarMap(vars))
		case *WhileStmt:
			s.Cond = m.rewriteExpr(s.Cond, env, vars)
			m.rewriteStmts(s.Body, env, cloneVarMap(vars))
		case *RegionStmt:
			m.rewriteStmts(s.Body, env, cloneVarMap(vars))
		case *WithStmt:
			s.Target = m.rewriteExpr(s.Target, env, vars)
			sub := cloneVarMap(vars)
			if ty, ok := m.inferExprType(s.Target, vars); ok {
				if ty.Name == "Mutex" {
					ty = sliceElemRef(ty)
				}
				sub[s.Name] = ty
			}
			m.rewriteStmts(s.Body, env, sub)
		case *MatchStmt:
			s.Expr = m.rewriteExpr(s.Expr, env, vars)
			scrutTy, hasScrut := m.inferExprType(s.Expr, vars)
			for ai := range s.Arms {
				arm := &s.Arms[ai]
				if len(arm.EnumTypeArgs) > 0 {
					rewArgs := make([]TypeRef, len(arm.EnumTypeArgs))
					for k, ta := range arm.EnumTypeArgs {
						rewArgs[k] = m.rewriteType(ta, env)
					}
					if ed, ok := m.enumTemplates[stripPkgPrefix(arm.EnumName)]; ok {
						arm.EnumName = m.instantiateEnum(ed, rewArgs, arm.Span)
						arm.EnumTypeArgs = nil
					}
				}
				sub := cloneVarMap(vars)
				if arm.Binding != "" && hasScrut {
					if ed, ok := m.concreteEnums[scrutTy.Name]; ok {
						for _, v := range ed.Variants {
							if v.Name == arm.Variant && v.HasType {
								sub[arm.Binding] = v.Type
								break
							}
						}
					}
				}
				m.rewriteStmts(arm.Body, env, sub)
			}
		case *SwitchStmt:
			if s.Expr != nil {
				s.Expr = m.rewriteExpr(s.Expr, env, vars)
			}
			for ci := range s.Cases {
				for vi := range s.Cases[ci].Values {
					s.Cases[ci].Values[vi] = m.rewriteExpr(s.Cases[ci].Values[vi], env, vars)
				}
				m.rewriteStmts(s.Cases[ci].Body, env, cloneVarMap(vars))
			}
		case *DeferStmt:
			inner := []Stmt{s.Stmt}
			m.rewriteStmts(inner, env, cloneVarMap(vars))
			s.Stmt = inner[0]
		case *ExprStmt:
			s.Expr = m.rewriteExpr(s.Expr, env, vars)
		}
	}
}

func (m *monomorphizer) rewriteExpr(e Expr, env map[string]TypeRef, vars map[string]TypeRef) Expr {
	if e == nil {
		return nil
	}
	switch ex := e.(type) {
	case *BinaryExpr:
		ex.Left = m.rewriteExpr(ex.Left, env, vars)
		ex.Right = m.rewriteExpr(ex.Right, env, vars)
		return ex
	case *UnaryExpr:
		ex.X = m.rewriteExpr(ex.X, env, vars)
		return ex
	case *TryExpr:
		ex.X = m.rewriteExpr(ex.X, env, vars)
		return ex
	case *CoalesceExpr:
		ex.Left = m.rewriteExpr(ex.Left, env, vars)
		ex.Right = m.rewriteExpr(ex.Right, env, vars)
		return ex
	case *IndexExpr:
		if ex.BaseExpr != nil {
			ex.BaseExpr = m.rewriteExpr(ex.BaseExpr, env, vars)
		}
		ex.Index = m.rewriteExpr(ex.Index, env, vars)
		for i := range ex.Rest {
			ex.Rest[i] = m.rewriteExpr(ex.Rest[i], env, vars)
		}
		return ex
	case *SliceExpr:
		ex.Lo = m.rewriteExpr(ex.Lo, env, vars)
		ex.Hi = m.rewriteExpr(ex.Hi, env, vars)
		return ex
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok && len(id.TypeArgs) > 0 {
			rewArgs := make([]TypeRef, len(id.TypeArgs))
			for i, ta := range id.TypeArgs {
				rewArgs[i] = m.rewriteType(ta, env)
			}
			base := stripPkgPrefix(id.Name)
			if ed, ok2 := m.enumTemplates[base]; ok2 {
				cname := m.instantiateEnum(ed, rewArgs, id.Span)
				ex.X = &IdentExpr{Name: cname, Span: id.Span}
				return ex
			}
		}
		ex.X = m.rewriteExpr(ex.X, env, vars)
		return ex
	case *StructLitExpr:
		for i := range ex.Fields {
			ex.Fields[i].Value = m.rewriteExpr(ex.Fields[i].Value, env, vars)
		}
		if len(ex.TypeArgs) > 0 {
			rewArgs := make([]TypeRef, len(ex.TypeArgs))
			for i, ta := range ex.TypeArgs {
				rewArgs[i] = m.rewriteType(ta, env)
			}
			base := stripPkgPrefix(ex.TypeName)
			if sd, ok := m.structTemplates[base]; ok {
				ex.TypeName = m.instantiateStruct(sd, rewArgs, ex.Span)
				ex.TypeArgs = nil
			}
		} else if env != nil {
			if rep, ok := env[ex.TypeName]; ok {
				ex.TypeName = rep.Name
			}
		}
		return ex
	case *FnLitExpr:
		sub := cloneVarMap(vars)
		for i := range ex.Params {
			ex.Params[i].Type = m.rewriteType(ex.Params[i].Type, env)
			sub[ex.Params[i].Name] = ex.Params[i].Type
		}
		ex.RetType = m.rewriteType(ex.RetType, env)
		m.rewriteStmts(ex.Body, env, sub)
		return ex
	case *CallExpr:
		// 1. Rewrite `make([]T, n)` / `make(Map[K, V])` when MakeType is present
		if ex.MakeType != nil {
			mt := m.rewriteType(*ex.MakeType, env)
			ex.MakeType = &mt
			if ex.Callee != sliceLit && ex.Callee != arrayLit && ex.Callee != zeroBuiltin {
				ex.Callee = makeCallee(mt)
			}
		}
		// 2. Rewrite arguments first so their concrete types are known for inference
		for i := range ex.Args {
			ex.Args[i].Expr = m.rewriteExpr(ex.Args[i].Expr, env, vars)
		}
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			if ty, isVar := vars[ex.Callee[:dot]]; isVar {
				if fty, ok := m.fieldType(ty, ex.Callee[dot+1:]); ok && fty.Name == "Func" && m.methodOf(ty, ex.Callee[dot+1:]) == nil {
					fv := &FieldExpr{X: &IdentExpr{Name: ex.Callee[:dot], Span: ex.Span}, Field: ex.Callee[dot+1:], Span: ex.Span, FieldSpan: ex.MemberSpan}
					ex.Callee = ".()"
					ex.Args = append([]CallArg{{Expr: fv, Span: ex.Span}}, ex.Args...)
				}
			}
		}
		if strings.HasPrefix(ex.Callee, ".") {
			m.resolvePostfix(ex, vars)
			return ex
		}
		// 3. Generic enum payload constructor: `Option[i64].Some(42)` or `result.Option[i64].Some(42)`
		if len(ex.TypeArgs) > 0 {
			if dot := strings.LastIndexByte(ex.Callee, '.'); dot > 0 {
				enumBase := stripPkgPrefix(ex.Callee[:dot])
				variant := ex.Callee[dot+1:]
				if ed, ok := m.enumTemplates[enumBase]; ok {
					rewArgs := make([]TypeRef, len(ex.TypeArgs))
					for i, ta := range ex.TypeArgs {
						rewArgs[i] = m.rewriteType(ta, env)
					}
					cname := m.instantiateEnum(ed, rewArgs, ex.Span)
					ex.Callee = cname + "." + variant
					ex.TypeArgs = nil
					return ex
				}
			}
		}
		// 4. Generic function call (explicit `[T, ...]` or inferred from args!)
		if tmpl, ok := m.fnTemplates[ex.Callee]; ok && !(ex.Callee == "zero" && tmpl.Pkg != m.curPkg) {
			var targs []TypeRef
			if len(ex.TypeArgs) > 0 {
				targs = make([]TypeRef, len(ex.TypeArgs))
				for i, ta := range ex.TypeArgs {
					targs[i] = m.rewriteType(ta, env)
				}
			} else {
				var okInf bool
				targs, okInf = m.inferCallTypeArgs(tmpl, ex.Args, vars)
				if !okInf {
					m.fail(ex.Span, "E200_TYPE_ERROR", fmt.Sprintf("cannot infer type arguments for generic function %q; supply explicit [%s]", ex.Callee, strings.Join(tmpl.TypeParams, ", ")))
					return ex
				}
			}
			ex.Callee = m.instantiateFn(tmpl, targs, ex.Span)
			ex.TypeArgs = nil
			return ex
		}
		// 4b. Safe generic zero-value builtin: `zero[T]()` (shadowed only by a generic `func zero[T]` or local var)
		_, local := vars[ex.Callee]
		if ex.Callee == "zero" && len(ex.TypeArgs) > 0 && !local {
			if len(ex.TypeArgs) != 1 || len(ex.Args) != 0 {
				m.fail(ex.Span, "E200_TYPE_ERROR", fmt.Sprintf("zero[T]() expects 1 type argument and 0 value arguments, got %d type arg(s) and %d value arg(s)", len(ex.TypeArgs), len(ex.Args)))
				return ex
			}
			mt := m.rewriteType(ex.TypeArgs[0], env)
			ex.Callee = zeroBuiltin
			ex.MakeType = &mt
			ex.TypeArgs = nil
			return ex
		}
		// 5. Reading a generic struct from JSON: `G_from_json[i64](raw)`
		if sd := m.jsonReaders[ex.Callee]; sd != nil && !local && m.concreteFuncs[ex.Callee] == nil {
			if len(ex.TypeArgs) == 0 {
				m.fail(ex.Span, "E200_TYPE_ERROR", fmt.Sprintf("%q needs the type to read; write %s[%s](...) with real types", ex.Callee, ex.Callee, strings.Join(sd.TypeParams, ", ")))
				return ex
			}
			targs := make([]TypeRef, len(ex.TypeArgs))
			for i, ta := range ex.TypeArgs {
				targs[i] = m.rewriteType(ta, env)
			}
			if cname := m.instantiateStruct(sd, targs, ex.Span); m.err == nil {
				ex.Callee, ex.TypeArgs = jsonReaderName(m.concreteStructs[cname]), nil
			}
		}
		return ex
	}
	return e
}

// usesPostfixCalls reports whether f calls or slices a value that is not a plain variable.
func usesPostfixCalls(f *File) bool {
	fields := map[string]bool{}
	for _, sd := range f.Structs {
		for _, fld := range sd.Fields {
			if fld.Type.Name == "Func" {
				fields[fld.Name] = true
			}
		}
	}
	found := false
	for _, fn := range f.Funcs {
		visitStmts(fn.Body, func(e Expr) {
			if ce, ok := e.(*CallExpr); ok {
				dot := strings.LastIndexByte(ce.Callee, '.')
				found = found || dot == 0 || len(ce.TypeArgs) > 0 || (dot > 0 && fields[ce.Callee[dot+1:]])
			}
		}, nil)
	}
	return found
}

func (m *monomorphizer) fieldType(ty TypeRef, name string) (TypeRef, bool) {
	sn := ty.Name
	if sn == "Ref" {
		sn = ty.DType
	}
	if sd, ok := m.concreteStructs[sn]; ok {
		for _, f := range sd.Fields {
			if f.Name == name {
				return f.Type, true
			}
		}
	}
	return TypeRef{}, false
}

// methodOf finds the method a value of type ty answers to, with or without its package prefix.
func (m *monomorphizer) methodOf(ty TypeRef, meth string) *FnDecl {
	names := []string{ty.Name + "." + meth}
	if ty.Name == "Ref" {
		names = []string{"Ref_" + ty.DType + "." + meth, ty.DType + "." + meth}
	}
	for _, n := range names {
		if fn, ok := m.concreteFuncs[n]; ok {
			return fn
		}
	}
	for _, n := range names {
		for _, fn := range m.file.Funcs {
			if fn.Recv != nil && strings.HasSuffix(fn.Name, "."+n) {
				return fn
			}
		}
	}
	return nil
}

// resolvePostfix turns a call on an expression into a named call: the receiver's method,
// or a small generated function that binds the value to a parameter and uses it there.
func (m *monomorphizer) resolvePostfix(ex *CallExpr, vars map[string]TypeRef) {
	recv, op := &ex.Args[0], ex.Callee
	ty, ok := m.inferExprType(recv.Expr, vars)
	if !ok {
		m.fail(ex.Span, "E200_TYPE_ERROR", "cannot tell the type of the value used here; assign it to a variable first")
		return
	}
	self := &IdentExpr{Name: "self__", Span: ex.Span}
	params := []Param{{Name: self.Name, Type: ty, Span: ex.Span}}
	arg := func(mode PassMode, name string, pty TypeRef) CallArg {
		params = append(params, Param{Mode: mode, Name: name, Type: pty, Span: ex.Span})
		return CallArg{Mode: mode, Expr: &IdentExpr{Name: name, Span: ex.Span}, Span: ex.Span}
	}
	synth := func(name string, ret TypeRef, rets []TypeRef, cts []Contract, body Expr) {
		// Each file gets its own: names hold only line and column, and bodies may use private names.
		key := m.curFile + "|" + m.curPkg + "|" + name
		if made, done := m.helpers[key]; done {
			ex.Callee = made
			return
		}
		name = m.freeFuncName(strings.ReplaceAll(name, ".", "_"))
		m.helpers[key], ex.Callee = name, name
		st := []Stmt{&ReturnStmt{Value: body, Span: ex.Span}}
		if ret.Name == "" && len(rets) == 0 {
			st = []Stmt{&ExprStmt{Expr: body, Span: ex.Span}}
		}
		fn := &FnDecl{Name: name, Params: params, RetType: ret, RetTypes: rets, Contracts: cts, Body: st,
			Span: ex.Span, NameSpan: ex.Span, EndSpan: ex.Span, File: m.curFile, Pkg: m.curPkg}
		m.concreteFuncs[name] = fn
		m.file.Funcs = append(m.file.Funcs, fn)
	}
	if fty, isField := m.fieldType(ty, op[1:]); isField && fty.Name == "Func" && m.methodOf(ty, op[1:]) == nil {
		recv.Expr = &FieldExpr{X: recv.Expr, Field: op[1:], Span: ex.Span, FieldSpan: ex.MemberSpan}
		op, ty = ".()", fty
		params[0].Type = fty
	}
	switch op {
	case ".()":
		if ty.Name != "Func" {
			m.fail(ex.Span, "E200_TYPE_ERROR", fmt.Sprintf("cannot call a value of type %s", formatTypeRefShort(ty)))
			return
		}
		params[0].Type.Scoped = true
		call := &CallExpr{Callee: self.Name, Span: ex.Span, EndSpan: ex.EndSpan}
		for i, pt := range ty.FnParams {
			name := fmt.Sprintf("a%d__", i)
			if i < len(ty.FnParamNames) && ty.FnParamNames[i] != "" {
				name = ty.FnParamNames[i]
			}
			call.Args = append(call.Args, arg(ModeValue, name, pt))
		}
		var ret TypeRef
		if ty.FnRet != nil {
			ret = *ty.FnRet
		}
		name := "call__" + mangleTypeRef(ty)
		copyTexts.Store(name, "a function value")
		if len(ty.FnContracts) > 0 {
			name += fmt.Sprintf("_%d_%d", ex.Span.Line, ex.Span.Col)
		}
		synth(name, ret, nil, ty.FnContracts, call)
	case ".[:]":
		if ty.Name != "Slice" && ty.Name != "str" && ty.Name != "Array" {
			m.fail(ex.Span, "E200_TYPE_ERROR", fmt.Sprintf("cannot slice a value of type %s", formatTypeRefShort(ty)))
			return
		}
		i64 := TypeRef{Name: "i64", Span: ex.Span}
		sl := &SliceExpr{Base: self.Name, Lo: arg(ModeValue, "lo", i64).Expr, Span: ex.Span}
		name := "slicefrom__" + mangleTypeRef(ty)
		if len(ex.Args) == 3 {
			sl.Hi = arg(ModeValue, "hi", i64).Expr
			name = "slice__" + mangleTypeRef(ty)
		}
		retTy := ty
		if ty.Name == "Array" {
			var elem TypeRef
			if len(ty.Inner) == 1 && ty.Inner[0] != nil {
				elem = *ty.Inner[0]
			} else if _, ek, ok := arrayDTypeParts(ty.DType); ok {
				elem = parseContainerElemKey(ek, ex.Span)
			}
			ec := elem
			retTy = TypeRef{Name: "Slice", DType: containerElemKey(elem), Inner: []*TypeRef{&ec}, Span: ex.Span}
		}
		synth(name, retTy, nil, nil, sl)
	default:
		meth := op[1:]
		if fn := m.methodOf(ty, meth); fn != nil && len(fn.Params) > 0 {
			ex.Callee = fn.Name
			recv.Mode = fn.Params[0].Mode
			return
		}
		for _, id := range m.file.Interfaces {
			if id.Name != ty.Name {
				continue
			}
			for _, im := range id.Methods {
				if im.Name != meth {
					continue
				}
				call := &CallExpr{Callee: self.Name + "." + meth, Span: ex.Span, EndSpan: ex.EndSpan}
				for _, p := range im.Params {
					call.Args = append(call.Args, arg(p.Mode, p.Name, p.Type))
				}
				synth("dyn__"+ty.Name+"_"+meth, im.RetType, im.RetTypes, im.Contracts, call)
				return
			}
		}
		m.fail(ex.Span, "E200_TYPE_ERROR", fmt.Sprintf("type %s has no method %q that can be called on an expression; if it has one, assign the value to a variable first", formatTypeRefShort(ty), meth))
	}
}

// freeFuncName numbers name until no function has it, here or in the generated C.
func (m *monomorphizer) freeFuncName(name string) string {
	used := map[string]bool{}
	for _, fn := range m.file.Funcs {
		used[strings.ReplaceAll(fn.Name, ".", "__")] = true
	}
	free := name
	for i := 2; used[free]; i++ {
		free = fmt.Sprintf("%s__%d", name, i)
	}
	return free
}

func isUntypedIntLit(e Expr) bool {
	switch x := e.(type) {
	case *IntLitExpr:
		return !x.Unsigned && !x.Typed
	case *UnaryExpr:
		return (x.Op == "-" || x.Op == "+") && isUntypedIntLit(x.X)
	}
	return false
}

// genericArgPass orders generic inference: 0=typed, 1=float-lit expr, 2=untyped int lit.
func genericArgPass(e Expr) int {
	if isUntypedIntLit(e) {
		return 2
	}
	if isFloatLit(e) {
		return 1
	}
	return 0
}

func (m *monomorphizer) inferCallTypeArgs(tmpl *FnDecl, args []CallArg, vars map[string]TypeRef) ([]TypeRef, bool) {
	tpSet := make(map[string]bool, len(tmpl.TypeParams))
	for _, tp := range tmpl.TypeParams {
		tpSet[tp] = true
	}
	inferred := map[string]TypeRef{}
	for pass := 0; pass < 3; pass++ {
		for i := 0; i < len(tmpl.Params) && i < len(args); i++ {
			if genericArgPass(args[i].Expr) != pass {
				continue
			}
			if actual, ok := m.inferExprType(args[i].Expr, vars); ok {
				// The result type of a function that is declared later still has its type arguments.
				m.unifyType(tmpl.Params[i].Type, m.rewriteType(actual, nil), tpSet, inferred)
			}
		}
	}
	out := make([]TypeRef, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		tr, ok := inferred[tp]
		if !ok || tr.Name == "" {
			return nil, false
		}
		out[i] = tr
	}
	return out, true
}

func (m *monomorphizer) unifyType(pat, actual TypeRef, tpSet map[string]bool, inferred map[string]TypeRef) {
	if tpSet[pat.Name] && len(pat.TypeArgs) == 0 {
		if _, exists := inferred[pat.Name]; !exists && actual.Name != "" {
			inferred[pat.Name] = actual
		}
		return
	}
	if pat.Name == "Slice" && actual.Name == "Slice" {
		pe := sliceElemRef(pat)
		ae := sliceElemRef(actual)
		m.unifyType(pe, ae, tpSet, inferred)
		return
	}
	if pat.Name == "Array" && actual.Name == "Array" {
		if pat.ArrayLenName != "" && tpSet[pat.ArrayLenName] {
			if _, exists := inferred[pat.ArrayLenName]; !exists {
				inferred[pat.ArrayLenName] = TypeRef{Name: "#const:" + strconv.FormatInt(actual.ArrayLen, 10), Span: actual.Span}
			}
		} else if pat.ArrayLen != actual.ArrayLen {
			return
		}
		var pe, ae TypeRef
		if len(pat.Inner) == 1 && pat.Inner[0] != nil {
			pe = *pat.Inner[0]
		} else if _, ek, ok := arrayDTypeParts(pat.DType); ok {
			pe = parseContainerElemKey(ek, pat.Span)
		}
		if len(actual.Inner) == 1 && actual.Inner[0] != nil {
			ae = *actual.Inner[0]
		} else if _, ek, ok := arrayDTypeParts(actual.DType); ok {
			ae = parseContainerElemKey(ek, actual.Span)
		}
		m.unifyType(pe, ae, tpSet, inferred)
		return
	}
	if pat.Name == "Ref" && actual.Name == "Ref" {
		pe := refElemRef(pat)
		ae := refElemRef(actual)
		m.unifyType(pe, ae, tpSet, inferred)
		return
	}
	if (pat.Name == "Chan" && actual.Name == "Chan") || (pat.Name == "Mutex" && actual.Name == "Mutex") {
		var pe, ae TypeRef
		if len(pat.Inner) == 1 {
			pe = *pat.Inner[0]
		} else {
			pe = TypeRef{Name: pat.DType}
		}
		if len(actual.Inner) == 1 {
			ae = *actual.Inner[0]
		} else {
			ae = TypeRef{Name: actual.DType}
		}
		m.unifyType(pe, ae, tpSet, inferred)
		return
	}
	if pat.Name == "Map" && actual.Name == "Map" {
		pk, pv := mapKVRefs(pat)
		ak, av := mapKVRefs(actual)
		m.unifyType(pk, ak, tpSet, inferred)
		m.unifyType(pv, av, tpSet, inferred)
		return
	}
	if pat.Name == "Func" && actual.Name == "Func" {
		for i := 0; i < len(pat.FnParams) && i < len(actual.FnParams); i++ {
			m.unifyType(pat.FnParams[i], actual.FnParams[i], tpSet, inferred)
		}
		if pat.FnRet != nil && actual.FnRet != nil {
			m.unifyType(*pat.FnRet, *actual.FnRet, tpSet, inferred)
		}
		return
	}
	// Unify generic struct/enum pattern `Option[T]` against concrete `Option__i64`
	if of, ok := m.file.copyNames[actual.Name]; ok && len(of.TypeArgs) == len(pat.TypeArgs) {
		if stripPkgPrefix(of.Name) == stripPkgPrefix(pat.Name) {
			for i := range pat.TypeArgs {
				m.unifyType(pat.TypeArgs[i], of.TypeArgs[i], tpSet, inferred)
			}
		}
		return
	}
	if len(pat.TypeArgs) > 0 {
		base := stripPkgPrefix(pat.Name)
		prefix := base + "__"
		if strings.HasPrefix(actual.Name, prefix) {
			rest := strings.TrimPrefix(actual.Name, prefix)
			parts := strings.Split(rest, "__")
			if len(parts) == len(pat.TypeArgs) {
				for i, p := range parts {
					m.unifyType(pat.TypeArgs[i], unmangleSimpleType(p), tpSet, inferred)
				}
			}
		}
	}
}

func unmangleSimpleType(s string) TypeRef {
	if strings.HasPrefix(s, "Slice_") {
		el := unmangleSimpleType(strings.TrimPrefix(s, "Slice_"))
		dt := el.Name
		if el.Name == "Ref" {
			dt = "Ref:" + el.DType
		}
		return TypeRef{Name: "Slice", DType: dt, Inner: []*TypeRef{&el}}
	}
	if strings.HasPrefix(s, "Ref_") {
		el := unmangleSimpleType(strings.TrimPrefix(s, "Ref_"))
		return TypeRef{Name: "Ref", DType: el.Name, Inner: []*TypeRef{&el}}
	}
	return TypeRef{Name: s}
}

func sliceElemRef(tr TypeRef) TypeRef {
	if len(tr.Inner) == 1 {
		return *tr.Inner[0]
	}
	if strings.HasPrefix(tr.DType, "Ref:") {
		el := TypeRef{Name: strings.TrimPrefix(tr.DType, "Ref:")}
		return TypeRef{Name: "Ref", DType: el.Name, Inner: []*TypeRef{&el}}
	}
	return TypeRef{Name: tr.DType}
}

func refElemRef(tr TypeRef) TypeRef {
	if len(tr.Inner) == 1 {
		return *tr.Inner[0]
	}
	return TypeRef{Name: tr.DType}
}

func mapKVRefs(tr TypeRef) (TypeRef, TypeRef) {
	if len(tr.Inner) == 2 {
		return *tr.Inner[0], *tr.Inner[1]
	}
	parts := strings.SplitN(tr.DType, ":", 2)
	if len(parts) != 2 {
		return TypeRef{}, TypeRef{}
	}
	kt := TypeRef{Name: parts[0]}
	vs := parts[1]
	if strings.HasPrefix(vs, "Ref:") {
		el := TypeRef{Name: strings.TrimPrefix(vs, "Ref:")}
		return kt, TypeRef{Name: "Ref", DType: el.Name, Inner: []*TypeRef{&el}}
	}
	if strings.HasPrefix(vs, "Slice:") {
		el := TypeRef{Name: strings.TrimPrefix(vs, "Slice:")}
		return kt, TypeRef{Name: "Slice", DType: el.Name, Inner: []*TypeRef{&el}}
	}
	return kt, TypeRef{Name: vs}
}

func (m *monomorphizer) lookupMethodOnExpr(callee string, vars map[string]TypeRef) (*FnDecl, bool) {
	dot := strings.IndexByte(callee, '.')
	if dot <= 0 {
		return nil, false
	}
	recv := callee[:dot]
	meth := callee[dot+1:]
	ty, ok := vars[recv]
	if !ok {
		return nil, false
	}
	if ty.Name == "Ref" {
		if fn, ok2 := m.concreteFuncs["Ref_"+ty.DType+"."+meth]; ok2 {
			return fn, true
		}
		if fn, ok2 := m.concreteFuncs[ty.DType+"."+meth]; ok2 {
			return fn, true
		}
	} else {
		if fn, ok2 := m.concreteFuncs[ty.Name+"."+meth]; ok2 {
			return fn, true
		}
	}
	return nil, false
}

func (m *monomorphizer) inferExprType(e Expr, vars map[string]TypeRef) (TypeRef, bool) {
	if e == nil {
		return TypeRef{}, false
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return TypeRef{Name: "u64"}, true
		}
		return TypeRef{Name: "i64"}, true
	case *FloatLitExpr:
		return TypeRef{Name: "f32"}, true
	case *StrLitExpr:
		return TypeRef{Name: "str"}, true
	case *BoolLitExpr:
		return TypeRef{Name: "bool"}, true
	case *IdentExpr:
		if ty, ok := vars[ex.Name]; ok {
			return ty, true
		}
		if fn, ok := m.concreteFuncs[ex.Name]; ok {
			rt := fn.RetType
			if len(fn.RetTypes) > 1 {
				rt = resultsType(fn.RetTypes, Span{})
			}
			ty := TypeRef{Name: "Func", FnRet: &rt}
			for _, p := range fn.Params {
				ty.FnParams = append(ty.FnParams, p.Type)
			}
			return m.rewriteType(ty, nil), true
		}
		return TypeRef{}, false
	case *UnaryExpr:
		return m.inferExprType(ex.X, vars)
	case *TryExpr:
		if ty, ok := m.inferExprType(ex.X, vars); ok {
			if ed, ok2 := m.concreteEnums[ty.Name]; ok2 && len(ed.OriginArgs) >= 1 && (isBuiltinResult(ed) || isBuiltinOption(ed)) {
				return ed.OriginArgs[0], true
			}
			if len(ty.TypeArgs) >= 1 {
				return ty.TypeArgs[0], true
			}
		}
		return TypeRef{}, false
	case *CoalesceExpr:
		if ty, ok := m.inferExprType(ex.Left, vars); ok {
			if ed, ok2 := m.concreteEnums[ty.Name]; ok2 && len(ed.OriginArgs) == 1 && isBuiltinOption(ed) {
				return ed.OriginArgs[0], true
			}
			if len(ty.TypeArgs) >= 1 {
				return ty.TypeArgs[0], true
			}
		}
		return m.inferExprType(ex.Right, vars)
	case *BinaryExpr:
		switch ex.Op {
		case "==>", "==", "!=", "<", "<=", ">", ">=", "&&", "||":
			return TypeRef{Name: "bool"}, true
		}
		lt, lok := m.inferExprType(ex.Left, vars)
		rt, rok := m.inferExprType(ex.Right, vars)
		if lok && rok && isNumType(lt.Name) && isNumType(rt.Name) {
			switch ex.Op {
			case "+", "-", "*", "/", "%":
				return TypeRef{Name: arithType(ex.Left, ex.Right, lt.Name, rt.Name)}, true
			case "&", "|", "^", "<<", ">>":
				return TypeRef{Name: bitType(ex.Op, ex.Left, ex.Right, lt.Name, rt.Name)}, true
			}
		}
		if isLitExpr(ex.Left) && rok {
			return rt, true
		}
		return lt, lok
	case *SliceExpr:
		ty, ok := vars[ex.Base]
		return ty, ok
	case *StructLitExpr:
		return TypeRef{Name: ex.TypeName}, true
	case *FnLitExpr:
		var ps []TypeRef
		for _, p := range ex.Params {
			ps = append(ps, p.Type)
		}
		var ret *TypeRef
		if ex.RetType.Name != "" {
			rt := ex.RetType
			ret = &rt
		}
		return TypeRef{Name: "Func", Scoped: ex.Scoped, FnParams: ps, FnRet: ret}, true
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if _, isEnum := m.concreteEnums[id.Name]; isEnum {
				return TypeRef{Name: id.Name}, true
			}
		}
		if baseTy, ok := m.inferExprType(ex.X, vars); ok {
			sn := baseTy.Name
			if sn == "Ref" {
				sn = baseTy.DType
			}
			if sd, ok2 := m.concreteStructs[sn]; ok2 {
				for _, f := range sd.Fields {
					if f.Name == ex.Field {
						return f.Type, true
					}
				}
			}
		}
		return TypeRef{}, false
	case *IndexExpr:
		var baseTy TypeRef
		var ok bool
		if ex.BaseExpr != nil {
			baseTy, ok = m.inferExprType(ex.BaseExpr, vars)
		} else {
			baseTy, ok = vars[ex.Base]
		}
		if ok && baseTy.Name == "Slice" {
			return sliceElemRef(baseTy), true
		}
		if ok && baseTy.Name == "Array" {
			if len(baseTy.Inner) == 1 && baseTy.Inner[0] != nil {
				return *baseTy.Inner[0], true
			}
			if _, ek, has := arrayDTypeParts(baseTy.DType); has {
				return parseContainerElemKey(ek, ex.Span), true
			}
		}
		if ok && baseTy.Name == "str" {
			return TypeRef{Name: "i64"}, true
		}
		return TypeRef{}, false
	case *CallExpr:
		if ex.MakeType != nil {
			return *ex.MakeType, true
		}
		if ex.Callee == "zero" && len(ex.TypeArgs) == 1 && len(ex.Args) == 0 {
			_, local := vars["zero"]
			tmpl, hasTmpl := m.fnTemplates["zero"]
			if !local && (!hasTmpl || tmpl.Pkg != m.curPkg) {
				return m.rewriteType(ex.TypeArgs[0], nil), true
			}
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			dt := strings.TrimPrefix(ex.Callee, "make_slice_")
			return TypeRef{Name: "Slice", DType: dt}, true
		}
		if ex.Callee == "make_map_str_i64" {
			return TypeRef{Name: "Map", DType: "str:i64"}, true
		}
		if ex.Callee == "make_map_str_str" {
			return TypeRef{Name: "Map", DType: "str:str"}, true
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			return TypeRef{Name: "Map", DType: strings.TrimPrefix(ex.Callee, "make_map:")}, true
		}
		if strings.HasPrefix(ex.Callee, "make_chan:") {
			return TypeRef{Name: "Chan", DType: strings.TrimPrefix(ex.Callee, "make_chan:")}, true
		}
		if strings.HasPrefix(ex.Callee, "make_mutex:") {
			return TypeRef{Name: "Mutex", DType: strings.TrimPrefix(ex.Callee, "make_mutex:")}, true
		}
		if ex.Callee == "new" && len(ex.Args) == 1 {
			if inner, ok := m.inferExprType(ex.Args[0].Expr, vars); ok {
				return TypeRef{Name: "Ref", DType: inner.Name, Inner: []*TypeRef{&inner}}, true
			}
		}
		if ex.Callee == "str_to_bytes" {
			return TypeRef{Name: "Slice", DType: "u8"}, true
		}
		if ex.Callee == "bytes_to_str" || ex.Callee == "i64_to_str" {
			return TypeRef{Name: "str"}, true
		}
		if ex.Callee == "map_keys" && len(ex.Args) == 1 {
			if mt, ok := m.inferExprType(ex.Args[0].Expr, vars); ok && mt.Name == "Map" {
				kt, _ := mapKVRefs(mt)
				return TypeRef{Name: "Slice", DType: kt.Name, Inner: []*TypeRef{&kt}}, true
			}
		}
		if ex.Callee == "map_get" && len(ex.Args) == 2 {
			if mt, ok := m.inferExprType(ex.Args[0].Expr, vars); ok && mt.Name == "Map" {
				_, vt := mapKVRefs(mt)
				return vt, true
			}
		}
		if dot := strings.LastIndexByte(ex.Callee, '.'); dot > 0 {
			if _, isEnum := m.concreteEnums[ex.Callee[:dot]]; isEnum {
				return TypeRef{Name: ex.Callee[:dot]}, true
			}
		}
		// A function further down is not rewritten yet: its type may still say `G[i64]`.
		if fn, ok := m.concreteFuncs[ex.Callee]; ok && fn.RetType.Name != "" {
			return m.rewriteType(fn.RetType, nil), true
		}
		if fn, ok := m.lookupMethodOnExpr(ex.Callee, vars); ok && fn.RetType.Name != "" {
			return m.rewriteType(fn.RetType, nil), true
		}
		switch ex.Callee {
		case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
			return TypeRef{Name: ex.Callee}, true
		}
		if ty, ok := vars[ex.Callee]; ok && ty.Name == "Func" && ty.FnRet != nil {
			return *ty.FnRet, ty.FnRet.Name != ""
		}
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			for _, id := range m.file.Interfaces {
				for _, im := range id.Methods {
					if id.Name == vars[ex.Callee[:dot]].Name && im.Name == ex.Callee[dot+1:] {
						return im.RetType, im.RetType.Name != ""
					}
				}
			}
		}
		if sig, ok := builtinSigs[ex.Callee]; ok && sig.ret != "" {
			return builtinType(sig.ret), true
		}
		if len(ex.Args) > 0 {
			switch ex.Callee {
			case "chan_recv", "chan_try_recv", "chan_recv_timeout", "mutex_get":
				if ty, ok := m.inferExprType(ex.Args[0].Expr, vars); ok && (ty.Name == "Chan" || ty.Name == "Mutex") {
					return sliceElemRef(ty), true
				}
			case "append", "old", "declassify":
				return m.inferExprType(ex.Args[0].Expr, vars)
			case "sqrt", "rsqrt", "exp", "log", "cos", "sin":
				ty, ok := m.inferExprType(ex.Args[0].Expr, vars)
				if !ok {
					return TypeRef{}, false
				}
				rt, _ := mathBuiltinResultType(ex.Callee, ty.Name)
				return TypeRef{Name: rt, Span: ex.Span}, true
			case "pow":
				if len(ex.Args) != 2 {
					return TypeRef{}, false
				}
				t0, ok0 := m.inferExprType(ex.Args[0].Expr, vars)
				t1, ok1 := m.inferExprType(ex.Args[1].Expr, vars)
				if ok0 && t0.Name == "f64" || ok1 && t1.Name == "f64" {
					return TypeRef{Name: "f64", Span: ex.Span}, true
				}
				if !ok0 || !ok1 {
					return TypeRef{}, false
				}
				rt, _ := mathBuiltinResultType(ex.Callee, t0.Name, t1.Name)
				return TypeRef{Name: rt, Span: ex.Span}, true
			}
		}
	}
	return TypeRef{}, false
}

// --- Deep AST cloner (substituting TypeRefs from `env`) ---

func cloneVarMap(src map[string]TypeRef) map[string]TypeRef {
	out := make(map[string]TypeRef, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func cloneTypeRef(tr TypeRef) TypeRef {
	out := tr
	if len(tr.FnParams) > 0 {
		out.FnParams = make([]TypeRef, len(tr.FnParams))
		for i, p := range tr.FnParams {
			out.FnParams[i] = cloneTypeRef(p)
		}
	}
	if tr.FnRet != nil {
		rt := cloneTypeRef(*tr.FnRet)
		out.FnRet = &rt
	}
	if len(tr.TypeArgs) > 0 {
		out.TypeArgs = make([]TypeRef, len(tr.TypeArgs))
		for i, ta := range tr.TypeArgs {
			out.TypeArgs[i] = cloneTypeRef(ta)
		}
	}
	if len(tr.Inner) > 0 {
		out.Inner = make([]*TypeRef, len(tr.Inner))
		for i, in := range tr.Inner {
			cp := cloneTypeRef(*in)
			out.Inner[i] = &cp
		}
	}
	if len(tr.FnParamNames) > 0 {
		out.FnParamNames = append([]string(nil), tr.FnParamNames...)
	}
	if len(tr.FnContracts) > 0 {
		out.FnContracts = append([]Contract(nil), tr.FnContracts...)
	}
	if tr.ResourceInv != nil {
		ri := *tr.ResourceInv
		out.ResourceInv = &ri
	}
	return out
}

func (m *monomorphizer) cloneStmts(stmts []Stmt, env map[string]TypeRef) []Stmt {
	if stmts == nil {
		return nil
	}
	out := make([]Stmt, len(stmts))
	for i, st := range stmts {
		out[i] = m.cloneStmt(st, env)
	}
	return out
}

func (m *monomorphizer) cloneStmt(st Stmt, env map[string]TypeRef) Stmt {
	switch s := st.(type) {
	case *VarDeclStmt:
		cp := *s
		if s.Type != nil {
			rt := m.rewriteType(*s.Type, env)
			cp.Type = &rt
		}
		cp.Init = m.cloneExpr(s.Init, env)
		return &cp
	case *MultiVarDeclStmt:
		cp := *s
		cp.Names = append([]string(nil), s.Names...)
		cp.NameSpans = append([]Span(nil), s.NameSpans...)
		cp.Init = m.cloneExpr(s.Init, env)
		return &cp
	case *MultiAssignStmt:
		cp := *s
		cp.Names = append([]string(nil), s.Names...)
		cp.NameSpans = append([]Span(nil), s.NameSpans...)
		cp.Init = m.cloneExpr(s.Init, env)
		return &cp
	case *AssignStmt:
		cp := *s
		cp.Value = m.cloneExpr(s.Value, env)
		return &cp
	case *IndexAssignStmt:
		cp := *s
		cp.Index = m.cloneExpr(s.Index, env)
		if len(s.Rest) > 0 {
			cp.Rest = make([]Expr, len(s.Rest))
			for i, r := range s.Rest {
				cp.Rest[i] = m.cloneExpr(r, env)
			}
		}
		cp.Value = m.cloneExpr(s.Value, env)
		return &cp
	case *FieldAssignStmt:
		cp := *s
		cp.Value = m.cloneExpr(s.Value, env)
		return &cp
	case *ReturnStmt:
		cp := *s
		cp.Value = m.cloneExpr(s.Value, env)
		if len(s.Values) > 0 {
			cp.Values = make([]Expr, len(s.Values))
			for i, v := range s.Values {
				cp.Values[i] = m.cloneExpr(v, env)
			}
		}
		return &cp
	case *IfStmt:
		cp := *s
		cp.Cond = m.cloneExpr(s.Cond, env)
		cp.Then = m.cloneStmts(s.Then, env)
		cp.Else = m.cloneStmts(s.Else, env)
		return &cp
	case *WhileStmt:
		cp := *s
		cp.Cond = m.cloneExpr(s.Cond, env)
		if len(s.Invariants) > 0 {
			cp.Invariants = make([]Contract, len(s.Invariants))
			for i, inv := range s.Invariants {
				cp.Invariants[i] = Contract{Kind: inv.Kind, Expr: m.cloneExpr(inv.Expr, env), Span: inv.Span}
			}
		}
		cp.Body = m.cloneStmts(s.Body, env)
		return &cp
	case *RegionStmt:
		cp := *s
		cp.Body = m.cloneStmts(s.Body, env)
		return &cp
	case *WithStmt:
		cp := *s
		cp.Target = m.cloneExpr(s.Target, env)
		cp.Body = m.cloneStmts(s.Body, env)
		return &cp
	case *MatchStmt:
		cp := *s
		cp.Expr = m.cloneExpr(s.Expr, env)
		cp.Arms = make([]MatchArm, len(s.Arms))
		for i, arm := range s.Arms {
			ac := arm
			if len(arm.EnumTypeArgs) > 0 {
				ac.EnumTypeArgs = make([]TypeRef, len(arm.EnumTypeArgs))
				for k, ta := range arm.EnumTypeArgs {
					ac.EnumTypeArgs[k] = m.rewriteType(ta, env)
				}
			}
			ac.Body = m.cloneStmts(arm.Body, env)
			cp.Arms[i] = ac
		}
		return &cp
	case *SwitchStmt:
		cp := *s
		cp.Expr = m.cloneExpr(s.Expr, env)
		cp.Cases = make([]SwitchCase, len(s.Cases))
		for i, sc := range s.Cases {
			scc := sc
			if len(sc.Values) > 0 {
				scc.Values = make([]Expr, len(sc.Values))
				for j, v := range sc.Values {
					scc.Values[j] = m.cloneExpr(v, env)
				}
			}
			scc.Body = m.cloneStmts(sc.Body, env)
			cp.Cases[i] = scc
		}
		return &cp
	case *DeferStmt:
		cp := *s
		cp.Stmt = m.cloneStmt(s.Stmt, env)
		return &cp
	case *ExprStmt:
		cp := *s
		cp.Expr = m.cloneExpr(s.Expr, env)
		return &cp
	case *BreakStmt:
		cp := *s
		return &cp
	case *ContinueStmt:
		cp := *s
		return &cp
	default:
		return st
	}
}

// copyExpr copies e, so that a pass which changes names in place sees each use once.
func copyExpr(e Expr) Expr { return (&monomorphizer{}).cloneExpr(e, nil) }

func (m *monomorphizer) cloneExpr(e Expr, env map[string]TypeRef) Expr {
	if e == nil {
		return nil
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		cp := *ex
		return &cp
	case *FloatLitExpr:
		cp := *ex
		return &cp
	case *StrLitExpr:
		cp := *ex
		return &cp
	case *BoolLitExpr:
		cp := *ex
		return &cp
	case *NilLitExpr:
		cp := *ex
		return &cp
	case *IdentExpr:
		if env != nil && len(ex.TypeArgs) == 0 {
			if rep, ok := env[ex.Name]; ok && strings.HasPrefix(rep.Name, "#const:") {
				if v, err := strconv.ParseInt(strings.TrimPrefix(rep.Name, "#const:"), 10, 64); err == nil {
					return &IntLitExpr{Val: v, UVal: uint64(v), Typed: true, Span: ex.Span}
				}
			}
		}
		cp := *ex
		if len(ex.TypeArgs) > 0 {
			cp.TypeArgs = make([]TypeRef, len(ex.TypeArgs))
			for i, ta := range ex.TypeArgs {
				cp.TypeArgs[i] = m.rewriteType(ta, env)
			}
		}
		return &cp
	case *BinaryExpr:
		cp := *ex
		cp.Left = m.cloneExpr(ex.Left, env)
		cp.Right = m.cloneExpr(ex.Right, env)
		return &cp
	case *UnaryExpr:
		cp := *ex
		cp.X = m.cloneExpr(ex.X, env)
		return &cp
	case *TryExpr:
		cp := *ex
		cp.X = m.cloneExpr(ex.X, env)
		return &cp
	case *CoalesceExpr:
		cp := *ex
		cp.Left = m.cloneExpr(ex.Left, env)
		cp.Right = m.cloneExpr(ex.Right, env)
		return &cp
	case *IndexExpr:
		cp := *ex
		cp.BaseExpr = m.cloneExpr(ex.BaseExpr, env)
		cp.Index = m.cloneExpr(ex.Index, env)
		if len(ex.Rest) > 0 {
			cp.Rest = make([]Expr, len(ex.Rest))
			for i, r := range ex.Rest {
				cp.Rest[i] = m.cloneExpr(r, env)
			}
		}
		return &cp
	case *SliceExpr:
		cp := *ex
		cp.Lo = m.cloneExpr(ex.Lo, env)
		cp.Hi = m.cloneExpr(ex.Hi, env)
		return &cp
	case *FieldExpr:
		cp := *ex
		cp.X = m.cloneExpr(ex.X, env)
		return &cp
	case *StructLitExpr:
		cp := *ex
		if len(ex.TypeArgs) > 0 {
			cp.TypeArgs = make([]TypeRef, len(ex.TypeArgs))
			for i, ta := range ex.TypeArgs {
				cp.TypeArgs[i] = m.rewriteType(ta, env)
			}
		}
		cp.Fields = make([]StructLitField, len(ex.Fields))
		for i, f := range ex.Fields {
			fc := f
			fc.Value = m.cloneExpr(f.Value, env)
			cp.Fields[i] = fc
		}
		return &cp
	case *FnLitExpr:
		cp := *ex
		cp.Params = make([]Param, len(ex.Params))
		for i, p := range ex.Params {
			pc := p
			pc.Type = m.rewriteType(p.Type, env)
			cp.Params[i] = pc
		}
		cp.RetType = m.rewriteType(ex.RetType, env)
		cp.Body = m.cloneStmts(ex.Body, env)
		return &cp
	case *CallExpr:
		cp := *ex
		if len(ex.TypeArgs) > 0 {
			cp.TypeArgs = make([]TypeRef, len(ex.TypeArgs))
			for i, ta := range ex.TypeArgs {
				cp.TypeArgs[i] = m.rewriteType(ta, env)
			}
		}
		if ex.MakeType != nil {
			mt := m.rewriteType(*ex.MakeType, env)
			cp.MakeType = &mt
		}
		cp.Args = make([]CallArg, len(ex.Args))
		for i, a := range ex.Args {
			ac := a
			ac.Expr = m.cloneExpr(a.Expr, env)
			cp.Args[i] = ac
		}
		return &cp
	default:
		return e
	}
}

// isLitExpr reports whether e is a bare number, which takes the type of the other operand.
func isLitExpr(e Expr) bool {
	switch x := e.(type) {
	case *IntLitExpr, *FloatLitExpr:
		return true
	case *UnaryExpr:
		return x.Op == "-" && isLitExpr(x.X)
	}
	return false
}
