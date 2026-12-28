package main

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// Phase 2: Adversarial differential fuzzer synthesizing R3, R4, and Phase-4 (CoW LICM / Ref) bug classes:
//   0:  Subexpression side effects mutating base slices (`xs[shrink(mut xs)]`, `xs[i] = shrink`, `push`)
//   1:  Variable shadowing across nested blocks
//   2:  Stack `ByRef` closures capturing RC values (`str`, `[]i64`) + loop-created closures
//   3:  CoW inside loops (`if i == k { snap = b }` for k in {first, mid, last, never} + n==0) — LICM killer
//   4:  `Ref[T]` + `with` / `with mut` projections, early `return`/`break`, and overlapping `with mut` trap
//   5:  Narrow integer casts (`i8`/`u8`/`i16`/`u16`/`i32`/`u32`/`u64`), `u64 > 2^63`, `wrap_sub`, `MIN % -1`, shifts >= 64
//   6:  Clamped subslices + map miss zero value + map CoW independence
//   7:  Struct invariants mutated through fields and `mut` parameters
//   8:  Loop with proven invariants + relational `ensures` (Oracle 4)
//   9:  `IdMap` CoW snapshot + distinct `Ref` keys
//   10: Facts killed indirectly (divisor zeroed via `mut` callee, slice shrunk in `if` branch)
//   11: Left-to-right eval order (`adv_add2(adv_next(mut c), adv_next(mut c))`, `x + adv_bump(mut x, 1)`)
//   12: Nested composition (closure + CoW slice + struct invariant + shadowing)
//   13: Relational `ensures` contract on clamping/stepping (Oracle 4 second contract class)
//
// Enforces 6 independent oracles + H3 non-vacuity telemetry:
//   1.  C (--proof-opt, -O2) vs C (--no-proof-opt, -O2) with trap-category comparison
//   2.  C (--proof-opt, -O2) vs C (--proof-opt, -O0)
//   2b. ASan + UBSan + AION_CHECK_LEAKS=1 on all non-trapping cases (no siglongjmp) + fresh-process trap check
//   3.  100% 3-way C vs `emit-gno` batch execution (zero silent cap!) with trap-category matching
//   4.  Runtime falsification of multiple relational `proven` contracts under BOTH --no-proof-opt and --proof-opt
//   5.  Independent Go-computed expected-value oracle for non-Gno & Gno templates (catches shared frontend bugs!)

const advGnoPreamble = `package main

type AdvRuled struct {
	lo i64
	hi i64
} invariant (r) r.lo <= r.hi

func adv_clamp(x i64, lo i64, hi i64) i64
	requires lo <= hi
	ensures result >= lo && result <= hi
{
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

func adv_shift_ruled(mut r AdvRuled, d i64) i64 {
	r.hi = wrap_add(r.hi, d)
	return r.hi - r.lo
}
`

const advDiffPreamble = `package main

type AdvBox struct {
	v  i64
	xs []i64
}

type AdvRuled struct {
	lo i64
	hi i64
} invariant (r) r.lo <= r.hi

func adv_shrink(mut xs []i64, ret i64) i64 {
	xs = make([]i64, 0)
	return ret
}

func adv_zero(mut x i64) i64 {
	x = 0
	return 1
}

func adv_next(mut c i64) i64 {
	c = wrap_add(c, 1)
	return c
}

func adv_add2(a i64, b i64) i64 {
	return wrap_add(wrap_mul(a, 10), b)
}

func adv_bump(mut x i64, d i64) i64
	requires x >= -1000 && x <= 1000 && d >= -100 && d <= 100
	ensures result == x
{
	x = x + d
	return x
}

func adv_clamp(x i64, lo i64, hi i64) i64
	requires lo <= hi
	ensures result >= lo && result <= hi
{
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

func adv_shift_ruled(mut r AdvRuled, d i64) i64 {
	r.hi = wrap_add(r.hi, d)
	return r.hi - r.lo
}

func adv_early_ref(mut r Ref[AdvBox], p i64) i64 {
	with mut b := r {
		b.v = wrap_add(b.v, p)
		if p < 0 {
			return b.v
		}
	}
	return 0
}
`

type advCase struct {
	templateID      int
	body            string
	gnoEligible     bool
	hasContract     bool
	contractEnsures string
	hasExpect       bool
	expectTrap      bool
	expectTrapKind  string
	expectVal       int64
}

func advTrapCategory(msg string) string {
	l := strings.ToLower(msg)
	switch {
	case strings.Contains(l, "invariant"):
		return "invariant"
	case strings.Contains(l, "requires") || strings.Contains(l, "ensures") || strings.Contains(l, "precondition") || strings.Contains(l, "postcondition"):
		return "contract"
	case strings.Contains(l, "exclusivity") || strings.Contains(l, "already borrowed"):
		return "borrow"
	case strings.Contains(l, "index") || strings.Contains(l, "bounds") || strings.Contains(l, "slice"):
		return "bounds"
	case strings.Contains(l, "overflow") || strings.Contains(l, "underflow"):
		return "overflow"
	case strings.Contains(l, "division") || strings.Contains(l, "divide") || strings.Contains(l, "modulo") || strings.Contains(l, "zero"):
		return "divzero"
	case strings.Contains(l, "shift count") || strings.Contains(l, "shift out"):
		return "shift"
	default:
		return "other"
	}
}

