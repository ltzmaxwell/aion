package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// Phase 16.1: Live Silicon Houdini loop-invariant synthesis on real stripped-invariant functions.
func TestViperSynthHoudiniLoopInvariants(t *testing.T) {
	if !hasLiveNativeSilicon() {
		t.Skip("live native Silicon unavailable")
	}

	strippedSrc := `package synth_demo

func sum_bounded(xs []i64) i64
    requires len(xs) <= 1000
    requires forall k: i64 where k >= 0 && k < len(xs): xs[k] >= 0 && xs[k] <= 100
    ensures result >= 0 && result <= len(xs) * 100
{
    var n i64 = len(xs)
    var i i64 = 0
    var acc i64 = 0
    for i < n {
        acc = acc + xs[i]
        i = i + 1
    }
    return acc
}

func fill_zero(mut xs []i64) i64
    requires len(xs) <= 1000
    ensures len(xs) == old(len(xs))
    ensures forall k: i64 where k >= 0 && k < len(xs): xs[k] == 0
{
    var n i64 = len(xs)
    var i i64 = 0
    for i < n {
        xs[i] = 0
        i = i + 1
    }
    return n
}
`
	res, err := runProveAssistSource("synth_demo.ao", strippedSrc, ProveAssistOptions{
		Backend: "silicon",
	})
	if err != nil {
		t.Fatalf("runProveAssistSource: %v", err)
	}
	t.Logf("Houdini completed in %dms: verified_before=%t verified_after=%t loops=%+v\nDiff:\n%s",
		res.ElapsedMS, res.VerifiedBefore, res.VerifiedAfter, res.LoopInvariants, res.UnifiedDiff)

	if res.VerifiedBefore {
		t.Fatalf("expected stripped source NOT to verify before synthesis")
	}
	if !res.VerifiedAfter {
		t.Fatalf("expected Houdini synthesis to produce a Silicon-verified file, got patched:\n%s", res.PatchedSource)
	}
	if len(res.LoopInvariants) != 2 {
		t.Fatalf("expected 2 loops synthesized, got %d (%+v)", len(res.LoopInvariants), res.LoopInvariants)
	}
	if res.UnifiedDiff == "" {
		t.Fatalf("expected non-empty unified diff")
	}
	// Verify formatter idempotence on patched source!
	f1, fd := formatAionSource("synth_demo.ao", res.PatchedSource)
	if fd != nil || f1 != res.PatchedSource {
		t.Fatalf("patched source is not canonically formatted: diag=%+v", fd)
	}
}

// Phase 16.2: Mutation-guided verified `ensures` suggestion strictly raises mutation kill rate.
func TestViperSynthMutationGuidedEnsures(t *testing.T) {
	if !hasLiveNativeSilicon() {
		t.Skip("live native Silicon unavailable")
	}

	weakSrc := `package synth_mut

func max_two(a i64, b i64) i64
    requires a >= 0 && a <= 1000 && b >= 0 && b <= 1000
    ensures result >= 0
{
    if a >= b {
        return a
    }
    return b
}
`
	res, err := runProveAssistSource("synth_mut.ao", weakSrc, ProveAssistOptions{
		Backend:       "silicon",
		MutateSuggest: true,
		MutateLimit:   10,
	})
	if err != nil {
		t.Fatalf("runProveAssistSource(--mutate-suggest): %v", err)
	}
	t.Logf("Mutation-guided suggest (%dms): kill_rate %.1f%% -> %.1f%%, suggested=%+v\nDiff:\n%s",
		res.ElapsedMS, res.BaselineKillRate, res.ImprovedKillRate, res.EnsuresSuggested, res.UnifiedDiff)

	if !res.VerifiedBefore || !res.VerifiedAfter {
		t.Fatalf("expected verified_before=true && verified_after=true, got before=%t after=%t", res.VerifiedBefore, res.VerifiedAfter)
	}
	if len(res.EnsuresSuggested) == 0 {
		t.Fatalf("expected at least 1 verified ensures suggestion for weak max_two spec")
	}
	if res.ImprovedKillRate <= res.BaselineKillRate {
		t.Fatalf("expected improved kill rate > baseline kill rate, got %.1f%% -> %.1f%%", res.BaselineKillRate, res.ImprovedKillRate)
	}
}

