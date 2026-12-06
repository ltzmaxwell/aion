package main

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// emitMLIR emits textual MLIR (func/arith/math/memref/linalg/cf) ready for
// mlir-opt and lowering to LLVM CPU, NVVM, Metal, or AscendNPU-IR (BiShengIR).
// Fns in the structured subset are lowered fully: canonical counted loops
// `while i < D { ...; i = i + 1 }` become linalg.generic (parallel maps or
// reductions) and @local tensors live in gpu workgroup memory. Host fns outside
// the subset are emitted as stubs (they run via the C backend); @kernel fns
// outside it are an error.
func emitMLIR(f *File, target string) (string, error) {
	asc := target == "ascend"
	if target != "" && !asc {
		return "", fmt.Errorf("emit-mlir: unknown target %q (want ascend)", target)
	}
	var buf bytes.Buffer
	buf.WriteString("module {\n")
	for _, fn := range f.Funcs {
		if fn.ExternABI == "C" {
			var pts []string
			for _, p := range fn.Params {
				pts = append(pts, mlirScalar(valTy(p.Type)))
			}
			fmt.Fprintf(&buf, "  func.func private @%s(%s) -> %s\n", fn.Name, strings.Join(pts, ", "), mlirScalar(valTy(fn.RetType)))
			continue
		}
		g := &mgen{fn: fn, asc: asc && fn.Attr == "kernel"}
		err := g.lowerFn()
		if err != nil {
			g = &mgen{fn: fn, imp: true, asc: g.asc}
			if ierr := g.lowerFn(); ierr == nil {
				err = nil
			}
		}
		if err != nil {
			if fn.Attr == "kernel" {
				return "", fmt.Errorf("emit-mlir: @kernel %s: %v", fn.Name, err)
			}
			buf.WriteString(stubFn(fn))
			continue
		}
		buf.Write(g.buf.Bytes())
	}
	buf.WriteString("}\n")
	return buf.String(), nil
}

func stubFn(fn *FnDecl) string {
	var params []string
	for _, p := range fn.Params {
		params = append(params, fmt.Sprintf("%%%s: %s", p.Name, mlirParamTy(p.Type)))
	}
	ret := mlirScalar(valTy(fn.RetType))
	return fmt.Sprintf("  // host fn: executed via the native C backend\n  func.func @%s(%s) -> %s {\n    %%c0 = arith.constant 0 : %s\n    return %%c0 : %s\n  }\n",
		fn.Name, strings.Join(params, ", "), ret, ret, ret)
}

func mlirScalar(ty string) string {
	switch ty {
	case "f32", "f64":
		return ty
	case "bool":
		return "i1"
	}
	return "i64"
}

func mlirParamTy(t TypeRef) string {
	if t.Name != "Tensor" {
		return mlirScalar(valTy(t))
	}
	shape := strings.Repeat("?x", len(t.Dims))
	if t.Mem == "local" {
		return fmt.Sprintf("memref<%s%s, #gpu.address_space<workgroup>>", shape, t.DType)
	}
	return fmt.Sprintf("memref<%s%s>", shape, t.DType)
}

type mval struct {
	name string
	ty   string // "f32", "f64", "i64", "i1", "index"
	lit  string // constant spelling when known (canonical loop starts)
	slot string // imperative mode: memref<ty> holding a `var`
}

// mloop is the body context of one linalg.generic.
type mloop struct {
	iv    string
	elems map[string]mval // tensor -> current element at [iv]
	accs  map[string]mval // outer scalar -> current accumulator
}

type mgen struct {
	fn     *FnDecl
	buf    bytes.Buffer
	n      int
	env    []map[string]mval
	params map[string]mval
	tens   map[string]TypeRef
	loop   *mloop
	ind    string
	imp    bool             // imperative fallback: scf + memref slots
	tmem   map[string]mtens // tensor -> SSA memref (params and locals)
	hoist  []string         // allocas spliced at function entry
	prev   Stmt             // imperative mode: previous statement in the current block
	cload  map[*IndexExpr]mval
	asc    bool            // Ascend (BiShengIR/HIVM) target
	ub     map[string]mval // asc: ub copy of each tensor
	vlen   string          // asc: index length of the current vector loop
}

