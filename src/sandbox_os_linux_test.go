//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// linuxProbe compiles body after aion_sandbox_os_init() under policy p and runs it.
// Each CHECK line prints "name errno" (0 when the call worked).
func linuxProbe(t *testing.T, p *SandboxPolicy, extra, body string) (out string, status syscall.WaitStatus) {
	t.Helper()
	cc, err := findCCompiler()
	if err != nil {
		t.Skip("no C compiler")
	}
	dir := t.TempDir()
	src := fmt.Sprintf(`#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <string.h>
#include <errno.h>
#include <fcntl.h>
#include <unistd.h>
#include <sched.h>
#include <signal.h>
#include <pthread.h>
#include <sys/ioctl.h>
#include <sys/socket.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <sys/resource.h>
#include <sys/stat.h>
static void aion_fail(const char* msg) { printf("fail: %%s\n", msg); fflush(stdout); _exit(1); }
%s
%s
%s
#define CHECK(name, expr) do { errno = 0; long r_ = (long)(expr); printf("%%s %%d\n", name, r_ < 0 ? errno : 0); fflush(stdout); } while (0)
static void* aion_probe_thread(void* x) { return x; }
int main(void) {
    aion_sandbox_os_init();
%s
    return 0;
}
`, extra, p.cDefines(), aionCSandboxOSRuntime, body)
	c := filepath.Join(dir, "probe.c")
	bin := filepath.Join(dir, "probe")
	if err := os.WriteFile(c, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(cc, "-O1", "-std=c11", "-pthread", c, "-o", bin).CombinedOutput(); err != nil {
		t.Fatalf("compile probe: %v\n%s", err, b)
	}
	cmd := exec.Command(bin)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	b, err := cmd.Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		status = ee.Sys().(syscall.WaitStatus)
	} else if err != nil {
		t.Fatal(err)
	}
	return string(b), status
}

func probeResults(t *testing.T, out string) map[string]string {
	t.Helper()
	if strings.Contains(out, "fail: ") {
		t.Fatalf("the probe stopped: %s", out)
	}
	m := map[string]string{}
	for _, ln := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.Fields(ln); len(f) == 2 {
			m[f[0]] = f[1]
		}
	}
	return m
}

func wantProbe(t *testing.T, got map[string]string, want map[string]syscall.Errno) {
	t.Helper()
	for name, e := range want {
		if got[name] != fmt.Sprint(int(e)) {
			t.Errorf("%s: errno %s, want %d (%v)", name, got[name], int(e), e)
		}
	}
}

func landlockAvailable(t *testing.T) {
	t.Helper()
	if v, _, e := syscall.Syscall(444, 0, 0, 1); e != 0 || int(v) < 1 {
		if os.Getenv("AION_REQUIRE_LANDLOCK") != "" {
			t.Fatal("AION_REQUIRE_LANDLOCK is set but this kernel has no Landlock")
		}
		t.Skip("this kernel has no Landlock")
	}
}

// Without exec, only listed calls work; the rest get ENOSYS, and a few get EPERM.
func TestSandboxLinuxAllowlist(t *testing.T) {
	landlockAvailable(t)
	out, _ := linuxProbe(t, defaultSandboxPolicy(), "", `
    CHECK("open", open("/etc/hostname", O_RDONLY));
    CHECK("socket", socket(AF_INET, SOCK_STREAM, 0));
    CHECK("tiocsti", ioctl(0, TIOCSTI, "x"));
    CHECK("personality", syscall(SYS_personality, 0xffffffff));
    CHECK("fork", fork());
    CHECK("setsid", setsid());
    CHECK("memfd", syscall(SYS_memfd_create, "x", 0));
    CHECK("kill_init", kill(1, 0));
    CHECK("kill_self", kill(getpid(), 0));
    CHECK("clone3", syscall(SYS_clone3, NULL, 0));
    CHECK("getpid", getpid());
    CHECK("write", write(1, "", 0));`)
	wantProbe(t, probeResults(t, out), map[string]syscall.Errno{
		"open": syscall.ENOSYS, "socket": syscall.ENOSYS, "tiocsti": syscall.EPERM,
		"personality": syscall.ENOSYS, "fork": syscall.ENOSYS, "setsid": syscall.ENOSYS,
		"memfd": syscall.ENOSYS, "kill_init": syscall.EPERM, "kill_self": 0, "clone3": syscall.ENOSYS,
		"getpid": 0, "write": 0,
	})
}

