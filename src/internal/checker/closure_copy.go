package checker

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// A closure copies the variables it only reads, where Go would share them. So a variable may not
// change while a closure that copied it can still run: E320 refuses each such change. The check
// follows, path by path, which variables may hold which closures.

// copyFact says that a value may hold the closure lit, which copied (or, with ref, writes) the outer
// variable name. With no name it only says which closure is held; with no lit, that an unknown one
// is, which came from `from`.
type copyFact struct {
	name string
	lit  *FnLitExpr
	from string
	ref  bool
	old  bool // the variable has changed since, at `at`
	at   Span
}

// Where an unknown closure came from: a parameter, or "?" and the captured variable, if there is one.
// A named function changes nothing and keeps nothing but in what it is given.
const fromArg, fromSomewhere, fromName = "parameter", "?", "function"

func (ft copyFact) unknown() bool { return ft.lit == nil && ft.from != fromName }

// copyFacts is never changed in place, so states can share it.
type copyFacts map[copyFact]bool

// copyState maps a variable to what its value may hold; nil is a place no path reaches.
type copyState map[string]copyFacts

// escaped stands for every place that is not a local variable: a closure there may run at any time.
// A closure that is returned waits for the defers.
const escaped, returned = "", "return"

func joinFacts(a, b copyFacts) copyFacts {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	more := false
	for ft := range b {
		more = more || !a[ft]
	}
	if !more {
		return a
	}
	out := maps.Clone(a)
	maps.Copy(out, b)
	return out
}

func joinStates(a, b copyState) copyState {
	if a == nil {
		return maps.Clone(b)
	}
	out := maps.Clone(a)
	for h, fs := range b {
		out[h] = joinFacts(out[h], fs)
	}
	return out
}

func sameStates(a, b copyState) bool {
	return maps.EqualFunc(a, b, func(x, y copyFacts) bool { return len(x) == len(y) && maps.Equal(x, y) })
}

// closureCopies is what the check of one file needs to know about types and functions.
type closureCopies struct {
	c      *Checker
	holds  map[string]bool // by type: a value of it may hold a closure
	spawns map[*FnDecl]bool
	lits   map[*FnLitExpr]*litEffects // of the function being checked
	copied map[string]bool            // the variables that they copy
}

// checkClosureCopies refuses a change of a variable that a closure copied and may still use.
func checkClosureCopies(f *File) *Diagnostic {
	cc := &closureCopies{holds: map[string]bool{}, lits: map[*FnLitExpr]*litEffects{}, c: &Checker{unit: f, structs: map[string]*StructDecl{},
		enums: map[string]*EnumDecl{}, ifaces: map[string]*InterfaceDecl{}, funcs: map[string]*FnDecl{}}}
	for _, sd := range f.Structs {
		cc.c.structs[sd.Name] = sd
	}
	for _, ed := range f.Enums {
		cc.c.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		cc.c.ifaces[id.Name] = id
	}
	for _, fn := range f.Funcs {
		cc.c.funcs[fn.Name] = fn
	}
	var bad []Diagnostic
	for _, fn := range f.Funcs {
		if fn.Imported || fn.Ghost || len(fn.TypeParams) > 0 || fn.Template != nil && fn.Template.Imported {
			continue
		}
		file := fn.File
		if file == "" {
			file = f.Path
		}
		cc.setFile(file, fn.Body)
		if len(cc.lits) == 0 {
			continue
		}
		bad = append(bad, cc.function(file, fn)...)
	}
	return joinDiags(bad)
}

// mayHold reports whether a value of type ty may hold a closure.
func (cc *closureCopies) mayHold(ty TypeRef) bool {
	seen := map[string]bool{}
	h := cc.partHolds(ty, seen)
	if !h { // then no part does; a "no" on the way to a "yes" may be a type that was not finished
		maps.Copy(cc.holds, seen)
	}
	return h
}

func (cc *closureCopies) partHolds(ty TypeRef, seen map[string]bool) bool {
	switch ty.Name {
	case "Func":
		return true
	case "Slice", "Ref", "Chan", "Mutex":
		return cc.partHolds(cc.c.elemTypeFromKey(ty.DType, ty.Span), seen)
	case "Array":
		return cc.partHolds(cc.c.elemType(ty, ty.Span), seen)
	case "Map":
		return cc.partHolds(cc.c.mapValType(ty.DType, ty.Span), seen)
	}
	if h, ok := cc.holds[ty.Name]; ok {
		return h
	}
	if _, ok := seen[ty.Name]; ok {
		return false
	}
	seen[ty.Name] = false
	h := false
	if sd := cc.c.structs[ty.Name]; sd != nil {
		for _, fld := range sd.Fields {
			h = h || cc.partHolds(fld.Type, seen)
		}
	}
	if ed := cc.c.enums[ty.Name]; ed != nil {
		for _, v := range ed.Variants {
			h = h || v.HasType && cc.partHolds(v.Type, seen)
		}
	}
	if cc.c.ifaces[ty.Name] != nil {
		for nm := range cc.c.structs {
			h = h || cc.implements(nm, ty.Name) && cc.partHolds(TypeRef{Name: nm}, seen)
		}
	}
	if h {
		cc.holds[ty.Name] = true
	}
	return h
}