type mtens struct{ ssa, ty string }

func (g *mgen) fresh() string { g.n++; return fmt.Sprintf("%%%d", g.n-1) }

func (g *mgen) emit(format string, a ...any) {
	g.buf.WriteString(g.ind)
	fmt.Fprintf(&g.buf, format, a...)
	g.buf.WriteString("\n")
}

func (g *mgen) op(ty, format string, a ...any) mval {
	v := mval{name: g.fresh(), ty: ty}
	g.emit("%s = %s", v.name, fmt.Sprintf(format, a...))
	return v
}

func (g *mgen) bind(name string, v mval) { g.env[len(g.env)-1][name] = v }

func (g *mgen) lookup(name string) (mval, error) {
	if g.loop != nil {
		if v, ok := g.loop.accs[name]; ok {
			return v, nil
		}
	}
	for i := len(g.env) - 1; i >= 0; i-- {
		if v, ok := g.env[i][name]; ok {
			return v, nil
		}
	}
	return mval{}, fmt.Errorf("unknown value %q", name)
}

// assign updates the innermost existing binding (accumulators inside loops).
func (g *mgen) assign(name string, v mval) error {
	if g.loop != nil {
		if _, ok := g.loop.accs[name]; ok {
			g.loop.accs[name] = v
			return nil
		}
	}
	for i := len(g.env) - 1; i >= 0; i-- {
		if _, ok := g.env[i][name]; ok {
			g.env[i][name] = v
			return nil
		}
	}
	return fmt.Errorf("assignment to unknown %q", name)
}

func (g *mgen) lowerFn() error {
	fn := g.fn
	g.env = []map[string]mval{{}}
	g.params = map[string]mval{}
	g.tens = map[string]TypeRef{}
	g.tmem = map[string]mtens{}
	var params []string
	for _, p := range fn.Params {
		ty := g.paramTy(p.Type)
		params = append(params, fmt.Sprintf("%%%s: %s", p.Name, ty))
		if p.Type.Name == "Tensor" {
			g.tens[p.Name] = p.Type
			g.tmem[p.Name] = mtens{"%" + p.Name, ty}
			continue
		}
		v := mval{name: "%" + p.Name, ty: mlirScalar(valTy(p.Type))}
		g.bind(p.Name, v)
		g.params[p.Name] = v
	}
	ret := ""
	if fn.RetType.Name != "" {
		if fn.RetType.Name == "Tensor" {
			return fmt.Errorf("tensor results are not lowered")
		}
		ret = " -> " + mlirScalar(valTy(fn.RetType))
	}
	attrs := ""
	if fn.Attr != "" {
		attrs = fmt.Sprintf(" attributes {aion.%s}", fn.Attr)
		if g.asc {
			attrs = fmt.Sprintf(" attributes {aion.%s, hacc.entry, hacc.function_kind = #hacc.function_kind<DEVICE>}", fn.Attr)
		}
	}
	g.ub = map[string]mval{}
	g.emit("  func.func @%s(%s)%s%s {", fn.Name, strings.Join(params, ", "), ret, attrs)
	g.ind = "    "
	entry := g.buf.Len()

	// Bind symbolic dims to runtime extents of the first tensor carrying them.
	var c0 string
	for _, d := range fn.DimParams {
		for _, p := range fn.Params {
			if p.Type.Name != "Tensor" {
				continue
			}
			for ax, pd := range p.Type.Dims {
				if pd != d {
					continue
				}
				if _, done := g.env[0][d]; done {
					continue
				}
				if c0 == "" {
					c0 = g.op("index", "arith.constant 0 : index").name
				}
				axis := c0
				if ax != 0 {
					axis = g.op("index", "arith.constant %d : index", ax).name
				}
				ix := g.op("index", "memref.dim %%%s, %s : %s", p.Name, axis, g.paramTy(p.Type))
				g.bind(d, g.op("i64", "arith.index_cast %s : index to i64", ix.name))
			}
		}
		if _, ok := g.env[0][d]; !ok {
			return fmt.Errorf("dim %q is not carried by any tensor parameter", d)
		}
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" {
			if err := g.assert(ct, "requires"); err != nil {
				return err
			}
		}
	}

	returned := false
	for i, st := range fn.Body {
		if r, ok := st.(*ReturnStmt); ok {
			if i != len(fn.Body)-1 {
				return fmt.Errorf("return must be the last statement")
			}
			if err := g.lowerReturn(r); err != nil {
				return err
			}
			returned = true
			continue
		}
		if err := g.stmt(st); err != nil {
			return err
		}
	}
	if !returned {
		if ret != "" {
			return fmt.Errorf("missing trailing return")
		}
		g.emit("return")
	}
	g.ind = ""
	g.emit("  }")
	if len(g.hoist) > 0 {
		out := append([]byte{}, g.buf.Bytes()[:entry]...)
		out = append(out, strings.Join(g.hoist, "")...)
		out = append(out, g.buf.Bytes()[entry:]...)
		g.buf.Reset()
		g.buf.Write(out)
	}
	return nil
}

