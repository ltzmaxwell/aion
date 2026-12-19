package main

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strings"
)

var (
	noProofOptFlag   = false // enabled by default; pass --no-proof-opt to disable
	viperOptFlag     = false // opt-in --viper-opt: feed Viper-verified safety checks into ProofElisions
	reportElidedFlag bool
)

type elisionState uint8

const (
	elisionUnseen elisionState = iota
	elisionProven
	elisionUnsafe // sticky: any unproven path poisons this node
)

type typedElision struct {
	state elisionState
	ty    string
}

type ProofElisionStats struct {
	BoundsElided     int `json:"bounds_elided"`
	BoundsKept       int `json:"bounds_kept"`
	OverflowElided   int `json:"overflow_elided"`
	OverflowKept     int `json:"overflow_kept"`
	DivModElided     int `json:"divmod_elided"`
	DivModKept       int `json:"divmod_kept"`
	InvariantsElided int `json:"invariants_elided"`
	InvariantsKept   int `json:"invariants_kept"`
	NonNullElided    int `json:"nonnull_elided,omitempty"`
	NonNullKept      int `json:"nonnull_kept,omitempty"`
	PostcondElided   int `json:"postcond_elided,omitempty"`
	PostcondKept     int `json:"postcond_kept,omitempty"`

	StructRulesElided int `json:"struct_rules_elided,omitempty"`
	StructRulesKept   int `json:"struct_rules_kept,omitempty"`
	SimdElided        int `json:"simd_elided,omitempty"`
	SimdKept          int `json:"simd_kept,omitempty"`
}

func (s ProofElisionStats) TotalElided() int {
	return s.BoundsElided + s.OverflowElided + s.DivModElided + s.InvariantsElided + s.NonNullElided + s.PostcondElided + s.StructRulesElided + s.SimdElided
}

func (s ProofElisionStats) TotalKept() int {
	return s.BoundsKept + s.OverflowKept + s.DivModKept + s.InvariantsKept + s.NonNullKept + s.PostcondKept + s.StructRulesKept + s.SimdKept
}

type invKey struct {
	stmt *WhileStmt
	idx  int
}

// ruleKey is one check of a struct rule: the expression, call, `with`, write or function it belongs
// to, the variable it looks at, and which enclosing struct it tests (0 is the value itself).
type ruleKey struct {
	node any
	name string
	idx  int
}

type ProofElisions struct {
	SafeBounds    map[any]elisionState         // *IndexExpr, *IndexAssignStmt
	SafeArith     map[*BinaryExpr]typedElision // +, -, *
	SafeUnaryNeg  map[*UnaryExpr]typedElision  // unary -
	SafeDivMod    map[*BinaryExpr]typedElision // /, %
	SafeInvariant map[invKey]elisionState      // proven WhileStmt invariants (keyed by AST node + index, never collides across files)
	SafeNonNull   map[any]elisionState         // proven non-nil Ref[T] dereferences (*FieldExpr, *FieldAssignStmt)
	SafePostcond  map[*FnDecl]elisionState     // proven function postconditions (Viper-verified with runtime-guarded requires)
	SafeRule      map[ruleKey]elisionState     // checks of struct rules
	SafeSimd      map[*CallExpr]elisionState   // proven SIMD slice/string load/store bounds (M82)
	Stats         ProofElisionStats
}

func newProofElisions() *ProofElisions {
	return &ProofElisions{
		SafeBounds:    map[any]elisionState{},
		SafeArith:     map[*BinaryExpr]typedElision{},
		SafeUnaryNeg:  map[*UnaryExpr]typedElision{},
		SafeDivMod:    map[*BinaryExpr]typedElision{},
		SafeInvariant: map[invKey]elisionState{},
		SafeNonNull:   map[any]elisionState{},
		SafePostcond:  map[*FnDecl]elisionState{},
		SafeRule:      map[ruleKey]elisionState{},
		SafeSimd:      map[*CallExpr]elisionState{},
	}
}

func (pe *ProofElisions) recordBounds(node any, ok bool) {
	if pe == nil {
		return
	}
	cur := pe.SafeBounds[node]
	if cur == elisionUnsafe {
		return
	}
	if ok {
		pe.SafeBounds[node] = elisionProven
	} else {
		pe.SafeBounds[node] = elisionUnsafe
	}
}

func (pe *ProofElisions) recordArith(node *BinaryExpr, ty string, ok bool) {
	if pe == nil {
		return
	}
	cur := pe.SafeArith[node]
	if cur.state == elisionUnsafe {
		return
	}
	if ok && ty != "" && (cur.state == elisionUnseen || cur.ty == ty) {
		pe.SafeArith[node] = typedElision{state: elisionProven, ty: ty}
	} else {
		pe.SafeArith[node] = typedElision{state: elisionUnsafe}
	}
}

func (pe *ProofElisions) recordDivMod(node *BinaryExpr, ty string, ok bool) {
	if pe == nil {
		return
	}
	cur := pe.SafeDivMod[node]
	if cur.state == elisionUnsafe {
		return
	}
	if ok && ty != "" && (cur.state == elisionUnseen || cur.ty == ty) {
		pe.SafeDivMod[node] = typedElision{state: elisionProven, ty: ty}
	} else {
		pe.SafeDivMod[node] = typedElision{state: elisionUnsafe}
	}
}

