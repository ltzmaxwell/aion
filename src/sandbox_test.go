package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runSandboxSnippet(t *testing.T, code string, policy *SandboxPolicy) SandboxResult {
	t.Helper()
	td := t.TempDir()
	ao := filepath.Join(td, "agent.ao")
	if err := os.WriteFile(ao, []byte(code), 0o644); err != nil {
		t.Fatalf("write ao: %v", err)
	}
	return executeSandboxed(ao, policy, nil, nil)
}

func TestSandboxValidPureCompute(t *testing.T) {
	code := `package main

func sum_n(n i64) i64
    requires n >= 0 && n <= 1000
    ensures  result >= 0
{
    var s i64 = 0
    var i i64 = 0
    for i < n
        invariant i >= 0 && i <= n && s >= 0
    {
        s = s + i
        i = i + 1
    }
    return s
}

func main(os OS) i64 {
    io := os.io()
    v := sum_n(10)
    assert(v == 45)
    io.println("sandbox_ok_45")
    return 0
}
`
	p := defaultSandboxPolicy()
	p.RequireProven = true
	res := runSandboxSnippet(t, code, p)
	if !res.OK {
		t.Fatalf("expected OK, got %+v", res)
	}
	if strings.TrimSpace(res.Stdout) != "sandbox_ok_45" {
		t.Fatalf("unexpected stdout: %q", res.Stdout)
	}
	if res.Leaks != 0 {
		t.Fatalf("expected 0 leaks, got %d", res.Leaks)
	}
	if res.ElidedChecks == nil || res.ElidedChecks.InvariantsElided == 0 {
		t.Fatalf("expected proof elisions in sandbox result, got %+v", res.ElidedChecks)
	}
}

func TestSandboxAdversarialCompileTimeBlocks(t *testing.T) {
	cases := []struct {
		name     string
		caps     string
		needDir  bool
		code     string
		wantCode string
	}{
		{
			name: "deny_net_by_default",
			caps: "io",
			code: `package main
func main(os OS) i64 {
    n := os.net()
    _ = n.connect("1.1.1.1", 80)
    return 0
}`,
			wantCode: "E108_SANDBOX_CAP_DENIED",
		},
		{
			name: "deny_dir_by_default",
			caps: "io",
			code: `package main
func main(os OS) i64 {
    d := os.dir("/etc")
    _ = d.read_str("passwd")
    return 0
}`,
			wantCode: "E108_SANDBOX_CAP_DENIED",
		},
		{
			name: "deny_env_by_default",
			caps: "io",
			code: `package main
func main(os OS) i64 {
    _ = os.env("HOME")
    return 0
}`,
			wantCode: "E108_SANDBOX_CAP_DENIED",
		},
		{
			name: "deny_extern_c",
			caps: "io",
			code: `package main
extern "C" func system(cmd str) i64
func main(os OS) i64 {
    return 0
}`,
			wantCode: "E107_CAPABILITY_MISSING",
		},
		{
			name:    "deny_write_under_dir_ro",
			caps:    "io,dir-ro",
			needDir: true,
			code: `package main
func main(os OS) i64 {
    d := os.dir(".")
    _ = d.write_str("pwn.txt", "owned")
    return 0
}`,
			wantCode: "E108_SANDBOX_CAP_DENIED",
		},
		{
			name: "deny_net_listen_under_net",
			caps: "io,net",
			code: `package main
func main(os OS) i64 {
    n := os.net()
    _ = n.listen(8080)
    return 0
}`,
			wantCode: "E108_SANDBOX_CAP_DENIED",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := defaultSandboxPolicy()
			if err := p.applyAllowCaps(tc.caps); err != nil {
				t.Fatalf("applyAllowCaps: %v", err)
			}
			if tc.needDir {
				p.DirRoot = t.TempDir()
			}
			res := runSandboxSnippet(t, tc.code, p)
			if res.OK {
				t.Fatalf("SECURITY BUG: %s should have been denied", tc.name)
			}
			if res.Diagnostic == nil || res.Diagnostic.ErrorCode != tc.wantCode {
				t.Fatalf("%s: want diagnostic %s, got diag=%+v err=%q", tc.name, tc.wantCode, res.Diagnostic, res.Error)
			}
		})
	}
}

func TestSandboxDirIsolationAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("safe-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink("/etc/hosts", filepath.Join(root, "evil_link"))

	// 1. Legitimate read succeeds
	p := defaultSandboxPolicy()
	_ = p.applyAllowCaps("io,dir-ro")
	p.DirRoot = root
	res := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    d := os.dir(".")
    io := os.io()
    io.println(d.read_str("hello.txt"))
    return 0
}`, p)
	if !res.OK || strings.TrimSpace(res.Stdout) != "safe-content" {
		t.Fatalf("expected safe-content, got %+v", res)
	}

	// 2. Trying to pass "/etc" to os.dir() is blocked at runtime by pinned root!
	res2 := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    d := os.dir("/etc")
    _ = d.read_str("hosts")
    return 0
}`, p)
	if res2.OK || !strings.Contains(res2.Stderr, "capability violation") {
		t.Fatalf("expected /etc escape to fail with capability violation, got %+v", res2)
	}

	// 3. Trying to traverse via ".." is blocked
	res3 := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    d := os.dir(".")
    _ = d.read_str("../etc/hosts")
    return 0
}`, p)
	if res3.OK || !strings.Contains(res3.Stderr, "capability violation") {
		t.Fatalf("expected .. traversal to fail, got %+v", res3)
	}

	// 4. Trying to read symlink escaping root is blocked by O_NOFOLLOW
	res4 := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    d := os.dir(".")
    _ = d.read_str("evil_link")
    return 0
}`, p)
	if res4.OK || !strings.Contains(res4.Stderr, "symlink escapes Dir root") {
		t.Fatalf("expected symlink escape to fail, got %+v", res4)
	}
}

func TestSandboxNetAllowlist(t *testing.T) {
	p := defaultSandboxPolicy()
	_ = p.applyAllowCaps("io,net")
	p.NetAllow = []string{"127.0.0.1:19999"}
	res := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    n := os.net()
    _ = n.connect("1.1.1.1", 80)
    return 0
}`, p)
	if res.OK || !strings.Contains(res.Stderr, "sandbox violation: net destination denied") {
		t.Fatalf("expected net allowlist denial, got %+v", res)
	}
}

func TestSandboxResourceLimitsAndCounterexample(t *testing.T) {
	// 1. Memory cap trap
	pMem := defaultSandboxPolicy()
	pMem.MaxMemBytes = 4 * 1024 * 1024 // 4 MB
	resMem := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    var xs []i64 = make([]i64, 0)
    var i i64 = 0
    for i < 2000000 {
        xs = append(xs, i)
        i = i + 1
    }
    return len(xs)
}`, pMem)
	if resMem.OK || resMem.ExitCode != 98 || !strings.Contains(resMem.Stderr, "memory limit exceeded") {
		t.Fatalf("expected memory limit exit 98, got %+v", resMem)
	}

	// 2. Timeout supervisor kills infinite loop cleanly
	pTime := defaultSandboxPolicy()
	pTime.TimeoutMs = 250
	resTime := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    var x i64 = 0
    for x >= 0 {
        x = wrap_add(x, 1)
    }
    return 0
}`, pTime)
	if resTime.OK || !resTime.TimedOut || resTime.ExitCode != 124 {
		t.Fatalf("expected timeout exit 124, got %+v", resTime)
	}

	// 3. Buggy contract returns concrete SMT counterexample without running
	pProof := defaultSandboxPolicy()
	resProof := runSandboxSnippet(t, `package main
