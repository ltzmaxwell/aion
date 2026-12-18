package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func constsDiag(t *testing.T, src string) *Diagnostic {
	t.Helper()
	f, d := parseFile("limits.ao", src)
	if d != nil {
		t.Fatalf("parse: %s", d.Message)
	}
	return resolveConsts(f)
}

// Doubling a constant 21 times from a 2-byte string would build a 4 MiB string from a few lines.
func TestSandboxLimitsConstStringDoubling(t *testing.T) {
	var b strings.Builder
	b.WriteString("package main\nconst s0 = \"ab\"\n")
	for i := 1; i <= 21; i++ {
		fmt.Fprintf(&b, "const s%d = s%d + s%d\n", i, i-1, i-1)
	}
	b.WriteString("func main() i64 { return 0 }\n")
	d := constsDiag(t, b.String())
	if d == nil || !strings.Contains(d.Message, "constant string longer than") {
		t.Fatalf("want the constant string cap, got %+v", d)
	}
}

// Many constants that each copy a large one, or many uses of it, are counted together.
func TestSandboxLimitsConstStringBudget(t *testing.T) {
	var b strings.Builder
	b.WriteString("package main\nconst s0 = \"ab\"\n")
	for i := 1; i <= 19; i++ { // s19 is 1 MiB
		fmt.Fprintf(&b, "const s%d = s%d + s%d\n", i, i-1, i-1)
	}
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "const t%d = s19\n", i)
	}
	b.WriteString("func main() i64 { return 0 }\n")
	if d := constsDiag(t, b.String()); d == nil || !strings.Contains(d.Message, "compile-time budget") {
		t.Fatalf("want the budget error for 40 copies, got %+v", d)
	}

	uses := strings.Repeat("    x = len(s19)\n", 40)
	src := strings.Split(b.String(), "const t0")[0] + "func main() i64 {\n    var x i64 = 0\n" + uses + "    return x\n}\n"
	if d := constsDiag(t, src); d == nil || !strings.Contains(d.Message, "compile-time budget") {
		t.Fatalf("want the budget error for 40 inlined uses, got %+v", d)
	}

	// A long sum of tiny literals copies quadratically many bytes.
	flat := "package main\nconst x = \"a\"" + strings.Repeat(" + \"a\"", 200000) + "\nfunc main() i64 { return 0 }\n"
	if d := constsDiag(t, flat); d == nil || !strings.Contains(d.Message, "compile-time budget") {
		t.Fatalf("want the budget error for a long sum, got %+v", d)
	}
}

// Constants declared in reverse order used to take one pass each: quadratic time.
func TestSandboxLimitsConstForwardRefsLinear(t *testing.T) {
	const n = 20000
	var b strings.Builder
	b.WriteString("package main\n")
	for i := 0; i < n-1; i++ {
		fmt.Fprintf(&b, "const a%d = a%d + 1\n", i, i+1)
	}
	fmt.Fprintf(&b, "const a%d = 1\nconst c0 = c1\nconst c1 = c0\n", n-1)
	b.WriteString("func main() i64 { return a0 }\n")
	start := time.Now()
	d := constsDiag(t, b.String())
	if el := time.Since(start); el > 10*time.Second {
		t.Fatalf("resolving %d constants took %v", n, el)
	}
	if d == nil || !strings.Contains(d.Message, `const "c0": unresolved constant "c1"`) {
		t.Fatalf("want the cycle reported on c0, got %+v", d)
	}

	ok := "package main\nconst a = b + 1\nconst b = c * 2\nconst c = 3\nconst s = t + \"!\"\nconst t = \"hi\"\nfunc main() i64 { return a }\n"
	if d := constsDiag(t, ok); d != nil {
		t.Fatalf("forward references must resolve: %s", d.Message)
	}
}

const limitsProofSrc = `package main

func add(a i64, b i64) i64
    requires a >= 0 && a <= 1000 && b >= 0 && b <= 1000
    ensures result >= a
{
    return a + b
}

func main(os OS) i64 {
    io := os.io()
    io.println("x")
    return add(1, 2) - 3
}
`

func shrinkBuildFloor(t *testing.T) {
	prev := sandboxBuildFloor
	sandboxBuildFloor = time.Nanosecond
	t.Cleanup(func() { sandboxBuildFloor = prev })
}

// The build deadline starts before loading, so check and prove are bounded too, not only cc.
func TestSandboxLimitsBuildDeadlineCoversFrontEnd(t *testing.T) {
	shrinkBuildFloor(t)
	p := defaultSandboxPolicy()
	p.TimeoutMs = 0
	res := runSandboxSnippet(t, limitsProofSrc, p)
	if !res.TimedOut || res.ExitCode != 124 || res.Stage == "build" || res.Stage == "run" {
		t.Fatalf("want a timeout before the build stage, got stage %q %+v", res.Stage, res)
	}
}

// aion_check_proof shares the same deadline.
func TestSandboxLimitsCheckProofDeadline(t *testing.T) {
	shrinkBuildFloor(t)
	p := defaultSandboxPolicy()
	p.TimeoutMs = 0
	res := runMCPCheckProof(limitsProofSrc, p)
	if ok, _ := res["ok"].(bool); ok || res["error_code"] != "E108_SANDBOX_TIMEOUT" {
		t.Fatalf("want E108_SANDBOX_TIMEOUT, got %+v", res)
	}
}

// Every z3 query draws from the caller's deadline, so their total time is bounded.
func TestSandboxLimitsProveStopsAtDeadline(t *testing.T) {
	f, d := parseFile("limits.ao", limitsProofSrc)
	if d == nil {
		d = resolveConsts(f)
	}
	if d == nil {
		d = checkFile(f)
	}
	if d != nil {
		t.Fatal(d.Message)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, d := proveFileCtx(ctx, f); d == nil || d.ErrorCode != "E108_SANDBOX_TIMEOUT" {
		t.Fatalf("want E108_SANDBOX_TIMEOUT from a done context, got %+v", d)
	}
	if z3 := findZ3Binary(); z3 != "" {
		if _, _, err := askZ3(ctx, z3, "(check-sat)"); err == nil {
			t.Fatal("askZ3 ran with a done context")
		}
	}
}

// `aionc sandbox -` stops reading stdin past the source size cap.
func TestSandboxLimitsStdinCap(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	prev := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = prev; r.Close() })
	go func() {
		chunk := []byte(strings.Repeat("x", 64*1024))
		for i := 0; i < 2*maxMCPSourceBytes/len(chunk); i++ {
			if _, err := w.Write(chunk); err != nil {
				break
			}
		}
		w.Close()
	}()
	if rc := runSandboxCLI([]string{"-"}); rc != 2 {
		t.Fatalf("want exit 2 for oversized stdin, got %d", rc)
	}
}
