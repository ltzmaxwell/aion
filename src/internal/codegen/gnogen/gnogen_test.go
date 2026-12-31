package gnogen

import (
	"strings"
	"testing"

	"aionc/internal/checker"
	"aionc/internal/ir"
	"aionc/internal/prover"
	"aionc/internal/syntax"
)

func TestEmitGnoAndSourceMap(t *testing.T) {
	src := `package ledger

func credit(bal i64, amt i64) i64
	requires bal >= 0 && amt > 0 && bal <= 1000000 && amt <= 1000000
	ensures result == bal + amt
{
	return bal + amt
}
`
	af, d := syntax.ParseFile("ledger.ao", src)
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

	gnoCode, err := Emit(f)
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	if !strings.Contains(gnoCode, "package ledger") || !strings.Contains(gnoCode, "func credit(") {
		t.Fatalf("unexpected Gno output:\n%s", gnoCode)
	}

	res, err := EmitWithSourceMap(f, GnoEmitOptions{ForVerify: true})
	if err != nil {
		t.Fatalf("EmitWithSourceMap failed: %v", err)
	}
	if res == nil || res.SourceMap == nil || !strings.Contains(res.Source, "func credit(") {
		t.Fatalf("unexpected EmitWithSourceMap result: %+v", res)
	}
	foundEnsures := false
	for _, loc := range res.SourceMap.ByFunc["credit"] {
		if loc.File == "ledger.ao" && loc.Line == 5 && loc.Kind == "ensures" {
			foundEnsures = true
			break
		}
	}
	if !foundEnsures {
		t.Fatalf("expected SourceMap.ByFunc[\"credit\"] ensures entry at ledger.ao:5, got %+v", res.SourceMap.ByFunc["credit"])
	}
}