// isHandle: a copy of such a value is still the same object, so a write into it is no change of
// the variable.
func (cc *closureCopies) isHandle(ty TypeRef) bool {
	return ty.Name == "Ref" || ty.Name == "Mutex" || ty.Name == "Chan" || cc.c.ifaces[ty.Name] != nil
}

// sharesHeld: through a value of type ty, a closure can be put where others find it.
func (cc *closureCopies) sharesHeld(ty TypeRef, depth int) bool {
	if depth > 8 || !cc.mayHold(ty) || ty.Name == "Func" {
		return false
	}
	if cc.isHandle(ty) {
		return true
	}
	switch ty.Name {
	case "Slice":
		return cc.sharesHeld(cc.c.elemTypeFromKey(ty.DType, ty.Span), depth+1)
	case "Array":
		return cc.sharesHeld(cc.c.elemType(ty, ty.Span), depth+1)
	case "Map":
		return cc.sharesHeld(cc.c.mapValType(ty.DType, ty.Span), depth+1)
	}
	if sd := cc.c.structs[ty.Name]; sd != nil {
		for _, fld := range sd.Fields {
			if cc.sharesHeld(fld.Type, depth+1) {
				return true
			}
		}
	}
	if ed := cc.c.enums[ty.Name]; ed != nil {
		for _, v := range ed.Variants {
			if v.HasType && cc.sharesHeld(v.Type, depth+1) {
				return true
			}
		}
	}
	return false
}

// startsThread reports whether fn may start a thread, itself or through what it calls.
func (cc *closureCopies) startsThread(fn *FnDecl) bool {
	if cc.spawns == nil {
		cc.spawns = map[*FnDecl]bool{}
		for again := true; again; {
			again = false
			for _, f := range cc.c.unit.Funcs {
				if cc.spawns[f] {
					continue
				}
				visitStmts(f.Body, func(e Expr) {
					if x, ok := e.(*CallExpr); ok && !cc.spawns[f] {
						to := cc.c.unit.ResolvedCalls[x]
						if to == nil {
							to = cc.c.funcs[x.Callee]
						}
						if x.Callee == "thread_spawn" || to != nil && cc.spawns[to] || to == nil && strings.HasSuffix(x.Callee, ".run") {
							cc.spawns[f], again = true, true
						}
					}
				}, nil)
			}
		}
	}
	return cc.spawns[fn]
}

// copyWalker follows one function or closure body.
type copyWalker struct {
	*closureCopies
	file   string
	st     copyState
	types  map[string]TypeRef // of the variables seen so far
	part   map[string]string  // a `with mut` name and the variable it is a part of ("" if shared)
	defers []Stmt             // all of the body; the state has the ones that a path reached
	outs   []string           // variables that the caller sees after the return
	shared []string           // variables that this closure and others write
	owned  []string           // `mut` parameters: the caller may change them after the return
	ends   copyState          // joined over all returns
	breaks []*copyState
	conts  []*copyState
	heads  map[*WhileStmt]copyState // what reached the loop so far, so loops in loops settle fast
	temps  int
	found  map[copyFact]Diagnostic // by closure and variable
}

// litEffects is what a run of a closure can leave behind.
type litEffects struct {
	file string
	ends copyState    // of the variables it writes, `escaped` and `returned`
	once []Diagnostic // errors in the closure itself
	more []Diagnostic // errors if it runs more than once
}

func (cc *closureCopies) setFile(file string, body []Stmt) {
	clear(cc.lits)
	cc.copied = map[string]bool{}
	visitStmts(body, func(e Expr) {
		if fl, ok := e.(*FnLitExpr); ok {
			cc.lits[fl] = &litEffects{file: file}
			for _, ci := range fl.Captures {
				cc.copied[ci.Name] = cc.copied[ci.Name] || !ci.ByRef
			}
		}
	}, nil)
}

func (cc *closureCopies) walker(file string, params []Param) *copyWalker {
	w := &copyWalker{closureCopies: cc, file: file, st: copyState{}, types: map[string]TypeRef{},
		part: map[string]string{}, heads: map[*WhileStmt]copyState{}, found: map[copyFact]Diagnostic{}}
	for _, p := range params {
		w.types[p.Name] = p.Type
		if cc.mayHold(p.Type) {
			w.st[p.Name] = copyFacts{{from: fromArg}: true}
		}
	}
	return w
}

