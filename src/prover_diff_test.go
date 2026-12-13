package main

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// genDiffBatch generates a standalone Aion program containing `nFuncs` randomly
// synthesized functions (case_0 .. case_{nFuncs-1}) exercising slices, structs,
// fixed-width ints (i64/i32/u8/u64), mut calls, if/else joins, loops, with mut,
// shadowing, and callee contracts. `main` dispatches to the case index given on
// argv[1] so a single compile tests `nFuncs` distinct programs differentially.
func genDiffBatch(seed int64, nFuncs int) (string, []string) {
	rng := rand.New(rand.NewSource(seed))
	var sb strings.Builder
	sb.WriteString(`package main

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

`)

	fnSources := make([]string, nFuncs)
	i64Vals := []string{"0", "1", "2", "3", "4", "5", "-1", "10", "100", "9223372036854775807", "(-9223372036854775807 - 1)"}
	smallVals := []string{"0", "1", "2", "3", "4", "5", "-1", "7", "20"}
	u8Vals := []string{"u8(0)", "u8(1)", "u8(10)", "u8(200)", "u8(254)", "u8(255)"}
	u64Vals := []string{"u64(0)", "u64(1)", "u64(3)", "u64(5)"}

	pick := func(xs []string) string { return xs[rng.Intn(len(xs))] }

	for idx := 0; idx < nFuncs; idx++ {
		var fb strings.Builder
		fmt.Fprintf(&fb, "func case_%d(p i64) i64 {\n", idx)
		fmt.Fprintf(&fb, "\tvar x i64 = %s\n", pick(smallVals))
		fmt.Fprintf(&fb, "\tvar y i64 = p + %s\n", pick(smallVals))
		fmt.Fprintf(&fb, "\tvar u u8 = %s\n", pick(u8Vals))
		fmt.Fprintf(&fb, "\tvar w u64 = %s\n", pick(u64Vals))
		fmt.Fprintf(&fb, "\tvar xs []i64 = mk_slice(%d)\n", 1+rng.Intn(6))
		fmt.Fprintf(&fb, "\tvar bx Box = mk_box(%d, %s, %d)\n", rng.Intn(5), pick(u8Vals), 1+rng.Intn(5))
		fmt.Fprintf(&fb, "\tn := len(xs)\n")
		fmt.Fprintf(&fb, "\tbn := len(bx.items)\n")

		nStmts := 2 + rng.Intn(4)
		for s := 0; s < nStmts; s++ {
			switch rng.Intn(14) {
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
			case 3: // mut struct field arg
				if rng.Intn(2) == 0 {
					fmt.Fprintf(&fb, "\t_ = mut_shrink(mut bx.items)\n")
				} else {
					fmt.Fprintf(&fb, "\t_ = mut_bump_i64(mut bx.a, %s)\n", pick(smallVals))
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
			}
		}

		// Final observable operation that depends on bounds / arithmetic checks.
		switch rng.Intn(6) {
		case 0:
			fmt.Fprintf(&fb, "\treturn xs[x] + i64(u)\n")
		case 1:
			fmt.Fprintf(&fb, "\treturn bx.items[bx.a] + y\n")
		case 2:
			fmt.Fprintf(&fb, "\treturn xs[n - 1] + bx.items[bn - 1]\n")
		case 3:
			fmt.Fprintf(&fb, "\treturn i64(u) + x / y + x %% y\n")
		case 4:
			fmt.Fprintf(&fb, "\treturn i64(w) + bx.a + len(xs) + len(bx.items)\n")
		case 5:
			fmt.Fprintf(&fb, "\txs[bx.a] = 42\n\treturn xs[bx.a] + y\n")
		}
		fb.WriteString("}\n\n")
		fnSources[idx] = fb.String()
		sb.WriteString(fnSources[idx])
	}

	sb.WriteString("func main() i64 {\n")
	sb.WriteString("\tif args_len() < 2 {\n\t\treturn 2\n\t}\n")
	sb.WriteString("\tidx := str_to_i64(args_get(1))\n")
	sb.WriteString("\tp := idx - idx\n")
	for idx := 0; idx < nFuncs; idx++ {
		fmt.Fprintf(&sb, "\tif idx == %d {\n\t\tprint_i64(case_%d(p))\n\t\tprint_str(\"\\n\")\n\t\treturn 0\n\t}\n", idx, idx)
	}
	sb.WriteString("\treturn 3\n}\n")
	return sb.String(), fnSources
}

func buildDiffBinary(t *testing.T, aoPath, binPath string, disableProofOpt bool) (ProofElisionStats, *Diagnostic) {
	t.Helper()
	prev := noProofOptFlag
	noProofOptFlag = disableProofOpt
	defer func() { noProofOptFlag = prev }()

	u, diag, err := loadUnit(aoPath, nil)
	if err != nil {
		t.Fatalf("loadUnit: %v", err)
	}
	if diag != nil {
		return ProofElisionStats{}, diag
	}
	if d := checkFile(u.File); d != nil {
		return ProofElisionStats{}, d
	}
	if _, d := proveFile(u.File); d != nil {
		return ProofElisionStats{}, d
	}
	if err := buildNative(u.File, binPath, nil); err != nil {
		t.Fatalf("buildNative (noProofOpt=%v): %v", disableProofOpt, err)
	}
	var st ProofElisionStats
	if u.File.Elisions != nil {
		st = u.File.Elisions.Stats
	}
	return st, nil
}

func runDiffCase(t *testing.T, bin string, idx int) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, strconv.Itoa(idx))
	var outB, errB strings.Builder
	cmd.Stdout = &outB
	cmd.Stderr = &errB
	err := cmd.Run()
	rc := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			rc = ee.ExitCode()
		} else {
			t.Fatalf("exec %s %d: %v", bin, idx, err)
		}
	}
	return outB.String(), errB.String(), rc
}

