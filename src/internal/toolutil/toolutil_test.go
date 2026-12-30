package toolutil

import (
	"strings"
	"testing"
)

func TestDecodeStrictJSON(t *testing.T) {
	type sample struct {
		Name string `json:"name"`
	}
	var s sample
	if err := DecodeStrictJSON([]byte(`{"name":"ok"}`), &s); err != nil || s.Name != "ok" {
		t.Fatalf("valid JSON failed: err=%v s=%+v", err, s)
	}
	if err := DecodeStrictJSON([]byte(`{"name":"a","Name":"b"}`), &s); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("expected duplicate key error, got %v", err)
	}
	if err := DecodeStrictJSON([]byte(`{"name":"a","extra":1}`), &s); err == nil {
		t.Fatalf("expected unknown field error")
	}
	if err := DecodeStrictJSON([]byte(`{"name":"a"} {}`), &s); err == nil || !strings.Contains(err.Error(), "data after") {
		t.Fatalf("expected trailing data error, got %v", err)
	}
}

func TestCompilerConfigContextAndSalt(t *testing.T) {
	ctx := WithCompilerConfig(nil, CompilerConfig{StrictCaps: true, ASan: true})
	got := CtxCompilerConfig(ctx)
	if !got.StrictCaps || !got.ASan || CtxNoCache(ctx) {
		t.Fatalf("unexpected ctx config: %+v", got)
	}
	ctx2 := WithNoCache(ctx, true)
	if !CtxNoCache(ctx2) {
		t.Fatalf("expected NoCache=true")
	}
	if got.CacheSalt() == (CompilerConfig{}).CacheSalt() {
		t.Fatalf("expected distinct CacheSalt")
	}
}
