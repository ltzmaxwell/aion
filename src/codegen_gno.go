package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// GnoEmitOptions controls how emitGnoWithOptions lowers an Aion File/Package to
// gofmt-clean Gno source annotated with ltzmaxwell/gnoprove (Viper/Silicon + Z3) `// @` clauses.
type GnoEmitOptions struct {
	// OnlyFns, if non-empty, restricts emitted functions to these names plus their
	// transitive callees, referenced structs, and referenced constants.
	OnlyFns map[string]bool
	// ForVerify enables strict verification mode: skips unannotated `main` / IO-only
	// entrypoints and emits `// @aion-loc` source-map comments for diagnostic mapping.
	ForVerify bool
	// Complete refuses built-ins that Gno lacks, such as print_i64, and leaves out a main that
	// uses them. Without it the output calls them by name, for a caller that links its own.
	Complete bool
}

// emitGno lowers a checked Aion file to gofmt-clean Gno source annotated with
// ltzmaxwell/gnoprove (Viper/Silicon + Z3) `// @` verification clauses.
func emitGno(f *File) (string, error) {
	return emitGnoWithOptions(f, GnoEmitOptions{})
}

func emitGnoWithOptions(f *File, opts GnoEmitOptions) (string, error) {
	res, err := emitGnoWithSourceMap(f, opts)
	if err != nil {
		if res != nil {
			return res.Source, err
		}
		return "", err
	}
	return res.Source, nil
}

func emitGnoWithSourceMap(f *File, opts GnoEmitOptions) (*GnoEmitResult, error) {
	res, missing, err := emitGnoOnce(f, opts, "")
	if err != nil && missing != "" && opts.Complete && len(opts.OnlyFns) == 0 {
		res, _, err = emitGnoOnce(f, opts, missing) // an error here is about more than main
	}
	return res, err
}

// emitGnoOnce also returns the first thing that Gno lacks. With noMain, what main needs and Gno
// lacks, it leaves out main and the imported code that only main uses.
func emitGnoOnce(f *File, opts GnoEmitOptions, noMain string) (*GnoEmitResult, string, error) {
	m, err := requireMeaning(f, "emit-gno")
	if err != nil {
		return nil, "", err
	}
	for _, fn := range f.Funcs {
		if fn.ExportABI != "" && !fn.Imported {
			return nil, "", fmt.Errorf("emit-gno does not support export %q function %q (C ABI export is only supported by the C backend)", fn.ExportABI, fn.Name)
		}
	}
	g := &gnogen{
		file:            f,
		meaning:         m,
		rootFile:        f.Path,
		structs:         map[string]*StructDecl{},
		enums:           map[string]*EnumDecl{},
		funcs:           map[string]*FnDecl{},
		consts:          map[string]*ConstDecl{},
		constVals:       map[string]constVal{},
		opts:            opts,
		needMapHas:      map[string]bool{},
		needMapGet:      map[string][2]string{},
		ifaces:          map[string]bool{},
		ifaceDecls:      map[string]*InterfaceDecl{},
		keepIfaces:      map[string]bool{},
		varMapTypes:     map[string]string{},
		varTypes:        map[string]TypeRef{},
		needBuiltins:    map[string]bool{},
		needMapKeys:     map[string][2]TypeRef{},
		needHelpers:     map[string]bool{},
		needSliceClone:  map[string]TypeRef{},
		needMapClone:    map[string][2]TypeRef{},
		needMapAt:       map[string][2]TypeRef{},
		needMapFill:     map[string][2]TypeRef{},
		needStructClone: map[string]bool{},
		needNewStruct:   map[string]bool{},
		needSubslice:    map[string]TypeRef{},
		needRules:       map[string]bool{},
		needDeref:       map[string]string{},
		needIfaceNonNil: map[string]bool{},
		names:           map[string]string{},
		ghostNames:      map[*FnDecl]map[*string]bool{},
	}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		g.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		g.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		g.ifaces[id.Name] = true
		g.ifaceDecls[id.Name] = id
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		g.funcs[fn.Name] = fn
	}
	for _, cd := range f.Consts {
		g.consts[cd.Name] = cd
		if cv, ok, _ := evalConstExpr(cd.Init, g.constVals, cd.Iota, true); ok {
			g.constVals[cd.Name] = cv
		}
	}

	// Determine selected functions (transitive closure if OnlyFns is specified).
	keepFns := map[string]bool{}
	keepStructs := map[string]bool{}
	keepEnums := map[string]bool{}
	keepConsts := map[string]bool{}
	var queue []string
	keepFn := func(name string) {
		if !keepFns[name] {
			keepFns[name] = true
			queue = append(queue, name)
		}
	}
	for name := range opts.OnlyFns {
		if g.funcs[name] != nil {
			keepFn(name)
		}
	}
	if len(opts.OnlyFns) == 0 {
		for _, fn := range f.Funcs {
			if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 || g.isGhostFn(fn.Name) {
				continue
			}
			if fn.Name == "main" && (noMain != "" || opts.ForVerify && len(fn.Contracts) == 0) {
				continue
			}
			keepFn(fn.Name)
		}
		for _, sd := range f.Structs {
			if !sd.Imported && len(sd.TypeParams) == 0 {
				keepStructs[sd.Name] = true
			}
		}
		for _, ed := range f.Enums {
			if !ed.Imported && len(ed.TypeParams) == 0 {
				keepEnums[ed.Name] = true
			}
		}
		for _, cd := range f.Consts {
			if !cd.Imported {
				keepConsts[cd.Name] = true
			}
		}
		for _, id := range f.Interfaces {
			if !id.Imported {
				g.keepIfaces[id.Name] = true
			}
		}
	}
	// Follow every reference until nothing new turns up.
	kept := func() int {
		return len(keepFns) + len(keepStructs) + len(keepEnums) + len(keepConsts) + len(g.keepIfaces)
	}
	for before := -1; before != kept() || len(queue) > 0; {
		before = kept()
		for len(queue) > 0 {
			fn := g.funcs[queue[0]]
			queue = queue[1:]
			g.ghost = g.ghostNamesOf(fn)
			for i, p := range fn.Params {
				if !g.isGhostParam(fn, i) {
					g.markTypeRef(p.Type, keepStructs, keepEnums)
				}
			}
			g.markTypeRef(fn.RetType, keepStructs, keepEnums)
			for _, rt := range fn.RetTypes {
				g.markTypeRef(rt, keepStructs, keepEnums)
			}
			for _, ct := range fn.Contracts {
				if g.usesGhost(ct.Expr) {
					continue
				}
				g.collectRefsExpr(ct.Expr, keepFns, keepStructs, keepEnums, keepConsts, &queue)
			}
			g.collectRefsStmts(fn.Body, keepFns, keepStructs, keepEnums, keepConsts, &queue)
			g.ghost = nil
		}
		for _, sd := range f.Structs {
			if !keepStructs[sd.Name] {
				continue
			}
			for _, fld := range sd.Fields {
				g.markTypeRef(fld.Type, keepStructs, keepEnums)
			}
			for _, inv := range sd.Invariants {
				if g.usesGhost(inv.Expr) {
					continue
				}
				g.collectRefsExpr(inv.Expr, keepFns, keepStructs, keepEnums, keepConsts, &queue)
			}
		}
		for _, ed := range f.Enums {
			for _, v := range ed.Variants {
				if keepEnums[ed.Name] && v.HasType {
					g.markTypeRef(v.Type, keepStructs, keepEnums)
				}
			}
		}
		for _, id := range f.Interfaces {
			if !g.keepIfaces[id.Name] {
				continue
			}
			for _, m := range id.Methods {
				for _, t := range append([]TypeRef{m.RetType}, m.RetTypes...) {
					g.markTypeRef(t, keepStructs, keepEnums)
				}
				for _, p := range m.Params {
					g.markTypeRef(p.Type, keepStructs, keepEnums)
				}
				// Only the interface names the methods a value is called through.
				for sn := range keepStructs {
					for _, recv := range []string{sn, "Ref_" + sn} {
						if fn := g.funcs[recv+"."+m.Name]; fn != nil && fn.Imported {
							keepFn(fn.Name)
						}
					}
				}
			}
		}
	}
	// A prover reads one package; only a complete output holds the imported code too.
	skip := func(imported bool) bool { return imported && !opts.Complete }

	var buf bytes.Buffer
	pkg := f.Package
	if pkg == "" {
		pkg = "main"
	}
	fmt.Fprintf(&buf, "package %s\n\n", pkg)

	// Emit selected package constants.
	var emittedConsts []*ConstDecl
	for _, cd := range f.Consts {
		if skip(cd.Imported) || !keepConsts[cd.Name] {
			continue
		}
		emittedConsts = append(emittedConsts, cd)
	}
	if len(emittedConsts) > 0 {
		buf.WriteString("const (\n")
		for _, cd := range emittedConsts {
			declTy := ""
			if cd.Type != nil {
				declTy = g.gnoType(*cd.Type, false)
			}
			if il, ok := cd.Init.(*IntLitExpr); ok && il.Unsigned {
				ty := declTy
				if ty == "" {
					ty = "uint64"
				}
				fmt.Fprintf(&buf, "\t%s %s = %d\n", g.gnoName(cd.Name), ty, il.UVal)
				continue
			}
			if cv, ok := g.constVals[cd.Name]; ok {
				switch cv.Kind {
				case ckInt:
					ty := declTy
					if ty == "" {
						ty = "int64"
					}
					fmt.Fprintf(&buf, "\t%s %s = %d\n", g.gnoName(cd.Name), ty, cv.IVal)
				case ckBool:
					fmt.Fprintf(&buf, "\t%s bool = %t\n", g.gnoName(cd.Name), cv.BVal)
				case ckStr:
					fmt.Fprintf(&buf, "\t%s string = %q\n", g.gnoName(cd.Name), cv.SVal)
				case ckFloat:
					ty := declTy
					if ty == "" {
						ty = "float64"
					}
					fmt.Fprintf(&buf, "\t%s %s = %s\n", g.gnoName(cd.Name), ty, cv.FText)
				}
			} else if cd.Init != nil {
				ty := declTy
				if ty == "" {
					ty = "int64"
				}
				fmt.Fprintf(&buf, "\t%s %s = %s\n", g.gnoName(cd.Name), ty, g.expr(cd.Init))
			}
		}
		buf.WriteString(")\n\n")
	}

	// Emit selected enums (unit-only -> int64 enum + constants; payload -> tagged struct).
	for _, ed := range f.Enums {
		if skip(ed.Imported) || len(ed.TypeParams) > 0 || !keepEnums[ed.Name] {
			continue
		}
		if g.enumHasPayload(ed) {
			fmt.Fprintf(&buf, "const (\n")
			for i, v := range ed.Variants {
				fmt.Fprintf(&buf, "\t%s_tag_%s int64 = %d\n", ed.Name, v.Name, i)
			}
			buf.WriteString(")\n\n")
			fmt.Fprintf(&buf, "type %s struct {\n\ttag int64\n", ed.Name)
			for _, v := range ed.Variants {
				if v.HasType {
					fmt.Fprintf(&buf, "\tp_%s %s\n", v.Name, g.gnoType(v.Type, false))
				}
			}
			buf.WriteString("}\n\n")
		} else {
			fmt.Fprintf(&buf, "type %s int64\n\nconst (\n", ed.Name)
			for i, v := range ed.Variants {
				fmt.Fprintf(&buf, "\t%s_%s %s = %d\n", ed.Name, v.Name, ed.Name, i)
			}
			buf.WriteString(")\n\n")
		}
	}

	// Emit selected structs (with native struct-level type invariants).
	for _, sd := range f.Structs {
		if skip(sd.Imported) || len(sd.TypeParams) > 0 || !keepStructs[sd.Name] {
			continue
		}
		for _, inv := range sd.Invariants {
			if g.leftOut(&buf, "", "invariant", inv.Expr, inv.Span) {
				continue
			}
			g.inSpec = true
			invStr := g.expr(inv.Expr)
			g.inSpec = false
			g.markLine(&buf, "hdr", sd.File, inv.Span, "struct_inv", sd.Name)
			fmt.Fprintf(&buf, "// @ invariant %s(%s): %s\n", sd.Name, inv.Binder, invStr)
		}
		g.markLine(&buf, "hdr", sd.File, sd.Span, "struct", sd.Name)
		fmt.Fprintf(&buf, "type %s struct {\n", sd.Name)
		for _, fld := range sd.Fields {
			fmt.Fprintf(&buf, "\t%s %s\n", fld.Name, g.gnoType(fld.Type, false))
		}
		buf.WriteString("}\n\n")
	}

	// Emit interfaces when doing full-file emission.
	if len(opts.OnlyFns) == 0 {
		for _, id := range f.Interfaces {
			if skip(id.Imported) || !g.keepIfaces[id.Name] {
				continue
			}
			fmt.Fprintf(&buf, "type %s interface {\n", id.Name)
			for _, m := range id.Methods {
				var ps []string
				for _, p := range m.Params {
					ps = append(ps, fmt.Sprintf("%s %s", p.Name, g.gnoType(p.Type, true)))
				}
				rt := g.gnoType(m.RetType, false)
				if len(m.RetTypes) > 1 {
					var rts []string
					for _, r := range m.RetTypes {
						rts = append(rts, g.gnoType(r, false))
					}
					rt = "(" + strings.Join(rts, ", ") + ")"
				}
				if rt != "" {
					fmt.Fprintf(&buf, "\t%s(%s) %s\n", m.Name, strings.Join(ps, ", "), rt)
				} else {
					fmt.Fprintf(&buf, "\t%s(%s)\n", m.Name, strings.Join(ps, ", "))
				}
			}
			buf.WriteString("}\n\n")
		}
	}

	// Emit selected functions in deterministic declaration order into a separate buffer
	// so any on-demand verified map helpers can be emitted ahead of them cleanly.
	var fnBuf bytes.Buffer
	if noMain != "" {
		fmt.Fprintf(&fnBuf, "// main is left out: Gno has no %s.\n\n", noMain)
	}
	for _, fn := range f.Funcs {
		if skip(fn.Imported) || fn.ExternABI != "" || len(fn.TypeParams) > 0 || !keepFns[fn.Name] {
			continue
		}
		g.emitFn(&fnBuf, fn)
	}
	g.emitRuleHelpers(&buf)
	if g.err != nil {
		return nil, g.missing, g.err
	}
	// Emit verified `_aion_map_has_*` helpers for any `map_has(...)` calls encountered.
	for _, kind := range sortedFnNames(g.needMapHas) {
		kTy, vTy := gnoMapKeyValTypes(kind)
		hName := gnoMapHasName(kind)
		fmt.Fprintf(&buf, "// @ nopanic\n")
		fmt.Fprintf(&buf, "// @ preserves reads(m)\n")
		fmt.Fprintf(&buf, "// @ ensures result == has(m, k)\n")
		fmt.Fprintf(&buf, "func %s(m map[%s]%s, k %s) bool {\n", hName, kTy, vTy, kTy)
		fmt.Fprintf(&buf, "\t_, ok := m[k]\n\treturn ok\n}\n\n")
	}
	getNames := make([]string, 0, len(g.needMapGet))
	for name := range g.needMapGet {
		getNames = append(getNames, name)
	}
	sort.Strings(getNames)
	for _, hName := range getNames {
		kv := g.needMapGet[hName]
		fmt.Fprintf(&buf, "func %s(m map[%s]%s, k %s) %s {\n", hName, kv[0], kv[1], kv[0], kv[1])
		fmt.Fprintf(&buf, "\tv, ok := m[k]\n\tif !ok {\n\t\tpanic(%q)\n\t}\n\treturn v\n}\n\n", checkKindMsg(CheckMapGetMissing))
	}
	g.emitRuntimeHelpers(&buf)
	g.emitBuiltinHelpers(&buf)
	if g.needBuiltins["sha256_hex"] {
		clause := fmt.Sprintf("package %s\n\n", pkg)
		rest := strings.TrimPrefix(buf.String(), clause)
		buf.Reset()
		buf.WriteString(clause + "import (\n\t\"crypto/sha256\"\n\t\"encoding/hex\"\n)\n\n" + rest)
	}
	hdrSrc := buf.String()
	fnSrc := fnBuf.String()
	buf.Write(fnBuf.Bytes())

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return &GnoEmitResult{Source: buf.String()}, "", fmt.Errorf("emit-gno formatting failed: %v\n%s", err, buf.String())
	}
	fmtStr := string(formatted)
	sm := alignSourceMapAfterGofmt(hdrSrc, fnSrc, fmtStr, g.rawLocs)
	return &GnoEmitResult{Source: fmtStr, SourceMap: sm}, "", nil
}

