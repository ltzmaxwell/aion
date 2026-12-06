package main

import (
	"fmt"
	"strconv"
	"strings"
)

// Contraction raising (imperative fallback): a counted nest
//   while i0 < N0 { ... while ip < Np { var acc = c; var k = 0
//     while k < K { lets; acc = acc + E; k = k + 1 }; out[aff(i)] = acc; ... } }
// with constant bounds and affine indices becomes one linalg.generic over
// strided memref views (parallel i0..ip, reduction k), e.g. the QKV projections.

type affine struct {
	coef map[string]int64 // loop index -> stride
	off  int64
}

func (a affine) add(b affine, sign int64) affine {
	out := affine{coef: map[string]int64{}, off: a.off + sign*b.off}
	for k, v := range a.coef {
		out.coef[k] += v
	}
	for k, v := range b.coef {
		out.coef[k] += sign * v
	}
	for k, v := range out.coef {
		if v == 0 {
			delete(out.coef, k)
		}
	}
	return out
}

func (a affine) scale(s int64) affine { return affine{coef: map[string]int64{}}.add(a, s) }

type cloop struct {
	iv string
	n  int64
}

type cload struct {
	ex   *IndexExpr
	aff  affine
	view mval
}

type cstore struct {
	base, acc string
	aff       affine
}

