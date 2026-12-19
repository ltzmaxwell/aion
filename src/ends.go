package main

import (
	"fmt"
	"slices"
	"strings"
)

// Which functions always end: no call runs forever, it returns or stops the program with an error.
// This only informs. A function that is not shown to end is accepted; a `decreases` that is
// certainly false is refused.

// endGap is a place in a function that is not shown to end.
type endGap struct {
	Span    Span
	Why     string
	clauses []Expr // `decreases` expressions; the gap closes when Viper checked one of them
}

type endCall struct {
	fn *FnDecl
	sp Span
}

// fnEnd is the verdict on one function by itself; its calls are followed in endsOf.
type fnEnd struct {
	fn    *FnDecl
	gaps  []endGap
	calls []endCall
	kept  map[callClause]bool // requires that checkCall could not read, and whether they hold
}

type callClause struct {
	callee, claim string
	line, col     int
}

// keepsClauses judges the requires with a nil test in them: only this walk follows nil.
func (p *prover) keepsClauses(x *CallExpr, fn *FnDecl, vals []symVal, pre map[string]lin) {
	for _, ct := range fn.Contracts {
		if ct.Kind != "requires" && ct.Kind != "preserves" {
			continue
		}
		if _, ok := constraints(ct.Expr, pre); ok {
			continue
		}
		k := callClause{fn.Name, claimOf(ct.Expr), x.Span.Line, x.Span.Col}
		before, seen := p.np.ends.out.kept[k]
		p.np.ends.out.kept[k] = (before || !seen) && (p.dead() || p.needUnproven(ct.Expr, fn, vals, pre) == "")
	}
}

// UnprovenCall is a call whose `requires` is only tested at run time.
type UnprovenCall struct {
	Fn     string `json:"fn"`
	Line   int    `json:"line"`
	Callee string `json:"callee"`
	Claim  string `json:"claim"`
}

// settleUnread marks as proven what keepsClauses showed, and lists the rest apart from obs.
func settleUnread(obs []Obligation, ends []fnEnd) (settled []Obligation, open []UnprovenCall) {
	kept := map[string]map[callClause]bool{}
	for _, e := range ends {
		kept[e.fn.Name] = e.kept
	}
	for _, o := range obs {
		if o.Formula == notLinear {
			switch {
			case kept[o.Fn][callClause{o.Callee, o.Claim, o.Line, o.Col}]:
				o.Formula, o.Status = "each part holds at this call", "proven"
			case o.Kind == "requires":
				open = append(open, UnprovenCall{o.Fn, o.Line, o.Callee, o.Claim})
				continue
			default: // a `preserves` is not tested at run time
				o.Formula = "outside the built-in prover (requires --viper)"
			}
		}
		settled = append(settled, o)
	}
	return settled, open
}

// measure is a whole number that must get smaller each time round a loop, and not go below zero.
type measure struct {
	expr    Expr
	written bool
	from    lin // its value at the top of the loop
	floor   bool
	proven  bool // on every way round so far
	wrong   bool // on every way round so far, it certainly does not shrink or is below zero
}

// endWalk is what a prover collects while it looks for ways to run forever.
type endWalk struct {
	rec    *recursion
	out    fnEnd
	loops  map[*WhileStmt]bool
	calls  map[*CallExpr]bool
	wrong  *Diagnostic
	keys   []string        // measures that could show the recursion of a function without `decreases`
	lost   map[string]bool // those that did not hold at some call
	falseC int             // recursive calls where the written measure is certainly wrong
	recC   int             // recursive calls
}

// recursion groups functions that can call each other.
type recursion struct {
	group map[*FnDecl]int
	self  map[*FnDecl]bool // in a cycle
	size  map[int]int
}

func (r *recursion) together(a, b *FnDecl) bool {
	return r.self[a] && r.self[b] && r.group[a] == r.group[b]
}

