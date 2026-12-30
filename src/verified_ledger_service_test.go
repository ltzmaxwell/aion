//go:build !windows

package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func startLedgerServer(t *testing.T, serverBin, dataDir, token string) (*exec.Cmd, int, *bytes.Buffer) {
	t.Helper()
	_ = os.Remove(filepath.Join(dataDir, "port.txt"))
	_ = os.Remove(filepath.Join(dataDir, "stop.flag"))

	cmd := exec.Command(serverBin)
	cmd.Dir = dataDir
	cmd.Env = append(os.Environ(),
		"LEDGER_DATA_DIR="+dataDir,
		"LEDGER_API_TOKEN="+token,
		"AION_CHECK_LEAKS=1",
		"ASAN_OPTIONS=detect_leaks=0:halt_on_error=1",
	)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start ledger server: %v", err)
	}

	var port int
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(filepath.Join(dataDir, "port.txt")); err == nil && len(raw) > 0 {
			if p, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && p > 0 {
				port = p
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if port == 0 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("ledger server never wrote port.txt; output:\n%s", outBuf.String())
	}
	return cmd, port, &outBuf
}

func stopLedgerServerSIGTERM(t *testing.T, cmd *exec.Cmd, outBuf *bytes.Buffer) {
	t.Helper()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ledger server did not exit cleanly on SIGTERM: %v\noutput:\n%s", err, outBuf.String())
		}
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("ledger server hung on SIGTERM; output:\n%s", outBuf.String())
	}
	if !strings.Contains(outBuf.String(), "SHUTDOWN_OK") {
		t.Fatalf("expected SHUTDOWN_OK on graceful SIGTERM, got:\n%s", outBuf.String())
	}
}

func ledgerDoJSON(client *http.Client, method, url, token, body string) (int, []byte, error) {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		return 0, nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, rerr
}

func sampleRSSKB(pid int) int64 {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return v
}

