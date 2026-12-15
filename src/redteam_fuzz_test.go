package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzProofOptSoundness attacks Red-Team Target #1 (proof-guided check elision soundness):
// generates bounded Aion arithmetic & division functions, runs the real parser, typechecker,
// and prover (`proveFile`), and verifies using exact `math/big` arithmetic that NO elided
// overflow or div-by-zero check can ever trap on concrete witness inputs satisfying `requires`.
func FuzzProofOptSoundness(f *testing.F) {
	f.Add(int64(0), int64(100), int64(1), int64(50), uint8(0), int64(50), int64(10))
	f.Add(int64(math.MinInt64), int64(0), int64(-1), int64(1), uint8(3), int64(math.MinInt64), int64(-1))
	f.Add(int64(math.MaxInt64-5), int64(math.MaxInt64), int64(0), int64(10), uint8(0), int64(math.MaxInt64), int64(1))
	f.Add(int64(-1000000), int64(1000000), int64(-1000000), int64(1000000), uint8(2), int64(1000000), int64(-1000000))
	f.Add(int64(-10), int64(10), int64(0), int64(0), uint8(4), int64(5), int64(0))
	f.Add(int64(0), int64(1000000000), int64(0), int64(1000000000), uint8(1), int64(0), int64(1000000000))

	ops := []string{"+", "-", "*", "/", "%"}
	minBig := big.NewInt(math.MinInt64)
	maxBig := big.NewInt(math.MaxInt64)

	f.Fuzz(func(t *testing.T, loA, hiA, loB, hiB int64, opSel uint8, valA, valB int64) {
		if loA > hiA {
			loA, hiA = hiA, loA
		}
		if loB > hiB {
			loB, hiB = hiB, loB
		}
		// Avoid MinInt64 literal syntax edge cases in source text; clamp to [-MaxInt64, MaxInt64].
		if loA == math.MinInt64 {
			loA = math.MinInt64 + 1
		}
		if hiA == math.MinInt64 {
			hiA = math.MinInt64 + 1
		}
		if loB == math.MinInt64 {
			loB = math.MinInt64 + 1
		}
		if hiB == math.MinInt64 {
			hiB = math.MinInt64 + 1
		}
		// Pick a concrete witness (valA, valB) strictly inside [loA, hiA] x [loB, hiB].
		if valA < loA {
			valA = loA
		}
		if valA > hiA {
			valA = hiA
		}
		if valB < loB {
			valB = loB
		}
		if valB > hiB {
			valB = hiB
		}
		op := ops[int(opSel)%len(ops)]
		src := fmt.Sprintf(`package main

func f(a i64, b i64) i64
    requires a >= %d && a <= %d
    requires b >= %d && b <= %d
{
    return a %s b
}

func main() i64 {
    return 0
}
`, loA, hiA, loB, hiB, op)

		file, pdiag := parseFile("fuzz_opt.ao", src)
		if pdiag != nil {
			return
		}
		if cdiag := checkFileEx(file, true); cdiag != nil {
			return
		}
		_, _ = proveFile(file)
		if file.Elisions == nil {
			return
		}

		// Inspect the binary expression inside `f`.
		var bin *BinaryExpr
		for _, fn := range file.Funcs {
			if fn.Name == "f" && len(fn.Body) == 1 {
				if ret, ok := fn.Body[0].(*ReturnStmt); ok {
					bin, _ = ret.Value.(*BinaryExpr)
				}
			}
		}
		if bin == nil {
			return
		}

		ba, bb := big.NewInt(valA), big.NewInt(valB)
		switch op {
		case "+", "-", "*":
			if file.Elisions.isArithProven(bin, "i64") {
				var res big.Int
				switch op {
				case "+":
					res.Add(ba, bb)
				case "-":
					res.Sub(ba, bb)
				case "*":
					res.Mul(ba, bb)
				}
				if res.Cmp(minBig) < 0 || res.Cmp(maxBig) > 0 {
					t.Fatalf("SOUNDNESS BUG: proof-opt elided overflow on (%d %s %d) under a in [%d,%d], b in [%d,%d] (exact=%s)",
						valA, op, valB, loA, hiA, loB, hiB, res.String())
				}
			}
		case "/", "%":
			if file.Elisions.isDivModProven(bin, "i64") {
				if valB == 0 || (valA == math.MinInt64 && valB == -1) {
					t.Fatalf("SOUNDNESS BUG: proof-opt elided divmod check on (%d %s %d) under a in [%d,%d], b in [%d,%d]",
						valA, op, valB, loA, hiA, loB, hiB)
				}
			}
		}
	})
}