func (cc *closureCopies) function(file string, fn *FnDecl) []Diagnostic {
	w := cc.walker(file, fn.Params)
	for _, p := range fn.Params {
		if p.Mode == ModeMut {
			w.outs = append(w.outs, p.Name)
			if !cc.isHandle(p.Type) {
				w.owned = append(w.owned, p.Name)
			}
		}
	}
	w.stmts(fn.Body)
	w.leave()
	bad := w.errors()
	for fl := range cc.lits {
		bad = append(bad, cc.effects(fl).once...)
	}
	sortDiags(bad)
	return bad
}

// effects follows the body of fl twice, since a second run meets what the first one left.
func (cc *closureCopies) effects(fl *FnLitExpr) *litEffects {
	fx := cc.lits[fl]
	if fx == nil || fx.ends != nil {
		return fx
	}
	fx.ends = copyState{}
	run := func(before copyState) *copyWalker {
		w := cc.walker(fx.file, fl.Params)
		for _, ci := range fl.Captures {
			w.types[ci.Name] = ci.Ty
			if cc.mayHold(ci.Ty) {
				w.st[ci.Name] = copyFacts{{from: fromSomewhere + ci.Name}: true}
			}
			if ci.ByRef {
				w.outs, w.shared = append(w.outs, ci.Name), append(w.shared, ci.Name)
			}
		}
		for _, h := range append([]string{escaped}, w.outs...) {
			w.add(h, before[h])
		}
		w.stmts(fl.Body)
		w.leave()
		return w
	}
	first := run(nil)
	fx.once = first.errors()
	if first.ends != nil {
		fx.ends = first.ends
	}
	second := run(fx.ends)
	for k := range first.found {
		delete(second.found, k)
	}
	fx.more = second.errors()
	return fx
}

func (w *copyWalker) errors() []Diagnostic {
	var bad []Diagnostic
	for _, d := range w.found {
		bad = append(bad, d)
	}
	sortDiags(bad)
	return bad
}

func sortDiags(bad []Diagnostic) {
	sort.Slice(bad, func(i, j int) bool {
		a, b := bad[i], bad[j]
		return before(a.Span, b.Span) || a.Span == b.Span && a.Message < b.Message
	})
}

func (w *copyWalker) refuse(ft copyFact) {
	key := copyFact{name: ft.name, lit: ft.lit}
	if was, ok := w.found[key]; ok && !before(ft.at, was.Span) {
		return
	}
	w.found[key] = Diagnostic{ErrorCode: "E320_CLOSURE_COPY_CHANGED", File: w.file, Span: ft.at,
		Message:       fmt.Sprintf("%q changes here, but the closure made on line %d copied it before and can still run with the old value", ft.name, ft.lit.Span.Line),
		SuggestedEdit: fmt.Sprintf("make the closure after the change, or pass %q to it as a parameter; to keep the old value, let it use a copy: `old := %s`", ft.name, ft.name)}
}

// refuseOwned: a closure that outlives the call copied a variable of the caller, who may change it.
func (w *copyWalker) refuseOwned() {
	for _, h := range append([]string{escaped, returned}, w.outs...) {
		for ft := range w.st[h] {
			for _, p := range w.owned {
				if ft.name == p && !ft.ref && !ft.old {
					w.found[copyFact{name: p, lit: ft.lit}] = Diagnostic{ErrorCode: "E320_CLOSURE_COPY_CHANGED", File: w.file, Span: ft.lit.Span,
						Message:       fmt.Sprintf("this closure copies %q, which the caller can change after the call, and can still run then with the old value", p),
						SuggestedEdit: fmt.Sprintf("to keep the value of now, let it use a copy: `old := %s`", p)}
				}
			}
		}
	}
}

func before(a, b Span) bool { return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col }

// hold keeps fs under a name of its own, so that later changes reach it; drop ends that.
func (w *copyWalker) hold(fs copyFacts) string {
	w.temps++
	nm := fmt.Sprintf("#%d", w.temps)
	w.st[nm] = fs
	return nm
}

func (w *copyWalker) drop(nm string) copyFacts {
	fs := w.st[nm]
	delete(w.st, nm)
	return fs
}

// add puts fs in the variable h as well, and in what h is a part of.
func (w *copyWalker) add(h string, fs copyFacts) {
	if w.st == nil || len(fs) == 0 {
		return
	}
	for {
		w.st[h] = joinFacts(w.st[h], fs)
		up, ok := w.part[h]
		if !ok {
			return
		}
		if h = up; h == escaped {
			w.refuseOld(fs)
		}
	}
}

// change records that the variable name, or the variable it is a part of, gets another value.
func (w *copyWalker) change(name string, at Span) {
	for ; name != ""; name = w.part[name] {
		if !w.copied[name] {
			continue
		}
		for h, fs := range w.st {
			var out copyFacts
			for ft := range fs {
				if ft.name != name || ft.ref || ft.old {
					continue
				}
				if out == nil {
					out = maps.Clone(fs)
				}
				delete(out, ft)
				ft.old, ft.at = true, at
				out[ft] = true
				if h == escaped || h == returned {
					w.refuse(ft)
				}
			}
			if out != nil {
				w.st[h] = out
			}
		}
	}
}