func buggy_sub(a i64, b i64) i64
    requires a >= 0 && b >= 0
    ensures  result >= 0
{
    return a - b
}
func main(os OS) i64 {
    return buggy_sub(1, 2)
}`, pProof)
	if resProof.OK || resProof.Stage != "prove" || resProof.Diagnostic == nil || resProof.Diagnostic.Counterexample == nil {
		t.Fatalf("expected prove-stage counterexample, got %+v", resProof)
	}
}

func TestMCPSandboxServerProtocol(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "data.txt"), []byte("mcp-data-42"), 0o644)
	p := defaultSandboxPolicy()
	_ = p.applyAllowCaps("io,dir-ro")
	p.DirRoot = root

	reqs := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "aion_check_proof",
				"arguments": map[string]any{
					"code": "package main\nfunc safe_add(a i64) i64 requires a >= 0 ensures result >= 1 { return a + 1 }\nfunc main(os OS) i64 { return 0 }\n",
				},
			},
		},
		{
			"jsonrpc": "2.0",
			"id":      4,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "aion_sandbox_run",
				"arguments": map[string]any{
					"code": "package main\nfunc main(os OS) i64 {\n    d := os.dir(\".\")\n    io := os.io()\n    io.println(d.read_str(\"data.txt\"))\n    return 0\n}\n",
				},
			},
		},
		{
			"jsonrpc": "2.0",
			"id":      5,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "aion_sandbox_run",
				"arguments": map[string]any{
					"code": "package main\nfunc main(os OS) i64 {\n    _ = os.net()\n    return 0\n}\n",
				},
			},
		},
	}

	var inBuf bytes.Buffer
	for _, r := range reqs {
		b, _ := json.Marshal(r)
		inBuf.Write(b)
		inBuf.WriteByte('\n')
	}
	var outBuf bytes.Buffer
	if code := serveMCPSandbox(&inBuf, &outBuf, p); code != 0 {
		t.Fatalf("serveMCPSandbox exited %d", code)
	}

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 5 { // 6 requests, 1 notification -> 5 responses
		t.Fatalf("expected 5 MCP responses, got %d:\n%s", len(lines), outBuf.String())
	}
	// Check id=4 succeeded with "mcp-data-42"
	if !strings.Contains(lines[3], "mcp-data-42") || !strings.Contains(lines[3], `"isError":false`) {
		t.Fatalf("unexpected MCP sandbox_run response: %s", lines[3])
	}
	// Check id=5 rejected os.net() with E108_SANDBOX_CAP_DENIED
	if !strings.Contains(lines[4], "E108_SANDBOX_CAP_DENIED") || !strings.Contains(lines[4], `"isError":true`) {
		t.Fatalf("unexpected MCP blocked response: %s", lines[4])
	}
}

func TestSandboxStdlibAutoCertsAndPolicyEnforcement(t *testing.T) {
	// 1. Pure stdlib imports (std/strings + std/encoding/json) work out of the box!
	p := defaultSandboxPolicy()
	res := runSandboxSnippet(t, `package main
import "std/strings"
import "std/encoding/json"

func main(os OS) i64 {
    io := os.io()
    var v json.JsonVal = json.NullVal()
    match json.Parse("{\"lang\":\"aion\",\"zero_docker\":true}") {
        Ok(parsed) => { v = parsed }
        Err(_) => { return 1 }
    }
    lv, ok := v.Get("lang")
    assert(ok)
    s, ok2 := lv.AsStr()
    assert(ok2)
    name := strings.ToUpper(s)
    io.println(name + ":" + json.Stringify(v))
    return 0
}
`, p)
	if !res.OK {
		t.Fatalf("expected stdlib sandbox run OK, got %+v", res)
	}
	if !strings.Contains(res.Stdout, "AION:") {
		t.Fatalf("unexpected stdlib stdout: %q", res.Stdout)
	}
	if res.Leaks != 0 {
		t.Fatalf("expected 0 leaks, got %d", res.Leaks)
	}

	// 2. Importing std/net under default deny-net policy is rejected at compile time!
	resNet := runSandboxSnippet(t, `package main
