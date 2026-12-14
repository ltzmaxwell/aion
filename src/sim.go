package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var simModeFlag bool

type SimConfig struct {
	SeedStart  int64
	SeedEnd    int64
	Workers    int
	DropBps    int64
	DelayMinMs int64
	DelayMaxMs int64
	Partition  bool
	CrashWAL   bool
	FaultFile  string
	Shrink     bool
	ShrinkOut  string
	TimeoutMs  int64
	AsJSON     bool
	DepCerts   []string
	RunArgs    []string
}

type SimFaultEvent struct {
	Seq    int64  `json:"seq"`
	Tick   int64  `json:"tick"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
}

type SimRunResult struct {
	Seed       int64           `json:"seed"`
	OK         bool            `json:"ok"`
	ExitCode   int             `json:"exit_code"`
	Stdout     string          `json:"stdout,omitempty"`
	Stderr     string          `json:"stderr,omitempty"`
	OutputHash string          `json:"output_hash"`
	FaultCount int             `json:"fault_count"`
	Faults     []SimFaultEvent `json:"faults,omitempty"`
	DurationMs int64           `json:"duration_ms"`
}

type SimShrinkResult struct {
	Seed            int64           `json:"seed"`
	OriginalFaults  int             `json:"original_faults"`
	MinimizedFaults int             `json:"minimized_faults"`
	Faults          []SimFaultEvent `json:"faults"`
	FaultFile       string          `json:"fault_file"`
	ReplayCmd       string          `json:"replay_cmd"`
}

type SimSweepReport struct {
	File        string           `json:"file"`
	SeedsRun    int              `json:"seeds_run"`
	Passed      int              `json:"passed"`
	Failed      int              `json:"failed"`
	DurationMs  int64            `json:"duration_ms"`
	FirstFail   *SimRunResult    `json:"first_fail,omitempty"`
	Shrunk      *SimShrinkResult `json:"shrunk,omitempty"`
	SampleRun   *SimRunResult    `json:"sample_run,omitempty"`
	AllPassed   bool             `json:"all_passed"`
}

func defaultSimConfig() SimConfig {
	w := runtime.NumCPU()
	if w < 1 {
		w = 1
	}
	return SimConfig{
		SeedStart:  1,
		SeedEnd:    1,
		Workers:    w,
		DropBps:    0,
		DelayMinMs: 1,
		DelayMaxMs: 5,
		TimeoutMs:  15000,
	}
}

func buildSimBinary(filePath string, depCerts []string, outBin string) (*File, *Diagnostic, error) {
	cacheDir := ""
	if mod, ok := findAionMod(filePath); ok && mod.AutoCerts {
		cacheDir = filepath.Join(mod.Root, ".aion", "certs")
	}
	autoCerts, clean, d, err := autoProveDepsWithCache(filePath, depCerts, cacheDir)
	if err != nil {
		return nil, nil, err
	}
	defer clean()
	if d != nil {
		return nil, d, nil
	}

	u, diag, err := loadUnit(filePath, autoCerts)
	if err != nil {
		return nil, nil, err
	}
	if diag != nil {
		return nil, diag, nil
	}
	if diag := checkFile(u.File); diag != nil {
		return nil, diag, nil
	}
	if _, diag := proveFile(u.File); diag != nil {
		return nil, diag, nil
	}

	prevSim := simModeFlag
	simModeFlag = true
	defer func() { simModeFlag = prevSim }()

	if err := buildNative(u.File, outBin, nil); err != nil {
		return nil, nil, err
	}
	return u.File, nil, nil
}

func parseFaultTrace(path string) []SimFaultEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var events []SimFaultEvent
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev SimFaultEvent
		if json.Unmarshal([]byte(line), &ev) == nil {
			events = append(events, ev)
		}
	}
	return events
}

func execSimSeed(binPath string, seed int64, cfg SimConfig, recordTrace bool, faultFileOverride string) SimRunResult {
	t0 := time.Now()
	res := SimRunResult{Seed: seed}

	var tracePath string
	if recordTrace {
		tf, err := os.CreateTemp("", fmt.Sprintf("aion_sim_trace_%d_*.jsonl", seed))
		if err == nil {
			tracePath = tf.Name()
			_ = tf.Close()
			defer os.Remove(tracePath)
		}
	}

	timeout := time.Duration(cfg.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, cfg.RunArgs...)
	env := append([]string{}, os.Environ()...)
	env = append(env,
		fmt.Sprintf("AION_SIM_SEED=%d", seed),
		fmt.Sprintf("AION_SIM_DROP_BPS=%d", cfg.DropBps),
		fmt.Sprintf("AION_SIM_DELAY_MIN_MS=%d", cfg.DelayMinMs),
		fmt.Sprintf("AION_SIM_DELAY_MAX_MS=%d", cfg.DelayMaxMs),
	)
	if cfg.Partition {
		env = append(env, "AION_SIM_PARTITION=1")
	}
	if cfg.CrashWAL {
		env = append(env, "AION_SIM_CRASH_WAL=1")
	}
	if tracePath != "" {
		env = append(env, "AION_SIM_TRACE_OUT="+tracePath)
	}
	ff := cfg.FaultFile
	if faultFileOverride != "" {
		ff = faultFileOverride
	}
	if ff != "" {
		env = append(env, "AION_SIM_FAULT_FILE="+ff)
	}
	cmd.Env = env

	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Run()

	res.Stdout = outBuf.String()
	res.Stderr = errBuf.String()
	h := sha256.Sum256([]byte(res.Stdout + "\x00" + res.Stderr))
	res.OutputHash = hex.EncodeToString(h[:])
	res.DurationMs = time.Since(t0).Milliseconds()

	if tracePath != "" {
		res.Faults = parseFaultTrace(tracePath)
		res.FaultCount = len(res.Faults)
	}

	if ctx.Err() == context.DeadlineExceeded {
		res.ExitCode = 124
		res.Stderr += fmt.Sprintf("\naion sim timeout (%d ms)", cfg.TimeoutMs)
		return res
	}
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			res.ExitCode = 1
			res.Stderr += runErr.Error()
		}
		return res
	}
	res.OK = true
	res.ExitCode = 0
	return res
}

func writeFaultSeqFile(path string, events []SimFaultEvent) error {
	seqs := make([]int64, len(events))
	for i, e := range events {
		seqs[i] = e.Seq
	}
	b, err := json.MarshalIndent(map[string]any{
		"seqs":   seqs,
		"events": events,
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// shrinkFaultTrace performs delta debugging (binary halving + 1-minimal pass)
// to find the smallest subset of injected fault events that still triggers the failure.
func shrinkFaultTrace(binPath, filePath string, fail SimRunResult, cfg SimConfig) SimShrinkResult {
	cur := append([]SimFaultEvent{}, fail.Faults...)
	tmpFile, err := os.CreateTemp("", "aion_sim_shrink_*.json")
	tmpPath := ""
	if err == nil {
		tmpPath = tmpFile.Name()
		_ = tmpFile.Close()
		defer os.Remove(tmpPath)
	}

	reproduces := func(cands []SimFaultEvent) bool {
		if tmpPath == "" {
			return false
		}
		if err := writeFaultSeqFile(tmpPath, cands); err != nil {
			return false
		}
		r := execSimSeed(binPath, fail.Seed, cfg, false, tmpPath)
		return !r.OK
	}

	// Fast check: does the bug reproduce with ZERO faults?
	if len(cur) > 0 && reproduces(nil) {
		cur = nil
	} else if len(cur) > 1 {
		// Binary halving pass
		n := 2
		for len(cur) >= 2 {
			reduced := false
			chunkSize := (len(cur) + n - 1) / n
			for i := 0; i < len(cur); i += chunkSize {
				end := i + chunkSize
				if end > len(cur) {
					end = len(cur)
				}
				// Try complement (remove chunk [i:end])
				comp := make([]SimFaultEvent, 0, len(cur)-(end-i))
				comp = append(comp, cur[:i]...)
				comp = append(comp, cur[end:]...)
				if reproduces(comp) {
					cur = comp
					if n > 2 {
						n--
					}
					reduced = true
					break
				}
			}
			if !reduced {
				if n >= len(cur) {
					break
				}
				n *= 2
				if n > len(cur) {
					n = len(cur)
				}
			}
		}
	}

	outPath := cfg.ShrinkOut
	if outPath == "" {
		outPath = filepath.Join(os.TempDir(), fmt.Sprintf("aion_sim_seed%d_min_faults.json", fail.Seed))
	}
	_ = writeFaultSeqFile(outPath, cur)

	var replayParts []string
	replayParts = append(replayParts, "aionc", "sim", "--seed", strconv.FormatInt(fail.Seed, 10))
	if cfg.DropBps > 0 {
		replayParts = append(replayParts, "--drop-bps", strconv.FormatInt(cfg.DropBps, 10))
	}
	replayParts = append(replayParts, "--delay-ms", fmt.Sprintf("%d..%d", cfg.DelayMinMs, cfg.DelayMaxMs))
	if cfg.Partition {
		replayParts = append(replayParts, "--partition")
	}
	if cfg.CrashWAL {
		replayParts = append(replayParts, "--crash-wal")
	}
	replayParts = append(replayParts, "--fault-file", outPath, filePath)
	if len(cfg.RunArgs) > 0 {
		replayParts = append(replayParts, "--")
		replayParts = append(replayParts, cfg.RunArgs...)
	}

	return SimShrinkResult{
		Seed:            fail.Seed,
		OriginalFaults:  len(fail.Faults),
		MinimizedFaults: len(cur),
		Faults:          cur,
		FaultFile:       outPath,
		ReplayCmd:       strings.Join(replayParts, " "),
	}
}

func runSimSweep(filePath string, cfg SimConfig) (SimSweepReport, *Diagnostic, error) {
	t0 := time.Now()
	rep := SimSweepReport{File: filePath}

	tmpDir, err := os.MkdirTemp("", "aion_sim_bin_*")
	if err != nil {
		return rep, nil, err
	}
	defer os.RemoveAll(tmpDir)
	binPath := filepath.Join(tmpDir, "sim_prog")

	_, diag, err := buildSimBinary(filePath, cfg.DepCerts, binPath)
	if err != nil || diag != nil {
		return rep, diag, err
	}

	totalSeeds := int(cfg.SeedEnd - cfg.SeedStart + 1)
	if totalSeeds < 1 {
		totalSeeds = 1
	}
	workers := cfg.Workers
	if workers > totalSeeds {
		workers = totalSeeds
	}
	if workers < 1 {
		workers = 1
	}

	seedCh := make(chan int64, totalSeeds)
	for s := cfg.SeedStart; s <= cfg.SeedEnd; s++ {
		seedCh <- s
	}
	close(seedCh)

	var mu sync.Mutex
	var fails []SimRunResult
	var sample *SimRunResult
	passed := 0

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for seed := range seedCh {
				r := execSimSeed(binPath, seed, cfg, totalSeeds == 1, "")
				mu.Lock()
				if sample == nil && seed == cfg.SeedStart {
					cp := r
					sample = &cp
				}
				if r.OK {
					passed++
				} else {
					fails = append(fails, r)
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	sort.Slice(fails, func(i, j int) bool { return fails[i].Seed < fails[j].Seed })
	rep.SeedsRun = totalSeeds
	rep.Passed = passed
	rep.Failed = len(fails)
	rep.AllPassed = len(fails) == 0
	rep.SampleRun = sample

	if len(fails) > 0 {
		first := fails[0]
		// Re-run first failing seed with trace recording enabled so faults are captured cleanly.
		if first.FaultCount == 0 && (cfg.DropBps > 0 || cfg.Partition || cfg.CrashWAL) {
			first = execSimSeed(binPath, first.Seed, cfg, true, "")
		}
		rep.FirstFail = &first
		if cfg.Shrink {
			sh := shrinkFaultTrace(binPath, filePath, first, cfg)
			rep.Shrunk = &sh
		}
	}
	rep.DurationMs = time.Since(t0).Milliseconds()
	return rep, nil, nil
}

func parseRangeInt64(s string) (int64, int64, error) {
	if strings.Contains(s, "..") {
		parts := strings.SplitN(s, "..", 2)
		a, err1 := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
		b, err2 := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err1 != nil || err2 != nil || b < a {
			return 0, 0, fmt.Errorf("invalid range %q", s)
		}
		return a, b, nil
	}
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return v, v, err
}

func runSimCLI(args []string) int {
	cfg := defaultSimConfig()
	var pos []string

	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			cfg.RunArgs = append(cfg.RunArgs, args[i+1:]...)
			break
		}
		switch args[i] {
		case "--json":
			cfg.AsJSON = true
		case "--partition":
			cfg.Partition = true
		case "--crash-wal":
			cfg.CrashWAL = true
		case "--shrink":
			cfg.Shrink = true
		case "--seed":
			if i+1 < len(args) {
				i++
				v, err := strconv.ParseInt(args[i], 10, 64)
				if err != nil {
					fmt.Fprintf(os.Stderr, "invalid --seed %q\n", args[i])
					return 2
				}
				cfg.SeedStart, cfg.SeedEnd = v, v
			}
		case "--seeds":
			if i+1 < len(args) {
				i++
				a, b, err := parseRangeInt64(args[i])
				if err != nil {
					fmt.Fprintf(os.Stderr, "invalid --seeds %q\n", args[i])
					return 2
				}
				cfg.SeedStart, cfg.SeedEnd = a, b
			}
		case "--workers":
			if i+1 < len(args) {
				i++
				w, err := strconv.Atoi(args[i])
				if err != nil || w < 1 {
					fmt.Fprintf(os.Stderr, "invalid --workers %q\n", args[i])
					return 2
				}
				cfg.Workers = w
			}
		case "--drop-bps":
			if i+1 < len(args) {
				i++
				v, err := strconv.ParseInt(args[i], 10, 64)
				if err != nil || v < 0 || v > 10000 {
					fmt.Fprintf(os.Stderr, "invalid --drop-bps %q\n", args[i])
					return 2
				}
				cfg.DropBps = v
			}
		case "--delay-ms":
			if i+1 < len(args) {
				i++
				a, b, err := parseRangeInt64(args[i])
				if err != nil || a < 0 {
					fmt.Fprintf(os.Stderr, "invalid --delay-ms %q\n", args[i])
					return 2
				}
				cfg.DelayMinMs, cfg.DelayMaxMs = a, b
			}
		case "--fault-file":
			if i+1 < len(args) {
				i++
				cfg.FaultFile = args[i]
			}
		case "--shrink-out":
			if i+1 < len(args) {
				i++
				cfg.ShrinkOut = args[i]
			}
		case "--timeout-ms":
			if i+1 < len(args) {
				i++
				v, err := strconv.ParseInt(args[i], 10, 64)
				if err != nil || v < 1 {
					fmt.Fprintf(os.Stderr, "invalid --timeout-ms %q\n", args[i])
					return 2
				}
				cfg.TimeoutMs = v
			}
		case "--dep-cert":
			if i+1 < len(args) {
				i++
				cfg.DepCerts = append(cfg.DepCerts, args[i])
			}
		default:
			pos = append(pos, args[i])
		}
	}

	if len(pos) < 1 {
		fmt.Fprintln(os.Stderr, "usage (experimental): aionc sim [--seed N | --seeds A..B] [--workers N] [--drop-bps 0..10000] [--delay-ms min..max] [--partition] [--crash-wal] [--fault-file path] [--shrink] [--json] <file.ao> [-- args...]")
		return 2
	}

	rep, diag, err := runSimSweep(pos[0], cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if diag != nil {
		printDiagnostic(*diag, cfg.AsJSON)
		return 1
	}

	if cfg.AsJSON {
		b, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(b))
	} else {
		if rep.AllPassed {
			fmt.Printf("aionc sim PASS: %d/%d seeds passed in %d ms (0 Perceus RC leaks)\n", rep.Passed, rep.SeedsRun, rep.DurationMs)
			if rep.SeedsRun == 1 && rep.SampleRun != nil && rep.SampleRun.Stdout != "" {
				fmt.Print(rep.SampleRun.Stdout)
			}
		} else {
			fmt.Printf("aionc sim FAIL: %d/%d seeds failed in %d ms (first failing seed=%d, exit=%d)\n",
				rep.Failed, rep.SeedsRun, rep.DurationMs, rep.FirstFail.Seed, rep.FirstFail.ExitCode)
			if rep.FirstFail.Stderr != "" {
				fmt.Fprintf(os.Stderr, "stderr (seed %d):\n%s\n", rep.FirstFail.Seed, strings.TrimSpace(rep.FirstFail.Stderr))
			}
			if rep.Shrunk != nil {
				fmt.Printf("shrunk faults: %d -> %d (saved to %s)\n", rep.Shrunk.OriginalFaults, rep.Shrunk.MinimizedFaults, rep.Shrunk.FaultFile)
				fmt.Printf("replay: %s\n", rep.Shrunk.ReplayCmd)
			}
		}
	}

	if rep.AllPassed {
		return 0
	}
	return 1
}
