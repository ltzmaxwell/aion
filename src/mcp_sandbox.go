package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxMCPRequestBytes   = 2 * 1024 * 1024 // 2 MiB max JSON-RPC line
	maxMCPSourceBytes    = 1 * 1024 * 1024 // 1 MiB max Aion source code payload
	maxMCPArgsCount      = 128
	maxMCPTotalArgsBytes = 64 * 1024 // 64 KiB total CLI argument payload
)

func validateMCPCode(code string) error {
	if strings.TrimSpace(code) == "" {
		return fmt.Errorf("source code must not be empty")
	}
	if len(code) > maxMCPSourceBytes {
		return fmt.Errorf("source code exceeds max size (%d bytes)", maxMCPSourceBytes)
	}
	if strings.IndexByte(code, 0) >= 0 {
		return fmt.Errorf("source code must not contain NUL bytes")
	}
	return nil
}

func validateMCPArgs(args []string) error {
	if len(args) > maxMCPArgsCount {
		return fmt.Errorf("args count exceeds max (%d)", maxMCPArgsCount)
	}
	total := 0
	for i, a := range args {
		if strings.IndexByte(a, 0) >= 0 {
			return fmt.Errorf("args[%d] must not contain NUL bytes", i)
		}
		total += len(a)
		if total > maxMCPTotalArgsBytes {
			return fmt.Errorf("total args size exceeds max (%d bytes)", maxMCPTotalArgsBytes)
		}
	}
	return nil
}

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

func buildMCPClientConfigJSON(aioncPath string, forwardedArgs []string) []byte {
	mcpArgs := append([]string{"mcp-sandbox"}, forwardedArgs...)
	cfg := map[string]any{
		"mcpServers": map[string]any{
			"aion-sandbox": map[string]any{
				"command": aioncPath,
				"args":    mcpArgs,
			},
		},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return b
}

func runMCPSandboxCLI(args []string) int {
	policy := defaultSandboxPolicy()
	printConfig := false
	var forwarded []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--print-config" {
			printConfig = true
			continue
		}
		if args[i] == "-h" || args[i] == "--help" {
			fmt.Println("usage: aionc mcp-sandbox [--allow-caps=io,dir-ro] [--dir <path>] [--dir-ro <path>] [--allow-net host:port] [--max-mem-mb 64] [--timeout-ms 5000] [--dev] [--require-proven] [--print-config]")
			return 0
		}
		extra, handled, err := policy.parsePolicyFlag(args, i)
		if handled {
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			for j := i; j <= i+extra && j < len(args); j++ {
				forwarded = append(forwarded, args[j])
			}
			i += extra
			continue
		}
		fmt.Fprintf(os.Stderr, "unknown mcp-sandbox flag %q\n", args[i])
		return 2
	}
	if err := policy.validate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if printConfig {
		exe, err := os.Executable()
		if err != nil || exe == "" {
			exe = "aionc"
		}
		if realExe, err := filepath.EvalSymlinks(exe); err == nil {
			exe = realExe
		}
		// Resolve relative --dir / --dir-ro / --dir-rw paths in printed config so Claude Code / Cursor can launch from any cwd.
		for i := 0; i < len(forwarded); i++ {
			switch forwarded[i] {
			case "--dir", "--dir-ro", "--dir-rw":
				if i+1 < len(forwarded) {
					if abs, err := filepath.Abs(forwarded[i+1]); err == nil {
						forwarded[i+1] = abs
					}
					i++
				}
			default:
				for _, pref := range []string{"--dir=", "--dir-ro=", "--dir-rw="} {
					if strings.HasPrefix(forwarded[i], pref) {
						if abs, err := filepath.Abs(strings.TrimPrefix(forwarded[i], pref)); err == nil {
							forwarded[i] = pref + abs
						}
					}
				}
			}
		}
		fmt.Println(string(buildMCPClientConfigJSON(exe, forwarded)))
		return 0
	}
	return serveMCPSandbox(os.Stdin, os.Stdout, policy)
}