func clampI64(x, lo, hi int64) int64 {
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

func genAdversarialCase(rng *rand.Rand, idx int) advCase {
	const numTemplates = 14
	kind := idx % numTemplates
	p := int64((idx % 17) - 5) // deterministic driver input: -5..11
	k := int64(rng.Intn(7) - 2)
	n := int64(rng.Intn(6) + 1) // 1..6

	switch kind {
	case 0:
		// Subexpression mutating base slice during index read / write / push.
		sub := idx / numTemplates % 3
		if sub == 0 {
			r := int64(rng.Intn(3))
			return advCase{
				templateID: kind,
				body: fmt.Sprintf(`	var xs []i64 = make([]i64, %d)
	xs[0] = p
	return xs[adv_shrink(mut xs, %d)]
`, n+2, r),
				hasExpect:      true,
				expectTrap:     true, // xs is shrunk to len 0 before index!
				expectTrapKind: "bounds",
			}
		}
		if sub == 1 {
			r := int64(rng.Intn(3))
			return advCase{
				templateID: kind,
				body: fmt.Sprintf(`	var xs []i64 = make([]i64, %d)
	xs[%d] = adv_shrink(mut xs, p)
	return len(xs)
`, n+2, r),
				hasExpect:      true,
				expectTrap:     true, // RHS shrinks xs to 0 before write!
				expectTrapKind: "bounds",
			}
		}
		// push(xs, adv_shrink(mut xs, p)): xs becomes empty, then push appends 1 element (p) -> xs[0] == p, xs[1] traps!
		readIdx := int64(rng.Intn(2))
		c := advCase{
			templateID: kind,
			body: fmt.Sprintf(`	var xs []i64 = make([]i64, %d)
	_ = push(xs, adv_shrink(mut xs, p))
	return xs[%d]
`, n+3, readIdx),
			hasExpect: true,
		}
		if readIdx == 0 {
			c.expectVal = p
		} else {
			c.expectTrap = true
			c.expectTrapKind = "bounds"
		}
		return c

	case 1:
		// Variable shadowing across nested blocks with proven bounds.
		x := clampI64(p, 0, n-1)
		acc := int64(0)
		if x == 0 {
			acc = x
		}
		if p >= 0 {
			acc = acc + k
		}
		second := int64(0)
		if x == 0 {
			second = x
		}
		return advCase{
			templateID:  kind,
			gnoEligible: true,
			body: fmt.Sprintf(`	var x i64 = adv_clamp(p, 0, %d)
	var xs []i64 = make([]i64, %d)
	xs[0] = x
	var acc i64 = xs[x]
	if p >= 0 {
		var x i64 = %d
		acc = wrap_add(acc, x)
	}
	return wrap_add(acc, xs[x])
`, n-1, n, k),
			hasExpect: true,
			expectVal: acc + second,
		}

	case 2:
		// Stack ByRef closure capturing RC values (str + []i64) + loop-created closures.
		// Outer `s` and `xs` are reassigned after closure creation; closure must see original captured RC values!
		// byte('a') == 97.
		loops := int64(rng.Intn(3) + 1)
		exp := (97 + p) + 1 + loops*(98+p)
		return advCase{
			templateID: kind,
			body: fmt.Sprintf(`	var cnt i64 = 0
	var s str = str_concat("a", i64_to_str(p))
	var xs []i64 = make([]i64, %d)
	xs[0] = p
	f := func() i64 {
		cnt = cnt + 1
		return wrap_add(str_byte(s, 0), xs[0])
	}
	s = "z"
	xs = make([]i64, 1)
	xs[0] = -999
	var total i64 = wrap_add(f(), cnt)
	var i i64 = 0
	while i < %d {
		var ls str = str_concat("b", i64_to_str(i))
		var lxs []i64 = make([]i64, 2)
		lxs[0] = p
		g := func() i64 {
			return wrap_add(str_byte(ls, 0), lxs[0])
		}
		ls = "y"
		lxs = make([]i64, 1)
		lxs[0] = -777
		total = wrap_add(total, g())
		i = i + 1
	}
	return total
`, n+1, loops),
			hasExpect: true,
			expectVal: exp,
		}

	case 3:
		// CoW INSIDE LOOPS (Phase 4 LICM killer!):
		// Vary snapshot point k over first(0), mid(len/2), last(len-1), never(-1), and len==0.
		mode := (idx / numTemplates) % 5
		loopN := int64(4)
		snapAt := int64(-1)
		switch mode {
		case 0:
			snapAt = 0 // first iteration
		case 1:
			snapAt = 2 // middle iteration
		case 2:
			snapAt = 3 // last iteration
		case 3:
			snapAt = -1 // never snapped
		case 4:
			loopN = 0 // empty loop
			snapAt = 0
		}
		// Simulate exact spec semantics in Go:
		a := make([]int64, 4)
		for i := range a {
			a[i] = 10 + int64(i)
		}
		b := append([]int64(nil), a...)
		snap := make([]int64, 4)
		for i := int64(0); i < loopN; i++ {
			b[i] = p + i*10
			if i == snapAt {
				snap = append([]int64(nil), b...)
			}
		}
		exp := a[0]*1000 + snap[0]*100 + snap[3]*10 + b[3]
		return advCase{
			templateID:  kind,
			gnoEligible: true,
			body: fmt.Sprintf(`	var a []i64 = make([]i64, 4)
	a[0] = 10
	a[1] = 11
	a[2] = 12
	a[3] = 13
	var b []i64 = a
	var snap []i64 = make([]i64, 4)
	var i i64 = 0
	while i < %d {
		b[i] = wrap_add(p, wrap_mul(i, 10))
		if i == %d {
			snap = b
		}
		i = i + 1
	}
	return wrap_add(wrap_add(wrap_mul(a[0], 1000), wrap_mul(snap[0], 100)), wrap_add(wrap_mul(snap[3], 10), b[3]))
`, loopN, snapAt),
			hasExpect: true,
			expectVal: exp,
		}

	case 4:
		// Ref[AdvBox] + with / with mut + early return/break releasing borrow + overlapping borrow trap!
		sub := (idx / numTemplates) % 3
		if sub == 0 {
			// Early return inside `with mut` must release borrow so subsequent `with mut` succeeds.
			vAfterEarly := p + p
			vFinal := vAfterEarly + k
			return advCase{
				templateID: kind,
				body: fmt.Sprintf(`	var r Ref[AdvBox] = new(AdvBox{v: p, xs: make([]i64, %d)})
	_ = adv_early_ref(mut r, p)
	var out i64 = 0
	with mut b := r {
		b.v = wrap_add(b.v, %d)
		out = b.v
	}
	with ro := r {
		out = wrap_add(out, ro.v)
	}
	return out
`, n, k),
				hasExpect: true,
				expectVal: vFinal + vFinal,
			}
		}
		if sub == 1 {
			// Break inside loop's `with mut` must release borrow cleanly.
			return advCase{
				templateID: kind,
				body: fmt.Sprintf(`	var r Ref[AdvBox] = new(AdvBox{v: p, xs: make([]i64, %d)})
	var i i64 = 0
	while i < 3 {
		with mut b := r {
			b.v = wrap_add(b.v, 1)
			if i == 1 {
				break
			}
		}
		i = i + 1
	}
	var out i64 = 0
	with ro := r {
		out = ro.v
	}
	return out
`, n),
				hasExpect: true,
				expectVal: p + 2,
			}
		}
		// Overlapping `with mut` via aliased Ref `r2 := r`: MUST trap at runtime!
		return advCase{
			templateID: kind,
			body: `	var r Ref[AdvBox] = new(AdvBox{v: p, xs: make([]i64, 2)})
	var r2 Ref[AdvBox] = r
	var out i64 = 0
	with mut b := r {
		with mut b2 := r2 {
			b2.v = wrap_add(b2.v, 1)
			out = b2.v
		}
		out = wrap_add(out, b.v)
	}
	return out
`,
			hasExpect:      true,
			expectTrap:     true,
			expectTrapKind: "borrow",
		}

	case 5:
		// Narrow casts (i8/u8/i16/u16/i32/u32/u64) + u64 > 2^63 compare/div + wrap_sub + MIN % -1 + shift bounds!
		sub := (idx / numTemplates) % 2
		if sub == 0 {
			return advCase{
				templateID:  kind,
				gnoEligible: true,
				body: fmt.Sprintf(`	a := u64(p)
	b := u64(%d)
	w := wrap_sub(a, b)
	hi := u64(1) << u64(63)
	var cmp i64 = 0
	if hi > 0 { cmp = cmp + 1 }
	if hi > u64(100) { cmp = cmp + 2 }
	q := i64(hi / u64(2))
	n8 := i8(p)
	u8v := u8(p)
	n16 := i16(wrap_mul(p, 300))
	u32v := u32(p)
	var m i64 = 0
	if p == -1 {
		m = (-9223372036854775807 - 1) %% p
	} else if p != 0 {
		m = p %% %d
	}
	return wrap_add(wrap_add(wrap_add(w, cmp), wrap_add(q, i64(n8))), wrap_add(wrap_add(i64(u8v), i64(n16)), wrap_add(i64(u32v), m)))
`, rng.Intn(5)+1, rng.Intn(4)+1),
			}
		}
		// Shift >= 64 traps on both C and Gno!
		sh := int64(64)
		if p%2 == 0 {
			sh = 3
		}
		return advCase{
			templateID:  kind,
			gnoEligible: true,
			body: fmt.Sprintf(`	var x u64 = u64(wrap_add(p, 10))
	return i64(x << u64(%d))
`, sh),
			hasExpect:      sh >= 64,
			expectTrap:     sh >= 64,
			expectTrapKind: "shift",
		}

	case 6:
		// Clamped subslices + map miss zero value + map CoW copy!
		lo := k
		hi := n + 4
		slLen := n + 2
		if lo < 0 {
			lo = 0
		}
		if lo > slLen {
			lo = slLen
		}
		if hi < 0 {
			hi = 0
		}
		if hi > slLen {
			hi = slLen
		}
		subLen := int64(0)
		if hi > lo {
			subLen = hi - lo
		}
		return advCase{
			templateID:  kind,
			gnoEligible: true,
			body: fmt.Sprintf(`	var xs []i64 = make([]i64, %d)
	xs[0] = p
	sub := xs[%d:%d]
	var m Map[str, i64] = make(Map[str, i64])
	_ = map_set(m, "k", p)
	var m2 Map[str, i64] = m
	_ = map_set(m2, "k", wrap_add(p, 99))
	miss := map_get(m, "missing")
	hit := map_get(m, "k")
	hit2 := map_get(m2, "k")
	return wrap_add(wrap_add(len(sub), miss), wrap_add(hit, hit2))
`, n+2, k, n+4),
			hasExpect: true,
			expectVal: subLen + p + (p + 99),
		}

	case 7:
		// Struct invariant construction + field mutation + mutation via `mut` parameter!
		delta1 := int64(rng.Intn(3))     // 0..2
		delta2 := int64(rng.Intn(4) - 2) // -2..1 (may violate lo <= hi!)
		c := advCase{
			templateID:  kind,
			gnoEligible: true,
			body: fmt.Sprintf(`	var lo i64 = adv_clamp(p, -50, 50)
	var hi i64 = lo + %d
	var r AdvRuled = AdvRuled{lo: lo, hi: hi}
	return adv_shift_ruled(mut r, %d)
`, delta1, delta2),
			hasExpect: true,
		}
		if delta1+delta2 < 0 {
			c.expectTrap = true
			c.expectTrapKind = "invariant"
		} else {
			c.expectVal = delta1 + delta2
		}
		return c

	case 8:
		// Loop with proven invariants & bounds elision (Gno-eligible + Oracle 4 contract #1!).
		limit := clampI64(p, 0, n)
		return advCase{
			templateID:      kind,
			gnoEligible:     true,
			hasContract:     true,
			contractEnsures: fmt.Sprintf("result >= 0 && result <= %d", n*10),
			body: fmt.Sprintf(`	var limit i64 = adv_clamp(p, 0, %d)
	var xs []i64 = make([]i64, %d)
	var i i64 = 0
	var s i64 = 0
	while i < limit
		invariant i >= 0 && i <= limit
		invariant s >= 0 && s <= i * 10
	{
		xs[i] = 3
		s = s + 3
		i = i + 1
	}
	return s
`, n, n),
			hasExpect: true,
			expectVal: limit * 3,
		}

	case 9:
		// IdMap CoW snapshot + distinct Ref keys.
		v1 := int64(rng.Intn(10) + 1)
		v2 := int64(rng.Intn(10) + 20)
		return advCase{
			templateID: kind,
			body: fmt.Sprintf(`	var m IdMap = idmap_new()
	r1 := new(AdvBox{v: p, xs: make([]i64, 1)})
	r2 := new(AdvBox{v: p, xs: make([]i64, 1)})
	_ = idmap_put(m, r1, %d)
	var m2 IdMap = m
	_ = idmap_put(m2, r2, %d)
	v1, ok1 := idmap_get(m, r1)
	_, ok2 := idmap_get(m, r2)
	var ans i64 = v1
	if ok1 { ans = ans + 10 }
	if ok2 { ans = ans + 100 }
	return ans + idmap_len(m2)
`, v1, v2),
			hasExpect: true,
			expectVal: v1 + 10 + 2, // ok1=true (+10), ok2=false (+0), len(m2)=2
		}

	case 10:
		// Facts killed indirectly: divisor zeroed via mut param, or slice shrunk inside `if` branch!
		sub := (idx / numTemplates) % 2
		if sub == 0 {
			return advCase{
				templateID: kind,
				body: `	var d i64 = 7
	if d != 0 {
		_ = adv_zero(mut d)
		return p / d
	}
	return 0
`,
				hasExpect:      true,
				expectTrap:     true,
				expectTrapKind: "divzero",
			}
		}
		// Slice shrunk conditionally on `p >= 0`: must trap when p >= 0, succeed when p < 0!
		c := advCase{
			templateID: kind,
			body: `	var xs []i64 = make([]i64, 4)
	xs[2] = wrap_add(p, 42)
	if len(xs) > 2 {
		if p >= 0 {
			_ = adv_shrink(mut xs, 0)
		}
		return xs[2]
	}
	return 0
`,
			hasExpect: true,
		}
		if p >= 0 {
			c.expectTrap = true
			c.expectTrapKind = "bounds"
		} else {
			c.expectVal = p + 42
		}
		return c

	case 11:
		// Left-to-right eval order: `adv_add2(adv_next(mut c), adv_next(mut c))` + `x + adv_bump(mut x, 1)`!
		// Left-to-right: first arg c=1, second arg c=2 -> 1*10 + 2 = 12.
		// Then x = clamp(p, -100, 100): left operand evaluates x BEFORE adv_bump(mut x, 1) returns x+1 -> x + (x+1)!
		xc := clampI64(p, -100, 100)
		return advCase{
			templateID: kind,
			body: `	var c i64 = 0
	a := adv_add2(adv_next(mut c), adv_next(mut c))
	var x i64 = adv_clamp(p, -100, 100)
	b := x + adv_bump(mut x, 1)
	return wrap_add(a, b)
`,
			hasExpect: true,
			expectVal: 12 + xc + (xc + 1),
		}

	case 12:
		// Nested feature composition: Closure + CoW slice + Shadowing + Struct invariant!
		return advCase{
			templateID: kind,
			body: `	var a []i64 = make([]i64, 3)
	a[0] = adv_clamp(p, -50, 50)
	var b []i64 = a
	b[0] = b[0] + 5
	r := AdvRuled{lo: a[0], hi: b[0]}
	var acc i64 = r.hi - r.lo
	f := func() i64 {
		var r i64 = a[0]
		return wrap_add(r, b[0])
	}
	return wrap_add(acc, f())
`,
			hasExpect: true,
			expectVal: 5 + clampI64(p, -50, 50) + (clampI64(p, -50, 50) + 5),
		}

	default:
		// Template 13: Relational `ensures` contract (Oracle 4 second contract class!).
		lo := int64(rng.Intn(5) - 2)
		hi := lo + int64(rng.Intn(20)+5)
		return advCase{
			templateID:      kind,
			gnoEligible:     true,
			hasContract:     true,
			contractEnsures: fmt.Sprintf("result >= %d && result <= %d", lo, hi),
			body: fmt.Sprintf(`	var lo i64 = %d
	var hi i64 = %d
	var x i64 = adv_clamp(p, lo, hi)
	if x < hi {
		return x + 1
	}
	return x
`, lo, hi),
			hasExpect: true,
			expectVal: func() int64 {
				x := clampI64(p, lo, hi)
				if x < hi {
					return x + 1
				}
				return x
			}(),
		}
	}
}

// Custom driver using `volatile int i` (avoids UB on siglongjmp at -O2) AND capturing trap message!
const advDiffDriverHdr = `
#if defined(__linux__) && !defined(_GNU_SOURCE)
#define _GNU_SOURCE 1
#endif
#include <setjmp.h>
#include <signal.h>
#include <unistd.h>
static sigjmp_buf aion_diff_jmp;
static volatile sig_atomic_t aion_diff_active = 0;
static char aion_diff_trap_buf[128];
static void aion_diff_sig_handler(int sig) {
    if (aion_diff_active) {
        const char* m = (sig == SIGFPE) ? "division by zero" : "signal";
        size_t i = 0;
        for (; m[i] && i + 1 < sizeof(aion_diff_trap_buf); i++) aion_diff_trap_buf[i] = m[i];
        aion_diff_trap_buf[i] = '\0';
        siglongjmp(aion_diff_jmp, 128 + sig);
    }
    _exit(128 + sig);
}
`

const advDiffDriverMain = `
int main(int argc, char** argv) {
    if (argc == 3 && strcmp(argv[1], "--all") == 0) {
        int n = atoi(argv[2]);
        struct sigaction sa;
        memset(&sa, 0, sizeof(sa));
        sa.sa_handler = aion_diff_sig_handler;
        sigaction(SIGSEGV, &sa, NULL);
        sigaction(SIGBUS,  &sa, NULL);
        sigaction(SIGFPE,  &sa, NULL);
        sigaction(SIGILL,  &sa, NULL);
        sigaction(SIGABRT, &sa, NULL);
        for (volatile int i = 0; i < n; i++) {
            aion_trace_depth = 0;
            aion_call_depth = 0;
            aion_cur_arena = NULL;
            aion_drop_active = 0;
            aion_drop_len = 0;
            aion_diff_trap_buf[0] = '\0';
            aion_diff_active = 1;
            int trapped = sigsetjmp(aion_diff_jmp, 1);
            if (trapped == 0) {
                int64_t v = aion_fn_run_case((int64_t)i, 0LL);
                aion_diff_active = 0;
                printf("%d:OK:%lld\n", (int)i, (long long)v);
            } else {
                aion_diff_active = 0;
                aion_trace_depth = 0;
                aion_call_depth = 0;
                aion_cur_arena = NULL;
                aion_drop_active = 0;
                aion_drop_len = 0;
                printf("%d:TRAP:%d:%s\n", (int)i, trapped, aion_diff_trap_buf);
            }
        }
        fflush(stdout);
        return 0;
    }
    if (argc == 3 && strcmp(argv[1], "--one") == 0) {
        int id = atoi(argv[2]);
        int64_t v = aion_fn_run_case((int64_t)id, 0LL);
        printf("%d:OK:%lld\n", id, (long long)v);
        fflush(stdout);
        return 0;
    }
    return aion_diff_inner_main(argc, argv);
}
`

func compileAdvDiffC(cc, cPath, binPath, csrc, optLevel string, extraFlags ...string) error {
	if runtime.GOOS != "windows" {
		const failSig = "static void aion_fail(const char* msg) {"
		const mainSig = "int main(int argc, char** argv) {"
		if strings.Contains(csrc, failSig) && strings.Contains(csrc, mainSig) {
			csrc = advDiffDriverHdr + csrc
			csrc = strings.Replace(csrc, failSig, failSig+"\n    if (aion_diff_active) { snprintf(aion_diff_trap_buf, sizeof(aion_diff_trap_buf), \"%s\", msg ? msg : \"\"); aion_trace_depth = 0; aion_call_depth = 0; aion_cur_arena = NULL; aion_drop_active = 0; aion_drop_len = 0; siglongjmp(aion_diff_jmp, 1); }", 1)
			csrc = strings.Replace(csrc, mainSig, "static int aion_diff_inner_main(int argc, char** argv) {", 1) + advDiffDriverMain
		}
	}
	if err := os.WriteFile(cPath, []byte(csrc), 0o644); err != nil {
		return err
	}
	args := []string{optLevel, "-fno-inline", "-std=c11", "-ffp-contract=off"}
	args = append(args, extraFlags...)
	if strings.Contains(filepath.Base(cc), "clang") {
		args = append(args, "-Wno-parentheses-equality")
	}
	args = append(args, cPath, "-o", binPath)
	if runtime.GOOS != "darwin" {
		args = append(args, "-lm", "-lpthread")
	}
	cmd := exec.Command(cc, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("cc %s (%s): %v\n%s", cPath, optLevel, err, string(out))
	}
	_ = os.Remove(cPath)
	return nil
}

// Compile & run ALL Gno-eligible cases in ONE fast compiled Go batch binary (zero cap!).
func runGnoBatch(t *testing.T, td string, cases []advCase, indices []int) (map[int]string, int, error) {
	t.Helper()
	var sb strings.Builder
	sb.WriteString(advGnoPreamble)
	for _, idx := range indices {
		c := cases[idx]
		if c.hasContract {
			fmt.Fprintf(&sb, "\nfunc gcase_%d(p i64) i64\n\tensures %s\n{\n%s}\n", idx, c.contractEnsures, c.body)
		} else {
			fmt.Fprintf(&sb, "\nfunc gcase_%d(p i64) i64 {\n%s}\n", idx, c.body)
		}
	}
	f, d := parseFile("gno_batch.ao", sb.String())
	if d != nil {
		return nil, 0, fmt.Errorf("parse: %s", d.Message)
	}
	if rd := resolveConsts(f); rd != nil {
		return nil, 0, fmt.Errorf("consts: %s", rd.Message)
	}
	if cd := checkAndLower(f); cd != nil {
		return nil, 0, fmt.Errorf("check: %s", cd.Message)
	}
	gnoSrc, err := emitGno(f)
	if err != nil {
		return nil, 0, err
	}
	dir := filepath.Join(td, "gno_batch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, 0, err
	}
	goFile := filepath.Join(dir, "batch.go")
	if err := os.WriteFile(goFile, []byte(gnoSrc), 0o644); err != nil {
		return nil, 0, err
	}
	var drv strings.Builder
	drv.WriteString(`package main

import "fmt"

func runOne(id int, fn func() int64) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("%d:TRAP:%v\n", id, r)
		}
	}()
	v := fn()
	fmt.Printf("%d:OK:%d\n", id, v)
}

func main() {
`)
	for _, idx := range indices {
		pVal := (idx % 17) - 5
		fmt.Fprintf(&drv, "\trunOne(%d, func() int64 { return gcase_%d(%d) })\n", idx, idx, pVal)
	}
	drv.WriteString("}\n")
	drvFile := filepath.Join(dir, "driver.go")
	if err := os.WriteFile(drvFile, []byte(drv.String()), 0o644); err != nil {
		return nil, 0, err
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		goBin = "/usr/local/go/bin/go"
	}
	binPath := filepath.Join(dir, "gno_batch_bin")
	if out, berr := exec.Command(goBin, "build", "-o", binPath, goFile, drvFile).CombinedOutput(); berr != nil {
		return nil, 0, fmt.Errorf("go build gno batch: %v\n%s", berr, string(out))
	}
	out, rerr := exec.Command(binPath).CombinedOutput()
	if rerr != nil {
		return nil, 0, fmt.Errorf("gno batch run: %v\n%s", rerr, string(out))
	}
	res := make(map[int]string, len(indices))
	for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if ln == "" {
			continue
		}
		colon := strings.IndexByte(ln, ':')
		if colon < 0 {
			continue
		}
		id, err := strconv.Atoi(ln[:colon])
		if err != nil {
			continue
		}
		res[id] = ln[colon+1:]
	}
	return res, len(res), nil
}

