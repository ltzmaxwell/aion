package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func runMCPSandboxCLI(args []string) int {
	policy := defaultSandboxPolicy()
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--allow-caps":
			if i+1 < len(args) {
				i++
				if err := policy.applyAllowCaps(args[i]); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 2
				}
			}
		case "--dir", "--dir-ro":
			isRO := args[i] == "--dir-ro"
			if i+1 < len(args) {
				i++
				policy.DirRoot = args[i]
				if isRO {
					policy.ForceDirRO = true
					policy.AllowDirRO = true
					policy.AllowDirRW = false
				}
			}
		case "--dir-rw":
			if i+1 < len(args) {
				i++
				policy.DirRoot = args[i]
				policy.ForceDirRO = false
				policy.AllowDirRO = true
				policy.AllowDirRW = true
			}
		case "--allow-net":
			if i+1 < len(args) {
				i++
				policy.AllowNet = true
				for _, h := range strings.Split(args[i], ",") {
					if h = strings.TrimSpace(h); h != "" {
						policy.NetAllow = append(policy.NetAllow, h)
					}
				}
			}
		case "--max-mem-mb":
			if i+1 < len(args) {
				i++
				mb, err := strconv.ParseInt(args[i], 10, 64)
				if err != nil || mb < 1 {
					fmt.Fprintf(os.Stderr, "invalid --max-mem-mb %q\n", args[i])
					return 2
				}
				policy.MaxMemBytes = mb * 1024 * 1024
			}
		case "--timeout-ms":
			if i+1 < len(args) {
				i++
				ms, err := strconv.ParseInt(args[i], 10, 64)
				if err != nil || ms < 1 {
					fmt.Fprintf(os.Stderr, "invalid --timeout-ms %q\n", args[i])
					return 2
				}
				policy.TimeoutMs = ms
			}
		case "--require-proven":
			policy.RequireProven = true
		default:
			if strings.HasPrefix(args[i], "--allow-caps=") {
				if err := policy.applyAllowCaps(strings.TrimPrefix(args[i], "--allow-caps=")); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 2
				}
			} else if strings.HasPrefix(args[i], "--dir=") {
				policy.DirRoot = strings.TrimPrefix(args[i], "--dir=")
			} else if strings.HasPrefix(args[i], "--dir-ro=") {
				policy.DirRoot = strings.TrimPrefix(args[i], "--dir-ro=")
				policy.ForceDirRO = true
				policy.AllowDirRO = true
				policy.AllowDirRW = false
			} else if strings.HasPrefix(args[i], "--dir-rw=") {
				policy.DirRoot = strings.TrimPrefix(args[i], "--dir-rw=")
				policy.ForceDirRO = false
				policy.AllowDirRO = true
				policy.AllowDirRW = true
			}
		}
	}
	return serveMCPSandbox(os.Stdin, os.Stdout, policy)
}

func serveMCPSandbox(in io.Reader, out io.Writer, policy *SandboxPolicy) int {
	reader := bufio.NewReader(in)
	enc := json.NewEncoder(out)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				var req mcpRequest
				if jerr := json.Unmarshal([]byte(trimmed), &req); jerr != nil {
					_ = enc.Encode(mcpResponse{
						JSONRPC: "2.0",
						Error:   &mcpError{Code: -32700, Message: "parse error: " + jerr.Error()},
					})
				} else {
					if resp := handleMCPRequest(&req, policy); resp != nil {
						_ = enc.Encode(resp)
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return 0
			}
			fmt.Fprintln(os.Stderr, "mcp-sandbox read error:", err)
			return 1
		}
	}
}