func (g *mgen) assert(ct Contract, kind string) error {
	v, err := g.expr(ct.Expr, "i1")
	if err != nil {
		return err
	}
	g.emit("cf.assert %s, \"%s failed in %s (line %d)\"", v.name, kind, g.fn.Name, ct.Span.Line)
	return nil
}

func (g *mgen) lowerReturn(r *ReturnStmt) error {
	rty := mlirScalar(valTy(g.fn.RetType))
	v, err := g.expr(r.Value, rty)
	if err != nil {
		return err
	}
	// ensures: params denote entry values, `result` the returned value.
	pre := map[string]mval{"result": v}
	for k, pv := range g.params {
		pre[k] = pv
	}
	g.env = append(g.env, pre)
	for _, ct := range g.fn.Contracts {
		if ct.Kind == "ensures" {
			if err := g.assert(ct, "ensures"); err != nil {
				return err
			}
		}
	}
	g.env = g.env[:len(g.env)-1]
	g.emit("return %s : %s", v.name, rty)
	return nil
}

func (g *mgen) stmt(st Stmt) error {
	if g.imp {
		return g.istmt(st)
	}
	switch s := st.(type) {
	case *VarDeclStmt:
		want := ""
		if s.Type != nil {
			want = mlirScalar(valTy(*s.Type))
			if s.Type.Name == "Tensor" {
				return fmt.Errorf("tensor locals are not lowered")
			}
		}
		v, err := g.expr(s.Init, want)
		if err != nil {
			return err
		}
		g.bind(s.Name, v)
	case *AssignStmt:
		cur, err := g.lookup(s.Name)
		if err != nil {
			return err
		}
		v, err := g.expr(s.Value, cur.ty)
		if err != nil {
			return err
		}
		return g.assign(s.Name, v)
	case *IndexAssignStmt:
		v, err := g.expr(s.Value, "f32")
		if err != nil {
			return err
		}
		if g.loop != nil {
			if !g.isIV(s.Index) {
				return fmt.Errorf("tile store %s[...] must use the loop index", s.Base)
			}
			g.loop.elems[s.Base] = v
			return nil
		}
		idx, err := g.index(s.Index)
		if err != nil {
			return err
		}
		t := g.tmem[s.Base]
		delete(g.ub, s.Base)
		g.emit("memref.store %s, %s[%s] : %s", v.name, t.ssa, idx, t.ty)
	case *WhileStmt:
		if g.loop != nil {
			return fmt.Errorf("nested loops are not lowered yet")
		}
		if g.asc {
			return g.ascLoop(s)
		}
		return g.lowerLoop(s)
	case *RegionStmt:
		for _, b := range s.Body {
			if err := g.stmt(b); err != nil {
				return err
			}
		}
	case *ExprStmt:
		_, err := g.expr(s.Expr, "")
		return err
	default:
		return fmt.Errorf("statement %T is not lowered", st)
	}
	return nil
}

