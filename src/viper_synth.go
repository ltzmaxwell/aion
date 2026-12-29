package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Phase 16: Automated Loop-Invariant Synthesis (Houdini) & Mutation-Guided Spec Assistant.
// Uses Aion's persistent sub-second ViperServer daemon to:
//   1. Synthesize minimal solver-verified loop `invariant` clauses via classic Houdini fixed-point pruning.
//   2. Suggest solver-verified `ensures` strengthenings that kill surviving AST mutants (zero hallucinations).
//   3. Emit canonical formatted source patches & unified diffs for CLI (`aionc prove-assist`),
//      MCP (`aion_viper_assist`), and LSP/VS Code Quick-Fix CodeActions.

type SynthesizedLoopInv struct {
	Fn         string   `json:"fn"`
	LoopLine   int      `json:"loop_line"`
	Invariants []string `json:"invariants"`
	Verified   bool     `json:"verified"`
	loopCol    int      // tells loops on one line apart; 0 when unknown
}

type SynthesizedEnsures struct {
	Fn            string   `json:"fn"`
	Clause        string   `json:"clause"`
	KillsMutants  int      `json:"kills_mutants"`
	KilledSamples []string `json:"killed_samples,omitempty"`
}

type ProveAssistOptions struct {
	OnlyFns       map[string]bool
	MutateSuggest bool
	MutateLimit   int
	Backend       string
	MaxCandidates int
	SandboxOnly   bool
	Config        CompilerConfig
	Sandbox       *SandboxPolicy  // policy the source is loaded and checked under (implies SandboxOnly)
	Ctx           context.Context // cancels the solver runs; nil means never
}

// viperConfig is the base Viper configuration of one assist run.
func (o ProveAssistOptions) viperConfig() ViperConfig {
	cfg := defaultViperConfig()
	cfg.Ctx = o.Ctx
	cfg.RequireConfinement = o.Sandbox != nil
	return cfg
}

func (o ProveAssistOptions) cancelled() error {
	if o.Ctx == nil {
		return nil
	}
	return o.Ctx.Err()
}

type ProveAssistResult struct {
	File             string               `json:"file"`
	VerifiedBefore   bool                 `json:"verified_before"`
	VerifiedAfter    bool                 `json:"verified_after"`
	LoopInvariants   []SynthesizedLoopInv `json:"loop_invariants,omitempty"`
	EnsuresSuggested []SynthesizedEnsures `json:"ensures_suggested,omitempty"`
	BaselineKillRate float64              `json:"baseline_kill_rate,omitempty"`
	ImprovedKillRate float64              `json:"improved_kill_rate,omitempty"`
	PatchedSource    string               `json:"patched_source,omitempty"`
	UnifiedDiff      string               `json:"unified_diff,omitempty"`
	ElapsedMS        int64                `json:"elapsed_ms"`
	Applied          bool                 `json:"applied,omitempty"` // the patch was written to the file
	ApplyNote        string               `json:"apply_note,omitempty"`
}

// parseSynthExpr parses a single Aion contract expression string into an AST Expr.
func parseSynthExpr(exprText string) (Expr, error) {
	wrapper := fmt.Sprintf("package _synth\nfunc _f() i64\n    ensures %s\n{\n    return 0\n}\n", exprText)
	f, d := parseFile("_synth.ao", wrapper)
	if d != nil {
		return nil, fmt.Errorf("parse candidate %q: %s", exprText, d.Message)
	}
	if len(f.Funcs) == 0 || len(f.Funcs[0].Contracts) == 0 {
		return nil, fmt.Errorf("no contract parsed from %q", exprText)
	}
	return f.Funcs[0].Contracts[0].Expr, nil
}

// collectFnLoops returns all WhileStmt loops inside fn.Body in source order.
func collectFnLoops(fn *FnDecl) []*WhileStmt {
	var loops []*WhileStmt
	var walk func([]Stmt)
	walk = func(ss []Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *WhileStmt:
				loops = append(loops, s)
				walk(s.Body)
			case *IfStmt:
				walk(s.Then)
				walk(s.Else)
			case *RegionStmt:
				walk(s.Body)
			case *WithStmt:
				walk(s.Body)
			case *MatchStmt:
				for _, arm := range s.Arms {
					walk(arm.Body)
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					walk(sc.Body)
				}
			}
		}
	}
	walk(fn.Body)
	return loops
}

// extractBoundExprText renders simple AST expressions back into Aion syntax for candidate generation.
func synthExprToAion(e Expr) string {
	if e == nil {
		return ""
	}
	switch x := e.(type) {
	case *IdentExpr:
		return x.Name
	case *IntLitExpr:
		return strconv.FormatInt(x.Val, 10)
	case *BoolLitExpr:
		if x.Val {
			return "true"
		}
		return "false"
	case *FieldExpr:
		base := synthExprToAion(x.X)
		if base == "" {
			return ""
		}
		return base + "." + x.Field
	case *UnaryExpr:
		inner := synthExprToAion(x.X)
		if inner == "" {
			return ""
		}
		return x.Op + inner
	case *BinaryExpr:
		l := synthExprToAion(x.Left)
		r := synthExprToAion(x.Right)
		if l == "" || r == "" {
			return ""
		}
		return fmt.Sprintf("(%s %s %s)", l, x.Op, r)
	case *CallExpr:
		if x.Callee == "len" && len(x.Args) == 1 {
			a := synthExprToAion(x.Args[0].Expr)
			if a != "" {
				return "len(" + a + ")"
			}
		}
		if x.Callee == "old" && len(x.Args) == 1 {
			a := synthExprToAion(x.Args[0].Expr)
			if a != "" {
				return "old(" + a + ")"
			}
		}
	}
	return ""
}

