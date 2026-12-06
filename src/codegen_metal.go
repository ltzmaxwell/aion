package main

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// emitMetal lowers each @kernel fn to an Apple Metal Shading Language kernel
// run by one threadgroup. @local tensor params are staged into `threadgroup`
// memory; scalar code runs redundantly (uniformly) on every thread, canonical
// element-wise loops are strided across threads, and any other store is done
// by thread 0 between barriers. Tensor locals become thread-private arrays.
func emitMetal(f *File) (string, error) {
	var buf bytes.Buffer
	buf.WriteString("#include <metal_stdlib>\nusing namespace metal;\n")
	for _, fn := range f.Funcs {
		if fn.Attr != "kernel" {
			continue
		}
		g := &metalGen{fn: fn, buf: &buf, tens: map[string]TypeRef{}}
		if err := g.kernel(); err != nil {
			return "", fmt.Errorf("emit-metal: @kernel %s: %v", fn.Name, err)
		}
	}
	return buf.String(), nil
}

type metalGen struct {
	fn   *FnDecl
	buf  *bytes.Buffer
	tens map[string]TypeRef // tensor params and locals
	ind  string
	par  bool // inside a thread-strided element-wise loop
}

const metalBarrier = "threadgroup_barrier(mem_flags::mem_threadgroup | mem_flags::mem_device);"

func metalScalar(ty string) (string, error) {
	switch ty {
	case "f32":
		return "float", nil
	case "i64":
		return "long", nil
	case "bool":
		return "bool", nil
	}
	return "", fmt.Errorf("type %s has no Metal lowering", ty)
}

func (g *metalGen) line(format string, a ...any) {
	fmt.Fprintf(g.buf, "%s%s\n", g.ind, fmt.Sprintf(format, a...))
}

func (g *metalGen) kernel() error {
	fn := g.fn
	if fn.RetType.Name != "" {
		return fmt.Errorf("kernels must not return a value")
	}
	var params, local []string
	slot := 0
	for _, p := range fn.Params {
		if p.Type.Name == "Tensor" {
			if p.Type.DType != "f32" || len(p.Type.Dims) != 1 {
				return fmt.Errorf("tensor %s: only rank-1 Tensor[f32] is lowered", p.Name)
			}
			g.tens[p.Name] = p.Type
			cv := "const "
			if p.Mode == ModeMut {
				cv = ""
			}
			name := p.Name
			if p.Type.Mem == "local" {
				name += "_dev"
				local = append(local, p.Name)
			}
			params = append(params, fmt.Sprintf("device %sfloat* %s [[buffer(%d)]]", cv, name, slot))
		} else {
			ty, err := metalScalar(valTy(p.Type))
			if err != nil {
				return err
			}
			params = append(params, fmt.Sprintf("constant %s& %s [[buffer(%d)]]", ty, p.Name, slot))
		}
		slot++
	}
	for _, d := range fn.DimParams {
		params = append(params, fmt.Sprintf("constant long& %s [[buffer(%d)]]", d, slot))
		slot++
	}
	for i, t := range local {
		params = append(params, fmt.Sprintf("threadgroup float* %s [[threadgroup(%d)]]", t, i))
	}
	params = append(params, "uint tid [[thread_index_in_threadgroup]]", "uint ntid [[threads_per_threadgroup]]")
	fmt.Fprintf(g.buf, "\n// %s: one threadgroup per call; @local tensors live in threadgroup memory.\n", fn.Name)
	for _, c := range fn.Contracts {
		fmt.Fprintf(g.buf, "// %s %s (checked on the host)\n", c.Kind, g.exprOr(c.Expr))
	}
	fmt.Fprintf(g.buf, "kernel void %s(\n    %s)\n{\n", fn.Name, strings.Join(params, ",\n    "))
	g.ind = "    "
	for _, t := range local {
		d := g.tens[t].Dims[0]
		g.line("for (long i_ = long(tid); i_ < %s; i_ += long(ntid)) %s[i_] = %s_dev[i_];", d, t, t)
	}
	if len(local) > 0 {
		g.line("%s", metalBarrier)
	}
	if err := g.block(fn.Body); err != nil {
		return err
	}
	if len(local) > 0 {
		g.line("%s", metalBarrier)
	}
	for _, p := range fn.Params {
		if p.Type.Mem == "local" && p.Mode == ModeMut {
			g.line("for (long i_ = long(tid); i_ < %s; i_ += long(ntid)) %s_dev[i_] = %s[i_];", p.Type.Dims[0], p.Name, p.Name)
		}
	}
	g.buf.WriteString("}\n")
	return nil
}

