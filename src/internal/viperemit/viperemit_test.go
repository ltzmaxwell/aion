package viperemit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aionc/internal/checker"
	"aionc/internal/ir"
	"aionc/internal/prover"
	"aionc/internal/syntax"
)

func parseCheckProveForViperTest(t *testing.T, src string) *ir.File {
	t.Helper()
	af, d := syntax.ParseFile("viper_test.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %+v", d)
	}
	f := &ir.File{File: *af}
	if d := checker.LowerUnit(f); d != nil {
		t.Fatalf("LowerUnit failed: %+v", d)
	}
	if d := checker.CheckAndLower(f); d != nil {
		t.Fatalf("CheckAndLower failed: %+v", d)
	}
	if _, d := prover.ProveFile(f); d != nil {
		t.Fatalf("ProveFile failed: %+v", d)
	}
	return f
}

func TestEmitViperSourceMapAndExports(t *testing.T) {
	f := parseCheckProveForViperTest(t, `package ledger

func credit(bal i64, amt i64) i64
	requires bal >= 0 && amt > 0 && bal <= 1000000 && amt <= 1000000
	ensures result == bal + amt
{
	return bal + amt
}
`)
	res, err := EmitWithSourceMap(f, ViperEmitOptions{})
	if err != nil {
		t.Fatalf("EmitWithSourceMap failed: %v", err)
	}
	if res == nil || res.SourceMap == nil || !strings.Contains(res.Source, "method ") || !strings.Contains(res.Source, "credit") {
		t.Fatalf("unexpected Viper emit result: %+v", res)
	}
	if len(res.SourceMap.ByFunc["credit"]) == 0 {
		t.Fatalf("expected SourceMap.ByFunc[\"credit\"] entries, got none")
	}

	smtRes, err := ExportSMT2Dir(f, filepath.Join(t.TempDir(), "smt2"))
	if err != nil || smtRes == nil || len(smtRes.Files) != 1 || len(smtRes.Skipped) != 0 {
		t.Fatalf("ExportSMT2Dir failed: res=%+v err=%v", smtRes, err)
	}

	leanPath := filepath.Join(t.TempDir(), "ledger.lean")
	leanSum, err := ExportLeanFileWithOptions(f, leanPath, true)
	if err != nil || leanSum == nil || leanSum.ProvedCount != 1 || leanSum.SorryCount != 0 {
		t.Fatalf("ExportLeanFileWithOptions failed: summary=%+v err=%v", leanSum, err)
	}
	leanBytes, err := os.ReadFile(leanPath)
	if err != nil || !strings.Contains(string(leanBytes), "theorem ") {
		t.Fatalf("ExportLeanFile output missing theorem declaration: err=%v len=%d", err, len(leanBytes))
	}
}

func TestEmitMapKeysIntWidthPostcondition(t *testing.T) {
	f := parseCheckProveForViperTest(t, `package mk

func count_keys(m Map[i64, i64]) i64 {
	ks := map_keys(m)
	return len(ks)
}
`)
	res, err := EmitWithSourceMap(f, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		t.Fatalf("EmitWithSourceMap failed: %v", err)
	}
	want := "ensures forall _i: Int :: { result[_i] } 0 <= _i && _i < |result| ==> inI64(result[_i])"
	if !strings.Contains(res.Source, want) {
		t.Fatalf("expected int-width postcondition %q in __aion_map_keys helper when CheckOverflow=true, got:\n%s", want, res.Source)
	}
	resNoOv, err := EmitWithSourceMap(f, ViperEmitOptions{CheckOverflow: false})
	if err != nil {
		t.Fatalf("EmitWithSourceMap(CheckOverflow=false) failed: %v", err)
	}
	if strings.Contains(resNoOv.Source, want) {
		t.Fatalf("did not expect int-width postcondition %q when CheckOverflow=false", want)
	}
}