// declare starts a new variable: closures that copied an older one of that name are safe from it.
func (w *copyWalker) declare(name string, ty *TypeRef, fs copyFacts) {
	if w.st == nil || name == "_" || name == "" {
		return
	}
	for h, held := range w.st {
		var out copyFacts
		for ft := range held {
			if ft.name == name && !ft.old {
				if out == nil {
					out = maps.Clone(held)
				}
				delete(out, ft)
			}
		}
		if out != nil {
			w.st[h] = out
		}
	}
	delete(w.part, name)
	delete(w.types, name)
	if ty != nil {
		w.types[name] = *ty
	}
	w.st[name] = fs
}

// withWritten adds what a closure finds in the variables it writes.
func (w *copyWalker) withWritten(fs copyFacts) copyFacts {
	for seen := map[string]bool{}; ; {
		n := len(seen)
		for ft := range fs {
			if ft.ref && !seen[ft.name] {
				seen[ft.name] = true
				fs = joinFacts(fs, w.st[ft.name])
			}
		}
		if len(seen) == n {
			return fs
		}
	}
}

// runs says that the closures in the held value nm may run now.
func (w *copyWalker) runs(nm string, at Span) {
	w.st[nm] = w.withWritten(w.st[nm])
	w.refuseOld(w.st[nm])
	unknown := false
	for ft := range w.st[nm] {
		if ft.ref {
			w.change(ft.name, at)
		}
		unknown = unknown || ft.unknown()
	}
	if unknown {
		for _, v := range w.shared {
			w.change(v, at)
		}
	}
}

func (w *copyWalker) refuseOld(fs copyFacts) {
	for ft := range fs {
		if ft.old {
			w.refuse(ft)
		}
	}
}

// escape puts closures where they may run at any later time.
func (w *copyWalker) escape(fs copyFacts) {
	w.refuseOld(fs)
	w.add(escaped, fs)
}

// leave is a return: the defers run, then the caller sees the `mut` parameters.
func (w *copyWalker) leave() {
	for i := len(w.defers) - 1; i >= 0 && w.st != nil; i-- {
		if _, ok := w.st[deferKey(i)]; ok {
			skipped := maps.Clone(w.st)
			w.stmt(w.defers[i])
			w.st = joinStates(w.st, skipped)
		}
	}
	if w.st == nil {
		return
	}
	for _, nm := range w.outs {
		w.refuseOld(w.st[nm])
	}
	w.refuseOwned()
	end := copyState{escaped: w.st[escaped], returned: w.st[returned]}
	for _, nm := range w.outs {
		end[nm] = w.st[nm]
	}
	w.ends = joinStates(w.ends, end)
	w.st = nil
}

func deferKey(i int) string { return fmt.Sprintf("defer#%d", i) }

// giveBack is what a `return` does with its value.
func (w *copyWalker) giveBack(fs copyFacts) {
	w.refuseOld(fs)
	w.add(returned, fs)
}

func (w *copyWalker) stmts(body []Stmt) {
	for _, st := range body {
		if w.st == nil {
			return
		}
		w.stmt(st)
	}
}

// branch runs f from the state `from` and adds where it ends to out.
func (w *copyWalker) branch(from copyState, out *copyState, f func()) {
	w.st = maps.Clone(from)
	f()
	if w.st != nil {
		*out = joinStates(*out, w.st)
	}
}