// promiseCalls lists the functions that run when the promises of fn are tested.
func promiseCalls(fn *FnDecl, funcs map[string]*FnDecl, add func(*FnDecl, Span)) {
	look := func(cts []Contract) {
		for _, ct := range cts {
			if ct.Expr == nil || ct.Kind == "decreases" || ct.Kind == "nopanic_if" {
				continue
			}
			visitExpr(ct.Expr, func(e Expr) {
				if c, ok := e.(*CallExpr); ok && funcs[c.Callee] != nil && !funcs[c.Callee].Ghost {
					add(funcs[c.Callee], ct.Span)
				}
			}, nil)
		}
	}
	look(fn.Contracts)
	visitStmts(fn.Body, func(Expr) {}, func(s Stmt) {
		if w, ok := s.(*WhileStmt); ok {
			look(w.Invariants)
		}
	})
}

func (p *prover) recursionOf() *recursion {
	r := &recursion{group: map[*FnDecl]int{}, self: map[*FnDecl]bool{}, size: map[int]int{}}
	next := map[*FnDecl][]*FnDecl{}
	var order []*FnDecl
	for _, fn := range p.rules.all {
		if p.funcs[fn.Name] != fn {
			continue
		}
		order = append(order, fn)
		add := func(to *FnDecl, _ Span) { next[fn] = append(next[fn], to) }
		promiseCalls(fn, p.funcs, add)
		visitStmts(fn.Body, func(e Expr) {
			if c, ok := e.(*CallExpr); ok && p.funcs[c.Callee] != nil {
				add(p.funcs[c.Callee], c.Span)
			}
		}, nil)
	}
	// Tarjan's algorithm: a group is a set of functions that all reach each other.
	num, low, on := map[*FnDecl]int{}, map[*FnDecl]int{}, map[*FnDecl]bool{}
	var stack []*FnDecl
	var visit func(*FnDecl)
	visit = func(fn *FnDecl) {
		num[fn] = len(num) + 1
		low[fn] = num[fn]
		stack, on[fn] = append(stack, fn), true
		for _, to := range next[fn] {
			if num[to] == 0 {
				visit(to)
				low[fn] = min(low[fn], low[to])
			} else if on[to] {
				low[fn] = min(low[fn], num[to])
			}
			r.self[fn] = r.self[fn] || to == fn
		}
		if low[fn] != num[fn] {
			return
		}
		for top := (*FnDecl)(nil); top != fn; {
			top, stack = stack[len(stack)-1], stack[:len(stack)-1]
			on[top] = false
			r.group[top] = num[fn]
			r.size[num[fn]]++
		}
	}
	for _, fn := range order {
		if num[fn] == 0 {
			visit(fn)
		}
	}
	for _, fn := range order {
		r.self[fn] = r.self[fn] || r.size[r.group[fn]] > 1
	}
	return r
}

// judgeEnds walks fn once more with its own prover, so nothing it assumes reaches the obligations.
func (p *prover) judgeEnds(fn *FnDecl, rec *recursion) (fnEnd, *Diagnostic) {
	w := &endWalk{rec: rec, out: fnEnd{fn: fn, kept: map[callClause]bool{}}, loops: map[*WhileStmt]bool{}, calls: map[*CallExpr]bool{}, lost: map[string]bool{}}
	pe := p.sideProver()
	pe.np = &stopWalk{noted: map[string]bool{}, reached: map[any]bool{}, skipped: map[any]bool{}, entry: map[string]bool{}, ends: w}
	pe.beginFn(fn)
	if rec.self[fn] && rec.size[rec.group[fn]] == 1 && fnFirstDecreases(fn) == nil {
		w.keys = measureKeys(pe.paramEnv(fn))
	}
	pe.walkScoped(fn.Body)
	if pe.diag != nil {
		w.gap(fn.Span, "it is not understood by the prover")
	}
	for _, g := range pe.np.unreached(fn) {
		w.gap(g.Span, g.What)
	}
	for _, l := range loopsOf(fn) { // in source order
		if ok, judged := w.loops[l]; judged && !ok {
			why := "this loop has no `decreases`, and none is found from its condition"
			if len(l.Decreases) > 0 {
				why = "the `decreases` of this loop is not proven"
			}
			w.gap(l.Span, why, clausesOf(l.Decreases)...)
		}
	}
	w.closeRecursion(fn)
	promiseCalls(fn, p.funcs, func(to *FnDecl, sp Span) {
		if rec.together(fn, to) {
			w.gap(sp, fmt.Sprintf("this promise calls %q, which calls this function again", sourceNames(to.Name)))
		}
		w.out.calls = append(w.out.calls, endCall{to, sp})
	})
	w.ruleCalls(p, fn)
	slices.SortStableFunc(w.out.gaps, func(a, b endGap) int { return a.Span.Line - b.Span.Line })
	return w.out, w.wrong
}