func (pe *ProofElisions) recordUnaryNeg(node *UnaryExpr, ty string, ok bool) {
	if pe == nil {
		return
	}
	cur := pe.SafeUnaryNeg[node]
	if cur.state == elisionUnsafe {
		return
	}
	if ok && ty != "" && (cur.state == elisionUnseen || cur.ty == ty) {
		pe.SafeUnaryNeg[node] = typedElision{state: elisionProven, ty: ty}
	} else {
		pe.SafeUnaryNeg[node] = typedElision{state: elisionUnsafe}
	}
}

func (pe *ProofElisions) recordInvariant(stmt *WhileStmt, idx int, ok bool) {
	if pe == nil {
		return
	}
	k := invKey{stmt: stmt, idx: idx}
	cur := pe.SafeInvariant[k]
	if cur == elisionUnsafe {
		return
	}
	if ok {
		pe.SafeInvariant[k] = elisionProven
	} else {
		pe.SafeInvariant[k] = elisionUnsafe
	}
}

func (pe *ProofElisions) recordRule(k ruleKey, ok bool) {
	if pe == nil || pe.SafeRule[k] == elisionUnsafe {
		return
	}
	if ok {
		pe.SafeRule[k] = elisionProven
	} else {
		pe.SafeRule[k] = elisionUnsafe
	}
}

func (pe *ProofElisions) isRuleProven(k ruleKey) bool {
	return pe != nil && !noProofOptFlag && pe.SafeRule[k] == elisionProven
}

func (pe *ProofElisions) recordSimd(node *CallExpr, ok bool) {
	if pe == nil || node == nil {
		return
	}
	if pe.SafeSimd == nil {
		pe.SafeSimd = map[*CallExpr]elisionState{}
	}
	cur := pe.SafeSimd[node]
	if cur == elisionUnsafe {
		return
	}
	if ok {
		pe.SafeSimd[node] = elisionProven
	} else {
		pe.SafeSimd[node] = elisionUnsafe
	}
}

func (pe *ProofElisions) isSimdProven(node *CallExpr) bool {
	return pe != nil && !noProofOptFlag && node != nil && pe.SafeSimd[node] == elisionProven
}

// mergeFrom combines per-function elision records into pe, preserving elisionUnsafe dominance.
func (pe *ProofElisions) mergeFrom(src *ProofElisions) {
	if pe == nil || src == nil {
		return
	}
	for k, st := range src.SafeBounds {
		pe.recordBounds(k, st == elisionProven)
	}
	for k, te := range src.SafeArith {
		pe.recordArith(k, te.ty, te.state == elisionProven)
	}
	for k, te := range src.SafeUnaryNeg {
		pe.recordUnaryNeg(k, te.ty, te.state == elisionProven)
	}
	for k, te := range src.SafeDivMod {
		pe.recordDivMod(k, te.ty, te.state == elisionProven)
	}
	for k, st := range src.SafeInvariant {
		pe.recordInvariant(k.stmt, k.idx, st == elisionProven)
	}
	for k, st := range src.SafeRule {
		pe.recordRule(k, st == elisionProven)
	}
	for k, st := range src.SafeSimd {
		pe.recordSimd(k, st == elisionProven)
	}
}

func (pe *ProofElisions) isBoundsProven(node any) bool {
	return pe != nil && !noProofOptFlag && pe.SafeBounds[node] == elisionProven
}

func (pe *ProofElisions) isArithProven(node *BinaryExpr, ty string) bool {
	if pe == nil || noProofOptFlag {
		return false
	}
	e := pe.SafeArith[node]
	return e.state == elisionProven && e.ty == ty
}

func (pe *ProofElisions) isDivModProven(node *BinaryExpr, ty string) bool {
	if pe == nil || noProofOptFlag {
		return false
	}
	e := pe.SafeDivMod[node]
	return e.state == elisionProven && e.ty == ty
}

func (pe *ProofElisions) isUnaryNegProven(node *UnaryExpr, ty string) bool {
	if pe == nil || noProofOptFlag {
		return false
	}
	e := pe.SafeUnaryNeg[node]
	return e.state == elisionProven && e.ty == ty
}

func (pe *ProofElisions) isInvariantProven(stmt *WhileStmt, idx int) bool {
	return pe != nil && !noProofOptFlag && pe.SafeInvariant[invKey{stmt: stmt, idx: idx}] == elisionProven
}

func (pe *ProofElisions) isNonNullProven(node any) bool {
	return pe != nil && !noProofOptFlag && pe.SafeNonNull[node] == elisionProven
}

func (pe *ProofElisions) isPostcondProven(fn *FnDecl) bool {
	return pe != nil && !noProofOptFlag && fn != nil && pe.SafePostcond[fn] == elisionProven
}

func (pe *ProofElisions) SummaryStats() ProofElisionStats {
	var s ProofElisionStats
	if pe == nil || noProofOptFlag {
		return s
	}
	for _, st := range pe.SafeBounds {
		if st == elisionProven {
			s.BoundsElided++
		} else if st == elisionUnsafe {
			s.BoundsKept++
		}
	}
	for _, e := range pe.SafeArith {
		if e.state == elisionProven {
			s.OverflowElided++
		} else if e.state == elisionUnsafe {
			s.OverflowKept++
		}
	}
	for _, e := range pe.SafeUnaryNeg {
		if e.state == elisionProven {
			s.OverflowElided++
		} else if e.state == elisionUnsafe {
			s.OverflowKept++
		}
	}
	for _, e := range pe.SafeDivMod {
		if e.state == elisionProven {
			s.DivModElided++
		} else if e.state == elisionUnsafe {
			s.DivModKept++
		}
	}
	for _, st := range pe.SafeInvariant {
		if st == elisionProven {
			s.InvariantsElided++
		} else if st == elisionUnsafe {
			s.InvariantsKept++
		}
	}
	for _, st := range pe.SafeNonNull {
		if st == elisionProven {
			s.NonNullElided++
		} else if st == elisionUnsafe {
			s.NonNullKept++
		}
	}
	for _, st := range pe.SafePostcond {
		if st == elisionProven {
			s.PostcondElided++
		} else if st == elisionUnsafe {
			s.PostcondKept++
		}
	}
	for _, st := range pe.SafeRule {
		if st == elisionProven {
			s.StructRulesElided++
		} else if st == elisionUnsafe {
			s.StructRulesKept++
		}
	}
	for _, st := range pe.SafeSimd {
		if st == elisionProven {
			s.SimdElided++
		} else if st == elisionUnsafe {
			s.SimdKept++
		}
	}
	return s
}

