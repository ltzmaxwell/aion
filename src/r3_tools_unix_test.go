//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunnerTimeLimitAndCleanup(t *testing.T) {
	const c = `#define _GNU_SOURCE 1
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
int64_t start_child(void) {
    pid_t p = fork();
    if (p == 0) { for (;;) sleep(1); }
    FILE* f = fopen(getenv("PID_FILE"), "w");
    fprintf(f, "%d %d\n", (int)getpid(), (int)p);
    fclose(f);
    return 0;
}
`
	const hang = "package p\nextern \"C\" func start_child() i64\nfunc test_fast() { }\nfunc test_hang() {\n    _ = start_child()\n    var i i64 = 0\n    for i < 10 { i = i + 0 }\n}\n"
	dir := writeTree(t, map[string]string{"q.c": c, "p/p_test.ao": hang, "q/q_test.ao": strings.Replace(hang, "package p", "package q", 1),
		"w/w_test.ao": "package w\nfunc test_thread() {\n    h := thread_spawn(func() i64 {\n        for true { _ = sleep_ms(10) }\n        return 0\n    })\n    _ = h\n}\n"})
	gone := func(pidFile string) {
		t.Helper()
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range strings.Fields(string(raw)) {
			pid, _ := strconv.Atoi(f)
			for i := 0; syscall.Kill(pid, 0) == nil; i++ {
				if i > 300 {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					t.Fatalf("process %d is still running", pid)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	}
	t.Setenv("PID_FILE", filepath.Join(dir, "pids1"))
	_, errOut, code := runAionc(t, dir, "test", "--timeout", "1s", "--c-src", filepath.Join(dir, "q.c"), "p")
	if code != 1 || !strings.Contains(errOut, "test_hang: stopped after the time limit of 1s") {
		t.Fatalf("rc=%d\n%s", code, errOut)
	}
	gone(filepath.Join(dir, "pids1"))

	_, errOut, code = runAionc(t, dir, "test", "--timeout=1s", "w")
	if code != 1 || !strings.Contains(errOut, "test_thread: stopped after the time limit of 1s while waiting for a thread") {
		t.Fatalf("rc=%d\n%s", code, errOut)
	}
	for _, bad := range []string{"soon", "-3s", "1.5.2s"} {
		if _, _, code = runAionc(t, dir, "test", "--timeout", bad, "p"); code != 2 {
			t.Errorf("--timeout %s: rc=%d, want 2", bad, code)
		}
	}

	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		pids := filepath.Join(dir, "pids_"+strconv.Itoa(int(sig)))
		cmd := exec.Command(toolsAionc(t), "test", "--c-src", filepath.Join(dir, "q.c"), "q")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PID_FILE="+pids)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for i := 0; ; i++ {
			if raw, _ := os.ReadFile(pids); strings.HasSuffix(string(raw), "\n") {
				break
			}
			if i > 3000 {
				_ = cmd.Process.Kill()
				t.Fatal("the hanging test never started")
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = cmd.Process.Signal(sig)
		_ = cmd.Wait()
		gone(pids)
	}
}