func runSingleAoViaGno(t *testing.T, td, name, src string) (string, bool, error) {
	t.Helper()
	f, d := parseFile(name+".ao", src)
	if d != nil {
		return "", false, fmt.Errorf("parse: %s", d.Message)
	}
	if rd := resolveConsts(f); rd != nil {
		return "", false, fmt.Errorf("consts: %s", rd.Message)
	}
	if cd := checkAndLower(f); cd != nil {
		return "", false, fmt.Errorf("check: %s", cd.Message)
	}
	gnoSrc, err := emitGno(f)
	if err != nil {
		return "", false, err
	}
	return runRawGnoSource(td, name, gnoSrc)
}

func runRawGnoSource(td, name, gnoSrc string) (string, bool, error) {
	dir := filepath.Join(td, "gno_"+name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", false, err
	}
	goFile := filepath.Join(dir, "main.go")
	if err := os.WriteFile(goFile, []byte(gnoSrc), 0o644); err != nil {
		return "", false, err
	}
	driver := `package main

import (
	"fmt"
	"os"
)

func main() {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "TRAP:%v\n", r)
			os.Exit(1)
		}
	}()
	rc := adv_entry()
	fmt.Printf("OK:%d\n", rc)
}
`
	if err := os.WriteFile(filepath.Join(dir, "driver_main.go"), []byte(driver), 0o644); err != nil {
		return "", false, err
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		goBin = "/usr/local/go/bin/go"
	}
	cmd := exec.Command(goBin, "run", goFile, filepath.Join(dir, "driver_main.go"))
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		if strings.Contains(string(out), "TRAP:") {
			return strings.TrimSpace(string(out)), true, nil
		}
		return string(out), false, fmt.Errorf("go run failed: %v\n%s\n--- gno ---\n%s", runErr, string(out), gnoSrc)
	}
	return strings.TrimSpace(string(out)), false, nil
}

