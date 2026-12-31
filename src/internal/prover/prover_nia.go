package prover

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"sort"
	"sync"
)

// QF_NIA + Euclidean div/mod sound axiom engine for Aion's prover.
// Every derived fact is a theorem of integer arithmetic (Z), enabling static proofs of:
//   - 2D/3D/4D tensor & KV-cache stride bounds: r*cols + c < rows*cols
//   - Paged KV-cache slot bounds: block*page_size + off < num_blocks*page_size
//   - Tiling & GQA divisibility: n_q % n_kv == 0, (n_q / n_kv) * n_kv == n_q
//   - Euclidean bounds: 0 <= a % b < b, 0 <= a / b <= a (when a >= 0, b >= 1)

type niaAtom struct {
	Kind  string // "mul", "div", "mod"
	Left  lin
	Right lin
	Name  string
}

var (
	niaMu    sync.RWMutex
	niaTable = map[string]niaAtom{}
)

func cloneLin(l lin) lin {
	r := lin{c: make(map[string]int64, len(l.c)), k: l.k}
	for k, v := range l.c {
		r.c[k] = v
	}
	return r
}

// niaMaxName keeps a name from doubling with every product built on the one before.
const niaMaxName = 1024

// niaName is the text of the term, or a fingerprint of that text when it is long.
func niaName(kind, sa, sb string) string {
	name := kind + "(" + sa + "," + sb + ")"
	if kind == "mul" {
		name = "(" + sa + ")*(" + sb + ")"
	}
	if len(name) > niaMaxName {
		return fmt.Sprintf("%s#%x", kind, sha256.Sum256([]byte(name)))
	}
	return name
}

func registerNIAAtom(kind string, a, b lin) string {
	ca, cb := cloneLin(a), cloneLin(b)
	sa, sb := ca.String(), cb.String()
	if kind == "mul" && sa > sb {
		ca, cb = cb, ca
		sa, sb = sb, sa
	}
	name := niaName(kind, sa, sb)
	niaMu.Lock()
	if _, exists := niaTable[name]; !exists {
		niaTable[name] = niaAtom{Kind: kind, Left: ca, Right: cb, Name: name}
	}
	niaMu.Unlock()
	return name
}

func lookupNIAAtom(name string) (niaAtom, bool) {
	niaMu.RLock()
	at, ok := niaTable[name]
	niaMu.RUnlock()
	return at, ok
}

func isNIAAtom(name string) bool {
	_, ok := lookupNIAAtom(name)
	return ok
}

func linEqual(a, b lin) bool {
	if a.k != b.k || len(a.c) != len(b.c) {
		return false
	}
	for v, c := range a.c {
		if b.c[v] != c {
			return false
		}
	}
	return true
}

// collectNIAAtoms gathers all registered NIA atoms reachable from bx, facts, and target.
func collectNIAAtoms(bx box, facts []cons, target cons) []niaAtom {
	seen := map[string]bool{}
	var order []string
	var visitLin func(l lin)
	visitLin = func(l lin) {
		for v := range l.c {
			if seen[v] {
				continue
			}
			if at, ok := lookupNIAAtom(v); ok {
				seen[v] = true
				visitLin(at.Left)
				visitLin(at.Right)
				order = append(order, v)
			}
		}
	}
	for v := range bx {
		if !seen[v] {
			if at, ok := lookupNIAAtom(v); ok {
				seen[v] = true
				visitLin(at.Left)
				visitLin(at.Right)
				order = append(order, v)
			}
		}
	}
	for _, f := range facts {
		visitLin(f.L)
	}
	visitLin(target.L)
	out := make([]niaAtom, 0, len(order))
	for _, name := range order {
		if at, ok := lookupNIAAtom(name); ok {
			out = append(out, at)
		}
	}
	return out
}

func hasAnyNIA(bx box, facts []cons, target cons) bool {
	for v := range target.L.c {
		if isNIAAtom(v) {
			return true
		}
	}
	for _, f := range facts {
		for v := range f.L.c {
			if isNIAAtom(v) {
				return true
			}
		}
	}
	for v := range bx {
		if isNIAAtom(v) {
			return true
		}
	}
	return false
}

