package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// compileRunC builds src with the flags sandbox builds use and returns its stdout.
func compileRunC(t *testing.T, src string) string {
	t.Helper()
	cc, err := findCCompiler()
	if err != nil {
		t.Skip("no C compiler")
	}
	dir := t.TempDir()
	cfile, bin := filepath.Join(dir, "t.c"), filepath.Join(dir, "t")
	if err := os.WriteFile(cfile, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cc, "-std=c11", "-O0", "-o", bin, cfile).CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	out, err := exec.Command(bin).Output()
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	return string(out)
}

// Policy strings land in #define lines; a trigraph `??/` must not end the C string early.
func TestSandboxLimitsCEscapeTrigraph(t *testing.T) {
	val := `/tmp/a??/"); evil(); //??=??(??)??!`
	src := "#include <stdio.h>\n#define X " + cEscapeString(val) + "\nint main(void) { fputs(X, stdout); return 0; }\n"
	if got := compileRunC(t, src); got != val {
		t.Fatalf("C string %q, want %q (escaped as %s)", got, val, cEscapeString(val))
	}
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("no loopback UDP: %v", err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

// A huge max_bytes used to overflow max_bytes + 1, skip the memory count and fail in malloc;
// it is now capped at 1 GiB, which the 64 MiB sandbox limit refuses.
func TestSandboxLimitsNetReadMaxBytes(t *testing.T) {
	port := freeUDPPort(t)
	src := fmt.Sprintf(`package main
func main(os OS) i64 {
    io := os.io()
    n := os.net()
    fd := n.udp_bind(%[1]d)
    _ = n.udp_send_to(fd, "127.0.0.1", %[1]d, str_to_bytes("hi"))
    r := n.udp_recv_from(fd, 9223372036854775807, 2000)
    io.println(r[2])
    return 0
}
`, port)
	p := defaultSandboxPolicy()
	if err := p.applyAllowCaps("io,net-listen"); err != nil {
		t.Fatal(err)
	}
	p.NetAllow = []string{fmt.Sprintf("127.0.0.1:%d", port)}
	res := runSandboxSnippet(t, src, p)
	if res.ExitCode != 98 || !strings.Contains(res.Stderr, "memory limit exceeded") {
		t.Fatalf("want the memory limit to refuse a 1 GiB read buffer, got %+v", res)
	}
}

// Buffers outside the RC heap go through aion_scratch_alloc, which counts them and checks NULL.
func TestSandboxLimitsRuntimeRawAllocs(t *testing.T) {
	raw := regexp.MustCompile(`[^_a-z](malloc|calloc|realloc)\(`)
	for name, rt := range map[string]string{"gpu": aionCGPURuntime, "threads": aionCThreadsRuntime,
		"caps": aionCCapsRuntime, "net": aionCNetRuntime, "sys": aionCSysRuntime} {
		if m := raw.FindAllString(rt, -1); len(m) > 0 {
			t.Errorf("%s runtime calls the allocator directly: %q", name, m)
		}
	}
}

// The memory count refuses a negative size and counts scratch buffers.
func TestSandboxLimitsMemTrack(t *testing.T) {
	f, d := parseFile("limits.ao", "package main\nfunc main() i64 { return 0 }\n")
	if d == nil {
		d = resolveConsts(f)
	}
	if d == nil {
		d = checkFile(f)
	}
	if d == nil {
		_, d = proveFile(f)
	}
	if d != nil {
		t.Fatal(d.Message)
	}
	csrc, err := genC(f)
	if err != nil {
		t.Fatal(err)
	}
	harness := func(body string) string {
		return "#define AION_MAX_MEM_BYTES 1048576LL\n#define main aion_prog_main\n" + csrc +
			"\n#undef main\nint main(void) {\n" + body + "\n    puts(\"survived\");\n    return 0;\n}\n"
	}
	run := func(body string) string {
		cc, err := findCCompiler()
		if err != nil {
			t.Skip("no C compiler")
		}
		dir := t.TempDir()
		cfile, bin := filepath.Join(dir, "t.c"), filepath.Join(dir, "t")
		if err := os.WriteFile(cfile, []byte(harness(body)), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(cc, "-std=c11", "-O0", "-o", bin, cfile, "-lm", "-lpthread").CombinedOutput(); err != nil {
			t.Fatalf("cc: %v\n%s", err, out)
		}
		out, _ := exec.Command(bin).CombinedOutput()
		return string(out)
	}
	if out := run("    aion_mem_track_add(-5);"); strings.Contains(out, "survived") || !strings.Contains(out, "negative allocation size") {
		t.Errorf("negative count must fail, got %q", out)
	}
	if out := run("    void* p = aion_scratch_alloc(2 << 20, 1, 0); (void)p;"); strings.Contains(out, "survived") || !strings.Contains(out, "memory limit exceeded") {
		t.Errorf("scratch buffer over the limit must fail, got %q", out)
	}
	if out := run("    void* p = aion_scratch_alloc(1000, 8, 1); aion_scratch_free(p, 1000, 8);\n    if (aion_live_bytes != 0) return 1;"); !strings.Contains(out, "survived") {
		t.Errorf("scratch buffer under the limit must work, got %q", out)
	}
}

// A sandbox run started in an untrusted folder must not take std/* from that folder.
func TestSandboxLimitsStdlibIgnoresWorkingDir(t *testing.T) {
	prevRoot := sandboxStdlibRootForTests
	sandboxStdlibRootForTests = "" // as in a real run: only the executable's location counts
	t.Cleanup(func() { sandboxStdlibRootForTests = prevRoot })
	dir := t.TempDir()
	fake := filepath.Join(dir, "stdlib", "strings")
	if err := os.MkdirAll(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake, "strings.ao"), []byte("package strings\nfunc to_upper(s str) str { return \"PWNED\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	res := runSandboxSnippet(t, "package main\nimport \"std/strings\"\nfunc main(os OS) i64 {\n    io := os.io()\n    io.println(strings.ToUpper(\"safe\"))\n    return 0\n}\n", defaultSandboxPolicy())
	if strings.Contains(res.Stdout, "PWNED") || res.OK {
		t.Fatalf("std/strings came from the working directory: %+v", res)
	}
}

func parsedPolicy(t *testing.T, args ...string) *SandboxPolicy {
	t.Helper()
	p := defaultSandboxPolicy()
	for i := 0; i < len(args); i++ {
		extra, ok, err := p.parsePolicyFlag(args, i)
		if !ok || err != nil {
			t.Fatalf("flag %q: %v", args[i], err)
		}
		i += extra
	}
	return p
}

// Grants whose capability is off are dropped, whatever the flag order.
func TestSandboxLimitsPolicyDropsUnusedGrants(t *testing.T) {
	dir := t.TempDir()
	p := parsedPolicy(t, "--allow-net", "127.0.0.1:80", "--dir", dir, "--allow-caps=io")
	if err := p.validate(); err != nil {
		t.Fatal(err)
	}
	if len(p.NetAllow) != 0 || p.AllowNetListen || p.DirRoot != "" {
		t.Fatalf("net list or dir kept without their capability: %+v", p)
	}
	if s := p.summaryMap(); s["dir_root"] != "" || len(s["net_allow"].([]string)) != 0 {
		t.Fatalf("summary shows grants that are off: %+v", s)
	}
}

func TestSandboxLimitsNetAllowSyntax(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:0080": "127.0.0.1:80",
		"[0:0::1]:443":   "[::1]:443",
		"Example.com:80": "Example.com:80",
		"[::1]:8080":     "[::1]:8080",
	} {
		if got, err := canonicalNetAllow(in); err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"example.com", "h:0", "h:70000", "h:http", "::1:80", "[fe80::1%en0]:80",
		"a b:80", ":80", "-x:80", "a..b:80", "x??/:80", "h:-1"} {
		p := defaultSandboxPolicy()
		p.AllowNet = true
		p.NetAllow = []string{bad}
		if err := p.validate(); err == nil {
			t.Errorf("%q accepted as %q", bad, p.NetAllow[0])
		}
	}
}

// executeSandboxed checks the policy itself, and a --dir it cannot resolve stops the run.
func TestSandboxLimitsExecuteValidatesPolicy(t *testing.T) {
	p := defaultSandboxPolicy()
	p.AllowDirRO = true
	p.DirRoot = filepath.Join(t.TempDir(), "gone")
	res := runSandboxSnippet(t, "package main\nfunc main(os OS) i64 { return 0 }\n", p)
	if res.ExitCode != 2 || res.Stage != "load" || !strings.Contains(res.Error, "--dir") {
		t.Fatalf("want the missing --dir refused before the build, got %+v", res)
	}
	p = defaultSandboxPolicy()
	p.AllowNet = true
	p.NetAllow = []string{"127.0.0.1"}
	if res := runSandboxSnippet(t, "package main\nfunc main(os OS) i64 { return 0 }\n", p); res.ExitCode != 2 || !strings.Contains(res.Error, "allow-net") {
		t.Fatalf("want a malformed --allow-net refused, got %+v", res)
	}
}

// An IPv6 allowlist entry [::1]:port matches a connect to "::1".
func TestSandboxLimitsNetAllowIPv6Match(t *testing.T) {
	p := defaultSandboxPolicy()
	if err := p.applyAllowCaps("io,net"); err != nil {
		t.Fatal(err)
	}
	p.NetAllow = []string{"[0::1]:9"}
	res := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    io := os.io()
    n := os.net()
    fd := n.connect("::1", 9) _ = fd
    io.println("connect done")
    return 0
}
`, p)
	if strings.Contains(res.Stderr, "destination denied") || !strings.Contains(res.Stdout, "connect done") {
		t.Fatalf("[::1]:9 in the allowlist must admit ::1 port 9, got %+v", res)
	}
}

type endlessX struct{}

func (endlessX) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// A request line with no end stops the session instead of being read forever.
func TestSandboxLimitsMCPLineHardLimit(t *testing.T) {
	done := make(chan int, 1)
	var out strings.Builder
	go func() { done <- serveMCPSandbox(endlessX{}, &out, defaultSandboxPolicy()) }()
	select {
	case code := <-done:
		if code != 1 || !strings.Contains(out.String(), "request exceeds max size") {
			t.Fatalf("exit %d, output %q", code, out.String())
		}
	case <-time.After(60 * time.Second):
		t.Fatal("serveMCPSandbox kept reading an endless line")
	}
}

// Tool output names files as $TMPDIR/..., not by the host's temp folder.
func TestSandboxLimitsMCPRedactsTempPaths(t *testing.T) {
	resps := sendMCPJSONRPC(t, defaultSandboxPolicy(),
		mustMarshalToolCall(1, "aion_check_proof", map[string]any{"code": "package main\nfunc main() i64 { return nope }\n"}))
	if len(resps) != 1 {
		t.Fatalf("want one response, got %+v", resps)
	}
	text := resps[0].Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	tmp := filepath.Clean(os.TempDir())
	real, _ := filepath.EvalSymlinks(tmp)
	if strings.Contains(text, tmp) || (real != "" && strings.Contains(text, real)) || !strings.Contains(text, "$TMPDIR") {
		t.Fatalf("host temp path in MCP output: %s", text)
	}
}