func parseAdvLine(line string) (id int, ok bool, valOrMsg string) {
	p1 := strings.IndexByte(line, ':')
	if p1 < 0 {
		return -1, false, line
	}
	id, _ = strconv.Atoi(line[:p1])
	rest := line[p1+1:]
	if strings.HasPrefix(rest, "OK:") {
		return id, true, strings.TrimPrefix(rest, "OK:")
	}
	if strings.HasPrefix(rest, "TRAP:") {
		return id, false, strings.TrimPrefix(rest, "TRAP:")
	}
	return id, false, rest
}

func TestAdversarialDiffFuzzerMultiOracle(t *testing.T) {
	nCases := 112 // 8 full rounds across 14 templates
	if testing.Short() {
		nCases = 84 // 6 full rounds across 14 templates
	}
	if v := os.Getenv("AION_ADV_CASES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			nCases = n
		}
	}

	cc, err := findCCompiler()
	if err != nil {
		t.Fatalf("findCCompiler: %v", err)
	}
	prevNoOpt := noProofOptFlag
	noProofOptFlag = false
	defer func() { noProofOptFlag = prevNoOpt }()

	td := t.TempDir()
	rng := rand.New(rand.NewSource(20261229))

	cases := make([]advCase, nCases)
	var gnoIndices []int
	var contractIndices []int
	for i := 0; i < nCases; i++ {
		cases[i] = genAdversarialCase(rng, i)
		if cases[i].gnoEligible {
			gnoIndices = append(gnoIndices, i)
		}
		if cases[i].hasContract {
			contractIndices = append(contractIndices, i)
		}
	}

	buildBatch := func(cs []advCase) string {
		var sb strings.Builder
		sb.WriteString(advDiffPreamble)
		for i, c := range cs {
			if c.hasContract {
				fmt.Fprintf(&sb, "\nfunc case_%d(p i64) i64\n\tensures %s\n{\n%s}\n", i, c.contractEnsures, c.body)
			} else {
				fmt.Fprintf(&sb, "\nfunc case_%d(p i64) i64 {\n%s}\n", i, c.body)
			}
		}
		sb.WriteString("\nfunc run_case(id i64, p_in i64) i64 {\n\tp := (id % 17) - 5 + p_in\n")
		for i := range cs {
			fmt.Fprintf(&sb, "\tif id == %d { return case_%d(p) }\n", i, i)
		}
		sb.WriteString("\treturn 0\n}\n\nfunc main() i64 {\n\tif args_len() >= 2 { _ = run_case(str_to_i64(args_get(1)), 0) }\n\treturn 0\n}\n")
		return sb.String()
	}

	aoPath := filepath.Join(td, "adv_batch.ao")
	if err := os.WriteFile(aoPath, []byte(buildBatch(cases)), 0o644); err != nil {
		t.Fatal(err)
	}

	cOpt, cNoOpt, stOpt, d1, d2, err := prepareDiffCSources(aoPath)
	if err != nil {
		t.Fatalf("prepareDiffCSources: %v", err)
	}
	if d1 != nil || d2 != nil {
		t.Fatalf("unexpected diagnostic on generated adversarial batch: d1=%+v d2=%+v", d1, d2)
	}

	binOptO2 := filepath.Join(td, "adv_opt_o2")
	binNoOptO2 := filepath.Join(td, "adv_noopt_o2")
	binOptO0 := filepath.Join(td, "adv_opt_o0")
	if err := compileAdvDiffC(cc, filepath.Join(td, "opt_o2.c"), binOptO2, cOpt, "-O2"); err != nil {
		t.Fatal(err)
	}
	if err := compileAdvDiffC(cc, filepath.Join(td, "noopt_o2.c"), binNoOptO2, cNoOpt, "-O2"); err != nil {
		t.Fatal(err)
	}
	if err := compileAdvDiffC(cc, filepath.Join(td, "opt_o0.c"), binOptO0, cOpt, "-O0"); err != nil {
		t.Fatal(err)
	}

	outOptO2, errOptO2, rcOptO2, err := runDiffAll(binOptO2, len(cases))
	if err != nil || rcOptO2 != 0 {
		t.Fatalf("opt -O2 run failed: rc=%d err=%v stdout=%q stderr=%q", rcOptO2, err, outOptO2, errOptO2)
	}
	outNoOptO2, errNoOptO2, rcNoOptO2, err := runDiffAll(binNoOptO2, len(cases))
	if err != nil || rcNoOptO2 != 0 {
		t.Fatalf("noopt -O2 run failed: rc=%d err=%v stdout=%q stderr=%q", rcNoOptO2, err, outNoOptO2, errNoOptO2)
	}
	outOptO0, errOptO0, rcOptO0, err := runDiffAll(binOptO0, len(cases))
	if err != nil || rcOptO0 != 0 {
		t.Fatalf("opt -O0 run failed: rc=%d err=%v stdout=%q stderr=%q", rcOptO0, err, outOptO0, errOptO0)
	}

	// Oracle 1: --proof-opt (-O2) vs --no-proof-opt (-O2)
	if outOptO2 != outNoOptO2 {
		t.Fatalf("ORACLE 1 FAILURE (--proof-opt vs --no-proof-opt diverged)!\nopt:\n%s\nnoopt:\n%s", outOptO2, outNoOptO2)
	}
	// Oracle 2: -O2 vs -O0
	if outOptO2 != outOptO0 {
		t.Fatalf("ORACLE 2 FAILURE (-O2 vs -O0 diverged)!\n-O2:\n%s\n-O0:\n%s", outOptO2, outOptO0)
	}

	cLines := strings.Split(strings.TrimSpace(outOptO2), "\n")
	if len(cLines) != len(cases) {
		t.Fatalf("expected %d output lines, got %d", len(cases), len(cLines))
	}

	// Oracle 5: Independent Go-computed expected-value oracle (catches bugs shared by both C builds!).
	traps := 0
	expectChecked := 0
	var nonTrapIndices []int
	var trapSampleIndices []int
	for i, ln := range cLines {
		_, isOK, payload := parseAdvLine(ln)
		if !isOK {
			traps++
			if len(trapSampleIndices) < 6 {
				trapSampleIndices = append(trapSampleIndices, i)
			}
		} else {
			nonTrapIndices = append(nonTrapIndices, i)
		}
		c := cases[i]
		if !c.hasExpect {
			continue
		}
		expectChecked++
		if c.expectTrap {
			if isOK {
				t.Fatalf("ORACLE 5 FAILURE (expected trap, got OK:%s) on case %d (tmpl %d)\nBody:\n%s",
					payload, i, c.templateID, c.body)
			}
			gotCat := advTrapCategory(payload)
			if c.expectTrapKind != "" && gotCat != c.expectTrapKind {
				t.Fatalf("ORACLE 5 FAILURE (trap kind mismatch: want %q, got %q from %q) on case %d (tmpl %d)\nBody:\n%s",
					c.expectTrapKind, gotCat, payload, i, c.templateID, c.body)
			}
		} else {
			if !isOK {
				t.Fatalf("ORACLE 5 FAILURE (expected OK:%d, got TRAP:%s) on case %d (tmpl %d)\nBody:\n%s",
					c.expectVal, payload, i, c.templateID, c.body)
			}
			if payload != strconv.FormatInt(c.expectVal, 10) {
				t.Fatalf("ORACLE 5 FAILURE (expected OK:%d, got OK:%s) on case %d (tmpl %d)\nBody:\n%s",
					c.expectVal, payload, i, c.templateID, c.body)
			}
		}
	}

	// Oracle 2b: ASan + UBSan + AION_CHECK_LEAKS=1 on ALL non-trapping cases (no siglongjmp!),
	// plus fresh-process verification on a sample of trapping cases (real trap path, no siglongjmp!).
	var sanMain strings.Builder
	sanMain.WriteString(advDiffPreamble)
	for _, idx := range nonTrapIndices {
		c := cases[idx]
		if c.hasContract {
			fmt.Fprintf(&sanMain, "\nfunc case_%d(p i64) i64\n\tensures %s\n{\n%s}\n", idx, c.contractEnsures, c.body)
		} else {
			fmt.Fprintf(&sanMain, "\nfunc case_%d(p i64) i64 {\n%s}\n", idx, c.body)
		}
	}
	sanMain.WriteString("\nfunc main() i64 {\n\tvar acc i64 = 0\n")
	for _, idx := range nonTrapIndices {
		pVal := (idx % 17) - 5
		fmt.Fprintf(&sanMain, "\tacc = wrap_add(acc, case_%d(%d))\n", idx, pVal)
	}
	sanMain.WriteString("\tprint_i64(acc)\n\treturn 0\n}\n")
	if outSan, serr := compileAndRunR4(t, sanMain.String(), true); serr != nil {
		t.Fatalf("ORACLE 2b FAILURE (ASan+UBSan+leak check on %d non-trapping cases): %v\n%s",
			len(nonTrapIndices), serr, outSan)
	}
	// Fresh-process verification of trapping cases via `--one <id>` (real aion_fail exit path, no siglongjmp).
	for _, idx := range trapSampleIndices {
		cmd := exec.Command(binOptO2, "--one", strconv.Itoa(idx))
		out, rerr := cmd.CombinedOutput()
		if rerr == nil {
			t.Fatalf("ORACLE 2b FAILURE: fresh-process case %d unexpectedly succeeded: %s", idx, string(out))
		}
	}

	// Oracle 3: 100% 3-way C vs emit-gno batch (ZERO silent cap!), comparing both values AND trap categories!
	gnoRes, gnoRan, gErr := runGnoBatch(t, td, cases, gnoIndices)
	if gErr != nil {
		t.Fatalf("ORACLE 3 (emit-gno batch) failed: %v", gErr)
	}
	gnoSkipped := len(gnoIndices) - gnoRan
	for _, idx := range gnoIndices {
		gOut, ok := gnoRes[idx]
		if !ok {
			t.Fatalf("ORACLE 3 missing output for case %d", idx)
		}
		_, cOK, cPayload := parseAdvLine(cLines[idx])
		gOK := strings.HasPrefix(gOut, "OK:")
		if cOK != gOK {
			t.Fatalf("ORACLE 3 FAILURE (C vs emit-gno trap mismatch) on case %d (tmpl %d): C=%q Gno=%q\nBody:\n%s",
				idx, cases[idx].templateID, cLines[idx], gOut, cases[idx].body)
		}
		if cOK {
			want := strings.TrimPrefix(gOut, "OK:")
			if cPayload != want {
				t.Fatalf("ORACLE 3 FAILURE (C vs emit-gno value mismatch) on case %d (tmpl %d): C=%q Gno=%q\nBody:\n%s",
					idx, cases[idx].templateID, cLines[idx], gOut, cases[idx].body)
			}
		} else {
			cCat := advTrapCategory(cPayload)
			gCat := advTrapCategory(strings.TrimPrefix(gOut, "TRAP:"))
			if cCat != gCat {
				t.Fatalf("ORACLE 3 FAILURE (C vs emit-gno trap CATEGORY mismatch: C=%q(%s) vs Gno=%q(%s)) on case %d\nBody:\n%s",
					cCat, cPayload, gCat, gOut, idx, cases[idx].body)
			}
		}
	}

	// Oracle 4: Proven contract boundary falsification across MULTIPLE relational contract shapes,
	// tested under BOTH --no-proof-opt (active runtime ensures check!) and --proof-opt, with non-triviality check!
	provenChecked := 0
	boundaryInputs := []int64{-9223372036854775808, -128, -1, 0, 1, 2, 127, 255, 9223372036854775807}
	for _, idx := range contractIndices {
		c := cases[idx]
		src := advDiffPreamble + fmt.Sprintf("\nfunc target(p i64) i64\n\tensures %s\n{\n%s}\nfunc main() i64 {\n", c.contractEnsures, c.body)
		for _, bv := range boundaryInputs {
			if bv == -9223372036854775808 {
				src += "\tprint_str(str_concat(i64_to_str(target(-9223372036854775807 - 1)), \"\\n\"))\n"
			} else {
				src += fmt.Sprintf("\tprint_str(str_concat(i64_to_str(target(%d)), \"\\n\"))\n", bv)
			}
		}
		src += "\treturn 0\n}\n"
		f, d := parseFile("proven_check.ao", src)
		if d != nil || checkAndLower(f) != nil {
			t.Fatalf("proven case %d setup failed", idx)
		}
		obs, pd := proveFile(f)
		if pd != nil {
			t.Fatalf("proven case %d prove: %v", idx, pd)
		}
		allProven := false
		for _, o := range obs {
			if o.Fn == "target" && o.Kind == "ensures" && o.Status == "proven" {
				allProven = true
			}
		}
		if !allProven {
			t.Fatalf("expected target in case %d (tmpl %d) to have proven ensures (%s)", idx, c.templateID, c.contractEnsures)
		}
		noProofOptFlag = true
		outNoOpt, rerr := compileAndRunR4(t, src, false)
		noProofOptFlag = false
		if rerr != nil {
			t.Fatalf("ORACLE 4 FAILURE (--no-proof-opt): proven ensures trapped in case %d: %v\n%s", idx, rerr, outNoOpt)
		}
		outOpt, rerr := compileAndRunR4(t, src, false)
		if rerr != nil {
			t.Fatalf("ORACLE 4 FAILURE (--proof-opt): proven ensures trapped in case %d: %v\n%s", idx, rerr, outOpt)
		}
		if outNoOpt != outOpt {
			t.Fatalf("ORACLE 4 FAILURE: opt vs noopt diverged on proven contract case %d:\nnoopt=%q\nopt=%q", idx, outNoOpt, outOpt)
		}
		// Non-triviality check: must produce at least 2 distinct outputs across boundary inputs.
		distinct := map[string]bool{}
		for _, ln := range strings.Split(strings.TrimSpace(outNoOpt), "\n") {
			distinct[strings.TrimSpace(ln)] = true
		}
		if len(distinct) < 2 {
			t.Fatalf("ORACLE 4 non-vacuity failure: case %d produced only %d distinct outputs (%v)", idx, len(distinct), distinct)
		}
		provenChecked++
	}

	// Non-vacuity telemetry thresholds (H3).
	if len(cases) < 80 {
		t.Fatalf("non-vacuity failure: accepted=%d < 80", len(cases))
	}
	if stOpt.TotalElided() < 20 {
		t.Fatalf("non-vacuity failure: elided_checks=%d < 20", stOpt.TotalElided())
	}
	if gnoSkipped != 0 || gnoRan < 30 {
		t.Fatalf("non-vacuity failure: gno_ran=%d gno_skipped=%d (expected 0 skipped, >=30 ran)", gnoRan, gnoSkipped)
	}
	if provenChecked < 10 {
		t.Fatalf("non-vacuity failure: proven_checked=%d < 10", provenChecked)
	}
	minTraps := 15
	if testing.Short() {
		minTraps = 10
	}
	if traps < minTraps {
		t.Fatalf("non-vacuity failure: traps=%d < %d", traps, minTraps)
	}
	if expectChecked < 70 {
		t.Fatalf("non-vacuity failure: expect_checked=%d < 70", expectChecked)
	}
	t.Logf("Adversarial multi-oracle fuzzer PASS: accepted=%d traps=%d expect_checked=%d san_cases=%d elided=%d [b=%d o=%d d=%d inv=%d] gno_ran=%d gno_skipped=%d proven_checked=%d",
		len(cases), traps, expectChecked, len(nonTrapIndices), stOpt.TotalElided(), stOpt.BoundsElided, stOpt.OverflowElided, stOpt.DivModElided, stOpt.InvariantsElided,
		gnoRan, gnoSkipped, provenChecked)
}