// Threads may be made, but not processes or namespaces.
func TestSandboxLinuxSpawnOnlyThreads(t *testing.T) {
	landlockAvailable(t)
	p := defaultSandboxPolicy()
	p.AllowSpawn = true
	out, _ := linuxProbe(t, p, "", `
    pthread_t th;
    errno = pthread_create(&th, NULL, aion_probe_thread, NULL);
    CHECK("thread", errno ? -1 : 0);
    if (errno == 0) pthread_join(th, NULL);
    CHECK("fork", fork());
    CHECK("newuser", syscall(SYS_clone, CLONE_NEWUSER | SIGCHLD, 0, 0, 0, 0));
    CHECK("thread_newns", syscall(SYS_clone, CLONE_THREAD | CLONE_SIGHAND | CLONE_VM | CLONE_NEWNS, 0, 0, 0, 0));
    struct rlimit rl; getrlimit(RLIMIT_NPROC, &rl);
    CHECK("nproc_finite", rl.rlim_cur == RLIM_INFINITY ? -1 : 0);`)
	wantProbe(t, probeResults(t, out), map[string]syscall.Errno{
		"thread": 0, "fork": syscall.EPERM, "newuser": syscall.EPERM, "thread_newns": syscall.EPERM,
		"nproc_finite": 0,
	})
}

// With exec, programs may run, but not leave the process group, make namespaces or signal others.
func TestSandboxLinuxExecDenylist(t *testing.T) {
	landlockAvailable(t)
	p := defaultSandboxPolicy()
	p.AllowExec = true
	out, _ := linuxProbe(t, p, "", `
    pid_t c = fork();
    if (c == 0) { execl("/bin/true", "true", (char*)NULL); _exit(9); }
    int st = 0;
    if (c > 0) waitpid(c, &st, 0);
    CHECK("run_true", c > 0 && WIFEXITED(st) && WEXITSTATUS(st) == 0 ? 0 : -1);
    CHECK("setsid", setsid());
    CHECK("setpgid", setpgid(0, 0));
    CHECK("newuser", syscall(SYS_clone, CLONE_NEWUSER | SIGCHLD, 0, 0, 0, 0));
    CHECK("unshare", unshare(CLONE_NEWNS));
    CHECK("memfd", syscall(SYS_memfd_create, "x", 0));
    CHECK("kill_init", kill(1, 0));
    CHECK("kill_all", kill(-1, 0));
    CHECK("kill_group", kill(0, 0));
    CHECK("kill_parent", kill(getppid(), 0));
    CHECK("tiocsti", ioctl(0, TIOCSTI, "x"));
    CHECK("shmget", syscall(SYS_shmget, 0, 4096, 0));
    CHECK("mknodat", mknodat(AT_FDCWD, "p", S_IFIFO | 0600, 0));
    CHECK("clone3", syscall(SYS_clone3, NULL, 0));
    CHECK("socket", socket(AF_INET, SOCK_STREAM, 0));
    CHECK("write_outside", open("/tmp/aion-probe-escape", O_WRONLY | O_CREAT, 0600));
    struct rlimit rl; getrlimit(RLIMIT_NPROC, &rl);
    CHECK("nproc_finite", rl.rlim_cur == RLIM_INFINITY ? -1 : 0);`)
	got := probeResults(t, out)
	wantProbe(t, got, map[string]syscall.Errno{
		"run_true": 0, "setsid": syscall.EPERM, "setpgid": syscall.EPERM, "newuser": syscall.EPERM,
		"unshare": syscall.EPERM, "memfd": syscall.EPERM, "kill_init": syscall.EPERM,
		"kill_all": syscall.EPERM, "kill_group": 0,
		"tiocsti": syscall.EPERM, "shmget": syscall.EPERM, "mknodat": syscall.EPERM,
		"clone3": syscall.ENOSYS, "socket": syscall.EPERM, "nproc_finite": 0,
	})
	if v, _, _ := syscall.Syscall(444, 0, 0, 1); int(v) >= 6 && got["kill_parent"] == "0" {
		t.Errorf("a process outside the sandbox could be signalled")
	}
	if got["write_outside"] == "0" {
		t.Errorf("a file outside the sandbox was opened for writing")
	}
}