func (g *metalGen) exprOr(e Expr) string {
	s, err := g.expr(e)
	if err != nil {
		return "?"
	}
	return s
}

func (g *metalGen) block(stmts []Stmt) error {
	for i, st := range stmts {
		var prev Stmt
		if i > 0 {
			prev = stmts[i-1]
		}
		if err := g.stmt(st, prev); err != nil {
			return err
		}
	}
	return nil
}

func (g *metalGen) nested(stmts []Stmt) error {
	outer := g.ind
	g.ind += "    "
	err := g.block(stmts)
	g.ind = outer
	return err
}

func (g *metalGen) stmt(st Stmt, prev Stmt) error {
	switch s := st.(type) {
	case *VarDeclStmt:
		if c, ok := s.Init.(*CallExpr); ok && c.Callee == "tensor_zeros_f32" {
			n, ok := c.Args[0].Expr.(*IntLitExpr)
			if !ok {
				return fmt.Errorf("tensor local %s needs a constant length", s.Name)
			}
			g.tens[s.Name] = TypeRef{Name: "Tensor", DType: "f32"}
			g.line("float %s[%d] = {};", s.Name, n.Val)
			return nil
		}
		ty := "auto"
		if s.Type != nil {
			t, err := metalScalar(valTy(*s.Type))
			if err != nil {
				return err
			}
			ty = t
		} else if _, ok := s.Init.(*IntLitExpr); ok {
			ty = "long"
		}
		v, err := g.expr(s.Init)
		if err != nil {
			return err
		}
		if !s.Mutable {
			ty = "const " + ty
		}
		g.line("%s %s = %s;", ty, s.Name, v)
	case *AssignStmt:
		v, err := g.expr(s.Value)
		if err != nil {
			return err
		}
		g.line("%s = %s;", s.Name, v)
	case *IndexAssignStmt:
		idx, err := g.expr(s.Index)
		if err != nil {
			return err
		}
		v, err := g.expr(s.Value)
		if err != nil {
			return err
		}
		if _, ok := g.tens[s.Base]; !ok {
			return fmt.Errorf("unknown tensor %q", s.Base)
		}
		if g.par || g.private(s.Base) {
			g.line("%s[%s] = %s;", s.Base, idx, v)
			return nil
		}
		// Shared store: every thread computes v, thread 0 writes it between barriers.
		g.line("{")
		g.line("    const float v_ = %s;", v)
		g.line("    %s", metalBarrier)
		g.line("    if (tid == 0) %s[%s] = v_;", s.Base, idx)
		g.line("    %s", metalBarrier)
		g.line("}")
	case *WhileStmt:
		if iv, n, ok := g.elementwise(s, prev); ok {
			g.line("for (%s = long(tid); %s < %s; %s += long(ntid)) {", iv, iv, n, iv)
			g.par = true
			err := g.nested(s.Body[:len(s.Body)-1])
			g.par = false
			if err != nil {
				return err
			}
			g.line("}")
			g.line("%s", metalBarrier)
			g.line("%s = %s;", iv, n)
			return nil
		}
		if !g.par {
			if iv, n, acc, lets, rhs, ok := g.reduction(s, prev); ok {
				g.line("{")
				g.line("    threadgroup float _aion_red[256];")
				g.line("    float _aion_p = 0.0f;")
				g.line("    for (%s = long(tid); %s < %s; %s += long(ntid)) {", iv, iv, n, iv)
				outer := g.ind
				g.ind += "        "
				for _, ls := range lets {
					if err := g.stmt(ls, nil); err != nil {
						g.ind = outer
						return err
					}
				}
				g.line("_aion_p += %s;", rhs)
				g.ind = outer
				g.line("    }")
				g.line("    _aion_red[tid] = _aion_p;")
				g.line("    threadgroup_barrier(mem_flags::mem_threadgroup);")
				g.line("    for (uint _s = ntid >> 1; _s > 0; _s >>= 1) {")
				g.line("        if (tid < _s) _aion_red[tid] += _aion_red[tid + _s];")
				g.line("        threadgroup_barrier(mem_flags::mem_threadgroup);")
				g.line("    }")
				g.line("    %s += _aion_red[0];", acc)
				g.line("    threadgroup_barrier(mem_flags::mem_threadgroup);")
				g.line("    %s = %s;", iv, n)
				g.line("}")
				return nil
			}
		}
		c, err := g.expr(s.Cond)
		if err != nil {
			return err
		}
		g.line("while (%s) {", c)
		if err := g.nested(s.Body); err != nil {
			return err
		}
		g.line("}")
	case *IfStmt:
		c, err := g.expr(s.Cond)
		if err != nil {
			return err
		}
		g.line("if (%s) {", c)
		if err := g.nested(s.Then); err != nil {
			return err
		}
		if len(s.Else) > 0 {
			g.line("} else {")
			if err := g.nested(s.Else); err != nil {
				return err
			}
		}
		g.line("}")
	case *RegionStmt:
		g.line("{")
		if err := g.nested(s.Body); err != nil {
			return err
		}
		g.line("}")
	case *ExprStmt:
		v, err := g.expr(s.Expr)
		if err != nil {
			return err
		}
		g.line("%s;", v)
	default:
		return fmt.Errorf("statement %T has no Metal lowering", st)
	}
	return nil
}