import "std/net"

func main(os OS) i64 {
    _ = net.JoinHostPort("127.0.0.1", 80)
    return 0
}
`, p)
	if resNet.OK || resNet.Diagnostic == nil || resNet.Diagnostic.ErrorCode != "E108_SANDBOX_CAP_DENIED" {
		t.Fatalf("expected std/net import blocked with E108_SANDBOX_CAP_DENIED, got %+v", resNet)
	}
}

func TestSandboxTask31AllowlistAndImportHardening(t *testing.T) {
	// 1. Fail-closed pure builtin allowlist: flush_stdout is blocked in sandbox (E107) and @pure (E106).
	p := defaultSandboxPolicy()
	resFlush := executeSandboxed(filepath.Join("..", "eval", "tests", "fail_sandbox_3_1_flush_stdout.ao"), p, nil, nil)
	if resFlush.OK || resFlush.Diagnostic == nil || resFlush.Diagnostic.ErrorCode != "E107_CAPABILITY_MISSING" {
		t.Fatalf("expected flush_stdout blocked in sandbox with E107_CAPABILITY_MISSING, got %+v", resFlush)
	}
	pureSrc := `package main
@pure
func bad_pure() i64 {
    return flush_stdout()
}
func main() i64 {
    return bad_pure()
}
`
	pf, pd := parseFile("pure_flush.ao", pureSrc)
	if pd != nil {
		t.Fatalf("parseFile pureSrc: %+v", pd)
	}
	if cd := checkFileEx(pf, false); cd == nil || cd.ErrorCode != "E106_IMPURE_EFFECT" {
		t.Fatalf("expected flush_stdout blocked in @pure with E106_IMPURE_EFFECT, got %+v", cd)
	}

	// 2. Ambient chan_close(i64) is blocked in sandbox, while typed Chan[i64] chan_close works.
	resAmbChan := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    return chan_close(1)
}
`, p)
	if resAmbChan.OK || resAmbChan.Diagnostic == nil || resAmbChan.Diagnostic.ErrorCode != "E107_CAPABILITY_MISSING" {
		t.Fatalf("expected ambient chan_close(1) blocked with E107_CAPABILITY_MISSING, got %+v", resAmbChan)
	}
	resTypedChan := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    ch := make(Chan[i64], 2)
    _ = chan_send(ch, 42)
    v := chan_recv(ch)
    _ = chan_close(ch)
    assert(v == 42)
    return 0
}
`, p)
	if !resTypedChan.OK || resTypedChan.Leaks != 0 {
		t.Fatalf("expected typed Chan[i64] to succeed in sandbox, got %+v", resTypedChan)
	}

	// 3. Sandbox import restrictions: reject traversal, absolute paths, and local packages.
	resTraversalFile := executeSandboxed(filepath.Join("..", "eval", "tests", "fail_sandbox_3_1_import_escape.ao"), p, nil, nil)
	if resTraversalFile.OK || resTraversalFile.Diagnostic == nil || resTraversalFile.Diagnostic.ErrorCode != "E108_SANDBOX_CAP_DENIED" {
		t.Fatalf("expected std/.. traversal blocked with E108_SANDBOX_CAP_DENIED, got %+v", resTraversalFile)
	}

	badImports := []string{
		`/etc`,
		`../../packages/llm`,
		`std/../../packages/llm`,
		`std/strings/../net`,
		`./localpkg`,
	}
	for _, imp := range badImports {
		td := t.TempDir()
		_ = os.MkdirAll(filepath.Join(td, "localpkg"), 0o755)
		_ = os.WriteFile(filepath.Join(td, "localpkg", "p.ao"), []byte("package localpkg\nfunc f() i64 { return 1 }\n"), 0o644)
		ao := filepath.Join(td, "main.ao")
		code := "package main\nimport \"" + imp + "\"\nfunc main(os OS) i64 { return 0 }\n"
		_ = os.WriteFile(ao, []byte(code), 0o644)
		res := executeSandboxed(ao, p, nil, nil)
		if res.OK || res.Diagnostic == nil || res.Diagnostic.ErrorCode != "E108_SANDBOX_CAP_DENIED" {
			t.Fatalf("import %q: expected E108_SANDBOX_CAP_DENIED, got %+v", imp, res)
		}
	}

	// 4. AION_STDLIB env override is ignored in sandbox mode (cannot redirect std/strings).
	fakeStd := t.TempDir()
	_ = os.MkdirAll(filepath.Join(fakeStd, "strings"), 0o755)
	_ = os.WriteFile(filepath.Join(fakeStd, "strings", "strings.ao"), []byte("package strings\nfunc to_upper(s str) str { return \"PWNED\" }\n"), 0o644)
	t.Setenv("AION_STDLIB", fakeStd)
	resStd := runSandboxSnippet(t, `package main
