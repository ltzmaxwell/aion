package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"regexp"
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
				switch cv.kind {
				case ckInt:
					ty := declTy
					if ty == "" {
						ty = "int64"
					}
					fmt.Fprintf(&buf, "\t%s %s = %d\n", g.gnoName(cd.Name), ty, cv.ival)
				case ckBool:
					fmt.Fprintf(&buf, "\t%s bool = %t\n", g.gnoName(cd.Name), cv.bval)
				case ckStr:
					fmt.Fprintf(&buf, "\t%s string = %q\n", g.gnoName(cd.Name), cv.sval)
				case ckFloat:
					ty := declTy
					if ty == "" {
						ty = "float64"
					}
					fmt.Fprintf(&buf, "\t%s %s = %s\n", g.gnoName(cd.Name), ty, cv.ftext)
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
	g.fnRules = rulesOf(g.file).of(fn)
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
				if g.opts.ForVerify || g.meaning.InvSpecOnly[invKey{stmt: s, idx: invIdx}] {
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
		k := invKey{stmt: s, idx: invIdx}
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
			if !isNumTy(ty) || !isNumTy(kind) || kind == ty || isFloatTy(ty) && kind == "flit" {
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
		g.markLine(buf, "fn", fnFile, st.stmtSpan(), "stmt", fnName)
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
			if s.Expr != nil {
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
			} else {
				fmt.Fprintf(buf, "%sswitch {\n", ind)
			}
			for _, c := range s.Cases {
				if c.Default {
					fmt.Fprintf(buf, "%sdefault:\n", ind)
				} else {
					var vs []string
					for _, v := range c.Values {
						if tag != nil {
							vs = append(vs, g.expr(&BinaryExpr{Op: "==", Left: tag, Right: v, Span: v.exprSpan()}))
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

func (g *gnogen) expr(e Expr) string {
	if e == nil {
		return "0"
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return fmt.Sprintf("uint64(%d)", ex.UVal)
		}
		return fmt.Sprintf("%d", ex.Val)
	case *FloatLitExpr:
		return ex.Text
	case *BoolLitExpr:
		if ex.Val {
			return "true"
		}
		return "false"
	case *NilLitExpr:
		return "nil"
	case *StrLitExpr:
		return fmt.Sprintf("%q", ex.Val)
	case *IdentExpr:
		if g.inSpec && g.quantSubst != nil {
			if rep, ok := g.quantSubst[ex.Name]; ok {
				return rep
			}
		}
		// Rewrite Aion multi-return names `r0`, `r1`, `r2` -> gnoprove `result`, `result2`, `result3` in ensures.
		if g.inEnsures && g.curFn != nil && len(g.curFn.RetTypes) > 1 {
			switch ex.Name {
			case "r0":
				return "result"
			case "r1":
				return "result2"
			case "r2":
				return "result3"
			case "r3":
				return "result4"
			}
		}
		if !g.inSpec {
			if g.rtResultName != "" && ex.Name == "result" {
				return g.rtResultName
			}
			if len(g.rtRetNames) > 0 && len(ex.Name) >= 2 && ex.Name[0] == 'r' {
				idx := 0
				okIdx := true
				for i := 1; i < len(ex.Name); i++ {
					ch := ex.Name[i]
					if ch < '0' || ch > '9' {
						okIdx = false
						break
					}
					idx = idx*10 + int(ch-'0')
				}
				if okIdx && idx >= 0 && idx < len(g.rtRetNames) {
					return g.rtRetNames[idx]
				}
			}
			if g.mutSliceParams[ex.Name] {
				return "(*" + ex.Name + ")"
			}
		}
		return g.gnoName(ex.Name)
	case *UnaryExpr:
		op := ex.Op
		if op == "~" {
			op = "^"
		}
		if !g.inSpec && !g.opts.ForVerify && op == "-" {
			am := g.meaning.Arith[ex]
			if am == nil {
				g.failf("internal: missing lowered meaning for unary %q", ex.Op)
				return "0"
			}
			if am.Mode == ArithExact {
				return g.emitWideUnary(ex)
			}
			if am.Mode == ArithChecked {
				g.needHelpers["neg_"+am.IntType] = true
				return fmt.Sprintf("_aion_neg_%s(%s)", am.IntType, g.coerceNumeric(ex.X, am.IntType))
			}
		}
		if op == "!" && g.isNumCond(ex.X) {
			return fmt.Sprintf("(!(%s))", g.cond(ex.X))
		}
		if _, isBin := ex.X.(*BinaryExpr); isBin {
			return fmt.Sprintf("(%s(%s))", op, g.expr(ex.X))
		}
		return fmt.Sprintf("(%s%s)", op, g.expr(ex.X))
	case *BinaryExpr:
		return g.emitBinary(ex)
	case *QuantExpr:
		return g.quantExpr(ex)
	case *FieldExpr:
		// Lower unit enum variant reference `Enum.Variant` -> `Enum_Variant` or `Enum{tag: Enum_tag_Variant}`.
		if id, ok := ex.X.(*IdentExpr); ok {
			if ed, isE := g.enums[id.Name]; isE {
				if g.enumHasPayload(ed) {
					return fmt.Sprintf("%s{tag: %s_tag_%s}", ed.Name, ed.Name, ex.Field)
				}
				return fmt.Sprintf("%s_%s", ed.Name, ex.Field)
			}
		}
		return fmt.Sprintf("%s.%s", g.deref(ex.X, g.expr(ex.X)), ex.Field)
	case *IndexExpr:
		var baseStr string
		var baseTy TypeRef
		if ex.BaseExpr != nil {
			baseStr = g.expr(ex.BaseExpr)
			baseTy = g.exprType(ex.BaseExpr)
		} else {
			baseStr = ex.Base
			if !g.inSpec && g.mutSliceParams[ex.Base] {
				baseStr = "(*" + ex.Base + ")"
			}
			baseTy = g.varTypes[ex.Base]
		}
		if !g.inSpec && baseTy.Name == "Map" {
			kTy, _ := g.mapKeyValTypeRefs(baseTy)
			return fmt.Sprintf("%s[%s]", baseStr, g.coerceExpr(ex.Index, kTy))
		}
		if !g.inSpec && !g.opts.ForVerify {
			if im := g.meaning.Indexes[ex]; im != nil && im.Check != nil && im.Check.Kind == CheckStrBounds {
				g.needBuiltins["str_byte"] = true
				return fmt.Sprintf("byte(_aion_str_byte(%s, %s))", baseStr, g.coerceNumeric(ex.Index, "i64"))
			}
		}
		return fmt.Sprintf("%s[%s]", baseStr, g.index(ex.Index))
	case *SliceExpr:
		baseRef := ex.Base
		if !g.inSpec && g.mutSliceParams[ex.Base] {
			baseRef = "(*" + ex.Base + ")"
		}
		if !g.inSpec && !g.opts.ForVerify {
			bt := g.varTypes[ex.Base]
			if bt.Name == "" && g.file != nil && g.file.ExprTypes != nil {
				bt = g.file.ExprTypes[ex]
			}
			loStr := "0"
			if ex.Lo != nil {
				loStr = g.coerceExpr(ex.Lo, TypeRef{Name: "i64"})
			}
			hiStr := fmt.Sprintf("int64(len(%s))", baseRef)
			if ex.Hi != nil {
				hiStr = g.coerceExpr(ex.Hi, TypeRef{Name: "i64"})
			}
			if bt.Name == "str" {
				g.needStrSlice = true
				return fmt.Sprintf("_aion_str_slice(%s, %s, %s)", baseRef, loStr, hiStr)
			}
			if bt.Name == "Slice" {
				return g.wrapSubslice(baseRef, loStr, hiStr, g.sliceElemType(bt))
			}
		}
		lo, hi := "", ""
		if ex.Lo != nil {
			lo = g.expr(ex.Lo)
		}
		if ex.Hi != nil {
			hi = g.expr(ex.Hi)
		}
		return fmt.Sprintf("%s[%s:%s]", baseRef, lo, hi)
	case *StructLitExpr:
		sd := g.structs[ex.TypeName]
		var parts []string
		for i, fld := range ex.Fields {
			var fTy TypeRef
			if sd != nil {
				if fld.Name != "" {
					for _, sf := range sd.Fields {
						if sf.Name == fld.Name {
							fTy = sf.Type
							break
						}
					}
				} else if i < len(sd.Fields) {
					fTy = sd.Fields[i].Type
				}
			}
			valStr := g.coerceExpr(fld.Value, fTy)
			if fld.Name != "" {
				parts = append(parts, fmt.Sprintf("%s: %s", fld.Name, valStr))
			} else {
				parts = append(parts, valStr)
			}
		}
		return g.checkedLit(ex, sd, fmt.Sprintf("%s{%s}", ex.TypeName, strings.Join(parts, ", ")))
	case *FnLitExpr:
		g.failf("function literal / closure is unsupported in Gno lowering (use --viper / emit-vpr)")
		return "0"
	case *CallExpr:
		return g.call(ex)
	}
	return "0"
}

// isNumCond reports an integer used where Go wants a bool; Aion reads non-zero as true.
func (g *gnogen) isNumCond(e Expr) bool {
	ty, ok := TypeRef{}, false
	if g.file != nil {
		ty, ok = g.file.ExprTypes[e]
	}
	if !ok {
		ty = g.exprType(e)
	}
	return !g.inSpec && isIntType(ty.Name)
}

// cond is e where a condition is expected.
func (g *gnogen) cond(e Expr) string {
	if g.isNumCond(e) {
		return fmt.Sprintf("(%s) != 0", g.expr(e))
	}
	return g.expr(e)
}

func opPrec(op string) int {
	switch op {
	case "==>":
		return 0
	case "||":
		return 1
	case "&&":
		return 2
	case "==", "!=", "<", "<=", ">", ">=":
		return 3
	case "+", "-", "|", "^":
		return 4
	case "*", "/", "%", "<<", ">>", "&", "&^":
		return 5
	}
	return 6
}

func isBitwiseOp(op string) bool {
	switch op {
	case "&", "|", "^", "<<", ">>", "&^":
		return true
	}
	return false
}

func (g *gnogen) quantExpr(q *QuantExpr) string {
	// Collection form (`forall k, x in s [where W]: P` / `forall x in s [where W]: P`):
	// Lower directly to `forall k int :: {view(s)[k]} 0 <= k && k < len(view(s)) [&& W] ==> P[view(s)[k]/x]`.
	// Using `view(s)[k]` works seamlessly alongside `ownsAll(s)` / `readsAll(s)` in BOTH
	// postconditions AND loop invariants (without double-exhaling slice read permissions!).
	if q.Collection != nil {
		col := g.expr(q.Collection)
		kVar := q.KeyVar
		valVar := q.ValVar
		if valVar == "" {
			valVar = q.KeyVar
			kVar = "_k"
		}
		elemExpr := fmt.Sprintf("view(%s)[%s]", col, kVar)
		savedSubst := g.quantSubst
		g.quantSubst = map[string]string{}
		for sk, sv := range savedSubst {
			g.quantSubst[sk] = sv
		}
		g.quantSubst[valVar] = elemExpr
		guard := fmt.Sprintf("0 <= %s && %s < len(view(%s))", kVar, kVar, col)
		if q.Where != nil {
			guard = fmt.Sprintf("%s && (%s)", guard, g.expr(q.Where))
		}
		body := g.expr(q.Body)
		g.quantSubst = savedSubst
		if q.Kind == "exists" {
			return fmt.Sprintf("exists %s int :: {%s} (%s) && (%s)", kVar, elemExpr, guard, body)
		}
		return fmt.Sprintf("forall %s int :: {%s} (%s) ==> (%s)", kVar, elemExpr, guard, body)
	}
	// Typed form (`forall k: T [where W]: P` / `exists k: T [where W]: P`).
	vTy := "int64"
	if q.VarType != nil {
		vTy = g.gnoType(*q.VarType, false)
	}
	trigs := g.findQuantTriggers(q.KeyVar, q.Body, q.Where)
	trigStr := ""
	if len(trigs) > 0 {
		trigStr = "{" + strings.Join(trigs, ", ") + "} "
	}
	body := g.expr(q.Body)
	if q.Where != nil {
		w := g.expr(q.Where)
		if q.Kind == "exists" {
			return fmt.Sprintf("exists %s %s :: %s(%s) && (%s)", q.KeyVar, vTy, trigStr, w, body)
		}
		return fmt.Sprintf("forall %s %s :: %s(%s) ==> (%s)", q.KeyVar, vTy, trigStr, w, body)
	}
	return fmt.Sprintf("%s %s %s :: %s%s", q.Kind, q.KeyVar, vTy, trigStr, body)
}

// findQuantTriggers extracts sound Viper quantifier triggers mentioning v (e.g. m[v], s[v], has(m, v)).
func (g *gnogen) findQuantTriggers(v string, exprs ...Expr) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	var mentions func(e Expr) bool
	mentions = func(e Expr) bool {
		if e == nil {
			return false
		}
		switch x := e.(type) {
		case *IdentExpr:
			return x.Name == v
		case *UnaryExpr:
			return mentions(x.X)
		case *BinaryExpr:
			return mentions(x.Left) || mentions(x.Right)
		case *FieldExpr:
			return mentions(x.X)
		case *IndexExpr:
			return mentions(x.BaseExpr) || mentions(x.Index)
		case *CallExpr:
			for _, a := range x.Args {
				if mentions(a.Expr) {
					return true
				}
			}
		}
		return false
	}
	var walk func(e Expr)
	walk = func(e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *IndexExpr:
			if mentions(x.Index) {
				base := x.Base
				if x.BaseExpr != nil {
					base = g.expr(x.BaseExpr)
				}
				if _, isMap := g.varMapTypes[base]; isMap {
					add(fmt.Sprintf("has(%s, %s)", base, g.expr(x.Index)))
				} else if strings.HasPrefix(base, "view(") {
					add(fmt.Sprintf("%s[%s]", base, g.expr(x.Index)))
				} else {
					add(fmt.Sprintf("view(%s)[%s]", base, g.expr(x.Index)))
				}
				return
			}
			walk(x.BaseExpr)
			walk(x.Index)
		case *CallExpr:
			if (x.Callee == "has" || x.Callee == "map_has" || x.Callee == "map_get") && len(x.Args) == 2 && mentions(x.Args[1].Expr) {
				add(fmt.Sprintf("has(%s, %s)", g.expr(x.Args[0].Expr), g.expr(x.Args[1].Expr)))
				return
			}
			for _, a := range x.Args {
				walk(a.Expr)
			}
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *UnaryExpr:
			walk(x.X)
		case *FieldExpr:
			walk(x.X)
		}
	}
	for _, e := range exprs {
		walk(e)
	}
	return out
}

func (g *gnogen) exprParen(e Expr, parentOp string) string {
	if b, ok := e.(*BinaryExpr); ok {
		if opPrec(b.Op) < opPrec(parentOp) || ((isBitwiseOp(b.Op) || isBitwiseOp(parentOp)) && b.Op != parentOp) {
			return "(" + g.expr(e) + ")"
		}
	}
	return g.expr(e)
}

func (g *gnogen) exprParenRight(e Expr, parentOp string) string {
	if b, ok := e.(*BinaryExpr); ok {
		if opPrec(b.Op) <= opPrec(parentOp) || ((isBitwiseOp(b.Op) || isBitwiseOp(parentOp)) && b.Op != parentOp) {
			return "(" + g.expr(e) + ")"
		}
	}
	return g.expr(e)
}

// hideNilTest: the rules that emitFn writes for a prover say that no slice, map or Ref is nil, though
// a caller without a contract may pass nil. So a prover gets no answer to a comparison, except for a
// parameter that the function's own `requires` says is not nil.
func (g *gnogen) hideNilTest(e Expr) bool {
	if !g.opts.ForVerify {
		return false
	}
	if x, _, ok := nilTest(e); ok && g.saidNotNil(x) {
		return false
	}
	if g.inSpec || g.curFn != nil && g.curFn.Attr == "pure" {
		g.failf("this contract compares with nil, and --gnoprove takes every slice, map and Ref as not nil: write `requires !is_nil(p)` for a parameter p, or use --viper")
	}
	g.needBuiltins["nil_test"] = true
	return true
}

func (g *gnogen) saidNotNil(e Expr) bool {
	id, ok := e.(*IdentExpr)
	return ok && g.curFn != nil && notNilNames(g.curFn)[id.Name]
}

func isNew(e Expr) bool {
	c, ok := e.(*CallExpr)
	return ok && c.Callee == "new"
}

// notNilNames are the parameters that a `requires` says are not nil, and the locals made by `new`,
// if no other value has that name.
func notNilNames(fn *FnDecl) map[string]bool {
	out := map[string]bool{}
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" {
			for _, c := range conjuncts(ct.Expr) {
				out[notNilName(c)] = true
			}
		}
	}
	params := map[string]bool{}
	for _, p := range fn.Params {
		params[p.Name] = p.Mode != ModeMut
	}
	own := map[string]int{}
	r := &nameResolver{scopes: []map[string]*localName{{}}}
	r.stmts(fn.Body)
	for _, local := range r.all {
		own[*local.refs[0]]++
	}
	for name := range out {
		if !params[name] || own[name] > 0 {
			delete(out, name)
		}
	}
	visitStmts(fn.Body, func(Expr) {}, func(st Stmt) {
		if v, ok := st.(*VarDeclStmt); ok && !v.Mutable && v.Init != nil && isNew(v.Init) && own[v.Name] == 1 {
			if _, isParam := params[v.Name]; !isParam {
				out[v.Name] = true
			}
		}
	})
	return out
}

// checkNotNilArgs refuses a call that only the prover's own rules could show to pass no nil.
func (g *gnogen) checkNotNilArgs(callee *FnDecl, ex *CallExpr) {
	if !g.opts.ForVerify || callee == nil {
		return
	}
	need := notNilNames(callee)
	for i, a := range ex.Args {
		if i >= len(callee.Params) || !need[callee.Params[i].Name] || g.saidNotNil(a.Expr) || isNew(a.Expr) {
			continue
		}
		g.failf("--gnoprove cannot check that argument %d of %s is not nil: pass `new(...)` or a parameter that `requires !is_nil(...)`, or use --viper", i+1, callee.Name)
	}
}

func (g *gnogen) mayBeNil(e Expr) bool {
	switch t := g.exprType(e); t.Name {
	case "nil", "Ref", "Slice", "Map":
		return true
	}
	return false
}

func (g *gnogen) emitBinary(ex *BinaryExpr) string {
	if ex.Op == "==>" {
		if g.inSpec {
			l := g.exprParen(ex.Left, ex.Op)
			if lb, ok := ex.Left.(*BinaryExpr); ok && lb.Op == "==>" {
				l = "(" + l + ")"
			}
			r := g.exprParen(ex.Right, ex.Op)
			if _, isQ := ex.Right.(*QuantExpr); isQ {
				r = "(" + r + ")"
			}
			return fmt.Sprintf("%s ==> %s", l, r)
		}
		return fmt.Sprintf("(!(%s) || (%s))", g.cond(ex.Left), g.cond(ex.Right))
	}
	if (ex.Op == "==" || ex.Op == "!=") && (g.mayBeNil(ex.Left) || g.mayBeNil(ex.Right)) && g.hideNilTest(ex) {
		return "_aion_nil_test()"
	}
	if g.inSpec {
		return fmt.Sprintf("%s %s %s", g.exprParen(ex.Left, ex.Op), ex.Op, g.exprParenRight(ex.Right, ex.Op))
	}
	if ex.Op == "&&" || ex.Op == "||" {
		if g.isNumCond(ex.Left) || g.isNumCond(ex.Right) {
			return fmt.Sprintf("(%s) %s (%s)", g.cond(ex.Left), ex.Op, g.cond(ex.Right))
		}
		return fmt.Sprintf("%s %s %s", g.exprParen(ex.Left, ex.Op), ex.Op, g.exprParenRight(ex.Right, ex.Op))
	}

	if !g.opts.ForVerify {
		if am := g.meaning.Arith[ex]; am != nil && am.Mode == ArithExact {
			return g.emitWideBinary(ex)
		}
	}

	lt := g.exprValKind(ex.Left)
	rt := g.exprValKind(ex.Right)

	// String operations (`+`, `==`, `!=`, `<`, ...): native Go string ops.
	if lt == "str" && rt == "str" {
		return fmt.Sprintf("%s %s %s", g.exprParen(ex.Left, ex.Op), ex.Op, g.exprParenRight(ex.Right, ex.Op))
	}
	// Nil comparisons: native Go.
	if (lt == "nil" || rt == "nil") && (ex.Op == "==" || ex.Op == "!=") {
		return fmt.Sprintf("%s %s %s", g.exprParen(ex.Left, ex.Op), ex.Op, g.exprParenRight(ex.Right, ex.Op))
	}

	// Comparisons: exact mathematical comparison for mixed `u64` vs signed int, plus widening for mixed int/float.
	switch ex.Op {
	case "==", "!=", "<", "<=", ">", ">=":
		if (lt == "u64" || rt == "u64") && lt != rt {
			if lt == "u64" && isIntType(rt) {
				if lit, ok := ex.Right.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 {
					return fmt.Sprintf("%s %s uint64(%d)", g.exprParen(ex.Left, ex.Op), ex.Op, lit.Val)
				}
				if rt == "u8" || rt == "u16" || rt == "u32" {
					return fmt.Sprintf("%s %s uint64(%s)", g.exprParen(ex.Left, ex.Op), ex.Op, g.expr(ex.Right))
				}
				g.needHelpers["cmp_u64_i64"] = true
				return fmt.Sprintf("_aion_cmp_u64_i64(%s, %s) %s 0", g.expr(ex.Left), g.coerceNumeric(ex.Right, "i64"), ex.Op)
			}
			if rt == "u64" && isIntType(lt) {
				if lit, ok := ex.Left.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 {
					return fmt.Sprintf("uint64(%d) %s %s", lit.Val, ex.Op, g.exprParenRight(ex.Right, ex.Op))
				}
				if lt == "u8" || lt == "u16" || lt == "u32" {
					return fmt.Sprintf("uint64(%s) %s %s", g.expr(ex.Left), ex.Op, g.exprParenRight(ex.Right, ex.Op))
				}
				g.needHelpers["cmp_u64_i64"] = true
				g.needHelpers["cmp_i64_u64"] = true
				return fmt.Sprintf("_aion_cmp_i64_u64(%s, %s) %s 0", g.coerceNumeric(ex.Left, "i64"), g.expr(ex.Right), ex.Op)
			}
		}
		if isIntType(lt) && isFloatTy(rt) {
			return g.cmpIntFloat(ex.Left, lt, ex.Op, ex.Right)
		}
		if isFloatTy(lt) && isIntType(rt) {
			return g.cmpIntFloat(ex.Right, rt, flipCmp(ex.Op), ex.Left)
		}
		if (isIntType(lt) || lt == "f32" || lt == "f64" || lt == "flit") &&
			(isIntType(rt) || rt == "f32" || rt == "f64" || rt == "flit") {
			ty := unify(lt, rt)
			if lit, ok := ex.Right.(*IntLitExpr); ok && !lit.Unsigned && isNarrowOrUnsignedInt(lt) && intLitFitsType(lit.Val, lt) {
				ty = lt
			} else if lit, ok := ex.Left.(*IntLitExpr); ok && !lit.Unsigned && isNarrowOrUnsignedInt(rt) && intLitFitsType(lit.Val, rt) {
				ty = rt
			}
			if ty == "flit" {
				ty = "f64"
			}
			if lt != rt && lt != "flit" && rt != "flit" {
				lStr := g.coerceBinOperand(ex.Left, lt, ty, ex.Op, false)
				rStr := g.coerceBinOperand(ex.Right, rt, ty, ex.Op, true)
				return fmt.Sprintf("%s %s %s", lStr, ex.Op, rStr)
			}
		}
		// Struct pointer value comparison if both are struct values/params.
		lStr := g.exprParen(ex.Left, ex.Op)
		rStr := g.exprParenRight(ex.Right, ex.Op)
		if id, ok := ex.Left.(*IdentExpr); ok && g.ptrParams[id.Name] && g.varTypes[id.Name].Name != "Ref" {
			if _, isS := g.structs[g.varTypes[id.Name].Name]; isS {
				lStr = "(*" + id.Name + ")"
			}
		}
		if id, ok := ex.Right.(*IdentExpr); ok && g.ptrParams[id.Name] && g.varTypes[id.Name].Name != "Ref" {
			if _, isS := g.structs[g.varTypes[id.Name].Name]; isS {
				rStr = "(*" + id.Name + ")"
			}
		}
		return fmt.Sprintf("%s %s %s", lStr, ex.Op, rStr)
	}

	// Shifts (`<<`, `>>`): checked bounds [0, 64) in standalone executable Gno (`!ForVerify`).
	if ex.Op == "<<" || ex.Op == ">>" {
		if !g.opts.ForVerify {
			am := g.meaning.Arith[ex]
			if am == nil {
				g.failf("internal: missing lowered meaning for shift %q", ex.Op)
				return "0"
			}
			fnOp := "shl"
			if ex.Op == ">>" {
				fnOp = "shr"
			}
			if am.LeftType == "u64" {
				if am.RightType == "u64" {
					g.needHelpers[fnOp+"_u64"] = true
					return fmt.Sprintf("_aion_%s_u64(%s, %s)", fnOp, g.coerceNumeric(ex.Left, "u64"), g.coerceNumeric(ex.Right, "u64"))
				}
				g.needHelpers[fnOp+"_u64_s"] = true
				return fmt.Sprintf("_aion_%s_u64_s(%s, %s)", fnOp, g.coerceNumeric(ex.Left, "u64"), g.coerceNumeric(ex.Right, "i64"))
			}
			g.needHelpers[fnOp+"_i64"] = true
			res := fmt.Sprintf("_aion_%s_i64(%s, %s)", fnOp, g.coerceNumeric(ex.Left, "i64"), g.coerceNumeric(ex.Right, "i64"))
			if ty := bitType(ex.Op, ex.Left, ex.Right, lt, rt); ty != "i64" {
				return fmt.Sprintf("%s(%s)", g.gnoType(TypeRef{Name: ty}, false), res)
			}
			return res
		}
		target := bitType(ex.Op, ex.Left, ex.Right, lt, rt)
		return fmt.Sprintf("%s %s %s", g.coerceBinOperand(ex.Left, lt, target, ex.Op, false), ex.Op, g.exprParenRight(ex.Right, ex.Op))
	}

	// Bitwise `&`, `|`, `^`.
	if ex.Op == "&" || ex.Op == "|" || ex.Op == "^" {
		target := bitType(ex.Op, ex.Left, ex.Right, lt, rt)
		return fmt.Sprintf("%s %s %s", g.coerceBinOperand(ex.Left, lt, target, ex.Op, false), ex.Op, g.coerceBinOperand(ex.Right, rt, target, ex.Op, true))
	}

	// Arithmetic `+`, `-`, `*`, `/`, `%`.
	if ex.Op == "+" || ex.Op == "-" || ex.Op == "*" || ex.Op == "/" || ex.Op == "%" {
		if !g.opts.ForVerify {
			am := g.meaning.Arith[ex]
			if am == nil {
				g.failf("internal: missing lowered meaning for binary %q", ex.Op)
				return "0"
			}
			ty := am.IntType
			if am.Mode == ArithChecked {
				opName := map[string]string{"+": "add", "-": "sub", "*": "mul", "/": "div", "%": "mod"}[ex.Op]
				g.needHelpers[opName+"_"+ty] = true
				return fmt.Sprintf("_aion_%s_%s(%s, %s)", opName, ty, g.coerceNumeric(ex.Left, ty), g.coerceNumeric(ex.Right, ty))
			}
			if ty == "f32" || ty == "f64" {
				return fmt.Sprintf("%s %s %s", g.coerceBinOperand(ex.Left, lt, ty, ex.Op, false), ex.Op, g.coerceBinOperand(ex.Right, rt, ty, ex.Op, true))
			}
		} else {
			ty := unify(lt, rt)
			if lit, ok := ex.Right.(*IntLitExpr); ok && !lit.Unsigned && isNarrowOrUnsignedInt(lt) && intLitFitsType(lit.Val, lt) {
				ty = lt
			} else if lit, ok := ex.Left.(*IntLitExpr); ok && !lit.Unsigned && isNarrowOrUnsignedInt(rt) && intLitFitsType(lit.Val, rt) {
				ty = rt
			}
			if isIntType(ty) || ty == "f32" || ty == "f64" {
				return fmt.Sprintf("%s %s %s", g.coerceBinOperand(ex.Left, lt, ty, ex.Op, false), ex.Op, g.coerceBinOperand(ex.Right, rt, ty, ex.Op, true))
			}
		}
	}

	return fmt.Sprintf("%s %s %s", g.exprParen(ex.Left, ex.Op), ex.Op, g.exprParenRight(ex.Right, ex.Op))
}

func (g *gnogen) coerceBinOperand(e Expr, got, want, parentOp string, right bool) string {
	if got == want || got == "" || want == "" || got == "flit" {
		if right {
			return g.exprParenRight(e, parentOp)
		}
		return g.exprParen(e, parentOp)
	}
	if lit, ok := e.(*IntLitExpr); ok && !lit.Unsigned && isIntType(want) && intLitFitsType(lit.Val, want) {
		return g.expr(e)
	}
	return g.coerceNumeric(e, want)
}

func (g *gnogen) call(ex *CallExpr) string {
	if !g.inSpec && g.oldBindings != nil {
		if v, ok := g.oldBindings[ex]; ok {
			return v
		}
	}
	// Enum payload constructor `Enum.Variant(val)` -> `Enum{tag: Enum_tag_Variant, p_Variant: val}`
	if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
		ename := ex.Callee[:dot]
		vname := ex.Callee[dot+1:]
		if ed, ok := g.enums[ename]; ok && g.funcs[ex.Callee] == nil {
			if g.enumHasPayload(ed) {
				if len(ex.Args) == 1 {
					var pTy TypeRef
					for _, v := range ed.Variants {
						if v.Name == vname && v.HasType {
							pTy = v.Type
							break
						}
					}
					return fmt.Sprintf("%s{tag: %s_tag_%s, p_%s: %s}", ename, ename, vname, vname, g.coerceExpr(ex.Args[0].Expr, pTy))
				}
				return fmt.Sprintf("%s{tag: %s_tag_%s}", ename, ename, vname)
			}
			return fmt.Sprintf("%s_%s", ename, vname)
		}
	}
	if ex.Callee == sliceLit {
		et := g.sliceElemType(*ex.MakeType)
		var els []string
		for _, a := range ex.Args {
			els = append(els, g.coerceExpr(a.Expr, et))
		}
		return fmt.Sprintf("%s{%s}", g.gnoType(*ex.MakeType, false), strings.Join(els, ", "))
	}
	if strings.HasPrefix(ex.Callee, "make_slice_") {
		dt := strings.TrimPrefix(ex.Callee, "make_slice_")
		elemTy := g.gnoType(TypeRef{Name: "Slice", DType: dt}, false)
		sliceTy := TypeRef{Name: "Slice", DType: dt}
		if ex.MakeType != nil {
			sliceTy = *ex.MakeType
			elemTy = g.gnoType(*ex.MakeType, false)
		}
		var args []string
		args = append(args, elemTy)
		for i, a := range ex.Args {
			n := g.expr(a.Expr)
			if i == 0 {
				if !g.inSpec && !g.opts.ForVerify {
					lit, isLit := a.Expr.(*IntLitExpr)
					if !(isLit && !lit.Unsigned && lit.Val >= 0) {
						if im := g.meaning.Indexes[ex]; im != nil && im.Check != nil && im.Check.Kind == CheckMakeSliceLen {
							g.needMakeLen = true
							n = fmt.Sprintf("_aion_make_len(%s)", g.coerceNumeric(a.Expr, "i64"))
						}
					}
				}
				n = g.checkedLen(g.sliceElemType(sliceTy), n)
			}
			args = append(args, n)
		}
		return fmt.Sprintf("make(%s)", strings.Join(args, ", "))
	}
	if strings.HasPrefix(ex.Callee, "make_map:") {
		dt := strings.TrimPrefix(ex.Callee, "make_map:")
		kTy, vTy := gnoMapKeyValTypes(dt)
		if ex.MakeType != nil {
			return fmt.Sprintf("make(%s)", g.gnoType(*ex.MakeType, false))
		}
		return fmt.Sprintf("make(map[%s]%s)", kTy, vTy)
	}
	if ex.Callee == weakNew || ex.Callee == weakGet {
		g.failf("Weak[T] is unsupported in Gno lowering (native C target only)")
		return "0"
	}
	if strings.HasPrefix(ex.Callee, "idmap_") {
		g.failf("%s (IdMap) is unsupported in Gno lowering (native C target only)", ex.Callee)
		return "0"
	}
	if strings.HasPrefix(ex.Callee, "make_chan:") || strings.HasPrefix(ex.Callee, "make_mutex:") {
		g.failf("concurrency constructor %q is unsupported in Gno lowering (use --viper / emit-vpr)", ex.Callee)
		return "0"
	}
	switch ex.Callee {
	case "f32":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("float32(%s)", g.expr(ex.Args[0].Expr))
		}
	case "f64":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("float64(%s)", g.expr(ex.Args[0].Expr))
		}
	case "i64", "i32", "i16", "i8", "u64", "u32", "u16", "u8":
		if len(ex.Args) == 1 {
			arg := ex.Args[0].Expr
			if !g.inSpec && !g.opts.ForVerify {
				if cm := g.meaning.Casts[ex]; cm != nil {
					if cm.Mode == CastExactFit {
						return g.emitExactCast(arg, ex.Callee)
					}
					if cm.Mode == CastFloatToIntZero {
						return g.emitFloatToInt(g.expr(arg), cm.SrcType, ex.Callee)
					}
				}
			}
			srcKind := g.exprValKind(arg)
			argStr := g.expr(arg)
			if !g.inSpec && !g.opts.ForVerify && (srcKind == "f64" || srcKind == "f32" || srcKind == "flit") {
				return g.emitFloatToInt(argStr, srcKind, ex.Callee)
			}
			return g.emitIntCast(arg, argStr, srcKind, ex.Callee)
		}
	case "wrap_add", "wrap_sub", "wrap_mul":
		if len(ex.Args) == 2 {
			op := map[string]string{"wrap_add": "+", "wrap_sub": "-", "wrap_mul": "*"}[ex.Callee]
			var isWrapConst func(Expr) bool
			isWrapConst = func(e Expr) bool {
				if g.isGoConstExpr(e) {
					return true
				}
				if ce, ok := e.(*CallExpr); ok && len(ce.Args) == 1 {
					switch ce.Callee {
					case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
						return isWrapConst(ce.Args[0].Expr)
					}
				}
				return false
			}
			bits := func(e Expr) string {
				s, kind := g.expr(e), g.exprValKind(e)
				if g.inSpec || !isWrapConst(e) {
					return fmt.Sprintf("uint64(%s)", s)
				}
				if isWrapConst(ex.Args[0].Expr) && isWrapConst(ex.Args[1].Expr) {
					// Keep constant wrap_* operands non-constant in Go so uint64(0)-uint64(1)
					// or uint64(MAX)+uint64(1) wraps at runtime instead of failing Go's constant checker.
					if kind == "u64" || kind == "u32" || kind == "u16" || kind == "u8" {
						return fmt.Sprintf("func(v uint64) uint64 { return v }(uint64(%s))", s)
					}
					g.needHelpers["to_u64"] = true
					return fmt.Sprintf("_aion_to_u64(%s)", s)
				}
				return g.emitIntCast(e, s, kind, "u64") // Go refuses uint64(-1)
			}
			sum := fmt.Sprintf("(%s %s %s)", bits(ex.Args[0].Expr), op, bits(ex.Args[1].Expr))
			return "int64" + sum
		}
	case "len":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("int64(len(%s))", g.expr(ex.Args[0].Expr))
		}
	case "cap":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("int64(cap(%s))", g.expr(ex.Args[0].Expr))
		}
	case "is_nil":
		if len(ex.Args) == 1 {
			if g.hideNilTest(ex) {
				return "_aion_nil_test()"
			}
			return fmt.Sprintf("(%s == nil)", g.expr(ex.Args[0].Expr))
		}
	case "new":
		if len(ex.Args) == 1 {
			return g.litPtr(ex.Args[0].Expr)
		}
	case "make":
		if ex.MakeType != nil {
			ty := g.gnoType(*ex.MakeType, false)
			var args []string
			args = append(args, ty)
			for i, a := range ex.Args {
				n := g.expr(a.Expr)
				if i == 0 && ex.MakeType.Name == "Slice" {
					n = g.checkedLen(g.sliceElemType(*ex.MakeType), n)
				}
				args = append(args, n)
			}
			return fmt.Sprintf("make(%s)", strings.Join(args, ", "))
		}
	case "make_map_str_i64":
		return "make(map[string]int64)"
	case "make_map_str_str":
		return "make(map[string]string)"
	case "str_slice":
		if len(ex.Args) == 3 && !g.inSpec && !g.opts.ForVerify {
			g.needStrSlice = true
			return fmt.Sprintf("_aion_str_slice(%s, %s, %s)", g.expr(ex.Args[0].Expr), g.coerceNumeric(ex.Args[1].Expr, "i64"), g.coerceNumeric(ex.Args[2].Expr, "i64"))
		}
	case "append":
		if len(ex.Args) == 2 && !g.inSpec && !g.opts.ForVerify {
			sTy := g.exprType(ex.Args[0].Expr)
			elemTy := g.sliceElemType(sTy)
			sStr := g.expr(ex.Args[0].Expr)
			if !g.isFreshContainerExpr(ex.Args[0].Expr) && sTy.Name == "Slice" {
				sStr = g.wrapSliceClone(sStr, elemTy)
			}
			return fmt.Sprintf("append(%s, %s)", sStr, g.coerceExpr(ex.Args[1].Expr, elemTy))
		}
	case "push":
		if len(ex.Args) == 2 {
			sExpr := g.expr(ex.Args[0].Expr)
			sTy := g.exprType(ex.Args[0].Expr)
			vExpr := g.coerceExpr(ex.Args[1].Expr, g.sliceElemType(sTy))
			return fmt.Sprintf("func() int64 { %s = append(%s, %s); %sreturn int64(len(%s)) }()", sExpr, sExpr, vExpr, g.inlineAround(ex), sExpr)
		}
	case "map_set":
		if len(ex.Args) == 3 {
			mTy := g.exprType(ex.Args[0].Expr)
			kTy, vTy := g.mapKeyValTypeRefs(mTy)
			return fmt.Sprintf("func() int64 { %s[%s] = %s; %sreturn 0 }()", g.mapPlace(ex.Args[0].Expr), g.coerceExpr(ex.Args[1].Expr, kTy), g.coerceExpr(ex.Args[2].Expr, vTy), g.inlineAround(ex))
		}
	case "map_del":
		if len(ex.Args) == 2 {
			mTy := g.exprType(ex.Args[0].Expr)
			kTy, _ := g.mapKeyValTypeRefs(mTy)
			return fmt.Sprintf("func() int64 { delete(%s, %s); %sreturn 0 }()", g.expr(ex.Args[0].Expr), g.coerceExpr(ex.Args[1].Expr, kTy), g.inlineAround(ex))
		}
	case "map_get":
		if len(ex.Args) == 2 {
			mTy := g.exprType(ex.Args[0].Expr)
			if mTy.Name == "Map" {
				kTy, vTy := g.mapKeyValTypeRefs(mTy)
				var s string
				if !g.typeHasZero(vTy) && !g.inSpec {
					dt := g.mapDType(mTy)
					hName := gnoMapGetName(dt)
					g.needMapGet[hName] = [2]string{g.gnoType(kTy, false), g.gnoType(vTy, false)}
					s = fmt.Sprintf("%s(%s, %s)", hName, g.expr(ex.Args[0].Expr), g.coerceExpr(ex.Args[1].Expr, kTy))
				} else {
					s = fmt.Sprintf("%s[%s]", g.expr(ex.Args[0].Expr), g.coerceExpr(ex.Args[1].Expr, kTy))
				}
				if g.typeHasZero(vTy) && g.checksRules() && !g.fnRules.lazy[ex] && g.holdsRule(vTy) {
					s = fmt.Sprintf("%s(%s)", g.ruleFn("deep", vTy.Name), s)
				}
				return s
			}
			return fmt.Sprintf("%s[%s]", g.expr(ex.Args[0].Expr), g.expr(ex.Args[1].Expr))
		}
	case "map_has":
		if len(ex.Args) == 2 {
			mStr := g.expr(ex.Args[0].Expr)
			mTy := g.exprType(ex.Args[0].Expr)
			kStr := g.expr(ex.Args[1].Expr)
			if mTy.Name == "Map" && !g.inSpec {
				kTy, _ := g.mapKeyValTypeRefs(mTy)
				kStr = g.coerceExpr(ex.Args[1].Expr, kTy)
			}
			if g.inSpec {
				return fmt.Sprintf("has(%s, %s)", mStr, kStr)
			}
			dt := ""
			if mTy.Name == "Map" {
				dt = g.mapDType(mTy)
			}
			if dt == "" {
				dt = g.varMapTypes[mStr]
			}
			if dt == "" {
				dt = "str:i64"
			}
			g.needMapHas[dt] = true
			hName := gnoMapHasName(dt)
			return fmt.Sprintf("%s(%s, %s)", hName, mStr, kStr)
		}
	case "has", "unchanged", "ite", "owns", "reads", "ownsAll", "readsAll", "view":
		var args []string
		for _, a := range ex.Args {
			args = append(args, g.expr(a.Expr))
		}
		return fmt.Sprintf("%s(%s)", ex.Callee, strings.Join(args, ", "))
	}

	callee := g.funcs[ex.Callee]
	g.checkNotNilArgs(callee, ex)
	cm := g.meaning.Calls[ex]
	if callee != nil && callee.Recv != nil && len(ex.Args) > 0 {
		recvExpr := g.passRecvArg(ex.Args[0].Expr, callee.Params[0].Type)
		mname := ex.Callee
		if dot := strings.LastIndex(mname, "."); dot >= 0 {
			mname = mname[dot+1:]
		}
		var margs []string
		for i := 1; i < len(ex.Args); i++ {
			if g.isGhostParam(callee, i) {
				continue
			}
			if i < len(callee.Params) {
				margs = append(margs, g.passCallArg(ex.Args[i].Expr, callee.Params[i]))
			} else {
				margs = append(margs, g.expr(ex.Args[i].Expr))
			}
		}
		return g.callThen(fmt.Sprintf("%s.%s(%s)", recvExpr, mname, strings.Join(margs, ", ")), fnRets(callee), g.mutAround(callee, ex))
	}
	if out, ok := g.builtinCall(ex); ok {
		return out
	}
	var args []string
	for i, a := range ex.Args {
		if g.isGhostParam(callee, i) {
			continue
		}
		var argStr string
		if callee != nil && i < len(callee.Params) {
			argStr = g.passCallArg(a.Expr, callee.Params[i])
		} else {
			argStr = g.expr(a.Expr)
		}
		if !g.inSpec && !g.opts.ForVerify && cm != nil && cm.RefValRecvChecks != nil && cm.RefValRecvChecks[i] != nil {
			argStr = g.deref(a.Expr, argStr)
		}
		args = append(args, argStr)
	}
	if !g.inSpec && !g.opts.ForVerify && callee == nil && cm != nil && cm.NilIfaceCheck != nil {
		if dot := strings.LastIndexByte(ex.Callee, '.'); dot > 0 {
			recvName, methName := ex.Callee[:dot], ex.Callee[dot+1:]
			if it := g.varTypes[recvName].Name; g.ifaces[it] {
				g.needIfaceNonNil[it] = true
				return fmt.Sprintf("_aion_iface_%s(%s).%s(%s)", it, recvName, methName, strings.Join(args, ", "))
			}
		}
	}
	if !g.inSpec && !g.opts.ForVerify && callee != nil && cm != nil && cm.AliasRefCheck != nil {
		s := g.emitAliasRefCheckedCall(callee, args)
		return g.callThen(s, fnRets(callee), g.mutAround(callee, ex))
	}
	name := ex.Callee
	if g.opts.Complete && !g.inSpec {
		if callee != nil && callee.ExternABI != "" {
			g.lacks(fmt.Sprintf("C function %q", name))
		} else if recv, _, dotted := strings.Cut(name, "."); callee == nil && dotted && !g.ifaces[g.varTypes[recv].Name] {
			g.lacks(fmt.Sprintf("method %q", name))
		}
	}
	if callee != nil {
		name = g.gnoName(name)
	}
	s := fmt.Sprintf("%s(%s)", name, strings.Join(args, ", "))
	if callee != nil {
		return g.callThen(s, fnRets(callee), g.mutAround(callee, ex))
	}
	return s
}

