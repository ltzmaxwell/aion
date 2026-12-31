package viperrun

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Persistent local ViperServer daemon (`aionc viper-daemon start|stop|status`).
// Keeps a JIT-warmed native JVM + Silicon backend alive on 127.0.0.1:<ephemeral-port>,
// wrapped in Aion's OS-level confinement (no external network, no workspace writes),
// cutting per-method verification from ~2.5s JVM cold start down to sub-second (~0.2-0.4s)!

const viperDaemonProfileVersion = 3

type viperDaemonState struct {
	PID            int    `json:"pid"`
	Port           int    `json:"port"`
	JarPath        string `json:"jar_path"`
	JarSHA256      string `json:"jar_sha256,omitempty"`
	JavaBin        string `json:"java_bin"`
	Z3Path         string `json:"z3_path"`
	BoogiePath     string `json:"boogie_path,omitempty"`
	ProfileVersion int    `json:"profile_version,omitempty"`
	Confinement    string `json:"confinement"`
	ScratchDir     string `json:"scratch_dir"`
	StartedAt      string `json:"started_at"`

	inUse *os.File // the open state file, share-locked while a job of this process runs
}

func viperDaemonStatePath() string {
	return filepath.Join(viperSolverDir(), "daemon.json")
}

func loadViperDaemonState() (*viperDaemonState, bool) {
	return readViperDaemonState(viperDaemonStatePath())
}