// private reports whether tensor t is a thread-private local array.
func (g *metalGen) private(t string) bool {
	for _, p := range g.fn.Params {
		if p.Name == t {
			return false
		}
	}
	return true
}

// elementwise matches `iv = 0; while iv < N { lets / t[iv] = ...; iv = iv + 1 }`
// where every shared tensor it stores is touched only at [iv]: safe to stride across threads.
func (g *metalGen) elementwise(s *WhileStmt, prev Stmt) (string, string, bool) {
	c, ok := s.Cond.(*BinaryExpr)
	if !ok || c.Op != "<" {
		return "", "", false
	}
	iv, ok := c.Left.(*IdentExpr)
	if !ok || prev == nil || !isZeroInit(prev, iv.Name) {
		return "", "", false
	}
	k := len(s.Body)
	if k < 2 || !isIncrement(s.Body[k-1], iv.Name) {
		return "", "", false
	}
	n, err := g.expr(c.Right)
	if err != nil {
		return "", "", false
	}
	written := map[string]bool{}
	for _, st := range s.Body[:k-1] {
		switch b := st.(type) {
		case *VarDeclStmt:
			if b.Mutable {
				return "", "", false
			}
		case *IndexAssignStmt:
			if id, ok := b.Index.(*IdentExpr); !ok || id.Name != iv.Name || g.private(b.Base) {
				return "", "", false
			}
			written[b.Base] = true
		default:
			return "", "", false
		}
	}
	ok = true
	var check func(e Expr)
	check = func(e Expr) {
		switch ex := e.(type) {
		case *IndexExpr:
			if id, isIV := ex.Index.(*IdentExpr); written[ex.Base] && (!isIV || id.Name != iv.Name) {
				ok = false
			}
			check(ex.Index)
		case *BinaryExpr:
			check(ex.Left)
			check(ex.Right)
		case *UnaryExpr:
			check(ex.X)
		case *CallExpr:
			for _, a := range ex.Args {
				check(a.Expr)
			}
		}
	}
	for _, st := range s.Body[:k-1] {
		switch b := st.(type) {
		case *VarDeclStmt:
			check(b.Init)
		case *IndexAssignStmt:
			check(b.Value)
		}
	}
	return iv.Name, n, ok && len(written) > 0
}