func (g *gnogen) emitAliasRefCheckedCall(callee *FnDecl, args []string) string {
	var pDecls, pNames, checks []string
	var params []Param // those that have an argument in args
	for i, p := range callee.Params {
		if !g.isGhostParam(callee, i) {
			params = append(params, p)
		}
	}
	for i, p := range params {
		if i >= len(args) {
			break
		}
		nm := fmt.Sprintf("_a%d", i)
		pNames = append(pNames, nm)
		pDecls = append(pDecls, fmt.Sprintf("%s %s", nm, g.gnoParamType(p)))
	}
	msg := gnoPanicMsg(CheckAliasedRef, callee.Name)
	for i := 0; i < len(params) && i < len(args); i++ {
		if params[i].Type.Name != "Ref" {
			continue
		}
		for j := i + 1; j < len(params) && j < len(args); j++ {
			if params[j].Type.Name != "Ref" || params[i].Type.DType != params[j].Type.DType {
				continue
			}
			if params[i].Mode != ModeMut && params[j].Mode != ModeMut {
				continue
			}
			checks = append(checks, fmt.Sprintf("if _a%d != nil && _a%d == _a%d { panic(%q) }", i, i, j, msg))
		}
	}
	if len(checks) == 0 {
		return fmt.Sprintf("%s(%s)", g.gnoName(callee.Name), strings.Join(args, ", "))
	}
	var retTys []string
	for _, r := range fnRets(callee) {
		if t := g.gnoType(r, false); t != "" {
			retTys = append(retTys, t)
		}
	}
	checkStr := strings.Join(checks, "; ")
	callStr := fmt.Sprintf("%s(%s)", g.gnoName(callee.Name), strings.Join(pNames, ", "))
	if len(retTys) == 0 {
		return fmt.Sprintf("func(%s) { %s; %s }(%s)", strings.Join(pDecls, ", "), checkStr, callStr, strings.Join(args, ", "))
	}
	return fmt.Sprintf("func(%s) (%s) { %s; return %s }(%s)", strings.Join(pDecls, ", "), strings.Join(retTys, ", "), checkStr, callStr, strings.Join(args, ", "))
}