// generateLoopInvCandidates produces a deterministic, ranked list of candidate loop invariant
// expressions in Aion syntax for loop `lp` inside `fn`.
func generateLoopInvCandidates(fn *FnDecl, lp *WhileStmt) []string {
	var cands []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		// Skip if already present verbatim in existing invariants
		for _, ex := range lp.Invariants {
			if strings.TrimSpace(synthExprToAion(ex.Expr)) == s {
				return
			}
		}
		if _, err := parseSynthExpr(s); err != nil {
			return
		}
		seen[s] = true
		cands = append(cands, s)
	}

	// Collect parameter types & local initializers before the loop
	varTypes := map[string]TypeRef{}
	intInits := map[string]int64{}
	hasIntInit := map[string]bool{}
	lenVars := map[string]string{} // local var -> slice name (e.g. n := len(xs))
	sliceParams := []string{}
	mutSliceParams := []string{}
	for _, p := range fn.Params {
		if p.Ghost {
			continue
		}
		varTypes[p.Name] = p.Type
		if p.Type.Name == "Slice" {
			sliceParams = append(sliceParams, p.Name)
			if p.Mode == ModeMut {
				mutSliceParams = append(mutSliceParams, p.Name)
			}
		}
	}

	// Scan function statements up to the loop for local var declarations & initial values
	var scanInit func([]Stmt)
	scanInit = func(ss []Stmt) {
		for _, st := range ss {
			if st == lp {
				return
			}
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Ghost {
					continue
				}
				if s.Type != nil {
					varTypes[s.Name] = *s.Type
				} else if _, ok := s.Init.(*IntLitExpr); ok {
					varTypes[s.Name] = TypeRef{Name: "i64"}
				} else if ce, ok := s.Init.(*CallExpr); ok && ce.Callee == "len" {
					varTypes[s.Name] = TypeRef{Name: "i64"}
					if len(ce.Args) == 1 {
						if id, ok2 := ce.Args[0].Expr.(*IdentExpr); ok2 {
							lenVars[s.Name] = id.Name
						}
					}
				} else if ce, ok := s.Init.(*CallExpr); ok && ce.Callee == sliceLit {
					varTypes[s.Name] = *ce.MakeType
				} else if ce, ok := s.Init.(*CallExpr); ok && strings.HasPrefix(ce.Callee, "make_slice_") {
					varTypes[s.Name] = TypeRef{Name: "Slice", DType: strings.TrimPrefix(ce.Callee, "make_slice_")}
				}
				if il, ok := s.Init.(*IntLitExpr); ok {
					intInits[s.Name] = il.Val
					hasIntInit[s.Name] = true
				}
			}
		}
	}
	scanInit(fn.Body)

	// Collect mutated variables & patterns inside the loop body
	mutVars := map[string]bool{}
	incVars := map[string]bool{}
	decVars := map[string]bool{}
	idxAssignedSlices := map[string]bool{}
	pushedSlices := map[string]bool{}
	var maxTrackerVar string
	var maxTrackerSlice string
	var minTrackerVar string
	var minTrackerSlice string
	var fillSlice string
	var fillValExpr string

	var scanBody func([]Stmt)
	scanBody = func(ss []Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *AssignStmt:
				mutVars[s.Name] = true
				if be, ok := s.Value.(*BinaryExpr); ok {
					if id, ok2 := be.Left.(*IdentExpr); ok2 && id.Name == s.Name {
						if be.Op == "+" {
							incVars[s.Name] = true
						} else if be.Op == "-" {
							decVars[s.Name] = true
						}
					}
				}
			case *IndexAssignStmt:
				idxAssignedSlices[s.Base] = true
				if valStr := synthExprToAion(s.Value); valStr != "" {
					fillSlice = s.Base
					fillValExpr = valStr
				}
			case *IfStmt:
				// Detect max/min tracking pattern: `if xs[i] > best { best = xs[i] }`
				if be, ok := s.Cond.(*BinaryExpr); ok && len(s.Then) == 1 {
					if as, ok2 := s.Then[0].(*AssignStmt); ok2 {
						if ix, ok3 := be.Left.(*IndexExpr); ok3 {
							if rid, ok4 := be.Right.(*IdentExpr); ok4 && rid.Name == as.Name {
								if be.Op == ">" || be.Op == ">=" {
									maxTrackerVar = as.Name
									maxTrackerSlice = ix.Base
								} else if be.Op == "<" || be.Op == "<=" {
									minTrackerVar = as.Name
									minTrackerSlice = ix.Base
								}
							}
						}
					}
				}
				scanBody(s.Then)
				scanBody(s.Else)
			case *ExprStmt:
				if ce, ok := s.Expr.(*CallExpr); ok && ce.Callee == "push" && len(ce.Args) >= 1 {
					if id, ok2 := ce.Args[0].Expr.(*IdentExpr); ok2 {
						pushedSlices[id.Name] = true
					}
				}
			case *WhileStmt:
				scanBody(s.Body)
			}
		}
	}
	scanBody(lp.Body)

	// Extract constants appearing in preconditions (e.g. `<= 1000`, `<= 10000`) for accumulator bounds
	var preBounds []int64
	seenBnd := map[int64]bool{}
	var collectPreNums func(Expr)
	collectPreNums = func(e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *IntLitExpr:
			if x.Val > 0 && x.Val <= 1000000000 && !seenBnd[x.Val] {
				seenBnd[x.Val] = true
				preBounds = append(preBounds, x.Val)
			}
		case *BinaryExpr:
			collectPreNums(x.Left)
			collectPreNums(x.Right)
		case *UnaryExpr:
			collectPreNums(x.X)
		case *QuantExpr:
			collectPreNums(x.Collection)
			collectPreNums(x.Where)
			collectPreNums(x.Body)
		}
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "requires" || ct.Kind == "preserves" {
			collectPreNums(ct.Expr)
		}
	}
	sort.Slice(preBounds, func(i, j int) bool { return preBounds[i] < preBounds[j] })

	// 1. Loop index / condition bounds
	var loopIdxVar string
	var loopUpperStr string
	var extractCondBounds func(Expr)
	extractCondBounds = func(e Expr) {
		be, ok := e.(*BinaryExpr)
		if !ok {
			return
		}
		if be.Op == "&&" {
			extractCondBounds(be.Left)
			extractCondBounds(be.Right)
			return
		}
		lStr := synthExprToAion(be.Left)
		rStr := synthExprToAion(be.Right)
		if lStr == "" || rStr == "" {
			return
		}
		switch be.Op {
		case "<":
			if lid, ok := be.Left.(*IdentExpr); ok {
				if loopIdxVar == "" {
					loopIdxVar = lid.Name
					loopUpperStr = rStr
				}
				add(fmt.Sprintf("%s >= 0", lid.Name))
				if v, ok2 := intInits[lid.Name]; ok2 && v > 0 {
					add(fmt.Sprintf("%s >= %d", lid.Name, v))
				}
				add(fmt.Sprintf("%s <= %s", lid.Name, rStr))
			} else if lbe, ok := be.Left.(*BinaryExpr); ok && lbe.Op == "+" {
				if lid, ok2 := lbe.Left.(*IdentExpr); ok2 {
					if loopIdxVar == "" {
						loopIdxVar = lid.Name
						loopUpperStr = rStr
					}
					add(fmt.Sprintf("%s >= 0", lid.Name))
					add(fmt.Sprintf("%s <= %s", lid.Name, rStr))
				}
			}
			if rid, ok := be.Right.(*IdentExpr); ok && mutVars[rid.Name] {
				add(fmt.Sprintf("%s >= 0", rid.Name))
				add(fmt.Sprintf("%s >= %s", rid.Name, lStr))
				for _, sp := range sliceParams {
					add(fmt.Sprintf("%s <= len(%s)", rid.Name, sp))
				}
				for lv := range lenVars {
					add(fmt.Sprintf("%s <= %s", rid.Name, lv))
				}
			}
		case "<=":
			if lid, ok := be.Left.(*IdentExpr); ok {
				if loopIdxVar == "" {
					loopIdxVar = lid.Name
					loopUpperStr = rStr
				}
				add(fmt.Sprintf("%s >= 0", lid.Name))
				add(fmt.Sprintf("%s <= %s + 1", lid.Name, rStr))
				add(fmt.Sprintf("%s <= %s", lid.Name, rStr))
			}
			if rid, ok := be.Right.(*IdentExpr); ok && mutVars[rid.Name] {
				add(fmt.Sprintf("%s >= 0", rid.Name))
				for _, sp := range sliceParams {
					add(fmt.Sprintf("%s <= len(%s)", rid.Name, sp))
				}
			}
		case ">", ">=":
			if lid, ok := be.Left.(*IdentExpr); ok {
				add(fmt.Sprintf("%s >= 0", lid.Name))
				if v, ok2 := intInits[lid.Name]; ok2 {
					add(fmt.Sprintf("%s <= %d", lid.Name, v))
				}
				for _, sp := range sliceParams {
					add(fmt.Sprintf("%s <= len(%s)", lid.Name, sp))
				}
				for lv := range lenVars {
					add(fmt.Sprintf("%s <= %s", lid.Name, lv))
				}
			}
		}
	}
	extractCondBounds(lp.Cond)

	// 2. Slice length preservation invariants
	for _, sp := range mutSliceParams {
		if idxAssignedSlices[sp] && !pushedSlices[sp] {
			add(fmt.Sprintf("len(%s) == old(len(%s))", sp, sp))
		}
	}
	for lv, sn := range lenVars {
		if idxAssignedSlices[sn] && !pushedSlices[sn] {
			add(fmt.Sprintf("len(%s) == %s", sn, lv))
		}
	}

	// 3. Mutated integer / accumulator invariants
	var sortedMut []string
	for v := range mutVars {
		if v != loopIdxVar {
			sortedMut = append(sortedMut, v)
		}
	}
	sort.Strings(sortedMut)
	for _, v := range sortedMut {
		ty := varTypes[v]
		if ty.Name != "" && !isViperIntType(ty.Name) {
			continue
		}
		if hasIntInit[v] && intInits[v] >= 0 {
			add(fmt.Sprintf("%s >= 0", v))
		} else {
			add(fmt.Sprintf("%s >= 0", v))
		}
		if loopIdxVar != "" {
			if incVars[v] {
				add(fmt.Sprintf("%s <= %s", v, loopIdxVar))
				if loopUpperStr != "" {
					add(fmt.Sprintf("%s <= %s", v, loopUpperStr))
				}
				for _, bnd := range preBounds {
					add(fmt.Sprintf("%s <= %s * %d", v, loopIdxVar, bnd))
					if bnd <= 10000 {
						add(fmt.Sprintf("%s <= %s * %d", v, loopIdxVar, bnd*bnd))
					}
				}
				// Triangular sum bound `acc <= i * n` (e.g., summing indices 0..i-1)
				if loopUpperStr != "" {
					add(fmt.Sprintf("%s <= %s * %s", v, loopIdxVar, loopUpperStr))
				}
			}
			// Index tracker bounds (e.g. `best_idx < n`)
			if loopUpperStr != "" {
				add(fmt.Sprintf("%s < %s", v, loopUpperStr))
				add(fmt.Sprintf("%s <= %s", v, loopUpperStr))
			}
		}
	}

	// 4. Quantified prefix invariants (`forall k: i64 where k >= 0 && k < i: ...`)
	if loopIdxVar != "" {
		if maxTrackerVar != "" && maxTrackerSlice != "" {
			add(fmt.Sprintf("forall k: i64 where k >= 0 && k < %s: %s >= %s[k]", loopIdxVar, maxTrackerVar, maxTrackerSlice))
		}
		if minTrackerVar != "" && minTrackerSlice != "" {
			add(fmt.Sprintf("forall k: i64 where k >= 0 && k < %s: %s <= %s[k]", loopIdxVar, minTrackerVar, minTrackerSlice))
		}
		if fillSlice != "" && fillValExpr != "" && !strings.Contains(fillValExpr, loopIdxVar) && !strings.Contains(fillValExpr, "[") {
			add(fmt.Sprintf("forall k: i64 where k >= 0 && k < %s: %s[k] == %s", loopIdxVar, fillSlice, fillValExpr))
		}
		// Non-negative prefix on integer slices
		for _, sp := range sliceParams {
			if varTypes[sp].DType == "i64" && idxAssignedSlices[sp] {
				add(fmt.Sprintf("forall k: i64 where k >= 0 && k < %s: %s[k] >= 0", loopIdxVar, sp))
			}
		}
	}

	return cands
}

