package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGhostNonInterferenceRejected(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "ghost_var_in_runtime_init",
			src: `package main
func main() i64 {
	ghost var g i64 = 10
	var x i64 = g + 1
	return x
}
`,
		},
		{
			name: "ghost_var_in_runtime_if",
			src: `package main
func main() i64 {
	ghost var g i64 = 1
	if g == 1 {
		return 1
	}
	return 0
}
`,
		},
		{
			name: "ghost_var_in_return",
			src: `package main
func f(ghost g i64) i64 {
	return g
}
func main() i64 { return f(1) }
`,
		},
		{
			name: "lemma_called_in_value_expr",
			src: `package main
lemma id_lem(x i64) i64
	ensures result == x
{
	return x
}
func main() i64 {
	x := id_lem(5) + 1
	return x
}
`,
		},
		{
			name: "ghost_block_mutates_runtime_var",
			src: `package main
func main() i64 {
	var x i64 = 1
	ghost {
		x = 2
	}
	return x
}
`,
		},
		{
			name: "ghost_block_calls_impure_builtin",
			src: `package main
func main() i64 {
	ghost {
		_ = print_i64(42)
	}
	return 0
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, d := parseFile(tc.name+".ao", tc.src)
			if d != nil {
				t.Fatalf("parseFile failed: %+v", d)
			}
			cd := checkFile(f)
			if cd == nil {
				t.Fatalf("expected E306_GHOST_INTERFERENCE, got nil")
			}
			if cd.ErrorCode != "E306_GHOST_INTERFERENCE" {
				t.Fatalf("expected E306_GHOST_INTERFERENCE, got %s: %s", cd.ErrorCode, cd.Message)
			}
		})
	}
}

func TestGhostZeroByteCErasureAndFmtIdempotence(t *testing.T) {
	// Identical runtime statements at identical line numbers, with/without ghost+lemma proofs!
	plainSrc := `package main











func bump(x i64) i64
	requires x >= 0 && x <= 100
	ensures result == x + 1
{


	var y i64 = x + 1




	return y
}

func main() i64 {
	return bump(41)
}
`
	ghostSrc := `package main
@pure ghost func spec_inc(a i64) i64 {
	return a + 1
}
lemma lem_inc(a i64)
	ensures spec_inc(a) == a + 1
{
	proof_assert(spec_inc(a) == a + 1)
}



func bump(x i64, ghost ghost_tag_xyz i64) i64
	requires x >= 0 && x <= 100
	ensures result == x + 1
{
	ghost var snap_xyz i64 = x
	ghost var ghost_expect_xyz i64 = spec_inc(snap_xyz)
	var y i64 = x + 1
	ghost {
		lem_inc(snap_xyz)
		proof_assert(y == ghost_expect_xyz && ghost_tag_xyz == ghost_tag_xyz)
	}
	return y
}

func main() i64 {
	return bump(41, 999)
}
`

	gen := func(src string) string {
		f, d := parseFile("erasure.ao", src)
		if d != nil {
			t.Fatalf("parseFile: %+v", d)
		}
		if cd := checkFile(f); cd != nil {
			t.Fatalf("checkFile: %+v", cd)
		}
		if _, pd := proveFile(f); pd != nil {
			t.Fatalf("proveFile: %+v", pd)
		}
		csrc, err := genC(f)
		if err != nil {
			t.Fatalf("genC: %v", err)
		}
		return csrc
	}

	cPlain := gen(plainSrc)
	cGhost := gen(ghostSrc)
	if cPlain != cGhost {
		t.Fatalf("ghost/lemma constructs were NOT erased to 0 bytes in C!\n--- diff check ---\nlen(plain)=%d len(ghost)=%d", len(cPlain), len(cGhost))
	}
	for _, forbidden := range []string{"spec_inc", "lem_inc", "snap_xyz", "ghost_expect_xyz", "ghost_tag_xyz"} {
		if strings.Contains(cGhost, forbidden) {
			t.Fatalf("erased ghost identifier %q leaked into generated C!", forbidden)
		}
	}

	// Verify `aionc fmt` canonical idempotence on examples/41_ghost_lemmas.ao.
	exPath := filepath.Join("..", "examples", "41_ghost_lemmas.ao")
	raw, err := os.ReadFile(exPath)
	if err != nil {
		t.Fatalf("read 41_ghost_lemmas.ao: %v", err)
	}
	f1, d1 := formatAionSource(exPath, string(raw))
	if d1 != nil {
		t.Fatalf("format pass 1 failed: %+v", d1)
	}
	f2, d2 := formatAionSource(exPath, f1)
	if d2 != nil {
		t.Fatalf("format pass 2 failed: %+v", d2)
	}
	if f1 != f2 {
		t.Fatalf("formatAionSource is not idempotent on 41_ghost_lemmas.ao")
	}
}

func TestGhostLemmasViperEmissionAndSoundness(t *testing.T) {
	exPath := filepath.Join("..", "examples", "41_ghost_lemmas.ao")
	u, d, err := loadUnit(exPath, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("proveFile: %+v", pd)
	}
	// Radical Honesty: Tier-1 must mark ghost/lemma obligations as tier2_pending (not falsely proven).
	foundPending := false
	for _, ob := range obs {
		if ob.Status == "tier2_pending" {
			foundPending = true
			break
		}
	}
	if !foundPending {
		t.Fatalf("expected tier2_pending obligations for ghost/lemma contracts, got %+v", obs)
	}

	emitted, err := emitViperWithSourceMap(u.File, ViperEmitOptions{CheckOverflow: true, AutoFold: true, ForVerify: true})
	if err != nil {
		t.Fatalf("emitViper: %v", err)
	}
	if sd := auditViperStrictAI(emitted.Source); sd != nil {
		t.Fatalf("41_ghost_lemmas.ao failed Strict-AI audit: %+v", sd)
	}
	for _, want := range []string{
		"function pfn_seq_sum(",
		"function pfn_count_val(",
		"method fn_lemma_sum_update(",
		"method fn_lemma_swap_preserves_count(",
		"method fn_transfer_conserves_supply(",
		"method fn_insertion_sort_proven(",
		"decreases hi",
		"fn_lemma_sum_update(before, after_debit, from, |accts|)",
	} {
		if !strings.Contains(emitted.Source, want) {
			t.Fatalf("emitted Viper missing %q", want)
		}
	}

	// Live solver verification (when local zero-Docker Silicon is available).
	if javaBin, _ := findViperJava(""); javaBin != "" && findViperLocalJar("") != "" && findViperZ3("") != "" {
		cfg := defaultViperConfig()
		cfg.Enabled = true
		vObs, vInfo, _, vDiag := runViperVerify(u.File, cfg)
		if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
			t.Fatalf("live Silicon failed on 41_ghost_lemmas.ao: diag=%+v info=%+v", vDiag, vInfo)
		}
		allObs := applyTier2Discharge(obs, vInfo.VerifiedFns, "viper-silicon", vObs)
		cert := certForWithTier2(u, allObs, nil, vInfo)
		if cert.Status != "proven" || cert.ProverInfo.ObligationsUnknown != 0 || cert.ProverInfo.ObligationsTier2Pending != 0 {
			t.Fatalf("expected fully proven cert after live Viper discharge, got status=%s info=%+v", cert.Status, cert.ProverInfo)
		}

		// Negative soundness check: a false lemma MUST be rejected by live Silicon!
		badSrc := `package main
lemma false_lemma(x i64)
	requires x >= 0
	ensures x > 100
{
	proof_assert(x >= 0)
}
func main() i64 { return 0 }
`
		bf, bd := parseFile("bad_lemma.ao", badSrc)
		if bd != nil {
			t.Fatal(bd)
		}
		if cd := checkFile(bf); cd != nil {
			t.Fatal(cd)
		}
		_, bInfo, _, bDiag := runViperVerify(bf, cfg)
		if bDiag == nil || (bInfo != nil && bInfo.Verdict == "verified") {
			t.Fatalf("expected live Silicon to reject false_lemma, got diag=%+v info=%+v", bDiag, bInfo)
		}
	}
}

func TestViperShiftedQuantifierMatchingLoopElimination(t *testing.T) {
	exPath := filepath.Join("..", "examples", "41_ghost_lemmas.ao")
	u, d, err := loadUnit(exPath, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	emitted, err := emitViperWithSourceMap(u.File, ViperEmitOptions{CheckOverflow: true, AutoFold: true, ForVerify: true})
	if err != nil {
		t.Fatalf("emitViper: %v", err)
	}
	// Shifted sortedness quantifiers must emit loop-free two-binder triggers `{ xs[a], xs[__adj_a] }`
	// instead of self-looping `{ xs[a] }` alongside `xs[a + 1]`.
	if !strings.Contains(emitted.Source, "{ xs[a], xs[__adj_a] }") || !strings.Contains(emitted.Source, "{ xs_out[a], xs_out[__adj_a] }") {
		t.Fatalf("expected loop-free two-binder trigger in emitted Viper:\n%s", emitted.Source)
	}
	if strings.Contains(emitted.Source, "{ xs[a] }") || strings.Contains(emitted.Source, "{ xs_out[a] }") {
		t.Fatalf("found self-looping single trigger `{ xs[a] }` in shifted quantifier:\n%s", emitted.Source)
	}
	// Unshifted equality quantifiers (lemma_sum_update) must preserve `{ b[k], a[k] }`.
	if !strings.Contains(emitted.Source, "{ b[k], a[k] }") {
		t.Fatalf("expected unshifted `{ b[k], a[k] }` trigger preserved:\n%s", emitted.Source)
	}
}