func readViperDaemonState(path string) (*viperDaemonState, bool) {
	if ensurePrivateDir(viperSolverDir()) != nil {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var st viperDaemonState
	if err := json.Unmarshal(raw, &st); err != nil || st.Port <= 0 || st.PID <= 0 {
		return nil, false
	}
	return &st, true
}

func isViperDaemonHealthy(st *viperDaemonState) bool {
	if st == nil || st.Port <= 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", st.Port), 1500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

var viperDaemonMu = make(chan struct{}, 1)

// lockViperDaemon lets one check at a time, in any process, start or stop the shared server.
// Without it, checks that start together each start a server, and all but the last one leak.
func lockViperDaemon() func() {
	unlock, err := lockViperDaemonCtx(context.Background())
	if err != nil {
		return func() {} // no private state dir: there is no state to guard either
	}
	return unlock
}

// lockViperDaemonCtx is lockViperDaemon that gives up when ctx is done.
func lockViperDaemonCtx(ctx context.Context) (func(), error) {
	select {
	case viperDaemonMu <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	release := func() { <-viperDaemonMu }
	if err := ensurePrivateDir(viperSolverDir()); err != nil {
		release()
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(viperSolverDir(), "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return release, nil
	}
	for {
		locked, lerr := tryLockFile(f)
		if lerr != nil {
			_ = f.Close()
			return release, nil
		}
		if locked {
			return func() { _ = f.Close(); release() }, nil
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			release()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

// ensureViperDaemonRunning connects to an existing healthy local ViperServer daemon or lazily starts one.
// The caller holds the server until it calls leaveViperDaemon.
func ensureViperDaemonRunning(cfg ViperConfig) (*viperDaemonState, error) {
	javaBin, jarPath, z3Bin, ok := viperHasNativeSilicon(cfg)
	if !ok {
		return nil, fmt.Errorf("native Viper stack incomplete (run `aionc viper-setup`)")
	}
	// Only viperserver.jar ships viper.server.ViperServerRunner
	if !strings.Contains(strings.ToLower(filepath.Base(jarPath)), "viperserver") {
		return nil, fmt.Errorf("local JAR %s is not viperserver.jar", filepath.Base(jarPath))
	}

	boogieBin := findViperBoogie(cfg.BoogiePath)
	ctx := cfg.runCtx()
	unlock, err := lockViperDaemonCtx(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	stopRetiredViperDaemons()

	if st, exists := loadViperDaemonState(); exists {
		if st.JarPath == jarPath && st.JavaBin == javaBin && st.Z3Path == z3Bin && st.BoogiePath == boogieBin && st.ProfileVersion == viperDaemonProfileVersion && isViperDaemonHealthy(st) {
			st.hold()
			return st, nil
		}
		// Stale or mismatched daemon: other checks may still use it.
		retireLockedViperDaemon(st)
	}

	port, err := pickFreeLoopbackPort()
	if err != nil {
		return nil, err
	}
	sdir := viperSolverDir()
	scratchDir := filepath.Join(sdir, "daemon-tmp")
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return nil, err
	}
	logPath := filepath.Join(scratchDir, "viperserver.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}

	javaArgs := []string{
		"-Xmx2g",
		"-Xss128m",
		"-Djava.net.preferIPv4Stack=true",
		"-cp", jarPath,
		"viper.server.ViperServerRunner",
		"--serverMode", "HTTP",
		"--port", strconv.Itoa(port),
		"--maximumActiveJobs", "10000",
		"--logLevel", "WARN",
		"--logFile", filepath.Join(scratchDir, "viperserver_journal.log"),
	}

	// Background daemon lives beyond this single function call so use context.Background().
	cmd, confName, _, err := newConfinedViperCmdWithBoogie(context.Background(), javaBin, javaArgs, jarPath, z3Bin, boogieBin, scratchDir, port, cfg.NoSandbox, cfg.RequireConfinement)
	if err != nil {
		_ = logFile.Close()
		return nil, err
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("start ViperServer daemon: %w", err)
	}
	_ = logFile.Close()
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	jarSHA, _ := sha256FileHex(jarPath)
	st := &viperDaemonState{
		PID:            pid,
		Port:           port,
		JarPath:        jarPath,
		JarSHA256:      jarSHA,
		JavaBin:        javaBin,
		Z3Path:         z3Bin,
		BoogiePath:     boogieBin,
		ProfileVersion: viperDaemonProfileVersion,
		Confinement:    confName,
		ScratchDir:     scratchDir,
		StartedAt:      time.Now().UTC().Format(time.RFC3339),
	}

	// Wait up to 20s for ViperServer HTTP listener to come online
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if isViperDaemonHealthy(st) {
			b, _ := json.MarshalIndent(st, "", "  ")
			_ = os.WriteFile(viperDaemonStatePath(), b, 0o600)
			st.hold()
			return st, nil
		}
		if !viperProcessAlive(pid) {
			logBytes, _ := os.ReadFile(logPath)
			return nil, fmt.Errorf("ViperServer exited during startup: %s", strings.TrimSpace(string(logBytes)))
		}
		time.Sleep(120 * time.Millisecond)
	}
	killViperProcessGroup(pid)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("ViperServer start cancelled: %w", err)
	}
	logBytes, _ := os.ReadFile(logPath)
	return nil, fmt.Errorf("timed out waiting for ViperServer on 127.0.0.1:%d (%s)", port, strings.TrimSpace(string(logBytes)))
}

func stopViperDaemon() error {
	defer lockViperDaemon()()
	if st, ok := loadViperDaemonState(); ok {
		stopLockedViperDaemon(st)
	}
	stopRetiredViperDaemons()
	return nil
}

// hold marks the server as in use; the caller has the daemon lock. The mark goes with the process.
func (st *viperDaemonState) hold() {
	if f, err := os.Open(viperDaemonStatePath()); err == nil {
		_ = shareLockFile(f)
		st.inUse = f
	}
}

// leaveViperDaemon ends a job's use of the server. A broken server is retired: its state file is
// renamed, so new jobs get a new server, and it is stopped once no other job holds it.
func leaveViperDaemon(st *viperDaemonState, broken bool) {
	if st.inUse != nil {
		_ = st.inUse.Close()
	}
	current := func() bool {
		cur, ok := loadViperDaemonState()
		return ok && cur.PID == st.PID && cur.StartedAt == st.StartedAt
	}
	if !broken && current() {
		return
	}
	defer lockViperDaemon()()
	if broken && current() {
		retireLockedViperDaemon(st)
	}
	stopRetiredViperDaemons()
}

func retireLockedViperDaemon(st *viperDaemonState) {
	retired := filepath.Join(viperSolverDir(), fmt.Sprintf("%s%d.json", viperRetiredPrefix, st.PID))
	if os.Rename(viperDaemonStatePath(), retired) != nil {
		stopLockedViperDaemon(st)
	}
	stopRetiredViperDaemons()
}

// viperDaemonAnswers tells a slow proof from a server that hangs: the latter answers no request at all.
func viperDaemonAnswers(st *viperDaemonState) bool {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", st.Port))
	if err == nil {
		_ = resp.Body.Close()
	}
	return err == nil
}

const viperRetiredPrefix = "daemon-retired-"

// stopRetiredViperDaemons stops the retired servers that no job uses; the caller has the daemon lock.
func stopRetiredViperDaemons() {
	entries, _ := os.ReadDir(viperSolverDir())
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), viperRetiredPrefix) {
			continue
		}
		path := filepath.Join(viperSolverDir(), e.Name())
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		free, _ := tryLockFile(f)
		_ = f.Close()
		if !free {
			continue
		}
		if st, ok := readViperDaemonState(path); ok {
			endViperDaemon(st)
		}
		_ = os.Remove(path)
	}
}

func stopLockedViperDaemon(st *viperDaemonState) {
	endViperDaemon(st)
	_ = os.Remove(viperDaemonStatePath())
}

func endViperDaemon(st *viperDaemonState) {
	// Attempt graceful HTTP shutdown first
	client := &http.Client{Timeout: 800 * time.Millisecond}
	_, _ = client.Get(fmt.Sprintf("http://127.0.0.1:%d/exit", st.Port))
	time.Sleep(150 * time.Millisecond)
	killViperProcessGroup(st.PID)
	// A server out of memory can ignore the request to end. After a reboot the PID in an old state
	// file may belong to another program: never force that one.
	for i := 0; viperProcessAlive(st.PID); i++ {
		if i == 20 {
			if isViperServerProcess(st.PID) {
				forceKillViperProcessGroup(st.PID)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// runViperDaemonCLI implements `aionc viper-daemon [start|stop|status]`.
func runViperDaemonCLI(args []string, cfg ViperConfig) int {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "start":
		st, err := ensureViperDaemonRunning(cfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "viper-daemon start failed: %v\n", err)
			return 1
		}
		leaveViperDaemon(st, false)
		fmt.Printf("ViperServer daemon running on http://127.0.0.1:%d (pid=%d, confinement=%s)\n", st.Port, st.PID, st.Confinement)
		return 0
	case "stop":
		_ = stopViperDaemon()
		fmt.Println("ViperServer daemon stopped.")
		return 0
	case "status":
		if st, ok := loadViperDaemonState(); ok && isViperDaemonHealthy(st) {
			fmt.Printf("ViperServer daemon: RUNNING (http://127.0.0.1:%d, pid=%d, confinement=%s, jar=%s)\n",
				st.Port, st.PID, st.Confinement, filepath.Base(st.JarPath))
			return 0
		}
		fmt.Println("ViperServer daemon: STOPPED (auto-starts on demand during `aionc check --viper`)")
		return 1
	default:
		fmt.Fprintf(os.Stderr, "usage: aionc viper-daemon [start|stop|status]\n")
		return 2
	}
}

// execViperViaDaemon verifies `vprPath` through a running local ViperServer HTTP daemon.
// Note: copies `vprPath` into the daemon's confined `ScratchDir` so the Seatbelt-confined
// daemon never needs read access to arbitrary host directories!
func execViperViaDaemon(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
	st, err := ensureViperDaemonRunning(cfg)
	if err != nil {
		return "", "", 127, err
	}
	broken := false
	defer func() { leaveViperDaemon(st, broken) }()
	// ViperServer has no authentication; under mcp-sandbox only a Seatbelt-confined server is used.
	if cfg.RequireConfinement && st.Confinement != "macos-seatbelt+pgid" {
		return "", "", 127, fmt.Errorf("ViperServer daemon runs without OS confinement (%s)", st.Confinement)
	}
	// Stage the `.vpr` file inside the daemon's allowed scratch dir so Seatbelt confinement stays airtight!
	stagedPath := filepath.Join(st.ScratchDir, fmt.Sprintf("job_%d_%s", time.Now().UnixNano(), filepath.Base(vprPath)))
	raw, err := os.ReadFile(vprPath)
	if err != nil {
		return "", "", 1, err
	}
	if err := os.WriteFile(stagedPath, raw, 0o600); err != nil {
		return "", "", 1, err
	}
	defer os.Remove(stagedPath)

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", st.Port)
	stdout, stderr, code, err := queryViperServerHTTPCtx(cfg.runCtx(), baseURL, stagedPath, backend, st.Z3Path, st.BoogiePath, cfg.WantCounterexample)
	// Its memory may be full, or it may never answer again: the next job must not go there.
	switch cfg.runCtx().Err() {
	case nil:
		broken = err != nil || viperAnswerCrashed(stdout, stderr, code)
	case context.DeadlineExceeded:
		broken = !viperDaemonAnswers(st)
	}
	return stdout, stderr, code, err
}

// queryViperServerHTTP executes one verification job against ViperServer 3.x HTTP API
// (`POST /verify` -> `GET /verify/<id>`) with counterexample extraction enabled.
// viperDaemonHTTPClient is an optional test seam; nil uses a fresh 120s HTTP client.
var viperDaemonHTTPClient *http.Client

func queryViperServerHTTP(baseURL, vprPath, backend, z3Path string) (string, string, int, error) {
	return queryViperServerHTTPFull(baseURL, vprPath, backend, z3Path, "", true)
}

func queryViperServerHTTPWithCex(baseURL, vprPath, backend, z3Path string, withCex bool) (string, string, int, error) {
	return queryViperServerHTTPFull(baseURL, vprPath, backend, z3Path, "", withCex)
}

func queryViperServerHTTPWithBoogie(baseURL, vprPath, backend, z3Path, boogiePath string) (string, string, int, error) {
	return queryViperServerHTTPFull(baseURL, vprPath, backend, z3Path, boogiePath, true)
}

func queryViperServerHTTPFull(baseURL, vprPath, backend, z3Path, boogiePath string, withCex bool) (string, string, int, error) {
	return queryViperServerHTTPCtx(context.Background(), baseURL, vprPath, backend, z3Path, boogiePath, withCex)
}

// queryViperServerHTTPCtx runs one job; when ctx ends first the job is discarded on the server.
func queryViperServerHTTPCtx(ctx context.Context, baseURL, vprPath, backend, z3Path, boogiePath string, withCex bool) (string, string, int, error) {
	if backend == "" {
		backend = "silicon"
	}
	var argParts []string
	argParts = append(argParts, backend)
	if z3Path != "" {
		argParts = append(argParts, "--z3Exe="+z3Path)
	}
	if backend == "silicon" {
		argParts = append(argParts, fmt.Sprintf("--numberOfParallelVerifiers=%d", viperParallelCores()), "--exhaleMode=2", "--proverArgs=memory_max_size=2000", "--proverConfigArgs=smt.arith.solver=6")
		if withCex {
			argParts = append(argParts, "--counterexample=variables")
		}
	} else if backend == "carbon" && boogiePath != "" {
		argParts = append(argParts, "--boogieExe="+boogiePath)
	}
	argParts = append(argParts, vprPath)

	postBody, _ := json.Marshal(map[string]string{
		"arg": strings.Join(argParts, " "),
	})
	client := viperDaemonHTTPClient
	if client == nil {
		client = &http.Client{Timeout: viperExecTimeout(backend)}
	}
	base := strings.TrimRight(baseURL, "/")
	get := func(ctx context.Context, url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		return client.Do(req)
	}
	postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/verify", bytes.NewReader(postBody))
	if err != nil {
		return "", "", 1, err
	}
	postReq.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(postReq)
	if err != nil {
		return "", "", 1, fmt.Errorf("ViperServer POST /verify: %w", err)
	}
	respBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", string(respBytes), 1, fmt.Errorf("ViperServer POST /verify HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	var jidResp struct {
		ID    int    `json:"id"`
		AstID int    `json:"ast_id"`
		Msg   string `json:"msg"`
	}
	if err := json.Unmarshal(respBytes, &jidResp); err != nil {
		return "", string(respBytes), 1, fmt.Errorf("invalid ViperServer job id response: %w", err)
	}
	if jidResp.ID < 0 {
		return "", string(respBytes), 1, fmt.Errorf("ViperServer rejected job: %s", strings.TrimSpace(string(respBytes)))
	}

	// Release the job slot (best effort); after a cancel this also stops the job on the server.
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if delResp, derr := get(dctx, fmt.Sprintf("%s/discard/%d", base, jidResp.ID)); derr == nil {
			_ = delResp.Body.Close()
		}
	}()
	getResp, err := get(ctx, fmt.Sprintf("%s/verify/%d", base, jidResp.ID))
	if err != nil {
		return "", "", 1, fmt.Errorf("ViperServer GET /verify/%d: %w", jidResp.ID, err)
	}
	defer getResp.Body.Close()
	streamBytes, err := io.ReadAll(getResp.Body)
	if err != nil {
		return "", "", 1, fmt.Errorf("ViperServer stream read: %w", err)
	}
	return parseViperServerEventStream(string(streamBytes), filepath.Base(vprPath), backend)
}

// parseViperServerEventStream parses ViperServer 3.x HTTP NDJSON/JSON-array responses into
// standard Silicon/Carbon output lines + exit code.
func parseViperServerEventStream(raw, vprBase, backend string) (string, string, int, error) {
	var events []map[string]any
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "[") {
		_ = json.Unmarshal([]byte(trimmed), &events)
	} else {
		sc := bufio.NewScanner(strings.NewReader(trimmed))
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for sc.Scan() {
			ln := strings.TrimSpace(sc.Text())
			if ln == "" {
				continue
			}
			var ev map[string]any
			if err := json.Unmarshal([]byte(ln), &ev); err == nil {
				events = append(events, ev)
			}
		}
	}

	if len(events) == 0 {
		return "", raw, 1, fmt.Errorf("empty/unparseable ViperServer response")
	}

	var errLines []string
	overallSeen := false
	overallSuccess := false

	formatVprPos := func(posObj map[string]any) string {
		if posObj == nil {
			return ""
		}
		start, _ := posObj["start"].(string)
		end, _ := posObj["end"].(string)
		if start == "" {
			return ""
		}
		// ViperServer encodes positions as "line:col" -> rewrite as (unit.vpr@line.col)
		startDot := strings.Replace(start, ":", ".", 1)
		if end != "" && end != start {
			endDot := strings.Replace(end, ":", ".", 1)
			return fmt.Sprintf("(%s@%s--%s)", vprBase, startDot, endDot)
		}
		return fmt.Sprintf("(%s@%s)", vprBase, startDot)
	}

	extractErrorsFromMsgBody := func(body map[string]any) {
		var resObj map[string]any
		if det, ok := body["details"].(map[string]any); ok {
			resObj, _ = det["result"].(map[string]any)
		}
		if resObj == nil {
			resObj, _ = body["result"].(map[string]any)
		}
		if resObj == nil {
			return
		}
		errs, _ := resObj["errors"].([]any)
		for _, item := range errs {
			em, ok := item.(map[string]any)
			if !ok {
				continue
			}
			text, _ := em["text"].(string)
			posStr := ""
			if posObj, ok := em["position"].(map[string]any); ok {
				posStr = formatVprPos(posObj)
			}
			idx := len(errLines)
			// Split multi-line Silicon text (first line is error message, trailing lines may be counterexample)
			parts := strings.SplitN(strings.TrimSpace(text), "\n", 2)
			firstLine := strings.TrimSpace(parts[0])
			line := fmt.Sprintf("  [%d] %s", idx, firstLine)
			if posStr != "" && !strings.Contains(line, ".vpr@") {
				line += " " + posStr
			}
			errLines = append(errLines, line)
			if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
				errLines = append(errLines, parts[1])
			} else if cexList, ok := em["counterexamples"].([]any); ok && len(cexList) > 0 {
				if firstCex, ok2 := cexList[0].(map[string]any); ok2 {
					if model, ok3 := firstCex["model"].(map[string]any); ok3 && len(model) > 0 {
						errLines = append(errLines, "      Counterexample:")
						for k, v := range model {
							if vm, ok4 := v.(map[string]any); ok4 {
								if val, ok5 := vm["value"]; ok5 {
									errLines = append(errLines, fmt.Sprintf("        %s -> %v", k, val))
									continue
								}
							}
							errLines = append(errLines, fmt.Sprintf("        %s -> %v", k, v))
						}
					}
				}
			} else if cex, ok := em["counterexample"].(map[string]any); ok && len(cex) > 0 {
				errLines = append(errLines, "      Counterexample:")
				for k, v := range cex {
					errLines = append(errLines, fmt.Sprintf("        %s -> %v", k, v))
				}
			}
		}
	}

	var entityErrs []map[string]any
	for _, ev := range events {
		msgType, _ := ev["msg_type"].(string)
		body, _ := ev["msg_body"].(map[string]any)
		switch msgType {
		case "ast_construction_result":
			if body != nil {
				if status, _ := body["status"].(string); status == "failure" {
					extractErrorsFromMsgBody(body)
				}
			}
		case "verification_result":
			if body == nil {
				continue
			}
			kind, _ := body["kind"].(string)
			status, _ := body["status"].(string)
			if kind == "overall" {
				overallSeen = true
				if status == "success" {
					overallSuccess = true
				} else {
					extractErrorsFromMsgBody(body)
				}
			} else if status == "failure" {
				entityErrs = append(entityErrs, body)
			}
		case "exception_report":
			if body != nil {
				msg, _ := body["message"].(string)
				if msg == "" {
					msg = fmt.Sprintf("%v", body)
				}
				errLines = append(errLines, "  [0] Verification failed: "+msg)
			}
		}
	}
	if !overallSeen && len(errLines) == 0 {
		// A cut-off answer lists only some failures: the functions it leaves out are not verified.
		return "", raw, 1, fmt.Errorf("ViperServer stopped before its overall result")
	}
	if len(errLines) == 0 && len(entityErrs) > 0 {
		for _, eb := range entityErrs {
			extractErrorsFromMsgBody(eb)
		}
	}

	// Out of memory on one function outweighs the overall result.
	if strings.Contains(raw, "OutOfMemoryError") && !strings.Contains(strings.Join(errLines, "\n"), "OutOfMemoryError") {
		errLines = append(errLines, fmt.Sprintf("  [%d] Verification failed: java.lang.OutOfMemoryError", len(errLines)))
	}

	if overallSeen && overallSuccess && len(errLines) == 0 {
		if backend == "carbon" {
			return "Carbon finished verification successfully (found 0 errors)", "", 0, nil
		}
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}
	if len(errLines) > 0 {
		header := fmt.Sprintf("Silicon found %d errors:\n", len(errLines))
		if backend == "carbon" {
			header = fmt.Sprintf("Carbon found %d errors:\n", len(errLines))
		}
		return header + strings.Join(errLines, "\n"), "", 1, nil
	}
	return "", raw, 1, fmt.Errorf("ViperServer did not report overall success")
}
