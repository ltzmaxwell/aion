package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Exec children must not inherit the program's sockets or other Exec pipes (item 15).
// The probe skips fd 10: the shell itself saves stdout there while testing a redirect.
func TestExecChildInheritsNoExtraFds(t *testing.T) {
	src := `package main
func main(os OS) i64 {
    io := os.io()
    n := os.net()
    ex := os.exec()
    l := n.listen(0)
    assert(l > 0)
    var a []str = make([]str, 0)
    a = append(a, "-c")
    a = append(a, "for i in 3 4 5 6 7 8 9 11 12 13 14 15 16 17 18 19 20 21 22 23 24; do if (: >&$i) 2>/dev/null; then echo open=$i; fi; done; echo done")
    r := ex.run_capture("/bin/sh", a)
    io.println(r[1])
    return 0
}
`
	out, errOut, code := buildRunHere(t, src)
	if code != 0 || !strings.Contains(out, "done") {
		t.Fatalf("probe failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if strings.Contains(out, "open=") {
		t.Fatalf("Exec child inherited descriptors: %q", out)
	}
}

// Two Exec calls on two threads: the second child must not hold the first one's pipes.
func TestExecConcurrentPipesNotInherited(t *testing.T) {
	src := `package main
func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    sp := os.spawn()
    clk := os.clock()
    tid := sp.run(func() i64 {
        var a []str = make([]str, 0)
        a = append(a, "1")
        _ = ex.run_capture("/bin/sleep", a)
        return 0
    })
    _ = clk.sleep_ms(300)
    var b []str = make([]str, 0)
    b = append(b, "-c")
    b = append(b, "for i in 3 4 5 6 7 8 9 11 12 13 14 15 16 17 18 19 20 21 22 23 24; do if (: >&$i) 2>/dev/null; then echo open=$i; fi; done; echo done")
    r := ex.run_capture("/bin/sh", b)
    _ = sp.join(tid)
    io.println(r[1])
    return 0
}
`
	out, errOut, code := buildRunHere(t, src, "capab")
	if code != 0 || !strings.Contains(out, "done") {
		t.Fatalf("probe failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if strings.Contains(out, "open=") {
		t.Fatalf("Exec child inherited another thread's pipes: %q", out)
	}
}

// A NUL byte in the program or an argument is refused, not cut short.
func TestExecRejectsNulBytes(t *testing.T) {
	src := `package main
func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    var bs []u8 = make([]u8, 0)
    push(mut bs, 97)
    push(mut bs, 0)
    push(mut bs, 98)
    var a []str = make([]str, 0)
    a = append(a, bytes_to_str(bs))
    r := ex.run_capture("/bin/echo", a)
    io.println("arg code=" + r[0] + " out=" + r[1] + " err=" + r[2])
    var a2 []str = make([]str, 0)
    r2 := ex.run_capture(bytes_to_str(bs), a2)
    io.println("prog code=" + r2[0] + " err=" + r2[2])
    return 0
}
`
	out, errOut, code := buildRunHere(t, src)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "arg code=-1") || !strings.Contains(out, "prog code=-1") || !strings.Contains(out, "NUL byte") {
		t.Fatalf("NUL bytes not refused: %q", out)
	}
}

// run_capture_dir runs in the folder the Dir holds open, not whatever its path names now.
func TestExecRunCaptureDirUsesPinnedFolder(t *testing.T) {
	inside, outside := dirEscapeFixture(t)
	if err := os.MkdirAll(filepath.Join(inside, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf(`package main
func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    d := os.dir(%q)
    w := d.sub("work")
    assert(d.rename("work", "moved") == 0)
    var a []str = make([]str, 0)
    a = append(a, "-s")
    a = append(a, %q)
    a = append(a, %q)
    _ = ex.run_capture("/bin/ln", a)
    var p []str = make([]str, 0)
    p = append(p, "-P")
    r := ex.run_capture_dir("/bin/pwd", p, w)
    io.println("PWD=" + r[1])
    return 0
}
`, inside, outside, filepath.Join(inside, "work"))
	out, errOut, code := buildRunHere(t, src)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "PWD="+filepath.Join(inside, "moved")) {
		t.Fatalf("run_capture_dir did not run in the pinned folder: %q", out)
	}
}

// The new calls (SOCK_CLOEXEC sockets, fchdir, closing fds in the Exec child) work under OS confinement.
func TestSandboxCloexecSocketsAndExecDir(t *testing.T) {
	pNet := defaultSandboxPolicy()
	if err := pNet.applyAllowCaps("io,net-listen"); err != nil {
		t.Fatal(err)
	}
	res := runSandboxSnippet(t, `package main
func main(os OS) i64 {
    io := os.io()
    n := os.net()
    l := n.listen(0)
    u := n.udp_bind(0)
    assert(l > 0 && u > 0)
    assert(n.accept_timeout(l, 10) < 0)
    io.println("net_ok")
    return 0
}
`, pNet)
	if !res.OK || !strings.Contains(res.Stdout, "net_ok") {
		t.Fatalf("sandboxed sockets: %+v", res)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "w"), 0o755); err != nil {
		t.Fatal(err)
	}
	pExec := defaultSandboxPolicy()
	if err := pExec.applyAllowCaps("io,exec,dir-rw"); err != nil {
		t.Fatal(err)
	}
	pExec.DirRoot = root
	res = runSandboxSnippet(t, `package main
func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    d := os.dir(".")
    w := d.sub("w")
    var p []str = make([]str, 0)
    p = append(p, "-P")
    r := ex.run_capture_dir("/bin/pwd", p, w)
    io.println("code=" + r[0] + " out=" + r[1] + " err=" + r[2])
    return 0
}
`, pExec)
	if !res.OK || !strings.Contains(res.Stdout, "code=0 out="+filepath.Join(root, "w")) {
		t.Fatalf("sandboxed run_capture_dir: %+v", res)
	}
}