// reduction matches `iv = 0; while iv < N { (lets...); acc = acc + E; iv = iv + 1 }`
// so emit-metal can lower it to a parallel threadgroup tree-sum reduction.
func (g *metalGen) reduction(s *WhileStmt, prev Stmt) (string, string, string, []Stmt, string, bool) {
	c, ok := s.Cond.(*BinaryExpr)
	if !ok || c.Op != "<" {
		return "", "", "", nil, "", false
	}
	iv, ok := c.Left.(*IdentExpr)
	if !ok || prev == nil || !isZeroInit(prev, iv.Name) {
		return "", "", "", nil, "", false
	}
	k := len(s.Body)
	if k < 2 || !isIncrement(s.Body[k-1], iv.Name) {
		return "", "", "", nil, "", false
	}
	n, err := g.expr(c.Right)
	if err != nil {
		return "", "", "", nil, "", false
	}
	var lets []Stmt
	acc, rhs := "", ""
	for _, st := range s.Body[:k-1] {
		switch b := st.(type) {
		case *VarDeclStmt:
			if b.Mutable {
				return "", "", "", nil, "", false
			}
			lets = append(lets, b)
		case *AssignStmt:
			if acc != "" || b.Name == iv.Name {
				return "", "", "", nil, "", false
			}
			if _, isTens := g.tens[b.Name]; isTens {
				return "", "", "", nil, "", false
			}
			bin, ok := b.Value.(*BinaryExpr)
			if !ok || bin.Op != "+" {
				return "", "", "", nil, "", false
			}
			lid, lok := bin.Left.(*IdentExpr)
			if !lok || lid.Name != b.Name {
				return "", "", "", nil, "", false
			}
			r, err := g.expr(bin.Right)
			if err != nil {
				return "", "", "", nil, "", false
			}
			acc, rhs = b.Name, r
		default:
			return "", "", "", nil, "", false
		}
	}
	if acc == "" {
		return "", "", "", nil, "", false
	}
	return iv.Name, n, acc, lets, rhs, true
}

func (g *metalGen) expr(e Expr) (string, error) {
	switch ex := e.(type) {
	case *IntLitExpr:
		return strconv.FormatInt(ex.Val, 10), nil
	case *FloatLitExpr:
		s := strconv.FormatFloat(ex.Val, 'g', -1, 32)
		if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		return s + "f", nil
	case *IdentExpr:
		return ex.Name, nil
	case *UnaryExpr:
		x, err := g.expr(ex.X)
		return fmt.Sprintf("(%s%s)", ex.Op, x), err
	case *IndexExpr:
		if _, ok := g.tens[ex.Base]; !ok {
			return "", fmt.Errorf("unknown tensor %q", ex.Base)
		}
		i, err := g.expr(ex.Index)
		return fmt.Sprintf("%s[%s]", ex.Base, i), err
	case *BinaryExpr:
		l, err := g.expr(ex.Left)
		if err != nil {
			return "", err
		}
		r, err := g.expr(ex.Right)
		return fmt.Sprintf("(%s %s %s)", l, ex.Op, r), err
	case *CallExpr:
		var args []string
		for _, a := range ex.Args {
			s, err := g.expr(a.Expr)
			if err != nil {
				return "", err
			}
			args = append(args, s)
		}
		switch ex.Callee {
		case "rsqrt", "sqrt", "exp", "log", "cos", "sin":
			if len(args) == 1 {
				return fmt.Sprintf("%s(float(%s))", ex.Callee, args[0]), nil
			}
		case "pow":
			if len(args) == 2 {
				return fmt.Sprintf("pow(float(%s), float(%s))", args[0], args[1]), nil
			}
		case "f32":
			if len(args) == 1 {
				return fmt.Sprintf("float(%s)", args[0]), nil
			}
		case "i64":
			if len(args) == 1 {
				return fmt.Sprintf("long(%s)", args[0]), nil
			}
		}
		return "", fmt.Errorf("call to %q has no Metal lowering", ex.Callee)
	}
	return "", fmt.Errorf("expression %T has no Metal lowering", e)
}
