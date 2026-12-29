package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// What the built-in prover calls proven can be confirmed by Viper, which has its own translation of
// the source. Z3 and `emit-smt` start from the built-in prover's formulas, so they cannot confirm it.

// Unconfirmed is a promise that the built-in prover proved and no second prover confirmed.
type Unconfirmed struct {
	Fn    string `json:"fn"`
	Line  int    `json:"line"`
	Kind  string `json:"kind"`
	Claim string `json:"claim,omitempty"`
	Why   string `json:"why"`
}

const (
	whyLeftOut  = "Viper leaves out a `main` that promises nothing"
	whyNotAsked = "Viper was not asked about this function"
	whyWeakRun  = "Viper ran with some of its checks switched off"
	whyInline   = "inside an inline function, which Viper may judge for one call only"
	whyNopanic  = "Viper looks at single operations, not at all that can stop a program"
	whyNotSeen  = "Viper did not look at this place"
)

// builtinProved tells the built-in prover's own proofs (with Z3's help or not) from Viper's.
func builtinProved(o Obligation) bool {
	return o.Status == "proven" && (o.Solver == "builtin" || o.Solver == "z3")
}

// fullRun is a run whose verdict counts for more than the places it happened to look at.
func (v *ViperInfo) fullRun() bool {
	return v != nil && v.Verdict == "verified" && v.CheckOverflow && v.Vacuity && v.StrictAI && v.Dropped == 0
}

// noteLooked keeps the places this run asserted in the functions it verified. The declarations in
// front of them are left out: a promise there is assumed, not checked.
func (v *ViperInfo) noteLooked(em *ViperEmitResult) {
	v.looked = map[string][]ViperSourceLoc{}
	if em == nil || em.SourceMap == nil {
		return
	}
	for _, fn := range v.VerifiedFns {
		for _, l := range em.SourceMap.ByFunc[fn] {
			if !l.assumed {
				v.looked[fn] = append(v.looked[fn], l)
			}
		}
	}
}

func (v *ViperInfo) addLooked(from *ViperInfo) {
	if from == nil {
		return
	}
	if v.looked == nil {
		v.looked = map[string][]ViperSourceLoc{}
	}
	for fn, ls := range from.looked {
		v.looked[fn] = ls
	}
}

// isPromise reports whether l is where Viper checks the promise o.
func (l ViperSourceLoc) isPromise(o Obligation) bool {
	if o.atExit { // Viper checks it once, for every way out
		return l.Kind == "exit_rule" && strings.HasPrefix(l.VprText, "ensures "+viperStructInvFn(o.Callee)+"(")
	}
	if l.Line != o.Line || l.Col != maxInt(1, o.Col) {
		return false
	}
	switch o.Kind {
	case "ensures":
		return l.Kind == "ensures" && strings.HasPrefix(l.VprText, "ensures ")
	case "requires", "preserves":
		c, ok := l.ASTNode.(*CallExpr)
		return l.Kind == "callee_pre" && ok && o.Callee != "" && c.Callee == o.Callee
	case "invariant_base", "invariant_step":
		_, ok := l.ASTNode.(*WhileStmt)
		return l.Kind == "invariant" && ok
	case "assert":
		c, ok := l.ASTNode.(*CallExpr)
		return l.Kind == "proof_assert" && ok && c.Callee == "proof_assert"
	case "struct_invariant":
		return strings.HasPrefix(l.VprText, "assert ") && strings.Contains(l.VprText, viperStructInvFn(o.Callee)+"(")
	}
	return false
}

type fnPlace struct {
	fn        string
	line, col int
}