func funcMapHasMain(f *File) (*FnDecl, bool) {
	for _, fn := range f.Funcs {
		if fn.Name == "main" {
			return fn, true
		}
	}
	return nil, false
}

func formatElisionReport(stats ProofElisionStats, asJSON bool) string {
	if asJSON {
		b, _ := json.MarshalIndent(stats, "", "  ")
		return string(b)
	}
	extra := ""
	if stats.NonNullElided > 0 || stats.PostcondElided > 0 {
		extra = fmt.Sprintf(" nonnull=%d postcond=%d", stats.NonNullElided, stats.PostcondElided)
	}
	if n := stats.StructRulesElided + stats.StructRulesKept; n > 0 {
		extra += fmt.Sprintf(" struct_rules=%d/%d", stats.StructRulesElided, n)
	}
	if n := stats.SimdElided + stats.SimdKept; n > 0 {
		extra += fmt.Sprintf(" simd=%d/%d", stats.SimdElided, n)
	}
	return fmt.Sprintf("proof_opt: bounds=%d/%d overflow=%d/%d divmod=%d/%d invariants=%d/%d%s (total_elided=%d)",
		stats.BoundsElided, stats.BoundsElided+stats.BoundsKept,
		stats.OverflowElided, stats.OverflowElided+stats.OverflowKept,
		stats.DivModElided, stats.DivModElided+stats.DivModKept,
		stats.InvariantsElided, stats.InvariantsElided+stats.InvariantsKept,
		extra,
		stats.TotalElided())
}