func (g *gnogen) passRecvArg(arg Expr, paramType TypeRef) string {
	if _, isStruct := g.structs[paramType.Name]; isStruct {
		switch arg.(type) {
		case *IdentExpr, *FieldExpr:
			if g.exprType(arg).Name == "Ref" {
				return g.deref(arg, g.expr(arg))
			}
			if g.wholeUse(arg, paramType, true) != "" {
				return g.passStructArg(arg, paramType)
			}
			return g.expr(arg)
		case *StructLitExpr:
			return fmt.Sprintf("(%s)", g.litPtr(arg))
		default:
			if g.exprType(arg).Name == "Ref" {
				return g.deref(arg, g.expr(arg))
			}
			return fmt.Sprintf("func(_v %s) *%s { return &_v }(%s)", paramType.Name, paramType.Name, g.expr(arg))
		}
	}
	return g.expr(arg)
}

func (g *gnogen) passCallArg(arg Expr, p Param) string {
	if _, isStruct := g.structs[p.Type.Name]; isStruct {
		return g.passStructArg(arg, p.Type)
	}
	if !g.opts.ForVerify && p.Type.Name == "Slice" && p.Mode == ModeMut {
		if id, ok := arg.(*IdentExpr); ok && g.mutSliceParams[id.Name] {
			return id.Name
		}
		return "&" + g.expr(arg)
	}
	// Non-mut slice/map passed to a function: Aion borrow checker forbids mutating non-mut
	// params directly, and any local copy inside the callee clones on copy. For scalars/values
	// we still coerce mismatched numeric types or dereference ptrParams.
	if p.Type.Name == "Map" && p.Mode == ModeMut {
		return g.mapPlace(arg)
	}
	if p.Type.Name == "Slice" || p.Type.Name == "Map" {
		return g.expr(arg)
	}
	return g.coerceExpr(arg, p.Type)
}