func TestVerifiedLedgerServiceEndToEnd(t *testing.T) {
	if _, err := resolveOpenSSLConfig(); err != nil {
		t.Skipf("OpenSSL 3 not available: %v", err)
	}
	root := repoRootFromSrc(t)
	bin := buildTestAioncBin(t)
	pki := generateTestPKI(t)

	serverSrc := filepath.Join(root, "case-studies", "verified-ledger-service", "server", "main.ao")
	tmp := t.TempDir()
	serverBin := filepath.Join(tmp, "ledger-server")
	if out, err := exec.Command(bin, "build", "--strict-caps", "-o", serverBin, serverSrc).CombinedOutput(); err != nil {
		t.Fatalf("build ledger server failed: %v\n%s", err, string(out))
	}

	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "cert.pem"), []byte(pki.leafCertPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "key.pem"), []byte(pki.leafKeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	const apiToken = "super-secret-ledger-token-2026"
	tlsClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pki.caPool,
				ServerName: "good.aion.test",
				MinVersion: tls.VersionTLS13,
			},
			MaxIdleConnsPerHost: 16,
		},
		Timeout: 10 * time.Second,
	}

	// --- Phase 1: TLS 1.3 CRUD, Auth (401), Validation (400/409), Idempotent Retry, SIGTERM ---
	cmd, port, outBuf := startLedgerServer(t, serverBin, dataDir, apiToken)
	base := fmt.Sprintf("https://127.0.0.1:%d", port)

	// Unauthenticated /health -> 200
	st, raw, err := ledgerDoJSON(tlsClient, "GET", base+"/health", "", "")
	if err != nil || st != 200 || !strings.Contains(string(raw), `"status":"ok"`) {
		_ = cmd.Process.Kill()
		t.Fatalf("GET /health failed: st=%d err=%v body=%s", st, err, string(raw))
	}

	// Missing & wrong Bearer token -> 401
	for _, badTok := range []string{"", "wrong-token", apiToken + "x"} {
		st, _, err = ledgerDoJSON(tlsClient, "POST", base+"/accounts", badTok, `{"name":"eve","balance":100}`)
		if err != nil || st != 401 {
			_ = cmd.Process.Kill()
			t.Fatalf("expected 401 for bad token %q, got st=%d err=%v", badTok, st, err)
		}
	}

	// Create accounts alice=10000, bob=2000 -> 201
	for _, body := range []string{`{"name":"alice","balance":10000}`, `{"name":"bob","balance":2000}`} {
		st, raw, err = ledgerDoJSON(tlsClient, "POST", base+"/accounts", apiToken, body)
		if err != nil || st != 201 {
			_ = cmd.Process.Kill()
			t.Fatalf("POST /accounts (%s) failed: st=%d err=%v body=%s", body, st, err, string(raw))
		}
	}
	// Duplicate -> 409; invalid name/negative balance -> 400
	if st, _, _ = ledgerDoJSON(tlsClient, "POST", base+"/accounts", apiToken, `{"name":"alice","balance":1}`); st != 409 {
		_ = cmd.Process.Kill()
		t.Fatalf("expected 409 duplicate account, got %d", st)
	}
	if st, _, _ = ledgerDoJSON(tlsClient, "POST", base+"/accounts", apiToken, `{"name":"../bad","balance":1}`); st != 400 {
		_ = cmd.Process.Kill()
		t.Fatalf("expected 400 invalid name, got %d", st)
	}
	if st, _, _ = ledgerDoJSON(tlsClient, "POST", base+"/accounts", apiToken, `{"name":"carol","balance":-5}`); st != 400 {
		_ = cmd.Process.Kill()
		t.Fatalf("expected 400 negative balance, got %d", st)
	}

	// Off-by-fee overdraft (10000 + 1% fee = 10100 > 10000) -> 400
	st, raw, err = ledgerDoJSON(tlsClient, "POST", base+"/transfer", apiToken,
		`{"idempotency_key":"tx-overdraft","from":"alice","to":"bob","amount":10000,"fee_bps":100}`)
	if err != nil || st != 400 {
		_ = cmd.Process.Kill()
		t.Fatalf("expected 400 overdraft, got st=%d err=%v body=%s", st, err, string(raw))
	}

	// Valid transfer: alice -> bob 500 @ 100bps (fee=5) => alice=9495, bob=2500, treasury=5
	tx1Body := `{"idempotency_key":"tx-1","from":"alice","to":"bob","amount":500,"fee_bps":100}`
	st, raw1, err := ledgerDoJSON(tlsClient, "POST", base+"/transfer", apiToken, tx1Body)
	if err != nil || st != 200 {
		_ = cmd.Process.Kill()
		t.Fatalf("POST /transfer tx-1 failed: st=%d err=%v body=%s", st, err, string(raw1))
	}
	// Idempotent retry of tx-1 MUST return identical response with zero double-spend!
	st, rawRetry, err := ledgerDoJSON(tlsClient, "POST", base+"/transfer", apiToken, tx1Body)
	if err != nil || st != 200 || string(rawRetry) != string(raw1) {
		_ = cmd.Process.Kill()
		t.Fatalf("idempotent retry mismatch: st=%d err=%v first=%s retry=%s", st, err, string(raw1), string(rawRetry))
	}
	// Reusing idempotency_key "tx-1" with DIFFERENT transfer parameters MUST return 409 Conflict!
	st, rawConflict, err := ledgerDoJSON(tlsClient, "POST", base+"/transfer", apiToken,
		`{"idempotency_key":"tx-1","from":"alice","to":"bob","amount":999,"fee_bps":100}`)
	if err != nil || st != 409 || !strings.Contains(string(rawConflict), "idempotency_key_conflict") {
		_ = cmd.Process.Kill()
		t.Fatalf("expected 409 idempotency_key_conflict on mismatched retry, got st=%d err=%v body=%s", st, err, string(rawConflict))
	}

	// Batch transfers MUST reject treasury as either source or destination (prevents supply inflation/burn).
	for _, tc := range []struct {
		name string
		body string
	}{
		{"from_treasury", `{"batch_id":"b-from-tr","from":"treasury","to":"bob","amount":1,"fee_bps":0,"count":1}`},
		{"to_treasury", `{"batch_id":"b-to-tr","from":"alice","to":"treasury","amount":1,"fee_bps":0,"count":1}`},
	} {
		st, rawBatch, err := ledgerDoJSON(tlsClient, "POST", base+"/transfers/batch", apiToken, tc.body)
		if err != nil || st != 400 {
			_ = cmd.Process.Kill()
			t.Fatalf("expected 400 for batch %s, got st=%d err=%v body=%s", tc.name, st, err, string(rawBatch))
		}
	}

	// Verify /audit: total_supply=12000, transfers=1, integrity=ok
	st, rawAudit, err := ledgerDoJSON(tlsClient, "GET", base+"/audit", apiToken, "")
	if err != nil || st != 200 {
		_ = cmd.Process.Kill()
		t.Fatalf("GET /audit failed: st=%d err=%v body=%s", st, err, string(rawAudit))
	}
	var audit struct {
		TotalSupply int64  `json:"total_supply"`
		Transfers   int64  `json:"transfers"`
		Integrity   string `json:"integrity"`
	}
	if err := json.Unmarshal(rawAudit, &audit); err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("unmarshal audit: %v (%s)", err, string(rawAudit))
	}
	if audit.TotalSupply != 12000 || audit.Transfers != 1 || audit.Integrity != "ok" {
		_ = cmd.Process.Kill()
		t.Fatalf("unexpected audit state: %+v", audit)
	}

	// Graceful SIGTERM shutdown -> exit 0, 0 Perceus RC leaks!
	stopLedgerServerSIGTERM(t, cmd, outBuf)
	// Verify secret API token never leaked into stdout/stderr (checked after process exit).
	if strings.Contains(outBuf.String(), apiToken) {
		t.Fatalf("secret API token leaked in phase 1 server output")
	}

	// --- Phase 2: SIGKILL mid-flight durability + restart recovery ---
	cmd2, port2, outBuf2 := startLedgerServer(t, serverBin, dataDir, apiToken)
	base2 := fmt.Sprintf("https://127.0.0.1:%d", port2)

	// Verify tx-1 persisted across clean restart
	st, rawAlice, err := ledgerDoJSON(tlsClient, "GET", base2+"/accounts/alice", apiToken, "")
	if err != nil || st != 200 || !strings.Contains(string(rawAlice), `"balance":9495`) {
		_ = cmd2.Process.Kill()
		t.Fatalf("expected persisted alice=9495 after restart, st=%d err=%v body=%s", st, err, string(rawAlice))
	}

	// Stream transfers and SIGKILL mid-flight once >= 12 HTTP 200 commits have returned!
	var committedKeys sync.Map
	var committedCount atomic.Int64
	killDone := make(chan struct{})
	var wg sync.WaitGroup
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for k := 0; k < 40; k++ {
				key := fmt.Sprintf("kill-g%d-k%d", gid, k)
				body := fmt.Sprintf(`{"idempotency_key":"%s","from":"alice","to":"bob","amount":10,"fee_bps":100}`, key)
				s, respBody, rerr := ledgerDoJSON(tlsClient, "POST", base2+"/transfer", apiToken, body)
				if rerr == nil && s == 200 {
					committedKeys.Store(key, string(respBody))
					if committedCount.Add(1) == 12 {
						_ = cmd2.Process.Signal(syscall.SIGKILL)
						close(killDone)
					}
				} else {
					return
				}
			}
		}(g)
	}
	wg.Wait()
	_ = cmd2.Wait()
	if strings.Contains(outBuf2.String(), apiToken) {
		t.Fatalf("secret API token leaked in phase 2 server output")
	}
	if committedCount.Load() < 12 {
		t.Fatalf("expected >= 12 commits before SIGKILL, got %d; out:\n%s", committedCount.Load(), outBuf2.String())
	}

	// Restart server on SAME dataDir after SIGKILL!
	cmd3, port3, outBuf3 := startLedgerServer(t, serverBin, dataDir, apiToken)
	base3 := fmt.Sprintf("https://127.0.0.1:%d", port3)

	st, rawAudit3, err := ledgerDoJSON(tlsClient, "GET", base3+"/audit", apiToken, "")
	if err != nil || st != 200 {
		_ = cmd3.Process.Kill()
		t.Fatalf("GET /audit after SIGKILL failed: st=%d err=%v body=%s", st, err, string(rawAudit3))
	}
	if err := json.Unmarshal(rawAudit3, &audit); err != nil {
		_ = cmd3.Process.Kill()
		t.Fatal(err)
	}
	if audit.Integrity != "ok" || audit.TotalSupply != 12000 || audit.Transfers < 1+committedCount.Load() {
		_ = cmd3.Process.Kill()
		t.Fatalf("post-SIGKILL invariant broken: audit=%+v committed_before_kill=%d", audit, committedCount.Load())
	}
	// Re-sending every key acknowledged before SIGKILL returns the exact saved response without increasing transfer count!
	prevTransfers := audit.Transfers
	committedKeys.Range(func(k, v any) bool {
		key := k.(string)
		want := v.(string)
		body := fmt.Sprintf(`{"idempotency_key":"%s","from":"alice","to":"bob","amount":10,"fee_bps":100}`, key)
		s, got, rerr := ledgerDoJSON(tlsClient, "POST", base3+"/transfer", apiToken, body)
		if rerr != nil || s != 200 || string(got) != want {
			_ = cmd3.Process.Kill()
			t.Fatalf("post-SIGKILL idempotent replay failed for %s: st=%d err=%v got=%s want=%s", key, s, rerr, string(got), want)
		}
		return true
	})
	st, rawAudit4, err := ledgerDoJSON(tlsClient, "GET", base3+"/audit", apiToken, "")
	if err != nil || st != 200 {
		_ = cmd3.Process.Kill()
		t.Fatal(err)
	}
	_ = json.Unmarshal(rawAudit4, &audit)
	if audit.Transfers != prevTransfers || audit.TotalSupply != 12000 {
		_ = cmd3.Process.Kill()
		t.Fatalf("replayed keys mutated ledger: before=%d after=%+v", prevTransfers, audit)
	}

	// --- Phase 3: 500-request concurrent soak + RSS flatness check ---
	rssWarm := sampleRSSKB(cmd3.Process.Pid)
	var soakErr atomic.Int64
	var soakWG sync.WaitGroup
	for g := 0; g < 4; g++ {
		soakWG.Add(1)
		go func(gid int) {
			defer soakWG.Done()
			for k := 0; k < 125; k++ {
				if k%5 == 0 {
					key := fmt.Sprintf("soak-g%d-k%d", gid, k)
					body := fmt.Sprintf(`{"idempotency_key":"%s","from":"alice","to":"bob","amount":1,"fee_bps":0}`, key)
					if s, _, e := ledgerDoJSON(tlsClient, "POST", base3+"/transfer", apiToken, body); e != nil || s != 200 {
						soakErr.Add(1)
					}
				} else {
					if s, _, e := ledgerDoJSON(tlsClient, "GET", base3+"/accounts/alice", apiToken, ""); e != nil || s != 200 {
						soakErr.Add(1)
					}
				}
			}
		}(g)
	}
	soakWG.Wait()
	if soakErr.Load() != 0 {
		_ = cmd3.Process.Kill()
		t.Fatalf("500-request soak had %d errors", soakErr.Load())
	}
	rssEnd := sampleRSSKB(cmd3.Process.Pid)
	if rssWarm > 0 && rssEnd > rssWarm+32768 { // generous 32 MiB ceiling catches real per-request leaks while ignoring OS page cache jitter
		_ = cmd3.Process.Kill()
		t.Fatalf("RSS grew excessively during 500-request soak: start=%d KB end=%d KB", rssWarm, rssEnd)
	}
	st, rawAudit5, _ := ledgerDoJSON(tlsClient, "GET", base3+"/audit", apiToken, "")
	_ = json.Unmarshal(rawAudit5, &audit)
	if st != 200 || audit.TotalSupply != 12000 || audit.Integrity != "ok" {
		_ = cmd3.Process.Kill()
		t.Fatalf("post-soak audit failed: st=%d audit=%+v", st, audit)
	}
	stopLedgerServerSIGTERM(t, cmd3, outBuf3)
	if strings.Contains(outBuf3.String(), apiToken) {
		t.Fatalf("secret API token leaked in phase 3 server output")
	}
}