func (g *mgen) isIV(e Expr) bool {
	id, ok := e.(*IdentExpr)
	return ok && g.loop != nil && id.Name == g.loop.iv
}

// lowerLoop turns `while i < D { body; i = i + 1 }` (i == 0 on entry) into one
// linalg.generic: a parallel map when it stores tensor elements, a reduction
// when it updates outer scalars.
func (g *mgen) lowerLoop(s *WhileStmt) error {
	cond, ok := s.Cond.(*BinaryExpr)
	if !ok || cond.Op != "<" {
		return fmt.Errorf("loop condition must be `i < D`")
	}
	ivID, ok1 := cond.Left.(*IdentExpr)
	dimID, ok2 := cond.Right.(*IdentExpr)
	if !ok1 || !ok2 || !isDim(g.fn, dimID.Name) {
		return fmt.Errorf("loop must count an index up to a dim parameter")
	}
	iv := ivID.Name
	if cur, err := g.lookup(iv); err != nil || cur.lit != "0" {
		return fmt.Errorf("loop index %q must start at 0", iv)
	}
	n := len(s.Body)
	if n == 0 || !isIncrement(s.Body[n-1], iv) {
		return fmt.Errorf("loop body must end with `%s = %s + 1`", iv, iv)
	}
	body := s.Body[:n-1]

	reads, writes, accs := map[string]bool{}, map[string]bool{}, []string{}
	locals := map[string]bool{}
	var scan func(e Expr)
	scan = func(e Expr) {
		switch ex := e.(type) {
		case *IndexExpr:
			reads[ex.Base] = true
			scan(ex.Index)
		case *BinaryExpr:
			scan(ex.Left)
			scan(ex.Right)
		case *UnaryExpr:
			scan(ex.X)
		case *CallExpr:
			for _, a := range ex.Args {
				scan(a.Expr)
			}
		}
	}
	for _, st := range body {
		switch b := st.(type) {
		case *VarDeclStmt:
			locals[b.Name] = true
			scan(b.Init)
		case *AssignStmt:
			if b.Name == iv {
				return fmt.Errorf("loop index may only change in the trailing increment")
			}
			if !locals[b.Name] && !contains(accs, b.Name) {
				accs = append(accs, b.Name)
			}
			scan(b.Value)
		case *IndexAssignStmt:
			writes[b.Base] = true
			scan(b.Value)
		default:
			return fmt.Errorf("loop body statement %T is not lowered", st)
		}
	}
	if len(accs) > 0 && len(writes) > 0 {
		return fmt.Errorf("loop mixes reductions and element stores")
	}

	var ins, outs []string
	for _, p := range g.fn.Params {
		t, ok := g.tens[p.Name]
		if !ok || (!reads[p.Name] && !writes[p.Name]) {
			continue
		}
		if len(t.Dims) != 1 || t.Dims[0] != dimID.Name {
			return fmt.Errorf("tensor %s must be rank-1 over %s", p.Name, dimID.Name)
		}
		if writes[p.Name] {
			outs = append(outs, p.Name)
		} else {
			ins = append(ins, p.Name)
		}
	}
	for t := range reads {
		if _, ok := g.tens[t]; !ok {
			return fmt.Errorf("unknown tensor %q", t)
		}
	}

	lp := &mloop{iv: iv, elems: map[string]mval{}, accs: map[string]mval{}}
	var operands, types, maps, args []string
	var accBufs []mval
	for _, t := range ins {
		operands, types = append(operands, "%"+t), append(types, mlirParamTy(g.tens[t]))
		maps = append(maps, "affine_map<(d0) -> (d0)>")
	}
	var outOps, outTypes []string
	for _, t := range outs {
		outOps, outTypes = append(outOps, "%"+t), append(outTypes, mlirParamTy(g.tens[t]))
		maps = append(maps, "affine_map<(d0) -> (d0)>")
	}
	for _, a := range accs {
		cur, err := g.lookup(a)
		if err != nil {
			return err
		}
		mt := fmt.Sprintf("memref<%s>", cur.ty)
		buf := g.op(mt, "memref.alloca() : %s", mt)
		g.emit("memref.store %s, %s[] : %s", cur.name, buf.name, mt)
		accBufs = append(accBufs, buf)
		outOps, outTypes = append(outOps, buf.name), append(outTypes, mt)
		maps = append(maps, "affine_map<(d0) -> ()>")
	}
	iter := "parallel"
	if len(accs) > 0 {
		iter = "reduction"
	}
	insClause := ""
	if len(ins) > 0 {
		insClause = fmt.Sprintf(" ins(%s : %s)", strings.Join(operands, ", "), strings.Join(types, ", "))
	}
	g.emit("linalg.generic {indexing_maps = [%s], iterator_types = [\"%s\"]}%s outs(%s : %s) {",
		strings.Join(maps, ", "), iter, insClause, strings.Join(outOps, ", "), strings.Join(outTypes, ", "))
	for _, t := range append(append([]string{}, ins...), outs...) {
		a := mval{name: fmt.Sprintf("%%%s_e%d", t, g.n), ty: "f32"}
		lp.elems[t] = a
		args = append(args, a.name+": f32")
	}
	for i, a := range accs {
		ty := strings.TrimSuffix(strings.TrimPrefix(accBufs[i].ty, "memref<"), ">")
		v := mval{name: fmt.Sprintf("%%%s_acc%d", a, g.n), ty: ty}
		lp.accs[a] = v
		args = append(args, v.name+": "+ty)
	}
	g.emit("^bb0(%s):", strings.Join(args, ", "))
	outer := g.ind
	g.ind += "  "
	g.loop = lp
	g.env = append(g.env, map[string]mval{})
	for _, st := range body {
		if err := g.stmt(st); err != nil {
			return err
		}
	}
	g.env = g.env[:len(g.env)-1]
	g.loop = nil
	var ys, yts []string
	for _, t := range outs {
		ys, yts = append(ys, lp.elems[t].name), append(yts, "f32")
	}
	for _, a := range accs {
		ys, yts = append(ys, lp.accs[a].name), append(yts, lp.accs[a].ty)
	}
	g.emit("linalg.yield %s : %s", strings.Join(ys, ", "), strings.Join(yts, ", "))
	g.ind = outer
	g.emit("}")

	for i, a := range accs {
		mt := accBufs[i].ty
		v := g.op(strings.TrimSuffix(strings.TrimPrefix(mt, "memref<"), ">"), "memref.load %s[] : %s", accBufs[i].name, mt)
		if err := g.assign(a, v); err != nil {
			return err
		}
	}
	d, _ := g.lookup(dimID.Name)
	return g.assign(iv, d)
}