// runHoudiniOnFn performs classic Houdini fixed-point pruning over candidate loop invariants
// for a single function `fn` in `f`, using Silicon (`ViperServer` daemon when installed).
func runHoudiniOnFn(f *File, fn *FnDecl, opts ProveAssistOptions) ([]SynthesizedLoopInv, bool) {
	loops := collectFnLoops(fn)
	if len(loops) == 0 {
		return nil, false
	}

	type loopState struct {
		loop     *WhileStmt
		origInvs []Contract
		cands    []string
		exprs    []Expr
	}
	states := make([]*loopState, len(loops))
	totalCands := 0
	for i, lp := range loops {
		cs := generateLoopInvCandidates(fn, lp)
		if opts.MaxCandidates > 0 && len(cs) > opts.MaxCandidates {
			cs = cs[:opts.MaxCandidates]
		}
		ex := make([]Expr, len(cs))
		for j, c := range cs {
			e, err := parseSynthExpr(c)
			if err == nil {
				ex[j] = e
			}
		}
		states[i] = &loopState{
			loop:     lp,
			origInvs: append([]Contract(nil), lp.Invariants...),
			cands:    cs,
			exprs:    ex,
		}
		totalCands += len(cs)
	}
	if totalCands == 0 {
		return nil, false
	}

	restoreAll := func() {
		for _, st := range states {
			st.loop.Invariants = append([]Contract(nil), st.origInvs...)
		}
	}
	defer restoreAll()

	applyCurrent := func() {
		for i, st := range states {
			// Place candidate bounds/index invariants BEFORE existing user invariants so Viper's
			// left-to-right well-definedness check (e.g. `i >= 0 && i <= n` before `power_sum(xs, i)`)
			// succeeds and Houdini can prune failing candidates in a single pass.
			var invs []Contract
			for j, e := range st.exprs {
				if e != nil {
					// Unique synthetic source line lets Silicon pinpoint EVERY failing candidate in 1 batch pass!
					invs = append(invs, Contract{Kind: "invariant", Expr: e, Span: Span{Line: 900000 + i*1000 + j, Col: 1}})
				}
			}
			invs = append(invs, st.origInvs...)
			st.loop.Invariants = invs
		}
	}

	backend := opts.Backend
	if backend == "" {
		backend = "silicon"
	}

	verifyCurrent := func(vacuity bool) (*ViperInfo, *ViperEmitResult, *Diagnostic) {
		applyCurrent()
		cfg := opts.viperConfig()
		cfg.Enabled = true
		cfg.Backend = backend
		cfg.CheckOverflow = true
		cfg.Vacuity = vacuity
		cfg.StrictAI = true
		cfg.OnlyFns = map[string]bool{fn.Name: true}
		_, info, emitted, diag := runViperVerify(f, cfg)
		return info, emitted, diag
	}

	// Houdini fixed-point loop: batch-prune EVERY failing candidate invariant in 1 Silicon pass via exact synthetic line IDs!
	for iter := 0; iter < 24; iter++ {
		info, _, _ := verifyCurrent(false)
		if info != nil && info.Verdict == "verified" && info.Dropped == 0 {
			break
		}
		prunedAny := false
		if info != nil {
			badLines := map[int]bool{}
			for _, vd := range info.Diagnostics {
				if vd.Line >= 900000 {
					badLines[vd.Line] = true
				}
			}
			for i, st := range states {
				var keepCands []string
				var keepExprs []Expr
				for j, c := range st.cands {
					if badLines[900000+i*1000+j] {
						prunedAny = true
						continue
					}
					keepCands = append(keepCands, c)
					keepExprs = append(keepExprs, st.exprs[j])
				}
				st.cands = keepCands
				st.exprs = keepExprs
			}
		}
		if !prunedAny {
			break
		}
	}

	// Confirm full verification with Vacuity=true!
	finalInfo, _, finalDiag := verifyCurrent(true)
	verified := finalDiag == nil && finalInfo != nil && finalInfo.Verdict == "verified" && finalInfo.Dropped == 0

	// Redundancy minimization: if verified, drop any candidate that is not needed to verify the function.
	if verified {
		for _, st := range states {
			for j := len(st.cands) - 1; j >= 0; j-- {
				if len(st.cands) <= 1 {
					break
				}
				savedC := st.cands[j]
				savedE := st.exprs[j]
				st.cands = append(st.cands[:j], st.cands[j+1:]...)
				st.exprs = append(st.exprs[:j], st.exprs[j+1:]...)
				inf, _, dg := verifyCurrent(false)
				if dg != nil || inf == nil || inf.Verdict != "verified" || inf.Dropped > 0 {
					// Needed! Put it back.
					st.cands = append(st.cands[:j], append([]string{savedC}, st.cands[j:]...)...)
					st.exprs = append(st.exprs[:j], append([]Expr{savedE}, st.exprs[j:]...)...)
				}
			}
		}
	}

	var out []SynthesizedLoopInv
	for _, st := range states {
		if len(st.cands) > 0 {
			out = append(out, SynthesizedLoopInv{
				Fn:         fn.Name,
				LoopLine:   st.loop.Span.Line,
				loopCol:    st.loop.Span.Col,
				Invariants: append([]string(nil), st.cands...),
				Verified:   verified,
			})
		}
	}
	return out, verified
}