// errMCPLineTooLong ends a session whose request line goes on past mcpLineHardLimit.
var errMCPLineTooLong = errors.New("request line exceeds the hard limit; closing the session")

// An oversized line is skipped so the session can go on, but only up to this many bytes.
func mcpLineHardLimit(maxBytes int) int { return 32 * maxBytes }

// redactHostPaths hides the host's temp folder, which names the user, in tool output.
func redactHostPaths(s string) string {
	tmp := filepath.Clean(os.TempDir())
	roots := []string{tmp}
	if real, err := filepath.EvalSymlinks(tmp); err == nil && real != tmp {
		roots = append(roots, real)
	}
	sort.Slice(roots, func(i, j int) bool { return len(roots[i]) > len(roots[j]) })
	for _, r := range roots {
		if len(r) > 1 {
			s = strings.ReplaceAll(s, r, "$TMPDIR")
		}
	}
	return s
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, bool, error) {
	var buf bytes.Buffer
	exceeded := false
	total := 0
	for {
		frag, isPrefix, err := r.ReadLine()
		total += len(frag)
		if isPrefix && err == nil && total > mcpLineHardLimit(maxBytes) {
			return nil, true, errMCPLineTooLong
		}
		if !exceeded {
			if buf.Len()+len(frag) > maxBytes {
				exceeded = true
			} else {
				buf.Write(frag)
			}
		}
		if err != nil {
			return buf.Bytes(), exceeded, err
		}
		if !isPrefix {
			return buf.Bytes(), exceeded, nil
		}
	}
}

