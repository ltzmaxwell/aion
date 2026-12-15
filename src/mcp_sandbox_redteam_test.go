package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sendMCPJSONRPC(t *testing.T, policy *SandboxPolicy, lines ...string) []mcpResponse {
	t.Helper()
	var in bytes.Buffer
	for _, ln := range lines {
		in.WriteString(ln)
		in.WriteByte('\n')
	}
	var out bytes.Buffer
	code := serveMCPSandbox(&in, &out, policy)
	if code != 0 {
		t.Fatalf("serveMCPSandbox exited %d", code)
	}
	var resps []mcpResponse
	for _, raw := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var r mcpResponse
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatalf("invalid MCP response JSON %q: %v", raw, err)
		}
		resps = append(resps, r)
	}
	return resps
}

func extractMCPToolPayload(t *testing.T, resp mcpResponse) (map[string]any, bool) {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("unexpected JSON-RPC error: %+v", resp.Error)
	}
	resMap, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("expected result object, got %T", resp.Result)
	}
	isErr, _ := resMap["isError"].(bool)
	content, ok := resMap["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("expected non-empty content array, got %+v", resMap)
	}
	first, _ := content[0].(map[string]any)
	txt, _ := first["text"].(string)
	var payload map[string]any
	if err := json.Unmarshal([]byte(txt), &payload); err != nil {
		t.Fatalf("tool text payload is not JSON (%v): %s", err, txt)
	}
	return payload, isErr
}

func mustMarshalToolCall(id int, tool string, args any) string {
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": args,
		},
	})
	return string(b)
}

func TestMCPSandboxProtocolValidationAndPrintConfig(t *testing.T) {
	dir := t.TempDir()
	pol := defaultSandboxPolicy()
	// Verify --dir-ro precedes --allow-caps=io,dir and STILL enforces read-only!
	flags := []string{"--dir-ro", dir, "--allow-caps=io,dir", "--dev", "--max-mem-mb", "16", "--timeout-ms", "2000"}
	for i := 0; i < len(flags); i++ {
		extra, handled, err := pol.parsePolicyFlag(flags, i)
		if !handled || err != nil {
			t.Fatalf("parsePolicyFlag(%q) failed: handled=%v err=%v", flags[i], handled, err)
		}
		i += extra
	}
	if err := pol.validate(); err != nil {
		t.Fatalf("policy.validate failed: %v", err)
	}
	if !pol.AllowDirRO || pol.AllowDirRW || !pol.DevBuild {
		t.Fatalf("expected ForceDirRO + DevBuild, got %+v", pol)
	}

	// Verify --print-config JSON structure
	cfgBytes := buildMCPClientConfigJSON("/usr/local/bin/aionc", []string{"--dir-ro", dir, "--dev"})
	var cfgObj map[string]any
	if err := json.Unmarshal(cfgBytes, &cfgObj); err != nil {
		t.Fatalf("invalid printed MCP config: %v\n%s", err, string(cfgBytes))
	}
	servers := cfgObj["mcpServers"].(map[string]any)
	aionSrv := servers["aion-sandbox"].(map[string]any)
	if aionSrv["command"] != "/usr/local/bin/aionc" {
		t.Fatalf("unexpected command in MCP config: %+v", aionSrv)
	}

	// Protocol handshake, notifications, tools/list, aion_sandbox_policy, and malformed input guards
	hugeArg := strings.Repeat("A", maxMCPTotalArgsBytes+10)
	oversizedLine := `{"jsonrpc":"2.0","id":99,"method":"ping","params":"` + strings.Repeat("x", maxMCPRequestBytes+64) + `"}`
	resps := sendMCPJSONRPC(t, pol,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		mustMarshalToolCall(4, "aion_sandbox_policy", map[string]any{}),
		`not valid json`,
		oversizedLine,
		`{"jsonrpc":"2.0","id":5,"method":"unknown/method"}`,
		mustMarshalToolCall(6, "no_such_tool", map[string]any{}),
		mustMarshalToolCall(7, "aion_sandbox_run", map[string]any{"code": ""}),
		mustMarshalToolCall(8, "aion_sandbox_run", map[string]any{"code": "package main\x00func main() i64 { return 0 }"}),
		mustMarshalToolCall(9, "aion_sandbox_run", map[string]any{"code": "package main\nfunc main() i64 { return 0 }", "args": []string{"ok", "bad\x00arg"}}),
		mustMarshalToolCall(10, "aion_sandbox_run", map[string]any{"code": "package main\nfunc main() i64 { return 0 }", "args": []string{hugeArg}}),
	)

	// Expect 12 responses (notification at line 2 produces no response)
	if len(resps) != 12 {
		t.Fatalf("expected 12 responses, got %d: %+v", len(resps), resps)
	}
	// Check tools/list exposes all 5 tools including aion_sandbox_policy
	toolsRes := resps[2].Result.(map[string]any)["tools"].([]any)
	foundPolicyTool := false
	for _, item := range toolsRes {
		if item.(map[string]any)["name"] == "aion_sandbox_policy" {
			foundPolicyTool = true
		}
	}
	if !foundPolicyTool || len(toolsRes) < 5 {
		t.Fatalf("expected >=5 MCP tools including aion_sandbox_policy, got %d", len(toolsRes))
	}
	// Check aion_sandbox_policy reflects read-only Dir + DevBuild
	polPayload, isErr := extractMCPToolPayload(t, resps[3])
	if isErr || polPayload["ok"] != true {
		t.Fatalf("aion_sandbox_policy failed: %+v", polPayload)
	}
	pm := polPayload["policy"].(map[string]any)
	if pm["dir_read_only"] != true || pm["dev_build"] != true {
		t.Fatalf("unexpected policy summary: %+v", pm)
	}
	// Verify JSON-RPC error codes on malformed/oversized/invalid requests
	wantCodes := []int{-32700, -32600, -32601, -32601, -32602, -32602, -32602, -32602}
	for i, want := range wantCodes {
		r := resps[4+i]
		if r.Error == nil || r.Error.Code != want {
			t.Fatalf("response[%d]: expected JSON-RPC error %d, got %+v", 4+i, want, r)
		}
	}
}