func TestVerifiedLedgerServiceSanitizersASanAndTSan(t *testing.T) {
	if _, err := resolveOpenSSLConfig(); err != nil {
		t.Skipf("OpenSSL 3 not available: %v", err)
	}
	root := repoRootFromSrc(t)
	bin := buildTestAioncBin(t)
	pki := generateTestPKI(t)
	serverSrc := filepath.Join(root, "case-studies", "verified-ledger-service", "server", "main.ao")

	for _, flag := range []string{"--asan", "--tsan"} {
		t.Run(flag, func(t *testing.T) {
			tmp := t.TempDir()
			serverBin := filepath.Join(tmp, "ledger-san")
			if out, err := exec.Command(bin, "build", "--strict-caps", flag, "-o", serverBin, serverSrc).CombinedOutput(); err != nil {
				t.Fatalf("build %s failed: %v\n%s", flag, err, string(out))
			}
			dataDir := filepath.Join(tmp, "data")
			_ = os.MkdirAll(dataDir, 0o700)
			_ = os.WriteFile(filepath.Join(dataDir, "cert.pem"), []byte(pki.leafCertPEM), 0o600)
			_ = os.WriteFile(filepath.Join(dataDir, "key.pem"), []byte(pki.leafKeyPEM), 0o600)

			const tok = "san-secret-token"
			cmd, port, outBuf := startLedgerServer(t, serverBin, dataDir, tok)
			base := fmt.Sprintf("https://127.0.0.1:%d", port)
			client := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{RootCAs: pki.caPool, ServerName: "good.aion.test", MinVersion: tls.VersionTLS13},
				},
				Timeout: 10 * time.Second,
			}

			for _, body := range []string{`{"name":"alice","balance":5000}`, `{"name":"bob","balance":1000}`} {
				if st, raw, err := ledgerDoJSON(client, "POST", base+"/accounts", tok, body); err != nil || st != 201 {
					_ = cmd.Process.Kill()
					t.Fatalf("create account failed under %s: st=%d err=%v body=%s", flag, st, err, string(raw))
				}
			}

			var wg sync.WaitGroup
			var errs atomic.Int64
			for g := 0; g < 4; g++ {
				wg.Add(1)
				go func(gid int) {
					defer wg.Done()
					for k := 0; k < 10; k++ {
						body := fmt.Sprintf(`{"idempotency_key":"san-%d-%d","from":"alice","to":"bob","amount":10,"fee_bps":100}`, gid, k)
						if st, _, err := ledgerDoJSON(client, "POST", base+"/transfer", tok, body); err != nil || st != 200 {
							errs.Add(1)
						}
					}
				}(g)
			}
			wg.Wait()
			if errs.Load() != 0 {
				_ = cmd.Process.Kill()
				t.Fatalf("concurrent transfers failed under %s: %d errors", flag, errs.Load())
			}

			st, raw, err := ledgerDoJSON(client, "GET", base+"/audit", tok, "")
			if err != nil || st != 200 || !strings.Contains(string(raw), `"total_supply":6000`) || !strings.Contains(string(raw), `"transfers":40`) {
				_ = cmd.Process.Kill()
				t.Fatalf("audit mismatch under %s: st=%d err=%v body=%s", flag, st, err, string(raw))
			}
			stopLedgerServerSIGTERM(t, cmd, outBuf)
		})
	}
}

