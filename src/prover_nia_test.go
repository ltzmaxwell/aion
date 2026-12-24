package main

import (
	"strings"
	"testing"
)

func parseCheckProve(t *testing.T, src string) ([]Obligation, *Diagnostic, *File) {
	t.Helper()
	f, diag := parseFile("test_nia.ao", src)
	if diag != nil {
		t.Fatalf("parse failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("check failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	obs, pdiag := proveFile(f)
	return obs, pdiag, f
}

func TestProverQFNIAPositive(t *testing.T) {
	src := `package testnia

func flat_index_2d(r i64, c i64, rows i64, cols i64) i64
	requires r >= 0 && r < rows && c >= 0 && c < cols && rows > 0 && cols > 0
	ensures  result >= 0 && result < rows * cols
{
	return r * cols + c
}

func kv_slot_3d(layer i64, h i64, d i64, n_layers i64, n_kv i64, hd i64) i64
	requires layer >= 0 && layer < n_layers && h >= 0 && h < n_kv && d >= 0 && d < hd
	requires n_layers > 0 && n_kv > 0 && hd > 0
	ensures  result >= 0 && result < n_layers * n_kv * hd
{
	return (layer * n_kv + h) * hd + d
}

func paged_kv_offset(block_id i64, off i64, total_blocks i64, page_size i64) i64
	requires block_id >= 0 && block_id < total_blocks && off >= 0 && off < page_size
	requires total_blocks > 0 && page_size > 0
	ensures  result >= 0 && result < total_blocks * page_size
{
	return block_id * page_size + off
}

func gqa_group_size(n_q i64, n_kv i64) i64
	requires n_q > 0 && n_kv > 0 && n_q >= n_kv && n_q % n_kv == 0
	ensures  result >= 1 && result * n_kv == n_q
{
	return n_q / n_kv
}

func pos_to_page_index(pos i64, page_size i64, total_blocks i64) i64
	requires pos >= 0 && page_size > 0 && total_blocks > 0 && pos < total_blocks * page_size
	ensures  result >= 0 && result < total_blocks
{
	return pos / page_size
}

func pos_to_page_offset(pos i64, page_size i64) i64
	requires pos >= 0 && page_size > 0
	ensures  result >= 0 && result < page_size
{
	return pos % page_size
}
`
	obs, diag, f := parseCheckProve(t, src)
	if diag != nil {
		t.Fatalf("unexpected prover diagnostic: %s: %s (cex=%v)", diag.ErrorCode, diag.Message, diag.Counterexample)
	}
	if len(obs) < 6 {
		t.Fatalf("expected >= 6 obligations, got %d", len(obs))
	}
	for _, ob := range obs {
		if ob.Status != "proven" {
			t.Errorf("obligation %s (%s line %d) not proven: status=%s formula=%s", ob.Fn, ob.Kind, ob.Line, ob.Status, ob.Formula)
		}
	}
	smt, err := emitSMT(f)
	if err != nil {
		t.Fatalf("emitSMT: %v", err)
	}
	if !strings.Contains(smt, "(set-logic QF_NIA)") {
		t.Errorf("expected QF_NIA logic in emitSMT output")
	}
	if !strings.Contains(smt, "(* ") || !strings.Contains(smt, "(div ") || !strings.Contains(smt, "(mod ") {
		t.Errorf("expected expanded *, div, mod in SMT-LIB2 output, got:\n%s", smt)
	}
}

func TestProverQFNIANegativeAntiFraud(t *testing.T) {
	// Bug 1: off-by-one r <= rows instead of r < rows must be refuted!
	bug1 := `package testnia
func bad_flat_index(r i64, c i64, rows i64, cols i64) i64
	requires r >= 0 && r <= rows && c >= 0 && c < cols && rows > 0 && cols > 0
	ensures  result >= 0 && result < rows * cols
{
	return r * cols + c
}
`
	_, diag, _ := parseCheckProve(t, bug1)
	if diag == nil || diag.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
		t.Fatalf("expected E302_POSTCONDITION_UNPROVEN for off-by-one stride, got: %+v", diag)
	}
	if diag.Counterexample == nil {
		t.Fatalf("expected concrete counterexample for off-by-one stride")
	}

	// Bug 2: missing divisibility n_q % n_kv == 0 must be refuted!
	bug2 := `package testnia
func bad_gqa(n_q i64, n_kv i64) i64
	requires n_q > 0 && n_kv > 0 && n_q >= n_kv
	ensures  result * n_kv == n_q
{
	return n_q / n_kv
}
`
	_, diag2, _ := parseCheckProve(t, bug2)
	if diag2 == nil || diag2.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
		t.Fatalf("expected E302_POSTCONDITION_UNPROVEN for missing divisibility, got: %+v", diag2)
	}
	if diag2.Counterexample == nil {
		t.Fatalf("expected concrete counterexample for missing divisibility")
	}
}

// x >= y and z >= w say (x-y)*(z-w) >= 0, not that it is at least the product of the
// smallest differences the ranges alone allow, (-10)*(-10).
func TestNIAProductOfNegativeLowerBounds(t *testing.T) {
	src := func(least string) string {
		return `package main

func pick(x i64, y i64, z i64, w i64) i64
	requires x >= 0 && x <= 10 && y >= 0 && y <= 10
	requires z >= 0 && z <= 10 && w >= 0 && w <= 10
	requires x >= y && z >= w
	ensures result >= ` + least + `
{
	return (x - y) * (z - w)
}
`
	}
	if _, d, _ := parseCheckProve(t, src("0")); d != nil {
		t.Errorf("result >= 0 is true but refused: %v", d)
	}
	for _, least := range []string{"1", "100"} {
		if _, d, _ := parseCheckProve(t, src(least)); d == nil || d.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
			t.Errorf("result >= %s is false but not refused: %v", least, d)
		}
	}
}
