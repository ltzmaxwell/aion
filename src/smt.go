package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	z3PathOnce sync.Once
	z3PathVal  string
)

func findZ3Binary() string {
	z3PathOnce.Do(func() {
		for _, cand := range []string{"z3", "/opt/homebrew/bin/z3", "/usr/local/bin/z3"} {
			if p, err := exec.LookPath(cand); err == nil {
				z3PathVal = p
				return
			}
		}
	})
	return z3PathVal
}

func smtIdent(v string) string {
	if regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(v) {
		return v
	}
	// SMT-LIB2 quoted symbol |...|
	clean := strings.ReplaceAll(v, "|", "_")
	return "|" + clean + "|"
}

func smtInt(k int64) string {
	if k == math.MinInt64 {
		return "(- 9223372036854775808)"
	}
	if k < 0 {
		return fmt.Sprintf("(- %d)", -k)
	}
	return strconv.FormatInt(k, 10)
}

func smtLin(L lin) string {
	keys := make([]string, 0, len(L.c))
	for v := range L.c {
		keys = append(keys, v)
	}
	sort.Strings(keys)
	var terms []string
	for _, v := range keys {
		a := L.c[v]
		sv := smtIdent(v)
		switch a {
		case 1:
			terms = append(terms, sv)
		case -1:
			terms = append(terms, fmt.Sprintf("(- %s)", sv))
		default:
			terms = append(terms, fmt.Sprintf("(* %s %s)", smtInt(a), sv))
		}
	}
	if L.k != 0 || len(terms) == 0 {
		terms = append(terms, smtInt(L.k))
	}
	if len(terms) == 1 {
		return terms[0]
	}
	return "(+ " + strings.Join(terms, " ") + ")"
}

func (w *smtText) cons(c cons) string {
	lhs := w.add(w.lin(c.L))
	switch c.op {
	case ">=":
		return fmt.Sprintf("(>= %s 0)", lhs)
	case "==":
		return fmt.Sprintf("(= %s 0)", lhs)
	case "!=":
		return fmt.Sprintf("(not (= %s 0))", lhs)
	default:
		return "true"
	}
}