func TestVerifiedLedgerServiceCoreAuditAndCtypes(t *testing.T) {
	root := repoRootFromSrc(t)
	bin := buildTestAioncBin(t)
	coreDir := filepath.Join(root, "case-studies", "verified-ledger-service", "core")

	// 1. Audit core/ with --strict-caps (zero caps, zero externs, status=proven)
	rep, code, errMsg := runAudit(coreDir, AuditOpts{JSON: true, StrictCaps: true, ForbidExtern: "all"})
	if code != 0 || errMsg != "" || rep == nil || !rep.Pass {
		t.Fatalf("audit core/ failed: code=%d err=%q rep=%+v", code, errMsg, rep)
	}
	if len(rep.Capabilities.Reachable) != 0 || len(rep.Externs) != 0 {
		t.Fatalf("core/ must be capability-free and extern-free: caps=%+v externs=%+v", rep.Capabilities, rep.Externs)
	}
	if rep.Proof.Status != "proven" {
		t.Fatalf("expected core/ proof status=proven, got %+v", rep.Proof)
	}

	// 2. Build C shared library (--buildmode=c-shared) and invoke from Python ctypes!
	pyPath, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available for ctypes interop check")
	}
	tmp := t.TempDir()
	ext := ".so"
	if runtime.GOOS == "darwin" {
		ext = ".dylib"
	}
	libPath := filepath.Join(tmp, "libledger_core"+ext)
	if out, err := exec.Command(bin, "build", "--strict-caps", "--buildmode=c-shared", "-o", libPath, coreDir).CombinedOutput(); err != nil {
		t.Fatalf("build c-shared core/ failed: %v\n%s", err, string(out))
	}
	hdrPath := filepath.Join(tmp, "libledger_core.h")
	hdrBytes, err := os.ReadFile(hdrPath)
	if err != nil || !strings.Contains(string(hdrBytes), "ledger_calc_fee") {
		t.Fatalf("expected generated C header at %s with ledger_calc_fee, err=%v", hdrPath, err)
	}

	pyScript := fmt.Sprintf(`
import ctypes, sys
lib = ctypes.CDLL(%q)

# Signature: Status fn(args..., int64_t* out)
lib.ledger_calc_fee.argtypes = [ctypes.c_int64, ctypes.c_int64, ctypes.POINTER(ctypes.c_int64)]
lib.ledger_calc_fee.restype = ctypes.c_int

out = ctypes.c_int64(0)
st = lib.ledger_calc_fee(500, 100, ctypes.byref(out))
assert st == 0 and out.value == 5, f"fee failed: st={st} out={out.value}"

# Violating requires (negative amount) must return ERR_REQUIRES (1), never crash!
st_bad = lib.ledger_calc_fee(-1, 100, ctypes.byref(out))
assert st_bad == 1, f"expected ERR_REQUIRES=1, got {st_bad}"

for fn_name in ("ledger_apply_src", "ledger_apply_dst", "ledger_apply_treasury"):
    fn = getattr(lib, fn_name)
    fn.argtypes = [ctypes.c_int64]*5 + [ctypes.POINTER(ctypes.c_int64)]
    fn.restype = ctypes.c_int

src_o, dst_o, tr_o = ctypes.c_int64(0), ctypes.c_int64(0), ctypes.c_int64(0)
assert lib.ledger_apply_src(1000, 200, 50, 500, 100, ctypes.byref(src_o)) == 0
assert lib.ledger_apply_dst(1000, 200, 50, 500, 100, ctypes.byref(dst_o)) == 0
assert lib.ledger_apply_treasury(1000, 200, 50, 500, 100, ctypes.byref(tr_o)) == 0
assert (src_o.value, dst_o.value, tr_o.value) == (495, 700, 55), (src_o.value, dst_o.value, tr_o.value)
assert src_o.value + dst_o.value + tr_o.value == 1250

# Overdraft returns -1 cleanly
assert lib.ledger_apply_src(500, 100, 0, 500, 100, ctypes.byref(src_o)) == 0
assert src_o.value == -1, src_o.value
print("CTYPES_OK")
`, libPath)

	pyOut, pyErr := exec.Command(pyPath, "-c", pyScript).CombinedOutput()
	if pyErr != nil || !strings.Contains(string(pyOut), "CTYPES_OK") {
		t.Fatalf("Python ctypes interop failed: err=%v\nout:\n%s", pyErr, string(pyOut))
	}
}