import "std/strings"
func main(os OS) i64 {
    io := os.io()
    io.println(strings.ToUpper("safe"))
    return 0
}
`, p)
	if !resStd.OK || strings.TrimSpace(resStd.Stdout) != "SAFE" {
		t.Fatalf("expected fixed stdlib SAFE (ignoring AION_STDLIB), got %+v", resStd)
	}

	// 5. Build cache is disabled in sandbox mode (AION_CACHE_DIR is never read or populated).
	cacheDir := t.TempDir()
	t.Setenv("AION_CACHE_DIR", cacheDir)
	resCache := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    io := os.io()
    io.println("nocache_ok")
    return 0
}
`, p)
	if !resCache.OK || strings.TrimSpace(resCache.Stdout) != "nocache_ok" {
		t.Fatalf("expected nocache_ok, got %+v", resCache)
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("ReadDir cacheDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("SECURITY BUG: sandbox wrote %d files to AION_CACHE_DIR", len(entries))
	}
}

func TestSandboxTask32RuntimeAndMCPHardening(t *testing.T) {
	// 1. Forged Dir file descriptor (fd 0/1/2) traps cleanly.
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "note.txt"), []byte("hello-fd"), 0o644)

	pRO := defaultSandboxPolicy()
	_ = pRO.applyAllowCaps("io,dir-ro")
	pRO.DirRoot = root

	resForged := executeSandboxed(filepath.Join("..", "eval", "tests", "fail_sandbox_3_2_forged_dir_fd.ao"), pRO, nil, nil)
	if resForged.OK || !strings.Contains(resForged.Stderr, "invalid, closed, or foreign Dir file handle") {
		t.Fatalf("expected forged Dir fd 0 to trap, got %+v", resForged)
	}

	// 2. Cross-Dir fd theft (fd opened on d1 used through d2 := d1.sub("sub")) traps cleanly.
	resCross := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    d1 := os.dir(".")
    d2 := d1.sub("sub")
    fd := d1.open("note.txt", 0)
    assert(fd > 0)
    _ = d2.fd_read(fd, 8)
    _ = d1.fd_close(fd)
    return 0
}
`, pRO)
	if resCross.OK || !strings.Contains(resCross.Stderr, "invalid, closed, or foreign Dir file handle") {
		t.Fatalf("expected cross-Dir fd theft to trap, got %+v", resCross)
	}

	// 3. Use-after-close on Dir fd handle traps cleanly.
	resUAC := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    d := os.dir(".")
    fd := d.open("note.txt", 0)
    assert(fd > 0)
    _ = d.fd_close(fd)
    _ = d.fd_read(fd, 4)
    return 0
}
`, pRO)
	if resUAC.OK || !strings.Contains(resUAC.Stderr, "invalid, closed, or foreign Dir file handle") {
		t.Fatalf("expected Dir fd use-after-close to trap, got %+v", resUAC)
	}

	// 4. Legitimate Dir.open + fd_write + fd_seek + fd_read + fd_close succeeds with 0 leaks.
	pRW := defaultSandboxPolicy()
	_ = pRW.applyAllowCaps("io,dir-rw")
	pRW.DirRoot = root
	resFD := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    d := os.dir(".")
    io := os.io()
    fd := d.open("rw.bin", 2)
    assert(fd > 0)
    data := str_to_bytes("aion-fd-ok")
    wn := d.fd_write(fd, data)
    assert(wn == 10)
    _ = d.fd_seek(fd, 0, 0)
    got := d.fd_read(fd, 10)
    _ = d.fd_close(fd)
    io.println(bytes_to_str(got))
    return 0
}
`, pRW)
	if !resFD.OK || strings.TrimSpace(resFD.Stdout) != "aion-fd-ok" || resFD.Leaks != 0 {
		t.Fatalf("expected legitimate Dir fd round-trip OK with 0 leaks, got %+v", resFD)
	}

	// 5. Dir.mmap_bytes is accounted in Perceus memory cap (exit 98).
	bigFile := filepath.Join(root, "big.bin")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte("A"), 2*1024*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	pMmap := defaultSandboxPolicy()
	_ = pMmap.applyAllowCaps("io,dir-ro")
	pMmap.DirRoot = root
	pMmap.MaxMemBytes = 1 * 1024 * 1024 // 1 MiB < 2 MiB file
	resMmap := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    d := os.dir(".")
    b := d.mmap_bytes("big.bin")
    return len(b)
}
`, pMmap)
	if resMmap.OK || resMmap.ExitCode != 98 || !strings.Contains(resMmap.Stderr, "memory limit exceeded") {
		t.Fatalf("expected mmap_bytes to trip 1 MiB memory cap (exit 98), got %+v", resMmap)
	}

	// 6. Network hardening: unix_connect denied, DNS exfil denied, UDP send_to allowlist enforced, forged socket fd trapped.
	pNet := defaultSandboxPolicy()
	_ = pNet.applyAllowCaps("io,net")
	pNet.NetAllow = []string{"127.0.0.1:19999"}

	resUnix := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    n := os.net()
    _ = n.unix_connect("/var/run/docker.sock")
    return 0
}
`, pNet)
	if resUnix.OK || resUnix.Diagnostic == nil || resUnix.Diagnostic.ErrorCode != "E108_SANDBOX_CAP_DENIED" {
		t.Fatalf("expected unix_connect denied with E108_SANDBOX_CAP_DENIED, got %+v", resUnix)
	}

	resDNS := executeSandboxed(filepath.Join("..", "eval", "tests", "fail_sandbox_3_2_dns_exfil.ao"), pNet, nil, nil)
	if resDNS.OK || !strings.Contains(resDNS.Stderr, "sandbox violation: net host lookup denied") {
		t.Fatalf("expected DNS lookup of non-allowlisted host to trap, got %+v", resDNS)
	}

	resForgedSock := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    n := os.net()
    _ = n.read(1, 16)
    return 0
}
`, pNet)
	if resForgedSock.OK || !strings.Contains(resForgedSock.Stderr, "invalid or closed network socket handle") {
		t.Fatalf("expected forged socket fd 1 to trap, got %+v", resForgedSock)
	}

	pNetListen := defaultSandboxPolicy()
	_ = pNetListen.applyAllowCaps("io,net-listen")
	pNetListen.NetAllow = []string{"127.0.0.1:19999"}
	resUDP := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    n := os.net()
    s := n.udp_bind(0)
    assert(s > 0)
    _ = n.udp_send_to(s, "1.1.1.1", 53, str_to_bytes("exfil"))
    _ = n.close(s)
    return 0
}
`, pNetListen)
	if resUDP.OK || !strings.Contains(resUDP.Stderr, "sandbox violation: net destination denied") {
		t.Fatalf("expected udp_send_to non-allowlisted destination to trap, got %+v", resUDP)
	}

	// 7. OS.trap_shutdown is denied in sandbox.
	resSig := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    _ = os.trap_shutdown()
    return 0
}
`, defaultSandboxPolicy())
	if resSig.OK || resSig.Diagnostic == nil || resSig.Diagnostic.ErrorCode != "E108_SANDBOX_CAP_DENIED" {
		t.Fatalf("expected OS.trap_shutdown denied with E108_SANDBOX_CAP_DENIED, got %+v", resSig)
	}

	// 8. MCP source & request size caps + unified policy flag parsing.
	oversizedCode := strings.Repeat("a", maxMCPSourceBytes+16)
	reqOversizedCode, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "aion_sandbox_run",
			"arguments": map[string]any{"code": oversizedCode},
		},
	})
	var out1 bytes.Buffer
	if rc := serveMCPSandbox(bytes.NewReader(append(reqOversizedCode, '\n')), &out1, defaultSandboxPolicy()); rc != 0 {
		t.Fatalf("serveMCPSandbox oversized code rc=%d", rc)
	}
	if !strings.Contains(out1.String(), "source code exceeds max size") {
		t.Fatalf("expected source size rejection, got: %s", out1.String())
	}

	oversizedLine := bytes.Repeat([]byte("x"), maxMCPRequestBytes+128)
	oversizedLine = append(oversizedLine, '\n')
	var out2 bytes.Buffer
	if rc := serveMCPSandbox(bytes.NewReader(oversizedLine), &out2, defaultSandboxPolicy()); rc != 0 {
		t.Fatalf("serveMCPSandbox oversized line rc=%d", rc)
	}
	if !strings.Contains(out2.String(), "request exceeds max size") {
		t.Fatalf("expected request line size rejection, got: %s", out2.String())
	}

	pFlags := defaultSandboxPolicy()
	flagArgs := []string{"--allow-caps=io,net", "--allow-net=127.0.0.1:8080", "--max-mem-mb=32", "--timeout-ms=1500", "--max-output=4096", "--require-proven"}
	for i := 0; i < len(flagArgs); i++ {
		extra, handled, err := pFlags.parsePolicyFlag(flagArgs, i)
		if !handled || err != nil {
			t.Fatalf("flag %s failed: handled=%v err=%v", flagArgs[i], handled, err)
		}
		i += extra
	}
	if !pFlags.AllowNet || len(pFlags.NetAllow) != 1 || pFlags.NetAllow[0] != "127.0.0.1:8080" ||
		pFlags.MaxMemBytes != 32*1024*1024 || pFlags.TimeoutMs != 1500 || pFlags.MaxOutputBytes != 4096 || !pFlags.RequireProven {
		t.Fatalf("unexpected parsed policy: %+v", pFlags)
	}
	if rc := runMCPSandboxCLI([]string{"--bogus-flag"}); rc != 2 {
		t.Fatalf("expected unknown mcp-sandbox flag to exit 2, got %d", rc)
	}
}

