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
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const diffBatchPreamble = `package main

type Box struct {
	a     i64
	b     u8
	items []i64
}

func mk_slice(k i64) []i64 {
	if k < 0 {
		return make([]i64, 0)
	}
	return make([]i64, k)
}

func mk_box(a i64, b u8, n i64) Box {
	return Box{a: a, b: b, items: mk_slice(n)}
}

func mut_shrink(mut xs []i64) i64
	ensures result == len(xs)
{
	xs = make([]i64, 1)
	return len(xs)
}

func mut_grow(mut xs []i64) i64
	ensures result == len(xs)
{
	push(mut xs, 7)
	push(mut xs, 9)
	return len(xs)
}

func mut_bump_i64(mut k i64, delta i64) i64
	ensures result == k
{
	k = k + delta
	return k
}

func mut_bump_box(mut bx Box, delta i64) i64
	ensures result == bx.a
{
	bx.a = bx.a + delta
	bx.items = make([]i64, 1)
	return bx.a
}

func mut_bump_box_branch(mut bx Box, fl i64) i64 {
	if fl > 0 {
		bx.a = bx.a + 100
		return 1
	}
	bx.a = bx.a + 2
	return 0
}

func safe_nonneg(v i64) i64
	requires v >= -1000 && v <= 1000
	ensures  result >= 0 && result <= 1000
{
	if v < 0 {
		return 0
	}
	return v
}

func sum_slice_inv(xs []i64) i64
	ensures result >= 0
{
	var s i64 = 0
	var i i64 = 0
	n := len(xs)
	for i < n
		invariant i >= 0 && i <= n && s >= 0
	{
		v := xs[i]
		if v > 0 && s < 1000000 {
			s = s + 1
		}
		i = i + 1
	}
	return s
}

`

// buildDiffBatchSource assembles a standalone Aion batch from the given case bodies,
// using 2-level dispatch (groups of 64) so C compilers never hit deep if/else nesting.
func buildDiffBatchSource(fnBodies []string) string {
	var sb strings.Builder
	sb.WriteString(diffBatchPreamble)
	for i, body := range fnBodies {
		fmt.Fprintf(&sb, "func case_%d(p i64) i64 {\n%s}\n\n", i, body)
	}
	const grpSize = 64
	nGrps := (len(fnBodies) + grpSize - 1) / grpSize
	for g := 0; g < nGrps; g++ {
		lo := g * grpSize
		hi := lo + grpSize
		if hi > len(fnBodies) {
			hi = len(fnBodies)
		}
		fmt.Fprintf(&sb, "func run_grp_%d(idx i64, p i64) i64 {\n\tswitch idx {\n", g)
		for i := lo; i < hi; i++ {
			fmt.Fprintf(&sb, "\tcase %d:\n\t\treturn case_%d(p)\n", i, i)
		}
		sb.WriteString("\t}\n\treturn 0\n}\n\n")
	}
	sb.WriteString("func run_case(idx i64, p i64) i64 {\n\tswitch idx / 64 {\n")
	for g := 0; g < nGrps; g++ {
		fmt.Fprintf(&sb, "\tcase %d:\n\t\treturn run_grp_%d(idx, p)\n", g, g)
	}
	sb.WriteString("\t}\n\treturn 0\n}\n\n")
	sb.WriteString(`func main() i64 {
	if args_len() < 2 {
		return 2
	}
	var idx i64 = str_to_i64(args_get(1))
	var end i64 = idx + 1
	if args_len() >= 3 {
		end = str_to_i64(args_get(2))
	}
	for idx < end {
		p := idx - idx
		v := run_case(idx, p)
		print_i64(idx)
		print_str(":")
		print_i64(v)
		print_str("\n")
		_ = flush_stdout()
		idx = idx + 1
	}
	return 0
}
`)
	return useEverything(sb.String())
}