// mergeViperElisions safely merges AST safety checks proven by Viper (Silicon/Carbon)
// into `f.Elisions` when `--viper-opt` is explicitly enabled.
// Soundness rule: only functions whose `requires` clauses are ALL runtime-enforced
// (zero `isSpecOnlyExpr`/ghost preconditions) and that were verified with `-check-overflow`,
// non-vacuity (`Vacuity=true`), and `0` dropped functions may elide body checks.
func mergeViperElisions(f *File, emitted *ViperEmitResult, info *ViperInfo) int {
	if f == nil || emitted == nil || emitted.SourceMap == nil || info == nil {
		return 0
	}
	if info.Verdict != "verified" || !info.CheckOverflow || !info.Vacuity || info.Dropped > 0 || noProofOptFlag {
		return 0
	}
	if f.Elisions == nil {
		f.Elisions = newProofElisions()
	}
	if f.Elisions.SafeNonNull == nil {
		f.Elisions.SafeNonNull = map[any]elisionState{}
	}
	if f.Elisions.SafePostcond == nil {
		f.Elisions.SafePostcond = map[*FnDecl]elisionState{}
	}
	fnByName := map[string]*FnDecl{}
	for _, fn := range f.Funcs {
		fnByName[fn.Name] = fn
	}
	structsByName := map[string]*StructDecl{}
	for _, sd := range f.Structs {
		structsByName[sd.Name] = sd
	}
	ifacesByName := map[string]*InterfaceDecl{}
	for _, id := range f.Interfaces {
		ifacesByName[id.Name] = id
	}
	enumsByName := map[string]*EnumDecl{}
	for _, ed := range f.Enums {
		enumsByName[ed.Name] = ed
	}
	rules := rulesOf(f)
	var typeHasUncheckedPre func(ty TypeRef, seen map[string]bool) bool
	typeHasUncheckedPre = func(ty TypeRef, seen map[string]bool) bool {
		if ty.ResourceInv != nil {
			return true
		}
		if ty.Name == "Func" && len(ty.FnContracts) > 0 {
			return true
		}
		if id, ok := ifacesByName[ty.Name]; ok {
			for _, m := range id.Methods {
				if len(m.Contracts) > 0 {
					return true
				}
			}
		}
		sn := ty.Name
		if ty.Name == "Ref" || ty.Name == "Slice" || ty.Name == "Mutex" || ty.Name == "Chan" {
			sn = ty.DType
		} else if ty.Name == "Map" {
			if colon := strings.IndexByte(ty.DType, ':'); colon >= 0 {
				if typeHasUncheckedPre(TypeRef{Name: ty.DType[:colon]}, seen) || typeHasUncheckedPre(TypeRef{Name: ty.DType[colon+1:]}, seen) {
					return true
				}
			}
			sn = ""
		}
		if sd, ok := structsByName[sn]; ok {
			// Every caller checks a struct passed by value, except the parts that cannot run.
			if len(sd.Invariants) > 0 && (sn != ty.Name || len(rules.partsOf(sd).spec) > 0) {
				return true
			}
			if !seen["struct:"+sd.Name] {
				seen["struct:"+sd.Name] = true
				for _, fld := range sd.Fields {
					if typeHasUncheckedPre(fld.Type, seen) {
						return true
					}
				}
			}
		}
		if ed, ok := enumsByName[sn]; ok {
			if !seen["enum:"+ed.Name] {
				seen["enum:"+ed.Name] = true
				for _, v := range ed.Variants {
					if v.HasType && typeHasUncheckedPre(v.Type, seen) {
						return true
					}
				}
			}
		}
		for _, in := range ty.Inner {
			if in != nil && typeHasUncheckedPre(*in, seen) {
				return true
			}
		}
		return false
	}
	fnHasRuntimeGuardedPre := func(fn *FnDecl) bool {
		if fn == nil || fn.Ghost {
			return false
		}
		if fn.Recv != nil && typeHasUncheckedPre(fn.Recv.Type, map[string]bool{}) {
			return false
		}
		if rules.inRule[fn.Name] {
			return false // a rule calls it before the value is known to keep the rule
		}
		for _, p := range fn.Params {
			if !p.Ghost && typeHasUncheckedPre(p.Type, map[string]bool{}) {
				return false
			}
		}
		return !asksUncheckedByCode(fn, fnByName)
	}

	inline := inlineNodes(f)
	merged := 0
	for _, fnName := range info.VerifiedFns {
		fn := fnByName[fnName]
		if !fnHasRuntimeGuardedPre(fn) {
			continue
		}
		hasRuntimeEnsures := false
		gVars := collectFnGhostVars(fn)
		for _, ct := range fn.Contracts {
			if ct.Kind == "ensures" && !isSpecOnlyExpr(ct.Expr) && !exprHasGhostRef(ct.Expr, fnByName, gVars) {
				hasRuntimeEnsures = true
				break
			}
		}
		if hasRuntimeEnsures && f.Elisions.SafePostcond[fn] != elisionProven {
			f.Elisions.SafePostcond[fn] = elisionProven
			merged++
		}
		for _, loc := range emitted.SourceMap.ChecksByFn[fnName] {
			if loc.ASTNode == nil || inline[loc.ASTNode] {
				continue
			}
			switch loc.Kind {
			case "bounds":
				if f.Elisions.SafeBounds[loc.ASTNode] != elisionProven {
					f.Elisions.SafeBounds[loc.ASTNode] = elisionProven
					merged++
				}
			case "overflow":
				if bx, ok := loc.ASTNode.(*BinaryExpr); ok && loc.IntType != "" {
					if f.Elisions.SafeArith[bx].state != elisionProven {
						f.Elisions.SafeArith[bx] = typedElision{state: elisionProven, ty: loc.IntType}
						merged++
					}
				}
			case "unary_neg":
				if ux, ok := loc.ASTNode.(*UnaryExpr); ok && loc.IntType != "" {
					if f.Elisions.SafeUnaryNeg[ux].state != elisionProven {
						f.Elisions.SafeUnaryNeg[ux] = typedElision{state: elisionProven, ty: loc.IntType}
						merged++
					}
				}
			case "div0":
				if bx, ok := loc.ASTNode.(*BinaryExpr); ok && loc.IntType != "" {
					if f.Elisions.SafeDivMod[bx].state != elisionProven {
						f.Elisions.SafeDivMod[bx] = typedElision{state: elisionProven, ty: loc.IntType}
						merged++
					}
				}
			case "invariant":
				if ws, ok := loc.ASTNode.(*WhileStmt); ok {
					k := invKey{stmt: ws, idx: loc.InvIdx}
					if f.Elisions.SafeInvariant[k] != elisionProven {
						f.Elisions.SafeInvariant[k] = elisionProven
						merged++
					}
				}
			case "nil_ref":
				if f.Elisions.SafeNonNull[loc.ASTNode] != elisionProven {
					f.Elisions.SafeNonNull[loc.ASTNode] = elisionProven
					merged++
				}
			case "simd":
				if ce, ok := loc.ASTNode.(*CallExpr); ok {
					if f.Elisions.SafeSimd == nil {
						f.Elisions.SafeSimd = map[*CallExpr]elisionState{}
					}
					if f.Elisions.SafeSimd[ce] != elisionProven {
						f.Elisions.SafeSimd[ce] = elisionProven
						merged++
					}
				}
			}
		}
	}
	return merged
}

// inlineNodes is all code inside inline functions. Viper may have judged it for one call only, or
// under a `requires` that nothing tests, so its checks stay.
func inlineNodes(f *File) map[any]bool {
	in := map[any]bool{}
	for _, fn := range f.Funcs {
		visitStmts(fn.Body, func(e Expr) {
			if fl, ok := e.(*FnLitExpr); ok {
				visitStmts(fl.Body, func(e Expr) { in[e] = true }, func(s Stmt) { in[s] = true })
			}
		}, nil)
	}
	return in
}

// Exact arbitrary-precision integer bounds for Aion fixed-width types.
var (
	bigMinI8  = big.NewInt(-128)
	bigMaxI8  = big.NewInt(127)
	bigMinI16 = big.NewInt(-32768)
	bigMaxI16 = big.NewInt(32767)
	bigMinI32 = big.NewInt(-2147483648)
	bigMaxI32 = big.NewInt(2147483647)
	bigMinI64 = big.NewInt(math.MinInt64)
	bigMaxI64 = big.NewInt(math.MaxInt64)
	bigZero   = big.NewInt(0)
	bigMaxU8  = big.NewInt(255)
	bigMaxU16 = big.NewInt(65535)
	bigMaxU32 = big.NewInt(4294967295)
	bigMaxU64 = new(big.Int).SetUint64(math.MaxUint64)
)