// Oracle 5b (H2): Hand-written spec-expected oracle for stops.md §6 non-stop behaviors
// verified independently against SPEC.md across C (--proof-opt), C (--no-proof-opt), and emit-gno.
func TestSpecSection6NonStopHandWrittenOracle(t *testing.T) {
	src := `package main
func adv_entry() i64 {
	var ok i64 = 1
	// 1. Narrowing integer cast wraps modulo 2^W
	if i64(u8(257)) != 1 { ok = 0 }
	if i64(i8(128)) != -128 { ok = 0 }
	if i64(u16(65537)) != 1 { ok = 0 }
	// 2. float -> int gives 0 for NaN and out-of-range values
	var zf f64 = f64(0.0)
	var onef f64 = f64(1.0)
	if i64(zf / zf) != 0 { ok = 0 }
	if i64(onef / zf) != 0 { ok = 0 }
	// 3. MIN % -1 == 0 (no trap)
	min64 := -9223372036854775807 - 1
	if (min64 % -1) != 0 { ok = 0 }
	// 4. wrap_sub on u64 returns i64 (-1 < 0)
	if !(wrap_sub(u64(0), u64(1)) < 0) { ok = 0 }
	// 5. Subslice clamps out-of-range indices
	xs := make([]i64, 3)
	if len(xs[-5:99]) != 3 { ok = 0 }
	if len(xs[5:2]) != 0 { ok = 0 }
	// 6. Map miss returns zero value
	m := make(Map[str, i64])
	if map_get(m, "absent") != 0 { ok = 0 }
	// 7. CoW independence
	var a []i64 = make([]i64, 2)
	a[0] = 11
	var b []i64 = a
	b[0] = 99
	if a[0] != 11 || b[0] != 99 { ok = 0 }
	return ok
}
func main() i64 {
	print_i64(adv_entry())
	return 0
}
`
	prevNoOpt := noProofOptFlag
	defer func() { noProofOptFlag = prevNoOpt }()

	noProofOptFlag = false
	outOpt, err := compileAndRunR4(t, src, true)
	if err != nil || strings.TrimSpace(outOpt) != "1" {
		t.Fatalf("SPEC §6 oracle failed under C --proof-opt: err=%v out=%q", err, outOpt)
	}
	noProofOptFlag = true
	outNoOpt, err := compileAndRunR4(t, src, false)
	if err != nil || strings.TrimSpace(outNoOpt) != "1" {
		t.Fatalf("SPEC §6 oracle failed under C --no-proof-opt: err=%v out=%q", err, outNoOpt)
	}
	noProofOptFlag = false

	gnoSrcOnly := src[:strings.Index(src, "\nfunc main() i64 {")] + "\n"
	gOut, gTrapped, gErr := runSingleAoViaGno(t, t.TempDir(), "spec_s6", gnoSrcOnly)
	if gErr != nil || gTrapped || gOut != "OK:1" {
		t.Fatalf("SPEC §6 oracle failed under emit-gno: err=%v trapped=%v out=%q", gErr, gTrapped, gOut)
	}
}