func loopsOf(fn *FnDecl) (out []*WhileStmt) {
	visitStmts(fn.Body, func(Expr) {}, func(s Stmt) {
		if l, ok := s.(*WhileStmt); ok {
			out = append(out, l)
		}
	})
	return out
}

func clausesOf(cts []Contract) (out []Expr) {
	for _, ct := range cts {
		if ct.Kind == "decreases" && ct.Expr != nil {
			out = append(out, ct.Expr)
		}
	}
	return out
}

func (w *endWalk) gap(sp Span, why string, clauses ...Expr) {
	w.out.gaps = append(w.out.gaps, endGap{sp, sourceNames(why), clauses})
}

// ruleCalls adds the functions that a struct's rule may run wherever such a struct is made or changed.
func (w *endWalk) ruleCalls(p *prover, fn *FnDecl) {
	if len(p.rules.inRule) == 0 {
		return
	}
	if !p.rules.inRule[fn.Name] {
		for _, to := range p.rules.all {
			if p.rules.inRule[to.Name] && !to.Ghost {
				w.out.calls = append(w.out.calls, endCall{to, fn.Span})
			}
		}
		return
	}
	visitStmts(fn.Body, func(e Expr) {
		if _, ok := e.(*StructLitExpr); ok {
			w.gap(e.exprSpan(), "a struct's rule calls this function, which makes a struct itself")
		}
	}, func(s Stmt) {
		switch s.(type) {
		case *FieldAssignStmt, *WithStmt:
			w.gap(s.stmtSpan(), "a struct's rule calls this function, which changes a struct itself")
		}
	})
}

// maxGuesses bounds the measures tried for one loop: each costs more the longer the condition is.
const maxGuesses = 8

// startLoop picks the measures of a loop, at its top and before the condition runs.
func (p *prover) startLoop(j *jumpCtx) {
	if p.np == nil || p.np.ends == nil {
		return
	}
	s := j.stmt
	for _, e := range clausesOf(s.Decreases) {
		j.measures = append(j.measures, &measure{expr: e, written: true})
	}
	if len(j.measures) == 0 {
		for _, part := range conjuncts(s.Cond) {
			if b, ok := part.(*BinaryExpr); ok {
				less := func(a, b Expr) {
					j.measures = append(j.measures, &measure{expr: &BinaryExpr{Op: "-", Left: b, Right: a}})
				}
				switch b.Op {
				case "<", "<=":
					less(b.Left, b.Right)
				case ">", ">=":
					less(b.Right, b.Left)
				case "!=":
					less(b.Left, b.Right)
					less(b.Right, b.Left)
				}
			}
		}
	}
	kept := j.measures[:0]
	for _, m := range j.measures {
		var ok bool
		if m.from, ok = p.measureNow(m, j.depth); !ok {
			continue
		}
		same := func(k *measure) bool { return linEqual(k.from, m.from) }
		if !m.written && (len(kept) == maxGuesses || slices.ContainsFunc(kept, same)) {
			continue
		}
		m.proven, m.wrong = true, true
		kept = append(kept, m)
	}
	j.measures = kept
}

// measureNow is the value of m at this point, read with the names visible at the loop itself.
func (p *prover) measureNow(m *measure, depth int) (lin, bool) {
	look := p.lookAt(depth)
	if b, ok := m.expr.(*BinaryExpr); ok && !m.written {
		l, ok1 := p.wholeNumber(b.Left, depth, look)
		r, ok2 := p.wholeNumber(b.Right, depth, look)
		if !ok1 || !ok2 {
			return lin{}, false
		}
		return safeSubLin(l, r)
	}
	return p.wholeNumber(m.expr, depth, look)
}