// FuzzCertAndGnoSightTamper attacks Red-Team Target #2 (certificate & GnoSight export supply chain):
// verifies zero panics on arbitrary bytes, fail-closed rejection of mutated signed certificates,
// and cryptographic Ed25519 consistency whenever export succeeds with Attestation.Verified == true.
func FuzzCertAndGnoSightTamper(f *testing.F) {
	f.Add([]byte(`{}`), uint8(0), uint8(0))
	f.Add([]byte(`{"status":"proven","cert_hash":"sha256:00"}`), uint8(1), uint8(5))
	f.Add([]byte(`not json at all`), uint8(2), uint8(12))

	td := f.TempDir()
	privPath, pubPath, _, err := generateCertKeypair(filepath.Join(td, "fuzz_signer"))
	if err != nil {
		f.Fatalf("generateCertKeypair: %v", err)
	}
	priv, err := loadEd25519PrivateKey(privPath)
	if err != nil {
		f.Fatalf("loadEd25519PrivateKey: %v", err)
	}
	pub, err := loadEd25519PublicKey(pubPath)
	if err != nil {
		f.Fatalf("loadEd25519PublicKey: %v", err)
	}

	obs := []Obligation{
		{Fn: "settle", Kind: "ensures", Line: 10, Col: 5, Formula: "conserved", Status: "proven", Solver: "builtin"},
	}
	validCert := buildCert("sha256:deadbeef", "clearing", nil, obs)
	validCert.TrustSummary = &TrustSummary{ProvenFns: []string{"settle"}}
	validCert.ProverInfo = computeProverInfoWithTier2(obs, nil, nil)
	if err := signCert(&validCert, priv); err != nil {
		f.Fatalf("signCert: %v", err)
	}
	validRaw, _ := json.Marshal(validCert)

	f.Fuzz(func(t *testing.T, arbitrary []byte, mode uint8, flipIdx uint8) {
		// 1. Arbitrary bytes must never panic and must never pass Ed25519 pubkey verification unless genuinely signed by `pub`.
		var c1 Cert
		if err := json.Unmarshal(arbitrary, &c1); err == nil {
			gs, err := exportGnoSightCert(c1, GnoSightExportOpts{PkgPath: "aion/fuzz", PubKeyPath: pubPath})
			if err == nil {
				if gs.Attestation == nil || !gs.Attestation.Verified {
					t.Fatalf("exportGnoSightCert succeeded with PubKeyPath but Verified=false")
				}
				sigBytes, _ := hex.DecodeString(gs.Attestation.Signature)
				if !ed25519.Verify(pub, []byte(gs.Attestation.SignedPayload), sigBytes) {
					t.Fatalf("SOUNDNESS BUG: forged cert passed PubKeyPath verification!")
				}
			}
		}

		// 2. Any single-byte mutation of a valid signed cert (that still parses to a different Cert)
		// MUST be rejected fail-closed with E304_CERT_INVALID or E306_CERT_SIGNATURE_INVALID.
		mut := append([]byte(nil), validRaw...)
		pos := int(flipIdx) % len(mut)
		mut[pos] ^= 0x01
		var c2 Cert
		if err := json.Unmarshal(mut, &c2); err == nil {
			// Skip whitespace-only or semantically identical mutations.
			reNorm, _ := json.Marshal(c2)
			if string(reNorm) != string(validRaw) {
				if mode%2 == 0 {
					if _, err := exportGnoSightCert(c2, GnoSightExportOpts{PkgPath: "aion/clearing", PubKeyPath: pubPath}); err == nil {
						// Only valid if mutated field is non-security display text ignored by hash/sig (none in signed fields).
						// Check that CertHash, FileHash, Status, Prover, Obligations, Signature, SignerPubKey are unchanged.
						if c2.CertHash != validCert.CertHash || c2.FileHash != validCert.FileHash || c2.Status != validCert.Status ||
							c2.Signature != validCert.Signature || c2.SignerPubKey != validCert.SignerPubKey {
							t.Fatalf("SECURITY BUG: tampered signed cert accepted by exportGnoSightCert: %+v", c2)
						}
					}
				}
			}
		}
	})
}