func isDim(fn *FnDecl, name string) bool { return contains(fn.DimParams, name) }

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func isIncrement(st Stmt, iv string) bool {
	a, ok := st.(*AssignStmt)
	if !ok || a.Name != iv {
		return false
	}
	b, ok := a.Value.(*BinaryExpr)
	if !ok || b.Op != "+" {
		return false
	}
	l, ok1 := b.Left.(*IdentExpr)
	r, ok2 := b.Right.(*IntLitExpr)
	return ok1 && ok2 && l.Name == iv && r.Val == 1
}

// index lowers an i64 expression to an MLIR index for memref access.
func (g *mgen) index(e Expr) (string, error) {
	v, err := g.expr(e, "i64")
	if err != nil {
		return "", err
	}
	return g.op("index", "arith.index_cast %s : i64 to index", v.name).name, nil
}

// mtype infers the MLIR type of e ("" for an untyped float literal).
func (g *mgen) mtype(e Expr) string {
	switch ex := e.(type) {
	case *IntLitExpr:
		return "i64"
	case *FloatLitExpr:
		return ""
	case *IdentExpr:
		if v, err := g.lookup(ex.Name); err == nil {
			return v.ty
		}
	case *IndexExpr:
		return "f32"
	case *UnaryExpr:
		return g.mtype(ex.X)
	case *BinaryExpr:
		switch ex.Op {
		case "+", "-", "*", "/", "%":
			l, r := g.mtype(ex.Left), g.mtype(ex.Right)
			switch {
			case l == "f64" || r == "f64":
				return "f64"
			case l == "f32" || r == "f32" || l == "" || r == "":
				return "f32"
			}
			return "i64"
		}
		return "i1"
	case *CallExpr:
		switch ex.Callee {
		case "f32", "f64", "i64":
			return ex.Callee
		case "rsqrt", "sqrt", "exp", "log":
			if len(ex.Args) == 1 {
				if t := g.mtype(ex.Args[0].Expr); t != "" && t != "i64" {
					return t
				}
			}
			return "f32"
		}
	}
	return "i64"
}

