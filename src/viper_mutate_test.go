package main

import (
	"os"
	"strings"
	"testing"
)

func TestViperMutateCollectionAndReversibility(t *testing.T) {
	src := `package muttest

type Mode enum {
	Fast
	Safe
}

func exercise(mut xs []i64, m Mode, a i64, b i64, flag bool) i64
	requires len(xs) >= 1
	requires a >= 0 && a <= 50 && b >= 0 && b <= 50
	ensures result >= 0
{
	var out i64 = a + b
	if a < b && flag {
		out = out + 1
	}
	with mut v := xs[0] {
		v = out
	}
	match m {
		Fast => {
			out = out + 2
		}
		Safe => {
			out = out + 3
		}
	}
	return out
}
`
	f, diag := parseFile("muttest.ao", src)
	if diag != nil {
		t.Fatalf("parseFile: %+v", diag)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	beforeVpr, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		t.Fatalf("initial emitViper: %v", err)
	}

	sites := collectViperMutationSites(f, nil)
	kinds := map[string]int{}
	for _, s := range sites {
		kinds[s.kind]++
		// Verify every single mutation site is strictly reversible!
		s.apply()
		s.revert()
	}
	wantKinds := []string{
		"arith_op",
		"rel_op",
		"logic_op",
		"const_off_by_one",
		"flip_if_guard",
		"drop_with_mut",
		"swap_match_arms",
	}
	for _, wk := range wantKinds {
		if kinds[wk] == 0 {
			t.Errorf("expected mutation class %q to be collected, got counts=%v", wk, kinds)
		}
	}

	afterVpr, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		t.Fatalf("post-revert emitViper: %v", err)
	}
	if beforeVpr.Source != afterVpr.Source {
		t.Fatalf("AST was NOT restored cleanly after apply/revert across %d mutation sites", len(sites))
	}
}

func TestViperMutateKillRateAndSurvivingWeakSpec(t *testing.T) {
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()

	src := `package specstrength

func strong_add(a i64, b i64) i64
	requires a >= 0 && a <= 100 && b >= 0 && b <= 100
	ensures result == a + b
{
	return a + b
}

func weak_add(a i64, b i64) i64
	requires a >= 0 && a <= 100 && b >= 0 && b <= 100
	ensures result >= -1000
{
	return a + b
}
`
	f, diag := parseFile("specstrength.ao", src)
	if diag != nil {
		t.Fatalf("parseFile: %+v", diag)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}

	// Mock Silicon:
	// - In strong_add, any mutated `-` instead of `+` breaks `ensures result == a + b` -> KILLED!
	// - In weak_add, `-` still satisfies `ensures result >= -1000` -> SURVIVED!
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		txt := string(raw)
		if strings.Contains(txt, "method fn_strong_add") && strings.Contains(txt, "((a) - (b))") {
			return "  [0] Postcondition of fn_strong_add might not hold. (unit.vpr@10.3)", "", 1, nil
		}
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}

	// 1. Strong spec -> 100% kill rate!
	cfgStrong := defaultViperConfig()
	cfgStrong.Enabled = true
	cfgStrong.Mutate = true
	cfgStrong.OnlyFns = map[string]bool{"strong_add": true}
	mutStrong, md1 := runViperMutate(f, cfgStrong)
	if md1 != nil {
		t.Fatalf("runViperMutate(strong_add): %+v", md1)
	}
	if mutStrong.Evaluated == 0 || mutStrong.Killed != mutStrong.Evaluated || mutStrong.Survived != 0 || mutStrong.KillRate != 100.0 {
		t.Fatalf("expected 100%% kill rate on strong_add, got %+v", mutStrong)
	}
	if mutStrong.Outcomes[0].File != "specstrength.ao" || mutStrong.Outcomes[0].Line != 7 {
		t.Fatalf("expected exact mutant location specstrength.ao:7, got %+v", mutStrong.Outcomes[0])
	}

	// 2. Weak spec -> mutant survives!
	cfgWeak := defaultViperConfig()
	cfgWeak.Enabled = true
	cfgWeak.Mutate = true
	cfgWeak.OnlyFns = map[string]bool{"weak_add": true}
	mutWeak, md2 := runViperMutate(f, cfgWeak)
	if md2 != nil {
		t.Fatalf("runViperMutate(weak_add): %+v", md2)
	}
	if mutWeak.Evaluated == 0 || mutWeak.Survived == 0 || mutWeak.KillRate >= 100.0 {
		t.Fatalf("expected surviving mutant on weak_add, got %+v", mutWeak)
	}
}