// inlineSpots are the places inside inline functions, by the function they are written in.
func inlineSpots(f *File) map[fnPlace]bool {
	in := map[fnPlace]bool{}
	for _, fn := range f.Funcs {
		add := func(sp Span) { in[fnPlace{fn.Name, sp.Line, sp.Col}] = true }
		visitStmts(fn.Body, func(e Expr) {
			if fl, ok := e.(*FnLitExpr); ok {
				for _, ct := range fl.Contracts {
					add(ct.Span)
				}
				visitStmts(fl.Body, func(e Expr) { add(e.exprSpan()) }, func(s Stmt) {
					add(s.stmtSpan())
					if w, ok := s.(*WhileStmt); ok {
						for _, inv := range w.Invariants {
							add(inv.Span)
						}
					}
				})
			}
		}, nil)
	}
	return in
}

// confirm names Viper on each built-in proof it confirms, in a copy of obs, and lists the others.
func confirm(f *File, obs []Obligation, v *ViperInfo) ([]Obligation, []Unconfirmed) {
	if v == nil || v.Verdict != "verified" {
		return obs, nil
	}
	type ruleAt struct {
		fnPlace
		structName string
		atExit     bool
	}
	at := func(o Obligation) ruleAt { return ruleAt{fnPlace{o.Fn, o.Line, o.Col}, o.Callee, o.atExit} }
	rules := map[ruleAt]int{}
	for _, o := range obs {
		if o.Kind == "struct_invariant" {
			rules[at(o)]++
		}
	}
	inline := inlineSpots(f)
	why := func(o Obligation) string {
		switch {
		case slices.Contains(v.NotChecked, o.Fn):
			return whyLeftOut
		case !slices.Contains(v.VerifiedFns, o.Fn):
			return whyNotAsked
		case !v.fullRun():
			return whyWeakRun
		case o.Kind == "nopanic":
			return whyNopanic
		case inline[fnPlace{o.Fn, o.Line, o.Col}]:
			return whyInline
		}
		seen := 0
		for _, l := range v.looked[o.Fn] {
			if l.isPromise(o) {
				seen++
			}
		}
		if seen == 0 || o.Kind == "struct_invariant" && seen < rules[at(o)] { // two values need two checks
			return whyNotSeen
		}
		return ""
	}
	out, open := slices.Clone(obs), []Unconfirmed(nil)
	for i, o := range out {
		if !builtinProved(o) {
			continue
		}
		if w := why(o); w != "" {
			claim := o.Claim
			if claim == "" {
				claim = o.Formula
			}
			open = append(open, Unconfirmed{Fn: o.Fn, Line: o.Line, Kind: o.Kind, Claim: claim, Why: w})
		} else {
			out[i].ConfirmedBy = "viper-" + v.Backend
		}
	}
	return out, open
}

// removedChecks is what `check --report` says of the run-time checks that the built-in prover
// proves away. Kept are those whose proof the separate checker did not confirm. The certificate does not list them: they depend on how the program is built.
type removedChecks struct {
	Removed     int            `json:"removed"`
	Kept        int            `json:"proven_but_kept"`
	Confirmed   int            `json:"confirmed"`
	ConfirmedBy string         `json:"confirmed_by,omitempty"`
	Unconfirmed map[string]int `json:"unconfirmed_fns,omitempty"`
}