func collectVarsFromCons(bx box, facts []cons, target cons) []string {
	seen := map[string]bool{}
	for v := range bx {
		if at, ok := lookupNIAAtom(v); ok {
			collectBaseVars(at.Left, seen)
			collectBaseVars(at.Right, seen)
		} else {
			seen[v] = true
		}
	}
	for _, f := range facts {
		collectBaseVars(f.L, seen)
	}
	collectBaseVars(target.L, seen)
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// buildSMTQuery returns ok=false when the question is too large to write out.
func buildSMTQuery(bx box, facts []cons, target cons) (query string, ok bool) {
	var b strings.Builder
	w := &smtText{}
	if hasAnyNIA(bx, facts, target) {
		b.WriteString("(set-logic QF_NIA)\n")
	} else {
		b.WriteString("(set-logic QF_LIA)\n")
	}
	vars := collectVarsFromCons(bx, facts, target)
	for _, v := range vars {
		fmt.Fprintf(&b, "(declare-const %s Int)\n", smtIdent(v))
	}
	// Box bounds
	bxKeys := make([]string, 0, len(bx))
	for v := range bx {
		bxKeys = append(bxKeys, v)
	}
	sort.Strings(bxKeys)
	for _, v := range bxKeys {
		iv := bx[v]
		sv := w.expandVar(v)
		if !iv.loInf {
			fmt.Fprintf(&b, "(assert (>= %s %s))\n", sv, smtInt(iv.lo))
		}
		if !iv.hiInf {
			fmt.Fprintf(&b, "(assert (<= %s %s))\n", sv, smtInt(iv.hi))
		}
	}
	// Relational facts
	for _, f := range facts {
		fmt.Fprintf(&b, "(assert %s)\n", w.cons(f))
	}
	// Negated goal: unsat => proven, sat => counterexample
	fmt.Fprintf(&b, "(assert (not %s))\n", w.cons(target))
	b.WriteString("(check-sat)\n")
	b.WriteString("(get-model)\n")
	return b.String(), !w.tooLarge
}

// Each stage is limited by work done, so a busy machine gives the same answer as an idle one.
// z3's default strategy is avoided: it switches methods after a fixed real time.
var z3Stages = []string{"smt", "(then simplify propagate-values purify-arith qfnra-nlsat)"}

const z3WorkLimit = 5000000 // about 100 times what the hardest known proof needs

// z3TimeLimit is only a safety net; a check it stops is reported as such.
var z3TimeLimit = 120 * time.Second

var errZ3Time = errors.New("z3 was stopped by the real-time safety limit")

// askZ3 returns z3's answer ("sat", "unsat" or "unknown") and its full output.
// parent bounds the run too: a sandbox build passes its deadline, so all queries share it.
func askZ3(parent context.Context, z3, query string) (answer, out string, err error) {
	ctx, cancel := context.WithTimeout(parent, z3TimeLimit)
	defer cancel()
	answer = "unknown"
	for _, stage := range z3Stages {
		cmd := exec.CommandContext(ctx, z3, "-smt2", fmt.Sprintf("rlimit=%d", z3WorkLimit), "-in")
		cmd.Stdin = strings.NewReader(strings.Replace(query, "(check-sat)", "(check-sat-using "+stage+")", 1))
		raw, _ := cmd.Output()
		if ctx.Err() != nil {
			return "unknown", "", errZ3Time
		}
		first, _, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
		if first = strings.TrimSpace(first); first == "sat" || first == "unsat" {
			return first, string(raw), nil
		}
	}
	return answer, "", nil
}

// tryZ3Check invokes Z3 on (bx, facts) |= target if z3 is installed on the host.
func tryZ3Check(bx box, facts []cons, target cons) (proven bool, refuted bool, cex map[string]any, used bool) {
	proven, refuted, cex, used, _ = checkWithZ3(context.Background(), bx, facts, target)
	return
}

type noZ3CtxKey struct{}

// withNoZ3 returns a context that skips Z3 subprocess invocations (built-in Tier-1 only).
func withNoZ3(ctx context.Context) context.Context {
	return context.WithValue(ctx, noZ3CtxKey{}, true)
}

func checkWithZ3(ctx context.Context, bx box, facts []cons, target cons) (proven bool, refuted bool, cex map[string]any, used bool, err error) {
	if ctx != nil && ctx.Value(noZ3CtxKey{}) != nil {
		return false, false, nil, false, nil
	}
	z3 := findZ3Binary()
	if z3 == "" {
		return false, false, nil, false, nil
	}
	query, ok := buildSMTQuery(bx, facts, target)
	if !ok {
		return false, false, nil, false, nil
	}
	answer, out, err := askZ3(ctx, z3, query)
	switch answer {
	case "unsat":
		return true, false, nil, true, nil
	case "sat":
		return false, true, parseZ3Model(out), true, nil
	}
	return false, false, nil, false, err
}

var z3DefRe = regexp.MustCompile(`\(define-fun\s+(\|[^|]+\||[^\s()]+)\s+\(\)\s+Int\s+(\(-\s+\d+\)|\d+)\)`)

func parseZ3Model(s string) map[string]any {
	m := map[string]any{}
	for _, sub := range z3DefRe.FindAllStringSubmatch(s, -1) {
		name := strings.Trim(sub[1], "|")
		rawVal := strings.TrimSpace(sub[2])
		if strings.HasPrefix(rawVal, "(- ") && strings.HasSuffix(rawVal, ")") {
			if n, err := strconv.ParseInt(strings.TrimSpace(rawVal[3:len(rawVal)-1]), 10, 64); err == nil {
				m[name] = -n
			}
		} else if n, err := strconv.ParseInt(rawVal, 10, 64); err == nil {
			m[name] = n
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func smtExprFromAST(e Expr) string {
	switch x := e.(type) {
	case *IntLitExpr:
		return smtInt(x.Val)
	case *BoolLitExpr:
		if x.Val {
			return "true"
		}
		return "false"
	case *IdentExpr:
		return smtIdent(x.Name)
	case *FieldExpr:
		if id, ok := x.X.(*IdentExpr); ok {
			return smtIdent(id.Name + "." + x.Field)
		}
		return "0"
	case *UnaryExpr:
		if x.Op == "-" {
			return fmt.Sprintf("(- %s)", smtExprFromAST(x.X))
		}
		if x.Op == "!" {
			return fmt.Sprintf("(not %s)", smtExprFromAST(x.X))
		}
		return smtExprFromAST(x.X)
	case *BinaryExpr:
		l := smtExprFromAST(x.Left)
		r := smtExprFromAST(x.Right)
		switch x.Op {
		case "&&":
			return fmt.Sprintf("(and %s %s)", l, r)
		case "||":
			return fmt.Sprintf("(or %s %s)", l, r)
		case "==":
			return fmt.Sprintf("(= %s %s)", l, r)
		case "!=":
			return fmt.Sprintf("(not (= %s %s))", l, r)
		case "+", "-", "*", ">=", ">", "<=", "<":
			return fmt.Sprintf("(%s %s %s)", x.Op, l, r)
		case "/":
			return fmt.Sprintf("(div %s %s)", l, r)
		case "%":
			return fmt.Sprintf("(mod %s %s)", l, r)
		}
	}
	return "true"
}

// emitSMT renders standard SMT-LIB2 verification scripts for all contracted functions in f.
func emitSMT(f *File) (string, error) {
	m, err := requireMeaning(f, "emit-smt")
	if err != nil {
		return "", err
	}
	if fileUsesArrays(f) {
		return "", fmt.Errorf("emit-smt: fixed-size arrays [N]T are not yet supported by the SMT-LIB2 backend")
	}
	var b strings.Builder
	b.WriteString("; Aion SMT-LIB2 Verification Obligations (QF_NIA)\n")
	b.WriteString("(set-logic QF_NIA)\n\n")
	p := &prover{
		file:           f.Path,
		funcs:          map[string]*FnDecl{},
		structs:        map[string]*StructDecl{},
		fieldSummaries: map[string]map[string]lin{},
		meaning:        m,
		rules:          rulesOf(f),
	}
	for _, sd := range f.Structs {
		p.structs[sd.Name] = sd
	}
	for _, fn := range f.Funcs {
		p.funcs[fn.Name] = fn
	}
	for _, fn := range f.Funcs {
		if fn.Imported || fn.ExternABI != "" || len(fn.Contracts) == 0 {
			continue
		}
		hasEnsures := false
		for _, ct := range fn.Contracts {
			if ct.Kind == "ensures" {
				hasEnsures = true
				break
			}
		}
		if !hasEnsures {
			continue
		}
		p.diag = nil
		p.beginFn(fn)
		missingReturn := false
		if ended := p.walkScoped(fn.Body); !ended {
			if isVoidFn(fn) {
				p.addReturn(nil)
			} else {
				missingReturn = !p.dead()
			}
		}

		fmt.Fprintf(&b, "; === Function: %s ===\n", fn.Name)
		for pi, rp := range p.returns {
			for ei, ct := range fn.Contracts {
				if ct.Kind != "ensures" {
					continue
				}
				env := p.ensuresEnv(fn, rp)
				fmt.Fprintf(&b, "(push 1) ; path %d, ensures #%d (line %d)\n", pi, ei+1, ct.Span.Line)
				clauses := collectSMTVarsAndAsserts(fn, rp, ct.Expr, env)
				b.WriteString(clauses)
				b.WriteString("(check-sat)\n(pop 1)\n\n")
			}
		}
		if missingReturn {
			b.WriteString("(push 1) ; the body can end without a return, so no clause holds there\n(check-sat)\n(pop 1)\n\n")
		}
	}
	return b.String(), nil
}

// clauseNotTranslated is a free boolean: the answer stays "sat", so nothing is claimed.
const clauseNotTranslated = "; this clause has no translation\n(declare-const |clause not translated| Bool)\n(assert (not |clause not translated|))\n"

func collectSMTVarsAndAsserts(fn *FnDecl, rp retPath, ensuresExpr Expr, env map[string]lin) string {
	var b strings.Builder
	w := &smtText{}
	seen := map[string]bool{}
	for v := range rp.bx {
		if at, ok := lookupNIAAtom(v); ok {
			collectBaseVars(at.Left, seen)
			collectBaseVars(at.Right, seen)
		} else {
			seen[v] = true
		}
	}
	for _, f := range rp.facts {
		collectBaseVars(f.L, seen)
	}
	for _, prm := range fn.Params {
		if prm.Type.Name == "i64" || prm.Type.Name == "bool" {
			seen[prm.Name] = true
		}
	}
	smtGoalVars(ensuresExpr, env, seen)
	vars := make([]string, 0, len(seen))
	for v := range seen {
		vars = append(vars, v)
	}
	sort.Strings(vars)
	for _, v := range vars {
		fmt.Fprintf(&b, "(declare-const %s Int)\n", smtIdent(v))
	}
	bxKeys := make([]string, 0, len(rp.bx))
	for v := range rp.bx {
		bxKeys = append(bxKeys, v)
	}
	sort.Strings(bxKeys)
	for _, v := range bxKeys {
		iv := rp.bx[v]
		sv := w.expandVar(v)
		if !iv.loInf {
			fmt.Fprintf(&b, "(assert (>= %s %s))\n", sv, smtInt(iv.lo))
		}
		if !iv.hiInf {
			fmt.Fprintf(&b, "(assert (<= %s %s))\n", sv, smtInt(iv.hi))
		}
	}
	for _, f := range rp.facts {
		fmt.Fprintf(&b, "(assert %s)\n", w.cons(f))
	}
	if cs, ok := constraints(ensuresExpr, env); ok && len(cs) > 0 {
		if len(cs) == 1 {
			fmt.Fprintf(&b, "(assert (not %s))\n", w.cons(cs[0]))
		} else {
			parts := make([]string, len(cs))
			for i, c := range cs {
				parts[i] = w.cons(c)
			}
			fmt.Fprintf(&b, "(assert (not (and %s)))\n", strings.Join(parts, " "))
		}
	} else {
		goal, ok := w.goal(ensuresExpr, env)
		if ok {
			fmt.Fprintf(&b, "(assert (not %s))\n", goal)
		} else {
			b.WriteString(clauseNotTranslated)
		}
	}
	if w.tooLarge {
		return clauseNotTranslated
	}
	return b.String()
}

func smtBoolContract(e Expr, env map[string]lin) string {
	w := &smtText{}
	if s := w.boolContract(e, env); !w.tooLarge {
		return s
	}
	return "(too large to show)"
}

func (w *smtText) boolContract(e Expr, env map[string]lin) string {
	if b, ok := e.(*BinaryExpr); ok {
		if b.Op == "&&" {
			return fmt.Sprintf("(and %s %s)", w.boolContract(b.Left, env), w.boolContract(b.Right, env))
		}
		if b.Op == "||" {
			return fmt.Sprintf("(or %s %s)", w.boolContract(b.Left, env), w.boolContract(b.Right, env))
		}
	}
	if u, ok := e.(*UnaryExpr); ok && u.Op == "!" {
		return fmt.Sprintf("(not %s)", w.boolContract(u.X, env))
	}
	if cs, ok := constraints(e, env); ok && len(cs) > 0 {
		if len(cs) == 1 {
			return w.cons(cs[0])
		}
		parts := make([]string, len(cs))
		for i, c := range cs {
			parts[i] = w.cons(c)
		}
		return "(and " + strings.Join(parts, " ") + ")"
	}
	return smtExprFromAST(e)
}

// smtGoalVars collects the variables that goal writes for e.
func smtGoalVars(e Expr, env map[string]lin, out map[string]bool) {
	if cs, ok := constraints(e, env); ok && len(cs) > 0 {
		for _, c := range cs {
			collectBaseVars(c.L, out)
		}
		return
	}
	switch x := e.(type) {
	case *UnaryExpr:
		smtGoalVars(x.X, env, out)
	case *BinaryExpr:
		smtGoalVars(x.Left, env, out)
		smtGoalVars(x.Right, env, out)
	}
}

// goal translates a clause exactly, or reports that it cannot.
func (w *smtText) goal(e Expr, env map[string]lin) (string, bool) {
	if cs, ok := constraints(e, env); ok && len(cs) > 0 {
		parts := make([]string, len(cs))
		for i, c := range cs {
			parts[i] = w.cons(c)
		}
		if len(parts) == 1 {
			return parts[0], true
		}
		return "(and " + strings.Join(parts, " ") + ")", true
	}
	switch x := e.(type) {
	case *UnaryExpr:
		if x.Op == "!" {
			g, ok := w.goal(x.X, env)
			return "(not " + g + ")", ok
		}
	case *BinaryExpr:
		op := map[string]string{"&&": "and", "||": "or", "==>": "=>"}[x.Op]
		if op == "" {
			return "", false
		}
		l, okL := w.goal(x.Left, env)
		r, okR := w.goal(x.Right, env)
		return fmt.Sprintf("(%s %s %s)", op, l, r), okL && okR
	}
	return "", false
}