type gnogen struct {
	file            *File
	meaning         *Meaning
	rootFile        string
	structs         map[string]*StructDecl
	enums           map[string]*EnumDecl
	funcs           map[string]*FnDecl
	consts          map[string]*ConstDecl
	constVals       map[string]constVal
	opts            GnoEmitOptions
	ptrParams       map[string]bool
	mutSliceParams  map[string]bool
	varTypes        map[string]TypeRef
	curFn           *FnDecl
	fnRules         *fnRules        // nil outside a function body
	needRules       map[string]bool // "<kind> <type>" helpers to write
	curFramePerms   []string        // parameter ownership/readability clauses carried into loop invariants
	curEnsures      []*CheckNode
	oldBindings     map[*CallExpr]string
	rtResultName    string
	rtRetNames      []string
	tmpSeq          int
	breakLabels     []string // one per enclosing loop or switch; "" when a plain `break` leaves it
	loopStack       []*WhileStmt
	inSpec          bool
	inEnsures       bool
	needMapHas      map[string]bool
	needMapGet      map[string][2]string
	ifaces          map[string]bool
	ifaceDecls      map[string]*InterfaceDecl
	keepIfaces      map[string]bool
	read            map[*string]bool  // declarations of the current function that are read
	varMapTypes     map[string]string // var/field -> "str:i64", "str:str", "i64:i64", etc.
	quantSubst      map[string]string // quantifier element binder -> `view(s)[k]`
	needHelpers     map[string]bool
	needSliceClone  map[string]TypeRef
	needMapClone    map[string][2]TypeRef
	needMapAt       map[string][2]TypeRef // see mapPlace
	needMapFill     map[string][2]TypeRef
	mutMapParams    map[string]bool
	needStructClone map[string]bool
	needNewStruct   map[string]bool
	needSubslice    map[string]TypeRef
	needDeref       map[string]string // helper tag -> Go pointer type, see deref
	needIfaceNonNil map[string]bool
	names           map[string]string // see gnoName
	ghostNames      map[*FnDecl]map[*string]bool
	ghost           map[*string]bool // ghostNamesOf the current function
	needCallDepth   bool
	needMakeLen     bool
	needWide        bool
	needStrSlice    bool
	needBuiltins    map[string]bool
	needMapKeys     map[string][2]TypeRef
	rawLocs         []rawGnoLocEntry
	err             error
	missing         string // the first thing used that Gno lacks
}