// mapPlace is a map that can be written to. One inside a struct starts as nil, and is made first.
func (g *gnogen) mapPlace(e Expr) string {
	ty := g.exprType(e)
	if _, plain := e.(*IdentExpr); plain || g.opts.ForVerify || ty.Name != "Map" {
		return g.expr(e)
	}
	k, v := g.mapKeyValTypeRefs(ty)
	tag := g.typeTag(k) + "_" + g.typeTag(v)
	g.needMapAt[tag] = [2]TypeRef{k, v}
	return fmt.Sprintf("_aion_map_at_%s(&%s)", tag, g.expr(e))
}

func (g *gnogen) passStructArg(arg Expr, paramType TypeRef) string {
	if id, ok := arg.(*IdentExpr); ok {
		if g.varTypes[id.Name].Name == "Ref" {
			return id.Name
		}
		if g.ptrParams[id.Name] {
			return g.checked(arg, paramType, id.Name, true)
		}
		return g.checked(arg, paramType, "&"+id.Name, true)
	}
	if g.exprType(arg).Name == "Ref" {
		return g.expr(arg)
	}
	switch a := arg.(type) {
	case *StructLitExpr:
		return g.litPtr(arg)
	case *FieldExpr:
		return g.checked(arg, paramType, "&"+g.expr(arg), true)
	case *IndexExpr:
		var bt TypeRef
		if a.BaseExpr != nil {
			bt = g.exprType(a.BaseExpr)
		} else {
			bt = g.varTypes[a.Base]
		}
		if bt.Name == "Slice" {
			return "&" + g.expr(arg)
		}
	}
	return fmt.Sprintf("func(_v %s) *%s { return &_v }(%s)", paramType.Name, paramType.Name, g.expr(arg))
}

