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
	g := &gnogen{
		structs:   map[string]*StructDecl{},
		funcs:     map[string]*FnDecl{},
		consts:    map[string]*ConstDecl{},
		constVals: map[string]constVal{},
		opts:      opts,
	}
	for _, sd := range f.Structs {
		g.structs[sd.Name] = sd
	}
	for _, fn := range f.Funcs {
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
				g.markTypeRef(p.Type, keepStructs)
			}
			g.markTypeRef(fn.RetType, keepStructs)
			for _, rt := range fn.RetTypes {
				g.markTypeRef(rt, keepStructs)
			}
			for _, ct := range fn.Contracts {
				g.collectRefsExpr(ct.Expr, keepFns, keepStructs, keepConsts, &queue)
			}
			g.collectRefsStmts(fn.Body, keepFns, keepStructs, keepConsts, &queue)
		}
		// Transitively mark structs referenced by struct fields.
		changed := true
		for changed {
			changed = false
			for sname := range keepStructs {
				sd := g.structs[sname]
				if sd == nil {
					continue
				}
				for _, fld := range sd.Fields {
					before := len(keepStructs)
					g.markTypeRef(fld.Type, keepStructs)
					if len(keepStructs) > before {
						changed = true
					}
				}
			}
		}
	} else {
		for _, fn := range f.Funcs {
			if fn.Imported || fn.ExternABI != "" {
				continue
			}
			if opts.ForVerify && fn.Name == "main" && len(fn.Contracts) == 0 {
				continue
			}
			keepFns[fn.Name] = true
		}
		for _, sd := range f.Structs {
			if !sd.Imported {
				keepStructs[sd.Name] = true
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

	// Emit selected structs.
	for _, sd := range f.Structs {
		if sd.Imported || !keepStructs[sd.Name] {
			continue
		}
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

	// Emit selected functions in deterministic declaration order.
	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" || !keepFns[fn.Name] {
			continue
		}
		g.emitFn(&buf, fn)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return buf.String(), fmt.Errorf("emit-gno formatting failed: %v\n%s", err, buf.String())
	}
	return string(formatted), nil
}

type gnogen struct {
	structs       map[string]*StructDecl
	funcs         map[string]*FnDecl
	consts        map[string]*ConstDecl
	constVals     map[string]constVal
	opts          GnoEmitOptions
	ptrParams     map[string]bool
	curFn         *FnDecl
	curFramePerms []string // parameter ownership/readability clauses carried into loop invariants
	inSpec        bool
	inEnsures     bool
}

func (g *gnogen) markTypeRef(t TypeRef, keepStructs map[string]bool) {
	if _, ok := g.structs[t.Name]; ok {
		keepStructs[t.Name] = true
	}
	if t.Name == "Ref" || t.Name == "Slice" {
		dt := strings.TrimPrefix(t.DType, "Ref:")
		if _, ok := g.structs[dt]; ok {
			keepStructs[dt] = true
		}
	}
	for _, in := range t.Inner {
		if in != nil {
			g.markTypeRef(*in, keepStructs)
		}
	}
}

func (g *gnogen) collectRefsStmts(stmts []Stmt, keepFns, keepStructs, keepConsts map[string]bool, queue *[]string) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Type != nil {
				g.markTypeRef(*s.Type, keepStructs)
			}
			g.collectRefsExpr(s.Init, keepFns, keepStructs, keepConsts, queue)
		case *MultiVarDeclStmt:
			g.collectRefsExpr(s.Init, keepFns, keepStructs, keepConsts, queue)
		case *MultiAssignStmt:
			g.collectRefsExpr(s.Init, keepFns, keepStructs, keepConsts, queue)
		case *AssignStmt:
			g.collectRefsExpr(s.Value, keepFns, keepStructs, keepConsts, queue)
		case *FieldAssignStmt:
			g.collectRefsExpr(s.Value, keepFns, keepStructs, keepConsts, queue)
		case *IndexAssignStmt:
			g.collectRefsExpr(s.Index, keepFns, keepStructs, keepConsts, queue)
			g.collectRefsExpr(s.Value, keepFns, keepStructs, keepConsts, queue)
		case *ReturnStmt:
			g.collectRefsExpr(s.Value, keepFns, keepStructs, keepConsts, queue)
			for _, v := range s.Values {
				g.collectRefsExpr(v, keepFns, keepStructs, keepConsts, queue)
			}
		case *IfStmt:
			g.collectRefsExpr(s.Cond, keepFns, keepStructs, keepConsts, queue)
			g.collectRefsStmts(s.Then, keepFns, keepStructs, keepConsts, queue)
			g.collectRefsStmts(s.Else, keepFns, keepStructs, keepConsts, queue)
		case *WhileStmt:
			g.collectRefsExpr(s.Cond, keepFns, keepStructs, keepConsts, queue)
			for _, inv := range s.Invariants {
				g.collectRefsExpr(inv.Expr, keepFns, keepStructs, keepConsts, queue)
			}
			g.collectRefsStmts(s.Body, keepFns, keepStructs, keepConsts, queue)
		case *SwitchStmt:
			g.collectRefsExpr(s.Expr, keepFns, keepStructs, keepConsts, queue)
			for _, c := range s.Cases {
				for _, v := range c.Values {
					g.collectRefsExpr(v, keepFns, keepStructs, keepConsts, queue)
				}
				g.collectRefsStmts(c.Body, keepFns, keepStructs, keepConsts, queue)
			}
		case *RegionStmt:
			g.collectRefsStmts(s.Body, keepFns, keepStructs, keepConsts, queue)
		case *WithStmt:
			g.collectRefsExpr(s.Target, keepFns, keepStructs, keepConsts, queue)
			g.collectRefsStmts(s.Body, keepFns, keepStructs, keepConsts, queue)
		case *DeferStmt:
			g.collectRefsStmts([]Stmt{s.Stmt}, keepFns, keepStructs, keepConsts, queue)
		case *ExprStmt:
			g.collectRefsExpr(s.Expr, keepFns, keepStructs, keepConsts, queue)
		}
	}
}

