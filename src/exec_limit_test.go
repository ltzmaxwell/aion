package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const execLimitHead = `package main
import "std/exec"
import "std/errors"
func show(name str, r Result[exec.CmdResult, errors.Error]) str {
    match r {
        Ok(v) => { return name + ": code=" + i64_to_str(v.ExitCode) + " late=" + i64_to_str(b(v.TimedOut)) + " out=[" + v.Stdout + "]\n" }
        Err(e) => { return name + ": error " + e.Msg + "\n" }
    }
}
func b(x bool) i64 { if x { return 1 } return 0 }
func sh(script str) exec.Command {
    var c exec.Command = exec.Cmd("/bin/sh")
    c.Arg("-c")
    c.Arg(script)
    return c
}
`

func wantLines(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
}

// Every way a child can hold its caller up ends at the limit, and keeps the output so far.
func TestExecTimeLimit(t *testing.T) {
	src := execLimitHead + `func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    clk := os.clock()
    t0 := clk.now_ms()
    var c exec.Command = sh("echo early; sleep 20; echo never")
    c.Limit(300)
    io.print(show("sleeps", c.Run(ex)))
    c = sh("exec >&- 2>&-; sleep 20")
    c.Limit(300)
    io.print(show("silent", c.Run(ex)))
    var big str = "0123456789abcdef"
    for len(big) < 1000000 { big = big + big }
    c = sh("exec sleep 20")
    c.Stdin(big)
    c.Limit(300)
    io.print(show("never reads", c.Run(ex)))
    c = sh("exec sleep 20")
    c.ShowOutput()
    c.Limit(300)
    io.print(show("shown", c.Run(ex)))
    c = sh("sleep 20 & echo parent done")
    c.Limit(300)
    io.print(show("left one behind", c.Run(ex)))
    if clk.now_ms() - t0 < 15000 { io.println("no waiting") }
    c = sh("cat; exit 4")
    c.Stdin("in")
    c.Limit(20000)
    io.print(show("in time", c.Run(ex)))
    c.Limit(9223372036854775807)
    io.print(show("huge", c.Run(ex)))
    c.Limit(0)
    io.print(show("none", c.Run(ex)))
    c.Limit(-1)
    io.print(show("negative", c.Run(ex)))
    c = exec.Cmd("/no/such/program")
    c.Limit(20000)
    io.print(show("missing", c.Run(ex)))
    return 0
}
`
	out, errOut, code := runM86Aion(t, src)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	wantLines(t, out,
		"no waiting\n",
		"sleeps: code=137 late=1 out=[early\n]",
		"silent: code=137 late=1 out=[]",
		"never reads: code=137 late=1 out=[]",
		"shown: code=137 late=1 out=[]",
		"left one behind: code=137 late=1 out=[parent done\n]",
		"in time: code=4 late=0 out=[in]",
		"huge: code=4 late=0 out=[in]",
		"none: code=4 late=0 out=[in]",
		"negative: error",
		"missing: error exec failed (/no/such/program)")
}

