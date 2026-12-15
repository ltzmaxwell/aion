package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodegenOptPreservesExactTrapLineAndStackGuard(t *testing.T) {
	dir := t.TempDir()

	// 1. Mix non-trapping elided arithmetic with a trapping division on line 14:
	//    stack trace MUST still report exact line 14!
	src := `package main

func trigger_trap(xs []u8, denom i64) i64
    requires len(xs) == 4
{
    var i i64 = 0
    var acc i64 = 0
    for i < 4
        invariant i >= 0 && i <= 4
        invariant acc >= 0 && acc <= i * 255
    {
        var b u8 = xs[i]
        acc = acc + i64(b)
        i = i + 1
    }
    return acc / denom
}

func main() i64 {
    var xs []u8 = make([]u8, 4)
    xs[0] = u8(10)
    return trigger_trap(xs, 0)
}
`
	aoPath := filepath.Join(dir, "trap_line.ao")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(aoPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, diag)
	}
	if _, pdiag := proveFile(u.File); pdiag != nil {
		t.Fatalf("proveFile: %+v", pdiag)
	}
	csrc, err := genC(u.File)
	if err != nil {
		t.Fatalf("genC: %v", err)
	}
	// Verify lazy GPU/crypto exclusion on plain programs
	if strings.Contains(csrc, "aion_cap_gpu_") || strings.Contains(csrc, "aion_ed25519_") {
		t.Fatalf("expected unused GPU/crypto runtimes to be omitted from generated C")
	}
	// Verify loop body omitted aion_trace_set_line(12LL..14LL)
	if strings.Contains(csrc, "aion_trace_set_line(12LL)") || strings.Contains(csrc, "aion_trace_set_line(13LL)") || strings.Contains(csrc, "aion_trace_set_line(14LL)") {
		t.Fatalf("expected proven non-trapping loop body statements to omit aion_trace_set_line")
	}
	// Verify trapping return on line 16 kept aion_trace_set_line(16LL)
	if !strings.Contains(csrc, "aion_trace_set_line(16LL)") {
		t.Fatalf("expected trapping division on line 16 to keep aion_trace_set_line(16LL)")
	}
	binPath := filepath.Join(dir, "trap_line")
	if err := buildNative(u.File, binPath, nil); err != nil {
		t.Fatalf("buildNative: %v", err)
	}
	out, runErr := exec.Command(binPath).CombinedOutput()
	if runErr == nil {
		t.Fatalf("expected division by zero trap, got exit 0")
	}
	outStr := string(out)
	if !strings.Contains(outStr, "division by zero") || !strings.Contains(outStr, "trap_line.ao:16 (trigger_trap)") || !strings.Contains(outStr, "trap_line.ao:22 (main)") {
		t.Fatalf("exact trap line lost in stack trace:\n%s", outStr)
	}
}