// genDiffBodies generates `nFuncs` randomly synthesized Aion function bodies
// exercising slices, structs, fixed-width ints (i64/u8/u64), mut calls (with
// caller write-back assertions on mut_bump_i64), if/else joins, loops, with mut,
// shadowing, and callee contracts.
func genDiffBodies(seed int64, nFuncs int) []string {
	rng := rand.New(rand.NewSource(seed))
	fnBodies := make([]string, nFuncs)
	i64Vals := []string{"0", "1", "2", "3", "4", "5", "-1", "10", "100", "9223372036854775807", "(-9223372036854775807 - 1)"}
	smallVals := []string{"0", "1", "2", "3", "4", "5", "-1", "7", "20"}
	u8Vals := []string{"u8(0)", "u8(1)", "u8(10)", "u8(200)", "u8(254)", "u8(255)"}
	i8Vals := []string{"i8(-128)", "i8(-1)", "i8(0)", "i8(1)", "i8(64)", "i8(127)"}
	u64Vals := []string{"u64(0)", "u64(1)", "u64(3)", "u64(5)"}

	pick := func(xs []string) string { return xs[rng.Intn(len(xs))] }

	for idx := 0; idx < nFuncs; idx++ {
		var fb strings.Builder
		fmt.Fprintf(&fb, "\tvar x i64 = %s\n", pick(smallVals))
		fmt.Fprintf(&fb, "\tvar y i64 = p + %s\n", pick(smallVals))
		fmt.Fprintf(&fb, "\tvar u u8 = %s\n", pick(u8Vals))
		fmt.Fprintf(&fb, "\tvar s8 i8 = %s\n", pick(i8Vals))
		fmt.Fprintf(&fb, "\tvar w u64 = %s\n", pick(u64Vals))
		fmt.Fprintf(&fb, "\tvar xs []i64 = mk_slice(%d)\n", rng.Intn(7))
		fmt.Fprintf(&fb, "\tvar bx Box = mk_box(%d, %s, %d)\n", rng.Intn(5), pick(u8Vals), 1+rng.Intn(5))
		fmt.Fprintf(&fb, "\tn := len(xs)\n")
		fmt.Fprintf(&fb, "\tbn := len(bx.items)\n")

		nStmts := 2 + rng.Intn(4)
		for s := 0; s < nStmts; s++ {
			switch rng.Intn(20) {
			case 0: // slice reassignment via call
				fmt.Fprintf(&fb, "\txs = mk_slice(%d)\n", rng.Intn(5))
			case 1: // struct field slice reassignment
				fmt.Fprintf(&fb, "\tbx.items = make([]i64, %d)\n", rng.Intn(4))
			case 2: // mut slice call (shrink or grow)
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\tx = mut_shrink(mut xs)\n")
				} else {
					fmt.Fprintf(&fb, "\tx = mut_grow(mut xs)\n")
				}
			case 3: // mut field / local / slice-element call with R2.2 caller write-back assertion
				switch rng.Intn(4) {
				case 0:
					fmt.Fprintf(&fb, "\t_ = mut_shrink(mut bx.items)\n")
				case 1:
					mv := fmt.Sprintf("mb_%d", s)
					fmt.Fprintf(&fb, "\t%s := mut_bump_i64(mut bx.a, %s)\n\tassert(bx.a == %s)\n", mv, pick(smallVals), mv)
				case 2:
					mv := fmt.Sprintf("mb_%d", s)
					fmt.Fprintf(&fb, "\t%s := mut_bump_i64(mut x, %s)\n\tassert(x == %s)\n", mv, pick(smallVals), mv)
				case 3:
					mv := fmt.Sprintf("mb_%d", s)
					fmt.Fprintf(&fb, "\tif len(xs) > 0 {\n\t\t%s := mut_bump_i64(mut xs[0], %s)\n\t\tassert(xs[0] == %s)\n\t}\n", mv, pick(smallVals), mv)
				}
			case 4: // mut struct call
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\tx = mut_bump_box(mut bx, %s)\n", pick(smallVals))
				} else {
					fmt.Fprintf(&fb, "\t_ = mut_bump_box_branch(mut bx, %d)\n", rng.Intn(3)-1)
				}
			case 5: // whole struct reassign
				fmt.Fprintf(&fb, "\tbx = mk_box(%s, %s, %d)\n", pick(smallVals), pick(u8Vals), rng.Intn(4))
			case 6: // with mut (whole or field)
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\twith mut mb := bx {\n\t\tmb.a = %s\n\t}\n", pick(smallVals))
				} else {
					fmt.Fprintf(&fb, "\twith mut mi := bx.items {\n\t\tpush(mut mi, 1)\n\t}\n")
				}
			case 7: // if/else with shadowed var or mutation
				fmt.Fprintf(&fb, "\tif x >= 0 {\n")
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\t\tvar bx Box = mk_box(1, u8(1), 4)\n\t\tx = bx.a\n")
				} else {
					fmt.Fprintf(&fb, "\t\t_ = mut_bump_box_branch(mut bx, 1)\n")
				}
				fmt.Fprintf(&fb, "\t}\n")
			case 8: // bounded loop with mut call or assign
				lv := fmt.Sprintf("li_%d", s)
				fmt.Fprintf(&fb, "\tvar %s i64 = 0\n\tfor %s < 2 {\n", lv, lv)
				switch rng.Intn(3) {
				case 0:
					fmt.Fprintf(&fb, "\t\t_ = mut_bump_box_branch(mut bx, %s)\n", lv)
				case 1:
					fmt.Fprintf(&fb, "\t\tx = x + %s\n", pick(smallVals))
				case 2:
					fmt.Fprintf(&fb, "\t\txs = mk_slice(1)\n")
				}
				fmt.Fprintf(&fb, "\t\t%s = %s + 1\n\t}\n", lv, lv)
			case 9: // u8 arithmetic with literal or u8
				op := []string{"+", "-", "*"}[rng.Intn(3)]
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\tu = u %s %d\n", op, 1+rng.Intn(60))
				} else {
					fmt.Fprintf(&fb, "\tu = u %s %s\n", op, pick(u8Vals))
				}
			case 10: // u64 arithmetic
				op := []string{"+", "-"}[rng.Intn(2)]
				fmt.Fprintf(&fb, "\tw = w %s %s\n", op, pick(u64Vals))
			case 11: // checked i64 arithmetic (potential overflow or dynamic div/mod)
				op := []string{"+", "-", "*", "/", "%"}[rng.Intn(5)]
				if op == "/" || op == "%" {
					fmt.Fprintf(&fb, "\ty = %s %s (p + bx.a - %d)\n", pick(i64Vals), op, rng.Intn(4))
				} else {
					fmt.Fprintf(&fb, "\ty = %s %s %s\n", pick(i64Vals), op, pick(smallVals))
				}
			case 12: // append / push
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\txs = append(xs, 11)\n")
				} else {
					fmt.Fprintf(&fb, "\tpush(mut xs, 13)\n")
				}
			case 13: // guarded bounds read/write
				fmt.Fprintf(&fb, "\tif n > 1 && bn > 1 {\n\t\tx = xs[n - 1] + bx.items[bn - 1]\n\t}\n")
			case 14: // counting loop with invariant + proven/unproven slice access & proven div
				lv := fmt.Sprintf("ci_%d", s)
				fmt.Fprintf(&fb, "\tvar %s i64 = 0\n\tfor %s < len(xs)\n\t\tinvariant %s >= 0 && %s <= len(xs)\n\t{\n", lv, lv, lv, lv)
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\t\tx = xs[%s] + (%s + 10) / (%s + 1)\n", lv, lv, lv)
				} else {
					fmt.Fprintf(&fb, "\t\txs[%s] = %s + 1\n", lv, lv)
				}
				fmt.Fprintf(&fb, "\t\t%s = %s + 1\n\t}\n", lv, lv)
			case 15: // region block with shadowing + outer mutation
				fmt.Fprintf(&fb, "\tregion r_%d {\n", s)
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\t\tvar xs []i64 = mk_slice(5)\n\t\tx = len(xs)\n")
				} else {
					fmt.Fprintf(&fb, "\t\txs = mk_slice(%d)\n\t\ty = y + 1\n", rng.Intn(4))
				}
				fmt.Fprintf(&fb, "\t}\n")
			case 16: // i8 checked arithmetic, negation, and widening/narrowing casts
				switch rng.Intn(4) {
				case 0:
					fmt.Fprintf(&fb, "\ts8 = s8 + %s\n", pick(i8Vals))
				case 1:
					fmt.Fprintf(&fb, "\ts8 = -s8\n")
				case 2:
					fmt.Fprintf(&fb, "\tx = i64(u) + i64(s8)\n")
				case 3:
					fmt.Fprintf(&fb, "\ts8 = i8(x)\n\tu = u8(y)\n")
				}
			case 17: // Ref[Box] allocation, mutation, and with mut
				rv := fmt.Sprintf("rb_%d", s)
				fmt.Fprintf(&fb, "\tvar %s Ref[Box] = new(Box{a: %s, b: %s, items: mk_slice(%d)})\n", rv, pick(smallVals), pick(u8Vals), 1+rng.Intn(4))
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\twith mut rbx := %s {\n\t\trbx.a = rbx.a + 1\n\t\tpush(mut rbx.items, 3)\n\t}\n\tx = %s.a + len(%s.items)\n", rv, rv, rv)
				} else {
					fmt.Fprintf(&fb, "\t%s.items = make([]i64, %d)\n\tx = %s.items[0]\n", rv, rng.Intn(3), rv)
				}
			case 18: // contract helper calls (proven requires/ensures + loop invariant helper + proven safe div)
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\tif x >= -1000 && x <= 1000 {\n\t\tc_%d := safe_nonneg(x)\n\t\ty = (c_%d + 5) / (c_%d + 1)\n\t}\n", s, s, s)
				} else {
					fmt.Fprintf(&fb, "\tx = sum_slice_inv(xs)\n")
				}
			case 19: // bitmask, right-shift (both masked non-neg and raw signed), scaled div, and if-join NIA
				switch rng.Intn(3) {
				case 0:
					sh := []int{0, 1, 2, 16, 32, 63}[rng.Intn(6)]
					fmt.Fprintf(&fb, "\tm_%d := y & 4095\n\tvar s_%d i64 = (m_%d >> %d) %% 4\n\tif s_%d == x {\n\t\ts_%d = (s_%d + 1) %% 4\n\t}\n\tx = s_%d\n", s, s, s, sh, s, s, s, s)
				case 1:
					// Raw possibly-negative signed shift must NEVER falsely elide OOB checks.
					sh := []int{1, 2, 31}[rng.Intn(3)]
					fmt.Fprintf(&fb, "\tx = (y >> %d) %% 4\n", sh)
				case 2:
					fmt.Fprintf(&fb, "\tif x >= 0 && x <= 100000 {\n\t\ty = (x * 25 + %d) / 10000\n\t\tx = x - y\n\t}\n", []int{0, 9999, 10000}[rng.Intn(3)])
				}
			}
		}

		// Final observable operation that depends on bounds / arithmetic checks.
		// Note: `p` is 0 at runtime but unconstrained at compile time, so `p + y`
		// exercises dynamic division-by-zero traps without triggering static E301.
		switch rng.Intn(7) {
		case 0:
			fmt.Fprintf(&fb, "\treturn xs[x] + i64(u)\n")
		case 1:
			fmt.Fprintf(&fb, "\treturn bx.items[bx.a] + y\n")
		case 2:
			fmt.Fprintf(&fb, "\treturn xs[n - 1] + bx.items[bn - 1]\n")
		case 3:
			fmt.Fprintf(&fb, "\treturn i64(u) + x / (p + y) + x %% (p + y)\n")
		case 4:
			fmt.Fprintf(&fb, "\treturn i64(w) + i64(s8) + bx.a + len(xs) + len(bx.items)\n")
		case 5:
			fmt.Fprintf(&fb, "\txs[bx.a] = 42\n\treturn xs[bx.a] + y\n")
		case 6:
			fmt.Fprintf(&fb, "\treturn xs[x - 2] + i64(s8)\n")
		}
		fnBodies[idx] = fb.String()
	}
	return fnBodies
}

