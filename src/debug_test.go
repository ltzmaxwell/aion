package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDebugInfoSourceLevelBreakpoint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("lldb/gdb batch test skipped on windows")
	}
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "dbg_demo.ao")
	src := `package main

func compute_answer(base i64) i64 {
    var scaled i64 = base * 6
    var answer i64 = scaled + 6
    return answer
}

func main() i64 {
    res := compute_answer(6)
    print_i64(res)
    return 0
}
`
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	u, d, err := loadUnit(srcPath, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	if _, pd := proveFile(u.File); pd != nil {
		t.Fatalf("proveFile: %+v", pd)
	}

	origDebug := debugInfoFlag
	debugInfoFlag = true
	defer func() { debugInfoFlag = origDebug }()

	binPath := filepath.Join(dir, "dbg_demo")
	if err := buildNative(u.File, binPath, nil); err != nil {
		t.Fatalf("buildNative -g failed: %v", err)
	}

	// 1. Verify runtime execution works identically under -g -O0.
	out, err := exec.Command(binPath).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "42" {
		t.Fatalf("debug binary run = (%q, %v), want 42", string(out), err)
	}

	// 2. Verify DWARF line table & symbol mapping to dbg_demo.ao.
	if runtime.GOOS == "darwin" {
		if dd, derr := exec.LookPath("dwarfdump"); derr == nil {
			dsym := binPath + ".dSYM"
			target := binPath
			if _, serr := os.Stat(dsym); serr == nil {
				target = dsym
			}
			ddOut, ddErr := exec.Command(dd, "--debug-line", target).CombinedOutput()
			if ddErr != nil || !strings.Contains(string(ddOut), "dbg_demo.ao") {
				t.Fatalf("dwarfdump --debug-line missing dbg_demo.ao: err=%v\n%s", ddErr, string(ddOut))
			}
		}
		if lldbPath, err := exec.LookPath("lldb"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			// Non-interactive static breakpoint resolution (works even without debugserver entitlement on CI)
			cmd := exec.CommandContext(ctx, lldbPath, "--batch", "--no-lldbinit",
				"-o", "breakpoint set --file dbg_demo.ao --line 6",
				"-o", "breakpoint list",
				"-o", "quit",
				binPath,
			)
			cmd.Stdin = nil
			dbgOut, derr := cmd.CombinedOutput()
			text := string(dbgOut)
			if derr != nil {
				t.Fatalf("lldb breakpoint check failed: %v\n%s", derr, text)
			}
			if !strings.Contains(text, "dbg_demo.ao:6") || !strings.Contains(text, "locations = 1") {
				t.Fatalf("expected lldb to resolve breakpoint at dbg_demo.ao:6 (locations = 1), got:\n%s", text)
			}
		}
		return
	}

	if gdbPath, err := exec.LookPath("gdb"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, gdbPath, "-batch",
			"-ex", "break dbg_demo.ao:6",
			"-ex", "run",
			"-ex", "bt",
			"-ex", "print answer",
			binPath,
		)
		dbgOut, derr := cmd.CombinedOutput()
		text := string(dbgOut)
		if derr != nil {
			t.Fatalf("gdb batch failed: %v\n%s", derr, text)
		}
		if !strings.Contains(text, "dbg_demo.ao:6") || !strings.Contains(text, "42") {
			t.Fatalf("expected gdb to resolve dbg_demo.ao:6 and answer=42, got:\n%s", text)
		}
		return
	}

	// Fallback if gdb is not installed on minimal Linux runner: inspect DWARF via readelf.
	if readelf, err := exec.LookPath("readelf"); err == nil {
		reOut, rerr := exec.Command(readelf, "--debug-dump=decodedline", binPath).CombinedOutput()
		if rerr != nil || !strings.Contains(string(reOut), "dbg_demo.ao") {
			t.Fatalf("expected DWARF decodedline to reference dbg_demo.ao, err=%v:\n%s", rerr, string(reOut))
		}
	}
}