func (w *copyWalker) stmt(st Stmt) {
	switch s := st.(type) {
	case *VarDeclStmt:
		if s.Ghost {
			return
		}
		fs := w.eval(s.Init)
		w.declare(s.Name, w.typeOf(s.Init, s.Type), fs)
	case *MultiVarDeclStmt:
		fs := w.eval(s.Init)
		for _, nm := range s.Names {
			w.declare(nm, nil, fs)
		}
	case *AssignStmt:
		w.assign([]string{s.Name}, w.eval(s.Value), s.Span)
	case *MultiAssignStmt:
		w.assign(s.Names, w.eval(s.Init), s.Span)
	case *FieldAssignStmt:
		w.store(s.Base, w.eval(s.Value), s.Span)
	case *IndexAssignStmt:
		w.eval(s.Index)
		for _, r := range s.Rest {
			w.eval(r)
		}
		w.store(s.Base, w.eval(s.Value), s.Span)
	case *ReturnStmt:
		if len(s.Values) == 0 {
			w.giveBack(w.eval(s.Value))
		}
		for _, v := range s.Values {
			w.giveBack(w.eval(v))
		}
		w.leave()
	case *ExprStmt:
		w.eval(s.Expr)
	case *IfStmt:
		w.eval(s.Cond)
		from, out := w.st, copyState(nil)
		w.branch(from, &out, func() { w.stmts(s.Then) })
		w.branch(from, &out, func() { w.stmts(s.Else) })
		w.st = out
	case *WhileStmt:
		w.loop(s)
	case *MatchStmt:
		fs := w.eval(s.Expr)
		from, out := w.st, copyState(nil)
		for i := range s.Arms {
			arm := &s.Arms[i]
			w.branch(from, &out, func() {
				w.declare(arm.Binding, w.variantType(s.Expr, arm.Variant), fs)
				w.stmts(arm.Body)
			})
		}
		w.st = out
	case *SwitchStmt:
		w.eval(s.Expr)
		out, all := copyState(nil), false
		w.breaks = append(w.breaks, &out)
		for i := range s.Cases {
			for _, v := range s.Cases[i].Values {
				w.eval(v)
			}
		}
		from := w.st
		for i := range s.Cases {
			all = all || s.Cases[i].Default
			w.branch(from, &out, func() { w.stmts(s.Cases[i].Body) })
		}
		if !all {
			out = joinStates(out, from)
		}
		w.breaks = w.breaks[:len(w.breaks)-1]
		w.st = out
	case *RegionStmt:
		w.stmts(s.Body)
	case *WithStmt:
		w.with(s)
	case *DeferStmt:
		i := slices.Index(w.defers, s.Stmt)
		if i < 0 {
			i = len(w.defers)
			w.defers = append(w.defers, s.Stmt)
		}
		w.st[deferKey(i)] = nil
	case *BreakStmt:
		if n := len(w.breaks); n > 0 {
			*w.breaks[n-1] = joinStates(*w.breaks[n-1], w.st)
		}
		w.st = nil
	case *ContinueStmt:
		if n := len(w.conts); n > 0 {
			*w.conts[n-1] = joinStates(*w.conts[n-1], w.st)
		}
		w.st = nil
	}
}

func (w *copyWalker) loop(s *WhileStmt) {
	forever := false
	if b, ok := s.Cond.(*BoolLitExpr); ok {
		forever = b.Val
	}
	var after, again copyState
	w.breaks, w.conts = append(w.breaks, &after), append(w.conts, &again)
	for from := joinStates(w.heads[s], w.st); ; {
		w.st = maps.Clone(from)
		w.eval(s.Cond)
		if !forever {
			after = joinStates(after, w.st)
		}
		w.stmts(s.Body)
		if w.st != nil {
			again = joinStates(again, w.st)
		}
		next := joinStates(from, again)
		if sameStates(next, from) {
			w.heads[s] = from
			break
		}
		from = next
	}
	w.breaks, w.conts = w.breaks[:len(w.breaks)-1], w.conts[:len(w.conts)-1]
	w.st = after
}

func (w *copyWalker) with(s *WithStmt) {
	fs := w.eval(s.Target)
	w.declare(s.Name, w.typeOf(s.Target, nil), fs)
	root := w.changed(s.Target)
	if s.IsMut {
		w.part[s.Name] = root
	}
	w.stmts(s.Body)
	delete(w.part, s.Name)
}

func (w *copyWalker) assign(names []string, fs copyFacts, at Span) {
	nm := w.hold(fs)
	for _, n := range names {
		w.change(n, at)
	}
	fs = w.drop(nm)
	for _, n := range names {
		if n != "_" {
			w.st[n] = nil
			w.add(n, fs)
		}
	}
}

// store is an assignment to a field or an element of base.
func (w *copyWalker) store(base string, fs copyFacts, at Span) {
	nm := w.hold(fs)
	shared := w.isHandle(w.types[base])
	if !shared {
		w.change(base, at)
	}
	fs = w.drop(nm)
	w.add(base, fs)
	if shared {
		w.escape(fs)
	}
}

func (w *copyWalker) typeOf(e Expr, written *TypeRef) *TypeRef {
	if written != nil {
		return written
	}
	if ty, ok := w.c.unit.ExprTypes[e]; ok {
		return &ty
	}
	return nil
}

func (w *copyWalker) variantType(e Expr, variant string) *TypeRef {
	if ed := w.c.enums[w.c.unit.ExprTypes[e].Name]; ed != nil {
		for i := range ed.Variants {
			if ed.Variants[i].Name == variant && ed.Variants[i].HasType {
				return &ed.Variants[i].Type
			}
		}
	}
	return nil
}

