package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Overlapping MCP calls must each see only their own policy: an extern "C" program is always
// refused, and a clock program passes only under the policy that grants the clock. Run with -race.
func TestMCPSandboxConcurrentPolicyIsolation(t *testing.T) {
	externSrc := "package main\nextern \"C\" func getpid() i64\nfunc main(os OS) i64 {\n    return getpid()\n}\n"
	clockSrc := "package main\nfunc main(os OS) i64 {\n    clk := os.clock()\n    _ = clk.sleep_ms(1)\n    return 0\n}\n"
	clockPol := defaultSandboxPolicy()
	clockPol.AllowClock = true

	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for g := 0; g < 3; g++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			for i := 0; i < 8; i++ {
				if res := runMCPCheckProof(externSrc, defaultSandboxPolicy()); res["ok"] == true {
					errs <- "extern \"C\" program accepted under the sandbox policy"
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 8; i++ {
				if res := runMCPCheckProof(clockSrc, clockPol.clone()); res["ok"] != true {
					errs <- fmt.Sprintf("clock program refused under a policy that grants the clock: %v", res)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 8; i++ {
				if res := runMCPCheckProof(clockSrc, defaultSandboxPolicy()); res["ok"] == true {
					errs <- "clock program accepted under a policy without the clock"
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
}

// A timed-out aion_viper_verify returns only after its solver work has stopped: nothing keeps
// running against the removed temp dir, and no solver run starts after the reply.
func TestMCPViperTimeoutLeavesNothingRunning(t *testing.T) {
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()
	var active, started atomic.Int32
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		started.Add(1)
		active.Add(1)
		defer active.Add(-1)
		time.Sleep(600 * time.Millisecond)
		return "Silicon finished verification successfully in 0.1s.\n", "", 0, nil
	}
	pol := defaultSandboxPolicy()
	pol.TimeoutMs = 100
	res := runMCPViperVerify("package main\nfunc add(a i64, b i64) i64\n    requires a >= 0 && a <= 10 && b >= 0 && b <= 10\n    ensures result == a + b\n{\n    return a + b\n}\n",
		"", "silicon", true, 5, pol)
	if res["error_code"] != "E108_SANDBOX_TIMEOUT" {
		t.Fatalf("want E108_SANDBOX_TIMEOUT, got %v", res)
	}
	if n := active.Load(); n != 0 {
		t.Fatalf("%d solver run(s) still going after the timeout reply", n)
	}
	n := started.Load()
	time.Sleep(1500 * time.Millisecond)
	if m := started.Load(); m != n {
		t.Fatalf("%d solver run(s) started after the timeout reply", m-n)
	}
}

// Cancelling a confined solver run kills its whole process group, children included,
// and returns promptly even when a child still holds the output pipe.
func TestViperCancelKillsSolverProcessGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell and process groups")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	java := filepath.Join(dir, "java")
	script := fmt.Sprintf("#!/bin/sh\nsleep 30 &\necho $! > '%s'\nwait\n", pidFile)
	if err := os.WriteFile(java, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd, _, cleanup, err := newConfinedViperCmd(ctx, java, nil, java, "", dir, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	for start := time.Now(); len(raw) == 0 && time.Since(start) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
		raw, _ = os.ReadFile(pidFile)
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		t.Fatalf("fake solver did not start its child")
	}
	cancel()
	t0 := time.Now()
	_ = cmd.Wait()
	if d := time.Since(t0); d > 5*time.Second {
		t.Fatalf("cancelled solver run took %v to return", d)
	}
	var pid int
	fmt.Sscan(strings.TrimSpace(string(raw)), &pid)
	deadline := time.Now().Add(2 * time.Second)
	for viperProcessAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if viperProcessAlive(pid) {
		t.Fatalf("solver child %d survived the cancel", pid)
	}
}
