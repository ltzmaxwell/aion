package main

import (
	"fmt"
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

func registerNIAAtom(kind string, a, b lin) string {
	ca, cb := cloneLin(a), cloneLin(b)
	var name string
	switch kind {
	case "mul":
		sa, sb := ca.String(), cb.String()
		if sa > sb {
			ca, cb = cb, ca
			sa, sb = sb, sa
		}
		name = "(" + sa + ")*(" + sb + ")"
	case "div":
		name = "div(" + ca.String() + "," + cb.String() + ")"
	case "mod":
		name = "mod(" + ca.String() + "," + cb.String() + ")"
	default:
		return ""
	}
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
		addFact(nbx, &nfacts, c)
	}

	// Track synthesized product atoms for div*divisor links too.
	extraMuls := []niaAtom{}
	mulSeen := map[string]bool{}
	for _, at := range atoms {
		if at.Kind == "mul" {
			mulSeen[at.Name] = true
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
				aNonNeg := (!loAInf && loA >= 0) || provesRelCore(nbx, nfacts, cons{at.Left, ">="})
				bNonNeg := (!loBInf && loB >= 0) || provesRelCore(nbx, nfacts, cons{at.Right, ">="})
				aPos := (!loAInf && loA >= 1) || provesRelCore(nbx, nfacts, cons{at.Left.add(linConst(-1)), ">="})
				bPos := (!loBInf && loB >= 1) || provesRelCore(nbx, nfacts, cons{at.Right.add(linConst(-1)), ">="})
				if aNonNeg && bNonNeg {
					addUnique(cons{vAt, ">="})
					if !loAInf && !loBInf {
						if p, ok := safeMul64(loA, loB); ok && p > 0 {
							addUnique(cons{vAt.add(linConst(-p)), ">="})
						}
					}
					if !hiAInf && !hiBInf {
						if p, ok := safeMul64(hiA, hiB); ok {
							addUnique(cons{linConst(p).add(vAt.scale(-1)), ">="})
						}
					}
					if aPos && bPos {
						addUnique(cons{vAt.add(linConst(-1)), ">="})
					}
					if bPos {
						// A >= 0, B >= 1 => A*B >= A
						addUnique(cons{vAt.add(at.Left.scale(-1)), ">="})
						if !loBInf && loB > 1 {
							if sc, ok := at.Left.safeScale(-loB); ok {
								addUnique(cons{vAt.add(sc), ">="})
							}
						}
					}
					if aPos {
						// A >= 1, B >= 0 => A*B >= B
						addUnique(cons{vAt.add(at.Right.scale(-1)), ">="})
						if !loAInf && loA > 1 {
							if sc, ok := at.Right.safeScale(-loA); ok {
								addUnique(cons{vAt.add(sc), ">="})
							}
						}
					}
					if !hiBInf && hiB >= 0 {
						// A >= 0, B <= hiB => A*B <= hiB*A
						if sc, ok := at.Left.safeScale(hiB); ok {
							addUnique(cons{sc.add(vAt.scale(-1)), ">="})
						}
					}
					if !hiAInf && hiA >= 0 {
						// B >= 0, A <= hiA => A*B <= hiA*B
						if sc, ok := at.Right.safeScale(hiA); ok {
							addUnique(cons{sc.add(vAt.scale(-1)), ">="})
						}
					}
				}
				// Constant-shift decomposition: if A == A0 + K and B == B, relate if A0*B exists
			case "mod":
				// Sound Euclidean bounds ONLY when A >= 0 and B >= 1.
				aNonNeg := provesRelCore(nbx, nfacts, cons{at.Left, ">="})
				bPos := provesRelCore(nbx, nfacts, cons{at.Right.add(linConst(-1)), ">="})
				if aNonNeg && bPos {
					addUnique(cons{vAt, ">="})
					addUnique(cons{at.Right.add(linConst(-1)).add(vAt.scale(-1)), ">="}) // mod(A,B) <= B - 1
					addUnique(cons{at.Left.add(vAt.scale(-1)), ">="})                    // mod(A,B) <= A
				}
			case "div":
				aNonNeg := provesRelCore(nbx, nfacts, cons{at.Left, ">="})
				bPos := provesRelCore(nbx, nfacts, cons{at.Right.add(linConst(-1)), ">="})
				if aNonNeg && bPos {
					addUnique(cons{vAt, ">="})                        // div(A,B) >= 0
					addUnique(cons{at.Left.add(vAt.scale(-1)), ">="}) // div(A,B) <= A
					if provesRelCore(nbx, nfacts, cons{at.Left.add(at.Right.scale(-1)), ">="}) {
						addUnique(cons{vAt.add(linConst(-1)), ">="}) // A >= B > 0 => A/B >= 1
					}
					if at.Right.isConst() && at.Right.k > 0 {
						K := at.Right.k
						if kq, ok := vAt.safeScale(K); ok {
							// K * div(A,K) <= A <= K * div(A,K) + (K - 1)
							addUnique(cons{at.Left.add(kq.scale(-1)), ">="})
							addUnique(cons{kq.add(linConst(K - 1)).add(at.Left.scale(-1)), ">="})
							// Link with mod(A,K) if present
							mName := "mod(" + at.Left.String() + "," + at.Right.String() + ")"
							if _, hasMod := lookupNIAAtom(mName); hasMod {
								addUnique(cons{kq.add(linVar(mName)).add(at.Left.scale(-1)), "=="})
							}
						}
						loA, hiA, loAInf, hiAInf := nbx.rng(at.Left)
						if !loAInf && loA >= 0 {
							addUnique(cons{vAt.add(linConst(-(loA / K))), ">="})
						}
						if !hiAInf && hiA >= 0 {
							addUnique(cons{linConst(hiA / K).add(vAt.scale(-1)), ">="})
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
							for v, coeff := range at.Left.c {
								if coeff <= 0 || !provesRelCore(nbx, nfacts, cons{linVar(v), ">="}) {
									allPosNonNeg = false
									break
								}
							}
							if allPosNonNeg {
								ub := lin{c: make(map[string]int64, len(at.Left.c))}
								for v, coeff := range at.Left.c {
									ub.c[v] = (coeff-1)/K + 1
								}
								if at.Left.k > 0 {
									ub.k = at.Left.k / K
								}
								addUnique(cons{ub.add(vAt.scale(-1)), ">="})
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
										addUnique(cons{vAt.add(lb.scale(-1)), ">="})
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
								aNN := provesRelCore(nbx, nfacts, cons{mulAt.Left, ">="})
								bNN := provesRelCore(nbx, nfacts, cons{mulAt.Right, ">="})
								if !aNN || !bNN {
									continue
								}
								_, hiML, _, hiMLInf := nbx.rng(mulAt.Left)
								_, hiMR, _, hiMRInf := nbx.rng(mulAt.Right)
								if !hiMRInf && hiMR >= 0 {
									if hiMR == 0 {
										addUnique(cons{vAt, "=="})
									} else if sc, ok := mulAt.Left.safeScale((hiMR-1)/K + 1); ok {
										addUnique(cons{sc.add(vAt.scale(-1)), ">="})
									}
								}
								if !hiMLInf && hiML >= 0 {
									if hiML == 0 {
										addUnique(cons{vAt, "=="})
									} else if sc, ok := mulAt.Right.safeScale((hiML-1)/K + 1); ok {
										addUnique(cons{sc.add(vAt.scale(-1)), ">="})
									}
								}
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
						addUnique(cons{at.Left.add(pVar.scale(-1)), ">="})
						addUnique(cons{pVar.add(at.Right).add(linConst(-1)).add(at.Left.scale(-1)), ">="})
						mName := "mod(" + at.Left.String() + "," + at.Right.String() + ")"
						if _, hasMod := lookupNIAAtom(mName); hasMod {
							mVar := linVar(mName)
							// div(A,B)*B + mod(A,B) == A
							addUnique(cons{pVar.add(mVar).add(at.Left.scale(-1)), "=="})
							// If mod(A,B) == 0 is known, assert P == A directly so equality propagation fires!
							if provesRelCore(nbx, nfacts, cons{mVar, "=="}) {
								addUnique(cons{pVar.add(at.Left.scale(-1)), "=="})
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
						sub = sub.add(linVar(posV).scale(cNeg))
						addUnique(cons{sub, ">="})
					}
					if cPos, ok := g.L.c[posV]; ok && (cPos == 1 || cPos == -1) {
						sub := cloneLin(g.L)
						delete(sub.c, posV)
						sub = sub.add(linVar(negV).scale(cPos))
						addUnique(cons{sub, ">="})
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
					bNonNeg := provesRelCore(nbx, nfacts, cons{B, ">="})
					if !bNonNeg {
						continue
					}
					diff21 := a2.add(a1.scale(-1))
					diff12 := a1.add(a2.scale(-1))
					// Exact constant difference: a2 - a1 == K => P2 - P1 == K * B
					if diff21.isConst() {
						if kb, ok := B.safeScale(diff21.k); ok {
							addUnique(cons{v2.add(v1.scale(-1)).add(kb.scale(-1)), "=="})
						}
						continue
					}
					// Stride bound: a2 - a1 >= 1 && B >= 0 => P2 - P1 - B >= 0 (i.e. P1 + B <= P2)
					if provesRelCore(nbx, nfacts, cons{diff21.add(linConst(-1)), ">="}) {
						addUnique(cons{v2.add(v1.scale(-1)).add(B.scale(-1)), ">="})
					} else if provesRelCore(nbx, nfacts, cons{diff21, ">="}) {
						addUnique(cons{v2.add(v1.scale(-1)), ">="})
					}
					if provesRelCore(nbx, nfacts, cons{diff12.add(linConst(-1)), ">="}) {
						addUnique(cons{v1.add(v2.scale(-1)).add(B.scale(-1)), ">="})
					} else if provesRelCore(nbx, nfacts, cons{diff12, ">="}) {
						addUnique(cons{v1.add(v2.scale(-1)), ">="})
					}
					// Positive common-factor cancellation: B >= 1 && P2 - P1 >= 1 => a2 - a1 >= 1
					if provesRelCore(nbx, nfacts, cons{B.add(linConst(-1)), ">="}) {
						if provesRelCore(nbx, nfacts, cons{v2.add(v1.scale(-1)).add(linConst(-1)), ">="}) {
							addUnique(cons{diff21.add(linConst(-1)), ">="})
						} else if provesRelCore(nbx, nfacts, cons{v2.add(v1.scale(-1)), ">="}) {
							addUnique(cons{diff21, ">="})
						}
						if provesRelCore(nbx, nfacts, cons{v1.add(v2.scale(-1)).add(linConst(-1)), ">="}) {
							addUnique(cons{diff12.add(linConst(-1)), ">="})
						} else if provesRelCore(nbx, nfacts, cons{v1.add(v2.scale(-1)), ">="}) {
							addUnique(cons{diff12, ">="})
						}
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
	acc := L.k
	for v, coef := range L.c {
		var val int64
		if at, ok := lookupNIAAtom(v); ok {
			lv, ok1 := evalLinVal(at.Left, pt)
			rv, ok2 := evalLinVal(at.Right, pt)
			if !ok1 || !ok2 {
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
	for v := range L.c {
		if at, ok := lookupNIAAtom(v); ok {
			collectBaseVars(at.Left, out)
			collectBaseVars(at.Right, out)
		} else {
			out[v] = true
		}
	}
}

// smtExpandAtom renders a variable name as SMT-LIB2, expanding any registered NIA atom recursively.
func smtExpandVar(v string) string {
	if at, ok := lookupNIAAtom(v); ok {
		l := smtLinExpanded(at.Left)
		r := smtLinExpanded(at.Right)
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
	}
	return smtIdent(v)
}

func smtLinExpanded(L lin) string {
	keys := make([]string, 0, len(L.c))
	for v := range L.c {
		keys = append(keys, v)
	}
	sort.Strings(keys)
	var terms []string
	for _, v := range keys {
		a := L.c[v]
		sv := smtExpandVar(v)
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
	return "(+ " + joinSpace(terms) + ")"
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