// changed is the variable that a write to the place e changes; "" if the place is behind a handle.
func (w *copyWalker) changed(e Expr) string {
	if w.isHandle(w.c.unit.ExprTypes[e]) && w.c.ifaces[w.c.unit.ExprTypes[e].Name] == nil {
		return ""
	}
	for {
		switch x := e.(type) {
		case *IdentExpr:
			return x.Name
		case *FieldExpr:
			e = x.X
		case *IndexExpr:
			if x.BaseExpr == nil {
				if w.isHandle(w.types[x.Base]) {
					return ""
				}
				return x.Base
			}
			e = x.BaseExpr
		default:
			return ""
		}
		if id, ok := e.(*IdentExpr); ok && w.isHandle(w.types[id.Name]) || w.isHandle(w.c.unit.ExprTypes[e]) {
			return ""
		}
	}
}

// eval follows the evaluation of e and returns what its value may hold.
func (w *copyWalker) eval(e Expr) copyFacts {
	if e == nil || w.st == nil {
		return nil
	}
	var fs copyFacts
	switch x := e.(type) {
	case *IdentExpr:
		fs = w.st[x.Name]
		if _, ok := w.types[x.Name]; !ok && w.c.unit.ExprTypes[e].Name == "Func" && w.c.funcs[x.Name] != nil {
			fs = copyFacts{{from: fromName}: true}
			if w.startsThread(w.c.funcs[x.Name]) {
				fs = copyFacts{{from: fromSomewhere}: true}
			}
		}
	case *UnaryExpr:
		w.eval(x.X)
	case *BinaryExpr:
		w.eval(x.Left)
		if x.Op == "&&" || x.Op == "||" {
			w.either(func() copyFacts { return w.eval(x.Right) })
		} else {
			w.eval(x.Right)
		}
	case *TryExpr:
		fs = w.eval(x.X)
		after := w.st
		w.st = maps.Clone(after)
		w.giveBack(fs)
		w.leave()
		w.st = after
	case *CoalesceExpr:
		nm := w.hold(w.eval(x.Left))
		right := w.either(func() copyFacts { return w.eval(x.Right) })
		fs = joinFacts(w.drop(nm), right)
	case *FieldExpr:
		fs = w.eval(x.X)
	case *IndexExpr:
		if x.BaseExpr != nil {
			fs = w.eval(x.BaseExpr)
		} else {
			fs = w.st[x.Base]
		}
		w.eval(x.Index)
		for _, r := range x.Rest {
			w.eval(r)
		}
	case *SliceExpr:
		w.eval(x.Lo)
		w.eval(x.Hi)
		fs = w.st[x.Base]
	case *StructLitExpr:
		nm := w.hold(nil)
		for _, fld := range x.Fields {
			w.add(nm, w.eval(fld.Value))
		}
		fs = w.drop(nm)
	case *FnLitExpr:
		return w.made(x)
	case *CallExpr:
		return w.call(x)
	}
	if ty, ok := w.c.unit.ExprTypes[e]; ok && !w.mayHold(ty) {
		return nil
	}
	return fs
}

// either is an expression that may be skipped.
func (w *copyWalker) either(f func() copyFacts) copyFacts {
	skipped := maps.Clone(w.st)
	fs := f()
	w.st = joinStates(skipped, w.st)
	return fs
}

func (w *copyWalker) made(x *FnLitExpr) copyFacts {
	fs := copyFacts{{lit: x}: true}
	for _, ci := range x.Captures {
		for nm := ci.Name; nm != ""; nm = w.part[nm] {
			fs = joinFacts(fs, copyFacts{{name: nm, lit: x, ref: ci.ByRef}: true})
		}
		if !ci.ByRef {
			fs = joinFacts(fs, w.st[ci.Name])
		}
	}
	return fs
}

// keepsArg are the built-in functions that put a value where others find it.
var keepsArg = map[string]bool{"thread_spawn": true, "chan_send": true, "chan_try_send": true, "mutex_set": true}

// copyArg is one argument, or the receiver, of a call.
type copyArg struct {
	held string // the name that its value is held under
	root string // the variable that the call changes, or ""
	lent bool   // for a `scoped` parameter: the closure ends with the call
	ty   *TypeRef
}