// Task 1.5: Differential tester comparing proof-opt (check removal ON) against
// --no-proof-opt (all runtime checks kept) across randomly generated Aion programs.
// Set AION_DIFF_BATCHES=N to scale beyond the default CI batch count.
func TestProverDiffOptVsNoOpt(t *testing.T) {
	batches := 2
	perBatch := 50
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

	td := t.TempDir()
	totalPrograms := 0
	totalTraps := 0
	totalElided := 0

	for b := 0; b < batches; b++ {
		seed := int64(20261213 + b*7919)
		src, fnSources := genDiffBatch(seed, perBatch)
		aoPath := filepath.Join(td, fmt.Sprintf("batch_%d.ao", b))
		if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		binOpt := filepath.Join(td, fmt.Sprintf("batch_%d_opt", b))
		binNoOpt := filepath.Join(td, fmt.Sprintf("batch_%d_noopt", b))

		stOpt, d1 := buildDiffBinary(t, aoPath, binOpt, false)
		_, d2 := buildDiffBinary(t, aoPath, binNoOpt, true)
		if (d1 == nil) != (d2 == nil) {
			t.Fatalf("batch %d (seed=%d): compile/prove acceptance diverged: opt=%+v noopt=%+v", b, seed, d1, d2)
		}
		if d1 != nil {
			t.Fatalf("batch %d (seed=%d): generator produced invalid Aion batch: %+v", b, seed, d1)
		}
		totalElided += stOpt.TotalElided()

		for i := 0; i < perBatch; i++ {
			outOpt, errOpt, rcOpt := runDiffCase(t, binOpt, i)
			outNo, errNo, rcNo := runDiffCase(t, binNoOpt, i)
			totalPrograms++
			if rcNo != 0 {
				totalTraps++
			}
			if rcOpt != rcNo || outOpt != outNo {
				t.Fatalf("PROVER SOUNDNESS MISMATCH in batch=%d seed=%d case=%d!\n"+
					"  --proof-opt:    rc=%d out=%q err=%q\n"+
					"  --no-proof-opt: rc=%d out=%q err=%q\n"+
					"Function source:\n%s",
					b, seed, i, rcOpt, outOpt, errOpt, rcNo, outNo, errNo, fnSources[i])
			}
		}
	}
	if totalElided == 0 {
		t.Fatalf("differential tester achieved 0 check elisions across %d programs (prover not exercised)", totalPrograms)
	}
	t.Logf("Differential prover test: %d/%d random programs matched identically (%d trapped, %d checks elided by proof-opt)",
		totalPrograms, totalPrograms, totalTraps, totalElided)
}