func (g *gnogen) failf(format string, args ...any) {
	if g.err == nil {
		g.err = errors.New(messageText(fmt.Sprintf("emit-gno: "+format, args...)))
	}
}

// lacks reports the use of a built-in or a C function.
func (g *gnogen) lacks(what string) {
	if g.missing == "" {
		g.missing = what
	}
	g.failf("%s has no Gno equivalent", what)
}

func (g *gnogen) markLine(buf *bytes.Buffer, section, file string, sp Span, kind, fnName string) {
	if sp.Line <= 0 {
		return
	}
	if file == "" {
		file = g.rootFile
	}
	col := sp.Col
	if col <= 0 {
		col = 1
	}
	rawLine := bytes.Count(buf.Bytes(), []byte{'\n'}) + 1
	g.rawLocs = append(g.rawLocs, rawGnoLocEntry{
		section: section,
		rawLine: rawLine,
		loc: AionSourceLoc{
			File:   file,
			Line:   sp.Line,
			Col:    col,
			EndCol: sp.EndCol,
			Kind:   kind,
			Func:   fnName,
		},
	})
}

func (g *gnogen) enumHasPayload(ed *EnumDecl) bool {
	for _, v := range ed.Variants {
		if v.HasType {
			return true
		}
	}
	return false
}

func gnoMapKeyValTypes(dtype string) (string, string) {
	parts := strings.SplitN(dtype, ":", 2)
	if len(parts) != 2 {
		return "string", "int64"
	}
	var conv func(s string) string
	conv = func(s string) string {
		if strings.HasPrefix(s, "Ref:") {
			return "*" + conv(strings.TrimPrefix(s, "Ref:"))
		}
		if strings.HasPrefix(s, "ref:") {
			return "*" + conv(strings.TrimPrefix(s, "ref:"))
		}
		if strings.HasPrefix(s, "Slice:") {
			return "[]" + conv(strings.TrimPrefix(s, "Slice:"))
		}
		if strings.HasPrefix(s, "slice:") {
			return "[]" + conv(strings.TrimPrefix(s, "slice:"))
		}
		switch s {
		case "str":
			return "string"
		case "i64":
			return "int64"
		case "i32":
			return "int32"
		case "i16":
			return "int16"
		case "i8":
			return "int8"
		case "u64":
			return "uint64"
		case "u32":
			return "uint32"
		case "u16":
			return "uint16"
		case "u8":
			return "byte"
		case "f32":
			return "float32"
		case "f64":
			return "float64"
		case "bool":
			return "bool"
		default:
			return s
		}
	}
	return conv(parts[0]), conv(parts[1])
}

// gnoMapHasName turns a map kind ("str:Ref:Pkg", "str:[]int64") into a Go identifier.
func gnoMapHasName(kind string) string {
	return "_aion_map_has_" + strings.NewReplacer(":", "_", "[]", "Slice_", "[", "_", "]", "_", "*", "Ref_", ".", "_").Replace(kind)
}

func gnoMapGetName(kind string) string {
	return "_aion_map_get_" + strings.NewReplacer(":", "_", "[]", "Slice_", "[", "_", "]", "_", "*", "Ref_", ".", "_").Replace(kind)
}

// gnoName is `f_in_pkg` for the function or constant `pkg.f`, as for types. Where imported code is
// left out, its names stay as they are, so they can never mean something of the program.
func (g *gnogen) gnoName(name string) string {
	if !g.opts.Complete || !strings.Contains(name, ".") {
		return name
	}
	if out, ok := g.names[name]; ok {
		return out
	}
	long := longTypeName(name)
	out := long
	for n := 2; g.nameTaken(out); n++ {
		out = long + strconv.Itoa(n)
	}
	g.names[name] = out
	return out
}

func (g *gnogen) nameTaken(name string) bool {
	for _, used := range g.names {
		if used == name {
			return true
		}
	}
	return g.funcs[name] != nil || g.consts[name] != nil || g.structs[name] != nil || g.enums[name] != nil || g.ifaces[name]
}

func (g *gnogen) markTypeRef(t TypeRef, keepStructs, keepEnums map[string]bool) {
	if g.ifaces[t.Name] {
		g.keepIfaces[t.Name] = true
	}
	if _, ok := g.structs[t.Name]; ok {
		keepStructs[t.Name] = true
	}
	if _, ok := g.enums[t.Name]; ok {
		keepEnums[t.Name] = true
	}
	if t.Name == "Ref" || t.Name == "Slice" {
		dt := strings.TrimPrefix(t.DType, "Ref:")
		if _, ok := g.structs[dt]; ok {
			keepStructs[dt] = true
		}
		if _, ok := g.enums[dt]; ok {
			keepEnums[dt] = true
		}
	}
	for _, in := range t.Inner {
		if in != nil {
			g.markTypeRef(*in, keepStructs, keepEnums)
		}
	}
}