func (p *prover) wholeNumber(e Expr, depth int, look typeLookup) (lin, bool) {
	if _, lit := e.(*IntLitExpr); !lit && !isIntType(p.typeOf(e, look).Name) || p.isTier2Invariant(e) || !p.exactInMath(e, look) {
		return lin{}, false
	}
	return linearize(e, p.viewEnv(e, depth))
}

func (p *prover) notNegative(l lin) bool {
	if l.isConst() { // looking for help among the facts is slow, and none can change a number
		return l.k >= 0
	}
	last := p.facts[max(0, len(p.facts)-16):] // a loop's own condition is among these
	return provesRel(p.bx, last, cons{l, ">="}) || provesRel(p.bx, p.facts, cons{l, ">="})
}

// inLoop notes which measures the condition keeps from going below zero.
func (p *prover) inLoop(j *jumpCtx) {
	for _, m := range j.measures {
		m.floor = p.notNegative(m.from)
	}
}

// roundLoop judges the measures where the body goes back to the top.
func (p *prover) roundLoop(j *jumpCtx) {
	if p.np == nil || p.np.ends == nil || p.dead() {
		return
	}
	j.rounds++
	for _, m := range j.measures {
		now, ok := p.measureNow(m, j.depth)
		m.proven = m.proven && ok && p.smaller(m.from, now) && (m.floor || p.notNegative(m.from))
		m.wrong = m.wrong && m.written && ok && p.failsToShrink(m.from, now)
	}
}

// smaller: going from `from` to `to`, a measure certainly goes down.
func (p *prover) smaller(from, to lin) bool {
	d, ok := safeSubLin(from, to)
	if ok {
		d, ok = d.safeAdd(linConst(-1))
	}
	return ok && p.notNegative(d)
}

// failsToShrink: it certainly does not go down, or is below zero.
func (p *prover) failsToShrink(from, to lin) bool {
	if d, ok := safeSubLin(to, from); ok && p.notNegative(d) {
		return true
	}
	return p.smaller(linConst(0), from)
}

func (p *prover) endLoop(j *jumpCtx) {
	if p.np == nil || p.np.ends == nil {
		return
	}
	w, ok := p.np.ends, j.rounds == 0
	for _, m := range j.measures {
		ok = ok || m.proven
		if j.rounds > 0 && m.written && m.wrong && w.wrong == nil {
			w.wrong = p.falseMeasure(m.expr, "every time round this loop")
		}
	}
	if before, seen := w.loops[j.stmt]; seen {
		ok = ok && before
	}
	w.loops[j.stmt] = ok
}

func (p *prover) falseMeasure(e Expr, when string) *Diagnostic {
	file := p.fn.File
	if file == "" {
		file = p.file
	}
	return &Diagnostic{ErrorCode: "E315_DECREASES_FALSE", File: file, Span: e.exprSpan(),
		Message:       sourceNames(fmt.Sprintf("`decreases %s` in %q is false: %s it does not get smaller, or is below zero", formatExprShort(e), p.fn.Name, when)),
		SuggestedEdit: "name a whole number that gets smaller each time and never goes below zero, or remove the clause"}
}

// measureKeys lists what may show a recursion: a whole-number input, or the gap between two.
func measureKeys(env map[string]lin) []string {
	var names, out []string
	for k := range env {
		names = append(names, k)
	}
	slices.Sort(names)
	out = append(out, names...)
	if len(names) <= 12 {
		for _, a := range names {
			for _, b := range names {
				if a != b {
					out = append(out, a+" - "+b)
				}
			}
		}
	}
	return out
}

func keyValue(k string, env map[string]lin) (lin, bool) {
	a, b, pair := strings.Cut(k, " - ")
	l, ok := env[a]
	if !pair || !ok {
		return l, ok
	}
	r, ok := env[b]
	if !ok {
		return lin{}, false
	}
	return safeSubLin(l, r)
}