func intTypeBigBounds(ty string) (lo, hi *big.Int, unsigned bool, ok bool) {
	switch ty {
	case "i8":
		return bigMinI8, bigMaxI8, false, true
	case "i16":
		return bigMinI16, bigMaxI16, false, true
	case "i32":
		return bigMinI32, bigMaxI32, false, true
	case "i64":
		return bigMinI64, bigMaxI64, false, true
	case "u8":
		return bigZero, bigMaxU8, true, true
	case "u16":
		return bigZero, bigMaxU16, true, true
	case "u32":
		return bigZero, bigMaxU32, true, true
	case "u64":
		return bigZero, bigMaxU64, true, true
	}
	return nil, nil, false, false
}

type bigIval struct {
	lo, hi       *big.Int
	loInf, hiInf bool
}

func bigIvalFromIval(iv ival) bigIval {
	out := bigIval{loInf: iv.loInf, hiInf: iv.hiInf}
	if !iv.loInf {
		out.lo = big.NewInt(iv.lo)
	}
	if !iv.hiInf {
		out.hi = big.NewInt(iv.hi)
	}
	return out
}

func (iv *bigIval) intersect(lo, hi *big.Int) {
	if lo != nil {
		if iv.loInf || lo.Cmp(iv.lo) > 0 {
			iv.lo = new(big.Int).Set(lo)
			iv.loInf = false
		}
	}
	if hi != nil {
		if iv.hiInf || hi.Cmp(iv.hi) < 0 {
			iv.hi = new(big.Int).Set(hi)
			iv.hiInf = false
		}
	}
}

// buildBigBox seeds exact machine-width bounds for typed variables and len(...) atoms,
// then runs 3 passes of sound relational propagation using math/big.Int (zero solver overflow).
func buildBigBox(bx box, facts []cons, varTypes map[string]string) map[string]bigIval {
	bb := map[string]bigIval{}
	ensure := func(v string) bigIval {
		if iv, ok := bb[v]; ok {
			return iv
		}
		iv := bigIvalFromIval(bx.get(v))
		if strings.HasPrefix(v, "len(") {
			iv.intersect(bigZero, bigMaxI64)
		} else if ty, ok := varTypes[v]; ok {
			if tlo, thi, _, ok2 := intTypeBigBounds(ty); ok2 {
				iv.intersect(tlo, thi)
			}
		}
		bb[v] = iv
		return iv
	}
	for v := range bx {
		ensure(v)
	}
	for _, f := range facts {
		for v := range f.L.c {
			ensure(v)
		}
	}
	for pass := 0; pass < 3; pass++ {
		changed := false
		for _, f := range facts {
			if f.op != ">=" && f.op != "==" {
				continue
			}
			for v, a := range f.L.c {
				if a != 1 && a != -1 {
					continue
				}
				// a*v + rest >= 0  =>  a*v >= -max(rest)
				rest := lin{c: map[string]int64{}, k: f.L.k}
				for u, cu := range f.L.c {
					if u != v {
						rest.c[u] = cu
					}
				}
				_, rhi, _, rhiInf := bigLinRange(rest, bb, varTypes)
				if rhiInf {
					continue
				}
				iv := ensure(v)
				bound := new(big.Int).Neg(rhi)
				if a == -1 {
					// -v + rest >= 0 => v <= max(rest)
					bound = new(big.Int).Set(rhi)
					if iv.hiInf || bound.Cmp(iv.hi) < 0 {
						iv.hi = bound
						iv.hiInf = false
						bb[v] = iv
						changed = true
					}
				} else {
					// v + rest >= 0 => v >= -max(rest)
					if iv.loInf || bound.Cmp(iv.lo) > 0 {
						iv.lo = bound
						iv.loInf = false
						bb[v] = iv
						changed = true
					}
				}
			}
		}
		if !changed {
			break
		}
	}
	return bb
}

func bigLinRange(L lin, bb map[string]bigIval, varTypes map[string]string) (lo, hi *big.Int, loInf, hiInf bool) {
	return bigLinRangeDepth(L, bb, varTypes, 0)
}

func bigLinRangeDepth(L lin, bb map[string]bigIval, varTypes map[string]string, depth int) (lo, hi *big.Int, loInf, hiInf bool) {
	lo = big.NewInt(L.k)
	hi = big.NewInt(L.k)
	for v, a := range L.c {
		iv, ok := bb[v]
		if !ok {
			iv = bigIval{loInf: true, hiInf: true}
			if strings.HasPrefix(v, "len(") {
				iv.intersect(bigZero, bigMaxI64)
			} else if ty, ok2 := varTypes[v]; ok2 {
				if tlo, thi, _, ok3 := intTypeBigBounds(ty); ok3 {
					iv.intersect(tlo, thi)
				}
			}
		}
		if depth < 4 {
			if at, isNIA := lookupNIAAtom(v); isNIA {
				llo, lhi, lli, lhiInf := bigLinRangeDepth(at.Left, bb, varTypes, depth+1)
				rlo, rhi, rli, rhiInf := bigLinRangeDepth(at.Right, bb, varTypes, depth+1)
				switch at.Kind {
				case "mul":
					if !lli && !lhiInf && !rli && !rhiInf {
						p1 := new(big.Int).Mul(llo, rlo)
						p2 := new(big.Int).Mul(llo, rhi)
						p3 := new(big.Int).Mul(lhi, rlo)
						p4 := new(big.Int).Mul(lhi, rhi)
						mlo, mhi := p1, p1
						for _, p := range []*big.Int{p2, p3, p4} {
							if p.Cmp(mlo) < 0 {
								mlo = p
							}
							if p.Cmp(mhi) > 0 {
								mhi = p
							}
						}
						iv.intersect(mlo, mhi)
					}
				case "div":
					if !lli && !lhiInf && !rli && !rhiInf && llo.Sign() >= 0 && rlo.Cmp(big.NewInt(1)) >= 0 && rlo.Cmp(rhi) <= 0 && rhi.Sign() > 0 {
						dlo := new(big.Int).Quo(llo, rhi)
						dhi := new(big.Int).Quo(lhi, rlo)
						iv.intersect(dlo, dhi)
					}
				case "mod":
					if !lli && !rli && !rhiInf && llo.Sign() >= 0 && rlo.Cmp(big.NewInt(1)) >= 0 && rlo.Cmp(rhi) <= 0 && rhi.Sign() > 0 {
						mhi := new(big.Int).Sub(rhi, big.NewInt(1))
						iv.intersect(bigZero, mhi)
					}
				}
			}
		}
		vl, vh, vli, vhi := iv.lo, iv.hi, iv.loInf, iv.hiInf
		if a < 0 {
			vl, vh, vli, vhi = vh, vl, vhi, vli
		}
		ba := big.NewInt(a)
		if vli {
			loInf = true
		} else if !loInf {
			lo.Add(lo, new(big.Int).Mul(ba, vl))
		}
		if vhi {
			hiInf = true
		} else if !hiInf {
			hi.Add(hi, new(big.Int).Mul(ba, vh))
		}
	}
	return
}