func (w *copyWalker) call(x *CallExpr) copyFacts {
	h, member, _ := strings.Cut(x.Callee, ".")
	hty, local := w.types[h]
	if _, ok := w.st[h]; ok {
		local = true
	}
	fn := w.c.unit.ResolvedCalls[x]
	if fn == nil && !local {
		fn = w.c.funcs[x.Callee]
	}
	if fn != nil && fn.Ghost || x.Callee == "proof_assert" || isSpecOnlyExpr(x) {
		return nil
	}
	var args []copyArg
	skip := 0
	if local {
		a := copyArg{held: w.hold(w.st[h]), ty: &hty}
		if fn != nil && fn.Recv != nil {
			skip = 1
			if fn.Params[0].Mode == ModeMut && !w.isHandle(hty) {
				a.root = h
			}
		}
		args = append(args, a)
	}
	all := w.hold(nil)
	for i := range x.Args {
		arg := &x.Args[i]
		a := copyArg{held: w.hold(w.eval(arg.Expr)), ty: w.typeOf(arg.Expr, nil)}
		mut := arg.Mode == ModeMut || fn == nil && !local && i == 0 && mutatesFirstArg(x.Callee)
		if fn != nil && i+skip < len(fn.Params) {
			p := &fn.Params[i+skip]
			mut, a.lent = mut || p.Mode == ModeMut, p.Type.Scoped
		} else if fn == nil && local {
			a.lent = w.lent(hty, member, i)
		}
		if mut {
			a.root = w.changed(arg.Expr)
		}
		args = append(args, a)
	}
	for _, a := range args {
		w.add(all, w.st[a.held])
	}
	user := fn != nil || local
	if user {
		w.runs(all, x.Span)
		w.runsAgain(x, fn, args)
	}
	for _, a := range args {
		w.change(a.root, x.Span)
	}
	if user {
		w.refuseOld(w.st[all])
	}
	w.drop(all)
	return w.callEnds(x, fn, args, user)
}

// runsAgain reports what goes wrong if the called function runs a closure in its arguments twice.
func (w *copyWalker) runsAgain(x *CallExpr, fn *FnDecl, args []copyArg) {
	for i, a := range args {
		lits := closuresIn(w.withWritten(w.st[a.held]))
		if called := i == 0 && (fn == nil || strings.HasPrefix(fn.Name, "call__Fn")); called && len(lits) == 1 {
			continue
		}
		for _, fl := range lits {
			for _, d := range w.effects(fl).more {
				w.found[copyFact{lit: fl, name: d.Message}] = d
			}
		}
	}
}

// closuresIn lists the known closures in fs.
func closuresIn(fs copyFacts) (lits []*FnLitExpr) {
	for ft := range fs {
		if ft.name == "" && ft.lit != nil {
			lits = append(lits, ft.lit)
		}
	}
	return lits
}

// after says what fs, left behind by a run of fl, is for the caller, who holds fl in self and gave
// it the closures in given.
func (w *copyWalker) after(fl *FnLitExpr, fs, self, given copyFacts) copyFacts {
	out := copyFacts{}
	for ft := range fs {
		switch {
		case ft.lit != nil:
			if ft.name == "" || capturedBy(fl, ft.name) {
				ft.old, ft.at = false, Span{} // it was made with the value at the end of the run
				out[ft] = true
			}
		case ft.from == fromArg:
			maps.Copy(out, given)
		default:
			out[ft] = true
			nm := strings.TrimPrefix(ft.from, fromSomewhere)
			if nm == "" || nm == fromName {
				continue
			}
			if self[copyFact{name: nm, lit: fl}] || self[copyFact{name: nm, lit: fl, ref: true}] {
				maps.Copy(out, w.st[nm])
				continue
			}
			for held := range self { // a variable of another place, or changed since: anything that came with fl
				if held.lit != fl {
					out[held] = true
				}
			}
		}
	}
	return out
}

func capturedBy(fl *FnLitExpr, name string) bool {
	return slices.ContainsFunc(fl.Captures, func(ci CaptureInfo) bool { return ci.Name == name })
}