// keepAllChecks makes genC(f) keep the proven checks too, until undo is called.
func keepAllChecks(f *File) (undo func()) {
	was := make([]elisionState, len(f.Meaning.AllChecks))
	for i, c := range f.Meaning.AllChecks {
		was[i], c.State = c.State, elisionUnsafe
	}
	return func() {
		for i, c := range f.Meaning.AllChecks {
			c.State = was[i]
		}
	}
}

// genCAllChecks is genC without removed checks. opt is what genC gave for f.
func genCAllChecks(f *File, opt string) (string, error) {
	removed := f.Meaning.SummaryStats()
	defer keepAllChecks(f)()
	all, err := genC(f)
	if err == nil && all == opt && removed.TotalElided() > 0 {
		err = fmt.Errorf("%d checks are proven, but both C programs are the same", removed.TotalElided())
	}
	return all, err
}

// prepareDiffCSources parses, checks, proves, and generates C for both proof-opt
// and --no-proof-opt in parallel.
// Caller must set noProofOptFlag = false before spawning workers.
func prepareDiffCSources(aoPath string) (cOpt, cNoOpt string, stOpt ProofElisionStats, dOpt, dNoOpt *Diagnostic, err error) {
	u, diag, lerr := loadUnit(aoPath, nil)
	if lerr != nil {
		return "", "", ProofElisionStats{}, nil, nil, lerr
	}
	if diag != nil {
		return "", "", ProofElisionStats{}, diag, diag, nil
	}
	if d := checkFile(u.File); d != nil {
		return "", "", ProofElisionStats{}, d, d, nil
	}
	if _, d := proveFile(u.File); d != nil {
		return "", "", ProofElisionStats{}, d, d, nil
	}
	cOpt, err = genC(u.File)
	if err != nil {
		return "", "", ProofElisionStats{}, nil, nil, err
	}
	if u.File.Elisions != nil {
		stOpt = u.File.Elisions.Stats
	}
	cNoOpt, err = genCAllChecks(u.File, cOpt)
	if err != nil {
		return "", "", ProofElisionStats{}, nil, nil, err
	}
	return cOpt, cNoOpt, stOpt, nil, nil, nil
}