func (g *gnogen) collectRefsStmts(stmts []Stmt, keepFns, keepStructs, keepEnums, keepConsts map[string]bool, queue *[]string) {
	for _, st := range stmts {
		if g.isGhostStmt(st) {
			continue
		}
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Type != nil {
				g.markTypeRef(*s.Type, keepStructs, keepEnums)
			}
			g.collectRefsExpr(s.Init, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *MultiVarDeclStmt:
			g.collectRefsExpr(s.Init, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *MultiAssignStmt:
			g.collectRefsExpr(s.Init, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *AssignStmt:
			g.collectRefsExpr(s.Value, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *FieldAssignStmt:
			g.collectRefsExpr(s.Value, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *IndexAssignStmt:
			g.collectRefsExpr(s.Index, keepFns, keepStructs, keepEnums, keepConsts, queue)
			g.collectRefsExpr(s.Value, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *ReturnStmt:
			g.collectRefsExpr(s.Value, keepFns, keepStructs, keepEnums, keepConsts, queue)
			for _, v := range s.Values {
				g.collectRefsExpr(v, keepFns, keepStructs, keepEnums, keepConsts, queue)
			}
		case *IfStmt:
			g.collectRefsExpr(s.Cond, keepFns, keepStructs, keepEnums, keepConsts, queue)
			g.collectRefsStmts(s.Then, keepFns, keepStructs, keepEnums, keepConsts, queue)
			g.collectRefsStmts(s.Else, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *WhileStmt:
			g.collectRefsExpr(s.Cond, keepFns, keepStructs, keepEnums, keepConsts, queue)
			for _, ct := range append(s.Invariants[:len(s.Invariants):len(s.Invariants)], s.Decreases...) {
				if !g.usesGhost(ct.Expr) {
					g.collectRefsExpr(ct.Expr, keepFns, keepStructs, keepEnums, keepConsts, queue)
				}
			}
			g.collectRefsStmts(s.Body, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *SwitchStmt:
			g.collectRefsExpr(s.Expr, keepFns, keepStructs, keepEnums, keepConsts, queue)
			for _, c := range s.Cases {
				for _, v := range c.Values {
					g.collectRefsExpr(v, keepFns, keepStructs, keepEnums, keepConsts, queue)
				}
				g.collectRefsStmts(c.Body, keepFns, keepStructs, keepEnums, keepConsts, queue)
			}
		case *MatchStmt:
			g.collectRefsExpr(s.Expr, keepFns, keepStructs, keepEnums, keepConsts, queue)
			for _, arm := range s.Arms {
				if arm.EnumName != "" {
					if _, ok := g.enums[arm.EnumName]; ok {
						keepEnums[arm.EnumName] = true
					}
				}
				g.collectRefsStmts(arm.Body, keepFns, keepStructs, keepEnums, keepConsts, queue)
			}
		case *RegionStmt:
			g.collectRefsStmts(s.Body, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *WithStmt:
			g.collectRefsExpr(s.Target, keepFns, keepStructs, keepEnums, keepConsts, queue)
			g.collectRefsStmts(s.Body, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *DeferStmt:
			g.collectRefsStmts([]Stmt{s.Stmt}, keepFns, keepStructs, keepEnums, keepConsts, queue)
		case *ExprStmt:
			if cx, ok := s.Expr.(*CallExpr); ok && cx.Callee == "proof_assert" && g.usesGhost(cx) {
				continue
			}
			g.collectRefsExpr(s.Expr, keepFns, keepStructs, keepEnums, keepConsts, queue)
		}
	}
}

func (g *gnogen) collectRefsExpr(e Expr, keepFns, keepStructs, keepEnums, keepConsts map[string]bool, queue *[]string) {
	if e == nil {
		return
	}
	switch ex := e.(type) {
	case *IdentExpr:
		if _, ok := g.consts[ex.Name]; ok {
			keepConsts[ex.Name] = true
		}
		if _, ok := g.enums[ex.Name]; ok {
			keepEnums[ex.Name] = true
		}
	case *UnaryExpr:
		g.collectRefsExpr(ex.X, keepFns, keepStructs, keepEnums, keepConsts, queue)
	case *BinaryExpr:
		g.collectRefsExpr(ex.Left, keepFns, keepStructs, keepEnums, keepConsts, queue)
		g.collectRefsExpr(ex.Right, keepFns, keepStructs, keepEnums, keepConsts, queue)
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if _, isE := g.enums[id.Name]; isE {
				keepEnums[id.Name] = true
			}
		}
		g.collectRefsExpr(ex.X, keepFns, keepStructs, keepEnums, keepConsts, queue)
	case *IndexExpr:
		g.collectRefsExpr(ex.BaseExpr, keepFns, keepStructs, keepEnums, keepConsts, queue)
		g.collectRefsExpr(ex.Index, keepFns, keepStructs, keepEnums, keepConsts, queue)
	case *SliceExpr:
		g.collectRefsExpr(ex.Lo, keepFns, keepStructs, keepEnums, keepConsts, queue)
		g.collectRefsExpr(ex.Hi, keepFns, keepStructs, keepEnums, keepConsts, queue)
	case *StructLitExpr:
		if _, ok := g.structs[ex.TypeName]; ok {
			keepStructs[ex.TypeName] = true
		}
		for _, fld := range ex.Fields {
			g.collectRefsExpr(fld.Value, keepFns, keepStructs, keepEnums, keepConsts, queue)
		}
	case *QuantExpr:
		if ex.VarType != nil {
			g.markTypeRef(*ex.VarType, keepStructs, keepEnums)
		}
		g.collectRefsExpr(ex.Collection, keepFns, keepStructs, keepEnums, keepConsts, queue)
		g.collectRefsExpr(ex.Where, keepFns, keepStructs, keepEnums, keepConsts, queue)
		g.collectRefsExpr(ex.Body, keepFns, keepStructs, keepEnums, keepConsts, queue)
	case *CallExpr:
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			if _, isE := g.enums[ex.Callee[:dot]]; isE {
				keepEnums[ex.Callee[:dot]] = true
			}
		}
		if _, ok := g.funcs[ex.Callee]; ok && !keepFns[ex.Callee] {
			keepFns[ex.Callee] = true
			*queue = append(*queue, ex.Callee)
		}
		if ex.MakeType != nil {
			g.markTypeRef(*ex.MakeType, keepStructs, keepEnums)
		}
		for i, a := range ex.Args {
			if g.isGhostParam(g.funcs[ex.Callee], i) {
				continue
			}
			g.collectRefsExpr(a.Expr, keepFns, keepStructs, keepEnums, keepConsts, queue)
		}
	}
}

func (g *gnogen) gnoType(t TypeRef, asParam bool) string {
	switch t.Name {
	case "", "void":
		return ""
	case "i64":
		return "int64"
	case "i32":
		return "int32"
	case "i16":
		return "int16"
	case "i8":
		return "int8"
	case "u64":
		return "uint64"
	case "u32":
		return "uint32"
	case "u16":
		return "uint16"
	case "u8":
		return "byte"
	case "f32":
		return "float32"
	case "f64":
		return "float64"
	case "bool":
		return "bool"
	case "str":
		return "string"
	case "Ref":
		return "*" + t.DType
	case "Array":
		var elem TypeRef
		if len(t.Inner) == 1 && t.Inner[0] != nil {
			elem = *t.Inner[0]
		} else if _, ek, ok := arrayDTypeParts(t.DType); ok {
			elem = parseContainerElemKey(ek, t.Span)
		}
		return fmt.Sprintf("[%d]%s", g.gnoArrayLen(t), g.gnoType(elem, false))
	case "Slice":
		if len(t.Inner) == 1 && t.Inner[0] != nil {
			return "[]" + g.gnoType(*t.Inner[0], false)
		}
		switch t.DType {
		case "u8":
			return "[]byte"
		case "u16":
			return "[]uint16"
		case "u32":
			return "[]uint32"
		case "u64":
			return "[]uint64"
		case "i8":
			return "[]int8"
		case "i16":
			return "[]int16"
		case "i32":
			return "[]int32"
		case "i64":
			return "[]int64"
		case "f32":
			return "[]float32"
		case "f64":
			return "[]float64"
		case "bool":
			return "[]bool"
		case "str":
			return "[]string"
		default:
			if strings.HasPrefix(t.DType, "Ref:") {
				return "[]*" + strings.TrimPrefix(t.DType, "Ref:")
			}
			return "[]" + t.DType
		}
	case "Map":
		kTy, vTy := gnoMapKeyValTypes(t.DType)
		if len(t.Inner) == 2 && t.Inner[0] != nil && t.Inner[1] != nil {
			kTy = g.gnoType(*t.Inner[0], false)
			vTy = g.gnoType(*t.Inner[1], false)
		}
		return fmt.Sprintf("map[%s]%s", kTy, vTy)
	case "Chan", "Mutex":
		g.failf("concurrency handle type %s[%s] is unsupported in Gno lowering (use --viper / emit-vpr)", t.Name, t.DType)
		return t.Name
	case weakCell:
		g.failf("Weak[T] is unsupported in Gno lowering (native C target only)")
		return "Weak"
	case "IdMap":
		g.failf("IdMap is unsupported in Gno lowering (native C target only)")
		return t.Name
	case "Func":
		g.failf("function/closure type is unsupported in Gno lowering (use --viper / emit-vpr)")
		return "func()"
	}
	if _, ok := g.structs[t.Name]; ok && asParam {
		return "*" + t.Name
	}
	return t.Name
}

func (g *gnogen) gnoParamType(p Param) string {
	if !g.opts.ForVerify && p.Type.Name == "Slice" && p.Mode == ModeMut {
		return "*" + g.gnoType(p.Type, false)
	}
	return g.gnoType(p.Type, true)
}

func (g *gnogen) structDeclForParam(t TypeRef) (*StructDecl, bool) {
	if sd, ok := g.structs[t.Name]; ok {
		return sd, true
	}
	if t.Name == "Ref" {
		if sd, ok := g.structs[t.DType]; ok {
			return sd, true
		}
	}
	return nil, false
}

func (g *gnogen) emitFn(buf *bytes.Buffer, fn *FnDecl) {
	g.curFn = fn
	g.ghost = g.ghostNamesOf(fn)
	defer func() { g.ghost = nil }()
	g.fnRules = rulesOf(g.file).Of(fn)
	g.curFramePerms = nil
	g.varMapTypes = map[string]string{}
	g.varTypes = map[string]TypeRef{}
	g.ptrParams = map[string]bool{}
	g.mutSliceParams = map[string]bool{}
	g.mutMapParams = map[string]bool{}
	g.curEnsures = nil
	g.oldBindings = nil
	g.rtResultName = ""
	g.rtRetNames = nil
	g.read = g.readNames(fn.Body)
	if fn.Attr == "pure" {
		buf.WriteString("// @ pure\n")
	}

	// Track parameter types so `map_has`, arithmetic, CoW cloning, and coercions know exact types.
	for _, p := range fn.Params {
		g.varTypes[p.Name] = p.Type
		if p.Type.Name == "Map" {
			dt := g.mapDType(p.Type)
			g.varMapTypes[p.Name] = dt
		} else if sd, ok := g.structDeclForParam(p.Type); ok {
			for _, fld := range sd.Fields {
				if fld.Type.Name == "Map" {
					g.varMapTypes[p.Name+"."+fld.Name] = g.mapDType(fld.Type)
				}
			}
		}
	}

	// Check which slice parameters are quantified (`forall ... in s`) in contracts or loop invariants,
	// because gnoprove auto-adds `1/4` element permission for `view(s)` quantifiers.
	quantSlicesInEnsures := map[string]bool{}
	quantSlicesInLoops := map[string]bool{}
	var scanQuantExpr func(e Expr, dst map[string]bool)
	scanQuantExpr = func(e Expr, dst map[string]bool) {
		if e == nil || g.usesGhost(e) {
			return
		}
		switch x := e.(type) {
		case *QuantExpr:
			if x.Collection != nil {
				if id, ok := x.Collection.(*IdentExpr); ok {
					dst[id.Name] = true
				}
			}
			scanQuantExpr(x.Where, dst)
			scanQuantExpr(x.Body, dst)
		case *BinaryExpr:
			scanQuantExpr(x.Left, dst)
			scanQuantExpr(x.Right, dst)
		case *UnaryExpr:
			scanQuantExpr(x.X, dst)
		}
	}
	var scanQuantStmts func(stmts []Stmt)
	scanQuantStmts = func(stmts []Stmt) {
		for _, st := range stmts {
			switch s := st.(type) {
			case *WhileStmt:
				for _, inv := range s.Invariants {
					scanQuantExpr(inv.Expr, quantSlicesInLoops)
				}
				scanQuantStmts(s.Body)
			case *IfStmt:
				scanQuantStmts(s.Then)
				scanQuantStmts(s.Else)
			}
		}
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "ensures" {
			scanQuantExpr(ct.Expr, quantSlicesInEnsures)
		}
	}
	scanQuantStmts(fn.Body)

	// Ownership/readability predicates derived automatically from Aion borrow modes.
	isExportedFn := len(fn.Name) > 0 && fn.Name[0] >= 'A' && fn.Name[0] <= 'Z'
	for i, p := range fn.Params {
		if g.isGhostParam(fn, i) {
			continue
		}
		if sd, ok := g.structDeclForParam(p.Type); ok && len(sd.Fields) > 0 {
			// For exported entries receiving a struct with a type invariant, gnoprove already
			// attaches field permissions from the type invariant; emitting `owns` again would double-grant.
			if isExportedFn && len(sd.Invariants) > 0 {
				fmt.Fprintf(buf, "// @ requires %s != nil\n", p.Name)
				continue
			}
			pred := "reads"
			if p.Mode == ModeMut {
				pred = "owns"
			}
			var clauses []string
			clauses = append(clauses, fmt.Sprintf("%s != nil", p.Name))
			for _, fld := range sd.Fields {
				clauses = append(clauses, fmt.Sprintf("%s(%s.%s)", pred, p.Name, fld.Name))
			}
			perm := strings.Join(clauses, " && ")
			g.curFramePerms = append(g.curFramePerms, perm)
			fmt.Fprintf(buf, "// @ preserves %s\n", perm)
		} else if p.Type.Name == "Slice" {
			if p.Mode == ModeMut {
				perm := fmt.Sprintf("ownsAll(%s)", p.Name)
				g.curFramePerms = append(g.curFramePerms, fmt.Sprintf("%s && len(%s) <= cap(%s)", perm, p.Name, p.Name))
				fmt.Fprintf(buf, "// @ preserves %s\n", perm)
			} else if quantSlicesInEnsures[p.Name] || quantSlicesInLoops[p.Name] {
				// Read-only slice quantified via `view(s)`:
				// Give 3/4 element permission on entry and preserve 1/2 on exit (leaving 1/4 for view(s) in ensures),
				// and carry header-only `reads(s)` in loop invariants (since the forall invariant carries 1/4 elements).
				fmt.Fprintf(buf, "// @ requires reads(%s) && readsAll(%s, 1/4)\n", p.Name, p.Name)
				fmt.Fprintf(buf, "// @ ensures reads(%s)\n", p.Name)
				if quantSlicesInLoops[p.Name] {
					g.curFramePerms = append(g.curFramePerms, fmt.Sprintf("reads(%s) && len(%s) <= cap(%s)", p.Name, p.Name, p.Name))
				} else {
					g.curFramePerms = append(g.curFramePerms, fmt.Sprintf("readsAll(%s, 1/4) && len(%s) <= cap(%s)", p.Name, p.Name, p.Name))
				}
			} else {
				perm := fmt.Sprintf("readsAll(%s)", p.Name)
				g.curFramePerms = append(g.curFramePerms, fmt.Sprintf("%s && len(%s) <= cap(%s)", perm, p.Name, p.Name))
				fmt.Fprintf(buf, "// @ preserves %s\n", perm)
			}
		} else if p.Type.Name == "Map" {
			pred := "reads"
			if p.Mode == ModeMut {
				pred = "owns"
			}
			perm := fmt.Sprintf("%s(%s)", pred, p.Name)
			g.curFramePerms = append(g.curFramePerms, perm)
			fmt.Fprintf(buf, "// @ preserves %s\n", perm)
		} else if p.Mode == ModeMut {
			g.failf("function %q parameter %q (%s): mut scalar/value parameter writeback is unsupported in Gno lowering (use --viper / emit-vpr)", fn.Name, p.Name, p.Type.Name)
		}
	}

	fnFile := fn.File
	if fnFile == "" {
		fnFile = g.rootFile
	}
	for _, ct := range fn.Contracts {
		if g.leftOut(buf, "", ct.Kind, ct.Expr, ct.Span) {
			continue
		}
		switch ct.Kind {
		case "nopanic":
			g.markLine(buf, "fn", fnFile, ct.Span, "nopanic", fn.Name)
			buf.WriteString("// @ nopanic\n")
		case "nopanic_if":
			g.inSpec = true
			exprStr := g.expr(ct.Expr)
			g.inSpec = false
			g.markLine(buf, "fn", fnFile, ct.Span, "nopanic_if", fn.Name)
			fmt.Fprintf(buf, "// @ nopanic if %s\n", exprStr)
		case "requires", "ensures", "preserves", "decreases":
			g.inSpec = true
			g.inEnsures = ct.Kind == "ensures"
			exprStr := g.expr(ct.Expr)
			g.inSpec = false
			g.inEnsures = false
			g.markLine(buf, "fn", fnFile, ct.Span, ct.Kind, fn.Name)
			fmt.Fprintf(buf, "// @ %s %s\n", ct.Kind, exprStr)
		}
	}

	var params []string
	startIdx := 0
	recvStr := ""
	fnName := fn.Name
	if fn.Recv == nil {
		fnName = g.gnoName(fn.Name)
	}
	if fn.Recv != nil && len(fn.Params) > 0 {
		r := fn.Params[0]
		if _, ok := g.structDeclForParam(r.Type); ok {
			g.ptrParams[r.Name] = true
		}
		recvStr = fmt.Sprintf("(%s %s) ", r.Name, g.gnoType(r.Type, true))
		if dot := strings.LastIndex(fn.Name, "."); dot >= 0 {
			fnName = fn.Name[dot+1:]
		}
		startIdx = 1
	}
	for i, p := range fn.Params[startIdx:] {
		if g.isGhostParam(fn, startIdx+i) {
			continue
		}
		if _, ok := g.structDeclForParam(p.Type); ok {
			g.ptrParams[p.Name] = true
		}
		if !g.opts.ForVerify && p.Type.Name == "Slice" && p.Mode == ModeMut {
			g.mutSliceParams[p.Name] = true
		}
		if p.Type.Name == "Map" && p.Mode == ModeMut {
			g.mutMapParams[p.Name] = true
		}
		params = append(params, fmt.Sprintf("%s %s", p.Name, g.gnoParamType(p)))
	}
	ret := g.gnoType(fn.RetType, false)
	if len(fn.RetTypes) > 1 {
		var rts []string
		for _, rt := range fn.RetTypes {
			rts = append(rts, g.gnoType(rt, false))
		}
		ret = "(" + strings.Join(rts, ", ") + ")"
	}
	g.markLine(buf, "fn", fnFile, fn.Span, "fn", fn.Name)
	if ret != "" {
		fmt.Fprintf(buf, "func %s%s(%s) %s {\n", recvStr, fnName, strings.Join(params, ", "), ret)
	} else {
		fmt.Fprintf(buf, "func %s%s(%s) {\n", recvStr, fnName, strings.Join(params, ", "))
	}

	// In standalone executable Gno mode (`!ForVerify`), read lowered FnMeaning:
	// emit call-depth guard, runtime `requires`, and snapshot `old(...)` for `ensures`.
	if !g.opts.ForVerify {
		fm := g.meaning.Fns[fn]
		if fm == nil {
			g.failf("internal: missing lowered FnMeaning for %q", fn.Name)
			return
		}
		if fm.CallDepthCheck != nil {
			g.needCallDepth = true
			buf.WriteString("\t_aion_enter_call()\n\tdefer _aion_exit_call()\n")
		}
		for _, chk := range fm.Requires {
			fmt.Fprintf(buf, "\tif !(%s) {\n\t\tpanic(%q)\n\t}\n", g.cond(chk.CondExpr), gnoPanicMsg(chk.Kind))
		}
		g.curEnsures = append(g.curEnsures, fm.Ensures...)
		if len(g.curEnsures) > 0 {
			g.oldBindings = map[*CallExpr]string{}
			for _, chk := range g.curEnsures {
				for _, oc := range g.collectOldCalls(chk.CondExpr) {
					g.tmpSeq++
					oldVar := fmt.Sprintf("_old_%d", g.tmpSeq)
					arg := oc.Args[0].Expr
					argTy := g.exprType(arg)
					fmt.Fprintf(buf, "\t%s := %s\n", oldVar, g.coerceExpr(arg, argTy))
					g.oldBindings[oc] = oldVar
				}
			}
		}
	}

	checks := g.exitRules(fn)
	after := len(checks) > 0 || len(g.curEnsures) > 0 && hasDefer(fn.Body) // a check comes after the defers
	if after {
		g.bodyThenRules(buf, fn, ret, checks)
	} else {
		g.block(buf, fn.Body, "\t")
		g.closePath(buf, fn.Body, ret, "\t")
	}
	if !after && !g.opts.ForVerify && len(g.curEnsures) > 0 && ret == "" {
		endsWithRet := false
		if len(fn.Body) > 0 {
			_, endsWithRet = fn.Body[len(fn.Body)-1].(*ReturnStmt)
		}
		if !endsWithRet {
			g.emitRuntimeEnsures(buf, "\t")
		}
	}
	buf.WriteString("}\n\n")
	g.curFn, g.fnRules = nil, nil
	g.curFramePerms = nil
	g.curEnsures = nil
	g.oldBindings = nil
	g.rtResultName = ""
	g.rtRetNames = nil
}

// keepUnread uses each declared name that is never read, which Go would refuse.
func (g *gnogen) keepUnread(buf *bytes.Buffer, ind string, names ...*string) {
	for _, n := range names {
		if *n != "_" && !g.read[n] {
			fmt.Fprintf(buf, "%s_ = %s\n", ind, *n)
		}
	}
}

// readNames is every declaration in the body that is read, outside code that only a prover sees.
func (g *gnogen) readNames(body []Stmt) map[*string]bool {
	read, proofOnly := map[*string]bool{}, map[Expr]bool{}
	hide := func(e Expr) { visitExpr(e, func(x Expr) { proofOnly[x] = true }, nil) }
	names := func(e Expr) {
		if proofOnly[e] {
			return
		}
		switch x := e.(type) {
		case *IdentExpr:
			read[&x.Name] = true
		case *IndexExpr:
			read[&x.Base] = true
		case *SliceExpr:
			read[&x.Base] = true
		case *CallExpr:
			read[&x.Callee] = true
			for i, a := range x.Args {
				if g.isGhostParam(g.funcs[x.Callee], i) {
					hide(a.Expr)
				}
			}
		}
	}
	visitStmts(body, names, func(st Stmt) {
		if g.isGhostStmt(st) {
			visitStmts([]Stmt{st}, func(e Expr) { proofOnly[e] = true }, nil)
			return
		}
		switch s := st.(type) {
		case *WhileStmt:
			for invIdx, c := range s.Invariants {
				if g.opts.ForVerify || g.meaning.InvSpecOnly[invKey{Stmt: s, Idx: invIdx}] {
					hide(c.Expr)
				}
			}
			for _, c := range s.Decreases {
				hide(c.Expr)
			}
		case *ExprStmt:
			if cx, ok := s.Expr.(*CallExpr); ok && cx.Callee == "proof_assert" && len(cx.Args) == 1 {
				hide(cx)
			}
		case *FieldAssignStmt:
			read[&s.Base] = true
		case *IndexAssignStmt:
			read[&s.Base] = true
		}
	})
	r := &nameResolver{scopes: []map[string]*localName{{}}}
	r.stmts(body)
	for _, local := range r.all {
		if slices.ContainsFunc(local.refs, func(use *string) bool { return read[use] }) {
			read[local.refs[0]] = true
		}
	}
	return read
}

// closePath ends a body whose last statement Go does not see as an end: a failed assert or `for true`.
func (g *gnogen) closePath(buf *bytes.Buffer, body []Stmt, ret, ind string) {
	if ret != "" && !goEnds(body) {
		fmt.Fprintf(buf, "%spanic(\"unreachable\")\n", ind)
	}
}

// goEnds reports whether Go accepts the body without a final return.
func goEnds(body []Stmt) bool {
	if len(body) == 0 {
		return false
	}
	switch s := body[len(body)-1].(type) {
	case *ReturnStmt:
		return true
	case *IfStmt:
		return goEnds(s.Then) && goEnds(s.Else)
	case *RegionStmt:
		return goEnds(s.Body)
	case *SwitchStmt:
		ends, hasDefault := true, false
		for _, c := range s.Cases {
			hasDefault = hasDefault || c.Default
			ends = ends && goEnds(c.Body) && !hasBreak(c.Body)
		}
		return ends && hasDefault
	case *MatchStmt:
		ends, hasDefault := true, false
		for _, arm := range s.Arms {
			hasDefault = hasDefault || arm.Wildcard
			ends = ends && goEnds(arm.Body)
		}
		return ends && hasDefault
	}
	return false
}

func (g *gnogen) emitRuntimeEnsures(buf *bytes.Buffer, ind string) {
	for _, chk := range g.curEnsures {
		fmt.Fprintf(buf, "%sif !(%s) {\n%s\tpanic(%q)\n%s}\n", ind, g.cond(chk.CondExpr), ind, gnoPanicMsg(chk.Kind), ind)
	}
}

// gnoHeader puts parentheses around e where Go needs them after `if`, `for` or `switch`:
// around a struct literal, whose `{` would start the body.
func gnoHeader(e string) string {
	if !strings.Contains(e, "{") {
		return e
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "", "package p\nfunc _() {\nif "+e+" {\n}\n}", 0); err != nil {
		return "(" + e + ")"
	}
	return e
}

func (g *gnogen) emitLoopInvChecks(buf *bytes.Buffer, s *WhileStmt, which int, ind string) {
	if g.opts.ForVerify {
		return
	}
	for invIdx, inv := range s.Invariants {
		k := invKey{Stmt: s, Idx: invIdx}
		if g.meaning.InvSpecOnly[k] {
			continue
		}
		pair, ok := g.meaning.InvLink[k]
		if !ok || pair[which] == nil {
			g.failf("internal: missing lowered loop invariant check")
			continue
		}
		chk := pair[which]
		fmt.Fprintf(buf, "%sif !(%s) {\n%s\tpanic(%q)\n%s}\n", ind, g.cond(inv.Expr), ind, gnoPanicMsg(chk.Kind, chk.Span.Line), ind)
	}
}

func (g *gnogen) emitMutBuiltinStmt(buf *bytes.Buffer, cx *CallExpr, ind string) bool {
	if cx == nil {
		return false
	}
	if cx.Callee == "push" && len(cx.Args) == 2 {
		sExpr := g.expr(cx.Args[0].Expr)
		sTy := g.exprType(cx.Args[0].Expr)
		elemTy := g.sliceElemType(sTy)
		vExpr := g.coerceExpr(cx.Args[1].Expr, elemTy)
		fmt.Fprintf(buf, "%s%s = append(%s, %s)\n", ind, sExpr, sExpr, vExpr)
		g.afterBuiltin(buf, cx, ind)
		return true
	}
	if cx.Callee == "map_set" && len(cx.Args) == 3 {
		mTy := g.exprType(cx.Args[0].Expr)
		kTy, vTy := g.mapKeyValTypeRefs(mTy)
		fmt.Fprintf(buf, "%s%s[%s] = %s\n", ind, g.mapPlace(cx.Args[0].Expr), g.coerceExpr(cx.Args[1].Expr, kTy), g.coerceExpr(cx.Args[2].Expr, vTy))
		g.afterBuiltin(buf, cx, ind)
		return true
	}
	if cx.Callee == "map_del" && len(cx.Args) == 2 {
		mTy := g.exprType(cx.Args[0].Expr)
		kTy, _ := g.mapKeyValTypeRefs(mTy)
		fmt.Fprintf(buf, "%sdelete(%s, %s)\n", ind, g.expr(cx.Args[0].Expr), g.coerceExpr(cx.Args[1].Expr, kTy))
		g.afterBuiltin(buf, cx, ind)
		return true
	}
	return false
}

// openBreak starts a loop or switch. A `match` becomes a Go switch, which would catch a
// `break` inside its arms, so a body with such a break gets a label.
// mixedCases reports a case value that may change when it is converted to ty, the subject's type.
func (g *gnogen) mixedCases(s *SwitchStmt, ty string) bool {
	for _, c := range s.Cases {
		for _, v := range c.Values {
			kind := g.exprValKind(v)
			if !isNumTy(ty) || !isNumTy(kind) || kind == ty || isFloatTy(ty) && (kind == "flit" || g.aionIsFlit(v)) {
				continue
			}
			if lit, ok := v.(*IntLitExpr); ok && !lit.Unsigned && (isIntType(ty) && intLitFitsType(lit.Val, ty) || f64Holds(v, kind) && ty == "f64") {
				continue
			}
			return true
		}
	}
	return false
}

func (g *gnogen) openBreak(buf *bytes.Buffer, ind string, body []Stmt) {
	label := ""
	if breaksInMatch(body, false) {
		g.tmpSeq++
		label = fmt.Sprintf("_brk%d", g.tmpSeq)
		fmt.Fprintf(buf, "%s%s:\n", ind, label)
	}
	g.breakLabels = append(g.breakLabels, label)
}

func (g *gnogen) closeBreak() { g.breakLabels = g.breakLabels[:len(g.breakLabels)-1] }

// breaksInMatch reports a `break` inside a match arm that leaves the loop or switch around body.
func breaksInMatch(body []Stmt, inMatch bool) bool {
	for _, st := range body {
		found := false
		switch s := st.(type) {
		case *BreakStmt:
			found = inMatch
		case *IfStmt:
			found = breaksInMatch(s.Then, inMatch) || breaksInMatch(s.Else, inMatch)
		case *RegionStmt:
			found = breaksInMatch(s.Body, inMatch)
		case *WithStmt:
			found = breaksInMatch(s.Body, inMatch)
		case *MatchStmt:
			for _, arm := range s.Arms {
				found = found || breaksInMatch(arm.Body, true)
			}
		}
		if found {
			return true
		}
	}
	return false
}

func (g *gnogen) block(buf *bytes.Buffer, stmts []Stmt, ind string) {
	savedTypes := g.cloneVarTypes()
	defer func() { g.varTypes = savedTypes }()
	fnFile := g.rootFile
	fnName := ""
	if g.curFn != nil {
		if g.curFn.File != "" {
			fnFile = g.curFn.File
		}
		fnName = g.curFn.Name
	}
	for _, st := range stmts {
		if g.isGhostStmt(st) {
			continue
		}
		switch s := st.(type) {
		case *WhileStmt:
			g.emitLoopInvChecks(buf, s, 0, ind)
			g.openBreak(buf, ind, s.Body)
			// gnoprove expects `// @ invariant ...` and `// @ decreases ...` immediately ABOVE `for ... {`
			// and needs heap/slice/map parameter permissions carried across loop iterations.
			for _, perm := range g.curFramePerms {
				fmt.Fprintf(buf, "%s// @ invariant %s\n", ind, perm)
			}
			for _, inv := range s.Invariants {
				if g.leftOut(buf, ind, "invariant", inv.Expr, inv.Span) {
					continue
				}
				g.inSpec = true
				invStr := g.expr(inv.Expr)
				g.inSpec = false
				g.markLine(buf, "fn", fnFile, inv.Span, "invariant", fnName)
				fmt.Fprintf(buf, "%s// @ invariant %s\n", ind, invStr)
			}
			for _, dec := range s.Decreases {
				if g.leftOut(buf, ind, "decreases", dec.Expr, dec.Span) {
					continue
				}
				g.inSpec = true
				decStr := g.expr(dec.Expr)
				g.inSpec = false
				g.markLine(buf, "fn", fnFile, dec.Span, "decreases", fnName)
				fmt.Fprintf(buf, "%s// @ decreases %s\n", ind, decStr)
			}
			g.markLine(buf, "fn", fnFile, s.Span, "stmt", fnName)
			fmt.Fprintf(buf, "%sfor %s {\n", ind, gnoHeader(g.cond(s.Cond)))
			g.loopStack = append(g.loopStack, s)
			g.block(buf, s.Body, ind+"\t")
			g.emitLoopInvChecks(buf, s, 1, ind+"\t")
			g.loopStack = g.loopStack[:len(g.loopStack)-1]
			g.closeBreak()
			fmt.Fprintf(buf, "%s}\n", ind)
			continue
		case *ExprStmt:
			if cx, ok := s.Expr.(*CallExpr); ok && cx.Callee == "proof_assert" && len(cx.Args) == 1 {
				if g.leftOut(buf, ind, cx.Callee, cx, s.Span) {
					continue
				}
				g.inSpec = true
				as := g.expr(cx.Args[0].Expr)
				g.inSpec = false
				g.markLine(buf, "fn", fnFile, s.Span, "proof_assert", fnName)
				fmt.Fprintf(buf, "%s// @ assert %s\n", ind, as)
				continue
			}
		}
		g.markLine(buf, "fn", fnFile, st.StmtSpan(), "stmt", fnName)
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Type != nil {
				g.varTypes[s.Name] = *s.Type
				if s.Type.Name == "Map" {
					g.varMapTypes[s.Name] = g.mapDType(*s.Type)
				}
				if s.Init != nil {
					fmt.Fprintf(buf, "%svar %s %s = %s\n", ind, s.Name, g.gnoType(*s.Type, false), g.coerceExpr(s.Init, *s.Type))
				} else {
					fmt.Fprintf(buf, "%svar %s %s\n", ind, s.Name, g.gnoType(*s.Type, false))
					if g.checksRules() && g.holdsRule(*s.Type) {
						fmt.Fprintf(buf, "%s%s(%s)\n", ind, g.ruleFn("deep", s.Type.Name), s.Name)
					}
				}
			} else {
				initTy := g.exprType(s.Init)
				if g.aionIsFlit(s.Init) {
					initTy = TypeRef{Name: "f32"}
				}
				if initTy.Name != "" {
					g.varTypes[s.Name] = initTy
					if initTy.Name == "Map" {
						g.varMapTypes[s.Name] = g.mapDType(initTy)
					}
				}
				if cx, ok := s.Init.(*CallExpr); ok {
					if cx.Callee == "make_map_str_i64" {
						g.varMapTypes[s.Name] = "str:i64"
						g.varTypes[s.Name] = TypeRef{Name: "Map", DType: "str:i64"}
					} else if cx.Callee == "make_map_str_str" {
						g.varMapTypes[s.Name] = "str:str"
						g.varTypes[s.Name] = TypeRef{Name: "Map", DType: "str:str"}
					} else if cx.Callee == "make" && cx.MakeType != nil && cx.MakeType.Name == "Map" {
						g.varMapTypes[s.Name] = g.mapDType(*cx.MakeType)
						g.varTypes[s.Name] = *cx.MakeType
					}
				}
				rhs := g.coerceExpr(s.Init, initTy)
				if g.isUntypedGoIntExpr(s.Init) {
					rhs = fmt.Sprintf("int64(%s)", rhs)
				} else if (initTy.Name == "f32" || initTy.Name == "f64") && g.isGoConstExpr(s.Init) {
					rhs = fmt.Sprintf("%s(%s)", g.gnoType(initTy, false), rhs) // Go would pick float64
				}
				fmt.Fprintf(buf, "%s%s %s %s\n", ind, s.Name, goDeclares(s.Name), rhs)
			}
			g.keepUnread(buf, ind, &s.Name)
		case *MultiVarDeclStmt:
			if cx, ok := s.Init.(*CallExpr); ok {
				if callee := g.funcs[cx.Callee]; callee != nil {
					for i, name := range s.Names {
						if name != "_" && i < len(callee.RetTypes) {
							g.varTypes[name] = callee.RetTypes[i]
							if callee.RetTypes[i].Name == "Map" {
								g.varMapTypes[name] = g.mapDType(callee.RetTypes[i])
							}
						}
					}
				}
			}
			fmt.Fprintf(buf, "%s%s %s %s\n", ind, strings.Join(s.Names, ", "), goDeclares(s.Names...), g.expr(s.Init))
			for i := range s.Names {
				g.keepUnread(buf, ind, &s.Names[i])
			}
		case *MultiAssignStmt:
			names := append([]string{}, s.Names...)
			for i := range names {
				if g.ghost[&s.Names[i]] {
					names[i] = "_"
				}
			}
			fmt.Fprintf(buf, "%s%s = %s\n", ind, strings.Join(names, ", "), g.expr(s.Init))
		case *AssignStmt:
			if s.Name == "_" {
				if cx, ok := s.Value.(*CallExpr); ok && g.emitMutBuiltinStmt(buf, cx, ind) {
					continue
				}
				fmt.Fprintf(buf, "%s_ = %s\n", ind, g.expr(s.Value))
				continue
			}
			lhs := s.Name
			if g.mutSliceParams[s.Name] || g.ptrParams[s.Name] {
				lhs = "(*" + s.Name + ")"
			}
			dstTy := g.varTypes[s.Name]
			if g.mutMapParams[s.Name] && dstTy.Name == "Map" {
				// The caller holds the same Go map, so the new entries have to go into that one.
				if g.opts.ForVerify {
					g.failf("assigning a whole map to the `mut` parameter %q is not supported", s.Name)
				}
				k, v := g.mapKeyValTypeRefs(dstTy)
				tag := g.typeTag(k) + "_" + g.typeTag(v)
				g.needMapFill[tag] = [2]TypeRef{k, v}
				fmt.Fprintf(buf, "%s_aion_map_fill_%s(%s, %s)\n", ind, tag, s.Name, g.coerceExpr(s.Value, dstTy))
				continue
			}
			fmt.Fprintf(buf, "%s%s = %s\n", ind, lhs, g.coerceExpr(s.Value, dstTy))
		case *FieldAssignStmt:
			dstTy := g.fieldTypeOf(g.varTypes[s.Base], s.Field)
			val := g.coerceExpr(s.Value, dstTy)
			if g.testsNil(g.varTypes[s.Base]) {
				if !goPlainValueRe.MatchString(val) { // the value first, then the nil test, as in C
					g.tmpSeq++
					tmp := fmt.Sprintf("_fv_%d", g.tmpSeq)
					fmt.Fprintf(buf, "%svar %s %s = %s\n", ind, tmp, g.gnoType(dstTy, false), val)
					val = tmp
				}
				fmt.Fprintf(buf, "%sif %s == nil {\n%s\tpanic(%q)\n%s}\n", ind, s.Base, ind, gnoPanicMsg(CheckNilRef), ind)
			}
			fmt.Fprintf(buf, "%s%s.%s = %s\n", ind, s.Base, s.Field, val)
			g.refRules(buf, s, ind)
		case *IndexAssignStmt:
			baseRef := s.Base
			if g.mutSliceParams[s.Base] {
				baseRef = "(*" + s.Base + ")"
			}
			baseTy := g.varTypes[s.Base]
			var idxExpr, valExpr string
			if baseTy.Name == "Map" {
				kTy, vTy := g.mapKeyValTypeRefs(baseTy)
				idxExpr = g.coerceExpr(s.Index, kTy)
				valExpr = g.coerceExpr(s.Value, vTy)
			} else if baseTy.Name == "Slice" {
				idxExpr = g.index(s.Index)
				valExpr = g.coerceExpr(s.Value, g.sliceElemType(baseTy))
			} else {
				idxExpr = g.index(s.Index)
				valExpr = g.expr(s.Value)
			}
			fmt.Fprintf(buf, "%s%s[%s] = %s\n", ind, baseRef, idxExpr, valExpr)
		case *ReturnStmt:
			if !g.opts.ForVerify && len(g.curEnsures) > 0 {
				if len(s.Values) > 0 {
					g.tmpSeq++
					id := g.tmpSeq
					var names, vals []string
					var rts []TypeRef
					for i, v := range s.Values {
						names = append(names, fmt.Sprintf("_r%d_%d", i, id))
						var rt TypeRef
						if g.curFn != nil && i < len(g.curFn.RetTypes) {
							rt = g.curFn.RetTypes[i]
						}
						vals = append(vals, g.coerceExpr(v, rt))
						rts = append(rts, rt)
					}
					for i := range names {
						fmt.Fprintf(buf, "%svar %s %s = %s\n", ind, names[i], g.gnoType(rts[i], false), vals[i])
					}
					g.rtRetNames = names
					g.emitRuntimeEnsures(buf, ind)
					g.rtRetNames = nil
					fmt.Fprintf(buf, "%sreturn %s\n", ind, strings.Join(names, ", "))
				} else if s.Value != nil && g.curFn != nil && len(g.curFn.RetTypes) > 1 {
					g.tmpSeq++
					id := g.tmpSeq
					var names []string
					for i := range g.curFn.RetTypes {
						names = append(names, fmt.Sprintf("_r%d_%d", i, id))
					}
					fmt.Fprintf(buf, "%s%s := %s\n", ind, strings.Join(names, ", "), g.expr(s.Value))
					g.rtRetNames = names
					g.emitRuntimeEnsures(buf, ind)
					g.rtRetNames = nil
					fmt.Fprintf(buf, "%sreturn %s\n", ind, strings.Join(names, ", "))
				} else if s.Value != nil {
					g.tmpSeq++
					resVar := fmt.Sprintf("_res_%d", g.tmpSeq)
					var rt TypeRef
					if g.curFn != nil {
						rt = g.curFn.RetType
					}
					valStr := g.coerceExpr(s.Value, rt)
					if rt.Name != "" {
						fmt.Fprintf(buf, "%svar %s %s = %s\n", ind, resVar, g.gnoType(rt, false), valStr)
					} else {
						fmt.Fprintf(buf, "%s%s := %s\n", ind, resVar, valStr)
					}
					g.rtResultName = resVar
					g.emitRuntimeEnsures(buf, ind)
					g.rtResultName = ""
					fmt.Fprintf(buf, "%sreturn %s\n", ind, resVar)
				} else {
					g.emitRuntimeEnsures(buf, ind)
					fmt.Fprintf(buf, "%sreturn\n", ind)
				}
				continue
			}
			if len(s.Values) > 0 {
				var vs []string
				for i, v := range s.Values {
					var rt TypeRef
					if g.curFn != nil && i < len(g.curFn.RetTypes) {
						rt = g.curFn.RetTypes[i]
					}
					vs = append(vs, g.coerceExpr(v, rt))
				}
				fmt.Fprintf(buf, "%sreturn %s\n", ind, strings.Join(vs, ", "))
			} else if s.Value != nil {
				var rt TypeRef
				if g.curFn != nil {
					rt = g.curFn.RetType
				}
				fmt.Fprintf(buf, "%sreturn %s\n", ind, g.coerceExpr(s.Value, rt))
			} else {
				fmt.Fprintf(buf, "%sreturn\n", ind)
			}
		case *IfStmt:
			fmt.Fprintf(buf, "%sif %s {\n", ind, gnoHeader(g.cond(s.Cond)))
			g.block(buf, s.Then, ind+"\t")
			if len(s.Else) > 0 {
				fmt.Fprintf(buf, "%s} else {\n", ind)
				g.block(buf, s.Else, ind+"\t")
			}
			fmt.Fprintf(buf, "%s}\n", ind)
		case *MatchStmt:
			scrut := g.expr(s.Expr)
			var ed *EnumDecl
			for _, arm := range s.Arms {
				if arm.EnumName != "" {
					if e, ok := g.enums[arm.EnumName]; ok {
						ed = e
						break
					}
				}
			}
			if ed == nil {
				scrutTy := g.exprType(s.Expr)
				if e, ok := g.enums[scrutTy.Name]; ok {
					ed = e
				}
			}
			if ed != nil && g.enumHasPayload(ed) {
				g.tmpSeq++
				mVar := fmt.Sprintf("_m%d", g.tmpSeq)
				fmt.Fprintf(buf, "%s%s := %s\n", ind, mVar, scrut)
				fmt.Fprintf(buf, "%sswitch %s.tag {\n", ind, mVar)
				for ai, arm := range s.Arms {
					armSaved := g.cloneVarTypes()
					if arm.Wildcard {
						fmt.Fprintf(buf, "%sdefault:\n", ind)
					} else {
						fmt.Fprintf(buf, "%scase %s_tag_%s:\n", ind, ed.Name, arm.Variant)
						if arm.Binding != "" && arm.Binding != "_" {
							fmt.Fprintf(buf, "%s\t%s := %s.p_%s\n", ind, arm.Binding, mVar, arm.Variant)
							for _, v := range ed.Variants {
								if v.Name == arm.Variant && v.HasType {
									g.varTypes[arm.Binding] = v.Type
									break
								}
							}
							g.keepUnread(buf, ind+"\t", &s.Arms[ai].Binding)
						}
					}
					g.block(buf, arm.Body, ind+"\t")
					g.varTypes = armSaved
				}
				fmt.Fprintf(buf, "%s}\n", ind)
			} else if ed != nil {
				fmt.Fprintf(buf, "%sswitch %s {\n", ind, gnoHeader(scrut))
				for _, arm := range s.Arms {
					if arm.Wildcard {
						fmt.Fprintf(buf, "%sdefault:\n", ind)
					} else {
						fmt.Fprintf(buf, "%scase %s_%s:\n", ind, ed.Name, arm.Variant)
					}
					g.block(buf, arm.Body, ind+"\t")
				}
				fmt.Fprintf(buf, "%s}\n", ind)
			} else {
				// Wildcard-only match whose enum type could not be resolved: evaluate scrutinee
				// for side effects and execute the wildcard arm body.
				fmt.Fprintf(buf, "%s_ = %s\n", ind, scrut)
				for _, arm := range s.Arms {
					if arm.Wildcard {
						fmt.Fprintf(buf, "%s{\n", ind)
						g.block(buf, arm.Body, ind+"\t")
						fmt.Fprintf(buf, "%s}\n", ind)
						break
					}
				}
			}
		case *SwitchStmt:
			var bodies []Stmt
			for _, c := range s.Cases {
				bodies = append(bodies, c.Body...)
			}
			g.openBreak(buf, ind, bodies)
			var swTy TypeRef
			var tag *IdentExpr
			var flitSubj Expr
			if s.Expr != nil {
				if g.aionIsFlit(s.Expr) {
					flitSubj = s.Expr
					fmt.Fprintf(buf, "%sswitch {\n", ind)
				} else {
					swTy = g.exprType(s.Expr)
					if g.mixedCases(s, swTy.Name) {
						// Go converts a case value to the type of the subject; == does not.
						g.tmpSeq++
						tag = &IdentExpr{Name: fmt.Sprintf("_sw%d", g.tmpSeq), Span: s.Span}
						fmt.Fprintf(buf, "%sswitch %s := %s(%s); {\n", ind, tag.Name, g.gnoType(swTy, false), g.expr(s.Expr))
						g.varTypes[tag.Name] = swTy
					} else {
						fmt.Fprintf(buf, "%sswitch %s {\n", ind, gnoHeader(g.expr(s.Expr)))
					}
				}
			} else {
				fmt.Fprintf(buf, "%sswitch {\n", ind)
			}
			for _, c := range s.Cases {
				if c.Default {
					fmt.Fprintf(buf, "%sdefault:\n", ind)
				} else {
					var vs []string
					for _, v := range c.Values {
						if flitSubj != nil {
							vs = append(vs, g.expr(&BinaryExpr{Op: "==", Left: flitSubj, Right: v, Span: v.ExprSpan()}))
						} else if tag != nil {
							vs = append(vs, g.expr(&BinaryExpr{Op: "==", Left: tag, Right: v, Span: v.ExprSpan()}))
						} else if s.Expr != nil && swTy.Name != "" {
							vs = append(vs, g.coerceExpr(v, swTy))
						} else {
							vs = append(vs, g.expr(v))
						}
					}
					fmt.Fprintf(buf, "%scase %s:\n", ind, strings.Join(vs, ", "))
				}
				g.block(buf, c.Body, ind+"\t")
			}
			fmt.Fprintf(buf, "%s}\n", ind)
			g.closeBreak()
		case *RegionStmt:
			fmt.Fprintf(buf, "%s{\n", ind)
			g.block(buf, s.Body, ind+"\t")
			fmt.Fprintf(buf, "%s}\n", ind)
		case *BreakStmt:
			label := ""
			if n := len(g.breakLabels); n > 0 && g.breakLabels[n-1] != "" {
				label = " " + g.breakLabels[n-1]
			}
			fmt.Fprintf(buf, "%sbreak%s\n", ind, label)
		case *ContinueStmt:
			if len(g.loopStack) > 0 {
				g.emitLoopInvChecks(buf, g.loopStack[len(g.loopStack)-1], 1, ind)
			}
			fmt.Fprintf(buf, "%scontinue\n", ind)
		case *DeferStmt:
			// Always wrap in an immediate closure so defer arguments evaluate lazily at
			// function exit (matching Aion semantics) and statements like `defer push(...)`
			// lower cleanly to valid Go/Gno.
			fmt.Fprintf(buf, "%sdefer func() {\n", ind)
			g.block(buf, []Stmt{s.Stmt}, ind+"\t")
			fmt.Fprintf(buf, "%s}()\n", ind)
		case *ConstDeclStmt:
			for _, cd := range s.Decls {
				if cd.Init != nil {
					if cd.Type != nil {
						g.varTypes[cd.Name] = *cd.Type
						fmt.Fprintf(buf, "%sconst %s %s = %s\n", ind, cd.Name, g.gnoType(*cd.Type, false), g.expr(cd.Init))
					} else {
						g.varTypes[cd.Name] = g.exprType(cd.Init)
						fmt.Fprintf(buf, "%sconst %s = %s\n", ind, cd.Name, g.expr(cd.Init))
					}
				}
			}
		case *WithStmt:
			if s.IsMut && s.Assign {
				g.failf("an assignment below the first field or element is unsupported in Gno lowering; change a copy and store it back")
				continue
			}
			if s.IsMut {
				g.failf("with mut projection %q is unsupported in Gno lowering because Gno copies by value (use --viper / emit-vpr)", s.Name)
				continue
			}
			tTy := g.exprType(s.Target)
			fmt.Fprintf(buf, "%s{\n%s\t%s %s %s\n", ind, ind, s.Name, goDeclares(s.Name), g.coerceExpr(s.Target, tTy))
			withSaved := g.cloneVarTypes()
			if tTy.Name != "" {
				g.varTypes[s.Name] = tTy
			}
			g.block(buf, s.Body, ind+"\t")
			g.varTypes = withSaved
			fmt.Fprintf(buf, "%s}\n", ind)
		case *ExprStmt:
			// Lower `proof_assert(e)` directly to a Viper `// @ assert e` obligation!
			if cx, ok := s.Expr.(*CallExpr); ok && cx.Callee == "proof_assert" && len(cx.Args) == 1 {
				g.inSpec = true
				as := g.expr(cx.Args[0].Expr)
				g.inSpec = false
				fmt.Fprintf(buf, "%s// @ assert %s\n", ind, as)
				continue
			}
			if !g.opts.ForVerify {
				if cx, ok := s.Expr.(*CallExpr); ok && cx.Callee == "assert" && len(cx.Args) == 1 {
					fmt.Fprintf(buf, "%sif !(%s) {\n%s\tpanic(%q)\n%s}\n", ind, g.cond(cx.Args[0].Expr), ind, gnoPanicMsg(CheckAssert, cx.Span.Line), ind)
					continue
				}
			}
			if cx, ok := s.Expr.(*CallExpr); ok && g.emitMutBuiltinStmt(buf, cx, ind) {
				continue
			}
			fmt.Fprintf(buf, "%s%s\n", ind, g.expr(s.Expr))
		}
	}
}

func (g *gnogen) typeHasZero(ty TypeRef) bool {
	return typeRefHasZero(g.structs, g.enums, ty, nil)
}