func (g *gnogen) cloneVarTypes() map[string]TypeRef {
	out := make(map[string]TypeRef, len(g.varTypes))
	for k, v := range g.varTypes {
		out[k] = v
	}
	return out
}

func (g *gnogen) mapDType(t TypeRef) string {
	if t.DType != "" {
		return t.DType
	}
	if len(t.Inner) == 2 && t.Inner[0] != nil && t.Inner[1] != nil {
		// Keep the element of a composite key or value: "str:Ref" names no type.
		part := func(in TypeRef) string {
			if in.Name == "Ref" && in.DType != "" {
				return "Ref:" + in.DType
			}
			if in.Name == "Slice" || in.Name == "Map" {
				return g.gnoType(in, false)
			}
			return in.Name
		}
		return part(*t.Inner[0]) + ":" + part(*t.Inner[1])
	}
	return "str:i64"
}

func (g *gnogen) sliceElemType(t TypeRef) TypeRef {
	if len(t.Inner) == 1 && t.Inner[0] != nil {
		return *t.Inner[0]
	}
	if strings.HasPrefix(t.DType, "Ref:") {
		return TypeRef{Name: "Ref", DType: strings.TrimPrefix(t.DType, "Ref:")}
	}
	if t.DType != "" {
		return TypeRef{Name: t.DType}
	}
	return TypeRef{Name: "i64"}
}

func (g *gnogen) mapKeyValTypeRefs(t TypeRef) (TypeRef, TypeRef) {
	if len(t.Inner) == 2 && t.Inner[0] != nil && t.Inner[1] != nil {
		return *t.Inner[0], *t.Inner[1]
	}
	parts := strings.SplitN(t.DType, ":", 2)
	if len(parts) == 2 {
		conv := func(s string) TypeRef {
			if elem, ok := strings.CutPrefix(s, "Ref:"); ok {
				return TypeRef{Name: "Ref", DType: elem}
			}
			if elem, ok := strings.CutPrefix(s, "Slice:"); ok {
				return TypeRef{Name: "Slice", DType: elem}
			}
			return TypeRef{Name: s}
		}
		return conv(parts[0]), conv(parts[1])
	}
	return TypeRef{Name: "str"}, TypeRef{Name: "i64"}
}

func (g *gnogen) fieldTypeOf(baseTy TypeRef, field string) TypeRef {
	sname := baseTy.Name
	if sname == "Ref" {
		sname = baseTy.DType
	}
	if sd, ok := g.structs[sname]; ok {
		for _, fld := range sd.Fields {
			if fld.Name == field {
				return fld.Type
			}
		}
	}
	return TypeRef{}
}

func (g *gnogen) exprType(e Expr) TypeRef {
	if e == nil {
		return TypeRef{}
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		if ex.Unsigned {
			return TypeRef{Name: "u64"}
		}
		return TypeRef{Name: "i64"}
	case *FloatLitExpr:
		if g.file != nil && g.file.ExprTypes != nil {
			if ft, ok := g.file.ExprTypes[e]; ok && (ft.Name == "f32" || ft.Name == "f64") {
				return ft
			}
		}
		return TypeRef{Name: "f32"}
	case *BoolLitExpr:
		return TypeRef{Name: "bool"}
	case *StrLitExpr:
		return TypeRef{Name: "str"}
	case *NilLitExpr:
		return TypeRef{Name: "nil"}
	case *IdentExpr:
		if t, ok := g.varTypes[ex.Name]; ok && t.Name != "" {
			return t
		}
		if cd, ok := g.consts[ex.Name]; ok {
			if cd.Type != nil {
				return *cd.Type
			}
			if il, ok := cd.Init.(*IntLitExpr); ok && il.Unsigned {
				return TypeRef{Name: "u64"}
			}
			if cv, ok := g.constVals[ex.Name]; ok {
				switch cv.kind {
				case ckInt:
					return TypeRef{Name: "i64"}
				case ckBool:
					return TypeRef{Name: "bool"}
				case ckStr:
					return TypeRef{Name: "str"}
				case ckFloat:
					return TypeRef{Name: "f64"}
				}
			}
		}
		if ex.Name == "result" && g.curFn != nil {
			return g.curFn.RetType
		}
	case *StructLitExpr:
		return TypeRef{Name: ex.TypeName}
	case *FieldExpr:
		if id, ok := ex.X.(*IdentExpr); ok {
			if _, isE := g.enums[id.Name]; isE {
				return TypeRef{Name: id.Name}
			}
		}
		bt := g.exprType(ex.X)
		if ft := g.fieldTypeOf(bt, ex.Field); ft.Name != "" {
			return ft
		}
	case *IndexExpr:
		var bt TypeRef
		if ex.BaseExpr != nil {
			bt = g.exprType(ex.BaseExpr)
		} else {
			bt = g.varTypes[ex.Base]
		}
		if bt.Name == "Slice" {
			return g.sliceElemType(bt)
		}
		if bt.Name == "Map" {
			_, vTy := g.mapKeyValTypeRefs(bt)
			return vTy
		}
		if bt.Name == "str" {
			return TypeRef{Name: "u8"}
		}
	case *SliceExpr:
		if bt, ok := g.varTypes[ex.Base]; ok && bt.Name != "" {
			return bt
		}
	case *UnaryExpr:
		if ex.Op == "!" {
			return TypeRef{Name: "bool"}
		}
		return g.exprType(ex.X)
	case *BinaryExpr:
		switch ex.Op {
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||", "==>":
			return TypeRef{Name: "bool"}
		case "<<", ">>", "&", "|", "^":
			return TypeRef{Name: bitType(ex.Op, ex.Left, ex.Right, g.exprValKind(ex.Left), g.exprValKind(ex.Right))}
		default:
			lt := g.exprValKind(ex.Left)
			rt := g.exprValKind(ex.Right)
			if lt == "str" && rt == "str" {
				return TypeRef{Name: "str"}
			}
			ty := unify(lt, rt)
			if lit, ok := ex.Right.(*IntLitExpr); ok && !lit.Unsigned && isNarrowOrUnsignedInt(lt) && intLitFitsType(lit.Val, lt) {
				ty = lt
			} else if lit, ok := ex.Left.(*IntLitExpr); ok && !lit.Unsigned && isNarrowOrUnsignedInt(rt) && intLitFitsType(lit.Val, rt) {
				ty = rt
			}
			if ty == "flit" {
				ty = "f64"
			}
			return TypeRef{Name: ty}
		}
	case *CallExpr:
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			ename := ex.Callee[:dot]
			if _, ok := g.enums[ename]; ok {
				return TypeRef{Name: ename}
			}
		}
		if ex.Callee == sliceLit || strings.HasPrefix(ex.Callee, "make_slice_") {
			if ex.MakeType != nil {
				return *ex.MakeType
			}
			return TypeRef{Name: "Slice", DType: strings.TrimPrefix(ex.Callee, "make_slice_")}
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			if ex.MakeType != nil {
				return *ex.MakeType
			}
			return TypeRef{Name: "Map", DType: strings.TrimPrefix(ex.Callee, "make_map:")}
		}
		switch ex.Callee {
		case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64":
			return TypeRef{Name: ex.Callee}
		case "len", "cap", "push", "str_find", "str_byte", "str_to_i64", "str_cmp", "assert":
			return TypeRef{Name: "i64"}
		case "is_nil", "map_has", "str_eq":
			return TypeRef{Name: "bool"}
		case "str_slice", "i64_to_str", "str_concat", "bytes_to_str":
			return TypeRef{Name: "str"}
		case "map_keys":
			if len(ex.Args) == 1 {
				kTy, _ := g.mapKeyValTypeRefs(g.exprType(ex.Args[0].Expr))
				return TypeRef{Name: "Slice", DType: kTy.Name, Inner: []*TypeRef{&kTy}}
			}
		case "str_to_bytes":
			return TypeRef{Name: "Slice", DType: "u8"}
		case "make":
			if ex.MakeType != nil {
				return *ex.MakeType
			}
		case "make_map_str_i64":
			return TypeRef{Name: "Map", DType: "str:i64"}
		case "make_map_str_str":
			return TypeRef{Name: "Map", DType: "str:str"}
		case "new":
			if len(ex.Args) == 1 {
				if sl, ok := ex.Args[0].Expr.(*StructLitExpr); ok {
					return TypeRef{Name: "Ref", DType: sl.TypeName}
				}
				if at := g.exprType(ex.Args[0].Expr); at.Name != "" {
					return TypeRef{Name: "Ref", DType: at.Name}
				}
			}
		case "map_get":
			if len(ex.Args) == 2 {
				mTy := g.exprType(ex.Args[0].Expr)
				if mTy.Name == "Map" {
					_, vTy := g.mapKeyValTypeRefs(mTy)
					return vTy
				}
			}
		case "append":
			if len(ex.Args) >= 1 {
				return g.exprType(ex.Args[0].Expr)
			}
		case "wrap_add", "wrap_sub", "wrap_mul":
			return TypeRef{Name: "i64"}
		case "old":
			if len(ex.Args) == 1 {
				return g.exprType(ex.Args[0].Expr)
			}
		}
		if fn, ok := g.funcs[ex.Callee]; ok && fn.RetType.Name != "" {
			return fn.RetType
		}
	}
	if g.file != nil && g.file.ExprTypes != nil {
		if t, ok := g.file.ExprTypes[e]; ok {
			return t
		}
	}
	return TypeRef{}
}

// cmpIntFloat compares an integer with a float by their exact values.
func (g *gnogen) cmpIntFloat(n Expr, ty, op string, f Expr) string {
	if f64Holds(n, ty) {
		return fmt.Sprintf("float64(%s) %s float64(%s)", g.expr(n), op, g.expr(f))
	}
	if ty != "u64" {
		ty = "i64"
	}
	g.needHelpers["cmp_"+ty+"_f64"] = true
	return fmt.Sprintf("_aion_cmp_%s_f64(%s, float64(%s)) %s 0", ty, g.coerceNumeric(n, ty), g.expr(f), op)
}

func (g *gnogen) exprValKind(e Expr) string {
	if _, ok := e.(*FloatLitExpr); ok {
		return "flit"
	}
	if il, ok := e.(*IntLitExpr); ok {
		if il.Unsigned {
			return "u64"
		}
		return "i64"
	}
	return g.exprType(e).Name
}

func (g *gnogen) isUntypedGoIntExpr(e Expr) bool {
	switch ex := e.(type) {
	case *IntLitExpr:
		return !ex.Unsigned
	case *UnaryExpr:
		return (g.opts.ForVerify || ex.Op != "-") && g.isUntypedGoIntExpr(ex.X)
	case *BinaryExpr:
		return g.opts.ForVerify && g.isUntypedGoIntExpr(ex.Left) && g.isUntypedGoIntExpr(ex.Right)
	}
	return false
}

func (g *gnogen) isFreshContainerExpr(e Expr) bool {
	switch ex := e.(type) {
	case *NilLitExpr, *SliceExpr, *StructLitExpr:
		return true
	case *CallExpr:
		if strings.HasPrefix(ex.Callee, "make_slice_") || strings.HasPrefix(ex.Callee, "make_map:") {
			return true
		}
		switch ex.Callee {
		case sliceLit, "make", "make_map_str_i64", "make_map_str_str", "append", "str_to_bytes", "map_keys":
			return true
		}
		if _, ok := g.funcs[ex.Callee]; ok {
			return true
		}
	}
	return false
}

func (g *gnogen) typeNeedsDeepClone(t TypeRef, seen map[string]bool) bool {
	switch t.Name {
	case "Slice", "Map":
		return true
	}
	if sd, ok := g.structs[t.Name]; ok {
		if seen[t.Name] {
			return false
		}
		seen[t.Name] = true
		for _, fld := range sd.Fields {
			if g.typeNeedsDeepClone(fld.Type, seen) {
				return true
			}
		}
	}
	return false
}

func (g *gnogen) structNeedsClone(name string) bool {
	return g.typeNeedsDeepClone(TypeRef{Name: name}, map[string]bool{})
}

func (g *gnogen) requireStructClone(name string) string {
	if !g.needStructClone[name] {
		g.needStructClone[name] = true
		if sd, ok := g.structs[name]; ok {
			for _, fld := range sd.Fields {
				if fld.Type.Name == "Slice" {
					g.requireSliceClone(g.sliceElemType(fld.Type))
				} else if fld.Type.Name == "Map" {
					kTy, vTy := g.mapKeyValTypeRefs(fld.Type)
					g.requireMapClone(kTy, vTy)
				} else if g.structNeedsClone(fld.Type.Name) {
					g.requireStructClone(fld.Type.Name)
				}
			}
		}
	}
	return "_aion_clone_struct_" + name
}