// removedByBuiltin must run before --viper-opt adds the checks that Viper alone removes.
func removedByBuiltin(f *File, obs []Obligation, v *ViperInfo) removedChecks {
	r := removedChecks{Unconfirmed: map[string]int{}}
	if f.Elisions == nil || f.cfg().NoProofOpt {
		return r
	}
	inline := inlineNodes(f)
	obs, _ = confirm(f, obs, v)
	ruled := map[string][]Obligation{}
	for _, o := range obs {
		if o.Kind == "struct_invariant" {
			ruled[o.Fn] = append(ruled[o.Fn], o)
		}
	}
	m := f.Meaning
	ruleNodes := map[any]int{}
	if m != nil {
		r.Kept = m.notConfirmed()
		for k, chk := range m.RuleLink {
			if chk != nil && chk.State == elisionProven {
				ruleNodes[k.node]++
			}
		}
	}
	for _, fn := range f.Funcs {
		looked, rules := map[ViperSourceLoc]bool{}, map[fnPlace]bool{}
		if v.fullRun() && !fn.Imported {
			for _, l := range v.looked[fn.Name] {
				if l.ASTNode != nil && !inline[l.ASTNode] {
					looked[ViperSourceLoc{Kind: l.Kind, InvIdx: l.InvIdx, ASTNode: l.ASTNode}] = true
				}
			}
			for _, o := range ruled[fn.Name] {
				k := fnPlace{fn.Name, o.Line, o.Col}
				if o.atExit {
					k = fnPlace{fn.Name, fn.Span.Line, fn.Span.Col}
				}
				was, seen := rules[k]
				rules[k] = o.ConfirmedBy != "" && (was || !seen)
			}
		}
		count := func(ok bool) {
			if r.Removed++; ok {
				r.Confirmed++
			} else {
				r.Unconfirmed[fn.Name]++
			}
		}
		check := func(node any, idx int, kind string) {
			count(looked[ViperSourceLoc{Kind: kind, InvIdx: idx, ASTNode: node}])
		}
		ruleAt := map[any]Span{fn: fn.Span}
		visitStmts(fn.Body, func(e Expr) {
			if ruleNodes[e] > 0 {
				ruleAt[e] = e.exprSpan()
			}
			if m == nil {
				return
			}
			switch x := e.(type) {
			case *BinaryExpr:
				if am := m.Arith[x]; am != nil && am.Mode == ArithChecked {
					if (x.Op == "+" || x.Op == "-" || x.Op == "*") && am.OverflowCheck != nil && am.OverflowCheck.State == elisionProven {
						check(x, 0, "overflow")
					}
					if (x.Op == "/" || x.Op == "%") && len(am.Checks) > 0 && am.AllChecksProven() {
						check(x, 0, "div0")
					}
				}
			case *UnaryExpr:
				if am := m.Arith[x]; am != nil && am.OverflowCheck != nil && am.OverflowCheck.State == elisionProven {
					check(x, 0, "unary_neg")
				}
			}
			if im := m.Indexes[e]; im != nil && im.Check != nil && (im.Check.Kind == CheckSliceBounds || im.Check.Kind == CheckStrBounds) && im.Check.State == elisionProven {
				check(e, 0, "bounds")
			}
		}, func(s Stmt) {
			if ruleNodes[s] > 0 {
				ruleAt[s] = s.stmtSpan()
			}
			if m == nil {
				return
			}
			if im := m.Indexes[s]; im != nil && im.Check != nil && im.Check.State == elisionProven {
				check(s, 0, "bounds")
			}
			if w, ok := s.(*WhileStmt); ok {
				for i := range w.Invariants {
					if pair, found := m.InvLink[invKey{w, i}]; found && pair[0] != nil && pair[1] != nil && pair[0].State == elisionProven && pair[1].State == elisionProven {
						check(w, i, "invariant")
					}
				}
			}
		})
		for node, sp := range ruleAt {
			for i := 0; i < ruleNodes[node]; i++ {
				count(!inline[node] && rules[fnPlace{fn.Name, sp.Line, sp.Col}])
			}
		}
	}
	if r.Confirmed > 0 {
		r.ConfirmedBy = "viper-" + v.Backend
	}
	return r
}

func (r removedChecks) lines() []string {
	if r.Removed+r.Kept == 0 {
		return nil
	}
	s := fmt.Sprintf("  run-time checks removed: %d, proven but kept (not confirmed by the separate checker): %d, confirmed by a second prover: %d", r.Removed, r.Kept, r.Confirmed)
	if r.Confirmed == r.Removed || r.Confirmed == 0 {
		return []string{s}
	}
	var in []string
	for fn, n := range r.Unconfirmed {
		in = append(in, fmt.Sprintf("%s (%d)", sourceNames(fn), n))
	}
	slices.Sort(in)
	return []string{s, "  removed, not confirmed, in: " + strings.Join(in, ", ")}
}

