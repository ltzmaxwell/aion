package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSimDeterminismAndVirtualClock(t *testing.T) {
	code := `package main

func main(os OS) i64 {
    io := os.io()
    clk := os.clock()
    rng := os.rand()
    sp := os.spawn()
    net := os.net()
    d := os.dir("sim_node")

    t0 := clk.now_ms()
    lfd := net.listen(0)
    port := net.port(lfd)

    // Spawn server fiber that sleeps 30 seconds of virtual time then replies
    srv := sp.run(func() i64 {
        cfd := net.accept_timeout(lfd, 50000)
        if cfd < 0 {
            return 1
        }
        req := net.read(cfd, 1024)
        clk.sleep_ms(30000)
        _ = net.write(cfd, "pong:" + req)
        _ = net.close(cfd)
        return 0
    })

    // Client sleeps 10 seconds of virtual time, writes to VFS, then talks to server
    clk.sleep_ms(10000)
    _ = d.write_str("state.txt", "val=" + i64_to_str(rng.range(1, 1000000)))
    saved := d.read_str("state.txt")

    fd := net.connect("127.0.0.1", port)
    assert(fd >= 0)
    _ = net.write(fd, saved)
    reply := net.read(fd, 1024)
    _ = net.close(fd)
    rc := sp.join(srv)
    _ = net.close(lfd)

    assert(rc == 0)
    t1 := clk.now_ms()
    assert(t1 - t0 >= 40000)
    io.println(reply + "@t=" + i64_to_str(t1))
    return 0
}
`
	td := t.TempDir()
	ao := filepath.Join(td, "sim_basic.ao")
	if err := os.WriteFile(ao, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := defaultSimConfig()
	cfg.SeedStart, cfg.SeedEnd = 12345, 12345
	cfg.DelayMinMs, cfg.DelayMaxMs = 5, 20

	tWall0 := time.Now()
	rep1, diag, err := runSimSweep(ao, cfg)
	wallMs := time.Since(tWall0).Milliseconds()
	if err != nil || diag != nil {
		t.Fatalf("sim run 1 failed: err=%v diag=%+v", err, diag)
	}
	if !rep1.AllPassed || rep1.SampleRun == nil {
		t.Fatalf("expected sim run 1 pass, got %+v", rep1)
	}
	if !strings.HasPrefix(rep1.SampleRun.Stdout, "pong:val=") {
		t.Fatalf("expected full round-trip pong:val=... reply, got %q", rep1.SampleRun.Stdout)
	}
	// 40 seconds of simulated virtual sleep must complete in well under 5 seconds of real wall time (incl. compile).
	if rep1.SampleRun.DurationMs > 2000 {
		t.Fatalf("virtual clock too slow: exec took %d ms for 40s virtual sleep", rep1.SampleRun.DurationMs)
	}

	// Run again with identical seed -> must produce BIT-IDENTICAL output & hash!
	rep2, diag, err := runSimSweep(ao, cfg)
	if err != nil || diag != nil || !rep2.AllPassed {
		t.Fatalf("sim run 2 failed: err=%v diag=%+v rep=%+v", err, diag, rep2)
	}
	if rep1.SampleRun.Stdout != rep2.SampleRun.Stdout || rep1.SampleRun.OutputHash != rep2.SampleRun.OutputHash {
		t.Fatalf("NON-DETERMINISM DETECTED!\nrun1: %q (%s)\nrun2: %q (%s)",
			rep1.SampleRun.Stdout, rep1.SampleRun.OutputHash,
			rep2.SampleRun.Stdout, rep2.SampleRun.OutputHash)
	}

	// Different seed -> different random value!
	cfgDiff := cfg
	cfgDiff.SeedStart, cfgDiff.SeedEnd = 54321, 54321
	rep3, _, err := runSimSweep(ao, cfgDiff)
	if err != nil || !rep3.AllPassed {
		t.Fatalf("sim run 3 failed: %v %+v", err, rep3)
	}
	if rep3.SampleRun.Stdout == rep1.SampleRun.Stdout {
		t.Fatalf("different seeds produced identical output: %q", rep3.SampleRun.Stdout)
	}
	t.Logf("Determinism verified (wall=%dms, exec=%dms): %s", wallMs, rep1.SampleRun.DurationMs, strings.TrimSpace(rep1.SampleRun.Stdout))
}

func TestSimFaultInjectionShrinkAndReplay(t *testing.T) {
	// A buggy protocol that fails whenever a packet is dropped (no retry).
	code := `package main

func main(os OS) i64 {
    net := os.net()
    sp := os.spawn()
    lfd := net.listen(0)
    port := net.port(lfd)

    srv := sp.run(func() i64 {
        var handled i64 = 0
        for handled < 8 {
            cfd := net.accept_timeout(lfd, 5000)
            if cfd < 0 {
                return 1
            }
            msg := net.read(cfd, 1024)
            if len(msg) > 0 {
                _ = net.write(cfd, "ack:" + msg)
            }
            _ = net.close(cfd)
            handled = handled + 1
        }
        return 0
    })

    var i i64 = 0
    var failed i64 = 0
    for i < 8 {
        fd := net.connect("127.0.0.1", port)
        _ = net.write(fd, "msg-" + i64_to_str(i))
        ack := net.read(fd, 1024)
        _ = net.close(fd)
        if len(ack) == 0 {
            failed = 1
        }
        i = i + 1
    }
    _ = sp.join(srv)
    _ = net.close(lfd)
    if failed == 1 {
        return 1
    }
    return 0
}
`
	td := t.TempDir()
	ao := filepath.Join(td, "sim_drop_bug.ao")
	if err := os.WriteFile(ao, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := defaultSimConfig()
	cfg.SeedStart, cfg.SeedEnd = 1, 20
	cfg.DropBps = 2500 // 25% drop rate -> multiple drops per run
	cfg.Shrink = true
	cfg.ShrinkOut = filepath.Join(td, "min_faults.json")

	rep, diag, err := runSimSweep(ao, cfg)
	if err != nil || diag != nil {
		t.Fatalf("sweep failed unexpectedly: err=%v diag=%+v", err, diag)
	}
	if rep.AllPassed || rep.FirstFail == nil {
		t.Fatalf("expected fault injection to catch unretried drop bug")
	}
	if rep.Shrunk == nil {
		t.Fatalf("expected shrink result")
	}
	if rep.Shrunk.MinimizedFaults != 1 {
		t.Fatalf("expected shrinker to minimize failure to 1 single packet drop, got %d -> %d (%+v)",
			rep.Shrunk.OriginalFaults, rep.Shrunk.MinimizedFaults, rep.Shrunk.Faults)
	}

	// Replay with exact minimized fault file -> MUST reproduce failure deterministically!
	replayCfg := cfg
	replayCfg.SeedStart, replayCfg.SeedEnd = rep.FirstFail.Seed, rep.FirstFail.Seed
	replayCfg.FaultFile = rep.Shrunk.FaultFile
	replayCfg.Shrink = false
	repReplay, _, err := runSimSweep(ao, replayCfg)
	if err != nil {
		t.Fatalf("replay error: %v", err)
	}
	if repReplay.AllPassed {
		t.Fatalf("replay with minimized fault file did NOT reproduce failure!")
	}
	t.Logf("Shrunk %d faults -> %d minimal fault on seed %d; replay verified: %s",
		rep.Shrunk.OriginalFaults, rep.Shrunk.MinimizedFaults, rep.FirstFail.Seed, rep.Shrunk.ReplayCmd)
}

func TestSimTM2ChaosAndCanaryShrink(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(".."); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	ao := filepath.Join("apps", "tm2-sim", "main.ao")
	if _, err := os.Stat(ao); err != nil {
		t.Skipf("skipping tm2-sim chaos test (moved to aion.land repo): %v", err)
	}

	// 1. Healthy 4-validator BFT2 cluster survives 25 seeded chaos runs (drops, delays, partitions, torn WAL writes)
	cfg := defaultSimConfig()
	cfg.SeedStart, cfg.SeedEnd = 1, 25
	cfg.DropBps = 1500
	cfg.DelayMinMs, cfg.DelayMaxMs = 5, 40
	cfg.Partition = true
	cfg.CrashWAL = true
	rep, diag, err := runSimSweep(ao, cfg)
	if err != nil || diag != nil {
		t.Fatalf("healthy tm2 chaos sweep error: err=%v diag=%+v", err, diag)
	}
	if !rep.AllPassed {
		t.Fatalf("healthy tm2 chaos sweep failed: %+v", rep.FirstFail)
	}

	// 2. Buggy canary (--inject-bug=skip-quorum) caught, shrunk, and replayed bit-for-bit!
	td := t.TempDir()
	bugCfg := cfg
	bugCfg.SeedStart, bugCfg.SeedEnd = 1, 25
	bugCfg.Shrink = true
	bugCfg.ShrinkOut = filepath.Join(td, "tm2_min.json")
	bugCfg.RunArgs = []string{"--inject-bug=skip-quorum"}
	bugRep, diag, err := runSimSweep(ao, bugCfg)
	if err != nil || diag != nil {
		t.Fatalf("buggy tm2 sweep error: err=%v diag=%+v", err, diag)
	}
	if bugRep.AllPassed || bugRep.FirstFail == nil || bugRep.Shrunk == nil {
		t.Fatalf("expected buggy canary to fail and shrink, got %+v", bugRep)
	}
	if !strings.Contains(bugRep.FirstFail.Stdout, "BFT SAFETY VIOLATION") {
		t.Fatalf("expected BFT SAFETY VIOLATION in stdout, got %q", bugRep.FirstFail.Stdout)
	}
	if bugRep.Shrunk.MinimizedFaults < 1 || bugRep.Shrunk.MinimizedFaults > bugRep.Shrunk.OriginalFaults {
		t.Fatalf("unexpected shrunk fault count: %d -> %d", bugRep.Shrunk.OriginalFaults, bugRep.Shrunk.MinimizedFaults)
	}

	// 3. Exact replay of minimized fault schedule reproduces the exact BFT SAFETY VIOLATION!
	replayCfg := bugCfg
	replayCfg.SeedStart, replayCfg.SeedEnd = bugRep.FirstFail.Seed, bugRep.FirstFail.Seed
	replayCfg.FaultFile = bugRep.Shrunk.FaultFile
	replayCfg.Shrink = false
	rRep, _, err := runSimSweep(ao, replayCfg)
	if err != nil || rRep.AllPassed {
		t.Fatalf("minimized replay failed to reproduce BFT bug: err=%v rep=%+v", err, rRep)
	}
	t.Logf("TM2 BFT2 chaos: 25/25 healthy seeds passed (%dms); canary caught on seed %d & shrunk %d -> %d faults",
		rep.DurationMs, bugRep.FirstFail.Seed, bugRep.Shrunk.OriginalFaults, bugRep.Shrunk.MinimizedFaults)
}

func TestSimVerifiableLLMPipelineAndFraudProof(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(".."); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	ao := filepath.Join("apps", "llm-verify-sim", "main.ao")
	cfg := defaultSimConfig()
	cfg.SeedStart, cfg.SeedEnd = 1, 10
	cfg.DropBps = 1500
	cfg.DelayMinMs, cfg.DelayMaxMs = 5, 30
	rep, diag, err := runSimSweep(ao, cfg)
	if err != nil || diag != nil {
		t.Fatalf("verifiable llm sim error: err=%v diag=%+v", err, diag)
	}
	if !rep.AllPassed {
		t.Fatalf("verifiable llm sim failed: %+v", rep.FirstFail)
	}
	if rep.SampleRun == nil || !strings.Contains(rep.SampleRun.Stdout, "pipeline_parity=EXACT") || !strings.Contains(rep.SampleRun.Stdout, "verdict=WORKER_B_SLASHED") {
		t.Fatalf("unexpected verifiable llm output: %+v", rep.SampleRun)
	}
	t.Logf("Verifiable LLM 10/10 chaos seeds passed (%dms): %s", rep.DurationMs, strings.TrimSpace(rep.SampleRun.Stdout))
}