// augmentNIA derives sound linear integer consequences of nonlinear *, /, % atoms
// into a cloned (bx, facts) so provesRelCore can discharge QF_NIA obligations.
func augmentNIA(bx box, facts []cons, target cons) (box, []cons) {
	atoms := collectNIAAtoms(bx, facts, target)
	if len(atoms) == 0 {
		return bx, facts
	}
	nbx := cloneBox(bx)
	nfacts := cloneFacts(facts)
	seenFact := map[string]bool{}
	for _, f := range nfacts {
		seenFact[f.op+":"+f.L.String()] = true
	}
	addUnique := func(c cons) {
		key := c.op + ":" + c.L.String()
		if seenFact[key] {
			return
		}
		seenFact[key] = true
		learn(nbx, &nfacts, c)
	}

	// Track synthesized product atoms for div*divisor links too.
	extraMuls := []niaAtom{}
	mulSeen := map[string]bool{}
	for _, at := range atoms {
		if at.Kind == "mul" {
			mulSeen[at.Name] = true
		}
	}

	// notNeg proves L >= 0 and positive L >= 1, each with the reason.
	notNeg := func(L lin) (*reason, bool) { return proveCore(nbx, nfacts, cons{L, ">="}) }
	positive := func(L lin) (*reason, bool) {
		m1, ok := L.safeAdd(linConst(-1))
		if !ok {
			return nil, false
		}
		return notNeg(m1)
	}
	addSafe := func(L lin, ok bool, why *reason) {
		if ok {
			L.why = why
			addUnique(cons{L, ">="})
		}
	}
	addEqual := func(L lin, ok bool, why *reason) {
		if ok {
			L.why = why
			addUnique(cons{L, "=="})
		}
	}

	// stride: big - small is B*diff, so diff >= 1 gives small + B <= big, and diff >= 0 gives small <= big.
	stride := func(B lin, bNot *reason, small, big, diff lin) {
		gap, okG := safeSubLin(big, small)
		if why, ok := positive(diff); ok {
			if okG {
				l, okS := safeSubLin(gap, B)
				addSafe(l, okS, product(bNot, why))
			}
		} else if why, ok := notNeg(diff); ok {
			addSafe(gap, okG, product(bNot, why))
		}
	}
	// cancel goes the other way for B >= 1: B*diff >= 1 gives diff >= 1, and B*diff >= 0 gives diff >= 0.
	cancel := func(B lin, bPos *reason, small, big, diff lin) {
		gap, okG := safeSubLin(big, small)
		if !okG {
			return
		}
		if why, ok := positive(gap); ok {
			l, okD := diff.safeAdd(linConst(-1))
			addSafe(l, okD, withoutFactor(l, B, bPos, one(why)))
		} else if why, ok := notNeg(gap); ok {
			addSafe(diff, true, withoutFactor(diff, B, bPos, one(why), one(bPos)))
		}
	}

	for pass := 0; pass < 3; pass++ {
		prevLen := len(nfacts)
		// 1. Unary/interval axioms for mul, div, mod
		for _, at := range atoms {
			vAt := linVar(at.Name)
			switch at.Kind {
			case "mul":
				loA, hiA, loAInf, hiAInf := nbx.rng(at.Left)
				loB, hiB, loBInf, hiBInf := nbx.rng(at.Right)
				aNot, aNonNeg := notNeg(at.Left)
				bNot, bNonNeg := notNeg(at.Right)
				if aNonNeg && bNonNeg {
					aPos, aIsPos := positive(at.Left)
					bPos, bIsPos := positive(at.Right)
					aLow, aHigh := above(at.Left, loA, nbx.lowest(at.Left)...), below(at.Left, hiA, nbx.highest(at.Left)...)
					bLow, bHigh := above(at.Right, loB, nbx.lowest(at.Right)...), below(at.Right, hiB, nbx.highest(at.Right)...)
					addSafe(vAt, true, product(aNot, bNot))
					if !loAInf && !loBInf && loA > 0 && loB > 0 { // A >= 0 may come from a fact while loA < 0
						if p, ok := safeMul64(loA, loB); ok {
							if np, okN := safeMul64(p, -1); okN {
								l, okA := vAt.safeAdd(linConst(np))
								addSafe(l, okA, sum(l, one(product(aLow, bLow)), times(loA, bLow), times(loB, aLow)))
							}
						}
					}
					if !hiAInf && !hiBInf {
						if p, ok := safeMul64(hiA, hiB); ok {
							l, okS := safeSubLin(linConst(p), vAt)
							addSafe(l, okS, sum(l, one(product(aHigh, bNot)), times(hiA, bHigh)))
						}
					}
					if aIsPos && bIsPos {
						l, okA := vAt.safeAdd(linConst(-1))
						addSafe(l, okA, sum(l, one(product(aPos, bPos)), one(aPos), one(bPos)))
					}
					if bIsPos {
						// A >= 0, B >= 1 => A*B >= A
						l, okS := safeSubLin(vAt, at.Left)
						addSafe(l, okS, product(aNot, bPos))
						if !loBInf && loB > 1 {
							if negLoB, okN := safeMul64(loB, -1); okN {
								if sc, ok := at.Left.safeScale(negLoB); ok {
									l2, okA := vAt.safeAdd(sc)
									addSafe(l2, okA, product(aNot, bLow))
								}
							}
						}
					}
					if aIsPos {
						// A >= 1, B >= 0 => A*B >= B
						l, okS := safeSubLin(vAt, at.Right)
						addSafe(l, okS, product(aPos, bNot))
						if !loAInf && loA > 1 {
							if negLoA, okN := safeMul64(loA, -1); okN {
								if sc, ok := at.Right.safeScale(negLoA); ok {
									l2, okA := vAt.safeAdd(sc)
									addSafe(l2, okA, product(aLow, bNot))
								}
							}
						}
					}
					if !hiBInf && hiB >= 0 {
						// A >= 0, B <= hiB => A*B <= hiB*A
						if sc, ok := at.Left.safeScale(hiB); ok {
							l2, okS := safeSubLin(sc, vAt)
							addSafe(l2, okS, product(aNot, bHigh))
						}
					}
					if !hiAInf && hiA >= 0 {
						// B >= 0, A <= hiA => A*B <= hiA*B
						if sc, ok := at.Right.safeScale(hiA); ok {
							l2, okS := safeSubLin(sc, vAt)
							addSafe(l2, okS, product(aHigh, bNot))
						}
					}
				}
				// Constant-shift decomposition: if A == A0 + K and B == B, relate if A0*B exists
			case "mod":
				// Sound Euclidean bounds ONLY when A >= 0 and B >= 1.
				aNot, aNonNeg := notNeg(at.Left)
				bPos, bIsPos := positive(at.Right)
				if aNonNeg && bIsPos {
					q := divide(at.Left, at.Right, aNot, bPos)
					addSafe(vAt, true, q.rem)
					if bm1, ok1 := at.Right.safeAdd(linConst(-1)); ok1 {
						l, ok2 := safeSubLin(bm1, vAt)
						addSafe(l, ok2, q.under) // mod(A,B) <= B - 1
					}
					l2, ok3 := safeSubLin(at.Left, vAt)
					addSafe(l2, ok3, sum(l2, one(q.most), one(product(q.divisor(), q.quo)))) // mod(A,B) <= A
				}
			case "div":
				aNot, aNonNeg := notNeg(at.Left)
				bPos, bIsPos := positive(at.Right)
				if aNonNeg && bIsPos {
					q := divide(at.Left, at.Right, aNot, bPos)
					addSafe(vAt, true, q.quo) // div(A,B) >= 0
					l0, ok0 := safeSubLin(at.Left, vAt)
					addSafe(l0, ok0, sum(l0, one(q.most), one(q.rem), one(product(bPos, q.quo)))) // div(A,B) <= A
					if diffAB, okD := safeSubLin(at.Left, at.Right); okD {
						if more, ok := notNeg(diffAB); ok {
							l1, ok1 := vAt.safeAdd(linConst(-1))
							addSafe(l1, ok1, q.atLeast(asNum(linConst(1)), one(more))) // A >= B > 0 => A/B >= 1
						}
					}
					if at.Right.isConst() && at.Right.k > 0 {
						K := at.Right.k
						if kq, ok := vAt.safeScale(K); ok {
							// K * div(A,K) <= A <= K * div(A,K) + (K - 1)
							l1, ok1 := safeSubLin(at.Left, kq)
							addSafe(l1, ok1, sum(l1, one(q.most), one(q.rem)))
							if kqKm1, okK := kq.safeAdd(linConst(K - 1)); okK {
								l2, ok2 := safeSubLin(kqKm1, at.Left)
								addSafe(l2, ok2, sum(l2, one(q.less), one(q.under)))
							}
							// Link with mod(A,K) if present
							mName := niaName("mod", at.Left.String(), at.Right.String())
							if _, hasMod := lookupNIAAtom(mName); hasMod {
								if kqm, okM := kq.safeAdd(linVar(mName)); okM {
									l3, ok3 := safeSubLin(kqm, at.Left)
									addEqual(l3, ok3, equal(q.less, q.most))
								}
							}
						}
						loA, hiA, loAInf, hiAInf := nbx.rng(at.Left)
						if !loAInf && loA >= 0 {
							l1, ok1 := vAt.safeAdd(linConst(-(loA / K)))
							addSafe(l1, ok1, q.atLeast(asNum(linConst(loA/K)), nbx.lowest(at.Left)...))
						}
						if !hiAInf && hiA >= 0 {
							l2, ok2 := safeSubLin(linConst(hiA/K), vAt)
							addSafe(l2, ok2, q.atMost(asNum(linConst(hiA/K)), nbx.highest(at.Left)...))
						}
						// Scaled constant division theorem over Z:
						// If A = sum(c_i * x_i) + k0 >= 0 with every c_i > 0 and x_i >= 0, and K > 0:
						//   - Upper bound: m_i = ceil(c_i / K) = (c_i - 1)/K + 1 satisfies m_i * K >= c_i,
						//     so div(A, K) <= sum(m_i * x_i) + max(0, k0 / K).
						//     In particular, (amount * 25) / 10000 <= amount and (amount * 25 + 9999) / 10000 <= amount.
						//   - Lower bound (when k0 >= 0): floor(c_i / K) * K <= c_i,
						//     so div(A, K) >= sum((c_i / K) * x_i) + k0 / K.
						if len(at.Left.c) >= 1 {
							allPosNonNeg := true
							var rounded, dropped []share // what rounding every c_i up or down leaves
							for v, coeff := range at.Left.c {
								var why *reason
								if coeff > 0 {
									why, allPosNonNeg = notNeg(linVar(v))
								}
								if coeff <= 0 || !allPosNonNeg {
									allPosNonNeg = false
									break
								}
								rounded = append(rounded, times(K-1-(coeff-1)%K, why))
								dropped = append(dropped, times(coeff%K, why))
							}
							if allPosNonNeg {
								ub := lin{c: make(map[string]int64, len(at.Left.c))}
								for v, coeff := range at.Left.c {
									ub.c[v] = (coeff-1)/K + 1
								}
								if at.Left.k > 0 {
									ub.k = at.Left.k / K
								}
								lUb, okUb := safeSubLin(ub, vAt)
								addSafe(lUb, okUb, q.atMost(asNum(ub), rounded...))
								if at.Left.k >= 0 {
									lb := lin{c: map[string]int64{}, k: at.Left.k / K}
									hasVar := false
									for v, coeff := range at.Left.c {
										if mLo := coeff / K; mLo > 0 {
											lb.c[v] = mLo
											hasVar = true
										}
									}
									if hasVar {
										lLb, okLb := safeSubLin(vAt, lb)
										addSafe(lLb, okLb, q.atLeast(asNum(lb), dropped...))
									}
								}
							}
						}
						// Product-numerator constant division: div(A * B, K) with A >= 0, B >= 0, K > 0.
						// If B <= hiB (finite, >= 0), then A*B <= hiB*A, so div(A*B, K) <= ceil(hiB/K) * A.
						// Handles variable basis points like `(amt * bps) / 10000 <= amt` when `bps <= 1000`.
						if len(at.Left.c) == 1 && at.Left.k == 0 {
							for v, coeff := range at.Left.c {
								if coeff != 1 {
									continue
								}
								mulAt, okM := lookupNIAAtom(v)
								if !okM || mulAt.Kind != "mul" {
									continue
								}
								aNN, okA := notNeg(mulAt.Left)
								bNN, okB := notNeg(mulAt.Right)
								if !okA || !okB {
									continue
								}
								// One factor is at most hi, so the quotient is at most ceil(hi/K) times the other.
								atMost := func(other, small lin, otherNot *reason) {
									_, hi, _, hiInf := nbx.rng(small)
									if hiInf || hi < 0 {
										return
									}
									rest := product(otherNot, below(small, hi, nbx.highest(small)...))
									if hi == 0 {
										addEqual(vAt, true, equal(q.quo, q.atMost(asNum(linConst(0)), one(rest))))
									} else if sc, ok := other.safeScale((hi-1)/K + 1); ok {
										lSc, okSc := safeSubLin(sc, vAt)
										addSafe(lSc, okSc, q.atMost(asNum(sc), one(rest), times(K-1-(hi-1)%K, otherNot)))
									}
								}
								atMost(mulAt.Left, mulAt.Right, aNN)
								atMost(mulAt.Right, mulAt.Left, bNN)
							}
						}
					} else {
						// Non-constant divisor B >= 1: link via product atom P = div(A,B) * B
						pName := registerNIAAtom("mul", vAt, at.Right)
						pVar := linVar(pName)
						if !mulSeen[pName] {
							mulSeen[pName] = true
							if pat, ok := lookupNIAAtom(pName); ok {
								extraMuls = append(extraMuls, pat)
							}
						}
						// P <= A and P + B - 1 >= A
						lPa, okPa := safeSubLin(at.Left, pVar)
						addSafe(lPa, okPa, sum(lPa, one(q.most), one(q.rem)))
						if pb, ok1 := pVar.safeAdd(at.Right); ok1 {
							if pbm1, ok2 := pb.safeAdd(linConst(-1)); ok2 {
								l2, ok3 := safeSubLin(pbm1, at.Left)
								addSafe(l2, ok3, sum(l2, one(q.less), one(q.under)))
							}
						}
						mName := niaName("mod", at.Left.String(), at.Right.String())
						if _, hasMod := lookupNIAAtom(mName); hasMod {
							mVar := linVar(mName)
							// div(A,B)*B + mod(A,B) == A
							if pm, ok1 := pVar.safeAdd(mVar); ok1 {
								lEq, ok2 := safeSubLin(pm, at.Left)
								addEqual(lEq, ok2, equal(q.less, q.most))
							}
							// If mod(A,B) == 0 is known, assert P == A directly so equality propagation fires!
							if zero, ok := proveCore(nbx, nfacts, cons{mVar, "=="}); ok {
								lEq2, okEq2 := safeSubLin(pVar, at.Left)
								addEqual(lEq2, okEq2, equal(sum(lEq2, one(q.less), one(zero.other())), sumAs(minus(lEq2), big.NewInt(1), one(q.most), one(q.rem))))
							}
						}
					}
				}
			}
		}

		// 1b. Sound equality-chain substitution for NIA product atoms: if P == X and X - Y >= k, derive P - Y >= k.
		for _, f := range nfacts {
			if f.op != "==" || len(f.L.c) != 2 || f.L.k != 0 {
				continue
			}
			var posV, negV string
			for v, c := range f.L.c {
				if c == 1 {
					posV = v
				} else if c == -1 {
					negV = v
				}
			}
			if posV == "" || negV == "" {
				continue
			}
			// posV == negV: for any >= fact referencing negV (or posV) with coef +/-1, add substituted fact.
			if isNIAAtom(posV) || isNIAAtom(negV) {
				snap := len(nfacts)
				for k := 0; k < snap; k++ {
					g := nfacts[k]
					if g.op != ">=" || len(g.L.c) > 3 {
						continue
					}
					if cNeg, ok := g.L.c[negV]; ok && (cNeg == 1 || cNeg == -1) {
						sub := cloneLin(g.L)
						delete(sub.c, negV)
						if sc, okS := linVar(posV).safeScale(cNeg); okS {
							if res, okA := sub.safeAdd(sc); okA {
								addSafe(res, true, sum(res, one(g.L.why), one(either(cNeg > 0, f.L.why))))
							}
						}
					}
					if cPos, ok := g.L.c[posV]; ok && (cPos == 1 || cPos == -1) {
						sub := cloneLin(g.L)
						delete(sub.c, posV)
						if sc, okS := linVar(negV).safeScale(cPos); okS {
							if res, okA := sub.safeAdd(sc); okA {
								addSafe(res, true, sum(res, one(g.L.why), one(either(cPos < 0, f.L.why))))
							}
						}
					}
				}
			}
		}

		// 2. Pairwise common-factor stride & monotonicity axioms across all product atoms
		allMuls := make([]niaAtom, 0, len(atoms)+len(extraMuls))
		for _, at := range atoms {
			if at.Kind == "mul" {
				allMuls = append(allMuls, at)
			}
		}
		allMuls = append(allMuls, extraMuls...)
		for i := 0; i < len(allMuls); i++ {
			for j := i + 1; j < len(allMuls); j++ {
				m1, m2 := allMuls[i], allMuls[j]
				v1, v2 := linVar(m1.Name), linVar(m2.Name)
				// Check all 4 factor pairings to find a shared factor B.
				pairings := [][4]lin{
					{m1.Left, m2.Left, m1.Right, m2.Right},
					{m1.Left, m2.Right, m1.Right, m2.Left},
					{m1.Right, m2.Left, m1.Left, m2.Right},
					{m1.Right, m2.Right, m1.Left, m2.Left},
				}
				for _, pr := range pairings {
					f1, f2, a1, a2 := pr[0], pr[1], pr[2], pr[3]
					if !linEqual(f1, f2) {
						continue
					}
					B := f1
					bNot, bNonNeg := notNeg(B)
					if !bNonNeg {
						continue
					}
					diff21, ok21 := safeSubLin(a2, a1)
					diff12, ok12 := safeSubLin(a1, a2)
					// Exact constant difference: a2 - a1 == K => P2 - P1 == K * B
					if ok21 && diff21.isConst() {
						if kb, ok := B.safeScale(diff21.k); ok {
							if v21, okV := safeSubLin(v2, v1); okV {
								lEq, okEq := safeSubLin(v21, kb)
								addEqual(lEq, okEq, equal(sum(lEq), sumAs(minus(lEq), big.NewInt(1))))
							}
						}
						continue
					}
					// Stride bound: a2 - a1 >= 1 && B >= 0 => P2 - P1 - B >= 0 (i.e. P1 + B <= P2)
					bPos, bIsPos := positive(B)
					if ok21 {
						stride(B, bNot, v1, v2, diff21)
					}
					if ok12 {
						stride(B, bNot, v2, v1, diff12)
					}
					if bIsPos && ok21 {
						cancel(B, bPos, v1, v2, diff21)
					}
					if bIsPos && ok12 {
						cancel(B, bPos, v2, v1, diff12)
					}
				}
			}
		}

		// 3. Re-add newly synthesized mul atoms for next pass
		if len(extraMuls) > 0 {
			for _, em := range extraMuls {
				found := false
				for _, a := range atoms {
					if a.Name == em.Name {
						found = true
						break
					}
				}
				if !found {
					atoms = append(atoms, em)
				}
			}
		}
		if len(nfacts) == prevLen {
			break
		}
	}
	return nbx, nfacts
}