// endCallee judges a call of a known function. A call that may come back here needs a measure.
func (p *prover) endCallee(x *CallExpr, fn *FnDecl, pre map[string]lin) {
	w := p.np.ends
	if len(fn.Params) > 0 && fn.Params[0].Name == "self__" {
		switch {
		case strings.HasPrefix(fn.Name, "call__"), strings.HasPrefix(fn.Name, "dyn__"):
			w.gap(x.Span, "the function called here is not known, so it may run forever")
			return
		}
	}
	w.out.calls = append(w.out.calls, endCall{fn, x.Span})
	if !w.rec.together(p.fn, fn) || p.dead() {
		return
	}
	w.recC++
	mine, theirs := fnFirstDecreases(p.fn), fnFirstDecreases(fn)
	ok := false
	if mine != nil && theirs != nil {
		from, ok1 := p.inputMeasure(mine, p.fn, p.paramEnv(p.fn))
		to, ok2 := p.inputMeasure(theirs, fn, pre)
		if ok1 && ok2 {
			ok = p.smaller(from, to) && p.notNegative(from)
			if !ok && p.failsToShrink(from, to) {
				w.falseC++
			}
		}
	}
	env := p.paramEnv(p.fn)
	for _, k := range w.keys {
		if w.lost[k] {
			continue
		}
		from, ok1 := keyValue(k, env)
		to, ok2 := keyValue(k, pre)
		if !ok1 || !ok2 || !p.smaller(from, to) || !p.notNegative(from) {
			w.lost[k] = true
		}
	}
	if before, seen := w.calls[x]; seen {
		ok = ok && before
	}
	w.calls[x] = ok
}

func (p *prover) inputMeasure(e Expr, fn *FnDecl, env map[string]lin) (lin, bool) {
	look := clauseLook(fn)
	if !isIntType(p.typeOf(e, look).Name) || p.isTier2Invariant(e) || !p.exactInMath(e, look) {
		return lin{}, false
	}
	return linearize(e, env)
}

// closeRecursion turns the recursive calls of fn into gaps, unless one measure covers them all.
func (w *endWalk) closeRecursion(fn *FnDecl) {
	if w.wrong == nil && w.recC > 0 && w.falseC == w.recC {
		p := &prover{fn: fn}
		w.wrong = p.falseMeasure(fnFirstDecreases(fn), "at each call that comes back to this function")
	}
	for _, k := range w.keys {
		if !w.lost[k] {
			return
		}
	}
	visitStmts(fn.Body, func(e Expr) {
		x, isCall := e.(*CallExpr)
		if !isCall {
			return
		}
		if ok, judged := w.calls[x]; judged && !ok {
			name := sourceNames(x.Callee)
			if d := fnFirstDecreases(fn); d != nil {
				w.gap(x.Span, fmt.Sprintf("the `decreases` is not proven at this call of %q", name), d)
			} else {
				w.gap(x.Span, fmt.Sprintf("this call of %q comes back here, and there is no `decreases`", name))
			}
		}
	}, nil)
}

// endingBuiltins finish by themselves. The others wait for a lock, a thread, a file or the network.
var endingBuiltins = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(`assert str_byte args_len args_get env_get env_has ed25519_pubkey ed25519_sign
		ed25519_verify sig_trap_shutdown sig_shutdown_requested mutex_new mutex_free chan_new chan_free chan_len
		slice_u8 slice_i64 slice_f32 slice_str`) {
		m[n] = true
	}
	return m
}()

func (p *prover) endBuiltin(x *CallExpr) {
	n := x.Callee
	for _, pre := range []string{"make_slice_", "make_chan:", "make_mutex:"} {
		if strings.HasPrefix(n, pre) {
			return
		}
	}
	if !calmBuiltin(n) && !endingBuiltins[n] && !isSimdBuiltin(n) {
		p.np.ends.gap(x.Span, fmt.Sprintf("`%s` may wait for something outside this function", n))
	}
}

// endUnknown notes a call of code that is not known here.
func (p *prover) endUnknown(x *CallExpr, kind calleeKind) {
	if p.np == nil || p.np.ends == nil || x.Callee == "cap" {
		return
	}
	if kind == calleeCap {
		p.np.ends.gap(x.Span, fmt.Sprintf("`%s` may wait for something outside this function", x.Callee))
		return
	}
	p.np.ends.gap(x.Span, fmt.Sprintf("`%s` may run any function, so it may run forever", x.Callee))
}

