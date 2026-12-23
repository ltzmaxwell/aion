package main

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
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

// ProofElisions holds check-removal stats and points to the file's lowered Meaning.
type ProofElisions struct {
	Meaning *Meaning
	Stats   ProofElisionStats
}

func newProofElisions(m *Meaning) *ProofElisions {
	return &ProofElisions{Meaning: m}
}

func (pe *ProofElisions) SummaryStats() ProofElisionStats {
	if pe == nil || noProofOptFlag || pe.Meaning == nil {
		return ProofElisionStats{}
	}
	return pe.Meaning.SummaryStats()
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

// mergeViperElisions marks lowered CheckNodes proven by Viper (Silicon/Carbon)
// on `f.Meaning` when `--viper-opt` is explicitly enabled, keeping only functions
// with all-runtime requires, -check-overflow, Vacuity=true, and 0 dropped fns.
func mergeViperElisions(f *File, emitted *ViperEmitResult, info *ViperInfo) int {
	if f == nil || f.Meaning == nil || emitted == nil || emitted.SourceMap == nil || info == nil {
		return 0
	}
	if info.Verdict != "verified" || !info.CheckOverflow || !info.Vacuity || info.Dropped > 0 || noProofOptFlag {
		return 0
	}
	m := f.Meaning
	if f.Elisions == nil {
		f.Elisions = newProofElisions(m)
	} else if f.Elisions.Meaning == nil {
		f.Elisions.Meaning = m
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
		if checks := m.FnEnsuresLink[fn]; len(checks) > 0 {
			anyNew := false
			for _, c := range checks {
				if c.State != elisionProven {
					c.MarkProven()
					anyNew = true
				}
			}
			if anyNew {
				merged++
			}
		}
		for _, loc := range emitted.SourceMap.ChecksByFn[fnName] {
			if loc.ASTNode == nil || inline[loc.ASTNode] {
				continue
			}
			switch loc.Kind {
			case "bounds":
				if im := m.Indexes[loc.ASTNode]; im != nil && im.Check != nil && im.Check.State != elisionProven {
					im.Check.MarkProven()
					merged++
				}
			case "overflow":
				if bx, ok := loc.ASTNode.(*BinaryExpr); ok && loc.IntType != "" {
					if am := m.Arith[bx]; am != nil && am.IntType == loc.IntType && am.OverflowCheck != nil && am.OverflowCheck.State != elisionProven {
						am.OverflowCheck.MarkProven()
						merged++
					}
				}
			case "unary_neg":
				if ux, ok := loc.ASTNode.(*UnaryExpr); ok && loc.IntType != "" {
					if am := m.Arith[ux]; am != nil && am.IntType == loc.IntType && am.OverflowCheck != nil && am.OverflowCheck.State != elisionProven {
						am.OverflowCheck.MarkProven()
						merged++
					}
				}
			case "div0":
				if bx, ok := loc.ASTNode.(*BinaryExpr); ok && loc.IntType != "" {
					if am := m.Arith[bx]; am != nil && am.IntType == loc.IntType && len(am.Checks) > 0 {
						anyNew := false
						for _, c := range am.Checks {
							if c.State != elisionProven {
								c.MarkProven()
								anyNew = true
							}
						}
						if anyNew {
							merged++
						}
					}
				}
			case "invariant":
				if ws, ok := loc.ASTNode.(*WhileStmt); ok {
					if pair, found := m.InvLink[invKey{stmt: ws, idx: loc.InvIdx}]; found {
						anyNew := false
						for _, c := range pair {
							if c != nil && c.State != elisionProven {
								c.MarkProven()
								anyNew = true
							}
						}
						if anyNew {
							merged++
						}
					}
				}
			case "nil_ref":
				if rm := m.Refs[loc.ASTNode]; rm != nil && rm.NilCheck != nil && rm.NilCheck.State != elisionProven {
					rm.NilCheck.MarkProven()
					merged++
				}
			case "simd":
				if ce, ok := loc.ASTNode.(*CallExpr); ok {
					if im := m.Indexes[ce]; im != nil && im.Check != nil && im.Check.State != elisionProven {
						im.Check.MarkProven()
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
			if f.op == "!=" && len(f.L.c) == 1 {
				for v, a := range f.L.c {
					if a != 1 && a != -1 {
						continue
					}
					excl := big.NewInt(f.L.k)
					if a == 1 {
						excl.Neg(excl)
					}
					iv := ensure(v)
					if !iv.loInf && excl.Cmp(iv.lo) == 0 {
						iv.lo = new(big.Int).Add(iv.lo, big.NewInt(1))
						bb[v] = iv
						changed = true
					}
					if !iv.hiInf && excl.Cmp(iv.hi) == 0 {
						iv.hi = new(big.Int).Sub(iv.hi, big.NewInt(1))
						bb[v] = iv
						changed = true
					}
				}
				continue
			}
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
	r := bigRanger{bb: bb, varTypes: varTypes, known: map[varAtDepth]bigIval{}}
	return r.lin(L, 0)
}

type varAtDepth struct {
	name  string
	depth int
}

// bigRanger works out the range of each variable once per depth.
type bigRanger struct {
	bb       map[string]bigIval
	varTypes map[string]string
	known    map[varAtDepth]bigIval
}

func (r *bigRanger) lin(L lin, depth int) (lo, hi *big.Int, loInf, hiInf bool) {
	lo = big.NewInt(L.k)
	hi = big.NewInt(L.k)
	for v, a := range L.c {
		iv := r.variable(v, depth)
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

func (r *bigRanger) variable(v string, depth int) bigIval {
	key := varAtDepth{v, depth}
	if iv, ok := r.known[key]; ok {
		return iv
	}
	iv, ok := r.bb[v]
	if !ok {
		iv = bigIval{loInf: true, hiInf: true}
		if strings.HasPrefix(v, "len(") {
			iv.intersect(bigZero, bigMaxI64)
		} else if ty, ok2 := r.varTypes[v]; ok2 {
			if tlo, thi, _, ok3 := intTypeBigBounds(ty); ok3 {
				iv.intersect(tlo, thi)
			}
		}
	}
	if depth < 4 {
		if at, isNIA := lookupNIAAtom(v); isNIA {
			llo, lhi, lli, lhiInf := r.lin(at.Left, depth+1)
			rlo, rhi, rli, rhiInf := r.lin(at.Right, depth+1)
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
	r.known[key] = iv
	return iv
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
	var linRes lin
	var hasLinRes bool
	switch op {
	case "+":
		// Combine linear forms first so cancellations like (x - 1) + 1 are exact!
		sum, okAdd := a.safeAdd(b)
		if okAdd {
			linRes, hasLinRes = sum, true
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
				linRes, hasLinRes = diff, true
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
	loOK := !rloInf && rlo.Cmp(tlo) >= 0
	hiOK := !rhiInf && rhi.Cmp(thi) <= 0
	if (!loOK || !hiOK) && hasLinRes {
		// Try exact big.Int single-fact linear shifts so boundary constants like MAX_I64+1 never overflow int64.
		tryShift := func(fL lin, sign int64) {
			if loOK && hiOK {
				return
			}
			// Combine variable coefficients using safeAdd64/safeSub64 and constant term in big.Int.
			comb := lin{c: map[string]int64{}, k: 0}
			for v, cf := range linRes.c {
				comb.c[v] = cf
			}
			for v, cf := range fL.c {
				var nv int64
				var okC bool
				if sign > 0 {
					nv, okC = safeAdd64(comb.c[v], cf)
				} else {
					nv, okC = safeSub64(comb.c[v], cf)
				}
				if !okC {
					return
				}
				if nv == 0 {
					delete(comb.c, v)
				} else {
					comb.c[v] = nv
				}
			}
			ck := big.NewInt(linRes.k)
			if sign > 0 {
				ck.Add(ck, big.NewInt(fL.k))
			} else {
				ck.Sub(ck, big.NewInt(fL.k))
			}
			slo, shi, sloInf, shiInf := bigLinRange(comb, bb, varTypes)
			if sign > 0 && !hiOK && !shiInf && new(big.Int).Add(shi, ck).Cmp(thi) <= 0 {
				hiOK = true
			}
			if sign < 0 && !loOK && !sloInf && new(big.Int).Add(slo, ck).Cmp(tlo) >= 0 {
				loOK = true
			}
		}
		for _, f := range facts {
			if f.op == ">=" || f.op == "==" {
				if sharesVar(linRes.c, f.L.c) {
					tryShift(f.L, 1)  // linRes <= linRes + f.L
					tryShift(f.L, -1) // linRes >= linRes - f.L
				}
			}
			if f.op == "==" && sharesVar(linRes.c, f.L.c) {
				if negF, okN := f.L.safeScale(-1); okN {
					tryShift(negF, 1)
					tryShift(negF, -1)
				}
			}
			if loOK && hiOK {
				break
			}
		}
	}
	if (!loOK || !hiOK) && hasLinRes {
		tbx := cloneBox(bx)
		for v, biv := range bb {
			iv := tbx.get(v)
			if !biv.loInf && biv.lo.IsInt64() {
				if iv.loInf || biv.lo.Int64() > iv.lo {
					iv.lo, iv.loInf = biv.lo.Int64(), false
				}
			}
			if !biv.hiInf && biv.hi.IsInt64() {
				if iv.hiInf || biv.hi.Int64() < iv.hi {
					iv.hi, iv.hiInf = biv.hi.Int64(), false
				}
			}
			tbx[v] = iv
		}
		if !loOK && tlo.IsInt64() {
			if d, ok := safeSubLin(linRes, linConst(tlo.Int64())); ok && provesRel(tbx, facts, cons{d, ">="}) {
				loOK = true
			}
		}
		if !hiOK && thi.IsInt64() {
			if d, ok := safeSubLin(linConst(thi.Int64()), linRes); ok && provesRel(tbx, facts, cons{d, ">="}) {
				hiOK = true
			}
		}
	}
	return loOK && hiOK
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
	if bPlus1, ok := b.safeAdd(linConst(1)); ok && provesRel(bx, facts, cons{bPlus1, "!="}) {
		return true
	}
	return false
}

type inferredRelUpper struct {
	varKey  string
	target  lin   // immutable entry linear expression for loop-invariant target
	minDiff int64 // target - var >= minDiff
}

type inferredLoopFacts struct {
	low  map[string]int64   // var >= c (strictly monotonically non-decreasing)
	high map[string]int64   // var <= c (strictly monotonically non-increasing)
	rel  []inferredRelUpper // target - var >= minDiff (monotonically non-increasing var, unmodified target)
}

// inferCountingLoopFacts soundly infers monotonic loop bounds for loops without explicit `invariant` clauses:
//   - lower bounds `v >= c` when `v` only executes checked `v = v + k` (k >= 0)
//   - upper bounds `v <= c` and symbolic `target - v >= minDiff` (e.g. `len(xs) - i >= 1`)
//     when `v` only executes checked `v = v - k` (k >= 0) and `target` is unmodified in the loop.
func (p *prover) inferCountingLoopFacts(s *WhileStmt, eff *effects) inferredLoopFacts {
	out := inferredLoopFacts{
		low:  map[string]int64{},
		high: map[string]int64{},
	}
	assigned := map[string]bool{}
	collectAssigned(s.Body, assigned)
	unsafeMut := map[string]bool{}
	collectUnsafeMutVars(s.Body, p.funcs, unsafeMut)
	collectUnsafeMutVars([]Stmt{&ExprStmt{Expr: s.Cond}}, p.funcs, unsafeMut)

	var envKeys []string
	for k := range p.env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)

	var names []string
	for name := range assigned {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		v := p.lookVar(name)
		if v == nil || v.shared || unsafeMut[name] || p.byRefCaptured[name] || p.unstable[v.key] {
			continue
		}
		l, ok := p.env[v.key]
		if !ok || !isIntType(v.ty.Name) {
			continue
		}
		isInc := onlyMonotonicInc(s.Body, name, v.ty.Name)
		isDec := !isInc && onlyMonotonicDec(s.Body, name, v.ty.Name)
		if !isInc && !isDec {
			continue
		}
		// Besides those monotonic updates, nothing in the loop may write it.
		others := p.effectsOf(func(es *effScan) {
			es.skip = name
			es.expr(s.Cond)
			es.stmts(s.Body)
		})
		if p.hits(others, v.key) {
			continue
		}
		if isInc {
			lo, _, loInf, _ := p.bx.rng(l)
			if !loInf {
				out.low[v.key] = lo
			}
			continue
		}
		// Monotonically decreasing checked counter: v = v - k (k >= 0).
		_, hi, _, hiInf := p.bx.rng(l)
		if !hiInf {
			out.high[v.key] = hi
		}
		// Also infer symbolic relational upper bounds `target - v >= minDiff` against
		// any loop-invariant local integer or sequence length `len(xs)` untouched by `eff`.
		for _, tk := range envKeys {
			if tk == v.key || p.unstable[tk] || p.hits(eff, tk) || strings.Contains(tk, "[") {
				continue
			}
			root := tk
			if strings.HasPrefix(root, "len(") && strings.HasSuffix(root, ")") {
				root = root[4 : len(root)-1]
			}
			if dot := strings.IndexByte(root, '.'); dot >= 0 {
				root = root[:dot]
			}
			tv := p.lookVar(root)
			if tv == nil || tv.shared || unsafeMut[root] || p.byRefCaptured[root] || p.unstable[tv.key] || p.hits(eff, tv.key) {
				continue
			}
			tl := p.env[tk]
			diff, ok := safeSubLin(tl, l)
			if !ok {
				continue
			}
			minDiff, _, loInf, _ := p.bx.rng(diff)
			if !loInf {
				out.rel = append(out.rel, inferredRelUpper{
					varKey:  v.key,
					target:  tl,
					minDiff: minDiff,
				})
			}
		}
	}
	return out
}

// onlyMonotonicDec reports whether every write to `v` in `stmts` is strictly checked `v = v - k`
// for a non-negative signed literal k of v's integer type ty (and no shadowing or MultiAssign).
func onlyMonotonicDec(stmts []Stmt, v, ty string) bool {
	sawDec := false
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
					if !ok || b.Op != "-" {
						return false
					}
					if id, ok := b.Left.(*IdentExpr); ok && id.Name == v {
						if lit, ok := b.Right.(*IntLitExpr); ok && !lit.Unsigned && lit.Val >= 0 && intLitFitsType(lit.Val, ty) {
							sawDec = true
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
			default:
				as := map[string]bool{}
				collectAssigned([]Stmt{st}, as)
				if as[v] {
					return false
				}
			}
		}
		return true
	}
	return walk(stmts) && sawDec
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
			default:
				as := map[string]bool{}
				collectAssigned([]Stmt{st}, as)
				if as[v] {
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