const diffFastDriverHdr = `
#if defined(__linux__) && !defined(_GNU_SOURCE)
#define _GNU_SOURCE 1
#endif
#include <setjmp.h>
#include <signal.h>
#include <unistd.h>
static sigjmp_buf aion_diff_jmp;
static volatile sig_atomic_t aion_diff_active = 0;
static void aion_diff_sig_handler(int sig) {
    if (aion_diff_active) {
        siglongjmp(aion_diff_jmp, 128 + sig);
    }
    _exit(128 + sig);
}
`

const diffFastDriverMain = `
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
        for (int i = 0; i < n; i++) {
            aion_trace_depth = 0;
            aion_call_depth = 0;
            aion_cur_arena = NULL;
            aion_drop_active = 0;
            aion_drop_len = 0;
            aion_diff_active = 1;
            int trapped = sigsetjmp(aion_diff_jmp, 1);
            if (trapped == 0) {
                int64_t v = aion_fn_run_case((int64_t)i, 0LL);
                aion_diff_active = 0;
                printf("%d:%lld\n", i, (long long)v);
            } else {
                aion_diff_active = 0;
                aion_trace_depth = 0;
                aion_call_depth = 0;
                aion_cur_arena = NULL;
                aion_drop_active = 0;
                aion_drop_len = 0;
                printf("%d:TRAP:%d\n", i, trapped);
            }
        }
        fflush(stdout);
        return 0;
    }
    return aion_diff_inner_main(argc, argv);
}
`

