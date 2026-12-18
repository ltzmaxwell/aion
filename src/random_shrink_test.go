package main

// The shrinker makes a program that shows a fault small: it removes one part after the other as long
// as the fault stays.

// copyProg copies everything but the types.
func (p *mprog) copyProg() *mprog {
	fns := map[*mfunc]*mfunc{}
	for _, f := range p.fns {
		c := *f
		fns[f] = &c
	}
	var stmts func(b []*mstmt) []*mstmt
	var expr func(e *mexpr) *mexpr
	exprs := func(es []*mexpr) (out []*mexpr) {
		for _, e := range es {
			out = append(out, expr(e))
		}
		return out
	}
	expr = func(e *mexpr) *mexpr {
		if e == nil {
			return nil
		}
		c := *e
		c.a, c.body, c.n = exprs(e.a), stmts(e.body), append([]int(nil), e.n...)
		if e.fn != nil {
			c.fn = fns[e.fn]
		}
		return &c
	}
	stmts = func(b []*mstmt) (out []*mstmt) {
		for _, s := range b {
			c := *s
			c.e, c.b = exprs(s.e), nil
			for _, in := range s.b {
				c.b = append(c.b, stmts(in))
			}
			out = append(out, &c)
		}
		return out
	}
	q := &mprog{types: append([]*mtype(nil), p.types...), ifcs: append([]string(nil), p.ifcs...), consts: append([]*mconst(nil), p.consts...)}
	for _, f := range p.fns {
		c := fns[f]
		c.requires, c.ensures, c.body = exprs(f.requires), exprs(f.ensures), stmts(f.body)
		q.fns = append(q.fns, c)
	}
	return q
}

// edit makes the k-th possible change. It is false when there are no more.
func (p *mprog) edit(k int) (done bool) {
	now := func() bool { k--; return k == -1 }
	var stmts func(b *[]*mstmt) bool
	var expr func(e **mexpr) bool
	expr = func(e **mexpr) bool {
		x := *e
		if x == nil || x.op == "lit" {
			return false
		}
		if x.t != nil && !x.mut {
			if x.t.kind == "int" && now() {
				*e = lit(x.t, 0)
				return true
			}
			if x.t.kind == "int" && now() {
				*e = lit(x.t, 1)
				return true
			}
			if x.t.kind == "bool" && now() {
				*e = &mexpr{op: "lit", t: x.t, v: true}
				return true
			}
			if x.t.kind == "bool" && now() {
				*e = &mexpr{op: "lit", t: x.t, v: false}
				return true
			}
			for _, a := range x.a {
				if a != nil && a.t != nil && a.t.name == x.t.name && now() {
					*e = a
					return true
				}
			}
		}
		if x.op == "struct" {
			for i := range x.a {
				if now() {
					x.a, x.n = append(x.a[:i:i], x.a[i+1:]...), append(x.n[:i:i], x.n[i+1:]...)
					return true
				}
			}
		}
		for i := range x.a {
			if expr(&x.a[i]) {
				return true
			}
		}
		return stmts(&x.body)
	}
	stmts = func(b *[]*mstmt) bool {
		for i, s := range *b {
			if now() {
				*b = append((*b)[:i:i], (*b)[i+1:]...)
				return true
			}
			for _, in := range s.b {
				if s.op != "defer" && now() {
					*b = append(append((*b)[:i:i], in...), (*b)[i+1:]...)
					return true
				}
			}
			if s.op == "if" && len(s.b) > 1 && now() {
				s.b = s.b[:1]
				return true
			}
			if s.op == "switch" {
				for j := range s.b {
					if len(s.b) > 1 && j+1 < len(s.e) && now() {
						s.e, s.b = append(s.e[:j+1:j+1], s.e[j+2:]...), append(s.b[:j:j], s.b[j+1:]...)
						return true
					}
				}
			}
			for j := range s.b {
				if s.op != "defer" && stmts(&s.b[j]) {
					return true
				}
			}
			for j := range s.e {
				if expr(&s.e[j]) {
					return true
				}
			}
		}
		return false
	}
	for i := len(p.fns) - 2; i >= 0; i-- {
		if now() {
			p.fns = append(p.fns[:i:i], p.fns[i+1:]...)
			return true
		}
	}
	for i := range p.types {
		if now() {
			p.types = append(p.types[:i:i], p.types[i+1:]...)
			return true
		}
	}
	for i := range p.consts {
		if now() {
			p.consts = append(p.consts[:i:i], p.consts[i+1:]...)
			return true
		}
	}
	for i := range p.ifcs {
		if now() {
			p.ifcs = append(p.ifcs[:i:i], p.ifcs[i+1:]...)
			return true
		}
	}
	for _, f := range p.fns {
		for _, cs := range []*[]*mexpr{&f.requires, &f.ensures} {
			for i := range *cs {
				if now() {
					*cs = append((*cs)[:i:i], (*cs)[i+1:]...)
					return true
				}
			}
		}
		if stmts(&f.body) {
			return true
		}
	}
	return false
}

// tryAnswer is answer, or nil for a program that makes no sense after a change.
func (p *mprog) tryAnswer(seed int64) (c *randomCase) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return p.answer(seed, 0)
}

// shrink returns the smallest program found that shows a fault of the same kind.
func (rb *randomBench) shrink(f randomFault, steps int) randomFault {
	same := func(p *mprog) (randomFault, bool) {
		c := p.tryAnswer(f.c.seed)
		if c == nil {
			return f, false
		}
		for _, g := range rb.ask([]*randomCase{c}, f.tool) {
			if g.tool == f.tool && g.family() == f.family() {
				return g, true
			}
		}
		return f, false
	}
	for changed := true; changed; {
		changed = false
		for k := 0; steps > 0; {
			p := f.c.p.copyProg()
			if !p.edit(k) {
				break
			}
			steps--
			if g, ok := same(p); ok {
				f, changed = g, true
			} else {
				k++
			}
		}
	}
	return f
}

func (f randomFault) family() string {
	k := f.kind()
	return k[:min(len(k), 45)]
}