func serveMCPSandbox(in io.Reader, out io.Writer, policy *SandboxPolicy) int {
	reader := bufio.NewReaderSize(in, 64*1024)
	enc := json.NewEncoder(out)
	for {
		line, exceeded, err := readBoundedLine(reader, maxMCPRequestBytes)
		if exceeded {
			_ = enc.Encode(mcpResponse{
				JSONRPC: "2.0",
				Error:   &mcpError{Code: -32600, Message: fmt.Sprintf("request exceeds max size (%d bytes)", maxMCPRequestBytes)},
			})
		} else if len(line) > 0 {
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
					"version": "0.1.0",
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
					{
						"name":        "aion_viper_verify",
						"description": "Verify Aion (.ao) code via Aion's standalone native Viper IVL Tier-2 frontend (Silicon / Carbon / dual-backend) with overflow, bounds, vacuity, Strict-AI, Z3 counterexamples, and optional native AST spec mutation testing.",
						"inputSchema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"code": map[string]any{
									"type":        "string",
									"description": "Aion (.ao) source code to formally verify with Viper.",
								},
								"fn": map[string]any{
									"type":        "string",
									"description": "Optional comma-separated function names to verify.",
								},
								"backend": map[string]any{
									"type":        "string",
									"enum":        []string{"silicon", "carbon", "both"},
									"description": "Viper backend: 'silicon' (default), 'carbon', or 'both'.",
								},
								"mutate": map[string]any{
									"type":        "boolean",
									"description": "If true, also run reversible Aion AST mutation testing to measure spec strength (kill rate).",
								},
								"mutate_limit": map[string]any{
									"type":        "integer",
									"description": "Maximum number of mutants to evaluate when mutate=true (default 10, max 30).",
								},
							},
							"required": []string{"code"},
						},
					},
					{
						"name":        "aion_viper_assist",
						"description": "Automatically synthesize solver-verified Houdini loop invariants and optional mutation-guided `ensures` strengthenings for Aion (.ao) code, returning verified suggestions, patched source, and a unified diff.",
						"inputSchema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"code": map[string]any{
									"type":        "string",
									"description": "Aion (.ao) source code to synthesize loop invariants or stronger ensures for.",
								},
								"fn": map[string]any{
									"type":        "string",
									"description": "Optional comma-separated function names to assist.",
								},
								"mutate_suggest": map[string]any{
									"type":        "boolean",
									"description": "If true, also suggest solver-verified `ensures` clauses that kill surviving AST mutants.",
								},
								"mutate_limit": map[string]any{
									"type":        "integer",
									"description": "Maximum mutants to evaluate when mutate_suggest=true (default 12, max 30).",
								},
							},
							"required": []string{"code"},
						},
					},
					{
						"name":        "aion_sandbox_policy",
						"description": "Inspect the active host-configured capability allowlist, directory confinement, memory/timeout caps, and compile mode for this sandbox session (read-only; cannot escalate privileges).",
						"inputSchema": map[string]any{
							"type":       "object",
							"properties": map[string]any{},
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
		case "aion_sandbox_policy":
			b, _ := json.MarshalIndent(map[string]any{
				"ok":     true,
				"policy": policy.summaryMap(),
			}, "", "  ")
			return &mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": string(b)},
					},
					"isError": false,
				},
			}
		case "aion_sandbox_run":
			var a struct {
				Code          string   `json:"code"`
				Args          []string `json:"args"`
				RequireProven bool     `json:"require_proven"`
			}
			if err := json.Unmarshal(params.Arguments, &a); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "invalid arguments: " + err.Error()}}
			}
			if err := validateMCPCode(a.Code); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: err.Error()}}
			}
			if err := validateMCPArgs(a.Args); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: err.Error()}}
			}
			pCopy := policy.clone()
			if a.RequireProven {
				pCopy.RequireProven = true
			}
			td, err := os.MkdirTemp("", "aion_mcp_*")
			if err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32603, Message: err.Error()}}
			}
			aoPath := filepath.Join(td, "agent.ao")
			_ = os.WriteFile(aoPath, []byte(a.Code), 0o644)
			res := executeSandboxed(aoPath, pCopy, a.Args, nil)
			_ = os.RemoveAll(td)
			b, _ := json.MarshalIndent(res, "", "  ")
			return &mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": redactHostPaths(string(b))},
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
			if err := validateMCPCode(a.Code); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: err.Error()}}
			}
			res := runMCPCheckProof(a.Code, policy.clone())
			b, _ := json.MarshalIndent(res, "", "  ")
			okVal, _ := res["ok"].(bool)
			return &mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": redactHostPaths(string(b))},
					},
					"isError": !okVal,
				},
			}
		case "aion_viper_verify":
			var a struct {
				Code        string `json:"code"`
				Fn          string `json:"fn"`
				Backend     string `json:"backend"`
				Mutate      bool   `json:"mutate"`
				MutateLimit int    `json:"mutate_limit"`
			}
			if err := json.Unmarshal(params.Arguments, &a); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "invalid arguments: " + err.Error()}}
			}
			if err := validateMCPCode(a.Code); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: err.Error()}}
			}
			backend := strings.TrimSpace(a.Backend)
			if backend == "" {
				backend = "silicon"
			}
			if backend != "silicon" && backend != "carbon" && backend != "both" {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: fmt.Sprintf("invalid backend %q (must be silicon, carbon, or both)", backend)}}
			}
			mutLimit := a.MutateLimit
			if a.Mutate {
				if mutLimit <= 0 {
					mutLimit = 10
				}
				if mutLimit > 30 {
					return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "mutate_limit exceeds max (30)"}}
				}
			}
			res := runMCPViperVerify(a.Code, a.Fn, backend, a.Mutate, mutLimit, policy.clone())
			b, _ := json.MarshalIndent(res, "", "  ")
			okVal, _ := res["ok"].(bool)
			return &mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": redactHostPaths(string(b))},
					},
					"isError": !okVal,
				},
			}
		case "aion_viper_assist":
			var a struct {
				Code          string `json:"code"`
				Fn            string `json:"fn"`
				MutateSuggest bool   `json:"mutate_suggest"`
				MutateLimit   int    `json:"mutate_limit"`
			}
			if err := json.Unmarshal(params.Arguments, &a); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "invalid arguments: " + err.Error()}}
			}
			if err := validateMCPCode(a.Code); err != nil {
				return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: err.Error()}}
			}
			mutLimit := a.MutateLimit
			if a.MutateSuggest {
				if mutLimit <= 0 {
					mutLimit = 12
				}
				if mutLimit > 30 {
					return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "mutate_limit exceeds max (30)"}}
				}
			}
			res := runMCPViperAssist(a.Code, a.Fn, a.MutateSuggest, mutLimit, policy.clone())
			b, _ := json.MarshalIndent(res, "", "  ")
			okVal, _ := res["ok"].(bool)
			return &mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": redactHostPaths(string(b))},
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

	// Same whole-build deadline as aion_sandbox_run, z3 queries included.
	limit := sandboxBuildTimeout(policy)
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	timedOut := func(stage string) map[string]any {
		if ctx.Err() == nil {
			return nil
		}
		msg := fmt.Sprintf("proof check exceeded the sandbox build timeout (%v)", limit)
		return map[string]any{"ok": false, "stage": stage, "error_code": "E108_SANDBOX_TIMEOUT", "message": msg, "error": msg}
	}

	autoCerts, cleanDeps, d, err := autoProveDepsCtx(ctx, aoPath, nil, "", nil)
	defer cleanDeps()
	if r := timedOut("load"); r != nil {
		return r
	}
	if err != nil {
		return map[string]any{"ok": false, "stage": "load", "error": err.Error()}
	}
	if d != nil {
		return map[string]any{"ok": false, "stage": "check", "diagnostic": d}
	}

	u, diag, err := loadUnit(aoPath, autoCerts)
	if r := timedOut("load"); r != nil {
		return r
	}
	if err != nil {
		return map[string]any{"ok": false, "stage": "load", "error": err.Error()}
	}
	if diag != nil {
		return map[string]any{"ok": false, "stage": "load", "diagnostic": diag}
	}
	d = checkFile(u.File)
	if r := timedOut("check"); r != nil {
		return r
	}
	if d != nil {
		return map[string]any{"ok": false, "stage": "check", "diagnostic": d}
	}
	obs, d := proveFileCtx(ctx, u.File)
	if r := timedOut("prove"); r != nil {
		return r
	}
	if d == nil {
		d = refuseNopanic(u.File)
	}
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
	if policy != nil && policy.RequireProven && unknown > 0 {
		unprovenDiag := &Diagnostic{
			ErrorCode:     "E305_CERT_UNPROVEN",
			File:          aoPath,
			Message:       fmt.Sprintf("sandbox policy requires 100%% proven contracts (--require-proven), but %d obligation(s) remained unproven", unknown),
			SuggestedEdit: "strengthen preconditions/invariants or discharge obligations before running under --require-proven",
		}
		return map[string]any{
			"ok":            false,
			"stage":         "prove",
			"error_code":    unprovenDiag.ErrorCode,
			"message":       unprovenDiag.Message,
			"diagnostic":    unprovenDiag,
			"proven":        proven,
			"unknown":       unknown,
			"obligations":   obs,
			"elided_checks": elisions,
		}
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

func validateMCPFnFilter(f *File, fnFilter string) (map[string]bool, *Diagnostic) {
	if strings.TrimSpace(fnFilter) == "" {
		return nil, nil
	}
	valid := map[string]bool{}
	if f != nil {
		for _, fn := range f.Funcs {
			if !fn.Imported && fn.ExternABI == "" && len(fn.TypeParams) == 0 {
				valid[fn.Name] = true
			}
		}
	}
	out := map[string]bool{}
	for _, part := range strings.Split(fnFilter, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if len(out) >= 16 {
			return nil, &Diagnostic{
				ErrorCode: "E311_VIPER_FAILED",
				File:      f.Path,
				Message:   "fn filter exceeds maximum of 16 functions",
			}
		}
		if len(p) > 128 || !valid[p] {
			return nil, &Diagnostic{
				ErrorCode:     "E311_VIPER_FAILED",
				File:          f.Path,
				Message:       fmt.Sprintf("unknown function %q in fn filter", p),
				SuggestedEdit: "pass an existing non-imported function name defined in the submitted module",
			}
		}
		out[p] = true
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func runMCPViperVerify(code, fnFilter, backend string, mutate bool, mutateLimit int, policy *SandboxPolicy) map[string]any {
	td, err := os.MkdirTemp("", "aion_mcp_viper_*")
	if err != nil {
		return map[string]any{"ok": false, "stage": "load", "error": err.Error()}
	}
	defer os.RemoveAll(td)
	aoPath := filepath.Join(td, "agent.ao")
	if err := os.WriteFile(aoPath, []byte(code), 0o644); err != nil {
		return map[string]any{"ok": false, "stage": "load", "error": err.Error()}
	}

	u, loadErr := func() (*Unit, map[string]any) {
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
			return nil, map[string]any{"ok": false, "stage": "load", "error": err.Error()}
		}
		defer cleanDeps()
		if d != nil {
			return nil, map[string]any{"ok": false, "stage": "check", "diagnostic": d}
		}

		u, diag, err := loadUnit(aoPath, autoCerts)
		if err != nil {
			return nil, map[string]any{"ok": false, "stage": "load", "error": err.Error()}
		}
		if diag != nil {
			return nil, map[string]any{"ok": false, "stage": "load", "diagnostic": diag}
		}
		if d := checkFile(u.File); d != nil {
			return nil, map[string]any{"ok": false, "stage": "check", "diagnostic": d}
		}
		return u, nil
	}()
	if loadErr != nil {
		return loadErr
	}

	onlyFns, fnDiag := validateMCPFnFilter(u.File, fnFilter)
	if fnDiag != nil {
		return map[string]any{
			"ok":         false,
			"stage":      "viper",
			"error_code": fnDiag.ErrorCode,
			"message":    fnDiag.Message,
			"diagnostic": fnDiag,
		}
	}

	vcfg := defaultViperConfig()
	vcfg.Enabled = true
	vcfg.Backend = backend
	vcfg.BackendExplicit = true
	vcfg.Incremental = true
	vcfg.Mutate = mutate
	vcfg.MutateLimit = mutateLimit
	if len(onlyFns) > 0 {
		vcfg.OnlyFns = onlyFns
	}

	type viperRes struct {
		info *ViperInfo
		diag *Diagnostic
	}
	ch := make(chan viperRes, 1)
	go func() {
		_, vi, _, vd := runViperVerify(u.File, vcfg)
		ch <- viperRes{info: vi, diag: vd}
	}()

	var vInfo *ViperInfo
	var vDiag *Diagnostic
	if policy != nil && policy.TimeoutMs > 0 {
		timer := time.NewTimer(time.Duration(policy.TimeoutMs) * time.Millisecond)
		defer timer.Stop()
		select {
		case r := <-ch:
			vInfo, vDiag = r.info, r.diag
		case <-timer.C:
			tdiag := &Diagnostic{
				ErrorCode: "E108_SANDBOX_TIMEOUT",
				File:      aoPath,
				Message:   fmt.Sprintf("viper verification exceeded sandbox timeout (%dms)", policy.TimeoutMs),
			}
			return map[string]any{
				"ok":         false,
				"stage":      "viper",
				"error_code": tdiag.ErrorCode,
				"message":    sourceNames(tdiag.Message),
				"diagnostic": tdiag,
			}
		}
	} else {
		r := <-ch
		vInfo, vDiag = r.info, r.diag
	}

	out := map[string]any{
		"ok":    vDiag == nil,
		"stage": "viper",
	}
	if vInfo != nil {
		out["verdict"] = vInfo.Verdict
		out["backend"] = vInfo.Backend
		out["verified_fns"] = vInfo.VerifiedFns
		out["not_checked_fns"] = vInfo.NotChecked
		if len(vInfo.Diagnostics) > 0 {
			out["diagnostics"] = vInfo.Diagnostics
		}
		if vInfo.Mutation != nil {
			out["mutation"] = vInfo.Mutation
		}
	}
	if vDiag != nil {
		out["error_code"] = vDiag.ErrorCode
		out["message"] = vDiag.Message
		out["diagnostic"] = vDiag
	}
	return out
}

func runMCPViperAssist(code, fnFilter string, mutateSuggest bool, mutateLimit int, policy *SandboxPolicy) map[string]any {
	td, err := os.MkdirTemp("", "aion_mcp_assist_*")
	if err != nil {
		return map[string]any{"ok": false, "stage": "load", "error": err.Error()}
	}
	defer os.RemoveAll(td)
	aoPath := filepath.Join(td, "agent.ao")
	if err := os.WriteFile(aoPath, []byte(code), 0o644); err != nil {
		return map[string]any{"ok": false, "stage": "load", "error": err.Error()}
	}

	u, loadErr := func() (*Unit, map[string]any) {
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
			return nil, map[string]any{"ok": false, "stage": "load", "error": err.Error()}
		}
		defer cleanDeps()
		if d != nil {
			return nil, map[string]any{"ok": false, "stage": "check", "diagnostic": d}
		}
		u, diag, err := loadUnit(aoPath, autoCerts)
		if err != nil {
			return nil, map[string]any{"ok": false, "stage": "load", "error": err.Error()}
		}
		if diag != nil {
			return nil, map[string]any{"ok": false, "stage": "load", "diagnostic": diag}
		}
		if d := checkFile(u.File); d != nil {
			return nil, map[string]any{"ok": false, "stage": "check", "diagnostic": d}
		}
		return u, nil
	}()
	if loadErr != nil {
		return loadErr
	}

	onlyFns, fnDiag := validateMCPFnFilter(u.File, fnFilter)
	if fnDiag != nil {
		return map[string]any{
			"ok":         false,
			"stage":      "prove-assist",
			"error_code": fnDiag.ErrorCode,
			"message":    fnDiag.Message,
			"diagnostic": fnDiag,
		}
	}

	opts := ProveAssistOptions{
		Backend:       "silicon",
		MutateSuggest: mutateSuggest,
		MutateLimit:   mutateLimit,
		OnlyFns:       onlyFns,
		SandboxOnly:   true,
	}
	if opts.OnlyFns == nil {
		opts.OnlyFns = map[string]bool{}
	}

	type assistRes struct {
		res *ProveAssistResult
		err error
	}
	ch := make(chan assistRes, 1)
	go func() {
		r, e := runProveAssistSource(aoPath, code, opts)
		ch <- assistRes{res: r, err: e}
	}()

	var res *ProveAssistResult
	if policy != nil && policy.TimeoutMs > 0 {
		assistTimeoutMs := policy.TimeoutMs
		// Multi-round Houdini + mutation synthesis needs more headroom than the default 5s
		// binary-execution budget unless the caller explicitly set --timeout-ms or lowered it.
		if !policy.TimeoutExplicit && assistTimeoutMs == 5000 {
			assistTimeoutMs = 30000
		}
		timer := time.NewTimer(time.Duration(assistTimeoutMs) * time.Millisecond)
		defer timer.Stop()
		select {
		case r := <-ch:
			res, err = r.res, r.err
		case <-timer.C:
			tdiag := &Diagnostic{
				ErrorCode: "E108_SANDBOX_TIMEOUT",
				File:      aoPath,
				Message:   fmt.Sprintf("viper prove-assist exceeded sandbox timeout (%dms)", assistTimeoutMs),
			}
			return map[string]any{
				"ok":         false,
				"stage":      "prove-assist",
				"error_code": tdiag.ErrorCode,
				"message":    sourceNames(tdiag.Message),
				"diagnostic": tdiag,
			}
		}
	} else {
		r := <-ch
		res, err = r.res, r.err
	}
	if err != nil {
		return map[string]any{"ok": false, "stage": "prove-assist", "error": err.Error()}
	}
	return map[string]any{
		"ok":                 res.VerifiedAfter,
		"stage":              "prove-assist",
		"verified_before":    res.VerifiedBefore,
		"verified_after":     res.VerifiedAfter,
		"loop_invariants":    res.LoopInvariants,
		"ensures_suggested":  res.EnsuresSuggested,
		"baseline_kill_rate": res.BaselineKillRate,
		"improved_kill_rate": res.ImprovedKillRate,
		"patched_source":     res.PatchedSource,
		"unified_diff":       res.UnifiedDiff,
		"elapsed_ms":         res.ElapsedMS,
	}
}