func (g *gnogen) coerceExpr(e Expr, target TypeRef) string {
	s := g.expr(e)
	if g.inSpec || target.Name == "" {
		return s
	}
	// Dereference struct pointer params (`*Box`) when a value `Box` is expected,
	// and deep-clone structs containing slices/maps for CoW value semantics.
	if _, isStruct := g.structs[target.Name]; isStruct {
		if id, ok := e.(*IdentExpr); ok && g.ptrParams[id.Name] && g.varTypes[id.Name].Name != "Ref" {
			s = "*" + id.Name
		}
		if g.exprType(e).Name != "Ref" {
			s = g.checked(e, target, s, false)
		}
		if !g.opts.ForVerify && g.structNeedsClone(target.Name) && !g.isFreshContainerExpr(e) {
			return fmt.Sprintf("%s(%s)", g.requireStructClone(target.Name), s)
		}
		return s
	}
	if g.enums[target.Name] != nil {
		return g.checked(e, target, s, false)
	}
	// Methods take a pointer, so a struct is boxed as a pointer to its own copy.
	if from := g.exprType(e); g.ifaces[target.Name] && from.Name != "" && from.Name != target.Name && from.Name != "nil" && from.Name != "Ref" {
		if g.structs[from.Name] == nil {
			g.failf("type %q cannot implement interface %q: only structs and Ref[Struct] satisfy interfaces", from.Name, target.Name)
			return "nil"
		}
		if mfn, mname := ifaceNeedsRef(g.funcs, from.Name, g.ifaceDecls[target.Name]); mfn != nil {
			g.failf("type %q does not implement interface %q: method %q requires Ref[%s]", from.Name, target.Name, mname, from.Name)
			return "nil"
		}
		return fmt.Sprintf("func(_v %s) *%s { return &_v }(%s)", from.Name, from.Name, g.coerceExpr(e, from))
	}
	// Preserve Aion copy-on-write value semantics for slices and maps in executable Gno.
	if !g.opts.ForVerify {
		if target.Name == "Slice" && !g.isFreshContainerExpr(e) {
			return g.wrapSliceClone(s, g.sliceElemType(target))
		}
		if target.Name == "Map" && !g.isFreshContainerExpr(e) {
			kTy, vTy := g.mapKeyValTypeRefs(target)
			return g.wrapMapClone(s, kTy, vTy)
		}
	}
	gotKind := g.exprValKind(e)
	if isIntType(target.Name) {
		if gotKind == "f64" || gotKind == "f32" || gotKind == "flit" {
			if !g.opts.ForVerify {
				return g.emitFloatToInt(s, gotKind, target.Name)
			}
			return fmt.Sprintf("%s(%s)", g.gnoType(target, false), s)
		}
		if isIntType(gotKind) && gotKind != target.Name {
			if lit, ok := e.(*IntLitExpr); ok && !lit.Unsigned && intLitFitsType(lit.Val, target.Name) {
				return s
			}
			return g.emitIntCast(e, s, gotKind, target.Name)
		}
	}
	if (target.Name == "f32" || target.Name == "f64") && gotKind != "" && gotKind != "flit" && gotKind != target.Name {
		return fmt.Sprintf("%s(%s)", g.gnoType(target, false), s)
	}
	return s
}

func (g *gnogen) coerceNumeric(e Expr, want string) string {
	s := g.expr(e)
	got := g.exprValKind(e)
	if got == want || got == "" || want == "" {
		return s
	}
	if lit, ok := e.(*IntLitExpr); ok && !lit.Unsigned && isIntType(want) && intLitFitsType(lit.Val, want) {
		return s
	}
	if got == "flit" && (want == "f32" || want == "f64") {
		return s
	}
	if isIntType(want) && isIntType(got) {
		return g.emitIntCast(e, s, got, want)
	}
	return fmt.Sprintf("%s(%s)", g.gnoType(TypeRef{Name: want}, false), s)
}

// index hides a constant from Go, which refuses a negative one; here it stops the program.
// goPlainValueRe matches Go text whose evaluation cannot stop: a name or a number.
var goPlainValueRe = regexp.MustCompile(`^(-?[0-9][0-9a-fA-FxX._]*|[A-Za-z_][A-Za-z0-9_]*)$`)

// testsNil reports whether a use of a value of type t through `.` needs the nil test of C.
func (g *gnogen) testsNil(t TypeRef) bool {
	return t.Name == "Ref" && !g.inSpec && !g.opts.ForVerify
}

// deref is s, the Go text of x, with the nil test of C when x is a Ref.
func (g *gnogen) deref(x Expr, s string) string {
	t := g.exprType(x)
	if !g.testsNil(t) {
		return s
	}
	tag := g.typeTag(t)
	g.needDeref[tag] = g.gnoType(t, false)
	return fmt.Sprintf("_aion_deref_%s(%s)", tag, s)
}

func (g *gnogen) index(e Expr) string {
	s := g.expr(e)
	if lit, ok := e.(*IntLitExpr); g.inSpec || !g.isGoConstExpr(e) || ok && lit.Val >= 0 {
		return s
	}
	g.needHelpers["to_i64"] = true
	return fmt.Sprintf("_aion_to_i64(%s)", s)
}

func (g *gnogen) isGoConstExpr(e Expr) bool {
	switch ex := e.(type) {
	case *IntLitExpr, *FloatLitExpr:
		return true
	case *IdentExpr:
		_, ok := g.consts[ex.Name]
		return ok
	case *UnaryExpr:
		return g.isGoConstExpr(ex.X)
	case *BinaryExpr:
		return g.isGoConstExpr(ex.Left) && g.isGoConstExpr(ex.Right)
	}
	return false
}

func (g *gnogen) emitIntCast(arg Expr, argStr, srcKind, dstKind string) string {
	goDst := g.gnoType(TypeRef{Name: dstKind}, false)
	if g.inSpec {
		return fmt.Sprintf("%s(%s)", goDst, argStr)
	}
	// Go rejects constant narrowing or negative-to-unsigned constant conversions at compile time
	// (e.g. `int8(300)` or `uint64(-1)`), whereas Aion performs two's-complement truncation.
	// Route out-of-range constant casts through a tiny runtime conversion helper.
	if lit, ok := arg.(*IntLitExpr); ok {
		if !lit.Unsigned && intLitFitsType(lit.Val, dstKind) {
			return fmt.Sprintf("%s(%s)", goDst, argStr)
		}
		if lit.Unsigned && dstKind == "u64" {
			return argStr
		}
		if lit.Unsigned {
			g.needHelpers["u64_to_"+dstKind] = true
			return fmt.Sprintf("_aion_u64_to_%s(%s)", dstKind, argStr)
		}
		g.needHelpers["to_"+dstKind] = true
		return fmt.Sprintf("_aion_to_%s(%s)", dstKind, argStr)
	}
	if g.isGoConstExpr(arg) {
		if srcKind == "u64" {
			g.needHelpers["u64_to_"+dstKind] = true
			return fmt.Sprintf("_aion_u64_to_%s(%s)", dstKind, argStr)
		}
		g.needHelpers["to_"+dstKind] = true
		return fmt.Sprintf("_aion_to_%s(%s)", dstKind, argStr)
	}
	return fmt.Sprintf("%s(%s)", goDst, argStr)
}

func (g *gnogen) emitFloatToInt(argStr, srcKind, dstKind string) string {
	if srcKind == "f32" {
		g.needHelpers["f32_to_"+dstKind] = true
		g.requireF64ToInt(dstKind)
		return fmt.Sprintf("_aion_f32_to_%s(%s)", dstKind, argStr)
	}
	g.requireF64ToInt(dstKind)
	return fmt.Sprintf("_aion_f64_to_%s(%s)", dstKind, argStr)
}

func (g *gnogen) requireF64ToInt(dstKind string) {
	g.needHelpers["f64_to_"+dstKind] = true
	switch dstKind {
	case "i8", "i16", "i32":
		g.needHelpers["f64_to_i64"] = true
	case "u8", "u16", "u32":
		g.needHelpers["f64_to_u64"] = true
	}
}

func (g *gnogen) typeTag(t TypeRef) string {
	sanitize := func(s string) string {
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			c := s[i]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
				b.WriteByte(c)
			} else {
				b.WriteByte('_')
			}
		}
		return b.String()
	}
	switch t.Name {
	case "Slice":
		return "slice_" + g.typeTag(g.sliceElemType(t))
	case "Map":
		kTy, vTy := g.mapKeyValTypeRefs(t)
		return "map_" + g.typeTag(kTy) + "_" + g.typeTag(vTy)
	case "Ref":
		return "ref_" + sanitize(t.DType)
	default:
		if t.Name == "" {
			return "i64"
		}
		return sanitize(t.Name)
	}
}

func (g *gnogen) requireSliceClone(elemTy TypeRef) string {
	tag := g.typeTag(elemTy)
	if _, ok := g.needSliceClone[tag]; !ok {
		g.needSliceClone[tag] = elemTy
		if elemTy.Name == "Slice" {
			g.requireSliceClone(g.sliceElemType(elemTy))
		} else if elemTy.Name == "Map" {
			kTy, vTy := g.mapKeyValTypeRefs(elemTy)
			g.requireMapClone(kTy, vTy)
		} else if g.structNeedsClone(elemTy.Name) {
			g.requireStructClone(elemTy.Name)
		}
	}
	return "_aion_clone_slice_" + tag
}

func (g *gnogen) wrapSliceClone(exprStr string, elemTy TypeRef) string {
	return fmt.Sprintf("%s(%s)", g.requireSliceClone(elemTy), exprStr)
}

func (g *gnogen) requireMapClone(kTy, vTy TypeRef) string {
	tag := g.typeTag(kTy) + "_" + g.typeTag(vTy)
	if _, ok := g.needMapClone[tag]; !ok {
		g.needMapClone[tag] = [2]TypeRef{kTy, vTy}
		if vTy.Name == "Slice" {
			g.requireSliceClone(g.sliceElemType(vTy))
		} else if vTy.Name == "Map" {
			nk, nv := g.mapKeyValTypeRefs(vTy)
			g.requireMapClone(nk, nv)
		} else if g.structNeedsClone(vTy.Name) {
			g.requireStructClone(vTy.Name)
		}
	}
	return "_aion_clone_map_" + tag
}

func (g *gnogen) wrapMapClone(exprStr string, kTy, vTy TypeRef) string {
	return fmt.Sprintf("%s(%s)", g.requireMapClone(kTy, vTy), exprStr)
}

func (g *gnogen) wrapSubslice(baseStr, loStr, hiStr string, elemTy TypeRef) string {
	tag := g.typeTag(elemTy)
	if _, ok := g.needSubslice[tag]; !ok {
		g.needSubslice[tag] = elemTy
		if elemTy.Name == "Slice" {
			g.requireSliceClone(g.sliceElemType(elemTy))
		} else if elemTy.Name == "Map" {
			kTy, vTy := g.mapKeyValTypeRefs(elemTy)
			g.requireMapClone(kTy, vTy)
		} else if g.structNeedsClone(elemTy.Name) {
			g.requireStructClone(elemTy.Name)
		}
	}
	return fmt.Sprintf("_aion_subslice_%s(%s, %s, %s)", tag, baseStr, loStr, hiStr)
}

func (g *gnogen) collectOldCalls(e Expr) []*CallExpr {
	var out []*CallExpr
	var walk func(Expr)
	walk = func(n Expr) {
		if n == nil {
			return
		}
		switch x := n.(type) {
		case *UnaryExpr:
			walk(x.X)
		case *BinaryExpr:
			walk(x.Left)
			walk(x.Right)
		case *FieldExpr:
			walk(x.X)
		case *IndexExpr:
			walk(x.BaseExpr)
			walk(x.Index)
		case *SliceExpr:
			walk(x.Lo)
			walk(x.Hi)
		case *CallExpr:
			if x.Callee == "old" && len(x.Args) == 1 {
				out = append(out, x)
				return
			}
			for _, a := range x.Args {
				walk(a.Expr)
			}
		}
	}
	walk(e)
	return out
}