// Phase 16.3: MCP `aion_viper_assist` + LSP `textDocument/codeAction` Quick-Fix & `aion.viperAssistFn`.
func TestMCPViperAssistAndLSPCodeActionQuickFix(t *testing.T) {
	// 1. MCP tools/list exposes `aion_viper_assist`
	pol := defaultSandboxPolicy()
	listReq := &mcpRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "tools/list"}
	listResp := handleMCPRequest(listReq, pol)
	if listResp == nil || listResp.Error != nil {
		t.Fatalf("tools/list failed: %+v", listResp)
	}
	listRaw, _ := json.Marshal(listResp.Result)
	if !strings.Contains(string(listRaw), `"aion_viper_assist"`) {
		t.Fatalf("tools/list missing aion_viper_assist: %s", string(listRaw))
	}

	// 2. LSP textDocument/codeAction returns Quick-Fix CodeActions on loop/contracted functions
	src := `package lsp_assist

func count_up(n i64) i64
    requires n >= 0 && n <= 1000
    ensures result == n
{
    var i i64 = 0
    for i < n {
        i = i + 1
    }
    return i
}
`
	wsRoot := t.TempDir()
	srv := &LSPServer{ws: newLSPWorkspace(wsRoot)}
	docPath := wsRoot + "/lsp_assist.ao"
	doc := srv.ws.OpenOrUpdateDoc(docPath, src, 1, true)
	caParams, _ := json.Marshal(map[string]any{
		"textDocument": map[string]any{"uri": doc.URI},
		"range": map[string]any{
			"start": map[string]any{"line": 7, "character": 4},
			"end":   map[string]any{"line": 7, "character": 10},
		},
	})
	actions := srv.handleCodeAction(caParams)
	if len(actions) < 2 {
		t.Fatalf("expected >=2 Quick-Fix CodeActions for loop+contract fn, got %+v", actions)
	}
	foundLoopFix := false
	foundMutFix := false
	for _, a := range actions {
		if strings.Contains(a.Title, "Synthesize Viper loop invariants") && a.Command != nil && a.Command.Command == "aion.viperAssistFn" {
			foundLoopFix = true
		}
		if strings.Contains(a.Title, "Strengthen ensures") && a.Command != nil && a.Command.Command == "aion.viperAssistFn" {
			foundMutFix = true
		}
	}
	if !foundLoopFix || !foundMutFix {
		t.Fatalf("missing expected Quick-Fix actions: %+v", actions)
	}

	if !hasLiveNativeSilicon() {
		t.Skip("live native Silicon unavailable for MCP/LSP execute smoke")
	}

	// 3. Live MCP `aion_viper_assist` call
	argsJSON, _ := json.Marshal(map[string]any{"code": src, "fn": "count_up"})
	callParams, _ := json.Marshal(map[string]any{"name": "aion_viper_assist", "arguments": json.RawMessage(argsJSON)})
	callResp := handleMCPRequest(&mcpRequest{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: "tools/call", Params: callParams}, pol)
	if callResp == nil || callResp.Error != nil {
		t.Fatalf("MCP aion_viper_assist failed: %+v", callResp)
	}
	resMap, _ := callResp.Result.(map[string]any)
	if isErr, _ := resMap["isError"].(bool); isErr {
		t.Fatalf("MCP aion_viper_assist returned isError=true: %+v", resMap)
	}

	// 4. Live LSP workspace/executeCommand `aion.viperAssistFn`
	execParams, _ := json.Marshal(map[string]any{
		"command":   "aion.viperAssistFn",
		"arguments": []any{doc.URI, "count_up", false},
	})
	execRes := srv.handleExecuteCommand(execParams)
	if ok, _ := execRes["ok"].(bool); !ok {
		t.Fatalf("LSP executeCommand(aion.viperAssistFn) failed: %+v", execRes)
	}
	if diff, _ := execRes["unified_diff"].(string); !strings.Contains(diff, "invariant ") {
		t.Fatalf("expected synthesized invariant in LSP diff, got: %q", diff)
	}
}