// generateEnsuresCandidates produces candidate `ensures` clauses from `fn`'s signature and return paths.
func generateEnsuresCandidates(fn *FnDecl) []string {
	var cands []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		for _, ct := range fn.Contracts {
			if ct.Kind == "ensures" && strings.TrimSpace(synthExprToAion(ct.Expr)) == s {
				return
			}
		}
		if _, err := parseSynthExpr(s); err != nil {
			return
		}
		seen[s] = true
		cands = append(cands, s)
	}

	if isViperIntType(fn.RetType.Name) {
		add("result >= 0")
		add("result > 0")
		add("result <= 0")
		// Relations against each integer parameter
		var intParams []string
		for _, p := range fn.Params {
			if p.Ghost {
				continue
			}
			if isViperIntType(p.Type.Name) {
				intParams = append(intParams, p.Name)
				add(fmt.Sprintf("result >= %s", p.Name))
				add(fmt.Sprintf("result <= %s", p.Name))
				add(fmt.Sprintf("result == %s", p.Name))
				add(fmt.Sprintf("result == %s + 1", p.Name))
				add(fmt.Sprintf("result == %s - 1", p.Name))
				add(fmt.Sprintf("result > %s", p.Name))
				add(fmt.Sprintf("result < %s", p.Name))
			} else if p.Type.Name == "Slice" {
				add(fmt.Sprintf("result <= len(%s)", p.Name))
				add(fmt.Sprintf("result < len(%s)", p.Name))
			}
		}
		if len(intParams) == 2 {
			a, b := intParams[0], intParams[1]
			add(fmt.Sprintf("result == %s || result == %s", a, b))
			add(fmt.Sprintf("result == %s + %s", a, b))
			add(fmt.Sprintf("result == %s - %s", a, b))
			add(fmt.Sprintf("result == %s * %s", a, b))
		}
		// Exact return expressions directly from AST ReturnStmts
		var retExprs []string
		var walkRet func([]Stmt)
		walkRet = func(ss []Stmt) {
			for _, st := range ss {
				switch s := st.(type) {
				case *ReturnStmt:
					if s.Value != nil {
						if rs := synthExprToAion(s.Value); rs != "" {
							retExprs = append(retExprs, rs)
						}
					}
				case *IfStmt:
					if cs := synthExprToAion(s.Cond); cs != "" {
						if len(s.Then) == 1 {
							if rs, ok := s.Then[0].(*ReturnStmt); ok && rs.Value != nil {
								if rvs := synthExprToAion(rs.Value); rvs != "" {
									add(fmt.Sprintf("(%s) ==> result == %s", cs, rvs))
								}
							}
						}
						if len(s.Else) == 1 {
							if rs, ok := s.Else[0].(*ReturnStmt); ok && rs.Value != nil {
								if rvs := synthExprToAion(rs.Value); rvs != "" {
									add(fmt.Sprintf("(!(%s)) ==> result == %s", cs, rvs))
								}
							}
						}
					}
					walkRet(s.Then)
					walkRet(s.Else)
				}
			}
		}
		walkRet(fn.Body)
		if len(retExprs) == 1 {
			add("result == " + retExprs[0])
		} else if len(retExprs) == 2 {
			add(fmt.Sprintf("result == %s || result == %s", retExprs[0], retExprs[1]))
		}
	}

	// Mutated struct param field relations (`old(...)`)
	for _, p := range fn.Params {
		if p.Mode != ModeMut || p.Ghost {
			continue
		}
		if p.Type.Name == "Slice" {
			add(fmt.Sprintf("len(%s) == old(len(%s))", p.Name, p.Name))
		}
	}

	return cands
}