// constInt resolves integer literals and immutable bindings of them.
func (g *mgen) constInt(e Expr) (int64, bool) {
	switch ex := e.(type) {
	case *IntLitExpr:
		return ex.Val, true
	case *IdentExpr:
		if v, err := g.lookup(ex.Name); err == nil && v.slot == "" && v.lit != "" {
			n, err := strconv.ParseInt(v.lit, 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

func (g *mgen) affineOf(e Expr, ivs map[string]bool) (affine, bool) {
	switch ex := e.(type) {
	case *IdentExpr:
		if ivs[ex.Name] {
			return affine{coef: map[string]int64{ex.Name: 1}}, true
		}
	case *BinaryExpr:
		l, ok1 := g.affineOf(ex.Left, ivs)
		r, ok2 := g.affineOf(ex.Right, ivs)
		if !ok1 || !ok2 {
			return affine{}, false
		}
		switch ex.Op {
		case "+":
			return l.add(r, 1), true
		case "-":
			return l.add(r, -1), true
		case "*":
			if len(l.coef) == 0 {
				return r.scale(l.off), true
			}
			if len(r.coef) == 0 {
				return l.scale(r.off), true
			}
		}
		return affine{}, false
	}
	if n, ok := g.constInt(e); ok {
		return affine{coef: map[string]int64{}, off: n}, true
	}
	return affine{}, false
}

// countedLoop matches `while iv < N { ...; iv = iv + 1 }` with constant N.
func (g *mgen) countedLoop(st Stmt) (cloop, []Stmt, bool) {
	w, ok := st.(*WhileStmt)
	if !ok {
		return cloop{}, nil, false
	}
	c, ok := w.Cond.(*BinaryExpr)
	if !ok || c.Op != "<" {
		return cloop{}, nil, false
	}
	iv, ok := c.Left.(*IdentExpr)
	n, okN := g.constInt(c.Right)
	k := len(w.Body)
	if !ok || !okN || n <= 0 || k == 0 || !isIncrement(w.Body[k-1], iv.Name) {
		return cloop{}, nil, false
	}
	return cloop{iv.Name, n}, w.Body[:k-1], true
}

func isZeroInit(st Stmt, name string) bool {
	switch s := st.(type) {
	case *VarDeclStmt:
		z, ok := s.Init.(*IntLitExpr)
		return s.Mutable && s.Name == name && ok && z.Val == 0
	case *AssignStmt:
		z, ok := s.Value.(*IntLitExpr)
		return s.Name == name && ok && z.Val == 0
	}
	return false
}

// contraction lowers st as one linalg.generic when it matches; false means "not this shape".
func (g *mgen) contraction(st Stmt) (bool, error) {
	outer, body, ok := g.countedLoop(st)
	if !ok || g.prev == nil || !isZeroInit(g.prev, outer.iv) {
		return false, nil
	}
	if v, err := g.lookup(outer.iv); err != nil || v.slot == "" {
		return false, nil
	}
	loops := []cloop{outer}
	for len(body) == 2 {
		l, b, ok := g.countedLoop(body[1])
		if !ok || !isZeroInit(body[0], l.iv) {
			break
		}
		loops, body = append(loops, l), b
	}
	// Innermost parallel body: acc inits, `var k = 0`, reduction loop, stores.
	i := 0
	accInit := map[string]Expr{}
	var accs []string
	for ; i < len(body); i++ {
		d, ok := body[i].(*VarDeclStmt)
		if !ok {
			break
		}
		if _, isLit := d.Init.(*FloatLitExpr); !d.Mutable || !isLit || d.Type != nil && valTy(*d.Type) != "f32" {
			break
		}
		accInit[d.Name], accs = d.Init, append(accs, d.Name)
	}
	if len(accs) == 0 || i+2 > len(body) {
		return false, nil
	}
	red, rbody, ok := g.countedLoop(body[i+1])
	if !ok || !isZeroInit(body[i], red.iv) {
		return false, nil
	}
	ivs := map[string]bool{red.iv: true}
	par := map[string]bool{}
	for _, l := range loops {
		ivs[l.iv], par[l.iv] = true, true
	}
	var stores []cstore
	outBase := map[string]bool{}
	for _, s := range body[i+2:] {
		a, ok := s.(*IndexAssignStmt)
		if !ok {
			return false, nil
		}
		id, ok := a.Value.(*IdentExpr)
		aff, okA := g.affineOf(a.Index, par)
		if _, isT := g.tmem[a.Base]; !ok || !isT || outBase[a.Base] || accInit[id.Name] == nil || !okA || !g.viewable(aff, loops) {
			return false, nil
		}
		stores, outBase[a.Base] = append(stores, cstore{a.Base, id.Name, aff}), true
	}
	if len(stores) != len(accs) {
		return false, nil
	}
	// Reduction body: immutable lets and one `acc = acc + E` per accumulator.
	lets, upd := map[string]bool{}, map[string]bool{}
	var loads []*cload
	var okExpr func(e Expr) bool
	okExpr = func(e Expr) bool {
		switch ex := e.(type) {
		case *IndexExpr:
			aff, ok := g.affineOf(ex.Index, ivs)
			if _, isT := g.tmem[ex.Base]; !isT || outBase[ex.Base] || !ok || !g.viewable(aff, append(loops, red)) {
				return false
			}
			loads = append(loads, &cload{ex: ex, aff: aff})
			return true
		case *IdentExpr:
			if lets[ex.Name] {
				return true
			}
			v, err := g.lookup(ex.Name)
			return err == nil && v.slot == "" && !ivs[ex.Name]
		case *BinaryExpr:
			return okExpr(ex.Left) && okExpr(ex.Right)
		case *UnaryExpr:
			return okExpr(ex.X)
		case *CallExpr:
			for _, a := range ex.Args {
				if !okExpr(a.Expr) {
					return false
				}
			}
			return true
		case *FloatLitExpr, *IntLitExpr:
			return true
		}
		return false
	}
	for _, s := range rbody {
		switch b := s.(type) {
		case *VarDeclStmt:
			if b.Mutable || !okExpr(b.Init) {
				return false, nil
			}
			lets[b.Name] = true
		case *AssignStmt:
			add, ok := b.Value.(*BinaryExpr)
			if !ok || add.Op != "+" || accInit[b.Name] == nil || upd[b.Name] {
				return false, nil
			}
			if l, ok := add.Left.(*IdentExpr); !ok || l.Name != b.Name || !okExpr(add.Right) {
				return false, nil
			}
			upd[b.Name] = true
		default:
			return false, nil
		}
	}
	if len(upd) != len(accs) {
		return false, nil
	}

	all := append(append([]cloop{}, loops...), red)
	var dims []string
	for k := range all {
		dims = append(dims, fmt.Sprintf("d%d", k))
	}
	mapOf := func(aff affine) string {
		var res []string
		for k, l := range all {
			if aff.coef[l.iv] != 0 {
				res = append(res, dims[k])
			}
		}
		return fmt.Sprintf("affine_map<(%s) -> (%s)>", strings.Join(dims, ", "), strings.Join(res, ", "))
	}
	var maps, insV, insT, outV, outT, args []string
	for _, ld := range loads {
		ld.view = g.view(ld.ex.Base, ld.aff, all)
		insV, insT, maps = append(insV, ld.view.name), append(insT, ld.view.ty), append(maps, mapOf(ld.aff))
	}
	for _, s := range stores {
		v := g.view(s.base, s.aff, all)
		init, err := g.coerce(accInit[s.acc], "f32")
		if err != nil {
			return false, err
		}
		g.emit("linalg.fill ins(%s : f32) outs(%s : %s)", init.name, v.name, v.ty)
		outV, outT, maps = append(outV, v.name), append(outT, v.ty), append(maps, mapOf(s.aff))
	}
	iters := strings.TrimSuffix(strings.Repeat(`"parallel", `, len(loops)), " ") + ` "reduction"`
	g.emit("linalg.generic {indexing_maps = [%s], iterator_types = [%s]} ins(%s : %s) outs(%s : %s) {",
		strings.Join(maps, ", "), iters, strings.Join(insV, ", "), strings.Join(insT, ", "), strings.Join(outV, ", "), strings.Join(outT, ", "))
	tag := g.n
	g.cload = map[*IndexExpr]mval{}
	g.env = append(g.env, map[string]mval{})
	for k, ld := range loads {
		a := mval{name: fmt.Sprintf("%%%s_in%d_%d", ld.ex.Base, k, tag), ty: "f32"}
		g.cload[ld.ex], args = a, append(args, a.name+": f32")
	}
	for _, s := range stores {
		a := mval{name: fmt.Sprintf("%%%s_acc%d", s.acc, tag), ty: "f32"}
		g.bind(s.acc, a)
		args = append(args, a.name+": f32")
	}
	g.emit("^bb0(%s):", strings.Join(args, ", "))
	ind := g.ind
	g.ind += "  "
	err := func() error {
		for _, s := range rbody {
			switch b := s.(type) {
			case *VarDeclStmt:
				want := ""
				if b.Type != nil {
					want = mlirScalar(valTy(*b.Type))
				}
				v, err := g.coerce(b.Init, want)
				if err != nil {
					return err
				}
				g.bind(b.Name, v)
			case *AssignStmt:
				v, err := g.coerce(b.Value, "f32")
				if err != nil {
					return err
				}
				g.bind(b.Name, v)
			}
		}
		var ys, yts []string
		for _, s := range stores {
			v, _ := g.lookup(s.acc)
			ys, yts = append(ys, v.name), append(yts, "f32")
		}
		g.emit("linalg.yield %s : %s", strings.Join(ys, ", "), strings.Join(yts, ", "))
		return nil
	}()
	g.ind = ind
	g.env, g.cload = g.env[:len(g.env)-1], nil
	if err != nil {
		return false, err
	}
	g.emit("}")
	// The outer index leaves the nest equal to its bound.
	iv, _ := g.lookup(outer.iv)
	n := g.op("i64", "arith.constant %d : i64", outer.n)
	g.emit("memref.store %s, %s[] : memref<i64>", n.name, iv.slot)
	return true, nil
}

// viewable: every index with a nonzero stride is a loop of the nest, strides and offset non-negative.
func (g *mgen) viewable(a affine, loops []cloop) bool {
	if len(a.coef) == 0 || a.off < 0 {
		return false
	}
	n := 0
	for _, l := range loops {
		if s, ok := a.coef[l.iv]; ok {
			if s <= 0 {
				return false
			}
			n++
		}
	}
	return n == len(a.coef)
}

// view reinterprets a rank-1 tensor as the strided N-d memref an affine access walks.
func (g *mgen) view(base string, a affine, loops []cloop) mval {
	t := g.tmem[base]
	var sizes, strides []string
	for _, l := range loops {
		if s := a.coef[l.iv]; s != 0 {
			sizes, strides = append(sizes, strconv.FormatInt(l.n, 10)), append(strides, strconv.FormatInt(s, 10))
		}
	}
	layout := fmt.Sprintf("strided<[%s]>", strings.Join(strides, ", "))
	if a.off != 0 {
		layout = fmt.Sprintf("strided<[%s], offset: %d>", strings.Join(strides, ", "), a.off)
	}
	space := ""
	if k := strings.Index(t.ty, ", #"); k >= 0 {
		space = t.ty[k : len(t.ty)-1]
	}
	ty := fmt.Sprintf("memref<%sxf32, %s%s>", strings.Join(sizes, "x"), layout, space)
	return g.op(ty, "memref.reinterpret_cast %s to offset: [%d], sizes: [%s], strides: [%s] : %s to %s",
		t.ssa, a.off, strings.Join(sizes, ", "), strings.Join(strides, ", "), t.ty, ty)
}