// checkArithNoOverflow proves that (a op b) over mathematical integers Z
// always stays strictly within [min(ty), max(ty)].
func checkArithNoOverflow(bx box, facts []cons, varTypes map[string]string, op string, a, b lin, ty string) bool {
	tlo, thi, _, ok := intTypeBigBounds(ty)
	if !ok {
		return false
	}
	bb := buildBigBox(bx, facts, varTypes)
	var rlo, rhi *big.Int
	var rloInf, rhiInf bool
	switch op {
	case "+":
		// Combine linear forms first so cancellations like (x - 1) + 1 are exact!
		sum, okAdd := a.safeAdd(b)
		if okAdd {
			rlo, rhi, rloInf, rhiInf = bigLinRange(sum, bb, varTypes)
		} else {
			alo, ahi, ali, ahiInf := bigLinRange(a, bb, varTypes)
			blo, bhi, bli, bhiInf := bigLinRange(b, bb, varTypes)
			rloInf = ali || bli
			rhiInf = ahiInf || bhiInf
			if !rloInf {
				rlo = new(big.Int).Add(alo, blo)
			}
			if !rhiInf {
				rhi = new(big.Int).Add(ahi, bhi)
			}
		}
	case "-":
		negB, okNeg := b.safeScale(-1)
		if okNeg {
			if diff, okSub := a.safeAdd(negB); okSub {
				rlo, rhi, rloInf, rhiInf = bigLinRange(diff, bb, varTypes)
				break
			}
		}
		alo, ahi, ali, ahiInf := bigLinRange(a, bb, varTypes)
		blo, bhi, bli, bhiInf := bigLinRange(b, bb, varTypes)
		rloInf = ali || bhiInf
		rhiInf = ahiInf || bli
		if !rloInf {
			rlo = new(big.Int).Sub(alo, bhi)
		}
		if !rhiInf {
			rhi = new(big.Int).Sub(ahi, blo)
		}
	case "*":
		alo, ahi, ali, ahiInf := bigLinRange(a, bb, varTypes)
		blo, bhi, bli, bhiInf := bigLinRange(b, bb, varTypes)
		if ali || ahiInf || bli || bhiInf {
			// Check constant zero fast path (0 * x == 0).
			if (!ali && !ahiInf && alo.Sign() == 0 && ahi.Sign() == 0) ||
				(!bli && !bhiInf && blo.Sign() == 0 && bhi.Sign() == 0) {
				rlo, rhi = bigZero, bigZero
			} else {
				return false
			}
		} else {
			p1 := new(big.Int).Mul(alo, blo)
			p2 := new(big.Int).Mul(alo, bhi)
			p3 := new(big.Int).Mul(ahi, blo)
			p4 := new(big.Int).Mul(ahi, bhi)
			rlo, rhi = p1, p1
			for _, p := range []*big.Int{p2, p3, p4} {
				if p.Cmp(rlo) < 0 {
					rlo = p
				}
				if p.Cmp(rhi) > 0 {
					rhi = p
				}
			}
		}
	default:
		return false
	}
	if rloInf || rhiInf {
		return false
	}
	return rlo.Cmp(tlo) >= 0 && rhi.Cmp(thi) <= 0
}

// checkUnaryNegSafe proves `-a` cannot overflow signed integer type `ty` (i.e., a >= min(ty)+1).
func checkUnaryNegSafe(bx box, facts []cons, varTypes map[string]string, a lin, ty string) bool {
	tlo, thi, unsigned, ok := intTypeBigBounds(ty)
	if !ok || unsigned {
		return false
	}
	bb := buildBigBox(bx, facts, varTypes)
	alo, ahi, ali, ahiInf := bigLinRange(a, bb, varTypes)
	if ali || ahiInf {
		return false
	}
	nlo := new(big.Int).Neg(ahi)
	nhi := new(big.Int).Neg(alo)
	return nlo.Cmp(tlo) >= 0 && nhi.Cmp(thi) <= 0
}

