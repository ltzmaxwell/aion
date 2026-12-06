package main

import "fmt"

// istmt is the imperative fallback for fns outside the linalg.generic subset
// (nested or data-dependent loops): `var`s live in entry-hoisted memref slots,
// loops become scf.while, branches scf.if, and tensor locals are hoisted
// static allocas zero-filled with linalg.fill at their declaration.
func (g *mgen) istmt(st Stmt) error {
	err := g.istmt1(st)
	g.prev = st
	return err
}

func (g *mgen) istmt1(st Stmt) error {
	switch s := st.(type) {
	case *VarDeclStmt:
		if c, ok := s.Init.(*CallExpr); ok && c.Callee == "tensor_zeros_f32" {
			n, ok := c.Args[0].Expr.(*IntLitExpr)
			if len(c.Args) != 1 || !ok {
				return fmt.Errorf("tensor local %s needs a constant length", s.Name)
			}
			mt := fmt.Sprintf("memref<%dxf32>", n.Val)
			buf := g.fresh()
			g.hoist = append(g.hoist, fmt.Sprintf("    %s = memref.alloca() : %s\n", buf, mt))
			z := g.op("f32", "arith.constant 0.0 : f32")
			g.emit("linalg.fill ins(%s : f32) outs(%s : %s)", z.name, buf, mt)
			g.tmem[s.Name] = mtens{buf, mt}
			return nil
		}
		want := ""
		if s.Type != nil {
			if s.Type.Name == "Tensor" {
				return fmt.Errorf("tensor local %s is not lowered", s.Name)
			}
			want = mlirScalar(valTy(*s.Type))
		}
		v, err := g.coerce(s.Init, want)
		if err != nil {
			return err
		}
		if !s.Mutable {
			g.bind(s.Name, v)
			return nil
		}
		slot := g.fresh()
		g.hoist = append(g.hoist, fmt.Sprintf("    %s = memref.alloca() : memref<%s>\n", slot, v.ty))
		g.emit("memref.store %s, %s[] : memref<%s>", v.name, slot, v.ty)
		g.bind(s.Name, mval{name: slot, ty: v.ty, slot: slot})
	case *AssignStmt:
		cur, err := g.lookup(s.Name)
		if err != nil {
			return err
		}
		if cur.slot == "" {
			return fmt.Errorf("assignment to immutable %q", s.Name)
		}
		v, err := g.coerce(s.Value, cur.ty)
		if err != nil {
			return err
		}
		g.emit("memref.store %s, %s[] : memref<%s>", v.name, cur.slot, cur.ty)
	case *IndexAssignStmt:
		t, ok := g.tmem[s.Base]
		if !ok {
			return fmt.Errorf("unknown tensor %q", s.Base)
		}
		v, err := g.coerce(s.Value, "f32")
		if err != nil {
			return err
		}
		idx, err := g.index(s.Index)
		if err != nil {
			return err
		}
		g.emit("memref.store %s, %s[%s] : %s", v.name, t.ssa, idx, t.ty)
	case *WhileStmt:
		if done, err := g.contraction(s); done || err != nil {
			return err
		}
		g.emit("scf.while : () -> () {")
		if err := g.iregion(func() error {
			c, err := g.expr(s.Cond, "i1")
			if err != nil {
				return err
			}
			g.emit("scf.condition(%s)", c.name)
			return nil
		}); err != nil {
			return err
		}
		g.emit("} do {")
		if err := g.iregion(func() error { return g.iblock(s.Body, "scf.yield") }); err != nil {
			return err
		}
		g.emit("}")
	case *IfStmt:
		c, err := g.expr(s.Cond, "i1")
		if err != nil {
			return err
		}
		g.emit("scf.if %s {", c.name)
		if err := g.iregion(func() error { return g.iblock(s.Then, "") }); err != nil {
			return err
		}
		if len(s.Else) > 0 {
			g.emit("} else {")
			if err := g.iregion(func() error { return g.iblock(s.Else, "") }); err != nil {
				return err
			}
		}
		g.emit("}")
	case *RegionStmt:
		return g.iblock(s.Body, "")
	case *ExprStmt:
		_, err := g.expr(s.Expr, "")
		return err
	default:
		return fmt.Errorf("statement %T is not lowered", st)
	}
	return nil
}

// iregion runs f one indent deeper inside a fresh lexical scope.
func (g *mgen) iregion(f func() error) error {
	outer := g.ind
	g.ind += "  "
	g.env = append(g.env, map[string]mval{})
	err := f()
	g.env = g.env[:len(g.env)-1]
	g.ind = outer
	return err
}

func (g *mgen) iblock(stmts []Stmt, term string) error {
	g.prev = nil
	for _, st := range stmts {
		if err := g.istmt(st); err != nil {
			return err
		}
	}
	if term != "" {
		g.emit("%s", term)
	}
	return nil
}