// Real End-to-End H3 Mutation Self-Test (Claude Gate C2b requirement):
// Actually compiles and EXECUTES mutated C/Gno binaries through our real oracles and REQUIRES
// each oracle to detect a runtime divergence (not mere string inspection!).
func TestAdversarialOracleMutationSelfTest(t *testing.T) {
	cc, err := findCCompiler()
	if err != nil {
		t.Fatalf("findCCompiler: %v", err)
	}
	td := t.TempDir()

	compileAndRunRawC := func(name, csrc string) (string, error) {
		cPath := filepath.Join(td, name+".c")
		binPath := filepath.Join(td, name)
		if err := os.WriteFile(cPath, []byte(csrc), 0o644); err != nil {
			return "", err
		}
		args := []string{"-O2", "-std=c11", "-ffp-contract=off", cPath, "-o", binPath}
		if runtime.GOOS != "darwin" {
			args = append(args, "-lm", "-lpthread")
		}
		if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("compile %s: %v\n%s", name, err, string(out))
		}
		out, rerr := exec.Command(binPath).CombinedOutput()
		return strings.TrimSpace(string(out)), rerr
	}

	// Mutant 1: Bogus bounds elision (`xs[shrink(mut xs)]` with elisionProven forced).
	// Clean (--no-proof-opt) traps with `index out of bounds`; mutated skips the check and diverges!
	srcOOB := `package main
func shrink(mut xs []i64) i64 {
	xs = make([]i64, 0)
	return 0
}
func main() i64 {
	var xs []i64 = make([]i64, 4)
	xs[0] = 77
	v := xs[shrink(mut xs)]
	print_i64(v)
	return 0
}
`
	f1, _ := parseFile("mut1.ao", srcOOB)
	_ = checkAndLower(f1)
	_, _ = proveFile(f1)
	cleanC1, err := genC(f1)
	if err != nil {
		t.Fatal(err)
	}
	outClean1, errClean1 := compileAndRunRawC("mut1_clean", cleanC1)
	if errClean1 == nil || !strings.Contains(strings.ToLower(outClean1), "out of bounds") {
		t.Fatalf("Mutant 1 baseline must trap out-of-bounds, got err=%v out=%q", errClean1, outClean1)
	}
	for _, im := range f1.Meaning.Indexes {
		if im.Check != nil {
			im.Check.State = elisionProven
		}
	}
	mutC1, err := genC(f1)
	if err != nil {
		t.Fatal(err)
	}
	outMut1, errMut1 := compileAndRunRawC("mut1_bug", mutC1)
	if errMut1 != nil && strings.Contains(strings.ToLower(outMut1), "out of bounds") {
		t.Fatalf("Mutant 1 self-test FAILED: bogus bounds elision still produced clean bounds trap!")
	}

	// Mutant 2a: Dropped CoW call on aliased slice write (`b := a; b[0] = 9; print(a[0])`).
	// Clean outputs "1"; mutated C outputs "9" -> real runtime divergence!
	srcCoW := `package main
func main() i64 {
	var a []i64 = make([]i64, 3)
	a[0] = 1
	var b []i64 = a
	b[0] = 9
	print_i64(a[0])
	return 0
}
`
	f2a, _ := parseFile("mut2a.ao", srcCoW)
	_ = checkAndLower(f2a)
	_, _ = proveFile(f2a)
	cleanC2a, _ := genC(f2a)
	outClean2a, errClean2a := compileAndRunRawC("mut2a_clean", cleanC2a)
	if errClean2a != nil || outClean2a != "1" {
		t.Fatalf("Mutant 2a baseline expected '1', got err=%v out=%q", errClean2a, outClean2a)
	}
	// Strip CoW inside aion_main (keep runtime definition intact).
	mainIdx := strings.Index(cleanC2a, "static int64_t aion_main(")
	if mainIdx < 0 {
		t.Fatal("aion_main not found")
	}
	if !strings.Contains(cleanC2a[mainIdx:], "AionSliceI64_cow(&v_b)") {
		t.Fatalf("Mutant 2a expected AionSliceI64_cow(&v_b) in aion_main")
	}
	mutC2a := cleanC2a[:mainIdx] + strings.ReplaceAll(cleanC2a[mainIdx:], "AionSliceI64_cow(&v_b)", "v_b")
	outMut2a, errMut2a := compileAndRunRawC("mut2a_bug", mutC2a)
	if errMut2a != nil || outMut2a == outClean2a {
		t.Fatalf("Mutant 2a self-test FAILED: dropped CoW did not diverge (clean=%q mut=%q err=%v)", outClean2a, outMut2a, errMut2a)
	}

	// Mutant 2b: UNSOUND CoW LICM HOIST!
	// Loop takes `snap = b` on i==1, then mutates `b[2] = 20` on i==2.
	// Clean prints snap[2] == 0; hoisting CoW above the `while` corrupts `snap[2]` to 20!
	srcLICM := `package main
func main() i64 {
	var b []i64 = make([]i64, 4)
	var snap []i64 = make([]i64, 4)
	var i i64 = 0
	while i < 4 {
		b[i] = i * 10
		if i == 1 {
			snap = b
		}
		i = i + 1
	}
	print_i64(snap[2])
	return 0
}
`
	f2b, _ := parseFile("mut2b.ao", srcLICM)
	_ = checkAndLower(f2b)
	_, _ = proveFile(f2b)
	cleanC2b, _ := genC(f2b)
	outClean2b, errClean2b := compileAndRunRawC("mut2b_clean", cleanC2b)
	if errClean2b != nil || outClean2b != "0" {
		t.Fatalf("Mutant 2b baseline expected '0', got err=%v out=%q", errClean2b, outClean2b)
	}
	mIdx2b := strings.Index(cleanC2b, "static int64_t aion_main(")
	body2b := cleanC2b[mIdx2b:]
	// Simulate an unsound LICM pass that hoists `AionSliceI64_cow(&v_b)` before `while (`!
	if !strings.Contains(body2b, "AionSliceI64_cow(&v_b)") || !strings.Contains(body2b, "while (") {
		t.Fatalf("Mutant 2b unexpected C structure")
	}
	hoistedBody := strings.ReplaceAll(body2b, "AionSliceI64_cow(&v_b)", "v_b")
	hoistedBody = strings.Replace(hoistedBody, "while (", "(void)AionSliceI64_cow(&v_b);\n    while (", 1)
	outMut2b, errMut2b := compileAndRunRawC("mut2b_bug", cleanC2b[:mIdx2b]+hoistedBody)
	if errMut2b != nil || outMut2b == outClean2b {
		t.Fatalf("Mutant 2b self-test FAILED: unsound CoW hoist did not diverge (clean=%q mut=%q err=%v)", outClean2b, outMut2b, errMut2b)
	}

	// Mutant 3: Bogus divmod elision (`if d != 0 { zero(mut d); return 10 / d }`).
	srcDiv := `package main
func z(mut d i64) i64 {
	d = 0
	return 0
}
func main() i64 {
	var d i64 = 5
	if d != 0 {
		_ = z(mut d)
		print_i64(10 / d)
	}
	return 0
}
`
	f3, d3 := parseFile("mut3.ao", srcDiv)
	if d3 != nil {
		t.Fatalf("Mutant 3 parse: %v", d3)
	}
	if cd3 := checkAndLower(f3); cd3 != nil {
		t.Fatalf("Mutant 3 check: %v", cd3)
	}
	_, _ = proveFile(f3)
	cleanC3, _ := genC(f3)
	outClean3, errClean3 := compileAndRunRawC("mut3_clean", cleanC3)
	if errClean3 == nil || !strings.Contains(strings.ToLower(outClean3), "division by zero") {
		t.Fatalf("Mutant 3 baseline must trap division by zero, got err=%v out=%q", errClean3, outClean3)
	}
	for _, am := range f3.Meaning.Arith {
		for _, chk := range am.Checks {
			chk.State = elisionProven
		}
	}
	mutC3, _ := genC(f3)
	outMut3, errMut3 := compileAndRunRawC("mut3_bug", mutC3)
	if errMut3 != nil && strings.Contains(strings.ToLower(outMut3), "division by zero") {
		t.Fatalf("Mutant 3 self-test FAILED: bogus divmod elision still produced Aion division-by-zero trap!")
	}

	// Mutant 4: Broken emit-gno `wrap_sub(u64, u64)` returning unsigned instead of signed i64.
	srcGno := `package main
func adv_entry() i64 {
	if wrap_sub(u64(0), u64(1)) < 0 { return 1 }
	return 0
}
`
	fg, _ := parseFile("mut4.ao", srcGno)
	_ = checkAndLower(fg)
	gnoClean, err := emitGno(fg)
	if err != nil {
		t.Fatal(err)
	}
	gOutClean, gTrapClean, gErrClean := runRawGnoSource(td, "mut4_clean", gnoClean)
	if gErrClean != nil || gTrapClean || gOutClean != "OK:1" {
		t.Fatalf("Mutant 4 baseline expected OK:1, got err=%v trap=%v out=%q", gErrClean, gTrapClean, gOutClean)
	}
	// Inject bug: make `int64(uint64(...) - uint64(...))` compare `>= 0` by turning result into `0`.
	gnoMut := strings.Replace(gnoClean, "int64(", "0 * int64(", 1)
	gOutMut, _, gErrMut := runRawGnoSource(td, "mut4_bug", gnoMut)
	if gErrMut != nil || gOutMut == gOutClean {
		t.Fatalf("Mutant 4 self-test FAILED: mutated Gno output did not diverge (clean=%q mut=%q err=%v)", gOutClean, gOutMut, gErrMut)
	}
	t.Logf("Mutation self-test PASS: all 5 real runtime mutants caught (oob=%q/%v, cow=%q!=%q, licm=%q!=%q, div=%q/%v, gno=%q!=%q)",
		outMut1, errMut1 != nil, outMut2a, outClean2a, outMut2b, outClean2b, outMut3, errMut3 != nil, gOutMut, gOutClean)
}