func compileDiffC(cc, cPath, binPath, csrc string) error {
	if runtime.GOOS != "windows" {
		const failSig = "static void aion_fail(const char* msg) {"
		const mainSig = "int main(int argc, char** argv) {"
		if strings.Contains(csrc, failSig) && strings.Contains(csrc, mainSig) {
			csrc = diffFastDriverHdr + csrc
			csrc = strings.Replace(csrc, failSig, failSig+"\n    if (aion_diff_active) { aion_trace_depth = 0; aion_call_depth = 0; aion_cur_arena = NULL; aion_drop_active = 0; aion_drop_len = 0; siglongjmp(aion_diff_jmp, 1); }", 1)
			csrc = strings.Replace(csrc, mainSig, "static int aion_diff_inner_main(int argc, char** argv) {", 1) + diffFastDriverMain
		}
	}
	if err := os.WriteFile(cPath, []byte(csrc), 0o644); err != nil {
		return err
	}
	args := []string{"-O2", "-fno-inline", "-std=c11", "-ffp-contract=off"}
	if strings.Contains(filepath.Base(cc), "clang") {
		args = append(args, "-Wno-parentheses-equality")
	}
	args = append(args, cPath, "-o", binPath)
	if runtime.GOOS != "darwin" {
		args = append(args, "-lm", "-lpthread")
	}
	cmd := exec.Command(cc, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("cc %s: %v\n%s", cPath, err, string(out))
	}
	_ = os.Remove(cPath)
	return nil
}