func floatLit(v float64) string {
	s := strconv.FormatFloat(v, 'e', -1, 64)
	if !strings.Contains(s, ".") {
		s = strings.Replace(s, "e", ".0e", 1)
	}
	return s
}

var (
	fArith = map[string]string{"+": "addf", "-": "subf", "*": "mulf", "/": "divf", "%": "remf"}
	iArith = map[string]string{"+": "addi", "-": "subi", "*": "muli", "/": "divsi", "%": "remsi"}
	fCmp   = map[string]string{"<": "olt", "<=": "ole", ">": "ogt", ">=": "oge", "==": "oeq", "!=": "one"}
	iCmp   = map[string]string{"<": "slt", "<=": "sle", ">": "sgt", ">=": "sge", "==": "eq", "!=": "ne"}
)

// expr lowers e; want is the contextual type that untyped literals adopt.
func (g *mgen) expr(e Expr, want string) (mval, error) {
	switch ex := e.(type) {
	case *IntLitExpr:
		if want == "f32" || want == "f64" {
			return g.op(want, "arith.constant %s : %s", floatLit(float64(ex.Val)), want), nil
		}
		v := g.op("i64", "arith.constant %d : i64", ex.Val)
		v.lit = strconv.FormatInt(ex.Val, 10)
		return v, nil
	case *FloatLitExpr:
		if want != "f64" {
			want = "f32"
		}
		return g.op(want, "arith.constant %s : %s", floatLit(ex.Val), want), nil
	case *IdentExpr:
		if g.isIV(ex) {
			ix := g.op("index", "linalg.index 0 : index")
			return g.op("i64", "arith.index_cast %s : index to i64", ix.name), nil
		}
		v, err := g.lookup(ex.Name)
		if err == nil && v.slot != "" {
			return g.op(v.ty, "memref.load %s[] : memref<%s>", v.slot, v.ty), nil
		}
		return v, err
	case *IndexExpr:
		if v, ok := g.cload[ex]; ok {
			return v, nil
		}
		if g.loop != nil {
			if !g.isIV(ex.Index) {
				return mval{}, fmt.Errorf("tile read %s[...] must use the loop index", ex.Base)
			}
			v, ok := g.loop.elems[ex.Base]
			if !ok {
				return mval{}, fmt.Errorf("tensor %q is not a loop operand", ex.Base)
			}
			return v, nil
		}
		t, ok := g.tmem[ex.Base]
		if !ok {
			return mval{}, fmt.Errorf("unknown tensor %q", ex.Base)
		}
		idx, err := g.index(ex.Index)
		if err != nil {
			return mval{}, err
		}
		return g.op("f32", "memref.load %s[%s] : %s", t.ssa, idx, t.ty), nil
	case *UnaryExpr:
		ty := g.mtype(ex.X)
		if ty == "" {
			ty = "f32"
		}
		x, err := g.expr(ex.X, ty)
		if err != nil {
			return mval{}, err
		}
		if ty == "i64" {
			z := g.op("i64", "arith.constant 0 : i64")
			return g.op("i64", "arith.subi %s, %s : i64", z.name, x.name), nil
		}
		return g.op(ty, "arith.negf %s : %s", x.name, ty), nil
	case *BinaryExpr:
		if ex.Op == "&&" || ex.Op == "||" {
			l, err := g.expr(ex.Left, "i1")
			if err != nil {
				return mval{}, err
			}
			r, err := g.expr(ex.Right, "i1")
			if err != nil {
				return mval{}, err
			}
			op := map[string]string{"&&": "andi", "||": "ori"}[ex.Op]
			return g.op("i1", "arith.%s %s, %s : i1", op, l.name, r.name), nil
		}
		lt, rt := g.mtype(ex.Left), g.mtype(ex.Right)
		ty := "i64"
		switch {
		case lt == "f64" || rt == "f64":
			ty = "f64"
		case lt == "f32" || rt == "f32" || lt == "" || rt == "":
			ty = "f32"
		}
		l, err := g.coerce(ex.Left, ty)
		if err != nil {
			return mval{}, err
		}
		r, err := g.coerce(ex.Right, ty)
		if err != nil {
			return mval{}, err
		}
		float := ty != "i64"
		if op, ok := fArith[ex.Op]; ok {
			if !float {
				op = iArith[ex.Op]
			}
			return g.op(ty, "arith.%s %s, %s : %s", op, l.name, r.name, ty), nil
		}
		if float {
			return g.op("i1", "arith.cmpf %s, %s, %s : %s", fCmp[ex.Op], l.name, r.name, ty), nil
		}
		return g.op("i1", "arith.cmpi %s, %s, %s : %s", iCmp[ex.Op], l.name, r.name, ty), nil
	case *CallExpr:
		return g.call(ex)
	}
	return mval{}, fmt.Errorf("expression %T is not lowered", e)
}

