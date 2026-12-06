package main

import (
	"fmt"
	"strings"
)

// Huawei AscendNPU-IR (BiShengIR) target: @kernel tensors live in global
// memory (gm); each canonical element loop loads its operands into the unified
// buffer (ub) with hivm.hir.load, computes on whole vectors with hivm.hir.v*
// ops, folds `acc = acc + E` with hivm.hir.vreduce <sum> and writes stores back
// with hivm.hir.store. Kernels outside this subset fall back to scalar code.

const (
	ascGM = "#hivm.address_space<gm>"
	ascUB = "#hivm.address_space<ub>"
)

func ascParamTy(t TypeRef) string {
	if t.Name != "Tensor" {
		return mlirScalar(valTy(t))
	}
	return fmt.Sprintf("memref<%s%s, %s>", strings.Repeat("?x", len(t.Dims)), t.DType, ascGM)
}

func (g *mgen) paramTy(t TypeRef) string {
	if g.asc {
		return ascParamTy(t)
	}
	return mlirParamTy(t)
}

var hivmBin = map[string]string{"+": "vadd", "-": "vsub", "*": "vmul", "/": "vdiv"}
var hivmUn = map[string]string{"rsqrt": "vrsqrt", "sqrt": "vsqrt", "exp": "vexp", "log": "vln"}

func (g *mgen) vecTy() string { return fmt.Sprintf("memref<?xf32, %s>", ascUB) }

func (g *mgen) vtmp() mval {
	return g.op("vec", "memref.alloc(%s) : %s", g.vlen, g.vecTy())
}

// ubuf returns the ub copy of tensor t, loading it from gm on first use.
func (g *mgen) ubuf(t string) (mval, error) {
	if v, ok := g.ub[t]; ok {
		return v, nil
	}
	tt, ok := g.tens[t]
	if !ok || len(tt.Dims) != 1 {
		return mval{}, fmt.Errorf("tensor %q is not a rank-1 parameter", t)
	}
	v := g.vtmp()
	g.emit("hivm.hir.load ins(%%%s : %s) outs(%s : %s)", t, ascParamTy(tt), v.name, g.vecTy())
	g.ub[t] = v
	return v, nil
}

// isVec reports whether e depends on the loop element (a vector value).
func (g *mgen) isVec(e Expr) bool {
	switch ex := e.(type) {
	case *IndexExpr:
		return true
	case *IdentExpr:
		v, err := g.lookup(ex.Name)
		return ex.Name == g.loop.iv || err == nil && v.ty == "vec"
	case *BinaryExpr:
		return g.isVec(ex.Left) || g.isVec(ex.Right)
	case *UnaryExpr:
		return g.isVec(ex.X)
	case *CallExpr:
		for _, a := range ex.Args {
			if g.isVec(a.Expr) {
				return true
			}
		}
	}
	return false
}

func (g *mgen) operandTy(v mval) string {
	if v.ty == "vec" {
		return g.vecTy()
	}
	return v.ty
}

// vexpr lowers a loop-body expression; vector nodes become hivm.hir.v* ops.
func (g *mgen) vexpr(e Expr) (mval, error) {
	if !g.isVec(e) {
		return g.coerce(e, "f32")
	}
	switch ex := e.(type) {
	case *IndexExpr:
		if !g.isIV(ex.Index) {
			return mval{}, fmt.Errorf("vector read %s[...] must use the loop index", ex.Base)
		}
		return g.ubuf(ex.Base)
	case *IdentExpr:
		if ex.Name == g.loop.iv {
			return mval{}, fmt.Errorf("loop index used as a value")
		}
		return g.lookup(ex.Name)
	case *UnaryExpr:
		x, err := g.vexpr(ex.X)
		if err != nil {
			return mval{}, err
		}
		m1 := g.op("f32", "arith.constant -1.0 : f32")
		dst := g.vtmp()
		g.emit("hivm.hir.vmul ins(%s, %s : %s, f32) outs(%s : %s)", x.name, m1.name, g.vecTy(), dst.name, g.vecTy())
		return dst, nil
	case *BinaryExpr:
		op, ok := hivmBin[ex.Op]
		if !ok {
			return mval{}, fmt.Errorf("operator %s is not vectorized", ex.Op)
		}
		l, err := g.vexpr(ex.Left)
		if err != nil {
			return mval{}, err
		}
		r, err := g.vexpr(ex.Right)
		if err != nil {
			return mval{}, err
		}
		if l.ty != "vec" { // scalar on the left: swap commutative ops, else broadcast
			if ex.Op == "+" || ex.Op == "*" {
				l, r = r, l
			} else {
				b := g.vtmp()
				g.emit("hivm.hir.vbrc ins(%s : f32) outs(%s : %s)", l.name, b.name, g.vecTy())
				l = b
			}
		}
		dst := g.vtmp()
		g.emit("hivm.hir.%s ins(%s, %s : %s, %s) outs(%s : %s)", op, l.name, r.name, g.vecTy(), g.operandTy(r), dst.name, g.vecTy())
		return dst, nil
	case *CallExpr:
		if ex.Callee == "f32" && len(ex.Args) == 1 {
			return g.vexpr(ex.Args[0].Expr)
		}
		op, ok := hivmUn[ex.Callee]
		if !ok || len(ex.Args) != 1 {
			return mval{}, fmt.Errorf("call to %q is not vectorized", ex.Callee)
		}
		x, err := g.vexpr(ex.Args[0].Expr)
		if err != nil {
			return mval{}, err
		}
		dst := g.vtmp()
		g.emit("hivm.hir.%s ins(%s : %s) outs(%s : %s)", op, x.name, g.vecTy(), dst.name, g.vecTy())
		return dst, nil
	}
	return mval{}, fmt.Errorf("expression %T is not vectorized", e)
}

