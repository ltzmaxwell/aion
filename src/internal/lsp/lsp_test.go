package lsp

import (
	"aionc/internal/ast"
	"aionc/internal/cert"
	"aionc/internal/diag"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubBridge proves internal/lsp can index, navigate, hover, format proof summaries,
// and perform rename checks using only the finished-result CompilerBridge contract.
type stubBridge struct {
	checkCalls int
	checkDiag  *diag.Diagnostic
}

func (b *stubBridge) ResolveImportDir(baseDir, impPath string) string {
	return filepath.Join(baseDir, impPath)
}

func (b *stubBridge) CapMethodReturn(capType, method string, sp diag.Span) (ast.TypeRef, bool) {
	return ast.TypeRef{}, false
}

func (b *stubBridge) EvalConsts(decls []*ast.ConstDecl) []*ConstInfo {
	out := make([]*ConstInfo, len(decls))
	for i, cd := range decls {
		if lit, ok := cd.Init.(*ast.IntLitExpr); ok {
			out[i] = &ConstInfo{
				Sig:      "const " + cd.Name + " = " + formatExprShort(lit),
				TypeName: "i64",
			}
		}
	}
	return out
}

func (b *stubBridge) CheckDoc(ws *LSPWorkspace, doc *LSPDoc, wantHints bool) (*diag.Diagnostic, func() map[string]LSPFnProofSummary) {
	b.checkCalls++
	if b.checkDiag != nil {
		return b.checkDiag, nil
	}
	if !wantHints {
		return nil, nil
	}
	return nil, func() map[string]LSPFnProofSummary {
		return map[string]LSPFnProofSummary{
			"add": {
				FnName:       "add",
				ProvenObs:    2,
				ElidedBounds: 1,
				TotalElided:  1,
				Nopanic:      true,
			},
		}
	}
}

func (b *stubBridge) VerifyDocViper(ws *LSPWorkspace, doc *LSPDoc, fnName string) (*diag.Diagnostic, *cert.ViperInfo, *diag.Diagnostic, bool) {
	return nil, &cert.ViperInfo{Verdict: "verified", Backend: "silicon", VerifiedFns: []string{fnName}}, nil, true
}

func (b *stubBridge) RunProveAssist(path, text, fnName string, mutateSuggest bool) (*ProveAssistResult, error) {
	return &ProveAssistResult{VerifiedAfter: true, UnifiedDiff: "--- a\n+++ b\n"}, nil
}

func TestTransportFramingAndRecovery(t *testing.T) {
	var buf bytes.Buffer
	tr := NewTransport(&buf, &buf)
	if err := tr.WriteResponse(json.RawMessage("1"), map[string]any{"ok": true}); err != nil {
		t.Fatalf("WriteResponse: %v", err)
	}
	msg, err := tr.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if string(msg.ID) != "1" || msg.JSONRPC != "2.0" {
		t.Fatalf("unexpected message: %+v", msg)
	}
}

func TestURIAndUTF16PositionHelpers(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "hello world.ao")
	uri := PathToURI(p)
	if !strings.HasPrefix(uri, "file://") {
		t.Fatalf("expected file:// URI, got %q", uri)
	}
	if got := URIToPath(uri); filepath.Clean(got) != filepath.Clean(p) {
		t.Fatalf("round-trip path mismatch: got %q, want %q", got, p)
	}
	// Surrogate pair rune "😀" occupies 2 UTF-16 code units and 4 UTF-8 bytes.
	line := "a😀b"
	if col1 := UTF16ToByteCol1(line, 3); col1 != 6 {
		t.Fatalf("UTF16ToByteCol1(%q, 3) = %d, want 6", line, col1)
	}
}

func TestStandaloneWorkspaceIndexHoverAndRename(t *testing.T) {
	dir := t.TempDir()
	src := `package main

const LIMIT = 42

func add(x i64, y i64) i64 {
    sum := x + y
    return sum + LIMIT
}
`
	p := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	bridge := &stubBridge{}
	ws := NewWorkspace(dir, bridge)
	ws.IndexWorkspace()
	doc := ws.Doc(p)
	if doc == nil || doc.Analysis == nil {
		t.Fatalf("expected indexed doc with analysis")
	}
	srv := NewServer(nil, ws, false)

	// Hover on LIMIT should show the evaluated const signature from stubBridge.EvalConsts.
	raw, _ := json.Marshal(map[string]any{
		"textDocument": map[string]any{"uri": doc.URI},
		"position":     Position{Line: 6, Character: 18},
	})
	hov := srv.HandleHover(raw)
	if hov == nil || !strings.Contains(hov.Contents.Value, "const LIMIT = 42") {
		t.Fatalf("unexpected hover on LIMIT: %+v", hov)
	}

	// Rename local `sum` -> `total` should succeed and invoke bridge.CheckDoc.
	edit, why := srv.Rename(doc.URI, Position{Line: 5, Character: 5}, "total")
	if why != "" {
		t.Fatalf("unexpected rename refusal: %s", why)
	}
	if len(edit.Changes[doc.URI]) != 2 {
		t.Fatalf("expected 2 rename edits for sum, got %+v", edit.Changes[doc.URI])
	}
	if bridge.checkCalls == 0 {
		t.Fatalf("expected CompilerBridge.CheckDoc to be invoked during rename validation")
	}

	// Proof summary formatting helpers work standalone.
	pill := FormatFnProofPill(FnProofSummary{
		FnName:       "add",
		ProvenObs:    2,
		ElidedBounds: 1,
		TotalElided:  1,
		Nopanic:      true,
	})
	if !strings.Contains(pill, "proven (Tier-1, 2/2)") || !strings.Contains(pill, "1 elided") || !strings.Contains(pill, "nopanic") {
		t.Fatalf("unexpected proof pill: %q", pill)
	}

	// handleInitialize replaces s.ws with a workspace rooted at rootUri; bridge must survive.
	initRaw, _ := json.Marshal(map[string]any{"rootUri": PathToURI(dir)})
	_ = srv.handleInitialize(initRaw)
	if srv.WS().bridge != bridge {
		t.Fatalf("expected CompilerBridge to be preserved across handleInitialize")
	}
}