// A child that answers while it still reads: neither side may wait for the other for ever.
func TestExecLargeInputAndOutput(t *testing.T) {
	src := `package main
func main(os OS) i64 {
    var s str = "0123456789abcdef"
    for len(s) < 1000000 { s = s + s }
    ex := os.exec()
    io := os.io()
    r := ex.run_capture_in("/bin/cat", make([]str, 0), s)
    if r[1] == s { io.println("same") }
    return 0
}
`
	out, errOut, _ := runM86Aion(t, src)
	if !strings.Contains(out, "same") {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

// RunIn takes the same settings as Run; ShowOutput passes lines straight on, in order.
func TestExecRunInSettingsAndShowOutput(t *testing.T) {
	src := execLimitHead + `func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    d := os.dir("` + t.TempDir() + `")
    _ = d.write_str("here.txt", "x")
    var c exec.Command = sh("ls; cat")
    c.Stdin("typed")
    c.Limit(20000)
    io.print(show("in dir", c.RunIn(ex, d)))
    c = sh("exec sleep 20")
    c.Limit(300)
    io.print(show("late in dir", c.RunIn(ex, d)))
    io.print("one\n")
    c = sh("echo two; echo oops >&2")
    c.ShowOutput()
    io.print(show("three", c.Run(ex)))
    return 0
}
`
	out, errOut, code := runM86Aion(t, src)
	if code != 0 || !strings.Contains(errOut, "oops") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	wantLines(t, out, "in dir: code=0 late=0 out=[here.txt\ntyped]", "late in dir: code=137 late=1",
		"one\ntwo\nthree: code=0 late=0 out=[]")
}

func TestExecKeepAlive(t *testing.T) {
	dir := t.TempDir()
	src := execLimitHead + `func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    clk := os.clock()
    var c exec.Command = sh("echo x >> a; test $(wc -l < a) -ge 3")
    d := os.dir("` + dir + `")
    _ = d
    io.print(show("third time", c.KeepAlive(ex, clk, 5)))
    c = sh("echo x >> b; exit 7")
    io.print(show("always", c.KeepAlive(ex, clk, 2)))
    c = sh("echo x >> c; kill -TERM $$")
    io.print(show("asked to stop", c.KeepAlive(ex, clk, 5)))
    c = sh("echo x >> d; kill -SEGV $$")
    io.print(show("killed", c.KeepAlive(ex, clk, 2)))
    c = sh("echo x >> e; exec sleep 20")
    c.Limit(200)
    io.print(show("hangs", c.KeepAlive(ex, clk, 2)))
    c = exec.Cmd("/no/such/program")
    io.print(show("missing", c.KeepAlive(ex, clk, 1000)))
    io.print(show("zero", c.KeepAlive(ex, clk, 0)))
    return 0
}
`
	src = strings.NewReplacer(">> a; test $(wc -l < a)", ">> "+dir+"/a; test $(wc -l < "+dir+"/a)", ">> b", ">> "+dir+"/b",
		">> c", ">> "+dir+"/c", ">> d", ">> "+dir+"/d", ">> e", ">> "+dir+"/e").Replace(src)
	out, errOut, code := runM86Aion(t, src)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	wantLines(t, out, "third time: code=0", "always: error /bin/sh ended 2 times in a row, last with exit code 7",
		"asked to stop: code=143", "killed: error /bin/sh ended 2 times in a row, last with exit code 139",
		"hangs: error /bin/sh ended 2 times in a row, last over its time limit",
		"missing: error exec failed (/no/such/program)", "zero: error")
	for f, n := range map[string]int{"a": 3, "b": 2, "c": 1, "d": 2, "e": 2} {
		got, _ := os.ReadFile(filepath.Join(dir, f))
		if strings.Count(string(got), "x") != n {
			t.Errorf("program %s started %d times, want %d", f, strings.Count(string(got), "x"), n)
		}
	}
}

// A port is shared only when every holder asked for it, and lives on when one of them goes.
func TestNetSharedPort(t *testing.T) {
	src := `package main
import "std/net"
func fd_ok(x i64) str { if x >= 0 { return "ok" } return "no" }
func main(os OS) i64 {
    io := os.io()
    n := os.net()
    a := n.listen_shared(0)
    p := n.port(a)
    b := n.listen_shared(p)
    io.println("second " + fd_ok(b))
    io.println("plain on shared " + fd_ok(n.listen(p)))
    _ = n.close(b)
    c := n.connect("127.0.0.1", p)
    io.println("after one left " + fd_ok(n.accept_timeout(a, 2000)) + fd_ok(c))
    q := n.listen(0)
    io.println("shared on plain " + fd_ok(n.listen_shared(n.port(q))))
    io.println("bad port " + fd_ok(n.listen_shared(65536)) + fd_ok(n.listen_shared(-1)))
    match net.ListenShared(n, p) {
        Ok(l) => { io.println("std/net ok") }
        Err(e) => { io.println("std/net no") }
    }
    return 0
}
`
	out, errOut, code := runM86Aion(t, src)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	wantLines(t, out, "second ok", "plain on shared no", "after one left okok", "shared on plain no", "bad port nono", "std/net ok")
}

// The same paths under the memory checker, with several children at once.
func TestExecOptionsSanitized(t *testing.T) {
	src := execLimitHead + `func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    sp := os.spawn()
    var ids []i64 = make([]i64, 0)
    var i i64 = 0
    for i < 6 {
        n := i
        id := sp.run(func() i64 {
            var c exec.Command = sh("cat; exec sleep " + i64_to_str(n % 2 * 20))
            c.Stdin("0123456789")
            c.Limit(1500)
            match c.Run(ex) {
                Ok(r) => { return b(r.TimedOut == (n % 2 == 1) && r.Stdout == "0123456789") }
                Err(e) => { return 0 }
            }
        })
        push(mut ids, id)
        i++
    }
    var good i64 = 0
    i = 0
    for i < 6 {
        good = good + sp.join(ids[i])
        i++
    }
    io.println("good " + i64_to_str(good))
    return 0
}
`
	if out := runM86AionSan(t, src); !strings.Contains(out, "good 6") {
		t.Fatalf("out=%q", out)
	}
}

// SPEC §4.4: a stop in one thread ends the others too, and no `defer` runs.
func TestStopEndsEveryThread(t *testing.T) {
	src := `package main
func at(xs []i64, i i64) i64 { return xs[i] }
func main(os OS) i64 {
    io := os.io()
    clk := os.clock()
    sp := os.spawn()
    defer io.println("main defer")
    good := sp.run(func() i64 {
        _ = clk.sleep_ms(3000)
        _ = io.println("good went on")
        return 0
    })
    bad := sp.run(func() i64 {
        defer io.println("bad defer")
        return at(make([]i64, 2), 5)
    })
    _ = sp.join(bad)
    io.println("main went on")
    return sp.join(good)
}
`
	out, errOut, code := runM86Aion(t, src)
	if code != 1 || out != "" || !strings.Contains(errOut, "slice index out of bounds: index 5, len 2") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestExampleCrashWorkers(t *testing.T) {
	path, err := filepath.Abs("../examples/42_crash_workers.ao")
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runAionc(t, t.TempDir(), "run", "--strict-caps", path)
	if code != 0 || !strings.HasSuffix(out, "the parent is still here\n") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	wantLines(t, out, "job 0 = 0\n", "job 10 crashed: slice index out of bounds: index 10, len 10\n")
}

// The sandbox must let a program end its own child, or its limits would wait for it.
func TestExecLimitsInSandbox(t *testing.T) {
	src := `package main
func main(os OS) i64 {
    io := os.io()
    ex := os.exec()
    var args []str = make([]str, 0)
    push(mut args, "20")
    r := ex.run_opts("/bin/sleep", args, false, "", false, 300)
    io.println("late " + r[0] + " " + i64_to_str(len(r)))
    q := ex.run_capture("/usr/bin/yes", make([]str, 0))
    io.println("not reached " + q[0])
    return 0
}
`
	p := defaultSandboxPolicy()
	if err := p.applyAllowCaps("io,exec"); err != nil {
		t.Fatal(err)
	}
	p.MaxMemBytes = 32 << 20
	p.TimeoutMs = 15000
	res := runSandboxSnippet(t, src, p)
	if res.ExitCode != 98 || res.Stdout != "late 137 4\n" || !strings.Contains(res.Stderr, "memory limit exceeded") {
		t.Fatalf("got %+v", res)
	}
}

// Started with SIGCHLD ignored, a program must still learn how its children ended.
func TestExecSigchldIgnored(t *testing.T) {
	src := `package main
func main(os OS) i64 {
    var args []str = make([]str, 0)
    push(mut args, "-c")
    push(mut args, "exit 7")
    ex := os.exec()
    r := ex.run_capture("/bin/sh", args)
    io := os.io()
    io.println(r[0])
    return 0
}
`
	dir := t.TempDir()
	path, bin := filepath.Join(dir, "p.ao"), filepath.Join(dir, "p")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := runAionc(t, dir, "build", path, "-o", bin); code != 0 {
		t.Fatalf("build: %s%s", out, errOut)
	}
	out, err := exec.Command("/bin/sh", "-c", `trap '' CHLD; exec "$0"`, bin).CombinedOutput()
	if err != nil || string(out) != "7\n" {
		t.Fatalf("err=%v out=%q", err, out)
	}
}