// suggestVerifiedEnsuresForFn finds surviving AST mutants for `fn`, synthesizes candidate
// `ensures` strengthenings, and returns ONLY candidates that are BOTH proven valid on the
// original function AND strictly kill at least one surviving mutant.
func suggestVerifiedEnsuresForFn(f *File, fn *FnDecl, opts ProveAssistOptions) ([]SynthesizedEnsures, float64, float64) {
	backend := opts.Backend
	if backend == "" {
		backend = "silicon"
	}
	limit := opts.MutateLimit
	if limit <= 0 {
		limit = 12
	}
	baseCfg := opts.viperConfig()
	baseCfg.Enabled = true
	baseCfg.Backend = backend
	baseCfg.CheckOverflow = true
	baseCfg.Vacuity = true
	baseCfg.StrictAI = true
	baseCfg.OnlyFns = map[string]bool{fn.Name: true}

	// Ensure original function verifies before suggesting strengthenings.
	_, bInfo, _, bDiag := runViperVerify(f, baseCfg)
	if bDiag != nil || bInfo == nil || bInfo.Verdict != "verified" {
		return nil, 0, 0
	}

	sites := collectViperMutationSites(f, map[string]bool{fn.Name: true})
	if len(sites) == 0 {
		return nil, 100, 100
	}
	if len(sites) > limit {
		sites = sites[:limit]
	}

	// Helper: check if mutant `m` is killed under current `fn.Contracts`.
	mutantStatus := func(m viperMutationSite) string {
		m.apply()
		defer m.revert()
		mutCfg := baseCfg
		mutCfg.Vacuity = false
		_, mInfo, _, mDiag := runViperVerify(f, mutCfg)
		return viperMutantStatus(mInfo, mDiag)
	}
	isKilled := func(m viperMutationSite) bool { return mutantStatus(m) == "killed" }

	var survivors []viperMutationSite
	usable := sites[:0:0]
	for _, s := range sites {
		switch mutantStatus(s) {
		case "survived":
			survivors = append(survivors, s)
			usable = append(usable, s)
		case "killed":
			usable = append(usable, s)
		}
	}
	if sites = usable; len(sites) == 0 {
		return nil, 100, 100
	}
	baseKilled := len(sites) - len(survivors)
	baseRate := 100.0 * float64(baseKilled) / float64(len(sites))
	if len(survivors) == 0 {
		return nil, baseRate, baseRate
	}

	cands := generateEnsuresCandidates(fn)
	origContracts := append([]Contract(nil), fn.Contracts...)
	defer func() {
		fn.Contracts = origContracts
	}()

	// Step 1 (Batch Houdini Soundness Filter): test ALL candidate `ensures` together in 1-2 Silicon passes
	// using synthetic line IDs `950000 + j` to discard invalid postconditions in O(1) solver calls!
	type validEnsCand struct {
		text string
		expr Expr
	}
	var validPool []validEnsCand
	for _, cStr := range cands {
		if ex, err := parseSynthExpr(cStr); err == nil {
			validPool = append(validPool, validEnsCand{text: cStr, expr: ex})
		}
	}
	verifiedBatch := false
	for pass := 0; pass < 32 && len(validPool) > 0; pass++ {
		trial := append([]Contract(nil), origContracts...)
		for j, vc := range validPool {
			trial = append(trial, Contract{Kind: "ensures", Expr: vc.expr, Span: Span{Line: 950000 + j, Col: 1}})
		}
		fn.Contracts = trial
		batchCfg := baseCfg
		batchCfg.Vacuity = false
		_, vInfo, _, vDiag := runViperVerify(f, batchCfg)
		if vDiag == nil && vInfo != nil && vInfo.Verdict == "verified" && vInfo.Dropped == 0 {
			verifiedBatch = true
			break
		}
		badLines := map[int]bool{}
		if vInfo != nil {
			for _, vd := range vInfo.Diagnostics {
				if vd.Line >= 950000 {
					badLines[vd.Line] = true
				}
			}
		}
		if len(badLines) == 0 {
			validPool = nil
			break
		}
		var nextPool []validEnsCand
		for j, vc := range validPool {
			if !badLines[950000+j] {
				nextPool = append(nextPool, vc)
			}
		}
		validPool = nextPool
	}
	if !verifiedBatch {
		validPool = nil
	}
	fn.Contracts = append([]Contract(nil), origContracts...)

	var chosen []SynthesizedEnsures
	remaining := append([]viperMutationSite(nil), survivors...)

	for _, vc := range validPool {
		if len(remaining) == 0 {
			break
		}
		fn.Contracts = append(append([]Contract(nil), fn.Contracts...), Contract{
			Kind: "ensures",
			Expr: vc.expr,
			Span: fn.Span,
		})
		// Step 2 (Utility): Keep ONLY verified `ensures` that kill at least one surviving mutant!
		var stillAlive []viperMutationSite
		var killedSamples []string
		for _, m := range remaining {
			if isKilled(m) {
				killedSamples = append(killedSamples, fmt.Sprintf("%s:%d (%s -> %s)", m.kind, m.span.Line, m.before, m.after))
			} else {
				stillAlive = append(stillAlive, m)
			}
		}
		if len(killedSamples) == 0 {
			fn.Contracts = fn.Contracts[:len(fn.Contracts)-1]
			continue
		}
		chosen = append(chosen, SynthesizedEnsures{
			Fn:            fn.Name,
			Clause:        vc.text,
			KillsMutants:  len(killedSamples),
			KilledSamples: killedSamples,
		})
		remaining = stillAlive
	}

	improvedKilled := len(sites) - len(remaining)
	improvedRate := 100.0 * float64(improvedKilled) / float64(len(sites))
	return chosen, baseRate, improvedRate
}