func (g *gnogen) emitRuntimeHelpers(buf *bytes.Buffer) {
	// Emit scalar arithmetic, shift, cast, float-to-int, and mixed-sign cmp helpers in sorted order.
	for _, h := range sortedFnNames(g.needHelpers) {
		g.emitScalarHelper(buf, h)
	}
	// Emit CoW slice clone helpers.
	if len(g.needSliceClone) > 0 {
		tags := make([]string, 0, len(g.needSliceClone))
		for k := range g.needSliceClone {
			tags = append(tags, k)
		}
		sort.Strings(tags)
		for _, tag := range tags {
			elemTy := g.needSliceClone[tag]
			goElem := g.gnoType(elemTy, false)
			fmt.Fprintf(buf, "func _aion_clone_slice_%s(s []%s) []%s {\n", tag, goElem, goElem)
			fmt.Fprintf(buf, "\tif s == nil {\n\t\treturn nil\n\t}\n")
			fmt.Fprintf(buf, "\tout := make([]%s, len(s))\n", goElem)
			if elemTy.Name == "Slice" {
				innerFn := "_aion_clone_slice_" + g.typeTag(g.sliceElemType(elemTy))
				fmt.Fprintf(buf, "\tfor i, e := range s {\n\t\tout[i] = %s(e)\n\t}\n", innerFn)
			} else if elemTy.Name == "Map" {
				nk, nv := g.mapKeyValTypeRefs(elemTy)
				innerFn := "_aion_clone_map_" + g.typeTag(nk) + "_" + g.typeTag(nv)
				fmt.Fprintf(buf, "\tfor i, e := range s {\n\t\tout[i] = %s(e)\n\t}\n", innerFn)
			} else if g.structNeedsClone(elemTy.Name) {
				fmt.Fprintf(buf, "\tfor i, e := range s {\n\t\tout[i] = _aion_clone_struct_%s(e)\n\t}\n", elemTy.Name)
			} else {
				fmt.Fprintf(buf, "\tcopy(out, s)\n")
			}
			fmt.Fprintf(buf, "\treturn out\n}\n\n")
		}
	}
	for _, tag := range sortedKeys(g.needDeref) {
		fmt.Fprintf(buf, "func _aion_deref_%s(p %s) %s {\n", tag, g.needDeref[tag], g.needDeref[tag])
		fmt.Fprintf(buf, "\tif p == nil {\n\t\tpanic(%q)\n\t}\n\treturn p\n}\n\n", gnoPanicMsg(CheckNilRef))
	}
	for _, iname := range sortedFnNames(g.needIfaceNonNil) {
		fmt.Fprintf(buf, "func _aion_iface_%s(v %s) %s {\n\tif v == nil {\n\t\tpanic(%q)\n\t}\n\treturn v\n}\n\n", iname, iname, iname, gnoPanicMsg(CheckNilInterface))
	}
	if g.needCallDepth {
		fmt.Fprintf(buf, "var _aionCallDepth int64\n\nfunc _aion_enter_call() {\n\tif _aionCallDepth >= 4096 {\n\t\tpanic(%q)\n\t}\n\t_aionCallDepth++\n}\n\nfunc _aion_exit_call() {\n\t_aionCallDepth--\n}\n\n", gnoPanicMsg(CheckRecursionLimit))
	}
	if g.needMakeLen {
		fmt.Fprintf(buf, "func _aion_make_len(n int64) int64 {\n\tif n < 0 {\n\t\tpanic(%q)\n\t}\n\treturn n\n}\n\n", gnoPanicMsg(CheckMakeSliceLen))
	}
	g.emitWideHelpers(buf)
	for _, tag := range sortedKeys(g.needMapAt) {
		k, v := g.gnoType(g.needMapAt[tag][0], false), g.gnoType(g.needMapAt[tag][1], false)
		fmt.Fprintf(buf, "func _aion_map_at_%s(p *map[%s]%s) map[%s]%s {\n", tag, k, v, k, v)
		fmt.Fprintf(buf, "\tif *p == nil {\n\t\t*p = make(map[%s]%s)\n\t}\n\treturn *p\n}\n\n", k, v)
	}
	for _, tag := range sortedKeys(g.needMapFill) {
		k, v := g.gnoType(g.needMapFill[tag][0], false), g.gnoType(g.needMapFill[tag][1], false)
		fmt.Fprintf(buf, "func _aion_map_fill_%s(m, from map[%s]%s) {\n", tag, k, v)
		fmt.Fprintf(buf, "\tfor k := range m {\n\t\tdelete(m, k)\n\t}\n\tfor k, v := range from {\n\t\tm[k] = v\n\t}\n}\n\n")
	}
	// Emit CoW map clone helpers.
	if len(g.needMapClone) > 0 {
		tags := make([]string, 0, len(g.needMapClone))
		for k := range g.needMapClone {
			tags = append(tags, k)
		}
		sort.Strings(tags)
		for _, tag := range tags {
			kv := g.needMapClone[tag]
			kGo := g.gnoType(kv[0], false)
			vGo := g.gnoType(kv[1], false)
			fmt.Fprintf(buf, "func _aion_clone_map_%s(m map[%s]%s) map[%s]%s {\n", tag, kGo, vGo, kGo, vGo)
			fmt.Fprintf(buf, "\tout := make(map[%s]%s, len(m))\n", kGo, vGo)
			if kv[1].Name == "Slice" {
				innerFn := "_aion_clone_slice_" + g.typeTag(g.sliceElemType(kv[1]))
				fmt.Fprintf(buf, "\tfor k, v := range m {\n\t\tout[k] = %s(v)\n\t}\n", innerFn)
			} else if kv[1].Name == "Map" {
				nk, nv := g.mapKeyValTypeRefs(kv[1])
				innerFn := "_aion_clone_map_" + g.typeTag(nk) + "_" + g.typeTag(nv)
				fmt.Fprintf(buf, "\tfor k, v := range m {\n\t\tout[k] = %s(v)\n\t}\n", innerFn)
			} else if g.structNeedsClone(kv[1].Name) {
				fmt.Fprintf(buf, "\tfor k, v := range m {\n\t\tout[k] = _aion_clone_struct_%s(v)\n\t}\n", kv[1].Name)
			} else {
				fmt.Fprintf(buf, "\tfor k, v := range m {\n\t\tout[k] = v\n\t}\n")
			}
			fmt.Fprintf(buf, "\treturn out\n}\n\n")
		}
	}
	// Emit CoW struct deep-clone helpers for structs containing slices/maps.
	for _, sname := range sortedFnNames(g.needNewStruct) {
		if g.opts.ForVerify {
			clauses := []string{"res != nil"}
			if sd := g.structs[sname]; sd != nil {
				for _, fld := range sd.Fields {
					clauses = append(clauses, fmt.Sprintf("owns(res.%s)", fld.Name))
				}
			}
			clauses = append(clauses, "*res == v")
			fmt.Fprintf(buf, "// @ nopanic\n// @ ensures %s\nfunc _aion_new_%s(v %s) (res *%s) {\n\treturn &v\n}\n\n", strings.Join(clauses, " && "), sname, sname, sname)
		} else {
			fmt.Fprintf(buf, "func _aion_new_%s(v %s) *%s {\n\treturn &v\n}\n\n", sname, sname, sname)
		}
	}
	for _, sname := range sortedFnNames(g.needStructClone) {
		sd := g.structs[sname]
		if sd == nil {
			continue
		}
		fmt.Fprintf(buf, "func _aion_clone_struct_%s(v %s) %s {\n", sname, sname, sname)
		for _, fld := range sd.Fields {
			if fld.Type.Name == "Slice" {
				fmt.Fprintf(buf, "\tv.%s = _aion_clone_slice_%s(v.%s)\n", fld.Name, g.typeTag(g.sliceElemType(fld.Type)), fld.Name)
			} else if fld.Type.Name == "Map" {
				nk, nv := g.mapKeyValTypeRefs(fld.Type)
				fmt.Fprintf(buf, "\tv.%s = _aion_clone_map_%s_%s(v.%s)\n", fld.Name, g.typeTag(nk), g.typeTag(nv), fld.Name)
			} else if g.structNeedsClone(fld.Type.Name) {
				fmt.Fprintf(buf, "\tv.%s = _aion_clone_struct_%s(v.%s)\n", fld.Name, fld.Type.Name, fld.Name)
			}
		}
		fmt.Fprintf(buf, "\treturn v\n}\n\n")
	}
	// Emit clamping subslice helpers.
	if len(g.needSubslice) > 0 {
		tags := make([]string, 0, len(g.needSubslice))
		for k := range g.needSubslice {
			tags = append(tags, k)
		}
		sort.Strings(tags)
		for _, tag := range tags {
			elemTy := g.needSubslice[tag]
			goElem := g.gnoType(elemTy, false)
			fmt.Fprintf(buf, "func _aion_subslice_%s(s []%s, lo, hi int64) []%s {\n", tag, goElem, goElem)
			fmt.Fprintf(buf, "\tn := int64(len(s))\n")
			fmt.Fprintf(buf, "\tif lo < 0 {\n\t\tlo = 0\n\t}\n")
			fmt.Fprintf(buf, "\tif hi > n {\n\t\thi = n\n\t}\n")
			fmt.Fprintf(buf, "\tif lo >= hi {\n\t\treturn []%s{}\n\t}\n", goElem)
			fmt.Fprintf(buf, "\tout := make([]%s, hi-lo)\n", goElem)
			if elemTy.Name == "Slice" {
				innerFn := "_aion_clone_slice_" + g.typeTag(g.sliceElemType(elemTy))
				fmt.Fprintf(buf, "\tfor i := lo; i < hi; i++ {\n\t\tout[i-lo] = %s(s[i])\n\t}\n", innerFn)
			} else if elemTy.Name == "Map" {
				nk, nv := g.mapKeyValTypeRefs(elemTy)
				innerFn := "_aion_clone_map_" + g.typeTag(nk) + "_" + g.typeTag(nv)
				fmt.Fprintf(buf, "\tfor i := lo; i < hi; i++ {\n\t\tout[i-lo] = %s(s[i])\n\t}\n", innerFn)
			} else if g.structNeedsClone(elemTy.Name) {
				fmt.Fprintf(buf, "\tfor i := lo; i < hi; i++ {\n\t\tout[i-lo] = _aion_clone_struct_%s(s[i])\n\t}\n", elemTy.Name)
			} else {
				fmt.Fprintf(buf, "\tcopy(out, s[lo:hi])\n")
			}
			fmt.Fprintf(buf, "\treturn out\n}\n\n")
		}
	}
	if g.needStrSlice {
		buf.WriteString(`func _aion_str_slice(s string, lo, hi int64) string {
	n := int64(len(s))
	if lo < 0 {
		lo = 0
	}
	if hi > n {
		hi = n
	}
	if lo >= hi {
		return ""
	}
	return s[lo:hi]
}

`)
	}
}

