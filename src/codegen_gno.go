package main

import (
	"bytes"
	"fmt"
	"go/format"
	"sort"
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
	g := &gnogen{
		rootFile:    f.Path,
		structs:     map[string]*StructDecl{},
		enums:       map[string]*EnumDecl{},
		funcs:       map[string]*FnDecl{},
		consts:      map[string]*ConstDecl{},
		constVals:   map[string]constVal{},
		opts:        opts,
		needMapHas:  map[string]bool{},
		varMapTypes: map[string]string{},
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
	if len(opts.OnlyFns) > 0 {
		var queue []string
		for name := range opts.OnlyFns {
			if _, ok := g.funcs[name]; ok {
				keepFns[name] = true
				queue = append(queue, name)
			}
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			fn := g.funcs[cur]
			if fn == nil {
				continue
			}
			for _, p := range fn.Params {
				g.markTypeRef(p.Type, keepStructs, keepEnums)
			}
			g.markTypeRef(fn.RetType, keepStructs, keepEnums)
			for _, rt := range fn.RetTypes {
				g.markTypeRef(rt, keepStructs, keepEnums)
			}
			for _, ct := range fn.Contracts {
				g.collectRefsExpr(ct.Expr, keepFns, keepStructs, keepEnums, keepConsts, &queue)
			}
			g.collectRefsStmts(fn.Body, keepFns, keepStructs, keepEnums, keepConsts, &queue)
		}
		// Transitively mark structs & enums referenced by struct/enum fields and struct invariants.
		changed := true
		for changed {
			changed = false
			for sname := range keepStructs {
				sd := g.structs[sname]
				if sd == nil {
					continue
				}
				for _, fld := range sd.Fields {
					bs, be := len(keepStructs), len(keepEnums)
					g.markTypeRef(fld.Type, keepStructs, keepEnums)
					if len(keepStructs) > bs || len(keepEnums) > be {
						changed = true
					}
				}
				for _, inv := range sd.Invariants {
					bs, be, bc, bf := len(keepStructs), len(keepEnums), len(keepConsts), len(keepFns)
					g.collectRefsExpr(inv.Expr, keepFns, keepStructs, keepEnums, keepConsts, &queue)
					if len(keepStructs) > bs || len(keepEnums) > be || len(keepConsts) > bc || len(keepFns) > bf {
						changed = true
					}
				}
			}
			for ename := range keepEnums {
				ed := g.enums[ename]
				if ed == nil {
					continue
				}
				for _, v := range ed.Variants {
					if v.HasType {
						bs, be := len(keepStructs), len(keepEnums)
						g.markTypeRef(v.Type, keepStructs, keepEnums)
						if len(keepStructs) > bs || len(keepEnums) > be {
							changed = true
						}
					}
				}
			}
		}
	} else {
		for _, fn := range f.Funcs {
			if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 {
				continue
			}
			if opts.ForVerify && fn.Name == "main" && len(fn.Contracts) == 0 {
				continue
			}
			keepFns[fn.Name] = true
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
	}

	var buf bytes.Buffer
	pkg := f.Package
	if pkg == "" {
		pkg = "main"
	}
	fmt.Fprintf(&buf, "package %s\n\n", pkg)

	// Emit selected package constants.
	var emittedConsts []*ConstDecl
	for _, cd := range f.Consts {
		if cd.Imported || !keepConsts[cd.Name] {
			continue
		}
		emittedConsts = append(emittedConsts, cd)
	}
	if len(emittedConsts) > 0 {
		buf.WriteString("const (\n")
		for _, cd := range emittedConsts {
			if cv, ok := g.constVals[cd.Name]; ok {
				switch cv.kind {
				case ckInt:
					fmt.Fprintf(&buf, "\t%s int64 = %d\n", cd.Name, cv.ival)
				case ckBool:
					fmt.Fprintf(&buf, "\t%s bool = %t\n", cd.Name, cv.bval)
				case ckStr:
					fmt.Fprintf(&buf, "\t%s string = %q\n", cd.Name, cv.sval)
				case ckFloat:
					fmt.Fprintf(&buf, "\t%s float64 = %s\n", cd.Name, cv.ftext)
				}
			} else if cd.Init != nil {
				fmt.Fprintf(&buf, "\t%s int64 = %s\n", cd.Name, g.expr(cd.Init))
			}
		}
		buf.WriteString(")\n\n")
	}

	// Emit selected enums (unit-only -> int64 enum + constants; payload -> tagged struct).
	for _, ed := range f.Enums {
		if ed.Imported || len(ed.TypeParams) > 0 || !keepEnums[ed.Name] {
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
		if sd.Imported || len(sd.TypeParams) > 0 || !keepStructs[sd.Name] {
			continue
		}
		for _, inv := range sd.Invariants {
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
			if id.Imported {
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
	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" || len(fn.TypeParams) > 0 || !keepFns[fn.Name] {
			continue
		}
		g.emitFn(&fnBuf, fn)
	}
	if g.err != nil {
		return nil, g.err
	}
	// Emit verified `_aion_map_has_*` helpers for any `map_has(...)` calls encountered.
	for _, kind := range sortedFnNames(g.needMapHas) {
		kTy, vTy := gnoMapKeyValTypes(kind)
		hName := "_aion_map_has_" + strings.ReplaceAll(kind, ":", "_")
		fmt.Fprintf(&buf, "// @ nopanic\n")
		fmt.Fprintf(&buf, "// @ preserves reads(m)\n")
		fmt.Fprintf(&buf, "// @ ensures result == ite(has(m, k), int64(1), int64(0))\n")
		fmt.Fprintf(&buf, "func %s(m map[%s]%s, k %s) int64 {\n", hName, kTy, vTy, kTy)
		fmt.Fprintf(&buf, "\t_, ok := m[k]\n\tif ok {\n\t\treturn 1\n\t}\n\treturn 0\n}\n\n")
	}
	hdrSrc := buf.String()
	fnSrc := fnBuf.String()
	buf.Write(fnBuf.Bytes())

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return &GnoEmitResult{Source: buf.String()}, fmt.Errorf("emit-gno formatting failed: %v\n%s", err, buf.String())
	}
	fmtStr := string(formatted)
	sm := alignSourceMapAfterGofmt(hdrSrc, fnSrc, fmtStr, g.rawLocs)
	return &GnoEmitResult{Source: fmtStr, SourceMap: sm}, nil
}

type gnogen struct {
	rootFile      string
	structs       map[string]*StructDecl
	enums         map[string]*EnumDecl
	funcs         map[string]*FnDecl
	consts        map[string]*ConstDecl
	constVals     map[string]constVal
	opts          GnoEmitOptions
	ptrParams     map[string]bool
	curFn         *FnDecl
	curFramePerms []string // parameter ownership/readability clauses carried into loop invariants
	inSpec        bool
	inEnsures     bool
	needMapHas    map[string]bool
	varMapTypes   map[string]string // var/field -> "str:i64", "str:str", "i64:i64", etc.
	quantSubst    map[string]string // quantifier element binder -> `view(s)[k]`
	rawLocs       []rawGnoLocEntry
	err           error
}

func (g *gnogen) failf(format string, args ...any) {
	if g.err == nil {
		g.err = fmt.Errorf("emit-gno: "+format, args...)
	}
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
	conv := func(s string) string {
		switch s {
		case "str":
			return "string"
		case "i64":
			return "int64"
		case "i32":
			return "int32"
		case "u64":
			return "uint64"
		case "u8":
			return "byte"
		case "bool":
			return "bool"
		default:
			return s
		}
	}
	return conv(parts[0]), conv(parts[1])
}

func (g *gnogen) markTypeRef(t TypeRef, keepStructs, keepEnums map[string]bool) {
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
			for _, inv := range s.Invariants {
				g.collectRefsExpr(inv.Expr, keepFns, keepStructs, keepEnums, keepConsts, queue)
			}
			for _, dec := range s.Decreases {
				g.collectRefsExpr(dec.Expr, keepFns, keepStructs, keepEnums, keepConsts, queue)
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
		for _, a := range ex.Args {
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
		switch t.DType {
		case "u8":
			return "[]byte"
		case "i64":
			return "[]int64"
		case "i32":
			return "[]int32"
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
	case "Func":
		g.failf("function/closure type is unsupported in Gno lowering (use --viper / emit-vpr)")
		return "func()"
	}
	if _, ok := g.structs[t.Name]; ok && asParam {
		return "*" + t.Name
	}
	return t.Name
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
	g.curFramePerms = nil
	g.varMapTypes = map[string]string{}
	if fn.Attr == "pure" {
		buf.WriteString("// @ pure\n")
	}

	// Track parameter map types so `map_has` picks the right typed helper.
	for _, p := range fn.Params {
		if p.Type.Name == "Map" {
			dt := p.Type.DType
			if dt == "" {
				dt = "str:i64"
			}
			g.varMapTypes[p.Name] = dt
		} else if sd, ok := g.structDeclForParam(p.Type); ok {
			for _, fld := range sd.Fields {
				if fld.Type.Name == "Map" {
					dt := fld.Type.DType
					if dt == "" {
						dt = "str:i64"
					}
					g.varMapTypes[p.Name+"."+fld.Name] = dt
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
		if e == nil {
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
	for _, p := range fn.Params {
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

	g.ptrParams = map[string]bool{}
	var params []string
	startIdx := 0
	recvStr := ""
	fnName := fn.Name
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
	for _, p := range fn.Params[startIdx:] {
		if _, ok := g.structDeclForParam(p.Type); ok {
			g.ptrParams[p.Name] = true
		}
		params = append(params, fmt.Sprintf("%s %s", p.Name, g.gnoType(p.Type, true)))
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

	g.block(buf, fn.Body, "\t")
	buf.WriteString("}\n\n")
	g.curFn = nil
	g.curFramePerms = nil
}

func (g *gnogen) block(buf *bytes.Buffer, stmts []Stmt, ind string) {
	fnFile := g.rootFile
	fnName := ""
	if g.curFn != nil {
		if g.curFn.File != "" {
			fnFile = g.curFn.File
		}
		fnName = g.curFn.Name
	}
	for _, st := range stmts {
		switch s := st.(type) {
		case *WhileStmt:
			// gnoprove expects `// @ invariant ...` and `// @ decreases ...` immediately ABOVE `for ... {`
			// and needs heap/slice/map parameter permissions carried across loop iterations.
			for _, perm := range g.curFramePerms {
				fmt.Fprintf(buf, "%s// @ invariant %s\n", ind, perm)
			}
			for _, inv := range s.Invariants {
				g.inSpec = true
				invStr := g.expr(inv.Expr)
				g.inSpec = false
				g.markLine(buf, "fn", fnFile, inv.Span, "invariant", fnName)
				fmt.Fprintf(buf, "%s// @ invariant %s\n", ind, invStr)
			}
			for _, dec := range s.Decreases {
				g.inSpec = true
				decStr := g.expr(dec.Expr)
				g.inSpec = false
				g.markLine(buf, "fn", fnFile, dec.Span, "decreases", fnName)
				fmt.Fprintf(buf, "%s// @ decreases %s\n", ind, decStr)
			}
			g.markLine(buf, "fn", fnFile, s.Span, "stmt", fnName)
			fmt.Fprintf(buf, "%sfor %s {\n", ind, g.expr(s.Cond))
			g.block(buf, s.Body, ind+"\t")
			fmt.Fprintf(buf, "%s}\n", ind)
			continue
		case *ExprStmt:
			if cx, ok := s.Expr.(*CallExpr); ok && cx.Callee == "proof_assert" && len(cx.Args) == 1 {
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
				if s.Type.Name == "Map" && s.Type.DType != "" {
					g.varMapTypes[s.Name] = s.Type.DType
				}
				if s.Init != nil {
					fmt.Fprintf(buf, "%svar %s %s = %s\n", ind, s.Name, g.gnoType(*s.Type, false), g.expr(s.Init))
				} else {
					fmt.Fprintf(buf, "%svar %s %s\n", ind, s.Name, g.gnoType(*s.Type, false))
				}
			} else {
				if cx, ok := s.Init.(*CallExpr); ok {
					if cx.Callee == "make_map_str_i64" {
						g.varMapTypes[s.Name] = "str:i64"
					} else if cx.Callee == "make_map_str_str" {
						g.varMapTypes[s.Name] = "str:str"
					} else if cx.Callee == "make" && cx.MakeType != nil && cx.MakeType.Name == "Map" && cx.MakeType.DType != "" {
						g.varMapTypes[s.Name] = cx.MakeType.DType
					}
				}
				fmt.Fprintf(buf, "%s%s := %s\n", ind, s.Name, g.expr(s.Init))
			}
		case *MultiVarDeclStmt:
			fmt.Fprintf(buf, "%s%s := %s\n", ind, strings.Join(s.Names, ", "), g.expr(s.Init))
		case *MultiAssignStmt:
			fmt.Fprintf(buf, "%s%s = %s\n", ind, strings.Join(s.Names, ", "), g.expr(s.Init))
		case *AssignStmt:
			fmt.Fprintf(buf, "%s%s = %s\n", ind, s.Name, g.expr(s.Value))
		case *FieldAssignStmt:
			fmt.Fprintf(buf, "%s%s.%s = %s\n", ind, s.Base, s.Field, g.expr(s.Value))
		case *IndexAssignStmt:
			fmt.Fprintf(buf, "%s%s[%s] = %s\n", ind, s.Base, g.expr(s.Index), g.expr(s.Value))
		case *ReturnStmt:
			if len(s.Values) > 0 {
				var vs []string
				for _, v := range s.Values {
					vs = append(vs, g.expr(v))
				}
				fmt.Fprintf(buf, "%sreturn %s\n", ind, strings.Join(vs, ", "))
			} else if s.Value != nil {
				fmt.Fprintf(buf, "%sreturn %s\n", ind, g.expr(s.Value))
			} else {
				fmt.Fprintf(buf, "%sreturn\n", ind)
			}
		case *IfStmt:
			fmt.Fprintf(buf, "%sif %s {\n", ind, g.expr(s.Cond))
			g.block(buf, s.Then, ind+"\t")
			if len(s.Else) > 0 {
				fmt.Fprintf(buf, "%s} else {\n", ind)
				g.block(buf, s.Else, ind+"\t")
			}
			fmt.Fprintf(buf, "%s}\n", ind)
		case *WhileStmt:
			// gnoprove expects `// @ invariant ...` and `// @ decreases ...` immediately ABOVE `for ... {`
			// and needs heap/slice/map parameter permissions carried across loop iterations.
			for _, perm := range g.curFramePerms {
				fmt.Fprintf(buf, "%s// @ invariant %s\n", ind, perm)
			}
			for _, inv := range s.Invariants {
				g.inSpec = true
				invStr := g.expr(inv.Expr)
				g.inSpec = false
				fmt.Fprintf(buf, "%s// @ invariant %s\n", ind, invStr)
			}
			for _, dec := range s.Decreases {
				g.inSpec = true
				decStr := g.expr(dec.Expr)
				g.inSpec = false
				fmt.Fprintf(buf, "%s// @ decreases %s\n", ind, decStr)
			}
			fmt.Fprintf(buf, "%sfor %s {\n", ind, g.expr(s.Cond))
			g.block(buf, s.Body, ind+"\t")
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
			if ed != nil && g.enumHasPayload(ed) {
				fmt.Fprintf(buf, "%s_m := %s\n", ind, scrut)
				fmt.Fprintf(buf, "%sswitch _m.tag {\n", ind)
				for _, arm := range s.Arms {
					if arm.Wildcard {
						fmt.Fprintf(buf, "%sdefault:\n", ind)
					} else {
						fmt.Fprintf(buf, "%scase %s_tag_%s:\n", ind, ed.Name, arm.Variant)
						if arm.Binding != "" && arm.Binding != "_" {
							fmt.Fprintf(buf, "%s\t%s := _m.p_%s\n", ind, arm.Binding, arm.Variant)
						}
					}
					g.block(buf, arm.Body, ind+"\t")
				}
				fmt.Fprintf(buf, "%s}\n", ind)
			} else if ed != nil {
				fmt.Fprintf(buf, "%sswitch %s {\n", ind, scrut)
				for _, arm := range s.Arms {
					if arm.Wildcard {
						fmt.Fprintf(buf, "%sdefault:\n", ind)
					} else {
						fmt.Fprintf(buf, "%scase %s_%s:\n", ind, ed.Name, arm.Variant)
					}
					g.block(buf, arm.Body, ind+"\t")
				}
				fmt.Fprintf(buf, "%s}\n", ind)
			}
		case *SwitchStmt:
			if s.Expr != nil {
				fmt.Fprintf(buf, "%sswitch %s {\n", ind, g.expr(s.Expr))
			} else {
				fmt.Fprintf(buf, "%sswitch {\n", ind)
			}
			for _, c := range s.Cases {
				if c.Default {
					fmt.Fprintf(buf, "%sdefault:\n", ind)
				} else {
					var vs []string
					for _, v := range c.Values {
						vs = append(vs, g.expr(v))
					}
					fmt.Fprintf(buf, "%scase %s:\n", ind, strings.Join(vs, ", "))
				}
				g.block(buf, c.Body, ind+"\t")
			}
			fmt.Fprintf(buf, "%s}\n", ind)
		case *RegionStmt:
			fmt.Fprintf(buf, "%s{\n", ind)
			g.block(buf, s.Body, ind+"\t")
			fmt.Fprintf(buf, "%s}\n", ind)
		case *BreakStmt:
			fmt.Fprintf(buf, "%sbreak\n", ind)
		case *ContinueStmt:
			fmt.Fprintf(buf, "%scontinue\n", ind)
		case *DeferStmt:
			if es, ok := s.Stmt.(*ExprStmt); ok {
				fmt.Fprintf(buf, "%sdefer %s\n", ind, g.expr(es.Expr))
			} else {
				fmt.Fprintf(buf, "%sdefer func() {\n", ind)
				g.block(buf, []Stmt{s.Stmt}, ind+"\t")
				fmt.Fprintf(buf, "%s}()\n", ind)
			}
		case *ConstDeclStmt:
			for _, cd := range s.Decls {
				if cd.Init != nil {
					if cd.Type != nil {
						fmt.Fprintf(buf, "%sconst %s %s = %s\n", ind, cd.Name, g.gnoType(*cd.Type, false), g.expr(cd.Init))
					} else {
						fmt.Fprintf(buf, "%sconst %s = %s\n", ind, cd.Name, g.expr(cd.Init))
					}
				}
			}
		case *WithStmt:
			if s.IsMut {
				g.failf("with mut projection %q is unsupported in Gno lowering because Gno copies by value (use --viper / emit-vpr)", s.Name)
				continue
			}
			fmt.Fprintf(buf, "%s{\n%s\t%s := %s\n", ind, ind, s.Name, g.expr(s.Target))
			g.block(buf, s.Body, ind+"\t")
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
			// Lower `push(mut s, v)` to `s = append(s, v)`.
			if cx, ok := s.Expr.(*CallExpr); ok && cx.Callee == "push" && len(cx.Args) == 2 {
				sExpr := g.expr(cx.Args[0].Expr)
				vExpr := g.expr(cx.Args[1].Expr)
				fmt.Fprintf(buf, "%s%s = append(%s, %s)\n", ind, sExpr, sExpr, vExpr)
				continue
			}
			// Lower `map_set(mut m, k, v)` to `m[k] = v` and `map_del(mut m, k)` to `delete(m, k)`.
			if cx, ok := s.Expr.(*CallExpr); ok && cx.Callee == "map_set" && len(cx.Args) == 3 {
				fmt.Fprintf(buf, "%s%s[%s] = %s\n", ind, g.expr(cx.Args[0].Expr), g.expr(cx.Args[1].Expr), g.expr(cx.Args[2].Expr))
				continue
			}
			if cx, ok := s.Expr.(*CallExpr); ok && cx.Callee == "map_del" && len(cx.Args) == 2 {
				fmt.Fprintf(buf, "%sdelete(%s, %s)\n", ind, g.expr(cx.Args[0].Expr), g.expr(cx.Args[1].Expr))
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
			return fmt.Sprintf("%d", ex.UVal)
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
		return ex.Name
	case *UnaryExpr:
		if _, isBin := ex.X.(*BinaryExpr); isBin {
			return fmt.Sprintf("(%s(%s))", ex.Op, g.expr(ex.X))
		}
		return fmt.Sprintf("(%s%s)", ex.Op, g.expr(ex.X))
	case *BinaryExpr:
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
			return fmt.Sprintf("(!(%s) || (%s))", g.expr(ex.Left), g.expr(ex.Right))
		}
		return fmt.Sprintf("%s %s %s", g.exprParen(ex.Left, ex.Op), ex.Op, g.exprParenRight(ex.Right, ex.Op))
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
		return fmt.Sprintf("%s.%s", g.expr(ex.X), ex.Field)
	case *IndexExpr:
		if ex.BaseExpr != nil {
			return fmt.Sprintf("%s[%s]", g.expr(ex.BaseExpr), g.expr(ex.Index))
		}
		return fmt.Sprintf("%s[%s]", ex.Base, g.expr(ex.Index))
	case *SliceExpr:
		lo, hi := "", ""
		if ex.Lo != nil {
			lo = g.expr(ex.Lo)
		}
		if ex.Hi != nil {
			hi = g.expr(ex.Hi)
		}
		return fmt.Sprintf("%s[%s:%s]", ex.Base, lo, hi)
	case *StructLitExpr:
		var parts []string
		for _, fld := range ex.Fields {
			if fld.Name != "" {
				parts = append(parts, fmt.Sprintf("%s: %s", fld.Name, g.expr(fld.Value)))
			} else {
				parts = append(parts, g.expr(fld.Value))
			}
		}
		return fmt.Sprintf("%s{%s}", ex.TypeName, strings.Join(parts, ", "))
	case *FnLitExpr:
		g.failf("function literal / closure is unsupported in Gno lowering (use --viper / emit-vpr)")
		return "0"
	case *CallExpr:
		return g.call(ex)
	}
	return "0"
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
	case "+", "-":
		return 4
	case "*", "/", "%":
		return 5
	}
	return 6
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
	if b, ok := e.(*BinaryExpr); ok && opPrec(b.Op) < opPrec(parentOp) {
		return "(" + g.expr(e) + ")"
	}
	return g.expr(e)
}

func (g *gnogen) exprParenRight(e Expr, parentOp string) string {
	if b, ok := e.(*BinaryExpr); ok && opPrec(b.Op) <= opPrec(parentOp) {
		return "(" + g.expr(e) + ")"
	}
	return g.expr(e)
}

func (g *gnogen) call(ex *CallExpr) string {
	// Enum payload constructor `Enum.Variant(val)` -> `Enum{tag: Enum_tag_Variant, v_Variant: val}`
	if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
		ename := ex.Callee[:dot]
		vname := ex.Callee[dot+1:]
		if ed, ok := g.enums[ename]; ok {
			if g.enumHasPayload(ed) {
				if len(ex.Args) == 1 {
					return fmt.Sprintf("%s{tag: %s_tag_%s, p_%s: %s}", ename, ename, vname, vname, g.expr(ex.Args[0].Expr))
				}
				return fmt.Sprintf("%s{tag: %s_tag_%s}", ename, ename, vname)
			}
			return fmt.Sprintf("%s_%s", ename, vname)
		}
	}
	if strings.HasPrefix(ex.Callee, "make_slice_") {
		dt := strings.TrimPrefix(ex.Callee, "make_slice_")
		elemTy := g.gnoType(TypeRef{Name: "Slice", DType: dt}, false)
		if ex.MakeType != nil {
			elemTy = g.gnoType(*ex.MakeType, false)
		}
		var args []string
		args = append(args, elemTy)
		for _, a := range ex.Args {
			args = append(args, g.expr(a.Expr))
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
	case "i64":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("int64(%s)", g.expr(ex.Args[0].Expr))
		}
	case "i32":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("int32(%s)", g.expr(ex.Args[0].Expr))
		}
	case "i16":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("int16(%s)", g.expr(ex.Args[0].Expr))
		}
	case "i8":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("int8(%s)", g.expr(ex.Args[0].Expr))
		}
	case "u64":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("uint64(%s)", g.expr(ex.Args[0].Expr))
		}
	case "u32":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("uint32(%s)", g.expr(ex.Args[0].Expr))
		}
	case "u16":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("uint16(%s)", g.expr(ex.Args[0].Expr))
		}
	case "u8":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("byte(%s)", g.expr(ex.Args[0].Expr))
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
			return fmt.Sprintf("(%s == nil)", g.expr(ex.Args[0].Expr))
		}
	case "new":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("&%s", g.expr(ex.Args[0].Expr))
		}
	case "make":
		if ex.MakeType != nil {
			ty := g.gnoType(*ex.MakeType, false)
			var args []string
			args = append(args, ty)
			for _, a := range ex.Args {
				args = append(args, g.expr(a.Expr))
			}
			return fmt.Sprintf("make(%s)", strings.Join(args, ", "))
		}
	case "make_map_str_i64":
		return "make(map[string]int64)"
	case "make_map_str_str":
		return "make(map[string]string)"
	case "map_get":
		if len(ex.Args) == 2 {
			return fmt.Sprintf("%s[%s]", g.expr(ex.Args[0].Expr), g.expr(ex.Args[1].Expr))
		}
	case "map_has":
		if len(ex.Args) == 2 {
			mStr := g.expr(ex.Args[0].Expr)
			kStr := g.expr(ex.Args[1].Expr)
			if g.inSpec {
				return fmt.Sprintf("ite(has(%s, %s), int64(1), int64(0))", mStr, kStr)
			}
			dt := g.varMapTypes[mStr]
			if dt == "" {
				dt = "str:i64"
			}
			g.needMapHas[dt] = true
			hName := "_aion_map_has_" + strings.ReplaceAll(dt, ":", "_")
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
	if callee != nil && callee.Recv != nil && len(ex.Args) > 0 {
		recvExpr := g.expr(ex.Args[0].Expr)
		mname := ex.Callee
		if dot := strings.LastIndex(mname, "."); dot >= 0 {
			mname = mname[dot+1:]
		}
		var margs []string
		for i := 1; i < len(ex.Args); i++ {
			s := g.expr(ex.Args[i].Expr)
			if i < len(callee.Params) {
				if _, isStruct := g.structs[callee.Params[i].Type.Name]; isStruct {
					if id, ok := ex.Args[i].Expr.(*IdentExpr); ok && !g.ptrParams[id.Name] {
						s = "&" + s
					}
				}
			}
			margs = append(margs, s)
		}
		return fmt.Sprintf("%s.%s(%s)", recvExpr, mname, strings.Join(margs, ", "))
	}
	var args []string
	for i, a := range ex.Args {
		s := g.expr(a.Expr)
		if callee != nil && i < len(callee.Params) {
			if _, isStruct := g.structs[callee.Params[i].Type.Name]; isStruct {
				if id, ok := a.Expr.(*IdentExpr); ok && !g.ptrParams[id.Name] {
					s = "&" + s
				}
			}
		}
		args = append(args, s)
	}
	return fmt.Sprintf("%s(%s)", ex.Callee, strings.Join(args, ", "))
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