func (g *gnogen) collectRefsExpr(e Expr, keepFns, keepStructs, keepConsts map[string]bool, queue *[]string) {
	if e == nil {
		return
	}
	switch ex := e.(type) {
	case *IdentExpr:
		if _, ok := g.consts[ex.Name]; ok {
			keepConsts[ex.Name] = true
		}
	case *UnaryExpr:
		g.collectRefsExpr(ex.X, keepFns, keepStructs, keepConsts, queue)
	case *BinaryExpr:
		g.collectRefsExpr(ex.Left, keepFns, keepStructs, keepConsts, queue)
		g.collectRefsExpr(ex.Right, keepFns, keepStructs, keepConsts, queue)
	case *FieldExpr:
		g.collectRefsExpr(ex.X, keepFns, keepStructs, keepConsts, queue)
	case *IndexExpr:
		g.collectRefsExpr(ex.BaseExpr, keepFns, keepStructs, keepConsts, queue)
		g.collectRefsExpr(ex.Index, keepFns, keepStructs, keepConsts, queue)
	case *SliceExpr:
		g.collectRefsExpr(ex.Lo, keepFns, keepStructs, keepConsts, queue)
		g.collectRefsExpr(ex.Hi, keepFns, keepStructs, keepConsts, queue)
	case *StructLitExpr:
		if _, ok := g.structs[ex.TypeName]; ok {
			keepStructs[ex.TypeName] = true
		}
		for _, fld := range ex.Fields {
			g.collectRefsExpr(fld.Value, keepFns, keepStructs, keepConsts, queue)
		}
	case *CallExpr:
		if _, ok := g.funcs[ex.Callee]; ok && !keepFns[ex.Callee] {
			keepFns[ex.Callee] = true
			*queue = append(*queue, ex.Callee)
		}
		if ex.MakeType != nil {
			g.markTypeRef(*ex.MakeType, keepStructs)
		}
		for _, a := range ex.Args {
			g.collectRefsExpr(a.Expr, keepFns, keepStructs, keepConsts, queue)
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
		if t.DType == "str:str" {
			return "map[string]string"
		}
		return "map[string]int64"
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
	if g.opts.ForVerify && fn.File != "" {
		fmt.Fprintf(buf, "// aion-loc: %s:%d\n", fn.File, fn.Span.Line)
	}
	if fn.Attr == "pure" {
		buf.WriteString("// @ pure\n")
	}

	// Ownership/readability predicates derived automatically from Aion borrow modes.
	for _, p := range fn.Params {
		if sd, ok := g.structDeclForParam(p.Type); ok && len(sd.Fields) > 0 {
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
			perm := fmt.Sprintf("readsAll(%s)", p.Name)
			if p.Mode == ModeMut {
				perm = fmt.Sprintf("ownsAll(%s)", p.Name)
			}
			g.curFramePerms = append(g.curFramePerms, fmt.Sprintf("%s && len(%s) <= cap(%s)", perm, p.Name, p.Name))
			fmt.Fprintf(buf, "// @ preserves %s\n", perm)
		}
	}

	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" || ct.Kind == "ensures" {
			g.inSpec = true
			g.inEnsures = ct.Kind == "ensures"
			exprStr := g.expr(ct.Expr)
			g.inSpec = false
			g.inEnsures = false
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
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Type != nil {
				if s.Init != nil {
					fmt.Fprintf(buf, "%svar %s %s = %s\n", ind, s.Name, g.gnoType(*s.Type, false), g.expr(s.Init))
				} else {
					fmt.Fprintf(buf, "%svar %s %s\n", ind, s.Name, g.gnoType(*s.Type, false))
				}
			} else {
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
			// gnoprove expects `// @ invariant ...` immediately ABOVE `for ... {`
			// and needs heap/slice parameter permissions carried across loop iterations.
			for _, perm := range g.curFramePerms {
				fmt.Fprintf(buf, "%s// @ invariant %s\n", ind, perm)
			}
			for _, inv := range s.Invariants {
				g.inSpec = true
				invStr := g.expr(inv.Expr)
				g.inSpec = false
				fmt.Fprintf(buf, "%s// @ invariant %s\n", ind, invStr)
			}
			fmt.Fprintf(buf, "%sfor %s {\n", ind, g.expr(s.Cond))
			g.block(buf, s.Body, ind+"\t")
			fmt.Fprintf(buf, "%s}\n", ind)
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
		case *WithStmt:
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
		return fmt.Sprintf("(%s%s)", ex.Op, g.expr(ex.X))
	case *BinaryExpr:
		return fmt.Sprintf("%s %s %s", g.exprParen(ex.Left, ex.Op), ex.Op, g.exprParen(ex.Right, ex.Op))
	case *FieldExpr:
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
	case *CallExpr:
		return g.call(ex)
	}
	return "0"
}

func opPrec(op string) int {
	switch op {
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

func (g *gnogen) exprParen(e Expr, parentOp string) string {
	if b, ok := e.(*BinaryExpr); ok && opPrec(b.Op) < opPrec(parentOp) {
		return "(" + g.expr(e) + ")"
	}
	return g.expr(e)
}

func (g *gnogen) call(ex *CallExpr) string {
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
	case "len":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("int64(len(%s))", g.expr(ex.Args[0].Expr))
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