// applyProveAssistToSource adds the synthesized clauses to the source text and returns the
// formatted result plus a diff. It fails when a clause cannot be placed on its own loop or function.
func applyProveAssistToSource(filename, origSrc string, loopInvs []SynthesizedLoopInv, ensSugg []SynthesizedEnsures) (string, string, error) {
	if len(loopInvs) == 0 && len(ensSugg) == 0 {
		return origSrc, "", nil
	}
	f, d := parseFile(filename, origSrc)
	if d != nil {
		return "", "", fmt.Errorf("parse %s: %s", filename, d.Message)
	}
	var places []clausePlace
	for _, li := range loopInvs {
		if len(li.Invariants) == 0 {
			continue
		}
		pl, err := findLoopPlace(f, li)
		if err != nil {
			return "", "", err
		}
		places = append(places, pl)
	}
	ensByFn := map[string][]string{}
	for _, es := range ensSugg {
		ensByFn[es.Fn] = append(ensByFn[es.Fn], es.Clause)
	}
	for i, fn := range f.Funcs {
		if len(ensByFn[fn.Name]) > 0 {
			places = append(places, clausePlace{fn: i, loop: -1, clauses: ensByFn[fn.Name]})
			delete(ensByFn, fn.Name)
		}
	}
	for nm := range ensByFn {
		return "", "", fmt.Errorf("no function %q in %s to add `ensures` to", nm, filename)
	}
	patched := origSrc
	for _, pl := range places {
		var err error
		if patched, err = placeClauses(filename, patched, pl); err != nil {
			return "", "", err
		}
	}
	if formatted, fdiag := formatAionSource(filename, patched); fdiag == nil {
		patched = formatted
	}
	if _, d := parseFile(filename, patched); d != nil {
		return "", "", fmt.Errorf("patched source does not parse: %s", d.Message)
	}
	return patched, buildSimpleUnifiedDiff(filename, origSrc, patched), nil
}

// clausePlace names a loop (by its order in a function) or, with loop -1, the function itself.
type clausePlace struct {
	fn, loop int
	clauses  []string
}

func findLoopPlace(f *File, li SynthesizedLoopInv) (clausePlace, error) {
	var found []clausePlace
	for i, fn := range f.Funcs {
		for j, lp := range collectFnLoops(fn) {
			if lp.Span.Line == li.LoopLine && (li.loopCol == 0 || lp.Span.Col == li.loopCol) {
				found = append(found, clausePlace{fn: i, loop: j, clauses: li.Invariants})
			}
		}
	}
	if len(found) != 1 {
		return clausePlace{}, fmt.Errorf("cannot tell which loop on line %d the invariants of %q belong to", li.LoopLine, li.Fn)
	}
	return found[0], nil
}

// placeClauses inserts the clauses before the body (or first invariant) of their loop or function.
// Positions are tokens, so comments and strings do not count, and the parser confirms each try.
func placeClauses(filename, src string, pl clausePlace) (string, error) {
	// shape is how many clauses and statements the target has, and how many loops each function has.
	shape := func(text string) (start Span, clauses int, rest string, ok bool) {
		f, d := parseFile(filename, text)
		if d != nil || pl.fn >= len(f.Funcs) {
			return Span{}, 0, "", false
		}
		for _, fn := range f.Funcs {
			loops := collectFnLoops(fn)
			rest += fmt.Sprintf("%s:%d:%d;", fn.Name, len(fn.Body), len(loops))
			for _, lp := range loops {
				rest += fmt.Sprintf("%d,", len(lp.Body))
			}
		}
		fn := f.Funcs[pl.fn]
		if pl.loop < 0 {
			return fn.Span, len(fn.Contracts), rest, true
		}
		loops := collectFnLoops(fn)
		if pl.loop >= len(loops) {
			return Span{}, 0, "", false
		}
		return loops[pl.loop].Span, len(loops[pl.loop].Invariants), rest, true
	}
	start, had, rest, ok := shape(src)
	if !ok {
		return "", fmt.Errorf("cannot find the place for `%s`", pl.clauses[0])
	}
	word := "ensures "
	if pl.loop >= 0 {
		word = "invariant "
	}
	lines := strings.SplitAfter(src, "\n")
	for _, tok := range lex(src) {
		ln, col := tok.Span.Line, tok.Span.Col
		if ln < start.Line || (ln == start.Line && col <= start.Col) || ln > len(lines) || col > len(lines[ln-1]) {
			continue
		}
		if tok.Kind != TokLBrace && (pl.loop < 0 || tok.Text != "invariant") {
			continue
		}
		indent := leadingSpaces(lines[start.Line-1]) + "    "
		before, after := strings.TrimRight(lines[ln-1][:col-1], " \t"), lines[ln-1][col-1:]
		var b strings.Builder
		b.WriteString(strings.Join(lines[:ln-1], ""))
		if before != "" {
			b.WriteString(before + "\n")
		}
		for _, cl := range pl.clauses {
			b.WriteString(indent + word + cl + "\n")
		}
		if tok.Kind == TokLBrace {
			indent = leadingSpaces(lines[start.Line-1])
		}
		b.WriteString(indent + after + strings.Join(lines[ln:], ""))
		if _, has, r, ok := shape(b.String()); ok && has == had+len(pl.clauses) && r == rest {
			return b.String(), nil
		}
	}
	return "", fmt.Errorf("cannot place `%s` without changing the program", pl.clauses[0])
}