// checkDivModSafe proves `a / b` or `a % b` cannot divide by zero or trap on MIN / -1.
func checkDivModSafe(bx box, facts []cons, varTypes map[string]string, a, b lin, ty string) bool {
	tlo, _, unsigned, ok := intTypeBigBounds(ty)
	if !ok {
		return false
	}
	// First prove b != 0.
	nonZero := provesRel(bx, facts, cons{b, "!="})
	bb := buildBigBox(bx, facts, varTypes)
	blo, bhi, bli, bhiInf := bigLinRange(b, bb, varTypes)
	if !nonZero {
		if (!bli && blo.Sign() > 0) || (!bhiInf && bhi.Sign() < 0) {
			nonZero = true
		}
	}
	if !nonZero {
		return false
	}
	if unsigned {
		return true
	}
	// For signed types, also prove !(a == MIN && b == -1).
	// Sufficient conditions: b >= 1, OR b <= -2, OR a >= MIN + 1.
	if !bli && blo.Cmp(big.NewInt(1)) >= 0 {
		return true
	}
	if !bhiInf && bhi.Cmp(big.NewInt(-2)) <= 0 {
		return true
	}
	alo, _, ali, _ := bigLinRange(a, bb, varTypes)
	if !ali && alo.Cmp(tlo) > 0 {
		return true
	}
	if bMinus1, ok := b.safeAdd(linConst(-1)); ok && provesRel(bx, facts, cons{bMinus1, ">="}) {
		return true
	}
	return false
}

// inferCountingLoopFacts soundly infers lower-bound invariants (v >= c) for loops without
// explicit `invariant` clauses when `v` has a proven lower bound `c` at loop entry and is
// strictly monotonically non-decreasing inside the loop body (`v = v + k` with k >= 0,
// and never mutated anywhere else in `s.Body`).
func (p *prover) inferCountingLoopFacts(s *WhileStmt) map[string]int64 {
	inferred := map[string]int64{}
	assigned := map[string]bool{}
	collectAssigned(s.Body, assigned)
	unsafeMut := map[string]bool{}
	collectUnsafeMutVars(s.Body, p.funcs, unsafeMut)
	collectUnsafeMutVars([]Stmt{&ExprStmt{Expr: s.Cond}}, p.funcs, unsafeMut)
	for name := range assigned {
		v := p.lookVar(name)
		if v == nil || v.shared || unsafeMut[name] || p.byRefCaptured[name] || p.unstable[v.key] {
			continue
		}
		l, ok := p.env[v.key]
		if !ok || !isIntType(v.ty.Name) {
			continue
		}
		lo, _, loInf, _ := p.bx.rng(l)
		if loInf || !onlyMonotonicInc(s.Body, name, v.ty.Name) {
			continue
		}
		// Besides those increments, nothing in the loop may write it.
		others := p.effectsOf(func(es *effScan) {
			es.skip = name
			es.expr(s.Cond)
			es.stmts(s.Body)
		})
		if !p.hits(others, v.key) {
			inferred[v.key] = lo
		}
	}
	return inferred
}

// onlyMonotonicInc reports whether every write to `v` in `stmts` is strictly `v = v + k`
// for a non-negative literal k of v's integer type ty (and no shadowing VarDeclStmt or MultiAssign).
func onlyMonotonicInc(stmts []Stmt, v, ty string) bool {
	sawInc := false
	var walk func([]Stmt) bool
	walk = func(ss []Stmt) bool {
		for _, st := range ss {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Name == v {
					return false
				}
			case *MultiVarDeclStmt:
				for _, nm := range s.Names {
					if nm == v {
						return false
					}
				}
			case *MultiAssignStmt:
				for _, nm := range s.Names {
					if nm == v {
						return false
					}
				}
			case *AssignStmt:
				if s.Name == v {
					b, ok := s.Value.(*BinaryExpr)
					if !ok || b.Op != "+" {
						return false
					}
					if id, ok := b.Left.(*IdentExpr); ok && id.Name == v {
						if lit, ok := b.Right.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 && intLitFitsType(lit.Val, ty) {
							sawInc = true
							continue
						}
					}
					if id, ok := b.Right.(*IdentExpr); ok && id.Name == v {
						if lit, ok := b.Left.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 && intLitFitsType(lit.Val, ty) {
							sawInc = true
							continue
						}
					}
					return false
				}
			case *IfStmt:
				if !walk(s.Then) || !walk(s.Else) {
					return false
				}
			case *WhileStmt:
				if !walk(s.Body) {
					return false
				}
			case *RegionStmt:
				if !walk(s.Body) {
					return false
				}
			case *WithStmt:
				if s.Name == v || !walk(s.Body) {
					return false
				}
			case *MatchStmt:
				for _, arm := range s.Arms {
					if arm.Binding == v || !walk(arm.Body) {
						return false
					}
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					if !walk(sc.Body) {
						return false
					}
				}
			case *DeferStmt:
				if !walk([]Stmt{s.Stmt}) {
					return false
				}
			}
		}
		return true
	}
	return walk(stmts) && sawInc
}