// Hostile parser, checker, prover, C-codegen & emit-gno crash/hang/determinism fuzzer.
func FuzzAdversarialParserChecker(f *testing.F) {
	seeds := []string{
		strings.Repeat("(", 200) + "1" + strings.Repeat(")", 200),
		"package main\nfunc f(x i64) i64 { " + strings.Repeat("if true { ", 60) + "return x" + strings.Repeat(" }", 60) + " }",
		"package main\ntype A struct { b B }\ntype B struct { a A }\nfunc main() i64 { return 0 }",
		"package main\nconst X = Y + 1\nconst Y = X + 1\nfunc main() i64 { return X }",
		"package main\nfunc f() i64 { var a i64 = 1; with mut b := a { defer b = 2 }; return a }",
		"package main\nfunc f(mut r Ref[Box]) i64 { g := func() i64 { r.x = 1; return r.x }; return g() }",
		"package main\ntype R struct { lo i64\n hi i64 } invariant (r) r.lo <= r.hi\nfunc main() i64 { r := R{lo: 1, hi: 2}; return r.hi - r.lo }",
		"package main\nfunc main() i64 { a := make([]i64, 3); b := a; b[0] = 9; return a[0] }",
		"package main\nfunc main() i64 { return wrap_sub(u64(0), u64(1)) }",
		"package main\nfunc main() i64 { m := make(Map[str, i64]); _ = map_set(m, \"k\", 1); return map_get(m, \"k\") }",
		"package main\nfunc main() i64 { xs := make([]i64, 4); i := 0; while i < 4 invariant i >= 0 && i <= 4 { xs[i] = i; i = i + 1 }; return xs[3] }",
		"package main\nfunc s(mut xs []i64) i64 { xs = make([]i64, 0); return 0 }\nfunc main() i64 { xs := make([]i64, 3); return xs[s(mut xs)] }",
		"package main\nfunc main() i64 { return (-9223372036854775807 - 1) % -1 }",
		"package main\nfunc main() i64 { s := str_concat(\"a\", \"b\"); f := func() i64 { return str_byte(s, 0) }; s = \"z\"; return f() }",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 32768 {
			return
		}
		parsed, d := parseFile("fuzz.ao", src)
		if d != nil || parsed == nil {
			return
		}
		if rd := resolveConsts(parsed); rd != nil {
			return
		}
		if cd := checkAndLower(parsed); cd != nil {
			return
		}
		_, _ = proveFile(parsed)
		c1, err1 := genC(parsed)
		if err1 == nil {
			c2, err2 := genC(parsed)
			if err2 != nil || c1 != c2 {
				t.Fatalf("non-deterministic genC on accepted fuzz input")
			}
		}
		_, _ = emitGno(parsed)
	})
}
