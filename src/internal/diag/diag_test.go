package diag

import (
	"encoding/json"
	"strings"
	"testing"

	"aionc/internal/names"
)

func TestDiagnosticJSONAndJoin(t *testing.T) {
	names.InternalNames.Store("val__s42", "val")
	d1 := Diagnostic{
		ErrorCode:      "E301_POSTCONDITION",
		File:           "a.ao",
		Span:           Span{Line: 10, Col: 5, EndCol: 12},
		Message:        "val__s42 failed",
		Counterexample: map[string]any{"val__s42": 0, "tmp__s1": 99},
	}
	d2 := Diagnostic{
		ErrorCode: "E200_TYPE_ERROR",
		File:      "a.ao",
		Span:      Span{Line: 12, Col: 1},
		Message:   "second error",
	}
	joined := JoinDiags([]Diagnostic{d1, d1, d2})
	if joined == nil || len(joined.Each()) != 2 {
		t.Fatalf("expected 2 deduplicated diagnostics, got %+v", joined)
	}
	raw, err := json.Marshal(joined)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	js := string(raw)
	if strings.Contains(js, `"More"`) || strings.Contains(js, `"more"`) {
		t.Fatalf("Diagnostic JSON must omit companion More field: %s", js)
	}
	if strings.Contains(js, "val__s42") || strings.Contains(js, "tmp__s1") {
		t.Fatalf("Diagnostic JSON must scrub internal names: %s", js)
	}
	if !strings.Contains(js, `"val":0`) {
		t.Fatalf("Diagnostic JSON missing scrubbed counterexample key: %s", js)
	}
}