// evalLinVal evaluates a linear form at point pt, recursively computing any NIA atoms.
// Returns (val, true) or (0, false) on division/modulo by zero or overflow.
func evalLinVal(L lin, pt map[string]int64) (int64, bool) {
	return evalLinSeen(L, pt, nil)
}

// evalLinSeen works out each atom once: seen holds the values already known.
func evalLinSeen(L lin, pt, seen map[string]int64) (int64, bool) {
	acc := L.k
	for v, coef := range L.c {
		var val int64
		if known, ok := seen[v]; ok {
			val = known
		} else if at, ok := lookupNIAAtom(v); ok {
			if seen == nil {
				seen = map[string]int64{}
			}
			lv, ok1 := evalLinSeen(at.Left, pt, seen)
			if !ok1 {
				return 0, false // before the right side: a failed value is not in seen
			}
			rv, ok2 := evalLinSeen(at.Right, pt, seen)
			if !ok2 {
				return 0, false
			}
			switch at.Kind {
			case "mul":
				p, okm := safeMul64(lv, rv)
				if !okm {
					return 0, false
				}
				val = p
			case "div":
				if rv == 0 {
					return 0, false
				}
				val = lv / rv
			case "mod":
				if rv == 0 {
					return 0, false
				}
				val = lv % rv
			}
			seen[v] = val
		} else {
			val = pt[v]
		}
		term, okm := safeMul64(coef, val)
		if !okm {
			return 0, false
		}
		s, oka := safeAdd64(acc, term)
		if !oka {
			return 0, false
		}
		acc = s
	}
	return acc, true
}

