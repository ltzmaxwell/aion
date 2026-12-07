package main

import (
	"bytes"
	"fmt"
	"go/format"
	"strings"
)

// emitGno lowers a checked Aion file to gofmt-clean Gno source annotated with
// ltzmaxwell/gnoprove (Viper/Silicon + Z3) `// @` verification clauses.
func emitGno(f *File) (string, error) {
	g := &gnogen{
		structs: map[string]*StructDecl{},
		funcs:   map[string]*FnDecl{},
	}
	for _, sd := range f.Structs {
		g.structs[sd.Name] = sd
	}
	for _, fn := range f.Funcs {
		g.funcs[fn.Name] = fn
	}

	var buf bytes.Buffer
	pkg := f.Package
	if pkg == "" {
		pkg = "main"
	}
	fmt.Fprintf(&buf, "package %s\n\n", pkg)

	for _, sd := range f.Structs {
		if sd.Imported {
			continue
		}
		fmt.Fprintf(&buf, "type %s struct {\n", sd.Name)
		for _, fld := range sd.Fields {
			fmt.Fprintf(&buf, "\t%s %s\n", fld.Name, g.gnoType(fld.Type, false))
		}
		buf.WriteString("}\n\n")
	}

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

	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" {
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
	structs   map[string]*StructDecl
	funcs     map[string]*FnDecl
	ptrParams map[string]bool
}

func (g *gnogen) gnoType(t TypeRef, asParam bool) string {
	switch t.Name {
	case "", "void":
		return ""
	case "i64":
		return "int64"
	case "i32":
		return "int32"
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
		case "f32":
			return "[]float32"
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
	case "Tensor":
		switch t.DType {
		case "i32":
			return "[]int32"
		case "f64":
			return "[]float64"
		default:
			return "[]float32"
		}
	}
	if _, ok := g.structs[t.Name]; ok && asParam {
		return "*" + t.Name
	}
	return t.Name
}

func (g *gnogen) emitFn(buf *bytes.Buffer, fn *FnDecl) {
	if fn.Attr == "pure" {
		buf.WriteString("// @ pure\n")
	}
	// Ownership/readability predicates derived automatically from Aion borrow modes
	for _, p := range fn.Params {
		sd, ok := g.structs[p.Type.Name]
		if !ok || len(sd.Fields) == 0 {
			continue
		}
		pred := "reads"
		if p.Mode == ModeMut {
			pred = "owns"
		}
		var clauses []string
		for _, fld := range sd.Fields {
			clauses = append(clauses, fmt.Sprintf("%s(%s.%s)", pred, p.Name, fld.Name))
		}
		fmt.Fprintf(buf, "// @ preserves %s\n", strings.Join(clauses, " && "))
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" || ct.Kind == "ensures" {
			fmt.Fprintf(buf, "// @ %s %s\n", ct.Kind, g.expr(ct.Expr))
		}
	}

	g.ptrParams = map[string]bool{}
	var params []string
	startIdx := 0
	recvStr := ""
	fnName := fn.Name
	if fn.Recv != nil && len(fn.Params) > 0 {
		r := fn.Params[0]
		if _, ok := g.structs[r.Type.Name]; ok {
			g.ptrParams[r.Name] = true
		}
		recvStr = fmt.Sprintf("(%s %s) ", r.Name, g.gnoType(r.Type, true))
		if dot := strings.LastIndex(fn.Name, "."); dot >= 0 {
			fnName = fn.Name[dot+1:]
		}
		startIdx = 1
	}
	for _, p := range fn.Params[startIdx:] {
		if _, ok := g.structs[p.Type.Name]; ok {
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

	// Bind symbolic dim parameters to slice lengths
	bound := map[string]bool{}
	for _, p := range fn.Params {
		if p.Type.Name != "Tensor" || len(p.Type.Dims) == 0 {
			continue
		}
		d := p.Type.Dims[0]
		if !bound[d] {
			bound[d] = true
			fmt.Fprintf(buf, "\t%s := int64(len(%s))\n", d, p.Name)
		}
	}

	g.block(buf, fn.Body, "\t")
	buf.WriteString("}\n\n")
}

func (g *gnogen) block(buf *bytes.Buffer, stmts []Stmt, ind string) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Type != nil {
				fmt.Fprintf(buf, "%svar %s %s = %s\n", ind, s.Name, g.gnoType(*s.Type, false), g.expr(s.Init))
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
			} else {
				fmt.Fprintf(buf, "%sreturn %s\n", ind, g.expr(s.Value))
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
			fmt.Fprintf(buf, "%sfor %s {\n", ind, g.expr(s.Cond))
			for _, inv := range s.Invariants {
				fmt.Fprintf(buf, "%s\t// @ invariant %s\n", ind, g.expr(inv.Expr))
			}
			g.block(buf, s.Body, ind+"\t")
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
			fmt.Fprintf(buf, "%s%s\n", ind, g.expr(s.Expr))
		}
	}
}

func (g *gnogen) expr(e Expr) string {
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
		return ex.Name
	case *UnaryExpr:
		return fmt.Sprintf("(%s%s)", ex.Op, g.expr(ex.X))
	case *BinaryExpr:
		return fmt.Sprintf("%s %s %s", g.exprParen(ex.Left, ex.Op), ex.Op, g.exprParen(ex.Right, ex.Op))
	case *FieldExpr:
		return fmt.Sprintf("%s.%s", g.expr(ex.X), ex.Field)
	case *IndexExpr:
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
	case "tensor_f32":
		var vals []string
		for _, a := range ex.Args {
			vals = append(vals, g.expr(a.Expr))
		}
		return fmt.Sprintf("[]float32{%s}", strings.Join(vals, ", "))
	case "tensor_zeros_f32":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("make([]float32, %s)", g.expr(ex.Args[0].Expr))
		}
	case "tensor_zeros_i32":
		if len(ex.Args) == 1 {
			return fmt.Sprintf("make([]int32, %s)", g.expr(ex.Args[0].Expr))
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
