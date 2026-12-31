package viperrun

import (
	"strings"
	"testing"
)

func TestDefaultConfigAndCacheKey(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Backend != "silicon" || !cfg.CheckOverflow || !cfg.Vacuity || !cfg.StrictAI {
		t.Fatalf("unexpected default config: %+v", cfg)
	}
	k1 := CacheKey("method m() {}", "silicon", cfg)
	k2 := CacheKey("method m() {}", "carbon", cfg)
	if k1 == k2 || len(k1) != 64 {
		t.Fatalf("expected distinct 64-hex cache keys, got %q vs %q", k1, k2)
	}
}

func TestAuditStrictAIAndVacuityProbe(t *testing.T) {
	if d := AuditStrictAI("method m()\n{\n  assert true\n}\n"); d != nil {
		t.Fatalf("clean vpr should pass StrictAI: %+v", d)
	}
	if d := AuditStrictAI("method m()\n{\n  assume false\n}\n"); d == nil {
		t.Fatalf("expected StrictAI to reject raw assume")
	}
	probe, p2f, _ := BuildVacuityProbe("method fn_foo(x: Int)\n  requires x > 0\n{\n  assert x >= 0\n}\n")
	if len(p2f) == 0 || !strings.Contains(probe, "assert false") {
		t.Fatalf("expected vacuity probe for fn_foo, got map=%v probe:\n%s", p2f, probe)
	}
}

func TestBackendVerdictAndEventStream(t *testing.T) {
	if !BackendSucceeded("Silicon finished verification successfully.\n", "", 0) {
		t.Fatalf("expected silicon success")
	}
	if !AnswerCrashed("", "java.lang.OutOfMemoryError: Java heap space", 1) {
		t.Fatalf("expected crash detection on OutOfMemoryError")
	}
	out, _, code, err := ParseServerEventStream(`{"msg_type":"verification_result","msg_body":{"kind":"overall","status":"success","details":{"result":{"type":"success"}}}}`+"\n", "unit.vpr", "silicon")
	if err != nil || code != 0 || !strings.Contains(strings.ToLower(out), "success") {
		t.Fatalf("unexpected event stream parse: err=%v code=%d out=%q", err, code, out)
	}
}