// coerce lowers e at type ty, converting i64 values to float with sitofp.
func (g *mgen) coerce(e Expr, ty string) (mval, error) {
	v, err := g.expr(e, ty)
	if err != nil {
		return mval{}, err
	}
	if ty == "" {
		return v, nil
	}
	if v.ty == "i64" && ty != "i64" {
		return g.op(ty, "arith.sitofp %s : i64 to %s", v.name, ty), nil
	}
	if v.ty != ty {
		return mval{}, fmt.Errorf("type mismatch: %s vs %s", v.ty, ty)
	}
	return v, nil
}

func (g *mgen) call(ex *CallExpr) (mval, error) {
	switch ex.Callee {
	case "rsqrt", "sqrt", "exp", "log":
		if len(ex.Args) != 1 {
			return mval{}, fmt.Errorf("%s expects 1 argument", ex.Callee)
		}
		ty := g.mtype(ex)
		x, err := g.coerce(ex.Args[0].Expr, ty)
		if err != nil {
			return mval{}, err
		}
		return g.op(ty, "math.%s %s : %s", ex.Callee, x.name, ty), nil
	case "f32", "f64":
		if len(ex.Args) != 1 {
			return mval{}, fmt.Errorf("%s expects 1 argument", ex.Callee)
		}
		return g.coerce(ex.Args[0].Expr, ex.Callee)
	}
	return mval{}, fmt.Errorf("call to %q is not lowered", ex.Callee)
}