func leadingSpaces(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func buildSimpleUnifiedDiff(filename, a, b string) string {
	if a == b {
		return ""
	}
	al := strings.Split(a, "\n")
	bl := strings.Split(b, "\n")
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", filename, filename)
	// Emit clean minimal diff hunk over changed range
	lo := 0
	for lo < len(al) && lo < len(bl) && al[lo] == bl[lo] {
		lo++
	}
	hiA := len(al)
	hiB := len(bl)
	for hiA > lo && hiB > lo && al[hiA-1] == bl[hiB-1] {
		hiA--
		hiB--
	}
	ctxLo := lo - 2
	if ctxLo < 0 {
		ctxLo = 0
	}
	ctxHiA := hiA + 2
	if ctxHiA > len(al) {
		ctxHiA = len(al)
	}
	ctxHiB := hiB + 2
	if ctxHiB > len(bl) {
		ctxHiB = len(bl)
	}
	fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", ctxLo+1, ctxHiA-ctxLo, ctxLo+1, ctxHiB-ctxLo)
	for i := ctxLo; i < lo; i++ {
		fmt.Fprintf(&out, " %s\n", al[i])
	}
	for i := lo; i < hiA; i++ {
		fmt.Fprintf(&out, "-%s\n", al[i])
	}
	for i := lo; i < hiB; i++ {
		fmt.Fprintf(&out, "+%s\n", bl[i])
	}
	for i := hiA; i < ctxHiA; i++ {
		fmt.Fprintf(&out, " %s\n", al[i])
	}
	return out.String()
}

// loadProveAssistFile parses, resolves std/* or package imports, evaluates top-level consts,
// monomorphizes generics, and type-checks Aion source text for `prove-assist`.
func loadProveAssistFile(filename, src string, opts ProveAssistOptions) (*File, error) {
	pol := opts.Sandbox
	sandboxOnly := opts.SandboxOnly || pol != nil
	pf, pd := parseFile(filename, src)
	if pd != nil {
		return nil, fmt.Errorf("%s: %s", pd.ErrorCode, pd.Message)
	}
	pf.Sandbox = pol
	if sandboxOnly {
		for _, imp := range pf.Imports {
			if _, sd := resolveSandboxImportDir(filename, imp, pol); sd != nil {
				return nil, fmt.Errorf("%s: %s", sd.ErrorCode, sd.Message)
			}
		}
	}
	if len(pf.Imports) == 0 {
		lowerPackage(pf)
		if d := lowerUnit(pf); d != nil {
			return nil, fmt.Errorf("%s: %s", d.ErrorCode, d.Message)
		}
		pf.setCfg(opts.Config)
		if cd := checkAndLowerEx(pf, sandboxOnly || opts.Config.StrictCaps || hasOSMain(pf)); cd != nil {
			return nil, fmt.Errorf("%s: %s", cd.ErrorCode, cd.Message)
		}
		return pf, nil
	}
	tmpDir, err := os.MkdirTemp("", "aion_assist_load_*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	loadPath := filepath.Join(tmpDir, filepath.Base(filename))
	if !strings.HasSuffix(loadPath, ".ao") {
		loadPath = filepath.Join(tmpDir, "assist.ao")
	}
	if !sandboxOnly && filename != "" {
		if st, serr := os.Stat(filepath.Dir(filename)); serr == nil && st.IsDir() {
			tf, terr := os.CreateTemp(filepath.Dir(filename), ".aion_assist_*.ao")
			if terr == nil {
				loadPath = tf.Name()
				_ = tf.Close()
				defer os.Remove(loadPath)
			}
		}
	}
	if err := os.WriteFile(loadPath, []byte(src), 0o644); err != nil {
		return nil, err
	}
	ctx := opts.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	autoCerts, cleanDeps, dd, err := autoProveDepsIn(ctx, loadPath, nil, "", nil, pol)
	if err != nil {
		return nil, err
	}
	defer cleanDeps()
	if dd != nil {
		return nil, fmt.Errorf("%s: %s", dd.ErrorCode, dd.Message)
	}
	u, ld, err := loadUnitIn(loadPath, autoCerts, pol)
	if err != nil {
		return nil, err
	}
	if ld != nil {
		return nil, fmt.Errorf("%s: %s", ld.ErrorCode, ld.Message)
	}
	u.File.setCfg(opts.Config)
	if cd := checkAndLowerEx(u.File, sandboxOnly || opts.Config.StrictCaps || hasOSMain(u.File)); cd != nil {
		return nil, fmt.Errorf("%s: %s", cd.ErrorCode, cd.Message)
	}
	return u.File, nil
}

// runProveAssistSource runs Houdini loop-invariant synthesis and optional mutation-guided
// `ensures` suggestion directly on Aion source text.
func runProveAssistSource(filename, src string, opts ProveAssistOptions) (*ProveAssistResult, error) {
	t0 := time.Now()
	f, err := loadProveAssistFile(filename, src, opts)
	if err != nil {
		return nil, err
	}
	if len(opts.OnlyFns) > 0 {
		known := map[string]bool{}
		for _, fn := range f.Funcs {
			if !fn.Imported && fn.ExternABI == "" && len(fn.TypeParams) == 0 {
				known[fn.Name] = true
			}
		}
		for nm := range opts.OnlyFns {
			if !known[nm] {
				return nil, fmt.Errorf("E311_VIPER_FAILED: unknown function %q in fn filter", nm)
			}
		}
	}
	backend := opts.Backend
	if backend == "" {
		backend = "silicon"
	}

	res := &ProveAssistResult{File: filename}

	// Check baseline verification status
	baseCfg := opts.viperConfig()
	baseCfg.Enabled = true
	baseCfg.Backend = backend
	baseCfg.CheckOverflow = true
	baseCfg.Vacuity = true
	baseCfg.StrictAI = true
	if len(opts.OnlyFns) > 0 {
		baseCfg.OnlyFns = opts.OnlyFns
	}
	_, bInfo, _, bDiag := runViperVerify(f, baseCfg)
	res.VerifiedBefore = bDiag == nil && bInfo != nil && bInfo.Verdict == "verified" && bInfo.Dropped == 0

	// 1. Run Houdini loop-invariant synthesis on target functions with loops that don't yet verify
	for _, fn := range f.Funcs {
		if err := opts.cancelled(); err != nil {
			return nil, err
		}
		if fn.Imported || fn.ExternABI != "" || fn.Ghost || len(fn.TypeParams) > 0 {
			continue
		}
		if len(opts.OnlyFns) > 0 && !opts.OnlyFns[fn.Name] {
			continue
		}
		if len(opts.OnlyFns) == 0 && viperSkipsMain(f, fn) {
			continue
		}
		loops := collectFnLoops(fn)
		if len(loops) > 0 {
			// Check if this function already verifies cleanly
			fnCfg := baseCfg
			fnCfg.OnlyFns = map[string]bool{fn.Name: true}
			_, fi, _, fd := runViperVerify(f, fnCfg)
			if fd != nil || fi == nil || fi.Verdict != "verified" {
				invs, _ := runHoudiniOnFn(f, fn, opts)
				res.LoopInvariants = append(res.LoopInvariants, invs...)
			}
		}
	}

	// Clauses go into the source, so they use the names written there.
	for i := range res.LoopInvariants {
		for j, inv := range res.LoopInvariants[i].Invariants {
			res.LoopInvariants[i].Invariants[j] = sourceNames(inv)
		}
	}

	// Apply synthesized loop invariants before running optional mutation-guided ensures suggestion
	workingSrc := src
	if len(res.LoopInvariants) > 0 {
		patched, _, err := applyProveAssistToSource(filename, src, res.LoopInvariants, nil)
		if err == nil && patched != "" {
			workingSrc = patched
			if pf, perr := loadProveAssistFile(filename, workingSrc, opts); perr == nil {
				f = pf
			}
		}
	}

	// 2. Mutation-guided verified ensures suggestion
	if opts.MutateSuggest {
		var totalBase, totalImp float64
		var fnCount int
		for _, fn := range f.Funcs {
			if err := opts.cancelled(); err != nil {
				return nil, err
			}
			if fn.Imported || fn.ExternABI != "" || fn.Ghost || len(fn.TypeParams) > 0 {
				continue
			}
			if len(opts.OnlyFns) > 0 && !opts.OnlyFns[fn.Name] {
				continue
			}
			if len(opts.OnlyFns) == 0 && viperSkipsMain(f, fn) {
				continue
			}
			sugg, bRate, iRate := suggestVerifiedEnsuresForFn(f, fn, opts)
			for i := range sugg {
				sugg[i].Clause = sourceNames(sugg[i].Clause)
			}
			res.EnsuresSuggested = append(res.EnsuresSuggested, sugg...)
			totalBase += bRate
			totalImp += iRate
			fnCount++
		}
		if fnCount > 0 {
			res.BaselineKillRate = totalBase / float64(fnCount)
			res.ImprovedKillRate = totalImp / float64(fnCount)
		}
	}

	// 3. Build final formatted patch + diff and verify the final patched source live in Silicon!
	if err := opts.cancelled(); err != nil {
		return nil, err
	}
	patched, diff, err := applyProveAssistToSource(filename, src, res.LoopInvariants, res.EnsuresSuggested)
	if err != nil {
		return nil, err
	}
	res.PatchedSource = patched
	res.UnifiedDiff = diff

	if patched != src {
		if pf, perr := loadProveAssistFile(filename, patched, opts); perr == nil {
			_, pInfo, _, pDiag := runViperVerify(pf, baseCfg)
			res.VerifiedAfter = pDiag == nil && pInfo != nil && pInfo.Verdict == "verified" && pInfo.Dropped == 0
		}
	} else {
		res.VerifiedAfter = res.VerifiedBefore
	}
	res.ElapsedMS = time.Since(t0).Milliseconds()
	return res, nil
}

// applyVerifiedPatch writes the patched source only when that exact text was verified and the file
// still holds what was read. ApplyNote says what happened.
func applyVerifiedPatch(path string, raw []byte, res *ProveAssistResult) error {
	switch {
	case res.PatchedSource == "" || res.PatchedSource == string(raw):
		res.ApplyNote = "nothing to apply, file unchanged"
		return nil
	case !res.VerifiedAfter:
		res.ApplyNote = "patch not applied, file unchanged: the patched source does not verify"
		return nil
	}
	if cur, err := os.ReadFile(path); err != nil {
		return err
	} else if !bytes.Equal(cur, raw) {
		return fmt.Errorf("%s changed while the patch was being checked; patch not applied", path)
	}
	if err := os.WriteFile(path, []byte(res.PatchedSource), 0o644); err != nil {
		return err
	}
	res.Applied, res.ApplyNote = true, "applied verified patch"
	return nil
}

// runProveAssistCLI implements `aionc prove-assist <file.ao> [--fn <name>] [--apply] [--mutate-suggest] [--json]`.
func runProveAssistCLI(args []string) int {
	opts := ProveAssistOptions{Backend: "silicon", OnlyFns: map[string]bool{}}
	applyInPlace := false
	asJSON := false
	filePath := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--fn":
			if i+1 < len(args) {
				i++
				for _, nm := range strings.Split(args[i], ",") {
					nm = strings.TrimSpace(nm)
					if nm != "" {
						opts.OnlyFns[nm] = true
					}
				}
			}
		case "--apply":
			applyInPlace = true
		case "--mutate-suggest":
			opts.MutateSuggest = true
		case "--mutate-limit":
			if i+1 < len(args) {
				i++
				if v, err := strconv.Atoi(args[i]); err == nil && v > 0 {
					opts.MutateLimit = v
				}
			}
		case "--backend":
			if i+1 < len(args) {
				i++
				opts.Backend = args[i]
			}
		case "--json":
			asJSON = true
		default:
			if filePath == "" && !strings.HasPrefix(args[i], "-") {
				filePath = args[i]
			}
		}
	}
	if filePath == "" {
		fmt.Fprintln(os.Stderr, "usage: aionc prove-assist <file.ao> [--fn <name>] [--apply] [--mutate-suggest] [--json]")
		return 2
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	res, err := runProveAssistSource(filePath, string(raw), opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if applyInPlace {
		if err := applyVerifiedPatch(filePath, raw, res); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if asJSON {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Printf("prove-assist %s: verified_before=%t verified_after=%t loop_invs=%d ensures_suggested=%d elapsed=%dms\n",
			filePath, res.VerifiedBefore, res.VerifiedAfter, len(res.LoopInvariants), len(res.EnsuresSuggested), res.ElapsedMS)
		if opts.MutateSuggest {
			fmt.Printf("mutation kill rate: %.1f%% -> %.1f%%\n", res.BaselineKillRate, res.ImprovedKillRate)
		}
		if res.UnifiedDiff != "" {
			fmt.Println(res.UnifiedDiff)
		}
		if applyInPlace {
			fmt.Printf("%s: %s\n", filePath, res.ApplyNote)
		}
	}
	if !res.VerifiedAfter {
		return 1
	}
	return 0
}