// collectBaseVars collects all non-NIA base variables referenced by L (recursing into NIA atoms).
func collectBaseVars(L lin, out map[string]bool) {
	seen := map[string]bool{}
	var walk func(L lin)
	walk = func(L lin) {
		for v := range L.c {
			if at, ok := lookupNIAAtom(v); !ok {
				out[v] = true
			} else if !seen[v] {
				seen[v] = true
				walk(at.Left)
				walk(at.Right)
			}
		}
	}
	walk(L)
}

// smtMaxText bounds one z3 question: written out, nested products double at every level.
const smtMaxText = 4 << 20

// smtText writes terms as SMT-LIB2. Once tooLarge is set, what it wrote must not be used.
type smtText struct {
	size     int
	tooLarge bool
	atoms    map[string]string
}

func (w *smtText) add(s string) string {
	if w.size += len(s); w.size > smtMaxText {
		w.tooLarge = true
		return "0"
	}
	return s
}

// expandVar writes a variable, or the whole term when v names a product, division or remainder.
func (w *smtText) expandVar(v string) string {
	if w.tooLarge {
		return "0"
	}
	at, ok := lookupNIAAtom(v)
	if !ok {
		return smtIdent(v)
	}
	s, ok := w.atoms[v]
	if !ok {
		s = w.add(w.atomText(at))
		if w.atoms == nil {
			w.atoms = map[string]string{}
		}
		w.atoms[v] = s
	}
	return s
}

