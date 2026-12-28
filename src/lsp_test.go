package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type lspTestHarness struct {
	t      *testing.T
	client *lspTransport
	msgs   chan *rpcMessage
	done   chan int
	nextID int
}

func startTestLSP(t *testing.T, rootDir string) *lspTestHarness {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	srv := &LSPServer{
		tr:     newLSPTransport(c2sR, s2cW),
		ws:     newLSPWorkspace(""),
		diagOn: true,
	}
	done := make(chan int, 1)
	go func() {
		done <- srv.Serve()
		_ = s2cW.Close()
	}()

	clientTr := newLSPTransport(s2cR, c2sW)
	msgs := make(chan *rpcMessage, 256)
	go func() {
		defer close(msgs)
		for {
			m, err := clientTr.ReadMessage()
			if err != nil {
				return
			}
			msgs <- m
		}
	}()

	h := &lspTestHarness{
		t:      t,
		client: clientTr,
		msgs:   msgs,
		done:   done,
	}
	h.t.Cleanup(func() {
		_ = h.call("shutdown", nil)
		_ = h.notify("exit", nil)
		_ = c2sW.Close()
		<-done
	})

	initRes := h.call("initialize", map[string]any{
		"rootUri": pathToURI(rootDir),
	})
	if initRes == nil {
		t.Fatal("initialize returned nil")
	}
	h.notify("initialized", map[string]any{})
	return h
}

func (h *lspTestHarness) notify(method string, params any) error {
	return h.client.WriteNotification(method, params)
}

func (h *lspTestHarness) call(method string, params any) json.RawMessage {
	h.t.Helper()
	h.nextID++
	idRaw := json.RawMessage(fmt.Sprintf("%d", h.nextID))
	req := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  any             `json:"params,omitempty"`
	}{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  params,
	}
	if err := h.client.writePayload(req); err != nil {
		h.t.Fatalf("write %s failed: %v", method, err)
	}
	for msg := range h.msgs {
		if len(msg.ID) == 0 {
			// Skip server notifications like publishDiagnostics
			continue
		}
		if bytes.Equal(msg.ID, idRaw) {
			if msg.Error != nil {
				h.t.Fatalf("LSP error on %s: %d %s", method, msg.Error.Code, msg.Error.Message)
			}
			b, _ := json.Marshal(msg.Result)
			return b
		}
	}
	h.t.Fatalf("server closed before responding to %s", method)
	return nil
}

func findPosInText(t *testing.T, text, needle string) LSPPosition {
	t.Helper()
	idx := strings.Index(text, needle)
	if idx < 0 {
		t.Fatalf("needle %q not found in text", needle)
	}
	lines := strings.Split(text[:idx], "\n")
	return LSPPosition{Line: len(lines) - 1, Character: len(lines[len(lines)-1])}
}