// callEnds passes the closures in the arguments on to where the call may have put them.
func (w *copyWalker) callEnds(x *CallExpr, fn *FnDecl, args []copyArg, user bool) copyFacts {
	kept := make([]copyFacts, len(args))
	self := make([]copyFacts, len(args))
	keeps := make([]bool, len(args)) // it may be a function that keeps what it is given
	value := user && fn == nil       // the call is of args[0], not of a named function
	known := value && w.c.ifaces[args[0].ty.Name] == nil && len(w.st[args[0].held]) > 0
	for i, a := range args {
		fs := w.drop(a.held)
		for ft := range fs {
			if ft.unknown() {
				known = known && i > 0
				keeps[i] = keeps[i] || a.ty != nil && w.takesClosure(*a.ty, 0)
			}
		}
		if user {
			self[i] = w.withWritten(fs)
		}
		if !a.lent {
			kept[i] = fs
		}
	}
	if known {
		kept[0] = nil // it can return only what its body does
	}
	others := func(i int) (fs copyFacts) {
		for j := range kept {
			if j != i {
				fs = joinFacts(fs, kept[j])
			}
		}
		return fs
	}
	given := func(i int) copyFacts {
		if ty := args[i].ty; value && i == 0 || ty != nil && ty.Name == "Func" {
			return others(i)
		}
		return others(-1) // one closure in it may get another one
	}
	// First look at what the closures do, then change the state: their order means nothing.
	ran := make([]map[*FnLitExpr]bool, len(args))
	for again := user; again; {
		again = false
		for i := range args {
			if ran[i] == nil {
				ran[i] = map[*FnLitExpr]bool{}
			}
			for _, fl := range closuresIn(self[i]) {
				ran[i][fl] = true
				back := w.after(fl, w.effects(fl).ends[returned], self[i], given(i))
				all := joinFacts(kept[i], back)
				again = again || len(all) > len(kept[i])
				kept[i] = all
				if !(value && i == 0) { // the callee may run what it gets back
					all = joinFacts(self[i], back)
					again = again || len(all) > len(self[i])
					self[i] = all
				}
			}
		}
	}
	puts := copyState{}
	put := func(h string, fs copyFacts) { puts[h] = joinFacts(puts[h], fs) }
	for i, a := range args {
		for fl := range ran[i] {
			for h, fs := range w.effects(fl).ends {
				if h == escaped || h != returned && self[i][copyFact{name: h, lit: fl, ref: true}] {
					put(h, w.after(fl, fs, self[i], given(i)))
				}
			}
		}
		if keeps[i] {
			put(escaped, given(i))
		}
		if a.root != "" && w.varMayHold(a.root) {
			put(a.root, others(i))
		}
		if user && a.ty != nil && w.sharesHeld(*a.ty, 0) {
			put(escaped, others(i))
			if w.sharesInside(*a.ty) {
				put(escaped, kept[i])
			}
		}
	}
	if !user && keepsArg[x.Callee] || fn != nil && w.startsThread(fn) {
		put(escaped, others(-1))
	} else if value && !known {
		put(escaped, others(0))
	}
	for h, fs := range puts {
		if h == escaped {
			w.escape(fs)
		} else {
			w.add(h, fs)
		}
	}
	ty, typed := w.c.unit.ExprTypes[x]
	holds := !typed || w.mayHold(ty)
	if fn != nil {
		for _, rt := range fn.RetTypes {
			holds = holds || w.mayHold(rt)
		}
	}
	if !holds {
		return nil
	}
	return joinFacts(others(-1), copyFacts{{from: fromSomewhere}: true})
}

// sharesInside: a closure in a value of type ty can be put into another shared part of that value.
func (cc *closureCopies) sharesInside(ty TypeRef) bool {
	switch ty.Name {
	case "Ref", "Chan", "Mutex":
		return cc.sharesHeld(cc.c.elemTypeFromKey(ty.DType, ty.Span), 0)
	}
	if cc.c.ifaces[ty.Name] != nil {
		for nm := range cc.c.structs {
			if cc.implements(nm, ty.Name) && cc.sharesHeld(TypeRef{Name: nm}, 0) {
				return true
			}
		}
		return false
	}
	return cc.sharesHeld(ty, 0)
}

func (cc *closureCopies) implements(sd, iface string) bool {
	for _, m := range cc.c.ifaces[iface].Methods {
		if cc.c.funcs[sd+"."+m.Name] == nil {
			return false
		}
	}
	return true
}

// takesClosure: ty is or holds a function that may keep a closure it is given.
func (cc *closureCopies) takesClosure(ty TypeRef, depth int) bool {
	if depth > 8 || !cc.mayHold(ty) {
		return false
	}
	switch ty.Name {
	case "Func":
		for _, p := range ty.FnParams {
			if !p.Scoped && cc.mayHold(p) {
				return true
			}
		}
		return ty.FnRet != nil && cc.takesClosure(*ty.FnRet, depth+1)
	case "Slice":
		return cc.takesClosure(cc.c.elemTypeFromKey(ty.DType, ty.Span), depth+1)
	case "Array":
		return cc.takesClosure(cc.c.elemType(ty, ty.Span), depth+1)
	case "Map":
		return cc.takesClosure(cc.c.mapValType(ty.DType, ty.Span), depth+1)
	}
	if sd := cc.c.structs[ty.Name]; sd != nil {
		for _, fld := range sd.Fields {
			if cc.takesClosure(fld.Type, depth+1) {
				return true
			}
		}
	}
	if ed := cc.c.enums[ty.Name]; ed != nil {
		for _, v := range ed.Variants {
			if v.HasType && cc.takesClosure(v.Type, depth+1) {
				return true
			}
		}
	}
	return false
}

func (w *copyWalker) varMayHold(name string) bool {
	ty, ok := w.types[name]
	return !ok || w.mayHold(ty)
}

// lent: argument i of a call of the variable of type ty, or of its member, is for a `scoped` parameter.
func (w *copyWalker) lent(ty TypeRef, member string, i int) bool {
	if member != "" {
		if m := w.c.ifaces[ty.Name].Method(member); m != nil {
			return i < len(m.Params) && m.Params[i].Type.Scoped
		}
		sd := w.c.structs[ty.Name]
		if ty.Name == "Ref" {
			sd = w.c.structs[ty.DType]
		}
		if sd == nil {
			return false
		}
		for _, fld := range sd.Fields {
			if fld.Name == member {
				ty = fld.Type
			}
		}
	}
	return i < len(ty.FnParams) && ty.FnParams[i].Scoped
}