func runDiffAll(bin string, nCases int) (string, string, int, error) {
	cmd := exec.Command(bin, "--all", strconv.Itoa(nCases))
	var outB, errB strings.Builder
	cmd.Stdout = &outB
	cmd.Stderr = &errB
	err := cmd.Run()
	rc := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			rc = ee.ExitCode()
		} else {
			return "", "", 0, fmt.Errorf("exec %s --all %d: %v", bin, nCases, err)
		}
	}
	return outB.String(), errB.String(), rc, nil
}

func runDiffRange(bin string, start, end int) (string, string, int, error) {
	cmd := exec.Command(bin, strconv.Itoa(start), strconv.Itoa(end))
	var outB, errB strings.Builder
	cmd.Stdout = &outB
	cmd.Stderr = &errB
	err := cmd.Run()
	rc := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			rc = ee.ExitCode()
		} else {
			return "", "", 0, fmt.Errorf("exec %s %d %d: %v", bin, start, end, err)
		}
	}
	return outB.String(), errB.String(), rc, nil
}

// filterValidDiffBodies isolates and drops any single case rejected by check/prove
// (ensuring opt and no-opt reject identically), returning accepted bodies and skip count.
func filterValidDiffBodies(td string, batchIdx int, bodies []string) ([]string, int, error) {
	var valid []string
	skipped := 0
	for i, body := range bodies {
		p := filepath.Join(td, fmt.Sprintf("single_%d_%d.ao", batchIdx, i))
		if err := os.WriteFile(p, []byte(buildDiffBatchSource([]string{body})), 0o644); err != nil {
			return nil, skipped, err
		}
		_, _, _, d1, d2, err := prepareDiffCSources(p)
		_ = os.Remove(p)
		if err != nil {
			return nil, skipped, err
		}
		if (d1 == nil) != (d2 == nil) {
			return nil, skipped, fmt.Errorf("batch %d case %d: compile/prove acceptance diverged: opt=%+v noopt=%+v", batchIdx, i, d1, d2)
		}
		if d1 != nil {
			skipped++
			continue
		}
		valid = append(valid, body)
	}
	return valid, skipped, nil
}