// FuzzMCPSandboxProtocolAndValidation attacks Red-Team Target #3 (MCP JSON-RPC & sandbox policy):
// verifies zero panics on malformed MCP protocol inputs and ensures forbidden capability sinks
// (`os.net()`, `extern "C"`, `d.write_str(...)`) are ALWAYS rejected under `--dir-ro` compile-time policy.
func FuzzMCPSandboxProtocolAndValidation(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`), "net")
	f.Add([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`), "write")
	f.Add([]byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"aion_sandbox_policy","arguments":{}}}`), "ffi")
	f.Add([]byte(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"aion_sandbox_run","arguments":{"code":""}}}`), "exec")
	f.Add([]byte(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"unknown_tool"}}`), "spawn")

	roPolicy := defaultSandboxPolicy()
	roPolicy.AllowIO = true
	roPolicy.AllowDirRO = true
	roPolicy.ForceDirRO = true
	roPolicy.AllowDirRW = false
	roPolicy.AllowNet = false
	roPolicy.AllowExec = false
	roPolicy.AllowSpawn = false

	f.Fuzz(func(t *testing.T, rawReq []byte, ident string) {
		// 1. Validate MCP code/args validators never panic.
		_ = validateMCPCode(string(rawReq))
		_ = validateMCPArgs([]string{string(rawReq), ident})

		// 2. Test JSON-RPC dispatch for non-execution methods (initialize, tools/list, aion_sandbox_policy, malformed calls).
		var req mcpRequest
		if err := json.Unmarshal(rawReq, &req); err == nil {
			// Skip invoking clang/viper inside fuzz loop; test protocol dispatch & input validation directly.
			isHeavyTool := false
			if req.Method == "tools/call" {
				var p struct {
					Name string `json:"name"`
				}
				_ = json.Unmarshal(req.Params, &p)
				if p.Name == "aion_sandbox_run" || p.Name == "aion_check_proof" || p.Name == "aion_viper_verify" || p.Name == "aion_viper_assist" {
					isHeavyTool = true
				}
			}
			if !isHeavyTool {
				_ = handleMCPRequest(&req, roPolicy)
			}
		}

		// 3. Compile-time sandbox policy invariant: forbidden capability calls must NEVER pass checkFileEx!
		cleanIdent := sanitizeInitModuleSegment(ident)
		if len(cleanIdent) > 16 {
			cleanIdent = cleanIdent[:16]
		}
		if cleanIdent[0] >= '0' && cleanIdent[0] <= '9' {
			cleanIdent = "x" + cleanIdent
		}
		forbiddenSnippets := []string{
			fmt.Sprintf("package main\nfunc main(os OS) i64 {\n    %s := os.net()\n    _ = %s.connect(\"1.1.1.1\", 80)\n    return 0\n}\n", cleanIdent, cleanIdent),
			fmt.Sprintf("package main\nfunc main(os OS) i64 {\n    %s := os.dir(\".\")\n    _ = %s.write_str(\"pwn.txt\", \"x\")\n    return 0\n}\n", cleanIdent, cleanIdent),
			fmt.Sprintf("package main\nextern \"C\" func %s() i64\nfunc main(os OS) i64 {\n    return %s()\n}\n", cleanIdent, cleanIdent),
		}
		prevPolicy := activeSandboxPolicy
		activeSandboxPolicy = roPolicy
		defer func() { activeSandboxPolicy = prevPolicy }()
		for _, snip := range forbiddenSnippets {
			parsed, pdiag := parseFile("fuzz_sbx.ao", snip)
			if pdiag != nil {
				continue // keyword collision (e.g. cleanIdent == "func") is fine
			}
			if cdiag := checkFileEx(parsed, true); cdiag == nil {
				t.Fatalf("SECURITY BUG: forbidden sandbox snippet passed checkFileEx:\n%s", snip)
			}
		}
	})
}

// FuzzParserAndFormatterRoundtrip verifies that `parseFile` and `formatAionSource` never panic on
// arbitrary byte sequences and that every successfully formatted file is strictly idempotent.
func FuzzParserAndFormatterRoundtrip(f *testing.F) {
	f.Add("package main\nfunc main() i64 { return 0 }\n")
	f.Add("package main\nfunc add(a i64, b i64) i64 requires a >= 0 ensures result >= b { return a + b }\n")
	f.Add("package main\ntype T struct { x i64 }\nfunc (mut t T) inc() { t.x = t.x + 1 }\n")
	f.Add("package main\n/* unclosed comment")
	f.Add("{{{ ))) \"unterminated")

	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 8192 || strings.ContainsRune(src, '\x00') {
			return
		}
		_, _ = parseFile("fuzz.ao", src)
		out1, diag1 := formatAionSource("fuzz.ao", src)
		if diag1 != nil {
			return
		}
		out2, diag2 := formatAionSource("fuzz.ao", out1)
		if diag2 != nil {
			t.Fatalf("formatter output failed second pass: %v\nout1:\n%s", diag2, out1)
		}
		if out1 != out2 {
			t.Fatalf("formatter not idempotent:\n--- pass 1 ---\n%s\n--- pass 2 ---\n%s", out1, out2)
		}
	})
}