// A call made through the x32 ABI must not slip past the filter (x86_64 only).
func TestSandboxLinuxX32Killed(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("x32 exists only on x86_64")
	}
	landlockAvailable(t)
	out, st := linuxProbe(t, defaultSandboxPolicy(), "", `
    CHECK("socket_x32", syscall(SYS_socket | 0x40000000, AF_INET, SOCK_STREAM, 0));`)
	if !st.Signaled() || st.Signal() != syscall.SIGSYS {
		t.Fatalf("an x32 call was not killed: status %v, output %q", st, out)
	}
}

// Read-only directory: reading works, opening for writing is refused even inside it.
func TestSandboxLinuxDirReadOnly(t *testing.T) {
	landlockAvailable(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.WriteFile(filepath.Join(root, "in.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := defaultSandboxPolicy()
	_ = p.applyAllowCaps("io,dir-ro")
	p.DirRoot = root
	out, _ := linuxProbe(t, p, "", fmt.Sprintf(`
    CHECK("read_in", open(%[1]s "/in.txt", O_RDONLY));
    CHECK("write_in", open(%[1]s "/in.txt", O_WRONLY));
    CHECK("create_in", open(%[1]s "/new.txt", O_WRONLY | O_CREAT, 0600));
    CHECK("read_out", open("/etc/hostname", O_RDONLY));
    int fd = open(%[1]s "/in.txt", O_RDONLY);
    CHECK("fchmod_in", fchmod(fd, 0777));
    CHECK("utime_in", futimens(fd, NULL));
    CHECK("xattr_in", syscall(SYS_fsetxattr, fd, "user.x", "1", 1, 0));`, cEscapeString(root)))
	got := probeResults(t, out)
	wantProbe(t, got, map[string]syscall.Errno{"read_in": 0, "write_in": syscall.EPERM, "create_in": syscall.EPERM,
		"fchmod_in": syscall.ENOSYS, "utime_in": syscall.ENOSYS, "xattr_in": syscall.ENOSYS})
	if got["read_out"] == "0" {
		t.Errorf("a file outside the sandbox directory was read")
	}
}

// Without Landlock the program must stop, unless the unsafe opt-out was given.
func TestSandboxLinuxNoLandlockFailsClosed(t *testing.T) {
	landlockAvailable(t)
	// An outer filter makes Landlock look missing, as on an old kernel.
	hide := `
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <sys/prctl.h>
#include <stddef.h>
__attribute__((constructor)) static void hide_landlock(void) {
    struct sock_filter f[] = {
        BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
        BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, 444, 0, 1),
        BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | ENOSYS),
        BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
    };
    struct sock_fprog prog = {4, f};
    prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0);
    prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog);
}`
	out, st := linuxProbe(t, defaultSandboxPolicy(), hide, `CHECK("ran", 0);`)
	if !strings.Contains(out, "no Landlock") || st.ExitStatus() != 1 {
		t.Fatalf("the program ran without Landlock: status %v, output %q", st, out)
	}
	out, _ = linuxProbe(t, defaultSandboxPolicy(), "#define AION_SANDBOX_UNSAFE_NO_LANDLOCK 1\n"+hide, `CHECK("ran", 0);`)
	if !strings.Contains(out, "ran 0") {
		t.Fatalf("the opt-out did not let the program run: %q", out)
	}
}

// A sandbox directory that is a symbolic link is refused.
func TestSandboxLinuxDirSymlinkRefused(t *testing.T) {
	landlockAvailable(t)
	real, _ := filepath.EvalSymlinks(t.TempDir())
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	p := defaultSandboxPolicy()
	_ = p.applyAllowCaps("io,dir-ro")
	p.DirRoot = link
	out, st := linuxProbe(t, p, "", `CHECK("ran", 0);`)
	if strings.Contains(out, "ran 0") || st.ExitStatus() != 1 {
		t.Fatalf("a symbolic link was accepted as the sandbox directory: %q", out)
	}
}