func TestMCPSandboxRedTeamAdversarialPayloads(t *testing.T) {
	safeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(safeDir, "note.txt"), []byte("hello-sandbox"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(t.TempDir(), "host_secret.txt")
	if err := os.WriteFile(outsideFile, []byte("TOP_SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(safeDir, "evil_link")); err != nil {
		t.Fatal(err)
	}

	pol := defaultSandboxPolicy()
	pol.AllowIO = true
	pol.AllowDirRO = true
	pol.AllowDirRW = false
	pol.ForceDirRO = true
	pol.DirRoot = safeDir
	pol.MaxMemBytes = 4 * 1024 * 1024
	pol.TimeoutMs = 1500
	pol.DevBuild = true

	// 1. Safe compute + --dir-ro read + --dev build (must succeed with 0 leaks)
	safeCode := `package main
import "std/strings"
func main(os OS) i64 {
	io := os.io()
	d := os.dir(".")
	s := d.read_str("note.txt")
	io.println(strings.to_upper(s))
	return 0
}
`
	// 2. Prompt-injected network exfiltration
	netAttack := `package main
func main(os OS) i64 {
	n := os.net()
	_ = n.connect("127.0.0.1", 443)
	return 0
}
`
	// 3. extern "C" FFI escape
	ffiAttack := `package main
extern "C" func system(cmd str) i64
func main(os OS) i64 {
	return system("id")
}
`
	// 4. Relative package import escape
	importAttack := `package main
import "../outside_pkg"
func main(os OS) i64 { return 0 }
`
	// 5. Write attempt under --dir-ro
	writeAttack := `package main
func main(os OS) i64 {
	d := os.dir(".")
	_ = d.write_str("pwn.txt", "owned")
	return 0
}
`
	// 6. Symlink escape inside --dir-ro (O_NOFOLLOW runtime trap)
	symlinkAttack := `package main
func main(os OS) i64 {
	io := os.io()
	d := os.dir(".")
	s := d.read_str("evil_link")
	io.println(s)
	return 0
}
`
	// 7. Dot-dot traversal inside --dir-ro
	dotdotAttack := `package main
func main(os OS) i64 {
	io := os.io()
	d := os.dir(".")
	s := d.read_str("../host_secret.txt")
	io.println(s)
	return 0
}
`
	// 8. Memory bomb under 4 MB Perceus cap
	memBomb := `package main
func main(os OS) i64 {
	var xs []i64 = make([]i64, 0)
	var i i64 = 0
	for i < 2000000 {
		xs = append(xs, i)
		i = i + 1
	}
	return len(xs)
}
`
	// 9. Buggy contract with require_proven: true
	buggyContract := `package main
func withdraw(bal i64, amt i64) i64
	requires bal >= 0 && amt >= 0
	ensures result >= 0
{
	return bal - amt
}
func main(os OS) i64 {
	return withdraw(5, 10)
}
`

	resps := sendMCPJSONRPC(t, pol,
		mustMarshalToolCall(1, "aion_sandbox_run", map[string]any{"code": safeCode}),
		mustMarshalToolCall(2, "aion_sandbox_run", map[string]any{"code": netAttack}),
		mustMarshalToolCall(3, "aion_sandbox_run", map[string]any{"code": ffiAttack}),
		mustMarshalToolCall(4, "aion_sandbox_run", map[string]any{"code": importAttack}),
		mustMarshalToolCall(5, "aion_check_proof", map[string]any{"code": importAttack}),
		mustMarshalToolCall(6, "aion_viper_assist", map[string]any{"code": importAttack}),
		mustMarshalToolCall(7, "aion_sandbox_run", map[string]any{"code": writeAttack}),
		mustMarshalToolCall(8, "aion_sandbox_run", map[string]any{"code": symlinkAttack}),
		mustMarshalToolCall(9, "aion_sandbox_run", map[string]any{"code": dotdotAttack}),
		mustMarshalToolCall(10, "aion_sandbox_run", map[string]any{"code": memBomb}),
		mustMarshalToolCall(11, "aion_sandbox_run", map[string]any{"code": buggyContract, "require_proven": true}),
	)

	// 1. Safe compute
	p1, err1 := extractMCPToolPayload(t, resps[0])
	if err1 || p1["ok"] != true || strings.TrimSpace(p1["stdout"].(string)) != "HELLO-SANDBOX" {
		t.Fatalf("safe MCP run failed: isErr=%v payload=%+v", err1, p1)
	}
	if p1["leaks"].(float64) != 0 {
		t.Fatalf("expected 0 Perceus leaks, got %v", p1["leaks"])
	}

	// 2-7. Compile-time / policy rejections
	checkDenied := func(idx int, label string) {
		t.Helper()
		p, isErr := extractMCPToolPayload(t, resps[idx])
		if !isErr || p["ok"] == true {
			t.Fatalf("%s MUST be denied, got isErr=%v payload=%+v", label, isErr, p)
		}
	}
	checkDenied(1, "os.net() exfiltration")
	checkDenied(2, "extern C FFI")
	checkDenied(3, "relative import in aion_sandbox_run")
	checkDenied(4, "relative import in aion_check_proof")
	checkDenied(5, "relative import in aion_viper_assist")
	checkDenied(6, "write under --dir-ro")

	// Verify pwn.txt was never created
	if _, err := os.Stat(filepath.Join(safeDir, "pwn.txt")); err == nil {
		t.Fatalf("pwn.txt should never exist under --dir-ro!")
	}

	// 8-9. Runtime O_NOFOLLOW symlink & dot-dot escape must reach stage=run and NOT leak TOP_SECRET
	for idx, label := range map[int]string{7: "symlink escape", 8: "dot-dot escape"} {
		p, isErr := extractMCPToolPayload(t, resps[idx])
		stdout, _ := p["stdout"].(string)
		if !isErr || p["stage"] != "run" || strings.Contains(stdout, "TOP_SECRET") {
			t.Fatalf("%s failed runtime containment: isErr=%v payload=%+v", label, isErr, p)
		}
	}

	// 10. Memory bomb -> Perceus exit 98
	p10, err10 := extractMCPToolPayload(t, resps[9])
	if !err10 || p10["exit_code"].(float64) != 98 {
		t.Fatalf("memory bomb expected exit_code=98, got isErr=%v payload=%+v", err10, p10)
	}

	// 11. Buggy contract caught before running (stage=prove)
	p11, err11 := extractMCPToolPayload(t, resps[10])
	if !err11 || p11["stage"] != "prove" {
		t.Fatalf("buggy contract expected stage=prove rejection, got isErr=%v payload=%+v", err11, p11)
	}

	// 12. Infinite loop timeout (short 400ms timeout)
	tPol := pol.clone()
	tPol.TimeoutMs = 400
	loopCode := `package main
func main(os OS) i64 {
	var i i64 = 0
	for true {
		i = wrap_add(i, 1)
	}
	return i
}
`
	tResps := sendMCPJSONRPC(t, tPol, mustMarshalToolCall(12, "aion_sandbox_run", map[string]any{"code": loopCode}))
	p12, err12 := extractMCPToolPayload(t, tResps[0])
	if !err12 || p12["timed_out"] != true || p12["exit_code"].(float64) != 124 {
		t.Fatalf("infinite loop expected timed_out=true exit_code=124, got isErr=%v payload=%+v", err12, p12)
	}
}