func (w *smtText) atomText(at niaAtom) string {
	l := w.lin(at.Left)
	r := w.lin(at.Right)
	switch at.Kind {
	case "mul":
		return fmt.Sprintf("(* %s %s)", l, r)
	case "div":
		// Aion / C11 `/` truncates toward zero (NOT SMT-LIB2 Euclidean `div`).
		return fmt.Sprintf("(ite (>= %s 0) (ite (> %s 0) (div %s %s) (- (div %s (- %s)))) (ite (> %s 0) (- (div (- %s) %s)) (div (- %s) (- %s))))",
			l, r, l, r, l, r, r, l, r, l, r)
	case "mod":
		// Aion / C11 `%` truncates toward zero (sign follows dividend, NOT Euclidean `mod`).
		return fmt.Sprintf("(ite (>= %s 0) (ite (> %s 0) (mod %s %s) (mod %s (- %s))) (ite (> %s 0) (- (mod (- %s) %s)) (- (mod (- %s) (- %s)))))",
			l, r, l, r, l, r, r, l, r, l, r)
	}
	return smtIdent(at.Name)
}

func (w *smtText) lin(L lin) string {
	keys := make([]string, 0, len(L.c))
	for v := range L.c {
		keys = append(keys, v)
	}
	sort.Strings(keys)
	var terms []string
	for _, v := range keys {
		a := L.c[v]
		sv := w.expandVar(v)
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
	return w.add("(+ " + joinSpace(terms) + ")")
}

func joinSpace(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	n := len(ss) - 1
	for _, s := range ss {
		n += len(s)
	}
	buf := make([]byte, 0, n)
	for i, s := range ss {
		if i > 0 {
			buf = append(buf, ' ')
		}
		buf = append(buf, s...)
	}
	return string(buf)
}