// collectByRefCaptures finds all variables captured by reference by any closure inside stmts.
func collectByRefCaptures(stmts []Stmt, out map[string]bool) {
	var walkExpr func(Expr)
	walkExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *BinaryExpr:
			walkExpr(x.Left)
			walkExpr(x.Right)
		case *UnaryExpr:
			walkExpr(x.X)
		case *IndexExpr:
			walkExpr(x.BaseExpr)
			walkExpr(x.Index)
			for _, r := range x.Rest {
				walkExpr(r)
			}
		case *FieldExpr:
			walkExpr(x.X)
		case *SliceExpr:
			walkExpr(x.Lo)
			walkExpr(x.Hi)
		case *StructLitExpr:
			for _, f := range x.Fields {
				walkExpr(f.Value)
			}
		case *FnLitExpr:
			for _, cap := range x.Captures {
				if cap.ByRef {
					out[cap.Name] = true
				}
			}
			collectByRefCaptures(x.Body, out)
		case *CallExpr:
			for _, a := range x.Args {
				walkExpr(a.Expr)
			}
		}
	}
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			walkExpr(s.Init)
		case *AssignStmt:
			walkExpr(s.Value)
		case *FieldAssignStmt:
			walkExpr(s.Value)
		case *IndexAssignStmt:
			walkExpr(s.Index)
			walkExpr(s.Value)
		case *ExprStmt:
			walkExpr(s.Expr)
		case *MultiVarDeclStmt:
			walkExpr(s.Init)
		case *MultiAssignStmt:
			walkExpr(s.Init)
		case *ReturnStmt:
			walkExpr(s.Value)
			for _, v := range s.Values {
				walkExpr(v)
			}
		case *IfStmt:
			walkExpr(s.Cond)
			collectByRefCaptures(s.Then, out)
			collectByRefCaptures(s.Else, out)
		case *WhileStmt:
			walkExpr(s.Cond)
			collectByRefCaptures(s.Body, out)
		case *RegionStmt:
			collectByRefCaptures(s.Body, out)
		case *WithStmt:
			walkExpr(s.Target)
			collectByRefCaptures(s.Body, out)
		case *MatchStmt:
			walkExpr(s.Expr)
			for _, arm := range s.Arms {
				collectByRefCaptures(arm.Body, out)
			}
		case *SwitchStmt:
			walkExpr(s.Expr)
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					walkExpr(v)
				}
				collectByRefCaptures(sc.Body, out)
			}
		case *DeferStmt:
			collectByRefCaptures([]Stmt{s.Stmt}, out)
		}
	}
}

// collectUnsafeMutVarsWithClosures extends collectUnsafeMutVars by also marking any
// byRefCaptured variables when stmts executes any non-trivial call that could invoke a closure.
func collectUnsafeMutVarsWithClosures(stmts []Stmt, funcs map[string]*FnDecl, byRefCaptured map[string]bool, out map[string]bool) {
	collectUnsafeMutVars(stmts, funcs, out)
	if len(byRefCaptured) == 0 {
		return
	}
	sawCall := false
	walkCalls(stmts, func(ce *CallExpr) {
		if sawCall {
			return
		}
		if ce.Callee != "len" && ce.Callee != "old" && ce.Callee != "proof_assert" && ce.Callee != "push" && !isIntType(ce.Callee) {
			sawCall = true
		}
	})
	if sawCall {
		for cv := range byRefCaptured {
			out[cv] = true
		}
	}
}

// collectUnsafeMutVars collects variables that may be mutated via mut call args, closures, or WithStmt.
func collectUnsafeMutVars(stmts []Stmt, funcs map[string]*FnDecl, out map[string]bool) {
	var walkExpr func(Expr)
	walkExpr = func(e Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *BinaryExpr:
			walkExpr(x.Left)
			walkExpr(x.Right)
		case *UnaryExpr:
			walkExpr(x.X)
		case *IndexExpr:
			walkExpr(x.BaseExpr)
			walkExpr(x.Index)
			for _, r := range x.Rest {
				walkExpr(r)
			}
		case *FieldExpr:
			walkExpr(x.X)
		case *SliceExpr:
			walkExpr(x.Lo)
			walkExpr(x.Hi)
		case *StructLitExpr:
			for _, f := range x.Fields {
				walkExpr(f.Value)
			}
		case *FnLitExpr:
			for _, cap := range x.Captures {
				if cap.ByRef {
					out[cap.Name] = true
				}
			}
		case *CallExpr:
			var callee *FnDecl
			if funcs != nil {
				callee = funcs[x.Callee]
			}
			for i, a := range x.Args {
				isMutArg := a.Mode == ModeMut || (callee != nil && i < len(callee.Params) && callee.Params[i].Mode == ModeMut)
				if isMutArg {
					if id, ok := a.Expr.(*IdentExpr); ok {
						out[id.Name] = true
					} else if fe, ok := a.Expr.(*FieldExpr); ok {
						if base, okB := fe.X.(*IdentExpr); okB {
							out[base.Name+"."+fe.Field] = true
						} else if rid := rootIdent(a.Expr); rid != nil {
							out[rid.Name] = true
						}
					} else if rid := rootIdent(a.Expr); rid != nil {
						out[rid.Name] = true
					}
				}
				walkExpr(a.Expr)
			}
		}
	}
	var walkStmts func([]Stmt)
	walkStmts = func(ss []Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				walkExpr(s.Value)
			case *ExprStmt:
				walkExpr(s.Expr)
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *ReturnStmt:
				walkExpr(s.Value)
				for _, v := range s.Values {
					walkExpr(v)
				}
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *WhileStmt:
				walkExpr(s.Cond)
				walkStmts(s.Body)
			case *RegionStmt:
				walkStmts(s.Body)
			case *WithStmt:
				if s.IsMut {
					if k := withMutTargetKey(s.Target); k != "" {
						out[k] = true
					}
				}
				walkExpr(s.Target)
				walkStmts(s.Body)
			case *MatchStmt:
				walkExpr(s.Expr)
				for _, arm := range s.Arms {
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, sc := range s.Cases {
					for _, v := range sc.Values {
						walkExpr(v)
					}
					walkStmts(sc.Body)
				}
			case *DeferStmt:
				walkStmts([]Stmt{s.Stmt})
			}
		}
	}
	walkStmts(stmts)
}