// confirmLines says which of c's built-in proofs a second prover confirmed.
func confirmLines(c Cert) []string {
	n, ok, by := 0, 0, ""
	for _, o := range c.Obligations {
		if builtinProved(o) {
			n++
			if o.ConfirmedBy != "" {
				ok, by = ok+1, " ("+o.ConfirmedBy+")"
			}
		}
	}
	if n == 0 {
		return nil
	}
	hint := ""
	if c.ProverInfo == nil || c.ProverInfo.Viper == nil {
		hint = "; `check --viper` asks one"
	}
	out := []string{fmt.Sprintf("  proven by the built-in prover: %d, confirmed by a second prover: %d%s%s", n, ok, by, hint)}
	if c.TrustSummary != nil {
		for _, u := range c.TrustSummary.Unconfirmed {
			out = append(out, fmt.Sprintf("  not confirmed: %s (line %d: %s %s): %s", sourceNames(u.Fn), u.Line, u.Kind, u.Claim, u.Why))
		}
	}
	return out
}

// disputed reports whether the built-in prover had proved the place where Viper's check failed.
func disputed(f *File, loc ViperSourceLoc) bool {
	if loc.assumed {
		return false
	}
	found := false
	for _, o := range f.proved {
		if o.Fn != loc.Func {
			continue
		}
		if loc.isPromise(o) {
			if o.Status != "proven" {
				return false // Viper's answer may be about this one
			}
			found = true
		}
		if o.Kind == "nopanic" && o.Status == "proven" && o.Formula == nopanicAlways {
			switch loc.Kind {
			case "overflow", "unary_neg", "bounds", "div0", "shift", "nil_ref":
				found = true
			case "proof_assert":
				c, ok := loc.ASTNode.(*CallExpr)
				found = found || ok && c.Callee == "assert"
			}
		}
	}
	m := f.Meaning
	if found || m == nil {
		return found
	}
	switch x := loc.ASTNode.(type) {
	case *BinaryExpr:
		if am := m.Arith[x]; am != nil {
			if loc.Kind == "overflow" && am.OverflowCheck != nil && am.OverflowCheck.State == elisionProven {
				return true
			}
			if loc.Kind == "div0" && len(am.Checks) > 0 && am.AllChecksProven() {
				return true
			}
		}
	case *UnaryExpr:
		if am := m.Arith[x]; am != nil && loc.Kind == "unary_neg" && am.OverflowCheck != nil && am.OverflowCheck.State == elisionProven {
			return true
		}
	case *IndexExpr, *IndexAssignStmt:
		if im := m.Indexes[x]; im != nil && loc.Kind == "bounds" && im.Check != nil && im.Check.State == elisionProven {
			return true
		}
	}
	return false
}

const (
	disputeNote = " [the built-in prover proved this, Viper could not: the two provers disagree]"
	disputeHint = "Viper knows a called function only by its `ensures` and a loop only by its `invariant`: state there what this place needs; if it fails still, one prover is wrong (--no-proof-opt keeps the run-time check)"
)

// Viper also demands of each argument what its type says; nobody wrote or proved that as a `requires`.
var reTypeDemand = regexp.MustCompile(`Assertion \(?(?:in[IU]\d+\(|__aion_|forall __)`)

// noteDisputes marks the failures that contradict the built-in prover.
func noteDisputes(f *File, sm *ViperSourceMap, ds []ViperMappedDiag) {
	for i := range ds {
		d := &ds[i]
		loc, exact := sm.Lines[d.VprLine]
		if !exact || !strings.Contains(d.Message, "might not hold") && !strings.Contains(d.Message, "might not be preserved") || strings.Contains(d.Message, "ermission") {
			continue
		}
		if loc.Kind == "callee_pre" && reTypeDemand.MatchString(d.Message) {
			continue
		}
		if disputed(f, loc) {
			d.Disputed, d.Message, d.Hint = true, d.Message+disputeNote, disputeHint
		}
	}
}