func TestLSPFullGoExperienceOnRealRepo(t *testing.T) {
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "packages", "gnovm", "machine.ao")); err != nil {
		t.Skip("skipping real repo test: packages/gnovm/machine.ao not found")
	}

	t0 := time.Now()
	h := startTestLSP(t, repoRoot)

	// Open packages/gnovm/store.ao and test cross-package jump into std/avl!
	storePath := filepath.Join(repoRoot, "packages", "gnovm", "store.ao")
	storeRaw, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}
	storeText := string(storeRaw)
	storeURI := pathToURI(storePath)
	h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        storeURI,
			"languageId": "aion",
			"version":    1,
			"text":       storeText,
		},
	})

	// 1. Cross-package Go-to-Definition: `avl.Set` -> `src/stdlib/avl/avl.ao`
	posAvlSet := findPosInText(t, storeText, "avl.Set")
	posAvlSet.Character += 4 // on `set`
	var links []LSPLocationLink
	_ = json.Unmarshal(h.call("textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": storeURI},
		"position":     posAvlSet,
	}), &links)
	if len(links) == 0 || !strings.HasSuffix(links[0].TargetURI, "/src/stdlib/avl/avl.ao") {
		t.Fatalf("expected avl.Set to jump to src/stdlib/avl/avl.ao, got %+v", links)
	}

	// 2. Imported type in generic Ref[AvlNode] -> jumps to AvlNode in src/stdlib/avl/avl.ao!
	posAvlNode := findPosInText(t, storeText, "Ref[AvlNode]")
	posAvlNode.Character += 4 // on `AvlNode`
	links = nil
	_ = json.Unmarshal(h.call("textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": storeURI},
		"position":     posAvlNode,
	}), &links)
	if len(links) == 0 || !strings.HasSuffix(links[0].TargetURI, "/src/stdlib/avl/avl.ao") {
		t.Fatalf("expected AvlNode in Ref[AvlNode] to jump to std/avl, got %+v", links)
	}

	// 3. Cross-file Go-to-Definition within multi-file `package gnovm`:
	//    `new_store()` inside machine.ao -> jumps to store.ao!
	machinePath := filepath.Join(repoRoot, "packages", "gnovm", "machine.ao")
	machineRaw, err := os.ReadFile(machinePath)
	if err != nil {
		t.Fatal(err)
	}
	machineText := string(machineRaw)
	machineURI := pathToURI(machinePath)
	posNewStore := findPosInText(t, machineText, "new_store()")
	links = nil
	_ = json.Unmarshal(h.call("textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": machineURI},
		"position":     posNewStore,
	}), &links)
	if len(links) == 0 || !strings.HasSuffix(links[0].TargetURI, "/packages/gnovm/store.ao") {
		t.Fatalf("expected new_store() in machine.ao to jump to store.ao, got %+v", links)
	}

	// 4. Field Go-to-Definition on Ref[GnoMachine]: `m.gas_limit` -> GnoMachine struct field!
	posGasLimit := findPosInText(t, machineText, "m.gas_limit")
	posGasLimit.Character += 2 // on `gas_limit`
	links = nil
	_ = json.Unmarshal(h.call("textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": machineURI},
		"position":     posGasLimit,
	}), &links)
	if len(links) == 0 || !strings.HasSuffix(links[0].TargetURI, ".ao") {
		t.Fatalf("expected m.gas_limit to jump to struct field definition, got %+v", links)
	}

	// 5. Go-to-Type-Definition on `m` -> GnoMachine struct!
	posM := findPosInText(t, machineText, "m.gas_limit")
	links = nil
	_ = json.Unmarshal(h.call("textDocument/typeDefinition", map[string]any{
		"textDocument": map[string]any{"uri": machineURI},
		"position":     posM,
	}), &links)
	if len(links) == 0 {
		t.Fatalf("expected typeDefinition on m to jump to GnoMachine struct, got empty")
	}

	// 6. Find All References ("jump back"!): references to `new_store` across package gnovm
	posNewStoreDecl := findPosInText(t, storeText, "func new_store()")
	posNewStoreDecl.Character += 5 // on `new_store`
	var refs []LSPLocation
	_ = json.Unmarshal(h.call("textDocument/references", map[string]any{
		"textDocument": map[string]any{"uri": storeURI},
		"position":     posNewStoreDecl,
		"context":      map[string]any{"includeDeclaration": false},
	}), &refs)
	if len(refs) == 0 {
		t.Fatalf("expected references to new_store across package gnovm, got 0")
	}

	// 7. Call Hierarchy incomingCalls on `new_store` -> shows `new_machine` in machine.ao!
	var chItems []LSPCallHierarchyItem
	_ = json.Unmarshal(h.call("textDocument/prepareCallHierarchy", map[string]any{
		"textDocument": map[string]any{"uri": storeURI},
		"position":     posNewStoreDecl,
	}), &chItems)
	if len(chItems) != 1 || chItems[0].Name != "new_store" {
		t.Fatalf("expected call hierarchy item new_store, got %+v", chItems)
	}
	var incoming []LSPCallHierarchyIncomingCall
	_ = json.Unmarshal(h.call("callHierarchy/incomingCalls", map[string]any{
		"item": chItems[0],
	}), &incoming)
	foundNewMachine := false
	for _, ic := range incoming {
		if ic.From.Name == "new_machine" {
			foundNewMachine = true
		}
	}
	if !foundNewMachine {
		t.Fatalf("expected new_machine in incomingCalls of new_store, got %+v", incoming)
	}

	// 8. Hover on `avl.Set` shows signature + package avl
	var hov *LSPHover
	_ = json.Unmarshal(h.call("textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": storeURI},
		"position":     posAvlSet,
	}), &hov)
	if hov == nil || !strings.Contains(hov.Contents.Value, "func set(") || !strings.Contains(hov.Contents.Value, "package `avl`") {
		t.Fatalf("unexpected hover on avl.Set: %+v", hov)
	}

	// 9. Document Symbols & Workspace Symbols
	var docSyms []LSPDocumentSymbol
	_ = json.Unmarshal(h.call("textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": storeURI},
	}), &docSyms)
	if len(docSyms) < 5 {
		t.Fatalf("expected >=5 document symbols in store.ao, got %d", len(docSyms))
	}
	var wsSyms []LSPSymbolInformation
	_ = json.Unmarshal(h.call("workspace/symbol", map[string]any{
		"query": "GnoMachine",
	}), &wsSyms)
	if len(wsSyms) == 0 || wsSyms[0].Name != "GnoMachine" {
		t.Fatalf("expected workspace/symbol to find GnoMachine, got %+v", wsSyms)
	}

	t.Logf("Indexed & queried full Aion repo (including 8,605-line machine.ao) in %v", time.Since(t0))
}