// dischargeEnds closes the gaps whose `decreases` Viper checked.
func dischargeEnds(f *File, looked func(fn, kind string, node any) bool) {
	for i := range f.Ends {
		e := &f.Ends[i]
		e.gaps = slices.DeleteFunc(e.gaps, func(g endGap) bool {
			return len(g.clauses) == 1 && looked(e.fn.Name, "decreases", g.clauses[0])
		})
	}
}

// UnshownEnd names a function that is not shown to end, and the first reason.
type UnshownEnd struct {
	Fn   string `json:"fn"`
	Line int    `json:"line"`
	Why  string `json:"why"`
}

// endsOf follows the calls: a function ends when its own code does and everything it calls does.
func endsOf(f *File) (always []string, not []UnshownEnd) {
	open := map[*FnDecl]*UnshownEnd{}
	for _, e := range f.Ends {
		if len(e.gaps) > 0 {
			open[e.fn] = &UnshownEnd{e.fn.Name, e.gaps[0].Span.Line, e.gaps[0].Why}
		}
	}
	for changed := true; changed; {
		changed = false
		for _, e := range f.Ends {
			for _, c := range e.calls {
				if open[e.fn] != nil {
					break
				}
				why := ""
				switch {
				case c.fn.ExternABI != "":
					why = fmt.Sprintf("%q is not written in Aion", sourceNames(c.fn.Name))
				case c.fn.Imported && !c.fn.Ends || open[c.fn] != nil:
					why = fmt.Sprintf("it calls %q, which is not shown to end", sourceNames(c.fn.Name))
				default:
					continue
				}
				open[e.fn] = &UnshownEnd{e.fn.Name, c.sp.Line, why}
				changed = true
			}
		}
	}
	for _, e := range f.Ends {
		if u := open[e.fn]; u != nil {
			not = append(not, *u)
		} else {
			always = append(always, e.fn.Name)
		}
	}
	return always, not
}

// unprovenDecreases warns about each `decreases` that is written but not proven.
func unprovenDecreases(f *File) (out []string) {
	for _, e := range f.Ends {
		file := e.fn.File
		if file == "" {
			file = f.Path
		}
		for _, g := range e.gaps {
			if len(g.clauses) > 0 {
				out = append(out, fmt.Sprintf("%s:%d:%d: warning: in %q %s, so it is not shown that this ends",
					file, g.Span.Line, g.Span.Col, sourceNames(e.fn.Name), g.Why))
			}
		}
	}
	return out
}

// trustLines says in words what a certificate does and does not show.
func trustLines(c Cert) []string {
	t := c.TrustSummary
	if t == nil {
		return nil
	}
	n := len(t.ProvenFns)
	out := []string{fmt.Sprintf("  fully_proven=%t: %d of %d functions here are proven", c.FullyProven, n, n+len(t.RuntimeCheckedFns)+len(t.UnsafeFns))}
	list := func(label string, names []string) {
		if len(names) > 0 {
			out = append(out, "  "+label+": "+sourceNames(strings.Join(names, ", ")))
		}
	}
	stated := map[string]bool{}
	for _, fn := range t.NothingStated {
		stated[fn] = true
	}
	var open []string
	for _, fn := range t.RuntimeCheckedFns {
		if !stated[fn] {
			open = append(open, fn)
		}
	}
	list("proven, for every call that returns", t.ProvenFns)
	list("not proven, tested at run time or not at all", open)
	for _, u := range t.UnprovenCalls {
		out = append(out, fmt.Sprintf("  tested at run time: %s (line %d) calls %s, which requires %s", sourceNames(u.Fn), u.Line, sourceNames(u.Callee), u.Claim))
	}
	for _, h := range t.HiddenPromises {
		out = append(out, "  not proven: "+h.String())
	}
	list("promises nothing to prove", t.NothingStated)
	list("trusted, not written in Aion", t.UnsafeFns)
	list("trusted from the certificates of imports", t.AssumedFns)
	out = append(out, confirmLines(c)...)
	list("always ends", t.AlwaysEnds)
	for _, u := range t.NotShownToEnd {
		out = append(out, fmt.Sprintf("  not shown to end: %s (line %d: %s)", sourceNames(u.Fn), u.Line, u.Why))
	}
	return out
}
