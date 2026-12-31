package sandbox

import (
	"strings"
	"testing"

	"aionc/internal/diag"
)

func TestPolicyValidateAndFlags(t *testing.T) {
	p := DefaultPolicy()
	if err := p.Validate(); err != nil {
		t.Fatalf("default policy must be valid: %v", err)
	}
	if err := p.ApplyAllowCaps("io,exec,net"); err != nil {
		t.Fatalf("ApplyAllowCaps: %v", err)
	}
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "exec") {
		t.Fatalf("expected exec+net refusal, got: %v", err)
	}

	p2 := DefaultPolicy()
	args := []string{"--allow-caps", "io,clock", "--timeout-ms", "1500", "--max-output=4096"}
	for i := 0; i < len(args); i++ {
		extra, ok, err := p2.ParsePolicyFlag(args, i)
		if err != nil || !ok {
			t.Fatalf("ParsePolicyFlag(%q): ok=%v err=%v", args[i], ok, err)
		}
		i += extra
	}
	if !p2.AllowClock || p2.TimeoutMs != 1500 || p2.MaxOutputBytes != 4096 {
		t.Fatalf("unexpected parsed policy: %+v", p2)
	}
	if defs := p2.CDefines(); !strings.Contains(defs, "AION_SANDBOX_TIMEOUT_MS 1500LL") {
		t.Fatalf("expected timeout define in CDefines:\n%s", defs)
	}
	if d := p2.CheckCapMethod("OS", "clock", "test.ao", diag.Span{Line: 1, Col: 1}); d != nil {
		t.Fatalf("expected clock allowed, got %+v", d)
	}
	if d := p2.CheckCapMethod("OS", "exec", "test.ao", diag.Span{Line: 1, Col: 1}); d == nil {
		t.Fatalf("expected exec denied by default")
	}
}

func TestLimitedBufferTruncation(t *testing.T) {
	lb := &LimitedBuffer{Limit: 5}
	if _, err := lb.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if _, err := lb.Write([]byte("defgh")); err != nil {
		t.Fatal(err)
	}
	if !lb.Truncated || lb.Buf.String() != "abcde" {
		t.Fatalf("expected truncated 'abcde', got truncated=%v buf=%q", lb.Truncated, lb.Buf.String())
	}
}