func TestLSPInterfacesCompletionInlayRename(t *testing.T) {
	dir := t.TempDir()
	code := `package demo

// Speaker produces a greeting.
type Speaker interface {
    speak() str
}

type Dog struct {
    name str
}

// Bark returns the dog's greeting.
func (d Dog) speak() str {
    return d.name
}

func greet(s Speaker) str {
    msg := s.speak()
    return msg
}

func run() str {
    d := Dog{name: "rex"}
    return greet(d)
}
`
	filePath := filepath.Join(dir, "demo.ao")
	if err := os.WriteFile(filePath, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	h := startTestLSP(t, dir)
	uri := pathToURI(filePath)
	h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": "aion",
			"version":    1,
			"text":       code,
		},
	})

	// Go to Implementation on `Speaker` -> finds `Dog`
	posSpeaker := findPosInText(t, code, "Speaker interface")
	var impls []LSPLocation
	_ = json.Unmarshal(h.call("textDocument/implementation", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     posSpeaker,
	}), &impls)
	if len(impls) != 1 {
		t.Fatalf("expected 1 implementation (Dog) of Speaker, got %+v", impls)
	}

	// Go to Implementation on `Dog` -> finds `Speaker`
	posDog := findPosInText(t, code, "Dog struct")
	impls = nil
	_ = json.Unmarshal(h.call("textDocument/implementation", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     posDog,
	}), &impls)
	if len(impls) != 1 {
		t.Fatalf("expected 1 interface (Speaker) for Dog, got %+v", impls)
	}

	// Inlay hints: `msg := s.speak()` -> `: str`, `d := Dog{...}` -> `: Dog`
	var hints []LSPInlayHint
	_ = json.Unmarshal(h.call("textDocument/inlayHint", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range": LSPRange{
			Start: LSPPosition{Line: 0, Character: 0},
			End:   LSPPosition{Line: 30, Character: 0},
		},
	}), &hints)
	if len(hints) < 2 {
		t.Fatalf("expected >=2 inlay hints, got %+v", hints)
	}

	// Dot completion on `d.` even mid-edit (when file has parse error!)
	edited := strings.Replace(code, "return greet(d)", "d.\n    return greet(d)", 1)
	h.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": 2},
		"contentChanges": []map[string]any{{"text": edited}},
	})
	posDot := findPosInText(t, edited, "d.\n")
	posDot.Character += 2
	var comp LSPCompletionList
	_ = json.Unmarshal(h.call("textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     posDot,
	}), &comp)
	hasName, hasSpeak := false, false
	for _, it := range comp.Items {
		if it.Label == "name" {
			hasName = true
		}
		if it.Label == "speak" {
			hasSpeak = true
		}
	}
	if !hasName || !hasSpeak {
		t.Fatalf("expected dot-completion on d. to include field 'name' and method 'speak', got %+v", comp.Items)
	}

	// Rename local variable `msg` -> `greeting`
	h.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": 3},
		"contentChanges": []map[string]any{{"text": code}},
	})
	posMsg := findPosInText(t, code, "msg := s.speak()")
	var edit *LSPWorkspaceEdit
	_ = json.Unmarshal(h.call("textDocument/rename", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     posMsg,
		"newName":      "greeting",
	}), &edit)
	if edit == nil || len(edit.Changes[uri]) != 2 {
		t.Fatalf("expected 2 rename edits for msg, got %+v", edit)
	}
}

