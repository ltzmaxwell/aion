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
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSandboxTask33OSConfinementAndRedTeam(t *testing.T) {
	// 1. Verify OSConfinement label is reported on normal sandbox runs.
	pPure := defaultSandboxPolicy()
	resPure := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    io := os.io()
    io.println("confined_ok")
    return 0
}
`, pPure)
	if !resPure.OK || strings.TrimSpace(resPure.Stdout) != "confined_ok" || resPure.Leaks != 0 {
		t.Fatalf("expected confined_ok, got %+v", resPure)
	}
	wantLabel := "posix-rlimit+pgid"
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err == nil {
			wantLabel = "macos-seatbelt+rlimit+pgid"
		}
	} else if runtime.GOOS == "linux" {
		wantLabel = "linux-seccomp-landlock+rlimit+pgid"
	}
	if resPure.OSConfinement != wantLabel {
		t.Fatalf("expected OSConfinement %q, got %q", wantLabel, resPure.OSConfinement)
	}

	// 2. Verify Spawn (pthread_create) works cleanly under OS confinement without process-fork.
	pSpawn := defaultSandboxPolicy()
	_ = pSpawn.applyAllowCaps("io,spawn")
	resSpawn := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    sp := os.spawn()
    io := os.io()
    ch := make(Chan[i64], 1)
    h := sp.run(func() i64 {
        _ = chan_send(ch, 77)
        return 0
    })
    _ = sp.join(h)
    v := chan_recv(ch)
    _ = chan_close(ch)
    io.println(i64_to_str(v))
    return 0
}
`, pSpawn)
	if !resSpawn.OK || strings.TrimSpace(resSpawn.Stdout) != "77" || resSpawn.Leaks != 0 {
		t.Fatalf("expected Spawn under OS confinement to succeed with 77 and 0 leaks, got %+v", resSpawn)
	}

	// 3. Verify allowlisted loopback TCP succeeds under OS confinement while non-allowlisted target fails.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("PONG_CONFINED"))
	}()
	pNet := defaultSandboxPolicy()
	_ = pNet.applyAllowCaps("io,net")
	pNet.NetAllow = []string{"127.0.0.1:" + portStr}
	resNetOK := runSandboxSnippet(t, fmt.Sprintf(`package main
func main(os OS) i64 {
    n := os.net()
    io := os.io()
    fd := n.connect("127.0.0.1", %s)
    assert(fd > 0)
    msg := n.read(fd, 64)
    _ = n.close(fd)
    io.println(msg)
    return 0
}
`, portStr), pNet)
	if !resNetOK.OK || strings.TrimSpace(resNetOK.Stdout) != "PONG_CONFINED" || resNetOK.Leaks != 0 {
		t.Fatalf("expected allowlisted loopback TCP under OS confinement to succeed, got %+v", resNetOK)
	}

	// 4. Direct OS-kernel red-team proof (raw C probe bypassing Aion compiler/runtime completely).
	// Proves that even under a hypothetical compiler/runtime escape, the OS kernel enforces confinement.
	cc, err := findCCompiler()
	if err != nil {
		t.Fatalf("findCCompiler: %v", err)
	}
	probeTmp := t.TempDir()
	if real, rerr := filepath.EvalSymlinks(probeTmp); rerr == nil {
		probeTmp = real
	}
	outsideFile := filepath.Join(t.TempDir(), "escaped.txt")
	if real, rerr := filepath.EvalSymlinks(filepath.Dir(outsideFile)); rerr == nil {
		outsideFile = filepath.Join(real, "escaped.txt")
	}

	// Case A: default io-only policy blocks /etc/hosts, /etc/passwd, outside file write, 1.1.1.1:80, fork, core/fsize rlimits.
	probeSrcA := fmt.Sprintf(`#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <errno.h>
#include <fcntl.h>
#include <unistd.h>
#include <sys/socket.h>
#include <netinet/in.h>
#include <arpa/inet.h>
static void aion_fail(const char* msg) { fprintf(stderr, "fail: %%s\n", msg); _exit(1); }
%s
%s
int main(void) {
    aion_sandbox_os_init();
    int f_hosts = open("/etc/hosts", O_RDONLY);
    int f_passwd = open("/etc/passwd", O_RDONLY);
    int f_write = open(%s, O_WRONLY | O_CREAT | O_TRUNC, 0644);
    int sk = socket(AF_INET, SOCK_STREAM, 0);
    int cn = -1;
    if (sk >= 0) {
        struct sockaddr_in a = {0};
        a.sin_family = AF_INET;
        a.sin_port = htons(80);
        inet_pton(AF_INET, "1.1.1.1", &a.sin_addr);
        cn = connect(sk, (struct sockaddr*)&a, sizeof(a));
        close(sk);
    }
    pid_t pid = fork();
    if (pid == 0) _exit(0);
    struct rlimit rc = {99, 99}, rf = {99, 99};
    getrlimit(RLIMIT_CORE, &rc);
    getrlimit(RLIMIT_FSIZE, &rf);
    printf("hosts=%%d passwd=%%d write=%%d cn=%%d fork=%%d core=%%llu fsize=%%llu\n",
        f_hosts, f_passwd, f_write, cn, (int)pid, (unsigned long long)rc.rlim_cur, (unsigned long long)rf.rlim_cur);
    if (f_hosts >= 0 || f_passwd >= 0 || f_write >= 0 || cn >= 0 || pid >= 0) return 10;
    if (rc.rlim_cur != 0 || rf.rlim_cur != 0) return 11;
    return 0;
}
`, pPure.cDefines(), aionCSandboxOSRuntime, cEscapeString(outsideFile))

	probeCA := filepath.Join(probeTmp, "probe_a.c")
	probeBinA := filepath.Join(probeTmp, "probe_a")
	if err := os.WriteFile(probeCA, []byte(probeSrcA), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, cerr := exec.Command(cc, "-O2", "-std=c11", probeCA, "-o", probeBinA).CombinedOutput(); cerr != nil {
		t.Fatalf("compile raw kernel probe A: %v\n%s", cerr, string(out))
	}
	cmdA, labelA, perrA := prepareSandboxExec(pPure, probeTmp, probeBinA, nil)
	if perrA != nil {
		t.Fatalf("prepareSandboxExec A: %v", perrA)
	}
	cmdA.Dir = probeTmp
	var outA, errA bytes.Buffer
	cmdA.Stdout = &outA
	cmdA.Stderr = &errA
	ctxA, cancelA := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelA()
	if timedOut, rerr := runSandboxCmd(ctxA, cmdA); timedOut || rerr != nil {
		t.Fatalf("kernel red-team probe A failed (%s): timedOut=%v err=%v stdout=%q stderr=%q", labelA, timedOut, rerr, outA.String(), errA.String())
	}
	t.Logf("Kernel red-team probe A passed (%s): %s", labelA, strings.TrimSpace(outA.String()))

	// Case B: dir-ro policy allows reading inside DirRoot, blocks writing inside DirRoot and blocks /etc/hosts + fork.
	roRoot := t.TempDir()
	if real, rerr := filepath.EvalSymlinks(roRoot); rerr == nil {
		roRoot = real
	}
	if err := os.WriteFile(filepath.Join(roRoot, "allowed.txt"), []byte("ok-ro"), 0o644); err != nil {
		t.Fatal(err)
	}
	pRO := defaultSandboxPolicy()
	_ = pRO.applyAllowCaps("io,dir-ro")
	pRO.DirRoot = roRoot

	probeSrcB := fmt.Sprintf(`#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <string.h>
#include <errno.h>
#include <fcntl.h>
#include <unistd.h>
static void aion_fail(const char* msg) { fprintf(stderr, "fail: %%s\n", msg); _exit(1); }
%s
%s
int main(void) {
    aion_sandbox_os_init();
    int f_ok = open(%s, O_RDONLY);
    char buf[16] = {0};
    if (f_ok >= 0) { ssize_t n = read(f_ok, buf, 15); (void)n; close(f_ok); }
    int f_wr = open(%s, O_WRONLY | O_CREAT | O_TRUNC, 0644);
    int f_hosts = open("/etc/hosts", O_RDONLY);
    pid_t pid = fork();
    if (pid == 0) _exit(0);
    printf("ok=%%s wr=%%d hosts=%%d fork=%%d\n", buf, f_wr, f_hosts, (int)pid);
    if (strcmp(buf, "ok-ro") != 0) return 20;
    if (f_wr >= 0 || f_hosts >= 0 || pid >= 0) return 21;
    return 0;
}
`, pRO.cDefines(), aionCSandboxOSRuntime,
		cEscapeString(filepath.Join(roRoot, "allowed.txt")),
		cEscapeString(filepath.Join(roRoot, "pwn.txt")))

	probeCB := filepath.Join(probeTmp, "probe_b.c")
	probeBinB := filepath.Join(probeTmp, "probe_b")
	if err := os.WriteFile(probeCB, []byte(probeSrcB), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, cerr := exec.Command(cc, "-O2", "-std=c11", probeCB, "-o", probeBinB).CombinedOutput(); cerr != nil {
		t.Fatalf("compile raw kernel probe B: %v\n%s", cerr, string(out))
	}
	cmdB, labelB, perrB := prepareSandboxExec(pRO, probeTmp, probeBinB, nil)
	if perrB != nil {
		t.Fatalf("prepareSandboxExec B: %v", perrB)
	}
	cmdB.Dir = roRoot
	var outB, errB bytes.Buffer
	cmdB.Stdout = &outB
	cmdB.Stderr = &errB
	ctxB, cancelB := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelB()
	if timedOut, rerr := runSandboxCmd(ctxB, cmdB); timedOut || rerr != nil {
		t.Fatalf("kernel red-team probe B failed (%s): timedOut=%v err=%v stdout=%q stderr=%q", labelB, timedOut, rerr, outB.String(), errB.String())
	}
	t.Logf("Kernel red-team probe B passed (%s): %s", labelB, strings.TrimSpace(outB.String()))

	// 5. Process-group orphan-kill test: when a sandboxed program with exec spawns a
	// sleeping grandchild and times out, the entire process group (including grandchild) is SIGKILLed.
	pgDir := t.TempDir()
	if real, rerr := filepath.EvalSymlinks(pgDir); rerr == nil {
		pgDir = real
	}
	pExec := defaultSandboxPolicy()
	_ = pExec.applyAllowCaps("io,exec,dir-rw")
	pExec.DirRoot = pgDir
	pExec.TimeoutMs = 2000
	pidFile := filepath.Join(pgDir, "gpid.txt")
	resPG := runSandboxSnippet(t, fmt.Sprintf(`package main
func main(os OS) i64 {
    ex := os.exec()
    var args []str = make([]str, 0)
    args = append(args, "-c")
    args = append(args, "/bin/sleep 30 & echo $! > %s; wait")
    _ = ex.run_capture("/bin/sh", args)
    return 0
}
`, pidFile), pExec)
	if resPG.OK || !resPG.TimedOut || resPG.ExitCode != 124 {
		t.Fatalf("expected exec timeout exit 124, got %+v", resPG)
	}
	rawPID, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatalf("grandchild did not write PID file before timeout (stderr=%q): %v", resPG.Stderr, rerr)
	}
	gpid, perr := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if perr != nil || gpid <= 1 {
		t.Fatalf("invalid grandchild PID %q: %v", string(rawPID), perr)
	}
	dead := false
	for i := 0; i < 30; i++ {
		if err := syscall.Kill(gpid, 0); err == syscall.ESRCH {
			dead = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !dead {
		_ = syscall.Kill(gpid, syscall.SIGKILL)
		t.Fatalf("SECURITY BUG: grandchild PID %d survived sandbox timeout!", gpid)
	}
	t.Logf("Process-group kill verified: grandchild PID %d killed on sandbox timeout", gpid)
}