// ascLoop lowers a canonical `while i < D { ...; i = i + 1 }` to whole-vector HIVM ops.
func (g *mgen) ascLoop(s *WhileStmt) error {
	cond, ok := s.Cond.(*BinaryExpr)
	if !ok || cond.Op != "<" {
		return fmt.Errorf("loop condition must be `i < D`")
	}
	ivID, ok1 := cond.Left.(*IdentExpr)
	dimID, ok2 := cond.Right.(*IdentExpr)
	if !ok1 || !ok2 || !isDim(g.fn, dimID.Name) {
		return fmt.Errorf("loop must count an index up to a dim parameter")
	}
	if cur, err := g.lookup(ivID.Name); err != nil || cur.lit != "0" {
		return fmt.Errorf("loop index %q must start at 0", ivID.Name)
	}
	n := len(s.Body)
	if n == 0 || !isIncrement(s.Body[n-1], ivID.Name) {
		return fmt.Errorf("loop body must end with `%s = %s + 1`", ivID.Name, ivID.Name)
	}
	d, err := g.lookup(dimID.Name)
	if err != nil {
		return err
	}
	g.vlen = g.op("index", "arith.index_cast %s : i64 to index", d.name).name
	g.loop = &mloop{iv: ivID.Name}
	g.env = append(g.env, map[string]mval{})
	err = g.ascBody(s.Body[:n-1])
	g.loop, g.env = nil, g.env[:len(g.env)-1]
	if err != nil {
		return err
	}
	return g.assign(ivID.Name, d)
}

func (g *mgen) ascBody(body []Stmt) error {
	for _, st := range body {
		switch b := st.(type) {
		case *VarDeclStmt:
			if b.Mutable {
				return fmt.Errorf("mutable loop local %q is not vectorized", b.Name)
			}
			v, err := g.vexpr(b.Init)
			if err != nil {
				return err
			}
			g.bind(b.Name, v)
		case *IndexAssignStmt:
			if !g.isIV(b.Index) {
				return fmt.Errorf("vector store %s[...] must use the loop index", b.Base)
			}
			v, err := g.vexpr(b.Value)
			if err != nil {
				return err
			}
			if v.ty != "vec" {
				bc := g.vtmp()
				g.emit("hivm.hir.vbrc ins(%s : f32) outs(%s : %s)", v.name, bc.name, g.vecTy())
				v = bc
			}
			tt, ok := g.tens[b.Base]
			if !ok {
				return fmt.Errorf("unknown tensor %q", b.Base)
			}
			g.emit("hivm.hir.store ins(%s : %s) outs(%%%s : %s)", v.name, g.vecTy(), b.Base, ascParamTy(tt))
			g.ub[b.Base] = v
		case *AssignStmt: // acc = acc + E  ->  vreduce <sum>
			add, ok := b.Value.(*BinaryExpr)
			if ok {
				l, okL := add.Left.(*IdentExpr)
				ok = okL && l.Name == b.Name && add.Op == "+" && g.isVec(add.Right)
			}
			if !ok {
				return fmt.Errorf("loop update of %q must be `%s = %s + <vector expr>`", b.Name, b.Name, b.Name)
			}
			acc, err := g.lookup(b.Name)
			if err != nil || acc.ty != "f32" {
				return fmt.Errorf("accumulator %q must be an f32 scalar", b.Name)
			}
			v, err := g.vexpr(add.Right)
			if err != nil {
				return err
			}
			rt := fmt.Sprintf("memref<1xf32, %s>", ascUB)
			r := g.op(rt, "memref.alloc() : %s", rt)
			g.emit("hivm.hir.vreduce <sum> ins(%s : %s) outs(%s : %s) reduce_dims = [0]", v.name, g.vecTy(), r.name, rt)
			c0 := g.op("index", "arith.constant 0 : index")
			sum := g.op("f32", "memref.load %s[%s] : %s", r.name, c0.name, rt)
			if err := g.assign(b.Name, g.op("f32", "arith.addf %s, %s : f32", acc.name, sum.name)); err != nil {
				return err
			}
		default:
			return fmt.Errorf("loop statement %T is not vectorized", st)
		}
	}
	return nil
}