func TestLSPRealPackageLLM(t *testing.T) {
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	judgePath := filepath.Join(repoRoot, "packages", "llm", "judge.ao")
	raw, err := os.ReadFile(judgePath)
	if err != nil {
		t.Fatalf("read judge.ao: %v", err)
	}
	text := string(raw)
	uri := pathToURI(judgePath)

	h := startTestLSP(t, repoRoot)
	h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": "aion",
			"version":    1,
			"text":       text,
		},
	})

	posCall := findPosInText(t, text, "BuildVerifiableDemoModel(")
	var links []LSPLocationLink
	_ = json.Unmarshal(h.call("textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     posCall,
	}), &links)
	if len(links) == 0 || !strings.HasSuffix(links[0].TargetURI, "/packages/llm/verifiable.ao") {
		t.Fatalf("expected BuildVerifiableDemoModel to jump to packages/llm/verifiable.ao, got %+v", links)
	}
}

func TestLSPViperCodeLensAndExecuteCommand(t *testing.T) {
	t.Setenv("AION_CACHE_DIR", t.TempDir()) // the made-up answers below must not reach the real cache
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()

	tmp := t.TempDir()
	code := `package demo

func helper(x i64) i64 {
	return x + 1
}

func verified_inc(x i64) i64
	requires x >= 0 && x <= 100
	ensures result == x + 1
{
	return x + 1
}

func broken_inc(x i64) i64
	requires x >= 0 && x <= 100
	ensures result > x + 5
{
	return x + 1
}
`
	filePath := filepath.Join(tmp, "demo.ao")
	if err := os.WriteFile(filePath, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := pathToURI(filePath)

	h := startTestLSP(t, tmp)
	h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": "aion",
			"version":    1,
			"text":       code,
		},
	})

	// 1. CodeLens should appear on `verified_inc` and `broken_inc` (functions with contracts), NOT on plain `helper`.
	var lenses []LSPCodeLens
	_ = json.Unmarshal(h.call("textDocument/codeLens", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	}), &lenses)
	if len(lenses) != 2 {
		t.Fatalf("expected 2 Viper CodeLenses, got %d: %+v", len(lenses), lenses)
	}
	if lenses[0].Command == nil || lenses[0].Command.Command != "aion.viperVerifyFn" || lenses[0].Command.Title != "Verify with Viper" {
		t.Fatalf("unexpected CodeLens command: %+v", lenses[0])
	}

	// 2. Execute `aion.viperVerifyFn` on `verified_inc` -> verified!
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		txt := string(raw)
		if strings.HasSuffix(vprPath, "vacuity.vpr") {
			var errs []string
			for i, ln := range strings.Split(txt, "\n") {
				if strings.Contains(ln, "assert false") {
					errs = append(errs, "  [0] Assert might fail. Assertion false might not hold. (vacuity.vpr@"+strconv.Itoa(i+1)+".3)")
				}
			}
			return strings.Join(errs, "\n"), "", 1, nil
		}
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}

	var okRes map[string]any
	_ = json.Unmarshal(h.call("workspace/executeCommand", map[string]any{
		"command":   "aion.viperVerifyFn",
		"arguments": []any{uri, "verified_inc"},
	}), &okRes)
	if okRes["ok"] != true || okRes["verdict"] != "verified" {
		t.Fatalf("expected verified result for verified_inc, got %+v", okRes)
	}

	// 3. Execute `aion.viperVerifyFn` on `broken_inc` -> returns counterexample & mapped LSP diagnostic on `ensures` line!
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		ensLine := 1
		for i, ln := range strings.Split(string(raw), "\n") {
			if strings.Contains(ln, "ensures ((res0) >") {
				ensLine = i + 1
				break
			}
		}
		out := "Silicon found 1 error:\n" +
			"  [0] Postcondition of fn_broken_inc might not hold. (unit.vpr@" + strconv.Itoa(ensLine) + ".3)\n" +
			"      Counterexample:\n" +
			"        x -> 0\n" +
			"        res0 -> 1\n"
		return out, "", 1, nil
	}

	var failRes struct {
		OK          bool            `json:"ok"`
		Verdict     string          `json:"verdict"`
		ErrorCode   string          `json:"error_code"`
		Diagnostics []LSPDiagnostic `json:"diagnostics"`
	}
	_ = json.Unmarshal(h.call("workspace/executeCommand", map[string]any{
		"command":   "aion.viperVerifyFn",
		"arguments": []any{uri, "broken_inc"},
	}), &failRes)
	if failRes.OK || failRes.ErrorCode != "E311_VIPER_FAILED" {
		t.Fatalf("expected E311_VIPER_FAILED on broken_inc, got %+v", failRes)
	}
	if len(failRes.Diagnostics) != 1 || failRes.Diagnostics[0].Source != "aionc-viper" {
		t.Fatalf("expected 1 aionc-viper diagnostic, got %+v", failRes.Diagnostics)
	}
	// Line 16 in 1-based Aion -> line 15 in 0-based LSP!
	if failRes.Diagnostics[0].Range.Start.Line != 15 {
		t.Fatalf("expected LSP 0-based line 15 for `ensures result > x + 5`, got %+v", failRes.Diagnostics[0].Range)
	}
	if !strings.Contains(failRes.Diagnostics[0].Message, "Counterexample") {
		t.Fatalf("expected counterexample in LSP diagnostic message, got %q", failRes.Diagnostics[0].Message)
	}

	// 4. Execute `aion.viperVerifyFile` on full document (mocked verified)
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		txt := string(raw)
		if strings.HasSuffix(vprPath, "vacuity.vpr") {
			var errs []string
			for i, ln := range strings.Split(txt, "\n") {
				if strings.Contains(ln, "assert false") {
					errs = append(errs, "  [0] Assert might fail. Assertion false might not hold. (vacuity.vpr@"+strconv.Itoa(i+1)+".3)")
				}
			}
			return strings.Join(errs, "\n"), "", 1, nil
		}
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}
	var fileRes map[string]any
	_ = json.Unmarshal(h.call("workspace/executeCommand", map[string]any{
		"command":   "aion.viperVerifyFile",
		"arguments": []any{uri},
	}), &fileRes)
	if fileRes["ok"] != true || fileRes["verdict"] != "verified" {
		t.Fatalf("expected verified result for aion.viperVerifyFile, got %+v", fileRes)
	}
}