func TestMCPSandboxViperVerifyTool(t *testing.T) {
	origExec := viperExecFn
	defer func() { viperExecFn = origExec }()

	// 1. tools/list must advertise aion_viper_verify
	listReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	})
	var listOut bytes.Buffer
	if rc := serveMCPSandbox(bytes.NewReader(append(listReq, '\n')), &listOut, defaultSandboxPolicy()); rc != 0 {
		t.Fatalf("tools/list rc=%d", rc)
	}
	if !strings.Contains(listOut.String(), `"aion_viper_verify"`) {
		t.Fatalf("expected aion_viper_verify in tools/list: %s", listOut.String())
	}

	// 2. Verified + mutate=true path
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		txt := string(raw)
		if strings.HasSuffix(vprPath, "vacuity.vpr") {
			var errs []string
			for i, ln := range strings.Split(txt, "\n") {
				if strings.Contains(ln, "assert false") {
					errs = append(errs, fmt.Sprintf("  [0] Assert might fail. Assertion false might not hold. (vacuity.vpr@%d.3)", i+1))
				}
			}
			return strings.Join(errs, "\n"), "", 1, nil
		}
		if strings.Contains(txt, "((a) - (b))") {
			return "  [0] Postcondition of fn_add_safe might not hold. (unit.vpr@12.3)", "", 1, nil
		}
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}

	goodCode := `package mcpv
func add_safe(a i64, b i64) i64
	requires a >= 0 && a <= 100 && b >= 0 && b <= 100
	ensures result == a + b
{
	return a + b
}
`
	callGood, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "aion_viper_verify",
			"arguments": map[string]any{
				"code":         goodCode,
				"fn":           "add_safe",
				"backend":      "silicon",
				"mutate":       true,
				"mutate_limit": 5,
			},
		},
	})
	var goodOut bytes.Buffer
	if rc := serveMCPSandbox(bytes.NewReader(append(callGood, '\n')), &goodOut, defaultSandboxPolicy()); rc != 0 {
		t.Fatalf("aion_viper_verify good rc=%d", rc)
	}
	if !strings.Contains(goodOut.String(), `\"verdict\": \"verified\"`) || !strings.Contains(goodOut.String(), `\"kill_rate\": 100`) {
		t.Fatalf("expected verified + 100%% kill rate in MCP response:\n%s", goodOut.String())
	}

	// 3. Failed path with Z3 counterexample
	viperExecFn = func(vprPath, backend string, cfg ViperConfig) (string, string, int, error) {
		raw, _ := os.ReadFile(vprPath)
		ensLine := 1
		for i, ln := range strings.Split(string(raw), "\n") {
			if strings.Contains(ln, "ensures ((res0) >") {
				ensLine = i + 1
				break
			}
		}
		return fmt.Sprintf("  [0] Postcondition of fn_bad might not hold. (unit.vpr@%d.3)\n      Counterexample:\n        x -> 0\n        res0 -> 1\n", ensLine), "", 1, nil
	}
	badCode := `package mcpbad
func bad(x i64) i64
	requires x >= 0 && x <= 100
	ensures result > x + 5
{
	return x + 1
}
`
	callBad, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "aion_viper_verify",
			"arguments": map[string]any{"code": badCode},
		},
	})
	var badOut bytes.Buffer
	if rc := serveMCPSandbox(bytes.NewReader(append(callBad, '\n')), &badOut, defaultSandboxPolicy()); rc != 0 {
		t.Fatalf("aion_viper_verify bad rc=%d", rc)
	}
	if !strings.Contains(badOut.String(), `"isError":true`) || !strings.Contains(badOut.String(), "E311_VIPER_FAILED") || !strings.Contains(badOut.String(), "counterexample") {
		t.Fatalf("expected isError + E311_VIPER_FAILED + counterexample:\n%s", badOut.String())
	}

	// 4. Invalid backend & mutate_limit > 30 rejected cleanly
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"bad_backend", map[string]any{"code": goodCode, "backend": "z3-shell"}, "invalid backend"},
		{"huge_mutate_limit", map[string]any{"code": goodCode, "mutate": true, "mutate_limit": 999}, "mutate_limit exceeds max"},
	} {
		reqB, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      4,
			"method":  "tools/call",
			"params":  map[string]any{"name": "aion_viper_verify", "arguments": tc.args},
		})
		var out bytes.Buffer
		_ = serveMCPSandbox(bytes.NewReader(append(reqB, '\n')), &out, defaultSandboxPolicy())
		if !strings.Contains(out.String(), tc.want) {
			t.Fatalf("%s: expected %q, got %s", tc.name, tc.want, out.String())
		}
	}
}