func handleMCPRequest(req *mcpRequest, policy *SandboxPolicy) *mcpResponse {
	// Notifications have no ID and expect no response.
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	switch req.Method {
	case "initialize":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "aion-sandbox",
					"version": "0.8.0",
				},
			},
		}
	case "notifications/initialized":
		if isNotification {
			return nil
		}
		return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "ping":
		return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": []map[string]any{
					{
						"name":        "aion_sandbox_run",
						"description": "Compile, formally verify, and execute Aion (.ao) code natively inside Aion's zero-Docker capability sandbox. Returns stdout, Perceus leak count, elided checks, or structured SMT counterexamples.",
						"inputSchema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"code": map[string]any{
									"type":        "string",
									"description": "Complete Aion (.ao) source code (package main with func main(os OS) i64).",
								},
								"args": map[string]any{
									"type":        "array",
									"items":       map[string]any{"type": "string"},
									"description": "Optional CLI arguments passed to the sandboxed binary.",
								},
								"require_proven": map[string]any{
									"type":        "boolean",
									"description": "If true, refuse to run unless all contracts are statically proven.",
								},
							},
							"required": []string{"code"},
						},
					},
					{
						"name":        "aion_check_proof",
						"description": "Typecheck, capability-check, and formally prove Aion (.ao) code without executing it. Returns proven obligations, proof-elision stats, or structured SMT counterexamples.",
						"inputSchema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"code": map[string]any{
									"type":        "string",
									"description": "Aion (.ao) source code to verify.",
								},
							},
							"required": []string{"code"},
						},
					},
				},
			},
		}
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "invalid params: " + err.Error()}}
		}
		switch params.Name {
		case "aion_sandbox_run":
			var a struct {
				Code          string   `json:"code"`
				Args          []string `json:"args"`
				RequireProven bool     `json:"require_proven"`
			}
			if err := json.Unmarshal(params.Arguments, &a); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "invalid arguments: " + err.Error()}}
			}
			pCopy := *policy
			if a.RequireProven {
				pCopy.RequireProven = true
			}
			td, err := os.MkdirTemp("", "aion_mcp_*")
			if err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32603, Message: err.Error()}}
			}
			aoPath := filepath.Join(td, "agent.ao")
			_ = os.WriteFile(aoPath, []byte(a.Code), 0o644)
			res := executeSandboxed(aoPath, &pCopy, a.Args, nil)
			_ = os.RemoveAll(td)
			b, _ := json.MarshalIndent(res, "", "  ")
			return &mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": string(b)},
					},
					"isError": !res.OK,
				},
			}
		case "aion_check_proof":
			var a struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(params.Arguments, &a); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "invalid arguments: " + err.Error()}}
			}
			res := runMCPCheckProof(a.Code, policy)
			b, _ := json.MarshalIndent(res, "", "  ")
			okVal, _ := res["ok"].(bool)
			return &mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": string(b)},
					},
					"isError": !okVal,
				},
			}
		default:
			return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32601, Message: "unknown tool: " + params.Name}}
		}
	default:
		if isNotification {
			return nil
		}
		return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32601, Message: "method not found: " + req.Method}}
	}
}

func runMCPCheckProof(code string, policy *SandboxPolicy) map[string]any {
	td, err := os.MkdirTemp("", "aion_mcp_chk_*")
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	defer os.RemoveAll(td)
	aoPath := filepath.Join(td, "check.ao")
	if err := os.WriteFile(aoPath, []byte(code), 0o644); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	prevStrict := strictCapsFlag
	prevPolicy := activeSandboxPolicy
	strictCapsFlag = true
	activeSandboxPolicy = policy
	defer func() {
		strictCapsFlag = prevStrict
		activeSandboxPolicy = prevPolicy
	}()

	autoCerts, cleanDeps, d, err := autoProveDepsWithCache(aoPath, nil, "")
	if err != nil {
		return map[string]any{"ok": false, "stage": "load", "error": err.Error()}
	}
	defer cleanDeps()
	if d != nil {
		return map[string]any{"ok": false, "stage": "check", "diagnostic": d}
	}

	u, diag, err := loadUnit(aoPath, autoCerts)
	if err != nil {
		return map[string]any{"ok": false, "stage": "load", "error": err.Error()}
	}
	if diag != nil {
		return map[string]any{"ok": false, "stage": "load", "diagnostic": diag}
	}
	if d := checkFile(u.File); d != nil {
		return map[string]any{"ok": false, "stage": "check", "diagnostic": d}
	}
	obs, d := proveFile(u.File)
	if d != nil {
		return map[string]any{"ok": false, "stage": "prove", "diagnostic": d}
	}
	proven, unknown := 0, 0
	for _, o := range obs {
		if o.Status == "proven" {
			proven++
		} else {
			unknown++
		}
	}
	var elisions ProofElisionStats
	if u.File.Elisions != nil {
		elisions = u.File.Elisions.SummaryStats()
	}
	return map[string]any{
		"ok":            true,
		"stage":         "prove",
		"proven":        proven,
		"unknown":       unknown,
		"obligations":   obs,
		"elided_checks": elisions,
	}
}