func (g *gnogen) emitScalarHelper(buf *bytes.Buffer, h string) {
	ov := fmt.Sprintf("%q", gnoPanicMsg(CheckIntOverflow))
	dz := fmt.Sprintf("%q", gnoPanicMsg(CheckDivZero))
	sh := fmt.Sprintf("%q", gnoPanicMsg(CheckShiftRange))
	// Checked 64-bit signed arithmetic.
	switch h {
	case "add_i64":
		fmt.Fprintf(buf, "func _aion_add_i64(a, b int64) int64 {\n\tif (b > 0 && a > 9223372036854775807-b) || (b < 0 && a < -9223372036854775808-b) {\n\t\tpanic(%s)\n\t}\n\treturn a + b\n}\n\n", ov)
		return
	case "sub_i64":
		fmt.Fprintf(buf, "func _aion_sub_i64(a, b int64) int64 {\n\tif (b < 0 && a > 9223372036854775807+b) || (b > 0 && a < -9223372036854775808+b) {\n\t\tpanic(%s)\n\t}\n\treturn a - b\n}\n\n", ov)
		return
	case "mul_i64":
		fmt.Fprintf(buf, "func _aion_mul_i64(a, b int64) int64 {\n\tif a == 0 || b == 0 {\n\t\treturn 0\n\t}\n\tif (a == -9223372036854775808 && b == -1) || (b == -9223372036854775808 && a == -1) {\n\t\tpanic(%s)\n\t}\n\tr := a * b\n\tif r/a != b {\n\t\tpanic(%s)\n\t}\n\treturn r\n}\n\n", ov, ov)
		return
	case "div_i64":
		fmt.Fprintf(buf, "func _aion_div_i64(a, b int64) int64 {\n\tif b == 0 {\n\t\tpanic(%s)\n\t}\n\tif a == -9223372036854775808 && b == -1 {\n\t\tpanic(%s)\n\t}\n\treturn a / b\n}\n\n", dz, ov)
		return
	case "mod_i64":
		fmt.Fprintf(buf, "func _aion_mod_i64(a, b int64) int64 {\n\tif b == 0 {\n\t\tpanic(%s)\n\t}\n\tif a == -9223372036854775808 && b == -1 {\n\t\treturn 0\n\t}\n\treturn a %% b\n}\n\n", dz)
		return
	case "neg_i64":
		fmt.Fprintf(buf, "func _aion_neg_i64(a int64) int64 {\n\tif a == -9223372036854775808 {\n\t\tpanic(%s)\n\t}\n\treturn -a\n}\n\n", ov)
		return
	// Checked 64-bit unsigned arithmetic.
	case "add_u64":
		fmt.Fprintf(buf, "func _aion_add_u64(a, b uint64) uint64 {\n\tr := a + b\n\tif r < a {\n\t\tpanic(%s)\n\t}\n\treturn r\n}\n\n", ov)
		return
	case "sub_u64":
		fmt.Fprintf(buf, "func _aion_sub_u64(a, b uint64) uint64 {\n\tif a < b {\n\t\tpanic(%s)\n\t}\n\treturn a - b\n}\n\n", ov)
		return
	case "mul_u64":
		fmt.Fprintf(buf, "func _aion_mul_u64(a, b uint64) uint64 {\n\tif a == 0 || b == 0 {\n\t\treturn 0\n\t}\n\tr := a * b\n\tif r/a != b {\n\t\tpanic(%s)\n\t}\n\treturn r\n}\n\n", ov)
		return
	case "div_u64":
		fmt.Fprintf(buf, "func _aion_div_u64(a, b uint64) uint64 {\n\tif b == 0 {\n\t\tpanic(%s)\n\t}\n\treturn a / b\n}\n\n", dz)
		return
	case "mod_u64":
		fmt.Fprintf(buf, "func _aion_mod_u64(a, b uint64) uint64 {\n\tif b == 0 {\n\t\tpanic(%s)\n\t}\n\treturn a %% b\n}\n\n", dz)
		return
	case "neg_u64":
		fmt.Fprintf(buf, "func _aion_neg_u64(a uint64) uint64 {\n\tif a != 0 {\n\t\tpanic(%s)\n\t}\n\treturn 0\n}\n\n", ov)
		return
	// Checked shifts.
	case "shl_i64":
		fmt.Fprintf(buf, "func _aion_shl_i64(a, b int64) int64 {\n\tif b < 0 || b >= 64 {\n\t\tpanic(%s)\n\t}\n\treturn int64(uint64(a) << uint(b))\n}\n\n", sh)
		return
	case "shr_i64":
		fmt.Fprintf(buf, "func _aion_shr_i64(a, b int64) int64 {\n\tif b < 0 || b >= 64 {\n\t\tpanic(%s)\n\t}\n\treturn a >> uint(b)\n}\n\n", sh)
		return
	case "shl_u64":
		fmt.Fprintf(buf, "func _aion_shl_u64(a, b uint64) uint64 {\n\tif b >= 64 {\n\t\tpanic(%s)\n\t}\n\treturn a << uint(b)\n}\n\n", sh)
		return
	case "shr_u64":
		fmt.Fprintf(buf, "func _aion_shr_u64(a, b uint64) uint64 {\n\tif b >= 64 {\n\t\tpanic(%s)\n\t}\n\treturn a >> uint(b)\n}\n\n", sh)
		return
	case "shl_u64_s":
		fmt.Fprintf(buf, "func _aion_shl_u64_s(a uint64, b int64) uint64 {\n\tif b < 0 || b >= 64 {\n\t\tpanic(%s)\n\t}\n\treturn a << uint(b)\n}\n\n", sh)
		return
	case "shr_u64_s":
		fmt.Fprintf(buf, "func _aion_shr_u64_s(a uint64, b int64) uint64 {\n\tif b < 0 || b >= 64 {\n\t\tpanic(%s)\n\t}\n\treturn a >> uint(b)\n}\n\n", sh)
		return
	// Mixed u64 vs signed int exact mathematical comparisons.
	case "cmp_u64_i64":
		buf.WriteString(`func _aion_cmp_u64_i64(u uint64, s int64) int64 {
	if s < 0 {
		return 1
	}
	us := uint64(s)
	if u < us {
		return -1
	}
	if u > us {
		return 1
	}
	return 0
}

`)
		return
	case "cmp_i64_f64", "cmp_u64_f64":
		typ, lo, hi := "int64", "-9223372036854775808.0", "9223372036854775808.0"
		if h == "cmp_u64_f64" {
			typ, lo, hi = "uint64", "0.0", "18446744073709551616.0"
		}
		buf.WriteString(strings.NewReplacer("NAME", "_aion_"+h, "TYPE", typ, "LOW", lo, "HIGH", hi).Replace(`// NAME is the sign of a - b without rounding; NaN when b is NaN.
func NAME(a TYPE, b float64) float64 {
	if b != b {
		return b
	}
	if b >= HIGH {
		return -1
	}
	if b < LOW {
		return 1
	}
	t := TYPE(b)
	if a < t {
		return -1
	}
	if a > t {
		return 1
	}
	return float64(t) - b
}

`))
		return
	case "cmp_i64_u64":
		buf.WriteString(`func _aion_cmp_i64_u64(s int64, u uint64) int64 {
	return -_aion_cmp_u64_i64(u, s)
}

`)
		return
	// Deterministic IEEE-754 float-to-integer conversions matching SPEC §3.4 (NaN/Inf/OOB -> 0).
	case "f64_to_i64":
		buf.WriteString(`func _aion_f64_to_i64(x float64) int64 {
	if !(x >= -9223372036854775808.0 && x < 9223372036854775808.0) {
		return 0
	}
	return int64(x)
}

`)
		return
	case "f64_to_u64":
		buf.WriteString(`func _aion_f64_to_u64(x float64) uint64 {
	if !(x >= 0.0 && x < 18446744073709551616.0) {
		return 0
	}
	return uint64(x)
}

`)
		return
	case "f64_to_i8":
		buf.WriteString(`func _aion_f64_to_i8(x float64) int8 {
	v := _aion_f64_to_i64(x)
	if v < -128 || v > 127 {
		return 0
	}
	return int8(v)
}

`)
		return
	case "f64_to_i16":
		buf.WriteString(`func _aion_f64_to_i16(x float64) int16 {
	v := _aion_f64_to_i64(x)
	if v < -32768 || v > 32767 {
		return 0
	}
	return int16(v)
}

`)
		return
	case "f64_to_i32":
		buf.WriteString(`func _aion_f64_to_i32(x float64) int32 {
	v := _aion_f64_to_i64(x)
	if v < -2147483648 || v > 2147483647 {
		return 0
	}
	return int32(v)
}

`)
		return
	case "f64_to_u8":
		buf.WriteString(`func _aion_f64_to_u8(x float64) byte {
	v := _aion_f64_to_u64(x)
	if v > 255 {
		return 0
	}
	return byte(v)
}

`)
		return
	case "f64_to_u16":
		buf.WriteString(`func _aion_f64_to_u16(x float64) uint16 {
	v := _aion_f64_to_u64(x)
	if v > 65535 {
		return 0
	}
	return uint16(v)
}

`)
		return
	case "f64_to_u32":
		buf.WriteString(`func _aion_f64_to_u32(x float64) uint32 {
	v := _aion_f64_to_u64(x)
	if v > 4294967295 {
		return 0
	}
	return uint32(v)
}

`)
		return
	}
	if strings.HasPrefix(h, "f32_to_") {
		dst := strings.TrimPrefix(h, "f32_to_")
		goDst := g.gnoType(TypeRef{Name: dst}, false)
		fmt.Fprintf(buf, "func _aion_f32_to_%s(x float32) %s {\n\treturn _aion_f64_to_%s(float64(x))\n}\n\n", dst, goDst, dst)
		return
	}
	if strings.HasPrefix(h, "to_") {
		dst := strings.TrimPrefix(h, "to_")
		goDst := g.gnoType(TypeRef{Name: dst}, false)
		fmt.Fprintf(buf, "func _aion_to_%s(v int64) %s {\n\treturn %s(v)\n}\n\n", dst, goDst, goDst)
		return
	}
	if strings.HasPrefix(h, "u64_to_") {
		dst := strings.TrimPrefix(h, "u64_to_")
		goDst := g.gnoType(TypeRef{Name: dst}, false)
		fmt.Fprintf(buf, "func _aion_u64_to_%s(v uint64) %s {\n\treturn %s(v)\n}\n\n", dst, goDst, goDst)
		return
	}
	// Checked narrow signed/unsigned arithmetic (i8, i16, i32, u8, u16, u32).
	type narrowSpec struct {
		goTy   string
		signed bool
		minV   int64
		maxV   int64
		maxU   uint64
	}
	specs := map[string]narrowSpec{
		"i8":  {"int8", true, -128, 127, 0},
		"i16": {"int16", true, -32768, 32767, 0},
		"i32": {"int32", true, -2147483648, 2147483647, 0},
		"u8":  {"byte", false, 0, 0, 255},
		"u16": {"uint16", false, 0, 0, 65535},
		"u32": {"uint32", false, 0, 0, 4294967295},
	}
	parts := strings.SplitN(h, "_", 2)
	if len(parts) == 2 {
		op, ty := parts[0], parts[1]
		if sp, ok := specs[ty]; ok {
			if sp.signed {
				switch op {
				case "add", "sub", "mul":
					sym := map[string]string{"add": "+", "sub": "-", "mul": "*"}[op]
					fmt.Fprintf(buf, "func _aion_%s_%s(a, b %s) %s {\n\tr := int64(a) %s int64(b)\n\tif r < %d || r > %d {\n\t\tpanic(%s)\n\t}\n\treturn %s(r)\n}\n\n", op, ty, sp.goTy, sp.goTy, sym, sp.minV, sp.maxV, ov, sp.goTy)
				case "div":
					fmt.Fprintf(buf, "func _aion_div_%s(a, b %s) %s {\n\tif b == 0 {\n\t\tpanic(%s)\n\t}\n\tif a == %d && b == -1 {\n\t\tpanic(%s)\n\t}\n\treturn a / b\n}\n\n", ty, sp.goTy, sp.goTy, dz, sp.minV, ov)
				case "mod":
					fmt.Fprintf(buf, "func _aion_mod_%s(a, b %s) %s {\n\tif b == 0 {\n\t\tpanic(%s)\n\t}\n\tif a == %d && b == -1 {\n\t\treturn 0\n\t}\n\treturn a %% b\n}\n\n", ty, sp.goTy, sp.goTy, dz, sp.minV)
				case "neg":
					fmt.Fprintf(buf, "func _aion_neg_%s(a %s) %s {\n\tif a == %d {\n\t\tpanic(%s)\n\t}\n\treturn -a\n}\n\n", ty, sp.goTy, sp.goTy, sp.minV, ov)
				}
			} else {
				switch op {
				case "add":
					fmt.Fprintf(buf, "func _aion_add_%s(a, b %s) %s {\n\tr := uint64(a) + uint64(b)\n\tif r > %d {\n\t\tpanic(%s)\n\t}\n\treturn %s(r)\n}\n\n", ty, sp.goTy, sp.goTy, sp.maxU, ov, sp.goTy)
				case "sub":
					fmt.Fprintf(buf, "func _aion_sub_%s(a, b %s) %s {\n\tif a < b {\n\t\tpanic(%s)\n\t}\n\treturn a - b\n}\n\n", ty, sp.goTy, sp.goTy, ov)
				case "mul":
					fmt.Fprintf(buf, "func _aion_mul_%s(a, b %s) %s {\n\tr := uint64(a) * uint64(b)\n\tif r > %d {\n\t\tpanic(%s)\n\t}\n\treturn %s(r)\n}\n\n", ty, sp.goTy, sp.goTy, sp.maxU, ov, sp.goTy)
				case "div":
					fmt.Fprintf(buf, "func _aion_div_%s(a, b %s) %s {\n\tif b == 0 {\n\t\tpanic(%s)\n\t}\n\treturn a / b\n}\n\n", ty, sp.goTy, sp.goTy, dz)
				case "mod":
					fmt.Fprintf(buf, "func _aion_mod_%s(a, b %s) %s {\n\tif b == 0 {\n\t\tpanic(%s)\n\t}\n\treturn a %% b\n}\n\n", ty, sp.goTy, sp.goTy, dz)
				case "neg":
					fmt.Fprintf(buf, "func _aion_neg_%s(a %s) %s {\n\tif a != 0 {\n\t\tpanic(%s)\n\t}\n\treturn 0\n}\n\n", ty, sp.goTy, sp.goTy, ov)
				}
			}
		}
	}
}

// sortedFnNames returns deterministic sorted function names for reporting.
func sortedFnNames(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// goDeclares gives the sign for `names := v`: Go refuses `:=` when every name is `_`.
func goDeclares(names ...string) string {
	for _, n := range names {
		if n != "_" {
			return ":="
		}
	}
	return "="
}