// Task 1.5 / R2.3: Differential tester comparing proof-opt (check removal ON) against
// --no-proof-opt (all runtime checks kept) across randomly generated Aion programs.
// Scale with AION_DIFF_BATCHES=N AION_DIFF_PER_BATCH=M (e.g. 200 x 500 = 100,000 programs).
func TestProverDiffOptVsNoOpt(t *testing.T) {
	batches := 4
	perBatch := 50
	if testing.Short() {
		batches, perBatch = 2, 20
	}
	if v := os.Getenv("AION_DIFF_BATCHES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			batches = n
		}
	}
	if v := os.Getenv("AION_DIFF_PER_BATCH"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			perBatch = n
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
	var totalGenerated atomic.Int64
	var totalPrograms atomic.Int64
	var totalSkipped atomic.Int64
	var totalTraps atomic.Int64
	var totalElided atomic.Int64
	var totalBoundsElided atomic.Int64
	var totalOverflowElided atomic.Int64
	var totalDivModElided atomic.Int64
	var totalInvElided atomic.Int64
	var doneBatches atomic.Int64
	var firstSkipDiag atomic.Value
	firstSkipDiag.Store("")
	var frontNs atomic.Int64
	var compileNs atomic.Int64
	var runNs atomic.Int64

	workers := runtime.NumCPU()
	if workers < 1 {
		workers = 1
	}
	if workers > batches {
		workers = batches
	}

	batchCh := make(chan int, batches)
	for b := 0; b < batches; b++ {
		batchCh <- b
	}
	close(batchCh)

	var firstErrMu sync.Mutex
	var firstErr error
	setErr := func(e error) {
		firstErrMu.Lock()
		if firstErr == nil {
			firstErr = e
		}
		firstErrMu.Unlock()
	}
	hasErr := func() bool {
		firstErrMu.Lock()
		defer firstErrMu.Unlock()
		return firstErr != nil
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range batchCh {
				if hasErr() {
					return
				}
				seed := int64(20261213 + b*7919)
				bodies := genDiffBodies(seed, perBatch)
				totalGenerated.Add(int64(len(bodies)))

				aoPath := filepath.Join(td, fmt.Sprintf("batch_%d.ao", b))
				if err := os.WriteFile(aoPath, []byte(buildDiffBatchSource(bodies)), 0o644); err != nil {
					setErr(err)
					return
				}

				t0 := time.Now()
				cOpt, cNoOpt, stOpt, d1, d2, err := prepareDiffCSources(aoPath)
				frontNs.Add(time.Since(t0).Nanoseconds())
				if err != nil {
					setErr(fmt.Errorf("batch %d (seed=%d): %v", b, seed, err))
					return
				}
				if (d1 == nil) != (d2 == nil) {
					setErr(fmt.Errorf("batch %d (seed=%d): compile/prove acceptance diverged: opt=%+v noopt=%+v", b, seed, d1, d2))
					return
				}
				if d1 != nil {
					if firstSkipDiag.Load() == "" {
						firstSkipDiag.Store(d1.Error())
					}
					// Isolate and skip any checker-rejected generated function; count skips.
					valid, skipped, ferr := filterValidDiffBodies(td, b, bodies)
					if ferr != nil {
						setErr(ferr)
						return
					}
					totalSkipped.Add(int64(skipped))
					bodies = valid
					if len(bodies) == 0 {
						_ = os.Remove(aoPath)
						continue
					}
					if err := os.WriteFile(aoPath, []byte(buildDiffBatchSource(bodies)), 0o644); err != nil {
						setErr(err)
						return
					}
					cOpt, cNoOpt, stOpt, d1, d2, err = prepareDiffCSources(aoPath)
					if err != nil || d1 != nil || d2 != nil {
						setErr(fmt.Errorf("batch %d (seed=%d) after filtering: err=%v d1=%+v d2=%+v", b, seed, err, d1, d2))
						return
					}
				}
				_ = os.Remove(aoPath)
				totalElided.Add(int64(stOpt.TotalElided()))
				totalBoundsElided.Add(int64(stOpt.BoundsElided))
				totalOverflowElided.Add(int64(stOpt.OverflowElided))
				totalDivModElided.Add(int64(stOpt.DivModElided))
				totalInvElided.Add(int64(stOpt.InvariantsElided))

				tc0 := time.Now()
				binOpt := filepath.Join(td, fmt.Sprintf("batch_%d_opt", b))
				binNoOpt := filepath.Join(td, fmt.Sprintf("batch_%d_noopt", b))
				if err := compileDiffC(cc, filepath.Join(td, fmt.Sprintf("batch_%d_opt.c", b)), binOpt, cOpt); err != nil {
					setErr(fmt.Errorf("batch %d opt compile: %v", b, err))
					return
				}
				if err := compileDiffC(cc, filepath.Join(td, fmt.Sprintf("batch_%d_noopt.c", b)), binNoOpt, cNoOpt); err != nil {
					setErr(fmt.Errorf("batch %d noopt compile: %v", b, err))
					return
				}
				compileNs.Add(time.Since(tc0).Nanoseconds())

				tr0 := time.Now()
				nCases := len(bodies)
				outOpt, errOpt, rcOpt, rerr1 := runDiffAll(binOpt, nCases)
				if rerr1 != nil {
					setErr(rerr1)
					_ = os.Remove(binOpt)
					_ = os.Remove(binNoOpt)
					return
				}
				outNo, errNo, rcNo, rerr2 := runDiffAll(binNoOpt, nCases)
				if rerr2 != nil {
					setErr(rerr2)
					_ = os.Remove(binOpt)
					_ = os.Remove(binNoOpt)
					return
				}
				if rcOpt != 0 || rcNo != 0 || outOpt != outNo {
					lOpt := strings.Split(strings.TrimSuffix(outOpt, "\n"), "\n")
					lNo := strings.Split(strings.TrimSuffix(outNo, "\n"), "\n")
					same := 0
					for same < len(lOpt) && same < len(lNo) && lOpt[same] == lNo[same] {
						same++
					}
					badIdx := same
					if badIdx >= nCases {
						badIdx = nCases - 1
					}
					// Re-run single failing case directly to capture exact stderr/rc.
					sOutOpt, sErrOpt, sRcOpt, _ := runDiffRange(binOpt, badIdx, badIdx+1)
					sOutNo, sErrNo, sRcNo, _ := runDiffRange(binNoOpt, badIdx, badIdx+1)
					setErr(fmt.Errorf("PROVER SOUNDNESS MISMATCH in batch=%d seed=%d case=%d (all_rc opt=%d noopt=%d, err opt=%q noopt=%q)!\n"+
						"  --proof-opt:    rc=%d out=%q err=%q\n"+
						"  --no-proof-opt: rc=%d out=%q err=%q\n"+
						"Function body:\nfunc case_%d(p i64) i64 {\n%s}",
						b, seed, badIdx, rcOpt, rcNo, errOpt, errNo, sRcOpt, sOutOpt, sErrOpt, sRcNo, sOutNo, sErrNo, badIdx, bodies[badIdx]))
					_ = os.Remove(binOpt)
					_ = os.Remove(binNoOpt)
					return
				}
				lines := strings.Split(strings.TrimSuffix(outNo, "\n"), "\n")
				if len(lines) != nCases {
					setErr(fmt.Errorf("batch %d: expected %d result lines, got %d", b, nCases, len(lines)))
					_ = os.Remove(binOpt)
					_ = os.Remove(binNoOpt)
					return
				}
				trapsInBatch := int64(0)
				for _, ln := range lines {
					if strings.Contains(ln, ":TRAP:") {
						trapsInBatch++
					}
				}
				totalPrograms.Add(int64(nCases))
				totalTraps.Add(trapsInBatch)
				runNs.Add(time.Since(tr0).Nanoseconds())
				_ = os.Remove(binOpt)
				_ = os.Remove(binNoOpt)
				if done := doneBatches.Add(1); batches >= 20 && done%10 == 0 {
					fmt.Fprintf(os.Stderr, "[prover_diff] %d/%d batches done (%d programs, %d skipped, %d traps, %d elided [b=%d o=%d d=%d i=%d])\n",
						done, batches, totalPrograms.Load(), totalSkipped.Load(), totalTraps.Load(), totalElided.Load(),
						totalBoundsElided.Load(), totalOverflowElided.Load(), totalDivModElided.Load(), totalInvElided.Load())
				}
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		t.Fatal(firstErr)
	}
	gen := totalGenerated.Load()
	ran := totalPrograms.Load()
	skipped := totalSkipped.Load()
	traps := totalTraps.Load()
	elided := totalElided.Load()
	skipRate := 0.0
	if gen > 0 {
		skipRate = float64(skipped) / float64(gen)
	}
	if skipRate >= 0.01 {
		t.Fatalf("generator skip rate %.3f%% (%d/%d) exceeds 1%% limit (sample diag: %s)", skipRate*100, skipped, gen, firstSkipDiag.Load())
	}
	if elided == 0 {
		t.Fatalf("differential tester achieved 0 check elisions across %d programs (prover not exercised)", ran)
	}
	t.Logf("Differential prover test: %d/%d random programs matched identically (generated=%d, skipped=%d [%.4f%%], trapped=%d, checks_elided=%d [bounds=%d overflow=%d divmod=%d inv=%d]; cpu_front=%.2fs cpu_cc=%.2fs cpu_run=%.2fs)",
		ran, ran, gen, skipped, skipRate*100, traps, elided,
		totalBoundsElided.Load(), totalOverflowElided.Load(), totalDivModElided.Load(), totalInvElided.Load(),
		float64(frontNs.Load())/1e9, float64(compileNs.Load())/1e9, float64(runNs.Load())/1e9)
}
