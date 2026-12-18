//go:build unix

package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Without /usr/bin/sandbox-exec a macOS run must be refused, never started unconfined.
func TestSandboxMacOSMissingSeatbeltFailsClosed(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt is macOS-only")
	}
	td := t.TempDir()
	bin := filepath.Join(td, "prog")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd, label, err := prepareSandboxExecWith(filepath.Join(td, "no-sandbox-exec"), defaultSandboxPolicy(), td, bin, nil)
	if err == nil {
		t.Fatalf("missing sandbox-exec must fail closed, got cmd=%v label=%q", cmd, label)
	}
	if !strings.Contains(err.Error(), "refusing to run the program unconfined") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// Hostname entries must not open raw UDP 53, and "*:port" must not reach loopback on that port.
func TestSandboxMacOSNetProfile(t *testing.T) {
	p := defaultSandboxPolicy()
	_ = p.applyAllowCaps("io,net")
	p.NetAllow = []string{"example.com:443", "93.184.216.34:80", "127.0.0.1:8080", "localhost:80"}
	prof, err := buildMacOSSeatbeltProfile(p, filepath.Join(t.TempDir(), "prog"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"remote udp", `"*:53"`, `(deny network-outbound (remote ip "localhost:80"))`, `(deny network-outbound (remote ip "localhost:8080"))`} {
		if strings.Contains(prof, bad) {
			t.Errorf("profile must not contain %q:\n%s", bad, prof)
		}
	}
	for _, want := range []string{
		`(allow network-outbound (remote ip "*:443"))`,
		`(deny network-outbound (remote ip "localhost:443"))`,
		`(allow network-outbound (literal "/private/var/run/mDNSResponder"))`,
		`(allow file-read-metadata (literal "/var"))`,
	} {
		if !strings.Contains(prof, want) {
			t.Errorf("profile lacks %q:\n%s", want, prof)
		}
	}
	if strings.Index(prof, `(deny network-outbound (remote ip "localhost:443"))`) < strings.Index(prof, `(allow network-outbound (remote ip "*:443"))`) {
		t.Errorf("loopback deny must follow the wildcard allow (last match wins):\n%s", prof)
	}
}

// Under the real Seatbelt profile for "example.com:P": names resolve without UDP 53,
// and a raw connect to 127.0.0.1:P is refused by the kernel.
func TestSandboxMacOSNetKernel(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt is macOS-only")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	p := defaultSandboxPolicy()
	_ = p.applyAllowCaps("io,net")
	p.NetAllow = []string{"example.com:" + port}
	out := runSeatbeltProbe(t, p, fmt.Sprintf(`#include <stdio.h>
#include <errno.h>
#include <string.h>
#include <netdb.h>
#include <arpa/inet.h>
#include <sys/socket.h>
int main(void) {
    struct addrinfo h, *r = NULL;
    memset(&h, 0, sizeof h);
    h.ai_family = AF_INET;
    int gai = getaddrinfo("localhost", NULL, &h, &r);
    struct sockaddr_in a;
    memset(&a, 0, sizeof a);
    a.sin_family = AF_INET;
    a.sin_port = htons(%s);
    inet_pton(AF_INET, "127.0.0.1", &a.sin_addr);
    int fd = socket(AF_INET, SOCK_STREAM, 0);
    int cn = connect(fd, (struct sockaddr*)&a, sizeof a);
    printf("gai=%%d cn=%%d eperm=%%d\n", gai, cn, cn < 0 && errno == EPERM);
    return 0;
}
`, port))
	if out != "gai=0 cn=-1 eperm=1" {
		t.Fatalf("want name resolution allowed and loopback connect denied, got %q", out)
	}
}

// runSeatbeltProbe compiles a C program and runs it under the Seatbelt profile for p.
func runSeatbeltProbe(t *testing.T, p *SandboxPolicy, src string, ccFlags ...string) string {
	t.Helper()
	return runSeatbeltProbeAs(t, p, "probe.c", src, ccFlags...)
}

func runSeatbeltProbeAs(t *testing.T, p *SandboxPolicy, name, src string, ccFlags ...string) string {
	t.Helper()
	cc, err := findCCompiler()
	if err != nil {
		t.Fatalf("findCCompiler: %v", err)
	}
	td := t.TempDir()
	if real, rerr := filepath.EvalSymlinks(td); rerr == nil {
		td = real
	}
	cPath, bin := filepath.Join(td, name), filepath.Join(td, "probe")
	if err := os.WriteFile(cPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"-O2", cPath, "-o", bin}, ccFlags...)
	if out, cerr := exec.Command(cc, args...).CombinedOutput(); cerr != nil {
		t.Fatalf("compile probe: %v\n%s", cerr, out)
	}
	cmd, _, err := prepareSandboxExec(p, td, bin, nil)
	if err != nil {
		t.Fatalf("prepareSandboxExec: %v", err)
	}
	cmd.Dir = td
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if timedOut, rerr := runSandboxCmd(ctx, cmd); timedOut || rerr != nil {
		t.Fatalf("probe failed: timedOut=%v err=%v stdout=%q stderr=%q", timedOut, rerr, stdout.String(), stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// --allow-caps=gpu opens only the Metal user clients: a Metal kernel still runs, but
// another IOKit service (AppleSMC) cannot be opened.
func TestSandboxMacOSGPUIOKitScoped(t *testing.T) {
	p := defaultSandboxPolicy()
	_ = p.applyAllowCaps("io,gpu")
	prof, err := buildMacOSSeatbeltProfile(p, filepath.Join(t.TempDir(), "prog"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prof, "(allow iokit-open)") {
		t.Fatalf("gpu profile must not allow every IOKit user client:\n%s", prof)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	out := runSeatbeltProbe(t, p, `#include <stdio.h>
#include <IOKit/IOKitLib.h>
int main(void) {
    io_service_t s = IOServiceGetMatchingService(kIOMainPortDefault, IOServiceMatching("AppleSMC"));
    if (!s) { puts("smc=absent"); return 0; }
    io_connect_t c = 0;
    printf("smc=%s\n", IOServiceOpen(s, mach_task_self(), 0, &c) == KERN_SUCCESS ? "opened" : "denied");
    return 0;
}
`, "-framework", "IOKit")
	if out == "smc=opened" {
		t.Fatalf("gpu sandbox opened the AppleSMC IOKit service")
	}
	metal := `#import <Metal/Metal.h>
#include <stdio.h>
int main(void) {
    @autoreleasepool {
        id<MTLDevice> d = MTLCreateSystemDefaultDevice();
        if (!d) { puts("metal=nodevice"); return 0; }
        NSError* e = nil;
        id<MTLLibrary> lib = [d newLibraryWithSource:@"kernel void k(device float* x [[buffer(0)]], uint i [[thread_position_in_grid]]) { x[i] = x[i] * 2.0f; }" options:nil error:&e];
        if (!lib) { puts("metal=nolib"); return 0; }
        id<MTLComputePipelineState> ps = [d newComputePipelineStateWithFunction:[lib newFunctionWithName:@"k"] error:&e];
        float v[4] = {1, 2, 3, 4};
        id<MTLBuffer> b = [d newBufferWithBytes:v length:sizeof v options:MTLResourceStorageModeShared];
        id<MTLCommandQueue> q = [d newCommandQueue];
        id<MTLCommandBuffer> cb = [q commandBuffer];
        id<MTLComputeCommandEncoder> enc = [cb computeCommandEncoder];
        [enc setComputePipelineState:ps];
        [enc setBuffer:b offset:0 atIndex:0];
        [enc dispatchThreads:MTLSizeMake(4, 1, 1) threadsPerThreadgroup:MTLSizeMake(4, 1, 1)];
        [enc endEncoding];
        [cb commit];
        [cb waitUntilCompleted];
        float* r = (float*)[b contents];
        printf("metal=%s\n", r[3] == 8.0f ? "ok" : "wrong");
    }
    return 0;
}
`
	// Only Apple-silicon GPUs (AGX) are known to need just these classes; VMs differ.
	if ioreg, _ := exec.Command("ioreg", "-r", "-c", "AGXAccelerator", "-d", "1").Output(); len(ioreg) == 0 {
		t.Log("no AGX GPU; skipping the Metal run")
		return
	}
	if got := runSeatbeltProbeAs(t, p, "probe.m", metal, "-fobjc-arc", "-framework", "Metal", "-framework", "Foundation"); got != "metal=ok" {
		t.Fatalf("Metal compute under the gpu sandbox: got %q, want metal=ok", got)
	}
}

// --allow-caps=exec runs tools from /bin and /usr/bin only, not e.g. /usr/sbin or /sbin.
func TestSandboxMacOSExecAllowList(t *testing.T) {
	p := defaultSandboxPolicy()
	_ = p.applyAllowCaps("io,exec")
	prof, err := buildMacOSSeatbeltProfile(p, filepath.Join(t.TempDir(), "prog"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prof, "(allow process-exec)\n") {
		t.Fatalf("exec profile must not allow executing any path:\n%s", prof)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	out := runSeatbeltProbe(t, p, `#include <stdio.h>
#include <unistd.h>
#include <sys/wait.h>
static int run(char* path, char* arg) {
    pid_t pid = fork();
    if (pid == 0) { char* a[] = {path, "-n", arg, NULL}; execv(path, a); _exit(127); }
    int st = 0;
    waitpid(pid, &st, 0);
    return WIFEXITED(st) ? WEXITSTATUS(st) : -1;
}
int main(void) {
    printf("true=%d sysctl=%d\n", run("/usr/bin/true", "x"), run("/usr/sbin/sysctl", "hw.ncpu"));
    return 0;
}
`)
	if out != "true=0 sysctl=127" {
		t.Fatalf("want /usr/bin/true to run and /usr/sbin/sysctl to be refused, got %q", out)
	}
}
